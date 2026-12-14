package provider

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"lever/internal/model"
)

// A small parent fixture using the inbox and subagent records written by agy 1.5.12+.
type antigravityChildFixture struct {
	*testing.T
	store *antigravitySessionDB
	db    *sql.DB
	seq   int
}

func newAntigravityChildFixture(t *testing.T) *antigravityChildFixture {
	t.Helper()
	root := t.TempDir()
	store := &antigravitySessionDB{profile: root, dataDir: root, path: filepath.Join(root, "conversations", "test-session.db")}
	if err := os.MkdirAll(filepath.Dir(store.path), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", store.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec("PRAGMA journal_mode=WAL; CREATE TABLE steps(idx INTEGER PRIMARY KEY, step_type INTEGER, status INTEGER, metadata BLOB, step_payload BLOB)"); err != nil {
		t.Fatal(err)
	}
	return &antigravityChildFixture{T: t, db: db, store: store}
}

func (f *antigravityChildFixture) nextTimestamp() string {
	f.seq++
	return time.Date(2026, 11, 23, 5, 0, f.seq, 0, time.UTC).Format(time.RFC3339Nano)
}

func (f *antigravityChildFixture) writeJSON(path string, value any) {
	f.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		f.Fatal(err)
	}
	raw, err := json.Marshal(value)
	if err != nil {
		f.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		f.Fatal(err)
	}
}

func (f *antigravityChildFixture) step(idx, kind int, metadata, payload []byte) {
	f.Helper()
	if _, err := f.db.Exec("INSERT OR REPLACE INTO steps VALUES(?,?,3,?,?)", idx, kind, metadata, payload); err != nil {
		f.Fatal(err)
	}
}

func (f *antigravityChildFixture) declare(idx int, call, child, state string) {
	f.Helper()
	f.writeJSON(
		filepath.Join(f.store.dataDir, "brain", "test-session", ".system_generated", "subagents", child+".json"),
		antigravityChildRecord{ConversationID: child, State: state},
	)
	f.writeJSON(
		filepath.Join(f.store.dataDir, "brain", child, ".system_generated", "messages", fmt.Sprintf("%03d-launch.json", idx)),
		object{
			"sender":    "test-session",
			"recipient": child,
			"timestamp": f.nextTimestamp(),
			"content":   "Investigate",
			"sourceMetadata": object{
				"tool": object{
					"conversationId": "test-session",
					"stepIndex":      idx,
					"toolCall": object{
						"id":   call,
						"name": "invoke_subagent",
					},
				},
			},
		},
	)
	f.writeJSON(
		filepath.Join(f.store.dataDir, "brain", child, ".system_generated", "messages", "read.json"),
		object{"launch": true},
	)
}

func (f *antigravityChildFixture) kill(child string) {
	f.Helper()
	f.writeJSON(
		filepath.Join(f.store.dataDir, "brain", "test-session", ".system_generated", "subagents", child+".json"),
		antigravityChildRecord{ConversationID: child, State: "SUBAGENT_STATE_KILLED"},
	)
}

func (f *antigravityChildFixture) sendMessage(idx int, child, text string) {
	f.Helper()
	f.writeJSON(
		filepath.Join(f.store.dataDir, "brain", child, ".system_generated", "messages", fmt.Sprintf("%03d-followup.json", idx)),
		object{
			"sender":    "test-session",
			"recipient": child,
			"timestamp": f.nextTimestamp(),
			"content":   text,
			"sourceMetadata": object{
				"tool": object{
					"conversationId": "test-session",
					"toolCall": object{
						"id":   fmt.Sprintf("msg-%d", idx),
						"name": "send_message",
					},
				},
			},
		},
	)
}

func (f *antigravityChildFixture) report(idx int, sender, recipient, text string) {
	f.Helper()
	f.writeJSON(
		filepath.Join(f.store.dataDir, "brain", "test-session", ".system_generated", "messages", fmt.Sprintf("%03d-report.json", idx)),
		object{
			"sender":    sender,
			"recipient": recipient,
			"timestamp": f.nextTimestamp(),
			"content":   text,
		},
	)
}

func (f *antigravityChildFixture) reply(idx int, _ string) {
	f.Helper()
	f.step(idx, 15, nil, nil)
}

func (p *antigravityPromptPeer) message(text string) {
	p.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": text}})
	p.usage()
}

