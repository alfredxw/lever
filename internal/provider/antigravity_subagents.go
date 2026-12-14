package provider

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	maxAntigravityChildren         = 64
	maxAntigravityMessages         = 256
	maxAntigravityRecordBytes      = 1 << 20
	maxAntigravityChildDepth       = 4
	antigravityHighPriorityMessage = "MESSAGE_PRIORITY_HIGH"
)

// AGY 1.5 acknowledges invoke_subagent as soon as it creates the child. The
// child's inbox records the launching tool call ID (and any later send_message
// handoff), while the parent's inbox records the child's report.
type antigravityChildRecord struct {
	ConversationID string `json:"conversationId"`
	State          string `json:"state"`
}

type antigravityInboxMessage struct {
	ID             string `json:"id"`
	Sender         string `json:"sender"`
	Recipient      string `json:"recipient"`
	Priority       string `json:"priority"`
	Timestamp      string `json:"timestamp"`
	Content        string `json:"content"`
	SourceMetadata *struct {
		ConversationID string `json:"conversationId"`
		Tool           *struct {
			ConversationID string `json:"conversationId"`
			ToolCall       *struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"toolCall"`
		} `json:"tool"`
	} `json:"sourceMetadata"`
}

type antigravityMessageRecord struct {
	antigravityInboxMessage
	parsedTime time.Time
	hasTime    bool
	modTime    time.Time
	name       string
}

type antigravityChildOutcome struct {
	status     string
	report     string
	reportedAt time.Time
	partial    bool
}

type antigravityChildProbe func(context.Context, map[string]int) (map[string]antigravityChildOutcome, error)

func (s *antigravitySessionDB) ownsChildSession(parent, child string) bool {
	if s == nil || !antigravitySessionID.MatchString(parent) || !antigravitySessionID.MatchString(child) {
		return false
	}
	root, err := os.OpenRoot(s.dataDir)
	if err != nil {
		return false
	}
	defer root.Close()
	dir, err := openManagedSubdir(root, "brain", parent, ".system_generated", "subagents")
	if err != nil {
		return false
	}
	defer dir.Close()
	return readAntigravityChild(dir, child) != nil
}

func (s *antigravitySessionDB) watchSubagents(parent string) antigravityChildProbe {
	before := s.regular()
	dbAllowed := before != nil
	startStep := -1
	if before != nil {
		if idx, ok := s.latestStepIndex(); ok {
			startStep = idx
		}
	} else if s != nil {
		if _, err := os.Lstat(s.path); errors.Is(err, os.ErrNotExist) {
			dbAllowed = true
		}
	}
	return func(ctx context.Context, calls map[string]int) (map[string]antigravityChildOutcome, error) {
		if s == nil || !antigravitySessionID.MatchString(parent) {
			return nil, nil
		}
		if dbAllowed {
			if err := s.providerFailureAfter(ctx, before, startStep); err != nil {
				return nil, err
			}
		}
		return s.subagentOutcomes(ctx, parent, calls), nil
	}
}

func (s *antigravitySessionDB) latestStepIndex() (int, bool) {
	db, err := s.open()
	if err != nil {
		return -1, false
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), antigravitySettleTimeout)
	defer cancel()
	var idx int
	if err := db.QueryRowContext(ctx, "SELECT COALESCE(MAX(idx), -1) FROM steps").Scan(&idx); err != nil {
		return -1, false
	}
	return idx, true
}

func (s *antigravitySessionDB) providerFailureAfter(ctx context.Context, before os.FileInfo, startStep int) error {
	after := s.regular()
	if after == nil || (before != nil && !os.SameFile(before, after)) {
		return nil
	}
	db, err := s.open()
	if err != nil {
		return nil
	}
	defer db.Close()
	readCtx, cancel := context.WithTimeout(ctx, antigravitySettleTimeout)
	defer cancel()
	const latest = " FROM steps WHERE idx > ? ORDER BY idx DESC LIMIT 1"
	var stepType int
	var payload []byte
	err = db.QueryRowContext(readCtx, "SELECT step_type, CASE WHEN step_type = 17 THEN "+antigravityErrorPayload+" END"+latest, startStep).Scan(&stepType, &payload)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		err = db.QueryRowContext(readCtx, "SELECT step_type"+latest, startStep).Scan(&stepType)
	}
	if err == nil && stepType == 17 {
		return antigravityStepError(payload, errAntigravityProvider)
	}
	return nil
}

type antigravitySenderSummary struct {
	count        int
	direct, idle antigravityMessageRecord
}

func antigravityInboxReports(owner string, messages []antigravityMessageRecord) map[string]antigravitySenderSummary {
	reports := map[string]antigravitySenderSummary{}
	for _, msg := range messages {
		if msg.Sender == "" || (msg.Recipient != "" && msg.Recipient != owner) || strings.TrimSpace(msg.Content) == "" {
			continue
		}
		sender := msg.Sender
		if sender == "system" {
			if msg.SourceMetadata == nil || msg.SourceMetadata.ConversationID == "" || !strings.Contains(msg.Content, "has gone idle") {
				continue
			}
			sender = msg.SourceMetadata.ConversationID
		}
		summary := reports[sender]
		latest := &summary.direct
		if msg.Sender == "system" {
			latest = &summary.idle
		}
		if latest.Content == "" || antigravityMessageAfter(msg, *latest) {
			*latest = msg
		}
		summary.count++
		reports[sender] = summary
	}
	return reports
}

// Prefer the child's own words. An idle notice can answer a later handoff
// when the only direct report belongs to an earlier round.
func (r antigravitySenderSummary) report(h antigravityChildHandoff) (antigravityMessageRecord, bool) {
	pending := func(msg antigravityMessageRecord) bool {
		return h.hasFollowup && antigravityFollowupPending(h.latestFollowup, msg, h.sentCount, r.count)
	}
	if r.direct.Content == "" || (pending(r.direct) && r.idle.Content != "" && !pending(r.idle)) {
		return r.idle, pending(r.idle)
	}
	return r.direct, pending(r.direct)
}

type antigravityChildHandoff struct {
	launchCallID   string
	launched       bool
	sentCount      int
	latestFollowup antigravityMessageRecord
	hasFollowup    bool
}

func listAntigravityChildren(root *os.Root, owner string) (*os.Root, []string, bool) {
	subagentsDir, err := openManagedSubdir(root, "brain", owner, ".system_generated", "subagents")
	if err != nil {
		return nil, nil, false
	}
	entries, err := fs.ReadDir(subagentsDir.FS(), ".")
	if err != nil {
		_ = subagentsDir.Close()
		return nil, nil, false
	}
	var childIDs []string
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".json")
		if !ok || !antigravitySessionID.MatchString(id) || !entry.Type().IsRegular() {
			continue
		}
		childIDs = append(childIDs, id)
		if len(childIDs) > maxAntigravityChildren {
			_ = subagentsDir.Close()
			return nil, nil, false
		}
	}
	if len(childIDs) == 0 {
		_ = subagentsDir.Close()
		return nil, nil, false
	}
	return subagentsDir, childIDs, true
}

func parseAntigravityChildHandoff(owner string, calls map[string]int, messages []antigravityMessageRecord) antigravityChildHandoff {
	var h antigravityChildHandoff
	for _, msg := range messages {
		if msg.Sender != owner || msg.SourceMetadata == nil || msg.SourceMetadata.Tool == nil || msg.SourceMetadata.Tool.ToolCall == nil {
			continue
		}
		tool := msg.SourceMetadata.Tool
		if tool.ConversationID != "" && tool.ConversationID != owner {
			continue
		}
		switch tool.ToolCall.Name {
		case "invoke_subagent":
			h.sentCount++
			h.launched = true
			if calls[tool.ToolCall.ID] > 0 {
				h.launchCallID = tool.ToolCall.ID
			}
		case "send_message":
			h.sentCount++
			if !h.hasFollowup || antigravityMessageAfter(msg, h.latestFollowup) {
				h.latestFollowup = msg
				h.hasFollowup = true
			}
		}
	}
	return h
}

// Returns outcomes only for calls with proven native child records under this
// parent's managed directory. Missing or unreadable records fail open (omitted)
// so a healthy turn is never locked behind manual confirmation.
func (s *antigravitySessionDB) subagentOutcomes(ctx context.Context, parent string, calls map[string]int) map[string]antigravityChildOutcome {
	if len(calls) == 0 {
		return nil
	}
	root, err := os.OpenRoot(s.dataDir)
	if err != nil {
		return nil
	}
	defer root.Close()
	subagentsDir, childIDs, ok := listAntigravityChildren(root, parent)
	if !ok {
		return nil
	}
	defer subagentsDir.Close()
	parentMessages, ok := readAntigravityInbox(root, parent)
	if !ok {
		return nil
	}
	parentReports := antigravityInboxReports(parent, parentMessages)

	type groupedState struct {
		status     string
		reportedAt time.Time
		count      int
		reports    []string
	}
	grouped := map[string]*groupedState{}
	for _, childID := range childIDs {
		if ctx.Err() != nil {
			return nil
		}
		child := readAntigravityChild(subagentsDir, childID)
		if child == nil {
			continue
		}
		childMessages, ok := readAntigravityInbox(root, childID)
		if !ok {
			continue
		}
		handoff := parseAntigravityChildHandoff(parent, calls, childMessages)
		if handoff.launchCallID == "" {
			continue
		}
		group := grouped[handoff.launchCallID]
		if group == nil {
			group = &groupedState{status: "reported"}
			grouped[handoff.launchCallID] = group
		}
		group.count++
		report, pending := parentReports[childID].report(handoff)
		text := strings.TrimSpace(report.Content)
		switch child.State {
		case "SUBAGENT_STATE_KILLED":
			// Cleanup after a report does not invalidate it.
			if (text == "" || pending) && group.status != "running" {
				group.status = "interrupted"
			}
		case "", "SUBAGENT_STATE_ALIVE":
			if text == "" || pending || s.childActive(ctx, root, childID, map[string]bool{parent: true}) {
				group.status = "running"
				since := report.parsedTime
				if pending {
					text = ""
					since = handoff.latestFollowup.parsedTime
				}
				if progress := antigravityChildProgress(ctx, root, childID, since); progress != "" {
					text = progress
				}
			}
		}
		if text != "" {
			group.reports = append(group.reports, text)
		}
		if report.parsedTime.After(group.reportedAt) {
			group.reportedAt = report.parsedTime
		}
	}

	outcomes := make(map[string]antigravityChildOutcome, len(grouped))
	for call, group := range grouped {
		outcomes[call] = antigravityChildOutcome{
			status:     group.status,
			report:     strings.Join(group.reports, "\n\n"),
			reportedAt: group.reportedAt,
			partial:    group.count < calls[call],
		}
	}
	return outcomes
}

// Only project public planner output. Raw arguments, tool results, thinking
// and system messages can contain sensitive or very large payloads.
func antigravityChildProgress(ctx context.Context, root *os.Root, childID string, since time.Time) string {
	dir, err := openManagedSubdir(root, "brain", childID, ".system_generated", "logs")
	if err != nil {
		return ""
	}
	defer dir.Close()
	const name = "transcript.jsonl"
	info, err := dir.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	f, err := dir.Open(name)
	if err != nil {
		return ""
	}
	defer f.Close()
	var progress string
	_ = readSharedFileBackwards(ctx, f, info.Size(), max(0, info.Size()-(128<<10)), func(line []byte) bool {
		var step struct {
			Source, Type, Content string
			CreatedAt             time.Time `json:"created_at"`
			Tools                 []struct {
				Name string
				Args struct {
					Summary string `json:"toolSummary"`
				}
			} `json:"tool_calls"`
		}
		if json.Unmarshal(line, &step) != nil || step.Source != "MODEL" || step.Type != "PLANNER_RESPONSE" {
			return false
		}
		if !since.IsZero() && !step.CreatedAt.After(since) {
			return true
		}
		progress = sharedSnippet(step.Content)
		if progress == "" && len(step.Tools) > 0 {
			tool := step.Tools[len(step.Tools)-1]
			summary := tool.Args.Summary
			if decoded, err := strconv.Unquote(summary); err == nil {
				summary = decoded
			}
			progress = sharedSnippet(summary)
			if progress == "" {
				progress = sharedSnippet(tool.Name)
			}
		}
		return progress != ""
	})
	return progress
}

// childActive checks whether a live detached subagent still has in-flight work
// (unread waking inbox messages, active/pending steps, non-daemon background
// commands or schedules, or active nested grandchildren). This keeps Lever from
// tearing down the agy process after a subagent sends an interim progress update.
func (s *antigravitySessionDB) childActive(ctx context.Context, root *os.Root, conversationID string, visited map[string]bool) bool {
	if len(visited) >= maxAntigravityChildDepth || visited[conversationID] || !antigravitySessionID.MatchString(conversationID) {
		return false
	}
	visited[conversationID] = true
	if hasUnreadAntigravityWake(root, conversationID) {
		return true
	}
	if childDB := s.forConversation(conversationID); childDB != nil && childDB.regular() != nil {
		if childDB.probeSteps(ctx, true) != antigravityProbeIdle {
			return true
		}
	}
	return s.hasActiveSubagents(ctx, root, conversationID, visited)
}

func (s *antigravitySessionDB) hasActiveSubagents(ctx context.Context, root *os.Root, owner string, visited map[string]bool) bool {
	subagentsDir, childIDs, ok := listAntigravityChildren(root, owner)
	if !ok {
		return false
	}
	defer subagentsDir.Close()
	ownerMessages, ok := readAntigravityInbox(root, owner)
	if !ok {
		return false
	}
	ownerReports := antigravityInboxReports(owner, ownerMessages)
	for _, childID := range childIDs {
		child := readAntigravityChild(subagentsDir, childID)
		if child == nil || (child.State != "" && child.State != "SUBAGENT_STATE_ALIVE") {
			continue
		}
		childMessages, ok := readAntigravityInbox(root, childID)
		if !ok {
			continue
		}
		handoff := parseAntigravityChildHandoff(owner, nil, childMessages)
		if !handoff.launched {
			continue
		}
		report, followupPending := ownerReports[childID].report(handoff)
		if report.Content == "" || followupPending || s.childActive(ctx, root, childID, visited) {
			return true
		}
	}
	return false
}

// hasUnreadAntigravityWake reports whether conversationID has a high-priority
// message in its inbox that has not yet been recorded in read.json.
func hasUnreadAntigravityWake(root *os.Root, conversationID string) bool {
	if !antigravitySessionID.MatchString(conversationID) {
		return false
	}
	dir, err := openManagedSubdir(root, "brain", conversationID, ".system_generated", "messages")
	if err != nil {
		return false
	}
	defer dir.Close()
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return false
	}
	var messageNames []string
	hasReadFile := false
	for _, entry := range entries {
		name := entry.Name()
		if name == "read.json" {
			hasReadFile = true
			continue
		}
		if !strings.HasSuffix(name, ".json") || !entry.Type().IsRegular() {
			continue
		}
		messageNames = append(messageNames, name)
		if len(messageNames) > maxAntigravityMessages {
			return false
		}
	}
	if len(messageNames) == 0 {
		return false
	}
	readReceipts := map[string]bool{}
	if hasReadFile {
		info, err := dir.Lstat("read.json")
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxAntigravityRecordBytes {
			return false
		}
		f, err := dir.Open("read.json")
		if err != nil {
			return false
		}
		decodeErr := json.NewDecoder(io.LimitReader(f, maxAntigravityRecordBytes)).Decode(&readReceipts)
		_ = f.Close()
		if decodeErr != nil {
			return false
		}
	}
	for _, name := range messageNames {
		fileID := strings.TrimSuffix(name, ".json")
		if readReceipts[fileID] {
			continue
		}
		info, err := dir.Lstat(name)
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxAntigravityRecordBytes {
			continue
		}
		f, err := dir.Open(name)
		if err != nil {
			continue
		}
		var msg struct {
			ID       string `json:"id"`
			Priority string `json:"priority"`
		}
		decodeErr := json.NewDecoder(io.LimitReader(f, maxAntigravityRecordBytes)).Decode(&msg)
		_ = f.Close()
		if decodeErr != nil {
			continue
		}
		if msg.ID != "" && readReceipts[msg.ID] {
			continue
		}
		if msg.Priority == antigravityHighPriorityMessage {
			return true
		}
	}
	return false
}

func openManagedSubdir(root *os.Root, parts ...string) (*os.Root, error) {
	var directory string
	for _, part := range parts {
		directory = filepath.Join(directory, part)
		info, err := root.Lstat(directory)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, os.ErrInvalid
		}
	}
	return root.OpenRoot(directory)
}

func readAntigravityChild(dir *os.Root, id string) *antigravityChildRecord {
	name := id + ".json"
	info, err := dir.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxAntigravityRecordBytes {
		return nil
	}
	f, err := dir.Open(name)
	if err != nil {
		return nil
	}
	defer f.Close()
	var child antigravityChildRecord
	if json.NewDecoder(io.LimitReader(f, maxAntigravityRecordBytes)).Decode(&child) != nil {
		return nil
	}
	if child.ConversationID != "" && child.ConversationID != id {
		return nil
	}
	child.ConversationID = id
	return &child
}

func readAntigravityInbox(root *os.Root, conversationID string) ([]antigravityMessageRecord, bool) {
	if !antigravitySessionID.MatchString(conversationID) {
		return nil, false
	}
	dir, err := openManagedSubdir(root, "brain", conversationID, ".system_generated", "messages")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, true
		}
		return nil, false
	}
	defer dir.Close()
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return nil, false
	}
	var messages []antigravityMessageRecord
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".json") || name == "read.json" || !entry.Type().IsRegular() {
			continue
		}
		if len(messages) >= maxAntigravityMessages {
			return nil, false
		}
		info, err := dir.Lstat(name)
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxAntigravityRecordBytes {
			return nil, false
		}
		f, err := dir.Open(name)
		if err != nil {
			return nil, false
		}
		var msg antigravityInboxMessage
		decodeErr := json.NewDecoder(io.LimitReader(f, maxAntigravityRecordBytes)).Decode(&msg)
		_ = f.Close()
		if decodeErr != nil {
			return nil, false
		}
		rec := antigravityMessageRecord{
			antigravityInboxMessage: msg,
			modTime:                 info.ModTime(),
			name:                    name,
		}
		if ts, err := time.Parse(time.RFC3339Nano, msg.Timestamp); err == nil {
			rec.parsedTime = ts
			rec.hasTime = true
		}
		messages = append(messages, rec)
	}
	return messages, true
}

func antigravityMessageAfter(a, b antigravityMessageRecord) bool {
	if a.hasTime && b.hasTime && !a.parsedTime.Equal(b.parsedTime) {
		return a.parsedTime.After(b.parsedTime)
	}
	if !a.modTime.Equal(b.modTime) {
		return a.modTime.After(b.modTime)
	}
	return a.name > b.name
}

func antigravityFollowupPending(followup, report antigravityMessageRecord, sentCount, reportCount int) bool {
	if followup.hasTime && report.hasTime {
		return followup.parsedTime.After(report.parsedTime)
	}
	if !followup.modTime.Equal(report.modTime) {
		return followup.modTime.After(report.modTime)
	}
	return sentCount > reportCount
}
