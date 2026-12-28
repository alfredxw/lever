package provider

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"lever/internal/model"
)

type antigravityPromptPeer struct {
	testing *testing.T
	peer    net.Conn
	request json.RawMessage
	result  <-chan error
	sink    *recordingSink
	runtime *acpRuntime
	stop    context.CancelFunc
}

func startAntigravityPrompt(t *testing.T) *antigravityPromptPeer {
	t.Helper()
	return startAntigravityPromptWithProbe(t, nil)
}

func startAntigravityPromptWithProbe(t *testing.T, probe func(context.Context) antigravityProbeState) *antigravityPromptPeer {
	t.Helper()
	return startConfiguredAntigravityPrompt(t, probe, nil)
}

func startConfiguredAntigravityPrompt(t *testing.T, probe func(context.Context) antigravityProbeState, configure func(*acpRuntime, *recordingSink) <-chan struct{}) *antigravityPromptPeer {
	t.Helper()
	client, peer := net.Pipe()
	t.Cleanup(func() { _ = peer.Close(); _ = client.Close() })
	ctx, stop := context.WithCancel(t.Context())
	t.Cleanup(stop)
	runtime, sink := newTestACPRuntime("", true)
	runtime.ctx, runtime.cancel = ctx, stop
	runtime.session, runtime.active = "test-session", true
	runtime.background = newAntigravityBackground()
	runtime.background.probe = probe
	var steers <-chan struct{}
	if configure != nil {
		steers = configure(runtime, sink)
	}
	runtime.conn = acp.NewConnection(runtime.handle, client, client)
	result := make(chan error, 1)
	go func() {
		result <- runtime.prompt(ctx, []acp.ContentBlock{acp.TextBlock("test command")}, nil, steers)
	}()
	var frame struct {
		ID     json.RawMessage
		Method string
	}
	if err := json.NewDecoder(peer).Decode(&frame); err != nil || frame.Method != "session/prompt" {
		t.Fatalf("expected session/prompt, got %s: %v", frame.Method, err)
	}
	return &antigravityPromptPeer{testing: t, peer: peer, request: frame.ID, result: result, sink: sink, runtime: runtime, stop: stop}
}

func (peer *antigravityPromptPeer) send(frame object) {
	peer.testing.Helper()
	frame["jsonrpc"] = "2.0"
	if err := json.NewEncoder(peer.peer).Encode(frame); err != nil {
		peer.testing.Fatal(err)
	}
}

func (peer *antigravityPromptPeer) update(update object) {
	peer.testing.Helper()
	peer.send(object{"method": "session/update", "params": object{"sessionId": "test-session", "update": update}})
}

func (peer *antigravityPromptPeer) command(id, status string, daemon bool) {
	peer.testing.Helper()
	peer.update(object{
		"sessionUpdate": "tool_call", "toolCallId": id, "kind": "execute", "title": "Running run_command", "status": status,
		"rawInput": object{"CommandLine": "make test", "WaitMsBeforeAsync": 10000, "IsDaemon": daemon},
	})
}

func (peer *antigravityPromptPeer) tool(id, kind, title, status string) {
	peer.testing.Helper()
	peer.update(object{
		"sessionUpdate": "tool_call", "toolCallId": id, "kind": kind, "title": title, "status": status,
	})
}

func (peer *antigravityPromptPeer) completeTool(id string) {
	peer.testing.Helper()
	peer.update(object{
		"sessionUpdate": "tool_call_update", "toolCallId": id, "status": "completed",
	})
}

func (peer *antigravityPromptPeer) exitCommand(id string) {
	peer.testing.Helper()
	peer.update(object{
		"sessionUpdate": "tool_call_update", "toolCallId": id, "status": "completed",
		"rawOutput": object{"output": "Command exited with code 1.", "exit_code": 1},
	})
}

func (peer *antigravityPromptPeer) usage() {
	peer.testing.Helper()
	peer.update(object{"sessionUpdate": "usage_update", "used": 90, "size": 4000})
}

func (peer *antigravityPromptPeer) endPrompt() {
	peer.testing.Helper()
	peer.send(object{"id": peer.request, "result": object{"stopReason": "end_turn"}})
}

func (peer *antigravityPromptPeer) settle() {
	peer.testing.Helper()
	time.Sleep(antigravitySettleTimeout)
}

func (peer *antigravityPromptPeer) checkRunning() {
	peer.testing.Helper()
	synctest.Wait()
	select {
	case err := <-peer.result:
		peer.testing.Fatalf("run ended early: %v", err)
	default:
	}
}

func (peer *antigravityPromptPeer) waitResult() error {
	peer.testing.Helper()
	synctest.Wait()
	select {
	case err := <-peer.result:
		return err
	default:
		peer.testing.Fatal("run did not finish")
		return nil
	}
}

func (peer *antigravityPromptPeer) checkResult(want error) {
	peer.testing.Helper()
	if err := peer.waitResult(); !errors.Is(err, want) {
		peer.testing.Fatalf("got %v, want %v", err, want)
	}
}

func TestAntigravityBackgroundContinuesSamePrompt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peer := startAntigravityPrompt(t)
		peer.command("test", "in_progress", false)
		peer.command("lint", "in_progress", false)
		peer.command("server", "in_progress", true)
		peer.usage()
		peer.endPrompt()
		time.Sleep(10 * time.Minute)
		peer.checkRunning()
		if tool := peer.sink.byID["tool-test"]; tool.Status != "running" || tool.ExitCode != nil {
			t.Fatalf("command ended before its result: %+v", tool)
		}

		peer.exitCommand("test")
		peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Tests exited."}})
		peer.usage()
		peer.checkRunning()
		peer.exitCommand("lint")
		peer.usage()
		peer.checkRunning()
		peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Lint also exited."}})
		peer.checkRunning()
		peer.usage()
		peer.checkRunning()
		peer.settle()
		peer.checkResult(nil)

		if tool := peer.sink.byID["tool-lint"]; tool.Status != "completed" || tool.ExitCode == nil || *tool.ExitCode != 1 {
			t.Fatalf("missing real command outcome: %+v", tool)
		}
		if last := peer.sink.items[len(peer.sink.items)-1]; last.Text != "Lint also exited." || last.Status != "completed" {
			t.Fatalf("missing final reply: %+v", last)
		}
	})
}

func TestAntigravityBackgroundDoesNotHoldOrdinaryPrompt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peer := startAntigravityPrompt(t)
		peer.command("fast", "in_progress", false)
		peer.exitCommand("fast")
		peer.command("pending", "pending", false)
		peer.command("server", "in_progress", true)
		peer.endPrompt()
		peer.checkResult(nil)
	})
}

func TestAntigravityBackgroundCompletionAtPromptBoundary(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peer := startAntigravityPrompt(t)
		peer.command("test", "in_progress", false)
		peer.usage()
		peer.exitCommand("test")
		peer.endPrompt()
		peer.checkRunning()
		peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "The test failed."}})
		peer.usage()
		peer.settle()
		peer.checkResult(nil)
	})
}

