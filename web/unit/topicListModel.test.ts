import assert from "node:assert/strict";
import { test } from "node:test";
import type { Chat, Conversation, Reference, Run } from "../src/api/types.gen.ts";
import {
  EMPTY_TOPIC_FACETS,
  buildActiveChatSummaries,
  buildReverseWaitingMap,
  buildUnifiedSessionSwitchGroups,
  classifyTopicState,
  countTopicFilters,
  estimateCompactTextWidth,
  extractRelatedReferences,
  hasActiveTopicFacets,
  matchesTopicFacets,
  matchesTopicFilter,
  resolveChatStripDensity,
  recentUnclearedTopic,
  resolveDefaultSendChatId,
  shouldDefaultAggregateTopics,
  summarizeTopicDiff,
} from "../src/features/chat/topicListModel.ts";

test("classifyTopicState aligns active, running, and cleared semantics with AgentSidebar", () => {
  // Never-cleared completed read topic stays active and clearable.
  const activeIdle = classifyTopicState({
    sessionId: "t1",
    conversation: { id: "t1", unreadSequence: 5 },
    latestStatus: "completed",
    liveRuns: [],
    pendingCount: 0,
    pinned: false,
    hasDraft: false,
    readCursors: { t1: 5 },
    clearedCursors: {},
  });
  assert.equal(activeIdle.lifecycle, "active");
  assert.equal(activeIdle.cleared, false);
  assert.equal(activeIdle.canClear, true);
  assert.equal(matchesTopicFilter(activeIdle, "active"), true);
  assert.equal(matchesTopicFilter(activeIdle, "cleared"), false);

  // Cleared cursor covering unreadSequence marks read-and-idle topic cleared.
  const cleared = classifyTopicState({
    sessionId: "t1",
    conversation: { id: "t1", unreadSequence: 5 },
    latestStatus: "completed",
    liveRuns: [],
    pendingCount: 0,
    pinned: false,
    hasDraft: false,
    readCursors: { t1: 5 },
    clearedCursors: { t1: 5 },
  });
  assert.equal(cleared.lifecycle, "cleared");
  assert.equal(cleared.cleared, true);
  assert.equal(cleared.canClear, false);
  assert.equal(matchesTopicFilter(cleared, "cleared"), true);
  assert.equal(matchesTopicFilter(cleared, "active"), false);

  // New unread reply resurrects a previously cleared topic.
  const resurrected = classifyTopicState({
    sessionId: "t1",
    conversation: { id: "t1", unreadSequence: 6 },
    latestStatus: "completed",
    liveRuns: [],
    pendingCount: 0,
    pinned: false,
    hasDraft: false,
    readCursors: { t1: 5 },
    clearedCursors: { t1: 5 },
  });
  assert.equal(resurrected.lifecycle, "unread");
  assert.equal(resurrected.cleared, false);
  assert.equal(resurrected.unread, true);
  assert.equal(resurrected.canClear, false);

  // Pinned topic is never classified as cleared or clearable.
  const pinned = classifyTopicState({
    sessionId: "t2",
    conversation: { id: "t2", unreadSequence: 3 },
    latestStatus: "completed",
    liveRuns: [],
    pendingCount: 0,
    pinned: true,
    hasDraft: false,
    readCursors: { t2: 3 },
    clearedCursors: { t2: 3 },
  });
  assert.equal(pinned.cleared, false);
  assert.equal(pinned.canClear, false);

  // Running, waiting_user, and queued are grouped under running filter.
  const waiting = classifyTopicState({
    sessionId: "t3",
    conversation: { id: "t3", unreadSequence: 2 },
    latestStatus: "running",
    liveRuns: [{ status: "running" }],
    pendingCount: 1,
    pinned: false,
    hasDraft: false,
    readCursors: { t3: 2 },
    clearedCursors: {},
  });
  assert.equal(waiting.lifecycle, "waiting_user");
  assert.equal(waiting.runningLike, true);
  assert.equal(matchesTopicFilter(waiting, "running"), true);

  const queued = classifyTopicState({
    sessionId: "t4",
    conversation: { id: "t4", unreadSequence: 1 },
    latestStatus: "queued",
    liveRuns: [{ status: "queued" }],
    pendingCount: 0,
    pinned: false,
    hasDraft: false,
    readCursors: { t4: 1 },
    clearedCursors: {},
  });
  assert.equal(queued.lifecycle, "queued");
  assert.equal(queued.runningLike, true);

  const counts = countTopicFilters([activeIdle, cleared, waiting, queued]);
  assert.deepEqual(counts, { all: 4, active: 3, running: 2, cleared: 1 });
});

