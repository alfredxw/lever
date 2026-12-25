import assert from "node:assert/strict";
import test from "node:test";
import type {
  Agent,
  ChatDelegations,
  Conversation,
  Overview,
  Request,
  Run,
} from "../src/api/types.gen.ts";
import {
  PAD_READ_GRACE_MS,
  PAD_READ_WARNING_MS,
  PAD_UNREAD_TTL_MS,
  arrangeMasterPad,
  collectMasterPadReadBatch,
  isMasterPadCardOpen,
  nextPadPhaseChangeAt,
  reconcileMasterPadOpenOnRowsChange,
  selectMasterPadItems,
  summarizeMasterSidebar,
  toggleMasterPadOpen,
  type PadTaskItem,
} from "../src/features/inbox/masterTasksPadModel.ts";

function makeTopic(overrides: Partial<Conversation> = {}): Conversation {
  return {
    id: "topic-1",
    chatId: "master-chat",
    agentId: "master-agent",
    kind: "topic",
    title: "Topic",
    preview: "",
    messageAt: "2026-12-18T12:00:00Z",
    unreadSequence: 10,
    readSequence: 10,
    ...overrides,
  };
}

function makeRun(overrides: Partial<Run> = {}): Run {
  return {
    id: "run-1",
    chatId: "master-chat",
    sessionId: "topic-1",
    agentId: "master-agent",
    status: "running",
    input: "",
    createdAt: "2026-12-18T12:00:00Z",
    ...overrides,
  } as Run;
}

function makeRequest(overrides: Partial<Request> = {}): Request {
  return {
    id: "req-1",
    runId: "run-1",
    chatId: "master-chat",
    sessionId: "topic-1",
    kind: "approval",
    title: "Approve tool",
    detail: "",
    questions: [],
    status: "pending",
    ...overrides,
  };
}

function makeOverview(
  overrides: Partial<
    Pick<Overview, "agents" | "conversations" | "runs" | "requests">
  > = {},
): Pick<Overview, "agents" | "conversations" | "runs" | "requests"> {
  return {
    agents: [
      { id: "master-agent", name: "Lever" } as Agent,
      { id: "worker-agent", name: "Backend" } as Agent,
    ],
    conversations: [],
    runs: [],
    requests: [],
    ...overrides,
  };
}

test("finished topics never appear in active list even when unread, pinned, cleared without clearedAt, or unreadSequence=0", () => {
  const overview = makeOverview({
    conversations: [
      makeTopic({
        id: "t-unread",
        title: "Finished unread topic",
        unreadSequence: 50,
        readSequence: 10,
        finishedAt: "2026-12-18T10:00:00Z",
      }),
      makeTopic({
        id: "t-pinned",
        title: "Finished pinned topic",
        pinnedAt: 1700000000000,
        finishedAt: "2026-12-18T11:00:00Z",
      }),
      makeTopic({
        id: "t-zero-seq",
        title: "Zero unreadSequence topic",
        unreadSequence: 0,
        readSequence: 0,
      }),
      makeTopic({
        id: "t-legacy-cleared",
        title: "Cleared without clearedAt",
        unreadSequence: 20,
        readSequence: 0,
        clearedSequence: 20,
      }),
      makeTopic({
        id: "t-bg-empty",
        title: "Background placeholder",
        backgroundOnly: true,
        unreadSequence: 0,
      }),
    ],
  });

  const res = selectMasterPadItems({
    masterChatId: "master-chat",
    overview,
    pendingItems: [],
  });

  assert.equal(res.activeItems.length, 0);
  assert.equal(res.waitingCount, 0);
  assert.deepEqual(
    res.doneItems.map((i) => i.sessionId),
    ["t-zero-seq", "t-legacy-cleared", "t-pinned", "t-unread"],
  );
});

