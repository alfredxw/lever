package terminal

import (
	"bytes"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"unicode/utf8"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
)

const (
	vtScrollbackLines   = 2000
	replayMaxScrollback = 1000
	replayMaxBytes      = 512 << 10
)

type trackedModes struct {
	altScreen      bool
	bracketedPaste bool
	appCursor      bool
	focusEvents    bool
	mouseProtocol  ansi.Mode
	mouseEncoding  ansi.Mode
}

func (m trackedModes) rehydrateSequences(includeAltScreen bool) string {
	var b strings.Builder
	if includeAltScreen && m.altScreen {
		b.WriteString("\x1b[0m\x1b[?1049h")
	}
	if m.bracketedPaste {
		b.WriteString("\x1b[?2004h")
	}
	if m.appCursor {
		b.WriteString("\x1b[?1h")
	}
	if m.focusEvents {
		b.WriteString("\x1b[?1004h")
	}
	switch m.mouseProtocol {
	case ansi.ModeMouseX10:
		b.WriteString("\x1b[?9h")
	case ansi.ModeMouseNormal:
		b.WriteString("\x1b[?1000h")
	case ansi.ModeMouseButtonEvent:
		b.WriteString("\x1b[?1002h")
	case ansi.ModeMouseAnyEvent:
		b.WriteString("\x1b[?1003h")
	}
	switch m.mouseEncoding {
	case ansi.ModeMouseExtSgrPixel:
		b.WriteString("\x1b[?1016h")
	case ansi.ModeMouseExtSgr:
		b.WriteString("\x1b[?1006h")
	}
	return b.String()
}

type activeCommandCapture struct {
	command     string
	startAbsY   int
	startX      int
	startAtCap  bool
	anchorLine  string
}

type completedCommandBlock struct {
	command  string
	exitCode *int
	text     string
}

// vtScreen mirrors PTY bytes through a headless VT100/xterm emulator to provide
// authoritative screen/scrollback replays, clean snapshots, live OSC 7 cwd, and
// OSC 133 command/exit-code metadata without hand-rolled ANSI heuristics.
// Callers must hold Session.mu for all methods except Close.
type vtScreen struct {
	emu        *vt.Emulator
	drained    chan struct{}
	cols, rows int
	modes      trackedModes
	titles     windowTitleFilter

	cwd          string
	title        string
	lastCommand  string
	lastExitCode *int
	trimmed      bool

	promptReady   bool
	onPromptReady func()
	onMetaChanged func()

	capturingInput bool
	inputStartAbsY int
	inputStartX    int
	activeCmd      *activeCommandCapture
	lastBlock      *completedCommandBlock
}

func newVTScreen(cols, rows int, initialCwd string, onPromptReady, onMetaChanged func()) *vtScreen {
	if cols < 2 {
		cols = 80
	}
	if rows < 1 {
		rows = 24
	}
	emu := vt.NewEmulator(cols, rows)
	emu.SetScrollbackSize(vtScrollbackLines)
	s := &vtScreen{
		emu:           emu,
		drained:       make(chan struct{}),
		cols:          cols,
		rows:          rows,
		cwd:           initialCwd,
		onPromptReady: onPromptReady,
		onMetaChanged: onMetaChanged,
	}
	// Drain any synchronous terminal query responses so the headless mirror
	// never blocks or answers queries on behalf of connected viewers.
	go func() {
		defer close(s.drained)
		_, _ = io.Copy(io.Discard, emu)
	}()

	emu.SetCallbacks(vt.Callbacks{
		Title: func(title string) {
			s.title = strings.TrimSpace(title)
		},
		AltScreen: func(on bool) {
			s.modes.altScreen = on
		},
		WorkingDirectory: func(raw string) {
			if parsed := parseOSC7WorkingDirectory(raw); parsed != "" && parsed != s.cwd {
				s.cwd = parsed
				if s.onMetaChanged != nil {
					s.onMetaChanged()
				}
			}
		},
		EnableMode: func(mode ansi.Mode) {
			s.setTrackedMode(mode, true)
		},
		DisableMode: func(mode ansi.Mode) {
			s.setTrackedMode(mode, false)
		},
	})
	emu.RegisterOscHandler(133, func(data []byte) bool {
		s.handleOSC133(data)
		return true
	})
	return s
}

