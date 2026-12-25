package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"lever/internal/model"
)

func peerChatVisibilitySQL(peerScoped bool, hubParam, spaceParam, chatExpr string) string {
	if !peerScoped {
		return ""
	}
	return "\nAND EXISTS(SELECT 1 FROM peer_chats pc WHERE pc.hub=" + hubParam + " AND pc.space=" + spaceParam + " AND pc.chat_id=" + chatExpr + ")"
}

func agentTopicsFilterSQL(includeMain bool, posCond string, peerScoped bool, hubParam, spaceParam string) string {
	kindCond := "s.kind='topic'"
	if includeMain {
		kindCond = "s.kind IN ('topic','main')"
	}
	return ` WHERE r.agent_id=?1 AND ` + posCond + ` AND r.status NOT IN ('steering','steered','cancelled')
AND ` + kindCond + `
AND json_extract(s.data,'$.sourceRunId') IS NULL
AND COALESCE(json_extract(s.data,'$.comparison.chatId'),'')!=r.chat_id` +
		peerChatVisibilitySQL(peerScoped, hubParam, spaceParam, "r.chat_id") + `
AND NOT EXISTS(
  SELECT 1 FROM runs r2 WHERE r2.session_id=s.id AND r2.position IS NOT NULL AND r2.position<r.position AND r2.status NOT IN ('steering','steered','cancelled')
)`
}

func isEntryCardKind(kind string, includeMain bool) bool {
	return kind == "topic" || (includeMain && kind == "main")
}

func populateTopicReplies(ctx context.Context, tx *sql.Tx, entries []model.TimelineEntry, topicIDs []string, includeMain ...bool) error {
	withMain := len(includeMain) > 0 && includeMain[0]
	if len(topicIDs) == 0 {
		return nil
	}
	replyCounts := make(map[string]int, len(topicIDs))
	cRows, err := tx.QueryContext(ctx, `SELECT session_id, COUNT(*)-1 FROM runs
WHERE session_id IN (SELECT value FROM json_each(?))
  AND position IS NOT NULL AND status NOT IN ('queued','steering','steered','cancelled')
GROUP BY session_id`, JSON(topicIDs))
	if err != nil {
		return err
	}
	for cRows.Next() {
		var sid string
		var cnt int
		if err := cRows.Scan(&sid, &cnt); err != nil {
			cRows.Close()
			return err
		}
		replyCounts[sid] = max(0, cnt)
	}
	if err := errors.Join(cRows.Err(), cRows.Close()); err != nil {
		return err
	}
	for i := range entries {
		if isEntryCardKind(entries[i].Kind, withMain) {
			entries[i].ReplyCount = replyCounts[entries[i].SessionID]
		}
	}
	return nil
}

func (s *Store) loadTopicPreviews(ctx context.Context, tx *sql.Tx, entries []model.TimelineEntry, opts PageOptions) (map[string][]model.Run, error) {
	previewIDs := make([]string, 0)
	seen := make(map[string]struct{})
	for _, item := range entries {
		if isEntryCardKind(item.Kind, opts.IncludeMain) && item.ReplyCount > 0 && item.SessionID != "" {
			if _, ok := seen[item.SessionID]; !ok {
				seen[item.SessionID] = struct{}{}
				previewIDs = append(previewIDs, item.SessionID)
			}
		}
	}
	if len(previewIDs) == 0 {
		return nil, nil
	}
	previews := make(map[string][]model.Run, len(previewIDs))
	const batchPreviewQuery = `WITH ranked AS (
  SELECT r.session_id AS sid, ` + RunWithWaitingOn + ` AS run_data,
    ROW_NUMBER() OVER (PARTITION BY r.session_id ORDER BY r.position DESC) AS rn
  FROM runs r
  LEFT JOIN channel_deliveries d ON d.run_id=r.id AND d.part='answer'
  WHERE r.session_id IN (SELECT value FROM json_each(?))
    AND r.position<?
    AND r.status NOT IN ('queued','steering','steered','cancelled')
)
SELECT sid, run_data FROM ranked WHERE rn <= 5 ORDER BY sid, rn`
	pRows, err := tx.QueryContext(ctx, batchPreviewQuery, JSON(previewIDs), int64(1)<<62)
	if err != nil {
		return nil, err
	}
	for pRows.Next() {
		var sid, raw string
		if err := pRows.Scan(&sid, &raw); err != nil {
			pRows.Close()
			return nil, err
		}
		run, err := unmarshalRun(raw, opts.LazySteps)
		if err != nil {
			pRows.Close()
			return nil, err
		}
		previews[sid] = append(previews[sid], run)
	}
	if err := errors.Join(pRows.Err(), pRows.Close()); err != nil {
		return nil, err
	}
	if !opts.LazyToolOutputs && len(previews) > 0 {
		var offloaded []*model.Run
		for sid := range previews {
			preview := previews[sid]
			for i := range preview {
				if hasOffloadedToolItems(&preview[i]) {
					offloaded = append(offloaded, &preview[i])
				}
			}
		}
		if len(offloaded) > 0 {
			if err := HydrateRunToolOutputs(ctx, tx, offloaded...); err != nil {
				return nil, err
			}
		}
	}
	for sid, preview := range previews {
		s.LiveText.overlayRuns(preview)
		previews[sid] = preview
	}
	return previews, nil
}

