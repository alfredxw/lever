import type { OfflineHostAttentionInfo } from "./attentionModel";

export interface MutedOfflineHostEntry {
  mutedAt: number;
  cachedPendingCount: number;
}

export type MutedOfflineHostsMap = Readonly<
  Record<string, MutedOfflineHostEntry>
>;

export const MUTED_OFFLINE_HOSTS_STORAGE_KEY = "lever:master:mutedOfflineHosts";

/**
 * Whether an offline host has an urgent condition that warrants an attention cue
 * (cached pending items waiting on that host, or expired cloud auth).
 */
export function isOfflineHostUrgent(host: OfflineHostAttentionInfo): boolean {
  if (host.cachedPendingCount > 0) return true;
  const stage = (host.disconnectStage ?? "").trim().toLowerCase();
  return stage === "cloud_auth_expired";
}

/**
 * Reconciles persisted muted offline hosts against the current offline list:
 * - Hosts that came back online (no longer offline) are pruned so a future
 *   disconnect is surfaced fresh.
 * - Muted hosts that gain new cached pending items or hit auth expiry are
 *   automatically unmuted so actionable items are never silently hidden.
 */
export function reconcileMutedOfflineHosts(
  muted: MutedOfflineHostsMap,
  offlineHosts: readonly OfflineHostAttentionInfo[],
): { next: Record<string, MutedOfflineHostEntry>; changed: boolean } {
  const byId = new Map(offlineHosts.map((host) => [host.hostId, host]));
  const next: Record<string, MutedOfflineHostEntry> = {};
  let changed = false;

  for (const [hostId, entry] of Object.entries(muted)) {
    const current = byId.get(hostId);
    if (!current) {
      changed = true;
      continue;
    }
    const stage = (current.disconnectStage ?? "").trim().toLowerCase();
    if (
      stage === "cloud_auth_expired" ||
      current.cachedPendingCount > entry.cachedPendingCount
    ) {
      changed = true;
      continue;
    }
    next[hostId] = entry;
  }

  return { next, changed };
}

export function muteOfflineHost(
  muted: MutedOfflineHostsMap,
  host: OfflineHostAttentionInfo,
  nowMs = Date.now(),
): Record<string, MutedOfflineHostEntry> {
  return {
    ...muted,
    [host.hostId]: {
      mutedAt: nowMs,
      cachedPendingCount: host.cachedPendingCount,
    },
  };
}

export function unmuteOfflineHost(
  muted: MutedOfflineHostsMap,
  hostId: string,
): Record<string, MutedOfflineHostEntry> {
  if (!(hostId in muted)) return { ...muted };
  const next = { ...muted };
  delete next[hostId];
  return next;
}

export function partitionOfflineHosts(
  offlineHosts: readonly OfflineHostAttentionInfo[],
  muted: MutedOfflineHostsMap,
): {
  visible: OfflineHostAttentionInfo[];
  hidden: OfflineHostAttentionInfo[];
  hasUrgent: boolean;
} {
  const visible: OfflineHostAttentionInfo[] = [];
  const hidden: OfflineHostAttentionInfo[] = [];
  for (const host of offlineHosts) {
    const entry = muted[host.hostId];
    const stage = (host.disconnectStage ?? "").trim().toLowerCase();
    const stillMuted =
      Boolean(entry) &&
      stage !== "cloud_auth_expired" &&
      host.cachedPendingCount <= (entry?.cachedPendingCount ?? 0);
    if (stillMuted) {
      hidden.push(host);
    } else {
      visible.push(host);
    }
  }
  const hasUrgent = visible.some(isOfflineHostUrgent);
  return { visible, hidden, hasUrgent };
}

export function parseMutedOfflineHosts(
  raw: string | null | undefined,
): Record<string, MutedOfflineHostEntry> {
  if (!raw) return {};
  try {
    const parsed: unknown = JSON.parse(raw);
    if (!parsed || typeof parsed !== "object") return {};
    const out: Record<string, MutedOfflineHostEntry> = {};
    for (const [hostId, value] of Object.entries(parsed)) {
      if (!value || typeof value !== "object") continue;
      const mutedAt = (value as { mutedAt?: unknown }).mutedAt;
      const cachedPendingCount = (value as { cachedPendingCount?: unknown })
        .cachedPendingCount;
      if (typeof mutedAt === "number" && Number.isFinite(mutedAt)) {
        out[hostId] = {
          mutedAt,
          cachedPendingCount:
            typeof cachedPendingCount === "number" &&
            Number.isFinite(cachedPendingCount) &&
            cachedPendingCount >= 0
              ? cachedPendingCount
              : 0,
        };
      }
    }
    return out;
  } catch {
    return {};
  }
}

