import {
  createContext,
  lazy,
  Suspense,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { createPortal } from "react-dom";
import { Bookmark, NotebookPen } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { useQueryClient } from "@tanstack/react-query";
import { APIError } from "@/api/client";
import type { MessageQuote, Overview } from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import type { AddToNoteTarget } from "@/features/tasks/AddToNoteDialog";
import type { ConversationLinkAttrs } from "@/features/tasks/ConversationLinkView";
import type { NoteClipPayload } from "@/features/tasks/noteConversationLink";
import { buildMessageClip, buildSelectionClip } from "./chatClip";
import { ComposerContext } from "./ComposerContext";
import { displayChatTitle } from "./conversationTitle";

const AddToNoteDialog = lazy(
  () => import("@/features/tasks/AddToNoteDialog"),
);

export type ChatClipContextValue = {
  bookmarkMessage: (sessionId: string, message: MessageQuote) => void;
  addMessageToNote: (
    sessionId: string,
    message: MessageQuote,
    trigger?: HTMLElement | null,
  ) => void;
};

const ChatClipContext = createContext<ChatClipContextValue | null>(null);

export function useChatClip() {
  return useContext(ChatClipContext);
}

const EXCLUDED_SELECTION_CONTAINER = [
  "input",
  "textarea",
  '[contenteditable="true"]',
  '[role="dialog"]',
  ".run-work",
  ".run-activity",
  ".message-actions",
  ".chat-selection-toolbar",
  ".composer",
  "button",
  ".chat-citation",
  '[data-slot="code-block-header"]',
  '[data-slot="code-block-actions"]',
].join(", ");

const TEXT_ROOT_SELECTOR = ".user-message-text, .chat-response";

function elementOf(node: Node | null): Element | null {
  if (!node) return null;
  return node.nodeType === Node.ELEMENT_NODE
    ? (node as Element)
    : node.parentElement;
}

function getValidClipSelection(): {
  range: Range;
  messageEl: HTMLElement;
  sessionId: string;
  runId: string;
  role: "user" | "assistant";
  rect: DOMRect;
} | null {
  const selection = window.getSelection();
  if (!selection || selection.isCollapsed || selection.rangeCount === 0) {
    return null;
  }
  const range = selection.getRangeAt(0);
  if (range.collapsed || !range.toString().trim()) return null;

  const startEl = elementOf(range.startContainer);
  const endEl = elementOf(range.endContainer);
  if (!startEl || !endEl) return null;
  if (
    startEl.closest(EXCLUDED_SELECTION_CONTAINER) ||
    endEl.closest(EXCLUDED_SELECTION_CONTAINER)
  ) {
    return null;
  }

  const startMessage = startEl.closest<HTMLElement>(
    "[data-clip-run][data-clip-session]",
  );
  const endMessage = endEl.closest<HTMLElement>(
    "[data-clip-run][data-clip-session]",
  );
  if (!startMessage || startMessage !== endMessage) return null;

  const startRoot = startEl.closest(TEXT_ROOT_SELECTOR);
  const endRoot = endEl.closest(TEXT_ROOT_SELECTOR);
  if (!startRoot || !endRoot) return null;

  const sessionId = startMessage.dataset.clipSession ?? "";
  const runId = startMessage.dataset.clipRun ?? "";
  const rawRole = startMessage.dataset.clipRole;
  const role = rawRole === "user" ? "user" : rawRole === "assistant" ? "assistant" : null;
  if (!sessionId || !runId || !role) return null;

  const rect = range.getBoundingClientRect();
  if (rect.width === 0 && rect.height === 0) return null;

  return { range, messageEl: startMessage, sessionId, runId, role, rect };
}

function formatClipError(
  error: unknown,
  notesUnavailableLabel: string,
): string {
  if (error instanceof APIError && error.code === "task_notes_unavailable") {
    return notesUnavailableLabel;
  }
  return error instanceof Error ? error.message : String(error);
}

export function ChatClipProvider({
  enabled = true,
  children,
}: {
  enabled?: boolean;
  children: ReactNode;
}) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const composer = useContext(ComposerContext);
  const [dialogTarget, setDialogTarget] = useState<AddToNoteTarget>();

  const resolveConversation = useCallback(
    (sessionId: string): ConversationLinkAttrs | null => {
      if (!sessionId) return null;
      const overview = queryClient.getQueryData<Overview>(["overview"]);
      const session = overview?.conversations.find(
        (item) => item.id === sessionId,
      );
      if (!session) return null;
      const chat = overview?.chats.find((item) => item.id === session.chatId);
      const kind = session.kind === "topic" ? "topic" : "chat";
      const label =
        kind === "topic"
          ? session.title || t("chat.topic")
          : (chat && displayChatTitle(chat, t)) || t("workspace.chat");
      return {
        id: session.id,
        chatId: session.chatId,
        kind,
        label,
        agentId: session.agentId || chat?.agentId || "",
      };
    },
    [queryClient, t],
  );

  const quickBookmark = useCallback(
    (clip: NoteClipPayload) => {
      void import("@/features/tasks/useTaskNote")
        .then(({ saveClipToDefaultNote }) =>
          saveClipToDefaultNote(clip, t("tasks.bookmarksNoteTitle"), queryClient),
        )
        .then(({ note, insertedBlocks }) => {
          const title = note.title.trim() || t("tasks.note");
          toast.success(t("tasks.bookmarkedToNote", { title }), {
            action: composer?.openReference
              ? {
                  label: t("tasks.openNote"),
                  onClick: () =>
                    void composer.openReference?.(
                      { kind: "note", id: note.id, name: title, path: "" },
                      {},
                    ),
                }
              : undefined,
            cancel: {
              label: t("tasks.changeNote"),
              onClick: () =>
                setDialogTarget({
                  conversation: clip.conversation,
                  clip,
                  moveFrom: { noteId: note.id, blocks: insertedBlocks },
                }),
            },
          });
        })
        .catch((error) => {
          toast.error(
            formatClipError(error, t("tasks.notesDirectoryUnavailable")),
          );
        });
    },
    [composer, t],
  );

  const openAddToNote = useCallback(
    (clip: NoteClipPayload, trigger?: HTMLElement | null) => {
      setDialogTarget({
        conversation: clip.conversation,
        clip,
        trigger,
      });
    },
    [],
  );

  const bookmarkMessage = useCallback(
    (sessionId: string, message: MessageQuote) => {
      const conversation = resolveConversation(sessionId);
      if (!conversation) {
        toast.info(t("composer.sourceUnavailable"));
        return;
      }
      const clip = buildMessageClip(conversation, message);
      if (!clip) return;
      quickBookmark(clip);
    },
    [quickBookmark, resolveConversation, t],
  );

  const addMessageToNote = useCallback(
    (
      sessionId: string,
      message: MessageQuote,
      trigger?: HTMLElement | null,
    ) => {
      const conversation = resolveConversation(sessionId);
      if (!conversation) {
        toast.info(t("composer.sourceUnavailable"));
        return;
      }
      const clip = buildMessageClip(conversation, message);
      if (!clip) return;
      openAddToNote(clip, trigger);
    },
    [openAddToNote, resolveConversation, t],
  );

  const value = useMemo<ChatClipContextValue | null>(
    () => (enabled ? { bookmarkMessage, addMessageToNote } : null),
    [addMessageToNote, bookmarkMessage, enabled],
  );

  return (
    <ChatClipContext.Provider value={value}>
      {children}
      {enabled && (
        <ChatSelectionToolbar
          suspended={Boolean(dialogTarget)}
          resolveConversation={resolveConversation}
          onBookmark={quickBookmark}
          onAddToNote={openAddToNote}
        />
      )}
      {dialogTarget && (
        <Suspense fallback={null}>
          <AddToNoteDialog
            target={dialogTarget}
            onClose={() => setDialogTarget(undefined)}
          />
        </Suspense>
      )}
    </ChatClipContext.Provider>
  );
}

