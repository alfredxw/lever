import { useMemo, useState, type ReactNode } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { useHost } from "@/api/hostContext";
import type { Agent, Item, Request, Run, Session } from "@/api/types.gen";
import { ErrorNotice, Loading } from "@/components/common";
import { useProviders } from "@/features/runtime/queries";
import { AnsweredQuestionCard } from "./AnsweredQuestionCard";
import { ChatResponse, type OpenChatFile } from "./ChatResponse";
import type { MessageActionHandlers } from "./MessageActions";
import { RequestCard } from "./RequestCard";
import { RunActivity } from "./RunActivity";
import { RunWork, subagentTitle } from "./RunWork";
import { isWorking } from "./RunStatus";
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

  const defaultWorkOpen = baseBreakdown.subagents.some(
    (item) =>
      item.status === "running" ||
      item.status === "waiting_user" ||
      pendingRequests.some(({ subagentId }) => subagentId === item.id),
  );
  const shouldRenderWork = workOpen || defaultWorkOpen;

  const runPath = `/runs/${encodeURIComponent(run.id)}`;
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
  const unanchoredPendingRequests = useMemo(
    () =>
      (inlinePendingRequests ?? []).filter(
        (request) => !anchoredQuestionIds.has(request.id),
      ),
    [inlinePendingRequests, anchoredQuestionIds],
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
    (item) => item.kind === "user" && item.status === "running",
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
  const streamingFinalText =
    lastItem?.kind === "text" &&
    lastItem.status === "running" &&
    Boolean(lastItem.text.trim());
  const trailingThinking =
    runActive &&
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
  const hasWorkParts = workParts.length > 0 || needsLazySteps;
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
      <div key={part.id}>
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
        {(part.status === "unknown" || part.status === "running") && (
          <p role="status" className="text-right text-xs text-muted-foreground">
            {t(
              part.status === "running"
                ? "queue.steering"
                : "queue.unconfirmed",
            )}
          </p>
        )}
      </div>
    ) : (
      <ChatResponse
        key={part.id}
        runId={run.id}
        text={part.text}
        citations={part.citations}
        fallbackItems={activeItems}
        running={isWorking(run.status) && part.status === "running"}
        session={session}
        agentRoots={agent?.profile.roots}
        onOpenFile={onOpenFile}
      />
    );
  const renderWork = () => {
    if (!shouldRenderWork) return null;
    if (workParts.length) return workParts.map(renderPart);
    if (!needsLazySteps) return null;
    if (fullSteps.error)
      return (
        <ErrorNotice
          error={fullSteps.error}
          retry={() => void fullSteps.refetch()}
        />
      );
    return fullSteps.isPending ? <Loading /> : null;
  };
  const work = (
    <RunWork
      run={run}
      subagents={subagents}
      requests={pendingRequests}
      runtime={runtimeName}
      previewEndpoint={previewEndpoint}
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
