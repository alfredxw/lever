package terminal

import (
	"bytes"
	"context"
	"sync"
	"time"
)

const (
	OutputFrameBytes   = 16 << 10
	deltaHistoryBytes  = 1 << 20
	deltaHistoryFrames = 2048
)

type Size struct {
	Cols int `json:"cols"`
	Rows int `json:"rows"`
}

type Output struct {
	Seq  int64
	Data []byte
	Size Size // PTY geometry for Data, or the new size when Data is empty
}

// SessionState carries live cross-client coordination metadata broadcast to
// protocol v3 viewers whenever control, viewer count, geometry, cwd, or last
// command metadata changes.
type SessionState struct {
	Mode           string `json:"mode"`
	ControllerType string `json:"controllerType,omitempty"`
	ViewerCount    int    `json:"viewerCount"`
	Cols           int    `json:"cols"`
	Rows           int    `json:"rows"`
	Cwd            string `json:"cwd,omitempty"`
	LastCommand    string `json:"lastCommand,omitempty"`
	LastExitCode   *int   `json:"lastExitCode,omitempty"`
}

type Viewer struct {
	clientID      string
	clientType    string // "desktop" | "web" | "mobile"
	mode          string // "control" | "observe" (guarded by Session.mu)
	proto         int    // 0/2 = legacy, 3 = state broadcasts + init command
	requestedSize Size   // guarded by Session.mu
	next          int64  // next Seq to deliver (1-based, guarded by Session.mu)
	replay        int64  // inclusive Seq boundary for initial replay; -1 once ready
	replayBuf     []byte // rendered VT snapshot bytes queued for full replay / resync
	resyncing     bool   // true from resync trigger until post-resync ready
	lastStateVer  uint64 // last delivered Session.stateVer
	StartSeq      int64  // Seq immediately before replay start
	Size          Size
	Trimmed       bool
	Incremental   bool
	Restored      bool
	Generation    string
	kicked        chan struct{}
	kickOnce      sync.Once
}

func (v *Viewer) kick() {
	v.kickOnce.Do(func() { close(v.kicked) })
}

func (v *Viewer) Kicked() <-chan struct{} { return v.kicked }

func (s *Session) ViewerMode(v *Viewer) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return v.mode
}

type outputHistory struct {
	frames       []Output
	first        int64 // 1-based Seq of frames[0] (or next Seq when empty)
	maxDelivered int64 // highest Seq ever delivered to any viewer; <= this is immutable
	bytes        int
	size         Size
}

func (h *outputHistory) end() int64     { return h.first + int64(len(h.frames)) - 1 }
func (h *outputHistory) nextSeq() int64 { return h.first + int64(len(h.frames)) }

func (h *outputHistory) sizeAt(seq int64, fallback Size) Size {
	if seq <= h.first-1 {
		return h.size
	}
	if seq >= h.end() {
		return fallback
	}
	idx := int(seq - h.first)
	if idx >= 0 && idx < len(h.frames) {
		return h.frames[idx].Size
	}
	return fallback
}

func (h *outputHistory) drop() {
	frame := &h.frames[0]
	h.bytes -= len(frame.Data)
	h.size = frame.Size
	*frame = Output{}
	h.frames = h.frames[1:]
	h.first++
}

func (s *Session) attachLocked(opts AttachOptions, reqSize Size) *Viewer {
	h := &s.history
	canIncremental := opts.AfterSeq > 0 &&
		(opts.Generation == "" || opts.Generation == s.generation) &&
		opts.AfterSeq >= h.first-1 &&
		opts.AfterSeq <= h.end()

	mode := resolveAttachMode(opts.Mode, opts.ClientType, s.controller != nil)
	v := &Viewer{
		clientID:      opts.ClientID,
		clientType:    opts.ClientType,
		mode:          mode,
		proto:         opts.Proto,
		requestedSize: reqSize,
		Generation:    s.generation,
		Restored:      s.restored,
		lastStateVer:  s.stateVer,
		kicked:        make(chan struct{}),
	}
	if canIncremental {
		v.next = opts.AfterSeq + 1
		v.replay = h.end()
		v.StartSeq = opts.AfterSeq
		v.Size = h.sizeAt(opts.AfterSeq, s.size)
		v.Trimmed = false
		v.Incremental = true
	} else {
		snapSeq := h.end()
		v.replayBuf = s.screen.RenderReplay()
		v.next = snapSeq + 1
		v.replay = snapSeq
		v.StartSeq = snapSeq
		v.Size = s.size
		v.Trimmed = s.screen.WasTrimmed() || h.first > 1
		v.Incremental = false
	}

	s.viewers[v] = struct{}{}
	s.stateVer++
	s.signalLocked()
	return v
}

func (s *Session) signalLocked() {
	close(s.changed)
	s.changed = make(chan struct{})
}

func (s *Session) viewerStateLocked(v *Viewer) SessionState {
	controllerType := ""
	if s.controller != nil {
		controllerType = s.controller.clientType
	}
	return SessionState{
		Mode:           v.mode,
		ControllerType: controllerType,
		ViewerCount:    len(s.viewers),
		Cols:           s.size.Cols,
		Rows:           s.size.Rows,
		Cwd:            s.screen.Cwd(),
		LastCommand:    s.screen.lastCommand,
		LastExitCode:   cloneIntPtr(s.screen.lastExitCode),
	}
}

