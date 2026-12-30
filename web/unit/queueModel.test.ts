import assert from "node:assert/strict";
import test from "node:test";
import type { Run } from "../src/api/types.gen.ts";
import { optimisticRunId } from "../src/api/sendCache.ts";
import {
  isLongQueuedMessage,
  isPendingSteerForActiveRun,
  partitionSessionQueuedRuns,
  queuedSummaryText,
  withPendingSteers,
} from "../src/features/chat/queueModel.ts";

function makeRun(overrides: Partial<Run> = {}): Run {
  return {
    id: "run-1",
    sessionId: "sess-1",
    chatId: "chat-1",
    agentId: "agent-1",
    sequence: 1,
    input: "hello",
    selection: { provider: "codex", model: "gpt-test" },
    attachments: [],
    operation: "main",
    handoff: false,
    status: "queued",
    items: [],
    createdAt: "2026-12-29T00:00:00Z",
    ...overrides,
  };
}

test("partitionSessionQueuedRuns routes active-turn steers out of queuedRuns", () => {
  const activeRun = makeRun({
    id: "run-active",
    status: "running",
    canSteer: true,
    sequence: 1,
  });
  const pendingSteer = makeRun({
    id: "run-steer",
    status: "queued",
    steerRunId: "run-active",
    input: "redirect now",
    sequence: 2,
  });
  const normalQueued = makeRun({
    id: "run-q1",
    status: "queued",
    input: "wait for next turn",
    sequence: 3,
  });
  const rejectedSteer = makeRun({
    id: "run-q2",
    status: "queued",
    steerRunId: undefined,
    input: "fell back to queue",
    sequence: 4,
  });

  const { queuedRuns, pendingSteerRuns } = partitionSessionQueuedRuns(
    [activeRun, pendingSteer, normalQueued, rejectedSteer],
    "sess-1",
    activeRun,
  );

  assert.deepEqual(
    queuedRuns.map((r) => r.id),
    ["run-q1", "run-q2"],
  );
  assert.deepEqual(
    pendingSteerRuns.map((r) => r.id),
    ["run-steer"],
  );
});

test("partitionSessionQueuedRuns deduplicates optimistic steer once server run arrives", () => {
  const activeRun = makeRun({
    id: "run-active",
    status: "running",
    canSteer: true,
  });
  const optimistic = makeRun({
    id: optimisticRunId("cmd-1"),
    commandId: "cmd-1",
    status: "queued",
    steerRunId: "run-active",
    input: "steer text",
    sequence: 2,
  });
  const confirmed = makeRun({
    id: "run-real",
    commandId: "cmd-1",
    status: "queued",
    steerRunId: "run-active",
    input: "steer text",
    sequence: 2,
  });

  const { queuedRuns, pendingSteerRuns } = partitionSessionQueuedRuns(
    [optimistic, confirmed],
    "sess-1",
    activeRun,
  );
  assert.equal(queuedRuns.length, 0);
  assert.deepEqual(
    pendingSteerRuns.map((r) => r.id),
    ["run-real"],
  );
});

test("pending steer falls back to queue when activeRun has ended", () => {
  const completedRun = makeRun({ id: "run-active", status: "completed" });
  const staleSteer = makeRun({
    id: "run-steer",
    status: "queued",
    steerRunId: "run-active",
  });
  assert.equal(isPendingSteerForActiveRun(staleSteer, completedRun), false);
  const { queuedRuns, pendingSteerRuns } = partitionSessionQueuedRuns(
    [staleSteer],
    "sess-1",
    completedRun,
  );
  assert.deepEqual(
    queuedRuns.map((r) => r.id),
    ["run-steer"],
  );
  assert.equal(pendingSteerRuns.length, 0);
});

