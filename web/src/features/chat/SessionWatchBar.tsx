import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { QueryObserver, useMutation, useQuery } from "@tanstack/react-query";
import { ArrowUpRight, Pause, Play, Radio, Square } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  useHost,
  type HostId,
  type HostRegistry,
  type HostRuntime,
} from "@/api/hostContext";
import type { Automation } from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import {
  automationPath,
  automationsQuery,
} from "@/features/automations/automationsQuery";
import {
  formatSessionWatchRemaining,
  groupSessionWatches,
  isSessionWatch,
  isSessionWatchExpired,
  type SessionWatchSummary,
} from "./sessionWatchModel";

const emptyWatchesBySession: ReadonlyMap<string, SessionWatchSummary> =
  new Map();
const emptyWatchesByHost: ReadonlyMap<
  HostId,
  ReadonlyMap<string, SessionWatchSummary>
> = new Map();
const emptySessionWatches: Automation[] = [];

function supportsSessionWatches(host: HostRuntime): boolean {
  return host.capabilities.automations && host.capabilities.online;
}

export function useAllSessionWatchesByHost(
  registry: HostRegistry,
  enabled = true,
): ReadonlyMap<HostId, ReadonlyMap<string, SessionWatchSummary>> {
  const [metaVersion, setMetaVersion] = useState(0);
  const [dataVersion, setDataVersion] = useState(0);

  useEffect(() => {
    const unsubs = registry.hosts.map((host) =>
      host.subscribeMeta(() => setMetaVersion((v) => v + 1)),
    );
    return () => {
      for (const unsub of unsubs) unsub();
    };
  }, [registry.hosts]);

  const eligibleHosts = useMemo(() => {
    void metaVersion;
    return registry.hosts.filter(supportsSessionWatches);
  }, [registry.hosts, metaVersion]);

  const observersRef = useRef(
    new Map<
      HostId,
      {
        host: HostRuntime;
        observer: QueryObserver<Automation[]>;
        unsubscribe: () => void;
      }
    >(),
  );

  useEffect(() => {
    let changed = false;
    for (const [hostId, entry] of observersRef.current) {
      const nextHost = eligibleHosts.find((h) => h.id === hostId);
      if (!enabled || !nextHost || nextHost !== entry.host) {
        entry.unsubscribe();
        entry.observer.destroy();
        observersRef.current.delete(hostId);
        changed = true;
      }
    }
    if (enabled) {
      for (const host of eligibleHosts) {
        if (observersRef.current.has(host.id)) continue;
        const observer = new QueryObserver<Automation[]>(host.client, {
          queryKey: automationsQuery.queryKey,
          queryFn: ({ signal }) =>
            host.api<Automation[]>(automationPath, undefined, "GET", signal),
          staleTime: Infinity,
        });
        let lastData = observer.getCurrentResult().data;
        const unsubscribe = observer.subscribe((result) => {
          if (result.data === lastData) return;
          lastData = result.data;
          setDataVersion((v) => v + 1);
        });
        observersRef.current.set(host.id, { host, observer, unsubscribe });
        changed = true;
      }
    }
    if (changed) {
      setDataVersion((v) => v + 1);
    }
  }, [eligibleHosts, enabled]);

  useEffect(
    () => () => {
      for (const entry of observersRef.current.values()) {
        entry.unsubscribe();
        entry.observer.destroy();
      }
      observersRef.current.clear();
    },
    [],
  );

  return useMemo(() => {
    void dataVersion;
    if (!enabled || observersRef.current.size === 0) {
      return emptyWatchesByHost;
    }
    const now = Date.now();
    const map = new Map<HostId, ReadonlyMap<string, SessionWatchSummary>>();
    for (const host of eligibleHosts) {
      const data = observersRef.current
        .get(host.id)
        ?.observer.getCurrentResult().data;
      if (data?.length) {
        const grouped = groupSessionWatches(data, now);
        if (grouped.size > 0) map.set(host.id, grouped);
      }
    }
    return map.size ? map : emptyWatchesByHost;
  }, [eligibleHosts, enabled, dataVersion]);
}

