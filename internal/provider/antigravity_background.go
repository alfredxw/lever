package provider

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"lever/internal/model"
)

const (
	antigravityReplyTimeout         = 5 * time.Minute
	antigravityChildReplyTimeout    = 2 * time.Minute
	antigravityCommandHoldTimeout   = 30 * time.Minute
	antigravityCommandSilentTimeout = 5 * time.Minute
	antigravityCommandPollInterval  = 5 * time.Second
	antigravityCommandGraceTimeout  = 10 * time.Second
	antigravitySettleTimeout        = time.Second
	antigravityChildPollInterval    = 2 * time.Second
	antigravityChildIdleGrace       = 3 * time.Second
)

type antigravityProbeState int

const (
	antigravityProbeIdle antigravityProbeState = iota
	antigravityProbeGenerating
	antigravityProbePending
)

type antigravityBackground struct {
	changed           chan struct{}
	finishWait        chan struct{}
	runningPastUsage  map[string]bool
	commandStarted    map[string]time.Time
	commandQuiet      map[string]time.Time
	commandPreview    map[string]string
	commandRedirect   map[string]string
	requests          int
	waiting           bool
	finishWaitAllowed bool
	hadBackgroundWait bool
	terminalOutcome   string
	publishedTasks    []model.BackgroundTask
	replyPending      bool
	replyText         bool
	settling          bool
	generation        uint64
	probe             func(context.Context) antigravityProbeState
	childProbe        antigravityChildProbe
	commandProbe      antigravityCommandProbe
	childCalls        map[string]int
	childStates       map[string]string
	lastChildCheck    time.Time
}

func newAntigravityBackground() *antigravityBackground {
	return &antigravityBackground{
		changed:          make(chan struct{}, 1),
		finishWait:       make(chan struct{}, 1),
		runningPastUsage: map[string]bool{},
		commandStarted:   map[string]time.Time{},
		commandQuiet:     map[string]time.Time{},
		commandPreview:   map[string]string{},
		commandRedirect:  map[string]string{},
		childCalls:       map[string]int{},
		childStates:      map[string]string{},
	}
}

func (background *antigravityBackground) signal() {
	background.generation++
	select {
	case background.changed <- struct{}{}:
	default:
	}
}

func isAntigravityDaemon(tool *acpToolState) bool {
	if tool == nil {
		return false
	}
	daemon, _ := obj(tool.RawInput)["IsDaemon"].(bool)
	return daemon
}

func isAntigravitySchedule(tool *acpToolState) bool {
	return tool != nil && acpNormalizedToolName(tool.Title) == "schedule"
}

func isAntigravityBackgroundCommand(tool *acpToolState) bool {
	if tool == nil || isAntigravityDaemon(tool) || isAntigravitySchedule(tool) {
		return false
	}
	if tool.Kind == acp.ToolKindExecute {
		return true
	}
	if tool.Kind != "" {
		return false
	}
	input := obj(tool.RawInput)
	command := strings.TrimSpace(cmp.Or(
		str(input["CommandLine"]),
		str(input["command_line"]),
		str(input["commandLine"]),
		str(input["command"]),
	))
	return inferACPToolAction(tool.Title, command) == model.ToolActionCommand
}

func antigravityToolOutlivesPrompt(tool *acpToolState) bool {
	return isAntigravityBackgroundCommand(tool) || isAntigravitySchedule(tool) || isAntigravitySubagentCall(tool)
}

func (background *antigravityBackground) heldOnlyByCommands(tools map[string]*acpToolState) bool {
	if len(background.runningPastUsage) == 0 || background.requests > 0 || len(background.childCalls) > 0 {
		return false
	}
	for id := range background.runningPastUsage {
		if !isAntigravityBackgroundCommand(tools[id]) {
			return false
		}
	}
	return true
}

func (background *antigravityBackground) heldOnlyByPostUsageCommands(tools map[string]*acpToolState) bool {
	if !background.heldOnlyByCommands(tools) {
		return false
	}
	for _, pastUsage := range background.runningPastUsage {
		if !pastUsage {
			return false
		}
	}
	return true
}

func (background *antigravityBackground) observe(update acp.SessionUpdate, tools map[string]*acpToolState) bool {
	switch {
	case update.ToolCall != nil:
		return background.observeTool(tools[string(update.ToolCall.ToolCallId)], true)
	case update.ToolCallUpdate != nil:
		return background.observeTool(tools[string(update.ToolCallUpdate.ToolCallId)], false)
	case update.AgentMessageChunk != nil:
		if hasACPMessageContent(update.AgentMessageChunk.Content) {
			if background.waiting {
				background.settling = false
				background.replyPending = true
				background.replyText = true
				background.signal()
			} else if background.replyPending {
				background.replyText = true
				background.signal()
			} else if len(background.runningPastUsage) > 0 {
				background.signal()
			}
		}
	case update.AgentThoughtChunk != nil:
		if background.waiting {
			if background.settling {
				background.settling = false
				background.replyPending = true
				background.replyText = false
			}
			background.signal()
		} else if background.replyPending || len(background.runningPastUsage) > 0 {
			background.signal()
		}
	case update.UsageUpdate != nil:
		for toolID := range background.runningPastUsage {
			background.runningPastUsage[toolID] = true
		}
		replyText := background.replyText
		background.replyText = false
		if background.waiting {
			if replyText {
				if len(background.runningPastUsage) == 0 && background.requests == 0 {
					background.settling = true
				} else {
					background.replyPending = false
				}
			}
			background.signal()
		} else if replyText {
			background.replyPending = false
			background.signal()
		} else if len(background.runningPastUsage) > 0 {
			background.signal()
		}
	}
	return false
}

