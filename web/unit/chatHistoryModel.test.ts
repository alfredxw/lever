import assert from "node:assert/strict";
import test from "node:test";
import type { Chat, Conversation } from "../src/api/types.gen.ts";
import {
  buildChatHistory,
  classifyChatSource,
  classifySessionSource,
  filterChatHistory,
  preferredAgentChat,
  preferredMainChat,
  preferredMainChats,
  preferredMasterChat,
  masterChatStatus,
  masterMainThreadStatus,
  type ChatHistoryOverview,
} from "../src/components/workbench/chatHistoryModel.ts";

function makeChat(overrides: Partial<Chat> & { id: string }): Chat {
  return {
    agentId: "agent-1",
    title: overrides.id,
    source: "user",
    createdAt: "2026-11-24T08:00:00Z",
    updatedAt: "2026-11-24T08:00:00Z",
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
    messageAt: "2026-11-24T08:00:00Z",
    unreadSequence: 0,
    ...overrides,
  };
}

test("classifyChatSource maps all Lever chat sources and channels", () => {
  assert.deepEqual(classifyChatSource({ source: "", channel: undefined }), {
    group: "user",
    badge: "user",
  });
  assert.deepEqual(classifyChatSource({ source: "user" }), {
    group: "user",
    badge: "user",
  });
  assert.deepEqual(classifyChatSource({ source: "comparison" }), {
    group: "user",
    badge: "comparison",
  });
  assert.deepEqual(
    classifyChatSource({ source: "channel", channel: "inhouse.larkx" }),
    { group: "channel", badge: "larkx" },
  );
  assert.deepEqual(
    classifyChatSource({ source: "channel", channel: "feishu" }),
    { group: "channel", badge: "feishu" },
  );
  assert.deepEqual(
    classifyChatSource({ source: "channel", channel: "custom.bot" }),
    { group: "channel", badge: "channel" },
  );
  assert.deepEqual(classifyChatSource({ source: "automation" }), {
    group: "automation",
    badge: "automation",
  });
  for (const source of ["works", "workItem", "task", "note", "taskSource"]) {
    assert.deepEqual(classifyChatSource({ source }), {
      group: "task",
      badge: "task",
    });
  }
  assert.deepEqual(classifyChatSource({ source: "delegation" }), {
    group: "delegation",
    badge: "delegation",
  });
});

test("classifySessionSource prefers per-Topic session metadata over canonical user Chat", () => {
  const canonicalUserChat = { source: "user", channel: "" };
  assert.deepEqual(
    classifySessionSource(
      { channel: { channel: "feishu", botName: "研发助手" }, source: "channel" },
      canonicalUserChat,
    ),
    { group: "channel", badge: "feishu" },
  );
  assert.deepEqual(
    classifySessionSource(
      { channel: { channel: "inhouse.larkx" } },
      canonicalUserChat,
    ),
    { group: "channel", badge: "larkx" },
  );
  assert.deepEqual(
    classifySessionSource({ source: "automation", automationId: "auto-1" }, canonicalUserChat),
    { group: "automation", badge: "automation" },
  );
  assert.deepEqual(
    classifySessionSource({ source: "triage" }, canonicalUserChat),
    { group: "task", badge: "task" },
  );
  assert.deepEqual(
    classifySessionSource({ source: "workItem", taskId: "task-1" }, canonicalUserChat),
    { group: "task", badge: "task" },
  );
  assert.deepEqual(
    classifySessionSource({ source: "delegation" }, canonicalUserChat),
    { group: "delegation", badge: "delegation" },
  );
  assert.deepEqual(
    classifySessionSource({ source: "comparison" }, canonicalUserChat),
    { group: "user", badge: "comparison" },
  );
  assert.deepEqual(
    classifySessionSource({}, canonicalUserChat),
    { group: "user", badge: "user" },
  );
});

