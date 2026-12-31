import { useContext, useEffect, useEffectEvent, useRef, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { AnimatePresence, motion, useReducedMotion } from "motion/react";
import {
  Check,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  CircleHelp,
  Clock,
  ExternalLink,
  Eye,
  EyeOff,
  KeyRound,
  LoaderCircle,
  Paperclip,
  X,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { cn } from "cn";
import { useHost } from "@/api/hostContext";
import type { Answer, Request } from "@/api/types.gen";
import { MessageResponse } from "@/components/ai-elements/message-response";
import { ErrorNotice } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { useSecretProviders } from "@/features/settings/SecretsSettings";
import { KeepConversationOpen } from "./ComposerContext";
import { uploadAttachmentFile } from "./attachmentUpload";
import { useQuestionDraft } from "./questionDraft";
import {
  allowsCustomAnswer,
  buildQuestionAnswers,
  deriveQuestionProgress,
  formatQuestionCountdown,
  isQuestionRequired,
  optionHasRecommendationText,
  remainingQuestionTimeoutSeconds,
  safeQuestionActionUrl,
} from "./questionState";

function isEditableElement(target: EventTarget | null): boolean {
  let node: Element | null = target instanceof Element ? target : null;
  while (node) {
    if (
      node instanceof HTMLInputElement ||
      node instanceof HTMLTextAreaElement ||
      node instanceof HTMLSelectElement
    ) {
      return true;
    }
    if (node instanceof HTMLElement && node.isContentEditable) {
      return true;
    }
    if (node.getAttribute("role") === "textbox") {
      return true;
    }
    const shadowActive = node.shadowRoot?.activeElement ?? null;
    if (shadowActive && shadowActive !== node) {
      node = shadowActive;
      continue;
    }
    break;
  }
  return false;
}

function isInsideBlockingOverlay(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;
  return Boolean(
    target.closest(
      '[role="dialog"], [aria-modal="true"], [role="menu"], [role="combobox"], [data-slot="popover-content"], [data-slot="select-content"], [data-slot="dropdown-menu-content"]',
    ),
  );
}

function shouldHandleShortcutInPanel(
  panel: HTMLElement | null,
  target: EventTarget | null,
): boolean {
  if (!panel || panel.offsetParent === null) return false;
  const host = panel.closest(".topic-conversation, .chat-panel");
  if (target instanceof HTMLElement) {
    const targetHost = target.closest(".topic-conversation, .chat-panel");
    if (targetHost && host && targetHost !== host) {
      return false;
    }
  }
  const visiblePanels = Array.from(
    document.querySelectorAll<HTMLElement>(
      '[data-question-panel="docked"][data-question-shortcuts="true"]',
    ),
  ).filter((el) => el.offsetParent !== null);
  if (visiblePanels.length <= 1) return true;
  if (target instanceof HTMLElement && host?.contains(target)) return true;
  return visiblePanels[visiblePanels.length - 1] === panel;
}

function OptionRadio({ checked }: { checked: boolean }) {
  return (
    <span
      aria-hidden="true"
      className={cn(
        "relative inline-flex size-4 shrink-0 items-center justify-center rounded-full border transition-colors",
        checked
          ? "border-primary bg-primary"
          : "border-foreground/30 bg-background dark:border-foreground/35 dark:bg-input/30",
      )}
    >
      {checked && (
        <span className="size-1.5 rounded-full bg-primary-foreground" />
      )}
    </span>
  );
}

function OptionCheckbox({ checked }: { checked: boolean }) {
  return (
    <span
      aria-hidden="true"
      className={cn(
        "inline-flex size-4 shrink-0 items-center justify-center rounded-[4px] border transition-colors",
        checked
          ? "border-primary bg-primary text-primary-foreground"
          : "border-foreground/30 bg-background dark:border-foreground/35 dark:bg-input/30",
      )}
    >
      {checked && <Check className="size-3" strokeWidth={2.5} />}
    </span>
  );
}

export function QuestionPrompt({
  request,
  title = request.title,
  source,
  variant = "docked",
  queueCount = 1,
  visible = true,
  onSubmit,
  onCancelTimeout,
}: {
  request: Request;
  title?: string;
  source?: string;
  variant?: "docked" | "card";
  queueCount?: number;
  visible?: boolean;
  onSubmit?: (value: Answer | "allow-run") => Promise<unknown>;
  onCancelTimeout?: () => Promise<unknown>;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const keepOpen = useContext(KeepConversationOpen);
  const reduceMotion = useReducedMotion();
  const panelRef = useRef<HTMLElement>(null);
  const autoAdvanceRef = useRef<number | null>(null);
  const timeoutPausedRef = useRef(false);
  const [collapsed, setCollapsed] = useState(false);
  const [showSecret, setShowSecret] = useState(false);
  const [secretInputMode, setSecretInputMode] = useState<"inline" | "1password">(
    "inline",
  );
  const hasSecretQuestion = request.questions.some((q) => q.secret);
  const secretProviders = useSecretProviders(hasSecretQuestion && visible);
  const onePasswordReady = Boolean(
    secretProviders.data?.config.onePassword?.enabled &&
      secretProviders.data?.onePassword?.cliInstalled,
  );
  const [remainingSeconds, setRemainingSeconds] = useState<number | null>(() =>
    remainingQuestionTimeoutSeconds(request.expiresAt),
  );

  const { draft, setFiles, toggleOption, setCustomAnswer, setQuestionIndex } =
    useQuestionDraft(request.id);

  const questions = request.questions;
  const progress = deriveQuestionProgress(
    questions,
    draft.answers,
    draft.questionIndex,
  );
  const activeQuestion = progress.activeQuestion;

  const picker = useRef<HTMLInputElement>(null);
  const uploads = useRef(
    new WeakMap<File, { id?: string; pendingUploadId?: string }>(),
  );
  const answerMutation = useMutation({
    onMutate: () => keepOpen?.(),
    mutationFn: async (value: Answer) => {
      if (value.allow) {
        const pairs: [string, string[]][] = [];
        const base = `/chats/${request.chatId}`;
        let count = 0;
        for (const q of questions) {
          const files = draft.answers[q.id]?.files;
          if (!files?.length) continue;
          if ((count += files.length) > 8)
            throw new Error(t("attachments.countLimit"));
          const ids: string[] = [];
          for (const file of files) {
            const upload = uploads.current.get(file) ?? {};
            if (!upload.id) {
              uploads.current.set(file, upload);
              upload.id = (
                await uploadAttachmentFile({
                  file,
                  retryState: upload,
                  client: host.client,
                  singleShotPath: base + "/attachments",
                  chunkedPath: base + "/attachment-uploads",
                })
              ).id;
            }
            ids.push(upload.id);
          }
          pairs.push([q.id, ids]);
        }
        if (pairs.length)
          value = { ...value, attachmentIds: Object.fromEntries(pairs) };
      }
      return onSubmit
        ? onSubmit(value)
        : host.api(`/requests/${request.id}/answer`, value);
    },
    onSuccess: () => {
      void host.client.invalidateQueries({ queryKey: ["overview"] });
      if (onSubmit) {
        void host.client.invalidateQueries({ queryKey: ["delegations"] });
      }
    },
  });

  const canCancelTimeout = !onSubmit || Boolean(onCancelTimeout);

  const cancelTimeoutMutation = useMutation({
    mutationFn: () =>
      onCancelTimeout
        ? onCancelTimeout()
        : host.api(`/requests/${request.id}/cancel-timeout`, {}),
    onSuccess: () => {
      void host.client.invalidateQueries({ queryKey: ["overview"] });
    },
    onError: () => {
      timeoutPausedRef.current = false;
      setRemainingSeconds(remainingQuestionTimeoutSeconds(request.expiresAt));
    },
  });

  const isPending = answerMutation.isPending;

  useEffect(() => {
    timeoutPausedRef.current = false;
  }, [request.id]);

  useEffect(() => {
    const sync = () => {
      setRemainingSeconds(remainingQuestionTimeoutSeconds(request.expiresAt));
    };
    sync();
    if (!request.expiresAt) return;
    const timer = window.setInterval(sync, 500);
    return () => window.clearInterval(timer);
  }, [request.expiresAt]);

  const pauseTimeout = () => {
    if (
      !request.expiresAt ||
      !canCancelTimeout ||
      timeoutPausedRef.current ||
      isPending ||
      cancelTimeoutMutation.isPending
    ) {
      return;
    }
    timeoutPausedRef.current = true;
    setRemainingSeconds(null);
    cancelTimeoutMutation.mutate();
  };

  const clearAutoAdvance = () => {
    if (autoAdvanceRef.current !== null) {
      window.clearTimeout(autoAdvanceRef.current);
      autoAdvanceRef.current = null;
    }
  };

  useEffect(() => {
    clearAutoAdvance();
    return clearAutoAdvance;
  }, [activeQuestion?.id, isPending, request.id]);

  const submitAnswers = () => {
    if (isPending) return;
    const answers = buildQuestionAnswers(questions, draft.answers);
    if (!answers) return;
    clearAutoAdvance();
    answerMutation.mutate({ allow: true, answers });
  };

  const dismissQuestion = () => {
    if (isPending) return;
    clearAutoAdvance();
    answerMutation.mutate({ allow: false, answers: {} });
  };

  const handleAdvanceOrSubmit = () => {
    if (isPending || !activeQuestion) return;
    clearAutoAdvance();
    if (!progress.isLastQuestion) {
      if (!progress.canAdvance) return;
      keepOpen?.();
      setQuestionIndex(progress.questionIndex + 1);
      return;
    }
    submitAnswers();
  };

  const handlePrevious = () => {
    if (isPending || progress.questionIndex <= 0) return;
    clearAutoAdvance();
    keepOpen?.();
    setQuestionIndex(progress.questionIndex - 1);
  };

  const handleSelectOption = (optionId: string) => {
    if (isPending || !activeQuestion) return;
    keepOpen?.();
    pauseTimeout();
    toggleOption(activeQuestion, optionId);
    if (!activeQuestion.multiple && !progress.isLastQuestion) {
      clearAutoAdvance();
      const nextIndex = progress.questionIndex + 1;
      if (reduceMotion) {
        setQuestionIndex(nextIndex);
      } else {
        autoAdvanceRef.current = window.setTimeout(() => {
          autoAdvanceRef.current = null;
          setQuestionIndex(nextIndex);
        }, 180);
      }
    }
  };

  const shortcutsEnabled =
    variant === "docked" &&
    visible &&
    !collapsed &&
    !isPending &&
    Boolean(activeQuestion && activeQuestion.options.length > 0);

  const onDigitShortcut = useEffectEvent((event: KeyboardEvent) => {
    if (
      !activeQuestion ||
      event.defaultPrevented ||
      event.isComposing ||
      event.metaKey ||
      event.ctrlKey ||
      event.altKey
    ) {
      return;
    }
    if (
      isEditableElement(event.target) ||
      isInsideBlockingOverlay(event.target) ||
      !shouldHandleShortcutInPanel(panelRef.current, event.target)
    ) {
      return;
    }
    const digit = Number.parseInt(event.key, 10);
    if (Number.isNaN(digit) || digit < 1 || digit > 9) return;
    const option = activeQuestion.options[digit - 1];
    if (!option) return;
    event.preventDefault();
    handleSelectOption(option.id);
  });

  useEffect(() => {
    if (!shortcutsEnabled) return;
    document.addEventListener("keydown", onDigitShortcut);
    return () => document.removeEventListener("keydown", onDigitShortcut);
  }, [shortcutsEnabled]);

  useEffect(() => {
    setShowSecret(false);
  }, [request.id, activeQuestion?.id]);

  if (!activeQuestion) return null;

  const actionLink = safeQuestionActionUrl(activeQuestion.actionUrl);
  const canAttach =
    activeQuestion.allowAttachments &&
    !activeQuestion.secret &&
    !!request.chatId &&
    !request.delegationAgentId;
  const files = progress.activeDraft?.files ?? [];
  const attach = (incoming: FileList | null) => {
    if (!incoming?.length || !canAttach || isPending) return;
    pauseTimeout();
    keepOpen?.();
    setFiles(activeQuestion.id, [...files, ...Array.from(incoming)]);
  };
  const customAllowed = allowsCustomAnswer(activeQuestion);
  const optional = !isQuestionRequired(activeQuestion);
  const headerLabel =
    activeQuestion.header?.trim() ||
    (questions.length > 1
      ? `${t("chat.questionHeader")} ${progress.questionIndex + 1}`
      : title?.trim() || t("chat.questionHeader"));
  const showCustomInput = customAllowed;
  const isFreeTextOnly = activeQuestion.options.length === 0;
  const customPlaceholder =
    activeQuestion.placeholder?.trim() ||
    (isFreeTextOnly
      ? t("chat.questionFreeTextPlaceholder")
      : t("chat.questionCustomPlaceholder"));

  return (
    <section
      ref={panelRef}
      data-question-panel={variant}
      data-question-shortcuts={shortcutsEnabled ? "true" : "false"}
      data-kind="question"
      role="group"
      aria-label={source ? `${headerLabel} · ${source}` : headerLabel}
      aria-busy={isPending}
      className={cn(
        "question-prompt overflow-hidden rounded-xl border border-border/80 bg-(--panel-background)",
        variant === "docked" && "mb-2 rounded-2xl",
      )}
    >
      {/* Header row */}
      <div className="flex min-h-9 items-center gap-1 px-2 py-1">
        {variant === "docked" ? (
          <button
            type="button"
            className="flex min-w-0 flex-1 items-center gap-2 rounded-md px-1.5 py-1 text-left transition-colors duration-150 outline-none hover:bg-control-hover focus-visible:bg-control-focus"
            aria-expanded={!collapsed}
            aria-label={
              collapsed ? t("chat.questionExpand") : t("chat.questionCollapse")
            }
            title={
              collapsed ? t("chat.questionExpand") : t("chat.questionCollapse")
            }
            onClick={() => setCollapsed((prev) => !prev)}
          >
            <span
              className="size-2 shrink-0 rounded-full bg-(--status-attention)"
              aria-hidden="true"
            />
            <span className="min-w-0 truncate text-[length:var(--text-control)] font-semibold text-foreground">
              {headerLabel}
            </span>
            {optional && (
              <span className="shrink-0 text-xs text-muted-foreground">
                ({t("chat.questionOptional")})
              </span>
            )}
            {source && (
              <span className="min-w-0 truncate text-xs text-muted-foreground">
                · {source}
              </span>
            )}
            {collapsed && (
              <span className="min-w-0 flex-1 truncate text-xs text-muted-foreground">
                · {activeQuestion.text}
              </span>
            )}
          </button>
        ) : (
          <div className="flex min-w-0 flex-1 items-center gap-2 px-1.5 py-1">
            <CircleHelp
              className="size-4 shrink-0 text-(--status-attention)"
              aria-hidden="true"
            />
            <span className="min-w-0 truncate text-[length:var(--text-control)] font-semibold text-foreground">
              {headerLabel}
            </span>
            {optional && (
              <span className="shrink-0 text-xs text-muted-foreground">
                ({t("chat.questionOptional")})
              </span>
            )}
            {source && (
              <span className="min-w-0 truncate text-xs text-muted-foreground">
                · {source}
              </span>
            )}
          </div>
        )}

        <div className="flex shrink-0 items-center gap-0.5">
          {remainingSeconds !== null &&
            (!canCancelTimeout ? (
              <span
                data-question-countdown=""
                title={t("chat.questionCountdownReadonlyTooltip")}
                className={cn(
                  "inline-flex h-6 items-center gap-1 rounded-md px-1.5 text-xs font-medium tabular-nums",
                  remainingSeconds <= 30
                    ? "text-(--status-attention)"
                    : "text-muted-foreground",
                )}
              >
                <Clock className="size-3 shrink-0" aria-hidden="true" />
                <span>{formatQuestionCountdown(remainingSeconds)}</span>
              </span>
            ) : (
              <button
                type="button"
                data-question-countdown=""
                disabled={isPending || cancelTimeoutMutation.isPending}
                aria-label={t("chat.questionCountdownPauseAria", {
                  time: formatQuestionCountdown(remainingSeconds),
                })}
                title={t("chat.questionCountdownTooltip")}
                onClick={pauseTimeout}
                className={cn(
                  "inline-flex h-6 items-center gap-1 rounded-md px-1.5 text-xs font-medium tabular-nums transition-colors duration-150 outline-none hover:bg-control-hover focus-visible:bg-control-focus disabled:pointer-events-none disabled:opacity-50",
                  remainingSeconds <= 30
                    ? "text-(--status-attention)"
                    : "text-muted-foreground",
                )}
              >
                <Clock className="size-3 shrink-0" aria-hidden="true" />
                <span>{formatQuestionCountdown(remainingSeconds)}</span>
              </button>
            ))}
          {queueCount > 1 && (
            <span className="px-1.5 text-xs text-muted-foreground tabular-nums">
              {t("chat.questionMorePending", { count: queueCount - 1 })}
            </span>
          )}
          {questions.length > 1 && (
            <span
              className="px-1.5 text-xs font-medium text-muted-foreground tabular-nums"
              data-question-step=""
            >
              {progress.questionIndex + 1}/{questions.length}
            </span>
          )}
          {variant === "docked" && (
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              aria-label={
                collapsed
                  ? t("chat.questionExpand")
                  : t("chat.questionCollapse")
              }
              title={
                collapsed
                  ? t("chat.questionExpand")
                  : t("chat.questionCollapse")
              }
              onClick={() => setCollapsed((prev) => !prev)}
            >
              <ChevronDown
                className={cn(
                  "size-3.5 transition-transform duration-150 motion-reduce:transition-none",
                  collapsed && "-rotate-90",
                )}
              />
            </Button>
          )}
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            disabled={isPending}
            aria-label={t("chat.questionDismiss")}
            title={t("chat.questionDismiss")}
            onClick={dismissQuestion}
          >
            <X className="size-3.5" />
          </Button>
        </div>
      </div>

      {/* Collapsible body & footer */}
      <AnimatePresence initial={false}>
        {!collapsed && (
          <motion.div
            initial={reduceMotion ? false : { height: 0, opacity: 0 }}
            animate={{ height: "auto", opacity: 1 }}
            exit={reduceMotion ? { opacity: 0 } : { height: 0, opacity: 0 }}
            transition={{ duration: reduceMotion ? 0 : 0.16, ease: "easeOut" }}
            className="overflow-hidden border-t border-border/60"
          >
            <div className="flex max-h-[min(22rem,42dvh)] flex-col gap-3 overflow-y-auto px-3.5 py-3">
              <div className="question-prompt-text text-sm leading-relaxed text-foreground">
                <MessageResponse
                  text={activeQuestion.text}
                  mode="static"
                  className="[&>p:first-child]:mt-0 [&>p:last-child]:mb-0"
                />
              </div>

              {actionLink && (
                <div className="flex flex-wrap items-center gap-2">
                  <Button
                    asChild
                    variant="outline"
                    size="sm"
                    className="h-8 gap-1.5"
                  >
                    <a
                      href={actionLink.href}
                      target="_blank"
                      rel="noopener noreferrer"
                      onClick={() => {
                        keepOpen?.();
                        pauseTimeout();
                      }}
                    >
                      <ExternalLink
                        className="size-3.5 shrink-0"
                        aria-hidden="true"
                      />
                      <span>
                        {activeQuestion.actionLabel?.trim() ||
                          t("chat.questionOpenLink")}
                      </span>
                    </a>
                  </Button>
                  <span
                    className="min-w-0 truncate text-xs text-muted-foreground"
                    title={actionLink.href}
                  >
                    {actionLink.host}
                  </span>
                </div>
              )}

              {activeQuestion.options.length > 0 && (
                <div
                  role={activeQuestion.multiple ? "group" : "radiogroup"}
                  aria-label={activeQuestion.text}
                  className="flex flex-col gap-1"
                >
                  {activeQuestion.options.map((option, index) => {
                    const isSelected = progress.selectedOptionIds.includes(
                      option.id,
                    );
                    return (
                      <div
                        key={`${activeQuestion.id}:${option.id}`}
                        className="flex flex-col"
                      >
                        <button
                          type="button"
                          role={activeQuestion.multiple ? "checkbox" : "radio"}
                          aria-checked={isSelected}
                          disabled={isPending}
                          onClick={() => handleSelectOption(option.id)}
                          className={cn(
                            "group flex w-full items-start gap-2.5 rounded-lg px-2.5 py-2 text-left transition-colors duration-150 motion-reduce:transition-none outline-none disabled:pointer-events-none disabled:opacity-50",
                            isSelected
                              ? "bg-control-selected text-foreground focus-visible:bg-control-focus"
                              : "text-foreground/85 hover:bg-control-hover focus-visible:bg-control-focus",
                          )}
                        >
                          <span className="flex h-5 shrink-0 items-center">
                            {activeQuestion.multiple ? (
                              <OptionCheckbox checked={isSelected} />
                            ) : (
                              <OptionRadio checked={isSelected} />
                            )}
                          </span>
                          <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                            <span className="flex flex-wrap items-center gap-1.5 text-sm leading-5 font-medium wrap-break-word text-foreground">
                              <span>{option.label}</span>
                              {option.recommended &&
                                !optionHasRecommendationText(option.label) && (
                                  <span className="rounded bg-muted px-1.5 py-0.5 text-[11px] leading-none font-medium text-muted-foreground">
                                    {t("chat.questionRecommended")}
                                  </span>
                                )}
                            </span>
                            {option.description &&
                              option.description !== option.label && (
                                <span className="text-xs leading-relaxed wrap-break-word text-muted-foreground">
                                  {option.description}
                                </span>
                              )}
                          </span>
                          {variant === "docked" && index < 9 && (
                            <span className="flex h-5 shrink-0 items-center">
                              <kbd
                                aria-hidden="true"
                                className="inline-flex h-4.5 min-w-4.5 items-center justify-center rounded border border-border/80 bg-background px-1 font-sans text-[11px] text-muted-foreground tabular-nums"
                              >
                                {index + 1}
                              </kbd>
                            </span>
                          )}
                        </button>
                        {option.preview && (
                          <div className="mt-1 mb-1.5 ml-9 mr-2 overflow-x-auto text-xs text-muted-foreground">
                            <MessageResponse
                              text={option.preview}
                              mode="static"
                              className="[&>p:first-child]:mt-0 [&>p:last-child]:mb-0"
                            />
                          </div>
                        )}
                      </div>
                    );
                  })}
                </div>
              )}

              {showCustomInput && (
                <div
                  className="flex flex-col gap-1"
                  onPaste={(event) => {
                    if (canAttach && event.clipboardData.files.length) {
                      event.preventDefault();
                      event.stopPropagation();
                      attach(event.clipboardData.files);
                    }
                  }}
                  onDragOver={(event) => {
                    if (canAttach && event.dataTransfer.types.includes("Files"))
                      event.preventDefault();
                  }}
                  onDrop={(event) => {
                    if (canAttach && event.dataTransfer.files.length) {
                      event.preventDefault();
                      event.stopPropagation();
                      attach(event.dataTransfer.files);
                    }
                  }}
                >
                  {activeQuestion.secret ? (
                    <>
                      {onePasswordReady && (
                        <ToggleGroup
                          type="single"
                          variant="segmented"
                          size="sm"
                          value={secretInputMode}
                          onValueChange={(next) => {
                            if (next === "inline" || next === "1password") {
                              setSecretInputMode(next);
                              pauseTimeout();
                            }
                          }}
                          className="mb-1.5 w-fit"
                        >
                          <ToggleGroupItem value="inline">
                            {t("secrets.sourceInline")}
                          </ToggleGroupItem>
                          <ToggleGroupItem value="1password">
                            <KeyRound className="mr-1 size-3" aria-hidden="true" />
                            1Password
                          </ToggleGroupItem>
                        </ToggleGroup>
                      )}
                      <div className="relative flex items-center">
                        <Input
                          type={
                            secretInputMode === "1password" || showSecret
                              ? "text"
                              : "password"
                          }
                          autoComplete="off"
                          className={
                            secretInputMode === "1password"
                              ? "font-mono text-xs"
                              : "pr-9"
                          }
                          aria-label={t("chat.answerLabel", {
                            question: activeQuestion.text,
                          })}
                          placeholder={
                            secretInputMode === "1password"
                              ? "op://Vault/Item/field"
                              : customPlaceholder
                          }
                          disabled={isPending}
                          value={progress.customAnswer}
                          onCompositionStart={keepOpen}
                          onChange={(event) => {
                            keepOpen?.();
                            pauseTimeout();
                            setCustomAnswer(activeQuestion, event.target.value);
                          }}
                          onKeyDown={(event) => {
                            if (
                              event.key === "Enter" &&
                              !event.shiftKey &&
                              !event.nativeEvent.isComposing
                            ) {
                              event.preventDefault();
                              handleAdvanceOrSubmit();
                            }
                          }}
                        />
                        {secretInputMode === "inline" && (
                          <Button
                            type="button"
                            variant="ghost"
                            size="icon-xs"
                            className="absolute right-1.5 text-muted-foreground hover:text-foreground"
                            disabled={isPending}
                            aria-pressed={showSecret}
                            aria-label={
                              showSecret
                                ? t("chat.questionHideSecret")
                                : t("chat.questionShowSecret")
                            }
                            title={
                              showSecret
                                ? t("chat.questionHideSecret")
                                : t("chat.questionShowSecret")
                            }
                            onClick={() => setShowSecret((prev) => !prev)}
                          >
                            {showSecret ? (
                              <EyeOff className="size-3.5" aria-hidden="true" />
                            ) : (
                              <Eye className="size-3.5" aria-hidden="true" />
                            )}
                          </Button>
                        )}
                      </div>
                      <p className="text-[11px] text-muted-foreground">
                        {t("chat.questionSecretHint")}
                      </p>
                    </>
                  ) : (
                    <Textarea
                      aria-label={t("chat.answerLabel", {
                        question: activeQuestion.text,
                      })}
                      inputMode={
                        activeQuestion.inputType === "integer"
                          ? "numeric"
                          : activeQuestion.inputType === "number"
                            ? "decimal"
                            : undefined
                      }
                      placeholder={customPlaceholder}
                      rows={isFreeTextOnly ? 2 : 1}
                      disabled={isPending}
                      className={cn(
                        "resize-none bg-background/80 text-sm",
                        isFreeTextOnly ? "min-h-16" : "min-h-9",
                      )}
                      value={progress.customAnswer}
                      onCompositionStart={keepOpen}
                      onChange={(event) => {
                        keepOpen?.();
                        pauseTimeout();
                        setCustomAnswer(activeQuestion, event.target.value);
                      }}
                      onKeyDown={(event) => {
                        if (
                          event.key === "Enter" &&
                          !event.shiftKey &&
                          !event.nativeEvent.isComposing
                        ) {
                          event.preventDefault();
                          handleAdvanceOrSubmit();
                        }
                      }}
                    />
                  )}
                  {canAttach && (
                    <div className="flex flex-wrap items-center gap-1">
                      <input
                        ref={picker}
                        type="file"
                        multiple
                        hidden
                        onChange={(event) => {
                          attach(event.target.files);
                          event.target.value = "";
                        }}
                      />
                      <Button
                        variant="ghost"
                        size="sm"
                        disabled={isPending}
                        onClick={() => {
                          pauseTimeout();
                          picker.current?.click();
                        }}
                      >
                        <Paperclip />
                        {t("attachments.add")}
                      </Button>
                      {files.map((file, i) => (
                        <Button
                          key={i}
                          variant="secondary"
                          size="sm"
                          className="max-w-full"
                          disabled={isPending}
                          aria-label={t("attachments.remove", {
                            name: file.name,
                          })}
                          onClick={() =>
                            setFiles(
                              activeQuestion.id,
                              files.filter((_, j) => j !== i),
                            )
                          }
                        >
                          <span className="truncate">{file.name}</span>
                          <X />
                        </Button>
                      ))}
                    </div>
                  )}
                </div>
              )}

              {answerMutation.error && (
                <ErrorNotice error={answerMutation.error} />
              )}
            </div>

            {/* Footer actions */}
            <div className="flex items-center justify-between gap-2 border-t border-border/60 px-3 py-2">
              <div className="flex items-center gap-1">
                {questions.length > 1 && (
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    disabled={isPending || progress.questionIndex === 0}
                    onClick={handlePrevious}
                  >
                    <ChevronLeft data-icon="inline-start" />
                    {t("chat.questionPrevious")}
                  </Button>
                )}
              </div>

              <div className="flex items-center gap-1.5">
                {!progress.isLastQuestion ? (
                  <Button
                    type="button"
                    size="sm"
                    variant={
                      optional && progress.resolvedAnswer === null
                        ? "outline"
                        : "default"
                    }
                    disabled={isPending || !progress.canAdvance}
                    onClick={handleAdvanceOrSubmit}
                  >
                    {optional && progress.resolvedAnswer === null
                      ? t("chat.questionSkip")
                      : t("chat.questionNext")}
                    <ChevronRight data-icon="inline-end" />
                  </Button>
                ) : (
                  <Button
                    type="button"
                    size="sm"
                    disabled={isPending || !progress.isComplete}
                    onClick={submitAnswers}
                  >
                    {isPending ? (
                      <LoaderCircle
                        className="animate-spin motion-reduce:animate-none"
                        data-icon="inline-start"
                      />
                    ) : (
                      <Check data-icon="inline-start" />
                    )}
                    {t("chat.answer")}
                  </Button>
                )}
              </div>
            </div>
          </motion.div>
        )}
      </AnimatePresence>
    </section>
  );
}