func (background *antigravityBackground) observeTool(tool *acpToolState, created bool) bool {
	if tool == nil {
		return false
	}
	pastUsage, running := background.runningPastUsage[tool.ID]
	daemon := isAntigravityDaemon(tool)
	hold := !daemon && (background.waiting || antigravityToolOutlivesPrompt(tool))
	if tool.Status == acp.ToolCallStatusInProgress && hold {
		if !running {
			background.runningPastUsage[tool.ID] = false
			if isAntigravityBackgroundCommand(tool) || isAntigravitySchedule(tool) {
				background.commandStarted[tool.ID] = time.Now()
			}
		}
		if background.waiting {
			background.settling = false
			background.replyPending = true
			background.replyText = false
		}
		background.signal()
		return false
	}
	if running {
		delete(background.runningPastUsage, tool.ID)
		delete(background.commandStarted, tool.ID)
		delete(background.commandQuiet, tool.ID)
		delete(background.commandPreview, tool.ID)
		delete(background.commandRedirect, tool.ID)
		if (background.waiting || pastUsage) && (tool.Status == acp.ToolCallStatusCompleted || tool.Status == acp.ToolCallStatusFailed) {
			background.settling = false
			background.replyPending = true
			background.replyText = false
			background.signal()
			return pastUsage
		}
		background.signal()
		return false
	}
	if background.waiting && (created || (!daemon && (tool.Status == acp.ToolCallStatusCompleted || tool.Status == acp.ToolCallStatusFailed))) {
		background.settling = false
		background.replyPending = true
		background.replyText = false
		background.signal()
	} else if !background.waiting && len(background.runningPastUsage) > 0 && (created || !daemon) {
		background.signal()
	}
	return false
}

func (c *acpRuntime) hasPostToolReplyLocked() bool {
	if c.turnReplyTextID != "" {
		if !c.turnReplyClosedByUsage {
			return false
		}
		item, ok := c.items[c.turnReplyTextID]
		return ok && item.Kind == "text" && strings.TrimSpace(item.Text) != ""
	}
	if c.lastTextID == "" {
		return false
	}
	item, ok := c.items[c.lastTextID]
	return ok && item.Kind == "text" && item.Phase == model.ItemPhaseFinal && strings.TrimSpace(item.Text) != ""
}

func (c *acpRuntime) hasExternalPendingRequestLocked() bool {
	if p, ok := c.sink.(pendingRequestSink); ok {
		return p.HasPendingRequest()
	}
	return false
}

func (c *acpRuntime) hasPendingUserRequestLocked() bool {
	if c.background != nil && c.background.requests > 0 {
		return true
	}
	return c.hasExternalPendingRequestLocked()
}

func (c *acpRuntime) inFlightCommandCandidatesLocked() bool {
	bg := c.background
	if !c.active || c.err != nil || bg == nil || bg.waiting || c.promptReplyOpen || c.pendingSteerID != "" {
		return false
	}
	return bg.heldOnlyByPostUsageCommands(c.tools)
}

func (c *acpRuntime) inFlightCommandHoldLocked() bool {
	if !c.inFlightCommandCandidatesLocked() {
		return false
	}
	return !c.hasPendingUserRequestLocked()
}

func (c *acpRuntime) hasActiveBackgroundWorkLocked() bool {
	bg := c.background
	if bg == nil {
		return false
	}
	if len(bg.runningPastUsage) > 0 {
		return true
	}
	for id := range bg.childCalls {
		if agent := c.subagents[id]; agent != nil && agent.item.Status == "running" {
			return true
		}
	}
	return false
}

func (c *acpRuntime) canStopBackgroundWaitLocked(inFlight bool) bool {
	bg := c.background
	if !c.active || c.err != nil || bg == nil || !c.hasPostToolReplyLocked() || c.hasPendingUserRequestLocked() {
		return false
	}
	if inFlight && (bg.waiting || c.promptReplyOpen || c.pendingSteerID != "") {
		return false
	}
	return c.hasActiveBackgroundWorkLocked()
}

var shellRedirectTargetRe = regexp.MustCompile(`(?:^|[\s;|&])(?:[12]&?|&)?>>?\s*(?:"([^"\r\n]+)"|'([^'\r\n]+)'|([^\s;&|'"<>]+))`)

func extractShellRedirectTarget(command string) string {
	for _, m := range shellRedirectTargetRe.FindAllStringSubmatch(command, -1) {
		target := strings.TrimSpace(cmp.Or(m[1], m[2], m[3]))
		if target == "" || target == "/dev/null" || strings.HasPrefix(target, "&") || strings.ContainsAny(target, "$`*?!") {
			continue
		}
		return target
	}
	return ""
}

func formatCompactBytes(size int64) string {
	switch {
	case size >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(size)/(1<<20))
	case size >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(size)/(1<<10))
	default:
		return fmt.Sprintf("%d B", size)
	}
}

func probeRedirectedOutput(cwd, target string, startedAt time.Time) (size int64, modTime time.Time, preview string, ok bool) {
	if target == "" {
		return 0, time.Time{}, "", false
	}
	path := target
	if !filepath.IsAbs(path) {
		if cwd == "" {
			return 0, time.Time{}, "", false
		}
		path = filepath.Join(cwd, path)
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return 0, time.Time{}, "", false
	}
	if !startedAt.IsZero() && info.ModTime().Before(startedAt.Add(-2*time.Second)) {
		return 0, time.Time{}, "", false
	}
	if info.Size() > 0 {
		if f, err := os.Open(path); err == nil {
			preview = readBoundedTailFile(f, info.Size(), antigravityTaskLogPreviewBytes)
			_ = f.Close()
		}
	}
	return info.Size(), info.ModTime(), preview, true
}

func (c *acpRuntime) backgroundCommandRawLocked(id string) string {
	if tool := c.tools[id]; tool != nil {
		input := obj(tool.RawInput)
		if cmd := strings.TrimSpace(cmp.Or(
			str(input["CommandLine"]),
			str(input["command_line"]),
			str(input["commandLine"]),
			str(input["command"]),
		)); cmd != "" {
			return cmd
		}
	}
	if item, ok := c.items["tool-"+id]; ok {
		return strings.TrimSpace(item.Title)
	}
	return ""
}

func (c *acpRuntime) backgroundCommandTitleLocked(id string) string {
	if tool := c.tools[id]; tool != nil {
		input := obj(tool.RawInput)
		if summary := strings.TrimSpace(cmp.Or(str(input["toolSummary"]), str(input["ToolSummary"]))); summary != "" {
			return summary
		}
	}
	if label := c.backgroundCommandLabelLocked(id); label != "" {
		return label
	}
	return "Background command"
}

