import assert from "node:assert/strict";
import test from "node:test";
import type { Chat, Conversation, MessageQuote } from "../src/api/types.gen.ts";
import {
  buildForwardSendInput,
  resolveForwardChat,
} from "../src/features/chat/forwardModel.ts";

function makeChat(overrides: Partial<Chat> & { id: string }): Chat {
  return {
    agentId: "agent-1",
    title: overrides.id,
    source: "user",
    createdAt: "2026-12-01T08:00:00Z",
    updatedAt: "2026-12-01T08:00:00Z",
    ...overrides,
  };
}

function makeConversation(
  overrides: Partial<Conversation> & { id: string; chatId: string },
): Conversation {
  return {
    agentId: "agent-1",
    kind: "main",
    title: overrides.id,
    preview: "",
    messageAt: "2026-12-01T08:00:00Z",
    unreadSequence: 0,
    ...overrides,
  };
}

const sampleQuote: MessageQuote = {
  runId: "run-1",
  role: "assistant",
  author: "Alpha",
  text: "Deployment verified.",
};

test("resolveForwardChat always selects the chosen agent's canonical main chat", () => {
  const chats = [
    makeChat({
      id: "c-feishu",
      agentId: "agent-1",
      source: "channel",
      channel: "feishu",
      updatedAt: "2026-12-05T08:00:00Z",
    }),
    makeChat({
      id: "c-auto",
      agentId: "agent-1",
      source: "automation",
      updatedAt: "2026-12-04T08:00:00Z",
    }),
    makeChat({
      id: "c-legacy",
      agentId: "agent-1",
      source: "user",
      updatedAt: "2026-12-03T08:00:00Z",
    }),
    makeChat({
      id: "c-main",
      agentId: "agent-1",
      source: "user",
      updatedAt: "2026-12-02T08:00:00Z",
    }),
    makeChat({
      id: "c-agent2",
      agentId: "agent-2",
      source: "user",
      updatedAt: "2026-12-01T08:00:00Z",
    }),
  ];
  const conversations = [
    makeConversation({
      id: "sess-main",
      chatId: "c-main",
      agentId: "agent-1",
      kind: "main",
    }),
  ];
  const overview = { chats, conversations };

  // Prefers the direct user chat with a foreground main session over newer legacy/channel/automation chats.
  assert.equal(resolveForwardChat(overview, "agent-1")?.id, "c-main");
  assert.equal(resolveForwardChat(overview, "agent-2")?.id, "c-agent2");
  // Agent with no canonical main chat returns undefined so backend creates it atomically.
  assert.equal(resolveForwardChat(overview, "agent-empty"), undefined);
  assert.equal(resolveForwardChat(undefined, "agent-1"), undefined);
});

test("buildForwardSendInput builds payloads for topic and queued main chat forwarding", () => {
  assert.deepEqual(
    buildForwardSendInput({
      commandId: "cmd-1",
      agentId: "agent-2",
      mode: "topic",
      chatId: "chat-2",
      text: "  Please review  ",
      quote: sampleQuote,
    }),
    {
      commandId: "cmd-1",
      chatId: "chat-2",
      operation: "topic",
      text: "Please review",
      quote: sampleQuote,
    },
  );

  // Agent without an existing canonical chat sends via agentId so backend creates/reuses it atomically.
  assert.deepEqual(
    buildForwardSendInput({
      commandId: "cmd-2",
      agentId: "agent-new",
      mode: "topic",
      chatId: undefined,
      text: "   ",
      quote: sampleQuote,
    }),
    {
      commandId: "cmd-2",
      chatId: "",
      agentId: "agent-new",
      operation: "topic",
      text: "",
      quote: sampleQuote,
    },
  );

  // Main mode targets the canonical main chat with queue delivery so active turns never 409.
  assert.deepEqual(
    buildForwardSendInput({
      commandId: "cmd-3",
      agentId: "agent-2",
      mode: "main",
      chatId: "chat-2",
      text: "Check in main",
      quote: sampleQuote,
    }),
    {
      commandId: "cmd-3",
      chatId: "chat-2",
      operation: "main",
      delivery: "queue",
      text: "Check in main",
      quote: sampleQuote,
    },
  );

  // Main mode for a fresh Agent without an existing canonical chat.
  assert.deepEqual(
    buildForwardSendInput({
      commandId: "cmd-4",
      agentId: "agent-new",
      mode: "main",
      chatId: undefined,
      text: "First main turn",
      quote: sampleQuote,
    }),
    {
      commandId: "cmd-4",
      chatId: "",
      agentId: "agent-new",
      operation: "main",
      delivery: "queue",
      text: "First main turn",
      quote: sampleQuote,
    },
  );
});
