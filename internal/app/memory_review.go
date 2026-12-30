package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"lever/internal/model"
	"lever/internal/provider"
	"lever/internal/store"
)

const (
	agentMemoryMetaFilename      = "memory-meta.json"
	maxMemoryMetaReadLen         = 256 << 10
	maxMemorySuggestionRunes     = 300
	maxMemoryReasonRunes         = 240
	maxMemoryUtteranceRunes      = 400
	defaultMemoryUtteranceLimit  = 80
	maxMemoryUtteranceLimit      = 200
	maxMemoryUtterancePayloadLen = 24 << 10
	memoryReviewContextRunBytes  = 128 << 10
)

var memorySecretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`),
	regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{16,}`),
	regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9_]{20,}`),
	regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}`),
	regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{16,}`),
	regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{12,}`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{20,}`),
	regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]{16,}`),
	regexp.MustCompile(`https?://[^/\s:@]+:[^/\s@]+@`),
	regexp.MustCompile(`(?i)\b(?:api[_-]?key|client[_-]?secret|access[_-]?token|refresh[_-]?token|private[_-]?key|password|passwd|secret)\s*[:=]\s*['"]?[A-Za-z0-9._~+/=-]{12,}`),
}

type agentMemoryMeta struct {
	LastDreamedSeq int64                    `json:"lastDreamedSeq,omitempty"`
	LastReviewedAt string                   `json:"lastReviewedAt,omitempty"`
	Pending        []model.MemorySuggestion `json:"pending,omitempty"`
	Ignored        []string                 `json:"ignored,omitempty"`
	LastAutoUpdate *model.MemoryAutoUpdate  `json:"lastAutoUpdate,omitempty"`
}

func (m agentMemoryMeta) isEmpty() bool {
	return m.LastDreamedSeq == 0 &&
		m.LastReviewedAt == "" &&
		len(m.Pending) == 0 &&
		len(m.Ignored) == 0 &&
		m.LastAutoUpdate == nil
}

func (a *App) agentMemoryMetaPath(agentID string) (string, error) {
	memPath, err := a.agentMemoryPath(agentID)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(memPath), agentMemoryMetaFilename), nil
}

func readAgentMemoryMeta(path string) (agentMemoryMeta, bool, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return agentMemoryMeta{}, false, nil
	}
	if err != nil {
		return agentMemoryMeta{}, false, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxMemoryMetaReadLen+1))
	if err != nil {
		return agentMemoryMeta{}, true, err
	}
	if len(data) == 0 {
		return agentMemoryMeta{}, true, nil
	}
	var meta agentMemoryMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return agentMemoryMeta{}, true, nil
	}
	return meta, true, nil
}