test("active topics and delegations respect strict execution priority and multi-run merge", () => {
  const overview = makeOverview({
    conversations: [
      makeTopic({
        id: "t-waiting",
        title: "Needs approval topic",
        messageAt: "2026-12-18T11:00:00Z",
      }),
      makeTopic({
        id: "t-running",
        title: "Running topic",
        messageAt: "2026-12-18T12:00:00Z",
      }),
      makeTopic({
        id: "t-queued",
        title: "Queued topic",
        messageAt: "2026-12-18T11:30:00Z",
      }),
      makeTopic({
        id: "t-done",
        title: "Completed topic",
        unreadSequence: 99,
        readSequence: 0,
        finishedAt: "2026-12-18T12:05:00Z",
      }),
    ],
    runs: [
      // Waiting run followed by a later queued run on the SAME session:
      // waiting_user MUST NOT be overwritten by queued!
      makeRun({
        id: "r-wait",
        sessionId: "t-waiting",
        status: "waiting_user",
      }),
      makeRun({
        id: "r-wait-queued",
        sessionId: "t-waiting",
        status: "queued",
      }),
      makeRun({
        id: "r-run",
        sessionId: "t-running",
        status: "running",
      }),
      makeRun({
        id: "r-queue",
        sessionId: "t-queued",
        status: "queued",
      }),
    ],
    requests: [
      makeRequest({
        id: "req-approve",
        runId: "r-wait",
        sessionId: "t-waiting",
        kind: "approval",
      }),
    ],
  });

  const delegations: ChatDelegations = {
    outgoing: {
      "parent-run": [
        {
          delegationId: "d-done",
          runId: "dr-1",
          agentId: "worker-agent",
          agentName: "Backend",
          chatId: "worker-chat",
          sessionId: "worker-s1",
          title: "Completed delegation",
          status: "completed",
        },
        {
          delegationId: "d-run",
          runId: "dr-2",
          agentId: "worker-agent",
          agentName: "Backend",
          chatId: "worker-chat",
          sessionId: "worker-s2",
          title: "Active delegation",
          status: "running",
        },
      ],
    },
  };

  const res = selectMasterPadItems({
    masterChatId: "master-chat",
    overview,
    delegations,
    pendingItems: [],
  });

  assert.equal(res.waitingCount, 1);
  assert.deepEqual(
    res.activeItems.map((i) => ({
      id: i.id,
      status: i.status,
      detail: i.detailStatus,
    })),
    [
      { id: "topic:t-waiting", status: "waiting", detail: "approval" },
      { id: "topic:t-running", status: "running", detail: "running" },
      { id: "topic:t-queued", status: "running", detail: "queued" },
      { id: "deleg:d-run", status: "running", detail: "running" },
    ],
  );
  assert.equal(res.activeItems[0].directApprovalRequest?.id, "req-approve");
  assert.deepEqual(
    res.doneItems.map((i) => i.id),
    ["topic:t-done", "deleg:d-done"],
  );
});

test("same-chat background work counts once, including pending requests and completion", () => {
  const child = {
    chatId: "master-chat",
    agentId: "master-agent",
    sessionId: "topic-1",
    delegationId: "topic-1",
    topic: true,
    runId: "run-1",
    title: "Topic",
    status: "running",
  };
  const select = (overview: ReturnType<typeof makeOverview>) =>
    selectMasterPadItems({
      masterChatId: child.chatId,
      overview,
      pendingItems: [],
      delegations: {
        outgoing: {
          parent: [
            child,
            {
              ...child,
              deviceId: "remote",
              remoteRowId: "remote-row",
              delegationId: undefined,
            },
          ],
        },
      },
    });
  const conversations = [makeTopic(), makeTopic({ id: "same-title" })];
  const pending = select(
    makeOverview({
      conversations,
      runs: [makeRun()],
      requests: [makeRequest()],
    }),
  );
  assert.equal(pending.waitingCount, 1);
  assert.deepEqual(
    pending.activeItems.map((item) => item.id),
    ["topic:topic-1", "deleg:remote-row"],
  );
  assert.equal(pending.activeItems[0].directApprovalRequest?.id, "req-1");
  assert.equal(pending.doneItems.length, 1);
  child.status = "completed";
  const done = select(makeOverview({ conversations }));
  assert.equal(done.activeItems.length, 0);
  assert.equal(done.doneItems.length, 3);
  assert.equal(select(makeOverview()).doneItems.length, 2);
});

