package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"lever/internal/model"
	"lever/internal/plugin/builtin/larkx"
)

func TestClearPersonalArchiveRequiresWorkerConfirmation(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	const id = larkx.PluginID
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := a.savePersonal(ctx, id, personalConfig{Session: "test"}, ""); err != nil {
		t.Fatal(err)
	}
	dir := a.personalArchiveDir(id, "test")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, larkx.ArchiveDBFile)
	if err := os.WriteFile(path, []byte("archive"), 0600); err != nil {
		t.Fatal(err)
	}
	w := &personalWorker{ctx: a.ctx, requests: make(chan personalCall)}
	a.mu.Lock()
	a.personal[id] = w
	a.mu.Unlock()
	go func() {
		select {
		case <-w.requests:
			cancel()
		case <-ctx.Done():
		}
	}()
	if err := a.ClearPersonalArchive(ctx, id); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled clear: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("live archive removed: %v", err)
	}
	a.mu.Lock()
	delete(a.personal, id)
	a.mu.Unlock()
	if err := a.ClearPersonalArchive(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("offline archive still present: %v", err)
	}
}

func TestPersonalDeliveryMetadataFailureBacksOff(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	_, run := seedActiveRunForRecoveryTest(t, a, model.Run{ID: "delivery", Status: "completed", CreatedAt: now()})
	if _, err := a.Store.DB.Exec("INSERT INTO channel_deliveries(run_id,binding_id,message_id,part,status) VALUES(?,'test','1','answer','sending')", run.ID); err != nil {
		t.Fatal(err)
	}
	// Fail just the metadata lookup while leaving the delivery table writable.
	if _, err := a.Store.DB.Exec("ALTER TABLE personal_channel_turns RENAME COLUMN reply_mode TO missing_reply_mode"); err != nil {
		t.Fatal(err)
	}
	defer SetChannelRetryDelays([]time.Duration{time.Minute})()
	for attempt, want := range []string{"pending", "failed"} {
		a.deliverPersonal(t.Context(), &personalWorker{ctx: a.ctx}, channelDelivery{run: run, part: "answer", attempts: attempt})
		var status string
		var attempts int
		var due int64
		if err := a.Store.DB.QueryRow("SELECT status,attempts,next_retry_at FROM channel_deliveries WHERE run_id=?", run.ID).Scan(&status, &attempts, &due); err != nil {
			t.Fatal(err)
		}
		if status != want || attempts != 1 || (status == "pending" && due <= time.Now().UnixMilli()) {
			t.Fatalf("attempt %d: %s, attempts=%d, due=%d", attempt, status, attempts, due)
		}
	}
}