func TestAntigravityBackgroundResolvedBeforeEndTurnDoesNotHold(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peer := startAntigravityPrompt(t)
		peer.command("test", "in_progress", false)
		peer.usage()
		peer.exitCommand("test")
		peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Handled before end_turn."}})
		peer.usage()
		peer.endPrompt()
		peer.checkResult(nil)
	})
}

func TestAntigravityBackgroundWaitsForToolCallAfterCommentaryUsage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peer := startAntigravityPrompt(t)
		peer.command("e2e-1", "in_progress", false)
		peer.usage()
		peer.endPrompt()
		peer.checkRunning()

		// After the first background command finishes, AGY emits commentary text,
		// then usage_update, and ~10ms later emits the non-execute tool_call.
		peer.exitCommand("e2e-1")
		peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "E2E failed, editing test file."}})
		peer.usage()
		time.Sleep(20 * time.Millisecond)
		peer.checkRunning()

		peer.tool("edit-1", "edit", "File web/tests/git-status.spec.ts", "in_progress")
		time.Sleep(2 * time.Second)
		peer.checkRunning()
		peer.completeTool("edit-1")
		time.Sleep(30 * time.Second)
		peer.checkRunning()

		peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Fixed and verified."}})
		peer.usage()
		peer.settle()
		peer.checkResult(nil)

		if last := peer.sink.items[len(peer.sink.items)-1]; last.Text != "Fixed and verified." || last.Status != "completed" || last.Phase != model.ItemPhaseFinal {
			t.Fatalf("missing final reply after edit tool: %+v", last)
		}
		for _, item := range peer.sink.byID {
			if item.Text == "E2E failed, editing test file." && item.Phase == model.ItemPhaseFinal {
				t.Fatalf("pre-tool commentary must not be marked final: %+v", item)
			}
		}
	})
}

func TestAntigravityBackgroundRetainsPreBoundaryFinalReply(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peer := startAntigravityPrompt(t)
		peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Checking TestFlight config..."}})
		peer.usage()
		peer.command("scan", "in_progress", false)
		peer.tool("read-1", "read", "Info.plist", "in_progress")
		peer.completeTool("read-1")
		peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "1. Set export compliance\n2. Upload build"}})
		peer.usage()
		peer.endPrompt()
		peer.checkRunning()

		peer.exitCommand("scan")
		peer.update(object{"sessionUpdate": "agent_thought_chunk", "content": object{"type": "text", "text": "No new issues found."}})
		peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Background scan finished; checklist above holds."}})
		peer.usage()
		peer.settle()
		peer.checkResult(nil)

		var intro, checklist, closing model.Item
		for _, item := range peer.sink.byID {
			switch item.Text {
			case "Checking TestFlight config...":
				intro = item
			case "1. Set export compliance\n2. Upload build":
				checklist = item
			case "Background scan finished; checklist above holds.":
				closing = item
			}
		}
		if intro.ID == "" || intro.Phase == model.ItemPhaseFinal {
			t.Fatalf("expected pre-tool intro commentary not marked final: %+v", intro)
		}
		if checklist.ID == "" || checklist.Phase != model.ItemPhaseFinal {
			t.Fatalf("expected pre-boundary checklist marked final: %+v", checklist)
		}
		if closing.ID == "" || closing.Phase != model.ItemPhaseFinal {
			t.Fatalf("expected post-wakeup closing reply marked final: %+v", closing)
		}
	})
}

func TestAntigravityBackgroundMarksSequentialWakeupRepliesFinal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peer := startAntigravityPrompt(t)
		peer.command("scan-1", "in_progress", false)
		peer.command("scan-2", "in_progress", false)
		peer.usage()
		peer.endPrompt()
		peer.checkRunning()

		peer.exitCommand("scan-1")
		peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Scan 1 detailed report."}})
		peer.usage()
		peer.checkRunning()

		peer.exitCommand("scan-2")
		peer.update(object{"sessionUpdate": "agent_thought_chunk", "content": object{"type": "text", "text": "Checking scan 2 output."}})
		peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Scan 2 passed; report above stands."}})
		peer.usage()
		peer.settle()
		peer.checkResult(nil)

		var first, second model.Item
		for _, item := range peer.sink.byID {
			switch item.Text {
			case "Scan 1 detailed report.":
				first = item
			case "Scan 2 passed; report above stands.":
				second = item
			}
		}
		if first.ID == "" || first.Phase != model.ItemPhaseFinal {
			t.Fatalf("expected first wakeup reply marked final: %+v", first)
		}
		if second.ID == "" || second.Phase != model.ItemPhaseFinal {
			t.Fatalf("expected second wakeup reply marked final: %+v", second)
		}
	})
}

