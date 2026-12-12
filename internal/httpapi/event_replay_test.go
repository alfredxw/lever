package httpapi_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"lever/internal/app"
	"lever/internal/cli"
	"lever/internal/eventstream"
	"lever/internal/model"
	"lever/internal/store"
)

func TestReplayCoalescesAdjacentRunUpdates(t *testing.T) {
	f := newFixture(t)
	f.startLocalCLI()
	agent := f.agent("codex")
	chat := f.chat(agent)
	run := f.wait(f.send(chat.ID, "main", "", "[approval]").ID, "waiting_user")
	approval := f.pendingRequestForRun(run.ID)
	other := f.wait(f.send(f.chat(agent).ID, "main", "", "hello").ID, "completed")
	update := model.Event{Type: "run", ChatID: chat.ID, RunID: run.ID}
	request := model.Event{Type: "request", ChatID: chat.ID, RequestID: approval.ID}
	otherUpdate := model.Event{Type: "run", ChatID: other.ChatID, RunID: other.ID}
	var cursor int64
	if err := f.a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		if err := tx.QueryRow("SELECT MAX(sequence) FROM events").Scan(&cursor); err != nil {
			return err
		}
		// Fill one page with a single run, then interleave an approval and another run.
		for range 100 {
			if err := store.Event(tx, update); err != nil {
				return err
			}
		}
		for _, e := range []model.Event{update, request, update, otherUpdate, update, update} {
			if err := store.Event(tx, e); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	t.Run("SSE reconnect", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.s.URL+"/api/events?scope=local&toolOutput=lazy", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+f.s.Token)
		req.Header.Set("Last-Event-ID", strconv.FormatInt(cursor, 10))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		wantOffsets := []int64{100, 102, 104, 106}
		wantIDs := []string{run.ID, approval.ID, other.ID, run.ID}
		index := 0
		err = eventstream.Consume(ctx, res.Body, func(record eventstream.Record) error {
			var e model.Event
			if err := json.Unmarshal(record.Data, &e); err != nil {
				return err
			}
			var id string
			if e.Run != nil {
				id = e.Run.ID
			} else if e.Request != nil {
				id = e.Request.ID
			}
			if record.ID != cursor+wantOffsets[index] || e.Sequence != record.ID || id != wantIDs[index] {
				t.Fatalf("event %d: offset %d, sequence %d, object %q", index, record.ID-cursor, e.Sequence, id)
			}
			index++
			if index == len(wantOffsets) {
				return io.EOF
			}
			return nil
		})
		if !errors.Is(err, io.EOF) || index != len(wantOffsets) {
			t.Fatalf("replayed %d events: %v", index, err)
		}
	})

	for _, test := range []struct {
		name, chatID, runID string
		offsets             []int64
	}{
		{"CLI filtered by chat and type", chat.ID, run.ID, []int64{100, 106}},
		{"CLI skips a whole filtered page", other.ChatID, other.ID, []int64{104}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var out bytes.Buffer
			args := []string{"events", "tail", "--after", strconv.FormatInt(cursor, 10), "--chat", test.chatID, "--type", "run", "--limit", strconv.Itoa(len(test.offsets)), "--timeout", "3s"}
			if handled, err := cli.Run(args, f.a.Store.Dir, &out, io.Discard); err != nil || !handled {
				t.Fatalf("events tail: %v (handled %v)", err, handled)
			}
			var offsets []int64
			dec := json.NewDecoder(&out)
			for {
				var e model.Event
				if err := dec.Decode(&e); err == io.EOF {
					break
				} else if err != nil {
					t.Fatal(err)
				}
				if e.Run == nil || e.Run.ID != test.runID {
					t.Fatalf("unexpected %s event for run %q", e.Type, e.RunID)
				}
				offsets = append(offsets, e.Sequence-cursor)
			}
			if !slices.Equal(offsets, test.offsets) {
				t.Fatalf("replayed offsets %v, want %v", offsets, test.offsets)
			}
		})
	}
}

