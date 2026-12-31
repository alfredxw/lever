import assert from "node:assert/strict";
import test from "node:test";
import { QueryClient } from "@tanstack/react-query";
import type { Event, Overview, Run } from "../src/api/types.gen.ts";
import {
  applyRunProgress,
  mergeRunSnapshot,
  pickFresherRun,
  progressHistory,
  resetProgressRevisions,
  syncOverviewRunItems,
} from "../src/api/runProgress.ts";

test("transient text only extends a matching running item", () => {
  const run = {
    id: "run",
    status: "running",
    items: [{ id: "answer", kind: "text", text: "一🌱", status: "running" }],
  } as Run;
  const event: Event = {
    type: "run-progress",
    sequence: 0,
    runId: "run",
    progress: { id: "answer", kind: "text", base: "一", append: "🌱二" },
  };
  const extended = applyRunProgress(run, event);
  assert.equal(extended.items[0].text, "一🌱二");
  assert.equal(run.items[0].text, "一🌱");
  assert.equal(applyRunProgress(extended, event), extended);
  for (const current of [
    { ...run, status: "completed" },
    { ...run, id: "other" },
    { ...run, items: [] },
    ...[
      { status: "completed" },
      { text: "rewritten" },
      { kind: "reasoning" },
    ].map((patch) => ({ ...run, items: [{ ...run.items[0], ...patch }] })),
  ]) {
    assert.equal(applyRunProgress(current, event), current);
  }
  const history = { pages: [{ runs: [run] }], pageParams: [0] };
  assert.equal(
    progressHistory(history, event)?.pages[0].runs[0].items[0].text,
    "一🌱二",
  );
  assert.equal(
    progressHistory(history, { ...event, runId: "missing" }),
    undefined,
  );
});

test("checkpoint-anchored UTF-16 offset + delta stitches CJK/emoji and waits cleanly on lag", () => {
  // "一🌱" has UTF-16 length 3 (1 + surrogate pair 2).
  const run = {
    id: "run-delta",
    status: "running",
    items: [{ id: "answer", kind: "text", text: "一🌱", status: "running" }],
  } as Run;

  // Frame arriving before durable checkpoint reaches offset=5 must be skipped
  // without advancing latestProgressRev so the same/later rev applies once caught up.
  const aheadEvent: Event = {
    type: "run-progress",
    sequence: 0,
    runId: "run-delta",
    progress: { id: "answer", kind: "text", rev: 10, offset: 5, delta: "后续" },
  };
  assert.equal(applyRunProgress(run, aheadEvent), run);

  // Once local item reaches offset=3, checkpoint-anchored delta applies and
  // subsequent latest-wins deltas at the same offset replace the suffix cleanly.
  const first: Event = {
    type: "run-progress",
    sequence: 0,
    runId: "run-delta",
    progress: { id: "answer", kind: "text", rev: 8, offset: 3, delta: "二" },
  };
  const step1 = applyRunProgress(run, first);
  assert.equal(step1.items[0].text, "一🌱二");

  const second: Event = {
    type: "run-progress",
    sequence: 0,
    runId: "run-delta",
    progress: { id: "answer", kind: "text", rev: 9, offset: 3, delta: "二三" },
  };
  const step2 = applyRunProgress(step1, second);
  assert.equal(step2.items[0].text, "一🌱二三");

  // Now that local length is 5, the previously skipped rev=10 (offset=5) applies!
  const step3 = applyRunProgress(step2, aheadEvent);
  assert.equal(step3.items[0].text, "一🌱二三后续");
});

test("resetProgressRevisions resets per-node revisions after host restart without affecting other nodes", () => {
  resetProgressRevisions();
  const runA = {
    id: "r-restart",
    status: "running",
    items: [{ id: "i1", kind: "text", text: "hi", status: "running" }],
  } as Run;
  const runB = {
    id: "r-restart",
    status: "running",
    items: [{ id: "i1", kind: "text", text: "hi", status: "running" }],
  } as Run;

  const afterA = applyRunProgress(runA, {
    type: "run-progress",
    sequence: 0,
    nodeId: "node-a",
    runId: "r-restart",
    progress: { id: "i1", kind: "text", rev: 50, text: "hi 50" },
  });
  const afterB = applyRunProgress(runB, {
    type: "run-progress",
    sequence: 0,
    nodeId: "node-b",
    runId: "r-restart",
    progress: { id: "i1", kind: "text", rev: 50, text: "hi 50" },
  });
  assert.equal(afterA.items[0].text, "hi 50");
  assert.equal(afterB.items[0].text, "hi 50");

  // Before reset, rev=1 after host restart would be dropped.
  assert.equal(
    applyRunProgress(afterA, {
      type: "run-progress",
      sequence: 0,
      nodeId: "node-a",
      runId: "r-restart",
      progress: { id: "i1", kind: "text", rev: 1, text: "hi 50 restarted" },
    }),
    afterA,
  );

  // Resetting node-a allows rev=1 on node-a while node-b still rejects stale rev=1.
  resetProgressRevisions("node-a");
  const resumedA = applyRunProgress(afterA, {
    type: "run-progress",
    sequence: 0,
    nodeId: "node-a",
    runId: "r-restart",
    progress: { id: "i1", kind: "text", rev: 1, text: "hi 50 restarted" },
  });
  assert.equal(resumedA.items[0].text, "hi 50 restarted");
  assert.equal(
    applyRunProgress(afterB, {
      type: "run-progress",
      sequence: 0,
      nodeId: "node-b",
      runId: "r-restart",
      progress: { id: "i1", kind: "text", rev: 1, text: "hi 50 stale" },
    }),
    afterB,
  );
  resetProgressRevisions();
});

