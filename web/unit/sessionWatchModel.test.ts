import assert from "node:assert/strict";
import test from "node:test";
import type { TFunction } from "i18next";
import type { Automation } from "../src/api/types.gen.ts";
import {
  formatSessionWatchLabel,
  formatSessionWatchRemaining,
  groupSessionWatches,
  isSessionWatch,
  isSessionWatchExpired,
} from "../src/features/chat/sessionWatchModel.ts";

const NOW = Date.parse("2026-12-10T12:00:00Z");

function makeAutomation(overrides: Partial<Automation> = {}): Automation {
  return {
    id: "auto-1",
    name: "Oncall Patrol",
    prompt: "Check alerts",
    enabled: true,
    sessionBound: true,
    trigger: {
      kind: "schedule",
      schedule: {
        intervalMinutes: 30,
        expiresAt: Math.floor(NOW / 1000) + 3600,
      },
    },
    destination: {
      mode: "session",
      agentId: "agent-1",
      chatId: "chat-1",
      sessionId: "sess-1",
    },
    createdAt: "2026-12-10T10:00:00Z",
    updatedAt: "2026-12-10T10:00:00Z",
    ...overrides,
  };
}

const mockT = ((key: string, params?: Record<string, unknown>) =>
  params ? `${key}:${JSON.stringify(params)}` : key) as unknown as TFunction;

test("isSessionWatch matches only sessionBound automations targeting a session", () => {
  assert.equal(isSessionWatch(makeAutomation()), true);
  assert.equal(
    isSessionWatch(makeAutomation({ sessionBound: false })),
    false,
  );
  assert.equal(
    isSessionWatch(
      makeAutomation({
        destination: { mode: "topic", agentId: "agent-1" },
      }),
    ),
    false,
  );
  assert.equal(
    isSessionWatch(
      makeAutomation({
        destination: { mode: "session", agentId: "agent-1", sessionId: "" },
      }),
    ),
    false,
  );
});

test("isSessionWatchExpired detects disabled watches whose expiresAt has passed", () => {
  const pastSec = Math.floor(NOW / 1000) - 60;
  const futureSec = Math.floor(NOW / 1000) + 60;

  assert.equal(
    isSessionWatchExpired(
      makeAutomation({
        enabled: false,
        trigger: { kind: "schedule", schedule: { expiresAt: pastSec } },
      }),
      NOW,
    ),
    true,
  );
  assert.equal(
    isSessionWatchExpired(
      makeAutomation({
        enabled: true,
        trigger: { kind: "schedule", schedule: { expiresAt: pastSec } },
      }),
      NOW,
    ),
    false,
  );
  assert.equal(
    isSessionWatchExpired(
      makeAutomation({
        enabled: false,
        trigger: { kind: "schedule", schedule: { expiresAt: futureSec } },
      }),
      NOW,
    ),
    false,
  );
});

test("groupSessionWatches aggregates active, paused, and expired watches per session", () => {
  const pastSec = Math.floor(NOW / 1000) - 60;
  const futureSec = Math.floor(NOW / 1000) + 3600;
  const paused = makeAutomation({
    id: "w-paused",
    name: "Paused Watch",
    enabled: false,
    trigger: { kind: "schedule", schedule: { intervalMinutes: 15, expiresAt: futureSec } },
  });
  const active = makeAutomation({
    id: "w-active",
    name: "Active Watch",
    enabled: true,
    trigger: { kind: "schedule", schedule: { intervalMinutes: 30, expiresAt: futureSec } },
  });
  const expired = makeAutomation({
    id: "w-expired",
    name: "Expired Watch",
    enabled: false,
    destination: { mode: "session", agentId: "agent-1", chatId: "chat-1", sessionId: "sess-2" },
    trigger: { kind: "schedule", schedule: { intervalMinutes: 10, expiresAt: pastSec } },
  });
  const standing = makeAutomation({
    id: "standing-1",
    sessionBound: false,
    destination: { mode: "topic", agentId: "agent-1" },
  });

  const grouped = groupSessionWatches([paused, active, expired, standing], NOW);
  assert.equal(grouped.size, 2);

  const s1 = grouped.get("sess-1");
  assert.ok(s1);
  assert.equal(s1.activeCount, 1);
  assert.equal(s1.pausedCount, 1);
  assert.equal(s1.expiredCount, 0);
  assert.equal(s1.hasActive, true);
  assert.equal(s1.primaryWatch.id, "w-active");

  const s2 = grouped.get("sess-2");
  assert.ok(s2);
  assert.equal(s2.activeCount, 0);
  assert.equal(s2.pausedCount, 0);
  assert.equal(s2.expiredCount, 1);
  assert.equal(s2.hasActive, false);
  assert.equal(s2.primaryWatch.id, "w-expired");
});

test("formatSessionWatchLabel summarizes active, paused, and expired watches", () => {
  const pastSec = Math.floor(NOW / 1000) - 60;
  const futureSec = Math.floor(NOW / 1000) + 3600;

  const activeMap = groupSessionWatches(
    [
      makeAutomation({ id: "w1", name: "Oncall", enabled: true }),
      makeAutomation({ id: "w2", name: "Deploy", enabled: false }),
    ],
    NOW,
  );
  assert.equal(
    formatSessionWatchLabel(activeMap.get("sess-1"), mockT),
    'agents.watchActiveNamed:{"name":"Oncall"}',
  );

  const pausedMap = groupSessionWatches(
    [
      makeAutomation({
        id: "w2",
        name: "Deploy",
        enabled: false,
        trigger: { kind: "schedule", schedule: { expiresAt: futureSec } },
      }),
    ],
    NOW,
  );
  assert.equal(
    formatSessionWatchLabel(pausedMap.get("sess-1"), mockT),
    'agents.watchPausedNamed:{"name":"Deploy"}',
  );

  const expiredMap = groupSessionWatches(
    [
      makeAutomation({
        id: "w3",
        name: "Nightly",
        enabled: false,
        trigger: { kind: "schedule", schedule: { expiresAt: pastSec } },
      }),
    ],
    NOW,
  );
  assert.equal(
    formatSessionWatchLabel(expiredMap.get("sess-1"), mockT),
    'agents.watchExpiredNamed:{"name":"Nightly"}',
  );
  assert.equal(formatSessionWatchLabel(undefined, mockT), "");
});

test("formatSessionWatchRemaining returns null once target time is reached or passed", () => {
  const nowSec = Math.floor(NOW / 1000);
  assert.equal(formatSessionWatchRemaining(nowSec - 540, NOW), null);
  assert.equal(formatSessionWatchRemaining(nowSec, NOW), null);
  assert.equal(formatSessionWatchRemaining(nowSec, NOW - 400), null);
  assert.equal(formatSessionWatchRemaining(nowSec + 1, NOW), "1s");
  assert.equal(formatSessionWatchRemaining(nowSec + 45, NOW), "45s");
  assert.equal(formatSessionWatchRemaining(nowSec + 60, NOW), "1m");
  assert.equal(formatSessionWatchRemaining(nowSec + 21 * 60, NOW), "21m");
  assert.equal(formatSessionWatchRemaining(nowSec + 2 * 3600, NOW), "2h");
  assert.equal(formatSessionWatchRemaining(nowSec + 2 * 3600 + 15 * 60, NOW), "2h 15m");
});
