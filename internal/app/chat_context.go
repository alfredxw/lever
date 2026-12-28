package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"lever/internal/model"
	p "lever/internal/remoteproto"
	"lever/internal/store"
)

const (
	contextPageBytes   = 8 << 10
	contextRunBytes    = 32 << 10
	contextTextBytes   = 1 << 10
	contextPageRecords = 10
	contextRunFilter   = "r.position IS NOT NULL AND r.status NOT IN ('queued','steering','steered','cancelled')"
)

type ContextAnchor struct {
	RunID  string `json:"runId"`
	ItemID string `json:"itemId,omitempty"`
	Offset int    `json:"offset,omitempty" jsonschema:"UTF-8 byte offset into the message"`
}

type ContextCursor struct {
	Position  ContextAnchor `json:"position"`
	Direction string        `json:"direction"`
}

type ContextMessage struct {
	SessionID string        `json:"sessionId"`
	Kind      string        `json:"kind"`
	Anchor    ContextAnchor `json:"anchor"`
	Role      string        `json:"role"`
	Status    string        `json:"status"`
	CreatedAt string        `json:"createdAt"`
	Text      string        `json:"text"`
}

type findContextInput struct {
	Query string `json:"query,omitempty" jsonschema:"A literal keyword or phrase, or omit it to list recent Topics"`
}

type FindContextResult struct {
	Topics  []model.TopicSummary `json:"topics,omitempty"`
	Matches []ContextMessage     `json:"matches,omitempty"`
}

type readContextInput struct {
	Target    string         `json:"target" jsonschema:"main, a sessionId from this Chat, an owned delegated collaborator sessionId (or delegationId), a conversation ID explicitly referenced in the current message, or a sessionId linked inside a note explicitly referenced in the current message"`
	Anchor    *ContextAnchor `json:"anchor,omitempty" jsonschema:"Start at this message, including it in the result"`
	Direction string         `json:"direction,omitempty" jsonschema:"older (default) or newer; newer starts at the anchor"`
	Cursor    *ContextCursor `json:"cursor,omitempty" jsonschema:"Pass nextCursor as returned, without anchor or direction"`
}

type ReadContextResult struct {
	Messages   []ContextMessage `json:"messages"`
	NextCursor *ContextCursor   `json:"nextCursor,omitempty"`
}

type FindContextCLIInput struct {
	ChatID string `json:"chatId,omitempty"`
	Query  string `json:"query,omitempty"`
}

type ReadContextCLIInput struct {
	ChatID    string         `json:"chatId,omitempty"`
	Target    string         `json:"target"`
	Anchor    *ContextAnchor `json:"anchor,omitempty"`
	Direction string         `json:"direction,omitempty"`
	Cursor    *ContextCursor `json:"cursor,omitempty"`
}

func (a *App) ReadReferenceCLI(ctx context.Context, authHeader string, in ReadReferenceInput) (ReferencePage, error) {
	owner := a.activeExecutionByToken(authHeader)
	if owner == nil {
		return ReferencePage{}, &Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"}
	}
	owner.mu.Lock()
	refs := slices.Clone(owner.run.References)
	owner.mu.Unlock()
	in.Kind = strings.TrimSpace(in.Kind)
	in.ID = strings.TrimSpace(in.ID)
	out, _, err := runExecutionContext(ctx, owner, func(ctx context.Context) (ReferencePage, error) {
		return a.readReference(ctx, refs, in)
	})
	return out, err
}

func runExecutionContext[Out any](ctx context.Context, owner *execution, lookup func(context.Context) (Out, error)) (Out, string, error) {
	var zero Out
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	stop := context.AfterFunc(owner.ctx, cancel)
	defer stop()
	out, err := lookup(ctx)
	if err != nil {
		return zero, "", err
	}
	body := store.JSON(out)
	owner.mu.Lock()
	runBudget := contextRunBytes
	if owner.run.MemoryReview != "" {
		runBudget = memoryReviewContextRunBytes
	}
	owner.mu.Unlock()
	owner.historyMu.Lock()
	defer owner.historyMu.Unlock()
	if err := owner.ctx.Err(); err != nil {
		return zero, "", err
	}
	if len(body) > contextPageBytes || owner.historyBytes+len(body) > runBudget {
		return zero, "", invalid("Chat context byte limit reached for this execution")
	}
	owner.historyBytes += len(body)
	return out, body, nil
}