func (c *acpRuntime) buildBackgroundTasksLocked(forceTerminalStatus string) []model.BackgroundTask {
	bg := c.background
	if bg == nil {
		return nil
	}
	if forceTerminalStatus == "" && !c.hasPostToolReplyLocked() && !bg.waiting {
		return nil
	}
	var tasks []model.BackgroundTask
	cmdIDs := slices.Collect(maps.Keys(bg.runningPastUsage))
	slices.Sort(cmdIDs)
	for _, id := range cmdIDs {
		tool := c.tools[id]
		kind := "command"
		title := c.backgroundCommandTitleLocked(id)
		cmd := c.backgroundCommandLabelLocked(id)
		if isAntigravitySchedule(tool) {
			kind = "schedule"
			if tool != nil {
				if prompt := strings.TrimSpace(str(obj(tool.RawInput)["Prompt"])); prompt != "" {
					title = prompt
				}
			}
			if title == "" || title == "Background command" {
				title = "Scheduled timer"
			}
			cmd = ""
		}
		status := forceTerminalStatus
		var silentSince string
		if status == "" {
			if since, quiet := bg.commandQuiet[id]; quiet {
				status = "quiet"
				silentSince = since.UTC().Format(time.RFC3339)
			} else {
				status = "running"
			}
		}
		var startedAt string
		if ts := bg.commandStarted[id]; !ts.IsZero() {
			startedAt = ts.UTC().Format(time.RFC3339)
		}
		redirect := bg.commandRedirect[id]
		if redirect == "" && kind == "command" {
			redirect = extractShellRedirectTarget(c.backgroundCommandRawLocked(id))
		}
		tasks = append(tasks, model.BackgroundTask{
			ID:             id,
			Kind:           kind,
			Title:          title,
			Command:        cmd,
			Status:         status,
			StartedAt:      startedAt,
			SilentSince:    silentSince,
			RedirectTarget: redirect,
			OutputPreview:  bg.commandPreview[id],
			CanStop:        false,
			AutoCallback:   true,
			DetailID:       "tool-" + id,
		})
	}
	childIDs := slices.Collect(maps.Keys(bg.childCalls))
	slices.Sort(childIDs)
	for _, id := range childIDs {
		agent := c.subagents[id]
		if agent == nil || (forceTerminalStatus == "" && agent.item.Status != "running") {
			continue
		}
		status := forceTerminalStatus
		if status == "" {
			status = "running"
		}
		tasks = append(tasks, model.BackgroundTask{
			ID:            id,
			Kind:          "subagent",
			Title:         cmp.Or(strings.TrimSpace(agent.item.Title), "Subagent"),
			Status:        status,
			StartedAt:     agent.detail.StartedAt,
			OutputPreview: agent.detail.Progress,
			CanStop:       false,
			AutoCallback:  true,
			DetailID:      agent.item.ID,
		})
	}
	return tasks
}

func (c *acpRuntime) syncBackgroundTasksLocked() {
	bg := c.background
	if bg == nil || c.sink == nil {
		return
	}
	tasks := c.buildBackgroundTasksLocked("")
	if len(tasks) > 0 {
		bg.hadBackgroundWait = true
	}
	if slices.Equal(bg.publishedTasks, tasks) {
		return
	}
	bg.publishedTasks = slices.Clone(tasks)
	sink := c.sink
	c.mu.Unlock()
	sink.SetBackgroundTasks(tasks)
	c.mu.Lock()
}

func (c *acpRuntime) finalizeBackgroundOutcomeLocked(outcome, taskTerminalStatus string) {
	bg := c.background
	if bg == nil || c.sink == nil {
		return
	}
	if outcome != "" {
		bg.terminalOutcome = outcome
	}
	var tasks []model.BackgroundTask
	if taskTerminalStatus != "" {
		tasks = c.buildBackgroundTasksLocked(taskTerminalStatus)
		if len(tasks) == 0 && len(bg.publishedTasks) > 0 {
			tasks = slices.Clone(bg.publishedTasks)
			for i := range tasks {
				if tasks[i].Status == "running" || tasks[i].Status == "quiet" {
					tasks[i].Status = taskTerminalStatus
				}
				tasks[i].CanStop = false
			}
		}
	}
	changedTasks := !slices.Equal(bg.publishedTasks, tasks)
	bg.publishedTasks = slices.Clone(tasks)
	sink := c.sink
	c.mu.Unlock()
	if changedTasks {
		sink.SetBackgroundTasks(tasks)
	}
	if outcome != "" {
		sink.SetBackgroundOutcome(outcome)
	}
	c.mu.Lock()
}

func (c *acpRuntime) requestFinishBackgroundWaiting() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	bg := c.background
	if !c.active || bg == nil || !bg.finishWaitAllowed || !c.hasPostToolReplyLocked() || c.hasPendingUserRequestLocked() {
		return ErrNotWaitingBackground
	}
	select {
	case bg.finishWait <- struct{}{}:
	default:
	}
	return nil
}

func (c *acpRuntime) finishBackgroundCommandItemLocked(toolID, status string) error {
	item, ok := c.items["tool-"+toolID]
	if !ok || item.Status != "running" {
		return nil
	}
	item.Status = status
	return c.emit(item)
}

func (c *acpRuntime) releaseOrphanedCommandsLocked(ids []string, status string) error {
	bg := c.background
	for _, id := range ids {
		delete(bg.runningPastUsage, id)
		delete(bg.commandStarted, id)
		delete(bg.commandQuiet, id)
		delete(bg.commandPreview, id)
		delete(bg.commandRedirect, id)
		if err := c.finishBackgroundCommandItemLocked(id, status); err != nil {
			return err
		}
	}
	if len(ids) > 0 {
		c.orphanedBackground = true
	}
	return nil
}

type antigravityCommandLogWatch struct {
	size         int64
	modTime      time.Time
	redirectSize int64
	redirectMod  time.Time
	silentSince  time.Time
}

type antigravityCommandMonitor struct {
	holdTimer         *time.Timer
	pollTimer         *time.Timer
	logWatches        map[string]*antigravityCommandLogWatch
	holdDeadline      time.Time
	holdEnteredAt     time.Time
	nextPoll          time.Time
	lastPoll          time.Time
	finishWaitEnabled bool
}

func newAntigravityCommandMonitor() *antigravityCommandMonitor {
	holdTimer := time.NewTimer(antigravityCommandHoldTimeout)
	holdTimer.Stop()
	pollTimer := time.NewTimer(antigravityCommandPollInterval)
	pollTimer.Stop()
	return &antigravityCommandMonitor{
		holdTimer:  holdTimer,
		pollTimer:  pollTimer,
		logWatches: map[string]*antigravityCommandLogWatch{},
	}
}

