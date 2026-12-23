import { memo, useCallback, useEffect, useRef, useState } from "react";
import { AlertTriangle, Bell, X } from "lucide-react";
import { useTranslation } from "react-i18next";
import { defaultRehypePlugins, type Components } from "streamdown";
import type { ScriptNotification } from "@/api/types.gen";
import { MessageResponse } from "@/components/ai-elements/message-response";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import {
  isRichNotificationBody,
  safeNotificationHref,
} from "./scriptNotificationToastModel";

const notificationRehypePlugins = [defaultRehypePlugins.sanitize];

const notificationMarkdownComponents: Components = {
  h1: ({ children }) => (
    <h3 className="mt-2.5 mb-1 first:mt-0 text-[13px] font-semibold leading-snug tracking-[-0.01em] text-popover-foreground">
      {children}
    </h3>
  ),
  h2: ({ children }) => (
    <h3 className="mt-2.5 mb-1 first:mt-0 text-[12.5px] font-semibold leading-snug tracking-[-0.01em] text-popover-foreground">
      {children}
    </h3>
  ),
  h3: ({ children }) => (
    <h4 className="mt-2.5 mb-1 first:mt-0 text-[12.5px] font-semibold leading-snug tracking-[-0.01em] text-popover-foreground">
      {children}
    </h4>
  ),
  h4: ({ children }) => (
    <h5 className="mt-2 mb-1 first:mt-0 text-[12px] font-semibold leading-snug text-popover-foreground">
      {children}
    </h5>
  ),
  h5: ({ children }) => (
    <h6 className="mt-2 mb-1 first:mt-0 text-[12px] font-semibold leading-snug text-popover-foreground">
      {children}
    </h6>
  ),
  h6: ({ children }) => (
    <h6 className="mt-2 mb-1 first:mt-0 text-[12px] font-medium leading-snug text-popover-foreground">
      {children}
    </h6>
  ),
  p: ({ children }) => (
    <p className="my-1.5 first:mt-0 last:mb-0 whitespace-pre-line break-words text-[12.5px] leading-[1.55] text-muted-foreground">
      {children}
    </p>
  ),
  strong: ({ children }) => (
    <strong className="font-semibold text-popover-foreground">
      {children}
    </strong>
  ),
  ul: ({ children }) => (
    <ul className="my-1.5 first:mt-0 last:mb-0 list-disc space-y-1 pl-4 text-[12.5px] leading-[1.5] text-muted-foreground">
      {children}
    </ul>
  ),
  ol: ({ children }) => (
    <ol className="my-1.5 first:mt-0 last:mb-0 list-decimal space-y-1 pl-4 text-[12.5px] leading-[1.5] text-muted-foreground">
      {children}
    </ol>
  ),
  li: ({ children }) => (
    <li className="whitespace-pre-line break-words [&>p]:my-0">{children}</li>
  ),
  blockquote: ({ children }) => (
    <blockquote className="my-1.5 first:mt-0 last:mb-0 border-l-2 border-border pl-2.5 text-muted-foreground">
      {children}
    </blockquote>
  ),
  hr: () => <hr className="my-2 border-border/60" />,
  inlineCode: ({ children }) => (
    <code className="rounded bg-muted px-1 py-px font-mono text-[11.5px] text-popover-foreground break-words">
      {children}
    </code>
  ),
  code: ({ children }) => (
    <pre className="my-1.5 first:mt-0 last:mb-0 max-h-36 overflow-auto rounded-md border border-border/60 bg-muted/60 px-2.5 py-2 font-mono text-[11.5px] leading-[1.45] text-popover-foreground">
      <code>{String(children ?? "").replace(/\n$/, "")}</code>
    </pre>
  ),
  table: ({ children }) => (
    <div className="my-2 first:mt-0 last:mb-0 overflow-x-auto rounded-lg border border-border/70 bg-background/60">
      <table className="w-full border-collapse text-left text-[11px] leading-[1.45] tabular-nums">
        {children}
      </table>
    </div>
  ),
  thead: ({ children }) => <thead className="bg-muted/65">{children}</thead>,
  tbody: ({ children }) => <tbody>{children}</tbody>,
  tr: ({ children }) => (
    <tr className="border-b border-border/45 last:border-b-0">{children}</tr>
  ),
  th: ({ children }) => (
    <th className="border-b border-border/70 px-2 py-1.5 font-medium leading-tight text-popover-foreground">
      {children}
    </th>
  ),
  td: ({ children }) => (
    <td className="px-2 py-1.5 align-top text-muted-foreground break-words [&_code]:wrap-anywhere [&_code]:text-[10.5px]">
      {children}
    </td>
  ),
  a: ({ href, children }) => {
    const safeHref = safeNotificationHref(href);
    if (!safeHref) return <span>{children}</span>;
    return (
      <a
        href={safeHref}
        target="_blank"
        rel="noreferrer noopener"
        title={safeHref}
        className="text-popover-foreground/90 underline decoration-foreground/25 underline-offset-2 break-all transition-colors hover:text-popover-foreground hover:decoration-foreground/65"
      >
        {children}
      </a>
    );
  },
};

const NotificationToastMarkdown = memo(function NotificationToastMarkdown({
  text,
}: {
  text: string;
}) {
  return (
    <MessageResponse
      text={text}
      mode="static"
      className="notification-toast-markdown"
      components={notificationMarkdownComponents}
      rehypePlugins={notificationRehypePlugins}
    />
  );
});

export interface ScriptNotificationToastProps {
  notice: ScriptNotification;
  sourceLabel?: string;
  onOpen?: () => void;
  onClose: () => void;
}

