import assert from "node:assert/strict";
import { test } from "node:test";
import { QueryClient, QueryObserver } from "@tanstack/react-query";
import type { PeerUsageOverview } from "../src/api/hub.gen.ts";
import type { ProviderInfo, ProviderUsage } from "../src/api/types.gen.ts";
import {
  createCachedProviderUsagesStore,
  peerUsageOverviewQueryKey,
  providerUsageQueryKey,
} from "../src/features/usage/cachedProviderUsages.ts";
import {
  deduplicateHostSubscriptions,
  deduplicateSingleHostSubscriptions,
  findDuplicateAccountSiblings,
  formatSubscriptionMeta,
  formatUsageRingTitle,
  groupSubscriptionsByProvider,
  hostIssueFailedSubscriptions,
  hostIssueSeverity,
  isSameSubscriptionPool,
  isUsageLimitFailure,
  liveUsageWindows,
  normalizeUsageResponse,
  peerUsageToSubscriptions,
  pickBestAlternativeAccount,
  resolveSidebarTriggerUsage,
  resolveSubscriptions,
  selectSidebarSummaryRings,
  selectSummaryWindows,
  subscriptionCollisionTag,
  subscriptionRemainingPercent,
  summarizeUsageRing,
  usageSources,
  visibleOtherHostIssues,
  type HostUsageSnapshot,
} from "../src/features/runtime/subscriptionUsageModel.ts";
import {
  pruneCachedPeerUsage,
  readCachedPeerUsage,
  writeCachedPeerUsage,
} from "../src/features/usage/peerUsageCache.ts";

function providerInfo(overrides: Partial<ProviderInfo>): ProviderInfo {
  return {
    id: "codex",
    pluginId: "lever.codex",
    contributionId: "codex",
    type: "codex",
    name: "Codex",
    command: "",
    args: [],
    enabled: true,
    available: true,
    path: "/usr/local/bin/codex",
    version: "0.144.6",
    installed: true,
    reportsUsage: true,
    auth: "cli",
    capabilities: {
      modes: [],
      approvals: true,
      questions: true,
      images: true,
      mcp: true,
      directoryContext: true,
    },
    ...overrides,
  };
}

test("normalizeUsageResponse accepts both ProviderUsage and legacy UsageWindow arrays", () => {
  const win = { id: "primary", minutes: 300, usedPercent: 40 };
  assert.deepEqual(normalizeUsageResponse(undefined), undefined);
  assert.deepEqual(normalizeUsageResponse(null), { windows: [] });
  assert.deepEqual(normalizeUsageResponse([win]), { windows: [win] });
  assert.deepEqual(
    normalizeUsageResponse({
      windows: [win],
      sampledAt: "2026-11-25T07:00:00Z",
      stale: true,
    }),
    {
      windows: [win],
      sampledAt: "2026-11-25T07:00:00Z",
      stale: true,
    },
  );
});

test("liveUsageWindows drops already-reset windows while keeping active and reset-free ones", () => {
  const now = Date.parse("2026-11-25T10:00:00Z");
  const windows = liveUsageWindows(
    [
      { id: "past", usedPercent: 95, resetsAt: "2026-11-25T09:59:00Z" },
      { id: "exact", usedPercent: 80, resetsAt: "2026-11-25T10:00:00Z" },
      { id: "future", usedPercent: 30, resetsAt: "2026-11-25T12:00:00Z" },
      { id: "none", usedPercent: 10 },
    ],
    now,
  );
  assert.deepEqual(
    windows.map((w) => w.id),
    ["future", "none"],
  );
});

test("resolveSubscriptions unifies loading, stale, error, and empty semantics across providers", () => {
  const now = Date.parse("2026-11-25T10:00:00Z");
  const codex = providerInfo({ id: "codex", type: "codex", name: "Codex" });
  const claude = providerInfo({
    id: "claude",
    pluginId: "lever.claude",
    contributionId: "claude",
    type: "claude",
    name: "Claude",
  });
  const agy = providerInfo({
    id: "antigravity",
    pluginId: "lever.antigravity",
    contributionId: "antigravity",
    type: "antigravity",
    name: "Antigravity",
  });

  // Loading shows progress for all providers.
  const loading = resolveSubscriptions(
    [codex, agy],
    [
      { isPending: true, isError: false },
      { isPending: true, isError: false },
    ],
    now,
  );
  assert.deepEqual(
    loading.map((s) => [s.provider.id, s.notice]),
    [
      ["codex", "usage.loading"],
      ["antigravity", "usage.loading"],
    ],
  );

  // First-ever errors show provider-appropriate error messages instead of silently hiding Codex/Claude.
  const errors = resolveSubscriptions(
    [codex, claude, agy],
    [
      { isPending: false, isError: true },
      { isPending: false, isError: true },
      { isPending: false, isError: true },
    ],
    now,
  );
  assert.deepEqual(
    errors.map((s) => [s.provider.id, s.notice]),
    [
      ["codex", "usage.readFailed"],
      ["claude", "usage.readFailed"],
      ["antigravity", "usage.readFailedAgy"],
    ],
  );

  // Stale backend response keeps windows and marks usage.lastReading.
  const stale = resolveSubscriptions(
    [codex],
    [
      {
        data: {
          windows: [
            {
              id: "primary",
              minutes: 300,
              usedPercent: 45,
              resetsAt: "2026-11-25T13:00:00Z",
            },
          ],
          sampledAt: "2026-11-25T09:00:00Z",
          stale: true,
        },
        isPending: false,
        isError: false,
      },
    ],
    now,
  );
  assert.equal(stale.length, 1);
  assert.equal(stale[0].notice, "usage.lastReading");
  assert.equal(stale[0].stale, true);
  assert.equal(stale[0].windows[0].usedPercent, 45);

  // Confirmed empty windows hide Codex/Claude (e.g. API key) while keeping Antigravity noAllowance.
  const empty = resolveSubscriptions(
    [codex, claude, agy],
    [
      { data: { windows: [] }, isPending: false, isError: false },
      { data: { windows: [] }, isPending: false, isError: false },
      { data: { windows: [] }, isPending: false, isError: false },
    ],
    now,
  );
  assert.deepEqual(
    empty.map((s) => [s.provider.id, s.notice]),
    [["antigravity", "usage.noAllowance"]],
  );

  // Locally expired previously-populated windows await refresh instead of falsely reporting noAllowance.
  const expired = resolveSubscriptions(
    [codex, agy],
    [
      {
        data: {
          windows: [
            { id: "primary", minutes: 300, usedPercent: 30, resetsAt: "2026-11-25T09:55:00Z" },
          ],
        },
        isPending: false,
        isError: false,
      },
      {
        data: {
          windows: [
            { id: "gemini-5h", group: "Gemini Models", minutes: 300, usedPercent: 20, resetsAt: "2026-11-25T09:55:00Z" },
          ],
        },
        isPending: false,
        isError: false,
      },
    ],
    now,
  );
  assert.deepEqual(
    expired.map((s) => [s.provider.id, s.notice]),
    [
      ["codex", "usage.loading"],
      ["antigravity", "usage.loading"],
    ],
  );
});