func (m *antigravityCommandMonitor) stopTimers() {
	if m == nil {
		return
	}
	m.holdTimer.Stop()
	m.pollTimer.Stop()
}

func (m *antigravityCommandMonitor) resetHoldWindow() {
	m.holdDeadline = time.Time{}
	m.holdEnteredAt = time.Time{}
	m.nextPoll = time.Time{}
	m.lastPoll = time.Time{}
}

func (m *antigravityCommandMonitor) pauseForPendingRequestLocked(c *acpRuntime, now time.Time) {
	m.holdDeadline = time.Time{}
	m.holdEnteredAt = now
	for _, w := range m.logWatches {
		w.silentSince = now
	}
	m.syncFinishWaitingLocked(c, false)
}

func (m *antigravityCommandMonitor) syncFinishWaitingLocked(c *acpRuntime, enabled bool) {
	if c.background != nil {
		c.background.finishWaitAllowed = enabled
	}
	if m.finishWaitEnabled == enabled || c.sink == nil {
		return
	}
	m.finishWaitEnabled = enabled
	var fn func() error
	if enabled {
		fn = c.requestFinishBackgroundWaiting
	}
	c.mu.Unlock()
	c.sink.SetFinishWaiting(fn)
	c.mu.Lock()
}

func (m *antigravityCommandMonitor) close(c *acpRuntime) {
	if m == nil {
		return
	}
	m.stopTimers()
	c.mu.Lock()
	m.syncFinishWaitingLocked(c, false)
	c.mu.Unlock()
}

func (m *antigravityCommandMonitor) armLocked(c *acpRuntime, activeHold, watchExternalRequest bool) (<-chan time.Time, <-chan time.Time) {
	if !activeHold {
		if watchExternalRequest {
			now := time.Now()
			m.holdDeadline = time.Time{}
			m.holdEnteredAt = now
			for _, w := range m.logWatches {
				w.silentSince = now
			}
			if m.nextPoll.IsZero() {
				m.nextPoll = now.Add(antigravityCommandPollInterval)
			}
			m.pollTimer.Reset(max(time.Duration(0), time.Until(m.nextPoll)))
			return nil, m.pollTimer.C
		}
		m.resetHoldWindow()
		return nil, nil
	}
	now := time.Now()
	if m.holdDeadline.IsZero() {
		m.holdDeadline = now.Add(antigravityCommandHoldTimeout)
	}
	m.holdTimer.Reset(max(time.Duration(0), time.Until(m.holdDeadline)))
	holdTimeout := m.holdTimer.C
	var pollTimeout <-chan time.Time
	if c.background.commandProbe != nil {
		if m.holdEnteredAt.IsZero() {
			m.holdEnteredAt = now
		}
		if m.nextPoll.IsZero() {
			m.nextPoll = now.Add(antigravityCommandPollInterval)
		}
		m.pollTimer.Reset(max(time.Duration(0), time.Until(m.nextPoll)))
		pollTimeout = m.pollTimer.C
	}
	return holdTimeout, pollTimeout
}