test("done items carry finish time and unread state from local read cursors", () => {
  const overview = makeOverview({
    conversations: [
      makeTopic({
        id: "t-new",
        unreadSequence: 12,
        readSequence: 10,
        finishedAt: "2026-12-18T10:00:00Z",
      }),
      makeTopic({
        id: "t-local-read",
        unreadSequence: 12,
        readSequence: 10,
        finishedAt: "2026-12-18T09:00:00Z",
      }),
    ],
  });
  const res = selectMasterPadItems({
    masterChatId: "master-chat",
    overview,
    pendingItems: [],
    readCursors: { "t-local-read": 12 },
  });
  const byId = new Map(res.doneItems.map((i) => [i.sessionId, i]));
  assert.equal(byId.get("t-new")?.unread, true);
  assert.equal(byId.get("t-new")?.doneAt, Date.parse("2026-12-18T10:00:00Z"));
  assert.equal(byId.get("t-local-read")?.unread, false);
});

test("receipt-acknowledged topics and remote delegations clear unread and keep grace period from readAt", () => {
  const now = Date.parse("2026-12-20T12:00:00Z");
  const topicDoneAt = "2026-12-20T11:40:00Z";
  const recentReadAt = now - 60_000;
  const oldReadAt = now - 2 * PAD_READ_GRACE_MS;

  const overview = makeOverview({
    conversations: [
      makeTopic({
        id: "t-receipted-recent",
        unreadSequence: 20,
        readSequence: 20,
        readAt: recentReadAt,
        finishedAt: topicDoneAt,
      }),
      makeTopic({
        id: "t-receipted-old",
        unreadSequence: 20,
        readSequence: 20,
        readAt: oldReadAt,
        finishedAt: topicDoneAt,
      }),
      makeTopic({
        id: "t-manual-unread",
        unreadSequence: 20,
        readSequence: 20,
        manualUnreadSequence: 20,
        readAt: recentReadAt,
        finishedAt: topicDoneAt,
      }),
    ],
  });

  const delegations: ChatDelegations = {
    outgoing: {
      "parent-run": [
        {
          delegationId: "remote-unreceipted",
          remoteRowId: "rr-1",
          deviceId: "dev-2",
          deviceName: "Mac Studio",
          runId: "r-rem-1",
          agentId: "gpu",
          agentName: "GPU",
          chatId: "c-rem-1",
          sessionId: "s-rem-1",
          title: "Unreceipted remote",
          status: "completed",
        },
        {
          delegationId: "remote-receipted-recent",
          remoteRowId: "rr-2",
          deviceId: "dev-2",
          deviceName: "Mac Studio",
          runId: "r-rem-2",
          agentId: "gpu",
          agentName: "GPU",
          chatId: "c-rem-2",
          sessionId: "s-rem-2",
          title: "Recent receipted remote",
          status: "completed",
          receiptCompletedAt: new Date(recentReadAt).toISOString(),
        },
        {
          delegationId: "remote-receipted-old",
          remoteRowId: "rr-3",
          deviceId: "dev-2",
          deviceName: "Mac Studio",
          runId: "r-rem-3",
          agentId: "gpu",
          agentName: "GPU",
          chatId: "c-rem-3",
          sessionId: "s-rem-3",
          title: "Old receipted remote",
          status: "completed",
          receiptCompletedAt: new Date(oldReadAt).toISOString(),
        },
      ],
    },
  };

  const selected = selectMasterPadItems({
    masterChatId: "master-chat",
    overview,
    delegations,
    pendingItems: [],
  });

  const bySession = new Map(selected.doneItems.map((i) => [i.sessionId, i]));
  assert.equal(bySession.get("t-receipted-recent")?.unread, false);
  assert.equal(bySession.get("t-receipted-recent")?.readAt, recentReadAt);
  assert.equal(bySession.get("t-manual-unread")?.unread, true);
  assert.equal(bySession.get("s-rem-1")?.unread, true);
  assert.equal(bySession.get("s-rem-2")?.unread, false);
  assert.equal(bySession.get("s-rem-2")?.readAt, recentReadAt);
  assert.equal(bySession.get("s-rem-3")?.unread, false);

  const arranged = arrangeMasterPad({
    activeItems: selected.activeItems,
    doneItems: selected.doneItems,
    nowMs: now,
    touched: {},
  });

  assert.deepEqual(
    arranged.visible.map((row) => [row.item.sessionId, row.phase]),
    [
      ["s-rem-2", "read"],
      ["t-receipted-recent", "read"],
      ["t-manual-unread", "unread"],
      ["s-rem-1", "unread"],
    ],
  );
  assert.deepEqual(
    arranged.cleared.map((row) => row.item.sessionId),
    ["t-receipted-old", "s-rem-3"],
  );
});

