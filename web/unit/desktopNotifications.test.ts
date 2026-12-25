import assert from "node:assert/strict";
import test from "node:test";
import {
  createAgentNotificationTracker,
  type AgentNotice,
} from "../src/features/agents/desktopNotifications.ts";
import type { Conversation, Event, Run } from "../src/api/types.gen.ts";

function makeConv(overrides: Partial<Conversation> = {}): Conversation {
  return {
    id: "sess-1",
    chatId: "chat-1",
    agentId: "agent-1",
    kind: "topic",
    title: "Background Task",
    preview: "",
    messageAt: "2026-12-25T15:00:00Z",
    unreadSequence: 10,
    ...overrides,
  };
}

function makeRun(overrides: Partial<Run> = {}): Run {
  return {
    id: "run-1",
    sessionId: "sess-1",
    chatId: "chat-1",
    agentId: "agent-1",
    sequence: 1,
    input: "work",
    selection: { provider: "codex", model: "gpt-5" },
    attachments: [],
    handoff: false,
    status: "completed",
    items: [],
    createdAt: "2026-12-25T15:00:00Z",
    ...overrides,
  };
}

test("suppresses completed and failed desktop notifications for autoWakeReceipt runs", () => {
  const delivered: AgentNotice[] = [];
  const tracker = createAgentNotificationTracker({
    deliver: (n) => delivered.push(n),
  });

  const conv = makeConv();
  tracker.observeEvent({
    type: "run",
    conversation: conv,
    run: makeRun({ id: "r-bg-ok", status: "completed", autoWakeReceipt: true }),
  } as Event);
  tracker.observeEvent({
    type: "run",
    conversation: conv,
    run: makeRun({ id: "r-bg-fail", status: "failed", autoWakeReceipt: true }),
  } as Event);

  // Overview-only stripped run events must also suppress after remembering autoWakeReceipt.
  tracker.observeOverview({
    requests: [],
    chats: [],
    conversations: [conv],
    runs: [makeRun({ id: "r-bg-ov", status: "running", autoWakeReceipt: true })],
  });
  tracker.observeEvent({
    type: "run",
    runId: "r-bg-ov",
    runStatus: "completed",
    sessionId: conv.id,
    chatId: conv.chatId,
    agentId: conv.agentId,
    conversation: conv,
  } as Event);

  assert.equal(delivered.length, 0);

  // Pending approval request on the same auto-wake topic MUST still deliver.
  tracker.observeEvent({
    type: "request",
    conversation: conv,
    request: {
      id: "req-1",
      runId: "r-bg-ov",
      chatId: conv.chatId,
      sessionId: conv.id,
      kind: "approval",
      title: "Run tests",
      detail: "",
      questions: [],
      status: "pending",
    },
  } as Event);

  assert.equal(delivered.length, 1);
  assert.equal(delivered[0].kind, "approval");
});

test("suppresses completed desktop notification when conversation already acknowledged run unreadSequence", () => {
  const delivered: AgentNotice[] = [];
  const tracker = createAgentNotificationTracker({
    deliver: (n) => delivered.push(n),
  });

  const alreadyReadMain = makeConv({
    id: "sess-main",
    kind: "main",
    unreadSequence: 25,
    readSequence: 25,
  });
  tracker.observeEvent({
    type: "run",
    conversation: alreadyReadMain,
    run: makeRun({
      id: "r-wake-read",
      sessionId: "sess-main",
      status: "completed",
      unreadSequence: 25,
    }),
  } as Event);
  assert.equal(delivered.length, 0);

  const unreadMain = makeConv({
    id: "sess-main",
    kind: "main",
    unreadSequence: 30,
    readSequence: 25,
  });
  tracker.observeEvent({
    type: "run",
    conversation: unreadMain,
    run: makeRun({
      id: "r-wake-unread",
      sessionId: "sess-main",
      status: "completed",
      unreadSequence: 30,
    }),
  } as Event);
  assert.equal(delivered.length, 1);
  assert.equal(delivered[0].id, "r-wake-unread");
});
