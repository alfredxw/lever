package provider

import (
	"testing"

	acp "github.com/coder/acp-go-sdk"
	"lever/internal/model"
)

func TestMCPHubToolDisplayNormalization(t *testing.T) {
	callInput := object{
		"server":    "github",
		"tool":      "create_issue",
		"arguments": object{"repo": "lever/core", "title": "Bug"},
	}

	// Codex mcpToolCall
	var codexItem model.Item
	applyCodexToolCall(&codexItem, "mcpToolCall", object{
		"server":    model.MCPHubServerID,
		"tool":      "call_tool",
		"arguments": callInput,
	}, "", "", "", nil, nil)
	if codexItem.Title != "github / create_issue" {
		t.Fatalf("codex call_tool title = %q", codexItem.Title)
	}

	var codexSearch model.Item
	applyCodexToolCall(&codexSearch, "mcpToolCall", object{
		"server":    model.MCPHubServerID,
		"tool":      "search_tools",
		"arguments": object{"query": "screenshot"},
	}, "", "", "", nil, nil)
	if codexSearch.Title != "MCP tools · screenshot" || codexSearch.ToolAction != model.ToolActionSearch {
		t.Fatalf("codex search_tools unexpected: title=%q action=%q", codexSearch.Title, codexSearch.ToolAction)
	}

	// Claude Code mcp__lever-tools__*
	if got := claudeToolTitle("mcp__lever-tools__call_readonly_tool", callInput, ""); got != "github / create_issue" {
		t.Fatalf("claude call_readonly_tool title = %q", got)
	}
	if got := claudeToolTitle("mcp__lever-tools__search_tools", object{"server": "cua-driver", "query": "click"}, ""); got != "MCP tools · cua-driver · click" {
		t.Fatalf("claude search_tools title = %q", got)
	}
	if got := claudeToolAction("mcp__lever-tools__search_tools"); got != model.ToolActionSearch {
		t.Fatalf("claude search_tools action = %q", got)
	}

	// ACP / Antigravity decorated title
	acpItem := normalizeACPToolItem(&acpToolState{
		ID:       "1",
		Title:    "Running call_tool",
		Status:   acp.ToolCallStatusInProgress,
		RawInput: callInput,
	}, "")
	if acpItem.Title != "github / create_issue" {
		t.Fatalf("acp call_tool title = %q", acpItem.Title)
	}

	// Unrelated external MCP server named search_tools must NOT be rewritten.
	if _, ok := mcpHubToolDisplay("custom-mcp", "search_tools", object{"query": "foo"}); ok {
		t.Fatal("unrelated MCP server search_tools must not match hub display")
	}
	if _, ok := mcpHubToolDisplay("", "custom-mcp / search_tools", object{"query": "foo"}); ok {
		t.Fatal("unrelated formatted MCP title must not match hub display")
	}
}

func TestClaudeUsesNativeToolSearch(t *testing.T) {
	t.Setenv("ANTHROPIC_BASE_URL", "")
	t.Setenv("ENABLE_TOOL_SEARCH", "")
	emptyCfgDir := t.TempDir()

	if ClaudeUsesNativeToolSearch(model.Provider{Type: "codex"}) {
		t.Fatal("codex must not report Claude native tool search")
	}
	if !ClaudeUsesNativeToolSearch(model.Provider{Type: "claude", ManagedProfile: true, ConfigDir: emptyCfgDir}) {
		t.Fatal("direct official Claude should use native tool search")
	}
	if ClaudeUsesNativeToolSearch(model.Provider{
		Type:           "claude",
		ManagedProfile: true,
		ConfigDir:      emptyCfgDir,
		Env:            map[string]string{"ANTHROPIC_BASE_URL": "https://gateway.example.com/v1"},
	}) {
		t.Fatal("proxied Claude must disable native tool search expectation")
	}
	if ClaudeUsesNativeToolSearch(model.Provider{
		Type:           "claude",
		ManagedProfile: true,
		ConfigDir:      emptyCfgDir,
		Env:            map[string]string{"ENABLE_TOOL_SEARCH": "false"},
	}) {
		t.Fatal("explicit ENABLE_TOOL_SEARCH=false must report false")
	}
	if !ClaudeUsesNativeToolSearch(model.Provider{
		Type:           "claude",
		ManagedProfile: true,
		ConfigDir:      emptyCfgDir,
		Env:            map[string]string{"ANTHROPIC_BASE_URL": "https://gateway.example.com/v1", "ENABLE_TOOL_SEARCH": "true"},
	}) {
		t.Fatal("explicit ENABLE_TOOL_SEARCH=true must be respected")
	}
}