test("usageSources deduplicates identical native profiles", () => {
  const first = providerInfo({
    id: "codex-1",
    configPath: "/tmp/codex-home",
  });
  const duplicate = providerInfo({
    id: "codex-2",
    configPath: "/tmp/codex-home",
  });
  const other = providerInfo({
    id: "codex-3",
    configPath: "/tmp/codex-work",
  });
  assert.deepEqual(
    usageSources([first, duplicate, other]).map((p) => p.id),
    ["codex-1", "codex-3"],
  );
});

test("summarizeUsageRing maps 5h + 7d pairs to dual rings and single-cadence buckets to a single ring", () => {
  assert.deepEqual(summarizeUsageRing([]), { outerUsed: 0, maxUsed: 0 });

  // Codex 5h + 7d -> dual concentric rings (outer = 7d, inner = 5h)
  const codex = summarizeUsageRing([
    { id: "primary", minutes: 300, usedPercent: 34 },
    { id: "secondary", minutes: 10080, usedPercent: 22 },
  ]);
  assert.equal(codex.outerUsed, 22);
  assert.equal(codex.outerWindow?.id, "secondary");
  assert.equal(codex.innerUsed, 34);
  assert.equal(codex.innerWindow?.id, "primary");
  assert.equal(codex.maxUsed, 34);

  // Claude 5h + overall 7d + model-scoped 7d + extra_usage -> prefers ungrouped 7d for outer ring
  const claude = summarizeUsageRing([
    { id: "five_hour", minutes: 300, usedPercent: 62 },
    { id: "seven_day", minutes: 10080, usedPercent: 46 },
    { id: "seven_day_sonnet", group: "Sonnet", minutes: 10080, usedPercent: 88 },
    { id: "extra_usage", group: "Extra usage", minutes: 0, usedPercent: 12 },
  ]);
  assert.equal(claude.outerUsed, 46);
  assert.equal(claude.outerWindow?.id, "seven_day");
  assert.equal(claude.innerUsed, 62);
  assert.equal(claude.innerWindow?.id, "five_hour");
  assert.equal(claude.maxUsed, 88);

  // Generic grouped 5h buckets without providerType -> single ring with highest used
  const groupedSingle = summarizeUsageRing([
    { id: "gemini", group: "Gemini Models", minutes: 300, usedPercent: 25 },
    { id: "claude-gpt", group: "Claude and GPT models", minutes: 300, usedPercent: 50 },
  ]);
  assert.equal(groupedSingle.outerUsed, 50);
  assert.equal(groupedSingle.outerWindow?.id, "claude-gpt");
  assert.equal(groupedSingle.innerUsed, undefined);
  assert.equal(groupedSingle.maxUsed, 50);

  // Antigravity prioritizes Gemini Models over higher-used Claude/GPT buckets
  const agySingle = summarizeUsageRing(
    [
      { id: "claude-gpt", group: "Claude and GPT models", minutes: 300, usedPercent: 79 },
      { id: "gemini", group: "Gemini Models", minutes: 300, usedPercent: 25 },
    ],
    "antigravity",
  );
  assert.equal(agySingle.outerUsed, 25);
  assert.equal(agySingle.outerWindow?.id, "gemini");
  assert.equal(agySingle.innerUsed, undefined);
  assert.equal(agySingle.maxUsed, 25);

  // Antigravity dual 5h + 7d keeps outer, inner, and collapsed maxUsed anchored to Gemini
  const agyDual = summarizeUsageRing(
    [
      { id: "g-7d", group: "Gemini Models", minutes: 10080, usedPercent: 39 },
      { id: "g-5h", group: "Gemini Models", minutes: 300, usedPercent: 0 },
      { id: "c-7d", group: "Claude and GPT models", minutes: 10080, usedPercent: 39 },
      { id: "c-5h", group: "Claude and GPT models", minutes: 300, usedPercent: 79 },
    ],
    "antigravity",
  );
  assert.equal(agyDual.outerUsed, 39);
  assert.equal(agyDual.outerWindow?.id, "g-7d");
  assert.equal(agyDual.innerUsed, 0);
  assert.equal(agyDual.innerWindow?.id, "g-5h");
  assert.equal(agyDual.maxUsed, 39);

  // Antigravity without a Gemini group falls back cleanly to the first group (no cross-group mixing)
  const agyFallback = summarizeUsageRing(
    [
      { id: "c-7d", group: "Claude and GPT models", minutes: 10080, usedPercent: 39 },
      { id: "c-5h", group: "Claude and GPT models", minutes: 300, usedPercent: 79 },
      { id: "other-5h", group: "Other Models", minutes: 300, usedPercent: 95 },
    ],
    "antigravity",
  );
  assert.equal(agyFallback.outerUsed, 39);
  assert.equal(agyFallback.outerWindow?.id, "c-7d");
  assert.equal(agyFallback.innerUsed, 79);
  assert.equal(agyFallback.innerWindow?.id, "c-5h");
  assert.equal(agyFallback.maxUsed, 79);

  // Primary/secondary fallback without durations places secondary on outer and primary on inner
  const fallbackNoMinutes = summarizeUsageRing([
    { id: "primary", usedPercent: 40 },
    { id: "secondary", usedPercent: 15 },
  ]);
  assert.equal(fallbackNoMinutes.outerUsed, 15);
  assert.equal(fallbackNoMinutes.outerWindow?.id, "secondary");
  assert.equal(fallbackNoMinutes.innerUsed, 40);
  assert.equal(fallbackNoMinutes.innerWindow?.id, "primary");

  // Same-bucket primary/secondary with distinct durations still puts the longer window on the outer ring
  const fallbackDistinctMinutes = summarizeUsageRing([
    { id: "primary", minutes: 1440, usedPercent: 55 },
    { id: "secondary", minutes: 300, usedPercent: 18 },
  ]);
  assert.equal(fallbackDistinctMinutes.outerUsed, 55);
  assert.equal(fallbackDistinctMinutes.outerWindow?.id, "primary");
  assert.equal(fallbackDistinctMinutes.innerUsed, 18);
  assert.equal(fallbackDistinctMinutes.innerWindow?.id, "secondary");

  // Clamps out-of-range percentages safely
  const clamped = summarizeUsageRing([
    { id: "primary", minutes: 300, usedPercent: 120 },
    { id: "secondary", minutes: 10080, usedPercent: -5 },
  ]);
  assert.equal(clamped.outerUsed, 0);
  assert.equal(clamped.innerUsed, 100);
  assert.equal(clamped.maxUsed, 100);
});

