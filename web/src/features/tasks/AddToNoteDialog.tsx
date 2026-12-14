import { useContext, useId, useMemo, useState } from "react";
import type { JSONContent } from "@tiptap/core";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  Bookmark,
  Check,
  FileText,
  MessageCircle,
  MessagesCircle,
  Plus,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { APIError } from "@/api/client";
import { useHost } from "@/api/hostContext";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { ComposerContext } from "@/features/chat/ComposerContext";
import type { ConversationLinkAttrs } from "./ConversationLinkView";
import {
  readRecentClipNotes,
  type NoteClipPayload,
} from "./noteConversationLink";
import { bookmarkNoteQuery, taskNotesQuery } from "./noteQueries";
import {
  appendConversationToNote,
  createNoteWithClip,
  createNoteWithConversation,
  moveClipBetweenNotes,
  saveClipToNote,
} from "./useTaskNote";

export type AddToNoteTarget = {
  conversation: ConversationLinkAttrs;
  clip?: NoteClipPayload;
  moveFrom?: { noteId: string; blocks: JSONContent[] };
  canClear?: boolean;
  onClear?: () => void;
  trigger?: HTMLElement | null;
};

type Choice =
  | {
      kind: "note";
      id: string;
      title: string;
      project?: string;
      linked: boolean;
      isDefaultBookmark: boolean;
    }
  | { kind: "create"; id: "__create__"; title: string };