func agentComparisonHistoryFromSQL(posCond string, peerScoped bool, hubParam, spaceParam string) string {
	return ` FROM comparisons comp JOIN chats c ON c.id=comp.chat_id WHERE c.agent_id=?1 AND ` + posCond +
		peerChatVisibilitySQL(peerScoped, hubParam, spaceParam, "comp.chat_id")
}

func resolveAgentTopicRevealPosition(ctx context.Context, tx *sql.Tx, agentID, targetID string, includeMain bool, peerScope *model.SharedScope) (int64, error) {
	kindCond := "kind='topic'"
	sessionKindCond := "s.kind='topic'"
	if includeMain {
		kindCond = "kind IN ('topic','main')"
		sessionKindCond = "s.kind IN ('topic','main')"
	}
	peerScoped := peerScope != nil
	args := []any{agentID, targetID}
	if peerScoped {
		args = append(args, peerScope.HubID, peerScope.SpaceID)
	}
	var position int64
	err := tx.QueryRowContext(ctx, `SELECT COALESCE((
  SELECT MIN(r2.position) FROM runs r2
  WHERE r2.session_id=s.id AND r2.position IS NOT NULL AND r2.status NOT IN ('steering','steered','cancelled')
),0)
FROM (
  SELECT id AS session_id FROM sessions WHERE id=?2 AND `+kindCond+`
  UNION ALL
  SELECT session_id FROM runs WHERE id=?2 AND agent_id=?1 AND position IS NOT NULL AND status NOT IN ('steering','steered','cancelled')
) target
JOIN sessions s ON s.id=target.session_id
JOIN chats c ON c.id=s.chat_id
WHERE c.agent_id=?1
  AND `+sessionKindCond+`
  AND json_extract(s.data,'$.sourceRunId') IS NULL
  AND COALESCE(json_extract(s.data,'$.comparison.chatId'),'')!=s.chat_id`+
		peerChatVisibilitySQL(peerScoped, "?3", "?4", "s.chat_id")+`
LIMIT 1`, args...).Scan(&position)
	if errors.Is(err, sql.ErrNoRows) {
		if includeMain {
			cErr := tx.QueryRowContext(ctx, `SELECT comp.position FROM comparisons comp
JOIN chats c ON c.id=comp.chat_id
WHERE c.agent_id=?1 AND comp.id=?2`+
				peerChatVisibilitySQL(peerScoped, "?3", "?4", "comp.chat_id")+`
LIMIT 1`, args...).Scan(&position)
			if errors.Is(cErr, sql.ErrNoRows) {
				return 0, nil
			}
			return position, cErr
		}
		return 0, nil
	}
	return position, err
}

