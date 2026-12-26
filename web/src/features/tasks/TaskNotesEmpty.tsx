import { useRef, useState, type DragEvent, type Ref } from "react";
import {
  Archive,
  ChevronRight,
  FileInput,
  Loader2,
  Lock,
  NotebookText,
  Plus,
  Trash2,
  WifiOff,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import {
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty";
import { NOTE_IMPORT_ACCEPT, useNoteImport } from "./NoteImport";

export type NoteArchiveGroup = "archived" | "deleted";
export type NoteEmptyReadOnlyReason = "offline" | "readOnly";

function hasDraggedFiles(dataTransfer: DataTransfer | null): boolean {
  if (!dataTransfer) return false;
  return Array.from(dataTransfer.types).includes("Files");
}

export function TaskNotesEmpty({
  canCreate = true,
  readOnlyReason,
  archivedCount = 0,
  deletedCount = 0,
  createTriggerRef,
  onCreateNote,
  onOpenNote,
  onRevealGroup,
}: {
  canCreate?: boolean;
  readOnlyReason?: NoteEmptyReadOnlyReason;
  archivedCount?: number;
  deletedCount?: number;
  createTriggerRef?: Ref<HTMLButtonElement>;
  onCreateNote?: (trigger: HTMLButtonElement) => void;
  onOpenNote: (id: string) => void;
  onRevealGroup?: (state: NoteArchiveGroup) => void;
}) {
  const { t } = useTranslation();
  const writable = canCreate && !readOnlyReason;
  const { inputRef, busy, pickFile, importFile, onInputChange } =
    useNoteImport(onOpenNote);
  const dragDepth = useRef(0);
  const [dragging, setDragging] = useState(false);

  const handleDragEnter = (event: DragEvent<HTMLDivElement>) => {
    if (!writable || !hasDraggedFiles(event.dataTransfer)) return;
    event.preventDefault();
    dragDepth.current += 1;
    setDragging(true);
  };

  const handleDragOver = (event: DragEvent<HTMLDivElement>) => {
    if (!writable || !hasDraggedFiles(event.dataTransfer)) return;
    event.preventDefault();
    event.dataTransfer.dropEffect = "copy";
  };

  const handleDragLeave = (event: DragEvent<HTMLDivElement>) => {
    if (!writable || !hasDraggedFiles(event.dataTransfer)) return;
    event.preventDefault();
    dragDepth.current = Math.max(0, dragDepth.current - 1);
    if (dragDepth.current === 0) setDragging(false);
  };

  const handleDrop = (event: DragEvent<HTMLDivElement>) => {
    if (!writable || !hasDraggedFiles(event.dataTransfer)) return;
    event.preventDefault();
    dragDepth.current = 0;
    setDragging(false);
    const file = event.dataTransfer.files?.[0];
    if (file) void importFile(file);
  };

  const showArchivedRecovery =
    archivedCount > 0 && readOnlyReason !== "offline";
  const showDeletedRecovery = deletedCount > 0 && writable;
  const hasRecovery = showArchivedRecovery || showDeletedRecovery;

  return (
    <div
      className="task-notes-empty"
      data-dragging={dragging || undefined}
      onDragEnter={handleDragEnter}
      onDragOver={handleDragOver}
      onDragLeave={handleDragLeave}
      onDrop={handleDrop}
    >
      {writable && (
        <input
          type="file"
          ref={inputRef}
          hidden
          accept={NOTE_IMPORT_ACCEPT}
          onChange={onInputChange}
        />
      )}
      <Empty className="task-notes-empty-panel">
        {readOnlyReason ? (
          <>
            <EmptyHeader className="task-notes-empty-header">
              <EmptyMedia className="task-notes-empty-icon">
                {readOnlyReason === "offline" ? (
                  <WifiOff aria-hidden="true" />
                ) : (
                  <Lock aria-hidden="true" />
                )}
              </EmptyMedia>
              <EmptyTitle className="task-notes-empty-title">
                {t(
                  readOnlyReason === "offline"
                    ? "hub.device.status.offline"
                    : "hub.devices.readOnly",
                )}
              </EmptyTitle>
              <EmptyDescription className="task-notes-empty-description">
                {t(
                  readOnlyReason === "offline"
                    ? "tasks.notesEmptyOfflineDescription"
                    : "tasks.notesEmptyReadOnlyDescription",
                )}
              </EmptyDescription>
            </EmptyHeader>
            {showArchivedRecovery && (
              <EmptyContent className="task-notes-empty-content">
                <div className="task-notes-empty-recovery">
                  {onRevealGroup ? (
                    <Button
                      type="button"
                      variant="ghost"
                      size="xs"
                      className="task-notes-empty-recovery-btn"
                      onClick={() => onRevealGroup("archived")}
                    >
                      <Archive aria-hidden="true" />
                      <span>
                        {t("tasks.viewArchivedCount", {
                          count: archivedCount,
                        })}
                      </span>
                      <ChevronRight aria-hidden="true" />
                    </Button>
                  ) : (
                    <span className="task-notes-empty-recovery-pill">
                      <Archive aria-hidden="true" />
                      <span>
                        {t("tasks.viewArchivedCount", {
                          count: archivedCount,
                        })}
                      </span>
                    </span>
                  )}
                </div>
              </EmptyContent>
            )}
          </>
        ) : (
          <>
            <EmptyHeader className="task-notes-empty-header">
              <EmptyMedia className="task-notes-empty-icon">
                {dragging ? (
                  <FileInput aria-hidden="true" />
                ) : (
                  <NotebookText aria-hidden="true" />
                )}
              </EmptyMedia>
              <EmptyTitle className="task-notes-empty-title">
                {t(
                  dragging
                    ? "tasks.notesDropTitle"
                    : "tasks.notesEmptyTitle",
                )}
              </EmptyTitle>
              <EmptyDescription className="task-notes-empty-description">
                {t(
                  dragging
                    ? "tasks.notesDropDescription"
                    : "tasks.notesEmptyDescription",
                )}
              </EmptyDescription>
            </EmptyHeader>
            <EmptyContent className="task-notes-empty-content">
              <div className="task-notes-empty-actions">
                {onCreateNote && (
                  <Button
                    ref={createTriggerRef}
                    type="button"
                    variant="default"
                    aria-haspopup="dialog"
                    onClick={(event) => onCreateNote(event.currentTarget)}
                  >
                    <Plus data-icon="inline-start" aria-hidden="true" />
                    {t("tasks.newNote")}
                  </Button>
                )}
                <Button
                  type="button"
                  variant="outline"
                  title={t("tasks.importFile")}
                  disabled={busy}
                  onClick={pickFile}
                >
                  {busy ? (
                    <Loader2
                      className="animate-spin"
                      data-icon="inline-start"
                      aria-hidden="true"
                    />
                  ) : (
                    <FileInput data-icon="inline-start" aria-hidden="true" />
                  )}
                  {t("tasks.importNote")}
                </Button>
              </div>
              <p className="task-notes-empty-hint">
                {t("tasks.notesImportHint")}
              </p>
              {hasRecovery && (
                <div className="task-notes-empty-recovery">
                  {showArchivedRecovery &&
                    (onRevealGroup ? (
                      <Button
                        type="button"
                        variant="ghost"
                        size="xs"
                        className="task-notes-empty-recovery-btn"
                        onClick={() => onRevealGroup("archived")}
                      >
                        <Archive aria-hidden="true" />
                        <span>
                          {t("tasks.viewArchivedCount", {
                            count: archivedCount,
                          })}
                        </span>
                        <ChevronRight aria-hidden="true" />
                      </Button>
                    ) : (
                      <span className="task-notes-empty-recovery-pill">
                        <Archive aria-hidden="true" />
                        <span>
                          {t("tasks.viewArchivedCount", {
                            count: archivedCount,
                          })}
                        </span>
                      </span>
                    ))}
                  {showDeletedRecovery &&
                    (onRevealGroup ? (
                      <Button
                        type="button"
                        variant="ghost"
                        size="xs"
                        className="task-notes-empty-recovery-btn"
                        onClick={() => onRevealGroup("deleted")}
                      >
                        <Trash2 aria-hidden="true" />
                        <span>
                          {t("tasks.viewDeletedCount", {
                            count: deletedCount,
                          })}
                        </span>
                        <ChevronRight aria-hidden="true" />
                      </Button>
                    ) : (
                      <span className="task-notes-empty-recovery-pill">
                        <Trash2 aria-hidden="true" />
                        <span>
                          {t("tasks.viewDeletedCount", {
                            count: deletedCount,
                          })}
                        </span>
                      </span>
                    ))}
                </div>
              )}
            </EmptyContent>
          </>
        )}
      </Empty>
    </div>
  );
}
