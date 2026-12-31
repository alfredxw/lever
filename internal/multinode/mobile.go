package multinode

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"lever/internal/lanclient"
	"lever/internal/model"
	p "lever/internal/remoteproto"
)

// MobileDirectory ties the same route state machine used by desktop to the
// native foreground refresh. The two credential slots stay independent.
type MobileDirectory struct {
	OnRevoked      func(p.ClientState)
	OnRouteChanged func()
	mu             sync.RWMutex
	nodes          map[string]*Node
	refreshed      bool
}

func (d *MobileDirectory) Refresh(ctx context.Context, accounts Accounts, lan *lanclient.Client) []p.Device {
	targets := map[string]Target{}
	directByID := map[string]p.ClientState{}
	for _, peer := range accounts.direct() {
		pCopy := peer
		id := pCopy.Membership.Hub
		directByID[id.ID] = pCopy
		targets[id.ID] = Target{Info: p.Device{Identity: id, SpaceID: pCopy.Membership.SpaceID, Name: pCopy.HostName, Platform: pCopy.HostPlatform, Role: p.Workstation}, LAN: &pCopy}
	}
	result := make([]p.Device, 0, len(targets))
	d.mu.Lock()
	next := make(map[string]*Node, len(targets))
	for id, t := range targets {
		n := d.nodes[id]
		if n == nil {
			n = New(t, lan)
			n.onRouteChanged = d.OnRouteChanged
		} else {
			n.Update(t)
		}
		next[id] = n
		result = append(result, t.Info)
	}
	// Keep the previous shared nodes available while their gateways refresh.
	for id, n := range d.nodes {
		if st, ok := n.DirectState(); ok && st.Via != nil && next[id] == nil && next[st.Via.Membership.Hub.ID] != nil {
			next[id] = n
		}
	}
	d.nodes = maps.Clone(next)
	d.refreshed = true
	d.mu.Unlock()
	var (
		wg           sync.WaitGroup
		revokedMu    sync.Mutex
		revokedPeers []p.ClientState
		dropped      map[string]bool
	)
	for i, dev := range result {
		n := next[dev.ID]
		if n == nil {
			continue
		}
		wg.Add(1)
		go func(i int, devID string, n *Node) {
			defer wg.Done()
			n.Probe(ctx)
			n.RefreshShares(ctx)
			st := n.Status()
			if st.Revoked {
				if peer, ok := directByID[devID]; ok {
					revokedMu.Lock()
					revokedPeers = append(revokedPeers, peer)
					if dropped == nil {
						dropped = map[string]bool{}
					}
					dropped[devID] = true
					revokedMu.Unlock()
				}
			}
			applyDeviceStatus(&result[i], st)
		}(i, dev.ID, n)
	}
	wg.Wait()
	if len(dropped) > 0 {
		d.mu.Lock()
		for id := range dropped {
			delete(d.nodes, id)
		}
		d.mu.Unlock()
		filtered := result[:0]
		for _, dev := range result {
			if !dropped[dev.ID] {
				filtered = append(filtered, dev)
			}
		}
		result = filtered
	}
	for _, dev := range result {
		next[dev.ID].AddSharedTargets(targets)
	}
	var shared []*Node
	d.mu.Lock()
	for id, n := range d.nodes {
		if st, ok := n.DirectState(); ok && st.Via != nil {
			if _, keep := targets[id]; !keep {
				delete(d.nodes, id)
			}
		}
	}
	for id, t := range targets {
		if t.LAN.Via == nil || d.nodes[t.LAN.Via.Membership.Hub.ID] != next[t.LAN.Via.Membership.Hub.ID] {
			continue
		}
		n := d.nodes[id]
		if n == nil || n.DirectGrant() != t.LAN.DirectGrant {
			n = New(t, lan)
			n.onRouteChanged = d.OnRouteChanged
			d.nodes[id] = n
		} else {
			n.Update(t)
		}
		shared = append(shared, n)
		result = append(result, t.Info)
	}
	d.mu.Unlock()
	for i, n := range shared {
		dev := &result[len(result)-len(shared)+i]
		wg.Add(1)
		go func() {
			defer wg.Done()
			n.Probe(ctx)
			applyDeviceStatus(dev, n.Status())
		}()
	}
	wg.Wait()
	if d.OnRevoked != nil {
		for _, peer := range revokedPeers {
			d.OnRevoked(peer)
		}
	}
	return result
}
func (d *MobileDirectory) Clear() { d.mu.Lock(); d.nodes = nil; d.refreshed = false; d.mu.Unlock() }

