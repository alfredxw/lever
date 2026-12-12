package relay_test

import (
	"os/exec"
	"strings"
	"testing"
)

// TestRelayZeroKnowledgeDependencies locks the architectural boundary:
// internal/relay must remain stateless and zero-knowledge with no SQLite,
// no plaintext realtime broker, and no Hub/executor dependencies.
func TestRelayZeroKnowledgeDependencies(t *testing.T) {
	output, err := exec.CommandContext(t.Context(), "go", "list", "-deps", "lever/internal/relay").CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v: %s", err, output)
	}
	forbidden := map[string]bool{
		"modernc.org/sqlite":                  true,
		"github.com/centrifugal/centrifuge":   true,
		"lever/internal/hub":                  true,
		"lever/internal/app":                  true,
		"lever/internal/provider":             true,
		"lever/internal/workspace":            true,
		"lever/internal/store":                true,
		"lever/internal/realtime":             true,
	}
	for _, pkg := range strings.Fields(string(output)) {
		if forbidden[pkg] {
			t.Errorf("internal/relay must not depend on %s", pkg)
		}
	}
}
