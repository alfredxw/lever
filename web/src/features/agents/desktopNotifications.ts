import {
  isDesktopApp,
  desktopRuntime,
  type NotificationTarget,
} from "../../api/desktop.ts";
import type { Conversation, Event, Overview, Request, Run } from "@/api/types.gen";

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

type TrackedRunMeta = Pick<
  Run,
  | "id"
  | "status"
  | "sessionId"
  | "chatId"
  | "agentId"
  | "quiet"
  | "quietFailure"
  | "autoWakeReceipt"
  | "customNotified"
  | "superseded"
  | "unreadSequence"
>;

function isConversationRunAlreadyRead(
  conv: Pick<Conversation, "readSequence" | "readAhead"> | undefined,
  unreadSequence: number | undefined,
): boolean {
  if (!conv || !unreadSequence || unreadSequence <= 0) return false;
  if ((conv.readSequence ?? 0) >= unreadSequence) return true;
  return Boolean(
    conv.readAhead?.some(
      (range) => range.after < unreadSequence && unreadSequence <= range.through,
    ),
  );
}

export type OverviewNotificationSnapshot = Pick<
  Overview,
  "requests" | "runs" | "conversations" | "chats"
>;

export interface AgentNotificationTracker {
  observeEvent: (event: Event) => void;
  observeOverview: (overview: OverviewNotificationSnapshot | undefined) => void;
}

function buildRequestNotice(
  request: Request,
  conversation: Pick<Conversation, "id" | "chatId" | "agentId" | "kind" | "title"> | undefined,
  fallbackAgentId: string | undefined,
  nodeId: string | undefined,
): AgentNotice | null {
  const agentId = conversation?.agentId ?? fallbackAgentId;
  const chatId = conversation?.chatId || request.chatId;
  if (!agentId || !chatId) return null;
  const kind: AgentNotice["kind"] =
    request.kind === "approval" ? "approval" : "input";
  return {
    id: request.id,
    kind,
    agentId,
    requestId: request.id,
    requestTitle: request.title?.trim() || undefined,
    requestDetail: request.detail?.trim() || undefined,
    requestHasCustomOptions: Boolean(request.options?.length),
    nodeId,
    sessionTitle: conversation?.title?.trim() || undefined,
    target: {
      kind: "inbox",
      chatId,
      topicId: conversation?.kind === "topic" ? conversation.id : undefined,
      runId: request.runId,
      requestId: request.id,
      nodeId,
    },
  };
}

