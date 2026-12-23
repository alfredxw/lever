package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"lever/internal/model"
)

// migrateConvergeTopicsToCanonicalMainChat converges legacy non-shared Topics
// (from automation, works, task, channel, local delegation, comparison, and
// extra user Chats) onto each Agent's single canonical direct user main Chat.
//
// Invariants preserved:
//   - SharedScope and LocalOnly Chats are never mixed with private/canonical Chats.
//   - Per-session source attribution (source, automationId, channel, taskId,
//     delegationSender) is backfilled before moving so UI badges, read-only bot
//     guards, and external memory/context isolation remain intact.
//   - Topics linked to a main turn via sourceRunId, hosting a same-chat
//     comparison row, or handing off from an unmoved session stay with their
//     parent Chat so ReadTopicSource / InheritedRuns / comparison views never break.
//   - Legacy Chats that still own a main session, comparison, or unmoved topic
//     remain intact as readable archives; emptied legacy Chats are cleaned up
//     only after all referencing rows and bindings are repointed.
func migrateConvergeTopicsToCanonicalMainChat(ctx context.Context, tx *sql.Tx) error {
	agentIDs, err := scanStringColumn(ctx, tx, "SELECT id FROM agents ORDER BY rowid ASC")
	if err != nil {
		return err
	}

	movedSessionChat := make(map[string]string) // sessionID -> canonicalChatID
	movedOriginRuns := make(map[string]bool)    // parent runIDs that created moved Topics via Opening.OriginRunID
	mergedChatTarget := make(map[string]string) // oldChatID -> canonicalChatID (for chats that had topics moved or were empty duplicates)
	emptiedChatTarget := make(map[string]string)

	for _, agentID := range agentIDs {
		if err := convergeAgentTopicsTx(ctx, tx, agentID, movedSessionChat, movedOriginRuns, mergedChatTarget, emptiedChatTarget); err != nil {
			return err
		}
	}

	if len(movedSessionChat) > 0 || len(mergedChatTarget) > 0 || len(emptiedChatTarget) > 0 {
		if err := rewriteAutomationChatBindingsTx(ctx, tx, movedSessionChat, mergedChatTarget, emptiedChatTarget); err != nil {
			return err
		}
		if err := rewriteChannelConnectionsTx(ctx, tx, movedSessionChat, mergedChatTarget); err != nil {
			return err
		}
		if err := rewriteDelegationsChatIDTx(ctx, tx, movedSessionChat); err != nil {
			return err
		}
		if err := rewriteCreatedTopicsChatIDTx(ctx, tx, movedOriginRuns, movedSessionChat); err != nil {
			return err
		}
		for oldChatID, canonicalID := range emptiedChatTarget {
			if _, err := tx.ExecContext(ctx, "UPDATE channel_routes SET chat_id=? WHERE route_kind='chat' AND chat_id=?", canonicalID, oldChatID); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "UPDATE note_handovers SET chat_id=NULL WHERE chat_id=?", oldChatID); err != nil {
				return err
			}
			// Reassign any unreferenced attachment rows on the emptied legacy chat
			// before deleting the chat row so FK constraints remain valid.
			if _, err := tx.ExecContext(ctx, `UPDATE attachments
SET chat_id=?, data=json_set(data,'$.chatId',?)
WHERE chat_id=?
  AND NOT EXISTS(SELECT 1 FROM run_attachments ra JOIN runs r ON r.id=ra.run_id WHERE ra.attachment_id=attachments.id AND r.chat_id=?)`,
				canonicalID, canonicalID, oldChatID, oldChatID); err != nil {
				return err
			}
			if ok, err := chatSafeToDeleteTx(ctx, tx, oldChatID); err != nil {
				return err
			} else if ok {
				if _, err := tx.ExecContext(ctx, "DELETE FROM chats WHERE id=?", oldChatID); err != nil {
					return err
				}
			}
		}
	}

	return nil
}

type legacyChatRow struct {
	rowid int64
	chat  model.Chat
	raw   string
}

type legacyTopicRow struct {
	id          string
	chatID      string
	raw         string
	hasActivity bool
	session     model.Session
}

