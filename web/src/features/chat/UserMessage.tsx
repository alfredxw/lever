import {
  memo,
  useCallback,
  useEffect,
  useId,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { ChevronDown } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useHost } from "@/api/hostContext";
import { runSendKey } from "@/api/sendCache";
import type { Message as MessageData, Run } from "@/api/types.gen";
import { Bubble, BubbleContent } from "@/components/ui/bubble";
import { Message, MessageContent } from "@/components/ui/message";
import { usePrefersReducedMotion } from "@/hooks/usePrefersReducedMotion";
import { Attachments } from "./Attachments";
import { MessageInput } from "./References";
import { MessageActions, type MessageActionHandlers } from "./MessageActions";
import { QuotedMessage } from "./QuotedMessage";

export const USER_MESSAGE_REVEAL_EVENT = "lever:expand-user-message";

// ~6 lines at leading-relaxed (1.625); require ~1.5+ extra lines before folding
// so short/medium messages aren't pointlessly truncated.
const USER_MESSAGE_COLLAPSED_EM = 9.75;
const USER_MESSAGE_OVERFLOW_TOLERANCE_EM = 2.5;
const TOGGLE_ANIMATION_FALLBACK_MS = 280;
// 12.25em is always >122px even at 10px font-size, so heights below this
// cannot be collapsible and never need getComputedStyle / querySelector.
const MIN_POSSIBLE_COLLAPSE_PX = 120;

type BodyResizeCallback = (height: number, width: number) => void;
let sharedBodyObserver: ResizeObserver | null = null;
const sharedBodyCallbacks = new WeakMap<Element, BodyResizeCallback>();

function observeCollapsibleBody(
  element: Element,
  callback: BodyResizeCallback,
): () => void {
  if (typeof ResizeObserver === "undefined") return () => {};
  if (!sharedBodyObserver) {
    sharedBodyObserver = new ResizeObserver((entries) => {
      for (const entry of entries) {
        const cb = sharedBodyCallbacks.get(entry.target);
        if (!cb) continue;
        const height =
          entry.borderBoxSize?.[0]?.blockSize ?? entry.contentRect.height;
        const width =
          entry.borderBoxSize?.[0]?.inlineSize ?? entry.contentRect.width;
        cb(height, width);
      }
    });
  }
  sharedBodyCallbacks.set(element, callback);
  sharedBodyObserver.observe(element);
  return () => {
    sharedBodyCallbacks.delete(element);
    sharedBodyObserver?.unobserve(element);
  };
}

