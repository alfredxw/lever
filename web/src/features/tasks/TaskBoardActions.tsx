import { useState } from "react";
import {
  AlarmClock,
  AlarmClockOff,
  Archive,
  Ellipsis,
  ListTodo,
  Trash2,
  Undo2,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { useHost, useHostRegistry } from "@/api/hostContext";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { ToolbarButton } from "@/components/ui/toolbar-button";
import { TooltipProvider } from "@/components/ui/tooltip";
import type { TaskStatus } from "./taskDocument";
import type { TaskTarget } from "./useTaskDispatch";
import { TaskSnoozeMenu } from "./TaskSnoozeMenu";
import {
  canSnoozeTask,
  computeSnoozePresetUntil,
  formatSnoozeUntilLabel,
  isTaskSnoozed,
  snoozePresetOrder,
} from "./taskTriageLogic";
import { changeTaskWorkflow, useTaskWorkflowUpdate } from "./taskWorkflow";

export type TaskBoardActionKind =
  | "todo"
  | "close"
  | "reopen"
  | "delete"
  | "snooze"
  | "unsnooze";

export function TaskBoardActions({
  task,
  status,
  snoozedUntil,
  nowMs = Date.now(),
  snoozeOpen,
  onSnoozeOpenChange,
  disabled,
  inline = false,
  onDeleted,
  onActionApplied,
}: {
  task: TaskTarget & { title: string };
  status: TaskStatus;
  snoozedUntil?: number;
  nowMs?: number;
  snoozeOpen?: boolean;
  onSnoozeOpenChange?: (open: boolean) => void;
  disabled?: boolean;
  inline?: boolean;
  onDeleted?: () => void;
  onActionApplied?: (
    action: TaskBoardActionKind,
    meta?: { previousSnoozedUntil?: number; snoozedUntil?: number },
  ) => void;
}) {
  const { t, i18n } = useTranslation();
  const host = useHost();
  const registry = useHostRegistry();
  const taskHost = (task.hostId && registry.getHost(task.hostId)) || host;
  const [confirming, setConfirming] = useState(false);
  const update = useTaskWorkflowUpdate(task);
  const busy = disabled || update.isPending;
  const deleteLabel = t("tasks.removeItem");
  const canSnooze = canSnoozeTask({ status });
  const activeSnooze = isTaskSnoozed({ status, snoozedUntil }, nowMs);
  const hostReadOnly = taskHost.isRemote && Boolean(taskHost.node?.readOnlyFs);
  const noteOrAutoReadOnly =
    hostReadOnly && (task.record === "note" || task.record === "automation");
  const autoReadOnly = hostReadOnly && task.record === "automation";
  const canDelete = !autoReadOnly;
  const actions = [
    status !== "todo" &&
      status !== "unconfirmed" &&
      !noteOrAutoReadOnly && {
        action: "todo" as const,
        icon: ListTodo,
        label: t("tasks.returnTodo"),
      },
    status === "closed" &&
      !inline &&
      !autoReadOnly && {
        action: "reopen" as const,
        icon: Undo2,
        label: t("tasks.restoreItem"),
      },
    status !== "closed" &&
      !autoReadOnly && {
        action: "close" as const,
        icon: Archive,
        label: t("tasks.archiveItem"),
      },
  ].filter((entry) => entry !== false);

  function showUndoToast(
    message: string,
    undo: () => Promise<void>,
  ) {
    toast(message, {
      duration: 10_000,
      action: {
        label: t("tasks.undo"),
        onClick: () => {
          void undo().catch((error: Error) => toast.error(error.message));
        },
      },
    });
  }

  function change(action: "todo" | "close" | "reopen" | "delete") {
    const prevSnoozed = snoozedUntil;
    update.mutate(action, {
      onSuccess: () => {
        setConfirming(false);
        if (action === "delete") {
          onDeleted?.();
        } else if (action === "close") {
          showUndoToast(t("tasks.toast.archivedOne"), () =>
            changeTaskWorkflow(task, "reopen", undefined, taskHost.client),
          );
        }
        onActionApplied?.(action, { previousSnoozedUntil: prevSnoozed });
      },
      onError: (error) => toast.error(error.message),
    });
  }

  function handleSnooze(untilMs: number) {
    const prevSnoozed = snoozedUntil;
    update.mutate(
      { action: "snooze", snoozedUntil: untilMs },
      {
        onSuccess: () => {
          const untilLabel = formatSnoozeUntilLabel(
            untilMs,
            Date.now(),
            {
              today: t("tasks.deadline.today"),
              tomorrow: t("tasks.deadline.tomorrow"),
            },
            i18n.language,
          );
          showUndoToast(
            t("tasks.toast.snoozedOne", { time: untilLabel }),
            () =>
              prevSnoozed && prevSnoozed > Date.now()
                ? changeTaskWorkflow(
                    task,
                    "snooze",
                    {
                      snoozedUntil: prevSnoozed,
                    },
                    taskHost.client,
                  )
                : changeTaskWorkflow(task, "unsnooze", undefined, taskHost.client),
          );
          onActionApplied?.("snooze", {
            previousSnoozedUntil: prevSnoozed,
            snoozedUntil: untilMs,
          });
        },
        onError: (error) => toast.error(error.message),
      },
    );
  }

  function handleUnsnooze() {
    const prevSnoozed = snoozedUntil;
    update.mutate("unsnooze", {
      onSuccess: () => {
        if (prevSnoozed && prevSnoozed > Date.now()) {
          showUndoToast(t("tasks.toast.unsnoozedOne"), () =>
            changeTaskWorkflow(
              task,
              "snooze",
              { snoozedUntil: prevSnoozed },
              taskHost.client,
            ),
          );
        }
        onActionApplied?.("unsnooze", { previousSnoozedUntil: prevSnoozed });
      },
      onError: (error) => toast.error(error.message),
    });
  }

  const snoozeDateLabels = {
    today: t("tasks.deadline.today"),
    tomorrow: t("tasks.deadline.tomorrow"),
  };

  return (
    <Dialog
      open={confirming}
      onOpenChange={(open) => {
        if (!update.isPending) setConfirming(open);
      }}
    >
      {inline ? (
        <TooltipProvider delayDuration={350}>
          <div className="flex shrink-0 items-center gap-1">
            {canSnooze && (
              <TaskSnoozeMenu
                open={snoozeOpen}
                onOpenChange={onSnoozeOpenChange}
                nowMs={nowMs}
                snoozedUntil={snoozedUntil}
                disabled={busy}
                align="start"
                side="top"
                onSnooze={handleSnooze}
                onUnsnooze={activeSnooze ? handleUnsnooze : undefined}
              >
                <ToolbarButton
                  label={
                    activeSnooze
                      ? t("tasks.snooze.change")
                      : t("tasks.snooze.action")
                  }
                  disabled={busy}
                >
                  <AlarmClock />
                </ToolbarButton>
              </TaskSnoozeMenu>
            )}
            {actions.map(({ action, icon: Icon, label }) => (
              <ToolbarButton
                key={action}
                label={label}
                disabled={busy}
                onClick={() => change(action)}
              >
                <Icon />
              </ToolbarButton>
            ))}
            {canDelete && (
              <DialogTrigger asChild>
                <ToolbarButton
                  label={deleteLabel}
                  className="hover:text-destructive focus-visible:text-destructive"
                  disabled={busy}
                >
                  <Trash2 />
                </ToolbarButton>
              </DialogTrigger>
            )}
          </div>
        </TooltipProvider>
      ) : (
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button
              size="icon-xs"
              variant="ghost"
              aria-label={t("tasks.manageItem")}
              aria-description={task.title}
              disabled={busy}
            >
              <Ellipsis />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end">
            {canSnooze && (
              <DropdownMenuSub>
                <DropdownMenuSubTrigger disabled={busy}>
                  <AlarmClock />
                  {t("tasks.snooze.action")}
                </DropdownMenuSubTrigger>
                <DropdownMenuSubContent className="w-52">
                  {snoozePresetOrder.map((preset) => {
                    const until = computeSnoozePresetUntil(preset, nowMs);
                    return (
                      <DropdownMenuItem
                        key={preset}
                        onSelect={() => handleSnooze(until)}
                      >
                        <span className="truncate">
                          {t("tasks.snooze.preset." + preset)}
                        </span>
                        <span className="ml-auto pl-3 text-[11px] text-muted-foreground tabular-nums">
                          {formatSnoozeUntilLabel(
                            until,
                            nowMs,
                            snoozeDateLabels,
                            i18n.language,
                          )}
                        </span>
                      </DropdownMenuItem>
                    );
                  })}
                  {activeSnooze && (
                    <>
                      <DropdownMenuSeparator />
                      <DropdownMenuItem onSelect={handleUnsnooze}>
                        <AlarmClockOff />
                        {t("tasks.snooze.wakeNow")}
                      </DropdownMenuItem>
                    </>
                  )}
                </DropdownMenuSubContent>
              </DropdownMenuSub>
            )}
            {actions.map(({ action, icon: Icon, label }) => (
              <DropdownMenuItem key={action} onSelect={() => change(action)}>
                <Icon />
                {label}
              </DropdownMenuItem>
            ))}
            {canDelete && (actions.length > 0 || canSnooze) && (
              <DropdownMenuSeparator />
            )}
            {canDelete && (
              <DropdownMenuItem
                variant="destructive"
                onSelect={() => setConfirming(true)}
              >
                <Trash2 />
                {deleteLabel}
              </DropdownMenuItem>
            )}
          </DropdownMenuContent>
        </DropdownMenu>
      )}
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{deleteLabel}</DialogTitle>
          <DialogDescription>
            {t("tasks.removeItemConfirm", { title: task.title })}
          </DialogDescription>
        </DialogHeader>
        <DialogFooter>
          <Button
            variant="outline"
            disabled={update.isPending}
            onClick={() => setConfirming(false)}
          >
            {t("common.cancel")}
          </Button>
          <Button
            variant="destructive"
            disabled={update.isPending}
            onClick={() => change("delete")}
          >
            {deleteLabel}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