// ResetRouteHysteresis clears post-degradation LAN cooldown on all tracked nodes
// (used after explicit network changes or manual reconnect).
func (d *MobileDirectory) ResetRouteHysteresis() {
	d.mu.RLock()
	nodes := make([]*Node, 0, len(d.nodes))
	for _, n := range d.nodes {
		nodes = append(nodes, n)
	}
	d.mu.RUnlock()
	for _, n := range nodes {
		n.ResetRouteHysteresis()
	}
}

// HasOfflineDirect reports whether any tracked direct LAN peer currently lacks
// an active route, so foreground resume or manual refresh can force rediscovery.
func (d *MobileDirectory) HasOfflineDirect() bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	for _, n := range d.nodes {
		if n.DirectGrant() == "" {
			continue
		}
		st := n.Status()
		if !st.Online || st.Route == "" {
			return true
		}
	}
	return false
}

// HasOfflineNode reports whether any tracked node (LAN or Hub) currently lacks
// an active route, so foreground resume or manual refresh can reset idle
// connections and restart SSE watchers.
func (d *MobileDirectory) HasOfflineNode() bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	for _, n := range d.nodes {
		st := n.Status()
		if !st.Online || st.Route == "" {
			return true
		}
	}
	return false
}

// EnsureRegistered lazily registers a paired node in the directory without
// blocking on Probe, so the subsequent Node.Open runs single-flight on-demand
// probing and distinguishes offline paired hosts (503) from unknown ones (404).
func (d *MobileDirectory) EnsureRegistered(accounts Accounts, lan *lanclient.Client, id string) *Node {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil
	}
	if existing := d.node(id); existing != nil {
		return existing
	}
	peer, ok := accounts.DirectPeer(id)
	if !ok {
		return nil
	}
	pCopy := peer
	target := Target{
		Info: p.Device{
			Identity: pCopy.Membership.Hub,
			SpaceID:  pCopy.Membership.SpaceID,
			Name:     pCopy.HostName,
			Platform: pCopy.HostPlatform,
			Role:     p.Workstation,
		},
		LAN: &pCopy,
	}
	n := New(target, lan)
	n.onRouteChanged = d.OnRouteChanged
	d.mu.Lock()
	if existing := d.nodes[id]; existing != nil {
		n = existing
	} else {
		if d.nodes == nil {
			d.nodes = map[string]*Node{}
		}
		d.nodes[id] = n
	}
	d.mu.Unlock()
	return n
}

func (d *MobileDirectory) node(id string) *Node {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.nodes[id]
}

// Route reports the currently verified active transport route ("lan", "relay", "ssh", "hub", or "")
// for node id.
func (d *MobileDirectory) Route(id string) string {
	n := d.node(id)
	if n == nil {
		return ""
	}
	return n.Status().Route
}

// StatusOf returns the full diagnostic Status for a tracked node.
func (d *MobileDirectory) StatusOf(id string) (Status, bool) {
	n := d.node(id)
	if n == nil {
		return Status{}, false
	}
	return n.Status(), true
}

// ProbeOne forces an immediate probe of a single node (clearing its hysteresis
// first) and returns the updated p.Device view.
func (d *MobileDirectory) ProbeOne(ctx context.Context, accounts Accounts, lan *lanclient.Client, id string) (p.Device, bool) {
	peer, ok := accounts.DirectPeer(id)
	if !ok {
		if n := d.node(id); n != nil {
			if st, found := n.DirectState(); found && st.Via != nil {
				n.Probe(ctx)
				dev := p.Device{Identity: st.Membership.Hub, SpaceID: id, Role: p.Workstation}
				applyDeviceStatus(&dev, n.Status())
				return dev, true
			}
		}
		return p.Device{}, false
	}
	pCopy := peer
	target := Target{
		Info: p.Device{
			Identity: pCopy.Membership.Hub,
			SpaceID:  pCopy.Membership.SpaceID,
			Name:     pCopy.HostName,
			Platform: pCopy.HostPlatform,
			Role:     p.Workstation,
		},
		LAN: &pCopy,
	}
	d.mu.Lock()
	if d.nodes == nil {
		d.nodes = map[string]*Node{}
	}
	n := d.nodes[id]
	if n == nil {
		n = New(target, lan)
		n.onRouteChanged = d.OnRouteChanged
		d.nodes[id] = n
	} else {
		n.Update(target)
	}
	d.mu.Unlock()
	n.ResetRouteHysteresis()
	n.Probe(ctx)
	st := n.Status()
	dev := target.Info
	applyDeviceStatus(&dev, st)
	return dev, true
}

