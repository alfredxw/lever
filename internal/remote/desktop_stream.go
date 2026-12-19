package remote

import (
	"context"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	p "lever/internal/remoteproto"
)

// A low-rate picture stream can only attach to an existing desktop lease.
// Keep media off the shell's policy/stop queue and bind each new transport
// to a fresh, single-use key delivered exclusively over the shell socket.
type desktopStream struct {
	key    string
	ctx    context.Context
	cancel context.CancelFunc
	local  chan *websocket.Conn
}

func (q *peerRequest) streamSessionLocked(id string) *desktopSession {
	b := &q.host.desktop
	s := b.active
	if s == nil || s.id != id || !s.sameController(q.actor) || !s.frames ||
		s.ctx.Err() != nil || s.readOnly != q.policy.readOnly || b.shell == nil || b.shell.caps.Locked || !b.shell.caps.Capture {
		return nil
	}
	return s
}

func (q *peerRequest) attachStream(id string) *desktopStream {
	b := &q.host.desktop
	b.mu.Lock()
	defer b.mu.Unlock()
	s := q.streamSessionLocked(id)
	if s == nil {
		return nil
	}
	if s.stream != nil {
		s.stream.cancel()
	}
	ctx, cancel := context.WithCancel(s.ctx)
	stream := &desktopStream{key: p.NewID(), ctx: ctx, cancel: cancel, local: make(chan *websocket.Conn, 1)}
	s.stream = stream
	b.sendLocked(desktopMessage{Type: "stream", ID: s.id, Channel: stream.key})
	return stream
}

// connectStream runs behind the same native-only bearer check as DesktopShell.
func (b *desktopBridge) connectStream(w http.ResponseWriter, r *http.Request, key string) {
	b.mu.Lock()
	var stream *desktopStream
	if s := b.active; s != nil && s.stream != nil && s.stream.key == key && s.stream.ctx.Err() == nil {
		stream = s.stream
		stream.key = ""
	}
	b.mu.Unlock()
	if stream == nil {
		http.Error(w, "inactive desktop", http.StatusForbidden)
		return
	}
	defer stream.cancel()
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(1 << 20)
	stream.local <- ws
	<-stream.ctx.Done()
}

func (q *peerRequest) desktopStream(w http.ResponseWriter, r *http.Request) (any, error) {
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") || r.Header.Get("Origin") != "" {
		return nil, os.ErrPermission
	}
	if _, err := q.desktopController(r.Context()); err != nil {
		return nil, err
	}
	clearPeerSocketDeadlines(w)
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return nil, nil
	}
	defer ws.CloseNow()
	ws.SetReadLimit(128 << 10)
	var hello struct {
		ID string `json:"id"`
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	err = wsjson.Read(ctx, ws, &hello)
	cancel()
	if err != nil {
		return nil, nil
	}
	stream := q.attachStream(hello.ID)
	if stream == nil {
		_ = ws.Close(4403, "desktop_stopped")
		return nil, nil
	}
	defer stream.cancel()
	select {
	case <-stream.ctx.Done():
	case <-time.After(5 * time.Second):
	case local := <-stream.local:
		done := make(chan struct{})
		go func() {
			defer close(done)
			stream.pipe(ws, local, false)
		}()
		stream.pipe(local, ws, true)
		<-done
	}
	return nil, nil
}

func (s *desktopStream) pipe(from, to *websocket.Conn, images bool) {
	defer s.cancel()
	for {
		kind, data, err := from.Read(s.ctx)
		if err != nil || (!images && kind != websocket.MessageText) {
			return
		}
		ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
		err = to.Write(ctx, kind, data)
		cancel()
		if err != nil {
			return
		}
	}
}