func (c *acpRuntime) armInFlightCommandMonitor(mon *antigravityCommandMonitor) (uint64, <-chan time.Time, <-chan time.Time, bool) {
	if mon == nil || c.background == nil {
		return 0, nil, nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for {
		preGen := c.background.generation
		candidates := c.inFlightCommandCandidatesLocked()
		externalPending := candidates && c.hasExternalPendingRequestLocked()
		activeHold := candidates && !externalPending
		mon.syncFinishWaitingLocked(c, c.canStopBackgroundWaitLocked(true))
		c.syncBackgroundTasksLocked()
		if c.err != nil {
			mon.resetHoldWindow()
			return 0, nil, nil, false
		}
		if c.background.generation != preGen {
			continue
		}
		holdTimeout, pollTimeout := mon.armLocked(c, activeHold, externalPending)
		return preGen, holdTimeout, pollTimeout, true
	}
}

type antigravityBackgroundCommandError struct {
	message string
}

func (e antigravityBackgroundCommandError) Error() string {
	return e.message
}

const antigravityCommandErrorLabelMaxRunes = 80

func (c *acpRuntime) backgroundCommandLabelLocked(id string) string {
	var raw string
	if item, ok := c.items["tool-"+id]; ok {
		if title := strings.TrimSpace(item.Title); title != "" && !isGenericACPToolTitle(title, model.ToolActionCommand) {
			raw = title
		}
	}
	if raw == "" {
		if tool := c.tools[id]; tool != nil {
			input := obj(tool.RawInput)
			raw = strings.TrimSpace(cmp.Or(
				str(input["CommandLine"]),
				str(input["command_line"]),
				str(input["commandLine"]),
				str(input["command"]),
			))
			if raw == "" && !isGenericACPToolTitle(tool.Title, model.ToolActionCommand) {
				raw = strings.TrimSpace(tool.Title)
			}
		}
	}
	if raw == "" {
		return ""
	}
	for line := range strings.SplitSeq(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		compact := strings.Join(fields, " ")
		runes := []rune(compact)
		if len(runes) > antigravityCommandErrorLabelMaxRunes {
			return string(runes[:antigravityCommandErrorLabelMaxRunes-1]) + "…"
		}
		return compact
	}
	return ""
}

func (c *acpRuntime) backgroundCommandTimeoutErrorLocked(ids []string, silent bool) error {
	sorted := slices.Clone(ids)
	slices.Sort(sorted)
	labels := make([]string, 0, len(sorted))
	for _, id := range sorted {
		if label := c.backgroundCommandLabelLocked(id); label != "" {
			labels = append(labels, fmt.Sprintf("%q", label))
		}
	}
	var subject string
	switch len(labels) {
	case 0:
		subject = "Antigravity background command"
	case 1:
		subject = fmt.Sprintf("Antigravity background command %s", labels[0])
	default:
		subject = fmt.Sprintf("Antigravity background commands (%s)", strings.Join(labels, ", "))
	}
	if silent {
		minutes := max(1, int(antigravityCommandSilentTimeout/time.Minute))
		return antigravityBackgroundCommandError{
			message: fmt.Sprintf("%s produced no output for %d minutes and was stopped.", subject, minutes),
		}
	}
	minutes := max(1, int(antigravityCommandHoldTimeout/time.Minute))
	return antigravityBackgroundCommandError{
		message: fmt.Sprintf("%s did not finish within %d minutes and was stopped.", subject, minutes),
	}
}

func (c *acpRuntime) finishHeldCommandsResultLocked(mon *antigravityCommandMonitor, inFlight bool, timeoutErr error) (bool, acp.PromptResponse, error) {
	bg := c.background
	mon.resetHoldWindow()
	bg.settling = false
	bg.replyPending = false
	bg.replyText = false
	if !inFlight {
		if c.turnReplyTextID != "" && c.turnReplyClosedByUsage {
			if err := c.markTurnReplyFinal(); err != nil {
				return false, acp.PromptResponse{}, err
			}
		}
		return false, acp.PromptResponse{}, nil
	}
	// Leaving an in-flight session/prompt early abandons the live RPC; never park
	// this resident into the idle pool.
	c.orphanedBackground = true
	mon.syncFinishWaitingLocked(c, false)
	if c.hasPostToolReplyLocked() {
		if err := c.finishMessage(); err != nil {
			return false, acp.PromptResponse{}, err
		}
		if err := c.markTurnReplyFinal(); err != nil {
			return false, acp.PromptResponse{}, err
		}
		return true, acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
	}
	if timeoutErr == nil {
		timeoutErr = antigravityBackgroundCommandError{message: "Antigravity background command was stopped."}
	}
	return true, acp.PromptResponse{}, timeoutErr
}

func (c *acpRuntime) handleFinishWaitingLocked(mon *antigravityCommandMonitor, inFlight bool) (bool, acp.PromptResponse, error) {
	bg := c.background
	if !c.canStopBackgroundWaitLocked(inFlight) {
		return false, acp.PromptResponse{}, nil
	}
	c.finalizeBackgroundOutcomeLocked("stopped", "stopped")
	ids := slices.Collect(maps.Keys(bg.runningPastUsage))
	if err := c.releaseOrphanedCommandsLocked(ids, "interrupted"); err != nil {
		return false, acp.PromptResponse{}, err
	}
	for _, id := range ids {
		delete(mon.logWatches, id)
	}
	if len(bg.childCalls) > 0 {
		for id := range bg.childCalls {
			if agent := c.subagents[id]; agent != nil && agent.item.Status == "running" {
				agent.finish("interrupted", "")
				if err := agent.publish(c.sink); err != nil {
					return false, acp.PromptResponse{}, err
				}
			}
			delete(bg.childCalls, id)
			delete(bg.childStates, id)
		}
		c.orphanedBackground = true
	}
	return c.finishHeldCommandsResultLocked(mon, inFlight, nil)
}

func (c *acpRuntime) handleCommandPollLocked(mon *antigravityCommandMonitor, gen uint64, inFlight bool) (bool, acp.PromptResponse, error) {
	bg := c.background
	stillHeld := func() bool {
		if inFlight {
			return c.inFlightCommandHoldLocked()
		}
		return bg.heldOnlyByCommands(c.tools) && !c.hasPendingUserRequestLocked()
	}
	if c.err != nil || bg.generation != gen {
		return false, acp.PromptResponse{}, nil
	}
	now := time.Now()
	if c.hasPendingUserRequestLocked() {
		mon.pauseForPendingRequestLocked(c, now)
		mon.lastPoll = now
		mon.nextPoll = now.Add(antigravityCommandPollInterval)
		return false, acp.PromptResponse{}, nil
	}
	if bg.commandProbe == nil || !stillHeld() {
		mon.nextPoll = time.Time{}
		return false, acp.PromptResponse{}, nil
	}
	if !mon.lastPoll.IsZero() {
		elapsed := now.Sub(mon.lastPoll)
		wallElapsed := now.Round(0).Sub(mon.lastPoll.Round(0))
		if elapsed > antigravityCommandPollInterval+30*time.Second || wallElapsed > antigravityCommandPollInterval+30*time.Second {
			// Host sleep or timer stall: do not treat sleep time as command silence.
			mon.holdEnteredAt = now
			for _, w := range mon.logWatches {
				w.silentSince = now
			}
		}
	}
	mon.lastPoll = now
	mon.nextPoll = now.Add(antigravityCommandPollInterval)
	ids := slices.Collect(maps.Keys(bg.runningPastUsage))
	type redirectProbe struct {
		target  string
		size    int64
		modTime time.Time
		preview string
		ok      bool
	}
	redirects := make(map[string]redirectProbe, len(ids))
	for _, id := range ids {
		if target := extractShellRedirectTarget(c.backgroundCommandRawLocked(id)); target != "" {
			redirects[id] = redirectProbe{target: target}
		}
	}
	cwd := c.cwd
	startedCopy := maps.Clone(bg.commandStarted)
	probe := bg.commandProbe
	c.mu.Unlock()
	statuses := probe(c.ctx, ids)
	for id, rp := range redirects {
		size, modTime, preview, ok := probeRedirectedOutput(cwd, rp.target, startedCopy[id])
		rp.size, rp.modTime, rp.preview, rp.ok = size, modTime, preview, ok
		redirects[id] = rp
	}
	c.mu.Lock()
	if c.err != nil {
		return false, acp.PromptResponse{}, nil
	}
	if err := c.ctx.Err(); err != nil {
		return false, acp.PromptResponse{}, err
	}
	if c.hasPendingUserRequestLocked() {
		mon.pauseForPendingRequestLocked(c, time.Now())
		return false, acp.PromptResponse{}, nil
	}
	if bg.generation != gen || !stillHeld() {
		return false, acp.PromptResponse{}, nil
	}
	for id := range mon.logWatches {
		if _, ok := bg.runningPastUsage[id]; !ok {
			delete(mon.logWatches, id)
		}
	}
	type doneCommand struct {
		id     string
		status string
	}
	var doneCmds []doneCommand
	for _, id := range ids {
		st, ok := statuses[id]
		if !ok {
			continue
		}
		if st.done {
			doneCmds = append(doneCmds, doneCommand{id: id, status: st.terminalStatus})
			continue
		}
		rp := redirects[id]
		if rp.target != "" {
			if rp.ok && rp.size > 0 {
				bg.commandRedirect[id] = fmt.Sprintf("%s (%s)", rp.target, formatCompactBytes(rp.size))
			} else {
				bg.commandRedirect[id] = rp.target
			}
		}
		if st.outputPreview != "" {
			bg.commandPreview[id] = st.outputPreview
		} else if rp.ok && rp.preview != "" {
			bg.commandPreview[id] = rp.preview
		}

		w := mon.logWatches[id]
		grew := false
		if st.hasLog {
			if w == nil {
				silentSince := now
				startedAt := bg.commandStarted[id]
				if rp.ok && !rp.modTime.IsZero() && !rp.modTime.After(now) {
					silentSince = rp.modTime
				} else if !st.logModTime.IsZero() && !st.logModTime.After(now) &&
					(startedAt.IsZero() || !st.logModTime.Before(startedAt.Add(-time.Minute))) {
					silentSince = st.logModTime
				}
				w = &antigravityCommandLogWatch{
					size:         st.logSize,
					modTime:      st.logModTime,
					redirectSize: rp.size,
					redirectMod:  rp.modTime,
					silentSince:  silentSince,
				}
				mon.logWatches[id] = w
			} else {
				if st.logSize != w.size || !st.logModTime.Equal(w.modTime) {
					w.size = st.logSize
					w.modTime = st.logModTime
					grew = true
				}
				if rp.ok && (rp.size != w.redirectSize || !rp.modTime.Equal(w.redirectMod)) {
					w.redirectSize = rp.size
					w.redirectMod = rp.modTime
					grew = true
				}
			}
		} else if w == nil {
			silentSince := now
			if rp.ok && !rp.modTime.IsZero() && !rp.modTime.After(now) {
				silentSince = rp.modTime
			} else if startedAt := bg.commandStarted[id]; !startedAt.IsZero() && !startedAt.After(now) {
				silentSince = startedAt
			}
			w = &antigravityCommandLogWatch{
				size:         -1,
				redirectSize: rp.size,
				redirectMod:  rp.modTime,
				silentSince:  silentSince,
			}
			mon.logWatches[id] = w
		} else if rp.ok && (rp.size != w.redirectSize || !rp.modTime.Equal(w.redirectMod)) {
			w.redirectSize = rp.size
			w.redirectMod = rp.modTime
			grew = true
		}

		if grew {
			w.silentSince = now
			mon.holdDeadline = time.Time{}
			delete(bg.commandQuiet, id)
		} else if w != nil && now.Sub(w.silentSince) >= antigravityCommandSilentTimeout && now.Sub(mon.holdEnteredAt) >= antigravityCommandGraceTimeout {
			// Do NOT silently auto-kill running background commands when stdout
			// is quiet (e.g. redirected output or waiting on slow RPCs). Surface
			// a calm "quiet" state so the user can inspect output or stop manually.
			bg.commandQuiet[id] = w.silentSince
		}
	}
	for _, dc := range doneCmds {
		delete(bg.runningPastUsage, dc.id)
		delete(bg.commandStarted, dc.id)
		delete(bg.commandQuiet, dc.id)
		delete(bg.commandPreview, dc.id)
		delete(bg.commandRedirect, dc.id)
		delete(mon.logWatches, dc.id)
		if err := c.finishBackgroundCommandItemLocked(dc.id, dc.status); err != nil {
			return false, acp.PromptResponse{}, err
		}
	}
	c.syncBackgroundTasksLocked()
	if len(doneCmds) > 0 && len(bg.runningPastUsage) == 0 {
		if inFlight {
			mon.resetHoldWindow()
			mon.syncFinishWaitingLocked(c, false)
		} else {
			bg.settling = true
		}
		return false, acp.PromptResponse{}, nil
	}
	return false, acp.PromptResponse{}, nil
}

func (c *acpRuntime) handleCommandHoldExpiredLocked(mon *antigravityCommandMonitor, gen uint64, inFlight bool) (bool, acp.PromptResponse, error) {
	bg := c.background
	stillHeld := func() bool {
		if inFlight {
			return c.inFlightCommandHoldLocked()
		}
		return bg.heldOnlyByCommands(c.tools) && !c.hasPendingUserRequestLocked()
	}
	if c.err != nil || bg.generation != gen {
		return false, acp.PromptResponse{}, nil
	}
	if c.hasPendingUserRequestLocked() {
		mon.pauseForPendingRequestLocked(c, time.Now())
		return false, acp.PromptResponse{}, nil
	}
	if !stillHeld() {
		return false, acp.PromptResponse{}, nil
	}
	if inFlight && bg.probe != nil {
		state, ok, err := c.probeAntigravityBackgroundLocked()
		if err != nil {
			return false, acp.PromptResponse{}, err
		}
		if !ok || state != antigravityProbeIdle || !stillHeld() {
			mon.holdDeadline = time.Time{}
			return false, acp.PromptResponse{}, nil
		}
	}
	ids := slices.Collect(maps.Keys(bg.runningPastUsage))
	if c.hasPostToolReplyLocked() {
		c.finalizeBackgroundOutcomeLocked("timed_out", "interrupted")
	}
	if err := c.releaseOrphanedCommandsLocked(ids, "unknown"); err != nil {
		return false, acp.PromptResponse{}, err
	}
	for _, id := range ids {
		delete(mon.logWatches, id)
	}
	return c.finishHeldCommandsResultLocked(mon, inFlight, c.backgroundCommandTimeoutErrorLocked(ids, false))
}

func (background *antigravityBackground) startRequest() {
	background.requests++
	if background.waiting {
		background.settling = false
		background.replyPending = true
		background.replyText = false
	}
	background.signal()
}

func (c *acpRuntime) finishAntigravityRequest() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.background.requests--
	if c.background.waiting {
		c.background.settling = false
		c.background.replyPending = true
		c.background.replyText = false
	}
	c.background.signal()
}