func applyDeviceStatus(dev *p.Device, st Status) {
	if st.NodeID != "" {
		dev.Online = st.Online
		dev.Name = st.Name
		dev.Platform = st.Platform
		dev.Route = st.Route
		dev.RTT = st.RTT
		dev.AccessMode = st.AccessMode
		dev.CloudManaged = st.CloudManaged
		dev.LastRoute = st.LastRoute
		dev.DisconnectStage = st.DisconnectStage
		dev.DisconnectReason = st.DisconnectReason
		if st.Supports(p.FeaturePeer) {
			dev.Node = &st.NodeDescriptor
		}
	}

}

func (d *MobileDirectory) Attachment(ctx context.Context, id, attachment string) ([]byte, string, error) {
	return d.Binary(ctx, id, "/attachments/"+attachment)
}

func (d *MobileDirectory) Binary(ctx context.Context, id, route string) ([]byte, string, error) {
	n := d.node(id)
	if n == nil {
		return nil, "", &p.HTTPError{Status: 404, Message: "unknown device"}
	}
	resp, err := n.Open(ctx, "GET", route, nil, nil)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		revoked := resp.Header.Get(p.HeaderRevoked) == "1"
		if revoked && d.OnRevoked != nil {
			if peer, ok := n.DirectState(); ok {
				d.OnRevoked(peer)
			}
		}
		return nil, "", &p.HTTPError{Status: resp.StatusCode, Message: http.StatusText(resp.StatusCode), Revoked: revoked}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, model.MaxSingleShotAttachmentBytes+1))
	if len(data) > model.MaxSingleShotAttachmentBytes {
		return nil, "", errors.New("文件超过大小限制")
	}
	return data, resp.Header.Get("Content-Type"), err
}

// DownloadToFile streams a remote attachment or binary response directly into
// destPath without buffering the entire payload in memory.
func (d *MobileDirectory) DownloadToFile(ctx context.Context, id, route, destPath string, maxBytes int64, onProgress func(written, total int64)) (string, int64, error) {
	if !filepath.IsAbs(destPath) {
		return "", 0, errors.New("invalid destination path")
	}
	if maxBytes <= 0 {
		maxBytes = model.MaxAttachmentBytes
	}
	n := d.node(id)
	if n == nil {
		return "", 0, &p.HTTPError{Status: 404, Message: "unknown device"}
	}
	resp, err := n.Open(ctx, http.MethodGet, route, nil, nil)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		revoked := resp.Header.Get(p.HeaderRevoked) == "1"
		if revoked && d.OnRevoked != nil {
			if peer, ok := n.DirectState(); ok {
				d.OnRevoked(peer)
			}
		}
		msg := http.StatusText(resp.StatusCode)
		if b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096)); strings.TrimSpace(string(b)) != "" {
			msg = strings.TrimSpace(string(b))
		}
		return "", 0, &p.HTTPError{Status: resp.StatusCode, Message: msg, Revoked: revoked}
	}
	if resp.ContentLength > maxBytes {
		return "", 0, &p.HTTPError{Status: http.StatusRequestEntityTooLarge, Message: "文件超过大小限制"}
	}
	dir := filepath.Dir(destPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", 0, err
	}
	tmp, err := os.CreateTemp(dir, ".lever-dl-*.part")
	if err != nil {
		return "", 0, err
	}
	tmpPath := tmp.Name()
	keep := false
	defer func() {
		_ = tmp.Close()
		if !keep {
			_ = os.Remove(tmpPath)
		}
	}()
	total := resp.ContentLength
	buf := make([]byte, 64<<10)
	var written int64
	lastReport := time.Time{}
	report := func(force bool) {
		if onProgress == nil {
			return
		}
		now := time.Now()
		if !force && !lastReport.IsZero() && now.Sub(lastReport) < 150*time.Millisecond {
			return
		}
		lastReport = now
		onProgress(written, total)
	}
	report(true)
	for {
		if err := ctx.Err(); err != nil {
			return "", 0, err
		}
		nr, rerr := resp.Body.Read(buf)
		if nr > 0 {
			written += int64(nr)
			if written > maxBytes {
				return "", 0, &p.HTTPError{Status: http.StatusRequestEntityTooLarge, Message: "文件超过大小限制"}
			}
			if _, werr := tmp.Write(buf[:nr]); werr != nil {
				return "", 0, werr
			}
			report(false)
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				break
			}
			return "", 0, rerr
		}
	}
	if err := tmp.Close(); err != nil {
		return "", 0, err
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		return "", 0, err
	}
	keep = true
	if total < written {
		total = written
	}
	report(true)
	return resp.Header.Get("Content-Type"), written, nil
}

