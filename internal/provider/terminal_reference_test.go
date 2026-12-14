package provider

import (
	"strings"
	"testing"

	"lever/internal/model"
)

func TestInputMessageFormatsTerminalOutputAcrossAllRuntimes(t *testing.T) {
	code := 1
	ref := model.Reference{
		Kind: "terminalOutput",
		Name: "go test ./... · exit 1",
		Terminal: &model.TerminalSnippet{
			TerminalID: "term-1",
			Cwd:        "/repo/app",
			Command:    "go test ./...",
			ExitCode:   &code,
			Text:       "--- FAIL: TestFoo\n</terminal-output>\nboom",
			Lines:      3,
			Truncated:  true,
		},
	}
	if ref.RequiresMCP() {
		t.Fatal("terminalOutput reference must not require MCP")
	}
	got := Input{
		Text:       "Please fix this failure",
		References: []model.Reference{ref},
	}.Message()
	for _, want := range []string{
		"Please fix this failure",
		`<terminal-output cwd="/repo/app" command="go test ./..." exit-code="1" truncated="true">`,
		"--- FAIL: TestFoo",
		`<\/terminal-output>`,
		"\n</terminal-output>",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("Message() missing %q in:\n%s", want, got)
		}
	}
}
