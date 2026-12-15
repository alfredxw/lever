package remote

import (
	"context"
	"database/sql"
	"sort"
	"time"

	p "lever/internal/remoteproto"
)

func parseISOUnix(raw string) int64 {
	if raw == "" {
		return 0
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil && t.Unix() > 0 {
		return t.Unix()
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil && t.Unix() > 0 {
		return t.Unix()
	}
	return 0
}

// liveRunsSnapshot returns the authoritative set of active runs plus recently
// finished terminal runs (within 120s) visible to the given (hub, space) scope.
// No titles, prompts, or chat content leave the Host.
func liveRunsSnapshot(ctx context.Context, db *sql.DB, hubID, spaceID string) ([]p.LiveRunItem, error) {
	now := time.Now().UTC()
	nowUnix := now.Unix()
	cutoffISO := now.Add(-150 * time.Second).Format(time.RFC3339)

	rows, err := db.QueryContext(ctx, `SELECT r.id, r.session_id, r.status,
		coalesce(json_extract(r.data,'$.createdAt'),''),
		coalesce(json_extract(r.data,'$.startedAt'),''),
		coalesce(json_extract(r.data,'$.finishedAt'),''),
		(SELECT count(*) FROM requests q WHERE q.run_id=r.id AND q.status='pending')
		FROM runs r
		JOIN peer_chats v ON v.chat_id=r.chat_id AND v.hub=?1 AND v.space=?2
		WHERE coalesce(json_extract(r.data,'$.superseded'),0)=0
		AND (
			r.status IN ('starting','running','waiting_user','cancelling')
			OR (r.status='paused' AND NOT EXISTS(
				SELECT 1 FROM sessions s WHERE s.id=r.session_id
				  AND NOT (coalesce(json_extract(s.activity,'$.pinnedAt'),0) > 0)
				  AND coalesce(json_extract(s.activity,'$.clearedSequence'),0) > 0
				  AND coalesce(json_extract(s.activity,'$.clearedSequence'),0) >= coalesce(json_extract(s.activity,'$.unreadSequence'),0)
			))
			OR (r.status IN ('completed','failed','interrupted','cancelled')
			    AND coalesce(json_extract(r.data,'$.finishedAt'),'') >= ?3)
		)
		ORDER BY r.sequence DESC
		LIMIT 64`, hubID, spaceID, cutoffISO)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []p.LiveRunItem
	for rows.Next() {
		var id, sessionID, status, createdAt, startedAt, finishedAt string
		var pending int
		if err = rows.Scan(&id, &sessionID, &status, &createdAt, &startedAt, &finishedAt, &pending); err != nil {
			return nil, err
		}
		startUnix := parseISOUnix(startedAt)
		if startUnix == 0 {
			startUnix = parseISOUnix(createdAt)
		}
		var phase string
		var finUnix int64
		switch status {
		case "starting", "running", "cancelling":
			if pending > 0 {
				phase = "waitingUser"
			} else {
				phase = "running"
			}
		case "waiting_user", "paused":
			phase = "waitingUser"
			if pending < 1 {
				pending = 1
			}
		case "completed":
			finUnix = parseISOUnix(finishedAt)
			if finUnix == 0 || nowUnix-finUnix > 120 {
				continue
			}
			phase = "completed"
			pending = 0
		case "failed", "interrupted", "cancelled":
			finUnix = parseISOUnix(finishedAt)
			if finUnix == 0 || nowUnix-finUnix > 120 {
				continue
			}
			phase = "failed"
			pending = 0
		default:
			continue
		}
		items = append(items, p.LiveRunItem{
			RunID:      id,
			SessionID:  sessionID,
			Phase:      phase,
			Pending:    pending,
			StartedAt:  startUnix,
			FinishedAt: finUnix,
		})
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].RunID < items[j].RunID
	})
	return items, nil
}
