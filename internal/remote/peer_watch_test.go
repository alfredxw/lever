package remote

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	cgo "github.com/centrifugal/centrifuge-go"
	"lever/internal/eventstream"
	"lever/internal/realtime"
	p "lever/internal/remoteproto"
	"lever/internal/workspace"
)

func TestPeerWorkspaceWatchAuthorizationAndFiltering(t *testing.T) {
	// 1. AccessChat peer must be rejected from subscribing to workspace watch channel.
	chatHost, chatActor, _ := setupPeerTestHost(t, p.AccessChat)
	chatSrv, _ := startPeerRealtimeServer(t, chatHost, chatActor)
	chatClient := cgo.NewJsonClient("ws"+strings.TrimPrefix(chatSrv.URL, "http"), cgo.Config{})
	defer chatClient.Close()

	chatErrCh := make(chan error, 1)
	chatSub, err := chatClient.NewSubscription(realtime.NodeWorkspaceChannel(chatHost.App.Store.DeviceID, "agent-a"))
	if err != nil {
		t.Fatal(err)
	}
	chatSub.OnError(func(e cgo.SubscriptionErrorEvent) {
		select {
		case chatErrCh <- e.Error:
		default:
		}
	})
	if err := chatSub.Subscribe(); err != nil {
		t.Fatal(err)
	}
	if err := chatClient.Connect(); err != nil {
		t.Fatal(err)
	}
	select {
	case subErr := <-chatErrCh:
		if subErr == nil {
			t.Fatal("expected permission error for AccessChat workspace watch")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for AccessChat workspace watch rejection")
	}

	// 2. AccessWorkspace peer: hidden agent is rejected; exposed agent receives
	// visible file events while sensitive .env paths are stripped by PeerAllowsPath.
	wsHost, wsActor, rootDir := setupPeerTestHost(t, p.AccessWorkspace)
	wsSrv, _ := startPeerRealtimeServer(t, wsHost, wsActor)
	wsClient := cgo.NewJsonClient("ws"+strings.TrimPrefix(wsSrv.URL, "http"), cgo.Config{})
	defer wsClient.Close()

	hiddenErrCh := make(chan error, 1)
	hiddenSub, err := wsClient.NewSubscription(realtime.NodeWorkspaceChannel(wsHost.App.Store.DeviceID, "agent-hidden"))
	if err != nil {
		t.Fatal(err)
	}
	hiddenSub.OnError(func(e cgo.SubscriptionErrorEvent) {
		select {
		case hiddenErrCh <- e.Error:
		default:
		}
	})
	if err := hiddenSub.Subscribe(); err != nil {
		t.Fatal(err)
	}

	wsReady := make(chan struct{}, 1)
	wsEvents := make(chan workspace.WorkspaceChangeEvent, 32)
	wsSub, err := wsClient.NewSubscription(realtime.NodeWorkspaceChannel(wsHost.App.Store.DeviceID, "agent-a"))
	if err != nil {
		t.Fatal(err)
	}
	wsSub.OnSubscribed(func(_ cgo.SubscribedEvent) {
		select {
		case wsReady <- struct{}{}:
		default:
		}
	})
	wsSub.OnPublication(func(e cgo.PublicationEvent) {
		var ev workspace.WorkspaceChangeEvent
		if json.Unmarshal(e.Data, &ev) == nil {
			wsEvents <- ev
		}
	})
	if err := wsSub.Subscribe(); err != nil {
		t.Fatal(err)
	}
	if err := wsClient.Connect(); err != nil {
		t.Fatal(err)
	}

	select {
	case <-wsReady:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for AccessWorkspace watch subscription")
	}
	select {
	case err := <-hiddenErrCh:
		if err == nil {
			t.Fatal("expected hidden agent workspace watch to fail")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for hidden agent rejection")
	}

	// The subscription acknowledgement precedes asynchronous OS watch setup.
	waitUntil(t, 3*time.Second, "peer workspace watcher", func() bool {
		return workspace.DefaultWatcher.IsCleanlyWatched(rootDir)
	})

	if err := os.WriteFile(filepath.Join(rootDir, ".env"), []byte("SECRET=1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootDir, "public.txt"), []byte("hello\n"), 0644); err != nil {
		t.Fatal(err)
	}

	deadline := time.After(4 * time.Second)
	for {
		select {
		case ev := <-wsEvents:
			if slices.Contains(ev.Paths, ".env") || slices.Contains(ev.Removed, ".env") {
				t.Fatalf("sensitive .env path leaked to peer subscriber: %+v", ev)
			}
			if slices.Contains(ev.Paths, "public.txt") {
				if ev.RootID != "root-1" {
					t.Fatalf("expected rootId=root-1, got %q", ev.RootID)
				}
				return
			}
		case <-deadline:
			t.Fatal("timed out waiting for public.txt workspace-changed event over peer realtime")
		}
	}
}

func TestPeerWorkspaceWatchSSEEndpoint(t *testing.T) {
	wsHost, wsActor, rootDir := setupPeerTestHost(t, p.AccessWorkspace)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wsHost.servePeer(w, r, wsActor)
	}))
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/peer/v1/agents/agent-a/watch", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /peer/v1/agents/agent-a/watch status = %d, want 200", resp.StatusCode)
	}

	waitUntil(t, 3*time.Second, "SSE workspace watcher", func() bool {
		return workspace.DefaultWatcher.IsCleanlyWatched(rootDir)
	})
	if err := os.WriteFile(filepath.Join(rootDir, ".env"), []byte("TOKEN=abc\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootDir, "sse-check.txt"), []byte("ok\n"), 0644); err != nil {
		t.Fatal(err)
	}

	gotPublic := false
	err = eventstream.Consume(ctx, resp.Body, func(rec eventstream.Record) error {
		if len(rec.Data) == 0 {
			return nil
		}
		var ev workspace.WorkspaceChangeEvent
		if json.Unmarshal(rec.Data, &ev) != nil {
			return nil
		}
		if slices.Contains(ev.Paths, ".env") {
			t.Errorf("SSE watch leaked .env: %+v", ev)
		}
		if slices.Contains(ev.Paths, "sse-check.txt") {
			gotPublic = true
			cancel()
		}
		return ctx.Err()
	})
	if !gotPublic {
		t.Fatalf("did not receive sse-check.txt over SSE watch stream (err=%v)", err)
	}
}
