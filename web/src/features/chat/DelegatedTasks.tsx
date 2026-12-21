import { Fragment, useState, type ReactNode } from "react";
import {
  ArrowUpRight,
  ChevronDown,
  ChevronRight,
  CircleUser,
  CircleX,
  GitBranch,
  LoaderCircle,
  Monitor,
  Sparkles,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { useHost } from "@/api/hostContext";
import type {
  Agent,
  Answer,
  DelegatedRun,
  DelegationReceipt,
  Request,
  RunLocation,
} from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import {
  classifyDelegatedRowState,
  filterVisibleDelegatedItems,
  summarizeDelegatedGroup,
  type ClearableDelegatedTopic,
  type DelegatedTopicMeta,
} from "./delegatedTasksModel";
import { RequestCard } from "./RequestCard";
import {
  RemoteDelegationDialog,
  type RemoteDelegationTarget,
} from "./RemoteDelegationDialog";
import "./delegatedTasks.css";

export type OpenRun = (
  run: RunLocation & { agentId: string },
  title: string,
  options?: { sideBySide?: boolean; sourceSessionId?: string },
) => void;

function statusLabel(
  t: ReturnType<typeof useTranslation>["t"],
  status: string,
) {
  return t(
    status === "running" ? "chat.topicStatus.running" : `status.${status}`,
    { defaultValue: status },
  );
}

export function DelegatedTasks({
  runs,
  renderTopic,
  getTopicMeta,
  onClearTopics,
  selectedSessionIds,
  approvals = [],
  requests = [],
  agents,
  sourceSessionId,
  onOpenRun,
}: {
  runs?: DelegatedRun[];
  renderTopic?: (run: DelegatedRun) => ReactNode;
  getTopicMeta?: (run: DelegatedRun) => DelegatedTopicMeta | undefined;
  onClearTopics?: (items: ClearableDelegatedTopic[]) => void;
  selectedSessionIds?: readonly string[];
  approvals?: Request[];
  requests?: Request[];
  agents: Agent[];
  sourceSessionId?: string;
  onOpenRun: OpenRun;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const [remoteTarget, setRemoteTarget] =
    useState<RemoteDelegationTarget | null>(null);
  const [hideCleared, setHideCleared] = useState(false);

  const cards = (runs ?? [])
    .map((run) => {
      const topic = renderTopic?.(run);
      const isRemote = Boolean(run.deviceId);
      const childRequests = isRemote
        ? (run.remoteRequests ?? [])
        : requests.filter((request) => request.runId === run.runId);
      const meta = getTopicMeta?.(run);
      return {
        run,
        topic,
        isRemote,
        childRequests,
        meta,
        cleared: Boolean(meta?.cleared),
      };
    })
    .filter(({ topic }) => topic !== false);

  if (!cards.length && !approvals.length) return null;

  const heading =
    runs?.every((r) => r.subagent) && !approvals.length
      ? t("chat.subagentCount", { count: runs.length })
      : t("chat.delegatedTasks");

  const isMulti = cards.length > 1;
  const groupSummary = summarizeDelegatedGroup(
    cards.map(({ run, childRequests, meta }) => ({
      status: run.status,
      hasPendingRequest: childRequests.length > 0,
      meta,
    })),
  );
  const summaryParts = [
    groupSummary.running > 0 &&
      t("chat.delegatedGroup.runningCount", { count: groupSummary.running }),
    groupSummary.waiting > 0 &&
      t("chat.delegatedGroup.waitingCount", { count: groupSummary.waiting }),
    groupSummary.failed > 0 &&
      t("chat.delegatedGroup.failedCount", { count: groupSummary.failed }),
  ].filter(Boolean) as string[];

  const visibleCards = filterVisibleDelegatedItems(cards, hideCleared);

  const renderPeerRow = ({
    run,
    isRemote,
    childRequests,
  }: (typeof cards)[number]) => {
    const agent =
      isRemote || run.subagent
        ? undefined
        : agents.find((item) => item.id === run.agentId);
    const agentName = run.subagent
      ? t("chat.subagent")
      : (agent?.name ?? run.agentName ?? t("chat.delegationAgent"));
    const turns = Math.max(run.turn ?? 1, run.turns ?? 1);
    const key =
      run.remoteRowId || run.runId || `${run.delegationId}:${turns}`;
    const rowState = classifyDelegatedRowState({
      status: run.status,
      hasPendingRequest: childRequests.length > 0,
    });
    const selected = Boolean(
      !isRemote &&
        run.sessionId &&
        selectedSessionIds?.includes(run.sessionId),
    );

    const openPeer = () => {
      if (isRemote) {
        setRemoteTarget({
          remoteRowId: run.remoteRowId,
          hubId: run.hubId ?? "",
          spaceId: run.spaceId ?? "",
          deviceId: run.deviceId ?? "",
          deviceName: run.deviceName || run.deviceId || "",
          agentName,
          chatId: run.chatId,
          sessionId: run.sessionId,
          title: run.title,
          status: run.status,
        });
        return;
      }
      onOpenRun(run, run.title, {
        sideBySide: true,
        sourceSessionId,
      });
    };

    const stateCue = (() => {
      switch (rowState) {
        case "running":
          return (
            <span className="delegated-row-cue" data-cue="running">
              <LoaderCircle
                className="size-3 animate-spin motion-reduce:animate-none"
                aria-hidden="true"
              />
              <span>{statusLabel(t, run.status)}</span>
            </span>
          );
        case "waiting":
          return (
            <span className="delegated-row-cue" data-cue="waiting">
              <span
                className="delegated-row-dot"
                data-dot="waiting"
                aria-hidden="true"
              />
              <span>{t("chat.topicStatus.waiting")}</span>
            </span>
          );
        case "failed":
          return (
            <span className="delegated-row-cue" data-cue="failed">
              <CircleX className="size-3" aria-hidden="true" />
              <span>{t("chat.topicStatus.failed")}</span>
            </span>
          );
        case "queued":
        case "paused":
        case "interrupted":
          return (
            <span className="delegated-row-cue">
              <span>{statusLabel(t, run.status)}</span>
            </span>
          );
        default:
          return null;
      }
    })();

    const contextParts: ReactNode[] = [];
    if (isRemote) {
      contextParts.push(
        <span key="device" className="delegated-row-context-item">
          <Monitor className="size-3 shrink-0" aria-hidden="true" />
          <span className="max-w-32 truncate">
            {run.deviceName || run.deviceId}
          </span>
        </span>,
      );
    }
    contextParts.push(
      <span key="agent" className="max-w-32 truncate">
        {agentName}
      </span>,
    );
    if (turns > 1) {
      contextParts.push(
        <span key="turns" className="tabular-nums">
          {t("chat.delegationRound", {
            turn: run.turn ?? 1,
            turns,
          })}
        </span>,
      );
    }
    if (run.workingCopyName) {
      contextParts.push(
        <span key="branch" className="delegated-row-context-item">
          <GitBranch className="size-3 shrink-0" aria-hidden="true" />
          <span className="max-w-40 truncate">{run.workingCopyName}</span>
        </span>,
      );
    }
    if (run.model) {
      contextParts.push(
        <span key="model" className="max-w-36 truncate">
          {run.model}
        </span>,
      );
    }

    return (
      <div
        key={key}
        className="delegated-row"
        data-session-id={run.sessionId || undefined}
        data-status={run.status}
        data-state={rowState}
        data-selected={selected || undefined}
      >
        <div className="delegated-row-top">
          <span className="delegated-row-avatar">
            {agent ? (
              <AgentAvatar agent={agent} size="sm" />
            ) : isRemote ? (
              <span className="delegated-row-remote-avatar" aria-hidden="true">
                <Monitor className="size-3.5" />
              </span>
            ) : (
              <span className="delegated-row-remote-avatar" aria-hidden="true">
                <CircleUser className="size-3.5" />
              </span>
            )}
          </span>
          <div className="delegated-row-title-wrap">
            <button
              type="button"
              className="delegated-row-trigger"
              aria-current={selected ? "true" : undefined}
              onClick={openPeer}
            >
              {run.title}
            </button>
            {stateCue}
          </div>
          <div className="delegated-row-aside">
            <span className="delegated-row-chevron" aria-hidden="true">
              <ChevronRight className="size-3.5" />
            </span>
          </div>
        </div>

        {(run.summary || contextParts.length > 0) && (
          <div className="delegated-row-body">
            {run.summary && (
              <p
                className={cn(
                  "delegated-row-summary line-clamp-2",
                  rowState === "failed" && "is-error",
                )}
              >
                {run.summary}
              </p>
            )}
            {contextParts.length > 0 && (
              <div className="delegated-row-context">
                {contextParts.map((part, idx) => (
                  <span
                    key={idx}
                    className="inline-flex min-w-0 items-center gap-1.5"
                  >
                    {idx > 0 && (
                      <span className="delegated-row-sep" aria-hidden="true">
                        ·
                      </span>
                    )}
                    {part}
                  </span>
                ))}
              </div>
            )}
          </div>
        )}

        {childRequests.length > 0 && (
          <div className="delegated-row-requests">
            {childRequests.map((request) => (
              <RequestCard
                key={request.id}
                request={request}
                source={
                  isRemote
                    ? t("chat.requestFromRemoteCollaborator", {
                        device: run.deviceName || run.deviceId,
                        agent: agentName,
                      })
                    : t("chat.requestFromCollaborator", {
                        agent: agentName,
                      })
                }
                onSubmit={
                  isRemote && run.remoteRowId
                    ? (value: Answer | "allow-run") =>
                        host.api(
                          `/delegations/remote/${run.remoteRowId}/answer`,
                          value === "allow-run"
                            ? { requestId: request.id, allowRun: true }
                            : { requestId: request.id, answer: value },
                        )
                    : undefined
                }
              />
            ))}
          </div>
        )}
      </div>
    );
  };

  return (
    <div className="delegated-group" role="group" aria-label={heading}>
      {cards.length > 0 && !isMulti && (
        <span className="delegated-group-label">{heading}</span>
      )}
      {cards.length > 0 && (
        <div className="delegated-group-shell">
          {isMulti && (
            <div
              className={cn(
                "delegated-group-header",
                visibleCards.length === 0 && "is-empty-body",
              )}
            >
              <div className="delegated-group-head-left">
                <span className="delegated-group-title tabular-nums">
                  {heading} · {groupSummary.total}
                </span>
                {summaryParts.length > 0 && (
                  <>
                    <span className="delegated-row-sep" aria-hidden="true">
                      ·
                    </span>
                    <span className="delegated-group-summary tabular-nums">
                      {summaryParts.join(" · ")}
                    </span>
                  </>
                )}
              </div>
              {(groupSummary.cleared > 0 ||
                (groupSummary.clearable.length > 0 && onClearTopics)) && (
                <div className="delegated-group-head-actions">
                  {groupSummary.cleared > 0 && (
                    <button
                      type="button"
                      className="delegated-group-action tabular-nums"
                      onClick={() => setHideCleared((prev) => !prev)}
                    >
                      {t(
                        hideCleared
                          ? "chat.delegatedGroup.showCleared"
                          : "chat.delegatedGroup.hideCleared",
                        { count: groupSummary.cleared },
                      )}
                    </button>
                  )}
                  {groupSummary.clearable.length > 0 && onClearTopics && (
                    <button
                      type="button"
                      className="delegated-group-action"
                      onClick={() => onClearTopics(groupSummary.clearable)}
                    >
                      {t("chat.delegatedGroup.clearFinished")}
                    </button>
                  )}
                </div>
              )}
            </div>
          )}
          {visibleCards.length > 0 && (
            <div className="delegated-group-list">
              {visibleCards.map((item) =>
                item.topic ? (
                  <Fragment
                    key={
                      item.run.sessionId ||
                      item.run.runId ||
                      item.run.delegationId
                    }
                  >
                    {item.topic}
                  </Fragment>
                ) : (
                  renderPeerRow(item)
                ),
              )}
            </div>
          )}
        </div>
      )}
      {approvals.length > 0 && (
        <div className="delegated-approvals-stack">
          {approvals.map((request) => (
            <RequestCard
              key={request.id}
              request={request}
              title={t("chat.approveDelegation", {
                agent:
                  agents.find(({ id }) => id === request.delegationAgentId)
                    ?.name ?? t("chat.delegationAgent"),
              })}
            />
          ))}
        </div>
      )}
      <RemoteDelegationDialog
        target={remoteTarget}
        onOpenChange={(open) => {
          if (!open) setRemoteTarget(null);
        }}
      />
    </div>
  );
}

export function DelegationReceiptsBanner({
  receipts,
  agents,
  sourceSessionId,
  onOpenRun,
}: {
  receipts: DelegationReceipt[];
  agents: Agent[];
  sourceSessionId?: string;
  onOpenRun: OpenRun;
}) {
  const { t } = useTranslation();
  const [remoteTarget, setRemoteTarget] =
    useState<RemoteDelegationTarget | null>(null);
  const [expanded, setExpanded] = useState(receipts.length <= 2);
  const grouped = receipts.length > 1;
  const failedCount = receipts.filter((r) => r.status === "failed").length;
  return (
    <div
      className="flex min-w-0 flex-col gap-1.5"
      role="group"
      aria-label={t("chat.delegationReceiptGroup")}
    >
      {grouped && (
        <button
          type="button"
          className="flex items-center gap-1.5 self-start rounded-md px-1.5 py-1 text-xs text-muted-foreground transition-colors hover:bg-accent/50 hover:text-foreground focus-visible:bg-accent/60 focus-visible:text-foreground focus-visible:outline-none"
          aria-expanded={expanded}
          onClick={() => setExpanded((prev) => !prev)}
        >
          {expanded ? (
            <ChevronDown className="size-3.5 shrink-0" aria-hidden />
          ) : (
            <ChevronRight className="size-3.5 shrink-0" aria-hidden />
          )}
          <span className="font-medium text-foreground tabular-nums">
            {t(receipts.every((r) => r.subagentModel) ? "chat.subagentCount" : "chat.delegationReceiptSummary", { count: receipts.length })}
          </span>
          {failedCount > 0 && (
            <span className="text-destructive tabular-nums">
              · {t("chat.delegationReceiptFailed", { count: failedCount })}
            </span>
          )}
          {!expanded && (
            <span className="truncate text-muted-foreground">
              ·{" "}
              {receipts
                .map((r) => {
                  if (r.subagentModel) return r.subagentModel;
                  const local = !r.deviceId
                    ? agents.find((a) => a.id === r.agentId)
                    : undefined;
                  return local?.name ?? r.agentName ?? t("chat.delegationAgent");
                })
                .join(", ")}
            </span>
          )}
        </button>
      )}
      {(!grouped || expanded) &&
        receipts.map((receipt) => {
        const isRemote = Boolean(receipt.deviceId);
        const agent = isRemote || receipt.subagentModel
          ? undefined
          : agents.find((item) => item.id === receipt.agentId);
        const name =
          receipt.subagentModel ?? agent?.name ?? receipt.agentName ?? t("chat.delegationAgent");
        const title = receipt.title || name;
        return (
          <Button
            key={`${receipt.delegationId}:${receipt.runId || receipt.turn || 0}`}
            type="button"
            variant="outline"
            className="h-auto min-h-12 w-full items-start justify-start gap-2.5 border-dashed bg-muted/30 px-3 py-2 text-left whitespace-normal"
            onClick={() => {
              if (isRemote) {
                setRemoteTarget({
                  hubId: receipt.hubId ?? "",
                  spaceId: receipt.spaceId ?? "",
                  deviceId: receipt.deviceId ?? "",
                  deviceName: receipt.deviceName || receipt.deviceId || "",
                  agentName: name,
                  chatId: receipt.chatId,
                  sessionId: receipt.sessionId,
                  title,
                  status: receipt.status,
                });
                return;
              }
              onOpenRun(
                {
                  runId: receipt.runId,
                  sessionId: receipt.sessionId,
                  chatId: receipt.chatId,
                  agentId: receipt.agentId,
                  topic: receipt.topic,
                },
                title,
                { sideBySide: true, sourceSessionId },
              );
            }}
          >
            <span className="mt-0.5 shrink-0">
              {agent ? (
                <AgentAvatar agent={agent} size="sm" />
              ) : isRemote ? (
                <Monitor
                  className="size-4 text-muted-foreground"
                  aria-hidden
                />
              ) : (
                <Sparkles
                  className="size-4 text-muted-foreground"
                  aria-hidden
                />
              )}
            </span>
            <span className="grid min-w-0 flex-1 gap-0.5">
              <span className="flex flex-wrap items-center gap-x-1.5 gap-y-0.5 text-xs">
                {isRemote && (
                  <>
                    <span className="rounded bg-muted px-1.5 py-0.5 text-[11px] font-medium text-foreground">
                      {receipt.deviceName || receipt.deviceId}
                    </span>
                    <span aria-hidden className="text-muted-foreground">
                      ·
                    </span>
                  </>
                )}
                <span className="font-medium text-foreground">{name}</span>
                <span className="text-muted-foreground">
                  {t("chat.delegationReceiptLabel")}
                </span>
                <span aria-hidden className="text-muted-foreground">
                  ·
                </span>
                <span
                  data-status={receipt.status}
                  className="text-muted-foreground data-[status=failed]:text-destructive"
                >
                  {statusLabel(t, receipt.status)}
                </span>
                {(receipt.turn ?? 0) > 1 && (
                  <>
                    <span aria-hidden className="text-muted-foreground">
                      ·
                    </span>
                    <span className="tabular-nums text-muted-foreground">
                      {t("chat.delegationTurnNumber", { turn: receipt.turn })}
                    </span>
                  </>
                )}
              </span>
              {(receipt.summary || receipt.error) && (
                <span className="line-clamp-2 text-xs font-normal text-muted-foreground wrap-break-word">
                  {receipt.summary || receipt.error}
                </span>
              )}
            </span>
            <span className="mt-0.5 flex shrink-0 items-center gap-1 whitespace-nowrap text-xs font-normal text-muted-foreground">
              {t(
                isRemote
                  ? "chat.openRemoteDelegation"
                  : "chat.openDelegation",
              )}
              <ArrowUpRight className="size-3.5" aria-hidden />
            </span>
          </Button>
        );
      })}
      <RemoteDelegationDialog
        target={remoteTarget}
        onOpenChange={(open) => {
          if (!open) setRemoteTarget(null);
        }}
      />
    </div>
  );
}
