import { useMemo, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  ArrowUpRight,
  Ban,
  Check,
  Clock,
  Ellipsis,
  Folder,
  ListTodo,
  LoaderCircle,
  Play,
  RotateCcw,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { active, clientApi, fetchLocalOverview } from "@/api/client";
import { useHost } from "@/api/hostContext";
import type {
  Agent,
  Issue,
  IssueCreate,
  IssueUpdate,
  Overview,
  Run,
  SendInput,
  Session,
} from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import { computeSnoozePresetUntil } from "@/features/tasks/taskTriageLogic";

export function TopicWorkItemRibbon({
  session,
  agent,
  effectiveTaskId,
  title,
  latestRun,
  activeRun,
  enabled,
  onLocateWorkItem,
}: {
  session: Session;
  agent: Agent;
  effectiveTaskId?: string;
  title: string;
  latestRun?: Run;
  activeRun?: Run;
  enabled: boolean;
  onLocateWorkItem?: (issueId: string) => void;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const [promoteOpen, setPromoteOpen] = useState(false);
  const [promoteTitle, setPromoteTitle] = useState("");
  const [promoteProject, setPromoteProject] = useState("");
  const [cancelOpen, setCancelOpen] = useState(false);
  const [cancelReason, setCancelReason] = useState("");

  const canWrite =
    !agent.archived && (!host.isRemote || host.capabilities.online);

  const overviewQuery = useQuery({
    queryKey: ["overview"],
    queryFn: fetchLocalOverview,
    staleTime: Infinity,
    enabled,
    subscribed: false,
  });
  const projects = overviewQuery.data?.projects ?? [];

  const issuesQuery = useQuery({
    queryKey: ["issues"],
    queryFn: ({ client, signal }) =>
      clientApi<Issue[]>(client, "/tasks/issues", undefined, "GET", signal),
    enabled: enabled && Boolean(host.capabilities.works),
    staleTime: 15_000,
  });

  const issue = useMemo(() => {
    const list = issuesQuery.data ?? [];
    if (effectiveTaskId) {
      const byId = list.find((item) => item.id === effectiveTaskId);
      if (byId) return byId;
    }
    return list.find(
      (item) =>
        item.execution?.sessionId === session.id ||
        item.origin?.sessionId === session.id,
    );
  }, [issuesQuery.data, effectiveTaskId, session.id]);

  const defaultProjectName = useMemo(() => {
    if (agent.profile.projectId) {
      const matched = projects.find((p) => p.id === agent.profile.projectId);
      if (matched) return matched.name;
    }
    return "";
  }, [agent.profile.projectId, projects]);

  const patchIssue = useMutation({
    mutationFn: ({ id, patch }: { id: string; patch: IssueUpdate }) =>
      host.api<Issue>(`/tasks/issues/${encodeURIComponent(id)}`, patch, "PATCH"),
    onSuccess: () => {
      void host.client.invalidateQueries({ queryKey: ["issues"] });
      void host.client.invalidateQueries({ queryKey: ["overview"] });
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const startExecution = useMutation({
    mutationFn: async () => {
      const input: SendInput = {
        commandId: `topic-exec:${crypto.randomUUID()}`,
        chatId: session.chatId,
        sessionId: session.kind === "topic" ? session.id : undefined,
        agentId: agent.id,
        operation: session.kind === "topic" ? "reply" : "main",
        delivery: "queue",
        text: t("tasks.topicRibbon.startExecutionPrompt"),
      };
      return host.api<Run>("/messages", input, "POST");
    },
    onSuccess: () => {
      void host.client.invalidateQueries({ queryKey: ["issues"] });
      void host.client.invalidateQueries({ queryKey: ["overview"] });
      void host.client.invalidateQueries({ queryKey: ["session", session.id] });
      toast.success(t("tasks.topicRibbon.startedExecutionToast"));
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const promoteTopic = useMutation({
    mutationFn: async () => {
      const payload: IssueCreate = {
        sourceKind: "manual",
        title: (promoteTitle.trim() || title.trim() || t("chat.topic")).slice(
          0,
          80,
        ),
        project: promoteProject.trim() || undefined,
        assigneeAgentId: agent.id,
        originRunId: latestRun?.id || undefined,
        status: "todo",
      };
      return host.api<Issue>("/tasks/issues", payload, "POST");
    },
    onSuccess: (created) => {
      setPromoteOpen(false);
      void host.client.invalidateQueries({ queryKey: ["issues"] });
      toast.success(t("tasks.topicRibbon.promotedToast"), {
        action: onLocateWorkItem
          ? {
              label: t("tasks.topicRibbon.viewInWorks"),
              onClick: () => onLocateWorkItem(created.id),
            }
          : undefined,
      });
    },
    onError: (err: Error) => toast.error(err.message),
  });

  if (!host.capabilities.works) return null;

  // Ordinary / casual topic: show only a restrained "Promote to work item" trigger.
  if (!issue) {
    if (!canWrite || session.kind !== "topic" || !latestRun) return null;
    return (
      <div className="topic-promote-bar">
        <Popover
          open={promoteOpen}
          onOpenChange={(open) => {
            setPromoteOpen(open);
            if (open) {
              setPromoteTitle(title.slice(0, 80));
              setPromoteProject(defaultProjectName);
            }
          }}
        >
          <PopoverTrigger asChild>
            <Button
              type="button"
              variant="ghost"
              size="xs"
              className="topic-promote-trigger"
            >
              <ListTodo className="size-3.5" aria-hidden="true" />
              <span>{t("tasks.topicRibbon.promoteToWork")}</span>
            </Button>
          </PopoverTrigger>
          <PopoverContent align="end" className="w-72 p-3">
            <form
              className="grid gap-2.5"
              onSubmit={(event) => {
                event.preventDefault();
                if (!promoteTopic.isPending) promoteTopic.mutate();
              }}
            >
              <div className="text-xs font-semibold text-foreground">
                {t("tasks.topicRibbon.promoteDialogTitle")}
              </div>
              <Input
                className="h-8 text-xs"
                maxLength={80}
                value={promoteTitle}
                placeholder={t("tasks.untitled")}
                onChange={(event) => setPromoteTitle(event.target.value)}
              />
              {projects.length > 0 && (
                <div className="grid gap-1">
                  <span className="text-[11px] text-muted-foreground">
                    {t("tasks.project")}
                  </span>
                  <div className="flex flex-wrap gap-1">
                    {projects.map((proj) => (
                      <button
                        key={proj.id}
                        type="button"
                        className="task-decision-chip"
                        data-selected={
                          promoteProject === proj.name || undefined
                        }
                        onClick={() =>
                          setPromoteProject((prev) =>
                            prev === proj.name ? "" : proj.name,
                          )
                        }
                      >
                        {proj.name}
                      </button>
                    ))}
                  </div>
                </div>
              )}
              <div className="flex items-center justify-end gap-1.5 pt-1">
                <Button
                  type="button"
                  size="xs"
                  variant="ghost"
                  disabled={promoteTopic.isPending}
                  onClick={() => setPromoteOpen(false)}
                >
                  {t("common.cancel")}
                </Button>
                <Button
                  type="submit"
                  size="xs"
                  disabled={promoteTopic.isPending || !promoteTitle.trim()}
                >
                  {promoteTopic.isPending && (
                    <LoaderCircle className="size-3 animate-spin" />
                  )}
                  <span>{t("tasks.topicRibbon.confirmPromote")}</span>
                </Button>
              </div>
            </form>
          </PopoverContent>
        </Popover>
      </div>
    );
  }

  // Bound work-item topic: compact 36-38px lifecycle ribbon.
  const isRunning = Boolean(activeRun && active(activeRun.status));
  const isDone = issue.done || issue.status === "done";
  const isCancelled = issue.status === "cancelled";
  const isPlanRun = Boolean(latestRun?.disableWriteTools);
  const planReady =
    !isRunning && !isDone && !isCancelled && isPlanRun && latestRun?.status === "completed";

  const stage = isDone
    ? { key: "done", label: t("tasks.status.done") }
    : isCancelled
      ? {
          key: "cancelled",
          label:
            issue.resolution === "duplicate" || issue.duplicateOfIssueId
              ? t("tasks.decision.duplicateBadge")
              : t("tasks.status.cancelled"),
        }
      : isRunning
        ? {
            key: "running",
            label: isPlanRun
              ? t("tasks.topicRibbon.stagePlanning")
              : t("tasks.topicRibbon.stageExecuting"),
          }
        : planReady
          ? { key: "plan_ready", label: t("tasks.topicRibbon.stagePlanReady") }
          : issue.boardStatus === "review"
            ? { key: "review", label: t("tasks.status.review") }
            : { key: "todo", label: t("tasks.status.todo") };

  const busy = patchIssue.isPending || startExecution.isPending;

  return (
    <div className="topic-work-ribbon" data-stage={stage.key}>
      <div className="topic-work-ribbon-meta">
        <span className="topic-work-stage" data-stage={stage.key}>
          <span className="topic-work-dot" data-stage={stage.key} aria-hidden="true" />
          <span>{stage.label}</span>
        </span>
        {issue.externalRef && (
          <span className="topic-work-ref">{issue.externalRef}</span>
        )}
        {issue.project && (
          <button
            type="button"
            className="topic-work-project"
            onClick={() => onLocateWorkItem?.(issue.id)}
          >
            <Folder className="size-3 shrink-0" aria-hidden="true" />
            <span className="truncate">{issue.project}</span>
            <ArrowUpRight className="size-3 shrink-0 opacity-65" aria-hidden="true" />
          </button>
        )}
      </div>

      <div className="topic-work-ribbon-actions">
        {planReady && canWrite && (
          <Button
            type="button"
            size="xs"
            variant="default"
            disabled={busy}
            onClick={() => startExecution.mutate()}
          >
            {startExecution.isPending ? (
              <LoaderCircle className="size-3 animate-spin" />
            ) : (
              <Play className="size-3" />
            )}
            <span>{t("tasks.topicRibbon.startExecution")}</span>
          </Button>
        )}
        {!isRunning && !isDone && !isCancelled && canWrite && (
          <Button
            type="button"
            size="xs"
            variant={planReady ? "ghost" : "outline"}
            disabled={busy}
            onClick={() => {
              patchIssue.mutate(
                { id: issue.id, patch: { done: true } },
                {
                  onSuccess: () => {
                    toast(t("tasks.topicRibbon.completedToast"), {
                      duration: 8_000,
                      action: {
                        label: t("tasks.undo"),
                        onClick: () =>
                          patchIssue.mutate({
                            id: issue.id,
                            patch: { done: false },
                          }),
                      },
                    });
                  },
                },
              );
            }}
          >
            <Check className="size-3" />
            <span>{t("tasks.topicRibbon.markDone")}</span>
          </Button>
        )}
        {(isDone || isCancelled) && canWrite && (
          <Button
            type="button"
            size="xs"
            variant="ghost"
            disabled={busy}
            onClick={() =>
              patchIssue.mutate({
                id: issue.id,
                patch: isCancelled ? { action: "reopen" } : { done: false },
              })
            }
          >
            <RotateCcw className="size-3" />
            <span>{t("tasks.decision.reopen")}</span>
          </Button>
        )}
        <Popover open={cancelOpen} onOpenChange={setCancelOpen}>
          <PopoverTrigger asChild>
            <span className="sr-only" />
          </PopoverTrigger>
          <PopoverContent align="end" className="w-64 p-2.5">
            <form
              className="grid gap-2"
              onSubmit={(event) => {
                event.preventDefault();
                patchIssue.mutate(
                  {
                    id: issue.id,
                    patch: {
                      action: "cancel",
                      decisionReason: cancelReason.trim(),
                    },
                  },
                  {
                    onSuccess: () => {
                      setCancelOpen(false);
                      setCancelReason("");
                      toast(t("tasks.decision.cancelledToast"), {
                        duration: 8_000,
                        action: {
                          label: t("tasks.undo"),
                          onClick: () =>
                            patchIssue.mutate({
                              id: issue.id,
                              patch: { action: "reopen" },
                            }),
                        },
                      });
                    },
                  },
                );
              }}
            >
              <Input
                className="h-7 text-xs"
                placeholder={t("tasks.decision.cancelReasonPlaceholder")}
                value={cancelReason}
                onChange={(event) => setCancelReason(event.target.value)}
              />
              <div className="flex justify-end gap-1">
                <Button
                  type="button"
                  size="xs"
                  variant="ghost"
                  onClick={() => setCancelOpen(false)}
                >
                  {t("common.cancel")}
                </Button>
                <Button type="submit" size="xs" disabled={busy}>
                  {t("tasks.decision.confirmCancel")}
                </Button>
              </div>
            </form>
          </PopoverContent>
        </Popover>
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              aria-label={t("tasks.detail")}
            >
              <Ellipsis />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="w-40">
            {onLocateWorkItem && (
              <DropdownMenuItem onSelect={() => onLocateWorkItem(issue.id)}>
                <ArrowUpRight className="size-3.5" />
                <span>{t("tasks.topicRibbon.viewInWorks")}</span>
              </DropdownMenuItem>
            )}
            {!isDone && !isCancelled && canWrite && (
              <>
                <DropdownMenuItem
                  onSelect={() => {
                    const until = computeSnoozePresetUntil("tomorrow", Date.now());
                    patchIssue.mutate(
                      { id: issue.id, patch: { snoozedUntil: until } },
                      {
                        onSuccess: () =>
                          toast.success(t("attentionInbox.snoozedTomorrowToast")),
                      },
                    );
                  }}
                >
                  <Clock className="size-3.5" />
                  <span>{t("attentionInbox.actionSnooze")}</span>
                </DropdownMenuItem>
                <DropdownMenuSeparator />
                <DropdownMenuItem
                  variant="destructive"
                  onSelect={() => setCancelOpen(true)}
                >
                  <Ban className="size-3.5" />
                  <span>{t("tasks.decision.cancelWork")}</span>
                </DropdownMenuItem>
              </>
            )}
          </DropdownMenuContent>
        </DropdownMenu>
      </div>
    </div>
  );
}