// UploadFileChunked streams srcPath to a paired node in bounded raw chunks (1 MiB)
// so large videos work over LAN and Hub tunnels without buffering the file in RAM.
// On older hosts that lack /attachment-uploads (404/405), files <= 20 MiB fall back
// transparently to single-shot multipart upload.
func (d *MobileDirectory) UploadFileChunked(ctx context.Context, id, chatID, agentID, name, srcPath string, onProgress func(sent, total int64)) (model.Attachment, error) {
	var out model.Attachment
	chatID = strings.TrimSpace(chatID)
	agentID = strings.TrimSpace(agentID)
	if chatID == "" && agentID == "" {
		return out, &p.HTTPError{Status: http.StatusBadRequest, Message: "missing chatId or agentId"}
	}
	src, err := os.Open(srcPath)
	if err != nil {
		return out, err
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil {
		return out, err
	}
	if !info.Mode().IsRegular() {
		return out, &p.HTTPError{Status: http.StatusBadRequest, Message: "only regular files can be uploaded"}
	}
	size := info.Size()
	if size > model.MaxAttachmentBytes {
		return out, &p.HTTPError{Status: http.StatusRequestEntityTooLarge, Message: "单个附件不能超过 200 MB"}
	}
	cleanName := sanitizeUploadName(name)
	if cleanName == "attachment" {
		cleanName = sanitizeUploadName(filepath.Base(srcPath))
	}
	n := d.node(id)
	if n == nil {
		return out, &p.HTTPError{Status: http.StatusNotFound, Message: "unknown device"}
	}
	beginRoute := "/agents/" + url.PathEscape(agentID) + "/attachment-uploads"
	legacyRoute := "/agents/" + url.PathEscape(agentID) + "/attachments"
	if chatID != "" {
		beginRoute = "/chats/" + url.PathEscape(chatID) + "/attachment-uploads"
		legacyRoute = "/chats/" + url.PathEscape(chatID) + "/attachments"
	}
	beginBody, _ := json.Marshal(map[string]any{"name": cleanName, "size": size})
	beginHeaders := http.Header{"Content-Type": {"application/json"}}
	beginCtx, beginCancel := context.WithTimeout(ctx, 30*time.Second)
	beginResp, err := n.Open(beginCtx, http.MethodPost, beginRoute, beginBody, beginHeaders)
	if err != nil {
		beginCancel()
		return out, err
	}
	beginRaw, _ := io.ReadAll(io.LimitReader(beginResp.Body, 16<<10))
	beginStatus := beginResp.StatusCode
	beginRevoked := beginResp.Header.Get(p.HeaderRevoked) == "1"
	_ = beginResp.Body.Close()
	beginCancel()

	if beginStatus == http.StatusNotFound || beginStatus == http.StatusMethodNotAllowed {
		if size > model.MaxSingleShotAttachmentBytes {
			return out, &p.HTTPError{Status: http.StatusUpgradeRequired, Message: "目标设备 Lever 版本过旧，暂不支持超过 20 MB 的附件，请先升级"}
		}
		return d.uploadLegacyMultipart(ctx, n, legacyRoute, cleanName, src, size, onProgress)
	}
	if beginStatus != http.StatusOK {
		if beginRevoked && d.OnRevoked != nil {
			if peer, ok := n.DirectState(); ok {
				d.OnRevoked(peer)
			}
		}
		if beginStatus == http.StatusServiceUnavailable && size > model.MaxSingleShotAttachmentBytes {
			return out, &p.HTTPError{Status: beginStatus, Message: "目标设备当前离线，超过 20 MB 的视频或文件需等设备在线后发送"}
		}
		msg := strings.TrimSpace(string(beginRaw))
		if msg == "" {
			msg = http.StatusText(beginStatus)
		}
		return out, &p.HTTPError{Status: beginStatus, Message: msg, Revoked: beginRevoked}
	}
	var session model.AttachmentUploadSession
	if err := json.Unmarshal(beginRaw, &session); err != nil || session.UploadID == "" {
		return out, errors.New("invalid attachment upload session")
	}
	chunkSize := model.AttachmentUploadChunkBytes
	if session.ChunkBytes > 0 && session.ChunkBytes < chunkSize {
		chunkSize = session.ChunkBytes
	}
	cleanup := true
	defer func() {
		if !cleanup {
			return
		}
		abortCtx, abortCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer abortCancel()
		if resp, aerr := n.Open(abortCtx, http.MethodDelete, "/attachment-uploads/"+url.PathEscape(session.UploadID), nil, nil); aerr == nil {
			_ = resp.Body.Close()
		}
	}()
	if onProgress != nil {
		onProgress(0, size)
	}
	buf := make([]byte, chunkSize)
	chunkHeaders := http.Header{"Content-Type": {"application/octet-stream"}}
	var offset int64
	for offset < size {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		want := int(min(int64(chunkSize), size-offset))
		nr, rerr := io.ReadFull(src, buf[:want])
		if rerr != nil && !errors.Is(rerr, io.EOF) && !errors.Is(rerr, io.ErrUnexpectedEOF) {
			return out, rerr
		}
		if nr == 0 {
			return out, io.ErrUnexpectedEOF
		}
		chunkRoute := fmt.Sprintf("/attachment-uploads/%s?offset=%s", url.PathEscape(session.UploadID), strconv.FormatInt(offset, 10))
		if err := retryUpload(ctx, func(attempt context.Context) error {
			return d.uploadRequest(attempt, n, http.MethodPut, chunkRoute, buf[:nr], chunkHeaders, nil)
		}); err != nil {
			return out, err
		}
		offset += int64(nr)
		if onProgress != nil {
			onProgress(offset, size)
		}
	}
	replayable := session.AttachmentID == session.UploadID
	out, err = d.completeUpload(ctx, n, session.UploadID, replayable)
	var pending *PendingUploadError
	cleanup = err != nil && !errors.As(err, &pending)
	return out, err
}

// PendingUploadError keeps a lost receipt attached to the original draft item.
type PendingUploadError struct {
	UploadID string
	Err      error
}

func (e *PendingUploadError) Error() string { return e.Err.Error() }
func (e *PendingUploadError) Unwrap() error { return e.Err }

// ConfirmUpload retries only the final request, without opening the source file.
func (d *MobileDirectory) ConfirmUpload(ctx context.Context, deviceID, uploadID string) (model.Attachment, error) {
	if uuid.Validate(uploadID) != nil {
		return model.Attachment{}, errors.New("invalid attachment upload ID")
	}
	n := d.node(deviceID)
	if n == nil {
		return model.Attachment{}, &PendingUploadError{uploadID, errors.New("unknown device")}
	}
	return d.completeUpload(ctx, n, uploadID, true)
}

func (d *MobileDirectory) completeUpload(ctx context.Context, n *Node, id string, replayable bool) (model.Attachment, error) {
	route := "/attachment-uploads/" + url.PathEscape(id) + "/complete"
	var out model.Attachment
	send := func(attempt context.Context) error {
		var saved model.Attachment
		if err := d.uploadRequest(attempt, n, http.MethodPost, route, nil, nil, &saved); err != nil {
			return err
		}
		if saved.ID == "" || (replayable && saved.ID != id) {
			return errors.New("invalid attachment upload response")
		}
		out = saved
		return nil
	}
	// Keep the original completion deadline across all confirmation attempts.
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	if !replayable {
		err := send(ctx)
		return out, err
	}
	err := retryUpload(ctx, send)
	if err != nil && retryableUploadError(err) && !errors.Is(ctx.Err(), context.Canceled) {
		return out, &PendingUploadError{id, err}
	}
	return out, err
}

func (d *MobileDirectory) uploadRequest(ctx context.Context, n *Node, method, route string, body []byte, headers http.Header, result *model.Attachment) error {
	resp, err := n.Open(ctx, method, route, body, headers)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK && result != nil {
		return json.NewDecoder(resp.Body).Decode(result)
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	revoked := resp.Header.Get(p.HeaderRevoked) == "1"
	if revoked && d.OnRevoked != nil {
		if peer, ok := n.DirectState(); ok {
			d.OnRevoked(peer)
		}
	}
	msg := strings.TrimSpace(string(raw))
	if msg == "" {
		msg = http.StatusText(resp.StatusCode)
	}
	return &p.HTTPError{Status: resp.StatusCode, Message: msg, Revoked: revoked}
}

func retryableUploadError(err error) bool {
	var he *p.HTTPError
	if errors.As(err, &he) {
		return !he.Revoked && (he.Status == http.StatusRequestTimeout || he.Status >= 500 && he.Status != http.StatusNotImplemented)
	}
	return true
}

func retryUpload(ctx context.Context, send func(context.Context) error) error {
	var err error
	for _, delay := range [...]time.Duration{0, 300 * time.Millisecond, 900 * time.Millisecond} {
		if delay > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(delay):
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		attempt, cancel := context.WithTimeout(ctx, 60*time.Second)
		err = send(attempt)
		cancel()
		if err == nil || !retryableUploadError(err) {
			return err
		}
	}
	return err
}

func (d *MobileDirectory) uploadLegacyMultipart(ctx context.Context, n *Node, route, name string, src *os.File, size int64, onProgress func(sent, total int64)) (model.Attachment, error) {
	var out model.Attachment
	raw, err := io.ReadAll(io.LimitReader(src, model.MaxSingleShotAttachmentBytes+1))
	if err != nil {
		return out, err
	}
	if int64(len(raw)) > model.MaxSingleShotAttachmentBytes {
		return out, &p.HTTPError{Status: http.StatusRequestEntityTooLarge, Message: "文件超过大小限制"}
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, err := mw.CreateFormFile("file", name)
	if err != nil {
		return out, err
	}
	if _, err := part.Write(raw); err != nil {
		return out, err
	}
	if err := mw.Close(); err != nil {
		return out, err
	}
	if onProgress != nil {
		onProgress(0, size)
	}
	uCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	headers := http.Header{"Content-Type": {mw.FormDataContentType()}}
	resp, err := n.Open(uCtx, http.MethodPost, route, buf.Bytes(), headers)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		msg := strings.TrimSpace(string(b))
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		return out, &p.HTTPError{Status: resp.StatusCode, Message: msg}
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return out, err
	}
	if onProgress != nil {
		onProgress(size, size)
	}
	return out, nil
}

func sanitizeUploadName(raw string) string {
	name := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	name = strings.NewReplacer("\r", "", "\n", "").Replace(filepath.Base(name))
	if name == "" || name == "." || name == "/" {
		return "attachment"
	}
	return name
}

func peerRequestTimeout(method, route string) time.Duration {
	clean := route
	if idx := strings.IndexByte(clean, '?'); idx >= 0 {
		clean = clean[:idx]
	}
	if method == http.MethodGet && strings.HasPrefix(clean, "commands/") {
		// Receipt reconciliation after an ambiguous POST failure must fail fast
		// rather than stacking a second 25s timeout waterfall behind POST.
		return 5 * time.Second
	}
	if method == http.MethodPost || method == http.MethodPut {
		if strings.HasSuffix(clean, "/attachments") ||
			strings.HasSuffix(clean, "/file") ||
			strings.HasSuffix(clean, "/avatars") ||
			strings.HasSuffix(clean, "/tasks/note-assets") {
			return 60 * time.Second
		}
	}
	return 25 * time.Second
}

func isPeerAttachmentUploadRoute(method, route string) bool {
	if method != http.MethodPost {
		return false
	}
	clean := route
	if idx := strings.IndexByte(clean, '?'); idx >= 0 {
		clean = clean[:idx]
	}
	parts := strings.Split(strings.TrimPrefix(clean, "/"), "/")
	return len(parts) == 3 && (parts[0] == "chats" || parts[0] == "agents") && parts[1] != "" && parts[2] == "attachments"
}

func encodePeerAttachmentUpload(rawBody string) ([]byte, http.Header, error) {
	var in struct {
		Name string `json:"name"`
		Data string `json:"data"`
	}
	if err := json.Unmarshal([]byte(rawBody), &in); err != nil {
		return nil, nil, &p.HTTPError{Status: http.StatusBadRequest, Message: "invalid attachment payload"}
	}
	raw, err := base64.StdEncoding.DecodeString(in.Data)
	if err != nil {
		return nil, nil, &p.HTTPError{Status: http.StatusBadRequest, Message: "invalid attachment data"}
	}
	if len(raw) > model.MaxSingleShotAttachmentBytes {
		return nil, nil, &p.HTTPError{Status: http.StatusRequestEntityTooLarge, Message: "文件超过大小限制"}
	}
	name := sanitizeUploadName(in.Name)
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, err := mw.CreateFormFile("file", name)
	if err != nil {
		return nil, nil, err
	}
	if _, err := part.Write(raw); err != nil {
		return nil, nil, err
	}
	if err := mw.Close(); err != nil {
		return nil, nil, err
	}
	headers := make(http.Header, 1)
	headers.Set("Content-Type", mw.FormDataContentType())
	return buf.Bytes(), headers, nil
}

// NetworkChanged interrupts reads on obsolete sockets across all peers. A
// verified route failover can also retire the reads of just one peer.
func (d *MobileDirectory) NetworkChanged() {
	d.mu.RLock()
	defer d.mu.RUnlock()
	for _, n := range d.nodes {
		n.mu.Lock()
		n.interruptMobileReadsLocked(nil)
		n.mu.Unlock()
	}
}

func (n *Node) interruptMobileReadsLocked(except context.Context) {
	for read, cancel := range n.mobileReads {
		if read != except {
			cancel()
		}
	}
}

// Track only the first attempt of an idempotent GET. Writes and streams have
// their own delivery semantics and are never interrupted by a route change.
func (n *Node) startMobileRead(parent context.Context) (context.Context, context.CancelFunc) {
	read, cancel := context.WithCancel(parent)
	n.mu.Lock()
	if n.mobileReads == nil {
		n.mobileReads = make(map[context.Context]context.CancelFunc)
	}
	n.mobileReads[read] = cancel
	n.mu.Unlock()
	return read, func() {
		n.mu.Lock()
		delete(n.mobileReads, read)
		n.mu.Unlock()
		cancel()
	}
}

// Keep the latest overview plus an 8-entry LRU of latest conversation pages per
// paired node so switching chats over Relay revalidates with 304 Not Modified.
// Cached bytes are immutable and never served offline or on an error.
type mobileSnapshot struct {
	route, grant, tag string
	body              json.RawMessage
}

const (
	maxSnapshotBytes      = 1 << 20
	maxMobileHistorySlots = 16
)

type snapshotKind uint8

const (
	snapshotNone snapshotKind = iota
	snapshotOverview
	snapshotHistory
)

func classifySnapshotRoute(route string) snapshotKind {
	path, query, _ := strings.Cut(route, "?")
	if path == "overview" {
		return snapshotOverview
	}
	if path == "tasks/snapshot" || path == "tasks/automation-snapshot" {
		return snapshotHistory
	}
	parts := strings.Split(path, "/")
	if (len(parts) == 2 && parts[0] == "chats") ||
		(len(parts) == 3 && ((parts[0] == "agents" && parts[2] == "topics") || (parts[0] == "sessions" && parts[2] == "runs"))) {
		if q, err := url.ParseQuery(query); err == nil && (q.Get("before") == "" || q.Get("before") == "0") {
			return snapshotHistory
		}
	}
	return snapshotNone
}

func (n *Node) getSnapshot(kind snapshotKind, route, grant string) (mobileSnapshot, bool) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	if kind == snapshotOverview {
		if n.mobileOverview.route == route && n.mobileOverview.grant == grant && n.mobileOverview.tag != "" {
			return n.mobileOverview, true
		}
		return mobileSnapshot{}, false
	}
	if kind == snapshotHistory && n.mobileHistory != nil {
		if s, ok := n.mobileHistory[route]; ok && s.grant == grant && s.tag != "" {
			return s, true
		}
	}
	return mobileSnapshot{}, false
}

func (n *Node) putSnapshot(kind snapshotKind, snap mobileSnapshot) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if kind == snapshotOverview {
		n.mobileOverview = snap
		return
	}
	if kind != snapshotHistory {
		return
	}
	if n.mobileHistory == nil {
		n.mobileHistory = make(map[string]mobileSnapshot, maxMobileHistorySlots)
	}
	n.mobileHistory[snap.route] = snap
	filtered := n.mobileHistoryLRU[:0]
	for _, k := range n.mobileHistoryLRU {
		if k != snap.route {
			filtered = append(filtered, k)
		}
	}
	n.mobileHistoryLRU = append(filtered, snap.route)
	for len(n.mobileHistoryLRU) > maxMobileHistorySlots {
		evict := n.mobileHistoryLRU[0]
		n.mobileHistoryLRU = n.mobileHistoryLRU[1:]
		delete(n.mobileHistory, evict)
	}
}

