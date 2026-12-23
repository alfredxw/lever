package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"lever/internal/model"
)

func runSummaryExcerpt(raw string, maxRunes int) string {
	var partial struct {
		Error string            `json:"error"`
		Items []json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal([]byte(raw), &partial); err != nil {
		return ""
	}
	var parts []string
	for _, rawItem := range partial.Items {
		if !bytes.Contains(rawItem, []byte(`"text"`)) {
			continue
		}
		var item struct {
			Kind string `json:"kind"`
			Text string `json:"text"`
		}
		if json.Unmarshal(rawItem, &item) == nil && item.Kind == "text" {
			if trimmed := strings.TrimSpace(item.Text); trimmed != "" {
				parts = append(parts, trimmed)
			}
		}
	}
	text := strings.TrimSpace(strings.Join(parts, "\n"))
	if text == "" {
		text = strings.TrimSpace(partial.Error)
	}
	if text == "" {
		return ""
	}
	collapsed := strings.Join(strings.Fields(text), " ")
	runes := []rune(collapsed)
	if len(runes) > maxRunes {
		return string(runes[:maxRunes-1]) + "…"
	}
	return collapsed
}

func (s *Store) ChatDelegations(ctx context.Context, chatID string) (model.ChatDelegations, error) {
	tx, err := s.ReadDB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return model.ChatDelegations{Outgoing: map[string][]model.DelegatedRun{}}, err
	}
	defer tx.Rollback()
	view, err := s.ChatDelegationsTx(ctx, tx, chatID)
	if err != nil {
		return view, err
	}
	return view, tx.Commit()
}

func (s *Store) ChatDelegationsTx(ctx context.Context, tx *sql.Tx, chatID string) (model.ChatDelegations, error) {
	return chatDelegationsTx(ctx, tx, chatID)
}

func chatDelegationsTx(ctx context.Context, tx *sql.Tx, chatID string) (model.ChatDelegations, error) {
	return chatDelegationsForChatsTx(ctx, tx, []string{chatID})
}

