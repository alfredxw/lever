import { useCallback, useEffect, useMemo, useState } from "react";
import {
  ArrowUpRight,
  BellOff,
  Eye,
  Laptop,
  RefreshCw,
  Server,
  Settings2,
  Terminal,
  WifiOff,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import { cn } from "@/lib/utils";
import {
  formatWaitDuration,
  type OfflineHostAttentionInfo,
} from "./attentionModel";
import {
  MUTED_OFFLINE_HOSTS_STORAGE_KEY,
  formatOfflineDiagnosis,
  formatOfflineRouteLabel,
  muteOfflineHost,
  parseMutedOfflineHosts,
  partitionOfflineHosts,
  reconcileMutedOfflineHosts,
  unmuteOfflineHost,
  type MutedOfflineHostEntry,
} from "./offlineHostsModel";

function readStoredMuted(): Record<string, MutedOfflineHostEntry> {
  try {
    return parseMutedOfflineHosts(
      localStorage.getItem(MUTED_OFFLINE_HOSTS_STORAGE_KEY),
    );
  } catch {
    return {};
  }
}

function writeStoredMuted(next: Record<string, MutedOfflineHostEntry>) {
  try {
    if (Object.keys(next).length === 0) {
      localStorage.removeItem(MUTED_OFFLINE_HOSTS_STORAGE_KEY);
    } else {
      localStorage.setItem(
        MUTED_OFFLINE_HOSTS_STORAGE_KEY,
        JSON.stringify(next),
      );
    }
  } catch {
    // Ignore storage quota / private-browsing errors.
  }
}

function OfflineDeviceIcon({ platform }: { platform?: string }) {
  const normalized = (platform ?? "").trim().toLowerCase();
  if (normalized === "linux") {
    return (
      <Server
        className="size-3.5 shrink-0 text-muted-foreground"
        aria-hidden="true"
      />
    );
  }
  return (
    <Laptop
      className="size-3.5 shrink-0 text-muted-foreground"
      aria-hidden="true"
    />
  );
}

export function MasterOfflineHostsPopover({
  offlineHosts,
  nowMs,
  zh,
  onReconnectHost,
  onWakeHostSSH,
  onFocusHostPending,
  onOpenRemoteDevices,
}: {
  offlineHosts: readonly OfflineHostAttentionInfo[];
  nowMs: number;
  zh: boolean;
  onReconnectHost?: (nodeId: string) => void | Promise<void>;
  onWakeHostSSH?: (nodeId: string) => void | Promise<void>;
  onFocusHostPending?: (hostId: string) => void;
  onOpenRemoteDevices?: () => void;
}) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const [showHidden, setShowHidden] = useState(false);
  const [muted, setMuted] = useState<Record<string, MutedOfflineHostEntry>>(
    () => readStoredMuted(),
  );
  const [reconnectingIds, setReconnectingIds] = useState<
    Readonly<Record<string, boolean>>
  >({});
  const [wakingIds, setWakingIds] = useState<Readonly<Record<string, boolean>>>(
    {},
  );

  // Auto-prune hosts that come back online or gain urgent cached items.
  useEffect(() => {
    setMuted((prev) => {
      const { next, changed } = reconcileMutedOfflineHosts(prev, offlineHosts);
      if (!changed) return prev;
      writeStoredMuted(next);
      return next;
    });
  }, [offlineHosts]);

  const { visible, hidden, hasUrgent } = useMemo(
    () => partitionOfflineHosts(offlineHosts, muted),
    [offlineHosts, muted],
  );

  // Close popover if all visible offline hosts disappear (e.g. reconnected or muted).
  useEffect(() => {
    if (visible.length === 0 && !showHidden && open) {
      setOpen(false);
    }
  }, [visible.length, showHidden, open]);

  const handleMute = useCallback(
    (host: OfflineHostAttentionInfo) => {
      const willBeEmpty = visible.length <= 1 && !showHidden;
      setMuted((prev) => {
        const next = muteOfflineHost(prev, host);
        writeStoredMuted(next);
        return next;
      });
      if (willBeEmpty) setOpen(false);
      toast(
        t("attentionInbox.offlineMutedToast", {
          name: host.name,
          defaultValue: "已暂时隐藏「{{name}}」的离线提示，上线后自动恢复",
        }),
        {
          action: {
            label: t("attentionInbox.bulkUndoAction", { defaultValue: "撤销" }),
            onClick: () => {
              setMuted((prev) => {
                const next = unmuteOfflineHost(prev, host.hostId);
                writeStoredMuted(next);
                return next;
              });
            },
          },
        },
      );
    },
    [visible.length, showHidden, t],
  );

  const handleUnmute = useCallback((hostId: string) => {
    setMuted((prev) => {
      const next = unmuteOfflineHost(prev, hostId);
      writeStoredMuted(next);
      return next;
    });
  }, []);

  const handleReconnect = useCallback(
    async (hostId: string) => {
      if (!onReconnectHost || reconnectingIds[hostId] || wakingIds[hostId]) {
        return;
      }
      setReconnectingIds((prev) => ({ ...prev, [hostId]: true }));
      try {
        await onReconnectHost(hostId);
      } finally {
        setReconnectingIds((prev) => {
          const next = { ...prev };
          delete next[hostId];
          return next;
        });
      }
    },
    [onReconnectHost, reconnectingIds, wakingIds],
  );

  const handleWake = useCallback(
    async (hostId: string) => {
      if (!onWakeHostSSH || wakingIds[hostId] || reconnectingIds[hostId]) {
        return;
      }
      setWakingIds((prev) => ({ ...prev, [hostId]: true }));
      try {
        await onWakeHostSSH(hostId);
      } finally {
        setWakingIds((prev) => {
          const next = { ...prev };
          delete next[hostId];
          return next;
        });
      }
    },
    [onWakeHostSSH, wakingIds, reconnectingIds],
  );

  if (visible.length === 0) return null;

  const triggerLabel = t("attentionInbox.offlineTriggerTitle", {
    count: visible.length,
    defaultValue: "{{count}} 台远程设备离线",
  });

  const renderHostRow = (
    host: OfflineHostAttentionInfo,
    isMutedRow: boolean,
  ) => {
    const syncIso = host.lastSyncedAt || host.lastSeenAt;
    const syncMs = syncIso ? Date.parse(syncIso) : 0;
    const syncAge = syncMs > 0 ? formatWaitDuration(syncMs, nowMs, zh) : "";
    const isReconnecting = Boolean(
      reconnectingIds[host.hostId] || host.reconnecting,
    );
    const isWaking = Boolean(wakingIds[host.hostId]);
    const busy = isReconnecting || isWaking;
    const routeLabel = formatOfflineRouteLabel(host, zh);
    const diagnosis = formatOfflineDiagnosis(host, zh, isReconnecting);
    const showWake =
      Boolean(host.canWakeSsh) &&
      host.accessMode !== "ssh" &&
      host.route !== "ssh" &&
      Boolean(onWakeHostSSH);

    return (
      <div
        key={host.hostId}
        className={cn("master-offline-item", isMutedRow && "is-muted")}
      >
        <div className="master-offline-item-top">
          <OfflineDeviceIcon platform={host.platform} />
          <span className="master-offline-item-name truncate" title={host.name}>
            {host.name}
          </span>
          <span className="master-offline-route">{routeLabel}</span>
          {syncAge && (
            <span
              className="master-offline-sync tabular-nums"
              title={t("attentionInbox.lastSyncedAge", {
                age: syncAge,
                defaultValue: "最后同步 {{age}}",
              })}
            >
              {syncAge}
            </span>
          )}
        </div>

        <p
          className="master-offline-diagnosis"
          title={diagnosis.detail || diagnosis.headline}
        >
          {diagnosis.headline}
        </p>

        {host.cachedPendingCount > 0 && (
          <button
            type="button"
            className="master-offline-cached-link"
            onClick={() => {
              setOpen(false);
              onFocusHostPending?.(host.hostId);
            }}
          >
            <span className="master-offline-dot" aria-hidden="true" />
            <span className="tabular-nums">
              {t("attentionInbox.offlineCachedPendingAction", {
                count: host.cachedPendingCount,
                defaultValue: "查看 {{count}} 条离线缓存待处理",
              })}
            </span>
            <ArrowUpRight className="size-3 shrink-0" aria-hidden="true" />
          </button>
        )}

        <div className="master-offline-item-actions">
          <div className="flex items-center gap-1.5">
            {showWake && onWakeHostSSH && (
              <Button
                type="button"
                variant="outline"
                size="xs"
                disabled={busy}
                onClick={() => void handleWake(host.hostId)}
              >
                <Terminal className="size-3" data-icon="inline-start" />
                <span>
                  {isWaking
                    ? t("attentionInbox.waking", { defaultValue: "唤醒中…" })
                    : t("common.wake", { defaultValue: "SSH 唤醒" })}
                </span>
              </Button>
            )}
            {onReconnectHost && (
              <Button
                type="button"
                variant="outline"
                size="xs"
                disabled={busy}
                onClick={() => void handleReconnect(host.hostId)}
              >
                <RefreshCw
                  className={cn(
                    "size-3",
                    isReconnecting && "animate-spin motion-reduce:animate-none",
                  )}
                  data-icon="inline-start"
                />
                <span>
                  {isReconnecting
                    ? t("attentionInbox.reconnecting", {
                        defaultValue: "重连中…",
                      })
                    : t("common.reconnect", { defaultValue: "重连" })}
                </span>
              </Button>
            )}
          </div>

          {isMutedRow ? (
            <button
              type="button"
              className="master-offline-mute-btn"
              onClick={() => handleUnmute(host.hostId)}
            >
              <Eye className="size-3" aria-hidden="true" />
              <span>
                {t("attentionInbox.offlineRestore", {
                  defaultValue: "恢复提示",
                })}
              </span>
            </button>
          ) : (
            <button
              type="button"
              className="master-offline-mute-btn"
              title={t("attentionInbox.offlineMuteHint", {
                defaultValue: "离线期间隐藏此设备的提示，上线后自动恢复",
              })}
              onClick={() => handleMute(host)}
            >
              <BellOff className="size-3" aria-hidden="true" />
              <span>
                {t("attentionInbox.offlineMute", {
                  defaultValue: "忽略",
                })}
              </span>
            </button>
          )}
        </div>
      </div>
    );
  };

  return (
    <Popover
      open={open}
      onOpenChange={(next) => {
        setOpen(next);
        if (!next) setShowHidden(false);
      }}
    >
      <PopoverTrigger asChild>
        <button
          type="button"
          className="master-tab-action-btn"
          data-active={open || undefined}
          aria-label={triggerLabel}
          title={triggerLabel}
        >
          <WifiOff className="size-3.5 shrink-0" aria-hidden="true" />
          <span className="tabular-nums">{visible.length}</span>
          {hasUrgent && (
            <span className="master-offline-dot" aria-hidden="true" />
          )}
        </button>
      </PopoverTrigger>
      <PopoverContent
        align="end"
        side="bottom"
        sideOffset={6}
        className="master-offline-popover w-[328px] max-w-[calc(100vw-24px)] p-0"
      >
        <div className="master-offline-pop-head">
          <span className="master-offline-pop-title tabular-nums">
            <span>
              {t("attentionInbox.offlinePopoverTitle", {
                defaultValue: "离线设备",
              })}
            </span>
            <b>{visible.length}</b>
          </span>
          {hidden.length > 0 && (
            <button
              type="button"
              className="master-offline-toggle-hidden tabular-nums"
              onClick={() => setShowHidden((prev) => !prev)}
            >
              {showHidden
                ? t("attentionInbox.offlineHideMuted", {
                    defaultValue: "收起已忽略",
                  })
                : t("attentionInbox.offlineShowMuted", {
                    count: hidden.length,
                    defaultValue: "已忽略 {{count}}",
                  })}
            </button>
          )}
        </div>

        <div className="master-offline-list">
          {visible.map((host) => renderHostRow(host, false))}
          {showHidden && hidden.map((host) => renderHostRow(host, true))}
        </div>

        {onOpenRemoteDevices && (
          <div className="master-offline-pop-foot">
            <button
              type="button"
              className="master-offline-manage-btn"
              onClick={() => {
                setOpen(false);
                onOpenRemoteDevices();
              }}
            >
              <Settings2 className="size-3.5 shrink-0" aria-hidden="true" />
              <span>
                {t("attentionInbox.manageRemoteDevices", {
                  defaultValue: "管理远程设备",
                })}
              </span>
              <ArrowUpRight
                className="ms-auto size-3.5 shrink-0 opacity-70"
                aria-hidden="true"
              />
            </button>
          </div>
        )}
      </PopoverContent>
    </Popover>
  );
}