func (d *MobileDirectory) Request(ctx context.Context, space, method, path, body string) (json.RawMessage, string, bool, error) {
	suffix, ok := strings.CutPrefix(path, "/api/nodes/")
	if !ok && space != "" {
		suffix, ok = strings.CutPrefix(path, space+"/nodes/")
	}
	if !ok {
		if rest, hasSpaces := strings.CutPrefix(path, "/api/spaces/"); hasSpaces {
			if _, afterSpace, hasSlash := strings.Cut(rest, "/"); hasSlash {
				suffix, ok = strings.CutPrefix(afterSpace, "nodes/")
			}
		}
	}
	if !ok {
		return nil, "", false, nil
	}
	id, route, ok := strings.Cut(suffix, "/")
	if !ok || route == "" {
		return nil, "", true, errors.New("invalid node resource")
	}
	n := d.node(id)
	if n == nil {
		return nil, "", true, &p.HTTPError{Status: 404, Message: "unknown device"}
	}
	payload := []byte(body)
	var headers http.Header
	ctx, cancel := context.WithTimeout(ctx, peerRequestTimeout(method, route))
	defer cancel()
	if method == http.MethodGet && body == "" {
		snapKind := classifySnapshotRoute(route)
		attempt, stop := n.startMobileRead(ctx)
		raw, source, err := d.requestJSON(attempt, n, method, route, nil, nil, snapKind)
		pathChanged := errors.Is(err, context.Canceled) && attempt.Err() != nil
		stop()
		// A path change can strand any idempotent GET on an obsolete socket,
		// and a truncated body arrives after Open has already returned success.
		// Share one recovery attempt within the original deadline.
		truncated := (errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF)) && n.Status().Route == "relay"
		if (pathChanged || truncated) && ctx.Err() == nil && d.node(id) == n {
			raw, source, err = d.requestJSON(ctx, n, method, route, nil, nil, snapKind)
		}
		return raw, source, true, err
	}
	if isPeerAttachmentUploadRoute(method, route) {
		var err error
		payload, headers, err = encodePeerAttachmentUpload(body)
		if err != nil {
			return nil, "", true, err
		}
	}
	raw, source, err := d.requestJSON(ctx, n, method, route, payload, headers, snapshotNone)
	return raw, source, true, err
}

