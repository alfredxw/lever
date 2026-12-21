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

  const hasLiveStatus = running > 0 || attention > 0;
  const statusTone = attention > 0 ? "attention" : "running";

  return (
    <div
      ref={setNodeRef}
      role="listitem"
      className="task-agent-capsule"
      data-selected={selected || undefined}
      data-active={hasLiveStatus || undefined}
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
        <span className="task-agent-capsule-name truncate">{agent.name}</span>
        {showHostBadge && metrics.hostName && !isOver && (
          <span className="task-agent-capsule-host shrink-0">
            {metrics.hostName}
          </span>
        )}
        {isOver ? (
          <span className="task-agent-drop-hint">
            {t("tasks.agentDockDropHint", { name: agent.name })}
          </span>
        ) : (
          hasLiveStatus && (
            <span className="task-agent-capsule-telemetry tabular-nums">
              <span
                className="task-dot"
                data-status={statusTone}
                aria-hidden="true"
              />
              {running > 0 && (
                <span>
                  {t("tasks.agentDockRunningCount", {
                    count: running,
                    defaultValue: `${running} 运行中`,
                  })}
                </span>
              )}
              {attention > 0 && (
                <span className="task-agent-attention-text">
                  {running > 0 ? "· " : ""}
                  {t("tasks.agentDockApproval")}
                </span>
              )}
            </span>
          )
        )}
      </Button>
    </div>
  );
}
