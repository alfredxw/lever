package terminal

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestCleanTerminalTextAndProgressCollapse(t *testing.T) {
	raw := []byte("\x1b[32mBuilding...\x1b[0m\r\n" +
		"Downloading 10%\rDownloading 50%\rDownloading 100%\r\n" +
		"errx\bor: \x1b[31mboom\x1b[0m   \r\n\r\n")
	got := cleanTerminalText(raw)
	want := "Building...\nDownloading 100%\nerror: boom"
	if got != want {
		t.Fatalf("cleanTerminalText = %q, want %q", got, want)
	}
}

func TestBuildSnapshotOSC133CompletedFailedCommand(t *testing.T) {
	raw := []byte(
		"\x1b]133;A\x07$ \x1b]133;B\x07echo ok\x1b]133;C\x07ok\r\n\x1b]133;D;0\x07" +
			"\x1b]133;A\x07$ \x1b]133;B\x07go test ./...\x1b]133;C\x07" +
			"\x1b[31m--- FAIL: TestFoo\x1b[0m\r\n    foo_test.go:12: expected 1 got 2\r\n" +
			"\x1b]133;D;1\x07" +
			"\x1b]133;A\x07$ \x1b]133;B\x07",
	)
	snap := buildSnapshotFromRaw(raw, 80, DefaultSnapshotBytes)
	if snap.Command != "go test ./..." {
		t.Fatalf("Command = %q, want %q", snap.Command, "go test ./...")
	}
	if snap.ExitCode == nil || *snap.ExitCode != 1 {
		t.Fatalf("ExitCode = %v, want 1", snap.ExitCode)
	}
	wantText := "--- FAIL: TestFoo\n    foo_test.go:12: expected 1 got 2"
	if snap.Text != wantText {
		t.Fatalf("Text = %q, want %q", snap.Text, wantText)
	}
	if snap.Lines != 2 || snap.Truncated {
		t.Fatalf("Lines=%d Truncated=%v, want 2/false", snap.Lines, snap.Truncated)
	}
}

func TestBuildSnapshotOSC133RunningCommandAndSTTerminator(t *testing.T) {
	raw := []byte(
		"\x1b]133;A\x1b\\$ \x1b]133;B\x1b\\pnpm dev\x1b]133;C\x1b\\ready on :5179\r\nError: EADDRINUSE\r\n",
	)
	snap := buildSnapshotFromRaw(raw, 80, DefaultSnapshotBytes)
	if snap.Command != "pnpm dev" {
		t.Fatalf("Command = %q, want %q", snap.Command, "pnpm dev")
	}
	if snap.ExitCode != nil {
		t.Fatalf("ExitCode = %v, want nil for running command", snap.ExitCode)
	}
	if !strings.Contains(snap.Text, "EADDRINUSE") {
		t.Fatalf("Text = %q, want EADDRINUSE", snap.Text)
	}
}

func TestBuildSnapshotFallsBackWhenNoOSC133AndTruncatesTailUTF8(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 20; i++ {
		b.WriteString("日志行 ")
		b.WriteString(strings.Repeat("甲", 10))
		b.WriteByte('\n')
	}
	snap := buildSnapshotFromRaw([]byte(b.String()), 5, 120)
	if !snap.Truncated {
		t.Fatal("expected Truncated=true")
	}
	if len(snap.Text) > 120 {
		t.Fatalf("len(Text) = %d > 120", len(snap.Text))
	}
	if snap.Lines < 1 || snap.Lines > 5 {
		t.Fatalf("Lines = %d, want 1..5", snap.Lines)
	}
}

func TestDetectAltScreenAndSensitiveOutput(t *testing.T) {
	if !detectAltScreen([]byte("normal\x1b[?1049hvim screen")) {
		t.Fatal("expected AltScreen=true")
	}
	if detectAltScreen([]byte("\x1b[?1049hvim\x1b[?1049lback")) {
		t.Fatal("expected AltScreen=false after leaving alt screen")
	}
	if !DetectSensitiveOutput("Authorization: Bearer " + strings.Repeat("a", 24)) {
		t.Fatal("expected bearer token to trigger SensitiveHint")
	}
	if !DetectSensitiveOutput("OPENAI_API_KEY=" + "sk-" + "proj-" + strings.Repeat("9", 24)) {
		t.Fatal("expected api key to trigger SensitiveHint")
	}
	if DetectSensitiveOutput("FAIL internal/terminal/snapshot_test.go:18") {
		t.Fatal("unexpected SensitiveHint on normal test output")
	}
}

func TestOSCMetadataTracksChunkSplitWithColorizedCommand(t *testing.T) {
	var meta oscMetadata
	chunks := []string{
		"\x1b]133;A\x07$ \x1b]133;B",
		"\x07\x1b[32mgo\x1b[0m test ./internal/term",
		"inal\x1b]133;C\x07running...\n\x1b]133;D;2",
		"\x07",
	}
	for _, chunk := range chunks {
		meta.feed([]byte(chunk))
	}
	if meta.lastCommand != "go test ./internal/terminal" {
		t.Fatalf("lastCommand = %q, want %q", meta.lastCommand, "go test ./internal/terminal")
	}
	if meta.lastExitCode == nil || *meta.lastExitCode != 2 {
		t.Fatalf("lastExitCode = %v, want 2", meta.lastExitCode)
	}
}

func TestManagerSnapshotNotFound(t *testing.T) {
	m := &Manager{grace: 50 * time.Millisecond}
	defer m.Close()
	_, err := m.Snapshot(Key{Agent: "a", ID: "missing"}, 80, DefaultSnapshotBytes)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}
