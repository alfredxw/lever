package app

import (
	"strings"

	"lever/internal/model"
)

// Match the clients' starter Agent preference on this host, including older
// installations with only a name. Only direct main chats coordinate work.
func (a *App) isMainAgentChat(session model.Session, run model.Run) bool {
	if session.Kind != "main" || session.Subagent || session.ParentRunID != "" || session.DelegatedFrom != nil ||
		session.Comparison != nil || session.Channel != nil || run.Channel != nil || run.ChannelPrompt != "" ||
		run.Quiet || run.DisableWriteTools || run.LocalDelegation || run.AutomationID != "" || run.Task != nil || run.MemoryReview != "" {
		return false
	}
	var id string
	err := a.Store.ReadDB().QueryRowContext(a.ctx, `SELECT c.agent_id FROM chats c
WHERE c.id=? AND COALESCE(json_extract(c.data,'$.source'),'') IN ('','user')
 AND COALESCE(json_extract(c.data,'$.channel'),'')=''
 AND COALESCE(json_extract(c.data,'$.taskId'),'')=''
 AND COALESCE(json_extract(c.data,'$.noteId'),'')=''
 AND c.agent_id=(SELECT id FROM agents
   WHERE COALESCE(json_extract(data,'$.archived'),0)=0 AND
    ((json_extract(data,'$.avatar.kind')='preset' AND json_extract(data,'$.avatar.value')=?)
      OR lower(trim(json_extract(data,'$.name')))='lever')
   ORDER BY CASE WHEN json_extract(data,'$.avatar.kind')='preset' AND json_extract(data,'$.avatar.value')=? THEN 0 ELSE 1 END,
     json_extract(data,'$.createdAt') LIMIT 1)`, session.ChatID, model.StarterAvatarPreset, model.StarterAvatarPreset).Scan(&id)
	return err == nil && id == session.AgentID
}

func (e *execution) mainAgentPrompt(steer bool) string {
	if !e.mainAgent {
		return ""
	}
	if e.run.Selection.Permission == "read_only" {
		return "Handle read-only requests directly. Keep unrelated requests separate. Background Topics cannot be started in this mode. Do not substitute native subagents unless explicitly requested."
	}
	var b strings.Builder
	if steer {
		b.WriteString("Mid-turn message, possibly unrelated to ongoing work. Reassess each intent now. Preserve prior tasks unless changed or cancelled. Handle quick questions here. Split independent new assignments into separate background tasks (lever topic create --run), even within one message. Send related updates to the existing task (lever topic reply). ")
	} else {
		b.WriteString("You coordinate Lever's main chat. Answer questions, discuss ideas, handle quick work and summarize receipts here. Do not turn discussion or a result into a new assignment. ")
		b.WriteString("Default to one background Topic per independent substantial task, even within one message: `lever topic create --run --title <title> --request-key <unique-key> --brief <self-contained-task>` (batch JSON needs autoRun:true per task). Include necessary context, constraints and file paths. Avoid overlapping writes. ")
		b.WriteString("For updates reuse the existing Topic: `lever topic reply --session <sessionId> --request-key <unique-key> --text <update>`. Check `lever topic list` if needed. ")
	}
	if e.canDelegateLocked() {
		b.WriteString("Use delegate_start for a named Agent when requested or clearly needed for its role, workspace or device. Use delegate_reply for that Agent's follow-ups. ")
	}
	b.WriteString("Never silently substitute a different assignee. Leave provider-native subagents and subagent_start to workers unless explicitly requested. Verify dispatch (autoStarted for new Topics), report blockers, briefly acknowledge and end this turn without polling or waiting. Results return automatically.")
	return b.String()
}