export function useSessionWatchesBySession(
  enabled = true,
): ReadonlyMap<string, SessionWatchSummary> {
  const host = useHost();
  const active = enabled && supportsSessionWatches(host);
  const query = useQuery({
    ...automationsQuery,
    enabled: active,
    subscribed: active,
    staleTime: Infinity,
  });
  return useMemo(
    () =>
      query.data?.length
        ? groupSessionWatches(query.data, Date.now())
        : emptyWatchesBySession,
    [query.data],
  );
}

export function useSessionWatches(sessionId: string, enabled = true): Automation[] {
  const host = useHost();
  const active = enabled && Boolean(sessionId) && supportsSessionWatches(host);
  const query = useQuery({
    ...automationsQuery,
    enabled: active,
    subscribed: active,
    staleTime: Infinity,
  });
  return useMemo(() => {
    if (!query.data?.length) return emptySessionWatches;
    const matched = query.data.filter(
      (plan) =>
        isSessionWatch(plan) && plan.destination.sessionId === sessionId,
    );
    return matched.length ? matched : emptySessionWatches;
  }, [query.data, sessionId]);
}

export function SessionWatchBar({
  watches,
  readOnly = false,
  onOpenAutomation,
  leading,
  trailing,
}: {
  watches: readonly Automation[];
  readOnly?: boolean;
  onOpenAutomation?: (id: string) => void;
  leading?: ReactNode;
  trailing?: ReactNode;
}) {
  if (watches.length === 0 && !leading && !trailing) return null;
  return (
    <div className="topic-context-bar">
      {(leading || watches.length > 0) && (
        <div className="topic-context-capsules">
          {leading}
          <SessionWatchPills
            watches={watches}
            readOnly={readOnly}
            onOpenAutomation={onOpenAutomation}
          />
        </div>
      )}
      {trailing && <div className="topic-context-actions">{trailing}</div>}
    </div>
  );
}

export function SessionWatchPills({
  watches,
  readOnly = false,
  onOpenAutomation,
}: {
  watches: readonly Automation[];
  readOnly?: boolean;
  onOpenAutomation?: (id: string) => void;
}) {
  if (watches.length === 0) return null;
  return (
    <SessionWatchPillsContent
      watches={watches}
      readOnly={readOnly}
      onOpenAutomation={onOpenAutomation}
    />
  );
}