func writeAgentMemoryMetaAtomic(path string, meta agentMemoryMeta) error {
	if meta.isEmpty() {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".memory-meta.*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, 0600); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func buildAgentMemoryView(path, content string, meta agentMemoryMeta) model.AgentMemory {
	return model.AgentMemory{
		Content:        content,
		Bytes:          len(content),
		MaxBytes:       model.MaxAgentMemoryBytes,
		Path:           path,
		Truncated:      len(content) > model.MaxAgentMemoryBytes,
		LastReviewedAt: meta.LastReviewedAt,
		Pending:        slices.Clone(meta.Pending),
		Ignored:        slices.Clone(meta.Ignored),
		LastAutoUpdate: cloneMemoryAutoUpdate(meta.LastAutoUpdate),
	}
}

func cloneMemoryAutoUpdate(u *model.MemoryAutoUpdate) *model.MemoryAutoUpdate {
	if u == nil {
		return nil
	}
	cp := *u
	cp.AddedLines = slices.Clone(u.AddedLines)
	cp.RemovedLines = slices.Clone(u.RemovedLines)
	return &cp
}

func stripMemoryBulletPrefix(line string) string {
	s := strings.TrimSpace(line)
	for _, prefix := range []string{"- ", "* ", "+ "} {
		if rest, ok := strings.CutPrefix(s, prefix); ok {
			return strings.TrimSpace(rest)
		}
	}
	return s
}

// memoryLessonKey reduces a memory entry to lowercase letters and digits so
// spacing, bullet markers, punctuation, and case do not bypass dedup or tombstones.
func memoryLessonKey(text string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(stripMemoryBulletPrefix(text)) {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func memoryContainsSecret(text string) bool {
	for _, re := range memorySecretPatterns {
		if re.MatchString(text) {
			return true
		}
	}
	return false
}

func memoryEntryLines(content string) []string {
	var lines []string
	for _, raw := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		lines = append(lines, trimmed)
	}
	return lines
}

func memoryContentHasKey(content, key string) bool {
	if key == "" {
		return false
	}
	for _, line := range memoryEntryLines(content) {
		if memoryLessonKey(line) == key {
			return true
		}
	}
	return false
}

func ignoredHasKey(ignored []string, key string) (string, bool) {
	if key == "" {
		return "", false
	}
	for _, item := range ignored {
		if memoryLessonKey(item) == key {
			return item, true
		}
	}
	return "", false
}

func prependIgnoredEntry(ignored []string, text string) []string {
	cleaned := strings.TrimSpace(stripMemoryBulletPrefix(strings.ReplaceAll(text, "\r\n", "\n")))
	if cleaned == "" {
		return ignored
	}
	if nl := strings.IndexByte(cleaned, '\n'); nl >= 0 {
		cleaned = strings.TrimSpace(cleaned[:nl])
	}
	key := memoryLessonKey(cleaned)
	if key == "" {
		return ignored
	}
	if utf8.RuneCountInString(cleaned) > maxMemorySuggestionRunes {
		cleaned = string([]rune(cleaned)[:maxMemorySuggestionRunes])
	}
	out := make([]string, 0, min(len(ignored)+1, model.MaxMemoryIgnored))
	out = append(out, cleaned)
	for _, item := range ignored {
		if memoryLessonKey(item) == key {
			continue
		}
		out = append(out, item)
		if len(out) >= model.MaxMemoryIgnored {
			break
		}
	}
	return out
}

func removeIgnoredMatchingContent(ignored []string, text string) ([]string, bool) {
	if len(ignored) == 0 || strings.TrimSpace(text) == "" {
		return ignored, false
	}
	keys := map[string]bool{}
	for _, line := range memoryEntryLines(text) {
		if k := memoryLessonKey(line); k != "" {
			keys[k] = true
		}
	}
	if len(keys) == 0 {
		return ignored, false
	}
	out := make([]string, 0, len(ignored))
	changed := false
	for _, item := range ignored {
		if keys[memoryLessonKey(item)] {
			changed = true
			continue
		}
		out = append(out, item)
	}
	if !changed {
		return ignored, false
	}
	return out, true
}

func computeMemoryLineDiff(before, after string) (added, removed []string) {
	beforeLines := memoryEntryLines(before)
	afterLines := memoryEntryLines(after)
	beforeCounts := map[string]int{}
	for _, l := range beforeLines {
		beforeCounts[l]++
	}
	afterCounts := map[string]int{}
	for _, l := range afterLines {
		afterCounts[l]++
	}
	remBefore := make(map[string]int, len(beforeCounts))
	for k, v := range beforeCounts {
		remBefore[k] = v
	}
	for _, l := range afterLines {
		if remBefore[l] > 0 {
			remBefore[l]--
			continue
		}
		added = append(added, stripMemoryBulletPrefix(l))
	}
	remAfter := make(map[string]int, len(afterCounts))
	for k, v := range afterCounts {
		remAfter[k] = v
	}
	for _, l := range beforeLines {
		if remAfter[l] > 0 {
			remAfter[l]--
			continue
		}
		removed = append(removed, stripMemoryBulletPrefix(l))
	}
	return added, removed
}

func clipRunesEllipsis(text string, limit int) string {
	trimmed := strings.TrimSpace(text)
	if limit <= 0 || utf8.RuneCountInString(trimmed) <= limit {
		return trimmed
	}
	return strings.TrimSpace(string([]rune(trimmed)[:limit])) + "…"
}

func normalizeSingleSuggestionText(raw string) (string, error) {
	if err := validateMemoryText(raw); err != nil {
		return "", err
	}
	cleaned := strings.ReplaceAll(raw, "\r\n", "\n")
	cleaned = strings.TrimSpace(strings.Trim(cleaned, "`"))
	parts := make([]string, 0, 2)
	for _, line := range strings.Split(cleaned, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "```") {
			continue
		}
		parts = append(parts, stripMemoryBulletPrefix(line))
	}
	joined := strings.TrimSpace(strings.Join(parts, " "))
	if utf8.RuneCountInString(joined) > maxMemorySuggestionRunes {
		return "", invalid(fmt.Sprintf("Memory suggestion must be at most %d characters", maxMemorySuggestionRunes))
	}
	return joined, nil
}

func removeSingleMemoryLine(content, target string) (string, bool) {
	targetKey := memoryLessonKey(target)
	targetPlain := strings.TrimSpace(stripMemoryBulletPrefix(target))
	if targetPlain == "" && targetKey == "" {
		return content, false
	}
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	idx := -1
	for i, raw := range lines {
		if strings.TrimSpace(raw) == strings.TrimSpace(target) ||
			strings.TrimSpace(stripMemoryBulletPrefix(raw)) == targetPlain {
			idx = i
			break
		}
	}
	if idx < 0 && targetKey != "" {
		for i, raw := range lines {
			if strings.HasPrefix(strings.TrimSpace(raw), "#") {
				continue
			}
			if memoryLessonKey(raw) == targetKey {
				idx = i
				break
			}
		}
	}
	if idx < 0 {
		return content, false
	}
	nextLines := append(lines[:idx], lines[idx+1:]...)
	next := strings.Join(nextLines, "\n")
	if strings.TrimSpace(next) == "" {
		return "", true
	}
	return strings.TrimRight(next, "\n") + "\n", true
}

func isValidMemoryReviewMode(mode string) bool {
	return mode == "" || mode == "review" || mode == "auto"
}

func (a *App) validateMemoryAutoWriteLines(added []string, ignored []string) error {
	for _, line := range added {
		if memoryContainsSecret(line) {
			return invalid("Refused to store potential secret or credential in MEMORY.md")
		}
		if prev, matched := ignoredHasKey(ignored, memoryLessonKey(line)); matched {
			return conflict(fmt.Sprintf("Skipped entry matching an ignored memory suggestion: %q", prev))
		}
	}
	return nil
}

func (a *App) autoMemoryWrite(ctx context.Context, run model.Run, input MemoryWriteInput) (model.AgentMemory, error) {
	agentID := run.AgentID
	agent, err := store.Get[model.Agent](ctx, a.Store.ReadDB(), "SELECT data FROM agents WHERE id=?", agentID)
	if err != nil {
		return model.AgentMemory{}, err
	}
	if agent.Archived {
		return model.AgentMemory{}, conflict("The Agent is archived")
	}
	if !agent.Profile.EffectiveMemoryEnabled() {
		return model.AgentMemory{}, conflict("Persistent memory is disabled for this Agent")
	}
	path, err := a.agentMemoryPath(agentID)
	if err != nil {
		return model.AgentMemory{}, err
	}
	metaPath, err := a.agentMemoryMetaPath(agentID)
	if err != nil {
		return model.AgentMemory{}, err
	}

	action := strings.ToLower(strings.TrimSpace(input.Action))
	mu := a.agentMemoryLock(agentID)
	mu.Lock()
	existing, existed, err := readAgentMemoryFile(path)
	if err != nil {
		mu.Unlock()
		return model.AgentMemory{}, err
	}
	meta, _, err := readAgentMemoryMeta(metaPath)
	if err != nil {
		mu.Unlock()
		return model.AgentMemory{}, err
	}

	var next string
	switch action {
	case "append":
		next, err = formatMemoryAppend(existing, input.Text, true)
		if err != nil {
			mu.Unlock()
			return model.AgentMemory{}, err
		}
		if len(next) > model.MaxAgentMemoryBytes {
			mu.Unlock()
			return model.AgentMemory{}, formatMemoryLimitError(len(next), len(existing))
		}
	case "replace":
		if input.OldText == "" {
			mu.Unlock()
			return model.AgentMemory{}, invalid(`old_text is required for replace; use action "append" to add new entries`)
		}
		if err := validateMemoryText(input.OldText); err != nil {
			mu.Unlock()
			return model.AgentMemory{}, err
		}
		if err := validateMemoryText(input.NewText); err != nil {
			mu.Unlock()
			return model.AgentMemory{}, err
		}
		count := strings.Count(existing, input.OldText)
		if count == 0 {
			mu.Unlock()
			return model.AgentMemory{}, conflict("old_text was not found in current MEMORY.md. Run `lever memory read` first to inspect the latest content.")
		}
		if count > 1 {
			mu.Unlock()
			return model.AgentMemory{}, conflict(fmt.Sprintf("old_text matched %d places in MEMORY.md. Include more surrounding context so it matches uniquely.", count))
		}
		next = strings.Replace(existing, input.OldText, strings.ReplaceAll(input.NewText, "\r\n", "\n"), 1)
		if strings.TrimSpace(next) == "" {
			next = ""
		}
		if len(next) > model.MaxAgentMemoryBytes {
			mu.Unlock()
			return model.AgentMemory{}, formatMemoryLimitError(len(next), len(existing))
		}
	default:
		mu.Unlock()
		return model.AgentMemory{}, invalid(`action must be "append" or "replace"`)
	}

	if action == "append" {
		for _, line := range memoryEntryLines(input.Text) {
			if memoryContentHasKey(existing, memoryLessonKey(line)) {
				mu.Unlock()
				return model.AgentMemory{}, conflict("A matching entry is already present in MEMORY.md")
			}
		}
	}
	stepAdded, _ := computeMemoryLineDiff(existing, next)
	if err := a.validateMemoryAutoWriteLines(stepAdded, meta.Ignored); err != nil {
		mu.Unlock()
		return model.AgentMemory{}, err
	}

	baseline := existing
	if meta.LastAutoUpdate != nil && meta.LastAutoUpdate.RunID == run.ID && run.ID != "" {
		baseline = meta.LastAutoUpdate.PreviousContent
	}
	if err := writeAgentMemoryAtomic(path, next); err != nil {
		mu.Unlock()
		return model.AgentMemory{}, err
	}
	totalAdded, totalRemoved := computeMemoryLineDiff(baseline, next)
	if len(totalAdded) > 0 || len(totalRemoved) > 0 || baseline != next {
		meta.LastAutoUpdate = &model.MemoryAutoUpdate{
			RunID:           run.ID,
			ChatID:          run.ChatID,
			SessionID:       run.SessionID,
			UpdatedAt:       now(),
			PreviousContent: baseline,
			AddedLines:      totalAdded,
			RemovedLines:    totalRemoved,
		}
	} else if meta.LastAutoUpdate != nil && meta.LastAutoUpdate.RunID == run.ID {
		meta.LastAutoUpdate = nil
	}
	if err := writeAgentMemoryMetaAtomic(metaPath, meta); err != nil {
		_ = restoreAgentMemoryFile(path, existing, existed)
		mu.Unlock()
		return model.AgentMemory{}, err
	}
	view := buildAgentMemoryView(path, next, meta)
	mu.Unlock()
	if err := a.emitAgentMemoryEvent(ctx, agentID); err != nil {
		return model.AgentMemory{}, err
	}
	return view, nil
}

type MemorySuggestInput struct {
	Action    string `json:"action" jsonschema:"'add' to propose a new concise bullet for MEMORY.md, or 'replace' to update/merge/remove an exact unique substring."`
	Text      string `json:"text,omitempty" jsonschema:"Proposed single-sentence memory entry. Leave empty with action='replace' to propose deleting old_text."`
	OldText   string `json:"old_text,omitempty" jsonschema:"Exact unique substring currently in MEMORY.md when action is 'replace'."`
	Reason    string `json:"reason,omitempty" jsonschema:"Brief note explaining what friction or correction motivated this suggestion."`
	SessionID string `json:"session_id,omitempty" jsonschema:"Optional source Lever session ID where the friction occurred."`
	RunID     string `json:"run_id,omitempty" jsonschema:"Optional source Lever run ID within session_id."`
}

type MemorySuggestOutput struct {
	Status     string `json:"status"`
	ID         string `json:"id,omitempty"`
	PendingLen int    `json:"pendingCount"`
	Message    string `json:"message"`
}

func (a *App) lookupMemorySuggestionOrigin(ctx context.Context, agent model.Agent, sessionID, runID string) (chatID, resolvedSessionID, sessionTitle, resolvedRunID string) {
	sessionID = strings.TrimSpace(sessionID)
	runID = strings.TrimSpace(runID)
	if sessionID == "" {
		return "", "", "", ""
	}
	session, err := store.Get[model.Session](ctx, a.Store.ReadDB(), "SELECT data FROM sessions WHERE id=?", sessionID)
	if err != nil || session.AgentID != agent.ID {
		return "", "", "", ""
	}
	chat, err := store.Get[model.Chat](ctx, a.Store.ReadDB(), "SELECT data FROM chats WHERE id=?", session.ChatID)
	if err != nil || chat.AgentID != agent.ID {
		return "", "", "", ""
	}
	if agent.Profile.EffectiveMemoryIsolateExternal() && a.isMemoryIsolatedContext(ctx, a.Store.ReadDB(), chat, session, false) {
		return "", "", "", ""
	}
	title := strings.TrimSpace(session.Title)
	if title == "" {
		title = strings.TrimSpace(chat.Title)
	}
	if runID != "" {
		var exists bool
		if err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM runs WHERE id=? AND session_id=?)", runID, session.ID).Scan(&exists); err != nil || !exists {
			runID = ""
		}
	}
	return chat.ID, session.ID, clipRunesEllipsis(title, 80), runID
}