func TestAntigravityDetachedSubagentContinuesOriginalPrompt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newAntigravityChildFixture(t)
		p := startAntigravityPrompt(t)
		p.runtime.background.childProbe = f.store.watchSubagents("test-session")
		f.declare(2, "launch", "researcher", "SUBAGENT_STATE_ALIVE")
		p.tool("launch", "other", "Run invoke_subagent", "in_progress")
		p.completeTool("launch")
		p.message("Waiting for research.")
		p.endPrompt()
		time.Sleep(antigravityReplyTimeout + time.Second)
		p.checkRunning()
		child := p.sink.byID["subagent:launch"]
		if child.Status != "running" || child.Subagent.FinishedAt != "" {
			t.Fatalf("launch acknowledgement finished the child: %+v", child)
		}

		// Neither a message from someone else nor one addressed to a different
		// parent can finish this child.
		f.report(4, "someone-else", "test-session", "researcher")
		f.report(5, "researcher", "different-parent", "not our report")
		p.message("Still waiting.")
		p.settle()
		p.checkRunning()
		if child := p.sink.byID["subagent:launch"]; child.Status != "running" || child.Subagent.Progress != "" {
			t.Fatalf("unrelated message attributed to child: %+v", child)
		}

		// First report arrives; parent receives it and stays active waiting for
		// its synthesis (or follow-up send_message).
		f.report(7, "researcher", "test-session", "Research result.")
		p.settle()
		p.checkRunning()

		// Parent emits commentary, then calls send_message to ask the child
		// for more detail, which reactivates the child.
		p.message("Checking one detail.")
		time.Sleep(20 * time.Millisecond)
		p.tool("msg-9", "other", "Running send_message", "in_progress")
		f.sendMessage(9, "researcher", "Check one more file.")
		p.completeTool("msg-9")
		p.message("Waiting for the extra detail.")
		p.settle()
		p.checkRunning()
		if child := p.sink.byID["subagent:launch"]; child.Status != "running" {
			t.Fatalf("follow-up send_message did not reactivate child: %+v", child)
		}

		// Revised report arrives, then parent streams final synthesis.
		f.report(11, "researcher", "test-session", "Revised research result.")
		p.settle()
		p.checkRunning()
		p.message("\n\nFinal synthesis.")
		p.settle()
		p.checkResult(nil)
		child = p.sink.byID["subagent:launch"]
		if child.Status != "completed" || child.Text != "Revised research result." || child.Subagent.FinishedAt == "" {
			t.Fatalf("missing child report: %+v", child)
		}
		last := p.sink.items[len(p.sink.items)-1]
		if last.Status != "completed" || !strings.HasSuffix(last.Text, "Final synthesis.") {
			t.Fatalf("missing parent synthesis: %+v", last)
		}
	})
}

func TestAntigravityDetachedSubagentsAlreadyReportedAtEndTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newAntigravityChildFixture(t)
		p := startAntigravityPrompt(t)
		p.runtime.background.childProbe = f.store.watchSubagents("test-session")
		for i, id := range []string{"first", "second", "killed"} {
			state := "SUBAGENT_STATE_ALIVE"
			if id == "killed" {
				state = "SUBAGENT_STATE_KILLED"
			}
			f.declare(i+1, id, "child-"+id, state)
			p.tool(id, "other", "Run invoke_subagent", "in_progress")
			p.completeTool(id)
		}
		f.report(5, "child-second", "test-session", "second report")
		f.report(6, "child-first", "test-session", "first report")
		p.message("Both findings.")
		p.endPrompt()
		p.settle()
		p.checkResult(nil)
		for _, id := range []string{"first", "second"} {
			if child := p.sink.byID["subagent:"+id]; child.Status != "completed" || child.Text != id+" report" {
				t.Fatalf("incorrect child result: %+v", child)
			}
		}
		if p.sink.byID["subagent:killed"].Status != "interrupted" {
			t.Fatal("killed child should be interrupted")
		}
	})
}

