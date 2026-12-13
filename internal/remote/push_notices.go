package remote

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"lever/internal/model"
	p "lever/internal/remoteproto"
)

const maxPushNoticeBatch = 64

// collectPushNoticesSince scans the Host's append-only events log after sinceSeq
// and builds lightweight, privacy-filtered PushNoticeEvent notifications for
// chats visible in (hubID, spaceID) via peer_chats.
//
// Cold start (sinceSeq <= 0) never floods historical events; it returns
// (nil, latestSeq, nil) so the caller records the current watermark.
// If the bounded 2000-row events window wrapped while offline, it falls back
// to currently pending requests plus recent terminal runs (last 2 minutes).
func collectPushNoticesSince(ctx context.Context, db *sql.DB, hubID, spaceID string, sinceSeq int64) ([]p.PushNoticeEvent, int64, error) {
	var minSeq, maxSeq int64
	if err := db.QueryRowContext(ctx, "SELECT coalesce(min(sequence),0), coalesce(max(sequence),0) FROM events").Scan(&minSeq, &maxSeq); err != nil {
		return nil, sinceSeq, err
	}
	if maxSeq == 0 {
		return nil, 0, nil
	}
	if sinceSeq < 0 {
		return nil, maxSeq, nil
	}
	if sinceSeq >= maxSeq {
		return nil, sinceSeq, nil
	}

	seen := map[string]bool{}
	var out []p.PushNoticeEvent
	add := func(ev p.PushNoticeEvent) bool {
		if ev.EventID == "" || seen[ev.EventID] {
			return false
		}
		if len(out) >= maxPushNoticeBatch {
			return false
		}
		seen[ev.EventID] = true
		out = append(out, ev)
		return true
	}

	// Event log window wrapped while disconnected: fall back to current pending
	// requests + recent (<=2m) terminal runs so nothing urgent is dropped.
	if minSeq > 0 && sinceSeq < minSeq-1 {
		reqRows, err := db.QueryContext(ctx, `SELECT q.id FROM requests q
			JOIN peer_chats v ON v.chat_id=q.chat_id AND v.hub=? AND v.space=?
			WHERE q.status='pending' ORDER BY q.rowid DESC LIMIT 32`, hubID, spaceID)
		if err != nil {
			return nil, sinceSeq, err
		}
		var reqIDs []string
		for reqRows.Next() {
			var id string
			if reqRows.Scan(&id) == nil && id != "" {
				reqIDs = append(reqIDs, id)
			}
		}
		reqRows.Close()
		for _, id := range reqIDs {
			if ev, ok := buildRequestPushNotice(ctx, db, hubID, spaceID, id); ok {
				add(ev)
			}
		}

		cutoff := time.Now().UTC().Add(-2 * time.Minute).Format(time.RFC3339)
		runRows, err := db.QueryContext(ctx, `SELECT r.id FROM runs r
			JOIN peer_chats v ON v.chat_id=r.chat_id AND v.hub=? AND v.space=?
			WHERE coalesce(json_extract(r.data,'$.superseded'),0)=0
			  AND ((r.status IN ('completed','failed','interrupted') AND coalesce(json_extract(r.data,'$.finishedAt'),'') >= ?)
			    OR (r.status='paused' AND coalesce(json_extract(r.data,'$.guardrail.triggeredAt'),'') >= ?))
			ORDER BY r.sequence DESC LIMIT 32`, hubID, spaceID, cutoff, cutoff)
		if err != nil {
			return nil, sinceSeq, err
		}
		var runIDs []string
		for runRows.Next() {
			var id string
			if runRows.Scan(&id) == nil && id != "" {
				runIDs = append(runIDs, id)
			}
		}
		runRows.Close()
		for _, id := range runIDs {
			if ev, ok := buildRunPushNotice(ctx, db, hubID, spaceID, id); ok {
				add(ev)
			}
		}
		return out, maxSeq, nil
	}

	nextSeq := sinceSeq
	for nextSeq < maxSeq && len(out) < maxPushNoticeBatch {
		rows, err := db.QueryContext(ctx, "SELECT sequence, data FROM events WHERE sequence > ? ORDER BY sequence ASC LIMIT 200", nextSeq)
		if err != nil {
			return nil, sinceSeq, err
		}
		type rawRow struct {
			seq  int64
			data string
		}
		var batch []rawRow
		for rows.Next() {
			var r rawRow
			if err := rows.Scan(&r.seq, &r.data); err != nil {
				rows.Close()
				return nil, sinceSeq, err
			}
			batch = append(batch, r)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, sinceSeq, err
		}
		rows.Close()
		if len(batch) == 0 {
			break
		}

		hitBatchLimit := false
		for _, row := range batch {
			var ev model.Event
			if json.Unmarshal([]byte(row.data), &ev) != nil {
				nextSeq = row.seq
				continue
			}
			var notice p.PushNoticeEvent
			var ok bool
			switch ev.Type {
			case "request":
				if ev.RequestID != "" {
					notice, ok = buildRequestPushNotice(ctx, db, hubID, spaceID, ev.RequestID)
				}
			case "run":
				if ev.RunID != "" {
					notice, ok = buildRunPushNotice(ctx, db, hubID, spaceID, ev.RunID)
				}
			case "script-notification":
				notice, ok = buildScriptNoticePushEvent(ctx, db, hubID, spaceID, ev)
			}
			if ok && !seen[notice.EventID] {
				if len(out) >= maxPushNoticeBatch {
					// Stop before advancing nextSeq past this row so the next batch
					// resumes cleanly without losing any notice.
					hitBatchLimit = true
					break
				}
				add(notice)
			}
			nextSeq = row.seq
		}
		if hitBatchLimit || len(out) > 0 {
			break
		}
	}
	return out, nextSeq, nil
}

