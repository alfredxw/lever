import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  ChevronDown,
  ChevronRight,
  Copy,
  Ellipsis,
  FileText,
  Folder,
  FolderOutput,
  History,
  Inbox,
  Kanban,
  LayoutGrid,
  List,
  ListTodo,
  Pin,
  PinOff,
  Plus,
  RotateCcw,
  Search,
  Settings2,
  SquareKanban,
  Trash2,
} from "lucide-react";
import { ContextMenu, Slot } from "radix-ui";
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
  DropdownMenuSeparator,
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
import { ProjectDialog } from "@/features/projects/ProjectDialog";
import { BoardTaskDetail } from "./BoardTaskDetail";
import {
  ProjectSubItemDialog,
  type ProjectSubItemCreateInput,
  type ProjectSubItemKind,
} from "./ProjectSubItemDialog";
import { TaskGlobalReview } from "./TaskGlobalReview";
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
  getTaskDraft,
  renameTaskNote,
  setTaskNoteProject,
  setTaskNoteState,
  type useTaskDrafts,
  useTaskDraftsVersion,
  useTaskDraftSummaries,
  useUnsavedTaskWarning,
} from "./useTaskNote";
import { removeTaskView, saveTaskView } from "./useTaskViews";
import {
  MultiHostWorksBridges,
  useMultiHostWorksStore,
  type HostWorksData,
} from "./useMultiHostWorks";
import {
  emptyWorksOrganization,
  reorderTieredItems,
  saveWorksOrganization,
  sortByPinnedAndOrder,
  togglePinnedId,
} from "./worksOrganization";
import "./tasks.css";

const defaultBoard: BoardView = {
  group: "status",
  sort: "deadline",
  filters: {},
};

const EMPTY_TASK_DRAFTS: ReturnType<typeof useTaskDrafts> = new Map();

function applyHostDraftTitles(
  host: HostRuntime,
  notes: readonly TaskNoteSummary[],
): TaskNoteSummary[] {
  return notes.map((note) => {
    const draftTitle = getTaskDraft(host.client, note.id)?.note.title;
    return draftTitle !== undefined && draftTitle !== note.title
      ? { ...note, title: draftTitle }
      : note;
  });
}

type PageSection = TaskSection | "board" | "inbox" | "review";

type ScopedRef = { hostId: HostId; id: string };

type ProjectSelection = {
  hostId: HostId;
  projectId: string;
  kind: "requirements" | "kanban" | "view";
  viewId?: string;
};

type ViewDialog =
  | {
      mode: "new" | "saveAs";
      from: BoardView;
      hostId: HostId;
      projectId?: string;
      display?: "" | "list" | "board";
    }
  | { mode: "rename"; view: TaskView; host: HostRuntime };