test("selectSummaryWindows and formatUsageRingTitle reflect Gemini priority and group labels", () => {
  const agyWindows = [
    { id: "c-7d", group: "Claude and GPT models", minutes: 10080, usedPercent: 60 },
    { id: "g-7d", group: "Gemini Models", minutes: 10080, usedPercent: 39 },
    { id: "g-5h", group: "Gemini Models", minutes: 300, usedPercent: 0 },
  ];
  assert.deepEqual(
    selectSummaryWindows(agyWindows, "antigravity").map((w) => w.id),
    ["g-7d", "g-5h"],
  );
  assert.deepEqual(
    selectSummaryWindows(agyWindows, "claude").map((w) => w.id),
    ["c-7d", "g-7d", "g-5h"],
  );

  const label = (w: { minutes?: number }) =>
    w.minutes === 10080 ? "7d" : w.minutes === 300 ? "5h" : "quota";

  assert.equal(
    formatUsageRingTitle(
      "Antigravity",
      summarizeUsageRing(agyWindows, "antigravity"),
      label,
    ),
    "Antigravity · Gemini Models · 5h 0% · 7d 39%",
  );

  assert.equal(
    formatUsageRingTitle(
      "Antigravity",
      summarizeUsageRing(
        [
          { id: "c-7d", group: "Claude and GPT models", minutes: 10080, usedPercent: 39 },
          { id: "c-5h", group: "Claude and GPT models", minutes: 300, usedPercent: 79 },
        ],
        "antigravity",
      ),
      label,
    ),
    "Antigravity · Claude and GPT models · 5h 79% · 7d 39%",
  );

  assert.equal(
    formatUsageRingTitle(
      "Codex",
      summarizeUsageRing(
        [
          { id: "primary", minutes: 300, usedPercent: 34 },
          { id: "secondary", minutes: 10080, usedPercent: 22 },
        ],
        "codex",
      ),
      label,
    ),
    "Codex · 5h 34% · 7d 22%",
  );
});

test("peerUsageToSubscriptions adapts peer overview items and preserves accountKey & notices", () => {
  const now = Date.parse("2026-12-14T10:00:00Z");
  const subs = peerUsageToSubscriptions(
    [
      {
        providerId: "codex",
        name: "Codex",
        type: "codex",
        accountKey: "codex:acct:abc123",
        sampledAt: "2026-12-14T09:58:00Z",
        windows: [
          { id: "primary", minutes: 300, usedPercent: 32, resetsAt: "2026-12-14T13:17:43Z" },
          { id: "expired", minutes: 300, usedPercent: 99, resetsAt: "2026-12-14T09:00:00Z" },
        ],
      },
      {
        providerId: "claude",
        name: "Claude",
        type: "claude",
        stale: true,
        notice: "read_failed",
        windows: [],
      },
    ],
    now,
  );
  assert.equal(subs.length, 2);
  assert.equal(subs[0].accountKey, "codex:acct:abc123");
  assert.deepEqual(
    subs[0].windows.map((w) => w.id),
    ["primary"],
  );
  assert.equal(subs[1].notice, "usage.readFailed");
  assert.equal(subs[1].stale, true);
});

test("deduplicateHostSubscriptions merges shared subscriptions across online hosts and prioritizes active host", () => {
  const now = Date.parse("2026-12-14T10:00:00Z");
  const localHost = { id: "local", name: "Local", isRemote: false, online: true, supportsUsage: true };
  const sshA = { id: "ssh-1", name: "devbox-gpu", isRemote: true, route: "ssh", online: true, supportsUsage: true };
  const sshB = { id: "ssh-2", name: "devbox-work", isRemote: true, route: "ssh", online: true, supportsUsage: true };

  const snapshots: HostUsageSnapshot[] = [
    {
      host: localHost,
      status: "ready",
      subscriptions: [
        {
          provider: providerInfo({ id: "codex", type: "codex", name: "Codex" }),
          accountKey: "codex:acct:shared1",
          sampledAt: "2026-12-14T09:55:00Z",
          windows: [{ id: "primary", minutes: 300, usedPercent: 30, resetsAt: "2026-12-14T12:17:43Z" }],
        },
        {
          provider: providerInfo({ id: "claude", type: "claude", name: "Claude" }),
          accountKey: "claude:acct:local1",
          sampledAt: "2026-12-14T09:58:00Z",
          windows: [{ id: "five_hour", minutes: 300, usedPercent: 45, resetsAt: "2026-12-14T13:00:00Z" }],
        },
      ],
    },
    {
      host: sshA,
      status: "ready",
      subscriptions: [
        {
          provider: providerInfo({ id: "codex", type: "codex", name: "Codex" }),
          accountKey: "codex:acct:shared1",
          // Newer reading than local -> should win as displayed windows
          sampledAt: "2026-12-14T09:59:30Z",
          windows: [{ id: "primary", minutes: 300, usedPercent: 34, resetsAt: "2026-12-14T12:17:43Z" }],
        },
      ],
    },
    {
      host: sshB,
      status: "ready",
      subscriptions: [
        {
          provider: providerInfo({ id: "codex", type: "codex", name: "Codex" }),
          accountKey: "codex:acct:different2",
          sampledAt: "2026-12-14T09:59:00Z",
          // Even with identical window numbers, explicit accountKey mismatch must NEVER merge!
          windows: [{ id: "primary", minutes: 300, usedPercent: 34, resetsAt: "2026-12-14T12:17:43Z" }],
        },
      ],
    },
  ];

  const agg = deduplicateHostSubscriptions(snapshots, "ssh-1", now);
  assert.equal(agg.subscriptions.length, 3);
  // Active host's shared Codex subscription is pinned first with freshest reading (34%)
  assert.equal(agg.subscriptions[0].subscription.provider.type, "codex");
  assert.equal(agg.subscriptions[0].subscription.windows[0].usedPercent, 34);
  assert.equal(agg.subscriptions[0].includesActiveHost, true);
  assert.deepEqual(
    agg.subscriptions[0].hosts.map((h) => h.id),
    ["ssh-1", "local"],
  );
  // Distinct account on ssh-2 stays completely separate
  const ssh2Sub = agg.subscriptions.find((s) => s.hosts.some((h) => h.id === "ssh-2"));
  assert.ok(ssh2Sub);
  assert.deepEqual(
    ssh2Sub.hosts.map((h) => h.id),
    ["ssh-2"],
  );
  // Active host ring only shows ssh-1's subscription (not local Claude or ssh-2 Codex)
  assert.equal(agg.activeHostSubscriptions.length, 1);
  assert.equal(agg.activeHostSubscriptions[0].provider.type, "codex");
});

