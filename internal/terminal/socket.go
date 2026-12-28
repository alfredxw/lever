package terminal

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type SocketOptions struct {
	Shell, OutputOnly bool
	ExtraEnv          []string
	CheckOrigin       func(*http.Request) bool
	Allowed           func(context.Context) bool
}

// ServeSocket attaches the xterm WebSocket protocol to an authenticated
// workspace. Disconnecting a remote viewer detaches it without terminating the
// underlying shell; Allowed continuously guards that viewer's authorization.
func (m *Manager) ServeSocket(w http.ResponseWriter, r *http.Request, key Key, cwd string, release func(), scopeErr error, options SocketOptions) {
	defer func() {
		if release != nil {
			release()
		}
	}()
	query := r.URL.Query()
	cols, _ := strconv.Atoi(query.Get("cols"))
	rows, _ := strconv.Atoi(query.Get("rows"))
	if !ValidSize(cols, rows) {
		http.Error(w, "Invalid terminal size", http.StatusBadRequest)
		return
	}
	if options.CheckOrigin != nil && !options.CheckOrigin(r) {
		http.Error(w, "Origin not allowed", http.StatusForbidden)
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true, // Origin already validated by options.CheckOrigin above.
	})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	writeJSON := func(parent context.Context, v any, timeout time.Duration) error {
		wctx, cancel := context.WithTimeout(parent, timeout)
		defer cancel()
		return wsjson.Write(wctx, conn, v)
	}
	if scopeErr != nil {
		_ = writeJSON(r.Context(), map[string]any{"type": "error", "message": scopeErr.Error()}, 5*time.Second)
		return
	}
	afterSeq, _ := strconv.ParseInt(query.Get("afterSeq"), 10, 64)
	if afterSeq < 0 {
		afterSeq = 0
	}
	proto, _ := strconv.Atoi(query.Get("proto"))
	mode := query.Get("mode")
	if options.OutputOnly {
		mode = "observe"
	}
	attachOpts := AttachOptions{
		Start:          options.Shell && query.Get("start") == "1",
		ClientID:       query.Get("clientId"),
		ClientType:     query.Get("clientType"),
		Mode:           mode,
		AfterSeq:       afterSeq,
		Generation:     query.Get("generation"),
		Proto:          proto,
		InitialCommand: query.Get("initialCommand"),
		ExtraEnv:       options.ExtraEnv,
	}
	session, viewer, started, err := m.AttachWithOptions(key, cwd, cols, rows, attachOpts, release)
	if err != nil {
		kind := "error"
		if errors.Is(err, ErrBusy) {
			kind = "busy"
		}
		_ = writeJSON(r.Context(), map[string]any{"type": kind, "message": err.Error()}, 5*time.Second)
		return
	}
	if session == nil {
		_ = writeJSON(r.Context(), map[string]string{"type": "ended"}, 5*time.Second)
		return
	}
	if started {
		release = nil
	} else if release != nil {
		release()
		release = nil
	}
	defer m.Detach(key, session, viewer)
	serveTerminal(r.Context(), conn, session, viewer, options.OutputOnly, options.Allowed)
}

