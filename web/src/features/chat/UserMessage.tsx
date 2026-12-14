import {
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { ChevronDown } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useHost } from "@/api/hostContext";
import type { Message as MessageData } from "@/api/types.gen";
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

export function CollapsibleUserMessageBody({
  messageKey,
  children,
}: {
  messageKey?: string;
  children: ReactNode;
}) {
  const { t } = useTranslation();
  const contentId = useId();
  const bodyRef = useRef<HTMLDivElement>(null);
  const viewportRef = useRef<HTMLDivElement>(null);
  const innerRef = useRef<HTMLDivElement>(null);
  const cleanupAnimRef = useRef<(() => void) | null>(null);
  const prevKeyRef = useRef(messageKey);
  const prefersReducedMotion = usePrefersReducedMotion();

  const [expanded, setExpanded] = useState(false);
  const [collapsible, setCollapsible] = useState(false);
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

  useLayoutEffect(() => {
    const inner = innerRef.current;
    if (!inner) return;

    const measure = () => {
      const rect = inner.getBoundingClientRect();
      // Ignore hidden panels (e.g. content-visibility: hidden inactive tabs).
      if (rect.height <= 0 || rect.width <= 0) return;
      const inlinePreviewOpen = Boolean(
        inner.querySelector(".chat-inline-html-preview"),
      );
      setHasInlinePreview((prev) =>
        prev === inlinePreviewOpen ? prev : inlinePreviewOpen,
      );
      const fontSize = parseFloat(getComputedStyle(inner).fontSize) || 14;
      const threshold =
        fontSize *
        (USER_MESSAGE_COLLAPSED_EM + USER_MESSAGE_OVERFLOW_TOLERANCE_EM);
      const nextCollapsible = !inlinePreviewOpen && rect.height > threshold;
      setCollapsible((prev) =>
        prev === nextCollapsible ? prev : nextCollapsible,
      );
    };

    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(inner);
    return () => observer.disconnect();
  }, [messageKey]);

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

export function UserMessage({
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
                <CollapsibleUserMessageBody messageKey={run.id}>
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
}