func (a *App) proposeAgentMemorySuggestion(ctx context.Context, agentID string, input MemorySuggestInput) (MemorySuggestOutput, error) {
	agent, err := store.Get[model.Agent](ctx, a.Store.ReadDB(), "SELECT data FROM agents WHERE id=?", agentID)
	if err != nil {
		return MemorySuggestOutput{}, err
	}
	if agent.Archived {
		return MemorySuggestOutput{}, conflict("The Agent is archived")
	}
	if !agent.Profile.EffectiveMemoryEnabled() {
		return MemorySuggestOutput{}, conflict("Persistent memory is disabled for this Agent")
	}
	action := strings.ToLower(strings.TrimSpace(input.Action))
	if action == "" {
		action = "add"
	}
	if action != "add" && action != "replace" {
		return MemorySuggestOutput{}, invalid(`action must be "add" or "replace"`)
	}
	text, err := normalizeSingleSuggestionText(input.Text)
	if err != nil {
		return MemorySuggestOutput{}, err
	}
	oldText := strings.ReplaceAll(input.OldText, "\r\n", "\n")
	if err := validateMemoryText(oldText); err != nil {
		return MemorySuggestOutput{}, err
	}
	reason := strings.TrimSpace(strings.ReplaceAll(input.Reason, "\r\n", "\n"))
	if err := validateMemoryText(reason); err != nil {
		return MemorySuggestOutput{}, err
	}
	reason = clipRunesEllipsis(strings.Join(strings.Fields(reason), " "), maxMemoryReasonRunes)

	switch action {
	case "add":
		if text == "" {
			return MemorySuggestOutput{}, invalid("text is required when action is 'add'")
		}
		oldText = ""
	case "replace":
		if strings.TrimSpace(oldText) == "" {
			return MemorySuggestOutput{}, invalid("old_text is required when action is 'replace'")
		}
	}
	if text != "" && memoryContainsSecret(text) {
		return MemorySuggestOutput{
			Status:  "skipped",
			Message: "Skipped suggestion because it appears to contain a secret or credential.",
		}, nil
	}

	chatID, sessionID, sessionTitle, runID := a.lookupMemorySuggestionOrigin(ctx, agent, input.SessionID, input.RunID)

	path, err := a.agentMemoryPath(agentID)
	if err != nil {
		return MemorySuggestOutput{}, err
	}
	metaPath, err := a.agentMemoryMetaPath(agentID)
	if err != nil {
		return MemorySuggestOutput{}, err
	}

	mu := a.agentMemoryLock(agentID)
	mu.Lock()
	existing, _, err := readAgentMemoryFile(path)
	if err != nil {
		mu.Unlock()
		return MemorySuggestOutput{}, err
	}
	meta, _, err := readAgentMemoryMeta(metaPath)
	if err != nil {
		mu.Unlock()
		return MemorySuggestOutput{}, err
	}

	key := memoryLessonKey(text)
	if text != "" {
		if prev, matched := ignoredHasKey(meta.Ignored, key); matched {
			pendingLen := len(meta.Pending)
			mu.Unlock()
			return MemorySuggestOutput{
				Status:     "skipped",
				PendingLen: pendingLen,
				Message:    fmt.Sprintf("Skipped because it matches an ignored suggestion: %q", prev),
			}, nil
		}
	}
	if action == "add" {
		if key == "" {
			mu.Unlock()
			return MemorySuggestOutput{}, invalid("Suggestion must contain meaningful text")
		}
		if memoryContentHasKey(existing, key) {
			pendingLen := len(meta.Pending)
			mu.Unlock()
			return MemorySuggestOutput{
				Status:     "skipped",
				PendingLen: pendingLen,
				Message:    "Skipped because an equivalent entry already exists in MEMORY.md.",
			}, nil
		}
		for _, item := range meta.Pending {
			if item.Action == "add" && memoryLessonKey(item.Text) == key {
				pendingLen := len(meta.Pending)
				mu.Unlock()
				return MemorySuggestOutput{
					Status:     "skipped",
					ID:         item.ID,
					PendingLen: pendingLen,
					Message:    "Skipped because an equivalent suggestion is already pending review.",
				}, nil
			}
		}
	} else {
		count := strings.Count(existing, oldText)
		if count == 0 {
			mu.Unlock()
			return MemorySuggestOutput{}, conflict("old_text was not found in current MEMORY.md. Run `lever memory read` first.")
		}
		if count > 1 {
			mu.Unlock()
			return MemorySuggestOutput{}, conflict(fmt.Sprintf("old_text matched %d places in MEMORY.md. Include more context so it matches uniquely.", count))
		}
		for _, item := range meta.Pending {
			if item.Action == "replace" && item.OldText == oldText && memoryLessonKey(item.Text) == key {
				pendingLen := len(meta.Pending)
				mu.Unlock()
				return MemorySuggestOutput{
					Status:     "skipped",
					ID:         item.ID,
					PendingLen: pendingLen,
					Message:    "Skipped because an equivalent update suggestion is already pending review.",
				}, nil
			}
		}
	}

	sug := model.MemorySuggestion{
		ID:           "ms-" + ID(),
		Action:       action,
		Text:         text,
		OldText:      oldText,
		Reason:       reason,
		ChatID:       chatID,
		SessionID:    sessionID,
		SessionTitle: sessionTitle,
		RunID:        runID,
		CreatedAt:    now(),
	}
	meta.Pending = append([]model.MemorySuggestion{sug}, meta.Pending...)
	if len(meta.Pending) > model.MaxMemorySuggestions {
		meta.Pending = meta.Pending[:model.MaxMemorySuggestions]
	}
	if err := writeAgentMemoryMetaAtomic(metaPath, meta); err != nil {
		mu.Unlock()
		return MemorySuggestOutput{}, err
	}
	pendingLen := len(meta.Pending)
	mu.Unlock()
	if err := a.emitAgentMemoryEvent(ctx, agentID); err != nil {
		return MemorySuggestOutput{}, err
	}
	return MemorySuggestOutput{
		Status:     "queued",
		ID:         sug.ID,
		PendingLen: pendingLen,
		Message:    "Queued memory suggestion for user review.",
	}, nil
}

