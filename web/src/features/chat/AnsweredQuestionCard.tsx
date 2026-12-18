import { useState } from "react";
import { AnimatePresence, motion, useReducedMotion } from "motion/react";
import { Check, ChevronDown, Clock, X } from "lucide-react";
import { useTranslation } from "react-i18next";
import { cn } from "cn";
import { MessageResponse } from "@/components/ai-elements/message-response";
import {
  optionDisplayLabel,
  optionHasRecommendationText,
  resolveQuestionSummary,
  type QuestionRequestLike,
  type ResolvedQuestionItem,
  type ResolvedQuestionOutcome,
} from "./questionState";

const MAX_COMPACT_ROWS = 3;

function formatItemValue(
  item: ResolvedQuestionItem,
  outcome: ResolvedQuestionOutcome,
  t: ReturnType<typeof useTranslation>["t"],
): string {
  if (outcome === "dismissed") return t("chat.questionDismissed");
  if (outcome === "expired") return t("chat.questionExpired");
  if (item.maskedSecret) return "••••••";
  const parts: string[] = [
    ...item.selectedOptionLabels,
    ...item.customValues,
  ];
  if (item.attachmentCount)
    parts.push(t("agents.draftAttachments", { count: item.attachmentCount }));
  if (item.usedRecommendationFallback) {
    parts.push(t("chat.questionAutoFallback"));
  }
  if (parts.length > 0) return parts.join(" · ");
  return t("chat.questionSkipped");
}

function outcomeLabel(
  outcome: ResolvedQuestionOutcome,
  t: ReturnType<typeof useTranslation>["t"],
): string {
  switch (outcome) {
    case "auto_answered":
      return t("chat.questionAutoAnswered");
    case "dismissed":
      return t("chat.questionDismissed");
    case "expired":
      return t("chat.questionExpired");
    default:
      return t("chat.questionAnswered");
  }
}

