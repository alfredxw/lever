import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  ArrowUpRight,
  Check,
  LoaderCircle,
  Square,
  X,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { useHost } from "@/api/hostContext";
import type {
  Answer,
  ChatDelegations,
  Item,
  Request,
  Run,
  SessionRuns,
} from "@/api/types.gen";
import { ErrorNotice, Loading } from "@/components/common";
import { RuntimeIcon } from "@/components/RuntimeIcon";
import { MessageResponse } from "@/components/ai-elements/message-response";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import type { OpenRun } from "./DelegatedTasks";
import { RequestCard } from "./RequestCard";
import { ItemImages } from "./RunActivity";
import { formatDuration } from "./RunWork";
import {
  buildUnifiedSubagents,
  isSubagentActive,
  splitDelegatedRuns,
  type UnifiedSubagent,
} from "./subagentModel";

export type SubagentInspection = {
  runId: string;
  selectedId: string;
};

type SubagentInspectorContextValue = {
  active: SubagentInspection | null;
  openSubagent: (runId: string, subagentId: string) => void;
  closeSubagent: () => void;
};

const SubagentInspectorContext = createContext<SubagentInspectorContextValue>({
  active: null,
  openSubagent: () => {},
  closeSubagent: () => {},
});

export function useSubagentInspector() {
  return useContext(SubagentInspectorContext);
}

