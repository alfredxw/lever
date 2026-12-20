import { useMemo, useState } from "react";
import {
  AlarmClockOff,
  ArrowUpRight,
  Ban,
  CheckCircle2,
  Clock,
  Copy,
  Folder,
  History,
  RotateCcw,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  HostProvider,
  useHost,
  useHostRegistry,
  type HostId,
  type HostRuntime,
} from "@/api/hostContext";
import type { Project, TaskExecution } from "@/api/types.gen";
import { ActivityTime } from "@/components/workbench/ActivityTime";
import { Button } from "@/components/ui/button";
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import { TaskSourceIcon } from "./TaskSourceIcon";
import {
  isActiveConsumption,
  type BoardTask,
} from "./taskBoardModel";
import {
  formatSnoozeUntilLabel,
  isTaskSnoozed,
} from "./taskTriageLogic";
import { changeTaskWorkflow } from "./taskWorkflow";

type ReviewWindow = "7d" | "30d" | "all";
type LedgerTab = "all" | "done" | "cancelled" | "snoozed";

function taskTimestampMs(task: BoardTask): number {
  const raw = task.resolvedAt || task.updatedAt || task.issue?.createdAt;
  if (!raw) return 0;
  const parsed = Date.parse(raw);
  return Number.isFinite(parsed) ? parsed : 0;
}

