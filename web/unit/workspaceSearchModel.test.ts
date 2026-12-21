import assert from "node:assert/strict";
import test from "node:test";
import type { Agent, Chat, Conversation, MessageMatch } from "../src/api/types.gen.ts";
import type { WorkbenchOverview } from "../src/components/workbench/workbenchOverview.ts";
import {
  buildHostActivityIndex,
  mergeTimedSearchEntries,
  sortByNewestTimestamp,
  sortMessageMatchesNewestFirst,
} from "../src/components/workbench/workspaceSearchModel.ts";

function makeOverview({
  agents = [],
  chats = [],
  conversations = [],
  runs = [],
  requests = [],
}: {
  agents?: Partial<Agent>[];
  chats?: Partial<Chat>[];
  conversations?: Partial<Conversation>[];
  runs?: WorkbenchOverview["runs"];
  requests?: WorkbenchOverview["requests"];
}): WorkbenchOverview {
  return {
    agents: agents.map((a, idx) => ({
      id: a.id ?? `a${idx}`,
      name: a.name ?? `Agent ${idx}`,
      profile: { roots: [] },
      archived: false,
      createdAt: a.createdAt ?? "2026-12-01T00:00:00Z",
      updatedAt: a.updatedAt ?? "2026-12-01T00:00:00Z",
      ...a,
    })) as Agent[],
    chats: chats.map((c, idx) => ({
      id: c.id ?? `c${idx}`,
      agentId: c.agentId ?? "a0",
      title: c.title ?? `Chat ${idx}`,
      source: c.source ?? "user",
      createdAt: c.createdAt ?? "2026-12-01T00:00:00Z",
      updatedAt: c.updatedAt ?? "2026-12-01T00:00:00Z",
      ...c,
    })) as Chat[],
    conversations: conversations.map((conv, idx) => ({
      id: conv.id ?? `s${idx}`,
      chatId: conv.chatId ?? "c0",
      agentId: conv.agentId ?? "a0",
      kind: conv.kind ?? "topic",
      title: conv.title ?? `Topic ${idx}`,
      preview: conv.preview ?? "",
      messageAt: conv.messageAt ?? "",
      unreadSequence: conv.unreadSequence ?? 0,
      ...conv,
    })) as Conversation[],
    runs,
    requests,
  } as unknown as WorkbenchOverview;
}

test("buildHostActivityIndex orders agents by conversation activity rather than profile updatedAt", () => {
  const overview = makeOverview({
    agents: [
      {
        id: "agent-active",
        name: "Active Agent",
        createdAt: "2026-12-01T00:00:00Z",
        updatedAt: "2026-12-02T00:00:00Z",
      },
      {
        id: "agent-edited",
        name: "Recently Edited Settings Agent",
        createdAt: "2026-12-01T00:00:00Z",
        updatedAt: "2026-12-21T12:00:00Z",
      },
    ],
    chats: [
      {
        id: "chat-1",
        agentId: "agent-active",
        createdAt: "2026-12-01T00:00:00Z",
        updatedAt: "2026-12-20T09:00:00Z",
      },
      {
        id: "chat-2",
        agentId: "agent-edited",
        createdAt: "2026-12-01T00:00:00Z",
        updatedAt: "2026-12-10T09:00:00Z",
      },
    ],
    conversations: [
      {
        id: "topic-latest",
        chatId: "chat-1",
        agentId: "agent-active",
        kind: "topic",
        messageAt: "2026-12-21T12:05:00Z",
      },
    ],
  });

  const index = buildHostActivityIndex(overview);
  assert.equal(index.agentActivity.get("agent-active"), "2026-12-21T12:05:00Z");
  assert.equal(index.agentActivity.get("agent-edited"), "2026-12-10T09:00:00Z");

  const ordered = sortByNewestTimestamp([
    { id: "agent-edited", timestamp: index.agentActivity.get("agent-edited") },
    { id: "agent-active", timestamp: index.agentActivity.get("agent-active") },
  ]);
  assert.deepEqual(
    ordered.map((x) => x.id),
    ["agent-active", "agent-edited"],
  );
});

