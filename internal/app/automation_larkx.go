package app

import (
	"context"
	"time"

	"lever/internal/model"
)

const larkxEmptyBatch = "No recent Feishu messages"

// Give the Agent the same bounded query window used by the gate, without
// copying any untrusted message text into the pre-run instructions.
func (a *App) larkxPreRunCheck(ctx context.Context, fire automationFire) (string, error) {
	at := time.Unix(fire.plannedAt, 0)
	assistant := fire.plan.PreRunHook.EffectiveKind() == "larkx_assistant"
	if !assistant {
		c, err := automationScheduleFor(fire.plan.AutomationInput)
		if err != nil {
			return "", err
		}
		if len(c.checks) == 0 || at.In(c.zone).Format(automationClock) == fire.plan.Trigger.Schedule.Time {
			return "DAILY_REPORT", nil
		}
	}
	var last int64
	err := a.Store.ReadDB().QueryRowContext(ctx, `SELECT COALESCE(MAX(ar.planned_at),0)
FROM automation_runs ar LEFT JOIN runs r ON r.id=ar.run_id
WHERE ar.automation_id=? AND ar.target_id=? AND ar.trigger='schedule' AND ar.planned_at<?
AND (r.status='completed' OR (ar.status='skipped' AND ar.error=?))`, fire.plan.ID, fire.target.ID, fire.plannedAt, larkxEmptyBatch).Scan(&last)
	if err != nil {
		return "", err
	}
	if last == 0 {
		last = at.Add(-24 * time.Hour).Unix()
		if minutes := fire.plan.Trigger.Schedule.IntervalMinutes; assistant && minutes > 0 {
			last = fire.plannedAt - int64(minutes)*60
			if fire.plan.NextAt > 0 {
				last = min(last, fire.plan.NextAt-int64(minutes)*60)
			}
		}
	} else if assistant {
		// Archive timestamps and the inclusive --until filter have second precision.
		last++
	}
	since := time.Unix(last, 0).UTC().Format(time.RFC3339)
	params := map[string]any{"since": since, "trigger": "dm,mention,my_reply"}
	output := "URGENT_CHECK since " + since
	if assistant {
		until := at.UTC().Format(time.RFC3339)
		params["trigger"] = "mention,dm"
		params["state"] = "awaiting_me"
		params["until"] = until
		output = "MESSAGE_BATCH since " + since + " until " + until
	}
	result, err := a.QueryResourceSource(ctx, model.ResourceQueryInput{Source: "lever.larkx/messages", Limit: 1, Params: params})
	if err != nil || len(result.Items) > 0 {
		return output, err
	}
	if !assistant {
		return "", nil
	}
	scope := followScope{fire.plan.ID, fire.target.ID, a.resolveAutomationAgentID(ctx, fire.plan, fire.target)}
	items, err := scope.list(ctx, a.Store.ReadDB(), "")
	if err != nil {
		return "", err
	}
	watched := map[string]bool{}
	for _, item := range items {
		if item.CheckAt > 0 && item.CheckAt <= fire.plannedAt {
			return output + " FOLLOW_UP_DUE", nil
		}
		if item.Resource != "" {
			watched[item.Resource] = true
		}
	}
	if len(watched) == 0 {
		return "", nil
	}
	// Include our own replies, non-mention continuations, and emoji reactions only in tracked discussions.
	query := model.ResourceQueryInput{
		Source: "lever.larkx/messages",
		Limit:  100,
		Params: map[string]any{
			"since":                   since,
			"until":                   params["until"],
			"includeReactionActivity": "true",
		},
	}
	for {
		page, err := a.QueryResourceSource(ctx, query)
		if err != nil {
			return "", err
		}
		for _, row := range page.Items {
			if watched[row.ID] {
				return output + " FOLLOW_UP_CHANGED", nil
			}
		}
		if !page.HasMore || len(page.Items) == 0 {
			return "", nil
		}
		query.Offset += len(page.Items)
	}
}