func (s *vtScreen) Close() {
	if s == nil || s.emu == nil {
		return
	}
	_ = s.emu.Close()
	<-s.drained
}

func (s *vtScreen) setTrackedMode(mode ansi.Mode, on bool) {
	switch mode {
	case ansi.ModeAltScreen, ansi.ModeAltScreenSaveCursor, ansi.DECMode(47):
		s.modes.altScreen = on
	case ansi.ModeBracketedPaste:
		s.modes.bracketedPaste = on
		if on {
			s.signalPromptReady()
		}
	case ansi.ModeCursorKeys:
		s.modes.appCursor = on
	case ansi.ModeFocusEvent:
		s.modes.focusEvents = on
	case ansi.ModeMouseX10, ansi.ModeMouseNormal, ansi.ModeMouseButtonEvent, ansi.ModeMouseAnyEvent:
		if on {
			s.modes.mouseProtocol = mode
		} else if s.modes.mouseProtocol == mode {
			s.modes.mouseProtocol = nil
		}
	case ansi.ModeMouseExtSgr, ansi.ModeMouseExtSgrPixel:
		if on {
			s.modes.mouseEncoding = mode
		} else if s.modes.mouseEncoding == mode {
			s.modes.mouseEncoding = nil
		}
	}
}

func (s *vtScreen) signalPromptReady() {
	if s.promptReady {
		return
	}
	s.promptReady = true
	if s.onPromptReady != nil {
		s.onPromptReady()
	}
}

func (s *vtScreen) Write(data []byte) {
	if s == nil || s.emu == nil || len(data) == 0 {
		return
	}
	prevFull := s.emu.ScrollbackLen() >= vtScrollbackLines
	_, _ = s.emu.Write(s.titles.strip(data))
	if !s.trimmed && prevFull && s.emu.ScrollbackLen() >= vtScrollbackLines {
		s.trimmed = true
	}
}

func (s *vtScreen) Resize(cols, rows int) {
	if s == nil || s.emu == nil || cols < 2 || rows < 1 {
		return
	}
	if s.cols == cols && s.rows == rows {
		return
	}
	s.cols, s.rows = cols, rows
	s.emu.Resize(cols, rows)
}

func (s *vtScreen) Cwd() string {
	if s == nil {
		return ""
	}
	return s.cwd
}

func (s *vtScreen) IsAltScreen() bool {
	if s == nil || s.emu == nil {
		return false
	}
	return s.emu.IsAltScreen() || s.modes.altScreen
}

func (s *vtScreen) WasTrimmed() bool {
	if s == nil {
		return false
	}
	return s.trimmed
}

func (s *vtScreen) absCursor() (x, absY int) {
	pos := s.emu.CursorPosition()
	if s.emu.IsAltScreen() {
		return pos.X, pos.Y
	}
	return pos.X, s.emu.ScrollbackLen() + pos.Y
}