export function TaskGlobalReview({
  tasks,
  projects,
  nowMs,
  search,
  onOpenTask,
  onOpenChat,
  onOpenProject,
}: {
  tasks: BoardTask[];
  projects: readonly { host: HostRuntime; project: Project }[];
  nowMs: number;
  search: string;
  onOpenTask: (task: BoardTask, trigger?: HTMLButtonElement) => void;
  onOpenChat?: (hostId: HostId, execution: TaskExecution, title: string) => void;
  onOpenProject?: (hostId: HostId, projectId: string) => void;
}) {
  const { t, i18n } = useTranslation();
  const host = useHost();
  const registry = useHostRegistry();
  const [windowRange, setWindowRange] = useState<ReviewWindow>("30d");
  const [ledgerTab, setLedgerTab] = useState<LedgerTab>("all");
  const [selectedProject, setSelectedProject] = useState<string>("");
  const [busyId, setBusyId] = useState<string | null>(null);

  const resolveHost = (hostId?: HostId) =>
    (hostId && registry.getHost(hostId)) || host;

  const projectNames = useMemo(() => {
    const names = new Set<string>();
    for (const entry of projects) {
      if (entry.project.name.trim()) names.add(entry.project.name.trim());
    }
    for (const task of tasks) {
      if (task.project.trim()) names.add(task.project.trim());
    }
    return [...names];
  }, [projects, tasks]);

  const projectLookup = useMemo(() => {
    const map = new Map<string, { hostId: HostId; projectId: string }>();
    for (const entry of projects) {
      const key = entry.project.name.trim().toLowerCase();
      if (key && !map.has(key)) {
        map.set(key, { hostId: entry.host.id, projectId: entry.project.id });
      }
    }
    return map;
  }, [projects]);

  const tasksById = useMemo(
    () => new Map(tasks.map((task) => [task.id, task] as const)),
    [tasks],
  );

  const term = search.trim().toLowerCase();
  const cutoffMs =
    windowRange === "7d"
      ? nowMs - 7 * 86_400_000
      : windowRange === "30d"
        ? nowMs - 30 * 86_400_000
        : 0;

  const scopedTasks = useMemo(() => {
    return tasks.filter((task) => {
      if (
        selectedProject &&
        task.project.trim().toLowerCase() !==
          selectedProject.trim().toLowerCase()
      ) {
        return false;
      }
      if (term) {
        const hay = [
          task.title,
          task.project,
          task.reference,
          task.decisionReason,
          task.agent?.name,
        ]
          .filter(Boolean)
          .join(" ")
          .toLowerCase();
        if (!hay.includes(term)) return false;
      }
      return true;
    });
  }, [tasks, selectedProject, term]);

  const metrics = useMemo(() => {
    let done = 0;
    let activeCount = 0;
    let snoozed = 0;
    let cancelled = 0;
    for (const task of scopedTasks) {
      const ts = taskTimestampMs(task);
      const inWindow = cutoffMs === 0 || ts === 0 || ts >= cutoffMs;
      if (task.status === "done") {
        if (inWindow) done += 1;
      } else if (task.status === "cancelled") {
        if (inWindow) cancelled += 1;
      } else if (isTaskSnoozed(task, nowMs)) {
        snoozed += 1;
      } else if (isActiveConsumption(task) || task.status === "review") {
        activeCount += 1;
      }
    }
    return { done, activeCount, snoozed, cancelled };
  }, [scopedTasks, cutoffMs, nowMs]);

  const ledgerRows = useMemo(() => {
    const out: Array<{
      kind: "done" | "cancelled" | "duplicate" | "snoozed";
      task: BoardTask;
      ts: number;
    }> = [];
    for (const task of scopedTasks) {
      const ts = taskTimestampMs(task);
      const inWindow = cutoffMs === 0 || ts === 0 || ts >= cutoffMs;
      if (task.status === "done" && inWindow) {
        if (ledgerTab === "all" || ledgerTab === "done") {
          out.push({ kind: "done", task, ts });
        }
      } else if (task.status === "cancelled" && inWindow) {
        if (ledgerTab === "all" || ledgerTab === "cancelled") {
          out.push({
            kind:
              task.resolution === "duplicate" || task.duplicateOfIssueId
                ? "duplicate"
                : "cancelled",
            task,
            ts,
          });
        }
      } else if (isTaskSnoozed(task, nowMs)) {
        if (ledgerTab === "all" || ledgerTab === "snoozed") {
          out.push({ kind: "snoozed", task, ts });
        }
      }
    }
    out.sort((a, b) => b.ts - a.ts);
    return out;
  }, [scopedTasks, cutoffMs, ledgerTab, nowMs]);

  async function handleReopen(task: BoardTask) {
    if (busyId) return;
    setBusyId(task.id);
    const targetHost = resolveHost(task.hostId);
    const prevReason = task.decisionReason;
    const prevDup = task.duplicateOfIssueId;
    const prevRes = task.resolution;
    try {
      await changeTaskWorkflow(task, "reopen", undefined, targetHost.client);
      toast(t("tasks.review.reopenedToast"), {
        duration: 8_000,
        action: {
          label: t("tasks.undo"),
          onClick: () => {
            void changeTaskWorkflow(
              task,
              prevRes === "duplicate" && prevDup ? "duplicate" : "cancel",
              {
                decisionReason: prevReason,
                duplicateOfIssueId: prevDup,
              },
              targetHost.client,
            ).catch((err: Error) => toast.error(err.message));
          },
        },
      });
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
    } finally {
      setBusyId(null);
    }
  }

  async function handleUnsnooze(task: BoardTask) {
    if (busyId) return;
    setBusyId(task.id);
    const targetHost = resolveHost(task.hostId);
    const prevUntil = task.snoozedUntil;
    try {
      await changeTaskWorkflow(task, "unsnooze", undefined, targetHost.client);
      toast(t("tasks.toast.unsnoozedOne"), {
        duration: 8_000,
        action: prevUntil
          ? {
              label: t("tasks.undo"),
              onClick: () => {
                void changeTaskWorkflow(
                  task,
                  "snooze",
                  { snoozedUntil: prevUntil },
                  targetHost.client,
                ).catch((err: Error) => toast.error(err.message));
              },
            }
          : undefined,
      });
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
    } finally {
      setBusyId(null);
    }
  }

  return (
    <section className="task-review-page" aria-label={t("tasks.review.title")}>
      <header className="task-review-header">
        <div className="task-review-title-group">
          <History className="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
          <h1>{t("tasks.review.title")}</h1>
        </div>
        <div className="task-review-controls">
          {projectNames.length > 1 && (
            <div className="task-review-project-pills" role="group" aria-label={t("tasks.project")}>
              <button
                type="button"
                className="task-review-pill"
                data-active={!selectedProject || undefined}
                onClick={() => setSelectedProject("")}
              >
                {t("tasks.review.allProjects")}
              </button>
              {projectNames.map((name) => (
                <button
                  key={name}
                  type="button"
                  className="task-review-pill"
                  data-active={selectedProject === name || undefined}
                  onClick={() =>
                    setSelectedProject((prev) => (prev === name ? "" : name))
                  }
                >
                  {name}
                </button>
              ))}
            </div>
          )}
          <ToggleGroup
            type="single"
            variant="segmented"
            size="sm"
            aria-label={t("tasks.review.windowLabel")}
            value={windowRange}
            onValueChange={(value) => {
              if (value === "7d" || value === "30d" || value === "all") {
                setWindowRange(value);
              }
            }}
          >
            <ToggleGroupItem value="7d">{t("tasks.review.window7d")}</ToggleGroupItem>
            <ToggleGroupItem value="30d">{t("tasks.review.window30d")}</ToggleGroupItem>
            <ToggleGroupItem value="all">{t("tasks.review.windowAll")}</ToggleGroupItem>
          </ToggleGroup>
        </div>
      </header>

      <div className="task-review-scroll">
        <div className="task-review-inner">
          <div className="task-review-kpis">
            <button
              type="button"
              className="task-review-kpi"
              data-active={ledgerTab === "done" || undefined}
              onClick={() =>
                setLedgerTab((prev) => (prev === "done" ? "all" : "done"))
              }
            >
              <span className="task-review-kpi-label">{t("tasks.review.kpiDone")}</span>
              <span className="task-review-kpi-value tabular-nums">{metrics.done}</span>
            </button>
            <div className="task-review-kpi is-static">
              <span className="task-review-kpi-label">{t("tasks.review.kpiActive")}</span>
              <span className="task-review-kpi-value tabular-nums">{metrics.activeCount}</span>
            </div>
            <button
              type="button"
              className="task-review-kpi"
              data-active={ledgerTab === "snoozed" || undefined}
              onClick={() =>
                setLedgerTab((prev) => (prev === "snoozed" ? "all" : "snoozed"))
              }
            >
              <span className="task-review-kpi-label">{t("tasks.review.kpiSnoozed")}</span>
              <span className="task-review-kpi-value tabular-nums">{metrics.snoozed}</span>
            </button>
            <button
              type="button"
              className="task-review-kpi"
              data-active={ledgerTab === "cancelled" || undefined}
              onClick={() =>
                setLedgerTab((prev) =>
                  prev === "cancelled" ? "all" : "cancelled",
                )
              }
            >
              <span className="task-review-kpi-label">{t("tasks.review.kpiCancelled")}</span>
              <span className="task-review-kpi-value tabular-nums">{metrics.cancelled}</span>
            </button>
          </div>

          <div className="task-review-ledger-head">
            <h2>{t("tasks.review.ledgerTitle")}</h2>
            <ToggleGroup
              type="single"
              variant="segmented"
              size="sm"
              aria-label={t("tasks.review.ledgerFilter")}
              value={ledgerTab}
              onValueChange={(value) => {
                if (
                  value === "all" ||
                  value === "done" ||
                  value === "cancelled" ||
                  value === "snoozed"
                ) {
                  setLedgerTab(value);
                }
              }}
            >
              <ToggleGroupItem value="all">{t("tasks.review.tabAll")}</ToggleGroupItem>
              <ToggleGroupItem value="done">{t("tasks.review.tabDone")}</ToggleGroupItem>
              <ToggleGroupItem value="cancelled">
                {t("tasks.review.tabCancelled")}
              </ToggleGroupItem>
              <ToggleGroupItem value="snoozed">
                {t("tasks.review.tabSnoozed")}
              </ToggleGroupItem>
            </ToggleGroup>
          </div>

          {ledgerRows.length === 0 ? (
            <Empty className="py-12">
              <EmptyMedia variant="icon">
                <History />
              </EmptyMedia>
              <EmptyHeader>
                <EmptyTitle>{t("tasks.review.emptyTitle")}</EmptyTitle>
                <EmptyDescription>{t("tasks.review.emptyHint")}</EmptyDescription>
              </EmptyHeader>
            </Empty>
          ) : (
            <ul className="task-review-ledger" role="list">
              {ledgerRows.map(({ kind, task }) => {
                const dupTarget = task.duplicateOfIssueId
                  ? tasksById.get(task.duplicateOfIssueId)
                  : undefined;
                const projTarget = task.project
                  ? projectLookup.get(task.project.trim().toLowerCase())
                  : undefined;
                const taskHost = resolveHost(task.hostId);
                return (
                  <li
                    key={`${task.hostId ?? ""}::${task.id}`}
                    className="task-review-row"
                    data-kind={kind}
                  >
                    <span className="task-review-row-icon" data-kind={kind} aria-hidden="true">
                      {kind === "done" ? (
                        <CheckCircle2 className="size-3.5" />
                      ) : kind === "duplicate" ? (
                        <Copy className="size-3.5" />
                      ) : kind === "snoozed" ? (
                        <Clock className="size-3.5" />
                      ) : (
                        <Ban className="size-3.5" />
                      )}
                    </span>

                    <div className="task-review-row-main">
                      <div className="task-review-row-top">
                        {task.reference && (
                          <span className="task-review-ref">{task.reference}</span>
                        )}
                        <button
                          type="button"
                          className="task-review-row-title"
                          onClick={(event) => onOpenTask(task, event.currentTarget)}
                        >
                          {task.title}
                        </button>
                        <span className="task-review-kind-label" data-kind={kind}>
                          {kind === "done"
                            ? t("tasks.status.done")
                            : kind === "duplicate"
                              ? t("tasks.decision.duplicateBadge")
                              : kind === "snoozed"
                                ? t("tasks.review.snoozedBadge")
                                : t("tasks.status.cancelled")}
                        </span>
                      </div>

                      <div className="task-review-row-meta">
                        {task.project && (
                          projTarget && onOpenProject ? (
                            <button
                              type="button"
                              className="task-review-meta-link"
                              onClick={() =>
                                onOpenProject(
                                  projTarget.hostId,
                                  projTarget.projectId,
                                )
                              }
                            >
                              <Folder className="size-3 shrink-0" aria-hidden="true" />
                              <span>{task.project}</span>
                            </button>
                          ) : (
                            <span className="task-review-meta-item">
                              <Folder className="size-3 shrink-0" aria-hidden="true" />
                              <span>{task.project}</span>
                            </span>
                          )
                        )}
                        {task.agent && (
                          <span className="task-review-meta-item">
                            <HostProvider host={taskHost}>
                              <AgentAvatar agent={task.agent} size="xs" />
                            </HostProvider>
                            <span>{task.agent.name}</span>
                          </span>
                        )}
                        {task.pluginId && (
                          <span className="task-review-meta-item">
                            <TaskSourceIcon
                              pluginId={task.pluginId}
                              contributionId={task.contributionId}
                              source={task.source}
                              size={12}
                            />
                            <span>{task.sourceName || task.source}</span>
                          </span>
                        )}
                        {kind === "duplicate" && dupTarget && (
                          <button
                            type="button"
                            className="task-review-meta-link"
                            onClick={(event) =>
                              onOpenTask(dupTarget, event.currentTarget)
                            }
                          >
                            {t("tasks.decision.duplicateOf", {
                              title: dupTarget.reference || dupTarget.title,
                            })}
                          </button>
                        )}
                        {task.decisionReason && (
                          <span className="task-review-reason">
                            {task.decisionReason}
                          </span>
                        )}
                        {kind === "snoozed" && task.snoozedUntil && (
                          <span className="task-review-reason">
                            {t("tasks.snooze.untilLabel", {
                              time: formatSnoozeUntilLabel(
                                task.snoozedUntil,
                                nowMs,
                                {
                                  today: t("tasks.deadline.today"),
                                  tomorrow: t("tasks.deadline.tomorrow"),
                                },
                                i18n.language,
                              ),
                            })}
                          </span>
                        )}
                      </div>
                    </div>

                    <div className="task-review-row-right">
                      {(task.resolvedAt || task.updatedAt) && (
                        <span className="task-review-time">
                          <ActivityTime
                            timestamp={task.resolvedAt || task.updatedAt}
                            compact
                          />
                        </span>
                      )}
                      {task.execution && onOpenChat && (
                        <Button
                          type="button"
                          variant="ghost"
                          size="xs"
                          onClick={() =>
                            onOpenChat(
                              task.hostId ?? host.id,
                              task.execution!,
                              task.title,
                            )
                          }
                        >
                          <ArrowUpRight data-icon="inline-start" />
                          {t("tasks.openChat")}
                        </Button>
                      )}
                      {(kind === "cancelled" || kind === "duplicate") && (
                        <Button
                          type="button"
                          variant="ghost"
                          size="xs"
                          disabled={busyId === task.id}
                          onClick={() => void handleReopen(task)}
                        >
                          <RotateCcw data-icon="inline-start" />
                          {t("tasks.decision.reopen")}
                        </Button>
                      )}
                      {kind === "snoozed" && (
                        <Button
                          type="button"
                          variant="ghost"
                          size="xs"
                          disabled={busyId === task.id}
                          onClick={() => void handleUnsnooze(task)}
                        >
                          <AlarmClockOff data-icon="inline-start" />
                          {t("tasks.snooze.wakeNow")}
                        </Button>
                      )}
                    </div>
                  </li>
                );
              })}
            </ul>
          )}
        </div>
      </div>
    </section>
  );
}