func buildRequestPushNotice(ctx context.Context, db *sql.DB, hubID, spaceID, requestID string) (p.PushNoticeEvent, bool) {
	var chatID, sessionID, runID, reqKind, reqData string
	err := db.QueryRowContext(ctx, `SELECT q.chat_id, coalesce(json_extract(q.data,'$.sessionId'),''), q.run_id, coalesce(json_extract(q.data,'$.kind'),''), q.data
		FROM requests q JOIN peer_chats v ON v.chat_id=q.chat_id AND v.hub=? AND v.space=?
		WHERE q.id=? AND q.status='pending'`, hubID, spaceID, requestID).Scan(&chatID, &sessionID, &runID, &reqKind, &reqData)
	if err != nil {
		return p.PushNoticeEvent{}, false
	}
	notice := p.PushNoticeEvent{
		EventID:   "req:" + requestID,
		Kind:      "request",
		SubKind:   "approval",
		RequestID: requestID,
		RunID:     runID,
		CreatedAt: time.Now().Unix(),
	}
	if reqKind == "question" {
		notice.SubKind = "question"
	} else {
		var req struct {
			AllowOnce *struct {
				OptionID string `json:"optionId"`
			} `json:"allowOnce"`
			Options []struct {
				ID    string `json:"id"`
				Allow *bool  `json:"allow"`
			} `json:"options"`
		}
		if json.Unmarshal([]byte(reqData), &req) == nil {
			if req.AllowOnce != nil && req.AllowOnce.OptionID != "" {
				notice.AllowOptionID = req.AllowOnce.OptionID
			}
			for _, opt := range req.Options {
				if opt.ID == "" || opt.Allow == nil {
					continue
				}
				if *opt.Allow && notice.AllowOptionID == "" {
					notice.AllowOptionID = opt.ID
				} else if !*opt.Allow && notice.DenyOptionID == "" {
					notice.DenyOptionID = opt.ID
				}
			}
		}
	}
	enrichPushNoticeMeta(ctx, db, chatID, sessionID, &notice)
	return notice, true
}