func (s *vtScreen) handleOSC133(data []byte) {
	// charmbracelet/x/vt passes "133;<payload>" to registered OSC handlers.
	payload := data
	if bytes.HasPrefix(payload, []byte("133;")) {
		payload = payload[4:]
	}
	if len(payload) == 0 {
		return
	}
	kind := payload[0]
	curX, curAbsY := s.absCursor()
	switch kind {
	case 'A':
		// Prompt start: finish any unterminated command capture if shell omitted D.
		if s.activeCmd != nil {
			s.finishActiveCommand(curAbsY, nil)
		}
		s.capturingInput = false
		s.signalPromptReady()
	case 'B':
		// Prompt end / user input start.
		s.capturingInput = true
		s.inputStartAbsY = curAbsY
		s.inputStartX = curX
		s.signalPromptReady()
	case 'C':
		// Command execution start.
		var cmd string
		if s.capturingInput && !s.emu.IsAltScreen() {
			cmd = s.extractTextRange(s.inputStartAbsY, s.inputStartX, curAbsY, curX)
			if nl := strings.IndexByte(cmd, '\n'); nl >= 0 {
				cmd = cmd[:nl]
			}
			cmd = strings.TrimSpace(cmd)
			if len(cmd) > maxTrackedCommandLen {
				cmd = truncateUTF8(cmd, maxTrackedCommandLen)
			}
		}
		s.capturingInput = false
		if cmd != "" {
			s.lastCommand = cmd
			s.lastExitCode = nil
			if s.onMetaChanged != nil {
				s.onMetaChanged()
			}
		}
		anchor := ""
		if !s.emu.IsAltScreen() {
			if curAbsY > 0 {
				anchor = strings.TrimSpace(s.plainLineAt(curAbsY - 1))
			}
			if anchor == "" {
				anchor = strings.TrimSpace(s.plainLineAt(curAbsY))
			}
		}
		s.activeCmd = &activeCommandCapture{
			command:    cmd,
			startAbsY:  curAbsY,
			startX:     curX,
			startAtCap: s.emu.ScrollbackLen() >= vtScrollbackLines,
			anchorLine: anchor,
		}
	case 'D':
		var exitCode *int
		if len(payload) > 2 && payload[1] == ';' {
			codePart := string(payload[2:])
			if semi := strings.IndexByte(codePart, ';'); semi >= 0 {
				codePart = codePart[:semi]
			}
			if code, err := strconv.Atoi(strings.TrimSpace(codePart)); err == nil {
				exitCode = &code
			}
		}
		if exitCode != nil {
			s.lastExitCode = cloneIntPtr(exitCode)
			if s.onMetaChanged != nil {
				s.onMetaChanged()
			}
		}
		s.capturingInput = false
		if s.activeCmd != nil {
			s.finishActiveCommand(curAbsY, exitCode)
		}
	}
}

func (s *vtScreen) finishActiveCommand(endAbsY int, exitCode *int) {
	act := s.activeCmd
	s.activeCmd = nil
	if act == nil || s.emu.IsAltScreen() {
		return
	}
	text := s.extractActiveCommandOutput(act, endAbsY)
	if text == "" && (exitCode == nil || *exitCode == 0) {
		return
	}
	clipped, _, _ := clipTailLinesAndBytes(text, MaxSnapshotLines, MaxSnapshotBytes)
	s.lastBlock = &completedCommandBlock{
		command:  act.command,
		exitCode: cloneIntPtr(exitCode),
		text:     clipped,
	}
}

func (s *vtScreen) extractActiveCommandOutput(act *activeCommandCapture, endAbsY int) string {
	total := s.totalNormalLines()
	if total == 0 {
		return ""
	}
	startY := act.startAbsY
	startX := act.startX
	if act.startAtCap || s.emu.ScrollbackLen() >= vtScrollbackLines {
		// When the scrollback ring was at capacity, locate the prompt/command
		// anchor backwards so we never slice into stale history.
		found := -1
		if act.anchorLine != "" {
			limit := min(endAbsY, total-1)
			low := max(0, limit-MaxSnapshotLines-50)
			for y := limit - 1; y >= low; y-- {
				if strings.TrimSpace(s.plainLineAt(y)) == act.anchorLine {
					found = y + 1
					break
				}
			}
		}
		if found >= 0 {
			startY = found
			startX = 0
		} else {
			startY = max(0, endAbsY-MaxSnapshotLines)
			startX = 0
		}
	}
	if endAbsY < startY {
		endAbsY = startY
	}
	return trimBlankLines(s.extractTextRange(startY, startX, endAbsY, s.cols))
}

func (s *vtScreen) totalNormalLines() int {
	if s.emu.IsAltScreen() {
		return s.rows
	}
	return s.emu.ScrollbackLen() + s.rows
}

func (s *vtScreen) plainLineAt(absY int) string {
	if absY < 0 {
		return ""
	}
	if s.emu.IsAltScreen() {
		if absY >= s.rows {
			return ""
		}
		return s.screenRowPlain(absY)
	}
	sbLen := s.emu.ScrollbackLen()
	if absY < sbLen {
		line := s.emu.Scrollback().Line(absY)
		if line == nil {
			return ""
		}
		return strings.TrimRight(line.String(), " \t")
	}
	row := absY - sbLen
	if row < 0 || row >= s.rows {
		return ""
	}
	return s.screenRowPlain(row)
}

