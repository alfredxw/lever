package provider

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"lever/internal/model"
)

type codexProgressSink struct {
	*recordingSink
	updates []model.Item
}

func (s *codexProgressSink) Item(item model.Item) error {
	s.updates = append(s.updates, item)
	return s.recordingSink.Item(item)
}

func TestCodexCommandAndPlanProgress(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture requires POSIX sh")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "codex")
	body := `#!/bin/sh
while IFS= read -r line; do
  id=$(printf '%s\n' "$line" | sed -n 's/.*"id":"\([^"]*\)".*/\1/p')
  case "$line" in
    *'"method":"initialize"'*) printf '{"id":"%s","result":{}}\n' "$id" ;;
    *'"method":"thread/start"'*) printf '{"id":"%s","result":{"thread":{"id":"th"}}}\n' "$id" ;;
    *'"method":"turn/start"'*)
      printf '{"id":"%s","result":{"turn":{"id":"t"}}}\n' "$id"
      cat <<'FRAMES'
{"method":"item/started","params":{"threadId":"th","turnId":"t","item":{"type":"commandExecution","id":"cmd","command":"ls","commandActions":[{"type":"listFiles"}],"aggregatedOutput":null}}}
{"method":"item/commandExecution/outputDelta","params":{"threadId":"th","turnId":"t","itemId":"cmd","delta":"一"}}
{"method":"item/commandExecution/outputDelta","params":{"threadId":"th","turnId":"other","itemId":"cmd","delta":"wrong"}}
{"method":"item/started","params":{"threadId":"th","turnId":"t","item":{"type":"plan","id":"p","text":""}}}
{"method":"item/plan/delta","params":{"threadId":"th","turnId":"t","itemId":"p","delta":"draft"}}
{"method":"item/commandExecution/outputDelta","params":{"threadId":"th","turnId":"t","itemId":"cmd","delta":"二\n"}}
{"method":"item/completed","params":{"threadId":"th","turnId":"t","item":{"type":"commandExecution","id":"cmd","command":"ls","aggregatedOutput":"final","exitCode":1}}}
{"method":"item/commandExecution/outputDelta","params":{"threadId":"th","turnId":"t","itemId":"cmd","delta":"late"}}
{"method":"turn/plan/updated","params":{"threadId":"th","turnId":"t","explanation":"why","plan":[{"step":"verify","status":"inProgress"}]}}
{"method":"item/plan/delta","params":{"threadId":"th","turnId":"t","itemId":"p","delta":" plan"}}
{"method":"item/completed","params":{"threadId":"th","turnId":"t","item":{"type":"plan","id":"p","text":"revised"}}}
{"method":"item/plan/delta","params":{"threadId":"th","turnId":"t","itemId":"p","delta":"late"}}
{"method":"turn/plan/updated","params":{"threadId":"th","turnId":"t","plan":[{"step":"verify","status":"completed"}]}}
{"method":"item/commandExecution/outputDelta","params":{"threadId":"th","turnId":"t","itemId":"long","delta":"LARGE_OUTPUT"}}
{"method":"item/commandExecution/outputDelta","params":{"threadId":"th","turnId":"t","itemId":"long","delta":"ignored"}}
{"method":"item/completed","params":{"threadId":"th","turnId":"t","item":{"type":"commandExecution","id":"long","command":"test","aggregatedOutput":null}}}
{"method":"turn/completed","params":{"threadId":"th","turn":{"id":"t","status":"completed"}}}
FRAMES
      exit 0 ;;
  esac
done
`
	prefix := strings.Repeat("a", maxOutputBytes-1)
	body = strings.Replace(body, "LARGE_OUTPUT", prefix+"中文", 1)
	if err := os.WriteFile(script, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	roots := []model.Root{{ID: "r", Path: dir}}
	sink := &codexProgressSink{recordingSink: newRecordingSink()}
	in := Input{
		RunID: "run", Text: "test",
		Provider:  model.Provider{ID: "codex", Type: "codex", Command: script},
		Session:   model.Session{ID: "session", Scope: model.Scope{Roots: roots, PrimaryRootID: "r"}},
		Selection: model.Selection{Provider: "codex", Permission: "full_access"},
		Profile:   model.Profile{Roots: roots},
	}
	if err := codex(t.Context(), in, sink); err != nil {
		t.Fatal(err)
	}
	var commands, plans, steps, long []string
	for _, item := range sink.updates {
		switch item.ID {
		case "cmd":
			if item.Kind != "tool" || item.Title != "ls" || item.ToolAction != model.ToolActionList {
				t.Fatalf("command metadata lost: %+v", item)
			}
			commands = append(commands, item.Text)
		case "long":
			long = append(long, item.Text)
		case "p":
			if item.Kind != "plan" || (item.Status == "running" && !item.StreamsText()) {
				t.Fatalf("not a streaming plan: %+v", item)
			}
			plans = append(plans, item.Text)
		default:
			if item.Kind != "plan" {
				t.Fatalf("unexpected item: %+v", item)
			}
			steps = append(steps, item.Text)
		}
	}
	if !slices.Equal(commands, []string{"", "一", "一二\n", "final"}) || sink.byID["cmd"].Status != "failed" {
		t.Errorf("command snapshots = %q, final = %+v", commands, sink.byID["cmd"])
	}
	if !slices.Equal(plans, []string{"", "draft", "draft plan", "revised"}) || sink.byID["p"].Status != "completed" {
		t.Errorf("plan snapshots = %q", plans)
	}
	if len(sink.byID) != 4 || len(steps) != 2 || !strings.Contains(steps[0], "why") || !strings.Contains(steps[0], "verify") || steps[1] != "completed: verify" {
		t.Errorf("turn plan snapshots = %q", steps)
	}
	want := prefix + "\n… output truncated"
	if !slices.Equal(long, []string{want, want}) || !utf8.ValidString(long[0]) || sink.byID["long"].Status != "completed" {
		t.Fatal("oversized output was not capped once at a UTF-8 boundary and preserved on null completion")
	}
}
