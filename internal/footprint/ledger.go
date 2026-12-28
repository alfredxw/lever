// Package footprint maintains a strictly local, closed-vocabulary diagnostic
// trace ledger. Each entry records only predefined structural waypoints and an
// honest completion mark (✓ / ? / !) with minute-level UTC timestamps. No
// prompts, replies, file paths, repository names, tool arguments, error text,
// or external service/skill names are ever recorded, and no network upload
// channel exists.
package footprint

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Outcome is the honest, monotonic receipt marker for a trace or waypoint.
type Outcome string

const (
	OutcomeOK      Outcome = "✓"
	OutcomeUnknown Outcome = "?"
	OutcomeFail    Outcome = "!"
)

const (
	maxStoredEntries   = 5000
	compactTriggerLine = 6000
	staleTraceAge      = 60 * time.Minute
	maxWaypointsPerRun = 32
	defaultExportLimit = 200
	maxExportLimit     = 2000
	maxLineBytes       = 8192
)

// allowedWaypoints defines the closed vocabulary. Any waypoint outside this
// set is silently dropped (fail-closed) so arbitrary user data can never enter
// the diagnostic ledger.
var allowedWaypoints = map[string]struct{}{
	"turn":                 {},
	"steer":                {},
	"queue":                {},
	"provider:codex":       {},
	"provider:claude":      {},
	"provider:pi":          {},
	"provider:antigravity": {},
	"provider:dsh":         {},
	"provider:acp":         {},
	"provider:other":       {},
	"approval":             {},
	"question":             {},
	"mcp":                  {},
	"skill":                {},
	"delegation":           {},
	"worktree":             {},
	"snapshot":             {},
	"sync":                 {},
	"reconnect":            {},
	"push":                 {},
	"recap":                {},
	"snooze_wake":          {},
}

// ProviderWaypoint maps a runtime type into the closed provider vocabulary.
func ProviderWaypoint(runtimeType string) string {
	switch strings.ToLower(strings.TrimSpace(runtimeType)) {
	case "codex":
		return "provider:codex"
	case "claude":
		return "provider:claude"
	case "pi":
		return "provider:pi"
	case "antigravity":
		return "provider:antigravity"
	case "dsh":
		return "provider:dsh"
	case "acp":
		return "provider:acp"
	default:
		return "provider:other"
	}
}

// WaypointStep records one structural waypoint with its worst observed outcome.
type WaypointStep struct {
	Name string  `json:"name"`
	Mark Outcome `json:"mark,omitempty"` // Empty or ✓ omitted in compact chain; ? or ! rendered as suffix.
}

// Entry is one persisted row in the local dual-column JSONL ledger.
// Public fields (ID, At, Chain, Mark) are exported verbatim; LocalRef stays local-only.
type Entry struct {
	ID       string         `json:"id"`
	At       string         `json:"at"`
	Chain    []WaypointStep `json:"chain"`
	Mark     Outcome        `json:"mark"`
	LocalRef string         `json:"localRef,omitempty"`
}

// PublicEntry is the sanitized view exposed to UI, CLI, and export (no LocalRef).
type PublicEntry struct {
	ID    string  `json:"id"`
	At    string  `json:"at"`
	Chain string  `json:"chain"`
	Mark  Outcome `json:"mark"`
	Line  string  `json:"line"`
}

// Counts aggregates entries by outcome mark.
type Counts struct {
	OK      int `json:"ok"`
	Unknown int `json:"unknown"`
	Fail    int `json:"fail"`
}

// Snapshot is the read-only summary returned to settings UI and CLI.
type Snapshot struct {
	Total      int           `json:"total"`
	Counts     Counts        `json:"counts"`
	Recent     []PublicEntry `json:"recent"`
	ExportText string        `json:"exportText"`
}

// FormatChain formats a sequence of closed-vocabulary waypoints.
func FormatChain(steps []WaypointStep) string {
	if len(steps) == 0 {
		return "turn"
	}
	parts := make([]string, 0, len(steps))
	for _, step := range steps {
		if _, ok := allowedWaypoints[step.Name]; !ok {
			continue
		}
		switch step.Mark {
		case OutcomeFail:
			parts = append(parts, step.Name+"!")
		case OutcomeUnknown:
			parts = append(parts, step.Name+"?")
		default:
			parts = append(parts, step.Name)
		}
	}
	if len(parts) == 0 {
		return "turn"
	}
	return strings.Join(parts, ">")
}

