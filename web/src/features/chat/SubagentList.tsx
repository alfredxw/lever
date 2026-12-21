import { useEffect, useMemo, useState } from "react";
import { Check, ChevronRight, LoaderCircle } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useHost } from "@/api/hostContext";
import type { Answer, DelegatedRun, Item, Request, Run } from "@/api/types.gen";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible";
import { cn } from "@/lib/utils";
import { RequestCard } from "./RequestCard";
import { formatDuration } from "./RunWork";
import { useSubagentInspector } from "./SubagentInspector";
import {
  buildUnifiedSubagents,
  isSubagentActive,
  subagentSummaryPhrase,
  tallySubagents,
  type UnifiedSubagent,
} from "./subagentModel";

function SubagentGlyph({ status }: { status: string }) {
  if (status === "running" || status === "starting" || status === "queued") {
    return (
      <LoaderCircle
        className="size-3 shrink-0 animate-spin text-(--status-positive) motion-reduce:animate-none"
        aria-hidden="true"
      />
    );
  }
  if (status === "waiting_user") {
    return (
      <span
        className="inline-block size-1.5 shrink-0 rounded-full bg-(--status-attention)"
        aria-hidden="true"
      />
    );
  }
  if (status === "failed") {
    return (
      <span
        className="inline-block size-1.5 shrink-0 rounded-full bg-destructive"
        aria-hidden="true"
      />
    );
  }
  if (status === "completed") {
    return (
      <Check
        className="size-3 shrink-0 text-muted-foreground"
        aria-hidden="true"
      />
    );
  }
  return (
    <span
      className="inline-block size-1.5 shrink-0 rounded-full bg-muted-foreground/50"
      aria-hidden="true"
    />
  );
}

