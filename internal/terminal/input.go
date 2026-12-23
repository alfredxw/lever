package terminal

import (
	"context"
	"strings"
	"time"
)

const (
	remoteRestoreGrace     = 250 * time.Millisecond
	promptReadyMaxWait     = 2500 * time.Millisecond
	promptReadyQuietWindow = 350 * time.Millisecond
)

type terminalWrite struct {
	viewer *Viewer // nil for internal server writes (e.g. initialCommand)
	data   []byte
}

func (s *Session) enqueueResizeLocked(size Size) {
	if size.Cols == 0 || size.Rows == 0 {
		return
	}
	sz := size
	s.pendingResize = &sz
	select {
	case s.resizeCh <- struct{}{}:
	default:
	}
}

func (s *Session) cancelRestoreTimerLocked() {
	if s.restoreTimer != nil {
		s.restoreTimer.Stop()
		s.restoreTimer = nil
	}
	s.restoreGen++
}

// claimControlLocked enforces the single-controller invariant: promoting v
// demotes any previous controller to "observe", preserves the desktop baseline
// geometry when a remote web/mobile client takes over, and notifies all viewers.
func (s *Session) claimControlLocked(v *Viewer, applyResize bool) {
	s.cancelRestoreTimerLocked()
	prev := s.controller
	if v.clientType != "desktop" && s.restoreSize.Cols == 0 {
		if prev != nil && prev.clientType == "desktop" && prev.requestedSize.Cols > 0 {
			s.restoreSize = prev.requestedSize
		} else {
			for other := range s.viewers {
				if other.clientType == "desktop" && other.requestedSize.Cols > 0 {
					s.restoreSize = other.requestedSize
					break
				}
			}
			if s.restoreSize.Cols == 0 && s.size.Cols > 0 {
				s.restoreSize = s.size
			}
		}
	} else if v.clientType == "desktop" {
		s.restoreSize = Size{}
	}

	changed := prev != v || v.mode != "control"
	if prev != nil && prev != v {
		prev.mode = "observe"
	}
	v.mode = "control"
	s.controller = v
	if changed {
		s.stateVer++
		s.signalLocked()
	}
	if applyResize && v.requestedSize.Cols > 0 && v.requestedSize != s.size {
		s.enqueueResizeLocked(v.requestedSize)
	}
}

// releaseControllerLocked restores desktop control or baseline dimensions when
// the active controller detaches or switches to observe mode.
func (s *Session) releaseControllerLocked(v *Viewer, restoreGrace time.Duration) {
	if s.controller != v {
		return
	}
	s.controller = nil
	s.cancelRestoreTimerLocked()

	// Prefer handing control back to any attached desktop viewer first, even if
	// it had been demoted to observe when a remote client took over.
	var desktopFallback *Viewer
	var otherFallback *Viewer
	for candidate := range s.viewers {
		if candidate == v {
			continue
		}
		if candidate.clientType == "desktop" {
			desktopFallback = candidate
			break
		}
		if candidate.mode == "control" && otherFallback == nil {
			otherFallback = candidate
		}
	}
	if desktopFallback != nil {
		desktopFallback.mode = "control"
		s.controller = desktopFallback
		s.restoreSize = Size{}
		s.stateVer++
		s.signalLocked()
		if desktopFallback.requestedSize.Cols > 0 && desktopFallback.requestedSize != s.size {
			s.enqueueResizeLocked(desktopFallback.requestedSize)
		}
		return
	}
	if otherFallback != nil {
		s.controller = otherFallback
		s.stateVer++
		s.signalLocked()
		if otherFallback.requestedSize.Cols > 0 && otherFallback.requestedSize != s.size {
			s.enqueueResizeLocked(otherFallback.requestedSize)
		}
		return
	}
	s.stateVer++
	s.signalLocked()

	if v.clientType != "desktop" && s.restoreSize.Cols > 0 {
		if restoreGrace <= 0 {
			restore := s.restoreSize
			s.restoreSize = Size{}
			if restore != s.size {
				s.enqueueResizeLocked(restore)
			}
			return
		}
		gen := s.restoreGen
		s.restoreTimer = time.AfterFunc(restoreGrace, func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.restoreGen != gen || s.controller != nil || s.restoreSize.Cols == 0 {
				return
			}
			select {
			case <-s.Closing:
				return
			default:
			}
			restore := s.restoreSize
			s.restoreSize = Size{}
			s.restoreTimer = nil
			if restore != s.size {
				s.enqueueResizeLocked(restore)
			}
		})
	}
}