func (a *App) ResolveAgentMemorySuggestion(ctx context.Context, agentID, suggestionID string, input model.MemorySuggestionAction) (model.AgentMemory, error) {
	agent, err := store.Get[model.Agent](ctx, a.Store.ReadDB(), "SELECT data FROM agents WHERE id=?", agentID)
	if err != nil {
		return model.AgentMemory{}, err
	}
	if agent.Archived {
		return model.AgentMemory{}, conflict("The Agent is archived")
	}
	action := strings.ToLower(strings.TrimSpace(input.Action))
	if action != "accept" && action != "dismiss" {
		return model.AgentMemory{}, invalid(`action must be "accept" or "dismiss"`)
	}
	path, err := a.agentMemoryPath(agentID)
	if err != nil {
		return model.AgentMemory{}, err
	}
	metaPath, err := a.agentMemoryMetaPath(agentID)
	if err != nil {
		return model.AgentMemory{}, err
	}

	mu := a.agentMemoryLock(agentID)
	mu.Lock()
	existing, existed, err := readAgentMemoryFile(path)
	if err != nil {
		mu.Unlock()
		return model.AgentMemory{}, err
	}
	meta, _, err := readAgentMemoryMeta(metaPath)
	if err != nil {
		mu.Unlock()
		return model.AgentMemory{}, err
	}
	idx := slices.IndexFunc(meta.Pending, func(s model.MemorySuggestion) bool { return s.ID == suggestionID })
	if idx < 0 {
		mu.Unlock()
		return model.AgentMemory{}, &Error{Status: 404, Message: "Memory suggestion was not found"}
	}
	sug := meta.Pending[idx]
	nextContent := existing
	wroteMemory := false

	switch action {
	case "accept":
		if !agent.Profile.EffectiveMemoryEnabled() {
			mu.Unlock()
			return model.AgentMemory{}, conflict("Persistent memory is disabled for this Agent")
		}
		text := sug.Text
		if input.Text != nil {
			if err := validateMemoryText(*input.Text); err != nil {
				mu.Unlock()
				return model.AgentMemory{}, err
			}
			text = strings.TrimSpace(strings.ReplaceAll(*input.Text, "\r\n", "\n"))
		}
		if sug.Action == "replace" {
			count := strings.Count(existing, sug.OldText)
			if count == 0 {
				mu.Unlock()
				return model.AgentMemory{}, conflict("The target text is no longer in MEMORY.md. Dismiss this suggestion or edit MEMORY.md directly.")
			}
			if count > 1 {
				mu.Unlock()
				return model.AgentMemory{}, conflict("The target text now matches multiple places in MEMORY.md. Edit MEMORY.md directly.")
			}
			replacement := text
			if replacement != "" && strings.HasPrefix(strings.TrimSpace(sug.OldText), "- ") && !strings.HasPrefix(replacement, "- ") && !strings.ContainsRune(replacement, '\n') {
				replacement = "- " + replacement
			}
			if replacement == "" {
				if removed, ok := removeSingleMemoryLine(existing, sug.OldText); ok {
					nextContent = removed
				} else {
					nextContent = strings.Replace(existing, sug.OldText, "", 1)
				}
			} else {
				nextContent = strings.Replace(existing, sug.OldText, replacement, 1)
			}
			if strings.TrimSpace(nextContent) == "" {
				nextContent = ""
			}
		} else {
			if text == "" {
				mu.Unlock()
				return model.AgentMemory{}, invalid("Enter text to remember")
			}
			nextContent, err = formatMemoryAppend(existing, text, true)
			if err != nil {
				mu.Unlock()
				return model.AgentMemory{}, err
			}
		}
		if len(nextContent) > model.MaxAgentMemoryBytes {
			mu.Unlock()
			return model.AgentMemory{}, formatRememberLimitError(len(nextContent), len(existing))
		}
		if err := writeAgentMemoryAtomic(path, nextContent); err != nil {
			mu.Unlock()
			return model.AgentMemory{}, err
		}
		wroteMemory = true
		if text != "" {
			meta.Ignored, _ = removeIgnoredMatchingContent(meta.Ignored, text)
		}
	case "dismiss":
		if strings.TrimSpace(sug.Text) != "" {
			meta.Ignored = prependIgnoredEntry(meta.Ignored, sug.Text)
		}
	}

	meta.Pending = slices.Delete(meta.Pending, idx, idx+1)
	if err := writeAgentMemoryMetaAtomic(metaPath, meta); err != nil {
		if wroteMemory {
			_ = restoreAgentMemoryFile(path, existing, existed)
		}
		mu.Unlock()
		return model.AgentMemory{}, err
	}
	view := buildAgentMemoryView(path, nextContent, meta)
	mu.Unlock()
	if err := a.emitAgentMemoryEvent(ctx, agentID); err != nil {
		return model.AgentMemory{}, err
	}
	return view, nil
}