test("preferredAgentChat prefers newest user Chat over channel/automation Chats", () => {
  const chats = [
    makeChat({ id: "c-larkx", source: "channel", channel: "inhouse.larkx" }),
    makeChat({ id: "c-auto", source: "automation" }),
    makeChat({ id: "c-daily", source: "user" }),
    makeChat({ id: "c-other-agent", agentId: "agent-2", source: "user" }),
  ];
  assert.equal(preferredAgentChat(chats, "agent-1")?.id, "c-daily");

  // Falls back to first non-user Chat when Agent has no normal user Chat yet.
  const onlySpecial = [
    makeChat({ id: "c-larkx", source: "channel", channel: "inhouse.larkx" }),
    makeChat({ id: "c-auto", source: "automation" }),
  ];
  assert.equal(preferredAgentChat(onlySpecial, "agent-1")?.id, "c-larkx");
  assert.equal(preferredAgentChat(chats, "missing"), undefined);
});

test("buildChatHistory aggregates topics, status, recency, filters, quiet chats, and trigger alert", () => {
  const overview: ChatHistoryOverview = {
    chats: [
      makeChat({
        id: "c-daily",
        title: "重构 Tab 淘汰",
        source: "user",
        updatedAt: "2026-11-24T09:00:00Z",
      }),
      makeChat({
        id: "c-larkx",
        title: "Larkx · 个人渠道",
        source: "channel",
        channel: "inhouse.larkx",
        updatedAt: "2026-11-24T08:30:00Z",
      }),
      makeChat({
        id: "c-auto",
        title: "每日 PR 巡检",
        source: "automation",
        updatedAt: "2026-11-24T09:10:00Z",
      }),
      makeChat({
        id: "c-quiet",
        title: "依赖安全周报",
        source: "automation",
        updatedAt: "2026-11-24T09:30:00Z",
      }),
      makeChat({
        id: "c-other",
        agentId: "agent-2",
        title: "其他 Agent 对话",
        source: "user",
        updatedAt: "2026-11-24T10:00:00Z",
      }),
    ],
    conversations: [
      makeConversation({
        id: "s-daily-main",
        chatId: "c-daily",
        kind: "main",
        preview: "主对话最新摘要",
        messageAt: "2026-11-24T09:05:00Z",
        unreadSequence: 2,
      }),
      makeConversation({
        id: "s-larkx-t1",
        chatId: "c-larkx",
        kind: "topic",
        title: "研发群 · 构建超时",
        preview: "已定位到交叉编译缓存",
        messageAt: "2026-11-24T09:40:00Z",
        unreadSequence: 3,
      }),
      makeConversation({
        id: "s-larkx-t2",
        chatId: "c-larkx",
        kind: "topic",
        title: "私聊 · 发布节奏",
        preview: "整理发布项",
        messageAt: "2026-11-24T08:40:00Z",
      }),
      makeConversation({
        id: "s-auto-t1",
        chatId: "c-auto",
        kind: "topic",
        title: "11-24 09:00",
        preview: "发现 2 个失败",
        messageAt: "2026-11-24T09:15:00Z",
        unreadSequence: 1,
      }),
      makeConversation({
        id: "s-quiet-t1",
        chatId: "c-quiet",
        kind: "topic",
        title: "静默周报",
        preview: "无漏洞",
        messageAt: "2026-11-24T09:35:00Z",
        backgroundOnly: true,
        unreadSequence: 1,
      }),
    ],
    runs: [
      { chatId: "c-larkx", sessionId: "s-larkx-t1", status: "running" },
      { chatId: "c-auto", sessionId: "s-auto-t1", status: "waiting_user" },
      {
        chatId: "c-quiet",
        sessionId: "s-quiet-t1",
        status: "running",
        quiet: true,
      },
    ],
    requests: [],
  };

  const result = buildChatHistory({
    agentId: "agent-1",
    overview,
    readCursors: { "s-daily-main": 2 },
    openTabIds: new Set(["c-larkx"]),
    activeTabId: "c-larkx",
    titleOf: (chat) => chat.title,
    sourceLabelOf: (badge) =>
      badge === "user" ? "" : badge === "larkx" ? "Larkx" : "自动化",
  });

  // Excludes agent-2; chats with un-cleared topics come first, then remaining chats by recency.
  assert.deepEqual(
    result.entries.map((entry) => entry.chat.id),
    ["c-larkx", "c-auto", "c-quiet", "c-daily"],
  );

  const larkx = result.entries[0];
  assert.equal(larkx.topicCount, 2);
  assert.equal(larkx.activeTopicCount, 2);
  assert.equal(larkx.preview, "已定位到交叉编译缓存");
  assert.equal(larkx.status, "running");
  assert.equal(larkx.tabState, "active");
  assert.equal(larkx.quiet, false);

  const auto = result.entries[1];
  assert.equal(auto.activeTopicCount, 1);
  assert.equal(auto.status, "waiting_user");
  assert.equal(auto.tabState, "closed");
  assert.equal(auto.unread, true);

  const quiet = result.entries[2];
  assert.equal(quiet.activeTopicCount, 0);
  assert.equal(quiet.quiet, true);
  assert.equal(quiet.status, undefined);

  // Trigger alert detects closed attention chat (c-auto).
  assert.equal(result.triggerAlert, "attention");

  // Source filters appear when >= 2 non-quiet groups exist, excluding quiet chats.
  assert.deepEqual(result.sourceFilters, [
    { id: "all", count: 3 },
    { id: "user", count: 1 },
    { id: "channel", count: 1 },
    { id: "automation", count: 1 },
  ]);

  // Filtering hides quiet by default, matches topics, and reveals quiet when searching or toggled.
  const defaultFiltered = filterChatHistory({
    entries: result.entries,
    filter: "all",
    query: "",
    showQuiet: false,
  });
  assert.deepEqual(
    defaultFiltered.entries.map((e) => e.chat.id),
    ["c-larkx", "c-auto", "c-daily"],
  );
  assert.equal(defaultFiltered.hiddenQuietCount, 1);

  const topicSearch = filterChatHistory({
    entries: result.entries,
    filter: "all",
    query: "发布节奏",
    showQuiet: false,
  });
  assert.deepEqual(
    topicSearch.entries.map((e) => e.chat.id),
    ["c-larkx"],
  );

  const quietSearch = filterChatHistory({
    entries: result.entries,
    filter: "all",
    query: "漏洞",
    showQuiet: false,
  });
  assert.deepEqual(
    quietSearch.entries.map((e) => e.chat.id),
    ["c-quiet"],
  );
  assert.equal(quietSearch.hiddenQuietCount, 0);

  const expandedQuiet = filterChatHistory({
    entries: result.entries,
    filter: "all",
    query: "",
    showQuiet: true,
  });
  assert.equal(expandedQuiet.entries.length, 4);
  assert.equal(expandedQuiet.hiddenQuietCount, 0);
});

