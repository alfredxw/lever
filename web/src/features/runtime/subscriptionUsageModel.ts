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
  accountLabel?: string;
  plan?: string;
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
  if (data.accountLabel !== undefined) {
    out.accountLabel = data.accountLabel;
  }
  if (data.plan !== undefined) {
    out.plan = data.plan;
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
    const rawWindows = usage?.windows ?? [];
    const windows = liveUsageWindows(rawWindows, now);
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
          accountLabel: usage?.accountLabel,
          plan: usage?.plan,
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
    if (rawWindows.length > 0) {
      return [{ provider, windows, notice: "usage.loading" }];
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
          accountLabel: item.accountLabel,
          plan: item.plan,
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
          accountLabel: item.accountLabel,
          plan: item.plan,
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
  failedSubscriptions?: Subscription[];
  loadingSubscriptions?: Subscription[];
  lastUpdatedAt?: string;
  errorMessage?: string;
}

export type HostIssueSeverity = "danger" | "attention" | "info";

export function hostIssueFailedSubscriptions(
  issue: Pick<HostUsageIssue, "failedSubscription" | "failedSubscriptions">,
): Subscription[] {
  if (issue.failedSubscriptions?.length) return issue.failedSubscriptions;
  return issue.failedSubscription ? [issue.failedSubscription] : [];
}

export function hostIssueSeverity(issue: HostUsageIssue): HostIssueSeverity {
  if (issue.kind === "offline" || issue.kind === "unsupported") {
    return "attention";
  }
  if (issue.kind === "error") {
    return "danger";
  }
  if (issue.kind === "loading") {
    return "info";
  }
  const failed = hostIssueFailedSubscriptions(issue);
  if (!failed.length) return "danger";
  if (
    failed.some(
      (sub) =>
        sub.notice !== "usage.noAllowance" &&
        sub.notice !== "usage.backendUpdate",
    )
  ) {
    return "danger";
  }
  if (failed.some((sub) => sub.notice === "usage.backendUpdate")) {
    return "attention";
  }
  return "info";
}

export interface SidebarTriggerItem {
  subscription: Subscription;
  /** Host label to prefix in tooltip (undefined in single-host mode). */
  hostLabel?: string;
}

export interface SidebarTriggerUsage {
  items: SidebarTriggerItem[];
  /** True when rings fall back to other online hosts because the active host has no live readings. */
  fromOtherHosts: boolean;
  /** Indicator dot tone when the active host is offline or degraded. */
  alertTone?: "attention" | "danger";
  activeOffline: boolean;
  activeDegraded: boolean;
  degradedIssues: HostUsageIssue[];
}

/**
 * Resolves the sidebar usage trigger state from aggregated multi-host usage:
 * - Active host offline: keeps rings empty and surfaces an attention dot.
 * - Active host online with its own live subscriptions: shows those rings (plus
 *   an alert dot if another provider on the active host failed to read).
 * - Active host online with 0 live subscriptions: falls back to already-loaded
 *   live subscriptions from other online hosts (with source host tooltips) so
 *   rings stay visible instead of collapsing to a bare gauge, while still
 *   surfacing an alert dot when the active host itself is degraded.
 */
export function resolveSidebarTriggerUsage(
  aggregated: AggregatedMultiHostUsage,
  multiHost: boolean,
): SidebarTriggerUsage {
  const activeSnapshot = aggregated.activeHostSnapshot;
  const activeOffline = Boolean(
    activeSnapshot &&
      (!activeSnapshot.host.online || activeSnapshot.status === "offline"),
  );
  const degradedIssues = activeOffline
    ? []
    : aggregated.activeHostIssues.filter(
        (issue) =>
          issue.kind !== "offline" &&
          issue.kind !== "loading" &&
          hostIssueSeverity(issue) !== "info",
      );
  const activeDegraded = degradedIssues.length > 0;

  let alertTone: "attention" | "danger" | undefined;
  if (activeOffline) {
    alertTone = "attention";
  } else if (degradedIssues.some((i) => hostIssueSeverity(i) === "danger")) {
    alertTone = "danger";
  } else if (degradedIssues.some((i) => hostIssueSeverity(i) === "attention")) {
    alertTone = "attention";
  }

  if (activeOffline) {
    return {
      items: [],
      fromOtherHosts: false,
      alertTone,
      activeOffline,
      activeDegraded: false,
      degradedIssues: [],
    };
  }

  const activeItems = aggregated.subscriptions.filter(
    (item) => item.includesActiveHost && item.subscription.windows.length > 0,
  );
  if (activeItems.length > 0) {
    const activeLabel = multiHost ? activeSnapshot?.host.name : undefined;
    return {
      items: activeItems.map((item) => ({
        subscription: item.subscription,
        hostLabel: activeLabel,
      })),
      fromOtherHosts: false,
      alertTone,
      activeOffline,
      activeDegraded,
      degradedIssues,
    };
  }

  const fallbackItems = aggregated.subscriptions.filter(
    (item) => item.subscription.windows.length > 0,
  );
  if (fallbackItems.length > 0) {
    return {
      items: fallbackItems.map((item) => ({
        subscription: item.subscription,
        hostLabel:
          item.hosts.map((h) => h.name).join(" · ") || item.primaryHost.name,
      })),
      fromOtherHosts: true,
      alertTone,
      activeOffline,
      activeDegraded,
      degradedIssues,
    };
  }

  return {
    items: [],
    fromOtherHosts: false,
    alertTone,
    activeOffline,
    activeDegraded,
    degradedIssues,
  };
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
    const loadingSubs: Subscription[] = [];
    const failedSubs: Subscription[] = [];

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
        loadingSubs.push(rawSub);
        continue;
      }

      if (rawSub.notice) {
        failedSubs.push(rawSub);
      }
    }

    if (failedSubs.length > 0) {
      pushIssue({
        key: `${host.id}:read_failed`,
        host,
        kind: "read_failed",
        cachedSubscriptions: [],
        cachedExpired: false,
        failedSubscription: failedSubs[0],
        failedSubscriptions: failedSubs,
        loadingSubscriptions: loadingSubs.length > 0 ? loadingSubs : undefined,
        lastUpdatedAt: latestTimestamp([
          snap.fetchedAt,
          ...failedSubs.map((s) => s.sampledAt),
        ]),
      });
    } else if (liveCount === 0 && loadingSubs.length > 0) {
      pushIssue({
        key: `${host.id}:loading`,
        host,
        kind: "loading",
        cachedSubscriptions: [],
        cachedExpired: false,
        loadingSubscriptions: loadingSubs,
      });
    }
  }

  const subscriptions: DeduplicatedSubscription[] = groups
    .map((g) => {
      const sortedHosts = sortHostsForDisplay(g.hosts, activeHostId);
      const includesActiveHost = g.hostIds.has(activeHostId);
      let primarySub = g.primary.subscription;
      if (!primarySub.accountLabel || !primarySub.plan) {
        const accountLabel =
          primarySub.accountLabel ||
          g.sources.find((s) => s.subscription.accountLabel)?.subscription
            .accountLabel;
        const plan =
          primarySub.plan ||
          g.sources.find((s) => s.subscription.plan)?.subscription.plan;
        if (accountLabel !== primarySub.accountLabel || plan !== primarySub.plan) {
          primarySub = { ...primarySub, accountLabel, plan };
        }
      }
      return {
        key: g.key,
        subscription: primarySub,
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

/**
 * Formats optional read-only account metadata (`email · Plan`) without repeating
 * text already present in the connection's display title.
 */
export function formatSubscriptionMeta(
  meta: Pick<Subscription, "accountLabel" | "plan">,
  title?: string,
): string {
  const label = meta.accountLabel?.trim() ?? "";
  const plan = meta.plan?.trim() ?? "";
  const titleLower = (title ?? "").trim().toLowerCase();
  const parts: string[] = [];
  if (label && label.toLowerCase() !== titleLower) {
    parts.push(label);
  }
  if (plan && !titleLower.includes(plan.toLowerCase())) {
    parts.push(plan);
  }
  return parts.join(" · ");
}

/**
 * Returns the tightest remaining percentage (0..100) for a subscription's live
 * windows, or `null` when no live windows are present.
 */
export function subscriptionRemainingPercent(
  windows: UsageWindow[],
  providerType?: string,
  now = Date.now(),
): number | null {
  const live = liveUsageWindows(windows, now);
  if (!live.length) return null;
  const { maxUsed } = summarizeUsageRing(live, providerType);
  return Math.max(0, Math.min(100, Math.round(100 - maxUsed)));
}

function subscriptionSoonestResetMs(
  windows: UsageWindow[],
  now = Date.now(),
): number {
  let exhaustedReset = Infinity;
  let anyReset = Infinity;
  for (const w of windows) {
    if (!w.resetsAt) continue;
    const ms = Date.parse(w.resetsAt);
    if (!Number.isFinite(ms) || ms <= now) continue;
    if (w.usedPercent >= 95 && ms < exhaustedReset) exhaustedReset = ms;
    if (ms < anyReset) anyReset = ms;
  }
  return exhaustedReset < Infinity ? exhaustedReset : anyReset;
}

export interface DeduplicatedSingleHostSubscription {
  key: string;
  subscription: Subscription;
  providerIds: string[];
}

/**
 * Deduplicates same-account subscriptions on a single host using `isSameSubscriptionPool`
 * while preserving notice-only entries (loading / readFailed / noAllowance).
 */
export function deduplicateSingleHostSubscriptions(
  subscriptions: readonly Subscription[],
): DeduplicatedSingleHostSubscription[] {
  const out: DeduplicatedSingleHostSubscription[] = [];
  for (const sub of subscriptions) {
    if (!sub.windows.length) {
      out.push({
        key: sub.provider.id,
        subscription: sub,
        providerIds: [sub.provider.id],
      });
      continue;
    }
    const existing = out.find(
      (item) =>
        item.subscription.windows.length > 0 &&
        isSameSubscriptionPool(item.subscription, sub),
    );
    if (!existing) {
      out.push({
        key: sub.accountKey ? `acct:${sub.accountKey}` : sub.provider.id,
        subscription: sub,
        providerIds: [sub.provider.id],
      });
      continue;
    }
    if (!existing.providerIds.includes(sub.provider.id)) {
      existing.providerIds.push(sub.provider.id);
    }
    const preferNew =
      (Boolean(existing.subscription.stale) && !sub.stale) ||
      (Boolean(existing.subscription.stale) === Boolean(sub.stale) &&
        sampledTimestampMs(sub) > sampledTimestampMs(existing.subscription));
    const chosen = preferNew ? sub : existing.subscription;
    const other = preferNew ? existing.subscription : sub;
    existing.subscription = {
      ...chosen,
      accountLabel: chosen.accountLabel || other.accountLabel,
      plan: chosen.plan || other.plan,
    };
  }
  return out;
}

export interface ProviderSubscriptionGroup<T> {
  type: string;
  items: T[];
  /** True only when 2+ subscriptions share the same provider type. */
  grouped: boolean;
}

/**
 * Groups subscriptions by canonical provider type when a type has 2+ accounts,
 * sorting accounts inside multi-account groups by healthiest remaining quota
 * first (and soonest reset among exhausted accounts). Single-account types stay
 * ungrouped (`grouped: false`) so single-account UX remains unchanged.
 */
export function groupSubscriptionsByProvider<T>(
  items: readonly T[],
  getSubscription: (item: T) => Subscription,
  now = Date.now(),
): ProviderSubscriptionGroup<T>[] {
  const order: string[] = [];
  const buckets = new Map<string, T[]>();
  for (const item of items) {
    const sub = getSubscription(item);
    const type = (sub.provider.type || sub.provider.id).toLowerCase();
    const list = buckets.get(type);
    if (list) list.push(item);
    else {
      order.push(type);
      buckets.set(type, [item]);
    }
  }
  return order.map((type) => {
    const list = buckets.get(type) ?? [];
    const grouped = list.length >= 2;
    if (!grouped) {
      return { type, items: list, grouped: false };
    }
    const sorted = [...list].sort((a, b) => {
      const subA = getSubscription(a);
      const subB = getSubscription(b);
      const remA = subscriptionRemainingPercent(subA.windows, type, now);
      const remB = subscriptionRemainingPercent(subB.windows, type, now);
      const hasA = remA !== null;
      const hasB = remB !== null;
      if (hasA !== hasB) return hasA ? -1 : 1;
      if (!hasA || !hasB) return 0;
      const staleA = Boolean(subA.stale);
      const staleB = Boolean(subB.stale);
      if (staleA !== staleB) return staleA ? 1 : -1;
      if (remA === 0 && remB === 0) {
        const resetA = subscriptionSoonestResetMs(subA.windows, now);
        const resetB = subscriptionSoonestResetMs(subB.windows, now);
        if (resetA !== resetB) return resetA - resetB;
      }
      if (remA !== remB) return remB - remA;
      return 0;
    });
    return { type, items: sorted, grouped: true };
  });
}

/**
 * Picks up to `maxCount` subscriptions for the compact sidebar ring strip.
 * - When `subscriptions.length <= maxCount`, preserves existing order so
 *   single-account setups never jump around.
 * - When overflowing (`> maxCount`), picks the tightest (highest-used) account
 *   of each distinct provider type first so no provider family gets crowded out,
 *   then fills remaining slots by highest used percentage.
 */
export function selectSidebarSummaryRings(
  subscriptions: readonly Subscription[],
  maxCount = 3,
): Subscription[] {
  if (subscriptions.length <= maxCount) {
    return [...subscriptions];
  }
  const scored = subscriptions.map((sub, index) => ({
    sub,
    index,
    type: (sub.provider.type || sub.provider.id).toLowerCase(),
    used: summarizeUsageRing(
      sub.windows,
      sub.provider.type || sub.provider.id,
    ).maxUsed,
  }));

  const byUsedDesc = (
    a: (typeof scored)[number],
    b: (typeof scored)[number],
  ) => b.used - a.used || a.index - b.index;

  // Pick the most urgent account per provider family first.
  const bestByType = new Map<string, (typeof scored)[number]>();
  for (const entry of scored) {
    const prev = bestByType.get(entry.type);
    if (!prev || byUsedDesc(entry, prev) < 0) {
      bestByType.set(entry.type, entry);
    }
  }
  const chosen = [...bestByType.values()].sort(byUsedDesc).slice(0, maxCount);
  const chosenSet = new Set(chosen.map((e) => e.index));

  if (chosen.length < maxCount) {
    const remaining = scored
      .filter((entry) => !chosenSet.has(entry.index))
      .sort(byUsedDesc);
    for (const entry of remaining) {
      if (chosen.length >= maxCount) break;
      chosen.push(entry);
      chosenSet.add(entry.index);
    }
  }

  return chosen.sort(byUsedDesc).map((entry) => entry.sub);
}

const GENERIC_PROVIDER_PREFIX =
  /^(?:codex|claude\s*code|claude|antigravity|pi|dsh)\s*(?:[·•:\-–—/|]\s*|\s+)?/i;
const GENERIC_INSTANCE_LABEL = /^(?:new\s+instance|新实例|local|default|默认)$/i;

/**
 * Computes a tiny 1–2 char disambiguating badge for sidebar rings when multiple
 * visible rings share the same provider icon (e.g. 2+ Codex accounts).
 */
export function subscriptionCollisionTag(
  sub: Pick<Subscription, "provider" | "accountLabel">,
  siblingIndex: number,
): string {
  const rawName = (sub.provider.name || "").trim();
  const stripped = rawName.replace(GENERIC_PROVIDER_PREFIX, "").trim();
  if (stripped && !GENERIC_INSTANCE_LABEL.test(stripped)) {
    const numMatch = stripped.match(/#?(\d{1,2})$/);
    if (numMatch && stripped.length <= 4) {
      return numMatch[1];
    }
    const chars = Array.from(stripped);
    const first = chars[0] ?? "";
    if (first && first.charCodeAt(0) > 0x7f) {
      return first;
    }
    return chars
      .filter((c) => /[A-Za-z0-9]/.test(c))
      .slice(0, 2)
      .join("")
      .toUpperCase();
  }
  const label = (sub.accountLabel || "").trim();
  if (label) {
    const head = (label.split("@")[0] ?? label).trim();
    const chars = Array.from(head);
    const first = chars[0] ?? "";
    if (first && first.charCodeAt(0) > 0x7f) {
      return first;
    }
    const token = chars
      .filter((c) => /[A-Za-z0-9]/.test(c))
      .slice(0, 2)
      .join("")
      .toUpperCase();
    if (token) return token;
  }
  return String(siblingIndex + 1);
}

/**
 * Finds sibling configured providers on the same host that resolved to the same
 * underlying subscription `accountKey`.
 */
export function findDuplicateAccountSiblings(
  provider: ProviderInfo,
  providers: readonly ProviderInfo[],
  usageByProviderId: ReadonlyMap<string, ProviderUsage | undefined>,
): ProviderInfo[] {
  const key = usageByProviderId.get(provider.id)?.accountKey?.trim();
  if (!key) return [];
  return providers.filter((other) => {
    if (other.id === provider.id || other.type !== provider.type) return false;
    const otherKey = usageByProviderId.get(other.id)?.accountKey?.trim();
    return Boolean(otherKey && otherKey === key);
  });
}

const FATAL_ERROR_PATTERNS = [
  "unauthorized",
  "unauthenticated",
  "invalid api key",
  "invalid_api_key",
  "authentication failed",
  "failed to authenticate",
  "oauth token has expired",
  "not logged in",
  "please run /login",
  "context_window_exceeded",
  "context length exceeded",
  "model_not_found",
];

const USAGE_LIMIT_ERROR_PATTERNS = [
  "usage_limit_exceeded",
  "usage_limit",
  "usage limit",
  "hit your limit",
  "limit reached",
  "5-hour limit",
  "weekly limit",
  "session limit reached",
  "subscription limit",
  "quota exceeded",
  "resets at",
  "resets in",
];

export function isUsageLimitFailure(run: {
  status?: string;
  error?: string;
  autoRetryReason?: string;
}): boolean {
  if (run.status !== "failed") return false;
  if (run.autoRetryReason === "usage_limit") return true;
  const lower = (run.error ?? "").trim().toLowerCase();
  if (!lower) return false;
  if (FATAL_ERROR_PATTERNS.some((m) => lower.includes(m))) return false;
  return USAGE_LIMIT_ERROR_PATTERNS.some((m) => lower.includes(m));
}

export interface SwitchableAccountCandidate {
  provider: ProviderInfo;
  remainingPercent?: number;
  accountLabel?: string;
  plan?: string;
}

/**
 * Picks the best healthy same-type alternative account to switch to when a run
 * hits a subscription usage limit. Excludes the current provider, any sibling
 * sharing the same `accountKey` or `configPath`, and any account already known
 * to have 0% remaining quota.
 */
export function pickBestAlternativeAccount(
  currentProviderId: string,
  providers: readonly ProviderInfo[],
  usageByProviderId: ReadonlyMap<string, ProviderUsage | undefined>,
  now = Date.now(),
): SwitchableAccountCandidate | null {
  const current = providers.find((p) => p.id === currentProviderId);
  if (!current) return null;
  const currentUsage = usageByProviderId.get(current.id);
  const currentAccountKey = currentUsage?.accountKey?.trim() || "";
  const currentConfigPath = (current.configPath || "").trim();

  const candidates: Array<
    SwitchableAccountCandidate & {
      hasKnownQuota: boolean;
      stale: boolean;
      index: number;
    }
  > = [];

  providers.forEach((p, index) => {
    if (p.id === current.id || p.type !== current.type) return;
    if (!p.enabled || !p.available || !p.installed || p.loginStatus === "signedOut") {
      return;
    }
    if (
      currentConfigPath &&
      p.configPath &&
      p.configPath.trim() === currentConfigPath
    ) {
      return;
    }
    const usage = usageByProviderId.get(p.id);
    const otherKey = usage?.accountKey?.trim() || "";
    if (currentAccountKey && otherKey && otherKey === currentAccountKey) {
      return;
    }
    const remaining = usage
      ? subscriptionRemainingPercent(usage.windows ?? [], p.type, now)
      : null;
    if (remaining !== null && remaining <= 0 && !usage?.stale) {
      return;
    }
    candidates.push({
      provider: p,
      remainingPercent: remaining ?? undefined,
      accountLabel: usage?.accountLabel,
      plan: usage?.plan,
      hasKnownQuota: remaining !== null,
      stale: Boolean(usage?.stale),
      index,
    });
  });

  if (!candidates.length) return null;

  candidates.sort((a, b) => {
    // Prefer fresh known remaining quota over stale or unknown.
    const aFreshKnown = a.hasKnownQuota && !a.stale;
    const bFreshKnown = b.hasKnownQuota && !b.stale;
    if (aFreshKnown !== bFreshKnown) return aFreshKnown ? -1 : 1;
    if (a.hasKnownQuota !== b.hasKnownQuota) return a.hasKnownQuota ? -1 : 1;
    if (
      a.remainingPercent !== undefined &&
      b.remainingPercent !== undefined &&
      a.remainingPercent !== b.remainingPercent
    ) {
      return b.remainingPercent - a.remainingPercent;
    }
    return a.index - b.index;
  });

  const best = candidates[0];
  return {
    provider: best.provider,
    remainingPercent: best.remainingPercent,
    accountLabel: best.accountLabel,
    plan: best.plan,
  };
}
