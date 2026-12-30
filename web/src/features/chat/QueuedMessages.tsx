import { useMutation } from "@tanstack/react-query";
import {
  ChevronDown,
  ChevronUp,
  Clock,
  CornerUpRight,
  MessageCircle,
  MessageCirclePlus,
  MessagesCircle,
  Paperclip,
  Pencil,
  Play,
  Quote,
  X,
} from "lucide-react";
import { Fragment, memo, useId, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { useHost } from "@/api/hostContext";
import { markLiveRunWrite } from "@/api/sendCache";
import type { Catalog, Overview, Run, SendInput } from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import { useProviders } from "@/features/runtime/queries";
import { Attachments } from "./Attachments";
import { MessageInput } from "./References";
import { QuotedMessage } from "./QuotedMessage";
import { DependencyStatusIcon } from "./WaitRunPicker";
import { isLongQueuedMessage, queuedSummaryText } from "./queueModel";
import { steerModelHint } from "./steer";
import { isLeverReference } from "./prompt";
import { dependencyProgress, isDependencyBlocked } from "./waitRuns";

type QueuedMessagesProps = {
  runs: Run[];
  activeRun?: Run;
  queuePaused?: boolean;
  catalog?: Catalog | null;
  allowTopicBranch?: boolean;
  disabled?: boolean;
  editing?: string;
  onEdit?: (run: Run) => void;
  onSteer?: (run: Run) => void;
  onTopicCreated?: (run: Run) => void;
};

export const QueuedMessages = memo(function QueuedMessages(
  props: QueuedMessagesProps,
) {
  if (!props.runs.length) return null;
  return <QueuedMessagesTray {...props} />;
});

function QueuedMessagesTray({
  runs,
  activeRun,
  queuePaused,
  catalog,
  allowTopicBranch = true,
  disabled,
  editing,
  onEdit,
  onSteer,
  onTopicCreated,
}: QueuedMessagesProps) {
  const { t } = useTranslation();
  const host = useHost();
  const queueId = useId();
  const listId = useId();
  const [collapsed, setCollapsed] = useState(false);
  const [expandedIds, setExpandedIds] = useState<ReadonlySet<string>>(
    () => new Set(),
  );
  const providers = useProviders();

  const toggleExpandItem = (runId: string) => {
    setExpandedIds((prev) => {
      const next = new Set(prev);
      if (next.has(runId)) next.delete(runId);
      else next.add(runId);
      return next;
    });
  };

  const action = useMutation({
    mutationFn: ({ run, action }: { run: Run; action: string }) => {
      if (action === "resume")
        return host.api(`/sessions/${run.sessionId}/queue/resume`, {});
      if (
        action === "main" ||
        action === "topic" ||
        action === "topic_with_reference"
      )
        return host.api<Run>("/messages", {
          commandId: crypto.randomUUID(),
          chatId: run.chatId,
          editRunId: run.id,
          operation: action === "main" ? "main" : "topic",
          referenceSource: action === "topic_with_reference" || undefined,
          text: run.input,
          selection: run.selection,
          attachmentIds: run.attachments.map((file) => file.id),
          references: run.references,
          quote: run.quote,
          afterRunIds: run.afterRunIds,
        } satisfies SendInput);
      return host.api(`/runs/${run.id}/queue`, {
        action,
        steerRunId: action === "send" ? activeRun?.id : undefined,
      });
    },
    onMutate: ({ run, action }) => {
      // Optimistically promote a queued item into activeRun's inline pending
      // steer projection so it leaves the queue immediately without lingering.
      if (action !== "send" || !activeRun) return undefined;
      const prevOverview = host.client.getQueryData<Overview>(["overview"]);
      if (!prevOverview) return undefined;
      markLiveRunWrite(run.id);
      host.client.setQueryData<Overview>(["overview"], {
        ...prevOverview,
        runs: prevOverview.runs.map((item) =>
          item.id === run.id ? { ...item, steerRunId: activeRun.id } : item,
        ),
      });
      return { prevOverview };
    },
    onSuccess: (result, { run, action }) => {
      if (action === "send") {
        void host.client.invalidateQueries({ queryKey: ["chat", run.chatId] });
        void host.client.invalidateQueries({
          queryKey: ["session", run.sessionId],
        });
        void host.client.invalidateQueries({ queryKey: ["overview"] });
        onSteer?.(run);
      } else if (action === "topic_with_reference") {
        const created = result as Run;
        void host.client.invalidateQueries({ queryKey: ["chat", created.chatId] });
        void host.client.invalidateQueries({
          queryKey: ["session", run.sessionId],
        });
        void host.client.invalidateQueries({
          queryKey: ["session", created.sessionId],
        });
        void host.client.invalidateQueries({ queryKey: ["overview"] });
        onTopicCreated?.(created);
      } else {
        void host.client.invalidateQueries({ queryKey: ["chat", run.chatId] });
        void host.client.invalidateQueries({
          queryKey: ["agent-topics", run.agentId],
        });
        void host.client.invalidateQueries({
          queryKey: ["session", run.sessionId],
        });
        void host.client.invalidateQueries({ queryKey: ["overview"] });
      }
    },
    onError: (error, _vars, context) => {
      if (context?.prevOverview) {
        host.client.setQueryData(["overview"], context.prevOverview);
      }
      toast.error(error.message);
    },
  });

  const sorted = [...runs].sort((a, b) => a.sequence - b.sequence);
  const head = sorted[0];
  const headDeps = dependencyProgress(head.waitingOn);
  const waiting = !activeRun && headDeps.completed < headDeps.total;
  const blocked = waiting && headDeps.blocked > 0;
  const paused = !activeRun && !waiting && queuePaused;
  const state = blocked
    ? "blocked"
    : waiting
      ? "waiting"
      : paused
        ? "paused"
        : "queued";
  const headingKey = waiting
    ? blocked
      ? "queue.headingBlocked"
      : "queue.headingWaiting"
    : paused
      ? "queue.headingPaused"
      : "queue.heading";
  const headingLabel = t(headingKey);
  const headPreview =
    queuedSummaryText(head.input) ||
    head.quote?.text?.replace(/\s+/g, " ").trim() ||
    head.attachments[0]?.name ||
    "";

  if (collapsed) {
    return (
      <section
        className="queued-messages"
        data-state={state}
        data-collapsed="true"
        aria-label={t("queue.title")}
      >
        <div className="queue-collapsed-row">
          <button
            type="button"
            className="queue-pill"
            aria-expanded={false}
            aria-controls={listId}
            aria-label={t("queue.expand")}
            title={t("queue.expand")}
            onClick={() => setCollapsed(false)}
          >
            <span className="queue-status-dot" aria-hidden="true" />
            <span className="queue-pill-label">{headingLabel}</span>
            <span className="queue-pill-count">{runs.length}</span>
            {headPreview && (
              <>
                <span className="queue-pill-sep" aria-hidden="true">
                  ·
                </span>
                <span className="queue-pill-preview">{headPreview}</span>
              </>
            )}
            <ChevronUp
              size={12}
              className="queue-toggle-chevron"
              aria-hidden="true"
            />
          </button>
          {paused && (
            <Button
              type="button"
              size="xs"
              className="queue-resume-pill"
              disabled={disabled || action.isPending}
              onClick={() => action.mutate({ run: head, action: "resume" })}
            >
              <Play size={10} fill="currentColor" aria-hidden="true" />
              {t("queue.resume")}
            </Button>
          )}
        </div>
      </section>
    );
  }

  return (
    <section
      className="queued-messages"
      data-state={state}
      aria-label={t("queue.title")}
    >
      <div className="queue-sheet">
        <div className="queue-heading">
          <button
            type="button"
            className="queue-toggle"
            aria-expanded={true}
            aria-controls={listId}
            aria-label={t("queue.collapse")}
            title={t("queue.collapse")}
            onClick={() => setCollapsed(true)}
          >
            <span className="queue-heading-main">
              <span className="queue-heading-label">{headingLabel}</span>
              <span className="queue-heading-count">{runs.length}</span>
            </span>
            <ChevronDown
              size={12}
              className="queue-toggle-chevron"
              aria-hidden="true"
            />
          </button>
          {paused && (
            <Button
              type="button"
              size="xs"
              className="queue-resume-pill"
              disabled={disabled || action.isPending}
              onClick={() => action.mutate({ run: head, action: "resume" })}
            >
              <Play size={10} fill="currentColor" aria-hidden="true" />
              {t("queue.resume")}
            </Button>
          )}
        </div>

        <ol id={listId} className="queue-list">
          {sorted.map((run, index) => {
            const isHead = index === 0;
            const isEditing = editing === run.id;
            const isExpanded = expandedIds.has(run.id);
            const busy = disabled || action.isPending;
            const editable = onEdit && !run.comparisonId && !run.channel;
            const runProvider = providers.data?.find(
              (provider) => provider.id === run.selection.provider,
            );
            const supportsReference =
              (run.selection.provider === catalog?.provider
                ? catalog?.capabilities.mcp
                : runProvider?.capabilities.mcp) !== false;
            const hasWaiting = Boolean(
              run.afterRunIds?.length || run.waitingOn?.length,
            );
            const currentSelection =
              !activeRun?.channel &&
              activeRun?.sessionId === run.sessionId &&
              ["starting", "running"].includes(activeRun.status)
                ? activeRun.selection
                : undefined;
            const differentPolicy =
              currentSelection &&
              (currentSelection.provider !== run.selection.provider ||
                (run.selection.permission &&
                  currentSelection.permission !== run.selection.permission));
            const canSteer =
              !hasWaiting &&
              (activeRun?.canSteer || activeRun?.steerPending) &&
              !run.references?.some(isLeverReference) &&
              currentSelection &&
              !differentPolicy &&
              run.steerRunId !== activeRun?.id;
            const steerHint =
              editable &&
              !hasWaiting &&
              (differentPolicy
                ? t("queue.steerRequiresSameRuntimeAndPermission")
                : canSteer
                  ? steerModelHint(t, catalog, currentSelection, run.selection)
                  : undefined);
            const steerHintId = steerHint ? `${queueId}-${run.id}` : undefined;
            const isLong = isLongQueuedMessage(run.input);
            const summaryText = isLong ? queuedSummaryText(run.input) : "";
            const hasRichExtras = Boolean(
              run.quote || run.attachments.length > 0,
            );
            const showFullMarkdown = !isLong || isExpanded;

            // Quiet single-line typographic metadata (no bordered tag-cloud clutter)
            const metaSegments: { key: string; node: ReactNode }[] = [];
            if (isEditing) {
              metaSegments.push({
                key: "editing",
                node: (
                  <span className="queue-meta-seg queue-meta-editing">
                    <span>{t("queue.editingBadge")}</span>
                  </span>
                ),
              });
            }
            if (run.quote && !isExpanded) {
              const quoteText = run.quote.text.replace(/\s+/g, " ").trim();
              metaSegments.push({
                key: "quote",
                node: (
                  <button
                    type="button"
                    className="queue-meta-seg queue-meta-trigger"
                    title={quoteText}
                    onClick={() => toggleExpandItem(run.id)}
                  >
                    <Quote size={11} aria-hidden="true" />
                    <span>{quoteText}</span>
                  </button>
                ),
              });
            }
            if (run.attachments.length > 0 && !isExpanded && run.input.trim()) {
              const firstFile = run.attachments[0].name;
              const extraCount =
                run.attachments.length > 1
                  ? ` +${run.attachments.length - 1}`
                  : "";
              metaSegments.push({
                key: "attachments",
                node: (
                  <button
                    type="button"
                    className="queue-meta-seg queue-meta-trigger"
                    title={run.attachments.map((f) => f.name).join(", ")}
                    onClick={() => toggleExpandItem(run.id)}
                  >
                    <Paperclip size={11} aria-hidden="true" />
                    <span>
                      {firstFile}
                      {extraCount}
                    </span>
                  </button>
                ),
              });
            }
            if (run.waitingOn?.length) {
              for (const dep of run.waitingOn) {
                const depTitle = dep.title || dep.runId.slice(0, 8);
                const depBlocked = isDependencyBlocked(dep.status, dep.blocked);
                const depDone = dep.status === "completed";
                const depActive =
                  dep.status === "running" || dep.status === "starting";
                metaSegments.push({
                  key: `dep-${dep.runId}`,
                  node: (
                    <span
                      className={
                        depBlocked
                          ? "queue-meta-seg queue-meta-blocked"
                          : depActive
                            ? "queue-meta-seg queue-meta-attention"
                            : depDone
                              ? "queue-meta-seg queue-meta-done"
                              : "queue-meta-seg"
                      }
                      title={depTitle}
                    >
                      <DependencyStatusIcon
                        status={dep.status}
                        blocked={dep.blocked}
                      />
                      <span>{depTitle}</span>
                    </span>
                  ),
                });
              }
            }
            if (steerHint) {
              metaSegments.push({
                key: "hint",
                node: (
                  <span
                    id={steerHintId}
                    className="queue-meta-seg"
                    title={steerHint}
                  >
                    <Clock size={11} aria-hidden="true" />
                    <span>{steerHint}</span>
                  </span>
                ),
              });
            }
            if (run.error) {
              metaSegments.push({
                key: "error",
                node: (
                  <span
                    role="status"
                    className="queue-meta-seg queue-meta-blocked"
                    title={run.error}
                  >
                    <span>{run.error}</span>
                  </span>
                ),
              });
            }

            return (
              <li
                key={run.id}
                className="queue-row"
                data-queued-id={run.id}
                data-head={isHead || undefined}
                data-editing={isEditing || undefined}
                data-expanded={isExpanded || undefined}
              >
                <div className="queue-rail" aria-hidden="true">
                  <span className="queue-node" />
                </div>

                <div className="queued-message-content">
                  {showFullMarkdown ? (
                    <>
                      {run.quote && isExpanded && (
                        <QuotedMessage quote={run.quote} />
                      )}
                      {run.input.trim() ? (
                        <MessageInput
                          text={run.input}
                          references={run.references}
                          sessionId={run.sessionId}
                        />
                      ) : null}
                      {(isExpanded || !run.input.trim()) &&
                        run.attachments.length > 0 && (
                          <Attachments files={run.attachments} />
                        )}
                      {(isLong || (isExpanded && hasRichExtras)) && (
                        <button
                          type="button"
                          className="queue-expand-btn"
                          aria-expanded={true}
                          onClick={() => toggleExpandItem(run.id)}
                        >
                          <span>{t("queue.collapseItem")}</span>
                          <ChevronUp size={11} aria-hidden="true" />
                        </button>
                      )}
                    </>
                  ) : (
                    <>
                      <div
                        className={
                          isHead
                            ? "queue-summary-text queue-clamp-2"
                            : "queue-summary-text queue-clamp-1"
                        }
                        onClick={() => toggleExpandItem(run.id)}
                      >
                        {summaryText}
                      </div>
                      <button
                        type="button"
                        className="queue-expand-btn"
                        aria-expanded={false}
                        onClick={() => toggleExpandItem(run.id)}
                      >
                        <span>{t("queue.expandItem")}</span>
                        <ChevronDown size={11} aria-hidden="true" />
                      </button>
                    </>
                  )}

                  {metaSegments.length > 0 && (
                    <div
                      className="queue-meta-line"
                      data-waiting-blocked={
                        run.waitingOn?.some((d) =>
                          isDependencyBlocked(d.status, d.blocked),
                        ) || undefined
                      }
                    >
                      {metaSegments.map((seg, segIdx) => (
                        <Fragment key={seg.key}>
                          {segIdx > 0 && (
                            <span
                              className="queue-meta-sep"
                              aria-hidden="true"
                            >
                              ·
                            </span>
                          )}
                          {seg.node}
                        </Fragment>
                      ))}
                    </div>
                  )}
                </div>

                <div className="queue-actions">
                  {editable && allowTopicBranch && run.operation !== "reply" && (
                    <Button
                      variant="ghost"
                      size="sm"
                      className="queue-mode"
                      aria-label={t(
                        run.operation === "topic"
                          ? "queue.toChat"
                          : "queue.toTopic",
                      )}
                      title={t(
                        run.operation === "topic"
                          ? "queue.toChat"
                          : "queue.toTopic",
                      )}
                      disabled={busy || !!editing}
                      onClick={() =>
                        action.mutate({
                          run,
                          action: run.operation === "topic" ? "main" : "topic",
                        })
                      }
                    >
                      {run.operation === "topic" ? (
                        <MessagesCircle />
                      ) : (
                        <MessageCircle />
                      )}
                      {t(
                        run.operation === "topic"
                          ? "chat.topic"
                          : "workspace.chat",
                      )}
                    </Button>
                  )}
                  {hasWaiting ? (
                    <Button
                      variant="ghost"
                      size="icon-xs"
                      aria-label={t("after.runNow")}
                      title={t("after.runNow")}
                      disabled={busy || !!editing}
                      onClick={() => action.mutate({ run, action: "run_now" })}
                    >
                      <Play />
                    </Button>
                  ) : (
                    editable && (
                      <Button
                        variant="ghost"
                        size="icon-xs"
                        aria-label={t(
                          activeRun?.steerPending
                            ? "queue.steerWhenReady"
                            : "queue.steer",
                        )}
                        aria-describedby={steerHintId}
                        title={t(
                          activeRun?.steerPending
                            ? "queue.steerWhenReady"
                            : "queue.steer",
                        )}
                        disabled={busy || !canSteer || !!editing}
                        onClick={() => action.mutate({ run, action: "send" })}
                      >
                        <CornerUpRight />
                      </Button>
                    )
                  )}
                  {editable &&
                    allowTopicBranch &&
                    (run.operation === "reply" || run.operation === "main") && (
                      <Button
                        variant="ghost"
                        size="icon-xs"
                        aria-label={t(
                          run.operation === "reply"
                            ? "queue.branchFromTopic"
                            : "queue.branchFromChat",
                        )}
                        title={
                          !supportsReference
                            ? t("queue.branchRequiresMcp")
                            : t(
                                run.operation === "reply"
                                  ? "queue.branchFromTopic"
                                  : "queue.branchFromChat",
                              )
                        }
                        disabled={busy || !!editing || !supportsReference}
                        onClick={() =>
                          action.mutate({
                            run,
                            action: "topic_with_reference",
                          })
                        }
                      >
                        <MessageCirclePlus />
                      </Button>
                    )}
                  {editable && (
                    <Button
                      variant="ghost"
                      size="icon-xs"
                      aria-label={t("queue.edit")}
                      title={t("queue.edit")}
                      disabled={busy || !!editing}
                      onClick={() => onEdit(run)}
                    >
                      <Pencil />
                    </Button>
                  )}
                  <Button
                    variant="ghost"
                    size="icon-xs"
                    className="queue-remove-btn"
                    aria-label={t("queue.remove")}
                    title={t("queue.remove")}
                    disabled={busy || editing === run.id}
                    onClick={() => action.mutate({ run, action: "remove" })}
                  >
                    <X />
                  </Button>
                </div>
              </li>
            );
          })}
        </ol>
      </div>
    </section>
  );
}
