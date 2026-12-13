//go:build darwin

package app

import (
	"context"
	"os/exec"
	"time"
)

func isHostInactive(idleThreshold time.Duration) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ioreg", "-n", "Root", "-d1").Output()
	if err == nil && parseDarwinScreenLocked(string(out)) {
		return true
	}
	if idleThreshold <= 0 {
		return false
	}
	idleCtx, idleCancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer idleCancel()
	idleOut, err := exec.CommandContext(idleCtx, "ioreg", "-c", "IOHIDSystem", "-d4").Output()
	if err != nil {
		return false
	}
	idle, ok := parseDarwinHIDIdleTime(string(idleOut))
	return ok && idle >= idleThreshold
}