func (a *App) RemoveAgentMemoryIgnored(ctx context.Context, agentID, text string) (model.AgentMemory, error) {
	agent, err := store.Get[model.Agent](ctx, a.Store.ReadDB(), "SELECT data FROM agents WHERE id=?", agentID)
	if err != nil {
		return model.AgentMemory{}, err
	}
	if agent.Archived {
		return model.AgentMemory{}, conflict("The Agent is archived")
	}
	target := strings.TrimSpace(text)
	if target == "" {
		return model.AgentMemory{}, invalid("Specify the ignored entry to restore")
	}
	targetKey := memoryLessonKey(target)
	path, err := a.agentMemoryPath(agentID)
	if err != nil {
		return model.AgentMemory{}, err
	}
	metaPath, err := a.agentMemoryMetaPath(agentID)
	if err != nil {
		return model.AgentMemory{}, err
	}

	mu := a.agentMemoryLock(agentID)
	mu.Lock()
	existing, _, err := readAgentMemoryFile(path)
	if err != nil {
		mu.Unlock()
		return model.AgentMemory{}, err
	}
	meta, _, err := readAgentMemoryMeta(metaPath)
	if err != nil {
		mu.Unlock()
		return model.AgentMemory{}, err
	}
	filtered := make([]string, 0, len(meta.Ignored))
	changed := false
	for _, item := range meta.Ignored {
		if item == target || (targetKey != "" && memoryLessonKey(item) == targetKey) {
			changed = true
			continue
		}
		filtered = append(filtered, item)
	}
	if changed {
		meta.Ignored = filtered
		if err := writeAgentMemoryMetaAtomic(metaPath, meta); err != nil {
			mu.Unlock()
			return model.AgentMemory{}, err
		}
	}
	view := buildAgentMemoryView(path, existing, meta)
	mu.Unlock()
	if changed {
		if err := a.emitAgentMemoryEvent(ctx, agentID); err != nil {
			return model.AgentMemory{}, err
		}
	}
	return view, nil
}