type ProjectSubItem =
  | {
      id: string;
      kind: "note";
      note: TaskNoteSummary;
      host: HostRuntime;
      title: string;
    }
  | {
      id: string;
      kind: "view";
      view: TaskView;
      host: HostRuntime;
      title: string;
    };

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

  const notes = useQuery({
    ...taskNotesQuery,
    enabled: visible && online,
  });
  const drafts = useTaskDraftSummaries(host.client);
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
  const [section, setSection] = useState<PageSection>("board");
  const [inboxFilterRequest, setInboxFilterRequest] = useState<{
    reason: InboxReason | "all";
    key: number;
  }>();
  const showReview = section === "review";
  const showInbox = section === "inbox";
  const showBoard = section === "board";
  const showSources = section === "sources";
  const [projectSelection, setProjectSelection] = useState<ProjectSelection>();
  const [expandedProjects, setExpandedProjects] = useState<
    Record<string, boolean>
  >({});
  const [projectDialog, setProjectDialog] = useState<{
    open: boolean;
    hostId: HostId;
    project?: Project;
  }>({ open: false, hostId: primaryActiveHost.id });
  const [subItemDialog, setSubItemDialog] = useState<{
    open: boolean;
    host: HostRuntime;
    project: Project;
    initialKind?: ProjectSubItemKind;
  }>();
  const [renamingNote, setRenamingNote] = useState<{
    host: HostRuntime;
    note: TaskNoteSummary;
  }>();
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
  const draftsVersion = useTaskDraftsVersion();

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
  const [expanded, setExpanded] = useState<Record<TaskSection, boolean>>({
    projects: true,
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
    const projects: Array<{
      host: HostRuntime;
      hostName: string;
      project: Project;
    }> = [];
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
      const sortedHostProjects = sortByPinnedAndOrder(
        data.projects,
        (project) => project.id,
        data.organization.pinnedProjectIds,
        data.organization.projectOrder,
      );
      for (const project of sortedHostProjects) {
        projects.push({ host, hostName: data.hostName, project });
      }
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

    // Across multiple hosts, keep pinned projects grouped before unpinned projects
    // while preserving each host's relative pinned and custom order.
    projects.sort((a, b) => {
      const aOrg = dataByHost.get(a.host.id)?.organization;
      const bOrg = dataByHost.get(b.host.id)?.organization;
      const aPinned = (aOrg?.pinnedProjectIds ?? []).includes(a.project.id);
      const bPinned = (bOrg?.pinnedProjectIds ?? []).includes(b.project.id);
      if (aPinned !== bPinned) return aPinned ? -1 : 1;
      return 0;
    });

    return {
      tasks,
      agents,
      projects,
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

  // Selected project entry (when navigating a project's Requirements / Kanban / custom view).
  const selectedProjectEntry = useMemo(
    () =>
      projectSelection
        ? aggregated.projects.find(
            (item) =>
              item.host.id === projectSelection.hostId &&
              item.project.id === projectSelection.projectId,
          )
        : undefined,
    [aggregated.projects, projectSelection],
  );
  useEffect(() => {
    if (projectSelection && !selectedProjectEntry && aggregated.projects.length > 0) {
      setProjectSelection(undefined);
    }
  }, [projectSelection, selectedProjectEntry, aggregated.projects.length]);

  // Global (unscoped) saved views vs project-scoped views.
  const globalViews = useMemo(
    () => aggregated.views.filter((item) => !item.view.projectId),
    [aggregated.views],
  );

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
    const cachedViews = registry
      .getHost(viewRef.hostId)
      ?.client.getQueryData<TaskView[]>(["task-views"]);
    if (
      hostData &&
      !selectedViewEntry &&
      hostData.viewsSuccess &&
      !cachedViews?.some((v) => v.id === viewRef.id)
    ) {
      setViewRef(undefined);
      setBoardEdits(undefined);
    }
  }, [viewRef, dataByHost, selectedViewEntry, registry]);

  const savedBoard = useMemo<BoardView>(() => {
    if (activePreset) return defaultBoard;
    if (selectedViewEntry) {
      if (selectedProjectEntry) {
        return {
          ...selectedViewEntry.view,
          filters: {
            ...selectedViewEntry.view.filters,
            project: [selectedProjectEntry.project.name],
          },
        };
      }
      return selectedViewEntry.view;
    }
    if (selectedProjectEntry) {
      return {
        group: "status",
        sort: "deadline",
        filters: { project: [selectedProjectEntry.project.name] },
      };
    }
    return defaultBoard;
  }, [activePreset, selectedViewEntry, selectedProjectEntry]);

  const boardView = boardEdits?.view ?? savedBoard;
  const boardViewKey = boardViewStorageKey({
    activePreset,
    viewId: selectedViewEntry
      ? `${selectedViewEntry.host.id}:${selectedViewEntry.view.id}`
      : selectedProjectEntry && projectSelection
        ? `project:${selectedProjectEntry.host.id}:${selectedProjectEntry.project.id}:${projectSelection.kind}`
        : undefined,
  });

  const boardProjectContext = useMemo(() => {
    if (!selectedProjectEntry || !projectSelection) return undefined;
    if (projectSelection.kind === "requirements") {
      return {
        projectName: selectedProjectEntry.project.name,
        subItemName: t("tasks.projectTree.requirements"),
        lockedDisplay: "list" as const,
      };
    }
    if (projectSelection.kind === "kanban") {
      return {
        projectName: selectedProjectEntry.project.name,
        subItemName: t("tasks.projectTree.kanban"),
        lockedDisplay: "board" as const,
      };
    }
    if (selectedViewEntry) {
      return {
        projectName: selectedProjectEntry.project.name,
        subItemName: selectedViewEntry.view.name,
        defaultDisplay:
          selectedViewEntry.view.display === "board"
            ? ("board" as const)
            : selectedViewEntry.view.display === "list"
              ? ("list" as const)
              : undefined,
      };
    }
    return undefined;
  }, [selectedProjectEntry, projectSelection, selectedViewEntry, t]);

  // When a saved view or project is selected, scope board to its owning host so filters match accurately.
  const scopedHostForBoard =
    selectedViewEntry?.host ?? selectedProjectEntry?.host;
  const boardViewHostData = scopedHostForBoard
    ? dataByHost.get(scopedHostForBoard.id)
    : undefined;
  const effectiveBoardHost = scopedHostForBoard ?? primaryActiveHost;
  const boardTasks = boardViewHostData?.tasks ?? aggregated.tasks;
  const boardAgents = boardViewHostData?.agents ?? aggregated.agents;
  const boardProjects = useMemo(
    () =>
      boardViewHostData?.projects ??
      aggregated.projects.map((entry) => entry.project),
    [boardViewHostData?.projects, aggregated.projects],
  );
  const boardRequests = boardViewHostData?.requests ?? aggregated.requests;
  const boardExecutions =
    boardViewHostData?.executions ?? aggregated.executions;
  const boardWorkflows = boardViewHostData?.workflows ?? aggregated.workflows;
  const boardLiveNotes = useMemo(() => {
    void draftsVersion;
    if (scopedHostForBoard && boardViewHostData) {
      return applyHostDraftTitles(
        scopedHostForBoard,
        boardViewHostData.liveNotes,
      );
    }
    const merged: TaskNoteSummary[] = [];
    for (const host of activeHosts) {
      const data = dataByHost.get(host.id);
      if (!data) continue;
      merged.push(...applyHostDraftTitles(host, data.liveNotes));
    }
    return merged;
  }, [
    scopedHostForBoard,
    boardViewHostData,
    activeHosts,
    dataByHost,
    draftsVersion,
  ]);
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
  const boardShowHostBadge = !scopedHostForBoard && showHostBadge;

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
      setProjectSelection(undefined);
      setActivePreset(false);
      setBoardEdits(undefined);
    }
  }, [section, sourceRef, dataByHost, selectedSourceEntry]);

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
    for (const task of aggregated.tasks) {
      if (task.status === "running" || task.status === "attention")
        running += 1;
    }
    return { running, total: running };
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

  function openReview() {
    setBoardTask(undefined);
    detailTrigger.current = null;
    setActivePreset(false);
    setProjectSelection(undefined);
    setViewRef(undefined);
    setBoardEdits(undefined);
    setSection("review");
    setReveal(undefined);
    if (innerWidth < 760) setSidebar(false);
  }

  function openInbox(initialReason?: InboxReason | "all") {
    setBoardTask(undefined);
    detailTrigger.current = null;
    setActivePreset(false);
    setProjectSelection(undefined);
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
    setProjectSelection(undefined);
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
    if (!sameRef || showBoard || activePreset || projectSelection) {
      setViewRef(next);
      setProjectSelection(undefined);
      setActivePreset(false);
      setBoardEdits(undefined);
    }
    setSection("board");
    setReveal(undefined);
    if (innerWidth < 760) setSidebar(false);
  }

  const openProjectSubItem = useCallback(
    (
      hostId: HostId,
      projectId: string,
      kind: "requirements" | "kanban" | "view",
      viewId?: string,
    ) => {
      setBoardTask(undefined);
      detailTrigger.current = null;
      setExpandedProjects((prev) => ({
        ...prev,
        [`${hostId}::${projectId}`]: true,
      }));
      setGroupOpen("projects", true);
      setActivePreset(false);
      setBoardEdits(undefined);
      setProjectSelection({ hostId, projectId, kind, viewId });
      setViewRef(kind === "view" && viewId ? { hostId, id: viewId } : undefined);
      setSection("board");
      setReveal(undefined);
      if (innerWidth < 760) setSidebar(false);
    },
    [setGroupOpen],
  );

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
      setProjectSelection(undefined);
      setSection("note");
      setSelectedNote({ hostId, noteId });
      const hostData = dataByHost.get(hostId);
      const matchedNote = hostData?.notes.find((n) => n.id === noteId);
      const matchedProject =
        matchedNote?.project &&
        hostData?.projects.find(
          (p) =>
            p.name.trim().toLowerCase() ===
            matchedNote.project!.trim().toLowerCase(),
        );
      if (matchedProject) {
        setGroupOpen("projects", true);
        setExpandedProjects((prev) => ({
          ...prev,
          [`${hostId}::${matchedProject.id}`]: true,
        }));
      } else {
        setGroupOpen("note", true);
      }
      setSearchStep(0);
      setReveal(task);
      localStorage.setItem(
        selectedTaskNoteKey,
        encodeScopedNote(hostId, noteId),
      );
      if (innerWidth < 760) setSidebar(false);
    },
    [dataByHost, setGroupOpen],
  );

  const openBoardTask = useCallback(
    (target: TaskTarget, trigger?: HTMLButtonElement) => {
      detailTrigger.current = trigger ?? null;
      setSection((prev) => (prev === "review" ? "review" : "board"));
      setReveal(undefined);
      setBoardTask(target);
      if (innerWidth <= 760) setSidebar(false);
    },
    [],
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
      requestAnimationFrame(() => {
        const activeEl = document.activeElement;
        if (
          activeEl &&
          activeEl !== document.body &&
          activeEl.closest("#task-sidebar")
        ) {
          return;
        }
        taskFocusTarget(trigger)?.focus({ preventScroll: true });
      });
  }
  function openSource(hostId: HostId, id: string) {
    closeBoardTask(false);
    setActivePreset(false);
    setProjectSelection(undefined);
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
                aria-current={showReview ? "page" : undefined}
                onClick={openReview}
              >
                <History
                  className="task-nav-child-icon"
                  aria-hidden="true"
                />
                <span className="truncate">{t("tasks.review.title")}</span>
              </Button>
              <Button
                variant="ghost"
                className="sidebar-nav-item task-focus-item"
                aria-current={showBoard && activePreset ? "page" : undefined}
                onClick={openActiveBoard}
              >
                <span
                  className="task-dot task-focus-dot"
                  data-status="running"
                  aria-hidden="true"
                />
                <span className="truncate">{t("tasks.focus.active")}</span>
                {consumingStats.total > 0 && (
                  <span
                    className="task-focus-badge tabular-nums"
                    data-tone="running"
                  >
                    {consumingStats.total}
                  </span>
                )}
              </Button>
              <Button
                variant="ghost"
                className="sidebar-nav-item task-focus-item"
                aria-current={
                  showBoard &&
                  !selectedViewEntry &&
                  !activePreset &&
                  !selectedProjectEntry
                    ? "page"
                    : undefined
                }
                onClick={() => openBoard()}
              >
                <LayoutGrid
                  className="task-nav-child-icon"
                  aria-hidden="true"
                />
                <span className="truncate">{t("tasks.allView")}</span>
              </Button>
              {globalViews.length > 0 && (
                <ul className="task-nav-children" aria-label={t("tasks.board")}>
                  <TaskSidebarItems
                    scope="views"
                    items={globalViews.map((item) => ({
                      ...item,
                      id: `${item.host.id}::${item.view.id}`,
                    }))}
                  >
                    {(item, drag) => {
                      const canMutateView =
                        !item.host.isRemote || item.host.capabilities.online;
                      return (
                        <div className="task-saved-view-row">
                          <Button
                            {...drag}
                            variant="ghost"
                            className="sidebar-nav-item task-nav-child"
                            aria-current={
                              showBoard &&
                              !selectedProjectEntry &&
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
                            <span className="truncate">{item.view.name}</span>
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
                              <DropdownMenuContent align="end" className="w-36">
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
              )}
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
                if (group === "projects") {
                  const target =
                    onlineActiveHosts.find((h) => !h.isRemote) ??
                    onlineActiveHosts[0];
                  if (!target) {
                    toast.error(t("hub.device.status.offline"));
                    return;
                  }
                  setProjectDialog({ open: true, hostId: target.id });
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
                projects: (
                  <div className="task-project-tree">
                    {aggregated.projects.length === 0 ? (
                      <div className="px-2 py-1">
                        <Button
                          type="button"
                          variant="ghost"
                          size="xs"
                          className="task-project-empty-add"
                          onClick={(event) => {
                            createTrigger.current = event.currentTarget;
                            const target =
                              onlineActiveHosts.find((h) => !h.isRemote) ??
                              onlineActiveHosts[0];
                            if (!target) {
                              toast.error(t("hub.device.status.offline"));
                              return;
                            }
                            setProjectDialog({ open: true, hostId: target.id });
                          }}
                        >
                          <Plus className="size-3.5" aria-hidden="true" />
                          <span>{t("tasks.projectTree.createFirst")}</span>
                        </Button>
                      </div>
                    ) : (
                      <ul
                        className="task-project-list"
                        aria-label={t("tasks.projectsSection")}
                      >
                        <TaskSidebarItems
                          scope="projects"
                          preserveInputOrder
                          items={aggregated.projects
                            .map((entry) => ({
                              ...entry,
                              id: `${entry.host.id}::${entry.project.id}`,
                            }))
                            .filter(({ host, project }) => {
                              if (!sourceSearch) return true;
                              if (
                                project.name
                                  .toLocaleLowerCase()
                                  .includes(sourceSearch)
                              ) {
                                return true;
                              }
                              const hostData = dataByHost.get(host.id);
                              const normName = project.name.trim().toLowerCase();
                              const hasNoteMatch = (hostData?.notes ?? []).some(
                                (n) =>
                                  n.state === "active" &&
                                  (n.project ?? "").trim().toLowerCase() ===
                                    normName &&
                                  (
                                    getTaskDraft(host.client, n.id)?.note
                                      .title ??
                                    (n.title.trim() || t("tasks.note"))
                                  )
                                    .toLocaleLowerCase()
                                    .includes(sourceSearch),
                              );
                              if (hasNoteMatch) return true;
                              return (hostData?.views ?? []).some(
                                (v) =>
                                  v.projectId === project.id &&
                                  v.name
                                    .toLocaleLowerCase()
                                    .includes(sourceSearch),
                              );
                            })}
                          onReorder={(activeKey, overKey, visibleKeys) => {
                            const activeSep = activeKey.indexOf("::");
                            if (activeSep <= 0) return;
                            const hostId = activeKey.slice(0, activeSep);
                            const activeProjectId = activeKey.slice(
                              activeSep + 2,
                            );
                            const overSep = overKey.indexOf("::");
                            const overHostId =
                              overSep > 0 ? overKey.slice(0, overSep) : "";
                            const overProjectId =
                              overSep > 0 ? overKey.slice(overSep + 2) : "";
                            const hostData = dataByHost.get(hostId);
                            if (!hostData) return;
                            const canMutateHost =
                              !hostData.host.isRemote ||
                              hostData.host.capabilities.online;
                            if (!canMutateHost) return;
                            const hostVisibleIds = visibleKeys
                              .filter((k) => k.startsWith(`${hostId}::`))
                              .map((k) => k.slice(hostId.length + 2));
                            if (hostVisibleIds.length < 2) return;
                            const targetOverId =
                              overHostId === hostId &&
                              hostVisibleIds.includes(overProjectId)
                                ? overProjectId
                                : visibleKeys.indexOf(overKey) <
                                    visibleKeys.indexOf(activeKey)
                                  ? hostVisibleIds[0]
                                  : hostVisibleIds[hostVisibleIds.length - 1];
                            const org =
                              hostData.organization ?? emptyWorksOrganization;
                            const next = reorderTieredItems({
                              visibleIds: hostVisibleIds,
                              activeId: activeProjectId,
                              overId: targetOverId,
                              pinnedIds: org.pinnedProjectIds,
                              customOrder: org.projectOrder,
                            });
                            if (!next.changed) return;
                            void saveWorksOrganization(
                              {
                                ...org,
                                pinnedProjectIds: next.pinnedIds,
                                projectOrder: next.customOrder,
                              },
                              hostData.host.client,
                            ).catch((error) =>
                              toast.error(
                                error instanceof Error
                                  ? error.message
                                  : String(error),
                              ),
                            );
                          }}
                        >
                          {({ id: projKey, host, hostName, project }, drag) => {
                            const hostData = dataByHost.get(host.id);
                            const hostOrg =
                              hostData?.organization ?? emptyWorksOrganization;
                            const isPinnedProject = (
                              hostOrg.pinnedProjectIds ?? []
                            ).includes(project.id);
                            const hasCustomProjectOrder =
                              (hostOrg.projectOrder ?? []).length > 0;
                            const normName = project.name.trim().toLowerCase();
                            const openCount = (hostData?.tasks ?? []).filter(
                              (task) =>
                                task.project.trim().toLowerCase() ===
                                  normName &&
                                task.status !== "done" &&
                                task.status !== "cancelled" &&
                                task.status !== "closed",
                            ).length;
                            const projectViews = (hostData?.views ?? []).filter(
                              (v) => v.projectId === project.id,
                            );
                            const projectNotes = (hostData?.notes ?? []).filter(
                              (n) =>
                                n.state === "active" &&
                                (n.project ?? "").trim().toLowerCase() ===
                                  normName,
                            );
                            const subItems: ProjectSubItem[] = [
                              ...projectNotes.map((note) => ({
                                id: `note:${note.id}`,
                                kind: "note" as const,
                                note,
                                host,
                                title:
                                  getTaskDraft(host.client, note.id)?.note
                                    .title ??
                                  (note.title.trim() || t("tasks.note")),
                              })),
                              ...projectViews.map((view) => ({
                                id: `view:${view.id}`,
                                kind: "view" as const,
                                view,
                                host,
                                title: view.name,
                              })),
                            ];
                            const hasSelectedSub =
                              (showBoard &&
                                selectedProjectEntry?.host.id === host.id &&
                                selectedProjectEntry?.project.id ===
                                  project.id) ||
                              (section === "note" &&
                                activeNoteHost.id === host.id &&
                                projectNotes.some(
                                  (n) => n.id === activeNoteId,
                                ));
                            const isOpen =
                              expandedProjects[projKey] ??
                              (hasSelectedSub ||
                                aggregated.projects.length <= 2);
                            const canMutateHost =
                              !host.isRemote || host.capabilities.online;
                            const canWriteNotes = canWriteNotesOnHost(host);

                            const togglePinProject = () => {
                              const nextPinned = togglePinnedId(
                                hostOrg.pinnedProjectIds,
                                project.id,
                              );
                              void saveWorksOrganization(
                                { ...hostOrg, pinnedProjectIds: nextPinned },
                                host.client,
                              )
                                .then(() =>
                                  toast.success(
                                    isPinnedProject
                                      ? t("tasks.projectUnpinned")
                                      : t("tasks.projectPinned"),
                                  ),
                                )
                                .catch((error) =>
                                  toast.error(
                                    error instanceof Error
                                      ? error.message
                                      : String(error),
                                  ),
                                );
                            };

                            const resetProjectOrder = () => {
                              void saveWorksOrganization(
                                { ...hostOrg, projectOrder: [] },
                                host.client,
                              )
                                .then(() =>
                                  toast.success(t("tasks.projectOrderReset")),
                                )
                                .catch((error) =>
                                  toast.error(
                                    error instanceof Error
                                      ? error.message
                                      : String(error),
                                  ),
                                );
                            };

                            return (
                              <div className="task-project-node">
                                <ContextMenu.Root modal={false}>
                                  <div
                                    className="task-project-head"
                                    data-active={hasSelectedSub || undefined}
                                  >
                                    <ContextMenu.Trigger
                                      asChild
                                      disabled={!canMutateHost}
                                    >
                                      <Slot.Root {...drag}>
                                        <Button
                                          type="button"
                                          variant="ghost"
                                          className="sidebar-nav-item task-project-trigger"
                                          aria-expanded={isOpen}
                                          onClick={() =>
                                            setExpandedProjects((prev) => ({
                                              ...prev,
                                              [projKey]: !isOpen,
                                            }))
                                          }
                                        >
                                          {isOpen ? (
                                            <ChevronDown
                                              className="task-project-chevron"
                                              aria-hidden="true"
                                            />
                                          ) : (
                                            <ChevronRight
                                              className="task-project-chevron"
                                              aria-hidden="true"
                                            />
                                          )}
                                          <Folder
                                            className="task-nav-child-icon"
                                            aria-hidden="true"
                                          />
                                          <span className="truncate font-medium">
                                            {project.name}
                                          </span>
                                          {isPinnedProject && (
                                            <Pin
                                              className="size-3 shrink-0 text-muted-foreground"
                                              aria-label={t(
                                                "tasks.pinnedNoteBadge",
                                              )}
                                            />
                                          )}
                                          {showHostBadge && (
                                            <span className="shrink-0 text-[10px] text-muted-foreground">
                                              {hostName}
                                            </span>
                                          )}
                                          {openCount > 0 && (
                                            <span className="task-project-count tabular-nums">
                                              {openCount}
                                            </span>
                                          )}
                                        </Button>
                                      </Slot.Root>
                                    </ContextMenu.Trigger>
                                    {canMutateHost && (
                                      <div className="task-project-actions">
                                        <Button
                                          type="button"
                                          variant="ghost"
                                          size="icon-xs"
                                          className="task-project-action-btn"
                                          aria-label={t(
                                            "tasks.projectTree.addSubItem",
                                          )}
                                          title={t(
                                            "tasks.projectTree.addSubItem",
                                          )}
                                          onClick={(event) => {
                                            createTrigger.current =
                                              event.currentTarget;
                                            setSubItemDialog({
                                              open: true,
                                              host,
                                              project,
                                              initialKind: "note",
                                            });
                                          }}
                                        >
                                          <Plus />
                                        </Button>
                                        <DropdownMenu>
                                          <DropdownMenuTrigger asChild>
                                            <Button
                                              type="button"
                                              variant="ghost"
                                              size="icon-xs"
                                              className="task-project-action-btn"
                                              aria-label={t(
                                                "tasks.projectTree.projectActions",
                                                { name: project.name },
                                              )}
                                            >
                                              <Ellipsis />
                                            </Button>
                                          </DropdownMenuTrigger>
                                          <DropdownMenuContent
                                            align="end"
                                            className="w-44"
                                          >
                                            <DropdownMenuItem
                                              onSelect={togglePinProject}
                                            >
                                              {isPinnedProject ? (
                                                <PinOff className="size-3.5" />
                                              ) : (
                                                <Pin className="size-3.5" />
                                              )}
                                              <span>
                                                {t(
                                                  isPinnedProject
                                                    ? "tasks.unpinProject"
                                                    : "tasks.pinProject",
                                                )}
                                              </span>
                                            </DropdownMenuItem>
                                            {hasCustomProjectOrder && (
                                              <DropdownMenuItem
                                                onSelect={resetProjectOrder}
                                              >
                                                <RotateCcw className="size-3.5" />
                                                <span>
                                                  {t("tasks.resetProjectOrder")}
                                                </span>
                                              </DropdownMenuItem>
                                            )}
                                            <DropdownMenuSeparator />
                                            <DropdownMenuItem
                                              onSelect={() =>
                                                setSubItemDialog({
                                                  open: true,
                                                  host,
                                                  project,
                                                  initialKind: "note",
                                                })
                                              }
                                            >
                                              <FileText className="size-3.5" />
                                              <span>
                                                {t("tasks.projectTree.kindNote")}
                                              </span>
                                            </DropdownMenuItem>
                                            <DropdownMenuItem
                                              onSelect={() =>
                                                setSubItemDialog({
                                                  open: true,
                                                  host,
                                                  project,
                                                  initialKind: "board",
                                                })
                                              }
                                            >
                                              <Kanban className="size-3.5" />
                                              <span>
                                                {t("tasks.projectTree.kindBoard")}
                                              </span>
                                            </DropdownMenuItem>
                                            <DropdownMenuItem
                                              onSelect={() =>
                                                setSubItemDialog({
                                                  open: true,
                                                  host,
                                                  project,
                                                  initialKind: "list",
                                                })
                                              }
                                            >
                                              <List className="size-3.5" />
                                              <span>
                                                {t("tasks.projectTree.kindList")}
                                              </span>
                                            </DropdownMenuItem>
                                            <DropdownMenuSeparator />
                                            <DropdownMenuItem
                                              onSelect={() =>
                                                setProjectDialog({
                                                  open: true,
                                                  hostId: host.id,
                                                  project,
                                                })
                                              }
                                            >
                                              <Settings2 className="size-3.5" />
                                              <span>{t("projects.edit")}</span>
                                            </DropdownMenuItem>
                                          </DropdownMenuContent>
                                        </DropdownMenu>
                                      </div>
                                    )}
                                  </div>
                                  <ContextMenu.Portal>
                                    <ContextMenu.Content
                                      aria-label={project.name}
                                      className="task-note-menu floating-surface"
                                      collisionPadding={8}
                                    >
                                      <ContextMenu.Item
                                        onSelect={togglePinProject}
                                      >
                                        {t(
                                          isPinnedProject
                                            ? "tasks.unpinProject"
                                            : "tasks.pinProject",
                                        )}
                                      </ContextMenu.Item>
                                      {hasCustomProjectOrder && (
                                        <ContextMenu.Item
                                          onSelect={resetProjectOrder}
                                        >
                                          {t("tasks.resetProjectOrder")}
                                        </ContextMenu.Item>
                                      )}
                                      <ContextMenu.Separator />
                                      <ContextMenu.Item
                                        onSelect={() =>
                                          setProjectDialog({
                                            open: true,
                                            hostId: host.id,
                                            project,
                                          })
                                        }
                                      >
                                        {t("projects.edit")}
                                      </ContextMenu.Item>
                                    </ContextMenu.Content>
                                  </ContextMenu.Portal>
                                </ContextMenu.Root>

                                {isOpen && (
                                  <ul
                                    className="task-project-children"
                                    aria-label={project.name}
                                  >
                                    <li>
                                      <Button
                                        type="button"
                                        variant="ghost"
                                        className="sidebar-nav-item task-project-subitem"
                                        aria-current={
                                          showBoard &&
                                          projectSelection?.hostId ===
                                            host.id &&
                                          projectSelection?.projectId ===
                                            project.id &&
                                          projectSelection?.kind ===
                                            "requirements"
                                            ? "page"
                                            : undefined
                                        }
                                        onClick={() =>
                                          openProjectSubItem(
                                            host.id,
                                            project.id,
                                            "requirements",
                                          )
                                        }
                                      >
                                        <ListTodo
                                          className="task-nav-child-icon"
                                          aria-hidden="true"
                                        />
                                        <span className="truncate">
                                          {t("tasks.projectTree.requirements")}
                                        </span>
                                      </Button>
                                    </li>
                                    <li>
                                      <Button
                                        type="button"
                                        variant="ghost"
                                        className="sidebar-nav-item task-project-subitem"
                                        aria-current={
                                          showBoard &&
                                          projectSelection?.hostId ===
                                            host.id &&
                                          projectSelection?.projectId ===
                                            project.id &&
                                          projectSelection?.kind === "kanban"
                                            ? "page"
                                            : undefined
                                        }
                                        onClick={() =>
                                          openProjectSubItem(
                                            host.id,
                                            project.id,
                                            "kanban",
                                          )
                                        }
                                      >
                                        <Kanban
                                          className="task-nav-child-icon"
                                          aria-hidden="true"
                                        />
                                        <span className="truncate">
                                          {t("tasks.projectTree.kanban")}
                                        </span>
                                      </Button>
                                    </li>

                                    {subItems.length > 0 && (
                                      <TaskSidebarItems
                                        scope={`project-subitems:${host.id}:${project.id}`}
                                        items={subItems}
                                      >
                                        {(sub, drag) => {
                                          if (sub.kind === "note") {
                                            const isCurrentNote =
                                              section === "note" &&
                                              activeNoteHost.id ===
                                                sub.host.id &&
                                              activeNoteId === sub.note.id;
                                            return (
                                              <div className="task-saved-view-row">
                                                <Button
                                                  {...drag}
                                                  type="button"
                                                  variant="ghost"
                                                  className="sidebar-nav-item task-project-subitem"
                                                  aria-current={
                                                    isCurrentNote
                                                      ? "page"
                                                      : undefined
                                                  }
                                                  title={sub.title}
                                                  onClick={() =>
                                                    openNote(
                                                      sub.host.id,
                                                      sub.note.id,
                                                    )
                                                  }
                                                >
                                                  <FileText
                                                    className="task-nav-child-icon"
                                                    aria-hidden="true"
                                                  />
                                                  <span className="truncate">
                                                    {sub.title}
                                                  </span>
                                                </Button>
                                                {canWriteNotes && (
                                                  <DropdownMenu>
                                                    <DropdownMenuTrigger asChild>
                                                      <Button
                                                        type="button"
                                                        variant="ghost"
                                                        size="icon-xs"
                                                        className="task-saved-view-menu"
                                                        aria-label={t(
                                                          "tasks.noteActions",
                                                        )}
                                                      >
                                                        <Ellipsis />
                                                      </Button>
                                                    </DropdownMenuTrigger>
                                                    <DropdownMenuContent
                                                      align="end"
                                                      className="w-44"
                                                    >
                                                      <DropdownMenuItem
                                                        onSelect={() =>
                                                          setRenamingNote({
                                                            host: sub.host,
                                                            note: sub.note,
                                                          })
                                                        }
                                                      >
                                                        {t("tasks.renameNote")}
                                                      </DropdownMenuItem>
                                                      <DropdownMenuItem
                                                        onSelect={() => {
                                                          const prevProj =
                                                            sub.note.project ??
                                                            project.name;
                                                          void setTaskNoteProject(
                                                            sub.note,
                                                            "",
                                                            sub.host.client,
                                                          )
                                                            .then(() => {
                                                              toast(
                                                                t(
                                                                  "tasks.projectTree.movedNoteToFree",
                                                                ),
                                                                {
                                                                  duration: 8_000,
                                                                  action: {
                                                                    label:
                                                                      t(
                                                                        "tasks.undo",
                                                                      ),
                                                                    onClick:
                                                                      () => {
                                                                        void setTaskNoteProject(
                                                                          {
                                                                            ...sub.note,
                                                                            project:
                                                                              "",
                                                                          },
                                                                          prevProj,
                                                                          sub
                                                                            .host
                                                                            .client,
                                                                        );
                                                                      },
                                                                  },
                                                                },
                                                              );
                                                            })
                                                            .catch(
                                                              (err: Error) =>
                                                                toast.error(
                                                                  err.message,
                                                                ),
                                                            );
                                                        }}
                                                      >
                                                        <FolderOutput className="size-3.5" />
                                                        <span>
                                                          {t(
                                                            "tasks.projectTree.moveToFreeNotes",
                                                          )}
                                                        </span>
                                                      </DropdownMenuItem>
                                                      <DropdownMenuSeparator />
                                                      <DropdownMenuItem
                                                        variant="destructive"
                                                        onSelect={() => {
                                                          void setTaskNoteState(
                                                            sub.note,
                                                            "deleted",
                                                            sub.host.client,
                                                          )
                                                            .then(() => {
                                                              toast(
                                                                t(
                                                                  "tasks.projectTree.deletedNoteToast",
                                                                  {
                                                                    name: sub.title,
                                                                  },
                                                                ),
                                                                {
                                                                  duration: 8_000,
                                                                  action: {
                                                                    label:
                                                                      t(
                                                                        "tasks.undo",
                                                                      ),
                                                                    onClick:
                                                                      () => {
                                                                        void setTaskNoteState(
                                                                          {
                                                                            ...sub.note,
                                                                            state:
                                                                              "deleted",
                                                                          },
                                                                          "active",
                                                                          sub
                                                                            .host
                                                                            .client,
                                                                        );
                                                                      },
                                                                  },
                                                                },
                                                              );
                                                            })
                                                            .catch(
                                                              (err: Error) =>
                                                                toast.error(
                                                                  err.message,
                                                                ),
                                                            );
                                                        }}
                                                      >
                                                        <Trash2 className="size-3.5" />
                                                        <span>
                                                          {t("tasks.deleteNote")}
                                                        </span>
                                                      </DropdownMenuItem>
                                                    </DropdownMenuContent>
                                                  </DropdownMenu>
                                                )}
                                              </div>
                                            );
                                          }

                                          const isCurrentView =
                                            showBoard &&
                                            projectSelection?.hostId ===
                                              sub.host.id &&
                                            projectSelection?.projectId ===
                                              project.id &&
                                            projectSelection?.kind === "view" &&
                                            projectSelection?.viewId ===
                                              sub.view.id;
                                          const ViewIcon =
                                            sub.view.display === "board"
                                              ? Kanban
                                              : List;
                                          return (
                                            <div className="task-saved-view-row">
                                              <Button
                                                {...drag}
                                                type="button"
                                                variant="ghost"
                                                className="sidebar-nav-item task-project-subitem"
                                                aria-current={
                                                  isCurrentView
                                                    ? "page"
                                                    : undefined
                                                }
                                                title={sub.title}
                                                onClick={() =>
                                                  openProjectSubItem(
                                                    sub.host.id,
                                                    project.id,
                                                    "view",
                                                    sub.view.id,
                                                  )
                                                }
                                              >
                                                <ViewIcon
                                                  className="task-nav-child-icon"
                                                  aria-hidden="true"
                                                />
                                                <span className="truncate">
                                                  {sub.title}
                                                </span>
                                              </Button>
                                              {canMutateHost && (
                                                <DropdownMenu>
                                                  <DropdownMenuTrigger asChild>
                                                    <Button
                                                      type="button"
                                                      variant="ghost"
                                                      size="icon-xs"
                                                      disabled={
                                                        updateView.isPending
                                                      }
                                                      className="task-saved-view-menu"
                                                      aria-label={t(
                                                        "tasks.viewActions",
                                                        {
                                                          name: sub.view.name,
                                                        },
                                                      )}
                                                    >
                                                      <Ellipsis />
                                                    </Button>
                                                  </DropdownMenuTrigger>
                                                  <DropdownMenuContent
                                                    align="end"
                                                    className="w-40"
                                                  >
                                                    <DropdownMenuItem
                                                      onSelect={() =>
                                                        setViewDialog({
                                                          mode: "rename",
                                                          view: sub.view,
                                                          host: sub.host,
                                                        })
                                                      }
                                                    >
                                                      {t("tasks.renameView")}
                                                    </DropdownMenuItem>
                                                    <DropdownMenuItem
                                                      onSelect={() => {
                                                        const copyId =
                                                          crypto.randomUUID();
                                                        void saveTaskView(
                                                          {
                                                            ...sub.view,
                                                            id: copyId,
                                                            name: `${sub.view.name} ${t("tasks.projectTree.copySuffix")}`,
                                                            revision: 0,
                                                          },
                                                          sub.host.client,
                                                        )
                                                          .then((saved) => {
                                                            openProjectSubItem(
                                                              sub.host.id,
                                                              project.id,
                                                              "view",
                                                              saved.id,
                                                            );
                                                          })
                                                          .catch(
                                                            (err: Error) =>
                                                              toast.error(
                                                                err.message,
                                                              ),
                                                          );
                                                      }}
                                                    >
                                                      <Copy className="size-3.5" />
                                                      <span>
                                                        {t(
                                                          "tasks.projectTree.duplicateView",
                                                        )}
                                                      </span>
                                                    </DropdownMenuItem>
                                                    <DropdownMenuSeparator />
                                                    <DropdownMenuItem
                                                      variant="destructive"
                                                      onSelect={() => {
                                                        const snapshot = {
                                                          ...sub.view,
                                                        };
                                                        void removeTaskView(
                                                          sub.view,
                                                          sub.host.client,
                                                        )
                                                          .then(() => {
                                                            if (isCurrentView) {
                                                              openProjectSubItem(
                                                                sub.host.id,
                                                                project.id,
                                                                "requirements",
                                                              );
                                                            }
                                                            toast(
                                                              t(
                                                                "tasks.projectTree.deletedViewToast",
                                                                {
                                                                  name: snapshot.name,
                                                                },
                                                              ),
                                                              {
                                                                duration: 8_000,
                                                                action: {
                                                                  label:
                                                                    t(
                                                                      "tasks.undo",
                                                                    ),
                                                                  onClick:
                                                                    () => {
                                                                      void saveTaskView(
                                                                        {
                                                                          ...snapshot,
                                                                          id: crypto.randomUUID(),
                                                                          revision: 0,
                                                                        },
                                                                        sub.host
                                                                          .client,
                                                                      );
                                                                    },
                                                                },
                                                              },
                                                            );
                                                          })
                                                          .catch(
                                                            (err: Error) =>
                                                              toast.error(
                                                                err.message,
                                                              ),
                                                          );
                                                      }}
                                                    >
                                                      <Trash2 className="size-3.5" />
                                                      <span>
                                                        {t("tasks.deleteView")}
                                                      </span>
                                                    </DropdownMenuItem>
                                                  </DropdownMenuContent>
                                                </DropdownMenu>
                                              )}
                                            </div>
                                          );
                                        }}
                                      </TaskSidebarItems>
                                    )}

                                    {canMutateHost && (
                                      <li>
                                        <Button
                                          type="button"
                                          variant="ghost"
                                          className="sidebar-nav-item task-project-add-row"
                                          onClick={(event) => {
                                            createTrigger.current =
                                              event.currentTarget;
                                            setSubItemDialog({
                                              open: true,
                                              host,
                                              project,
                                              initialKind: "note",
                                            });
                                          }}
                                        >
                                          <Plus
                                            className="task-nav-child-icon"
                                            aria-hidden="true"
                                          />
                                          <span className="truncate">
                                            {t(
                                              "tasks.projectTree.addSubItemInline",
                                            )}
                                          </span>
                                        </Button>
                                      </li>
                                    )}
                                  </ul>
                                )}
                              </div>
                            );
                          }}
                        </TaskSidebarItems>
                      </ul>
                    )}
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
                  </div>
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
                        const hostProjects = hostData?.projects ?? [];
                        const projectNamesLower = new Set(
                          hostProjects.map((p) => p.name.trim().toLowerCase()),
                        );
                        const freeNoteList = (hostData?.notes ?? []).filter(
                          (n) =>
                            n.state !== "active" ||
                            !n.project ||
                            !projectNamesLower.has(
                              n.project.trim().toLowerCase(),
                            ),
                        );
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
                                  notes={freeNoteList}
                                  projects={hostProjects}
                                  readOnly={!canCreateHere}
                                  currentId={
                                    section === "note" &&
                                    activeNoteHost.id === host.id
                                      ? activeNoteId
                                      : undefined
                                  }
                                  onOpen={(noteId) => openNote(host.id, noteId)}
                                  onAssignedToProject={(proj, noteId) => {
                                    setGroupOpen("projects", true);
                                    setExpandedProjects((prev) => ({
                                      ...prev,
                                      [`${host.id}::${proj.id}`]: true,
                                    }));
                                    if (
                                      section === "note" &&
                                      activeNoteId === noteId
                                    ) {
                                      setSelectedNote({
                                        hostId: host.id,
                                        noteId,
                                      });
                                    }
                                  }}
                                />
                              </HostProvider>
                            )}
                          </div>
                        );
                      })}
                    </div>
                  ) : activeHosts.length === 1 ? (() => {
                    const onlyHost = activeHosts[0];
                    const hostData = dataByHost.get(onlyHost.id);
                    const hostProjects = hostData?.projects ?? [];
                    const projectNamesLower = new Set(
                      hostProjects.map((p) => p.name.trim().toLowerCase()),
                    );
                    const freeNotes = (hostData?.notes ?? []).filter(
                      (n) =>
                        n.state !== "active" ||
                        !n.project ||
                        !projectNamesLower.has(n.project.trim().toLowerCase()),
                    );
                    return (
                      <HostProvider host={onlyHost}>
                        <TaskNoteList
                          scopeKey={onlyHost.id}
                          notes={freeNotes}
                          projects={hostProjects}
                          readOnly={!canWriteNotesOnHost(onlyHost)}
                          currentId={
                            section === "note" ? activeNoteId : undefined
                          }
                          onOpen={(noteId) => openNote(onlyHost.id, noteId)}
                          onAssignedToProject={(proj) => {
                            setGroupOpen("projects", true);
                            setExpandedProjects((prev) => ({
                              ...prev,
                              [`${onlyHost.id}::${proj.id}`]: true,
                            }));
                          }}
                        />
                      </HostProvider>
                    );
                  })() : null,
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
                  projects={
                    dataByHost.get(selectedSourceEntry.host.id)?.projects ?? []
                  }
                  visible={visible}
                  showHostBadge={showHostBadge}
                />
              </HostProvider>
            ) : (
              <Loading />
            )
          ) : showReview ? (
            <>
              <TaskGlobalReview
                tasks={aggregated.tasks}
                projects={aggregated.projects}
                nowMs={nowMs}
                search={search}
                onOpenTask={(task, trigger) =>
                  openBoardTask(
                    {
                      hostId: task.hostId,
                      id: task.id,
                      record: task.record,
                      noteId: task.noteId,
                    },
                    trigger,
                  )
                }
                onOpenChat={onOpenChat}
                onOpenProject={(hostId, projectId) =>
                  openProjectSubItem(hostId, projectId, "requirements")
                }
              />
              {visible && boardTask && (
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
                      boardTaskHostData?.agentMetricsMap ?? boardAgentMetricsMap
                    }
                    reminderSettings={
                      boardTaskHostData?.reminderSettings ??
                      boardReminderSettings
                    }
                    onClose={() => closeBoardTask()}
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
              )}
            </>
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
                projectContext={boardProjectContext}
                configuredProjects={boardProjects}
                name={
                  activePreset
                    ? t("tasks.focus.active")
                    : (selectedViewEntry?.view.name ??
                        boardProjectContext?.subItemName ??
                        t("tasks.allView"))
                }
                consumingOnly={activePreset}
                tasks={boardTasks}
                drafts={EMPTY_TASK_DRAFTS}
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
                          projectId: selectedViewEntry.view.projectId,
                          display:
                            selectedViewEntry.view.display ||
                            getBoardDisplayMode(boardViewKey),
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
                        sort: boardView.sort,
                        filters: boardView.filters,
                        quickFilter: boardView.quickFilter,
                        revision:
                          boardEdits?.revision ??
                          selectedViewEntry.view.revision,
                      },
                    });
                  } else {
                    const targetHost =
                      selectedProjectEntry?.host ??
                      onlineActiveHosts.find((h) => !h.isRemote) ??
                      onlineActiveHosts[0];
                    if (targetHost) {
                      setViewDialog({
                        mode: "saveAs",
                        from: boardView,
                        hostId: targetHost.id,
                        projectId: selectedProjectEntry?.project.id,
                        display:
                          boardProjectContext?.lockedDisplay ??
                          getBoardDisplayMode(boardViewKey),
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
                projects={dataByHost.get(targetHost.id)?.projects ?? []}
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
                    projectId: viewDialog.projectId,
                    display: viewDialog.display,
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
                if (saved.projectId) {
                  openProjectSubItem(
                    targetHost.id,
                    saved.projectId,
                    "view",
                    saved.id,
                  );
                } else {
                  openBoard({ hostId: targetHost.id, id: saved.id });
                }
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

        {visible && projectDialog.open && (() => {
          const targetHost =
            registry.getHost(projectDialog.hostId) ??
            onlineActiveHosts[0] ??
            primaryActiveHost;
          const targetData = dataByHost.get(targetHost.id);
          return (
            <HostProvider host={targetHost}>
              <ProjectDialog
                open={projectDialog.open}
                onOpenChange={(open) =>
                  setProjectDialog((prev) => ({ ...prev, open }))
                }
                project={projectDialog.project}
                agents={targetData?.agents ?? []}
                homeDir={targetData?.homeDir ?? ""}
                onSaved={(saved) => {
                  openProjectSubItem(targetHost.id, saved.id, "requirements");
                }}
                onDeleted={(removedId) => {
                  if (
                    projectSelection?.hostId === targetHost.id &&
                    projectSelection?.projectId === removedId
                  ) {
                    openBoard();
                  }
                }}
              />
            </HostProvider>
          );
        })()}

        {visible && subItemDialog?.open && (
          <ProjectSubItemDialog
            open={subItemDialog.open}
            projectName={subItemDialog.project.name}
            initialKind={subItemDialog.initialKind}
            onClose={() => setSubItemDialog(undefined)}
            onCloseAutoFocus={restoreCreateFocus}
            onCreate={async (input: ProjectSubItemCreateInput) => {
              const { host: targetHost, project } = subItemDialog;
              if (input.kind === "note") {
                const created = await createTaskNote(
                  {
                    id: crypto.randomUUID(),
                    title: input.name,
                    project: project.name,
                  },
                  targetHost.client,
                );
                void targetHost.client.invalidateQueries({
                  queryKey: taskNotesQuery.queryKey,
                });
                openNote(targetHost.id, created.id);
                return;
              }
              const viewId = crypto.randomUUID();
              const statusFilter =
                input.scope === "cancelled"
                  ? ["cancelled"]
                  : input.scope === "all"
                    ? ["todo", "running", "attention", "review", "done", "cancelled"]
                    : undefined;
              const saved = await saveTaskView(
                {
                  id: viewId,
                  name: input.name,
                  projectId: project.id,
                  display: input.kind,
                  group: input.group,
                  sort: "deadline",
                  filters: {
                    project: [project.name],
                    ...(statusFilter ? { status: statusFilter } : {}),
                  },
                  revision: 0,
                },
                targetHost.client,
              );
              setBoardDisplayMode(
                boardViewStorageKey({
                  viewId: `${targetHost.id}:${saved.id}`,
                }),
                input.kind,
              );
              openProjectSubItem(targetHost.id, project.id, "view", saved.id);
            }}
          />
        )}

        {visible && renamingNote && (
          <TaskLabelDialog
            title={t("tasks.renameNote")}
            label={t("tasks.noteTitle")}
            initialValue={renamingNote.note.title}
            onClose={() => setRenamingNote(undefined)}
            onSave={async (nextTitle) => {
              await renameTaskNote(
                renamingNote.note,
                nextTitle,
                renamingNote.host.client,
              );
            }}
          />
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
