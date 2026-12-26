import {
  useEffect,
  useRef,
  useState,
  type KeyboardEvent,
  type RefObject,
} from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  AlertCircle,
  AppWindow,
  Archive,
  Bookmark,
  ChevronRight,
  Ellipsis,
  FileText,
  Folder,
  FolderOutput,
  NotebookPen,
  Pin,
  PinOff,
  RotateCcw,
  Trash2,
} from "lucide-react";
import { ContextMenu, Slot } from "radix-ui";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  HostProvider,
  useHost,
  type HostId,
  type HostRuntime,
} from "@/api/hostContext";
import type {
  Project,
  TaskNoteState,
  TaskNoteSummary,
  WorksOrganizationSettings,
} from "@/api/types.gen";
import { ErrorNotice } from "@/components/common";
import { Button } from "@/components/ui/button";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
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
import { Input } from "@/components/ui/input";
import { canOpenNotePopout, openNotePopout } from "@/features/popout/openPopout";
import { TaskSidebarItems, type TaskDragTrigger } from "./TaskSidebar";
import { bookmarkNoteQuery, draftNoteQuery } from "./noteQueries";
import {
  emptyWorksOrganization,
  reorderTieredItems,
  saveWorksOrganization,
  sortByPinnedAndOrder,
  togglePinnedId,
  worksOrganizationQuery,
} from "./worksOrganization";
import {
  renameTaskNote,
  setBookmarkNote,
  setDraftNote,
  setTaskNoteProject,
  setTaskNoteState,
  useTaskDraftSummaries,
} from "./useTaskNote";

const noteGroups = [
  { state: "archived", label: "common.archived", icon: Archive },
  { state: "deleted", label: "tasks.recentlyDeleted", icon: Trash2 },
] as const;

function openNoteMenu(event: KeyboardEvent<HTMLButtonElement>) {
  if (event.key !== "ContextMenu" && !(event.shiftKey && event.key === "F10"))
    return;
  event.preventDefault();
  const trigger = event.currentTarget;
  const { left, bottom } = trigger.getBoundingClientRect();
  trigger.dispatchEvent(
    new MouseEvent("contextmenu", {
      bubbles: true,
      cancelable: true,
      clientX: left,
      clientY: bottom,
    }),
  );
}

export type NoteArchiveGroupReveal = {
  state: "archived" | "deleted";
  nonce: number;
};

