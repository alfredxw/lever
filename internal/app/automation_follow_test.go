package app

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"lever/internal/model"
	"lever/internal/store"
)

type followArchive struct {
	digestArchive
	resource string
}

func (d *followArchive) Query(_ context.Context, in model.ResourceQueryInput) (model.ResourceQueryResult, error) {
	d.last = in
	if in.Params["state"] == "awaiting_me" {
		return model.ResourceQueryResult{}, nil
	}
	return model.ResourceQueryResult{Items: []model.ResourceItem{{ID: d.resource, Title: "private message"}}}, nil
}

func TestAutomationFollowLifecycle(t *testing.T) {
	ctx := t.Context()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	e, _ := seedWatchExecution(t, a, "track", "tok", "plan", true)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(a.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("INSERT INTO automations(id,data,state) VALUES('plan','{}','active')")
		return err
	}))
	fire := func(id string) {
		t.Helper()
		check(a.Store.Write(ctx, func(tx *sql.Tx) error {
			if id != "first" {
				e.run.Status = "completed"
				if err := store.SaveRun(tx, e.run); err != nil {
					return err
				}
				e.run.ID = id
				e.run.Sequence = 0
				e.run.Notifications = nil
				e.run.Status = "running"
				e.run.Quiet = true
				e.run.CustomNotified = false
				if err := store.InsertRun(tx, &e.run, "cmd-"+id, "hash-"+id); err != nil {
					return err
				}
			}
			_, err := tx.Exec("INSERT INTO automation_runs(id,automation_id,name,trigger,created_at,run_id,agent_id,work_item) VALUES(?,'plan','check','schedule',?,?,?,0)", id, now(), e.run.ID, e.run.AgentID)
			return err
		}))
	}
	notify := func(in RunNotifyInput) RunNotifyResult {
		t.Helper()
		res, err := a.RunNotifyCLI(ctx, "Bearer tok", in)
		check(err)
		return res
	}
	fire("first")
	in := RunNotifyInput{Follow: "open", Key: "release", Title: "Publish?", Evidence: "m1", Resource: "chat", Actions: []model.NotificationAction{{ID: "reply", Label: "Reply"}}}
	first := notify(in).FollowUps[0]
	snooze := time.Now().Add(time.Hour).UnixMilli()
	check(a.UpdateAutomationRun(ctx, "first", nil, &snooze))
	if len(notify(RunNotifyInput{Follow: "list"}).FollowUps) != 0 {
		t.Fatal("snoozed item remained visible")
	}
	expired := time.Now().Add(-time.Second).UnixMilli()
	check(a.UpdateAutomationRun(ctx, "first", nil, &expired))
	if len(notify(RunNotifyInput{Follow: "list"}).FollowUps) != 1 {
		t.Fatal("snooze never expired")
	}
	if !notify(in).Deduplicated {
		t.Fatal("replayed evidence")
	}
	fire("second")
	in = RunNotifyInput{Follow: "wait", Key: "release", Body: "waiting for report", Revision: first.Revision, Evidence: "m2", CheckAt: time.Now().Unix() + 300}
	wait := notify(in).FollowUps[0]
	archive := &followArchive{resource: "unrelated"}
	a.resourceAdapters[[2]string{"lever.larkx", "messages"}] = archive
	batch := automationFire{plannedAt: wait.CheckAt - 1, target: model.AutomationTarget{AgentID: e.run.AgentID}}
	batch.plan.ID = "plan"
	batch.plan.PreRunHook = &model.AutomationPreRunHook{Kind: "larkx_assistant"}
	batch.plan.Trigger.Schedule = &model.AutomationSchedule{IntervalMinutes: 30}
	out, err := a.larkxPreRunCheck(ctx, batch)
	check(err)
	if out != "" {
		t.Fatalf("unrelated input woke assistant: %s", out)
	}
	archive.resource = "chat"
	out, err = a.larkxPreRunCheck(ctx, batch)
	check(err)
	if !strings.HasSuffix(out, "FOLLOW_UP_CHANGED") || strings.Contains(out, "private message") {
		t.Fatal(out)
	}
	if archive.last.Params["includeReactionActivity"] != "true" {
		t.Fatalf("expected tracked follow-up query to include reaction activity, got %+v", archive.last.Params)
	}
	batch.plannedAt++
	out, err = a.larkxPreRunCheck(ctx, batch)
	check(err)
	if !strings.HasSuffix(out, "FOLLOW_UP_DUE") {
		t.Fatal(out)
	}

	rows, err := a.AutomationRuns(ctx, "plan")
	check(err)
	var seen bool
	for _, row := range rows {
		if row.ID == "first" {
			seen = true
			if row.NotificationState != "handled" || row.PendingNotificationRunID != "" || len(row.FollowUps) != 1 {
				t.Fatalf("pending after wait: %+v", row)
			}
		}
	}
	if !seen {
		t.Fatal("missing first run")
	}
	in.Evidence = "m3"
	if _, err := a.RunNotifyCLI(ctx, "Bearer tok", in); err == nil {
		t.Fatal("accepted stale revision")
	}
	in = RunNotifyInput{Follow: "open", Key: "release", Title: "report ready", Evidence: "m3", Revision: wait.Revision, Actions: []model.NotificationAction{{ID: "reply", Label: "Reply"}}}
	active := notify(in).FollowUps[0]
	if active.NoticeID == first.NoticeID {
		t.Fatal("old action remained valid")
	}
	fire("third")
	resolved := notify(RunNotifyInput{Follow: "resolve", Key: "release", Revision: active.Revision, Evidence: "m4", Body: "confirmed in chat"}).FollowUps[0]
	check(a.RestoreFollowUp(ctx, "second", resolved.Revision))
	if a.RestoreFollowUp(ctx, "second", resolved.Revision) == nil {
		t.Fatal("accepted stale restore")
	}
	restored := notify(RunNotifyInput{Follow: "list"}).FollowUps[0]
	if restored.NoticeID == active.NoticeID || restored.State != "active" || restored.Evidence != "m4" {
		t.Fatalf("bad restore %+v", restored)
	}
	if !notify(RunNotifyInput{Follow: "resolve", Key: "release", Revision: restored.Revision, Evidence: "m4", Body: "old evidence"}).Deduplicated {
		t.Fatal("closed again")
	}
	other, err := (followScope{"plan", "other", e.run.AgentID}).list(ctx, a.Store.ReadDB(), "")
	check(err)
	if len(other) != 0 {
		t.Fatal("target isolation")
	}
}
