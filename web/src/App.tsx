import { useTranslation } from "react-i18next";
import { desktopRuntime } from "@/api/desktop";
import { TooltipProvider } from "@/components/ui/tooltip";
import { DesktopTitlebar } from "@/components/workbench/DesktopTitlebar";
import {
  WorkbenchShell,
  type NavigationSizing,
  type PrimaryPage,
} from "@/components/workbench/PrimaryNavigation";
import {
  AutomationsPage,
  PluginsPage,
  prefetchPrimaryPage,
  schedulePrimaryPagePrefetch,
  SkillsPage,
  TasksPage,
} from "@/components/workbench/primaryPages";
import {
  WorkspaceTabs,
  WorkspaceDrag,
} from "@/components/workbench/WorkspaceTabs";
import {
  chatHubTabId,
  paneOf,
  useWorkspaces,
  workspaceView,
  type ChatHubMode,
  type Pane,
  type Workspace,
  type WorkspaceTab,
} from "@/components/workbench/useWorkspaces";
import {
  companionPane,
  locateChatPane,
  oppositePane,
  primaryTabPane,
  resolveOpenTopicTab,
  resolveTopicPanes,
} from "@/components/workbench/workspacePanes";
import {
  sortPaneTabsMostRecentFirst,
  tabsExceedingPaneLimit,
} from "@/components/workbench/workspaceTabLimits";
import {
  pluginViewTab,
  toolTab,
  WorkspaceActions,
  WorkspacePanelControls,
} from "@/components/workbench/WorkspaceActions";
import { preferredAgentChat } from "@/components/workbench/chatHistoryModel";
import { WorkspaceDivider } from "@/components/workbench/WorkspaceDivider";
import {
  selectAgentActivity,
  selectWorkbenchOverview,
  type WorkbenchOverview,
} from "@/components/workbench/workbenchOverview";
import { WorkspaceLayout } from "@/components/workbench/WorkspaceLayout";
import { WorkspaceStart } from "@/components/workbench/WorkspaceStart";
import {
  WorkspaceSearch,
  type SearchScope,
  type SearchType,
} from "@/components/workbench/WorkspaceSearch";
import {
  conversationRetentionKey,
  isConversationTab,
  useRecentConversations,
} from "@/components/workbench/useRecentConversations";
import { SecondarySidebar } from "@/components/workbench/SecondarySidebar";
import { ExternalResourceDialog } from "@/features/chat/ExternalResourceDialog";
import {
  RuntimeProbesEnabledProvider,
  useProviders,
} from "@/features/runtime/queries";
import {
  lazy,
  memo,
  Suspense,
  useCallback,
  useContext,
  useEffect,
  useEffectEvent,
  useMemo,
  useRef,
  useState,
  type ComponentProps,
  type ContextType,
  type ReactNode,
} from "react";
import { motion, MotionConfig } from "motion/react";
import type { JSONContent } from "@tiptap/core";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { Plus } from "lucide-react";
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyTitle,
} from "@/components/ui/empty";
import leverIcon from "../../desktop/build/icon.png";
import type { NodeDescriptor } from "@/api/hub.gen";
import type {
  Agent,
  Chat as ChatData,
  Conversation,
  MessageQuote,
  Overview,
  Project,
  ProviderInfo,
  Reference,
  Run,
  Session,
  SessionView,
  SharedConversation,
  Skill,
  TaskExecution,
  TaskReminderNotice,
  RunLocation,
} from "@/api/types.gen";
import {
  Notifications,
  Tray,
  events as desktopEvents,
  type NotificationTarget,
} from "@/api/desktop";
import {
  api,
  APIError,
  connectEvents,
  fetchLocalOverview,
  queryClient,
} from "@/api/client";
import { Chat } from "@/features/chat/Chat";
import { SharedChat } from "@/features/chat/SharedChat";
import { sharedConversationKey } from "@/features/chat/sharedConversations";
import { draftChatId, NewChat } from "@/features/chat/NewChat";
import {
  ComposerContext,
  KeepConversationOpen,
  type ComposerInsertion,
} from "@/features/chat/ComposerContext";
import {
  conversationDraftKey,
  hasStoredComposerInput,
  saveComposerDraft,
  useComposerDraftActivity,
  useComposerDraftKeys,
} from "@/features/chat/composerDraft";
import { textPrompt } from "@/features/chat/prompt";
import { pluginsQuery } from "@/features/plugins/pluginsQuery";
import {
  PluginViewHost,
  type PluginBridgeHostActions,
} from "@/features/plugins/views/PluginViewHost";
import { PrimaryPluginViews } from "@/features/plugins/views/PrimaryPluginViews";
import {
  collectEnabledPluginViews,
  orderPrimaryPluginViews,
  parsePluginPrimaryPage,
  pluginPrimaryPage,
  pluginViewKey,
} from "@/features/plugins/views/pluginViewsModel";
import {
  hasQuestionDraft,
  pruneQuestionDrafts,
} from "@/features/chat/questionDraft";
import { TopicConversation } from "@/features/chat/Topic";
import { useSessionWatchesBySession } from "@/features/chat/SessionWatchBar";
import { prefetchConversation, sessionQuery } from "@/features/chat/queries";
import type { ConversationLinkAttrs } from "@/features/tasks/ConversationLinkView";
import type { TaskDestination } from "@/features/tasks/TasksPage";
import {
  ForwardMessageDialog,
  type ForwardMessageResult,
} from "@/features/chat/ForwardMessageDialog";
import { ChatClipProvider } from "@/features/chat/ChatClipContext";
import type { ClipHighlight } from "@/features/chat/conversationFindDom";
import { Profile, type CreateAgentDraftSeed } from "@/features/agents/Profile";
import {
  agentNoticeConversationKey,
  hasDesktopNotifications,
  isAttentionNoticeKind,
  observeAgentNotifications,
  shouldShowInAppNotice,
  type AgentNotice,
} from "@/features/agents/desktopNotifications";
import { useConversationReadState } from "@/features/agents/useConversationReadState";
import { useRecentState } from "@/features/agents/useRecentState";
import {
  collectOpenSessionIds,
  conversationAutoClearBaseMs,
  evaluateAutoClear,
  hasSidebarActivity,
  type AutoClearEvaluation,
} from "@/features/agents/autoClear";
import {
  RemoteWorkbenchBanner,
  useNodeDirectory,
  type RemoteOpenTarget,
} from "@/features/nodes/NodeDirectory";
import { canUseFiles, nodeAgentKey, type NodeOverview } from "@/features/nodes/nodes";
import {
  canManage,
  NodeAgentForm,
  NodeTargetSelect,
} from "@/features/nodes/NodeAgentForm";
import { SSHHostConnectDialog } from "@/features/settings/SSHHostDialog";
import { AgentSidebar } from "@/features/agents/AgentSidebar";
import {
  AgentOrderContext,
  type AgentSidebarState,
  useAgentOrder,
} from "@/features/agents/useAgentOrder";
import type { OpenConversationMode } from "@/features/agents/AgentSidebarMenus";
import { displayChatTitle } from "@/features/chat/conversationTitle";
import { useUnsavedFileWarning } from "@/features/files/fileDrafts";
import {
  absoluteFilePath,
  resolveWorkspaceFile,
  selectionTitle,
  type FileSelection,
} from "@/features/files/filePaths";
import {
  fileScopeKey,
  hostFileSource,
  type AgentFileSource,
  type HostFileSource,
  type ReferenceScope,
  type SkillFileSource,
} from "@/features/files/fileSource";
import { skillEntryTarget } from "@/features/skills/skillsQuery";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import type { MessagePositions } from "@/components/ui/message-scroller";
import { messagePositionKeyForRemovedQuery } from "@/components/ui/messageScrollerState";
import { ErrorNotice, Loading } from "@/components/common";
import { Skeleton } from "@/components/ui/skeleton";
import { scopeParams, WorkspaceSession } from "@/features/worktrees/scope";
import {
  availableGroup,
  useWorkingCopies,
  workingCopiesQuery,
} from "@/features/worktrees/queries";
import { useTheme } from "@/hooks/useTheme";
import { usePrefersReducedMotion } from "@/hooks/usePrefersReducedMotion";
import { useEventCallback } from "@/hooks/useEventCallback";
import { Browser as NativeBrowser } from "@/api/desktop";
import type { BrowserContext } from "@/features/browser/BrowserPanel";
import { ScriptDecisionsBanner } from "@/features/chat/ScriptDecisionsBanner";
import { AttentionInbox } from "@/features/inbox/AttentionInbox";
import {
  selectAttentionItems,
  type ResolvedAttentionEntry,
} from "@/features/inbox/attentionModel";
import { usePendingScriptDecisions } from "@/features/inbox/usePendingScriptDecisions";
import { HtmlPreviewHost, HtmlPreviewPanel } from "@/features/chat/HtmlPreview";
import type { HtmlPreview } from "@/features/chat/chatFileLinks";
const SettingsPage = lazy(() =>
  import("@/features/settings/SettingsPage").then((m) => ({
    default: m.SettingsPage,
  })),
);
import { useDesktopUpdates } from "@/features/settings/useDesktopUpdates";
import { PermissionSetupDialog } from "@/features/settings/PermissionSetupDialog";
import { AnalyticsNoticeDialog } from "@/features/analytics/AnalyticsPreferences";
import { trackFeatureUsed } from "@/features/analytics/api";
import { useGlobalAnalyticsSignals } from "@/features/analytics/useAnalyticsSignals";
import {
  usePreferences,
  type WorkspaceTool,
} from "@/features/settings/Preferences";
import {
  hasVisibleTerminal,
  readRecentCommands,
  recordRecentCommand,
  resolveComposerHandle,
  resolveTerminalHandle,
} from "@/components/workbench/commandBridge";
import {
  buildWorkbenchCommands,
  cycleComposerEffort,
  cycleComposerPermission,
} from "@/components/workbench/workbenchCommands";
import { automationsQuery } from "@/features/automations/automationsQuery";
import {
  binding,
  isCommandPaletteOpen,
  isDesktop,
  isMac,
  isPlainCtrlShortcut,
  matchShortcutCommand,
  readDomFocusContext,
  tabNumber,
  useShortcutListener,
  type ShortcutContext,
} from "@/features/settings/shortcuts";

import {
  DiffNavigation,
  type TurnSelection,
} from "@/features/diff/TurnChanges";
import { GitStatusControl } from "@/features/diff/GitStatusControl";
import { useGitRoots } from "@/features/diff/useGitRoots";
import type { DiffTarget } from "@/features/diff/useGitSummary";
import type { DiffFeedbackTarget } from "@/features/diff/reviewDraft";
import {
  ChangeActionsContext,
  defaultChangeActionSettings,
  isBackgroundTopicMode,
  type ChangeActionDispatch,
} from "@/features/diff/changeActions";
import { ChangeActionsDialog } from "@/features/diff/ChangeActionsDialog";

import {
  closeTerminals,
  normalizeTerminalId,
  terminalLeaves,
} from "@/features/terminal/terminalSession";

const Diff = lazy(() => import("@/features/diff/Diff"));
const Files = lazy(() =>
  import("@/features/files/Files").then(({ Files }) => ({ default: Files })),
);
const Terminal = lazy(() => import("@/features/terminal/Terminal"));
const NodeWorkspace = lazy(() =>
  import("@/features/nodes/NodeWorkspace").then((m) => ({ default: m.NodeWorkspace })),
);
const WorkspaceNotes = lazy(() => import("@/features/tasks/WorkspaceNotes"));
const BrowserPanel = lazy(() => import("@/features/browser/BrowserPanel"));
const windowsDesktop = isDesktop && desktopRuntime().platform === "win32";
const noAgents: Agent[] = [];
const noNodes: NodeOverview[] = [];
const noAutoClearPlan = {
  warnings: new Map<string, AutoClearEvaluation>() as ReadonlyMap<
    string,
    AutoClearEvaluation
  >,
  due: [] as Conversation[],
};
const noProjects: Project[] = [];
const noProviders: ProviderInfo[] = [];
const noTopicIds: string[] = [];
const noChats: Overview["chats"] = [];
const noRequests: Overview["requests"] = [];
const noChatTabIds = new Set<string>();
const noPinnedIds = new Set<string>();
const emptyReadCursors: Record<string, number> = {};
const emptyClearedCursors: Record<string, number> = {};
const motionEase = [0.22, 1, 0.36, 1] as const;
const defaultMotionTransition = { duration: 0.24, ease: motionEase };
const reducedMotionTransition = { duration: 0, ease: motionEase };

type ChatProps = ComponentProps<typeof Chat>;
type ChatHubPatch = Parameters<NonNullable<ChatProps["onHubChange"]>>[0];

// Memoized adapter so hub ("chats") tabs pass stable callbacks without churning Chat renders.
const HubChatPanel = memo(function HubChatPanel({
  isHub,
  ownerAgentId,
  pane,
  canSplit,
  onUpdateHub,
  onDetach,
  onCreateChat,
  onDraftCreated,
  onSearchHistoryMessages,
  onPrefetchHistoryChat,
  ...chatProps
}: Omit<
  ChatProps,
  | "onHubChange"
  | "onDetachChat"
  | "onPrefetchChat"
  | "onNewChat"
  | "onSearchMessages"
  | "onDraftSent"
> & {
  isHub: boolean;
  tabId: string;
  readCursors: Record<string, number>;
  ownerAgentId: string;
  pane: Pane;
  canSplit: boolean;
  onUpdateHub: (agentId: string, patch: ChatHubPatch) => void;
  onDetach: (
    agentId: string,
    tabId: string,
    chatId: string,
    title: string,
  ) => void;
  onCreateChat: (agentId: string, pane: Pane) => void;
  onDraftCreated: (agentId: string, createdId: string, active: boolean) => void;
  onSearchHistoryMessages: (
    agentId: string,
    trigger: HTMLElement | null,
  ) => void;
  onPrefetchHistoryChat: (chatId: string) => void;
}) {
  const { tabId, enabled } = chatProps;
  const handleHubChange = useCallback(
    (patch: ChatHubPatch) => onUpdateHub(ownerAgentId, patch),
    [onUpdateHub, ownerAgentId],
  );
  const handleDetachChat = useCallback(
    (cid: string, title: string) => onDetach(ownerAgentId, tabId, cid, title),
    [onDetach, ownerAgentId, tabId],
  );
  const handleNewChat = useCallback(
    () => onCreateChat(ownerAgentId, pane),
    [onCreateChat, ownerAgentId, pane],
  );
  const handleDraftSent = useCallback(
    (createdId: string) => onDraftCreated(ownerAgentId, createdId, enabled),
    [onDraftCreated, ownerAgentId, enabled],
  );
  const handleSearchMessages = useCallback(
    (trigger: HTMLElement | null) =>
      onSearchHistoryMessages(ownerAgentId, trigger),
    [onSearchHistoryMessages, ownerAgentId],
  );
  return (
    <Chat
      {...chatProps}
      onHubChange={isHub ? handleHubChange : undefined}
      onDetachChat={isHub && canSplit ? handleDetachChat : undefined}
      onPrefetchChat={isHub ? onPrefetchHistoryChat : undefined}
      onNewChat={isHub ? handleNewChat : undefined}
      onSearchMessages={isHub ? handleSearchMessages : undefined}
      onDraftSent={isHub ? handleDraftSent : undefined}
    />
  );
});

type TerminalLayout = ComponentProps<typeof Terminal>["layout"];
const fallbackTerminalLayouts = new Map<string, TerminalLayout>();
function defaultTerminalLayout(id: string): TerminalLayout {
  let layout = fallbackTerminalLayouts.get(id);
  if (!layout) {
    layout = { id: normalizeTerminalId(id) };
    fallbackTerminalLayouts.set(id, layout);
  }
  return layout;
}

const TerminalTabSlot = memo(function TerminalTabSlot({
  agentId,
  item,
  pane,
  active,
  selected,
  focused,
  closingTab,
  dark,
  isDesktop,
  onFocusPane,
  onUpdateLayout,
  onOpenPreview,
  onCreateTerminal,
  onCloseTab,
}: {
  agentId: string;
  item: WorkspaceTab;
  pane: Pane;
  active: boolean;
  selected: boolean;
  focused: boolean;
  closingTab: boolean;
  dark: boolean;
  isDesktop: boolean;
  onFocusPane: (pane: Pane) => void;
  onUpdateLayout: (
    agentId: string,
    tabId: string,
    change: (layout: TerminalLayout) => TerminalLayout,
  ) => void;
  onOpenPreview: (url: string, agentId: string, item: WorkspaceTab) => void;
  onCreateTerminal: (
    sessionId: string | undefined,
    agentId: string,
    pane: Pane,
  ) => void;
  onCloseTab: (tabId: string) => void;
}) {
  const handleFocus = useCallback(
    () => onFocusPane(pane),
    [onFocusPane, pane],
  );
  const handleLayoutChange = useCallback(
    (change: (layout: TerminalLayout) => TerminalLayout) =>
      onUpdateLayout(agentId, item.id, change),
    [onUpdateLayout, agentId, item.id],
  );
  const handleOpenLocalPreview = useCallback(
    (url: string) => {
      if (active) onOpenPreview(url, agentId, item);
    },
    [active, onOpenPreview, agentId, item],
  );
  const handleNew = useCallback(
    () => onCreateTerminal(item.sessionId, agentId, pane),
    [onCreateTerminal, item.sessionId, agentId, pane],
  );
  const handleClose = useCallback(
    () => onCloseTab(item.id),
    [onCloseTab, item.id],
  );
  const layout = item.terminalLayout ?? defaultTerminalLayout(item.id);
  return (
    <div
      className="tab-panel"
      data-visible={active}
      data-pane={pane}
      onPointerDownCapture={handleFocus}
      onFocusCapture={handleFocus}
      role="tabpanel"
      id={`panel-${encodeURIComponent(item.id)}`}
      aria-labelledby={`tab-${encodeURIComponent(item.id)}`}
      hidden={!selected}
      inert={!active}
      aria-hidden={!active}
    >
      <Suspense fallback={active ? <Loading /> : null}>
        <Terminal
          agentId={agentId}
          sessionId={item.sessionId}
          layout={layout}
          closingTab={closingTab}
          onLayoutChange={handleLayoutChange}
          focused={focused}
          dark={dark}
          onOpenLocalPreview={isDesktop ? handleOpenLocalPreview : undefined}
          onNew={handleNew}
          onClose={handleClose}
        />
      </Suspense>
    </div>
  );
});

const KeepTabOpenProvider = memo(function KeepTabOpenProvider({
  tabId,
  owner,
  preview,
  keepTab,
  children,
}: {
  tabId: string;
  owner: string;
  preview: boolean;
  keepTab: (id: string, agentId: string) => void;
  children: ReactNode;
}) {
  const value = useMemo(
    () => (preview ? () => keepTab(tabId, owner) : undefined),
    [preview, keepTab, tabId, owner],
  );
  return (
    <KeepConversationOpen value={value}>{children}</KeepConversationOpen>
  );
});
type WorkspaceTabTarget = { agentId: string; tab: WorkspaceTab };
type RevealTarget = { tabId: string; focusEntry?: boolean } & (
  | { topicId: string; runId?: never; comparisonId?: never; highlight?: never }
  | {
      runId: string;
      highlight?: ClipHighlight;
      topicId?: never;
      comparisonId?: never;
    }
  | { comparisonId: string; runId?: never; topicId?: never; highlight?: never }
);

function expandedChatPane(
  workspace: Workspace,
  compact: boolean,
): Pane | undefined {
  const { mainTab, sideTab, split, maximized, activeTab } = workspaceView(
    workspace,
    compact,
  );
  const isExpanded = (tab?: WorkspaceTab) =>
    (tab?.kind === "chat" || tab?.kind === "chats") &&
    Boolean(tab.expandedTopicId);
  if (isExpanded(activeTab)) return paneOf(activeTab!);
  if (!maximized && isExpanded(mainTab)) return "main";
  if (split && isExpanded(sideTab)) return "side";
}

function focusWorkspaceTab(id: string) {
  requestAnimationFrame(() =>
    document.getElementById(`tab-${encodeURIComponent(id)}`)?.focus(),
  );
}

function quickSearchType(tab?: WorkspaceTab): SearchType {
  switch (tab?.kind) {
    case "files":
      return "file";
    case "chat":
    case "draft":
      return "chat";
    case "topic":
      return "topic";
    default:
      return "all";
  }
}

const sharedWorkspaceId = "shared-conversations";

// Restoring a tab strip need only initialize the panels the user actually opens.
// Once opened, stateful tools keep their editors and unsaved changes.
function MountOnVisit({
  visible,
  fallback,
  children,
}: {
  visible: boolean;
  fallback?: ReactNode;
  children: ReactNode;
}) {
  const [visited, setVisited] = useState(visible);
  if (visible && !visited) setVisited(true);
  return visible || visited ? (
    <Suspense fallback={fallback}>{children}</Suspense>
  ) : null;
}

export type HubPrimaryPage = "agents" | "tasks" | "devices" | "settings";

export type HubNavigateTarget = {
  agentId?: string;
  chatId?: string;
  topicId?: string;
  runId?: string;
  requestId?: string;
  newChat?: boolean;
  openCreate?: boolean;
  createDraft?: CreateAgentDraftSeed;
  key: number;
};

type AgentDirectoryHost = {
  nodeDirectory: NodeOverview[];
  nodeFilter: string;
  sidebarState: AgentSidebarState;
  onNodeFilterChange: (next: string) => void;
  onSelectRemote: (node: NodeDescriptor, target: RemoteOpenTarget) => void;
};

export type HubWorkbenchHost = {
  // Cloud opens one encrypted tunnel at a time.
  deviceSelector?: ReactNode;
  directory?: AgentDirectoryHost;
  page: HubPrimaryPage;
  onPageChange: (page: HubPrimaryPage) => void;
  activeNode: NodeDescriptor;
  onSwitchDevice?: (nodeId: string) => void;
  renderNavigation: (navigation: NavigationSizing) => ReactNode;
  renderPage: (page: Exclude<HubPrimaryPage, "agents" | "tasks">) => ReactNode;
  navigateTarget?: HubNavigateTarget;
  onNavigateHandled?: (key: number) => void;
};

export type DesktopRemoteHost = AgentDirectoryHost & {
  activeNode: NodeDescriptor | null;
  route?: string;
  rttMs?: number;
  localOverview?: Overview;
  page: PrimaryPage;
  initialSettingsSection?: "usage";
  onPageChange: (page: PrimaryPage, settingsSection?: "usage") => void;
  onResumeAgents: () => void;
  navigateTarget?: HubNavigateTarget;
  onNavigateHandled?: (key: number) => void;
  onSelectLocal: (target?: {
    agentId?: string;
    chatId?: string;
    topicId?: string;
    runId?: string;
    newChat?: boolean;
    openCreate?: boolean;
    createDraft?: CreateAgentDraftSeed;
  }) => void;
  onReconnectSSH?: (nodeId: string) => Promise<void>;
};

