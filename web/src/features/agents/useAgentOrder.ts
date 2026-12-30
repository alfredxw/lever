import {
  createContext,
  useCallback,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import { useTranslation } from "react-i18next";
import {
  agentAddressKey,
  type HostId,
  type HostRegistry,
  type HostRuntime,
} from "@/api/hostContext";
import type { NodeDescriptor } from "@/api/hub.gen";
import type { Agent } from "@/api/types.gen";
import {
  visibleActivityRun,
  type WorkbenchOverview,
} from "@/components/workbench/workbenchOverview";
import {
  conversationDraftKey,
  hasConversationDraft,
  draftChatId,
} from "@/features/chat/composerDraft";
import {
  applyDefaultPinnedMigration,
  parseStringList,
  sortAgentDirectoryRows,
  toggleListKey,
  type AgentDirectorySort,
} from "@/features/nodes/hostScopeLogic";
import { reorderTieredItems } from "@/features/tasks/worksOrganizationModel";

export type AgentSort = AgentDirectorySort;

const collatorCache = new Map<string, Intl.Collator>();
function getNameCollator(language: string): Intl.Collator {
  let cached = collatorCache.get(language);
  if (!cached) {
    cached = new Intl.Collator(language, {
      numeric: true,
      sensitivity: "base",
    });
    collatorCache.set(language, cached);
  }
  return cached;
}

const AGENT_SORT_STORAGE_KEY = "lever:agent-sort";
const AGENT_ORDER_STORAGE_KEY = "lever:agent-order";
const AGENT_VIEW_STORAGE_KEY = "lever:agent-view";
const PINNED_STORAGE_KEY = "lever:agent-pinned";
const MASTER_DEFAULT_PIN_MIGRATED_KEY = "lever:master-pinned-migrated";
const HIDDEN_STORAGE_KEY = "lever:agent-hidden";
const PINNED_ONLY_STORAGE_KEY = "lever:agent-pinned-only";
const GROUP_DEVICE_STORAGE_KEY = "lever:agent-group-device";
const COLLAPSED_DEVICES_STORAGE_KEY = "lever:agent-collapsed-devices";

const AGENT_SIDEBAR_STORAGE_KEYS = new Set([
  AGENT_SORT_STORAGE_KEY,
  AGENT_ORDER_STORAGE_KEY,
  AGENT_VIEW_STORAGE_KEY,
  PINNED_STORAGE_KEY,
  HIDDEN_STORAGE_KEY,
  PINNED_ONLY_STORAGE_KEY,
  GROUP_DEVICE_STORAGE_KEY,
  COLLAPSED_DEVICES_STORAGE_KEY,
]);

function readStringBoolMap(key: string): Record<string, boolean> {
  try {
    const raw: unknown = JSON.parse(localStorage.getItem(key) ?? "{}");
    if (!raw || typeof raw !== "object" || Array.isArray(raw)) return {};
    const out: Record<string, boolean> = {};
    for (const [k, v] of Object.entries(raw as Record<string, unknown>)) {
      if (v === true) out[k] = true;
    }
    return out;
  } catch {
    return {};
  }
}

type AgentSidebarSettings = {
  sort: AgentSort;
  manualOrder: string[];
  filter: "recent" | "all";
  pinnedAgents: string[];
  hiddenAgents: string[];
  pinnedOnly: boolean;
  groupByDevice: boolean;
  collapsedDevices: Record<string, boolean>;
};

function readAgentSidebarSettings(): AgentSidebarSettings {
  const saved = localStorage.getItem(AGENT_SORT_STORAGE_KEY);
  return {
    sort: saved === "name" || saved === "manual" ? saved : "recent",
    manualOrder: readOrder(),
    filter:
      localStorage.getItem(AGENT_VIEW_STORAGE_KEY) === "recent"
        ? "recent"
        : "all",
    pinnedAgents: parseStringList(localStorage.getItem(PINNED_STORAGE_KEY)),
    hiddenAgents: parseStringList(localStorage.getItem(HIDDEN_STORAGE_KEY)),
    pinnedOnly: localStorage.getItem(PINNED_ONLY_STORAGE_KEY) === "1",
    groupByDevice: localStorage.getItem(GROUP_DEVICE_STORAGE_KEY) === "1",
    collapsedDevices: readStringBoolMap(COLLAPSED_DEVICES_STORAGE_KEY),
  };
}

function sameStringList(a: readonly string[], b: readonly string[]): boolean {
  return a.length === b.length && a.every((v, i) => v === b[i]);
}

function sameBoolMap(
  a: Record<string, boolean>,
  b: Record<string, boolean>,
): boolean {
  const aKeys = Object.keys(a);
  const bKeys = Object.keys(b);
  return (
    aKeys.length === bKeys.length && aKeys.every((key) => a[key] === b[key])
  );
}

function sameAgentSidebarSettings(
  a: AgentSidebarSettings,
  b: AgentSidebarSettings,
): boolean {
  return (
    a.sort === b.sort &&
    a.filter === b.filter &&
    a.pinnedOnly === b.pinnedOnly &&
    a.groupByDevice === b.groupByDevice &&
    sameStringList(a.manualOrder, b.manualOrder) &&
    sameStringList(a.pinnedAgents, b.pinnedAgents) &&
    sameStringList(a.hiddenAgents, b.hiddenAgents) &&
    sameBoolMap(a.collapsedDevices, b.collapsedDevices)
  );
}

export function createAgentSidebarState() {
  const listeners = new Set<() => void>();
  let settings: AgentSidebarSettings = readAgentSidebarSettings();
  let storageAttached = false;

  const onStorage = (event: StorageEvent) => {
    if (event.storageArea && event.storageArea !== localStorage) return;
    if (event.key !== null && !AGENT_SIDEBAR_STORAGE_KEYS.has(event.key)) {
      return;
    }
    const next = readAgentSidebarSettings();
    if (sameAgentSidebarSettings(settings, next)) return;
    settings = next;
    for (const listener of listeners) listener();
  };

  function update(change: Partial<AgentSidebarSettings>) {
    settings = { ...settings, ...change };
    for (const listener of listeners) listener();
  }
  return {
    subscribe(listener: () => void) {
      listeners.add(listener);
      if (!storageAttached && typeof window !== "undefined") {
        storageAttached = true;
        window.addEventListener("storage", onStorage);
      }
      return () => {
        listeners.delete(listener);
        if (listeners.size === 0 && storageAttached && typeof window !== "undefined") {
          storageAttached = false;
          window.removeEventListener("storage", onStorage);
        }
      };
    },
    getSnapshot: () => settings,
    setSort(sort: AgentSort, manualOrder = settings.manualOrder) {
      localStorage.setItem(AGENT_SORT_STORAGE_KEY, sort);
      if (manualOrder !== settings.manualOrder)
        localStorage.setItem(AGENT_ORDER_STORAGE_KEY, JSON.stringify(manualOrder));
      update({ sort, manualOrder });
    },
    setFilter(filter: "recent" | "all") {
      if (filter === settings.filter) return;
      localStorage.setItem(AGENT_VIEW_STORAGE_KEY, filter);
      update({ filter });
    },
    togglePinAgent(key: string) {
      const next = toggleListKey(settings.pinnedAgents, key, true);
      if (next.length) {
        localStorage.setItem(PINNED_STORAGE_KEY, JSON.stringify(next));
      } else {
        localStorage.removeItem(PINNED_STORAGE_KEY);
      }
      const pinnedOnly = next.length === 0 ? false : settings.pinnedOnly;
      if (!pinnedOnly) localStorage.removeItem(PINNED_ONLY_STORAGE_KEY);
      update({ pinnedAgents: next, pinnedOnly });
    },
    setPinnedAgents(next: string[]) {
      if (sameStringList(settings.pinnedAgents, next)) return;
      if (next.length) {
        localStorage.setItem(PINNED_STORAGE_KEY, JSON.stringify(next));
      } else {
        localStorage.removeItem(PINNED_STORAGE_KEY);
      }
      const pinnedOnly = next.length === 0 ? false : settings.pinnedOnly;
      if (!pinnedOnly) localStorage.removeItem(PINNED_ONLY_STORAGE_KEY);
      update({ pinnedAgents: next, pinnedOnly });
    },
    ensureDefaultPinned(key: string) {
      if (!key || typeof localStorage === "undefined") return;
      const alreadyMigrated =
        localStorage.getItem(MASTER_DEFAULT_PIN_MIGRATED_KEY) === "1";
      const result = applyDefaultPinnedMigration(
        settings.pinnedAgents,
        settings.hiddenAgents,
        key,
        alreadyMigrated,
      );
      if (!alreadyMigrated) {
        localStorage.setItem(MASTER_DEFAULT_PIN_MIGRATED_KEY, "1");
      }
      if (!result.changed) return;
      localStorage.setItem(
        PINNED_STORAGE_KEY,
        JSON.stringify(result.pinnedKeys),
      );
      update({ pinnedAgents: result.pinnedKeys });
    },
    hideAgent(key: string) {
      if (settings.hiddenAgents.includes(key)) return;
      const next = [...settings.hiddenAgents, key];
      localStorage.setItem(HIDDEN_STORAGE_KEY, JSON.stringify(next));
      update({ hiddenAgents: next });
    },
    unhideAgent(key: string) {
      if (!settings.hiddenAgents.includes(key)) return;
      const next = settings.hiddenAgents.filter((item) => item !== key);
      if (next.length) {
        localStorage.setItem(HIDDEN_STORAGE_KEY, JSON.stringify(next));
      } else {
        localStorage.removeItem(HIDDEN_STORAGE_KEY);
      }
      update({ hiddenAgents: next });
    },
    unhideAgents(keys?: readonly string[]) {
      const next = keys?.length
        ? settings.hiddenAgents.filter((item) => !keys.includes(item))
        : [];
      if (next.length === settings.hiddenAgents.length) return;
      if (next.length) {
        localStorage.setItem(HIDDEN_STORAGE_KEY, JSON.stringify(next));
      } else {
        localStorage.removeItem(HIDDEN_STORAGE_KEY);
      }
      update({ hiddenAgents: next });
    },
    setPinnedOnly(pinnedOnly: boolean) {
      if (pinnedOnly === settings.pinnedOnly) return;
      if (pinnedOnly) localStorage.setItem(PINNED_ONLY_STORAGE_KEY, "1");
      else localStorage.removeItem(PINNED_ONLY_STORAGE_KEY);
      update({ pinnedOnly });
    },
    setGroupByDevice(groupByDevice: boolean) {
      if (groupByDevice === settings.groupByDevice) return;
      if (groupByDevice) localStorage.setItem(GROUP_DEVICE_STORAGE_KEY, "1");
      else localStorage.removeItem(GROUP_DEVICE_STORAGE_KEY);
      update({ groupByDevice });
    },
    toggleDeviceCollapsed(hostId: string) {
      const next = { ...settings.collapsedDevices };
      if (next[hostId]) delete next[hostId];
      else next[hostId] = true;
      if (Object.keys(next).length) {
        localStorage.setItem(
          COLLAPSED_DEVICES_STORAGE_KEY,
          JSON.stringify(next),
        );
      } else {
        localStorage.removeItem(COLLAPSED_DEVICES_STORAGE_KEY);
      }
      update({ collapsedDevices: next });
    },
    expanded: new Map<string, boolean>(),
    scroll: new Map<string, number>(),
  };
}
export type AgentSidebarState = ReturnType<typeof createAgentSidebarState>;

const noAgents: Agent[] = [];

export type DirectoryRow = {
  key: string;
  hostId: HostId;
  host: HostRuntime;
  agent: Agent;
  node?: NodeDescriptor;
  overview?: WorkbenchOverview;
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
  registry: HostRegistry,
  activitiesByHost: ReadonlyMap<HostId, WorkbenchOverview>,
  draftActivityByHost: ReadonlyMap<HostId, ReadonlyMap<string, number>>,
  sharedSidebar?: AgentSidebarState,
) {
  const { i18n } = useTranslation();

  const [sidebar] = useState(() => sharedSidebar ?? createAgentSidebarState());
  const {
    sort,
    manualOrder,
    filter,
    pinnedAgents,
    hiddenAgents,
    pinnedOnly,
    groupByDevice,
    collapsedDevices,
  } = useSyncExternalStore(sidebar.subscribe, sidebar.getSnapshot);

  const pinnedSet = useMemo(() => new Set(pinnedAgents), [pinnedAgents]);
  const hiddenSet = useMemo(() => new Set(hiddenAgents), [hiddenAgents]);

  const rows = useMemo(() => {
    const result: DirectoryRow[] = [];
    for (const host of registry.hosts) {
      const overview = activitiesByHost.get(host.id);
      if (!overview?.agents?.length) continue;
      const drafts = draftActivityByHost.get(host.id);
      const recordDraft = (row: DirectoryRow, key: string) => {
        const time = drafts?.get(key);
        if (time !== undefined) {
          row.lastActivity = Math.max(row.lastActivity, time);
        }
      };
      const byId = new Map<string, DirectoryRow>();
      for (const agent of overview.agents) {
        const row: DirectoryRow = {
          key: agentAddressKey(host.id, agent.id),
          hostId: host.id,
          host,
          agent,
          node: host.isRemote ? host.node : undefined,
          overview,
          lastActivity: Date.parse(agent.createdAt) || 0,
        };
        recordDraft(row, draftChatId(agent.id));
        byId.set(agent.id, row);
        result.push(row);
      }

      const requests = overview.requests.filter(
        (req) => req.status === "pending",
      );
      const visibleSessions = new Set(requests.map((req) => req.sessionId));
      for (const run of overview.runs) {
        if (!visibleActivityRun(run, overview.delegationSettings)) continue;
        visibleSessions.add(run.sessionId);
      }
      const backgroundChats = new Set<string>();
      const visibleChats = new Set<string>();
      for (const item of overview.conversations) {
        const row = byId.get(item.agentId);
        if (!row) continue;
        const key = conversationDraftKey(item);
        recordDraft(row, item.id);
        if (key !== item.id) recordDraft(row, key);
        if (
          item.backgroundOnly &&
          !item.pinnedAt &&
          !visibleSessions.has(item.id) &&
          !hasConversationDraft(drafts, item)
        ) {
          backgroundChats.add(item.chatId);
          continue;
        }
        visibleChats.add(item.chatId);
        row.lastActivity = Math.max(
          row.lastActivity,
          Date.parse(item.messageAt) || 0,
          Date.parse(item.finishedAt ?? "") || 0,
        );
      }
      for (const chat of overview.chats) {
        const row = byId.get(chat.agentId);
        if (!row) continue;
        recordDraft(row, chat.id);
        if (
          chat.source &&
          chat.source !== "user" &&
          backgroundChats.has(chat.id) &&
          !visibleChats.has(chat.id) &&
          !drafts?.has(chat.id)
        ) {
          continue;
        }
        row.lastActivity = Math.max(
          row.lastActivity,
          Date.parse(chat.updatedAt) || 0,
        );
      }
    }

    const collator = getNameCollator(i18n.language);
    return sortAgentDirectoryRows(result, {
      sort,
      pinnedKeys: pinnedAgents,
      manualOrder,
      compareText: (a, b) => collator.compare(a, b),
    });
  }, [
    registry.hosts,
    activitiesByHost,
    draftActivityByHost,
    manualOrder,
    pinnedAgents,
    sort,
    i18n.language,
  ]);

  const prevAgentsByHostRef = useRef<Map<HostId, Agent[]>>(new Map());
  const agentsByHost = useMemo(() => {
    const map = new Map<HostId, Agent[]>();
    for (const row of rows) {
      let list = map.get(row.hostId);
      if (!list) {
        list = [];
        map.set(row.hostId, list);
      }
      list.push(row.agent);
    }
    const prevMap = prevAgentsByHostRef.current;
    let allSame = map.size === prevMap.size;
    for (const [hostId, list] of map) {
      const prev = prevMap.get(hostId);
      if (
        prev &&
        prev.length === list.length &&
        list.every((agent, idx) => prev[idx] === agent)
      ) {
        map.set(hostId, prev);
      } else {
        allSame = false;
      }
    }
    if (allSame) return prevMap;
    prevAgentsByHostRef.current = map;
    return map;
  }, [rows]);

  const agentsForHost = useCallback(
    (hostId: HostId): readonly Agent[] => agentsByHost.get(hostId) ?? noAgents,
    [agentsByHost],
  );

  const moveAgentRef = useRef({
    rows,
    manualOrder,
    pinnedAgents,
    pinnedSet,
    setSort: sidebar.setSort,
    setPinnedAgents: sidebar.setPinnedAgents,
  });
  moveAgentRef.current = {
    rows,
    manualOrder,
    pinnedAgents,
    pinnedSet,
    setSort: sidebar.setSort,
    setPinnedAgents: sidebar.setPinnedAgents,
  };
  const moveAgent = useCallback(
    (id: string, overId: string, visible: DirectoryRow[]) => {
      if (id === overId) return;
      const {
        rows: currentRows,
        manualOrder: currentManualOrder,
        pinnedAgents: currentPinnedAgents,
        pinnedSet: currentPinnedSet,
        setSort,
        setPinnedAgents,
      } = moveAgentRef.current;
      const currentUnpinnedKeys = currentRows
        .filter((row) => !currentPinnedSet.has(row.key))
        .map((row) => row.key);
      const present = new Set(currentUnpinnedKeys);
      const baseUnpinnedOrder = [
        ...currentUnpinnedKeys,
        ...currentManualOrder.filter(
          (key) => !currentPinnedSet.has(key) && !present.has(key),
        ),
      ];
      const next = reorderTieredItems({
        visibleIds: visible.map((row) => row.key),
        activeId: id,
        overId,
        pinnedIds: currentPinnedAgents,
        customOrder: baseUnpinnedOrder,
      });
      if (!next.changed) return;
      if (currentPinnedSet.has(id)) {
        setPinnedAgents(next.pinnedIds);
        return;
      }
      setSort("manual", next.customOrder);
    },
    [],
  );

  return useMemo(
    () => ({
      rows,
      agentsForHost,
      sort,
      setSort: sidebar.setSort,
      filter,
      setFilter: sidebar.setFilter,
      pinnedAgents,
      pinnedSet,
      togglePinAgent: sidebar.togglePinAgent,
      ensureDefaultPinned: sidebar.ensureDefaultPinned,
      hiddenAgents,
      hiddenSet,
      hideAgent: sidebar.hideAgent,
      unhideAgent: sidebar.unhideAgent,
      unhideAgents: sidebar.unhideAgents,
      pinnedOnly,
      setPinnedOnly: sidebar.setPinnedOnly,
      groupByDevice,
      setGroupByDevice: sidebar.setGroupByDevice,
      collapsedDevices,
      toggleDeviceCollapsed: sidebar.toggleDeviceCollapsed,
      moveAgent,
      sidebar,
    }),
    [
      rows,
      agentsForHost,
      sort,
      filter,
      pinnedAgents,
      pinnedSet,
      hiddenAgents,
      hiddenSet,
      pinnedOnly,
      groupByDevice,
      collapsedDevices,
      moveAgent,
      sidebar,
    ],
  );
}
