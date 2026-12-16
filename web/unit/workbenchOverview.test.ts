import assert from "node:assert/strict";
import test from "node:test";
import type { Chat, Conversation, Overview, Request } from "../src/api/types.gen.ts";
import {
  selectAgentActivity,
  selectWorkbenchOverview,
} from "../src/components/workbench/workbenchOverview.ts";

function makeOverview({
  visibility = "silent",
  runStatus = "running",
  includeRun = true,
  requests = [],
  backgroundOnly = true,
}: {
  visibility?: "silent" | "running" | "always";
  runStatus?: string;
  includeRun?: boolean;
  requests?: Request[];
  backgroundOnly?: boolean;
} = {}): Overview {
  const chat: Chat = {
    id: "chat-del",
    agentId: "agent-b",
    title: "Delegations",
    source: "delegation",
    delegationGroup: "all",
    createdAt: "2026-11-28T10:00:00Z",
    updatedAt: "2026-11-28T10:01:00Z",
  };
  const conv: Conversation = {
    id: "topic-del",
    chatId: "chat-del",
    agentId: "agent-b",
    kind: "topic",
    title: "Review API",
    preview: "",
    messageAt: "",
    unreadSequence: 0,
    backgroundOnly,
  };
  return {
    agents: [],
    chats: [chat],
    conversations: [conv],
    runs: includeRun
      ? [
          {
            id: "run-del",
            sessionId: "topic-del",
            chatId: "chat-del",
            agentId: "agent-b",
            sequence: 1,
            input: "Review API",
            selection: { provider: "codex", model: "", effort: "", fast: false },
            attachments: [],
            handoff: false,
            status: runStatus,
            items: [],
            createdAt: "2026-11-28T10:01:00Z",
            quiet: true,
            quietFailure: true,
            localDelegation: true,
          },
        ]
      : [],
    requests,
    delegationSettings: {
      defaultPolicy: "none",
      visibility,
      chatMode: "single",
    },
    cursor: 1,
  };
}

test("selectAgentActivity hides silent local delegation while running, surfaces during approval, and hides again once done", () => {
  const runningSilent = selectWorkbenchOverview(
    makeOverview({ visibility: "silent", runStatus: "running" }),
  );
  const silentActivity = selectAgentActivity(runningSilent, new Set());
  assert.equal(silentActivity.conversations.length, 0);
  assert.equal(silentActivity.runs.length, 0);

  // Pending approval surfaces temporarily without mutating backgroundOnly.
  const waitingSilent = selectWorkbenchOverview(
    makeOverview({
      visibility: "silent",
      runStatus: "waiting_user",
      requests: [
        {
          id: "req-1",
          runId: "run-del",
          sessionId: "topic-del",
          chatId: "chat-del",
          kind: "approval",
          title: "Approve command",
          detail: "ls",
          status: "pending",
          createdAt: "2026-11-28T10:01:30Z",
        },
      ],
    }),
  );
  const waitingActivity = selectAgentActivity(waitingSilent, new Set());
  assert.deepEqual(
    waitingActivity.conversations.map((c) => c.id),
    ["topic-del"],
  );
  assert.deepEqual(
    waitingActivity.runs.map((r) => r.id),
    ["run-del"],
  );

  // After completion, no active run remains and backgroundOnly stays hidden.
  const finishedSilent = selectWorkbenchOverview(
    makeOverview({ visibility: "silent", includeRun: false }),
  );
  const finishedActivity = selectAgentActivity(finishedSilent, new Set());
  assert.equal(finishedActivity.conversations.length, 0);
  assert.equal(finishedActivity.runs.length, 0);
});

test("selectAgentActivity shows local delegation while running in running-only mode and clears cleanly when finished", () => {
  const runningOnly = selectWorkbenchOverview(
    makeOverview({ visibility: "running", runStatus: "running" }),
  );
  const activeView = selectAgentActivity(runningOnly, new Set());
  assert.deepEqual(
    activeView.conversations.map((c) => c.id),
    ["topic-del"],
  );
  assert.deepEqual(
    activeView.runs.map((r) => r.id),
    ["run-del"],
  );

  const afterDone = selectWorkbenchOverview(
    makeOverview({ visibility: "running", includeRun: false }),
  );
  const doneView = selectAgentActivity(afterDone, new Set());
  assert.equal(doneView.conversations.length, 0);
  assert.equal(doneView.runs.length, 0);
});

test("selectWorkbenchOverview strips monotonic cursors so sequence bumps do not churn App", () => {
  const projected = selectWorkbenchOverview({
    ...makeOverview(),
    cursor: 99,
    syncCursor: { epoch: "ep-1", sequence: 99 },
  });
  assert.equal("cursor" in projected, false);
  assert.equal("syncCursor" in projected, false);
});

test("selectAgentActivity preserves backgroundOnly sessions that are watched or server-pinned", () => {
  const watchedOverview = selectWorkbenchOverview(
    makeOverview({ visibility: "silent", includeRun: false }),
  );
  const watchedActivity = selectAgentActivity(
    watchedOverview,
    new Set(),
    undefined,
    new Set(["topic-del"]),
  );
  assert.deepEqual(
    watchedActivity.conversations.map((c) => c.id),
    ["topic-del"],
  );

  const pinnedRaw = makeOverview({ visibility: "silent", includeRun: false });
  pinnedRaw.conversations[0].pinnedAt = 1797328000000;
  const pinnedActivity = selectAgentActivity(
    selectWorkbenchOverview(pinnedRaw),
    new Set(),
  );
  assert.deepEqual(
    pinnedActivity.conversations.map((c) => c.id),
    ["topic-del"],
  );
});