test("buildChatHistory omits source filter bar when Agent only has normal user Chats", () => {
  const result = buildChatHistory({
    agentId: "agent-1",
    overview: {
      chats: [
        makeChat({ id: "c-1", title: "日常 A" }),
        makeChat({ id: "c-2", title: "日常 B" }),
      ],
      conversations: [],
      runs: [],
      requests: [],
    },
    readCursors: {},
    openTabIds: new Set(["c-1"]),
    activeTabId: "c-1",
    titleOf: (chat) => chat.title,
    sourceLabelOf: () => "",
  });
  assert.deepEqual(result.sourceFilters, []);
  assert.equal(result.triggerAlert, undefined);
});

test("buildChatHistory keeps silent delegations quiet until running-only visibility surfaces active runs", () => {
  const baseOverview: ChatHistoryOverview = {
    chats: [
      makeChat({ id: "c-user", title: "日常对话", source: "user" }),
      makeChat({
        id: "c-del",
        title: "Delegations",
        source: "delegation",
        delegationGroup: "all",
        updatedAt: "2026-11-28T10:05:00Z",
      }),
    ],
    conversations: [
      makeConversation({
        id: "s-del-t1",
        chatId: "c-del",
        kind: "topic",
        title: "检查接口权限",
        backgroundOnly: true,
        unreadSequence: 0,
      }),
    ],
    runs: [
      {
        chatId: "c-del",
        sessionId: "s-del-t1",
        status: "running",
        quiet: true,
        localDelegation: true,
      },
    ],
    requests: [],
  };

  const silent = buildChatHistory({
    agentId: "agent-1",
    overview: {
      ...baseOverview,
      delegationSettings: { visibility: "silent" },
    },
    readCursors: {},
    openTabIds: new Set(["c-user"]),
    activeTabId: "c-user",
    titleOf: (chat) => chat.title,
    sourceLabelOf: (badge) => (badge === "delegation" ? "委派" : ""),
  });
  const silentDel = silent.entries.find((e) => e.chat.id === "c-del")!;
  assert.equal(silentDel.quiet, true);
  assert.equal(silentDel.status, undefined);
  assert.equal(silent.triggerAlert, undefined);

  const runningOnly = buildChatHistory({
    agentId: "agent-1",
    overview: {
      ...baseOverview,
      delegationSettings: { visibility: "running" },
    },
    readCursors: {},
    openTabIds: new Set(["c-user"]),
    activeTabId: "c-user",
    titleOf: (chat) => chat.title,
    sourceLabelOf: (badge) => (badge === "delegation" ? "委派" : ""),
  });
  const runningDel = runningOnly.entries.find((e) => e.chat.id === "c-del")!;
  assert.equal(runningDel.quiet, false);
  assert.equal(runningDel.status, "running");
  assert.equal(runningOnly.triggerAlert, "running");
});

