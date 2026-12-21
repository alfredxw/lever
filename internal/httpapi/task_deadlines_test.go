package httpapi_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"lever/internal/model"
)

func TestTaskDeadlinesAndReminders(t *testing.T) {
	f := newFixture(t)
	_ = f.agent("codex")
	ctx := context.Background()

	// 1. Default reminder settings and update.
	var settings model.TaskReminderSettings
	f.request("GET", "/settings/task-reminders", nil, 200, &settings)
	if !slices.Equal(settings.DefaultRemindOffsets, []int{30}) || settings.AllDayReminderTime != "09:00" {
		t.Fatalf("unexpected default reminder settings: %+v", settings)
	}
	f.request("PUT", "/settings/task-reminders", model.TaskReminderSettings{
		DefaultRemindOffsets: []int{15, 60, 15},
		AllDayReminderTime:   "08:30",
	}, 200, &settings)
	if !slices.Equal(settings.DefaultRemindOffsets, []int{60, 15}) || settings.AllDayReminderTime != "08:30" {
		t.Fatalf("expected deduplicated descending offsets and wall time: %+v", settings)
	}
	f.request("PUT", "/settings/task-reminders", model.TaskReminderSettings{
		DefaultRemindOffsets: []int{30},
		AllDayReminderTime:   "25:99",
	}, 400, nil)

	now := time.Now().Truncate(time.Minute)
	lateDue := now.Add(48 * time.Hour).UnixMilli()
	earlyDue := now.Add(2 * time.Hour).UnixMilli()

	var noDDL, lateItem, earlyItem model.Issue
	f.request("POST", "/tasks/issues", model.IssueCreate{Title: "No DDL"}, 200, &noDDL)
	f.request("POST", "/tasks/issues", model.IssueCreate{
		Title:    "Late DDL",
		Deadline: &model.TaskDeadlineInput{DueAt: lateDue},
	}, 200, &lateItem)
	earlyOffsets := []int{60, 15}
	f.request("POST", "/tasks/issues", model.IssueCreate{
		Title: "Early DDL",
		Deadline: &model.TaskDeadlineInput{
			DueAt:         earlyDue,
			RemindOffsets: &earlyOffsets,
		},
	}, 200, &earlyItem)
	_ = noDDL
	_ = lateItem

	// 2. Reminder evaluation: multi-offset anti-storm & exact trigger.
	var overview model.Overview
	f.request("GET", "/overview", nil, 200, &overview)
	cursor := overview.Cursor

	// 90 minutes before earlyDue: nothing fires yet; next wake is 60m before.
	nextWake, err := f.a.CheckTaskRemindersAt(ctx, time.UnixMilli(earlyDue).Add(-90*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	wantWake := time.UnixMilli(earlyDue).Add(-60 * time.Minute)
	if !nextWake.Equal(wantWake) {
		t.Fatalf("expected next wake %v, got %v", wantWake, nextWake)
	}

	// Jump straight to 5 minutes before earlyDue (simulating sleep across both 60m and 15m):
	// both offsets must be marked fired, and ONLY ONE notice (closest = 15m) emitted.
	if _, err := f.a.CheckTaskRemindersAt(ctx, time.UnixMilli(earlyDue).Add(-5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	events, _, err := f.a.Store.Events(ctx, cursor)
	if err != nil {
		t.Fatal(err)
	}
	var notices []model.TaskReminderNotice
	for _, ev := range events {
		if ev.Sequence > cursor {
			cursor = ev.Sequence
		}
		if ev.Type == "task-reminder" && ev.TaskReminder != nil && ev.TaskReminder.TaskID == earlyItem.ID {
			notices = append(notices, *ev.TaskReminder)
		}
	}
	if len(notices) != 1 || notices[0].OffsetMinutes != 15 || notices[0].Snoozed {
		t.Fatalf("expected single coalesced 15m reminder notice, got %+v", notices)
	}

	// Repeat check at same time must NOT re-emit.
	if _, err := f.a.CheckTaskRemindersAt(ctx, time.UnixMilli(earlyDue).Add(-4*time.Minute)); err != nil {
		t.Fatal(err)
	}
	events, _, err = f.a.Store.Events(ctx, cursor)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range events {
		if ev.Sequence > cursor {
			cursor = ev.Sequence
		}
		if ev.Type == "task-reminder" && ev.TaskReminder != nil && ev.TaskReminder.TaskID == earlyItem.ID {
			t.Fatalf("duplicate reminder fired: %+v", ev.TaskReminder)
		}
	}

	// 4. Snooze reminder fires once snooze duration elapses.
	var snoozed model.Issue
	f.request("POST", "/tasks/issues/"+earlyItem.ID+"/remind-snooze", map[string]int{"minutes": 15}, 200, &snoozed)
	if snoozed.SnoozedUntil <= 0 {
		t.Fatalf("expected snoozedUntil to be set on response: %+v", snoozed)
	}
	var remindSnoozeUntil int64
	if err := f.a.Store.DB.QueryRow("SELECT snoozed_until FROM issues WHERE id=?", earlyItem.ID).Scan(&remindSnoozeUntil); err != nil || remindSnoozeUntil != snoozed.SnoozedUntil {
		t.Fatalf("expected snoozed_until=%d, got %d, err=%v", snoozed.SnoozedUntil, remindSnoozeUntil, err)
	}
	if _, err := f.a.CheckTaskRemindersAt(ctx, time.UnixMilli(remindSnoozeUntil).Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	events, _, err = f.a.Store.Events(ctx, cursor)
	if err != nil {
		t.Fatal(err)
	}
	var snoozeNotices []model.TaskReminderNotice
	for _, ev := range events {
		if ev.Sequence > cursor {
			cursor = ev.Sequence
		}
		if ev.Type == "task-reminder" && ev.TaskReminder != nil && ev.TaskReminder.TaskID == earlyItem.ID && ev.TaskReminder.Snoozed {
			snoozeNotices = append(snoozeNotices, *ev.TaskReminder)
		}
	}
	if len(snoozeNotices) != 1 {
		t.Fatalf("expected one snoozed reminder notice, got %+v", snoozeNotices)
	}

	// 5. All-day deadline uses AllDayReminderTime (08:30) and day offsets.
	// Choose a future local date so the background reminder loop at time.Now()
	// does not pre-mark past offsets as fired before CheckTaskRemindersAt runs.
	allDayTarget := now.In(time.Local).AddDate(0, 0, 10)
	allDayDueDate := allDayTarget.Format("2006-01-02")
	var allDayItem model.Issue
	f.request("POST", "/tasks/issues", model.IssueCreate{Title: "All day"}, 200, &allDayItem)
	allDayOffsets := []int{1440, 0}
	var savedAllDay model.Issue
	f.request("PATCH", "/tasks/issues/"+allDayItem.ID, model.IssueUpdate{
		Deadline: &model.TaskDeadlineInput{
			DueDate:       allDayDueDate,
			RemindOffsets: &allDayOffsets,
		},
	}, 200, &savedAllDay)
	if savedAllDay.DueDate != allDayDueDate || savedAllDay.DueAt <= 0 {
		t.Fatalf("unexpected all-day deadline: %+v", savedAllDay)
	}
	dayBeforeDate := allDayTarget.AddDate(0, 0, -1)
	dayBefore0830 := time.Date(dayBeforeDate.Year(), dayBeforeDate.Month(), dayBeforeDate.Day(), 8, 30, 0, 0, time.Local)
	if _, err := f.a.CheckTaskRemindersAt(ctx, dayBefore0830); err != nil {
		t.Fatal(err)
	}
	events, _, err = f.a.Store.Events(ctx, cursor)
	if err != nil {
		t.Fatal(err)
	}
	foundAllDay := false
	for _, ev := range events {
		if ev.Sequence > cursor {
			cursor = ev.Sequence
		}
		if ev.Type == "task-reminder" && ev.TaskReminder != nil && ev.TaskReminder.TaskID == allDayItem.ID && ev.TaskReminder.OffsetMinutes == 1440 {
			foundAllDay = true
		}
	}
	if !foundAllDay {
		t.Fatal("expected all-day 1-day-before reminder at 08:30 local time")
	}

	// 6. Marking task done suppresses future reminders; clearing removes deadline fields.
	f.request("PATCH", "/tasks/issues/"+allDayItem.ID, map[string]bool{"done": true}, 200, nil)
	sameDay0830 := time.Date(allDayTarget.Year(), allDayTarget.Month(), allDayTarget.Day(), 8, 30, 0, 0, time.Local)
	if _, err := f.a.CheckTaskRemindersAt(ctx, sameDay0830); err != nil {
		t.Fatal(err)
	}
	events, _, err = f.a.Store.Events(ctx, cursor)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range events {
		if ev.Type == "task-reminder" && ev.TaskReminder != nil && ev.TaskReminder.TaskID == allDayItem.ID {
			t.Fatalf("completed task must not emit reminder: %+v", ev.TaskReminder)
		}
	}

	var cleared model.Issue
	f.request("PATCH", "/tasks/issues/"+allDayItem.ID, model.IssueUpdate{ClearDeadline: true}, 200, &cleared)
	if cleared.DueAt != 0 || cleared.DueDate != "" || cleared.LocalDueOverride {
		t.Fatalf("expected deadline to be cleared: %+v", cleared)
	}
}