func (a *App) ActOnAgentMemoryAutoUpdate(ctx context.Context, agentID string, input model.MemoryAutoUpdateAction) (model.AgentMemory, error) {
	agent, err := store.Get[model.Agent](ctx, a.Store.ReadDB(), "SELECT data FROM agents WHERE id=?", agentID)
	if err != nil {
		return model.AgentMemory{}, err
	}
	if agent.Archived {
		return model.AgentMemory{}, conflict("The Agent is archived")
	}
	action := strings.ToLower(strings.TrimSpace(input.Action))
	if action != "undo" && action != "dismiss" && action != "remove_line" {
		return model.AgentMemory{}, invalid(`action must be "undo", "dismiss", or "remove_line"`)
	}
	path, err := a.agentMemoryPath(agentID)
	if err != nil {
		return model.AgentMemory{}, err
	}
	metaPath, err := a.agentMemoryMetaPath(agentID)
	if err != nil {
		return model.AgentMemory{}, err
	}

	mu := a.agentMemoryLock(agentID)
	mu.Lock()
	existing, existed, err := readAgentMemoryFile(path)
	if err != nil {
		mu.Unlock()
		return model.AgentMemory{}, err
	}
	meta, _, err := readAgentMemoryMeta(metaPath)
	if err != nil {
		mu.Unlock()
		return model.AgentMemory{}, err
	}
	if meta.LastAutoUpdate == nil {
		view := buildAgentMemoryView(path, existing, meta)
		mu.Unlock()
		return view, nil
	}

	nextContent := existing
	wroteMemory := false
	switch action {
	case "undo":
		prev := strings.ReplaceAll(meta.LastAutoUpdate.PreviousContent, "\r\n", "\n")
		if strings.TrimSpace(prev) == "" {
			prev = ""
		}
		if err := writeAgentMemoryAtomic(path, prev); err != nil {
			mu.Unlock()
			return model.AgentMemory{}, err
		}
		nextContent = prev
		wroteMemory = true
		if input.Ignore {
			for _, line := range meta.LastAutoUpdate.AddedLines {
				meta.Ignored = prependIgnoredEntry(meta.Ignored, line)
			}
		}
		meta.LastAutoUpdate = nil
	case "dismiss":
		meta.LastAutoUpdate = nil
	case "remove_line":
		line := strings.TrimSpace(input.Line)
		if line == "" {
			mu.Unlock()
			return model.AgentMemory{}, invalid("Specify a line to remove")
		}
		if updated, ok := removeSingleMemoryLine(existing, line); ok {
			if err := writeAgentMemoryAtomic(path, updated); err != nil {
				mu.Unlock()
				return model.AgentMemory{}, err
			}
			nextContent = updated
			wroteMemory = true
		}
		if input.Ignore {
			meta.Ignored = prependIgnoredEntry(meta.Ignored, line)
		}
		targetKey := memoryLessonKey(line)
		var remaining []string
		for _, item := range meta.LastAutoUpdate.AddedLines {
			if item == line || (targetKey != "" && memoryLessonKey(item) == targetKey) {
				continue
			}
			remaining = append(remaining, item)
		}
		meta.LastAutoUpdate.AddedLines = remaining
		if len(meta.LastAutoUpdate.AddedLines) == 0 && len(meta.LastAutoUpdate.RemovedLines) == 0 {
			meta.LastAutoUpdate = nil
		}
	}

	if err := writeAgentMemoryMetaAtomic(metaPath, meta); err != nil {
		if wroteMemory {
			_ = restoreAgentMemoryFile(path, existing, existed)
		}
		mu.Unlock()
		return model.AgentMemory{}, err
	}
	view := buildAgentMemoryView(path, nextContent, meta)
	mu.Unlock()
	if err := a.emitAgentMemoryEvent(ctx, agentID); err != nil {
		return model.AgentMemory{}, err
	}
	return view, nil
}

type MemoryReviewUtterancesInput struct {
	CursorSeq int64 `json:"cursor_seq,omitempty" jsonschema:"Optional sequence cursor returned as nextCursorSeq to fetch the next page."`
	Limit     int   `json:"limit,omitempty" jsonschema:"Maximum number of user utterances to return in this page (default 80, max 200)."`
}

type memoryReviewUtterance struct {
	Seq   int64    `json:"seq"`
	RunID string   `json:"runId"`
	At    string   `json:"at"`
	Tags  []string `json:"tags,omitempty"`
	Text  string   `json:"text"`
}

type memoryReviewSessionDigest struct {
	ChatID    string                  `json:"chatId"`
	SessionID string                  `json:"sessionId"`
	Kind      string                  `json:"kind"`
	Title     string                  `json:"title,omitempty"`
	Messages  []memoryReviewUtterance `json:"messages"`
}

type MemoryReviewUtterancesOutput struct {
	SinceSeq      int64                       `json:"sinceSeq"`
	CeilingSeq    int64                       `json:"ceilingSeq"`
	NextCursorSeq int64                       `json:"nextCursorSeq,omitempty"`
	TotalReturned int                         `json:"totalReturned"`
	Sessions      []memoryReviewSessionDigest `json:"sessions"`
}