test("buildChatHistory prioritizes chats with un-cleared topics ahead of newer cleared chats", () => {
  const overview: ChatHistoryOverview = {
    chats: [
      makeChat({
        id: "c-older-active",
        title: "老对话（有未清理话题）",
        updatedAt: "2026-11-24T08:00:00Z",
      }),
      makeChat({
        id: "c-newer-cleared",
        title: "新对话（话题均已清理）",
        updatedAt: "2026-11-24T10:00:00Z",
      }),
      makeChat({
        id: "c-newest-main",
        title: "最新主对话（无话题）",
        updatedAt: "2026-11-24T11:00:00Z",
      }),
    ],
    conversations: [
      makeConversation({
        id: "t-old-cleared",
        chatId: "c-older-active",
        kind: "topic",
        title: "旧话题",
        messageAt: "2026-11-24T08:05:00Z",
        unreadSequence: 2,
      }),
      makeConversation({
        id: "t-old-active",
        chatId: "c-older-active",
        kind: "topic",
        title: "未清理话题",
        messageAt: "2026-11-24T08:10:00Z",
        unreadSequence: 3,
      }),
      makeConversation({
        id: "t-new-cleared",
        chatId: "c-newer-cleared",
        kind: "topic",
        title: "已清理话题",
        messageAt: "2026-11-24T10:05:00Z",
        unreadSequence: 4,
      }),
      makeConversation({
        id: "m-newest",
        chatId: "c-newest-main",
        kind: "main",
        messageAt: "2026-11-24T11:05:00Z",
        unreadSequence: 5,
      }),
    ],
    runs: [],
    requests: [],
  };

  const withActive = buildChatHistory({
    agentId: "agent-1",
    overview,
    readCursors: {
      "t-old-cleared": 2,
      "t-old-active": 3,
      "t-new-cleared": 4,
      "m-newest": 5,
    },
    clearedCursors: {
      "t-old-cleared": 2,
      "t-new-cleared": 4,
    },
    openTabIds: new Set(),
    titleOf: (chat) => chat.title,
    sourceLabelOf: () => "",
  });

  assert.deepEqual(
    withActive.entries.map((entry) => entry.chat.id),
    ["c-older-active", "c-newest-main", "c-newer-cleared"],
  );
  assert.equal(withActive.entries[0].topicCount, 2);
  assert.equal(withActive.entries[0].activeTopicCount, 1);
  assert.equal(withActive.entries[2].activeTopicCount, 0);

  // Once the remaining topic is cleared too, pure recency order is restored.
  const allCleared = buildChatHistory({
    agentId: "agent-1",
    overview,
    readCursors: {
      "t-old-cleared": 2,
      "t-old-active": 3,
      "t-new-cleared": 4,
      "m-newest": 5,
    },
    clearedCursors: {
      "t-old-cleared": 2,
      "t-old-active": 3,
      "t-new-cleared": 4,
    },
    openTabIds: new Set(),
    titleOf: (chat) => chat.title,
    sourceLabelOf: () => "",
  });
  assert.deepEqual(
    allCleared.entries.map((entry) => entry.chat.id),
    ["c-newest-main", "c-newer-cleared", "c-older-active"],
  );
  assert.equal(allCleared.entries[2].activeTopicCount, 0);

  // If a previously cleared topic receives a newer unread sequence, its Chat floats back to the top.
  const revived = buildChatHistory({
    agentId: "agent-1",
    overview: {
      ...overview,
      conversations: overview.conversations.map((conv) =>
        conv.id === "t-old-active" ? { ...conv, unreadSequence: 6 } : conv,
      ),
    },
    readCursors: {
      "t-old-cleared": 2,
      "t-old-active": 6,
      "t-new-cleared": 4,
      "m-newest": 5,
    },
    clearedCursors: {
      "t-old-cleared": 2,
      "t-old-active": 3,
      "t-new-cleared": 4,
    },
    openTabIds: new Set(),
    titleOf: (chat) => chat.title,
    sourceLabelOf: () => "",
  });
  assert.deepEqual(
    revived.entries.map((entry) => entry.chat.id),
    ["c-older-active", "c-newest-main", "c-newer-cleared"],
  );
  assert.equal(revived.entries[0].activeTopicCount, 1);
});