export function CollapsibleUserMessageBody({
  messageKey,
  mayOverflow = true,
  children,
}: {
  messageKey?: string;
  mayOverflow?: boolean;
  children: ReactNode;
}) {
  const { t } = useTranslation();
  const contentId = useId();
  const bodyRef = useRef<HTMLDivElement>(null);
  const viewportRef = useRef<HTMLDivElement>(null);
  const innerRef = useRef<HTMLDivElement>(null);
  const cleanupAnimRef = useRef<(() => void) | null>(null);
  const prevKeyRef = useRef(messageKey);
  const cachedFontSizeRef = useRef<number | null>(null);
  const prefersReducedMotion = usePrefersReducedMotion();

  const [expanded, setExpanded] = useState(false);
  // A virtual row can remount just above the viewport. Reserve the folded
  // height until the inner body is measured, or its full height can push
  // the row out of the render window before the collapse takes effect.
  const [collapsible, setCollapsible] = useState<boolean>();
  const [hasInlinePreview, setHasInlinePreview] = useState(false);

  const clearAnimation = useCallback(() => {
    cleanupAnimRef.current?.();
    cleanupAnimRef.current = null;
  }, []);

  useEffect(() => {
    if (prevKeyRef.current === messageKey) return;
    prevKeyRef.current = messageKey;
    clearAnimation();
    setExpanded(false);
  }, [messageKey, clearAnimation]);

  useEffect(() => clearAnimation, [clearAnimation]);

  useEffect(() => {
    if (!mayOverflow) {
      setCollapsible(undefined);
      setHasInlinePreview(false);
      return;
    }
    const inner = innerRef.current;
    if (!inner) return;

    const applyMetrics = (height: number, width: number) => {
      // Ignore hidden panels (e.g. content-visibility: hidden inactive tabs).
      if (height <= 0 || width <= 0) return;
      if (height <= MIN_POSSIBLE_COLLAPSE_PX) {
        setCollapsible(false);
        setHasInlinePreview((prev) => (prev ? false : prev));
        return;
      }
      const inlinePreviewOpen = Boolean(
        inner.querySelector(".chat-inline-html-preview"),
      );
      setHasInlinePreview((prev) =>
        prev === inlinePreviewOpen ? prev : inlinePreviewOpen,
      );
      const fontSize =
        cachedFontSizeRef.current ??
        (cachedFontSizeRef.current =
          parseFloat(getComputedStyle(inner).fontSize) || 14);
      const threshold =
        fontSize *
        (USER_MESSAGE_COLLAPSED_EM + USER_MESSAGE_OVERFLOW_TOLERANCE_EM);
      const nextCollapsible = !inlinePreviewOpen && height > threshold;
      setCollapsible(nextCollapsible);
    };

    if (typeof ResizeObserver === "undefined") {
      const rect = inner.getBoundingClientRect();
      applyMetrics(rect.height, rect.width);
      return;
    }
    return observeCollapsibleBody(inner, applyMetrics);
  }, [messageKey, mayOverflow]);

  // Allow conversation find / clip reveal to auto-expand collapsed messages.
  useEffect(() => {
    const node = bodyRef.current;
    if (!node) return;
    const handleReveal = () => {
      clearAnimation();
      setExpanded(true);
    };
    node.addEventListener(USER_MESSAGE_REVEAL_EVENT, handleReveal);
    return () => {
      node.removeEventListener(USER_MESSAGE_REVEAL_EVENT, handleReveal);
    };
  }, [clearAnimation]);

  const canCollapse = collapsible && !hasInlinePreview;
  const isCollapsed = canCollapse && !expanded;

  const handleToggle = useCallback(() => {
    const viewport = viewportRef.current;
    const inner = innerRef.current;
    const nextExpanded = !expanded;

    clearAnimation();
    if (!viewport || !inner || prefersReducedMotion) {
      setExpanded(nextExpanded);
      return;
    }

    const currentHeight = Math.round(viewport.getBoundingClientRect().height);
    const fullHeight = Math.round(inner.getBoundingClientRect().height);
    const fontSize = parseFloat(getComputedStyle(inner).fontSize) || 14;
    const collapsedHeight = Math.round(fontSize * USER_MESSAGE_COLLAPSED_EM);
    const targetHeight = nextExpanded ? fullHeight : collapsedHeight;

    if (Math.abs(targetHeight - currentHeight) <= 1) {
      setExpanded(nextExpanded);
      return;
    }

    viewport.dataset.animating = "true";
    viewport.style.transition = "none";
    viewport.style.height = `${currentHeight}px`;
    // Commit starting height before transitioning to target height.
    void viewport.offsetHeight;
    viewport.style.transition = "";
    viewport.style.height = `${targetHeight}px`;
    setExpanded(nextExpanded);

    const finish = () => {
      viewport.removeEventListener("transitionend", onTransitionEnd);
      window.clearTimeout(timer);
      viewport.style.height = "";
      viewport.style.transition = "";
      delete viewport.dataset.animating;
      cleanupAnimRef.current = null;
    };
    const onTransitionEnd = (event: TransitionEvent) => {
      if (event.target === viewport && event.propertyName === "height") {
        finish();
      }
    };
    viewport.addEventListener("transitionend", onTransitionEnd);
    const timer = window.setTimeout(finish, TOGGLE_ANIMATION_FALLBACK_MS);
    cleanupAnimRef.current = finish;
  }, [expanded, prefersReducedMotion, clearAnimation]);

  const toggleLabel = t(
    expanded ? "chat.collapseUserMessage" : "chat.expandUserMessage",
  );

  return (
    <div
      ref={bodyRef}
      className="user-message-body"
      data-collapsible={canCollapse ? "true" : undefined}
      data-collapsed={isCollapsed ? "true" : undefined}
      data-user-message-collapsed={isCollapsed ? "true" : undefined}
    >
      <div
        ref={viewportRef}
        id={contentId}
        className="user-message-body-viewport"
        data-measuring={
          mayOverflow && collapsible === undefined && !expanded ? "" : undefined
        }
      >
        <div ref={innerRef} className="user-message-body-inner flex flex-col gap-2">
          {children}
        </div>
      </div>
      {canCollapse && (
        <div className="user-message-toggle-wrap">
          <button
            type="button"
            className="user-message-toggle"
            aria-expanded={expanded}
            aria-controls={contentId}
            aria-label={toggleLabel}
            title={toggleLabel}
            onClick={handleToggle}
          >
            <ChevronDown
              className="user-message-toggle-icon"
              aria-hidden="true"
            />
          </button>
        </div>
      )}
    </div>
  );
}

