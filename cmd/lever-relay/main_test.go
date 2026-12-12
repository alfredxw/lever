package main

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"lever/internal/relay"
)

// TestRelayBinaryHasNoHubOrSQLiteDependencies ensures cmd/lever-relay stays
// completely decoupled from legacy internal/hub and SQLite.
func TestRelayBinaryHasNoHubOrSQLiteDependencies(t *testing.T) {
	out, err := exec.CommandContext(t.Context(), "go", "list", "-deps", "lever/cmd/lever-relay").CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v: %s", err, out)
	}
	for _, pkg := range strings.Fields(string(out)) {
		switch pkg {
		case "lever/internal/hub", "modernc.org/sqlite", "github.com/centrifugal/centrifuge":
			t.Errorf("cmd/lever-relay must not depend on %s", pkg)
		}
	}
}

func TestStandaloneConfigAutoSecretAndDropbox(t *testing.T) {
	dir := t.TempDir()
	mode, err := resolveRelayMode("", "", "")
	if err != nil || mode != relay.ModeStandalone {
		t.Fatalf("default mode = %q, %v; want standalone", mode, err)
	}
	cfg, sec, created, err := buildRelayConfig(mode, relayOptions{DataDir: dir})
	if err != nil || !created || len(sec) < 32 {
		t.Fatalf("buildRelayConfig standalone: secLen=%d created=%v err=%v", len(sec), created, err)
	}
	if cfg.DropboxDir != filepath.Join(dir, "dropbox") {
		t.Fatalf("unexpected default dropbox dir: %q", cfg.DropboxDir)
	}
}
