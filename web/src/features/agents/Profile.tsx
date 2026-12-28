import {
  WorkingCopies,
  type ScopeTab,
} from "@/features/worktrees/WorkingCopies";
import {
  useWorktreeSetup,
  WorktreeSetupFields,
} from "@/features/worktrees/WorktreeSetup";
import {
  ChangeActionsEditor,
  type ChangeActionTemplate,
} from "@/features/diff/ChangeActionsEditor";
import {
  effectiveChangeActionMode,
  useChangeActionSettings,
  useResolvedGlobalChangeActions,
} from "@/features/diff/changeActions";
import {
  copyKey,
  useWorkingCopies,
  worktreeKey,
  worktreeOptionsKey,
  worktreePath,
} from "@/features/worktrees/queries";
import { useTranslation } from "react-i18next";
import {
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
  type ReactNode,
} from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  FolderOpen,
  Folder,
  FolderPlus,
  ExternalLink,
  Monitor,
  Trash2,
  Archive,
  ChevronDown,
  ChevronRight,
  CornerDownLeft,
  Pencil,
  Plus,
} from "lucide-react";
import { isDesktopApp, desktopRuntime } from "@/api/desktop";
import { toast } from "sonner";
import {
  MaxChangeActions,
  type Agent,
  type Avatar,
  type CopyCheckout,
  type DelegationPolicy,
  type Overview,
  type Project,
} from "@/api/types.gen";
import { clientApi, fetchLocalOverview } from "@/api/client";
import { useHost } from "@/api/hostContext";
import { RemoteFolderPickerDialog } from "@/features/nodes/RemoteFolderBrowser";
import { Dialogs } from "@/api/desktop";
import { selectionSpeed, speedDisplayLabel } from "@/features/runtime/speed";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Field, FieldError, FieldLabel } from "@/components/ui/field";
import {
  DialogClose,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { RadioGroup, RadioGroupItem } from "@/components/ui/radio-group";
import { SearchableSelect } from "@/components/ui/searchable-select";
import { Textarea } from "@/components/ui/textarea";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { Switch } from "@/components/ui/switch";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { ErrorNotice } from "@/components/common";
import { AGENT_PERMISSION_POLICIES } from "@/features/runtime/permissionPolicy";
import { useProviders } from "@/features/runtime/queries";
import { directoryName, displayPath } from "@/lib/paths";
import { cn } from "@/lib/utils";
import { RuntimeIcon } from "@/components/RuntimeIcon";
import { connectionName } from "@/features/runtime/connections";
import { ProfileSkillsPanel } from "@/features/skills/ProfileSkillsPanel";
import { ProfileMcpServers } from "@/features/plugins/ProfileMcpServers";
import { useSkillSources } from "@/features/skills/skillsQuery";
import { useAutoSave } from "@/hooks/useAutoSave";
import { usePrefersReducedMotion } from "@/hooks/usePrefersReducedMotion";
import type { AutoSaveMode } from "@/lib/autoSave";
import {
  applyProjectToAgent,
  countActiveSetupCommands,
  mergeProfileSkills,
  normalizeChangeActionList,
  normalizeWorktreeSetup,
  projectContentSignature,
  snapshotProjectFields,
  type ProjectOwnedSnapshot,
} from "./profileSheetModel";

import { AgentAvatar } from "./AgentAvatar";
import { AgentMemoryCard } from "./AgentMemoryCard";
import { CreateAgentOptions } from "./CreateAgentOptions";
import { defaultAvatar } from "./avatarPalette";
import {
  allowsRemoteDelegation,
  canAcceptDelegations,
  defaultDelegationSettings,
  effectiveDelegationPolicy,
  effectiveGlobalDelegationWaitMode,
  effectiveMaxDelegationDepth,
  useDelegationSettings,
  useRemoteDelegationTargets,
} from "./delegationPolicy";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import { ModelTargetRow } from "./ModelTargetRow";
import AvatarPicker from "./AvatarPicker";
import { resolveBakedAvatar } from "./bakeAvatar";

function profileContentSignature(agent: Agent, homeDir: string) {
  const { createdAt: _createdAt, updatedAt: _updatedAt, ...rest } = agent;
  const worktreeSetup = normalizeWorktreeSetup(rest.profile.worktreeSetup);
  return JSON.stringify({
    ...rest,
    name: rest.name.trim(),
    profile: {
      ...rest.profile,
      description: (rest.profile.description ?? "").trim(),
      roots: rest.profile.roots.map((root) => ({
        id: root.id,
        path: displayPath(root.path.trim(), homeDir),
      })),
      skills: rest.profile.skills ?? [],
      disabledSkills: rest.profile.disabledSkills ?? [],
      delegationPolicy: rest.profile.delegationPolicy || "",
      acceptDelegations: rest.profile.acceptDelegations !== false,
      allowRemoteDelegation: rest.profile.allowRemoteDelegation !== false,
      maxDelegationDepth: rest.profile.maxDelegationDepth || 0,
      delegationWaitMode: rest.profile.delegationWaitMode || "",
      delegations: (rest.profile.delegations ?? []).map((rule) => ({
        deviceId: rule.deviceId || "",
        agentId: rule.agentId,
        confirm: !!rule.confirm,
      })),
      memoryEnabled: rest.profile.memoryEnabled !== false,
      memoryIsolateExternal: rest.profile.memoryIsolateExternal !== false,
      disableNativeMemory: !!rest.profile.disableNativeMemory,
      worktreeSetup,
      worktreeSyncLocalEnv: rest.profile.worktreeSyncLocalEnv !== false,
      changeActions: normalizeChangeActionList(rest.profile.changeActions),
    },
  });
}

function newAgentDraft(
  homeDir: string,
  defaultAgent?: Agent,
  source?: Agent,
  copySuffix = "",
): Agent {
  const defaults = defaultAgent?.profile;
  const defaultPath = defaults?.roots.find(
    ({ id }) => id === defaults.primaryRootId,
  )?.path;
  const profile = source?.profile;
  const sourceRoots = profile?.roots.length
    ? profile.roots
    : [{ id: "", path: defaultPath || homeDir || "~" }];
  const roots = sourceRoots.map(({ path }) => ({
    id: crypto.randomUUID(),
    path,
  }));
  const primaryIndex = sourceRoots.findIndex(
    ({ id }) => id === profile?.primaryRootId,
  );
  let name = source?.name ?? "";
  if (source) {
    const suffix = ` ${copySuffix}`;
    const characters = Array.from(name);
    const encoder = new TextEncoder();
    while (name && encoder.encode(name + suffix).length > 100) {
      characters.pop();
      name = characters.join("");
    }
    name = name.trimEnd() + suffix;
  }
  return {
    id: "",
    name,
    avatar: source?.avatar ?? defaultAvatar,
    archived: false,
    createdAt: "",
    updatedAt: "",
    profile: {
      instructions: "",
      provider: "",
      model: "",
      permission: "",
      ...profile,
      roots,
      primaryRootId: (roots[primaryIndex] ?? roots[0]).id,
      skills: profile?.skills ?? [],
      delegations: profile?.delegations ?? [],
    },
  };
}

function rebaseProfileDraft(draft: Agent, previous: Agent, latest: Agent) {
  const sameSharedProject =
    !!previous.profile.projectId &&
    previous.profile.projectId === latest.profile.projectId;
  const contents = ({ updatedAt, archived, profile, ...identity }: Agent) => {
    const {
      provider,
      model,
      effort,
      fast,
      speed,
      disabledSkills,
      mcpServers,
      roots,
      primaryRootId,
      worktreeSetup,
      worktreeSyncLocalEnv,
      changeActions,
      ...settings
    } = profile;
    void provider;
    void model;
    void effort;
    void fast;
    void speed;
    void mcpServers;
    return JSON.stringify({
      identity,
      settings,
      scope: sameSharedProject
        ? undefined
        : {
            roots,
            primaryRootId,
            worktreeSetup,
            worktreeSyncLocalEnv: worktreeSyncLocalEnv !== false,
            changeActions,
          },
    });
  };
  if (contents(previous) !== contents(latest)) return latest;

  const before = new Set(
    previous.profile.disabledSkills?.map((name) => name.toLowerCase()),
  );
  const edited = draft.profile.disabledSkills ?? [];
  const editedNames = new Set(edited.map((name) => name.toLowerCase()));
  const saved = latest.profile.disabledSkills ?? [];
  const savedNames = new Set(saved.map((name) => name.toLowerCase()));
  const disabledSkills = saved.filter(
    (name) =>
      !before.has(name.toLowerCase()) || editedNames.has(name.toLowerCase()),
  );
  disabledSkills.push(
    ...edited.filter(
      (name) =>
        !before.has(name.toLowerCase()) && !savedNames.has(name.toLowerCase()),
    ),
  );
  const prevMcp = new Set(previous.profile.mcpServers ?? []);
  const editedMcp = draft.profile.mcpServers ?? [];
  const editedMcpSet = new Set(editedMcp);
  const savedMcp = latest.profile.mcpServers ?? [];
  const savedMcpSet = new Set(savedMcp);
  const mergedMcp = savedMcp.filter(
    (id) => !prevMcp.has(id) || editedMcpSet.has(id),
  );
  mergedMcp.push(
    ...editedMcp.filter((id) => !prevMcp.has(id) && !savedMcpSet.has(id)),
  );
  return {
    ...draft,
    archived: latest.archived,
    updatedAt: latest.updatedAt,
    profile: {
      ...draft.profile,
      ...(sameSharedProject
        ? snapshotProjectFields({
            roots: latest.profile.roots,
            primaryRootId: latest.profile.primaryRootId,
            worktreeSetup: latest.profile.worktreeSetup,
            worktreeSyncLocalEnv: latest.profile.worktreeSyncLocalEnv,
            changeActions: latest.profile.changeActions,
          })
        : {}),
      provider: latest.profile.provider,
      model: latest.profile.model,
      effort: latest.profile.effort,
      fast: latest.profile.fast,
      speed: latest.profile.speed,
      disabledSkills,
      mcpServers: mergedMcp.length ? mergedMcp : undefined,
    },
  };
}

export type CreateAgentDraftSeed = {
  name: string;
  avatar?: Avatar;
  description?: string;
  instructions?: string;
  permission?: Agent["profile"]["permission"];
  memoryEnabled?: boolean;
  memoryIsolateExternal?: boolean;
  disableNativeMemory?: boolean;
  delegationPolicy?: DelegationPolicy | "";
  delegationWaitMode?: Agent["profile"]["delegationWaitMode"];
  maxDelegationDepth?: number;
  acceptDelegations?: boolean;
};

type ProfileCreation = {
  defaultAgent?: Agent;
  source?: Agent;
  deviceSelector?: ReactNode;
  initialDraft?: CreateAgentDraftSeed;
  onDraftChange?: (seed: CreateAgentDraftSeed) => void;
  onSave: (agent: Agent) => void;
};

// Streamed run updates must not re-render the profile form.
const selectProfileDefaults = ({
  permissionSettings,
  lastSelection,
  changeActionSettings,
}: Overview) => ({
  permissionSettings,
  lastSelection,
  changeActionSettings,
});

type ProfileSectionKey =
  | "role"
  | "scope"
  | "actions"
  | "skills"
  | "mcp"
  | "delegation";

const PROFILE_SECTION_KEYS: readonly ProfileSectionKey[] = [
  "role",
  "scope",
  "actions",
  "skills",
  "mcp",
  "delegation",
];

export function Profile({
  agent: existingAgent,
  creation,
  agents,
  projects = [],
  homeDir,
  onOpenAutomation,
  onOpenSession,
}: {
  agents: Agent[];
  projects?: Project[];
  homeDir: string;
  onOpenAutomation?: (automationId: string) => void;
  onOpenSession?: (target: {
    chatId: string;
    sessionId: string;
    runId?: string;
    title?: string;
  }) => void;
} & (
  | { agent: Agent; creation?: never }
  | { agent?: never; creation: ProfileCreation }
)) {
  const { t } = useTranslation();
  const prefersReducedMotion = usePrefersReducedMotion();
  const rootRef = useRef<HTMLDivElement>(null);
  const scopeId = useId();
  const formId = `${scopeId}-profile`;
  const providers = useProviders();
  const selectCopyName = useRef(!!creation?.source);
  const nameInput = useRef<HTMLInputElement>(null);
  const creationBody = useRef<HTMLDivElement>(null);
  const focusNameAfterSourceChange = useRef(false);
  const [createMode, setCreateMode] = useState<"new" | "copy">(
    creation?.source ? "copy" : "new",
  );
  const [instructionsExpanded, setInstructionsExpanded] = useState(false);
  const [addActionKey, setAddActionKey] = useState(0);
  const [activeSection, setActiveSection] = useState<ProfileSectionKey>("role");
  const [projectMenuOpen, setProjectMenuOpen] = useState(false);
  const [renameDraft, setRenameDraft] = useState("");
  const [confirmDeleteProject, setConfirmDeleteProject] = useState(false);
  const [saveSharedOpen, setSaveSharedOpen] = useState(false);
  const [newProjectName, setNewProjectName] = useState("");
  const [inlinePathOpen, setInlinePathOpen] = useState(false);
  const [inlinePathValue, setInlinePathValue] = useState("");
  const inlinePathInputRef = useRef<HTMLInputElement>(null);
  const overviewQuery = useQuery({
    queryKey: ["overview"],
    queryFn: fetchLocalOverview,
    staleTime: Infinity,
    select: selectProfileDefaults,
  });
  const globalPermissionMode =
    overviewQuery.data?.permissionSettings?.defaultMode ?? "auto";
  const copyMode = createMode === "copy";
  const copyFrom = (source: Agent) => ({
    sourceId: source.id,
    draft: newAgentDraft(
      homeDir,
      creation?.defaultAgent,
      source,
      t("agents.copySuffix"),
    ),
  });
  const [copy, setCopy] = useState(() =>
    creation?.source ? copyFrom(creation.source) : undefined,
  );
  const [savedProfile, setSavedProfile] = useState(() => {
    if (existingAgent) return existingAgent;
    const base = newAgentDraft(homeDir, creation?.defaultAgent);
    const seed = creation?.initialDraft;
    if (!seed) return base;
    return {
      ...base,
      name: seed.name || base.name,
      avatar: seed.avatar ?? base.avatar,
      profile: {
        ...base.profile,
        description: seed.description ?? base.profile.description,
        instructions: seed.instructions ?? base.profile.instructions,
        permission: seed.permission ?? base.profile.permission,
        memoryEnabled: seed.memoryEnabled ?? base.profile.memoryEnabled,
        memoryIsolateExternal:
          seed.memoryIsolateExternal ?? base.profile.memoryIsolateExternal,
        disableNativeMemory:
          seed.disableNativeMemory ?? base.profile.disableNativeMemory,
        delegationPolicy:
          seed.delegationPolicy ?? base.profile.delegationPolicy,
        delegationWaitMode:
          seed.delegationWaitMode ?? base.profile.delegationWaitMode,
        maxDelegationDepth:
          seed.maxDelegationDepth ?? base.profile.maxDelegationDepth,
        acceptDelegations:
          seed.acceptDelegations ?? base.profile.acceptDelegations,
      },
    };
  });
  const agent = existingAgent ?? savedProfile;
  const creating = !existingAgent;
  // Keep optional fields mounted for form validation after their first use.
  const [moreOptions, setMoreOptions] = useState<boolean>();
  const showOptions = !creating || !!moreOptions;
  const [baseDraft, setBaseDraft] = useState(savedProfile);
  const draft = (copyMode && copy?.draft) || baseDraft;
  const onDraftChangeRef = useRef(creation?.onDraftChange);
  onDraftChangeRef.current = creation?.onDraftChange;
  useEffect(() => {
    if (!creating || copyMode) return;
    onDraftChangeRef.current?.({
      name: baseDraft.name,
      avatar: baseDraft.avatar,
      description: baseDraft.profile.description,
      instructions: baseDraft.profile.instructions,
      permission: baseDraft.profile.permission,
      memoryEnabled: baseDraft.profile.memoryEnabled,
      memoryIsolateExternal: baseDraft.profile.memoryIsolateExternal,
      disableNativeMemory: baseDraft.profile.disableNativeMemory,
      delegationPolicy: baseDraft.profile.delegationPolicy,
      delegationWaitMode: baseDraft.profile.delegationWaitMode,
      maxDelegationDepth: baseDraft.profile.maxDelegationDepth,
      acceptDelegations: baseDraft.profile.acceptDelegations,
    });
  }, [creating, copyMode, baseDraft]);
  const hasDraft = !copyMode || !!copy;
  const linkedProject = draft.profile.projectId
    ? projects.find((item) => item.id === draft.profile.projectId)
    : undefined;
  const [savedProject, setSavedProject] = useState<Project | undefined>(
    () => linkedProject,
  );
  const [projectDraft, setProjectDraft] = useState<Project | undefined>(
    () => linkedProject,
  );
  const activeProject =
    !creating && linkedProject
      ? projectDraft?.id === linkedProject.id
        ? projectDraft
        : linkedProject
      : undefined;
  const activeProjectIdRef = useRef(activeProject?.id ?? "");
  activeProjectIdRef.current = activeProject?.id ?? "";
  const worktreeOwner = linkedProject ? "project" : "agent";
  const worktreeOwnerId = linkedProject ? linkedProject.id : agent.id;
  const setup = useWorktreeSetup(worktreeOwnerId, worktreeOwner);
  const [wtOpen, setWtOpen] = useState(() => !!setup.batch);
  const [scopeTab, setScopeTab] = useState<ScopeTab>(
    setup.batch?.kind ?? "group",
  );
  useEffect(() => {
    if (setup.batch) {
      setWtOpen(true);
      setScopeTab(setup.batch.kind);
    }
  }, [setup.batch]);
  const pendingModeRef = useRef<AutoSaveMode>("immediate");
  const dirtyByUserRef = useRef(false);
  const seenUpdatedAts = useRef(
    new Set(existingAgent ? [existingAgent.updatedAt] : []),
  );
  const prevSavedRef = useRef(savedProfile);
  const projectPendingModeRef = useRef<AutoSaveMode>("immediate");
  const projectDirtyRef = useRef(false);
  const seenProjectUpdatedAts = useRef(
    new Set(linkedProject ? [linkedProject.updatedAt] : []),
  );
  const pendingProjectUndoRef = useRef<{
    projectId: string;
    snapshot: ProjectOwnedSnapshot;
  } | null>(null);
  const formatProjectPath = (raw: string) => displayPath(raw, homeDir);

  const updateDraft = (
    update: (current: Agent) => Agent,
    mode: AutoSaveMode = "immediate",
  ) => {
    if (!creating) {
      pendingModeRef.current = mode;
      dirtyByUserRef.current = true;
    }
    if (copyMode) {
      setCopy(
        (current) => current && { ...current, draft: update(current.draft) },
      );
    } else {
      setBaseDraft(update);
    }
  };
  const p = draft.profile;
  const activeRoots = activeProject ? activeProject.roots : p.roots;
  const activePrimaryRootId = activeProject
    ? activeProject.primaryRootId
    : p.primaryRootId;
  const activeWorktreeSetup = activeProject
    ? activeProject.worktreeSetup
    : p.worktreeSetup;
  const activeWorktreeSyncLocalEnv = activeProject
    ? activeProject.worktreeSyncLocalEnv !== false
    : p.worktreeSyncLocalEnv !== false;
  const activeChangeActions = activeProject
    ? (activeProject.changeActions ?? [])
    : (p.changeActions ?? []);
  const available =
    providers.data?.filter((runtime) => runtime.available) ?? [];
  const delegations = p.delegations ?? [];
  const cwd =
    activeRoots.find((root) => root.id === activePrimaryRootId)?.path ?? "";
  const previewProviderId =
    p.provider ||
    available.find(
      (runtime) => runtime.id === overviewQuery.data?.lastSelection?.provider,
    )?.id ||
    available.find(
      (runtime) => runtime.id === creation?.defaultAgent?.profile.provider,
    )?.id ||
    available.find((runtime) => runtime.installed)?.id ||
    available[0]?.id ||
    "";
  const host = useHost();
  const queryClient = host.client;
  const desktop = isDesktopApp();
  const peerNode = host.peer;
  const canPickDirectory = desktop || !!peerNode;
  const canOpenLocalDirectory = desktop && !peerNode;
  const [remoteDirPicker, setRemoteDirPicker] = useState<{
    open: boolean;
    rootId?: string;
    initialPath?: string;
  }>({ open: false });
  const change = (
    profile: Partial<Agent["profile"]>,
    mode: AutoSaveMode = "immediate",
  ) =>
    updateDraft((d) => ({ ...d, profile: { ...d.profile, ...profile } }), mode);
  const updateScopeFields = (
    patch: Partial<ProjectOwnedSnapshot>,
    mode: AutoSaveMode = "immediate",
    undoable = false,
  ) => {
    if (!creating && activeProject) {
      if (undoable) {
        pendingProjectUndoRef.current = {
          projectId: activeProject.id,
          snapshot: snapshotProjectFields(activeProject),
        };
      }
      projectPendingModeRef.current = mode;
      projectDirtyRef.current = true;
      setProjectDraft((current) => {
        const base =
          current?.id === activeProject.id ? current : activeProject;
        return { ...base, ...patch };
      });
      return;
    }
    change(patch, mode);
  };
  const setDirectory = (id: string, path: string) =>
    updateScopeFields(
      {
        roots: activeRoots.map((root) =>
          root.id === id ? { ...root, path } : root,
        ),
      },
      "debounced",
      false,
    );
  const addDirectories = (paths: string[]) => {
    if (!paths.length) return;
    const added = [...new Set(paths.map((item) => item.trim()))].filter(
      (path) => path && !activeRoots.some((root) => root.path === path),
    );
    if (!added.length) {
      toast.info(t("profile.directoryAlreadyAdded"));
      return;
    }
    // Reuse an edited row's ID when the picker fills its cleared path.
    const roots = activeRoots.map((root) => {
      const path = root.path.trim() ? undefined : added.shift();
      return path ? { ...root, path } : root;
    });
    roots.push(...added.map((path) => ({ id: crypto.randomUUID(), path })));
    updateScopeFields(
      { roots, primaryRootId: activePrimaryRootId || roots[0].id },
      "immediate",
      true,
    );
  };
  const applyPickedDirectories = (paths: string[], rootId?: string) => {
    if (!rootId) return addDirectories(paths);
    const [path] = paths;
    if (!path) return;
    if (
      activeRoots.some((root) => root.id !== rootId && root.path === path)
    ) {
      toast.info(t("profile.directoryAlreadyAdded"));
      return;
    }
    updateScopeFields(
      {
        roots: activeRoots.map((root) =>
          root.id === rootId ? { ...root, path } : root,
        ),
      },
      "immediate",
      true,
    );
  };
  const pickDirectory = useMutation({
    mutationFn: (rootId?: string) => {
      const path =
        activeRoots.find((root) => root.id === rootId)?.path || cwd || homeDir;
      return Dialogs.pickDirectories(path === "~" ? homeDir : path, !rootId);
    },
    onSuccess: (paths, rootId) => applyPickedDirectories(paths, rootId),
    onError: (error) =>
      toast.error(t("profile.directoryPickerError"), {
        description: error.message,
      }),
  });
  const requestPickDirectory = (rootId?: string) => {
    if (peerNode) {
      const initialPath =
        activeRoots.find((root) => root.id === rootId)?.path ||
        activeRoots[0]?.path ||
        "";
      setRemoteDirPicker({ open: true, rootId, initialPath });
      return;
    }
    pickDirectory.mutate(rootId);
  };
  const openDirectory = useMutation({
    mutationFn: Dialogs.openDirectory,
    onError: (error) =>
      toast.error(t("profile.directoryOpenError"), {
        description: error.message,
      }),
  });

  function applySavedAgent(saved: Agent, previous?: Agent) {
    queryClient.setQueryData<Overview>(
      ["overview"],
      (data) =>
        data && {
          ...data,
          agents: data.agents.map((current) =>
            current.id === saved.id ? saved : current,
          ),
        },
    );
    void queryClient.invalidateQueries({ queryKey: ["overview"] });
    const skillsChanged =
      !previous ||
      previous.archived !== saved.archived ||
      previous.profile.provider !== saved.profile.provider ||
      previous.profile.projectId !== saved.profile.projectId ||
      JSON.stringify(previous.profile.roots) !==
        JSON.stringify(saved.profile.roots) ||
      JSON.stringify(previous.profile.skills ?? []) !==
        JSON.stringify(saved.profile.skills ?? []) ||
      JSON.stringify(previous.profile.disabledSkills ?? []) !==
        JSON.stringify(saved.profile.disabledSkills ?? []);
    if (skillsChanged) {
      void queryClient.invalidateQueries({ queryKey: ["skills"] });
    }
    const scopeChanged =
      !previous ||
      previous.profile.projectId !== saved.profile.projectId ||
      previous.profile.primaryRootId !== saved.profile.primaryRootId ||
      JSON.stringify(previous.profile.roots) !==
        JSON.stringify(saved.profile.roots) ||
      JSON.stringify(previous.profile.worktreeSetup ?? {}) !==
        JSON.stringify(saved.profile.worktreeSetup ?? {}) ||
      (previous.profile.worktreeSyncLocalEnv !== false) !==
        (saved.profile.worktreeSyncLocalEnv !== false);
    if (scopeChanged) {
      void queryClient.invalidateQueries({ queryKey: copyKey(saved.id) });
      void queryClient.invalidateQueries({
        queryKey: worktreeOptionsKey(saved.id),
      });
    }
  }

  // Creation mode uses an explicit submit mutation.
  const createSave = useMutation({
    mutationFn: async (value: Agent) => {
      const baked = await resolveBakedAvatar(value, undefined, queryClient);
      const providerAvailable = available.some(
        (runtime) => runtime.id === baked.profile.provider,
      );
      const payload =
        baked.profile.provider && !providerAvailable
          ? {
              ...baked,
              profile: {
                ...baked.profile,
                provider: "",
                model: "",
                effort: "",
                fast: false,
                speed: undefined,
              },
            }
          : baked;
      return host.api<Agent>("/agents", payload, "POST");
    },
    onSuccess: (saved) => {
      applySavedAgent(saved);
      creation?.onSave(saved);
      toast.success(t("profile.saved"));
    },
  });

  const latestDraftSigRef = useRef(profileContentSignature(draft, homeDir));
  useLayoutEffect(() => {
    latestDraftSigRef.current = profileContentSignature(draft, homeDir);
  });

  const autoSave = useAutoSave<Agent, Agent>({
    initialSignature: existingAgent
      ? profileContentSignature(existingAgent, homeDir)
      : undefined,
    save: async (value) => {
      const baked = await resolveBakedAvatar(
        value,
        prevSavedRef.current,
        queryClient,
      );
      return host.api<Agent>(`/agents/${baked.id}`, baked, "PUT");
    },
    rebase: (latest, saved) => ({
      ...latest,
      updatedAt: saved.updatedAt,
    }),
    onSaved: (saved, _sent, sentSig) => {
      const previous = prevSavedRef.current;
      archiveSave.reset();
      prevSavedRef.current = saved;
      seenUpdatedAts.current.add(saved.updatedAt);
      setSavedProfile(saved);
      const savedSig = profileContentSignature(saved, homeDir);
      autoSave.syncSaved(savedSig);
      if (latestDraftSigRef.current === sentSig) {
        dirtyByUserRef.current = false;
        setBaseDraft(saved);
      } else {
        setBaseDraft((current) => ({ ...current, updatedAt: saved.updatedAt }));
      }
      applySavedAgent(saved, previous);
    },
  });

  const latestProjectSigRef = useRef(
    activeProject
      ? projectContentSignature(activeProject, formatProjectPath)
      : "",
  );
  useLayoutEffect(() => {
    latestProjectSigRef.current = activeProject
      ? projectContentSignature(activeProject, formatProjectPath)
      : "";
  });

  const applySavedProjectToCache = (saved: Project) => {
    queryClient.setQueryData<Overview>(["overview"], (data) =>
      data
        ? {
            ...data,
            projects: (data.projects ?? []).map((item) =>
              item.id === saved.id ? saved : item,
            ),
            agents: data.agents.map((item) => applyProjectToAgent(item, saved)),
          }
        : data,
    );
    void queryClient.invalidateQueries({ queryKey: ["overview"] });
    void queryClient.invalidateQueries({ queryKey: ["skills"] });
    void queryClient.invalidateQueries({ queryKey: ["working-copies"] });
    void queryClient.invalidateQueries({ queryKey: ["worktrees"] });
    void queryClient.invalidateQueries({ queryKey: ["worktree-options"] });
  };

  const syncAgentCopyFromProject = (saved: Project) => {
    setSavedProfile((prev) => applyProjectToAgent(prev, saved));
    prevSavedRef.current = applyProjectToAgent(prevSavedRef.current, saved);
    setBaseDraft((prev) => {
      const next = applyProjectToAgent(prev, saved);
      if (!dirtyByUserRef.current) {
        autoSave.syncSaved(profileContentSignature(next, homeDir));
      }
      return next;
    });
  };

  const linkedAgents = useMemo(() => {
    if (!linkedProject) return [];
    const others = agents.filter(
      (item) => item.id !== agent.id && item.profile.projectId === linkedProject.id,
    );
    return [draft, ...others];
  }, [agents, agent.id, draft, linkedProject]);
  const linkedAgentCountRef = useRef(linkedAgents.length);
  linkedAgentCountRef.current = linkedAgents.length;

  const projectAutoSave = useAutoSave<Project, Project>({
    initialSignature: linkedProject
      ? projectContentSignature(linkedProject, formatProjectPath)
      : undefined,
    save: (value) => {
      const cleanedSetup = normalizeWorktreeSetup(value.worktreeSetup);
      const payload: Project = {
        ...value,
        name: value.name.trim(),
        worktreeSetup: Object.keys(cleanedSetup).length
          ? cleanedSetup
          : undefined,
        changeActions: value.changeActions?.length
          ? value.changeActions
          : undefined,
      };
      return host.api<Project>(`/projects/${value.id}`, payload, "PUT");
    },
    rebase: (latest, saved) => ({
      ...latest,
      updatedAt: saved.updatedAt,
    }),
    onSaved: (saved, _sent, sentSig) => {
      seenProjectUpdatedAts.current.add(saved.updatedAt);
      setSavedProject(saved);
      const savedSig = projectContentSignature(saved, formatProjectPath);
      projectAutoSave.syncSaved(savedSig);
      if (latestProjectSigRef.current === sentSig) {
        projectDirtyRef.current = false;
        setProjectDraft(saved);
      } else {
        setProjectDraft((current) =>
          current?.id === saved.id
            ? { ...current, updatedAt: saved.updatedAt }
            : current,
        );
      }
      syncAgentCopyFromProject(saved);
      applySavedProjectToCache(saved);

      const undo = pendingProjectUndoRef.current;
      if (undo && undo.projectId === saved.id) {
        pendingProjectUndoRef.current = null;
        const count = Math.max(linkedAgentCountRef.current, 1);
        toast.success(
          t("profile.syncedToProject", { name: saved.name, count }),
          {
            action: {
              label: t("common.undo"),
              onClick: () => {
                if (activeProjectIdRef.current !== saved.id) return;
                projectPendingModeRef.current = "immediate";
                projectDirtyRef.current = true;
                setProjectDraft((current) =>
                  current?.id === saved.id
                    ? { ...current, ...undo.snapshot }
                    : current,
                );
                toast.info(t("profile.undone"));
              },
            },
          },
        );
      }
    },
  });

  // Sync projectDraft when switching linked project or receiving external updates.
  useEffect(() => {
    if (creating) return;
    if (!linkedProject) {
      projectDirtyRef.current = false;
      pendingProjectUndoRef.current = null;
      setSavedProject(undefined);
      setProjectDraft(undefined);
      projectAutoSave.cancelPending();
      return;
    }
    if (savedProject?.id !== linkedProject.id) {
      projectDirtyRef.current = false;
      pendingProjectUndoRef.current = null;
      seenProjectUpdatedAts.current = new Set([linkedProject.updatedAt]);
      setSavedProject(linkedProject);
      setProjectDraft(linkedProject);
      projectAutoSave.cancelPending();
      projectAutoSave.syncSaved(
        projectContentSignature(linkedProject, formatProjectPath),
      );
      return;
    }
    if (
      savedProject.updatedAt === linkedProject.updatedAt ||
      seenProjectUpdatedAts.current.has(linkedProject.updatedAt)
    ) {
      return;
    }
    seenProjectUpdatedAts.current.add(linkedProject.updatedAt);
    setSavedProject(linkedProject);
    const externalSig = projectContentSignature(
      linkedProject,
      formatProjectPath,
    );
    projectAutoSave.syncSaved(externalSig);
    if (!projectDirtyRef.current) {
      setProjectDraft(linkedProject);
    } else {
      setProjectDraft((current) =>
        current?.id === linkedProject.id
          ? { ...current, updatedAt: linkedProject.updatedAt }
          : linkedProject,
      );
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [creating, linkedProject, savedProject?.id, savedProject?.updatedAt, homeDir]);

  const renameProject = useMutation({
    mutationFn: (name: string) => {
      if (!activeProject) throw new Error(t("common.error"));
      projectAutoSave.cancelPending();
      const cleanedSetup = normalizeWorktreeSetup(activeProject.worktreeSetup);
      const payload: Project = {
        ...activeProject,
        name: name.trim(),
        worktreeSetup: Object.keys(cleanedSetup).length
          ? cleanedSetup
          : undefined,
        changeActions: activeProject.changeActions?.length
          ? activeProject.changeActions
          : undefined,
      };
      return host.api<Project>(`/projects/${activeProject.id}`, payload, "PUT");
    },
    onSuccess: (saved) => {
      seenProjectUpdatedAts.current.add(saved.updatedAt);
      projectDirtyRef.current = false;
      setSavedProject(saved);
      setProjectDraft(saved);
      projectAutoSave.syncSaved(
        projectContentSignature(saved, formatProjectPath),
      );
      syncAgentCopyFromProject(saved);
      applySavedProjectToCache(saved);
      setProjectMenuOpen(false);
      toast.success(t("profile.projectRenamed", { name: saved.name }));
    },
  });

  const createSharedProject = useMutation({
    mutationFn: (name: string) => {
      const cleanedSetup = normalizeWorktreeSetup(activeWorktreeSetup);
      const payload: Project = {
        id: "",
        name: name.trim(),
        roots: activeRoots.map((root) => ({ ...root })),
        primaryRootId: activePrimaryRootId,
        worktreeSetup: Object.keys(cleanedSetup).length
          ? cleanedSetup
          : undefined,
        worktreeSyncLocalEnv: activeWorktreeSyncLocalEnv ? undefined : false,
        changeActions: activeChangeActions.length
          ? activeChangeActions.map((item) => ({ ...item }))
          : undefined,
        createdAt: "",
        updatedAt: "",
      };
      return host.api<Project>("/projects", payload, "POST");
    },
    onSuccess: (saved) => {
      queryClient.setQueryData<Overview>(["overview"], (data) =>
        data
          ? { ...data, projects: [...(data.projects ?? []), saved] }
          : data,
      );
      void queryClient.invalidateQueries({ queryKey: ["overview"] });
      void queryClient.invalidateQueries({ queryKey: ["working-copies"] });
      void queryClient.invalidateQueries({ queryKey: ["worktrees"] });
      void queryClient.invalidateQueries({ queryKey: ["worktree-options"] });
      seenProjectUpdatedAts.current = new Set([saved.updatedAt]);
      setSavedProject(saved);
      setProjectDraft(saved);
      projectAutoSave.syncSaved(
        projectContentSignature(saved, formatProjectPath),
      );
      change(
        {
          projectId: saved.id,
          ...snapshotProjectFields(saved),
        },
        "immediate",
      );
      setSaveSharedOpen(false);
      toast.success(t("profile.projectCreated", { name: saved.name }));
    },
  });

  const deleteSharedProject = useMutation({
    mutationFn: () => {
      if (!activeProject) throw new Error(t("common.error"));
      projectAutoSave.cancelPending();
      return host.api(`/projects/${activeProject.id}`, {}, "DELETE");
    },
    onSuccess: () => {
      const removedId = activeProject?.id;
      const keep = activeProject ? snapshotProjectFields(activeProject) : undefined;
      projectDirtyRef.current = false;
      pendingProjectUndoRef.current = null;
      setConfirmDeleteProject(false);
      setProjectMenuOpen(false);
      setSavedProject(undefined);
      setProjectDraft(undefined);
      if (removedId) {
        queryClient.setQueryData<Overview>(["overview"], (data) =>
          data
            ? {
                ...data,
                projects: (data.projects ?? []).filter(
                  (item) => item.id !== removedId,
                ),
                agents: data.agents.map((item) =>
                  item.profile.projectId === removedId
                    ? { ...item, profile: { ...item.profile, projectId: "" } }
                    : item,
                ),
              }
            : data,
        );
      }
      setBaseDraft((current) => ({
        ...current,
        profile: { ...current.profile, projectId: "", ...(keep ?? {}) },
      }));
      void queryClient.invalidateQueries({ queryKey: ["overview"] });
      void queryClient.invalidateQueries({ queryKey: ["working-copies"] });
      void queryClient.invalidateQueries({ queryKey: ["worktrees"] });
      toast.success(t("projects.deleted"));
    },
  });

  // Archive / Restore keeps an explicit action so a 409 conflict (active runs)
  // never leaves the local toggle out of sync with server state.
  const archiveSave = useMutation({
    mutationFn: (value: Agent) =>
      host.api<Agent>(`/agents/${existingAgent!.id}`, value, "PUT"),
    onSuccess: (saved) => {
      const previous = prevSavedRef.current;
      prevSavedRef.current = saved;
      seenUpdatedAts.current.add(saved.updatedAt);
      dirtyByUserRef.current = false;
      setSavedProfile(saved);
      setBaseDraft(saved);
      autoSave.syncSaved(profileContentSignature(saved, homeDir));
      applySavedAgent(saved, previous);
    },
  });

  // Reconcile external updates (e.g. Skills page toggles or sidebar archive).
  useEffect(() => {
    if (!existingAgent) return;
    if (
      savedProfile.updatedAt === existingAgent.updatedAt ||
      seenUpdatedAts.current.has(existingAgent.updatedAt)
    )
      return;
    seenUpdatedAts.current.add(existingAgent.updatedAt);
    const previous = savedProfile;
    setSavedProfile(existingAgent);
    prevSavedRef.current = existingAgent;
    const externalSig = profileContentSignature(existingAgent, homeDir);
    autoSave.syncSaved(externalSig);
    setBaseDraft((current) => {
      const rebased = rebaseProfileDraft(current, previous, existingAgent);
      if (profileContentSignature(rebased, homeDir) === externalSig) {
        dirtyByUserRef.current = false;
      }
      return rebased;
    });
  }, [existingAgent, savedProfile, homeDir, autoSave.syncSaved]);

  const installed = providers.data?.find(
    (provider) => provider.id === previewProviderId,
  );
  const supportsSkills = installed?.capabilities.skills === true;
  const skillScope = useMemo(
    () => ({ roots: activeRoots, primaryRootId: activePrimaryRootId }),
    [activeRoots, activePrimaryRootId],
  );
  const skillSources = useSkillSources(
    previewProviderId,
    skillScope,
    hasDraft && supportsSkills && showOptions,
  );
  const unifiedSkillCounts = useMemo(() => {
    if (!supportsSkills || !skillSources.data) return null;
    const list = mergeProfileSkills({
      sources: skillSources.data,
      attachedPaths: p.skills ?? [],
      disabledNames: p.disabledSkills ?? [],
    });
    return {
      enabled: list.filter((item) => item.enabled).length,
      total: list.length,
    };
  }, [supportsSkills, skillSources.data, p.skills, p.disabledSkills]);
  const changeActionSettingsQuery = useChangeActionSettings(!creating);
  const globalChangeActions = useResolvedGlobalChangeActions(
    changeActionSettingsQuery.data ?? overviewQuery.data?.changeActionSettings,
  );
  const enabledGlobalChangeActions = useMemo(
    () => globalChangeActions.filter((item) => item.enabled),
    [globalChangeActions],
  );
  const starterActionTemplates = useMemo<ChangeActionTemplate[]>(
    () => [
      {
        label: t("changeActions.template.reviewDiff.label"),
        prompt: t("changeActions.template.reviewDiff.prompt"),
        mode: "send",
      },
      {
        label: t("changeActions.template.runTests.label"),
        prompt: t("changeActions.template.runTests.prompt"),
        mode: "send",
      },
      {
        label: t("changeActions.template.changelog.label"),
        prompt: t("changeActions.template.changelog.prompt"),
        mode: "fill",
      },
    ],
    [t],
  );
  const wtGroupsSummaryQuery = useWorkingCopies(
    worktreeOwnerId,
    !creating && wtOpen && !!agent.updatedAt,
    false,
    worktreeOwner,
  );
  const wtCheckoutsSummaryQuery = useQuery({
    queryKey: worktreeKey(worktreeOwnerId, worktreeOwner),
    queryFn: ({ client, signal }) =>
      clientApi<CopyCheckout[]>(
        client,
        worktreePath(worktreeOwnerId, worktreeOwner),
        undefined,
        "GET",
        signal,
      ),
    enabled: !creating && wtOpen && !!worktreeOwnerId && !!agent.updatedAt,
  });
  const collaborators = agents.filter(
    (target) =>
      target.id !== agent.id &&
      (!target.archived ||
        delegations.some(
          ({ deviceId, agentId }) => !deviceId && agentId === target.id,
        )),
  );
  const delegationSettingsQuery = useDelegationSettings(true);
  const delegationDefaults =
    delegationSettingsQuery.data ?? defaultDelegationSettings;
  const effectivePolicy = effectiveDelegationPolicy(p, delegationDefaults);
  const remoteTargetsQuery = useRemoteDelegationTargets({
    enabled: true,
  });
  const remoteTargets = remoteTargetsQuery.data ?? [];
  const remoteBindingsQuery = useQuery({
    queryKey: ["remote", "bindings", "probe"],
    queryFn: ({ client, signal }) =>
      clientApi<{ hubId: string }[]>(
        client,
        "/remote",
        { action: "status" },
        "POST",
        signal,
      ),
    enabled: true,
    staleTime: 30_000,
    retry: false,
  });
  const hasRemoteSpaces =
    (remoteBindingsQuery.data?.length ?? 0) > 0 ||
    remoteTargets.length > 0 ||
    p.allowRemoteDelegation === false ||
    delegations.some((rule) => !!rule.deviceId);
  const eligibleLocalAll = collaborators.filter(
    (target) => !target.archived && canAcceptDelegations(target.profile),
  );
  const onlineRemoteTargets = remoteTargets.filter(
    (target) => target.online && !target.draining,
  );
  const remoteSelectionTargets = useMemo(() => {
    const map = new Map<
      string,
      {
        deviceId: string;
        deviceName: string;
        agentId: string;
        name: string;
        description?: string;
        online: boolean;
      }
    >();
    for (const target of remoteTargets) {
      map.set(`${target.deviceId}:${target.agentId}`, {
        deviceId: target.deviceId,
        deviceName: target.deviceName,
        agentId: target.agentId,
        name: target.name,
        description: target.description,
        online: target.online && !target.draining,
      });
    }
    for (const rule of delegations) {
      if (!rule.deviceId) continue;
      const key = `${rule.deviceId}:${rule.agentId}`;
      if (!map.has(key)) {
        map.set(key, {
          deviceId: rule.deviceId,
          deviceName: rule.deviceId.slice(0, 8),
          agentId: rule.agentId,
          name: rule.agentId.slice(0, 8),
          online: false,
        });
      }
    }
    return [...map.values()].sort((a, b) => {
      if (a.deviceName !== b.deviceName)
        return a.deviceName.localeCompare(b.deviceName);
      return a.name.localeCompare(b.name);
    });
  }, [remoteTargets, delegations]);
  const savedScopeSource =
    !creating && savedProject && linkedProject?.id === savedProject.id
      ? savedProject
      : savedProfile.profile;
  const savedScope = JSON.stringify([
    savedScopeSource.primaryRootId,
    savedScopeSource.roots.map((r) => ({
      id: r.id,
      path: displayPath(r.path, homeDir),
    })),
  ]);
  const currentScope = JSON.stringify([
    activePrimaryRootId,
    activeRoots.map((r) => ({
      id: r.id,
      path: displayPath(r.path, homeDir),
    })),
  ]);
  const directoriesChanged = savedScope !== currentScope;
  const emptyScope = activeRoots.length === 0;
  const choosePrimary = !creating || activeRoots.length > 1;

  const nameInvalid = !creating && !draft.name.trim();
  const hasEmptyRoot = activeRoots.some((root) => !root.path.trim());

  const canAutoSave =
    !creating &&
    !archiveSave.isPending &&
    !nameInvalid &&
    (!!activeProject || (!emptyScope && !hasEmptyRoot));

  const canAutoSaveProject =
    !creating &&
    !!activeProject &&
    !savedProfile.archived &&
    !archiveSave.isPending &&
    !renameProject.isPending &&
    !deleteSharedProject.isPending &&
    !!activeProject.name.trim() &&
    !emptyScope &&
    !hasEmptyRoot;

  useEffect(() => {
    if (creating) return;
    if (!dirtyByUserRef.current) return;
    if (!canAutoSave) {
      autoSave.cancelPending();
      return;
    }
    const sig = profileContentSignature(draft, homeDir);
    autoSave.schedule(draft, sig, pendingModeRef.current);
  }, [
    creating,
    canAutoSave,
    draft,
    homeDir,
    autoSave.schedule,
    autoSave.cancelPending,
  ]);

  useEffect(() => {
    if (creating || !activeProject) return;
    if (!projectDirtyRef.current) return;
    if (!canAutoSaveProject) {
      projectAutoSave.cancelPending();
      return;
    }
    const sig = projectContentSignature(activeProject, formatProjectPath);
    projectAutoSave.schedule(activeProject, sig, projectPendingModeRef.current);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [
    creating,
    canAutoSaveProject,
    activeProject,
    homeDir,
    projectAutoSave.schedule,
    projectAutoSave.cancelPending,
  ]);

  // Scroll-spy for the single-column sheet anchor rail.
  useEffect(() => {
    if (creating) return;
    const scroller = rootRef.current?.closest(".profile-scroll");
    if (!scroller) return;
    const onScroll = () => {
      if (
        scroller.scrollHeight > scroller.clientHeight + 8 &&
        scroller.scrollTop + scroller.clientHeight >= scroller.scrollHeight - 24
      ) {
        setActiveSection(PROFILE_SECTION_KEYS[PROFILE_SECTION_KEYS.length - 1]);
        return;
      }
      const scrollerTop = scroller.getBoundingClientRect().top;
      let current: ProfileSectionKey = "role";
      for (const key of PROFILE_SECTION_KEYS) {
        const el = document.getElementById(`${scopeId}-sec-${key}`);
        if (!el) continue;
        if (el.getBoundingClientRect().top - scrollerTop <= 130) {
          current = key;
        }
      }
      setActiveSection(current);
    };
    onScroll();
    scroller.addEventListener("scroll", onScroll, { passive: true });
    return () => scroller.removeEventListener("scroll", onScroll);
  }, [creating, scopeId]);

  const scrollToSection = (key: ProfileSectionKey) => {
    setActiveSection(key);
    const el = document.getElementById(`${scopeId}-sec-${key}`);
    el?.scrollIntoView({
      behavior: prefersReducedMotion ? "auto" : "smooth",
      block: "start",
    });
  };

  const projectMutating =
    renameProject.isPending ||
    createSharedProject.isPending ||
    deleteSharedProject.isPending;
  const busy = creating
    ? pickDirectory.isPending || createSave.isPending
    : pickDirectory.isPending || archiveSave.isPending || projectMutating;
  const scopeEditDisabled =
    busy || (creating ? !!activeProject : savedProfile.archived);
  const noAvailableRuntime = !!providers.data && available.length === 0;
  const canCreate =
    !busy &&
    hasDraft &&
    !emptyScope &&
    !!draft.name.trim() &&
    !noAvailableRuntime &&
    !hasEmptyRoot;

  function flushOnEnter(event: KeyboardEvent<HTMLInputElement>) {
    if (!creating && event.key === "Enter") {
      event.preventDefault();
      autoSave.flush();
    }
  }

  function flushScopeOnEnter(event: KeyboardEvent<HTMLInputElement>) {
    if (!creating && event.key === "Enter") {
      event.preventDefault();
      if (activeProject) projectAutoSave.flush();
      else autoSave.flush();
    }
  }

  const handleSelectProject = (value: string) => {
    if (value === "__independent__") {
      const keep = activeProject
        ? snapshotProjectFields(activeProject)
        : undefined;
      projectAutoSave.cancelPending();
      projectDirtyRef.current = false;
      pendingProjectUndoRef.current = null;
      change({ projectId: "", ...(keep ?? {}) }, "immediate");
      if (!creating) toast.info(t("profile.detachedToIndependent"));
      return;
    }
    const target = projects.find((item) => item.id === value);
    if (!target) return;
    if (activeProject && projectDirtyRef.current && canAutoSaveProject) {
      projectAutoSave.flush();
    } else {
      projectAutoSave.cancelPending();
    }
    projectDirtyRef.current = false;
    pendingProjectUndoRef.current = null;
    change(
      {
        projectId: target.id,
        ...snapshotProjectFields(target),
      },
      "immediate",
    );
    if (!creating) toast.info(t("profile.linkedProject", { name: target.name }));
  };

  const openDirectoryLabel = t(
    desktop && desktopRuntime().platform === "darwin"
      ? "profile.openInFinder"
      : "profile.openDirectory",
  );
  const avatarPicker = (
    <Popover
      onOpenChange={(open) => {
        if (!open && !creating) void autoSave.flush();
      }}
    >
      <PopoverTrigger asChild>
        <Button
          type="button"
          variant="ghost"
          className="profile-avatar-trigger"
          aria-label={t("agents.editAvatar")}
          title={t("agents.editAvatar")}
        >
          <AgentAvatar agent={draft} />
          <span className="profile-avatar-edit-badge" aria-hidden="true">
            <Pencil className="size-2.5" />
          </span>
        </Button>
      </PopoverTrigger>
      <PopoverContent
        className="max-h-(--radix-popover-content-available-height) w-[min(340px,calc(100vw-32px))] overflow-y-auto p-4"
        align="start"
        aria-label={t("agents.editAvatar")}
        onFocusOutside={(event) => {
          if (event.target === document.body) event.preventDefault();
        }}
      >
        <AvatarPicker
          agent={draft}
          onChange={(avatar) =>
            updateDraft(
              (current) => ({ ...current, avatar }),
              avatar.kind === "image" ? "immediate" : "debounced",
            )
          }
        />
      </PopoverContent>
    </Popover>
  );
  const sourceField = copyMode && (
    <Field className="agent-create-source">
      <FieldLabel htmlFor={`${scopeId}-copy-source`}>
        {t("agents.copySource")}
      </FieldLabel>
      <SearchableSelect
        id={`${scopeId}-copy-source`}
        label={t("agents.copySource")}
        placeholder={t("agents.chooseCopySource")}
        searchLabel={t("agents.searchCopySource")}
        emptyLabel={t("agents.noCopySources")}
        value={copy?.sourceId}
        disabled={busy}
        defaultOpen={!hasDraft}
        options={agents.map((source) => ({
          id: source.id,
          label: source.name,
          icon: <AgentAvatar agent={source} size="sm" />,
        }))}
        onChange={(id) => {
          const source = agents.find((agent) => agent.id === id);
          if (!source) return;
          focusNameAfterSourceChange.current = true;
          createSave.reset();
          setCopy(copyFrom(source));
        }}
        onCloseAutoFocus={(event) => {
          if (!focusNameAfterSourceChange.current) return;
          focusNameAfterSourceChange.current = false;
          event.preventDefault();
          nameInput.current?.focus({ preventScroll: true });
          nameInput.current?.select();
        }}
      />
    </Field>
  );
  const instructionsId = `${scopeId}-instructions`;
  const permissionToggleValue = p.permission || "inherit";
  const currentRuntimeLabel = installed
    ? connectionName(installed, providers.data ?? [], t)
    : p.provider;
  const currentSelectionSummary = [
    currentRuntimeLabel,
    p.model || (p.provider || installed ? t("profile.defaultModel") : ""),
    p.effort
      ? t(`models.effort.${p.effort}`, { defaultValue: p.effort })
      : "",
    speedDisplayLabel(t, selectionSpeed(p)),
  ]
    .filter(Boolean)
    .join(" · ");
  const permissionHintText =
    permissionToggleValue === "inherit"
      ? t("profile.permissionPolicy.inheritHint", {
          mode: t(
            globalPermissionMode === "yolo"
              ? "profile.permissionPolicy.full_access"
              : "profile.permissionPolicy.auto",
          ),
        })
      : t(`profile.permissionPolicy.${permissionToggleValue}Hint`);
  const editError =
    archiveSave.error ?? autoSave.error ?? projectAutoSave.error;
  const isSaving =
    autoSave.saving ||
    projectAutoSave.saving ||
    archiveSave.isPending ||
    projectMutating;
  const activeSetupCount = countActiveSetupCommands(activeWorktreeSetup);
  const wtLoadedCounts =
    wtGroupsSummaryQuery.data !== undefined &&
    wtCheckoutsSummaryQuery.data !== undefined;
  const enabledScopedActions = activeChangeActions.filter(
    (item) => item.enabled,
  );
  const enabledToolsCount = p.mcpServers?.length ?? 0;
  const instructionChars = Array.from(p.instructions).length;
  const anchorItems: Array<{
    key: ProfileSectionKey;
    label: string;
    count: string;
  }> = [
    {
      key: "role",
      label: t("profile.sectionRole"),
      count: t(`profile.permShort.${permissionToggleValue}`, {
        defaultValue: t("profile.permShort.inherit"),
      }),
    },
    {
      key: "scope",
      label: t("profile.scope"),
      count: String(activeRoots.length),
    },
    {
      key: "actions",
      label: t("changeActions.title"),
      count: String(activeChangeActions.length),
    },
    {
      key: "skills",
      label: t("profile.skills"),
      count: !supportsSkills
        ? "—"
        : unifiedSkillCounts
          ? `${unifiedSkillCounts.enabled}/${unifiedSkillCounts.total}`
          : "…",
    },
    {
      key: "mcp",
      label: t("profile.toolsAndMcp"),
      count: String(enabledToolsCount),
    },
    {
      key: "delegation",
      label: t("profile.delegations"),
      count:
        effectivePolicy === "selected"
          ? t("profile.delegShort.selected", { count: delegations.length })
          : t(`profile.delegShort.${effectivePolicy}`),
    },
  ];

  const handleToggleArchive = () => {
    autoSave.cancelPending();
    projectAutoSave.cancelPending();
    archiveSave.mutate({
      ...draft,
      archived: !savedProfile.archived,
    });
  };

  const openSaveSharedPopover = () => {
    const primary = activeRoots.find((r) => r.id === activePrimaryRootId);
    const suggested =
      primary && primary.path !== homeDir && primary.path !== "~"
        ? directoryName(primary.path)
        : "";
    setNewProjectName(suggested);
    createSharedProject.reset();
    setSaveSharedOpen(true);
  };

  const openProjectMenuPopover = (open: boolean) => {
    setProjectMenuOpen(open);
    if (open && activeProject) {
      setRenameDraft(activeProject.name);
      setConfirmDeleteProject(false);
      renameProject.reset();
      deleteSharedProject.reset();
    }
  };

  const submitInlinePath = () => {
    const trimmed = inlinePathValue.trim();
    if (!trimmed) return;
    addDirectories([trimmed]);
    setInlinePathValue("");
    setInlinePathOpen(false);
  };

  const collaboratorRows = (
    <div className="flex flex-col gap-2.5">
      {collaborators.length > 0 && (
        <div className="profile-sub-list">
          {collaborators.map((target) => {
            const rule = delegations.find(
              (d) => !d.deviceId && d.agentId === target.id,
            );
            const accepting = canAcceptDelegations(target.profile);
            return (
              <div
                key={target.id}
                className="profile-delegation profile-collab-row"
              >
                <Checkbox
                  id={`${scopeId}-sheet-delegate-${target.id}`}
                  checked={!!rule}
                  disabled={busy}
                  onCheckedChange={(checked) =>
                    change(
                      {
                        delegationPolicy: "selected",
                        delegations: checked
                          ? [
                              ...delegations,
                              { agentId: target.id, confirm: false },
                            ]
                          : delegations.filter(
                              (d) => !!d.deviceId || d.agentId !== target.id,
                            ),
                      },
                      "immediate",
                    )
                  }
                />
                <label
                  htmlFor={`${scopeId}-sheet-delegate-${target.id}`}
                  className="profile-collab-label"
                >
                  <AgentAvatar agent={target} size="xs" />
                  <span className="truncate font-medium" title={target.name}>
                    {target.name}
                    {target.archived && ` (${t("common.archived")})`}
                  </span>
                  {!accepting && (
                    <Badge
                      variant="outline"
                      className="h-[18px] shrink-0 px-1.5 text-[10px]"
                    >
                      {t("profile.delegationNotAccepting")}
                    </Badge>
                  )}
                </label>
                {target.profile.description && (
                  <span
                    className="hidden min-w-0 max-w-52 truncate text-[12px] text-muted-foreground sm:inline"
                    title={target.profile.description}
                  >
                    {target.profile.description}
                  </span>
                )}
                {rule && (
                  <label className="profile-confirm">
                    {t("profile.confirm")}
                    <Switch
                      size="sm"
                      disabled={busy || target.archived}
                      checked={rule.confirm}
                      onCheckedChange={(confirm) =>
                        change(
                          {
                            delegationPolicy: "selected",
                            delegations: delegations.map((d) =>
                              !d.deviceId && d.agentId === target.id
                                ? { ...d, confirm }
                                : d,
                            ),
                          },
                          "immediate",
                        )
                      }
                    />
                  </label>
                )}
              </div>
            );
          })}
        </div>
      )}
      {remoteSelectionTargets.length > 0 && (
        <div className="flex flex-col gap-1.5">
          <span className="text-[12px] font-medium text-muted-foreground">
            {t("profile.delegationRemoteGroup")}
          </span>
          <div className="profile-sub-list">
            {remoteSelectionTargets.map((target) => {
              const rule = delegations.find(
                (d) =>
                  d.deviceId === target.deviceId &&
                  d.agentId === target.agentId,
              );
              const key = `${target.deviceId}:${target.agentId}`;
              return (
                <div key={key} className="profile-delegation profile-collab-row">
                  <Checkbox
                    id={`${scopeId}-sheet-delegate-remote-${key}`}
                    checked={!!rule}
                    disabled={busy}
                    onCheckedChange={(checked) =>
                      change(
                        {
                          delegationPolicy: "selected",
                          delegations: checked
                            ? [
                                ...delegations,
                                {
                                  deviceId: target.deviceId,
                                  agentId: target.agentId,
                                  confirm: false,
                                },
                              ]
                            : delegations.filter(
                                (d) =>
                                  d.deviceId !== target.deviceId ||
                                  d.agentId !== target.agentId,
                              ),
                        },
                        "immediate",
                      )
                    }
                  />
                  <label
                    htmlFor={`${scopeId}-sheet-delegate-remote-${key}`}
                    className="profile-collab-label"
                  >
                    <Monitor
                      className="size-3.5 shrink-0 text-muted-foreground"
                      aria-hidden="true"
                    />
                    <span className="truncate font-medium" title={target.name}>
                      {target.name}
                    </span>
                    <Badge
                      variant="outline"
                      className="h-[18px] shrink-0 px-1.5 text-[10px]"
                    >
                      {target.deviceName}
                    </Badge>
                    {!target.online && (
                      <span className="text-[11px] text-muted-foreground">
                        {t("profile.delegationRemoteOffline")}
                      </span>
                    )}
                  </label>
                  {target.description && (
                    <span
                      className="hidden min-w-0 max-w-44 truncate text-[12px] text-muted-foreground sm:inline"
                      title={target.description}
                    >
                      {target.description}
                    </span>
                  )}
                  {rule && (
                    <label className="profile-confirm">
                      {t("profile.confirm")}
                      <Switch
                        size="sm"
                        disabled={busy}
                        checked={rule.confirm}
                        onCheckedChange={(confirm) =>
                          change(
                            {
                              delegationPolicy: "selected",
                              delegations: delegations.map((d) =>
                                d.deviceId === target.deviceId &&
                                d.agentId === target.agentId
                                  ? { ...d, confirm }
                                  : d,
                              ),
                            },
                            "immediate",
                          )
                        }
                      />
                    </label>
                  )}
                </div>
              );
            })}
          </div>
        </div>
      )}
    </div>
  );

  const roleSection = (
    <section
      id={`${scopeId}-sec-role`}
      className="profile-section"
      aria-labelledby={`${scopeId}-sec-role-heading`}
    >
      <div className="profile-section-head">
        <div className="profile-section-title-group">
          <h3
            id={`${scopeId}-sec-role-heading`}
            className="profile-section-title"
          >
            {t("profile.sectionRole")}
          </h3>
          {!creating && (
            <span className="profile-section-sub">
              {t("profile.onlyThisAgent")}
            </span>
          )}
        </div>
      </div>
      <div className="profile-panel panel-surface">
        <div className="profile-panel-block">
          <div className="flex flex-col gap-2">
            <div className="flex items-center justify-between gap-2">
              <label htmlFor={instructionsId} className="profile-row-label">
                {t("profile.instructions")}
              </label>
              <Button
                type="button"
                variant="ghost"
                size="xs"
                className="text-muted-foreground"
                onClick={() => setInstructionsExpanded((prev) => !prev)}
              >
                {t(
                  instructionsExpanded
                    ? "profile.collapseEditor"
                    : "profile.expandEditor",
                )}
              </Button>
            </div>
            <Textarea
              id={instructionsId}
              form={creating ? formId : undefined}
              rows={instructionsExpanded ? 11 : creating ? 4 : 5}
              className={cn(
                "profile-instructions-area",
                instructionsExpanded && "is-expanded",
              )}
              placeholder={t("profile.instructionsPlaceholder")}
              value={p.instructions}
              onChange={(e) =>
                change({ instructions: e.target.value }, "debounced")
              }
              onBlur={creating ? undefined : () => autoSave.flush()}
            />
            <div className="flex items-center justify-between text-[12px] text-muted-foreground">
              <span>{t("profile.instructionsInjected")}</span>
              <span className="tabular-nums">
                {t("profile.charCount", { count: instructionChars })}
              </span>
            </div>
          </div>
        </div>
        {(!host.peer || host.node?.features.includes("background_topic_model_v1")) && (
          <ModelTargetRow
            purpose="backgroundTopic"
            mainProvider={p.provider}
            providers={providers.data ?? []}
            cwd={cwd}
            value={p.backgroundTopicModel}
            onChange={(backgroundTopicModel) => change({ backgroundTopicModel })}
          />
        )}
        {(!host.peer || host.node?.features.includes("subagent_model_v1")) && (
          <ModelTargetRow
            purpose="subagent"
            mainProvider={p.provider}
            providers={providers.data ?? []}
            cwd={cwd}
            value={p.subagentModel}
            onChange={(subagentModel) => change({ subagentModel })}
          />
        )}
        <div className="profile-panel-row is-responsive">
          <div className="profile-row-copy">
            <span className="profile-row-label">{t("profile.permission")}</span>
            <span className="profile-note">{permissionHintText}</span>
          </div>
          <ToggleGroup
            type="single"
            variant="segmented"
            size="sm"
            className="flex-wrap"
            value={permissionToggleValue}
            aria-label={t("profile.permission")}
            disabled={busy}
            onValueChange={(value) => {
              const policy = AGENT_PERMISSION_POLICIES.find(
                (item) => (item || "inherit") === value,
              );
              if (policy !== undefined)
                change({ permission: policy }, "immediate");
            }}
          >
            {AGENT_PERMISSION_POLICIES.map((policy) => {
              const value = policy || "inherit";
              return (
                <ToggleGroupItem key={value} value={value}>
                  {t(`profile.permissionPolicy.${value}`)}
                </ToggleGroupItem>
              );
            })}
          </ToggleGroup>
        </div>
      </div>
      <AgentMemoryCard
        agentId={agent.id}
        agentName={agent.name}
        creating={creating}
        disabled={busy}
        readOnly={agent.archived}
        desktop={desktop}
        memoryEnabled={p.memoryEnabled !== false}
        memoryIsolateExternal={p.memoryIsolateExternal !== false}
        disableNativeMemory={!!p.disableNativeMemory}
        onChange={(patch) => change(patch, "immediate")}
        onOpenAutomation={onOpenAutomation}
        onOpenSession={onOpenSession}
        className={creating ? "mt-2" : "mt-3"}
      />
    </section>
  );

  const skillsSection = (
    <ProfileSkillsPanel
      sectionId={`${scopeId}-sec-skills`}
      attachedPaths={p.skills ?? []}
      disabledNames={p.disabledSkills ?? []}
      sources={skillSources}
      supported={supportsSkills}
      skillContext={installed?.capabilities.skillContext}
      homeDir={homeDir}
      disabled={busy}
      onAttachedChange={(skills) => change({ skills }, "immediate")}
      onDisabledChange={(disabledSkills) =>
        change({ disabledSkills }, "immediate")
      }
    />
  );

  const mcpSection = (
    <ProfileMcpServers
      variant="sheet"
      sectionId={`${scopeId}-sec-mcp`}
      selectedIds={p.mcpServers ?? []}
      provider={installed}
      disabled={busy}
      onChange={(mcpServers) =>
        change(
          { mcpServers: mcpServers.length ? mcpServers : undefined },
          "immediate",
        )
      }
    />
  );

  const delegationSection = (
    <section
      id={`${scopeId}-sec-delegation`}
      className="profile-section"
      aria-labelledby={`${scopeId}-sec-delegation-heading`}
    >
      <div className="profile-section-head">
        <div className="profile-section-title-group">
          <h3
            id={`${scopeId}-sec-delegation-heading`}
            className="profile-section-title"
          >
            {t("profile.delegations")}
          </h3>
        </div>
      </div>
      <div className="profile-panel panel-surface">
        <div className="profile-panel-row is-responsive">
          <div className="profile-row-copy">
            <span className="profile-row-label">
              {t("profile.delegationPolicy")}
            </span>
            <span className="profile-note">
              {t(`profile.delegationPolicy.${effectivePolicy}Hint`)}
              {effectivePolicy === "all" &&
                !p.delegationPolicy &&
                delegationDefaults.defaultPolicy === "all" && (
                  <> {t("profile.delegationPolicy.allGlobalNote")}</>
                )}
            </span>
          </div>
          <ToggleGroup
            type="single"
            variant="segmented"
            size="sm"
            className="flex-wrap"
            value={effectivePolicy}
            aria-label={t("profile.delegationPolicy")}
            disabled={busy}
            onValueChange={(value) => {
              if (value !== "none" && value !== "all" && value !== "selected")
                return;
              change(
                { delegationPolicy: value as DelegationPolicy },
                "immediate",
              );
            }}
          >
            <ToggleGroupItem value="none">
              {t("profile.delegationPolicy.none")}
            </ToggleGroupItem>
            <ToggleGroupItem value="all">
              {t("profile.delegationPolicy.all")}
            </ToggleGroupItem>
            <ToggleGroupItem value="selected">
              {t("profile.delegationPolicy.selected")}
            </ToggleGroupItem>
          </ToggleGroup>
        </div>

        {effectivePolicy === "all" && (
          <div className="profile-panel-block">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="profile-note">
                {eligibleLocalAll.length === 0 &&
                (!allowsRemoteDelegation(p) ||
                  onlineRemoteTargets.length === 0)
                  ? t("profile.delegationAllEmpty")
                  : t("profile.delegationAllCount", {
                      local: eligibleLocalAll.length,
                      remotePart:
                        allowsRemoteDelegation(p) &&
                        onlineRemoteTargets.length > 0
                          ? t("profile.delegationAllRemotePart", {
                              remote: onlineRemoteTargets.length,
                            })
                          : "",
                    })}
              </span>
              {hasRemoteSpaces && (
                <label
                  htmlFor={`${scopeId}-sheet-allow-remote`}
                  className="inline-flex cursor-pointer items-center gap-2 text-xs text-foreground"
                  title={t("profile.delegationAllowRemoteHint")}
                >
                  <span>{t("profile.delegRemoteInline")}</span>
                  <Switch
                    id={`${scopeId}-sheet-allow-remote`}
                    size="sm"
                    disabled={busy}
                    checked={allowsRemoteDelegation(p)}
                    onCheckedChange={(allowRemoteDelegation) =>
                      change({ allowRemoteDelegation }, "immediate")
                    }
                  />
                </label>
              )}
            </div>
            {(eligibleLocalAll.length > 0 ||
              (allowsRemoteDelegation(p) &&
                onlineRemoteTargets.length > 0)) && (
              <div className="mt-2 flex flex-wrap items-center gap-1.5">
                {eligibleLocalAll.map((target) => (
                  <span
                    key={target.id}
                    className="profile-agent-pill"
                    title={target.profile.description || target.name}
                  >
                    <AgentAvatar agent={target} size="xs" />
                    <span className="max-w-36 truncate">{target.name}</span>
                  </span>
                ))}
                {allowsRemoteDelegation(p) &&
                  onlineRemoteTargets.map((target) => (
                    <span
                      key={`${target.deviceId}:${target.agentId}`}
                      className="profile-agent-pill"
                      title={
                        [target.deviceName, target.description]
                          .filter(Boolean)
                          .join(" · ") || target.name
                      }
                    >
                      <Monitor
                        className="size-3 shrink-0 text-muted-foreground"
                        aria-hidden="true"
                      />
                      <span className="max-w-24 truncate text-muted-foreground">
                        {target.deviceName}
                      </span>
                      <span
                        aria-hidden="true"
                        className="text-muted-foreground"
                      >
                        ·
                      </span>
                      <span className="max-w-36 truncate">{target.name}</span>
                    </span>
                  ))}
              </div>
            )}
          </div>
        )}

        {effectivePolicy === "selected" && (
          <div className="profile-panel-block">
            {collaborators.length === 0 &&
            remoteSelectionTargets.length === 0 ? (
              <p className="profile-note">{t("profile.delegationsHint")}</p>
            ) : (
              collaboratorRows
            )}
          </div>
        )}

        {effectivePolicy !== "none" && (
          <div className="profile-panel-row is-responsive">
            <div className="profile-row-copy">
              <span className="profile-row-label">
                {t("profile.delegationWaitMode")}
              </span>
              <span className="profile-note">
                {!p.delegationWaitMode
                  ? t("profile.delegationWaitMode.inheritHint", {
                      mode: t(
                        `profile.delegationWaitMode.${effectiveGlobalDelegationWaitMode(delegationDefaults)}`,
                      ),
                    })
                  : t(
                      `profile.delegationWaitMode.${p.delegationWaitMode}Hint`,
                    )}
              </span>
            </div>
            <ToggleGroup
              type="single"
              variant="segmented"
              size="sm"
              aria-label={t("profile.delegationWaitMode")}
              value={p.delegationWaitMode || "inherit"}
              disabled={busy}
              onValueChange={(value) => {
                if (value === "inherit") {
                  change({ delegationWaitMode: "" }, "immediate");
                } else if (value === "async" || value === "auto") {
                  change({ delegationWaitMode: value }, "immediate");
                }
              }}
            >
              <ToggleGroupItem value="inherit">
                {t("profile.delegationWaitMode.inherit")}
              </ToggleGroupItem>
              <ToggleGroupItem value="async">
                {t("profile.delegationWaitMode.async")}
              </ToggleGroupItem>
              <ToggleGroupItem value="auto">
                {t("profile.delegationWaitMode.auto")}
              </ToggleGroupItem>
            </ToggleGroup>
          </div>
        )}

        {effectivePolicy !== "none" && (
          <div className="profile-panel-row">
            <div className="profile-row-copy">
              <span className="profile-row-label">
                {t("profile.delegationNested")}
              </span>
              <span className="profile-note">
                {t("profile.delegationNestedHint")}
              </span>
            </div>
            <ToggleGroup
              type="single"
              variant="segmented"
              size="sm"
              aria-label={t("profile.delegationNested")}
              value={String(
                effectiveMaxDelegationDepth(p, delegationDefaults),
              )}
              disabled={busy}
              onValueChange={(v) => {
                if (v)
                  change({ maxDelegationDepth: Number(v) }, "immediate");
              }}
            >
              {[1, 2, 3].map((depth) => (
                <ToggleGroupItem key={depth} value={String(depth)}>
                  {depth}
                </ToggleGroupItem>
              ))}
            </ToggleGroup>
          </div>
        )}

        <div className="profile-panel-row">
          <div className="profile-row-copy">
            <label
              htmlFor={`${scopeId}-accept-delegations`}
              className="profile-row-label cursor-pointer"
            >
              {t("profile.delegationAccept")}
            </label>
            <span className="profile-note">
              {t("profile.delegationAcceptHint")}
            </span>
          </div>
          <Switch
            id={`${scopeId}-accept-delegations`}
            size="sm"
            disabled={busy}
            checked={canAcceptDelegations(p)}
            onCheckedChange={(acceptDelegations) =>
              change({ acceptDelegations }, "immediate")
            }
          />
        </div>
      </div>
    </section>
  );

  return (
    <div
      ref={rootRef}
      className={
        creating ? "agent-create-form" : "profile-form profile-sheet-root"
      }
    >
      {creating && (
        /* Inline Scope editors own their own form submissions. */
        <form
          id={formId}
          hidden
          onSubmit={(event) => {
            event.preventDefault();
            if (canCreate) createSave.mutate(draft);
          }}
        />
      )}
      {creation ? (
        <>
          <DialogHeader className="agent-create-header">
            <DialogTitle>
              {t(copyMode ? "agents.duplicate" : "agents.create")}
            </DialogTitle>
            <DialogDescription className="sr-only">
              {t("agents.description")}
            </DialogDescription>
            <ToggleGroup
              type="single"
              variant="segmented"
              aria-label={t("agents.creationMode")}
              value={createMode}
              disabled={busy}
              onValueChange={(value) => {
                if (value !== "new" && value !== "copy") return;
                createSave.reset();
                setCreateMode(value);
                creationBody.current?.scrollTo(0, 0);
              }}
            >
              <ToggleGroupItem value="new">{t("agents.new")}</ToggleGroupItem>
              <ToggleGroupItem value="copy" disabled={!agents.length}>
                {t("agents.fromExisting")}
              </ToggleGroupItem>
            </ToggleGroup>
          </DialogHeader>
          <div className="agent-create-body" ref={creationBody}>
            {sourceField}
            {hasDraft && (
              <>
                {/* Compact Identity Strip — aligned with Profile Tab */}
                <header className="profile-identity-strip">
                  {avatarPicker}
                  <div className="profile-identity-fields">
                    <div className="profile-identity-top">
                      <label htmlFor={`${scopeId}-name`} className="sr-only">
                        {t("profile.name")}
                      </label>
                      <input
                        id={`${scopeId}-name`}
                        ref={nameInput}
                        form={formId}
                        type="text"
                        autoFocus={!focusNameAfterSourceChange.current}
                        className="profile-name-inline"
                        placeholder={t("profile.namePlaceholder")}
                        value={draft.name}
                        aria-invalid={nameInvalid || undefined}
                        aria-describedby={
                          nameInvalid ? `${scopeId}-name-error` : undefined
                        }
                        required
                        maxLength={100}
                        onFocus={(event) => {
                          if (selectCopyName.current) {
                            selectCopyName.current = false;
                            event.currentTarget.select();
                          }
                        }}
                        onChange={(e) => {
                          const name = e.target.value;
                          updateDraft(
                            (current) => ({ ...current, name }),
                            "debounced",
                          );
                        }}
                      />
                    </div>
                    {nameInvalid && (
                      <FieldError
                        id={`${scopeId}-name-error`}
                        className="text-xs"
                      >
                        {t("profile.nameRequired")}
                      </FieldError>
                    )}
                    <label
                      htmlFor={`${scopeId}-description`}
                      className="sr-only"
                    >
                      {t("profile.description")}
                    </label>
                    <input
                      id={`${scopeId}-description`}
                      form={formId}
                      type="text"
                      className="profile-desc-inline"
                      placeholder={t("profile.descriptionPlaceholder")}
                      maxLength={240}
                      value={p.description ?? ""}
                      onChange={(e) =>
                        change({ description: e.target.value }, "debounced")
                      }
                    />
                    {currentSelectionSummary && (
                      <div className="profile-identity-meta">
                        <span
                          className="profile-runtime-chip"
                          title={t("profile.modelSwitchInComposer")}
                        >
                          {installed && <RuntimeIcon provider={installed} />}
                          <span className="truncate">
                            {currentSelectionSummary}
                          </span>
                        </span>
                        <span className="profile-runtime-hint">
                          {t("profile.modelSwitchInComposer")}
                        </span>
                      </div>
                    )}
                  </div>
                </header>

                {providers.error && (
                  <ErrorNotice
                    error={providers.error}
                    retry={() => void providers.refetch()}
                  />
                )}
                {noAvailableRuntime && (
                  <p className="profile-note">{t("channels.enableRuntime")}</p>
                )}

                {/* 1. Role, Permission & Memory — shared with Profile Tab */}
                {roleSection}

                {/* 2. Work Scope & Project — aligned with Profile Tab */}
                <section
                  id={`${scopeId}-sec-scope`}
                  className="profile-section"
                  aria-labelledby={`${scopeId}-scope`}
                >
                  <div className="profile-section-head">
                    <div className="profile-section-title-group">
                      <h3
                        id={`${scopeId}-scope`}
                        className="profile-section-title"
                      >
                        {t("profile.scope")}
                      </h3>
                      {activeProject && (
                        <span className="profile-shared-badge">
                          <span
                            className="profile-shared-dot"
                            aria-hidden="true"
                          />
                          <span>
                            {t("profile.sharedSingleHint", {
                              name: activeProject.name,
                            })}
                          </span>
                        </span>
                      )}
                    </div>
                  </div>
                  <div className="profile-panel panel-surface">
                    {!copyMode && creation.deviceSelector && (
                      <div className="profile-panel-row is-responsive">
                        {creation.deviceSelector}
                      </div>
                    )}
                    {(projects.length > 0 || !!activeProject) && (
                      <div className="profile-project-band">
                        <div className="profile-project-band-left">
                          <span className="text-xs font-medium text-muted-foreground">
                            {t("profile.projectOwnerLabel")}
                          </span>
                          <Select
                            value={activeProject?.id ?? "__independent__"}
                            disabled={busy}
                            onValueChange={handleSelectProject}
                          >
                            <SelectTrigger
                              id={`${scopeId}-project`}
                              aria-label={t("profile.project")}
                              className="profile-project-select"
                            >
                              <SelectValue />
                            </SelectTrigger>
                            <SelectContent>
                              <SelectGroup>
                                <SelectItem value="__independent__">
                                  {t("profile.projectOptionIndependent")}
                                </SelectItem>
                                {projects.map((project) => (
                                  <SelectItem
                                    key={project.id}
                                    value={project.id}
                                  >
                                    {t("profile.projectOptionShared", {
                                      name: project.name,
                                    })}
                                  </SelectItem>
                                ))}
                              </SelectGroup>
                            </SelectContent>
                          </Select>
                        </div>
                      </div>
                    )}

                    <div className="profile-panel-block">
                      {!emptyScope ? (
                        <RadioGroup
                          aria-labelledby={`${scopeId}-scope`}
                          aria-describedby={`${scopeId}-scope-hint`}
                          name={`${scopeId}-primary-root`}
                          value={activePrimaryRootId}
                          disabled={scopeEditDisabled}
                          className="profile-dir-list"
                          onValueChange={(primaryRootId) =>
                            updateScopeFields(
                              { primaryRootId },
                              "immediate",
                              true,
                            )
                          }
                        >
                          {activeRoots.map((root) => {
                            const isPrimary = root.id === activePrimaryRootId;
                            const rootInvalid = !root.path.trim();
                            const canRemove =
                              !scopeEditDisabled && activeRoots.length > 1;
                            return (
                              <div key={root.id} className="grid gap-1">
                                <div
                                  className={cn(
                                    "profile-dir-row",
                                    rootInvalid && "is-invalid",
                                  )}
                                >
                                  <RadioGroupItem
                                    aria-label={t("profile.defaultDirectory", {
                                      path: displayPath(root.path, homeDir),
                                    })}
                                    value={root.id}
                                    disabled={scopeEditDisabled}
                                  />
                                  <Folder
                                    className="size-3.5 shrink-0 text-muted-foreground"
                                    aria-hidden="true"
                                  />
                                  <input
                                    id={`${scopeId}-root-${root.id}`}
                                    form={formId}
                                    type="text"
                                    className="profile-dir-input font-mono"
                                    aria-label={t("profile.scopeDirectory")}
                                    aria-invalid={rootInvalid || undefined}
                                    aria-describedby={
                                      rootInvalid
                                        ? `${scopeId}-root-${root.id}-error`
                                        : undefined
                                    }
                                    placeholder="~/path/to/workspace"
                                    title={root.path}
                                    value={root.path}
                                    required
                                    pattern=".*\S.*"
                                    disabled={scopeEditDisabled}
                                    onChange={(event) =>
                                      setDirectory(root.id, event.target.value)
                                    }
                                  />
                                  {isPrimary && (
                                    <span className="profile-default-tag">
                                      {t("profile.defaultBadge")}
                                    </span>
                                  )}
                                  <div className="profile-dir-actions">
                                    {canPickDirectory && !scopeEditDisabled && (
                                      <Button
                                        type="button"
                                        variant="ghost"
                                        size="icon-xs"
                                        aria-label={t("profile.chooseDirectory")}
                                        title={t("profile.chooseDirectory")}
                                        disabled={busy}
                                        onClick={() =>
                                          requestPickDirectory(root.id)
                                        }
                                      >
                                        <FolderOpen className="size-3.5" />
                                      </Button>
                                    )}
                                    {canRemove && (
                                      <Button
                                        type="button"
                                        variant="ghost"
                                        size="icon-xs"
                                        className="text-muted-foreground hover:text-destructive"
                                        aria-label={t("profile.removeDirectory")}
                                        title={t("profile.removeDirectory")}
                                        onClick={() => {
                                          const roots = activeRoots.filter(
                                            (r) => r.id !== root.id,
                                          );
                                          updateScopeFields(
                                            {
                                              roots,
                                              primaryRootId:
                                                activePrimaryRootId === root.id
                                                  ? (roots[0]?.id ?? "")
                                                  : activePrimaryRootId,
                                            },
                                            "immediate",
                                            true,
                                          );
                                        }}
                                      >
                                        <Trash2 className="size-3.5" />
                                      </Button>
                                    )}
                                  </div>
                                </div>
                                {rootInvalid && (
                                  <FieldError
                                    id={`${scopeId}-root-${root.id}-error`}
                                    className="text-xs"
                                  >
                                    {t("profile.directoryRequired")}
                                  </FieldError>
                                )}
                              </div>
                            );
                          })}
                        </RadioGroup>
                      ) : null}

                      {inlinePathOpen && !scopeEditDisabled && (
                        <form
                          className="mt-2 flex items-center gap-1.5"
                          onSubmit={(event) => {
                            event.preventDefault();
                            submitInlinePath();
                          }}
                        >
                          <Input
                            ref={inlinePathInputRef}
                            autoFocus
                            aria-label={t("profile.enterDirectoryPath")}
                            className="h-8 flex-1 font-mono text-xs"
                            placeholder="~/path/to/workspace"
                            value={inlinePathValue}
                            disabled={scopeEditDisabled}
                            onChange={(event) =>
                              setInlinePathValue(event.target.value)
                            }
                            onKeyDown={(event) => {
                              if (event.key === "Escape") {
                                event.preventDefault();
                                setInlinePathOpen(false);
                              }
                            }}
                          />
                          <Button
                            type="submit"
                            size="sm"
                            disabled={
                              scopeEditDisabled || !inlinePathValue.trim()
                            }
                          >
                            {t("profile.addPathAction")}
                          </Button>
                          <Button
                            type="button"
                            variant="ghost"
                            size="sm"
                            onClick={() => {
                              setInlinePathValue("");
                              setInlinePathOpen(false);
                            }}
                          >
                            {t("common.cancel")}
                          </Button>
                        </form>
                      )}

                      {!scopeEditDisabled && (
                        <div
                          className={cn(
                            "profile-dir-footer",
                            !emptyScope && "mt-2.5",
                          )}
                        >
                          <p
                            id={`${scopeId}-scope-hint`}
                            className="profile-note"
                          >
                            {t(
                              emptyScope
                                ? "profile.emptyScopeHint"
                                : "profile.scopeHint",
                            )}
                          </p>
                          <div className="flex flex-wrap items-center gap-1.5">
                            {canPickDirectory && (
                              <Button
                                type="button"
                                variant={emptyScope ? "default" : "outline"}
                                size="sm"
                                disabled={scopeEditDisabled}
                                onClick={() => requestPickDirectory(undefined)}
                              >
                                <FolderPlus data-icon="inline-start" />
                                {t(
                                  emptyScope
                                    ? "profile.chooseDirectory"
                                    : "profile.addDirectory",
                                )}
                              </Button>
                            )}
                            <Button
                              type="button"
                              variant={
                                !canPickDirectory && emptyScope
                                  ? "default"
                                  : "ghost"
                              }
                              size="sm"
                              disabled={scopeEditDisabled}
                              onClick={() => {
                                setInlinePathOpen(true);
                                requestAnimationFrame(() =>
                                  inlinePathInputRef.current?.focus(),
                                );
                              }}
                            >
                              {!canPickDirectory && (
                                <FolderPlus data-icon="inline-start" />
                              )}
                              {t(
                                canPickDirectory
                                  ? "profile.enterDirectoryPath"
                                  : "profile.addDirectory",
                              )}
                            </Button>
                          </div>
                        </div>
                      )}
                    </div>
                  </div>
                </section>

                {/* 3. Delegations — core top-level section shared with Profile Tab */}
                {delegationSection}

                {/* 4. More Options: Skills & Tools/MCP — shared with Profile Tab */}
                <CreateAgentOptions
                  open={moreOptions}
                  onOpenChange={setMoreOptions}
                  summary={`${t("profile.skills")} · ${t("profile.toolsAndMcp")}`}
                >
                  {skillsSection}
                  {mcpSection}
                </CreateAgentOptions>
              </>
            )}
          </div>
        </>
      ) : (
        <>
          <h2 className="sr-only">{t("profile.title")}</h2>

          {/* Narrow split-pane horizontal section jump strip */}
          <nav
            className="profile-anchor-mobile"
            aria-label={t("profile.navLabel")}
          >
            {anchorItems.map((item) => (
              <button
                key={item.key}
                type="button"
                className={cn(
                  "profile-anchor-pill",
                  activeSection === item.key && "is-active",
                )}
                onClick={() => scrollToSection(item.key)}
              >
                {item.label}
              </button>
            ))}
          </nav>

          <div className="profile-sheet-layout">
            <div className="profile-sheet-col">
              {/* Compact Inline Identity Strip */}
              <header className="profile-identity-strip">
                {avatarPicker}
                <div className="profile-identity-fields">
                  <div className="profile-identity-top">
                    <label htmlFor={`${scopeId}-name`} className="sr-only">
                      {t("profile.name")}
                    </label>
                    <input
                      id={`${scopeId}-name`}
                      ref={nameInput}
                      type="text"
                      className="profile-name-inline"
                      placeholder={t("profile.namePlaceholder")}
                      value={draft.name}
                      aria-invalid={nameInvalid || undefined}
                      aria-describedby={
                        nameInvalid ? `${scopeId}-name-error` : undefined
                      }
                      maxLength={100}
                      onChange={(e) => {
                        const name = e.target.value;
                        updateDraft((current) => ({ ...current, name }), "debounced");
                      }}
                      onBlur={() => autoSave.flush()}
                      onKeyDown={flushOnEnter}
                    />
                    {activeProject && (
                      <span className="profile-shared-badge">
                        <span className="profile-shared-dot" aria-hidden="true" />
                        <span className="truncate">
                          {t("profile.sharedCountBadge", {
                            name: activeProject.name,
                            count: linkedAgents.length,
                          })}
                        </span>
                      </span>
                    )}
                    {savedProfile.archived && (
                      <Badge variant="outline" className="text-[11px]">
                        {t("common.archived")}
                      </Badge>
                    )}
                  </div>
                  {nameInvalid && (
                    <FieldError id={`${scopeId}-name-error`} className="text-xs">
                      {t("profile.nameRequired")}
                    </FieldError>
                  )}
                  <label htmlFor={`${scopeId}-description`} className="sr-only">
                    {t("profile.description")}
                  </label>
                  <input
                    id={`${scopeId}-description`}
                    type="text"
                    className="profile-desc-inline"
                    placeholder={t("profile.descriptionPlaceholder")}
                    maxLength={240}
                    value={p.description ?? ""}
                    onChange={(e) =>
                      change({ description: e.target.value }, "debounced")
                    }
                    onBlur={() => autoSave.flush()}
                    onKeyDown={flushOnEnter}
                  />
                  {currentSelectionSummary && (
                    <div className="profile-identity-meta">
                      <span
                        className="profile-runtime-chip"
                        title={t("profile.modelSwitchInComposer")}
                      >
                        {installed && <RuntimeIcon provider={installed} />}
                        <span className="truncate">
                          {currentSelectionSummary}
                        </span>
                      </span>
                      <span className="profile-runtime-hint">
                        {t("profile.modelSwitchInComposer")}
                      </span>
                    </div>
                  )}
                </div>
                <div className="profile-identity-actions">
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    className="text-muted-foreground"
                    title={t("profile.archiveHint")}
                    onClick={handleToggleArchive}
                    disabled={!canAutoSave || busy || isSaving}
                  >
                    <Archive data-icon="inline-start" />
                    {savedProfile.archived
                      ? t("profile.restoreShort")
                      : t("profile.archiveShort")}
                  </Button>
                </div>
              </header>

              {!!editError && (
                <ErrorNotice
                  error={editError}
                  retry={
                    archiveSave.error
                      ? undefined
                      : projectAutoSave.error
                        ? projectAutoSave.retry
                        : autoSave.retry
                  }
                />
              )}

              {savedProfile.archived && (
                <p className="profile-note">{t("profile.archivedNotice")}</p>
              )}

              {/* 1. Role & Permission */}
              {roleSection}

              {/* 2. Work Scope & Project (Inline editable — no modal lock!) */}
              <section
                id={`${scopeId}-sec-scope`}
                className="profile-section"
                aria-labelledby={`${scopeId}-scope`}
              >
                <div className="profile-section-head">
                  <div className="profile-section-title-group">
                    <h3
                      id={`${scopeId}-scope`}
                      className="profile-section-title"
                    >
                      {t("profile.scope")}
                    </h3>
                    {activeProject ? (
                      <span className="profile-shared-badge">
                        <span
                          className="profile-shared-dot"
                          aria-hidden="true"
                        />
                        <span>
                          {linkedAgents.length > 1
                            ? t("profile.sharedEditHint", {
                                count: linkedAgents.length,
                              })
                            : t("profile.sharedSingleHint", {
                                name: activeProject.name,
                              })}
                        </span>
                      </span>
                    ) : (
                      <span className="profile-section-sub">
                        {t("profile.onlyThisAgent")}
                      </span>
                    )}
                  </div>
                </div>
                <div className="profile-panel panel-surface">
                  {/* Project Ownership Band */}
                  {(projects.length > 0 ||
                    !!activeProject ||
                    (!emptyScope && !hasEmptyRoot)) && (
                    <div className="profile-project-band">
                      <div className="profile-project-band-left">
                        <span className="text-xs font-medium text-muted-foreground">
                          {t("profile.projectOwnerLabel")}
                        </span>
                        {(projects.length > 0 || !!activeProject) && (
                          <Select
                            value={activeProject?.id ?? "__independent__"}
                            disabled={scopeEditDisabled}
                            onValueChange={handleSelectProject}
                          >
                            <SelectTrigger
                              id={`${scopeId}-project`}
                              aria-label={t("profile.project")}
                              className="profile-project-select"
                            >
                              <SelectValue />
                            </SelectTrigger>
                            <SelectContent>
                              <SelectGroup>
                                <SelectItem value="__independent__">
                                  {t("profile.projectOptionIndependent")}
                                </SelectItem>
                                {projects.map((project) => (
                                  <SelectItem
                                    key={project.id}
                                    value={project.id}
                                  >
                                    {t("profile.projectOptionShared", {
                                      name:
                                        activeProject?.id === project.id
                                          ? activeProject.name
                                          : project.name,
                                    })}
                                  </SelectItem>
                                ))}
                              </SelectGroup>
                            </SelectContent>
                          </Select>
                        )}
                        {activeProject ? (
                          <div className="profile-shared-cluster">
                            <span
                              className="profile-avatar-stack"
                              title={linkedAgents
                                .map((item) => item.name)
                                .join("、")}
                            >
                              {linkedAgents.slice(0, 5).map((item) => (
                                <AgentAvatar
                                  key={item.id || "self"}
                                  agent={item}
                                  size="xs"
                                />
                              ))}
                            </span>
                            <span className="truncate">
                              {linkedAgents.map((item) => item.name).join("、")}
                            </span>
                          </div>
                        ) : (
                          <span className="text-[12px] text-muted-foreground">
                            {t("profile.independentHint")}
                          </span>
                        )}
                      </div>

                      <div className="flex shrink-0 items-center gap-1">
                        {activeProject ? (
                          <Popover
                            open={projectMenuOpen}
                            onOpenChange={openProjectMenuPopover}
                          >
                            <PopoverTrigger asChild>
                              <Button
                                type="button"
                                variant="ghost"
                                size="sm"
                                disabled={scopeEditDisabled}
                              >
                                {t("profile.projectSettings")}
                                <ChevronDown className="size-3.5 text-muted-foreground" />
                              </Button>
                            </PopoverTrigger>
                            <PopoverContent
                              align="end"
                              className="w-72 max-w-[calc(100vw-1.5rem)] p-3"
                              aria-label={t("profile.projectSettings")}
                            >
                              <div className="grid gap-2.5">
                                <form
                                  className="grid gap-1.5"
                                  onSubmit={(event) => {
                                    event.preventDefault();
                                    const next = renameDraft.trim();
                                    if (!next || next === activeProject.name)
                                      return;
                                    renameProject.mutate(next);
                                  }}
                                >
                                  <label
                                    htmlFor={`${scopeId}-rename-proj`}
                                    className="text-[11px] font-medium text-muted-foreground"
                                  >
                                    {t("profile.renameProject")}
                                  </label>
                                  <div className="flex items-center gap-1.5">
                                    <Input
                                      id={`${scopeId}-rename-proj`}
                                      value={renameDraft}
                                      maxLength={100}
                                      className="h-7 text-xs"
                                      disabled={projectMutating}
                                      onChange={(event) =>
                                        setRenameDraft(event.target.value)
                                      }
                                    />
                                    <Button
                                      type="submit"
                                      variant="outline"
                                      size="sm"
                                      disabled={
                                        projectMutating ||
                                        !renameDraft.trim() ||
                                        renameDraft.trim() === activeProject.name
                                      }
                                    >
                                      {t("common.save")}
                                    </Button>
                                  </div>
                                </form>

                                {renameProject.error && (
                                  <ErrorNotice error={renameProject.error} />
                                )}

                                <div className="grid gap-0.5 border-t border-border/60 pt-2">
                                  <button
                                    type="button"
                                    className="profile-pop-item"
                                    disabled={projectMutating}
                                    onClick={() => {
                                      setProjectMenuOpen(false);
                                      handleSelectProject("__independent__");
                                    }}
                                  >
                                    <span>{t("profile.detachProject")}</span>
                                    <span className="text-[11px] text-muted-foreground">
                                      {t("profile.detachKeepCopy")}
                                    </span>
                                  </button>

                                  {!confirmDeleteProject ? (
                                    <button
                                      type="button"
                                      className="profile-pop-item is-danger"
                                      disabled={projectMutating}
                                      onClick={() =>
                                        setConfirmDeleteProject(true)
                                      }
                                    >
                                      <span>{t("projects.delete")}</span>
                                    </button>
                                  ) : (
                                    <div className="mt-1 grid gap-2 rounded-lg border border-destructive/30 bg-destructive/5 p-2.5 text-xs">
                                      <p className="text-foreground">
                                        {t("projects.deleteConfirmDescription")}
                                      </p>
                                      <div className="flex items-center justify-end gap-1.5">
                                        <Button
                                          type="button"
                                          variant="ghost"
                                          size="xs"
                                          disabled={deleteSharedProject.isPending}
                                          onClick={() =>
                                            setConfirmDeleteProject(false)
                                          }
                                        >
                                          {t("common.cancel")}
                                        </Button>
                                        <Button
                                          type="button"
                                          variant="destructive"
                                          size="xs"
                                          disabled={deleteSharedProject.isPending}
                                          onClick={() =>
                                            deleteSharedProject.mutate()
                                          }
                                        >
                                          {t("projects.deleteConfirmAction")}
                                        </Button>
                                      </div>
                                    </div>
                                  )}
                                </div>

                                {deleteSharedProject.error && (
                                  <ErrorNotice
                                    error={deleteSharedProject.error}
                                  />
                                )}
                              </div>
                            </PopoverContent>
                          </Popover>
                        ) : (
                          !emptyScope &&
                          !hasEmptyRoot && (
                            <Popover
                              open={saveSharedOpen}
                              onOpenChange={(open) => {
                                if (open) openSaveSharedPopover();
                                else setSaveSharedOpen(false);
                              }}
                            >
                              <PopoverTrigger asChild>
                                <Button
                                  type="button"
                                  variant="outline"
                                  size="sm"
                                  disabled={scopeEditDisabled}
                                >
                                  {t("projects.saveAsShared")}
                                </Button>
                              </PopoverTrigger>
                              <PopoverContent
                                align="end"
                                className="w-72 max-w-[calc(100vw-1.5rem)] p-3"
                                aria-label={t("projects.create")}
                              >
                                <form
                                  className="grid gap-2"
                                  onSubmit={(event) => {
                                    event.preventDefault();
                                    if (!newProjectName.trim()) return;
                                    createSharedProject.mutate(newProjectName);
                                  }}
                                >
                                  <label
                                    htmlFor={`${scopeId}-new-proj`}
                                    className="text-[11px] font-medium text-muted-foreground"
                                  >
                                    {t("profile.saveAsSharedHint")}
                                  </label>
                                  <div className="flex items-center gap-1.5">
                                    <Input
                                      id={`${scopeId}-new-proj`}
                                      autoFocus
                                      maxLength={100}
                                      className="h-7 text-xs"
                                      placeholder={t("projects.namePlaceholder")}
                                      value={newProjectName}
                                      disabled={createSharedProject.isPending}
                                      onChange={(event) =>
                                        setNewProjectName(event.target.value)
                                      }
                                    />
                                    <Button
                                      type="submit"
                                      size="sm"
                                      disabled={
                                        createSharedProject.isPending ||
                                        !newProjectName.trim()
                                      }
                                    >
                                      {t("projects.createAction")}
                                    </Button>
                                  </div>
                                  {createSharedProject.error && (
                                    <ErrorNotice
                                      error={createSharedProject.error}
                                    />
                                  )}
                                </form>
                              </PopoverContent>
                            </Popover>
                          )
                        )}
                      </div>
                    </div>
                  )}

                  {/* Directly Editable Directories List */}
                  <div className="profile-panel-block">
                    {!emptyScope ? (
                      <RadioGroup
                        aria-labelledby={`${scopeId}-scope`}
                        aria-describedby={`${scopeId}-scope-hint`}
                        name={`${scopeId}-primary-root`}
                        value={activePrimaryRootId}
                        disabled={scopeEditDisabled}
                        className="profile-dir-list"
                        onValueChange={(primaryRootId) =>
                          updateScopeFields({ primaryRootId }, "immediate", true)
                        }
                      >
                        {activeRoots.map((root) => {
                          const isPrimary = root.id === activePrimaryRootId;
                          const rootInvalid = !root.path.trim();
                          const canRemove =
                            !scopeEditDisabled &&
                            (!activeProject || activeRoots.length > 1);
                          return (
                            <div key={root.id} className="grid gap-1">
                              <div
                                className={cn(
                                  "profile-dir-row",
                                  rootInvalid && "is-invalid",
                                )}
                              >
                                <RadioGroupItem
                                  aria-label={t("profile.defaultDirectory", {
                                    path: displayPath(root.path, homeDir),
                                  })}
                                  value={root.id}
                                  disabled={scopeEditDisabled}
                                />
                                <Folder
                                  className="size-3.5 shrink-0 text-muted-foreground"
                                  aria-hidden="true"
                                />
                                <input
                                  id={`${scopeId}-root-${root.id}`}
                                  type="text"
                                  className="profile-dir-input font-mono"
                                  aria-label={t("profile.scopeDirectory")}
                                  aria-invalid={rootInvalid || undefined}
                                  aria-describedby={
                                    rootInvalid
                                      ? `${scopeId}-root-${root.id}-error`
                                      : undefined
                                  }
                                  placeholder="~/path/to/workspace"
                                  title={root.path}
                                  value={displayPath(root.path, homeDir)}
                                  disabled={scopeEditDisabled}
                                  onChange={(event) =>
                                    setDirectory(root.id, event.target.value)
                                  }
                                  onBlur={() => {
                                    if (activeProject) projectAutoSave.flush();
                                    else autoSave.flush();
                                  }}
                                  onKeyDown={flushScopeOnEnter}
                                />
                                {isPrimary && (
                                  <span className="profile-default-tag">
                                    {t("profile.defaultBadge")}
                                  </span>
                                )}
                                <div className="profile-dir-actions">
                                  {canOpenLocalDirectory && root.path.trim() && (
                                    <Button
                                      type="button"
                                      variant="ghost"
                                      size="icon-xs"
                                      aria-label={openDirectoryLabel}
                                      title={openDirectoryLabel}
                                      disabled={openDirectory.isPending}
                                      onClick={() =>
                                        openDirectory.mutate(root.path)
                                      }
                                    >
                                      <ExternalLink className="size-3.5" />
                                    </Button>
                                  )}
                                  {canRemove && (
                                    <Button
                                      type="button"
                                      variant="ghost"
                                      size="icon-xs"
                                      className="text-muted-foreground hover:text-destructive"
                                      aria-label={t("profile.removeDirectory")}
                                      title={t("profile.removeDirectory")}
                                      onClick={() => {
                                        const roots = activeRoots.filter(
                                          (r) => r.id !== root.id,
                                        );
                                        updateScopeFields(
                                          {
                                            roots,
                                            primaryRootId:
                                              activePrimaryRootId === root.id
                                                ? (roots[0]?.id ?? "")
                                                : activePrimaryRootId,
                                          },
                                          "immediate",
                                          true,
                                        );
                                      }}
                                    >
                                      <Trash2 className="size-3.5" />
                                    </Button>
                                  )}
                                </div>
                              </div>
                              {rootInvalid && (
                                <FieldError
                                  id={`${scopeId}-root-${root.id}-error`}
                                  className="text-xs"
                                >
                                  {t("profile.directoryRequired")}
                                </FieldError>
                              )}
                            </div>
                          );
                        })}
                      </RadioGroup>
                    ) : null}

                    {inlinePathOpen && (
                      <form
                        className="mt-2 flex items-center gap-1.5"
                        onSubmit={(event) => {
                          event.preventDefault();
                          submitInlinePath();
                        }}
                      >
                        <Input
                          ref={inlinePathInputRef}
                          autoFocus
                          aria-label={t("profile.enterDirectoryPath")}
                          className="h-8 flex-1 font-mono text-xs"
                          placeholder="~/path/to/workspace"
                          value={inlinePathValue}
                          disabled={scopeEditDisabled}
                          onChange={(event) =>
                            setInlinePathValue(event.target.value)
                          }
                          onKeyDown={(event) => {
                            if (event.key === "Escape") {
                              event.preventDefault();
                              setInlinePathOpen(false);
                            }
                          }}
                        />
                        <Button
                          type="submit"
                          size="sm"
                          disabled={scopeEditDisabled || !inlinePathValue.trim()}
                        >
                          {t("profile.addPathAction")}
                        </Button>
                        <Button
                          type="button"
                          variant="ghost"
                          size="sm"
                          onClick={() => {
                            setInlinePathValue("");
                            setInlinePathOpen(false);
                          }}
                        >
                          {t("common.cancel")}
                        </Button>
                      </form>
                    )}

                    <div
                      className={cn(
                        "profile-dir-footer",
                        !emptyScope && "mt-2.5",
                      )}
                    >
                      <p id={`${scopeId}-scope-hint`} className="profile-note">
                        {t(
                          emptyScope
                            ? "profile.emptyScopeHint"
                            : "profile.scopeHint",
                        )}
                      </p>
                      <div className="flex flex-wrap items-center gap-1.5">
                        {canPickDirectory && (
                          <Button
                            type="button"
                            variant={emptyScope ? "default" : "outline"}
                            size="sm"
                            disabled={scopeEditDisabled}
                            onClick={() => requestPickDirectory(undefined)}
                          >
                            <FolderPlus data-icon="inline-start" />
                            {t(
                              emptyScope
                                ? "profile.chooseDirectory"
                                : "profile.addDirectory",
                            )}
                          </Button>
                        )}
                        <Button
                          type="button"
                          variant={
                            !canPickDirectory && emptyScope ? "default" : "ghost"
                          }
                          size="sm"
                          disabled={scopeEditDisabled}
                          onClick={() => {
                            setInlinePathOpen(true);
                            requestAnimationFrame(() =>
                              inlinePathInputRef.current?.focus(),
                            );
                          }}
                        >
                          {!desktop && <FolderPlus data-icon="inline-start" />}
                          {t(
                            desktop
                              ? "profile.enterDirectoryPath"
                              : "profile.addDirectory",
                          )}
                        </Button>
                      </div>
                    </div>
                  </div>

                  {/* Worktree Copies & Setup Commands Disclosure */}
                  {agent.updatedAt && (
                    <div className="profile-disclosure">
                      <button
                        type="button"
                        className="profile-disclosure-trigger"
                        aria-expanded={wtOpen}
                        onClick={() => setWtOpen((prev) => !prev)}
                      >
                        <span className="flex items-center gap-2 font-medium text-foreground">
                          <ChevronRight
                            className={cn(
                              "size-3.5 text-muted-foreground transition-transform duration-150",
                              wtOpen && "rotate-90",
                            )}
                          />
                          <span>{t("profile.worktreeDisclosure")}</span>
                        </span>
                        <span className="text-[12px] text-muted-foreground tabular-nums">
                          {wtLoadedCounts
                            ? t("profile.worktreeSummaryFull", {
                                groups: wtGroupsSummaryQuery.data.length,
                                worktrees: wtCheckoutsSummaryQuery.data.length,
                                setup: activeSetupCount,
                              })
                            : t("profile.worktreeSummaryLazy", {
                                setup: activeSetupCount,
                              })}
                        </span>
                      </button>

                      {wtOpen && (
                        <div className="profile-disclosure-body">
                          <Tabs
                            value={
                              scopeTab === "directories" ? "group" : scopeTab
                            }
                            onValueChange={(value) =>
                              setScopeTab(value as ScopeTab)
                            }
                            className="gap-3"
                          >
                            <div className="overflow-x-auto">
                              <TabsList
                                aria-labelledby={`${scopeId}-scope`}
                                className="h-7"
                              >
                                <TabsTrigger
                                  value="group"
                                  className="px-2.5 text-xs tabular-nums"
                                >
                                  {t("worktrees.groups")}
                                  {wtGroupsSummaryQuery.data !== undefined &&
                                    ` (${wtGroupsSummaryQuery.data.length})`}
                                </TabsTrigger>
                                <TabsTrigger
                                  value="worktree"
                                  className="px-2.5 text-xs tabular-nums"
                                >
                                  {t("worktrees.worktrees")}
                                  {wtCheckoutsSummaryQuery.data !== undefined &&
                                    ` (${wtCheckoutsSummaryQuery.data.length})`}
                                </TabsTrigger>
                                <TabsTrigger
                                  value="setup"
                                  className="px-2.5 text-xs tabular-nums"
                                >
                                  {t("profile.worktreeSetupTab")}
                                  {activeSetupCount > 0 &&
                                    ` (${activeSetupCount})`}
                                </TabsTrigger>
                              </TabsList>
                            </div>
                            {directoriesChanged && (
                              <p
                                className="text-xs text-muted-foreground"
                                role="status"
                              >
                                {t("worktrees.unsavedScope")}
                              </p>
                            )}
                            <WorkingCopies
                              key={`${worktreeOwner}:${worktreeOwnerId}:${savedScope}`}
                              agentId={worktreeOwnerId}
                              owner={worktreeOwner}
                              agents={agents}
                              tab={
                                scopeTab === "directories" ? "group" : scopeTab
                              }
                              canCreate={!savedProfile.archived}
                              setup={setup}
                            />
                            <TabsContent value="setup" className="min-w-0">
                              <WorktreeSetupFields
                                ownerId={worktreeOwnerId}
                                owner={worktreeOwner}
                                commands={activeWorktreeSetup ?? {}}
                                syncLocalEnv={activeWorktreeSyncLocalEnv}
                                onSyncLocalEnvChange={(enabled) =>
                                  updateScopeFields(
                                    {
                                      worktreeSyncLocalEnv: enabled
                                        ? undefined
                                        : false,
                                    },
                                    "immediate",
                                    false,
                                  )
                                }
                                onChange={(worktreeSetup) =>
                                  updateScopeFields(
                                    { worktreeSetup },
                                    "debounced",
                                    false,
                                  )
                                }
                                onFlush={() => {
                                  if (activeProject) projectAutoSave.flush();
                                  else autoSave.flush();
                                }}
                              />
                              <p className="profile-note mt-2">
                                {t("profile.worktreeSetupHint")}
                              </p>
                            </TabsContent>
                          </Tabs>
                        </div>
                      )}
                    </div>
                  )}
                </div>
              </section>

              {/* 3. Change Quick Actions (First-class top-level section!) */}
              <section
                id={`${scopeId}-sec-actions`}
                className="profile-section"
                aria-labelledby={`${scopeId}-sec-actions-heading`}
              >
                <div className="profile-section-head">
                  <div className="profile-section-title-group">
                    <h3
                      id={`${scopeId}-sec-actions-heading`}
                      className="profile-section-title"
                    >
                      {t("changeActions.sectionTitle")}
                    </h3>
                    {activeProject ? (
                      <span className="profile-shared-badge">
                        <span
                          className="profile-shared-dot"
                          aria-hidden="true"
                        />
                        <span>
                          {t("profile.sharedWithProject", {
                            name: activeProject.name,
                          })}
                        </span>
                      </span>
                    ) : (
                      <span className="profile-section-sub">
                        {t("changeActions.agentOnlyPriority")}
                      </span>
                    )}
                  </div>
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    disabled={
                      scopeEditDisabled ||
                      activeChangeActions.length >= MaxChangeActions
                    }
                    onClick={() => setAddActionKey((k) => k + 1)}
                  >
                    <Plus data-icon="inline-start" />
                    {t("changeActions.add")}
                  </Button>
                </div>
                <div className="profile-panel panel-surface">
                  {/* Live Changes Toolbar Preview */}
                  {(enabledScopedActions.length > 0 ||
                    enabledGlobalChangeActions.length > 0) && (
                    <div
                      className="profile-diff-preview"
                      aria-label={t("changeActions.previewLabel")}
                    >
                      <span className="profile-diff-preview-label">
                        {t("changeActions.previewLabel")}
                      </span>
                      {enabledScopedActions.map((item) => (
                        <span
                          key={item.id}
                          className="profile-preview-pill"
                          title={item.prompt}
                        >
                          <span>{item.label}</span>
                          {effectiveChangeActionMode(item.mode) === "send" && (
                            <CornerDownLeft
                              className="size-2.5 text-muted-foreground"
                              aria-hidden="true"
                            />
                          )}
                        </span>
                      ))}
                      {enabledScopedActions.length > 0 &&
                        enabledGlobalChangeActions.length > 0 && (
                          <span
                            className="profile-preview-sep"
                            aria-hidden="true"
                          />
                        )}
                      {enabledGlobalChangeActions.map((item) => (
                        <span
                          key={item.id}
                          className="profile-preview-pill is-global"
                          title={item.prompt}
                        >
                          {item.label}
                        </span>
                      ))}
                      {enabledGlobalChangeActions.length > 0 && (
                        <span className="profile-diff-preview-note">
                          {t("changeActions.previewGlobalNote")}
                        </span>
                      )}
                    </div>
                  )}

                  <ChangeActionsEditor
                    key={activeProject ? `project:${activeProject.id}` : `agent:${agent.id}`}
                    variant="sheet"
                    scope={activeProject ? "project" : "agent"}
                    actions={activeChangeActions}
                    disabled={scopeEditDisabled}
                    addRequestKey={addActionKey}
                    templates={starterActionTemplates}
                    onChange={(next) =>
                      updateScopeFields(
                        { changeActions: next.length ? next : undefined },
                        "immediate",
                        true,
                      )
                    }
                  />
                </div>
              </section>

              {/* 4. Unified Skills */}
              {skillsSection}

              {/* 5. Tools & MCP */}
              {mcpSection}

              {/* 6. Delegations */}
              {delegationSection}

              <footer className="profile-sheet-footer">
                <span className="text-xs text-muted-foreground">
                  {t("profile.autoSaveFooter")}
                </span>
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  className={cn(
                    "text-muted-foreground",
                    !savedProfile.archived && "hover:text-destructive",
                  )}
                  title={t("profile.archiveHint")}
                  onClick={handleToggleArchive}
                  disabled={!canAutoSave || busy || isSaving}
                >
                  <Archive data-icon="inline-start" />
                  {savedProfile.archived
                    ? t("profile.restore")
                    : t("profile.archive")}
                </Button>
              </footer>
            </div>

            {/* Sticky Right Anchor Rail */}
            <aside
              className="profile-anchor-rail"
              aria-label={t("profile.navLabel")}
            >
              <div className="profile-anchor-rail-title">
                {t("profile.navLabel")}
              </div>
              {anchorItems.map((item) => (
                <button
                  key={item.key}
                  type="button"
                  className={cn(
                    "profile-anchor-link",
                    activeSection === item.key && "is-active",
                  )}
                  onClick={() => scrollToSection(item.key)}
                >
                  <span>{item.label}</span>
                  <span className="profile-anchor-count tabular-nums">
                    {item.count}
                  </span>
                </button>
              ))}
              <div className="profile-anchor-divider" />
              <div className="profile-anchor-meta">
                <div className="flex items-center gap-1.5" role="status">
                  <span
                    className={cn(
                      "profile-save-dot",
                      isSaving && "is-saving",
                      !!editError && !isSaving && "is-error",
                    )}
                    aria-hidden="true"
                  />
                  <span className="text-muted-foreground">
                    {isSaving
                      ? t("common.saving")
                      : editError
                        ? t("profile.saveFailed")
                        : t("profile.savedAuto")}
                  </span>
                </div>
                <div className="grid gap-0.5 text-[11px] leading-snug text-muted-foreground/80">
                  {activeProject ? (
                    <>
                      <span className="truncate" title={activeProject.name}>
                        {t("profile.railShared", { name: activeProject.name })}
                      </span>
                      <span className="tabular-nums">
                        {t("profile.railSharedCount", {
                          count: linkedAgents.length,
                        })}
                      </span>
                    </>
                  ) : (
                    <>
                      <span>{t("profile.railIndependent")}</span>
                      <span>{t("profile.railIndependentSub")}</span>
                    </>
                  )}
                </div>
              </div>
            </aside>
          </div>
        </>
      )}
      {creating && (
        <footer className="profile-actions">
          {createSave.error && <ErrorNotice error={createSave.error} />}
          <DialogClose asChild>
            <Button type="button" variant="ghost" disabled={busy}>
              {t("common.cancel")}
            </Button>
          </DialogClose>
          <Button type="submit" form={formId} disabled={!canCreate}>
            {t(
              createSave.isPending
                ? "profile.saving"
                : copyMode
                  ? "agents.createCopy"
                  : "agents.create",
            )}
          </Button>
        </footer>
      )}
      {peerNode && (
        <RemoteFolderPickerDialog
          open={remoteDirPicker.open}
          onOpenChange={(open) =>
            setRemoteDirPicker((prev) => ({ ...prev, open }))
          }
          nodeId={peerNode.nodeId}
          nodeName={peerNode.node.name}
          initialPath={remoteDirPicker.initialPath}
          onConfirm={(absPath) =>
            applyPickedDirectories([absPath], remoteDirPicker.rootId)
          }
        />
      )}
    </div>
  );
}
