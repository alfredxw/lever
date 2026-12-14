package app

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"testing"

	"lever/internal/model"
)

func TestNormalizePlaywrightExtensionToken(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "plain token",
			in:   "x6E2QRl8CWSuCPHhn32H7Tm4mn3R-IL5UCkiNnBkl3I",
			want: "x6E2QRl8CWSuCPHhn32H7Tm4mn3R-IL5UCkiNnBkl3I",
		},
		{
			name: "extension copy env assignment",
			in:   "PLAYWRIGHT_MCP_EXTENSION_TOKEN=x6E2QRl8CWSuCPHhn32H7Tm4mn3R-IL5UCkiNnBkl3I",
			want: "x6E2QRl8CWSuCPHhn32H7Tm4mn3R-IL5UCkiNnBkl3I",
		},
		{
			name: "shell export double quotes with semicolon",
			in:   "  export PLAYWRIGHT_MCP_EXTENSION_TOKEN=\"pw-token-1\";\n",
			want: "pw-token-1",
		},
		{
			name: "powershell env single quotes",
			in:   "$env:PLAYWRIGHT_MCP_EXTENSION_TOKEN='pw-token-2'",
			want: "pw-token-2",
		},
		{
			name: "windows set assignment",
			in:   "set PLAYWRIGHT_MCP_EXTENSION_TOKEN=pw-token-3",
			want: "pw-token-3",
		},
		{
			name: "json property line",
			in:   `"PLAYWRIGHT_MCP_EXTENSION_TOKEN": "pw-token-4",`,
			want: "pw-token-4",
		},
		{
			name: "preserves base64 padding",
			in:   "PLAYWRIGHT_MCP_EXTENSION_TOKEN=abc123==",
			want: "abc123==",
		},
		{
			name: "bare token with equals padding",
			in:   "abc123==",
			want: "abc123==",
		},
		{
			name: "empty assignment",
			in:   "PLAYWRIGHT_MCP_EXTENSION_TOKEN=",
			want: "",
		},
		{
			name: "empty quoted assignment",
			in:   `PLAYWRIGHT_MCP_EXTENSION_TOKEN=""`,
			want: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := normalizePlaywrightExtensionToken(tc.in); got != tc.want {
				t.Fatalf("normalizePlaywrightExtensionToken(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestPlaywrightExtensionTokenNormalizedOnSaveAndResolve(t *testing.T) {
	ctx := context.Background()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { a.Shutdown() })

	// Reject assignment with empty value.
	if _, err := a.CreateMCPServer(ctx, model.MCPServerInput{
		ID:        "playwright",
		Name:      "Playwright",
		Transport: "stdio",
		Enabled:   true,
		Command:   "npx",
		Args:      []string{"-y", "@playwright/mcp@latest", "--extension"},
		SecretEnv: map[string]string{
			playwrightExtensionTokenEnv: "PLAYWRIGHT_MCP_EXTENSION_TOKEN=",
		},
	}); err == nil {
		t.Fatalf("expected error for empty PLAYWRIGHT_MCP_EXTENSION_TOKEN assignment")
	}

	// Save full copied KEY=VALUE assignment and verify stripped secret is stored.
	srv, err := a.CreateMCPServer(ctx, model.MCPServerInput{
		ID:        "playwright",
		Name:      "Playwright",
		Transport: "stdio",
		Enabled:   true,
		Command:   "npx",
		Args:      []string{"-y", "@playwright/mcp@latest", "--extension"},
		SecretEnv: map[string]string{
			playwrightExtensionTokenEnv: "PLAYWRIGHT_MCP_EXTENSION_TOKEN=tok-clean-123\n",
		},
	})
	if err != nil {
		t.Fatalf("CreateMCPServer: %v", err)
	}

	stored, err := a.readMCPSecrets("playwright")
	if err != nil {
		t.Fatalf("readMCPSecrets: %v", err)
	}
	if got := stored.Env[playwrightExtensionTokenEnv]; got != "tok-clean-123" {
		t.Fatalf("stored secret = %q, want %q", got, "tok-clean-123")
	}

	// Simulate a legacy already-persisted secret file containing the KEY= prefix.
	legacyBytes, err := json.Marshal(mcpSecretsFile{
		Env: map[string]string{
			playwrightExtensionTokenEnv: "PLAYWRIGHT_MCP_EXTENSION_TOKEN=tok-legacy-456",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(a.mcpSecretPath("playwright"), legacyBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	resolved, secretVals, err := a.resolveManagedMCPServer(srv)
	if err != nil {
		t.Fatalf("resolveManagedMCPServer: %v", err)
	}
	if got := resolved.Env[playwrightExtensionTokenEnv]; got != "tok-legacy-456" {
		t.Fatalf("resolved env = %q, want %q", got, "tok-legacy-456")
	}
	if !slices.Contains(secretVals, "tok-legacy-456") {
		t.Fatalf("expected normalized token in scrub list, got %v", secretVals)
	}
}
