import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  ChevronDown,
  ChevronRight,
  Ellipsis,
  Inbox,
  Plus,
  Search,
  SquareKanban,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { APIError, clientApi } from "@/api/client";
import {
  HostProvider,
  LOCAL_HOST_ID,
  useHost,
  useHostRegistry,
  type HostId,
  type HostRuntime,
} from "@/api/hostContext";
import type {
  Agent,
  Chat,
  Issue,
  Project,
  Request,
  TaskExecution,
  TaskLocation,
  TaskNoteSummary,
  TaskSource,
  TaskTriageSnapshot,
  TaskView,
  TaskViewFilters,
} from "@/api/types.gen";
import type { OpenRun } from "@/features/chat/DelegatedTasks";
import { ErrorNotice, Loading } from "@/components/common";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyTitle,
} from "@/components/ui/empty";
import { Field, FieldLabel } from "@/components/ui/field";
import {
  InputGroup,
  InputGroupAddon,
  InputGroupInput,
} from "@/components/ui/input-group";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { SecondarySidebar } from "@/components/workbench/SecondarySidebar";
import {
  HostIcon,
  HostScopeFilterControl,
} from "@/features/nodes/HostScopeMenu";
import { hostDisplayName, useHostScope } from "@/features/nodes/useHostScope";
import { BoardTaskDetail } from "./BoardTaskDetail";
import {
  resolveTaskNoteId,
  selectedTaskNoteKey,
  taskNoteQuery,
  taskNotesQuery,
} from "./noteQueries";
import { TaskBoard, type BoardView } from "./TaskBoard";
import {
  boardViewStorageKey,
  deleteBoardDisplayMode,
  getBoardDisplayMode,
  setBoardDisplayMode,
} from "./taskBoardDisplay";
import { TaskDispatchPanel } from "./TaskDispatchPanel";
import {
  TaskGlobalDispatchDialog,
  TaskGlobalDispatchTrigger,
} from "./TaskGlobalDispatchDialog";
import {
  PendingDispatchProvider,
  type OpenDispatchModalFn,
} from "./TaskSafeDispatch";
import {
  TaskAiTriageDialog,
  type TriageScopeCandidates,
} from "./TaskAiTriageDialog";
import { TaskAiTriageBanner, TaskAiTriageSheet } from "./TaskAiTriageSheet";
import { TaskInbox } from "./TaskInbox";
import { TaskLabelDialog } from "./TaskLabelDialog";
import { TaskNoteList } from "./TaskNoteList";
import type { TaskReveal } from "./TaskNoteView";
import type { ConversationLinkAttrs } from "./ConversationLinkView";
import { TaskNotePane } from "./TaskNotePane";
import {
  compareTasksByDeadline,
  sortInboxTasks,
  taskInboxReason,
  type AgentQueueMetrics,
  type BoardTask,
  type InboxReason,
} from "./taskBoardModel";
import { defaultReminderSettings } from "./taskDeadlines";
import type { AiTriageScope } from "./taskAiTriageLogic";
import { setActiveNoteClient } from "./noteAsset";
import { clearTaskTriage } from "./useTaskAiTriage";
import type { TaskWorkflow } from "./taskWorkflow";
import {
  TaskSidebarGroups,
  TaskSidebarItems,
  type TaskSection,
} from "./TaskSidebar";
import { AddTaskSourceDialog, TaskSourceDetail } from "./TaskSources";
import { TaskSourceIcon } from "./TaskSourceIcon";
import {
  useTaskDispatch,
  type TaskDispatchTarget,
  type TaskTarget,
} from "./useTaskDispatch";
import {
  createTaskNote,
  useTaskDrafts,
  useTaskDraftSummaries,
  useUnsavedTaskWarning,
} from "./useTaskNote";
import { removeTaskView, saveTaskView } from "./useTaskViews";
import {
  MultiHostWorksBridges,
  useMultiHostWorksStore,
  type HostWorksData,
} from "./useMultiHostWorks";
import "./tasks.css";

const defaultBoard: BoardView = {
  group: "status",
  sort: "deadline",
  filters: {},
};

type PageSection = TaskSection | "inbox";

type ScopedRef = { hostId: HostId; id: string };

type ViewDialog =
  | { mode: "new" | "saveAs"; from: BoardView; hostId: HostId }
  | { mode: "rename"; view: TaskView; host: HostRuntime };

function sameBoard(left: BoardView, right: BoardView) {
  if (left.group !== right.group) return false;
  if ((left.sort || "deadline") !== (right.sort || "deadline")) return false;
  if ((left.quickFilter ?? "agent") !== (right.quickFilter ?? "agent"))
    return false;
  const fields = Object.keys({
    ...left.filters,
    ...right.filters,
  }) as (keyof TaskViewFilters)[];
  return fields.every((field) => {
    const a = left.filters[field] ?? [];
    const b = right.filters[field] ?? [];
    return a.length === b.length && a.every((value) => b.includes(value));
  });
}

function encodeScopedNote(hostId: HostId, noteId: string): string {
  return noteId ? `${hostId}::${noteId}` : "";
}

function decodeScopedNote(
  raw: string,
  defaultHostId: HostId,
): { hostId: HostId; noteId: string } {
  const sep = raw.indexOf("::");
  if (sep > 0) {
    return { hostId: raw.slice(0, sep), noteId: raw.slice(sep + 2) };
  }
  return { hostId: defaultHostId, noteId: raw };
}

function scopedTaskKey(hostId: HostId | undefined, id: string): string {
  return hostId ? `${hostId}::${id}` : id;
}

function canWriteNotesOnHost(host: HostRuntime): boolean {
  if (!host.isRemote) return true;
  return host.capabilities.online && !host.node?.readOnlyFs;
}

function canAdminHost(host: HostRuntime): boolean {
  if (!host.isRemote) return true;
  return host.capabilities.online && host.node?.accessLevel === "admin";
}

