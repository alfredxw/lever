package provider

import (
	"os"
	"reflect"
	"testing"

	"lever/internal/model"
)

func TestCanPinSubagentModel(t *testing.T) {
	claude := model.Provider{Type: "claude"}
	catalog := &model.Catalog{Models: []model.ModelInfo{{ID: "sonnet"}, {ID: "default"}, {ID: "unavailable", RequiresVersion: "3.0.0"}}}
	for _, version := range []string{"", "2.1.256", "2.1.257", "2.2.0"} {
		catalog.Version = version
		want := version == "2.1.257" || version == "2.2.0"
		if CanPinSubagentModel(claude, catalog, "sonnet") != want {
			t.Fatalf("version %q: want %v", version, want)
		}
	}
	for _, id := range []string{"", "missing", "default", "unavailable"} {
		if CanPinSubagentModel(claude, catalog, id) {
			t.Errorf("unexpected native override for %q", id)
		}
	}
	if CanPinSubagentModel(model.Provider{Type: "codex"}, catalog, "sonnet") {
		t.Fatal("a runtime default is not a forced override")
	}
	catalog.Provisional = true
	if CanPinSubagentModel(claude, catalog, "sonnet") || CanPinSubagentModel(claude, nil, "sonnet") {
		t.Fatal("unconfirmed catalog")
	}
}

func TestSubagentRuntimeSettings(t *testing.T) {
	base := Input{MCPURL: "http://127.0.0.1:4321/mcp", MCPToken: "token", Assets: t.TempDir()}
	managed := base
	managed.ManagedSubagents = true
	native := base
	native.NativeSubagentModel = "sonnet"
	for _, run := range []Input{managed, native} {
		if reflect.DeepEqual(newCommonLaunchSpec(base, "runtime", "/tmp"), newCommonLaunchSpec(run, "runtime", "/tmp")) {
			t.Fatal("runtime reused after changing subagent mode")
		}
	}
	dir, env, err := preparePiMCP(managed)
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	if got := findEnv(env, "LEVER_PI_REQUIRED"); got != "subagent_start" {
		t.Fatalf("required tools: %q", got)
	}
}
