import { useEffect, useEffectEvent, useRef, useState } from "react";
import type { FileSelection } from "@/features/files/filePaths";
import type {
  HostFileSource,
  SkillFileSource,
} from "@/features/files/fileSource";
import type { TabKind } from "./WorkspaceTabs";
import type { TurnSelection } from "@/features/diff/TurnChanges";
import type { DiffTarget } from "@/features/diff/useGitSummary";
import type { SharedConversationRef } from "@/features/chat/sharedConversations";

import {
  normalizeTerminalId,
  type TerminalLayout,
} from "@/features/terminal/terminalSession";
import {
  defaultOpenPane,
  moveWorkspaceTab,
  tabPane,
  type Pane,
} from "./workspacePanes";
import {
  chatHubTabId,
  normalizeWorkspaceChatHub,
  type ChatHubMode,
} from "./chatHubModel";
import {
  migrateTabLeftOrder,
  mostRecentlyLeftTab,
  selectedPaneTab,
  updateTabLeftOrder,
  type TabLeftOrder,
  type TabVisit,
} from "./workspaceTabLimits";

export { chatHubTabId, type ChatHubMode, type Pane };
export type ChatHubPatch = {
  chatMode?: ChatHubMode;
  chatId?: string;
  sendChatId?: string;
  expandedTopicId?: string;
};
export type WorkspaceTab = {
  id: string;
  title: string;
  pane?: Pane;
  diff?: TurnSelection;
  diffTarget?: DiffTarget;
  reviewChatId?: string;
  sessionId?: string;
  workingCopyId?: string;
  terminalLayout?: TerminalLayout;
} & (
  | {
      kind: "topic";
      topic: { chatId: string; sessionId: string };
      file?: never;
    }
  | {
      kind: "shared";
      shared: SharedConversationRef;
      file?: never;
      topic?: never;
    }
  | {
      kind: "browser";
      url?: string;
      profileId?: string;
      htmlPreview?: string;
      sourceConversation?: string;
      file?: never;
      topic?: never;
    }
  | {
      kind: "chats";
      chatMode?: ChatHubMode;
      chatId?: string;
      sendChatId?: string;
      expandedTopicId?: string;
      recentTopicIds?: string[];
      file?: never;
      topic?: never;
    }
  | {
      kind: "chat";
      expandedTopicId?: string;
      file?: never;
      topic?: never;
    }
  | {
      kind: "plugin";
      pluginView: {
        pluginId: string;
        viewId: string;
        icon?: string;
        revision?: number;
      };
      file?: never;
      topic?: never;
    }
  | {
      kind: Exclude<
        TabKind,
        "chats" | "chat" | "topic" | "shared" | "browser" | "plugin"
      >;
      file?: FileSelection & { source?: SkillFileSource | HostFileSource };
      topic?: never;
    }
);
export type Workspace = {
  tabs: WorkspaceTab[];
  selected: string;
  sideSelected?: string;
  previews?: Partial<Record<Pane, string>>;
  tabHistory?: TabVisit[];
  tabLeftOrder?: TabLeftOrder;
  sideVisible?: boolean;
  sideMaximized?: boolean;
  activePane?: Pane;
  lastChatId?: string;
  splitRatio?: number;
};
type Workspaces = Record<string, Workspace>;
type WorkspaceState = { workspaces: Workspaces; order: number };
export const paneOf = (tab: WorkspaceTab): Pane => tabPane(tab);
const selectionKey = (pane: Pane) =>
  pane === "main" ? "selected" : "sideSelected";

function recentTab(tabs: WorkspaceTab[], history: TabVisit[] = []) {
  for (const { id } of history) {
    const tab = tabs.find((item) => item.id === id);
    if (tab) return tab;
  }
}