export function TaskNoteList({
  notes,
  projects = [],
  currentId,
  scopeKey,
  readOnly = false,
  loading = false,
  revealGroup,
  onOpen,
  onAssignedToProject,
}: {
  notes: TaskNoteSummary[];
  projects?: readonly Project[];
  currentId?: string;
  scopeKey?: string;
  readOnly?: boolean;
  loading?: boolean;
  revealGroup?: NoteArchiveGroupReveal;
  onOpen: (id: string) => void;
  onAssignedToProject?: (project: Project, noteId: string) => void;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const drafts = useTaskDraftSummaries();
  const container = useRef<HTMLDivElement>(null);
  const [archiveOpen, setArchiveOpen] = useState(false);
  const [deletedOpen, setDeletedOpen] = useState(false);
  const [deleting, setDeleting] = useState<{
    note: TaskNoteSummary;
    title: string;
    trigger: HTMLButtonElement | null;
  }>();
  const archiveSelection = notes.find(
    (note) => note.id === currentId && note.state === "archived",
  )?.id;
  useEffect(() => {
    if (archiveSelection) setArchiveOpen(true);
  }, [archiveSelection]);
  useEffect(() => {
    if (!revealGroup) return;
    if (revealGroup.state === "archived") setArchiveOpen(true);
    else setDeletedOpen(true);
    requestAnimationFrame(() => {
      container.current
        ?.querySelector<HTMLElement>(
          `[data-note-group="${revealGroup.state}"]`,
        )
        ?.scrollIntoView({ block: "nearest" });
    });
  }, [revealGroup]);

  const bookmarkNote = useQuery({ ...bookmarkNoteQuery, retry: false });
  const bookmarkNoteId = bookmarkNote.data?.noteId ?? "";
  const draftNote = useQuery({ ...draftNoteQuery, retry: false });
  const draftNoteId = draftNote.data?.noteId ?? "";
  const orgQuery = useQuery({ ...worksOrganizationQuery, retry: false });
  const organization = orgQuery.data ?? emptyWorksOrganization;
  const pinnedNoteIds = organization.pinnedNoteIds ?? [];
  const noteOrder = organization.noteOrder ?? [];
  const pinnedNoteSet = new Set(pinnedNoteIds);

  const toggleBookmarkNote = useMutation({
    mutationFn: (noteId: string) => setBookmarkNote(noteId, host.client),
    onSuccess: (saved, requested) => {
      toast.success(
        saved.noteId
          ? t("tasks.defaultBookmarkNoteSet")
          : requested
            ? t("tasks.defaultBookmarkNoteSet")
            : t("tasks.defaultBookmarkNoteCleared"),
      );
    },
    onError: (error) => {
      toast.error(error instanceof Error ? error.message : String(error));
    },
  });

  const toggleDraftNote = useMutation({
    mutationFn: (noteId: string) => setDraftNote(noteId, host.client),
    onSuccess: (saved, requested) => {
      toast.success(
        saved.noteId
          ? t("tasks.defaultDraftNoteSet")
          : requested
            ? t("tasks.defaultDraftNoteSet")
            : t("tasks.defaultDraftNoteCleared"),
      );
    },
    onError: (error) => {
      toast.error(error instanceof Error ? error.message : String(error));
    },
  });

  const saveOrganization = useMutation({
    mutationFn: (next: typeof organization) =>
      saveWorksOrganization(next, host.client),
    onError: (error) => {
      toast.error(error instanceof Error ? error.message : String(error));
    },
  });

  const togglePinNote = (noteId: string) => {
    const wasPinned = pinnedNoteSet.has(noteId);
    const nextPinned = togglePinnedId(pinnedNoteIds, noteId);
    saveOrganization.mutate(
      { ...organization, pinnedNoteIds: nextPinned },
      {
        onSuccess: () => {
          toast.success(
            wasPinned ? t("tasks.noteUnpinned") : t("tasks.notePinned"),
          );
        },
      },
    );
  };

  const resetNoteOrder = () => {
    saveOrganization.mutate(
      { ...organization, noteOrder: [] },
      {
        onSuccess: () => {
          toast.success(t("tasks.noteOrderReset"));
        },
      },
    );
  };

  const move = useMutation({
    mutationFn: ({
      note,
      state,
    }: {
      note: TaskNoteSummary;
      state: TaskNoteState;
    }) => setTaskNoteState(note, state, host.client),
    onSuccess: (_, { state }) => {
      if (state === "deleted") setDeleting(undefined);
    },
    onError: (error, { state }) => {
      if (state !== "deleted") toast.error(error.message);
    },
  });

  const moveProject = useMutation({
    mutationFn: ({
      note,
      projectName,
    }: {
      note: TaskNoteSummary;
      projectName: string;
      project?: Project;
    }) => setTaskNoteProject(note, projectName, host.client),
    onSuccess: (saved, { note, project, projectName }) => {
      const prevProject = note.project ?? "";
      if (project) {
        onAssignedToProject?.(project, saved.id);
      }
      toast(
        projectName
          ? t("tasks.projectTree.movedNoteToProject", { project: projectName })
          : t("tasks.projectTree.movedNoteToFree"),
        {
          duration: 8_000,
          action: {
            label: t("tasks.undo"),
            onClick: () => {
              void setTaskNoteProject(
                { ...note, project: projectName },
                prevProject,
                host.client,
              ).catch((err: Error) => toast.error(err.message));
            },
          },
        },
      );
    },
    onError: (error) => {
      toast.error(error instanceof Error ? error.message : String(error));
    },
  });

  const row = (note: TaskNoteSummary, drag?: TaskDragTrigger) => {
    const draft = drafts.get(note.id);
    const title = draft?.note.title ?? note.title;
    return (
      <TaskNoteRow
        note={note}
        projects={projects}
        drag={drag}
        title={title}
        current={currentId === note.id}
        isPinned={note.state === "active" && pinnedNoteSet.has(note.id)}
        isDefaultBookmark={note.state === "active" && bookmarkNoteId === note.id}
        isDefaultDraft={note.state === "active" && draftNoteId === note.id}
        hasCustomOrder={noteOrder.length > 0}
        pending={move.isPending || moveProject.isPending || readOnly}
        unsaved={!!draft?.error}
        onOpen={() => onOpen(note.id)}
        onPopOut={
          note.state !== "deleted" && canOpenNotePopout(note.id)
            ? () => {
                void openNotePopout({
                  noteId: note.id,
                  hostId: host.isRemote ? host.id : undefined,
                  title,
                  client: host.client,
                }).catch((error) => {
                  toast.error(
                    error instanceof Error ? error.message : String(error),
                  );
                });
              }
            : undefined
        }
        onRename={(nextTitle) => renameTaskNote(note, nextTitle, host.client)}
        onAssignProject={(project) =>
          moveProject.mutate({
            note,
            projectName: project.name,
            project,
          })
        }
        onTogglePin={() => togglePinNote(note.id)}
        onResetOrder={resetNoteOrder}
        onToggleDefaultBookmark={() =>
          toggleBookmarkNote.mutate(bookmarkNoteId === note.id ? "" : note.id)
        }
        onToggleDefaultDraft={() =>
          toggleDraftNote.mutate(draftNoteId === note.id ? "" : note.id)
        }
        onMove={(state) => move.mutate({ note, state })}
        onDelete={(trigger) => {
          move.reset();
          setDeleting({
            note,
            title: title.trim() || t("tasks.note"),
            trigger,
          });
        }}
      />
    );
  };

  const activeNotes = sortByPinnedAndOrder(
    notes.filter(
      (note) => note.state !== "archived" && note.state !== "deleted",
    ),
    (note) => note.id,
    pinnedNoteIds,
    noteOrder,
  );
  const archivedNotes = notes.filter((note) => note.state === "archived");
  const deletedNotes = notes.filter((note) => note.state === "deleted");
  const hasUtilityGroups = archivedNotes.length > 0 || deletedNotes.length > 0;

  return (
    <>
      <div className="task-note-list" ref={container}>
        {activeNotes.length > 0 ? (
          <ul className="task-nav-children">
            <TaskSidebarItems
              scope={scopeKey ? `notes:${scopeKey}` : "notes"}
              items={activeNotes}
              preserveInputOrder
              onReorder={
                readOnly
                  ? undefined
                  : (activeId, overId, visibleIds) => {
                      const next = reorderTieredItems({
                        visibleIds,
                        activeId,
                        overId,
                        pinnedIds: pinnedNoteIds,
                        customOrder: noteOrder,
                      });
                      if (!next.changed) return;
                      saveOrganization.mutate({
                        ...organization,
                        pinnedNoteIds: next.pinnedIds,
                        noteOrder: next.customOrder,
                      });
                    }
              }
            >
              {row}
            </TaskSidebarItems>
          </ul>
        ) : !loading ? (
          <p className="task-note-list-empty">
            {t(
              hasUtilityGroups ? "tasks.noActiveNotes" : "tasks.notesEmptyTitle",
            )}
          </p>
        ) : null}
        {hasUtilityGroups && (
          <div className="task-sidebar-utility-footer">
            {noteGroups.map(({ state, label, icon: Icon }) => {
              const items = state === "archived" ? archivedNotes : deletedNotes;
              if (!items.length) return null;
              const open = state === "archived" ? archiveOpen : deletedOpen;
              const setOpen =
                state === "archived" ? setArchiveOpen : setDeletedOpen;
              return (
                <Collapsible key={state} open={open} onOpenChange={setOpen}>
                  <CollapsibleTrigger asChild>
                    <Button
                      variant="ghost"
                      data-note-group={state}
                      className="sidebar-nav-item task-sidebar-utility-trigger"
                    >
                      <Icon
                        className="task-nav-child-icon"
                        aria-hidden="true"
                      />
                      <span className="truncate">{t(label)}</span>
                      <span
                        className="task-sidebar-utility-count tabular-nums"
                        aria-hidden="true"
                      >
                        {items.length}
                      </span>
                      <ChevronRight
                        className="task-sidebar-utility-chevron"
                        aria-hidden="true"
                      />
                    </Button>
                  </CollapsibleTrigger>
                  <CollapsibleContent>
                    <ul className="task-nav-children task-sidebar-utility-list">
                      {items.map((note) => (
                        <li key={note.id}>{row(note)}</li>
                      ))}
                    </ul>
                  </CollapsibleContent>
                </Collapsible>
              );
            })}
          </div>
        )}
      </div>
      {deleting && (
        <Dialog
          open
          onOpenChange={(open) =>
            !open && !move.isPending && setDeleting(undefined)
          }
        >
          <DialogContent
            showCloseButton={false}
            onCloseAutoFocus={(event) => {
              event.preventDefault();
              const target = deleting.trigger?.isConnected
                ? deleting.trigger
                : container.current?.querySelector<HTMLButtonElement>(
                    '[aria-current="page"], .task-nav-parent, .task-sidebar-utility-trigger',
                  );
              target?.focus({ preventScroll: true });
            }}
          >
            <DialogHeader>
              <DialogTitle>{t("tasks.deleteNote")}</DialogTitle>
              <DialogDescription>
                {t("tasks.deleteNoteConfirm", { name: deleting.title })}
              </DialogDescription>
            </DialogHeader>
            {!!move.error && <ErrorNotice error={move.error} />}
            <DialogFooter>
              <Button
                variant="ghost"
                disabled={move.isPending}
                onClick={() => setDeleting(undefined)}
              >
                {t("common.cancel")}
              </Button>
              <Button
                variant="destructive"
                disabled={move.isPending}
                onClick={() =>
                  move.mutate({ note: deleting.note, state: "deleted" })
                }
              >
                {t("tasks.deleteNote")}
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      )}
    </>
  );
}

export type MultiHostNoteEntry = {
  id: string;
  host: HostRuntime;
  hostName: string;
  note: TaskNoteSummary;
  projects: readonly Project[];
  readOnly: boolean;
  organization: WorksOrganizationSettings;
};

type PendingNoteDelete = {
  host: HostRuntime;
  note: TaskNoteSummary;
  title: string;
  trigger: HTMLButtonElement | null;
};

function NoteDeleteDialog({
  deleting,
  fallbackContainer,
  onCancel,
  onDone,
}: {
  deleting?: PendingNoteDelete;
  fallbackContainer: RefObject<HTMLElement | null>;
  onCancel: () => void;
  onDone: () => void;
}) {
  const { t } = useTranslation();
  const remove = useMutation({
    mutationFn: (target: PendingNoteDelete) =>
      setTaskNoteState(target.note, "deleted", target.host.client),
    onSuccess: () => onDone(),
  });

  useEffect(() => {
    if (deleting) remove.reset();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [deleting?.host.id, deleting?.note.id]);

  if (!deleting) return null;
  return (
    <Dialog
      open
      onOpenChange={(open) => !open && !remove.isPending && onCancel()}
    >
      <DialogContent
        showCloseButton={false}
        onCloseAutoFocus={(event) => {
          event.preventDefault();
          const target = deleting.trigger?.isConnected
            ? deleting.trigger
            : fallbackContainer.current?.querySelector<HTMLButtonElement>(
                '[aria-current="page"], .task-nav-parent, .task-sidebar-utility-trigger',
              );
          target?.focus({ preventScroll: true });
        }}
      >
        <DialogHeader>
          <DialogTitle>{t("tasks.deleteNote")}</DialogTitle>
          <DialogDescription>
            {t("tasks.deleteNoteConfirm", { name: deleting.title })}
          </DialogDescription>
        </DialogHeader>
        {!!remove.error && <ErrorNotice error={remove.error} />}
        <DialogFooter>
          <Button
            variant="ghost"
            disabled={remove.isPending}
            onClick={onCancel}
          >
            {t("common.cancel")}
          </Button>
          <Button
            variant="destructive"
            disabled={remove.isPending}
            onClick={() => remove.mutate(deleting)}
          >
            {t("tasks.deleteNote")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function MultiHostNoteEntryRow({
  entry,
  drag,
  current,
  showHostBadge,
  onOpen,
  onAssignedToProject,
  onRequestDelete,
}: {
  entry: MultiHostNoteEntry;
  drag?: TaskDragTrigger;
  current: boolean;
  showHostBadge: boolean;
  onOpen: () => void;
  onAssignedToProject?: (project: Project, noteId: string) => void;
  onRequestDelete: (target: PendingNoteDelete) => void;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const drafts = useTaskDraftSummaries();
  const bookmarkNote = useQuery({ ...bookmarkNoteQuery, retry: false });
  const bookmarkNoteId = bookmarkNote.data?.noteId ?? "";
  const draftNote = useQuery({ ...draftNoteQuery, retry: false });
  const draftNoteId = draftNote.data?.noteId ?? "";
  const orgQuery = useQuery({ ...worksOrganizationQuery, retry: false });
  const organization = orgQuery.data ?? entry.organization ?? emptyWorksOrganization;
  const pinnedNoteIds = organization.pinnedNoteIds ?? [];
  const noteOrder = organization.noteOrder ?? [];
  const isPinned =
    entry.note.state === "active" && pinnedNoteIds.includes(entry.note.id);

  const toggleBookmarkNote = useMutation({
    mutationFn: (noteId: string) => setBookmarkNote(noteId, host.client),
    onSuccess: (saved, requested) => {
      toast.success(
        saved.noteId
          ? t("tasks.defaultBookmarkNoteSet")
          : requested
            ? t("tasks.defaultBookmarkNoteSet")
            : t("tasks.defaultBookmarkNoteCleared"),
      );
    },
    onError: (error) => {
      toast.error(error instanceof Error ? error.message : String(error));
    },
  });

  const toggleDraftNote = useMutation({
    mutationFn: (noteId: string) => setDraftNote(noteId, host.client),
    onSuccess: (saved, requested) => {
      toast.success(
        saved.noteId
          ? t("tasks.defaultDraftNoteSet")
          : requested
            ? t("tasks.defaultDraftNoteSet")
            : t("tasks.defaultDraftNoteCleared"),
      );
    },
    onError: (error) => {
      toast.error(error instanceof Error ? error.message : String(error));
    },
  });

  const saveOrganization = useMutation({
    mutationFn: (next: WorksOrganizationSettings) =>
      saveWorksOrganization(next, host.client),
    onError: (error) => {
      toast.error(error instanceof Error ? error.message : String(error));
    },
  });

  const move = useMutation({
    mutationFn: (state: TaskNoteState) =>
      setTaskNoteState(entry.note, state, host.client),
    onError: (error) => toast.error(error.message),
  });

  const moveProject = useMutation({
    mutationFn: ({
      projectName,
    }: {
      projectName: string;
      project?: Project;
    }) => setTaskNoteProject(entry.note, projectName, host.client),
    onSuccess: (saved, { project, projectName }) => {
      const prevProject = entry.note.project ?? "";
      if (project) {
        onAssignedToProject?.(project, saved.id);
      }
      toast(
        projectName
          ? t("tasks.projectTree.movedNoteToProject", { project: projectName })
          : t("tasks.projectTree.movedNoteToFree"),
        {
          duration: 8_000,
          action: {
            label: t("tasks.undo"),
            onClick: () => {
              void setTaskNoteProject(
                { ...entry.note, project: projectName },
                prevProject,
                host.client,
              ).catch((err: Error) => toast.error(err.message));
            },
          },
        },
      );
    },
    onError: (error) => {
      toast.error(error instanceof Error ? error.message : String(error));
    },
  });

  const draft = drafts.get(entry.note.id);
  const title = draft?.note.title ?? entry.note.title;

  return (
    <TaskNoteRow
      note={entry.note}
      projects={entry.projects}
      drag={drag}
      title={title}
      hostLabel={showHostBadge ? entry.hostName : undefined}
      current={current}
      isPinned={isPinned}
      isDefaultBookmark={
        entry.note.state === "active" && bookmarkNoteId === entry.note.id
      }
      isDefaultDraft={
        entry.note.state === "active" && draftNoteId === entry.note.id
      }
      hasCustomOrder={noteOrder.length > 0}
      pending={move.isPending || moveProject.isPending || entry.readOnly}
      unsaved={!!draft?.error}
      onOpen={onOpen}
      onPopOut={
        entry.note.state !== "deleted" && canOpenNotePopout(entry.note.id)
          ? () => {
              void openNotePopout({
                noteId: entry.note.id,
                hostId: host.isRemote ? host.id : undefined,
                title,
                client: host.client,
              }).catch((error) => {
                toast.error(
                  error instanceof Error ? error.message : String(error),
                );
              });
            }
          : undefined
      }
      onRename={(nextTitle) => renameTaskNote(entry.note, nextTitle, host.client)}
      onAssignProject={(project) =>
        moveProject.mutate({ projectName: project.name, project })
      }
      onTogglePin={() => {
        const nextPinned = togglePinnedId(pinnedNoteIds, entry.note.id);
        saveOrganization.mutate(
          { ...organization, pinnedNoteIds: nextPinned },
          {
            onSuccess: () => {
              toast.success(
                isPinned ? t("tasks.noteUnpinned") : t("tasks.notePinned"),
              );
            },
          },
        );
      }}
      onResetOrder={() => {
        saveOrganization.mutate(
          { ...organization, noteOrder: [] },
          {
            onSuccess: () => {
              toast.success(t("tasks.noteOrderReset"));
            },
          },
        );
      }}
      onToggleDefaultBookmark={() =>
        toggleBookmarkNote.mutate(
          bookmarkNoteId === entry.note.id ? "" : entry.note.id,
        )
      }
      onToggleDefaultDraft={() =>
        toggleDraftNote.mutate(
          draftNoteId === entry.note.id ? "" : entry.note.id,
        )
      }
      onMove={(state) => move.mutate(state)}
      onDelete={(trigger) =>
        onRequestDelete({
          host: entry.host,
          note: entry.note,
          title: title.trim() || t("tasks.note"),
          trigger,
        })
      }
    />
  );
}

export function MultiHostActiveNotes({
  entries,
  currentHostId,
  currentNoteId,
  showHostBadge = false,
  onOpen,
  onAssignedToProject,
  onReorder,
}: {
  entries: readonly MultiHostNoteEntry[];
  currentHostId?: HostId;
  currentNoteId?: string;
  showHostBadge?: boolean;
  onOpen: (hostId: HostId, noteId: string) => void;
  onAssignedToProject?: (hostId: HostId, project: Project, noteId: string) => void;
  onReorder?: (activeKey: string, overKey: string, visibleKeys: string[]) => void;
}) {
  const listRef = useRef<HTMLUListElement>(null);
  const [deleting, setDeleting] = useState<PendingNoteDelete>();

  if (!entries.length && !deleting) return null;

  return (
    <>
      {entries.length > 0 && (
        <ul className="task-nav-children" ref={listRef}>
          <TaskSidebarItems
            scope="notes:unified"
            items={entries}
            preserveInputOrder
            onReorder={onReorder}
          >
            {(entry, drag) => (
              <HostProvider host={entry.host}>
                <MultiHostNoteEntryRow
                  entry={entry}
                  drag={entry.readOnly ? undefined : drag}
                  current={
                    currentHostId === entry.host.id &&
                    currentNoteId === entry.note.id
                  }
                  showHostBadge={showHostBadge}
                  onOpen={() => onOpen(entry.host.id, entry.note.id)}
                  onAssignedToProject={(project, noteId) =>
                    onAssignedToProject?.(entry.host.id, project, noteId)
                  }
                  onRequestDelete={setDeleting}
                />
              </HostProvider>
            )}
          </TaskSidebarItems>
        </ul>
      )}
      <NoteDeleteDialog
        deleting={deleting}
        fallbackContainer={listRef}
        onCancel={() => setDeleting(undefined)}
        onDone={() => setDeleting(undefined)}
      />
    </>
  );
}

export function MultiHostNoteArchiveFooter({
  entries,
  currentHostId,
  currentNoteId,
  showHostBadge = false,
  revealGroup,
  onOpen,
}: {
  entries: readonly MultiHostNoteEntry[];
  currentHostId?: HostId;
  currentNoteId?: string;
  showHostBadge?: boolean;
  revealGroup?: NoteArchiveGroupReveal;
  onOpen: (hostId: HostId, noteId: string) => void;
}) {
  const { t } = useTranslation();
  const footerRef = useRef<HTMLDivElement>(null);
  const [archiveOpen, setArchiveOpen] = useState(false);
  const [deletedOpen, setDeletedOpen] = useState(false);
  const [deleting, setDeleting] = useState<PendingNoteDelete>();

  const archived = entries.filter((entry) => entry.note.state === "archived");
  const deleted = entries.filter((entry) => entry.note.state === "deleted");

  const activeArchivedKey = archived.find(
    (entry) =>
      entry.host.id === currentHostId && entry.note.id === currentNoteId,
  )?.id;
  useEffect(() => {
    if (activeArchivedKey) setArchiveOpen(true);
  }, [activeArchivedKey]);
  useEffect(() => {
    if (!revealGroup) return;
    if (revealGroup.state === "archived") setArchiveOpen(true);
    else setDeletedOpen(true);
    requestAnimationFrame(() => {
      footerRef.current
        ?.querySelector<HTMLElement>(
          `[data-note-group="${revealGroup.state}"]`,
        )
        ?.scrollIntoView({ block: "nearest" });
    });
  }, [revealGroup]);

  if (!archived.length && !deleted.length && !deleting) return null;

  return (
    <div className="task-sidebar-utility-footer" ref={footerRef}>
      {noteGroups.map(({ state, label, icon: Icon }) => {
        const items = state === "archived" ? archived : deleted;
        if (!items.length) return null;
        const open = state === "archived" ? archiveOpen : deletedOpen;
        const setOpen = state === "archived" ? setArchiveOpen : setDeletedOpen;
        return (
          <Collapsible key={state} open={open} onOpenChange={setOpen}>
            <CollapsibleTrigger asChild>
              <Button
                variant="ghost"
                data-note-group={state}
                className="sidebar-nav-item task-sidebar-utility-trigger"
              >
                <Icon className="task-nav-child-icon" aria-hidden="true" />
                <span className="truncate">{t(label)}</span>
                <span
                  className="task-sidebar-utility-count tabular-nums"
                  aria-hidden="true"
                >
                  {items.length}
                </span>
                <ChevronRight
                  className="task-sidebar-utility-chevron"
                  aria-hidden="true"
                />
              </Button>
            </CollapsibleTrigger>
            <CollapsibleContent>
              <ul className="task-nav-children task-sidebar-utility-list">
                {items.map((entry) => (
                  <li key={entry.id}>
                    <HostProvider host={entry.host}>
                      <MultiHostNoteEntryRow
                        entry={entry}
                        current={
                          currentHostId === entry.host.id &&
                          currentNoteId === entry.note.id
                        }
                        showHostBadge={showHostBadge}
                        onOpen={() => onOpen(entry.host.id, entry.note.id)}
                        onRequestDelete={setDeleting}
                      />
                    </HostProvider>
                  </li>
                ))}
              </ul>
            </CollapsibleContent>
          </Collapsible>
        );
      })}
      <NoteDeleteDialog
        deleting={deleting}
        fallbackContainer={footerRef}
        onCancel={() => setDeleting(undefined)}
        onDone={() => setDeleting(undefined)}
      />
    </div>
  );
}

function TaskNoteRow({
  note,
  projects,
  drag,
  title,
  hostLabel,
  current,
  isPinned,
  isDefaultBookmark,
  isDefaultDraft,
  hasCustomOrder,
  pending,
  unsaved,
  onOpen,
  onPopOut,
  onRename,
  onAssignProject,
  onTogglePin,
  onResetOrder,
  onToggleDefaultBookmark,
  onToggleDefaultDraft,
  onMove,
  onDelete,
}: {
  note: TaskNoteSummary;
  projects: readonly Project[];
  drag?: TaskDragTrigger;
  title: string;
  hostLabel?: string;
  current: boolean;
  isPinned: boolean;
  isDefaultBookmark: boolean;
  isDefaultDraft: boolean;
  hasCustomOrder: boolean;
  pending: boolean;
  unsaved: boolean;
  onOpen: () => void;
  onPopOut?: () => void;
  onRename: (value: string) => Promise<unknown>;
  onAssignProject: (project: Project) => void;
  onTogglePin: () => void;
  onResetOrder: () => void;
  onToggleDefaultBookmark: () => void;
  onToggleDefaultDraft: () => void;
  onMove: (state: TaskNoteState) => void;
  onDelete: (trigger: HTMLButtonElement | null) => void;
}) {
  const { t } = useTranslation();
  const [name, setName] = useState<string>();
  const [saving, setSaving] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  const actionOwnsFocus = useRef(false);
  const deleted = note.state === "deleted";
  const canArchive = !deleted && note.state !== "archived";
  const displayTitle = title.trim() || t("tasks.note");
  const label = <span className="truncate">{displayTitle}</span>;

  function closeRename(restoreFocus: boolean) {
    setName(undefined);
    if (restoreFocus)
      requestAnimationFrame(() =>
        trigger.current?.focus({ preventScroll: true }),
      );
  }

  if (note.conflict) {
    return (
      <Button
        {...drag}
        variant="ghost"
        className="sidebar-nav-item task-nav-child"
        aria-current={current ? "page" : undefined}
        title={t("tasks.noteFileConflict")}
        onClick={onOpen}
      >
        {label}
        <AlertCircle data-icon="inline-end" />
        <span className="sr-only">{t("tasks.noteFileConflict")}</span>
      </Button>
    );
  }

  return (
    <ContextMenu.Root modal={false}>
      {name !== undefined ? (
        <Input
          className="task-note-rename"
          autoFocus
          aria-label={t("tasks.renameNote")}
          placeholder={t("tasks.noteTitle")}
          value={name}
          maxLength={100}
          readOnly={saving}
          onFocus={(event) => event.currentTarget.select()}
          onChange={(event) => setName(event.target.value)}
          onBlur={() => !saving && closeRename(false)}
          onKeyDown={async (event) => {
            if (event.nativeEvent.isComposing || event.keyCode === 229) return;
            if (event.key !== "Enter" && event.key !== "Escape") return;
            event.preventDefault();
            event.stopPropagation();
            if (saving) return;
            if (event.key === "Escape") {
              closeRename(true);
              return;
            }
            const value = name.trim();
            if (!value) return;
            const input = event.currentTarget;
            setSaving(true);
            try {
              await onRename(value);
              closeRename(document.activeElement === input);
            } catch (error) {
              toast.error(
                error instanceof Error ? error.message : String(error),
              );
            } finally {
              setSaving(false);
            }
          }}
        />
      ) : deleted ? (
        <ContextMenu.Trigger asChild disabled={pending}>
          <div
            className="task-note-deleted-row"
            title={hostLabel ? `${displayTitle} · ${hostLabel}` : displayTitle}
          >
            {label}
            {hostLabel && (
              <span className="task-note-host-badge shrink-0" aria-hidden="true">
                {hostLabel}
              </span>
            )}
            <Button
              variant="ghost"
              size="icon-xs"
              aria-label={t("tasks.restoreNote")}
              aria-keyshortcuts="Shift+F10"
              title={t("tasks.restoreNote")}
              disabled={pending}
              onClick={() => onMove("active")}
              onKeyDown={openNoteMenu}
            >
              <RotateCcw />
            </Button>
          </div>
        </ContextMenu.Trigger>
      ) : (
        <div
          className="task-saved-view-row"
          data-has-actions={!pending || undefined}
        >
          <ContextMenu.Trigger asChild disabled={pending}>
            <Slot.Root {...drag}>
              <Button
                ref={trigger}
                variant="ghost"
                className="sidebar-nav-item task-nav-child"
                aria-current={current ? "page" : undefined}
                aria-haspopup="menu"
                aria-keyshortcuts={
                  drag?.["aria-keyshortcuts"]
                    ? "Shift+F10 Shift+Space"
                    : "Shift+F10"
                }
                onClick={onOpen}
                onKeyDown={pending ? undefined : openNoteMenu}
                title={[
                  displayTitle,
                  hostLabel,
                  isPinned ? t("tasks.pinnedNoteBadge") : undefined,
                  isDefaultBookmark
                    ? t("tasks.defaultBookmarkNoteBadge")
                    : undefined,
                  isDefaultDraft ? t("tasks.defaultDraftNoteBadge") : undefined,
                ]
                  .filter(Boolean)
                  .join(" · ")}
              >
                {isPinned ? (
                  <Pin
                    className="task-nav-child-icon"
                    aria-hidden="true"
                  />
                ) : isDefaultBookmark ? (
                  <Bookmark
                    className="task-nav-child-icon"
                    aria-hidden="true"
                  />
                ) : isDefaultDraft ? (
                  <NotebookPen
                    className="task-nav-child-icon"
                    aria-hidden="true"
                  />
                ) : (
                  <FileText
                    className="task-nav-child-icon"
                    aria-hidden="true"
                  />
                )}
                {label}
                {unsaved && (
                  <span className="task-unsaved-dot" title={t("tasks.unsaved")} />
                )}
                {hostLabel && (
                  <span className="task-note-host-badge" aria-hidden="true">
                    {hostLabel}
                  </span>
                )}
              </Button>
            </Slot.Root>
          </ContextMenu.Trigger>
          {!pending && (
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-xs"
                  className="task-saved-view-menu"
                  aria-label={t("tasks.noteActions")}
                >
                  <Ellipsis />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end" className="w-44">
                {onPopOut && (
                  <DropdownMenuItem onSelect={onPopOut}>
                    <AppWindow className="size-3.5" aria-hidden="true" />
                    <span>{t("popout.openInNewWindow")}</span>
                  </DropdownMenuItem>
                )}
                <DropdownMenuItem
                  onSelect={() => {
                    actionOwnsFocus.current = true;
                    setName(title);
                  }}
                >
                  {t("tasks.renameNote")}
                </DropdownMenuItem>
                {note.state === "active" && projects.length > 0 && (
                  <DropdownMenuSub>
                    <DropdownMenuSubTrigger>
                      <FolderOutput className="size-3.5" aria-hidden="true" />
                      <span>{t("tasks.projectTree.moveToProject")}</span>
                    </DropdownMenuSubTrigger>
                    <DropdownMenuSubContent className="w-44">
                      {projects.map((proj) => (
                        <DropdownMenuItem
                          key={proj.id}
                          onSelect={() => onAssignProject(proj)}
                        >
                          <Folder className="size-3.5" aria-hidden="true" />
                          <span className="truncate">{proj.name}</span>
                        </DropdownMenuItem>
                      ))}
                    </DropdownMenuSubContent>
                  </DropdownMenuSub>
                )}
                {note.state === "active" && (
                  <DropdownMenuItem onSelect={onTogglePin}>
                    {isPinned ? (
                      <PinOff className="size-3.5" aria-hidden="true" />
                    ) : (
                      <Pin className="size-3.5" aria-hidden="true" />
                    )}
                    <span>
                      {t(isPinned ? "tasks.unpinNote" : "tasks.pinNote")}
                    </span>
                  </DropdownMenuItem>
                )}
                {note.state === "active" && (
                  <DropdownMenuItem onSelect={onToggleDefaultBookmark}>
                    {t(
                      isDefaultBookmark
                        ? "tasks.unsetDefaultBookmarkNote"
                        : "tasks.setDefaultBookmarkNote",
                    )}
                  </DropdownMenuItem>
                )}
                {note.state === "active" && (
                  <DropdownMenuItem onSelect={onToggleDefaultDraft}>
                    {t(
                      isDefaultDraft
                        ? "tasks.unsetDefaultDraftNote"
                        : "tasks.setDefaultDraftNote",
                    )}
                  </DropdownMenuItem>
                )}
                {note.state === "active" && hasCustomOrder && (
                  <DropdownMenuItem onSelect={onResetOrder}>
                    {t("tasks.resetNoteOrder")}
                  </DropdownMenuItem>
                )}
                <DropdownMenuItem
                  onSelect={() => onMove(canArchive ? "archived" : "active")}
                >
                  {t(canArchive ? "tasks.archiveNote" : "tasks.restoreNote")}
                </DropdownMenuItem>
                <DropdownMenuSeparator />
                <DropdownMenuItem
                  variant="destructive"
                  onSelect={() => {
                    actionOwnsFocus.current = true;
                    onDelete(trigger.current);
                  }}
                >
                  {t("tasks.deleteNote")}…
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          )}
        </div>
      )}
      <ContextMenu.Portal>
        <ContextMenu.Content
          aria-label={displayTitle}
          className="task-note-menu floating-surface"
          collisionPadding={8}
          onCloseAutoFocus={(event) => {
            if (actionOwnsFocus.current) {
              actionOwnsFocus.current = false;
              event.preventDefault();
            }
          }}
        >
          {!deleted && onPopOut && (
            <ContextMenu.Item onSelect={onPopOut}>
              {t("popout.openInNewWindow")}
            </ContextMenu.Item>
          )}
          {!deleted && (
            <ContextMenu.Item
              onSelect={() => {
                actionOwnsFocus.current = true;
                setName(title);
              }}
            >
              {t("tasks.renameNote")}
            </ContextMenu.Item>
          )}
          {note.state === "active" && projects.length > 0 && (
            <ContextMenu.Sub>
              <ContextMenu.SubTrigger className="flex items-center justify-between gap-2">
                <span>{t("tasks.projectTree.moveToProject")}</span>
                <ChevronRight className="size-3.5 opacity-60" />
              </ContextMenu.SubTrigger>
              <ContextMenu.Portal>
                <ContextMenu.SubContent className="task-note-menu floating-surface">
                  {projects.map((proj) => (
                    <ContextMenu.Item
                      key={proj.id}
                      onSelect={() => onAssignProject(proj)}
                    >
                      {proj.name}
                    </ContextMenu.Item>
                  ))}
                </ContextMenu.SubContent>
              </ContextMenu.Portal>
            </ContextMenu.Sub>
          )}
          {note.state === "active" && (
            <ContextMenu.Item onSelect={onTogglePin}>
              {t(isPinned ? "tasks.unpinNote" : "tasks.pinNote")}
            </ContextMenu.Item>
          )}
          {note.state === "active" && (
            <ContextMenu.Item onSelect={onToggleDefaultBookmark}>
              {t(
                isDefaultBookmark
                  ? "tasks.unsetDefaultBookmarkNote"
                  : "tasks.setDefaultBookmarkNote",
              )}
            </ContextMenu.Item>
          )}
          {note.state === "active" && (
            <ContextMenu.Item onSelect={onToggleDefaultDraft}>
              {t(
                isDefaultDraft
                  ? "tasks.unsetDefaultDraftNote"
                  : "tasks.setDefaultDraftNote",
              )}
            </ContextMenu.Item>
          )}
          {note.state === "active" && hasCustomOrder && (
            <ContextMenu.Item onSelect={onResetOrder}>
              {t("tasks.resetNoteOrder")}
            </ContextMenu.Item>
          )}
          <ContextMenu.Item
            onSelect={() => onMove(canArchive ? "archived" : "active")}
          >
            {t(canArchive ? "tasks.archiveNote" : "tasks.restoreNote")}
          </ContextMenu.Item>
          {!deleted && (
            <>
              <ContextMenu.Separator />
              <ContextMenu.Item
                className="text-destructive"
                onSelect={() => {
                  actionOwnsFocus.current = true;
                  onDelete(trigger.current);
                }}
              >
                {t("tasks.deleteNote")}…
              </ContextMenu.Item>
            </>
          )}
        </ContextMenu.Content>
      </ContextMenu.Portal>
    </ContextMenu.Root>
  );
}