func buildRunPushNotice(ctx context.Context, db *sql.DB, hubID, spaceID, runID string) (p.PushNoticeEvent, bool) {
	var chatID, sessionID, status, guardrailKind, autoRetryAt string
	var quiet, quietFailure, customNotified, superseded int
	var unreadSeq, readSeq int64
	err := db.QueryRowContext(ctx, `SELECT r.chat_id, r.session_id, r.status,
		coalesce(json_extract(r.data,'$.quiet'),0),
		coalesce(json_extract(r.data,'$.quietFailure'),0),
		coalesce(json_extract(r.data,'$.customNotified'),0),
		coalesce(json_extract(r.data,'$.superseded'),0),
		coalesce(json_extract(r.data,'$.guardrail.kind'),''),
		coalesce(json_extract(r.data,'$.autoRetryAt'),''),
		coalesce(json_extract(r.data,'$.unreadSequence'),0),
		coalesce(json_extract(s.activity,'$.readSequence'),0)
		FROM runs r
		JOIN peer_chats v ON v.chat_id=r.chat_id AND v.hub=? AND v.space=?
		LEFT JOIN sessions s ON s.id=r.session_id
		WHERE r.id=?`, hubID, spaceID, runID).Scan(
		&chatID, &sessionID, &status, &quiet, &quietFailure, &customNotified, &superseded,
		&guardrailKind, &autoRetryAt, &unreadSeq, &readSeq)
	if err != nil || superseded != 0 {
		return p.PushNoticeEvent{}, false
	}
	if unreadSeq > 0 && readSeq >= unreadSeq {
		return p.PushNoticeEvent{}, false
	}
	var kind, subKind string
	switch status {
	case "completed":
		if quiet != 0 || customNotified != 0 {
			return p.PushNoticeEvent{}, false
		}
		kind, subKind = "result", "completed"
	case "paused":
		if guardrailKind == "" {
			return p.PushNoticeEvent{}, false
		}
		kind, subKind = "failure", "guardrail_loop_paused"
	case "failed":
		if quiet != 0 && quietFailure != 0 {
			return p.PushNoticeEvent{}, false
		}
		if guardrailKind == "stall" && autoRetryAt != "" {
			return p.PushNoticeEvent{}, false
		}
		kind = "failure"
		switch guardrailKind {
		case "loop":
			subKind = "guardrail_loop_stopped"
		case "stall":
			subKind = "guardrail_stall"
		default:
			subKind = "failed"
		}
	case "interrupted":
		if quiet != 0 {
			return p.PushNoticeEvent{}, false
		}
		kind, subKind = "failure", "interrupted"
	default:
		return p.PushNoticeEvent{}, false
	}
	notice := p.PushNoticeEvent{
		EventID:   "run:" + runID + ":" + status,
		Kind:      kind,
		SubKind:   subKind,
		RunID:     runID,
		CreatedAt: time.Now().Unix(),
	}
	enrichPushNoticeMeta(ctx, db, chatID, sessionID, &notice)
	return notice, true
}

func buildScriptNoticePushEvent(ctx context.Context, db *sql.DB, hubID, spaceID string, ev model.Event) (p.PushNoticeEvent, bool) {
	if ev.ScriptNotification == nil || ev.ScriptNotification.ID == "" || ev.ChatID == "" {
		return p.PushNoticeEvent{}, false
	}
	var visible bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM peer_chats WHERE hub=? AND space=? AND chat_id=?)", hubID, spaceID, ev.ChatID).Scan(&visible); err != nil || !visible {
		return p.PushNoticeEvent{}, false
	}
	kind := "result"
	if ev.ScriptNotification.Severity == "error" {
		kind = "failure"
	}
	summary := strings.TrimSpace(ev.ScriptNotification.Title)
	if body := strings.TrimSpace(ev.ScriptNotification.Body); body != "" {
		if summary != "" {
			summary += " · " + body
		} else {
			summary = body
		}
	}
	notice := p.PushNoticeEvent{
		EventID:   "notice:" + ev.ScriptNotification.ID,
		Kind:      kind,
		SubKind:   "script_notice",
		RunID:     ev.RunID,
		Title:     clipPushRunes(summary, 140),
		CreatedAt: time.Now().Unix(),
	}
	enrichPushNoticeMeta(ctx, db, ev.ChatID, ev.SessionID, &notice)
	return notice, true
}

func enrichPushNoticeMeta(ctx context.Context, db *sql.DB, chatID, sessionID string, out *p.PushNoticeEvent) {
	out.ChatID = chatID
	var agentID, chatTitle, sessKind, sessTitle, agentName string
	_ = db.QueryRowContext(ctx, "SELECT agent_id, coalesce(json_extract(data,'$.title'),'') FROM chats WHERE id=?", chatID).Scan(&agentID, &chatTitle)
	if sessionID != "" {
		_ = db.QueryRowContext(ctx, "SELECT kind, coalesce(json_extract(data,'$.title'),'') FROM sessions WHERE id=?", sessionID).Scan(&sessKind, &sessTitle)
		if sessKind == "topic" {
			out.SessionID = sessionID
		}
	}
	if sessTitle == "" {
		sessTitle = chatTitle
	}
	if agentID != "" {
		_ = db.QueryRowContext(ctx, "SELECT coalesce(json_extract(data,'$.name'),'') FROM agents WHERE id=?", agentID).Scan(&agentName)
	}
	out.AgentID = agentID
	out.AgentName = clipPushRunes(agentName, 32)
	out.SessionTitle = clipPushRunes(sessTitle, 48)
}