function padItem(overrides: Partial<PadTaskItem>): PadTaskItem {
  return {
    id: "topic:x",
    kind: "topic",
    title: "x",
    status: "done",
    detailStatus: "done",
    sortTime: 0,
    doneAt: 0,
    unread: false,
    chatId: "master-chat",
    sessionId: "x",
    agentId: "master-agent",
    ...overrides,
  };
}

test("pad keeps live, open and unviewed results and tidies viewed ones after a grace period", () => {
  const now = Date.parse("2026-12-20T12:00:00Z");
  const live = padItem({ id: "topic:live", sessionId: "live", status: "running", detailStatus: "running" });
  const unread = padItem({ id: "topic:unread", sessionId: "unread", unread: true, doneAt: now - 60_000 });
  const staleUnread = padItem({ id: "topic:stale", sessionId: "stale", unread: true, doneAt: now - PAD_UNREAD_TTL_MS - 1 });
  const open = padItem({ id: "topic:open", sessionId: "open", doneAt: now - 5 * PAD_READ_GRACE_MS });
  const fresh = padItem({ id: "topic:fresh", sessionId: "fresh", doneAt: now - 60_000 });
  const fading = padItem({ id: "topic:fading", sessionId: "fading", doneAt: now - PAD_READ_GRACE_MS + 60_000 });
  const touchedLater = padItem({ id: "topic:touched", sessionId: "touched", doneAt: now - 2 * PAD_READ_GRACE_MS });
  const old = padItem({ id: "topic:old", sessionId: "old", doneAt: now - 2 * PAD_READ_GRACE_MS });
  const remoteOpened = padItem({ id: "deleg:remote", sessionId: "remote", kind: "delegation", unread: true, doneAt: now - 2 * PAD_READ_GRACE_MS });

  const { visible, cleared } = arrangeMasterPad({
    activeItems: [live],
    doneItems: [unread, staleUnread, open, fresh, fading, touchedLater, old, remoteOpened],
    nowMs: now,
    openSessionId: "open",
    touched: {
      "topic:touched": now - 60_000,
      "deleg:remote": now - PAD_READ_GRACE_MS - 1,
    },
  });

  assert.deepEqual(
    visible.map((row) => [row.item.sessionId, row.phase]),
    [
      ["live", "live"],
      ["unread", "unread"],
      ["open", "open"],
      ["fresh", "read"],
      ["fading", "warning"],
      ["touched", "read"],
    ],
  );
  assert.deepEqual(
    cleared.map((row) => row.item.sessionId),
    ["stale", "remote", "old"],
  );
});

test("next pad phase change points at the closest warning or tidy moment", () => {
  const now = 1_000_000_000;
  const rows = arrangeMasterPad({
    activeItems: [],
    doneItems: [
      padItem({ id: "topic:a", sessionId: "a", doneAt: now - 60_000 }),
      padItem({ id: "topic:b", sessionId: "b", doneAt: now - PAD_READ_GRACE_MS + 30_000 }),
    ],
    nowMs: now,
    touched: {},
  }).visible;
  assert.equal(nextPadPhaseChangeAt(rows, now), now + 30_000);
  assert.ok(
    nextPadPhaseChangeAt(rows.slice(0, 1), now)! ===
      now - 60_000 + PAD_READ_GRACE_MS - PAD_READ_WARNING_MS,
  );
});

