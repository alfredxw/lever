import assert from "node:assert/strict";
import test from "node:test";
import {
  DAY_MS,
  HOUR_MS,
  MINUTE_MS,
  autoClearRemainingDisplay,
  collectOpenSessionIds,
  conversationAutoClearBaseMs,
  evaluateAutoClear,
  hasSidebarActivity,
  isConversationCleared,
  noticeMinuteOptionsForMinutes,
  resolveAutoClearNoticeMinutes,
  type AutoClearCandidate,
} from "../src/features/agents/autoClear.ts";

const NOW = Date.parse("2026-12-01T12:00:00Z");

function makeCandidate(
  overrides: Partial<AutoClearCandidate> = {},
): AutoClearCandidate {
  return {
    id: "sess-1",
    unreadSequence: 10,
    clearedSequence: 0,
    unread: false,
    hasActiveOrWaitingRun: false,
    hasPausedOrQueuedRun: false,
    pending: false,
    hasDraft: false,
    pinned: false,
    openInTab: false,
    lastActiveAtMs: NOW - 2.5 * DAY_MS,
    ...overrides,
  };
}

test("noticeMinuteOptionsForMinutes returns strictly shorter lead-time options", () => {
  assert.deepEqual(noticeMinuteOptionsForMinutes(1440), [null, 360, 720]);
  assert.deepEqual(noticeMinuteOptionsForMinutes(4320), [null, 1440, 2880]);
  assert.deepEqual(noticeMinuteOptionsForMinutes(10080), [null, 1440, 2880, 4320]);
  assert.deepEqual(noticeMinuteOptionsForMinutes(20160), [null, 1440, 2880, 4320]);
});

test("resolveAutoClearNoticeMinutes clamps incompatible preferences and preserves explicit off", () => {
  assert.equal(resolveAutoClearNoticeMinutes(null, 1440), null);
  assert.equal(resolveAutoClearNoticeMinutes(4320, null), null);
  assert.equal(resolveAutoClearNoticeMinutes(1440, null), null);
  // Default 24h clamps gently to 6h when switching to 1 day.
  assert.equal(resolveAutoClearNoticeMinutes(1440, 1440), 360);
  // 12h stays valid for 1 day, and upgrades to 24h when switching to 3 days.
  assert.equal(resolveAutoClearNoticeMinutes(1440, 720), 720);
  assert.equal(resolveAutoClearNoticeMinutes(4320, 720), 1440);
  assert.equal(resolveAutoClearNoticeMinutes(4320, 360), 1440);
  // 72h (3d) clamps to 48h (2d) when switching from 7 days down to 3 days.
  assert.equal(resolveAutoClearNoticeMinutes(4320, 4320), 2880);
  assert.equal(resolveAutoClearNoticeMinutes(10080, 4320), 4320);
});

test("evaluateAutoClear is completely disabled when autoClearMinutes is null", () => {
  const result = evaluateAutoClear(
    makeCandidate({ lastActiveAtMs: NOW - 30 * DAY_MS }),
    { autoClearMinutes: null, noticeMinutes: 1440, nowMs: NOW },
  );
  assert.equal(result.phase, "protected");
});

test("evaluateAutoClear transitions through active -> warning -> due", () => {
  const opts = { autoClearMinutes: 4320 as const, noticeMinutes: 1440 as const, nowMs: NOW };

  // 1 day idle -> 2 days remaining (> 24h notice) => active
  const active = evaluateAutoClear(
    makeCandidate({ lastActiveAtMs: NOW - 1 * DAY_MS }),
    opts,
  );
  assert.equal(active.phase, "active");
  assert.equal(active.remainingMs, 2 * DAY_MS);

  // 2.5 days idle -> 12h remaining (<= 24h notice) => warning
  const warning = evaluateAutoClear(
    makeCandidate({ lastActiveAtMs: NOW - 2.5 * DAY_MS }),
    opts,
  );
  assert.equal(warning.phase, "warning");
  assert.equal(warning.remainingMs, 12 * HOUR_MS);

  // Exactly at notice boundary (2 days idle -> 24h remaining) => warning
  const boundary = evaluateAutoClear(
    makeCandidate({ lastActiveAtMs: NOW - 2 * DAY_MS }),
    opts,
  );
  assert.equal(boundary.phase, "warning");
  assert.equal(boundary.remainingMs, 24 * HOUR_MS);

  // 3 days idle -> due
  const due = evaluateAutoClear(
    makeCandidate({ lastActiveAtMs: NOW - 3 * DAY_MS }),
    opts,
  );
  assert.equal(due.phase, "due");
  assert.equal(due.remainingMs, 0);
});