func isDirectUserChatModel(c model.Chat) bool {
	return (c.Source == "" || c.Source == "user") &&
		c.Channel == "" &&
		c.TaskID == "" &&
		c.NoteID == "" &&
		c.TaskSourceID == "" &&
		c.SharedScope == nil &&
		!c.LocalOnly
}

func convergeAgentTopicsTx(
	ctx context.Context,
	tx *sql.Tx,
	agentID string,
	movedSessionChat map[string]string,
	movedOriginRuns map[string]bool,
	mergedChatTarget map[string]string,
	emptiedChatTarget map[string]string,
) error {
	rows, err := tx.QueryContext(ctx, "SELECT rowid, data FROM chats WHERE agent_id=? ORDER BY rowid ASC", agentID)
	if err != nil {
		return err
	}
	var allChats []legacyChatRow
	for rows.Next() {
		var row legacyChatRow
		if err := rows.Scan(&row.rowid, &row.raw); err != nil {
			rows.Close()
			return err
		}
		if err := json.Unmarshal([]byte(row.raw), &row.chat); err != nil {
			rows.Close()
			return err
		}
		allChats = append(allChats, row)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	if len(allChats) == 0 {
		return nil
	}

	chatsByID := make(map[string]legacyChatRow, len(allChats))
	for _, c := range allChats {
		chatsByID[c.chat.ID] = c
	}

	// Pick canonical direct user Chat matching canonicalAgentMainChat ordering:
	// prefer a direct user Chat with a foreground main session, then latest updatedAt/createdAt, then rowid.
	var canonical *legacyChatRow
	canonicalHasMain := false
	canonicalStamp := ""
	for i := range allChats {
		c := &allChats[i]
		if !isDirectUserChatModel(c.chat) {
			continue
		}
		var hasMain bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
  SELECT 1 FROM sessions s
  WHERE s.chat_id=? AND s.kind='main' AND COALESCE(json_extract(s.data,'$.backgroundOnly'),0)=0
)`, c.chat.ID).Scan(&hasMain); err != nil {
			return err
		}
		stamp := c.chat.UpdatedAt
		if stamp == "" {
			stamp = c.chat.CreatedAt
		}
		if canonical == nil ||
			(hasMain && !canonicalHasMain) ||
			(hasMain == canonicalHasMain && (stamp > canonicalStamp || (stamp == canonicalStamp && c.rowid > canonical.rowid))) {
			canonical = c
			canonicalHasMain = hasMain
			canonicalStamp = stamp
		}
	}

	// Collect candidate movable Topics across all non-canonical, non-shared, non-localOnly Chats.
	var candidates []legacyTopicRow
	candidateChats := make(map[string]bool)
	for _, c := range allChats {
		if canonical != nil && c.chat.ID == canonical.chat.ID {
			continue
		}
		if c.chat.SharedScope != nil || c.chat.LocalOnly {
			continue
		}
		candidateChats[c.chat.ID] = true
		sRows, err := tx.QueryContext(ctx, `SELECT id, data, activity IS NOT NULL FROM sessions WHERE chat_id=? AND kind='topic' ORDER BY rowid ASC`, c.chat.ID)
		if err != nil {
			return err
		}
		for sRows.Next() {
			var t legacyTopicRow
			t.chatID = c.chat.ID
			if err := sRows.Scan(&t.id, &t.raw, &t.hasActivity); err != nil {
				sRows.Close()
				return err
			}
			if err := json.Unmarshal([]byte(t.raw), &t.session); err != nil {
				sRows.Close()
				return err
			}
			candidates = append(candidates, t)
		}
		if err := errors.Join(sRows.Err(), sRows.Close()); err != nil {
			return err
		}
	}

	// Determine which candidate Topics can be moved without breaking SourceRunID,
	// same-chat Comparison, or HandoffFrom chains.
	inCanonical := make(map[string]bool)
	if canonical != nil {
		ids, err := scanStringColumn(ctx, tx, "SELECT id FROM sessions WHERE chat_id=?", canonical.chat.ID)
		if err != nil {
			return err
		}
		for _, id := range ids {
			inCanonical[id] = true
		}
	}

	movable := make(map[string]bool, len(candidates))
	byID := make(map[string]legacyTopicRow, len(candidates))
	for _, t := range candidates {
		byID[t.id] = t
		if t.session.SourceRunID != "" {
			continue
		}
		if t.session.Comparison != nil && t.session.Comparison.ChatID == t.chatID {
			continue
		}
		movable[t.id] = true
	}
	// Fixed-point prune: if a Topic hands off from a session that neither lives in
	// canonical nor moves with it, keep it in its original Chat.
	for changed := true; changed; {
		changed = false
		for id := range movable {
			hf := byID[id].session.HandoffFrom
			if hf == nil || hf.SessionID == "" {
				continue
			}
			if !inCanonical[hf.SessionID] && !movable[hf.SessionID] {
				delete(movable, id)
				changed = true
			}
		}
	}

	movableList := make([]legacyTopicRow, 0, len(movable))
	for _, t := range candidates {
		if movable[t.id] {
			movableList = append(movableList, t)
		}
	}

	// If the Agent has movable Topics but no direct user main Chat yet (e.g. an
	// automation-only Agent), create its canonical direct user Chat now.
	var canonicalID string
	var canonicalUpdatedAt string
	if canonical != nil {
		canonicalID = canonical.chat.ID
		canonicalUpdatedAt = canonical.chat.UpdatedAt
	} else if len(movableList) > 0 {
		earliestCreated := ""
		latestUpdated := ""
		for _, t := range movableList {
			oc := chatsByID[t.chatID].chat
			if oc.CreatedAt != "" && (earliestCreated == "" || oc.CreatedAt < earliestCreated) {
				earliestCreated = oc.CreatedAt
			}
			if oc.UpdatedAt != "" && oc.UpdatedAt > latestUpdated {
				latestUpdated = oc.UpdatedAt
			}
		}
		nowTS := time.Now().UTC().Format(time.RFC3339Nano)
		if earliestCreated == "" {
			earliestCreated = nowTS
		}
		if latestUpdated == "" {
			latestUpdated = earliestCreated
		}
		newCanonical := model.Chat{
			ID:        uuid.NewString(),
			AgentID:   agentID,
			Title:     "New chat",
			Source:    "user",
			CreatedAt: earliestCreated,
			UpdatedAt: latestUpdated,
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", newCanonical.ID, agentID, JSON(newCanonical)); err != nil {
			return err
		}
		canonicalID = newCanonical.ID
		canonicalUpdatedAt = latestUpdated
	}

	if canonicalID == "" {
		return nil
	}

	touchedOldChats := make(map[string]bool)
	for _, t := range movableList {
		oldChat := chatsByID[t.chatID].chat
		if err := moveTopicToCanonicalChatTx(ctx, tx, t, oldChat, canonicalID); err != nil {
			return err
		}
		movedSessionChat[t.id] = canonicalID
		if t.session.Opening != nil && t.session.Opening.OriginRunID != "" {
			movedOriginRuns[t.session.Opening.OriginRunID] = true
		}
		mergedChatTarget[t.chatID] = canonicalID
		touchedOldChats[t.chatID] = true
		if oldChat.UpdatedAt > canonicalUpdatedAt {
			canonicalUpdatedAt = oldChat.UpdatedAt
		}
	}

	if canonicalUpdatedAt != "" && (canonical == nil || canonicalUpdatedAt > canonical.chat.UpdatedAt) {
		if _, err := tx.ExecContext(ctx, "UPDATE chats SET data=json_set(data,'$.updatedAt',?) WHERE id=?", canonicalUpdatedAt, canonicalID); err != nil {
			return err
		}
	}

	// Mark emptied legacy non-canonical Chats (including empty placeholder user Chats)
	// for binding cleanup and deletion.
	for chatID := range candidateChats {
		if chatID == canonicalID {
			continue
		}
		var hasLeftovers bool
		if err := tx.QueryRowContext(ctx, `SELECT
  EXISTS(SELECT 1 FROM sessions WHERE chat_id=?) OR
  EXISTS(SELECT 1 FROM runs WHERE chat_id=?) OR
  EXISTS(SELECT 1 FROM comparisons WHERE chat_id=?) OR
  EXISTS(SELECT 1 FROM requests WHERE chat_id=?)`, chatID, chatID, chatID, chatID).Scan(&hasLeftovers); err != nil {
			return err
		}
		if !hasLeftovers {
			emptiedChatTarget[chatID] = canonicalID
			if _, ok := mergedChatTarget[chatID]; !ok {
				mergedChatTarget[chatID] = canonicalID
			}
		} else if touchedOldChats[chatID] {
			mergedChatTarget[chatID] = canonicalID
		}
	}
	return nil
}

func moveTopicToCanonicalChatTx(ctx context.Context, tx *sql.Tx, topic legacyTopicRow, oldChat model.Chat, canonicalID string) error {
	var dataMap map[string]any
	if err := json.Unmarshal([]byte(topic.raw), &dataMap); err != nil {
		return err
	}
	if dataMap == nil {
		dataMap = map[string]any{}
	}
	dataMap["chatId"] = canonicalID

	// Preserve source attribution and channel isolation when moving out of a
	// legacy specialized Chat container.
	currSource, _ := dataMap["source"].(string)
	if strings.TrimSpace(currSource) == "" && oldChat.Source != "" && oldChat.Source != "user" {
		dataMap["source"] = oldChat.Source
		currSource = oldChat.Source
	}
	if oldChat.Channel != "" {
		if dataMap["channel"] == nil {
			origin, err := inferLegacyChannelOriginTx(ctx, tx, topic.id, oldChat)
			if err != nil {
				return err
			}
			dataMap["channel"] = origin
		}
		dataMap["source"] = "channel"
	}
	if currSource == "automation" || oldChat.Source == "automation" {
		if curAuto, _ := dataMap["automationId"].(string); strings.TrimSpace(curAuto) == "" {
			var autoID string
			err := tx.QueryRowContext(ctx, `SELECT ar.automation_id FROM automation_runs ar
JOIN runs r ON r.id=ar.run_id
WHERE r.session_id=?
ORDER BY ar.rowid ASC LIMIT 1`, topic.id).Scan(&autoID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if autoID != "" {
				dataMap["automationId"] = autoID
				dataMap["source"] = "automation"
			}
		}
	}
	if curTask, _ := dataMap["taskId"].(string); strings.TrimSpace(curTask) == "" && oldChat.TaskID != "" {
		dataMap["taskId"] = oldChat.TaskID
	}
	if dataMap["delegationSender"] == nil && oldChat.DelegationSender != nil {
		dataMap["delegationSender"] = oldChat.DelegationSender
	}

	nextSessionJSON, err := json.Marshal(dataMap)
	if err != nil {
		return err
	}
	if topic.hasActivity {
		if _, err := tx.ExecContext(ctx,
			"UPDATE sessions SET chat_id=?, data=?, activity=json_set(activity,'$.chatId',?) WHERE id=?",
			canonicalID, string(nextSessionJSON), canonicalID, topic.id); err != nil {
			return err
		}
	} else {
		if _, err := tx.ExecContext(ctx,
			"UPDATE sessions SET chat_id=?, data=? WHERE id=?",
			canonicalID, string(nextSessionJSON), topic.id); err != nil {
			return err
		}
	}

	// Move all runs belonging to this Topic and keep embedded attachment chatIds in sync.
	if _, err := tx.ExecContext(ctx,
		"UPDATE runs SET chat_id=?, data=json_set(data,'$.chatId',?) WHERE session_id=?",
		canonicalID, canonicalID, topic.id); err != nil {
		return err
	}
	if err := rewriteRunAttachmentChatIDsTx(ctx, tx, topic.id, oldChat.ID, canonicalID); err != nil {
		return err
	}
	// Updating run_messages.chat_id does not modify text, so FTS5 triggers stay untouched.
	if _, err := tx.ExecContext(ctx, "UPDATE run_messages SET chat_id=? WHERE session_id=?", canonicalID, topic.id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE requests
SET chat_id=?, data=json_set(data,'$.chatId',?)
WHERE run_id IN (SELECT id FROM runs WHERE session_id=?)`, canonicalID, canonicalID, topic.id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE attachments
SET chat_id=?, data=json_set(data,'$.chatId',?)
WHERE chat_id=?
  AND id IN (SELECT ra.attachment_id FROM run_attachments ra JOIN runs r ON r.id=ra.run_id WHERE r.session_id=?)
  AND NOT EXISTS (
    SELECT 1 FROM run_attachments ra2 JOIN runs r2 ON r2.id=ra2.run_id
    WHERE ra2.attachment_id=attachments.id AND r2.chat_id=?
  )`, canonicalID, canonicalID, oldChat.ID, topic.id, oldChat.ID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE session_pr_watches SET chat_id=? WHERE session_id=?", canonicalID, topic.id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE pr_watch_alerts SET chat_id=? WHERE session_id=?", canonicalID, topic.id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE channel_routes SET chat_id=? WHERE route_kind='session' AND session_id=?", canonicalID, topic.id); err != nil {
		return err
	}
	return nil
}

func inferLegacyChannelOriginTx(ctx context.Context, tx *sql.Tx, sessionID string, oldChat model.Chat) (model.ChannelOrigin, error) {
	origin := model.ChannelOrigin{Channel: oldChat.Channel}
	// Try feishu_delivery_meta first.
	var metaRaw string
	err := tx.QueryRowContext(ctx, `SELECT m.data FROM feishu_delivery_meta m
JOIN runs r ON r.id=m.run_id WHERE r.session_id=? ORDER BY r.sequence ASC LIMIT 1`, sessionID).Scan(&metaRaw)
	if err == nil && metaRaw != "" {
		var meta struct {
			BotID        string `json:"botId"`
			RemoteChatID string `json:"remoteChatId"`
			ChatType     string `json:"chatType"`
		}
		if json.Unmarshal([]byte(metaRaw), &meta) == nil {
			origin.BotID = meta.BotID
			origin.ChatID = meta.RemoteChatID
			origin.Kind = meta.ChatType
			return origin, nil
		}
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return origin, err
	}
	// Try bot_channel_delivery_meta.
	var pluginID string
	err = tx.QueryRowContext(ctx, `SELECT m.plugin_id, m.data FROM bot_channel_delivery_meta m
JOIN runs r ON r.id=m.run_id WHERE r.session_id=? ORDER BY r.sequence ASC LIMIT 1`, sessionID).Scan(&pluginID, &metaRaw)
	if err == nil && metaRaw != "" {
		var meta struct {
			BotID        string `json:"botId"`
			RemoteChatID string `json:"remoteChatId"`
			ChatType     string `json:"chatType"`
		}
		if json.Unmarshal([]byte(metaRaw), &meta) == nil {
			if pluginID != "" {
				origin.Channel = pluginID
			}
			origin.BotID = meta.BotID
			origin.ChatID = meta.RemoteChatID
			origin.Kind = meta.ChatType
			return origin, nil
		}
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return origin, err
	}
	// Try personal_channel_turns.
	var remoteChat, chatName, command string
	err = tx.QueryRowContext(ctx, `SELECT t.chat, t.chat_name, t.command FROM personal_channel_turns t
JOIN runs r ON r.id=t.run_id WHERE r.session_id=? ORDER BY r.sequence ASC LIMIT 1`, sessionID).Scan(&remoteChat, &chatName, &command)
	if err == nil {
		origin.ChatID = remoteChat
		origin.ChatName = chatName
		origin.Command = command
		return origin, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return origin, err
	}
	return origin, nil
}

func rewriteRunAttachmentChatIDsTx(ctx context.Context, tx *sql.Tx, sessionID, oldChatID, canonicalID string) error {
	rows, err := tx.QueryContext(ctx, `SELECT id, data FROM runs
WHERE session_id=? AND json_type(data,'$.attachments')='array' AND json_array_length(data,'$.attachments')>0`, sessionID)
	if err != nil {
		return err
	}
	type pair struct{ id, data string }
	var list []pair
	for rows.Next() {
		var p pair
		if err := rows.Scan(&p.id, &p.data); err != nil {
			rows.Close()
			return err
		}
		list = append(list, p)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, p := range list {
		var m map[string]any
		if err := json.Unmarshal([]byte(p.data), &m); err != nil {
			return err
		}
		atts, ok := m["attachments"].([]any)
		if !ok {
			continue
		}
		changed := false
		for _, item := range atts {
			att, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if cid, _ := att["chatId"].(string); cid == oldChatID {
				att["chatId"] = canonicalID
				changed = true
			}
		}
		if !changed {
			continue
		}
		next, err := json.Marshal(m)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE runs SET data=? WHERE id=?", string(next), p.id); err != nil {
			return err
		}
	}
	return nil
}

func rewriteAutomationChatBindingsTx(
	ctx context.Context,
	tx *sql.Tx,
	movedSessionChat map[string]string,
	mergedChatTarget map[string]string,
	emptiedChatTarget map[string]string,
) error {
	rows, err := tx.QueryContext(ctx, "SELECT id, data, COALESCE(bound_chat_id,''), COALESCE(NULLIF(bound_chats,''),'{}') FROM automations")
	if err != nil {
		return err
	}
	type autoRow struct {
		id         string
		data       string
		boundChat  string
		boundChats string
	}
	var autos []autoRow
	for rows.Next() {
		var r autoRow
		if err := rows.Scan(&r.id, &r.data, &r.boundChat, &r.boundChats); err != nil {
			rows.Close()
			return err
		}
		autos = append(autos, r)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}

	for _, r := range autos {
		var dataMap map[string]any
		if err := json.Unmarshal([]byte(r.data), &dataMap); err != nil {
			return err
		}
		dataChanged := false
		dest, _ := dataMap["destination"].(map[string]any)
		mode := ""
		if dest != nil {
			mode, _ = dest["mode"].(string)
			if mode == "session" {
				if sid, _ := dest["sessionId"].(string); sid != "" {
					if nextChat, ok := movedSessionChat[sid]; ok {
						if curChat, _ := dest["chatId"].(string); curChat != nextChat {
							dest["chatId"] = nextChat
							dataChanged = true
						}
					}
				}
			} else if cid, _ := dest["chatId"].(string); cid != "" {
				if nextChat, ok := emptiedChatTarget[cid]; ok {
					dest["chatId"] = nextChat
					dataChanged = true
				}
			}
		}
		if targets, ok := dataMap["targets"].([]any); ok {
			for _, item := range targets {
				tgt, ok := item.(map[string]any)
				if !ok {
					continue
				}
				if cid, _ := tgt["chatId"].(string); cid != "" {
					if nextChat, ok := emptiedChatTarget[cid]; ok {
						tgt["chatId"] = nextChat
						dataChanged = true
					}
				}
			}
		}

		nextBoundChat := r.boundChat
		boundChanged := false
		if nextBoundChat != "" {
			if next, ok := emptiedChatTarget[nextBoundChat]; ok {
				nextBoundChat = next
				boundChanged = true
			} else if mode != "chat" {
				if next, ok := mergedChatTarget[nextBoundChat]; ok && next != nextBoundChat {
					nextBoundChat = next
					boundChanged = true
				}
			}
		}

		boundChatsMap := map[string]string{}
		_ = json.Unmarshal([]byte(r.boundChats), &boundChatsMap)
		boundMapChanged := false
		for tid, cid := range boundChatsMap {
			if next, ok := emptiedChatTarget[cid]; ok {
				boundChatsMap[tid] = next
				boundMapChanged = true
			} else if mode != "chat" {
				if next, ok := mergedChatTarget[cid]; ok && next != cid {
					boundChatsMap[tid] = next
					boundMapChanged = true
				}
			}
		}

		if !dataChanged && !boundChanged && !boundMapChanged {
			continue
		}
		nextData := r.data
		if dataChanged {
			b, err := json.Marshal(dataMap)
			if err != nil {
				return err
			}
			nextData = string(b)
		}
		nextBoundChatsJSON := r.boundChats
		if boundMapChanged {
			b, err := json.Marshal(boundChatsMap)
			if err != nil {
				return err
			}
			nextBoundChatsJSON = string(b)
		}
		if _, err := tx.ExecContext(ctx,
			"UPDATE automations SET data=?, bound_chat_id=NULLIF(?,''), bound_chats=? WHERE id=?",
			nextData, nextBoundChat, nextBoundChatsJSON, r.id); err != nil {
			return err
		}
	}
	return nil
}

func rewriteChannelConnectionsTx(
	ctx context.Context,
	tx *sql.Tx,
	movedSessionChat map[string]string,
	mergedChatTarget map[string]string,
) error {
	rows, err := tx.QueryContext(ctx, "SELECT kind, data FROM channel_connections")
	if err != nil {
		return err
	}
	type connRow struct{ kind, data string }
	var conns []connRow
	for rows.Next() {
		var r connRow
		if err := rows.Scan(&r.kind, &r.data); err != nil {
			rows.Close()
			return err
		}
		conns = append(conns, r)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	var rewriteNode func(v any) bool
	rewriteNode = func(v any) bool {
		changed := false
		switch node := v.(type) {
		case map[string]any:
			if sid, _ := node["targetSessionId"].(string); sid != "" {
				if nextChat, ok := movedSessionChat[sid]; ok {
					if cur, _ := node["targetChatId"].(string); cur != nextChat {
						node["targetChatId"] = nextChat
						changed = true
					}
				}
			}
			for _, key := range []string{"leverChatId", "LeverChatID", "targetChatId"} {
				if cid, _ := node[key].(string); cid != "" {
					if nextChat, ok := mergedChatTarget[cid]; ok && nextChat != cid {
						node[key] = nextChat
						changed = true
					}
				}
			}
			for _, child := range node {
				if rewriteNode(child) {
					changed = true
				}
			}
		case []any:
			for _, child := range node {
				if rewriteNode(child) {
					changed = true
				}
			}
		}
		return changed
	}
	for _, c := range conns {
		var parsed any
		if err := json.Unmarshal([]byte(c.data), &parsed); err != nil {
			continue
		}
		if !rewriteNode(parsed) {
			continue
		}
		next, err := json.Marshal(parsed)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE channel_connections SET data=? WHERE kind=?", string(next), c.kind); err != nil {
			return err
		}
	}
	return nil
}

func rewriteDelegationsChatIDTx(ctx context.Context, tx *sql.Tx, movedSessionChat map[string]string) error {
	if len(movedSessionChat) == 0 {
		return nil
	}
	rows, err := tx.QueryContext(ctx, "SELECT id, COALESCE(json_extract(data,'$.sessionId'),'') FROM delegations")
	if err != nil {
		return err
	}
	type pair struct{ id, sessionID string }
	var list []pair
	for rows.Next() {
		var p pair
		if err := rows.Scan(&p.id, &p.sessionID); err != nil {
			rows.Close()
			return err
		}
		if p.sessionID != "" {
			if _, ok := movedSessionChat[p.sessionID]; ok {
				list = append(list, p)
			}
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, p := range list {
		nextChat := movedSessionChat[p.sessionID]
		if _, err := tx.ExecContext(ctx, "UPDATE delegations SET data=json_set(data,'$.chatId',?) WHERE id=?", nextChat, p.id); err != nil {
			return err
		}
	}
	return nil
}

func rewriteCreatedTopicsChatIDTx(ctx context.Context, tx *sql.Tx, originRunIDs map[string]bool, movedSessionChat map[string]string) error {
	if len(originRunIDs) == 0 || len(movedSessionChat) == 0 {
		return nil
	}
	for runID := range originRunIDs {
		var raw string
		err := tx.QueryRowContext(ctx, "SELECT data FROM runs WHERE id=?", runID).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			return err
		}
		items, ok := m["createdTopics"].([]any)
		if !ok || len(items) == 0 {
			continue
		}
		changed := false
		for _, rawItem := range items {
			item, ok := rawItem.(map[string]any)
			if !ok {
				continue
			}
			sid, _ := item["sessionId"].(string)
			if nextChat, ok := movedSessionChat[sid]; ok {
				if cur, _ := item["chatId"].(string); cur != nextChat {
					item["chatId"] = nextChat
					changed = true
				}
			}
		}
		if !changed {
			continue
		}
		next, err := json.Marshal(m)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE runs SET data=? WHERE id=?", string(next), runID); err != nil {
			return err
		}
	}
	return nil
}

func chatSafeToDeleteTx(ctx context.Context, tx *sql.Tx, chatID string) (bool, error) {
	var inUse bool
	err := tx.QueryRowContext(ctx, `SELECT
  EXISTS(SELECT 1 FROM sessions WHERE chat_id=?) OR
  EXISTS(SELECT 1 FROM runs WHERE chat_id=?) OR
  EXISTS(SELECT 1 FROM comparisons WHERE chat_id=?) OR
  EXISTS(SELECT 1 FROM requests WHERE chat_id=?) OR
  EXISTS(SELECT 1 FROM attachments WHERE chat_id=?) OR
  EXISTS(SELECT 1 FROM automations WHERE bound_chat_id=?)`,
		chatID, chatID, chatID, chatID, chatID, chatID).Scan(&inUse)
	return !inUse, err
}