func (s *Session) readOutput(onExit func()) {
	defer close(s.readDone)
	var buffer [OutputFrameBytes]byte
	for {
		n, err := s.Pty.Read(buffer[:])
		if n > 0 && !s.record(bytes.Clone(buffer[:n]), Size{}) {
			return
		}
		if err != nil {
			<-s.done
			s.closePTY()
			s.mu.Lock()
			s.exited = true
			s.updatedAt = time.Now()
			s.signalLocked()
			s.mu.Unlock()
			if onExit != nil {
				onExit()
			}
			return
		}
	}
}

// record mirrors output into the headless VT emulator and appends a delta frame
// to the bounded ring buffer without ever blocking on a slow viewer.
func (s *Session) record(data []byte, size Size) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.Closing:
		return false
	default:
	}
	if size.Cols != 0 {
		if s.exited || size == s.size {
			return true
		}
		if err := s.Pty.Resize(size.Cols, size.Rows); err != nil {
			return false
		}
		s.size = size
		s.screen.Resize(size.Cols, size.Rows)
		s.stateVer++
	}
	if size.Cols == 0 && len(data) > 0 {
		s.screen.Write(data)
		s.noteOutputActivityLocked()
	}
	h := &s.history
	// Coalesce tiny unread chunks into the tail frame (up to OutputFrameBytes)
	// so bursts of small writes neither inflate frame counts nor trigger
	// unnecessary WebSocket ack round-trips.
	if size.Cols == 0 && len(data) > 0 && len(h.frames) > 0 {
		last := &h.frames[len(h.frames)-1]
		if last.Seq > h.maxDelivered && len(last.Data) > 0 && last.Size == s.size && len(last.Data)+len(data) <= OutputFrameBytes {
			canCoalesce := true
			for v := range s.viewers {
				if v.next > last.Seq || v.replay == last.Seq {
					canCoalesce = false
					break
				}
			}
			if canCoalesce {
				for len(h.frames) > 1 && h.bytes+len(data) > deltaHistoryBytes {
					h.drop()
				}
				last = &h.frames[len(h.frames)-1]
				last.Data = append(last.Data, data...)
				h.bytes += len(data)
				s.updatedAt = time.Now()
				s.signalLocked()
				return true
			}
		}
	}
	for len(h.frames) > 0 && (len(h.frames) >= deltaHistoryFrames || h.bytes+len(data) > deltaHistoryBytes) {
		h.drop()
	}
	h.frames = append(h.frames, Output{Seq: h.nextSeq(), Data: data, Size: s.size})
	h.bytes += len(data)
	s.updatedAt = time.Now()
	s.signalLocked()
	return true
}

// Next returns the next ordered frame or state update for viewer v.
//   - resync=true means v fell behind the delta ring and was reset to a fresh
//     rendered VT screen snapshot; the caller should emit a fresh replay header.
//   - ready=true marks the transition from replay to live output.
//   - state!=nil carries an updated control/viewerCount/cwd snapshot for proto>=3.
//   - all zero values indicate exit, cancellation, closing, or viewer replacement.
func (s *Session) Next(ctx context.Context, v *Viewer) (frame *Output, state *SessionState, ready bool, resync bool) {
	for ctx.Err() == nil {
		s.mu.Lock()
		select {
		case <-s.Closing:
			s.mu.Unlock()
			return nil, nil, false, false
		case <-v.kicked:
			s.mu.Unlock()
			return nil, nil, false, false
		default:
		}
		if len(v.replayBuf) > 0 {
			n := min(len(v.replayBuf), OutputFrameBytes)
			chunk := v.replayBuf[:n]
			v.replayBuf = v.replayBuf[n:]
			if len(v.replayBuf) == 0 {
				v.replayBuf = nil
			}
			sz := v.Size
			seq := v.StartSeq
			s.mu.Unlock()
			return &Output{Seq: seq, Data: chunk, Size: sz}, nil, false, false
		}
		h := &s.history
		if v.next < h.first {
			snapSeq := h.end()
			v.replayBuf = s.screen.RenderReplay()
			v.next = snapSeq + 1
			v.replay = snapSeq
			v.resyncing = true
			v.StartSeq = snapSeq
			v.Size = s.size
			v.Trimmed = s.screen.WasTrimmed() || h.first > 1
			v.Incremental = false
			v.Restored = false
			s.mu.Unlock()
			return nil, nil, false, true
		}
		if v.replay >= 0 && v.next > v.replay {
			v.replay = -1
			v.resyncing = false
			v.lastStateVer = s.stateVer
			s.mu.Unlock()
			return nil, nil, true, false
		}
		if v.proto >= 3 && v.replay < 0 && v.lastStateVer < s.stateVer {
			st := s.viewerStateLocked(v)
			v.lastStateVer = s.stateVer
			s.mu.Unlock()
			return nil, &st, false, false
		}
		if v.next <= h.end() {
			f := h.frames[v.next-h.first]
			if f.Seq > h.maxDelivered {
				h.maxDelivered = f.Seq
			}
			// Strip historical VT query sequences during incremental replay so
			// reconnecting viewers cannot inject phantom responses into the PTY.
			if v.replay >= 0 && len(f.Data) > 0 {
				f.Data = stripVTQueries(f.Data)
			}
			v.next++
			s.mu.Unlock()
			return &f, nil, false, false
		}
		changed, exited := s.changed, s.exited
		s.mu.Unlock()
		if exited {
			break
		}
		select {
		case <-changed:
		case <-v.kicked:
			return nil, nil, false, false
		case <-ctx.Done():
		case <-s.Closing:
			return nil, nil, false, false
		}
	}
	return nil, nil, false, false
}
