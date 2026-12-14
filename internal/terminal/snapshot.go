package terminal

import (
	"bytes"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

const (
	DefaultSnapshotLines = 80
	MaxSnapshotLines     = 400
	DefaultSnapshotBytes = 16 << 10
	MaxSnapshotBytes     = 16 << 10

	snapshotRawTailBytes = 256 << 10
	maxTrackedCommandLen = 512
)

// ErrNotFound reports that a terminal session does not exist or is closing.
var ErrNotFound = errors.New("terminal session not found")

// Snapshot is a cleaned, read-only text capture of a terminal's recent output.
type Snapshot struct {
	TerminalID    string `json:"terminalId"`
	Cwd           string `json:"cwd,omitempty"`
	Status        string `json:"status"`
	Command       string `json:"command,omitempty"`
	ExitCode      *int   `json:"exitCode,omitempty"`
	Text          string `json:"text"`
	Lines         int    `json:"lines"`
	Truncated     bool   `json:"truncated,omitempty"`
	AltScreen     bool   `json:"altScreen,omitempty"`
	SensitiveHint bool   `json:"sensitiveHint,omitempty"`
}

// Snapshot returns a cleaned tail capture of a live or recently exited shell.
func (m *Manager) Snapshot(key Key, lines, maxBytes int) (Snapshot, error) {
	if lines <= 0 {
		lines = DefaultSnapshotLines
	}
	if lines > MaxSnapshotLines {
		lines = MaxSnapshotLines
	}
	if maxBytes <= 0 || maxBytes > MaxSnapshotBytes {
		maxBytes = DefaultSnapshotBytes
	}

	m.mu.Lock()
	s := m.sessions[key]
	m.mu.Unlock()
	if s == nil {
		return Snapshot{}, ErrNotFound
	}
	select {
	case <-s.Closing:
		return Snapshot{}, ErrNotFound
	default:
	}

	s.mu.Lock()
	cwd := s.cmd.Dir
	status := "running"
	var procExitCode *int
	if s.exited {
		status = "exited"
		if s.cmd.ProcessState != nil {
			code := s.cmd.ProcessState.ExitCode()
			procExitCode = &code
		}
	}
	raw, rawTrimmed := s.history.tailBytes(snapshotRawTailBytes)
	lastCmd := s.osc.lastCommand
	lastExit := cloneIntPtr(s.osc.lastExitCode)
	s.mu.Unlock()

	snap := buildSnapshotFromRaw(raw, lines, maxBytes)
	snap.TerminalID = key.ID
	snap.Cwd = cwd
	snap.Status = status
	if rawTrimmed {
		snap.Truncated = true
	}
	if snap.Command == "" && lastCmd != "" && snap.ExitCode == nil {
		// Preserve passive OSC 133 metadata when the raw tail started mid-output.
		if snap.Text != "" {
			snap.Command = lastCmd
			if lastExit != nil {
				snap.ExitCode = lastExit
			}
		}
	}
	if snap.ExitCode == nil && procExitCode != nil {
		snap.ExitCode = procExitCode
	}
	return snap, nil
}

func cloneIntPtr(v *int) *int {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func (h *outputHistory) tailBytes(limit int) ([]byte, bool) {
	if len(h.frames) == 0 || limit <= 0 {
		return nil, h.first > 1
	}
	total := 0
	startIdx := len(h.frames)
	trimmed := h.first > 1
	for i := len(h.frames) - 1; i >= 0; i-- {
		n := len(h.frames[i].Data)
		if n == 0 {
			continue
		}
		if total+n > limit && total > 0 {
			trimmed = true
			break
		}
		total += n
		startIdx = i
	}
	if total == 0 {
		return nil, trimmed
	}
	out := make([]byte, 0, min(total, limit))
	for i := startIdx; i < len(h.frames); i++ {
		data := h.frames[i].Data
		if len(data) == 0 {
			continue
		}
		if len(out) == 0 && total > limit {
			skip := total - limit
			if skip < len(data) {
				data = data[skip:]
			} else {
				data = nil
			}
			trimmed = true
		}
		out = append(out, data...)
	}
	return out, trimmed
}

type oscBlock struct {
	commandStart int
	commandEnd   int
	outputStart  int
	outputEnd    int
	hasOutput    bool
	finished     bool
	exitCode     *int
}

type oscEvent struct {
	kind     byte // 'A', 'B', 'C', 'D'
	exitCode *int
	start    int
	end      int
}

func scanOSC133Events(raw []byte) []oscEvent {
	var events []oscEvent
	for i := 0; i < len(raw); i++ {
		if raw[i] != 0x1b || i+5 >= len(raw) || raw[i+1] != ']' {
			continue
		}
		if !bytes.HasPrefix(raw[i+2:], []byte("133;")) {
			continue
		}
		payloadStart := i + 6
		end := -1
		seqEnd := -1
		for j := payloadStart; j < len(raw) && j-payloadStart < 128; j++ {
			if raw[j] == 0x07 {
				end = j
				seqEnd = j + 1
				break
			}
			if raw[j] == 0x1b && j+1 < len(raw) && raw[j+1] == '\\' {
				end = j
				seqEnd = j + 2
				break
			}
		}
		if end < 0 || end == payloadStart {
			continue
		}
		payload := string(raw[payloadStart:end])
		kind := payload[0]
		if kind != 'A' && kind != 'B' && kind != 'C' && kind != 'D' {
			i = seqEnd - 1
			continue
		}
		ev := oscEvent{kind: kind, start: i, end: seqEnd}
		if kind == 'D' && len(payload) > 2 && payload[1] == ';' {
			codePart := payload[2:]
			if semi := strings.IndexByte(codePart, ';'); semi >= 0 {
				codePart = codePart[:semi]
			}
			if code, err := strconv.Atoi(strings.TrimSpace(codePart)); err == nil {
				ev.exitCode = &code
			}
		}
		events = append(events, ev)
		i = seqEnd - 1
	}
	return events
}

func detectAltScreen(raw []byte) bool {
	alt := false
	for i := 0; i < len(raw); i++ {
		if raw[i] != 0x1b || i+4 >= len(raw) || raw[i+1] != '[' || raw[i+2] != '?' {
			continue
		}
		j := i + 3
		for j < len(raw) && j-i < 32 && ((raw[j] >= '0' && raw[j] <= '9') || raw[j] == ';') {
			j++
		}
		if j >= len(raw) || (raw[j] != 'h' && raw[j] != 'l') {
			continue
		}
		params := string(raw[i+3 : j])
		for _, p := range strings.Split(params, ";") {
			if p == "1049" || p == "1047" || p == "47" {
				alt = raw[j] == 'h'
			}
		}
		i = j
	}
	return alt
}

func extractOSC133Blocks(raw []byte) []oscBlock {
	events := scanOSC133Events(raw)
	if len(events) == 0 {
		return nil
	}
	var blocks []oscBlock
	var cur *oscBlock
	for _, ev := range events {
		switch ev.kind {
		case 'A':
			if cur != nil && cur.hasOutput && !cur.finished {
				cur.outputEnd = ev.start
				cur.finished = true
				blocks = append(blocks, *cur)
			}
			cur = nil
		case 'B':
			if cur != nil && cur.hasOutput && !cur.finished {
				cur.outputEnd = ev.start
				cur.finished = true
				blocks = append(blocks, *cur)
			}
			cur = &oscBlock{commandStart: ev.end, commandEnd: ev.end}
		case 'C':
			if cur == nil {
				cur = &oscBlock{commandStart: ev.start, commandEnd: ev.start}
			} else if !cur.hasOutput {
				cur.commandEnd = ev.start
			}
			cur.outputStart = ev.end
			cur.outputEnd = len(raw)
			cur.hasOutput = true
		case 'D':
			if cur != nil && cur.hasOutput {
				cur.outputEnd = ev.start
				cur.finished = true
				cur.exitCode = ev.exitCode
				blocks = append(blocks, *cur)
				cur = nil
			}
		}
	}
	if cur != nil && cur.hasOutput {
		cur.outputEnd = len(raw)
		blocks = append(blocks, *cur)
	}
	return blocks
}

func cleanCommandLine(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	cleaned := cleanTerminalText(raw)
	if idx := strings.IndexByte(cleaned, '\n'); idx >= 0 {
		cleaned = cleaned[:idx]
	}
	cleaned = strings.TrimSpace(cleaned)
	if len(cleaned) > maxTrackedCommandLen {
		cleaned = truncateUTF8(cleaned, maxTrackedCommandLen)
	}
	return cleaned
}

func buildSnapshotFromRaw(raw []byte, lines, maxBytes int) Snapshot {
	snap := Snapshot{
		AltScreen: detectAltScreen(raw),
	}
	if len(raw) == 0 {
		return snap
	}

	var chosenRaw []byte
	blocks := extractOSC133Blocks(raw)
	for i := len(blocks) - 1; i >= 0; i-- {
		b := blocks[i]
		if b.outputStart < 0 || b.outputEnd < b.outputStart || b.outputEnd > len(raw) {
			continue
		}
		outSlice := raw[b.outputStart:b.outputEnd]
		cleaned := cleanTerminalText(outSlice)
		cmd := cleanCommandLine(raw[b.commandStart:b.commandEnd])
		if cleaned != "" || (b.exitCode != nil && *b.exitCode != 0) {
			snap.Command = cmd
			snap.ExitCode = cloneIntPtr(b.exitCode)
			chosenRaw = outSlice
			break
		}
	}
	if chosenRaw == nil {
		chosenRaw = raw
	}

	cleaned := cleanTerminalText(chosenRaw)
	if cleaned == "" {
		return snap
	}
	text, lineCount, truncated := clipTailLinesAndBytes(cleaned, lines, maxBytes)
	snap.Text = text
	snap.Lines = lineCount
	snap.Truncated = truncated
	snap.SensitiveHint = DetectSensitiveOutput(text)
	return snap
}

// cleanTerminalText strips ANSI/OSC/CSI escapes, collapses carriage-return
// progress bars, resolves simple backspaces, and normalizes line endings.
func cleanTerminalText(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	stripped := ansi.Strip(string(raw))
	stripped = strings.ReplaceAll(stripped, "\r\n", "\n")

	rawLines := strings.Split(stripped, "\n")
	cleaned := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		// Resolve carriage-return overwrites (e.g. spinners and progress bars).
		if strings.ContainsRune(line, '\r') {
			parts := strings.Split(line, "\r")
			chosen := ""
			for i := len(parts) - 1; i >= 0; i-- {
				if parts[i] != "" {
					chosen = parts[i]
					break
				}
			}
			line = chosen
		}
		// Resolve simple backspace edits and drop stray control characters.
		if strings.IndexFunc(line, func(r rune) bool { return r < 0x20 && r != '\t' || r == 0x7f }) >= 0 {
			buf := make([]rune, 0, len(line))
			for _, r := range line {
				switch {
				case r == '\b':
					if len(buf) > 0 {
						buf = buf[:len(buf)-1]
					}
				case r == '\t' || (r >= 0x20 && r != 0x7f && unicode.IsPrint(r)):
					buf = append(buf, r)
				}
			}
			line = string(buf)
		}
		line = strings.TrimRight(line, " \t")
		cleaned = append(cleaned, line)
	}
	// Trim leading and trailing blank lines.
	start := 0
	for start < len(cleaned) && cleaned[start] == "" {
		start++
	}
	end := len(cleaned)
	for end > start && cleaned[end-1] == "" {
		end--
	}
	if start >= end {
		return ""
	}
	return strings.Join(cleaned[start:end], "\n")
}

func clipTailLinesAndBytes(text string, maxLines, maxBytes int) (string, int, bool) {
	allLines := strings.Split(text, "\n")
	truncated := false
	if maxLines > 0 && len(allLines) > maxLines {
		allLines = allLines[len(allLines)-maxLines:]
		truncated = true
	}
	joined := strings.Join(allLines, "\n")
	if maxBytes > 0 && len(joined) > maxBytes {
		truncated = true
		// Keep as many complete trailing lines as fit within maxBytes.
		used := 0
		keepFrom := len(allLines)
		for i := len(allLines) - 1; i >= 0; i-- {
			need := len(allLines[i])
			if keepFrom < len(allLines) {
				need++ // newline separator
			}
			if used+need > maxBytes {
				break
			}
			used += need
			keepFrom = i
		}
		if keepFrom < len(allLines) {
			allLines = allLines[keepFrom:]
			joined = strings.Join(allLines, "\n")
		} else {
			// Single trailing line exceeds maxBytes: keep its UTF-8 tail.
			tail := allLines[len(allLines)-1]
			start := len(tail) - maxBytes
			for start < len(tail) && !utf8.RuneStart(tail[start]) {
				start++
			}
			joined = tail[start:]
			allLines = []string{joined}
		}
	}
	return joined, len(allLines), truncated
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

var sensitivePatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\bauthorization:\s*(?:bearer|basic)\s+\S{8,}`),
	regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}\b`),
	regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}\b`),
	regexp.MustCompile(`\bsk-(?:ant-|proj-)?[A-Za-z0-9_-]{20,}\b`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`),
	regexp.MustCompile(`(?i)\b[A-Z0-9_]*(?:API_KEY|SECRET_KEY|ACCESS_TOKEN|AUTH_TOKEN|PRIVATE_KEY|PASSWORD)\s*=\s*["']?[A-Za-z0-9_./+:-]{12,}["']?`),
}

