import { useEffect, useMemo, useRef, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import {
  AlertTriangle,
  Bell,
  Check,
  ChevronDown,
  ChevronUp,
  Copy,
  LoaderCircle,
  Lock,
  MessageSquare,
  Pencil,
  Reply,
  SendHorizontal,
  Sparkles,
  X,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { useHost } from "@/api/hostContext";
import type {
  NotificationActInput,
  NotificationActItem,
  NotificationActResult,
  NotificationAction,
  ScriptNotification,
} from "@/api/types.gen";
import { ChatMarkdown } from "./ChatResponse";
import { NotificationMarkdown } from "@/components/notifications/NotificationMarkdown";
import { Button } from "@/components/ui/button";
import { copyTextToClipboard } from "@/lib/clipboard";
import { cn } from "@/lib/utils";
import {
  buildDefaultStagedMap,
  buildNotificationActItem,
  countPendingWithActions,
  formatReceiptTime,
  isLongNotificationBody,
  isMultiCardBatchMode,
  isNotificationBatchSilentDismiss,
  isNotificationPayloadEditable,
  isNotificationPayloadModified,
  type StagedNotificationChoice,
} from "./runNotificationsModel";

function capsuleClass(params: {
  style?: NotificationAction["style"];
  selected: boolean;
  dimmed: boolean;
  multiMode: boolean;
}): string {
  const { style, selected, dimmed, multiMode } = params;
  const base =
    "inline-flex h-7 items-center gap-1.5 rounded-full border px-3 text-xs font-medium whitespace-nowrap transition-[background-color,border-color,color,opacity,transform] duration-150 active:scale-[0.98] disabled:pointer-events-none disabled:opacity-45 outline-none focus-visible:bg-(--control-selected)";

  if (selected) {
    if (style === "danger") {
      return cn(
        base,
        "border-destructive bg-destructive font-semibold text-white",
      );
    }
    return cn(
      base,
      "border-primary bg-primary font-semibold text-primary-foreground",
    );
  }

  let variant: string;
  if (style === "danger") {
    variant =
      "border-destructive/35 bg-background text-destructive hover:bg-destructive/10";
  } else if (style === "subtle") {
    variant =
      "border-transparent bg-muted/80 text-muted-foreground hover:bg-(--control-selected) hover:text-foreground";
  } else if (style === "primary") {
    variant = multiMode
      ? "border-foreground/65 bg-background font-semibold text-foreground hover:bg-(--control-hover)"
      : "border-primary bg-primary text-primary-foreground hover:bg-primary/90";
  } else {
    variant =
      "border-foreground/20 bg-background text-foreground hover:border-foreground/40 hover:bg-(--control-hover)";
  }

  return cn(base, variant, dimmed && "opacity-55 hover:opacity-100");
}

function RunNotificationCard({
  notice,
  multiMode,
  canInteract,
  readOnlyHint,
  inInbox,
  busy,
  submittingKey,
  staged,
  editedPayload,
  note,
  editingPayload,
  noteOpen,
  onSelectAction,
  onOpenPayloadEdit,
  onChangePayload,
  onResetPayload,
  onFinishPayloadEdit,
  onToggleNote,
  onChangeNote,
  onConfirmNote,
  onSubmitPlainReply,
}: {
  notice: ScriptNotification;
  multiMode: boolean;
  canInteract: boolean;
  readOnlyHint?: string;
  inInbox?: boolean;
  busy: boolean;
  submittingKey: string | null;
  staged?: StagedNotificationChoice;
  editedPayload?: string;
  note: string;
  editingPayload: boolean;
  noteOpen: boolean;
  onSelectAction: (action: NotificationAction) => void;
  onOpenPayloadEdit: () => void;
  onChangePayload: (val: string) => void;
  onResetPayload: () => void;
  onFinishPayloadEdit: () => void;
  onToggleNote: (open: boolean) => void;
  onChangeNote: (val: string) => void;
  onConfirmNote: () => void;
  onSubmitPlainReply: () => void;
}) {
  const { t } = useTranslation();
  const body = notice.body?.trim() ?? "";
  const inline = notice.inline && notice.severity !== "error";
  const isLong = !inline && body !== "" && isLongNotificationBody(body);
  const [expanded, setExpanded] = useState(false);
  const [copied, setCopied] = useState(false);
  const payloadTextareaRef = useRef<HTMLTextAreaElement>(null);
  const noteInputRef = useRef<HTMLInputElement>(null);

  const host = useHost();
  // Keep a local edit available for comparison. Never submit it against a newer card.
  const priorEdit = notice.previousNoticeId
    ? host.client.getQueryData<string>(["notification-edit", notice.previousNoticeId])
    : undefined;
  const isError = notice.severity === "error";
  const actions = notice.actions ?? [];
  const hasActions = actions.length > 0;
  const acted = notice.acted;
  const payload = notice.payload;
  const payloadEditable = isNotificationPayloadEditable(notice);
  const payloadValue = editedPayload ?? payload?.text ?? "";
  const payloadModified = isNotificationPayloadModified(notice, editedPayload);
  const meta = notice.meta ?? [];
  const badge = notice.badge?.trim() ?? "";
  const hasKickerRow = Boolean(badge || meta.length > 0 || (staged && !acted));
  const showHeaderReply =
    !hasActions && !acted && canInteract && !inInbox;

  useEffect(() => {
    if (editingPayload) {
      const el = payloadTextareaRef.current;
      if (el) {
        el.focus();
        el.setSelectionRange(el.value.length, el.value.length);
      }
    }
  }, [editingPayload]);

  useEffect(() => {
    if (noteOpen) {
      noteInputRef.current?.focus();
    }
  }, [noteOpen]);

  const handleCopy = () => {
    const content =
      acted?.editedText?.trim() ||
      (payload ? payloadValue.trim() : "") ||
      body ||
      notice.title;
    if (!content) return;
    void copyTextToClipboard(content)
      .then(() => {
        setCopied(true);
        window.setTimeout(() => setCopied(false), 1600);
      })
      .catch(() => {});
  };

  const receiptTime = formatReceiptTime(acted?.actedAt);
  const isFollowReceipt = Boolean(
    acted && acted.actionId.startsWith("follow:") && acted.muted,
  );
  const isAckReceipt = Boolean(
    acted && acted.actionId === "ack" && acted.muted,
  );
  const isSilentDismissReceipt = Boolean(
    acted && acted.muted && !acted.runId && !isFollowReceipt && !isAckReceipt,
  );
  const receiptHadLocalEdit = Boolean(
    acted &&
      ((acted.note && acted.note.trim() !== "") ||
        (acted.editedText &&
          (!payload || acted.editedText.trim() !== payload.text.trim()))),
  );

  return (
    <div
      data-notice-id={notice.id}
      data-notice-staged={staged && !acted ? "true" : undefined}
      data-notice-acted={acted ? "true" : undefined}
      className={cn(
        inline && !inInbox
          ? "border-t py-4 first:border-t-0 first:pt-0"
          : cn(
              "rounded-xl border px-3.5 py-3 text-sm transition-[border-color,background-color] duration-150",
              staged && !acted
                ? "border-foreground bg-background"
                : isError
                  ? "border-destructive/35 bg-(--panel-background)"
                  : "border-border/80 bg-(--panel-background) hover:border-foreground/20",
            ),
      )}
    >
      {hasKickerRow ? (
        <div className="mb-1.5 flex items-center justify-between gap-2">
          <div className="flex min-w-0 flex-wrap items-center gap-1.5">
            {badge ? (
              <span
                className={cn(
                  "inline-flex h-5 items-center rounded-md border px-1.5 text-[11px] font-semibold tracking-[0.01em]",
                  isError
                    ? "border-destructive/30 bg-destructive/10 text-destructive"
                    : "border-border/60 bg-muted/80 text-foreground/85",
                )}
              >
                {badge}
              </span>
            ) : isError ? (
              <AlertTriangle
                className="size-3.5 shrink-0 text-destructive"
                aria-hidden
              />
            ) : (
              <Bell
                className="size-3.5 shrink-0 text-muted-foreground"
                aria-hidden
              />
            )}
            {meta.map((entry, idx) => (
              <span
                key={`${entry}-${idx}`}
                className="inline-flex items-center gap-1.5 text-[12px] text-muted-foreground tabular-nums"
              >
                {idx > 0 && (
                  <span className="text-border" aria-hidden>
                    ·
                  </span>
                )}
                <span className="truncate">{entry}</span>
              </span>
            ))}
            {staged && !acted && (
              <span className="inline-flex items-center gap-1 rounded-full bg-(--control-selected) px-2 py-0.5 text-[11px] font-semibold text-foreground">
                <Check className="size-3" aria-hidden />
                <span>
                  {t("chat.notification.stagedPrefix", {
                    label: staged.label,
                  })}
                </span>
              </span>
            )}
          </div>
          <div className="flex shrink-0 items-center gap-0.5">
            {showHeaderReply && (
              <Button
                type="button"
                variant="ghost"
                size="xs"
                className={cn(
                  "h-6 px-1.5 text-xs text-muted-foreground",
                  noteOpen && "bg-(--control-selected) text-foreground",
                )}
                disabled={busy}
                onClick={() => onToggleNote(!noteOpen)}
              >
                <Reply className="size-3.5" aria-hidden />
                <span>{t("chat.notification.reply")}</span>
              </Button>
            )}
            {(body !== "" || notice.title !== "" || Boolean(payload)) && (
              <Button
                type="button"
                variant="ghost"
                size="xs"
                className="h-6 px-1.5 text-xs text-muted-foreground"
                onClick={handleCopy}
                aria-label={t("chat.notification.copy")}
              >
                {copied ? (
                  <Check className="size-3.5" aria-hidden />
                ) : (
                  <Copy className="size-3.5" aria-hidden />
                )}
                <span>
                  {copied
                    ? t("chat.notification.copied")
                    : t("chat.notification.copy")}
                </span>
              </Button>
            )}
            {isLong && (
              <Button
                type="button"
                variant="ghost"
                size="xs"
                className="h-6 px-1.5 text-xs text-muted-foreground"
                onClick={() => setExpanded((prev) => !prev)}
                aria-expanded={expanded}
              >
                {expanded ? (
                  <>
                    <span>{t("chat.notification.collapse")}</span>
                    <ChevronUp className="size-3.5" aria-hidden />
                  </>
                ) : (
                  <>
                    <span>{t("chat.notification.expand")}</span>
                    <ChevronDown className="size-3.5" aria-hidden />
                  </>
                )}
              </Button>
            )}
          </div>
        </div>
      ) : null}

      <div className={cn(!hasKickerRow && "flex items-start gap-2")}>
        {!hasKickerRow &&
          (isError ? (
            <AlertTriangle
              className="mt-0.5 size-4 shrink-0 text-destructive"
              aria-hidden
            />
          ) : (
            <Bell
              className="mt-0.5 size-4 shrink-0 text-muted-foreground"
              aria-hidden
            />
          ))}
        <div className="min-w-0 flex-1">
          <div className="flex items-start justify-between gap-2">
            <span className="min-w-0 text-[14px] font-semibold leading-snug tracking-[-0.01em] text-foreground wrap-break-word">
              {notice.title}
            </span>
            {!hasKickerRow && (
              <div className="flex shrink-0 items-center gap-0.5">
                {showHeaderReply && (
                  <Button
                    type="button"
                    variant="ghost"
                    size="xs"
                    className={cn(
                      "h-6 px-1.5 text-xs text-muted-foreground",
                      noteOpen && "bg-(--control-selected) text-foreground",
                    )}
                    disabled={busy}
                    onClick={() => onToggleNote(!noteOpen)}
                  >
                    <Reply className="size-3.5" aria-hidden />
                    <span>{t("chat.notification.reply")}</span>
                  </Button>
                )}
                {(body !== "" || notice.title !== "" || Boolean(payload)) && (
                  <Button
                    type="button"
                    variant="ghost"
                    size="xs"
                    className="h-6 px-1.5 text-xs text-muted-foreground"
                    onClick={handleCopy}
                    aria-label={t("chat.notification.copy")}
                  >
                    {copied ? (
                      <Check className="size-3.5" aria-hidden />
                    ) : (
                      <Copy className="size-3.5" aria-hidden />
                    )}
                    <span>
                      {copied
                        ? t("chat.notification.copied")
                        : t("chat.notification.copy")}
                    </span>
                  </Button>
                )}
                {isLong && (
                  <Button
                    type="button"
                    variant="ghost"
                    size="xs"
                    className="h-6 px-1.5 text-xs text-muted-foreground"
                    onClick={() => setExpanded((prev) => !prev)}
                    aria-expanded={expanded}
                  >
                    {expanded ? (
                      <>
                        <span>{t("chat.notification.collapse")}</span>
                        <ChevronUp className="size-3.5" aria-hidden />
                      </>
                    ) : (
                      <>
                        <span>{t("chat.notification.expand")}</span>
                        <ChevronDown className="size-3.5" aria-hidden />
                      </>
                    )}
                  </Button>
                )}
              </div>
            )}
          </div>

          {body !== "" &&
            (inline ? (
              <div className="mt-2">
                <ChatMarkdown text={body} />
              </div>
            ) : (
              <div
                data-notice-body="markdown"
                className={cn(
                  "mt-1.5 min-w-0 select-text",
                  isLong &&
                    !expanded &&
                    "notification-card-body-clamped cursor-pointer",
                )}
                onClick={
                  isLong && !expanded
                    ? (event) => {
                        if (
                          event.target instanceof Element &&
                          event.target.closest("a")
                        ) {
                          return;
                        }
                        if (window.getSelection()?.toString()) return;
                        setExpanded(true);
                      }
                    : undefined
                }
              >
                <NotificationMarkdown
                  text={body}
                  className="notification-card-markdown"
                />
              </div>
            ))}

          {payload && (
            <div
              className={cn(
                "mt-2.5 overflow-hidden rounded-[9px] border transition-colors duration-150",
                inline ? "bg-muted/60" : "bg-background",
                editingPayload ? "border-foreground" : "border-border/80",
              )}
            >
              <div
                className={cn(
                  "flex items-center justify-between gap-2 px-3 pt-2 text-xs text-muted-foreground",
                  !inline && "border-b border-border/60 bg-muted/60 pb-1.5",
                )}
              >
                <div className="flex min-w-0 items-center gap-1.5 font-medium">
                  <span className="truncate">
                    {payload.label?.trim() ||
                      t("chat.notification.payloadDefaultLabel")}
                  </span>
                  {payloadModified && (
                    <span className="shrink-0 rounded bg-amber-500/15 px-1.5 py-0.5 text-[11px] font-semibold leading-none text-amber-700 dark:text-amber-400">
                      {t("chat.notification.editedBadge")}
                    </span>
                  )}
                </div>
                {!acted && payloadEditable && canInteract && (
                  <div className="flex shrink-0 items-center gap-1">
                    {editingPayload ? (
                      <>
                        {payloadModified && (
                          <Button
                            type="button"
                            variant="ghost"
                            size="xs"
                            className="h-5 px-1.5 text-[12px] text-muted-foreground"
                            disabled={busy}
                            onClick={onResetPayload}
                          >
                            {t("chat.notification.resetDefault")}
                          </Button>
                        )}
                        <Button
                          type="button"
                          variant="ghost"
                          size="xs"
                          className="h-5 bg-(--control-selected) px-1.5 text-[12px] text-foreground"
                          disabled={busy}
                          onClick={onFinishPayloadEdit}
                        >
                          <Check className="size-3" aria-hidden />
                          <span>{t("chat.notification.editDone")}</span>
                        </Button>
                      </>
                    ) : (
                      <Button
                        type="button"
                        variant="ghost"
                        size="xs"
                        className="h-5 px-1.5 text-[12px] text-muted-foreground"
                        disabled={busy}
                        onClick={onOpenPayloadEdit}
                      >
                        <Pencil className="size-3" aria-hidden />
                        <span>{t("chat.notification.editLocal")}</span>
                      </Button>
                    )}
                  </div>
                )}
              </div>

              {editingPayload ? (
                <>
                  <textarea
                    ref={payloadTextareaRef}
                    value={payloadValue}
                    disabled={busy}
                    onChange={(e) => onChangePayload(e.target.value)}
                    onKeyDown={(e) => {
                      if ((e.metaKey || e.ctrlKey) && e.key === "Enter") {
                        e.preventDefault();
                        onFinishPayloadEdit();
                      } else if (e.key === "Escape") {
                        e.preventDefault();
                        onFinishPayloadEdit();
                      }
                    }}
                    aria-label={
                      payload.label ||
                      t("chat.notification.payloadDefaultLabel")
                    }
                    className={cn(
                      "block min-h-[76px] w-full resize-y bg-background px-3 py-2 text-foreground outline-none",
                      inline
                        ? "field-sizing-content text-sm leading-[1.8]"
                        : "text-[13px] leading-relaxed",
                    )}
                  />
                  <div className="border-t border-border/60 bg-(--panel-background) px-2.5 py-1 text-[11px] text-muted-foreground">
                    {t("chat.notification.editHint")}
                  </div>
                </>
              ) : (
                <div
                  className={cn(
                    "whitespace-pre-wrap break-words px-3 py-2 text-foreground/90 select-text",
                    inline
                      ? "text-sm leading-[1.8]"
                      : "text-[13px] leading-relaxed",
                    !acted &&
                      payloadEditable &&
                      canInteract &&
                      !busy &&
                      "cursor-text hover:bg-(--control-hover)/60",
                  )}
                  onClick={
                    !acted && payloadEditable && canInteract && !busy
                      ? onOpenPayloadEdit
                      : undefined
                  }
                >
                  {acted?.editedText?.trim() || payloadValue}
                </div>
              )}
            </div>
          )}

          {!acted && priorEdit && priorEdit !== payloadValue && (
            <details className="mt-2 text-xs text-muted-foreground">
              <summary className="cursor-pointer">
                {t("chat.notification.previousEdit")}
              </summary>
              <p className="select-text whitespace-pre-wrap wrap-break-word">
                {priorEdit}
              </p>
            </details>
          )}
          {!acted && noteOpen && (
            <div className="mt-2.5 flex items-center gap-1.5 rounded-full border border-foreground/30 bg-background py-1 pr-1.5 pl-3">
              <input
                ref={noteInputRef}
                type="text"
                value={note}
                disabled={busy}
                placeholder={t("chat.notification.notePlaceholder")}
                onChange={(e) => onChangeNote(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter" && !e.nativeEvent.isComposing) {
                    e.preventDefault();
                    if (hasActions) {
                      onConfirmNote();
                    } else if (note.trim()) {
                      onSubmitPlainReply();
                    }
                  } else if (e.key === "Escape") {
                    e.preventDefault();
                    onToggleNote(false);
                  }
                }}
                className="h-6 min-w-0 flex-1 bg-transparent text-xs text-foreground placeholder:text-muted-foreground/75 outline-none"
              />
              {hasActions ? (
                <Button
                  type="button"
                  size="xs"
                  className="h-6 rounded-full px-2.5 text-xs"
                  disabled={busy}
                  onClick={onConfirmNote}
                >
                  {t("chat.notification.noteConfirm")}
                </Button>
              ) : (
                <Button
                  type="button"
                  size="xs"
                  className="h-6 rounded-full px-2.5 text-xs"
                  disabled={busy || !note.trim()}
                  onClick={onSubmitPlainReply}
                >
                  {submittingKey === `${notice.id}:reply` ? (
                    <LoaderCircle className="size-3 animate-spin motion-reduce:animate-none" />
                  ) : (
                    <SendHorizontal className="size-3" aria-hidden />
                  )}
                  <span>{t("chat.notification.noteSend")}</span>
                </Button>
              )}
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                className="size-6 rounded-full text-muted-foreground"
                aria-label={t("chat.notification.collapse")}
                onClick={() => onToggleNote(false)}
              >
                <X className="size-3.5" aria-hidden />
              </Button>
            </div>
          )}

          {!acted && !noteOpen && note.trim() !== "" && (
            <div className="mt-2 flex items-center justify-between gap-2 rounded-lg bg-muted/70 px-2.5 py-1.5 text-xs text-foreground/85">
              <span className="min-w-0 truncate">
                <span className="text-muted-foreground">
                  {t("chat.notification.noteLabel")}
                </span>
                {note.trim()}
              </span>
              {canInteract && (
                <Button
                  type="button"
                  variant="ghost"
                  size="xs"
                  className="h-5 shrink-0 px-1.5 text-[12px] text-muted-foreground"
                  disabled={busy}
                  onClick={() => onToggleNote(true)}
                >
                  {t("chat.notification.editNoteAction")}
                </Button>
              )}
            </div>
          )}

          {acted ? (
            <div
              className={cn(
                "mt-2.5 flex flex-wrap items-center justify-between gap-2 rounded-lg border px-2.5 py-1.5 text-xs",
                acted.muted
                  ? "border-border bg-muted/70 text-muted-foreground"
                  : "border-emerald-600/25 bg-emerald-600/[0.07] text-emerald-700 dark:border-emerald-400/25 dark:bg-emerald-400/[0.10] dark:text-emerald-400",
              )}
            >
              <div className="flex min-w-0 flex-wrap items-center gap-1.5 font-medium">
                <Check className="size-3.5 shrink-0" aria-hidden />
                <span>
                  {isFollowReceipt
                    ? acted.actionId === "follow:open"
                      ? t("chat.notification.newer")
                      : acted.label
                    : isAckReceipt
                      ? isError
                        ? t("chat.notification.receiptAcknowledged")
                        : t("chat.notification.receiptRead")
                      : isSilentDismissReceipt
                        ? acted.label || t("chat.notification.receiptDismissed")
                        : acted.label
                          ? t("chat.notification.receiptActed", {
                              label: acted.label,
                            })
                          : t("chat.notification.receiptReplied")}
                  {receiptHadLocalEdit
                    ? t("chat.notification.receiptEditedSuffix")
                    : ""}
                </span>
                {receiptTime && (
                  <span className="font-normal text-muted-foreground tabular-nums">
                    · {receiptTime}
                  </span>
                )}
                {!isFollowReceipt && !isAckReceipt && !isSilentDismissReceipt && (
                  <span className="font-normal text-muted-foreground">
                    · {t("chat.notification.receiptDeduped")}
                  </span>
                )}
              </div>
            </div>
          ) : hasActions ? (
            <div className="mt-2.5 flex flex-wrap items-center justify-between gap-2">
              <div className="flex flex-wrap items-center gap-1.5">
                {actions.map((action) => {
                  const isSelected = staged?.actionId === action.id;
                  const dimmed = Boolean(staged && !isSelected);
                  const isSpinning =
                    submittingKey === `${notice.id}:${action.id}`;
                  return (
                    <button
                      key={action.id}
                      type="button"
                      disabled={!canInteract || busy}
                      aria-pressed={multiMode ? isSelected : undefined}
                      className={capsuleClass({
                        style: action.style,
                        selected: isSelected,
                        dimmed,
                        multiMode,
                      })}
                      onClick={() => onSelectAction(action)}
                    >
                      {isSpinning ? (
                        <LoaderCircle
                          className="size-3 animate-spin motion-reduce:animate-none"
                          aria-hidden
                        />
                      ) : isSelected ? (
                        <Check className="size-3" aria-hidden />
                      ) : !multiMode && action.style === "primary" ? (
                        <SendHorizontal className="size-3" aria-hidden />
                      ) : null}
                      <span>{action.label}</span>
                    </button>
                  );
                })}
                {canInteract && (
                  <button
                    type="button"
                    disabled={busy}
                    className={capsuleClass({
                      style: "subtle",
                      selected: false,
                      dimmed: false,
                      multiMode,
                    })}
                    onClick={() => onToggleNote(!noteOpen)}
                  >
                    <Pencil className="size-3" aria-hidden />
                    <span>
                      {note.trim()
                        ? t("chat.notification.editNoteAction")
                        : t("chat.notification.noteAction")}
                    </span>
                  </button>
                )}
              </div>
              {!canInteract && readOnlyHint && (
                <span className="inline-flex items-center gap-1 text-[12px] text-muted-foreground">
                  <Lock className="size-3 shrink-0" aria-hidden />
                  <span>{readOnlyHint}</span>
                </span>
              )}
            </div>
          ) : null}
        </div>
      </div>
    </div>
  );
}

export function RunNotifications({
  notifications,
  runId,
  chatId,
  sessionId,
  disabled = false,
  inInbox = false,
  onActedAll,
}: {
  notifications?: ScriptNotification[];
  runId?: string;
  chatId?: string;
  sessionId?: string;
  disabled?: boolean;
  inInbox?: boolean;
  onActedAll?: (summary: string) => void;
}) {
  const { t } = useTranslation();
  const host = useHost();

  const [staged, setStaged] = useState<
    Record<string, StagedNotificationChoice>
  >({});
  const [editedPayloads, setEditedPayloads] = useState<Record<string, string>>(
    {},
  );
  const [cardNotes, setCardNotes] = useState<Record<string, string>>({});
  const [editingPayloadId, setEditingPayloadId] = useState<string | null>(null);
  const [noteOpenId, setNoteOpenId] = useState<string | null>(null);
  const [globalNoteOpen, setGlobalNoteOpen] = useState(false);
  const [globalNote, setGlobalNote] = useState("");
  const [submittingKey, setSubmittingKey] = useState<string | null>(null);
  const globalNoteInputRef = useRef<HTMLInputElement>(null);

  const items = notifications ?? [];

  // Drop staged selections for notices that became acted (e.g. synced from another device).
  useEffect(() => {
    setStaged((prev) => {
      const keys = Object.keys(prev);
      if (keys.length === 0) return prev;
      const actedIds = new Set(
        items.filter((n) => n.acted).map((n) => n.id),
      );
      if (!keys.some((k) => actedIds.has(k))) return prev;
      const next = { ...prev };
      for (const k of keys) {
        if (actedIds.has(k)) delete next[k];
      }
      return next;
    });
  }, [items]);

  useEffect(() => {
    if (globalNoteOpen) {
      globalNoteInputRef.current?.focus();
    }
  }, [globalNoteOpen]);

  const multiMode = useMemo(() => isMultiCardBatchMode(items), [items]);
  const pendingWithActions = useMemo(
    () => countPendingWithActions(items),
    [items],
  );

  const readOnlyHint = !host.capabilities.online
    ? t("chat.notification.offlineReadOnly")
    : host.capabilities.draining
      ? t("chat.notification.drainingReadOnly")
      : !host.capabilities.canControl
        ? t("chat.notification.readOnlyControl")
        : undefined;

  const canInteract = Boolean(
    runId &&
      !disabled &&
      host.capabilities.online &&
      !host.capabilities.draining &&
      host.capabilities.canControl,
  );

  const actMutation = useMutation({
    mutationFn: ({
      payload,
    }: {
      payload: NotificationActInput;
      toastLabel?: string;
    }) => {
      if (!runId) throw new Error("Missing run ID");
      return host.api<NotificationActResult>(
        `/runs/${encodeURIComponent(runId)}/notifications/act`,
        payload,
        "POST",
      );
    },
    onSuccess: (data, vars) => {
      const actedIds = new Set(vars.payload.items.map((it) => it.noticeId));
      for (const id of actedIds) host.client.removeQueries({queryKey:["notification-edit",id]});
      setStaged((prev) => {
        const next = { ...prev };
        for (const id of actedIds) delete next[id];
        return next;
      });
      setEditingPayloadId((cur) => (cur && actedIds.has(cur) ? null : cur));
      setNoteOpenId((cur) => (cur && actedIds.has(cur) ? null : cur));
      setGlobalNote("");
      setGlobalNoteOpen(false);
      setSubmittingKey(null);

      const dismissed = Boolean(data?.dismissed);
      const summary = dismissed
        ? vars.payload.items.length > 1
          ? t("chat.notification.dismissedBatchToast", {
              count: vars.payload.items.length,
            })
          : vars.toastLabel
            ? t("chat.notification.dismissedSingleToast", {
                label: vars.toastLabel,
              })
            : t("chat.notification.dismissedToast")
        : vars.payload.items.length > 1
          ? t("chat.notification.sentBatchToast", {
              count: vars.payload.items.length,
            })
          : vars.toastLabel
            ? t("chat.notification.sentSingleToast", { label: vars.toastLabel })
            : t("chat.notification.sentReplyToast");
      toast.success(summary);

      if (sessionId) {
        void host.client.invalidateQueries({
          queryKey: ["attention-decision-context", sessionId],
        });
        void host.client.invalidateQueries({
          queryKey: ["session", sessionId],
        });
      }
      if (chatId) {
        void host.client.invalidateQueries({ queryKey: ["chat", chatId] });
      }
      void host.client.invalidateQueries({ queryKey: ["overview"] });
      void host.client.invalidateQueries({ queryKey: ["automation-runs"] });
      void host.client.invalidateQueries({ queryKey: ["issues"] });

      if (onActedAll) {
        const remainingPending = items.some(
          (n) =>
            !n.acted &&
            !actedIds.has(n.id) &&
            ((n.actions?.length ?? 0) > 0 || n.severity === "error"),
        );
        if (!remainingPending) {
          onActedAll(summary);
        }
      }
    },
    onError: (err: Error) => {
      setSubmittingKey(null);
      toast.error(err.message);
    },
  });

  if (!items.length) return null;

  const stagedEntries = items
    .filter((n) => !n.acted && Boolean(staged[n.id]))
    .map((n) => ({ notice: n, choice: staged[n.id] }));

  const allStagedSilentDismiss = isNotificationBatchSilentDismiss({
    entries: stagedEntries,
    editedPayloads,
    cardNotes,
    globalNote,
  });

  const submitItems = (
    actItems: NotificationActItem[],
    noteText: string,
    key: string,
    toastLabel?: string,
  ) => {
    if (!canInteract || actMutation.isPending || actItems.length === 0) return;
    setSubmittingKey(key);
    const trimmedGlobal = noteText.trim();
    actMutation.mutate({
      payload: {
        commandId: `notif-act:${crypto.randomUUID()}`,
        items: actItems,
        ...(trimmedGlobal ? { note: trimmedGlobal } : {}),
      },
      toastLabel,
    });
  };

  const handleSelectAction = (
    notice: ScriptNotification,
    action: NotificationAction,
  ) => {
    if (!canInteract || actMutation.isPending || notice.acted) return;
    if (!multiMode) {
      const actItem = buildNotificationActItem({
        notice,
        actionId: action.id,
        editedPayload: editedPayloads[notice.id],
        note: cardNotes[notice.id],
      });
      submitItems(
        [actItem],
        "",
        `${notice.id}:${action.id}`,
        action.label,
      );
      return;
    }

    setStaged((prev) => {
      if (prev[notice.id]?.actionId === action.id) {
        const next = { ...prev };
        delete next[notice.id];
        return next;
      }
      return {
        ...prev,
        [notice.id]: { actionId: action.id, label: action.label },
      };
    });
  };

  const autoStagePreferredIfNeeded = (notice: ScriptNotification) => {
    if (!multiMode || notice.acted || !notice.actions?.length) return;
    setStaged((prev) => {
      if (prev[notice.id]) return prev;
      const preferred =
        notice.actions!.find((a) => a.style === "primary") ??
        notice.actions![0];
      return {
        ...prev,
        [notice.id]: { actionId: preferred.id, label: preferred.label },
      };
    });
  };

  const handleCommitBatch = () => {
    if (!stagedEntries.length) return;
    const actItems = stagedEntries.map(({ notice, choice }) =>
      buildNotificationActItem({
        notice,
        actionId: choice.actionId,
        editedPayload: editedPayloads[notice.id],
        note: cardNotes[notice.id],
      }),
    );
    submitItems(
      actItems,
      globalNote,
      "batch",
      stagedEntries.length === 1 ? stagedEntries[0].choice.label : undefined,
    );
  };

  const handleSubmitPlainReply = (notice: ScriptNotification) => {
    const trimmed = (cardNotes[notice.id] ?? "").trim();
    if (!trimmed) return;
    const actItem = buildNotificationActItem({
      notice,
      actionId: "",
      editedPayload: editedPayloads[notice.id],
      note: trimmed,
    });
    submitItems([actItem], "", `${notice.id}:reply`);
  };

  return (
    <div
      className="flex flex-col gap-2.5"
      onKeyDown={(e) => {
        if (
          (e.metaKey || e.ctrlKey) &&
          e.key === "Enter" &&
          !editingPayloadId &&
          stagedEntries.length > 0 &&
          canInteract &&
          !actMutation.isPending
        ) {
          e.preventDefault();
          handleCommitBatch();
        }
      }}
    >
      {items.map((notice) => (
        <RunNotificationCard
          key={notice.id}
          notice={notice}
          multiMode={multiMode}
          canInteract={canInteract}
          readOnlyHint={readOnlyHint}
          inInbox={inInbox}
          busy={actMutation.isPending}
          submittingKey={submittingKey}
          staged={staged[notice.id]}
          editedPayload={editedPayloads[notice.id]}
          note={cardNotes[notice.id] ?? ""}
          editingPayload={editingPayloadId === notice.id}
          noteOpen={noteOpenId === notice.id}
          onSelectAction={(action) => handleSelectAction(notice, action)}
          onOpenPayloadEdit={() => setEditingPayloadId(notice.id)}
          onChangePayload={(val) => {
            host.client.setQueryData(["notification-edit", notice.id],val);
            setEditedPayloads((prev) => ({ ...prev, [notice.id]: val }));
          }}
          onResetPayload={() => {
            host.client.removeQueries({queryKey:["notification-edit",notice.id]});
            setEditedPayloads((prev) => {
              const next = { ...prev };
              delete next[notice.id];
              return next;
            });
          }}
          onFinishPayloadEdit={() => {
            setEditingPayloadId(null);
            autoStagePreferredIfNeeded(notice);
          }}
          onToggleNote={(open) => setNoteOpenId(open ? notice.id : null)}
          onChangeNote={(val) =>
            setCardNotes((prev) => ({ ...prev, [notice.id]: val }))
          }
          onConfirmNote={() => {
            setNoteOpenId(null);
            if ((cardNotes[notice.id] ?? "").trim()) {
              autoStagePreferredIfNeeded(notice);
            }
          }}
          onSubmitPlainReply={() => handleSubmitPlainReply(notice)}
        />
      ))}

      {multiMode && canInteract && (
        stagedEntries.length === 0 ? (
          <div className="flex flex-wrap items-center justify-between gap-2 px-1 text-xs text-muted-foreground">
            <span>{t("chat.notification.multiHint")}</span>
            {pendingWithActions >= 2 && (
              <Button
                type="button"
                variant="ghost"
                size="xs"
                className="h-6 px-2 text-xs text-muted-foreground"
                disabled={actMutation.isPending}
                onClick={() => setStaged(buildDefaultStagedMap(items))}
              >
                <Sparkles className="size-3" aria-hidden />
                <span>{t("chat.notification.stageAllDefaults")}</span>
              </Button>
            )}
          </div>
        ) : (
          <div
            data-slot="notification-batch-bar"
            className="flex flex-col gap-2 rounded-xl border border-foreground/20 bg-background px-3 py-2.5 shadow-sm"
          >
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex min-w-0 flex-1 flex-wrap items-center gap-1.5">
                <span className="inline-flex h-5 min-w-5 shrink-0 items-center justify-center rounded-full bg-primary px-1.5 text-[11px] font-semibold text-primary-foreground tabular-nums">
                  {stagedEntries.length}
                </span>
                {stagedEntries.map(({ notice, choice }) => (
                  <span
                    key={notice.id}
                    className="max-w-[220px] truncate rounded-full bg-muted px-2 py-0.5 text-[12px] text-foreground/85"
                  >
                    {notice.badge?.trim()
                      ? `${notice.badge.trim()} · ${choice.label}`
                      : choice.label}
                  </span>
                ))}
              </div>
              <div className="flex shrink-0 items-center gap-1">
                <Button
                  type="button"
                  variant="ghost"
                  size="xs"
                  className="h-7 rounded-full px-2.5 text-xs text-muted-foreground"
                  disabled={actMutation.isPending}
                  onClick={() => setGlobalNoteOpen((prev) => !prev)}
                >
                  <MessageSquare className="size-3" aria-hidden />
                  <span>
                    {globalNote.trim()
                      ? t("chat.notification.editGlobalNote")
                      : t("chat.notification.globalNote")}
                  </span>
                </Button>
                <Button
                  type="button"
                  variant="ghost"
                  size="xs"
                  className="h-7 rounded-full px-2.5 text-xs text-muted-foreground"
                  disabled={actMutation.isPending}
                  onClick={() => {
                    setStaged({});
                    setGlobalNote("");
                    setGlobalNoteOpen(false);
                  }}
                >
                  {t("chat.notification.clearStaged")}
                </Button>
                <Button
                  type="button"
                  size="xs"
                  className="h-7 rounded-full px-3 text-xs font-semibold"
                  disabled={actMutation.isPending}
                  onClick={handleCommitBatch}
                >
                  {actMutation.isPending && submittingKey === "batch" ? (
                    <LoaderCircle
                      className="size-3 animate-spin motion-reduce:animate-none"
                      aria-hidden
                    />
                  ) : allStagedSilentDismiss ? (
                    <Check className="size-3" aria-hidden />
                  ) : (
                    <SendHorizontal className="size-3" aria-hidden />
                  )}
                  <span>
                    {actMutation.isPending && submittingKey === "batch"
                      ? allStagedSilentDismiss
                        ? t("chat.notification.clearing")
                        : t("chat.notification.sending")
                      : allStagedSilentDismiss
                        ? stagedEntries.length > 1
                          ? t("chat.notification.commitDismissBatch", {
                              count: stagedEntries.length,
                            })
                          : t("chat.notification.commitDismissSingle")
                        : stagedEntries.length > 1
                          ? t("chat.notification.commitBatch", {
                              count: stagedEntries.length,
                            })
                          : t("chat.notification.commitSingle")}
                  </span>
                </Button>
              </div>
            </div>

            {globalNoteOpen && (
              <div className="flex items-center gap-1.5 rounded-full border border-foreground/25 bg-(--panel-background) py-1 pr-1.5 pl-3">
                <input
                  ref={globalNoteInputRef}
                  type="text"
                  value={globalNote}
                  disabled={actMutation.isPending}
                  placeholder={t("chat.notification.globalNotePlaceholder")}
                  onChange={(e) => setGlobalNote(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === "Enter" && !e.nativeEvent.isComposing) {
                      e.preventDefault();
                      handleCommitBatch();
                    } else if (e.key === "Escape") {
                      e.preventDefault();
                      setGlobalNoteOpen(false);
                    }
                  }}
                  className="h-6 min-w-0 flex-1 bg-transparent text-xs text-foreground placeholder:text-muted-foreground/75 outline-none"
                />
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-xs"
                  className="size-6 rounded-full text-muted-foreground"
                  aria-label={t("chat.notification.collapse")}
                  onClick={() => setGlobalNoteOpen(false)}
                >
                  <X className="size-3.5" aria-hidden />
                </Button>
              </div>
            )}
          </div>
        )
      )}
    </div>
  );
}