func (s *vtScreen) screenRowPlain(row int) string {
	if row < 0 || row >= s.rows {
		return ""
	}
	var line uv.Line
	line = make(uv.Line, s.cols)
	for x := range s.cols {
		if c := s.emu.CellAt(x, row); c != nil {
			line[x] = *c
		} else {
			line[x] = uv.EmptyCell
		}
	}
	return strings.TrimRight(line.String(), " \t")
}

func (s *vtScreen) extractTextRange(startY, startX, endY, endX int) string {
	total := s.totalNormalLines()
	if total == 0 || startY < 0 {
		return ""
	}
	if endY >= total {
		endY = total - 1
	}
	if startY > endY {
		return ""
	}
	lines := make([]string, 0, endY-startY+1)
	for y := startY; y <= endY; y++ {
		line := s.plainLineAt(y)
		if y == startY && startX > 0 {
			line = sliceColumns(line, startX, -1)
		}
		if y == endY && endX >= 0 && endX < s.cols {
			relEnd := endX
			if y == startY && startX > 0 {
				relEnd = max(0, endX-startX)
			}
			line = sliceColumns(line, 0, relEnd)
		}
		lines = append(lines, strings.TrimRight(line, " \t"))
	}
	return strings.Join(lines, "\n")
}

func sliceColumns(s string, fromCol, toCol int) string {
	runes := []rune(s)
	if fromCol >= len(runes) {
		return ""
	}
	if fromCol < 0 {
		fromCol = 0
	}
	end := len(runes)
	if toCol >= 0 && toCol < end {
		end = toCol
	}
	if end <= fromCol {
		return ""
	}
	return string(runes[fromCol:end])
}

func trimBlankLines(text string) string {
	if text == "" {
		return ""
	}
	lines := strings.Split(text, "\n")
	start := 0
	for start < len(lines) && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	end := len(lines)
	for end > start && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	if start >= end {
		return ""
	}
	return strings.Join(lines[start:end], "\n")
}

// RenderReplay serializes the authoritative scrollback, active screen, cursor,
// and terminal modes into a clean ANSI stream for late-attaching or resyncing
// viewers. It never contains VT query sequences.
func (s *vtScreen) RenderReplay() []byte {
	return s.renderReplay(true)
}

// RenderColdHistory serializes only normal-screen scrollback/content without
// alt-screen or transient interactive modes so a restarted shell can display
// prior output cleanly before starting a fresh prompt.
func (s *vtScreen) RenderColdHistory(maxBytes int) string {
	raw := s.renderReplay(false)
	if len(raw) == 0 {
		return ""
	}
	if maxBytes > 0 && len(raw) > maxBytes {
		// Trim oldest complete lines to fit within maxBytes without cutting escapes.
		text := string(raw)
		lines := strings.Split(text, "\r\n")
		used := 0
		keepFrom := len(lines)
		for i := len(lines) - 1; i >= 0; i-- {
			need := len(lines[i])
			if keepFrom < len(lines) {
				need += 2
			}
			if used+need > maxBytes {
				break
			}
			used += need
			keepFrom = i
		}
		if keepFrom < len(lines) {
			return strings.Join(lines[keepFrom:], "\r\n")
		}
		return ""
	}
	return string(raw)
}