func TestAntigravityBackgroundRetainsWakeupReplyBeforeFollowupTool(t *testing.T) {
	t.Run("second command wakeup calls tool with thinking", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			peer := startAntigravityPrompt(t)
			peer.command("scan-1", "in_progress", false)
			peer.command("scan-2", "in_progress", false)
			peer.usage()
			peer.endPrompt()
			peer.checkRunning()

			peer.exitCommand("scan-1")
			peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Checking scan 1 details..."}})
			peer.usage()
			time.Sleep(20 * time.Millisecond)
			peer.tool("read-1", "read", "Read docs/a.md", "in_progress")
			peer.completeTool("read-1")
			peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Main recommendation: Route 1."}})
			peer.usage()
			peer.checkRunning()

			peer.exitCommand("scan-2")
			peer.update(object{"sessionUpdate": "agent_thought_chunk", "content": object{"type": "text", "text": "Inspecting Botmux Linux sandbox doc."}})
			peer.tool("read-sandbox", "read", "Read botmux/docs-site/docs/zh/sandbox.md", "in_progress")
			peer.completeTool("read-sandbox")
			peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Additional Botmux Linux evidence confirms Route 1 above."}})
			peer.usage()
			peer.settle()
			peer.checkResult(nil)

			var intro, mainReply, addendum model.Item
			for _, item := range peer.sink.byID {
				switch item.Text {
				case "Checking scan 1 details...":
					intro = item
				case "Main recommendation: Route 1.":
					mainReply = item
				case "Additional Botmux Linux evidence confirms Route 1 above.":
					addendum = item
				}
			}
			if intro.ID == "" || intro.Phase == model.ItemPhaseFinal {
				t.Fatalf("pre-tool commentary must not be marked final: %+v", intro)
			}
			if mainReply.ID == "" || mainReply.Phase != model.ItemPhaseFinal {
				t.Fatalf("expected main wakeup reply marked final before follow-up tool: %+v", mainReply)
			}
			if addendum.ID == "" || addendum.Phase != model.ItemPhaseFinal {
				t.Fatalf("expected follow-up addendum marked final: %+v", addendum)
			}
		})
	})

	t.Run("second command wakeup calls tool without thinking", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			peer := startAntigravityPrompt(t)
			peer.command("scan-1", "in_progress", false)
			peer.command("scan-2", "in_progress", false)
			peer.usage()
			peer.endPrompt()
			peer.checkRunning()

			peer.exitCommand("scan-1")
			peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Main recommendation: Route 1."}})
			peer.usage()
			peer.checkRunning()

			peer.exitCommand("scan-2")
			peer.tool("read-sandbox", "read", "Read botmux/docs-site/docs/zh/sandbox.md", "in_progress")
			peer.completeTool("read-sandbox")
			peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Additional Botmux Linux evidence confirms Route 1 above."}})
			peer.usage()
			peer.settle()
			peer.checkResult(nil)

			var mainReply, addendum model.Item
			for _, item := range peer.sink.byID {
				switch item.Text {
				case "Main recommendation: Route 1.":
					mainReply = item
				case "Additional Botmux Linux evidence confirms Route 1 above.":
					addendum = item
				}
			}
			if mainReply.ID == "" || mainReply.Phase != model.ItemPhaseFinal {
				t.Fatalf("expected main wakeup reply marked final without thinking: %+v", mainReply)
			}
			if addendum.ID == "" || addendum.Phase != model.ItemPhaseFinal {
				t.Fatalf("expected follow-up addendum marked final: %+v", addendum)
			}
		})
	})

	t.Run("pre-end-turn reactive wakeup preserves main reply before follow-up tool", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			peer := startAntigravityPrompt(t)
			peer.command("scan-botmux", "in_progress", false)
			peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Main recommendation: Route 1."}})
			peer.usage()

			// Wakeup begins inside the still-open prompt before end_turn is returned.
			peer.exitCommand("scan-botmux")
			peer.update(object{"sessionUpdate": "agent_thought_chunk", "content": object{"type": "text", "text": "Checking newly completed scan."}})
			peer.tool("read-sandbox", "read", "Read botmux/docs-site/docs/zh/sandbox.md", "in_progress")
			peer.completeTool("read-sandbox")
			peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Additional Botmux Linux evidence confirms Route 1 above."}})
			peer.usage()
			peer.endPrompt()
			peer.settle()
			peer.checkResult(nil)

			var mainReply, addendum model.Item
			for _, item := range peer.sink.byID {
				switch item.Text {
				case "Main recommendation: Route 1.":
					mainReply = item
				case "Additional Botmux Linux evidence confirms Route 1 above.":
					addendum = item
				}
			}
			if mainReply.ID == "" || mainReply.Phase != model.ItemPhaseFinal {
				t.Fatalf("expected pre-end-turn main reply marked final: %+v", mainReply)
			}
			if addendum.ID == "" || addendum.Phase != model.ItemPhaseFinal {
				t.Fatalf("expected addendum marked final: %+v", addendum)
			}
		})
	})

	t.Run("queued system message probe preserves settled reply before follow-up tool", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var probeState atomic.Int32
			probeState.Store(int32(antigravityProbePending))
			peer := startAntigravityPromptWithProbe(t, func(context.Context) antigravityProbeState {
				return antigravityProbeState(probeState.Load())
			})
			peer.command("scan-1", "in_progress", false)
			peer.usage()
			peer.endPrompt()
			peer.checkRunning()

			peer.exitCommand("scan-1")
			peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Main recommendation: Route 1."}})
			peer.usage()
			peer.settle()
			peer.checkRunning()

			probeState.Store(int32(antigravityProbeIdle))
			peer.tool("read-sandbox", "read", "Read botmux/docs-site/docs/zh/sandbox.md", "in_progress")
			peer.completeTool("read-sandbox")
			peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Additional Botmux Linux evidence confirms Route 1 above."}})
			peer.usage()
			peer.settle()
			peer.checkResult(nil)

			var mainReply, addendum model.Item
			for _, item := range peer.sink.byID {
				switch item.Text {
				case "Main recommendation: Route 1.":
					mainReply = item
				case "Additional Botmux Linux evidence confirms Route 1 above.":
					addendum = item
				}
			}
			if mainReply.ID == "" || mainReply.Phase != model.ItemPhaseFinal {
				t.Fatalf("expected settled reply before pending-probe wakeup marked final: %+v", mainReply)
			}
			if addendum.ID == "" || addendum.Phase != model.ItemPhaseFinal {
				t.Fatalf("expected follow-up addendum marked final: %+v", addendum)
			}
		})
	})
}

func TestAntigravityBackgroundWaitsForQueuedSystemMessageAfterWaitingReply(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var probeState atomic.Int32
		probeState.Store(int32(antigravityProbePending))
		peer := startAntigravityPromptWithProbe(t, func(context.Context) antigravityProbeState {
			return antigravityProbeState(probeState.Load())
		})

		// First background command puts Lever into background waiting mode.
		peer.command("e2e-1", "in_progress", false)
		peer.usage()
		peer.endPrompt()
		peer.checkRunning()

		// Second background command starts, then exits BEFORE the planner finishes
		// emitting its "Running E2E..." waiting message and usage_update.
		peer.exitCommand("e2e-1")
		peer.command("e2e-2", "in_progress", false)
		peer.exitCommand("e2e-2")
		peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Running the git-status.spec.ts E2E tests on port 4798."}})
		peer.usage()

		// Settle timer fires and DB probe reports step_type=101 (SYSTEM_MESSAGE).
		// Lever must keep waiting through the next long thinking step.
		peer.settle()
		peer.checkRunning()
		time.Sleep(45 * time.Second)
		peer.checkRunning()

		// Now AGY responds to e2e-2's completion and goes idle.
		probeState.Store(int32(antigravityProbeIdle))
		peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "\n\nBoth E2E suites passed."}})
		peer.usage()
		peer.settle()
		peer.checkResult(nil)

		if last := peer.sink.items[len(peer.sink.items)-1]; !strings.Contains(last.Text, "Both E2E suites passed.") || last.Status != "completed" {
			t.Fatalf("missing post-wakeup reply: %+v", last)
		}
	})
}

func TestAntigravityBackgroundWaitsForApprovalAfterCommentaryUsage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		approvalRelease := make(chan struct{})
		peer := startConfiguredAntigravityPrompt(t, nil, func(rt *acpRuntime, sink *recordingSink) <-chan struct{} {
			rt.sink = &blockingAskSink{recordingSink: sink, release: approvalRelease}
			return nil
		})

		peer.command("e2e-1", "in_progress", false)
		peer.usage()
		peer.endPrompt()
		peer.checkRunning()

		peer.exitCommand("e2e-1")
		peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Requesting permission to clean up."}})
		peer.usage()
		time.Sleep(20 * time.Millisecond)
		peer.checkRunning()

		peer.send(object{
			"id":     99,
			"method": "session/request_permission",
			"params": object{
				"sessionId": "test-session",
				"toolCall":  object{"toolCallId": "cleanup-1", "title": "Clean up files"},
				"options":   []object{{"optionId": "allow", "name": "Allow", "kind": "allow_once"}},
			},
		})
		// User takes 10 minutes to respond; run must stay active and not time out.
		time.Sleep(10 * time.Minute)
		peer.checkRunning()

		close(approvalRelease)
		var reply struct {
			ID json.RawMessage `json:"id"`
		}
		if err := json.NewDecoder(peer.peer).Decode(&reply); err != nil {
			t.Fatalf("missing permission response: %v", err)
		}
		peer.checkRunning()

		peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Cleanup done."}})
		peer.usage()
		peer.settle()
		peer.checkResult(nil)

		var prompt, done model.Item
		for _, item := range peer.sink.byID {
			switch item.Text {
			case "Requesting permission to clean up.":
				prompt = item
			case "Cleanup done.":
				done = item
			}
		}
		if prompt.ID == "" || prompt.Phase == model.ItemPhaseFinal {
			t.Fatalf("pre-approval commentary must not be marked final: %+v", prompt)
		}
		if done.ID == "" || done.Phase != model.ItemPhaseFinal {
			t.Fatalf("expected post-approval reply marked final: %+v", done)
		}
	})
}