export function createAgentNotificationTracker(options: {
  deliver: (notice: AgentNotice) => void;
  onDismissRequest?: (requestId: string) => void;
  defaultNodeId?: string;
}): AgentNotificationTracker {
  const { deliver, onDismissRequest, defaultNodeId } = options;
  const seen = new Set<string>();
  const activeRequestIds = new Set<string>();
  const knownRuns = new Map<string, TrackedRunMeta>();
  const knownConversations = new Map<string, Conversation>();
  let initialized = false;

  const rememberRun = (run: TrackedRunMeta) => {
    if (knownRuns.has(run.id)) {
      knownRuns.delete(run.id);
    } else if (knownRuns.size >= 512) {
      const oldest = knownRuns.keys().next().value;
      if (oldest !== undefined) knownRuns.delete(oldest);
    }
    knownRuns.set(run.id, run);
  };

  const deliverOnce = (notice: AgentNotice | null) => {
    if (!notice || seen.has(notice.id)) return;
    seen.add(notice.id);
    if (notice.requestId) {
      activeRequestIds.add(notice.requestId);
    }
    deliver(notice);
  };

  const observeEvent = (event: Event) => {
    if (event.conversation) {
      knownConversations.set(event.conversation.id, event.conversation);
    }
    const { conversation, request, run } = event;

    if (event.type === "request" && request) {
      if (request.status !== "pending") {
        activeRequestIds.delete(request.id);
        onDismissRequest?.(request.id);
        return;
      }
      const conv = conversation ?? knownConversations.get(request.sessionId);
      const nodeId = request.nodeId || event.nodeId || defaultNodeId || undefined;
      deliverOnce(buildRequestNotice(request, conv, event.agentId, nodeId));
      return;
    }

    if (event.type === "run" && run) {
      rememberRun(run);
      if (!conversation) return;
      if (
        !run.superseded &&
        ((!run.quiet &&
          !run.customNotified &&
          !run.autoWakeReceipt &&
          run.status === "completed" &&
          !isConversationRunAlreadyRead(conversation, run.unreadSequence)) ||
          (!run.quietFailure &&
            !run.autoWakeReceipt &&
            run.status === "failed") ||
          (run.quiet && run.status === "unknown"))
      ) {
        const id = run.status === "unknown" ? run.id + ":unknown" : run.id;
        const nodeId = event.nodeId || defaultNodeId || undefined;
        deliverOnce({
          id,
          kind: run.status,
          agentId: conversation.agentId,
          nodeId,
          sessionTitle: conversation.title?.trim() || undefined,
          target: {
            kind: "chat",
            chatId: conversation.chatId,
            topicId:
              conversation.kind === "topic" ? conversation.id : undefined,
            runId: run.id,
            nodeId,
          },
        });
      }
      return;
    }

    // Background chats are only subscribed to `:overview`, which strips full
    // `event.run` payloads and delivers `runId` + `runStatus` + `conversation`.
    if (event.type === "run" && !run && event.runId && event.runStatus) {
      const status = event.runStatus;
      if (status !== "completed" && status !== "failed" && status !== "unknown") {
        return;
      }
      const prevRun = knownRuns.get(event.runId);
      const conv =
        conversation ??
        (event.sessionId ? knownConversations.get(event.sessionId) : undefined);
      if (prevRun?.superseded) return;
      if (
        status === "completed" &&
        (prevRun?.quiet ||
          prevRun?.customNotified ||
          prevRun?.autoWakeReceipt ||
          conv?.backgroundOnly ||
          isConversationRunAlreadyRead(conv, prevRun?.unreadSequence))
      ) {
        return;
      }
      if (status === "failed" && (prevRun?.quietFailure || prevRun?.autoWakeReceipt)) return;
      if (status === "unknown" && !prevRun?.quiet) return;

      const agentId = conv?.agentId ?? event.agentId ?? prevRun?.agentId;
      const chatId = conv?.chatId ?? event.chatId ?? prevRun?.chatId;
      if (!agentId || !chatId) return;
      const id = status === "unknown" ? event.runId + ":unknown" : event.runId;
      const nodeId = event.nodeId || defaultNodeId || undefined;
      deliverOnce({
        id,
        kind: status,
        agentId,
        nodeId,
        sessionTitle: conv?.title?.trim() || undefined,
        target: {
          kind: "chat",
          chatId,
          topicId: conv?.kind === "topic" ? conv.id : undefined,
          runId: event.runId,
          nodeId,
        },
      });
    }
  };

  const observeOverview = (
    overview: OverviewNotificationSnapshot | undefined,
  ) => {
    if (!overview) return;
    for (const conv of overview.conversations) {
      knownConversations.set(conv.id, conv);
    }
    for (const run of overview.runs) {
      rememberRun(run);
    }
    const pendingRequests = overview.requests.filter(
      (req) => req.status === "pending",
    );
    const pendingIds = new Set(pendingRequests.map((req) => req.id));

    if (!initialized) {
      initialized = true;
      for (const reqId of pendingIds) {
        seen.add(reqId);
        activeRequestIds.add(reqId);
      }
      for (const run of overview.runs) {
        if (run.status === "unknown" && run.quiet && !run.superseded) {
          seen.add(run.id + ":unknown");
        }
      }
      return;
    }

    const convById = new Map(
      overview.conversations.map((conv) => [conv.id, conv]),
    );
    const chatAgentById = new Map(
      overview.chats.map((chat) => [chat.id, chat.agentId]),
    );

    for (const req of pendingRequests) {
      if (seen.has(req.id)) continue;
      const conv = convById.get(req.sessionId);
      const nodeId = req.nodeId || defaultNodeId || undefined;
      deliverOnce(
        buildRequestNotice(
          req,
          conv,
          chatAgentById.get(req.chatId),
          nodeId,
        ),
      );
    }

    for (const run of overview.runs) {
      if (run.status === "unknown" && run.quiet && !run.superseded) {
        const id = run.id + ":unknown";
        if (seen.has(id)) continue;
        const conv = convById.get(run.sessionId);
        const agentId = conv?.agentId ?? run.agentId;
        const chatId = conv?.chatId ?? run.chatId;
        if (!agentId || !chatId) continue;
        const nodeId = defaultNodeId || undefined;
        deliverOnce({
          id,
          kind: "unknown",
          agentId,
          nodeId,
          sessionTitle: conv?.title?.trim() || undefined,
          target: {
            kind: "chat",
            chatId,
            topicId: conv?.kind === "topic" ? conv.id : undefined,
            runId: run.id,
            nodeId,
          },
        });
      }
    }

    for (const prevReqId of [...activeRequestIds]) {
      if (!pendingIds.has(prevReqId)) {
        activeRequestIds.delete(prevReqId);
        onDismissRequest?.(prevReqId);
      }
    }
    for (const reqId of pendingIds) {
      activeRequestIds.add(reqId);
    }
  };

  return { observeEvent, observeOverview };
}

export function observeAgentNotifications(
  deliver: (notice: AgentNotice) => void,
  defaultNodeId?: string,
) {
  const tracker = createAgentNotificationTracker({ deliver, defaultNodeId });
  return tracker.observeEvent;
}