test("classifyTopicState treats backgroundOnly sessions as quiet and matches AgentSidebar promotions", () => {
  // Completed quiet/backgroundOnly session (e.g. unpromoted actionable or silent automation)
  // is not in AgentSidebar and must not show as "active" or clearable.
  const quietDone = classifyTopicState({
    sessionId: "bg-1",
    conversation: {
      id: "bg-1",
      unreadSequence: 0,
      messageAt: "",
      backgroundOnly: true,
    },
    latestStatus: "completed",
    liveRuns: [],
    pendingCount: 0,
    pinned: false,
    hasDraft: false,
    readCursors: {},
    clearedCursors: {},
  });
  assert.equal(quietDone.lifecycle, "quiet");
  assert.equal(quietDone.quiet, true);
  assert.equal(quietDone.cleared, false);
  assert.equal(quietDone.canClear, false);
  assert.equal(matchesTopicFilter(quietDone, "all"), true);
  assert.equal(matchesTopicFilter(quietDone, "active"), false);
  assert.equal(matchesTopicFilter(quietDone, "running"), false);
  assert.equal(matchesTopicFilter(quietDone, "cleared"), false);

  // Even if a stale clearedSequence exists on a backgroundOnly session, it stays quiet.
  const quietWithStaleClear = classifyTopicState({
    sessionId: "bg-1",
    conversation: {
      id: "bg-1",
      unreadSequence: 0,
      clearedSequence: 1,
      messageAt: "",
      backgroundOnly: true,
    },
    latestStatus: "completed",
    liveRuns: [],
    pendingCount: 0,
    pinned: false,
    hasDraft: false,
    readCursors: {},
    clearedCursors: { "bg-1": 1 },
  });
  assert.equal(quietWithStaleClear.lifecycle, "quiet");
  assert.equal(quietWithStaleClear.quiet, true);
  assert.equal(quietWithStaleClear.cleared, false);
  assert.equal(quietWithStaleClear.canClear, false);

  // Pinning, drafting, or watching promotes a backgroundOnly session into sidebar-active scope.
  const quietPinned = classifyTopicState({
    sessionId: "bg-1",
    conversation: {
      id: "bg-1",
      unreadSequence: 0,
      messageAt: "",
      backgroundOnly: true,
    },
    latestStatus: "completed",
    liveRuns: [],
    pendingCount: 0,
    pinned: true,
    hasDraft: false,
  });
  assert.equal(quietPinned.lifecycle, "active");
  assert.equal(quietPinned.quiet, false);
  assert.equal(quietPinned.canClear, false);
  assert.equal(matchesTopicFilter(quietPinned, "active"), true);

  const quietWatched = classifyTopicState({
    sessionId: "bg-2",
    conversation: {
      id: "bg-2",
      unreadSequence: 0,
      messageAt: "",
      backgroundOnly: true,
    },
    latestStatus: "completed",
    liveRuns: [],
    pendingCount: 0,
    pinned: false,
    hasDraft: false,
    hasActiveWatch: true,
    clearedCursors: { "bg-2": 1 },
  });
  assert.equal(quietWatched.lifecycle, "active");
  assert.equal(quietWatched.quiet, false);
  assert.equal(quietWatched.cleared, false);
  assert.equal(quietWatched.canClear, false);
  assert.equal(matchesTopicFilter(quietWatched, "active"), true);

  // Quiet run currently executing shows as running in Running/All, not Active in sidebar.
  const quietRunning = classifyTopicState({
    sessionId: "bg-3",
    conversation: {
      id: "bg-3",
      unreadSequence: 0,
      messageAt: "",
      backgroundOnly: true,
    },
    latestStatus: "running",
    liveRuns: [{ status: "running", quiet: true, localDelegation: true }],
    pendingCount: 0,
    pinned: false,
    hasDraft: false,
    delegationSettings: { defaultPolicy: "none", visibility: "silent" },
  });
  assert.equal(quietRunning.lifecycle, "running");
  assert.equal(quietRunning.runningLike, true);
  assert.equal(quietRunning.quiet, true);
  assert.equal(matchesTopicFilter(quietRunning, "running"), true);
  assert.equal(matchesTopicFilter(quietRunning, "active"), false);

  // Same local delegation in "running" visibility mode promotes to sidebar-active while running.
  const visibleRunning = classifyTopicState({
    sessionId: "bg-3",
    conversation: {
      id: "bg-3",
      unreadSequence: 0,
      messageAt: "",
      backgroundOnly: true,
    },
    latestStatus: "running",
    liveRuns: [{ status: "running", quiet: true, localDelegation: true }],
    pendingCount: 0,
    pinned: false,
    hasDraft: false,
    delegationSettings: { defaultPolicy: "none", visibility: "running" },
  });
  assert.equal(visibleRunning.lifecycle, "running");
  assert.equal(visibleRunning.quiet, false);
  assert.equal(matchesTopicFilter(visibleRunning, "active"), true);

  // Server readSequence and explicit 0 cleared cursor align with AgentSidebar & autoClear.
  const readOnOtherDevice = classifyTopicState({
    sessionId: "fg-read",
    conversation: {
      id: "fg-read",
      unreadSequence: 10,
      readSequence: 10,
      messageAt: "2026-12-15T10:00:00Z",
    },
    latestStatus: "completed",
    liveRuns: [],
    pendingCount: 0,
    pinned: false,
    hasDraft: false,
    readCursors: {},
    clearedCursors: {},
  });
  assert.equal(readOnOtherDevice.unread, false);
  assert.equal(readOnOtherDevice.lifecycle, "active");
  assert.equal(readOnOtherDevice.canClear, true);

  const restoredZeroSeq = classifyTopicState({
    sessionId: "fg-opening",
    conversation: {
      id: "fg-opening",
      unreadSequence: 0,
      messageAt: "2026-12-15T10:00:00Z",
    },
    latestStatus: "completed",
    liveRuns: [],
    pendingCount: 0,
    pinned: false,
    hasDraft: false,
    readCursors: {},
    clearedCursors: { "fg-opening": 0 },
  });
  assert.equal(restoredZeroSeq.cleared, false);
  assert.equal(restoredZeroSeq.lifecycle, "active");

  const counts = countTopicFilters([
    quietDone,
    quietRunning,
    quietPinned,
    readOnOtherDevice,
  ]);
  assert.deepEqual(counts, { all: 4, active: 2, running: 1, cleared: 0 });
});

