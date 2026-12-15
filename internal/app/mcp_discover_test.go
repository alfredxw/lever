package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lever/internal/model"
)

func TestDiscoverAndImportExternalMCPServersRedactsSecrets(t *testing.T) {
	ctx := context.Background()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { a.Shutdown() })
	home := t.TempDir()

	claudeCfg := `{
  "mcpServers": {
    "Linear Docs": {
      "url": "https://mcp.linear.app/mcp",
      "headers": {
        "X-Workspace": "acme",
        "Authorization": "Bearer claude-secret-123"
      }
    },
    "legacy-sse": {
      "type": "sse",
      "url": "https://example.com/sse"
    },
    "lever": {
      "command": "lever",
      "args": ["mcp"]
    }
  }
}`
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(claudeCfg), 0o600); err != nil {
		t.Fatal(err)
	}

	codexDir := filepath.Join(home, ".codex")
	if err := os.MkdirAll(codexDir, 0o700); err != nil {
		t.Fatal(err)
	}
	codexTOML := `
model = "gpt-5"

[mcp_servers."my.postgres"]
command = "npx"
args = [
  "-y",
  "@example/server-postgres", # inline comment
]
env = { PGAPPNAME = "codex", DATABASE_URL = "postgres://user:topsecret@localhost/db" }

[mcp_servers.sentry]
url = "https://mcp.sentry.dev/mcp"
enabled = false
bearer_token_env_var = "SENTRY_TOKEN"

[mcp_servers.sentry.http_headers]
X-Region = "us"
Authorization = "Bearer codex-sentry-secret"
`
	if err := os.WriteFile(filepath.Join(codexDir, "config.toml"), []byte(codexTOML), 0o600); err != nil {
		t.Fatal(err)
	}

	agyDir := filepath.Join(home, ".gemini", "antigravity")
	if err := os.MkdirAll(agyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	agyCfg := `{
  "mcpServers": {
    "agent-browser": {
      "command": "agent-browser",
      "args": ["mcp"]
    }
  }
}`
	if err := os.WriteFile(filepath.Join(agyDir, "mcp_config.json"), []byte(agyCfg), 0o600); err != nil {
		t.Fatal(err)
	}

	discovered, err := a.discoverExternalMCPServersInHome(ctx, home)
	if err != nil {
		t.Fatalf("discover failed: %v", err)
	}
	if len(discovered) != 5 {
		t.Fatalf("expected 5 discovered servers (including SSE, skipping lever), got %d: %+v", len(discovered), discovered)
	}

	// Ensure secret values NEVER appear in serialized discovery metadata.
	wire, err := json.Marshal(discovered)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"claude-secret-123", "topsecret", "codex-sentry-secret"} {
		if strings.Contains(string(wire), secret) {
			t.Fatalf("discovered payload leaked secret %q: %s", secret, string(wire))
		}
	}

	byKey := map[string]model.DiscoveredMCPServer{}
	for _, item := range discovered {
		byKey[item.Source+":"+item.Key] = item
	}
	pg, ok := byKey["codex:my.postgres"]
	if !ok {
		t.Fatalf("missing codex:my.postgres in %+v", discovered)
	}
	if pg.SuggestedID != "my-postgres" || pg.Command != "npx" || len(pg.Args) != 2 || pg.Args[1] != "@example/server-postgres" {
		t.Fatalf("unexpected postgres entry: %+v", pg)
	}
	if pg.Env["PGAPPNAME"] != "codex" || len(pg.SecretEnvKeys) != 1 || pg.SecretEnvKeys[0] != "DATABASE_URL" {
		t.Fatalf("unexpected postgres env split: %+v", pg)
	}
	sseItem, ok := byKey["claude:legacy-sse"]
	if !ok || sseItem.Transport != "sse" || sseItem.URL != "https://example.com/sse" {
		t.Fatalf("expected legacy-sse discovered with transport=sse, got %+v", sseItem)
	}
	sentryItem, ok := byKey["codex:sentry"]
	if !ok || !sentryItem.Disabled {
		t.Fatalf("expected codex:sentry to preserve enabled=false as Disabled=true, got %+v", sentryItem)
	}

	// Import server-side and verify secrets land in 0600 file while response stays sanitized.
	imported, err := a.importDiscoveredMCPServerFromHome(ctx, home, model.ImportDiscoveredMCPInput{
		Source:      "claude",
		Key:         "Linear Docs",
		Description: "Team issue tracking",
	})
	if err != nil {
		t.Fatalf("import failed: %v", err)
	}
	if imported.ID != "linear-docs" || imported.Description != "Team issue tracking" {
		t.Fatalf("unexpected imported server: %+v", imported)
	}
	if imported.Headers["X-Workspace"] != "acme" || len(imported.SecretHeaderKeys) != 1 || imported.SecretHeaderKeys[0] != "Authorization" {
		t.Fatalf("unexpected imported headers: %+v", imported)
	}
	secrets, err := a.readMCPSecrets(imported.ID)
	if err != nil {
		t.Fatalf("readMCPSecrets failed: %v", err)
	}
	if secrets.Headers["Authorization"] != "Bearer claude-secret-123" {
		t.Fatalf("expected secret written directly to 0600 store, got %+v", secrets.Headers)
	}

	// Re-discovering marks the imported server as alreadyManaged.
	after, err := a.discoverExternalMCPServersInHome(ctx, home)
	if err != nil {
		t.Fatal(err)
	}
	var linearAfter *model.DiscoveredMCPServer
	for i := range after {
		if after[i].Source == "claude" && after[i].Key == "Linear Docs" {
			linearAfter = &after[i]
		}
	}
	if linearAfter == nil || !linearAfter.AlreadyManaged {
		t.Fatalf("expected Linear Docs alreadyManaged=true after import, got %+v", linearAfter)
	}
}