export function SubagentInspectorShell({
  scopeKey,
  runs,
  delegations,
  requests,
  chatId,
  sessionId,
  sourceSessionId,
  onOpenRun,
  children,
}: {
  scopeKey: string;
  runs: readonly Run[];
  delegations?: ChatDelegations;
  requests: readonly Request[];
  chatId: string;
  sessionId?: string;
  sourceSessionId?: string;
  onOpenRun: OpenRun;
  children: ReactNode;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const containerRef = useRef<HTMLDivElement>(null);
  const [active, setActive] = useState<SubagentInspection | null>(null);
  const [wide, setWide] = useState(true);

  useEffect(() => {
    setActive(null);
  }, [scopeKey]);

  useEffect(() => {
    if (!active) return;
    const el = containerRef.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const applyWidth = (width: number) => {
      if (width > 0) setWide(width >= 840);
    };
    const ro = new ResizeObserver((entries) => {
      const width = entries[0]?.contentRect.width;
      if (width !== undefined) applyWidth(width);
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, [active]);

  const openSubagent = useCallback((runId: string, subagentId: string) => {
    setActive({ runId, selectedId: subagentId });
  }, []);

  const closeSubagent = useCallback(() => {
    setActive(null);
  }, []);

  useEffect(() => {
    if (!active) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        setActive(null);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [active]);

  const resolved = useMemo(() => {
    if (!active) return null;
    const run = runs.find((item) => item.id === active.runId);
    if (!run) return null;
    const nativeItems = run.items.filter((item) => item.kind === "subagent");
    const { managedSubagents } = splitDelegatedRuns(
      delegations?.outgoing[run.id],
    );
    const runRequests = requests.filter((req) => req.runId === run.id);
    const list = buildUnifiedSubagents({
      run,
      nativeItems,
      managedRuns: managedSubagents,
      requests: runRequests,
      allRequests: requests as Request[],
      t,
    });
    if (!list.length) return null;
    const selected =
      list.find((item) => item.id === active.selectedId) ?? list[0];
    const previewEndpoint = host.apiUrl(
      `/runs/${encodeURIComponent(run.id)}/preview`,
    );
    return { run, list, selected, previewEndpoint };
  }, [active, delegations, host, requests, runs, t]);

  const ctxValue = useMemo<SubagentInspectorContextValue>(
    () => ({
      active: resolved
        ? { runId: resolved.run.id, selectedId: resolved.selected.id }
        : null,
      openSubagent,
      closeSubagent,
    }),
    [resolved, openSubagent, closeSubagent],
  );

  return (
    <SubagentInspectorContext.Provider value={ctxValue}>
      <div
        ref={containerRef}
        className="relative flex h-full min-h-0 min-w-0 flex-1 overflow-hidden"
      >
        <div className="flex h-full min-h-0 min-w-0 flex-1 flex-col">
          {children}
        </div>
        {resolved && (
          <>
            {!wide && (
              <div
                className="absolute inset-0 z-30 bg-(--dialog-scrim)"
                aria-hidden="true"
                onClick={closeSubagent}
              />
            )}
            <SubagentInspectorPane
              list={resolved.list}
              selected={resolved.selected}
              previewEndpoint={resolved.previewEndpoint}
              chatId={chatId}
              sessionId={sessionId}
              sourceSessionId={sourceSessionId}
              overlay={!wide}
              onSelect={(id) => openSubagent(resolved.run.id, id)}
              onClose={closeSubagent}
              onOpenRun={onOpenRun}
            />
          </>
        )}
      </div>
    </SubagentInspectorContext.Provider>
  );
}

function SubagentStatusDot({
  status,
  className,
}: {
  status: string;
  className?: string;
}) {
  if (status === "running" || status === "starting" || status === "queued") {
    return (
      <span
        className={cn(
          "inline-block size-1.5 shrink-0 rounded-full bg-(--status-positive) animate-pulse motion-reduce:animate-none",
          className,
        )}
        aria-hidden="true"
      />
    );
  }
  if (status === "waiting_user") {
    return (
      <span
        className={cn(
          "inline-block size-1.5 shrink-0 rounded-full bg-(--status-attention)",
          className,
        )}
        aria-hidden="true"
      />
    );
  }
  if (status === "failed") {
    return (
      <span
        className={cn(
          "inline-block size-1.5 shrink-0 rounded-full bg-destructive",
          className,
        )}
        aria-hidden="true"
      />
    );
  }
  return (
    <span
      className={cn(
        "inline-block size-1.5 shrink-0 rounded-full bg-muted-foreground/45",
        className,
      )}
      aria-hidden="true"
    />
  );
}

function SubagentInspectorPane({
  list,
  selected,
  previewEndpoint,
  chatId,
  sessionId,
  sourceSessionId,
  overlay,
  onSelect,
  onClose,
  onOpenRun,
}: {
  list: UnifiedSubagent[];
  selected: UnifiedSubagent;
  previewEndpoint: string;
  chatId: string;
  sessionId?: string;
  sourceSessionId?: string;
  overlay: boolean;
  onSelect: (id: string) => void;
  onClose: () => void;
  onOpenRun: OpenRun;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const [promptExpanded, setPromptExpanded] = useState(false);
  const [now, setNow] = useState(Date.now);

  useEffect(() => {
    setPromptExpanded(false);
  }, [selected.id]);

  const ticking =
    !selected.finishedAt &&
    Boolean(selected.startedAt) &&
    isSubagentActive(selected.status);
  useEffect(() => {
    if (!ticking) return;
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [ticking]);

  const duration = useMemo(() => {
    if (!selected.startedAt) return undefined;
    const end = selected.finishedAt
      ? Date.parse(selected.finishedAt)
      : ticking
        ? now
        : NaN;
    return formatDuration(end - Date.parse(selected.startedAt), t);
  }, [selected.startedAt, selected.finishedAt, ticking, now, t]);

  const managedSessionId = selected.delegatedRun?.sessionId;
  const managedIsRemote = Boolean(selected.delegatedRun?.deviceId);
  const managedActive =
    selected.origin === "managed" && isSubagentActive(selected.status);

  const managedRunsQuery = useQuery({
    queryKey: ["subagent-inspector-runs", host.id, managedSessionId],
    queryFn: ({ signal }) =>
      host.api<SessionRuns>(
        `/sessions/${encodeURIComponent(managedSessionId!)}/runs?limit=8&toolOutput=lazy`,
        undefined,
        "GET",
        signal,
      ),
    enabled:
      selected.origin === "managed" &&
      Boolean(managedSessionId) &&
      !managedIsRemote,
    refetchInterval: managedActive ? 2500 : false,
    staleTime: managedActive ? 0 : 30_000,
  });

  const stopManaged = useMutation({
    mutationFn: () => {
      const d = selected.delegatedRun;
      if (!d) return Promise.resolve();
      if (d.delegationId) {
        return host.api(`/delegations/${d.delegationId}/stop`, {});
      }
      if (d.remoteRowId) {
        return host.api(`/delegations/remote/${d.remoteRowId}/stop`, {});
      }
      return host.api(`/runs/${d.runId}/stop`, {});
    },
    onSuccess: () => {
      void host.client.invalidateQueries({
        queryKey: ["chat-delegations", chatId],
      });
      if (sessionId) {
        void host.client.invalidateQueries({ queryKey: ["session", sessionId] });
      }
      void host.client.invalidateQueries({ queryKey: ["overview"] });
    },
    onError: (err) => toast.error(err.message),
  });

  const managedRuns = managedRunsQuery.data?.runs ?? [];
  const latestManagedRun = managedRuns.at(-1);
  const effectivePrompt =
    selected.prompt ||
    managedRuns[0]?.input?.trim() ||
    undefined;
  const managedStepItems = useMemo(() => {
    if (selected.origin !== "managed" || !managedRuns.length) return [];
    const items: Item[] = [];
    for (const r of managedRuns) {
      for (const item of r.items) {
        if (item.kind === "tool" || item.kind === "plan") {
          items.push(item);
        }
      }
    }
    return items.slice(-10);
  }, [selected.origin, managedRuns]);

  const managedAnswerText = useMemo(() => {
    if (selected.origin !== "managed" || !latestManagedRun) return "";
    return latestManagedRun.items
      .filter((item) => item.kind === "text" && item.text.trim())
      .map((item) => item.text.trim())
      .join("\n\n");
  }, [selected.origin, latestManagedRun]);

  const managedImages = useMemo(() => {
    if (selected.origin !== "managed" || !latestManagedRun) return undefined;
    const files = latestManagedRun.items.flatMap((i) => i.imageFiles ?? []);
    return files.length ? files : undefined;
  }, [selected.origin, latestManagedRun]);

  const reportText =
    selected.origin === "managed"
      ? managedAnswerText ||
        (!managedActive ? selected.progress : "") ||
        latestManagedRun?.error ||
        ""
      : selected.result || "";

  const liveProgress =
    selected.origin === "managed"
      ? managedActive
        ? selected.progress
        : undefined
      : !selected.result
        ? selected.progress
        : undefined;

  const statusColorClass =
    selected.status === "waiting_user"
      ? "text-(--status-attention)"
      : isSubagentActive(selected.status)
        ? "text-(--status-positive)"
        : selected.status === "failed"
          ? "text-destructive"
          : "text-muted-foreground";

  return (
    <aside
      aria-label={t("chat.subagentDetailTitle")}
      className={cn(
        "flex h-full min-h-0 flex-col border-s border-border bg-background",
        overlay
          ? "absolute inset-y-0 right-0 z-40 w-[min(372px,92%)] shadow-(--shadow-overlay)"
          : "w-[372px] shrink-0",
      )}
    >
      {/* Header */}
      <div className="flex h-11 shrink-0 items-center justify-between gap-2 border-b border-border px-3.5">
        <span className="text-[13px] font-semibold text-foreground">
          {t("chat.subagent")}
        </span>
        <Button
          type="button"
          variant="ghost"
          size="icon-xs"
          aria-label={t("actions.close")}
          onClick={onClose}
        >
          <X className="size-3.5" />
        </Button>
      </div>

      {/* Sibling Switcher */}
      {list.length > 1 && (
        <div
          className="scrollbar-none flex shrink-0 items-center gap-1 overflow-x-auto border-b border-border px-2.5 py-1.5"
          role="tablist"
          aria-label={t("chat.subagentCount", { count: list.length })}
        >
          {list.map((item) => {
            const isSel = item.id === selected.id;
            return (
              <button
                key={item.id}
                type="button"
                role="tab"
                aria-selected={isSel}
                className={cn(
                  "inline-flex h-6.5 shrink-0 items-center gap-1.5 rounded-md px-2 text-xs transition-colors",
                  isSel
                    ? "bg-control-selected font-medium text-foreground"
                    : "text-muted-foreground hover:bg-control-hover hover:text-foreground",
                )}
                onClick={() => onSelect(item.id)}
              >
                <SubagentStatusDot status={item.status} />
                <span className="max-w-28 truncate">{item.shortTitle}</span>
              </button>
            );
          })}
        </div>
      )}

      {/* Body */}
      <div className="scrollbar-thin flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto p-4">
        {/* Title & Single Quiet Meta Row */}
        <div>
          <h3 className="text-[14.5px] leading-snug font-semibold wrap-break-word text-foreground">
            {selected.title}
          </h3>
          <div className="mt-1.5 flex flex-wrap items-center gap-x-1.5 gap-y-0.5 text-xs text-muted-foreground tabular-nums">
            {selected.provider && (
              <span className="inline-flex items-center gap-1 text-foreground/80">
                <RuntimeIcon provider={selected.provider} size={12} />
                {selected.model && (
                  <span className="max-w-40 truncate">{selected.model}</span>
                )}
              </span>
            )}
            {!selected.provider && selected.model && (
              <span className="max-w-40 truncate text-foreground/80">
                {selected.model}
              </span>
            )}
            {(selected.provider || selected.model) && <span aria-hidden>·</span>}
            <span>
              {t(
                selected.origin === "managed"
                  ? "chat.subagentOriginManaged"
                  : "chat.subagentOriginNative",
              )}
            </span>
            <span aria-hidden>·</span>
            <span className={statusColorClass}>
              {t(`status.${selected.status}`, { defaultValue: selected.status })}
            </span>
            {duration && (
              <>
                <span aria-hidden>·</span>
                <span>{duration}</span>
              </>
            )}
          </div>
        </div>

        {/* Pending Approvals Inline */}
        {selected.requests.length > 0 && (
          <div className="flex flex-col gap-2">
            {selected.requests.map((req) => (
              <RequestCard
                key={req.id}
                request={req}
                onSubmit={
                  managedIsRemote && selected.delegatedRun?.remoteRowId
                    ? (value: Answer | "allow-run") =>
                        host.api(
                          `/delegations/remote/${selected.delegatedRun!.remoteRowId}/answer`,
                          value === "allow-run"
                            ? { requestId: req.id, allowRun: true }
                            : { requestId: req.id, answer: value },
                        )
                    : undefined
                }
              />
            ))}
          </div>
        )}

        {/* Live Progress */}
        {liveProgress && (
          <div className="flex flex-col gap-1.5">
            <span className="text-[11.5px] font-medium text-muted-foreground">
              {t("chat.subagentProgress")}
            </span>
            <p className="text-[12.5px] leading-relaxed whitespace-pre-wrap wrap-break-word text-foreground/85">
              {liveProgress}
            </p>
          </div>
        )}

        {/* Collapsible Prompt */}
        {effectivePrompt && (
          <div className="flex flex-col gap-1.5">
            <div className="flex items-center justify-between gap-2 text-[11.5px] font-medium text-muted-foreground">
              <span>{t("chat.subagentTask")}</span>
              {effectivePrompt.length > 100 && (
                <button
                  type="button"
                  className="rounded px-1 text-[11.5px] text-muted-foreground transition-colors hover:bg-control-hover hover:text-foreground"
                  onClick={() => setPromptExpanded((v) => !v)}
                >
                  {t(promptExpanded ? "actions.collapse" : "actions.expand", {
                    defaultValue: promptExpanded ? "收起" : "展开",
                  })}
                </button>
              )}
            </div>
            <div className="text-[12.5px] leading-relaxed text-muted-foreground">
              <div
                className={cn(
                  "whitespace-pre-wrap wrap-break-word",
                  !promptExpanded && "line-clamp-3",
                )}
              >
                {effectivePrompt}
              </div>
            </div>
          </div>
        )}

        {/* Managed Subagent Live Steps */}
        {selected.origin === "managed" && !managedIsRemote && (
          <div className="flex flex-col gap-1.5">
            {managedRunsQuery.isPending && !managedRuns.length ? (
              <Loading />
            ) : managedRunsQuery.error ? (
              <ErrorNotice
                error={managedRunsQuery.error}
                retry={() => void managedRunsQuery.refetch()}
              />
            ) : managedStepItems.length > 0 ? (
              <>
                <div className="flex items-center justify-between text-[11.5px] font-medium text-muted-foreground">
                  <span>{t("chat.subagentSteps")}</span>
                  <span className="tabular-nums">{managedStepItems.length}</span>
                </div>
                <div className="flex flex-col gap-1.5">
                  {managedStepItems.map((step) => (
                    <div
                      key={step.id}
                      className="flex items-baseline gap-2 text-xs text-muted-foreground"
                    >
                      <span className="inline-flex size-3 shrink-0 translate-y-0.5 items-center justify-center">
                        {step.status === "running" ? (
                          <LoaderCircle className="size-3 animate-spin text-(--status-positive) motion-reduce:animate-none" />
                        ) : step.status === "failed" ? (
                          <span className="size-1.5 rounded-full bg-destructive" />
                        ) : (
                          <Check className="size-3 text-muted-foreground/70" />
                        )}
                      </span>
                      <span className="min-w-0 font-mono text-[11.5px] wrap-break-word">
                        {step.title || step.kind}
                      </span>
                    </div>
                  ))}
                </div>
              </>
            ) : null}
          </div>
        )}

        {/* Structured Markdown Report + Images */}
        {(reportText ||
          selected.imageFiles?.length ||
          managedImages?.length) && (
          <div className="flex flex-col gap-1.5">
            <span className="text-[11.5px] font-medium text-muted-foreground">
              {t(
                selected.status === "failed"
                  ? "chat.subagentError"
                  : "chat.subagentReport",
              )}
            </span>
            {reportText && (
              <div
                className={cn(
                  "text-[13px] leading-relaxed",
                  selected.status === "failed" && "text-destructive",
                )}
              >
                <MessageResponse
                  text={reportText}
                  running={isSubagentActive(selected.status)}
                />
              </div>
            )}
            {selected.nativeItem && selected.imageFiles?.length ? (
              <ItemImages
                item={selected.nativeItem}
                previewEndpoint={previewEndpoint}
              />
            ) : null}
            {selected.origin === "managed" &&
            latestManagedRun &&
            managedImages?.length ? (
              <ItemImages
                item={{ id: latestManagedRun.id, imageFiles: managedImages }}
                previewEndpoint={host.apiUrl(
                  `/runs/${encodeURIComponent(latestManagedRun.id)}/preview`,
                )}
              />
            ) : null}
          </div>
        )}
      </div>

      {/* Honest Capability Footer */}
      <div className="flex shrink-0 items-center justify-between gap-2 border-t border-border px-3.5 py-2.5 text-xs text-muted-foreground">
        {selected.origin === "managed" && selected.delegatedRun ? (
          <>
            {selected.canOpenThread && !managedIsRemote ? (
              <Button
                type="button"
                variant="outline"
                size="xs"
                onClick={() =>
                  onOpenRun(selected.delegatedRun!, selected.title, {
                    sideBySide: true,
                    sourceSessionId,
                  })
                }
              >
                {t("chat.subagentOpenFullSession")}
                <ArrowUpRight data-icon="inline-end" className="size-3" />
              </Button>
            ) : (
              <span className="truncate">
                {selected.delegatedRun.deviceName ||
                  t("chat.subagentOriginManaged")}
              </span>
            )}
            {selected.canStop ? (
              <Button
                type="button"
                variant="ghost"
                size="xs"
                disabled={stopManaged.isPending}
                onClick={() => stopManaged.mutate()}
              >
                <Square
                  data-icon="inline-start"
                  className="size-2.5 fill-current"
                />
                {t("chat.stop")}
              </Button>
            ) : (
              <span>
                {t(`status.${selected.status}`, {
                  defaultValue: selected.status,
                })}
              </span>
            )}
          </>
        ) : (
          <span className="truncate">
            {t("chat.subagentNativeLifecycleHint")}
          </span>
        )}
      </div>
    </aside>
  );
}
