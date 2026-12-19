import { useState, type ReactNode } from "react";
import {
  ArrowUpRight,
  ChevronDown,
  ChevronRight,
  CircleUser,
  GitBranch,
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
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import { RequestCard } from "./RequestCard";
import {
  RemoteDelegationDialog,
  type RemoteDelegationTarget,
} from "./RemoteDelegationDialog";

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
    status === "running" ? "tasks.status.running" : `status.${status}`,
    { defaultValue: status },
  );
}

export function DelegatedTasks({
  runs,
  renderTopic,
  approvals = [],
  requests = [],
  agents,
  sourceSessionId,
  onOpenRun,
}: {
  runs?: DelegatedRun[];
  renderTopic?: (run: DelegatedRun) => ReactNode;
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
  const cards = runs?.map((run) => ({ run, topic: renderTopic?.(run) }))
    .filter(({ topic }) => topic !== false);
  if (!cards?.length && !approvals.length) return null;
  const heading = runs?.every((r) => r.subagent) && !approvals.length
    ? t("chat.subagentCount", { count: runs.length })
    : t("chat.delegatedTasks");
  return (
    <div
      className="flex min-w-0 flex-col gap-2"
      role="group"
      aria-label={heading}
    >
      <span className="text-xs font-medium text-muted-foreground">
        {heading}
      </span>
      {cards?.map(({ run, topic }) => {
        if (topic) return topic;
        const isRemote = Boolean(run.deviceId);
        const agent = isRemote || run.subagent
          ? undefined
          : agents.find((item) => item.id === run.agentId);
        const agentName = run.subagent
          ? t("chat.subagent")
          : agent?.name ?? run.agentName ?? t("chat.delegationAgent");
        const turns = Math.max(run.turn ?? 1, run.turns ?? 1);
        const childRequests = isRemote
          ? (run.remoteRequests ?? [])
          : requests.filter((request) => request.runId === run.runId);
        const key = run.remoteRowId || run.runId || `${run.delegationId}:${turns}`;
        return (
          <div key={key} className="flex min-w-0 flex-col gap-2">
            <Button
              type="button"
              variant="outline"
              className="h-auto min-h-14 w-full items-start justify-start gap-3 bg-(--panel-background) px-3 py-2.5 text-left whitespace-normal"
              onClick={() => {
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
              }}
            >
              <span className="mt-0.5 shrink-0">
                {agent ? (
                  <AgentAvatar agent={agent} />
                ) : isRemote ? (
                  <span className="flex size-6 items-center justify-center rounded-full border border-border bg-muted/60">
                    <Monitor
                      className="size-3.5 text-muted-foreground"
                      aria-hidden
                    />
                  </span>
                ) : (
                  <CircleUser
                    className="size-6 text-muted-foreground"
                    aria-hidden
                  />
                )}
              </span>
              <span className="grid min-w-0 flex-1 gap-0.5">
                <span className="font-semibold wrap-break-word">
                  {run.title}
                </span>
                <span className="flex flex-wrap items-center gap-x-1.5 gap-y-0.5 text-xs font-normal text-muted-foreground">
                  {isRemote && (
                    <>
                      <span className="inline-flex min-w-0 items-center gap-1 rounded bg-muted px-1.5 py-0.5 text-[11px] text-foreground">
                        <Monitor className="size-3 shrink-0" aria-hidden />
                        <span className="max-w-28 truncate">
                          {run.deviceName || run.deviceId}
                        </span>
                      </span>
                      <span aria-hidden>·</span>
                    </>
                  )}
                  <span className="min-w-0 wrap-break-word">{agentName}</span>
                  <span aria-hidden>·</span>
                  <span
                    data-status={run.status}
                    className="data-[status=failed]:text-destructive data-[status=waiting_user]:text-(--status-attention)"
                  >
                    {statusLabel(t, run.status)}
                  </span>
                  {turns > 1 && (
                    <>
                      <span aria-hidden>·</span>
                      <span className="tabular-nums">
                        {t("chat.delegationRound", {
                          turn: run.turn ?? 1,
                          turns,
                        })}
                      </span>
                    </>
                  )}
                  {run.workingCopyName && (
                    <>
                      <span aria-hidden>·</span>
                      <span className="inline-flex min-w-0 items-center gap-1">
                        <GitBranch className="size-3 shrink-0" aria-hidden />
                        <span className="truncate">{run.workingCopyName}</span>
                      </span>
                    </>
                  )}
                  {run.model && (
                    <>
                      <span aria-hidden>·</span>
                      <span className="max-w-36 truncate">{run.model}</span>
                    </>
                  )}
                </span>
                {run.summary && (
                  <span className="mt-0.5 line-clamp-2 text-xs font-normal text-muted-foreground wrap-break-word">
                    {run.summary}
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
            {childRequests.length > 0 && (
              <div className="flex min-w-0 flex-col gap-2 pl-4">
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
      })}
      {approvals.map((request) => (
        <RequestCard
          key={request.id}
          request={request}
          title={t("chat.approveDelegation", {
            agent:
              agents.find(({ id }) => id === request.delegationAgentId)?.name ??
              t("chat.delegationAgent"),
          })}
        />
      ))}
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
