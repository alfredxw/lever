package hub

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"lever/internal/model"
	"lever/internal/realtime"
	p "lever/internal/remoteproto"
	"lever/internal/tunnelmux"
)

type approvalKey struct {
	space, node, controller string
}

const approvalCacheTTL = 15 * time.Second

func hubRealtimeDeviceUserID(space, user, device string) string {
	return space + "\x00" + user + "\x00d:" + device
}

func hubRealtimeSessionUserID(space, user, session string) string {
	return space + "\x00" + user + "\x00s:" + session
}

func parseHubRealtimeUserID(uid string) (space, user, device, session string, ok bool) {
	parts := strings.Split(uid, "\x00")
	if len(parts) < 3 || parts[1] == "" {
		return "", "", "", "", false
	}
	space, user = parts[0], parts[1]
	if d, isDev := strings.CutPrefix(parts[2], "d:"); isDev && d != "" {
		return space, user, d, "", true
	}
	if s, isSess := strings.CutPrefix(parts[2], "s:"); isSess && s != "" {
		return space, user, "", s, true
	}
	return "", "", "", "", false
}

func hubRealtimeLabels(uid string) map[string]string {
	space, user, device, session, ok := parseHubRealtimeUserID(uid)
	if !ok {
		return nil
	}
	labels := map[string]string{"user": user}
	if space != "" {
		labels["space"] = space
	}
	if device != "" {
		labels["device"] = device
	}
	if session != "" {
		labels["session"] = session
	}
	return labels
}

func (h *Hub) initRealtime() error {
	broker, err := realtime.New(realtime.Config{
		Authorize:         h.authorizeRealtime,
		AllowRecovery:     h.allowRealtimeRecovery,
		AuthenticateToken: h.authenticateRealtimeToken,
		Labels:            hubRealtimeLabels,
		CheckOrigin: func(r *http.Request) bool {
			return true
		},
	})
	if err != nil {
		return err
	}
	h.realtime = broker
	return nil
}

func (h *Hub) authenticateRealtimeToken(ctx context.Context, rawToken string) (string, error) {
	tok, err := realtime.ParseDeviceToken(rawToken)
	if err != nil {
		return "", err
	}
	digest := p.Digest([]byte(tok.Bearer))
	var space, device, user string
	var role p.Role
	var pub []byte
	err = h.rdb().QueryRowContext(ctx, "SELECT space_id,id,user_id,role,pub FROM devices WHERE token=? AND revoked=0", digest).
		Scan(&space, &device, &user, &role, &pub)
	if err != nil || !role.Controls() {
		return "", errors.New("unauthorized device")
	}
	if tok.SpaceID != "" && tok.SpaceID != space {
		return "", errors.New("space mismatch")
	}
	now := time.Now()
	if !tok.Verify(ed25519.PublicKey(pub), now) {
		return "", errors.New("invalid signature")
	}
	if !h.consumeNonce(digest, tok.Nonce, now.Unix()) {
		return "", errors.New("replayed nonce")
	}
	return hubRealtimeDeviceUserID(space, user, device), nil
}

func (h *Hub) allowRealtimeRecovery(ctx context.Context, channel string) bool {
	if !strings.HasPrefix(channel, "node:") {
		return true
	}
	rest := strings.TrimPrefix(channel, "node:")
	nodeID, _, ok := strings.Cut(rest, ":")
	if !ok || nodeID == "" {
		return false
	}
	h.mu.Lock()
	for k, l := range h.links {
		if k.device == nodeID && l != nil && l.requireApproval.Load() {
			h.mu.Unlock()
			return false
		}
	}
	h.mu.Unlock()
	var raw string
	if err := h.rdb().QueryRowContext(ctx, `SELECT d.node FROM devices d
		JOIN spaces s ON s.id=d.space_id
		WHERE d.id=? AND s.kind='personal' AND d.revoked=0 LIMIT 1`, nodeID).Scan(&raw); err != nil || raw == "" {
		return true
	}
	var desc p.NodeDescriptor
	if json.Unmarshal([]byte(raw), &desc) != nil {
		return true
	}
	return !desc.RequireApproval
}

func (h *Hub) clearApprovalCache(space, node, controller string) {
	h.mu.Lock()
	for k := range h.approvalCache {
		if k.space == space && k.node == node && (controller == "" || k.controller == controller) {
			delete(h.approvalCache, k)
		}
	}
	h.mu.Unlock()
}

