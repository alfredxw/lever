package app

import (
	"context"
	"database/sql"
	"net/http"
	"strings"

	"lever/internal/model"
	"lever/internal/store"
)

// A background Topic stays in its original Chat, with the Agent's own tools
// and workspace. Track just the dispatched turns as delegations so direct
// messages in the Topic never generate unsolicited main-chat receipts.
type topicWork struct {
	delegation model.Delegation
	key        string
}

// Called inside the child run's acceptance transaction, before runtime launch.
func (w *topicWork) record(ctx context.Context, tx *sql.Tx, parentRunID string, run model.Run, digest string) error {
	d := &w.delegation
	d.RunID = run.ID
	d.RunIDs = append(d.RunIDs, run.ID)
	d.Turn++
	if d.Turn == 1 {
		if _, err := tx.Exec("INSERT INTO delegations(id,parent_run_id,request_key,input_hash,data) VALUES(?,?,?,?,?)", d.ID, parentRunID, w.key, digest, store.JSON(d)); err != nil {
			return err
		}
	} else {
		if err := checkAutoTopicCapacity(ctx, tx, run.ChatID, run.SessionID, 1); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE delegations SET data=? WHERE id=?", store.JSON(d), d.ID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`INSERT INTO delegation_runs(id,delegation_id,parent_session_id,parent_run_id,child_run_id,request_key,input_hash,turn,auto_wake,created_at)
VALUES(?,?,?,?,?,?,?,?,?,?)`, ID(), d.ID, d.ParentSessionID, parentRunID, run.ID, w.key, digest, d.Turn, d.AutoWake, now()); err != nil {
		return err
	}
	return store.Event(tx, model.Event{Type: "delegations", ChatID: run.ChatID})
}

type TopicReplyInput struct {
	SessionID  string `json:"sessionId"`
	RequestKey string `json:"requestKey"`
	Text       string `json:"text"`
}

func (a *App) ReplyTopicCLI(ctx context.Context, auth string, in TopicReplyInput) (model.Delegation, error) {
	owner := a.activeExecutionByToken(auth)
	if owner == nil {
		return model.Delegation{}, &Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"}
	}
	return a.replyTopic(ctx, owner, delegateReplyInput{ID: in.SessionID, RequestKey: in.RequestKey, Message: in.Text})
}

func (a *App) replyTopic(ctx context.Context, owner *execution, in delegateReplyInput) (model.Delegation, error) {
	var d model.Delegation
	if strings.TrimSpace(in.RequestKey) == "" || len(in.RequestKey) > maxTopicRequestKeyBytes {
		return d, invalid("A stable request key is required (up to 100 bytes)")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	owner.mu.Lock()
	parentRunID := owner.run.ID
	allowed := owner.mainAgent && a.active[parentRunID] == owner && owner.canCreateTopicsLocked()
	owner.mu.Unlock()
	if !allowed {
		return d, conflict("Topic follow-ups require an active main Agent chat with write or plan permissions")
	}
	// The session ID doubles as the delegation ID only for same-chat Topic work.
	d, err := a.ownedDelegation(ctx, owner.session.ID, in.ID)
	if err != nil || d.DeviceID != "" || d.AgentID != owner.session.AgentID || d.ChatID != owner.session.ChatID || d.SessionID != in.ID {
		return model.Delegation{}, invalid("Choose a background Topic dispatched by this main conversation")
	}
	ceiling, err := a.delegationPermissionMode(ctx, owner)
	if err != nil {
		return d, err
	}
	d.AutoWake = in.AutoWake == nil || *in.AutoWake
	work := topicWork{delegation: d, key: "topic-reply:" + hash(in.RequestKey)}
	run, err := a.sendLocked(ctx, model.SendInput{
		CommandID: "topic-reply:" + hash([]string{parentRunID, in.RequestKey}),
		ChatID:    d.ChatID, SessionID: d.SessionID, Operation: "reply", Delivery: "queue", Text: in.Message,
	}, sendOrigin{
		parentRunID:       parentRunID,
		localDelegation:   true,
		autoWakeReceipt:   d.AutoWake,
		maxPermissionMode: ceiling,
		topicWork:         &work,
	})
	if err != nil {
		return d, err
	}
	// An idempotent replay may precede later turns in the same Topic.
	d = work.delegation
	d.RunID = run.ID
	for i, id := range d.RunIDs {
		if id == run.ID {
			d.Turn = i + 1
			break
		}
	}
	return d, nil
}