function HostTargetSelect({
  hosts,
  value,
  onChange,
  disabled,
}: {
  hosts: readonly HostRuntime[];
  value: HostId;
  onChange: (hostId: HostId) => void;
  disabled?: boolean;
}) {
  const { t } = useTranslation();
  if (hosts.length <= 1) return null;
  return (
    <Field className="gap-1.5">
      <FieldLabel>{t("hub.devices.targetDevice")}</FieldLabel>
      <Select value={value} onValueChange={onChange} disabled={disabled}>
        <SelectTrigger className="w-full">
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          {hosts.map((host) => (
            <SelectItem
              key={host.id}
              value={host.id}
              disabled={host.isRemote && !host.capabilities.online}
            >
              <span className="flex items-center gap-1.5">
                <HostIcon host={host} className="size-3.5 shrink-0" />
                <span className="truncate">{hostDisplayName(host, t)}</span>
              </span>
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
    </Field>
  );
}

function ActiveNoteHostPane({
  host,
  visible,
  noteId,
  agents,
  chats,
  executions,
  workflows,
  issuesById,
  toolbarExtra,
  search,
  searchStep,
  reveal,
  onRevealed,
  onOpenNote,
  onOpenPromotedIssue,
  onOpenChat,
  onOpenConversation,
  onOpenRun,
  onCreateNote,
}: {
  host: HostRuntime;
  visible: boolean;
  noteId: string;
  agents: Agent[];
  chats: Chat[];
  executions: Map<string, TaskExecution>;
  workflows: Map<string, TaskWorkflow>;
  issuesById: Map<string, BoardTask>;
  toolbarExtra?: ReactNode;
  search: string;
  searchStep: number;
  reveal?: TaskReveal;
  onRevealed: () => void;
  onOpenNote: (noteId: string) => void;
  onOpenPromotedIssue: (
    issue: BoardTask,
    trigger?: HTMLButtonElement,
  ) => void;
  onOpenChat: (execution: TaskExecution, title: string) => void;
  onOpenConversation: (
    target: ConversationLinkAttrs,
    mode?: "keep" | "other",
  ) => void;
  onOpenRun: OpenRun;
  onCreateNote: (trigger: HTMLButtonElement) => void;
}) {
  const { t } = useTranslation();
  const online = !host.isRemote || host.capabilities.online;
  const readOnly = host.isRemote && Boolean(host.node?.readOnlyFs);

  setActiveNoteClient(host.client);
  useLayoutEffect(() => {
    setActiveNoteClient(host.client);
  }, [host.client]);

  const notes = useQuery({
    ...taskNotesQuery,
    enabled: visible && online,
  });
  const drafts = useTaskDraftSummaries();
  const resolvedId = resolveTaskNoteId(
    notes.data,
    noteId,
    drafts.has(noteId),
  );

  return (
    <>
      {!online && (
        <div className="task-note-readonly-banner">
          {hostDisplayName(host, t)} · {t("hub.device.status.offline")}
        </div>
      )}
      {online && readOnly && (
        <div className="task-note-readonly-banner">
          {hostDisplayName(host, t)} · {t("hub.devices.readOnly")}
        </div>
      )}
      <TaskNotePane
        onOpenNote={onOpenNote}
        onOpenPromotedIssue={onOpenPromotedIssue}
        onOpenConversation={onOpenConversation}
        id={resolvedId}
        notes={notes}
        visible={visible}
        agents={agents}
        chats={chats}
        executions={executions}
        workflows={workflows}
        issuesById={issuesById}
        toolbarExtra={toolbarExtra}
        search={search}
        searchStep={searchStep}
        reveal={reveal}
        onRevealed={onRevealed}
        onOpenChat={onOpenChat}
        onOpenRun={onOpenRun}
        empty={
          <div className="task-notes-empty">
            {online && !readOnly ? (
              <Button
                variant="outline"
                onClick={(event) => onCreateNote(event.currentTarget)}
              >
                <Plus data-icon="inline-start" />
                {t("tasks.newNote")}
              </Button>
            ) : (
              <p className="text-xs text-muted-foreground">
                {t(
                  !online
                    ? "hub.device.status.offline"
                    : "hub.devices.readOnly",
                )}
              </p>
            )}
          </div>
        }
      />
    </>
  );
}

function HostAiTriageDialogBridge({
  open,
  initialScope,
  candidates,
  agents,
  executions,
  allTasks,
  onOpenChange,
  onStarted,
}: {
  open: boolean;
  initialScope: AiTriageScope;
  candidates: TriageScopeCandidates;
  agents: Agent[];
  executions: Map<string, TaskExecution>;
  allTasks: BoardTask[];
  onOpenChange: (open: boolean) => void;
  onStarted: (snapshot: TaskTriageSnapshot) => void;
}) {
  const projectsQuery = useQuery({
    queryKey: ["projects"] as const,
    queryFn: ({ client, signal }) =>
      clientApi<Project[]>(client, "/projects", undefined, "GET", signal),
    enabled: open,
    staleTime: 60_000,
  });

  return (
    <TaskAiTriageDialog
      open={open}
      initialScope={initialScope}
      candidates={candidates}
      agents={agents}
      executions={executions}
      projects={projectsQuery.data}
      allTasks={allTasks}
      onOpenChange={onOpenChange}
      onStarted={onStarted}
    />
  );
}

export type TaskDestination = {
  hostId?: HostId;
  id: string;
  kind: "task" | "card" | "note";
};

export default function TasksPage({
  visible,
  revealTask,
  onLocated,
  onOpenChat,
  onOpenConversation,
  onOpenAutomation,
  onOpenRun,
  onComposeDraft,
  pendingWorksCount,
  onOpenUnifiedInbox,
}: {
  visible: boolean;
  revealTask?: TaskDestination;
  onLocated: () => void;
  onOpenChat: (
    hostId: HostId,
    execution: TaskExecution,
    title: string,
  ) => void;
  onOpenConversation: (
    hostId: HostId,
    target: ConversationLinkAttrs,
    mode?: "keep" | "other",
  ) => void;
  onOpenAutomation: (id: string, hostId?: HostId) => void;
  onOpenRun: (
    hostId: HostId,
    ...args: Parameters<OpenRun>
  ) => ReturnType<OpenRun>;
  onComposeDraft: (
    hostId: HostId,
    input: {
      agentId: string;
      mode: "topic";
      text: string;
    },
  ) => void;
  pendingWorksCount?: number;
  onOpenUnifiedInbox?: () => void;
}) {
  const { t } = useTranslation();
  const registry = useHostRegistry();
  const shellHost = useHost();
  const isHub = useMemo(
    () => !registry.hosts.some((h) => !h.isRemote),
    [registry.hosts],
  );
  const eligibleHosts = useMemo(
    () => registry.hosts.filter((host) => host.capabilities.works),
    [registry.hosts],
  );
  const hostScope = useHostScope(
    isHub ? "lever:hub:scope:works" : "lever:scope:works",
    eligibleHosts,
  );
  const activeHosts = hostScope.activeHosts;
  const showHostBadge =
    hostScope.hasMultipleHosts &&
    (activeHosts.length > 1 || Boolean(activeHosts[0]?.isRemote));

  const primaryActiveHost = useMemo(
    () =>
      activeHosts.find((h) => !h.isRemote) ??
      activeHosts.find((h) => h.capabilities.online) ??
      activeHosts[0] ??
      eligibleHosts[0] ??
      shellHost,
    [activeHosts, eligibleHosts, shellHost],
  );

  const [nowMs, setNowMs] = useState(() => Date.now());
  useEffect(() => {
    if (!visible) return;
    setNowMs(Date.now());
    const timer = window.setInterval(() => setNowMs(Date.now()), 30_000);
    return () => window.clearInterval(timer);
  }, [visible]);

  const { store: worksStore, dataByHost } =
    useMultiHostWorksStore(eligibleHosts);

  const [sidebar, setSidebar] = useState(() => innerWidth >= 760);
  const [section, setSection] = useState<PageSection>("note");
  const [inboxFilterRequest, setInboxFilterRequest] = useState<{
    reason: InboxReason | "all";
    key: number;
  }>();
  const showInbox = section === "inbox";
  const showBoard = section === "board";
  const showSources = section === "sources";
  const [boardTask, setBoardTask] = useState<TaskTarget>();
  const [assignment, setAssignment] = useState<{
    task: TaskDispatchTarget & { localNote?: string; sourceName?: string };
    initialAgentId?: string;
  }>();
  const [globalDefaultsOpen, setGlobalDefaultsOpen] = useState(false);
  const [triageSheetHostId, setTriageSheetHostId] = useState<HostId | null>(
    null,
  );
  const [triageDialog, setTriageDialog] = useState<{
    open: boolean;
    hostId?: HostId;
    initialScope: AiTriageScope;
    selected?: BoardTask[];
    unconfirmed?: BoardTask[];
    todo?: BoardTask[];
  }>({ open: false, initialScope: "unconfirmed" });
  const detailTrigger = useRef<HTMLButtonElement>(null);
  const taskDialogTrigger = useRef<HTMLButtonElement>(null);
  const visibleBoardTasksRef = useRef<BoardTask[]>([]);

  const dispatch = useTaskDispatch();
  const drafts = useTaskDrafts();

  const [viewRef, setViewRef] = useState<ScopedRef>();
  const [activePreset, setActivePreset] = useState(false);
  const [boardEdits, setBoardEdits] = useState<{
    view: BoardView;
    revision: number;
  }>();
  const [viewDialog, setViewDialog] = useState<ViewDialog>();
  const [deletingView, setDeletingView] = useState<{
    host: HostRuntime;
    view: TaskView;
  }>();

  const [selectedNote, setSelectedNote] = useState<{
    hostId: HostId;
    noteId: string;
  }>(() =>
    decodeScopedNote(
      localStorage.getItem(selectedTaskNoteKey) ?? "",
      primaryActiveHost.id || LOCAL_HOST_ID,
    ),
  );
  const [creating, setCreating] = useState<
    | { kind: "note"; hostId: HostId }
    | { kind: "sources"; hostId: HostId }
    | undefined
  >();
  const [createBoardHostId, setCreateBoardHostId] = useState<HostId>(
    primaryActiveHost.id,
  );
  const createTrigger = useRef<HTMLButtonElement>(null);
  const [expanded, setExpanded] = useState({
    board: true,
    note: true,
    sources: true,
  });
  const [collapsedNoteHosts, setCollapsedNoteHosts] = useState<
    Record<string, boolean>
  >({});
  const setGroupOpen = useCallback((group: TaskSection, open: boolean) => {
    setExpanded((old) =>
      old[group] === open ? old : { ...old, [group]: open },
    );
  }, []);
  const [search, setSearch] = useState("");
  const [sourceRef, setSourceRef] = useState<ScopedRef>();
  const [searchStep, setSearchStep] = useState(0);
  const [reveal, setReveal] = useState<TaskReveal>();

  // Keep createBoardHostId pointed at an online active host.
  const onlineActiveHosts = useMemo(
    () => activeHosts.filter((h) => !h.isRemote || h.capabilities.online),
    [activeHosts],
  );
  const noteWritableHosts = useMemo(
    () => activeHosts.filter(canWriteNotesOnHost),
    [activeHosts],
  );
  const sourceAdminHosts = useMemo(
    () => activeHosts.filter(canAdminHost),
    [activeHosts],
  );

  useEffect(() => {
    if (
      onlineActiveHosts.length > 0 &&
      !onlineActiveHosts.some((h) => h.id === createBoardHostId)
    ) {
      setCreateBoardHostId(
        (onlineActiveHosts.find((h) => !h.isRemote) ?? onlineActiveHosts[0]).id,
      );
    }
  }, [onlineActiveHosts, createBoardHostId]);

  // Aggregate data across all active hosts.
  const aggregated = useMemo(() => {
    const tasks: BoardTask[] = [];
    const agents: Agent[] = [];
    const agentsByHost = new Map<HostId, Agent[]>();
    const requests: Request[] = [];
    const requestRunIds = new Set<string>();
    const agentMetricsList: AgentQueueMetrics[] = [];
    const agentMetricsMap = new Map<string, AgentQueueMetrics>();
    const executions = new Map<string, TaskExecution>();
    const workflows = new Map<string, TaskWorkflow>();
    const liveNotes: TaskNoteSummary[] = [];
    const sourceLabels = new Map<string, string>();
    const views: Array<{
      host: HostRuntime;
      hostName: string;
      view: TaskView;
    }> = [];
    const sources: Array<{
      host: HostRuntime;
      hostName: string;
      source: TaskSource;
    }> = [];
    let anyBoardLoading = false;
    let anyWorkflowLoaded = false;
    let anyWorkflowPending = false;
    let firstBoardFailed: { error: unknown; refetch: () => unknown } | undefined;
    let firstActivityError:
      | { error: unknown; refetch: () => Promise<unknown> }
      | undefined;

    for (const host of activeHosts) {
      const data = dataByHost.get(host.id);
      if (!data) {
        if (!host.isRemote || host.capabilities.online) {
          anyBoardLoading = true;
          anyWorkflowPending = true;
        }
        continue;
      }
      tasks.push(...data.tasks);
      agents.push(...data.agents);
      agentsByHost.set(host.id, data.agents);
      requests.push(...data.requests);
      for (const runId of data.requestRunIds) requestRunIds.add(runId);
      agentMetricsList.push(...data.agentMetricsList);
      for (const metric of data.agentMetricsList) {
        agentMetricsMap.set(
          scopedTaskKey(host.id, metric.agent.id),
          metric,
        );
        if (!agentMetricsMap.has(metric.agent.id)) {
          agentMetricsMap.set(metric.agent.id, metric);
        }
      }
      for (const [id, exec] of data.executions) {
        executions.set(scopedTaskKey(host.id, id), exec);
        if (!executions.has(id)) executions.set(id, exec);
      }
      for (const [id, wf] of data.workflows) {
        workflows.set(scopedTaskKey(host.id, id), wf);
        if (!workflows.has(id)) workflows.set(id, wf);
      }
      liveNotes.push(...data.liveNotes);
      for (const [k, v] of data.sourceLabels) {
        if (!sourceLabels.has(k)) sourceLabels.set(k, v);
      }
      for (const view of data.views) {
        views.push({ host, hostName: data.hostName, view });
      }
      for (const source of data.sources) {
        sources.push({ host, hostName: data.hostName, source });
      }
      if (data.boardLoading) anyBoardLoading = true;
      if (data.workflowPending) anyWorkflowPending = true;
      else anyWorkflowLoaded = true;
      if (!firstBoardFailed && data.boardFailed) {
        firstBoardFailed = data.boardFailed;
      }
      if (!firstActivityError && (data.runError || data.workflowError)) {
        firstActivityError = {
          error: data.runError ?? data.workflowError,
          refetch: data.runError ? data.refetchRuns : data.refetchWorkflow,
        };
      }
    }

    const primaryData = dataByHost.get(primaryActiveHost.id);
    const reminderSettings =
      primaryData?.reminderSettings ?? defaultReminderSettings;

    return {
      tasks,
      agents,
      agentsByHost,
      requests,
      requestRunIds,
      agentMetricsList,
      agentMetricsMap,
      executions,
      workflows,
      liveNotes,
      sourceLabels,
      views,
      sources,
      reminderSettings,
      boardLoading: anyBoardLoading && tasks.length === 0,
      workflowPending: anyWorkflowPending && !anyWorkflowLoaded,
      boardFailed: firstBoardFailed,
      activityError: firstActivityError,
    };
  }, [activeHosts, dataByHost, primaryActiveHost.id]);

  // Selected saved view entry (if any).
  const selectedViewEntry = useMemo(
    () =>
      viewRef
        ? aggregated.views.find(
            (item) =>
              item.host.id === viewRef.hostId && item.view.id === viewRef.id,
          )
        : undefined,
    [aggregated.views, viewRef],
  );
  useEffect(() => {
    if (!viewRef) return;
    const hostData = dataByHost.get(viewRef.hostId);
    if (hostData && !selectedViewEntry && hostData.viewsSuccess) {
      setViewRef(undefined);
      setBoardEdits(undefined);
    }
  }, [viewRef, dataByHost, selectedViewEntry]);

  const savedBoard = activePreset
    ? defaultBoard
    : (selectedViewEntry?.view ?? defaultBoard);
  const boardView = boardEdits?.view ?? savedBoard;
  const boardViewKey = boardViewStorageKey({
    activePreset,
    viewId: selectedViewEntry
      ? `${selectedViewEntry.host.id}:${selectedViewEntry.view.id}`
      : undefined,
  });

  // When a saved view is selected, scope board to its owning host so saved filters match accurately.
  const boardViewHostData = selectedViewEntry
    ? dataByHost.get(selectedViewEntry.host.id)
    : undefined;
  const effectiveBoardHost = selectedViewEntry?.host ?? primaryActiveHost;
  const boardTasks = boardViewHostData?.tasks ?? aggregated.tasks;
  const boardAgents = boardViewHostData?.agents ?? aggregated.agents;
  const boardRequests = boardViewHostData?.requests ?? aggregated.requests;
  const boardExecutions =
    boardViewHostData?.executions ?? aggregated.executions;
  const boardWorkflows = boardViewHostData?.workflows ?? aggregated.workflows;
  const boardLiveNotes = boardViewHostData?.liveNotes ?? aggregated.liveNotes;
  const boardSourceLabels =
    boardViewHostData?.sourceLabels ?? aggregated.sourceLabels;
  const boardAgentMetricsList =
    boardViewHostData?.agentMetricsList ?? aggregated.agentMetricsList;
  const boardAgentMetricsMap =
    boardViewHostData?.agentMetricsMap ?? aggregated.agentMetricsMap;
  const boardReminderSettings =
    boardViewHostData?.reminderSettings ?? aggregated.reminderSettings;
  const boardLoading = boardViewHostData
    ? boardViewHostData.boardLoading
    : aggregated.boardLoading;
  const boardFailed = boardViewHostData
    ? boardViewHostData.boardFailed
    : aggregated.boardFailed;
  const boardShowHostBadge = !selectedViewEntry && showHostBadge;

  // Selected source entry (if any).
  const selectedSourceEntry = useMemo(
    () =>
      sourceRef
        ? aggregated.sources.find(
            (item) =>
              item.host.id === sourceRef.hostId &&
              item.source.id === sourceRef.id,
          )
        : undefined,
    [aggregated.sources, sourceRef],
  );
  const sourceSearch = search.trim().toLocaleLowerCase();
  const matchesSource = (entry: { source: TaskSource; hostName: string }) =>
    entry.source.name.toLocaleLowerCase().includes(sourceSearch) ||
    entry.hostName.toLocaleLowerCase().includes(sourceSearch);
  useEffect(() => {
    if (section !== "sources" || !sourceRef) return;
    const hostData = dataByHost.get(sourceRef.hostId);
    if (hostData && !selectedSourceEntry) {
      setSection("board");
      setSourceRef(undefined);
      setViewRef(undefined);
      setActivePreset(false);
      setBoardEdits(undefined);
      setGroupOpen("board", true);
    }
  }, [section, sourceRef, dataByHost, selectedSourceEntry, setGroupOpen]);

  // Active note host resolution.
  const activeNoteHost = useMemo(() => {
    const matched = activeHosts.find((h) => h.id === selectedNote.hostId);
    if (matched) return matched;
    const withNotes = activeHosts.find(
      (h) => (dataByHost.get(h.id)?.notes.length ?? 0) > 0,
    );
    return withNotes ?? primaryActiveHost;
  }, [activeHosts, dataByHost, primaryActiveHost, selectedNote.hostId]);
  const activeNoteHostData = dataByHost.get(activeNoteHost.id);
  const activeNoteId =
    activeNoteHost.id === selectedNote.hostId ? selectedNote.noteId : "";

  // Close boardTask drawer if deleted on its owning host.
  const boardTaskHost =
    (boardTask?.hostId && registry.getHost(boardTask.hostId)) ||
    effectiveBoardHost;
  const boardTaskHostData = dataByHost.get(boardTaskHost.id);
  const deletedBoardSource =
    (boardTask &&
      boardTaskHostData?.workflows.get(boardTask.id)?.disposition ===
        "deleted") ||
    (boardTask?.noteId &&
      boardTaskHostData?.notes.some(
        (item) => item.id === boardTask.noteId && item.state === "deleted",
      ));
  useEffect(() => {
    if (deletedBoardSource) {
      setBoardTask(undefined);
      detailTrigger.current = null;
    }
  }, [deletedBoardSource]);

  const inboxStats = useMemo(() => {
    let count = 0;
    let urgent = false;
    for (const task of aggregated.tasks) {
      const reason = taskInboxReason(task, aggregated.requestRunIds, nowMs);
      if (!reason) continue;
      count += 1;
      if (
        reason === "request" ||
        reason === "attention" ||
        reason === "deadline" ||
        reason === "snoozed"
      )
        urgent = true;
    }
    return { count, urgent };
  }, [aggregated.tasks, aggregated.requestRunIds, nowMs]);

  const consumingStats = useMemo(() => {
    let running = 0;
    let queued = 0;
    for (const task of aggregated.tasks) {
      if (task.status === "running" || task.status === "attention")
        running += 1;
      else if (task.status === "queued") queued += 1;
    }
    return { running, queued, total: running + queued };
  }, [aggregated.tasks]);

  // Resolve AI Triage host & snapshot.
  const activeTriageHost = useMemo(() => {
    if (triageSheetHostId) {
      const chosen = activeHosts.find((h) => h.id === triageSheetHostId);
      if (chosen && dataByHost.get(chosen.id)?.triageSnapshot) return chosen;
    }
    const withSnapshot = activeHosts.find(
      (h) => dataByHost.get(h.id)?.triageSnapshot != null,
    );
    return withSnapshot ?? primaryActiveHost;
  }, [activeHosts, dataByHost, primaryActiveHost, triageSheetHostId]);
  const activeTriageData = dataByHost.get(activeTriageHost.id);
  const activeTriageSnapshot = activeTriageData?.triageSnapshot ?? null;

  const triageDialogHost = useMemo(() => {
    const requestedHostId =
      triageDialog.hostId ??
      triageDialog.selected?.[0]?.hostId ??
      selectedViewEntry?.host.id;
    return (
      (requestedHostId && registry.getHost(requestedHostId)) ||
      onlineActiveHosts.find((h) => !h.isRemote) ||
      onlineActiveHosts[0] ||
      primaryActiveHost
    );
  }, [
    onlineActiveHosts,
    primaryActiveHost,
    registry,
    selectedViewEntry?.host.id,
    triageDialog.hostId,
    triageDialog.selected,
  ]);
  const triageDialogHostData = dataByHost.get(triageDialogHost.id);

  const defaultUnconfirmedCandidates = useMemo(
    () =>
      sortInboxTasks(
        triageDialogHostData?.tasks ?? [],
        triageDialogHostData?.requestRunIds ?? new Set<string>(),
        nowMs,
      ).filter((task) => task.status === "unconfirmed"),
    [
      nowMs,
      triageDialogHostData?.requestRunIds,
      triageDialogHostData?.tasks,
    ],
  );
  const defaultTodoCandidates = useMemo(
    () =>
      (triageDialogHostData?.tasks ?? [])
        .filter(
          (task) =>
            task.record !== "automation" &&
            (task.status === "todo" || task.status === "unconfirmed"),
        )
        .sort(compareTasksByDeadline),
    [triageDialogHostData?.tasks],
  );
  const triageCandidates = useMemo<TriageScopeCandidates>(
    () => ({
      selected: (triageDialog.selected ?? []).filter(
        (task) => !task.hostId || task.hostId === triageDialogHost.id,
      ),
      unconfirmed: triageDialog.unconfirmed
        ? triageDialog.unconfirmed.filter(
            (task) => !task.hostId || task.hostId === triageDialogHost.id,
          )
        : defaultUnconfirmedCandidates,
      todo: triageDialog.todo
        ? triageDialog.todo.filter(
            (task) => !task.hostId || task.hostId === triageDialogHost.id,
          )
        : defaultTodoCandidates,
    }),
    [
      defaultTodoCandidates,
      defaultUnconfirmedCandidates,
      triageDialog.selected,
      triageDialog.todo,
      triageDialog.unconfirmed,
      triageDialogHost.id,
    ],
  );

  const triageBanner =
    activeTriageSnapshot && !triageSheetHostId && activeTriageData ? (
      <HostProvider host={activeTriageHost}>
        <TaskAiTriageBanner
          snapshot={activeTriageSnapshot}
          tasks={activeTriageData.tasks}
          agents={activeTriageData.agents}
          onOpen={() => setTriageSheetHostId(activeTriageHost.id)}
          onClear={() => {
            void clearTaskTriage(activeTriageHost.client)
              .then(() => toast(t("tasks.aiTriage.toast.cleared")))
              .catch((error: Error) => toast.error(error.message));
          }}
        />
      </HostProvider>
    ) : undefined;

  useUnsavedTaskWarning();

  function openInbox(initialReason?: InboxReason | "all") {
    setBoardTask(undefined);
    detailTrigger.current = null;
    setActivePreset(false);
    if (initialReason) {
      setInboxFilterRequest((prev) => ({
        reason: initialReason,
        key: (prev?.key ?? 0) + 1,
      }));
    }
    setSection("inbox");
    setReveal(undefined);
    if (innerWidth < 760) setSidebar(false);
  }

  function openActiveBoard() {
    setBoardTask(undefined);
    detailTrigger.current = null;
    setViewRef(undefined);
    setActivePreset(true);
    setBoardEdits(undefined);
    setSection("board");
    setReveal(undefined);
    if (innerWidth < 760) setSidebar(false);
  }

  function openBoard(next?: ScopedRef) {
    setBoardTask(undefined);
    detailTrigger.current = null;
    const sameRef =
      next?.id === viewRef?.id && next?.hostId === viewRef?.hostId;
    if (!sameRef || showBoard || activePreset) {
      setViewRef(next);
      setActivePreset(false);
      setBoardEdits(undefined);
    }
    setGroupOpen("board", true);
    setSection("board");
    setReveal(undefined);
    if (innerWidth < 760) setSidebar(false);
  }

  const deleteView = useMutation({
    mutationFn: ({ host, view }: { host: HostRuntime; view: TaskView }) =>
      removeTaskView(view, host.client),
    onSuccess: (_, removed) => {
      deleteBoardDisplayMode(
        boardViewStorageKey({
          viewId: `${removed.host.id}:${removed.view.id}`,
        }),
      );
      setDeletingView(undefined);
    },
    onError: (_err, removed) => {
      void dataByHost.get(removed.host.id)?.refetchViews();
    },
  });
  const updateView = useMutation({
    mutationFn: ({ host, view }: { host: HostRuntime; view: TaskView }) =>
      saveTaskView(view, host.client),
    onSuccess: (saved, vars) => {
      setBoardEdits((edits) => {
        if (
          saved.id !== viewRef?.id ||
          vars.host.id !== viewRef?.hostId ||
          !edits
        )
          return edits;
        return sameBoard(edits.view, saved)
          ? undefined
          : { ...edits, revision: saved.revision };
      });
    },
    onError: (error, vars) => {
      if (error instanceof APIError && error.status === 409) {
        toast.error(t("tasks.viewConflict"));
        void dataByHost.get(vars.host.id)?.refetchViews();
      } else toast.error(error.message);
    },
  });

  const boardChanged = !sameBoard(boardView, savedBoard);
  const canSaveSelectedView = selectedViewEntry
    ? !selectedViewEntry.host.isRemote ||
      selectedViewEntry.host.capabilities.online
    : onlineActiveHosts.length > 0;
  const viewsLoadedForSave = selectedViewEntry
    ? Boolean(dataByHost.get(selectedViewEntry.host.id)?.viewsSuccess)
    : onlineActiveHosts.some((h) => dataByHost.get(h.id)?.viewsSuccess);
  const saveLabel =
    !activePreset &&
    canSaveSelectedView &&
    viewsLoadedForSave &&
    (!selectedViewEntry || boardChanged)
      ? t(selectedViewEntry ? "tasks.updateView" : "tasks.saveView")
      : undefined;

  const openNote = useCallback(
    (hostId: HostId, noteId: string, task?: TaskReveal) => {
      setBoardTask(undefined);
      detailTrigger.current = null;
      setActivePreset(false);
      setSection("note");
      setSelectedNote({ hostId, noteId });
      setGroupOpen("note", true);
      setSearchStep(0);
      setReveal(task);
      localStorage.setItem(
        selectedTaskNoteKey,
        encodeScopedNote(hostId, noteId),
      );
      if (innerWidth < 760) setSidebar(false);
    },
    [setGroupOpen],
  );

  const openBoardTask = useCallback(
    (target: TaskTarget, trigger?: HTMLButtonElement) => {
      detailTrigger.current = trigger ?? null;
      setGroupOpen("board", true);
      setSection("board");
      setReveal(undefined);
      setBoardTask(target);
      if (innerWidth <= 760) setSidebar(false);
    },
    [setGroupOpen],
  );

  useEffect(() => {
    if (!boardTask) return;
    const narrow = matchMedia("(max-width: 760px)");
    const onResize = () => {
      if (narrow.matches) setSidebar(false);
    };
    narrow.addEventListener("change", onResize);
    return () => narrow.removeEventListener("change", onResize);
  }, [boardTask]);

  const taskFocusTarget = (trigger: HTMLButtonElement | null) =>
    trigger?.isConnected && !trigger.closest("[hidden], [inert]")
      ? trigger
      : document.querySelector<HTMLButtonElement>(
          showBoard
            ? '.tasks-board [role="tab"][aria-selected="true"]'
            : "#task-sidebar [aria-current=page]",
        );
  function closeBoardTask(restoreFocus = true) {
    const trigger = detailTrigger.current;
    detailTrigger.current = null;
    setBoardTask(undefined);
    if (restoreFocus)
      requestAnimationFrame(() =>
        taskFocusTarget(trigger)?.focus({ preventScroll: true }),
      );
  }
  function openSource(hostId: HostId, id: string) {
    closeBoardTask(false);
    setActivePreset(false);
    setGroupOpen("sources", true);
    setSection("sources");
    setSourceRef({ hostId, id });
    setReveal(undefined);
    if (innerWidth <= 760) setSidebar(false);
  }
  function restoreCreateFocus(event: Event) {
    const trigger = createTrigger.current;
    createTrigger.current = null;
    if (trigger?.isConnected && !trigger.closest("[inert], [hidden]")) {
      event.preventDefault();
      trigger.focus({ preventScroll: true });
    }
  }
  const restoreTaskFocus = (event: Event) => {
    if (!visible) return;
    const target = taskFocusTarget(taskDialogTrigger.current);
    taskDialogTrigger.current = null;
    if (target) {
      event.preventDefault();
      target.focus({ preventScroll: true });
    }
  };

  useEffect(() => {
    if (!visible || !revealTask) return;
    const controller = new AbortController();
    const { id, kind, hostId } = revealTask;
    const targetHost =
      (hostId && registry.getHost(hostId)) ||
      (shellHost.capabilities.works ? shellHost : eligibleHosts[0]) ||
      shellHost;
    if (
      targetHost.capabilities.works &&
      !hostScope.isIncluded(targetHost.id)
    ) {
      hostScope.toggleHost(targetHost.id);
    }
    const location =
      kind === "note"
        ? targetHost.client
            .fetchQuery({ ...taskNoteQuery(id), staleTime: 0 })
            .then((): TaskLocation => ({ record: "note", noteId: id }))
        : targetHost.api<TaskLocation>(
            "/tasks/locate/" + encodeURIComponent(id),
            undefined,
            "GET",
            controller.signal,
          );
    void location.then(
      (value) => {
        if (controller.signal.aborted) return;
        if (kind === "note") openNote(targetHost.id, id);
        else if (kind === "task" && value.noteId)
          openNote(targetHost.id, value.noteId, { id, detail: false });
        else openBoardTask({ hostId: targetHost.id, id, ...value });
        onLocated();
      },
      (error) => {
        if (controller.signal.aborted) return;
        if (error instanceof APIError && error.status === 404)
          toast.info(t("tasks.sourceRemoved"));
        else toast.error(String(error));
        onLocated();
      },
    );
    return () => controller.abort();
  }, [
    visible,
    revealTask,
    registry,
    shellHost,
    eligibleHosts,
    hostScope,
    openNote,
    openBoardTask,
    onLocated,
    t,
  ]);

  const onRevealed = useCallback(() => setReveal(undefined), []);

  const boardTaskIndex = boardTask
    ? visibleBoardTasksRef.current.findIndex(
        (item) =>
          item.id === boardTask.id &&
          (!boardTask.hostId ||
            !item.hostId ||
            item.hostId === boardTask.hostId),
      )
    : -1;
  const stepBoardTask = (delta: number) => {
    const list = visibleBoardTasksRef.current;
    const next = list[boardTaskIndex + delta];
    if (next) {
      setBoardTask({
        hostId: next.hostId,
        id: next.id,
        record: next.record,
        noteId: next.noteId,
      });
    }
  };

  const openDispatchModal = useCallback<OpenDispatchModalFn>(
    (task, initialAgentId, trigger) => {
      if (trigger instanceof HTMLButtonElement) {
        taskDialogTrigger.current = trigger;
      }
      setAssignment({ task, initialAgentId });
    },
    [],
  );
  const openGlobalDefaults = useCallback(() => setGlobalDefaultsOpen(true), []);
  const globalDispatchTrigger = (
    <TaskGlobalDispatchTrigger onClick={openGlobalDefaults} />
  );

  // Resolve assignment host for TaskDispatchPanel.
  const assignHost =
    (assignment?.task.hostId && registry.getHost(assignment.task.hostId)) ||
    effectiveBoardHost;
  const assignHostData = dataByHost.get(assignHost.id);

  // Resolve host for TaskQuickCreate.
  const quickCreateHost = selectedViewEntry
    ? selectedViewEntry.host
    : registry.getHost(createBoardHostId) ??
      onlineActiveHosts[0] ??
      primaryActiveHost;
  const quickCreateAgents = dataByHost.get(quickCreateHost.id)?.agents ?? [];
  const quickCreateTargetHosts = selectedViewEntry
    ? [selectedViewEntry.host]
    : onlineActiveHosts;

  const noEligibleHosts = eligibleHosts.length === 0;
  const noActiveHosts = !noEligibleHosts && activeHosts.length === 0;

  return (
    <div
      className="workspace-frame tasks-frame"
      hidden={!visible}
      inert={!visible}
    >
      <MultiHostWorksBridges
        hosts={eligibleHosts}
        store={worksStore}
        visible={visible}
        nowMs={nowMs}
      />
      <PendingDispatchProvider
        visible={visible}
        agents={aggregated.agents}
        openDispatchModal={openDispatchModal}
        openGlobalDefaults={openGlobalDefaults}
      >
        <SecondarySidebar
          id="task-sidebar"
          open={sidebar}
          onOpenChange={setSidebar}
          label={t(sidebar ? "nav.hideMenu" : "nav.showMenu")}
        >
          <header className="sidebar-heading">
            <h1>{t("nav.tasks")}</h1>
            <HostScopeFilterControl scope={hostScope} />
          </header>
          <form
            role="search"
            className="task-sidebar-search"
            onSubmit={(event) => {
              event.preventDefault();
              if (section === "note") setSearchStep((step) => step + 1);
            }}
          >
            <InputGroup className="sidebar-search-control">
              <InputGroupAddon>
                <Search aria-hidden="true" />
              </InputGroupAddon>
              <InputGroupInput
                type="search"
                aria-label={t("tasks.search")}
                placeholder={t("tasks.search")}
                value={search}
                onChange={(event) => {
                  setSearch(event.target.value);
                  setSearchStep(0);
                }}
              />
            </InputGroup>
          </form>
          <nav className="task-sidebar-nav" aria-label={t("nav.tasks")}>
            <div className="task-sidebar-focus">
              <div className="task-sidebar-section-label">
                {t("tasks.focus")}
              </div>
              <Button
                variant="ghost"
                className="sidebar-nav-item task-focus-item"
                aria-current={showBoard && activePreset ? "page" : undefined}
                onClick={openActiveBoard}
              >
                <span
                  className="task-dot task-focus-dot"
                  data-status={
                    consumingStats.running > 0 ? "running" : "queued"
                  }
                  aria-hidden="true"
                />
                <span className="truncate">{t("tasks.focus.active")}</span>
                {consumingStats.total > 0 && (
                  <span
                    className="task-focus-badge tabular-nums"
                    data-tone="running"
                  >
                    {consumingStats.running > 0 && consumingStats.queued > 0
                      ? `${consumingStats.running}+${consumingStats.queued}`
                      : consumingStats.total}
                  </span>
                )}
              </Button>
              {onOpenUnifiedInbox && (pendingWorksCount ?? inboxStats.count) > 0 && (
                <Button
                  variant="ghost"
                  className="sidebar-nav-item task-focus-item"
                  onClick={onOpenUnifiedInbox}
                >
                  <Inbox data-icon="inline-start" />
                  <span className="truncate">
                    {t("tasks.openUnifiedPending")}
                  </span>
                  <span
                    className="task-focus-badge tabular-nums"
                    data-tone="attention"
                  >
                    {pendingWorksCount ?? inboxStats.count}
                  </span>
                </Button>
              )}
            </div>
            <TaskSidebarGroups
              expanded={expanded}
              onOpenChange={setGroupOpen}
              onCreate={(group, trigger) => {
                createTrigger.current = trigger;
                if (group === "board") {
                  const target =
                    onlineActiveHosts.find((h) => !h.isRemote) ??
                    onlineActiveHosts[0];
                  if (!target) {
                    toast.error(t("hub.device.status.offline"));
                    return;
                  }
                  setViewDialog({
                    mode: "new",
                    from: defaultBoard,
                    hostId: target.id,
                  });
                } else if (group === "note") {
                  const target =
                    noteWritableHosts.find((h) => h.id === activeNoteHost.id) ??
                    noteWritableHosts.find((h) => !h.isRemote) ??
                    noteWritableHosts[0];
                  if (!target) {
                    toast.error(t("hub.devices.readOnly"));
                    return;
                  }
                  setCreating({ kind: "note", hostId: target.id });
                } else {
                  const target =
                    sourceAdminHosts.find((h) => !h.isRemote) ??
                    sourceAdminHosts[0];
                  if (!target) {
                    toast.error(t("hub.devices.readOnly"));
                    return;
                  }
                  setCreating({ kind: "sources", hostId: target.id });
                }
              }}
            >
              {{
                board: (
                  <>
                    <ul
                      className="task-nav-children"
                      aria-label={t("tasks.board")}
                    >
                      <li>
                        <Button
                          variant="ghost"
                          className="sidebar-nav-item task-nav-child"
                          aria-current={
                            showBoard && !selectedViewEntry && !activePreset
                              ? "page"
                              : undefined
                          }
                          onClick={() => openBoard()}
                        >
                          <SquareKanban
                            className="task-nav-child-icon"
                            aria-hidden="true"
                          />
                          {t("tasks.allView")}
                        </Button>
                      </li>
                      <TaskSidebarItems
                        scope="views"
                        items={aggregated.views.map((item) => ({
                          ...item,
                          id: `${item.host.id}::${item.view.id}`,
                        }))}
                      >
                        {(item, drag) => {
                          const canMutateView =
                            !item.host.isRemote ||
                            item.host.capabilities.online;
                          return (
                            <div className="task-saved-view-row">
                              <Button
                                {...drag}
                                variant="ghost"
                                className="sidebar-nav-item task-nav-child"
                                aria-current={
                                  showBoard &&
                                  selectedViewEntry?.host.id === item.host.id &&
                                  selectedViewEntry?.view.id === item.view.id
                                    ? "page"
                                    : undefined
                                }
                                title={
                                  showHostBadge
                                    ? `${item.view.name} · ${item.hostName}`
                                    : item.view.name
                                }
                                onClick={() =>
                                  openBoard({
                                    hostId: item.host.id,
                                    id: item.view.id,
                                  })
                                }
                              >
                                <SquareKanban
                                  className="task-nav-child-icon"
                                  aria-hidden="true"
                                />
                                <span className="truncate">
                                  {item.view.name}
                                </span>
                                {showHostBadge && (
                                  <span className="ml-auto shrink-0 text-[10px] text-muted-foreground">
                                    {item.hostName}
                                  </span>
                                )}
                              </Button>
                              {canMutateView && (
                                <DropdownMenu>
                                  <DropdownMenuTrigger asChild>
                                    <Button
                                      variant="ghost"
                                      size="icon-xs"
                                      disabled={updateView.isPending}
                                      className="task-saved-view-menu"
                                      aria-label={t("tasks.viewActions", {
                                        name: item.view.name,
                                      })}
                                    >
                                      <Ellipsis />
                                    </Button>
                                  </DropdownMenuTrigger>
                                  <DropdownMenuContent
                                    align="end"
                                    className="w-36"
                                  >
                                    <DropdownMenuItem
                                      onSelect={() =>
                                        setViewDialog({
                                          mode: "rename",
                                          view: item.view,
                                          host: item.host,
                                        })
                                      }
                                    >
                                      {t("tasks.renameView")}
                                    </DropdownMenuItem>
                                    <DropdownMenuItem
                                      variant="destructive"
                                      onSelect={() => {
                                        deleteView.reset();
                                        setDeletingView({
                                          host: item.host,
                                          view: item.view,
                                        });
                                      }}
                                    >
                                      {t("tasks.deleteView")}
                                    </DropdownMenuItem>
                                  </DropdownMenuContent>
                                </DropdownMenu>
                              )}
                            </div>
                          );
                        }}
                      </TaskSidebarItems>
                    </ul>
                    {activeHosts.map((h) => {
                      const err = dataByHost.get(h.id)?.viewsError;
                      if (!err) return null;
                      return (
                        <ErrorNotice
                          key={h.id}
                          error={err}
                          retry={() => void dataByHost.get(h.id)?.refetchViews()}
                        />
                      );
                    })}
                  </>
                ),
                note:
                  activeHosts.length > 1 ? (
                    <div className="task-note-device-groups">
                      {activeHosts.map((host) => {
                        const hostData = dataByHost.get(host.id);
                        const hostLabel = hostDisplayName(host, t);
                        const collapsed = Boolean(collapsedNoteHosts[host.id]);
                        const online =
                          !host.isRemote || host.capabilities.online;
                        const readOnly =
                          host.isRemote && Boolean(host.node?.readOnlyFs);
                        const canCreateHere = online && !readOnly;
                        const noteList = hostData?.notes ?? [];
                        return (
                          <div
                            key={host.id}
                            className="task-note-device-group"
                          >
                            <div className="task-note-device-header">
                              <button
                                type="button"
                                className="task-note-device-toggle"
                                aria-expanded={!collapsed}
                                onClick={() =>
                                  setCollapsedNoteHosts((prev) => ({
                                    ...prev,
                                    [host.id]: !prev[host.id],
                                  }))
                                }
                              >
                                {collapsed ? (
                                  <ChevronRight className="size-3 shrink-0" />
                                ) : (
                                  <ChevronDown className="size-3 shrink-0" />
                                )}
                                <HostIcon
                                  host={host}
                                  className="size-3 shrink-0"
                                />
                                <span className="truncate">{hostLabel}</span>
                                {!online && (
                                  <span className="shrink-0 text-[10px] opacity-75">
                                    · {t("hub.device.status.offline")}
                                  </span>
                                )}
                                {online && readOnly && (
                                  <span className="shrink-0 text-[10px] opacity-75">
                                    · {t("hub.devices.readOnly")}
                                  </span>
                                )}
                              </button>
                              {canCreateHere && (
                                <Button
                                  type="button"
                                  variant="ghost"
                                  size="icon-xs"
                                  className="task-nav-add"
                                  aria-label={`${t("tasks.newNote")} (${hostLabel})`}
                                  title={`${t("tasks.newNote")} (${hostLabel})`}
                                  onClick={(event) => {
                                    createTrigger.current = event.currentTarget;
                                    setCreating({
                                      kind: "note",
                                      hostId: host.id,
                                    });
                                  }}
                                >
                                  <Plus className="size-3" />
                                </Button>
                              )}
                            </div>
                            {!collapsed && (
                              <HostProvider host={host}>
                                <TaskNoteList
                                  scopeKey={host.id}
                                  notes={noteList}
                                  readOnly={!canCreateHere}
                                  currentId={
                                    section === "note" &&
                                    activeNoteHost.id === host.id
                                      ? activeNoteId
                                      : undefined
                                  }
                                  onOpen={(noteId) => openNote(host.id, noteId)}
                                />
                              </HostProvider>
                            )}
                          </div>
                        );
                      })}
                    </div>
                  ) : activeHosts.length === 1 ? (
                    <HostProvider host={activeHosts[0]}>
                      <TaskNoteList
                        scopeKey={activeHosts[0].id}
                        notes={dataByHost.get(activeHosts[0].id)?.notes ?? []}
                        readOnly={!canWriteNotesOnHost(activeHosts[0])}
                        currentId={
                          section === "note" ? activeNoteId : undefined
                        }
                        onOpen={(noteId) =>
                          openNote(activeHosts[0].id, noteId)
                        }
                      />
                    </HostProvider>
                  ) : null,
                sources: (
                  <>
                    {!!aggregated.sources.length && (
                      <ul
                        className="task-nav-children"
                        aria-label={t("tasks.sources")}
                      >
                        <TaskSidebarItems
                          scope="sources"
                          items={aggregated.sources.map((item) => ({
                            ...item,
                            id: `${item.host.id}::${item.source.id}`,
                          }))}
                          matches={matchesSource}
                        >
                          {(item, drag) => (
                            <Button
                              {...drag}
                              variant="ghost"
                              className="sidebar-nav-item task-nav-child"
                              aria-current={
                                showSources &&
                                selectedSourceEntry?.host.id === item.host.id &&
                                selectedSourceEntry?.source.id ===
                                  item.source.id
                                  ? "page"
                                  : undefined
                              }
                              title={
                                showHostBadge
                                  ? `${item.source.name} · ${item.hostName}`
                                  : item.source.name
                              }
                              onClick={() =>
                                openSource(item.host.id, item.source.id)
                              }
                            >
                              <TaskSourceIcon
                                pluginId={item.source.pluginId}
                                contributionId={item.source.contributionId}
                                size={14}
                                className="task-nav-child-icon"
                              />
                              <span className="truncate">
                                {item.source.name}
                              </span>
                              {showHostBadge && (
                                <span className="ml-auto shrink-0 text-[10px] text-muted-foreground">
                                  {item.hostName}
                                </span>
                              )}
                            </Button>
                          )}
                        </TaskSidebarItems>
                      </ul>
                    )}
                    {activeHosts.map((h) => {
                      const err = dataByHost.get(h.id)?.sourcesError;
                      if (!err) return null;
                      return (
                        <ErrorNotice
                          key={h.id}
                          error={err}
                          retry={() =>
                            void dataByHost.get(h.id)?.refetchSources()
                          }
                        />
                      );
                    })}
                  </>
                ),
              }}
            </TaskSidebarGroups>
          </nav>
        </SecondarySidebar>

        <main className="tasks-content">
          {noEligibleHosts ? (
            <div className="flex flex-1 items-center justify-center p-6">
              <Empty>
                <EmptyHeader>
                  <EmptyTitle>{t("nav.tasks")}</EmptyTitle>
                  <EmptyDescription>
                    {t("hub.devices.noWorksAccess")}
                  </EmptyDescription>
                </EmptyHeader>
              </Empty>
            </div>
          ) : noActiveHosts ? (
            <div className="flex flex-1 items-center justify-center p-6">
              <Empty>
                <EmptyHeader>
                  <EmptyTitle>{t("agents.noDevicesSelected")}</EmptyTitle>
                  <EmptyDescription>
                    {t("agents.noDevicesSelectedHint")}
                  </EmptyDescription>
                </EmptyHeader>
                <Button
                  variant="outline"
                  size="sm"
                  onClick={hostScope.selectAll}
                >
                  {t("agents.showAllDevices")}
                </Button>
              </Empty>
            </div>
          ) : showSources ? (
            selectedSourceEntry ? (
              <HostProvider host={selectedSourceEntry.host}>
                <TaskSourceDetail
                  key={`${selectedSourceEntry.host.id}::${selectedSourceEntry.source.id}`}
                  source={selectedSourceEntry.source}
                  agents={
                    dataByHost.get(selectedSourceEntry.host.id)?.agents ?? []
                  }
                  visible={visible}
                  showHostBadge={showHostBadge}
                />
              </HostProvider>
            ) : (
              <Loading />
            )
          ) : showInbox ? (
            aggregated.workflowPending ? (
              <Loading />
            ) : (
              <TaskInbox
                active={visible && showInbox}
                tasks={aggregated.tasks}
                agents={aggregated.agents}
                executions={aggregated.executions}
                workflows={aggregated.workflows}
                requests={aggregated.requests}
                requestRunIds={aggregated.requestRunIds}
                agentMetrics={aggregated.agentMetricsMap}
                reminderSettings={aggregated.reminderSettings}
                showHostBadge={showHostBadge}
                hostDataById={dataByHost}
                nowMs={nowMs}
                search={search}
                initialFilter={inboxFilterRequest}
                triageBanner={triageBanner}
                toolbarExtra={globalDispatchTrigger}
                onAiTriage={({ scope, selected, unconfirmed }) =>
                  setTriageDialog({
                    open: true,
                    hostId:
                      selected?.[0]?.hostId ??
                      unconfirmed[0]?.hostId ??
                      primaryActiveHost.id,
                    initialScope: scope,
                    selected,
                    unconfirmed,
                  })
                }
                onLocate={(hostId, noteId, taskId) =>
                  openNote(hostId, noteId, { id: taskId, detail: false })
                }
                onOpenChat={onOpenChat}
                onOpenRun={onOpenRun}
                onOpenAutomation={onOpenAutomation}
                onOpenOrigin={(hostId, item) => {
                  if (!item.origin || !item.createdByAgentId) return;
                  onOpenRun(
                    hostId,
                    { ...item.origin, agentId: item.createdByAgentId },
                    item.title,
                  );
                }}
              />
            )
          ) : showBoard && aggregated.workflowPending ? (
            <Loading />
          ) : showBoard ? (
            <HostProvider host={effectiveBoardHost}>
              <TaskBoard
                viewKey={boardViewKey}
                name={
                  activePreset
                    ? t("tasks.focus.active")
                    : (selectedViewEntry?.view.name ?? t("tasks.allView"))
                }
                consumingOnly={activePreset}
                tasks={boardTasks}
                drafts={drafts}
                sourceLabels={boardSourceLabels}
                reminderSettings={boardReminderSettings}
                loading={boardLoading}
                failed={boardFailed}
                notes={boardLiveNotes}
                agents={boardAgents}
                executions={boardExecutions}
                workflows={boardWorkflows}
                requests={boardRequests}
                agentMetricsList={boardAgentMetricsList}
                agentMetricsMap={boardAgentMetricsMap}
                view={boardView}
                search={search}
                selectedTaskId={boardTask?.id}
                selectedTaskHostId={boardTask?.hostId}
                showHostBadge={boardShowHostBadge}
                createTargetHosts={quickCreateTargetHosts}
                createHostId={quickCreateHost.id}
                onCreateHostChange={setCreateBoardHostId}
                createHostAgents={quickCreateAgents}
                agentsByHost={aggregated.agentsByHost}
                visibleTasksRef={visibleBoardTasksRef}
                detail={
                  visible &&
                  boardTask && (
                    <HostProvider host={boardTaskHost}>
                      <BoardTaskDetail
                        key={scopedTaskKey(boardTaskHost.id, boardTask.id)}
                        target={boardTask}
                        showHostBadge={showHostBadge}
                        agents={boardTaskHostData?.agents ?? boardAgents}
                        execution={
                          boardTaskHostData?.executions.get(boardTask.id) ??
                          boardExecutions.get(boardTask.id)
                        }
                        workflow={
                          boardTaskHostData?.workflows.get(boardTask.id) ??
                          boardWorkflows.get(boardTask.id)
                        }
                        requests={boardTaskHostData?.requests ?? boardRequests}
                        agentMetrics={
                          boardTaskHostData?.agentMetricsMap ??
                          boardAgentMetricsMap
                        }
                        reminderSettings={
                          boardTaskHostData?.reminderSettings ??
                          boardReminderSettings
                        }
                        onClose={() => closeBoardTask()}
                        onPrev={
                          boardTaskIndex > 0
                            ? () => stepBoardTask(-1)
                            : undefined
                        }
                        onNext={
                          boardTaskIndex >= 0 &&
                          boardTaskIndex <
                            visibleBoardTasksRef.current.length - 1
                            ? () => stepBoardTask(1)
                            : undefined
                        }
                        onLocate={(noteId, taskId) =>
                          openNote(boardTaskHost.id, noteId, {
                            id: taskId,
                            detail: false,
                          })
                        }
                        onOpenChat={(execution, title) => {
                          closeBoardTask(false);
                          onOpenChat(boardTaskHost.id, execution, title);
                        }}
                        onOpenRun={(run, title, opts) => {
                          closeBoardTask(false);
                          onOpenRun(boardTaskHost.id, run, title, opts);
                        }}
                        onOpenAutomation={(id) => {
                          closeBoardTask(false);
                          onOpenAutomation(id, boardTaskHost.id);
                        }}
                        onOpenOrigin={(item) => {
                          if (!item.origin || !item.createdByAgentId) return;
                          closeBoardTask(false);
                          onOpenRun(
                            boardTaskHost.id,
                            { ...item.origin, agentId: item.createdByAgentId },
                            item.title,
                          );
                        }}
                      />
                    </HostProvider>
                  )
                }
                saveLabel={saveLabel}
                saving={updateView.isPending}
                onViewChange={(view) =>
                  setBoardEdits({
                    view,
                    revision:
                      boardEdits?.revision ??
                      selectedViewEntry?.view.revision ??
                      0,
                  })
                }
                onSaveAs={
                  selectedViewEntry && !updateView.isPending
                    ? () =>
                        setViewDialog({
                          mode: "saveAs",
                          from: boardView,
                          hostId: selectedViewEntry.host.id,
                        })
                    : undefined
                }
                onSave={() => {
                  if (selectedViewEntry) {
                    updateView.mutate({
                      host: selectedViewEntry.host,
                      view: {
                        ...selectedViewEntry.view,
                        group: boardView.group,
                        filters: boardView.filters,
                        quickFilter: boardView.quickFilter,
                        revision:
                          boardEdits?.revision ??
                          selectedViewEntry.view.revision,
                      },
                    });
                  } else {
                    const targetHost =
                      onlineActiveHosts.find((h) => !h.isRemote) ??
                      onlineActiveHosts[0];
                    if (targetHost) {
                      setViewDialog({
                        mode: "saveAs",
                        from: boardView,
                        hostId: targetHost.id,
                      });
                    }
                  }
                }}
                onOpen={openBoardTask}
                onAssign={(task, trigger) => {
                  taskDialogTrigger.current = trigger;
                  setAssignment({ task });
                }}
                onOpenTriage={() =>
                  onOpenUnifiedInbox
                    ? onOpenUnifiedInbox()
                    : openInbox("unconfirmed")
                }
                triageBanner={!activePreset ? triageBanner : undefined}
                toolbarExtra={!activePreset ? globalDispatchTrigger : undefined}
                onAiTriage={
                  !activePreset
                    ? ({ scope, selected, todo }) =>
                        setTriageDialog({
                          open: true,
                          hostId:
                            selected?.[0]?.hostId ??
                            selectedViewEntry?.host.id ??
                            todo[0]?.hostId ??
                            primaryActiveHost.id,
                          initialScope: scope,
                          selected,
                          todo,
                        })
                    : undefined
                }
              />
            </HostProvider>
          ) : (
            <HostProvider host={activeNoteHost}>
              <ActiveNoteHostPane
                key={activeNoteHost.id}
                host={activeNoteHost}
                visible={visible}
                noteId={activeNoteId}
                agents={activeNoteHostData?.agents ?? []}
                chats={activeNoteHostData?.chats ?? []}
                executions={
                  activeNoteHostData?.executions ?? new Map<string, TaskExecution>()
                }
                workflows={
                  activeNoteHostData?.workflows ?? new Map<string, TaskWorkflow>()
                }
                issuesById={
                  activeNoteHostData?.issuesById ??
                  new Map<string, BoardTask>()
                }
                toolbarExtra={globalDispatchTrigger}
                search={search}
                searchStep={searchStep}
                reveal={reveal}
                onRevealed={onRevealed}
                onOpenNote={(noteId) => openNote(activeNoteHost.id, noteId)}
                onOpenPromotedIssue={(issue, trigger) =>
                  openBoardTask(
                    {
                      hostId: activeNoteHost.id,
                      id: issue.id,
                      record: issue.record,
                      noteId: issue.noteId,
                    },
                    trigger,
                  )
                }
                onOpenChat={(exec, title) =>
                  onOpenChat(activeNoteHost.id, exec, title)
                }
                onOpenConversation={(target, mode) =>
                  onOpenConversation(activeNoteHost.id, target, mode)
                }
                onOpenRun={(run, title, opts) =>
                  onOpenRun(activeNoteHost.id, run, title, opts)
                }
                onCreateNote={(trigger) => {
                  createTrigger.current = trigger;
                  setCreating({ kind: "note", hostId: activeNoteHost.id });
                }}
              />
            </HostProvider>
          )}
          {aggregated.activityError && (
            <div className="task-execution-error">
              <ErrorNotice
                error={aggregated.activityError.error}
                retry={() => void aggregated.activityError?.refetch()}
              />
            </div>
          )}
        </main>

        {visible && assignment && (
          <HostProvider host={assignHost}>
            <TaskDispatchPanel
              key={`${assignHost.id}:${assignment.task.id}:${assignment.initialAgentId ?? ""}`}
              task={assignment.task}
              agents={(assignHostData?.agents ?? []).filter(
                (agent) => !agent.archived,
              )}
              initialAgentId={assignment.initialAgentId}
              agentMetrics={
                assignHostData?.agentMetricsMap ??
                new Map<string, AgentQueueMetrics>()
              }
              onOpenGlobalDefaults={openGlobalDefaults}
              dialog={{ onCloseAutoFocus: restoreTaskFocus }}
              onCancel={() => setAssignment(undefined)}
              onDispatch={async (options) => {
                await dispatch(assignment.task, options);
                setAssignment(undefined);
              }}
            />
          </HostProvider>
        )}

        <HostProvider host={primaryActiveHost}>
          <TaskGlobalDispatchDialog
            open={visible && globalDefaultsOpen}
            onOpenChange={setGlobalDefaultsOpen}
          />
        </HostProvider>

        {visible && creating?.kind === "sources" && (() => {
          const targetHost =
            registry.getHost(creating.hostId) ??
            sourceAdminHosts[0] ??
            primaryActiveHost;
          return (
            <HostProvider host={targetHost}>
              <AddTaskSourceDialog
                key={targetHost.id}
                agents={dataByHost.get(targetHost.id)?.agents ?? []}
                hostPicker={
                  <HostTargetSelect
                    hosts={sourceAdminHosts}
                    value={targetHost.id}
                    onChange={(hostId) =>
                      setCreating({ kind: "sources", hostId })
                    }
                  />
                }
                onClose={() => setCreating(undefined)}
                onCloseAutoFocus={restoreCreateFocus}
                onAdded={(source) => {
                  if (
                    !matchesSource({
                      source,
                      hostName: hostDisplayName(targetHost, t),
                    })
                  ) {
                    setSearch("");
                  }
                  openSource(targetHost.id, source.id);
                }}
              />
            </HostProvider>
          );
        })()}

        {visible && viewDialog && (() => {
          const targetHost =
            viewDialog.mode === "rename"
              ? viewDialog.host
              : registry.getHost(viewDialog.hostId) ??
                onlineActiveHosts[0] ??
                primaryActiveHost;
          return (
            <TaskLabelDialog
              title={t(
                viewDialog.mode === "rename"
                  ? "tasks.renameView"
                  : viewDialog.mode === "new"
                    ? "tasks.newView"
                    : "tasks.saveView",
              )}
              label={t("tasks.viewName")}
              initialValue={
                viewDialog.mode === "rename" ? viewDialog.view.name : ""
              }
              extra={
                viewDialog.mode !== "rename" ? (
                  <HostTargetSelect
                    hosts={onlineActiveHosts}
                    value={targetHost.id}
                    onChange={(hostId) =>
                      setViewDialog((prev) =>
                        prev && prev.mode !== "rename"
                          ? { ...prev, hostId }
                          : prev,
                      )
                    }
                  />
                ) : undefined
              }
              saveLabel={
                viewDialog.mode === "new" ? t("tasks.createView") : undefined
              }
              onClose={() => setViewDialog(undefined)}
              onCloseAutoFocus={
                viewDialog.mode === "new" ? restoreCreateFocus : undefined
              }
              onSave={async (name, id) => {
                if (viewDialog.mode === "rename") {
                  const { view, host } = viewDialog;
                  if (name === view.name) return;
                  const saved = await saveTaskView(
                    { ...view, name },
                    host.client,
                  );
                  if (
                    saved.id === viewRef?.id &&
                    host.id === viewRef?.hostId
                  ) {
                    setBoardEdits((edits) =>
                      edits?.revision === view.revision
                        ? { ...edits, revision: saved.revision }
                        : edits,
                    );
                  }
                  return;
                }
                const saved = await saveTaskView(
                  {
                    ...viewDialog.from,
                    id,
                    name,
                    revision: 0,
                  },
                  targetHost.client,
                );
                if (viewDialog.mode === "saveAs") {
                  setBoardDisplayMode(
                    boardViewStorageKey({
                      viewId: `${targetHost.id}:${saved.id}`,
                    }),
                    getBoardDisplayMode(boardViewKey),
                  );
                }
                if (viewDialog.mode === "new") setSearch("");
                openBoard({ hostId: targetHost.id, id: saved.id });
              }}
            />
          );
        })()}

        {deletingView && (
          <Dialog
            open
            onOpenChange={(open) =>
              !open && !deleteView.isPending && setDeletingView(undefined)
            }
          >
            <DialogContent>
              <DialogHeader>
                <DialogTitle>{t("tasks.deleteView")}</DialogTitle>
                <DialogDescription>
                  {t("tasks.deleteViewConfirm", {
                    name: deletingView.view.name,
                  })}
                </DialogDescription>
              </DialogHeader>
              {!!deleteView.error && <ErrorNotice error={deleteView.error} />}
              <DialogFooter>
                <Button
                  variant="ghost"
                  disabled={deleteView.isPending}
                  onClick={() => setDeletingView(undefined)}
                >
                  {t("common.cancel")}
                </Button>
                <Button
                  variant="destructive"
                  disabled={deleteView.isPending}
                  onClick={() => deleteView.mutate(deletingView)}
                >
                  {t("tasks.deleteView")}
                </Button>
              </DialogFooter>
            </DialogContent>
          </Dialog>
        )}

        {visible && creating?.kind === "note" && (() => {
          const targetHost =
            registry.getHost(creating.hostId) ??
            noteWritableHosts[0] ??
            primaryActiveHost;
          return (
            <TaskLabelDialog
              title={t("tasks.newNote")}
              label={t("tasks.noteTitle")}
              saveLabel={t("tasks.create")}
              extra={
                <HostTargetSelect
                  hosts={noteWritableHosts}
                  value={targetHost.id}
                  onChange={(hostId) => setCreating({ kind: "note", hostId })}
                />
              }
              onClose={() => setCreating(undefined)}
              onCloseAutoFocus={restoreCreateFocus}
              onSave={async (title, id) => {
                const created = await createTaskNote(
                  { id, title },
                  targetHost.client,
                );
                void targetHost.client.invalidateQueries({
                  queryKey: taskNotesQuery.queryKey,
                });
                openNote(targetHost.id, created.id);
              }}
            />
          );
        })()}

        <HostProvider host={triageDialogHost}>
          <HostAiTriageDialogBridge
            open={visible && triageDialog.open}
            initialScope={triageDialog.initialScope}
            candidates={triageCandidates}
            agents={triageDialogHostData?.agents ?? []}
            executions={
              triageDialogHostData?.executions ??
              new Map<string, TaskExecution>()
            }
            allTasks={triageDialogHostData?.tasks ?? []}
            onOpenChange={(open) =>
              setTriageDialog((prev) => ({ ...prev, open }))
            }
            onStarted={() => setTriageSheetHostId(triageDialogHost.id)}
          />
        </HostProvider>

        {activeTriageData && (
          <HostProvider host={activeTriageHost}>
            <TaskAiTriageSheet
              open={
                visible &&
                triageSheetHostId !== null &&
                !!activeTriageSnapshot
              }
              snapshot={activeTriageSnapshot}
              tasks={activeTriageData.tasks}
              agents={activeTriageData.agents}
              requests={activeTriageData.requests}
              nowMs={nowMs}
              onOpenChange={(open) => {
                if (!open) setTriageSheetHostId(null);
              }}
              onRerun={() =>
                setTriageDialog({
                  open: true,
                  hostId: activeTriageHost.id,
                  initialScope: showInbox ? "unconfirmed" : "todo",
                })
              }
              onOpenRun={(run, title, opts) =>
                onOpenRun(activeTriageHost.id, run, title, opts)
              }
              onComposeDraft={(input) =>
                onComposeDraft(activeTriageHost.id, input)
              }
              onOpenTask={(task) => {
                setTriageSheetHostId(null);
                if (showBoard) {
                  setBoardTask({
                    hostId: activeTriageHost.id,
                    id: task.id,
                    record: task.record,
                    noteId: task.noteId,
                  });
                } else if (task.record === "note" && task.noteId) {
                  openNote(activeTriageHost.id, task.noteId, {
                    id: task.id,
                    detail: false,
                  });
                } else {
                  openBoard();
                  setBoardTask({
                    hostId: activeTriageHost.id,
                    id: task.id,
                    record: task.record,
                    noteId: task.noteId,
                  });
                }
              }}
            />
          </HostProvider>
        )}
      </PendingDispatchProvider>
    </div>
  );
}
