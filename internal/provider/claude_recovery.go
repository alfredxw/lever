package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"lever/internal/model"
)

var errClaudeInputNotSaved = errors.New("Claude Code did not save the original input")

func checkClaudeContinuation(ctx context.Context, in Input) error {
	if !in.Recovery.Continue {
		return errors.Join(ErrUnconfirmed, errors.New("Claude requires a confirmed pause to continue this reply"))
	}
	if !in.Recovery.ResumeFailed && in.Recovery.NativeTurnID == nil {
		return errors.Join(ErrUnconfirmed, errors.New("Claude requires a confirmed pause to continue this reply"))
	}
	wrap := func(err error) error {
		if in.Recovery.ResumeFailed {
			return err
		}
		return errors.Join(ErrUnconfirmed, err)
	}
	if len(sharedClaudeSessions(ConfigurationDirectory(in.Provider))[in.Session.NativeID]) > 0 {
		return wrap(errors.New("Another Claude Code process has this conversation open"))
	}
	tip, laterPrompt, err := claudeCheckpointState(ctx, in.Provider, in.Session.NativeID, in.RunID)
	if err != nil {
		return wrap(err)
	}
	if in.Recovery.CrashRecovery {
		if laterPrompt {
			return errors.Join(ErrUnconfirmed, errors.New("The saved Claude Code conversation received a newer prompt after the interruption"))
		}
		return nil
	}
	if !in.Recovery.ResumeFailed && tip != *in.Recovery.NativeTurnID {
		return errors.Join(ErrUnconfirmed, errors.New("The saved Claude Code conversation changed after the reply was paused"))
	}
	return nil
}

func findClaudeTranscriptPath(ctx context.Context, config model.Provider, sessionID string) (string, error) {
	if !sharedUUID.MatchString(sessionID) {
		return "", errors.New("Claude did not return a valid session ID")
	}
	projects := filepath.Join(ConfigurationDirectory(config), "projects")
	entries, err := os.ReadDir(projects)
	if err != nil {
		return "", err
	}
	var path string
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if !entry.IsDir() {
			continue
		}
		candidate := filepath.Join(projects, entry.Name(), sessionID+".jsonl")
		if info, err := os.Lstat(candidate); err == nil && info.Mode().IsRegular() {
			if path != "" {
				return "", errors.New("Claude Code has more than one copy of this conversation")
			}
			path = candidate
		}
	}
	if path == "" {
		return "", errors.New("Claude Code could not find the saved conversation")
	}
	return path, nil
}

// Use the last saved message as the resume boundary and verify that this
// conversation includes the original input. Empty continuation frames have
// their own acknowledgement IDs but are not stored as user messages.
func claudeCheckpoint(ctx context.Context, config model.Provider, sessionID, runID string) (string, error) {
	tip, _, err := claudeCheckpointState(ctx, config, sessionID, runID)
	return tip, err
}

func isClaudeUserPromptMessage(raw json.RawMessage) bool {
	c := bytes.TrimSpace(raw)
	if len(c) == 0 {
		return true
	}
	if c[0] == '"' {
		return true
	}
	var blocks []struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(c, &blocks) != nil {
		return false
	}
	for _, b := range blocks {
		if isClaudeToolResultBlock(b.Type) {
			return false
		}
	}
	return len(blocks) > 0
}

func claudeCheckpointState(ctx context.Context, config model.Provider, sessionID, runID string) (tip string, laterPrompt bool, err error) {
	path, err := findClaudeTranscriptPath(ctx, config, sessionID)
	if err != nil {
		return "", false, err
	}
	var decodeErr error
	found := false
	lineIndex := 0
	err = readSharedLinesBackwards(ctx, path, 0, func(line []byte) bool {
		idx := lineIndex
		lineIndex++
		var event claudeSharedEvent
		if uerr := json.Unmarshal(line, &event); uerr != nil {
			// A hard crash can leave a single truncated trailing JSONL line.
			if idx == 0 {
				return false
			}
			decodeErr = uerr
			return true
		}
		if event.Side || event.ID == "" || (event.Type != "user" && event.Type != "assistant") {
			return false
		}
		if tip == "" {
			tip = event.ID
		}
		if event.Type == "user" && event.ID == runID {
			found = true
			return true
		}
		if event.Type == "user" && !event.Meta && !event.Summary && isClaudeUserPromptMessage(event.Message.Content) {
			laterPrompt = true
		}
		return false
	})
	if err := errors.Join(err, decodeErr); err != nil {
		return "", false, err
	}
	if !found {
		return "", false, errClaudeInputNotSaved
	}
	return tip, laterPrompt, nil
}

const (
	claudeRefusalBackupSuffix = ".refusal.bak"
	claudeRefusalTailPeek     = 512 << 10
)

type claudeRefusalTurn struct {
	startOffset   int64
	sawAssistant  bool
	lastSynthetic bool
	lastRefusal   bool
}

func (t claudeRefusalTurn) terminalRefusal() bool {
	return t.sawAssistant && t.lastSynthetic && t.lastRefusal
}

