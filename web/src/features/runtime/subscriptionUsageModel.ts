import type { PeerProviderUsage } from "@/api/hub.gen";
import type {
  LocalStatsQuickSummary,
  ProviderCapabilities,
  ProviderInfo,
  ProviderUsage,
  UsageWindow,
} from "@/api/types.gen";

export type UsageResponse = ProviderUsage | UsageWindow[] | null;

export type UsageSampleState = {
  data?: UsageResponse;
  isPending: boolean;
  isError: boolean;
};

export type Subscription = {
  provider: ProviderInfo;
  windows: UsageWindow[];
  sampledAt?: string;
  stale?: boolean;
  notice?: string;
  accountKey?: string;
};

const SHORT_WINDOW_MAX_MINUTES = 24 * 60;
const GEMINI_GROUP_PATTERN = /gemini/i;

export type UsageRingSummary = {
  outerUsed: number;
  outerWindow?: UsageWindow;
  innerUsed?: number;
  innerWindow?: UsageWindow;
  maxUsed: number;
};

function clampUsedPercent(value: number): number {
  return Number.isFinite(value) ? Math.max(0, Math.min(100, value)) : 0;
}

/**
 * Selects the representative window pool for compact subscription summaries
 * (sidebar ring, popover pace badge, tray bar). For Antigravity, which reports
 * separate model groups without an overall ungrouped bucket, prioritize the
 * Gemini group so compact indicators stay anchored to Gemini rather than
 * flipping to other model pools.
 */
export function selectSummaryWindows(
  windows: UsageWindow[],
  providerType?: string,
): UsageWindow[] {
  if (!windows.length) return windows;
  if (providerType?.toLowerCase() === "antigravity") {
    const geminiWindows = windows.filter(
      (window) => !!window.group && GEMINI_GROUP_PATTERN.test(window.group),
    );
    if (geminiWindows.length > 0) {
      return geminiWindows;
    }
    const ungrouped = windows.filter((window) => !window.group?.trim());
    if (ungrouped.length > 0) {
      return ungrouped;
    }
    const firstGroup = windows.find((window) => window.group?.trim())?.group;
    if (firstGroup) {
      return windows.filter((window) => window.group === firstGroup);
    }
  }
  return windows;
}

function pickRepresentativeWindow(windows: UsageWindow[]): UsageWindow {
  const ungrouped = windows.filter((window) => !window.group);
  const pool = ungrouped.length ? ungrouped : windows;
  return pool.reduce((best, candidate) =>
    clampUsedPercent(candidate.usedPercent) > clampUsedPercent(best.usedPercent)
      ? candidate
      : best,
  );
}

/**
 * Summarizes a subscription's live usage windows into a 1-ring or 2-ring gauge.
 * Subscriptions with both a short window (e.g. 5h) and a longer window (e.g. 7d)
 * map to dual concentric rings (outer = long, inner = short); single-window or
 * same-cadence grouped buckets collapse cleanly to a single ring.
 */
export function summarizeUsageRing(
  windows: UsageWindow[],
  providerType?: string,
): UsageRingSummary {
  const summaryWindows = selectSummaryWindows(windows, providerType);
  if (!summaryWindows.length) {
    return { outerUsed: 0, maxUsed: 0 };
  }
  const maxUsed = Math.max(
    0,
    ...summaryWindows.map((window) => clampUsedPercent(window.usedPercent)),
  );
  const shortWindows = summaryWindows.filter(
    (window) =>
      typeof window.minutes === "number" &&
      window.minutes > 0 &&
      window.minutes <= SHORT_WINDOW_MAX_MINUTES,
  );
  const longWindows = summaryWindows.filter(
    (window) =>
      (typeof window.minutes === "number" &&
        window.minutes > SHORT_WINDOW_MAX_MINUTES) ||
      ((!window.minutes || window.minutes <= 0) &&
        !window.group &&
        window.id !== "extra_usage"),
  );

  if (shortWindows.length > 0 && longWindows.length > 0) {
    const outerWindow = pickRepresentativeWindow(longWindows);
    const innerWindow = pickRepresentativeWindow(shortWindows);
    return {
      outerUsed: clampUsedPercent(outerWindow.usedPercent),
      outerWindow,
      innerUsed: clampUsedPercent(innerWindow.usedPercent),
      innerWindow,
      maxUsed,
    };
  }

  const primary = summaryWindows.find(
    (window) => !window.group && window.id === "primary",
  );
  const secondary = summaryWindows.find(
    (window) => !window.group && window.id === "secondary",
  );
  if (primary && secondary) {
    const primaryMinutes = primary.minutes ?? 0;
    const secondaryMinutes = secondary.minutes ?? 0;
    const primaryIsLonger =
      primaryMinutes > 0 &&
      secondaryMinutes > 0 &&
      primaryMinutes > secondaryMinutes;
    const outerWindow = primaryIsLonger ? primary : secondary;
    const innerWindow = primaryIsLonger ? secondary : primary;
    return {
      outerUsed: clampUsedPercent(outerWindow.usedPercent),
      outerWindow,
      innerUsed: clampUsedPercent(innerWindow.usedPercent),
      innerWindow,
      maxUsed,
    };
  }

  const outerWindow = pickRepresentativeWindow(summaryWindows);
  return {
    outerUsed: clampUsedPercent(outerWindow.usedPercent),
    outerWindow,
    maxUsed,
  };
}