func (h *Hub) checkHostControllerApproved(ctx context.Context, k deviceKey, user, controllerID string) bool {
	if controllerID == "" {
		return false
	}
	ck := approvalKey{space: k.space, node: k.device, controller: controllerID}
	now := time.Now()
	h.mu.Lock()
	if exp, ok := h.approvalCache[ck]; ok && exp.After(now) {
		h.mu.Unlock()
		return true
	}
	var session tunnelmux.Session
	var transport *http.Transport
	if l := h.links[k]; l != nil {
		session = l.session
		transport = l.pooledTransport(false)
	}
	h.mu.Unlock()
	if session == nil {
		return false
	}
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if transport == nil {
		transport = ownerTransport(session)
		defer transport.CloseIdleConnections()
	}
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, "http://peer.invalid/peer/v1/health", nil)
	if err != nil {
		return false
	}
	req.Header.Set("X-Lever-Actor-User", user)
	req.Header.Set("X-Lever-Actor-Node", controllerID)
	resp, err := (&http.Client{Transport: transport}).Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	h.mu.Lock()
	if h.approvalCache == nil {
		h.approvalCache = map[approvalKey]time.Time{}
	}
	h.approvalCache[ck] = now.Add(approvalCacheTTL)
	h.mu.Unlock()
	return true
}

func (h *Hub) disconnectRealtimeDevice(deviceID string) {
	if h == nil || h.realtime == nil || deviceID == "" {
		return
	}
	_ = h.realtime.DisconnectLabel("device", deviceID, realtime.DisconnectRevoked)
}

func (h *Hub) disconnectRealtimeSession(sessionID string) {
	if h == nil || h.realtime == nil || sessionID == "" {
		return
	}
	_ = h.realtime.DisconnectLabel("session", sessionID, realtime.DisconnectRevoked)
}

func (h *Hub) invalidateNodeRealtime(spaceID, nodeID, ownerUser, controllerID string) {
	if h == nil {
		return
	}
	h.clearApprovalCache(spaceID, nodeID, controllerID)
	if h.realtime == nil {
		return
	}
	if nodeID != "" {
		h.realtime.ClearHistoryPrefix("node:" + nodeID + ":")
	}
	if controllerID != "" {
		_ = h.realtime.DisconnectLabel("device", controllerID, realtime.DisconnectInvalidated)
		return
	}
	if spaceID != "" {
		_ = h.realtime.DisconnectLabel("space", spaceID, realtime.DisconnectInvalidated)
	}
	if ownerUser != "" {
		_ = h.realtime.DisconnectLabel("user", ownerUser, realtime.DisconnectInvalidated)
	}
}

func (h *Hub) authorizeRealtime(ctx context.Context, userID, channel string) bool {
	space, user, device, session, ok := parseHubRealtimeUserID(userID)
	if !ok {
		return false
	}
	// Re-verify the underlying credential so offline/CLI revocations (e.g.
	// reset-password) cannot subscribe to new channels on existing connections.
	var active bool
	if device != "" {
		err := h.rdb().QueryRowContext(ctx,
			"SELECT EXISTS(SELECT 1 FROM devices WHERE id=? AND user_id=? AND revoked=0 AND (?='' OR space_id=?))",
			device, user, space, space).Scan(&active)
		if err != nil || !active {
			return false
		}
	} else {
		err := h.rdb().QueryRowContext(ctx,
			"SELECT EXISTS(SELECT 1 FROM sessions WHERE id=? AND user_id=? AND expires>?)",
			session, user, time.Now().Unix()).Scan(&active)
		if err != nil || !active {
			return false
		}
	}
	if strings.HasPrefix(channel, "space:") {
		targetSpace := strings.TrimPrefix(channel, "space:")
		if space != "" && targetSpace != space {
			return false
		}
		var member bool
		err := h.rdb().QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM memberships WHERE space_id=? AND user_id=?)", targetSpace, user).Scan(&member)
		return err == nil && member
	}
	if strings.HasPrefix(channel, "node:") {
		rest := strings.TrimPrefix(channel, "node:")
		nodeID, suffix, hasSuffix := strings.Cut(rest, ":")
		if !hasSuffix || nodeID == "" {
			return false
		}
		validSuffix := suffix == "overview" || suffix == "works"
		if !validSuffix {
			if chatID, ok := strings.CutPrefix(suffix, "chat:"); ok && chatID != "" {
				validSuffix = true
			} else if chatID, ok := strings.CutPrefix(suffix, "live:"); ok && chatID != "" {
				validSuffix = true
			}
		}
		if !validSuffix {
			return false
		}
		var nodeSpace, rawNode string
		err := h.rdb().QueryRowContext(ctx, `SELECT d.space_id, d.node
			FROM devices d
			JOIN spaces s ON s.id=d.space_id
			JOIN memberships m ON m.space_id=s.id AND m.user_id=?
			WHERE d.id=? AND d.user_id=? AND s.kind='personal' AND d.revoked=0 AND d.role IN ('workstation','executor')
			AND (?='' OR d.space_id=?)
			LIMIT 1`, user, nodeID, user, space, space).Scan(&nodeSpace, &rawNode)
		if err != nil {
			return false
		}
		if rawNode != "" {
			var desc p.NodeDescriptor
			if json.Unmarshal([]byte(rawNode), &desc) == nil {
				if desc.AccessLevel != "" && !desc.AccessLevel.Allows(p.AccessChat) {
					return false
				}
				if suffix == "works" && desc.AccessLevel != "" && !desc.AccessLevel.Allows(p.AccessWorkspace) {
					return false
				}
				if desc.RequireApproval && !h.checkHostControllerApproved(ctx, deviceKey{nodeSpace, nodeID}, user, device) {
					return false
				}
			}
		}
		return true
	}
	return false
}