export default function AddToNoteDialog({
  target,
  onClose,
}: {
  target: AddToNoteTarget;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const composer = useContext(ComposerContext);
  const listId = useId();
  const asTaskId = useId();
  const clearAfterId = useId();
  const [query, setQuery] = useState("");
  const [selectedId, setSelectedId] = useState<string>("");
  const [remark, setRemark] = useState("");
  const [asTask, setAsTask] = useState(false);
  const [clearAfter, setClearAfter] = useState(false);

  const notesQuery = useQuery({
    ...taskNotesQuery,
    retry: false,
  });
  const bookmarkQuery = useQuery({
    ...bookmarkNoteQuery,
    retry: false,
  });
  const bookmarkNoteId = bookmarkQuery.data?.noteId ?? "";
  const isClip = Boolean(target.clip);
  const isMove = Boolean(target.clip && target.moveFrom);
  const recentRank = useMemo(() => {
    const map = new Map<string, number>();
    readRecentClipNotes().forEach((id, index) => map.set(id, index));
    return map;
  }, []);

  const editableNotes = useMemo(
    () =>
      [...(notesQuery.data ?? [])]
        .filter(
          (note) =>
            note.state === "active" &&
            !note.conflict &&
            (!isMove || note.id !== target.moveFrom?.noteId),
        )
        .sort((a, b) => {
          if (isClip) {
            const ra = recentRank.get(a.id);
            const rb = recentRank.get(b.id);
            if (ra !== undefined || rb !== undefined) {
              if (ra === undefined) return 1;
              if (rb === undefined) return -1;
              if (ra !== rb) return ra - rb;
            }
          }
          return (b.updatedAt ?? 0) - (a.updatedAt ?? 0);
        }),
    [isClip, isMove, notesQuery.data, recentRank, target.moveFrom?.noteId],
  );

  const trimmedQuery = query.trim();
  const lowerQuery = trimmedQuery.toLocaleLowerCase();
  const choices = useMemo<Choice[]>(() => {
    const matched: Choice[] = editableNotes
      .filter(
        (note) =>
          !lowerQuery ||
          note.title.toLocaleLowerCase().includes(lowerQuery) ||
          (note.project ?? "").toLocaleLowerCase().includes(lowerQuery),
      )
      .map((note) => ({
        kind: "note",
        id: note.id,
        title: note.title,
        project: note.project || undefined,
        linked: Boolean(note.sessionLinks?.includes(target.conversation.id)),
        isDefaultBookmark: note.id === bookmarkNoteId,
      }));
    const exactMatch =
      trimmedQuery &&
      (notesQuery.data ?? []).some(
        (note) =>
          note.state === "active" &&
          !note.conflict &&
          note.title.trim().toLocaleLowerCase() === lowerQuery,
      );
    const titleValid =
      trimmedQuery.length > 0 && Array.from(trimmedQuery).length <= 100;
    if (titleValid && !exactMatch) {
      matched.push({
        kind: "create",
        id: "__create__",
        title: trimmedQuery,
      });
    }
    return matched;
  }, [
    bookmarkNoteId,
    editableNotes,
    lowerQuery,
    notesQuery.data,
    trimmedQuery,
    target.conversation.id,
  ]);

  const activeChoice =
    choices.find((choice) => choice.id === selectedId) ?? choices[0];

  const titleTooLong = Array.from(trimmedQuery).length > 100;

  const save = useMutation({
    mutationFn: async (choice: Choice) => {
      if (target.clip) {
        if (target.moveFrom) {
          const moved = await moveClipBetweenNotes(
            target.moveFrom.noteId,
            target.moveFrom.blocks,
            choice.kind === "create"
              ? { kind: "create", title: choice.title }
              : { kind: "note", id: choice.id },
            target.clip,
            { remark, asTask },
            host.client,
          );
          return moved.note;
        }
        if (choice.kind === "create") {
          const created = await createNoteWithClip(
            choice.title,
            target.clip,
            {
              remark,
              asTask,
            },
            host.client,
          );
          return created.note;
        }
        const saved = await saveClipToNote(
          choice.id,
          target.clip,
          {
            remark,
            asTask,
            position: "append",
          },
          host.client,
        );
        return saved.note;
      }
      if (choice.kind === "create") {
        return createNoteWithConversation(
          choice.title,
          target.conversation,
          {
            remark,
            asTask,
          },
          host.client,
        );
      }
      return appendConversationToNote(
        choice.id,
        target.conversation,
        {
          remark,
          asTask,
        },
        host.client,
      );
    },
    onSuccess: (saved) => {
      if (clearAfter && target.canClear) target.onClear?.();
      toast.success(
        t(isMove ? "tasks.movedToNote" : "tasks.addedToNote", {
          title: saved.title,
        }),
        {
          action: composer?.openReference
            ? {
                label: t("tasks.openNote"),
                onClick: () =>
                  void composer.openReference?.(
                    { kind: "note", id: saved.id, name: saved.title, path: "" },
                    {},
                    host.id,
                  ),
              }
            : undefined,
        },
      );
      onClose();
    },
  });

  const errorMessage = save.error
    ? save.error instanceof APIError &&
      save.error.code === "task_notes_unavailable"
      ? t("tasks.notesDirectoryUnavailable")
      : save.error.message
    : notesQuery.error
      ? notesQuery.error instanceof APIError &&
        notesQuery.error.code === "task_notes_unavailable"
        ? t("tasks.notesDirectoryUnavailable")
        : notesQuery.error.message
      : undefined;

  const Icon =
    target.conversation.kind === "topic" ? MessagesCircle : MessageCircle;

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !save.isPending) onClose();
      }}
    >
      <DialogContent
        className="sm:max-w-md"
        aria-describedby={undefined}
        onOpenAutoFocus={(event) => {
          event.preventDefault();
          const input = (event.currentTarget as HTMLElement).querySelector(
            "input",
          );
          input?.focus();
        }}
        onCloseAutoFocus={(event) => {
          event.preventDefault();
          target.trigger?.focus({ preventScroll: true });
        }}
      >
        <DialogHeader className="min-w-0">
          <DialogTitle className="pr-7">
            {t(isMove ? "tasks.moveClipToNote" : "tasks.addToNote")}
          </DialogTitle>
          <div className="flex min-w-0 items-center gap-1.5 pt-1 text-xs text-muted-foreground">
            <Icon className="size-3.5 shrink-0" aria-hidden="true" />
            <span className="min-w-0 flex-1 truncate" title={target.conversation.label}>
              {target.conversation.label}
            </span>
          </div>
          {target.clip?.previewText && (
            <blockquote className="mt-1.5 line-clamp-3 min-w-0 overflow-hidden border-l-2 border-border pl-2.5 text-left text-xs leading-relaxed text-muted-foreground whitespace-pre-wrap wrap-anywhere">
              {target.clip.previewText}
            </blockquote>
          )}
        </DialogHeader>
        <form
          className="grid min-w-0 grid-cols-1 gap-3"
          onSubmit={(event) => {
            event.preventDefault();
            if (activeChoice && !save.isPending && !notesQuery.error) {
              save.mutate(activeChoice);
            }
          }}
        >
          <Input
            aria-label={t("tasks.searchOrCreateNote")}
            aria-controls={listId}
            aria-activedescendant={
              activeChoice ? `${listId}-${activeChoice.id}` : undefined
            }
            placeholder={t("tasks.searchOrCreateNote")}
            value={query}
            onChange={(event) => {
              setQuery(event.target.value);
              save.reset();
            }}
            onKeyDown={(event) => {
              if (!choices.length) return;
              if (event.key === "ArrowDown" || event.key === "ArrowUp") {
                event.preventDefault();
                const current = Math.max(
                  0,
                  choices.findIndex((item) => item.id === activeChoice?.id),
                );
                const step = event.key === "ArrowDown" ? 1 : -1;
                const next = (current + choices.length + step) % choices.length;
                setSelectedId(choices[next].id);
              }
            }}
          />
          <div
            id={listId}
            role="listbox"
            aria-label={t("tasks.notes")}
            className="flex max-h-52 min-w-0 flex-col gap-0.5 overflow-x-hidden overflow-y-auto rounded-md border p-1"
          >
            {notesQuery.isPending ? (
              <p className="px-2 py-4 text-center text-xs text-muted-foreground">
                {t("common.loading")}
              </p>
            ) : choices.length ? (
              choices.map((choice) => {
                const selected = activeChoice?.id === choice.id;
                return (
                  <Button
                    key={choice.id}
                    id={`${listId}-${choice.id}`}
                    type="button"
                    variant="ghost"
                    size="sm"
                    role="option"
                    aria-selected={selected}
                    className="h-auto w-full min-w-0 justify-between gap-2 px-2 py-1.5 font-normal data-[selected=true]:bg-[var(--control-selected)]"
                    data-selected={selected || undefined}
                    onClick={() => setSelectedId(choice.id)}
                  >
                    <span className="flex min-w-0 items-center gap-2">
                      {choice.kind === "create" ? (
                        <Plus
                          className="size-3.5 shrink-0 text-muted-foreground"
                          aria-hidden="true"
                        />
                      ) : choice.isDefaultBookmark ? (
                        <Bookmark
                          className="size-3.5 shrink-0 text-muted-foreground"
                          aria-hidden="true"
                        />
                      ) : (
                        <FileText
                          className="size-3.5 shrink-0 text-muted-foreground"
                          aria-hidden="true"
                        />
                      )}
                      <span className="min-w-0 truncate">
                        {choice.kind === "create"
                          ? t("tasks.createNoteWithTitle", {
                              title: choice.title,
                            })
                          : choice.title}
                      </span>
                      {choice.kind === "note" && choice.project && (
                        <span className="max-w-28 shrink-0 truncate text-xs text-muted-foreground">
                          {choice.project}
                        </span>
                      )}
                    </span>
                    <span className="flex shrink-0 items-center gap-1.5">
                      {choice.kind === "note" && choice.isDefaultBookmark && (
                        <Badge
                          variant="outline"
                          className="h-5 px-1.5 text-[11px] font-normal text-muted-foreground"
                        >
                          {t("tasks.defaultBookmarkNoteBadge")}
                        </Badge>
                      )}
                      {choice.kind === "note" && !isClip && choice.linked && (
                        <Badge
                          variant="outline"
                          className="h-5 px-1.5 text-[11px] font-normal text-muted-foreground"
                        >
                          {t("tasks.alreadyInNote")}
                        </Badge>
                      )}
                      {selected && (
                        <Check
                          className="size-3.5 text-foreground"
                          aria-hidden="true"
                        />
                      )}
                    </span>
                  </Button>
                );
              })
            ) : (
              <p className="px-2 py-4 text-center text-xs text-muted-foreground">
                {titleTooLong
                  ? t("tasks.noteTitleTooLong")
                  : t("tasks.noEditableNotes")}
              </p>
            )}
          </div>

          <Input
            aria-label={t("tasks.noteLinkRemark")}
            placeholder={t("tasks.noteLinkRemarkPlaceholder")}
            value={remark}
            onChange={(event) => setRemark(event.target.value)}
          />

          <div className="grid gap-2.5 pt-0.5">
            <div className="flex items-center justify-between gap-3">
              <Label
                htmlFor={asTaskId}
                className="cursor-pointer text-[13px] font-normal"
              >
                {t("tasks.addAsTask")}
              </Label>
              <Switch
                id={asTaskId}
                checked={asTask}
                onCheckedChange={setAsTask}
              />
            </div>
            {target.canClear && target.onClear && (
              <div className="flex items-center justify-between gap-3">
                <Label
                  htmlFor={clearAfterId}
                  className="cursor-pointer text-[13px] font-normal"
                >
                  {t("tasks.clearAfterAddToNote")}
                </Label>
                <Switch
                  id={clearAfterId}
                  checked={clearAfter}
                  onCheckedChange={setClearAfter}
                />
              </div>
            )}
          </div>

          {errorMessage && (
            <p role="alert" className="text-xs text-destructive">
              {errorMessage}
            </p>
          )}

          <DialogFooter>
            <Button
              type="button"
              variant="ghost"
              disabled={save.isPending}
              onClick={onClose}
            >
              {t("common.cancel")}
            </Button>
            <Button
              type="submit"
              disabled={!activeChoice || save.isPending || !!notesQuery.error}
            >
              {t(isMove ? "tasks.moveClipConfirm" : "tasks.addToNoteConfirm")}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
