import assert from "node:assert/strict";
import test from "node:test";
import {
  createPersistentMessagePositions,
  isSavedMessagePositionFresh,
  messagePositionKeyForRemovedQuery,
  resolveVisibleReadCursor,
  timelineChangedWhileHidden,
} from "../src/components/ui/messageScrollerState.ts";

test("isSavedMessagePositionFresh keeps valid reading positions and drops stale ones", () => {
  assert.equal(
    isSavedMessagePositionFresh(undefined, { activitySequence: 100, tailKey: "r1" }),
    false,
  );

  // Unchanged conversation preserves reading position.
  assert.equal(
    isSavedMessagePositionFresh(
      { activitySequence: 100, tailKey: "r2" },
      { activitySequence: 100, tailKey: "r2" },
    ),
    true,
  );

  // New completed task (even on the same tailKey, e.g. running -> completed) invalidates
  // the saved position so syncing read from mobile opens at the new result instead of old history.
  assert.equal(
    isSavedMessagePositionFresh(
      { activitySequence: 100, tailKey: "r2" },
      { activitySequence: 200, tailKey: "r2" },
    ),
    false,
  );

  // Appending a newer run while away invalidates non-anchored saved positions.
  assert.equal(
    isSavedMessagePositionFresh(
      { activitySequence: 100, tailKey: "r2" },
      { activitySequence: 100, tailKey: "r3" },
    ),
    false,
  );

  // Anchored older history window stays valid while no new completion arrived,
  // and invalidates once newer activity completes.
  assert.equal(
    isSavedMessagePositionFresh(
      { anchor: "r1", activitySequence: 100, tailKey: "r2" },
      { activitySequence: 100, tailKey: "r3" },
    ),
    true,
  );
  assert.equal(
    isSavedMessagePositionFresh(
      { anchor: "r1", activitySequence: 100, tailKey: "r2" },
      { activitySequence: 200, tailKey: "r3" },
    ),
    false,
  );

  // Hidden panels passing fallback activitySequence=0 do not falsely drop saved positions.
  assert.equal(
    isSavedMessagePositionFresh(
      { activitySequence: 100, tailKey: "r2" },
      { activitySequence: 0, tailKey: "r2" },
    ),
    true,
  );
});

test("timelineChangedWhileHidden detects item, activity, and tail content changes", () => {
  const base = {
    itemsSig: "5:r1:r5",
    activitySequence: 100,
    tailContentSig: "r5:running::1:running:20",
  };

  assert.equal(timelineChangedWhileHidden(base, { ...base }), false);
  assert.equal(
    timelineChangedWhileHidden(base, { ...base, itemsSig: "6:r1:r6" }),
    true,
  );
  assert.equal(
    timelineChangedWhileHidden(base, { ...base, activitySequence: 200 }),
    true,
  );
  assert.equal(
    timelineChangedWhileHidden(base, {
      ...base,
      tailContentSig: "r5:completed:2026-12-08T12:00:00Z:2:completed:1800",
    }),
    true,
  );
});

test("resolveVisibleReadCursor acknowledges live SSE completions without jumping ahead of unfetched turns", () => {
  assert.equal(
    resolveVisibleReadCursor({
      pageCursor: undefined,
      conversationUnreadSequence: 200,
      latestRun: { status: "completed" },
    }),
    undefined,
  );

  // Live SSE updated the latest run to completed (without unreadSequence yet)
  // while page.cursor has not refetched yet -> acknowledge immediately.
  assert.equal(
    resolveVisibleReadCursor({
      pageCursor: 100,
      conversationUnreadSequence: 200,
      latestRun: { status: "completed", unreadSequence: 0 },
    }),
    200,
  );

  // Stale cache whose latestRun is an older turn that already carries its own
  // unreadSequence -> wait for the refetch containing the newer run.
  assert.equal(
    resolveVisibleReadCursor({
      pageCursor: 100,
      conversationUnreadSequence: 200,
      latestRun: { status: "completed", unreadSequence: 100 },
    }),
    100,
  );

  // Active running turn does not prematurely mark unreadSequence read.
  assert.equal(
    resolveVisibleReadCursor({
      pageCursor: 100,
      conversationUnreadSequence: 200,
      latestRun: { status: "running" },
    }),
    100,
  );
});

test("messagePositionKeyForRemovedQuery evicts both Chat and Topic run queries", () => {
  assert.equal(messagePositionKeyForRemovedQuery(["chat", "c1"]), "c1");
  assert.equal(
    messagePositionKeyForRemovedQuery(["session", "s1", "runs", 12]),
    "topic:s1",
  );
  assert.equal(
    messagePositionKeyForRemovedQuery(["session", "s1", "info"]),
    undefined,
  );
  assert.equal(
    messagePositionKeyForRemovedQuery(["chat", "c1", "around", "r1"]),
    undefined,
  );
});

test("createPersistentMessagePositions persists unfinished positions and deletes when finished", () => {
  const backing = new Map<string, string>();
  const storage = {
    getItem: (k: string) => backing.get(k) ?? null,
    setItem: (k: string, v: string) => {
      backing.set(k, v);
    },
  };

  const pos1 = createPersistentMessagePositions("lever:test-pos", storage);
  pos1.set("topic:s1", {
    item: { key: "r2", index: 1, start: 260, end: 520, size: 260, lane: 0 },
    offset: 80,
    tailKey: "r4",
    activitySequence: 42,
  });

  // Reloading creates a new Map hydrated from storage with the exact saved offset.
  const pos2 = createPersistentMessagePositions("lever:test-pos", storage);
  const restored = pos2.get("topic:s1");
  assert.equal(restored?.item.key, "r2");
  assert.equal(restored?.offset, 80);
  assert.equal(restored?.activitySequence, 42);

  // Scrolling to bottom deletes from both memory and persisted storage.
  pos2.delete("topic:s1");
  const pos3 = createPersistentMessagePositions("lever:test-pos", storage);
  assert.equal(pos3.get("topic:s1"), undefined);
});
