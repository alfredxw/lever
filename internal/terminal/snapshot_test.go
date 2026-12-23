package terminal

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestVTScreenSnapshotProgressAndCursorRedraws(t *testing.T) {
	// Emulate a modern CLI spinner that rewrites earlier lines using CSI A + CSI 2K,
	// plus carriage-return overwrites and backspace edits.
	raw := []byte(
		"\x1b[32mBuilding...\x1b[0m\r\n" +
			"Downloading 10%\rDownloading 50%\rDownloading 100%\r\n" +
			"Step 1: running...\r\n" +
			"Step 2: pending...\r\n" +
			"\x1b[2A\x1b[2KStep 1: done\r\n" +
			"\x1b[2KStep 2: failed\r\n" +
			"errx\bor: \x1b[31mboom\x1b[0m   \r\n\r\n",
	)
	snap := buildSnapshotFromRaw(raw, 80, DefaultSnapshotBytes)
	want := "Building...\nDownloading 100%\nStep 1: done\nStep 2: failed\nerror: boom"
	if snap.Text != want {
		t.Fatalf("Snapshot.Text = %q, want %q", snap.Text, want)
	}
}

func TestBuildSnapshotOSC133CompletedFailedCommand(t *testing.T) {
	raw := []byte(
		"\x1b]133;A\x07$ \x1b]133;B\x07echo ok\x1b]133;C\x07\r\nok\r\n\x1b]133;D;0\x07" +
			"\x1b]133;A\x07$ \x1b]133;B\x07go test ./...\x1b]133;C\x07\r\n" +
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
		"\x1b]133;A\x1b\\$ \x1b]133;B\x1b\\pnpm dev\x1b]133;C\x1b\\\r\nready on :5179\r\nError: EADDRINUSE\r\n",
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

func TestVTScreenAltScreenBeyond256KiBAndReplayRehydrate(t *testing.T) {
	screen := newVTScreen(80, 24, "", nil, nil)
	defer screen.Close()
	screen.Write([]byte("before-tui\r\n\x1b[?1049h\x1b[?2004h\x1b[?1h\x1b[?1000h\x1b[?1006h"))
	// Write >300 KiB of alt-screen updates so a tail-only raw scanner would miss ?1049h.
	chunk := "\x1b[1;1HTUI_ROW_" + strings.Repeat("x", 60) + "\r\n"
	for range 5000 {
		screen.Write([]byte(chunk))
	}
	screen.Write([]byte("\x1b[5;1HFINAL_TUI_MARKER"))

	snap := screen.Snapshot(80, DefaultSnapshotBytes)
	if !snap.AltScreen {
		t.Fatal("expected AltScreen=true even after >300 KiB of alt-screen output")
	}
	if snap.Text != "" {
		t.Fatalf("expected empty Snapshot.Text while AltScreen=true, got %q", snap.Text)
	}

	replay := string(screen.RenderReplay())
	for _, want := range []string{"\x1b[?1049h", "\x1b[?2004h", "\x1b[?1h", "\x1b[?1000h", "\x1b[?1006h", "FINAL_TUI_MARKER"} {
		if !strings.Contains(replay, want) {
			t.Fatalf("RenderReplay missing %q", want)
		}
	}

	// Leaving alt screen restores normal screen visibility.
	screen.Write([]byte("\x1b[?1049l\r\nafter-tui\r\n"))
	snapAfter := screen.Snapshot(80, DefaultSnapshotBytes)
	if snapAfter.AltScreen {
		t.Fatal("expected AltScreen=false after leaving alt screen")
	}
	if !strings.Contains(snapAfter.Text, "after-tui") {
		t.Fatalf("Snapshot after leaving alt screen missing output: %q", snapAfter.Text)
	}
}

func TestDetectSensitiveOutputAndQuerySanitizer(t *testing.T) {
	if !DetectSensitiveOutput("Authorization: Bearer " + strings.Repeat("a", 24)) {
		t.Fatal("expected bearer token to trigger SensitiveHint")
	}
	if !DetectSensitiveOutput("OPENAI_API_KEY=" + "sk-" + "proj-" + strings.Repeat("9", 24)) {
		t.Fatal("expected api key to trigger SensitiveHint")
	}
	if DetectSensitiveOutput("FAIL internal/terminal/snapshot_test.go:18") {
		t.Fatal("unexpected SensitiveHint on normal test output")
	}

	raw := []byte("hello\x1b[6n\x1b[c\x1b[>0q\x1b[?u\x1b[?2004$p\x1b]11;?\x07\x1b[32mgreen\x1b[0m\x1b[?2004hworld")
	got := string(stripVTQueries(raw))
	want := "hello\x1b[32mgreen\x1b[0m\x1b[?2004hworld"
	if got != want {
		t.Fatalf("stripVTQueries = %q, want %q", got, want)
	}
}

func TestVTScreenTracksChunkSplitOSC133AndOSC7(t *testing.T) {
	dir := t.TempDir()
	screen := newVTScreen(100, 24, "", nil, nil)
	defer screen.Close()
	chunks := []string{
		"\x1b]7;file://localhost" + dir + "\x07",
		"\x1b]133;A\x07$ \x1b]133;B",
		"\x07\x1b[32mgo\x1b[0m test ./internal/term",
		"inal\x1b]133;C\x07\r\nrunning...\r\n\x1b]133;D;2",
		"\x07",
	}
	for _, chunk := range chunks {
		screen.Write([]byte(chunk))
	}
	if screen.Cwd() != dir {
		t.Fatalf("Cwd = %q, want %q", screen.Cwd(), dir)
	}
	if screen.lastCommand != "go test ./internal/terminal" {
		t.Fatalf("lastCommand = %q, want %q", screen.lastCommand, "go test ./internal/terminal")
	}
	if screen.lastExitCode == nil || *screen.lastExitCode != 2 {
		t.Fatalf("lastExitCode = %v, want 2", screen.lastExitCode)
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
