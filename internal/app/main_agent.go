package app

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"lever/internal/model"
	"lever/internal/store"
)

// Every non-archived Agent's direct user main chat coordinates work with a
// super-input / minimal-output flow, dispatching substantial execution to
// background Topics while keeping the main thread immediately available.
func (a *App) isMainAgentChat(session model.Session, run model.Run) bool {
	if session.Kind != "main" || session.Subagent || session.ParentRunID != "" || session.DelegatedFrom != nil ||
		session.Comparison != nil || session.Channel != nil || run.Channel != nil || run.ChannelPrompt != "" ||
		run.Quiet || run.DisableWriteTools || run.LocalDelegation || run.AutomationID != "" || run.Task != nil || run.MemoryReview != "" {
		return false
	}
	var id string
	err := a.Store.ReadDB().QueryRowContext(a.ctx, `SELECT c.agent_id FROM chats c
JOIN agents a ON a.id=c.agent_id
WHERE c.id=?
 AND COALESCE(json_extract(a.data,'$.archived'),0)=0
 AND COALESCE(json_extract(c.data,'$.source'),'') IN ('','user')
 AND COALESCE(json_extract(c.data,'$.channel'),'')=''
 AND COALESCE(json_extract(c.data,'$.taskId'),'')=''
 AND COALESCE(json_extract(c.data,'$.noteId'),'')=''
 AND COALESCE(json_extract(c.data,'$.taskSourceId'),'')=''`, session.ChatID).Scan(&id)
	return err == nil && id == session.AgentID
}

// canonicalAgentMainChat returns the Agent's canonical direct user Chat,
// preferring the most recently active one that already has a foreground main
// session. Returns an empty Chat with nil error if none exists yet.
func canonicalAgentMainChat(ctx context.Context, q store.Queryer, agentID string) (model.Chat, error) {
	chat, err := store.Get[model.Chat](ctx, q, `SELECT c.data FROM chats c
WHERE c.agent_id=?
 AND COALESCE(json_extract(c.data,'$.source'),'') IN ('','user')
 AND COALESCE(json_extract(c.data,'$.channel'),'')=''
 AND COALESCE(json_extract(c.data,'$.taskId'),'')=''
 AND COALESCE(json_extract(c.data,'$.noteId'),'')=''
 AND COALESCE(json_extract(c.data,'$.taskSourceId'),'')=''
 AND json_extract(c.data,'$.sharedScope') IS NULL
ORDER BY
 CASE WHEN COALESCE(json_extract(c.data,'$.localOnly'),0)=0 THEN 0 ELSE 1 END,
 CASE WHEN EXISTS(
   SELECT 1 FROM sessions s
   WHERE s.chat_id=c.id AND s.kind='main' AND COALESCE(json_extract(s.data,'$.backgroundOnly'),0)=0
 ) THEN 0 ELSE 1 END,
 COALESCE(json_extract(c.data,'$.updatedAt'), json_extract(c.data,'$.createdAt'), '') DESC,
 c.rowid DESC
LIMIT 1`, agentID)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Chat{}, nil
	}
	return chat, err
}

func (e *execution) mainAgentPrompt(steer bool) string {
	if !e.mainAgent {
		return ""
	}
	if e.run.Selection.Permission == "read_only" {
		return "Handle read-only requests directly and concisely. Keep unrelated requests separate. Background Topics cannot be started in this mode. Do not substitute native subagents unless explicitly requested."
	}
	var b strings.Builder
	if steer {
		b.WriteString("Mid-turn message, possibly unrelated to ongoing work. Reassess each intent; keep prior tasks unless changed or cancelled. Answer quick questions here. Dispatch independent work to separate background Topics (`lever topic create --run`). Update existing ones via `lever topic reply`. ")
	} else {
		b.WriteString("Coordinate this Agent's main chat (super input, minimal output): answer quick questions, discuss ideas, and summarize receipts concisely; don't turn discussion or receipts into new tasks. ")
		b.WriteString("Dispatch actionable work immediately to one background Topic per independent task: `lever topic create --run --title TITLE --request-key KEY --brief TASK` (batch JSON: autoRun:true) with context, constraints, and paths. Same-repo concurrent edits are fine; skip worktrees unless preparing separate PRs/MRs or requested. ")
		b.WriteString("Update Topics via `lever topic reply --session ID --request-key KEY --text UPDATE` (`lever topic list` to inspect). ")
	}
	if e.canDelegateLocked() {
		b.WriteString("Use delegate_start for a named Agent when requested or needed, and delegate_reply for follow-ups. ")
	}
	b.WriteString("Don't substitute assignees; leave subagents/subagent_start to workers unless requested. Verify autoStarted, report blockers, reply in 1-2 lines without waiting; results return automatically.")
	return b.String()
}