// Public converts an internal ledger entry into its strictly sanitized form.
func (e Entry) Public() PublicEntry {
	chain := FormatChain(e.Chain)
	mark := normalizeOutcome(e.Mark)
	at := e.At
	if at == "" {
		at = "0000-00-00T00:00Z"
	}
	id := e.ID
	if !strings.HasPrefix(id, "fp_") {
		id = "fp_unknown"
	}
	return PublicEntry{
		ID:    id,
		At:    at,
		Chain: chain,
		Mark:  mark,
		Line:  fmt.Sprintf("%s  %s  %s  %s", at, id, chain, mark),
	}
}

type openTrace struct {
	id        string
	startedAt time.Time
	localRef  string
	steps     []WaypointStep
	worst     Outcome
}

// Ledger manages local diagnostic footprints with non-blocking buffered writes.
type Ledger struct {
	path string
	now  func() time.Time

	mu     sync.Mutex
	open   map[string]*openTrace
	closed bool
	ch     chan Entry
	flush  chan chan struct{}
	done   chan struct{}
	stop   chan struct{}
	lines  int
}

// Open initializes a local diagnostic footprint ledger under <dataDir>/diagnostics/footprints.jsonl.
func Open(dataDir string) *Ledger {
	return openWithClock(filepath.Join(dataDir, "diagnostics", "footprints.jsonl"), time.Now)
}

func openWithClock(path string, clock func() time.Time) *Ledger {
	if clock == nil {
		clock = time.Now
	}
	l := &Ledger{
		path:  path,
		now:   clock,
		open:  make(map[string]*openTrace),
		ch:    make(chan Entry, 256),
		flush: make(chan chan struct{}),
		done:  make(chan struct{}),
		stop:  make(chan struct{}),
	}
	go l.writerLoop()
	return l
}

// Path returns the local ledger file path.
func (l *Ledger) Path() string {
	if l == nil {
		return ""
	}
	return l.path
}

// Begin starts an in-flight trace keyed by key (for example a run ID).
// Traces default to OutcomeUnknown (?) until explicitly finished.
func (l *Ledger) Begin(key, localRef string, initialWaypoints ...string) {
	if l == nil || key == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return
	}
	t := &openTrace{
		id:        newTraceID(),
		startedAt: l.now().UTC(),
		localRef:  localRef,
		worst:     OutcomeOK,
	}
	for _, wp := range initialWaypoints {
		t.addStep(wp, OutcomeOK)
	}
	l.open[key] = t
}

// Mark appends a closed-vocabulary waypoint (and monotonic outcome) to an open trace.
// Unknown waypoints are silently dropped fail-closed.
func (l *Ledger) Mark(key, waypoint string, outcome Outcome) {
	if l == nil || key == "" {
		return
	}
	if _, ok := allowedWaypoints[waypoint]; !ok {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return
	}
	t, ok := l.open[key]
	if !ok {
		return
	}
	norm := normalizeOutcome(outcome)
	t.addStep(waypoint, norm)
	t.worst = worseOutcome(t.worst, norm)
}

// Finish seals an open trace and enqueues it for asynchronous persistence.
// A trace that previously observed a failure cannot be upgraded back to ✓.
func (l *Ledger) Finish(key string, outcome Outcome) {
	if l == nil || key == "" {
		return
	}
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	t, ok := l.open[key]
	if !ok {
		l.mu.Unlock()
		return
	}
	delete(l.open, key)
	entry := l.sealTrace(t, normalizeOutcome(outcome))
	l.mu.Unlock()
	l.enqueue(entry)
}

// RecordOneShot appends a self-contained single-event footprint immediately.
func (l *Ledger) RecordOneShot(localRef string, outcome Outcome, waypoints ...string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	t := &openTrace{
		id:        newTraceID(),
		startedAt: l.now().UTC(),
		localRef:  localRef,
		worst:     OutcomeOK,
	}
	for _, wp := range waypoints {
		t.addStep(wp, OutcomeOK)
	}
	entry := l.sealTrace(t, normalizeOutcome(outcome))
	l.mu.Unlock()
	l.enqueue(entry)
}