test("evaluateAutoClear skips warning stage when noticeMinutes is null", () => {
  const opts = { autoClearMinutes: 4320 as const, noticeMinutes: null, nowMs: NOW };
  assert.equal(
    evaluateAutoClear(makeCandidate({ lastActiveAtMs: NOW - 2.9 * DAY_MS }), opts)
      .phase,
    "active",
  );
  assert.equal(
    evaluateAutoClear(makeCandidate({ lastActiveAtMs: NOW - 3 * DAY_MS }), opts)
      .phase,
    "due",
  );
});

test("evaluateAutoClear protects every safety guardrail even when past due", () => {
  const opts = { autoClearMinutes: 1440 as const, noticeMinutes: 360 as const, nowMs: NOW };
  const base = { lastActiveAtMs: NOW - 10 * DAY_MS };

  const protectedCases: [string, Partial<AutoClearCandidate>][] = [
    ["already cleared", { unreadSequence: 5, clearedSequence: 5 }],
    ["no foreground activity", { unreadSequence: 0, clearedSequence: 0 }],
    ["unread", { unread: true }],
    ["active or waiting run", { hasActiveOrWaitingRun: true }],
    ["paused or queued run", { hasPausedOrQueuedRun: true }],
    ["pending request", { pending: true }],
    ["protected attention card", { hasProtectedAttention: true }],
    ["unsent draft", { hasDraft: true }],
    ["active session watch", { hasActiveWatch: true }],
    ["pinned", { pinned: true }],
    ["open in workspace tab", { openInTab: true }],
    ["missing timestamp", { lastActiveAtMs: 0 }],
  ];

  for (const [label, patch] of protectedCases) {
    const result = evaluateAutoClear(makeCandidate({ ...base, ...patch }), opts);
    assert.equal(result.phase, "protected", `expected protected for: ${label}`);
  }
});

test("conversationAutoClearBaseMs ignores sibling Chat updatedAt when session has own timestamps and honors local touch", () => {
  const oldTopic = {
    createdAt: "2026-11-20T00:00:00Z",
    messageAt: "2026-11-20T01:00:00Z",
    finishedAt: "2026-11-20T01:05:00Z",
  };
  const activeParentChat = {
    createdAt: "2026-11-20T00:00:00Z",
    updatedAt: "2026-12-01T11:00:00Z",
  };

  // Sibling topic activity updating parent chat.updatedAt must not extend oldTopic's idle clock.
  assert.equal(
    conversationAutoClearBaseMs(oldTopic, activeParentChat),
    Date.parse("2026-11-20T01:05:00Z"),
  );

  // Local touch (read / view / restore / tab close / unpin) resets the rolling clock.
  const touched = Date.parse("2026-11-30T10:00:00Z");
  assert.equal(
    conversationAutoClearBaseMs(oldTopic, activeParentChat, touched),
    touched,
  );

  // Fallback to chat timestamps only when session lacks its own timestamps.
  assert.equal(
    conversationAutoClearBaseMs({ messageAt: "" }, activeParentChat),
    Date.parse("2026-12-01T11:00:00Z"),
  );
});

test("collectOpenSessionIds captures main chats, topic tabs, inline expanded topics, and selected session", () => {
  const conversations = [
    { id: "main-1", chatId: "chat-1", kind: "main" },
    { id: "topic-1", chatId: "chat-1", kind: "topic" },
    { id: "topic-2", chatId: "chat-1", kind: "topic" },
    { id: "main-2", chatId: "chat-2", kind: "main" },
  ];
  const workspaces = {
    "agent-1": {
      tabs: [
        { kind: "chat", id: "chat-1", expandedTopicId: "topic-1" },
        { kind: "topic", topic: { sessionId: "topic-2" } },
        { kind: "files", id: "files:agent-1" },
      ],
    },
  };

  const open = collectOpenSessionIds(workspaces, conversations, "selected-extra");
  assert.deepEqual(
    Array.from(open).sort(),
    ["main-1", "selected-extra", "topic-1", "topic-2"],
  );
  assert.equal(open.has("main-2"), false);
});

