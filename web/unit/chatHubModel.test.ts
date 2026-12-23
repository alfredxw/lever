import assert from "node:assert/strict";
import test from "node:test";
import {
  chatHubTabId,
  hasAgentSessions,
  normalizeWorkspaceChatHub,
} from "../src/components/workbench/chatHubModel.ts";
import { collectOpenSessionIds } from "../src/features/agents/autoClear.ts";

test("the All composer requires a visible session for this Agent", () => {
  const hidden = [
    { agentId: "other", kind: "main" },
    { agentId: "one", kind: "topic", backgroundOnly: true },
    { agentId: "one", kind: "automation" },
  ];
  assert.equal(hasAgentSessions(undefined, "one"), false);
  assert.equal(hasAgentSessions(hidden, "one"), false);
  for (const kind of ["main", "topic"])
    assert.equal(hasAgentSessions([...hidden, { agentId: "one", kind }], "one"), true);
});

test("normalizeWorkspaceChatHub merges v0.3.0 main-pane chats into one hub and preserves side chats", () => {
  const legacy = {
    tabs: [
      { id: "files", kind: "files", title: "Files", pane: "main" as const },
      { id: "c1", kind: "chat", title: "Auth", pane: "main" as const },
      {
        id: "c2",
        kind: "chat",
        title: "Hub v2",
        pane: "main" as const,
        expandedTopicId: "t9",
      },
      { id: "draft:a1", kind: "draft", title: "New Chat", pane: "main" as const },
      { id: "c3", kind: "chat", title: "Side ref", pane: "side" as const },
      { id: "topic:t1", kind: "topic", title: "T1", pane: "side" as const },
    ],
    selected: "c2",
    sideSelected: "c3",
    previews: { main: "c2", side: "topic:t1" },
    tabHistory: [
      { id: "c2", order: 10 },
      { id: "c3", order: 9 },
      { id: "c1", order: 4 },
    ],
    tabLeftOrder: { c1: 4, files: 2, "topic:t1": 3 },
    lastChatId: "c1",
  };

  const normalized = normalizeWorkspaceChatHub("a1", legacy);
  const hubId = chatHubTabId("a1");

  assert.deepEqual(
    normalized.tabs.map((tab) => ({ id: tab.id, kind: tab.kind, pane: tab.pane })),
    [
      { id: "files", kind: "files", pane: "main" },
      { id: hubId, kind: "chats", pane: "main" },
      { id: "c3", kind: "chat", pane: "side" },
      { id: "topic:t1", kind: "topic", pane: "side" },
    ],
  );
  const hub = normalized.tabs[1];
  assert.equal(hub.chatId, "c2");
  assert.equal(hub.chatMode, "chat");
  assert.equal(hub.expandedTopicId, "t9");
  assert.equal(normalized.selected, hubId);
  assert.equal(normalized.sideSelected, "c3");
  assert.equal(normalized.previews?.main, undefined);
  assert.equal(normalized.previews?.side, "topic:t1");
  assert.equal(normalized.lastChatId, "c2");
  assert.deepEqual(normalized.tabHistory, [
    { id: hubId, order: 10 },
    { id: "c3", order: 9 },
  ]);
  // Selected hub is removed from tabLeftOrder; non-merged entries remain.
  assert.deepEqual(normalized.tabLeftOrder, { files: 2, "topic:t1": 3 });

  // Running migration a second time is a no-op returning the same reference.
  assert.equal(normalizeWorkspaceChatHub("a1", normalized), normalized);
});

test("normalizeWorkspaceChatHub preserves active draft and leaves shared workspace untouched", () => {
  const withDraft = normalizeWorkspaceChatHub("a2", {
    tabs: [
      { id: "c1", kind: "chat", title: "Old", pane: "main" as const },
      { id: "draft:a2", kind: "draft", title: "New Chat", pane: "main" as const },
    ],
    selected: "draft:a2",
  });
  assert.equal(withDraft.tabs.length, 1);
  assert.equal(withDraft.tabs[0].kind, "chats");
  assert.equal(withDraft.tabs[0].chatMode, "draft");
  assert.equal(withDraft.tabs[0].chatId, "c1");

  const shared = {
    tabs: [{ id: "s1", kind: "shared", title: "Shared", pane: "main" as const }],
    selected: "s1",
  };
  assert.equal(normalizeWorkspaceChatHub("shared", shared), shared);
});

test("normalizeWorkspaceChatHub preserves right-pane hub, standalone main tabs, and migrates legacy aggregate hub mode to single-chat", () => {
  const hubId = chatHubTabId("a3");
  const rightHub = {
    tabs: [
      { id: "topic:m1", kind: "topic", title: "Main session", pane: "main" as const },
      { id: "c1", kind: "chat", title: "Detached chat", pane: "main" as const },
      {
        id: hubId,
        kind: "chats",
        title: "全部会话",
        pane: "side" as const,
        chatMode: "all" as const,
        chatId: "c1",
      },
    ],
    selected: "topic:m1",
    sideSelected: hubId,
  };
  const normalized = normalizeWorkspaceChatHub("a3", rightHub);
  assert.deepEqual(
    normalized.tabs.map((tab) => ({ id: tab.id, kind: tab.kind, pane: tab.pane })),
    [
      { id: "topic:m1", kind: "topic", pane: "main" },
      { id: "c1", kind: "chat", pane: "main" },
      { id: hubId, kind: "chats", pane: "side" },
    ],
  );
  assert.equal(normalized.tabs[2].chatMode, "chat");
  assert.equal(normalized.selected, "topic:m1");
  assert.equal(normalized.sideSelected, hubId);
  assert.equal(normalizeWorkspaceChatHub("a3", normalized), normalized);
});

test("collectOpenSessionIds protects active single-chat and expanded topic inside chats hub without locking aggregate chats", () => {
  const conversations = [
    { id: "m1", chatId: "c1", kind: "main" },
    { id: "m2", chatId: "c2", kind: "main" },
    { id: "m3", chatId: "c3", kind: "main" },
  ];

  // Aggregate mode only protects expanded inline topic, not fallback chatId's main session.
  const aggOpen = collectOpenSessionIds(
    {
      a1: {
        tabs: [
          {
            kind: "chats",
            id: "chats:a1",
            chatMode: "all",
            chatId: "c1",
            expandedTopicId: "t4",
          },
          { kind: "chat", id: "c3" },
        ],
      },
    },
    conversations,
  );
  assert.equal(aggOpen.has("m1"), false);
  assert.equal(aggOpen.has("t4"), true);
  assert.equal(aggOpen.has("m3"), true);

  // Single-chat mode protects its focused main session.
  const singleOpen = collectOpenSessionIds(
    {
      a1: {
        tabs: [
          {
            kind: "chats",
            id: "chats:a1",
            chatMode: "chat",
            chatId: "c2",
          },
        ],
      },
    },
    conversations,
  );
  assert.equal(singleOpen.has("m2"), true);
  assert.equal(singleOpen.has("m1"), false);

  // Draft mode does not lock fallback main session.
  const draftOpen = collectOpenSessionIds(
    {
      a1: {
        tabs: [
          {
            kind: "chats",
            id: "chats:a1",
            chatMode: "draft",
            chatId: "c2",
          },
        ],
      },
    },
    conversations,
  );
  assert.equal(draftOpen.has("m2"), false);
});
