package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"lever/internal/model"
	"lever/internal/store"
)

const (
	taskReminderSettingsKey = "task_reminder_settings"
	maxReminderOffsets      = 5
	maxReminderLeadMinutes  = 30 * 24 * 60 // 30 days
	minDeadlineUnixMilli    = 946684800000 // 2000-01-01T00:00:00Z
	maxDeadlineUnixMilli    = 4102444800000 // 2100-01-01T00:00:00Z
	staleReminderWindow     = 24 * time.Hour
	reminderMaxSleep        = 60 * time.Second
)

var defaultTaskReminderSettings = model.TaskReminderSettings{
	KeepReadReports:               new(false),
	DefaultRemindOffsets:          []int{30},
	AllDayReminderTime:            "09:00",
	SidebarAutoClearMinutes:       new(0),
	SidebarAutoClearNoticeMinutes: new(1440),
	CardDoneClearMode:             "off",
	RecoveryAutoConverge:          new(true),
}

func isValidSidebarAutoClearMinutes(m int) bool {
	switch m {
	case 0, 10, 1440, 4320, 10080, 20160:
		return true
	default:
		return false
	}
}

func isValidSidebarAutoClearNoticeMinutes(m int) bool {
	switch m {
	case 0, 3, 360, 720, 1440, 2880, 4320:
		return true
	default:
		return false
	}
}

func isValidCardDoneClearMode(mode string) bool {
	switch mode {
	case "", "off", "10m", "immediate":
		return true
	default:
		return false
	}
}

func applyTaskReminderDefaults(s model.TaskReminderSettings) model.TaskReminderSettings {
	if s.KeepReadReports == nil {
		s.KeepReadReports = new(false)
	}
	if s.SidebarAutoClearMinutes == nil {
		s.SidebarAutoClearMinutes = new(0)
	}
	if s.SidebarAutoClearNoticeMinutes == nil {
		s.SidebarAutoClearNoticeMinutes = new(1440)
	}
	if s.CardDoneClearMode == "" {
		s.CardDoneClearMode = "off"
	}
	if s.RecoveryAutoConverge == nil {
		s.RecoveryAutoConverge = new(true)
	}
	return s
}

func parseReminderWallTime(raw string) (int, int, error) {
	raw = strings.TrimSpace(raw)
	parts := strings.Split(raw, ":")
	if len(parts) != 2 || len(parts[0]) != 2 || len(parts[1]) != 2 {
		return 0, 0, invalid("Choose a valid HH:MM reminder time")
	}
	hour, err1 := strconv.Atoi(parts[0])
	minute, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || hour < 0 || hour > 23 || minute < 0 || minute > 59 {
		return 0, 0, invalid("Choose a valid HH:MM reminder time")
	}
	return hour, minute, nil
}

func normalizeRemindOffsets(offsets []int) ([]int, error) {
	if len(offsets) > maxReminderOffsets {
		return nil, invalid("Configure up to 5 reminders per task")
	}
	result := make([]int, 0, len(offsets))
	for _, m := range offsets {
		if m < 0 || m > maxReminderLeadMinutes {
			return nil, invalid("Reminder lead time must be between 0 minutes and 30 days")
		}
		result = append(result, m)
	}
	slices.SortFunc(result, func(a, b int) int { return b - a })
	return slices.Compact(result), nil
}