test("deduplicateHostSubscriptions uses conservative Layer 2 fallback only on high-entropy resets and never on Claude or untouched windows", () => {
  const codexA = {
    provider: providerInfo({ id: "codex", type: "codex", name: "Codex" }),
    windows: [
      { id: "primary", minutes: 300, usedPercent: 30, resetsAt: "2026-12-14T12:17:43Z" },
      { id: "secondary", minutes: 10080, usedPercent: 20, resetsAt: "2026-12-18T08:42:11Z" },
    ],
  };
  const codexSameWindowNoKey = {
    provider: providerInfo({ id: "codex", type: "codex", name: "Codex" }),
    windows: [
      { id: "primary", minutes: 300, usedPercent: 33, resetsAt: "2026-12-14T12:17:43Z" },
      { id: "secondary", minutes: 10080, usedPercent: 20, resetsAt: "2026-12-18T08:42:11Z" },
    ],
  };
  assert.equal(isSameSubscriptionPool(codexA, codexSameWindowNoKey), true);

  // Claude hour-rounded resets must NEVER heuristically merge without accountKey.
  const claudeA = {
    provider: providerInfo({ id: "claude", type: "claude", name: "Claude" }),
    windows: [
      { id: "five_hour", minutes: 300, usedPercent: 10, resetsAt: "2026-12-14T14:00:00Z" },
      { id: "seven_day", minutes: 10080, usedPercent: 15, resetsAt: "2026-12-20T00:00:00Z" },
    ],
  };
  const claudeB = {
    provider: providerInfo({ id: "claude", type: "claude", name: "Claude" }),
    windows: [
      { id: "five_hour", minutes: 300, usedPercent: 10, resetsAt: "2026-12-14T14:00:00Z" },
      { id: "seven_day", minutes: 10080, usedPercent: 15, resetsAt: "2026-12-20T00:00:00Z" },
    ],
  };
  assert.equal(isSameSubscriptionPool(claudeA, claudeB), false);

  // Untouched Antigravity buckets with empty resetsAt must NEVER merge.
  const agyA = {
    provider: providerInfo({ id: "agy", type: "antigravity", name: "Antigravity" }),
    windows: [{ id: "gemini", group: "Gemini", minutes: 300, usedPercent: 0 }],
  };
  const agyB = {
    provider: providerInfo({ id: "agy", type: "antigravity", name: "Antigravity" }),
    windows: [{ id: "gemini", group: "Gemini", minutes: 300, usedPercent: 0 }],
  };
  assert.equal(isSameSubscriptionPool(agyA, agyB), false);
});

test("deduplicateHostSubscriptions strictly isolates offline, expired, unsupported, and errored hosts from online cards", () => {
  const now = Date.parse("2026-12-14T10:00:00Z");
  const localHost = { id: "local", name: "Local", isRemote: false, online: true, supportsUsage: true };
  const offlineCached = { id: "ssh-off", name: "devbox-gpu", isRemote: true, route: "ssh", online: false, supportsUsage: true };
  const offlineExpired = { id: "ssh-exp", name: "devbox-old", isRemote: true, route: "ssh", online: false, supportsUsage: true };
  const unsupportedHost = { id: "ssh-legacy", name: "legacy-box", isRemote: true, route: "ssh", online: true, supportsUsage: false };

  const agg = deduplicateHostSubscriptions(
    [
      {
        host: localHost,
        status: "ready",
        subscriptions: [
          {
            provider: providerInfo({ id: "codex", type: "codex", name: "Codex" }),
            accountKey: "codex:acct:same",
            sampledAt: "2026-12-14T09:59:00Z",
            windows: [{ id: "primary", minutes: 300, usedPercent: 20, resetsAt: "2026-12-14T13:17:43Z" }],
          },
        ],
      },
      {
        host: offlineCached,
        status: "offline",
        fetchedAt: "2026-12-14T08:30:00Z",
        subscriptions: [
          {
            provider: providerInfo({ id: "codex", type: "codex", name: "Codex" }),
            // Even with same accountKey, offline host MUST NOT silently merge into local!
            accountKey: "codex:acct:same",
            sampledAt: "2026-12-14T08:30:00Z",
            windows: [{ id: "primary", minutes: 300, usedPercent: 45, resetsAt: "2026-12-14T11:30:00Z" }],
          },
        ],
      },
      {
        host: offlineExpired,
        status: "offline",
        fetchedAt: "2026-12-13T08:00:00Z",
        subscriptions: [
          {
            provider: providerInfo({ id: "codex", type: "codex", name: "Codex" }),
            sampledAt: "2026-12-13T08:00:00Z",
            windows: [{ id: "primary", minutes: 300, usedPercent: 70, resetsAt: "2026-12-13T13:00:00Z" }],
          },
        ],
      },
      {
        host: unsupportedHost,
        status: "unsupported",
        subscriptions: [],
      },
    ],
    "ssh-off",
    now,
  );

  // Online local card only lists local (never absorbs offline ssh-off)
  assert.equal(agg.subscriptions.length, 1);
  assert.deepEqual(
    agg.subscriptions[0].hosts.map((h) => h.id),
    ["local"],
  );
  // Active offline host has NO live sidebar rings (never leaks local Mac rings!)
  assert.equal(agg.activeHostSubscriptions.length, 0);
  // Active offline host appears in activeHostIssues with its cached snapshot
  assert.equal(agg.activeHostIssues.length, 1);
  assert.equal(agg.activeHostIssues[0].kind, "offline");
  assert.equal(agg.activeHostIssues[0].cachedSubscriptions.length, 1);
  assert.equal(agg.activeHostIssues[0].cachedExpired, false);
  assert.equal(agg.activeHostIssues[0].lastUpdatedAt, "2026-12-14T08:30:00Z");

  // Expired offline cache & unsupported node appear in otherHostIssues
  const expIssue = agg.otherHostIssues.find((i) => i.host.id === "ssh-exp");
  assert.ok(expIssue);
  assert.equal(expIssue.kind, "offline");
  assert.equal(expIssue.cachedSubscriptions.length, 0);
  assert.equal(expIssue.cachedExpired, true);

  const legacyIssue = agg.otherHostIssues.find((i) => i.host.id === "ssh-legacy");
  assert.ok(legacyIssue);
  assert.equal(legacyIssue.kind, "unsupported");
});

