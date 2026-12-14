package multinode

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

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

func (d *MobileDirectory) Refresh(ctx context.Context, accounts Accounts, lan *lanclient.Client, hub []p.Device) []p.Device {
	targets := map[string]Target{}
	directByID := map[string]p.ClientState{}
	for _, peer := range accounts.direct() {
		pCopy := peer
		id := pCopy.Membership.Hub
		directByID[id.ID] = pCopy
		targets[id.ID] = Target{Info: p.Device{Identity: id, SpaceID: pCopy.Membership.SpaceID, Name: pCopy.HostName, Platform: pCopy.HostPlatform, Role: p.Workstation}, LAN: &pCopy}
	}
	result := make([]p.Device, 0, len(hub)+len(targets))
	seen := map[string]bool{}
	for _, dev := range hub {
		if dev.Role.Executes() && !dev.Revoked && accounts.Origin != "" {
			t := targets[dev.ID]
			if t.Info.ID == "" || bytes.Equal(t.Info.PublicKey, dev.PublicKey) {
				t.Info = dev
				hubCopy := accounts.ClientState
				t.Hub = &hubCopy
				targets[dev.ID] = t
			}
		}
		seen[dev.ID] = true
		result = append(result, dev)
	}
	d.mu.Lock()
	next := make(map[string]*Node, len(targets))
	for id, t := range targets {
		n := d.nodes[id]
		if n == nil {
			n = New(t, lan)
			n.upgradeSuccesses = 1
			n.upgradeCooldown = 15 * time.Second
			n.onRouteChanged = d.OnRouteChanged
		} else {
			n.Update(t)
		}
		next[id] = n
		if !seen[id] {
			result = append(result, t.Info)
		}
	}
	d.nodes = next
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
			st := n.Status()
			if st.Revoked {
				if peer, ok := directByID[devID]; ok {
					revokedMu.Lock()
					revokedPeers = append(revokedPeers, peer)
					if targets[devID].Hub == nil {
						if dropped == nil {
							dropped = map[string]bool{}
						}
						dropped[devID] = true
					}
					revokedMu.Unlock()
				}
			}
			if st.NodeID != "" {
				result[i].Online = st.Online
				result[i].Name = st.Name
				result[i].Platform = st.Platform
				result[i].Route = st.Route
				result[i].RTT = st.RTT
				if st.Supports(p.FeaturePeer) {
					result[i].Node = &st.NodeDescriptor
				}
			}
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

// HasRefreshed reports whether the directory has completed at least one Refresh
// in the current process lifetime (false on cold start before /devices returns).
func (d *MobileDirectory) HasRefreshed() bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.refreshed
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
// EnsureNode lazily seeds and probes a single target node on cold start
// (e.g. background push inline approvals before GET /devices has run).
func (d *MobileDirectory) EnsureNode(ctx context.Context, accounts Accounts, lan *lanclient.Client, id string) bool {
	id = strings.TrimSpace(id)
	if id == "" {
		return false
	}
	if d.node(id) != nil {
		return true
	}
	var target Target
	if peer, ok := accounts.DirectPeer(id); ok {
		pCopy := peer
		target = Target{
			Info: p.Device{
				Identity: pCopy.Membership.Hub,
				SpaceID:  pCopy.Membership.SpaceID,
				Name:     pCopy.HostName,
				Platform: pCopy.HostPlatform,
				Role:     p.Workstation,
			},
			LAN: &pCopy,
		}
		if !accounts.IsDirect() && accounts.Origin != "" {
			hubCopy := accounts.ClientState
			target.Hub = &hubCopy
			target.Info.Online = true
		}
	} else if !accounts.IsDirect() && accounts.Origin != "" {
		hubCopy := accounts.ClientState
		target = Target{
			Info: p.Device{
				Identity: p.Identity{ID: id},
				SpaceID:  accounts.Membership.SpaceID,
				Role:     p.Workstation,
				Online:   true,
			},
			Hub: &hubCopy,
		}
	} else {
		return false
	}
	n := New(target, lan)
	n.upgradeSuccesses = 1
	n.upgradeCooldown = 15 * time.Second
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
	n.Probe(ctx)
	return n.Status().Online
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
	committed := false
	defer func() {
		if committed {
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
		if err := d.sendUploadChunk(ctx, n, chunkRoute, buf[:nr], chunkHeaders); err != nil {
			return out, err
		}
		offset += int64(nr)
		if onProgress != nil {
			onProgress(offset, size)
		}
	}
	commitCtx, commitCancel := context.WithTimeout(ctx, 60*time.Second)
	defer commitCancel()
	commitResp, err := n.Open(commitCtx, http.MethodPost, "/attachment-uploads/"+url.PathEscape(session.UploadID)+"/complete", nil, nil)
	if err != nil {
		return out, err
	}
	defer commitResp.Body.Close()
	if commitResp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(commitResp.Body, 4096))
		msg := strings.TrimSpace(string(b))
		if msg == "" {
			msg = http.StatusText(commitResp.StatusCode)
		}
		return out, &p.HTTPError{Status: commitResp.StatusCode, Message: msg}
	}
	if err := json.NewDecoder(commitResp.Body).Decode(&out); err != nil {
		return out, err
	}
	committed = true
	return out, nil
}