func (h *Hub) serveRealtime(w http.ResponseWriter, r *http.Request, _ principal) error {
	if h.realtime == nil {
		return problem{http.StatusServiceUnavailable, "realtime broker unavailable"}
	}
	// If HTTP credentials (browser cookie or Ed25519 Authorization header) are
	// present, validate them on the upgrade; otherwise delegate to Centrifuge's
	// per-reconnect signed ConnectEvent.Token authenticator.
	if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
		a, err := h.authenticate(r)
		if err != nil {
			return err
		}
		if !a.role.Controls() {
			return denied
		}
		space := r.PathValue("space")
		if space != "" {
			if a.device != "" && space != a.space {
				return denied
			}
			var member bool
			if err := h.rdb().QueryRowContext(r.Context(), "SELECT EXISTS(SELECT 1 FROM memberships WHERE space_id=? AND user_id=?)", space, a.user).Scan(&member); err != nil || !member {
				return denied
			}
		} else {
			space = a.space
		}
		uid := hubRealtimeSessionUserID(space, a.user, a.session)
		if a.device != "" {
			uid = hubRealtimeDeviceUserID(space, a.user, a.device)
		}
		h.realtime.ServeClient(w, r, uid)
		return nil
	}
	h.realtime.ServeClient(w, r, "")
	return nil
}

func (h *Hub) publishSpaceEvent(ev realtime.SpaceEvent) {
	if h.realtime == nil || ev.SpaceID == "" {
		return
	}
	_, _ = h.realtime.Publish(realtime.SpaceChannel(ev.SpaceID), ev)
}

func (h *Hub) loadNodeCursor(k deviceKey) model.SyncCursor {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.nodeCursors[k]
}

func (h *Hub) saveNodeCursor(k deviceKey, cur model.SyncCursor) {
	h.mu.Lock()
	if h.nodeCursors == nil {
		h.nodeCursors = make(map[deviceKey]model.SyncCursor)
	}
	h.nodeCursors[k] = cur
	h.mu.Unlock()
}

var maxBridgeSSELineBytes = 32 << 20

var errBridgeLineTooLong = errors.New("sse line exceeds limit")

func readBridgeSSELine(r *bufio.Reader, maxBytes int) (string, error) {
	var buf bytes.Buffer
	for {
		chunk, err := r.ReadSlice('\n')
		if buf.Len()+len(chunk) > maxBytes {
			return "", errBridgeLineTooLong
		}
		buf.Write(chunk)
		if err == nil {
			line := buf.Bytes()
			line = bytes.TrimSuffix(line, []byte("\n"))
			line = bytes.TrimSuffix(line, []byte("\r"))
			return string(line), nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) && buf.Len() > 0 {
			line := bytes.TrimSuffix(buf.Bytes(), []byte("\r"))
			return string(line), nil
		}
		return "", err
	}
}