test("deduplicateHostSubscriptions omits online remote hosts without quota-reporting CLIs", () => {
  const now = Date.parse("2026-12-14T10:00:00Z");
  const localHost = { id: "local", name: "Local", isRemote: false, online: true, supportsUsage: true };
  const devbox = { id: "ssh-devbox", name: "Devbox", isRemote: true, route: "ssh", online: true, supportsUsage: true };

  const snapshots: HostUsageSnapshot[] = [
    {
      host: localHost,
      status: "ready",
      subscriptions: [
        {
          provider: providerInfo({ id: "antigravity", type: "antigravity", name: "Antigravity" }),
          accountKey: "agy:acct:1",
          sampledAt: "2026-12-14T09:59:00Z",
          windows: [{ id: "gemini", group: "Gemini Models", minutes: 300, usedPercent: 10, resetsAt: "2026-12-14T14:49:00Z" }],
        },
      ],
    },
    {
      host: devbox,
      status: "ready",
      fetchedAt: "2026-12-14T09:59:00Z",
      subscriptions: [],
    },
  ];

  const aggLocalActive = deduplicateHostSubscriptions(snapshots, "local", now);
  assert.equal(aggLocalActive.subscriptions.length, 1);
  assert.deepEqual(aggLocalActive.activeHostIssues, []);
  assert.deepEqual(aggLocalActive.otherHostIssues, []);

  const aggRemoteActive = deduplicateHostSubscriptions(snapshots, "ssh-devbox", now);
  assert.equal(aggRemoteActive.subscriptions.length, 1);
  assert.deepEqual(aggRemoteActive.activeHostIssues, []);
  assert.deepEqual(aggRemoteActive.otherHostIssues, []);
  assert.deepEqual(aggRemoteActive.activeHostSubscriptions, []);
});

test("visibleOtherHostIssues hides offline non-active hosts while keeping online issues", () => {
  const now = Date.parse("2026-12-14T10:00:00Z");
  const localHost = { id: "local", name: "Local", isRemote: false, online: true, supportsUsage: true };
  const offlineDevbox = { id: "ssh-devbox", name: "Devbox", isRemote: true, route: "ssh", online: false, supportsUsage: true };
  const legacyHost = { id: "ssh-legacy", name: "Legacy", isRemote: true, route: "ssh", online: true, supportsUsage: false };
  const erroredHost = { id: "win-err", name: "Windows", isRemote: true, route: "relay", online: true, supportsUsage: true };

  const agg = deduplicateHostSubscriptions(
    [
      {
        host: localHost,
        status: "ready",
        subscriptions: [
          {
            provider: providerInfo({ id: "codex", type: "codex", name: "Codex" }),
            sampledAt: "2026-12-14T09:59:00Z",
            windows: [{ id: "primary", minutes: 300, usedPercent: 20, resetsAt: "2026-12-14T12:00:00Z" }],
          },
        ],
      },
      {
        host: offlineDevbox,
        status: "offline",
        subscriptions: [],
      },
      {
        host: legacyHost,
        status: "unsupported",
        subscriptions: [],
      },
      {
        host: erroredHost,
        status: "error",
        errorMessage: "timeout",
        subscriptions: [],
      },
    ],
    "local",
    now,
  );

  assert.equal(agg.otherHostIssues.length, 3);
  assert.deepEqual(
    visibleOtherHostIssues(agg).map((issue) => `${issue.host.id}:${issue.kind}`),
    ["ssh-legacy:unsupported", "win-err:error"],
  );
});

test("peerUsageCache isolates by nodeId + publicKey and prunes removed or expired entries", () => {
  const backing = new Map<string, string>();
  const storage = {
    getItem: (k: string) => backing.get(k) ?? null,
    setItem: (k: string, v: string) => {
      backing.set(k, v);
    },
    removeItem: (k: string) => {
      backing.delete(k);
    },
  };
  const now = Date.parse("2026-12-14T10:00:00Z");
  const sample: PeerUsageOverview = {
    subscriptions: [
      {
        providerId: "codex",
        name: "Codex",
        type: "codex",
        windows: [{ id: "primary", minutes: 300, usedPercent: 25 }],
      },
    ],
    fetchedAt: "2026-12-14T10:00:00Z",
  };

  writeCachedPeerUsage("node-1", "pubkey-A", sample, now, storage);
  writeCachedPeerUsage("node-2", "pubkey-B", sample, now, storage);
  assert.deepEqual(readCachedPeerUsage("node-1", "pubkey-A", now + 60_000, storage), sample);

  // Public key rotation invalidates the cached snapshot for that node.
  assert.equal(readCachedPeerUsage("node-1", "pubkey-ROTATED", now + 60_000, storage), undefined);
  // Other node remains unaffected.
  assert.deepEqual(readCachedPeerUsage("node-2", "pubkey-B", now + 60_000, storage), sample);

  // Entries older than 7 days expire cleanly.
  assert.equal(
    readCachedPeerUsage("node-2", "pubkey-B", now + 8 * 24 * 60 * 60 * 1000, storage),
    undefined,
  );

  // Prune removes nodes no longer in the directory.
  writeCachedPeerUsage("node-3", "pubkey-C", sample, now, storage);
  pruneCachedPeerUsage(new Set(["node-other"]), storage);
  assert.equal(readCachedPeerUsage("node-3", "pubkey-C", now, storage), undefined);
});

test("single-host deduplication merges same accountKey and preserves metadata and notices", () => {
  const codexA = providerInfo({ id: "codex-1", name: "Codex A", configPath: "/a" });
  const codexB = providerInfo({ id: "codex-2", name: "Codex B", configPath: "/b" });
  const codexC = providerInfo({ id: "codex-3", name: "Codex C", configPath: "/c" });
  const agyNotice = providerInfo({ id: "agy", type: "antigravity", name: "Antigravity" });

  const deduped = deduplicateSingleHostSubscriptions([
    {
      provider: codexA,
      accountKey: "codex:acct:dup",
      accountLabel: "alice@example.com",
      plan: "Pro",
      sampledAt: "2026-12-23T10:00:00Z",
      windows: [{ id: "primary", minutes: 300, usedPercent: 40 }],
    },
    {
      provider: codexB,
      accountKey: "codex:acct:dup",
      sampledAt: "2026-12-23T10:05:00Z",
      windows: [{ id: "primary", minutes: 300, usedPercent: 45 }],
    },
    {
      provider: codexC,
      accountKey: "codex:acct:other",
      accountLabel: "bob@example.com",
      plan: "Plus",
      sampledAt: "2026-12-23T10:02:00Z",
      windows: [{ id: "primary", minutes: 300, usedPercent: 10 }],
    },
    {
      provider: agyNotice,
      windows: [],
      notice: "usage.noAllowance",
    },
  ]);

  assert.equal(deduped.length, 3);
  assert.equal(deduped[0].subscription.windows[0].usedPercent, 45);
  assert.equal(deduped[0].subscription.accountLabel, "alice@example.com");
  assert.equal(deduped[0].subscription.plan, "Pro");
  assert.deepEqual(deduped[0].providerIds, ["codex-1", "codex-2"]);
  assert.equal(deduped[1].subscription.accountLabel, "bob@example.com");
  assert.equal(deduped[2].subscription.notice, "usage.noAllowance");
});