func (c *acpRuntime) awaitPromptBoundary(result acp.PromptResponse, wake <-chan struct{}, queued bool, mon *antigravityCommandMonitor) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	background := c.background
	if result.StopReason != acp.StopReasonEndTurn || background == nil {
		return false, nil
	}
	replyTimer := time.NewTimer(antigravityReplyTimeout)
	replyTimer.Stop()
	defer replyTimer.Stop()
	settleTimer := time.NewTimer(antigravitySettleTimeout)
	settleTimer.Stop()
	defer settleTimer.Stop()
	replySettleTimer := time.NewTimer(antigravitySettleTimeout)
	replySettleTimer.Stop()
	defer replySettleTimer.Stop()

	ownsMonitor := mon == nil
	if ownsMonitor {
		mon = newAntigravityCommandMonitor()
	}
	defer func() {
		background.waiting = false
		mon.stopTimers()
		mon.syncFinishWaitingLocked(c, false)
	}()

	var generatingSince, childIdleSince, childReplySince time.Time
	for c.err == nil && (len(background.runningPastUsage) > 0 || background.requests > 0 || background.replyPending || background.settling || len(background.childCalls) > 0) {
		background.waiting = true
		if queued && c.ctx.Err() == nil {
			return true, nil
		}
		preGen := background.generation
		commandCandidates := background.heldOnlyByCommands(c.tools)
		externalPending := commandCandidates && c.hasExternalPendingRequestLocked()
		activeCommandHold := commandCandidates && !externalPending
		mon.syncFinishWaitingLocked(c, c.canStopBackgroundWaitLocked(false))
		c.syncBackgroundTasksLocked()
		if c.err != nil {
			return false, nil
		}
		if background.generation != preGen {
			continue
		}
		var replyTimeout, settleTimeout, commandHoldTimeout, commandPollTimeout, replySettleTimeout <-chan time.Time
		if len(background.runningPastUsage) == 0 && background.requests == 0 {
			mon.resetHoldWindow()
			if background.settling || len(background.childCalls) > 0 {
				settleTimer.Reset(antigravitySettleTimeout)
				settleTimeout = settleTimer.C
			} else {
				generatingSince = time.Time{}
				childIdleSince = time.Time{}
				childReplySince = time.Time{}
				replyTimer.Reset(antigravityReplyTimeout)
				replyTimeout = replyTimer.C
			}
		} else {
			generatingSince = time.Time{}
			childIdleSince = time.Time{}
			childReplySince = time.Time{}
			commandHoldTimeout, commandPollTimeout = mon.armLocked(c, activeCommandHold, externalPending)
			if background.requests == 0 && c.turnReplyTextID != "" && c.turnReplyClosedByUsage {
				replySettleTimer.Reset(antigravitySettleTimeout)
				replySettleTimeout = replySettleTimer.C
			}
		}
		gen := background.generation
		c.mu.Unlock()
		var err error
		settled := false
		replySettled := false
		changed := false
		commandHoldExpired := false
		commandPollFired := false
		finishRequested := false
		select {
		case <-wake:
			queued = true
		case <-background.changed:
			changed = true
		case <-background.finishWait:
			finishRequested = true
		case <-c.ctx.Done():
			err = c.ctx.Err()
		case <-c.conn.Done():
			err = errors.Join(ErrUnconfirmed, errors.New("Antigravity disconnected while waiting for background work"))
		case <-settleTimeout:
			settled = true
		case <-replySettleTimeout:
			replySettled = true
		case <-replyTimeout:
			err = errors.Join(ErrUnconfirmed, errors.New("Antigravity did not report back after its background command exited"))
		case <-commandHoldTimeout:
			commandHoldExpired = true
		case <-commandPollTimeout:
			commandPollFired = true
		}
		c.mu.Lock()
		replyTimer.Stop()
		settleTimer.Stop()
		mon.stopTimers()
		replySettleTimer.Stop()
		if changed {
			generatingSince = time.Time{}
			childIdleSince = time.Time{}
			childReplySince = time.Time{}
			mon.resetHoldWindow()
		}
		if err != nil {
			return false, err
		}
		if finishRequested {
			if _, _, err := c.handleFinishWaitingLocked(mon, false); err != nil {
				return false, err
			}
			continue
		}
		if replySettled {
			if c.err == nil && background.generation == gen && c.turnReplyClosedByUsage {
				if err := c.markTurnReplyFinal(); err != nil {
					return false, err
				}
			}
			continue
		}
		if commandPollFired {
			if _, _, err := c.handleCommandPollLocked(mon, gen, false); err != nil {
				return false, err
			}
			continue
		}
		if commandHoldExpired {
			if _, _, err := c.handleCommandHoldExpiredLocked(mon, gen, false); err != nil {
				return false, err
			}
			continue
		}
		if !settled {
			continue
		}
		if c.err != nil || len(background.runningPastUsage) > 0 || background.requests > 0 {
			continue
		}
		if len(background.childCalls) > 0 {
			active, err := c.checkAntigravityChildrenLocked()
			if err != nil {
				return false, err
			}
			if background.generation == gen && c.err == nil && c.turnReplyClosedByUsage {
				if err := c.markTurnReplyFinal(); err != nil {
					return false, err
				}
			}
			if active {
				generatingSince = time.Time{}
				childIdleSince = time.Time{}
				childReplySince = time.Time{}
				continue
			}
		}
		if !background.settling && background.replyPending && len(background.childCalls) > 0 {
			if background.probe != nil {
				state, ok, err := c.probeAntigravityBackgroundLocked()
				if err != nil {
					return false, err
				}
				if !ok {
					continue
				}
				switch state {
				case antigravityProbePending, antigravityProbeGenerating:
					childIdleSince = time.Time{}
					if childReplySince.IsZero() {
						childReplySince = time.Now()
					} else if time.Since(childReplySince) >= antigravityReplyTimeout {
						if err := c.finishRemainingAntigravityChildrenLocked(); err != nil {
							return false, err
						}
						return false, errors.New("Antigravity stopped responding after its subagent reported")
					}
				default:
					childReplySince = time.Time{}
					if childIdleSince.IsZero() {
						childIdleSince = time.Now()
					} else if time.Since(childIdleSince) >= antigravityChildIdleGrace {
						if err := c.finishRemainingAntigravityChildrenLocked(); err != nil {
							return false, err
						}
						background.replyPending = false
						background.replyText = false
					}
				}
			} else {
				if childReplySince.IsZero() {
					childReplySince = time.Now()
				} else if time.Since(childReplySince) >= antigravityChildReplyTimeout {
					if err := c.finishRemainingAntigravityChildrenLocked(); err != nil {
						return false, err
					}
					background.replyPending = false
					background.replyText = false
				}
			}
			continue
		}
		if !background.settling && len(background.childCalls) == 0 {
			continue
		}
		state, ok, err := c.probeAntigravityBackgroundLocked()
		if err != nil {
			return false, err
		}
		if !ok {
			continue
		}
		switch state {
		case antigravityProbePending:
			if c.turnReplyClosedByUsage {
				if err := c.markTurnReplyFinal(); err != nil {
					return false, err
				}
			}
			generatingSince = time.Time{}
			background.settling = false
			background.replyPending = true
			background.replyText = false
		case antigravityProbeGenerating:
			if generatingSince.IsZero() {
				generatingSince = time.Now()
			} else if time.Since(generatingSince) >= antigravityReplyTimeout {
				if len(background.childCalls) > 0 {
					if err := c.finishRemainingAntigravityChildrenLocked(); err != nil {
						return false, err
					}
					return false, errors.New("Antigravity stopped responding after its subagent reported")
				}
				return false, errors.Join(ErrUnconfirmed, errors.New("Antigravity did not report back after its background command exited"))
			}
		default:
			if err := c.finishRemainingAntigravityChildrenLocked(); err != nil {
				return false, err
			}
			background.settling = false
			background.replyPending = false
			background.replyText = false
		}
	}
	return false, nil
}

