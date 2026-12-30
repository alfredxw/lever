import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  AlertTriangle,
  Bell,
  Check,
  LoaderCircle,
  MoreHorizontal,
  SendHorizontal,
  X,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import type {
  NotificationAction,
  ScriptNotification,
} from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { cn } from "@/lib/utils";
import { NotificationMarkdown } from "./NotificationMarkdown";
import {
  hasPendingHydratedPayload,
  isRichNotificationBody,
  partitionToastActions,
  resolveToastMarkReadMode,
  shouldDisableToastActionUntilHydrated,
} from "./scriptNotificationToastModel";

export interface ScriptNotificationToastProps {
  notice: ScriptNotification;
  sourceLabel?: string;
  canInteract?: boolean;
  canMarkRead?: boolean;
  onHydrate?: () => Promise<ScriptNotification | null>;
  onAction?: (
    notice: ScriptNotification,
    action: NotificationAction,
  ) => Promise<void>;
  onMarkRead?: (notice: ScriptNotification) => Promise<void>;
  onOpen?: () => void;
  onClose: () => void;
}

export function ScriptNotificationToast({
  notice,
  sourceLabel,
  canInteract = false,
  canMarkRead = false,
  onHydrate,
  onAction,
  onMarkRead,
  onOpen,
  onClose,
}: ScriptNotificationToastProps) {
  const { t } = useTranslation();
  const [currentNotice, setCurrentNotice] = useState<ScriptNotification>(notice);
  const [hydrating, setHydrating] = useState(Boolean(onHydrate));
  const [confirmAction, setConfirmAction] = useState<NotificationAction | null>(
    null,
  );
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [errorMessage, setErrorMessage] = useState<string | null>(null);

  const onHydrateRef = useRef(onHydrate);
  onHydrateRef.current = onHydrate;
  const onCloseRef = useRef(onClose);
  onCloseRef.current = onClose;

  useEffect(() => {
    setCurrentNotice(notice);
    setConfirmAction(null);
    setBusyKey(null);
    setErrorMessage(null);
    const hydrate = onHydrateRef.current;
    if (!hydrate) {
      setHydrating(false);
      return;
    }
    let cancelled = false;
    setHydrating(true);
    void hydrate()
      .then((full) => {
        if (cancelled || !full) return;
        if (full.acted) {
          onCloseRef.current();
          return;
        }
        setCurrentNotice(full);
      })
      .catch(() => undefined)
      .finally(() => {
        if (!cancelled) setHydrating(false);
      });
    return () => {
      cancelled = true;
    };
  }, [notice.id]);

  const body = currentNotice.body?.trim() ?? "";
  const payload = currentNotice.payload;
  const payloadText = payload?.text?.trim() ?? "";
  const pendingPayload = hasPendingHydratedPayload(currentNotice);
  const hasPayloadBlock = Boolean(
    payload && (payloadText || (hydrating && pendingPayload)),
  );
  const hasBody = Boolean(body || hasPayloadBlock);
  const isRich = isRichNotificationBody(body) || hasPayloadBlock;
  const isError = currentNotice.severity === "error";
  const badge = currentNotice.badge?.trim() ?? "";
  const meta = (currentNotice.meta ?? [])
    .map((item) => item.trim())
    .filter(Boolean);
  const hasKicker = Boolean(badge || meta.length > 0);
  const actions = currentNotice.actions ?? [];
  const showActions = Boolean(
    actions.length > 0 && canInteract && onAction && !currentNotice.acted,
  );
  const { visible: visibleActions, overflow: overflowActions } = useMemo(
    () => partitionToastActions(actions),
    [actions],
  );
  const hasPrimaryAction =
    showActions && visibleActions.some((action) => action.style === "primary");
  const markReadMode = resolveToastMarkReadMode(currentNotice);
  const showMarkRead = Boolean(markReadMode && canMarkRead && onMarkRead);
  const showFooter = Boolean(
    onOpen || showMarkRead || (showActions && sourceLabel),
  );
  const isBusy = busyKey !== null;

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
  }, [hasBody, body, payloadText, hydrating, updateOverflow]);

  const stopSwipeCapture = useCallback(
    (event: React.PointerEvent<HTMLElement>) => {
      event.stopPropagation();
    },
    [],
  );

  const executeAction = useCallback(
    async (action: NotificationAction) => {
      if (!onAction || isBusy) return;
      setErrorMessage(null);
      setBusyKey(action.id);
      try {
        await onAction(currentNotice, action);
      } catch (err: unknown) {
        setErrorMessage(err instanceof Error ? err.message : String(err));
        setBusyKey(null);
      }
    },
    [currentNotice, isBusy, onAction],
  );

  const handleActionClick = useCallback(
    (action: NotificationAction) => {
      if (isBusy) return;
      if (action.style === "danger") {
        setErrorMessage(null);
        setConfirmAction(action);
        return;
      }
      void executeAction(action);
    },
    [executeAction, isBusy],
  );

  const handleMarkRead = useCallback(async () => {
    if (!onMarkRead || isBusy) return;
    setErrorMessage(null);
    setBusyKey("mark-read");
    try {
      await onMarkRead(currentNotice);
    } catch (err: unknown) {
      setErrorMessage(err instanceof Error ? err.message : String(err));
      setBusyKey(null);
    }
  }, [currentNotice, isBusy, onMarkRead]);

  return (
    <div
      data-slot="script-notification-toast"
      data-notice-id={currentNotice.id}
      data-severity={currentNotice.severity}
      className="notification-rich-card floating-surface flex w-full flex-col overflow-hidden text-popover-foreground"
    >
      <div
        className={cn(
          "flex items-start gap-2.5 px-3.5 pt-3",
          hasBody
            ? isRich
              ? "pb-2.5"
              : "pb-1.5"
            : showActions || showFooter
              ? "pb-2.5"
              : "pb-3",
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
          <div className="text-[14px] font-semibold leading-[1.4] tracking-[-0.01em] text-popover-foreground break-words">
            {currentNotice.title}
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
            {body && (
              <NotificationMarkdown
                text={body}
                className="notification-toast-markdown"
              />
            )}
            {hasPayloadBlock && payload && (
              <div
                data-slot="script-notification-payload"
                className={cn(
                  "overflow-hidden rounded-lg border border-border/75 bg-muted/45",
                  body && "mt-2.5",
                )}
              >
                <div className="border-b border-border/50 px-2.5 py-1 text-[11px] font-medium text-muted-foreground">
                  {payload.label?.trim() ||
                    t("chat.notification.payloadDefaultLabel")}
                </div>
                {payloadText ? (
                  <div className="whitespace-pre-wrap break-words px-2.5 py-2 text-[12px] leading-[1.55] text-popover-foreground/90 select-text">
                    {payloadText}
                  </div>
                ) : (
                  <div className="flex items-center gap-1.5 px-2.5 py-2 text-[12px] text-muted-foreground">
                    <LoaderCircle
                      className="size-3 animate-spin motion-reduce:animate-none"
                      aria-hidden
                    />
                    <span>{t("chat.notification.toastLoadingDraft")}</span>
                  </div>
                )}
              </div>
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

      {errorMessage && (
        <div
          role="alert"
          className="border-t border-destructive/25 bg-destructive/10 px-3.5 py-1.5 text-[12px] leading-snug text-destructive"
        >
          {errorMessage}
        </div>
      )}

      {showActions && (
        <div
          data-slot={
            confirmAction
              ? "script-notification-confirm"
              : "script-notification-actions"
          }
          onPointerDown={stopSwipeCapture}
          className="border-t border-border/50 bg-muted/15 px-3.5 py-2"
        >
          {confirmAction ? (
            <div className="flex items-center justify-between gap-2">
              <div className="flex min-w-0 items-center gap-1.5 text-[12px] font-medium text-popover-foreground">
                <AlertTriangle
                  className="size-3.5 shrink-0 text-destructive"
                  aria-hidden
                />
                <span className="truncate">
                  {t("chat.notification.toastConfirmAction", {
                    label: confirmAction.label,
                  })}
                </span>
              </div>
              <div className="flex shrink-0 items-center gap-1.5">
                <Button
                  type="button"
                  variant="ghost"
                  size="xs"
                  disabled={isBusy}
                  onClick={() => setConfirmAction(null)}
                >
                  {t("common.cancel")}
                </Button>
                <Button
                  type="button"
                  variant="destructive"
                  size="xs"
                  disabled={isBusy}
                  onClick={() => void executeAction(confirmAction)}
                >
                  {busyKey === confirmAction.id ? (
                    <LoaderCircle
                      className="size-3 animate-spin motion-reduce:animate-none"
                      aria-hidden
                    />
                  ) : (
                    <Check className="size-3" aria-hidden />
                  )}
                  {t("attentionInbox.confirmExecute")}
                </Button>
              </div>
            </div>
          ) : (
            <div className="flex flex-wrap items-center gap-1.5">
              {visibleActions.map((action) => {
                const disabledByHydration =
                  shouldDisableToastActionUntilHydrated(currentNotice, action);
                const variant =
                  action.style === "primary"
                    ? "default"
                    : action.style === "danger"
                      ? "destructive"
                      : action.style === "subtle"
                        ? "ghost"
                        : "outline";
                const spinning = busyKey === action.id;
                return (
                  <Button
                    key={action.id}
                    type="button"
                    variant={variant}
                    size="xs"
                    data-action-id={action.id}
                    className={cn(
                      action.style === "subtle" &&
                        "text-muted-foreground hover:text-foreground",
                    )}
                    disabled={isBusy || disabledByHydration}
                    onClick={() => handleActionClick(action)}
                  >
                    {spinning ? (
                      <LoaderCircle
                        className="size-3 animate-spin motion-reduce:animate-none"
                        aria-hidden
                      />
                    ) : action.style === "primary" ? (
                      <SendHorizontal className="size-3" aria-hidden />
                    ) : null}
                    <span>{action.label}</span>
                  </Button>
                );
              })}

              {overflowActions.length > 0 && (
                <DropdownMenu>
                  <DropdownMenuTrigger asChild>
                    <Button
                      type="button"
                      variant="outline"
                      size="icon-xs"
                      aria-label={t("chat.notification.toastMoreActions")}
                      disabled={isBusy}
                    >
                      <MoreHorizontal className="size-3.5" aria-hidden />
                    </Button>
                  </DropdownMenuTrigger>
                  <DropdownMenuContent
                    align="end"
                    className="z-[1000000000] min-w-36"
                  >
                    {overflowActions.map((action) => {
                      const disabledByHydration =
                        shouldDisableToastActionUntilHydrated(
                          currentNotice,
                          action,
                        );
                      return (
                        <DropdownMenuItem
                          key={action.id}
                          disabled={isBusy || disabledByHydration}
                          className={cn(
                            action.style === "danger" &&
                              "text-destructive focus:text-destructive",
                          )}
                          onSelect={() => handleActionClick(action)}
                        >
                          {action.label}
                        </DropdownMenuItem>
                      );
                    })}
                  </DropdownMenuContent>
                </DropdownMenu>
              )}
            </div>
          )}
        </div>
      )}

      {showFooter && (
        <div
          onPointerDown={stopSwipeCapture}
          className="flex items-center justify-between gap-2 border-t border-border/50 bg-muted/25 px-3.5 py-2"
        >
          <span className="min-w-0 flex-1 truncate text-[12px] text-muted-foreground">
            {sourceLabel ?? ""}
          </span>
          <div className="flex shrink-0 items-center gap-1.5">
            {showMarkRead && (
              <Button
                type="button"
                variant="outline"
                size="xs"
                data-toast-action="mark-read"
                disabled={isBusy}
                onClick={() => void handleMarkRead()}
              >
                {busyKey === "mark-read" ? (
                  <LoaderCircle
                    className="size-3 animate-spin motion-reduce:animate-none"
                    aria-hidden
                  />
                ) : (
                  <Check className="size-3" aria-hidden />
                )}
                <span>
                  {markReadMode === "acknowledge"
                    ? t("chat.notification.toastAcknowledge")
                    : t("agents.markRead")}
                </span>
              </Button>
            )}
            {onOpen && (
              <Button
                type="button"
                variant={hasPrimaryAction ? "ghost" : "default"}
                size="xs"
                data-toast-action="open"
                disabled={isBusy}
                onClick={onOpen}
              >
                {t("agents.notification.open")}
              </Button>
            )}
          </div>
        </div>
      )}
    </div>
  );
}