// bridgeNodeRealtime maintains a SINGLE upstream event stream over the Host's
// unified tunnel and fans out every event to Hub's embedded Centrifuge channels
// (node:<id>:overview, node:<id>:chat:<chatId>, node:<id>:live:<chatId>, node:<id>:works).
// It persists the last (epoch, sequence) per node in memory so brief tunnel
// reconnects resume cleanly without losing intermediate events, while epoch
// mismatches or event-window overflows deterministically propagate `reset`.
func (h *Hub) bridgeNodeRealtime(ctx context.Context, k deviceKey, user string, l *link, session tunnelmux.Session) {
	if h.realtime == nil || session == nil {
		return
	}
	online := true
	h.publishSpaceEvent(realtime.SpaceEvent{Type: "node-status", SpaceID: k.space, DeviceID: k.device, Online: &online})
	defer func() {
		offline := false
		h.publishSpaceEvent(realtime.SpaceEvent{Type: "node-status", SpaceID: k.space, DeviceID: k.device, Online: &offline})
	}()

	transport := ownerTransport(session)
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport}

	saved := h.loadNodeCursor(k)
	after := "latest"
	epoch := saved.Epoch
	if saved.Sequence > 0 {
		after = strconv.FormatInt(saved.Sequence, 10)
	}
	for ctx.Err() == nil {
		q := "scope=all&after=" + url.QueryEscape(after) + "&live=1&toolOutput=lazy"
		if epoch != "" {
			q += "&epoch=" + url.QueryEscape(epoch)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet,
			"http://peer.invalid/peer/v1/events?"+q, nil)
		if err != nil {
			return
		}
		req.Header.Set("X-Lever-Actor-User", user)
		req.Header.Set("X-Lever-Actor-Node", h.identity.ID)
		resp, err := client.Do(req)
		if err != nil {
			select {
			case <-ctx.Done():
				return
			case <-session.CloseChan():
				return
			case <-time.After(time.Second):
				continue
			}
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			select {
			case <-ctx.Done():
				return
			case <-session.CloseChan():
				return
			case <-time.After(2 * time.Second):
				continue
			}
		}

		reader := bufio.NewReaderSize(resp.Body, 64<<10)
		var eventType string
		var pendingID string
		for {
			line, readErr := readBridgeSSELine(reader, maxBridgeSSELineBytes)
			if readErr != nil {
				if errors.Is(readErr, errBridgeLineTooLong) {
					after = "latest"
					epoch = ""
					h.saveNodeCursor(k, model.SyncCursor{})
					retainHistory := l == nil || !l.requireApproval.Load()
					realtime.RouteRemoteEventWithOptions(h.realtime, k.device, model.Event{Type: "reset", NodeID: k.device}, retainHistory)
				}
				break
			}
			if line == "" {
				eventType = ""
				pendingID = ""
				continue
			}
			if strings.HasPrefix(line, ":") {
				continue
			}
			if v, ok := strings.CutPrefix(line, "event:"); ok {
				eventType = strings.TrimSpace(v)
				continue
			}
			if v, ok := strings.CutPrefix(line, "id:"); ok {
				pendingID = strings.TrimSpace(v)
				continue
			}
			if data, ok := strings.CutPrefix(line, "data:"); ok {
				payload := strings.TrimSpace(data)
				retainHistory := l == nil || !l.requireApproval.Load()
				if eventType == "reset" {
					epoch = ""
					if pendingID != "" {
						after = pendingID
						if seq, err := strconv.ParseInt(pendingID, 10, 64); err == nil && seq >= 0 {
							h.saveNodeCursor(k, model.SyncCursor{Epoch: "", Sequence: seq})
						}
					}
					realtime.RouteRemoteEventWithOptions(h.realtime, k.device, model.Event{Type: "reset", NodeID: k.device}, retainHistory)
					continue
				}
				var ev model.Event
				if json.Unmarshal([]byte(payload), &ev) == nil {
					if eventType == "run-progress" && ev.Type == "" {
						ev.Type = "run-progress"
					}
					if ev.Epoch != "" {
						epoch = ev.Epoch
					}
					if ev.Sequence > 0 {
						after = strconv.FormatInt(ev.Sequence, 10)
						h.saveNodeCursor(k, model.SyncCursor{Epoch: epoch, Sequence: ev.Sequence})
					} else if pendingID != "" {
						if seq, err := strconv.ParseInt(pendingID, 10, 64); err == nil && seq > 0 {
							after = pendingID
							h.saveNodeCursor(k, model.SyncCursor{Epoch: epoch, Sequence: seq})
						}
					}
					realtime.RouteRemoteEventWithOptions(h.realtime, k.device, ev, retainHistory)
				}
			}
		}
		resp.Body.Close()

		select {
		case <-ctx.Done():
			return
		case <-session.CloseChan():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
}