test("selectSidebarSummaryRings prioritizes urgency without starving other provider types", () => {
  const mk = (id: string, type: string, used: number) => ({
    provider: providerInfo({ id, type, name: id }),
    windows: [{ id: "primary", minutes: 300, usedPercent: used }],
  });

  // <= 3 keeps natural order unchanged for single-account setups.
  const three = [mk("codex-1", "codex", 10), mk("claude-1", "claude", 80)];
  assert.deepEqual(
    selectSidebarSummaryRings(three, 3).map((s) => s.provider.id),
    ["codex-1", "claude-1"],
  );

  // 3 Codex + 1 Claude -> picks tightest Codex + Claude + 2nd tightest Codex, sorted by urgency.
  const four = [
    mk("codex-1", "codex", 20),
    mk("codex-2", "codex", 50),
    mk("codex-3", "codex", 85),
    mk("claude-1", "claude", 40),
  ];
  assert.deepEqual(
    selectSidebarSummaryRings(four, 3).map((s) => s.provider.id),
    ["codex-3", "codex-2", "claude-1"],
  );

  // 3 Codex + 1 Claude + 1 Antigravity -> ensures all 3 families appear, ordered by urgency.
  const five = [
    mk("codex-1", "codex", 10),
    mk("codex-2", "codex", 25),
    mk("codex-3", "codex", 30),
    mk("claude-1", "claude", 92),
    mk("agy-1", "antigravity", 60),
  ];
  assert.deepEqual(
    selectSidebarSummaryRings(five, 3).map((s) => s.provider.id),
    ["claude-1", "agy-1", "codex-3"],
  );
});

test("groupSubscriptionsByProvider groups only multi-account types and sorts healthiest first", () => {
  const now = Date.parse("2026-12-23T10:00:00Z");
  const mk = (id: string, type: string, used: number, resetsAt?: string) => ({
    provider: providerInfo({ id, type, name: id }),
    windows: [{ id: "primary", minutes: 300, usedPercent: used, resetsAt }],
  });

  const groups = groupSubscriptionsByProvider(
    [
      mk("codex-empty-late", "codex", 100, "2026-12-23T14:00:00Z"),
      mk("claude-only", "claude", 35),
      mk("codex-healthy", "codex", 18),
      mk("codex-empty-soon", "codex", 100, "2026-12-23T11:00:00Z"),
    ],
    (item) => item,
    now,
  );

  assert.equal(groups.length, 2);
  assert.equal(groups[0].type, "codex");
  assert.equal(groups[0].grouped, true);
  assert.deepEqual(
    groups[0].items.map((i) => i.provider.id),
    ["codex-healthy", "codex-empty-soon", "codex-empty-late"],
  );
  assert.equal(groups[1].type, "claude");
  assert.equal(groups[1].grouped, false);
});

test("formatSubscriptionMeta, collision tags, duplicate detection, and alternative account picker", () => {
  assert.equal(
    formatSubscriptionMeta({ accountLabel: "alice@example.com", plan: "Pro" }, "Codex Work"),
    "alice@example.com · Pro",
  );
  assert.equal(
    formatSubscriptionMeta({ accountLabel: "alice@example.com", plan: "Pro" }, "Codex Pro"),
    "alice@example.com",
  );
  assert.equal(
    subscriptionCollisionTag({ provider: providerInfo({ name: "Codex · Work" }) }, 0),
    "WO",
  );
  assert.equal(
    subscriptionCollisionTag({ provider: providerInfo({ name: "Codex 2" }) }, 1),
    "2",
  );
  assert.equal(
    subscriptionCollisionTag(
      { provider: providerInfo({ name: "Codex · 新实例" }), accountLabel: "bob@example.com" },
      1,
    ),
    "BO",
  );

  const p1 = providerInfo({ id: "codex-1", name: "Codex 1", configPath: "/a" });
  const p2 = providerInfo({ id: "codex-2", name: "Codex 2", configPath: "/b" });
  const p3 = providerInfo({ id: "codex-3", name: "Codex 3", configPath: "/c" });
  const p4 = providerInfo({ id: "codex-4", name: "Codex 4", configPath: "/d" });
  const usageMap = new Map([
    ["codex-1", { accountKey: "codex:acct:k1", windows: [{ id: "primary", minutes: 300, usedPercent: 100 }] }],
    ["codex-2", { accountKey: "codex:acct:k1", windows: [{ id: "primary", minutes: 300, usedPercent: 100 }] }],
    ["codex-3", { accountKey: "codex:acct:k3", accountLabel: "carol@example.com", plan: "Pro", windows: [{ id: "primary", minutes: 300, usedPercent: 18 }] }],
    ["codex-4", { accountKey: "codex:acct:k4", windows: [{ id: "primary", minutes: 300, usedPercent: 60 }] }],
  ]);

  assert.deepEqual(
    findDuplicateAccountSiblings(p1, [p1, p2, p3, p4], usageMap).map((p) => p.id),
    ["codex-2"],
  );
  assert.equal(subscriptionRemainingPercent(usageMap.get("codex-3")!.windows, "codex"), 82);

  const best = pickBestAlternativeAccount("codex-1", [p1, p2, p3, p4], usageMap);
  assert.equal(best?.provider.id, "codex-3");
  assert.equal(best?.remainingPercent, 82);

  assert.equal(isUsageLimitFailure({ status: "failed", autoRetryReason: "usage_limit" }), true);
  assert.equal(isUsageLimitFailure({ status: "failed", error: "5-hour limit reached" }), true);
  assert.equal(isUsageLimitFailure({ status: "failed", error: "401 unauthorized" }), false);
});