test("empty pad stays collapsed by default, toggles transiently, and preserves populated preference", () => {
  const initial = { storedExpanded: true, emptyExpanded: false };
  // 0 rows: floating card stays collapsed even though populated default is expanded.
  assert.equal(isMasterPadCardOpen(initial, false), false);
  assert.equal(isMasterPadCardOpen(initial, true), true);

  // Opening and closing while empty does not overwrite storedExpanded.
  const openedEmpty = toggleMasterPadOpen(initial, false);
  assert.equal(openedEmpty.persistExpanded, undefined);
  assert.equal(isMasterPadCardOpen(openedEmpty.next, false), true);

  const closedEmpty = toggleMasterPadOpen(openedEmpty.next, false);
  assert.equal(closedEmpty.persistExpanded, undefined);
  assert.equal(closedEmpty.next.storedExpanded, true);
  assert.equal(isMasterPadCardOpen(closedEmpty.next, false), false);

  // When tasks later arrive, the card auto-expands as before.
  const rowsArrived = reconcileMasterPadOpenOnRowsChange(
    closedEmpty.next,
    false,
    true,
  );
  assert.equal(isMasterPadCardOpen(rowsArrived.next, true), true);

  // When the last row tidies away, the card folds cleanly without losing storedExpanded.
  const allTidied = reconcileMasterPadOpenOnRowsChange(
    rowsArrived.next,
    true,
    false,
  );
  assert.equal(allTidied.next.storedExpanded, true);
  assert.equal(isMasterPadCardOpen(allTidied.next, false), false);

  // If the user previously collapsed populated pad, then manually opened empty
  // pad to check cleared history and a new task arrives, keep the card open seamlessly.
  const collapsedPopulated = toggleMasterPadOpen(initial, true);
  assert.equal(collapsedPopulated.persistExpanded, false);
  assert.equal(isMasterPadCardOpen(collapsedPopulated.next, true), false);

  const peekEmpty = toggleMasterPadOpen(collapsedPopulated.next, false);
  assert.equal(isMasterPadCardOpen(peekEmpty.next, false), true);
  const arrivesWhilePeeking = reconcileMasterPadOpenOnRowsChange(
    peekEmpty.next,
    false,
    true,
  );
  assert.equal(arrivesWhilePeeking.persistExpanded, true);
  assert.equal(arrivesWhilePeeking.next.emptyExpanded, false);
  assert.equal(isMasterPadCardOpen(arrivesWhilePeeking.next, true), true);
});

test("summarizeMasterSidebar separates active topics, subagents, unread results, and caps unique avatar leads", () => {
  const overview = makeOverview({
    agents: [
      { id: "master-agent", name: "Master" } as Agent,
      { id: "codex", name: "Codex" } as Agent,
      { id: "frontend", name: "Frontend" } as Agent,
    ],
    conversations: [
      makeTopic({ id: "t-run", title: "Active topic" }),
      makeTopic({
        id: "t-done-unread",
        title: "Unread done topic",
        unreadSequence: 12,
        readSequence: 5,
        finishedAt: "2026-12-18T12:10:00Z",
      }),
      makeTopic({
        id: "t-done-read",
        title: "Read done topic",
        unreadSequence: 5,
        readSequence: 5,
        finishedAt: "2026-12-18T12:00:00Z",
      }),
    ],
    runs: [makeRun({ id: "r-topic", sessionId: "t-run", status: "running" })],
    requests: [
      makeRequest({
        id: "req-d1",
        runId: "r-d1",
        sessionId: "s-d1",
        kind: "approval",
      }),
    ],
  });

  const delegations: ChatDelegations = {
    outgoing: {
      "parent-1": [
        {
          delegationId: "d-1",
          runId: "r-d1",
          chatId: "c-codex",
          sessionId: "s-d1",
          agentId: "codex",
          title: "Run migration",
          status: "waiting_user",
        },
        {
          delegationId: "d-2",
          runId: "r-d2",
          chatId: "c-codex-2",
          sessionId: "s-d2",
          agentId: "codex",
          title: "Second Codex run",
          status: "running",
        },
        {
          delegationId: "d-3",
          runId: "r-d3",
          chatId: "c-sub",
          sessionId: "s-d3",
          agentId: "master-agent",
          subagent: true,
          model: "claude-sonnet",
          title: "Managed subagent",
          status: "running",
        },
      ],
    },
  };

  const { activeItems, doneItems } = selectMasterPadItems({
    masterChatId: "master-chat",
    overview,
    delegations,
    pendingItems: [],
  });

  // Managed subagent should not bind Master's own Agent avatar object.
  const subagentItem = activeItems.find((i) => i.id === "deleg:d-3");
  assert.equal(subagentItem?.subagent, true);
  assert.equal(subagentItem?.agent, undefined);
  assert.equal(subagentItem?.agentName, "claude-sonnet");

  const summary = summarizeMasterSidebar(activeItems, doneItems);
  assert.equal(summary.activeTopics.length, 1);
  assert.equal(summary.activeDelegations.length, 3);
  assert.equal(summary.waitingItems.length, 1);
  assert.equal(summary.unreadDoneItems.length, 1);
  assert.equal(summary.visibleItems.length, 5);
  assert.equal(summary.topicVisibleCount, 2);
  assert.equal(summary.delegationVisibleCount, 3);
  assert.equal(summary.hasWaiting, true);
  assert.equal(summary.hasPopoverItems, true);
  // Deduplicates two Codex runs into 1 lead, plus 1 managed subagent = 2 leads max.
  assert.deepEqual(
    summary.avatarLeads.map((l) => l.id),
    ["deleg:d-1", "deleg:d-3"],
  );
});