func TestAntigravityDetachedSubagentParallelLongSynthesisNeverAsksManualConfirm(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var probeState atomic.Int32
		probeState.Store(int32(antigravityProbePending))
		f := newAntigravityChildFixture(t)
		p := startAntigravityPromptWithProbe(t, func(context.Context) antigravityProbeState {
			return antigravityProbeState(probeState.Load())
		})
		p.runtime.background.childProbe = f.store.watchSubagents("test-session")

		analysts := []string{"provider", "core-model", "app-core", "backend", "frontend", "docs"}
		for i, name := range analysts {
			f.declare(i+1, "call-"+name, "child-"+name, "SUBAGENT_STATE_ALIVE")
			p.tool("call-"+name, "other", "Run invoke_subagent", "in_progress")
			p.completeTool("call-" + name)
		}
		p.message("Launched 6 analysts.")
		p.endPrompt()
		p.settle()
		p.checkRunning()

		// First 5 analysts report while the 6th is still running.
		for i, name := range analysts[:5] {
			f.report(10+i, "child-"+name, "test-session", name+" findings")
		}
		p.settle()
		p.checkRunning()
		for _, name := range analysts[:5] {
			if c := p.sink.byID["subagent:call-"+name]; c.Status != "completed" || c.Text != name+" findings" {
				t.Fatalf("reported analyst %s did not finish cleanly: %+v", name, c)
			}
		}
		if c := p.sink.byID["subagent:call-docs"]; c.Status != "running" {
			t.Fatalf("still-running analyst finished early: %+v", c)
		}

		// Last analyst reports; parent then thinks and streams for >6 minutes
		// (exceeding antigravityReplyTimeout) and runs a tool before finishing.
		f.report(20, "child-docs", "test-session", "docs findings")
		p.settle()
		p.checkRunning()
		for range 12 {
			time.Sleep(35 * time.Second)
			p.update(object{"sessionUpdate": "agent_thought_chunk", "content": object{"type": "text", "text": "Synthesizing..."}})
			p.checkRunning()
		}
		p.update(object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": "Combined analysis across all 6 areas."}})
		p.tool("read-1", "read", "Running read_file", "in_progress")
		p.completeTool("read-1")
		// Parent finishes cleanly without extra trailing text; DB goes idle.
		probeState.Store(int32(antigravityProbeIdle))
		time.Sleep(antigravityChildIdleGrace + 2*antigravitySettleTimeout)
		p.checkResult(nil)
		for _, name := range analysts {
			if c := p.sink.byID["subagent:call-"+name]; c.Status != "completed" || c.Text != name+" findings" {
				t.Fatalf("analyst %s missing final state: %+v", name, c)
			}
		}
	})
}

func TestAntigravityDetachedSubagentFailOpenAndLifecycle(t *testing.T) {
	t.Run("missing native evidence fails open", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			p := startAntigravityPrompt(t)
			p.runtime.background.childProbe = (*antigravitySessionDB)(nil).watchSubagents("test-session")
			p.tool("async", "other", "Run invoke_subagent", "in_progress")
			p.completeTool("async")
			p.endPrompt()
			p.settle()
			p.checkResult(nil)
			if child := p.sink.byID["subagent:async"]; child.Status != "completed" {
				t.Fatalf("unproven subagent should fail open as completed, got %+v", child)
			}
		})
	})

	t.Run("killed mid-wait settles without waiting for parent reply", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newAntigravityChildFixture(t)
			p := startAntigravityPrompt(t)
			p.runtime.background.childProbe = f.store.watchSubagents("test-session")
			f.declare(1, "launch", "child-1", "SUBAGENT_STATE_ALIVE")
			p.tool("launch", "other", "Run invoke_subagent", "in_progress")
			p.completeTool("launch")
			p.message("Waiting.")
			p.endPrompt()
			p.settle()
			p.checkRunning()

			f.kill("child-1")
			p.settle()
			p.checkResult(nil)
			if child := p.sink.byID["subagent:launch"]; child.Status != "interrupted" {
				t.Fatalf("killed child should be interrupted, got %+v", child)
			}
		})
	})

	t.Run("silent parent after report completes cleanly", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newAntigravityChildFixture(t)
			p := startAntigravityPrompt(t)
			p.runtime.background.childProbe = f.store.watchSubagents("test-session")
			f.declare(1, "launch", "child-1", "SUBAGENT_STATE_ALIVE")
			p.tool("launch", "other", "Run invoke_subagent", "in_progress")
			p.completeTool("launch")
			p.endPrompt()
			p.settle()
			p.checkRunning()

			f.report(2, "child-1", "test-session", "Done quietly.")
			time.Sleep(antigravityChildReplyTimeout + 2*antigravitySettleTimeout)
			p.checkResult(nil)
			if child := p.sink.byID["subagent:launch"]; child.Status != "completed" || child.Text != "Done quietly." {
				t.Fatalf("unexpected child state: %+v", child)
			}
		})
	})

	for _, tc := range []struct {
		name string
		end  func(*antigravityPromptPeer)
		want error
	}{
		{"stop", func(p *antigravityPromptPeer) { p.stop() }, context.Canceled},
		{"disconnect", func(p *antigravityPromptPeer) { _ = p.peer.Close() }, ErrUnconfirmed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newAntigravityChildFixture(t)
				p := startAntigravityPrompt(t)
				p.runtime.background.childProbe = f.store.watchSubagents("test-session")
				f.declare(1, "async", "child-async", "SUBAGENT_STATE_ALIVE")
				p.tool("async", "other", "Run invoke_subagent", "in_progress")
				p.completeTool("async")
				p.endPrompt()
				p.settle()
				p.checkRunning()
				tc.end(p)
				p.checkResult(tc.want)
			})
		})
	}
}