function selectPaneTab(
  workspace: Workspace,
  id: string,
  pane: Pane,
  activatePane = true,
): Workspace {
  const selKey = selectionKey(pane);
  const nextSideVisible = pane === "side" ? true : workspace.sideVisible;
  const nextActivePane = activatePane ? pane : workspace.activePane;
  const nextSideMaximized =
    activatePane && pane === "main" ? false : workspace.sideMaximized;
  if (
    workspace[selKey] === id &&
    workspace.sideVisible === nextSideVisible &&
    workspace.activePane === nextActivePane &&
    workspace.sideMaximized === nextSideMaximized
  ) {
    return workspace;
  }
  return {
    ...workspace,
    [selKey]: id,
    ...(pane === "side" && { sideVisible: true }),
    ...(activatePane && {
      activePane: pane,
      ...(pane === "main" && { sideMaximized: false }),
    }),
  };
}

function keepTabOpen(workspace: Workspace, id: string): Workspace {
  const previews = workspace.previews;
  if (previews?.main === id)
    return { ...workspace, previews: { ...previews, main: undefined } };
  if (previews?.side === id)
    return { ...workspace, previews: { ...previews, side: undefined } };
  return workspace;
}

function selectedTab(workspace: Workspace, pane: Pane) {
  return selectedPaneTab(workspace, pane);
}

export function workspaceView(workspace: Workspace, compact: boolean) {
  const mainTab = selectedTab(workspace, "main");
  const sideTab = selectedTab(workspace, "side");
  const sideVisible = !!sideTab && workspace.sideVisible !== false;
  const sideMaximized = sideVisible && workspace.sideMaximized === true;
  const activePane = sideMaximized
    ? "side"
    : sideVisible
      ? (workspace.activePane ?? "main")
      : "main";
  const activeTab = activePane === "side" ? sideTab : mainTab;
  const compactTopic =
    compact && (mainTab?.kind === "topic" || sideTab?.kind === "topic");
  const split = sideVisible && !(compactTopic && activePane === "main");
  const maximized =
    split && (sideMaximized || (compactTopic && activePane === "side"));
  return {
    mainTab,
    sideTab,
    sideVisible,
    activePane,
    activeTab,
    compactTopic,
    split,
    maximized,
  };
}

const legacyRemoteWorkspacesPrefix = "lever:node:workspaces:";

function migrateLegacyRemoteWorkspaces(
  saved: Record<
    string,
    Omit<Workspace, "tabHistory"> & { tabHistory?: (TabVisit | string)[] }
  >,
) {
  let migrated = false;
  const legacyKeys: string[] = [];
  try {
    for (let i = 0; i < localStorage.length; i++) {
      const key = localStorage.key(i);
      if (key?.startsWith(legacyRemoteWorkspacesPrefix)) {
        legacyKeys.push(key);
      }
    }
    for (const key of legacyKeys) {
      const nodeId = key.slice(legacyRemoteWorkspacesPrefix.length);
      if (!nodeId) continue;
      const parsed = JSON.parse(localStorage.getItem(key) ?? "null") as Record<
        string,
        Omit<Workspace, "tabHistory"> & { tabHistory?: (TabVisit | string)[] }
      > | null;
      if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
        for (const [agentId, ws] of Object.entries(parsed)) {
          if (!agentId || agentId === "shared-conversations") continue;
          const flatKey = `node/${nodeId}/${agentId}`;
          if (!(flatKey in saved)) {
            saved[flatKey] = ws;
            migrated = true;
          }
        }
      }
      localStorage.removeItem(key);
    }
    if (migrated) {
      localStorage.setItem("lever:workspaces", JSON.stringify(saved));
    }
  } catch {
    // Ignore storage read/write failures during one-time migration.
  }
}

function clearRestoredTerminalStarted(layout: TerminalLayout): TerminalLayout {
  if ("id" in layout) return { id: layout.id };
  return {
    direction: layout.direction,
    first: clearRestoredTerminalStarted(layout.first),
    second: clearRestoredTerminalStarted(layout.second),
  };
}