export function formatUsageRingTitle(
  providerName: string,
  summary: UsageRingSummary,
  formatWindowLabel: (window: UsageWindow) => string,
): string {
  const { outerUsed, outerWindow, innerUsed, innerWindow } = summary;
  const parts: string[] = [];
  const innerGroup = innerWindow?.group?.trim() || "";
  const outerGroup = outerWindow?.group?.trim() || "";
  const sharedGroup =
    outerGroup && (!innerWindow || innerGroup === outerGroup) ? outerGroup : "";
  if (sharedGroup) {
    parts.push(sharedGroup);
  }
  if (innerWindow && innerUsed !== undefined) {
    const label =
      !sharedGroup && innerGroup
        ? `${innerGroup} ${formatWindowLabel(innerWindow)}`
        : formatWindowLabel(innerWindow);
    parts.push(`${label} ${Math.round(innerUsed)}%`);
  }
  if (outerWindow) {
    const label =
      !sharedGroup && outerGroup
        ? `${outerGroup} ${formatWindowLabel(outerWindow)}`
        : formatWindowLabel(outerWindow);
    parts.push(`${label} ${Math.round(outerUsed)}%`);
  }
  return parts.length ? `${providerName} · ${parts.join(" · ")}` : providerName;
}

export function usageSources(providers: ProviderInfo[]) {
  const seen = new Set<string>();
  return providers.filter((provider) => {
    const localAgy = provider.type === "antigravity" && provider.auth === "cli";
    if (
      !provider.available ||
      !provider.installed ||
      !(
        provider.reportsUsage ||
        (localAgy && provider.reportsUsage === undefined)
      )
    )
      return false;
    // Multiple runtime entries can launch exactly the same native profile.
    const profile = JSON.stringify([
      provider.type,
      provider.path,
      provider.configPath ||
        (provider.type === "antigravity" && provider.auth === "cli"
          ? "local"
          : provider.id),
    ]);
    if (seen.has(profile)) return false;
    seen.add(profile);
    return true;
  });
}

export function normalizeUsageResponse(
  data: UsageResponse | undefined,
): ProviderUsage | undefined {
  if (data === undefined) return undefined;
  if (data === null) return { windows: [] };
  if (Array.isArray(data)) return { windows: data };
  const out: ProviderUsage = {
    windows: data.windows ?? [],
    sampledAt: data.sampledAt,
    stale: data.stale,
  };
  if (data.accountKey !== undefined) {
    out.accountKey = data.accountKey;
  }
  return out;
}

export function liveUsageWindows(
  windows: UsageWindow[],
  now = Date.now(),
): UsageWindow[] {
  return windows.filter((window) => {
    if (!window.resetsAt) return true;
    const reset = Date.parse(window.resetsAt);
    return Number.isNaN(reset) || reset > now;
  });
}

