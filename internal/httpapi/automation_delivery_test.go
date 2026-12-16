package httpapi_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"lever/internal/model"
)

// A refused target produces a history entry without an execution.
func (f *fixture) waitEventHistory(id string, count int) []model.AutomationRun {
	f.t.Helper()
	var history []model.AutomationRun
	for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); {
		f.request("GET", "/tasks/automations/"+id+"/history", nil, http.StatusOK, &history)
		if len(history) >= count {
			return history
		}
		time.Sleep(30 * time.Millisecond)
	}
	f.t.Fatalf("expected %d entries, got %+v", count, history)
	return nil
}

func TestAutomationEventPartialDelivery(t *testing.T) {
	for _, order := range []string{"healthy-first", "archived-first"} {
		t.Run(order, func(t *testing.T) {
			f := newFixture(t)
			healthy, other := f.agent("codex"), f.agent("claude")
			targets := []model.AutomationTarget{{ID: "a", AgentID: healthy.ID}, {ID: "b", AgentID: other.ID}}
			if order == "archived-first" {
				// The other recipient must be recoverable while this Run is still active.
				targets[0].Prompt = "[hang]"
				targets[0], targets[1] = targets[1], targets[0]
			}
			plan := f.createAutomation(model.AutomationInput{
				Name: "Issue fanout", Prompt: "Review this issue.",
				Trigger:     model.AutomationTrigger{Kind: "event", BatchSize: 1},
				Destination: model.AutomationDestination{Mode: "topic"}, Targets: targets,
			})
			other.Archived = true
			f.request("PUT", "/agents/"+other.ID, other, http.StatusOK, &other)
			f.postAutomationEvent(plan, plan.EventToken, "issue-1", `{"issue":1}`, http.StatusOK)
			history := f.waitEventHistory(plan.ID, 2)
			var active string
			for _, entry := range history {
				switch {
				case entry.TargetID == "a" && entry.Execution != nil:
					if order == "archived-first" {
						active = entry.Execution.RunID
						f.wait(active, "running")
					} else {
						f.wait(entry.Execution.RunID, "completed")
					}
				case entry.TargetID == "b" && entry.Execution == nil && entry.Status == "failed":
				default:
					t.Fatalf("unexpected first dispatch: %+v", history)
				}
			}
			if got := f.automation(plan.ID); got.PendingEvents != 1 || !got.Enabled || !strings.Contains(got.Error, "1/2") {
				t.Fatalf("partial batch: pending=%d enabled=%v error=%q", got.PendingEvents, got.Enabled, got.Error)
			}
			f.postAutomationEvent(plan, plan.EventToken, "issue-1", `{"issue":1}`, http.StatusOK)
			if active == "" {
				// Let the scheduler see an idle automation with a blocked target.
				time.Sleep(1200 * time.Millisecond)
				if got := f.waitEventHistory(plan.ID, 2); len(got) != 2 {
					t.Fatalf("replayed a blocked batch: %+v", got)
				}
			}
			other.Archived = false
			f.request("PUT", "/agents/"+other.ID, other, http.StatusOK, nil)
			history = f.waitEventHistory(plan.ID, 3)
			if len(history) != 3 || history[0].TargetID != "b" || history[0].Execution == nil {
				t.Fatalf("expected only b to resume: %+v", history)
			}
			f.wait(history[0].Execution.RunID, "completed")
			if got := f.automation(plan.ID); got.PendingEvents != 0 || got.Error != "" {
				t.Fatalf("finished batch: pending=%d error=%q", got.PendingEvents, got.Error)
			}
			if active != "" {
				f.request("POST", "/runs/"+active+"/stop", struct{}{}, http.StatusOK, nil)
				f.wait(active, "interrupted")
			}
		})
	}
}

func TestAutomationEventResumesOriginalBatchAfterRestart(t *testing.T) {
	f := newFixture(t)
	a, b, c := f.agent("codex"), f.agent("claude"), f.agent("pi")
	plan := f.createAutomation(model.AutomationInput{
		Name: "Review", Prompt: "Review events.",
		Trigger:     model.AutomationTrigger{Kind: "event", BatchSize: 2},
		Destination: model.AutomationDestination{Mode: "topic"},
		Targets:     []model.AutomationTarget{{ID: "a", AgentID: a.ID}, {ID: "b", AgentID: b.ID}},
	})
	// Force the second receipt to roll back after its Run has been inserted.
	if _, err := f.a.Store.DB.Exec(`CREATE TRIGGER abort_second_receipt BEFORE DELETE ON automation_event_deliveries
WHEN OLD.target_id='b' BEGIN SELECT RAISE(ABORT,'interrupted receipt'); END;`); err != nil {
		t.Fatal(err)
	}
	f.postAutomationEvent(plan, plan.EventToken, "one", `{"n":1}`, http.StatusOK)
	f.postAutomationEvent(plan, plan.EventToken, "", `{"n":2}`, http.StatusOK)
	history := f.waitAutomationRuns(plan.ID, 1)
	f.wait(history[0].Execution.RunID, "completed")
	f.postAutomationEvent(plan, plan.EventToken, "three", `{"n":3}`, http.StatusOK)
	path := "/tasks/automations/" + plan.ID
	f.request("PATCH", path, map[string]bool{"enabled": false}, http.StatusOK, nil)
	if _, err := f.a.Store.DB.Exec("DROP TRIGGER abort_second_receipt"); err != nil {
		t.Fatal(err)
	}
	restartProviderFixture(t, f)
	plan = f.automation(plan.ID)
	if plan.PendingEvents != 3 {
		t.Fatalf("pending after rollback and restart: %d", plan.PendingEvents)
	}
	input := plan.AutomationInput
	input.Targets[1].AgentID = c.ID
	f.request("PUT", path, input, http.StatusConflict, nil)
	input.Targets[1].AgentID = b.ID
	input.Targets[0], input.Targets[1] = input.Targets[1], input.Targets[0]
	input.Targets = append(input.Targets, model.AutomationTarget{ID: "c", AgentID: c.ID})
	input.Trigger.BatchSize = 4
	f.request("PUT", path, input, http.StatusOK, nil)
	f.request("PATCH", path, map[string]bool{"enabled": true}, http.StatusOK, nil)
	history = f.waitAutomationRuns(plan.ID, 2)
	if history[0].TargetID != "b" || history[1].TargetID != "a" || history[0].EventPayload != `[{"n":1},{"n":2}]` || history[0].EventPayload != history[1].EventPayload {
		t.Fatalf("resumed the wrong batch: %+v", history)
	}
	f.wait(history[0].Execution.RunID, "completed")
	f.postAutomationEvent(plan, plan.EventToken, "one", `{"n":1}`, http.StatusOK)
	if got := f.automation(plan.ID); got.PendingEvents != 1 {
		t.Fatalf("processed event replayed or new event consumed: %d pending", got.PendingEvents)
	}
	for _, key := range []string{"four", "five", "six"} {
		f.postAutomationEvent(plan, plan.EventToken, key, `{}`, http.StatusOK)
	}
	history = f.waitAutomationRuns(plan.ID, 5)
	for _, entry := range history[:3] {
		if entry.EventPayload != `[{"n":3},{},{},{}]` {
			t.Fatalf("new batch: %s", entry.EventPayload)
		}
		f.wait(entry.Execution.RunID, "completed")
	}
}