func TestAntigravityDetachedBatchWaitsForAllReports(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newAntigravityChildFixture(t)
		p := startAntigravityPrompt(t)
		p.runtime.background.childProbe = f.store.watchSubagents("test-session")
		f.declare(1, "batch", "child-a", "SUBAGENT_STATE_ALIVE")
		f.declare(2, "batch", "child-b", "SUBAGENT_STATE_ALIVE")
		p.update(object{"sessionUpdate": "tool_call", "toolCallId": "batch", "kind": "other", "title": "Running invoke_subagent", "status": "in_progress",
			"rawInput": object{"Subagents": []object{{"Role": "A"}, {"Role": "B"}}}})
		p.completeTool("batch")
		f.report(3, "child-a", "test-session", "A")
		p.message("Waiting for B.")
		p.endPrompt()
		time.Sleep(antigravityReplyTimeout + 2*time.Second)
		p.checkRunning()
		f.report(5, "child-b", "test-session", "B")
		p.message("A and B.")
		p.settle()
		p.checkResult(nil)
		if c := p.sink.byID["subagent:batch"]; c.Text != "A\n\nB" || c.Status != "completed" {
			t.Fatalf("batch finished without both results: %+v", c)
		}
	})
}

func TestAntigravityDetachedSubagentProviderFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newAntigravityChildFixture(t)
		p := startAntigravityPrompt(t)
		p.runtime.background.childProbe = f.store.watchSubagents("test-session")
		f.declare(1, "launch", "researcher", "SUBAGENT_STATE_ALIVE")
		p.tool("launch", "other", "Run invoke_subagent", "in_progress")
		p.completeTool("launch")
		f.step(2, 17, nil, nil)
		p.endPrompt()
		p.settle()
		p.checkResult(errAntigravityProvider)
	})
}

func TestAntigravityDetachedSubagentRejectsSymlinkedInbox(t *testing.T) {
	f := newAntigravityChildFixture(t)
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.json")
	f.writeJSON(secret, object{
		"sender":    "test-session",
		"recipient": "child-1",
		"sourceMetadata": object{
			"tool": object{"toolCall": object{"id": "launch", "name": "invoke_subagent"}},
		},
	})
	f.writeJSON(
		filepath.Join(f.store.dataDir, "brain", "test-session", ".system_generated", "subagents", "child-1.json"),
		antigravityChildRecord{ConversationID: "child-1", State: "SUBAGENT_STATE_ALIVE"},
	)
	inboxDir := filepath.Join(f.store.dataDir, "brain", "child-1", ".system_generated", "messages")
	if err := os.MkdirAll(inboxDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(inboxDir, "launch.json")); err != nil {
		t.Fatal(err)
	}
	probe := f.store.watchSubagents("test-session")
	outcomes, err := probe(context.Background(), map[string]int{"launch": 1})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(outcomes) != 0 {
		t.Fatalf("symlinked inbox file should be ignored, got %+v", outcomes)
	}
}

func encodeTestProtoBytes(field uint64, val []byte) []byte {
	var out []byte
	out = binary.AppendUvarint(out, (field<<3)|2)
	out = binary.AppendUvarint(out, uint64(len(val)))
	return append(out, val...)
}

func encodeTestToolMetadata(id, name, argsJSON string) []byte {
	var toolCall []byte
	toolCall = append(toolCall, encodeTestProtoBytes(1, []byte(id))...)
	toolCall = append(toolCall, encodeTestProtoBytes(2, []byte(name))...)
	if argsJSON != "" {
		toolCall = append(toolCall, encodeTestProtoBytes(3, []byte(argsJSON))...)
	}
	return encodeTestProtoBytes(4, toolCall)
}

func (f *antigravityChildFixture) openChildDB(child string) *sql.DB {
	f.Helper()
	dbPath := filepath.Join(f.store.dataDir, "conversations", child+".db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec("PRAGMA journal_mode=WAL; CREATE TABLE IF NOT EXISTS steps(idx INTEGER PRIMARY KEY, step_type INTEGER, status INTEGER, metadata BLOB, step_payload BLOB)"); err != nil {
		f.Fatal(err)
	}
	return db
}

func (f *antigravityChildFixture) setChildStep(db *sql.DB, idx, stepType, status int, metadata, payload []byte) {
	f.Helper()
	if _, err := db.Exec("INSERT OR REPLACE INTO steps(idx, step_type, status, metadata, step_payload) VALUES(?,?,?,?,?)", idx, stepType, status, metadata, payload); err != nil {
		f.Fatal(err)
	}
}