test("preferredMainChats ranks each agent independently and preserves the first equal choice", () => {
  const foreground = makeChat({ id: "foreground" });
  const newest = makeChat({
    id: "newest",
    agentId: "agent-2",
    createdAt: "2026-11-26T08:00:00Z",
  });
  const overview = {
    chats: [
      makeChat({ id: "local", localOnly: true }),
      makeChat({ id: "background", updatedAt: "2026-12-01T08:00:00Z" }),
      makeChat({ id: "old", agentId: "agent-2" }),
      foreground,
      makeChat({ id: "tie" }),
      newest,
      makeChat({ id: "channel", agentId: "agent-3", source: "channel" }),
    ],
    conversations: [
      makeConversation({ id: "a", chatId: "background", backgroundOnly: true }),
      makeConversation({ id: "b", chatId: "foreground" }),
      makeConversation({ id: "c", chatId: "tie" }),
      makeConversation({ id: "d", chatId: "local" }),
    ],
  };
  const selected = preferredMainChats(overview);
  assert.equal(selected.size, 2);
  assert.equal(selected.get("agent-1"), foreground);
  assert.equal(selected.get("agent-2"), newest);
  assert.equal(preferredMainChat(overview, "agent-2"), newest);
  assert.equal(preferredMainChat(overview, "agent-3"), undefined);
});

test("preferredMainChat prefers continuous user chat and never falls back to external activity", () => {
  const other = [
    makeChat({ id: "channel", channel: "feishu" }),
    makeChat({ id: "automation", source: "automation" }),
    makeChat({ id: "task", taskId: "task-1" }),
    makeChat({ id: "task-source", taskSourceId: "src-1" }),
    makeChat({ id: "worker", agentId: "agent-2" }),
  ];
  const topic = makeChat({ id: "recent" });
  const main = makeChat({ id: "main" });
  const conversations = [
    makeConversation({ id: "s1", chatId: topic.id, kind: "topic" }),
    makeConversation({ id: "s2", chatId: main.id }),
  ];
  const pick = (chats: Chat[]) =>
    preferredMainChat({ chats, conversations }, "agent-1");
  assert.equal(pick([...other, topic, main]), main);
  assert.equal(pick([...other, topic]), topic);
  assert.equal(pick(other), undefined);
  assert.equal(
    preferredMasterChat({ chats: [...other, topic, main], conversations }, "agent-1"),
    main,
  );
});

test("Master prioritizes its main reply over Topics and ignores unrelated activity", () => {
  const main = { chatId: "master", sessionId: "main" };
  const topic = { chatId: "master", sessionId: "topic" };
  const other = { chatId: "other", sessionId: "elsewhere" };
  const overview: ChatHistoryOverview = {
    chats: [makeChat({ id: "master" })],
    conversations: [
      makeConversation({ id: "main", chatId: "master" }),
      makeConversation({ id: "topic", chatId: "master", kind: "topic" }),
    ],
    runs: [
      { ...other, status: "running" },
      { ...main, status: "running", quiet: true },
    ],
    requests: [other],
  };
  const status = (changes: Partial<ChatHistoryOverview>) =>
    masterChatStatus({ ...overview, ...changes }, "master", {});
  assert.equal(status({}), undefined);
  assert.equal(status({ requests: [topic] }), "waiting_user");
  assert.equal(status({ runs: [{ ...topic, status: "running" }] }), "running");
  assert.equal(
    status({
      runs: [{ ...main, status: "running" }],
      requests: [topic],
    }),
    "running",
  );
  assert.equal(
    status({
      runs: [{ ...main, status: "running" }],
      requests: [main],
    }),
    "waiting_user",
  );
  for (const value of ["queued", "paused", "unknown", "waiting_user"]) {
    assert.equal(status({ runs: [{ ...main, status: value }] }), value);
  }
  assert.equal(
    status({
      runs: [
        { ...main, status: "queued", waiting: true, waitingBlocked: true },
      ],
    }),
    "waiting_blocked",
  );
});

