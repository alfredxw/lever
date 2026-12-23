import { memo, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useMutation } from "@tanstack/react-query";
import {
  ArrowUpRight,
  CircleAlert,
  CircleUser,
  MessagesCircle,
} from "lucide-react";
import { active } from "@/api/client";
import { useHost } from "@/api/hostContext";
import type {
  Agent,
  DelegatedRun,
  Request,
  Run,
  Session,
  TimelineEntry,
} from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Alert,
  AlertAction,
  AlertDescription,
  AlertTitle,
} from "@/components/ui/alert";
import {
  Message,
  MessageContent,
  MessageHeader,
} from "@/components/ui/message";
import { Field, FieldLabel } from "@/components/ui/field";
import {
  MessageScrollerItem,
  useMessageScroller,
} from "@/components/ui/message-scroller";
import { ErrorNotice } from "@/components/common";
import { RuntimeIcon } from "@/components/RuntimeIcon";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import { AnsweredQuestionCard } from "./AnsweredQuestionCard";
import { RequestCard } from "./RequestCard";
import { AutoRetryNotice } from "./AutoRetryNotice";
import { PortChips } from "./PortChips";
import { useRunResponse } from "./useRunResponse";
import { canRecoverRun, RunRecoveryButton } from "./RunRecoveryButton";
import { isWorking, RunStatus } from "./RunStatus";
import { MessageActions, type MessageActionHandlers } from "./MessageActions";
import { subagentTitle } from "./RunWork";
import { SubagentList } from "./SubagentList";
import { splitDelegatedRuns } from "./subagentModel";
import { formatChannelOrigin } from "./conversationTitle";
import {
  DelegatedTasks,
  DelegationReceiptsBanner,
  type OpenRun,
} from "./DelegatedTasks";
import type {
  ClearableDelegatedTopic,
  DelegatedTopicMeta,
} from "./delegatedTasksModel";
import { WaitingDependencies } from "./WaitingDependencies";
import { TurnChanges } from "@/features/diff/TurnChanges";
import { inlineNotificationText } from "./runNotificationsModel";
import { RunNotifications } from "./RunNotifications";
import { UserMessage } from "./UserMessage";
import type { OpenChatFile } from "./ChatResponse";
import { stripCitationMarkers } from "./chatCitations";

export function canEditSentMessage(run: Run) {
  return (
    !run.channel &&
    !run.superseded &&
    !run.comparisonId &&
    !run.delegationReceipts?.length &&
    ["completed", "failed", "interrupted", "paused"].includes(run.status)
  );
}

export type RunContentProps = {
  run: Run;
  agent: Agent;
  agents: Agent[];
  delegatedRuns?: DelegatedRun[];
  renderDelegatedTopic?: (run: DelegatedRun) => ReactNode;
  getDelegatedTopicMeta?: (run: DelegatedRun) => DelegatedTopicMeta | undefined;
  onClearDelegatedTopics?: (items: ClearableDelegatedTopic[]) => void;
  openTopicIds?: readonly string[];
  onOpenRun: OpenRun;
  onOpenAgent: (id: string) => void;
  session: Session;
  onOpenFile: OpenChatFile;
  requests: Request[];
  allRequests?: Request[];
  resolvedQuestions?: Request[];
  resolvedApprovals?: Request[];
  dockedRequestIds?: ReadonlySet<string>;
  sessionBusy: boolean;
  showRuntimeHandoff?: boolean;
  hideUserMessage?: boolean;
  hideAgentHeader?: boolean;
  hideTurnChanges?: boolean;
  showChangeActions?: boolean;
  canRecover?: boolean;
  afterUserMessage?: ReactNode;
  wrapBody?: (body: ReactNode) => ReactNode;
  onRetried?: () => void;
  onEdit?: (run: Run) => void;
  onFork?: (sessionId: string, runId: string) => void;
  forkingRunId?: string;
  sourceTopicId?: string;
  onOpenSourceTopic?: (
    entry: Pick<TimelineEntry, "runId" | "sourceTopicId">,
  ) => void;
  openingSourceTopic?: boolean;
} & MessageActionHandlers;

export const RunContent = memo(function RunContent(props: RunContentProps) {
  const { run } = props;
  return (
    <MessageScrollerItem
      className="run-content outline-none focus-visible:bg-accent/40"
      tabIndex={-1}
      data-run-id={run.id}
      data-session-id={props.sourceTopicId}
      data-status={run.status}
    >
      <RunMessages {...props} />
    </MessageScrollerItem>
  );
});