// FlushStale seals any open trace older than maxAge honestly with OutcomeUnknown (?).
func (l *Ledger) FlushStale(maxAge time.Duration) int {
	if l == nil {
		return 0
	}
	if maxAge <= 0 {
		maxAge = staleTraceAge
	}
	cutoff := l.now().UTC().Add(-maxAge)
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return 0
	}
	var flushed []Entry
	for k, t := range l.open {
		if !t.startedAt.After(cutoff) {
			delete(l.open, k)
			flushed = append(flushed, l.sealTrace(t, OutcomeUnknown))
		}
	}
	l.mu.Unlock()
	for _, entry := range flushed {
		l.enqueue(entry)
	}
	return len(flushed)
}

// Close flushes remaining open traces as ? and waits briefly for buffered writes.
func (l *Ledger) Close() {
	if l == nil {
		return
	}
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	l.closed = true
	var remaining []Entry
	for k, t := range l.open {
		delete(l.open, k)
		remaining = append(remaining, l.sealTrace(t, OutcomeUnknown))
	}
	l.mu.Unlock()
	for _, entry := range remaining {
		select {
		case l.ch <- entry:
		default:
		}
	}
	close(l.stop)
	select {
	case <-l.done:
	case <-time.After(2 * time.Second):
	}
}

// Snapshot reads the local JSONL ledger and returns sanitized counts, recent
// entries (newest first), and a byte-for-byte inspectable plain-text export.
func (l *Ledger) Snapshot(limit int) Snapshot {
	if l == nil {
		return Snapshot{Recent: []PublicEntry{}}
	}
	if limit <= 0 {
		limit = defaultExportLimit
	}
	if limit > maxExportLimit {
		limit = maxExportLimit
	}
	// Drain any queued entries synchronously by waiting for a quick barrier.
	l.FlushStale(staleTraceAge)
	l.drainPending()

	entries := l.readAll()
	var counts Counts
	for _, e := range entries {
		switch normalizeOutcome(e.Mark) {
		case OutcomeOK:
			counts.OK++
		case OutcomeFail:
			counts.Fail++
		default:
			counts.Unknown++
		}
	}
	total := len(entries)
	start := 0
	if total > limit {
		start = total - limit
	}
	slice := entries[start:]
	lines := make([]string, 0, len(slice))
	recent := make([]PublicEntry, 0, len(slice))
	for _, e := range slice {
		pub := e.Public()
		lines = append(lines, pub.Line)
		recent = append(recent, pub)
	}
	slices.Reverse(recent)
	return Snapshot{
		Total:      total,
		Counts:     counts,
		Recent:     recent,
		ExportText: strings.Join(lines, "\n"),
	}
}