function readWorkspaces(storageKey = "lever:workspaces"): WorkspaceState {
  try {
    const saved: Record<
      string,
      Omit<Workspace, "tabHistory"> & { tabHistory?: (TabVisit | string)[] }
    > = JSON.parse(localStorage.getItem(storageKey) ?? "{}");
    if (storageKey === "lever:workspaces") {
      migrateLegacyRemoteWorkspaces(saved);
    }
    let order = 0;
    const workspaces = Object.fromEntries(
      Object.entries(saved).map(([id, workspace]) => {
        const tabs = workspace.tabs?.map((tab) =>
          tab.kind === "terminal" && tab.terminalLayout
            ? {
                ...tab,
                terminalLayout: clearRestoredTerminalStarted(
                  tab.terminalLayout,
                ),
              }
            : tab,
        );
        // Older workspaces only recorded the order within each Agent.
        const tabHistory = workspace.tabHistory?.map((entry, index) => {
          const visit =
            typeof entry === "string" ? { id: entry, order: -index } : entry;
          order = Math.max(order, visit.order);
          return visit;
        });
        const leftEntries =
          workspace.tabLeftOrder && typeof workspace.tabLeftOrder === "object"
            ? Object.entries(workspace.tabLeftOrder).filter(
                (entry): entry is [string, number] => {
                  if (
                    typeof entry[1] !== "number" ||
                    !Number.isFinite(entry[1])
                  )
                    return false;
                  order = Math.max(order, entry[1]);
                  return true;
                },
              )
            : [];
        const tabLeftOrder =
          leftEntries.length > 0
            ? Object.fromEntries(leftEntries)
            : undefined;
        return [
          id,
          normalizeWorkspaceChatHub(id, {
            ...workspace,
            ...(tabs ? { tabs } : {}),
            tabHistory,
            tabLeftOrder,
          }),
        ];
      }),
    );
    return { workspaces, order };
  } catch {
    return { workspaces: {}, order: 0 };
  }
}