export function resolveSubscriptions(
  sources: ProviderInfo[],
  samples: UsageSampleState[],
  now = Date.now(),
): Subscription[] {
  return sources.flatMap<Subscription>((provider, i) => {
    const sample = samples[i];
    const usage = normalizeUsageResponse(sample?.data);
    const windows = liveUsageWindows(usage?.windows ?? [], now);
    if (windows.length) {
      const stale = !!usage?.stale || !!sample?.isError;
      return [
        {
          provider,
          windows,
          sampledAt: usage?.sampledAt,
          stale,
          notice: stale ? "usage.lastReading" : undefined,
          accountKey: usage?.accountKey,
        },
      ];
    }
    if (!provider.reportsUsage) {
      return provider.type === "antigravity"
        ? [{ provider, windows, notice: "usage.backendUpdate" }]
        : [];
    }
    if (sample?.isPending) {
      return [{ provider, windows, notice: "usage.loading" }];
    }
    if (sample?.isError) {
      return [
        {
          provider,
          windows,
          notice:
            provider.type === "antigravity"
              ? "usage.readFailedAgy"
              : "usage.readFailed",
        },
      ];
    }
    if (provider.type === "antigravity") {
      return [{ provider, windows, notice: "usage.noAllowance" }];
    }
    return [];
  });
}

const EMPTY_PEER_CAPABILITIES: ProviderCapabilities = {
  steering: false,
  images: false,
  files: false,
  multiRoot: true,
  mcp: false,
  skills: false,
  resume: false,
  fork: false,
  forkTurn: false,
};

function peerProviderInfo(item: PeerProviderUsage): ProviderInfo {
  return {
    id: item.providerId,
    name: item.name || item.providerId,
    type: item.type,
    pluginId: item.pluginId ?? "",
    contributionId: "",
    enabled: true,
    command: "",
    args: [],
    available: true,
    installed: true,
    path: "",
    version: "",
    reportsUsage: true,
    auth: "",
    capabilities: EMPTY_PEER_CAPABILITIES,
  };
}

/**
 * Converts sanitized PeerProviderUsage entries returned by GET /peer/v1/usage/overview
 * into the shared Subscription shape used by desktop UI components.
 * When `preserveExpired` is true (used for offline cached snapshots), expired windows
 * are retained so callers can distinguish "cached snapshot expired" from "never read".
 */
export function peerUsageToSubscriptions(
  items: readonly PeerProviderUsage[] | undefined,
  now = Date.now(),
  preserveExpired = false,
): Subscription[] {
  if (!items?.length) return [];
  return items.flatMap<Subscription>((item) => {
    const provider = peerProviderInfo(item);
    const rawWindows = item.windows ?? [];
    const windows = preserveExpired
      ? rawWindows
      : liveUsageWindows(rawWindows, now);
    if (windows.length > 0) {
      const stale = Boolean(item.stale || item.notice === "last_reading");
      return [
        {
          provider,
          windows,
          sampledAt: item.sampledAt,
          stale,
          notice: stale ? "usage.lastReading" : undefined,
          accountKey: item.accountKey,
        },
      ];
    }
    if (item.notice === "read_failed") {
      return [
        {
          provider,
          windows: [],
          sampledAt: item.sampledAt,
          stale: true,
          notice:
            item.type === "antigravity"
              ? "usage.readFailedAgy"
              : "usage.readFailed",
          accountKey: item.accountKey,
        },
      ];
    }
    return [];
  });
}

export interface UsageHostMeta {
  id: string;
  name: string;
  isRemote: boolean;
  platform?: string;
  route?: string;
  online: boolean;
  supportsUsage: boolean;
}

export type HostUsageStatus =
  | "ready"
  | "loading"
  | "offline"
  | "unsupported"
  | "error";

export interface HostUsageSnapshot {
  host: UsageHostMeta;
  status: HostUsageStatus;
  subscriptions: Subscription[];
  localSummary?: LocalStatsQuickSummary;
  fetchedAt?: string;
  errorMessage?: string;
}

export interface DeduplicatedSubscription {
  key: string;
  subscription: Subscription;
  primaryHost: UsageHostMeta;
  hosts: UsageHostMeta[];
  sources: Array<{ host: UsageHostMeta; subscription: Subscription }>;
  includesActiveHost: boolean;
}

export type HostIssueKind =
  | "offline"
  | "unsupported"
  | "error"
  | "loading"
  | "read_failed";

export interface HostUsageIssue {
  key: string;
  host: UsageHostMeta;
  kind: HostIssueKind;
  cachedSubscriptions: Subscription[];
  cachedExpired: boolean;
  failedSubscription?: Subscription;
  lastUpdatedAt?: string;
  errorMessage?: string;
}

export interface AggregatedMultiHostUsage {
  subscriptions: DeduplicatedSubscription[];
  activeHostIssues: HostUsageIssue[];
  otherHostIssues: HostUsageIssue[];
  activeHostSubscriptions: Subscription[];
  activeHostSnapshot?: HostUsageSnapshot;
}

