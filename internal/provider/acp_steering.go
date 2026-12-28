package provider

import (
	"errors"
	"fmt"
	"strings"
	"time"

	acp "github.com/coder/acp-go-sdk"
)

const acpSteeringExtension = "_session/steering"

func (c *acpRuntime) steerMethod() string {
	info := c.initial.AgentInfo
	atLeast := func(minimum string) bool {
		if info == nil {
			return false
		}
		release := runtimeVersion(strings.TrimPrefix(info.Version, "v"))
		return versionAtLeast(release, minimum) && !(release == minimum && strings.Contains(info.Version, release+"-"))
	}
	if c.agyCLI && atLeast("1.5.0") {
		return "session/prompt"
	}
	capability := obj(c.initial.Meta["steering"])
	if capability["supported"] != true {
		return ""
	}
	for _, behavior := range arr(capability["idleBehaviors"]) {
		if behavior == "promptRequired" {
			return acpSteeringExtension
		}
	}
	if info == nil {
		return ""
	}
	switch strings.TrimPrefix(strings.TrimPrefix(info.Name, "@agentclientprotocol/"), "@zed-industries/") {
	case "codex-acp":
		if atLeast("2.4.0") {
			return acpSteeringExtension
		}
	case "claude-agent-acp", "claude-code-acp":
		if atLeast("0.65.0") {
			return acpSteeringExtension
		}
	}
	return ""
}

type acpPromptReply struct {
	method, id string
	sequence   int
	response   acp.PromptResponse
	err        error
}

func (c *acpRuntime) sendPrompt(blocks []acp.ContentBlock) (acp.PromptResponse, error) {
	return acp.SendRequest[acp.PromptResponse](c.conn, c.ctx, "session/prompt", acp.PromptRequest{SessionId: c.session, Prompt: blocks})
}

func (c *acpRuntime) injectPrompt(blocks []acp.ContentBlock) error {
	result, err := acp.SendRequest[struct{ Outcome string }](c.conn, c.ctx, acpSteeringExtension, acp.PromptRequest{
		SessionId: c.session, Prompt: blocks, Meta: object{"steering": object{"idleBehavior": "promptRequired"}},
	})
	if err != nil {
		return err
	}
	switch result.Outcome {
	case "injected":
		return nil
	case "promptRequired":
		return ErrSteerRejected
	default:
		return fmt.Errorf("unexpected ACP steering outcome %q", result.Outcome)
	}
}

func acpSteerFailure(err error) error {
	var request *acp.RequestError
	if errors.As(err, &request) {
		switch request.Code {
		case -32600, -32601, -32602:
			return errors.Join(ErrSteerRejected, err)
		}
	}
	if errors.Is(err, ErrSteerRejected) {
		return err
	}
	return errors.Join(ErrUnconfirmed, err)
}

func (c *acpRuntime) ackPendingSteerLocked() {
	if c.pendingSteerID == "" || c.pendingSteerWaitUsage || c.steerAck == nil {
		return
	}
	id := c.pendingSteerID
	select {
	case c.steerAck <- id:
		c.pendingSteerID = ""
	default:
	}
}

func (c *acpRuntime) noteAntigravityOutputLocked(knownTool bool) {
	if c.background == nil || knownTool {
		return
	}
	c.promptReplyOpen = true
	c.ackPendingSteerLocked()
}

func (c *acpRuntime) observeAntigravitySteerBoundaryLocked(update acp.SessionUpdate) {
	if c.background == nil {
		return
	}
	switch {
	case update.AgentMessageChunk != nil:
		if hasACPMessageContent(update.AgentMessageChunk.Content) {
			c.noteAntigravityOutputLocked(false)
		}
	case update.AgentThoughtChunk != nil:
		if update.AgentThoughtChunk.Content.Text != nil && update.AgentThoughtChunk.Content.Text.Text != "" {
			c.noteAntigravityOutputLocked(false)
		}
	case update.ToolCall != nil:
		_, known := c.tools[string(update.ToolCall.ToolCallId)]
		c.noteAntigravityOutputLocked(known)
	case update.ToolCallUpdate != nil:
		_, known := c.tools[string(update.ToolCallUpdate.ToolCallId)]
		c.noteAntigravityOutputLocked(known)
	case update.Plan != nil, update.PlanUpdate != nil:
		c.noteAntigravityOutputLocked(false)
	}
}

