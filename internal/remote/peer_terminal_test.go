//go:build !windows

package remote

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/google/uuid"

	p "lever/internal/remoteproto"
	"lever/internal/terminal"
)

func dialPeerTerminal(t *testing.T, srv *httptest.Server, path string) *websocket.Conn {
	t.Helper()
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + path
	conn, resp, err := websocket.Dial(t.Context(), url, nil)
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("dial %s failed (status=%d): %v", path, status, err)
	}
	conn.SetReadLimit(4 << 20)
	t.Cleanup(func() { _ = conn.CloseNow() })
	return conn
}

func waitPeerTerminalReady(t *testing.T, conn *websocket.Conn) (seq int64, gen string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		kind, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if kind == websocket.MessageBinary {
			_ = wsjson.Write(ctx, conn, map[string]string{"type": "ack"})
			continue
		}
		var msg struct {
			Type       string `json:"type"`
			Seq        int64  `json:"seq"`
			Generation string `json:"generation"`
		}
		if err := json.Unmarshal(data, &msg); err != nil {
			t.Fatal(err)
		}
		if msg.Type == "ready" {
			return msg.Seq, msg.Generation
		}
		if msg.Type == "error" || msg.Type == "ended" || msg.Type == "busy" {
			t.Fatalf("unexpected control frame before ready: %s", data)
		}
	}
}

func readPeerTerminalUntil(t *testing.T, conn *websocket.Conn, marker string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	var out strings.Builder
	for {
		kind, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("terminal closed before %q: %v (output=%q)", marker, err, out.String())
		}
		if kind == websocket.MessageBinary {
			out.Write(data)
			_ = wsjson.Write(ctx, conn, map[string]string{"type": "ack"})
			if strings.Contains(out.String(), marker) {
				return out.String()
			}
			continue
		}
		var msg struct{ Type string }
		if err := json.Unmarshal(data, &msg); err == nil && (msg.Type == "ended" || msg.Type == "error" || msg.Type == "exit") {
			t.Fatalf("terminal ended before %q: %s (output=%q)", marker, data, out.String())
		}
	}
}