func chatDelegationsForChatsTx(ctx context.Context, tx *sql.Tx, chatIDs []string) (model.ChatDelegations, error) {
	view := model.ChatDelegations{Outgoing: map[string][]model.DelegatedRun{}}
	if len(chatIDs) == 0 {
		return view, nil
	}
	chatPred := "=?"
	var chatArg any = chatIDs[0]
	if len(chatIDs) > 1 {
		chatPred = " IN (SELECT value FROM json_each(?))"
		chatArg = JSON(chatIDs)
	}

	// Collect delegated runs recorded in delegation_runs (multi-turn aware) and
	// fall back to legacy delegations rows created before delegation_runs existed.
	rows, err := tx.QueryContext(ctx, `SELECT parent_run_id, parent_session_id, delegation_id, run_id, session_id, chat_id, agent_id, agent_name, is_topic, title, status,
  turn, turns, provider, model, workspace, working_copy_name, subagent, receipt_completed_at, run_data
FROM (
  SELECT dr.parent_run_id AS parent_run_id,
    dr.parent_session_id AS parent_session_id,
    dr.delegation_id AS delegation_id,
    child.id AS run_id,
    child.session_id AS session_id,
    child.chat_id AS chat_id,
    child.agent_id AS agent_id,
    COALESCE(json_extract(ca.data,'$.name'),'') AS agent_name,
    COALESCE(cs.kind,'')='topic' AS is_topic,
    COALESCE(NULLIF(json_extract(cs.data,'$.title'),''), json_extract(chat.data,'$.title')) AS title,
    child.status AS status,
    dr.turn AS turn,
    (SELECT COUNT(*) FROM delegation_runs x WHERE x.delegation_id=dr.delegation_id) AS turns,
    COALESCE(json_extract(child.data,'$.selection.provider'),'') AS provider,
    COALESCE(json_extract(child.data,'$.selection.model'),'') AS model,
    COALESCE(json_extract(d.data,'$.workspace'),'') AS workspace,
    COALESCE(json_extract(cs.data,'$.workingCopyName'),'') AS working_copy_name,
    COALESCE(json_extract(cs.data,'$.subagent'),0) AS subagent,
    CASE WHEN wake.status='completed' AND child.status NOT IN ('running','waiting_user','starting','queued','cancelling','unknown')
      THEN COALESCE(NULLIF(json_extract(wake.data,'$.finishedAt'),''), COALESCE(json_extract(wake.data,'$.createdAt'),''))
      ELSE '' END AS receipt_completed_at,
    child.data AS run_data,
    child.position AS sort_pos,
    dr.created_at AS sort_at
  FROM runs parent
  JOIN delegation_runs dr ON dr.parent_run_id=parent.id
  JOIN delegations d ON d.id=dr.delegation_id
  JOIN runs child ON child.id=dr.child_run_id
  JOIN chats chat ON chat.id=child.chat_id
  LEFT JOIN runs wake ON wake.id=dr.wake_run_id
  LEFT JOIN agents ca ON ca.id=child.agent_id
  LEFT JOIN sessions cs ON cs.id=child.session_id
  WHERE parent.chat_id`+chatPred+`
  UNION ALL
  SELECT d.parent_run_id AS parent_run_id,
    COALESCE(NULLIF(json_extract(d.data,'$.parentSessionId'),''), parent.session_id) AS parent_session_id,
    d.id AS delegation_id,
    child.id AS run_id,
    child.session_id AS session_id,
    child.chat_id AS chat_id,
    child.agent_id AS agent_id,
    COALESCE(json_extract(ca.data,'$.name'),'') AS agent_name,
    COALESCE(cs.kind,'')='topic' AS is_topic,
    COALESCE(NULLIF(json_extract(cs.data,'$.title'),''), json_extract(chat.data,'$.title')) AS title,
    child.status AS status,
    1 AS turn,
    1 AS turns,
    COALESCE(json_extract(child.data,'$.selection.provider'),'') AS provider,
    COALESCE(json_extract(child.data,'$.selection.model'),'') AS model,
    COALESCE(json_extract(d.data,'$.workspace'),'') AS workspace,
    COALESCE(json_extract(cs.data,'$.workingCopyName'),'') AS working_copy_name,
    COALESCE(json_extract(cs.data,'$.subagent'),0) AS subagent,
    '' AS receipt_completed_at,
    child.data AS run_data,
    child.position AS sort_pos,
    COALESCE(json_extract(child.data,'$.createdAt'),'') AS sort_at
  FROM runs parent
  JOIN delegations d ON d.parent_run_id=parent.id
  JOIN runs child ON child.command_id=?||d.id AND child.chat_id=json_extract(d.data,'$.chatId')
  JOIN chats chat ON chat.id=child.chat_id
  LEFT JOIN agents ca ON ca.id=child.agent_id
  LEFT JOIN sessions cs ON cs.id=child.session_id
  WHERE parent.chat_id`+chatPred+`
    AND NOT EXISTS(SELECT 1 FROM delegation_runs dr WHERE dr.child_run_id=child.id)
) ORDER BY sort_pos, sort_at`, chatArg, model.DelegationCommandPrefix, chatArg)
	if err != nil {
		return view, err
	}
	defer rows.Close()
	for rows.Next() {
		var parentID, rawRun string
		var child model.DelegatedRun
		if err := rows.Scan(
			&parentID, &child.ParentSessionID, &child.DelegationID, &child.RunID, &child.SessionID, &child.ChatID,
			&child.AgentID, &child.AgentName, &child.Topic, &child.Title, &child.Status, &child.Turn, &child.Turns,
			&child.Provider, &child.Model, &child.Workspace, &child.WorkingCopyName, &child.Subagent, &child.ReceiptCompletedAt, &rawRun,
		); err != nil {
			return view, err
		}
		child.Summary = runSummaryExcerpt(rawRun, 180)
		view.Outgoing[parentID] = append(view.Outgoing[parentID], child)
	}
	if err := rows.Err(); err != nil {
		return view, err
	}
	if err := rows.Close(); err != nil {
		return view, err
	}

	remoteRows, err := tx.QueryContext(ctx, `SELECT dr.parent_run_id, dr.parent_session_id, dr.delegation_id, dr.id, dr.run_id, dr.session_id, dr.chat_id,
  dr.hub_id, dr.space_id, dr.device_id, dr.device_name, dr.agent_id, dr.agent_name, dr.title, dr.status,
  dr.turn, (SELECT COUNT(*) FROM remote_delegation_runs x WHERE x.delegation_id=dr.delegation_id) AS turns,
  dr.provider, dr.model, dr.working_copy_name, dr.summary, dr.error, dr.requests,
  CASE WHEN wake.status='completed' AND dr.status NOT IN ('running','waiting_user','starting','queued','cancelling','unknown')
    THEN COALESCE(NULLIF(json_extract(wake.data,'$.finishedAt'),''), COALESCE(json_extract(wake.data,'$.createdAt'),''))
    ELSE '' END
FROM runs parent
JOIN remote_delegation_runs dr ON dr.parent_run_id=parent.id
LEFT JOIN runs wake ON wake.id=dr.wake_run_id
WHERE parent.chat_id`+chatPred+`
ORDER BY dr.created_at, dr.turn`, chatArg)
	if err != nil {
		return view, err
	}
	defer remoteRows.Close()
	for remoteRows.Next() {
		var parentID, errText, rawReqs string
		var child model.DelegatedRun
		child.Workspace = "agent"
		if err := remoteRows.Scan(
			&parentID, &child.ParentSessionID, &child.DelegationID, &child.RemoteRowID, &child.RunID, &child.SessionID, &child.ChatID,
			&child.HubID, &child.SpaceID, &child.DeviceID, &child.DeviceName, &child.AgentID, &child.AgentName,
			&child.Title, &child.Status, &child.Turn, &child.Turns,
			&child.Provider, &child.Model, &child.WorkingCopyName, &child.Summary, &errText, &rawReqs, &child.ReceiptCompletedAt,
		); err != nil {
			return view, err
		}
		if child.Summary == "" && errText != "" {
			child.Summary = errText
		}
		if rawReqs != "" && rawReqs != "[]" {
			_ = json.Unmarshal([]byte(rawReqs), &child.RemoteRequests)
		}
		view.Outgoing[parentID] = append(view.Outgoing[parentID], child)
	}
	if err := remoteRows.Err(); err != nil {
		return view, err
	}
	if err := remoteRows.Close(); err != nil {
		return view, err
	}

	sources := map[string]model.DelegationTarget{}
	localSourceRows, err := tx.QueryContext(ctx, `SELECT child.id, child.kind, parent.id, parent.session_id, parent.chat_id,
  parent.agent_id, COALESCE(json_extract(pa.data,'$.name'),''), json_extract(chat.data,'$.title'), owner.kind='topic'
FROM sessions child
JOIN runs parent ON parent.id=json_extract(child.data,'$.parentRunId')
JOIN chats chat ON chat.id=parent.chat_id
JOIN sessions owner ON owner.id=parent.session_id
LEFT JOIN agents pa ON pa.id=parent.agent_id
WHERE child.chat_id`+chatPred, chatArg)
	if err != nil {
		return view, err
	}
	defer localSourceRows.Close()
	for localSourceRows.Next() {
		var childID, childKind string
		var source model.DelegationTarget
		if err := localSourceRows.Scan(&childID, &childKind, &source.RunID, &source.SessionID, &source.ChatID, &source.AgentID, &source.AgentName, &source.Title, &source.Topic); err != nil {
			return view, err
		}
		sources[childID] = source
		if len(chatIDs) == 1 && childKind == "main" {
			copied := source
			view.Source = &copied
		}
	}
	if err := localSourceRows.Err(); err != nil {
		return view, err
	}
	if err := localSourceRows.Close(); err != nil {
		return view, err
	}

	remoteSourceRows, err := tx.QueryContext(ctx, `SELECT id, kind, json_extract(data,'$.delegatedFrom')
FROM sessions
WHERE chat_id`+chatPred+` AND json_type(data,'$.delegatedFrom')='object'`, chatArg)
	if err != nil {
		return view, err
	}
	defer remoteSourceRows.Close()
	for remoteSourceRows.Next() {
		var childID, childKind, rawFrom string
		if err := remoteSourceRows.Scan(&childID, &childKind, &rawFrom); err != nil {
			return view, err
		}
		var from model.RemoteDelegationSource
		if json.Unmarshal([]byte(rawFrom), &from) == nil && from.DeviceID != "" {
			target := model.DelegationTarget{
				RunLocation: model.RunLocation{
					RunID:     from.RunID,
					SessionID: from.SessionID,
					ChatID:    from.ChatID,
				},
				HubID:      from.HubID,
				SpaceID:    from.SpaceID,
				DeviceID:   from.DeviceID,
				DeviceName: from.DeviceName,
				AgentID:    from.AgentID,
				AgentName:  from.AgentName,
			}
			sources[childID] = target
			if len(chatIDs) == 1 && childKind == "main" && view.Source == nil {
				copied := target
				view.Source = &copied
			}
		}
	}
	if err := remoteSourceRows.Err(); err != nil {
		return view, err
	}
	if err := remoteSourceRows.Close(); err != nil {
		return view, err
	}
	if len(sources) > 0 {
		view.Sources = sources
	}
	return view, nil
}

func notifyDelegation(tx *sql.Tx, runID string) error {
	rows, err := tx.Query(`SELECT DISTINCT chat_id FROM (
  SELECT parent.chat_id AS chat_id
  FROM delegation_runs dr
  JOIN runs parent ON parent.id=dr.parent_run_id
  WHERE dr.child_run_id=?
  UNION
  SELECT parent.chat_id AS chat_id
  FROM runs child
  JOIN delegations d ON d.id=substr(child.command_id,length(?)+1) AND child.command_id=?||d.id
    AND child.chat_id=json_extract(d.data,'$.chatId')
  JOIN runs parent ON parent.id=d.parent_run_id
  WHERE child.id=?
)`, runID, model.DelegationCommandPrefix, model.DelegationCommandPrefix, runID)
	if err != nil {
		return err
	}
	var chats []string
	for rows.Next() {
		var source string
		if err := rows.Scan(&source); err != nil {
			rows.Close()
			return err
		}
		chats = append(chats, source)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, source := range chats {
		if err := Event(tx, model.Event{Type: "delegations", ChatID: source}); err != nil {
			return err
		}
	}
	return nil
}