export function RunMessages({
  run,
  agent,
  agents,
  delegatedRuns,
  renderDelegatedTopic,
  getDelegatedTopicMeta,
  onClearDelegatedTopics,
  openTopicIds,
  onOpenRun,
  onOpenAgent,
  session,
  onOpenFile,
  requests,
  allRequests,
  resolvedQuestions,
  resolvedApprovals,
  dockedRequestIds,
  sessionBusy,
  showRuntimeHandoff = true,
  hideUserMessage = false,
  hideAgentHeader = false,
  hideTurnChanges = false,
  showChangeActions = false,
  canRecover = true,
  afterUserMessage,
  wrapBody,
  onRetried,
  onQuote,
  onForward,
  onEdit,
  onFork,
  forkingRunId,
  sourceTopicId,
  onOpenSourceTopic,
  openingSourceTopic,
}: RunContentProps) {
  const { t } = useTranslation();
  const host = useHost();
  const scroller = useMessageScroller();
  const resolve = useMutation({
    mutationFn: () =>
      host.api(`/runs/${run.id}/resolve`, { confirmedStopped: true }),
    onSuccess: () => {
      void host.client.invalidateQueries({ queryKey: ["chat", run.chatId] });
      void host.client.invalidateQueries({
        queryKey: ["agent-topics", run.agentId],
      });
      void host.client.invalidateQueries({
        queryKey: ["session", run.sessionId],
      });
      void host.client.invalidateQueries({ queryKey: ["overview"] });
    },
  });
  const [confirmStopped, setConfirmStopped] = useState(false);
  const recovery = canRecover &&
    !agent.archived &&
    !run.channel &&
    !run.superseded &&
    canRecoverRun(run.status) && (
      <RunRecoveryButton
        run={run}
        session={session}
        disabled={sessionBusy}
        onRetried={() => {
          onRetried?.();
          requestAnimationFrame(() => scroller.current?.scrollToEnd());
        }}
      />
    );
  const [confirmUnknownRetry, setConfirmUnknownRetry] = useState(false);
  const retryReply = useMutation<unknown, Error, boolean>({
    mutationFn: (confirmUnknown) =>
      host.api(
        `/runs/${run.id}/channel-reply/retry`,
        confirmUnknown ? { confirmUnknown: true } : {},
      ),
    onSuccess: () => {
      setConfirmUnknownRetry(false);
      void host.client.invalidateQueries({ queryKey: ["chat", run.chatId] });
      void host.client.invalidateQueries({
        queryKey: ["session", run.sessionId],
      });
    },
  });
  const output = run.items
    .filter((item) => item.kind === "text")
    .map((item) => stripCitationMarkers(item.text))
    .join("\n\n");
  const pendingRequests = requests.filter(
    (request) => request.runId === run.id,
  );
  const delegateApprovals = pendingRequests.filter(
    (request) => request.delegationAgentId,
  );
  const inlinePendingRequests = pendingRequests.filter(
    (request) =>
      !request.delegationAgentId && !dockedRequestIds?.has(request.id),
  );
  const topicLabel = t("chat.openSourceTopic");
  const topicAction =
    sourceTopicId && onOpenSourceTopic ? (
      <Button
        type="button"
        variant="ghost"
        size="xs"
        aria-label={topicLabel}
        title={topicLabel}
        disabled={openingSourceTopic}
        onClick={() => onOpenSourceTopic({ runId: run.id, sourceTopicId })}
      >
        <MessagesCircle data-icon="inline-start" />
        {topicLabel}
      </Button>
    ) : undefined;
  const createTopicAction = undefined;
  const {
    body,
    work,
    subagents,
    runtimeName,
    unanchoredResolvedQuestions,
    unanchoredPendingRequests,
  } = useRunResponse({
    run,
    session,
    agent,
    requests: pendingRequests,
    resolvedQuestions,
    inlinePendingRequests,
    onOpenFile,
    onQuote,
    onForward,
    userLeadingAction: createTopicAction,
  });
  const { managedSubagents, peerDelegations } = splitDelegatedRuns(delegatedRuns);
  const createdTopics = run.createdTopics?.filter(
    (topic) =>
      !delegatedRuns?.some((child) => child.sessionId === topic.sessionId),
  );
  const hasSubagents = subagents.length > 0 || managedSubagents.length > 0;
  const subagentSection = hasSubagents ? (
    <SubagentList
      run={run}
      nativeItems={subagents}
      managedRuns={managedSubagents}
      requests={inlinePendingRequests}
      allRequests={allRequests ?? requests}
    />
  ) : null;
  const subagentsBeforeBody =
    hasSubagents && !isWorking(run.status) && run.status !== "waiting_user";
  const hasPeerCollaboration = !!(
    peerDelegations.length || delegateApprovals.length
  );
  return (
    <>
      {!hideUserMessage && (
        <>
          {run.delegationReceipts?.length ? (
            <DelegationReceiptsBanner
              receipts={run.delegationReceipts}
              agents={agents}
              sourceSessionId={
                session.kind === "topic" ? session.id : undefined
              }
              onOpenRun={onOpenRun}
            />
          ) : (
            <>
              {run.channel && (
                <p className="text-right text-xs text-muted-foreground">
                  {formatChannelOrigin(session.channel, t) ||
                    t("channels.fromChannel")}
                </p>
              )}
              <UserMessage
                sessionId={run.sessionId}
                message={run}
                archived={agent.archived}
                onQuote={onQuote}
                onForward={onForward}
                leadingAction={createTopicAction}
                onEdit={
                  onEdit &&
                  !agent.archived &&
                  !sessionBusy &&
                  canEditSentMessage(run)
                    ? () => onEdit(run)
                    : undefined
                }
              />
            </>
          )}
          {afterUserMessage}
        </>
      )}
      {run.handoff && showRuntimeHandoff && (
        <div className="runtime-handoff">
          <RuntimeIcon provider={run.selection.provider} size={14} />
          {t("models.handoff", {
            runtime: runtimeName,
          })}
        </div>
      )}
      <Message
        className="agent-message"
        aria-label={agent.name}
        data-clip-host={host.id}
        data-clip-session={session.id}
        data-clip-run={run.id}
        data-clip-role="assistant"
      >
        <MessageContent className="gap-4">
          {!hideAgentHeader && (
            <MessageHeader className="agent-author gap-2 px-0">
              <AgentAvatar agent={agent} size="sm" />
              <span className="truncate">{agent.name}</span>
            </MessageHeader>
          )}
          {!hasPeerCollaboration && work}
          {subagentsBeforeBody && subagentSection}
          {unanchoredResolvedQuestions.map((request) => {
            const title =
              request.subagentId &&
              subagentTitle(
                subagents.find((item) => item.id === request.subagentId),
              );
            return (
              <AnsweredQuestionCard
                key={request.id}
                request={request}
                source={
                  request.subagentId
                    ? title
                      ? t("chat.requestFromNamedSubagent", { title })
                      : t("chat.requestFromSubagent")
                    : undefined
                }
              />
            );
          })}
          {wrapBody ? wrapBody(body) : body}
          {!subagentsBeforeBody && subagentSection}
          <RunNotifications
            notifications={run.notifications}
            runId={run.id}
            chatId={run.chatId}
            sessionId={session.id}
            disabled={run.superseded || agent.archived}
          />
          {run.createdAgents?.map(({ agentId, name }) => {
            const created = agents.find((agent) => agent.id === agentId);
            return (
              <Button
                key={agentId}
                type="button"
                variant="outline"
                className="h-auto min-h-11 w-full justify-start gap-2 bg-(--panel-background) px-3 py-2 text-left whitespace-normal"
                onClick={() => onOpenAgent(agentId)}
              >
                {created ? (
                  <AgentAvatar agent={created} size="sm" />
                ) : (
                  <CircleUser
                    className="size-5 text-muted-foreground"
                    aria-hidden
                  />
                )}
                <span className="min-w-0 flex-1 wrap-break-word">
                  {t("chat.agentCreated", { name })}
                </span>
                <span className="flex shrink-0 items-center gap-1 whitespace-nowrap text-xs text-muted-foreground">
                  {t("chat.openCreatedAgent")}
                  <ArrowUpRight className="size-3.5" aria-hidden />
                </span>
              </Button>
            );
          })}
          {createdTopics?.map(({ sessionId, chatId, title }) => (
            <Button
              key={sessionId}
              type="button"
              variant="outline"
              className="h-auto min-h-11 w-full justify-start gap-2 bg-(--panel-background) px-3 py-2 text-left whitespace-normal"
              onClick={() =>
                onOpenRun(
                  {
                    chatId,
                    sessionId,
                    runId: "",
                    agentId: agent.id,
                    topic: true,
                  },
                  title,
                  {
                    sourceSessionId:
                      session.kind === "topic" ? session.id : undefined,
                  },
                )
              }
            >
              <MessagesCircle
                className="size-4 shrink-0 text-muted-foreground"
                aria-hidden
              />
              <span className="min-w-0 flex-1 wrap-break-word">
                {t("chat.createdTopic", { title })}
              </span>
              <span className="flex shrink-0 items-center gap-1 whitespace-nowrap text-xs text-muted-foreground">
                {t("chat.openCreatedTopic")}
                <ArrowUpRight className="size-3.5" aria-hidden />
              </span>
            </Button>
          ))}
          <DelegatedTasks
            runs={peerDelegations}
            renderTopic={renderDelegatedTopic}
            getTopicMeta={getDelegatedTopicMeta}
            onClearTopics={onClearDelegatedTopics}
            selectedSessionIds={openTopicIds}
            approvals={delegateApprovals}
            requests={allRequests ?? requests}
            agents={agents}
            sourceSessionId={session.kind === "topic" ? session.id : undefined}
            onOpenRun={onOpenRun}
          />
          {hasPeerCollaboration && work}
          {resolvedApprovals?.map((request) => (
            <div
              key={request.id}
              id={`hub-record-${request.id}`}
              className="flex items-center justify-between gap-2 rounded-lg border border-border/75 bg-(--panel-background) px-3 py-2 text-xs text-muted-foreground"
            >
              <span className="min-w-0 truncate font-medium text-foreground">
                {request.title}
              </span>
              <span className="shrink-0">
                {request.status === "answered"
                  ? request.answer?.allow
                    ? "已允许"
                    : "已拒绝"
                  : request.status === "cancelled"
                    ? "已取消"
                    : request.status}
              </span>
            </div>
          ))}
          {unanchoredPendingRequests.map((request) => {
            const title =
              request.subagentId &&
              subagentTitle(
                subagents.find((item) => item.id === request.subagentId),
              );
            return (
              <RequestCard
                key={request.id}
                request={request}
                source={
                  request.subagentId
                    ? title
                      ? t("chat.requestFromNamedSubagent", { title })
                      : t("chat.requestFromSubagent")
                    : undefined
                }
              />
            );
          })}
          {run.error && run.status !== "unknown" && (
            <Alert
              variant={
                run.status === "interrupted" || run.status === "paused"
                  ? "default"
                  : "destructive"
              }
            >
              <CircleAlert />
              <AlertTitle>
                {t(`status.${run.status}`, { defaultValue: run.status })}
              </AlertTitle>
              <AlertDescription className="whitespace-pre-wrap break-words">
                {formatGuardrailError(t, run) ?? run.error}
                <AutoRetryNotice
                  run={run}
                  canSwitchAccount={Boolean(
                    canRecover &&
                      !agent.archived &&
                      !run.channel &&
                      !run.superseded &&
                      !sessionBusy,
                  )}
                  onSwitched={() => {
                    onRetried?.();
                    requestAnimationFrame(() =>
                      scroller.current?.scrollToEnd(),
                    );
                  }}
                />
              </AlertDescription>
              {recovery && <AlertAction>{recovery}</AlertAction>}
            </Alert>
          )}
          {run.status === "unknown" && (
            <Alert>
              <CircleAlert />
              <AlertTitle>{t("status.unknown")}</AlertTitle>
              <AlertDescription className="flex flex-col gap-3">
                {run.error && (
                  <div className="whitespace-pre-wrap break-words">
                    {run.error}
                  </div>
                )}
                <Field orientation="horizontal">
                  <Checkbox
                    id={`stopped-${run.id}`}
                    checked={confirmStopped}
                    onCheckedChange={(value) =>
                      setConfirmStopped(value === true)
                    }
                  />
                  <FieldLabel htmlFor={`stopped-${run.id}`}>
                    {t("chat.confirmStopped")}
                  </FieldLabel>
                </Field>
                <Button
                  variant="outline"
                  size="sm"
                  className="self-start"
                  disabled={!confirmStopped || resolve.isPending}
                  onClick={() => resolve.mutate()}
                >
                  {t("chat.markStopped")}
                </Button>
                {resolve.error && <ErrorNotice error={resolve.error} />}
              </AlertDescription>
            </Alert>
          )}
          {run.status === "queued" && run.waitingOn?.length ? (
            <WaitingDependencies
              run={run}
              disabled={agent.archived}
              onEdit={!agent.archived ? onEdit : undefined}
              onOpenRun={onOpenRun}
            />
          ) : null}
          {!run.error &&
            run.status !== "unknown" &&
            run.status !== "completed" &&
            !(run.status === "queued" && run.waitingOn?.length) &&
            !isWorking(run.status) && (
              <div className="flex flex-wrap items-center gap-2">
                <RunStatus status={run.status} />
                {recovery}
              </div>
            )}
          {run.channel &&
            (run.channel.status !== "pending" || !active(run.status)) && (
              <div
                className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground"
                role="status"
              >
                {t(`channels.reply.${run.channel.status}`)}
                {run.channel.status === "failed" && (
                  <Button
                    variant="ghost"
                    size="sm"
                    disabled={retryReply.isPending}
                    onClick={() => retryReply.mutate(false)}
                  >
                    {t("channels.retryReply")}
                  </Button>
                )}
                {run.channel.status === "unknown" &&
                  (confirmUnknownRetry ? (
                    <span className="inline-flex items-center gap-1.5">
                      <span>{t("channels.retryUnknownPrompt")}</span>
                      <Button
                        variant="outline"
                        size="xs"
                        disabled={retryReply.isPending}
                        onClick={() => retryReply.mutate(true)}
                      >
                        {t("channels.retryUnknownConfirm")}
                      </Button>
                      <Button
                        variant="ghost"
                        size="xs"
                        disabled={retryReply.isPending}
                        onClick={() => setConfirmUnknownRetry(false)}
                      >
                        {t("common.cancel")}
                      </Button>
                    </span>
                  ) : (
                    <Button
                      variant="ghost"
                      size="sm"
                      disabled={retryReply.isPending}
                      onClick={() => setConfirmUnknownRetry(true)}
                    >
                      {t("channels.retryUnknown")}
                    </Button>
                  ))}
              </div>
            )}
          {retryReply.error && <ErrorNotice error={retryReply.error} />}
          <PortChips text={output} agentId={agent.id} />
          {!hideTurnChanges && (
            <TurnChanges
              run={run}
              scopedActions={agent.profile.changeActions}
              showActions={showChangeActions && !agent.archived}
              multiRoot={agent.profile.roots.length > 1}
            />
          )}
          <MessageActions
            sessionId={session.id}
            message={{
              runId: run.id,
              role: "assistant",
              author: agent.name,
              text: [output, inlineNotificationText(run.notifications)]
                .filter(Boolean)
                .join("\n\n"),
            }}
            timestamp={run.finishedAt}
            disabled={agent.archived}
            onQuote={onQuote}
            onForward={onForward}
            onFork={onFork ? () => onFork(session.id, run.id) : undefined}
            forking={forkingRunId === run.id}
            leadingAction={topicAction}
            leadingActionPersistent={!!sourceTopicId}
          />
        </MessageContent>
      </Message>
    </>
  );
}

function formatGuardrailError(
  t: ReturnType<typeof useTranslation>["t"],
  run: Pick<Run, "status" | "guardrail">,
): string | null {
  const g = run.guardrail;
  if (!g) return null;
  if (g.kind === "stall") return t("chat.guardrailStall");
  if (g.kind !== "loop") return null;
  const paused = run.status === "paused";
  const tool = g.tool || "tool";
  const count = g.count ?? 0;
  const period = g.period ?? 1;
  if (period > 1) {
    const key = paused
      ? g.failed
        ? "chat.guardrailLoopPausedCycleError"
        : "chat.guardrailLoopPausedCycleRepeat"
      : g.failed
        ? "chat.guardrailLoopStoppedCycleError"
        : "chat.guardrailLoopStoppedCycleRepeat";
    return t(key, { count, period });
  }
  const key = paused
    ? g.failed
      ? "chat.guardrailLoopPausedError"
      : "chat.guardrailLoopPausedRepeat"
    : g.failed
      ? "chat.guardrailLoopStoppedError"
      : "chat.guardrailLoopStoppedRepeat";
  return t(key, { tool, count });
}