/**
 * Filters non-active host issues for presentation. Offline non-active hosts
 * do not need persistent status cards inside subscription usage views (node
 * connectivity and reconnect live in the host switcher and device settings),
 * whereas online hosts with read/upgrade issues remain visible.
 */
export function visibleOtherHostIssues(
  aggregated: Pick<AggregatedMultiHostUsage, "otherHostIssues">,
): HostUsageIssue[] {
  return aggregated.otherHostIssues.filter((issue) => issue.kind !== "offline");
}

function parseAccountKey(key?: string): { prefix: string; value: string } | null {
  const trimmed = key?.trim();
  if (!trimmed) return null;
  const parts = trimmed.split(":");
  if (parts.length < 3) return { prefix: "raw", value: trimmed };
  return { prefix: `${parts[0]}:${parts[1]}`, value: trimmed };
}

function normalizedResetSecond(resetsAt?: string): { ms: number; exactSecond: boolean } | null {
  if (!resetsAt) return null;
  const ms = Date.parse(resetsAt);
  if (!Number.isFinite(ms)) return null;
  const secMs = Math.floor(ms / 1000) * 1000;
  const d = new Date(secMs);
  const exactSecond = d.getUTCSeconds() !== 0 || d.getUTCMinutes() !== 0;
  return { ms: secMs, exactSecond };
}

/**
 * Conservative Layer 2 fallback matching when authoritative `accountKey` is
 * missing on at least one side (e.g. older remote Lever binary or Antigravity).
 * Intentionally disabled for Claude (whose resets round to the top of the hour)
 * and never matches on empty/untouched windows.
 */
function matchesHighEntropyWindows(a: Subscription, b: Subscription): boolean {
  const type = (a.provider.type || "").toLowerCase();
  if (!type || type !== (b.provider.type || "").toLowerCase()) return false;
  if (type === "claude") return false;
  if (!a.windows.length || !b.windows.length) return false;

  const mapA = new Map<string, { ms: number; exactSecond: boolean; minutes: number }>();
  for (const w of a.windows) {
    const parsed = normalizedResetSecond(w.resetsAt);
    if (!parsed) continue;
    mapA.set(`${w.group ?? ""}\0${w.id}\0${w.minutes ?? 0}`, {
      ...parsed,
      minutes: w.minutes ?? 0,
    });
  }
  if (mapA.size === 0) return false;

  let shared = 0;
  let hasExactSecond = false;
  let hasLongWindow = false;
  for (const w of b.windows) {
    const parsed = normalizedResetSecond(w.resetsAt);
    if (!parsed) continue;
    const key = `${w.group ?? ""}\0${w.id}\0${w.minutes ?? 0}`;
    const other = mapA.get(key);
    if (!other) continue;
    if (other.ms !== parsed.ms) return false;
    shared++;
    if (parsed.exactSecond) hasExactSecond = true;
    if ((w.minutes ?? 0) > SHORT_WINDOW_MAX_MINUTES) hasLongWindow = true;
  }
  if (shared === 0) return false;
  return hasExactSecond || (shared >= 2 && hasLongWindow);
}

/**
 * Determines whether two online live subscriptions represent the same underlying
 * subscription pool. Explicit `accountKey` mismatches ALWAYS return false.
 */
export function isSameSubscriptionPool(a: Subscription, b: Subscription): boolean {
  const typeA = (a.provider.type || "").toLowerCase();
  const typeB = (b.provider.type || "").toLowerCase();
  if (!typeA || typeA !== typeB) return false;

  const keyA = parseAccountKey(a.accountKey);
  const keyB = parseAccountKey(b.accountKey);
  if (keyA && keyB && keyA.prefix === keyB.prefix) {
    return keyA.value === keyB.value;
  }
  return matchesHighEntropyWindows(a, b);
}

function sampledTimestampMs(sub: Subscription): number {
  if (!sub.sampledAt) return 0;
  const ms = Date.parse(sub.sampledAt);
  return Number.isFinite(ms) ? ms : 0;
}

