package app

import (
	"database/sql"
	"errors"
	"slices"
	"testing"

	"lever/internal/model"
	"lever/internal/provider"
	"lever/internal/store"
)

func TestSteerDoesNotReleaseWaitersWithoutSuccess(t *testing.T) {
	for _, tc := range []struct {
		name, dependency string
		delivery, result error
	}{
		{"turn failed", "current", nil, errors.New("runtime failed")},
		{"rejected", "message", provider.ErrSteerRejected, nil},
		{"unconfirmed", "message", provider.ErrUnconfirmed, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, err := Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer a.Close()
			ctx := t.Context()
			session, run := seedActiveRunForRecoveryTest(t, a, model.Run{ID: "current", Status: "running"})
			message := model.Run{
				ID: "message", SessionID: session.ID, AgentID: run.AgentID, ChatID: run.ChatID,
				Status: "steering", SteerRunID: run.ID, Delivery: "steer",
			}
			_, waiter := seedActiveRunForRecoveryTest(t, a, model.Run{
				ID: "waiter", Status: "queued", AfterRunIDs: []string{message.ID},
			})
			if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
				if err := store.InsertRun(tx, &message, "cmd-message", "hash"); err != nil {
					return err
				}
				return saveRunDependencies(ctx, tx, waiter.ID, waiter.AfterRunIDs)
			}); err != nil {
				t.Fatal(err)
			}
			e := a.newExecution(run, session, model.Profile{}, "", model.Provider{Type: "codex"}, nil)
			if err := e.Steered(message.ID, tc.delivery); err != nil {
				t.Fatal(err)
			}
			a.mu.Lock()
			e.finalizeOutcome(tc.result)
			_, err = e.persistOutcome(ctx)
			a.mu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
			if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
				got, err := store.Get[model.Run](ctx, tx, "SELECT data FROM runs WHERE id=?", waiter.ID)
				if err != nil {
					return err
				}
				ready, err := dependenciesReady(ctx, tx, waiter.ID)
				if ready || !slices.Equal(got.AfterRunIDs, []string{tc.dependency}) {
					t.Errorf("ready=%v, dependencies=%v, want blocked on %q", ready, got.AfterRunIDs, tc.dependency)
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