func TestPeerTerminalSurvivesDisconnectSharesSpaceAndExplicitDelete(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("HISTFILE", "/dev/null")

	h, actor, _ := setupPeerTestHost(t, p.AccessAdmin)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.servePeer(w, r, actor)
	}))
	defer srv.Close()

	// 1. Both bare UUID and legacy "terminal:<uuid>" IDs are accepted.
	termID := uuid.NewString()
	conn1 := dialPeerTerminal(t, srv, "/peer/v1/agents/agent-a/terminal?terminalId="+termID+"&start=1&cols=90&rows=30&clientId=mob-1&clientType=mobile")
	waitPeerTerminalReady(t, conn1)

	if err := conn1.Write(t.Context(), websocket.MessageBinary, []byte("stty -echo; printf 'INIT_' && printf 'READY\\n'\r")); err != nil {
		t.Fatal(err)
	}
	readPeerTerminalUntil(t, conn1, "INIT_READY")
	if err := conn1.Write(t.Context(), websocket.MessageBinary, []byte("export PEER_KEPT=alive; printf 'PID:%s:OK\\n' $$\r")); err != nil {
		t.Fatal(err)
	}
	firstOut := readPeerTerminalUntil(t, conn1, ":OK")

	// 2. Listing terminals via peer API returns the active terminal in the shared namespace.
	raw := callPeer(t, h, actor, http.MethodGet, "/peer/v1/agents/agent-a/terminals", nil, http.StatusOK)
	var summaries []terminal.Summary
	if err := json.Unmarshal(raw, &summaries); err != nil {
		t.Fatal(err)
	}
	if len(summaries) != 1 || summaries[0].ID != termID || summaries[0].Status != "running" {
		t.Fatalf("unexpected peer terminal list: %+v", summaries)
	}
	// 2b. Snapshot endpoint returns cleaned terminal tail for authorized admin peer and 404 for unknown IDs.
	snapRaw := callPeer(t, h, actor, http.MethodGet, "/peer/v1/agents/agent-a/terminals/"+termID+"/snapshot?lines=40", nil, http.StatusOK)
	var snap terminal.Snapshot
	if err := json.Unmarshal(snapRaw, &snap); err != nil {
		t.Fatal(err)
	}
	if snap.TerminalID != termID || !strings.Contains(snap.Text, "INIT_READY") {
		t.Fatalf("unexpected peer terminal snapshot: %+v", snap)
	}
	callPeer(t, h, actor, http.MethodGet, "/peer/v1/agents/agent-a/terminals/missing-id/snapshot", nil, http.StatusNotFound)
	// Local Manager.List sees the exact same terminal (no peer/ namespace split).
	localList := h.App.Terminals.List("agent-a", "")
	if len(localList) != 1 || localList[0].ID != termID {
		t.Fatalf("local List did not see peer terminal: %+v", localList)
	}

	// 3. Disconnect remote WS (simulating mobile background / network switch):
	//    PTY must survive (NOT immediately terminated or tombstoned for 30s).
	_ = conn1.CloseNow()
	time.Sleep(150 * time.Millisecond)

	conn2 := dialPeerTerminal(t, srv, "/peer/v1/agents/agent-a/terminal?terminalId="+termID+"&start=1&cols=90&rows=30&clientId=mob-1&clientType=mobile")
	waitPeerTerminalReady(t, conn2)
	if err := conn2.Write(t.Context(), websocket.MessageBinary, []byte("printf '%s:%s:REATTACHED\\n' \"$PEER_KEPT\" $$\r")); err != nil {
		t.Fatal(err)
	}
	secondOut := readPeerTerminalUntil(t, conn2, ":REATTACHED")
	if !strings.Contains(secondOut, "alive:") {
		t.Fatalf("reattached to a fresh shell instead of surviving PTY: first=%q second=%q", firstOut, secondOut)
	}

	// 4. Legacy Hub Web tab ID format ("terminal:<uuid>") is also accepted.
	legacyID := "terminal:" + uuid.NewString()
	connLegacy := dialPeerTerminal(t, srv, "/peer/v1/agents/agent-a/terminal?terminalId="+legacyID+"&start=1&cols=80&rows=24")
	waitPeerTerminalReady(t, connLegacy)
	_ = connLegacy.CloseNow()

	// 5. Explicit DELETE /peer/v1/agents/{id}/terminal terminates the terminal and tombstones it.
	callPeer(t, h, actor, http.MethodDelete, "/peer/v1/agents/agent-a/terminal", map[string][]string{"ids": {termID, legacyID}}, http.StatusOK)

	connAfterDelete := dialPeerTerminal(t, srv, "/peer/v1/agents/agent-a/terminal?terminalId="+termID+"&start=1&cols=90&rows=30")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	_, frame, err := connAfterDelete.Read(ctx)
	cancel()
	if err != nil || !strings.Contains(string(frame), `"type":"ended"`) {
		t.Fatalf("expected ended after explicit DELETE, got %q (err=%v)", frame, err)
	}

	// 6. Revoking admin access disconnects active remote viewer without erroring.
	revTermID := uuid.NewString()
	connRev := dialPeerTerminal(t, srv, "/peer/v1/agents/agent-a/terminal?terminalId="+revTermID+"&start=1&cols=80&rows=24")
	waitPeerTerminalReady(t, connRev)
	if err := h.App.Store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE remote_access SET level=? WHERE hub=? AND space=?`, p.AccessChat, actor.scope.HubID, actor.scope.SpaceID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	rctx, rcancel := context.WithTimeout(t.Context(), 5*time.Second)
	var revErr error
	for {
		_, _, revErr = connRev.Read(rctx)
		if revErr != nil {
			break
		}
	}
	timedOut := rctx.Err() != nil
	rcancel()
	if revErr == nil || timedOut {
		t.Fatalf("expected remote viewer to be disconnected after AccessAdmin revocation (err=%v, timedOut=%v)", revErr, timedOut)
	}
	h.App.Terminals.Terminate(terminal.Key{Agent: "agent-a", ID: revTermID})
}