export function ScriptNotificationToast({
  notice,
  sourceLabel,
  onOpen,
  onClose,
}: ScriptNotificationToastProps) {
  const { t } = useTranslation();
  const body = notice.body?.trim() ?? "";
  const fallbackPayload =
    !body && notice.payload?.text?.trim() ? notice.payload.text.trim() : "";
  const hasBody = Boolean(body || fallbackPayload);
  const isRich = isRichNotificationBody(body);
  const isError = notice.severity === "error";
  const badge = notice.badge?.trim() ?? "";
  const meta = (notice.meta ?? []).map((item) => item.trim()).filter(Boolean);
  const hasKicker = Boolean(badge || meta.length > 0);
  const showFooter = Boolean(onOpen);

  const scrollRef = useRef<HTMLDivElement>(null);
  const [hasOverflowBottom, setHasOverflowBottom] = useState(false);

  const updateOverflow = useCallback(() => {
    const el = scrollRef.current;
    if (!el) {
      setHasOverflowBottom(false);
      return;
    }
    const overflow = el.scrollHeight - el.clientHeight - el.scrollTop > 4;
    setHasOverflowBottom(overflow);
  }, []);

  useEffect(() => {
    if (!hasBody) {
      setHasOverflowBottom(false);
      return;
    }
    updateOverflow();
    const el = scrollRef.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(updateOverflow);
    observer.observe(el);
    if (el.firstElementChild) observer.observe(el.firstElementChild);
    return () => observer.disconnect();
  }, [hasBody, body, fallbackPayload, updateOverflow]);

  const stopSwipeCapture = useCallback(
    (event: React.PointerEvent<HTMLElement>) => {
      event.stopPropagation();
    },
    [],
  );

  return (
    <div
      data-slot="script-notification-toast"
      data-severity={notice.severity}
      className="notification-rich-card floating-surface flex w-full flex-col overflow-hidden text-popover-foreground"
    >
      <div
        className={cn(
          "flex items-start gap-2.5 px-3.5 pt-3",
          hasBody ? (isRich ? "pb-2.5" : "pb-1.5") : showFooter ? "pb-2.5" : "pb-3",
        )}
      >
        <span
          className={cn(
            "mt-[2px] flex size-4 shrink-0 items-center justify-center",
            isError ? "text-destructive" : "text-muted-foreground",
          )}
          aria-hidden
        >
          {isError ? (
            <AlertTriangle className="size-4" />
          ) : (
            <Bell className="size-3.5" />
          )}
        </span>

        <div className="min-w-0 flex-1">
          {hasKicker && (
            <div className="mb-1 flex flex-wrap items-center gap-1.5">
              {badge && (
                <span
                  className={cn(
                    "inline-flex h-[18px] items-center rounded border px-1.5 text-[11px] font-medium leading-none",
                    isError
                      ? "border-destructive/30 bg-destructive/10 text-destructive"
                      : "border-border/70 bg-muted text-popover-foreground/85",
                  )}
                >
                  {badge}
                </span>
              )}
              {meta.map((entry, idx) => (
                <span
                  key={`${entry}-${idx}`}
                  className="inline-flex items-center gap-1.5 text-[11px] text-muted-foreground tabular-nums"
                >
                  {idx > 0 && (
                    <span className="text-muted-foreground/50" aria-hidden>
                      ·
                    </span>
                  )}
                  <span className="truncate">{entry}</span>
                </span>
              ))}
            </div>
          )}
          <div className="text-[13.5px] font-semibold leading-[1.4] tracking-[-0.01em] text-popover-foreground break-words">
            {notice.title}
          </div>
        </div>

        <Button
          type="button"
          variant="ghost"
          size="icon-xs"
          className="-mt-1 -mr-1.5 shrink-0 text-muted-foreground hover:text-foreground"
          aria-label={t("common.close")}
          onPointerDown={stopSwipeCapture}
          onClick={onClose}
        >
          <X className="size-3.5" aria-hidden />
        </Button>
      </div>

      {hasBody && (
        <div
          className={cn(
            "relative min-h-0",
            isRich && "border-t border-border/50",
          )}
        >
          <div
            ref={scrollRef}
            onScroll={updateOverflow}
            onPointerDown={stopSwipeCapture}
            style={{ touchAction: "pan-y" }}
            className={cn(
              "notification-toast-body max-h-[min(320px,46vh)] overflow-y-auto overscroll-contain select-text",
              isRich ? "px-3.5 py-2.5" : "pt-0 pr-3.5 pb-3 pl-10",
            )}
          >
            {body ? (
              <NotificationToastMarkdown text={body} />
            ) : (
              <p className="line-clamp-3 whitespace-pre-line break-words text-[12.5px] leading-[1.55] text-muted-foreground">
                {fallbackPayload}
              </p>
            )}
          </div>
          {hasOverflowBottom && (
            <div
              aria-hidden
              className="pointer-events-none absolute inset-x-0 bottom-0 h-7 bg-gradient-to-t from-popover via-popover/85 to-transparent"
            />
          )}
        </div>
      )}

      {showFooter && (
        <div className="flex items-center justify-between gap-2 border-t border-border/50 bg-muted/25 px-3.5 py-2">
          <span className="min-w-0 flex-1 truncate text-[11.5px] text-muted-foreground">
            {sourceLabel ?? ""}
          </span>
          <Button
            type="button"
            variant="default"
            size="xs"
            onPointerDown={stopSwipeCapture}
            onClick={onOpen}
          >
            {t("agents.notification.open")}
          </Button>
        </div>
      )}
    </div>
  );
}