func TestAutomationEventRuntimeFailureDoesNotReopenDelivery(t *testing.T) {
	f := newFixture(t)
	var targets []model.AutomationTarget
	for _, provider := range []string{"codex", "claude", "antigravity", "pi", "dsh"} {
		agent := model.Agent{Name: provider, Profile: model.Profile{
			Provider: provider, Permission: model.AgentPermissionInherit,
			Scope: model.Scope{Roots: []model.Root{{ID: "root", Path: f.root}}, PrimaryRootID: "root"},
		}}
		f.request("POST", "/agents", agent, http.StatusOK, &agent)
		targets = append(targets, model.AutomationTarget{ID: provider, AgentID: agent.ID})
	}
	acp := f.acpAgent(f.acpProvider("event-delivery"))
	targets = append(targets, model.AutomationTarget{ID: "acp", AgentID: acp.ID, Prompt: "[fail-after-partial]"})
	plan := f.createAutomation(model.AutomationInput{
		Name: "Review", Prompt: "Review this event.", Targets: targets,
		Trigger:     model.AutomationTrigger{Kind: "event", BatchSize: 1},
		Destination: model.AutomationDestination{Mode: "topic"},
	})
	f.postAutomationEvent(plan, plan.EventToken, "evt", `{"issue":1}`, http.StatusOK)
	seen := map[string]bool{}
	for _, r := range f.waitAutomationRuns(plan.ID, len(targets)) {
		if seen[r.TargetID] || r.EventPayload != `[{"issue":1}]` {
			t.Fatalf("unexpected receipt: %+v", r)
		}
		seen[r.TargetID] = true
		want := "completed"
		if r.TargetID == "acp" {
			want = "failed"
		}
		f.wait(r.Execution.RunID, want)
	}
	f.postAutomationEvent(plan, plan.EventToken, "evt", `{"issue":1}`, http.StatusOK)
	if got := f.automation(plan.ID); got.PendingEvents != 0 || got.Error != "" || len(got.RecentRuns) != len(targets) {
		t.Fatalf("runtime failure affected delivery: pending=%d error=%q runs=%d", got.PendingEvents, got.Error, len(got.RecentRuns))
	}
}

func TestAutomationEventRemovingBlockedTargetRetainsNextBatch(t *testing.T) {
	f := newFixture(t)
	a, b := f.agent("codex"), f.agent("claude")
	plan := f.createAutomation(model.AutomationInput{
		Name: "Review", Prompt: "Review events.",
		Trigger:     model.AutomationTrigger{Kind: "event", BatchSize: 1},
		Destination: model.AutomationDestination{Mode: "topic"},
		Targets:     []model.AutomationTarget{{ID: "a", AgentID: a.ID}, {ID: "b", AgentID: b.ID}},
	})
	b.Archived = true
	f.request("PUT", "/agents/"+b.ID, b, http.StatusOK, nil)
	f.postAutomationEvent(plan, plan.EventToken, "old", `{"n":1}`, http.StatusOK)
	history := f.waitEventHistory(plan.ID, 2)
	f.wait(history[1].Execution.RunID, "completed")
	f.postAutomationEvent(plan, plan.EventToken, "next", `{"n":2}`, http.StatusOK)
	// The desktop editor collapses a single remaining target to destination.
	input := plan.AutomationInput
	input.Targets = nil
	f.request("PUT", "/tasks/automations/"+plan.ID, input, http.StatusOK, nil)
	history = f.waitEventHistory(plan.ID, 3)
	if len(history) != 3 || history[0].AgentID != a.ID || history[0].EventPayload != `[{"n":2}]` || history[0].Execution == nil {
		t.Fatalf("unexpected dispatch after removing the blocked target: %+v", history)
	}
	f.wait(history[0].Execution.RunID, "completed")
	if got := f.automation(plan.ID); got.PendingEvents != 0 || got.Error != "" {
		t.Fatalf("batch still blocked: pending=%d error=%q", got.PendingEvents, got.Error)
	}
}
