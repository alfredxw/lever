// Package eventstream delivers cursor-based Lever events from the authoritative store.
package eventstream

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"lever/internal/model"
	"lever/internal/store"
)

type Record struct {
	ID   int64
	Type string
	Data []byte
}

// Consume reads complete SSE records, including multi-megabyte native turns.
func Consume(ctx context.Context, body io.Reader, emit func(Record) error) error {
	reader := bufio.NewReader(body)
	var rec Record
	for ctx.Err() == nil {
		line, err := reader.ReadString('\n')
		if err != nil {
			return err
		}
		line = strings.TrimRight(line, "\r\n")
		switch {
		case line == "":
			if len(rec.Data) > 0 {
				if err = emit(rec); err != nil {
					return err
				}
			}
			rec = Record{}
		case strings.HasPrefix(line, "id:"):
			rec.ID, _ = strconv.ParseInt(strings.TrimSpace(line[3:]), 10, 64)
		case strings.HasPrefix(line, "event:"):
			rec.Type = strings.TrimSpace(line[6:])
		case strings.HasPrefix(line, "data:"):
			if len(rec.Data) > 0 {
				rec.Data = append(rec.Data, '\n')
			}
			rec.Data = append(rec.Data, strings.TrimPrefix(line[5:], " ")...)
		}
	}
	return ctx.Err()
}

type View struct {
	Visible func(*model.Event) (bool, error)
	Project func(*model.Event)
}

type Options struct {
	Signal, Lazy, Live bool
}

func StreamOptions(query url.Values) Options {
	return Options{Signal: query.Get("mode") == "signal", Lazy: query.Get("toolOutput") == "lazy", Live: query.Get("live") == "1"}
}

func signal(e model.Event) model.Event {
	return model.Event{Type: e.Type, Sequence: e.Sequence, Epoch: e.Epoch, ChatID: e.ChatID, SessionID: e.SessionID, RunID: e.RunID, RequestID: e.RequestID, ReadSequence: e.ReadSequence, ReadAt: e.ReadAt, ManualUnreadSequence: e.ManualUnreadSequence, ReadAheadChanged: e.ReadAheadChanged, ClearedSequence: e.ClearedSequence, ClearedAt: e.ClearedAt, NodeID: e.NodeID, TaskNoteID: e.TaskNoteID, TaskNoteVersion: e.TaskNoteVersion}
}

func Serve(w http.ResponseWriter, r *http.Request, st *store.Store, authorize func() bool, view View) {
	f, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming unavailable", 500)
		return
	}
	query := r.URL.Query()
	var cursor int64
	if h := r.Header.Get("Last-Event-ID"); h != "" {
		cursor, _ = strconv.ParseInt(h, 10, 64)
	} else if afterRaw := query.Get("after"); afterRaw == "latest" {
		cursor, _ = st.LatestEventSequence(r.Context())
	} else {
		cursor, _ = strconv.ParseInt(afterRaw, 10, 64)
	}
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	f.Flush()
	options := StreamOptions(query)
	var live <-chan model.Event
	if options.Live && !options.Signal {
		var stop func()
		live, stop = st.LiveText.Subscribe(query.Get("chat"))
		defer stop()
	}
	epoch := query.Get("epoch")
	_ = fromStore(r.Context(), st, epoch, cursor, options, authorize, view, live, func(rec Record) error {
		_ = rc.SetWriteDeadline(time.Now().Add(15 * time.Second))
		var err error
		switch rec.Type {
		case "heartbeat":
			_, err = fmt.Fprint(w, ": heartbeat\n\n")
		case "run-progress":
			_, err = fmt.Fprintf(w, "event: run-progress\ndata: %s\n\n", rec.Data)
		case "reset":
			_, err = fmt.Fprintf(w, "id: %d\nevent: reset\ndata: {}\n\n", rec.ID)
		default:
			_, err = fmt.Fprintf(w, "id: %d\ndata: %s\n\n", rec.ID, rec.Data)
		}
		if err == nil {
			f.Flush()
		}
		_ = rc.SetWriteDeadline(time.Time{})
		return err
	})
}

func fromStore(ctx context.Context, st *store.Store, epoch string, cursor int64, options Options, authorize func() bool, view View, live <-chan model.Event, emit func(Record) error) error {
	ch, unsubscribe := st.Subscribe()
	defer unsubscribe()
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	canSee := func(event *model.Event) (bool, error) {
		if view.Visible == nil {
			return true, nil
		}
		return view.Visible(event)
	}
	for ctx.Err() == nil {
		if authorize != nil && !authorize() {
			return nil
		}
		page, err := st.ReplayPageWithEpoch(ctx, epoch, cursor)
		if err != nil {
			return err
		}
		cursor = page.Cursor
		if page.Reset {
			epoch = st.Epoch()
			if err := emit(Record{ID: cursor, Type: "reset", Data: []byte("{}")}); err != nil {
				return err
			}
		}
		visible := page.Events
		if !options.Signal {
			visible = visible[:0]
			for _, e := range page.Events {
				ok, err := canSee(&e)
				if err != nil {
					return err
				}
				if ok {
					visible = append(visible, e)
				}
			}
			visible, err = st.HydrateEvents(ctx, visible, options.Lazy)
			if err != nil {
				return err
			}
		}
		if len(visible) > 0 && authorize != nil && !authorize() {
			return nil
		}
		for _, e := range visible {
			if options.Signal {
				ok, err := canSee(&e)
				if err != nil {
					return err
				}
				if !ok {
					continue
				}
			}
			if options.Signal {
				e = signal(e)
			} else if live != nil && e.Run != nil {
				st.LiveText.Overlay(e.Run)
			}
			if view.Project != nil {
				view.Project(&e)
			}
			if err := emit(Record{ID: e.Sequence, Data: []byte(store.JSON(e))}); err != nil {
				return err
			}
		}
		if page.Full {
			continue
		}
	wait:
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-ch:
				break wait
			case <-ticker.C:
				if err := emit(Record{Type: "heartbeat"}); err != nil {
					return err
				}
				break wait
			case e := <-live:
				if !st.LiveText.Latest(&e) {
					continue
				}
				if authorize != nil && !authorize() {
					return nil
				}
				ok, err := canSee(&e)
				if err != nil {
					return err
				}
				if !ok {
					continue
				}
				if err := emit(Record{Type: "run-progress", Data: []byte(store.JSON(e))}); err != nil {
					return err
				}
			}
		}
	}
	return ctx.Err()
}
