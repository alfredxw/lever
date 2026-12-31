import {
  memo,
  useCallback,
  useContext,
  useEffect,
  useEffectEvent,
  useId,
  useMemo,
  useRef,
  useState,
} from "react";
import { AnimatePresence, motion, useReducedMotion } from "motion/react";
import type { JSONContent } from "@tiptap/core";
import { useEventCallback } from "@/hooks/useEventCallback";
import {
  notifyManager,
  useIsMutating,
  useQueryClient,
  useMutation,
  useQueries,
  useQuery,
  type InfiniteData,
} from "@tanstack/react-query";
import {
  ArrowUp,
  Clock,
  Columns2,
  CornerUpRight,
  Folder,
  Folders,
  GitBranch,
  ListPlus,
  Check,
  X,
  LoaderCircle,
  Maximize2,
  MessageCircle,
  MessagesCircle,
  Minimize2,
  Pause,
  Play,
  Plus,
  Square,
  Upload,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  APIError,
  clientApiUrl,
  fetchApiBlob,
  fetchLocalOverview,
} from "@/api/client";
import {
  optimisticRunId,
  rememberRunSendKey,
  removeOptimisticRunFromCaches,
  seedOptimisticRunInCaches,
  seedOptimisticSteerInCaches,
  seedSentRunInCaches,
} from "@/api/sendCache";
import { canWriteHostNotes, useHost } from "@/api/hostContext";
import {
  MaxComparisonAgents,
  MaxIsolatedComparisonContenders,
} from "@/api/types.gen";
import type {
  Agent,
  Attachment,
  ChatView,
  Comparison,
  ComparisonContender,
  ComparisonInput,
  ComparisonScopeInfo,
  ContextResetResult,
  Overview,
  Profile,
  Reference,
  Run,
  RunDependency,
  Selection,
  SendInput,
  Session,
  SessionRuns,
} from "@/api/types.gen";
import {
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
} from "@/components/ui/input-group";
import { Toggle } from "@/components/ui/toggle";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { ErrorNotice } from "@/components/common";
import { cn } from "@/lib/utils";
import { Attachments, type PendingAttachmentUpload } from "./Attachments";
import { isAbortError, uploadAttachmentFile } from "./attachmentUpload";
import {
  isInlineVideoAttachment,
  isSupportedImageAttachment,
  isVideoAttachment,
} from "./videoAttachment";
import { useImagePreview } from "./ImagePreview";
import { ModelPicker } from "./ModelPicker";
import { ComposerInput, type ComposerInputHandle } from "./ComposerInput";
import { PendingSecretsBar, SecretDialog } from "./SecretDialog";
import type { PendingSecret } from "./secretDetection";
import { useSecretProviders } from "@/features/settings/SecretsSettings";
import {
  extractSideCommand,
  type ComposerBrowser,
  type ComposerCommand,
} from "./composerActions";
import { extractDroppedFiles, hasDraggedFiles } from "./composerFiles";
import {
  MAX_ATTACHMENT_BYTES,
  MAX_ATTACHMENT_COUNT,
  MAX_ATTACHMENT_IMAGE_TOTAL_BYTES,
  MAX_ATTACHMENT_TOTAL_BYTES,
  MAX_IMAGE_ATTACHMENT_BYTES,
  nextPastedTextFileName,
} from "./composerTextPaste";
import { ComposerContext, KeepConversationOpen } from "./ComposerContext";
import {
  clearSubmission,
  finishFirstSendDraft,
  sameDraftInput,
  isComparisonInput,
  readSavedComparisonMode,
  recoverTopicLauncherDraft,
  readSubmission,
  saveComparisonMode,
  saveComposerDraft,
  saveSubmission,
  useComposerDraft,
  useDraftScope,
  type ComparisonModeChoice,
  type Draft,
  type DraftComparisonSlot,
  type DraftSelection,
} from "./composerDraft";
import { useComposerModel } from "./useComposerModel";
import { useComparisonModels } from "./useComparisonModels";
import {
  allowsRemoteDelegation,
  canAcceptDelegations,
  effectiveDelegationPolicy,
  useRemoteDelegationTargets,
} from "@/features/agents/delegationPolicy";
import {
  isLeverReference,
  messagePrompt,
  serializePrompt,
  textPrompt,
} from "./prompt";
import { QuotedMessage } from "./QuotedMessage";
import { QueuedMessages } from "./QueuedMessages";
import { hasDifferentModelSettings, steerModelHint } from "./steer";
import {
  buildInitialComparisonSlots,
  ComparisonPicker,
} from "./ComparisonPicker";
import { WaitRunPicker } from "./WaitRunPicker";
import {
  defaultWaitRunIds,
  isDependencyBlocked,
  isRunWaitingBlocked,
  listWaitableRuns,
  runDisplayTitle,
  selectWaitRunOverview,
} from "./waitRuns";
import {
  useComposerShortcuts,
  usePreferences,
} from "@/features/settings/Preferences";
import {
  formatShortcut,
  pasteAsTextShortcut,
} from "@/features/settings/shortcuts";
import { ContextMeter } from "./ContextMeter";
import { modelSelection } from "./useComposerModel";
import { registerComposerHandle } from "@/components/workbench/commandBridge";
import {
  PermissionMenu,
  permissionResolutionNotice,
} from "@/features/runtime/Permissions";
import {
  modelSpeeds,
  resolveModelSpeed,
  withSpeed,
  type SpeedTier,
} from "@/features/runtime/speed";
import { directoryName } from "@/lib/paths";
import {
  isAgentPermissionSupported,
  resolveAgentPermissionForCatalog,
  resolveAgentPermissionResolution,
  usePermissionMapping,
  type PermissionSource,
} from "@/features/runtime/permissionMapping";
import type { EffortSource } from "@/features/runtime/effortMapping";
import { persistAgentSelection } from "@/features/runtime/queries";
import {
  agentProfileSelection,
  rememberModel,
  useRuntimePreferences,
} from "@/features/runtime/runtimePreferences";
import { WorkingDirectoryPicker } from "@/features/worktrees/WorkingDirectoryPicker";
import {
  availableGroup,
  groupSummary,
  useWorkingCopies,
} from "@/features/worktrees/queries";
import { primaryDirectory } from "@/features/worktrees/scope";
import { canPauseReply, interruptReply, recoverRun } from "./runControls";
import {
  getActiveBackgroundTasks,
  isBackgroundWaitingRun,
} from "./backgroundTasksModel";
import { displayChatTitle } from "./conversationTitle";
import { noteAssetURL, uploadNoteAsset } from "@/features/tasks/noteAsset";
import type {
  NoteDraftAsset,
  NoteDraftOrigin,
  SourceNoteDraftRef,
} from "@/features/tasks/noteInputDrafts";
import {
  removeInputDraftFromNote,
  resolveOrCreateDefaultDraftNote,
  saveInputDraftToDefaultNote,
} from "@/features/tasks/useTaskNote";

const MotionInputGroupButton = motion.create(InputGroupButton);
const emptySubmittedPrompt = textPrompt("");

const followUpActions = {
  queue: { label: "queue.add", shortLabel: "queue.queueLabel", Icon: ListPlus },
  steer: {
    label: "queue.steer",
    shortLabel: "queue.steerLabel",
    Icon: CornerUpRight,
  },
} as const;

type RunPermissionChange = { run: Run } & (
  | { permission: string }
  | { allow: boolean }
);

export type TopicZoom = {
  expanded: boolean;
  title?: string;
  onToggle?: () => void;
};

export type TopicLauncherToggle = {
  active: boolean;
  hasOtherDraft?: boolean;
  onToggle: () => void;
};

type ComposerProps = {
  agentId: string;
  agents?: Agent[];
  chatId: string;
  draftAgentId?: string;
  sharedScope?: SendInput["sharedScope"];
  session?: Session;
  profile: Profile;
  reply?: boolean;
  fixedSession?: boolean;
  defaultToMain?: boolean;
  newSessionOnly?: boolean;
  draftKeyOverride?: string;
  renderedTopicCommandId?: string;
  topicLauncher?: { topicId: string };
  newTopicToggle?: TopicLauncherToggle;
  topicZoom?: TopicZoom;
  activeRun?: Run;
  resumableRun?: Run;
  queuedRuns?: Run[];
  hasActiveDelegations?: boolean;
  hasHistory?: boolean;
  archived?: boolean;
  autoFocus?: boolean;
  visible?: boolean;
  onSent: (result: Run | Comparison, launchedFromTopicId?: string) => void;
  onOpenHandoffTopic?: (run: Run) => void;
};

function shallowEqualRecord<T extends object>(a?: T, b?: T): boolean {
  if (a === b) return true;
  if (!a || !b) return false;
  const recA = a as Record<string, unknown>;
  const recB = b as Record<string, unknown>;
  const keysA = Object.keys(recA);
  const keysB = Object.keys(recB);
  if (keysA.length !== keysB.length) return false;
  for (const key of keysA) {
    if (!Object.is(recA[key], recB[key])) return false;
  }
  return true;
}

// Composer and QueuedMessages only read run control/routing metadata from
// activeRun, never streaming run.items. Ignore item-text mutations so typing
// during 60fps streaming does not re-render Composer on every animation frame.
function sameComposerActiveRun(a?: Run, b?: Run): boolean {
  if (a === b) return true;
  if (!a || !b) return false;
  return (
    a.id === b.id &&
    a.chatId === b.chatId &&
    a.sessionId === b.sessionId &&
    a.status === b.status &&
    a.channel === b.channel &&
    a.canPause === b.canPause &&
    a.pauseRequested === b.pauseRequested &&
    a.canFinishWaiting === b.canFinishWaiting &&
    getActiveBackgroundTasks(a).length === getActiveBackgroundTasks(b).length &&
    a.canSteer === b.canSteer &&
    a.steerPending === b.steerPending &&
    a.permissionMutable === b.permissionMutable &&
    a.allowApprovals === b.allowApprovals &&
    shallowEqualRecord(a.selection, b.selection)
  );
}

function sameRunRefs(a?: Run[], b?: Run[]): boolean {
  if (a === b) return true;
  const lenA = a?.length ?? 0;
  const lenB = b?.length ?? 0;
  if (lenA !== lenB) return false;
  if (lenA === 0) return true;
  for (let i = 0; i < lenA; i += 1) {
    if (a![i] !== b![i]) return false;
  }
  return true;
}

export function areComposerPropsEqual(
  prev: ComposerProps,
  next: ComposerProps,
): boolean {
  return (
    prev.agentId === next.agentId &&
    prev.agents === next.agents &&
    prev.chatId === next.chatId &&
    prev.draftAgentId === next.draftAgentId &&
    shallowEqualRecord(prev.sharedScope, next.sharedScope) &&
    prev.session === next.session &&
    prev.profile === next.profile &&
    prev.reply === next.reply &&
    prev.fixedSession === next.fixedSession &&
    prev.defaultToMain === next.defaultToMain &&
    prev.newSessionOnly === next.newSessionOnly &&
    prev.draftKeyOverride === next.draftKeyOverride &&
    prev.renderedTopicCommandId === next.renderedTopicCommandId &&
    prev.topicLauncher?.topicId === next.topicLauncher?.topicId &&
    shallowEqualRecord(prev.topicZoom, next.topicZoom) &&
    (prev.newTopicToggle === next.newTopicToggle ||
      (Boolean(prev.newTopicToggle) &&
        Boolean(next.newTopicToggle) &&
        prev.newTopicToggle!.active === next.newTopicToggle!.active &&
        prev.newTopicToggle!.hasOtherDraft ===
          next.newTopicToggle!.hasOtherDraft &&
        prev.newTopicToggle!.onToggle === next.newTopicToggle!.onToggle)) &&
    sameComposerActiveRun(prev.activeRun, next.activeRun) &&
    prev.resumableRun === next.resumableRun &&
    sameRunRefs(prev.queuedRuns, next.queuedRuns) &&
    prev.hasActiveDelegations === next.hasActiveDelegations &&
    prev.hasHistory === next.hasHistory &&
    prev.archived === next.archived &&
    prev.autoFocus === next.autoFocus &&
    prev.visible === next.visible &&
    prev.onSent === next.onSent &&
    prev.onOpenHandoffTopic === next.onOpenHandoffTopic
  );
}

function clearedAfterSend(previous: Draft): Draft {
  return {
    ...previous,
    content: textPrompt(""),
    files: [],
    quote: null,
    sourceNoteDraft: undefined,
    side: undefined,
    workingCopyId: undefined,
    comparisonSlots: undefined,
    comparisonMode: undefined,
    comparisonAgents: undefined,
    comparisonSelection: undefined,
    comparisonModels: undefined,
    comparisonSharedScope: undefined,
    afterRunIds: undefined,
    topicSelection: undefined,
  };
}

