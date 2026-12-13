import {
  isDesktopApp,
  desktopRuntime,
  type NotificationTarget,
} from "../../api/desktop.ts";
import type { Event } from "@/api/types.gen";

const platform = isDesktopApp() ? desktopRuntime().platform : undefined;
export const hasDesktopNotifications =
  platform === "darwin" || platform === "win32";

export type AgentNotice = {
  id: string;
  kind: "completed" | "failed" | "unknown" | "approval" | "input";
  agentId: string;
  requestId?: string;
  requestTitle?: string;
  requestDetail?: string;
  requestHasCustomOptions?: boolean;
  nodeId?: string;
  sessionTitle?: string;
  target: NotificationTarget;
};

export function isAttentionNoticeKind(kind: AgentNotice["kind"]): boolean {
  return kind === "approval" || kind === "input";
}

export function agentNoticeConversationKey(target: NotificationTarget): string {
  if ((target.kind !== "chat" && target.kind !== "inbox") || !target.chatId) {
    return "";
  }
  const base = `${target.chatId}:${target.topicId ?? "main"}`;
  return target.nodeId ? `${target.nodeId}:${base}` : base;
}

export function shouldShowInAppNotice(
  notice: Pick<AgentNotice, "kind">,
  options: {
    windowFocused: boolean;
    conversationVisible: boolean;
    desktopNotifications: boolean;
  },
): boolean {
  if (!options.windowFocused || options.conversationVisible) return false;
  return isAttentionNoticeKind(notice.kind) || options.desktopNotifications;
}

export function observeAgentNotifications(
  deliver: (notice: AgentNotice) => void,
  defaultNodeId?: string,
) {
  const seen = new Set<string>();
  return (event: Event) => {
    const { conversation, request, run } = event;
    if (!conversation) return;

    let id: string;
    let runId: string;
    let kind: AgentNotice["kind"];
    let requestId: string | undefined;
    let requestTitle: string | undefined;
    let requestDetail: string | undefined;
    let requestHasCustomOptions: boolean | undefined;
    let nodeId: string | undefined = defaultNodeId;
    if (event.type === "request" && request?.status === "pending") {
      id = request.id;
      runId = request.runId;
      requestId = request.id;
      requestTitle = request.title?.trim() || undefined;
      requestDetail = request.detail?.trim() || undefined;
      requestHasCustomOptions = Boolean(request.options?.length);
      nodeId = request.nodeId || event.nodeId || defaultNodeId || undefined;
      kind = request.kind === "approval" ? "approval" : "input";
    } else if (
      event.type === "run" &&
      run &&
      !run.superseded &&
      ((!run.quiet && !run.customNotified && run.status === "completed") ||
        (!run.quietFailure && run.status === "failed") ||
        (run.quiet && run.status === "unknown"))
    ) {
      id = run.status === "unknown" ? run.id + ":unknown" : run.id;
      runId = run.id;
      nodeId = event.nodeId || defaultNodeId || undefined;
      kind = run.status;
    } else {
      return;
    }

    // SSE events hydrate the latest snapshot, so several events can show the
    // same outcome or request. Remember it even if alerts are disabled now.
    if (seen.has(id)) return;
    seen.add(id);
    const isAttention = kind === "approval" || kind === "input";
    deliver({
      id,
      kind,
      agentId: conversation.agentId,
      requestId,
      requestTitle,
      requestDetail,
      requestHasCustomOptions,
      nodeId,
      sessionTitle: conversation.title?.trim() || undefined,
      target: {
        kind: isAttention ? "inbox" : "chat",
        chatId: conversation.chatId,
        topicId: conversation.kind === "topic" ? conversation.id : undefined,
        runId,
        requestId: isAttention ? requestId : undefined,
        nodeId,
      },
    });
  };
}