test("withPendingSteers projects pending/running inline user items and deduplicates claimed items", () => {
  const activeReady = makeRun({
    id: "run-active",
    status: "running",
    canSteer: true,
    items: [
      { id: "t1", kind: "text", title: "", status: "running", text: "working..." },
      {
        id: "run-claimed",
        kind: "user",
        title: "",
        status: "running",
        text: "already claimed",
        message: {
          id: "run-claimed",
          input: "already claimed",
          attachments: [],
          createdAt: "2026-12-29T00:00:00Z",
        },
      },
    ],
  });
  const claimed = makeRun({
    id: "run-claimed",
    steerRunId: "run-active",
    input: "already claimed",
  });
  const unclaimed = makeRun({
    id: "run-fresh",
    steerRunId: "run-active",
    input: "fresh steer",
  });

  const projected = withPendingSteers(activeReady, [claimed, unclaimed]);
  assert.equal(projected.items.length, 3);
  assert.equal(projected.items[2].id, "run-fresh");
  assert.equal(projected.items[2].kind, "user");
  assert.equal(projected.items[2].status, "running");
  assert.equal(projected.items[2].message?.input, "fresh steer");

  // Startup steerPending (e.g. Antigravity before handshake) uses status "pending".
  const startupActive = makeRun({
    id: "run-agy",
    status: "starting",
    canSteer: false,
    steerPending: true,
    items: [],
  });
  const startupSteer = makeRun({
    id: "run-agy-steer",
    steerRunId: "run-agy",
    input: "follow before ready",
  });
  const projectedStartup = withPendingSteers(startupActive, [startupSteer]);
  assert.equal(projectedStartup.items.length, 1);
  assert.equal(projectedStartup.items[0].status, "pending");

  // Unchanged reference when no unclaimed steers apply.
  assert.equal(withPendingSteers(activeReady, [claimed]), activeReady);
});

test("in-flight steering run stays in pendingSteerRuns while active and never leaks into queuedRuns", () => {
  const activeRun = makeRun({
    id: "run-active",
    status: "running",
    canSteer: true,
    sequence: 1,
  });
  const steeringRun = makeRun({
    id: "run-steering",
    status: "steering",
    steerRunId: "run-active",
    input: "mid-handoff steer",
    sequence: 2,
  });
  assert.equal(isPendingSteerForActiveRun(steeringRun, activeRun), true);
  const whileActive = partitionSessionQueuedRuns(
    [activeRun, steeringRun],
    "sess-1",
    activeRun,
  );
  assert.equal(whileActive.queuedRuns.length, 0);
  assert.deepEqual(
    whileActive.pendingSteerRuns.map((r) => r.id),
    ["run-steering"],
  );

  // If activeRun has already completed, a steering run must NOT leak into queuedRuns.
  const completed = makeRun({ id: "run-active", status: "completed" });
  const afterComplete = partitionSessionQueuedRuns(
    [steeringRun],
    "sess-1",
    completed,
  );
  assert.equal(afterComplete.queuedRuns.length, 0);
  assert.equal(afterComplete.pendingSteerRuns.length, 0);
});

test("partitionSessionQueuedRuns deduplicates optimistic steer against remote hub-hashed server run", () => {
  const activeRun = makeRun({
    id: "run-active",
    status: "running",
    canSteer: true,
  });
  const optimistic = makeRun({
    id: optimisticRunId("client-uuid-steer"),
    commandId: "client-uuid-steer",
    status: "queued",
    steerRunId: "run-active",
    input: "remote steer text",
    sequence: 2,
  });
  const remoteConfirmed = makeRun({
    id: "run-remote-steer",
    commandId: "hub:abcdef123456",
    status: "queued",
    steerRunId: "run-active",
    input: "remote steer text",
    sequence: 50,
  });

  const { queuedRuns, pendingSteerRuns } = partitionSessionQueuedRuns(
    [optimistic, remoteConfirmed],
    "sess-1",
    activeRun,
  );
  assert.equal(queuedRuns.length, 0);
  assert.deepEqual(
    pendingSteerRuns.map((r) => r.id),
    ["run-remote-steer"],
  );
});

test("queuedSummaryText and isLongQueuedMessage classify short vs multi-line prompts", () => {
  assert.equal(isLongQueuedMessage("简短补充一句"), false);
  assert.equal(isLongQueuedMessage("line 1\nline 2"), true);
  assert.equal(isLongQueuedMessage("a".repeat(101)), true);
  assert.equal(
    queuedSummaryText("  【二、排查流程】\n\n  1. 群消息处理  \n  2. 私聊处理 "),
    "【二、排查流程】 1. 群消息处理 2. 私聊处理",
  );
});