type blockingAskSink struct {
	*recordingSink
	release <-chan struct{}
}

func (s *blockingAskSink) Ask(ctx context.Context, _ model.Request) (model.Answer, error) {
	select {
	case <-s.release:
		return model.Answer{Allow: true, OptionID: "allow"}, nil
	case <-ctx.Done():
		return model.Answer{}, ctx.Err()
	}
}

func TestAntigravityBackgroundRePollsWhileDBStillGenerating(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		peer := startAntigravityPromptWithProbe(t, func(context.Context) antigravityProbeState {
			if calls.Add(1) <= 2 {
				return antigravityProbeGenerating
			}
			return antigravityProbeIdle
		})
		peer.command("cmd-1", "in_progress", false)
		peer.usage()
		peer.endPrompt()
		peer.checkRunning()
		peer.exitCommand("cmd-1")
		peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Done."}})
		peer.usage()
		peer.settle()
		peer.checkRunning()
		peer.settle()
		peer.checkRunning()
		peer.settle()
		peer.checkResult(nil)
	})
}

func TestAntigravityBackgroundHoldsForSubagentAcrossEndTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peer := startAntigravityPrompt(t)
		peer.tool("sub-1", "other", "Running invoke_subagent", "in_progress")
		peer.usage()
		peer.endPrompt()
		time.Sleep(5 * time.Minute)
		peer.checkRunning()

		peer.completeTool("sub-1")
		peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Subagent finished."}})
		peer.usage()
		peer.settle()
		peer.checkResult(nil)
	})
}

func TestAntigravityBackgroundNeverReportsUnconfirmedSuccess(t *testing.T) {
	for _, test := range []struct {
		name   string
		finish func(*antigravityPromptPeer)
		want   error
	}{
		{"disconnect", func(peer *antigravityPromptPeer) { _ = peer.peer.Close() }, ErrUnconfirmed},
		{"stop", func(peer *antigravityPromptPeer) { peer.stop() }, context.Canceled},
		{"no reply", func(peer *antigravityPromptPeer) {
			peer.exitCommand("test")
			time.Sleep(antigravityReplyTimeout + time.Second)
		}, ErrUnconfirmed},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				peer := startAntigravityPrompt(t)
				peer.command("test", "in_progress", false)
				peer.endPrompt()
				peer.checkRunning()
				test.finish(peer)
				peer.checkResult(test.want)
			})
		})
	}
}

func TestAntigravityBackgroundCommandHoldExpiryAndScope(t *testing.T) {
	t.Run("orphaned command finishes after silence timeout and resets on activity", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			peer := startAntigravityPrompt(t)
			peer.command("hung-rg", "in_progress", false)
			peer.command("vet", "in_progress", false)
			peer.usage()
			peer.endPrompt()
			peer.checkRunning()

			// Activity after 20m resets the silence window.
			time.Sleep(20 * time.Minute)
			peer.checkRunning()
			peer.exitCommand("vet")
			peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Final answer."}})
			peer.usage()

			// Still held until a full quiet window elapses after the last activity.
			time.Sleep(antigravityCommandHoldTimeout - time.Minute)
			peer.checkRunning()
			time.Sleep(2 * time.Minute)
			peer.checkResult(nil)

			if last := peer.sink.items[len(peer.sink.items)-1]; last.Text != "Final answer." || last.Status != "completed" {
				t.Fatalf("final reply not completed on command-hold expiry: %+v", last)
			}
		})
	})

	t.Run("schedule and foreground tools follow outliving rules", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			// Foreground read/edit tools left in_progress before end_turn must not hold the turn.
			peer := startAntigravityPrompt(t)
			peer.tool("read-1", "read", "Running read_file", "in_progress")
			peer.usage()
			peer.endPrompt()
			peer.checkResult(nil)

			// Schedule tools outlive end_turn and are not expired by the command-hold timeout.
			sched := startAntigravityPrompt(t)
			sched.tool("timer-1", "other", "Running schedule", "in_progress")
			sched.usage()
			sched.endPrompt()
			time.Sleep(antigravityCommandHoldTimeout + time.Minute)
			sched.checkRunning()
			sched.completeTool("timer-1")
			sched.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Timer fired."}})
			sched.usage()
			sched.settle()
			sched.checkResult(nil)
		})
	})
}

