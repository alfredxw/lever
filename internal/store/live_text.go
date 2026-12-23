package store

import (
	"strings"
	"sync"
	"time"

	"lever/internal/model"
)

const (
	liveTextCoalesceWindow       = 60 * time.Millisecond
	liveTextCoalesceMediumWindow = 100 * time.Millisecond
	liveTextCoalesceLargeWindow  = 160 * time.Millisecond
	liveTextDeltaMinBaseBytes    = 2048
)

func liveTextWindowForSize(totalBytes int) time.Duration {
	switch {
	case totalBytes >= 8192:
		return liveTextCoalesceLargeWindow
	case totalBytes >= 2048:
		return liveTextCoalesceMediumWindow
	default:
		return liveTextCoalesceWindow
	}
}

type LiveText struct {
	mu       sync.Mutex
	byRun    map[string]map[string]liveItem
	watchers map[chan model.Event]string
	hooks    map[*func(model.Event)]struct{}
}

type liveItem struct {
	seq           int64
	id            string
	kind          string
	rev           int64
	base          string
	baseUTF16     int
	prevBase      string
	prevBaseUTF16 int
	append        string
	lastEmit      time.Time
	pending       bool
	runChat       string
	runSess       string
	runID         string
	flushTick     *time.Timer
}

func (item liveItem) wireProgress() model.TextProgress {
	// Anchor deltas to the previous persisted checkpoint (prevBase) rather than
	// the newest base so ephemeral :live: frames can never race ahead of a newly
	// committed :chat: checkpoint by referencing an offset the client has not
	// yet received. Frames remain O(checkpoint window), stateless for pub/sub,
	// lossless under latest-wins coalescing, and self-healing on drops.
	if len(item.prevBase) >= liveTextDeltaMinBaseBytes &&
		item.prevBaseUTF16 > 0 &&
		strings.HasPrefix(item.base, item.prevBase) &&
		(len(item.base) > len(item.prevBase) || item.append != "") {
		return model.TextProgress{
			ID:     item.id,
			Kind:   item.kind,
			Rev:    item.rev,
			Offset: item.prevBaseUTF16,
			Delta:  item.base[len(item.prevBase):] + item.append,
		}
	}
	return model.TextProgress{
		ID:   item.id,
		Kind: item.kind,
		Rev:  item.rev,
		Text: item.base + item.append,
	}
}

func (item liveItem) overlayProgress() model.TextProgress {
	return model.TextProgress{
		ID:     item.id,
		Kind:   item.kind,
		Rev:    item.rev,
		Base:   item.base,
		Append: item.append,
	}
}

// RegisterHook registers a callback invoked whenever a coalesced latest-wins
// TextProgress event is published (e.g. by the embedded Centrifuge broker).
func (live *LiveText) RegisterHook(fn func(model.Event)) func() {
	live.mu.Lock()
	defer live.mu.Unlock()
	if live.hooks == nil {
		live.hooks = make(map[*func(model.Event)]struct{})
	}
	p := &fn
	live.hooks[p] = struct{}{}
	return func() {
		live.mu.Lock()
		delete(live.hooks, p)
		live.mu.Unlock()
	}
}

func (live *LiveText) Checkpoint(runID string, item model.Item, seq int64) {
	live.mu.Lock()
	defer live.mu.Unlock()
	if !item.StreamsText() || seq == 0 {
		if prev, ok := live.byRun[runID][item.ID]; ok && prev.flushTick != nil {
			prev.flushTick.Stop()
		}
		delete(live.byRun[runID], item.ID)
		return
	}
	if live.byRun == nil {
		live.byRun = make(map[string]map[string]liveItem)
	}
	if live.byRun[runID] == nil {
		live.byRun[runID] = make(map[string]liveItem)
	}
	var prevRev int64
	var prevBase string
	var prevBaseUTF16 int
	if prev, ok := live.byRun[runID][item.ID]; ok {
		prevRev = prev.rev
		if prev.flushTick != nil {
			prev.flushTick.Stop()
		}
		if len(prev.base) >= liveTextDeltaMinBaseBytes && strings.HasPrefix(item.Text, prev.base) {
			prevBase = prev.base
			prevBaseUTF16 = prev.baseUTF16
		}
	}
	live.byRun[runID][item.ID] = liveItem{
		seq:           seq,
		id:            item.ID,
		kind:          item.Kind,
		rev:           prevRev,
		base:          item.Text,
		baseUTF16:     model.UTF16Len(item.Text),
		prevBase:      prevBase,
		prevBaseUTF16: prevBaseUTF16,
		runID:         runID,
	}
}

