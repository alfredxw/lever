import { useMemo, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  Check,
  ChevronDown,
  ChevronRight,
  CircleUser,
  Monitor,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { HostProvider, useHostRegistry, type HostRuntime } from "@/api/hostContext";
import type { Answer, Overview } from "@/api/types.gen";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import { chatDelegationsQuery } from "@/features/chat/queries";
import {
  RemoteDelegationDialog,
  type RemoteDelegationTarget,
} from "@/features/chat/RemoteDelegationDialog";
import { cn } from "@/lib/utils";
import type { AttentionItem, SecretaryAgentMatch } from "./attentionModel";
import {
  selectMasterPadItems,
  type PadTaskDetailStatus,
  type PadTaskItem,
  type PadTaskStatus,
} from "./masterTasksPadModel";

export interface MasterSideOpenTarget {
  agentId: string;
  chatId: string;
  sessionId: string;
  runId?: string;
  title: string;
  topic?: boolean;
}

function TopicStatusRing({
  status,
  detailStatus,
}: {
  status: PadTaskStatus;
  detailStatus?: PadTaskDetailStatus;
}) {
  if (status === "waiting") {
    return (
      <span
        className="size-1.5 shrink-0 rounded-full bg-(--status-attention)"
        aria-hidden="true"
      />
    );
  }
  if (status === "running") {
    const animate =
      detailStatus !== "paused" && detailStatus !== "queued";
    return (
      <svg
        width="16"
        height="16"
        viewBox="0 0 18 18"
        className={cn(
          "shrink-0",
          animate ? "text-foreground/75" : "text-muted-foreground",
        )}
        aria-hidden="true"
      >
        <circle
          cx="9"
          cy="9"
          r="6.5"
          fill="none"
          stroke="currentColor"
          strokeOpacity="0.2"
          strokeWidth="2"
        />
        <path
          d="M9 2.5a6.5 6.5 0 0 1 6.5 6.5"
          fill="none"
          stroke="currentColor"
          strokeWidth="2"
          strokeLinecap="round"
        >
          {animate && (
            <animateTransform
              attributeName="transform"
              type="rotate"
              from="0 9 9"
              to="360 9 9"
              dur="1.1s"
              repeatCount="indefinite"
            />
          )}
        </path>
      </svg>
    );
  }
  return (
    <Check
      className="size-3.5 shrink-0 text-(--status-positive)"
      aria-hidden="true"
    />
  );
}

export function useMasterPadSummary({
  secretary,
  masterChatId,
  pendingItems,
}: {
  secretary?: SecretaryAgentMatch;
  masterChatId?: string;
  pendingItems: AttentionItem[];
}) {
  const registry = useHostRegistry();
  const host = secretary ? registry.getHost(secretary.hostId) : undefined;
  const overview = useQuery<Overview>(
    {
      queryKey: ["overview"],
      queryFn: () => host!.api<Overview>("/overview"),
      enabled: Boolean(host && masterChatId),
    },
    host?.client,
  );
  const delegations = useQuery(
    {
      ...chatDelegationsQuery(masterChatId ?? ""),
      enabled: Boolean(host && masterChatId),
    },
    host?.client,
  );

  return useMemo(() => {
    if (!secretary || !masterChatId || !overview.data) {
      return {
        activeItems: [] as PadTaskItem[],
        doneItems: [] as PadTaskItem[],
        waitingCount: 0,
        host,
      };
    }
    const result = selectMasterPadItems({
      masterChatId,
      overview: overview.data,
      delegations: delegations.data,
      pendingItems,
    });
    return { ...result, host };
  }, [secretary, masterChatId, overview.data, delegations.data, pendingItems, host]);
}

function MasterTasksPadInner({
  host,
  activeItems,
  doneItems,
  waitingCount,
  embedded,
  activeSideSessionId,
  onOpenSideItem,
  onFocusPendingItem,
  onClosePopover,
}: {
  host: HostRuntime;
  activeItems: PadTaskItem[];
  doneItems: PadTaskItem[];
  waitingCount: number;
  embedded: boolean;
  activeSideSessionId?: string;
  onOpenSideItem?: (target: MasterSideOpenTarget) => void;
  onFocusPendingItem?: (item: AttentionItem) => void;
  onClosePopover?: () => void;
}) {
  const { t } = useTranslation();
  const [doneExpandedOverride, setDoneExpandedOverride] = useState<
    boolean | null
  >(null);
  const doneExpanded = doneExpandedOverride ?? activeItems.length === 0;
  const [remoteTarget, setRemoteTarget] =
    useState<RemoteDelegationTarget | null>(null);

  const approveMutation = useMutation({
    mutationFn: (item: PadTaskItem) => {
      const req = item.directApprovalRequest;
      if (!req) return Promise.resolve();
      const answer: Answer = { allow: true, answers: {} };
      if (item.isRemoteApproval && item.remoteRowId) {
        return host.api(`/delegations/remote/${item.remoteRowId}/answer`, {
          requestId: req.id,
          answer,
        });
      }
      return host.api(`/requests/${encodeURIComponent(req.id)}/answer`, answer);
    },
    onSuccess: () => {
      void host.client.invalidateQueries({ queryKey: ["overview"] });
      void host.client.invalidateQueries({ queryKey: ["delegations"] });
      toast.success(t("attentionInbox.receiptAllowed"));
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const handleOpen = (item: PadTaskItem) => {
    if (item.remoteTarget) {
      setRemoteTarget(item.remoteTarget);
      onClosePopover?.();
      return;
    }
    onOpenSideItem?.({
      agentId: item.agentId,
      chatId: item.chatId,
      sessionId: item.sessionId,
      runId: item.runId,
      title: item.title,
      topic: item.kind === "topic",
    });
    onClosePopover?.();
  };

  const statusText = (detailStatus: PadTaskDetailStatus) => {
    switch (detailStatus) {
      case "approval":
        return t("masterPad.waiting");
      case "waiting_reply":
        return t("masterPad.waitingReply");
      case "needs_check":
        return t("masterPad.needsCheck");
      case "queued":
        return t("masterPad.queued");
      case "paused":
        return t("masterPad.paused");
      case "running":
        return t("masterPad.running");
      default:
        return t("masterPad.done");
    }
  };

  return (
    <div
      className={cn(
        "master-tasks-pad",
        embedded ? "is-embedded" : "is-popover",
      )}
      aria-label={t("masterPad.button")}
    >
      <div className="master-tasks-pad-head">
        <span className="master-tasks-pad-title tabular-nums">
          <span>
            {t("masterPad.inProgress")} {activeItems.length}
          </span>
          {waitingCount > 0 && (
            <span
              className="size-1.5 rounded-full bg-(--status-attention)"
              aria-hidden="true"
            />
          )}
        </span>
      </div>

      <div className="master-tasks-pad-list">
        {activeItems.length === 0 ? (
          <div className="master-tasks-pad-empty">{t("masterPad.empty")}</div>
        ) : (
          activeItems.map((item) => {
            const isSelected = Boolean(
              activeSideSessionId && activeSideSessionId === item.sessionId,
            );
            return (
              <div
                key={item.id}
                role="button"
                tabIndex={0}
                className={cn(
                  "master-pad-row",
                  item.status === "waiting" && "is-waiting",
                  isSelected && "is-selected",
                )}
                onClick={() => handleOpen(item)}
                onKeyDown={(e) => {
                  if (e.key === "Enter" || e.key === " ") {
                    e.preventDefault();
                    handleOpen(item);
                  }
                }}
              >
                <span className="master-pad-row-icon">
                  {item.kind === "delegation" ? (
                    item.agent ? (
                      <AgentAvatar agent={item.agent} size="xs" />
                    ) : item.remoteDeviceName ? (
                      <span className="flex size-5 items-center justify-center rounded-full border border-border bg-muted/60">
                        <Monitor className="size-3 text-muted-foreground" />
                      </span>
                    ) : (
                      <CircleUser className="size-4 text-muted-foreground" />
                    )
                  ) : (
                    <TopicStatusRing
                      status={item.status}
                      detailStatus={item.detailStatus}
                    />
                  )}
                </span>

                <span className="master-pad-row-body">
                  <span className="master-pad-row-title">{item.title}</span>
                  <span className="master-pad-row-meta">
                    <span>
                      {item.kind === "delegation"
                        ? item.agentName
                        : t("masterPad.topicMeta")}
                    </span>
                    {item.remoteDeviceName && (
                      <>
                        <span className="opacity-45">·</span>
                        <span className="truncate max-w-24">
                          {item.remoteDeviceName}
                        </span>
                      </>
                    )}
                    {item.autoCreated && (
                      <>
                        <span className="opacity-45">·</span>
                        <span>{t("masterPad.autoTag")}</span>
                      </>
                    )}
                    <span className="opacity-45">·</span>
                    <span
                      className={cn(
                        item.status === "waiting" &&
                          "font-medium text-(--status-attention)",
                      )}
                    >
                      {statusText(item.detailStatus)}
                    </span>
                  </span>

                  {item.status === "waiting" && (
                    <span
                      className="master-pad-row-actions"
                      onClick={(e) => e.stopPropagation()}
                    >
                      {item.directApprovalRequest && (
                        <button
                          type="button"
                          disabled={approveMutation.isPending}
                          className="master-pad-btn-primary"
                          onClick={() => approveMutation.mutate(item)}
                        >
                          {t("masterPad.approve")}
                        </button>
                      )}
                      <button
                        type="button"
                        className="master-pad-btn-ghost"
                        onClick={() => {
                          if (item.attentionItem && onFocusPendingItem) {
                            onFocusPendingItem(item.attentionItem);
                            onClosePopover?.();
                          } else {
                            handleOpen(item);
                          }
                        }}
                      >
                        {t("masterPad.viewDetail")}
                      </button>
                    </span>
                  )}
                </span>
              </div>
            );
          })
        )}

        {doneItems.length > 0 && (
          <>
            <button
              type="button"
              className="master-pad-done-toggle tabular-nums"
              aria-expanded={doneExpanded}
              onClick={() => setDoneExpandedOverride(!doneExpanded)}
            >
              <span>
                {t("masterPad.done")} ({doneItems.length})
              </span>
              {doneExpanded ? (
                <ChevronDown className="size-3.5" />
              ) : (
                <ChevronRight className="size-3.5" />
              )}
            </button>

            {doneExpanded &&
              doneItems.map((item) => {
                const isSelected = Boolean(
                  activeSideSessionId && activeSideSessionId === item.sessionId,
                );
                return (
                  <button
                    key={item.id}
                    type="button"
                    className={cn(
                      "master-pad-row is-done",
                      isSelected && "is-selected",
                    )}
                    onClick={() => handleOpen(item)}
                  >
                    <span className="master-pad-row-icon">
                      {item.kind === "delegation" && item.agent ? (
                        <AgentAvatar agent={item.agent} size="xs" />
                      ) : (
                        <TopicStatusRing status="done" />
                      )}
                    </span>
                    <span className="master-pad-row-body">
                      <span className="master-pad-row-title">{item.title}</span>
                      <span className="master-pad-row-meta">
                        <span>
                          {item.kind === "delegation"
                            ? item.agentName
                            : t("masterPad.topicMeta")}
                        </span>
                      </span>
                    </span>
                  </button>
                );
              })}
          </>
        )}
      </div>

      {!embedded && (
        <div className="master-tasks-pad-foot">{t("masterPad.popoverHint")}</div>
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

export function MasterTasksPad({
  host,
  activeItems,
  doneItems,
  waitingCount,
  embedded,
  activeSideSessionId,
  onOpenSideItem,
  onFocusPendingItem,
  onClosePopover,
}: {
  host?: HostRuntime;
  activeItems: PadTaskItem[];
  doneItems: PadTaskItem[];
  waitingCount: number;
  embedded: boolean;
  activeSideSessionId?: string;
  onOpenSideItem?: (target: MasterSideOpenTarget) => void;
  onFocusPendingItem?: (item: AttentionItem) => void;
  onClosePopover?: () => void;
}) {
  if (!host) return null;
  return (
    <HostProvider host={host}>
      <MasterTasksPadInner
        host={host}
        activeItems={activeItems}
        doneItems={doneItems}
        waitingCount={waitingCount}
        embedded={embedded}
        activeSideSessionId={activeSideSessionId}
        onOpenSideItem={onOpenSideItem}
        onFocusPendingItem={onFocusPendingItem}
        onClosePopover={onClosePopover}
      />
    </HostProvider>
  );
}