test("deduplicateHostSubscriptions consolidates per-host provider read failures and preserves sibling loading state", () => {
  const now = Date.parse("2026-12-23T10:00:00Z");
  const localHost = { id: "local", name: "This device", isRemote: false, online: true, supportsUsage: true };
  const windowsHost = { id: "win-1", name: "Windows", isRemote: true, route: "relay", online: true, supportsUsage: true };

  const agg = deduplicateHostSubscriptions(
    [
      {
        host: localHost,
        status: "ready",
        subscriptions: [
          {
            provider: providerInfo({ id: "codex", type: "codex", name: "Codex" }),
            windows: [],
            notice: "usage.loading",
          },
          {
            provider: providerInfo({ id: "antigravity", type: "antigravity", name: "Antigravity" }),
            windows: [],
            notice: "usage.readFailedAgy",
          },
          {
            provider: providerInfo({ id: "claude", type: "claude", name: "Claude Code" }),
            windows: [],
            notice: "usage.readFailed",
          },
        ],
      },
      {
        host: windowsHost,
        status: "ready",
        subscriptions: [
          {
            provider: providerInfo({ id: "codex", type: "codex", name: "Codex" }),
            windows: [{ id: "primary", minutes: 300, usedPercent: 0, resetsAt: "2026-12-23T14:00:00Z" }],
            stale: true,
            notice: "usage.lastReading",
          },
          {
            provider: providerInfo({ id: "antigravity", type: "antigravity", name: "Antigravity" }),
            windows: [{ id: "gemini-5h", group: "Gemini Models", minutes: 300, usedPercent: 7, resetsAt: "2026-12-23T13:09:00Z" }],
          },
        ],
      },
    ],
    "local",
    now,
  );

  // One consolidated host issue card for local instead of duplicate cards, preserving loading Codex too.
  assert.equal(agg.activeHostIssues.length, 1);
  const issue = agg.activeHostIssues[0];
  assert.equal(issue.kind, "read_failed");
  assert.deepEqual(
    hostIssueFailedSubscriptions(issue).map((s) => [s.provider.id, s.notice]),
    [
      ["antigravity", "usage.readFailedAgy"],
      ["claude", "usage.readFailed"],
    ],
  );
  assert.deepEqual(
    issue.loadingSubscriptions?.map((s) => s.provider.id),
    ["codex"],
  );
  assert.equal(hostIssueSeverity(issue), "danger");

  // Option A sidebar trigger: falls back to online Windows rings while keeping local error alert dot.
  const trigger = resolveSidebarTriggerUsage(agg, true);
  assert.equal(trigger.fromOtherHosts, true);
  assert.equal(trigger.alertTone, "danger");
  assert.equal(trigger.activeDegraded, true);
  assert.deepEqual(
    trigger.items.map((item) => [item.subscription.provider.id, item.hostLabel]),
    [
      ["codex", "Windows"],
      ["antigravity", "Windows"],
    ],
  );
});

test("resolveSidebarTriggerUsage handles local-only errors, informational notices, partial failures, and offline isolation", () => {
  const now = Date.parse("2026-12-23T10:00:00Z");
  const localHost = { id: "local", name: "This device", isRemote: false, online: true, supportsUsage: true };
  const offlineHost = { id: "ssh-off", name: "Devbox", isRemote: true, route: "ssh", online: false, supportsUsage: true };
  const emptyOnlineHost = { id: "ssh-on", name: "Devbox", isRemote: true, route: "ssh", online: true, supportsUsage: true };

  // 1. Local host with ONLY read failure and no other host: surfaces danger dot on local host too.
  const localOnlyFail = deduplicateHostSubscriptions(
    [
      {
        host: localHost,
        status: "ready",
        subscriptions: [
          {
            provider: providerInfo({ id: "antigravity", type: "antigravity", name: "Antigravity" }),
            windows: [],
            notice: "usage.readFailedAgy",
          },
        ],
      },
    ],
    "local",
    now,
  );
  const localFailTrigger = resolveSidebarTriggerUsage(localOnlyFail, false);
  assert.equal(localFailTrigger.items.length, 0);
  assert.equal(localFailTrigger.alertTone, "danger");
  assert.equal(localFailTrigger.activeDegraded, true);

  // 2. Informational noAllowance does NOT trigger a danger alert dot.
  const noAllowanceAgg = deduplicateHostSubscriptions(
    [
      {
        host: localHost,
        status: "ready",
        subscriptions: [
          {
            provider: providerInfo({ id: "antigravity", type: "antigravity", name: "Antigravity" }),
            windows: [],
            notice: "usage.noAllowance",
          },
        ],
      },
    ],
    "local",
    now,
  );
  assert.equal(hostIssueSeverity(noAllowanceAgg.activeHostIssues[0]), "info");
  const noAllowanceTrigger = resolveSidebarTriggerUsage(noAllowanceAgg, false);
  assert.equal(noAllowanceTrigger.alertTone, undefined);
  assert.equal(noAllowanceTrigger.activeDegraded, false);

  // 3. backendUpdate maps to attention severity (amber), not danger.
  const backendUpdateAgg = deduplicateHostSubscriptions(
    [
      {
        host: localHost,
        status: "ready",
        subscriptions: [
          {
            provider: providerInfo({ id: "antigravity", type: "antigravity", name: "Antigravity" }),
            windows: [],
            notice: "usage.backendUpdate",
          },
        ],
      },
    ],
    "local",
    now,
  );
  assert.equal(hostIssueSeverity(backendUpdateAgg.activeHostIssues[0]), "attention");
  assert.equal(resolveSidebarTriggerUsage(backendUpdateAgg, false).alertTone, "attention");

  // 4. Local host has live Codex + failed Antigravity: keeps Codex ring AND flags danger dot.
  const partialAgg = deduplicateHostSubscriptions(
    [
      {
        host: localHost,
        status: "ready",
        subscriptions: [
          {
            provider: providerInfo({ id: "codex", type: "codex", name: "Codex" }),
            windows: [{ id: "primary", minutes: 300, usedPercent: 20, resetsAt: "2026-12-23T14:00:00Z" }],
          },
          {
            provider: providerInfo({ id: "antigravity", type: "antigravity", name: "Antigravity" }),
            windows: [],
            notice: "usage.readFailedAgy",
          },
        ],
      },
    ],
    "local",
    now,
  );
  const partialTrigger = resolveSidebarTriggerUsage(partialAgg, false);
  assert.equal(partialTrigger.fromOtherHosts, false);
  assert.deepEqual(
    partialTrigger.items.map((i) => i.subscription.provider.id),
    ["codex"],
  );
  assert.equal(partialTrigger.alertTone, "danger");

  // 5. Offline active remote host NEVER borrows local rings; shows attention offline state.
  const offlineAgg = deduplicateHostSubscriptions(
    [
      {
        host: localHost,
        status: "ready",
        subscriptions: [
          {
            provider: providerInfo({ id: "codex", type: "codex", name: "Codex" }),
            windows: [{ id: "primary", minutes: 300, usedPercent: 20, resetsAt: "2026-12-23T14:00:00Z" }],
          },
        ],
      },
      { host: offlineHost, status: "offline", subscriptions: [] },
    ],
    "ssh-off",
    now,
  );
  const offlineTrigger = resolveSidebarTriggerUsage(offlineAgg, true);
  assert.equal(offlineTrigger.activeOffline, true);
  assert.equal(offlineTrigger.items.length, 0);
  assert.equal(offlineTrigger.alertTone, "attention");

  // 6. Online active remote host without quota CLIs falls back to local rings cleanly without error dot.
  const emptyRemoteAgg = deduplicateHostSubscriptions(
    [
      {
        host: localHost,
        status: "ready",
        subscriptions: [
          {
            provider: providerInfo({ id: "antigravity", type: "antigravity", name: "Antigravity" }),
            windows: [{ id: "gemini", group: "Gemini Models", minutes: 300, usedPercent: 10, resetsAt: "2026-12-23T14:00:00Z" }],
          },
        ],
      },
      { host: emptyOnlineHost, status: "ready", subscriptions: [] },
    ],
    "ssh-on",
    now,
  );
  const emptyRemoteTrigger = resolveSidebarTriggerUsage(emptyRemoteAgg, true);
  assert.equal(emptyRemoteTrigger.fromOtherHosts, true);
  assert.equal(emptyRemoteTrigger.alertTone, undefined);
  assert.deepEqual(
    emptyRemoteTrigger.items.map((i) => [i.subscription.provider.id, i.hostLabel]),
    [["antigravity", "This device"]],
  );
});