func (c *acpRuntime) probeAntigravityBackgroundLocked() (antigravityProbeState, bool, error) {
	bg := c.background
	gen := bg.generation
	probe := bg.probe
	state := antigravityProbeIdle
	if probe != nil {
		c.mu.Unlock()
		state = probe(c.ctx)
		c.mu.Lock()
	}
	if c.err != nil {
		return antigravityProbeIdle, false, nil
	}
	if err := c.ctx.Err(); err != nil {
		return antigravityProbeIdle, false, err
	}
	if bg.generation != gen {
		return antigravityProbeIdle, false, nil
	}
	return state, true, nil
}

// One observer spans both session/prompt and the background wait, including
// steers. Only quiet boundary checks may release calls or change reply timers.
func (c *acpRuntime) pollAntigravityChildren() func() {
	ctx, cancel := context.WithCancel(c.ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(antigravityChildPollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				c.mu.Lock()
				if err := c.refreshAntigravityChildrenLocked(ctx); err != nil {
					c.err = err
					c.cancel()
				}
				c.mu.Unlock()
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

func (c *acpRuntime) refreshAntigravityChildrenLocked(ctx context.Context) error {
	bg := c.background
	last := bg.lastChildCheck
	if len(bg.childCalls) == 0 || c.err != nil || time.Since(last) < antigravityChildPollInterval {
		return nil
	}
	calls := maps.Clone(bg.childCalls)
	c.mu.Unlock()
	outcomes, err := bg.childProbe(ctx, calls)
	c.mu.Lock()
	// A newer boundary probe wins. Unrelated parent activity must not
	// starve updates, and missing records mid-write are not completion.
	if err != nil || ctx.Err() != nil || c.err != nil || bg.lastChildCheck != last {
		return nil
	}
	for id, outcome := range outcomes {
		agent := c.subagents[id]
		if agent == nil || bg.childCalls[id] != calls[id] || outcome.partial {
			continue
		}
		if err := c.publishAntigravityChildLocked(id, agent, outcome); err != nil {
			return err
		}
	}
	return nil
}

// Called at a quiet prompt/response boundary. Leave the ACP reader free to
// receive the next tool, permission request or reply while reading the store.
func (c *acpRuntime) checkAntigravityChildrenLocked() (bool, error) {
	bg := c.background
	gen := bg.generation
	calls := maps.Clone(bg.childCalls)
	c.mu.Unlock()
	outcomes, err := bg.childProbe(c.ctx, calls)
	c.mu.Lock()
	if err := c.ctx.Err(); err != nil {
		return false, err
	}
	if bg.generation != gen || c.err != nil {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	bg.lastChildCheck = time.Now()
	active := false
	for id := range calls {
		agent := c.subagents[id]
		if agent == nil {
			delete(bg.childCalls, id)
			delete(bg.childStates, id)
			continue
		}
		prev := bg.childStates[id]
		outcome, ok := outcomes[id]
		switch {
		case !ok:
			// Fail open: nothing proves this child is still running.
			if agent.item.Status == "running" {
				agent.finish("completed", "")
				if err := agent.publish(c.sink); err != nil {
					return false, err
				}
			}
			delete(bg.childCalls, id)
			delete(bg.childStates, id)
			continue
		case outcome.status == "running":
			active = true
		case outcome.status == "reported" && prev == "running" && !bg.settling:
			bg.replyPending = true
		}
		bg.childStates[id] = outcome.status
		if err := c.publishAntigravityChildLocked(id, agent, outcome); err != nil {
			return false, err
		}
	}
	if active && bg.settling {
		bg.settling = false
		bg.replyPending = false
	}
	c.syncBackgroundTasksLocked()
	return active, nil
}

func (c *acpRuntime) publishAntigravityChildLocked(id string, agent *subagent, outcome antigravityChildOutcome) error {
	report := clip(outcome.report)
	if outcome.status == "running" {
		if agent.item.Status != "running" {
			agent.restart()
		} else if report == "" || agent.detail.Progress == report {
			return nil
		}
		agent.detail.Progress = report
		return agent.publish(c.sink)
	}

	status := "completed"
	if outcome.status == "interrupted" {
		status = "interrupted"
	}
	finishedAt := agent.detail.FinishedAt
	if agent.item.Status != status {
		finishedAt = ""
	}
	if status == "completed" && !outcome.reportedAt.IsZero() {
		start, err := time.Parse(time.RFC3339Nano, agent.detail.StartedAt)
		if err == nil && !outcome.reportedAt.Before(start) && !outcome.reportedAt.After(time.Now()) {
			finishedAt = outcome.reportedAt.UTC().Format(time.RFC3339Nano)
		}
	}
	if agent.item.Status == status && (report == "" || agent.item.Text == report) && agent.detail.FinishedAt == finishedAt {
		return nil
	}
	if status == "completed" {
		before := len(agent.item.ImageFiles)
		agent.addImages(extractExistingImagePaths(outcome.report, c.cwd))
		if agent.imageGenerator {
			c.recordGeneratedImages(id, agent.item.ImageFiles[before:])
		}
	}
	agent.detail.FinishedAt = finishedAt
	agent.finish(status, report)
	return agent.publish(c.sink)
}

func (c *acpRuntime) finishRemainingAntigravityChildrenLocked() error {
	bg := c.background
	for id := range bg.childCalls {
		if agent := c.subagents[id]; agent != nil && agent.item.Status == "running" {
			agent.finish("completed", "")
			if err := agent.publish(c.sink); err != nil {
				return err
			}
		}
		delete(bg.childCalls, id)
		delete(bg.childStates, id)
	}
	return nil
}