type claudeRefusalLine struct {
	Type           string `json:"type"`
	Subtype        string `json:"subtype"`
	Sidechain      bool   `json:"isSidechain"`
	Meta           bool   `json:"isMeta"`
	Virtual        bool   `json:"isVirtual"`
	CompactSummary bool   `json:"isCompactSummary"`
	Message        *struct {
		Model       string `json:"model"`
		StopReason  string `json:"stop_reason"`
		StopDetails *struct {
			Type string `json:"type"`
		} `json:"stop_details"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

func (l claudeRefusalLine) isPrompt() bool {
	if l.Type != "user" || l.Sidechain || l.Meta || l.Virtual || l.CompactSummary || l.Message == nil {
		return false
	}
	return isClaudeUserPromptMessage(l.Message.Content) && len(bytes.TrimSpace(l.Message.Content)) > 0
}

func claudeLineIsRefusal(l claudeRefusalLine) bool {
	if l.Message == nil {
		return false
	}
	if l.Message.StopReason == "refusal" {
		return true
	}
	if l.Message.StopDetails != nil && strings.Contains(strings.ToLower(l.Message.StopDetails.Type), "refusal") {
		return true
	}
	return false
}

// pruneClaudeTrailingRefusal removes trailing synthetic refusal turns from a
// Claude Code session JSONL before --resume (backing up to .refusal.bak first).
// Claude Code CLI otherwise merges the refused prompt into every subsequent
// resumed turn, permanently poisoning the session.
func pruneClaudeTrailingRefusal(config model.Provider, sessionID string) (pruned, hasCleanTurns bool) {
	if !sharedUUID.MatchString(sessionID) {
		return false, true
	}
	if len(sharedClaudeSessions(ConfigurationDirectory(config))[sessionID]) > 0 {
		return false, true
	}
	path, err := findClaudeTranscriptPath(context.Background(), config, sessionID)
	if err != nil {
		return false, true
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return false, true
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil || st.Size() == 0 {
		return false, true
	}
	start := max(int64(0), st.Size()-claudeRefusalTailPeek)
	peek := make([]byte, st.Size()-start)
	n, err := f.ReadAt(peek, start)
	if err != nil && !errors.Is(err, io.EOF) {
		return false, true
	}
	peek = peek[:n]
	if !bytes.Contains(peek, []byte(`"<synthetic>"`)) && !bytes.Contains(peek, []byte(`"model_refusal_no_fallback"`)) {
		if start == 0 || bytes.Contains(peek, []byte(`"type":"assistant"`)) || bytes.Contains(peek, []byte(`"type": "assistant"`)) {
			return false, true
		}
	}

	var turns []claudeRefusalTurn
	var offset int64
	queueStart := int64(-1)
	r := bufio.NewReaderSize(f, 64<<10)
	for {
		line, rerr := r.ReadBytes('\n')
		lineStart := offset
		offset += int64(len(line))
		if len(bytes.TrimSpace(line)) > 0 {
			var l claudeRefusalLine
			if json.Unmarshal(line, &l) == nil {
				switch {
				case l.isPrompt():
					begin := lineStart
					if queueStart >= 0 {
						begin = queueStart
					}
					turns = append(turns, claudeRefusalTurn{startOffset: begin})
					queueStart = -1
				case l.Type == "queue-operation":
					if queueStart < 0 {
						queueStart = lineStart
					}
				default:
					queueStart = -1
				}
				if !l.Sidechain && len(turns) > 0 {
					cur := &turns[len(turns)-1]
					switch {
					case l.Type == "system" && l.Subtype == "model_refusal_no_fallback":
						cur.sawAssistant = true
						cur.lastSynthetic = true
						cur.lastRefusal = true
					case l.Type == "assistant" && l.Message != nil:
						cur.sawAssistant = true
						cur.lastSynthetic = l.Message.Model == "<synthetic>"
						cur.lastRefusal = claudeLineIsRefusal(l)
					}
				}
			}
		}
		if rerr != nil {
			if !errors.Is(rerr, io.EOF) {
				return false, true
			}
			break
		}
	}
	if len(turns) == 0 || !turns[len(turns)-1].terminalRefusal() {
		return false, len(turns) > 0
	}
	firstRefused := len(turns) - 1
	for firstRefused > 0 && turns[firstRefused-1].terminalRefusal() {
		firstRefused--
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return false, true
	}
	bakPath := path + claudeRefusalBackupSuffix
	bak, err := os.OpenFile(bakPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return false, true
	}
	if _, err := io.Copy(bak, f); err != nil {
		_ = bak.Close()
		return false, true
	}
	if err := bak.Close(); err != nil {
		return false, true
	}
	if firstRefused > 0 {
		if err := f.Truncate(turns[firstRefused].startOffset); err != nil {
			return false, true
		}
		_ = f.Sync()
		slog.Info("pruned trailing synthetic refusal from Claude transcript", "session", sessionID, "backup", bakPath)
		return true, true
	}
	_ = f.Close()
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, true
	}
	slog.Info("removed first-turn synthetic refusal Claude transcript", "session", sessionID, "backup", bakPath)
	return true, false
}
