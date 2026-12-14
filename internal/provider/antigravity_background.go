package provider

import (
	"cmp"
	"context"
	"errors"
	"maps"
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
	changed          chan struct{}
	finishWait       chan struct{}
	runningPastUsage map[string]bool
	commandStarted   map[string]time.Time
	requests         int
	waiting          bool
	replyPending     bool
	replyText        bool
	settling         bool
	generation       uint64
	probe            func(context.Context) antigravityProbeState
	childProbe       antigravityChildProbe
	commandProbe     antigravityCommandProbe
	childCalls       map[string]int
	childStates      map[string]string
	lastChildCheck   time.Time
}

func newAntigravityBackground() *antigravityBackground {
	return &antigravityBackground{
		changed:          make(chan struct{}, 1),
		finishWait:       make(chan struct{}, 1),
		runningPastUsage: map[string]bool{},
		commandStarted:   map[string]time.Time{},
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
		} else if background.replyPending {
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
			if isAntigravityBackgroundCommand(tool) {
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

func (c *acpRuntime) requestFinishBackgroundWaiting() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	bg := c.background
	if !c.active || bg == nil || !bg.waiting || !bg.heldOnlyByCommands(c.tools) || !c.hasPostToolReplyLocked() {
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
	size        int64
	modTime     time.Time
	silentSince time.Time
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

func (c *acpRuntime) awaitPromptBoundary(result acp.PromptResponse, wake <-chan struct{}, queued bool) (bool, error) {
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
	commandHoldTimer := time.NewTimer(antigravityCommandHoldTimeout)
	commandHoldTimer.Stop()
	defer commandHoldTimer.Stop()
	commandPollTimer := time.NewTimer(antigravityCommandPollInterval)
	commandPollTimer.Stop()
	defer commandPollTimer.Stop()
	replySettleTimer := time.NewTimer(antigravitySettleTimeout)
	replySettleTimer.Stop()
	defer replySettleTimer.Stop()

	finishWaitingEnabled := false
	setFinishWaiting := func(enabled bool) {
		if finishWaitingEnabled == enabled || c.sink == nil {
			return
		}
		finishWaitingEnabled = enabled
		var fn func() error
		if enabled {
			fn = c.requestFinishBackgroundWaiting
		}
		c.mu.Unlock()
		c.sink.SetFinishWaiting(fn)
		c.mu.Lock()
	}
	defer setFinishWaiting(false)

	logWatches := map[string]*antigravityCommandLogWatch{}
	var generatingSince, childIdleSince, childReplySince, commandHoldDeadline, holdEnteredAt, nextCommandPoll, lastCommandPoll time.Time
	for c.err == nil && (len(background.runningPastUsage) > 0 || background.requests > 0 || background.replyPending || background.settling || len(background.childCalls) > 0) {
		background.waiting = true
		if queued && c.ctx.Err() == nil {
			return true, nil
		}
		preGen := background.generation
		canFinishWaiting := background.heldOnlyByCommands(c.tools) && c.hasPostToolReplyLocked()
		setFinishWaiting(canFinishWaiting)
		if c.err != nil {
			return false, nil
		}
		if background.generation != preGen {
			continue
		}
		var replyTimeout, settleTimeout, commandHoldTimeout, commandPollTimeout, replySettleTimeout <-chan time.Time
		if len(background.runningPastUsage) == 0 && background.requests == 0 {
			commandHoldDeadline = time.Time{}
			holdEnteredAt = time.Time{}
			nextCommandPoll = time.Time{}
			lastCommandPoll = time.Time{}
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
			if background.heldOnlyByCommands(c.tools) {
				now := time.Now()
				if commandHoldDeadline.IsZero() {
					commandHoldDeadline = now.Add(antigravityCommandHoldTimeout)
				}
				commandHoldTimer.Reset(max(time.Duration(0), time.Until(commandHoldDeadline)))
				commandHoldTimeout = commandHoldTimer.C
				if background.commandProbe != nil {
					if holdEnteredAt.IsZero() {
						holdEnteredAt = now
					}
					if nextCommandPoll.IsZero() {
						nextCommandPoll = now.Add(antigravityCommandPollInterval)
					}
					commandPollTimer.Reset(max(time.Duration(0), time.Until(nextCommandPoll)))
					commandPollTimeout = commandPollTimer.C
				}
			} else {
				commandHoldDeadline = time.Time{}
				holdEnteredAt = time.Time{}
				nextCommandPoll = time.Time{}
				lastCommandPoll = time.Time{}
			}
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
		commandHoldTimer.Stop()
		commandPollTimer.Stop()
		replySettleTimer.Stop()
		if changed {
			generatingSince = time.Time{}
			childIdleSince = time.Time{}
			childReplySince = time.Time{}
			commandHoldDeadline = time.Time{}
			holdEnteredAt = time.Time{}
			nextCommandPoll = time.Time{}
			lastCommandPoll = time.Time{}
		}
		if err != nil {
			return false, err
		}
		if finishRequested {
			if c.err != nil || !background.heldOnlyByCommands(c.tools) || !c.hasPostToolReplyLocked() {
				continue
			}
			ids := slices.Collect(maps.Keys(background.runningPastUsage))
			if err := c.releaseOrphanedCommandsLocked(ids, "interrupted"); err != nil {
				return false, err
			}
			for _, id := range ids {
				delete(logWatches, id)
			}
			if c.turnReplyTextID != "" && c.turnReplyClosedByUsage {
				if err := c.markTurnReplyFinal(); err != nil {
					return false, err
				}
			}
			commandHoldDeadline = time.Time{}
			holdEnteredAt = time.Time{}
			nextCommandPoll = time.Time{}
			lastCommandPoll = time.Time{}
			background.settling = false
			background.replyPending = false
			background.replyText = false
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
			if c.err != nil || background.generation != gen || !background.heldOnlyByCommands(c.tools) || background.commandProbe == nil {
				continue
			}
			now := time.Now()
			if !lastCommandPoll.IsZero() && now.Sub(lastCommandPoll) > antigravityCommandPollInterval+30*time.Second {
				// Host sleep or timer stall: do not treat sleep time as command silence.
				holdEnteredAt = now
				for _, w := range logWatches {
					w.silentSince = now
				}
			}
			lastCommandPoll = now
			nextCommandPoll = now.Add(antigravityCommandPollInterval)
			ids := slices.Collect(maps.Keys(background.runningPastUsage))
			probe := background.commandProbe
			c.mu.Unlock()
			statuses := probe(c.ctx, ids)
			c.mu.Lock()
			if c.err != nil {
				return false, nil
			}
			if err := c.ctx.Err(); err != nil {
				return false, err
			}
			if background.generation != gen || !background.heldOnlyByCommands(c.tools) {
				continue
			}
			for id := range logWatches {
				if _, ok := background.runningPastUsage[id]; !ok {
					delete(logWatches, id)
				}
			}
			type doneCommand struct {
				id     string
				status string
			}
			var doneCmds []doneCommand
			var silentExpired []string
			for _, id := range ids {
				st, ok := statuses[id]
				if !ok {
					continue
				}
				if st.done {
					doneCmds = append(doneCmds, doneCommand{id: id, status: st.terminalStatus})
					continue
				}
				if st.hasLog {
					w := logWatches[id]
					if w == nil {
						silentSince := now
						startedAt := background.commandStarted[id]
						if !st.logModTime.IsZero() && !st.logModTime.After(now) &&
							(startedAt.IsZero() || !st.logModTime.Before(startedAt.Add(-time.Minute))) {
							silentSince = st.logModTime
						}
						w = &antigravityCommandLogWatch{
							size:        st.logSize,
							modTime:     st.logModTime,
							silentSince: silentSince,
						}
						logWatches[id] = w
					} else if st.logSize != w.size || !st.logModTime.Equal(w.modTime) {
						w.size = st.logSize
						w.modTime = st.logModTime
						w.silentSince = now
						commandHoldDeadline = time.Time{}
					}
					if now.Sub(w.silentSince) >= antigravityCommandSilentTimeout && now.Sub(holdEnteredAt) >= antigravityCommandGraceTimeout {
						silentExpired = append(silentExpired, id)
					}
				}
			}
			for _, dc := range doneCmds {
				delete(background.runningPastUsage, dc.id)
				delete(background.commandStarted, dc.id)
				delete(logWatches, dc.id)
				if err := c.finishBackgroundCommandItemLocked(dc.id, dc.status); err != nil {
					return false, err
				}
			}
			if len(doneCmds) > 0 && len(background.runningPastUsage) == 0 {
				background.settling = true
				continue
			}
			if len(silentExpired) > 0 {
				state, ok, err := c.probeAntigravityBackgroundLocked()
				if err != nil {
					return false, err
				}
				if !ok || state != antigravityProbeIdle || !background.heldOnlyByCommands(c.tools) {
					continue
				}
				if err := c.releaseOrphanedCommandsLocked(silentExpired, "unknown"); err != nil {
					return false, err
				}
				for _, id := range silentExpired {
					delete(logWatches, id)
				}
				if len(background.runningPastUsage) == 0 {
					if c.turnReplyTextID != "" && c.turnReplyClosedByUsage {
						if err := c.markTurnReplyFinal(); err != nil {
							return false, err
						}
					}
					commandHoldDeadline = time.Time{}
					holdEnteredAt = time.Time{}
					nextCommandPoll = time.Time{}
					lastCommandPoll = time.Time{}
					background.settling = false
					background.replyPending = false
					background.replyText = false
				}
			}
			continue
		}
		if commandHoldExpired {
			if c.err != nil || background.generation != gen || !background.heldOnlyByCommands(c.tools) {
				continue
			}
			ids := slices.Collect(maps.Keys(background.runningPastUsage))
			if err := c.releaseOrphanedCommandsLocked(ids, "unknown"); err != nil {
				return false, err
			}
			for _, id := range ids {
				delete(logWatches, id)
			}
			if c.turnReplyTextID != "" && c.turnReplyClosedByUsage {
				if err := c.markTurnReplyFinal(); err != nil {
					return false, err
				}
			}
			commandHoldDeadline = time.Time{}
			holdEnteredAt = time.Time{}
			nextCommandPoll = time.Time{}
			lastCommandPoll = time.Time{}
			background.settling = false
			background.replyPending = false
			background.replyText = false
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