test("summarizeTopicDiff prefers reported turnDiff and deduplicates paths across runs", () => {
  const root = { id: "r1", path: "/repo", name: "repo" };
  const runs = [
    {
      turnDiff: {
        root,
        reported: true,
        files: [
          { path: "internal/auth/session.go", status: "modified", additions: 10, deletions: 4 },
        ],
      },
      changes: [
        {
          root,
          files: [{ path: "ignored.go", status: "added", additions: 99, deletions: 0 }],
        },
      ],
    },
    {
      changes: [
        {
          root,
          files: [
            { path: "internal/auth/session.go", status: "modified", additions: 5, deletions: 2 },
            { path: "internal/auth/lock.go", status: "added", additions: 20, deletions: 0 },
          ],
        },
      ],
    },
  ] as unknown as Pick<Run, "turnDiff" | "changes">[];

  const diff = summarizeTopicDiff(runs);
  assert.deepEqual(diff, {
    files: 2,
    additions: 35,
    deletions: 6,
    paths: ["internal/auth/session.go", "internal/auth/lock.go"],
  });
});

test("shouldDefaultAggregateTopics enables unified all-sessions view for agents with active chats", () => {
  assert.equal(
    shouldDefaultAggregateTopics({
      chat: { source: "user" },
      hasDelegationSource: false,
      activeChatCount: 2,
    }),
    true,
  );
  assert.equal(
    shouldDefaultAggregateTopics({
      chat: { source: "" },
      hasDelegationSource: false,
      activeChatCount: 3,
    }),
    true,
  );
  assert.equal(
    shouldDefaultAggregateTopics({
      chat: { source: "user" },
      hasDelegationSource: false,
      activeChatCount: 1,
    }),
    true,
  );
  assert.equal(
    shouldDefaultAggregateTopics({
      chat: { source: "user" },
      hasDelegationSource: false,
      activeChatCount: 0,
    }),
    false,
  );
  assert.equal(
    shouldDefaultAggregateTopics({
      chat: undefined,
      hasDelegationSource: false,
      activeChatCount: 2,
    }),
    true,
  );
  assert.equal(
    shouldDefaultAggregateTopics({
      chat: { source: "user", channel: "feishu" },
      hasDelegationSource: false,
      activeChatCount: 1,
    }),
    false,
  );
  assert.equal(
    shouldDefaultAggregateTopics({
      chat: { source: "user", channel: "feishu" },
      hasDelegationSource: false,
      activeChatCount: 2,
    }),
    true,
  );
  assert.equal(
    shouldDefaultAggregateTopics({
      chat: { source: "user" },
      hasDelegationSource: true,
      activeChatCount: 1,
    }),
    false,
  );
  assert.equal(
    shouldDefaultAggregateTopics({
      chat: { source: "user" },
      hasDelegationSource: true,
      activeChatCount: 2,
    }),
    true,
  );
});

