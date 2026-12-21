package terminal

import (
	"bytes"
	"context"
	"sync"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/parser"
)

const (
	OutputFrameBytes = 16 << 10
	historyBytes     = 2 << 20
	historyFrames    = 4096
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

type Viewer struct {
	clientID      string
	clientType    string // "desktop" | "mobile"
	mode          string // "control" | "observe" (guarded by Session.mu)
	requestedSize Size   // guarded by Session.mu
	next          int64  // next Seq to deliver (1-based, guarded by Session.mu)
	replay        int64  // inclusive Seq boundary for initial replay; -1 once ready
	StartSeq      int64  // Seq immediately before replay start
	Size          Size
	Trimmed       bool
	Incremental   bool
	Generation    string
	skipPrefix    bool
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
	parser       *ansi.Parser // state at the beginning of the retained bytes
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

func (s *Session) attachLocked(opts AttachOptions, reqSize Size) *Viewer {
	h := &s.history
	h.align()

	canIncremental := opts.AfterSeq > 0 &&
		(opts.Generation == "" || opts.Generation == s.generation) &&
		opts.AfterSeq >= h.first-1 &&
		opts.AfterSeq <= h.end()

	v := &Viewer{
		clientID:      opts.ClientID,
		clientType:    opts.ClientType,
		mode:          opts.Mode,
		requestedSize: reqSize,
		Generation:    s.generation,
		kicked:        make(chan struct{}),
	}
	if canIncremental {
		v.next = opts.AfterSeq + 1
		v.replay = h.end()
		v.StartSeq = opts.AfterSeq
		v.Size = h.sizeAt(opts.AfterSeq, s.size)
		v.Trimmed = false
		v.Incremental = true
		v.skipPrefix = false
	} else {
		v.next = h.first
		v.replay = h.end()
		v.StartSeq = h.first - 1
		v.Size = h.size
		v.Trimmed = h.first > 1
		v.Incremental = false
		v.skipPrefix = h.parser != nil && h.parser.State() != parser.GroundState
	}

	s.viewers[v] = struct{}{}
	s.signalLocked()
	return v
}

func (s *Session) signalLocked() {
	close(s.changed)
	s.changed = make(chan struct{})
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

// record appends a frame to the bounded ring buffer without ever blocking on a
// slow viewer. Viewers that fall behind history.first automatically resync on
// their next read instead of stalling the PTY child process.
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
	}
	if size.Cols == 0 && len(data) > 0 {
		s.osc.feed(data)
	}
	h := &s.history
	// Coalesce tiny unread chunks into the tail frame (up to OutputFrameBytes)
	// so bursts of small writes (e.g. shell loops) neither inflate frame counts
	// nor trigger unnecessary WebSocket ack round-trips.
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
				for len(h.frames) > 1 && h.bytes+len(data) > historyBytes {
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
	for len(h.frames) > 0 && (len(h.frames) >= historyFrames || h.bytes+len(data) > historyBytes) {
		h.drop()
	}
	h.frames = append(h.frames, Output{Seq: h.nextSeq(), Data: data, Size: s.size})
	h.bytes += len(data)
	s.updatedAt = time.Now()
	s.signalLocked()
	return true
}

func (h *outputHistory) drop() {
	if h.parser == nil {
		h.parser = ansi.NewParser()
		h.parser.SetDataSize(1024)
	}
	h.parser.Parse(h.frames[0].Data)
	h.trimFirst(len(h.frames[0].Data))
}

func (h *outputHistory) trimFirst(n int) {
	h.bytes -= n
	frame := &h.frames[0]
	if n < len(frame.Data) {
		frame.Data = frame.Data[n:]
		return
	}
	h.size = frame.Size
	*frame = Output{}
	h.frames = h.frames[1:]
	h.first++
}

func (h *outputHistory) align() {
	for h.parser != nil && h.parser.State() != parser.GroundState && len(h.frames) > 0 {
		h.dropPrefix()
	}
}

func (h *outputHistory) dropPrefix() {
	data := h.frames[0].Data
	for i, b := range data {
		h.parser.Advance(b)
		if h.parser.State() == parser.GroundState {
			h.trimFirst(i + 1)
			return
		}
	}
	h.trimFirst(len(data))
}

// Next returns the next ordered frame for viewer v.
//   - resync=true means v fell behind the ring buffer and was reset to the
//     current retained head; the caller should emit a fresh replay header.
//   - ready=true marks the transition from replay to live output.
//   - frame=nil (with ready=false, resync=false) indicates exit, cancellation,
//     closing, or viewer replacement.
func (s *Session) Next(ctx context.Context, v *Viewer) (frame *Output, ready bool, resync bool) {
	for ctx.Err() == nil {
		s.mu.Lock()
		select {
		case <-s.Closing:
			s.mu.Unlock()
			return nil, false, false
		case <-v.kicked:
			s.mu.Unlock()
			return nil, false, false
		default:
		}
		h := &s.history
		if v.next < h.first {
			h.align()
			v.next = h.first
			v.replay = h.end()
			v.StartSeq = h.first - 1
			v.Size = h.size
			v.Trimmed = h.first > 1
			v.Incremental = false
			v.skipPrefix = h.parser != nil && h.parser.State() != parser.GroundState
			s.mu.Unlock()
			return nil, false, true
		}
		if v.skipPrefix {
			h.align()
			if v.next < h.first {
				v.next = h.first
				v.StartSeq = h.first - 1
				v.Size = h.size
			}
			v.skipPrefix = h.parser != nil && h.parser.State() != parser.GroundState
		}
		if v.replay >= 0 && v.next > v.replay {
			v.replay = -1
			s.mu.Unlock()
			return nil, true, false
		}
		if v.next <= h.end() {
			f := h.frames[v.next-h.first]
			if f.Seq > h.maxDelivered {
				h.maxDelivered = f.Seq
			}
			v.next++
			s.mu.Unlock()
			return &f, false, false
		}
		changed, exited := s.changed, s.exited
		s.mu.Unlock()
		if exited {
			break
		}
		select {
		case <-changed:
		case <-v.kicked:
			return nil, false, false
		case <-ctx.Done():
		case <-s.Closing:
			return nil, false, false
		}
	}
	return nil, false, false
}