func (c *acpRuntime) runPrompts(blocks []acp.ContentBlock, steers <-chan struct{}) (result acp.PromptResponse, err error) {
	if c.background != nil {
		stop := c.pollAntigravityChildren()
		defer stop()
	}
	method := c.steerMethod()
	steeringEnabled := method != "" && steers != nil
	if !steeringEnabled && c.background == nil {
		result, err = c.sendPrompt(blocks)
		if err == nil {
			c.mu.Lock()
			c.promptReplyOpen = false
			err = c.finishMessage()
			if err == nil && result.StopReason == acp.StopReasonEndTurn {
				err = c.markTurnReplyFinal()
			}
			c.mu.Unlock()
		}
		return result, err
	}
	var started chan struct{}
	if steeringEnabled {
		started = make(chan struct{})
	}
	var steerAck chan string
	if steeringEnabled && method == "session/prompt" && c.background != nil {
		steerAck = make(chan string, 4)
	}
	var mon *antigravityCommandMonitor
	if c.background != nil {
		mon = newAntigravityCommandMonitor()
		defer mon.close(c)
	}
	c.mu.Lock()
	c.promptStarted = started
	c.promptReplyOpen = false
	c.pendingSteerID = ""
	c.pendingSteerWaitUsage = false
	c.steerAck = steerAck
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.promptReplyOpen = false
		c.pendingSteerID = ""
		c.pendingSteerWaitUsage = false
		c.steerAck = nil
		c.mu.Unlock()
	}()
	confirmedSteers := map[string]bool{}
	confirmSteer := func(id string, delivery error) error {
		if id == "" || confirmedSteers[id] {
			return nil
		}
		confirmedSteers[id] = true
		c.mu.Lock()
		if c.pendingSteerID == id {
			c.pendingSteerID = ""
			c.pendingSteerWaitUsage = false
		}
		c.mu.Unlock()
		return c.sink.Steered(id, delivery)
	}
	replies := make(chan acpPromptReply, 2)
	launch := func(call, id string, sequence int, prompt []acp.ContentBlock) {
		go func() {
			reply := acpPromptReply{method: call, id: id, sequence: sequence}
			if call == acpSteeringExtension {
				reply.err = c.injectPrompt(prompt)
			} else {
				reply.response, reply.err = c.sendPrompt(prompt)
			}
			select {
			case replies <- reply:
			case <-c.ctx.Done():
			}
		}()
	}
	launch("session/prompt", "", 0, blocks)
	var wake <-chan struct{}
	arm := func() error {
		started, wake = nil, steers
		return c.sink.SetSteerState(SteerReady)
	}
	defer func() {
		if wake != nil && c.ctx.Err() == nil {
			err = errors.Join(err, c.sink.SetSteerState(SteerUnavailable))
		}
	}()
	open, prompts, sequence, latest := 1, 1, 0, -1
	queued := false
	for {
		if open == 0 {
			c.mu.Lock()
			c.promptReplyOpen = false
			c.pendingSteerWaitUsage = false
			finishErr := c.finishMessage()
			if finishErr == nil && result.StopReason == acp.StopReasonEndTurn {
				finishErr = c.markTurnReplyFinal()
			}
			c.mu.Unlock()
			if finishErr != nil {
				return result, finishErr
			}
			if started != nil {
				select {
				case <-started:
					if err := arm(); err != nil {
						return result, err
					}
				default:
				}
			}
			var backgroundWake <-chan struct{}
			if steeringEnabled && method == "session/prompt" {
				backgroundWake = wake
			}
			queued, err = c.awaitPromptBoundary(result, backgroundWake, queued && backgroundWake != nil, mon)
			if err != nil || !queued {
				if err == nil && result.StopReason == acp.StopReasonEndTurn {
					c.mu.Lock()
					err = c.finishMessage()
					if err == nil {
						err = c.markTurnReplyFinal()
					}
					if err == nil && c.background != nil && c.background.hadBackgroundWait && c.background.terminalOutcome == "" {
						c.finalizeBackgroundOutcomeLocked("completed", "")
					}
					c.mu.Unlock()
				}
				return result, err
			}
		}
		var reply acpPromptReply
		select {
		case ackID := <-steerAck:
			if err := confirmSteer(ackID, nil); err != nil {
				return result, err
			}
			continue
		case reply = <-replies:
		default:
			if steeringEnabled && queued && open == prompts && open <= 1 && c.ctx.Err() == nil {
				message, err := c.sink.NextSteer()
				if err != nil {
					return result, err
				}
				if message != nil {
					message.Profile.Instructions = ""
					prompt, buildErr := acpPrompt(*message, c.capabilities(), nil)
					if buildErr != nil {
						if err := c.sink.Steered(message.RunID, errors.Join(ErrSteerRejected, buildErr)); err != nil {
							return result, err
						}
						continue
					}
					c.mu.Lock()
					err = c.finishMessage()
					if err == nil && steerAck != nil {
						c.pendingSteerID = message.RunID
						c.pendingSteerWaitUsage = c.promptReplyOpen && open > 0
					}
					c.mu.Unlock()
					if err != nil {
						return result, err
					}
					sequence++
					open++
					if method == "session/prompt" {
						prompts++
					}
					launch(method, message.RunID, sequence, prompt)
					continue
				}
				queued = false
				if open == 0 {
					continue
				}
			}
			var bgChanged, bgFinishWait <-chan struct{}
			var cmdHoldTimeout, cmdPollTimeout <-chan time.Time
			var cmdGen uint64
			if mon != nil && c.background != nil {
				var ok bool
				cmdGen, cmdHoldTimeout, cmdPollTimeout, ok = c.armInFlightCommandMonitor(mon)
				if ok {
					bgChanged = c.background.changed
					bgFinishWait = c.background.finishWait
				}
			}
			var bgEvent int
			const (
				bgNone = iota
				bgChangedEvt
				bgFinishEvt
				bgPollEvt
				bgHoldEvt
			)
			select {
			case ackID := <-steerAck:
				mon.stopTimers()
				if err := confirmSteer(ackID, nil); err != nil {
					return result, err
				}
				continue
			case <-started:
				mon.stopTimers()
				if err := arm(); err != nil {
					return result, err
				}
				continue
			case <-wake:
				mon.stopTimers()
				queued = true
				continue
			case <-bgChanged:
				bgEvent = bgChangedEvt
			case <-bgFinishWait:
				bgEvent = bgFinishEvt
			case <-cmdPollTimeout:
				bgEvent = bgPollEvt
			case <-cmdHoldTimeout:
				bgEvent = bgHoldEvt
			case <-c.ctx.Done():
				mon.stopTimers()
				return result, c.ctx.Err()
			case reply = <-replies:
				mon.stopTimers()
			}
			if bgEvent != bgNone {
				mon.stopTimers()
				c.mu.Lock()
				var done bool
				var res acp.PromptResponse
				var bgErr error
				switch bgEvent {
				case bgChangedEvt:
					mon.resetHoldWindow()
				case bgFinishEvt:
					done, res, bgErr = c.handleFinishWaitingLocked(mon, true)
				case bgPollEvt:
					done, res, bgErr = c.handleCommandPollLocked(mon, cmdGen, true)
				case bgHoldEvt:
					done, res, bgErr = c.handleCommandHoldExpiredLocked(mon, cmdGen, true)
				}
				c.mu.Unlock()
				if bgErr != nil || done {
					return res, bgErr
				}
				continue
			}
		}
		open--
		if reply.method == "session/prompt" {
			prompts--
		}
		if reply.id != "" {
			delivery := reply.err
			if delivery != nil {
				delivery = acpSteerFailure(delivery)
			} else if reply.method == "session/prompt" && reply.response.StopReason != acp.StopReasonEndTurn && reply.response.StopReason != acp.StopReasonRefusal {
				delivery = fmt.Errorf("%w: ACP steer stopped with %q", ErrUnconfirmed, reply.response.StopReason)
			}
			alreadyConfirmed := confirmedSteers[reply.id]
			if err := confirmSteer(reply.id, delivery); err != nil {
				return result, err
			}
			if errors.Is(delivery, ErrSteerRejected) && !alreadyConfirmed {
				continue
			}
			if delivery != nil {
				return result, delivery
			}
		}
		if reply.err != nil {
			return result, reply.err
		}
		if reply.method == "session/prompt" && reply.sequence > latest {
			result, latest = reply.response, reply.sequence
		}
	}
}
