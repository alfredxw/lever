import { createContext, useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { arrayMove } from "@dnd-kit/sortable";
import type { Agent, Overview } from "@/api/types.gen";
import type { WorkbenchOverview } from "@/components/workbench/workbenchOverview";
import {
  conversationDraftKey,
  draftChatId,
} from "@/features/chat/composerDraft";
import type { NodeDescriptor } from "@/api/hub.gen";
import { nodeAgentKey, type NodeOverview } from "@/features/nodes/nodes";

export type AgentSort = "recent" | "name" | "manual";

// Stored on the shell so changing the active transport doesn't reset the list.
export function createAgentSidebarState() {
  return {
    expanded: new Map<string, boolean>(),
    scroll: new Map<string, number>(),
  };
}
export type AgentSidebarState = ReturnType<typeof createAgentSidebarState>;

const noAgents: Agent[] = [];
export type DirectoryRow = {
  key: string;
  agent: Agent;
  node?: NodeDescriptor;
  // Only inactive workspaces need a snapshot. Their actions must switch transport first.
  snapshot?: {
    chats: Overview["chats"];
    conversations: Overview["conversations"];
    waiting: number;
    working: number;
  };
  lastActivity: number;
};
export const AgentOrderContext = createContext<readonly Agent[]>(noAgents);

function readOrder(): string[] {
  try {
    const saved: unknown = JSON.parse(
      localStorage.getItem("lever:agent-order") ?? "[]",
    );
    return Array.isArray(saved)
      ? saved.filter((id) => typeof id === "string")
      : [];
  } catch {
    return [];
  }
}

export function useAgentOrder(
  activity: WorkbenchOverview | undefined,
  draftActivity: ReadonlyMap<string, number> | undefined,
  nodes: NodeOverview[],
  activeNode?: NodeDescriptor | null,
  local?: Overview,
) {
  const { i18n } = useTranslation();

  const [sort, setSort] = useState<AgentSort>(() => {
    const saved = localStorage.getItem("lever:agent-sort");
    return saved === "name" || saved === "manual" ? saved : "recent";
  });
  const [manualOrder, setManualOrder] = useState(readOrder);
  useEffect(() => localStorage.setItem("lever:agent-sort", sort), [sort]);
  useEffect(
    () =>
      localStorage.setItem("lever:agent-order", JSON.stringify(manualOrder)),
    [manualOrder],
  );

  const rows = useMemo(() => {
    const result: DirectoryRow[] = [];
    function append(
      source: WorkbenchOverview | NodeOverview | Overview | undefined,
      node?: NodeDescriptor,
      inactive = false,
    ) {
      if (!source?.agents?.length) return;
      const snapshot = inactive ? source : undefined;
      const drafts = inactive ? undefined : draftActivity;
      const byId = new Map<string, DirectoryRow>();
      for (const agent of source.agents) {
        const row: DirectoryRow = {
          agent,
          node,
          snapshot: snapshot
            ? { chats: [], conversations: [], waiting: 0, working: 0 }
            : undefined,
          key: node ? nodeAgentKey(node.nodeId, agent.id) : agent.id,
          lastActivity: Math.max(
            Date.parse(agent.createdAt) || 0,
            drafts?.get(draftChatId(agent.id)) ?? 0,
          ),
        };
        byId.set(agent.id, row);
        result.push(row);
      }
      const pending = new Set(
        snapshot?.requests
          ?.filter((req) => req.status === "pending")
          .map((req) => req.chatId),
      );
      for (const run of snapshot?.runs ?? []) {
        const info = byId.get(run.agentId)?.snapshot;
        if (!info) continue;
        if (run.status === "waiting_user") pending.add(run.chatId);
        if (run.status === "running" || run.status === "starting")
          info.working++;
      }
      for (const chat of source.chats ?? []) {
        const row = byId.get(chat.agentId);
        if (row?.snapshot) {
          row.snapshot.chats.push(chat);
          if (pending.has(chat.id)) row.snapshot.waiting++;
        }
        if (row)
          row.lastActivity = Math.max(
            row.lastActivity,
            Date.parse(chat.updatedAt) || 0,
            drafts?.get(chat.id) ?? 0,
          );
      }
      for (const item of source.conversations ?? []) {
        const row = byId.get(item.agentId);
        row?.snapshot?.conversations.push(item);
        if (row)
          row.lastActivity = Math.max(
            row.lastActivity,
            Date.parse(item.messageAt) || 0,
            Date.parse(item.finishedAt ?? "") || 0,
            drafts?.get(conversationDraftKey(item)) ?? 0,
          );
      }
    }
    // Keep the same tie order before and after a workbench switch.
    if (activeNode) append(local, undefined, true);
    else append(activity ?? local, undefined, !activity);
    for (const entry of nodes) {
      if (entry.node.nodeId === activeNode?.nodeId && activity)
        append(activity, entry.node);
      else append(entry, entry.node, true);
    }
    const positions = new Map(manualOrder.map((id, index) => [id, index]));
    const position = (id: string) => positions.get(id) ?? manualOrder.length;
    const collator = new Intl.Collator(i18n.language, {
      numeric: true,
      sensitivity: "base",
    });
    return result.sort((a, b) =>
      sort === "manual"
        ? position(a.key) - position(b.key) ||
          (a.agent.createdAt ?? "").localeCompare(b.agent.createdAt ?? "") ||
          a.key.localeCompare(b.key)
        : (sort === "recent" ? b.lastActivity - a.lastActivity : 0) ||
          collator.compare(a.agent.name, b.agent.name),
    );
  }, [
    activity,
    nodes,
    activeNode,
    local,
    draftActivity,
    manualOrder,
    sort,
    i18n.language,
  ]);

  // The rest of the workbench can only use native IDs on its active transport.
  const agents = useMemo(
    () => rows.filter((row) => !row.snapshot).map((row) => row.agent),
    [rows],
  );

  function moveAgent(id: string, overId: string, visible: DirectoryRow[]) {
    if (id === overId) return;
    const base = visible.map((row) => row.key);
    const from = base.indexOf(id);
    const to = base.indexOf(overId);
    if (from < 0 || to < 0) return;
    const next = arrayMove(base, from, to);
    // Reorder only the visible slots, preserving other devices and archived Agents.
    const movable = new Set(base);
    let index = 0;
    const ordered = rows.map(({ key }) =>
      movable.has(key) ? next[index++] : key,
    );
    const present = new Set(ordered);
    setManualOrder([
      ...ordered,
      ...manualOrder.filter((key) => !present.has(key)),
    ]);
    setSort("manual");
  }

  return {
    agents,
    rows,
    sort,
    setSort,
    moveAgent,
    activeId: activeNode?.nodeId ?? "local",
  };
}