test("Master clears its unread indicator on local or synced read and ignores background events", () => {
  const main = makeConversation({
    id: "main",
    chatId: "master",
    unreadSequence: 3,
  });
  const overview = {
    chats: [],
    runs: [],
    requests: [],
    conversations: [
      main,
      makeConversation({
        id: "bg",
        chatId: "master",
        unreadSequence: 9,
        backgroundOnly: true,
      }),
      makeConversation({ id: "old", chatId: "legacy", unreadSequence: 7 }),
    ],
  };
  assert.equal(masterChatStatus(overview, "master", {}), "unread");
  assert.equal(masterChatStatus(overview, "master", { main: 3 }), undefined);
  main.readSequence = 3;
  assert.equal(masterChatStatus(overview, "master", {}), undefined);
});

test("masterMainThreadStatus reflects only Master's main thread and ignores background topic runs", () => {
  const main = { chatId: "master", sessionId: "main" };
  const topic = { chatId: "master", sessionId: "topic-1" };
  const base: ChatHistoryOverview = {
    chats: [makeChat({ id: "master" })],
    conversations: [
      makeConversation({ id: "main", chatId: "master" }),
      makeConversation({
        id: "topic-1",
        chatId: "master",
        kind: "topic",
        unreadSequence: 5,
      }),
    ],
    runs: [{ ...topic, status: "running" }],
    requests: [topic],
  };
  assert.equal(masterMainThreadStatus(base, "master", {}), undefined);
  assert.equal(
    masterMainThreadStatus(
      { ...base, runs: [{ ...main, status: "running" }] },
      "master",
      {},
    ),
    "running",
  );
  assert.equal(
    masterMainThreadStatus(
      {
        ...base,
        conversations: [
          makeConversation({ id: "main", chatId: "master", unreadSequence: 2 }),
        ],
      },
      "master",
      {},
    ),
    "unread",
  );
});

test("preferredMainChat excludes sharedScope, prefers non-localOnly, and prioritizes foreground main session", () => {
  const chats: Chat[] = [
    makeChat({
      id: "c-shared",
      sharedScope: { hubId: "h1", spaceId: "s1" },
      updatedAt: "2026-12-23T09:00:00Z",
    }),
    makeChat({
      id: "c-local-main",
      localOnly: true,
      updatedAt: "2026-12-23T08:00:00Z",
    }),
    makeChat({
      id: "c-topic-only-newer",
      updatedAt: "2026-12-20T00:00:00Z",
    }),
    makeChat({
      id: "c-main-older",
      updatedAt: "2026-11-18T00:00:00Z",
    }),
  ];
  const conversations: Conversation[] = [
    makeConversation({ id: "s-shared", chatId: "c-shared", kind: "main" }),
    makeConversation({ id: "s-local", chatId: "c-local-main", kind: "main" }),
    makeConversation({ id: "s-topic", chatId: "c-topic-only-newer", kind: "topic" }),
    makeConversation({ id: "s-main", chatId: "c-main-older", kind: "main" }),
  ];
  assert.equal(
    preferredMainChat({ chats, conversations }, "agent-1")?.id,
    "c-main-older",
  );
  // Without a foreground main session, picks the newest non-localOnly direct user Chat.
  assert.equal(
    preferredMainChat(
      {
        chats,
        conversations: conversations.filter((c) => c.id !== "s-main"),
      },
      "agent-1",
    )?.id,
    "c-topic-only-newer",
  );
});
