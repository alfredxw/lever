import assert from "node:assert/strict";
import test from "node:test";
import {
  classifyDelegatedRowState,
  filterVisibleDelegatedItems,
  summarizeDelegatedGroup,
} from "../src/features/chat/delegatedTasksModel.ts";

test("classifyDelegatedRowState prioritizes cleared, waiting, running, failed, and unread cleanly", () => {
  assert.equal(
    classifyDelegatedRowState({
      status: "completed",
      lifecycle: "cleared",
      cleared: true,
      unread: true,
      hasPendingRequest: true,
    }),
    "cleared",
  );
  assert.equal(
    classifyDelegatedRowState({
      status: "running",
      hasPendingRequest: true,
    }),
    "waiting",
  );
  assert.equal(
    classifyDelegatedRowState({
      status: "starting",
    }),
    "running",
  );
  assert.equal(
    classifyDelegatedRowState({
      status: "failed",
    }),
    "failed",
  );
  assert.equal(
    classifyDelegatedRowState({
      status: "queued",
    }),
    "queued",
  );
  assert.equal(
    classifyDelegatedRowState({
      status: "completed",
      unread: true,
    }),
    "unread",
  );
  assert.equal(
    classifyDelegatedRowState({
      status: "completed",
      unread: false,
    }),
    "done",
  );
});

test("summarizeDelegatedGroup aggregates running, waiting, failed, cleared, and clearable items", () => {
  const summary = summarizeDelegatedGroup([
    {
      status: "running",
      meta: {
        sessionId: "s-run",
        title: "Running task",
        lifecycle: "running",
      },
    },
    {
      status: "running",
      hasPendingRequest: true,
      meta: {
        sessionId: "s-wait",
        title: "Waiting task",
        lifecycle: "waiting_user",
        hasPendingRequest: true,
      },
    },
    {
      status: "failed",
      meta: {
        sessionId: "s-fail",
        title: "Failed task",
        lifecycle: "failed",
        canClear: true,
        unreadSequence: 5,
      },
    },
    {
      status: "completed",
      meta: {
        sessionId: "s-unread",
        title: "Unread task",
        lifecycle: "unread",
        canClear: true,
        unreadSequence: 8,
      },
    },
    {
      status: "completed",
      meta: {
        sessionId: "s-cleared",
        title: "Cleared task",
        lifecycle: "cleared",
        cleared: true,
        canClear: false,
      },
    },
    {
      // Peer run without embedded topic meta
      status: "running",
    },
  ]);

  assert.equal(summary.total, 6);
  assert.equal(summary.running, 2);
  assert.equal(summary.waiting, 1);
  assert.equal(summary.failed, 1);
  assert.equal(summary.cleared, 1);
  assert.deepEqual(summary.clearable, [
    { sessionId: "s-fail", unreadSequence: 5, title: "Failed task" },
    { sessionId: "s-unread", unreadSequence: 8, title: "Unread task" },
  ]);
});

test("filterVisibleDelegatedItems only hides cleared rows for multi-item groups", () => {
  const single = [{ id: "a", cleared: true }];
  assert.deepEqual(filterVisibleDelegatedItems(single, true), single);

  const multi = [
    { id: "a", cleared: false },
    { id: "b", cleared: true },
    { id: "c", cleared: false },
  ];
  assert.deepEqual(
    filterVisibleDelegatedItems(multi, false).map((item) => item.id),
    ["a", "b", "c"],
  );
  assert.deepEqual(
    filterVisibleDelegatedItems(multi, true).map((item) => item.id),
    ["a", "c"],
  );
});