export function formatOfflineRouteLabel(
  host: Pick<OfflineHostAttentionInfo, "route" | "accessMode" | "lastRoute">,
  zh: boolean,
): string {
  const mode = (host.accessMode ?? "").trim().toLowerCase();
  const route = (host.route ?? "").trim().toLowerCase();
  const last = (host.lastRoute ?? "").trim().toLowerCase();

  const pick = (cn: string, en: string) => (zh ? cn : en);

  if (route === "via" || mode === "via") return pick("SSH 共享", "SSH Shared");
  if (route === "ssh" || mode === "ssh") return pick("SSH 直连", "SSH Direct");
  if (route === "lan") {
    return mode === "lan_only"
      ? pick("内网直连", "LAN Direct")
      : pick("局域网直连", "LAN");
  }
  if (route === "relay") {
    return mode === "relay" || mode === "standalone_relay"
      ? pick("自建中继", "Self-hosted Relay")
      : pick("云端中继", "Cloud Relay");
  }
  if (mode === "cloud" || mode === "cloud_lan") {
    return pick("云端中继", "Cloud Relay");
  }
  if (mode === "relay" || mode === "standalone_relay") {
    return pick("自建中继", "Self-hosted Relay");
  }
  if (mode === "lan" || mode === "lan_only") {
    return pick("内网直连", "LAN Direct");
  }
  if (last === "via") return pick("SSH 共享", "SSH Shared");
  if (last === "ssh") return pick("SSH 直连", "SSH Direct");
  if (last === "lan" || last === "lan_only") return pick("局域网直连", "LAN");
  if (last === "relay" || last === "cloud" || last === "cloud_lan") {
    return pick("云端中继", "Cloud Relay");
  }
  return pick("远程连接", "Remote");
}

export function formatOfflineDiagnosis(
  host: Pick<
    OfflineHostAttentionInfo,
    | "accessMode"
    | "route"
    | "lastRoute"
    | "disconnectStage"
    | "disconnectReason"
    | "canWakeSsh"
    | "reconnecting"
  >,
  zh: boolean,
  activeReconnecting = false,
): { headline: string; detail?: string } {
  const pick = (cn: string, en: string) => (zh ? cn : en);
  if (activeReconnecting || host.reconnecting) {
    return {
      headline: pick(
        "正在尝试重新连接…",
        "Reconnecting to remote device…",
      ),
    };
  }
  if (host.accessMode === "via" || host.lastRoute === "via") {
    return {
      headline: pick(
        "共享连接已断开，请检查中转设备与 SSH 状态",
        "Shared relay disconnected; check the jump host and SSH connection",
      ),
    };
  }
  const stage = (host.disconnectStage ?? "").trim().toLowerCase();
  const reason = (host.disconnectReason ?? "").trim();
  const mode = (host.accessMode ?? "").trim().toLowerCase();

  switch (stage) {
    case "cloud_auth_expired":
      return {
        headline: pick(
          "云端登录已过期，请前往设备设置重新登录",
          "Cloud sign-in expired; sign in again in Remote devices",
        ),
        detail: reason || undefined,
      };
    case "cloud_unreachable":
      return {
        headline: pick(
          "暂时无法连接云端控制面，正在自动重试",
          "Unable to reach cloud control plane; retrying automatically",
        ),
        detail: reason || undefined,
      };
    case "relay_timeout":
      return {
        headline: pick(
          "等待目标设备响应超时，可重试连接",
          "Timed out waiting for device response",
        ),
        detail: reason || undefined,
      };
    case "relay_unreachable":
      return {
        headline:
          mode === "standalone_relay"
            ? pick(
                "与自建中继连接已断开",
                "Disconnected from self-hosted relay",
              )
            : pick("与云端中继连接已断开", "Disconnected from cloud relay"),
        detail: reason || undefined,
      };
    case "host_offline":
      return {
        headline: host.canWakeSsh
          ? pick(
              "远端节点未运行，可尝试通过 SSH 唤醒",
              "Remote Lever daemon isn't running; try SSH Wake",
            )
          : pick(
              "设备处于关机、休眠或未启动 Lever",
              "Device is powered off, asleep, or Lever isn't running",
            ),
        detail: reason || undefined,
      };
    case "lan_unreachable":
      return {
        headline: host.canWakeSsh
          ? pick(
              "局域网直连不可达，可重连或通过 SSH 唤醒",
              "LAN unreachable; reconnect or use SSH Wake",
            )
          : pick(
              "局域网暂时无法连接该设备",
              "Unable to reach device over LAN",
            ),
        detail: reason || undefined,
      };
    case "ssh_unreachable":
      return {
        headline: pick(
          "SSH 隧道已断开，请检查网络或重连",
          "SSH tunnel disconnected; check network or reconnect",
        ),
        detail: reason || undefined,
      };
    default:
      if (mode === "ssh" || host.route === "ssh") {
        return {
          headline: pick(
            "SSH 连接已断开",
            "SSH connection disconnected",
          ),
          detail: reason || undefined,
        };
      }
      if (mode === "cloud" || mode === "cloud_lan") {
        return {
          headline: pick(
            "设备当前离线或处于休眠状态",
            "Device is offline or asleep",
          ),
          detail: reason || undefined,
        };
      }
      return {
        headline: pick(
          "远端设备离线，未计入在线主机状态",
          "Device is offline",
        ),
        detail: reason || undefined,
      };
  }
}
