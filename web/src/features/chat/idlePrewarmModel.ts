import type { WorkbenchOverview } from "../../components/workbench/workbenchOverview.ts";
import {
  preferredAgentChat,
  preferredMainChat,
} from "../../components/workbench/chatHistoryModel.ts";
import {
  hasSidebarActivity,
  isConversationCleared,
} from "../agents/autoClear.ts";

export type PrewarmCandidate =
  | { kind: "chat"; chatId: string }
  | { kind: "topic"; sessionId: string; chatId: string };

const MAX_PREWARM_AGENTS = 10;
const MAX_PREWARM_TOPICS_PER_AGENT = 6;

/**
 * Selects bounded, high-probability local conversations to warm during idle
 * periods: active topics of the currently selected local Agent first (for
 * same-agent topic switching), followed by canonical main Chats of other
 * visible unarchived local Agents (for cross-agent switching).
 */
export function selectLocalPrewarmCandidates({
  overview,
  selectedAgentId,
  orderedAgentIds,
  clearedCursors,
}: {
  overview: WorkbenchOverview | undefined;
  selectedAgentId?: string;
  orderedAgentIds: readonly string[];
  clearedCursors?: Readonly<Record<string, number>>;
}): PrewarmCandidate[] {
  if (!overview) return [];
  const out: PrewarmCandidate[] = [];
  const seenChats = new Set<string>();
  const seenTopics = new Set<string>();

  const pushTopic = (sessionId: string, chatId: string) => {
    if (!sessionId || !chatId || seenTopics.has(sessionId)) return;
    seenTopics.add(sessionId);
    out.push({ kind: "topic", sessionId, chatId });
  };
  const pushChat = (chatId: string) => {
    if (!chatId || seenChats.has(chatId)) return;
    seenChats.add(chatId);
    out.push({ kind: "chat", chatId });
  };

  // 1. Current local Agent's visible active topics (most recently active first).
  if (selectedAgentId) {
    const mainChat = preferredMainChat(overview, selectedAgentId);
    const agentTopics = overview.conversations
      .filter((conv) => {
        if (conv.agentId !== selectedAgentId) return false;
        if (conv.kind === "main" && conv.chatId === mainChat?.id) return false;
        if (!hasSidebarActivity(conv)) return false;
        const cleared =
          clearedCursors && Object.hasOwn(clearedCursors, conv.id)
            ? clearedCursors[conv.id]
            : (conv.clearedSequence ?? 0);
        return !isConversationCleared(conv, cleared);
      })
      .sort(
        (a, b) =>
          (Date.parse(b.messageAt || b.finishedAt || "") || 0) -
          (Date.parse(a.messageAt || a.finishedAt || "") || 0),
      );
    for (const conv of agentTopics.slice(0, MAX_PREWARM_TOPICS_PER_AGENT)) {
      pushTopic(conv.id, conv.chatId);
    }
  }

  // 2. Visible unarchived local Agents' canonical/preferred main Chats.
  const agentsById = new Map(overview.agents.map((a) => [a.id, a]));
  const ids = orderedAgentIds.length
    ? orderedAgentIds
    : overview.agents.map((a) => a.id);
  let warmedAgents = 0;
  for (const id of ids) {
    if (warmedAgents >= MAX_PREWARM_AGENTS) break;
    if (id === selectedAgentId) continue;
    const agent = agentsById.get(id);
    if (!agent || agent.archived) continue;
    const chat =
      preferredMainChat(overview, id) ?? preferredAgentChat(overview.chats, id);
    if (!chat) continue;
    pushChat(chat.id);
    warmedAgents++;
  }

  return out;
}