func (s *vtScreen) renderReplay(live bool) []byte {
	if s == nil || s.emu == nil {
		return nil
	}
	sb := s.emu.Scrollback()
	sbLen := 0
	if sb != nil {
		sbLen = sb.Len()
	}
	sbStart := 0
	if sbLen > replayMaxScrollback {
		sbStart = sbLen - replayMaxScrollback
	}

	var sbLines []string
	sbBytes := 0
	for i := sbLen - 1; i >= sbStart; i-- {
		line := sb.Line(i)
		rendered := ""
		if line != nil {
			rendered = line.Render()
		}
		need := len(rendered) + len("\x1b[0m\r\n")
		if sbBytes+need > replayMaxBytes/2 && len(sbLines) > 0 {
			break
		}
		sbLines = append(sbLines, rendered)
		sbBytes += need
	}
	// Reverse collected tail lines back into chronological order.
	for i, j := 0, len(sbLines)-1; i < j; i, j = i+1, j-1 {
		sbLines[i], sbLines[j] = sbLines[j], sbLines[i]
	}

	var out bytes.Buffer
	alt := s.IsAltScreen()
	if !live && alt {
		// Cold history persistence excludes dead alt-screen TUI frames; preserve
		// only the normal scrollback collected before entering alt-screen.
		for _, line := range sbLines {
			out.WriteString(line)
			out.WriteString("\x1b[0m\r\n")
		}
		return out.Bytes()
	}

	screenRows := strings.Split(s.emu.Render(), "\n")
	for len(screenRows) < s.rows {
		screenRows = append(screenRows, "")
	}
	if len(screenRows) > s.rows {
		screenRows = screenRows[:s.rows]
	}
	cur := s.emu.CursorPosition()

	if !alt {
		// Check whether anything has ever been written so an empty fresh session
		// emits zero replay bytes.
		lastNonEmpty := -1
		for i := len(screenRows) - 1; i >= 0; i-- {
			if screenRows[i] != "" {
				lastNonEmpty = i
				break
			}
		}
		if len(sbLines) == 0 && lastNonEmpty < 0 && cur.X == 0 && cur.Y == 0 {
			if live {
				rehydrate := s.modes.rehydrateSequences(false)
				if rehydrate == "" {
					return nil
				}
				out.WriteString(rehydrate)
				return out.Bytes()
			}
			return nil
		}
		for _, line := range sbLines {
			out.WriteString(line)
			out.WriteString("\x1b[0m\r\n")
		}
		if !live {
			// For cold history, write only up to the last non-empty row so we
			// don't fill the fresh shell with trailing blank viewport rows.
			limit := lastNonEmpty
			if limit < 0 {
				return out.Bytes()
			}
			for i := 0; i <= limit; i++ {
				out.WriteString(screenRows[i])
				out.WriteString("\x1b[0m\r\n")
			}
			return out.Bytes()
		}
		emitRows := len(screenRows)
		if len(sbLines) == 0 {
			emitRows = max(lastNonEmpty+1, cur.Y+1)
			if emitRows > len(screenRows) {
				emitRows = len(screenRows)
			}
		}
		for i := 0; i < emitRows; i++ {
			out.WriteString(screenRows[i])
			out.WriteString("\x1b[0m")
			if i < emitRows-1 {
				out.WriteString("\r\n")
			}
		}
		fmt.Fprintf(&out, "\x1b[%d;%dH", cur.Y+1, cur.X+1)
		if s.emu.CursorHidden() {
			out.WriteString("\x1b[?25l")
		} else {
			out.WriteString("\x1b[?25h")
		}
		out.WriteString(s.modes.rehydrateSequences(false))
		return out.Bytes()
	}

	// Live alternate-screen replay: preserve normal scrollback first, then enter
	// alternate screen and paint the active TUI viewport + cursor + modes.
	for _, line := range sbLines {
		out.WriteString(line)
		out.WriteString("\x1b[0m\r\n")
	}
	out.WriteString("\x1b[0m\x1b[?1049h\x1b[2J\x1b[H")
	for i, row := range screenRows {
		out.WriteString(row)
		out.WriteString("\x1b[0m")
		if i < len(screenRows)-1 {
			out.WriteString("\r\n")
		}
	}
	fmt.Fprintf(&out, "\x1b[%d;%dH", cur.Y+1, cur.X+1)
	if s.emu.CursorHidden() {
		out.WriteString("\x1b[?25l")
	} else {
		out.WriteString("\x1b[?25h")
	}
	out.WriteString(s.modes.rehydrateSequences(false))
	return out.Bytes()
}

