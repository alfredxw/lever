import {
  createContext,
  lazy,
  Suspense,
  useCallback,
  useContext,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { createPortal } from "react-dom";
import type { JSONContent } from "@tiptap/core";
import { Bookmark, NotebookPen, Quote } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { APIError } from "@/api/client";
import {
  canWriteHostNotes,
  HostProvider,
  useHost,
  useHostRegistry,
  type HostId,
  type HostRuntime,
} from "@/api/hostContext";
import type { MessageQuote, Overview } from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import type { AddToNoteTarget } from "@/features/tasks/AddToNoteDialog";
import type { ConversationLinkAttrs } from "@/features/tasks/ConversationLinkView";
import type { NoteClipPayload } from "@/features/tasks/noteConversationLink";
import { ComposerContext } from "./ComposerContext";
import { displayChatTitle } from "./conversationTitle";
import {
  clampToolbarX,
  resolveSelectionToolbarActions,
} from "./selectionQuote";

const loadChatClip = () => import("./chatClip");

const AddToNoteDialog = lazy(
  () => import("@/features/tasks/AddToNoteDialog"),
);

export type ChatClipContextValue = {
  bookmarkMessage: (
    sessionId: string,
    message: MessageQuote,
    hostId?: HostId,
  ) => void;
  addMessageToNote: (
    sessionId: string,
    message: MessageQuote,
    trigger?: HTMLElement | null,
    hostId?: HostId,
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
const MESSAGE_SCOPE_SELECTOR =
  "[data-clip-run][data-clip-session], .user-message, .agent-message, .comparison-response";

function elementOf(node: Node | null): Element | null {
  if (!node) return null;
  return node.nodeType === Node.ELEMENT_NODE
    ? (node as Element)
    : node.parentElement;
}

type ClipTarget = {
  messageEl: HTMLElement;
  sessionId: string;
  runId: string;
  role: "user" | "assistant";
};

function getValidClipSelection(): {
  range: Range;
  rect: DOMRect;
  hostId?: HostId;
  clipTarget: ClipTarget | null;
  composerKey: string;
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

  const startRoot = startEl.closest(TEXT_ROOT_SELECTOR);
  const endRoot = endEl.closest(TEXT_ROOT_SELECTOR);
  if (!startRoot || !endRoot) return null;

  const startScope = startEl.closest<HTMLElement>(MESSAGE_SCOPE_SELECTOR);
  const endScope = endEl.closest<HTMLElement>(MESSAGE_SCOPE_SELECTOR);
  if (!startScope || startScope !== endScope) return null;

  const startHostEl = startEl.closest<HTMLElement>("[data-clip-host]");
  const endHostEl = endEl.closest<HTMLElement>("[data-clip-host]");
  if (startHostEl !== endHostEl) return null;
  const hostId = (startHostEl?.dataset.clipHost || undefined) as
    | HostId
    | undefined;

  let clipTarget: ClipTarget | null = null;
  const startMessage = startEl.closest<HTMLElement>(
    "[data-clip-run][data-clip-session]",
  );
  const endMessage = endEl.closest<HTMLElement>(
    "[data-clip-run][data-clip-session]",
  );
  if (startMessage && startMessage === endMessage) {
    const sessionId = startMessage.dataset.clipSession ?? "";
    const runId = startMessage.dataset.clipRun ?? "";
    const rawRole = startMessage.dataset.clipRole;
    const role =
      rawRole === "user"
        ? "user"
        : rawRole === "assistant"
          ? "assistant"
          : null;
    if (sessionId && runId && role) {
      clipTarget = { messageEl: startMessage, sessionId, runId, role };
    }
  }

  const startComposerEl = startEl.closest<HTMLElement>("[data-clip-composer]");
  const endComposerEl = endEl.closest<HTMLElement>("[data-clip-composer]");
  const composerKey =
    startComposerEl && startComposerEl === endComposerEl
      ? (startComposerEl.dataset.clipComposer ?? "")
      : "";

  if (!clipTarget && !composerKey) return null;

  const rect = range.getBoundingClientRect();
  if (rect.width === 0 && rect.height === 0) return null;

  return { range, rect, hostId, clipTarget, composerKey };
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
  const registry = useHostRegistry();
  const defaultHost = useHost();
  const composer = useContext(ComposerContext);
  const registryRef = useRef(registry);
  registryRef.current = registry;
  const defaultHostRef = useRef(defaultHost);
  defaultHostRef.current = defaultHost;
  const composerRef = useRef(composer);
  composerRef.current = composer;
  const tRef = useRef(t);
  tRef.current = t;
  const [dialogTarget, setDialogTarget] = useState<{
    hostId: HostId;
    target: AddToNoteTarget;
  }>();

  const resolveHost = useCallback(
    (hostId?: HostId): HostRuntime =>
      (hostId ? registryRef.current.getHost(hostId) : undefined) ??
      defaultHostRef.current,
    [],
  );

  const canClipForHost = useCallback(
    (hostId?: HostId): boolean => canWriteHostNotes(resolveHost(hostId)),
    [resolveHost],
  );

  const resolveConversation = useCallback(
    (sessionId: string, hostId?: HostId): ConversationLinkAttrs | null => {
      if (!sessionId) return null;
      const targetHost = resolveHost(hostId);
      const overview =
        targetHost.client.getQueryData<Overview>(["overview"]) ??
        registryRef.current.overviews.get(targetHost.id)?.data;
      const session = overview?.conversations.find(
        (item) => item.id === sessionId,
      );
      if (!session) return null;
      const chat = overview?.chats.find((item) => item.id === session.chatId);
      const kind = session.kind === "topic" ? "topic" : "chat";
      const translate = tRef.current;
      const label =
        kind === "topic"
          ? session.title || translate("chat.topic")
          : (chat && displayChatTitle(chat, translate)) ||
            translate("workspace.chat");
      return {
        id: session.id,
        chatId: session.chatId,
        kind,
        label,
        agentId: session.agentId || chat?.agentId || "",
      };
    },
    [resolveHost],
  );

  const quickBookmark = useCallback(
    (clip: NoteClipPayload, hostId?: HostId) => {
      const targetHost = resolveHost(hostId);
      const translate = tRef.current;
      void import("@/features/tasks/useTaskNote")
        .then(({ saveClipToDefaultNote }) =>
          saveClipToDefaultNote(
            clip,
            translate("tasks.bookmarksNoteTitle"),
            targetHost.client,
          ),
        )
        .then(({ note, insertedBlocks }) => {
          const title = note.title.trim() || translate("tasks.note");
          const activeComposer = composerRef.current;
          toast.success(translate("tasks.bookmarkedToNote", { title }), {
            action: activeComposer?.openReference
              ? {
                  label: translate("tasks.openNote"),
                  onClick: () =>
                    void composerRef.current?.openReference?.(
                      { kind: "note", id: note.id, name: title, path: "" },
                      {},
                      targetHost.id,
                    ),
                }
              : undefined,
            cancel: {
              label: translate("tasks.changeNote"),
              onClick: () =>
                setDialogTarget({
                  hostId: targetHost.id,
                  target: {
                    conversation: clip.conversation,
                    clip,
                    moveFrom: { noteId: note.id, blocks: insertedBlocks },
                  },
                }),
            },
          });
        })
        .catch((error) => {
          toast.error(
            formatClipError(
              error,
              translate("tasks.notesDirectoryUnavailable"),
            ),
          );
        });
    },
    [resolveHost],
  );

  const openAddToNote = useCallback(
    (
      clip: NoteClipPayload,
      hostId?: HostId,
      trigger?: HTMLElement | null,
    ) => {
      const targetHost = resolveHost(hostId);
      setDialogTarget({
        hostId: targetHost.id,
        target: {
          conversation: clip.conversation,
          clip,
          trigger,
        },
      });
    },
    [resolveHost],
  );

  const quoteSelection = useCallback(
    (composerKey: string, content: JSONContent[], hostId?: HostId) => {
      if (!composerKey || !content.length) return;
      const targetHost = resolveHost(hostId);
      composerRef.current?.reply?.(composerKey, content, targetHost.id);
    },
    [resolveHost],
  );

  const bookmarkMessage = useCallback(
    (sessionId: string, message: MessageQuote, hostId?: HostId) => {
      const targetHost = resolveHost(hostId);
      const conversation = resolveConversation(sessionId, targetHost.id);
      if (!conversation) {
        toast.info(tRef.current("composer.sourceUnavailable"));
        return;
      }
      void loadChatClip().then(({ buildMessageClip }) => {
        const clip = buildMessageClip(conversation, message);
        if (!clip) return;
        quickBookmark(clip, targetHost.id);
      });
    },
    [quickBookmark, resolveConversation, resolveHost],
  );

  const addMessageToNote = useCallback(
    (
      sessionId: string,
      message: MessageQuote,
      trigger?: HTMLElement | null,
      hostId?: HostId,
    ) => {
      const targetHost = resolveHost(hostId);
      const conversation = resolveConversation(sessionId, targetHost.id);
      if (!conversation) {
        toast.info(tRef.current("composer.sourceUnavailable"));
        return;
      }
      void loadChatClip().then(({ buildMessageClip }) => {
        const clip = buildMessageClip(conversation, message);
        if (!clip) return;
        openAddToNote(clip, targetHost.id, trigger);
      });
    },
    [openAddToNote, resolveConversation, resolveHost],
  );

  const hasComposerReply = Boolean(composer?.reply);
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
          canClipForHost={canClipForHost}
          resolveConversation={resolveConversation}
          onQuoteSelection={hasComposerReply ? quoteSelection : undefined}
          onBookmark={quickBookmark}
          onAddToNote={openAddToNote}
        />
      )}
      {dialogTarget && (
        <HostProvider host={resolveHost(dialogTarget.hostId)}>
          <Suspense fallback={null}>
            <AddToNoteDialog
              target={dialogTarget.target}
              onClose={() => setDialogTarget(undefined)}
            />
          </Suspense>
        </HostProvider>
      )}
    </ChatClipContext.Provider>
  );
}