export function AnsweredQuestionCard({
  request,
  source,
  id,
}: {
  request: QuestionRequestLike;
  source?: string;
  id?: string;
}) {
  const { t } = useTranslation();
  const reduceMotion = useReducedMotion();
  const [expanded, setExpanded] = useState(false);

  const summary = resolveQuestionSummary(request);
  if (summary.items.length === 0) return null;

  const { outcome, items } = summary;
  const statusText = outcomeLabel(outcome, t);
  const compactItems = items.slice(0, MAX_COMPACT_ROWS);
  const hiddenCount = Math.max(0, items.length - compactItems.length);

  return (
    <section
      id={id}
      data-answered-question=""
      data-outcome={outcome}
      className="overflow-hidden rounded-xl border border-border/75 bg-(--panel-background) leading-normal"
    >
      <button
        type="button"
        aria-expanded={expanded}
        aria-label={
          expanded
            ? t("chat.questionCollapseAnswer")
            : t("chat.questionExpandAnswer")
        }
        onClick={() => setExpanded((prev) => !prev)}
        className="flex w-full flex-col gap-1.5 px-3 py-2 text-left transition-colors duration-150 outline-none hover:bg-control-hover focus-visible:bg-control-focus"
      >
        <div className="flex min-w-0 items-center justify-between gap-2">
          <div className="flex min-w-0 items-center gap-1.5">
            {outcome === "auto_answered" ? (
              <Clock
                className="size-3.5 shrink-0 text-(--status-attention)"
                aria-hidden="true"
              />
            ) : outcome === "answered" ? (
              <Check
                className="size-3.5 shrink-0 text-muted-foreground"
                aria-hidden="true"
              />
            ) : (
              <X
                className="size-3.5 shrink-0 text-muted-foreground"
                aria-hidden="true"
              />
            )}
            <span
              className={cn(
                "truncate text-xs font-medium",
                outcome === "auto_answered"
                  ? "text-foreground"
                  : "text-muted-foreground",
              )}
            >
              {statusText}
            </span>
            {source && (
              <span className="min-w-0 truncate text-xs text-muted-foreground">
                · {source}
              </span>
            )}
          </div>
          <div className="flex shrink-0 items-center gap-1.5 text-muted-foreground">
            {items.length > 1 && (
              <span className="text-xs tabular-nums">
                {t("chat.questionCount", { count: items.length })}
              </span>
            )}
            <ChevronDown
              className={cn(
                "size-3.5 transition-transform duration-150 motion-reduce:transition-none",
                expanded && "rotate-180",
              )}
              aria-hidden="true"
            />
          </div>
        </div>

        {!expanded && (
          <div className="flex min-w-0 flex-col gap-0.5 pl-5">
            {outcome === "dismissed" || outcome === "expired" ? (
              <p className="truncate text-xs text-muted-foreground">
                {items[0].question.text}
                {items.length > 1 && ` (+${items.length - 1})`}
              </p>
            ) : (
              <>
                {compactItems.map((item) => {
                  const value = formatItemValue(item, outcome, t);
                  return (
                    <div
                      key={item.question.id}
                      className="flex min-w-0 items-baseline gap-1.5 text-xs leading-5"
                    >
                      <span className="max-w-[48%] shrink-0 truncate text-muted-foreground">
                        {item.label}
                      </span>
                      <span
                        className="shrink-0 text-muted-foreground/60"
                        aria-hidden="true"
                      >
                        ·
                      </span>
                      <span
                        className={cn(
                          "min-w-0 flex-1 truncate",
                          item.skipped
                            ? "text-muted-foreground"
                            : "font-medium text-foreground",
                        )}
                      >
                        {value}
                      </span>
                    </div>
                  );
                })}
                {hiddenCount > 0 && (
                  <span className="text-xs text-muted-foreground tabular-nums">
                    +{hiddenCount}
                  </span>
                )}
              </>
            )}
          </div>
        )}
      </button>

      <AnimatePresence initial={false}>
        {expanded && (
          <motion.div
            initial={reduceMotion ? false : { height: 0, opacity: 0 }}
            animate={{ height: "auto", opacity: 1 }}
            exit={reduceMotion ? { opacity: 0 } : { height: 0, opacity: 0 }}
            transition={{ duration: reduceMotion ? 0 : 0.16, ease: "easeOut" }}
            className="overflow-hidden border-t border-border/60"
          >
            <div className="flex flex-col gap-3 px-3.5 py-3">
              {items.map((item) => {
                const { question } = item;
                const options = question.options ?? [];
                const showHeader =
                  Boolean(question.header?.trim()) &&
                  question.header?.trim() !== question.text.trim();
                const hasCustomOrNote =
                  item.maskedSecret ||
                  item.customValues.length > 0 ||
                  item.usedRecommendationFallback ||
                  (outcome !== "dismissed" &&
                    outcome !== "expired" &&
                    item.skipped) ||
                  (options.length === 0 &&
                    (outcome === "dismissed" || outcome === "expired"));

                return (
                  <div
                    key={question.id}
                    className="flex min-w-0 flex-col gap-1.5"
                  >
                    {showHeader && (
                      <span className="text-xs font-medium text-muted-foreground">
                        {question.header}
                      </span>
                    )}
                    <div className="text-sm leading-relaxed text-foreground">
                      <MessageResponse
                        text={question.text}
                        mode="static"
                        className="[&>p:first-child]:mt-0 [&>p:last-child]:mb-0"
                      />
                    </div>

                    {options.length > 0 && (
                      <ul className="flex flex-col gap-1">
                        {options.map((option) => {
                          const isSelected = item.selectedOptionIds.includes(
                            option.id,
                          );
                          const optLabel = optionDisplayLabel(option);
                          const showRecBadge =
                            Boolean(option.recommended) &&
                            !optionHasRecommendationText(optLabel);
                          return (
                            <li
                              key={`${question.id}:${option.id}`}
                              className={cn(
                                "flex items-start gap-2 rounded-lg px-2.5 py-1.5 text-xs",
                                isSelected
                                  ? "bg-control-selected text-foreground"
                                  : "text-muted-foreground",
                              )}
                            >
                              <span
                                className="flex h-4.5 w-3.5 shrink-0 items-center justify-center"
                                aria-hidden="true"
                              >
                                {isSelected ? (
                                  <Check className="size-3.5 text-foreground" />
                                ) : (
                                  <span className="size-1.5 rounded-full bg-border" />
                                )}
                              </span>
                              <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                                <span className="flex flex-wrap items-center gap-1.5 leading-4.5">
                                  <span
                                    className={cn(
                                      "wrap-break-word",
                                      isSelected &&
                                        "font-medium text-foreground",
                                    )}
                                  >
                                    {optLabel}
                                  </span>
                                  {showRecBadge && (
                                    <span className="rounded bg-muted px-1.5 py-0.5 text-[10.5px] leading-none font-medium text-muted-foreground">
                                      {t("chat.questionRecommended")}
                                    </span>
                                  )}
                                </span>
                                {option.description &&
                                  option.description !== optLabel && (
                                    <span className="text-xs leading-relaxed wrap-break-word text-muted-foreground">
                                      {option.description}
                                    </span>
                                  )}
                              </span>
                            </li>
                          );
                        })}
                      </ul>
                    )}

                    {item.attachmentCount && (
                      <span className="text-xs text-muted-foreground">
                        {t("agents.draftAttachments", {
                          count: item.attachmentCount,
                        })}
                      </span>
                    )}
                    {hasCustomOrNote && (
                      <div className="rounded-lg bg-muted/50 px-2.5 py-1.5 text-xs text-foreground">
                        {item.maskedSecret ? (
                          <span className="font-mono text-muted-foreground">
                            ••••••
                          </span>
                        ) : item.usedRecommendationFallback ? (
                          <span className="text-muted-foreground">
                            {t("chat.questionAutoFallback")}
                          </span>
                        ) : item.customValues.length > 0 ? (
                          <div className="flex flex-col gap-0.5">
                            {options.length > 0 && (
                              <span className="text-[11px] text-muted-foreground">
                                {t("chat.questionCustomAnswer")}
                              </span>
                            )}
                            <span className="whitespace-pre-wrap wrap-break-word">
                              {item.customValues.join("\n")}
                            </span>
                          </div>
                        ) : (
                          <span className="text-muted-foreground">
                            {formatItemValue(item, outcome, t)}
                          </span>
                        )}
                      </div>
                    )}
                  </div>
                );
              })}
            </div>
          </motion.div>
        )}
      </AnimatePresence>
    </section>
  );
}
