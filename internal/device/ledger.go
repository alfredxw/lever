package device

import (
	"context"
	"sync/atomic"
)

type ledgerConfig struct {
	dir string
}

var activeLedger atomic.Pointer[ledgerConfig]

// ConfigureProcessLedger enables crash-orphan process tracking under dir for
// long-lived managed processes (providers and stdio MCP servers) on Unix.
// Pass an empty dir to disable tracking.
func ConfigureProcessLedger(dir string) {
	if dir == "" {
		activeLedger.Store(nil)
		return
	}
	activeLedger.Store(&ledgerConfig{dir: dir})
}

// ReapOrphanProcesses scans dir for Unix process-group records left behind by
// an earlier Host instance that exited abruptly, verifies that the recorded
// owner is gone and that the target process identity still matches, and stops
// each orphaned group with SIGTERM followed by SIGKILL. Returns the count of
// orphaned groups stopped.
func ReapOrphanProcesses(ctx context.Context, dir string) int {
	return reapOrphanProcesses(ctx, dir)
}
