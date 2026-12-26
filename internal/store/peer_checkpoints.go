package store

import "database/sql"

// WorksEventTypes lists the events that change Works or Automations.
const WorksEventTypes = `'issues','task-note','note-handover','task-bookmark-note','task-draft-note','works-organization','work-items','external-tasks','task-workflow','task-triage','task-views','task-deadlines','task-reminder','task-reminder-settings','task-dispatch-settings','task-sources','task-notes-directory','automations','automation-runs','automation-memory'`

// dropLegacyPeerCheckpoints removes the v0.5.0 peer_clock / revision triggers
// and tables superseded by direct tunnel control frames and Store.Subscribe.
func dropLegacyPeerCheckpoints(tx *sql.Tx) error {
	for _, name := range []string{
		"works",
		"new_agent", "agent", "drop_agent",
		"new_chat", "drop_chat", "chat", "visibility",
		"expose", "hide", "strategy", "access",
		"run", "run_state", "request", "answer", "request_timeout",
		"activity", "session_title",
	} {
		if _, err := tx.Exec("DROP TRIGGER IF EXISTS peer_index_" + name); err != nil {
			return err
		}
	}
	_, err := tx.Exec(`
		DROP TRIGGER IF EXISTS peer_cache_epoch;
		DROP TRIGGER IF EXISTS peer_cache_repair;
		DROP TABLE IF EXISTS peer_session_revisions;
		DROP TABLE IF EXISTS peer_chat_revisions;
		DROP TABLE IF EXISTS peer_clock;
		DROP TABLE IF EXISTS peer_local_pages;
		DROP TABLE IF EXISTS peer_local_index;
	`)
	return err
}
