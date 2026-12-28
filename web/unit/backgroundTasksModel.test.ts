import assert from "node:assert/strict";
import test from "node:test";
import type { Chat, Conversation, Overview, Run } from "../src/api/types.gen.ts";
import { selectWorkbenchOverview } from "../src/components/workbench/workbenchOverview.ts";
import {
  earliestBackgroundStartMs,
  formatBackgroundElapsed,
  getActiveBackgroundTasks,
  hasQuietBackgroundTask,
  isBackgroundWaitingRun,
  quietDurationMinutes,
} from "../src/features/chat/backgroundTasksModel.ts";

function makeRun(partial: Partial<Run> = {}): Run {
  return {
    id: "run-1",
    sessionId: "sess-1",
    chatId: "chat-1",
    agentId: "agent-1",
    sequence: 1,
    input: "Check metrics",
    selection: { provider: "antigravity", model: "", effort: "", fast: false },
    attachments: [],
    handoff: false,
    status: "running",
    items: [],
    createdAt: "2026-12-28T10:00:00Z",
    startedAt: "2026-12-28T10:00:00Z",
    ...partial,
  };
}

test("backgroundTasksModel detects active, quiet, earliest start, and elapsed formats", () => {
  const running = makeRun({
    backgroundTasks: [
      {
        id: "cmd-1",
        kind: "command",
        title: "argos run metrics",
        status: "running",
        startedAt: "2026-12-28T10:02:00Z",
      },
      {
        id: "cmd-2",
        kind: "command",
        title: "argos run redis",
        status: "quiet",
        startedAt: "2026-12-28T10:01:00Z",
        silentSince: "2026-12-28T10:03:00Z",
      },
      {
        id: "cmd-3",
        kind: "command",
        title: "git fetch",
        status: "completed",
        startedAt: "2026-12-28T10:00:10Z",
      },
    ],
  });

  const active = getActiveBackgroundTasks(running);
  assert.deepEqual(
    active.map((t) => t.id),
    ["cmd-1", "cmd-2"],
  );
  assert.equal(isBackgroundWaitingRun(running), true);
  assert.equal(hasQuietBackgroundTask(active), true);
  assert.equal(hasQuietBackgroundTask([active[0]]), false);
  const startMs = earliestBackgroundStartMs(active);
  assert.equal(startMs, Date.parse("2026-12-28T10:01:00Z"));
  assert.equal(
    quietDurationMinutes(active[1].silentSince, Date.parse("2026-12-28T10:09:30Z")),
    6,
  );
  assert.equal(formatBackgroundElapsed(startMs, startMs! + 45_000), "00:45");
  assert.equal(formatBackgroundElapsed(startMs, startMs! + 125_000), "02:05");
  assert.equal(formatBackgroundElapsed(startMs, startMs! + 3_720_000), "1:02:00");

  const finished = makeRun({
    status: "completed",
    backgroundTasks: running.backgroundTasks,
    backgroundOutcome: "completed",
  });
  assert.equal(isBackgroundWaitingRun(finished), false);
});

test("selectWorkbenchOverview projects backgroundWaiting and backgroundQuiet onto run summaries", () => {
  const chat: Chat = {
    id: "chat-1",
    agentId: "agent-1",
    title: "Main",
    createdAt: "2026-12-28T10:00:00Z",
    updatedAt: "2026-12-28T10:01:00Z",
  };
  const conv: Conversation = {
    id: "sess-1",
    chatId: "chat-1",
    agentId: "agent-1",
    kind: "main",
    title: "Main",
    preview: "",
    messageAt: "",
    unreadSequence: 0,
  };
  const overview: Overview = {
    agents: [],
    chats: [chat],
    conversations: [conv],
    runs: [
      makeRun({
        backgroundTasks: [
          {
            id: "cmd-1",
            kind: "command",
            title: "argos run",
            status: "quiet",
            startedAt: "2026-12-28T10:01:00Z",
          },
        ],
      }),
    ],
    requests: [],
    cursor: 1,
  };

  const view = selectWorkbenchOverview(overview);
  assert.equal(view.runs.length, 1);
  assert.equal(view.runs[0].backgroundWaiting, true);
  assert.equal(view.runs[0].backgroundQuiet, true);
});
