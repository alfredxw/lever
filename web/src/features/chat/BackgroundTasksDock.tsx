import { useEffect, useMemo, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { AnimatePresence, motion, useReducedMotion } from "motion/react";
import {
  Bot,
  ChevronDown,
  ChevronUp,
  Clock,
  Radio,
  Square,
  Terminal,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { clientApi } from "@/api/client";
import { useHost } from "@/api/hostContext";
import type { BackgroundTask, Run } from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import {
  earliestBackgroundStartMs,
  formatBackgroundElapsed,
  getActiveBackgroundTasks,
  hasQuietBackgroundTask,
  isActiveBackgroundTaskStatus,
  quietDurationMinutes,
} from "./backgroundTasksModel";

function TaskKindIcon({ kind }: { kind: BackgroundTask["kind"] }) {
  switch (kind) {
    case "subagent":
      return <Bot className="size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />;
    case "schedule":
      return <Clock className="size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />;
    case "monitor":
      return <Radio className="size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />;
    default:
      return <Terminal className="size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />;
  }
}

function BackgroundTaskLogPreview({
  runId,
  task,
}: {
  runId: string;
  task: BackgroundTask;
}) {
  const { t } = useTranslation();
  const active = isActiveBackgroundTaskStatus(task.status);
  const needsDetailFetch = !task.outputPreview && Boolean(task.detailId);
  const detailQuery = useQuery({
    queryKey: ["bg-task-detail", runId, task.detailId],
    queryFn: ({ client }) =>
      clientApi<string>(
        client,
        `/runs/${encodeURIComponent(runId)}/details/${encodeURIComponent(task.detailId!)}`,
      ),
    enabled: needsDetailFetch,
    staleTime: active ? 0 : 60_000,
    refetchInterval: active && needsDetailFetch ? 2500 : false,
    retry: false,
  });

  const text = task.outputPreview || detailQuery.data || "";
  const statusLabel = active
    ? t("chat.backgroundTasks.liveNoAutoKill")
    : t(`status.${task.status}`, { defaultValue: task.status });

  return (
    <div className="border-t border-border/70 bg-muted/45 px-2.5 py-2 dark:bg-black/30">
      <div className="mb-1.5 flex items-center justify-between gap-2 border-b border-dashed border-border/70 pb-1 text-[11px] text-muted-foreground">
        <span
          className="min-w-0 truncate"
          title={task.redirectTarget || undefined}
        >
          {task.redirectTarget
            ? t("chat.backgroundTasks.redirectedOutput", {
                target: task.redirectTarget,
              })
            : t("chat.backgroundTasks.liveOutput")}
        </span>
        <span className="shrink-0">{statusLabel}</span>
      </div>
      {text ? (
        <pre className="scrollbar-thin m-0 max-h-44 overflow-y-auto whitespace-pre-wrap wrap-break-word font-mono text-[11px] leading-[1.55] text-foreground">
          {text}
        </pre>
      ) : (
        <p className="m-0 font-mono text-[11px] text-muted-foreground">
          {detailQuery.isPending
            ? t("common.loading")
            : t("chat.backgroundTasks.noOutputYet")}
        </p>
      )}
    </div>
  );
}

export function BackgroundTasksDock({
  run,
  disabled = false,
  readOnly = false,
}: {
  run?: Run;
  disabled?: boolean;
  readOnly?: boolean;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const reduceMotion = useReducedMotion();
  const [expanded, setExpanded] = useState(false);
  const [openLogs, setOpenLogs] = useState<ReadonlySet<string>>(
    () => new Set(),
  );
  const [nowMs, setNowMs] = useState(Date.now);

  const activeTasks = useMemo(() => getActiveBackgroundTasks(run), [run]);
  const allTasks = run?.backgroundTasks ?? [];
  const hasActive = Boolean(run && activeTasks.length > 0);

  useEffect(() => {
    setExpanded(false);
    setOpenLogs(new Set());
  }, [run?.id]);

  useEffect(() => {
    if (!hasActive) return;
    setNowMs(Date.now());
    const id = window.setInterval(() => setNowMs(Date.now()), 1000);
    return () => window.clearInterval(id);
  }, [hasActive]);

  const stopWaiting = useMutation({
    mutationFn: () => {
      if (!run) return Promise.resolve();
      return host.api(`/runs/${encodeURIComponent(run.id)}/finish-waiting`, {});
    },
    onSuccess: () => {
      if (!run) return;
      void host.client.invalidateQueries({ queryKey: ["chat", run.chatId] });
      void host.client.invalidateQueries({
        queryKey: ["session", run.sessionId],
      });
      void host.client.invalidateQueries({ queryKey: ["overview"] });
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    },
  });

  if (!run || !hasActive) {
    return null;
  }

  const quiet = hasQuietBackgroundTask(activeTasks);
  const earliestMs = earliestBackgroundStartMs(activeTasks);
  const elapsedText = formatBackgroundElapsed(earliestMs, nowMs);
  const quietLead = activeTasks.find((task) => task.status === "quiet");
  const allAutoCallback = activeTasks.every((task) => task.autoCallback);
  const canStopAll =
    !readOnly &&
    !disabled &&
    host.capabilities.canControl &&
    host.capabilities.online &&
    Boolean(run.canFinishWaiting);

  const leadLabel =
    activeTasks.length === 1
      ? activeTasks[0].title
      : t("chat.backgroundTasks.runningCount", { count: activeTasks.length });

  const summaryLabel = quiet
    ? t("chat.backgroundTasks.quietSummary", {
        minutes: quietDurationMinutes(quietLead?.silentSince, nowMs),
      })
    : allAutoCallback
      ? t("chat.backgroundTasks.autoCallback")
      : t("chat.backgroundTasks.runningSummary");

  const toggleLog = (id: string) => {
    setOpenLogs((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  return (
    <section
      className="composer-dock-surface mb-1.5 overflow-hidden rounded-[14px] border border-border/80 bg-(--panel-background)"
      aria-label={t("chat.backgroundTasks.label")}
    >
      <div
        className={cn(
          "flex min-h-[34px] items-center gap-1.5 py-1 pr-2 pl-3 transition-colors",
          expanded && "bg-(--panel-background)",
        )}
      >
        <button
          type="button"
          className="flex min-w-0 flex-1 items-center gap-2 rounded-md py-0.5 text-left text-xs text-muted-foreground transition-colors hover:text-foreground focus-visible:bg-control-focus focus-visible:text-foreground"
          aria-expanded={expanded}
          onClick={() => setExpanded((prev) => !prev)}
        >
          <span
            className={cn(
              "size-[7px] shrink-0 rounded-full",
              quiet ? "bg-(--status-attention)" : "bg-(--status-positive)",
              !reduceMotion && "background-task-dot-pulse",
            )}
            aria-hidden="true"
          />
          <span className="truncate font-medium text-foreground">
            {leadLabel}
          </span>
          <span className="min-w-0 truncate text-muted-foreground">
            · {summaryLabel}
          </span>
          {elapsedText && (
            <span className="ml-auto shrink-0 pr-1 tabular-nums text-muted-foreground">
              {elapsedText}
            </span>
          )}
        </button>

        <Button
          type="button"
          variant="ghost"
          size="xs"
          className="h-6 shrink-0 gap-1 px-2 text-xs text-muted-foreground hover:text-foreground"
          onClick={() => setExpanded((prev) => !prev)}
        >
          {expanded
            ? t("chat.backgroundTasks.collapse")
            : t("chat.backgroundTasks.inspect")}
          {expanded ? (
            <ChevronDown className="size-3.5" aria-hidden="true" />
          ) : (
            <ChevronUp className="size-3.5" aria-hidden="true" />
          )}
        </Button>

        {canStopAll && (
          <Button
            type="button"
            variant="ghost"
            size="xs"
            className="h-6 shrink-0 gap-1 px-2 text-xs text-muted-foreground hover:text-destructive"
            disabled={stopWaiting.isPending}
            title={t("chat.backgroundTasks.stopAllTitle")}
            onClick={() => stopWaiting.mutate()}
          >
            <Square className="size-2.5 fill-current" aria-hidden="true" />
            {t("chat.stop")}
          </Button>
        )}
      </div>

      <AnimatePresence initial={false}>
        {expanded && (
          <motion.div
            initial={reduceMotion ? false : { height: 0, opacity: 0 }}
            animate={{ height: "auto", opacity: 1 }}
            exit={reduceMotion ? { opacity: 0 } : { height: 0, opacity: 0 }}
            transition={{ duration: reduceMotion ? 0 : 0.16, ease: "easeOut" }}
            className="overflow-hidden border-t border-border/70 bg-(--panel-background)"
          >
            <div
              data-background-tasks-scroll=""
              className="scrollbar-thin flex max-h-[min(24rem,45dvh)] flex-col gap-1.5 overflow-y-auto overscroll-contain p-2 *:shrink-0"
            >
              {allTasks.map((task) => {
                const isActive = isActiveBackgroundTaskStatus(task.status);
                const isQuiet = task.status === "quiet";
                const taskStartMs = task.startedAt
                  ? Date.parse(task.startedAt)
                  : Number.NaN;
                const taskElapsed = Number.isFinite(taskStartMs)
                  ? formatBackgroundElapsed(taskStartMs, nowMs)
                  : "";
                const logOpen = openLogs.has(task.id);
                const canInspectOutput = Boolean(
                  task.outputPreview || task.detailId || task.redirectTarget,
                );
                return (
                  <div
                    key={task.id}
                    data-background-task-card={task.id}
                    className="shrink-0 overflow-hidden rounded-[10px] border border-border/75 bg-background"
                  >
                    <div className="flex min-h-[38px] items-center gap-2 px-2.5 py-1.5">
                      <span
                        className={cn(
                          "size-[7px] shrink-0 rounded-full",
                          isQuiet
                            ? "bg-(--status-attention)"
                            : isActive
                              ? "bg-(--status-positive)"
                              : task.status === "completed"
                                ? "bg-(--status-positive)"
                                : "bg-muted-foreground/50",
                          isActive &&
                            !reduceMotion &&
                            "background-task-dot-pulse",
                        )}
                        aria-hidden="true"
                      />
                      <button
                        type="button"
                        className="flex min-w-0 flex-1 flex-col gap-0.5 rounded-md py-0.5 text-left transition-colors focus-visible:bg-control-focus"
                        disabled={!canInspectOutput}
                        onClick={() => canInspectOutput && toggleLog(task.id)}
                      >
                        <div className="flex min-w-0 items-center gap-1.5">
                          <TaskKindIcon kind={task.kind} />
                          <span
                            className="truncate text-[13px] font-medium text-foreground"
                            title={task.title}
                          >
                            {task.title}
                          </span>
                        </div>
                        <div className="flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-0.5 text-xs tabular-nums text-muted-foreground">
                          <span>
                            {isActive
                              ? taskElapsed
                                ? t("chat.backgroundTasks.runningElapsed", {
                                    time: taskElapsed,
                                  })
                                : t("tasks.status.running")
                              : t(`status.${task.status}`, {
                                  defaultValue: task.status,
                                })}
                          </span>
                          {isQuiet && (
                            <span className="font-medium text-(--status-attention)">
                              ·{" "}
                              {task.redirectTarget
                                ? t("chat.backgroundTasks.quietRedirected", {
                                    minutes: quietDurationMinutes(
                                      task.silentSince,
                                      nowMs,
                                    ),
                                  })
                                : t("chat.backgroundTasks.quietMinutes", {
                                    minutes: quietDurationMinutes(
                                      task.silentSince,
                                      nowMs,
                                    ),
                                  })}
                            </span>
                          )}
                          {!isQuiet && task.command && (
                            <span
                              className="max-w-[min(20rem,100%)] truncate font-mono text-[11px]"
                              title={task.command}
                            >
                              {task.command}
                            </span>
                          )}
                        </div>
                      </button>

                      {canInspectOutput && (
                        <Button
                          type="button"
                          variant="ghost"
                          size="xs"
                          className="h-6 shrink-0 px-2 text-xs text-muted-foreground hover:text-foreground"
                          onClick={() => toggleLog(task.id)}
                        >
                          {logOpen
                            ? t("chat.backgroundTasks.hideOutput")
                            : t("chat.backgroundTasks.output")}
                        </Button>
                      )}
                    </div>
                    {logOpen && (
                      <BackgroundTaskLogPreview runId={run.id} task={task} />
                    )}
                  </div>
                );
              })}

              <div className="flex shrink-0 items-center justify-between gap-2 px-0.5 pt-0.5 text-[11px] text-muted-foreground">
                <span>
                  {allAutoCallback
                    ? t("chat.backgroundTasks.autoCallbackNote")
                    : t("chat.backgroundTasks.manualNote")}
                </span>
              </div>
            </div>
          </motion.div>
        )}
      </AnimatePresence>
    </section>
  );
}