test("buildReverseWaitingMap and extractRelatedReferences map topic links cleanly", () => {
  const reverse = buildReverseWaitingMap([
    {
      sessionId: "t6",
      runId: "r6",
      title: "Update iOS Keychain",
      status: "queued",
      waitingOn: [
        {
          runId: "r1",
          sessionId: "t1",
          chatId: "c1",
          agentId: "a1",
          title: "Refresh race",
          status: "waiting_user",
        },
      ],
    },
    {
      sessionId: "t7",
      runId: "r7",
      title: "Already completed",
      status: "completed",
      waitingOn: [
        {
          runId: "r1",
          sessionId: "t1",
          chatId: "c1",
          agentId: "a1",
          title: "Refresh race",
          status: "completed",
        },
      ],
    },
  ]);
  assert.deepEqual(reverse.get("t1"), [
    { sessionId: "t6", runId: "r6", title: "Update iOS Keychain" },
  ]);

  const refs: Reference[] = [
    { kind: "file", name: "session.go", path: "internal/auth/session.go" },
    { kind: "topic", id: "t10", name: "0-RTT handshake", path: "" },
    { kind: "topic", id: "t10", name: "0-RTT handshake", path: "" },
    { kind: "chat", id: "c2", name: "Hub v2", path: "" },
    { kind: "note", id: "n1", name: "Auth notes", path: "" },
  ];
  assert.deepEqual(
    extractRelatedReferences(refs, [
      { kind: "note", id: "n1", name: "Auth notes", path: "" },
    ]).map((r) => `${r.kind}:${r.id}`),
    ["topic:t10", "chat:c2"],
  );
});

