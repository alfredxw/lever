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
import {
  masterChatStatus,
  masterMainThreadStatus,
  preferredAgentChat,
  preferredMainChat,
  preferredMasterChat,
} from "@/components/workbench/chatHistoryModel";
import { hasAgentSessions } from "@/components/workbench/chatHubModel";
import { WorkspaceDivider } from "@/components/workbench/WorkspaceDivider";
import {
  selectAgentActivity,
  selectWorkbenchOverview,
  type WorkbenchOverview,
} from "@/components/workbench/workbenchOverview";
import { WorkspaceLayout } from "@/components/workbench/WorkspaceLayout";
import { QuickConnectCard } from "@/components/workbench/QuickConnectCard";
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
const ExternalResourceDialog = lazy(() =>
  import("@/features/chat/ExternalResourceDialog").then((m) => ({
    default: m.ExternalResourceDialog,
  })),
);
import {
  isSelectedAgentStillResolving,
  resolveAutoSelectedAgent,
  type HostLoadSnapshot,
} from "@/features/agents/agentSelection";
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
  type ComponentType,
  type ContextType,
  type ReactNode,
} from "react";
import { motion, MotionConfig } from "motion/react";
import type { JSONContent } from "@tiptap/core";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { Plus } from "lucide-react";
import { ScriptNotificationToast } from "@/components/notifications/ScriptNotificationToast";
import {
  formatNotificationPlainPreview,
  isRichNotificationBody,
  resolveScriptNotificationDuration,
  resolveScriptNotificationSourceLabel,
  shouldHydrateToastNotice,
} from "@/components/notifications/scriptNotificationToastModel";
import { buildNotificationActItem } from "@/features/chat/runNotificationsModel";
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyTitle,
} from "@/components/ui/empty";
import leverIcon from "@/assets/lever-icon-ui.png";
import type { NodeDescriptor } from "@/api/hub.gen";
import type {
  Agent,
  Chat as ChatData,
  Conversation,
  MessageQuote,
  NotificationAction,
  NotificationActResult,
  Overview,
  Project,
  ProviderInfo,
  Reference,
  Run,
  ScriptNotification,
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
  APIError,
  fetchLocalOverview,
} from "@/api/client";
import {
  agentAddressKey,
  HostProvider,
  LOCAL_HOST_ID,
  parseAgentAddress,
  useHostRegistry,
  type HostId,
  type HostRuntime,
} from "@/api/hostContext";
import { Chat } from "@/features/chat/Chat";
const SharedChat = lazy(() =>
  import("@/features/chat/SharedChat").then((m) => ({
    default: m.SharedChat,
  })),
);
import { sharedConversationKey } from "@/features/chat/sharedConversations";
import { draftChatId, NewChat } from "@/features/chat/NewChat";
import {
  ComposerContext,
  KeepConversationOpen,
  type ComposerInsertion,
  type SendNoteDraftToComposerPayload,
} from "@/features/chat/ComposerContext";
import {
  conversationDraftKey,
  hasConversationDraft,
  hasStoredComposerInput,
  saveComposerDraft,
  scopeDraftActivity,
  scopeDraftKeys,
  useAllComposerDraftActivity,
  useAllComposerDraftKeys,
} from "@/features/chat/composerDraft";
import { textPrompt } from "@/features/chat/prompt";
import type { TerminalChatContext } from "@/features/terminal/terminalReference";
import {
  DeviceEndorsementDialog,
  DeviceEndorsementStrip,
} from "@/features/cloud/DeviceEndorsementPrompt";
import { useDeviceEndorsement } from "@/features/cloud/useDeviceEndorsement";
import { pluginsQuery } from "@/features/plugins/pluginsQuery";
import type { PluginBridgeHostActions } from "@/features/plugins/views/PluginViewHost";
const PluginViewHost = lazy(() =>
  import("@/features/plugins/views/PluginViewHost").then((m) => ({
    default: m.PluginViewHost,
  })),
);
const PrimaryPluginViews = lazy(() =>
  import("@/features/plugins/views/PrimaryPluginViews").then((m) => ({
    default: m.PrimaryPluginViews,
  })),
);
import {
  applyPluginViewBadgeUpdate,
  collectEnabledPluginViews,
  orderPrimaryPluginViews,
  parsePluginPrimaryPage,
  pluginPrimaryPage,
  pluginViewKey,
  prunePluginViewBadges,
  type PluginViewBadge,
} from "@/features/plugins/views/pluginViewsModel";
import {
  hasQuestionDraft,
  pruneQuestionDrafts,
} from "@/features/chat/questionDraft";
import { TopicConversation } from "@/features/chat/Topic";
import { useAllSessionWatchesByHost } from "@/features/chat/SessionWatchBar";
import {
  prefetchAgentTopics,
  prefetchChat,
  prefetchConversation,
  prefetchTopic,
  seedSessionInfoFromCache,
  sessionQuery,
} from "@/features/chat/queries";
import type { ConversationLinkAttrs } from "@/features/tasks/ConversationLinkView";
import type { TaskDestination } from "@/features/tasks/TasksPage";
import type { ForwardMessageResult } from "@/features/chat/ForwardMessageDialog";
const ForwardMessageDialog = lazy(() =>
  import("@/features/chat/ForwardMessageDialog").then((m) => ({
    default: m.ForwardMessageDialog,
  })),
);
import { ChatClipProvider } from "@/features/chat/ChatClipContext";
import type { ClipHighlight } from "@/features/chat/conversationFindDom";
import type { CreateAgentDraftSeed } from "@/features/agents/Profile";
const Profile = lazy(() =>
  import("@/features/agents/Profile").then((m) => ({ default: m.Profile })),
);
import {
  agentNoticeConversationKey,
  createAgentNotificationTracker,
  hasDesktopNotifications,
  isAttentionNoticeKind,
  shouldShowInAppNotice,
  type AgentNotice,
  type AgentNotificationTracker,
} from "@/features/agents/desktopNotifications";
import {
  isConversationUnread,
  useConversationReadState,
} from "@/features/agents/useConversationReadState";
import { useRecentState } from "@/features/agents/useRecentState";
import {
  collectOpenSessionIds,
  conversationAutoClearBaseMs,
  evaluateAutoClear,
  hasSidebarActivity,
  isSidebarAutoClearMinutes,
  isSidebarAutoClearNoticeMinutes,
  type AutoClearEvaluation,
  type SidebarAutoClearMinutes,
  type SidebarAutoClearNoticeMinutes,
} from "@/features/agents/autoClear";
import { useTaskReminderSettings } from "@/features/tasks/taskDeadlines";
import { RemoteWorkbenchBanner } from "@/features/nodes/NodeDirectory";
import { useHostScope } from "@/features/nodes/useHostScope";
import {
  canManage,
  NodeAgentForm,
  NodeTargetSelect,
} from "@/features/nodes/NodeAgentForm";
const SSHHostConnectDialog = lazy(() =>
  import("@/features/settings/SSHHostDialog").then((m) => ({
    default: m.SSHHostConnectDialog,
  })),
);
import { AgentSidebar } from "@/features/agents/AgentSidebar";
import {
  AgentOrderContext,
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
import { createPersistentMessagePositions } from "@/components/ui/messageScrollerState";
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
import type { InboxOriginTarget } from "@/features/inbox/AttentionInbox";
type AttentionInboxComponent =
  typeof import("@/features/inbox/AttentionInbox")["AttentionInbox"];
let loadedAttentionInbox: AttentionInboxComponent | null = null;
let attentionInboxPromise: Promise<{ default: AttentionInboxComponent }> | null =
  null;
const loadAttentionInbox = () => {
  if (!attentionInboxPromise) {
    attentionInboxPromise = import("@/features/inbox/AttentionInbox").then(
      (m) => {
        loadedAttentionInbox = m.AttentionInbox;
        return { default: m.AttentionInbox };
      },
    );
  }
  return attentionInboxPromise;
};
const LazyAttentionInbox = lazy(loadAttentionInbox);
// Render preloaded AttentionInbox synchronously so React 19's 300ms Suspense
// fallback throttle never stalls the first visit to the Master Agent.
function AttentionInbox(props: ComponentProps<AttentionInboxComponent>) {
  const startedSync = useRef(Boolean(loadedAttentionInbox));
  if (startedSync.current && loadedAttentionInbox) {
    const SyncInbox = loadedAttentionInbox as ComponentType<
      ComponentProps<AttentionInboxComponent>
    >;
    return <SyncInbox {...props} />;
  }
  return <LazyAttentionInbox {...props} />;
}
import {
  buildCardQuoteForSecretary,
  findSecretaryAgent,
  isProtectedAttentionSessionItem,
  selectUnifiedAttentionItems,
  type AttentionDomain,
  type ResolvedAttentionEntry,
} from "@/features/inbox/attentionModel";
import {
  UnifiedPendingBridges,
  useUnifiedPendingStore,
} from "@/features/inbox/useUnifiedPendingStore";
import { buildTrayAttentionSnapshot } from "@/features/tray/trayModel";
import { useAllPendingScriptDecisions } from "@/features/inbox/usePendingScriptDecisions";
import { HtmlPreviewHost, HtmlPreviewPanel } from "@/features/chat/HtmlPreview";
import { subscribePopoutMainTargets } from "@/features/popout/popoutSync";
import type { HtmlPreview } from "@/features/chat/chatFileLinks";
const SettingsPage = lazy(() =>
  import("@/features/settings/SettingsPage").then((m) => ({
    default: m.SettingsPage,
  })),
);
import { useDesktopUpdates } from "@/features/settings/useDesktopUpdates";
const PermissionSetupDialog = lazy(() =>
  import("@/features/settings/PermissionSetupDialog").then((m) => ({
    default: m.PermissionSetupDialog,
  })),
);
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
import type { AutomationSelection } from "@/features/automations/AutomationsPage";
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
const ChangeActionsDialog = lazy(() =>
  import("@/features/diff/ChangeActionsDialog").then((m) => ({
    default: m.ChangeActionsDialog,
  })),
);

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
const WorkspaceNotes = lazy(() => import("@/features/tasks/WorkspaceNotes"));
const DesktopPanel = lazy(() => import("@/features/remoteDesktop/DesktopPanel"));
const BrowserPanel = lazy(() => import("@/features/browser/BrowserPanel"));
const windowsDesktop = isDesktop && desktopRuntime().platform === "win32";
const noAgents: Agent[] = [];
const emptyStringSet: ReadonlySet<string> = new Set();
const emptyDraftActivity: ReadonlyMap<string, number> = new Map();
const noAutoClearPlan = {
  warningsByHost: new Map<HostId, Map<string, AutoClearEvaluation>>() as ReadonlyMap<
    HostId,
    ReadonlyMap<string, AutoClearEvaluation>
  >,
  due: [] as Array<{ hostId: HostId; conversation: Conversation }>,
};
const noProjects: Project[] = [];
const noProviders: ProviderInfo[] = [];
const noTopicIds: string[] = [];
const noChats: Overview["chats"] = [];
const noRequests: Overview["requests"] = [];
const noChatTabIds = new Set<string>();
const emptyReadCursors: Record<string, number> = {};
const motionEase = [0.22, 1, 0.36, 1] as const;
const defaultMotionTransition = { duration: 0.24, ease: motionEase };
const reducedMotionTransition = { duration: 0, ease: motionEase };

type ChatProps = ComponentProps<typeof Chat>;
type ChatHubPatch = Parameters<NonNullable<ChatProps["onHubChange"]>>[0];
type TopicPanelProps = ComponentProps<typeof TopicConversation>;

// Memoized adapter so hub ("chats") tabs pass stable host-scoped callbacks without churning Chat renders.
const HubChatPanel = memo(function HubChatPanel({
  hostId,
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
  onForwardHost,
  onOpenFileHost,
  onOpenComparisonTopicHost,
  onOpenRunHost,
  onOpenAgentHost,
  onOpenAutomationHost,
  onLocateTaskHost,
  onReadHost,
  onSelectTopicHost,
  onOpenTopicToolHost,
  onOpenTopicHost,
  onPinTopicHost,
  onOpenChatHost,
  onClearTopicHost,
  onRestoreTopicHost,
  onOpenAutomation,
  onLocateTask,
  ...chatProps
}: Omit<
  ChatProps,
  | "onHubChange"
  | "onDetachChat"
  | "onPrefetchChat"
  | "onNewChat"
  | "onSearchMessages"
  | "onDraftSent"
  | "onForward"
  | "onOpenFile"
  | "onOpenComparisonTopic"
  | "onOpenRun"
  | "onOpenAgent"
  | "onOpenAutomation"
  | "onLocateTask"
  | "onRead"
  | "onSelectTopic"
  | "onOpenTopicTool"
  | "onOpenTopic"
  | "onPinTopic"
  | "onOpenChat"
  | "onClearTopic"
  | "onRestoreTopic"
> & {
  hostId: HostId;
  isHub: boolean;
  tabId: string;
  readCursors: Record<string, number>;
  ownerAgentId: string;
  pane: Pane;
  canSplit: boolean;
  onUpdateHub: (agentKey: string, patch: ChatHubPatch) => void;
  onDetach: (
    agentKey: string,
    tabId: string,
    chatId: string,
    title: string,
  ) => void;
  onCreateChat: (agentKey: string, pane: Pane) => void;
  onDraftCreated: (agentKey: string, createdId: string, active: boolean) => void;
  onSearchHistoryMessages: (
    agentKey: string,
    trigger: HTMLElement | null,
  ) => void;
  onPrefetchHistoryChat: (hostId: HostId, chatId: string) => void;
  onForwardHost: (hostId: HostId, message: MessageQuote) => void;
  onOpenFileHost: (
    hostId: HostId,
    file: FileSelection & { source?: SkillFileSource | HostFileSource },
    source: AgentFileSource,
    pane?: Pane,
  ) => void;
  onOpenComparisonTopicHost: (hostId: HostId, session: Session) => void;
  onOpenRunHost: (
    hostId: HostId,
    run: RunLocation & { agentId: string },
    title: string,
    options?: { sideBySide?: boolean; sourceSessionId?: string },
  ) => void;
  onOpenAgentHost: (hostId: HostId, agentId: string) => void;
  onOpenAutomationHost?: (id: string, hostId: HostId) => void;
  onLocateTaskHost?: (id: string, hostId: HostId) => void;
  onOpenAutomation?: (id: string) => void;
  onLocateTask?: (id: string) => void;
  onReadHost: (hostId: HostId, sessionId: string, cursor: number) => void;
  onSelectTopicHost: ChatProps["onSelectTopic"];
  onOpenTopicToolHost: (
    agentKey: string,
    tabId: string,
    sessionId: string,
    kind: "files" | "diff" | "terminal",
  ) => void;
  onOpenTopicHost: (
    hostId: HostId,
    view: SessionView,
    quote?: MessageQuote,
  ) => void;
  onPinTopicHost: (hostId: HostId, id: string, pinned: boolean) => void;
  onOpenChatHost: (
    hostId: HostId,
    chatId: string,
    agentId: string,
    title: string,
  ) => void;
  onClearTopicHost: (
    hostId: HostId,
    sessionId: string,
    unreadSequence: number,
    title: string,
  ) => void;
  onRestoreTopicHost: (
    hostId: HostId,
    sessionId: string,
    title: string,
  ) => void;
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
  const handlePrefetchChat = useCallback(
    (cid: string) => onPrefetchHistoryChat(hostId, cid),
    [onPrefetchHistoryChat, hostId],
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
  const handleForward = useCallback(
    (message: MessageQuote) => onForwardHost(hostId, message),
    [onForwardHost, hostId],
  );
  const handleOpenFile = useCallback(
    (
      file: FileSelection & { source?: SkillFileSource | HostFileSource },
      source: AgentFileSource,
    ) => onOpenFileHost(hostId, file, source),
    [onOpenFileHost, hostId],
  );
  const handleOpenComparisonTopic = useCallback(
    (session: Session) => onOpenComparisonTopicHost(hostId, session),
    [onOpenComparisonTopicHost, hostId],
  );
  const handleOpenRun = useCallback(
    (
      run: RunLocation & { agentId: string },
      title: string,
      options?: { sideBySide?: boolean; sourceSessionId?: string },
    ) => onOpenRunHost(hostId, run, title, options),
    [onOpenRunHost, hostId],
  );
  const handleOpenAgent = useCallback(
    (id: string) => onOpenAgentHost(hostId, id),
    [onOpenAgentHost, hostId],
  );
  const handleOpenAutomation = useCallback(
    (id: string) => onOpenAutomationHost?.(id, hostId),
    [onOpenAutomationHost, hostId],
  );
  const handleLocateTask = useCallback(
    (id: string) => {
      if (onLocateTaskHost) onLocateTaskHost(id, hostId);
      else onLocateTask?.(id);
    },
    [onLocateTaskHost, onLocateTask, hostId],
  );
  const handleRead = useCallback(
    (sessionId: string, cursor: number) => onReadHost(hostId, sessionId, cursor),
    [onReadHost, hostId],
  );
  const handleSelectTopic = useCallback<ChatProps["onSelectTopic"]>(
    (_agentId, chatTabId, sessionId, focusInput) =>
      onSelectTopicHost(ownerAgentId, chatTabId, sessionId, focusInput),
    [onSelectTopicHost, ownerAgentId],
  );
  const handleOpenTopicTool = useCallback(
    (
      chatTabId: string,
      sessionId: string,
      kind: "files" | "diff" | "terminal",
    ) => onOpenTopicToolHost(ownerAgentId, chatTabId, sessionId, kind),
    [onOpenTopicToolHost, ownerAgentId],
  );
  const handleOpenTopic = useCallback(
    (view: SessionView, quote?: MessageQuote) =>
      onOpenTopicHost(hostId, view, quote),
    [onOpenTopicHost, hostId],
  );
  const handlePinTopic = useCallback(
    (id: string, pinned: boolean) => onPinTopicHost(hostId, id, pinned),
    [onPinTopicHost, hostId],
  );
  const handleOpenChat = useCallback(
    (cid: string, agentId: string, title: string) =>
      onOpenChatHost(hostId, cid, agentId, title),
    [onOpenChatHost, hostId],
  );
  const handleClearTopic = useCallback(
    (sessionId: string, unreadSequence: number, title: string) =>
      onClearTopicHost(hostId, sessionId, unreadSequence, title),
    [onClearTopicHost, hostId],
  );
  const handleRestoreTopic = useCallback(
    (sessionId: string, title: string) =>
      onRestoreTopicHost(hostId, sessionId, title),
    [onRestoreTopicHost, hostId],
  );
  return (
    <Chat
      {...chatProps}
      onHubChange={isHub ? handleHubChange : undefined}
      onDetachChat={isHub && canSplit ? handleDetachChat : undefined}
      onPrefetchChat={isHub ? handlePrefetchChat : undefined}
      onNewChat={isHub ? handleNewChat : undefined}
      onSearchMessages={isHub ? handleSearchMessages : undefined}
      onDraftSent={isHub ? handleDraftSent : undefined}
      onForward={handleForward}
      onOpenFile={handleOpenFile}
      onOpenComparisonTopic={handleOpenComparisonTopic}
      onOpenRun={handleOpenRun}
      onOpenAgent={handleOpenAgent}
      onOpenAutomation={
        onOpenAutomationHost ? handleOpenAutomation : onOpenAutomation
      }
      onLocateTask={handleLocateTask}
      onRead={handleRead}
      onSelectTopic={handleSelectTopic}
      onOpenTopicTool={handleOpenTopicTool}
      onOpenTopic={handleOpenTopic}
      onPinTopic={handlePinTopic}
      onOpenChat={handleOpenChat}
      onClearTopic={handleClearTopic}
      onRestoreTopic={handleRestoreTopic}
    />
  );
});

const HostTopicPanel = memo(function HostTopicPanel({
  hostId,
  onOpenFileHost,
  onOpenToolHost,
  onOpenRunHost,
  onOpenAgentHost,
  onOpenAutomationHost,
  onOpenAutomation,
  onOpenTopicHost,
  onReadHost,
  onForwardHost,
  onLocateHost,
  ...topicProps
}: Omit<
  TopicPanelProps,
  | "onOpenFile"
  | "onOpenTool"
  | "onOpenRun"
  | "onOpenAgent"
  | "onOpenAutomation"
  | "onOpenTopic"
  | "onRead"
  | "onForward"
  | "onLocate"
> & {
  hostId: HostId;
  onOpenFileHost: (
    hostId: HostId,
    file: FileSelection & { source?: SkillFileSource | HostFileSource },
    source: AgentFileSource,
    pane?: Pane,
  ) => void;
  onOpenToolHost: (
    hostId: HostId,
    kind: "files" | "diff" | "terminal",
    sessionId: string,
    agentId: string,
  ) => void;
  onOpenRunHost: (
    hostId: HostId,
    run: RunLocation & { agentId: string },
    title: string,
    options?: { sideBySide?: boolean; sourceSessionId?: string },
  ) => void;
  onOpenAgentHost: (hostId: HostId, agentId: string) => void;
  onOpenAutomationHost?: (id: string, hostId: HostId) => void;
  onOpenAutomation?: (id: string) => void;
  onOpenTopicHost: (
    hostId: HostId,
    view: SessionView,
    quote?: MessageQuote,
  ) => void;
  onReadHost: (hostId: HostId, sessionId: string, cursor: number) => void;
  onForwardHost: (hostId: HostId, message: MessageQuote) => void;
  onLocateHost: (hostId: HostId, session: Session) => void;
}) {
  const handleOpenFile = useCallback(
    (
      file: FileSelection & { source?: SkillFileSource | HostFileSource },
      source: AgentFileSource,
    ) => onOpenFileHost(hostId, file, source),
    [onOpenFileHost, hostId],
  );
  const handleOpenTool = useCallback(
    (
      kind: "files" | "diff" | "terminal",
      sessionId: string,
      agentId: string,
    ) => onOpenToolHost(hostId, kind, sessionId, agentId),
    [onOpenToolHost, hostId],
  );
  const handleOpenRun = useCallback(
    (
      run: RunLocation & { agentId: string },
      title: string,
      options?: { sideBySide?: boolean; sourceSessionId?: string },
    ) => onOpenRunHost(hostId, run, title, options),
    [onOpenRunHost, hostId],
  );
  const handleOpenAgent = useCallback(
    (id: string) => onOpenAgentHost(hostId, id),
    [onOpenAgentHost, hostId],
  );
  const handleOpenAutomation = useCallback(
    (id: string) => onOpenAutomationHost?.(id, hostId),
    [onOpenAutomationHost, hostId],
  );
  const handleOpenTopic = useCallback(
    (view: SessionView, quote?: MessageQuote) =>
      onOpenTopicHost(hostId, view, quote),
    [onOpenTopicHost, hostId],
  );
  const handleRead = useCallback(
    (sessionId: string, cursor: number) => onReadHost(hostId, sessionId, cursor),
    [onReadHost, hostId],
  );
  const handleForward = useCallback(
    (message: MessageQuote) => onForwardHost(hostId, message),
    [onForwardHost, hostId],
  );
  const handleLocate = useCallback(
    (session: Session) => onLocateHost(hostId, session),
    [onLocateHost, hostId],
  );
  return (
    <TopicConversation
      {...topicProps}
      onOpenFile={handleOpenFile}
      onOpenTool={handleOpenTool}
      onOpenRun={handleOpenRun}
      onOpenAgent={handleOpenAgent}
      onOpenAutomation={
        onOpenAutomationHost ? handleOpenAutomation : onOpenAutomation
      }
      onOpenTopic={handleOpenTopic}
      onRead={handleRead}
      onForward={handleForward}
      onLocate={handleLocate}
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
  workspaceKey,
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
  onSendTerminalContext,
  onCreateTerminal,
  onCloseTab,
}: {
  workspaceKey: string;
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
    agentKey: string,
    tabId: string,
    change: (layout: TerminalLayout) => TerminalLayout,
  ) => void;
  onOpenPreview: (url: string, agentKey: string, item: WorkspaceTab) => void;
  onSendTerminalContext: (
    context: TerminalChatContext,
    source?: string,
  ) => void;
  onCreateTerminal: (
    sessionId: string | undefined,
    agentKey: string,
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
      onUpdateLayout(workspaceKey, item.id, change),
    [onUpdateLayout, workspaceKey, item.id],
  );
  const handleOpenLocalPreview = useCallback(
    (url: string) => {
      if (active) onOpenPreview(url, workspaceKey, item);
    },
    [active, onOpenPreview, workspaceKey, item],
  );
  const handleSendToChat = useCallback(
    (context: TerminalChatContext, source?: string) => {
      if (active) onSendTerminalContext(context, source ?? item.sessionId);
    },
    [active, onSendTerminalContext, item.sessionId],
  );
  const handleNew = useCallback(
    () => onCreateTerminal(item.sessionId, workspaceKey, pane),
    [onCreateTerminal, item.sessionId, workspaceKey, pane],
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
          onSendToChat={handleSendToChat}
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
  const previewRef = useRef(preview);
  previewRef.current = preview;
  const value = useCallback(() => {
    if (previewRef.current) keepTab(tabId, owner);
  }, [keepTab, tabId, owner]);
  return (
    <KeepConversationOpen value={value}>{children}</KeepConversationOpen>
  );
});
const HostComposerProvider = memo(function HostComposerProvider({
  hostId,
  base,
  allInsertions,
  onQuote,
  onReply,
  onEdit,
  onFillText,
  onInserted,
  onOpenReference,
  onOpenFileReference,
  children,
}: {
  hostId: HostId;
  base: NonNullable<ContextType<typeof ComposerContext>>;
  allInsertions: ReadonlyMap<string, ComposerInsertion>;
  onQuote: (hostId: HostId, composer: string, quote: MessageQuote) => void;
  onReply: (hostId: HostId, composer: string, content: JSONContent[]) => void;
  onEdit: (hostId: HostId, composer: string, run: Run) => void;
  onFillText: (hostId: HostId, composer: string, text: string) => void;
  onInserted: (hostId: HostId, composer: string, id: string) => void;
  onOpenReference: (
    hostId: HostId,
    ref: Reference,
    scope: ReferenceScope,
  ) => Promise<void>;
  onOpenFileReference?: (
    hostId: HostId,
    ref: Reference,
    scope: ReferenceScope,
  ) => Promise<void>;
  children: ReactNode;
}) {
  const prefix = `${hostId}:`;
  const insertions = useMemo(() => {
    const scoped = new Map<string, ComposerInsertion>();
    for (const [key, value] of allInsertions) {
      if (key.startsWith(prefix)) {
        scoped.set(key.slice(prefix.length), value);
      }
    }
    return scoped;
  }, [allInsertions, prefix]);

  const value = useMemo<NonNullable<ContextType<typeof ComposerContext>>>(
    () => ({
      ...base,
      openReference: (ref, scope, targetHostId = hostId) =>
        onOpenReference(targetHostId, ref, scope),
      openFileReference: onOpenFileReference
        ? (ref, scope, targetHostId = hostId) =>
            onOpenFileReference(targetHostId, ref, scope)
        : undefined,
      quote: (composer, quote, targetHostId = hostId) =>
        onQuote(targetHostId, composer, quote),
      reply: (composer, content, targetHostId = hostId) =>
        onReply(targetHostId, composer, content),
      edit: (composer, run, targetHostId = hostId) =>
        onEdit(targetHostId, composer, run),
      fillText: (composer, text) => onFillText(hostId, composer, text),
      insertions,
      getInsertion: (targetHostId, composer) =>
        allInsertions.get(`${targetHostId}:${composer}`),
      inserted: (composer, id, targetHostId = hostId) =>
        onInserted(targetHostId, composer, id),
    }),
    [
      allInsertions,
      base,
      hostId,
      insertions,
      onOpenReference,
      onOpenFileReference,
      onQuote,
      onReply,
      onEdit,
      onFillText,
      onInserted,
    ],
  );
  return (
    <ComposerContext.Provider value={value}>{children}</ComposerContext.Provider>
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

type RetainedPanelSlotProps = {
  active: boolean;
  conversation: boolean;
  panelKey: string;
  owner: string;
  pane: Pane;
  retained: boolean;
  inTabStrip: boolean;
  tab: WorkspaceTab;
  hidden: boolean;
  keepMasterInbox: boolean;
  render: () => ReactNode;
};

// Skip reconciling already-inactive retained panels on unrelated switches so
// switching among retained tabs stays O(1) instead of O(N).
const RetainedPanelSlot = memo(
  function RetainedPanelSlot({ render }: RetainedPanelSlotProps) {
    return render();
  },
  (prev, next) =>
    prev.conversation === next.conversation &&
    !prev.active &&
    !next.active &&
    prev.panelKey === next.panelKey &&
    prev.owner === next.owner &&
    prev.pane === next.pane &&
    prev.retained === next.retained &&
    prev.inTabStrip === next.inTabStrip &&
    prev.tab === next.tab &&
    prev.hidden === next.hidden &&
    prev.keepMasterInbox === next.keepMasterInbox,
);

export type HubPrimaryPage =
  | "agents"
  | "tasks"
  | "automations"
  | "devices"
  | "settings"
  | "admin";

export type HubNavigateTarget = {
  hostId?: HostId;
  agentId?: string;
  chatId?: string;
  topicId?: string;
  runId?: string;
  requestId?: string;
  noteId?: string;
  openInbox?: boolean;
  closeInbox?: boolean;
  newChat?: boolean;
  openCreate?: boolean;
  createDraft?: CreateAgentDraftSeed;
  key: number;
};

export type HubWorkbenchHost = {
  // Optional status/control strip at top of sidebar (e.g. Standalone Blind Relay pill).
  deviceSelector?: ReactNode;
  page: HubPrimaryPage;
  onPageChange: (page: HubPrimaryPage) => void;
  onInboxChange?: (open: boolean) => void;
  renderNavigation: (navigation: NavigationSizing) => ReactNode;
  renderPage: (
    page: Exclude<HubPrimaryPage, "agents" | "tasks" | "automations">,
  ) => ReactNode;
  navigateTarget?: HubNavigateTarget;
  onNavigateHandled?: (key: number) => void;
};

export default function App({
  hub,
}: {
  hub?: HubWorkbenchHost;
} = {}) {
  const registry = useHostRegistry();
  const isHub = Boolean(hub);
  const shellHost = registry.localHost ?? registry.defaultHost;
  useUnsavedFileWarning();
  const { t, i18n } = useTranslation();
  const { preferences, updatePreferences } = usePreferences();
  const recentState = useRecentState(registry);
  const allDraftKeys = useAllComposerDraftKeys();
  const allDraftActivity = useAllComposerDraftActivity();

  const shellOverviewQuery = useQuery({
    queryKey: ["overview"],
    queryFn: fetchLocalOverview,
    staleTime: Infinity,
    select: selectWorkbenchOverview,
  });

  const anyOverviewReady = useMemo(
    () =>
      registry.hosts.some((host) => {
        const entry = registry.overviews.get(host.id);
        return Boolean(entry?.isSuccess || entry?.data);
      }),
    [registry.hosts, registry.overviews],
  );

  const sessionWatchesByHost = useAllSessionWatchesByHost(
    registry,
    anyOverviewReady,
  );
  const watchedSessionIdsByHost = useMemo(() => {
    const map = new Map<HostId, ReadonlySet<string>>();
    for (const [hostId, bySession] of sessionWatchesByHost) {
      const set = new Set<string>();
      for (const [sessionId, summary] of bySession) {
        if (summary.hasActive) set.add(sessionId);
      }
      if (set.size > 0) map.set(hostId, set);
    }
    return map;
  }, [sessionWatchesByHost]);

  const draftKeysByHost = useMemo(() => {
    const map = new Map<HostId, ReadonlySet<string>>();
    for (const host of registry.hosts) {
      map.set(host.id, scopeDraftKeys(allDraftKeys, host.draftPrefix));
    }
    return map;
  }, [registry.hosts, allDraftKeys]);

  const draftActivityByHost = useMemo(() => {
    const map = new Map<HostId, ReadonlyMap<string, number>>();
    for (const host of registry.hosts) {
      map.set(host.id, scopeDraftActivity(allDraftActivity, host.draftPrefix));
    }
    return map;
  }, [registry.hosts, allDraftActivity]);

  const overviewsByHost = useMemo(() => {
    const map = new Map<HostId, WorkbenchOverview>();
    for (const host of registry.hosts) {
      const wb = registry.overviews.get(host.id)?.data;
      if (wb) map.set(host.id, wb);
    }
    return map;
  }, [registry.hosts, registry.overviews]);

  const activitiesByHost = useMemo(() => {
    const map = new Map<HostId, WorkbenchOverview>();
    for (const host of registry.hosts) {
      const wb = overviewsByHost.get(host.id);
      if (!wb) continue;
      map.set(
        host.id,
        selectAgentActivity(
          wb,
          recentState.forHost(host.id).pinnedIds,
          draftKeysByHost.get(host.id) ?? emptyStringSet,
          watchedSessionIdsByHost.get(host.id),
        ),
      );
    }
    return map;
  }, [
    registry.hosts,
    overviewsByHost,
    recentState.byHost,
    draftKeysByHost,
    watchedSessionIdsByHost,
  ]);

  // Prune stale question drafts across all connected hosts.
  const allPendingRequests = useMemo(() => {
    const list: Overview["requests"] = [];
    for (const wb of overviewsByHost.values()) {
      for (const req of wb.requests) list.push(req);
    }
    return list;
  }, [overviewsByHost]);
  useEffect(() => {
    if (anyOverviewReady) pruneQuestionDrafts(allPendingRequests);
  }, [anyOverviewReady, allPendingRequests]);

  const shellOverviewData =
    overviewsByHost.get(shellHost.id) ?? shellOverviewQuery.data;
  const hasLocalConnection =
    shellOverviewData?.hasProviders ??
    (shellOverviewData?.agents?.length ?? 0) > 0;
  const showPermissionSetup = Boolean(
    shellOverviewData?.permissionSettings?.needsSetup && hasLocalConnection,
  );
  const awaitingInitialSetup =
    !isHub && (shellOverviewQuery.isPending || showPermissionSetup);
  const providers = useProviders(!awaitingInitialSetup);
  const pluginsQueryResult = useQuery({
    ...pluginsQuery,
    enabled: !isHub,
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
  const [pluginViewBadges, setPluginViewBadges] = useState<
    Map<string, PluginViewBadge>
  >(() => new Map());
  const [pluginTabTitles, setPluginTabTitles] = useState<Map<string, string>>(
    () => new Map(),
  );
  const primaryPluginViewKeySet = useMemo(
    () => new Set(pluginViews.primary.map((item) => item.key)),
    [pluginViews.primary],
  );
  useEffect(() => {
    setPluginViewBadges((previous) =>
      prunePluginViewBadges(previous, primaryPluginViewKeySet),
    );
  }, [primaryPluginViewKeySet]);
  const updatePluginViewBadge = useCallback(
    (key: string, badge: PluginViewBadge | null) => {
      setPluginViewBadges((previous) =>
        applyPluginViewBadgeUpdate(previous, key, badge),
      );
    },
    [],
  );
  const reloadPluginView = useCallback((pluginId: string, viewId: string) => {
    const key = pluginViewKey(pluginId, viewId);
    setPluginViewBadges((previous) =>
      applyPluginViewBadgeUpdate(previous, key, null),
    );
    setPluginViewReloadKeys((previous) => {
      const next = new Map(previous);
      next.set(key, (next.get(key) ?? 0) + 1);
      return next;
    });
  }, []);
  const availableConnections = providers.data?.filter((p) => p.available);
  const needsConnection = providers.isSuccess && !availableConnections?.length;
  const effectiveNodes = registry.nodeDirectory;
  const agentHostScope = useHostScope(
    isHub ? "lever:hub:scope:agents" : "lever:scope:agents",
    registry.hosts,
  );
  const agentOrder = useAgentOrder(
    registry,
    activitiesByHost,
    draftActivityByHost,
  );
  const nodeRoutes = useMemo(
    () =>
      new Map(
        registry.remoteHosts.map((host) => [host.id, host.route ?? ""]),
      ),
    [registry.remoteHosts],
  );
  const adminNodes = useMemo(
    () =>
      registry.remoteHosts
        .map((host) => host.node)
        .filter((node): node is NodeDescriptor => Boolean(node && canManage(node))),
    [registry.remoteHosts],
  );
  const [sshConnectOpen, setSshConnectOpen] = useState(false);
  // An inbox opened before the host overview arrives has no workspace yet.
  const [inbox, setInbox] = useState<{ owner?: string }>();
  const standaloneInbox = !!inbox && !inbox.owner;
  // Retain the Master Agent's AttentionInbox wrapper across switches to other
  // agents so Master's inbox chrome and continuous HubChatPanel never unmount
  // and cold-remount on every visit. Cleared only on explicit dismiss.
  const retainedInboxOwnerRef = useRef<string | undefined>(undefined);
  if (inbox?.owner) {
    retainedInboxOwnerRef.current = inbox.owner;
  }
  const closeAttentionInbox = useCallback(() => setInbox(undefined), []);
  const dismissAttentionInbox = useCallback(() => {
    retainedInboxOwnerRef.current = undefined;
    setInbox(undefined);
  }, []);
  const [attentionFocus, setAttentionFocus] = useState<{
    hostId?: HostId;
    itemId?: string;
    requestId?: string;
    scriptDecisionId?: string;
    automationId?: string;
    taskId?: string;
    prAlertId?: string;
    agentId?: string;
    domain?: AttentionDomain;
    nonce: number;
  }>({ nonce: 0 });
  const [resolvedAttention, setResolvedAttention] = useState<
    ResolvedAttentionEntry[]
  >([]);
  const [locallySnoozedRuns, setLocallySnoozedRuns] = useState<
    Record<string, number>
  >(() => {
    try {
      const raw = localStorage.getItem("lever:inbox:snoozedRuns");
      if (!raw) return {};
      const parsed = JSON.parse(raw) as Record<string, unknown>;
      const now = Date.now();
      const clean: Record<string, number> = {};
      for (const [key, val] of Object.entries(parsed)) {
        if (typeof val === "number" && Number.isFinite(val) && val > now) {
          clean[key] = val;
        }
      }
      return clean;
    } catch {
      return {};
    }
  });
  const snoozeLocalPendingItem = useCallback(
    (itemId: string, untilMs: number) => {
      setLocallySnoozedRuns((prev) => {
        const next = { ...prev, [itemId]: untilMs };
        try {
          localStorage.setItem("lever:inbox:snoozedRuns", JSON.stringify(next));
        } catch {
          // ignore storage quota errors
        }
        return next;
      });
    },
    [],
  );
  const unsnoozeLocalPendingItem = useCallback((itemId: string) => {
    setLocallySnoozedRuns((prev) => {
      if (!(itemId in prev)) return prev;
      const next = { ...prev };
      delete next[itemId];
      try {
        localStorage.setItem("lever:inbox:snoozedRuns", JSON.stringify(next));
      } catch {
        // ignore storage quota errors
      }
      return next;
    });
  }, []);
  const pendingScriptDecisionsByHost = useAllPendingScriptDecisions(
    registry,
    anyOverviewReady,
  );
  const unifiedPendingStore = useUnifiedPendingStore(registry.hosts);
  const taskRemindersQuery = useTaskReminderSettings(anyOverviewReady);
  const hostAutoClearMinutes: SidebarAutoClearMinutes =
    taskRemindersQuery.data?.sidebarAutoClearMinutes &&
    isSidebarAutoClearMinutes(taskRemindersQuery.data.sidebarAutoClearMinutes)
      ? taskRemindersQuery.data.sidebarAutoClearMinutes
      : null;
  const hostAutoClearNoticeMinutes: SidebarAutoClearNoticeMinutes =
    taskRemindersQuery.data?.sidebarAutoClearNoticeMinutes === 0
      ? null
      : isSidebarAutoClearNoticeMinutes(
            taskRemindersQuery.data?.sidebarAutoClearNoticeMinutes,
          )
        ? taskRemindersQuery.data.sidebarAutoClearNoticeMinutes
        : 1440;
  const cardDoneClearMode = taskRemindersQuery.data?.cardDoneClearMode || "off";
  const recoveryAutoConverge =
    taskRemindersQuery.data?.recoveryAutoConverge ?? true;
  const [cardResolvedAtByHost, setCardResolvedAtByHost] = useState<
    Map<HostId, Record<string, number>>
  >(() => new Map());
  const postCardResolveRef = useRef<
    (entry: ResolvedAttentionEntry) => void
  >(() => undefined);
  const recordResolvedAttention = useCallback(
    (entry: ResolvedAttentionEntry) => {
      setResolvedAttention((prev) => [entry, ...prev].slice(0, 50));
      postCardResolveRef.current(entry);
    },
    [],
  );
  const agentStorageKey = isHub ? "lever:hub:agent" : "lever:agent";
  const workspaceStorageKey = isHub ? "lever:hub:workspaces" : "lever:workspaces";
  const [selected, setSelected] = useState(() => {
    if (hub?.navigateTarget?.agentId) {
      return agentAddressKey(
        hub.navigateTarget.hostId ?? registry.defaultHost.id,
        hub.navigateTarget.agentId,
      );
    }
    return localStorage.getItem(agentStorageKey) || "";
  });
  const selectedAddr = useMemo(
    () =>
      selected && selected !== sharedWorkspaceId
        ? parseAgentAddress(selected)
        : null,
    [selected],
  );
  const selectedHostExact = selectedAddr
    ? registry.getHost(selectedAddr.hostId)
    : undefined;
  const selectedHost = selectedHostExact ?? registry.defaultHost;
  const selectedHostId = selectedHost.id;
  const selectedOverview = selectedHostExact
    ? overviewsByHost.get(selectedHostExact.id)
    : selectedAddr
      ? undefined
      : overviewsByHost.get(selectedHostId);
  const selectedActivity = selectedHostExact
    ? activitiesByHost.get(selectedHostExact.id)
    : selectedAddr
      ? undefined
      : activitiesByHost.get(selectedHostId);
  const selectedAllowedTools = selectedHost.capabilities.allowedTools;
  const selectedRecent = recentState.forHost(selectedHostId);

  const [create, setCreate] = useState<{
    nodeId?: string;
    defaultAgent?: Agent;
    source?: Agent;
    sourceHostId?: HostId;
  }>();
  const createDraftRef = useRef<CreateAgentDraftSeed | undefined>(undefined);
  const [localPage, setLocalPage] = useState<PrimaryPage>("agents");
  const page: PrimaryPage = hub
    ? hub.page === "agents"
      ? "agents"
      : hub.page === "tasks"
        ? "tasks"
        : hub.page === "automations"
          ? "automations"
          : hub.page === "settings"
            ? "settings"
            : ("plugin:hub:devices" as PrimaryPage)
    : localPage;
  const setPage = useCallback(
    (next: PrimaryPage) => {
      if (hub) {
        if (
          next === "agents" ||
          next === "tasks" ||
          next === "automations" ||
          next === "settings"
        ) {
          hub.onPageChange(next);
        }
        return;
      }
      setLocalPage(next);
    },
    [hub],
  );
  const resumeAgents = () => setPage("agents");
  const activePrimaryPlugin = useMemo(
    () => (isHub ? null : parsePluginPrimaryPage(page)),
    [isHub, page],
  );
  useEffect(() => {
    if (
      activePrimaryPlugin &&
      pluginsQueryResult.isSuccess &&
      !pluginViews.byKey.has(activePrimaryPlugin.key)
    ) {
      setPage("agents");
    }
  }, [activePrimaryPlugin, pluginsQueryResult.isSuccess, pluginViews.byKey, setPage]);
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
  const [usageStatsTarget, setUsageStatsTarget] = useState(0);
  const [remoteDevicesTarget, setRemoteDevicesTarget] = useState(0);
  const [accountSettingsTarget, setAccountSettingsTarget] = useState(0);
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
    setProviderTarget(undefined);
    setUsageStatsTarget((count) => count + 1);
    setPage("settings");
  }, [setPage]);
  const openRemoteDevicesSettings = useCallback(() => {
    setProviderTarget(undefined);
    setRemoteDevicesTarget((count) => count + 1);
    setPage("settings");
  }, [setPage]);
  const handleOpenRemoteDevices = useCallback(() => {
    if (hub) hub.onPageChange("devices");
    else openRemoteDevicesSettings();
  }, [hub, openRemoteDevicesSettings]);
  const [masterTabActionsSlot, setMasterTabActionsSlot] =
    useState<HTMLDivElement | null>(null);
  const attachMasterTabActionsSlot = useCallback(
    (el: HTMLDivElement | null) => {
      setMasterTabActionsSlot((prev) => {
        if (el) return el;
        return prev?.isConnected ? prev : null;
      });
    },
    [],
  );
  const openAccountSettings = useCallback(() => {
    setProviderTarget(undefined);
    setAccountSettingsTarget((count) => count + 1);
    setPage("settings");
  }, [setPage]);
  const openShortcutSettings = useCallback(() => {
    setProviderTarget(undefined);
    setShortcutsTarget((count) => count + 1);
    setPage("settings");
  }, [setPage]);
  const desktopUpdates = useDesktopUpdates({
    onOpenUpdates: openUpdatesSettings,
    viewingUpdates: page === "settings",
  });
  const deviceEndorsement = useDeviceEndorsement({ enabled: !isHub });
  const [selectedAutomation, setSelectedAutomation] =
    useState<AutomationSelection>();
  const [tasksOpened, setTasksOpened] = useState(
    () => hub?.page === "tasks",
  );
  const [taskAlert, setTaskAlert] = useState(false);
  const [revealTask, setRevealTask] = useState<TaskDestination>();
  const onTaskLocated = useCallback(() => setRevealTask(undefined), []);
  const [forward, setForward] = useState<{
    hostId: HostId;
    message: MessageQuote;
  }>();
  const [workspaceSearch, setWorkspaceSearch] = useState<{
    key: number;
    type: SearchType;
    scope?: SearchScope;
    initialQuery?: string;
    initialSubViewId?: string;
    fileSource?: AgentFileSource;
    fileHostId?: HostId;
    returnFocus: HTMLElement | null;
  }>();
  const [recentCommandIds, setRecentCommandIds] = useState<string[]>(() =>
    readRecentCommands(),
  );
  const paletteAutomations = useQuery({
    ...automationsQuery,
    enabled: !isHub && Boolean(workspaceSearch),
    retry: false,
  });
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
  const messagePositionsByHostRef = useRef<Map<HostId, MessagePositions>>(
    new Map(),
  );
  const getMessagePositions = useCallback((hostId: HostId): MessagePositions => {
    let map = messagePositionsByHostRef.current.get(hostId);
    if (!map) {
      const storageKey =
        hostId === LOCAL_HOST_ID
          ? "lever:reading-positions"
          : `lever:node:${hostId}:reading-positions`;
      map = createPersistentMessagePositions(storageKey);
      messagePositionsByHostRef.current.set(hostId, map);
    }
    return map;
  }, []);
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
  useGlobalAnalyticsSignals(page, !isHub);
  const localOpenSessionIdsRef = useRef<ReadonlySet<string> | undefined>(
    undefined,
  );
  const readState = useConversationReadState(
    registry,
    recentState.touchConversations,
    () => localOpenSessionIdsRef.current,
  );
  const {
    focused,
    markRead,
    markConversationsRead,
    markConversationsUnread,
  } = readState;
  const readCursors = readState.getCursors(selectedHostId);
  const unifiedPending = useMemo(
    () =>
      selectUnifiedAttentionItems({
        hosts: registry.hosts.map((host) => {
          const domainData = unifiedPendingStore.dataByHost.get(host.id);
          const hostRecent = recentState.forHost(host.id);
          return {
            hostId: host.id,
            overview: overviewsByHost.get(host.id),
            node: host.isRemote ? host.node : undefined,
            route: host.isRemote ? host.route : undefined,
            reconnecting: host.isRemote ? host.reconnecting : undefined,
            nodeDiagnostics: host.isRemote ? host.diagnostics : undefined,
            isRemote: host.isRemote,
            scriptDecisions: pendingScriptDecisionsByHost.get(host.id),
            prAlerts: domainData?.prAlerts,
            automations: domainData?.automations,
            automationRuns: domainData?.automationRuns,
            issues: domainData?.issues,
            readCursors: readState.cursorsByHost.get(host.id),
            clearedCursors: hostRecent.cleared,
            pinnedSessionIds: hostRecent.pinnedIds,
          };
        }),
        locallySnoozedUntil: locallySnoozedRuns,
        recoveryAutoConverge,
        fallbackTopicTitle: t("chat.topic"),
        cliSourceFallback: t("script.cliRequest"),
      }),
    [
      registry.hosts,
      overviewsByHost,
      pendingScriptDecisionsByHost,
      unifiedPendingStore.dataByHost,
      readState.cursorsByHost,
      recentState,
      locallySnoozedRuns,
      recoveryAutoConverge,
      t,
    ],
  );
  useEffect(() => {
    if (!isDesktop || isHub || !anyOverviewReady) return;
    const timer = window.setTimeout(() => {
      const snapshot = buildTrayAttentionSnapshot({
        unified: unifiedPending,
        hosts: registry.hosts.map((host) => ({
          hostId: host.id,
          hostName: host.isRemote
            ? host.node?.name || host.id
            : t("tray.thisMachine", { defaultValue: "本机" }),
          isRemote: host.isRemote,
          online: !host.isRemote || Boolean(host.node?.online),
          overview: overviewsByHost.get(host.id),
        })),
        fallbackTitle: t("chat.topic"),
      });
      void Tray.publishSnapshot(snapshot).catch(() => {});
    }, 150);
    return () => window.clearTimeout(timer);
  }, [
    isHub,
    anyOverviewReady,
    unifiedPending,
    registry.hosts,
    overviewsByHost,
    t,
  ]);
  const attentionItems = unifiedPending.pending;
  const protectedAttentionSessionsByHost = useMemo(() => {
    const map = new Map<HostId, Set<string>>();
    for (const item of unifiedPending.pending) {
      if (!item.sessionId || !isProtectedAttentionSessionItem(item)) continue;
      let set = map.get(item.hostId);
      if (!set) {
        set = new Set();
        map.set(item.hostId, set);
      }
      set.add(item.sessionId);
    }
    return map;
  }, [unifiedPending.pending]);
  const secretaryMatch = useMemo(
    () =>
      findSecretaryAgent(
        registry.hosts.map((host) => ({
          hostId: host.id,
          overview: overviewsByHost.get(host.id),
          node: host.isRemote ? host.node : undefined,
          isRemote: host.isRemote,
        })),
      ),
    [registry.hosts, overviewsByHost],
  );
  const secretaryEntry = useMemo(
    () =>
      secretaryMatch
        ? {
            hostId: secretaryMatch.hostId,
            agent: secretaryMatch.agent,
            key: agentAddressKey(
              secretaryMatch.hostId,
              secretaryMatch.agent.id,
            ),
            domainCounts: unifiedPending.domainCounts,
          }
        : undefined,
    [secretaryMatch, unifiedPending.domainCounts],
  );
  const originPositionsRef = useRef<MessagePositions>(new Map());
  const seenTaskReminders = useRef(new Set<string>());
  const seenScriptNotifications = useRef(new Set<string>());
  const scriptNoticeToastsRef = useRef(
    new Map<
      string,
      {
        toastId: string;
        hostId: HostId;
        runId?: string;
        sessionId?: string;
        noticeId: string;
        hasActions: boolean;
        isError: boolean;
      }
    >(),
  );
  const dismissScriptNoticeToast = useCallback((toastId: string) => {
    scriptNoticeToastsRef.current.delete(toastId);
    toast.dismiss(toastId);
    if (hasDesktopNotifications) {
      void Notifications.dismiss(toastId).catch(() => undefined);
    }
  }, []);
  const notifyTaskReminder = useEffectEvent(
    (host: HostRuntime, notice: TaskReminderNotice) => {
      const seenKey = `${host.id}:${notice.id}`;
      if (seenTaskReminders.current.has(seenKey)) return;
      seenTaskReminders.current.add(seenKey);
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
          {
            kind: "task",
            taskId: notice.taskId,
            nodeId: host.isRemote ? host.id : undefined,
          },
          heading,
          title,
        ).catch((error: unknown) => console.warn("Task notification", error));
      }
      toast(heading, {
        id: `task-reminder:${host.id}:${notice.id}`,
        description: title,
        duration: 12_000,
        action: {
          label: t("tasks.reminder.viewTask"),
          onClick: () => showTasks(notice.taskId, "card", host.id),
        },
        cancel: {
          label: t("tasks.reminder.snooze15m"),
          onClick: () => {
            void host
              .api(
                `/tasks/issues/${notice.taskId}/remind-snooze`,
                { minutes: 15 },
                "POST",
              )
              .then(() => {
                void host.client.invalidateQueries({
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
    },
  );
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
  const notifyAgentActivity = useEffectEvent(
    (host: HostRuntime, notice: AgentNotice) => {
      const agentName = host.client
        .getQueryData<Overview>(["overview"])
        ?.agents.find((item) => item.id === notice.agentId)?.name;
      const deviceLabel = host.isRemote ? host.node?.name : undefined;
      const title = t(`agents.notification.${notice.kind}`);
      const detailParts = [
        agentName,
        deviceLabel,
        notice.target.topicId &&
        notice.sessionTitle &&
        notice.sessionTitle !== agentName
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
        const toastId = `agent-notice:${host.id}:${notice.id}`;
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
          onAutoClose: () =>
            forgetAgentToast(toastId, convKey, notice.requestId),
        };
        if (notice.kind === "failed") {
          toast.error(title, options);
        } else if (
          isAttentionNoticeKind(notice.kind) ||
          notice.kind === "unknown"
        ) {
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
              canControl: host.capabilities.canControl,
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
    },
  );
  useEffect(() => {
    if (!isDesktop) return;
    void Tray.setDesktopNotifications(preferences.desktopNotifications).catch(
      () => undefined,
    );
  }, [preferences.desktopNotifications]);

  const dismissRequestNotice = useEffectEvent((requestId: string) => {
    const toastId = requestNoticeToastsRef.current.get(requestId);
    if (toastId !== undefined) {
      toast.dismiss(toastId);
      requestNoticeToastsRef.current.delete(requestId);
    }
    if (hasDesktopNotifications) {
      void Notifications.dismiss(requestId).catch(() => undefined);
    }
  });
  const notificationTrackersRef = useRef(
    new Map<HostId, AgentNotificationTracker>(),
  );

  const getNotificationTracker = useCallback((host: HostRuntime) => {
    let tracker = notificationTrackersRef.current.get(host.id);
    if (!tracker) {
      tracker = createAgentNotificationTracker({
        deliver: (notice) => notifyAgentActivity(host, notice),
        onDismissRequest: (requestId) => dismissRequestNotice(requestId),
        defaultNodeId: host.isRemote ? host.id : undefined,
      });
      notificationTrackersRef.current.set(host.id, tracker);
    }
    return tracker;
  }, []);

  // Reconcile overview snapshots per host so background chats (subscribed only
  // to `:overview`, not `:chat:<chatId>`) deliver pending request notifications
  // and dismiss resolved request notifications across devices.
  useEffect(() => {
    const activeIds = new Set(registry.hosts.map((h) => h.id));
    for (const hostId of [...notificationTrackersRef.current.keys()]) {
      if (!activeIds.has(hostId)) {
        notificationTrackersRef.current.delete(hostId);
      }
    }
    for (const host of registry.hosts) {
      if (!registry.overviews.get(host.id)?.data) continue;
      const fullOverview = host.client.getQueryData<Overview>(["overview"]);
      if (fullOverview) {
        getNotificationTracker(host).observeOverview(fullOverview);
      }
    }
  }, [registry.hosts, registry.overviews, getNotificationTracker]);

  // Subscribe to realtime events across ALL hosts simultaneously so background
  // completions, approvals, and script notifications work seamlessly everywhere.
  useEffect(() => {
    const unsubs = registry.hosts.map((host) => {
      const tracker = getNotificationTracker(host);
      return host.observeEvents((event) => {
        tracker.observeEvent(event);
        if (event.type === "script-decision") {
          void host.client.invalidateQueries({
            queryKey: ["script-decisions"],
          });
        }
        if (event.type === "pr-alert") {
          void host.client.invalidateQueries({
            queryKey: ["pr-alerts"],
          });
          if (event.sessionId) {
            void host.client.invalidateQueries({
              queryKey: ["session-pr", event.sessionId],
            });
          }
        }
        if (event.type === "session-pr") {
          if (event.sessionId) {
            void host.client.invalidateQueries({
              queryKey: ["session-pr", event.sessionId],
            });
          } else {
            void host.client.invalidateQueries({
              queryKey: ["session-pr"],
            });
          }
          void host.client.invalidateQueries({
            queryKey: ["pr-alerts"],
          });
        }
        if (event.type === "task-reminder" && event.taskReminder) {
          notifyTaskReminder(host, event.taskReminder);
        }
        if (event.type === "run" && event.run?.notifications?.length) {
          for (const entry of [...scriptNoticeToastsRef.current.values()]) {
            if (entry.hostId !== host.id || entry.runId !== event.run.id) {
              continue;
            }
            const updated = event.run.notifications.find(
              (item) => item.id === entry.noticeId,
            );
            if (updated?.acted) {
              dismissScriptNoticeToast(entry.toastId);
            }
          }
        }
        if (event.type === "conversation-read" && event.sessionId) {
          const readSeq = event.readSequence ?? 0;
          const conv = host.client
            .getQueryData<Overview>(["overview"])
            ?.conversations.find(
              (item) =>
                item.id === event.sessionId &&
                (!event.nodeId || event.nodeId === item.nodeId),
            );
          if (conv && conv.unreadSequence > 0 && readSeq >= conv.unreadSequence) {
            for (const entry of [...scriptNoticeToastsRef.current.values()]) {
              if (
                entry.hostId === host.id &&
                entry.sessionId === event.sessionId &&
                !entry.hasActions &&
                !entry.isError
              ) {
                dismissScriptNoticeToast(entry.toastId);
              }
            }
          }
        }
        if (event.type === "script-notification" && event.scriptNotification) {
          const notice = event.scriptNotification;
          const seenKey = `${host.id}:${notice.id}`;
          if (seenScriptNotifications.current.has(seenKey)) return;
          if (seenScriptNotifications.current.size >= 256) {
            const oldest = seenScriptNotifications.current.values().next().value;
            if (oldest !== undefined)
              seenScriptNotifications.current.delete(oldest);
          }
          seenScriptNotifications.current.add(seenKey);
          const overviewData = host.client.getQueryData<Overview>(["overview"]);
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
          const sessionId = event.sessionId || matchedConv?.id || undefined;
          const runId = event.runId || undefined;
          const target: NotificationTarget = {
            kind: "chat",
            chatId: event.chatId || "",
            topicId,
            runId,
            nodeId: host.isRemote ? host.id : undefined,
          };
          const agentId =
            matchedConv?.agentId ??
            event.agentId ??
            overviewData?.chats.find((chat) => chat.id === target.chatId)
              ?.agentId;
          const agentName = agentId
            ? overviewData?.agents.find((item) => item.id === agentId)?.name
            : undefined;
          const deviceLabel = host.isRemote ? host.node?.name : undefined;
          const sessionTitle =
            matchedConv?.kind === "topic" ? matchedConv.title : undefined;
          const sourceLabel = resolveScriptNotificationSourceLabel({
            agentName,
            deviceLabel,
            sessionTitle,
            title: notice.title,
          });
          const canOpen = Boolean(
            target.chatId && !isNoticeVisibleRef.current(target),
          );
          const canInteract = Boolean(
            runId &&
              host.capabilities.online &&
              !host.capabilities.draining &&
              host.capabilities.canControl,
          );
          const canMarkRead = Boolean(
            (canOpen || notice.severity === "error") &&
              (canInteract || (sessionId && host.capabilities.online)),
          );
          const toastId = `script-notify:${host.id}:${notice.id}`;
          const richBody =
            isRichNotificationBody(notice.body) || Boolean(notice.payload);

          const invalidateNoticeQueries = () => {
            if (sessionId) {
              void host.client.invalidateQueries({
                queryKey: ["attention-decision-context", sessionId],
              });
              void host.client.invalidateQueries({
                queryKey: ["session", sessionId],
              });
            }
            if (target.chatId) {
              void host.client.invalidateQueries({
                queryKey: ["chat", target.chatId],
              });
            }
            void host.client.invalidateQueries({ queryKey: ["overview"] });
            void host.client.invalidateQueries({
              queryKey: ["automation-runs"],
            });
            void host.client.invalidateQueries({ queryKey: ["issues"] });
          };

          const markSessionReadFallback = () => {
            if (!sessionId) return;
            const liveConv = host.client
              .getQueryData<Overview>(["overview"])
              ?.conversations.find((item) => item.id === sessionId);
            const seq = Math.max(
              liveConv?.unreadSequence ?? 0,
              liveConv?.manualUnreadSequence ?? 0,
              1,
            );
            markRead(host.id, sessionId, seq);
          };

          const handleToastHydrate =
            runId &&
            host.capabilities.online &&
            shouldHydrateToastNotice(notice, runId)
              ? async (): Promise<ScriptNotification | null> => {
                  const fullRun = await host.api<Run>(
                    `/runs/${encodeURIComponent(runId)}?toolOutput=lazy`,
                  );
                  return (
                    fullRun.notifications?.find(
                      (item) => item.id === notice.id,
                    ) ?? null
                  );
                }
              : undefined;

          const handleToastAction = canInteract
            ? async (
                resolvedNotice: ScriptNotification,
                action: NotificationAction,
              ) => {
                if (!runId) return;
                const actItem = buildNotificationActItem({
                  notice: resolvedNotice,
                  actionId: action.id,
                });
                try {
                  const result = await host.api<NotificationActResult>(
                    `/runs/${encodeURIComponent(runId)}/notifications/act`,
                    {
                      commandId: `notif-act:${crypto.randomUUID()}`,
                      items: [actItem],
                    },
                    "POST",
                  );
                  invalidateNoticeQueries();
                  dismissScriptNoticeToast(toastId);
                  if (!result?.dismissed) {
                    toast.success(
                      t("chat.notification.sentSingleToast", {
                        label: action.label,
                      }),
                    );
                  }
                } catch (err: unknown) {
                  if (err instanceof APIError && err.status === 409) {
                    invalidateNoticeQueries();
                    dismissScriptNoticeToast(toastId);
                    return;
                  }
                  throw err;
                }
              }
            : undefined;

          const handleToastMarkRead = canMarkRead
            ? async (resolvedNotice: ScriptNotification) => {
                if (runId && canInteract) {
                  try {
                    await host.api<NotificationActResult>(
                      `/runs/${encodeURIComponent(runId)}/notifications/act`,
                      {
                        commandId: `notif-ack:${crypto.randomUUID()}`,
                        items: [
                          { noticeId: resolvedNotice.id, actionId: "ack" },
                        ],
                      },
                      "POST",
                    );
                  } catch (err: unknown) {
                    if (err instanceof APIError && err.status === 409) {
                      // Already acknowledged/acted on another device.
                    } else if (
                      err instanceof APIError &&
                      (err.status === 400 || err.status === 404) &&
                      sessionId
                    ) {
                      markSessionReadFallback();
                    } else {
                      throw err;
                    }
                  }
                } else {
                  markSessionReadFallback();
                }
                invalidateNoticeQueries();
                dismissScriptNoticeToast(toastId);
              }
            : undefined;

          scriptNoticeToastsRef.current.set(toastId, {
            toastId,
            hostId: host.id,
            runId,
            sessionId,
            noticeId: notice.id,
            hasActions: (notice.actions?.length ?? 0) > 0,
            isError: notice.severity === "error",
          });

          toast.custom(
            () => (
              <ScriptNotificationToast
                notice={notice}
                sourceLabel={sourceLabel}
                canInteract={canInteract}
                canMarkRead={canMarkRead}
                onHydrate={handleToastHydrate}
                onAction={handleToastAction}
                onMarkRead={handleToastMarkRead}
                onOpen={
                  canOpen
                    ? () => {
                        dismissScriptNoticeToast(toastId);
                        void openNotifiedConversation(target);
                      }
                    : undefined
                }
                onClose={() => dismissScriptNoticeToast(toastId)}
              />
            ),
            {
              id: toastId,
              duration: resolveScriptNotificationDuration(notice),
              className: richBody
                ? "notification-rich-toast notification-rich-toast-wide"
                : "notification-rich-toast",
              onDismiss: () => scriptNoticeToastsRef.current.delete(toastId),
              onAutoClose: () => scriptNoticeToastsRef.current.delete(toastId),
            },
          );
          if (hasDesktopNotifications && preferences.desktopNotifications) {
            void Notifications.show(
              toastId,
              target,
              notice.title,
              formatNotificationPlainPreview(notice.body, 280),
            ).catch(() => {});
          }
        }
      });
    });
    return () => {
      for (const unsub of unsubs) unsub();
    };
  }, [registry.hosts, getNotificationTracker]);

  useEffect(() => {
    localStorage.setItem(agentStorageKey, selected);
  }, [agentStorageKey, selected]);

  const agents = selectedOverview?.agents ?? noAgents;
  const projects = selectedOverview?.projects ?? noProjects;
  const agent =
    selectedAddr && selectedHostExact
      ? agents.find((a) => a.id === selectedAddr.agentId)
      : undefined;
  const sharedWorkspace = selected === sharedWorkspaceId;
  const createTarget = adminNodes.find((node) => node.nodeId === create?.nodeId);
  const hostLoadSnapshots: HostLoadSnapshot[] = registry.hosts.map((host) => {
    const entry = registry.overviews.get(host.id);
    return {
      id: host.id,
      online: host.capabilities.online,
      reconnecting: host.reconnecting,
      connecting: host.connecting,
      hasOverview: Boolean(entry?.data),
      overviewError: Boolean(entry?.error),
    };
  });
  const selectedAgentResolving =
    !agent &&
    !sharedWorkspace &&
    isSelectedAgentStillResolving({
      selectedAddr,
      hosts: hostLoadSnapshots,
      nodeDirectoryLoaded: registry.nodeDirectoryLoaded,
      localHostId: LOCAL_HOST_ID,
    });
  const autoSelectedAgent = resolveAutoSelectedAgent({
    hasResolvedAgent: Boolean(agent),
    sharedWorkspace,
    standaloneInbox,
    isHub,
    selectedAddr,
    hosts: hostLoadSnapshots,
    nodeDirectoryLoaded: registry.nodeDirectoryLoaded,
    localHostId: LOCAL_HOST_ID,
    rows: agentOrder.rows.map((row) => ({
      key: row.key,
      archived: Boolean(row.agent.archived),
    })),
  });
  if (autoSelectedAgent && autoSelectedAgent !== selected) {
    if (inbox && inbox.owner !== autoSelectedAgent) closeAttentionInbox();
    setSelected(autoSelectedAgent);
    if (innerWidth < 760) setSidebar(false);
  }
  const chats = useMemo(
    () =>
      selectedAddr
        ? selectedOverview?.chats.filter(
            (c) => c.agentId === selectedAddr.agentId,
          ) ?? []
        : [],
    [selectedOverview?.chats, selectedAddr],
  );
  const activityChats = useMemo(
    () =>
      selectedAddr
        ? selectedActivity?.chats.filter(
            (chat) => chat.agentId === selectedAddr.agentId,
          ) ?? []
        : [],
    [selectedActivity?.chats, selectedAddr],
  );
  const masterOverview =
    secretaryEntry && overviewsByHost.get(secretaryEntry.hostId);
  const masterChat = useMemo(
    () =>
      masterOverview && secretaryEntry
        ? preferredMasterChat(masterOverview, secretaryEntry.agent.id)
        : undefined,
    [masterOverview, secretaryEntry],
  );
  const masterStatus = useMemo(() => {
    if (!masterOverview || !secretaryEntry || !masterChat) return;
    return masterChatStatus(
      masterOverview,
      masterChat.id,
      readState.cursorsByHost.get(secretaryEntry.hostId) ?? emptyReadCursors,
    );
  }, [masterOverview, secretaryEntry, masterChat, readState.cursorsByHost]);
  const masterMainStatus = useMemo(() => {
    if (!masterOverview || !secretaryEntry || !masterChat) return;
    return masterMainThreadStatus(
      masterOverview,
      masterChat.id,
      readState.cursorsByHost.get(secretaryEntry.hostId) ?? emptyReadCursors,
    );
  }, [masterOverview, secretaryEntry, masterChat, readState.cursorsByHost]);
  const legacyMasterChats = useMemo(() => {
    if (!masterOverview || !secretaryEntry || !masterChat) return noChats;
    return masterOverview.chats.filter(
      (chat) =>
        chat.agentId === secretaryEntry.agent.id &&
        chat.id !== masterChat.id &&
        !chat.channel &&
        !chat.taskId,
    );
  }, [secretaryEntry, masterChat, masterOverview]);
  const isMaster = secretaryEntry?.key === selected;
  const firstChat = useMemo(
    () =>
      isMaster
        ? masterChat
        : selectedAddr && selectedOverview
          ? (preferredMainChat(selectedOverview, selectedAddr.agentId) ??
            preferredAgentChat(activityChats, selectedAddr.agentId))
          : selectedAddr
            ? preferredAgentChat(activityChats, selectedAddr.agentId)
            : undefined,
    [activityChats, selectedAddr, selectedOverview, isMaster, masterChat],
  );
  const fallback = useMemo<Workspace>(
    () => ({
      tabs: firstChat
        ? [
            {
              id: chatHubTabId(selected),
              kind: "chats",
              title: t("workspace.chat"),
              chatMode: "chat",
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
    visitAgent,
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
  // Restore each Agent's persisted hub once to its canonical main Chat so
  // legacy non-canonical or aggregate tabs converge cleanly without overriding
  // explicit user navigation later in the session.
  const restoredCanonicalHubs = useRef<Set<string>>(new Set());
  useEffect(() => {
    if (!selected || !selectedAddr || !selectedOverview) return;
    if (restoredCanonicalHubs.current.has(selected)) return;
    const canonical = isMaster
      ? masterChat
      : preferredMainChat(selectedOverview, selectedAddr.agentId);
    if (!canonical) return;
    restoredCanonicalHubs.current.add(selected);
    const tab = workspaces[selected]?.tabs.find(
      (item) => item.kind === "chats",
    );
    if (
      tab &&
      !tab.expandedTopicId &&
      (tab.chatMode !== "chat" || tab.chatId !== canonical.id)
    ) {
      updateChatHub(selected, { chatMode: "chat", chatId: canonical.id });
    }
  }, [
    selected,
    selectedAddr,
    selectedOverview,
    isMaster,
    masterChat,
    workspaces,
    updateChatHub,
  ]);
  const allChats = selectedOverview?.chats ?? noChats;
  const tabStrips = useMemo(() => {
    const strips: Record<Pane, WorkspaceTab[]> = { main: [], side: [] };
    if (!agent && !sharedWorkspace) return strips;
    const chatTitles = new Map(
      allChats.map((chat) => [chat.id, displayChatTitle(chat, t)]),
    );
    const topicTitles = new Map(
      selectedOverview?.conversations.map((item) => [item.id, item.title]),
    );
    for (const tab of workspace.tabs) {
      let title = tab.title;
      if (tab.kind === "chats")
        title = t(
          tab.chatMode === "all"
            ? "chat.activeChatsAll"
            : "workspace.chat",
        );
      else if (tab.kind === "chat") title = chatTitles.get(tab.id) ?? title;
      else if (tab.kind === "topic")
        title =
          topicTitles.get(tab.topic.sessionId) ||
          chatTitles.get(tab.topic.chatId) ||
          title;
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
    isMaster,
    selectedOverview?.conversations,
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
  const isVisible = (id: string) =>
    (!maximized && id === mainTab?.id) || (split && id === sideTab?.id);
  const inboxTabId =
    inbox?.owner === selected && secretaryEntry?.key === selected
      ? chatHubTabId(selected)
      : undefined;
  const attentionOpen =
    standaloneInbox || !!(inboxTabId && isVisible(inboxTabId));
  const prevAttentionOpenRef = useRef(attentionOpen);
  const onHubInboxChange = hub?.onInboxChange;
  useEffect(() => {
    if (prevAttentionOpenRef.current === attentionOpen) return;
    prevAttentionOpenRef.current = attentionOpen;
    onHubInboxChange?.(attentionOpen);
  }, [attentionOpen, onHubInboxChange]);

  // The inbox decorates the real Chats tab. All pane actions, shortcuts and
  // history must see the same host, Agent and tab as the visible composer.
  const openAttentionInbox = useEventCallback(
    (target?: {
      hostId?: HostId;
      itemId?: string;
      requestId?: string;
      scriptDecisionId?: string;
      automationId?: string;
      taskId?: string;
      prAlertId?: string;
      agentId?: string;
      domain?: AttentionDomain;
    }) => {
      if (page !== "agents") setPage("agents");
      if (secretaryEntry)
        openAgentChat(secretaryEntry.hostId, secretaryEntry.agent);
      setInbox({ owner: secretaryEntry?.key });
      if (
        target?.itemId ||
        target?.requestId ||
        target?.scriptDecisionId ||
        target?.automationId ||
        target?.taskId ||
        target?.prAlertId ||
        target?.agentId ||
        target?.domain
      ) {
        setAttentionFocus((prev) => ({
          hostId: target.hostId,
          itemId: target.itemId,
          requestId: target.requestId,
          scriptDecisionId: target.scriptDecisionId,
          automationId: target.automationId,
          taskId: target.taskId,
          prAlertId: target.prAlertId,
          agentId: target.agentId,
          domain: target.domain,
          nonce: prev.nonce + 1,
        }));
      }
    },
  );
  useEffect(() => {
    if (standaloneInbox && page === "agents" && secretaryEntry)
      openAttentionInbox();
  }, [standaloneInbox, page, secretaryEntry, openAttentionInbox]);
  const toggleAttentionInbox = useCallback(() => {
    if (page === "agents" && attentionOpen) {
      dismissAttentionInbox();
    } else {
      openAttentionInbox();
    }
  }, [page, attentionOpen, openAttentionInbox, dismissAttentionInbox]);

  const prefetchMasterAttention = useEventCallback(() => {
    void loadAttentionInbox();
    if (!secretaryEntry) return;
    const host = registry.getHost(secretaryEntry.hostId);
    if (!host || !host.capabilities.online) return;
    if (masterChat) {
      prefetchChat(masterChat.id, host.client);
    }
  });

  // Preload AttentionInbox and Master's chat data once idle when a Master Agent
  // exists so the first visit renders synchronously without a Suspense stall.
  const hasSecretary = Boolean(secretaryEntry);
  const masterChatId = masterChat?.id;
  useEffect(() => {
    if (!hasSecretary) return;
    const preload = () => prefetchMasterAttention();
    const win = window as Window & {
      requestIdleCallback?: (
        cb: () => void,
        opts?: { timeout: number },
      ) => number;
      cancelIdleCallback?: (id: number) => void;
    };
    if (typeof win.requestIdleCallback === "function") {
      const id = win.requestIdleCallback(preload, {
        timeout: 600,
      });
      return () => win.cancelIdleCallback?.(id);
    }
    const timer = window.setTimeout(preload, 400);
    return () => window.clearTimeout(timer);
  }, [hasSecretary, masterChatId, prefetchMasterAttention]);

  const isNoticeConversationVisible = (target: NotificationTarget) => {
    if (standaloneInbox || page !== "agents" || target.kind !== "chat" || !target.chatId) {
      return false;
    }
    const targetHostId = target.nodeId || LOCAL_HOST_ID;
    if (targetHostId !== selectedHostId) return false;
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
      const parts = convKey.split(":");
      const hasNode = parts.length >= 3;
      const nodeId = hasNode ? parts[0] : undefined;
      const chatId = hasNode ? parts[1] : parts[0];
      const rawTopic = hasNode ? parts.slice(2).join(":") : (parts[1] ?? "main");
      const target: NotificationTarget = {
        kind: "chat",
        chatId,
        topicId: rawTopic === "main" ? undefined : rawTopic,
        nodeId,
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
  function sessionIdFor(
    tab?: WorkspaceTab,
    hostId: HostId = selectedHostId,
  ) {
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
      return overviewsByHost
        .get(hostId)
        ?.conversations.find(
          (item) => item.chatId === chatId && item.kind === "main",
        )?.id;
  }
  const selectedSessionId = sessionIdFor(activeTab, selectedHostId);
  const selectedDraftKey =
    activeTab?.kind === "draft"
      ? activeTab.id
      : activeTab?.kind === "chats" && !activeTab.expandedTopicId
        ? activeTab.chatMode === "draft"
          ? selectedAddr
            ? draftChatId(selectedAddr.agentId)
            : undefined
          : activeTab.chatMode === "all"
            ? (activeTab.sendChatId ?? activeTab.chatId)
            : activeTab.chatId
        : activeTab?.kind === "chat" && !activeTab.expandedTopicId
          ? activeTab.id
          : undefined;
  const sidebarInteractingRef = useRef(false);
  const autoClearDueCountRef = useRef(0);
  const [autoClearResumeSeq, setAutoClearResumeSeq] = useState(0);
  const handleSidebarInteractingChange = useCallback((interacting: boolean) => {
    sidebarInteractingRef.current = interacting;
    if (!interacting && autoClearDueCountRef.current > 0) {
      setAutoClearResumeSeq((value) => value + 1);
    }
  }, []);
  const [revealClearedRequest, setRevealClearedRequest] = useState<{
    nonce: number;
    agentKeys: string[];
  }>();
  const [autoClearNowMs, setAutoClearNowMs] = useState(() => Date.now());
  const autoClearMinutes = hostAutoClearMinutes;
  const autoClearNoticeMinutes = hostAutoClearNoticeMinutes;
  const hasCardResolvedTimers = useMemo(() => {
    if (cardDoneClearMode !== "10m") return false;
    for (const entries of cardResolvedAtByHost.values()) {
      if (Object.keys(entries).length > 0) return true;
    }
    return false;
  }, [cardDoneClearMode, cardResolvedAtByHost]);

  useEffect(() => {
    if (autoClearMinutes === null && !hasCardResolvedTimers) return;
    let lastRefreshAt = 0;
    const refresh = (force = false) => {
      if (document.visibilityState === "hidden") return;
      const now = Date.now();
      if (!force && now - lastRefreshAt < 25_000) return;
      lastRefreshAt = now;
      setAutoClearNowMs(now);
    };
    refresh(true);
    const intervalMs =
      autoClearMinutes === 10 || hasCardResolvedTimers ? 30_000 : 60_000;
    const timer = window.setInterval(() => refresh(true), intervalMs);
    const onVisibility = () => {
      if (document.visibilityState === "visible") refresh(false);
    };
    const onFocus = () => refresh(false);
    document.addEventListener("visibilitychange", onVisibility);
    window.addEventListener("focus", onFocus);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", onVisibility);
      window.removeEventListener("focus", onFocus);
    };
  }, [autoClearMinutes, autoClearNoticeMinutes, hasCardResolvedTimers]);

  const openSessionIdsByHost = useMemo(() => {
    const allWorkspaces = selected
      ? { ...workspaces, [selected]: workspace }
      : workspaces;
    const grouped = new Map<HostId, Record<string, Workspace>>();
    for (const [key, ws] of Object.entries(allWorkspaces)) {
      if (key === sharedWorkspaceId) continue;
      const { hostId } = parseAgentAddress(key);
      let bucket = grouped.get(hostId);
      if (!bucket) {
        bucket = {};
        grouped.set(hostId, bucket);
      }
      bucket[key] = ws;
    }
    const result = new Map<HostId, ReadonlySet<string>>();
    for (const host of registry.hosts) {
      const hostWorkspaces = grouped.get(host.id);
      const conversations = overviewsByHost.get(host.id)?.conversations ?? [];
      if (!hostWorkspaces && host.id !== selectedHostId) continue;
      result.set(
        host.id,
        collectOpenSessionIds(
          hostWorkspaces ?? {},
          conversations,
          host.id === selectedHostId ? selectedSessionId : undefined,
        ),
      );
    }
    return result;
  }, [
    workspaces,
    workspace,
    selected,
    registry.hosts,
    overviewsByHost,
    selectedHostId,
    selectedSessionId,
  ]);
  localOpenSessionIdsRef.current = openSessionIdsByHost.get(LOCAL_HOST_ID);

  postCardResolveRef.current = (entry: ResolvedAttentionEntry) => {
    if (cardDoneClearMode === "off" || !entry.hostId || !entry.sessionId) return;
    const targetHostId = entry.hostId;
    const targetSessionId = entry.sessionId;
    if (cardDoneClearMode === "10m") {
      const now = Date.now();
      setCardResolvedAtByHost((prev) => {
        const copy = new Map(prev);
        copy.set(targetHostId, {
          ...(copy.get(targetHostId) ?? {}),
          [targetSessionId]: now,
        });
        return copy;
      });
      return;
    }
    if (cardDoneClearMode !== "immediate") return;
    const activity = activitiesByHost.get(targetHostId);
    const conversation = activity?.conversations.find(
      (c) => c.id === targetSessionId,
    );
    if (!conversation) return;
    const hostRecent = recentState.forHost(targetHostId);
    const pinned =
      hostRecent.pinnedIds.has(conversation.id) ||
      (conversation.pinnedAt ?? 0) > 0;
    const hostOpen = openSessionIdsByHost.get(targetHostId) ?? emptyStringSet;
    const hostDrafts = draftKeysByHost.get(targetHostId) ?? emptyStringSet;
    const hasRun = Boolean(
      activity?.runs.some(
        (run) =>
          run.sessionId === conversation.id &&
          (run.status !== "completed" &&
            run.status !== "failed" &&
            run.status !== "stopped" &&
            run.status !== "cancelled"),
      ),
    );
    const hasPendingReq = Boolean(
      activity?.requests.some((req) => req.sessionId === conversation.id),
    );
    const hasOtherProtected = unifiedPending.pending.some(
      (item) =>
        item.hostId === targetHostId &&
        item.sessionId === conversation.id &&
        item.id !== entry.id.split(":").slice(0, -1).join(":") &&
        isProtectedAttentionSessionItem(item),
    );
    const hasWatch = Boolean(
      sessionWatchesByHost.get(targetHostId)?.get(conversation.id)?.hasActive,
    );
    if (
      pinned ||
      hostOpen.has(conversation.id) ||
      hasConversationDraft(hostDrafts, conversation) ||
      hasRun ||
      hasPendingReq ||
      hasOtherProtected ||
      hasWatch
    ) {
      return;
    }
    recentState.clearConversations(targetHostId, [conversation]);
    toast(t("agents.autoClearedToast", { count: 1 }), {
      id: `card-done-clear:${targetHostId}:${conversation.id}`,
      duration: 6000,
      action: {
        label: t("agents.autoClearUndo"),
        onClick: () =>
          recentState.restoreConversations(targetHostId, [conversation.id]),
      },
    });
  };

  const prevOpenSessionIdsRef = useRef<Map<HostId, Set<string>> | null>(null);
  useEffect(() => {
    const prev = prevOpenSessionIdsRef.current;
    if (prev) {
      for (const [hostId, prevSet] of prev) {
        const nextSet = openSessionIdsByHost.get(hostId);
        const closed: string[] = [];
        for (const id of prevSet) {
          if (!nextSet?.has(id)) closed.push(id);
        }
        if (closed.length) {
          recentState.touchConversations(hostId, closed, {
            minIntervalMs: 60_000,
          });
        }
      }
    }
    const snapshot = new Map<HostId, Set<string>>();
    for (const [hostId, set] of openSessionIdsByHost) {
      snapshot.set(hostId, new Set(set));
    }
    prevOpenSessionIdsRef.current = snapshot;
  }, [openSessionIdsByHost, recentState.touchConversations]);

  useEffect(() => {
    if (page === "agents" && selectedSessionId) {
      recentState.touchConversations(selectedHostId, [selectedSessionId], {
        minIntervalMs: 60_000,
      });
    }
  }, [page, selectedHostId, selectedSessionId, recentState.touchConversations]);

  const autoClearPlan = useMemo(() => {
    if (autoClearMinutes === null && !hasCardResolvedTimers) {
      return noAutoClearPlan;
    }
    const warningsByHost = new Map<HostId, Map<string, AutoClearEvaluation>>();
    const due: Array<{ hostId: HostId; conversation: Conversation }> = [];
    for (const host of registry.hosts) {
      if (!host.capabilities.online) continue;
      const activity = activitiesByHost.get(host.id);
      if (!activity) continue;
      const hostCursors = readState.getCursors(host.id);
      const hostRecent = recentState.forHost(host.id);
      const hostDrafts = draftKeysByHost.get(host.id) ?? emptyStringSet;
      const hostOpenSessions =
        openSessionIdsByHost.get(host.id) ?? emptyStringSet;
      const hostProtectedAttention =
        protectedAttentionSessionsByHost.get(host.id) ?? emptyStringSet;
      const hostCardResolved = cardResolvedAtByHost.get(host.id);
      const agentsById = new Map(
        activity.agents.map((item) => [item.id, item]),
      );
      const chatsById = new Map(activity.chats.map((item) => [item.id, item]));
      const runsBySession = new Map<string, WorkbenchOverview["runs"]>();
      for (const run of activity.runs) {
        const list = runsBySession.get(run.sessionId);
        if (list) list.push(run);
        else runsBySession.set(run.sessionId, [run]);
      }
      const pendingSessions = new Set(
        activity.requests.map((request) => request.sessionId),
      );
      const canonicalMainChatIdByAgent = new Map<string, string>();
      for (const item of activity.agents) {
        if (item.archived) continue;
        const canonical = preferredMainChat(activity, item.id);
        if (canonical) canonicalMainChatIdByAgent.set(item.id, canonical.id);
      }
      let hostWarnings: Map<string, AutoClearEvaluation> | undefined;
      for (const conversation of activity.conversations) {
        const owner = agentsById.get(conversation.agentId);
        const chat = chatsById.get(conversation.chatId);
        if (!owner || owner.archived || !chat) continue;
        if (
          conversation.kind === "main" &&
          conversation.chatId === canonicalMainChatIdByAgent.get(owner.id)
        ) {
          continue;
        }
        const sessionRuns = runsBySession.get(conversation.id);
        const hasActiveOrWaitingRun = Boolean(
          sessionRuns?.some(
            (run) =>
              (run.status !== "queued" && run.status !== "paused") ||
              run.waiting,
          ),
        );
        const hasPausedOrQueuedRun = Boolean(
          sessionRuns?.some(
            (run) => run.status === "paused" || run.status === "queued",
          ),
        );
        const unread = isConversationUnread(
          conversation,
          hostCursors[conversation.id] ?? 0,
        );
        const clearedSequence = Math.max(
          hostRecent.cleared[conversation.id] ?? 0,
          conversation.clearedSequence ?? 0,
        );
        const pinned =
          hostRecent.pinnedIds.has(conversation.id) ||
          (conversation.pinnedAt ?? 0) > 0;
        const cardResolvedAt =
          cardDoneClearMode === "10m"
            ? hostCardResolved?.[conversation.id]
            : undefined;
        const effectiveAutoClearMinutes: SidebarAutoClearMinutes =
          cardResolvedAt !== undefined
            ? autoClearMinutes !== null
              ? (Math.min(autoClearMinutes, 10) as SidebarAutoClearMinutes)
              : 10
            : autoClearMinutes;
        const effectiveNoticeMinutes: SidebarAutoClearNoticeMinutes =
          effectiveAutoClearMinutes === 10 && cardResolvedAt !== undefined
            ? autoClearMinutes === 10
              ? autoClearNoticeMinutes
              : 3
            : autoClearNoticeMinutes;
        const baseMs = conversationAutoClearBaseMs(
          conversation,
          chat,
          recentState.getTouched(host.id, conversation.id) ??
            hostRecent.touched[conversation.id],
        );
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
            hasProtectedAttention: hostProtectedAttention.has(conversation.id),
            hasDraft: hasConversationDraft(hostDrafts, conversation),
            hasActiveWatch: Boolean(
              sessionWatchesByHost.get(host.id)?.get(conversation.id)?.hasActive,
            ),
            pinned,
            openInTab: hostOpenSessions.has(conversation.id),
            lastActiveAtMs:
              cardResolvedAt !== undefined
                ? Math.max(baseMs, cardResolvedAt)
                : baseMs,
          },
          {
            autoClearMinutes: effectiveAutoClearMinutes,
            noticeMinutes: effectiveNoticeMinutes,
            nowMs: autoClearNowMs,
          },
        );
        if (evaluation.phase === "warning") {
          if (!hostWarnings) hostWarnings = new Map();
          hostWarnings.set(conversation.id, evaluation);
        } else if (evaluation.phase === "due") {
          due.push({ hostId: host.id, conversation });
        }
      }
      if (hostWarnings) warningsByHost.set(host.id, hostWarnings);
    }
    return warningsByHost.size === 0 && due.length === 0
      ? noAutoClearPlan
      : { warningsByHost, due };
  }, [
    autoClearMinutes,
    autoClearNoticeMinutes,
    hasCardResolvedTimers,
    cardDoneClearMode,
    cardResolvedAtByHost,
    autoClearNowMs,
    registry.hosts,
    activitiesByHost,
    readState,
    recentState,
    draftKeysByHost,
    openSessionIdsByHost,
    protectedAttentionSessionsByHost,
    sessionWatchesByHost,
  ]);

  autoClearDueCountRef.current = autoClearPlan.due.length;
  useEffect(() => {
    if (
      !anyOverviewReady ||
      (autoClearMinutes === null && !hasCardResolvedTimers) ||
      sidebarInteractingRef.current ||
      autoClearPlan.due.length === 0
    ) {
      return;
    }
    const runAutoClear = () => {
      const items = autoClearPlan.due;
      const grouped = new Map<HostId, Conversation[]>();
      for (const { hostId, conversation } of items) {
        const list = grouped.get(hostId);
        if (list) list.push(conversation);
        else grouped.set(hostId, [conversation]);
      }
      for (const [hostId, list] of grouped) {
        recentState.clearConversations(hostId, list);
      }
      if (hasCardResolvedTimers) {
        setCardResolvedAtByHost((prev) => {
          let changed = false;
          const copy = new Map(prev);
          for (const [hostId, list] of grouped) {
            const existing = copy.get(hostId);
            if (!existing) continue;
            const nextHost = { ...existing };
            for (const c of list) {
              if (Object.hasOwn(nextHost, c.id)) {
                delete nextHost[c.id];
                changed = true;
              }
            }
            if (changed) copy.set(hostId, nextHost);
          }
          return changed ? copy : prev;
        });
      }
      const clearedAgentKeys = Array.from(
        new Set(
          items.map(({ hostId, conversation }) =>
            agentAddressKey(hostId, conversation.agentId),
          ),
        ),
      );
      const toastKey = items
        .map((item) => `${item.hostId}:${item.conversation.id}`)
        .join(",");
      toast(t("agents.autoClearedToast", { count: items.length }), {
        id: `sidebar-auto-clear:${toastKey}`,
        duration: 8000,
        action: {
          label: t("agents.autoClearUndo"),
          onClick: () => {
            for (const [hostId, list] of grouped) {
              recentState.restoreConversations(
                hostId,
                list.map((c) => c.id),
              );
            }
          },
        },
        cancel: {
          label: t("agents.autoClearViewCleared"),
          onClick: () => {
            setPage("agents");
            setSidebar(true);
            setRevealClearedRequest((current) => ({
              nonce: (current?.nonce ?? 0) + 1,
              agentKeys: clearedAgentKeys,
            }));
          },
        },
      });
    };
    // Give users a brief settle window while actively adjusting auto-clear
    // thresholds on Settings so toggling the switch on before choosing a
    // longer duration (e.g. 3d / 7d) does not sweep on the intermediate default.
    if (page === "settings") {
      const timer = window.setTimeout(runAutoClear, 1200);
      return () => window.clearTimeout(timer);
    }
    runAutoClear();
  }, [
    anyOverviewReady,
    autoClearMinutes,
    hasCardResolvedTimers,
    page,
    autoClearResumeSeq,
    autoClearPlan.due,
    recentState.clearConversations,
    recentState.restoreConversations,
    setPage,
    t,
  ]);

  const activeSessionId =
    activeTab?.sessionId ?? activeTab?.diff?.sessionId ?? selectedSessionId;
  const gitConversation = useMemo(
    () =>
      selectedOverview?.conversations.find(
        (item) => item.id === activeSessionId,
      ),
    [activeSessionId, selectedOverview?.conversations],
  );
  const gitSessionId =
    activeTab?.kind === "shared" ||
    (gitConversation?.usesAgentScope &&
      !gitConversation.workingCopyId &&
      !gitConversation.comparison)
      ? undefined
      : activeSessionId;
  const gitAgent =
    gitConversation && activeTab?.kind !== "shared"
      ? agents.find((item) => item.id === gitConversation.agentId)
      : agent;
  const gitRoots = useGitRoots(
    selectedHost.capabilities.diff ? gitAgent?.id : undefined,
    gitAgent?.profile.roots,
    gitSessionId,
    undefined,
    selectedHost.client,
  );
  const canOpenDiff = selectedHost.capabilities.diff && !!gitRoots.data?.length;
  function contextualTool(tab: WorkspaceTab, source?: WorkspaceTab) {
    const rawAgentId = selectedAddr?.agentId ?? "";
    if (tab.kind === "browser")
      return {
        ...tab,
        sourceConversation:
          source?.kind === "chats"
            ? source.chatMode === "draft"
              ? draftChatId(rawAgentId)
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
    const chatId =
      source?.kind === "chats"
        ? source.chatMode === "draft"
          ? draftChatId(rawAgentId)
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
    agentKey: string,
    terminal: WorkspaceTab,
  ) {
    const { hostId, agentId } = parseAgentAddress(agentKey);
    const { id, title } = toolTab("browser");
    const session = overviewsByHost
      .get(hostId)
      ?.conversations.find(
        (item) => item.agentId === agentId && item.id === terminal.sessionId,
      );
    const sourceConversation = terminal.sessionId
      ? session?.kind === "main"
        ? session.chatId
        : "topic:" + terminal.sessionId
      : lastConversation.current.get(agentKey);
    openTab(
      { id, title, kind: "browser", url, sourceConversation },
      agentKey,
      paneOf(terminal) === "main" ? "side" : "main",
    );
  }
  const openBrowserFromEvent = useEventCallback(
    (url: string, agentId: string) => {
      const targetKey = agentId
        ? agentId.startsWith("node/")
          ? agentId
          : agentAddressKey(selectedHostId, agentId)
        : selected;
      if (!targetKey || targetKey === sharedWorkspaceId) return;
      const { id, title } = toolTab("browser");
      openTab(
        {
          id,
          title,
          kind: "browser",
          url,
          sourceConversation: lastConversation.current.get(targetKey),
        },
        targetKey,
        "side",
      );
    },
  );
  useEffect(() => {
    const onOpenBrowser = (event: Event) => {
      const detail = (
        event as CustomEvent<{ url?: string; agentId?: string }>
      ).detail;
      if (detail?.url) {
        openBrowserFromEvent(detail.url, detail.agentId ?? "");
      }
    };
    window.addEventListener("lever:open-browser", onOpenBrowser);
    return () => {
      window.removeEventListener("lever:open-browser", onOpenBrowser);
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
        !scope && agent && selectedHost.capabilities.files
          ? {
              kind: "agent",
              id: agent.id,
              sessionId,
              workingCopyId: searchTab?.workingCopyId,
            }
          : undefined,
      fileHostId:
        !scope && agent && selectedHost.capabilities.files
          ? selectedHostId
          : undefined,
      returnFocus: trigger instanceof HTMLElement ? trigger : null,
    }));
  }
  function canPreviewConversation(
    tab: WorkspaceTab,
    hostId: HostId = selectedHostId,
  ) {
    if (tab.kind === "chats") return false;
    const host = registry.getHost(hostId);
    const prefix = host?.draftPrefix ?? "";
    const keys =
      tab.kind === "chat" && tab.expandedTopicId
        ? [tab.id, tab.expandedTopicId]
        : [tab.topic?.sessionId ?? tab.id];
    const hostRequests = overviewsByHost.get(hostId)?.requests;
    return (
      keys.every(
        (key) =>
          !composerInsertions.has(`${hostId}:${key}`) &&
          !hasStoredComposerInput(prefix + key),
      ) &&
      !hostRequests?.some(
        (r) =>
          hasQuestionDraft(r.id) && r.sessionId === sessionIdFor(tab, hostId),
      )
    );
  }
  function openTab(
    tab: WorkspaceTab,
    agentKey = selected,
    pane?: Pane,
    {
      mode = "browse",
      activatePane = true,
    }: {
      mode?: "browse" | "keep";
      activatePane?: boolean;
    } = {},
  ) {
    const targetHostId =
      agentKey && agentKey !== sharedWorkspaceId
        ? parseAgentAddress(agentKey).hostId
        : selectedHostId;
    const targetHost = registry.getHost(targetHostId);
    if (targetHost) prefetchConversation(tab, targetHost.client);
    if (
      activatePane &&
      (tab.kind === "chats" ||
        tab.kind === "chat" ||
        tab.kind === "topic" ||
        tab.kind === "draft")
    )
      lastConversation.current.set(agentKey, tab.id);
    openWorkspaceTab(tab, agentKey, pane, {
      canPreview:
        mode === "browse" && isConversationTab(tab) && tab.kind !== "chats"
          ? (candidate) => canPreviewConversation(candidate, targetHostId)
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
    if (tab) prefetchConversation(tab, selectedHost.client);
    rememberConversation(id);
    selectWorkspaceTab(id);
  }
  const isSelected = (id: string) => id === mainTab?.id || id === sideTab?.id;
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
      hostId: HostId;
      host: HostRuntime;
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
              hostId: sharedWorkspace ? shellHost.id : selectedHostId,
              host: sharedWorkspace ? shellHost : selectedHost,
              agent,
              tab,
              inTabStrip: true,
            }))
        : [];
    const mountedKeys = new Set(
      panels.map((item) => `${item.owner}:${item.key}`),
    );
    for (const entry of recent) {
      if (entry.agentId === sharedWorkspaceId) continue;
      const entryKey = conversationRetentionKey(entry.tab);
      if (mountedKeys.has(`${entry.agentId}:${entryKey}`)) continue;
      const entryAddr = parseAgentAddress(entry.agentId);
      const entryHost = registry.getHost(entryAddr.hostId);
      const entryOverview = overviewsByHost.get(entryAddr.hostId);
      if (!entryHost || !entryOverview) continue;
      const retainedChatId =
        entry.tab.kind === "chats" && entry.tab.chatMode === "chat"
          ? entry.tab.chatId
          : undefined;
      if (
        retainedChatId &&
        !entryOverview.chats.some(
          (chat) =>
            chat.id === retainedChatId && chat.agentId === entryAddr.agentId,
        )
      ) {
        continue;
      }
      const owner = entryOverview.agents.find(
        (item) => item.id === entryAddr.agentId,
      );
      if (owner) {
        mountedKeys.add(`${entry.agentId}:${entryKey}`);
        panels.push({
          key: entryKey,
          owner: entry.agentId,
          hostId: entryHost.id,
          host: entryHost,
          agent: owner,
          tab: entry.tab,
          inTabStrip: false,
        });
      }
    }
    return panels.sort(
      (a, b) =>
        a.owner.localeCompare(b.owner) || a.key.localeCompare(b.key),
    );
  }, [
    agent,
    sharedWorkspace,
    workspace.tabs,
    selected,
    selectedHostId,
    selectedHost,
    shellHost,
    recent,
    registry,
    overviewsByHost,
  ]);
  const mainTopicId = maximized ? undefined : mainTab?.topic?.sessionId;
  const sideTopicId = split ? sideTab?.topic?.sessionId : undefined;
  const visibleTopicIds = useMemo(
    () => [mainTopicId, sideTopicId].filter((id): id is string => !!id),
    [mainTopicId, sideTopicId],
  );
  function prefetchAgent(agentKey: string) {
    if (agentKey === selected || agentKey === sharedWorkspaceId) return;
    const { hostId, agentId } = parseAgentAddress(agentKey);
    const host = registry.getHost(hostId);
    if (!host || !host.capabilities.online) return;
    const target = workspaces[agentKey];
    if (target) {
      const { mainTab, sideTab, maximized, split } = workspaceView(
        target,
        compactWorkbench,
      );
      if (mainTab && !maximized) prefetchConversation(mainTab, host.client);
      if (sideTab && split) prefetchConversation(sideTab, host.client);
    } else {
      prefetchAgentTopics(agentId, host.client);
    }
  }
  function choose(agentKey: string) {
    if (inbox && inbox.owner !== agentKey) closeAttentionInbox();
    visitAgent(agentKey);
    setSelected(agentKey);
    if (innerWidth < 760) setSidebar(false);
  }
  function openAgentProfile(agentKey: string) {
    openTab(toolTab("profile"), agentKey);
    choose(agentKey);
  }
  function switchAgent(agentKey: string) {
    prefetchAgent(agentKey);
    choose(agentKey);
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
    (
      id?: string,
      kind: TaskDestination["kind"] = "task",
      hostId?: HostId,
    ) => {
      if (!isHub) prefetchPrimaryPage("tasks");
      setTasksOpened(true);
      setTaskAlert(false);
      setRevealTask(id ? { id, kind, hostId } : undefined);
      setPage("tasks");
    },
    [isHub, setPage],
  );
  function findMainSession(hostId: HostId, chatId: string) {
    const data =
      registry.getHost(hostId)?.client.getQueryData<Overview>(["overview"]) ??
      overviewsByHost.get(hostId);
    return data?.conversations.find(
      (item) => item.chatId === chatId && item.kind === "main",
    );
  }
  function openChatInHub(
    agentKey: string,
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
    const tabs = workspaceFor(agentKey)?.tabs ?? [];
    const hubId = chatHubTabId(agentKey);
    const existingHub = tabs.find(
      (item): item is Extract<WorkspaceTab, { kind: "chats" }> =>
        item.id === hubId && item.kind === "chats",
    );
    const keepAggregate =
      keepAggregateIfActive &&
      existingHub &&
      existingHub.chatMode === "all";
    const resolvedMode = preserveExistingMode
      ? existingHub?.chatMode
      : keepAggregate
        ? "all"
        : chatMode;
    const resolvedChatId =
      (preserveExistingMode || keepAggregate) && existingHub?.chatId
        ? existingHub.chatId
        : chatId;
    openTab(
      {
        id: hubId,
        kind: "chats",
        title: t(
          resolvedMode === "all" ? "chat.activeChatsAll" : "workspace.chat",
        ),
        ...(resolvedMode !== undefined
          ? { chatMode: resolvedMode }
          : { chatMode: "chat" as const }),
        chatId: resolvedChatId,
        ...(clearExpandedTopic ? { expandedTopicId: undefined } : {}),
      },
      agentKey,
      primaryTabPane(tabs, hubId, pane),
      { mode: "keep", activatePane },
    );
    return hubId;
  }
  function detachChatToOtherPane(
    agentKey: string,
    sourceTabId: string,
    chatId: string,
    title: string,
  ) {
    const { hostId } = parseAgentAddress(agentKey);
    const tabs = workspaceFor(agentKey)?.tabs ?? [];
    const source = tabs.find((item) => item.id === sourceTabId);
    const chat = overviewsByHost
      .get(hostId)
      ?.chats.find((item) => item.id === chatId);
    openTab(
      {
        id: chatId,
        kind: "chat",
        title: chat ? displayChatTitle(chat, t) : title,
      },
      agentKey,
      source ? oppositePane(paneOf(source)) : "side",
      { mode: "keep" },
    );
  }
  function canonicalChatIdForAgent(
    hostId: HostId,
    agentId: string,
  ): string | undefined {
    const hostOverview = overviewsByHost.get(hostId);
    if (!hostOverview) return undefined;
    return preferredMainChat(hostOverview, agentId)?.id;
  }
  function isCanonicalMainChatForAgent(
    hostId: HostId,
    agentId: string,
    chatId: string,
  ): boolean {
    const canonicalId = canonicalChatIdForAgent(hostId, agentId);
    return !canonicalId || canonicalId === chatId;
  }
  function openChat(
    hostId: HostId,
    chatId: string,
    agentId: string,
    title: string,
  ): string {
    const agentKey = agentAddressKey(hostId, agentId);
    const tabs = workspaceFor(agentKey)?.tabs ?? [];
    const chat = overviewsByHost
      .get(hostId)
      ?.chats.find((item) => item.id === chatId);
    const displayTitle = chat ? displayChatTitle(chat, t) : title;
    const detached = tabs.find(
      (item) => item.kind === "chat" && item.id === chatId,
    );
    const mainSession = findMainSession(hostId, chatId);
    let tabId: string;
    if (detached) {
      openTab(
        { id: chatId, kind: "chat", title: displayTitle },
        agentKey,
        paneOf(detached),
      );
      tabId = chatId;
    } else if (mainSession) {
      openTopicTab(
        hostId,
        chatId,
        mainSession.id,
        agentId,
        mainSession.title || displayTitle,
      );
      tabId = `topic:${mainSession.id}`;
    } else if (isCanonicalMainChatForAgent(hostId, agentId, chatId)) {
      tabId = openChatInHub(agentKey, chatId, {
        chatMode: "chat",
        clearExpandedTopic: true,
      });
    } else {
      openTab(
        { id: chatId, kind: "chat", title: displayTitle },
        agentKey,
        undefined,
        { mode: "keep" },
      );
      tabId = chatId;
    }
    choose(agentKey);
    setPage("agents");
    return tabId;
  }
  function showAutomations(id?: string, hostId?: HostId) {
    if (id) setSelectedAutomation({ hostId: hostId ?? shellHost.id, id });
    if (!isHub) prefetchPrimaryPage("automations");
    setPage("automations");
  }
  function openRun(
    hostId: HostId,
    run: RunLocation & { agentId: string },
    title: string,
    options?: { sideBySide?: boolean; sourceSessionId?: string },
  ) {
    const hostOverview = overviewsByHost.get(hostId);
    if (
      options?.sideBySide &&
      page === "agents" &&
      agent &&
      hostId === selectedHostId
    ) {
      const pane = companionPaneFor(selected, options.sourceSessionId);
      const targetSessionId =
        run.sessionId || (!run.topic ? findMainSession(hostId, run.chatId)?.id : undefined);
      if (targetSessionId) {
        const conv = hostOverview?.conversations.find(
          ({ id }) => id === targetSessionId,
        );
        const chat = hostOverview?.chats.find((item) => item.id === run.chatId);
        const id = "topic:" + targetSessionId;
        openTab(
          {
            id,
            kind: "topic",
            title:
              conv?.title ||
              (chat ? displayChatTitle(chat, t) : title) ||
              t("chat.topic"),
            topic: { chatId: run.chatId, sessionId: targetSessionId },
          },
          selected,
          pane,
        );
        requestFocusComposer(undefined);
        if (run.runId) requestReveal({ tabId: id, runId: run.runId });
        return;
      }
      const chat = hostOverview?.chats.find((item) => item.id === run.chatId);
      openTab(
        {
          id: run.chatId,
          kind: "chat",
          title: chat ? displayChatTitle(chat, t) : title,
        },
        selected,
        pane,
      );
      requestFocusComposer(undefined);
      requestReveal({ tabId: run.chatId, runId: run.runId });
      return;
    }
    const targetKey = agentAddressKey(hostId, run.agentId);
    let revealedTabId = run.chatId;
    const targetSessionId =
      run.sessionId || (!run.topic ? findMainSession(hostId, run.chatId)?.id : undefined);
    if (targetSessionId) {
      const conv = hostOverview?.conversations.find(
        ({ id }) => id === targetSessionId,
      );
      const chat = hostOverview?.chats.find((item) => item.id === run.chatId);
      openTopicTab(
        hostId,
        run.chatId,
        targetSessionId,
        run.agentId,
        conv?.title ||
          (chat ? displayChatTitle(chat, t) : title) ||
          t("chat.topic"),
      );
      revealedTabId = "topic:" + targetSessionId;
      choose(targetKey);
      setPage("agents");
    } else {
      revealedTabId = openChat(hostId, run.chatId, run.agentId, title);
    }
    requestFocusComposer(undefined);
    if (run.runId) {
      requestReveal({
        tabId: revealedTabId,
        runId: run.runId,
      });
    }
  }
  function openTaskChat(
    hostId: HostId,
    execution: TaskExecution,
    title: string,
  ) {
    if (execution.topic || execution.automationId)
      openRun(hostId, execution, title);
    else openChat(hostId, execution.chatId, execution.agentId, title);
  }
  function openLinkedConversation(
    hostId: HostId,
    target: ConversationLinkAttrs,
    mode?: OpenConversationMode,
  ) {
    const host = registry.getHost(hostId);
    const data = host?.client.getQueryData<Overview>(["overview"]);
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
      hostId,
      chat.id,
      session.kind === "topic" ? session.id : undefined,
      target.runId || undefined,
      { mode, highlight },
    );
  }
  const showPlugin = useCallback(
    (id?: string) => {
      if (!isHub) prefetchPrimaryPage("plugins");
      setPluginTarget(id);
      setPage("plugins");
    },
    [isHub, setPage],
  );
  const showProviderSettings = useCallback(
    (id?: string, pluginId?: string) => {
      setProviderTarget({ id, pluginId });
      setPage("settings");
    },
    [setPage],
  );
  const showChannel = useCallback(
    (channel: string) =>
      showPlugin(channel === "feishu" ? "lever.feishu" : channel),
    [showPlugin],
  );
  function newChat(hostId: HostId, agentId: string, pane?: Pane) {
    const agentKey = agentAddressKey(hostId, agentId);
    const tabs = workspaceFor(agentKey)?.tabs ?? [];
    const hubId = chatHubTabId(agentKey);
    const existingHub = tabs.find(
      (item): item is Extract<WorkspaceTab, { kind: "chats" }> =>
        item.id === hubId && item.kind === "chats",
    );
    const hostOverview = overviewsByHost.get(hostId);
    const canonicalChat = hostOverview
      ? preferredMainChat(hostOverview, agentId)
      : undefined;
    const preferredChatId =
      canonicalChat?.id ??
      existingHub?.chatId ??
      hostOverview?.chats.find((chat) => chat.agentId === agentId)?.id;
    const tab: WorkspaceTab = {
      id: hubId,
      kind: "chats",
      title: t("workspace.chat"),
      chatMode: canonicalChat ? "chat" : "draft",
      ...(preferredChatId ? { chatId: preferredChatId } : {}),
      expandedTopicId: undefined,
    };
    openTab(
      tab,
      agentKey,
      primaryTabPane(tabs, hubId, existingHub ? undefined : pane),
      { mode: "keep" },
    );
    choose(agentKey);
    requestAnimationFrame(() =>
      document
        .getElementById(`panel-${encodeURIComponent(tab.id)}`)
        ?.querySelector<HTMLElement>('[role="textbox"]')
        ?.focus(),
    );
    return tab;
  }
  function openNewWorkspaceChat(agentKey: string) {
    const { hostId, agentId } = parseAgentAddress(agentKey);
    setPage("agents");
    newChat(hostId, agentId);
  }
  function finishDraft(
    agentKey: string,
    chatId: string,
    focus: boolean,
    fallbackPane?: Pane,
    sessionId?: string,
  ) {
    const { agentId } = parseAgentAddress(agentKey);
    const id = draftChatId(agentId);
    const tabs = workspaceFor(agentKey)?.tabs ?? [];
    if (tabs.some((tab) => tab.kind === "draft" && tab.id === id)) {
      const replacement: WorkspaceTab = sessionId
        ? {
            id: "topic:" + sessionId,
            kind: "topic",
            title: t("workspace.newChat"),
            topic: { chatId, sessionId },
          }
        : { id: chatId, kind: "chat", title: t("workspace.newChat") };
      replaceTab(id, replacement, agentKey, fallbackPane);
      if (focus) requestFocusComposer(replacement.id);
      if (lastConversation.current.get(agentKey) === id)
        lastConversation.current.set(agentKey, replacement.id);
      return;
    }
    const hubId = openChatInHub(agentKey, chatId, {
      chatMode: "chat",
      pane: fallbackPane,
      activatePane: focus,
      clearExpandedTopic: true,
    });
    updateChatHub(agentKey, { sendChatId: chatId });
    if (focus) requestFocusComposer(hubId);
    if (lastConversation.current.get(agentKey) === id)
      lastConversation.current.set(agentKey, hubId);
  }
  function composerTarget(preferred?: string) {
    const rawAgentId = selectedAddr?.agentId ?? "";
    const isConversation = (tab: WorkspaceTab) =>
      tab.kind === "chats" ||
      tab.kind === "chat" ||
      tab.kind === "topic" ||
      tab.kind === "draft";
    const source =
      preferred && !workspace.tabs.some((tab) => tab.id === preferred)
        ? selectedOverview?.conversations.find(
            (item) =>
              item.agentId === rawAgentId &&
              ("topic:" + item.id === preferred ||
                (item.kind === "main" && item.chatId === preferred)),
          )
        : undefined;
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
            chatMode: "chat",
            chatId:
              (selectedOverview
                ? preferredMainChat(selectedOverview, rawAgentId)?.id
                : undefined) ?? chats[0].id,
          } satisfies WorkspaceTab)
        : newChat(selectedHostId, rawAgentId));
    openTab(target, selected, undefined, {
      mode: target.kind === "chats" ? "keep" : "browse",
    });
    if (target.kind === "topic") return target.topic.sessionId;
    if (target.kind === "chats") {
      if (target.expandedTopicId) return target.expandedTopicId;
      if (
        target.chatMode === "draft" ||
        (target.chatMode === "all" &&
          hasAgentSessions(selectedOverview?.conversations, rawAgentId))
      ) return draftChatId(rawAgentId);
      return chats.find((chat) => chat.id === target.chatId)?.id ??
        (selectedOverview
          ? preferredMainChat(selectedOverview, rawAgentId)?.id
          : undefined) ??
        draftChatId(rawAgentId);
    }
    if (target.kind === "chat" && target.expandedTopicId)
      return target.expandedTopicId;
    return target.id;
  }
  function addToChat(reference: Reference) {
    insertIntoComposer(selectedHostId, {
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
      insertIntoComposer(selectedHostId, {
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
    insertIntoComposer(selectedHostId, {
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
  function addTerminalContext(context: TerminalChatContext, source?: string) {
    const composer = composerTarget(source);
    const id = crypto.randomUUID();
    if (context.kind === "file") {
      insertIntoComposer(selectedHostId, {
        kind: "files",
        composer,
        id,
        files: [context.file],
        prefillText: context.prefillText,
      });
      return;
    }
    insertIntoComposer(selectedHostId, {
      kind: "reference",
      composer,
      id,
      reference: context.reference,
      prefillText: context.prefillText,
    });
  }
  const insertIntoComposer = useCallback(
    (hostId: HostId, insertion: ComposerInsertion) => {
      setComposerInsertions((current) =>
        new Map(current).set(`${hostId}:${insertion.composer}`, insertion),
      );
    },
    [],
  );
  const insertQuote = useCallback(
    (hostId: HostId, composer: string, quote: MessageQuote) => {
      insertIntoComposer(hostId, {
        id: crypto.randomUUID(),
        composer,
        kind: "quote",
        quote,
      });
    },
    [insertIntoComposer],
  );
  function workspaceFor(agentKey: string) {
    return agentKey === selected ? workspace : workspaces[agentKey];
  }
  function companionPaneFor(ownerKey: string, sessionId?: string): Pane {
    const targetTabs = workspaceFor(ownerKey)?.tabs ?? [];
    const sourceTab =
      page === "agents" && ownerKey === selected
        ? ((sessionId
            ? targetTabs.find((tab) => tab.id === `topic:${sessionId}`)
            : undefined) ?? activeTab)
        : undefined;
    return companionPane(targetTabs, sourceTab ? paneOf(sourceTab) : undefined);
  }
  function conversationTabState(hostId: HostId, conversation: Conversation) {
    const target = workspaceFor(agentAddressKey(hostId, conversation.agentId));
    const sessionTabId = "topic:" + conversation.id;
    if (
      target?.previews?.main === sessionTabId ||
      target?.previews?.side === sessionTabId
    )
      return "preview";
    if (target?.tabs.some((tab) => tab.id === sessionTabId)) return "open";
    if (conversation.kind === "topic") return "closed";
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
    hostId: HostId,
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
    const agentKey = agentAddressKey(hostId, agentId);
    const id = `topic:${sessionId}`;
    const targetWorkspace = workspaceFor(agentKey);
    const targetTabs = targetWorkspace?.tabs ?? [];
    const detachedChat = targetTabs.find(
      (item) => item.kind === "chat" && item.id === chatId,
    );
    const revealsCanonical = isCanonicalMainChatForAgent(
      hostId,
      agentId,
      chatId,
    );
    const shouldRevealInChat = Boolean(
      revealInChat && (detachedChat || revealsCanonical),
    );
    const parentTabId = detachedChat ? chatId : chatHubTabId(agentKey);
    const { topicPane, chatPane } = resolveTopicPanes({
      tabs: targetTabs,
      chatId: parentTabId,
      topicTabId: id,
      preferredPane,
      activePane: targetWorkspace?.activePane,
      revealInChat: shouldRevealInChat,
    });
    if (shouldRevealInChat && chatPane) {
      const { comparisonId } = revealInChat!;
      if (detachedChat) {
        openTab(detachedChat, agentKey, chatPane, { activatePane: false });
      } else {
        openChatInHub(agentKey, chatId, {
          chatMode: "chat",
          pane: chatPane,
          activatePane: false,
          keepAggregateIfActive: true,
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
      agentKey,
      topicPane,
      { mode },
    );
    requestFocusComposer(id);
  }
  function openTopic(hostId: HostId, view: SessionView, quote?: MessageQuote) {
    const { session, root } = view;
    const host = registry.getHost(hostId);
    host?.client.setQueryData(["session", session.id, "info"], view);
    openTopicTab(
      hostId,
      session.chatId,
      session.id,
      session.agentId,
      session.title ||
        root?.input ||
        root?.quote?.text ||
        root?.attachments[0]?.name ||
        t("chat.topic"),
    );
    if (quote) insertQuote(hostId, session.id, quote);
  }
  function openComparisonTopic(hostId: HostId, session: Session) {
    const hostOverview = overviewsByHost.get(hostId);
    const chat = hostOverview?.chats.find((item) => item.id === session.chatId);
    const topic = hostOverview?.conversations.find(
      (item) => item.id === session.id,
    );
    openTopicTab(
      hostId,
      session.chatId,
      session.id,
      session.agentId,
      topic?.title || chat?.title || t("chat.topic"),
    );
    choose(agentAddressKey(hostId, session.agentId));
  }
  function locateComparison(
    hostId: HostId,
    origin: NonNullable<Session["comparison"]>,
    sourceSessionId?: string,
  ) {
    const hostOverview = overviewsByHost.get(hostId);
    const chat = hostOverview?.chats.find((item) => item.id === origin.chatId);
    if (!chat) return;
    const agentKey = agentAddressKey(hostId, chat.agentId);
    const tabs = workspaceFor(agentKey)?.tabs ?? [];
    const detached = tabs.find(
      (item) => item.kind === "chat" && item.id === chat.id,
    );
    const isCanonical = isCanonicalMainChatForAgent(
      hostId,
      chat.agentId,
      chat.id,
    );
    const useStandalone = Boolean(detached) || !isCanonical;
    const parentTabId = useStandalone ? chat.id : chatHubTabId(agentKey);
    const targetPane = locateChatPane({
      tabs,
      chatId: parentTabId,
      sourceTopicTabId: sourceSessionId
        ? `topic:${sourceSessionId}`
        : undefined,
    });
    if (useStandalone) {
      openTab(
        { id: chat.id, kind: "chat", title: displayChatTitle(chat, t) },
        agentKey,
        targetPane,
      );
    } else {
      openChatInHub(agentKey, chat.id, {
        chatMode: "chat",
        pane: targetPane,
        clearExpandedTopic: true,
      });
    }
    choose(agentKey);
    setPage("agents");
    requestFocusComposer(undefined);
    requestReveal({ tabId: parentTabId, comparisonId: origin.id });
  }
  function selectChatTopic(
    agentKey: string,
    tabId: string,
    topicId?: string,
    focusInput = !!topicId,
  ) {
    setChatTopic(agentKey, tabId, topicId);
    requestFocusComposer(focusInput ? tabId : undefined);
  }
  function openConversation(
    hostId: HostId,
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
    const host = registry.getHost(hostId);
    const data =
      host?.client.getQueryData<Overview>(["overview"]) ??
      overviewsByHost.get(hostId);
    const chat = data?.chats.find((item) => item.id === chatId);
    if (!chat) return undefined;
    const agentKey = agentAddressKey(hostId, chat.agentId);
    const target = workspaceFor(agentKey);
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
    const mainSession = topicId
      ? undefined
      : data?.conversations.find(
          (item) => item.chatId === chatId && item.kind === "main",
        );
    const targetSessionId = topicId ?? mainSession?.id;
    if (targetSessionId && host) {
      seedSessionInfoFromCache(host.client, chat.agentId, chatId, targetSessionId);
      if (host.capabilities.online) {
        prefetchTopic(targetSessionId, chatId, host.client);
      }
    }
    let openedTabId = chatHubTabId(agentKey);
    if (inlinePane && targetSessionId) {
      const detached = targetTabs.find(
        (item) =>
          item.kind === "chat" &&
          item.id === chatId &&
          paneOf(item) === inlinePane,
      );
      if (detached) {
        openTab(detached, agentKey, inlinePane);
        openedTabId = detached.id;
      } else {
        const hubChatId =
          canonicalChatIdForAgent(hostId, chat.agentId) ?? chatId;
        openedTabId = openChatInHub(agentKey, hubChatId, {
          chatMode: "chat",
          pane: inlinePane,
          keepAggregateIfActive: true,
        });
      }
      selectChatTopic(agentKey, openedTabId, targetSessionId);
      requestReveal(undefined);
    } else if (targetSessionId) {
      const conv = data?.conversations.find(
        (item) => item.id === targetSessionId,
      );
      const comparison = conv?.comparison;
      openedTabId = `topic:${targetSessionId}`;
      openTopicTab(
        hostId,
        chatId,
        targetSessionId,
        chat.agentId,
        conv?.kind === "main"
          ? displayChatTitle(chat, t)
          : conv?.title || displayChatTitle(chat, t) || t("chat.topic"),
        {
          pane,
          mode: tabMode,
          revealInChat:
            fromSidebar &&
            mode !== "other" &&
            conv &&
            (!comparison || comparison.chatId === chatId)
              ? { comparisonId: comparison?.id }
              : undefined,
        },
      );
    } else if (mode === "other") {
      openedTabId = chatId;
      openTab(
        { id: chatId, kind: "chat", title: displayChatTitle(chat, t) },
        agentKey,
        pane ?? "side",
        { mode: "keep" },
      );
    } else {
      const detached = targetTabs.find(
        (item) => item.kind === "chat" && item.id === chatId,
      );
      if (detached || !isCanonicalMainChatForAgent(hostId, chat.agentId, chatId)) {
        openedTabId = chatId;
        openTab(
          { id: chatId, kind: "chat", title: displayChatTitle(chat, t) },
          agentKey,
          detached ? paneOf(detached) : undefined,
          { mode: tabMode },
        );
        if (fromSidebar && !mode) setChatTopic(agentKey, chatId);
      } else {
        openedTabId = openChatInHub(agentKey, chatId, {
          chatMode: "chat",
          clearExpandedTopic: Boolean(
            (fromSidebar && !mode) || (runId && !topicId),
          ),
        });
      }
    }
    choose(agentKey);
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
      noteId,
      chatId,
      topicId,
      runId,
      requestId,
      nodeId,
      section,
      domain,
      itemId,
      scriptDecisionId,
      automationId,
      prAlertId,
    }: NotificationTarget) => {
      if (kind === "device-endorse") {
        deviceEndorsement.openDialog(requestId);
        return;
      }
      if (kind === "inbox") {
        const parsedDomain: AttentionDomain | undefined =
          domain === "agent" || domain === "automation" || domain === "works"
            ? domain
            : undefined;
        openAttentionInbox({
          hostId: nodeId || LOCAL_HOST_ID,
          itemId,
          requestId,
          scriptDecisionId,
          automationId,
          taskId,
          prAlertId,
          domain: parsedDomain,
        });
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
        showTasks(taskId, "card", nodeId || LOCAL_HOST_ID);
        return;
      }
      if (kind === "note" && noteId) {
        showTasks(noteId, "note", nodeId || LOCAL_HOST_ID);
        return;
      }
      if (!chatId) return;
      const targetHostId: HostId = nodeId || LOCAL_HOST_ID;
      const host = registry.getHost(targetHostId);
      if (!host) return;
      const data = host.client.getQueryData<Overview>(["overview"]);
      if (!data?.chats.some((chat) => chat.id === chatId)) {
        await registry.overviews.get(targetHostId)?.refetch();
      }
      openConversation(targetHostId, chatId, topicId, runId);
    },
  );
  const handleHubNavigate = useEffectEvent(
    async (target: HubNavigateTarget) => {
      const targetHostId: HostId = target.hostId ?? registry.defaultHost.id;
      const host = registry.getHost(targetHostId);
      if (target.openInbox) {
        openAttentionInbox({
          hostId: target.hostId,
          requestId: target.requestId,
          agentId: target.agentId,
        });
      } else if (target.closeInbox) {
        closeAttentionInbox();
      } else if (target.openCreate) {
        closeAttentionInbox();
        createDraftRef.current = target.createDraft;
        setCreate({
          nodeId: targetHostId === LOCAL_HOST_ID ? undefined : targetHostId,
          defaultAgent: agent,
        });
      } else if (target.newChat && target.agentId) {
        closeAttentionInbox();
        newChat(targetHostId, target.agentId, "main");
        setPage("agents");
      } else if (target.chatId && host) {
        closeAttentionInbox();
        const data = host.client.getQueryData<Overview>(["overview"]);
        if (!data?.chats.some((chat) => chat.id === target.chatId)) {
          await registry.overviews.get(targetHostId)?.refetch();
          if (lastHubNavigateKey.current !== target.key) return;
        }
        openConversation(
          targetHostId,
          target.chatId,
          target.topicId,
          target.runId,
        );
        if (innerWidth < 760) setSidebar(false);
      } else if (target.noteId) {
        closeAttentionInbox();
        showTasks(target.noteId, "note", targetHostId);
      } else if (target.agentId) {
        closeAttentionInbox();
        switchAgent(agentAddressKey(targetHostId, target.agentId));
        setPage("agents");
      }
      if (target.requestId && !target.openInbox) {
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
      hub?.onNavigateHandled?.(target.key);
    },
  );
  const lastHubNavigateKey = useRef<number | undefined>(undefined);
  const activeNavigateTarget = hub?.navigateTarget;
  useEffect(() => {
    const target = activeNavigateTarget;
    if (!target || !anyOverviewReady) return;
    const targetHostId = target.hostId ?? registry.defaultHost.id;
    const targetEntry = registry.overviews.get(targetHostId);
    if (!targetEntry?.isSuccess && !targetEntry?.data) return;
    if (lastHubNavigateKey.current === target.key) return;
    lastHubNavigateKey.current = target.key;
    void handleHubNavigate(target);
  }, [activeNavigateTarget, anyOverviewReady, registry]);
  useEffect(() => {
    if (!hasDesktopNotifications || !anyOverviewReady) return;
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
  }, [anyOverviewReady]);
  useEffect(() => {
    if (!anyOverviewReady) return;
    return subscribePopoutMainTargets((target) => {
      void openNotifiedConversation(target);
    });
  }, [anyOverviewReady]);
  function locateTopic(hostId: HostId, chatId: string, sessionId: string) {
    const hostOverview = overviewsByHost.get(hostId);
    const chat = hostOverview?.chats.find((item) => item.id === chatId);
    if (!chat) return;
    const agentKey = agentAddressKey(hostId, chat.agentId);
    const tabs = workspaceFor(agentKey)?.tabs ?? [];
    const detached = tabs.find(
      (item) => item.kind === "chat" && item.id === chatId,
    );
    const isCanonical = isCanonicalMainChatForAgent(
      hostId,
      chat.agentId,
      chatId,
    );
    const useStandalone = Boolean(detached) || !isCanonical;
    const parentTabId = useStandalone ? chatId : chatHubTabId(agentKey);
    const targetPane = locateChatPane({
      tabs,
      chatId: parentTabId,
      sourceTopicTabId: `topic:${sessionId}`,
    });
    if (useStandalone) {
      openTab(
        { id: chatId, kind: "chat", title: displayChatTitle(chat, t) },
        agentKey,
        targetPane,
      );
    } else {
      openChatInHub(agentKey, chatId, {
        chatMode: "chat",
        pane: targetPane,
        keepAggregateIfActive: true,
        clearExpandedTopic: true,
      });
    }
    choose(agentKey);
    setPage("agents");
    requestReveal({ tabId: parentTabId, topicId: sessionId });
  }
  function findInlineTopicTab(
    hostId: HostId,
    agentId: string,
    sessionId: string,
  ): Extract<WorkspaceTab, { kind: "chat" | "chats" }> | undefined {
    const agentKey = agentAddressKey(hostId, agentId);
    const targetWorkspace = workspaceFor(agentKey);
    if (!targetWorkspace) return undefined;
    const view = workspaceView(targetWorkspace, compactWorkbench);
    const hasAgentChats =
      overviewsByHost
        .get(hostId)
        ?.chats.some((item) => item.agentId === agentId) ?? false;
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
    agentKey: string,
  ) {
    openTab(tab, agentKey, paneOf(tab), { mode: "keep" });
    if (revealEntry?.tabId === tab.id) requestReveal(undefined);
    requestFocusComposer(tab.id);
  }
  function focusTopicComposer(hostId: HostId, view: SessionView) {
    const { session } = view;
    const agentKey = agentAddressKey(hostId, session.agentId);
    const inlineTab = findInlineTopicTab(hostId, session.agentId, session.id);
    if (inlineTab) {
      registry
        .getHost(hostId)
        ?.client.setQueryData(["session", session.id, "info"], view);
      focusInlineTopicTab(inlineTab, agentKey);
      return;
    }
    openTopic(hostId, view);
  }
  async function openFeedbackComposer(
    hostId: HostId,
    target: DiffFeedbackTarget,
  ): Promise<string> {
    const host = registry.getHost(hostId);
    if (!host) throw new Error(t("composer.sourceUnavailable"));
    const hostOverview = overviewsByHost.get(hostId);
    const hostActivity = activitiesByHost.get(hostId);
    if (target.sessionId) {
      const known = hostOverview?.conversations.find(
        (item) => item.id === target.sessionId,
      );
      if (known?.kind === "topic") {
        const inlineTab = findInlineTopicTab(hostId, known.agentId, known.id);
        if (inlineTab) {
          const agentKey = agentAddressKey(hostId, known.agentId);
          choose(agentKey);
          focusInlineTopicTab(inlineTab, agentKey);
          return known.id;
        }
      }
      const view = await host.client.fetchQuery(sessionQuery(target.sessionId));
      const { session } = view;
      choose(agentAddressKey(hostId, session.agentId));
      if (session.kind === "topic") focusTopicComposer(hostId, view);
      else {
        const chat = hostOverview?.chats.find(
          (item) => item.id === session.chatId,
        );
        if (!chat) throw new Error(t("composer.sourceUnavailable"));
        openChat(
          hostId,
          session.chatId,
          session.agentId,
          displayChatTitle(chat, t),
        );
      }
      return session.kind === "topic" ? session.id : session.chatId;
    }

    const agentKey = agentAddressKey(hostId, target.agentId);
    const targetWorkspace = workspaceFor(agentKey);
    const tabs = targetWorkspace?.tabs ?? [];
    const openChatForReply = (chatId: string) => {
      const draftId = draftChatId(target.agentId);
      if (chatId === draftId) {
        newChat(hostId, target.agentId, "main");
        return draftId;
      }
      const chat = hostOverview?.chats.find((item) => item.id === chatId);
      if (!chat) return undefined;
      const opened = openChat(
        hostId,
        chat.id,
        chat.agentId,
        displayChatTitle(chat, t),
      );
      if (opened.startsWith("topic:")) return opened.slice("topic:".length);
      if (opened === chatHubTabId(agentAddressKey(hostId, chat.agentId)))
        return draftChatId(chat.agentId);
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
        const view = await host.client.fetchQuery(
          sessionQuery(openConversationTab.topic.sessionId),
        );
        choose(agentAddressKey(hostId, view.session.agentId));
        openTopic(hostId, view);
        composerKey = view.session.id;
      } else if (openConversationTab?.kind === "chats") {
        const hasAgentChats =
          hostOverview?.chats.some((item) => item.agentId === target.agentId) ??
          false;
        if (
          openConversationTab.chatMode !== "draft" &&
          openConversationTab.expandedTopicId &&
          hasAgentChats
        ) {
          choose(agentKey);
          focusInlineTopicTab(openConversationTab, agentKey);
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
        choose(agentKey);
        focusInlineTopicTab(openConversationTab, agentKey);
        composerKey = openConversationTab.expandedTopicId;
      } else if (openConversationTab) {
        composerKey = openChatForReply(openConversationTab.id);
      }
    }
    if (!composerKey) {
      const hostOverview = overviewsByHost.get(hostId);
      const preferred = hostOverview
        ? preferredMainChat(hostOverview, target.agentId)
        : hostActivity
          ? preferredAgentChat(hostActivity.chats, target.agentId)
          : undefined;
      composerKey =
        (preferred && openChatForReply(preferred.id)) ||
        openChatForReply(draftChatId(target.agentId));
    }
    if (!composerKey) throw new Error(t("composer.sourceUnavailable"));
    return composerKey;
  }
  async function replyToDiff(
    hostId: HostId,
    target: DiffFeedbackTarget,
    content: JSONContent[],
  ) {
    try {
      const composerKey = await openFeedbackComposer(hostId, target);
      insertIntoComposer(hostId, {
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
    hostId: HostId,
    target: DiffFeedbackTarget,
  ): Promise<{ chatId?: string; workingCopyId?: string }> {
    const host = registry.getHost(hostId);
    const hostOverview = overviewsByHost.get(hostId);
    const hostActivity = activitiesByHost.get(hostId);
    const hostChats = hostOverview?.chats ?? [];
    const conversations = hostOverview?.conversations ?? [];
    const findRealChat = (id?: string) =>
      id
        ? hostChats.find(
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
      if (host) {
        const view = await host.client.fetchQuery(
          sessionQuery(target.sessionId),
        );
        return {
          chatId: view.session.chatId,
          workingCopyId: view.session.workingCopyId || undefined,
        };
      }
    }

    const explicitChat = findRealChat(target.chatId);
    if (explicitChat) {
      return {
        chatId: explicitChat.id,
        workingCopyId: findWorkingCopyForChat(explicitChat.id),
      };
    }

    const agentKey = agentAddressKey(hostId, target.agentId);
    const targetWorkspace = workspaceFor(agentKey);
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
      const chat = findRealChat(
        known?.chatId ?? openConversationTab.topic.chatId,
      );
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

    const preferred = hostOverview
      ? preferredMainChat(hostOverview, target.agentId)
      : preferredAgentChat(hostActivity?.chats ?? hostChats, target.agentId);
    return preferred
      ? {
          chatId: preferred.id,
          workingCopyId: findWorkingCopyForChat(preferred.id),
        }
      : {};
  }
  const runChangeAction = useEventCallback(
    async ({ target, text, mode, label }: ChangeActionDispatch) => {
      const hostId = selectedHostId;
      const host = selectedHost;
      try {
        if (isBackgroundTopicMode(mode)) {
          const quiet = mode === "silent_topic";
          const destination = await resolveBackgroundTopicTarget(
            hostId,
            target,
          );
          const run = await host.api<Run>("/messages", {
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
          void host.client.invalidateQueries({ queryKey: ["overview"] });
          const openCreatedTopic = () => {
            if (!run.sessionId) return;
            void host.client
              .fetchQuery(sessionQuery(run.sessionId))
              .then((view) => {
                setPage("agents");
                choose(agentAddressKey(hostId, view.session.agentId));
                openTopic(hostId, view);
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
        const composerKey = await openFeedbackComposer(hostId, target);
        setPage("agents");
        insertIntoComposer(hostId, {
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
  const startForward = useEventCallback(
    (hostId: HostId, message: MessageQuote) => {
      setForward({ hostId, message });
    },
  );
  const handleForwarded = useEventCallback((result: ForwardMessageResult) => {
    const targetHostId = result.hostId ?? selectedHostId;
    const targetHost = registry.getHost(targetHostId);
    const openForwardedTarget = () => {
      if (result.mode === "topic" && result.run.sessionId) {
        const targetKey = agentAddressKey(targetHostId, result.agentId);
        if (targetHost) {
          void targetHost.client
            .fetchQuery(sessionQuery(result.run.sessionId))
            .then((view) => {
              setPage("agents");
              choose(
                agentAddressKey(
                  targetHostId,
                  view.session.agentId || result.agentId,
                ),
              );
              openTopic(targetHostId, view);
            })
            .catch(() => {
              setPage("agents");
              choose(targetKey);
              openTopicTab(
                targetHostId,
                result.run.chatId,
                result.run.sessionId,
                result.agentId,
                t("chat.topic"),
              );
            });
        }
        return;
      }
      const latestOverview = targetHost?.client.getQueryData<Overview>([
        "overview",
      ]);
      const targetChat = latestOverview?.chats.find(
        (item) => item.id === result.run.chatId,
      );
      openChat(
        targetHostId,
        result.run.chatId,
        result.agentId,
        targetChat ? displayChatTitle(targetChat, t) : result.agentName,
      );
    };
    setForward(undefined);
    const isTopic = result.mode === "topic";
    toast(
      t(isTopic ? "chat.forwardedTopic" : "chat.forwardedMain", {
        agent: result.agentName,
      }),
      {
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
        selectedOverview?.changeActionSettings ??
        shellOverviewData?.changeActionSettings ??
        defaultChangeActionSettings,
      runAction: (dispatch: ChangeActionDispatch) => {
        void runChangeAction(dispatch);
      },
      openManager:
        selectedHost.isRemote || isHub ? undefined : openChangeActionsManager,
    }),
    [
      selectedHost.isRemote,
      isHub,
      selectedOverview?.changeActionSettings,
      shellOverviewData?.changeActionSettings,
      openChangeActionsManager,
      runChangeAction,
    ],
  );
  const localAgents = shellOverviewData?.agents ?? noAgents;
  const changeActionsDialogAgent = changeActionsDialog.agentId
    ? localAgents.find((item) => item.id === changeActionsDialog.agentId)
    : undefined;
  const changeActionsDialogProject = changeActionsDialogAgent?.profile.projectId
    ? (shellOverviewData?.projects ?? []).find(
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
      const { agentId: agentKey, tab } = entry;
      if (tab.kind !== "terminal" || pending.has(tab.id)) continue;
      pending.add(tab.id);
      setClosingTerminals(new Set(pending));
      const { hostId, agentId: rawAgentId } = parseAgentAddress(agentKey);
      const targetHost = registry.getHost(hostId);
      const closePromise = targetHost
        ? closeTerminals(
            rawAgentId,
            tab.sessionId,
            terminalLeaves(tab.terminalLayout ?? defaultTerminalLayout(tab.id)).map(
              (pane) => pane.id,
            ),
            targetHost.client,
          )
        : Promise.resolve();
      void closePromise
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
    let entry: (typeof closedTabs.current)[number] | undefined;
    while ((entry = closedTabs.current.shift())) {
      const { agentId: agentKey, tab } = entry;
      if (tab.kind === "shared") {
        if (workspaces[agentKey]?.tabs.some((item) => item.id === tab.id))
          continue;
        openTab(tab, agentKey, paneOf(tab), { mode: "keep" });
        choose(agentKey);
        focusWorkspaceTab(tab.id);
        return;
      }
      const { hostId, agentId: rawAgentId } = parseAgentAddress(agentKey);
      const data = overviewsByHost.get(hostId);
      if (!data) continue;
      const target = data.agents.find((item) => item.id === rawAgentId);
      if (!target || (target.archived && agentKey !== selected)) continue;
      if (workspaces[agentKey]?.tabs.some((item) => item.id === tab.id))
        continue;
      if (tab.kind === "chat" && !data.chats.some((chat) => chat.id === tab.id))
        continue;
      if (
        tab.kind === "chats" &&
        target.archived &&
        !data.chats.some((chat) => chat.agentId === rawAgentId)
      )
        continue;
      if (tab.kind === "draft" && target.archived) continue;
      if (
        tab.kind === "topic" &&
        !data.conversations.some(
          (conversation) => conversation.id === tab.topic.sessionId,
        )
      )
        continue;
      openTab(tab, agentKey, paneOf(tab), { mode: "keep" });
      choose(agentKey);
      focusWorkspaceTab(tab.id);
      return;
    }
  }

  const openSettings = () => setPage("settings");
  const toggleAgentSidebar = () => setSidebar((open) => !open);
  const canUseAgentActions = anyOverviewReady && page === "agents";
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
    if (selectedAllowedTools && !selectedAllowedTools.includes(tool)) return;
    if (!isHub) {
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
      openTab(existing ?? baseTab, selected, pane);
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
    openTab(existing ?? created, selected, pane);
    if (tool === "terminal" && focus) {
      requestAnimationFrame(() => resolveTerminalHandle(pane)?.focus());
    }
  }

  function openNewTerminalTab() {
    if (!agent) return;
    if (selectedAllowedTools && !selectedAllowedTools.includes("terminal"))
      return;
    const created = contextualTool(toolTab("terminal"), activeTab);
    const pane = companionPane(workspace.tabs);
    openTab(created, selected, pane);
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
          } else if (anyOverviewReady) {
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
          (!selectedAllowedTools || selectedAllowedTools.includes("diff")),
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
            setTasksOpened(true);
            setPage("tasks");
            return true;
          case "goAutomations":
            setPage("automations");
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
            if (!anyOverviewReady) return;
            showWorkspaceSearch({
              type:
                command === "quickSearch" ? quickSearchType(searchTab) : "all",
            });
            return true;
          case "commandPalette":
            if (!anyOverviewReady) return;
            showWorkspaceSearch({ type: "command" });
            return true;
          case "pickSpeed":
          case "pickDirectory":
          case "runAutomation":
          case "pickTheme":
          case "pickChatWidth":
          case "pickChatFontSize":
            if (!anyOverviewReady) return;
            if (command === "runAutomation" && isHub) return;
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
            if (!agent.archived) openNewWorkspaceChat(selected);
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
      if (!anyOverviewReady || !hasWorkspace) return;
      const number = isDesktop ? tabNumber(shortcut) : undefined;
      if (!number) return;
      return switchPaneTab(1, number);
    },
    true,
    { allowWhenPaletteOpen: true },
  );

  function openFile(
    hostId: HostId,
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
    const agentKey = agentAddressKey(hostId, source.id);
    openTab(
      {
        id,
        sessionId: file.source ? undefined : source.sessionId,
        workingCopyId: file.source ? undefined : source.workingCopyId,
        kind: "files",
        title: selectionTitle(file),
        file: {
          ...file,
          location: file.location && { ...file.location },
        },
      },
      agentKey,
      pane,
    );
    return id;
  }
  function openChatFile(
    hostId: HostId,
    file: FileSelection & { source?: SkillFileSource | HostFileSource },
    source: AgentFileSource,
    pane?: Pane,
  ) {
    const agentKey = agentAddressKey(hostId, source.id);
    const resolvedPane = pane ?? companionPaneFor(agentKey, source.sessionId);
    if (agentKey !== selected) choose(agentKey);
    const id = openFile(hostId, file, source, resolvedPane);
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
    hostId: HostId,
    reference: Reference,
    { sessionId, workingCopyId }: ReferenceScope,
  ) {
    const host = registry.getHost(hostId);
    if (!host) return;
    const hostOverview = overviewsByHost.get(hostId);
    const session = sessionId
      ? (await host.client.ensureQueryData(sessionQuery(sessionId))).session
      : undefined;
    const owner = session
      ? hostOverview?.agents.find((item) => item.id === session.agentId)
      : hostId === selectedHostId
        ? agent
        : undefined;
    if (!owner) return;
    const params = new URLSearchParams({
      agentId: owner.id,
      provider: reference.provider ?? "",
      name: reference.name,
      path: reference.path,
      ...scopeParams(sessionId, workingCopyId),
    });
    try {
      const skill = await host.api<Skill>(`/skills/reference?${params}`);
      const file = skillEntryTarget(
        skill,
        sessionId || workingCopyId
          ? { agentId: owner.id, sessionId, workingCopyId }
          : undefined,
      );
      const id = `files:skill:${skill.id}`;
      const ownerKey = agentAddressKey(hostId, owner.id);
      openTab(
        { id, kind: "files", title: skill.name, file },
        ownerKey,
        companionPaneFor(ownerKey, sessionId),
      );
      if (ownerKey !== selected) choose(ownerKey);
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
  const stableLocateTaskHost = useEventCallback((id: string, hostId: HostId) =>
    showTasks(id, "task", hostId),
  );
  const stableOpenChatFile = useEventCallback(openChatFile);
  const stableOpenComparisonTopic = useEventCallback(openComparisonTopic);
  const stableOpenRun = useEventCallback(openRun);
  const stableOpenAgentProfile = useEventCallback(
    (hostId: HostId, rawAgentId: string) =>
      openAgentProfile(agentAddressKey(hostId, rawAgentId)),
  );
  const stableOpenTopic = useEventCallback(openTopic);
  const stableOpenChat = useEventCallback(openChat);
  const stableSelectChatTopic = useEventCallback(selectChatTopic);
  const stableClearTopic = useEventCallback(
    (
      hostId: HostId,
      sessionId: string,
      unreadSequence: number,
      title: string,
    ) => {
      recentState.clearConversations(hostId, [
        { id: sessionId, unreadSequence },
      ]);
      toast(t("chat.topicClearedToast", { title }), {
        action: {
          label: t("agents.autoClearUndo"),
          onClick: () => recentState.restoreConversation(hostId, sessionId),
        },
      });
    },
  );
  const stableRestoreTopic = useEventCallback(
    (hostId: HostId, sessionId: string, title: string) => {
      recentState.restoreConversation(hostId, sessionId);
      toast(t("chat.topicRestoredToast", { title }));
    },
  );
  const stableOpenTopicTool = useEventCallback(
    (
      ownerKey: string,
      sourceId: string,
      sessionId: string,
      kind: "files" | "diff" | "terminal",
    ) => {
      const source = workspaceFor(ownerKey)?.tabs.find(
        (tab) => tab.id === sourceId,
      );
      openTab(
        toolTab(kind, sessionId),
        ownerKey,
        source && paneOf(source) === "side" ? "main" : "side",
      );
    },
  );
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
  const stableNewChatByKey = useEventCallback((agentKey: string, pane?: Pane) => {
    const { hostId, agentId } = parseAgentAddress(agentKey);
    return newChat(hostId, agentId, pane);
  });
  const stableFinishDraft = useEventCallback(finishDraft);
  const stableSearchHistoryMessages = useEventCallback(
    (agentKey: string, trigger: HTMLElement | null) =>
      showWorkspaceSearch({
        type: "message",
        scope: `agent:${agentKey}`,
        trigger,
      }),
  );
  const stablePrefetchHistoryChat = useEventCallback(
    (hostId: HostId, cid: string) => {
      const host = registry.getHost(hostId);
      if (host) {
        prefetchConversation({ id: cid, kind: "chat", title: "" }, host.client);
      }
    },
  );
  const stableFocusPane = useEventCallback(focusPane);
  const stableUpdateTerminalLayout = useEventCallback(updateTerminalLayout);
  const stableOpenTerminalPreview = useEventCallback(openTerminalPreview);
  const stableSendTerminalContext = useEventCallback(addTerminalContext);
  const stableCreateTerminal = useEventCallback(
    (sessionId: string | undefined, agentKey: string, pane: Pane) =>
      openTab(toolTab("terminal", sessionId), agentKey, pane),
  );
  const stableCloseWorkspaceTab = useEventCallback(closeWorkspaceTab);
  const openTopicPanelTool = useEventCallback(
    (
      hostId: HostId,
      kind: "files" | "diff" | "terminal",
      sessionId: string,
      rawAgentId: string,
    ) => {
      const agentKey = agentAddressKey(hostId, rawAgentId);
      const tab = workspaceFor(agentKey)?.tabs.find(
        (item) => item.id === `topic:${sessionId}`,
      );
      openTab(
        toolTab(kind, sessionId),
        agentKey,
        tab && paneOf(tab) === "side" ? "main" : "side",
      );
    },
  );
  const locateTopicSession = useEventCallback(
    (hostId: HostId, session: Session) => {
      if (session.taskId && registry.getHost(hostId)?.capabilities.works)
        showTasks(session.taskId, "task", hostId);
      else if (session.comparison)
        locateComparison(hostId, session.comparison, session.id);
      else locateTopic(hostId, session.chatId, session.id);
    },
  );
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
    if (tab) prefetchConversation(tab, selectedHost.client);
  });
  const toolOpenFile = useEventCallback(openFile);
  const toolFeedback = useEventCallback(replyToDiff);
  const toolReference = useEventCallback(
    (hostId: HostId, view: SessionView, reference: Reference) => {
      if (!view.root) return;
      focusTopicComposer(hostId, view);
      insertIntoComposer(hostId, {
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
      hostId: HostId,
      { path }: Reference,
      { sessionId, workingCopyId }: ReferenceScope,
    ) => {
      const host = registry.getHost(hostId);
      if (!host) return;
      const hostOverview = overviewsByHost.get(hostId);
      try {
        const session = sessionId
          ? (await host.client.ensureQueryData(sessionQuery(sessionId))).session
          : undefined;
        const owner = session
          ? hostOverview?.agents.find((item) => item.id === session.agentId)
          : hostId === selectedHostId
            ? agent
            : undefined;
        if (!owner) return;
        const ownerKey = agentAddressKey(hostId, owner.id);
        const pane = companionPaneFor(ownerKey, sessionId);
        const copies =
          !sessionId && workingCopyId
            ? await host.client.ensureQueryData(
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
            hostId,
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
    async (hostId: HostId, ref: Reference, scope: ReferenceScope) => {
      if (ref.kind === "skill") return openSkill(hostId, ref, scope);
      if (!ref.id) return;
      if (ref.kind === "externalContext") {
        setExternalResourceRef(ref);
        return;
      }
      const hostOverview = overviewsByHost.get(hostId);
      if (ref.kind === "chat" || ref.kind === "topic") {
        const session = hostOverview?.conversations.find(
          ({ id }) => id === ref.id,
        );
        if (session)
          openConversation(
            hostId,
            session.chatId,
            ref.kind === "topic" ? session.id : undefined,
          );
        else toast.info(t("composer.sourceUnavailable"));
      } else if (ref.kind === "agent") {
        if (hostOverview?.agents.some(({ id }) => id === ref.id)) {
          openAgentProfile(agentAddressKey(hostId, ref.id));
          setPage("agents");
        } else toast.info(t("composer.sourceUnavailable"));
      } else showTasks(ref.id, ref.kind === "note" ? "note" : "card", hostId);
    },
  );
  const addReference =
    agent && !agent.archived ? addReferenceToChat : undefined;
  const handleHostReply = useCallback(
    (hostId: HostId, composer: string, content: JSONContent[]) =>
      insertIntoComposer(hostId, {
        id: crypto.randomUUID(),
        composer,
        kind: "reply",
        content,
      }),
    [insertIntoComposer],
  );
  const handleHostEdit = useCallback(
    (hostId: HostId, composer: string, run: Run) =>
      insertIntoComposer(hostId, {
        id: crypto.randomUUID(),
        composer,
        kind: "edit",
        run,
      }),
    [insertIntoComposer],
  );
  const handleHostFillText = useCallback(
    (hostId: HostId, composer: string, text: string) =>
      insertIntoComposer(hostId, {
        id: crypto.randomUUID(),
        composer,
        kind: "quickAction",
        text,
        mode: "fill",
      }),
    [insertIntoComposer],
  );
  const handleHostInserted = useCallback(
    (hostId: HostId, composer: string, id: string) =>
      setComposerInsertions((current) => {
        const key = `${hostId}:${composer}`;
        if (current.get(key)?.id !== id) return current;
        const next = new Map(current);
        next.delete(key);
        return next;
      }),
    [],
  );
  const shellInsertions = useMemo(() => {
    const prefix = `${shellHost.id}:`;
    const scoped = new Map<string, ComposerInsertion>();
    for (const [key, value] of composerInsertions) {
      if (key.startsWith(prefix)) scoped.set(key.slice(prefix.length), value);
    }
    return scoped;
  }, [composerInsertions, shellHost.id]);
  const sendNoteToComposer = useEventCallback(
    (payload: SendNoteDraftToComposerPayload) => {
      const targetHostId = payload.hostId ?? selectedHostId;
      const targetHost = registry.getHost(targetHostId);
      const data =
        targetHost?.client.getQueryData<Overview>(["overview"]) ??
        overviewsByHost.get(targetHostId);

      if (page === "agents" && targetHostId === selectedHostId && selected) {
        const targetComposer = composerTarget();
        if (targetComposer) {
          insertIntoComposer(targetHostId, {
            id: crypto.randomUUID(),
            composer: targetComposer,
            kind: "draft",
            content: payload.content,
            sourceNoteDraft: payload.sourceNoteDraft,
            assets: payload.assets,
          });
          return;
        }
      }

      if (payload.sourceSessionId && data) {
        const conv = data.conversations.find(
          (item) => item.id === payload.sourceSessionId,
        );
        if (conv) {
          void openFeedbackComposer(targetHostId, {
            agentId: conv.agentId,
            sessionId: conv.id,
          })
            .then((composerKey) => {
              setPage("agents");
              insertIntoComposer(targetHostId, {
                id: crypto.randomUUID(),
                composer: composerKey,
                kind: "draft",
                content: payload.content,
                sourceNoteDraft: payload.sourceNoteDraft,
                assets: payload.assets,
              });
            })
            .catch(() => {
              toast.info(t("composer.sourceUnavailable"));
            });
          return;
        }
      }

      const selectedRawAgentId = selected
        ? parseAgentAddress(selected).agentId
        : "";
      const fallbackAgent =
        (targetHostId === selectedHostId &&
          data?.agents.find(
            (item) => !item.archived && item.id === selectedRawAgentId,
          )) ||
        data?.agents.find((item) => !item.archived);
      if (!fallbackAgent) {
        toast.info(t("composer.sourceUnavailable"));
        return;
      }
      void openFeedbackComposer(targetHostId, { agentId: fallbackAgent.id })
        .then((composerKey) => {
          setPage("agents");
          insertIntoComposer(targetHostId, {
            id: crypto.randomUUID(),
            composer: composerKey,
            kind: "draft",
            content: payload.content,
            sourceNoteDraft: payload.sourceNoteDraft,
            assets: payload.assets,
          });
        })
        .catch(() => {
          toast.info(t("composer.sourceUnavailable"));
        });
    },
  );
  const composer = useMemo<NonNullable<ContextType<typeof ComposerContext>>>(
    () => ({
      addToChat: addReference,
      sendNoteToComposer,
      openReference: (ref, scope, hostId = shellHost.id) =>
        openReference(hostId, ref, scope),
      openFileReference: openFileReference
        ? (ref, scope, hostId = shellHost.id) =>
            openFileReference(hostId, ref, scope)
        : undefined,
      openRuntimeSettings: showProviderSettings,
      quote: (target, quote, hostId = shellHost.id) =>
        insertQuote(hostId, target, quote),
      reply: (target, content, hostId = shellHost.id) =>
        handleHostReply(hostId, target, content),
      edit: (target, run, hostId = shellHost.id) =>
        handleHostEdit(hostId, target, run),
      fillText: (target, text) => handleHostFillText(shellHost.id, target, text),
      insertions: shellInsertions,
      getInsertion: (hostId, target) =>
        composerInsertions.get(`${hostId}:${target}`),
      inserted: (target, id, hostId = shellHost.id) =>
        handleHostInserted(hostId, target, id),
    }),
    [
      addReference,
      sendNoteToComposer,
      composerInsertions,
      openReference,
      openFileReference,
      showProviderSettings,
      insertQuote,
      handleHostReply,
      handleHostEdit,
      handleHostFillText,
      shellInsertions,
      handleHostInserted,
      shellHost.id,
    ],
  );
  const openTurnChanges = useEventCallback(
    (selection: TurnSelection, owner: string) => {
      const targetAgentKey =
        page === "automations" ? agentAddressKey(shellHost.id, owner) : selected;
      const pane = companionPaneFor(targetAgentKey, selection.sessionId);
      if (page === "automations") {
        if (selected !== targetAgentKey) choose(targetAgentKey);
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
        targetAgentKey,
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
      selected,
      existing ? paneOf(existing) : companionPane(workspace.tabs),
    );
  });
  const gitStatus =
    gitAgent && canOpenDiff ? (
      <HostProvider host={selectedHost}>
        <GitStatusControl
          key={JSON.stringify([selectedHostId, gitAgent.id, gitSessionId])}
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
      </HostProvider>
    ) : undefined;

  function openAgentChat(hostId: HostId, target: Agent) {
    const agentKey = agentAddressKey(hostId, target.id);
    const hostOverview = overviewsByHost.get(hostId);
    if (agentKey === secretaryEntry?.key) {
      if (masterChat) {
        openChatInHub(agentKey, masterChat.id, {
          chatMode: "chat",
          clearExpandedTopic: true,
        });
        choose(agentKey);
      } else {
        newChat(hostId, target.id, "main");
      }
      return;
    }
    const canonicalChat = hostOverview
      ? preferredMainChat(hostOverview, target.id)
      : undefined;
    if (canonicalChat) {
      openChatInHub(agentKey, canonicalChat.id, {
        chatMode: "chat",
        clearExpandedTopic: true,
      });
      choose(agentKey);
    } else if (!target.archived) {
      newChat(hostId, target.id, "main");
    } else {
      choose(agentKey);
    }
  }

  function openPluginWorkspaceTab(
    pluginId: string,
    viewId: string,
    targetAgentKey?: string,
  ) {
    const descriptor = pluginViews.byKey.get(pluginViewKey(pluginId, viewId));
    if (!descriptor || descriptor.view.surface !== "workspaceTab") return;
    const ownerId =
      targetAgentKey ||
      (selected && !selectedHost.isRemote ? selected : undefined) ||
      localAgents.find((item) => !item.archived)?.id ||
      localAgents[0]?.id;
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

  function composeAgentDraft(
    hostId: HostId,
    {
      agentId,
      chatId,
      mode,
      text,
    }: {
      agentId: string;
      chatId?: string;
      mode?: "chat" | "topic";
      text: string;
    },
  ) {
    const host = registry.getHost(hostId);
    const hostOverview = overviewsByHost.get(hostId);
    const hostAgents = hostOverview?.agents ?? noAgents;
    const hostChats = hostOverview?.chats ?? noChats;
    const target = hostAgents.find((item) => item.id === agentId);
    if (!host || !target || target.archived) {
      toast.error(t("plugins.views.agentUnavailable"));
      return;
    }
    const existingChat =
      (chatId
        ? hostChats.find(
            (item) => item.id === chatId && item.agentId === agentId,
          )
        : undefined) ??
      (hostOverview ? preferredMainChat(hostOverview, agentId) : undefined);
    const draftKey = existingChat ? existingChat.id : draftChatId(agentId);
    saveComposerDraft(host.draftPrefix + draftKey, {
      content: textPrompt(text),
      topic: mode === "topic",
      files: [],
      quote: null,
    });
    if (existingChat) {
      const openedId = openChat(
        hostId,
        existingChat.id,
        agentId,
        displayChatTitle(existingChat, t),
      );
      requestFocusComposer(openedId);
    } else {
      const draftTab = newChat(hostId, agentId, "main");
      choose(agentAddressKey(hostId, agentId));
      setPage("agents");
      requestFocusComposer(draftTab.id);
    }
  }

  const shellChats = shellOverviewData?.chats ?? noChats;
  const pluginBridgeHost: PluginBridgeHostActions = {
    agents: localAgents,
    chats: shellChats,
    conversations: shellOverviewData?.conversations ?? [],
    onCompose: (input) => composeAgentDraft(shellHost.id, input),
    onSend: async ({ agentId, chatId, mode, text, commandId }) => {
      const target = localAgents.find((item) => item.id === agentId);
      if (!target || target.archived) {
        throw new Error(t("plugins.views.agentUnavailable"));
      }
      const targetChatId =
        (chatId
          ? shellChats.find(
              (item) => item.id === chatId && item.agentId === agentId,
            )?.id
          : undefined) ??
        (shellOverviewData
          ? preferredMainChat(shellOverviewData, agentId)?.id
          : undefined);
      const run = await shellHost.api<Run>(
        "/messages",
        {
          commandId: commandId || crypto.randomUUID(),
          chatId: targetChatId ?? "",
          ...(targetChatId ? {} : { agentId }),
          operation: mode === "topic" ? "topic" : "main",
          ...(mode === "topic" ? {} : { delivery: "queue" }),
          text,
        },
        "POST",
      );
      return {
        chatId: run.chatId || targetChatId || "",
        runId: run.id,
        sessionId: run.sessionId,
      };
    },
    onNavigate: (target) => {
      switch (target.target) {
        case "agent": {
          const item = localAgents.find((entry) => entry.id === target.agentId);
          if (!item) return;
          openAgentChat(shellHost.id, item);
          setPage("agents");
          return;
        }
        case "chat": {
          openChat(shellHost.id, target.chatId, target.agentId, "");
          return;
        }
        case "topic": {
          openTopicTab(
            shellHost.id,
            target.chatId,
            target.sessionId,
            target.agentId,
            "",
          );
          choose(agentAddressKey(shellHost.id, target.agentId));
          setPage("agents");
          return;
        }
        case "task": {
          showTasks(target.taskId);
          return;
        }
        case "file": {
          const owner = localAgents.find(
            (entry) => entry.id === target.agentId,
          );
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
          const ownerKey = agentAddressKey(shellHost.id, owner.id);
          openChatFile(
            shellHost.id,
            { root, path: target.path },
            { kind: "agent", id: owner.id },
            companionPane(workspaceFor(ownerKey)?.tabs ?? []),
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

  const handleCreateAgent = useMemo(() => {
    const singleScoped = agentHostScope.singleActiveHost;
    const filteredRemote = singleScoped?.isRemote ? singleScoped : undefined;
    if (hub) {
      const targetNodeId =
        (filteredRemote?.capabilities.canManage ? filteredRemote.id : undefined) ??
        (selectedHost.isRemote && selectedHost.capabilities.canManage
          ? selectedHost.id
          : undefined) ??
        adminNodes[0]?.nodeId;
      return targetNodeId
        ? () => setCreate({ nodeId: targetNodeId })
        : undefined;
    }
    return () => {
      const targetNodeId =
        singleScoped && !singleScoped.isRemote
          ? undefined
          : filteredRemote?.capabilities.canManage
            ? filteredRemote.id
            : selectedHost.isRemote && selectedHost.capabilities.canManage
              ? selectedHost.id
              : needsConnection && adminNodes.length
                ? adminNodes[0]?.nodeId
                : undefined;
      setCreate({
        defaultAgent: !selectedHost.isRemote ? agent : localAgents[0],
        nodeId: targetNodeId,
      });
    };
  }, [
    hub,
    agentHostScope.singleActiveHost,
    selectedHost,
    adminNodes,
    needsConnection,
    agent,
    localAgents,
  ]);

  function renderInboxOrigin(originTarget: InboxOriginTarget) {
    const canRead =
      page === "agents" &&
      attentionOpen &&
      !shellOverviewData?.permissionSettings?.needsSetup;
    const targetHost = registry.getHost(originTarget.hostId);
    if (!targetHost) return null;
    const targetOverview = overviewsByHost.get(targetHost.id);
    const targetAgents = targetOverview?.agents ?? noAgents;
    const targetChats = targetOverview?.chats ?? noChats;
    const targetAgent =
      originTarget.agent ??
      (originTarget.agentId
        ? targetAgents.find((a) => a.id === originTarget.agentId)
        : undefined);
    const targetReadCursors =
      readState.cursorsByHost.get(targetHost.id) ?? emptyReadCursors;
    const targetRecent = recentState.forHost(targetHost.id);

    if (!targetAgent) return null;
    const topicConv = targetOverview?.conversations.find(
      (c) => c.id === originTarget.sessionId,
    );
    const originChatId =
      originTarget.chatId ||
      (targetOverview
        ? preferredMainChat(targetOverview, targetAgent.id)?.id
        : undefined) ||
      preferredAgentChat(targetChats, targetAgent.id)?.id ||
      "";
    const mainConv = originChatId
      ? targetOverview?.conversations.find(
          (c) => c.chatId === originChatId && c.kind === "main",
        )
      : undefined;
    const preview = {
      hostId: targetHost.id,
      agent: targetAgent,
      positions: originPositionsRef.current,
      visible: canRead,
      enabled: page === "agents" && attentionOpen,
      focusedPane: canRead,
      focus: 0,
      onFocused: onComposerFocused,
      onFindHandled,
      onForwardHost: startForward,
      onReadHost: markRead,
      onOpenFileHost: (hid, file, src, pane) => {
        closeAttentionInbox();
        stableOpenChatFile(hid, file, src, pane);
      },
      onOpenRunHost: (hid, run, title) => {
        closeAttentionInbox();
        // A preview has no workspace pane to open a companion in.
        stableOpenRun(hid, run, title);
      },
      onOpenAgentHost: (hid, id) => {
        closeAttentionInbox();
        stableOpenAgentProfile(hid, id);
      },
      onOpenAutomation: targetHost.capabilities.automations
        ? (id) => {
            closeAttentionInbox();
            openAutomation(id, targetHost.id);
          }
        : undefined,
      onOpenTopicHost: (hid, view, quote) => {
        closeAttentionInbox();
        choose(agentAddressKey(hid, view.session.agentId));
        stableOpenTopic(hid, view, quote);
      },
      onLocateChannel: (channel) => {
        closeAttentionInbox();
        showChannel(channel);
      },
    } satisfies Partial<ComponentProps<typeof HostTopicPanel>>;
    return (
      <HostProvider
        key={`inbox-origin:${targetHost.id}:${originTarget.sessionId || originChatId}`}
        host={targetHost}
      >
        <HostComposerProvider
          hostId={targetHost.id}
          base={composer}
          allInsertions={composerInsertions}
          onQuote={insertQuote}
          onReply={handleHostReply}
          onEdit={handleHostEdit}
          onFillText={handleHostFillText}
          onInserted={handleHostInserted}
          onOpenReference={openReference}
          onOpenFileReference={openFileReference}
        >
          <div
            className="tab-panel"
            data-clip-host={targetHost.id}
            data-visible="true"
            data-conversation="true"
          >
            {originTarget.chatId &&
            originTarget.sessionId &&
            originTarget.topicId ? (
              <HostTopicPanel
                {...preview}
                onOpenToolHost={(hid, kind, sid, aid) => {
                  closeAttentionInbox();
                  choose(agentAddressKey(hid, aid));
                  openTopicPanelTool(hid, kind, sid, aid);
                }}
                chatId={originTarget.chatId}
                sessionId={originTarget.sessionId}
                findRequestKey={0}
                lastReadCursor={targetReadCursors[originTarget.sessionId] ?? 0}
                unreadSequence={topicConv?.unreadSequence ?? 0}
                onLocateHost={(hid, sess) => {
                  closeAttentionInbox();
                  locateTopicSession(hid, sess);
                }}
              />
            ) : originChatId ? (
              <HubChatPanel
                {...preview}
                isHub={false}
                ownerAgentId={agentAddressKey(targetHost.id, targetAgent.id)}
                pane="main"
                canSplit={false}
                onUpdateHub={stableUpdateChatHub}
                onDetach={stableDetachChat}
                onCreateChat={stableNewChatByKey}
                onDraftCreated={stableFinishDraft}
                onSearchHistoryMessages={stableSearchHistoryMessages}
                onPrefetchHistoryChat={stablePrefetchHistoryChat}
                onOpenComparisonTopicHost={(hid, sess) => {
                  closeAttentionInbox();
                  stableOpenComparisonTopic(hid, sess);
                }}
                onSelectTopicHost={stableSelectChatTopic}
                onOpenTopicToolHost={(owner, tabId, sid, kind) => {
                  closeAttentionInbox();
                  choose(owner);
                  stableOpenTopicTool(owner, tabId, sid, kind);
                }}
                onPinTopicHost={recentState.setPinned}
                onOpenChatHost={(hid, cid, aid, title) => {
                  closeAttentionInbox();
                  stableOpenChat(hid, cid, aid, title);
                }}
                onClearTopicHost={stableClearTopic}
                onRestoreTopicHost={stableRestoreTopic}
                tabId={`inbox-origin:${originChatId}`}
                standalone
                chatMode="chat"
                chatId={originChatId}
                onLocateTask={(id) => {
                  closeAttentionInbox();
                  showTasks(id, "task", targetHost.id);
                }}
                lastReadCursor={
                  mainConv ? (targetReadCursors[mainConv.id] ?? 0) : 0
                }
                unreadSequence={mainConv?.unreadSequence ?? 0}
                expandedTopicReadCursor={0}
                expandedTopicUnreadSequence={0}
                openTopics={noTopicIds}
                pinnedTopicIds={targetRecent.pinnedIds}
                readCursors={targetReadCursors}
                clearedCursors={targetRecent.cleared}
                watchedSessionIds={watchedSessionIdsByHost.get(targetHost.id)}
                openChatTabIds={noChatTabIds}
              />
            ) : (
              <NewChat
                visible={canRead}
                agent={targetAgent}
                agents={targetAgents}
                onSent={(chatId) => {
                  closeAttentionInbox();
                  void openConversation(targetHost.id, chatId);
                }}
              />
            )}
          </div>
        </HostComposerProvider>
      </HostProvider>
    );
  }

  const activeSideSessionId =
    sideTab?.kind === "topic" ? sideTab.topic.sessionId : undefined;

  const handleOpenMasterSideItem = useEventCallback(
    (target: {
      agentId: string;
      chatId: string;
      sessionId: string;
      runId?: string;
      title: string;
      topic?: boolean;
    }) => {
      if (!secretaryEntry) return;
      const alreadyOnMaster =
        page === "agents" && selected === secretaryEntry.key;
      if (!alreadyOnMaster) {
        openAttentionInbox();
        const hostOverview = overviewsByHost.get(secretaryEntry.hostId);
        const targetSessionId =
          target.sessionId ||
          (!target.topic
            ? findMainSession(secretaryEntry.hostId, target.chatId)?.id
            : undefined);
        if (targetSessionId) {
          const conv = hostOverview?.conversations.find(
            ({ id }) => id === targetSessionId,
          );
          const chat = hostOverview?.chats.find(
            (item) => item.id === target.chatId,
          );
          const id = "topic:" + targetSessionId;
          openTab(
            {
              id,
              kind: "topic",
              title:
                conv?.title ||
                (chat ? displayChatTitle(chat, t) : target.title) ||
                t("chat.topic"),
              topic: { chatId: target.chatId, sessionId: targetSessionId },
            },
            secretaryEntry.key,
            "side",
          );
          requestFocusComposer(undefined);
          if (target.runId) requestReveal({ tabId: id, runId: target.runId });
        } else {
          const chat = hostOverview?.chats.find(
            (item) => item.id === target.chatId,
          );
          openTab(
            {
              id: target.chatId,
              kind: "chat",
              title: chat ? displayChatTitle(chat, t) : target.title,
            },
            secretaryEntry.key,
            "side",
          );
          requestFocusComposer(undefined);
          if (target.runId)
            requestReveal({ tabId: target.chatId, runId: target.runId });
        }
        return;
      }
      openRun(
        secretaryEntry.hostId,
        {
          agentId: target.agentId,
          chatId: target.chatId,
          sessionId: target.sessionId,
          runId: target.runId ?? "",
          topic: target.topic ?? true,
        },
        target.title,
        { sideBySide: true },
      );
    },
  );

  const masterWorkspaceView = secretaryEntry
    ? workspaceView(
        workspaces[secretaryEntry.key] ?? fallback,
        compactWorkbench,
      )
    : undefined;
  const masterSplit = masterWorkspaceView?.split ?? false;
  const masterActiveSideSessionId =
    masterWorkspaceView?.sideTab?.kind === "topic"
      ? masterWorkspaceView.sideTab.topic.sessionId
      : undefined;

  function renderAttentionInbox(chat?: ReactNode, inboxActive = true) {
    const activeInbox = Boolean(inboxActive);
    return (
      <Suspense fallback={<Loading />}>
        <AttentionInbox
          items={attentionItems}
          snoozedItems={unifiedPending.snoozed}
          offlineHosts={unifiedPending.offlineHosts}
          onReconnectHost={registry.reconnectPeer}
          onWakeHostSSH={registry.wakeSSH}
          onOpenRemoteDevices={handleOpenRemoteDevices}
          embedded={!standaloneInbox}
          headerActionsSlot={
            activeInbox && !standaloneInbox ? masterTabActionsSlot : null
          }
          compactHeader={masterSplit}
          activeSessionKeys={unifiedPending.activeSessionKeys}
          domainCounts={unifiedPending.domainCounts}
          secretary={secretaryMatch}
          masterChatId={masterChat?.id}
          masterStatus={masterStatus}
          legacyMasterChats={legacyMasterChats}
          sideSplitOpen={masterSplit}
          activeSideSessionId={masterActiveSideSessionId}
          masterReadCursors={
            secretaryEntry
              ? readState.cursorsByHost.get(secretaryEntry.hostId)
              : undefined
          }
          active={activeInbox}
          keyboardActive={
            activeInbox &&
            page === "agents" &&
            (standaloneInbox || activeTab?.id === inboxTabId)
          }
          resolved={resolvedAttention}
          focusHostId={attentionFocus.hostId}
          focusItemId={attentionFocus.itemId}
          focusRequestId={attentionFocus.requestId}
          focusScriptDecisionId={attentionFocus.scriptDecisionId}
          focusAutomationId={attentionFocus.automationId}
          focusTaskId={attentionFocus.taskId}
          focusPrAlertId={attentionFocus.prAlertId}
          focusAgentId={attentionFocus.agentId}
          focusDomain={attentionFocus.domain}
          focusNonce={attentionFocus.nonce}
          onRecordResolved={recordResolvedAttention}
          onSnoozeLocal={snoozeLocalPendingItem}
          onUnsnoozeLocal={unsnoozeLocalPendingItem}
          readReports={unifiedPending.readReports}
          onAskSecretary={(item, liveText) => {
            if (!secretaryEntry || !inboxTabId) return;
            const quote = buildCardQuoteForSecretary(
              item,
              i18n.language.toLowerCase().startsWith("zh"),
              liveText,
            );
            insertQuote(secretaryEntry.hostId, composerTarget(inboxTabId), quote);
            requestFocusComposer(inboxTabId);
          }}
          renderOrigin={renderInboxOrigin}
          onClose={dismissAttentionInbox}
          onOpenMasterSideItem={handleOpenMasterSideItem}
          onMarkMasterRead={markConversationsRead}
          onOpenLegacyChat={(legacyChat) => {
            if (!secretaryEntry) return;
            openTab(
              {
                id: legacyChat.id,
                kind: "chat",
                title: displayChatTitle(legacyChat, t),
              },
              secretaryEntry.key,
              "side",
            );
          }}
          onOpenConversation={({
            hostId,
            nodeId,
            agentId,
            chatId,
            topicId,
          }) => {
            closeAttentionInbox();
            const targetHostId = hostId ?? nodeId ?? LOCAL_HOST_ID;
            if (chatId) {
              void openConversation(targetHostId, chatId, topicId);
            } else if (agentId) {
              switchAgent(agentAddressKey(targetHostId, agentId));
            }
          }}
          onOpenWorks={(issueId, hostId) => {
            closeAttentionInbox();
            showTasks(issueId, "task", hostId);
          }}
          onOpenAutomation={(automationId, hostId) => {
            closeAttentionInbox();
            showAutomations(automationId, hostId);
          }}
        >
          {chat}
        </AttentionInbox>
      </Suspense>
    );
  }

  const handleSidebarNewChat = useEventCallback(
    (hostId: HostId, agentId: string) => {
      closeAttentionInbox();
      newChat(hostId, agentId, "main");
    },
  );
  const handleSidebarOpenChat = useEventCallback(
    (hostId: HostId, chatId: string, mode?: OpenConversationMode) => {
      closeAttentionInbox();
      openConversation(hostId, chatId, undefined, undefined, {
        mode,
        fromSidebar: true,
      });
    },
  );
  const handleSidebarLocate = useEventCallback(
    (hostId: HostId, item: Conversation) => {
      closeAttentionInbox();
      if (item.comparison) locateComparison(hostId, item.comparison, item.id);
      else locateTopic(hostId, item.chatId, item.id);
    },
  );
  const handleSidebarSearch = useEventCallback(
    (event: React.MouseEvent<HTMLButtonElement>) =>
      showWorkspaceSearch({ trigger: event.currentTarget }),
  );
  const handleSidebarConversation = useEventCallback(
    (
      hostId: HostId,
      conversation: Conversation,
      mode?: OpenConversationMode,
    ) => {
      closeAttentionInbox();
      openConversation(
        hostId,
        conversation.chatId,
        conversation.kind === "topic" ? conversation.id : undefined,
        undefined,
        { mode, fromSidebar: true },
      );
    },
  );
  const handleSidebarDuplicate = useEventCallback(
    (hostId: HostId, source: Agent) =>
      setCreate({
        defaultAgent: !selectedHost.isRemote ? agent : undefined,
        source,
        sourceHostId: hostId,
      }),
  );
  const handleSidebarChoose = useEventCallback(switchAgent);
  const handleSidebarPreview = useEventCallback(prefetchAgent);
  const handleSidebarChat = useEventCallback(openAgentChat);
  const handleSidebarOpen = useEventCallback(
    (tab: WorkspaceTab, agentKey: string) => {
      openTab(tab, agentKey);
      choose(agentKey);
    },
  );
  const handleSidebarShared = useEventCallback(openSharedConversation);
  const stableOpenAutomation = useEventCallback(showAutomations);

  const workbenchContent = (
    <RuntimeProbesEnabledProvider value={!awaitingInitialSetup}>
    <ComposerContext.Provider value={composer}>
      <ChatClipProvider>
        <ChangeActionsContext.Provider value={changeActionsValue}>
        <DiffNavigation.Provider value={openTurnChanges}>
        <WorkbenchShell
          className={isHub ? "hub-workbench-shell" : undefined}
          customNavigation={hub?.renderNavigation}
          topBanner={
            !isHub && deviceEndorsement.showTopStrip ? (
              <DeviceEndorsementStrip
                devices={deviceEndorsement.pendingDevices}
                onReview={() => deviceEndorsement.openDialog()}
                onLater={deviceEndorsement.deferAll}
              />
            ) : undefined
          }
          secondarySidebarWidth={preferences.secondarySidebarWidth}
          page={page}
          providers={providers.data ?? noProviders}
          activeHostId={selectedHostId}
          pluginViews={pinnedPrimaryPluginViews}
          pluginViewBadges={pluginViewBadges}
          taskAlert={taskAlert && page !== "tasks"}
          settingsAlert={desktopUpdates.hasActionableUpdate && page !== "settings"}
          pendingEndorseDevices={
            isHub ? undefined : deviceEndorsement.pendingDevices
          }
          showEndorseRailPill={!isHub && deviceEndorsement.showRailHandoff}
          onReviewPendingEndorse={
            isHub ? undefined : () => deviceEndorsement.openDialog()
          }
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
          onOpenCloudSettings={openRemoteDevicesSettings}
          onOpenAccountSettings={openAccountSettings}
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
                  hostScope={agentHostScope}
                  attentionCount={attentionItems.length}
                  attentionOpen={attentionOpen}
                  secretaryEntry={secretaryEntry}
                  masterMainStatus={masterMainStatus}
                  masterChatId={masterChat?.id}
                  attentionItems={attentionItems}
                  activeSideSessionId={activeSideSessionId}
                  onOpenAttention={openAttentionInbox}
                  onPreviewAttention={prefetchMasterAttention}
                  onOpenMasterSideItem={handleOpenMasterSideItem}
                  overviewsByHost={overviewsByHost}
                  activitiesByHost={activitiesByHost}
                  ordering={agentOrder}
                  recent={recentState}
                  draftKeysByHost={draftKeysByHost}
                  draftActivityByHost={draftActivityByHost}
                  selected={selected}
                  selectedHostId={selectedHostId}
                  readCursorsByHost={readState.cursorsByHost}
                  protectedAttentionSessionsByHost={protectedAttentionSessionsByHost}
                  markRead={markConversationsRead}
                  markUnread={markConversationsUnread}
                  canSplit={!compactWorkbench}
                  tabState={conversationTabState}
                  onNewChat={handleSidebarNewChat}
                  onOpenChat={handleSidebarOpenChat}
                  onLocate={handleSidebarLocate}
                  selectedSessionId={selectedSessionId}
                  selectedDraftKey={selectedDraftKey}
                  visible={page === "agents" && sidebar}
                  autoClearWarningsByHost={autoClearPlan.warningsByHost}
                  sessionWatchesByHost={sessionWatchesByHost}
                  onOpenAutomation={stableOpenAutomation}
                  revealClearedRequest={revealClearedRequest}
                  onInteractingChange={handleSidebarInteractingChange}
                  onShared={handleSidebarShared}
                  onSearch={handleSidebarSearch}
                  onConversation={handleSidebarConversation}
                  onCreate={handleCreateAgent}
                  onDuplicate={handleSidebarDuplicate}
                  onChoose={handleSidebarChoose}
                  onPreview={handleSidebarPreview}
                  onChat={handleSidebarChat}
                  onOpen={handleSidebarOpen}
                />
              </SecondarySidebar>
              <main className="workbench" ref={workbench}>
                {standaloneInbox && renderAttentionInbox()}
                <div
                  className="flex min-h-0 flex-1 flex-col"
                  hidden={standaloneInbox}
                  inert={standaloneInbox}
                >
                {selectedHost.isRemote && selectedHost.node && (
                  <RemoteWorkbenchBanner
                    node={selectedHost.node}
                    route={selectedHost.route}
                    diagnostics={selectedHost.diagnostics}
                    reconnecting={selectedHost.reconnecting}
                    onReconnect={
                      registry.reconnectPeer ?? registry.reconnectSSH
                        ? () =>
                            (registry.reconnectPeer ?? registry.reconnectSSH)!(
                              selectedHost.id,
                            )
                        : undefined
                    }
                    onWakeSSH={
                      registry.wakeSSH
                        ? () => registry.wakeSSH!(selectedHost.id)
                        : undefined
                    }
                  />
                )}
                <WorkspaceLayout
                  scope={selected}
                  split={split}
                  maximized={maximized}
                  ratio={workspace.splitRatio ?? 50}
                >
                  <WorkspaceDrag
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
                    {((sideTab ? ["main", "side"] : ["main"]) as Pane[]).map(
                      (pane) => {
                        const currentTab = pane === "main" ? mainTab : sideTab;
                        const isMasterTabInPane =
                          !standaloneInbox &&
                          Boolean(secretaryEntry) &&
                          selected === secretaryEntry?.key &&
                          currentTab?.id === inboxTabId;
                        return (
                          <HostProvider key={pane} host={selectedHost}>
                            <WorkspaceTabs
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
                                    extraActions={
                                      isMasterTabInPane ? (
                                        <div
                                          key={`master-slot:${pane}`}
                                          ref={attachMasterTabActionsSlot}
                                          className="master-tab-actions-slot"
                                        />
                                      ) : undefined
                                    }
                                    archived={agent.archived}
                                    canOpenDiff={canOpenDiff}
                                    allowedTools={selectedAllowedTools}
                                    pluginViews={
                                      selectedHost.isRemote || isHub
                                        ? []
                                        : pluginViews.workspaceTabs
                                    }
                                    onNewChat={() =>
                                      newChat(selectedHostId, agent.id, pane)
                                    }
                                    onOpen={(item) =>
                                      openTab(
                                        contextualTool(item, currentTab),
                                        selected,
                                        pane,
                                      )
                                    }
                                  />
                                )
                              }
                            />
                          </HostProvider>
                        );
                      },
                    )}
                  </WorkspaceDrag>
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
                        allowedTools={selectedAllowedTools}
                        pluginViews={
                          selectedHost.isRemote || isHub
                            ? []
                            : pluginViews.workspaceTabs
                        }
                        onNewChat={() =>
                          newChat(selectedHostId, agent.id, "side")
                        }
                        onOpen={(item) =>
                          openTab(
                            contextualTool(item, activeTab),
                            selected,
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
                          !anyOverviewReady || selectedAgentResolving ? (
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
                              <h2>{t("workspace.welcome")}</h2>
                              <p>
                                {agentOrder.rows.length === 0
                                  ? "当前设备尚未开放任何智能体，请在设备端「设置 → 远程与设备」中开放。"
                                  : t("workspace.description")}
                              </p>
                              {handleCreateAgent && (
                                <Button onClick={handleCreateAgent}>
                                  <Plus size={16} />
                                  {t("agents.create")}
                                </Button>
                              )}
                            </div>
                          )
                        ) : selectedAgentResolving ? (
                          <Loading />
                        ) : !selectedHost.isRemote &&
                          (needsConnection ||
                            (shellOverviewQuery.isSuccess &&
                              !hasLocalConnection)) ? (
                          <QuickConnectCard
                            providers={providers.data ?? noProviders}
                            onOpenSettings={(pluginId) =>
                              showProviderSettings(undefined, pluginId)
                            }
                          />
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
                              <Button onClick={handleCreateAgent}>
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
                        <HostProvider host={selectedHost}>
                          <HostComposerProvider
                            hostId={selectedHostId}
                            base={composer}
                            allInsertions={composerInsertions}
                            onQuote={insertQuote}
                            onReply={handleHostReply}
                            onEdit={handleHostEdit}
                            onFillText={handleHostFillText}
                            onInserted={handleHostInserted}
                            onOpenReference={openReference}
                            onOpenFileReference={openFileReference}
                          >
                            <AgentOrderContext
                              value={agentOrder.agentsForHost(selectedHostId)}
                            >
                              <WorkspaceStart
                                key={selected}
                                agent={agent}
                                agents={agents}
                                defaultToMain
                                chats={activityChats}
                                conversations={
                                  selectedActivity?.conversations ?? []
                                }
                                allowedTools={selectedAllowedTools}
                                visible={page === "agents"}
                                hasDraft={workspace.tabs.some(
                                  (tab) =>
                                    tab.kind === "draft" ||
                                    (tab.kind === "chats" &&
                                      tab.chatMode === "draft"),
                                )}
                                onFocus={() => focusPane("main")}
                                onOpenDraft={() =>
                                  newChat(selectedHostId, agent.id, "main")
                                }
                                onConversation={(chatId, topicId) => {
                                  const targetTabId = openConversation(
                                    selectedHostId,
                                    chatId,
                                    topicId,
                                  );
                                  if (!topicId && targetTabId)
                                    focusWorkspaceTab(targetTabId);
                                }}
                                onShared={
                                  selectedHost.isRemote || isHub
                                    ? undefined
                                    : openSharedConversation
                                }
                                onOpen={(tab) => {
                                  openTab(tab, selected, "main");
                                  focusWorkspaceTab(tab.id);
                                }}
                                onSent={(chatId) =>
                                  finishDraft(
                                    selected,
                                    chatId,
                                    page === "agents" && activePane === "main",
                                    "main",
                                  )
                                }
                              />
                            </AgentOrderContext>
                          </HostComposerProvider>
                        </HostProvider>
                      ) : null}
                      {panels.map(
                        ({
                          key: panelKey,
                          owner,
                          hostId: panelHostId,
                          host: panelHost,
                          agent: panelAgent,
                          tab: t,
                          inTabStrip,
                        }) => {
                          const current = owner === selected;
                          const shown = inTabStrip && current && isVisible(t.id);
                          const active =
                            shown && page === "agents" && !standaloneInbox;
                          const conversation = isConversationTab(t);
                          const retained = recent.some(
                            (entry) =>
                              entry.agentId === owner &&
                              conversationRetentionKey(entry.tab) === panelKey,
                          );
                          const hidden = !conversation && !isSelected(t.id);
                          const pane = paneOf(t);
                          const keepMasterInbox =
                            t.kind === "chats" &&
                            owner === secretaryEntry?.key &&
                            t.id === chatHubTabId(owner) &&
                            (current
                              ? inTabStrip && t.id === inboxTabId
                              : retainedInboxOwnerRef.current === owner);
                          return (
                            <RetainedPanelSlot
                              key={`${owner}:${panelKey}`}
                              active={active}
                              conversation={conversation}
                              panelKey={panelKey}
                              owner={owner}
                              pane={pane}
                              retained={retained}
                              inTabStrip={inTabStrip}
                              tab={t}
                              hidden={hidden}
                              keepMasterInbox={keepMasterInbox}
                              render={() => {
                          const reveal =
                            inTabStrip &&
                            revealEntry &&
                            revealEntry.tabId === t.id &&
                            revealEntry.key !== handledRevealKey.current
                              ? revealEntry
                              : undefined;
                          const panelOverview = overviewsByHost.get(panelHostId);
                          const panelActivity = activitiesByHost.get(panelHostId);
                          const panelAgents = panelOverview?.agents ?? noAgents;
                          const panelChats = panelOverview?.chats ?? noChats;
                          const panelProjects =
                            panelOverview?.projects ?? noProjects;
                          const panelReadCursors =
                            readState.getCursors(panelHostId);
                          const panelRecent = recentState.forHost(panelHostId);
                          const panelPositions =
                            getMessagePositions(panelHostId);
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
                            !shellOverviewData?.permissionSettings?.needsSetup;
                          const panel = (
                            <div
                              className="tab-panel"
                              data-clip-host={panelHostId}
                              data-visible={active}
                              data-conversation={conversation || undefined}
                              data-pane={pane}
                              onPointerDownCapture={() => {
                                rememberConversation(t.id);
                                focusPane(pane);
                              }}
                              onFocusCapture={() => {
                                rememberConversation(t.id);
                                focusPane(pane);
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
                              hidden={hidden}
                              inert={!active && !conversation}
                              aria-hidden={!active}
                            >
                              <HostProvider host={panelHost}>
                                <HostComposerProvider
                                  hostId={panelHostId}
                                  base={composer}
                                  allInsertions={composerInsertions}
                                  onQuote={insertQuote}
                                  onReply={handleHostReply}
                                  onEdit={handleHostEdit}
                                  onFillText={handleHostFillText}
                                  onInserted={handleHostInserted}
                                  onOpenReference={openReference}
                                  onOpenFileReference={openFileReference}
                                >
                                  <AgentOrderContext
                                    value={agentOrder.agentsForHost(panelHostId)}
                                  >
                                    <KeepTabOpenProvider
                                      tabId={t.id}
                                      owner={owner}
                                      preview={
                                        (workspaces[owner] ?? workspace)
                                          .previews?.[paneOf(t)] === t.id
                                      }
                                      keepTab={stableKeepTab}
                                    >
                                      <MountOnVisit
                                        visible={active || t.kind === "draft"}
                                        fallback={<Loading />}
                                      >
                                        {t.kind === "desktop" ? (
                                          <DesktopPanel
                                            visible={active}
                                            onFocus={() => focusPane(paneOf(t))}
                                            onAdd={
                                              current && panelAgent && !panelAgent.archived
                                                ? (file) => addBrowserContext({ file })
                                                : undefined
                                            }
                                          />
                                        ) : t.kind === "browser" &&
                                        t.htmlPreview ? (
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
                                        ) : t.kind === "browser" &&
                                          panelAgent ? (
                                          <BrowserPanel
                                            tab={t}
                                            agent={panelAgent.id}
                                            visible={active}
                                            floating={
                                              current &&
                                              page === "agents" &&
                                              floatingBrowser === t.id
                                            }
                                            onFloat={(float) => {
                                              setFloatingBrowser(
                                                float ? t.id : "",
                                              );
                                              if (
                                                float &&
                                                !panelAgent.archived
                                              )
                                                composerTarget(
                                                  t.sourceConversation,
                                                );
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
                                            onFocus={() =>
                                              focusPane(paneOf(t))
                                            }
                                            onAdd={
                                              current &&
                                              !panelAgent.archived &&
                                              (!browserSourceTopic ||
                                                panelOverview?.conversations.some(
                                                  (item) =>
                                                    item.agentId ===
                                                      panelAgent.id &&
                                                    item.kind === "topic" &&
                                                    item.id ===
                                                      browserSourceTopic,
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
                                            agents={panelAgents}
                                            chats={panelChats}
                                            canOpenOtherPane={!compactWorkbench}
                                            onOpenChat={(exec, title) =>
                                              openTaskChat(
                                                panelHostId,
                                                exec,
                                                title,
                                              )
                                            }
                                            onOpenConversation={(
                                              target,
                                              mode,
                                            ) =>
                                              openLinkedConversation(
                                                panelHostId,
                                                target,
                                                mode,
                                              )
                                            }
                                            onOpenRun={(run, title, opts) =>
                                              stableOpenRun(
                                                panelHostId,
                                                run,
                                                title,
                                                opts,
                                              )
                                            }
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
                                                activeFindRequest?.tabId ===
                                                  t.id &&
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
                                          !panelAgent ? (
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
                                            onOpenExternalFile={
                                              openSharedHostFile
                                            }
                                          />
                                        ) : !panelAgent ? null : conversation &&
                                          !retained &&
                                          !active ? null : t.kind ===
                                          "draft" ? (
                                          <NewChat
                                            defaultToMain
                                            visible={active}
                                            agent={panelAgent}
                                            agents={panelAgents}
                                            onSent={(chatId, sessionId) =>
                                              finishDraft(
                                                owner,
                                                chatId,
                                                active,
                                                undefined,
                                                sessionId,
                                              )
                                            }
                                          />
                                        ) : t.kind === "chats" ||
                                          t.kind === "chat" ? (
                                          (() => {
                                            const isChatHub =
                                              t.kind === "chats";
                                            const panelFirstChat =
                                              (panelOverview
                                                ? preferredMainChat(
                                                    panelOverview,
                                                    panelAgent.id,
                                                  )
                                                : undefined) ??
                                              preferredAgentChat(
                                                (
                                                  panelActivity?.chats ??
                                                  panelChats
                                                ).filter(
                                                  (item) =>
                                                    item.agentId ===
                                                    panelAgent.id,
                                                ),
                                                panelAgent.id,
                                              );
                                            const resolvedChatId = isChatHub
                                              ? ((t.chatId &&
                                                panelChats.some(
                                                  (item) =>
                                                    item.id === t.chatId &&
                                                    item.agentId ===
                                                      panelAgent.id,
                                                )
                                                  ? t.chatId
                                                  : undefined) ??
                                                panelFirstChat?.id ??
                                                "")
                                              : t.id;
                                            const chatOwnerId = isChatHub
                                              ? panelAgent.id
                                              : panelChats.find(
                                                  (item) => item.id === t.id,
                                                )?.agentId;
                                            const chatAgent =
                                              (chatOwnerId
                                                ? panelAgents.find(
                                                    (item) =>
                                                      item.id === chatOwnerId,
                                                  )
                                                : undefined) ?? panelAgent;
                                            const mainConversation =
                                              active && resolvedChatId
                                                ? panelOverview?.conversations.find(
                                                    (item) =>
                                                      item.chatId ===
                                                        resolvedChatId &&
                                                      item.kind === "main",
                                                  )
                                                : undefined;
                                            const expandedTopicConversation =
                                              active && t.expandedTopicId
                                                ? panelOverview?.conversations.find(
                                                    (item) =>
                                                      item.id ===
                                                      t.expandedTopicId,
                                                  )
                                                : undefined;
                                            const chatPanel = (
                                              <HubChatPanel
                                                hostId={panelHostId}
                                                isHub={isChatHub}
                                                ownerAgentId={owner}
                                                pane={paneOf(t)}
                                                canSplit={!compactWorkbench}
                                                onUpdateHub={
                                                  stableUpdateChatHub
                                                }
                                                onDetach={stableDetachChat}
                                                onCreateChat={stableNewChatByKey}
                                                onDraftCreated={
                                                  stableFinishDraft
                                                }
                                                onSearchHistoryMessages={
                                                  stableSearchHistoryMessages
                                                }
                                                onPrefetchHistoryChat={
                                                  stablePrefetchHistoryChat
                                                }
                                                onForwardHost={startForward}
                                                onOpenFileHost={
                                                  stableOpenChatFile
                                                }
                                                onOpenComparisonTopicHost={
                                                  stableOpenComparisonTopic
                                                }
                                                onOpenRunHost={stableOpenRun}
                                                onOpenAgentHost={
                                                  stableOpenAgentProfile
                                                }
                                                onOpenAutomationHost={
                                                  panelHost.capabilities
                                                    .automations
                                                    ? openAutomation
                                                    : undefined
                                                }
                                                onReadHost={markRead}
                                                onSelectTopicHost={
                                                  stableSelectChatTopic
                                                }
                                                onOpenTopicToolHost={
                                                  stableOpenTopicTool
                                                }
                                                onOpenTopicHost={
                                                  stableOpenTopic
                                                }
                                                onPinTopicHost={
                                                  recentState.setPinned
                                                }
                                                onOpenChatHost={stableOpenChat}
                                                onClearTopicHost={
                                                  stableClearTopic
                                                }
                                                onRestoreTopicHost={
                                                  stableRestoreTopic
                                                }
                                                positions={panelPositions}
                                                tabId={t.id}
                                                defaultToMain={isChatHub}
                                                standalone={!isChatHub}
                                                chatMode={
                                                  isChatHub
                                                    ? t.chatMode
                                                    : "chat"
                                                }
                                                chatId={resolvedChatId}
                                                agent={chatAgent}
                                                onLocateTaskHost={
                                                  stableLocateTaskHost
                                                }
                                                onLocateChannel={showChannel}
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
                                                  activeFindRequest?.tabId ===
                                                    t.id
                                                    ? activeFindRequest
                                                    : undefined
                                                }
                                                onFindHandled={onFindHandled}
                                                focus={
                                                  activeFocusComposer?.tabId ===
                                                    t.id && active
                                                    ? activeFocusComposer.key
                                                    : 0
                                                }
                                                onFocused={onComposerFocused}
                                                lastReadCursor={
                                                  mainConversation
                                                    ? (panelReadCursors[
                                                        mainConversation.id
                                                      ] ?? 0)
                                                    : 0
                                                }
                                                unreadSequence={
                                                  mainConversation?.unreadSequence ??
                                                  0
                                                }
                                                expandedTopicReadCursor={
                                                  active && t.expandedTopicId
                                                    ? (panelReadCursors[
                                                        t.expandedTopicId
                                                      ] ?? 0)
                                                    : 0
                                                }
                                                expandedTopicUnreadSequence={
                                                  expandedTopicConversation?.unreadSequence ??
                                                  0
                                                }
                                                expandedTopicId={
                                                  t.expandedTopicId
                                                }
                                                recentTopicIds={
                                                  isChatHub
                                                    ? t.recentTopicIds
                                                    : undefined
                                                }
                                                openTopics={visibleTopicIds}
                                                pinnedTopicIds={
                                                  panelRecent.pinnedIds
                                                }
                                                readCursors={panelReadCursors}
                                                clearedCursors={
                                                  panelRecent.cleared
                                                }
                                                watchedSessionIds={watchedSessionIdsByHost.get(
                                                  panelHostId,
                                                )}
                                                openChatTabIds={openChatTabIds}
                                                revealKey={reveal?.key}
                                                revealTopic={reveal?.topicId}
                                                revealRun={reveal?.runId}
                                                revealHighlight={
                                                  reveal?.highlight
                                                }
                                                revealComparison={
                                                  reveal?.comparisonId
                                                }
                                                focusRevealedEntry={
                                                  reveal?.focusEntry
                                                }
                                                onRevealed={onRevealed}
                                              />
                                            );
                                            const isMasterInboxPanel =
                                              isChatHub &&
                                              owner === secretaryEntry?.key &&
                                              t.id === chatHubTabId(owner) &&
                                              (current
                                                ? inTabStrip &&
                                                  t.id === inboxTabId
                                                : retainedInboxOwnerRef.current ===
                                                  owner);
                                            return isMasterInboxPanel
                                              ? renderAttentionInbox(
                                                  chatPanel,
                                                  active &&
                                                    inTabStrip &&
                                                    current &&
                                                    t.id === inboxTabId,
                                                )
                                              : chatPanel;
                                          })()
                                        ) : t.kind === "topic" && t.topic ? (
                                          (() => {
                                            const topicConversation = active
                                              ? panelOverview?.conversations.find(
                                                  (item) =>
                                                    item.id ===
                                                    t.topic!.sessionId,
                                                )
                                              : undefined;
                                            return (
                                              <HostTopicPanel
                                                hostId={panelHostId}
                                                positions={panelPositions}
                                                onOpenFileHost={
                                                  stableOpenChatFile
                                                }
                                                onOpenToolHost={
                                                  openTopicPanelTool
                                                }
                                                chatId={t.topic.chatId}
                                                sessionId={t.topic.sessionId}
                                                onOpenRunHost={stableOpenRun}
                                                onOpenAgentHost={
                                                  stableOpenAgentProfile
                                                }
                                                onOpenAutomationHost={
                                                  panelHost.capabilities
                                                    .automations
                                                    ? openAutomation
                                                    : undefined
                                                }
                                                onOpenTopicHost={
                                                  stableOpenTopic
                                                }
                                                agent={panelAgent}
                                                visible={readable}
                                                enabled={active}
                                                focusedPane={
                                                  current &&
                                                  page === "agents" &&
                                                  activeTab?.id === t.id
                                                }
                                                findRequestKey={
                                                  current &&
                                                  activeFindRequest?.tabId ===
                                                    t.id &&
                                                  activeFindRequest.scopeId ===
                                                    `topic:${t.topic.sessionId}`
                                                    ? activeFindRequest.key
                                                    : 0
                                                }
                                                onFindHandled={onFindHandled}
                                                lastReadCursor={
                                                  active
                                                    ? (panelReadCursors[
                                                        t.topic.sessionId
                                                      ] ?? 0)
                                                    : 0
                                                }
                                                unreadSequence={
                                                  topicConversation?.unreadSequence ??
                                                  0
                                                }
                                                onReadHost={markRead}
                                                onForwardHost={startForward}
                                                onLocateHost={locateTopicSession}
                                                onLocateChannel={showChannel}
                                                focus={
                                                  activeFocusComposer?.tabId ===
                                                    t.id && active
                                                    ? activeFocusComposer.key
                                                    : 0
                                                }
                                                onFocused={onComposerFocused}
                                                revealKey={reveal?.key}
                                                revealRun={reveal?.runId}
                                                revealHighlight={
                                                  reveal?.highlight
                                                }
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
                                                            t.pluginView
                                                              .pluginId,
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
                                                            [
                                                              {
                                                                agentId: owner,
                                                                tab: t,
                                                              },
                                                            ],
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
                                                  agentId: panelAgent.id,
                                                  chatId: companionChat,
                                                  sessionId: companionSession,
                                                  scopePaths:
                                                    panelAgent.profile.roots.map(
                                                      (root) => root.path,
                                                    ),
                                                }}
                                                reloadKey={
                                                  pluginViewReloadKeys.get(
                                                    viewKey,
                                                  ) ?? 0
                                                }
                                                host={pluginBridgeHost}
                                                onTitleChange={(nextTitle) =>
                                                  setPluginTabTitles((prev) => {
                                                    if (
                                                      prev.get(t.id) ===
                                                      nextTitle
                                                    )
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
                                              key={owner}
                                              agent={panelAgent}
                                              agents={panelAgents}
                                              projects={panelProjects}
                                              homeDir={
                                                panelOverview?.homeDir ?? ""
                                              }
                                              onOpenAutomation={
                                                panelHost.capabilities
                                                  .automations
                                                  ? (id) =>
                                                      showAutomations(
                                                        id,
                                                        panelHostId,
                                                      )
                                                  : undefined
                                              }
                                              onOpenSession={(target) => {
                                                const isTopic =
                                                  panelOverview?.conversations.some(
                                                    (c) =>
                                                      c.id ===
                                                        target.sessionId &&
                                                      c.kind === "topic",
                                                  ) ?? false;
                                                openRun(
                                                  panelHostId,
                                                  {
                                                    agentId: panelAgent.id,
                                                    chatId: target.chatId,
                                                    sessionId: target.sessionId,
                                                    runId: target.runId ?? "",
                                                    topic: isTopic,
                                                  },
                                                  target.title ||
                                                    panelAgent.name,
                                                );
                                              }}
                                            />
                                          </div>
                                        ) : t.kind === "files" ||
                                          t.kind === "diff" ||
                                          isSelected(t.id) ? (
                                          <ScopedTool
                                            hostId={panelHostId}
                                            tab={t}
                                            sessionId={
                                              t.sessionId ??
                                              t.diff?.sessionId ??
                                              sessionIdFor(t, panelHostId)
                                            }
                                            agent={panelAgent}
                                            agents={panelAgents}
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
                                  </AgentOrderContext>
                                </HostComposerProvider>
                              </HostProvider>
                            </div>
                          );
                          const source = conversation || t.kind === "shared";
                          if (
                            !source &&
                            !(t.kind === "browser" && t.htmlPreview)
                          )
                            return panel;
                          return (
                            <HtmlPreviewHost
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
                              }}
                            />
                          );
                        },
                      )}
                      {/* Keep terminal surfaces mounted across Agent switches (including
                          across devices) and reconnect hidden shells on reload before
                          the backend detach timeout. */}
                      {Object.entries(workspaces).flatMap(
                        ([agentKey, state]) => {
                          if (agentKey === sharedWorkspaceId) return [];
                          const { hostId: termHostId, agentId: rawAgentId } =
                            parseAgentAddress(agentKey);
                          const termHost = registry.getHost(termHostId);
                          if (
                            !termHost ||
                            !overviewsByHost
                              .get(termHostId)
                              ?.agents.some((item) => item.id === rawAgentId)
                          ) {
                            return [];
                          }
                          return state.tabs
                            .filter((item) => item.kind === "terminal")
                            .sort((a, b) => a.id.localeCompare(b.id))
                            .map((item) => {
                              const pane = paneOf(item);
                              const active =
                                page === "agents" &&
                                agentKey === selected &&
                                isVisible(item.id);
                              return (
                                <HostProvider
                                  key={`${agentKey}:${item.id}`}
                                  host={termHost}
                                >
                                  <TerminalTabSlot
                                    workspaceKey={agentKey}
                                    agentId={rawAgentId}
                                    item={item}
                                    pane={pane}
                                    active={active}
                                    selected={
                                      agentKey === selected &&
                                      isSelected(item.id)
                                    }
                                    focused={active && activePane === pane}
                                    closingTab={closingTerminals.has(item.id)}
                                    dark={dark}
                                    isDesktop={isDesktop && !termHost.isRemote}
                                    onFocusPane={stableFocusPane}
                                    onUpdateLayout={stableUpdateTerminalLayout}
                                    onOpenPreview={stableOpenTerminalPreview}
                                    onSendTerminalContext={stableSendTerminalContext}
                                    onCreateTerminal={stableCreateTerminal}
                                    onCloseTab={stableCloseWorkspaceTab}
                                  />
                                </HostProvider>
                              );
                            });
                        },
                      )}
                    </div>
                  </WorkspaceLayout>
                </div>
              </main>
            </div>
          </MotionConfig>
          {workspaceSearch && anyOverviewReady && (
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
                agents: selectedOverview?.agents ?? noAgents,
                hasWorkspace: Boolean(agent || sharedWorkspace),
                canOpenDiff,
                allowedTools: selectedAllowedTools,
                sidebarOpen: sidebar,
                split,
                hasSideTab: Boolean(sideTab),
                maximized,
                hasActiveTab: Boolean(activeTab),
                canReopenTab: closedTabs.current.length > 0,
                pluginWorkspaceTabs:
                  selectedHost.isRemote || isHub
                    ? []
                    : pluginViews.workspaceTabs,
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
                      closeAttentionInbox();
                      resumeAgents();
                      return;
                    }
                    if (nextPage === "tasks") setTasksOpened(true);
                    closeAttentionInbox();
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
                    if (agent && !agent.archived) openNewWorkspaceChat(selected);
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
              fileHostId={workspaceSearch.fileHostId}
              overviewsByHost={overviewsByHost}
              readCursorsByHost={readState.cursorsByHost}
              returnFocus={workspaceSearch.returnFocus}
              onClose={() => setWorkspaceSearch(undefined)}
              onAgent={(hostId, id) => {
                switchAgent(agentAddressKey(hostId, id));
                setPage("agents");
              }}
              onFile={(hostId, root, path, source) => {
                const id = openFile(hostId, { root, path }, source);
                choose(agentAddressKey(hostId, source.id));
                setPage("agents");
                focusWorkspaceTab(id);
              }}
              onSelect={(hostId, chatId, topicId, runId) => {
                void openConversation(hostId, chatId, topicId, runId);
                if (!topicId && !runId)
                  requestAnimationFrame(() =>
                    document
                      .getElementById(`tab-${encodeURIComponent(chatId)}`)
                      ?.focus(),
                  );
              }}
            />
          )}
          {forward && anyOverviewReady && (
            <Suspense fallback={null}>
              <ForwardMessageDialog
                message={forward.message}
                sourceHostId={forward.hostId}
                overviewsByHost={overviewsByHost}
                onClose={() => setForward(undefined)}
                onForwarded={handleForwarded}
              />
            </Suspense>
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
              <Suspense fallback={<Loading />}>
              {(() => {
                const createDeviceSelector =
                  create && !create.source && (!isHub || adminNodes.length > 1) ? (
                    <NodeTargetSelect
                      local={!isHub}
                      nodes={adminNodes}
                      routes={nodeRoutes}
                      value={create.nodeId ?? ""}
                      onAddSSHHost={
                        !isHub ? () => setSshConnectOpen(true) : undefined
                      }
                      change={(nodeId) => {
                        setCreate({ ...create, nodeId: nodeId || undefined });
                      }}
                    />
                  ) : undefined;
                if (create?.source) {
                  const duplicateHost =
                    (create.sourceHostId
                      ? registry.getHost(create.sourceHostId)
                      : undefined) ?? shellHost;
                  const duplicateOverview = overviewsByHost.get(
                    duplicateHost.id,
                  );
                  return (
                    <HostProvider host={duplicateHost}>
                      <Profile
                        key={`${duplicateHost.id}:${create.source.id}`}
                        agents={duplicateOverview?.agents ?? noAgents}
                        projects={duplicateOverview?.projects ?? noProjects}
                        homeDir={duplicateOverview?.homeDir ?? ""}
                        creation={{
                          defaultAgent: create.defaultAgent,
                          source: create.source,
                          initialDraft: createDraftRef.current,
                          onDraftChange: (seed) => {
                            createDraftRef.current = seed;
                          },
                          onSave: (saved) => {
                            createDraftRef.current = undefined;
                            duplicateHost.client.setQueryData<Overview>(
                              ["overview"],
                              (current) =>
                                current &&
                                !current.agents.some(
                                  ({ id }) => id === saved.id,
                                )
                                  ? {
                                      ...current,
                                      agents: [...current.agents, saved],
                                    }
                                  : current,
                            );
                            void duplicateHost.client.invalidateQueries({
                              queryKey: ["overview"],
                            });
                            setCreate(undefined);
                            newChat(duplicateHost.id, saved.id, "main");
                          },
                        }}
                      />
                    </HostProvider>
                  );
                }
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
                    overviewsByHost.get(createTarget.nodeId)?.agents ??
                    effectiveNodes.find(
                      (n) => n.node.nodeId === createTarget.nodeId,
                    )?.agents ??
                    noAgents;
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
                        const targetHost = registry.getHost(createTarget.nodeId);
                        if (targetHost) {
                          targetHost.client.setQueryData<Overview>(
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
                          void targetHost.client.invalidateQueries({
                            queryKey: ["overview"],
                          });
                        }
                        newChat(createTarget.nodeId, saved.id, "main");
                      }}
                    />
                  );
                }
                if (!create) return null;
                return (
                  <HostProvider host={shellHost}>
                    <Profile
                      key="new"
                      agents={localAgents}
                      projects={shellOverviewData?.projects ?? noProjects}
                      homeDir={shellOverviewData?.homeDir ?? ""}
                      creation={{
                        ...create,
                        deviceSelector: createDeviceSelector,
                        initialDraft: createDraftRef.current,
                        onDraftChange: (seed) => {
                          createDraftRef.current = seed;
                        },
                        onSave: (saved) => {
                          createDraftRef.current = undefined;
                          shellHost.client.setQueryData<Overview>(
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
                          newChat(shellHost.id, saved.id, "main");
                        },
                      }}
                    />
                  </HostProvider>
                );
              })()}
              </Suspense>
            </DialogContent>
          </Dialog>
          {!isHub && sshConnectOpen && (
            <Suspense fallback={null}>
              <SSHHostConnectDialog
                open={sshConnectOpen}
                onOpenChange={setSshConnectOpen}
                onConnected={(res) => {
                  setCreate((prev) =>
                    prev ? { ...prev, nodeId: res.nodeId } : prev,
                  );
                }}
              />
            </Suspense>
          )}
          {page === "automations" && (
            <AutomationsPage
              defaultHostId={selectedHostId}
              defaultAgentId={agent?.id}
              selectedTarget={selectedAutomation}
              onSelect={setSelectedAutomation}
              pendingAutomationCount={unifiedPending.domainCounts.automation}
              onOpenUnifiedInbox={() =>
                openAttentionInbox({ domain: "automation" })
              }
              onOpenChat={(hostId, exec, title) =>
                openTaskChat(hostId, exec, title)
              }
              onOpenRun={(hostId, run, title, opts) =>
                stableOpenRun(hostId, run, title, opts)
              }
              onOpenAgent={(hostId, id) => {
                stableOpenAgentProfile(hostId, id);
                setPage("agents");
              }}
              onForward={(hostId, message) => startForward(hostId, message)}
              onOpenFile={(hostId, file, source) => {
                openChatFile(
                  hostId,
                  file,
                  source,
                  companionPane(
                    workspaceFor(agentAddressKey(hostId, source.id))?.tabs ??
                      [],
                  ),
                );
                setPage("agents");
              }}
            />
          )}
          {(tasksOpened || page === "tasks") && (
            <TasksPage
              visible={page === "tasks"}
              revealTask={revealTask}
              onLocated={onTaskLocated}
              onOpenChat={openTaskChat}
              onOpenConversation={openLinkedConversation}
              onOpenRun={openRun}
              onComposeDraft={composeAgentDraft}
              onOpenAutomation={showAutomations}
              pendingWorksCount={unifiedPending.domainCounts.works}
              onOpenUnifiedInbox={() =>
                openAttentionInbox({ domain: "works" })
              }
            />
          )}
          <UnifiedPendingBridges
            hosts={registry.hosts}
            store={unifiedPendingStore.store}
            enabled={anyOverviewReady}
          />
          {hub ? (
            <>
              {hub.page !== "agents" &&
              hub.page !== "tasks" &&
              hub.page !== "automations"
                ? hub.renderPage(hub.page)
                : null}
            </>
          ) : (
            <>
              {showPermissionSetup && (
                <Suspense fallback={null}>
                  <PermissionSetupDialog open />
                </Suspense>
              )}
              <AnalyticsNoticeDialog
                blocked={Boolean(
                  awaitingInitialSetup || !hasLocalConnection,
                )}
              />
              {page === "skills" && (
                <SkillsPage
                  agents={localAgents}
                  selectedAgentId={selectedHost.isRemote ? "" : selected}
                  providers={providers.data ?? noProviders}
                  homeDir={shellOverviewData?.homeDir ?? ""}
                  dark={dark}
                />
              )}
              {page === "plugins" && (
                <PluginsPage
                  key={pluginTarget ?? "all"}
                  agents={localAgents}
                  initialPlugin={pluginTarget}
                  onManageConnections={(pluginId) =>
                    showProviderSettings(undefined, pluginId)
                  }
                  onOpenBrowserComputerSettings={openBrowserComputerSettings}
                  onOpenChat={(chatId, agentId, title) =>
                    openChat(shellHost.id, chatId, agentId, title)
                  }
                  onOpenTopic={(chatId, sessionId, agentId, title, kind) => {
                    if (kind === "topic" && sessionId) {
                      openRun(
                        shellHost.id,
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
                      openChat(shellHost.id, chatId, agentId, title);
                    }
                  }}
                  onOpenPersonalReceipt={(receipt, title) => {
                    if (receipt.topic && receipt.sessionId)
                      openRun(
                        shellHost.id,
                        {
                          chatId: receipt.chatId,
                          sessionId: receipt.sessionId,
                          agentId: receipt.agentId,
                          topic: true,
                          runId: receipt.runId ?? "",
                        },
                        title,
                      );
                    else
                      openChat(
                        shellHost.id,
                        receipt.chatId,
                        receipt.agentId,
                        title,
                      );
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
              {pluginViews.byKey.size > 0 && (
                <Suspense fallback={null}>
                  <PrimaryPluginViews
                    activeKey={activePrimaryPlugin?.key ?? null}
                    views={pluginViews.byKey}
                    reloadKeys={pluginViewReloadKeys}
                    dark={dark}
                    host={pluginBridgeHost}
                    onBadgeChange={updatePluginViewBadge}
                  />
                </Suspense>
              )}
              <MountOnVisit visible={page === "settings"}>
                <Suspense fallback={<Loading />}>
                  <SettingsPage
                    visible={page === "settings"}
                    theme={theme}
                    onThemeChange={setTheme}
                    overview={shellOverviewQuery}
                    providerTarget={providerTarget}
                    browserComputerTarget={browserComputerTarget}
                    generalTarget={generalSettingsTarget}
                    shortcutsTarget={shortcutsTarget}
                    updatesTarget={updatesTarget}
                    usageStatsTarget={usageStatsTarget}
                    activeHostId={selectedHostId}
                    remoteDevicesTarget={remoteDevicesTarget}
                    accountTarget={accountSettingsTarget}
                    desktopUpdates={desktopUpdates}
                    onOpenPlugin={showPlugin}
                    onOpenChat={(chatId, agentId, title) => {
                      openChat(shellHost.id, chatId, agentId, title);
                      setPage("agents");
                    }}
                    onOpenArchivedAgent={(target) => {
                      openAgentChat(shellHost.id, target);
                      setPage("agents");
                    }}
                  />
                </Suspense>
              </MountOnVisit>
            </>
          )}
        </WorkbenchShell>
        {!isHub && changeActionsDialog.open && (
          <Suspense fallback={null}>
            <ChangeActionsDialog
              open={changeActionsDialog.open}
              onOpenChange={(open) =>
                setChangeActionsDialog((prev) => ({ ...prev, open }))
              }
              agent={changeActionsDialogAgent}
              project={changeActionsDialogProject}
              settings={
                shellOverviewData?.changeActionSettings ??
                defaultChangeActionSettings
              }
            />
          </Suspense>
        )}
        {externalResourceRef && (
          <Suspense fallback={null}>
            <ExternalResourceDialog
              reference={externalResourceRef}
              onClose={() => setExternalResourceRef(null)}
            />
          </Suspense>
        )}
        {!isHub && (
          <DeviceEndorsementDialog
            open={deviceEndorsement.dialogOpen}
            devices={deviceEndorsement.pendingDevices}
            selectedDevice={deviceEndorsement.selectedDevice}
            currentDeviceName={deviceEndorsement.currentDeviceName}
            accountEmail={deviceEndorsement.cloud?.email}
            endorsing={deviceEndorsement.endorsing}
            rejecting={deviceEndorsement.rejecting}
            onSelectDevice={deviceEndorsement.selectDevice}
            onOpenChange={(nextOpen) => {
              if (!nextOpen) deviceEndorsement.closeDialog();
            }}
            onLater={deviceEndorsement.deferAll}
            onApprove={deviceEndorsement.endorseDevice}
            onReject={deviceEndorsement.rejectDevice}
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
      <AgentOrderContext value={agentOrder.agentsForHost(selectedHostId)}>
        {windowsDesktop ? (
          <div className="desktop-shell">
            <DesktopTitlebar
              dark={dark}
              sidebarOpen={sidebar}
              onNewChat={
                anyOverviewReady && agent && !agent.archived
                  ? () => openNewWorkspaceChat(selected)
                  : undefined
              }
              onCloseTab={
                canUseAgentActions && activeTab
                  ? () => closeWorkspaceTab(activeTab.id)
                  : undefined
              }
              onSearch={
                anyOverviewReady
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
  hostId,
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
  hostId: HostId;
  tab: WorkspaceTab;
  sessionId?: string;
  agent: Agent;
  agents: Agent[];
  dark: boolean;
  active: boolean;
  openFile: (
    hostId: HostId,
    file: FileSelection & { source?: SkillFileSource | HostFileSource },
    source: AgentFileSource,
  ) => void;
  onFeedback: (
    hostId: HostId,
    target: DiffFeedbackTarget,
    content: JSONContent[],
  ) => Promise<void>;
  onReference: (hostId: HostId, view: SessionView, reference: Reference) => void;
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
            : (reference: Reference) =>
                onReference(hostId, view.data!, reference),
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
            onOpenExternalFile={(next) => openFile(hostId, next, fileSource)}
            dark={dark}
            initialFile={tab.file}
            initialDirectoryOpen={!tab.file}
            initialPreview={externalFile ? true : undefined}
            active={active}
            review={{
              scopeKey: `${hostId}:${scopedAgent.id}:${sessionId ?? ""}:${workingCopyId ?? ""}`,
              canSubmit: !scopedAgent.archived,
              onSubmit: (content) =>
                onFeedback(
                  hostId,
                  {
                    agentId: scopedAgent.id,
                    sessionId,
                    chatId: tab.reviewChatId,
                  },
                  content,
                ),
            }}
          />
        ) : (
          <Diff
            agent={scopedAgent}
            dark={dark}
            canReview={!tab.reviewChatId || !!sessionId}
            reviewChatId={tab.reviewChatId}
            openFile={(root, path) =>
              openFile(hostId, { root, path }, fileSource)
            }
            initialTurn={tab.diff}
            target={tab.diffTarget}
            onFeedback={(target, content) =>
              onFeedback(hostId, target, content)
            }
          />
        )}
      </WorkspaceSession.Provider>
    </ComposerContext.Provider>
  );
});
