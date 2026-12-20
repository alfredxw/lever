package remoteproto

import "testing"

func TestMailboxAllowsUnifiedIssueSingleAndBatch(t *testing.T) {
	allowed := []struct {
		method string
		path   string
	}{
		{"POST", "/tasks/issues"},
		{"PATCH", "/tasks/issues/task-123"},
		{"DELETE", "/tasks/issues/task-123"},
		{"POST", "/tasks/issues/batch"},
		{"POST", "/tasks/issues/task-123/remind-snooze"},
		{"POST", "/tasks/automation-runs/batch"},
		{"PATCH", "/tasks/automation-runs/run-123"},
	}
	for _, tc := range allowed {
		if !MailboxAllows(tc.method, tc.path) {
			t.Fatalf("expected MailboxAllows(%q, %q) to be true", tc.method, tc.path)
		}
	}
	disallowed := []struct {
		method string
		path   string
	}{
		{"POST", "/tasks/issues/task-123/dispatch"},
		{"POST", "/tasks/issues/batch-dispatch"},
		{"POST", "/tasks/dispatch"},
		{"POST", "/tasks/queue"},
		{"PATCH", "/tasks/workflows/task-123"},
		{"POST", "/tasks/workflows/batch"},
		{"GET", "/tasks/issues/batch"},
		{"POST", "/tasks/issues/batch/extra"},
	}
	for _, tc := range disallowed {
		if MailboxAllows(tc.method, tc.path) {
			t.Fatalf("expected MailboxAllows(%q, %q) to be false", tc.method, tc.path)
		}
	}
}