type FloatingState = {
  centerX: number;
  x: number;
  y: number;
  below: boolean;
  canQuote: boolean;
  canClip: boolean;
};

function ChatSelectionToolbar({
  suspended,
  canClipForHost,
  resolveConversation,
  onQuoteSelection,
  onBookmark,
  onAddToNote,
}: {
  suspended: boolean;
  canClipForHost: (hostId?: HostId) => boolean;
  resolveConversation: (
    sessionId: string,
    hostId?: HostId,
  ) => ConversationLinkAttrs | null;
  onQuoteSelection?: (
    composerKey: string,
    content: JSONContent[],
    hostId?: HostId,
  ) => void;
  onBookmark: (clip: NoteClipPayload, hostId?: HostId) => void;
  onAddToNote: (clip: NoteClipPayload, hostId?: HostId) => void;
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
    const { canQuote, canClip } = resolveSelectionToolbarActions({
      hasClipTarget: Boolean(found.clipTarget),
      canWriteNotes: canClipForHost(found.hostId),
      hasComposerTarget: Boolean(found.composerKey),
      canReply: Boolean(onQuoteSelection),
    });
    if (!canQuote && !canClip) {
      setPosition(null);
      return;
    }
    const { rect } = found;
    const viewportW = window.innerWidth;
    const viewportH = window.innerHeight;
    if (
      rect.bottom < 0 ||
      rect.top > viewportH ||
      rect.right < 0 ||
      rect.left > viewportW
    ) {
      setPosition(null);
      return;
    }
    const margin = 12;
    const estimatedHalfWidth =
      ((canQuote ? 76 : 0) + (canClip ? 204 : 0)) / 2 || 76;
    const centerX = rect.left + rect.width / 2;
    const x = clampToolbarX(centerX, estimatedHalfWidth, viewportW, margin);
    const below = rect.top < 56;
    const y = below
      ? Math.min(viewportH - margin, rect.bottom + 8)
      : Math.max(margin, rect.top - 8);
    setPosition({ centerX, x, y, below, canQuote, canClip });
  }, [canClipForHost, onQuoteSelection, suspended]);

  useLayoutEffect(() => {
    if (!position || !toolbarRef.current) return;
    const width = toolbarRef.current.getBoundingClientRect().width;
    if (width <= 0) return;
    const clampedX = clampToolbarX(
      position.centerX,
      width / 2,
      window.innerWidth,
      12,
    );
    if (Math.abs(clampedX - position.x) > 1) {
      setPosition((current) =>
        current ? { ...current, x: clampedX } : current,
      );
    }
  }, [position]);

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

  useEffect(() => {
    if (position) void loadChatClip();
  }, [position]);

  const captureCurrentSelection = async (): Promise<{
    clip: NoteClipPayload;
    hostId?: HostId;
  } | null> => {
    const found = getValidClipSelection();
    if (!found || !found.clipTarget) {
      setPosition(null);
      return null;
    }
    const conversation = resolveConversation(
      found.clipTarget.sessionId,
      found.hostId,
    );
    if (!conversation) {
      toast.info(t("composer.sourceUnavailable"));
      setPosition(null);
      return null;
    }
    const clonedRange = found.range.cloneRange();
    const { messageEl, runId, role } = found.clipTarget;
    const hostId = found.hostId;
    window.getSelection()?.removeAllRanges();
    setPosition(null);
    const { buildSelectionClip } = await loadChatClip();
    const clip = buildSelectionClip(
      conversation,
      messageEl,
      clonedRange,
      runId,
      role,
    );
    return clip ? { clip, hostId } : null;
  };

  const handleQuoteSelection = () => {
    const found = getValidClipSelection();
    if (!found || !found.composerKey || !onQuoteSelection) {
      setPosition(null);
      return;
    }
    const clonedRange = found.range.cloneRange();
    const { composerKey, hostId } = found;
    window.getSelection()?.removeAllRanges();
    setPosition(null);
    void loadChatClip().then(({ buildSelectionQuoteContent }) => {
      const content = buildSelectionQuoteContent(clonedRange);
      if (content.length) {
        onQuoteSelection(composerKey, content, hostId);
      }
    });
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
      {position.canQuote && (
        <Button
          type="button"
          variant="ghost"
          size="xs"
          className="h-7 gap-1.5 rounded-full px-2.5 text-[12px] font-medium"
          onClick={handleQuoteSelection}
        >
          <Quote className="size-3.5" aria-hidden="true" />
          <span>{t("chat.quoteSelection")}</span>
        </Button>
      )}
      {position.canQuote && position.canClip && (
        <span className="h-3.5 w-px bg-border" aria-hidden="true" />
      )}
      {position.canClip && (
        <>
          <Button
            type="button"
            variant="ghost"
            size="xs"
            className="h-7 gap-1.5 rounded-full px-2.5 text-[12px] font-medium"
            onClick={() => {
              void captureCurrentSelection().then((captured) => {
                if (captured) onBookmark(captured.clip, captured.hostId);
              });
            }}
          >
            <Bookmark className="size-3.5" aria-hidden="true" />
            <span>{t("tasks.bookmark")}</span>
          </Button>
          <span className="h-3.5 w-px bg-border" aria-hidden="true" />
          <Button
            type="button"
            variant="ghost"
            size="xs"
            className="h-7 gap-1.5 rounded-full px-2.5 text-[12px] font-medium"
            onClick={() => {
              void captureCurrentSelection().then((captured) => {
                if (captured) onAddToNote(captured.clip, captured.hostId);
              });
            }}
          >
            <NotebookPen className="size-3.5" aria-hidden="true" />
            <span>{t("tasks.addToNote")}…</span>
          </Button>
        </>
      )}
    </div>,
    document.body,
  );
}