func TestAntigravitySessionDBBackgroundProbe(t *testing.T) {
	geminiHome := t.TempDir()
	t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", "")
	t.Setenv("GEMINI_HOME", geminiHome)
	dbPath := filepath.Join(geminiHome, "antigravity-cli", "conversations", "sess-123.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; CREATE TABLE steps(idx INTEGER PRIMARY KEY, step_type INTEGER, status INTEGER, step_payload BLOB);`); err != nil {
		t.Fatal(err)
	}

	config := model.Provider{ID: "antigravity", Type: "antigravity", Command: "agy"}
	sessionDB := openAntigravitySessionDB(context.Background(), config, "sess-123")
	if sessionDB == nil || sessionDB.path != dbPath {
		t.Fatalf("unexpected session DB path: %+v, want %s", sessionDB, dbPath)
	}
	probe := sessionDB.watchBackground()
	if probe == nil {
		t.Fatal("expected background probe")
	}

	cases := []struct {
		idx, stepType, status int
		payload               []byte
		want                  antigravityProbeState
	}{
		{0, 14, 3, nil, antigravityProbePending},                                        // USER_INPUT
		{1, 15, 8, nil, antigravityProbeGenerating},                                     // PLANNER_RESPONSE generating
		{2, 132, 2, nil, antigravityProbePending},                                       // tool running
		{3, 15, 3, nil, antigravityProbeIdle},                                           // PLANNER_RESPONSE done
		{4, 101, 3, []byte("priority=MESSAGE_PRIORITY_HIGH"), antigravityProbePending},  // SYSTEM_MESSAGE wakeup
		{5, 101, 3, []byte("priority=MESSAGE_PRIORITY_LOW"), antigravityProbeIdle},      // low-priority notice does not wake
		{6, 132, 3, nil, antigravityProbePending},                                       // tool done awaiting planner
		{7, 132, 6, nil, antigravityProbeIdle},                                          // canceled tool
		{8, 17, 3, nil, antigravityProbeIdle},                                           // provider error (handled by outcome)
		{9, 15, 3, nil, antigravityProbeIdle},                                           // final PLANNER_RESPONSE done
	}
	for _, tc := range cases {
		if _, err := db.Exec("INSERT INTO steps(idx, step_type, status, step_payload) VALUES(?, ?, ?, ?)", tc.idx, tc.stepType, tc.status, tc.payload); err != nil {
			t.Fatal(err)
		}
		if got := probe(context.Background()); got != tc.want {
			t.Fatalf("step (%d, type=%d, status=%d): got %v, want %v", tc.idx, tc.stepType, tc.status, got, tc.want)
		}
	}

	// Unread high-priority inbox wake keeps the session pending even when steps are idle.
	msgDir := filepath.Join(geminiHome, "antigravity-cli", "brain", "sess-123", ".system_generated", "messages")
	if err := os.MkdirAll(msgDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(msgDir, "low-1.json"), []byte(`{"id":"low-1","priority":"MESSAGE_PRIORITY_LOW"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got := probe(context.Background()); got != antigravityProbeIdle {
		t.Fatalf("low-priority unread message should stay idle, got %v", got)
	}
	if err := os.WriteFile(filepath.Join(msgDir, "wake-1.json"), []byte(`{"id":"wake-1","priority":"MESSAGE_PRIORITY_HIGH"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got := probe(context.Background()); got != antigravityProbePending {
		t.Fatalf("high-priority unread message should report pending, got %v", got)
	}
	if err := os.WriteFile(filepath.Join(msgDir, "read.json"), []byte(`{"wake-1":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got := probe(context.Background()); got != antigravityProbeIdle {
		t.Fatalf("read high-priority message should return to idle, got %v", got)
	}
}

func TestAntigravityBackgroundCommandProbeSilenceAndLiveness(t *testing.T) {
	t.Run("pre-boundary silent orphan expires after grace while active log stays alive", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var rgLogTime time.Time
			var buildSize atomic.Int64
			var buildLogTime atomic.Int64

			peer := startConfiguredAntigravityPrompt(t, func(context.Context) antigravityProbeState {
				return antigravityProbeIdle
			}, func(rt *acpRuntime, _ *recordingSink) <-chan struct{} {
				rt.background.commandProbe = func(_ context.Context, ids []string) map[string]antigravityCommandStatus {
					out := map[string]antigravityCommandStatus{}
					for _, id := range ids {
						switch id {
						case "hung-rg":
							out[id] = antigravityCommandStatus{hasLog: true, logSize: 575, logModTime: rgLogTime}
						case "build":
							out[id] = antigravityCommandStatus{
								hasLog:     true,
								logSize:    buildSize.Load(),
								logModTime: time.Unix(0, buildLogTime.Load()),
							}
						}
					}
					return out
				}
				return nil
			})

			peer.command("hung-rg", "in_progress", false)
			rgLogTime = time.Now()
			// Agent moves on for 8 minutes while hung-rg writes nothing.
			time.Sleep(8 * time.Minute)
			peer.command("build", "in_progress", false)
			buildSize.Store(100)
			buildLogTime.Store(time.Now().UnixNano())
			peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Implementation done; build still running."}})
			peer.usage()
			peer.endPrompt()
			peer.checkRunning()

			// After grace, silent hung-rg is marked quiet (NOT silently killed), while build stays running.
			for range 3 {
				time.Sleep(antigravityCommandPollInterval)
				buildSize.Add(200)
				buildLogTime.Store(time.Now().UnixNano())
			}
			peer.checkRunning()
			if got := peer.sink.byID["tool-hung-rg"].Status; got != "running" {
				t.Fatalf("expected silent hung-rg kept running (not auto-killed), got %q", got)
			}
			if got := peer.sink.byID["tool-build"].Status; got != "running" {
				t.Fatalf("expected active build still running, got %q", got)
			}
			if peer.runtime.orphanedBackground {
				t.Fatal("silent command must not be marked orphaned after 5m grace")
			}
			tasks := peer.sink.getBackgroundTasks()
			foundQuiet, foundRunning := false, false
			for _, task := range tasks {
				if task.ID == "hung-rg" && task.Status == "quiet" {
					foundQuiet = true
				}
				if task.ID == "build" && task.Status == "running" {
					foundRunning = true
				}
			}
			if !foundQuiet || !foundRunning {
				t.Fatalf("expected hung-rg quiet and build running in backgroundTasks, got %+v", tasks)
			}

			// Active log growth keeps the run alive even past the 30m fallback hold window.
			for range 7 {
				time.Sleep(antigravityCommandSilentTimeout - time.Minute)
				buildSize.Add(100)
				buildLogTime.Store(time.Now().UnixNano())
				peer.checkRunning()
			}

			peer.exitCommand("hung-rg")
			peer.exitCommand("build")
			peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Build passed."}})
			peer.usage()
			peer.settle()
			peer.checkResult(nil)
			if got := peer.sink.getBackgroundOutcome(); got != "completed" {
				t.Fatalf("expected backgroundOutcome completed after natural callback, got %q", got)
			}
		})
	})

	t.Run("native DB terminal command releases hold without ACP update", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			peer := startConfiguredAntigravityPrompt(t, func(context.Context) antigravityProbeState {
				return antigravityProbeIdle
			}, func(rt *acpRuntime, _ *recordingSink) <-chan struct{} {
				rt.background.commandProbe = func(_ context.Context, ids []string) map[string]antigravityCommandStatus {
					out := map[string]antigravityCommandStatus{}
					for _, id := range ids {
						out[id] = antigravityCommandStatus{done: true, terminalStatus: "completed"}
					}
					return out
				}
				return nil
			})
			peer.command("missed-exit", "in_progress", false)
			peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "All done."}})
			peer.usage()
			peer.endPrompt()
			peer.checkRunning()

			time.Sleep(antigravityCommandPollInterval + antigravitySettleTimeout)
			peer.checkResult(nil)
			if got := peer.sink.byID["tool-missed-exit"].Status; got != "completed" {
				t.Fatalf("expected terminal DB status applied, got %q", got)
			}
			if peer.runtime.orphanedBackground {
				t.Fatal("naturally completed DB step should not mark orphanedBackground")
			}
		})
	})
}

func TestAntigravityBackgroundManualFinishWaiting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peer := startAntigravityPrompt(t)
		peer.command("hung-rg", "in_progress", false)
		peer.usage()
		peer.endPrompt()
		peer.checkRunning()

		// No post-tool reply yet -> FinishWaiting must stay disabled.
		if fn := peer.sink.getFinishWaiting(); fn != nil {
			t.Fatal("expected finishWaiting disabled before any post-tool reply")
		}

		// Once a post-tool reply is settled, FinishWaiting becomes available.
		peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "All builds passed."}})
		peer.usage()
		peer.checkRunning()
		fn := peer.sink.getFinishWaiting()
		if fn == nil {
			t.Fatal("expected finishWaiting enabled after post-tool reply")
		}
		if err := fn(); err != nil {
			t.Fatalf("finishWaiting returned error: %v", err)
		}
		peer.checkResult(nil)

		if peer.sink.getFinishWaiting() != nil {
			t.Fatal("expected finishWaiting cleared after exit")
		}
		if !peer.runtime.orphanedBackground {
			t.Fatal("expected orphanedBackground marked so runtime process closes instead of parking")
		}
		if got := peer.sink.byID["tool-hung-rg"].Status; got != "interrupted" {
			t.Fatalf("expected manually released background command marked interrupted, got %q", got)
		}
		if got := peer.sink.getBackgroundOutcome(); got != "stopped" {
			t.Fatalf("expected manual finish waiting to set backgroundOutcome=stopped, got %q", got)
		}
		last := peer.sink.items[len(peer.sink.items)-1]
		if last.Text != "All builds passed." || last.Status != "completed" || last.Phase != model.ItemPhaseFinal {
			t.Fatalf("expected completed final reply preserved: %+v", last)
		}
	})
}

func TestAntigravitySessionDBCommandProbe(t *testing.T) {
	geminiHome := t.TempDir()
	t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", "")
	t.Setenv("GEMINI_HOME", geminiHome)
	dbPath := filepath.Join(geminiHome, "antigravity-cli", "conversations", "sess-cmd.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; CREATE TABLE steps(idx INTEGER PRIMARY KEY, step_type INTEGER, status INTEGER, metadata BLOB);`); err != nil {
		t.Fatal(err)
	}

	config := model.Provider{ID: "antigravity", Type: "antigravity", Command: "agy"}
	sessionDB := openAntigravitySessionDB(context.Background(), config, "sess-cmd")
	probe := sessionDB.watchCommands("sess-cmd")
	if probe == nil {
		t.Fatal("expected command probe")
	}

	tasksDir := filepath.Join(geminiHome, "antigravity-cli", "brain", "sess-cmd", ".system_generated", "tasks")
	if err := os.MkdirAll(tasksDir, 0700); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(tasksDir, "task-10.log")
	if err := os.WriteFile(logPath, []byte("initial output\n"), 0600); err != nil {
		t.Fatal(err)
	}
	metaRun := encodeTestToolMetadata("call_run", "run_command", `{"CommandLine":"rg foo"}`)
	metaCancel := encodeTestToolMetadata("call_cancel", "run_command", `{"CommandLine":"rg bar"}`)
	if _, err := db.Exec(`INSERT INTO steps(idx, step_type, status, metadata) VALUES (10, 132, 2, ?), (11, 132, 6, ?)`, metaRun, metaCancel); err != nil {
		t.Fatal(err)
	}

	got := probe(context.Background(), []string{"call_run", "call_cancel", "call_missing"})
	if st := got["call_run"]; st.done || !st.hasLog || st.logSize != int64(len("initial output\n")) || st.logModTime.IsZero() {
		t.Fatalf("unexpected running command probe: %+v", st)
	}
	if st := got["call_cancel"]; !st.done || st.terminalStatus != "interrupted" {
		t.Fatalf("unexpected canceled command probe: %+v", st)
	}
	if _, exists := got["call_missing"]; exists {
		t.Fatalf("expected missing call omitted (fail-open), got %+v", got["call_missing"])
	}
}

type pendingRequestTestSink struct {
	*recordingSink
	pending atomic.Bool
}

func (s *pendingRequestTestSink) HasPendingRequest() bool {
	return s.pending.Load()
}

func TestAntigravityInFlightBackgroundCommandHangProtection(t *testing.T) {
	t.Run("silent zero-byte log transitions to quiet instead of killing at 5m and records timed_out at 30m", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			wake := make(chan struct{}, 1)
			var logTime time.Time
			peer := startConfiguredAntigravityPrompt(t, func(context.Context) antigravityProbeState {
				return antigravityProbeIdle
			}, func(rt *acpRuntime, _ *recordingSink) <-chan struct{} {
				rt.agyCLI = true
				rt.initial.AgentInfo = &acp.Implementation{Name: "agy", Version: "1.5.30"}
				rt.background.commandProbe = func(_ context.Context, ids []string) map[string]antigravityCommandStatus {
					out := map[string]antigravityCommandStatus{}
					for _, id := range ids {
						out[id] = antigravityCommandStatus{hasLog: true, logSize: 0, logModTime: logTime}
					}
					return out
				}
				return wake
			})

			// agy 1.5.30 keeps session/prompt open while background command runs.
			peer.command("verify-webkit", "in_progress", false)
			logTime = time.Now()
			peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Testing rendered layout in WebKit."}})
			peer.usage()

			// FinishWaiting is immediately available once the post-tool reply closes.
			peer.checkRunning()
			if peer.sink.getFinishWaiting() == nil {
				t.Fatal("expected finishWaiting enabled while session/prompt is held open on background command")
			}

			// Crossing the 5m silence threshold marks the task quiet without killing it.
			time.Sleep(antigravityCommandSilentTimeout + 20*time.Second)
			peer.checkRunning()
			if peer.runtime.orphanedBackground {
				t.Fatal("5m silence must not mark orphanedBackground or kill the command")
			}
			tasks := peer.sink.getBackgroundTasks()
			if len(tasks) != 1 || tasks[0].ID != "verify-webkit" || tasks[0].Status != "quiet" {
				t.Fatalf("expected verify-webkit quiet in backgroundTasks, got %+v", tasks)
			}

			// Reaching the 30m hard hold ceiling finishes honestly with backgroundOutcome=timed_out.
			time.Sleep(antigravityCommandHoldTimeout)
			peer.checkResult(nil)

			if !peer.runtime.orphanedBackground {
				t.Fatal("expected orphanedBackground set after 30m hold expiry")
			}
			if got := peer.sink.getBackgroundOutcome(); got != "timed_out" {
				t.Fatalf("expected backgroundOutcome timed_out, got %q", got)
			}
			if got := peer.sink.byID["tool-verify-webkit"].Status; got != "unknown" {
				t.Fatalf("expected expired command marked unknown, got %q", got)
			}
			last := peer.sink.items[len(peer.sink.items)-1]
			if last.Text != "Testing rendered layout in WebKit." || last.Status != "completed" || last.Phase != model.ItemPhaseFinal {
				t.Fatalf("expected post-tool reply preserved as final: %+v", last)
			}
			if peer.sink.getFinishWaiting() != nil {
				t.Fatal("expected finishWaiting cleared after exit")
			}
		})
	})

	t.Run("missing log with no post-tool reply stays alive past 5m and fails clearly at 30m", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			peer := startConfiguredAntigravityPrompt(t, func(context.Context) antigravityProbeState {
				return antigravityProbeIdle
			}, func(rt *acpRuntime, _ *recordingSink) <-chan struct{} {
				rt.background.commandProbe = func(_ context.Context, ids []string) map[string]antigravityCommandStatus {
					out := map[string]antigravityCommandStatus{}
					for _, id := range ids {
						out[id] = antigravityCommandStatus{hasLog: false}
					}
					return out
				}
				return nil
			})

			peer.update(object{
				"sessionUpdate": "tool_call", "toolCallId": "silent-no-log", "kind": "execute", "title": "Running run_command", "status": "in_progress",
				"rawInput": object{"CommandLine": "node verify_webkit.mjs\nsecond line", "WaitMsBeforeAsync": 10000, "IsDaemon": false},
			})
			peer.usage()
			peer.checkRunning()

			// Still alive after 5m silence (no premature kill for quiet commands).
			time.Sleep(antigravityCommandSilentTimeout + antigravityCommandGraceTimeout + antigravityCommandPollInterval)
			peer.checkRunning()

			// Fails clearly after the 30m hold timeout.
			time.Sleep(antigravityCommandHoldTimeout)
			err := peer.waitResult()
			if err == nil {
				t.Fatal("expected mid-turn 30m hold timeout to fail")
			}
			if errors.Is(err, ErrUnconfirmed) {
				t.Fatalf("mid-turn command timeout should fail cleanly instead of ErrUnconfirmed: %v", err)
			}
			want := `Antigravity background command "node verify_webkit.mjs" did not finish within 30 minutes and was stopped.`
			if err.Error() != want {
				t.Fatalf("got error %q, want %q", err.Error(), want)
			}
			if !peer.runtime.orphanedBackground {
				t.Fatal("expected orphanedBackground marked on 30m timeout")
			}
			if got := peer.sink.byID["tool-silent-no-log"].Status; got != "unknown" {
				t.Fatalf("expected timed-out command marked unknown, got %q", got)
			}
		})
	})

	t.Run("30m hold timeout without post-tool reply fails clearly naming held commands", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			peer := startConfiguredAntigravityPrompt(t, func(context.Context) antigravityProbeState {
				return antigravityProbeIdle
			}, func(rt *acpRuntime, _ *recordingSink) <-chan struct{} {
				rt.agyCLI = true
				rt.initial.AgentInfo = &acp.Implementation{Name: "agy", Version: "1.5.30"}
				return nil
			})

			peer.update(object{
				"sessionUpdate": "tool_call", "toolCallId": "cmd-b", "kind": "execute", "title": "Running run_command", "status": "in_progress",
				"rawInput": object{"CommandLine": "npm run e2e", "WaitMsBeforeAsync": 10000, "IsDaemon": false},
			})
			peer.update(object{
				"sessionUpdate": "tool_call", "toolCallId": "cmd-a", "kind": "execute", "title": "Running run_command", "status": "in_progress",
				"rawInput": object{"CommandLine": "go test ./...", "WaitMsBeforeAsync": 10000, "IsDaemon": false},
			})
			peer.usage()
			peer.checkRunning()

			time.Sleep(antigravityCommandHoldTimeout + time.Minute)
			err := peer.waitResult()
			if err == nil {
				t.Fatal("expected 30m hold timeout without reply to fail")
			}
			if errors.Is(err, ErrUnconfirmed) {
				t.Fatalf("expected explicit failure instead of ErrUnconfirmed: %v", err)
			}
			want := `Antigravity background commands ("go test ./...", "npm run e2e") did not finish within 30 minutes and was stopped.`
			if err.Error() != want {
				t.Fatalf("got error %q, want %q", err.Error(), want)
			}
			if !peer.runtime.orphanedBackground {
				t.Fatal("expected orphanedBackground marked on 30m timeout")
			}
		})
	})

	t.Run("active log growth stays alive past 30m hold timeout while session/prompt stays open", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var size atomic.Int64
			var modNano atomic.Int64
			peer := startConfiguredAntigravityPrompt(t, func(context.Context) antigravityProbeState {
				return antigravityProbeIdle
			}, func(rt *acpRuntime, _ *recordingSink) <-chan struct{} {
				rt.background.commandProbe = func(_ context.Context, ids []string) map[string]antigravityCommandStatus {
					out := map[string]antigravityCommandStatus{}
					for _, id := range ids {
						out[id] = antigravityCommandStatus{
							hasLog:     true,
							logSize:    size.Load(),
							logModTime: time.Unix(0, modNano.Load()),
						}
					}
					return out
				}
				return nil
			})

			peer.command("long-build", "in_progress", false)
			size.Store(100)
			modNano.Store(time.Now().UnixNano())
			peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Running full build..."}})
			peer.usage()

			for range 10 {
				time.Sleep(antigravityCommandSilentTimeout - time.Minute)
				size.Add(256)
				modNano.Store(time.Now().UnixNano())
				peer.checkRunning()
			}

			peer.exitCommand("long-build")
			peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Build succeeded."}})
			peer.usage()
			peer.endPrompt()
			peer.settle()
			peer.checkResult(nil)
			if peer.runtime.orphanedBackground {
				t.Fatal("active build must not be marked orphaned")
			}
		})
	})

	t.Run("manual finish waiting works while session/prompt is still held open", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			wake := make(chan struct{}, 1)
			peer := startConfiguredAntigravityPrompt(t, nil, func(rt *acpRuntime, _ *recordingSink) <-chan struct{} {
				rt.agyCLI = true
				rt.initial.AgentInfo = &acp.Implementation{Name: "agy", Version: "1.5.30"}
				return wake
			})

			peer.command("hung-cmd", "in_progress", false)
			peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Changes ready; waiting on slow check."}})
			peer.usage()
			peer.checkRunning()

			fn := peer.sink.getFinishWaiting()
			if fn == nil {
				t.Fatal("expected finishWaiting enabled during in-flight background command hold")
			}
			if err := fn(); err != nil {
				t.Fatalf("finishWaiting returned error: %v", err)
			}
			peer.checkResult(nil)

			if !peer.runtime.orphanedBackground {
				t.Fatal("expected orphanedBackground set after manual finish waiting")
			}
			if got := peer.sink.byID["tool-hung-cmd"].Status; got != "interrupted" {
				t.Fatalf("expected manually released command marked interrupted, got %q", got)
			}
			last := peer.sink.items[len(peer.sink.items)-1]
			if last.Text != "Changes ready; waiting on slow check." || last.Phase != model.ItemPhaseFinal {
				t.Fatalf("expected final reply preserved: %+v", last)
			}
		})
	})

	t.Run("pending external lever ask pauses silence timeout and resumes after answer", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var reqSink *pendingRequestTestSink
			var logTime time.Time
			peer := startConfiguredAntigravityPrompt(t, func(context.Context) antigravityProbeState {
				return antigravityProbeIdle
			}, func(rt *acpRuntime, sink *recordingSink) <-chan struct{} {
				reqSink = &pendingRequestTestSink{recordingSink: sink}
				reqSink.pending.Store(true)
				rt.sink = reqSink
				rt.background.commandProbe = func(_ context.Context, ids []string) map[string]antigravityCommandStatus {
					out := map[string]antigravityCommandStatus{}
					for _, id := range ids {
						out[id] = antigravityCommandStatus{hasLog: true, logSize: 0, logModTime: logTime}
					}
					return out
				}
				return nil
			})

			peer.command("lever-ask", "in_progress", false)
			logTime = time.Now()
			peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Please complete sign-in in the prompt."}})
			peer.usage()

			// User takes 15 minutes to answer `lever ask`: must stay running and keep FinishWaiting disabled.
			time.Sleep(15 * time.Minute)
			peer.checkRunning()
			if reqSink.getFinishWaiting() != nil {
				t.Fatal("finishWaiting must stay disabled while an external user request is pending")
			}

			// After user answers (pending becomes false), a still-wedged command marks quiet at 5m and expires at 30m.
			reqSink.pending.Store(false)
			time.Sleep(antigravityCommandSilentTimeout + antigravityCommandGraceTimeout + 2*antigravityCommandPollInterval)
			peer.checkRunning()
			if tasks := reqSink.getBackgroundTasks(); len(tasks) != 1 || tasks[0].Status != "quiet" {
				t.Fatalf("expected quiet task after 5m post-answer silence, got %+v", tasks)
			}
			time.Sleep(antigravityCommandHoldTimeout)
			peer.checkResult(nil)
			if got := reqSink.getBackgroundOutcome(); got != "timed_out" {
				t.Fatalf("expected backgroundOutcome timed_out, got %q", got)
			}
			if got := reqSink.byID["tool-lever-ask"].Status; got != "unknown" {
				t.Fatalf("expected wedged command released after 30m hold expiry, got %q", got)
			}
		})
	})

	t.Run("fallback 30m hold timeout releases silent in-flight command without commandProbe", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			peer := startConfiguredAntigravityPrompt(t, func(context.Context) antigravityProbeState {
				return antigravityProbeIdle
			}, func(rt *acpRuntime, _ *recordingSink) <-chan struct{} {
				rt.agyCLI = true
				rt.initial.AgentInfo = &acp.Implementation{Name: "agy", Version: "1.5.30"}
				return nil
			})

			peer.command("hung-no-probe", "in_progress", false)
			peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Waiting for background task."}})
			peer.usage()

			time.Sleep(antigravityCommandHoldTimeout - time.Minute)
			peer.checkRunning()

			time.Sleep(2 * time.Minute)
			peer.checkResult(nil)
			if !peer.runtime.orphanedBackground {
				t.Fatal("expected orphanedBackground set on 30m in-flight hold expiry")
			}
			if got := peer.sink.getBackgroundOutcome(); got != "timed_out" {
				t.Fatalf("expected backgroundOutcome timed_out on 30m expiry, got %q", got)
			}
			if got := peer.sink.byID["tool-hung-no-probe"].Status; got != "unknown" {
				t.Fatalf("expected hung command marked unknown, got %q", got)
			}
		})
	})

	t.Run("quiet in-flight sibling stays alive without killing while active sibling runs", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var hungLogTime time.Time
			var buildSize atomic.Int64
			var buildLogTime atomic.Int64
			peer := startConfiguredAntigravityPrompt(t, func(context.Context) antigravityProbeState {
				return antigravityProbeIdle
			}, func(rt *acpRuntime, _ *recordingSink) <-chan struct{} {
				rt.background.commandProbe = func(_ context.Context, ids []string) map[string]antigravityCommandStatus {
					out := map[string]antigravityCommandStatus{}
					for _, id := range ids {
						switch id {
						case "hung-cmd":
							out[id] = antigravityCommandStatus{hasLog: true, logSize: 0, logModTime: hungLogTime}
						case "active-build":
							out[id] = antigravityCommandStatus{
								hasLog:     true,
								logSize:    buildSize.Load(),
								logModTime: time.Unix(0, buildLogTime.Load()),
							}
						}
					}
					return out
				}
				return nil
			})

			peer.command("hung-cmd", "in_progress", false)
			hungLogTime = time.Now()
			peer.command("active-build", "in_progress", false)
			buildSize.Store(10)
			buildLogTime.Store(time.Now().UnixNano())
			peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Build running."}})
			peer.usage()

			// Advance past 5m while keeping active-build's log growing.
			for range 65 {
				time.Sleep(antigravityCommandPollInterval)
				buildSize.Add(16)
				buildLogTime.Store(time.Now().UnixNano())
			}
			peer.checkRunning()
			if got := peer.sink.byID["tool-hung-cmd"].Status; got != "running" {
				t.Fatalf("expected quiet sibling kept running (not auto-killed), got %q", got)
			}
			if got := peer.sink.byID["tool-active-build"].Status; got != "running" {
				t.Fatalf("expected active sibling still running, got %q", got)
			}
			tasks := peer.sink.getBackgroundTasks()
			foundQuiet, foundActive := false, false
			for _, task := range tasks {
				if task.ID == "hung-cmd" && task.Status == "quiet" {
					foundQuiet = true
				}
				if task.ID == "active-build" && task.Status == "running" {
					foundActive = true
				}
			}
			if !foundQuiet || !foundActive {
				t.Fatalf("expected hung-cmd quiet and active-build running, got %+v", tasks)
			}

			peer.exitCommand("hung-cmd")
			peer.exitCommand("active-build")
			peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Build complete."}})
			peer.usage()
			peer.endPrompt()
			peer.settle()
			peer.checkResult(nil)
			if got := peer.sink.getBackgroundOutcome(); got != "completed" {
				t.Fatalf("expected backgroundOutcome completed, got %q", got)
			}
		})
	})

	t.Run("redirected output file growth keeps task running with live preview instead of quiet", func(t *testing.T) {
		redirectPath := filepath.Join(t.TempDir(), "argos_run_container.txt")
		synctest.Test(t, func(t *testing.T) {
			var logTime time.Time
			peer := startConfiguredAntigravityPrompt(t, func(context.Context) antigravityProbeState {
				return antigravityProbeIdle
			}, func(rt *acpRuntime, _ *recordingSink) <-chan struct{} {
				rt.background.commandProbe = func(_ context.Context, ids []string) map[string]antigravityCommandStatus {
					out := map[string]antigravityCommandStatus{}
					for _, id := range ids {
						out[id] = antigravityCommandStatus{hasLog: true, logSize: 0, logModTime: logTime}
					}
					return out
				}
				return nil
			})

			peer.update(object{
				"sessionUpdate": "tool_call",
				"toolCallId":    "argos-1",
				"kind":          "execute",
				"title":         "Running run_command",
				"status":        "in_progress",
				"rawInput": object{
					"CommandLine": "argos run 'query metrics' > " + redirectPath + " 2>&1",
					"toolSummary": "Query Argos container metrics",
					"IsDaemon":    false,
				},
			})
			logTime = time.Now()
			if err := os.WriteFile(redirectPath, []byte("[11:31:53] fetching RSS/Page Cache...\n"), 0600); err != nil {
				t.Fatal(err)
			}
			peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Waiting for Argos metrics."}})
			peer.usage()

			time.Sleep(antigravityCommandPollInterval + time.Second)
			peer.checkRunning()
			tasks := peer.sink.getBackgroundTasks()
			if len(tasks) != 1 || tasks[0].Status != "running" || !strings.Contains(tasks[0].RedirectTarget, redirectPath) || !strings.Contains(tasks[0].OutputPreview, "fetching RSS/Page Cache") {
				t.Fatalf("expected redirected task running with live preview, got %+v", tasks)
			}

			peer.exitCommand("argos-1")
			peer.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Summary complete."}})
			peer.usage()
			peer.endPrompt()
			peer.settle()
			peer.checkResult(nil)
		})
	})
}