// An attachment reads replay and live frames from the session.
// Each rendered binary frame returns a credit to the current connection only.
func serveTerminal(parent context.Context, conn *websocket.Conn, session *Session, viewer *Viewer, outputOnly bool, allowed func(context.Context) bool) {
	conn.SetReadLimit(256 << 10)
	ctx, cancel := context.WithCancel(parent)
	finished := make(chan struct{})
	ready := make(chan struct{})
	var readyOnce sync.Once
	credits := make(chan struct{}, 8)
	for range cap(credits) {
		credits <- struct{}{}
	}
	writeJSON := func(v any) error {
		wctx, wcancel := context.WithTimeout(ctx, 10*time.Second)
		defer wcancel()
		return wsjson.Write(wctx, conn, v)
	}
	writeBinary := func(data []byte) error {
		wctx, wcancel := context.WithTimeout(ctx, 10*time.Second)
		defer wcancel()
		return conn.Write(wctx, websocket.MessageBinary, data)
	}
	sendReplay := func(resync bool) error {
		payload := map[string]any{
			"type":           "replay",
			"cols":           viewer.Size.Cols,
			"rows":           viewer.Size.Rows,
			"trimmed":        viewer.Trimmed,
			"incremental":    viewer.Incremental,
			"generation":     viewer.Generation,
			"seq":            viewer.StartSeq,
			"mode":           session.ViewerMode(viewer),
			"controllerType": session.ControllerType(),
			"viewerCount":    session.ViewerCount(),
		}
		if viewer.Restored {
			payload["restored"] = true
		}
		if resync {
			payload["resync"] = true
		}
		return writeJSON(payload)
	}
	go func() {
		defer close(finished)
		defer func() {
			select {
			case <-session.Closing:
				_ = conn.Close(websocket.StatusNormalClosure, "terminal ended")
			default:
				_ = conn.CloseNow()
			}
		}()
		size := viewer.Size
		lastSeq := viewer.StartSeq
		if err := sendReplay(false); err != nil {
			return
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-session.Closing:
				return
			case <-viewer.Kicked():
				return
			case <-credits:
			}
			frame, state, replayed, resync := session.Next(ctx, viewer)
			if resync {
				returnCredit(credits)
				size = viewer.Size
				lastSeq = viewer.StartSeq
				if err := sendReplay(true); err != nil {
					return
				}
				continue
			}
			if replayed {
				returnCredit(credits)
				readyOnce.Do(func() { close(ready) })
				if err := writeJSON(map[string]any{
					"type":           "ready",
					"cwd":            session.Directory(),
					"seq":            lastSeq,
					"generation":     viewer.Generation,
					"mode":           session.ViewerMode(viewer),
					"controllerType": session.ControllerType(),
					"viewerCount":    session.ViewerCount(),
					"cols":           size.Cols,
					"rows":           size.Rows,
				}); err != nil {
					return
				}
				continue
			}
			if state != nil {
				returnCredit(credits)
				payload := map[string]any{
					"type":           "state",
					"mode":           state.Mode,
					"controllerType": state.ControllerType,
					"viewerCount":    state.ViewerCount,
					"cols":           state.Cols,
					"rows":           state.Rows,
					"cwd":            state.Cwd,
				}
				if state.LastCommand != "" {
					payload["lastCommand"] = state.LastCommand
				}
				if state.LastExitCode != nil {
					payload["lastExitCode"] = *state.LastExitCode
				}
				if err := writeJSON(payload); err != nil {
					return
				}
				continue
			}
			if frame == nil {
				if ctx.Err() == nil {
					select {
					case <-session.Closing:
					case <-viewer.Kicked():
					default:
						_ = writeJSON(map[string]any{"type": "exit", "code": session.ExitCode()})
					}
				}
				return
			}
			lastSeq = frame.Seq
			if len(frame.Data) == 0 {
				size = frame.Size
				if err := writeJSON(map[string]any{"type": "size", "cols": size.Cols, "rows": size.Rows, "seq": frame.Seq}); err != nil {
					return
				}
				returnCredit(credits)
				continue
			}
			if frame.Size != size {
				size = frame.Size
				if err := writeJSON(map[string]any{"type": "size", "cols": size.Cols, "rows": size.Rows}); err != nil {
					return
				}
			}
			if err := writeBinary(frame.Data); err != nil {
				return
			}
		}
	}()
	go func() {
		pingTicker := time.NewTicker(15 * time.Second)
		defer pingTicker.Stop()
		var authC <-chan time.Time
		if allowed != nil {
			authTicker := time.NewTicker(2 * time.Second)
			defer authTicker.Stop()
			authC = authTicker.C
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-viewer.Kicked():
				cancel()
				_ = conn.CloseNow()
				return
			case <-authC:
				if !allowed(ctx) {
					cancel()
					_ = conn.CloseNow()
					return
				}
			case <-pingTicker.C:
				if allowed != nil && !allowed(ctx) {
					cancel()
					_ = conn.CloseNow()
					return
				}
				pctx, pcancel := context.WithTimeout(ctx, 10*time.Second)
				err := conn.Ping(pctx)
				pcancel()
				if err != nil {
					cancel()
					_ = conn.CloseNow()
					return
				}
			}
		}
	}()
	defer func() {
		cancel()
		_ = conn.CloseNow()
		<-finished
	}()
	for {
		kind, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		writable := false
		select {
		case <-ready:
			writable = true
		default:
		}
		if kind == websocket.MessageBinary {
			if outputOnly || !writable || !session.Input(ctx, viewer, data) {
				return
			}
			continue
		}
		var message struct {
			Type    string `json:"type"`
			Command string `json:"command"`
			Size
		}
		if json.Unmarshal(data, &message) != nil {
			return
		}
		switch message.Type {
		case "ack":
			returnCredit(credits)
		case "resize":
			if !writable || !ValidSize(message.Cols, message.Rows) || !session.ResizeFor(viewer, message.Cols, message.Rows) {
				return
			}
		case "control":
			if outputOnly || !writable {
				continue
			}
			if ValidSize(message.Cols, message.Rows) {
				session.ResizeFor(viewer, message.Cols, message.Rows)
			}
			session.SetMode(viewer, "control")
		case "observe":
			if !writable {
				continue
			}
			session.SetMode(viewer, "observe")
		case "init":
			if outputOnly || !writable || message.Command == "" {
				continue
			}
			if session.ViewerMode(viewer) == "control" {
				session.QueueInitialCommand(message.Command)
			}
		default:
			return
		}
	}
}

func returnCredit(credits chan struct{}) {
	select {
	case credits <- struct{}{}:
	default:
	}
}