func (d *MobileDirectory) requestJSON(ctx context.Context, n *Node, method, route string, payload []byte, headers http.Header, snapKind snapshotKind) (json.RawMessage, string, error) {
	return d.requestJSONAttempt(ctx, n, method, route, payload, headers, snapKind, true)
}

func (d *MobileDirectory) requestJSONAttempt(ctx context.Context, n *Node, method, route string, payload []byte, headers http.Header, snapKind snapshotKind, sendIfNoneMatch bool) (json.RawMessage, string, error) {
	var previous mobileSnapshot
	var grant string
	if snapKind != snapshotNone {
		grant = n.DirectGrant()
		headers = make(http.Header)
		headers.Set(p.HeaderRevalidate, "1")
		if sendIfNoneMatch {
			if cached, ok := n.getSnapshot(snapKind, route, grant); ok {
				previous = cached
				headers.Set("If-None-Match", previous.tag)
			}
		}
	}
	resp, err := n.Open(ctx, method, "/"+route, payload, headers)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	source := resp.Header.Get("X-Lever-Source")
	if resp.StatusCode == http.StatusNotModified {
		if previous.tag != "" && resp.Header.Get("ETag") == previous.tag && n.DirectGrant() == grant && resp.Header.Get(p.HeaderRevoked) != "1" {
			return bytes.Clone(previous.body), source, nil
		}
		if sendIfNoneMatch && previous.tag != "" && resp.Header.Get(p.HeaderRevoked) != "1" {
			_ = resp.Body.Close()
			return d.requestJSONAttempt(ctx, n, method, route, payload, nil, snapKind, false)
		}
	}
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		revoked := resp.Header.Get(p.HeaderRevoked) == "1"
		if revoked && d.OnRevoked != nil {
			if peer, ok := n.DirectState(); ok {
				d.OnRevoked(peer)
			}
		}
		return nil, "", &p.HTTPError{Status: resp.StatusCode, Message: strings.TrimSpace(string(b)), Revoked: revoked}
	}
	var raw json.RawMessage
	err = json.NewDecoder(resp.Body).Decode(&raw)
	if tag := resp.Header.Get("ETag"); err == nil && snapKind != snapshotNone && grant != "" && tag != "" && len(raw) <= maxSnapshotBytes && grant == n.DirectGrant() {
		n.putSnapshot(snapKind, mobileSnapshot{route: route, grant: grant, tag: tag, body: bytes.Clone(raw)})
	}
	return raw, source, err
}
