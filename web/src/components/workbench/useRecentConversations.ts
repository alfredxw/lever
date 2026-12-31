import { useCallback, useLayoutEffect, useMemo, useRef, useState } from "react";
import type { WorkspaceTab } from "./useWorkspaces";

export const retainedConversationCount = 24;
type ConversationTab = WorkspaceTab & { kind: "chats" | "chat" | "topic" };
type ConversationPanel = { agentId: string; tab: ConversationTab };

export function isConversationTab(tab?: WorkspaceTab): tab is ConversationTab {
  return (
    tab?.kind === "chats" || tab?.kind === "chat" || tab?.kind === "topic"
  );
}

export function conversationRetentionKey(tab: WorkspaceTab): string {
  if (tab.kind !== "chats" && tab.kind !== "chat") return tab.id;
  let key = tab.id;
  if (tab.kind === "chats") {
    const scope =
      tab.chatMode === "all"
        ? "all"
        : tab.chatMode === "draft"
          ? "draft"
          : (tab.chatId || "all");
    key = `${key}:${scope}`;
  }
  return tab.expandedTopicId ? `${key}:topic:${tab.expandedTopicId}` : key;
}

function isRetainableConversationTab(tab?: WorkspaceTab): tab is ConversationTab {
  if (!isConversationTab(tab)) return false;
  if (tab.kind === "chats" && tab.chatMode === "draft") return false;
  return true;
}

export function useRecentConversations(
  agentId: string,
  main?: WorkspaceTab,
  side?: WorkspaceTab,
) {
  const mainConversation = isRetainableConversationTab(main) ? main : undefined;
  const sideConversation = isRetainableConversationTab(side) ? side : undefined;
  const recentRef = useRef<ConversationPanel[]>([]);
  const [version, setVersion] = useState(0);
  const recent = useMemo(() => {
    void version;
    const visible = [mainConversation, sideConversation].flatMap((tab) =>
      tab ? [{ agentId, tab }] : [],
    );
    const visibleKeys = new Set(
      visible.map((entry) => `${entry.agentId}:${conversationRetentionKey(entry.tab)}`),
    );
    return [
      ...visible,
      ...recentRef.current.filter(
        (entry) =>
          !visibleKeys.has(
            `${entry.agentId}:${conversationRetentionKey(entry.tab)}`,
          ),
      ),
    ].slice(0, retainedConversationCount);
  }, [agentId, mainConversation, sideConversation, version]);

  useLayoutEffect(() => {
    recentRef.current = recent;
  }, [recent]);

  const forgetClosed = useCallback(
    (
      targetAgentId: string,
      ids: ReadonlySet<string>,
      tabs: WorkspaceTab[],
    ) => {
      const hasConversation = tabs.some(
        (tab) => isConversationTab(tab) && !ids.has(tab.id),
      );
      const next = recentRef.current.filter(
        (entry) =>
          entry.agentId !== targetAgentId ||
          (hasConversation && !ids.has(entry.tab.id)),
      );
      if (next.length !== recentRef.current.length) {
        recentRef.current = next;
        setVersion((current) => current + 1);
      }
    },
    [],
  );

  return { recent, forgetClosed };
}
