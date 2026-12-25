import { useMutation } from "@tanstack/react-query";
import {
  ChevronDown,
  ChevronRight,
  CornerUpRight,
  MessageCircle,
  MessageCirclePlus,
  MessagesCircle,
  Pencil,
  Play,
  X,
} from "lucide-react";
import { memo, useId, useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { useHost } from "@/api/hostContext";
import type { Catalog, Run, SendInput } from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import { useProviders } from "@/features/runtime/queries";
import { Attachments } from "./Attachments";
import { MessageInput } from "./References";
import { QuotedMessage } from "./QuotedMessage";
import { steerModelHint } from "./steer";
import { isLeverReference } from "./prompt";
import { WaitingDependencies } from "./WaitingDependencies";
import { dependencyProgress } from "./waitRuns";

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
  const providers = useProviders();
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
    onError: (error) => toast.error(error.message),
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
  const heading = waiting
    ? blocked
      ? "after.queueBlocked"
      : "after.queueWaiting"
    : paused
      ? "queue.paused"
      : "queue.count";
  const headPreview = head.input.replace(/\s+/g, " ").trim();
  const expanded = !collapsed;
  return (
    <section
      className="queued-messages"
      data-state={state}
      data-collapsed={collapsed || undefined}
      aria-label={t("queue.title")}
    >
      <div className="queue-heading">
        <button
          type="button"
          className="queue-toggle"
          aria-expanded={expanded}
          aria-controls={listId}
          aria-label={t(collapsed ? "queue.expand" : "queue.collapse")}
          title={t(collapsed ? "queue.expand" : "queue.collapse")}
          onClick={() => setCollapsed((prev) => !prev)}
        >
          {collapsed ? (
            <ChevronRight
              size={13}
              className="queue-toggle-chevron"
              aria-hidden="true"
            />
          ) : (
            <ChevronDown
              size={13}
              className="queue-toggle-chevron"
              aria-hidden="true"
            />
          )}
          {state !== "queued" && (
            <span className="queue-status-dot" aria-hidden="true" />
          )}
          <span className="queue-heading-label">
            {t(heading, { count: runs.length })}
          </span>
          {collapsed && headPreview && (
            <span className="queue-heading-preview">· {headPreview}</span>
          )}
        </button>
        {paused && (
          <Button
            variant="ghost"
            size="sm"
            className="h-6 shrink-0 px-2 text-xs"
            disabled={disabled || action.isPending}
            onClick={() => action.mutate({ run: head, action: "resume" })}
          >
            <Play />
            {t("queue.resume")}
          </Button>
        )}
      </div>
      {expanded && (
      <ol id={listId}>
        {sorted.map((run) => {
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
            return (
              <li
                key={run.id}
                data-queued-id={run.id}
                data-editing={editing === run.id || undefined}
              >
                <div className="queued-message-content">
                  {run.quote && <QuotedMessage quote={run.quote} />}
                  <MessageInput
                    text={run.input}
                    references={run.references}
                    sessionId={run.sessionId}
                  />
                  <Attachments files={run.attachments} />
                  {hasWaiting && (
                    <WaitingDependencies
                      run={run}
                      compact
                      showActions={false}
                    />
                  )}
                  {activeRun && run.steerRunId === activeRun.id && (
                    <p
                      role="status"
                      className="mt-1 text-xs text-muted-foreground"
                    >
                      {t("queue.steerWhenReady")}
                    </p>
                  )}
                  {steerHint && (
                    <p
                      id={steerHintId}
                      className="mt-1 text-xs text-muted-foreground"
                    >
                      {steerHint}
                    </p>
                  )}
                  {run.error && <p role="status">{run.error}</p>}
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
      )}
    </section>
  );
}