func (d *MobileDirectory) sendUploadChunk(ctx context.Context, n *Node, route string, chunk []byte, headers http.Header) error {
	backoffs := []time.Duration{300 * time.Millisecond, 900 * time.Millisecond}
	var lastErr error
	for attempt := 0; attempt <= len(backoffs); attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		resp, err := n.Open(cctx, http.MethodPut, route, chunk, headers)
		if err == nil {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			status := resp.StatusCode
			revoked := resp.Header.Get(p.HeaderRevoked) == "1"
			_ = resp.Body.Close()
			cancel()
			if status == http.StatusOK {
				return nil
			}
			if revoked && d.OnRevoked != nil {
				if peer, ok := n.DirectState(); ok {
					d.OnRevoked(peer)
				}
			}
			msg := strings.TrimSpace(string(body))
			if msg == "" {
				msg = http.StatusText(status)
			}
			lastErr = &p.HTTPError{Status: status, Message: msg, Revoked: revoked}
			if status < 500 || status == http.StatusNotImplemented {
				return lastErr
			}
		} else {
			cancel()
			lastErr = err
		}
		if attempt < len(backoffs) {
			timer := time.NewTimer(backoffs[attempt])
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
	}
	return lastErr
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
	if method == http.MethodPost || method == http.MethodPut {
		clean := route
		if idx := strings.IndexByte(clean, '?'); idx >= 0 {
			clean = clean[:idx]
		}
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

func (d *MobileDirectory) OpenStream(ctx context.Context, id, route string, headers http.Header) (*http.Response, error) {
	n := d.node(id)
	if n == nil {
		return nil, &p.HTTPError{Status: 404, Message: "unknown device"}
	}
	return n.Open(ctx, http.MethodGet, route, nil, headers)
}

func (d *MobileDirectory) Request(ctx context.Context, space, method, path, body string) (json.RawMessage, string, bool, error) {
	suffix, ok := strings.CutPrefix(path, space+"/nodes/")
	if !ok {
		suffix, ok = strings.CutPrefix(path, "/api/nodes/")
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
	if isPeerAttachmentUploadRoute(method, route) {
		var err error
		payload, headers, err = encodePeerAttachmentUpload(body)
		if err != nil {
			return nil, "", true, err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, peerRequestTimeout(method, route))
	defer cancel()
	resp, err := n.Open(ctx, method, "/"+route, payload, headers)
	if err != nil {
		return nil, "", true, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		revoked := resp.Header.Get(p.HeaderRevoked) == "1"
		if revoked && d.OnRevoked != nil {
			if peer, ok := n.DirectState(); ok {
				d.OnRevoked(peer)
			}
		}
		return nil, "", true, &p.HTTPError{Status: resp.StatusCode, Message: strings.TrimSpace(string(b)), Revoked: revoked}
	}
	source := resp.Header.Get("X-Lever-Source")
	var raw json.RawMessage
	err = json.NewDecoder(resp.Body).Decode(&raw)
	return raw, source, true, err
}
