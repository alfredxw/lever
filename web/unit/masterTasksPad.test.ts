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
  nextPadPhaseChangeAt,
  selectMasterPadItems,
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