function shouldPreferCandidate(
  candidate: { host: UsageHostMeta; subscription: Subscription },
  current: { host: UsageHostMeta; subscription: Subscription },
  activeHostId: string,
): boolean {
  const candStale = Boolean(candidate.subscription.stale);
  const currStale = Boolean(current.subscription.stale);
  if (candStale !== currStale) return !candStale;

  const candMs = sampledTimestampMs(candidate.subscription);
  const currMs = sampledTimestampMs(current.subscription);
  if (candMs !== currMs) return candMs > currMs;

  if (candidate.host.id === activeHostId && current.host.id !== activeHostId) {
    return true;
  }
  if (!candidate.host.isRemote && current.host.isRemote && current.host.id !== activeHostId) {
    return true;
  }
  return false;
}

function latestTimestamp(values: Array<string | undefined>): string | undefined {
  let bestIso: string | undefined;
  let bestMs = 0;
  for (const iso of values) {
    if (!iso) continue;
    const ms = Date.parse(iso);
    if (Number.isFinite(ms) && ms > bestMs) {
      bestMs = ms;
      bestIso = iso;
    }
  }
  return bestIso;
}

function sortHostsForDisplay(
  hosts: UsageHostMeta[],
  activeHostId: string,
): UsageHostMeta[] {
  return [...hosts].sort((a, b) => {
    const rank = (h: UsageHostMeta) => {
      if (h.id === activeHostId) return 0;
      if (!h.isRemote) return 1;
      return 2;
    };
    return rank(a) - rank(b);
  });
}

/**
 * Aggregates per-host usage snapshots into Proposal A's deduplicated subscription
 * list + strictly isolated offline/degraded host issues.
 *
 * Invariants:
 * - Offline, unsupported, and errored hosts NEVER merge into online cards and
 *   NEVER fall back to local host data.
 * - Online hosts sharing the same subscription pool merge into one card using
 *   the freshest non-stale reading and listing all backing hosts.
 * - `activeHostSubscriptions` ONLY contains subscriptions available on the
 *   current executing host (so the sidebar ring never misleads the user).
 */