func TestBackgroundReplayNeverLoadsTranscripts(t *testing.T) {
	f := newFixture(t)
	f.startLocalCLI()
	var cursor int64
	if err := f.a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		if err := tx.QueryRow("SELECT coalesce(max(sequence),0) FROM events").Scan(&cursor); err != nil {
			return err
		}
		if err := store.Event(tx, model.Event{Type: "run", ChatID: "hidden", RunID: "not-in-store"}); err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "conversation-read", ChatID: "visible", SessionID: "session", ReadSequence: 22, Conversation: &model.Conversation{Preview: "private transcript"}})
	}); err != nil {
		t.Fatal(err)
	}
	for _, signals := range []bool{false, true} {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			eventstream.Serve(w, r, f.a.Store, nil, eventstream.View{Visible: func(e *model.Event) (bool, error) { return signals || e.ChatID == "visible", nil }})
		}))
		q := "?after=" + strconv.FormatInt(cursor, 10)
		if signals {
			q += "&mode=signal"
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+q, nil)
		if err != nil {
			srv.Close()
			cancel()
			t.Fatal(err)
		}
		res, err := srv.Client().Do(req)
		if err != nil {
			srv.Close()
			cancel()
			t.Fatal(err)
		}
		var seen []model.Event
		err = eventstream.Consume(ctx, res.Body, func(record eventstream.Record) error {
			var e model.Event
			if err := json.Unmarshal(record.Data, &e); err != nil {
				return err
			}
			seen = append(seen, e)
			if e.Type == "conversation-read" {
				return io.EOF
			}
			return nil
		})
		res.Body.Close()
		cancel()
		srv.Close()
		if !errors.Is(err, io.EOF) || len(seen) == 0 {
			t.Fatal(signals, seen, err)
		}
		last := seen[len(seen)-1]
		if last.ReadSequence != 22 || last.Sequence != cursor+2 || (signals && (len(seen) != 2 || last.Conversation != nil || seen[0].RunID != "not-in-store")) || (!signals && (len(seen) != 1 || last.Conversation == nil)) {
			t.Fatal(seen)
		}
	}
	var out bytes.Buffer
	if _, err := cli.Run([]string{"events", "tail", "--after", strconv.FormatInt(cursor, 10), "--chat", "visible", "--limit", "1", "--timeout", "2s"}, f.a.Store.Dir, &out, io.Discard); err != nil || !strings.Contains(out.String(), "conversation-read") {
		t.Fatalf("filtered tail %s: %v", out.String(), err)
	}
	if _, err := f.a.Store.DB.Exec("DELETE FROM events WHERE sequence<=?", cursor+1); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if _, err := cli.Run([]string{"events", "tail", "--after", strconv.FormatInt(cursor, 10), "--type", "run", "--limit", "1", "--timeout", "2s"}, f.a.Store.Dir, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	var reset model.Event
	if err := json.Unmarshal(out.Bytes(), &reset); err != nil || reset.Type != "reset" || reset.Sequence != cursor+2 {
		t.Fatalf("reset %s: %v", out.String(), err)
	}
}

func TestLiveTextSurvivesWriterContention(t *testing.T) {
	f := openFixture(t, app.Open).withLocalProviders()
	f.startLocalCLI()
	chat := f.chat(f.agent("codex"))
	ctx, cancel := context.WithTimeout(t.Context(), 18*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.s.URL+"/api/events?scope=local&live=1&toolOutput=lazy", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+f.s.Token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	run := f.send(chat.ID, "main", "", "[stream-load:2]")
	err = eventstream.Consume(ctx, res.Body, func(record eventstream.Record) error {
		if record.Type != "run-progress" {
			return nil
		}
		var e model.Event
		if err := json.Unmarshal(record.Data, &e); err != nil {
			return err
		}
		if record.ID != 0 || e.Sequence != 0 || e.Run != nil || e.RunID != run.ID || e.Progress == nil || e.Progress.FullText() == "" || e.Progress.Base != "" || e.Progress.Append != "" {
			t.Fatalf("invalid transient frame: %+v", e)
		}
		return io.EOF
	})
	if !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	cancel()
	writer, err := store.OpenConnection(f.a.Store.Dir)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	tx, err := writer.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	time.Sleep(5500 * time.Millisecond)
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	final := f.wait(run.ID, "completed")
	if !slices.ContainsFunc(final.Items, func(item model.Item) bool {
		return item.Status == "completed" && strings.Contains(item.Text, "Stream load finished.")
	}) {
		t.Fatalf("missing final response: %+v", final.Items)
	}
}