export function SubagentList({
  run,
  nativeItems,
  managedRuns,
  requests,
  allRequests,
}: {
  run: Run;
  nativeItems: Item[];
  managedRuns: DelegatedRun[];
  requests: Request[];
  allRequests?: Request[];
}) {
  const { t } = useTranslation();
  const host = useHost();
  const inspector = useSubagentInspector();

  const items = useMemo(
    () =>
      buildUnifiedSubagents({
        run,
        nativeItems,
        managedRuns,
        requests,
        allRequests,
        t,
      }),
    [run, nativeItems, managedRuns, requests, allRequests, t],
  );

  const counts = useMemo(() => tallySubagents(items), [items]);
  const [userOpen, setUserOpen] = useState<boolean | null>(null);
  const autoOpen = counts.active > 0 || counts.failed > 0;
  const open = userOpen ?? autoOpen;

  const [now, setNow] = useState(Date.now);
  const anyTicking = useMemo(
    () =>
      items.some(
        (item) =>
          !item.finishedAt &&
          Boolean(item.startedAt) &&
          isSubagentActive(item.status),
      ),
    [items],
  );
  useEffect(() => {
    if (!anyTicking) return;
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [anyTicking]);

  if (items.length === 0) return null;

  const summary = subagentSummaryPhrase(items, t);
  const groupDuration = (() => {
    const starts = items
      .map((i) => (i.startedAt ? Date.parse(i.startedAt) : NaN))
      .filter(Number.isFinite);
    if (!starts.length) return undefined;
    const earliest = Math.min(...starts);
    const ends = items
      .map((i) =>
        i.finishedAt
          ? Date.parse(i.finishedAt)
          : isSubagentActive(i.status)
            ? now
            : NaN,
      )
      .filter(Number.isFinite);
    if (!ends.length) return undefined;
    return formatDuration(Math.max(...ends) - earliest, t);
  })();

  const isInspectingThisRun = inspector.active?.runId === run.id;

  return (
    <Collapsible
      open={open}
      onOpenChange={setUserOpen}
      className="flex min-w-0 flex-col"
    >
      <CollapsibleTrigger className="group/sub-toggle -ms-1.5 inline-flex w-fit max-w-full items-center gap-1.5 rounded-md px-1.5 py-0.5 text-left text-[12.5px] text-muted-foreground transition-colors hover:bg-control-hover hover:text-foreground focus-visible:bg-control-focus focus-visible:text-foreground">
        <ChevronRight
          aria-hidden="true"
          className="size-3.5 shrink-0 transition-transform duration-150 group-aria-expanded/sub-toggle:rotate-90 motion-reduce:transition-none"
        />
        <span className="truncate font-medium text-foreground">{summary}</span>
        {groupDuration && (
          <span className="shrink-0 text-xs text-muted-foreground tabular-nums">
            · {groupDuration}
          </span>
        )}
      </CollapsibleTrigger>

      <CollapsibleContent className="mt-1">
        <div
          className="ms-1.5 flex min-w-0 flex-col gap-0.5 border-s border-border ps-3.5"
          role="list"
          aria-label={t("chat.subagentCount", { count: items.length })}
        >
          {items.map((item) => (
            <CalmSubagentRow
              key={item.id}
              item={item}
              now={now}
              selected={
                isInspectingThisRun && inspector.active?.selectedId === item.id
              }
              hideInlineApproval={
                isInspectingThisRun && inspector.active?.selectedId === item.id
              }
              onInspect={() => inspector.openSubagent(run.id, item.id)}
              onAnswerRemote={
                item.delegatedRun?.deviceId && item.delegatedRun.remoteRowId
                  ? (reqId, value) =>
                      host.api(
                        `/delegations/remote/${item.delegatedRun!.remoteRowId}/answer`,
                        value === "allow-run"
                          ? { requestId: reqId, allowRun: true }
                          : { requestId: reqId, answer: value },
                      )
                  : undefined
              }
            />
          ))}
        </div>
      </CollapsibleContent>
    </Collapsible>
  );
}

function CalmSubagentRow({
  item,
  now,
  selected,
  hideInlineApproval,
  onInspect,
  onAnswerRemote,
}: {
  item: UnifiedSubagent;
  now: number;
  selected: boolean;
  hideInlineApproval: boolean;
  onInspect: () => void;
  onAnswerRemote?: (reqId: string, value: Answer | "allow-run") => Promise<unknown>;
}) {
  const { t } = useTranslation();
  const duration = useMemo(() => {
    if (!item.startedAt) return undefined;
    const end = item.finishedAt
      ? Date.parse(item.finishedAt)
      : isSubagentActive(item.status)
        ? now
        : NaN;
    return formatDuration(end - Date.parse(item.startedAt), t);
  }, [item.startedAt, item.finishedAt, item.status, now, t]);

  const subtitle = (() => {
    if (item.status === "failed") {
      return (item.result || item.progress || "")
        .split(/\r?\n/, 1)[0]
        .trim();
    }
    if (item.status === "running" || item.status === "waiting_user") {
      return (item.progress || "").split(/\r?\n/, 1)[0].trim();
    }
    return "";
  })();

  return (
    <div role="listitem" className="flex min-w-0 flex-col">
      <button
        type="button"
        onClick={onInspect}
        className={cn(
          "-ms-2 flex w-[calc(100%+0.5rem)] min-w-0 items-start justify-between gap-3 rounded-lg px-2 py-1.5 text-left transition-colors hover:bg-control-hover focus-visible:bg-control-focus",
          selected && "bg-control-selected",
        )}
      >
        <span className="flex min-w-0 flex-1 items-start gap-2">
          <span className="flex h-[18px] w-3.5 shrink-0 items-center justify-center">
            <SubagentGlyph status={item.status} />
          </span>
          <span className="flex min-w-0 flex-1 flex-col gap-0.5">
            <span className="truncate text-[13px] leading-snug font-medium text-foreground">
              {item.title}
            </span>
            {subtitle && (
              <span
                className={cn(
                  "truncate text-xs leading-snug",
                  item.status === "failed"
                    ? "text-destructive"
                    : item.status === "waiting_user"
                      ? "text-(--status-attention)"
                      : "text-muted-foreground",
                )}
              >
                {subtitle}
              </span>
            )}
          </span>
        </span>
        <span className="flex shrink-0 items-center gap-1 pt-0.5 text-xs text-muted-foreground tabular-nums">
          {duration && <span>{duration}</span>}
          <ChevronRight className="size-3.5 opacity-60" aria-hidden="true" />
        </span>
      </button>

      {!hideInlineApproval && item.requests.length > 0 && (
        <div className="my-1 ms-5.5 flex min-w-0 flex-col gap-2">
          {item.requests.map((req) => (
            <RequestCard
              key={req.id}
              request={req}
              source={t("chat.requestFromNamedSubagent", {
                title: item.title,
              })}
              onSubmit={
                onAnswerRemote
                  ? (value) => onAnswerRemote(req.id, value)
                  : undefined
              }
            />
          ))}
        </div>
      )}
    </div>
  );
}