test("buildHostActivityIndex rolls topic finishedAt into chat activity and handles empty chat.updatedAt safely", () => {
  const overview = makeOverview({
    agents: [{ id: "a1" }],
    chats: [
      {
        id: "chat-with-fresh-topic",
        agentId: "a1",
        createdAt: "2026-12-01T00:00:00Z",
        updatedAt: "",
      },
      {
        id: "chat-older",
        agentId: "a1",
        createdAt: "2026-12-10T00:00:00Z",
        updatedAt: "2026-12-15T10:00:00Z",
      },
    ],
    conversations: [
      {
        id: "topic-in-chat-1",
        chatId: "chat-with-fresh-topic",
        agentId: "a1",
        kind: "topic",
        messageAt: "2026-12-21T10:00:00Z",
        finishedAt: "2026-12-21T10:03:00Z",
      },
      {
        id: "bg-quiet-topic",
        chatId: "chat-older",
        agentId: "a1",
        kind: "topic",
        backgroundOnly: true,
        messageAt: "2026-12-21T11:00:00Z",
      },
    ],
  });

  const index = buildHostActivityIndex(overview);
  assert.equal(
    index.chatActivity.get("chat-with-fresh-topic"),
    "2026-12-21T10:03:00Z",
  );
  // Quiet background-only topic must not bump chat-older above foreground activity.
  assert.equal(index.chatActivity.get("chat-older"), "2026-12-15T10:00:00Z");

  const orderedChats = sortByNewestTimestamp([
    { id: "chat-older", timestamp: index.chatActivity.get("chat-older") },
    {
      id: "chat-with-fresh-topic",
      timestamp: index.chatActivity.get("chat-with-fresh-topic"),
    },
  ]);
  assert.deepEqual(
    orderedChats.map((c) => c.id),
    ["chat-with-fresh-topic", "chat-older"],
  );
});

test("sortMessageMatchesNewestFirst orders multi-host matches chronologically with legacy fallback", () => {
  const matches: (MessageMatch & { hostId: string })[] = [
    {
      hostId: "local",
      chatId: "c1",
      runId: "r-local-old",
      createdAt: "2026-12-18T08:00:00Z",
      text: "old local match",
    },
    {
      hostId: "remote-a",
      nodeId: "remote-a",
      chatId: "c2",
      runId: "r-remote-newest",
      createdAt: "2026-12-21T12:00:00.5Z",
      text: "newest remote match",
    },
    {
      hostId: "remote-b",
      nodeId: "remote-b",
      chatId: "c3",
      runId: "r-legacy-peer",
      text: "legacy remote peer without createdAt",
    },
    {
      hostId: "local",
      chatId: "c1",
      runId: "r-same-sec-whole",
      createdAt: "2026-12-21T12:00:00Z",
      text: "same second without nanos",
    },
  ];

  const sorted = sortMessageMatchesNewestFirst(matches, (m) =>
    m.runId === "r-legacy-peer" ? "2026-12-20T09:00:00Z" : undefined,
  );
  assert.deepEqual(
    sorted.map((m) => m.runId),
    ["r-remote-newest", "r-same-sec-whole", "r-legacy-peer", "r-local-old"],
  );
});

test("mergeTimedSearchEntries places newest hit on top across types and breaks ties by specificity", () => {
  const merged = mergeTimedSearchEntries([
    {
      kind: "message",
      entries: [
        { id: "msg-newest", timestamp: "2026-12-21T20:05:00Z" },
        { id: "msg-tie", timestamp: "2026-12-21T19:00:00Z" },
      ],
    },
    {
      kind: "topic",
      entries: [
        { id: "topic-old", timestamp: "2026-12-10T10:00:00Z" },
        { id: "topic-tie", timestamp: "2026-12-21T19:00:00Z" },
      ],
    },
    {
      kind: "chat",
      entries: [
        { id: "chat-recent", timestamp: "2026-12-21T19:50:00Z" },
        { id: "chat-tie", timestamp: "2026-12-21T19:00:00Z" },
      ],
    },
    {
      kind: "agent",
      entries: [
        { id: "agent-tie", timestamp: "2026-12-21T19:00:00Z" },
        { id: "agent-missing" },
      ],
    },
  ]);

  assert.deepEqual(
    merged.map((x) => x.id),
    [
      "msg-newest",
      "chat-recent",
      "msg-tie",
      "topic-tie",
      "chat-tie",
      "agent-tie",
      "topic-old",
      "agent-missing",
    ],
  );
});