export function deduplicateHostSubscriptions(
  snapshots: readonly HostUsageSnapshot[],
  activeHostId: string,
  now = Date.now(),
): AggregatedMultiHostUsage {
  const ordered = [...snapshots].sort((a, b) => {
    const rank = (s: HostUsageSnapshot) => {
      if (s.host.id === activeHostId) return 0;
      if (!s.host.isRemote) return 1;
      if (s.host.online && s.status === "ready") return 2;
      if (s.host.online) return 3;
      return 4;
    };
    return rank(a) - rank(b);
  });

  type MutableGroup = {
    key: string;
    accountKey?: string;
    primary: { host: UsageHostMeta; subscription: Subscription };
    hosts: UsageHostMeta[];
    hostIds: Set<string>;
    sources: Array<{ host: UsageHostMeta; subscription: Subscription }>;
  };

  const groups: MutableGroup[] = [];
  const activeHostIssues: HostUsageIssue[] = [];
  const otherHostIssues: HostUsageIssue[] = [];
  const activeHostSnapshot = ordered.find((s) => s.host.id === activeHostId) ?? ordered[0];

  const pushIssue = (issue: HostUsageIssue) => {
    if (issue.host.id === activeHostId) activeHostIssues.push(issue);
    else otherHostIssues.push(issue);
  };

  for (const snap of ordered) {
    const { host, status } = snap;
    const isOffline = !host.online || status === "offline";
    if (isOffline) {
      const hadRaw = snap.subscriptions.some((s) => s.windows.length > 0);
      const liveCached = snap.subscriptions
        .map((s) => ({ ...s, windows: liveUsageWindows(s.windows, now), stale: true }))
        .filter((s) => s.windows.length > 0);
      pushIssue({
        key: `${host.id}:offline`,
        host,
        kind: "offline",
        cachedSubscriptions: liveCached,
        cachedExpired: hadRaw && liveCached.length === 0,
        lastUpdatedAt: latestTimestamp([
          snap.fetchedAt,
          ...snap.subscriptions.map((s) => s.sampledAt),
        ]),
      });
      continue;
    }

    if (status === "unsupported" || !host.supportsUsage) {
      pushIssue({
        key: `${host.id}:unsupported`,
        host,
        kind: "unsupported",
        cachedSubscriptions: [],
        cachedExpired: false,
      });
      continue;
    }

    if (status === "error") {
      const hadRaw = snap.subscriptions.some((s) => s.windows.length > 0);
      const liveCached = snap.subscriptions
        .map((s) => ({ ...s, windows: liveUsageWindows(s.windows, now), stale: true }))
        .filter((s) => s.windows.length > 0);
      pushIssue({
        key: `${host.id}:error`,
        host,
        kind: "error",
        cachedSubscriptions: liveCached,
        cachedExpired: hadRaw && liveCached.length === 0,
        lastUpdatedAt: latestTimestamp([
          snap.fetchedAt,
          ...snap.subscriptions.map((s) => s.sampledAt),
        ]),
        errorMessage: snap.errorMessage,
      });
      continue;
    }

    if (status === "loading" && snap.subscriptions.length === 0) {
      pushIssue({
        key: `${host.id}:loading`,
        host,
        kind: "loading",
        cachedSubscriptions: [],
        cachedExpired: false,
      });
      continue;
    }

    let liveCount = 0;
    let loadingCount = 0;
    let issueCount = 0;

    for (const rawSub of snap.subscriptions) {
      const liveWins = liveUsageWindows(rawSub.windows, now);
      if (liveWins.length > 0) {
        liveCount++;
        const sub: Subscription =
          liveWins.length === rawSub.windows.length
            ? rawSub
            : { ...rawSub, windows: liveWins };
        const candidate = { host, subscription: sub };
        const matched = groups.find((g) =>
          g.sources.some((src) => isSameSubscriptionPool(src.subscription, sub)),
        );
        if (matched) {
          matched.sources.push(candidate);
          if (!matched.hostIds.has(host.id)) {
            matched.hostIds.add(host.id);
            matched.hosts.push(host);
          }
          if (!matched.accountKey && sub.accountKey) {
            matched.accountKey = sub.accountKey;
          }
          if (shouldPreferCandidate(candidate, matched.primary, activeHostId)) {
            matched.primary = candidate;
          }
        } else {
          groups.push({
            key: sub.accountKey
              ? `acct:${sub.accountKey}`
              : `${host.id}:${sub.provider.id}`,
            accountKey: sub.accountKey,
            primary: candidate,
            hosts: [host],
            hostIds: new Set([host.id]),
            sources: [candidate],
          });
        }
        continue;
      }

      if (rawSub.notice === "usage.loading") {
        loadingCount++;
        continue;
      }

      if (rawSub.notice) {
        issueCount++;
        pushIssue({
          key: `${host.id}:read_failed:${rawSub.provider.id}`,
          host,
          kind: "read_failed",
          cachedSubscriptions: [],
          cachedExpired: false,
          failedSubscription: rawSub,
          lastUpdatedAt: rawSub.sampledAt ?? snap.fetchedAt,
        });
      }
    }

    if (liveCount === 0 && issueCount === 0 && loadingCount > 0) {
      pushIssue({
        key: `${host.id}:loading`,
        host,
        kind: "loading",
        cachedSubscriptions: [],
        cachedExpired: false,
      });
    }
  }

  const subscriptions: DeduplicatedSubscription[] = groups
    .map((g) => {
      const sortedHosts = sortHostsForDisplay(g.hosts, activeHostId);
      const includesActiveHost = g.hostIds.has(activeHostId);
      return {
        key: g.key,
        subscription: g.primary.subscription,
        primaryHost: g.primary.host,
        hosts: sortedHosts,
        sources: g.sources,
        includesActiveHost,
      };
    })
    .sort((a, b) => {
      if (a.includesActiveHost !== b.includesActiveHost) {
        return a.includesActiveHost ? -1 : 1;
      }
      const aHasLocal = a.hosts.some((h) => !h.isRemote);
      const bHasLocal = b.hosts.some((h) => !h.isRemote);
      if (aHasLocal !== bHasLocal) return aHasLocal ? -1 : 1;
      return 0;
    });

  // Active host's own live subscriptions for the sidebar ring (using freshest
  // merged reading when that online host shares a pool, and strictly empty when
  // the active host itself is offline/unsupported/errored).
  const activeHostSubscriptions: Subscription[] = [];
  if (
    activeHostSnapshot &&
    activeHostSnapshot.host.online &&
    activeHostSnapshot.status === "ready"
  ) {
    for (const item of subscriptions) {
      if (item.hosts.some((h) => h.id === activeHostSnapshot.host.id)) {
        activeHostSubscriptions.push(item.subscription);
      }
    }
  }

  return {
    subscriptions,
    activeHostIssues,
    otherHostIssues,
    activeHostSubscriptions,
    activeHostSnapshot,
  };
}