// Clear removes the local footprint file so the user can wipe diagnostic history.
func (l *Ledger) Clear() error {
	if l == nil {
		return nil
	}
	l.drainPending()
	l.mu.Lock()
	l.open = make(map[string]*openTrace)
	l.lines = 0
	l.mu.Unlock()
	err := os.Remove(l.path)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func (t *openTrace) addStep(waypoint string, mark Outcome) {
	if _, ok := allowedWaypoints[waypoint]; !ok {
		return
	}
	if n := len(t.steps); n > 0 && t.steps[n-1].Name == waypoint {
		t.steps[n-1].Mark = worseOutcome(t.steps[n-1].Mark, mark)
		return
	}
	if len(t.steps) >= maxWaypointsPerRun {
		return
	}
	step := WaypointStep{Name: waypoint}
	if mark == OutcomeFail || mark == OutcomeUnknown {
		step.Mark = mark
	}
	t.steps = append(t.steps, step)
}

func (l *Ledger) sealTrace(t *openTrace, terminal Outcome) Entry {
	finalMark := worseOutcome(t.worst, terminal)
	steps := t.steps
	if len(steps) == 0 {
		steps = []WaypointStep{{Name: "turn"}}
	}
	return Entry{
		ID:       t.id,
		At:       t.startedAt.UTC().Truncate(time.Minute).Format("2006-01-02T15:04Z"),
		Chain:    steps,
		Mark:     finalMark,
		LocalRef: t.localRef,
	}
}

func (l *Ledger) enqueue(entry Entry) {
	select {
	case l.ch <- entry:
	default:
		// Never block active executions if disk IO stalls.
	}
}

func (l *Ledger) drainPending() {
	ack := make(chan struct{})
	select {
	case l.flush <- ack:
		select {
		case <-ack:
		case <-l.done:
		case <-time.After(2 * time.Second):
		}
	case <-l.done:
	case <-time.After(2 * time.Second):
	}
}

func (l *Ledger) writerLoop() {
	defer close(l.done)
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()

	drainAll := func() {
		var batch []Entry
		for {
			select {
			case next := <-l.ch:
				batch = append(batch, next)
				if len(batch) >= 64 {
					l.appendBatch(batch)
					batch = batch[:0]
				}
			default:
				if len(batch) > 0 {
					l.appendBatch(batch)
				}
				return
			}
		}
	}

	for {
		select {
		case entry := <-l.ch:
			batch := []Entry{entry}
		drain:
			for len(batch) < 64 {
				select {
				case next := <-l.ch:
					batch = append(batch, next)
				default:
					break drain
				}
			}
			l.appendBatch(batch)
		case ack := <-l.flush:
			drainAll()
			close(ack)
		case <-ticker.C:
			l.FlushStale(staleTraceAge)
		case <-l.stop:
			drainAll()
			return
		}
	}
}

func (l *Ledger) appendBatch(batch []Entry) {
	if len(batch) == 0 {
		return
	}
	if err := os.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
		return
	}
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	for _, entry := range batch {
		raw, err := json.Marshal(entry)
		if err != nil {
			continue
		}
		_, _ = f.Write(append(raw, '\n'))
	}
	_ = f.Close()

	l.mu.Lock()
	l.lines += len(batch)
	shouldCompact := l.lines >= compactTriggerLine
	l.mu.Unlock()
	if shouldCompact {
		l.compact()
	}
}

func (l *Ledger) compact() {
	entries := l.readAll()
	if len(entries) <= maxStoredEntries {
		l.mu.Lock()
		l.lines = len(entries)
		l.mu.Unlock()
		return
	}
	keep := entries[len(entries)-maxStoredEntries:]
	tmp := l.path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return
	}
	for _, entry := range keep {
		raw, err := json.Marshal(entry)
		if err != nil {
			continue
		}
		_, _ = f.Write(append(raw, '\n'))
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return
	}
	if err := os.Rename(tmp, l.path); err == nil {
		l.mu.Lock()
		l.lines = len(keep)
		l.mu.Unlock()
	} else {
		_ = os.Remove(tmp)
	}
}

func (l *Ledger) readAll() []Entry {
	f, err := os.Open(l.path)
	if err != nil {
		return nil
	}
	defer f.Close()
	reader := bufio.NewReaderSize(f, 32<<10)
	var out []Entry
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 && len(line) <= maxLineBytes {
			trimmed := strings.TrimSpace(string(line))
			if trimmed != "" {
				var e Entry
				if json.Unmarshal([]byte(trimmed), &e) == nil && strings.HasPrefix(e.ID, "fp_") {
					out = append(out, e)
				}
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			break
		}
	}
	return out
}

func normalizeOutcome(o Outcome) Outcome {
	switch o {
	case OutcomeOK, OutcomeFail, OutcomeUnknown:
		return o
	default:
		return OutcomeUnknown
	}
}

func outcomeSeverity(o Outcome) int {
	switch o {
	case OutcomeFail:
		return 2
	case OutcomeUnknown:
		return 1
	default:
		return 0
	}
}

func worseOutcome(a, b Outcome) Outcome {
	if outcomeSeverity(b) > outcomeSeverity(a) {
		return b
	}
	if a == "" {
		return OutcomeOK
	}
	return a
}

func newTraceID() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return "fp_" + hex.EncodeToString(b[:])
}