export default function App({
  hub,
  desktopRemote,
}: {
  hub?: HubWorkbenchHost;
  desktopRemote?: DesktopRemoteHost;
} = {}) {
  const isHub = Boolean(hub);
  const isDesktopRemote = Boolean(desktopRemote?.activeNode);
  const isRemotePeer = isHub || isDesktopRemote;
  const activeRemoteNode =
    hub?.activeNode ?? desktopRemote?.activeNode ?? undefined;
  useUnsavedFileWarning();
  const { t, i18n } = useTranslation();
  const { preferences, updatePreferences } = usePreferences();
  const recentState = useRecentState();
  const draftKeys = useComposerDraftKeys();
  const draftActivity = useComposerDraftActivity();
  const overview = useQuery({
    queryKey: ["overview"],
    queryFn: fetchLocalOverview,
    staleTime: Infinity,
    select: selectWorkbenchOverview,
  });
  const pendingRequests = overview.data?.requests;
  const agentActivity = useMemo(
    () =>
      overview.data &&
      selectAgentActivity(overview.data, recentState.pinnedIds, draftKeys),
    [overview.data, recentState.pinnedIds, draftKeys],
  );

  useEffect(() => {
    if (pendingRequests) pruneQuestionDrafts(pendingRequests);
  }, [pendingRequests]);
  const awaitingInitialSetup =
    !hub &&
    !isDesktopRemote &&
    (overview.isPending || Boolean(overview.data?.permissionSettings?.needsSetup));
  useEffect(() => {
    if (!isRemotePeer && overview.isSuccess && !awaitingInitialSetup)
      return schedulePrimaryPagePrefetch();
  }, [isRemotePeer, overview.isSuccess, awaitingInitialSetup]);
  const providers = useProviders(!awaitingInitialSetup);
  const pluginsQueryResult = useQuery({
    ...pluginsQuery,
    enabled: !isRemotePeer,
  });
  const pluginViews = useMemo(
    () => collectEnabledPluginViews(pluginsQueryResult.data),
    [pluginsQueryResult.data],
  );
  const { pinned: pinnedPrimaryPluginViews } = useMemo(
    () =>
      orderPrimaryPluginViews(
        pluginViews.primary,
        preferences.pluginViewOrder,
        preferences.unpinnedPluginViews,
      ),
    [
      pluginViews.primary,
      preferences.pluginViewOrder,
      preferences.unpinnedPluginViews,
    ],
  );
  const [pluginViewReloadKeys, setPluginViewReloadKeys] = useState<
    Map<string, number>
  >(() => new Map());
  const [pluginTabTitles, setPluginTabTitles] = useState<Map<string, string>>(
    () => new Map(),
  );
  const reloadPluginView = useCallback((pluginId: string, viewId: string) => {
    const key = pluginViewKey(pluginId, viewId);
    setPluginViewReloadKeys((previous) => {
      const next = new Map(previous);
      next.set(key, (next.get(key) ?? 0) + 1);
      return next;
    });
  }, []);
  const availableConnections = providers.data?.filter((p) => p.available);
  const needsConnection = providers.isSuccess && !availableConnections?.length;
  const ownNodeDirectory = useNodeDirectory(!isHub && !desktopRemote);
  const directoryHost = desktopRemote ?? hub?.directory;
  const effectiveNodes =
    directoryHost?.nodeDirectory ??
    (isHub ? noNodes : ownNodeDirectory.data) ??
    noNodes;
  const [ownNodeFilter, setOwnNodeFilter] = useState("all");
  const nodeFilter = directoryHost?.nodeFilter ?? ownNodeFilter;
  const setNodeFilter = directoryHost?.onNodeFilterChange ?? setOwnNodeFilter;
  const agentOrder = useAgentOrder(
    agentActivity,
    draftActivity,
    effectiveNodes,
    directoryHost ? activeRemoteNode : undefined,
    desktopRemote?.localOverview,
  );
  const nodeRoutes = useMemo(
    () => new Map(effectiveNodes.map((n) => [n.node.nodeId, n.route ?? ""])),
    [effectiveNodes],
  );
  const adminNodes = effectiveNodes.map(({ node }) => node).filter(canManage);
  const [sshConnectOpen, setSshConnectOpen] = useState(false);
  const [attentionOpen, setAttentionOpen] = useState(false);
  const [attentionFocus, setAttentionFocus] = useState<{
    requestId?: string;
    agentId?: string;
    nonce: number;
  }>({ nonce: 0 });
  const [resolvedAttention, setResolvedAttention] = useState<
    ResolvedAttentionEntry[]
  >([]);
  const pendingScriptDecisions = usePendingScriptDecisions(overview.isSuccess);
  const attentionItems = useMemo(
    () =>
      selectAttentionItems({
        overview: overview.data,
        localOverview: desktopRemote?.localOverview,
        remoteNodes: effectiveNodes,
        scriptDecisions: pendingScriptDecisions.data,
        localNodeId: (overview.data as { localNodeId?: string } | undefined)
          ?.localNodeId,
        activeRemoteNode,
        fallbackTopicTitle: t("chat.topic"),
        cliSourceFallback: t("script.cliRequest"),
      }),
    [
      overview.data,
      desktopRemote?.localOverview,
      effectiveNodes,
      pendingScriptDecisions.data,
      activeRemoteNode,
      t,
    ],
  );
  const recordResolvedAttention = useCallback(
    (entry: ResolvedAttentionEntry) => {
      setResolvedAttention((prev) => [entry, ...prev].slice(0, 50));
    },
    [],
  );
  const agentStorageKey = hub
    ? `lever:hub:agent:${hub.activeNode.nodeId}`
    : desktopRemote?.activeNode
      ? `lever:node:agent:${desktopRemote.activeNode.nodeId}`
      : "lever:agent";
  const workspaceStorageKey = hub
    ? `lever:hub:workspaces:${hub.activeNode.nodeId}`
    : desktopRemote?.activeNode
      ? `lever:node:workspaces:${desktopRemote.activeNode.nodeId}`
      : "lever:workspaces";
  const [selected, setSelected] = useState(
    () =>
      (hub?.navigateTarget?.agentId ?? desktopRemote?.navigateTarget?.agentId) ||
      localStorage.getItem(agentStorageKey) ||
      "",
  );
  const [create, setCreate] = useState<{
    nodeId?: string;
    defaultAgent?: Agent;
    source?: Agent;
  }>();
  const createDraftRef = useRef<CreateAgentDraftSeed | undefined>(undefined);
  const [localPage, setLocalPage] = useState<PrimaryPage>("agents");
  const page: PrimaryPage = hub
    ? hub.page === "agents"
      ? "agents"
      : hub.page === "tasks"
        ? "tasks"
        : hub.page === "settings"
          ? "settings"
          : ("plugin:hub:devices" as PrimaryPage)
    : (desktopRemote?.page ?? localPage);
  const setPage = useCallback(
    (next: PrimaryPage) => {
      if (hub) {
        if (next === "agents" || next === "tasks" || next === "settings") {
          hub.onPageChange(next);
        }
        return;
      }
      if (desktopRemote) {
        desktopRemote.onPageChange(next);
        return;
      }
      setLocalPage(next);
    },
    [hub, desktopRemote],
  );
  const openAttentionInbox = useCallback(
    (target?: { requestId?: string; agentId?: string }) => {
      setPage("agents");
      setAttentionOpen(true);
      if (target?.requestId || target?.agentId) {
        setAttentionFocus((prev) => ({
          requestId: target.requestId,
          agentId: target.agentId,
          nonce: prev.nonce + 1,
        }));
      }
    },
    [setPage],
  );
  const toggleAttentionInbox = useCallback(() => {
    if (page === "agents" && attentionOpen) {
      setAttentionOpen(false);
    } else {
      openAttentionInbox();
    }
  }, [page, attentionOpen, openAttentionInbox]);
  const resumeAgents = () => {
    if (desktopRemote) desktopRemote.onResumeAgents();
    else setPage("agents");
  };
  const activePrimaryPlugin = useMemo(
    () => (isRemotePeer ? null : parsePluginPrimaryPage(page)),
    [isRemotePeer, page],
  );
  const hubAllowedTools = useMemo<readonly WorkspaceTool[] | undefined>(() => {
    if (!activeRemoteNode) return undefined;
    const node = activeRemoteNode;
    const tools: WorkspaceTool[] = [];
    if (canUseFiles(node)) {
      tools.push("files", "diff");
    }
    if (
      node.accessLevel === "admin" &&
      node.features?.includes("terminal_v1")
    ) {
      tools.push("terminal");
    }
    if (canManage(node)) {
      tools.push("profile");
    }
    return tools;
  }, [activeRemoteNode]);
  useEffect(() => {
    if (
      activePrimaryPlugin &&
      pluginsQueryResult.isSuccess &&
      !pluginViews.byKey.has(activePrimaryPlugin.key)
    ) {
      setPage("agents");
    }
  }, [activePrimaryPlugin, pluginsQueryResult.isSuccess, pluginViews.byKey]);
  const [pluginTarget, setPluginTarget] = useState<string>();
  const [providerTarget, setProviderTarget] = useState<{
    id?: string;
    pluginId?: string;
  }>();
  const [generalSettingsTarget, setGeneralSettingsTarget] = useState(0);
  const [browserComputerTarget, setBrowserComputerTarget] = useState(0);
  const [changeActionsDialog, setChangeActionsDialog] = useState<{
    open: boolean;
    agentId?: string;
  }>({ open: false });
  const [updatesTarget, setUpdatesTarget] = useState(0);
  const [usageStatsTarget, setUsageStatsTarget] = useState(() =>
    desktopRemote?.initialSettingsSection === "usage" ? 1 : 0,
  );
  const [shortcutsTarget, setShortcutsTarget] = useState(0);
  const openGeneralSettings = useCallback(() => {
    setProviderTarget(undefined);
    setGeneralSettingsTarget((count) => count + 1);
    setPage("settings");
  }, [setPage]);
  const openBrowserComputerSettings = useCallback(() => {
    setProviderTarget(undefined);
    setBrowserComputerTarget((count) => count + 1);
    setPage("settings");
  }, [setPage]);
  const openUpdatesSettings = useCallback(() => {
    setProviderTarget(undefined);
    setUpdatesTarget((count) => count + 1);
    setPage("settings");
  }, [setPage]);
  const openUsageStats = useCallback(() => {
    if (desktopRemote?.activeNode) {
      desktopRemote.onPageChange("settings", "usage");
      return;
    }
    setProviderTarget(undefined);
    setUsageStatsTarget((count) => count + 1);
    setPage("settings");
  }, [desktopRemote, setPage]);
  const openShortcutSettings = useCallback(() => {
    setProviderTarget(undefined);
    setShortcutsTarget((count) => count + 1);
    setPage("settings");
  }, [setPage]);
  const desktopUpdates = useDesktopUpdates({
    onOpenUpdates: openUpdatesSettings,
    viewingUpdates: page === "settings",
  });
  const [selectedAutomation, setSelectedAutomation] = useState<string>();
  const [tasksOpened, setTasksOpened] = useState(
    () => desktopRemote?.page === "tasks",
  );
  const [taskAlert, setTaskAlert] = useState(false);
  const [revealTask, setRevealTask] = useState<TaskDestination>();
  const onTaskLocated = useCallback(() => setRevealTask(undefined), []);
  const [forward, setForward] = useState<{
    message: MessageQuote;
    sourceChatId?: string;
  }>();
  const [workspaceSearch, setWorkspaceSearch] = useState<{
    key: number;
    type: SearchType;
    scope?: SearchScope;
    initialQuery?: string;
    initialSubViewId?: string;
    fileSource?: AgentFileSource;
    returnFocus: HTMLElement | null;
  }>();
  const [recentCommandIds, setRecentCommandIds] = useState<string[]>(() =>
    readRecentCommands(),
  );
  const paletteAutomations = useQuery({
    ...automationsQuery,
    enabled: !isRemotePeer && Boolean(workspaceSearch),
    retry: false,
  });
  const sessionWatchesBySession = useSessionWatchesBySession(
    overview.isSuccess,
  );
  const [remoteNavTarget, setRemoteNavTarget] = useState<{
    key: string;
    chatId?: string;
    topicId?: string;
    runId?: string;
  }>();
  const [sidebar, setSidebar] = useState(
    () => !(isHub && typeof window !== "undefined" && window.innerWidth <= 760),
  );
  useEffect(() => {
    if (!isHub || typeof window === "undefined") return;
    const mq = window.matchMedia("(max-width: 760px)");
    const sync = (event: MediaQueryListEvent) => {
      setSidebar(!event.matches);
    };
    mq.addEventListener("change", sync);
    return () => mq.removeEventListener("change", sync);
  }, [isHub]);
  const workbench = useRef<HTMLElement>(null);
  const [compactWorkbench, setCompactWorkbench] = useState(false);
  const [composerInsertions, setComposerInsertions] = useState(
    () => new Map<string, ComposerInsertion>(),
  );
  const [messagePositions] = useState<MessagePositions>(() => new Map());
  useEffect(
    () =>
      queryClient.getQueryCache().subscribe((event) => {
        if (event.type !== "removed") return;
        // A reading position is only usable while its history is cached.
        const positionKey = messagePositionKeyForRemovedQuery(
          event.query.queryKey,
        );
        if (positionKey) messagePositions.delete(positionKey);
      }),
    [messagePositions],
  );
  const lastConversation = useRef(new Map<string, string>());
  const [floatingBrowser, setFloatingBrowser] = useState("");
  const [closingTerminals, setClosingTerminals] = useState<Set<string>>(
    () => new Set(),
  );
  const pendingTerminalCloses = useRef(new Set<string>());
  const closedTabs = useRef<WorkspaceTabTarget[]>([]);
  const focusAfterClose = useRef<{ agentId: string; id: string } | undefined>(
    undefined,
  );
  const focusSequence = useRef(0);
  const handledFocusKey = useRef(0);
  const [focusComposer, setFocusComposer] = useState<
    { tabId: string; key: number } | undefined
  >();
  const requestFocusComposer = useCallback((tabId?: string) => {
    setFocusComposer(
      tabId ? { tabId, key: ++focusSequence.current } : undefined,
    );
  }, []);
  const onComposerFocused = useCallback((key?: number) => {
    if (key !== undefined) handledFocusKey.current = key;
    else setFocusComposer(undefined);
  }, []);
  const revealSequence = useRef(0);
  const handledRevealKey = useRef(0);
  const [revealEntry, setRevealEntry] = useState<
    (RevealTarget & { key: number }) | undefined
  >();
  const requestReveal = useCallback((target?: RevealTarget) => {
    setRevealEntry(
      target ? { ...target, key: ++revealSequence.current } : undefined,
    );
  }, []);
  const onRevealed = useCallback((key?: number) => {
    if (key !== undefined) handledRevealKey.current = key;
    else setRevealEntry(undefined);
  }, []);
  useEffect(() => {
    const observer = new ResizeObserver(([entry]) => {
      if (entry.contentRect.width > 0)
        setCompactWorkbench(entry.contentRect.width <= 700);
    });
    observer.observe(workbench.current!);
    return () => observer.disconnect();
  }, []);
  const reduceMotion = usePrefersReducedMotion();
  const { dark, theme, setTheme } = useTheme();
  useGlobalAnalyticsSignals(page, !hub);
  const {
    cursors: readCursors,
    focused,
    markRead,
    markConversationsRead,
  } = useConversationReadState(
    overview.data?.conversations,
    recentState.touchConversations,
  );
  useEffect(() => {
    recentState.syncServerCleared(overview.data?.conversations);
    recentState.syncServerPinned(overview.data?.conversations);
  }, [
    overview.data?.conversations,
    recentState.syncServerCleared,
    recentState.syncServerPinned,
  ]);
  const seenTaskReminders = useRef(new Set<string>());
  const seenScriptNotifications = useRef(new Set<string>());
  const notifyTaskReminder = useEffectEvent((notice: TaskReminderNotice) => {
    if (seenTaskReminders.current.has(notice.id)) return;
    seenTaskReminders.current.add(notice.id);
    if (page !== "tasks") setTaskAlert(true);
    const title = notice.title || t("tasks.untitled");
    const overdue = Date.now() > notice.dueAt;
    const heading = notice.snoozed
      ? t("tasks.reminder.toastSnoozedTitle")
      : overdue
        ? t("tasks.reminder.toastOverdueTitle")
        : t("tasks.reminder.toastTitle");
    if (hasDesktopNotifications && preferences.desktopNotifications) {
      void Notifications.show(
        notice.id,
        { kind: "task", taskId: notice.taskId },
        heading,
        title,
      ).catch((error: unknown) => console.warn("Task notification", error));
    }
    toast(heading, {
      id: `task-reminder:${notice.id}`,
      description: title,
      duration: 12_000,
      action: {
        label: t("tasks.reminder.viewTask"),
        onClick: () => showTasks(notice.taskId, "card"),
      },
      cancel: {
        label: t("tasks.reminder.snooze15m"),
        onClick: () => {
          void api(
            `/tasks/issues/${notice.taskId}/remind-snooze`,
            { minutes: 15 },
            "POST",
          )
            .then(() => {
              void queryClient.invalidateQueries({
                queryKey: ["issues"],
              });
              toast.success(t("tasks.reminder.snoozed", { count: 15 }));
            })
            .catch((error: unknown) =>
              toast.error(
                error instanceof Error ? error.message : String(error),
              ),
            );
        },
      },
    });
  });
  const agentNoticeToastsRef = useRef(new Map<string, Set<string | number>>());
  const requestNoticeToastsRef = useRef(new Map<string, string | number>());
  const isNoticeVisibleRef = useRef<(target: NotificationTarget) => boolean>(
    () => false,
  );
  const forgetAgentToast = (
    toastId: string | number,
    convKey: string,
    requestId?: string,
  ) => {
    if (convKey) {
      const bucket = agentNoticeToastsRef.current.get(convKey);
      if (bucket) {
        bucket.delete(toastId);
        if (bucket.size === 0) agentNoticeToastsRef.current.delete(convKey);
      }
    }
    if (requestId && requestNoticeToastsRef.current.get(requestId) === toastId) {
      requestNoticeToastsRef.current.delete(requestId);
    }
  };
  const notifyAgentActivity = useEffectEvent((notice: AgentNotice) => {
    const agentName = queryClient
      .getQueryData<Overview>(["overview"])
      ?.agents.find((agent) => agent.id === notice.agentId)?.name;
    const title = t(`agents.notification.${notice.kind}`);
    const detailParts = [
      agentName,
      notice.target.topicId && notice.sessionTitle && notice.sessionTitle !== agentName
        ? notice.sessionTitle
        : undefined,
      isAttentionNoticeKind(notice.kind) &&
      notice.requestTitle &&
      notice.requestTitle !== "Agent needs your input" &&
      notice.requestTitle !== "Tool permission"
        ? notice.requestTitle
        : undefined,
    ].filter(Boolean);
    const description = detailParts.join(" · ");
    const windowFocused =
      typeof document !== "undefined" &&
      document.visibilityState === "visible" &&
      document.hasFocus();
    if (windowFocused) {
      if (
        isAttentionNoticeKind(notice.kind) &&
        page === "agents" &&
        attentionOpen
      ) {
        return;
      }
      if (
        !shouldShowInAppNotice(notice, {
          windowFocused,
          conversationVisible: isNoticeVisibleRef.current(notice.target),
          desktopNotifications: preferences.desktopNotifications,
        })
      ) {
        return;
      }
      const convKey = agentNoticeConversationKey(notice.target);
      const toastId = `agent-notice:${notice.id}`;
      const options = {
        id: toastId,
        description: description || undefined,
        duration: isAttentionNoticeKind(notice.kind) ? 12_000 : 5_000,
        action: notice.target.chatId
          ? {
              label: t("agents.notification.open"),
              onClick: () => {
                toast.dismiss(toastId);
                forgetAgentToast(toastId, convKey, notice.requestId);
                void openNotifiedConversation(notice.target);
              },
            }
          : undefined,
        onDismiss: () => forgetAgentToast(toastId, convKey, notice.requestId),
        onAutoClose: () => forgetAgentToast(toastId, convKey, notice.requestId),
      };
      if (notice.kind === "failed") {
        toast.error(title, options);
      } else if (isAttentionNoticeKind(notice.kind) || notice.kind === "unknown") {
        toast.warning(title, options);
      } else {
        toast(title, options);
      }
      if (convKey) {
        let bucket = agentNoticeToastsRef.current.get(convKey);
        if (!bucket) {
          bucket = new Set();
          agentNoticeToastsRef.current.set(convKey, bucket);
        }
        bucket.add(toastId);
      }
      if (notice.requestId) {
        requestNoticeToastsRef.current.set(notice.requestId, toastId);
      }
      return;
    }
    if (!hasDesktopNotifications || !preferences.desktopNotifications) return;
    const inlineApproval =
      notice.kind === "approval" && notice.requestId
        ? {
            requestId: notice.requestId,
            nodeId: notice.nodeId,
            detail: notice.requestDetail,
            canControl: activeRemoteNode ? activeRemoteNode.canControl !== false : true,
            hasCustomOptions: notice.requestHasCustomOptions,
            allowLabel: t("chat.allow"),
            denyLabel: t("chat.deny"),
          }
        : undefined;
    void Notifications.show(
      notice.id,
      notice.target,
      title,
      description || agentName || "",
      inlineApproval,
    ).catch((error: unknown) => console.warn("Agent notification", error));
  });
  useEffect(() => {
    if (!isDesktop) return;
    void Tray.setDesktopNotifications(preferences.desktopNotifications).catch(
      () => undefined,
    );
  }, [preferences.desktopNotifications]);
  // Subscribe BEFORE or alongside initial overview fetch so events emitted
  // during bootstrap are never missed in the snapshot-to-subscribe gap.
  useEffect(() => {
    if (activeRemoteNode && !activeRemoteNode.online) return;
    const observeAgent = observeAgentNotifications((notice) =>
      notifyAgentActivity(notice),
    );
    return connectEvents(0, (event) => {
      observeAgent(event);
      if (
        event.type === "request" &&
        event.request &&
        event.request.status !== "pending"
      ) {
        const toastId = requestNoticeToastsRef.current.get(event.request.id);
        if (toastId !== undefined) {
          toast.dismiss(toastId);
          requestNoticeToastsRef.current.delete(event.request.id);
        }
        if (hasDesktopNotifications) {
          void Notifications.dismiss(event.request.id).catch(() => undefined);
        }
      }
      if (event.type === "script-decision") {
        void queryClient.invalidateQueries({ queryKey: ["script-decisions"] });
      }
      if (event.type === "task-reminder" && event.taskReminder) {
        notifyTaskReminder(event.taskReminder);
      }
      if (event.type === "script-notification" && event.scriptNotification) {
        const notice = event.scriptNotification;
        if (seenScriptNotifications.current.has(notice.id)) return;
        if (seenScriptNotifications.current.size >= 256) {
          const oldest = seenScriptNotifications.current.values().next().value;
          if (oldest !== undefined) seenScriptNotifications.current.delete(oldest);
        }
        seenScriptNotifications.current.add(notice.id);
        const overviewData = queryClient.getQueryData<Overview>(["overview"]);
        const matchedConv =
          event.conversation ??
          (event.sessionId
            ? overviewData?.conversations.find(
                (item) =>
                  item.id === event.sessionId &&
                  (!event.nodeId || event.nodeId === item.nodeId),
              )
            : undefined);
        const topicId =
          matchedConv?.kind === "topic" ? matchedConv.id : undefined;
        const target: NotificationTarget = {
          kind: "chat",
          chatId: event.chatId || "",
          topicId,
          runId: event.runId || undefined,
        };
        const toastId = `script-notify:${notice.id}`;
        const toastOptions = {
          id: toastId,
          description: notice.body || undefined,
          action:
            target.chatId && !isNoticeVisibleRef.current(target)
              ? {
                  label: t("agents.notification.open"),
                  onClick: () => {
                    toast.dismiss(toastId);
                    void openNotifiedConversation(target);
                  },
                }
              : undefined,
        };
        if (notice.severity === "error") {
          toast.error(notice.title, toastOptions);
        } else {
          toast(notice.title, toastOptions);
        }
        if (hasDesktopNotifications && preferences.desktopNotifications) {
          void Notifications.show(
            toastId,
            target,
            notice.title,
            notice.body || "",
          ).catch(() => {});
        }
      }
    });
  }, [activeRemoteNode?.nodeId, activeRemoteNode?.online]);
  useEffect(() => {
    localStorage.setItem(agentStorageKey, selected);
  }, [agentStorageKey, selected]);
  const agents = overview.data?.agents ?? noAgents;
  const projects = overview.data?.projects ?? noProjects;
  const agent = agents.find((a) => a.id === selected);
  const sharedWorkspace = selected === sharedWorkspaceId;
  const remoteSelection = !isHub && !desktopRemote && selected.startsWith("node/") ? selected.split("/") : undefined;
  const remoteNode = effectiveNodes.find(({ node }) => node.nodeId === remoteSelection?.[1]);
  const createTarget =
    activeRemoteNode && create?.nodeId === activeRemoteNode.nodeId
      ? activeRemoteNode
      : adminNodes.find((node) => node.nodeId === create?.nodeId);
  if (
    !agent &&
    !sharedWorkspace &&
    !remoteSelection &&
    agents.length > 0 &&
    (isRemotePeer || (agents.length === 1 && !agents[0].archived))
  ) {
    const preferred =
      agentOrder.agents.find((item) => !item.archived) ??
      agents.find((item) => !item.archived) ??
      agents[0];
    if (preferred) choose(preferred.id);
  }
  const chats = useMemo(
    () => overview.data?.chats.filter((c) => c.agentId === selected) ?? [],
    [overview.data?.chats, selected],
  );
  const activityChats = useMemo(
    () =>
      agentActivity?.chats.filter((chat) => chat.agentId === selected) ?? [],
    [agentActivity?.chats, selected],
  );
  const firstChat = useMemo(
    () => preferredAgentChat(activityChats, selected),
    [activityChats, selected],
  );
  const fallback = useMemo<Workspace>(
    () => ({
      tabs: firstChat
        ? [
            {
              id: chatHubTabId(selected),
              kind: "chats",
              title: t("workspace.chat"),
              chatId: firstChat.id,
            },
          ]
        : [],
      selected: firstChat ? chatHubTabId(selected) : "",
    }),
    [firstChat, selected, t],
  );
  const {
    workspaces,
    workspace,
    openTab: openWorkspaceTab,
    keepTab,
    closeTabs,
    replaceTab,
    updateTerminalLayout,
    updateBrowserLocation,
    updateBrowserProfile,
    setChatTopic,
    updateChatHub,
    selectTab: selectWorkspaceTab,
    focusPane,
    moveTab,
    toggleSidePane,
    toggleSideMaximized,
    resizePanes,
  } = useWorkspaces(selected, fallback, workspaceStorageKey);
  const allChats = overview.data?.chats ?? noChats;
  const tabStrips = useMemo(() => {
    const strips: Record<Pane, WorkspaceTab[]> = { main: [], side: [] };
    if (!agent && !sharedWorkspace) return strips;
    const chatTitles = new Map(
      allChats.map((chat) => [chat.id, displayChatTitle(chat, t)]),
    );
    const topicTitles = new Map(
      overview.data?.conversations.map((item) => [item.id, item.title]),
    );
    for (const tab of workspace.tabs) {
      let title = tab.title;
      if (tab.kind === "chats") title = t("workspace.chat");
      else if (tab.kind === "chat") title = chatTitles.get(tab.id) ?? title;
      else if (tab.kind === "topic")
        title = topicTitles.get(tab.topic.sessionId) || title;
      else if (tab.kind === "browser" && (tab.htmlPreview || tab.url))
        title = tab.title || tab.url || t("workspace.browser");
      else if (tab.kind === "plugin") {
        const key = pluginViewKey(tab.pluginView.pluginId, tab.pluginView.viewId);
        const live = pluginViews.byKey.get(key);
        title = pluginTabTitles.get(tab.id) || live?.view.title || tab.title;
        strips[paneOf(tab)].push({
          ...tab,
          title,
          pluginView: {
            ...tab.pluginView,
            icon: live?.view.icon ?? tab.pluginView.icon,
            revision: live?.pluginRevision ?? tab.pluginView.revision,
          },
        });
        continue;
      } else if (!tab.file && tab.kind !== "shared")
        title = t(`workspace.${tab.kind}`);
      strips[paneOf(tab)].push({ ...tab, title });
    }
    return strips;
  }, [
    agent,
    sharedWorkspace,
    allChats,
    overview.data?.conversations,
    workspace.tabs,
    pluginViews.byKey,
    pluginTabTitles,
    t,
  ]);
  const tabAgents = useMemo(() => {
    const map = new Map<string, Agent>();
    if (!agent) return map;
    const chatsById = new Map(allChats.map((chat) => [chat.id, chat]));
    const agentsById = new Map(agents.map((item) => [item.id, item]));
    for (const tab of workspace.tabs) {
      if (tab.kind !== "chat") continue;
      const chat = chatsById.get(tab.id);
      if (chat && chat.agentId !== agent.id) {
        const owner = agentsById.get(chat.agentId);
        if (owner) map.set(tab.id, owner);
      }
    }
    return map;
  }, [agent, allChats, agents, workspace.tabs]);
  const {
    mainTab,
    sideTab,
    sideVisible,
    activePane,
    activeTab,
    compactTopic,
    split,
    maximized,
  } = workspaceView(
    agent || sharedWorkspace ? workspace : fallback,
    compactWorkbench,
  );
  const isNoticeConversationVisible = (target: NotificationTarget) => {
    if (page !== "agents" || target.kind !== "chat" || !target.chatId) {
      return false;
    }
    const visibleTabs =
      sideVisible && sideTab ? [mainTab, sideTab] : [mainTab];
    return visibleTabs.some((tab) => {
      if (!tab) return false;
      if (target.topicId) {
        return (
          (tab.kind === "topic" && tab.topic.sessionId === target.topicId) ||
          ((tab.kind === "chat" || tab.kind === "chats") &&
            tab.expandedTopicId === target.topicId)
        );
      }
      return (
        (tab.kind === "chat" &&
          tab.id === target.chatId &&
          !tab.expandedTopicId) ||
        (tab.kind === "chats" &&
          !tab.expandedTopicId &&
          tab.chatMode !== "draft" &&
          (tab.chatMode === "all"
            ? tab.sendChatId === target.chatId || tab.chatId === target.chatId
            : tab.chatId === target.chatId))
      );
    });
  };
  isNoticeVisibleRef.current = isNoticeConversationVisible;
  useEffect(() => {
    if (agentNoticeToastsRef.current.size === 0) return;
    for (const [convKey, toastIds] of agentNoticeToastsRef.current) {
      const sep = convKey.indexOf(":");
      const chatId = sep >= 0 ? convKey.slice(0, sep) : convKey;
      const rawTopic = sep >= 0 ? convKey.slice(sep + 1) : "main";
      const target: NotificationTarget = {
        kind: "chat",
        chatId,
        topicId: rawTopic === "main" ? undefined : rawTopic,
      };
      if (!isNoticeVisibleRef.current(target)) continue;
      for (const id of toastIds) toast.dismiss(id);
      agentNoticeToastsRef.current.delete(convKey);
    }
  }, [page, selected, mainTab, sideTab, sideVisible]);
  const activeFocusComposer =
    focusComposer &&
    focusComposer.key !== handledFocusKey.current &&
    page === "agents" &&
    focusComposer.tabId === activeTab?.id
      ? focusComposer
      : undefined;
  useEffect(() => {
    const closing = focusAfterClose.current;
    if (
      !closing ||
      workspaces[closing.agentId]?.tabs.some((tab) => tab.id === closing.id)
    )
      return;
    focusAfterClose.current = undefined;
    if (closing.agentId === selected && page === "agents") {
      if (activeTab) focusWorkspaceTab(activeTab.id);
      else
        workbench.current
          ?.querySelector<HTMLElement>(".workspace-start h2")
          ?.focus();
    }
  }, [workspaces, selected, page, activeTab]);
  const searchTab = page === "agents" && agent ? activeTab : undefined;
  function sessionIdFor(tab?: WorkspaceTab) {
    if (tab?.kind === "topic") return tab.topic.sessionId;
    if ((tab?.kind === "chat" || tab?.kind === "chats") && tab.expandedTopicId)
      return tab.expandedTopicId;
    if (tab?.kind === "shared") return tab.id;
    const chatId =
      tab?.kind === "chats"
        ? tab.chatMode === "draft"
          ? undefined
          : tab.chatMode === "all"
            ? (tab.sendChatId ?? tab.chatId)
            : tab.chatId
        : tab?.kind === "chat"
          ? tab.id
          : tab?.reviewChatId;
    if (chatId)
      return overview.data?.conversations.find(
        (item) => item.chatId === chatId && item.kind === "main",
      )?.id;
  }
  const selectedSessionId = sessionIdFor(activeTab);
  const selectedDraftKey =
    activeTab?.kind === "draft"
      ? activeTab.id
      : activeTab?.kind === "chats" && !activeTab.expandedTopicId
        ? activeTab.chatMode === "draft"
          ? draftChatId(selected)
          : activeTab.chatMode === "all"
            ? (activeTab.sendChatId ?? activeTab.chatId)
            : activeTab.chatId
        : activeTab?.kind === "chat" && !activeTab.expandedTopicId
          ? activeTab.id
          : undefined;
  const [sidebarInteracting, setSidebarInteracting] = useState(false);
  const [revealClearedNonce, setRevealClearedNonce] = useState(0);
  const [autoClearNowMs, setAutoClearNowMs] = useState(() => Date.now());
  const autoClearDays = preferences.sidebarAutoClearDays;
  const autoClearNoticeHours = preferences.sidebarAutoClearNoticeHours;

  useEffect(() => {
    if (autoClearDays === null) return;
    const refresh = () => setAutoClearNowMs(Date.now());
    refresh();
    const timer = window.setInterval(refresh, 60_000);
    const onVisibility = () => {
      if (document.visibilityState === "visible") refresh();
    };
    document.addEventListener("visibilitychange", onVisibility);
    window.addEventListener("focus", refresh);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", onVisibility);
      window.removeEventListener("focus", refresh);
    };
  }, [autoClearDays, autoClearNoticeHours]);

  const openSessionIds = useMemo(() => {
    const allWorkspaces = selected
      ? { ...workspaces, [selected]: workspace }
      : workspaces;
    return collectOpenSessionIds(
      allWorkspaces,
      overview.data?.conversations ?? [],
      selectedSessionId,
    );
  }, [
    workspaces,
    workspace,
    selected,
    overview.data?.conversations,
    selectedSessionId,
  ]);

  const prevOpenSessionIdsRef = useRef<Set<string> | null>(null);
  useEffect(() => {
    const prev = prevOpenSessionIdsRef.current;
    if (prev) {
      const closed: string[] = [];
      for (const id of prev) {
        if (!openSessionIds.has(id)) closed.push(id);
      }
      if (closed.length)
        recentState.touchConversations(closed, { minIntervalMs: 60_000 });
    }
    prevOpenSessionIdsRef.current = new Set(openSessionIds);
  }, [openSessionIds, recentState.touchConversations]);

  useEffect(() => {
    if (page === "agents" && selectedSessionId) {
      recentState.touchConversations([selectedSessionId], {
        minIntervalMs: 60_000,
      });
    }
  }, [page, selectedSessionId, recentState.touchConversations]);

  const autoClearPlan = useMemo(() => {
    if (autoClearDays === null || !agentActivity) {
      return noAutoClearPlan;
    }
    const warnings = new Map<string, AutoClearEvaluation>();
    const due: Conversation[] = [];
    const agentsById = new Map(
      agentActivity.agents.map((item) => [item.id, item]),
    );
    const chatsById = new Map(
      agentActivity.chats.map((item) => [item.id, item]),
    );
    const runsBySession = new Map<string, WorkbenchOverview["runs"]>();
    for (const run of agentActivity.runs) {
      const list = runsBySession.get(run.sessionId);
      if (list) list.push(run);
      else runsBySession.set(run.sessionId, [run]);
    }
    const pendingSessions = new Set(
      agentActivity.requests.map((request) => request.sessionId),
    );
    for (const conversation of agentActivity.conversations) {
      const owner = agentsById.get(conversation.agentId);
      const chat = chatsById.get(conversation.chatId);
      if (!owner || owner.archived || !chat) continue;
      const sessionRuns = runsBySession.get(conversation.id);
      const hasActiveOrWaitingRun = Boolean(
        sessionRuns?.some(
          (run) =>
            (run.status !== "queued" && run.status !== "paused") || run.waiting,
        ),
      );
      const hasPausedOrQueuedRun = Boolean(
        sessionRuns?.some(
          (run) => run.status === "paused" || run.status === "queued",
        ),
      );
      const draftKey = conversationDraftKey(conversation);
      const unread =
        conversation.unreadSequence > (readCursors[conversation.id] ?? 0);
      const clearedSequence = Math.max(
        recentState.cleared[conversation.id] ?? 0,
        conversation.clearedSequence ?? 0,
      );
      const pinned =
        recentState.pinnedIds.has(conversation.id) ||
        (conversation.pinnedAt ?? 0) > 0;
      const evaluation = evaluateAutoClear(
        {
          id: conversation.id,
          unreadSequence: conversation.unreadSequence,
          clearedSequence,
          hasForegroundActivity: hasSidebarActivity(conversation),
          unread,
          hasActiveOrWaitingRun,
          hasPausedOrQueuedRun,
          pending: pendingSessions.has(conversation.id),
          hasDraft: draftKeys.has(draftKey),
          hasActiveWatch: Boolean(
            sessionWatchesBySession.get(conversation.id)?.hasActive,
          ),
          pinned,
          openInTab: openSessionIds.has(conversation.id),
          lastActiveAtMs: conversationAutoClearBaseMs(
            conversation,
            chat,
            recentState.touched[conversation.id],
          ),
        },
        {
          autoClearDays,
          noticeHours: autoClearNoticeHours,
          nowMs: autoClearNowMs,
        },
      );
      if (evaluation.phase === "warning") {
        warnings.set(conversation.id, evaluation);
      } else if (evaluation.phase === "due") {
        due.push(conversation);
      }
    }
    return warnings.size === 0 && due.length === 0
      ? noAutoClearPlan
      : { warnings, due };
  }, [
    autoClearDays,
    autoClearNoticeHours,
    autoClearNowMs,
    agentActivity,
    readCursors,
    recentState.cleared,
    recentState.pinnedIds,
    recentState.touched,
    draftKeys,
    openSessionIds,
    sessionWatchesBySession,
  ]);

  useEffect(() => {
    if (
      !overview.isSuccess ||
      autoClearDays === null ||
      sidebarInteracting ||
      autoClearPlan.due.length === 0
    ) {
      return;
    }
    const items = autoClearPlan.due;
    const ids = items.map((item) => item.id);
    recentState.clearConversations(items);
    toast(t("agents.autoClearedToast", { count: items.length }), {
      id: `sidebar-auto-clear:${ids.join(",")}`,
      duration: 8000,
      action: {
        label: t("agents.autoClearUndo"),
        onClick: () => recentState.restoreConversations(ids),
      },
      cancel: {
        label: t("agents.autoClearViewCleared"),
        onClick: () => {
          setPage("agents");
          setSidebar(true);
          setRevealClearedNonce((count) => count + 1);
        },
      },
    });
  }, [
    overview.isSuccess,
    autoClearDays,
    sidebarInteracting,
    autoClearPlan.due,
    recentState.clearConversations,
    recentState.restoreConversations,
    t,
  ]);
  const activeSessionId =
    activeTab?.sessionId ?? activeTab?.diff?.sessionId ?? selectedSessionId;
  const gitConversation = useMemo(
    () =>
      overview.data?.conversations.find((item) => item.id === activeSessionId),
    [activeSessionId, overview.data?.conversations],
  );
  const gitSessionId =
    activeTab?.kind === "shared" ||
    (gitConversation?.usesAgentScope &&
      !gitConversation.workingCopyId &&
      !gitConversation.comparison)
      ? undefined
      : activeSessionId;
  const gitAgent = gitConversation && activeTab?.kind !== "shared"
    ? agents.find((item) => item.id === gitConversation.agentId)
    : agent;
  const gitRoots = useGitRoots(gitAgent?.id, gitAgent?.profile.roots, gitSessionId);
  const canOpenDiff = !!gitRoots.data?.length;
  function contextualTool(tab: WorkspaceTab, source?: WorkspaceTab) {
    if (tab.kind === "browser")
      return {
        ...tab,
        sourceConversation:
          source?.kind === "chats"
            ? source.chatMode === "draft"
              ? draftChatId(selected)
              : (source.chatMode === "all"
                  ? (source.sendChatId ?? source.chatId)
                  : source.chatId) ?? source.id
            : source?.kind === "draft" || isConversationTab(source)
              ? source.id
              : lastConversation.current.get(selected),
      };
    if (
      tab.kind === "terminal" &&
      (source?.kind === "topic" ||
        source?.kind === "chat" ||
        source?.kind === "chats")
    )
      return {
        ...tab,
        sessionId:
          source.kind === "topic"
            ? source.topic.sessionId
            : (source.expandedTopicId ?? tab.sessionId),
      };
    if (tab.kind !== "diff" || source?.kind === "shared") return tab;
    if (
      (source?.kind === "chat" || source?.kind === "chats") &&
      source.expandedTopicId
    )
      return toolTab("diff", source.expandedTopicId);
    // A Chat can contain only Topics and have no main session yet.
    const chatId =
      source?.kind === "chats"
        ? source.chatMode === "draft"
          ? draftChatId(selected)
          : source.chatMode === "all"
            ? (source.sendChatId ?? source.chatId)
            : source.chatId
        : source?.kind === "chat" || source?.kind === "draft"
          ? source.id
          : source?.reviewChatId;
    if (chatId)
      return { ...tab, id: `diff:chat:${chatId}`, reviewChatId: chatId };
    return toolTab("diff", source?.sessionId ?? sessionIdFor(source));
  }
  function openTerminalPreview(
    url: string,
    agentId: string,
    terminal: WorkspaceTab,
  ) {
    const { id, title } = toolTab("browser");
    const session = overview.data?.conversations.find(
      (item) => item.agentId === agentId && item.id === terminal.sessionId,
    );
    const sourceConversation = terminal.sessionId
      ? session?.kind === "main"
        ? session.chatId
        : "topic:" + terminal.sessionId
      : lastConversation.current.get(agentId);
    openTab(
      { id, title, kind: "browser", url, sourceConversation },
      agentId,
      paneOf(terminal) === "main" ? "side" : "main",
    );
  }
  const openBrowserFromEvent = useEventCallback((url: string, agentId: string) => {
    const targetAgent = agentId || agent?.id;
    if (!targetAgent) return;
    const { id, title } = toolTab("browser");
    openTab(
      {
        id,
        title,
        kind: "browser",
        url,
        sourceConversation: lastConversation.current.get(targetAgent),
      },
      targetAgent,
      "side",
    );
  });
  useEffect(() => {
    const onOpenBrowser = (event: Event) => {
      const detail = (event as CustomEvent<{ url?: string; agentId?: string }>).detail;
      if (detail?.url) {
        openBrowserFromEvent(detail.url, detail.agentId ?? "");
      }
    };
    const onOpenRemoteAgent = (event: Event) => {
      const detail = (
        event as CustomEvent<{
          nodeId?: string;
          agentId?: string;
          chatId?: string;
          topicId?: string;
          runId?: string;
        }>
      ).detail;
      if (detail?.nodeId && detail?.agentId) {
        const key = `node/${detail.nodeId}/${detail.agentId}`;
        setRemoteNavTarget({
          key,
          chatId: detail.chatId,
          topicId: detail.topicId,
          runId: detail.runId,
        });
        setSelected(key);
        setPage("agents");
        setWorkspaceSearch(undefined);
      }
    };
    window.addEventListener("lever:open-browser", onOpenBrowser);
    window.addEventListener("lever:open-remote-agent", onOpenRemoteAgent);
    return () => {
      window.removeEventListener("lever:open-browser", onOpenBrowser);
      window.removeEventListener("lever:open-remote-agent", onOpenRemoteAgent);
    };
  }, [openBrowserFromEvent]);
  function showWorkspaceSearch({
    type = "all",
    scope,
    initialQuery = "",
    initialSubViewId,
    trigger = document.activeElement,
  }: {
    type?: SearchType;
    scope?: SearchScope;
    initialQuery?: string;
    initialSubViewId?: string;
    trigger?: Element | null;
  } = {}) {
    const sessionId = searchTab
      ? (searchTab.sessionId ?? searchTab.diff?.sessionId ?? selectedSessionId)
      : undefined;
    setWorkspaceSearch((current) => ({
      key: (current?.key ?? 0) + 1,
      type,
      scope,
      initialQuery,
      initialSubViewId,
      fileSource:
        !scope && agent
          ? {
              kind: "agent",
              id: agent.id,
              sessionId,
              workingCopyId: searchTab?.workingCopyId,
            }
          : undefined,
      returnFocus: trigger instanceof HTMLElement ? trigger : null,
    }));
  }
  function canPreviewConversation(tab: WorkspaceTab) {
    if (tab.kind === "chats") return false;
    const keys =
      tab.kind === "chat" && tab.expandedTopicId
        ? [tab.id, tab.expandedTopicId]
        : [tab.topic?.sessionId ?? tab.id];
    return (
      keys.every(
        (key) => !composerInsertions.has(key) && !hasStoredComposerInput(key),
      ) &&
      !pendingRequests?.some(
        (r) => hasQuestionDraft(r.id) && r.sessionId === sessionIdFor(tab),
      )
    );
  }
  function openTab(
    tab: WorkspaceTab,
    agentId = selected,
    pane?: Pane,
    {
      mode = "browse",
      activatePane = true,
    }: {
      mode?: "browse" | "keep";
      activatePane?: boolean;
    } = {},
  ) {
    prefetchConversation(tab);
    if (
      activatePane &&
      (tab.kind === "chats" ||
        tab.kind === "chat" ||
        tab.kind === "topic" ||
        tab.kind === "draft")
    )
      lastConversation.current.set(agentId, tab.id);
    openWorkspaceTab(tab, agentId, pane, {
      canPreview:
        mode === "browse" && isConversationTab(tab) && tab.kind !== "chats"
          ? canPreviewConversation
          : undefined,
      activatePane,
    });
  }
  function rememberConversation(id: string) {
    const tab = workspace.tabs.find((tab) => tab.id === id);
    if (
      tab?.kind === "chats" ||
      tab?.kind === "chat" ||
      tab?.kind === "topic" ||
      tab?.kind === "draft"
    )
      lastConversation.current.set(selected, id);
  }
  function selectTab(id: string) {
    if (id === floatingBrowser) setFloatingBrowser("");
    const tab = workspace.tabs.find((item) => item.id === id);
    if (tab) prefetchConversation(tab);
    rememberConversation(id);
    selectWorkspaceTab(id);
  }
  const isSelected = (id: string) => id === mainTab?.id || id === sideTab?.id;
  const isVisible = (id: string) =>
    (!maximized && id === mainTab?.id) || (split && id === sideTab?.id);
  const openHtmlTab = useEventCallback(
    (owner: string, source: string, preview: HtmlPreview, file: string) => {
      if (page !== "agents" || selected !== owner || !isVisible(source)) return;
      const id = `browser:html:${JSON.stringify([source, file])}`;
      openTab(
        {
          id,
          kind: "browser",
          title: preview.title,
          htmlPreview: preview.src,
          sourceConversation: source,
        },
        owner,
        source === mainTab?.id ? "side" : "main",
      );
      focusWorkspaceTab(id);
    },
  );
  const { recent, forgetClosed } = useRecentConversations(
    selected,
    page === "agents" && agent && !maximized ? mainTab : undefined,
    page === "agents" && agent && split ? sideTab : undefined,
  );
  const panels = useMemo(() => {
    const panels: {
      key: string;
      owner: string;
      agent?: Agent;
      tab: WorkspaceTab;
      inTabStrip: boolean;
    }[] =
      agent || sharedWorkspace
        ? workspace.tabs
            .filter((tab) => tab.kind !== "terminal")
            .map((tab) => ({
              key: conversationRetentionKey(tab),
              owner: selected,
              agent,
              tab,
              inTabStrip: true,
            }))
        : [];
    const mountedKeys = new Set(
      panels.map((item) => `${item.owner}:${item.key}`),
    );
    for (const entry of recent) {
      const entryKey = conversationRetentionKey(entry.tab);
      if (mountedKeys.has(`${entry.agentId}:${entryKey}`)) continue;
      const retainedChatId =
        entry.tab.kind === "chats" && entry.tab.chatMode === "chat"
          ? entry.tab.chatId
          : undefined;
      if (
        retainedChatId &&
        !allChats.some(
          (chat) =>
            chat.id === retainedChatId && chat.agentId === entry.agentId,
        )
      ) {
        continue;
      }
      const owner = overview.data?.agents.find(
        (item) => item.id === entry.agentId,
      );
      // Replacing a preview or switching chats inside a hub tab leaves the
      // prior transcript warm in one of the bounded recent-panel slots.
      if (owner) {
        mountedKeys.add(`${owner.id}:${entryKey}`);
        panels.push({
          key: entryKey,
          owner: owner.id,
          agent: owner,
          tab: entry.tab,
          inTabStrip: false,
        });
      }
    }
    // Tab order only belongs to the strip. Keep mounted panel keys in DOM order.
    return panels.sort(
      (a, b) =>
        a.owner.localeCompare(b.owner) || a.key.localeCompare(b.key),
    );
  }, [
    agent,
    allChats,
    sharedWorkspace,
    workspace.tabs,
    selected,
    recent,
    overview.data?.agents,
  ]);
  const mainTopicId = maximized ? undefined : mainTab?.topic?.sessionId;
  const sideTopicId = split ? sideTab?.topic?.sessionId : undefined;
  const visibleTopicIds = useMemo(
    () => [mainTopicId, sideTopicId].filter((id): id is string => !!id),
    [mainTopicId, sideTopicId],
  );
  function prefetchAgent(id: string) {
    if (id === selected) return;
    const target = workspaces[id];
    if (target) {
      const { mainTab, sideTab, maximized, split } = workspaceView(
        target,
        compactWorkbench,
      );
      if (mainTab && !maximized) prefetchConversation(mainTab);
      if (sideTab && split) prefetchConversation(sideTab);
    } else {
      const chat = agentActivity
        ? preferredAgentChat(agentActivity.chats, id)
        : undefined;
      if (chat)
        prefetchConversation({ id: chat.id, kind: "chat", title: chat.title });
    }
  }
  function choose(id: string) {
    setSelected(id);
    if (innerWidth < 760) setSidebar(false);
  }
  function openAgentProfile(id: string) {
    openTab(toolTab("profile"), id);
    choose(id);
  }
  function switchAgent(id: string) {
    prefetchAgent(id);
    choose(id);
  }
  function openSharedConversation(conversation: SharedConversation) {
    const { id, provider, runtime, title } = conversation;
    const shared = { id, provider, runtime };
    const tabId = sharedConversationKey(shared);
    const existing = workspaces[sharedWorkspaceId]?.tabs.find(
      (tab) => tab.id === tabId,
    );
    openTab(
      {
        id: tabId,
        kind: "shared",
        shared,
        title: title || t("shared.untitled"),
      },
      sharedWorkspaceId,
      existing ? paneOf(existing) : "main",
    );
    choose(sharedWorkspaceId);
    setPage("agents");
  }
  const showTasks = useCallback(
    (id?: string, kind: TaskDestination["kind"] = "task") => {
      if (!isRemotePeer) prefetchPrimaryPage("tasks");
      setTasksOpened(true);
      setTaskAlert(false);
      setRevealTask(id ? { id, kind } : undefined);
      setPage("tasks");
    },
    [isRemotePeer, setPage],
  );
  function openChatInHub(
    agentId: string,
    chatId: string,
    {
      chatMode = "chat",
      pane,
      activatePane = true,
      clearExpandedTopic = false,
      keepAggregateIfActive = false,
      preserveExistingMode = false,
    }: {
      chatMode?: ChatHubMode;
      pane?: Pane;
      activatePane?: boolean;
      clearExpandedTopic?: boolean;
      keepAggregateIfActive?: boolean;
      preserveExistingMode?: boolean;
    } = {},
  ): string {
    const tabs = workspaceFor(agentId)?.tabs ?? [];
    const hubId = chatHubTabId(agentId);
    const existingHub = tabs.find(
      (item): item is Extract<WorkspaceTab, { kind: "chats" }> =>
        item.id === hubId && item.kind === "chats",
    );
    const resolvedMode = preserveExistingMode
      ? existingHub?.chatMode
      : keepAggregateIfActive &&
          existingHub &&
          (existingHub.chatMode === "all" || existingHub.chatMode === undefined)
        ? existingHub.chatMode
        : chatMode;
    const resolvedChatId =
      preserveExistingMode && existingHub?.chatId ? existingHub.chatId : chatId;
    openTab(
      {
        id: hubId,
        kind: "chats",
        title: t("workspace.chat"),
        ...(resolvedMode !== undefined
          ? { chatMode: resolvedMode }
          : { chatMode: undefined }),
        chatId: resolvedChatId,
        ...(clearExpandedTopic ? { expandedTopicId: undefined } : {}),
      },
      agentId,
      primaryTabPane(tabs, hubId, pane),
      { mode: "keep", activatePane },
    );
    return hubId;
  }
  function detachChatToOtherPane(
    agentId: string,
    sourceTabId: string,
    chatId: string,
    title: string,
  ) {
    const tabs = workspaceFor(agentId)?.tabs ?? [];
    const source = tabs.find((item) => item.id === sourceTabId);
    const chat = overview.data?.chats.find((item) => item.id === chatId);
    openTab(
      {
        id: chatId,
        kind: "chat",
        title: chat ? displayChatTitle(chat, t) : title,
      },
      agentId,
      source ? oppositePane(paneOf(source)) : "side",
      { mode: "keep" },
    );
  }
  function openChat(chatId: string, agentId: string, title: string): string {
    const tabs = workspaceFor(agentId)?.tabs ?? [];
    const detached = tabs.find(
      (item) => item.kind === "chat" && item.id === chatId,
    );
    let tabId: string;
    if (detached) {
      const chat = overview.data?.chats.find((item) => item.id === chatId);
      openTab(
        { id: chatId, kind: "chat", title: chat?.title ?? title },
        agentId,
        paneOf(detached),
      );
      tabId = chatId;
    } else {
      tabId = openChatInHub(agentId, chatId, {
        chatMode: "chat",
        clearExpandedTopic: true,
      });
    }
    choose(agentId);
    setPage("agents");
    return tabId;
  }
  function showAutomations(id?: string) {
    if (id) setSelectedAutomation(id);
    prefetchPrimaryPage("automations");
    setPage("automations");
  }
  function openRun(
    run: RunLocation & { agentId: string },
    title: string,
    options?: { sideBySide?: boolean; sourceSessionId?: string },
  ) {
    if (options?.sideBySide && page === "agents" && agent) {
      const pane = companionPaneFor(agent.id, options.sourceSessionId);
      if (run.topic) {
        const topic = overview.data?.conversations.find(
          ({ id }) => id === run.sessionId,
        );
        const id = "topic:" + run.sessionId;
        openTab(
          {
            id,
            kind: "topic",
            title: topic?.title || title,
            topic: { chatId: run.chatId, sessionId: run.sessionId },
          },
          agent.id,
          pane,
        );
        requestFocusComposer(undefined);
        if (run.runId) requestReveal({ tabId: id, runId: run.runId });
        return;
      }
      const chat = overview.data?.chats.find((item) => item.id === run.chatId);
      openTab(
        {
          id: run.chatId,
          kind: "chat",
          title: chat ? displayChatTitle(chat, t) : title,
        },
        agent.id,
        pane,
      );
      requestFocusComposer(undefined);
      requestReveal({ tabId: run.chatId, runId: run.runId });
      return;
    }
    let revealedChatTabId = run.chatId;
    if (run.topic) {
      const topic = overview.data?.conversations.find(
        ({ id }) => id === run.sessionId,
      );
      openTopicTab(
        run.chatId,
        run.sessionId,
        run.agentId,
        topic?.title || title,
      );
      choose(run.agentId);
      setPage("agents");
    } else {
      revealedChatTabId = openChat(run.chatId, run.agentId, title);
    }
    requestFocusComposer(undefined);
    if (run.runId) {
      requestReveal({
        tabId: run.topic ? "topic:" + run.sessionId : revealedChatTabId,
        runId: run.runId,
      });
    }
  }
  function openTaskChat(execution: TaskExecution, title: string) {
    if (execution.topic || execution.automationId) openRun(execution, title);
    else openChat(execution.chatId, execution.agentId, title);
  }
  function openLinkedConversation(
    target: ConversationLinkAttrs,
    mode?: OpenConversationMode,
  ) {
    const data = queryClient.getQueryData<Overview>(["overview"]);
    const session = data?.conversations.find((item) => item.id === target.id);
    const chatId = session?.chatId || target.chatId;
    const chat = chatId
      ? data?.chats.find((item) => item.id === chatId)
      : undefined;
    if (!session || !chat) {
      toast.info(t("composer.sourceUnavailable"));
      return;
    }
    const highlight: ClipHighlight | undefined = target.runId
      ? {
          ...(target.role ? { role: target.role } : {}),
          ...(target.quote ? { quote: target.quote } : {}),
          ...(target.prefix ? { prefix: target.prefix } : {}),
          ...(target.suffix ? { suffix: target.suffix } : {}),
        }
      : undefined;
    openConversation(
      chat.id,
      session.kind === "topic" ? session.id : undefined,
      target.runId || undefined,
      { mode, highlight },
    );
  }
  const showPlugin = useCallback(
    (id?: string) => {
      if (!isRemotePeer) prefetchPrimaryPage("plugins");
      setPluginTarget(id);
      setPage("plugins");
    },
    [isRemotePeer, setPage],
  );
  const showProviderSettings = useCallback(
    (id?: string, pluginId?: string) => {
      setProviderTarget({ id, pluginId });
      setPage("settings");
    },
    [setPage],
  );
  const showChannel = useCallback(
    (channel: string) => showPlugin(channel === "feishu" ? "lever.feishu" : channel),
    [showPlugin],
  );
  function newChat(agentId: string, pane?: Pane) {
    const tabs = workspaceFor(agentId)?.tabs ?? [];
    const hubId = chatHubTabId(agentId);
    const existingHub = tabs.find(
      (item): item is Extract<WorkspaceTab, { kind: "chats" }> =>
        item.id === hubId && item.kind === "chats",
    );
    const openStandaloneDraft =
      pane === "side" && (!existingHub || paneOf(existingHub) === "main");
    const tab: WorkspaceTab = openStandaloneDraft
      ? {
          id: draftChatId(agentId),
          kind: "draft",
          title: t("workspace.newChat"),
        }
      : {
          id: hubId,
          kind: "chats",
          title: t("workspace.chat"),
          chatMode: "draft",
          ...(existingHub?.chatId ? { chatId: existingHub.chatId } : {}),
          expandedTopicId: undefined,
        };
    openTab(
      tab,
      agentId,
      openStandaloneDraft ? "side" : primaryTabPane(tabs, hubId, pane),
      { mode: openStandaloneDraft ? "browse" : "keep" },
    );
    choose(agentId);
    requestAnimationFrame(() =>
      document
        .getElementById(`panel-${encodeURIComponent(tab.id)}`)
        ?.querySelector<HTMLElement>('[role="textbox"]')
        ?.focus(),
    );
    return tab;
  }
  function openNewWorkspaceChat(agentId: string) {
    setPage("agents");
    newChat(agentId, "main");
  }
  function finishDraft(
    agentId: string,
    chatId: string,
    focus: boolean,
    fallbackPane?: Pane,
  ) {
    const id = draftChatId(agentId);
    const tabs = workspaceFor(agentId)?.tabs ?? [];
    if (tabs.some((tab) => tab.kind === "draft" && tab.id === id)) {
      replaceTab(
        id,
        { id: chatId, kind: "chat", title: t("workspace.newChat") },
        agentId,
        fallbackPane,
      );
      if (focus) requestFocusComposer(chatId);
      if (lastConversation.current.get(agentId) === id)
        lastConversation.current.set(agentId, chatId);
      return;
    }
    const hubId = openChatInHub(agentId, chatId, {
      chatMode: "chat",
      pane: fallbackPane,
      activatePane: focus,
      clearExpandedTopic: true,
    });
    updateChatHub(agentId, { sendChatId: chatId });
    if (focus) requestFocusComposer(hubId);
    if (lastConversation.current.get(agentId) === id)
      lastConversation.current.set(agentId, hubId);
  }
  function composerTarget(preferred?: string) {
    const isConversation = (tab: WorkspaceTab) =>
      tab.kind === "chats" ||
      tab.kind === "chat" ||
      tab.kind === "topic" ||
      tab.kind === "draft";
    const source =
      preferred && !workspace.tabs.some((tab) => tab.id === preferred)
        ? overview.data?.conversations.find(
            (item) =>
              item.agentId === selected &&
              (item.kind === "topic" ? "topic:" + item.id : item.chatId) ===
                preferred,
          )
        : undefined;
    if (source && source.kind !== "topic") {
      openChatInHub(selected, source.chatId, { chatMode: "chat" });
      return source.chatId;
    }
    const restored: WorkspaceTab | undefined = source
      ? {
          id: "topic:" + source.id,
          kind: "topic",
          title: source.title,
          topic: { chatId: source.chatId, sessionId: source.id },
        }
      : undefined;
    const target =
      workspace.tabs.find(
        (tab) => tab.id === preferred && isConversation(tab),
      ) ??
      restored ??
      workspace.tabs.find(
        (tab) =>
          tab.id === lastConversation.current.get(selected) &&
          isConversation(tab),
      ) ??
      [mainTab, sideTab].find((tab) => tab && isConversation(tab)) ??
      (chats[0]
        ? ({
            id: chatHubTabId(selected),
            kind: "chats",
            title: t("workspace.chat"),
            chatId: chats[0].id,
          } satisfies WorkspaceTab)
        : newChat(selected, "main"));
    openTab(target, selected, undefined, {
      mode: target.kind === "chats" ? "keep" : "browse",
    });
    if (target.kind === "topic") return target.topic.sessionId;
    if (target.kind === "chats") {
      if (target.expandedTopicId) return target.expandedTopicId;
      if (target.chatMode === "draft") return draftChatId(selected);
      return (
        (target.chatMode === "all"
          ? (target.sendChatId ?? target.chatId)
          : target.chatId) ??
        chats[0]?.id ??
        draftChatId(selected)
      );
    }
    if (target.kind === "chat" && target.expandedTopicId)
      return target.expandedTopicId;
    return target.id;
  }
  function addToChat(reference: Reference) {
    insertIntoComposer({
      id: crypto.randomUUID(),
      composer: composerTarget(),
      kind: "reference",
      reference,
    });
  }
  function addBrowserContext(context: BrowserContext, source?: string) {
    const composer = composerTarget(source);
    const id = crypto.randomUUID();
    if ("file" in context) {
      insertIntoComposer({
        kind: "files",
        composer,
        id,
        files: [context.file],
      });
      return;
    }
    const { element } = context;
    const label = element.text
      ? element.tag + " «" + element.text.slice(0, 60) + "»"
      : element.tag;
    insertIntoComposer({
      kind: "reference",
      composer,
      id,
      reference: {
        kind: "browserElement",
        name: label + " · " + new URL(element.url).host,
        path: "",
        element,
      },
    });
  }
  const insertIntoComposer = useCallback((insertion: ComposerInsertion) => {
    setComposerInsertions((current) =>
      new Map(current).set(insertion.composer, insertion),
    );
  }, []);
  const insertQuote = useCallback(
    (composer: string, quote: MessageQuote) => {
      insertIntoComposer({
        id: crypto.randomUUID(),
        composer,
        kind: "quote",
        quote,
      });
    },
    [insertIntoComposer],
  );
  function workspaceFor(agentId: string) {
    return agentId === selected ? workspace : workspaces[agentId];
  }
  function companionPaneFor(ownerId: string, sessionId?: string): Pane {
    const targetTabs = workspaceFor(ownerId)?.tabs ?? [];
    const sourceTab =
      page === "agents" && ownerId === selected
        ? ((sessionId
            ? targetTabs.find((tab) => tab.id === `topic:${sessionId}`)
            : undefined) ?? activeTab)
        : undefined;
    return companionPane(targetTabs, sourceTab ? paneOf(sourceTab) : undefined);
  }
  function conversationTabState(conversation: Conversation) {
    const target = workspaceFor(conversation.agentId);
    if (conversation.kind === "topic") {
      const id = "topic:" + conversation.id;
      if (target?.previews?.main === id || target?.previews?.side === id)
        return "preview";
      return target?.tabs.some((tab) => tab.id === id) ? "open" : "closed";
    }
    const id = conversation.chatId;
    if (target?.previews?.main === id || target?.previews?.side === id)
      return "preview";
    return target?.tabs.some(
      (tab) =>
        (tab.kind === "chat" && tab.id === id) ||
        (tab.kind === "chats" &&
          tab.chatMode === "chat" &&
          tab.chatId === id),
    )
      ? "open"
      : "closed";
  }
  function openTopicTab(
    chatId: string,
    sessionId: string,
    agentId: string,
    title: string,
    {
      pane: preferredPane,
      mode = "browse",
      revealInChat,
    }: {
      pane?: Pane;
      mode?: "browse" | "keep";
      revealInChat?: { comparisonId?: string };
    } = {},
  ) {
    const id = `topic:${sessionId}`;
    const targetTabs = workspaceFor(agentId)?.tabs ?? [];
    const detachedChat = targetTabs.find(
      (item) => item.kind === "chat" && item.id === chatId,
    );
    const parentTabId = detachedChat ? chatId : chatHubTabId(agentId);
    const { topicPane, chatPane } = resolveTopicPanes({
      tabs: targetTabs,
      chatId: parentTabId,
      topicTabId: id,
      preferredPane,
      revealInChat: !!revealInChat,
    });
    if (revealInChat && chatPane) {
      const { comparisonId } = revealInChat;
      if (detachedChat) {
        openTab(detachedChat, agentId, chatPane, { activatePane: false });
      } else {
        openChatInHub(agentId, chatId, {
          chatMode: "chat",
          pane: chatPane,
          activatePane: false,
          keepAggregateIfActive: !comparisonId,
        });
      }
      requestReveal({
        tabId: parentTabId,
        focusEntry: false,
        ...(comparisonId ? { comparisonId } : { topicId: sessionId }),
      });
    }
    openTab(
      {
        id,
        kind: "topic",
        title: title.replace(/\s+/g, " ").slice(0, 80),
        topic: { chatId, sessionId },
      },
      agentId,
      topicPane,
      { mode },
    );
    requestFocusComposer(id);
  }
  function openTopic(view: SessionView, quote?: MessageQuote) {
    const { session, root } = view;
    queryClient.setQueryData(["session", session.id, "info"], view);
    openTopicTab(
      session.chatId,
      session.id,
      session.agentId,
      session.title ||
        root?.input ||
        root?.quote?.text ||
        root?.attachments[0]?.name ||
        t("chat.topic"),
    );
    if (quote) insertQuote(session.id, quote);
  }
  function openComparisonTopic(session: Session) {
    const chat = overview.data?.chats.find(
      (item) => item.id === session.chatId,
    );
    const topic = overview.data?.conversations.find(
      (item) => item.id === session.id,
    );
    openTopicTab(
      session.chatId,
      session.id,
      session.agentId,
      topic?.title || chat?.title || t("chat.topic"),
    );
    choose(session.agentId);
  }
  function locateComparison(
    origin: NonNullable<Session["comparison"]>,
    sourceSessionId?: string,
  ) {
    const chat = overview.data?.chats.find((item) => item.id === origin.chatId);
    if (!chat) return;
    const tabs = workspaceFor(chat.agentId)?.tabs ?? [];
    const detached = tabs.find(
      (item) => item.kind === "chat" && item.id === chat.id,
    );
    const parentTabId = detached ? chat.id : chatHubTabId(chat.agentId);
    const targetPane = locateChatPane({
      tabs,
      chatId: parentTabId,
      sourceTopicTabId: sourceSessionId
        ? `topic:${sourceSessionId}`
        : undefined,
    });
    if (detached) {
      openTab(
        { id: chat.id, kind: "chat", title: displayChatTitle(chat, t) },
        chat.agentId,
        targetPane,
      );
    } else {
      openChatInHub(chat.agentId, chat.id, {
        chatMode: "chat",
        pane: targetPane,
        clearExpandedTopic: true,
      });
    }
    choose(chat.agentId);
    setPage("agents");
    requestFocusComposer(undefined);
    requestReveal({ tabId: parentTabId, comparisonId: origin.id });
  }
  function selectChatTopic(agentId: string, tabId: string, topicId?: string) {
    setChatTopic(agentId, tabId, topicId);
    requestFocusComposer(topicId ? tabId : undefined);
  }
  function openConversation(
    chatId: string,
    topicId?: string,
    runId?: string,
    {
      mode,
      fromSidebar,
      highlight,
    }: {
      mode?: OpenConversationMode;
      fromSidebar?: boolean;
      highlight?: ClipHighlight;
    } = {},
  ): string | undefined {
    const data = queryClient.getQueryData<Overview>(["overview"]);
    const chat = data?.chats.find((item) => item.id === chatId);
    if (!chat) return undefined;
    const target = workspaceFor(chat.agentId);
    const targetTabs = target?.tabs ?? [];
    const pane =
      mode === "other"
        ? target &&
          workspaceView(target, compactWorkbench).activePane === "side"
          ? "main"
          : "side"
        : undefined;
    const tabMode = mode ? "keep" : "browse";
    const inlinePane =
      fromSidebar && !mode && target
        ? expandedChatPane(target, compactWorkbench)
        : undefined;
    let openedTabId = chatHubTabId(chat.agentId);
    if (inlinePane) {
      const detached = targetTabs.find(
        (item) =>
          item.kind === "chat" &&
          item.id === chatId &&
          paneOf(item) === inlinePane,
      );
      if (detached) {
        openTab(detached, chat.agentId, inlinePane);
        openedTabId = detached.id;
      } else {
        openedTabId = openChatInHub(chat.agentId, chatId, {
          chatMode: "chat",
          pane: inlinePane,
          keepAggregateIfActive: Boolean(topicId),
        });
      }
      selectChatTopic(chat.agentId, openedTabId, topicId);
      requestReveal(undefined);
    } else if (topicId) {
      const topic = data?.conversations.find((item) => item.id === topicId);
      const comparison = topic?.comparison;
      openedTabId = `topic:${topicId}`;
      openTopicTab(
        chatId,
        topicId,
        chat.agentId,
        topic?.title || t("chat.topic"),
        {
          pane,
          mode: tabMode,
          revealInChat:
            fromSidebar &&
            mode !== "other" &&
            topic &&
            (!comparison || comparison.chatId === chatId)
              ? { comparisonId: comparison?.id }
              : undefined,
        },
      );
    } else if (mode === "other") {
      openedTabId = chatId;
      openTab(
        { id: chatId, kind: "chat", title: displayChatTitle(chat, t) },
        chat.agentId,
        pane ?? "side",
        { mode: "keep" },
      );
    } else {
      const detached = targetTabs.find(
        (item) => item.kind === "chat" && item.id === chatId,
      );
      if (detached) {
        openedTabId = chatId;
        openTab(
          { id: chatId, kind: "chat", title: displayChatTitle(chat, t) },
          chat.agentId,
          paneOf(detached),
          { mode: tabMode },
        );
        if (fromSidebar && !mode) setChatTopic(chat.agentId, chatId);
      } else {
        openedTabId = openChatInHub(chat.agentId, chatId, {
          chatMode: "chat",
          clearExpandedTopic: Boolean(
            (fromSidebar && !mode) || (runId && !topicId),
          ),
        });
      }
    }
    choose(chat.agentId);
    setPage("agents");
    if (runId) {
      requestFocusComposer(undefined);
      requestReveal({ tabId: openedTabId, runId, highlight });
    }
    return openedTabId;
  }
  const openNotifiedConversation = useEffectEvent(
    async ({
      kind,
      taskId,
      chatId,
      topicId,
      runId,
      requestId,
      section,
    }: NotificationTarget) => {
      if (kind === "inbox") {
        openAttentionInbox({ requestId });
        return;
      }
      if (kind === "settings") {
        if (section === "usage") {
          openUsageStats();
        } else if (section === "updates") {
          openUpdatesSettings();
        } else {
          openGeneralSettings();
        }
        return;
      }
      if (kind === "task" && taskId) {
        showTasks(taskId, "card");
        return;
      }
      if (!chatId) return;
      const data = queryClient.getQueryData<Overview>(["overview"]);
      if (!data?.chats.some((chat) => chat.id === chatId)) {
        if (desktopRemote?.activeNode) {
          const localChat = desktopRemote.localOverview?.chats.find(
            (c) => c.id === chatId,
          );
          if (localChat) {
            desktopRemote.onSelectLocal({
              agentId: localChat.agentId,
              chatId,
              topicId,
              runId,
            });
            return;
          }
        }
        await overview.refetch();
      }
      openConversation(chatId, topicId, runId);
    },
  );
  const handleHubNavigate = useEffectEvent(
    async (target: HubNavigateTarget) => {
      if (target.openCreate) {
        createDraftRef.current = target.createDraft;
        setCreate({ defaultAgent: agent });
      } else if (target.newChat && target.agentId) {
        newChat(target.agentId, "main");
        setPage("agents");
      } else if (target.chatId) {
        const data = queryClient.getQueryData<Overview>(["overview"]);
        if (!data?.chats.some((chat) => chat.id === target.chatId)) {
          await overview.refetch();
        }
        openConversation(target.chatId, target.topicId, target.runId);
        if (innerWidth < 760) setSidebar(false);
      } else if (target.agentId) {
        switchAgent(target.agentId);
        setPage("agents");
      }
      if (target.requestId) {
        const recordId = `hub-record-${target.requestId}`;
        let attempts = 0;
        const scrollRecord = () => {
          const el = document.getElementById(recordId);
          if (el) {
            el.scrollIntoView({ behavior: "smooth", block: "center" });
            return;
          }
          if (++attempts < 24) {
            window.setTimeout(scrollRecord, 125);
          }
        };
        window.setTimeout(scrollRecord, 100);
      }
      (hub ?? desktopRemote)?.onNavigateHandled?.(target.key);
    },
  );
  const lastHubNavigateKey = useRef<number | undefined>(undefined);
  const activeNavigateTarget =
    hub?.navigateTarget ?? desktopRemote?.navigateTarget;
  useEffect(() => {
    const target = activeNavigateTarget;
    if (!target || !overview.isSuccess) return;
    if (lastHubNavigateKey.current === target.key) return;
    lastHubNavigateKey.current = target.key;
    void handleHubNavigate(target);
  }, [activeNavigateTarget, overview.isSuccess]);
  useEffect(() => {
    if (!hasDesktopNotifications || !overview.isSuccess) return;
    const openClick = () => {
      void Notifications.takeClick()
        .then((target) => target && openNotifiedConversation(target))
        .catch((error: unknown) =>
          console.warn("Open Agent notification", error),
        );
    };
    const unsubscribe =
      desktopEvents.leverAgentNotificationClicked.on(openClick);
    openClick();
    return unsubscribe;
  }, [overview.isSuccess]);
  function locateTopic(chatId: string, sessionId: string) {
    const chat = overview.data?.chats.find((item) => item.id === chatId);
    if (!chat) return;
    const tabs = workspaceFor(chat.agentId)?.tabs ?? [];
    const detached = tabs.find(
      (item) => item.kind === "chat" && item.id === chatId,
    );
    const parentTabId = detached ? chatId : chatHubTabId(chat.agentId);
    const targetPane = locateChatPane({
      tabs,
      chatId: parentTabId,
      sourceTopicTabId: `topic:${sessionId}`,
    });
    if (detached) {
      openTab(
        { id: chatId, kind: "chat", title: displayChatTitle(chat, t) },
        chat.agentId,
        targetPane,
      );
    } else {
      openChatInHub(chat.agentId, chatId, {
        chatMode: "chat",
        pane: targetPane,
        keepAggregateIfActive: true,
        clearExpandedTopic: true,
      });
    }
    choose(chat.agentId);
    setPage("agents");
    requestReveal({ tabId: parentTabId, topicId: sessionId });
  }
  function findInlineTopicTab(
    agentId: string,
    sessionId: string,
  ): Extract<WorkspaceTab, { kind: "chat" | "chats" }> | undefined {
    const targetWorkspace = workspaceFor(agentId);
    if (!targetWorkspace) return undefined;
    const view = workspaceView(targetWorkspace, compactWorkbench);
    const hasAgentChats =
      overview.data?.chats.some((item) => item.agentId === agentId) ?? false;
    const matched = resolveOpenTopicTab({
      tabs: targetWorkspace.tabs,
      sessionId,
      activeTab: view.activeTab,
      mainTab: view.mainTab,
      sideTab: view.sideTab,
      split: view.split,
      maximized: view.maximized,
      hasAgentChats,
    });
    return matched && (matched.kind === "chat" || matched.kind === "chats")
      ? matched
      : undefined;
  }
  function focusInlineTopicTab(
    tab: Extract<WorkspaceTab, { kind: "chat" | "chats" }>,
    agentId: string,
  ) {
    openTab(tab, agentId, paneOf(tab), { mode: "keep" });
    if (revealEntry?.tabId === tab.id) requestReveal(undefined);
    requestFocusComposer(tab.id);
  }
  function focusTopicComposer(view: SessionView) {
    const { session } = view;
    const inlineTab = findInlineTopicTab(session.agentId, session.id);
    if (inlineTab) {
      queryClient.setQueryData(["session", session.id, "info"], view);
      focusInlineTopicTab(inlineTab, session.agentId);
      return;
    }
    openTopic(view);
  }
  async function openFeedbackComposer(
    target: DiffFeedbackTarget,
  ): Promise<string> {
    if (target.sessionId) {
      const known = overview.data?.conversations.find(
        (item) => item.id === target.sessionId,
      );
      if (known?.kind === "topic") {
        const inlineTab = findInlineTopicTab(known.agentId, known.id);
        if (inlineTab) {
          choose(known.agentId);
          focusInlineTopicTab(inlineTab, known.agentId);
          return known.id;
        }
      }
      const view = await queryClient.fetchQuery(
        sessionQuery(target.sessionId),
      );
      const { session } = view;
      choose(session.agentId);
      if (session.kind === "topic") focusTopicComposer(view);
      else {
        const chat = overview.data?.chats.find(
          (item) => item.id === session.chatId,
        );
        if (!chat) throw new Error(t("composer.sourceUnavailable"));
        openChat(session.chatId, session.agentId, displayChatTitle(chat, t));
      }
      return session.kind === "topic" ? session.id : session.chatId;
    }

    const targetWorkspace = workspaceFor(target.agentId);
    const tabs = targetWorkspace?.tabs ?? [];
    const openChatForReply = (chatId: string) => {
      const draftId = draftChatId(target.agentId);
      if (chatId === draftId) {
        newChat(target.agentId, "main");
        return draftId;
      }
      const chat = overview.data?.chats.find((item) => item.id === chatId);
      if (!chat) return undefined;
      openChat(chat.id, chat.agentId, displayChatTitle(chat, t));
      return chat.id;
    };

    let composerKey = target.chatId
      ? openChatForReply(target.chatId)
      : undefined;
    if (!composerKey) {
      const openConversationTab =
        tabs.find((tab) => tab.kind === "chats") ??
        tabs.find(
          (tab) =>
            tab.kind === "chat" && tab.id === targetWorkspace?.lastChatId,
        ) ??
        tabs.find(
          (tab) =>
            tab.kind === "chat" ||
            tab.kind === "draft" ||
            tab.kind === "topic",
        );
      if (openConversationTab?.kind === "topic") {
        const view = await queryClient.fetchQuery(
          sessionQuery(openConversationTab.topic.sessionId),
        );
        choose(view.session.agentId);
        openTopic(view);
        composerKey = view.session.id;
      } else if (openConversationTab?.kind === "chats") {
        const hasAgentChats =
          overview.data?.chats.some((item) => item.agentId === target.agentId) ??
          false;
        if (
          openConversationTab.chatMode !== "draft" &&
          openConversationTab.expandedTopicId &&
          hasAgentChats
        ) {
          choose(target.agentId);
          focusInlineTopicTab(openConversationTab, target.agentId);
          composerKey = openConversationTab.expandedTopicId;
        } else {
          const hubChat =
            openConversationTab.chatMode === "draft"
              ? draftChatId(target.agentId)
              : openConversationTab.chatMode === "all"
                ? (openConversationTab.sendChatId ?? openConversationTab.chatId)
                : openConversationTab.chatId;
          if (hubChat) composerKey = openChatForReply(hubChat);
        }
      } else if (
        openConversationTab?.kind === "chat" &&
        openConversationTab.expandedTopicId
      ) {
        choose(target.agentId);
        focusInlineTopicTab(openConversationTab, target.agentId);
        composerKey = openConversationTab.expandedTopicId;
      } else if (openConversationTab) {
        composerKey = openChatForReply(openConversationTab.id);
      }
    }
    if (!composerKey) {
      const preferred = agentActivity
        ? preferredAgentChat(agentActivity.chats, target.agentId)
        : undefined;
      composerKey =
        (preferred && openChatForReply(preferred.id)) ||
        openChatForReply(draftChatId(target.agentId));
    }
    if (!composerKey) throw new Error(t("composer.sourceUnavailable"));
    return composerKey;
  }
  async function replyToDiff(
    target: DiffFeedbackTarget,
    content: JSONContent[],
  ) {
    try {
      const composerKey = await openFeedbackComposer(target);
      insertIntoComposer({
        id: crypto.randomUUID(),
        composer: composerKey,
        kind: "reply",
        content,
      });
    } catch (error) {
      toast.error(String(error));
      throw error;
    }
  }
  async function resolveBackgroundTopicTarget(
    target: DiffFeedbackTarget,
  ): Promise<{ chatId?: string; workingCopyId?: string }> {
    const chats = overview.data?.chats ?? [];
    const conversations = overview.data?.conversations ?? [];
    const findRealChat = (id?: string) =>
      id
        ? chats.find(
            (item) => item.id === id && item.agentId === target.agentId,
          )
        : undefined;
    const findWorkingCopyForChat = (chatId: string) =>
      conversations.find(
        (item) =>
          item.chatId === chatId &&
          item.kind === "main" &&
          Boolean(item.workingCopyId),
      )?.workingCopyId;

    if (target.sessionId) {
      const known = conversations.find((item) => item.id === target.sessionId);
      if (known) {
        return {
          chatId: known.chatId,
          workingCopyId: known.workingCopyId || undefined,
        };
      }
      const view = await queryClient.fetchQuery(
        sessionQuery(target.sessionId),
      );
      return {
        chatId: view.session.chatId,
        workingCopyId: view.session.workingCopyId || undefined,
      };
    }

    const explicitChat = findRealChat(target.chatId);
    if (explicitChat) {
      return {
        chatId: explicitChat.id,
        workingCopyId: findWorkingCopyForChat(explicitChat.id),
      };
    }

    const targetWorkspace = workspaceFor(target.agentId);
    const tabs = targetWorkspace?.tabs ?? [];
    const openConversationTab =
      tabs.find((tab) => tab.kind === "chats") ??
      tabs.find(
        (tab) => tab.kind === "chat" && tab.id === targetWorkspace?.lastChatId,
      ) ??
      tabs.find((tab) => tab.kind === "chat" || tab.kind === "topic");

    if (openConversationTab?.kind === "topic") {
      const known = conversations.find(
        (item) => item.id === openConversationTab.topic.sessionId,
      );
      const chat = findRealChat(known?.chatId ?? openConversationTab.topic.chatId);
      if (chat) {
        return {
          chatId: chat.id,
          workingCopyId:
            known?.workingCopyId || findWorkingCopyForChat(chat.id),
        };
      }
    } else if (openConversationTab?.kind === "chats") {
      if (openConversationTab.chatMode !== "draft") {
        const expanded = openConversationTab.expandedTopicId
          ? conversations.find(
              (item) => item.id === openConversationTab.expandedTopicId,
            )
          : undefined;
        const candidateChatId =
          expanded?.chatId ??
          (openConversationTab.chatMode === "all"
            ? (openConversationTab.sendChatId ?? openConversationTab.chatId)
            : openConversationTab.chatId);
        const chat = findRealChat(candidateChatId);
        if (chat) {
          return {
            chatId: chat.id,
            workingCopyId:
              expanded?.workingCopyId || findWorkingCopyForChat(chat.id),
          };
        }
      }
    } else if (openConversationTab?.kind === "chat") {
      const chat = findRealChat(openConversationTab.id);
      if (chat) {
        const expanded = openConversationTab.expandedTopicId
          ? conversations.find(
              (item) => item.id === openConversationTab.expandedTopicId,
            )
          : undefined;
        return {
          chatId: chat.id,
          workingCopyId:
            expanded?.workingCopyId || findWorkingCopyForChat(chat.id),
        };
      }
    }

    const preferred = preferredAgentChat(
      agentActivity?.chats ?? chats,
      target.agentId,
    );
    return preferred
      ? {
          chatId: preferred.id,
          workingCopyId: findWorkingCopyForChat(preferred.id),
        }
      : {};
  }
  const runChangeAction = useEventCallback(
    async ({ target, text, mode, label }: ChangeActionDispatch) => {
      try {
        if (isBackgroundTopicMode(mode)) {
          const quiet = mode === "silent_topic";
          const destination = await resolveBackgroundTopicTarget(target);
          const run = await api<Run>("/messages", {
            commandId: crypto.randomUUID(),
            ...(destination.chatId
              ? { chatId: destination.chatId }
              : { agentId: target.agentId }),
            ...(destination.workingCopyId
              ? { workingCopyId: destination.workingCopyId }
              : {}),
            operation: "topic",
            ...(quiet ? { quiet: true } : {}),
            text,
            attachmentIds: [],
          });
          void queryClient.invalidateQueries({ queryKey: ["overview"] });
          const openCreatedTopic = () => {
            if (!run.sessionId) return;
            void queryClient
              .fetchQuery(sessionQuery(run.sessionId))
              .then((view) => {
                setPage("agents");
                choose(view.session.agentId);
                openTopic(view);
              })
              .catch((error: unknown) => {
                toast.error(
                  error instanceof Error ? error.message : String(error),
                );
              });
          };
          const title = quiet
            ? label
              ? t("changeActions.silentTopicStartedNamed", { label })
              : t("changeActions.silentTopicStarted")
            : label
              ? t("changeActions.topicStartedNamed", { label })
              : t("changeActions.topicStarted");
          toast(title, {
            description: quiet
              ? t("changeActions.silentTopicStartedDesc")
              : undefined,
            duration: quiet ? 4000 : 5000,
            action: run.sessionId
              ? {
                  label: t("changeActions.viewTopic"),
                  onClick: openCreatedTopic,
                }
              : undefined,
          });
          return;
        }
        const composerKey = await openFeedbackComposer(target);
        setPage("agents");
        insertIntoComposer({
          id: crypto.randomUUID(),
          composer: composerKey,
          kind: "quickAction",
          text,
          mode: mode === "send" ? "send" : "fill",
        });
      } catch (error) {
        toast.error(
          error instanceof Error ? error.message : String(error),
        );
      }
    },
  );
  const openChangeActionsManager = useEventCallback((agentId?: string) => {
    setChangeActionsDialog({ open: true, agentId });
  });
  const startForward = useEventCallback((message: MessageQuote) => {
    const runChatId = overview.data?.runs.find(
      (item) => item.id === message.runId,
    )?.chatId;
    let activeChatId: string | undefined;
    if (page === "agents" && activeTab) {
      if (activeTab.kind === "topic") {
        activeChatId = activeTab.topic?.chatId;
      } else if (activeTab.kind === "chat") {
        activeChatId = activeTab.id;
      } else if (activeTab.kind === "chats" && activeTab.chatMode !== "draft") {
        const expanded = activeTab.expandedTopicId
          ? overview.data?.conversations.find(
              (item) => item.id === activeTab.expandedTopicId,
            )
          : undefined;
        activeChatId =
          expanded?.chatId ??
          (activeTab.chatMode === "all"
            ? (activeTab.sendChatId ?? activeTab.chatId)
            : activeTab.chatId);
      }
    }
    setForward({
      message,
      sourceChatId: runChatId ?? activeChatId,
    });
  });
  const handleForwarded = useEventCallback((result: ForwardMessageResult) => {
    const openForwardedTarget = () => {
      if (result.mode === "topic" && result.run.sessionId) {
        void queryClient
          .fetchQuery(sessionQuery(result.run.sessionId))
          .then((view) => {
            setPage("agents");
            choose(view.session.agentId || result.agentId);
            openTopic(view);
          })
          .catch(() => {
            setPage("agents");
            choose(result.agentId);
            openTopicTab(
              result.run.chatId,
              result.run.sessionId,
              result.agentId,
              t("chat.topic"),
            );
          });
        return;
      }
      const latestOverview = queryClient.getQueryData<Overview>(["overview"]);
      const createdChat = latestOverview?.chats.find(
        (item) => item.id === result.run.chatId,
      );
      openChat(
        result.run.chatId,
        result.agentId,
        createdChat ? displayChatTitle(createdChat, t) : t("workspace.newChat"),
      );
    };
    setForward(undefined);
    const isTopic = result.mode === "topic";
    toast(
      t(isTopic ? "chat.forwardedTopic" : "chat.forwardedChat", {
        agent: result.agentName,
      }),
      {
        description:
          isTopic && result.chatTitle && !result.createdNewChat
            ? t("chat.forwardedInChat", { chat: result.chatTitle })
            : undefined,
        duration: 5000,
        action: {
          label: t(isTopic ? "chat.viewTopic" : "chat.viewChat"),
          onClick: openForwardedTarget,
        },
      },
    );
  });
  const changeActionsValue = useMemo(
    () => ({
      settings:
        overview.data?.changeActionSettings ?? defaultChangeActionSettings,
      runAction: (dispatch: ChangeActionDispatch) => {
        void runChangeAction(dispatch);
      },
      openManager: isRemotePeer ? undefined : openChangeActionsManager,
    }),
    [
      isRemotePeer,
      overview.data?.changeActionSettings,
      openChangeActionsManager,
      runChangeAction,
    ],
  );
  const changeActionsDialogAgent = changeActionsDialog.agentId
    ? agents.find((item) => item.id === changeActionsDialog.agentId)
    : undefined;
  const changeActionsDialogProject = changeActionsDialogAgent?.profile.projectId
    ? (overview.data?.projects ?? []).find(
        (item) => item.id === changeActionsDialogAgent.profile.projectId,
      )
    : undefined;
  function closeWorkspaceTabs(
    tabs: WorkspaceTabTarget[],
    restoreFocus = false,
  ) {
    function remove(closed: WorkspaceTabTarget[]) {
      const byAgent = new Map<string, Set<string>>();
      for (const { agentId, tab } of closed) {
        if (tab.kind === "browser" && !tab.htmlPreview && isDesktop) {
          void NativeBrowser.close(tab.id).catch((error) =>
            toast.error(String(error)),
          );
          if (floatingBrowser === tab.id) setFloatingBrowser("");
        }
        const ids = byAgent.get(agentId) ?? new Set<string>();
        ids.add(tab.id);
        byAgent.set(agentId, ids);
        messagePositions.delete(tab.id);
        if (restoreFocus && agentId === selected)
          focusAfterClose.current = { agentId, id: tab.id };
      }
      closedTabs.current = [
        ...closed.filter(({ tab }) => tab.kind !== "terminal"),
        ...closedTabs.current.filter(
          ({ agentId, tab }) => !byAgent.get(agentId)?.has(tab.id),
        ),
      ].slice(0, 20);
      for (const [agentId, ids] of byAgent) {
        forgetClosed(agentId, ids, workspaceFor(agentId)?.tabs ?? []);
        closeTabs(ids, agentId);
      }
    }

    const ordinary = tabs.filter(({ tab }) => tab.kind !== "terminal");
    if (ordinary.length) remove(ordinary);
    const pending = pendingTerminalCloses.current;
    for (const entry of tabs) {
      const { agentId, tab } = entry;
      if (tab.kind !== "terminal" || pending.has(tab.id)) continue;
      pending.add(tab.id);
      setClosingTerminals(new Set(pending));
      void closeTerminals(
        agentId,
        tab.sessionId,
        terminalLeaves(tab.terminalLayout ?? defaultTerminalLayout(tab.id)).map(
          (pane) => pane.id,
        ),
      )
        .then(
          () => remove([entry]),
          (error) => toast.error(String(error)),
        )
        .finally(() => {
          pending.delete(tab.id);
          setClosingTerminals(new Set(pending));
        });
    }
  }
  function closeWorkspaceTab(id: string) {
    const tab = workspace.tabs.find((tab) => tab.id === id);
    if (tab) closeWorkspaceTabs([{ agentId: selected, tab }], true);
  }
  function closePaneTabs(id: string, scope: "all" | "others") {
    const target = workspace.tabs.find((tab) => tab.id === id);
    if (!target) return;
    const pane = paneOf(target);
    if (scope === "others") selectTab(id);
    const tabs = sortPaneTabsMostRecentFirst(
      workspace,
      pane,
      workspace.tabs.filter(
        (tab) => paneOf(tab) === pane && (scope === "all" || tab.id !== id),
      ),
    );
    closeWorkspaceTabs(
      tabs.map((tab) => ({ agentId: selected, tab })),
      true,
    );
  }
  const trimWorkspaceTabs = useEffectEvent(() => {
    const limit = preferences.maxWorkspaceTabs;
    if (limit === null) return;
    const allWorkspaces = selected
      ? { ...workspaces, [selected]: workspace }
      : workspaces;
    const excess = tabsExceedingPaneLimit(
      allWorkspaces,
      limit,
      pendingTerminalCloses.current,
    );
    if (excess.length) closeWorkspaceTabs(excess);
  });
  useEffect(() => {
    trimWorkspaceTabs();
  }, [preferences.maxWorkspaceTabs, workspaces, workspace, selected]);

  function reopenWorkspaceTab() {
    const data = overview.data;
    if (!data) return;
    let entry: (typeof closedTabs.current)[number] | undefined;
    while ((entry = closedTabs.current.shift())) {
      const { agentId, tab } = entry;
      const target = data.agents.find((item) => item.id === agentId);
      if (
        tab.kind !== "shared" &&
        (!target || (target.archived && agentId !== selected))
      )
        continue;
      if (workspaces[agentId]?.tabs.some((item) => item.id === tab.id))
        continue;
      if (tab.kind === "chat" && !data.chats.some((chat) => chat.id === tab.id))
        continue;
      if (
        tab.kind === "chats" &&
        target?.archived &&
        !data.chats.some((chat) => chat.agentId === agentId)
      )
        continue;
      if (tab.kind === "draft" && target?.archived) continue;
      if (
        tab.kind === "topic" &&
        !data.conversations.some(
          (conversation) => conversation.id === tab.topic.sessionId,
        )
      )
        continue;
      openTab(tab, agentId, paneOf(tab), { mode: "keep" });
      choose(agentId);
      focusWorkspaceTab(tab.id);
      return;
    }
  }

  const openSettings = () => setPage("settings");
  const toggleAgentSidebar = () => setSidebar((open) => !open);
  const canUseAgentActions = overview.isSuccess && page === "agents";
  const findTarget = useMemo(() => {
    if (page !== "agents" || !activeTab) return undefined;
    if (activeTab.kind === "chat" || activeTab.kind === "chats") {
      if (activeTab.kind === "chats" && activeTab.chatMode === "draft") {
        return undefined;
      }
      return {
        tabId: activeTab.id,
        scopeId: activeTab.expandedTopicId
          ? `topic:${activeTab.expandedTopicId}`
          : `chat:${activeTab.id}`,
      };
    }
    if (activeTab.kind === "topic" && activeTab.topic) {
      return {
        tabId: activeTab.id,
        scopeId: `topic:${activeTab.topic.sessionId}`,
      };
    }
    if (activeTab.kind === "shared") {
      return {
        tabId: activeTab.id,
        scopeId: `shared:${activeTab.id}`,
      };
    }
    return undefined;
  }, [page, activeTab]);
  const handledFindKey = useRef(0);
  const [findRequest, setFindRequest] = useState<{
    tabId: string;
    scopeId: string;
    key: number;
  }>();
  const onFindHandled = useCallback((key: number) => {
    handledFindKey.current = Math.max(handledFindKey.current, key);
  }, []);
  useEffect(() => {
    if (
      findRequest &&
      (findRequest.tabId !== findTarget?.tabId ||
        findRequest.scopeId !== findTarget?.scopeId)
    ) {
      handledFindKey.current = Math.max(
        handledFindKey.current,
        findRequest.key,
      );
    }
  }, [findRequest, findTarget?.tabId, findTarget?.scopeId]);
  const activeFindRequest =
    findRequest && findRequest.key !== handledFindKey.current
      ? findRequest
      : undefined;
  function findInCurrentConversation() {
    if (!findTarget) return;
    requestFocusComposer(undefined);
    setFindRequest((current) => ({
      ...findTarget,
      key: (current?.key ?? 0) + 1,
    }));
    return true;
  }

  function openWorkspaceTool(tool: WorkspaceTool, focus = false) {
    if (!agent) return;
    if (hubAllowedTools && !hubAllowedTools.includes(tool)) return;
    if (!hub) {
      if (tool === "diff" && canOpenDiff) {
        trackFeatureUsed("review", "diff");
      } else if (tool === "files" || tool === "terminal" || tool === "browser") {
        trackFeatureUsed("review", tool);
      } else if (tool === "notes") {
        trackFeatureUsed("works", "notes");
      }
    }
    if (tool === "diff") {
      if (!canOpenDiff) return;
      const baseTab = contextualTool(toolTab("diff"), activeTab);
      const existing = workspace.tabs.find((tab) => tab.id === baseTab.id);
      const pane = existing ? paneOf(existing) : companionPane(workspace.tabs);
      openTab(existing ?? baseTab, agent.id, pane);
      if (existing) focusWorkspaceTab(existing.id);
      return;
    }
    if (tool === "terminal") {
      const existing =
        workspace.tabs.find(
          (tab) => tab.kind === "terminal" && paneOf(tab) === activePane,
        ) ?? workspace.tabs.find((tab) => tab.kind === "terminal");
      if (existing) {
        selectTab(existing.id);
        focusPane(paneOf(existing));
        if (focus) {
          requestAnimationFrame(() =>
            resolveTerminalHandle(paneOf(existing))?.focus(),
          );
        }
        return;
      }
    }
    const created = contextualTool(toolTab(tool), activeTab);
    const existing =
      tool === "terminal" || tool === "browser"
        ? undefined
        : workspace.tabs.find((tab) => tab.id === created.id);
    const pane = existing ? paneOf(existing) : companionPane(workspace.tabs);
    openTab(existing ?? created, agent.id, pane);
    if (tool === "terminal" && focus) {
      requestAnimationFrame(() => resolveTerminalHandle(pane)?.focus());
    }
  }

  function openNewTerminalTab() {
    if (!agent) return;
    if (hubAllowedTools && !hubAllowedTools.includes("terminal")) return;
    const created = contextualTool(toolTab("terminal"), activeTab);
    const pane = companionPane(workspace.tabs);
    openTab(created, agent.id, pane);
    requestAnimationFrame(() => resolveTerminalHandle(pane)?.focus());
  }

  function switchPaneTab(offset: -1 | 1, number?: number) {
    const tabs = workspace.tabs.filter((tab) => paneOf(tab) === activePane);
    if (!tabs.length) return true;
    const index = tabs.findIndex((tab) => tab.id === activeTab?.id);
    const next =
      tabs[number ? number - 1 : (index + offset + tabs.length) % tabs.length];
    if (next) {
      selectTab(next.id);
      focusWorkspaceTab(next.id);
    }
    return true;
  }

  function focusOtherWorkspacePane() {
    if (!split || maximized) return;
    const nextPane: Pane = activePane === "side" ? "main" : "side";
    focusPane(nextPane);
    const nextTab = nextPane === "side" ? sideTab : mainTab;
    if (nextTab) focusWorkspaceTab(nextTab.id);
  }

  useShortcutListener(
    (shortcut, event) => {
      const overrides = preferences.shortcutOverrides;
      const whenOverrides = preferences.shortcutWhenOverrides;

      if (isCommandPaletteOpen()) {
        const searchKey = binding(overrides, "search", whenOverrides);
        const paletteKey = binding(overrides, "commandPalette", whenOverrides);
        if (shortcut === searchKey) {
          setWorkspaceSearch(undefined);
          return true;
        }
        if (shortcut === paletteKey) {
          if (
            workspaceSearch?.type === "command" &&
            !workspaceSearch.initialSubViewId
          ) {
            setWorkspaceSearch(undefined);
          } else if (overview.isSuccess) {
            showWorkspaceSearch({
              type: "command",
              trigger: workspaceSearch?.returnFocus ?? null,
            });
          }
          return true;
        }
        return false;
      }

      const focusCtx = readDomFocusContext(event.target);
      const hasWorkspace = page === "agents" && Boolean(agent || sharedWorkspace);
      const composerHandle =
        page === "agents"
          ? resolveComposerHandle(activePane, event.target)
          : undefined;
      const composerSnap = composerHandle?.snapshot();
      const ctx: ShortcutContext = {
        ...focusCtx,
        onAgentsPage: page === "agents",
        hasWorkspace,
        sidePaneOpen: hasWorkspace && split,
        terminalOpen: hasWorkspace && hasVisibleTerminal(),
        canOpenDiff:
          hasWorkspace &&
          canOpenDiff &&
          (!hubAllowedTools || hubAllowedTools.includes("diff")),
        hasActiveComposer: Boolean(composerHandle && composerSnap),
        composerEmpty: Boolean(composerSnap?.empty),
        turnRunning: Boolean(composerSnap?.running),
        canPickDirectory: Boolean(composerSnap?.canPickDirectory),
        comparisonMode: Boolean(composerSnap?.comparisonMode),
        isDesktop,
        isWeb: !isDesktop,
        isMac,
      };

      const command = matchShortcutCommand(
        shortcut,
        overrides,
        whenOverrides,
        ctx,
      );
      if (command) {
        switch (command) {
          case "openAttentionInbox":
            toggleAttentionInbox();
            return true;
          case "openSettings":
            openSettings();
            return true;
          case "openShortcutSettings":
            openShortcutSettings();
            return true;
          case "goAgents":
            resumeAgents();
            return true;
          case "goTasks":
            if (!isHub) {
              setTasksOpened(true);
              setPage("tasks");
            }
            return true;
          case "goAutomations":
            if (!isHub) setPage("automations");
            return true;
          case "goSkills":
            if (!isHub) setPage("skills");
            return true;
          case "goPlugins":
            if (!isHub) setPage("plugins");
            return true;
          case "toggleTheme":
            setTheme(dark ? "light" : "dark");
            return true;
          case "toggleContextUsage":
            updatePreferences({
              showContextUsage: !preferences.showContextUsage,
            });
            return true;
          case "toggleSendShortcut":
            updatePreferences({
              sendShortcut:
                preferences.sendShortcut === "enter" ? "mod-enter" : "enter",
            });
            return true;
          case "toggleFollowUpBehavior":
            updatePreferences({
              followUpBehavior:
                preferences.followUpBehavior === "steer" ? "queue" : "steer",
            });
            return true;
          case "search":
          case "quickSearch":
            if (!overview.isSuccess) return;
            showWorkspaceSearch({
              type:
                command === "quickSearch" ? quickSearchType(searchTab) : "all",
            });
            return true;
          case "commandPalette":
            if (!overview.isSuccess) return;
            showWorkspaceSearch({ type: "command" });
            return true;
          case "pickSpeed":
          case "pickDirectory":
          case "runAutomation":
          case "pickTheme":
          case "pickChatWidth":
          case "pickChatFontSize":
            if (!overview.isSuccess) return;
            if (command === "runAutomation" && isRemotePeer) return;
            if (command === "pickSpeed" && !composerSnap?.speeds.length) {
              toast.info(t("commands.speedUnsupported"));
              return true;
            }
            if (command === "pickDirectory" && !composerSnap?.canPickDirectory)
              return;
            showWorkspaceSearch({
              type: "command",
              initialSubViewId: command,
            });
            return true;
          case "pickModel":
            if (!composerHandle) return;
            composerHandle.openModelPicker(false);
            return true;
          case "pickEffort":
            if (!composerHandle) return;
            composerHandle.openModelPicker(true);
            return true;
          case "cycleEffort":
            if (!composerHandle) return;
            cycleComposerEffort(composerHandle, t);
            return true;
          case "pickPermission":
            if (!composerHandle) return;
            composerHandle.openPermissionMenu();
            return true;
          case "cyclePermission":
            if (!composerHandle) return;
            cycleComposerPermission(composerHandle, t);
            return true;
          case "toggleComparison":
            if (!composerHandle || !composerSnap?.canCompare) return;
            composerHandle.toggleComparison();
            return true;
          case "stopRun":
            if (!composerHandle || !composerSnap?.running) return;
            composerHandle.stopRun();
            return true;
          case "focusComposer":
            if (!composerHandle) return;
            composerHandle.focusInput();
            return true;
          case "toggleSidebar":
            if (page !== "agents") return;
            toggleAgentSidebar();
            return true;
          case "reopenTab":
            if (page !== "agents") return;
            reopenWorkspaceTab();
            return true;
          case "closeTab":
            if (!hasWorkspace) return;
            if (activeTab) closeWorkspaceTab(activeTab.id);
            return true;
          case "newChat":
            if (!agent || page !== "agents") return;
            if (!agent.archived) openNewWorkspaceChat(agent.id);
            return true;
          case "find":
            if (!hasWorkspace) return;
            return findInCurrentConversation();
          case "previousTab":
            if (!hasWorkspace) return;
            return switchPaneTab(-1);
          case "nextTab":
            if (!hasWorkspace) return;
            return switchPaneTab(1);
          case "openTerminal":
            if (!agent) return;
            openWorkspaceTool("terminal", true);
            return true;
          case "openDiff":
            if (!agent || !canOpenDiff) return;
            openWorkspaceTool("diff");
            return true;
          case "openFiles":
            if (!agent) return;
            openWorkspaceTool("files");
            return true;
          case "openBrowser":
            if (!agent) return;
            openWorkspaceTool("browser");
            return true;
          case "openNotes":
            if (!agent) return;
            openWorkspaceTool("notes");
            return true;
          case "openProfile":
            if (!agent) return;
            openWorkspaceTool("profile");
            return true;
          case "newTerminal":
            if (!agent) return;
            openNewTerminalTab();
            return true;
          case "terminalSplitRight": {
            const term = resolveTerminalHandle(activePane, event.target);
            if (!term) return;
            if (!term.canSplit()) {
              toast.info(t("terminal.splitLimit", { count: 4 }));
              return true;
            }
            term.splitRight();
            return true;
          }
          case "terminalSplitDown": {
            const term = resolveTerminalHandle(activePane, event.target);
            if (!term) return;
            if (!term.canSplit()) {
              toast.info(t("terminal.splitLimit", { count: 4 }));
              return true;
            }
            term.splitDown();
            return true;
          }
          case "terminalClosePane": {
            const term = resolveTerminalHandle(activePane, event.target);
            if (!term) return;
            term.closePane();
            return true;
          }
          case "toggleSidePane":
            if (!agent) return;
            if (!sideTab) {
              toast.info(t("commands.noSideTabs"));
              return true;
            }
            toggleSidePane();
            return true;
          case "toggleMaximizeSidePane":
            if (!agent || !split) return;
            toggleSideMaximized();
            return true;
          case "focusOtherPane":
            if (!agent || !split || maximized) return;
            focusOtherWorkspacePane();
            return true;
        }
      }

      if (focusCtx.terminalFocus && isPlainCtrlShortcut(shortcut)) return;
      if (!overview.isSuccess || !hasWorkspace) return;
      const number = isDesktop ? tabNumber(shortcut) : undefined;
      if (!number) return;
      return switchPaneTab(1, number);
    },
    true,
    { allowWhenPaletteOpen: true },
  );

  function openFile(
    file: FileSelection & { source?: SkillFileSource | HostFileSource },
    source: AgentFileSource,
    pane?: Pane,
  ) {
    const { root, path } = file;
    const scope = fileScopeKey(source);
    const id =
      file.source?.kind === "host"
        ? `files:host:${absoluteFilePath(file)}`
        : scope
          ? `files:${JSON.stringify([scope, root.id, path])}`
          : `files:${root.id}:${path}`;
    openTab(
      {
        id,
        sessionId: file.source ? undefined : source.sessionId,
        workingCopyId: file.source ? undefined : source.workingCopyId,
        kind: "files",
        title: selectionTitle(file),
        // Each open request can reveal the same file and line again.
        file: {
          ...file,
          location: file.location && { ...file.location },
        },
      },
      source.id,
      pane,
    );
    return id;
  }
  function openChatFile(
    file: FileSelection & { source?: SkillFileSource | HostFileSource },
    source: AgentFileSource,
    pane?: Pane,
  ) {
    const resolvedPane = pane ?? companionPaneFor(source.id, source.sessionId);
    if (source.id !== selected) choose(source.id);
    const id = openFile(file, source, resolvedPane);
    if (!file.location) focusWorkspaceTab(id);
  }
  const openSharedHostFile = useEventCallback(
    (
      file: FileSelection & { source?: SkillFileSource | HostFileSource },
      pane?: Pane,
    ) => {
      const id = `files:host:${absoluteFilePath(file)}`;
      openTab(
        {
          id,
          kind: "files",
          title: selectionTitle(file),
          file: {
            ...file,
            source: hostFileSource,
            location: file.location && { ...file.location },
          },
        },
        sharedWorkspaceId,
        pane ?? companionPaneFor(sharedWorkspaceId),
      );
      if (!file.location) focusWorkspaceTab(id);
    },
  );

  async function openSkill(
    reference: Reference,
    { sessionId, workingCopyId }: ReferenceScope,
  ) {
    const session = sessionId
      ? (await queryClient.ensureQueryData(sessionQuery(sessionId))).session
      : undefined;
    const owner = session
      ? overview.data?.agents.find((item) => item.id === session.agentId)
      : agent;
    if (!owner) return;
    const params = new URLSearchParams({
      agentId: owner.id,
      provider: reference.provider ?? "",
      name: reference.name,
      path: reference.path,
      ...scopeParams(sessionId, workingCopyId),
    });
    try {
      const skill = await api<Skill>(`/skills/reference?${params}`);
      const file = skillEntryTarget(
        skill,
        sessionId || workingCopyId
          ? { agentId: owner.id, sessionId, workingCopyId }
          : undefined,
      );
      const id = `files:skill:${skill.id}`;
      openTab(
        { id, kind: "files", title: skill.name, file },
        owner.id,
        companionPaneFor(owner.id, sessionId),
      );
      if (owner.id !== selected) choose(owner.id);
      if (page !== "agents") setPage("agents");
      focusWorkspaceTab(id);
    } catch (error) {
      toast.error(
        error instanceof APIError && error.status === 404
          ? t("skills.unavailable")
          : error instanceof Error
            ? error.message
            : String(error),
      );
    }
  }

  const openAutomation = useEventCallback(showAutomations);
  // Stable handlers let retained Chats skip rendering when selection changes.
  const chatNavigation = {
    onOpenFile: useEventCallback(openChatFile),
    onOpenComparisonTopic: useEventCallback(openComparisonTopic),
    onOpenRun: useEventCallback(openRun),
    onOpenAgent: useEventCallback(openAgentProfile),
    onOpenAutomation: hub ? undefined : openAutomation,
    onOpenTopic: useEventCallback(openTopic),
    onOpenChat: useEventCallback(openChat),
    onSelectTopic: useEventCallback(selectChatTopic),
    onClearTopic: useEventCallback(
      (sessionId: string, unreadSequence: number, title: string) => {
        recentState.clearConversations([{ id: sessionId, unreadSequence }]);
        toast(t("chat.topicClearedToast", { title }), {
          action: {
            label: t("agents.autoClearUndo"),
            onClick: () => recentState.restoreConversation(sessionId),
          },
        });
      },
    ),
    onRestoreTopic: useEventCallback((sessionId: string, title: string) => {
      recentState.restoreConversation(sessionId);
      toast(t("chat.topicRestoredToast", { title }));
    }),
    onOpenTopicTool: useEventCallback(
      (
        sourceId: string,
        sessionId: string,
        kind: "files" | "diff" | "terminal",
      ) => {
        const source = workspace.tabs.find((tab) => tab.id === sourceId);
        openTab(
          toolTab(kind, sessionId),
          selected,
          source && paneOf(source) === "side" ? "main" : "side",
        );
      },
    ),
  };
  const openChatTabIds = useMemo(
    () =>
      new Set(
        workspace.tabs
          .filter((tab) => tab.kind === "chat")
          .map((tab) => tab.id),
      ),
    [workspace.tabs],
  );
  const stableKeepTab = useEventCallback(keepTab);
  const stableUpdateChatHub = useEventCallback(updateChatHub);
  const stableDetachChat = useEventCallback(detachChatToOtherPane);
  const stableNewChat = useEventCallback(newChat);
  const stableFinishDraft = useEventCallback(finishDraft);
  const stableSearchHistoryMessages = useEventCallback(
    (agentId: string, trigger: HTMLElement | null) =>
      showWorkspaceSearch({
        type: "message",
        scope: `agent:${agentId}`,
        trigger,
      }),
  );
  const stablePrefetchHistoryChat = useEventCallback((cid: string) =>
    prefetchConversation({ id: cid, kind: "chat", title: "" }),
  );
  const stableFocusPane = useEventCallback(focusPane);
  const stableUpdateTerminalLayout = useEventCallback(updateTerminalLayout);
  const stableOpenTerminalPreview = useEventCallback(openTerminalPreview);
  const stableCreateTerminal = useEventCallback(
    (sessionId: string | undefined, agentId: string, pane: Pane) =>
      openTab(toolTab("terminal", sessionId), agentId, pane),
  );
  const stableCloseWorkspaceTab = useEventCallback(closeWorkspaceTab);
  const openTopicPanelTool = useEventCallback(
    (
      kind: "files" | "diff" | "terminal",
      sessionId: string,
      agentId: string,
    ) => {
      const tab = workspaceFor(agentId)?.tabs.find(
        (item) => item.id === `topic:${sessionId}`,
      );
      openTab(
        toolTab(kind, sessionId),
        agentId,
        tab && paneOf(tab) === "side" ? "main" : "side",
      );
    },
  );
  const locateTopicSession = useEventCallback((session: Session) => {
    if (session.taskId) showTasks(session.taskId);
    else if (session.comparison)
      locateComparison(session.comparison, session.id);
    else locateTopic(session.chatId, session.id);
  });
  const selectStripTab = useEventCallback(selectTab);
  const closeStripTab = useEventCallback(closeWorkspaceTab);
  const closeStripTabs = useEventCallback(closePaneTabs);
  const moveStripTab = useEventCallback((id: string, pane: Pane) => {
    if (id === floatingBrowser) setFloatingBrowser("");
    rememberConversation(id);
    moveTab(id, pane);
    focusWorkspaceTab(id);
  });
  const keepStripTab = useEventCallback(keepTab);
  const prefetchStripTab = useEventCallback((id: string) => {
    if (isVisible(id)) return;
    const tab = workspace.tabs.find((item) => item.id === id);
    if (tab) prefetchConversation(tab);
  });
  const toolOpenFile = useEventCallback(openFile);
  const toolFeedback = useEventCallback(replyToDiff);
  const toolReference = useEventCallback(
    (view: SessionView, reference: Reference) => {
      if (!view.root) return;
      focusTopicComposer(view);
      insertIntoComposer({
        id: crypto.randomUUID(),
        composer: view.session.id,
        kind: "reference",
        reference,
      });
    },
  );
  const addReferenceToChat = useEventCallback(addToChat);
  const revealFileReference = useEventCallback(
    async (
      { path }: Reference,
      { sessionId, workingCopyId }: ReferenceScope,
    ) => {
      try {
        const session = sessionId
          ? (await queryClient.ensureQueryData(sessionQuery(sessionId))).session
          : undefined;
        const owner = session
          ? overview.data?.agents.find((item) => item.id === session.agentId)
          : agent;
        if (!owner) return;
        const pane = companionPaneFor(owner.id, sessionId);
        const copies =
          !sessionId && workingCopyId
            ? await queryClient.ensureQueryData(
                workingCopiesQuery(
                  owner.profile.projectId || owner.id,
                  owner.profile.projectId ? "project" : "agent",
                ),
              )
            : undefined;
        const scope = session
          ? session
          : workingCopyId
            ? copies?.find(
                (copy) => copy.id === workingCopyId && availableGroup(copy),
              )
            : owner.profile;
        const file =
          scope && resolveWorkspaceFile(path, undefined, scope.roots);
        if (file) {
          if (page !== "agents") setPage("agents");
          openChatFile(
            file,
            { kind: "agent", id: owner.id, sessionId, workingCopyId },
            pane,
          );
        } else {
          toast.info(t("composer.sourceUnavailable"));
        }
      } catch (error) {
        toast.error(error instanceof Error ? error.message : String(error));
      }
    },
  );
  const openFileReference =
    agent || page === "automations" ? revealFileReference : undefined;
  const [externalResourceRef, setExternalResourceRef] =
    useState<Reference | null>(null);
  const openReference = useEventCallback(
    async (ref: Reference, scope: ReferenceScope) => {
      if (ref.kind === "skill") return openSkill(ref, scope);
      if (!ref.id) return;
      if (ref.kind === "externalContext") {
        setExternalResourceRef(ref);
        return;
      }
      if (ref.kind === "chat" || ref.kind === "topic") {
        const session = overview.data?.conversations.find(
          ({ id }) => id === ref.id,
        );
        if (session)
          openConversation(
            session.chatId,
            ref.kind === "topic" ? session.id : undefined,
          );
        else toast.info(t("composer.sourceUnavailable"));
      } else if (ref.kind === "agent") {
        if (overview.data?.agents.some(({ id }) => id === ref.id)) {
          openAgentProfile(ref.id);
          setPage("agents");
        } else toast.info(t("composer.sourceUnavailable"));
      } else showTasks(ref.id, ref.kind === "note" ? "note" : "card");
    },
  );
  const addReference =
    agent && !agent.archived ? addReferenceToChat : undefined;
  const composer = useMemo<ContextType<typeof ComposerContext>>(
    () => ({
      addToChat: addReference,
      openReference,
      openFileReference,
      openRuntimeSettings: showProviderSettings,
      quote: insertQuote,
      edit: (composer, run) =>
        insertIntoComposer({
          id: crypto.randomUUID(),
          composer,
          kind: "edit",
          run,
        }),
      fillText: (composer, text) =>
        insertIntoComposer({
          id: crypto.randomUUID(),
          composer,
          kind: "quickAction",
          text,
          mode: "fill",
        }),
      insertions: composerInsertions,
      inserted: (composer, id) =>
        setComposerInsertions((current) => {
          if (current.get(composer)?.id !== id) return current;
          const next = new Map(current);
          next.delete(composer);
          return next;
        }),
    }),
    [
      addReference,
      openReference,
      openFileReference,
      showProviderSettings,
      insertQuote,
      insertIntoComposer,
      composerInsertions,
    ],
  );
  const openTurnChanges = useEventCallback(
    (selection: TurnSelection, owner: string) => {
      const targetAgent = page === "automations" ? owner : selected;
      const pane = companionPaneFor(targetAgent, selection.sessionId);
      if (page === "automations") {
        if (selected !== owner) choose(owner);
        setPage("agents");
      }
      openTab(
        {
          id: `diff:${selection.runId}:${selection.rootId}`,
          kind: "diff",
          title: t("diff.thisTurn"),
          diff: selection,
          sessionId: selection.sessionId,
        },
        targetAgent,
        pane,
      );
    },
  );
  const openGitDiff = useEventCallback((target: DiffTarget) => {
    if (!agent) return;
    const baseTab = contextualTool(toolTab("diff"), activeTab);
    const existing = workspace.tabs.find((tab) => tab.id === baseTab.id);
    openTab(
      { ...baseTab, diffTarget: target },
      agent.id,
      existing ? paneOf(existing) : companionPane(workspace.tabs),
    );
  });
  const gitStatus =
    gitAgent && canOpenDiff ? (
      <GitStatusControl
        key={JSON.stringify([gitAgent.id, gitSessionId])}
        agent={gitAgent}
        chatId={gitConversation?.chatId}
        sessionId={gitSessionId}
        actionSessionId={
          activeTab?.kind !== "shared" ? activeSessionId : undefined
        }
        primaryRootId={
          gitConversation?.primaryRootId || gitAgent.profile.primaryRootId
        }
        enabled={page === "agents" && canOpenDiff}
        active={!split && mainTab?.kind === "diff"}
        onOpenDiff={openGitDiff}
      />
    ) : undefined;

  function openAgentChat(target: Agent) {
    const remembered = workspaces[target.id]?.lastChatId;
    const chat =
      overview.data?.chats.find(
        (chat) => chat.agentId === target.id && chat.id === remembered,
      ) ??
      (agentActivity
        ? preferredAgentChat(agentActivity.chats, target.id)
        : undefined);
    if (chat) {
      openChatInHub(target.id, chat.id, { preserveExistingMode: true });
      choose(target.id);
    } else if (!target.archived) {
      newChat(target.id, "main");
    }
  }

  function openPluginWorkspaceTab(
    pluginId: string,
    viewId: string,
    targetAgentId?: string,
  ) {
    const descriptor = pluginViews.byKey.get(pluginViewKey(pluginId, viewId));
    if (!descriptor || descriptor.view.surface !== "workspaceTab") return;
    const ownerId =
      targetAgentId ||
      selected ||
      agents.find((item) => !item.archived)?.id ||
      agents[0]?.id;
    if (!ownerId) return;
    const tabs = workspaceFor(ownerId)?.tabs ?? [];
    openTab(
      pluginViewTab(descriptor),
      ownerId,
      companionPane(tabs),
    );
    choose(ownerId);
    setPage("agents");
  }

  function composeAgentDraft({
    agentId,
    chatId,
    mode,
    text,
  }: {
    agentId: string;
    chatId?: string;
    mode?: "chat" | "topic";
    text: string;
  }) {
    const target = agents.find((item) => item.id === agentId);
    if (!target || target.archived) {
      toast.error(t("plugins.views.agentUnavailable"));
      return;
    }
    const existingChat =
      (chatId
        ? allChats.find(
            (item) => item.id === chatId && item.agentId === agentId,
          )
        : undefined) ??
      preferredAgentChat(allChats, agentId);
    const draftKey = existingChat ? existingChat.id : draftChatId(agentId);
    saveComposerDraft(draftKey, {
      content: textPrompt(text),
      topic: mode === "topic",
      files: [],
      quote: null,
    });
    if (existingChat) {
      const openedId = openChat(
        existingChat.id,
        agentId,
        displayChatTitle(existingChat, t),
      );
      requestFocusComposer(openedId);
    } else {
      const draftTab = newChat(agentId, "main");
      choose(agentId);
      setPage("agents");
      requestFocusComposer(draftTab.id);
    }
  }

  const pluginBridgeHost: PluginBridgeHostActions = {
    agents,
    chats: allChats,
    conversations: overview.data?.conversations ?? [],
    onCompose: composeAgentDraft,
    onSend: async ({ agentId, chatId, mode, text, commandId }) => {
      const target = agents.find((item) => item.id === agentId);
      if (!target || target.archived) {
        throw new Error(t("plugins.views.agentUnavailable"));
      }
      let targetChatId =
        (chatId
          ? allChats.find(
              (item) => item.id === chatId && item.agentId === agentId,
            )?.id
          : undefined) ??
        preferredAgentChat(allChats, agentId)?.id;
      if (!targetChatId) {
        const created = await api<ChatData>("/chats", { agentId }, "POST");
        targetChatId = created.id;
      }
      const run = await api<Run>(
        "/messages",
        {
          commandId: commandId || crypto.randomUUID(),
          chatId: targetChatId,
          operation: mode === "topic" ? "topic" : "main",
          text,
        },
        "POST",
      );
      return {
        chatId: targetChatId,
        runId: run.id,
        sessionId: run.sessionId,
      };
    },
    onNavigate: (target) => {
      switch (target.target) {
        case "agent": {
          const item = agents.find((entry) => entry.id === target.agentId);
          if (!item) return;
          openAgentChat(item);
          setPage("agents");
          return;
        }
        case "chat": {
          openChat(target.chatId, target.agentId, "");
          return;
        }
        case "topic": {
          openTopicTab(target.chatId, target.sessionId, target.agentId, "");
          choose(target.agentId);
          setPage("agents");
          return;
        }
        case "task": {
          showTasks(target.taskId);
          return;
        }
        case "file": {
          const owner = agents.find((entry) => entry.id === target.agentId);
          if (!owner) return;
          const root =
            (target.rootId
              ? owner.profile.roots.find((r) => r.id === target.rootId)
              : undefined) ??
            owner.profile.roots.find(
              (r) => r.id === owner.profile.primaryRootId,
            ) ??
            owner.profile.roots[0];
          if (!root) return;
          openChatFile(
            { root, path: target.path },
            { kind: "agent", id: owner.id },
            companionPane(workspaceFor(owner.id)?.tabs ?? []),
          );
          setPage("agents");
          return;
        }
        case "view": {
          const descriptor = pluginViews.byKey.get(
            pluginViewKey(target.pluginId, target.viewId),
          );
          if (!descriptor) return;
          if (descriptor.view.surface === "primary") {
            setPage(pluginPrimaryPage(target.pluginId, target.viewId));
          } else {
            openPluginWorkspaceTab(target.pluginId, target.viewId);
          }
          return;
        }
      }
    },
  };

  const workbenchContent = (
    <RuntimeProbesEnabledProvider value={!awaitingInitialSetup}>
    <ComposerContext.Provider value={composer}>
      <ChatClipProvider>
        <ChangeActionsContext.Provider value={changeActionsValue}>
        <DiffNavigation.Provider value={openTurnChanges}>
        <WorkbenchShell
          className={isHub ? "hub-workbench-shell" : undefined}
          customNavigation={hub?.renderNavigation}
          secondarySidebarWidth={preferences.secondarySidebarWidth}
          page={page}
          providers={providers.data ?? noProviders}
          pluginViews={pinnedPrimaryPluginViews}
          taskAlert={taskAlert && page !== "tasks"}
          settingsAlert={desktopUpdates.hasActionableUpdate && page !== "settings"}
          onPreview={prefetchPrimaryPage}
          onAgents={() => {
            resumeAgents();
            setSidebar(true);
          }}
          onPlugins={() => showPlugin()}
          onTasks={() => showTasks()}
          onAutomations={() => showAutomations()}
          onSkills={() => {
            prefetchPrimaryPage("skills");
            setPage("skills");
          }}
          onUsageStats={openUsageStats}
          onSettings={openSettings}
          onSelectPluginView={(item) =>
            setPage(pluginPrimaryPage(item.pluginId, item.view.id))
          }
          onReloadPluginView={(item) =>
            reloadPluginView(item.pluginId, item.view.id)
          }
          onUnpinPluginView={(item) => {
            updatePreferences({
              unpinnedPluginViews: [
                ...new Set([...preferences.unpinnedPluginViews, item.key]),
              ],
            });
            if (page === pluginPrimaryPage(item.pluginId, item.view.id)) {
              setPage("agents");
            }
          }}
          onOpenPluginSettings={(pluginId) => showPlugin(pluginId)}
          onReorderPluginViews={(orderedKeys) =>
            updatePreferences({ pluginViewOrder: orderedKeys })
          }
        >
          <MotionConfig
            transition={
              reduceMotion ? reducedMotionTransition : defaultMotionTransition
            }
          >
            <div
              className="workspace-frame agents-frame"
              hidden={page !== "agents"}
              inert={page !== "agents"}
            >
              <SecondarySidebar
                id="agent-sidebar"
                open={sidebar}
                onOpenChange={setSidebar}
                label={t(sidebar ? "agents.hideList" : "agents.showList")}
              >
                <AgentSidebar
                  connectionControl={hub?.deviceSelector}
                  hubSwitchDevice={hub?.onSwitchDevice}
                  sidebarState={directoryHost?.sidebarState}
                  nodes={effectiveNodes}
                  nodeFilter={nodeFilter}
                  setNodeFilter={setNodeFilter}
                  onOpenDevice={(node, target) => {
                    setAttentionOpen(false);
                    if (!node) desktopRemote?.onSelectLocal(target);
                    else if (directoryHost)
                      directoryHost.onSelectRemote(node, target);
                    else choose(nodeAgentKey(node.nodeId, target.agentId));
                  }}
                  attentionCount={attentionItems.length}
                  attentionOpen={attentionOpen}
                  onOpenAttention={(agentId) =>
                    openAttentionInbox(agentId ? { agentId } : undefined)
                  }
                  overview={overview}
                  activity={agentActivity}
                  ordering={agentOrder}
                  recent={recentState}
                  draftKeys={draftKeys}
                  draftActivity={draftActivity}
                  selected={selected}
                  readCursors={readCursors}
                  markRead={markConversationsRead}
                  canSplit={!compactWorkbench}
                  tabState={conversationTabState}
                  onNewChat={(agentId) => {
                    setAttentionOpen(false);
                    newChat(agentId, "main");
                  }}
                  onOpenChat={(chatId, mode) => {
                    setAttentionOpen(false);
                    openConversation(chatId, undefined, undefined, {
                      mode,
                      fromSidebar: true,
                    });
                  }}
                  onLocate={(item) => {
                    setAttentionOpen(false);
                    if (item.comparison) locateComparison(item.comparison, item.id);
                    else locateTopic(item.chatId, item.id);
                  }}
                  selectedSessionId={selectedSessionId}
                  selectedDraftKey={selectedDraftKey}
                  visible={page === "agents" && sidebar}
                  autoClearWarnings={autoClearPlan.warnings}
                  sessionWatchesBySession={sessionWatchesBySession}
                  onOpenAutomation={chatNavigation.onOpenAutomation}
                  revealClearedNonce={revealClearedNonce}
                  onInteractingChange={setSidebarInteracting}
                  onShared={openSharedConversation}
                  onSearch={(event) =>
                    showWorkspaceSearch({ trigger: event.currentTarget })
                  }
                  onConversation={(conversation, mode) => {
                    setAttentionOpen(false);
                    openConversation(
                      conversation.chatId,
                      conversation.kind === "topic"
                        ? conversation.id
                        : undefined,
                      undefined,
                      { mode, fromSidebar: true },
                    );
                  }}
                  onCreate={
                    hub
                      ? canManage(hub.activeNode)
                        ? () => setCreate({ nodeId: hub.activeNode.nodeId })
                        : undefined
                      : desktopRemote?.activeNode
                        ? () =>
                            setCreate({
                              nodeId: canManage(desktopRemote.activeNode!)
                                ? desktopRemote.activeNode!.nodeId
                                : adminNodes[0]?.nodeId,
                            })
                        : () =>
                            setCreate({
                              defaultAgent: agent,
                              nodeId:
                                needsConnection && adminNodes.length
                                  ? adminNodes[0]?.nodeId
                                  : undefined,
                            })
                  }
                  onDuplicate={(source) =>
                    setCreate({ defaultAgent: agent, source })
                  }
                  onChoose={(agentId) => {
                    setAttentionOpen(false);
                    switchAgent(agentId);
                  }}
                  onPreview={prefetchAgent}
                  onChat={(a) => {
                    setAttentionOpen(false);
                    openAgentChat(a);
                  }}
                  onOpen={(tab, agentId) => {
                    setAttentionOpen(false);
                    openTab(tab, agentId);
                    choose(agentId);
                  }}
                />
              </SecondarySidebar>
              <main className="workbench" ref={workbench}>
                {attentionOpen && (
                  <AttentionInbox
                    items={attentionItems}
                    resolved={resolvedAttention}
                    focusRequestId={attentionFocus.requestId}
                    focusAgentId={attentionFocus.agentId}
                    focusNonce={attentionFocus.nonce}
                    onRecordResolved={recordResolvedAttention}
                    onClose={() => setAttentionOpen(false)}
                    onOpenConversation={({ nodeId, agentId, chatId, topicId }) => {
                      setAttentionOpen(false);
                      if (nodeId && directoryHost) {
                        const targetNode = effectiveNodes.find(
                          (entry) => entry.node.nodeId === nodeId,
                        )?.node;
                        if (targetNode && agentId) {
                          directoryHost.onSelectRemote(targetNode, {
                            agentId,
                            chatId,
                            topicId,
                          });
                          return;
                        }
                      }
                      if (chatId) {
                        void openConversation(chatId, topicId);
                      } else if (agentId) {
                        switchAgent(agentId);
                      }
                    }}
                  />
                )}
                <div
                  className="flex min-h-0 flex-1 flex-col"
                  hidden={attentionOpen}
                  inert={attentionOpen}
                >
                {desktopRemote?.activeNode && (
                  <RemoteWorkbenchBanner
                    node={desktopRemote.activeNode}
                    route={desktopRemote.route}
                    rttMs={desktopRemote.rttMs}
                    onReconnect={
                      desktopRemote.onReconnectSSH
                        ? () =>
                            desktopRemote.onReconnectSSH!(
                              desktopRemote.activeNode!.nodeId,
                            )
                        : undefined
                    }
                    onReturnLocal={() => desktopRemote.onSelectLocal()}
                  />
                )}
                {remoteSelection && (remoteNode ? (
                  <Suspense fallback={<Loading />}>
                    <NodeWorkspace
                      key={selected}
                      node={remoteNode.node}
                      agentId={remoteSelection[2]}
                      index={remoteNode}
                      dark={dark}
                      initialChat={
                        remoteNavTarget?.key === selected
                          ? remoteNavTarget.chatId
                          : undefined
                      }
                      initialTopic={
                        remoteNavTarget?.key === selected
                          ? remoteNavTarget.topicId
                          : undefined
                      }
                      targetRecord={
                        remoteNavTarget?.key === selected
                          ? remoteNavTarget.runId
                          : undefined
                      }
                    />
                  </Suspense>
                ) : (
                  <div className="p-4 text-muted-foreground">设备未连接</div>
                ))}
                {!remoteSelection && <WorkspaceDrag
                  scope={selected}
                  onDrop={(id, targetId) => {
                    const target = workspace.tabs.find(
                      (item) => item.id === targetId,
                    );
                    moveTab(
                      id,
                      target
                        ? paneOf(target)
                        : targetId === "pane:side"
                          ? "side"
                          : "main",
                      target?.id,
                    );
                  }}
                >
                  <WorkspaceLayout
                    scope={selected}
                    split={split}
                    maximized={maximized}
                    ratio={workspace.splitRatio ?? 50}
                  >
                    {((sideTab ? ["main", "side"] : ["main"]) as Pane[]).map(
                      (pane) => {
                        const currentTab = pane === "main" ? mainTab : sideTab;
                        return (
                          <WorkspaceTabs
                            key={`${selected}:${pane}`}
                            pane={pane}
                            tabs={tabStrips[pane]}
                            tabAgents={tabAgents}
                            selected={currentTab?.id}
                            previewId={workspace.previews?.[pane]}
                            visible={pane === "main" ? !maximized : split}
                            onFocus={() => agent && focusPane(pane)}
                            onSelect={selectStripTab}
                            onClose={closeStripTab}
                            onClosePaneTabs={closeStripTabs}
                            onMove={moveStripTab}
                            onKeep={keepStripTab}
                            onPrefetch={prefetchStripTab}
                            leading={
                              (pane === "main" || maximized) && (
                                <div
                                  className="tab-leading"
                                  aria-hidden="true"
                                />
                              )
                            }
                            actions={
                              agent && (
                                <WorkspaceActions
                                  compact={split}
                                  configurableTools={split && !compactTopic}
                                  selected={currentTab}
                                  gitStatus={
                                    !split && pane === "main"
                                      ? gitStatus
                                      : undefined
                                  }
                                  archived={agent.archived}
                                  canOpenDiff={canOpenDiff}
                                  allowedTools={hubAllowedTools}
                                  pluginViews={pluginViews.workspaceTabs}
                                  onNewChat={() => newChat(agent.id, pane)}
                                  onOpen={(item) =>
                                    openTab(
                                      contextualTool(item, currentTab),
                                      agent.id,
                                      pane,
                                    )
                                  }
                                />
                              )
                            }
                          />
                        );
                      },
                    )}
                    {agent && (
                      <WorkspacePanelControls
                        visible={split}
                        hasTabs={!!sideTab}
                        maximized={maximized}
                        compact={compactTopic}
                        selected={sideTab}
                        leading={split ? gitStatus : undefined}
                        onToggle={() =>
                          compactTopic && sideVisible
                            ? focusPane(activePane === "side" ? "main" : "side")
                            : toggleSidePane()
                        }
                        onMaximize={toggleSideMaximized}
                        archived={agent.archived}
                        canOpenDiff={canOpenDiff}
                        allowedTools={hubAllowedTools}
                        pluginViews={pluginViews.workspaceTabs}
                        onNewChat={() => newChat(agent.id, "side")}
                        onOpen={(item) =>
                          openTab(
                            contextualTool(item, activeTab),
                            agent.id,
                            "side",
                          )
                        }
                      />
                    )}
                    {split && !maximized && (
                      <WorkspaceDivider
                        ratio={workspace.splitRatio ?? 50}
                        onChange={resizePanes}
                      />
                    )}
                    <div className="workspace-body">
                      {!agent && !(sharedWorkspace && (mainTab || sideTab)) ? (
                        hub ? (
                          overview.isPending ? (
                            <Loading />
                          ) : (
                            <div className="welcome">
                              <img
                                className="welcome-mark"
                                src={leverIcon}
                                width={88}
                                height={88}
                                alt="Lever"
                              />
                              <h2>{hub.activeNode.name}</h2>
                              <p>
                                {agents.length === 0
                                  ? "该设备尚未开放任何智能体，请在设备端「设置 → 远程与设备」中开放。"
                                  : t("workspace.description")}
                              </p>
                              {canManage(hub.activeNode) && (
                                <Button
                                  onClick={() =>
                                    setCreate({ nodeId: hub.activeNode.nodeId })
                                  }
                                >
                                  <Plus size={16} />
                                  {t("agents.create")}
                                </Button>
                              )}
                            </div>
                          )
                        ) : (
                          <div className="welcome">
                            <img
                              className="welcome-mark"
                              src={leverIcon}
                              width={88}
                              height={88}
                              alt="Lever"
                            />
                            <h2>{t("workspace.welcome")} </h2>
                            <p>{t("workspace.description")}</p>
                            {providers.isPending ? (
                              <Skeleton className="h-8 w-24" />
                            ) : needsConnection ? (
                              <Button onClick={() => showProviderSettings()}>
                                {t("connections.connectRuntime")}
                              </Button>
                            ) : (
                              <Button onClick={() => setCreate({})}>
                                <Plus size={16} />
                                {t("agents.create")}
                              </Button>
                            )}
                            <div className="welcome-meta">
                              <span>{t("workspace.local")} </span>
                              {!!availableConnections?.length && (
                                <span>
                                  {availableConnections
                                    .map((p) => p.name)
                                    .join(" · ")}
                                </span>
                              )}
                            </div>
                          </div>
                        )
                      ) : agent && !mainTab && !maximized ? (
                        <WorkspaceStart
                          key={agent.id}
                          agent={agent}
                          agents={overview.data!.agents}
                          chats={activityChats}
                          conversations={agentActivity!.conversations}
                          visible={page === "agents"}
                          hasDraft={workspace.tabs.some(
                            (tab) =>
                              tab.kind === "draft" ||
                              (tab.kind === "chats" &&
                                tab.chatMode === "draft"),
                          )}
                          onFocus={() => focusPane("main")}
                          onOpenDraft={() => newChat(agent.id, "main")}
                          onConversation={(chatId, topicId) => {
                            const targetTabId = openConversation(
                              chatId,
                              topicId,
                            );
                            if (!topicId && targetTabId)
                              focusWorkspaceTab(targetTabId);
                          }}
                          onOpen={(tab) => {
                            openTab(tab, agent.id, "main");
                            focusWorkspaceTab(tab.id);
                          }}
                          onSent={(chatId) =>
                            finishDraft(
                              agent.id,
                              chatId,
                              page === "agents" && activePane === "main",
                              "main",
                            )
                          }
                        />
                      ) : null}
                      {panels.map(({ key: panelKey, owner, agent, tab: t, inTabStrip }) => {
                        const current = owner === selected;
                        const shown = inTabStrip && current && isVisible(t.id);
                        const active = shown && page === "agents";
                        const reveal =
                          inTabStrip &&
                          revealEntry &&
                          revealEntry.tabId === t.id &&
                          revealEntry.key !== handledRevealKey.current
                            ? revealEntry
                            : undefined;
                        const conversation = isConversationTab(t);
                        const retained = recent.some(
                          (entry) =>
                            entry.agentId === owner &&
                            conversationRetentionKey(entry.tab) === panelKey,
                        );
                        const browserSourceTopic =
                          t.kind === "browser" &&
                          t.sourceConversation?.startsWith("topic:")
                            ? t.sourceConversation.slice("topic:".length)
                            : undefined;
                        const readable =
                          active &&
                          focused &&
                          !create &&
                          !forward &&
                          !workspaceSearch &&
                          !overview.data?.permissionSettings?.needsSetup;
                        const panel = (
                          <div
                            key={`${owner}:${panelKey}`}
                            className="tab-panel"
                            data-visible={active}
                            data-conversation={conversation || undefined}
                            data-pane={paneOf(t)}
                            onPointerDownCapture={() => {
                              rememberConversation(t.id);
                              focusPane(paneOf(t));
                            }}
                            onFocusCapture={() => {
                              rememberConversation(t.id);
                              focusPane(paneOf(t));
                            }}
                            role="tabpanel"
                            id={
                              inTabStrip || t.kind !== "chats"
                                ? `panel-${encodeURIComponent(t.id)}`
                                : undefined
                            }
                            aria-labelledby={
                              inTabStrip
                                ? `tab-${encodeURIComponent(t.id)}`
                                : undefined
                            }
                            hidden={!conversation && !isSelected(t.id)}
                            inert={!active}
                            aria-hidden={!active}
                          >
                            <KeepTabOpenProvider
                              tabId={t.id}
                              owner={owner}
                              preview={
                                (workspaces[owner] ?? workspace).previews?.[
                                  paneOf(t)
                                ] === t.id
                              }
                              keepTab={stableKeepTab}
                            >
                              <MountOnVisit
                                visible={active || t.kind === "draft"}
                                fallback={<Loading />}
                              >
                                {t.kind === "browser" && t.htmlPreview ? (
                                  <HtmlPreviewPanel
                                    preview={{
                                      src: t.htmlPreview,
                                      title: t.title,
                                    }}
                                    onNavigate={(next) =>
                                      replaceTab(
                                        t.id,
                                        {
                                          ...t,
                                          htmlPreview: next.src,
                                          title: next.title,
                                        },
                                        owner,
                                      )
                                    }
                                  />
                                ) : t.kind === "browser" && agent ? (
                                  <BrowserPanel
                                    tab={t}
                                    agent={owner}
                                    visible={active}
                                    floating={
                                      current &&
                                      page === "agents" &&
                                      floatingBrowser === t.id
                                    }
                                    onFloat={(float) => {
                                      setFloatingBrowser(float ? t.id : "");
                                      if (float && !agent.archived)
                                        composerTarget(t.sourceConversation);
                                      else selectTab(t.id);
                                    }}
                                    onLocation={(url, title) =>
                                      updateBrowserLocation(
                                        owner,
                                        t.id,
                                        url,
                                        title,
                                      )
                                    }
                                    onProfileChange={(profileId) =>
                                      updateBrowserProfile(
                                        owner,
                                        t.id,
                                        profileId,
                                      )
                                    }
                                    onFocus={() => focusPane(paneOf(t))}
                                    onAdd={
                                      current &&
                                      !agent.archived &&
                                      (!browserSourceTopic ||
                                        overview.data?.conversations.some(
                                          (item) =>
                                            item.agentId === owner &&
                                            item.kind === "topic" &&
                                            item.id === browserSourceTopic,
                                        ))
                                        ? (context) =>
                                            addBrowserContext(
                                              context,
                                              t.sourceConversation,
                                            )
                                        : undefined
                                    }
                                  />
                                ) : t.kind === "notes" ? (
                                  <WorkspaceNotes
                                    visible={active}
                                    agents={overview.data?.agents ?? noAgents}
                                    chats={overview.data?.chats ?? noChats}
                                    canOpenOtherPane={!compactWorkbench}
                                    onOpenChat={openTaskChat}
                                    onOpenConversation={openLinkedConversation}
                                    onOpenRun={chatNavigation.onOpenRun}
                                  />
                                ) : t.kind === "shared" ? (
                                  active && (
                                    <SharedChat
                                      conversation={t.shared}
                                      onOpenFile={openSharedHostFile}
                                      active={readable}
                                      focusedPane={
                                        current &&
                                        page === "agents" &&
                                        activeTab?.id === t.id
                                      }
                                      findRequestKey={
                                        current &&
                                        activeFindRequest?.tabId === t.id &&
                                        activeFindRequest.scopeId ===
                                          `shared:${t.id}`
                                          ? activeFindRequest.key
                                          : 0
                                      }
                                      onFindHandled={onFindHandled}
                                    />
                                  )
                                ) : t.kind === "files" &&
                                  t.file?.source?.kind === "host" &&
                                  !agent ? (
                                  <Files
                                    source={t.file.source}
                                    scope={{
                                      roots: [t.file.root],
                                      primaryRootId: t.file.root.id,
                                    }}
                                    dark={dark}
                                    initialFile={t.file}
                                    initialDirectoryOpen={false}
                                    initialPreview
                                    active={
                                      page === "agents" &&
                                      activeTab?.id === t.id
                                    }
                                    onOpenExternalFile={openSharedHostFile}
                                  />
                                ) : !agent ? null : conversation &&
                                  !retained &&
                                  !active ? null : t.kind === "draft" ? (
                                  <NewChat
                                    visible={active}
                                    agent={agent}
                                    agents={overview.data!.agents}
                                    onSent={(chatId) =>
                                      finishDraft(agent.id, chatId, active)
                                    }
                                  />
                                ) : t.kind === "chats" || t.kind === "chat" ? (
                                  (() => {
                                    const isHub = t.kind === "chats";
                                    const resolvedChatId = isHub
                                      ? ((t.chatId &&
                                        allChats.some(
                                          (item) =>
                                            item.id === t.chatId &&
                                            item.agentId === agent.id,
                                        )
                                          ? t.chatId
                                          : undefined) ??
                                        firstChat?.id ??
                                        "")
                                      : t.id;
                                    const chatOwnerId = isHub
                                      ? agent.id
                                      : allChats.find(
                                          (item) => item.id === t.id,
                                        )?.agentId;
                                    const chatAgent =
                                      (chatOwnerId
                                        ? agents.find(
                                            (item) => item.id === chatOwnerId,
                                          )
                                        : undefined) ?? agent;
                                    const mainConversation =
                                      active && resolvedChatId
                                        ? overview.data?.conversations.find(
                                            (item) =>
                                              item.chatId === resolvedChatId &&
                                              item.kind === "main",
                                          )
                                        : undefined;
                                    const expandedTopicConversation =
                                      active && t.expandedTopicId
                                        ? overview.data?.conversations.find(
                                            (item) =>
                                              item.id === t.expandedTopicId,
                                          )
                                        : undefined;
                                    return (
                                      <HubChatPanel
                                        {...chatNavigation}
                                        isHub={isHub}
                                        ownerAgentId={agent.id}
                                        pane={paneOf(t)}
                                        canSplit={!compactWorkbench}
                                        onUpdateHub={stableUpdateChatHub}
                                        onDetach={stableDetachChat}
                                        onCreateChat={stableNewChat}
                                        onDraftCreated={stableFinishDraft}
                                        onSearchHistoryMessages={
                                          stableSearchHistoryMessages
                                        }
                                        onPrefetchHistoryChat={
                                          stablePrefetchHistoryChat
                                        }
                                        positions={messagePositions}
                                        tabId={t.id}
                                        standalone={!isHub}
                                        chatMode={isHub ? t.chatMode : "chat"}
                                        chatId={resolvedChatId}
                                        agent={chatAgent}
                                        onLocateTask={showTasks}
                                        onLocateChannel={showChannel}
                                        onForward={startForward}
                                        visible={readable}
                                        enabled={active}
                                        focusedPane={
                                          inTabStrip &&
                                          current &&
                                          page === "agents" &&
                                          activeTab?.id === t.id
                                        }
                                        findRequest={
                                          inTabStrip &&
                                          current &&
                                          activeFindRequest?.tabId === t.id
                                            ? activeFindRequest
                                            : undefined
                                        }
                                        onFindHandled={onFindHandled}
                                        focus={
                                          activeFocusComposer?.tabId === t.id &&
                                          active
                                            ? activeFocusComposer.key
                                            : 0
                                        }
                                        onFocused={onComposerFocused}
                                        lastReadCursor={
                                          mainConversation
                                            ? (readCursors[
                                                mainConversation.id
                                              ] ?? 0)
                                            : 0
                                        }
                                        unreadSequence={
                                          mainConversation?.unreadSequence ?? 0
                                        }
                                        expandedTopicReadCursor={
                                          active && t.expandedTopicId
                                            ? (readCursors[t.expandedTopicId] ??
                                              0)
                                            : 0
                                        }
                                        expandedTopicUnreadSequence={
                                          expandedTopicConversation?.unreadSequence ??
                                          0
                                        }
                                        onRead={markRead}
                                        expandedTopicId={t.expandedTopicId}
                                        openTopics={
                                          active ? visibleTopicIds : noTopicIds
                                        }
                                        pinnedTopicIds={
                                          active
                                            ? recentState.pinnedIds
                                            : noPinnedIds
                                        }
                                        onPinTopic={recentState.setPinned}
                                        readCursors={
                                          active
                                            ? readCursors
                                            : emptyReadCursors
                                        }
                                        clearedCursors={
                                          active
                                            ? recentState.cleared
                                            : emptyClearedCursors
                                        }
                                        openChatTabIds={
                                          active ? openChatTabIds : noChatTabIds
                                        }
                                        revealKey={reveal?.key}
                                        revealTopic={reveal?.topicId}
                                        revealRun={reveal?.runId}
                                        revealHighlight={reveal?.highlight}
                                        revealComparison={reveal?.comparisonId}
                                        focusRevealedEntry={reveal?.focusEntry}
                                        onRevealed={onRevealed}
                                      />
                                    );
                                  })()
                                ) : t.kind === "topic" && t.topic ? (
                                  (() => {
                                    const topicConversation = active
                                      ? overview.data?.conversations.find(
                                          (item) =>
                                            item.id === t.topic!.sessionId,
                                        )
                                      : undefined;
                                    return (
                                      <TopicConversation
                                        positions={messagePositions}
                                        onOpenFile={chatNavigation.onOpenFile}
                                        onOpenTool={openTopicPanelTool}
                                        chatId={t.topic.chatId}
                                        sessionId={t.topic.sessionId}
                                        onOpenRun={chatNavigation.onOpenRun}
                                        onOpenAgent={chatNavigation.onOpenAgent}
                                        onOpenAutomation={
                                          chatNavigation.onOpenAutomation
                                        }
                                        onOpenTopic={openTopic}
                                        agent={agent}
                                        visible={readable}
                                        enabled={active}
                                        focusedPane={
                                          current &&
                                          page === "agents" &&
                                          activeTab?.id === t.id
                                        }
                                        findRequestKey={
                                          current &&
                                          activeFindRequest?.tabId === t.id &&
                                          activeFindRequest.scopeId ===
                                            `topic:${t.topic.sessionId}`
                                            ? activeFindRequest.key
                                            : 0
                                        }
                                        onFindHandled={onFindHandled}
                                        lastReadCursor={
                                          active
                                            ? (readCursors[t.topic.sessionId] ??
                                              0)
                                            : 0
                                        }
                                        unreadSequence={
                                          topicConversation?.unreadSequence ?? 0
                                        }
                                        onRead={markRead}
                                        onForward={startForward}
                                        onLocate={locateTopicSession}
                                        onLocateChannel={showChannel}
                                        focus={
                                          activeFocusComposer?.tabId === t.id &&
                                          active
                                            ? activeFocusComposer.key
                                            : 0
                                        }
                                        onFocused={onComposerFocused}
                                        revealKey={reveal?.key}
                                        revealRun={reveal?.runId}
                                        revealHighlight={reveal?.highlight}
                                        onRevealed={onRevealed}
                                      />
                                    );
                                  })()
                                ) : t.kind === "plugin" ? (
                                  (() => {
                                    const viewKey = pluginViewKey(
                                      t.pluginView.pluginId,
                                      t.pluginView.viewId,
                                    );
                                    const descriptor =
                                      pluginViews.byKey.get(viewKey);
                                    if (!descriptor) {
                                      return (
                                        <div className="plugin-view-state">
                                          <div className="flex flex-col items-center gap-3 text-center text-sm text-muted-foreground">
                                            <p>
                                              {i18n.t(
                                                "plugins.views.unavailable",
                                              )}
                                            </p>
                                            <div className="flex items-center gap-2">
                                              <Button
                                                variant="outline"
                                                size="sm"
                                                onClick={() =>
                                                  showPlugin(
                                                    t.pluginView.pluginId,
                                                  )
                                                }
                                              >
                                                {i18n.t(
                                                  "plugins.views.pluginSettings",
                                                )}
                                              </Button>
                                              <Button
                                                variant="ghost"
                                                size="sm"
                                                onClick={() =>
                                                  closeWorkspaceTabs(
                                                    [{ agentId: agent.id, tab: t }],
                                                    true,
                                                  )
                                                }
                                              >
                                                {i18n.t("common.close")}
                                              </Button>
                                            </div>
                                          </div>
                                        </div>
                                      );
                                    }
                                    const companionChat =
                                      mainTab?.kind === "chat"
                                        ? mainTab.id
                                        : mainTab?.kind === "topic"
                                          ? mainTab.topic.chatId
                                          : sideTab?.kind === "chat"
                                            ? sideTab.id
                                            : undefined;
                                    const companionSession =
                                      mainTab?.kind === "topic"
                                        ? mainTab.topic.sessionId
                                        : undefined;
                                    return (
                                      <PluginViewHost
                                        descriptor={descriptor}
                                        dark={dark}
                                        context={{
                                          surface: "workspaceTab",
                                          agentId: agent.id,
                                          chatId: companionChat,
                                          sessionId: companionSession,
                                          scopePaths: agent.profile.roots.map(
                                            (root) => root.path,
                                          ),
                                        }}
                                        reloadKey={
                                          pluginViewReloadKeys.get(viewKey) ?? 0
                                        }
                                        host={pluginBridgeHost}
                                        onTitleChange={(nextTitle) =>
                                          setPluginTabTitles((prev) => {
                                            if (prev.get(t.id) === nextTitle)
                                              return prev;
                                            const next = new Map(prev);
                                            next.set(t.id, nextTitle);
                                            return next;
                                          })
                                        }
                                      />
                                    );
                                  })()
                                ) : t.kind === "profile" ? (
                                  <div className="profile-scroll">
                                    <Profile
                                      key={agent.id}
                                      agent={agent}
                                      agents={overview.data!.agents}
                                      projects={projects}
                                      homeDir={overview.data?.homeDir ?? ""}
                                      onOpenAutomation={
                                        hub ? undefined : showAutomations
                                      }
                                      onOpenSession={(target) => {
                                        const isTopic =
                                          overview.data?.conversations.some(
                                            (c) =>
                                              c.id === target.sessionId &&
                                              c.kind === "topic",
                                          ) ?? false;
                                        openRun(
                                          {
                                            agentId: agent.id,
                                            chatId: target.chatId,
                                            sessionId: target.sessionId,
                                            runId: target.runId ?? "",
                                            topic: isTopic,
                                          },
                                          target.title || agent.name,
                                        );
                                      }}
                                    />
                                  </div>
                                ) : t.kind === "files" || isSelected(t.id) ? (
                                  <ScopedTool
                                    tab={t}
                                    sessionId={
                                      t.sessionId ??
                                      t.diff?.sessionId ??
                                      sessionIdFor(t)
                                    }
                                    agent={agent}
                                    agents={agents}
                                    dark={dark}
                                    active={
                                      page === "agents" &&
                                      activeTab?.id === t.id
                                    }
                                    openFile={toolOpenFile}
                                    onFeedback={toolFeedback}
                                    onReference={toolReference}
                                  />
                                ) : null}
                              </MountOnVisit>
                            </KeepTabOpenProvider>
                          </div>
                        );
                        const source = conversation || t.kind === "shared";
                        if (!source && !(t.kind === "browser" && t.htmlPreview))
                          return panel;
                        return (
                          <HtmlPreviewHost
                            key={`${owner}:${panelKey}`}
                            onOpenTab={
                              source
                                ? (preview, file) =>
                                    openHtmlTab(owner, t.id, preview, file)
                                : undefined
                            }
                          >
                            {panel}
                          </HtmlPreviewHost>
                        );
                      })}
                      {/* Keep terminal surfaces mounted across Agent switches and reconnect
                          hidden shells on reload before the backend detach timeout. */}
                      {Object.entries(workspaces).flatMap(([agentId, state]) =>
                        overview.data?.agents.some(
                          (item) => item.id === agentId,
                        )
                          ? state.tabs
                              .filter((item) => item.kind === "terminal")
                              .sort((a, b) => a.id.localeCompare(b.id))
                              .map((item) => {
                                const pane = paneOf(item);
                                const active =
                                  page === "agents" &&
                                  agentId === selected &&
                                  isVisible(item.id);
                                return (
                                  <TerminalTabSlot
                                    key={`${agentId}:${item.id}`}
                                    agentId={agentId}
                                    item={item}
                                    pane={pane}
                                    active={active}
                                    selected={
                                      agentId === selected &&
                                      isSelected(item.id)
                                    }
                                    focused={active && activePane === pane}
                                    closingTab={closingTerminals.has(item.id)}
                                    dark={dark}
                                    isDesktop={isDesktop}
                                    onFocusPane={stableFocusPane}
                                    onUpdateLayout={stableUpdateTerminalLayout}
                                    onOpenPreview={stableOpenTerminalPreview}
                                    onCreateTerminal={stableCreateTerminal}
                                    onCloseTab={stableCloseWorkspaceTab}
                                  />
                                );
                              })
                          : [],
                      )}
                    </div>
                  </WorkspaceLayout>
                </WorkspaceDrag>}
                </div>
              </main>
            </div>
          </MotionConfig>
          {workspaceSearch && overview.data && (
            <WorkspaceSearch
              key={workspaceSearch.key}
              initialType={workspaceSearch.type}
              initialScope={workspaceSearch.scope}
              initialQuery={workspaceSearch.initialQuery}
              initialSubViewId={workspaceSearch.initialSubViewId}
              commands={buildWorkbenchCommands({
                t,
                page,
                isHub,
                agent,
                agents: overview.data.agents,
                hasWorkspace: Boolean(agent || sharedWorkspace),
                canOpenDiff,
                allowedTools: hubAllowedTools,
                sidebarOpen: sidebar,
                split,
                hasSideTab: Boolean(sideTab),
                maximized,
                hasActiveTab: Boolean(activeTab),
                canReopenTab: closedTabs.current.length > 0,
                pluginWorkspaceTabs: pluginViews.workspaceTabs,
                pluginPrimaryViews: pluginViews.primary,
                attentionCount: attentionItems.length,
                automations: paletteAutomations.data,
                automationsLoading: paletteAutomations.isPending,
                composer:
                  page === "agents"
                    ? resolveComposerHandle(
                        activePane,
                        workspaceSearch.returnFocus,
                      )
                    : undefined,
                terminal:
                  page === "agents"
                    ? resolveTerminalHandle(
                        activePane,
                        workspaceSearch.returnFocus,
                      )
                    : undefined,
                theme,
                dark,
                chatWidth: preferences.chatWidth,
                chatFontSize: preferences.chatFontSize,
                showContextUsage: preferences.showContextUsage,
                sendShortcut: preferences.sendShortcut,
                followUpBehavior: preferences.followUpBehavior,
                shortcutOverrides: preferences.shortcutOverrides,
                shortcutWhenOverrides: preferences.shortcutWhenOverrides,
                actions: {
                  setPage: (nextPage) => {
                    if (nextPage === "agents") {
                      setAttentionOpen(false);
                      resumeAgents();
                      return;
                    }
                    if (nextPage === "tasks") setTasksOpened(true);
                    setAttentionOpen(false);
                    setPage(nextPage);
                  },
                  openAttentionInbox: () => openAttentionInbox(),
                  openPluginPrimary: (item) =>
                    setPage(pluginPrimaryPage(item.pluginId, item.view.id)),
                  openPluginWorkspace: (item) =>
                    openPluginWorkspaceTab(item.pluginId, item.view.id),
                  openSettings,
                  openShortcutSettings,
                  openTool: openWorkspaceTool,
                  openNewTerminal: openNewTerminalTab,
                  openDiff: () => openWorkspaceTool("diff"),
                  newChat: () => {
                    if (agent && !agent.archived) openNewWorkspaceChat(agent.id);
                  },
                  find: () => {
                    findInCurrentConversation();
                  },
                  toggleSidebar: toggleAgentSidebar,
                  toggleSidePane,
                  toggleMaximizeSidePane: toggleSideMaximized,
                  focusOtherPane: focusOtherWorkspacePane,
                  closeTab: () => {
                    if (activeTab) closeWorkspaceTab(activeTab.id);
                  },
                  reopenTab: reopenWorkspaceTab,
                  previousTab: () => {
                    switchPaneTab(-1);
                  },
                  nextTab: () => {
                    switchPaneTab(1);
                  },
                  setTheme,
                  setChatWidth: (chatWidth) => updatePreferences({ chatWidth }),
                  setChatFontSize: (chatFontSize) =>
                    updatePreferences({ chatFontSize }),
                  setShowContextUsage: (showContextUsage) =>
                    updatePreferences({ showContextUsage }),
                  setSendShortcut: (sendShortcut) =>
                    updatePreferences({ sendShortcut }),
                  setFollowUpBehavior: (followUpBehavior) =>
                    updatePreferences({ followUpBehavior }),
                },
              })}
              recentCommandIds={recentCommandIds}
              onCommandRun={(id) =>
                setRecentCommandIds(recordRecentCommand(id))
              }
              fileSource={workspaceSearch.fileSource}
              overview={overview.data}
              readCursors={readCursors}
              returnFocus={workspaceSearch.returnFocus}
              onClose={() => setWorkspaceSearch(undefined)}
              onAgent={(id) => {
                switchAgent(id);
                setPage("agents");
              }}
              onFile={(root, path, source) => {
                const id = openFile({ root, path }, source);
                choose(source.id);
                setPage("agents");
                focusWorkspaceTab(id);
              }}
              onSelect={(chatId, topicId, runId) => {
                void openConversation(chatId, topicId, runId);
                if (!topicId && !runId)
                  requestAnimationFrame(() =>
                    document
                      .getElementById(`tab-${encodeURIComponent(chatId)}`)
                      ?.focus(),
                  );
              }}
            />
          )}
          {forward && overview.data && (
            <ForwardMessageDialog
              message={forward.message}
              sourceChatId={forward.sourceChatId}
              overview={overview.data}
              onClose={() => setForward(undefined)}
              onForwarded={handleForwarded}
            />
          )}
          <Dialog
            open={!!create}
            onOpenChange={(open) => {
              if (!open) {
                createDraftRef.current = undefined;
                setCreate(undefined);
              }
            }}
          >
            <DialogContent className="agent-dialog">
              {(() => {
                const createDeviceSelector =
                  create && !create.source && !isHub ? (
                    <NodeTargetSelect
                      local
                      nodes={adminNodes}
                      routes={nodeRoutes}
                      value={create.nodeId ?? ""}
                      onAddSSHHost={() => setSshConnectOpen(true)}
                      change={(nodeId) => {
                        if (!nodeId && desktopRemote?.activeNode) {
                          const draftSeed = createDraftRef.current;
                          createDraftRef.current = undefined;
                          setCreate(undefined);
                          desktopRemote.onSelectLocal({
                            openCreate: true,
                            createDraft: draftSeed,
                          });
                          return;
                        }
                        setCreate({ ...create, nodeId });
                      }}
                    />
                  ) : undefined;
                if (create?.nodeId) {
                  if (!createTarget) {
                    return (
                      <div className="agent-create-form">
                        <div className="agent-create-body">
                          {createDeviceSelector && (
                            <div className="profile-panel panel-surface">
                              <div className="profile-panel-row is-responsive">
                                {createDeviceSelector}
                              </div>
                            </div>
                          )}
                          <p className="text-sm text-muted-foreground">
                            所选设备当前无法创建 Agent，请检查设备连接和管理权限。
                          </p>
                        </div>
                      </div>
                    );
                  }
                  const targetNodeAgents =
                    effectiveNodes.find(
                      (n) => n.node.nodeId === createTarget.nodeId,
                    )?.agents ?? noAgents;
                  return (
                    <NodeAgentForm
                      key={createTarget.nodeId}
                      node={createTarget}
                      nodeAgents={targetNodeAgents}
                      inDialog
                      deviceSelector={createDeviceSelector}
                      initialDraft={createDraftRef.current}
                      onDraftChange={(seed) => {
                        createDraftRef.current = seed;
                      }}
                      done={(saved) => {
                        createDraftRef.current = undefined;
                        setCreate(undefined);
                        if (isHub) {
                          void queryClient.invalidateQueries({
                            queryKey: ["overview"],
                          });
                          choose(saved.id);
                        } else if (desktopRemote) {
                          if (
                            desktopRemote.activeNode?.nodeId ===
                            createTarget.nodeId
                          ) {
                            void queryClient.invalidateQueries({
                              queryKey: ["overview"],
                            });
                            newChat(saved.id, "main");
                          } else {
                            desktopRemote.onSelectRemote(createTarget, {
                              agentId: saved.id,
                              newChat: true,
                            });
                          }
                        } else {
                          choose(nodeAgentKey(createTarget.nodeId, saved.id));
                        }
                      }}
                    />
                  );
                }
                if (!create) return null;
                return (
                  <Profile
                    key={create.source?.id ?? "new"}
                    agents={overview.data?.agents ?? noAgents}
                    projects={projects}
                    homeDir={overview.data?.homeDir ?? ""}
                    creation={{
                      ...create,
                      deviceSelector: createDeviceSelector,
                      initialDraft: createDraftRef.current,
                      onDraftChange: (seed) => {
                        createDraftRef.current = seed;
                      },
                      onSave: (saved) => {
                        createDraftRef.current = undefined;
                        queryClient.setQueryData<Overview>(
                          ["overview"],
                          (current) =>
                            current &&
                            !current.agents.some(({ id }) => id === saved.id)
                              ? {
                                  ...current,
                                  agents: [...current.agents, saved],
                                }
                              : current,
                        );
                        setCreate(undefined);
                        newChat(saved.id, "main");
                      },
                    }}
                  />
                );
              })()}
            </DialogContent>
          </Dialog>
          {!isHub && (
            <SSHHostConnectDialog
              open={sshConnectOpen}
              onOpenChange={setSshConnectOpen}
              onConnected={(res) => {
                setCreate((prev) =>
                  prev ? { ...prev, nodeId: res.nodeId } : prev,
                );
              }}
            />
          )}
          {hub ? (
            <>
              {(tasksOpened || hub.page === "tasks") &&
                (["workspace", "admin"].includes(hub.activeNode.accessLevel) ? (
                  <TasksPage
                    visible={hub.page === "tasks"}
                    agents={overview.data?.agents ?? noAgents}
                    chats={overview.data?.chats ?? noChats}
                    requests={overview.data?.requests ?? noRequests}
                    revealTask={revealTask}
                    onLocated={onTaskLocated}
                    onOpenChat={openTaskChat}
                    onOpenConversation={openLinkedConversation}
                    onOpenRun={openRun}
                    onComposeDraft={composeAgentDraft}
                    onOpenAutomation={showAutomations}
                  />
                ) : hub.page === "tasks" ? (
                  <div className="workspace-frame">
                    <main className="workbench">
                      <div className="flex flex-1 items-center justify-center p-6">
                        <Empty>
                          <EmptyHeader>
                            <EmptyTitle>{t("nav.tasks")}</EmptyTitle>
                            <EmptyDescription>
                              当前设备未开放工作区权限，请在电脑端「设置 → 远程设备」将访问级别调整为「工作区」或「管理」后查看 Works。
                            </EmptyDescription>
                          </EmptyHeader>
                        </Empty>
                      </div>
                    </main>
                  </div>
                ) : null)}
              {hub.page !== "agents" && hub.page !== "tasks"
                ? hub.renderPage(hub.page)
                : null}
            </>
          ) : !isDesktopRemote ? (
            <>
              <PermissionSetupDialog
                open={Boolean(overview.data?.permissionSettings?.needsSetup)}
              />
              <AnalyticsNoticeDialog
                blocked={Boolean(overview.data?.permissionSettings?.needsSetup)}
              />
              {page === "skills" && (
                <SkillsPage
                  agents={overview.data?.agents ?? noAgents}
                  selectedAgentId={selected}
                  providers={providers.data ?? noProviders}
                  homeDir={overview.data?.homeDir ?? ""}
                  dark={dark}
                />
              )}
              {page === "plugins" && (
                <PluginsPage
                  key={pluginTarget ?? "all"}
                  agents={overview.data?.agents ?? noAgents}
                  initialPlugin={pluginTarget}
                  onManageConnections={(pluginId) =>
                    showProviderSettings(undefined, pluginId)
                  }
                  onOpenBrowserComputerSettings={openBrowserComputerSettings}
                  onOpenChat={openChat}
                  onOpenTopic={(chatId, sessionId, agentId, title, kind) => {
                    if (kind === "topic" && sessionId) {
                      openRun(
                        {
                          chatId,
                          sessionId,
                          agentId,
                          topic: true,
                          runId: "",
                        },
                        title,
                      );
                    } else {
                      openChat(chatId, agentId, title);
                    }
                  }}
                  onOpenPersonalReceipt={(receipt, title) => {
                    if (receipt.topic && receipt.sessionId)
                      openRun(
                        {
                          chatId: receipt.chatId,
                          sessionId: receipt.sessionId,
                          agentId: receipt.agentId,
                          topic: true,
                          runId: receipt.runId ?? "",
                        },
                        title,
                      );
                    else openChat(receipt.chatId, receipt.agentId, title);
                  }}
                  onOpenWorks={() => showTasks()}
                  onOpenAutomations={showAutomations}
                  onOpenPrimaryView={(pluginId, viewId) =>
                    setPage(pluginPrimaryPage(pluginId, viewId))
                  }
                  onOpenWorkspaceTab={(pluginId, viewId) =>
                    openPluginWorkspaceTab(pluginId, viewId)
                  }
                  onReloadView={reloadPluginView}
                />
              )}
              {page === "automations" && (
                <AutomationsPage
                  agents={overview.data?.agents ?? noAgents}
                  defaultAgentId={selected}
                  chats={overview.data?.chats ?? noChats}
                  requests={overview.data?.requests ?? noRequests}
                  selectedId={selectedAutomation}
                  onSelect={setSelectedAutomation}
                  onOpenChat={openTaskChat}
                  onOpenRun={chatNavigation.onOpenRun}
                  onOpenAgent={(id) => {
                    chatNavigation.onOpenAgent(id);
                    setPage("agents");
                  }}
                  onForward={startForward}
                  onOpenFile={(file, source) => {
                    openChatFile(
                      file,
                      source,
                      companionPane(workspaceFor(source.id)?.tabs ?? []),
                    );
                    setPage("agents");
                  }}
                />
              )}
              {tasksOpened && (
                <TasksPage
                  visible={page === "tasks"}
                  agents={overview.data?.agents ?? noAgents}
                  chats={overview.data?.chats ?? noChats}
                  requests={overview.data?.requests ?? noRequests}
                  revealTask={revealTask}
                  onLocated={onTaskLocated}
                  onOpenChat={openTaskChat}
                  onOpenConversation={openLinkedConversation}
                  onOpenRun={openRun}
                  onComposeDraft={composeAgentDraft}
                  onOpenAutomation={showAutomations}
                />
              )}
              <PrimaryPluginViews
                activeKey={activePrimaryPlugin?.key ?? null}
                views={pluginViews.byKey}
                reloadKeys={pluginViewReloadKeys}
                dark={dark}
                host={pluginBridgeHost}
              />
              <MountOnVisit visible={page === "settings"}>
                <Suspense fallback={<Loading />}>
                  <SettingsPage
                    visible={page === "settings"}
                    theme={theme}
                    onThemeChange={setTheme}
                    overview={overview}
                    providerTarget={providerTarget}
                    browserComputerTarget={browserComputerTarget}
                    generalTarget={generalSettingsTarget}
                    shortcutsTarget={shortcutsTarget}
                    updatesTarget={updatesTarget}
                    usageStatsTarget={usageStatsTarget}
                    desktopUpdates={desktopUpdates}
                    onOpenPlugin={showPlugin}
                    onOpenChat={(chatId, agentId, title) => {
                      openChat(chatId, agentId, title);
                      setPage("agents");
                    }}
                    onOpenArchivedAgent={(target) => {
                      openAgentChat(target);
                      setPage("agents");
                    }}
                  />
                </Suspense>
              </MountOnVisit>
            </>
          ) : null}
        </WorkbenchShell>
        {!isRemotePeer && (
          <ChangeActionsDialog
            open={changeActionsDialog.open}
            onOpenChange={(open) =>
              setChangeActionsDialog((prev) => ({ ...prev, open }))
            }
            agent={changeActionsDialogAgent}
            project={changeActionsDialogProject}
            settings={
              overview.data?.changeActionSettings ??
              defaultChangeActionSettings
            }
          />
        )}
        {externalResourceRef && (
          <ExternalResourceDialog
            reference={externalResourceRef}
            onClose={() => setExternalResourceRef(null)}
          />
        )}
        </DiffNavigation.Provider>
      </ChangeActionsContext.Provider>
      </ChatClipProvider>
    </ComposerContext.Provider>
    </RuntimeProbesEnabledProvider>
  );
  return (
    <TooltipProvider delayDuration={300}>
      <AgentOrderContext value={agentOrder.agents}>
        {windowsDesktop ? (
          <div className="desktop-shell">
            <DesktopTitlebar
              dark={dark}
              sidebarOpen={sidebar}
              onNewChat={
                overview.isSuccess && agent && !agent.archived
                  ? () => openNewWorkspaceChat(agent.id)
                  : undefined
              }
              onCloseTab={
                canUseAgentActions && activeTab
                  ? () => closeWorkspaceTab(activeTab.id)
                  : undefined
              }
              onSearch={
                overview.isSuccess
                  ? (trigger) => showWorkspaceSearch({ trigger })
                  : undefined
              }
              onFind={
                canUseAgentActions && findTarget
                  ? () => {
                      findInCurrentConversation();
                    }
                  : undefined
              }
              onToggleSidebar={canUseAgentActions ? toggleAgentSidebar : undefined}
              onOpenSettings={openSettings}
              onCheckForUpdates={() => {
                openUpdatesSettings();
                void desktopUpdates.check();
              }}
            />
            {workbenchContent}
          </div>
        ) : (
          workbenchContent
        )}
      </AgentOrderContext>
      <ScriptDecisionsBanner hidden={attentionOpen} />
    </TooltipProvider>
  );
}