test("buildActiveChatSummaries keeps current and active sibling chats with live counters", () => {
  const chats: Chat[] = [
    {
      id: "c1",
      agentId: "a1",
      title: "Auth refactor",
      source: "user",
      createdAt: "2026-12-04T01:00:00Z",
      updatedAt: "2026-12-04T02:00:00Z",
    },
    {
      id: "c2",
      agentId: "a1",
      title: "Hub v2",
      source: "user",
      createdAt: "2026-12-04T01:00:00Z",
      updatedAt: "2026-12-04T02:05:00Z",
    },
    {
      id: "c3",
      agentId: "a1",
      title: "Cleared archive",
      source: "user",
      createdAt: "2026-12-01T01:00:00Z",
      updatedAt: "2026-12-01T02:00:00Z",
    },
  ];
  const conversations: Conversation[] = [
    {
      id: "s1",
      chatId: "c1",
      agentId: "a1",
      kind: "topic",
      title: "Refresh",
      preview: "",
      messageAt: "2026-12-04T02:00:00Z",
      unreadSequence: 2,
    },
    {
      id: "s2",
      chatId: "c2",
      agentId: "a1",
      kind: "topic",
      title: "QUIC",
      preview: "",
      messageAt: "2026-12-04T02:05:00Z",
      unreadSequence: 4,
    },
    {
      id: "s3",
      chatId: "c3",
      agentId: "a1",
      kind: "topic",
      title: "Old",
      preview: "",
      messageAt: "2026-12-01T02:00:00Z",
      unreadSequence: 1,
      clearedSequence: 1,
    },
  ];

  const summaries = buildActiveChatSummaries({
    agentId: "a1",
    currentChatId: "c1",
    overview: {
      chats,
      conversations,
      runs: [{ chatId: "c2", sessionId: "s2", status: "running" }],
      requests: [{ chatId: "c1", sessionId: "s1" }],
    },
    readCursors: { s1: 1, s2: 4, s3: 1 },
    clearedCursors: { s3: 1 },
    openTabIds: new Set(["c1"]),
    titleOf: (c) => c.title,
    sourceLabelOf: () => "",
  });

  assert.deepEqual(
    summaries.map((s) => s.entry.chat.id),
    ["c2", "c1"],
  );
  const c1 = summaries.find((s) => s.entry.chat.id === "c1")!;
  const c2 = summaries.find((s) => s.entry.chat.id === "c2")!;
  assert.equal(c1.waitingCount, 1);
  assert.equal(c1.unreadCount, 1);
  assert.equal(c2.runningCount, 1);
});

test("resolveChatStripDensity compacts progressively while staying single-row", () => {
  assert.ok(estimateCompactTextWidth("全部会话") > estimateCompactTextWidth("Chat"));
  const zhFilters = [
    { label: "全部", count: 52 },
    { label: "活跃", count: 7 },
    { label: "运行中", count: 1 },
    { label: "已清理", count: 45 },
  ];
  const base = {
    showActiveChats: true,
    showFilters: true,
    hasFacetButton: true,
    hasSearch: true,
    filterOptions: zhFilters,
  };

  assert.equal(resolveChatStripDensity({ ...base, headerWidth: 960 }), "scope-full");
  assert.equal(resolveChatStripDensity({ ...base, headerWidth: 680 }), "scope-full");
  assert.equal(resolveChatStripDensity({ ...base, headerWidth: 460 }), "scope-compact");
  assert.equal(resolveChatStripDensity({ ...base, headerWidth: 380 }), "scope-icon");
  assert.equal(resolveChatStripDensity({ ...base, headerWidth: 310 }), "filters-icon");
  assert.equal(resolveChatStripDensity({ ...base, headerWidth: 230 }), "filters-icon-bare");

  // Without filters (draft / empty), scope always keeps its full readable label.
  assert.equal(
    resolveChatStripDensity({ ...base, showFilters: false, headerWidth: 320 }),
    "scope-full",
  );
});

