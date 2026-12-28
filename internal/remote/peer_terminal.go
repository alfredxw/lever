package remote

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"

	"lever/internal/app"
	p "lever/internal/remoteproto"
	"lever/internal/terminal"
	"lever/internal/workspace"
)

func validPeerTerminalID(id string) bool {
	if id == "" || len(id) > 128 || strings.Contains(id, "..") {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == ':' || c == '.' {
			continue
		}
		return false
	}
	return true
}

func (q *peerRequest) listTerminals(_ http.ResponseWriter, r *http.Request) (any, error) {
	agent, session := r.PathValue("id"), r.URL.Query().Get("sessionId")
	if q.policy.readOnly || q.actor.draining {
		return nil, os.ErrPermission
	}
	if session != "" {
		if _, err := q.target(r.Context(), "session", session); err != nil {
			return nil, err
		}
	}
	dirs, _, err := q.host.App.UseScope(r.Context(), agent, session, "", false)
	if err != nil {
		return nil, err
	}
	rootID := r.URL.Query().Get("root")
	if rootID == "" {
		rootID = dirs.PrimaryRootID
	}
	root, err := workspace.Root(dirs, rootID)
	dataDir, dirErr := workspace.Canonical(q.host.App.Store.Dir)
	if err != nil || dirErr != nil || !workspace.PeerAllowsRoot(root, dataDir) {
		return nil, os.ErrPermission
	}
	return q.host.App.Terminals.List(agent, session), nil
}

func (q *peerRequest) terminalSnapshot(_ http.ResponseWriter, r *http.Request) (any, error) {
	agent, session, id := r.PathValue("id"), r.URL.Query().Get("sessionId"), r.PathValue("terminalId")
	if !validPeerTerminalID(id) {
		return nil, &app.Error{Status: 400, Message: "Invalid terminal ID"}
	}
	if q.policy.readOnly || q.actor.draining {
		return nil, os.ErrPermission
	}
	if session != "" {
		if _, err := q.target(r.Context(), "session", session); err != nil {
			return nil, err
		}
	}
	dirs, _, err := q.host.App.UseScope(r.Context(), agent, session, "", false)
	if err != nil {
		return nil, err
	}
	rootID := r.URL.Query().Get("root")
	if rootID == "" {
		rootID = dirs.PrimaryRootID
	}
	root, err := workspace.Root(dirs, rootID)
	dataDir, dirErr := workspace.Canonical(q.host.App.Store.Dir)
	if err != nil || dirErr != nil || !workspace.PeerAllowsRoot(root, dataDir) {
		return nil, os.ErrPermission
	}
	lines := terminal.DefaultSnapshotLines
	if rawLines := r.URL.Query().Get("lines"); rawLines != "" {
		parsed, err := strconv.Atoi(rawLines)
		if err != nil || parsed <= 0 {
			return nil, &app.Error{Status: 400, Message: "Invalid lines parameter"}
		}
		lines = parsed
	}
	snap, err := q.host.App.Terminals.Snapshot(terminal.Key{Agent: agent, Conversation: session, ID: id}, lines, terminal.DefaultSnapshotBytes)
	if errors.Is(err, terminal.ErrNotFound) {
		return nil, &app.Error{Status: 404, Message: "Terminal session not found"}
	}
	return snap, err
}

func (q *peerRequest) closeTerminal(_ http.ResponseWriter, r *http.Request) (any, error) {
	agent, session := r.PathValue("id"), r.URL.Query().Get("sessionId")
	if q.policy.readOnly || q.actor.draining {
		return nil, os.ErrPermission
	}
	if session != "" {
		if _, err := q.target(r.Context(), "session", session); err != nil {
			return nil, err
		}
	}
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 16<<10)).Decode(&req); err != nil {
		return nil, &app.Error{Status: 400, Message: "Invalid terminal close request"}
	}
	if len(req.IDs) == 0 || len(req.IDs) > 4 {
		return nil, &app.Error{Status: 400, Message: "Invalid terminal IDs"}
	}
	for _, id := range req.IDs {
		if !validPeerTerminalID(id) {
			return nil, &app.Error{Status: 400, Message: "Invalid terminal ID"}
		}
	}
	for _, id := range req.IDs {
		q.host.App.Terminals.Terminate(terminal.Key{Agent: agent, Conversation: session, ID: id})
	}
	return map[string]bool{"closed": true}, nil
}

func (q *peerRequest) terminal(w http.ResponseWriter, r *http.Request) (any, error) {
	params := r.URL.Query()
	agent, session, id := r.PathValue("id"), params.Get("sessionId"), params.Get("terminalId")
	if !validPeerTerminalID(id) {
		return nil, &app.Error{Status: 400, Message: "Invalid terminal ID"}
	}
	if q.policy.readOnly || q.actor.draining {
		return nil, os.ErrPermission
	}
	if session != "" {
		if _, err := q.target(r.Context(), "session", session); err != nil {
			return nil, err
		}
	}
	dirs, release, err := q.host.App.UseScope(r.Context(), agent, session, "", true)
	if err != nil {
		return nil, err
	}
	rootID := params.Get("root")
	if rootID == "" {
		rootID = dirs.PrimaryRootID
	}
	root, err := workspace.Root(dirs, rootID)
	dataDir, dirErr := workspace.Canonical(q.host.App.Store.Dir)
	if err != nil || dirErr != nil || !workspace.PeerAllowsRoot(root, dataDir) {
		release()
		return nil, os.ErrPermission
	}
	// Share the same terminal namespace as local desktop sessions so Desktop,
	// Hub Web, and Mobile can discover, observe, and seamlessly reattach.
	key := terminal.Key{Agent: agent, Conversation: session, ID: id}
	extraEnv := app.WorktreeEnvSlice(q.host.App.WorktreeEnvForPath(r.Context(), root).Env)
	q.host.App.Terminals.ServeSocket(w, r, key, root, release, nil, terminal.SocketOptions{Shell: true, ExtraEnv: extraEnv, CheckOrigin: func(r *http.Request) bool { return r.Header.Get("Origin") == "" }, Allowed: func(ctx context.Context) bool {
		policy, e := q.host.peerPolicy(ctx, q.actor)
		if e != nil || !policy.level.Allows(p.AccessAdmin) || policy.readOnly {
			return false
		}
		_, e = q.target(ctx, "agent", agent)
		if e == nil && session != "" {
			_, e = q.target(ctx, "session", session)
		}
		return e == nil
	}})
	return nil, nil
}
