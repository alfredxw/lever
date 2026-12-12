package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"lever/internal/model"
)

const (
	InlineToolBytes          = 1024
	toolOutputsExtractedFlag = "tool_outputs_extracted"
	storedToolReference      = `item.value->>'$.kind'='tool' AND coalesce(item.value->>'$.text','')=''
AND json_array_length(item.value,'$.detailIds')=1 AND item.value->>'$.detailIds[0]'=item.value->>'$.id'`
)

func canOffloadRunTools(run *model.Run) bool {
	toolIDs := make(map[string]bool)
	for _, item := range run.Items {
		// Historical citation markers resolve against inline tool output.
		if item.Kind == "text" && len(item.Citations) == 0 && strings.ContainsRune(item.Text, '\ue200') {
			return false
		}
		if item.Kind == "tool" && item.ID != "" {
			if toolIDs[item.ID] {
				return false
			}
			toolIDs[item.ID] = true
		}
	}
	return true
}

func isTerminalRunStatus(status string) bool {
	switch status {
	case "completed", "failed", "interrupted":
		return true
	default:
		return false
	}
}

func hasOffloadedToolItems(run *model.Run) bool {
	for i := range run.Items {
		if isToolReference(&run.Items[i]) {
			return true
		}
	}
	return false
}

func isToolReference(item *model.Item) bool {
	return item.Kind == "tool" && item.ID != "" && item.Text == "" && len(item.DetailIDs) == 1 && item.DetailIDs[0] == item.ID
}

