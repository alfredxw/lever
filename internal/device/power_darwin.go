package device

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

// OnACPower reports whether macOS is currently drawing from AC power.
// Returns (true, true) on desktop Macs and plugged-in MacBooks, (false, true)
// on battery, and (true, false) if power source state cannot be determined.
func OnACPower(ctx context.Context) (bool, bool) {
	cctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, "/usr/bin/pmset", "-g", "ps").Output()
	if err != nil {
		return true, false
	}
	return parseDarwinPowerSource(string(out))
}

func parseDarwinPowerSource(out string) (bool, bool) {
	if strings.Contains(out, "'AC Power'") {
		return true, true
	}
	if strings.Contains(out, "'Battery Power'") {
		return false, true
	}
	return true, false
}