func (s *Store) AgentTopicsPage(ctx context.Context, agentID string, before int64, limit int) (model.AgentTopicsView, error) {
	return s.AgentTopicsPageWithOptions(ctx, agentID, before, limit, PageOptions{})
}

// AgentTopicsPageWithOptions returns a paginated slice of Topic sessions across
// all Chats belonging to agentID, ordered ascending by root run creation position
// (globally monotonic SQLite AUTOINCREMENT sequence; preserved across in-place edits).
func (s *Store) AgentTopicsPageWithOptions(ctx context.Context, agentID string, before int64, limit int, opts PageOptions) (model.AgentTopicsView, error) {
	v := model.AgentTopicsView{
		AgentID:  agentID,
		Chats:    []model.Chat{},
		Sessions: []model.Session{},
		Entries:  []model.TimelineEntry{},
		Runs:     []model.Run{},
		Requests: []model.Request{},
	}
	tx, err := s.ReadDB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return v, err
	}
	defer tx.Rollback()

	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM agents WHERE id=?)", agentID).Scan(&exists); err != nil {
		return v, err
	}
	if !exists {
		return v, sql.ErrNoRows
	}

	peerScoped := opts.PeerScope != nil
	var peerArgs []any
	if peerScoped {
		peerArgs = []any{opts.PeerScope.HubID, opts.PeerScope.SpaceID}
	}

	var target int64
	if opts.ThroughID != "" {
		target, err = resolveAgentTopicRevealPosition(ctx, tx, agentID, opts.ThroughID, opts.IncludeMain, opts.PeerScope)
		if err != nil {
			return v, err
		}
	}

	rangeFilterSQL := agentTopicsFilterSQL(opts.IncludeMain, "r.position BETWEEN ?2 AND ?3", peerScoped, "?5", "?6")
	positionsSQL := `SELECT r.position FROM runs r JOIN sessions s ON r.session_id=s.id` + rangeFilterSQL
	if opts.IncludeMain {
		positionsSQL += ` UNION ALL SELECT comp.position` + agentComparisonHistoryFromSQL("comp.position BETWEEN ?2 AND ?3", peerScoped, "?5", "?6")
	}
	window, err := readHistoryWindow(ctx, tx, positionsSQL, agentID, before, opts.After, target, limit, peerArgs...)
	if err != nil {
		return v, err
	}
	v.HasMore, v.NextAfter = window.nextBefore != 0, window.nextAfter

	if len(window.positions) > 0 {
		exactFilterSQL := agentTopicsFilterSQL(opts.IncludeMain, "r.position IN (SELECT value FROM json_each(?2))", peerScoped, "?3", "?4")
		querySQL := `SELECT r.position, 'session', ` + RunWithWaitingOn + `, s.data
FROM runs r JOIN sessions s ON r.session_id=s.id
LEFT JOIN channel_deliveries d ON d.run_id=r.id AND d.part='answer'` + exactFilterSQL
		if opts.IncludeMain {
			querySQL += ` UNION ALL SELECT comp.position, 'comparison', comp.data, ''` + agentComparisonHistoryFromSQL("comp.position IN (SELECT value FROM json_each(?2))", peerScoped, "?3", "?4")
		}
		querySQL += ` ORDER BY 1 DESC`
		queryArgs := append([]any{agentID, JSON(window.positions)}, peerArgs...)
		rows, err := tx.QueryContext(ctx, querySQL, queryArgs...)
		if err != nil {
			return v, err
		}
		defer rows.Close()
		type rawEntry struct {
			position    int64
			entryKind   string
			runData     string
			sessionData string
		}
		raw := make([]rawEntry, 0)
		for rows.Next() {
			var item rawEntry
			if err := rows.Scan(&item.position, &item.entryKind, &item.runData, &item.sessionData); err != nil {
				return v, err
			}
			raw = append(raw, item)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return v, err
		}

		topicIDs := make([]string, 0, len(raw))
		chatIDSet := make(map[string]struct{})
		chatIDs := make([]string, 0)
		addChatID := func(cid string) {
			if cid == "" {
				return
			}
			if _, seen := chatIDSet[cid]; !seen {
				chatIDSet[cid] = struct{}{}
				chatIDs = append(chatIDs, cid)
			}
		}
		for i := len(raw) - 1; i >= 0; i-- {
			item := raw[i]
			if item.entryKind == "comparison" {
				var comparison model.Comparison
				if err := json.Unmarshal([]byte(item.runData), &comparison); err != nil {
					return v, err
				}
				v.Entries = append(v.Entries, model.TimelineEntry{
					Kind:         "comparison",
					Sequence:     item.position,
					ComparisonID: comparison.ID,
				})
				v.Comparisons = append(v.Comparisons, comparison)
				addChatID(comparison.ChatID)
				continue
			}
			run, err := unmarshalRun(item.runData, opts.LazySteps)
			if err != nil {
				return v, err
			}
			var session model.Session
			if err := json.Unmarshal([]byte(item.sessionData), &session); err != nil {
				return v, err
			}
			v.Sessions = append(v.Sessions, session)
			v.Runs = append(v.Runs, run)
			v.Entries = append(v.Entries, model.TimelineEntry{
				SessionID: session.ID,
				RunID:     run.ID,
				Kind:      session.Kind,
				Sequence:  item.position,
			})
			topicIDs = append(topicIDs, session.ID)
			addChatID(session.ChatID)
		}

		if len(chatIDs) > 0 {
			v.Chats, err = List[model.Chat](ctx, tx, "SELECT "+ChatDisplayData+" FROM chats WHERE id IN (SELECT value FROM json_each(?))", JSON(chatIDs))
			if err != nil {
				return v, err
			}
			chatTitleByID := make(map[string]string, len(v.Chats))
			for _, ch := range v.Chats {
				chatTitleByID[ch.ID] = ch.Title
			}
			for i := range v.Sessions {
				if v.Sessions[i].Kind == "main" && strings.TrimSpace(v.Sessions[i].Title) == "" {
					if title := chatTitleByID[v.Sessions[i].ChatID]; title != "" {
						v.Sessions[i].Title = title
					}
				}
			}
		}
		if err := populateTopicReplies(ctx, tx, v.Entries, topicIDs, opts.IncludeMain); err != nil {
			return v, err
		}
		if !opts.LazyToolOutputs {
			if err := HydrateRunsToolOutputs(ctx, tx, v.Runs); err != nil {
				return v, err
			}
		}
		if opts.IncludeTopicPreviews && len(topicIDs) > 0 {
			previews, err := s.loadTopicPreviews(ctx, tx, v.Entries, opts)
			if err != nil {
				return v, err
			}
			v.TopicPreviews = previews
		}
		s.LiveText.overlayRuns(v.Runs)

		mergedDelegations, err := chatDelegationsForChatsTx(ctx, tx, chatIDs)
		if err != nil {
			return v, err
		}
		mergedDelegations.Source = nil
		if len(mergedDelegations.Outgoing) > 0 || len(mergedDelegations.Sources) > 0 {
			v.Delegations = &mergedDelegations
		}
	}

	runIDs := make([]string, 0, len(v.Runs))
	for _, run := range v.Runs {
		runIDs = append(runIDs, run.ID)
	}
	reqArgs := append([]any{agentID, JSON(runIDs)}, peerArgs...)
	v.Requests, err = List[model.Request](ctx, tx, `SELECT data FROM (
  SELECT q.rowid AS rid, q.data FROM requests q
  CROSS JOIN runs r ON r.id=q.run_id
  WHERE q.status='pending' AND r.agent_id=?1`+
		peerChatVisibilitySQL(peerScoped, "?3", "?4", "q.chat_id")+`
  UNION
  SELECT q.rowid AS rid, q.data FROM requests q
  WHERE q.run_id IN (SELECT value FROM json_each(?2))
) ORDER BY rid`, reqArgs...)
	if err != nil {
		return v, err
	}

	cursor, err := s.CurrentCursorTx(ctx, tx)
	if err != nil {
		return v, err
	}
	v.Cursor = cursor.Sequence
	v.SyncCursor = &cursor
	return v, tx.Commit()
}