// Snapshot returns a clean, plain-text tail capture directly from the emulated
// screen and scrollback buffer.
func (s *vtScreen) Snapshot(lines, maxBytes int) Snapshot {
	snap := Snapshot{
		Cwd:       s.cwd,
		AltScreen: s.IsAltScreen(),
	}
	if s == nil || s.emu == nil {
		return snap
	}
	// When an alt-screen TUI is active, report AltScreen=true and empty text so
	// clients prompt the user to select text rather than dumping TUI chrome.
	if snap.AltScreen {
		return snap
	}

	var chosenText string
	// Prefer a currently running OSC 133 command's rendered output if non-empty.
	if s.activeCmd != nil {
		_, curAbsY := s.absCursor()
		if txt := s.extractActiveCommandOutput(s.activeCmd, curAbsY); txt != "" {
			snap.Command = s.activeCmd.command
			chosenText = txt
		}
	}
	// Otherwise prefer the last completed OSC 133 command block if available.
	if chosenText == "" && s.lastBlock != nil {
		if s.lastBlock.text != "" || (s.lastBlock.exitCode != nil && *s.lastBlock.exitCode != 0) {
			snap.Command = s.lastBlock.command
			snap.ExitCode = cloneIntPtr(s.lastBlock.exitCode)
			chosenText = s.lastBlock.text
		}
	}
	// Fallback: capture the rendered tail of normal scrollback + active screen.
	if chosenText == "" && (snap.ExitCode == nil || *snap.ExitCode == 0) {
		total := s.totalNormalLines()
		if total > 0 {
			startY := max(0, total-max(lines, MaxSnapshotLines))
			chosenText = trimBlankLines(s.extractTextRange(startY, 0, total-1, s.cols))
		}
		if chosenText != "" && snap.Command == "" && s.lastCommand != "" {
			snap.Command = s.lastCommand
			if s.lastExitCode != nil {
				snap.ExitCode = cloneIntPtr(s.lastExitCode)
			}
		}
	}
	if chosenText == "" {
		return snap
	}
	text, lineCount, truncated := clipTailLinesAndBytes(chosenText, lines, maxBytes)
	snap.Text = text
	snap.Lines = lineCount
	snap.Truncated = truncated || s.trimmed
	snap.SensitiveHint = DetectSensitiveOutput(text)
	return snap
}

// parseOSC7WorkingDirectory extracts a local directory path from an OSC 7 URI
// (e.g. "file://hostname/workspace/project" or "file:///C:/repo").
func parseOSC7WorkingDirectory(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	path := raw
	if strings.HasPrefix(strings.ToLower(raw), "file://") {
		u, err := url.Parse(raw)
		if err != nil {
			return ""
		}
		p := u.Path
		if decoded, err := url.PathUnescape(p); err == nil {
			p = decoded
		}
		// Windows file:///C:/foo has a leading slash before the drive letter.
		if runtime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' && p[2] == ':' {
			p = p[1:]
		}
		path = filepath.FromSlash(p)
	}
	if !filepath.IsAbs(path) {
		return ""
	}
	path = filepath.Clean(path)
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		return ""
	}
	return path
}

// windowTitleFilter drops OSC 0/1/2 window title payloads before feeding the
// VT emulator so UTF-8 continuation bytes inside titles are never misinterpreted
// as 8-bit C1 ST terminators across chunk boundaries.
type windowTitleFilter struct {
	prefix    [3]byte
	prefixLen int
	inTitle   bool
	utf8Tail  int
}

func (f *windowTitleFilter) continuesRune(b byte) bool {
	if f.utf8Tail > 0 && b&0xc0 == 0x80 {
		f.utf8Tail--
		return true
	}
	f.utf8Tail = 0
	switch {
	case b >= 0xc2 && b <= 0xdf:
		f.utf8Tail = 1
	case b >= 0xe0 && b <= 0xef:
		f.utf8Tail = 2
	case b >= 0xf0 && b <= 0xf4:
		f.utf8Tail = 3
	}
	return false
}