export const Composer = memo(function Composer({
  agentId,
  agents = [],
  chatId,
  draftAgentId,
  sharedScope,
  session,
  profile,
  reply,
  fixedSession,
  defaultToMain,
  newSessionOnly,
  draftKeyOverride,
  renderedTopicCommandId,
  topicLauncher,
  newTopicToggle,
  topicZoom,
  activeRun,
  resumableRun,
  queuedRuns = [],
  hasActiveDelegations,
  hasHistory,
  archived,
  autoFocus,
  visible,
  onSent,
  onOpenHandoffTopic,
}: ComposerProps) {
  const { t } = useTranslation();
  const host = useHost();
  const composer = useContext(ComposerContext);
  const keepOpen = useContext(KeepConversationOpen);
  const preview = useImagePreview();
  const { preferences: appPreferences } = usePreferences();
  const shortcuts = useComposerShortcuts();
  const reduceMotion = useReducedMotion();
  const queryClient = useQueryClient();
  const key = draftKeyOverride ?? (reply ? session!.id : chatId);
  const scope = useDraftScope();
  const draftKey = scope + key;
  useEffect(() => {
    if (!reply && !fixedSession && !newSessionOnly && !draftAgentId)
      recoverTopicLauncherDraft(chatId, scope);
  }, [chatId, draftAgentId, fixedSession, newSessionOnly, reply, scope]);
  const [stagingSecrets, setStagingSecrets] = useState(false);
  const sending =
    useIsMutating({ mutationKey: ["message", key] }) > 0 || stagingSecrets;
  const [savedDraft, setDraft, currentDraft] = useComposerDraft(
    draftKey,
    defaultToMain,
  );
  // Clear the editor immediately, but keep the submitted draft on disk until
  // the server acknowledges it. Closing the tab can skip every callback.
  const [optimisticDraft, setOptimisticDraft] = useState<{
    key: string;
    sent: Draft;
    cleared: Draft;
  }>();
  const draft = useMemo(
    () =>
      optimisticDraft?.key === draftKey &&
      sameDraftInput(savedDraft, optimisticDraft.sent)
        ? optimisticDraft.cleared
        : savedDraft,
    [draftKey, savedDraft, optimisticDraft],
  );
  const preferences = useRuntimePreferences(agentId);
  const pending = readSubmission(draftKey);
  const prompt = useMemo(() => serializePrompt(draft.content), [draft.content]);
  const launchTopic = !!topicLauncher && !draft.editing && !pending;
  const canStartSide = Boolean(
    hasHistory &&
      session &&
      !topicLauncher &&
      !draftAgentId &&
      !draft.editing &&
      !archived,
  );
  const sidePrefix = extractSideCommand(prompt);
  const inlineSide = Boolean(
    canStartSide &&
      !draft.side &&
      !draft.comparisonSlots &&
      sidePrefix.matched &&
      (sidePrefix.hasDelimiter ||
        draft.files.length > 0 ||
        Boolean(draft.quote)),
  );
  const sideMode = Boolean(
    canStartSide && !draft.comparisonSlots && (draft.side || inlineSide),
  );
  const effectivePrompt =
    sideMode && sidePrefix.matched
      ? { text: sidePrefix.text, references: sidePrefix.references }
      : prompt;
  const topicMode =
    sideMode ||
    (!reply && !fixedSession && (newSessionOnly || launchTopic || draft.topic));
  const operation = sideMode
    ? "topic"
    : reply
      ? session?.kind === "main"
        ? "main"
        : "reply"
      : topicMode
        ? "topic"
        : "main";
  const selectionField =
    topicMode && !draft.editing ? "topicSelection" : "sessionSelection";
  const comparisonSlots =
    topicMode && !sideMode && !draft.editing
      ? draft.comparisonSlots
      : undefined;
  const comparisonAgents = comparisonSlots
    ? Array.from(new Set(comparisonSlots.map((slot) => slot.agentId)))
    : undefined;
  const comparisonScopeInfoQuery = useQuery({
    queryKey: [
      "comparison-scope-info",
      host.id,
      agentId,
      draftAgentId ? "" : chatId,
    ],
    queryFn: ({ signal }) => {
      const q = !draftAgentId && chatId
        ? `?chatId=${encodeURIComponent(chatId)}`
        : "";
      return host.api<ComparisonScopeInfo>(
        `/agents/${encodeURIComponent(agentId)}/comparison-info${q}`,
        undefined,
        "GET",
        signal,
      );
    },
    enabled: Boolean(comparisonSlots && host.capabilities.online && host.capabilities.canControl),
    staleTime: 10_000,
    retry: false,
  });
  const comparisonScopeInfo = comparisonScopeInfoQuery.data;
  const canUseIsolatedWorktrees = Boolean(
    comparisonScopeInfo?.hasGitRepo && host.capabilities.canControl,
  );
  const comparisonMode: ComparisonModeChoice = (() => {
    if (!comparisonSlots) return "chat";
    if (!canUseIsolatedWorktrees) return "chat";
    if (draft.comparisonMode) return draft.comparisonMode;
    const saved = readSavedComparisonMode();
    if (saved) return saved;
    return comparisonScopeInfo?.hasSetup ? "chat" : "worktree";
  })();
  const comparisonMaxSlots =
    comparisonMode === "worktree"
      ? MaxIsolatedComparisonContenders
      : MaxComparisonAgents;
  const shareScope = Boolean(
    comparisonSlots &&
      comparisonMode === "chat" &&
      draft.comparisonSharedScope,
  );
  const replaceRunId = draft.editing?.sent ? draft.editing.runId : undefined;
  const editingSent = !!replaceRunId;
  const [modelOpen, setModelOpen] = useState(false);
  const [secretDialogOpen, setSecretDialogOpen] = useState(false);
  const [pendingSecrets, setPendingSecrets] = useState<PendingSecret[]>([]);
  const secretProvidersQuery = useSecretProviders(secretDialogOpen);
  const onePasswordEnabled = Boolean(
    secretProvidersQuery.data?.config.onePassword?.enabled &&
      secretProvidersQuery.data?.onePassword?.cliInstalled,
  );
  useEffect(() => {
    setPendingSecrets([]);
  }, [draftKey]);
  const [modelFocus, setModelFocus] = useState<"search" | "effort">("search");
  const [permissionOpen, setPermissionOpen] = useState(false);
  const [actionMenu, setActionMenu] = useState<ComposerBrowser | null>(null);
  const actionsId = useId();
  type UploadJob = PendingAttachmentUpload & {
    draftKey: string;
    file: File;
    singleShotPath: string;
    chunkedPath: string;
    pendingUploadId?: string;
    controller?: AbortController;
    applySaved: (saved: Attachment) => void;
  };
  const uploadJobsRef = useRef<Map<string, UploadJob>>(new Map());
  const [pendingUploads, setPendingUploads] = useState<
    Array<PendingAttachmentUpload & { draftKey: string }>
  >([]);
  const activePending = useMemo(
    () => pendingUploads.filter((item) => item.draftKey === key),
    [pendingUploads, key],
  );
  const uploading = activePending.some(
    (item) => item.status === "queued" || item.status === "uploading",
  );
  const syncPendingUploads = useCallback(() => {
    setPendingUploads(
      Array.from(uploadJobsRef.current.values(), (job) => ({
        id: job.id,
        draftKey: job.draftKey,
        name: job.name,
        size: job.size,
        isImage: job.isImage,
        isVideo: job.isVideo,
        previewUrl: job.previewUrl,
        loaded: job.loaded,
        total: job.total,
        status: job.status,
        error: job.error,
      })),
    );
  }, []);
  useEffect(() => {
    const jobs = uploadJobsRef.current;
    return () => {
      for (const job of jobs.values()) {
        job.controller?.abort();
        if (job.previewUrl) URL.revokeObjectURL(job.previewUrl);
      }
      jobs.clear();
    };
  }, []);
  const controlsDisabled = Boolean(sending || archived || visible === false);
  const actionsDisabled = uploading || controlsDisabled;
  useEffect(() => {
    setActionMenu(null);
  }, [key, actionsDisabled]);
  // Model and permission controls stay available while attachments upload.
  useEffect(() => {
    setModelOpen(false);
    setModelFocus("search");
    setPermissionOpen(false);
  }, [key, controlsDisabled]);
  const [dragging, setDragging] = useState(false);
  const dragDepth = useRef(0);
  const canDropFiles = !archived && !sending && visible !== false;
  useEffect(() => {
    if (!dragging) return;
    const clear = () => {
      dragDepth.current = 0;
      setDragging(false);
    };
    window.addEventListener("dragend", clear);
    window.addEventListener("drop", clear);
    return () => {
      window.removeEventListener("dragend", clear);
      window.removeEventListener("drop", clear);
    };
  }, [dragging]);
  useEffect(() => {
    if (!canDropFiles && dragging) {
      dragDepth.current = 0;
      setDragging(false);
    }
  }, [canDropFiles, dragging]);
  const fileInput = useRef<HTMLInputElement>(null);
  const textbox = useRef<ComposerInputHandle>(null);
  const composerRoot = useRef<HTMLDivElement>(null);
  useEffect(() => {
    // Reload can skip React cleanup while the editor still has a pending change.
    const flushDraft = () => textbox.current?.flush();
    window.addEventListener("pagehide", flushDraft);
    return () => window.removeEventListener("pagehide", flushDraft);
  }, []);
  const typingState = useRef<{ sessionId?: string; active: boolean; lastSent: number }>({
    active: false,
    lastSent: 0,
  });
  const notifyTyping = useEffectEvent((targetSessionId: string | undefined, active: boolean) => {
    const state = typingState.current;
    if (!active) {
      const clearId = targetSessionId ?? state.sessionId;
      if (state.active && clearId) {
        state.active = false;
        state.lastSent = 0;
        state.sessionId = undefined;
        void host.api(`/sessions/${clearId}/typing`, { active: false }).catch(() => {});
      }
      return;
    }
    if (!targetSessionId || !hasActiveDelegations || topicMode || archived || visible === false) {
      return;
    }
    const nowMs = Date.now();
    if (state.active && state.sessionId === targetSessionId && nowMs - state.lastSent < 3500) {
      return;
    }
    state.active = true;
    state.sessionId = targetSessionId;
    state.lastSent = nowMs;
    void host.api(`/sessions/${targetSessionId}/typing`, { active: true }).catch(() => {});
  });
  const choosingDirectory =
    topicMode && !sideMode && !draft.editing && !comparisonAgents;
  const copyId = choosingDirectory ? draft.workingCopyId : undefined;
  const copies = useWorkingCopies(
    profile.projectId || agentId,
    choosingDirectory && !archived && visible !== false,
    false,
    profile.projectId ? "project" : "agent",
  );
  const copy = copies.data?.find((item) => item.id === copyId);
  const copyAvailable = availableGroup(copy);
  const scopeSession = !topicMode || shareScope || sideMode ? session : undefined;
  const currentScope = scopeSession ?? copy ?? profile;
  const cwd = primaryDirectory(currentScope);
  useEffect(() => {
    const currentId = scopeSession?.id;
    if (!hasActiveDelegations || topicMode || !currentId || visible === false) {
      notifyTyping(undefined, false);
    } else if (typingState.current.sessionId && typingState.current.sessionId !== currentId) {
      notifyTyping(typingState.current.sessionId, false);
    }
    return () => {
      notifyTyping(undefined, false);
    };
  }, [hasActiveDelegations, scopeSession?.id, topicMode, visible]);
  const profileSelection = agentProfileSelection(profile);
  const sessionSelection =
    (!topicMode || sideMode) && session?.selection.provider
      ? session.selection
      : undefined;
  const currentSelection = sessionSelection ?? profileSelection;
  function selectionForProvider(
    provider: string,
    previous?: Selection,
  ): Selection {
    if (previous) return previous;
    if (provider === currentSelection.provider) return currentSelection;
    if (provider === profile.provider) return profileSelection;
    return {
      provider,
      model: "",
      effort: "",
      fast: false,
      ...preferences?.models[provider],
    };
  }
  const submitted =
    pending && "operation" in pending && pending.operation === operation
      ? pending.selection
      : undefined;
  const override = draft[selectionField];
  // Keep the original request selection for an idempotent retry after a lost response.
  const replaySelection =
    submitted &&
    (!override || JSON.stringify(override) === JSON.stringify(submitted))
      ? submitted
      : undefined;
  const ownSelection = override ?? submitted ?? sessionSelection;
  const candidateSelection = ownSelection ?? profileSelection;
  const candidateEffortSource =
    !replaySelection &&
    candidateSelection === override &&
    override?.effortSource
      ? override.effortSource
      : undefined;
  const providerDefaultFallback: Selection | undefined =
    !ownSelection && profileSelection.provider && profileSelection.model
      ? {
          provider: profileSelection.provider,
          model: "",
          effort: "",
          fast: false,
        }
      : undefined;
  const {
    providers,
    runtime,
    catalog,
    model,
    selection: resolvedSelection,
    runtimeUnavailable,
    modelUnavailable,
    checkingPreference,
  } = useComposerModel(
    candidateSelection,
    cwd,
    providerDefaultFallback,
    candidateEffortSource,
  );
  const {
    permissionSource,
    effortSource: _effortSource,
    ...selection
  }: DraftSelection = replaySelection ?? resolvedSelection;
  const pendingEffortSyncRef = useRef("");
  useEffect(() => {
    if (
      !candidateEffortSource ||
      draft.editing ||
      !catalog.isSuccess ||
      !model ||
      catalog.data?.provisional
    )
      return;
    const sig = JSON.stringify([
      agentId,
      selection.provider,
      selection.model,
      selection.effort,
      selection.fast,
      selection.speed ?? "",
    ]);
    if (pendingEffortSyncRef.current === sig) return;
    pendingEffortSyncRef.current = sig;
    rememberModel(agentId, selection, undefined, model.efforts);
    void persistAgentSelection(agentId, selection, host.client);
  }, [
    agentId,
    candidateEffortSource,
    catalog.data?.provisional,
    catalog.isSuccess,
    draft.editing,
    model,
    selection,
  ]);
  const preferFavorites =
    preferences?.favoriteSelections?.[selection.provider] === selection.model;
  const mapped = usePermissionMapping(
    permissionSource,
    selection.provider,
    cwd,
    catalog.data,
  );
  const configureRuntime = composer
    ? () => composer.openRuntimeSettings(selection.provider)
    : undefined;
  function setSelection(
    next: Selection,
    source?: PermissionSource,
    effortSource?: EffortSource,
  ) {
    setDraft((d) => ({
      ...d,
      [selectionField]: {
        ...next,
        permissionSource: source,
        effortSource,
      },
    }));
  }
  const comparisonOwnerSelection = draft.comparisonSelection ?? selection;
  const inputProvider = (
    comparisonSlots ? comparisonOwnerSelection : selection
  ).provider;
  const pendingComparison = isComparisonInput(pending) ? pending : undefined;
  const comparisonLookup = useComparisonModels(
    agents,
    comparisonSlots,
    agentId,
    comparisonOwnerSelection,
    providers,
    {
      submitted:
        comparisonSlots && pendingComparison?.contenders?.length === comparisonSlots.length
          ? pendingComparison.contenders
          : undefined,
      sharedCwd:
        shareScope || comparisonMode === "worktree" ? cwd : undefined,
    },
  );
  const resolvedComparisonSlots = comparisonLookup.slots;
  const comparisonContenders: ComparisonContender[] | undefined =
    comparisonSlots &&
    resolvedComparisonSlots.length === comparisonSlots.length &&
    resolvedComparisonSlots.every((item) => item.available && item.selection)
      ? resolvedComparisonSlots.map((item) => ({
          agentId: item.agent.id,
          selection: item.selection!,
        }))
      : undefined;
  const comparisonMessage = comparisonSlots && {
    chatId: draftAgentId ? "" : chatId,
    ...(draftAgentId ? { agentId: draftAgentId } : {}),
    mode: comparisonMode,
    ...(shareScope ? { sharedScope: true } : {}),
    text: prompt.text,
    attachmentIds: draft.files.map((file) => file.id),
    ...(prompt.references.length ? { references: prompt.references } : {}),
    ...(draft.quote ? { quote: draft.quote } : {}),
  };
  // A retry reuses exactly what was sent, including pre-upgrade commands.
  const replayComparison =
    comparisonMessage &&
    pendingComparison &&
    pendingComparison.contenders?.length === comparisonSlots?.length &&
    JSON.stringify({
      ...pendingComparison,
      commandId: undefined,
      contenders: undefined,
      agentIds: undefined,
      selections: undefined,
    }) === JSON.stringify(comparisonMessage) &&
    (comparisonSlots ?? []).every((slot, index) => {
      const saved = pendingComparison.contenders?.[index];
      const choice = slot.selection;
      if (!saved || saved.agentId !== slot.agentId) return false;
      if (!choice) return true;
      return (
        saved.selection.provider === choice.provider &&
        saved.selection.permission === choice.permission &&
        !hasDifferentModelSettings(saved.selection, choice)
      );
    })
      ? pendingComparison
      : undefined;
  const canStartComparison =
    !reply &&
    !fixedSession &&
    !topicLauncher &&
    !draft.editing &&
    !mapped.pending &&
    !archived &&
    !comparisonSlots &&
    (agents.filter((agent) => !agent.archived).length >= 2 ||
      (providers?.some((item) => item.available) ?? !runtimeUnavailable));
  const overview = useQuery({
    queryKey: ["overview"],
    queryFn: fetchLocalOverview,
    staleTime: Infinity,
    select: selectWaitRunOverview,
    enabled: visible !== false && !archived,
    subscribed: visible !== false && !archived,
  });
  const afterRunIds =
    !comparisonAgents && !editingSent ? draft.afterRunIds : undefined;
  const [afterPickerKey, setAfterPickerKey] = useState(0);
  const waitCandidates = useMemo(
    () =>
      listWaitableRuns(overview.data, currentScope, {
        excludeSessionId: reply ? session?.id : undefined,
        excludeRunId: draft.editing?.runId,
      }),
    [overview.data, currentScope, reply, session?.id, draft.editing?.runId],
  );
  const missingAfterIds = useMemo(() => {
    if (!afterRunIds?.length) return [];
    const live = new Set(overview.data?.runs.map((run) => run.id) ?? []);
    return afterRunIds.filter((id) => !live.has(id));
  }, [afterRunIds, overview.data?.runs]);
  const resolvedMissing = useQueries({
    queries: missingAfterIds.map((id) => ({
      queryKey: ["run", id],
      queryFn: ({ signal }: { signal: AbortSignal }) =>
        host.api<Run>(`/runs/${id}`, undefined, "GET", signal),
      staleTime: 10_000,
      retry: false,
    })),
  });
  const resolvedAfterRuns = useMemo(() => {
    const map = new Map<
      string,
      Pick<RunDependency, "runId" | "title" | "status" | "blocked">
    >();
    if (!afterRunIds?.length) return map;
    const selected = new Set(afterRunIds);
    for (const run of overview.data?.runs ?? []) {
      if (!selected.has(run.id)) continue;
      map.set(run.id, {
        runId: run.id,
        title: runDisplayTitle(run, overview.data),
        status: run.status,
        blocked: isDependencyBlocked(run.status) || isRunWaitingBlocked(run),
      });
    }
    for (const item of waitCandidates) {
      if (!selected.has(item.run.id)) continue;
      map.set(item.run.id, {
        runId: item.run.id,
        title: item.title,
        status: item.run.status,
        blocked: false,
      });
    }
    for (let i = 0; i < missingAfterIds.length; i++) {
      const run = resolvedMissing[i]?.data;
      if (run) {
        map.set(run.id, {
          runId: run.id,
          title: runDisplayTitle(run, overview.data),
          status: run.status,
          blocked: isDependencyBlocked(run.status) || isRunWaitingBlocked(run),
        });
      }
    }
    return map;
  }, [afterRunIds, waitCandidates, missingAfterIds, resolvedMissing, overview.data]);
  const canStartAfter =
    !archived &&
    !editingSent &&
    !comparisonAgents &&
    afterRunIds === undefined &&
    waitCandidates.length > 0;
  const blockedAfterRun = Boolean(
    afterRunIds?.some((id) => {
      const info = resolvedAfterRuns.get(id);
      return isDependencyBlocked(info?.status ?? "", info?.blocked);
    }),
  );
  const afterError = blockedAfterRun ? t("after.blockedDraft") : "";
  const capabilities = catalog.data?.capabilities ?? runtime?.capabilities;
  const hasLeverReferences = effectivePrompt.references.some(isLeverReference);
  const delegationDefaults = overview.data?.delegationSettings;
  const senderDelegationPolicy = effectiveDelegationPolicy(
    profile,
    delegationDefaults,
  );
  const canQueryRemoteCollaborators =
    visible !== false &&
    !archived &&
    !comparisonAgents &&
    (topicMode || (!session?.parentRunId && !session?.delegatedFrom)) &&
    (senderDelegationPolicy === "all"
      ? allowsRemoteDelegation(profile)
      : senderDelegationPolicy === "selected" &&
        (profile.delegations?.some((rule) => !!rule.deviceId) ?? false));
  const remoteCollaboratorsQuery = useRemoteDelegationTargets({
    chatId: draftAgentId ? undefined : chatId,
    agentId,
    enabled: canQueryRemoteCollaborators,
  });
  const remoteCollaborators = useMemo(
    () =>
      canQueryRemoteCollaborators ? (remoteCollaboratorsQuery.data ?? []) : [],
    [canQueryRemoteCollaborators, remoteCollaboratorsQuery.data],
  );
  const collaboratorIds = useMemo(() => {
    if (!topicMode && (session?.parentRunId || session?.delegatedFrom))
      return [];
    const senders = comparisonAgents
      ? agents.filter((agent) => comparisonAgents.includes(agent.id))
      : [{ id: agentId, profile }];
    return agents
      .filter(
        (target) =>
          !target.archived &&
          canAcceptDelegations(target.profile) &&
          senders.length > 0 &&
          senders.every((sender) => {
            const pol = effectiveDelegationPolicy(
              sender.profile,
              delegationDefaults,
            );
            if (pol === "all") return target.id !== sender.id;
            if (pol === "selected") {
              return sender.profile.delegations?.some(
                (rule) => !rule.deviceId && rule.agentId === target.id,
              );
            }
            return false;
          }),
      )
      .map((agent) => agent.id);
  }, [
    topicMode,
    session?.parentRunId,
    session?.delegatedFrom,
    comparisonAgents,
    agents,
    agentId,
    profile,
    delegationDefaults,
  ]);
  const isRemoteAgentAllowed = (deviceId: string, targetAgentId: string) => {
    if (!topicMode && (session?.parentRunId || session?.delegatedFrom))
      return false;
    const senders = comparisonAgents
      ? agents.filter((agent) => comparisonAgents.includes(agent.id))
      : [{ id: agentId, profile }];
    if (!senders.length) return false;
    return senders.every((sender) => {
      const pol = effectiveDelegationPolicy(sender.profile, delegationDefaults);
      if (pol === "all") return allowsRemoteDelegation(sender.profile);
      if (pol === "selected") {
        return sender.profile.delegations?.some(
          (rule) =>
            rule.deviceId === deviceId && rule.agentId === targetAgentId,
        );
      }
      return false;
    });
  };
  const referenceError =
    hasLeverReferences &&
    (comparisonSlots
      ? resolvedComparisonSlots.some(
          ({ capabilities }) => capabilities?.mcp === false,
        )
      : capabilities?.mcp === false)
      ? t("composer.unsupportedReferences")
      : effectivePrompt.references.some((ref) => {
            if (ref.kind !== "agent") return false;
            if (ref.deviceId) {
              return !isRemoteAgentAllowed(ref.deviceId, ref.id ?? "");
            }
            return !collaboratorIds.includes(ref.id ?? "");
          })
        ? t("composer.unavailableCollaborator")
        : "";
  const sessionRuntime =
    !comparisonAgents &&
    !topicMode &&
    session?.selection.provider === selection.provider
      ? session.runtime
      : undefined;
  const sessionPermission =
    selection.provider === sessionSelection?.provider
      ? sessionSelection.permission
      : undefined;
  const policy =
    sessionSelection?.provider === selection.provider
      ? sessionSelection.pendingPermission?.policy
      : profile.permission;
  const policyResolution = resolveAgentPermissionResolution(
    policy,
    catalog.data,
  );
  const profilePermission = resolveAgentPermissionForCatalog(
    policy,
    catalog.data,
  );
  const nativePermission =
    mapped.permission || selection.permission || sessionPermission;
  const permission = nativePermission || profilePermission;
  const send = useMutation({
    mutationKey: ["message", key],
    mutationFn: ({
      input,
    }: {
      input: SendInput | ComparisonInput;
      launchedFromTopicId?: string;
      preserveDraft?: boolean;
    }): Promise<Run | Comparison> =>
      isComparisonInput(input)
        ? host.api<Comparison>("/comparisons", input)
        : host.api<Run>("/messages", input),
    onMutate: ({ input, preserveDraft }) => {
      if (preserveDraft) return;
      const previousDraft = currentDraft();
      // Optimistically paint normal idle sends AND active-turn steers on frame 0
      // so pressing Enter immediately clears the composer and renders the user's
      // message directly in the conversation without waiting for POST /messages
      // RTT or flashing the queued messages tray.
      if (
        draftAgentId ||
        !("operation" in input) ||
        (input.operation !== "main" && input.operation !== "reply") ||
        input.editRunId ||
        input.replaceRunId ||
        input.handoffFromSessionId ||
        input.afterRunIds?.length ||
        input.delivery === "queue" ||
        !chatId ||
        !session?.id
      ) {
        return { previousDraft };
      }
      const isOptimisticSteer =
        input.delivery === "steer" &&
        Boolean(
          activeRun &&
            input.steerRunId === activeRun.id &&
            (activeRun.status === "starting" ||
              activeRun.status === "running"),
        );
      if (
        !isOptimisticSteer &&
        (input.delivery === "steer" ||
          running ||
          queuedRuns.length > 0 ||
          Boolean(session.queuePaused))
      ) {
        return { previousDraft };
      }
      const tempId = optimisticRunId(input.commandId);
      const nextSeq = (() => {
        let maxSeq = 0;
        if (input.operation === "main") {
          for (const q of queryClient
            .getQueryCache()
            .findAll({ queryKey: ["chat", chatId] })) {
            const cached = q.state.data as InfiniteData<ChatView> | undefined;
            for (const p of cached?.pages ?? []) {
              for (const r of p.runs ?? []) if (r.sequence > maxSeq) maxSeq = r.sequence;
            }
          }
        }
        for (const q of queryClient
          .getQueryCache()
          .findAll({ queryKey: ["session", session.id, "runs"] })) {
          const cached = q.state.data as InfiniteData<SessionRuns> | undefined;
          for (const p of cached?.pages ?? []) {
            for (const r of p.runs ?? []) if (r.sequence > maxSeq) maxSeq = r.sequence;
          }
        }
        if (isOptimisticSteer && activeRun) {
          maxSeq = Math.max(maxSeq, activeRun.sequence);
        }
        return maxSeq + 1;
      })();
      const optimisticRun: Run = {
        id: tempId,
        commandId: input.commandId,
        sessionId: session.id,
        chatId,
        agentId,
        sequence: nextSeq,
        input: input.text,
        selection: input.selection ?? selection,
        attachments: previousDraft.files,
        references: input.references,
        quote: input.quote,
        operation: input.operation,
        handoff: false,
        status: isOptimisticSteer ? "queued" : "starting",
        ...(isOptimisticSteer && activeRun
          ? { steerRunId: activeRun.id }
          : {}),
        items: [],
        createdAt: new Date().toISOString(),
      };
      if (preview.file) preview.close({ restoreFocus: false });
      notifyManager.batch(() => {
        if (isOptimisticSteer) {
          seedOptimisticSteerInCaches(queryClient, optimisticRun);
        } else {
          seedOptimisticRunInCaches(queryClient, optimisticRun, session);
        }
        setOptimisticDraft({
          key: draftKey,
          sent: previousDraft,
          cleared: clearedAfterSend(previousDraft),
        });
      });
      return {
        previousDraft,
        optimistic: {
          runId: tempId,
          chatId,
          sessionId: session.id,
          previewFile: preview.file,
        },
      };
    },
    onError: (_error, _variables, context) => {
      if (!context?.optimistic) return;
      const { previewFile, ...target } = context.optimistic;
      removeOptimisticRunFromCaches(queryClient, target);
      if (
        previewFile &&
        !preview.file &&
        currentDraft().files.some((file) => file.id === previewFile.id)
      ) {
        preview.open(previewFile);
      }
    },
    onSettled: (_result, _error, _variables, context) => {
      if (context?.optimistic) {
        setOptimisticDraft((current) =>
          current?.sent === context.previousDraft ? undefined : current,
        );
      }
    },
    onSuccess: (result, { input, launchedFromTopicId, preserveDraft }, context) => {
      if (preview.file && !context?.optimistic)
        preview.close({ restoreFocus: false });
      const baseDraft = context?.previousDraft ?? draft;
      const isSessionMessage =
        "operation" in input && input.operation !== "topic";
      const isHandoffTopic =
        "operation" in input && Boolean(input.handoffFromSessionId);
      // Keep a queued choice while it waits. A steer saves its choice in the
      // session itself, where the queue action can update it too.
      const queuedSelection =
        "selection" in result &&
        result.status === "queued" &&
        !result.steerRunId
          ? result.selection
          : undefined;
      const nextDraft = baseDraft.editing
        ? baseDraft.editing.previous
        : {
            ...clearedAfterSend(baseDraft),
            sessionSelection: isSessionMessage
              ? queuedSelection
              : baseDraft.sessionSelection,
          };
      // Seed the canonical Run returned by POST /messages synchronously in the
      // same batch as draft clearing so the new topic/message appears without
      // waiting for a second GET /chats round-trip, then reconcile in background.
      notifyManager.batch(() => {
        if ("operation" in input && "sessionId" in result && input.commandId) {
          rememberRunSendKey(result.id, input.commandId);
        }
        if (context?.optimistic) {
          removeOptimisticRunFromCaches(queryClient, {
            runId: context.optimistic.runId,
            chatId: context.optimistic.chatId,
            sessionId: context.optimistic.sessionId,
          });
        }
        if (
          "operation" in input &&
          "sessionId" in result &&
          !input.editRunId &&
          !input.replaceRunId
        ) {
          seedSentRunInCaches(queryClient, {
            run: result,
            agentId,
            scope: currentScope,
            projectId: profile.projectId,
            workingCopyId: copy?.id,
            workingCopyName: copy?.name,
            sourceSession: session,
            handoffFromSessionId: input.handoffFromSessionId,
            isNewChat: Boolean(draftAgentId),
          });
        }
        void queryClient.invalidateQueries({ queryKey: ["chat", result.chatId] });
        void queryClient.invalidateQueries({ queryKey: ["agent-topics", agentId] });
        if (session) {
          void queryClient.invalidateQueries({ queryKey: ["session", session.id] });
        }
        if ("sessionId" in result && result.sessionId && result.sessionId !== session?.id) {
          void queryClient.invalidateQueries({
            queryKey: ["session", result.sessionId],
          });
        }
        void queryClient.invalidateQueries({ queryKey: ["overview"] });
      });
      if (preserveDraft) {
        if (draftAgentId) saveComposerDraft(scope + result.chatId, baseDraft);
        onSent(result, launchedFromTopicId);
        return;
      }
      // Another window may already be submitting a newer draft.
      if (readSubmission(draftKey)?.commandId !== input.commandId) return;
      clearSubmission(draftKey);
      if (
        !baseDraft.editing &&
        baseDraft.sourceNoteDraft &&
        canWriteHostNotes(host)
      ) {
        const consumed = baseDraft.sourceNoteDraft;
        void removeInputDraftFromNote(
          consumed.noteId,
          consumed.blocks,
          host.client,
        ).catch(() => {
          // Conservative best-effort cleanup: never fail an already sent turn.
        });
      }
      // If the user already started typing a follow-up while the optimistic
      // send was in flight, preserve their new input instead of wiping it.
      if (draftAgentId) {
        finishFirstSendDraft(draftKey, scope + result.chatId, baseDraft, nextDraft);
      } else {
        setDraft((latest) =>
          sameDraftInput(baseDraft, latest) ? nextDraft : latest,
        );
        if (!reply && !fixedSession) recoverTopicLauncherDraft(chatId, scope);
      }
      if ("operation" in input && input.replaceRunId)
        void queryClient.invalidateQueries({ queryKey: ["message-search"] });
      const openHandoffTopic =
        isHandoffTopic &&
        "sessionId" in result &&
        appPreferences.openNewTopicOnCreate &&
        Boolean(onOpenHandoffTopic);
      const root = composerRoot.current;
      if (
        !openHandoffTopic &&
        !draftAgentId &&
        root &&
        !root.closest('[inert], [hidden], [data-visible="false"]') &&
        (document.activeElement === document.body ||
          root.contains(document.activeElement))
      )
        textbox.current?.focus();
      if (isHandoffTopic && "sessionId" in result) {
        if (openHandoffTopic && onOpenHandoffTopic) {
          onOpenHandoffTopic(result);
        } else {
          toast.success(
            t("chat.topicCreated"),
            onOpenHandoffTopic
              ? {
                  action: {
                    label: t("queue.openTopic"),
                    onClick: () => onOpenHandoffTopic(result),
                  },
                }
              : undefined,
          );
          if (!reply) onSent(result, launchedFromTopicId);
        }
        return;
      }
      onSent(result, launchedFromTopicId);
    },
  });
  // Do not discard the saved draft until the server response succeeds.
  const topicAlreadyShown =
    !!renderedTopicCommandId &&
    send.isPending &&
    !send.variables.preserveDraft &&
    send.variables.input.commandId === renderedTopicCommandId;
  const resetSend = send.reset;
  useEffect(() => {
    resetSend();
  }, [key, resetSend]);
  const interrupt = useMutation({
    mutationFn: (run: Run) => interruptReply(run, host.client),
    onError: (error) => toast.error(error.message),
  });
  const resume = useMutation({
    mutationFn: ({ run, commandId }: { run: Run; commandId?: string }) =>
      recoverRun(run, commandId, host.client),
    onSuccess: (_data, { run }) => {
      void queryClient.invalidateQueries({ queryKey: ["overview"] });
      void queryClient.invalidateQueries({ queryKey: ["chat", chatId] });
      if (session) {
        void queryClient.invalidateQueries({ queryKey: ["session", session.id] });
      }
      if (run.comparisonId) {
        void queryClient.invalidateQueries({
          queryKey: ["comparison", run.comparisonId],
        });
      }
    },
    onError: (error) => toast.error(error.message),
  });
  const resumeUncertain =
    resume.isError &&
    (!(resume.error instanceof APIError) || resume.error.status >= 500);
  const canPause = !!activeRun && canPauseReply(activeRun);
  const interruptLabel = t(
    activeRun?.pauseRequested
      ? "chat.pausingReply"
      : canPause
        ? "chat.pauseReply"
        : "chat.stop",
  );
  function beginEdit(run: Run, sent: boolean) {
    if (sending || uploading || draft.editing || readSubmission(draftKey)) {
      toast.error(t("chat.editUnavailable"));
      return;
    }
    setDraft((current) => ({
      content: messagePrompt(run.input, run.references),
      files: run.attachments,
      sessionSelection: run.selection,
      topic: !sent && run.operation === "topic",
      afterRunIds: !sent && run.afterRunIds?.length ? run.afterRunIds : undefined,
      quote: run.quote ?? null,
      editing: { runId: run.id, previous: current, sent },
    }));
    send.reset();
    requestAnimationFrame(() => textbox.current?.focus("end"));
  }
  function cancelEdit() {
    if (sending || uploading || !draft.editing) return;
    clearSubmission(draftKey);
    setDraft(draft.editing.previous);
    send.reset();
    textbox.current?.focus();
  }
  const beginSentEdit = useEffectEvent((run: Run) => {
    if (archived) return;
    if (run.status === "queued") {
      beginEdit(run, false);
      return;
    }
    if (activeRun) {
      toast.error(t("chat.editWaitForRun"));
      return;
    }
    beginEdit(run, true);
  });
  useEffect(() => {
    if (visible === false) return;
    const insertion = composer?.getInsertion
      ? composer.getInsertion(host.id, key)
      : composer?.insertions.get(key);
    if (!composer || !insertion) return;
    if (insertion.kind === "files") {
      if (uploading || sending) return;
      composer.inserted(key, insertion.id, host.id);
      void intake(insertion.files);
      if (insertion.prefillText && composer.fillText) {
        composer.fillText(key, insertion.prefillText);
      }
      return;
    }
    if (insertion.kind === "edit") {
      composer.inserted(key, insertion.id, host.id);
      beginSentEdit(insertion.run);
      return;
    }
    if (sending || insertion.kind !== "quote") return;
    setDraft((d) => ({ ...d, quote: insertion.quote }));
    composer.inserted(key, insertion.id, host.id);
    requestAnimationFrame(() => textbox.current?.focus());
  }, [composer, host.id, key, sending, uploading, visible]);
  const running = Boolean(activeRun && !topicMode);
  const canSendWithPausedQueue = Boolean(
    resumableRun?.status === "paused" && session?.queuePaused,
  );
  const followUp =
    !editingSent &&
    !topicMode &&
    (running || (queuedRuns.length > 0 && !canSendWithPausedQueue));
  const matchingRun =
    running &&
    !draft.editing &&
    !activeRun?.channel &&
    activeRun?.selection.provider === selection.provider
      ? activeRun
      : undefined;
  const livePermissionRun =
    matchingRun?.permissionMutable &&
    (matchingRun.status === "running" || matchingRun.status === "waiting_user")
      ? matchingRun
      : undefined;
  const nextTurnOnly = (permission: string) =>
    catalog.data?.permissions.some(
      (option) => option.id === permission && option.nextTurnOnly,
    );
  const deferPermission =
    livePermissionRun &&
    override &&
    livePermissionRun.selection.permission !== permission;
  const approvalRun =
    matchingRun &&
    (matchingRun.status === "running" ||
      matchingRun.status === "waiting_user") &&
    (matchingRun.selection.permission === "ask" || matchingRun.allowApprovals)
      ? matchingRun
      : undefined;
  const selectPermission = (permission: string) => {
    setSelection({ ...selection, permission });
  };
  const changeRunPermission = useMutation({
    mutationFn: ({ run, ...change }: RunPermissionChange) =>
      host.api(
        `/runs/${run.id}/${"permission" in change ? "permission" : "approvals"}`,
        change,
      ),
    onSuccess: (_, change) => {
      const { run } = change;
      if ("permission" in change) {
        setDraft((d) =>
          !d.editing && d.sessionSelection?.provider === run.selection.provider
            ? {
                ...d,
                sessionSelection: {
                  ...d.sessionSelection,
                  permission: change.permission,
                  permissionSource: undefined,
                },
              }
            : d,
        );
      }
      void queryClient.invalidateQueries({ queryKey: ["overview"] });
      void queryClient.invalidateQueries({ queryKey: ["chat", run.chatId] });
      void queryClient.invalidateQueries({ queryKey: ["session", run.sessionId] });
    },
    onError: (error) =>
      toast.error(t("permissions.changeFailed"), {
        description: error.message,
      }),
  });
  const canSteer =
    !draft.editing &&
    !afterRunIds &&
    !hasLeverReferences &&
    (activeRun?.canSteer || activeRun?.steerPending) &&
    running &&
    !activeRun.channel &&
    activeRun.sessionId === session?.id &&
    ["starting", "running"].includes(activeRun.status) &&
    activeRun.selection.provider === selection.provider &&
    (activeRun.selection.permission || "") === permission;
  const steerHint =
    canSteer && steerModelHint(t, catalog.data, activeRun.selection, selection);
  const goalControl = /^\/goal(?:\s+(status|show|pause|resume|clear))?$/i.exec(
    prompt.text.trim(),
  );
  const liveGoalControl =
    !!goalControl &&
    !draft.quote &&
    !draft.files.length &&
    !prompt.references.length &&
    (runtime?.type === "codex" ||
      (runtime?.type === "claude" &&
        !["pause", "resume"].includes(goalControl[1]?.toLowerCase())));
  const followUpShortcut = liveGoalControl
    ? { primary: "steer" as const, alternate: "queue" as const }
    : shortcuts.followUp;
  const defaultDelivery = followUp
    ? canSteer
      ? followUpShortcut.primary
      : "queue"
    : undefined;
  const alternateDelivery = canSteer ? followUpShortcut.alternate : undefined;
  const defaultAction = defaultDelivery && followUpActions[defaultDelivery];
  const alternateAction =
    alternateDelivery && followUpActions[alternateDelivery];
  const actionLabel = (action: (typeof followUpActions)["steer" | "queue"]) =>
    t(
      action === followUpActions.steer && activeRun?.steerPending
        ? "queue.steerWhenReady"
        : action.label,
    );
  const editLabel = editingSent ? "chat.resendEdit" : "queue.save";
  const sendLabel = comparisonSlots
    ? t("comparison.send", { count: comparisonSlots.length })
    : !draft.editing && afterRunIds?.length
      ? t("after.send", { count: afterRunIds.length })
      : !draft.editing && defaultAction
        ? actionLabel(defaultAction)
        : t(draft.editing ? editLabel : "chat.send");
  const sendButtonText =
    draft.editing || comparisonSlots
      ? sendLabel
      : afterRunIds !== undefined
        ? t("after.sendShort")
        : defaultAction && t(defaultAction.shortLabel);
  const editorEmpty = !prompt.text.trim() && !prompt.references.length;
  const effectivePromptEmpty =
    !effectivePrompt.text.trim() && !effectivePrompt.references.length;
  const bareSideCommand = Boolean(
    canStartSide &&
      !draft.comparisonSlots &&
      sidePrefix.matched &&
      effectivePromptEmpty &&
      !draft.files.length &&
      !draft.quote,
  );
  const resetContext = useMutation({
    mutationFn: (mode: "summary" | "clear") => {
      if (!session) {
        return Promise.reject(new Error("Missing session"));
      }
      return host.api<ContextResetResult>(
        `/sessions/${session.id}/context-reset`,
        {
          mode,
          expectEpoch: session.contextResets?.length ?? 0,
        },
        "POST",
      );
    },
    onSuccess: (_result, mode) => {
      void queryClient.invalidateQueries({ queryKey: ["chat", chatId] });
      if (session) {
        void queryClient.invalidateQueries({
          queryKey: ["session", session.id],
        });
      }
      void queryClient.invalidateQueries({ queryKey: ["overview"] });
      toast.success(
        t(
          mode === "clear"
            ? "context.resetDoneClear"
            : "context.resetDoneSummary",
        ),
      );
    },
    onError: (err: Error) => toast.error(err.message),
  });
  const canResetContext = Boolean(
    !topicMode &&
      !editingSent &&
      !archived &&
      !draftAgentId &&
      session &&
      session.kind === "main" &&
      (hasHistory || Boolean(sessionRuntime?.context)),
  );
  const bareContextResetCommand: "summary" | "clear" | null = (() => {
    if (
      !canResetContext ||
      draft.files.length > 0 ||
      draft.quote ||
      prompt.references.length > 0 ||
      draft.comparisonSlots
    ) {
      return null;
    }
    const trimmed = prompt.text.trim().toLowerCase();
    if (trimmed === "/new") return "summary";
    if (trimmed === "/clear") return "clear";
    return null;
  })();
  const hasContent =
    !effectivePromptEmpty ||
    draft.files.length > 0 ||
    pendingSecrets.length > 0 ||
    !!draft.quote;
  const bareSecretCommand = Boolean(
    !draft.files.length &&
      !draft.quote &&
      !prompt.references.length &&
      prompt.text.trim().toLowerCase() === "/secret",
  );
  const canReadNotesDraft = Boolean(
    host.capabilities.notes && !archived && !sending,
  );
  const canWriteNotesDraft = Boolean(
    canWriteHostNotes(host) && !archived && !draft.editing && !sending && !uploading,
  );
  const hasSavableDraftContent = Boolean(
    !effectivePromptEmpty ||
      draft.quote ||
      draft.files.some(isSupportedImageAttachment),
  );
  const canSaveDraft = canWriteNotesDraft && hasSavableDraftContent;
  const bareDraftCommand = Boolean(
    canReadNotesDraft &&
      !draft.files.length &&
      !draft.quote &&
      !prompt.references.length &&
      prompt.text.trim().toLowerCase() === "/draft",
  );
  const savingDraftRef = useRef(false);
  const saveCurrentDraftToNotes = useEventCallback(
    async (contentOverride?: JSONContent) => {
      if (savingDraftRef.current || !canWriteNotesDraft) return;
      const liveContent =
        contentOverride ?? textbox.current?.getContent() ?? draft.content;
      const livePrompt = serializePrompt(liveContent);
      const liveTextEmpty =
        !livePrompt.text.trim() && !livePrompt.references.length;
      const imageFiles = draft.files.filter(isSupportedImageAttachment);
      const nonImageFiles = draft.files.filter(
        (file) => !isSupportedImageAttachment(file),
      );
      if (liveTextEmpty && !draft.quote && !imageFiles.length) return;

      savingDraftRef.current = true;
      const previousDraft: Draft = { ...draft, content: liveContent };
      try {
        const overviewData = host.client.getQueryData<Overview>(["overview"]);
        const origin: NoteDraftOrigin = { date: new Date() };
        const originSession =
          scopeSession ??
          overviewData?.conversations.find((item) => item.id === session?.id);
        if (originSession && !draftAgentId) {
          const originChatId = originSession.chatId || chatId;
          const originChat = overviewData?.chats.find(
            (item) => item.id === originChatId,
          );
          const kind = originSession.kind === "topic" ? "topic" : "chat";
          const label =
            kind === "topic"
              ? originSession.title || t("chat.topic")
              : (originChat && displayChatTitle(originChat, t)) ||
                t("workspace.chat");
          origin.conversation = {
            id: originSession.id,
            chatId: originChatId,
            kind,
            label,
            agentId: originSession.agentId || agentId,
          };
        } else {
          const currentAgent =
            agents.find((item) => item.id === agentId) ??
            overviewData?.agents.find((item) => item.id === agentId);
          if (currentAgent) {
            origin.agent = { id: currentAgent.id, name: currentAgent.name };
          }
        }

        const defaultTitle = t("tasks.draftsNoteTitle");
        let targetNoteId: string | undefined;
        const uploadedAssets: NoteDraftAsset[] = [];
        const failedImages: Attachment[] = [];

        if (imageFiles.length > 0) {
          const ensured = await resolveOrCreateDefaultDraftNote(
            defaultTitle,
            host.client,
          );
          targetNoteId = ensured.noteId;
          for (const image of imageFiles) {
            try {
              const url = clientApiUrl(host.client, `/attachments/${image.id}`);
              const { blob, contentType } = await fetchApiBlob(url);
              const file = new File([blob], image.name, {
                type:
                  image.mediaType || contentType || blob.type || "image/png",
              });
              const savedAsset = await uploadNoteAsset(
                targetNoteId,
                file,
                host.client,
              );
              uploadedAssets.push(savedAsset);
            } catch {
              failedImages.push(image);
            }
          }
        }

        const remainingFiles = [...failedImages, ...nonImageFiles];
        if (liveTextEmpty && !draft.quote && uploadedAssets.length === 0) {
          toast.error(t("composer.draftSaveFailed"));
          return;
        }

        const { note, insertedBlocks } = await saveInputDraftToDefaultNote(
          {
            content: liveContent,
            quote: draft.quote,
            assets: uploadedAssets,
            origin,
            noteId: targetNoteId,
          },
          defaultTitle,
          host.client,
        );

        setDraft((current) => ({
          ...current,
          content: textPrompt(""),
          quote: null,
          sourceNoteDraft: undefined,
          files: remainingFiles,
        }));
        textbox.current?.focus();

        const title = note.title.trim() || defaultTitle;
        const message =
          remainingFiles.length > 0
            ? t("composer.savedDraftKeptAttachments", {
                title,
                count: remainingFiles.length,
              })
            : t("composer.savedDraftToNote", { title });
        toast.success(message, {
          duration: 8_000,
          action: {
            label: t("tasks.undo"),
            onClick: () => {
              setDraft(previousDraft);
              requestAnimationFrame(() => textbox.current?.focus("end"));
              void removeInputDraftFromNote(
                note.id,
                insertedBlocks,
                host.client,
              ).catch(() => {});
            },
          },
          cancel: composer?.openReference
            ? {
                label: t("tasks.openNote"),
                onClick: () =>
                  void composer.openReference?.(
                    { kind: "note", id: note.id, name: title, path: "" },
                    {},
                    host.id,
                  ),
              }
            : undefined,
        });
      } catch (error) {
        const message =
          error instanceof APIError && error.code === "task_notes_unavailable"
            ? t("tasks.notesDirectoryUnavailable")
            : error instanceof Error
              ? error.message
              : String(error);
        toast.error(message);
      } finally {
        savingDraftRef.current = false;
      }
    },
  );
  const handleTrackSourceNoteDraft = useEventCallback(
    (sourceNoteDraft?: SourceNoteDraftRef) => {
      setDraft((current) => ({ ...current, sourceNoteDraft }));
    },
  );
  const handleRestoreDraftAssets = useEventCallback(
    (assets: readonly NoteDraftAsset[]) => {
      const images = assets.filter((item) => item.image && item.path);
      if (!images.length || sending || archived) return;
      void Promise.all(
        images.map(async (asset) => {
          const url = noteAssetURL(asset.path, asset.name, host.client);
          if (!url) return null;
          try {
            const { blob, contentType } = await fetchApiBlob(url);
            return new File([blob], asset.name || "image.png", {
              type: contentType || blob.type || "image/png",
            });
          } catch {
            return null;
          }
        }),
      ).then((files) => {
        const valid = files.filter((file): file is File => file !== null);
        if (valid.length) void intake(valid);
      });
    },
  );
  const canResume = Boolean(
    resumableRun &&
      !running &&
      !topicMode &&
      editorEmpty &&
      !hasContent &&
      !draft.editing &&
      !comparisonAgents &&
      afterRunIds === undefined &&
      !archived &&
      !resumableRun.channel,
  );
  const hasInput =
    hasContent || !editorEmpty || !!draft.editing || uploading || sending;
  useEffect(() => {
    if (hasInput) keepOpen?.();
  }, [hasInput, keepOpen]);
  const modelError = runtimeUnavailable
    ? t("composer.runtimeDisabled")
    : modelUnavailable && !replaySelection
      ? t("composer.modelUnavailable")
      : "";
  const hasPermissionOptions = Boolean(catalog.data?.permissions.length);
  const permissionError =
    !nativePermission && !isAgentPermissionSupported(policy, catalog.data)
      ? t(
          hasPermissionOptions
            ? "permissions.policyUnavailable"
            : "permissions.policyUnavailableNoModes",
        )
      : "";
  const permissionNotice =
    !nativePermission && !matchingRun && !catalog.data?.provisional
      ? permissionResolutionNotice(t, policy, policyResolution)
      : undefined;
  const imageError = !capabilities?.images
    ? t("composer.unsupportedImages")
    : model?.images === false
      ? t("composer.modelUnsupportedImages")
      : "";
  const singleRootParticipant =
    comparisonSlots && !replayComparison
      ? resolvedComparisonSlots.find(
          ({ agent, selection, capabilities }) =>
            selection &&
            capabilities?.multiRoot === false &&
            !capabilities.directoryContext &&
            (shareScope || comparisonMode === "worktree"
              ? currentScope
              : agent.profile
            ).roots.length > 1,
        )
      : undefined;
  const comparisonLimitError =
    comparisonSlots && comparisonSlots.length > comparisonMaxSlots
      ? t("comparison.maxIsolated", { max: comparisonMaxSlots })
      : "";
  const unsupported =
    referenceError ||
    comparisonLimitError ||
    (singleRootParticipant &&
      t("comparison.unsupportedRoots", {
        name: singleRootParticipant.agent.name,
      })) ||
    (comparisonSlots
      ? ""
      : modelError ||
        permissionError ||
        (catalog.data && capabilities
          ? imageError &&
            draft.files.some((file) => file.mediaType.startsWith("image/"))
            ? imageError
            : draft.files.some(
                  (file) => !file.mediaType.startsWith("image/"),
                ) && !capabilities.files
              ? t("composer.unsupportedFiles")
              : currentScope.roots.length > 1 &&
                  !capabilities.multiRoot &&
                  !capabilities.directoryContext
                ? t("composer.unsupportedRoots")
                : (profile.skills?.length ?? 0) > 0 && !capabilities.skills
                  ? t("composer.unsupportedSkills")
                  : ""
          : ""));
  const scopePath = (path: string) =>
    path.replace(/\\/g, "/").replace(/\/$/, "");
  const staleFiles = effectivePrompt.references.some(
    (ref) =>
      ref.kind === "file" &&
      !currentScope.roots.some((root) => {
        const prefix = scopePath(root.path);
        return scopePath(ref.path).startsWith(`${prefix}/`);
      }),
  );
  const directoryError =
    copyId && !copyAvailable && !copies.isPending
      ? t("worktrees.unavailable")
      : staleFiles &&
          (!comparisonSlots ||
            ((shareScope || comparisonMode === "worktree") &&
              !replayComparison))
        ? t("worktrees.references")
        : "";
  const hasModel =
    !checkingPreference &&
    !mapped.pending &&
    Boolean(
      replaySelection ||
      selection.model ||
      catalog.data?.models.some((model) => model.id === "" && model.default),
    );
  const needsRuntimeSetup =
    !archived &&
    !comparisonAgents &&
    (runtimeUnavailable ||
      catalog.data === null ||
      (catalog.isError && !hasModel));
  const canSubmitChecks =
    !unsupported &&
    !directoryError &&
    !afterError &&
    (afterRunIds === undefined || afterRunIds.length > 0) &&
    (!copyId || copyAvailable) &&
    (comparisonSlots
      ? comparisonSlots.length >= 2 &&
        comparisonSlots.length <= comparisonMaxSlots &&
        (!!replayComparison || Boolean(comparisonContenders))
      : hasModel) &&
    !sending &&
    !changeRunPermission.isPending &&
    !uploading &&
    !archived &&
    (!editingSent || !activeRun) &&
    (!running || activeRun?.status !== "unknown" || !!draft.editing);
  const canSend = hasContent && canSubmitChecks;
  function submit(alternate = false) {
    const liveContent = textbox.current?.getContent();
    const livePrompt =
      liveContent && liveContent !== draft.content
        ? serializePrompt(liveContent)
        : effectivePrompt;
    const liveHasContent =
      Boolean(livePrompt.text.trim()) ||
      livePrompt.references.length > 0 ||
      draft.files.length > 0 ||
      pendingSecrets.length > 0 ||
      Boolean(draft.quote);
    const liveCanSend = liveHasContent && canSubmitChecks;
    if (bareSecretCommand && !sending && !uploading) {
      setDraft((d) => ({ ...d, content: textPrompt("") }));
      setSecretDialogOpen(true);
      return;
    }
    if (
      bareContextResetCommand &&
      !sending &&
      !uploading &&
      !resetContext.isPending
    ) {
      if (running || queuedRuns.length > 0) {
        toast.info(t("context.resetBusy"));
        return;
      }
      const mode = bareContextResetCommand;
      setDraft((d) => ({ ...d, content: textPrompt("") }));
      resetContext.mutate(mode);
      textbox.current?.focus();
      return;
    }
    if (bareDraftCommand && !sending && !uploading) {
      setDraft((d) => ({ ...d, content: textPrompt("") }));
      setActionMenu({ page: "draft", query: "" });
      return;
    }
    if (bareSideCommand && !sending && !uploading) {
      setDraft((d) => ({
        ...d,
        content: textPrompt(""),
        side: true,
        comparisonSlots: undefined,
        comparisonMode: undefined,
        comparisonAgents: undefined,
        comparisonModels: undefined,
      }));
      textbox.current?.focus();
      return;
    }
    if (!liveCanSend) return;
    if (pendingSecrets.length > 0) {
      const secretsToStage = pendingSecrets;
      const targetChatId = draftAgentId ? "" : chatId;
      const targetSessionId =
        !comparisonMessage && operation === "reply" ? session?.id : undefined;
      setStagingSecrets(true);
      void (async () => {
        const uploaded: Reference[] = [];
        try {
          for (const item of secretsToStage) {
            const ref = await host.api<Reference>(
              "/secrets/ephemeral",
              {
                chatId: targetChatId || undefined,
                sessionId: targetSessionId,
                name: item.name,
                source: item.source,
                value: item.value,
              },
              "POST",
            );
            uploaded.push(ref);
          }
          setPendingSecrets((prev) =>
            prev.filter(
              (entry) =>
                !secretsToStage.some((staged) => staged.localId === entry.localId),
            ),
          );
          dispatchSubmit(alternate, livePrompt, uploaded);
        } catch (error) {
          for (const ref of uploaded) {
            if (!ref.id) continue;
            if (targetSessionId) {
              void host
                .api(
                  `/sessions/${encodeURIComponent(targetSessionId)}/secrets/${encodeURIComponent(ref.id)}`,
                  undefined,
                  "DELETE",
                )
                .catch(() => {});
            } else {
              void host
                .api(
                  `/secrets/ephemeral/${encodeURIComponent(ref.id)}`,
                  undefined,
                  "DELETE",
                )
                .catch(() => {});
            }
          }
          toast.error(
            error instanceof Error ? error.message : String(error),
          );
        } finally {
          setStagingSecrets(false);
        }
      })();
      return;
    }
    dispatchSubmit(alternate, livePrompt, []);
  }
  function dispatchSubmit(
    alternate: boolean,
    livePrompt: ReturnType<typeof serializePrompt>,
    extraReferences: Reference[],
  ) {
    const mergedReferences = extraReferences.length
      ? [...livePrompt.references, ...extraReferences]
      : livePrompt.references;
    const pending = readSubmission(draftKey);
    if (launchTopic && !draft.topic) setDraft((d) => ({ ...d, topic: true }));
    if (comparisonMessage) {
      const input: ComparisonInput = replayComparison ?? {
        commandId: crypto.randomUUID(),
        ...comparisonMessage,
        text: livePrompt.text,
        ...(mergedReferences.length ? { references: mergedReferences } : {}),
        contenders: comparisonContenders ?? [],
      };
      saveSubmission(draftKey, input);
      // Freeze resolved defaults too, so a later edit or retry starts from what was sent.
      if (!replayComparison && input.contenders?.length) {
        setDraft((d) => ({
          ...d,
          comparisonSlots: (d.comparisonSlots ?? []).map((slot, index) => ({
            ...slot,
            selection: input.contenders?.[index]?.selection ?? slot.selection,
          })),
        }));
      }
      send.mutate({ input });
      return;
    }
    const previousSend =
      pending && "operation" in pending ? pending : undefined;
    const delivery =
      (alternate ? alternateDelivery : undefined) ?? defaultDelivery;
    const nextSelection =
      replaySelection ??
      (nativePermission && nativePermission !== selection.permission
        ? { ...selection, permission: nativePermission }
        : selection);
    const input: SendInput = {
      sharedScope,
      commandId: previousSend?.commandId ?? crypto.randomUUID(),
      chatId: draftAgentId ? "" : chatId,
      ...(draftAgentId ? { agentId: draftAgentId } : {}),
      sessionId: operation === "reply" ? session?.id : undefined,
      operation,
      ...(sideMode && session ? { handoffFromSessionId: session.id } : {}),
      // A retry keeps its original delivery even if the preference has changed.
      delivery: previousSend ? previousSend.delivery : delivery,
      steerRunId: previousSend
        ? previousSend.steerRunId
        : delivery === "steer"
          ? activeRun?.id
          : undefined,
      ...(afterRunIds?.length ? { afterRunIds } : {}),
      ...(replaceRunId
        ? { replaceRunId }
        : { editRunId: draft.editing?.runId }),
      ...(copyId ? { workingCopyId: copyId } : {}),
      text: livePrompt.text,
      selection: nextSelection,
      attachmentIds: draft.files.map((file) => file.id),
      ...(mergedReferences.length ? { references: mergedReferences } : {}),
      ...(draft.quote ? { quote: draft.quote } : {}),
    };
    if (
      previousSend &&
      JSON.stringify(input) !== JSON.stringify(previousSend)
    ) {
      input.commandId = crypto.randomUUID();
      input.delivery = delivery;
      input.steerRunId = delivery === "steer" ? activeRun?.id : undefined;
    }
    saveSubmission(draftKey, input);
    if (override && !replaySelection && override !== nextSelection)
      setSelection(nextSelection);
    send.mutate({
      input,
      launchedFromTopicId:
        operation === "topic" && !draft.editing
          ? topicLauncher?.topicId
          : undefined,
    });
  }
  const dispatchQuickActionSend = useEffectEvent((text: string) => {
    const trimmed = text.trim();
    if (!trimmed || archived) return;
    const canDispatchNow =
      !unsupported &&
      !directoryError &&
      (!copyId || copyAvailable) &&
      hasModel &&
      !changeRunPermission.isPending &&
      !editingSent &&
      !comparisonAgents &&
      (!activeRun || activeRun.status !== "unknown");
    if (!canDispatchNow) {
      const incoming = textPrompt(trimmed).content ?? [];
      setDraft((current) => {
        const existing = current.content.content ?? [];
        const isEmpty =
          existing.length === 0 ||
          (existing.length === 1 &&
            existing[0]?.type === "paragraph" &&
            !(existing[0].content?.length ?? 0));
        return {
          ...current,
          content: {
            type: "doc",
            content: isEmpty ? incoming : [...existing, ...incoming],
          },
        };
      });
      toast(t("changeActions.sendFallback"));
      requestAnimationFrame(() => textbox.current?.focus("end"));
      return;
    }
    const quickOperation = reply
      ? session?.kind === "main"
        ? "main"
        : "reply"
      : "main";
    const quickDelivery =
      !reply && topicMode ? "queue" : defaultDelivery;
    const nextSelection =
      nativePermission && nativePermission !== selection.permission
        ? { ...selection, permission: nativePermission }
        : selection;
    const input: SendInput = {
      sharedScope,
      commandId: crypto.randomUUID(),
      chatId: draftAgentId ? "" : chatId,
      ...(draftAgentId ? { agentId: draftAgentId } : {}),
      sessionId: quickOperation === "reply" ? session?.id : undefined,
      operation: quickOperation,
      delivery: quickDelivery,
      steerRunId:
        quickDelivery === "steer" && activeRun ? activeRun.id : undefined,
      ...(copyId ? { workingCopyId: copyId } : {}),
      text: trimmed,
      selection: nextSelection,
      attachmentIds: [],
    };
    send.mutate({ input, preserveDraft: true });
  });
  useEffect(() => {
    if (visible === false) return;
    const insertion = composer?.getInsertion
      ? composer.getInsertion(host.id, key)
      : composer?.insertions.get(key);
    if (
      !composer ||
      !insertion ||
      insertion.kind !== "quickAction" ||
      insertion.mode !== "send"
    )
      return;
    if (sending || uploading) return;
    composer.inserted(key, insertion.id, host.id);
    dispatchQuickActionSend(insertion.text);
  }, [composer, host.id, key, sending, uploading, visible]);
  function uploadErrorMessage(error: unknown): string {
    if (error instanceof APIError) {
      if (error.code === "upload_upgrade_required") {
        return t("attachments.upgradeRequired");
      }
      if (error.code === "upload_offline_too_large") {
        return t("attachments.offlineTooLarge");
      }
    }
    return error instanceof Error ? error.message : String(error);
  }
  function pumpUploads() {
    const maxConcurrent = 2;
    let active = 0;
    for (const job of uploadJobsRef.current.values()) {
      if (job.status === "uploading") active += 1;
    }
    for (const job of uploadJobsRef.current.values()) {
      if (active >= maxConcurrent) break;
      if (job.status !== "queued") continue;
      active += 1;
      const controller = new AbortController();
      job.controller = controller;
      job.status = "uploading";
      job.error = undefined;
      syncPendingUploads();
      void uploadAttachmentFile({
        file: job.file,
        singleShotPath: job.singleShotPath,
        chunkedPath: job.chunkedPath,
        retryState: job,
        signal: controller.signal,
        client: host.client,
        onProgress: (loaded, total) => {
          const current = uploadJobsRef.current.get(job.id);
          if (!current || current.controller !== controller) return;
          current.loaded = loaded;
          current.total = total;
          syncPendingUploads();
        },
      })
        .then((saved) => {
          const current = uploadJobsRef.current.get(job.id);
          if (!current || current.controller !== controller) return;
          if (current.previewUrl) URL.revokeObjectURL(current.previewUrl);
          uploadJobsRef.current.delete(job.id);
          current.applySaved(saved);
          syncPendingUploads();
        })
        .catch((error) => {
          if (isAbortError(error)) return;
          const current = uploadJobsRef.current.get(job.id);
          if (!current || current.controller !== controller) return;
          const message = current.pendingUploadId
            ? t("attachments.uploadUnconfirmed")
            : uploadErrorMessage(error);
          current.status = "error";
          current.error = message;
          current.controller = undefined;
          syncPendingUploads();
          toast.error(`${current.name}: ${message}`);
        })
        .finally(() => {
          pumpUploads();
        });
    }
  }
  function cancelPendingUpload(id: string) {
    const job = uploadJobsRef.current.get(id);
    if (!job) return;
    job.controller?.abort();
    if (job.previewUrl) URL.revokeObjectURL(job.previewUrl);
    uploadJobsRef.current.delete(id);
    syncPendingUploads();
    pumpUploads();
  }
  function retryPendingUpload(id: string) {
    const job = uploadJobsRef.current.get(id);
    if (!job || job.status !== "error") return;
    job.status = "queued";
    if (!job.pendingUploadId) job.loaded = 0;
    job.error = undefined;
    syncPendingUploads();
    pumpUploads();
  }
  async function intake(files: File[]): Promise<number> {
    if (!files.length || sending || archived) return 0;
    const currentPending = Array.from(uploadJobsRef.current.values()).filter(
      (job) => job.draftKey === key,
    );
    if (
      files.length + draft.files.length + currentPending.length >
      MAX_ATTACHMENT_COUNT
    ) {
      toast.error(t("attachments.countLimit"));
      return 0;
    }
    let totalBytes =
      draft.files.reduce((sum, item) => sum + item.size, 0) +
      currentPending.reduce((sum, item) => sum + item.size, 0);
    let totalImageBytes =
      draft.files
        .filter((item) => isSupportedImageAttachment(item))
        .reduce((sum, item) => sum + item.size, 0) +
      currentPending
        .filter((item) => item.isImage)
        .reduce((sum, item) => sum + item.size, 0);
    const accepted: File[] = [];
    for (const file of files) {
      const image = isSupportedImageAttachment(file);
      if (image && file.size > MAX_IMAGE_ATTACHMENT_BYTES) {
        toast.error(t("attachments.imageSizeLimit", { name: file.name }));
        continue;
      }
      if (file.size > MAX_ATTACHMENT_BYTES) {
        toast.error(t("attachments.fileSizeLimit", { name: file.name }));
        continue;
      }
      if (image && totalImageBytes + file.size > MAX_ATTACHMENT_IMAGE_TOTAL_BYTES) {
        toast.error(t("attachments.imageTotalLimit"));
        continue;
      }
      if (totalBytes + file.size > MAX_ATTACHMENT_TOTAL_BYTES) {
        toast.error(t("attachments.sizeLimit"));
        continue;
      }
      totalBytes += file.size;
      if (image) totalImageBytes += file.size;
      accepted.push(file);
    }
    if (!accepted.length) return 0;
    const singleShotPath = draftAgentId
      ? `/agents/${draftAgentId}/attachments`
      : `/chats/${chatId}/attachments`;
    const chunkedPath = draftAgentId
      ? `/agents/${draftAgentId}/attachment-uploads`
      : `/chats/${chatId}/attachment-uploads`;
    const applySaved = (saved: Attachment) => {
      setDraft((d) => ({ ...d, files: [...d.files, saved] }));
    };
    for (const file of accepted) {
      const id = crypto.randomUUID();
      const image = isSupportedImageAttachment(file);
      const video = !image && isVideoAttachment(file);
      const previewUrl =
        image || (video && isInlineVideoAttachment(file))
          ? URL.createObjectURL(file)
          : undefined;
      uploadJobsRef.current.set(id, {
        id,
        draftKey: key,
        file,
        name: file.name,
        size: file.size,
        isImage: image,
        isVideo: video,
        previewUrl,
        loaded: 0,
        total: file.size,
        status: "queued",
        singleShotPath,
        chunkedPath,
        applySaved,
      });
    }
    syncPendingUploads();
    pumpUploads();
    textbox.current?.focus();
    return accepted.length;
  }
  function foldPastedText(
    text: string,
    { wouldExceedInputLimit }: { wouldExceedInputLimit: boolean },
  ): boolean {
    const filesSupported = comparisonAgents
      ? true
      : capabilities?.files !== false;
    const canStage =
      !archived &&
      !sending &&
      filesSupported &&
      draft.files.length + activePending.length < MAX_ATTACHMENT_COUNT;
    if (!canStage) {
      if (!wouldExceedInputLimit) return false;
      toast.error(t("attachments.pasteTooLargeForMessage"));
      return true;
    }
    const fileName = nextPastedTextFileName([
      ...draft.files.map((file) => file.name),
      ...activePending.map((file) => file.name),
    ]);
    const file = new File([text], fileName, {
      type: "text/plain;charset=utf-8",
    });
    const existingBytes =
      draft.files.reduce((sum, item) => sum + item.size, 0) +
      activePending.reduce((sum, item) => sum + item.size, 0);
    if (existingBytes + file.size > MAX_ATTACHMENT_TOTAL_BYTES) {
      if (!wouldExceedInputLimit) return false;
      toast.error(t("attachments.sizeLimit"));
      return true;
    }
    void intake([file]).then((added) => {
      if (added > 0) {
        toast(
          wouldExceedInputLimit
            ? t("attachments.pastedAsFileLimit")
            : t("attachments.pastedAsFile", {
                shortcut: formatShortcut(pasteAsTextShortcut),
              }),
        );
      }
    });
    return true;
  }
  async function remove(file: Attachment) {
    try {
      await host.api(`/attachments/${file.id}`, {}, "DELETE");
    } catch (error) {
      if (!(error instanceof APIError && error.status === 409)) {
        toast.error(String(error));
        return;
      }
    }
    if (preview.file?.id === file.id) preview.close();
    setDraft((d) =>
      d.editing?.runId === draft.editing?.runId
        ? { ...d, files: d.files.filter((f) => f.id !== file.id) }
        : d,
    );
  }
  function cancelSide() {
    if (sending || uploading || !sideMode) return;
    setDraft((d) => ({
      ...d,
      side: undefined,
      content: sidePrefix.matched
        ? messagePrompt(effectivePrompt.text, effectivePrompt.references)
        : d.content,
    }));
    textbox.current?.focus();
  }
  function chooseCommand(command: ComposerCommand) {
    if (command === "model") {
      setModelOpen(true);
    } else if (command === "secret") {
      setSecretDialogOpen(true);
    } else if (command === "side") {
      if (sideMode) {
        cancelSide();
      } else if (canStartSide) {
        setDraft((d) => ({
          ...d,
          side: true,
          comparisonSlots: undefined,
          comparisonMode: undefined,
          comparisonAgents: undefined,
          comparisonModels: undefined,
        }));
      }
    } else if (command === "new" || command === "clear") {
      if (running || queuedRuns.length > 0 || sending) {
        toast.info(t("context.resetBusy"));
      } else if (canResetContext && !resetContext.isPending) {
        resetContext.mutate(command === "new" ? "summary" : "clear");
      }
    } else if (command === "compare") {
      if (comparisonSlots) {
        setDraft((d) => ({
          ...d,
          comparisonSlots: undefined,
          comparisonMode: undefined,
          comparisonAgents: undefined,
          comparisonModels: undefined,
        }));
      } else if (canStartComparison) {
        const ownerSel = {
          ...selection,
          permission: nativePermission || undefined,
        };
        setDraft((d) => ({
          ...d,
          topic: true,
          side: undefined,
          afterRunIds: undefined,
          comparisonSelection: ownerSel,
          comparisonSlots: buildInitialComparisonSlots(
            agentId,
            ownerSel,
            providers,
            runtimeUnavailable,
          ),
          comparisonMode: readSavedComparisonMode(),
          comparisonAgents: undefined,
          comparisonModels: undefined,
          comparisonSharedScope: undefined,
        }));
      }
    } else if (command === "after") {
      if (afterRunIds !== undefined) {
        setDraft((d) => ({ ...d, afterRunIds: undefined }));
      } else if (canStartAfter) {
        const preselected = defaultWaitRunIds(waitCandidates);
        setAfterPickerKey((n) => n + 1);
        setDraft((d) => ({
          ...d,
          topic: reply || fixedSession || d.editing || topicLauncher ? d.topic : true,
          comparisonSlots: undefined,
          comparisonMode: undefined,
          comparisonAgents: undefined,
          comparisonModels: undefined,
          afterRunIds: preselected,
        }));
      }
    } else if (command === "draft") {
      if (canSaveDraft) {
        void saveCurrentDraftToNotes();
      } else if (canReadNotesDraft) {
        setActionMenu({ page: "draft", query: "" });
      }
    } else if (!editingSent && !topicLauncher && !fixedSession) {
      setDraft((d) => ({
        ...d,
        topic: command === "topic",
        side: undefined,
        comparisonSlots: undefined,
        comparisonMode: undefined,
        comparisonAgents: undefined,
        comparisonModels: undefined,
      }));
    }
  }
  const applyPermissionChoice = (nextPermission: string) => {
    if (livePermissionRun && !nextTurnOnly(nextPermission)) {
      changeRunPermission.mutate({
        run: livePermissionRun,
        permission: nextPermission,
      });
    } else {
      selectPermission(nextPermission);
    }
  };
  const currentCommandHandle = {
    snapshot: () => {
      const availableCopies = choosingDirectory && !archived
        ? (copies.data?.filter(availableGroup) ?? [])
        : [];
      const canPickDirectory =
        choosingDirectory && !archived && (Boolean(copyId) || availableCopies.length > 0);
      const originalPath = primaryDirectory(profile);
      const directories = canPickDirectory
        ? [
            {
              id: undefined as string | undefined,
              label: t("worktrees.defaultScope"),
              detail: t("worktrees.startsIn", { name: directoryName(originalPath) }),
              selected: !copyId,
            },
            ...availableCopies.map((item) => ({
              id: item.id,
              label: item.name || t("worktrees.group"),
              detail: groupSummary(item),
              selected: copyId === item.id,
            })),
          ]
        : [];
      const efforts =
        model && !model.requiresVersion ? model.efforts : [];
      const speeds =
        model && !model.requiresVersion ? modelSpeeds(model) : [];
      const effectiveEffort = model
        ? modelSelection(selection, model).effort
        : selection.effort;
      const effectiveSpeed: SpeedTier = model
        ? resolveModelSpeed(selection, model)
        : "";
      const currentPermission =
        (!deferPermission && livePermissionRun?.selection.permission) ||
        permission;
      return {
        agentId,
        provider: selection.provider,
        providerType: runtime?.type,
        modelId: selection.model,
        modelName: model?.name || selection.model || t("composer.command.model"),
        effort: effectiveEffort,
        efforts,
        speed: effectiveSpeed,
        speeds,
        permission: currentPermission,
        permissionActiveValue: matchingRun?.selection.permission,
        permissionNextTurn: running && (!livePermissionRun || !!deferPermission),
        permissionPending: changeRunPermission.isPending,
        permissionMutable: Boolean(livePermissionRun),
        permissions: catalog.data?.permissions ?? [],
        legacyPermissions: catalog.data?.legacyPermissions ?? [],
        permissionNextTurnOnly: (permissionId: string) =>
          Boolean(nextTurnOnly(permissionId)),
        canPickDirectory,
        directories,
        comparisonMode: Boolean(comparisonAgents),
        canCompare: Boolean(comparisonAgents || canStartComparison),
        canSaveDraft,
        canRecallDraft: canReadNotesDraft,
        archived: Boolean(archived),
        sending,
        empty: effectivePromptEmpty,
        running: Boolean(running && activeRun && activeRun.status !== "unknown"),
        canPause,
        cancelling: interrupt.isPending || activeRun?.status === "cancelling",
        interruptLabel,
      };
    },
    openModelPicker: (focusEffort = false) => {
      if (comparisonAgents || sending || changeRunPermission.isPending) return;
      if (focusEffort && !(model && !model.requiresVersion && model.efforts.length)) {
        toast.info(
          t("commands.effortUnsupported", {
            model: model?.name || selection.model || t("composer.command.model"),
          }),
        );
        return;
      }
      setPermissionOpen(false);
      setModelFocus(focusEffort ? "effort" : "search");
      setModelOpen(true);
    },
    openPermissionMenu: () => {
      if (comparisonAgents || sending || archived || changeRunPermission.isPending)
        return;
      if (!catalog.data?.permissions?.length) {
        toast.info(t("commands.permissionUnsupported"));
        return;
      }
      setModelOpen(false);
      setPermissionOpen(true);
    },
    setEffort: (effort: string) => {
      if (!model || model.requiresVersion || !model.efforts.includes(effort)) return;
      const next = { ...modelSelection(selection, model), effort };
      setSelection(next, permissionSource);
      rememberModel(agentId, next, undefined, model.efforts);
      if (!draft.editing) void persistAgentSelection(agentId, next, host.client);
    },
    setSpeed: (speed: SpeedTier) => {
      if (!model || model.requiresVersion) return;
      const next = withSpeed(selection, speed);
      setSelection(next, permissionSource);
      rememberModel(agentId, next, undefined, model.efforts);
      if (!draft.editing) void persistAgentSelection(agentId, next, host.client);
    },
    setPermission: (nextPermission: string) => {
      if (sending || archived || changeRunPermission.isPending) return;
      applyPermissionChoice(nextPermission);
    },
    setDirectory: (workingCopyId: string | undefined) => {
      if (!choosingDirectory || archived || sending) return;
      setDraft((current) => ({ ...current, workingCopyId }));
    },
    toggleComparison: () => {
      if (sending || archived) return;
      chooseCommand("compare");
      textbox.current?.focus();
    },
    saveDraft: () => {
      if (!canSaveDraft) return;
      void saveCurrentDraftToNotes();
    },
    openDrafts: () => {
      if (!canReadNotesDraft) return;
      setModelOpen(false);
      setPermissionOpen(false);
      setActionMenu({ page: "draft", query: "" });
    },
    stopRun: () => {
      if (
        !running ||
        !activeRun ||
        activeRun.status === "unknown" ||
        interrupt.isPending ||
        activeRun.status === "cancelling"
      )
        return;
      interrupt.mutate(activeRun);
    },
    focusInput: () => {
      textbox.current?.focus();
    },
  };
  const commandHandleRef = useRef(currentCommandHandle);
  commandHandleRef.current = currentCommandHandle;
  useEffect(() => {
    if (visible === false) return;
    return registerComposerHandle({
      element: () => composerRoot.current,
      snapshot: () => commandHandleRef.current.snapshot(),
      openModelPicker: (focusEffort) =>
        commandHandleRef.current.openModelPicker(focusEffort),
      openPermissionMenu: () => commandHandleRef.current.openPermissionMenu(),
      setEffort: (effort) => commandHandleRef.current.setEffort(effort),
      setSpeed: (speed) => commandHandleRef.current.setSpeed(speed),
      setPermission: (nextPermission) =>
        commandHandleRef.current.setPermission(nextPermission),
      setDirectory: (workingCopyId) =>
        commandHandleRef.current.setDirectory(workingCopyId),
      toggleComparison: () => commandHandleRef.current.toggleComparison(),
      saveDraft: () => commandHandleRef.current.saveDraft(),
      openDrafts: () => commandHandleRef.current.openDrafts(),
      stopRun: () => commandHandleRef.current.stopRun(),
      focusInput: () => commandHandleRef.current.focusInput(),
    });
  }, [visible]);

  const inputScopeKey = useMemo(
    () =>
      JSON.stringify([
        currentScope.roots,
        currentScope.primaryRootId,
        profile.skills,
        profile.disabledSkills,
      ]),
    [
      currentScope.roots,
      currentScope.primaryRootId,
      profile.skills,
      profile.disabledSkills,
    ],
  );
  const inputNativeCommands = useMemo(
    () => ({
      session: sessionRuntime?.commands,
      catalog: catalog.data?.commands,
    }),
    [sessionRuntime?.commands, catalog.data?.commands],
  );
  const handleAttachFileClick = useCallback(
    () => fileInput.current?.click(),
    [],
  );
  const handleToggleRunApprovals = useEventCallback(() => {
    if (!approvalRun) return;
    changeRunPermission.mutate({
      run: approvalRun,
      allow: !approvalRun.allowApprovals,
    });
  });
  const handleSaveDraftClick = useEventCallback(() => {
    void saveCurrentDraftToNotes();
  });
  const handlePasteSecrets = useEventCallback((incoming: PendingSecret[]) => {
    if (!incoming.length || archived || sending) return;
    setPendingSecrets((prev) => {
      const existingValues = new Set(prev.map((item) => item.value));
      const added = incoming.filter((item) => !existingValues.has(item.value));
      return added.length ? [...prev, ...added] : prev;
    });
    toast(
      t("secrets.detectedToast", {
        shortcut: formatShortcut(pasteAsTextShortcut),
      }),
    );
  });
  const handleRestorePlainTextSecret = useEventCallback(
    (secret: PendingSecret) => {
      setPendingSecrets((prev) =>
        prev.filter((item) => item.localId !== secret.localId),
      );
      if (!secret.originalText) return;
      const incoming = textPrompt(secret.originalText).content ?? [];
      setDraft((current) => {
        const existing = current.content.content ?? [];
        const isEmpty =
          existing.length === 0 ||
          (existing.length === 1 &&
            existing[0]?.type === "paragraph" &&
            !(existing[0].content?.length ?? 0));
        return {
          ...current,
          content: {
            type: "doc",
            content: isEmpty ? incoming : [...existing, ...incoming],
          },
        };
      });
      requestAnimationFrame(() => textbox.current?.focus("end"));
    },
  );
  const inputActions = useMemo(
    () => ({
      id: actionsId,
      browser: actionMenu,
      navigate: setActionMenu,
      attach: handleAttachFileClick,
      saveDraft: canSaveDraft ? handleSaveDraftClick : undefined,
      runApprovals:
        approvalRun && !changeRunPermission.isPending
          ? {
              allowed: Boolean(approvalRun.allowApprovals),
              toggle: handleToggleRunApprovals,
            }
          : undefined,
    }),
    [
      actionsId,
      actionMenu,
      approvalRun,
      canSaveDraft,
      changeRunPermission.isPending,
      handleAttachFileClick,
      handleSaveDraftClick,
      handleToggleRunApprovals,
    ],
  );
  const handleInputChange = useEventCallback((content: JSONContent) => {
    keepOpen?.();
    setDraft((d) => ({ ...d, content, topic: launchTopic || d.topic }));
    if (hasActiveDelegations && scopeSession?.id && !topicMode) {
      const serialized = serializePrompt(content);
      const nonEmpty =
        Boolean(serialized.text.trim()) || serialized.references.length > 0;
      notifyTyping(scopeSession.id, nonEmpty);
    }
  });
  const handleInputFiles = useEventCallback((files: File[]) => {
    void intake(files);
  });

  return (
    <div
      ref={composerRoot}
      onCompositionStart={keepOpen}
      onBlurCapture={(event) => {
        const next = event.relatedTarget;
        if (
          !(next instanceof globalThis.Node) ||
          !event.currentTarget.contains(next)
        ) {
          notifyTyping(scopeSession?.id, false);
        }
      }}
      onDragEnter={(event) => {
        if (!hasDraggedFiles(event.dataTransfer)) return;
        event.preventDefault();
        if (!canDropFiles) {
          event.dataTransfer.dropEffect = "none";
          return;
        }
        event.dataTransfer.dropEffect = "copy";
        dragDepth.current++;
        setDragging(true);
      }}
      onDragOver={(event) => {
        if (!hasDraggedFiles(event.dataTransfer)) return;
        event.preventDefault();
        event.dataTransfer.dropEffect = canDropFiles ? "copy" : "none";
        if (canDropFiles && !dragging) setDragging(true);
      }}
      onDragLeave={(event) => {
        if (dragDepth.current <= 0 && !dragging) return;
        dragDepth.current = Math.max(0, dragDepth.current - 1);
        const next = event.relatedTarget;
        if (
          dragDepth.current <= 0 ||
          (next instanceof globalThis.Node &&
            !event.currentTarget.contains(next))
        ) {
          dragDepth.current = 0;
          setDragging(false);
        }
      }}
      onDrop={(event) => {
        if (!hasDraggedFiles(event.dataTransfer)) return;
        event.preventDefault();
        dragDepth.current = 0;
        setDragging(false);
        if (!canDropFiles) return;
        const { files, skippedDirectories } = extractDroppedFiles(
          event.dataTransfer,
        );
        if (skippedDirectories > 0) {
          toast.error(t("attachments.directoryUnsupported"));
        }
        if (files.length) void intake(files);
      }}
    >
      {!topicMode && (
        <QueuedMessages
          runs={queuedRuns}
          activeRun={activeRun}
          queuePaused={session?.queuePaused}
          catalog={catalog.data}
          allowTopicBranch={!fixedSession}
          disabled={sending || uploading || archived || !!readSubmission(draftKey)}
          editing={draft.editing?.runId}
          onEdit={(run) => beginEdit(run, false)}
          onTopicCreated={(run) => {
            if (
              reply &&
              appPreferences.openNewTopicOnCreate &&
              onOpenHandoffTopic
            ) {
              onOpenHandoffTopic(run);
            } else {
              toast.success(
                t("chat.topicCreated"),
                onOpenHandoffTopic
                  ? {
                      action: {
                        label: t("queue.openTopic"),
                        onClick: () => onOpenHandoffTopic(run),
                      },
                    }
                  : undefined,
              );
            }
          }}
          onSteer={(run) =>
            setDraft((d) => {
              const choice = d.sessionSelection;
              return choice &&
                choice.provider === run.selection.provider &&
                choice.permission === run.selection.permission &&
                !hasDifferentModelSettings(choice, run.selection)
                ? { ...d, sessionSelection: undefined }
                : d;
            })
          }
        />
      )}
      <InputGroup
        className={cn(
          "composer",
          (reply || fixedSession || Boolean(topicLauncher)) && "topic-composer",
          topicLauncher && "composer-topic-launcher",
          dragging && "is-dragging",
        )}
      >
        {(draft.files.length > 0 ||
          activePending.length > 0 ||
          pendingSecrets.length > 0 ||
          draft.editing ||
          send.error ||
          unsupported ||
          needsRuntimeSetup ||
          directoryError ||
          afterError ||
          draft.quote) && (
          <InputGroupAddon
            align="block-start"
            className="flex-col items-stretch gap-3"
          >
            <PendingSecretsBar
              secrets={pendingSecrets}
              disabled={sending}
              onRemove={(localId) =>
                setPendingSecrets((prev) =>
                  prev.filter((item) => item.localId !== localId),
                )
              }
              onRestorePlainText={handleRestorePlainTextSecret}
            />
            <Attachments
              files={draft.files}
              pending={activePending}
              fileLinksOnly={capabilities?.fileLinksOnly}
              videoHint={
                runtime?.type === "antigravity"
                  ? t("attachments.videoHintNative")
                  : t("attachments.videoHintFile")
              }
              onRemove={sending ? undefined : (file) => void remove(file)}
              onCancelPending={cancelPendingUpload}
              onRetryPending={retryPendingUpload}
            />
            {draft.editing && (
              <div className="queue-heading">
                <div>
                  <span>
                    {t(editingSent ? "chat.editingSent" : "queue.editing")}
                  </span>
                  {editingSent && (
                    <p className="mt-1 text-xs font-normal leading-normal">
                      {t(
                        activeRun
                          ? "chat.editWaitForRun"
                          : "chat.editConsequence",
                      )}
                    </p>
                  )}
                </div>
                <InputGroupButton
                  variant="ghost"
                  size="icon-xs"
                  aria-label={t(
                    editingSent ? "chat.cancelEdit" : "queue.cancelEdit",
                  )}
                  disabled={sending || uploading}
                  onClick={cancelEdit}
                >
                  <X />
                </InputGroupButton>
              </div>
            )}
            {draft.quote && (
              <div className="composer-quote">
                <QuotedMessage
                  quote={draft.quote}
                  onRemove={
                    sending
                      ? undefined
                      : () => {
                          setDraft((d) => ({ ...d, quote: null }));
                          textbox.current?.focus();
                        }
                  }
                />
              </div>
            )}
            {send.error && <ErrorNotice error={send.error} />}
            {directoryError && (
              <p className="reference-error" role="alert">
                {directoryError}
              </p>
            )}
            {afterError && (
              <p className="reference-error" role="alert">
                {afterError}
              </p>
            )}
            {unsupported && (
              <p className="reference-error" role="alert">
                {unsupported}
              </p>
            )}
            {needsRuntimeSetup && (
              <div className="flex flex-wrap items-center gap-2">
                {!runtimeUnavailable &&
                  (catalog.isError ? (
                    <ErrorNotice error={catalog.error} />
                  ) : (
                    <span
                      className="text-xs text-muted-foreground"
                      role="status"
                    >
                      {t("models.runtimeNotFound")}
                    </span>
                  ))}
                {configureRuntime && (
                  <InputGroupButton
                    variant="outline"
                    onClick={configureRuntime}
                  >
                    {t("connections.manage")}
                  </InputGroupButton>
                )}
              </div>
            )}
          </InputGroupAddon>
        )}
        {comparisonSlots && (
          <InputGroupAddon align="block-start">
            <ComparisonPicker
              slots={resolvedComparisonSlots}
              agentOptions={comparisonLookup.agentOptions}
              ownerId={agentId}
              maxSlots={comparisonMaxSlots}
              disabled={sending}
              providers={providers}
              dirtyBaseHead={
                comparisonMode === "worktree" && comparisonScopeInfo?.dirty
                  ? comparisonScopeInfo.headShort || "HEAD"
                  : undefined
              }
              onReturnToComposer={() => textbox.current?.focus()}
              onSlotModelChange={(slotId, choice) =>
                setDraft((d) => ({
                  ...d,
                  comparisonSlots: (d.comparisonSlots ?? []).map((slot) =>
                    slot.id === slotId ? { ...slot, selection: choice } : slot,
                  ),
                }))
              }
              onAddSlot={(targetAgentId, choice) =>
                setDraft((d) => ({
                  ...d,
                  comparisonSlots: [
                    ...(d.comparisonSlots ?? []),
                    {
                      id: crypto.randomUUID(),
                      agentId: targetAgentId,
                      selection: choice,
                    } satisfies DraftComparisonSlot,
                  ],
                }))
              }
              onRemoveSlot={(slotId) =>
                setDraft((d) => ({
                  ...d,
                  comparisonSlots: (d.comparisonSlots ?? []).filter(
                    (slot) => slot.id !== slotId,
                  ),
                }))
              }
            />
          </InputGroupAddon>
        )}
        {afterRunIds !== undefined && (
          <InputGroupAddon align="block-start">
            <WaitRunPicker
              key={afterPickerKey}
              candidates={waitCandidates}
              selected={afterRunIds}
              resolved={resolvedAfterRuns}
              disabled={sending}
              initialOpen={afterRunIds.length === 0}
              onChange={(next) => setDraft((d) => ({ ...d, afterRunIds: next }))}
              onReturnToComposer={() => textbox.current?.focus()}
            />
          </InputGroupAddon>
        )}
        {sideMode && (
          <InputGroupAddon
            align="block-start"
            className="min-w-0 justify-between gap-2 text-xs text-muted-foreground"
          >
            <span className="flex min-w-0 items-center gap-1.5">
              <GitBranch className="size-3.5 shrink-0" aria-hidden="true" />
              <span className="truncate">
                {t(session?.kind === "topic" ? "side.fromTopic" : "side.fromChat")}
              </span>
            </span>
            <InputGroupButton
              variant="ghost"
              size="icon-xs"
              aria-label={t("side.cancel")}
              title={t("side.cancel")}
              disabled={sending || uploading}
              onClick={cancelSide}
            >
              <X />
            </InputGroupButton>
          </InputGroupAddon>
        )}
        {sessionRuntime?.goal && (
          <InputGroupAddon
            align="block-start"
            className="min-w-0 text-xs text-muted-foreground"
          >
            <span className="truncate" title={sessionRuntime.goal.objective}>
              {t("composer.goal", {
                status: t(`composer.goalStatus.${sessionRuntime.goal.status}`, {
                  defaultValue: sessionRuntime.goal.status,
                }),
                objective: sessionRuntime.goal.objective,
              })}
            </span>
          </InputGroupAddon>
        )}
        <ComposerInput
          autoFocus={autoFocus}
          onEscape={
            preview.file
              ? preview.close
              : draft.editing && !sending && !uploading
                ? cancelEdit
                : sideMode && !sending && !uploading
                  ? cancelSide
                  : newTopicToggle?.active &&
                      editorEmpty &&
                      !draft.files.length &&
                      !draft.quote &&
                      !comparisonAgents &&
                      afterRunIds === undefined &&
                      !sending &&
                      !uploading
                    ? newTopicToggle.onToggle
                    : undefined
          }
          empty={editorEmpty}
          textbox={textbox}
          agentId={agentId}
          chatId={chatId}
          draftAgentId={draftAgentId}
          sessionId={scopeSession?.id}
          workingCopyId={copyId}
          provider={inputProvider}
          nativeCommands={inputNativeCommands}
          disabledSkills={profile.disabledSkills}
          commandText={
            !draft.quote &&
            !draft.files.length &&
            !effectivePrompt.references.length
              ? effectivePrompt.text.trim()
              : undefined
          }
          goal={sessionRuntime?.goal}
          runtimeType={
            providers?.find((item) => item.id === inputProvider)?.type
          }
          actions={inputActions}
          scopeKey={inputScopeKey}
          reply={reply}
          fixedDestination={editingSent || !!topicLauncher || !!fixedSession}
          useAgentProfiles={!!comparisonAgents}
          canStartComparison={canStartComparison}
          canStartAfter={canStartAfter}
          waitingForRuns={afterRunIds !== undefined}
          canStartSide={canStartSide}
          sideActive={sideMode}
          canResetContext={canResetContext}
          canSaveDraft={canSaveDraft}
          canReadDrafts={canReadNotesDraft}
          canWriteDrafts={canWriteNotesDraft}
          hasExtraDraftContent={Boolean(
            draft.quote || draft.files.some(isSupportedImageAttachment),
          )}
          collaboratorIds={collaboratorIds}
          remoteCollaborators={remoteCollaborators}
          onCommand={chooseCommand}
          onSaveDraft={(content) => {
            void saveCurrentDraftToNotes(content);
          }}
          onTrackSourceNoteDraft={handleTrackSourceNoteDraft}
          onRestoreDraftAssets={handleRestoreDraftAssets}
          label={t(
            sideMode
              ? "side.title"
              : reply
                ? "chat.reply"
                : topicLauncher && topicMode
                  ? "chat.newTopicDestination"
                  : "chat.message",
          )}
          placeholder={
            sideMode
              ? t("side.placeholder")
              : reply
                ? t("chat.replyPlaceholder")
                : comparisonAgents
                  ? t("comparison.placeholder")
                  : topicMode
                    ? t("chat.topicPlaceholder")
                    : t("chat.placeholder")
          }
          value={topicAlreadyShown ? emptySubmittedPrompt : draft.content}
          onChange={handleInputChange}
          disabled={sending}
          visible={visible}
          onFiles={handleInputFiles}
          onPasteLargeText={foldPastedText}
          onPasteSecrets={handlePasteSecrets}
          onSubmit={submit}
        />
        <div className="composer-action-space" data-align="block-end">
          <div className="composer-action-clip">
            <InputGroupAddon
              align="block-end"
              className="composer-actions"
              data-comparing={Boolean(comparisonAgents) || undefined}
              onClick={(event) => {
                const target = event.target as HTMLElement;
                if (
                  event.currentTarget.contains(target) &&
                  !target.closest("button")
                )
                  textbox.current?.focus();
              }}
            >
              <div className="composer-tools">
                <input
                  ref={fileInput}
                  className="sr-only"
                  type="file"
                  multiple
                  tabIndex={-1}
                  aria-label={t("attachments.choose")}
                  onChange={(event) => {
                    void intake(Array.from(event.target.files ?? []));
                    event.target.value = "";
                  }}
                />
                <InputGroupButton
                  variant="ghost"
                  size="icon-sm"
                  id={actionsId}
                  className="composer-actions-trigger rounded-full"
                  aria-label={t("composer.actions")}
                  title={t("composer.actions")}
                  aria-haspopup="dialog"
                  aria-expanded={!!actionMenu}
                  aria-controls={actionMenu ? `${actionsId}-panel` : undefined}
                  disabled={actionsDisabled}
                  onClick={() =>
                    setActionMenu((open) =>
                      open ? null : { page: "actions", query: "" },
                    )
                  }
                >
                  {uploading ? (
                    <LoaderCircle className="animate-spin" />
                  ) : (
                    <Plus />
                  )}
                </InputGroupButton>
                {topicZoom && (
                  <InputGroupButton
                    variant="ghost"
                    size="icon-sm"
                    className="composer-topic-zoom"
                    aria-expanded={topicZoom.expanded}
                    aria-label={
                      topicZoom.expanded
                        ? t("chat.collapseCurrentTopic")
                        : t("chat.expandRecentTopic")
                    }
                    title={
                      topicZoom.expanded
                        ? t("chat.collapseTopic")
                        : topicZoom.onToggle
                          ? t("chat.expandRecentTopicTitle", {
                              title: topicZoom.title || t("chat.topic"),
                            })
                          : t("chat.noRecentTopic")
                    }
                    disabled={!topicZoom.onToggle || sending || uploading}
                    onClick={() => {
                      textbox.current?.rememberSelection();
                      topicZoom.onToggle?.();
                    }}
                  >
                    {topicZoom.expanded ? <Minimize2 /> : <Maximize2 />}
                  </InputGroupButton>
                )}
                {newTopicToggle && !draft.editing && !sideMode && (
                  <InputGroupButton
                    variant={newTopicToggle.active ? "default" : "ghost"}
                    size="sm"
                    className="composer-new-topic-toggle"
                    aria-label={t("chat.newTopicDestination")}
                    aria-pressed={newTopicToggle.active}
                    title={
                      newTopicToggle.active
                        ? t(
                            newTopicToggle.hasOtherDraft
                              ? "chat.cancelNewTopicWithDraft"
                              : "chat.cancelNewTopic",
                          )
                        : t(
                            newTopicToggle.hasOtherDraft
                              ? "chat.startNewTopicWithDraft"
                              : "chat.startNewTopicToggle",
                          )
                    }
                    disabled={sending || uploading || archived}
                    onClick={() => {
                      textbox.current?.rememberSelection();
                      newTopicToggle.onToggle();
                    }}
                  >
                    <MessagesCircle
                      data-icon="inline-start"
                      aria-hidden="true"
                    />
                    <span className="composer-new-topic-label">
                      {t("chat.newTopicDestination")}
                    </span>
                    {newTopicToggle.hasOtherDraft && (
                      <span
                        className="composer-draft-dot"
                        aria-hidden="true"
                      />
                    )}
                  </InputGroupButton>
                )}
                {!reply &&
                  !fixedSession &&
                  !newSessionOnly &&
                  !topicLauncher &&
                  !editingSent &&
                  !sideMode && (
                  <MotionInputGroupButton
                    variant="ghost"
                    size="sm"
                    className="composer-mode-button"
                    layout
                    layoutDependency={draft.topic}
                    transition={{ duration: reduceMotion ? 0 : 0.16 }}
                    aria-label={t("chat.topic")}
                    aria-pressed={draft.topic}
                    title={
                      draft.topic
                        ? t("composer.command.chat")
                        : t("composer.command.topic")
                    }
                    disabled={sending}
                    onClick={() => {
                      chooseCommand(draft.topic ? "chat" : "topic");
                      textbox.current?.focus();
                    }}
                  >
                    <AnimatePresence initial={false} mode="popLayout">
                      <motion.span
                        key={draft.topic ? "topic" : "chat"}
                        className="composer-mode-label"
                        layout
                        layoutDependency={draft.topic}
                        initial={{ opacity: 0, y: reduceMotion ? 0 : 4 }}
                        animate={{ opacity: 1, y: 0 }}
                        exit={{ opacity: 0, y: reduceMotion ? 0 : -4 }}
                        transition={{ duration: reduceMotion ? 0 : 0.14 }}
                      >
                        {draft.topic ? (
                          <MessagesCircle data-icon="inline-start" />
                        ) : (
                          <MessageCircle data-icon="inline-start" />
                        )}
                        <span className="composer-action-detail">
                          {t(draft.topic ? "chat.topic" : "workspace.chat")}
                        </span>
                      </motion.span>
                    </AnimatePresence>
                  </MotionInputGroupButton>
                )}
                {comparisonSlots && (
                  <>
                    <InputGroupButton
                      variant="ghost"
                      size="icon-sm"
                      className="bg-control-selected text-foreground"
                      aria-label={t("comparison.title")}
                      aria-pressed={true}
                      title={t("comparison.cancel")}
                      disabled={sending}
                      onClick={() => {
                        chooseCommand("compare");
                        textbox.current?.focus();
                      }}
                    >
                      <Columns2 />
                    </InputGroupButton>
                    {canUseIsolatedWorktrees && (
                      <ToggleGroup
                        type="single"
                        variant="segmented"
                        size="sm"
                        value={comparisonMode}
                        disabled={sending}
                        aria-label={t("comparison.mode")}
                        onValueChange={(value) => {
                          if (value !== "chat" && value !== "worktree") return;
                          saveComparisonMode(value);
                          setDraft((d) => ({
                            ...d,
                            comparisonMode: value,
                          }));
                        }}
                      >
                        <ToggleGroupItem value="chat">
                          {t("comparison.modeChat")}
                        </ToggleGroupItem>
                        <ToggleGroupItem
                          value="worktree"
                          title={t("comparison.modeWorktreeHint")}
                        >
                          <GitBranch data-icon="inline-start" />
                          {t("comparison.modeWorktree")}
                        </ToggleGroupItem>
                      </ToggleGroup>
                    )}
                    {comparisonMode === "chat" &&
                      (comparisonAgents?.length ?? 0) > 1 && (
                        <Toggle
                          variant="outline"
                          className="min-w-0 text-muted-foreground aria-pressed:text-foreground"
                          aria-label={t("comparison.sharedScope")}
                          title={[
                            t("comparison.sharedScope"),
                            primaryDirectory(session ?? profile),
                          ].join("\n")}
                          pressed={shareScope}
                          disabled={sending}
                          onPressedChange={(comparisonSharedScope) =>
                            setDraft((d) => ({ ...d, comparisonSharedScope }))
                          }
                        >
                          {shareScope ? (
                            <Folder data-icon="inline-start" />
                          ) : (
                            <Folders data-icon="inline-start" />
                          )}
                          <span className="composer-action-detail truncate">
                            {t("comparison.sharedScope")}
                          </span>
                        </Toggle>
                      )}
                  </>
                )}
                {afterRunIds !== undefined && (
                  <InputGroupButton
                    variant="ghost"
                    size="icon-sm"
                    className="bg-control-selected text-foreground"
                    aria-label={t("after.title")}
                    aria-pressed={true}
                    title={t("after.cancel")}
                    disabled={sending}
                    onClick={() => {
                      chooseCommand("after");
                      textbox.current?.focus();
                    }}
                  >
                    <Clock />
                  </InputGroupButton>
                )}
                {choosingDirectory && !archived && (
                  <WorkingDirectoryPicker
                    copies={copies.data}
                    originalPath={primaryDirectory(profile)}
                    selected={copyId}
                    disabled={sending}
                    onSelect={(workingCopyId) =>
                      setDraft((draft) => ({ ...draft, workingCopyId }))
                    }
                  />
                )}
              </div>
              <div className="composer-submit">
                {!comparisonAgents && (
                  <>
                    {appPreferences.showContextUsage &&
                      !topicMode &&
                      !editingSent &&
                      !archived &&
                      !draftAgentId &&
                      session &&
                      session.kind !== "main" &&
                      sessionRuntime?.context && (
                        <ContextMeter context={sessionRuntime.context} />
                      )}
                    <PermissionMenu
                      providerType={runtime?.type}
                      permissions={catalog.data?.permissions}
                      legacyPermissions={catalog.data?.legacyPermissions}
                      value={
                        (!deferPermission &&
                          livePermissionRun?.selection.permission) ||
                        permission
                      }
                      open={permissionOpen}
                      onOpenChange={setPermissionOpen}
                      onChange={applyPermissionChoice}
                      disabled={sending || archived}
                      pending={changeRunPermission.isPending}
                      nextTurn={
                        running && (!livePermissionRun || !!deferPermission)
                      }
                      activeValue={matchingRun?.selection.permission}
                      autoApproving={approvalRun?.allowApprovals}
                      notice={permissionNotice}
                    />
                    <ModelPicker
                      key={draft.editing?.runId ?? selectionField}
                      providers={providers}
                      catalog={catalog}
                      cwd={cwd}
                      open={modelOpen}
                      initialFocus={modelFocus}
                      onOpenChange={(next) => {
                        setModelOpen(next);
                        if (!next) setModelFocus("search");
                      }}
                      onReturnToComposer={() => textbox.current?.focus()}
                      onConfigureRuntime={configureRuntime}
                      value={selection}
                      preferFavorites={preferFavorites}
                      effortHabit={preferences?.effortHabit}
                      selectionForProvider={selectionForProvider}
                      onChange={(next, fromFavorites, meta) => {
                        const hasExplicitPermission = Boolean(
                          sessionSelection?.permission || override?.permission,
                        );
                        const source =
                          next.provider !== selection.provider
                            ? hasExplicitPermission
                              ? (permissionSource ?? {
                                  provider: selection.provider,
                                  permission,
                                })
                              : undefined
                            : permissionSource;
                        setSelection(next, source, meta?.effortSource);
                        if (!meta?.effortSource) {
                          rememberModel(
                            agentId,
                            next,
                            fromFavorites,
                            meta?.modelEfforts,
                          );
                          if (!draft.editing) {
                            void persistAgentSelection(agentId, next, host.client);
                          }
                        } else if (!draft.editing) {
                          void persistAgentSelection(agentId, next, host.client);
                        }
                      }}
                      disabled={sending || changeRunPermission.isPending}
                    />
                  </>
                )}
                {running &&
                  activeRun &&
                  activeRun.status !== "unknown" &&
                  !(
                    isBackgroundWaitingRun(activeRun) &&
                    activeRun.canFinishWaiting
                  ) && (
                  <InputGroupButton
                    className="send-button rounded-full"
                    variant={hasContent ? "ghost" : "default"}
                    size="icon-sm"
                    aria-label={interruptLabel}
                    title={interruptLabel}
                    disabled={
                      interrupt.isPending || activeRun.status === "cancelling"
                    }
                    onClick={() => interrupt.mutate(activeRun)}
                  >
                    {interrupt.isPending || activeRun.status === "cancelling" ? (
                      <LoaderCircle className="animate-spin" />
                    ) : canPause ? (
                      <Pause fill="currentColor" />
                    ) : (
                      <Square fill="currentColor" />
                    )}
                  </InputGroupButton>
                )}
                {hasContent && alternateAction && (
                  <InputGroupButton
                    variant="ghost"
                    size="icon-sm"
                    aria-label={actionLabel(alternateAction)}
                    title={[
                      t("settings.followUpShortcutHint", {
                        action: actionLabel(alternateAction),
                        shortcut: shortcuts.alternate,
                      }),
                      alternateDelivery === "steer" && steerHint,
                    ]
                      .filter(Boolean)
                      .join("\n")}
                    disabled={!canSend}
                    onClick={() => submit(true)}
                  >
                    <alternateAction.Icon />
                  </InputGroupButton>
                )}
                {canResume && resumableRun && (
                  <InputGroupButton
                    className="send-button rounded-full"
                    variant="default"
                    size="icon-sm"
                    aria-label={t("chat.resumeReply")}
                    title={t("chat.resumeReply")}
                    disabled={resume.isPending || sending}
                    onClick={() =>
                      resume.mutate({
                        run: resumableRun,
                        commandId:
                          resumableRun.status === "paused"
                            ? undefined
                            : (resumeUncertain &&
                                resume.variables?.run.id === resumableRun.id &&
                                resume.variables.commandId) ||
                              crypto.randomUUID(),
                      })
                    }
                  >
                    {resume.isPending ? (
                      <LoaderCircle className="animate-spin" />
                    ) : (
                      <Play fill="currentColor" className="translate-x-[0.5px]" />
                    )}
                  </InputGroupButton>
                )}
                {((!running && !canResume) || hasContent || draft.editing) && (
                  <InputGroupButton
                    className="send-button rounded-full"
                    variant="default"
                    size={sendButtonText ? "sm" : "icon-sm"}
                    aria-label={sendLabel}
                    title={[
                      t("settings.composerShortcutHint", {
                        action: sendLabel,
                        shortcut: shortcuts.send,
                        newline: shortcuts.newline,
                      }),
                      defaultDelivery === "steer" && steerHint,
                    ]
                      .filter(Boolean)
                      .join("\n")}
                    disabled={!canSend}
                    onClick={(event) => submit(event.metaKey || event.ctrlKey)}
                  >
                    {sending ? (
                      <LoaderCircle className="animate-spin" />
                    ) : draft.editing ? (
                      <Check />
                    ) : defaultAction ? (
                      <defaultAction.Icon />
                    ) : (
                      <ArrowUp strokeWidth={2.3} />
                    )}
                    {sendButtonText && (
                      <span className="composer-action-detail">
                        {sendButtonText}
                      </span>
                    )}
                  </InputGroupButton>
                )}
              </div>
            </InputGroupAddon>
          </div>
        </div>
        {dragging && (
          <div className="attachment-drop">
            <Upload size={24} />
            <span>{t("attachments.drop")}</span>
          </div>
        )}
      </InputGroup>
      <SecretDialog
        open={secretDialogOpen}
        onOpenChange={setSecretDialogOpen}
        onePasswordEnabled={onePasswordEnabled}
        onAdd={(secret) => {
          setPendingSecrets((prev) => [...prev, secret]);
          requestAnimationFrame(() => textbox.current?.focus());
        }}
      />
    </div>
  );
}, areComposerPropsEqual);