test("late failures cannot stop a newer continuation of the same turn", () => {
  const failed = {
    id: "continued",
    status: "failed",
    unreadSequence: 12,
    items: [{ id: "before", kind: "text", text: "partial", status: "interrupted" }],
    attachments: [],
  } as Run;
  const resumed = {
    ...failed,
    status: "running",
    continued: true,
    continuationCommandId: "resume-1",
    items: [...failed.items, { id: "after", kind: "text", status: "running", text: "more" }],
  } as Run;
  const failedAgain = {
    ...resumed,
    status: "interrupted",
    unreadSequence: 20,
  };
  const resumedAgain = {
    ...failedAgain,
    status: "starting",
    continuationCommandId: "resume-2",
  };
  for (const [older, newer] of [
    [failed, resumed],
    [resumed, failedAgain],
    [failedAgain, resumedAgain],
    [resumed, { ...resumedAgain, status: "failed", unreadSequence: 30 }],
  ]) {
    assert.equal(mergeRunSnapshot(older, newer), newer);
    assert.equal(mergeRunSnapshot(newer, older), newer);
  }
  // Peer overviews omit items. Keep the previous partial text while resuming.
  const live = mergeRunSnapshot({ ...resumed, items: [] }, failed);
  assert.equal(live.status, "running");
  assert.equal(live.items, failed.items);
  const client = new QueryClient();
  client.setQueryData(["overview"], { runs: [resumed] });
  syncOverviewRunItems(client, [failed]);
  assert.deepEqual(client.getQueryData<Overview>(["overview"])?.runs, [resumed]);
  syncOverviewRunItems(client, [failedAgain]);
  assert.deepEqual(client.getQueryData<Overview>(["overview"])?.runs, []);
  client.clear();
});

test("a newer pause supersedes running until that pause is resumed", () => {
  const running = { id: "pausing", status: "running", items: [], attachments: [] } as Run;
  const paused = { ...running, status: "paused", unreadSequence: 31 };
  const resumed = { ...paused, status: "running", continued: true };
  assert.equal(mergeRunSnapshot(paused, running), paused);
  assert.equal(mergeRunSnapshot(running, paused), paused);
  assert.equal(mergeRunSnapshot(resumed, paused), resumed);
  assert.equal(mergeRunSnapshot(paused, resumed), resumed);
});

test("mergeRunSnapshot, pickFresherRun, and syncOverviewRunItems preserve fresher history and monotonic streaming text", () => {
  const staleLive = {
    id: "run-1",
    status: "running",
    items: [{ id: "i1", kind: "text", title: "", text: "Hel", status: "running" }],
    attachments: [],
  } as unknown as Run;
  const freshPage = {
    id: "run-1",
    status: "running",
    items: [
      { id: "i1", kind: "text", title: "", text: "Hello world", status: "running" },
      { id: "i2", kind: "tool", title: "ls", text: "ok", status: "completed" },
    ],
    attachments: [],
  } as unknown as Run;

  // More items & longer text win over stale overview run.
  const merged = pickFresherRun(staleLive, freshPage)!;
  assert.equal(merged.items.length, 2);
  assert.equal(merged.items[0].text, "Hello world");

  // Shorter stale checkpoint never overwrites longer prefix-matching streamed text.
  const liveStreamed = {
    ...staleLive,
    items: [{ id: "i1", kind: "text", title: "", text: "Hello world!!!", status: "running" }],
  } as Run;
  const staleCheckpoint = {
    ...staleLive,
    items: [{ id: "i1", kind: "text", title: "", text: "Hello", status: "running" }],
  } as Run;
  assert.equal(
    mergeRunSnapshot(staleCheckpoint, liveStreamed).items[0].text,
    "Hello world!!!",
  );

  // Terminal status always beats active status.
  const completedPage = {
    ...freshPage,
    status: "completed",
  } as Run;
  assert.equal(pickFresherRun(staleLive, completedPage)?.status, "completed");

  // syncOverviewRunItems updates stale overview run when fresh has more items/longer text
  // and removes runs that already completed in fresh history without clearing isInvalidated.
  const qc = new QueryClient();
  qc.setQueryData<Overview>(["overview"], {
    cursor: 1,
    agents: [],
    projects: [],
    chats: [],
    conversations: [],
    runs: [staleLive, { ...staleLive, id: "run-done" }],
    requests: [],
  } as unknown as Overview);
  void qc.invalidateQueries({ queryKey: ["overview"], refetchType: "none" });
  syncOverviewRunItems(qc, [
    freshPage,
    { ...completedPage, id: "run-done" },
  ]);
  const updated = qc.getQueryData<Overview>(["overview"]);
  assert.equal(updated?.runs.length, 1);
  assert.equal(updated?.runs[0].id, "run-1");
  assert.equal(updated?.runs[0].items.length, 2);
  assert.equal(updated?.runs[0].items[0].text, "Hello world");
  assert.equal(qc.getQueryState(["overview"])?.isInvalidated, true);
  qc.clear();
});
