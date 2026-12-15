export type Pane = "main" | "side";
export type PaneTab = { id: string; pane?: Pane };
export type TopicHostTab = PaneTab & {
  kind: string;
  chatMode?: string;
  expandedTopicId?: string;
  topic?: { sessionId: string };
};

export const tabPane = (tab: PaneTab): Pane => tab.pane ?? "main";
export const oppositePane = (pane: Pane): Pane =>
  pane === "side" ? "main" : "side";

/**
 * Default pane for opening a tab when the caller does not pin a pane:
 * keep an existing tab in place, otherwise fill an empty main pane before
 * falling back to the currently active pane.
 */
export function defaultOpenPane(
  tabs: readonly PaneTab[],
  activePane: Pane | undefined,
  id: string,
  preferredPane?: Pane,
): Pane {
  if (preferredPane) return preferredPane;
  const existing = tabs.find((item) => item.id === id);
  if (existing) return tabPane(existing);
  const hasMainTab = tabs.some((item) => tabPane(item) === "main");
  return hasMainTab ? (activePane ?? "main") : "main";
}

/**
 * Primary navigation entries (Chats and new Chats opened from the sidebar,
 * search, or other top-level pages) keep an already-open tab in place and
 * otherwise default to the main pane rather than crowding the companion pane.
 */
export function primaryTabPane(
  tabs: readonly PaneTab[],
  id: string,
  preferredPane?: Pane,
): Pane {
  if (preferredPane) return preferredPane;
  const existing = tabs.find((item) => item.id === id);
  return existing ? tabPane(existing) : "main";
}

/**
 * Companion details (file links, skills, turn diffs, Git diffs) open opposite
 * their originating pane when known, or in the side pane once main has tabs.
 */
export function companionPane(
  tabs: readonly PaneTab[],
  sourcePane?: Pane,
): Pane {
  if (sourcePane) return oppositePane(sourcePane);
  return tabs.some((item) => tabPane(item) === "main") ? "side" : "main";
}

/**
 * Resolve where a session tab and (optionally) its parent All-Sessions / Chat
 * tab should appear.
 * - Already-open session tabs stay in place unless colliding during reveal.
 * - When the parent tab (`chats` hub or detached chat) is open in either pane,
 *   sessions open symmetrically in the opposite pane (hub left → session right;
 *   hub right → session left).
 * - When the parent tab is closed, sessions follow `activePane` (or fill an
 *   empty main pane).
 */
export function resolveTopicPanes({
  tabs,
  chatId,
  topicTabId,
  preferredPane,
  activePane,
  revealInChat,
}: {
  tabs: readonly PaneTab[];
  chatId: string;
  topicTabId: string;
  preferredPane?: Pane;
  activePane?: Pane;
  revealInChat: boolean;
}): { topicPane: Pane; chatPane?: Pane } {
  const existing = tabs.find((item) => item.id === topicTabId);
  const source = tabs.find((item) => item.id === chatId);
  const existingPane = existing ? tabPane(existing) : undefined;
  const sourcePane = source ? tabPane(source) : undefined;

  if (revealInChat && !preferredPane) {
    if (existingPane && sourcePane && existingPane === sourcePane) {
      return { chatPane: sourcePane, topicPane: oppositePane(sourcePane) };
    }
    const topicPane = existingPane ?? (sourcePane ? oppositePane(sourcePane) : "side");
    const chatPane = sourcePane ?? oppositePane(topicPane);
    return { chatPane, topicPane };
  }

  const fallbackPane = tabs.some((item) => tabPane(item) === "main")
    ? (activePane ?? "main")
    : "main";
  const topicPane =
    preferredPane ??
    existingPane ??
    (sourcePane ? oppositePane(sourcePane) : fallbackPane);
  const chatPane = revealInChat
    ? sourcePane && sourcePane !== topicPane
      ? sourcePane
      : oppositePane(topicPane)
    : undefined;
  return { chatPane, topicPane };
}

/**
 * Resolve where a parent Chat should appear when locating a Topic or comparison.
 * Keep the Chat opposite an open source Topic tab; otherwise default to main.
 */
export function locateChatPane({
  tabs,
  chatId,
  sourceTopicTabId,
}: {
  tabs: readonly PaneTab[];
  chatId: string;
  sourceTopicTabId?: string;
}): Pane {
  const source = sourceTopicTabId
    ? tabs.find((item) => item.id === sourceTopicTabId)
    : undefined;
  const existing = tabs.find((item) => item.id === chatId);
  if (source) {
    const sourcePane = tabPane(source);
    if (existing && tabPane(existing) !== sourcePane) return tabPane(existing);
    return oppositePane(sourcePane);
  }
  return existing ? tabPane(existing) : "main";
}

/**
 * Pick an already-open tab that hosts a Topic's composer, preferring active
 * and visible panes over background tabs so inline Topic views are reused
 * instead of spawning a duplicate Topic tab in the companion pane.
 */
export function resolveOpenTopicTab<T extends TopicHostTab>({
  tabs,
  sessionId,
  activeTab,
  mainTab,
  sideTab,
  split,
  maximized,
  hasAgentChats = true,
}: {
  tabs: readonly T[];
  sessionId: string;
  activeTab?: T;
  mainTab?: T;
  sideTab?: T;
  split?: boolean;
  maximized?: boolean;
  hasAgentChats?: boolean;
}): T | undefined {
  const isStandalone = (tab?: T): tab is T =>
    tab?.kind === "topic" && tab.topic?.sessionId === sessionId;
  const isInline = (tab?: T): tab is T =>
    !!tab &&
    tab.expandedTopicId === sessionId &&
    (tab.kind === "chat" ||
      (tab.kind === "chats" && tab.chatMode !== "draft" && hasAgentChats));
  const matches = (tab?: T): tab is T => isStandalone(tab) || isInline(tab);

  if (matches(activeTab)) return activeTab;
  if (!maximized && matches(mainTab)) return mainTab;
  if (split && matches(sideTab)) return sideTab;
  return tabs.find(isStandalone) ?? tabs.find(isInline);
}

/**
 * Reorder a tab within its pane or move it across panes. Cross-pane drops
 * always insert before `targetId` (matching the shifted gap preview) or append
 * to the end when `targetId` is omitted.
 */
export function moveWorkspaceTab<T extends PaneTab>(
  tabs: readonly T[],
  id: string,
  pane: Pane,
  targetId?: string,
): T[] | undefined {
  const from = tabs.findIndex((tab) => tab.id === id);
  if (from < 0) return undefined;
  const source = tabs[from];
  if (tabPane(source) === pane) {
    const to = targetId
      ? tabs.findIndex((tab) => tab.id === targetId && tabPane(tab) === pane)
      : tabs.length - 1;
    if (to < 0 || from === to) return undefined;
    const next = tabs.slice();
    const [moved] = next.splice(from, 1);
    next.splice(to, 0, moved);
    return next;
  }
  const moved: T = { ...source, pane };
  const remaining = tabs.filter((tab) => tab.id !== id);
  if (!targetId) return [...remaining, moved];
  const targetIndex = remaining.findIndex(
    (tab) => tab.id === targetId && tabPane(tab) === pane,
  );
  if (targetIndex < 0) return undefined;
  remaining.splice(targetIndex, 0, moved);
  return remaining;
}