func (a *App) agentMemoryLastDreamedSeq(agentID string) (int64, error) {
	metaPath, err := a.agentMemoryMetaPath(agentID)
	if err != nil {
		return 0, err
	}
	mu := a.agentMemoryLock(agentID)
	mu.Lock()
	meta, _, err := readAgentMemoryMeta(metaPath)
	mu.Unlock()
	if err != nil {
		return 0, err
	}
	return meta.LastDreamedSeq, nil
}

func agentMemoryReviewCeiling(ctx context.Context, q store.Queryer, agentID string) (int64, error) {
	var minActive int64
	if err := q.QueryRowContext(ctx, `SELECT COALESCE(MIN(sequence), 0) FROM runs
WHERE agent_id=? AND status IN ('queued','starting','running','waiting_user','steering','cancelling')
  AND COALESCE(json_extract(data,'$.automationId'),'')=''`, agentID).Scan(&minActive); err != nil {
		return 0, err
	}
	if minActive > 0 {
		return minActive - 1, nil
	}
	var maxSeq int64
	if err := q.QueryRowContext(ctx, `SELECT COALESCE(MAX(sequence), 0) FROM runs WHERE agent_id=?`, agentID).Scan(&maxSeq); err != nil {
		return 0, err
	}
	return maxSeq, nil
}

func isQualifyingMemoryReviewChat(chat model.Chat) bool {
	switch chat.Source {
	case "automation", "triage", "delegation":
		return false
	}
	return true
}

func isQualifyingMemoryReviewSession(session model.Session) bool {
	switch session.Source {
	case "automation", "triage", "delegation":
		return false
	}
	return true
}

func (a *App) listAgentMemoryReviewUtterances(ctx context.Context, q store.Queryer, agentID, excludeRunID string, sinceSeq, ceilingSeq int64, limit int) (MemoryReviewUtterancesOutput, error) {
	out := MemoryReviewUtterancesOutput{
		SinceSeq:   sinceSeq,
		CeilingSeq: ceilingSeq,
		Sessions:   []memoryReviewSessionDigest{},
	}
	agent, err := store.Get[model.Agent](ctx, q, "SELECT data FROM agents WHERE id=?", agentID)
	if err != nil {
		return out, err
	}
	if !agent.Profile.EffectiveMemoryEnabled() {
		return out, nil
	}
	if limit <= 0 {
		limit = defaultMemoryUtteranceLimit
	}
	if limit > maxMemoryUtteranceLimit {
		limit = maxMemoryUtteranceLimit
	}
	if ceilingSeq > 0 && sinceSeq >= ceilingSeq {
		return out, nil
	}
	rows, err := q.QueryContext(ctx, `SELECT r.sequence, r.data, s.data, c.data,
EXISTS(SELECT 1 FROM requests req WHERE req.run_id=r.id AND req.status='answered'
  AND COALESCE(json_extract(req.data,'$.kind'),'')<>'question'
  AND COALESCE(json_extract(req.data,'$.answer.allow'),0)=0) AS denied_approval
FROM runs r
JOIN sessions s ON s.id=r.session_id
JOIN chats c ON c.id=r.chat_id
WHERE r.agent_id=? AND r.sequence>? AND (?=0 OR r.sequence<=?) AND r.id<>?
  AND COALESCE(json_extract(r.data,'$.automationId'),'')=''
  AND COALESCE(json_extract(r.data,'$.comparisonId'),'')=''
  AND COALESCE(json_extract(r.data,'$.localDelegation'),0)=0
  AND COALESCE(json_extract(s.data,'$.parentRunId'),'')=''
  AND json_extract(s.data,'$.comparison') IS NULL
  AND COALESCE(json_extract(s.data,'$.source'),'') NOT IN ('automation','triage','delegation')
  AND COALESCE(json_extract(c.data,'$.source'),'') NOT IN ('automation','triage','delegation')
ORDER BY r.sequence ASC`, agentID, sinceSeq, ceilingSeq, ceilingSeq, excludeRunID)
	if err != nil {
		return out, err
	}
	defer rows.Close()

	isolate := agent.Profile.EffectiveMemoryIsolateExternal()
	isolatedCache := map[string]bool{}
	sessionIdx := map[string]int{}
	approxBytes := 128

	for rows.Next() {
		var seq int64
		var runRaw, sessionRaw, chatRaw string
		var deniedApproval bool
		if err := rows.Scan(&seq, &runRaw, &sessionRaw, &chatRaw, &deniedApproval); err != nil {
			return out, err
		}
		var run model.Run
		var session model.Session
		var chat model.Chat
		if json.Unmarshal([]byte(runRaw), &run) != nil || json.Unmarshal([]byte(sessionRaw), &session) != nil || json.Unmarshal([]byte(chatRaw), &chat) != nil {
			continue
		}
		if !isQualifyingMemoryReviewChat(chat) || !isQualifyingMemoryReviewSession(session) {
			continue
		}
		if isolate {
			iso, seen := isolatedCache[session.ID]
			if !seen {
				iso = a.isMemoryIsolatedContext(ctx, q, chat, session, false)
				isolatedCache[session.ID] = iso
			}
			if iso {
				continue
			}
		}
		inputText := strings.TrimSpace(run.Input)
		if inputText == "" {
			continue
		}
		if cmdName, _ := provider.Command(inputText, len(run.Attachments) != 0, len(run.References) != 0); cmdName != "" {
			continue
		}
		if out.TotalReturned >= limit || (out.TotalReturned > 0 && approxBytes >= maxMemoryUtterancePayloadLen) {
			out.NextCursorSeq = lastReturnedSeq(out.Sessions)
			break
		}
		var tags []string
		if run.Status == "steered" || run.Delivery == "steer" {
			tags = append(tags, "steered")
		}
		if (run.Status == "interrupted" || run.Status == "cancelled") && !run.ResumeAfterShutdown {
			tags = append(tags, "interrupted")
		}
		if run.Superseded && run.AutoRetryReason == "" {
			tags = append(tags, "edited")
		}
		if run.Status == "failed" && run.AutoRetryReason == "" {
			tags = append(tags, "failed")
		}
		if deniedApproval {
			tags = append(tags, "denied_approval")
		}
		msg := memoryReviewUtterance{
			Seq:   seq,
			RunID: run.ID,
			At:    run.CreatedAt,
			Tags:  tags,
			Text:  clipRunesEllipsis(inputText, maxMemoryUtteranceRunes),
		}
		idx, ok := sessionIdx[session.ID]
		if !ok {
			title := strings.TrimSpace(session.Title)
			if title == "" {
				title = strings.TrimSpace(chat.Title)
			}
			idx = len(out.Sessions)
			sessionIdx[session.ID] = idx
			out.Sessions = append(out.Sessions, memoryReviewSessionDigest{
				ChatID:    chat.ID,
				SessionID: session.ID,
				Kind:      session.Kind,
				Title:     clipRunesEllipsis(title, 80),
			})
			approxBytes += 96 + len(title)
		}
		out.Sessions[idx].Messages = append(out.Sessions[idx].Messages, msg)
		out.TotalReturned++
		approxBytes += 80 + len(msg.Text)
	}
	return out, rows.Err()
}

