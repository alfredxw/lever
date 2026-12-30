import { CornerUpLeft, GitFork, LoaderCircle } from "lucide-react";
import { useTranslation } from "react-i18next";
import type { SessionHandoff } from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import { MessageScrollerItem } from "@/components/ui/message-scroller";

export function InheritedTruncatedBanner({
  shown,
  total,
  onOpenOrigin,
}: {
  shown: number;
  total: number;
  onOpenOrigin?: () => void;
}) {
  const { t } = useTranslation();
  return (
    <MessageScrollerItem className="run-content" role="status">
      <div className="flex flex-wrap items-center justify-center gap-2 text-xs text-muted-foreground">
        <span>{t("context.inheritedTruncated", { shown, total })}</span>
        {onOpenOrigin && (
          <>
            <span aria-hidden="true">·</span>
            <button
              type="button"
              className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 font-medium text-foreground/80 transition-colors outline-none hover:bg-control-hover hover:text-foreground focus-visible:bg-control-focus focus-visible:text-foreground"
              onClick={onOpenOrigin}
            >
              <CornerUpLeft className="size-3" aria-hidden="true" />
              <span>{t("context.viewSource")}</span>
            </button>
          </>
        )}
      </div>
    </MessageScrollerItem>
  );
}

export function ForkBoundaryDivider({
  handoff,
  shownCount,
  loading = false,
  error,
  onRetry,
  onOpenOrigin,
}: {
  handoff: SessionHandoff;
  shownCount?: number;
  loading?: boolean;
  error?: Error | null;
  onRetry?: () => void;
  onOpenOrigin?: () => void;
}) {
  const { t } = useTranslation();
  const turnCount = handoff.turnCount ?? shownCount ?? 0;
  const heading =
    turnCount > 0
      ? t("context.inheritedTurns", { count: turnCount })
      : t("context.inheritedGeneric");
  const modeLabel =
    handoff.mode === "native"
      ? t("context.inheritedNative")
      : handoff.mode === "handoff"
        ? t("context.inheritedHandoff")
        : "";
  const tooltip = modeLabel ? `${heading} · ${modeLabel}` : heading;
  const isEmpty = !loading && !error && shownCount === 0;

  return (
    <MessageScrollerItem
      className="run-content"
      role="separator"
      aria-label={t("context.forkDivider")}
      data-fork-divider="true"
    >
      <div className="flex flex-col gap-2">
        {error && (
          <div className="flex flex-wrap items-center justify-center gap-2 text-xs text-destructive">
            <span>{error.message}</span>
            {onRetry && (
              <Button type="button" variant="ghost" size="xs" onClick={onRetry}>
                {t("common.retry")}
              </Button>
            )}
          </div>
        )}
        <div
          className="flex items-center gap-3 text-xs text-muted-foreground"
          title={tooltip}
        >
          <span className="h-px flex-1 bg-border/60" aria-hidden="true" />
          <span className="inline-flex items-center gap-1.5">
            <GitFork className="size-3.5 shrink-0" aria-hidden="true" />
            <span>{t("context.forkDivider")}</span>
            {loading && (
              <LoaderCircle
                className="size-3 shrink-0 animate-spin motion-reduce:animate-none"
                aria-hidden="true"
              />
            )}
            {isEmpty && (
              <>
                <span aria-hidden="true">·</span>
                <span>{t("context.inheritedGeneric")}</span>
                {onOpenOrigin && (
                  <button
                    type="button"
                    className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 font-medium text-foreground/80 transition-colors outline-none hover:bg-control-hover hover:text-foreground focus-visible:bg-control-focus focus-visible:text-foreground"
                    onClick={onOpenOrigin}
                  >
                    <span>{t("context.viewSource")}</span>
                  </button>
                )}
              </>
            )}
          </span>
          <span className="h-px flex-1 bg-border/60" aria-hidden="true" />
        </div>
      </div>
    </MessageScrollerItem>
  );
}
