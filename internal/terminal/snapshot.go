package terminal

import (
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	DefaultSnapshotLines = 80
	MaxSnapshotLines     = 400
	DefaultSnapshotBytes = 16 << 10
	MaxSnapshotBytes     = 16 << 10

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

// Snapshot returns a cleaned tail capture of a live or recently exited shell
// directly from its server-side headless VT screen mirror.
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
	status := "running"
	var procExitCode *int
	if s.exited {
		status = "exited"
		if s.cmd.ProcessState != nil {
			code := s.cmd.ProcessState.ExitCode()
			procExitCode = &code
		}
	}
	snap := s.screen.Snapshot(lines, maxBytes)
	if snap.Cwd == "" {
		snap.Cwd = s.cmd.Dir
	}
	s.mu.Unlock()

	snap.TerminalID = key.ID
	snap.Status = status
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

func buildSnapshotFromRaw(raw []byte, lines, maxBytes int) Snapshot {
	screen := newVTScreen(120, 40, "", nil, nil)
	defer screen.Close()
	// Normalize bare LF in synthetic inputs to CRLF like a real PTY line discipline.
	normalized := normalizeSyntheticLineEndings(raw)
	screen.Write(normalized)
	return screen.Snapshot(lines, maxBytes)
}

func normalizeSyntheticLineEndings(raw []byte) []byte {
	if len(raw) == 0 {
		return raw
	}
	out := make([]byte, 0, len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] == '\n' && (i == 0 || raw[i-1] != '\r') {
			out = append(out, '\r', '\n')
			continue
		}
		out = append(out, raw[i])
	}
	return out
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
		used := 0
		keepFrom := len(allLines)
		for i := len(allLines) - 1; i >= 0; i-- {
			need := len(allLines[i])
			if keepFrom < len(allLines) {
				need++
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
			tail := allLines[len(allLines)-1]
			joined = ensureValidUTF8Tail(tail, maxBytes)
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
