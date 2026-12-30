import { useMemo, useState, type ReactNode } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { ChevronRight } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { useHost } from "@/api/hostContext";
import { isOptimisticRunId, runSendKey } from "@/api/sendCache";
import type { Agent, Item, Request, Run, Session } from "@/api/types.gen";
import { ErrorNotice, Loading } from "@/components/common";
import { Button } from "@/components/ui/button";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible";
import { useProviders } from "@/features/runtime/queries";
import { AnsweredQuestionCard } from "./AnsweredQuestionCard";
import { ChatResponse, type OpenChatFile } from "./ChatResponse";
import type { MessageActionHandlers } from "./MessageActions";
import { RequestCard } from "./RequestCard";
import { RunActivity } from "./RunActivity";
import { RunWork, subagentTitle } from "./RunWork";
import { isWorking } from "./RunStatus";
import { isBackgroundWaitingRun } from "./backgroundTasksModel";
import { UserMessage } from "./UserMessage";

import {
  partitionCompletedResponseParts,
  responseParts,
  toolAction,
} from "./runActivityLogic";

export type RunResponseProps = MessageActionHandlers & {
  run: Run;
  session: Session;
  agent?: Agent;
  requests: Request[];
  resolvedQuestions?: Request[];
  resolvedApprovals?: Request[];
  inlinePendingRequests?: Request[];
  onOpenFile: OpenChatFile;
  userLeadingAction?: ReactNode;
};

function breakdownItems(
  items: Item[],
  resolvedById: ReadonlyMap<string, Request>,
  inlinePendingById: ReadonlyMap<string, Request>,
) {
  const subagents: Item[] = [];
  const ordinaryItems: Item[] = [];
  const anchoredQuestionIds = new Set<string>();
  let hasInteractiveItem = false;
  for (const item of items) {
    if (item.kind === "subagent") {
      subagents.push(item);
      continue;
    }
    if (item.kind === "question") {
      if (resolvedById.has(item.id) || inlinePendingById.has(item.id)) {
        ordinaryItems.push(item);
        anchoredQuestionIds.add(item.id);
        hasInteractiveItem = true;
      }
      continue;
    }
    if (item.kind === "user") {
      hasInteractiveItem = true;
    }
    ordinaryItems.push(item);
  }
  return {
    subagents,
    parts: responseParts(ordinaryItems),
    hasInteractiveItem,
    anchoredQuestionIds,
  };
}