const ScopedTool = memo(function ScopedTool({
  tab,
  sessionId,
  agent: workspaceAgent,
  agents,
  dark,
  active,
  openFile,
  onFeedback,
  onReference,
}: {
  tab: WorkspaceTab;
  sessionId?: string;
  agent: Agent;
  agents: Agent[];
  dark: boolean;
  active: boolean;
  openFile: (
    file: FileSelection & { source?: SkillFileSource | HostFileSource },
    source: AgentFileSource,
  ) => void;
  onFeedback: (
    target: DiffFeedbackTarget,
    content: JSONContent[],
  ) => Promise<void>;
  onReference: (view: SessionView, reference: Reference) => void;
}) {
  const { t: translate } = useTranslation();
  const composer = useContext(ComposerContext);
  const externalFile = tab.file?.source ? tab.file : undefined;
  const workingCopyId = sessionId ? undefined : tab.workingCopyId;
  const view = useQuery({
    ...sessionQuery(sessionId ?? ""),
    enabled: !!sessionId,
  });
  const agent = agents.find((item) => item.id === view.data?.session.agentId) ?? workspaceAgent;
  const fileSource: AgentFileSource = {
    kind: "agent",
    id: agent.id,
    sessionId,
    workingCopyId,
  };
  const copies = useWorkingCopies(
    agent.profile.projectId || agent.id,
    !!workingCopyId,
    false,
    agent.profile.projectId ? "project" : "agent",
  );
  if (sessionId && view.isPending) return <Loading />;
  if (view.error)
    return <ErrorNotice error={view.error} retry={() => void view.refetch()} />;
  if (workingCopyId && copies.isPending) return <Loading />;
  const copy = workingCopyId
    ? copies.data?.find(({ id }) => id === workingCopyId)
    : undefined;
  if (workingCopyId && !availableGroup(copy))
    return (
      <ErrorNotice
        error={copies.error ?? new Error(translate("composer.sourceUnavailable"))}
        retry={() => void copies.refetch()}
      />
    );
  const scope = view.data?.session ?? copy;
  const scopedAgent = scope
    ? {
        ...agent,
        profile: {
          ...agent.profile,
          roots: scope.roots,
          primaryRootId: scope.primaryRootId,
        },
      }
    : agent;
  const scopedComposer =
    composer && view.data?.session.workingCopyId
      ? {
          ...composer,
          addToChat: agent.archived
            ? undefined
            : (reference: Reference) => onReference(view.data!, reference),
        }
      : composer;
  return (
    <ComposerContext.Provider value={scopedComposer}>
      <WorkspaceSession.Provider value={sessionId}>
        {tab.kind === "files" ? (
          <Files
            source={externalFile?.source ?? fileSource}
            scope={
              externalFile
                ? {
                    roots: [externalFile.root],
                    primaryRootId: externalFile.root.id,
                  }
                : scopedAgent.profile
            }
            workspaceRoots={scopedAgent.profile.roots}
            onOpenExternalFile={(next) => openFile(next, fileSource)}
            dark={dark}
            initialFile={tab.file}
            initialDirectoryOpen={!tab.file}
            initialPreview={externalFile ? true : undefined}
            active={active}
          />
        ) : (
          <Diff
            agent={scopedAgent}
            dark={dark}
            canReview={!tab.reviewChatId || !!sessionId}
            reviewChatId={tab.reviewChatId}
            openFile={(root, path) => openFile({ root, path }, fileSource)}
            initialTurn={tab.diff}
            target={tab.diffTarget}
            onFeedback={onFeedback}
          />
        )}
      </WorkspaceSession.Provider>
    </ComposerContext.Provider>
  );
});