func TestAntigravityDetachedSubagentInterimProgressStaysRunning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newAntigravityChildFixture(t)
		p := startAntigravityPromptWithProbe(t, f.store.watchBackground())
		p.runtime.background.childProbe = f.store.watchSubagents("test-session")

		f.declare(1, "launch", "harness", "SUBAGENT_STATE_ALIVE")
		childDB := f.openChildDB("harness")
		f.setChildStep(childDB, 10, 132, 2, encodeTestToolMetadata("cmd-bg", "run_command", `{"CommandLine":"pnpm test:perf"}`), nil)
		f.setChildStep(childDB, 11, 132, 2, encodeTestToolMetadata("sched-bg", "schedule", `{"DurationSeconds":120}`), nil)
		f.setChildStep(childDB, 12, 132, 2, encodeTestToolMetadata("srv", "run_command", `{"CommandLine":"npm run dev","IsDaemon":true}`), nil)
		f.setChildStep(childDB, 13, 132, 2, encodeTestToolMetadata("read-orphan", "read_file", `{"Path":"README.md"}`), nil)

		p.tool("launch", "other", "Run invoke_subagent", "in_progress")
		p.completeTool("launch")
		p.tool("timer-parent", "other", "Run schedule", "in_progress")
		p.message("Waiting for harness.")
		p.endPrompt()
		p.checkRunning()

		// Child sends an interim progress update while still working: tool error step
		// awaiting planner, plus active background run_command and schedule.
		f.setChildStep(childDB, 14, 132, 3, encodeTestToolMetadata("msg-1", "send_message", `{"Message":"Status: first run in progress"}`), nil)
		f.setChildStep(childDB, 15, 132, 7, encodeTestToolMetadata("sched-dup", "schedule", `{"DurationSeconds":90}`), nil)
		f.report(2, "harness", "test-session", "Status: first run in progress")
		// Parent's timer cancels early on the progress message; parent replies and goes idle.
		p.completeTool("timer-parent")
		f.step(5, 15, nil, nil)
		p.message("Waiting for baseline numbers.")

		// Must stay alive while child step 15 awaits planner response.
		p.settle()
		p.checkRunning()
		if child := p.sink.byID["subagent:launch"]; child.Status != "running" || child.Subagent.Progress != "Status: first run in progress" {
			t.Fatalf("interim progress prematurely finished subagent: %+v", child)
		}

		// Even after child yields its turn (PLANNER_RESPONSE DONE), its non-daemon
		// background command (step 10) and schedule (step 11) keep it running.
		f.setChildStep(childDB, 16, 15, 3, nil, nil)
		p.settle()
		p.checkRunning()

		// Background command & schedule finish, but an unread high-priority wake is
		// sitting in child's inbox before agy dequeues it into steps.
		f.setChildStep(childDB, 10, 132, 3, encodeTestToolMetadata("cmd-bg", "run_command", `{"CommandLine":"pnpm test:perf"}`), nil)
		f.setChildStep(childDB, 11, 132, 3, encodeTestToolMetadata("sched-bg", "schedule", `{"DurationSeconds":120}`), nil)
		f.writeJSON(
			filepath.Join(f.store.dataDir, "brain", "harness", ".system_generated", "messages", "wake-task.json"),
			object{"id": "wake-task", "sender": "harness/task-10", "recipient": "harness", "priority": "MESSAGE_PRIORITY_HIGH", "content": "Command exited with code 0"},
		)
		p.settle()
		p.checkRunning()

		// Child consumes the wake, sends final baseline report, and finishes its turn.
		// Both the daemon command (step 12) and orphaned read_file (step 13) remain
		// status=2 and must NOT hold the completed child open.
		f.writeJSON(
			filepath.Join(f.store.dataDir, "brain", "harness", ".system_generated", "messages", "read.json"),
			object{"wake-task": true},
		)
		f.setChildStep(childDB, 17, 15, 3, nil, nil)
		f.writeJSON(
			filepath.Join(f.store.dataDir, "brain", "test-session", ".system_generated", "messages", "020-final.json"),
			object{
				"id":        "020-final",
				"sender":    "harness",
				"recipient": "test-session",
				"priority":  "MESSAGE_PRIORITY_HIGH",
				"timestamp": f.nextTimestamp(),
				"content":   "Baseline: typing p95=42ms",
			},
		)
		p.settle()
		p.checkRunning()
		if child := p.sink.byID["subagent:launch"]; child.Status != "completed" || child.Text != "Baseline: typing p95=42ms" {
			t.Fatalf("child did not finish with final report: %+v", child)
		}

		// Parent reads the high-priority report, answers, and settles cleanly.
		f.writeJSON(
			filepath.Join(f.store.dataDir, "brain", "test-session", ".system_generated", "messages", "read.json"),
			object{"020-final": true},
		)
		p.message("\n\nOptimized based on baseline.")
		p.settle()
		p.checkResult(nil)
		if last := p.sink.items[len(p.sink.items)-1]; !strings.HasSuffix(last.Text, "Optimized based on baseline.") {
			t.Fatalf("missing parent final synthesis: %+v", last)
		}
	})
}

