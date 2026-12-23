package store

import (
	"context"
	"database/sql"
	"errors"
	"math"
)

const sessionHistoryFilter = ` WHERE r.session_id=?1 AND r.position BETWEEN ?2 AND ?3
AND r.status NOT IN ('queued','steering','steered','cancelled')`

const chatHistoryFilter = ` WHERE r.chat_id=?1 AND r.position BETWEEN ?2 AND ?3 AND r.status NOT IN ('steering','steered','cancelled')
AND COALESCE(json_extract(s.data,'$.comparison.chatId'),'')!=r.chat_id
AND ((s.kind='main' AND r.status!='queued') OR (s.kind='topic' AND json_extract(s.data,'$.sourceRunId') IS NULL AND NOT EXISTS(
  SELECT 1 FROM runs r2 WHERE r2.session_id=s.id AND r2.position IS NOT NULL AND r2.position<r.position AND r2.status NOT IN ('steering','steered','cancelled')
)))`

const comparisonHistoryFrom = ` FROM comparisons WHERE chat_id=?1 AND position BETWEEN ?2 AND ?3`

const chatHistoryPositions = `SELECT r.position FROM runs r JOIN sessions s ON r.session_id=s.id` + chatHistoryFilter +
	` UNION ALL SELECT position` + comparisonHistoryFrom

type historyWindow struct {
	first, last           int64
	nextBefore, nextAfter int64
	positions             []int64
}

func readHistoryWindow(ctx context.Context, tx *sql.Tx, positions, scope string, before, after, target int64, limit int, extraArgs ...any) (historyWindow, error) {
	var window historyWindow
	if limit < 1 || limit > 40 {
		limit = 40
	}
	low, high := int64(1), int64(math.MaxInt64)
	if before > 0 {
		high = before - 1
	}
	forward := after > 0
	order := " DESC"
	if forward {
		if after == math.MaxInt64 {
			return window, nil
		}
		low, order = after+1, " ASC"
	} else if target > 0 && target <= high {
		var newer int64
		args := append([]any{scope, target, high, min(limit, limit/2+1)}, extraArgs...)
		err := tx.QueryRowContext(ctx, positions+" ORDER BY 1 ASC LIMIT 1 OFFSET ?4", args...).Scan(&newer)
		if err == nil {
			high = newer - 1
		} else if !errors.Is(err, sql.ErrNoRows) {
			return window, err
		}
	}
	args := append([]any{scope, low, high, limit + 1}, extraArgs...)
	rows, err := tx.QueryContext(ctx, positions+" ORDER BY 1"+order+" LIMIT ?4", args...)
	if err != nil {
		return window, err
	}
	defer rows.Close()
	for count := 0; rows.Next(); count++ {
		if count == limit {
			if forward {
				window.nextAfter = window.last
			} else {
				window.nextBefore = window.first
			}
			break
		}
		var position int64
		if err := rows.Scan(&position); err != nil {
			return window, err
		}
		window.positions = append(window.positions, position)
		if count == 0 || position < window.first {
			window.first = position
		}
		window.last = max(window.last, position)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil || window.first == 0 {
		return window, err
	}
	if forward || (target > 0 && high < math.MaxInt64) {
		var more bool
		if forward {
			low, high = 1, window.first-1
		} else {
			low, high = high+1, math.MaxInt64
		}
		existsArgs := append([]any{scope, low, high, 1}, extraArgs...)
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS("+positions+" LIMIT ?4)", existsArgs...).Scan(&more); err != nil {
			return window, err
		}
		if more && forward {
			window.nextBefore = window.first
		} else if more {
			window.nextAfter = window.last
		}
	}
	return window, nil
}