func normalizeTaskReminderSettings(s model.TaskReminderSettings) (model.TaskReminderSettings, error) {
	if s.AllDayReminderTime == "" {
		s.AllDayReminderTime = defaultTaskReminderSettings.AllDayReminderTime
	}
	hour, minute, err := parseReminderWallTime(s.AllDayReminderTime)
	if err != nil {
		return model.TaskReminderSettings{}, err
	}
	s.AllDayReminderTime = fmt.Sprintf("%02d:%02d", hour, minute)
	offsets, err := normalizeRemindOffsets(s.DefaultRemindOffsets)
	if err != nil {
		return model.TaskReminderSettings{}, err
	}
	s.DefaultRemindOffsets = offsets
	if s.SidebarAutoClearMinutes != nil && !isValidSidebarAutoClearMinutes(*s.SidebarAutoClearMinutes) {
		return model.TaskReminderSettings{}, invalid("Choose a valid sidebar auto-clear duration")
	}
	if s.SidebarAutoClearNoticeMinutes != nil && !isValidSidebarAutoClearNoticeMinutes(*s.SidebarAutoClearNoticeMinutes) {
		return model.TaskReminderSettings{}, invalid("Choose a valid sidebar auto-clear notice lead time")
	}
	s.CardDoneClearMode = strings.TrimSpace(s.CardDoneClearMode)
	if !isValidCardDoneClearMode(s.CardDoneClearMode) {
		return model.TaskReminderSettings{}, invalid("Choose a valid post-card sidebar clear mode")
	}
	return s, nil
}

func allDayEndUnixMilli(dueDate string, loc *time.Location) (int64, error) {
	parsed, err := time.Parse(time.DateOnly, dueDate)
	if err != nil {
		return 0, invalid("Choose a valid YYYY-MM-DD date")
	}
	return time.Date(parsed.Year(), parsed.Month(), parsed.Day()+1, 0, 0, 0, 0, loc).UnixMilli() - 1, nil
}

func normalizeDeadlineInput(input model.TaskDeadlineInput, loc *time.Location) (dueAt int64, dueDate string, remindOffsets *[]int, err error) {
	dueDate = strings.TrimSpace(input.DueDate)
	if dueDate != "" {
		dueAt, err = allDayEndUnixMilli(dueDate, loc)
		if err != nil {
			return 0, "", nil, err
		}
	} else {
		dueAt = input.DueAt
		if dueAt < minDeadlineUnixMilli || dueAt > maxDeadlineUnixMilli {
			return 0, "", nil, invalid("Choose a valid deadline")
		}
	}
	if input.RemindOffsets != nil {
		clean, err := normalizeRemindOffsets(*input.RemindOffsets)
		if err != nil {
			return 0, "", nil, err
		}
		remindOffsets = &clean
	}
	return dueAt, dueDate, remindOffsets, nil
}

func reminderTriggerTime(dueAt int64, dueDate string, offsetMinutes, allDayHour, allDayMinute int, loc *time.Location) time.Time {
	if dueDate != "" {
		if parsed, err := time.Parse(time.DateOnly, dueDate); err == nil {
			days := offsetMinutes / (24 * 60)
			return time.Date(parsed.Year(), parsed.Month(), parsed.Day(), allDayHour, allDayMinute, 0, 0, loc).AddDate(0, 0, -days)
		}
	}
	return time.UnixMilli(dueAt).Add(-time.Duration(offsetMinutes) * time.Minute)
}

func (a *App) ensureLocatedIssue(ctx context.Context, taskID string) (model.TaskLocation, *model.TaskNote, error) {
	loc, err := a.LocateTask(ctx, taskID)
	if err != nil {
		return loc, nil, err
	}
	if loc.Record == model.TaskRecordNote && loc.NoteID != "" {
		var exists bool
		_ = a.Store.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM issues WHERE id=? AND deleted=0)", taskID).Scan(&exists)
		if !exists {
			note, nErr := a.TaskNote(ctx, loc.NoteID)
			if nErr != nil {
				return loc, nil, nErr
			}
			return loc, &note, nil
		}
	}
	return loc, nil, nil
}

func (a *App) SnoozeIssueReminder(ctx context.Context, taskID string, minutes int) (model.Issue, error) {
	if !taskIDPattern.MatchString(taskID) {
		return model.Issue{}, invalid("Choose a task")
	}
	if minutes < 1 || minutes > 7*24*60 {
		return model.Issue{}, invalid("Snooze duration must be between 1 minute and 7 days")
	}
	_, noteToPromote, err := a.ensureLocatedIssue(ctx, taskID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return model.Issue{}, conflict("Task not found")
		}
		return model.Issue{}, err
	}
	until := time.Now().Add(time.Duration(minutes) * time.Minute).UnixMilli()
	var saved model.Issue
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		if noteToPromote != nil {
			if _, err := ensureNoteIssueTx(ctx, tx, *noteToPromote, taskID); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, "UPDATE issues SET snoozed_until=?, updated_at=? WHERE id=? AND deleted=0", until, now(), taskID); err != nil {
			return err
		}
		var err error
		saved, err = getIssue(ctx, tx, taskID, true)
		if err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "issues"})
	})
	if err == nil {
		a.wakeTaskReminders()
	}
	return saved, err
}