func TestAntigravityDetachedSubagentIdleSystemNoticeSettles(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newAntigravityChildFixture(t)
		p := startAntigravityPromptWithProbe(t, f.store.watchBackground())
		p.runtime.background.childProbe = f.store.watchSubagents("test-session")

		f.declare(1, "launch", "quiet-child", "SUBAGENT_STATE_ALIVE")
		childDB := f.openChildDB("quiet-child")
		f.setChildStep(childDB, 1, 15, 3, nil, nil)

		p.tool("launch", "other", "Run invoke_subagent", "in_progress")
		p.completeTool("launch")
		p.message("Waiting for child.")
		p.endPrompt()
		p.settle()
		p.checkRunning()

		// Child goes idle without send_message; agy writes a system notice with
		// sourceMetadata.conversationId pointing to the child.
		f.writeJSON(
			filepath.Join(f.store.dataDir, "brain", "test-session", ".system_generated", "messages", "idle.json"),
			object{
				"id":        "idle",
				"recipient": "test-session",
				"sender":    "system",
				"priority":  "MESSAGE_PRIORITY_HIGH",
				"timestamp": f.nextTimestamp(),
				"content":   "Subagent quiet-child has gone idle. This was the subagent's most recent response: PONG",
				"sourceMetadata": object{
					"conversationId": "quiet-child",
				},
			},
		)
		f.writeJSON(
			filepath.Join(f.store.dataDir, "brain", "test-session", ".system_generated", "messages", "read.json"),
			object{"idle": true},
		)
		p.settle()
		p.checkRunning()
		p.message("\n\nChild answered PONG.")
		p.settle()
		p.checkResult(nil)
		if child := p.sink.byID["subagent:launch"]; child.Status != "completed" || !strings.Contains(child.Text, "PONG") {
			t.Fatalf("idle system notice did not complete child: %+v", child)
		}
	})
}

func TestAntigravityDetachedSubagentNestedGrandchildStaysRunning(t *testing.T) {
	f := newAntigravityChildFixture(t)
	f.declare(1, "launch", "child-1", "SUBAGENT_STATE_ALIVE")
	childDB := f.openChildDB("child-1")
	f.setChildStep(childDB, 1, 15, 3, nil, nil)
	f.report(2, "child-1", "test-session", "Delegated to grandchild.")

	// child-1 launched grandchild-1 which has not reported yet.
	f.writeJSON(
		filepath.Join(f.store.dataDir, "brain", "child-1", ".system_generated", "subagents", "grandchild-1.json"),
		antigravityChildRecord{ConversationID: "grandchild-1", State: "SUBAGENT_STATE_ALIVE"},
	)
	f.writeJSON(
		filepath.Join(f.store.dataDir, "brain", "grandchild-1", ".system_generated", "messages", "001-launch.json"),
		object{
			"sender":    "child-1",
			"recipient": "grandchild-1",
			"timestamp": f.nextTimestamp(),
			"content":   "Do sub-task",
			"sourceMetadata": object{
				"tool": object{
					"conversationId": "child-1",
					"toolCall":       object{"id": "grand-launch", "name": "invoke_subagent"},
				},
			},
		},
	)

	probe := f.store.watchSubagents("test-session")
	outcomes, err := probe(context.Background(), map[string]int{"launch": 1})
	if err != nil {
		t.Fatal(err)
	}
	if outcomes["launch"].status != "running" {
		t.Fatalf("expected child with active grandchild to stay running, got %+v", outcomes["launch"])
	}

	// Once grandchild reports and goes idle, child-1 becomes reported.
	f.writeJSON(
		filepath.Join(f.store.dataDir, "brain", "child-1", ".system_generated", "messages", "002-grand-report.json"),
		object{
			"sender":    "grandchild-1",
			"recipient": "child-1",
			"timestamp": f.nextTimestamp(),
			"content":   "Grandchild done.",
		},
	)
	outcomes, err = probe(context.Background(), map[string]int{"launch": 1})
	if err != nil {
		t.Fatal(err)
	}
	if outcomes["launch"].status != "reported" {
		t.Fatalf("expected child to report once grandchild finished, got %+v", outcomes["launch"])
	}
}