func (a *App) checkChatExists(ctx context.Context, chatID string) error {
	var exists int
	err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT 1 FROM chats WHERE id=?", chatID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return &Error{Status: http.StatusNotFound, Message: "Chat is unavailable"}
	}
	return err
}

func (a *App) FindChatContextCLI(ctx context.Context, authHeader string, in FindContextCLIInput) (FindContextResult, error) {
	if authHeader != "" {
		owner := a.activeExecutionByToken(authHeader)
		if owner == nil {
			return FindContextResult{}, &Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"}
		}
		if explicitChat := strings.TrimSpace(in.ChatID); explicitChat != "" {
			if !a.hasOperatorCLICrossTargetAccess(ctx, owner) {
				return FindContextResult{}, invalid("Cannot combine chatId with an execution capability")
			}
			ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			if err := a.checkChatExists(ctx, explicitChat); err != nil {
				return FindContextResult{}, err
			}
			return a.findChatContext(ctx, explicitChat, "", "", findContextInput{Query: in.Query})
		}
		isolated := a.isOperatorIsolatedExecution(ctx, owner)
		owner.mu.Lock()
		run := owner.run
		isolatedSessionID := ""
		if isolated || owner.isExternalIsolatedLocked() {
			isolatedSessionID = owner.session.ID
		}
		owner.mu.Unlock()
		out, _, err := runExecutionContext(ctx, owner, func(ctx context.Context) (FindContextResult, error) {
			return a.findChatContext(ctx, run.ChatID, run.ID, isolatedSessionID, findContextInput{Query: in.Query})
		})
		return out, err
	}
	chatID := strings.TrimSpace(in.ChatID)
	if chatID == "" {
		return FindContextResult{}, invalid("A Chat ID is required")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := a.checkChatExists(ctx, chatID); err != nil {
		return FindContextResult{}, err
	}
	return a.findChatContext(ctx, chatID, "", "", findContextInput{Query: in.Query})
}

func (a *App) ReadChatContextCLI(ctx context.Context, authHeader string, in ReadContextCLIInput) (ReadContextResult, error) {
	req := readContextInput{Target: strings.TrimSpace(in.Target), Anchor: in.Anchor, Direction: in.Direction, Cursor: in.Cursor}
	if authHeader != "" {
		owner := a.activeExecutionByToken(authHeader)
		if owner == nil {
			return ReadContextResult{}, &Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"}
		}
		if explicitChat := strings.TrimSpace(in.ChatID); explicitChat != "" {
			if !a.hasOperatorCLICrossTargetAccess(ctx, owner) {
				return ReadContextResult{}, invalid("Cannot combine chatId with an execution capability")
			}
			if req.Target == "" {
				return ReadContextResult{}, invalid("A target conversation is required")
			}
			ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			if err := a.checkChatExists(ctx, explicitChat); err != nil {
				return ReadContextResult{}, err
			}
			return a.readChatContext(ctx, model.Run{ChatID: explicitChat}, "", req)
		}
		isolated := a.isOperatorIsolatedExecution(ctx, owner)
		owner.mu.Lock()
		run := owner.run
		isolatedSessionID := ""
		if isolated || owner.isExternalIsolatedLocked() {
			isolatedSessionID = owner.session.ID
		}
		owner.mu.Unlock()
		out, _, err := runExecutionContext(ctx, owner, func(ctx context.Context) (ReadContextResult, error) {
			return a.readChatContext(ctx, run, isolatedSessionID, req)
		})
		return out, err
	}
	if req.Target == "" {
		return ReadContextResult{}, invalid("A target conversation is required")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	chatID := strings.TrimSpace(in.ChatID)
	if chatID == "" {
		if req.Target == "main" {
			return ReadContextResult{}, invalid("A Chat ID is required when target is main")
		}
		err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT chat_id FROM sessions WHERE id=?", req.Target).Scan(&chatID)
		if errors.Is(err, sql.ErrNoRows) {
			return ReadContextResult{}, &Error{Status: http.StatusNotFound, Message: "Conversation is unavailable"}
		}
		if err != nil {
			return ReadContextResult{}, err
		}
	} else if err := a.checkChatExists(ctx, chatID); err != nil {
		return ReadContextResult{}, err
	}
	return a.readChatContext(ctx, model.Run{ChatID: chatID}, "", req)
}

func (a *App) findChatContext(ctx context.Context, chatID, currentRunID, onlySessionID string, in findContextInput) (FindContextResult, error) {
	var out FindContextResult
	query := strings.TrimSpace(in.Query)
	if query == "" {
		if onlySessionID != "" {
			out.Topics = []model.TopicSummary{}
			return out, nil
		}
		topics, err := a.Store.ChatTopics(ctx, chatID, contextPageRecords)
		out.Topics = topics
		for len(out.Topics) > 0 && len(store.JSON(out)) > contextPageBytes {
			out.Topics = out.Topics[:len(out.Topics)-1]
		}
		return out, err
	}
	if len(query) > 256 {
		return out, invalid("Search query must be at most 256 bytes")
	}
	match := regexp.MustCompile("(?i)" + regexp.QuoteMeta(query))
	err := a.Store.WalkSearchableMessages(ctx, store.MessageSearchFilter{
		Query:        query,
		ChatID:       chatID,
		SessionID:    onlySessionID,
		ExcludeRunID: currentRunID,
	}, func(row store.IndexedMessage) (bool, error) {
		hit := match.FindStringIndex(row.Text)
		if hit == nil {
			return true, nil
		}
		start := contextTextEnd(row.Text, 0, max(0, hit[0]-64))
		end := contextTextEnd(row.Text, hit[1], 96)
		message := ContextMessage{
			SessionID: row.SessionID,
			Kind:      row.SessionKind,
			Anchor:    ContextAnchor{RunID: row.RunID, ItemID: row.ItemID, Offset: start},
			Role:      row.Role,
			Status:    row.Status,
			CreatedAt: row.CreatedAt,
			Text:      row.Text[start:end],
		}
		out.Matches = append(out.Matches, message)
		if len(store.JSON(out)) > contextPageBytes {
			out.Matches = out.Matches[:len(out.Matches)-1]
			return false, nil
		}
		if len(out.Matches) == contextPageRecords {
			return false, nil
		}
		return true, nil
	})
	return out, err
}

func (a *App) readChatContext(ctx context.Context, run model.Run, isolatedSessionID string, in readContextInput) (ReadContextResult, error) {
	out := ReadContextResult{Messages: []ContextMessage{}}
	position, direction := in.Anchor, in.Direction
	if in.Cursor != nil {
		if position != nil || direction != "" {
			return out, invalid("Use a cursor on its own")
		}
		position, direction = &in.Cursor.Position, in.Cursor.Direction
	}
	if direction == "" {
		direction = "older"
	}
	newer := direction == "newer"
	if (direction != "older" && !newer) || (newer && position == nil) {
		return out, invalid("Use older, or newer with an anchor")
	}
	mentioned := slices.ContainsFunc(run.References, func(ref model.Reference) bool {
		return (ref.Kind == "chat" || ref.Kind == "topic") && ref.ID == in.Target
	})
	if !mentioned {
		mentioned = a.noteReferencesSession(ctx, run.References, in.Target)
	}
	tx, err := a.Store.ReadDB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	targetID := in.Target
	localDelegated := false
	if run.SessionID != "" && targetID != "" && targetID != "main" {
		var delegatedSessionID string
		if dErr := tx.QueryRowContext(ctx, `SELECT COALESCE(json_extract(d.data,'$.sessionId'),'') FROM delegations d
JOIN runs parent ON parent.id=d.parent_run_id
WHERE (json_extract(d.data,'$.sessionId')=? OR d.id=?)
  AND COALESCE(json_extract(d.data,'$.deviceId'),'')=''
  AND (COALESCE(json_extract(d.data,'$.parentSessionId'),'')=? OR parent.session_id=?)
LIMIT 1`, targetID, targetID, run.SessionID, run.SessionID).Scan(&delegatedSessionID); dErr == nil && delegatedSessionID != "" {
			targetID = delegatedSessionID
			localDelegated = true
		}
	}
	isMemoryReview := run.MemoryReview != "" && run.AgentID != ""
	var sessionID, chatID, kind, sourceID string
	if isolatedSessionID != "" {
		err = tx.QueryRowContext(ctx, `SELECT id,chat_id,kind,COALESCE(json_extract(data,'$.sourceRunId'),'') FROM sessions
WHERE (id=? AND (id=? OR ? OR ?)) OR (id=? AND ?='main' AND kind='main')`,
			targetID, isolatedSessionID, mentioned, localDelegated, isolatedSessionID, targetID).Scan(&sessionID, &chatID, &kind, &sourceID)
	} else {
		err = tx.QueryRowContext(ctx, `SELECT id,chat_id,kind,COALESCE(json_extract(data,'$.sourceRunId'),'') FROM sessions
WHERE (id=? AND (chat_id=? OR ? OR ?)) OR (chat_id=? AND ?='main' AND kind='main')`,
			targetID, run.ChatID, mentioned, localDelegated, run.ChatID, targetID).Scan(&sessionID, &chatID, &kind, &sourceID)
	}
	if errors.Is(err, sql.ErrNoRows) && isMemoryReview && targetID != "" && targetID != "main" {
		if allowed, sID, cID, k, srcID, aErr := allowMemoryReviewSessionRead(ctx, tx, run, targetID); aErr != nil {
			return out, aErr
		} else if allowed {
			sessionID, chatID, kind, sourceID, err = sID, cID, k, srcID, nil
		}
	}
	if errors.Is(err, sql.ErrNoRows) {
		if in.Target == "main" && position == nil {
			return out, nil
		}
		if run.SessionID != "" && in.Target != "" && in.Target != "main" {
			var hubID, spaceID, deviceID, remoteChatID, remoteSessionID string
			if rErr := tx.QueryRowContext(ctx, `SELECT hub_id, space_id, device_id, chat_id, session_id FROM remote_delegation_runs
WHERE parent_session_id=? AND (session_id=? OR delegation_id=?) AND chat_id<>''
ORDER BY turn DESC LIMIT 1`, run.SessionID, in.Target, in.Target).Scan(&hubID, &spaceID, &deviceID, &remoteChatID, &remoteSessionID); rErr == nil {
				_ = tx.Rollback()
				return a.readRemoteChatContext(ctx, model.SharedScope{HubID: hubID, SpaceID: spaceID}, deviceID, remoteChatID, remoteSessionID, position, direction, newer)
			}
		}
		return out, invalid("Conversation is unavailable in this Chat")
	}
	if err != nil {
		return out, err
	}
	// A Topic created from a main turn displays that exact turn as its opening
	// dialogue, even if the main conversation later replaces it.
	dialogue := `WITH dialogue AS (
SELECT r.id,r.data,r.position FROM runs r WHERE r.chat_id=? AND r.session_id=? AND r.id<>? AND ` + contextRunFilter + `
UNION ALL SELECT id,data,0 FROM runs WHERE chat_id=? AND id=? AND id<>?
) `
	if isMemoryReview {
		dialogue = `WITH dialogue AS (
SELECT r.id,r.data,r.sequence AS position FROM runs r WHERE r.chat_id=? AND r.session_id=? AND r.id<>? AND r.status NOT IN ('queued','steering')
UNION ALL SELECT id,data,0 FROM runs WHERE chat_id=? AND id=? AND id<>?
) `
	}
	args := []any{chatID, sessionID, run.ID, chatID, sourceID, run.ID}
	sequence := int64(math.MaxInt64)
	if position != nil {
		err = tx.QueryRowContext(ctx, dialogue+"SELECT position FROM dialogue WHERE id=?", append(args, position.RunID)...).Scan(&sequence)
		if errors.Is(err, sql.ErrNoRows) {
			return out, invalid("Message is unavailable in this conversation")
		}
		if err != nil {
			return out, err
		}
	}
	order := "position<=? ORDER BY position DESC"
	if newer {
		order = "position>=? ORDER BY position ASC"
	}
	err = walkContextRuns(ctx, tx, dialogue+"SELECT data,? FROM dialogue WHERE "+order, append(args, kind, sequence), func(entry model.Run, kind string) (bool, error) {
		entry.SessionID = sessionID
		var messages []ContextMessage
		if isMemoryReview {
			messages = memoryReviewContextMessages(entry, kind)
		} else {
			messages = contextMessages(entry, kind)
		}
		if !newer {
			slices.Reverse(messages)
		}
		offset := 0
		if position != nil {
			i := slices.IndexFunc(messages, func(message ContextMessage) bool { return message.Anchor.ItemID == position.ItemID })
			if i < 0 {
				return false, invalid("Message is unavailable in this conversation")
			}
			messages, offset, position = messages[i:], position.Offset, nil
		}
		for _, message := range messages {
			if offset < 0 || offset >= len(message.Text) || !utf8.RuneStart(message.Text[offset]) {
				return false, invalid("Invalid message offset")
			}
			message.Anchor.Offset = offset
			if len(out.Messages) == contextPageRecords {
				out.NextCursor = &ContextCursor{Position: message.Anchor, Direction: direction}
				return false, nil
			}
			end := contextTextEnd(message.Text, offset, contextTextBytes)
			more := end < len(message.Text)
			message.Text = message.Text[offset:end]
			out.Messages = append(out.Messages, message)
			if more {
				out.NextCursor = &ContextCursor{Position: message.Anchor, Direction: direction}
				out.NextCursor.Position.Offset = end
				return false, nil
			}
			offset = 0
		}
		return true, nil
	})
	if err != nil {
		return out, err
	}
	for len(out.Messages) > 0 && len(store.JSON(out)) > contextPageBytes {
		last := len(out.Messages) - 1
		out.NextCursor = &ContextCursor{Position: out.Messages[last].Anchor, Direction: direction}
		out.Messages = out.Messages[:last]
	}
	if len(out.Messages) == 0 && out.NextCursor != nil {
		return out, invalid("Message is too large to return within the Chat context limit")
	}
	if !newer {
		slices.Reverse(out.Messages)
	}
	return out, nil
}

func contextTextEnd(text string, start, size int) int {
	end := min(start+size, len(text))
	for end < len(text) && !utf8.RuneStart(text[end]) {
		end--
	}
	return end
}

func contextMessages(run model.Run, kind string) []ContextMessage {
	messages := []ContextMessage{}
	add := func(itemID, role, createdAt, text string) {
		if strings.TrimSpace(text) != "" {
			messages = append(messages, ContextMessage{
				SessionID: run.SessionID, Kind: kind, Anchor: ContextAnchor{RunID: run.ID, ItemID: itemID},
				Role: role, Status: run.Status, CreatedAt: createdAt, Text: text,
			})
		}
	}
	add("", "user", run.CreatedAt, run.Input)
	for _, item := range run.Items {
		switch {
		case item.Kind == "user" && item.Message != nil && item.Status == "completed":
			add(item.ID, "user", item.Message.CreatedAt, item.Message.Input)
		case item.Kind == "text" && item.Status == "completed":
			add(item.ID, "assistant", run.CreatedAt, item.Text)
		}
	}
	return messages
}

func memoryReviewContextMessages(run model.Run, kind string) []ContextMessage {
	messages := []ContextMessage{}
	add := func(itemID, role, createdAt, text string) {
		if strings.TrimSpace(text) != "" {
			messages = append(messages, ContextMessage{
				SessionID: run.SessionID, Kind: kind, Anchor: ContextAnchor{RunID: run.ID, ItemID: itemID},
				Role: role, Status: run.Status, CreatedAt: createdAt, Text: text,
			})
		}
	}
	add("", "user", run.CreatedAt, run.Input)
	for _, item := range run.Items {
		switch {
		case item.Kind == "text":
			add(item.ID, "assistant", run.CreatedAt, item.Text)
		}
	}
	return messages
}

func allowMemoryReviewSessionRead(ctx context.Context, tx *sql.Tx, caller model.Run, targetID string) (bool, string, string, string, string, error) {
	agent, err := store.Get[model.Agent](ctx, tx, "SELECT data FROM agents WHERE id=?", caller.AgentID)
	if err != nil || !agent.Profile.EffectiveMemoryEnabled() {
		return false, "", "", "", "", nil
	}
	isolate := agent.Profile.EffectiveMemoryIsolateExternal()
	if isolate && caller.SessionID != "" && caller.ChatID != "" {
		callerSession, sErr := store.Get[model.Session](ctx, tx, "SELECT data FROM sessions WHERE id=?", caller.SessionID)
		callerChat, cErr := store.Get[model.Chat](ctx, tx, "SELECT data FROM chats WHERE id=?", caller.ChatID)
		if sErr != nil || cErr != nil || isMemoryIsolatedContext(ctx, tx, callerChat, callerSession) {
			return false, "", "", "", "", nil
		}
	}
	targetSession, err := store.Get[model.Session](ctx, tx, "SELECT data FROM sessions WHERE id=?", targetID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, "", "", "", "", nil
	}
	if err != nil {
		return false, "", "", "", "", err
	}
	if targetSession.AgentID != caller.AgentID || targetSession.ParentRunID != "" || targetSession.Comparison != nil {
		return false, "", "", "", "", nil
	}
	targetChat, err := store.Get[model.Chat](ctx, tx, "SELECT data FROM chats WHERE id=?", targetSession.ChatID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, "", "", "", "", nil
	}
	if err != nil {
		return false, "", "", "", "", err
	}
	if targetChat.AgentID != caller.AgentID || !isQualifyingMemoryReviewChat(targetChat) || !isQualifyingMemoryReviewSession(targetSession) {
		return false, "", "", "", "", nil
	}
	if isolate && isMemoryIsolatedContext(ctx, tx, targetChat, targetSession) {
		return false, "", "", "", "", nil
	}
	return true, targetSession.ID, targetChat.ID, targetSession.Kind, targetSession.SourceRunID, nil
}

// PeerSessionContext pages the exact Owner session after transport authorization.
func (a *App) PeerSessionContext(ctx context.Context, chat, session string, position *ContextAnchor, direction string) (ReadContextResult, error) {
	return a.readChatContext(ctx, model.Run{ChatID: chat}, "", readContextInput{Target: session, Anchor: position, Direction: direction})
}

func (a *App) readRemoteChatContext(ctx context.Context, scope model.SharedScope, deviceID, remoteChatID, remoteSessionID string, position *ContextAnchor, direction string, newer bool) (ReadContextResult, error) {
	out := ReadContextResult{Messages: []ContextMessage{}}
	rc := a.remoteCollaborator()
	if rc == nil {
		return out, invalid("Remote device collaboration is not configured on this host")
	}
	if native, ok := rc.(interface {
		ReadPeerContext(context.Context, model.SharedScope, string, string, *ContextAnchor, string) (ReadContextResult, bool, error)
	}); ok && remoteSessionID != "" {
		if result, used, err := native.ReadPeerContext(ctx, scope, deviceID, remoteSessionID, position, direction); used || err != nil {
			return result, err
		}
	}
	records, err := rc.ReadRemoteChat(ctx, scope, deviceID, remoteChatID)
	if err != nil {
		return out, err
	}
	sessionKind := "main"
	runs := make([]p.Record, 0, len(records))
	for _, rec := range records {
		if rec.Kind == "session" && (remoteSessionID == "" || rec.ID == remoteSessionID) && rec.Type != "" {
			sessionKind = rec.Type
		}
		if rec.Kind != "run" || rec.Superseded {
			continue
		}
		if remoteSessionID != "" && rec.SessionID != "" && rec.SessionID != remoteSessionID {
			continue
		}
		switch rec.Status {
		case "queued", "steering", "steered", "cancelled":
			continue
		}
		runs = append(runs, rec)
	}
	slices.SortFunc(runs, func(a, b p.Record) int {
		if a.Sequence != b.Sequence {
			if a.Sequence < b.Sequence {
				return -1
			}
			return 1
		}
		if c := strings.Compare(a.CreatedAt, b.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	if !newer {
		slices.Reverse(runs)
	}
	if position != nil {
		idx := slices.IndexFunc(runs, func(rec p.Record) bool { return rec.ID == position.RunID })
		if idx < 0 {
			return out, invalid("Message is unavailable in this conversation")
		}
		runs = runs[idx:]
	}
	for _, rec := range runs {
		sid := remoteSessionID
		if sid == "" {
			sid = rec.SessionID
		}
		messages := remoteContextMessages(rec, sid, sessionKind)
		if !newer {
			slices.Reverse(messages)
		}
		offset := 0
		if position != nil {
			i := slices.IndexFunc(messages, func(message ContextMessage) bool { return message.Anchor.ItemID == position.ItemID })
			if i < 0 {
				return out, invalid("Message is unavailable in this conversation")
			}
			messages, offset, position = messages[i:], position.Offset, nil
		}
		stop := false
		for _, message := range messages {
			if offset < 0 || offset >= len(message.Text) || !utf8.RuneStart(message.Text[offset]) {
				return out, invalid("Invalid message offset")
			}
			message.Anchor.Offset = offset
			if len(out.Messages) == contextPageRecords {
				out.NextCursor = &ContextCursor{Position: message.Anchor, Direction: direction}
				stop = true
				break
			}
			end := contextTextEnd(message.Text, offset, contextTextBytes)
			more := end < len(message.Text)
			message.Text = message.Text[offset:end]
			out.Messages = append(out.Messages, message)
			if more {
				out.NextCursor = &ContextCursor{Position: message.Anchor, Direction: direction}
				out.NextCursor.Position.Offset = end
				stop = true
				break
			}
			offset = 0
		}
		if stop {
			break
		}
	}
	for len(out.Messages) > 0 && len(store.JSON(out)) > contextPageBytes {
		last := len(out.Messages) - 1
		out.NextCursor = &ContextCursor{Position: out.Messages[last].Anchor, Direction: direction}
		out.Messages = out.Messages[:last]
	}
	if len(out.Messages) == 0 && out.NextCursor != nil {
		return out, invalid("Message is too large to return within the Chat context limit")
	}
	if !newer {
		slices.Reverse(out.Messages)
	}
	return out, nil
}

func remoteContextMessages(rec p.Record, sessionID, kind string) []ContextMessage {
	messages := []ContextMessage{}
	add := func(itemID, role, createdAt, text string) {
		if strings.TrimSpace(text) != "" {
			messages = append(messages, ContextMessage{
				SessionID: sessionID, Kind: kind, Anchor: ContextAnchor{RunID: rec.ID, ItemID: itemID},
				Role: role, Status: rec.Status, CreatedAt: createdAt, Text: text,
			})
		}
	}
	add("", "user", rec.CreatedAt, rec.Text)
	for _, item := range rec.Items {
		switch item.Kind {
		case "user":
			add(item.ID, "user", rec.CreatedAt, item.Text)
		case "text":
			add(item.ID, "assistant", rec.CreatedAt, item.Text)
		}
	}
	return messages
}

func walkContextRuns(ctx context.Context, q store.Queryer, query string, args []any, visit func(model.Run, string) (bool, error)) error {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var raw, kind string
		if err := rows.Scan(&raw, &kind); err != nil {
			return err
		}
		var run model.Run
		if err := json.Unmarshal([]byte(raw), &run); err != nil {
			return err
		}
		if more, err := visit(run, kind); !more || err != nil {
			return err
		}
	}
	return rows.Err()
}
