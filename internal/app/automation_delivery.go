package app

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"lever/internal/model"
	"lever/internal/store"
)

type automationEventBatch struct {
	count   int
	through int64
	payload string
	targets []model.AutomationTarget
	tracked bool // Multi-target batch with durable receipts, even when only one target remains.
}

// An event automation takes one FIFO batch at a time. While any delivery is
// outstanding the inbox prefix is immutable, so its last ID also identifies
// the batch. Never rebuild the recipient set or size of a partially sent batch.
type eventDelivery struct {
	TargetID string
	Through  int64
	Error    string
}

func pendingEventDeliveries(ctx context.Context, q store.Queryer, id string) ([]eventDelivery, error) {
	return store.List[eventDelivery](ctx, q, `SELECT json_object('TargetID',target_id,'Through',through_id,'Error',error)
FROM automation_event_deliveries WHERE automation_id=?`, id)
}

func (a *App) eventBatchLocked(ctx context.Context, plan model.Automation, targets []model.AutomationTarget) (automationEventBatch, error) {
	pending, err := pendingEventDeliveries(ctx, a.Store.DB, plan.ID)
	if err != nil {
		return automationEventBatch{}, err
	}
	limit := plan.Trigger.BatchSize
	var through int64
	if len(pending) > 0 {
		through, limit = pending[0].Through, -1
		targets = slices.DeleteFunc(targets, func(t model.AutomationTarget) bool {
			return !slices.ContainsFunc(pending, func(d eventDelivery) bool { return d.TargetID == t.ID && d.Error == "" })
		})
	} else {
		// A running sibling must not prevent finishing this batch's fan-out.
		// Only the next batch waits for the current executions to settle.
		busy, err := a.automationBusy(ctx, plan.ID)
		if err != nil || busy || plan.PendingEvents < limit {
			return automationEventBatch{}, err
		}
	}
	// Assemble the ordered JSON array once for all targets, retaining the
	// exact bytes of each validated event (including JSON scalars).
	batch := automationEventBatch{targets: targets, tracked: len(pending) > 0 || len(targets) > 1}
	err = a.Store.DB.QueryRowContext(ctx, `SELECT count(*), coalesce(max(id),0), '['||coalesce(group_concat(payload,',' ORDER BY id),'')||']'
FROM (SELECT id,payload FROM automation_events WHERE automation_id=? AND payload IS NOT NULL AND (?=0 OR id<=?) ORDER BY id LIMIT ?)`,
		plan.ID, through, through, limit).Scan(&batch.count, &batch.through, &batch.payload)
	if err != nil {
		return automationEventBatch{}, err
	}
	if len(pending) > 0 {
		if batch.through != through {
			return automationEventBatch{}, errors.New("missing automation event batch")
		}
		return batch, nil
	}
	if batch.count != limit || batch.count == 0 {
		return automationEventBatch{}, nil
	}
	// A single delivery already shares a transaction with inbox consumption.
	if !batch.tracked {
		return batch, nil
	}
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		for _, target := range targets {
			if _, err := tx.ExecContext(ctx, `INSERT INTO automation_event_deliveries(automation_id,target_id,agent_id,through_id,target_count)
VALUES(?,?,?,?,?)`, plan.ID, target.ID, target.AgentID, batch.through, len(targets)); err != nil {
				return err
			}
		}
		return nil
	})
	return batch, err
}

// Called inside the acceptance transaction. A failed insert or commit rolls
// back the receipt along with the Run, including on the last recipient.
func recordEventDelivery(ctx context.Context, tx *sql.Tx, fire automationFire, accepted bool, reason string) error {
	id, targetID := fire.plan.ID, fire.target.ID
	through := fire.batch.through
	if !fire.batch.tracked {
		if !accepted {
			return nil
		}
		return consumeAutomationEvents(ctx, tx, id, through)
	}
	var result sql.Result
	var err error
	if !accepted {
		if reason == "" {
			return errors.New("missing automation delivery failure reason")
		}
		result, err = tx.ExecContext(ctx, `UPDATE automation_event_deliveries SET error=?
WHERE automation_id=? AND through_id=? AND target_id=?`, reason, id, through, targetID)
	} else {
		result, err = tx.ExecContext(ctx, `DELETE FROM automation_event_deliveries
WHERE automation_id=? AND through_id=? AND target_id=?`, id, through, targetID)
	}
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return errors.New("automation event delivery is no longer pending")
	}
	if !accepted {
		return nil
	}
	var pending bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM automation_event_deliveries WHERE automation_id=?)", id).Scan(&pending); err != nil || pending {
		return err
	}
	return consumeAutomationEvents(ctx, tx, id, through)
}

func consumeAutomationEvents(ctx context.Context, tx *sql.Tx, id string, through int64) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM automation_events WHERE automation_id=? AND id<=? AND event_key IS NULL", id, through); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "UPDATE automation_events SET payload=NULL WHERE automation_id=? AND id<=? AND payload IS NOT NULL", id, through)
	return err
}

// Editing a plan never adds a recipient to an existing batch. Removing or
// disabling a target withdraws its outstanding delivery. Reusing its ID for
// another destination must not route old event data to that destination.
func reconcileEventDeliveries(ctx context.Context, tx *sql.Tx, old model.Automation, input *model.AutomationInput) error {
	pending, err := pendingEventDeliveries(ctx, tx, old.ID)
	if err != nil || len(pending) == 0 {
		return err
	}
	sameDestination := func(a, b model.AutomationTarget) bool {
		return old.Destination.Mode == input.Destination.Mode && a.AgentID == b.AgentID &&
			a.ChatID == b.ChatID && a.WorkingCopyID == b.WorkingCopyID
	}
	// Editors omit the targets array when the plan shrinks to one recipient.
	// Preserve the original ID only when the remaining binding is unambiguous.
	if len(input.Targets) == 0 {
		sole := input.EffectiveTargets()[0]
		for _, prev := range old.EffectiveTargets() {
			if sameDestination(prev, sole) {
				if sole.ID != "" {
					return conflict("Select a unique target for the pending event batch")
				}
				sole.ID = prev.ID
			}
		}
		if sole.ID == "" {
			return conflict("Resolve the pending event batch before replacing its targets")
		}
		input.Targets = []model.AutomationTarget{sole}
	}
	removed := 0
	for _, d := range pending {
		idx := slices.IndexFunc(input.Targets, func(t model.AutomationTarget) bool { return t.ID == d.TargetID })
		if idx < 0 || !input.Targets[idx].IsEnabled() {
			if _, err := tx.ExecContext(ctx, "DELETE FROM automation_event_deliveries WHERE automation_id=? AND target_id=?", old.ID, d.TargetID); err != nil {
				return err
			}
			removed++
			continue
		}
		if !slices.ContainsFunc(old.Targets, func(prev model.AutomationTarget) bool {
			return prev.ID == d.TargetID && sameDestination(prev, input.Targets[idx])
		}) {
			return conflict("Resolve or remove the pending event target before changing its destination")
		}
	}
	if removed == len(pending) {
		return consumeAutomationEvents(ctx, tx, old.ID, pending[0].Through)
	}
	_, err = tx.ExecContext(ctx, "UPDATE automation_event_deliveries SET target_count=target_count-?, error='' WHERE automation_id=?", removed, old.ID)
	return err
}
