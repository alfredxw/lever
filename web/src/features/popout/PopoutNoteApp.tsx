import {
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  ArrowUpRight,
  FileText,
  PanelRightClose,
  PanelRightOpen,
  Plus,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { clearPeerCache } from "@/api/client";
import {
  createHostRuntime,
  HostProvider,
  HostRegistryProvider,
  LOCAL_HOST_ID,
  useHost,
  useHostRegistry,
  type HostRuntime,
} from "@/api/hostContext";
import {
  hasDirectoryOverview,
  preparePeerOverview,
  shouldApplyDirectoryOverview,
} from "@/api/peerTransport";
import type { Overview, TaskExecution } from "@/api/types.gen";
import { ErrorNotice, Loading } from "@/components/common";
import { Button } from "@/components/ui/button";
import { ToolbarButton } from "@/components/ui/toolbar-button";
import { HtmlPreviewHost } from "@/features/chat/HtmlPreview";
import {
  ImagePreview,
  ImagePreviewProvider,
} from "@/features/chat/ImagePreview";
import { useNodeDirectory } from "@/features/nodes/NodeDirectory";
import type { NodeOverview } from "@/features/nodes/nodes";
import type { ConversationLinkAttrs } from "@/features/tasks/ConversationLinkView";
import {
  resolveTaskNoteId,
  taskNoteQuery,
  taskNotesQuery,
} from "@/features/tasks/noteQueries";
import {
  useBoardTasks,
  type BoardTask,
} from "@/features/tasks/taskBoardModel";
import { TaskLabelDialog } from "@/features/tasks/TaskLabelDialog";
import { TaskNoteList } from "@/features/tasks/TaskNoteList";
import { TaskNotePane } from "@/features/tasks/TaskNotePane";
import { useTaskActivity } from "@/features/tasks/taskWorkflow";
import {
  clearClientNoteDrafts,
  createTaskNote,
  saveTaskNote,
  useTaskDraftSummaries,
  useUnsavedTaskWarning,
} from "@/features/tasks/useTaskNote";
import "@/features/tasks/tasks.css";
import { openNotePopout } from "./openPopout";
import {
  buildNotePopoutTarget,
  notePopoutKey,
  parseNotePopoutLocation,
} from "./popoutModel";
import { PopoutShell } from "./PopoutShell";
import {
  focusMainWindowTarget,
  useOpenAuxiliaryKeys,
  useRegisterPopoutPresence,
} from "./popoutSync";

const noNodes: NodeOverview[] = [];

function PopoutNoteWorkspace({
  initialNoteId,
  initialTitle,
  remoteHostName,
}: {
  initialNoteId: string;
  initialTitle?: string;
  remoteHostName?: string;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const registry = useHostRegistry();
  const [noteId, setNoteId] = useState(initialNoteId);
  const [listOpen, setListOpen] = useState(false);
  const [creating, setCreating] = useState(false);
  const createTrigger = useRef<HTMLButtonElement>(null);
  const openAuxKeys = useOpenAuxiliaryKeys(true);

  useEffect(() => {
    setNoteId(initialNoteId);
  }, [initialNoteId]);

  useUnsavedTaskWarning();

  const online = !host.isRemote || host.capabilities.online;
  const readOnly = host.isRemote && Boolean(host.node?.readOnlyFs);
  const overview = registry.overviews.get(host.id)?.data;
  const agents = overview?.agents ?? [];
  const chats = overview?.chats ?? [];
  const projects = overview?.projects ?? [];

  const notes = useQuery({
    ...taskNotesQuery,
    enabled: online,
  });
  const drafts = useTaskDraftSummaries(host.client);
  const resolvedId = resolveTaskNoteId(notes.data, noteId, drafts.has(noteId));
  const activeId = resolvedId || noteId;
  const noteQuery = useQuery({
    ...taskNoteQuery(activeId),
    enabled: online && !!activeId,
  });
  const activeDraft = drafts.get(activeId);
  const activeSummary = notes.data?.find((item) => item.id === activeId);
  const liveTitle =
    (
      activeDraft?.note.title ??
      noteQuery.data?.title ??
      activeSummary?.title ??
      initialTitle ??
      ""
    ).trim() || t("tasks.note");

  const { executions, workflows, runQuery, workflowQuery } =
    useTaskActivity(online);
  const { issuesById } = useBoardTasks({
    visible: online,
    notes: notes.data ?? [],
    agents,
    executions,
    workflows,
  });

  const currentKey = activeId ? notePopoutKey(host.id, activeId) : undefined;
  const currentTarget = activeId
    ? buildNotePopoutTarget({
        noteId: activeId,
        hostId: host.isRemote ? host.id : undefined,
        title: liveTitle,
      })
    : null;
  useRegisterPopoutPresence(currentKey, currentTarget?.path);

  const remoteNodeId = host.isRemote ? host.id : undefined;

  function switchNote(nextId: string) {
    if (!nextId || nextId === activeId) return;
    const nextKey = notePopoutKey(host.id, nextId);
    if (nextKey !== currentKey && openAuxKeys.has(nextKey)) {
      const nextSummary = notes.data?.find((item) => item.id === nextId);
      void openNotePopout({
        noteId: nextId,
        hostId: remoteNodeId,
        title: nextSummary?.title,
        client: host.client,
      }).catch((error) => {
        toast.error(error instanceof Error ? error.message : String(error));
      });
      return;
    }
    if (activeId) {
      void saveTaskNote(activeId, host.client).catch(() => {});
    }
    setNoteId(nextId);
    const nextTarget = buildNotePopoutTarget({
      noteId: nextId,
      hostId: remoteNodeId,
    });
    if (nextTarget) {
      try {
        history.replaceState(null, "", nextTarget.path);
      } catch {
        // Ignore history errors.
      }
    }
  }

  function openInMain(target: Parameters<typeof focusMainWindowTarget>[0]) {
    void focusMainWindowTarget(target).catch((error) => {
      toast.error(error instanceof Error ? error.message : String(error));
    });
  }

  function handleOpenConversation(target: ConversationLinkAttrs) {
    const data = host.client.getQueryData<Overview>(["overview"]) ?? overview;
    const session = data?.conversations.find((item) => item.id === target.id);
    const chatId = session?.chatId || target.chatId;
    if (!chatId) {
      toast.info(t("composer.sourceUnavailable"));
      return;
    }
    openInMain({
      chatId,
      topicId:
        session?.kind === "topic" || (!session && target.kind === "topic")
          ? target.id
          : undefined,
      runId: target.runId || undefined,
      nodeId: remoteNodeId,
    });
  }

  function handleOpenChat(execution: TaskExecution) {
    openInMain({
      chatId: execution.chatId,
      topicId: execution.topic ? execution.sessionId : undefined,
      runId: execution.runId || undefined,
      nodeId: remoteNodeId,
    });
  }

  function handleOpenRun(run: {
    chatId: string;
    sessionId?: string;
    runId: string;
    topic?: boolean;
  }) {
    openInMain({
      chatId: run.chatId,
      topicId: run.topic ? run.sessionId : undefined,
      runId: run.runId || undefined,
      nodeId: remoteNodeId,
    });
  }

  function handleOpenPromotedIssue(issue: BoardTask) {
    openInMain({
      kind: "task",
      taskId: issue.id,
      nodeId: remoteNodeId,
    });
  }

  const failedActivity = runQuery.error
    ? runQuery
    : workflowQuery.error
      ? workflowQuery
      : undefined;

  return (
    <PopoutShell
      title={liveTitle}
      icon={<FileText aria-hidden="true" />}
      leading={
        remoteHostName ? (
          <span
            className="popout-host-badge"
            title={remoteHostName}
          >
            {remoteHostName}
          </span>
        ) : undefined
      }
      actions={
        <>
          {activeId && (
            <ToolbarButton
              type="button"
              label={t("popout.revealInMainWindow")}
              onClick={() =>
                openInMain({
                  kind: "note",
                  noteId: activeId,
                  nodeId: remoteNodeId,
                })
              }
            >
              <ArrowUpRight />
            </ToolbarButton>
          )}
          <ToolbarButton
            type="button"
            label={t(listOpen ? "tasks.hideNoteList" : "tasks.showNoteList")}
            active={listOpen}
            onClick={() => setListOpen((prev) => !prev)}
          >
            {listOpen ? <PanelRightClose /> : <PanelRightOpen />}
          </ToolbarButton>
        </>
      }
    >
      <HtmlPreviewHost>
        <ImagePreviewProvider>
          <div className="popout-note-layout">
            <div className="popout-note-main tasks-content">
              {!online && remoteHostName && (
                <div className="task-note-readonly-banner">
                  {remoteHostName} · {t("hub.device.status.offline")}
                </div>
              )}
              {online && readOnly && remoteHostName && (
                <div className="task-note-readonly-banner">
                  {remoteHostName} · {t("hub.devices.readOnly")}
                </div>
              )}
              <TaskNotePane
                id={activeId}
                notes={notes}
                visible
                inPopout
                agents={agents}
                chats={chats}
                executions={executions}
                workflows={workflows}
                issuesById={issuesById}
                onOpenNote={switchNote}
                onOpenPromotedIssue={handleOpenPromotedIssue}
                onOpenConversation={handleOpenConversation}
                onOpenChat={(exec) => handleOpenChat(exec)}
                onOpenRun={(run) => handleOpenRun(run)}
                empty={
                  <div className="task-notes-empty">
                    {online && !readOnly ? (
                      <Button
                        ref={createTrigger}
                        variant="outline"
                        onClick={() => setCreating(true)}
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
              {failedActivity && (
                <ErrorNotice
                  error={failedActivity.error}
                  retry={() => void failedActivity.refetch()}
                />
              )}
            </div>
            {listOpen && (
              <aside
                className="popout-note-sidebar"
                aria-label={t("tasks.notes")}
              >
                <div className="file-sidebar">
                  <div className="file-sidebar-heading">
                    <span>{t("tasks.notes")}</span>
                    {online && !readOnly && (
                      <ToolbarButton
                        ref={createTrigger}
                        label={t("tasks.newNote")}
                        onClick={() => setCreating(true)}
                      >
                        <Plus />
                      </ToolbarButton>
                    )}
                  </div>
                  <div className="file-sidebar-scroll">
                    <TaskNoteList
                      notes={notes.data ?? []}
                      projects={projects}
                      currentId={activeId}
                      readOnly={readOnly}
                      onOpen={switchNote}
                    />
                  </div>
                </div>
              </aside>
            )}
          </div>
          <ImagePreview />
          {creating && (
            <TaskLabelDialog
              title={t("tasks.newNote")}
              label={t("tasks.noteTitle")}
              saveLabel={t("tasks.create")}
              onClose={() => setCreating(false)}
              onCloseAutoFocus={(event) => {
                event.preventDefault();
                createTrigger.current?.focus({ preventScroll: true });
              }}
              onSave={async (title, id) => {
                const created = await createTaskNote({ id, title }, host.client);
                switchNote(created.id);
              }}
            />
          )}
        </ImagePreviewProvider>
      </HtmlPreviewHost>
    </PopoutShell>
  );
}

function RemoteNotePopoutBridge({
  hostId,
  noteId,
  title,
}: {
  hostId: string;
  noteId: string;
  title?: string;
}) {
  const { t } = useTranslation();
  const nodeDirectory = useNodeDirectory(true);
  const directoryEntries = nodeDirectory.data ?? noNodes;
  const entry = directoryEntries.find((item) => item.node.nodeId === hostId);
  const remoteHostRef = useRef<HostRuntime | null>(null);

  const remoteHost = useMemo(() => {
    if (!entry) return null;
    if (!remoteHostRef.current || remoteHostRef.current.id !== entry.node.nodeId) {
      if (remoteHostRef.current) {
        clearClientNoteDrafts(remoteHostRef.current.client);
        clearPeerCache(remoteHostRef.current.client);
        remoteHostRef.current.client.clear();
      }
      const created = createHostRuntime({
        id: entry.node.nodeId,
        node: entry.node,
        route: entry.route,
        rttMs: entry.rttMs,
        spaceId: "",
        diagnostics: {
          accessMode: entry.accessMode,
          cloudManaged: entry.cloudManaged,
          lastRoute: entry.lastRoute,
          disconnectStage: entry.disconnectStage,
          disconnectReason: entry.disconnectReason,
          lastSeenAt: entry.lastSeenAt,
          lastSyncedAt: entry.lastSyncedAt,
          sshHost: entry.sshHost,
          canWakeSsh: entry.canWakeSsh,
        },
      });
      if (hasDirectoryOverview(entry)) {
        created.client.setQueryData(
          ["overview"],
          preparePeerOverview(entry, entry.node, created.client),
        );
      }
      remoteHostRef.current = created;
    }
    return remoteHostRef.current;
  }, [entry]);

  useLayoutEffect(() => {
    if (!entry || !remoteHost) return;
    const isTransientReconnect =
      !entry.node.online &&
      Boolean(entry.lastRoute || remoteHost.capabilities.online) &&
      entry.disconnectStage !== "revoked" &&
      entry.disconnectStage !== "denied" &&
      entry.disconnectStage !== "host_offline" &&
      entry.disconnectStage !== "cloud_auth_expired";
    remoteHost.updateDescriptor(
      entry.node,
      entry.route,
      entry.rttMs,
      "",
      isTransientReconnect,
      {
        accessMode: entry.accessMode,
        cloudManaged: entry.cloudManaged,
        lastRoute: entry.lastRoute,
        disconnectStage: entry.disconnectStage,
        disconnectReason: entry.disconnectReason,
        lastSeenAt: entry.lastSeenAt,
        lastSyncedAt: entry.lastSyncedAt,
        sshHost: entry.sshHost,
        canWakeSsh: entry.canWakeSsh,
      },
    );
    if (hasDirectoryOverview(entry)) {
      const overviewQuery = remoteHost.client
        .getQueryCache()
        .find({ queryKey: ["overview"] });
      const previous = overviewQuery?.state.data as Overview | undefined;
      if (shouldApplyDirectoryOverview(previous, entry, overviewQuery?.state)) {
        const wasInvalidated = overviewQuery?.state.isInvalidated ?? false;
        remoteHost.client.setQueryData(
          ["overview"],
          preparePeerOverview(entry, entry.node, remoteHost.client),
        );
        if (wasInvalidated && overviewQuery) {
          overviewQuery.setState({ isInvalidated: true });
        }
      }
    }
  }, [entry, remoteHost]);

  useEffect(
    () => () => {
      const host = remoteHostRef.current;
      if (!host) return;
      clearClientNoteDrafts(host.client);
      clearPeerCache(host.client);
      host.client.clear();
      remoteHostRef.current = null;
    },
    [],
  );

  const hosts = useMemo<readonly HostRuntime[]>(
    () => (remoteHost ? [remoteHost] : []),
    [remoteHost],
  );

  if (nodeDirectory.isPending && !remoteHost) {
    return (
      <PopoutShell
        title={title || t("tasks.note")}
        icon={<FileText aria-hidden="true" />}
      >
        <Loading />
      </PopoutShell>
    );
  }

  if (!remoteHost || !entry) {
    return (
      <PopoutShell
        title={title || t("tasks.note")}
        icon={<FileText aria-hidden="true" />}
      >
        <div className="p-6">
          <ErrorNotice
            error={nodeDirectory.error ?? t("hub.device.status.offline")}
            retry={() => void nodeDirectory.refetch()}
          />
        </div>
      </PopoutShell>
    );
  }

  const hostName = entry.node.name?.trim() || entry.node.nodeId;

  return (
    <HostRegistryProvider
      hosts={hosts}
      localHost={null}
      nodeDirectory={directoryEntries}
      nodeDirectoryLoaded={nodeDirectory.isSuccess}
    >
      <HostProvider host={remoteHost}>
        <PopoutNoteWorkspace
          initialNoteId={noteId}
          initialTitle={title}
          remoteHostName={hostName}
        />
      </HostProvider>
    </HostRegistryProvider>
  );
}

export function PopoutNoteApp() {
  const { t } = useTranslation();
  const localClient = useQueryClient();
  const [search, setSearch] = useState(() => location.search);
  const parsed = useMemo(() => parseNotePopoutLocation(search), [search]);
  const [localHost] = useState(() =>
    createHostRuntime({ id: LOCAL_HOST_ID, client: localClient }),
  );
  const localHosts = useMemo<readonly HostRuntime[]>(
    () => [localHost],
    [localHost],
  );

  useEffect(() => {
    const onPopState = () => setSearch(location.search);
    window.addEventListener("popstate", onPopState);
    return () => window.removeEventListener("popstate", onPopState);
  }, []);

  if (!parsed) {
    return (
      <PopoutShell
        title={t("tasks.note")}
        icon={<FileText aria-hidden="true" />}
      >
        <div className="p-6">
          <ErrorNotice error={t("tasks.notesDirectoryUnavailable")} />
        </div>
      </PopoutShell>
    );
  }

  if (parsed.hostId) {
    return (
      <RemoteNotePopoutBridge
        hostId={parsed.hostId}
        noteId={parsed.noteId}
        title={parsed.title}
      />
    );
  }

  return (
    <HostRegistryProvider
      hosts={localHosts}
      localHost={localHost}
      nodeDirectory={noNodes}
      nodeDirectoryLoaded
    >
      <HostProvider host={localHost}>
        <PopoutNoteWorkspace
          initialNoteId={parsed.noteId}
          initialTitle={parsed.title}
        />
      </HostProvider>
    </HostRegistryProvider>
  );
}