test("autoClearRemainingDisplay formats soon, hours, and days cleanly", () => {
  assert.deepEqual(autoClearRemainingDisplay(30 * 60 * 1000), { unit: "soon" });
  assert.deepEqual(autoClearRemainingDisplay(1 * HOUR_MS), {
    unit: "hours",
    count: 1,
  });
  assert.deepEqual(autoClearRemainingDisplay(6.2 * HOUR_MS), {
    unit: "hours",
    count: 6,
  });
  assert.deepEqual(autoClearRemainingDisplay(23.8 * HOUR_MS), {
    unit: "days",
    count: 1,
  });
  assert.deepEqual(autoClearRemainingDisplay(24 * HOUR_MS), {
    unit: "days",
    count: 1,
  });
  assert.deepEqual(autoClearRemainingDisplay(48 * HOUR_MS), {
    unit: "days",
    count: 2,
  });
  assert.deepEqual(autoClearRemainingDisplay(72 * HOUR_MS), {
    unit: "days",
    count: 3,
  });
});

test("hasSidebarActivity and isConversationCleared keep unreadSequence=0 standalone topics visible until cleared with floor 1", () => {
  const splitTopic = {
    unreadSequence: 0,
    messageAt: "2026-12-01T10:00:00Z",
    backgroundOnly: false,
  };
  const quietTopic = {
    unreadSequence: 0,
    messageAt: "",
    backgroundOnly: true,
  };
  const emptyLegacy = {
    unreadSequence: 0,
    messageAt: "",
  };

  assert.equal(hasSidebarActivity(splitTopic), true);
  assert.equal(hasSidebarActivity(quietTopic), false);
  assert.equal(hasSidebarActivity(emptyLegacy), false);

  assert.equal(isConversationCleared(splitTopic, undefined), false);
  assert.equal(isConversationCleared(splitTopic, 0), false);
  assert.equal(isConversationCleared(splitTopic, 1), true);
  assert.equal(isConversationCleared({ unreadSequence: 5 }, 5), true);
  assert.equal(isConversationCleared({ unreadSequence: 6 }, 5), false);

  const opts = { autoClearMinutes: 4320 as const, noticeMinutes: 1440 as const, nowMs: NOW };
  assert.equal(
    evaluateAutoClear(
      makeCandidate({
        unreadSequence: 0,
        clearedSequence: 0,
        hasForegroundActivity: true,
        lastActiveAtMs: NOW - 4 * DAY_MS,
      }),
      opts,
    ).phase,
    "due",
  );
  assert.equal(
    evaluateAutoClear(
      makeCandidate({
        unreadSequence: 0,
        clearedSequence: 1,
        hasForegroundActivity: true,
        lastActiveAtMs: NOW - 4 * DAY_MS,
      }),
      opts,
    ).phase,
    "protected",
  );
});

test("minute-level auto-clear (10m) and Host readAt baseline work cleanly", () => {
  assert.deepEqual(noticeMinuteOptionsForMinutes(10), [null, 3]);
  assert.equal(resolveAutoClearNoticeMinutes(10, 1440), 3);
  assert.equal(resolveAutoClearNoticeMinutes(10, null), null);

  const opts = { autoClearMinutes: 10 as const, noticeMinutes: 3 as const, nowMs: NOW };
  // 5m idle -> 5m remaining (> 3m notice) -> active
  assert.equal(
    evaluateAutoClear(makeCandidate({ lastActiveAtMs: NOW - 5 * MINUTE_MS }), opts).phase,
    "active",
  );
  // 8m idle -> 2m remaining (<= 3m notice) -> warning
  assert.equal(
    evaluateAutoClear(makeCandidate({ lastActiveAtMs: NOW - 8 * MINUTE_MS }), opts).phase,
    "warning",
  );
  // 10m idle -> due
  assert.equal(
    evaluateAutoClear(makeCandidate({ lastActiveAtMs: NOW - 10 * MINUTE_MS }), opts).phase,
    "due",
  );

  // Server-synced readAt advances the rolling baseline across devices.
  const readAt = Date.parse("2026-12-01T11:55:00Z");
  assert.equal(
    conversationAutoClearBaseMs(
      {
        createdAt: "2026-11-20T00:00:00Z",
        messageAt: "2026-11-20T01:00:00Z",
        finishedAt: "2026-11-20T01:05:00Z",
        readAt,
      },
      undefined,
    ),
    readAt,
  );
});