func (f *windowTitleFilter) strip(data []byte) []byte {
	// Fast path: no active filter state and no ESC/OSC byte in chunk.
	if !f.inTitle && f.prefixLen == 0 && bytes.IndexByte(data, ansi.ESC) < 0 && bytes.IndexByte(data, ansi.OSC) < 0 {
		return data
	}
	out := make([]byte, 0, len(data)+f.prefixLen)
	for _, b := range data {
		continuation := f.continuesRune(b)
		if f.inTitle {
			switch {
			case b == ansi.ESC:
				f.inTitle = false
			case b == ansi.BEL || b == ansi.CAN || b == ansi.SUB || (b == ansi.ST && !continuation):
				f.inTitle = false
				out = append(out, b)
				continue
			default:
				continue
			}
		}
		if f.prefixLen > 0 {
			last := f.prefix[f.prefixLen-1]
			switch {
			case last == ansi.ESC && b == ']', (last == ']' || last == ansi.OSC) && b >= '0' && b <= '2':
				f.prefix[f.prefixLen] = b
				f.prefixLen++
				continue
			case last >= '0' && last <= '2' && b == ';':
				out = append(out, f.prefix[:f.prefixLen]...)
				out = append(out, b)
				f.prefixLen = 0
				f.inTitle = true
				continue
			default:
				out = append(out, f.prefix[:f.prefixLen]...)
				f.prefixLen = 0
			}
		}
		if b == ansi.ESC || (b == ansi.OSC && !continuation) {
			f.prefix[0] = b
			f.prefixLen = 1
			continue
		}
		out = append(out, b)
	}
	return out
}

// stripVTQueries removes terminal query sequences (DSR, DA1/DA2/DA3, DECRQM,
// XTVERSION, Kitty keyboard query, OSC 4/10/11/12 color queries, ESC Z) from
// replayed incremental delta frames so clients never emit phantom replies into
// a live PTY on reconnect.
func stripVTQueries(data []byte) []byte {
	if len(data) == 0 || (bytes.IndexByte(data, 0x1b) < 0 && bytes.IndexByte(data, 0x9b) < 0 && bytes.IndexByte(data, 0x9d) < 0) {
		return data
	}
	var out bytes.Buffer
	out.Grow(len(data))
	for i := 0; i < len(data); {
		if data[i] != 0x1b {
			out.WriteByte(data[i])
			i++
			continue
		}
		if i+1 >= len(data) {
			out.WriteByte(data[i])
			break
		}
		next := data[i+1]
		switch next {
		case 'Z': // DECID query
			i += 2
			continue
		case '[': // CSI
			j := i + 2
			for j < len(data) && j-(i+2) < 64 && data[j] >= 0x20 && data[j] <= 0x3f {
				j++
			}
			if j < len(data) && data[j] >= 0x40 && data[j] <= 0x7e {
				body := string(data[i+2 : j])
				final := data[j]
				if isStrippableCSIQuery(body, final) {
					i = j + 1
					continue
				}
			}
		case ']': // OSC
			j := i + 2
			end := -1
			seqEnd := -1
			for j < len(data) && j-(i+2) < 256 {
				if data[j] == 0x07 {
					end = j
					seqEnd = j + 1
					break
				}
				if data[j] == 0x1b && j+1 < len(data) && data[j+1] == '\\' {
					end = j
					seqEnd = j + 2
					break
				}
				j++
			}
			if end > i+2 && isStrippableOSCQuery(string(data[i+2:end])) {
				i = seqEnd
				continue
			}
		}
		out.WriteByte(data[i])
		i++
	}
	return out.Bytes()
}

func isStrippableCSIQuery(body string, final byte) bool {
	switch final {
	case 'n': // DSR / CPR / color-scheme query
		return true
	case 'c': // DA1 / DA2 / DA3
		return isParamChars(body, ">=?0123456789;")
	case 'p': // DECRQM ($p)
		return strings.HasSuffix(body, "$") && isParamChars(body[:len(body)-1], "?0123456789;")
	case 'q': // XTVERSION (>q); keep DECSCUSR (space-intermediate q)
		return strings.HasPrefix(body, ">")
	case 'u': // Kitty keyboard query (?u); keep bare restore-cursor (u)
		return strings.HasPrefix(body, "?")
	}
	return false
}

func isStrippableOSCQuery(payload string) bool {
	// OSC 10;?, OSC 11;?, OSC 12;?, OSC 4;idx;?
	parts := strings.Split(payload, ";")
	if len(parts) < 2 {
		return false
	}
	switch parts[0] {
	case "10", "11", "12":
		return parts[1] == "?"
	case "4":
		return len(parts) >= 3 && parts[2] == "?"
	}
	return false
}

func isParamChars(s, allowed string) bool {
	for i := 0; i < len(s); i++ {
		if strings.IndexByte(allowed, s[i]) < 0 {
			return false
		}
	}
	return true
}

func ensureValidUTF8Tail(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}
