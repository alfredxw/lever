import { CircleAlert, CircleHelp, CirclePause, Clock } from "lucide-react";
import { useTranslation } from "react-i18next";
import type { MasterChatStatus } from "@/components/workbench/chatHistoryModel";
import { AgentWorkingBars } from "@/features/agents/AgentWorkingBars";

const indicators = {
  running: [AgentWorkingBars, "agents.working"],
  waiting_user: [CirclePause, "status.waiting_user"],
  waiting_blocked: [CircleAlert, "after.statusBlocked"],
  unknown: [CircleHelp, "status.unknown"],
  waiting: [Clock, "after.statusWaiting"],
  queued: [Clock, "status.queued"],
  paused: [CirclePause, "status.paused"],
  unread: [null, "chat.topicStatus.unread"],
} as const;

export function MasterStatus({ status }: { status: MasterChatStatus }) {
  const { t } = useTranslation();
  const [Icon, key] = indicators[status];
  const label = t(key);
  return (
    <span
      className="master-chat-status"
      data-status={status}
      title={label}
      aria-label={label}
      role="status"
    >
      {Icon ? (
        <Icon aria-hidden="true" />
      ) : (
        <span className="agent-unread" aria-hidden="true" />
      )}
      <span className="truncate">{label}</span>
    </span>
  );
}
