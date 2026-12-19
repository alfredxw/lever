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
import { selectMasterPadItems } from "../src/features/inbox/masterTasksPadModel.ts";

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
    chatId: "master-chat", agentId: "master-agent", sessionId: "topic-1",
    delegationId: "topic-1", topic: true, runId: "run-1", title: "Topic",
    status: "running",
  };
  const select = (overview: ReturnType<typeof makeOverview>) =>
    selectMasterPadItems({
      masterChatId: child.chatId, overview, pendingItems: [],
      delegations: { outgoing: { parent: [
        child, { ...child, deviceId: "remote", remoteRowId: "remote-row", delegationId: undefined },
      ] } },
    });
  const conversations = [makeTopic(), makeTopic({ id: "same-title" })];
  const pending = select(makeOverview({
    conversations, runs: [makeRun()], requests: [makeRequest()],
  }));
  assert.equal(pending.waitingCount, 1);
  assert.deepEqual(pending.activeItems.map((item) => item.id), ["topic:topic-1", "deleg:remote-row"]);
  assert.equal(pending.activeItems[0].directApprovalRequest?.id, "req-1");
  assert.equal(pending.doneItems.length, 1);
  child.status = "completed";
  const done = select(makeOverview({ conversations }));
  assert.equal(done.activeItems.length, 0);
  assert.equal(done.doneItems.length, 3);
  assert.equal(select(makeOverview()).doneItems.length, 2);
});