func (live *LiveText) Publish(run model.Run, id string, seq int64, suffix string) {
	live.mu.Lock()
	item, ok := live.byRun[run.ID][id]
	if !ok || item.seq != seq || len(suffix) <= len(item.append) || !strings.HasPrefix(suffix, item.append) {
		live.mu.Unlock()
		return
	}
	item.rev++
	item.append = suffix
	item.runChat = run.ChatID
	item.runSess = run.SessionID
	item.runID = run.ID

	now := time.Now()
	window := liveTextWindowForSize(len(item.base) + len(item.append))
	if item.lastEmit.IsZero() || now.Sub(item.lastEmit) >= window {
		item.lastEmit = now
		item.pending = false
		if item.flushTick != nil {
			item.flushTick.Stop()
			item.flushTick = nil
		}
		live.byRun[run.ID][id] = item
		ev, hooks := live.prepareEmitLocked(item)
		live.mu.Unlock()
		for _, fn := range hooks {
			fn(ev)
		}
		return
	}

	// Within the adaptive coalescing window: mark pending and schedule a single
	// trailing flush carrying the latest-wins snapshot.
	item.pending = true
	if item.flushTick == nil {
		delay := window - now.Sub(item.lastEmit)
		if delay < time.Millisecond {
			delay = time.Millisecond
		}
		runID := run.ID
		item.flushTick = time.AfterFunc(delay, func() {
			live.flushCoalesced(runID, id)
		})
	}
	live.byRun[run.ID][id] = item
	live.mu.Unlock()
}

func (live *LiveText) flushCoalesced(runID, id string) {
	live.mu.Lock()
	item, ok := live.byRun[runID][id]
	if !ok || !item.pending {
		if ok {
			item.flushTick = nil
			live.byRun[runID][id] = item
		}
		live.mu.Unlock()
		return
	}
	item.lastEmit = time.Now()
	item.pending = false
	item.flushTick = nil
	live.byRun[runID][id] = item
	ev, hooks := live.prepareEmitLocked(item)
	live.mu.Unlock()
	for _, fn := range hooks {
		fn(ev)
	}
}

func (live *LiveText) prepareEmitLocked(item liveItem) (model.Event, []func(model.Event)) {
	tp := item.wireProgress()
	event := model.Event{
		Type:      "run-progress",
		ChatID:    item.runChat,
		SessionID: item.runSess,
		RunID:     item.runID,
		Progress:  &tp,
	}
	for ch, chat := range live.watchers {
		if chat == "" || chat == item.runChat {
			select {
			case ch <- event:
			default:
			}
		}
	}
	var hooks []func(model.Event)
	if len(live.hooks) > 0 {
		hooks = make([]func(model.Event), 0, len(live.hooks))
		for p := range live.hooks {
			hooks = append(hooks, *p)
		}
	}
	return event, hooks
}

func (live *LiveText) Forget(runID string) {
	live.mu.Lock()
	defer live.mu.Unlock()
	for _, item := range live.byRun[runID] {
		if item.flushTick != nil {
			item.flushTick.Stop()
		}
	}
	delete(live.byRun, runID)
}

func (live *LiveText) Latest(event *model.Event) bool {
	live.mu.Lock()
	defer live.mu.Unlock()
	item, ok := live.byRun[event.RunID][event.Progress.ID]
	if !ok || item.append == "" {
		return false
	}
	tp := item.wireProgress()
	event.Progress = &tp
	return true
}

func (live *LiveText) Overlay(run *model.Run) {
	if run.Status != "running" {
		return
	}
	live.mu.Lock()
	defer live.mu.Unlock()
	items := live.byRun[run.ID]
	if len(items) == 0 {
		return
	}
	for index, item := range run.Items {
		if p, ok := items[item.ID]; ok {
			progress := p.overlayProgress()
			if progress.Extends(item) {
				run.Items[index].Text = progress.FullText()
			}
		}
	}
}

func (live *LiveText) overlayRuns(runs []model.Run) {
	for index := range runs {
		live.Overlay(&runs[index])
	}
}

func (live *LiveText) Subscribe(chat string) (<-chan model.Event, func()) {
	live.mu.Lock()
	defer live.mu.Unlock()
	if live.watchers == nil {
		live.watchers = make(map[chan model.Event]string)
	}
	ch := make(chan model.Event, 64)
	live.watchers[ch] = chat
	return ch, func() { live.mu.Lock(); delete(live.watchers, ch); live.mu.Unlock() }
}
