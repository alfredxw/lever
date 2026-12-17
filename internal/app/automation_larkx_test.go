package app

import (
	"context"
	"testing"
	"time"

	"lever/internal/model"
	"lever/internal/plugin"
)

type digestArchive struct {
	plugin.ResourceSourceAdapter
	changed bool
	last    model.ResourceQueryInput
}

func (d *digestArchive) Query(_ context.Context, in model.ResourceQueryInput) (model.ResourceQueryResult, error) {
	d.last = in
	if d.changed {
		return model.ResourceQueryResult{Items: []model.ResourceItem{{Title: "private"}}}, nil
	}
	return model.ResourceQueryResult{}, nil
}

func TestLarkxDigestScheduleAndCheck(t *testing.T) {
	a, agent := openMemoryTestApp(t)
	ctx := t.Context()
	input := model.AutomationInput{
		Name: "Work summary", Prompt: "Summarize", Destination: model.AutomationDestination{Mode: "topic", AgentID: agent.ID},
		Trigger:    model.AutomationTrigger{Kind: "schedule", Schedule: &model.AutomationSchedule{Time: "19:00", Timezone: "Asia/Shanghai", Weekdays: []int{1, 2, 3, 4, 5}}},
		PreRunHook: &model.AutomationPreRunHook{Kind: "larkx_digest"}, NotifyPolicy: "actionable",
	}
	plan, err := a.SaveAutomation(ctx, "", input)
	if err != nil {
		t.Fatal(err)
	}
	calendar, err := automationScheduleFor(plan.AutomationInput)
	if err != nil {
		t.Fatal(err)
	}
	friday := time.Date(2026, 12, 18, 0, 0, 0, 0, calendar.zone)
	at := friday
	for _, hour := range []int{9, 11, 13, 15, 17, 19} {
		at = calendar.firstSlot(at)
		if !at.Equal(friday.Add(time.Duration(hour)*time.Hour)) || !calendar.slot(at, false).Equal(at) {
			t.Fatal(at)
		}
	}
	if next := calendar.firstSlot(at); !next.Equal(friday.AddDate(0, 0, 3).Add(9 * time.Hour)) {
		t.Fatal(next)
	}
	archive := &digestArchive{}
	a.resourceAdapters[[2]string{"lever.larkx", "messages"}] = archive
	fire := automationFire{plan: plan, plannedAt: at.Unix()}
	if got, err := a.larkxPreRunCheck(ctx, fire); err != nil || got != "DAILY_REPORT" {
		t.Fatal(got, err)
	}
	fire.plannedAt = friday.Add(9 * time.Hour).Unix()
	if got, err := a.larkxPreRunCheck(ctx, fire); err != nil || got != "" {
		t.Fatal(got, err)
	}
	archive.changed = true
	if got, err := a.larkxPreRunCheck(ctx, fire); err != nil || got != "URGENT_CHECK since 2026-12-17T01:00:00Z" {
		t.Fatal(got, err)
	}
	fire.plan.Trigger.Schedule = &model.AutomationSchedule{IntervalMinutes: 120}
	if got, err := a.larkxPreRunCheck(ctx, fire); err != nil || got != "DAILY_REPORT" {
		t.Fatal(got, err)
	}
	if _, err := normalizeAutomationPreRunHook(&model.AutomationPreRunHook{Kind: "larkx_digest", Command: "echo hi"}); err == nil {
		t.Fatal("accepted shell command")
	}
}

func TestLarkxMessageAssistantCreation(t *testing.T) {
	a, agent := openMemoryTestApp(t)
	memory, work := true, false
	plan, err := a.SaveAutomation(t.Context(), "", model.AutomationInput{
		Name: "消息助手", Prompt: "Review DMs", Destination: model.AutomationDestination{Mode: "topic", AgentID: agent.ID},
		Trigger: model.AutomationTrigger{Kind: "event", BatchSize: 1, Source: &model.AutomationEventSource{
			PluginID: "lever.larkx", ContributionID: "messages",
			Config: map[string]string{"triggers": "mention,dm", "ignoreMineOnly": "true", "quietSeconds": "45"},
		}},
		NotifyPolicy: "actionable", DeliveryMode: "deliver", MemoryEnabled: &memory, WorkItem: &work,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Enabled || plan.NextAt != 0 || plan.CreatesWorkItem() || !plan.EffectiveMemoryEnabled() || plan.Trigger.Source.Config["quietSeconds"] != "45" {
		t.Fatal(plan)
	}
}

func TestLarkxAssistantBatch(t *testing.T) {
	a, agent := openMemoryTestApp(t)
	ctx := t.Context()
	archive := &digestArchive{}
	a.resourceAdapters[[2]string{"lever.larkx", "messages"}] = archive
	input := model.AutomationInput{
		Name: "消息助手", Prompt: "Check a batch", Destination: model.AutomationDestination{Mode: "topic", AgentID: agent.ID},
		Trigger:    model.AutomationTrigger{Kind: "schedule", Schedule: &model.AutomationSchedule{IntervalMinutes: 30}},
		PreRunHook: &model.AutomationPreRunHook{Kind: "larkx_assistant"}, NotifyPolicy: "actionable",
	}
	plan, err := a.SaveAutomation(ctx, "", input)
	if err != nil || !plan.PreRunHook.Active() {
		t.Fatal(plan, err)
	}
	at := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC).Unix()
	plan.NextAt = at
	fire := automationFire{plan: plan, plannedAt: at, id: ID(), trigger: "schedule"}
	if out, err := a.larkxPreRunCheck(ctx, fire); err != nil || out != "" {
		t.Fatal(out, err)
	}
	if archive.last.Limit != 1 || archive.last.Params["since"] != "2026-12-18T11:30:00Z" || archive.last.Params["trigger"] != "mention,dm" || archive.last.Params["state"] != "awaiting_me" {
		t.Fatal(archive.last)
	}
	if err := a.recordAutomationOutcome(ctx, fire, "skipped", larkxEmptyBatch, false); err != nil {
		t.Fatal(err)
	}
	fire.plannedAt += 3600
	archive.changed = true
	if out, err := a.larkxPreRunCheck(ctx, fire); err != nil || out != "MESSAGE_BATCH since 2026-12-18T12:00:01Z until 2026-12-18T13:00:00Z" {
		t.Fatal(out, err)
	}
	input.Trigger = model.AutomationTrigger{Kind: "event", BatchSize: 1, Source: &model.AutomationEventSource{PluginID: "lever.larkx", ContributionID: "messages"}}
	event, err := a.SaveAutomation(ctx, plan.ID, input)
	if err != nil || event.NextAt != 0 || event.PreRunHook.EffectiveKind() != "larkx_assistant" {
		t.Fatal(event, err)
	}
	input.Trigger = model.AutomationTrigger{Kind: "schedule", Schedule: &model.AutomationSchedule{IntervalMinutes: 15}}
	changed, err := a.SaveAutomation(ctx, plan.ID, input)
	if err != nil || changed.NextAt == 0 || changed.Trigger.Schedule.IntervalMinutes != 15 || !changed.PreRunHook.Active() {
		t.Fatal(changed, err)
	}
}