// Input writes interactive bytes from the single active controller to the PTY,
// silently ignoring input from observers or viewers mid-replay/resync so replay
// VT query responses never leak into stdin.
func (s *Session) Input(ctx context.Context, v *Viewer, data []byte) bool {
	s.mu.Lock()
	_, attached := s.viewers[v]
	allowed := attached && s.controller == v && v.mode == "control" && !v.resyncing
	s.mu.Unlock()
	if !attached {
		return false
	}
	if !allowed {
		return true
	}
	select {
	case <-ctx.Done():
		return false
	case <-s.Closing:
		return false
	case <-s.done:
		return false
	case <-v.kicked:
		return false
	case s.input <- terminalWrite{viewer: v, data: data}:
		return true
	}
}

// QueueInitialCommand delivers a one-shot launch command once the shell signals
// prompt readiness (OSC 133 A/B or bracketed paste), falling back to a quiet
// output window or bounded timeout for shells without integration.
func (s *Session) QueueInitialCommand(command string) {
	command = strings.TrimRight(strings.TrimSpace(command), "\r\n")
	if command == "" {
		return
	}
	s.initCmdOnce.Do(func() {
		go func() {
			s.waitForPromptReady()
			select {
			case <-s.Closing:
				return
			case <-s.done:
				return
			case s.input <- terminalWrite{data: []byte(command + "\r")}:
			}
		}()
	})
}

func (s *Session) waitForPromptReady() {
	maxTimer := time.NewTimer(promptReadyMaxWait)
	defer maxTimer.Stop()
	var quietTimer *time.Timer
	var quietCh <-chan time.Time
	defer func() {
		if quietTimer != nil {
			quietTimer.Stop()
		}
	}()
	for {
		select {
		case <-s.promptReady:
			return
		case <-s.Closing:
			return
		case <-s.done:
			return
		case <-maxTimer.C:
			return
		case <-s.outputSeen:
			if quietTimer == nil {
				quietTimer = time.NewTimer(promptReadyQuietWindow)
				quietCh = quietTimer.C
			} else {
				if !quietTimer.Stop() {
					select {
					case <-quietTimer.C:
					default:
					}
				}
				quietTimer.Reset(promptReadyQuietWindow)
			}
		case <-quietCh:
			return
		}
	}
}

// ResizeFor records v's viewport dimensions and applies them to the PTY only
// when v is the active controller.
func (s *Session) ResizeFor(v *Viewer, cols, rows int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, attached := s.viewers[v]; !attached {
		return false
	}
	v.requestedSize = Size{Cols: cols, Rows: rows}
	if s.controller != v || v.mode != "control" {
		return true
	}
	if v.requestedSize != s.size {
		s.enqueueResizeLocked(v.requestedSize)
	}
	return true
}

// SetMode switches an attached viewer between "control" and "observe" modes.
func (s *Session) SetMode(v *Viewer, mode string) (Size, bool) {
	next := normalizeMode(mode)
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, attached := s.viewers[v]; !attached {
		return Size{}, false
	}
	if next == "control" {
		s.claimControlLocked(v, true)
		return s.size, true
	}
	if v.mode == "observe" && s.controller != v {
		return s.size, true
	}
	v.mode = "observe"
	s.releaseControllerLocked(v, 0)
	return s.size, true
}

func (s *Session) drainPendingResize() {
	s.mu.Lock()
	sz := s.pendingResize
	s.pendingResize = nil
	s.mu.Unlock()
	if sz != nil {
		s.record(nil, *sz)
	}
}

func (s *Session) writeInput() {
	for {
		// Always prioritize the latest coalesced resize before writing bytes.
		select {
		case <-s.resizeCh:
			s.drainPendingResize()
			continue
		default:
		}
		select {
		case <-s.Closing:
			return
		case <-s.done:
			return
		case <-s.resizeCh:
			s.drainPendingResize()
		case w := <-s.input:
			if w.viewer != nil {
				select {
				case <-w.viewer.kicked:
					continue
				default:
				}
			}
			s.mu.Lock()
			s.updatedAt = time.Now()
			s.mu.Unlock()
			buf := w.data
			for len(buf) > 0 {
				n, err := s.Pty.Write(buf)
				if err != nil || n <= 0 {
					break
				}
				buf = buf[n:]
			}
		}
	}
}