function SessionWatchPillsContent({
  watches,
  readOnly = false,
  onOpenAutomation,
}: {
  watches: readonly Automation[];
  readOnly?: boolean;
  onOpenAutomation?: (id: string) => void;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const [nowMs, setNowMs] = useState(Date.now);
  const lastOverdueInvalidateRef = useRef(0);
  const hasActive = watches.some((w) => w.enabled);

  useEffect(() => {
    if (!hasActive) return;
    const timer = window.setInterval(() => setNowMs(Date.now()), 10_000);
    return () => window.clearInterval(timer);
  }, [hasActive]);

  const hasOverdue = watches.some(
    (w) => w.enabled && Boolean(w.nextAt) && (w.nextAt ?? 0) * 1000 <= nowMs,
  );

  useEffect(() => {
    if (!hasOverdue) return;
    const now = Date.now();
    if (now - lastOverdueInvalidateRef.current < 15_000) return;
    lastOverdueInvalidateRef.current = now;
    void host.client.invalidateQueries({ queryKey: automationsQuery.queryKey });
  }, [hasOverdue, nowMs, host]);

  const toggleMutation = useMutation({
    mutationFn: ({ id, enabled }: { id: string; enabled: boolean }) =>
      host.api(`${automationPath}/${encodeURIComponent(id)}`, { enabled }, "PATCH"),
    onSuccess: () => {
      void host.client.invalidateQueries({ queryKey: automationsQuery.queryKey });
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    },
  });

  const stopMutation = useMutation({
    mutationFn: (id: string) =>
      host.api(`${automationPath}/${encodeURIComponent(id)}`, undefined, "DELETE"),
    onSuccess: () => {
      void host.client.invalidateQueries({ queryKey: automationsQuery.queryKey });
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    },
  });

  return (
    <>
      {watches.map((watch) => {
        const interval = watch.trigger.schedule?.intervalMinutes;
        const expiresAt = watch.trigger.schedule?.expiresAt;
        const expired = isSessionWatchExpired(watch, nowMs);
        const busy = toggleMutation.isPending || stopMutation.isPending;

        const hookTitle = watch.preRunHook?.command;
        const detailsTooltip = hookTitle || watch.prompt;
        const openTooltip = [t("chat.watch.openAutomation"), detailsTooltip]
          .filter(Boolean)
          .join("\n");
        const metaParts: string[] = [];
        if (interval) {
          metaParts.push(t("chat.watch.interval", { count: interval }));
        }
        if (watch.enabled && watch.nextAt) {
          const nextRem = formatSessionWatchRemaining(watch.nextAt, nowMs);
          metaParts.push(
            nextRem
              ? t("chat.watch.nextIn", { time: nextRem })
              : t("chat.watch.dueSoon"),
          );
        } else if (expired) {
          metaParts.push(t("chat.watch.expired"));
        } else if (!watch.enabled) {
          metaParts.push(t("chat.watch.paused"));
        }
        if (watch.enabled && expiresAt) {
          const endsRem = formatSessionWatchRemaining(expiresAt, nowMs);
          if (endsRem) {
            metaParts.push(t("chat.watch.endsIn", { time: endsRem }));
          }
        }
        const metaText = metaParts.join(" · ");
        const summaryContent = (
          <>
            <Radio
              size={12}
              className={
                watch.enabled
                  ? "shrink-0 text-(--status-positive)"
                  : "shrink-0 text-muted-foreground"
              }
              aria-hidden="true"
            />
            <span className="min-w-0 max-w-44 truncate font-medium">
              {watch.name}
            </span>
            {metaText ? (
              <span className="min-w-0 shrink truncate tabular-nums text-muted-foreground">
                {metaText}
              </span>
            ) : null}
          </>
        );

        return (
          <div
            key={watch.id}
            className="flex min-w-0 max-w-full items-center gap-0.5 rounded-md border border-border/70 bg-background p-0.5 text-foreground"
          >
            {onOpenAutomation ? (
              <Button
                type="button"
                variant="ghost"
                size="xs"
                className="min-w-0 shrink justify-start gap-1.5 rounded-[5px] px-1.5 font-normal text-foreground"
                aria-label={t("chat.watch.openAutomationNamed", {
                  name: watch.name,
                })}
                title={openTooltip}
                onClick={() => onOpenAutomation(watch.id)}
              >
                {summaryContent}
                <ArrowUpRight
                  size={12}
                  className="shrink-0 text-muted-foreground transition-colors group-hover/button:text-foreground"
                  aria-hidden="true"
                />
              </Button>
            ) : (
              <div
                className="flex min-w-0 items-center gap-1.5 px-1.5 py-0.5"
                title={detailsTooltip}
              >
                {summaryContent}
              </div>
            )}
            {!readOnly && (
              <>
                <span
                  className="mx-0.5 h-3.5 w-px shrink-0 bg-border/70"
                  aria-hidden="true"
                />
                <div className="flex shrink-0 items-center">
                  {!expired && (
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-xs"
                      disabled={busy}
                      aria-label={t(
                        watch.enabled ? "chat.watch.pause" : "chat.watch.resume",
                      )}
                      title={t(
                        watch.enabled ? "chat.watch.pause" : "chat.watch.resume",
                      )}
                      onClick={() =>
                        toggleMutation.mutate({
                          id: watch.id,
                          enabled: !watch.enabled,
                        })
                      }
                    >
                      {watch.enabled ? <Pause size={11} /> : <Play size={11} />}
                    </Button>
                  )}
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon-xs"
                    disabled={busy}
                    aria-label={t("chat.watch.stop")}
                    title={t("chat.watch.stop")}
                    onClick={() => stopMutation.mutate(watch.id)}
                  >
                    <Square size={10} />
                  </Button>
                </div>
              </>
            )}
          </div>
        );
      })}
    </>
  );
}