func lastReturnedSeq(sessions []memoryReviewSessionDigest) int64 {
	var maxSeq int64
	for _, s := range sessions {
		for _, m := range s.Messages {
			if m.Seq > maxSeq {
				maxSeq = m.Seq
			}
		}
	}
	return maxSeq
}

func (a *App) agentHasNewMemoryReviewUtterances(ctx context.Context, agentID string) (bool, error) {
	if agentID == "" {
		return false, nil
	}
	sinceSeq, err := a.agentMemoryLastDreamedSeq(agentID)
	if err != nil {
		return false, err
	}
	ceilingSeq, err := agentMemoryReviewCeiling(ctx, a.Store.ReadDB(), agentID)
	if err != nil {
		return false, err
	}
	out, err := a.listAgentMemoryReviewUtterances(ctx, a.Store.ReadDB(), agentID, "", sinceSeq, ceilingSeq, 1)
	if err != nil {
		return false, err
	}
	return out.TotalReturned > 0, nil
}

func (a *App) completeMemoryReviewRun(ctx context.Context, run model.Run) error {
	if run.MemoryReview == "" || run.Status != "completed" {
		return nil
	}
	metaPath, err := a.agentMemoryMetaPath(run.AgentID)
	if err != nil {
		return err
	}
	mu := a.agentMemoryLock(run.AgentID)
	mu.Lock()
	meta, _, err := readAgentMemoryMeta(metaPath)
	if err != nil {
		mu.Unlock()
		return err
	}
	if run.MemoryReviewCeiling > meta.LastDreamedSeq {
		meta.LastDreamedSeq = run.MemoryReviewCeiling
	}
	meta.LastReviewedAt = now()
	if err := writeAgentMemoryMetaAtomic(metaPath, meta); err != nil {
		mu.Unlock()
		return err
	}
	mu.Unlock()
	return a.emitAgentMemoryEvent(ctx, run.AgentID)
}

func (a *App) MemoryReviewUtterancesCLI(ctx context.Context, authHeader string, input MemoryReviewUtterancesInput) (MemoryReviewUtterancesOutput, error) {
	owner := a.activeExecutionByToken(authHeader)
	if owner == nil {
		return MemoryReviewUtterancesOutput{}, &Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"}
	}
	agentID, err := a.checkExecutionMemoryAccess(ctx, owner, false)
	if err != nil {
		return MemoryReviewUtterancesOutput{}, err
	}
	owner.mu.Lock()
	run := owner.run
	owner.mu.Unlock()
	if run.MemoryReview == "" {
		return MemoryReviewUtterancesOutput{}, invalid("Memory review utterances are only available during a memory review run")
	}
	sinceSeq, err := a.agentMemoryLastDreamedSeq(agentID)
	if err != nil {
		return MemoryReviewUtterancesOutput{}, err
	}
	if input.CursorSeq > sinceSeq {
		sinceSeq = input.CursorSeq
	}
	return a.listAgentMemoryReviewUtterances(ctx, a.Store.ReadDB(), agentID, run.ID, sinceSeq, run.MemoryReviewCeiling, input.Limit)
}

func (a *App) MemorySuggestCLI(ctx context.Context, authHeader string, input MemorySuggestInput) (MemorySuggestOutput, error) {
	owner := a.activeExecutionByToken(authHeader)
	if owner == nil {
		return MemorySuggestOutput{}, &Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"}
	}
	agentID, err := a.checkExecutionMemoryReviewWriteAccess(ctx, owner, "review")
	if err != nil {
		return MemorySuggestOutput{}, err
	}
	out, err := a.proposeAgentMemorySuggestion(ctx, agentID, input)
	if err == nil {
		owner.mu.Lock()
		a.promoteActionableRunLocked(ctx, owner)
		owner.mu.Unlock()
	}
	return out, err
}

func (a *App) checkExecutionMemoryReviewWriteAccess(ctx context.Context, owner *execution, requiredMode string) (string, error) {
	owner.mu.Lock()
	if err := owner.ctx.Err(); err != nil {
		owner.mu.Unlock()
		return "", err
	}
	if owner.permissionChange != nil {
		owner.mu.Unlock()
		return "", conflict("Wait for the permission change to finish")
	}
	if owner.run.MemoryReview != requiredMode {
		owner.mu.Unlock()
		return "", invalid("Memory review write capability is not enabled for this run")
	}
	run, session, inherited := owner.run, owner.session, owner.inheritedIsolated
	owner.mu.Unlock()

	agent, err := store.Get[model.Agent](ctx, a.Store.ReadDB(), "SELECT data FROM agents WHERE id=?", session.AgentID)
	if err != nil {
		return "", err
	}
	if agent.Archived {
		return "", conflict("The Agent is archived")
	}
	if !agent.Profile.EffectiveMemoryEnabled() {
		return "", conflict("Persistent memory is disabled for this Agent")
	}
	if a.isExecutionMemoryIsolated(ctx, agent.Profile, run, session, inherited) {
		return "", invalid(persistentMemoryIsolatedMessage)
	}
	return session.AgentID, nil
}
