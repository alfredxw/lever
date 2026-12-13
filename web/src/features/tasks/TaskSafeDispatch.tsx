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
import { ChevronDown, Play, Undo2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { HostProvider, useHost, useHostRegistry } from "@/api/hostContext";
import type { Agent, TaskDispatchMode } from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import { primaryDirectory } from "@/features/worktrees/scope";
import { cn } from "@/lib/utils";
import {
  defaultTaskDispatchSettings,
  useTaskDispatchSettings,
} from "./taskDispatchSettings";
import {
  rememberDispatchAgent,
  resolveConfidentTaskTarget,
  type ConfidentDispatchReason,
} from "./taskDispatchDefaults";
import {
  useTaskDispatch,
  type TaskDispatchOptions,
  type TaskDispatchTarget,
} from "./useTaskDispatch";

export { resolveConfidentTaskTarget, type ConfidentDispatchReason };

export const UNDO_DISPATCH_WINDOW_MS = 5_000;

export function pendingDispatchKey(
  task: Pick<TaskDispatchTarget, "id" | "hostId">,
): string {
  return task.hostId ? `${task.hostId}::${task.id}` : task.id;
}

export type PendingDispatchEntry = {
  key: string;
  id: string;
  task: TaskDispatchTarget & { localNote?: string; sourceName?: string };
  agent: Agent;
  reason?: ConfidentDispatchReason | "manual";
  mode: TaskDispatchMode;
  defaultNote: string;
  startedAt: number;
  expiresAt: number;
};

export type OpenDispatchModalFn = (
  task: TaskDispatchTarget & { localNote?: string; sourceName?: string },
  initialAgentId?: string,
  trigger?: HTMLElement | null,
) => void;

type PendingDispatchContextValue = {
  entries: ReadonlyMap<string, PendingDispatchEntry>;
  nowMs: number;
  agents: readonly Agent[];
  agentsForTask: (task: Pick<TaskDispatchTarget, "hostId">) => readonly Agent[];
  getPending: (
    task: Pick<TaskDispatchTarget, "id" | "hostId">,
  ) => PendingDispatchEntry | undefined;
  hasPending: (task: Pick<TaskDispatchTarget, "id" | "hostId">) => boolean;
  openDispatchModal: OpenDispatchModalFn;
  openGlobalDefaults: () => void;
  smartDispatch: (
    task: TaskDispatchTarget & {
      localNote?: string;
      sourceName?: string;
      isNoteUnpromoted?: boolean;
    },
    options?: {
      overrideAgentId?: string;
      noteHandoverAgentId?: string;
      trigger?: HTMLElement | null;
    },
  ) => void;
  cancelPending: (key: string, silent?: boolean) => void;
  editPending: (key: string) => void;
  commitPendingNow: (key: string) => Promise<void>;
  dispatchImmediate: (
    task: TaskDispatchTarget,
    options: TaskDispatchOptions,
  ) => Promise<void>;
};

const PendingDispatchContext = createContext<PendingDispatchContextValue | null>(
  null,
);

export function usePendingDispatch() {
  return useContext(PendingDispatchContext);
}

export function PendingDispatchProvider({
  visible,
  agents,
  openDispatchModal,
  openGlobalDefaults,
  children,
}: {
  visible: boolean;
  agents: Agent[];
  openDispatchModal: OpenDispatchModalFn;
  openGlobalDefaults: () => void;
  children: ReactNode;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const registry = useHostRegistry();
  const dispatch = useTaskDispatch();
  const { data: settingsData } = useTaskDispatchSettings(visible);
  const settings = settingsData ?? defaultTaskDispatchSettings;

  const agentsForTask = useCallback(
    (task: Pick<TaskDispatchTarget, "hostId">): readonly Agent[] => {
      if (task.hostId) {
        const hostAgents = registry.overviews.get(task.hostId)?.data?.agents;
        if (hostAgents) return hostAgents;
      }
      return agents;
    },
    [agents, registry.overviews],
  );

  const [entries, setEntries] = useState<Map<string, PendingDispatchEntry>>(
    () => new Map(),
  );
  const [nowMs, setNowMs] = useState(() => Date.now());
  const entriesRef = useRef(entries);
  entriesRef.current = entries;
  const inflightIds = useRef(new Set<string>());

  const getPending = useCallback(
    (task: Pick<TaskDispatchTarget, "id" | "hostId">) =>
      entries.get(pendingDispatchKey(task)) ?? entries.get(task.id),
    [entries],
  );
  const hasPending = useCallback(
    (task: Pick<TaskDispatchTarget, "id" | "hostId">) =>
      entries.has(pendingDispatchKey(task)) || entries.has(task.id),
    [entries],
  );

  const commitEntry = useCallback(
    async (entry: PendingDispatchEntry) => {
      if (inflightIds.current.has(entry.key)) return;
      inflightIds.current.add(entry.key);
      setEntries((prev) => {
        if (!prev.has(entry.key)) return prev;
        const next = new Map(prev);
        next.delete(entry.key);
        return next;
      });
      try {
        await dispatch(entry.task, {
          agentId: entry.agent.id,
          mode: entry.mode,
        });
        rememberDispatchAgent(entry.agent.id, entry.task.sourceId);
        toast.success(
          t("tasks.enqueuedTo", {
            name: entry.agent.name,
            defaultValue: `已派发给 ${entry.agent.name}`,
          }),
        );
      } catch (err) {
        toast.error(err instanceof Error ? err.message : String(err));
      } finally {
        inflightIds.current.delete(entry.key);
      }
    },
    [dispatch, t],
  );

  useEffect(() => {
    if (entries.size === 0) return;
    const timer = window.setInterval(() => {
      const now = Date.now();
      setNowMs(now);
      for (const entry of entriesRef.current.values()) {
        if (now >= entry.expiresAt) {
          void commitEntry(entry);
        }
      }
    }, 100);
    return () => window.clearInterval(timer);
  }, [entries.size, commitEntry]);

  const cancelPending = useCallback(
    (id: string, silent = false) => {
      const existed = entriesRef.current.has(id);
      if (!existed) return;
      setEntries((prev) => {
        const next = new Map(prev);
        next.delete(id);
        return next;
      });
      if (!silent) {
        toast(t("tasks.dispatchPendingCancelled"));
      }
    },
    [t],
  );

  const editPending = useCallback(
    (id: string) => {
      const entry = entriesRef.current.get(id);
      if (!entry) return;
      cancelPending(id, true);
      openDispatchModal(entry.task, entry.agent.id);
    },
    [cancelPending, openDispatchModal],
  );

  const commitPendingNow = useCallback(
    async (id: string) => {
      const entry = entriesRef.current.get(id);
      if (!entry) return;
      await commitEntry(entry);
    },
    [commitEntry],
  );

  const smartDispatch = useCallback(
    (
      task: TaskDispatchTarget & {
        localNote?: string;
        sourceName?: string;
        isNoteUnpromoted?: boolean;
      },
      options?: {
        overrideAgentId?: string;
        noteHandoverAgentId?: string;
        trigger?: HTMLElement | null;
      },
    ) => {
      const targetHost =
        (task.hostId && registry.getHost(task.hostId)) || host;
      if (targetHost.isRemote && !targetHost.capabilities.online) {
        toast.error(t("hub.device.status.offline"));
        return;
      }
      const activeAgents = agentsForTask(task).filter((a) => !a.archived);
      const explicitAgent = options?.overrideAgentId
        ? activeAgents.find((a) => a.id === options.overrideAgentId)
        : undefined;
      const resolved = explicitAgent
        ? {
            confident: true as const,
            agent: explicitAgent,
            reason: "manual" as const,
          }
        : resolveConfidentTaskTarget(
            task,
            activeAgents,
            options?.noteHandoverAgentId,
          );

      if (!resolved.confident || !resolved.agent) {
        openDispatchModal(task, undefined, options?.trigger);
        return;
      }

      const now = Date.now();
      const key = pendingDispatchKey(task);
      const entry: PendingDispatchEntry = {
        key,
        id: task.id,
        task,
        agent: resolved.agent,
        reason: resolved.reason,
        mode: settings.defaultMode || "execute",
        defaultNote: settings.defaultNote?.trim() ?? "",
        startedAt: now,
        expiresAt: now + UNDO_DISPATCH_WINDOW_MS,
      };
      setNowMs(now);
      setEntries((prev) => {
        const next = new Map(prev);
        next.set(key, entry);
        return next;
      });
    },
    [
      agentsForTask,
      host,
      openDispatchModal,
      registry,
      settings.defaultMode,
      settings.defaultNote,
      t,
    ],
  );

  const dispatchImmediate = useCallback(
    async (task: TaskDispatchTarget, options: TaskDispatchOptions) => {
      cancelPending(pendingDispatchKey(task), true);
      cancelPending(task.id, true);
      await dispatch(task, options);
    },
    [cancelPending, dispatch],
  );

  // Global 'Z' shortcut in Works cancels the latest pending dispatch.
  useEffect(() => {
    if (!visible || entries.size === 0) return;
    function onKeyDown(event: KeyboardEvent) {
      if (event.metaKey || event.ctrlKey || event.altKey || event.shiftKey) {
        return;
      }
      if (event.key.toLowerCase() !== "z") return;
      const el = event.target as HTMLElement | null;
      if (
        el &&
        (el.tagName === "INPUT" ||
          el.tagName === "TEXTAREA" ||
          el.tagName === "SELECT" ||
          el.isContentEditable)
      ) {
        return;
      }
      const keys = [...entriesRef.current.keys()];
      const lastId = keys[keys.length - 1];
      if (!lastId) return;
      event.preventDefault();
      cancelPending(lastId);
    }
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [visible, entries.size, cancelPending]);

  const value = useMemo<PendingDispatchContextValue>(
    () => ({
      entries,
      nowMs,
      agents,
      agentsForTask,
      getPending,
      hasPending,
      openDispatchModal,
      openGlobalDefaults,
      smartDispatch,
      cancelPending,
      editPending,
      commitPendingNow,
      dispatchImmediate,
    }),
    [
      entries,
      nowMs,
      agents,
      agentsForTask,
      getPending,
      hasPending,
      openDispatchModal,
      openGlobalDefaults,
      smartDispatch,
      cancelPending,
      editPending,
      commitPendingNow,
      dispatchImmediate,
    ],
  );

  return (
    <PendingDispatchContext.Provider value={value}>
      {children}
      <TaskPendingDispatchTray />
    </PendingDispatchContext.Provider>
  );
}

export function TaskSafeDispatchButton({
  task,
  noteHandoverAgentId,
  size = "sm",
  variant = "default",
  unassignedAriaLabel,
  disabled,
  className,
}: {
  task: TaskDispatchTarget & {
    localNote?: string;
    sourceName?: string;
    isNoteUnpromoted?: boolean;
  };
  noteHandoverAgentId?: string;
  size?: "xs" | "sm";
  variant?: "default" | "outline" | "secondary";
  unassignedAriaLabel?: string;
  disabled?: boolean;
  className?: string;
}) {
  const { t } = useTranslation();
  const ctx = usePendingDispatch();
  if (!ctx) return null;

  const pending = ctx.getPending(task);
  if (pending) {
    const seconds = Math.max(
      1,
      Math.ceil((pending.expiresAt - ctx.nowMs) / 1000),
    );
    return (
      <Button
        type="button"
        size={size}
        variant="outline"
        disabled={disabled}
        className={cn("tabular-nums", className)}
        onClick={(event) => {
          event.stopPropagation();
          ctx.cancelPending(pending.key);
        }}
      >
        <Undo2 data-icon="inline-start" />
        {t("tasks.dispatchUndoCountdown", { seconds })}
      </Button>
    );
  }

  const resolved = resolveConfidentTaskTarget(
    task,
    ctx.agentsForTask(task),
    noteHandoverAgentId,
  );

  if (resolved.confident && resolved.agent) {
    const reasonText = resolved.reason
      ? t(`tasks.dispatchReason.${resolved.reason}`)
      : "";
    return (
      <div
        className={cn("task-split-dispatch", className)}
        data-size={size}
        data-variant={variant}
        onClick={(event) => event.stopPropagation()}
      >
        <Button
          type="button"
          size={size}
          variant={variant}
          disabled={disabled}
          className="task-split-dispatch-main"
          title={`${t("tasks.dispatchToAgent", { name: resolved.agent.name })}${reasonText ? ` (${reasonText})` : ""}`}
          onClick={(event) => {
            event.stopPropagation();
            ctx.smartDispatch(task, {
              noteHandoverAgentId,
              trigger: event.currentTarget,
            });
          }}
        >
          <Play className="size-3 shrink-0 fill-current" aria-hidden="true" />
          <span className="truncate">
            {t("tasks.dispatchToAgent", { name: resolved.agent.name })}
          </span>
        </Button>
        <Button
          type="button"
          size={size === "xs" ? "icon-xs" : "icon-sm"}
          variant={variant}
          disabled={disabled}
          className="task-split-dispatch-caret"
          aria-label={t("tasks.dispatchCustomize")}
          title={t("tasks.dispatchCustomize")}
          onClick={(event) => {
            event.stopPropagation();
            ctx.openDispatchModal(
              task,
              resolved.agent?.id,
              event.currentTarget,
            );
          }}
        >
          <ChevronDown className="size-3.5" aria-hidden="true" />
        </Button>
      </div>
    );
  }

  return (
    <Button
      type="button"
      size={size}
      variant="outline"
      disabled={disabled}
      className={className}
      aria-label={unassignedAriaLabel}
      aria-haspopup="dialog"
      title={t("tasks.dispatchUnassignedHint")}
      onClick={(event) => {
        event.stopPropagation();
        ctx.openDispatchModal(task, undefined, event.currentTarget);
      }}
    >
      {t("tasks.dispatchChooseAgent")}
    </Button>
  );
}

export function TaskPendingDispatchTray() {
  const { t } = useTranslation();
  const host = useHost();
  const registry = useHostRegistry();
  const ctx = usePendingDispatch();
  if (!ctx || ctx.entries.size === 0) return null;

  return (
    <aside
      className="task-pending-tray"
      aria-live="polite"
      aria-label={t("tasks.dispatchPendingBadge")}
    >
      {[...ctx.entries.values()].map((entry) => {
        const entryHost =
          (entry.task.hostId && registry.getHost(entry.task.hostId)) || host;
        const remainingMs = Math.max(0, entry.expiresAt - ctx.nowMs);
        const seconds = Math.max(1, Math.ceil(remainingMs / 1000));
        const pct = Math.min(
          100,
          Math.max(0, (remainingMs / UNDO_DISPATCH_WINDOW_MS) * 100),
        );
        const repoPath = primaryDirectory(entry.agent.profile);
        const modeLabel = t(`tasks.dispatchMode.${entry.mode || "execute"}`);
        const notePreview =
          entry.task.localNote?.trim() || entry.defaultNote || "";

        return (
          <div key={entry.key} className="task-pending-card floating-surface">
            <div className="task-pending-card-head">
              <div className="flex min-w-0 items-center gap-2">
                <HostProvider host={entryHost}>
                  <AgentAvatar agent={entry.agent} size="sm" />
                </HostProvider>
                <span className="truncate text-[13px] font-medium text-foreground">
                  {t("tasks.dispatchPendingTitle", { name: entry.agent.name })}
                </span>
                <span className="task-pending-mode-pill">{modeLabel}</span>
              </div>
              <span className="task-pending-countdown tabular-nums">
                {seconds}s
              </span>
            </div>

            <div className="task-pending-card-meta">
              <span className="truncate font-medium text-foreground/90">
                {entry.task.title}
              </span>
              {repoPath && (
                <code className="task-pending-repo" title={repoPath}>
                  {repoPath}
                </code>
              )}
              {notePreview && (
                <span className="truncate text-[11.5px] text-muted-foreground">
                  {notePreview}
                </span>
              )}
            </div>

            <div className="task-pending-progress" aria-hidden="true">
              <div
                className="task-pending-progress-fill"
                style={{ width: `${pct}%` }}
              />
            </div>

            <div className="task-pending-card-actions">
              <Button
                type="button"
                size="xs"
                variant="ghost"
                onClick={() => ctx.editPending(entry.key)}
              >
                {t("tasks.dispatchPendingEdit")}
              </Button>
              <div className="ml-auto flex items-center gap-1.5">
                <Button
                  type="button"
                  size="xs"
                  variant="outline"
                  onClick={() => ctx.cancelPending(entry.key)}
                >
                  {t("tasks.dispatchPendingUndo")}
                </Button>
                <Button
                  type="button"
                  size="xs"
                  onClick={() => void ctx.commitPendingNow(entry.key)}
                >
                  {t("tasks.dispatchPendingSendNow")}
                </Button>
              </div>
            </div>
          </div>
        );
      })}
    </aside>
  );
}