export const UserMessage = memo(function UserMessage({
  sessionId,
  message: run,
  apiBase,
  showAttachments = true,
  previewFiles = true,
  archived,
  onQuote,
  onForward,
  onEdit,
  children,
  leadingAction,
  footerActions,
}: {
  sessionId?: string;
  message: MessageData;
  apiBase?: string;
  showAttachments?: boolean;
  previewFiles?: boolean;
  archived?: boolean;
  children?: ReactNode;
  leadingAction?: ReactNode;
  footerActions?: ReactNode;
  onEdit?: () => void;
} & MessageActionHandlers) {
  const { t } = useTranslation();
  const host = useHost();
  const resolvedApiBase = apiBase ?? host.apiBaseUrl();
  const clipSessionId = sessionId;
  const hasPromptContent = Boolean(run.input || run.references?.length);
  return (
    <Message
      align="end"
      className="user-message"
      role="group"
      aria-label={t("chat.you")}
      data-clip-host={host.id}
      data-clip-session={clipSessionId || undefined}
      data-clip-run={run.id || undefined}
      data-clip-role="user"
    >
      <MessageContent>
        {showAttachments && (
          <Attachments
            files={run.attachments ?? []}
            apiBase={resolvedApiBase}
            previewHTML={previewFiles}
          />
        )}
        {(hasPromptContent || run.quote || children) && (
          <Bubble align="end" variant="muted">
            <BubbleContent className="flex flex-col gap-2">
              {run.quote && <QuotedMessage quote={run.quote} />}
              {hasPromptContent && (
                <CollapsibleUserMessageBody
                  messageKey={runSendKey(run as Pick<Run, "id" | "commandId">)}
                  mayOverflow={
                    Boolean(run.references?.length) ||
                    run.input.length > 80 ||
                    run.input.includes("\n")
                  }
                >
                  <MessageInput
                    text={run.input}
                    previewEndpoint={
                      previewFiles
                        ? `${resolvedApiBase}/runs/${encodeURIComponent(run.id)}/preview`
                        : undefined
                    }
                    references={run.references}
                    sessionId={sessionId}
                  />
                </CollapsibleUserMessageBody>
              )}
              {children}
            </BubbleContent>
          </Bubble>
        )}
        <MessageActions
          sessionId={clipSessionId}
          message={{
            runId: run.id,
            role: "user",
            author: t("chat.you"),
            text:
              run.input ||
              run.quote?.text ||
              (run.attachments ?? [])
                .map((file) => `[${file.name}]`)
                .join("\n"),
          }}
          timestamp={run.createdAt}
          disabled={archived}
          onQuote={onQuote}
          onForward={onForward}
          onEdit={onEdit}
          leadingAction={leadingAction}
        >
          {footerActions}
        </MessageActions>
      </MessageContent>
    </Message>
  );
});