func removeReplacedToolOutputs(tx *sql.Tx, previous, stored *model.Run) error {
	if !hasOffloadedToolItems(previous) {
		return nil
	}
	kept := make(map[string]bool)
	for i := range stored.Items {
		if item := &stored.Items[i]; isToolReference(item) {
			kept[item.ID] = true
		}
	}
	for i := range previous.Items {
		if item := &previous.Items[i]; isToolReference(item) && !kept[item.ID] {
			if _, err := tx.Exec("DELETE FROM run_tool_outputs WHERE run_id=? AND item_id=?", stored.ID, item.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// offloadRunToolOutputs moves finished tool outputs exceeding InlineToolBytes
// into run_tool_outputs so runs.data stays compact for timeline and overview reads.
func offloadRunToolOutputs(tx *sql.Tx, run *model.Run) error {
	if len(run.Items) == 0 {
		return nil
	}
	if !canOffloadRunTools(run) {
		return HydrateRunToolOutputs(context.Background(), tx, run)
	}
	terminal := isTerminalRunStatus(run.Status)
	cloned := false
	for i := range run.Items {
		item := &run.Items[i]
		if item.Kind == "tool" && item.ID != "" && len(item.Text) > InlineToolBytes && (terminal || item.Status != "running") {
			if !cloned {
				run.Items = slices.Clone(run.Items)
				item = &run.Items[i]
				cloned = true
			}
			if _, err := tx.Exec(
				`INSERT INTO run_tool_outputs(run_id,item_id,text) VALUES(?,?,?)
				ON CONFLICT(run_id,item_id) DO UPDATE SET text=excluded.text WHERE run_tool_outputs.text<>excluded.text`,
				run.ID, item.ID, item.Text,
			); err != nil {
				return err
			}
			item.DetailIDs = []string{item.ID}
			item.Text = ""
		}
	}
	return nil
}

// HydrateRunToolOutputs restores offloaded tool text for callers that require
// full inline Run items. Runs with no offloaded items incur zero SQL queries.
func HydrateRunToolOutputs(ctx context.Context, q Queryer, runs ...*model.Run) error {
	var ids []string
	seen := make(map[string]bool)
	for _, run := range runs {
		if run == nil || !hasOffloadedToolItems(run) || seen[run.ID] {
			continue
		}
		seen[run.ID] = true
		ids = append(ids, run.ID)
	}
	if len(ids) == 0 {
		return nil
	}
	type key struct{ runID, itemID string }
	outputs := make(map[key]string)
	if len(ids) == 1 {
		rows, err := q.QueryContext(ctx, "SELECT item_id, text FROM run_tool_outputs WHERE run_id=?", ids[0])
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var itemID, text string
			if err := rows.Scan(&itemID, &text); err != nil {
				return err
			}
			outputs[key{ids[0], itemID}] = text
		}
		if err := rows.Err(); err != nil {
			return err
		}
	} else {
		rows, err := q.QueryContext(ctx, "SELECT run_id, item_id, text FROM run_tool_outputs WHERE run_id IN (SELECT value FROM json_each(?))", JSON(ids))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var runID, itemID, text string
			if err := rows.Scan(&runID, &itemID, &text); err != nil {
				return err
			}
			outputs[key{runID, itemID}] = text
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	for _, run := range runs {
		if run == nil || !seen[run.ID] {
			continue
		}
		cloned := false
		for i := range run.Items {
			item := &run.Items[i]
			if isToolReference(item) {
				if text, ok := outputs[key{run.ID, item.ID}]; ok {
					if !cloned {
						run.Items = slices.Clone(run.Items)
						item = &run.Items[i]
						cloned = true
					}
					item.Text = text
					item.DetailIDs = nil
				}
			}
		}
	}
	return nil
}

// HydrateRunsToolOutputs restores offloaded tool text across a slice of Runs.
func HydrateRunsToolOutputs(ctx context.Context, q Queryer, runs []model.Run) error {
	if len(runs) == 0 {
		return nil
	}
	var ptrs []*model.Run
	for i := range runs {
		if hasOffloadedToolItems(&runs[i]) {
			ptrs = append(ptrs, &runs[i])
		}
	}
	if len(ptrs) == 0 {
		return nil
	}
	return HydrateRunToolOutputs(ctx, q, ptrs...)
}

// LookupRunToolOutput follows the current item, never an obsolete side-table row.
func (s *Store) LookupRunToolOutput(ctx context.Context, runID, itemID string) (string, error) {
	var text string
	err := s.ReadDB().QueryRowContext(ctx, `SELECT CASE WHEN `+storedToolReference+`
  THEN (SELECT text FROM run_tool_outputs WHERE run_id=r.id AND item_id=?2)
  ELSE coalesce(item.value->>'$.text','') END
FROM runs r, json_each(r.data,'$.items') item
WHERE r.id=?1 AND item.value->>'$.id'=?2 AND item.value->>'$.kind'='tool' LIMIT 1`, runID, itemID).Scan(&text)
	return text, err
}

func (s *Store) extractToolOutputs() error {
	return s.Write(context.Background(), func(tx *sql.Tx) error {
		return extractToolOutputsTx(context.Background(), tx)
	})
}

func extractToolOutputsTx(ctx context.Context, tx *sql.Tx) error {
	var done string
	err := tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", toolOutputsExtractedFlag).Scan(&done)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if done == "2" {
		return nil
	}
	if done == "1" {
		return finishToolExtractionTx(ctx, tx)
	}
	rows, err := tx.QueryContext(ctx, "SELECT id FROM runs WHERE length(data) > ?", InlineToolBytes)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, id := range ids {
		run, err := Get[model.Run](ctx, tx, "SELECT data FROM runs WHERE id=?", id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if len(run.Items) == 0 {
			continue
		}
		origPtr := &run.Items[0]
		if err := offloadRunToolOutputs(tx, &run); err != nil {
			return err
		}
		if len(run.Items) > 0 && &run.Items[0] != origPtr {
			if _, err := tx.ExecContext(ctx, "UPDATE runs SET data=? WHERE id=?", JSON(run), run.ID); err != nil {
				return err
			}
		}
	}
	return finishToolExtractionTx(ctx, tx)
}

func finishToolExtractionTx(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM run_tool_outputs WHERE (run_id,item_id) IN (
SELECT run_id,item_id FROM run_tool_outputs EXCEPT
SELECT r.id,item.value->>'$.id' FROM (SELECT DISTINCT run_id FROM run_tool_outputs) AS owner
JOIN runs r ON r.id=owner.run_id, json_each(r.data,'$.items') AS item WHERE `+storedToolReference+" )"); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES(?,'2') ON CONFLICT(key) DO UPDATE SET value=excluded.value", toolOutputsExtractedFlag)
	return err
}