test("collectMasterPadReadBatch separates local session cursors from remote touches and respects touched state in sidebar summary", () => {
  const overview = makeOverview({
    conversations: [
      makeTopic({
        id: "t-auto-1",
        title: "Daily sync 1",
        unreadSequence: 14129,
        readSequence: 0,
        finishedAt: "2026-12-23T13:19:00Z",
      }),
      makeTopic({
        id: "t-manual",
        title: "Manual unread topic",
        unreadSequence: 0,
        readSequence: 0,
        manualUnreadSequence: 1,
        finishedAt: "2026-12-22T13:19:00Z",
      }),
      makeTopic({
        id: "t-read",
        title: "Already read topic",
        unreadSequence: 14211,
        readSequence: 14211,
        finishedAt: "2026-12-24T13:17:00Z",
      }),
      makeTopic({
        id: "worker-s1",
        chatId: "worker-chat",
        agentId: "worker-agent",
        kind: "main",
        title: "Local delegation session",
        unreadSequence: 88,
        readSequence: 10,
        finishedAt: "2026-12-23T12:00:00Z",
      }),
    ],
  });

  const delegations: ChatDelegations = {
    outgoing: {
      "parent-1": [
        {
          delegationId: "d-local",
          runId: "dr-local",
          agentId: "worker-agent",
          agentName: "Backend",
          chatId: "worker-chat",
          sessionId: "worker-s1",
          title: "Local delegation",
          status: "completed",
        },
        {
          delegationId: "d-remote",
          remoteRowId: "rr-9",
          deviceId: "dev-2",
          deviceName: "MacBook",
          runId: "dr-remote",
          agentId: "gpu",
          agentName: "GPU",
          chatId: "remote-chat",
          sessionId: "remote-s1",
          title: "Remote delegation",
          status: "completed",
        },
      ],
    },
  };

  const { activeItems, doneItems } = selectMasterPadItems({
    masterChatId: "master-chat",
    overview,
    delegations,
    pendingItems: [],
  });

  const before = summarizeMasterSidebar(activeItems, doneItems);
  assert.deepEqual(
    before.unreadDoneItems.map((i) => i.id),
    ["topic:t-auto-1", "deleg:d-local", "topic:t-manual", "deleg:d-remote"],
  );

  const batch = collectMasterPadReadBatch(before.unreadDoneItems);
  assert.deepEqual(batch.sessions, [
    { id: "t-auto-1", unreadSequence: 14129 },
    { id: "worker-s1", unreadSequence: 88 },
    { id: "t-manual", unreadSequence: 0, manualUnreadSequence: 1 },
  ]);
  assert.deepEqual(batch.touchIds, ["deleg:d-remote"]);

  // After touching the remote delegation, sidebar summary stops showing it as unread.
  const afterRemoteTouch = summarizeMasterSidebar(activeItems, doneItems, {
    "deleg:d-remote": Date.now(),
  });
  assert.deepEqual(
    afterRemoteTouch.unreadDoneItems.map((i) => i.id),
    ["topic:t-auto-1", "deleg:d-local", "topic:t-manual"],
  );
});