test("matchesTopicFacets, resolveDefaultSendChatId, and buildUnifiedSessionSwitchGroups support unified sessions", () => {
  assert.equal(hasActiveTopicFacets(EMPTY_TOPIC_FACETS), false);
  const sample = { sourceGroup: "automation" as const, pinned: true, localOnly: false, chatId: "c-auto" };
  assert.equal(matchesTopicFacets(sample, EMPTY_TOPIC_FACETS), true);
  assert.equal(matchesTopicFacets(sample, { ...EMPTY_TOPIC_FACETS, source: "automation", pinnedOnly: true }), true);
  assert.equal(matchesTopicFacets(sample, { ...EMPTY_TOPIC_FACETS, source: "user" }), false);
  assert.equal(matchesTopicFacets(sample, { ...EMPTY_TOPIC_FACETS, localOnly: true }), false);
  assert.equal(matchesTopicFacets(sample, { ...EMPTY_TOPIC_FACETS, chatId: "c-other" }), false);

  const sendTarget = resolveDefaultSendChatId(
    [
      { id: "c-auto", agentId: "a1", source: "automation", createdAt: "2026-12-06T00:00:00Z", updatedAt: "2026-12-07T12:00:00Z" },
      { id: "c-bot", agentId: "a1", source: "channel", channel: "feishu", createdAt: "2026-12-06T00:00:00Z", updatedAt: "2026-12-07T13:00:00Z" },
      { id: "c-user-old", agentId: "a1", source: "user", createdAt: "2026-12-01T00:00:00Z", updatedAt: "2026-12-05T00:00:00Z" },
      { id: "c-user-new", agentId: "a1", source: "user", createdAt: "2026-12-02T00:00:00Z", updatedAt: "2026-12-07T10:00:00Z" },
    ],
    "a1",
    "c-bot",
  );
  assert.equal(sendTarget, "c-user-new");

  // With conversations provided, matches canonical main Chat selection:
  // prefers the non-localOnly direct user Chat that has a foreground main session.
  const canonicalSendTarget = resolveDefaultSendChatId(
    [
      { id: "c-user-old", agentId: "a1", source: "user", createdAt: "2026-12-01T00:00:00Z", updatedAt: "2026-12-05T00:00:00Z" },
      { id: "c-user-new", agentId: "a1", source: "user", createdAt: "2026-12-02T00:00:00Z", updatedAt: "2026-12-07T10:00:00Z" },
      { id: "c-local-main", agentId: "a1", source: "user", localOnly: true, createdAt: "2026-12-03T00:00:00Z", updatedAt: "2026-12-08T10:00:00Z" },
    ],
    "a1",
    "c-user-new",
    [
      { agentId: "a1", chatId: "c-user-old", kind: "main" },
      { agentId: "a1", chatId: "c-user-new", kind: "topic" },
      { agentId: "a1", chatId: "c-local-main", kind: "main" },
    ],
  );
  assert.equal(canonicalSendTarget, "c-user-old");

  const groups = buildUnifiedSessionSwitchGroups({
    agentId: "a1",
    currentChatId: "c1",
    pinnedIds: new Set(["s-main-1"]),
    readCursors: { "s-main-1": 1, "s-topic-2": 0 },
    openTabIds: new Set(["c1"]),
    titleOf: (c) => c.title,
    sourceLabelOf: () => "",
    overview: {
      chats: [
        { id: "c1", agentId: "a1", title: "日常长聊", source: "user", createdAt: "2026-12-01T00:00:00Z", updatedAt: "2026-12-07T10:00:00Z" },
        { id: "c2", agentId: "a1", title: "Chat", source: "user", createdAt: "2026-12-01T00:00:00Z", updatedAt: "2026-12-07T11:00:00Z" },
      ],
      conversations: [
        { id: "s-main-1", chatId: "c1", agentId: "a1", kind: "main", title: "日常长聊", preview: "hello", messageAt: "2026-12-07T10:00:00Z", unreadSequence: 1 },
        { id: "s-topic-2", chatId: "c2", agentId: "a1", kind: "topic", title: "构建排查", preview: "running", messageAt: "2026-12-07T11:00:00Z", unreadSequence: 2 },
      ],
      runs: [{ chatId: "c2", sessionId: "s-topic-2", status: "running" }],
      requests: [],
    },
  });
  assert.deepEqual(groups.pinned.map((x) => x.sessionId), ["s-main-1"]);
  assert.deepEqual(groups.live.map((x) => x.sessionId), ["s-topic-2"]);
  // Pinned main chat c1 is not duplicated in remaining chats list.
  assert.deepEqual(groups.chats.map((x) => x.chat.id), ["c2"]);
});

test("expand follows visit order, skipping missing, background and cleared topics", () => {
  const ids = ["missing", "background", "last", "older"];
  const items = [
    { id: "newest", kind: "topic", unreadSequence: 10 },
    { id: "older", kind: "main", unreadSequence: 5 },
    { id: "last", kind: "topic", unreadSequence: 3, clearedSequence: 3 },
    {
      id: "background",
      kind: "topic",
      backgroundOnly: true,
      unreadSequence: 4,
    },
  ] as Conversation[];
  assert.equal(recentUnclearedTopic(ids, items)?.id, "older");
  assert.equal(recentUnclearedTopic(ids, items, { last: 0 })?.id, "last");
  assert.equal(recentUnclearedTopic(ids, items, { older: 5 }), undefined);
  assert.equal(recentUnclearedTopic([], items), undefined);
});
