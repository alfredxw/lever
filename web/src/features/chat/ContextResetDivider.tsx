import { useState } from "react";
import { useTranslation } from "react-i18next";
import type { ContextReset } from "@/api/types.gen";
import { cn } from "@/lib/utils";

export function ContextResetDivider({
  reset,
  canUndo,
  undoing,
  onUndo,
}: {
  reset: ContextReset;
  canUndo?: boolean;
  undoing?: boolean;
  onUndo?: (resetId: string) => void;
}) {
  const { t } = useTranslation();
  const [expanded, setExpanded] = useState(false);

  const hasDetails =
    (reset.bullets && reset.bullets.length > 0) ||
    Boolean(reset.summary?.trim());
  const label =
    reset.mode === "clear"
      ? t("context.resetClearLabel")
      : reset.trigger === "idle"
        ? t("context.resetIdleLabel")
        : t("context.resetSummaryLabel");

  return (
    <div
      className="context-reset-divider my-2 flex flex-col items-center gap-2.5"
      role="separator"
      aria-label={label}
    >
      <div className="flex w-full items-center gap-3">
        <span className="h-px flex-1 bg-border/70" aria-hidden="true" />
        <div className="flex items-center gap-1.5">
          {hasDetails ? (
            <button
              type="button"
              aria-expanded={expanded}
              className="inline-flex items-center gap-1.5 rounded-full px-2.5 py-0.5 text-[11.5px] text-muted-foreground transition-colors hover:bg-control-hover hover:text-foreground"
              onClick={() => setExpanded((prev) => !prev)}
            >
              <span>{label}</span>
              <span className="opacity-70">
                ·{" "}
                {expanded
                  ? t("context.resetHideSummary")
                  : t("context.resetViewSummary")}
              </span>
            </button>
          ) : (
            <span className="px-2 py-0.5 text-[11.5px] text-muted-foreground">
              {label}
            </span>
          )}
          {canUndo && onUndo && (
            <button
              type="button"
              disabled={undoing}
              className={cn(
                "rounded-full bg-control-hover px-2 py-0.5 text-[11.5px] font-medium text-foreground transition-colors hover:bg-control-selected",
                undoing && "opacity-50",
              )}
              onClick={() => onUndo(reset.id)}
            >
              {t("context.resetUndo")}
            </button>
          )}
        </div>
        <span className="h-px flex-1 bg-border/70" aria-hidden="true" />
      </div>

      {expanded && hasDetails && (
        <div className="w-full max-w-xl rounded-xl border border-(--surface-border) bg-(--panel-background) px-3.5 py-2.5 text-xs leading-relaxed text-muted-foreground">
          <div className="flex items-center justify-between gap-2 text-[11.5px]">
            <span className="font-semibold text-foreground">
              {t("context.resetCarryoverHeading")}
            </span>
            <span>{t("context.resetHistoryKept")}</span>
          </div>
          {reset.bullets && reset.bullets.length > 0 ? (
            <ul className="mt-1.5 list-disc space-y-1 pl-4 text-foreground/85">
              {reset.bullets.map((bullet, idx) => (
                <li key={idx}>{bullet}</li>
              ))}
            </ul>
          ) : (
            <p className="mt-1.5 whitespace-pre-wrap text-foreground/85">
              {reset.summary}
            </p>
          )}
        </div>
      )}
    </div>
  );
}
