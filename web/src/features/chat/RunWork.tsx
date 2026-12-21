import { useEffect, useState, type ReactNode } from "react";
import { ChevronRight } from "lucide-react";
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import type { Item, Run } from "@/api/types.gen";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible";
import { isWorking } from "./RunStatus";

export function subagentTitle(item?: Item) {
  return item?.title || item?.subagent?.prompt?.split("\n", 1)[0];
}

export function formatDuration(elapsed: number, t: TFunction) {
  if (!Number.isFinite(elapsed) || elapsed < 0) return;
  const seconds = Math.floor(elapsed / 1000);
  return [
    seconds >= 3600 &&
      t("chat.durationHours", { count: Math.floor(seconds / 3600) }),
    seconds >= 60 &&
      t("chat.durationMinutes", { count: Math.floor(seconds / 60) % 60 }),
    t("chat.durationSeconds", { count: seconds % 60 }),
  ]
    .filter(Boolean)
    .join(" ");
}

export function RunWork({
  run,
  hasWork,
  onOpenChange,
  children,
}: {
  run: Run;
  hasWork?: boolean;
  onOpenChange?: (open: boolean) => void;
  children?: ReactNode;
}) {
  const { t } = useTranslation();
  const [now, setNow] = useState(Date.now);
  const ticking =
    !run.finishedAt && (isWorking(run.status) || run.status === "waiting_user");
  useEffect(() => {
    if (!ticking) return;
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [ticking]);
  const elapsed =
    (run.finishedAt ? Date.parse(run.finishedAt) : ticking ? now : NaN) -
    Date.parse(run.startedAt ?? run.createdAt);
  const duration = formatDuration(elapsed, t);
  const label = duration ? t("chat.elapsed", { duration }) : undefined;
  const expandable = Boolean(hasWork ?? children);
  if (!label && !expandable) return null;
  return expandable ? (
    <RunWorkDetails
      label={label || t("chat.activity")}
      hint={t("chat.elapsedHint")}
      expandable
      onOpenChange={onOpenChange}
    >
      {children}
    </RunWorkDetails>
  ) : (
    <RunWorkDetails label={label} hint={t("chat.elapsedHint")} />
  );
}

export function RunWorkDetails({
  label,
  hint,
  summary,
  defaultOpen,
  expandable,
  onOpenChange,
  children,
}: {
  label?: ReactNode;
  hint?: string;
  summary?: string;
  defaultOpen?: boolean;
  expandable?: boolean;
  onOpenChange?: (open: boolean) => void;
  children?: ReactNode;
}) {
  if (!expandable && !children) {
    return (
      <div className="run-work" title={hint}>
        {label}
      </div>
    );
  }
  return (
    <Collapsible
      className="run-work"
      defaultOpen={defaultOpen}
      onOpenChange={onOpenChange}
    >
      <CollapsibleTrigger
        className="group/run-work-toggle run-work-toggle inline-flex max-w-full items-center gap-1.5 rounded-lg whitespace-nowrap transition-colors duration-150 select-none hover:bg-control-hover hover:text-foreground focus-visible:bg-control-focus focus-visible:text-foreground motion-reduce:transition-none"
        data-subagents={!!summary || undefined}
        title={hint}
      >
        {summary ? (
          <>
            <span className="font-medium text-foreground">{label}</span>
            <span className="min-w-0 whitespace-normal text-left text-xs">
              {summary}
            </span>
          </>
        ) : (
          label
        )}
        <ChevronRight
          aria-hidden="true"
          className="size-4 shrink-0 transition-transform group-data-[subagents]/run-work-toggle:order-first group-aria-expanded/run-work-toggle:rotate-90 motion-reduce:transition-none"
        />
      </CollapsibleTrigger>
      <CollapsibleContent className="message-body pt-4">
        {children}
      </CollapsibleContent>
    </Collapsible>
  );
}