test("createCachedProviderUsagesStore reads local cache without clobbering queryFn on invalidation", async () => {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  let agyFetches = 0;
  let codexFetches = 0;

  const agyObserver = new QueryObserver<ProviderUsage>(client, {
    queryKey: providerUsageQueryKey("antigravity"),
    staleTime: 30_000,
    gcTime: Infinity,
    queryFn: async () => {
      agyFetches++;
      return {
        windows: [
          {
            id: "gemini-5h",
            group: "Gemini Models",
            minutes: 300,
            usedPercent: agyFetches * 10,
            resetsAt: "2027-01-01T00:00:00Z",
          },
        ],
        sampledAt: "2026-12-28T13:00:00Z",
      };
    },
  });
  const codexObserver = new QueryObserver<ProviderUsage>(client, {
    queryKey: providerUsageQueryKey("codex"),
    staleTime: 30_000,
    gcTime: Infinity,
    queryFn: async () => {
      codexFetches++;
      return {
        windows: [
          {
            id: "primary",
            minutes: 300,
            usedPercent: 35 + codexFetches,
            resetsAt: "2027-01-01T00:00:00Z",
          },
        ],
        sampledAt: "2026-12-28T13:00:00Z",
      };
    },
  });

  const unsubAgy = agyObserver.subscribe(() => {});
  const unsubCodex = codexObserver.subscribe(() => {});

  try {
    await agyObserver.getCurrentQuery().promise;
    await codexObserver.getCurrentQuery().promise;

    // Attach read-only cache subscriber (including a non-usage provider "pi").
    const store = createCachedProviderUsagesStore(client, {
      hostId: "local",
      isRemote: false,
      timeZone: "Asia/Shanghai",
      providerIds: ["antigravity", "codex", "pi"],
    });
    let notifications = 0;
    const unsubStore = store.subscribe(() => {
      notifications++;
    });

    try {
      const initial = store.getSnapshot();
      assert.equal(initial.get("antigravity")?.windows[0]?.usedPercent, 10);
      assert.equal(initial.get("codex")?.windows[0]?.usedPercent, 36);
      assert.equal(initial.has("pi"), false);
      // Reading cache must not create phantom query entries for non-usage providers.
      assert.equal(
        client.getQueryCache().find({ queryKey: providerUsageQueryKey("pi") }),
        undefined,
      );
      // Repeated snapshot reads return the same Map reference when cache data is unchanged.
      assert.equal(store.getSnapshot(), initial);

      // Unrelated cache updates must not notify the subscriber.
      client.setQueryData(["overview"], { agents: [] });
      assert.equal(notifications, 0);

      // Simulate realtime `provider-usage` event invalidating all local usage queries.
      await client.invalidateQueries({ queryKey: ["provider-usage"] });

      assert.equal(agyFetches, 2);
      assert.equal(codexFetches, 2);
      assert.ok(notifications > 0);
      const refreshed = store.getSnapshot();
      assert.notEqual(refreshed, initial);
      assert.equal(refreshed.get("antigravity")?.windows[0]?.usedPercent, 20);
      assert.equal(refreshed.get("codex")?.windows[0]?.usedPercent, 37);

      // Removing a cached entry clears it cleanly from the snapshot.
      client.removeQueries({ queryKey: providerUsageQueryKey("codex") });
      const afterRemove = store.getSnapshot();
      assert.equal(afterRemove.has("codex"), false);
      assert.equal(afterRemove.get("antigravity")?.windows[0]?.usedPercent, 20);
    } finally {
      unsubStore();
    }
  } finally {
    unsubAgy();
    unsubCodex();
    agyObserver.destroy();
    codexObserver.destroy();
    client.clear();
  }
});

test("createCachedProviderUsagesStore reads remote peer overview without clobbering queryFn", async () => {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  const key = peerUsageOverviewQueryKey("ssh-1", "Asia/Shanghai");
  let fetches = 0;

  const observer = new QueryObserver<PeerUsageOverview>(client, {
    queryKey: key,
    staleTime: 30_000,
    gcTime: Infinity,
    queryFn: async () => {
      fetches++;
      return {
        fetchedAt: "2026-12-28T13:00:00Z",
        subscriptions: [
          {
            providerId: "codex",
            providerIds: ["codex", "codex-dup"],
            name: "Codex",
            type: "codex",
            windows: [
              {
                id: "primary",
                minutes: 300,
                usedPercent: fetches * 25,
                resetsAt: "2027-01-01T00:00:00Z",
              },
            ],
            sampledAt: "2026-12-28T13:00:00Z",
            stale: false,
            accountKey: "codex:acct:1",
            accountLabel: "dev@example.com",
            plan: "Plus",
          },
        ],
      };
    },
  });
  const unsubObserver = observer.subscribe(() => {});

  try {
    await observer.getCurrentQuery().promise;

    const store = createCachedProviderUsagesStore(client, {
      hostId: "ssh-1",
      isRemote: true,
      timeZone: "Asia/Shanghai",
      providerIds: ["codex", "codex-dup"],
    });
    let notifications = 0;
    const unsubStore = store.subscribe(() => {
      notifications++;
    });

    try {
      const initial = store.getSnapshot();
      assert.equal(initial.get("codex")?.windows[0]?.usedPercent, 25);
      assert.equal(initial.get("codex-dup")?.plan, "Plus");
      assert.equal(store.getSnapshot(), initial);

      await client.invalidateQueries({ queryKey: ["peer-usage-overview"] });

      assert.equal(fetches, 2);
      assert.ok(notifications > 0);
      const refreshed = store.getSnapshot();
      assert.equal(refreshed.get("codex")?.windows[0]?.usedPercent, 50);
      assert.equal(refreshed.get("codex-dup")?.windows[0]?.usedPercent, 50);
    } finally {
      unsubStore();
    }
  } finally {
    unsubObserver();
    observer.destroy();
    client.clear();
  }
});