// DetectSensitiveOutput flags high-confidence credential patterns without
// mutating captured logs so users can inspect and remove them before sending.
func DetectSensitiveOutput(text string) bool {
	if text == "" {
		return false
	}
	for _, re := range sensitivePatterns {
		if re.FindStringIndex(text) != nil {
			return true
		}
	}
	return false
}

// oscMetadata passively tracks the latest OSC 133 command and exit code from
// live PTY chunks for Summary listings without modifying user shell profiles.
type oscMetadata struct {
	state        uint8 // 0=ground, 1=sawESC, 2=inOSC, 3=inOSCSeenESC
	oscBuf       []byte
	capturingCmd bool
	cmdBuf       []byte
	lastCommand  string
	lastExitCode *int
}

func (o *oscMetadata) feed(data []byte) {
	for _, b := range data {
		switch o.state {
		case 0: // ground
			if b == 0x1b {
				o.state = 1
			} else if o.capturingCmd {
				if len(o.cmdBuf) < maxTrackedCommandLen*2 {
					o.cmdBuf = append(o.cmdBuf, b)
				}
			}
		case 1: // saw ESC
			if b == ']' {
				o.state = 2
				o.oscBuf = o.oscBuf[:0]
			} else {
				if o.capturingCmd && len(o.cmdBuf)+2 <= maxTrackedCommandLen*2 {
					o.cmdBuf = append(o.cmdBuf, 0x1b, b)
				}
				o.state = 0
			}
		case 2: // in OSC
			if b == 0x07 {
				o.finishOSC()
				o.state = 0
			} else if b == 0x1b {
				o.state = 3
			} else if len(o.oscBuf) < 128 {
				o.oscBuf = append(o.oscBuf, b)
			}
		case 3: // in OSC, saw ESC
			if b == '\\' {
				o.finishOSC()
				o.state = 0
			} else {
				o.state = 0
			}
		}
	}
}

func (o *oscMetadata) finishOSC() {
	if !bytes.HasPrefix(o.oscBuf, []byte("133;")) || len(o.oscBuf) < 5 {
		return
	}
	payload := string(o.oscBuf[4:])
	switch payload[0] {
	case 'A':
		o.capturingCmd = false
		o.cmdBuf = o.cmdBuf[:0]
	case 'B':
		o.capturingCmd = true
		o.cmdBuf = o.cmdBuf[:0]
	case 'C':
		o.capturingCmd = false
		if cmd := cleanCommandLine(o.cmdBuf); cmd != "" {
			o.lastCommand = cmd
			o.lastExitCode = nil
		}
		o.cmdBuf = o.cmdBuf[:0]
	case 'D':
		o.capturingCmd = false
		o.cmdBuf = o.cmdBuf[:0]
		if len(payload) > 2 && payload[1] == ';' {
			codePart := payload[2:]
			if semi := strings.IndexByte(codePart, ';'); semi >= 0 {
				codePart = codePart[:semi]
			}
			if code, err := strconv.Atoi(strings.TrimSpace(codePart)); err == nil {
				o.lastExitCode = &code
			}
		}
	}
}