func (a *App) TaskReminderSettings(ctx context.Context) (model.TaskReminderSettings, error) {
	var raw string
	err := a.Store.DB.QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", taskReminderSettingsKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return defaultTaskReminderSettings, nil
	}
	if err != nil {
		return defaultTaskReminderSettings, err
	}
	var parsed model.TaskReminderSettings
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return defaultTaskReminderSettings, nil
	}
	normalized, err := normalizeTaskReminderSettings(parsed)
	if err != nil {
		return defaultTaskReminderSettings, nil
	}
	return applyTaskReminderDefaults(normalized), nil
}

func (a *App) SaveTaskReminderSettings(ctx context.Context, input model.TaskReminderSettings) (model.TaskReminderSettings, error) {
	normalized, err := normalizeTaskReminderSettings(input)
	if err != nil {
		return model.TaskReminderSettings{}, err
	}
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		var existingRaw string
		var existing model.TaskReminderSettings
		if scanErr := tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", taskReminderSettingsKey).Scan(&existingRaw); scanErr == nil {
			_ = json.Unmarshal([]byte(existingRaw), &existing)
		} else if !errors.Is(scanErr, sql.ErrNoRows) {
			return scanErr
		}
		existing = applyTaskReminderDefaults(existing)
		if normalized.KeepReadReports == nil {
			normalized.KeepReadReports = existing.KeepReadReports
		}
		if normalized.SidebarAutoClearMinutes == nil {
			normalized.SidebarAutoClearMinutes = existing.SidebarAutoClearMinutes
		}
		if normalized.SidebarAutoClearNoticeMinutes == nil {
			normalized.SidebarAutoClearNoticeMinutes = existing.SidebarAutoClearNoticeMinutes
		}
		if normalized.CardDoneClearMode == "" {
			normalized.CardDoneClearMode = existing.CardDoneClearMode
		}
		if normalized.RecoveryAutoConverge == nil {
			normalized.RecoveryAutoConverge = existing.RecoveryAutoConverge
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO settings(key,value) VALUES(?,?)
ON CONFLICT(key) DO UPDATE SET value=excluded.value`, taskReminderSettingsKey, store.JSON(normalized)); err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "task-reminder-settings"})
	})
	if err == nil {
		a.wakeTaskReminders()
	}
	return normalized, err
}

// effectiveTaskDueAt returns the effective Unix-ms deadline for an issue.
func effectiveTaskDueAt(ctx context.Context, q store.Queryer, taskID string) (int64, error) {
	var dueAt int64
	err := q.QueryRowContext(ctx, `SELECT COALESCE((SELECT due_at FROM issues WHERE id=? AND deleted=0), 0)`, taskID).Scan(&dueAt)
	return dueAt, err
}

func (a *App) wakeTaskReminders() {
	if a.taskReminderWake == nil {
		return
	}
	select {
	case a.taskReminderWake <- struct{}{}:
	default:
	}
}

func (a *App) runTaskReminders() {
	defer a.wg.Done()
	for a.ctx.Err() == nil {
		nextAt, err := a.CheckTaskRemindersAt(a.ctx, time.Now())
		delay := reminderMaxSleep
		if err != nil && a.ctx.Err() == nil {
			slog.Error("Check task deadline reminders", "error", err)
			delay = 15 * time.Second
		} else if !nextAt.IsZero() {
			if until := time.Until(nextAt); until < delay {
				if until < time.Second {
					delay = time.Second
				} else {
					delay = until
				}
			}
		}
		timer := time.NewTimer(delay)
		select {
		case <-a.ctx.Done():
			timer.Stop()
			return
		case <-a.taskReminderWake:
			timer.Stop()
		case <-timer.C:
		}
	}
}

type reminderCandidate struct {
	taskID        string
	title         string
	dueAt         int64
	dueDate       string
	remindOffsets *[]int
	firedDueAt    int64
	firedOffsets  []int
	snoozedUntil  int64
}

func (a *App) loadReminderCandidates(ctx context.Context, now time.Time) ([]reminderCandidate, error) {
	rows, err := a.Store.DB.QueryContext(ctx, `
SELECT i.id, i.title, i.due_at, i.due_date, i.remind_offsets_json, i.fired_due_at, i.fired_offsets_json, i.snoozed_until
FROM issues i
LEFT JOIN task_sources s ON s.id = i.source_id
WHERE i.deleted = 0 AND i.archived = 0 AND i.status NOT IN ('done','cancelled','triage')
  AND (i.snoozed_until <= 0 OR i.snoozed_until <= ?)
  AND (i.due_at > 0 OR i.snoozed_until > 0)
  AND (
    i.source_kind <> 'external'
    OR (i.local_due_override = 1 AND (i.accepted = 1 OR COALESCE(s.intake_mode,'triage') <> 'triage'))
    OR (s.id IS NOT NULL AND s.status <> 'removed' AND i.in_scope = 1 AND i.external_state = 'open' AND (i.accepted = 1 OR COALESCE(s.intake_mode,'triage') <> 'triage'))
  )`, now.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	candidates := []reminderCandidate{}
	for rows.Next() {
		var c reminderCandidate
		var remindRaw sql.NullString
		var firedRaw string
		if err := rows.Scan(&c.taskID, &c.title, &c.dueAt, &c.dueDate, &remindRaw, &c.firedDueAt, &firedRaw, &c.snoozedUntil); err != nil {
			return nil, err
		}
		if remindRaw.Valid && strings.TrimSpace(remindRaw.String) != "" {
			var offsets []int
			if json.Unmarshal([]byte(remindRaw.String), &offsets) == nil {
				if offsets == nil {
					offsets = []int{}
				}
				c.remindOffsets = &offsets
			}
		}
		if firedRaw != "" && firedRaw != "[]" {
			_ = json.Unmarshal([]byte(firedRaw), &c.firedOffsets)
		}
		candidates = append(candidates, c)
	}
	return candidates, rows.Err()
}

// CheckTaskRemindersAt evaluates all open tasks against now, fires due
// reminders (suppressing storms after sleep/restart), and returns the next
// scheduled wake time.
func (a *App) CheckTaskRemindersAt(ctx context.Context, now time.Time) (time.Time, error) {
	settings, err := a.TaskReminderSettings(ctx)
	if err != nil {
		return time.Time{}, err
	}
	allDayHour, allDayMinute, err := parseReminderWallTime(settings.AllDayReminderTime)
	if err != nil {
		allDayHour, allDayMinute = 9, 0
	}
	candidates, err := a.loadReminderCandidates(ctx, now)
	if err != nil {
		return time.Time{}, err
	}

	type pendingUpdate struct {
		candidate    reminderCandidate
		firedDueAt   int64
		firedOffsets []int
		snoozedUntil int64
		notice       *model.TaskReminderNotice
	}
	var updates []pendingUpdate
	var nextWake time.Time
	recordWake := func(at time.Time) {
		if at.IsZero() {
			return
		}
		if nextWake.IsZero() || at.Before(nextWake) {
			nextWake = at
		}
	}

	var nextFutureSnooze int64
	_ = a.Store.DB.QueryRowContext(ctx, `
SELECT COALESCE(MIN(snoozed_until), 0) FROM issues
WHERE deleted=0 AND archived=0 AND status NOT IN ('done','cancelled') AND snoozed_until>?`, now.UnixMilli()).Scan(&nextFutureSnooze)
	if nextFutureSnooze > 0 {
		recordWake(time.UnixMilli(nextFutureSnooze))
	}

	loc := now.Location()
	nowMs := now.UnixMilli()
	for _, c := range candidates {
		firedDueAt := c.firedDueAt
		var fired []int
		if firedDueAt == c.dueAt {
			fired = append([]int{}, c.firedOffsets...)
		} else {
			firedDueAt = c.dueAt
		}
		snoozedUntil := c.snoozedUntil
		var notice *model.TaskReminderNotice
		dirty := false

		// Handle unified snooze: while snoozed, suppress all notifications until snoozeAt.
		if snoozedUntil > 0 {
			snoozeAt := time.UnixMilli(snoozedUntil)
			if !now.Before(snoozeAt) {
				if c.dueAt > 0 && now.Sub(snoozeAt) <= staleReminderWindow {
					notice = &model.TaskReminderNotice{
						ID:            fmt.Sprintf("%s:snooze:%d", c.taskID, snoozedUntil),
						TaskID:        c.taskID,
						Title:         c.title,
						DueAt:         c.dueAt,
						DueDate:       c.dueDate,
						OffsetMinutes: -1,
						Snoozed:       true,
						TriggeredAt:   nowMs,
					}
				}
				snoozedUntil = 0
				dirty = true
			} else {
				recordWake(snoozeAt)
				continue
			}
		}

		if c.dueAt <= 0 {
			if dirty {
				updates = append(updates, pendingUpdate{
					candidate:    c,
					firedDueAt:   firedDueAt,
					firedOffsets: fired,
					snoozedUntil: snoozedUntil,
					notice:       notice,
				})
			}
			continue
		}

		// Handle lead-time offsets.
		offsets := settings.DefaultRemindOffsets
		if c.remindOffsets != nil {
			offsets = *c.remindOffsets
		}
		var dueOffsets []int
		for _, offset := range offsets {
			if slices.Contains(fired, offset) {
				continue
			}
			triggerAt := reminderTriggerTime(c.dueAt, c.dueDate, offset, allDayHour, allDayMinute, loc)
			if !now.Before(triggerAt) {
				dueOffsets = append(dueOffsets, offset)
			} else {
				recordWake(triggerAt)
			}
		}
		if len(dueOffsets) > 0 {
			fired = append(fired, dueOffsets...)
			slices.SortFunc(fired, func(a, b int) int { return b - a })
			fired = slices.Compact(fired)
			dirty = true
			// Emit at most one notification per task (closest offset) if not stale overdue.
			if notice == nil && now.Sub(time.UnixMilli(c.dueAt)) <= staleReminderWindow {
				closest := slices.Min(dueOffsets)
				notice = &model.TaskReminderNotice{
					ID:            fmt.Sprintf("%s:%d:%d", c.taskID, c.dueAt, closest),
					TaskID:        c.taskID,
					Title:         c.title,
					DueAt:         c.dueAt,
					DueDate:       c.dueDate,
					OffsetMinutes: closest,
					TriggeredAt:   nowMs,
				}
			}
		}

		if dirty {
			updates = append(updates, pendingUpdate{
				candidate:    c,
				firedDueAt:   firedDueAt,
				firedOffsets: fired,
				snoozedUntil: snoozedUntil,
				notice:       notice,
			})
		}
	}

	if len(updates) == 0 {
		return nextWake, nil
	}

	ts := now.UTC().Format(time.RFC3339Nano)
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		for _, u := range updates {
			if _, err := tx.ExecContext(ctx, `
UPDATE issues SET fired_due_at=?, fired_offsets_json=?, snoozed_until=?, updated_at=?
WHERE id=?`,
				u.firedDueAt, store.JSON(u.firedOffsets), u.snoozedUntil, ts, u.candidate.taskID); err != nil {
				return err
			}
			if u.notice != nil {
				if err := store.Event(tx, model.Event{Type: "task-reminder", TaskReminder: u.notice}); err != nil {
					return err
				}
			}
		}
		return store.Event(tx, model.Event{Type: "issues"})
	})
	return nextWake, err
}
