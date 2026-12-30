package app

import (
	"strconv"
	"strings"
	"time"
)

const (
	desktopPresenceTTL    = 45 * time.Second
	desktopIdleThreshold  = 2 * time.Minute
	presenceCheckInterval = 3 * time.Second
)

// hostInactiveProbe is overridden in tests to avoid depending on live OS state.
var hostInactiveProbe = isHostInactive

// SetDesktopPresence records whether a local Desktop UI window is currently open.
func (a *App) SetDesktopPresence(active bool) {
	a.SetDesktopPresenceWithSessions(active, nil)
}

// SetDesktopPresenceWithSessions records whether Desktop is open and optionally
// updates the set of session IDs currently open in workspace tabs.
func (a *App) SetDesktopPresenceWithSessions(active bool, openSessionIDs []string) {
	a.presenceMu.Lock()
	wasActive := a.desktopActive
	wasInactive := a.screenLocked
	a.desktopActive = active
	if active {
		a.desktopSeenAt = time.Now()
		// Re-probe promptly when reopening or returning from an inactive/locked state.
		if !wasActive || wasInactive {
			a.screenLockCheckedAt = time.Time{}
		}
		if openSessionIDs != nil {
			next := make(map[string]struct{}, len(openSessionIDs))
			for _, id := range openSessionIDs {
				if id != "" {
					next[id] = struct{}{}
				}
			}
			a.desktopOpenSessions = next
		}
	} else {
		a.desktopSeenAt = time.Time{}
		a.screenLockCheckedAt = time.Time{}
		a.screenLocked = false
		a.desktopOpenSessions = nil
	}
	a.presenceMu.Unlock()
}

// DesktopActive reports whether the Desktop UI is open and the host user is
// actively present (screen unlocked, session interactive, and not idle).
func (a *App) DesktopActive() bool {
	return a.desktopActiveState(false)
}

// DesktopActiveFresh checks DesktopActive while bypassing the short lock/idle
// probe cache so push-silencing decisions right at task completion see
// immediate lock/away transitions.
func (a *App) DesktopActiveFresh() bool {
	return a.desktopActiveState(true)
}

// DesktopOpenSessionsSnapshot returns a copy of the session IDs currently open
// in an active Desktop UI window, or nil when Desktop presence has expired.
func (a *App) DesktopOpenSessionsSnapshot() map[string]struct{} {
	a.presenceMu.Lock()
	defer a.presenceMu.Unlock()
	if !a.desktopActive || a.desktopSeenAt.IsZero() || time.Since(a.desktopSeenAt) >= desktopPresenceTTL || len(a.desktopOpenSessions) == 0 {
		return nil
	}
	out := make(map[string]struct{}, len(a.desktopOpenSessions))
	for id := range a.desktopOpenSessions {
		out[id] = struct{}{}
	}
	return out
}

func (a *App) desktopActiveState(forceProbe bool) bool {
	a.presenceMu.Lock()
	open := a.desktopActive && !a.desktopSeenAt.IsZero() && time.Since(a.desktopSeenAt) < desktopPresenceTTL
	checkedAt := a.screenLockCheckedAt
	inactive := a.screenLocked
	a.presenceMu.Unlock()
	if !open {
		return false
	}
	if forceProbe || checkedAt.IsZero() || time.Since(checkedAt) >= presenceCheckInterval {
		inactive = hostInactiveProbe(desktopIdleThreshold)
		a.presenceMu.Lock()
		a.screenLocked = inactive
		a.screenLockCheckedAt = time.Now()
		a.presenceMu.Unlock()
	}
	return !inactive
}

func parseDarwinScreenLocked(text string) bool {
	return strings.Contains(text, `"CGSSessionScreenIsLocked"=Yes`) ||
		strings.Contains(text, `"CGSSessionScreenIsLocked" = Yes`)
}

func parseDarwinHIDIdleTime(text string) (time.Duration, bool) {
	const key = `"HIDIdleTime"`
	idx := strings.Index(text, key)
	if idx < 0 {
		return 0, false
	}
	rest := text[idx+len(key):]
	eq := strings.IndexByte(rest, '=')
	if eq < 0 {
		return 0, false
	}
	rest = strings.TrimLeft(rest[eq+1:], " \t")
	end := 0
	for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
		end++
	}
	if end == 0 {
		return 0, false
	}
	ns, err := strconv.ParseInt(rest[:end], 10, 64)
	if err != nil || ns < 0 {
		return 0, false
	}
	return time.Duration(ns), true
}