export function useWorkspaces(
  agentId: string,
  fallback: Workspace,
  storageKey = "lever:workspaces",
) {
  const [{ workspaces }, setState] = useState(() => readWorkspaces(storageKey));
  const workspace = workspaces[agentId] ?? fallback;
  const latestWorkspacesRef = useRef(workspaces);
  const latestStorageKeyRef = useRef(storageKey);
  const persistedWorkspacesRef = useRef(workspaces);
  const persistTimerRef = useRef<number | null>(null);
  latestWorkspacesRef.current = workspaces;
  latestStorageKeyRef.current = storageKey;

  const flushPersist = () => {
    if (persistTimerRef.current !== null) {
      window.clearTimeout(persistTimerRef.current);
      persistTimerRef.current = null;
    }
    if (persistedWorkspacesRef.current === latestWorkspacesRef.current) return;
    try {
      localStorage.setItem(
        latestStorageKeyRef.current,
        JSON.stringify(latestWorkspacesRef.current),
      );
      persistedWorkspacesRef.current = latestWorkspacesRef.current;
    } catch {
      // Ignore quota/storage errors.
    }
  };

  useEffect(() => {
    if (persistedWorkspacesRef.current === workspaces) return;
    if (persistTimerRef.current !== null) {
      window.clearTimeout(persistTimerRef.current);
    }
    persistTimerRef.current = window.setTimeout(flushPersist, 150);
    return () => {
      if (persistTimerRef.current !== null) {
        window.clearTimeout(persistTimerRef.current);
        persistTimerRef.current = null;
      }
    };
  }, [storageKey, workspaces]);

  useEffect(() => {
    const onHide = () => flushPersist();
    const onVisibility = () => {
      if (document.visibilityState === "hidden") flushPersist();
    };
    window.addEventListener("pagehide", onHide);
    window.addEventListener("beforeunload", onHide);
    document.addEventListener("visibilitychange", onVisibility);
    return () => {
      window.removeEventListener("pagehide", onHide);
      window.removeEventListener("beforeunload", onHide);
      document.removeEventListener("visibilitychange", onVisibility);
      flushPersist();
    };
  }, []);

  function update(
    change: (current: Workspace) => Workspace,
    id = agentId,
    visit = false,
  ) {
    setState((state) => {
      const all = state.workspaces;
      const current =
        all[id] ?? (id === agentId ? fallback : { tabs: [], selected: "" });
      const next = change(current);
      if (next === current && !visit) return state;
      const prevView = workspaceView(current, false);
      const {
        mainTab,
        sideTab,
        sideVisible,
        activePane,
        activeTab,
        maximized: sideMaximized,
      } = workspaceView(next, false);
      const { tabLeftOrder, order: orderAfterLeave } =
        next === current
          ? { tabLeftOrder: current.tabLeftOrder, order: state.order }
          : updateTabLeftOrder({
              current,
              next,
              prevMainId: prevView.mainTab?.id,
              prevSideId: prevView.sideTab?.id,
              nextMainId: mainTab?.id,
              nextSideId: sideTab?.id,
              order: state.order,
            });
      const previous = next.tabHistory ? undefined : prevView.activeTab;
      const open = new Set(next.tabs.map((tab) => tab.id));
      const latest = next.tabHistory?.[0];
      const recordVisit =
        visit &&
        activeTab &&
        (orderAfterLeave === 0 ||
          latest?.id !== activeTab.id ||
          latest.order !== orderAfterLeave);
      if (next === current && !recordVisit) return state;
      const order = recordVisit ? orderAfterLeave + 1 : orderAfterLeave;
      const tabHistory = (
        next.tabHistory ?? (previous ? [{ id: previous.id, order: 0 }] : [])
      ).filter(
        ({ id }) => open.has(id) && (!recordVisit || id !== activeTab.id),
      );
      if (recordVisit) tabHistory.unshift({ id: activeTab.id, order });
      return {
        order,
        workspaces: {
          ...all,
          [id]: {
            ...next,
            lastChatId:
              activeTab?.kind === "chats"
                ? activeTab.chatMode === "all"
                  ? (activeTab.sendChatId ??
                    activeTab.chatId ??
                    current.lastChatId)
                  : (activeTab.chatId ?? current.lastChatId)
                : activeTab?.kind === "chat"
                  ? activeTab.id
                  : activeTab?.kind === "topic"
                    ? activeTab.topic.chatId
                    : current.lastChatId,
            selected: mainTab?.id ?? "",
            sideSelected: sideTab?.id,
            tabHistory,
            tabLeftOrder,
            sideVisible,
            sideMaximized,
            activePane,
          },
        },
      };
    });
  }

  const activeId = workspaceView(workspace, false).activeTab?.id;
  const visitActiveTab = useEffectEvent(() => {
    if (activeId) update((current) => current, agentId, true);
  });
  useEffect(() => {
    visitActiveTab();
  }, [agentId, activeId]);

  return {
    workspaces,
    workspace,
    visitAgent(targetAgentId: string) {
      if (targetAgentId) update((current) => current, targetAgentId, true);
    },
    openTab(
      tab: WorkspaceTab,
      id = agentId,
      pane?: Pane,
      {
        canPreview,
        activatePane = true,
      }: {
        canPreview?: (tab: WorkspaceTab) => boolean;
        activatePane?: boolean;
      } = {},
    ) {
      update(
        (current) => {
          const existing = current.tabs.find((item) => item.id === tab.id);
          const target = defaultOpenPane(
            current.tabs,
            current.activePane,
            tab.id,
            pane,
          );
          if (existing) {
            const workspace =
              target !== paneOf(existing) || !canPreview?.(tab)
                ? keepTabOpen(current, tab.id)
                : current;
            let tabChanged = false;
            const nextDiff = tab.diff ?? existing.diff;
            const nextDiffTarget = tab.diffTarget ?? existing.diffTarget;
            if (
              existing.diff !== nextDiff ||
              existing.diffTarget !== nextDiffTarget ||
              existing.pane !== target
            ) {
              tabChanged = true;
            } else if (existing.kind === "files" && tab.file && existing.file !== tab.file) {
              tabChanged = true;
            } else if (existing.kind === "shared" && existing.title !== tab.title) {
              tabChanged = true;
            } else if (existing.kind === "chats" && tab.kind === "chats") {
              if (
                ("chatMode" in tab && existing.chatMode !== tab.chatMode) ||
                (tab.chatId !== undefined && existing.chatId !== tab.chatId) ||
                (tab.sendChatId !== undefined &&
                  existing.sendChatId !== tab.sendChatId) ||
                ("expandedTopicId" in tab &&
                  existing.expandedTopicId !== tab.expandedTopicId)
              ) {
                tabChanged = true;
              }
            } else if (
              existing.kind === "browser" &&
              tab.kind === "browser" &&
              tab.htmlPreview &&
              (existing.htmlPreview !== tab.htmlPreview ||
                existing.title !== tab.title)
            ) {
              tabChanged = true;
            }
            if (!tabChanged) {
              return selectPaneTab(workspace, tab.id, target, activatePane);
            }
            const tabs = current.tabs.map((item) => {
              if (item.id !== tab.id) return item;
              const next = {
                ...item,
                diff: nextDiff,
                diffTarget: nextDiffTarget,
                pane: target,
              };
              if (next.kind === "files" && tab.file) next.file = tab.file;
              if (next.kind === "shared") next.title = tab.title;
              if (next.kind === "chats" && tab.kind === "chats") {
                if ("chatMode" in tab) next.chatMode = tab.chatMode;
                if (tab.chatId !== undefined) next.chatId = tab.chatId;
                if (tab.sendChatId !== undefined)
                  next.sendChatId = tab.sendChatId;
                if ("expandedTopicId" in tab)
                  next.expandedTopicId = tab.expandedTopicId;
              }
              if (
                next.kind === "browser" &&
                tab.kind === "browser" &&
                tab.htmlPreview
              ) {
                next.htmlPreview = tab.htmlPreview;
                next.title = tab.title;
              }
              return next;
            });
            return selectPaneTab(
              { ...workspace, tabs },
              tab.id,
              target,
              activatePane,
            );
          }

          const previous =
            canPreview &&
            current.tabs.find((item) => item.id === current.previews?.[target]);
          const opened = { ...tab, pane: target };
          const tabs =
            previous && canPreview(previous)
              ? current.tabs.map((item) => (item === previous ? opened : item))
              : [...current.tabs, opened];
          const previews = canPreview
            ? {
                ...current.previews,
                [target]: canPreview(tab) ? tab.id : undefined,
              }
            : current.previews;
          return selectPaneTab(
            { ...current, tabs, previews },
            tab.id,
            target,
            activatePane,
          );
        },
        id,
        activatePane,
      );
    },
    keepTab(id: string, targetAgentId = agentId) {
      update((current) => keepTabOpen(current, id), targetAgentId);
    },
    replaceTab(
      id: string,
      tab: WorkspaceTab,
      targetAgentId = agentId,
      fallbackPane?: Pane,
    ) {
      update((workspace) => {
        const kept = keepTabOpen(workspace, id);
        // A browser opened from a draft keeps targeting the resulting Chat.
        const current =
          id !== tab.id
            ? {
                ...kept,
                tabs: kept.tabs.map((item) =>
                  item.kind === "browser" && item.sourceConversation === id
                    ? { ...item, sourceConversation: tab.id }
                    : item,
                ),
              }
            : kept;
        const existing = current.tabs.find((item) => item.id === id);
        if (id !== tab.id && current.tabs.some((item) => item.id === tab.id)) {
          const kept = keepTabOpen(current, tab.id);
          return existing
            ? {
                ...kept,
                tabs: current.tabs.filter((item) => item !== existing),
              }
            : kept;
        }
        // The empty pane can submit without an open draft tab. Keep whichever
        // tab or pane the user may have switched to while the send was pending.
        if (!existing)
          return fallbackPane
            ? {
                ...current,
                tabs: [...current.tabs, { ...tab, pane: fallbackPane }],
              }
            : current;
        return {
          ...current,
          tabs: current.tabs.map((item) =>
            item.id === id ? { ...tab, pane: paneOf(item) } : item,
          ),
          selected: current.selected === id ? tab.id : current.selected,
          sideSelected:
            current.sideSelected === id ? tab.id : current.sideSelected,
          tabHistory: current.tabHistory?.map((visit) =>
            visit.id === id ? { ...visit, id: tab.id } : visit,
          ),
          tabLeftOrder: migrateTabLeftOrder(current, id, tab.id),
        };
      }, targetAgentId);
    },
    setChatTopic(agentId: string, tabId: string, expandedTopicId?: string) {
      update((current) => {
        const tab = current.tabs.find((item) => item.id === tabId);
        if (
          (tab?.kind !== "chat" && tab?.kind !== "chats") ||
          tab.expandedTopicId === expandedTopicId
        )
          return current;
        const next = { ...tab, expandedTopicId };
        if (next.kind === "chats" && next.chatMode !== "chat") {
          const visited = expandedTopicId ?? tab.expandedTopicId;
          if (visited && next.recentTopicIds?.[0] !== visited) {
            next.recentTopicIds = [
              visited,
              ...(next.recentTopicIds ?? []).filter((id) => id !== visited),
            ].slice(0, 24);
          }
        }
        return {
          ...current,
          tabs: current.tabs.map((item) => (item === tab ? next : item)),
        };
      }, agentId);
    },
    updateChatHub(targetAgentId: string, patch: ChatHubPatch) {
      const hubId = chatHubTabId(targetAgentId);
      update((current) => {
        const tab = current.tabs.find(
          (item) => item.id === hubId && item.kind === "chats",
        );
        if (!tab || tab.kind !== "chats") return current;
        const next: WorkspaceTab = {
          ...tab,
          ...("chatMode" in patch ? { chatMode: patch.chatMode } : {}),
          ...("chatId" in patch ? { chatId: patch.chatId } : {}),
          ...("sendChatId" in patch ? { sendChatId: patch.sendChatId } : {}),
          ...("expandedTopicId" in patch
            ? { expandedTopicId: patch.expandedTopicId }
            : {}),
        };
        if (
          next.chatMode === tab.chatMode &&
          next.chatId === tab.chatId &&
          next.sendChatId === tab.sendChatId &&
          next.expandedTopicId === tab.expandedTopicId
        ) {
          return current;
        }
        return {
          ...current,
          tabs: current.tabs.map((item) => (item === tab ? next : item)),
        };
      }, targetAgentId);
    },
    updateBrowserLocation(
      agent: string,
      id: string,
      url: string,
      title: string,
    ) {
      update((current) => {
        const tab = current.tabs.find((item) => item.id === id);
        if (tab?.kind !== "browser" || (tab.url === url && tab.title === title))
          return current;
        return {
          ...current,
          tabs: current.tabs.map((item) =>
            item === tab ? { ...tab, url, title } : item,
          ),
        };
      }, agent);
    },
    updateBrowserProfile(agent: string, id: string, profileId: string) {
      update((current) => {
        const tab = current.tabs.find((item) => item.id === id);
        if (tab?.kind !== "browser" || tab.profileId === profileId)
          return current;
        return {
          ...current,
          tabs: current.tabs.map((item) =>
            item === tab ? { ...tab, profileId } : item,
          ),
        };
      }, agent);
    },
    updateTerminalLayout(
      agent: string,
      id: string,
      change: (layout: TerminalLayout) => TerminalLayout,
    ) {
      update(
        (current) => ({
          ...current,
          tabs: current.tabs.map((tab) =>
            tab.kind === "terminal" && tab.id === id
              ? {
                  ...tab,
                  terminalLayout: change(
                    tab.terminalLayout ?? { id: normalizeTerminalId(id) },
                  ),
                }
              : tab,
          ),
        }),
        agent,
      );
    },
    selectTab(id: string) {
      update(
        (current) => {
          const tab = current.tabs.find((item) => item.id === id);
          return tab ? selectPaneTab(current, id, paneOf(tab)) : current;
        },
        agentId,
        true,
      );
    },
    focusPane(pane: Pane) {
      update(
        (current) =>
          current.activePane === pane
            ? current
            : { ...current, activePane: pane },
        agentId,
        true,
      );
    },
    closeTabs(ids: ReadonlySet<string>, targetAgentId = agentId) {
      update(
        (current) => {
          const tabs = current.tabs.filter((tab) => !ids.has(tab.id));
          if (tabs.length === current.tabs.length) return current;
          const previews = current.previews && {
            main: ids.has(current.previews.main ?? "")
              ? undefined
              : current.previews.main,
            side: ids.has(current.previews.side ?? "")
              ? undefined
              : current.previews.side,
          };
          const next = { ...current, tabs, previews };
          const { mainTab, sideTab, sideVisible, activeTab } = workspaceView(
            current,
            false,
          );
          for (const selected of [mainTab, sideTab]) {
            if (!selected || !ids.has(selected.id)) continue;
            const pane = paneOf(selected);
            const remaining = tabs.filter((tab) => paneOf(tab) === pane);
            const index = current.tabs
              .slice(0, current.tabs.indexOf(selected))
              .filter((tab) => paneOf(tab) === pane && !ids.has(tab.id)).length;
            const replacement =
              mostRecentlyLeftTab(remaining, current) ??
              remaining[Math.min(index, remaining.length - 1)];
            next[selectionKey(pane)] = replacement?.id ?? "";
          }
          if (!activeTab || !ids.has(activeTab.id)) return next;

          const pane = paneOf(activeTab);
          const replacement = selectedTab(next, pane);
          const other = sideVisible
            ? selectedTab(next, pane === "main" ? "side" : "main")
            : undefined;
          const previous =
            recentTab(
              [replacement, other].filter((tab) => tab !== undefined),
              current.tabHistory,
            ) ??
            replacement ??
            other;
          return previous
            ? selectPaneTab(next, previous.id, paneOf(previous))
            : next;
        },
        targetAgentId,
        true,
      );
    },
    moveTab(id: string, pane: Pane, targetId?: string) {
      update(
        (current) => {
          const source = current.tabs.find((tab) => tab.id === id);
          if (!source) return current;
          const tabs = moveWorkspaceTab(current.tabs, id, pane, targetId);
          if (!tabs) return current;
          return {
            ...keepTabOpen(current, id),
            tabs,
            ...(pane === "side" && { sideVisible: true }),
            ...(pane === "main" && { sideMaximized: false }),
            ...(paneOf(source) !== pane && {
              [selectionKey(pane)]: id,
              activePane: pane,
            }),
          };
        },
        agentId,
        true,
      );
    },
    toggleSidePane() {
      update(
        (current) => ({
          ...current,
          sideVisible: current.sideVisible === false,
        }),
        agentId,
        true,
      );
    },
    toggleSideMaximized() {
      update((current) => ({
        ...current,
        sideMaximized: !current.sideMaximized,
      }));
    },
    resizePanes(splitRatio: number) {
      update((current) => ({ ...current, splitRatio }));
    },
  };
}