func TestAntigravityDetachedSubagentRetainsMainReplyBeforeFollowupTool(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newAntigravityChildFixture(t)
		p := startAntigravityPrompt(t)
		p.runtime.background.childProbe = f.store.watchSubagents("test-session")

		f.declare(1, "sub-1", "researcher-1", "SUBAGENT_STATE_ALIVE")
		f.declare(2, "sub-2", "researcher-2", "SUBAGENT_STATE_ALIVE")
		p.tool("sub-1", "other", "Run invoke_subagent", "in_progress")
		p.completeTool("sub-1")
		p.tool("sub-2", "other", "Run invoke_subagent", "in_progress")
		p.completeTool("sub-2")
		p.endPrompt()
		p.settle()
		p.checkRunning()

		// Subagent 1 finishes first; parent checks one detail (commentary + tool),
		// then emits the main recommendation while subagent 2 is still scanning.
		f.report(4, "researcher-1", "test-session", "ADE sandbox survey complete.")
		p.settle()
		p.checkRunning()

		p.message("Checking one detail.")
		time.Sleep(20 * time.Millisecond)
		p.tool("read-1", "read", "Read docs/sandbox.md", "in_progress")
		p.completeTool("read-1")
		p.message("Main recommendation: Route 1.")
		p.settle()
		p.checkRunning()

		// Subagent 2 finishes later; parent wakes up, reads a file, and posts an addendum.
		f.report(6, "researcher-2", "test-session", "Found botmux/docs-site/docs/zh/sandbox.md.")
		p.settle()
		p.checkRunning()

		p.tool("read-botmux", "read", "Read botmux/docs-site/docs/zh/sandbox.md", "in_progress")
		p.completeTool("read-botmux")
		p.message("Additional Botmux Linux evidence confirms Route 1 above.")
		p.settle()
		p.checkResult(nil)

		var commentary, mainReply, addendum model.Item
		ordered := make([]model.Item, 0, len(p.sink.byID))
		seen := map[string]bool{}
		for _, item := range p.sink.items {
			if seen[item.ID] {
				continue
			}
			seen[item.ID] = true
			latest := p.sink.byID[item.ID]
			ordered = append(ordered, latest)
			switch latest.Text {
			case "Checking one detail.":
				commentary = latest
			case "Main recommendation: Route 1.":
				mainReply = latest
			case "Additional Botmux Linux evidence confirms Route 1 above.":
				addendum = latest
			}
		}
		if commentary.ID == "" || commentary.Phase == model.ItemPhaseFinal {
			t.Fatalf("pre-tool commentary must not be marked final: %+v", commentary)
		}
		if mainReply.ID == "" || mainReply.Phase != model.ItemPhaseFinal {
			t.Fatalf("expected main reply before subagent 2 follow-up tool marked final: %+v", mainReply)
		}
		if addendum.ID == "" || addendum.Phase != model.ItemPhaseFinal {
			t.Fatalf("expected follow-up addendum marked final: %+v", addendum)
		}

		// Verify completed-run folding retains both final-phase replies while collapsing commentary + tools.
		run := model.Run{ID: "run-subagent-final", Status: "completed", Items: ordered}
		run.DeferCompletedSteps()
		var keptTexts []string
		for _, item := range run.Items {
			if item.Kind == "text" {
				keptTexts = append(keptTexts, item.Text)
			}
		}
		if len(keptTexts) != 2 || keptTexts[0] != mainReply.Text || keptTexts[1] != addendum.Text {
			t.Fatalf("expected DeferCompletedSteps to keep [mainReply, addendum], got %v (all=%+v)", keptTexts, run.Items)
		}
	})
}