type FloatingState = {
  x: number;
  y: number;
  below: boolean;
};

function ChatSelectionToolbar({
  suspended,
  resolveConversation,
  onBookmark,
  onAddToNote,
}: {
  suspended: boolean;
  resolveConversation: (sessionId: string) => ConversationLinkAttrs | null;
  onBookmark: (clip: NoteClipPayload) => void;
  onAddToNote: (clip: NoteClipPayload) => void;
}) {
  const { t } = useTranslation();
  const [position, setPosition] = useState<FloatingState | null>(null);
  const draggingRef = useRef(false);
  const toolbarRef = useRef<HTMLDivElement>(null);

  const refresh = useCallback(() => {
    if (suspended || draggingRef.current) {
      setPosition(null);
      return;
    }
    const found = getValidClipSelection();
    if (!found) {
      setPosition(null);
      return;
    }
    const { rect } = found;
    const viewportW = window.innerWidth;
    const viewportH = window.innerHeight;
    if (rect.bottom < 0 || rect.top > viewportH || rect.right < 0 || rect.left > viewportW) {
      setPosition(null);
      return;
    }
    const margin = 12;
    const estimatedHalfWidth = 104;
    const centerX = rect.left + rect.width / 2;
    const x = Math.max(
      margin + estimatedHalfWidth,
      Math.min(viewportW - margin - estimatedHalfWidth, centerX),
    );
    const below = rect.top < 56;
    const y = below
      ? Math.min(viewportH - margin, rect.bottom + 8)
      : Math.max(margin, rect.top - 8);
    setPosition({ x, y, below });
  }, [suspended]);

  useEffect(() => {
    if (suspended) {
      setPosition(null);
      return;
    }
    let frame = 0;
    const scheduleRefresh = () => {
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(refresh);
    };

    const isPrimaryDrag = (event: PointerEvent) =>
      event.button === 0 && !event.ctrlKey;

    const onPointerDown = (event: PointerEvent) => {
      const target = event.target as Node | null;
      if (target && toolbarRef.current?.contains(target)) return;
      cancelAnimationFrame(frame);
      setPosition(null);
      draggingRef.current = isPrimaryDrag(event);
    };
    const onPointerUp = (event: PointerEvent) => {
      const target = event.target as Node | null;
      if (target && toolbarRef.current?.contains(target)) return;
      draggingRef.current = false;
      if (!isPrimaryDrag(event)) return;
      scheduleRefresh();
    };
    const onContextMenu = () => {
      cancelAnimationFrame(frame);
      draggingRef.current = false;
      setPosition(null);
    };
    const onKeyUp = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        setPosition(null);
        return;
      }
      if (event.key === "F10" || event.key === "ContextMenu") {
        return;
      }
      if (event.shiftKey || event.key === "a" || event.key === "A") {
        scheduleRefresh();
      }
    };
    const onSelectionChange = () => {
      if (draggingRef.current) return;
      const sel = window.getSelection();
      if (!sel || sel.isCollapsed) {
        setPosition(null);
        return;
      }
      scheduleRefresh();
    };
    const onScroll = () => setPosition(null);
    const onResize = () => scheduleRefresh();

    const onPointerCancel = () => {
      draggingRef.current = false;
    };
    document.addEventListener("pointerdown", onPointerDown, true);
    document.addEventListener("pointerup", onPointerUp, true);
    document.addEventListener("pointercancel", onPointerCancel, true);
    document.addEventListener("contextmenu", onContextMenu, true);
    document.addEventListener("keyup", onKeyUp, true);
    document.addEventListener("selectionchange", onSelectionChange);
    document.addEventListener("scroll", onScroll, true);
    window.addEventListener("resize", onResize);
    return () => {
      cancelAnimationFrame(frame);
      document.removeEventListener("pointerdown", onPointerDown, true);
      document.removeEventListener("pointerup", onPointerUp, true);
      document.removeEventListener("pointercancel", onPointerCancel, true);
      document.removeEventListener("contextmenu", onContextMenu, true);
      document.removeEventListener("keyup", onKeyUp, true);
      document.removeEventListener("selectionchange", onSelectionChange);
      document.removeEventListener("scroll", onScroll, true);
      window.removeEventListener("resize", onResize);
    };
  }, [refresh, suspended]);

  const captureCurrentSelection = (): NoteClipPayload | null => {
    const found = getValidClipSelection();
    if (!found) {
      setPosition(null);
      return null;
    }
    const conversation = resolveConversation(found.sessionId);
    if (!conversation) {
      toast.info(t("composer.sourceUnavailable"));
      setPosition(null);
      return null;
    }
    const clip = buildSelectionClip(
      conversation,
      found.messageEl,
      found.range,
      found.runId,
      found.role,
    );
    window.getSelection()?.removeAllRanges();
    setPosition(null);
    return clip;
  };

  if (!position) return null;

  return createPortal(
    <div
      ref={toolbarRef}
      role="toolbar"
      aria-label={t("tasks.selectionClipActions")}
      className="chat-selection-toolbar floating-surface fixed z-50 flex items-center gap-0.5 rounded-full p-1"
      style={{
        left: `${position.x}px`,
        top: `${position.y}px`,
        transform: position.below
          ? "translate(-50%, 0)"
          : "translate(-50%, -100%)",
      }}
      onMouseDown={(event) => event.preventDefault()}
    >
      <Button
        type="button"
        variant="ghost"
        size="xs"
        className="h-7 gap-1.5 rounded-full px-2.5 text-[12px] font-medium"
        onClick={() => {
          const clip = captureCurrentSelection();
          if (clip) onBookmark(clip);
        }}
      >
        <Bookmark className="size-3.5" aria-hidden="true" />
        <span>{t("tasks.bookmark")}</span>
      </Button>
      <span
        className="h-3.5 w-px bg-border"
        aria-hidden="true"
      />
      <Button
        type="button"
        variant="ghost"
        size="xs"
        className="h-7 gap-1.5 rounded-full px-2.5 text-[12px] font-medium"
        onClick={() => {
          const clip = captureCurrentSelection();
          if (clip) onAddToNote(clip);
        }}
      >
        <NotebookPen className="size-3.5" aria-hidden="true" />
        <span>{t("tasks.addToNote")}…</span>
      </Button>
    </div>,
    document.body,
  );
}
