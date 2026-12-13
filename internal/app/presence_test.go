package app

import (
	"testing"
	"time"
)

func TestDesktopActiveAndFreshProbe(t *testing.T) {
	orig := hostInactiveProbe
	t.Cleanup(func() { hostInactiveProbe = orig })

	inactive := false
	probes := 0
	hostInactiveProbe = func(threshold time.Duration) bool {
		if threshold != desktopIdleThreshold {
			t.Errorf("threshold = %v, want %v", threshold, desktopIdleThreshold)
		}
		probes++
		return inactive
	}

	a := &App{}
	if a.DesktopActive() {
		t.Fatal("expected inactive before SetDesktopPresence(true)")
	}

	a.SetDesktopPresence(true)
	if !a.DesktopActive() {
		t.Fatal("expected DesktopActive=true when open and host active")
	}
	if probes != 1 {
		t.Fatalf("probes = %d, want 1", probes)
	}

	// Within cache window, DesktopActive() uses cached result, while
	// DesktopActiveFresh() immediately detects a lock/idle transition.
	inactive = true
	if !a.DesktopActive() {
		t.Fatal("expected cached DesktopActive=true within check interval")
	}
	if probes != 1 {
		t.Fatalf("cached probes = %d, want 1", probes)
	}
	if a.DesktopActiveFresh() {
		t.Fatal("expected DesktopActiveFresh=false immediately after host became inactive")
	}
	if probes != 2 {
		t.Fatalf("fresh probes = %d, want 2", probes)
	}

	// Returning from inactive state via SetDesktopPresence(true) invalidates cache.
	inactive = false
	a.SetDesktopPresence(true)
	if !a.DesktopActive() {
		t.Fatal("expected DesktopActive=true immediately after user returned")
	}
	if probes != 3 {
		t.Fatalf("return probes = %d, want 3", probes)
	}

	a.SetDesktopPresence(false)
	if a.DesktopActive() || a.DesktopActiveFresh() {
		t.Fatal("expected inactive after SetDesktopPresence(false)")
	}
}

func TestDarwinPresenceParsers(t *testing.T) {
	if parseDarwinScreenLocked(`"CGSSessionScreenIsLocked" = No`) {
		t.Fatal("expected unlocked")
	}
	if !parseDarwinScreenLocked(`"CGSSessionScreenIsLocked"=Yes`) {
		t.Fatal("expected locked without spaces")
	}
	if !parseDarwinScreenLocked(`"CGSSessionScreenIsLocked" = Yes`) {
		t.Fatal("expected locked with spaces")
	}

	idle, ok := parseDarwinHIDIdleTime(`  |   "HIDIdleTime" = 185000000000`)
	if !ok || idle != 185*time.Second {
		t.Fatalf("parseDarwinHIDIdleTime = (%v, %v), want (185s, true)", idle, ok)
	}
	if _, ok := parseDarwinHIDIdleTime(`"OtherKey" = 12345`); ok {
		t.Fatal("expected missing HIDIdleTime to return ok=false")
	}
}