func TestAntigravityDetachedLiveProgressAndCleanup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newAntigravityChildFixture(t)
		p := startAntigravityPrompt(t)
		p.runtime.background.childProbe = f.store.watchSubagents("test-session")
		p.tool("launch", "other", "Run invoke_subagent", "in_progress")
		p.completeTool("launch")
		time.Sleep(antigravityChildPollInterval)
		p.checkRunning()
		if child := p.sink.byID["subagent:launch"]; child.Status != "running" {
			t.Fatalf("missing native records prematurely completed child: %+v", child)
		}

		f.declare(1, "launch", "child", "SUBAGENT_STATE_ALIVE")
		log := filepath.Join(f.store.dataDir, "brain", "child", ".system_generated", "logs", "transcript.jsonl")
		if err := os.MkdirAll(filepath.Dir(log), 0700); err != nil {
			t.Fatal(err)
		}
		data := `{"source":"MODEL","type":"PLANNER_RESPONSE","thinking":"private","tool_calls":[{"name":"run_command","args":{"toolSummary":"\"Checking tests\"","CommandLine":"secret"}}]}
{"source":"MODEL","type":"GENERIC","content":"private tool output"}
{"source":"SYSTEM","type":"CHECKPOINT","content":"private checkpoint"}
{"source":"MODEL","type":"PLANNER_RESPONSE","content":`
		if err := os.WriteFile(log, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		time.Sleep(antigravityChildPollInterval)
		p.checkRunning()
		if child := p.sink.byID["subagent:launch"]; child.Status != "running" || child.Subagent.Progress != "Checking tests" {
			t.Fatalf("missing public progress during prompt: %+v", child)
		}
		n := len(p.sink.items)
		time.Sleep(antigravityChildPollInterval)
		p.checkRunning()
		if len(p.sink.items) != n {
			t.Fatal("unchanged progress was republished")
		}

		time.Sleep(300 * time.Millisecond)
		at := time.Now().UTC().Format(time.RFC3339Nano)
		inbox := filepath.Join(f.store.dataDir, "brain", "test-session", ".system_generated", "messages")
		f.writeJSON(filepath.Join(inbox, "report.json"), object{"sender": "child", "timestamp": at, "content": "Full report"})
		time.Sleep(200 * time.Millisecond)
		f.writeJSON(filepath.Join(inbox, "idle.json"), object{"sender": "system", "timestamp": time.Now().UTC().Format(time.RFC3339Nano), "content": "Subagent child has gone idle. Summary", "sourceMetadata": object{"conversationId": "child"}})
		f.kill("child")
		time.Sleep(antigravityChildPollInterval)
		p.checkRunning()
		child := p.sink.byID["subagent:launch"]
		if child.Status != "completed" || child.Text != "Full report" || child.Subagent.Progress != "" || child.Subagent.FinishedAt != at {
			t.Fatalf("lost report or timestamp: %+v %+v", child, child.Subagent)
		}
		p.message("Done.")
		p.endPrompt()
		p.settle()
		p.checkResult(nil)
	})
}

func TestAntigravityDetachedLiveReportDuringParentCommand(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newAntigravityChildFixture(t)
		p := startAntigravityPrompt(t)
		p.runtime.background.childProbe = f.store.watchSubagents("test-session")
		f.declare(1, "launch", "child", "SUBAGENT_STATE_ALIVE")
		p.tool("launch", "other", "Run invoke_subagent", "in_progress")
		p.completeTool("launch")
		p.command("parent", "in_progress", false)
		p.endPrompt()
		p.checkRunning()
		f.report(2, "child", "test-session", "First result")
		time.Sleep(antigravityChildPollInterval)
		p.checkRunning()
		if child := p.sink.byID["subagent:launch"]; child.Status != "completed" || child.Text != "First result" {
			t.Fatalf("parent command blocked report: %+v", child)
		}
		f.sendMessage(3, "child", "Follow up")
		time.Sleep(antigravityChildPollInterval)
		p.checkRunning()
		if child := p.sink.byID["subagent:launch"]; child.Status != "running" || child.Subagent.FinishedAt != "" {
			t.Fatalf("follow-up did not reopen child: %+v", child)
		}
		f.kill("child")
		time.Sleep(antigravityChildPollInterval)
		p.checkRunning()
		if child := p.sink.byID["subagent:launch"]; child.Status != "interrupted" || child.Text != "First result" {
			t.Fatalf("interrupted follow-up lost earlier report: %+v", child)
		}
		p.completeTool("parent")
		p.message("Done.")
		p.settle()
		p.checkResult(nil)
	})
}

func TestAntigravityChildProgressOnlyReadsManagedPlannerResponses(t *testing.T) {
	f := newAntigravityChildFixture(t)
	root, err := os.OpenRoot(f.store.dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	path := func(id string) string {
		return filepath.Join(f.store.dataDir, "brain", id, ".system_generated", "logs", "transcript.jsonl")
	}
	at := time.Now().UTC()
	f.writeJSON(path("child"), object{"source": "MODEL", "type": "PLANNER_RESPONSE", "created_at": at, "content": "Reviewing tests", "thinking": "private"})
	if got := antigravityChildProgress(t.Context(), root, "child", time.Time{}); got != "Reviewing tests" {
		t.Fatalf("planner response = %q", got)
	}
	if got := antigravityChildProgress(t.Context(), root, "child", at.Add(time.Second)); got != "" {
		t.Fatalf("stale activity after follow-up = %q", got)
	}
	if err := os.MkdirAll(filepath.Dir(path("other")), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path("child"), path("other")); err != nil {
		t.Fatal(err)
	}
	if got := antigravityChildProgress(t.Context(), root, "other", time.Time{}); got != "" {
		t.Fatalf("followed transcript symlink: %q", got)
	}
}
