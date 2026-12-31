import assert from "node:assert/strict";
import test from "node:test";
import {
  createPersistentMessagePositions,
  isSavedMessagePositionFresh,
  messagePositionKeyForRemovedQuery,
  reconcileVirtualizerLayout,
  resolveVisibleReadCursor,
  timelineChangedWhileHidden,
  type VirtualizerDomSyncTarget,
  type VirtualizerRowElementLike,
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

function createFakeVirtualizer(
  rows: Array<{ key: string; cachedSize: number; domHeight: number; domTop?: number }>,
  options: { paddingStart?: number; paddingEnd?: number; gap?: number; containerHeight?: string } = {},
) {
  const paddingStart = options.paddingStart ?? 32;
  const paddingEnd = options.paddingEnd ?? 150;
  const gap = options.gap ?? 24;
  const elementsCache = new Map<string, VirtualizerRowElementLike & { index: number }>();
  const itemSizeCache = new Map<string, number>();

  const computeMeasurements = () => {
    let cursor = paddingStart;
    return rows.map((row, index) => {
      const size = itemSizeCache.get(row.key) ?? row.cachedSize;
      const start = cursor;
      cursor += size + gap;
      return { index, key: row.key, start, size };
    });
  };

  let measurements = computeMeasurements();
  const nodes = rows.map((row, index) => {
    itemSizeCache.set(row.key, row.cachedSize);
    const node: VirtualizerRowElementLike & { index: number } = {
      index,
      hasAttribute: (name: string) => name === "data-index",
      getBoundingClientRect: () => ({ height: row.domHeight }),
      style: { top: `${row.domTop ?? measurements[index].start}px` },
    };
    elementsCache.set(row.key, node);
    return node;
  });

  const getTotalSize = () => {
    measurements = computeMeasurements();
    const last = measurements.at(-1);
    return last ? last.start + last.size + paddingEnd : paddingStart + paddingEnd;
  };

  const container = {
    children: nodes,
    style: { height: options.containerHeight ?? `${getTotalSize()}px` },
  };

  const resized: Array<{ index: number; size: number }> = [];
  const remeasured: number[] = [];
  const instance: VirtualizerDomSyncTarget<VirtualizerRowElementLike & { index: number }, string> = {
    options: {
      count: rows.length,
      scrollMargin: 0,
      getItemKey: (index) => rows[index].key,
    },
    elementsCache,
    itemSizeCache,
    get measurementsCache() {
      return measurements;
    },
    getVirtualItems: () => measurements,
    indexFromElement: (node) => node.index,
    measureElement: (node) => {
      if (!node) return;
      remeasured.push(node.index);
      elementsCache.set(rows[node.index].key, node);
    },
    resizeItem: (index, size) => {
      resized.push({ index, size });
      itemSizeCache.set(rows[index].key, size);
      measurements = computeMeasurements();
      container.style.height = `${getTotalSize()}px`;
      for (const item of measurements) {
        const el = elementsCache.get(item.key);
        if (el) el.style.top = `${item.start}px`;
      }
    },
    getTotalSize,
  };

  return { container, instance, nodes, resized, remeasured, getTotalSize };
}

test("reconcileVirtualizerLayout heals a tail row that grew past cached size and restores bottom clearance", () => {
  const { container, instance, resized } = createFakeVirtualizer([
    { key: "r1", cachedSize: 400, domHeight: 400 },
    // Tail row grew in place from 240px to 680px while ResizeObserver missed it.
    { key: "r2", cachedSize: 240, domHeight: 680 },
  ]);

  // Before reconciliation, container height is shorter than r2's actual bottom (456 + 680 = 1136).
  assert.equal(container.style.height, "846px");

  const changed = reconcileVirtualizerLayout(container, instance);
  assert.equal(changed, true);
  assert.deepEqual(resized, [{ index: 1, size: 680 }]);
  // Container height now includes r2's full 680px height + 150px floating dock paddingEnd.
  assert.equal(container.style.height, "1286px");

  // Second pass is a clean no-op once heights match.
  assert.equal(reconcileVirtualizerLayout(container, instance), false);
});

test("reconcileVirtualizerLayout repairs stale container height, drifted row top, and missing elementsCache entry", () => {
  const { container, instance, nodes, remeasured } = createFakeVirtualizer(
    [
      { key: "r1", cachedSize: 300, domHeight: 300 },
      { key: "r2", cachedSize: 200, domHeight: 200, domTop: 620 },
    ],
    { containerHeight: "520px" },
  );
  // Drop r2 from elementsCache as if observation was lost.
  instance.elementsCache.delete("r2");

  const changed = reconcileVirtualizerLayout(container, instance);
  assert.equal(changed, true);
  assert.deepEqual(remeasured, [1]);
  assert.equal(container.style.height, "706px");
  assert.equal(nodes[1].style.top, "356px");
});

test("reconcileVirtualizerLayout ignores 0-height hidden rows without corrupting cached sizes", () => {
  const { container, instance, resized } = createFakeVirtualizer([
    { key: "r1", cachedSize: 400, domHeight: 0 },
  ]);

  assert.equal(reconcileVirtualizerLayout(container, instance), false);
  assert.deepEqual(resized, []);
  assert.equal(instance.itemSizeCache.get("r1"), 400);
});

test("reconcileVirtualizerLayout reports every stale row to the virtualizer for scroll anchoring", () => {
  const { container, instance, nodes, resized } = createFakeVirtualizer([
    { key: "r1", cachedSize: 300, domHeight: 300 },
    { key: "r2", cachedSize: 200, domHeight: 420 },
    { key: "r3", cachedSize: 200, domHeight: 510 },
  ]);

  assert.equal(reconcileVirtualizerLayout(container, instance), true);
  assert.deepEqual(resized, [{ index: 1, size: 420 }, { index: 2, size: 510 }]);
  assert.equal(instance.itemSizeCache.get("r2"), 420);
  assert.equal(instance.itemSizeCache.get("r3"), 510);
  assert.equal(nodes[2].style.top, "800px");
  assert.equal(reconcileVirtualizerLayout(container, instance), false);
});