export function useRunResponse({
  run,
  session,
  agent,
  requests: pendingRequests,
  resolvedQuestions,
  resolvedApprovals,
  inlinePendingRequests,
  onOpenFile,
  onQuote,
  onForward,
  userLeadingAction,
}: RunResponseProps) {
  const { t } = useTranslation();
  const host = useHost();
  const providers = useProviders();
  const provider = providers.data?.find(
    (item) => item.id === run.selection.provider,
  );
  const runtimeName = provider?.name ?? run.selection.provider;
  const autoExpandThinking = provider?.type === "antigravity";
  const [workOpen, setWorkOpen] = useState(false);

  const resolvedById = useMemo(() => {
    const map = new Map<string, Request>();
    for (const request of resolvedQuestions ?? []) {
      map.set(request.id, request);
    }
    return map;
  }, [resolvedQuestions]);

  const inlinePendingById = useMemo(() => {
    const map = new Map<string, Request>();
    for (const request of inlinePendingRequests ?? []) {
      map.set(request.id, request);
    }
    return map;
  }, [inlinePendingRequests]);

  const baseBreakdown = useMemo(
    () => breakdownItems(run.items, resolvedById, inlinePendingById),
    [run.items, resolvedById, inlinePendingById],
  );

  const baseLastPart = baseBreakdown.parts.at(-1);
  const baseCollapseWork =
    run.status === "completed" &&
    !baseBreakdown.hasInteractiveItem &&
    (baseBreakdown.parts.length > 1 || (run.stepCount ?? 0) > 0) &&
    !Array.isArray(baseLastPart) &&
    baseLastPart?.kind === "text";
  const baseWorkParts = baseCollapseWork
    ? partitionCompletedResponseParts(baseBreakdown.parts, run.continued)
        .workParts
    : [];
  const needsLazySteps =
    baseCollapseWork && baseWorkParts.length === 0 && (run.stepCount ?? 0) > 0;

  const shouldRenderWork = workOpen;

  const runPath = `/runs/${encodeURIComponent(run.id)}`;
  const cancelPendingSteer = useMutation({
    mutationFn: (steerRunId: string) =>
      host.api(`/runs/${encodeURIComponent(steerRunId)}/queue`, {
        action: "remove",
      }),
    onSuccess: () => {
      void host.client.invalidateQueries({ queryKey: ["overview"] });
      void host.client.invalidateQueries({ queryKey: ["chat", run.chatId] });
      void host.client.invalidateQueries({
        queryKey: ["session", run.sessionId],
      });
    },
    onError: (error) => toast.error(error.message),
  });
  const finishWaiting = useMutation({
    mutationFn: () => host.api(`${runPath}/finish-waiting`, {}),
    onError: (error) => toast.error(error.message),
  });
  const fullSteps = useQuery({
    queryKey: ["run-steps", run.id],
    queryFn: ({ signal }) =>
      host.api<Run>(`${runPath}?toolOutput=lazy`, undefined, "GET", signal),
    enabled: needsLazySteps && shouldRenderWork,
    staleTime: Infinity,
  });

  const activeItems =
    shouldRenderWork && needsLazySteps && fullSteps.data
      ? fullSteps.data.items
      : run.items;
  const { subagents, parts, hasInteractiveItem, anchoredQuestionIds } = useMemo(
    () =>
      activeItems === run.items
        ? baseBreakdown
        : breakdownItems(activeItems, resolvedById, inlinePendingById),
    [activeItems, run.items, baseBreakdown, resolvedById, inlinePendingById],
  );

  const unanchoredResolvedQuestions = useMemo(
    () =>
      (resolvedQuestions ?? []).filter(
        (request) => !anchoredQuestionIds.has(request.id),
      ),
    [resolvedQuestions, anchoredQuestionIds],
  );
  const nativeSubagentIds = useMemo(
    () => new Set(subagents.map((item) => item.id)),
    [subagents],
  );
  const unanchoredPendingRequests = useMemo(
    () =>
      (inlinePendingRequests ?? []).filter(
        (request) =>
          !anchoredQuestionIds.has(request.id) &&
          !(request.subagentId && nativeSubagentIds.has(request.subagentId)),
      ),
    [inlinePendingRequests, anchoredQuestionIds, nativeSubagentIds],
  );

  const requestSource = (request: Request) => {
    if (!request.subagentId) return undefined;
    const title = subagentTitle(
      subagents.find((item) => item.id === request.subagentId),
    );
    return title
      ? t("chat.requestFromNamedSubagent", { title })
      : t("chat.requestFromSubagent");
  };

  const lastPart = parts.at(-1);
  const lastItem = Array.isArray(lastPart) ? lastPart.at(-1) : lastPart;
  const activityStatus =
    run.status === "running" && pendingRequests.length
      ? "waiting_user"
      : run.status;
  const runActive =
    (run.status === "starting" || run.status === "running") &&
    pendingRequests.length === 0;
  const runningSubagents = subagents.filter(
    (item) => item.status === "running",
  ).length;
  const hasPendingSteer = activeItems.some(
    (item) =>
      item.kind === "user" &&
      (item.status === "running" || item.status === "pending"),
  );
  const repliedWithBackgroundCommands =
    lastItem?.kind === "text" &&
    lastItem.status === "completed" &&
    Boolean(lastItem.text.trim()) &&
    !hasPendingSteer
      ? activeItems.filter(
          (item) =>
            item.kind === "tool" &&
            item.status === "running" &&
            toolAction(item) === "command",
        )
      : [];
  const backgroundWaiting = isBackgroundWaitingRun(run);
  const streamingFinalText =
    lastItem?.kind === "text" &&
    lastItem.status === "running" &&
    Boolean(lastItem.text.trim());
  const trailingThinking =
    runActive &&
    !backgroundWaiting &&
    !Array.isArray(lastPart) &&
    (!streamingFinalText || run.modelQueuePosition != null);
  const collapseWork =
    run.status === "completed" &&
    !hasInteractiveItem &&
    (parts.length > 1 || (run.stepCount ?? 0) > 0) &&
    !Array.isArray(lastPart) &&
    lastPart?.kind === "text";
  const { workParts, visibleParts } = collapseWork
    ? partitionCompletedResponseParts(parts, run.continued)
    : { workParts: [], visibleParts: parts };
  const hasResolvedApprovals = (resolvedApprovals?.length ?? 0) > 0;
  const hasWorkParts = workParts.length > 0 || needsLazySteps || hasResolvedApprovals;
  const previewEndpoint = host.apiUrl(`${runPath}/preview`);
  const renderPart = (part: Item | Item[]) =>
    Array.isArray(part) ? (
      <RunActivity
        key={part[0].id}
        items={part}
        detailPath={runPath}
        runStatus={activityStatus}
        live={part === lastPart && runActive}
        modelQueuePosition={run.modelQueuePosition}
        autoExpandThinking={autoExpandThinking}
        runningSubagents={runningSubagents}
        previewEndpoint={previewEndpoint}
      />
    ) : part.kind === "question" ? (
      (() => {
        const resolved = resolvedById.get(part.id);
        if (resolved) {
          return (
            <AnsweredQuestionCard
              key={resolved.id}
              request={resolved}
              source={requestSource(resolved)}
            />
          );
        }
        const pending = inlinePendingById.get(part.id);
        if (pending) {
          return (
            <RequestCard
              key={pending.id}
              request={pending}
              source={requestSource(pending)}
            />
          );
        }
        return null;
      })()
    ) : part.kind === "user" && part.message ? (
      <div key={runSendKey({ id: part.id })} data-steer-run-id={part.id}>
        <UserMessage
          sessionId={run.sessionId}
          message={part.message}
          archived={agent?.archived}
          onQuote={onQuote}
          onForward={onForward}
          leadingAction={
            part.status === "completed" ? userLeadingAction : undefined
          }
        />
        {(part.status === "unknown" ||
          part.status === "running" ||
          part.status === "pending") && (
          <div className="flex items-center justify-end gap-1.5 text-xs text-muted-foreground">
            <p role="status">
              {t(
                part.status === "pending"
                  ? "queue.steerWhenReady"
                  : part.status === "running"
                    ? "queue.steering"
                    : "queue.unconfirmed",
              )}
            </p>
            {part.status === "pending" &&
              !agent?.archived &&
              !isOptimisticRunId(part.id) && (
                <Button
                  type="button"
                  variant="ghost"
                  size="xs"
                  className="h-5 px-1.5 text-[11px] text-muted-foreground hover:text-foreground"
                  disabled={cancelPendingSteer.isPending}
                  onClick={() => cancelPendingSteer.mutate(part.id)}
                >
                  {t("common.cancel")}
                </Button>
              )}
          </div>
        )}
      </div>
    ) : (
      <ChatResponse
        key={part.id}
        runId={run.id}
        text={part.text}
        citations={part.citations}
        fallbackItems={part.text.includes("\uE200") ? activeItems : undefined}
        running={isWorking(run.status) && part.status === "running"}
        session={session}
        agentRoots={agent?.profile.roots}
        onOpenFile={onOpenFile}
      />
    );
  const renderResolvedApproval = (request: Request) => {
    const statusLabel = request.autoAnswered
      ? t("chat.approvalAutoAnswered")
      : request.status === "answered"
        ? request.answer?.allow
          ? t("chat.approvalAllowed")
          : t("chat.approvalDeclined")
        : request.status === "cancelled"
          ? t("chat.approvalCancelled")
          : request.status === "expired"
            ? t("chat.approvalExpired")
            : request.status;
    const source = requestSource(request);
    const detail = request.detail?.trim();
    if (!detail) {
      return (
        <div
          key={request.id}
          id={`hub-record-${request.id}`}
          className="flex items-center justify-between gap-2 rounded-lg border border-border/75 bg-(--panel-background) px-3 py-2 text-xs text-muted-foreground"
        >
          <div className="min-w-0">
            <span className="block truncate font-medium text-foreground">
              {request.title}
            </span>
            {source && (
              <span className="block truncate text-muted-foreground">
                {source}
              </span>
            )}
          </div>
          <span className="shrink-0">{statusLabel}</span>
        </div>
      );
    }
    return (
      <Collapsible
        key={request.id}
        id={`hub-record-${request.id}`}
        className="rounded-lg border border-border/75 bg-(--panel-background) text-xs text-muted-foreground"
      >
        <CollapsibleTrigger className="group/approval-row flex w-full items-center justify-between gap-2 rounded-lg px-3 py-2 text-left transition-colors hover:bg-control-hover focus-visible:bg-control-focus focus-visible:outline-none">
          <div className="flex min-w-0 items-center gap-1.5">
            <ChevronRight
              aria-hidden="true"
              className="size-3.5 shrink-0 transition-transform group-aria-expanded/approval-row:rotate-90 motion-reduce:transition-none"
            />
            <div className="min-w-0">
              <span className="block truncate font-medium text-foreground">
                {request.title}
              </span>
              {source && (
                <span className="block truncate text-muted-foreground">
                  {source}
                </span>
              )}
            </div>
          </div>
          <span className="shrink-0">{statusLabel}</span>
        </CollapsibleTrigger>
        <CollapsibleContent className="border-t border-border/60 px-3 py-2">
          <pre className="max-h-48 overflow-auto whitespace-pre-wrap break-all font-mono text-[11px] text-foreground/85">
            {detail}
          </pre>
        </CollapsibleContent>
      </Collapsible>
    );
  };
  const renderWork = () => {
    if (!shouldRenderWork) return null;
    let stepsNode: ReactNode = null;
    if (workParts.length) {
      stepsNode = workParts.map(renderPart);
    } else if (needsLazySteps) {
      stepsNode = fullSteps.error ? (
        <ErrorNotice
          error={fullSteps.error}
          retry={() => void fullSteps.refetch()}
        />
      ) : fullSteps.isPending ? (
        <Loading />
      ) : null;
    }
    if (!stepsNode && !hasResolvedApprovals) return null;
    return (
      <>
        {stepsNode}
        {hasResolvedApprovals && (
          <div className="flex flex-col gap-1.5">
            {resolvedApprovals!.map(renderResolvedApproval)}
          </div>
        )}
      </>
    );
  };
  const work = (
    <RunWork
      run={run}
      hasWork={hasWorkParts}
      onOpenChange={setWorkOpen}
    >
      {renderWork()}
    </RunWork>
  );
  const body = (parts.length > 0 || trailingThinking) && (
    <div className="message-body">
      {visibleParts.map(renderPart)}
      {trailingThinking && (
        <RunActivity
          items={[]}
          runStatus={activityStatus}
          live
          modelQueuePosition={run.modelQueuePosition}
          runningSubagents={runningSubagents}
          runningBackgroundCommands={repliedWithBackgroundCommands.length}
          backgroundCommand={repliedWithBackgroundCommands.at(-1)}
          onFinishWaiting={
            run.canFinishWaiting ? () => finishWaiting.mutate() : undefined
          }
          finishingWaiting={finishWaiting.isPending}
          thinking
        />
      )}
    </div>
  );
  return {
    body,
    work,
    hasWorkDetails: hasWorkParts || subagents.length > 0,
    subagents,
    runtimeName,
    unanchoredResolvedQuestions,
    unanchoredPendingRequests,
  };
}
