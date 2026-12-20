import { useDroppable } from "@dnd-kit/core";
import { useTranslation } from "react-i18next";
import { HostProvider, useHost, useHostRegistry } from "@/api/hostContext";
import { Button } from "@/components/ui/button";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import type { AgentQueueMetrics } from "./taskBoardModel";

export function TaskAgentDock({
  metrics,
  selectedAgents,
  draggingTask,
  showHostBadge = false,
  onToggleAgentFilter,
}: {
  metrics: AgentQueueMetrics[];
  selectedAgents: string[];
  draggingTask?: boolean;
  showHostBadge?: boolean;
  onToggleAgentFilter: (agentId: string) => void;
}) {
  const { t } = useTranslation();
  if (!metrics.length) return null;
  return (
    <section
      className="task-agent-dock"
      aria-label={t("tasks.agentDock")}
      data-dragging={draggingTask || undefined}
    >
      <div className="task-agent-dock-list" role="list">
        <span className="task-agent-dock-label">{t("tasks.agentDockLabel")}</span>
        {metrics.map((item) => (
          <AgentDockCapsule
            key={`${item.hostId ?? ""}:${item.agent.id}`}
            metrics={item}
            selected={selectedAgents.includes(item.agent.id)}
            draggingTask={draggingTask}
            showHostBadge={showHostBadge}
            onToggleFilter={() => onToggleAgentFilter(item.agent.id)}
          />
        ))}
      </div>
    </section>
  );
}

function AgentDockCapsule({
  metrics,
  selected,
  draggingTask,
  showHostBadge,
  onToggleFilter,
}: {
  metrics: AgentQueueMetrics;
  selected: boolean;
  draggingTask?: boolean;
  showHostBadge?: boolean;
  onToggleFilter: () => void;
}) {
  const { t } = useTranslation();
  const { agent, running, attention } = metrics;
  const host = useHost();
  const registry = useHostRegistry();
  const itemHost =
    (metrics.hostId && registry.getHost(metrics.hostId)) || host;

  const { setNodeRef, isOver } = useDroppable({
    id: `agent-dock:${metrics.hostId ?? ""}:${agent.id}`,
    data: { type: "agent-dock", agentId: agent.id, hostId: metrics.hostId },
  });

  const statusState =
    attention > 0 ? "attention" : running > 0 ? "filled" : "empty";

  return (
    <div
      ref={setNodeRef}
      role="listitem"
      className="task-agent-capsule"
      data-selected={selected || undefined}
      data-attention={attention > 0 || undefined}
      data-drop-ready={draggingTask || undefined}
      data-drop-over={isOver || undefined}
    >
      <Button
        type="button"
        variant="ghost"
        className="task-agent-capsule-main"
        aria-pressed={selected}
        aria-label={t("tasks.agentDockFilter", { name: agent.name })}
        onClick={onToggleFilter}
      >
        <HostProvider host={itemHost}>
          <AgentAvatar agent={agent} size="sm" />
        </HostProvider>
        <span className="task-agent-capsule-meta">
          <span className="flex min-w-0 items-center gap-1.5">
            <span className="task-agent-capsule-name truncate">{agent.name}</span>
            {showHostBadge && metrics.hostName && (
              <span className="shrink-0 text-[10px] text-muted-foreground">
                {metrics.hostName}
              </span>
            )}
          </span>
          {isOver ? (
            <span className="task-agent-drop-hint">
              {t("tasks.agentDockDropHint", { name: agent.name })}
            </span>
          ) : (
            <span className="task-agent-capsule-telemetry tabular-nums">
              <span className="task-agent-slots">
                <span className="task-agent-pips" aria-hidden="true">
                  <span className="task-agent-pip" data-state={statusState} />
                </span>
                <span>
                  {running > 0
                    ? t("tasks.agentDockRunningCount", {
                        count: running,
                        defaultValue: `${running} 运行中`,
                      })
                    : t("tasks.agentDockIdle", { defaultValue: "空闲" })}
                </span>
              </span>
              {attention > 0 && (
                <span className="task-agent-attention-text">
                  · {t("tasks.agentDockApproval")}
                </span>
              )}
            </span>
          )}
        </span>
      </Button>
    </div>
  );
}
