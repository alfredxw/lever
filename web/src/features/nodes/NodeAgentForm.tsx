import { useEffect, useId, useMemo, useRef, useState, type ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Archive,
  Folder,
  FolderOpen,
  FolderPlus,
  Laptop,
  Pencil,
  RefreshCw,
  Server,
  Terminal,
  Trash2,
} from "lucide-react";
import type {
  Agent,
  AgentMemory,
  AgentMemoryUpdate,
  Avatar,
  DelegationPolicy,
  DelegationRule,
  ModelInfo,
  Root,
} from "@/api/types.gen";
import type { NodeDescriptor } from "@/api/hub.gen";
import { ModelTargetRow } from "@/features/agents/ModelTargetRow";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import AvatarPicker from "@/features/agents/AvatarPicker";
import { AgentMemoryCard } from "@/features/agents/AgentMemoryCard";
import { CreateAgentOptions } from "@/features/agents/CreateAgentOptions";
import type { CreateAgentDraftSeed } from "@/features/agents/Profile";
import { defaultAvatar } from "@/features/agents/avatarPalette";
import { ErrorNotice } from "@/components/common";
import { RuntimeIcon } from "@/components/RuntimeIcon";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  DialogClose,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import { RadioGroup, RadioGroupItem } from "@/components/ui/radio-group";
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { cn } from "@/lib/utils";
import {
  RemoteFolderPickerDialog,
  type RemoteBrowseRoot,
} from "./RemoteFolderBrowser";
import { nodeApi } from "./nodes";

type Choice = { id: string; name: string; available?: boolean; path?: string };
type NodeSkillChoice = Choice & {
  title?: string;
  description?: string;
  selected?: boolean;
  disabled?: boolean;
  autoLoaded?: boolean;
  source?: string;
  originKind?: string;
  disableModelInvocation?: boolean;
};

const SKILL_ORIGIN_LABEL: Record<string, string> = {
  managed: "托管",
  subscribed: "订阅",
  scope: "项目",
  user: "用户",
  external: "外部",
};
type ProjectChoice = {
  id: string;
  name: string;
  roots?: Root[];
  primaryRootId?: string;
};

const ROUTE_LABEL: Record<string, string> = {
  ssh: "SSH",
  lan: "局域网",
  hub: "Hub",
};

const PERMISSION_OPTIONS = [
  { value: "inherit", policy: "", label: "跟随默认", hint: "沿用目标设备的全局默认权限模式。" },
  { value: "ask", policy: "ask", label: "逐项确认", hint: "文件写入与命令执行前逐次请求确认。" },
  { value: "auto", policy: "auto", label: "自动编辑", hint: "自动允许工作区内的常规文件与命令操作。" },
  { value: "full_access", policy: "full_access", label: "完全权限", hint: "无需确认直接执行全部工具操作。" },
] as const;

export const canManage = (node: NodeDescriptor) =>
  node.online &&
  !node.draining &&
  node.accessLevel === "admin" &&
  node.features?.includes("agent_manage_v1");

export function NodeTargetSelect({
  nodes,
  routes,
  value,
  change,
  local = false,
  onAddSSHHost,
}: {
  nodes: NodeDescriptor[];
  routes?: Map<string, string>;
  value: string;
  change: (id: string) => void;
  local?: boolean;
  onAddSSHHost?: () => void;
}) {
  const items = [
    ...(local ? [{ id: "local", name: "本机", isLocal: true, route: "" }] : []),
    ...nodes.map((node) => ({
      id: node.nodeId,
      name: node.name,
      isLocal: false,
      route: routes?.get(node.nodeId) ?? "",
    })),
  ];

  return (
    <>
      <div className="profile-row-copy">
        <span className="profile-row-label">运行设备</span>
        <span className="profile-note">
          选择此 Agent 运行在本机还是已连接的远程主机 / Devbox。
        </span>
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <Select
          value={value || "local"}
          onValueChange={(id) => change(id === "local" ? "" : id)}
        >
          <SelectTrigger
            size="sm"
            aria-label="运行设备"
            className="h-8 w-auto min-w-[164px] max-w-[260px] bg-background"
          >
            <SelectValue placeholder="选择运行设备" />
          </SelectTrigger>
          <SelectContent>
            {items.map((item) => (
              <SelectItem key={item.id} value={item.id}>
                <span className="flex items-center gap-2">
                  {item.isLocal ? (
                    <Laptop className="size-3.5 text-muted-foreground" />
                  ) : (
                    <Server className="size-3.5 text-muted-foreground" />
                  )}
                  <span className="truncate">{item.name}</span>
                  {item.route && ROUTE_LABEL[item.route] && (
                    <Badge
                      variant="outline"
                      className="h-4 px-1.5 text-[10px]"
                    >
                      {ROUTE_LABEL[item.route]}
                    </Badge>
                  )}
                </span>
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        {onAddSSHHost && (
          <Button
            type="button"
            variant="outline"
            size="sm"
            className="h-8 text-xs"
            onClick={onAddSSHHost}
          >
            <Terminal className="size-3.5" data-icon="inline-start" />
            连接 SSH 主机
          </Button>
        )}
      </div>
    </>
  );
}

export function NodeAgentForm({
  node,
  agent,
  nodeAgents = [],
  inDialog = false,
  deviceSelector,
  initialDraft,
  onDraftChange,
  done,
}: {
  node: NodeDescriptor;
  agent?: Agent;
  nodeAgents?: Agent[];
  inDialog?: boolean;
  deviceSelector?: ReactNode;
  initialDraft?: CreateAgentDraftSeed;
  onDraftChange?: (seed: CreateAgentDraftSeed) => void;
  done: (a: Agent) => void;
}) {
  const id = node.nodeId;
  const qc = useQueryClient();
  const scopeId = useId();
  const formId = `${scopeId}-remote-agent`;

  const [name, setName] = useState(agent?.name ?? initialDraft?.name ?? "");
  const [avatar, setAvatar] = useState<Avatar>(
    agent?.avatar ?? initialDraft?.avatar ?? defaultAvatar,
  );
  const [avatarOpen, setAvatarOpen] = useState(false);
  const [description, setDescription] = useState(
    agent?.profile.description ?? initialDraft?.description ?? "",
  );
  const [instructions, setInstructions] = useState(
    agent?.profile.instructions ?? initialDraft?.instructions ?? "",
  );
  const [instructionsExpanded, setInstructionsExpanded] = useState(false);
  const [memoryEnabled, setMemoryEnabled] = useState(
    agent
      ? agent.profile.memoryEnabled !== false
      : initialDraft?.memoryEnabled !== false,
  );
  const [memoryIsolateExternal, setMemoryIsolateExternal] = useState(
    agent
      ? agent.profile.memoryIsolateExternal !== false
      : initialDraft?.memoryIsolateExternal !== false,
  );
  const [disableNativeMemory, setDisableNativeMemory] = useState(
    agent
      ? !!agent.profile.disableNativeMemory
      : !!initialDraft?.disableNativeMemory,
  );
  const [provider, setProvider] = useState(agent?.profile.provider ?? "");
  const [model, setModel] = useState(agent?.profile.model ?? "");
  const [backgroundTopicModel, setBackgroundTopicModel] = useState(agent?.profile.backgroundTopicModel);
  const [subagentModel, setSubagentModel] = useState(agent?.profile.subagentModel);
  const [effort, setEffort] = useState(agent?.profile.effort ?? "");
  const [permission, setPermission] = useState<string>(
    agent?.profile.permission ?? initialDraft?.permission ?? "",
  );
  const [delegationPolicy, setDelegationPolicy] = useState<
    DelegationPolicy | ""
  >(agent?.profile.delegationPolicy ?? initialDraft?.delegationPolicy ?? "");
  const [delegationWaitMode, setDelegationWaitMode] = useState<string>(
    agent?.profile.delegationWaitMode ?? initialDraft?.delegationWaitMode ?? "",
  );
  const [maxDelegationDepth, setMaxDelegationDepth] = useState<number>(
    agent?.profile.maxDelegationDepth ?? initialDraft?.maxDelegationDepth ?? 1,
  );
  const [acceptDelegations, setAcceptDelegations] = useState<boolean>(
    agent
      ? agent.profile.acceptDelegations !== false
      : initialDraft?.acceptDelegations !== false,
  );
  const [delegations, setDelegations] = useState<DelegationRule[]>(
    agent?.profile.delegations ?? [],
  );
  const [projectId, setProjectId] = useState(agent?.profile.projectId ?? "");
  const [rootsList, setRootsList] = useState<Root[]>(
    agent?.profile.roots?.length ? agent.profile.roots : [],
  );
  const [primaryRootId, setPrimaryRootId] = useState(
    agent?.profile.primaryRootId ?? agent?.profile.roots?.[0]?.id ?? "",
  );
  const [moreOptions, setMoreOptions] = useState<boolean>();
  const [pickerState, setPickerState] = useState<{
    open: boolean;
    editingRootId?: string;
    initialPath?: string;
  }>({ open: false });

  const onDraftChangeRef = useRef(onDraftChange);
  onDraftChangeRef.current = onDraftChange;
  useEffect(() => {
    if (agent) return;
    onDraftChangeRef.current?.({
      name,
      avatar,
      description,
      instructions,
      permission: permission as Agent["profile"]["permission"],
      memoryEnabled,
      memoryIsolateExternal,
      disableNativeMemory,
      delegationPolicy,
      delegationWaitMode:
        delegationWaitMode as Agent["profile"]["delegationWaitMode"],
      maxDelegationDepth,
      acceptDelegations,
    });
  }, [
    agent,
    name,
    avatar,
    description,
    instructions,
    permission,
    memoryEnabled,
    memoryIsolateExternal,
    disableNativeMemory,
    delegationPolicy,
    delegationWaitMode,
    maxDelegationDepth,
    acceptDelegations,
  ]);

  const providers = useQuery({
    queryKey: ["node", id, "providers"],
    queryFn: () => nodeApi<Choice[]>(id, "/providers"),
  });
  const projects = useQuery({
    queryKey: ["node", id, "projects"],
    queryFn: () => nodeApi<ProjectChoice[]>(id, "/projects"),
  });
  const browseRoots = useQuery({
    queryKey: ["node", id, "browse-roots"],
    queryFn: () => nodeApi<RemoteBrowseRoot[]>(id, "/fs/browse"),
  });

  const [skillIDs, setSkillIDs] = useState<string[]>();
  const [disabledSkillNames, setDisabledSkillNames] = useState<string[]>();
  const skills = useQuery({
    queryKey: ["node", id, "skills", agent?.id ?? ""],
    enabled: node.features.includes("agent_skills_v1"),
    queryFn: () =>
      nodeApi<NodeSkillChoice[]>(
        id,
        "/skills" + (agent ? "?agent=" + encodeURIComponent(agent.id) : ""),
      ),
  });
  const selectedSkillIDs = useMemo(
    () =>
      skillIDs ??
      skills.data?.filter((s) => !s.autoLoaded && s.selected).map((s) => s.id) ??
      [],
    [skillIDs, skills.data],
  );
  const effectiveDisabledSkills = useMemo(
    () =>
      disabledSkillNames ??
      agent?.profile.disabledSkills ??
      skills.data?.filter((s) => s.disabled).map((s) => s.name) ??
      [],
    [disabledSkillNames, agent?.profile.disabledSkills, skills.data],
  );
  const isNodeSkillEnabled = (skill: NodeSkillChoice) => {
    const isOff = effectiveDisabledSkills.some(
      (n) => n.toLowerCase() === skill.name.toLowerCase(),
    );
    if (skill.autoLoaded) return !isOff;
    return selectedSkillIDs.includes(skill.id) && !isOff;
  };
  const toggleNodeSkill = (skill: NodeSkillChoice, checked: boolean) => {
    if (skill.autoLoaded) {
      const next = effectiveDisabledSkills.filter(
        (n) => n.toLowerCase() !== skill.name.toLowerCase(),
      );
      setDisabledSkillNames(checked ? next : [...next, skill.name]);
      return;
    }
    if (checked) {
      if (!selectedSkillIDs.includes(skill.id)) {
        setSkillIDs([...selectedSkillIDs, skill.id]);
      }
      if (
        effectiveDisabledSkills.some(
          (n) => n.toLowerCase() === skill.name.toLowerCase(),
        )
      ) {
        setDisabledSkillNames(
          effectiveDisabledSkills.filter(
            (n) => n.toLowerCase() !== skill.name.toLowerCase(),
          ),
        );
      }
    } else {
      setSkillIDs(selectedSkillIDs.filter((sid) => sid !== skill.id));
    }
  };
  const enabledSkillCount = useMemo(
    () => (skills.data ?? []).filter(isNodeSkillEnabled).length,
    [skills.data, selectedSkillIDs, effectiveDisabledSkills],
  );

  const availableProviders = useMemo(
    () =>
      (providers.data ?? []).filter((p) => p.available || p.id === provider),
    [providers.data, provider],
  );

  // Auto-select first available runtime on create
  useEffect(() => {
    if (!agent && !provider && availableProviders.length > 0) {
      setProvider(availableProviders[0].id);
    }
  }, [agent, provider, availableProviders]);

  // Pre-fill initial workspace directory from first allowed remote browse root
  useEffect(() => {
    if (agent || projectId) return;
    if (rootsList.length === 0) {
      const firstRoot = browseRoots.data?.[0];
      if (firstRoot?.path) {
        const rid = "root";
        setRootsList([{ id: rid, path: firstRoot.path }]);
        setPrimaryRootId(rid);
      } else if (
        browseRoots.isSuccess &&
        !browseRoots.data?.length &&
        projects.data?.length
      ) {
        setProjectId(projects.data[0].id);
      }
    }
  }, [
    agent,
    projectId,
    rootsList.length,
    browseRoots.data,
    browseRoots.isSuccess,
    projects.data,
  ]);

  const models = useQuery({
    queryKey: ["node", id, "models", provider],
    enabled: !!provider,
    queryFn: () =>
      nodeApi<ModelInfo[]>(
        id,
        `/providers/${encodeURIComponent(provider)}/models`,
      ),
  });
  const supportsModelRefresh = node.features.includes("model_refresh_v1");
  const refreshModels = useMutation({
    mutationFn: (targetProvider: string) =>
      nodeApi<ModelInfo[]>(
        id,
        `/providers/${encodeURIComponent(targetProvider)}/models?refresh=true`,
      ),
    onSuccess: (fresh, targetProvider) => {
      qc.setQueryData(["node", id, "models", targetProvider], fresh);
    },
  });

  const activeProviderChoice = availableProviders.find(
    (p) => p.id === provider,
  );
  const selectedModelInfo = useMemo(() => {
    const list = models.data ?? [];
    return (
      list.find((m) => m.id === model) ??
      list.find((m) => m.default) ??
      list[0]
    );
  }, [models.data, model]);

  const efforts = selectedModelInfo?.efforts ?? [];
  const activeProject = (projects.data ?? []).find((p) => p.id === projectId);
  const displayRoots = activeProject?.roots?.length
    ? activeProject.roots
    : rootsList;
  const activePrimaryRoot =
    (activeProject ? activeProject.primaryRootId : primaryRootId) ||
    displayRoots[0]?.id ||
    "";

  const handleConfirmFolder = (absPath: string) => {
    if (pickerState.editingRootId) {
      setRootsList((prev) =>
        prev.map((r) =>
          r.id === pickerState.editingRootId ? { ...r, path: absPath } : r,
        ),
      );
      return;
    }
    setRootsList((prev) => {
      if (prev.some((r) => r.path === absPath)) return prev;
      const rid = prev.length === 0 ? "root" : crypto.randomUUID();
      if (prev.length === 0) setPrimaryRootId(rid);
      return [...prev, { id: rid, path: absPath }];
    });
  };

  const removeRoot = (rid: string) => {
    setRootsList((prev) => {
      const next = prev.filter((r) => r.id !== rid);
      if (primaryRootId === rid) {
        setPrimaryRootId(next[0]?.id ?? "");
      }
      return next;
    });
  };

  const save = useMutation({
    mutationFn: async (archive: boolean) => {
      const profile: Record<string, unknown> = {
        description: description.trim(),
        instructions,
        provider,
        model,
        backgroundTopicModel: node.features.includes("background_topic_model_v1") ? backgroundTopicModel ?? null : undefined,
        subagentModel: node.features.includes("subagent_model_v1") ? subagentModel ?? null : undefined,
        effort,
        permission,
        memoryEnabled,
        memoryIsolateExternal,
        disableNativeMemory,
        delegationPolicy: delegationPolicy || undefined,
        delegationWaitMode: delegationWaitMode || undefined,
        maxDelegationDepth:
          delegationPolicy && delegationPolicy !== "none"
            ? maxDelegationDepth
            : undefined,
        acceptDelegations,
        delegations:
          delegationPolicy === "selected" ? delegations : undefined,
      };
      if (skillIDs !== undefined) {
        const byId = new Map(
          (skills.data ?? []).map((s) => [s.id, s.path ?? ""]),
        );
        profile.skills = skillIDs
          .map((sid) => byId.get(sid) ?? sid)
          .filter(Boolean);
      }
      if (disabledSkillNames !== undefined) {
        profile.disabledSkills = disabledSkillNames;
      }
      if (projectId) {
        profile.projectId = projectId;
      } else {
        profile.projectId = "";
        profile.roots = rootsList;
        profile.primaryRootId = primaryRootId || rootsList[0]?.id || "";
      }
      const value = await nodeApi<Agent>(
        id,
        agent ? `/agents/${agent.id}` : "/agents",
        {
          name: name.trim(),
          avatar,
          updatedAt: agent?.updatedAt,
          archived: archive,
          profile,
        },
        agent ? "PATCH" : "POST",
      );
      await Promise.all([
        qc.invalidateQueries({ queryKey: ["node", id] }),
        qc.invalidateQueries({ queryKey: ["remote", "nodes"] }),
      ]);
      done(value);
    },
  });

  const error =
    save.error ||
    providers.error ||
    models.error ||
    projects.error ||
    browseRoots.error ||
    skills.error;

  const hasValidScope = projectId
    ? true
    : rootsList.some((r) => r.path.trim().length > 0);
  const hasProjects = (projects.data?.length ?? 0) > 0;
  const hasBrowseRoots = (browseRoots.data?.length ?? 0) > 0;
  const instructionChars = Array.from(instructions).length;
  const permissionToggleValue = permission || "inherit";
  const activePermissionMeta =
    PERMISSION_OPTIONS.find((opt) => opt.value === permissionToggleValue) ??
    PERMISSION_OPTIONS[0];

  const runtimeSummary = [
    activeProviderChoice?.name || provider,
    model || (provider ? "默认模型" : ""),
    effort,
  ]
    .filter(Boolean)
    .join(" · ");

  const canSubmit =
    !save.isPending &&
    !!name.trim() &&
    !!provider &&
    (!!agent || hasValidScope) &&
    canManage(node);

  const formBody = (
    <>
      {/* Compact Identity Strip — aligned with Profile Tab */}
      <header className="profile-identity-strip">
        <Popover open={avatarOpen} onOpenChange={setAvatarOpen}>
          <PopoverTrigger asChild>
            <Button
              type="button"
              variant="ghost"
              className="profile-avatar-trigger"
              aria-label="编辑头像"
              title="编辑头像"
            >
              <AgentAvatar
                agent={{ id: agent?.id ?? "", name, avatar }}
                nodeId={id}
              />
              <span className="profile-avatar-edit-badge" aria-hidden="true">
                <Pencil className="size-2.5" />
              </span>
            </Button>
          </PopoverTrigger>
          <PopoverContent
            align="start"
            className="max-h-(--radix-popover-content-available-height) w-[min(340px,calc(100vw-32px))] overflow-y-auto p-4"
          >
            <AvatarPicker
              agent={{ id: agent?.id ?? "", name, avatar }}
              nodeId={id}
              onChange={(next) => setAvatar(next)}
            />
          </PopoverContent>
        </Popover>

        <div className="profile-identity-fields">
          <div className="profile-identity-top">
            <label htmlFor={`${scopeId}-name`} className="sr-only">
              名称
            </label>
            <input
              id={`${scopeId}-name`}
              form={formId}
              type="text"
              autoFocus={!agent}
              required
              maxLength={100}
              className="profile-name-inline"
              placeholder="Agent 名称"
              value={name}
              onChange={(e) => setName(e.target.value)}
            />
          </div>
          <label htmlFor={`${scopeId}-desc`} className="sr-only">
            简介
          </label>
          <input
            id={`${scopeId}-desc`}
            form={formId}
            type="text"
            maxLength={240}
            className="profile-desc-inline"
            placeholder="一句话说明这个 Agent 的职责或定位…"
            value={description}
            onChange={(e) => setDescription(e.target.value)}
          />
          <div className="profile-identity-meta">
            {runtimeSummary && (
              <span className="profile-runtime-chip">
                {provider && <RuntimeIcon provider={provider} size={12} />}
                <span className="truncate">{runtimeSummary}</span>
              </span>
            )}
            <span className="profile-runtime-hint">
              运行于 {node.name}，模型与运行时也可在对话中随时切换
            </span>
          </div>
        </div>
      </header>

      {/* 1. Role, Runtime, Permission & Memory — aligned with Profile Tab */}
      <section className="profile-section" aria-labelledby={`${scopeId}-role`}>
        <div className="profile-section-head">
          <div className="profile-section-title-group">
            <h3 id={`${scopeId}-role`} className="profile-section-title">
              角色与权限
            </h3>
          </div>
        </div>

        <div className="profile-panel panel-surface">
          {/* Instructions */}
          <div className="profile-panel-block">
            <div className="flex flex-col gap-2">
              <div className="flex items-center justify-between gap-2">
                <label
                  htmlFor={`${scopeId}-instructions`}
                  className="profile-row-label"
                >
                  系统指令
                </label>
                <Button
                  type="button"
                  variant="ghost"
                  size="xs"
                  className="text-muted-foreground"
                  onClick={() => setInstructionsExpanded((prev) => !prev)}
                >
                  {instructionsExpanded ? "收起编辑" : "展开编辑"}
                </Button>
              </div>
              <Textarea
                id={`${scopeId}-instructions`}
                form={formId}
                rows={instructionsExpanded ? 11 : 4}
                className={cn(
                  "profile-instructions-area",
                  instructionsExpanded && "is-expanded",
                )}
                placeholder="填写角色设定、编码规范、工作流程或常用命令…"
                value={instructions}
                onChange={(e) => setInstructions(e.target.value)}
              />
              <div className="flex items-center justify-between text-[11.5px] text-muted-foreground">
                <span>每次新对话将自动注入到系统提示词中</span>
                <span className="tabular-nums">{instructionChars} 字</span>
              </div>
            </div>
          </div>

          {/* Remote Runtime & Model */}
          <div className="profile-panel-row is-responsive">
            <div className="profile-row-copy">
              <span className="profile-row-label">默认运行时与模型</span>
              <span className="profile-note">
                来自远端设备 {node.name} 已安装的运行时。
              </span>
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <Select
                value={provider}
                onValueChange={(p) => {
                  setProvider(p);
                  setModel("");
                  setEffort("");
                }}
              >
                <SelectTrigger
                  size="sm"
                  aria-label="运行时"
                  className="h-8 w-auto min-w-[140px] bg-background"
                >
                  <SelectValue
                    placeholder={
                      providers.isLoading ? "读取中…" : "选择运行时"
                    }
                  />
                </SelectTrigger>
                <SelectContent>
                  {availableProviders.map((p) => (
                    <SelectItem key={p.id} value={p.id}>
                      <span className="flex items-center gap-2">
                        <RuntimeIcon provider={p.id} size={14} />
                        <span>{p.name || p.id}</span>
                      </span>
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>

              {!!models.data?.length && (
                <Select
                  value={model || "__default__"}
                  onValueChange={(v) => {
                    setModel(v === "__default__" ? "" : v);
                    setEffort("");
                  }}
                >
                  <SelectTrigger
                    size="sm"
                    aria-label="模型"
                    className="h-8 w-auto min-w-[140px] bg-background"
                  >
                    <SelectValue placeholder="默认模型" />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="__default__">默认模型</SelectItem>
                    {models.data.map((m) => (
                      <SelectItem key={m.id} value={m.id}>
                        {m.name || m.id}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              )}
              {!!provider && (
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-sm"
                  aria-label="刷新模型列表"
                  title={
                    !node.online
                      ? "电脑离线，无法刷新模型列表"
                      : !supportsModelRefresh
                        ? "请升级桌面端 Lever 以支持远程刷新模型列表"
                        : "刷新模型列表"
                  }
                  disabled={
                    !node.online ||
                    !supportsModelRefresh ||
                    refreshModels.isPending
                  }
                  onClick={() => refreshModels.mutate(provider)}
                >
                  <RefreshCw
                    className={
                      refreshModels.isPending
                        ? "size-3.5 animate-spin"
                        : "size-3.5"
                    }
                  />
                </Button>
              )}
            </div>
          </div>
          {refreshModels.error && (
            <ErrorNotice
              error={refreshModels.error}
              retry={
                provider && node.online && supportsModelRefresh
                  ? () => refreshModels.mutate(provider)
                  : undefined
              }
            />
          )}

          {node.features.includes("background_topic_model_v1") && (
            <ModelTargetRow
              purpose="backgroundTopic"
              mainProvider={provider}
              providers={providers.data ?? []}
              nodeId={id}
              value={backgroundTopicModel}
              onChange={setBackgroundTopicModel}
            />
          )}
          {node.features.includes("subagent_model_v1") && (
            <ModelTargetRow
              purpose="subagent"
              mainProvider={provider}
              providers={providers.data ?? []}
              nodeId={id}
              value={subagentModel}
              onChange={setSubagentModel}
            />
          )}
          {efforts.length > 0 && (
            <div className="profile-panel-row is-responsive">
              <div className="profile-row-copy">
                <span className="profile-row-label">思考强度</span>
                <span className="profile-note">控制模型的默认推理投入深度。</span>
              </div>
              <ToggleGroup
                type="single"
                variant="segmented"
                size="sm"
                value={effort || selectedModelInfo?.defaultEffort || ""}
                onValueChange={(v) => setEffort(v)}
              >
                {efforts.map((lv) => (
                  <ToggleGroupItem key={lv} value={lv}>
                    {lv}
                  </ToggleGroupItem>
                ))}
              </ToggleGroup>
            </div>
          )}

          {/* Permission Mode */}
          <div className="profile-panel-row is-responsive">
            <div className="profile-row-copy">
              <span className="profile-row-label">权限模式</span>
              <span className="profile-note">{activePermissionMeta.hint}</span>
            </div>
            <ToggleGroup
              type="single"
              variant="segmented"
              size="sm"
              className="flex-wrap"
              aria-label="权限"
              value={permissionToggleValue}
              onValueChange={(val) => {
                const match = PERMISSION_OPTIONS.find((o) => o.value === val);
                if (match) setPermission(match.policy);
              }}
            >
              {PERMISSION_OPTIONS.map((opt) => (
                <ToggleGroupItem key={opt.value} value={opt.value}>
                  {opt.label}
                </ToggleGroupItem>
              ))}
            </ToggleGroup>
          </div>
        </div>

        <AgentMemoryCard
          agentId={agent?.id}
          agentName={name}
          nodeId={id}
          creating={!agent}
          disabled={!canManage(node)}
          readOnly={!canManage(node) || !!agent?.archived}
          memoryEnabled={memoryEnabled}
          memoryIsolateExternal={memoryIsolateExternal}
          disableNativeMemory={disableNativeMemory}
          onChange={(patch) => {
            if (patch.memoryEnabled !== undefined) {
              setMemoryEnabled(patch.memoryEnabled);
            }
            if (patch.memoryIsolateExternal !== undefined) {
              setMemoryIsolateExternal(patch.memoryIsolateExternal);
            }
            if (patch.disableNativeMemory !== undefined) {
              setDisableNativeMemory(patch.disableNativeMemory);
            }
          }}
          fetchMemory={
            agent
              ? () => nodeApi<AgentMemory>(id, `/agents/${agent.id}/memory`)
              : undefined
          }
          saveMemory={
            agent
              ? (body: AgentMemoryUpdate) =>
                  nodeApi<AgentMemory>(
                    id,
                    `/agents/${agent.id}/memory`,
                    body,
                    "PUT",
                  )
              : undefined
          }
          postMemory={
            agent
              ? (subpath: string, body: unknown) =>
                  nodeApi<AgentMemory>(
                    id,
                    `/agents/${agent.id}/memory${subpath}`,
                    body,
                    "POST",
                  )
              : undefined
          }
          className="mt-2"
        />
      </section>

      {/* 2. Work Scope & Remote Project — aligned with Profile Tab */}
      <section className="profile-section" aria-labelledby={`${scopeId}-scope`}>
        <div className="profile-section-head">
          <div className="profile-section-title-group">
            <h3 id={`${scopeId}-scope`} className="profile-section-title">
              工作范围
            </h3>
            {activeProject && (
              <span className="profile-shared-badge">
                <span className="profile-shared-dot" aria-hidden="true" />
                <span>共享项目：{activeProject.name}</span>
              </span>
            )}
          </div>
        </div>

        <div className="profile-panel panel-surface">
          {deviceSelector && (
            <div className="profile-panel-row is-responsive">
              {deviceSelector}
            </div>
          )}
          {hasProjects && (
            <div className="profile-project-band">
              <div className="profile-project-band-left">
                <span className="text-xs font-medium text-muted-foreground">
                  项目归属
                </span>
                <Select
                  value={projectId || "__independent__"}
                  onValueChange={(val) =>
                    setProjectId(val === "__independent__" ? "" : val)
                  }
                >
                  <SelectTrigger
                    aria-label="项目"
                    className="profile-project-select"
                  >
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectGroup>
                      <SelectItem value="__independent__">
                        独立工作目录
                      </SelectItem>
                      {(projects.data ?? []).map((proj) => (
                        <SelectItem key={proj.id} value={proj.id}>
                          共享项目：{proj.name}
                        </SelectItem>
                      ))}
                    </SelectGroup>
                  </SelectContent>
                </Select>
              </div>
            </div>
          )}

          <div className="profile-panel-block">
            {displayRoots.length > 0 && (
              <RadioGroup
                aria-labelledby={`${scopeId}-scope`}
                value={activePrimaryRoot}
                disabled={!!activeProject}
                className="profile-dir-list"
                onValueChange={(rid) => setPrimaryRootId(rid)}
              >
                {displayRoots.map((root) => {
                  const isPrimary = root.id === activePrimaryRoot;
                  return (
                    <div key={root.id} className="profile-dir-row">
                      <RadioGroupItem
                        aria-label={`默认目录 ${root.path}`}
                        value={root.id}
                        disabled={!!activeProject}
                      />
                      <Folder
                        className="size-3.5 shrink-0 text-muted-foreground"
                        aria-hidden="true"
                      />
                      <span
                        className="profile-dir-input truncate font-mono"
                        title={root.path}
                      >
                        {root.path}
                      </span>
                      {isPrimary && (
                        <span className="profile-default-tag">默认</span>
                      )}
                      {!activeProject && (
                        <div className="profile-dir-actions">
                          {hasBrowseRoots && (
                            <Button
                              type="button"
                              variant="ghost"
                              size="icon-xs"
                              aria-label="选择远端目录"
                              title="选择远端目录"
                              onClick={() =>
                                setPickerState({
                                  open: true,
                                  editingRootId: root.id,
                                  initialPath: root.path,
                                })
                              }
                            >
                              <FolderOpen className="size-3.5" />
                            </Button>
                          )}
                          {rootsList.length > 1 && (
                            <Button
                              type="button"
                              variant="ghost"
                              size="icon-xs"
                              className="text-muted-foreground hover:text-destructive"
                              aria-label="移除目录"
                              title="移除目录"
                              onClick={() => removeRoot(root.id)}
                            >
                              <Trash2 className="size-3.5" />
                            </Button>
                          )}
                        </div>
                      )}
                    </div>
                  );
                })}
              </RadioGroup>
            )}

            {!activeProject && (
              <div
                className={cn(
                  "profile-dir-footer",
                  displayRoots.length > 0 && "mt-2.5",
                )}
              >
                <p className="profile-note">
                  {displayRoots.length === 0
                    ? "请选择该远端设备上已开放的工作目录。"
                    : `点击左侧按钮可浏览 ${node.name} 的目录或在线新建子目录。`}
                </p>
                <div className="flex flex-wrap items-center gap-1.5">
                  <Button
                    type="button"
                    size="sm"
                    variant={displayRoots.length === 0 ? "default" : "outline"}
                    disabled={!hasBrowseRoots}
                    onClick={() =>
                      setPickerState({
                        open: true,
                        editingRootId:
                          rootsList.length === 1 ? rootsList[0].id : undefined,
                        initialPath: rootsList[0]?.path,
                      })
                    }
                  >
                    <FolderOpen data-icon="inline-start" />
                    {displayRoots.length === 0 ? "浏览远端目录" : "选择目录"}
                  </Button>
                  {rootsList.length > 0 && hasBrowseRoots && (
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      onClick={() =>
                        setPickerState({
                          open: true,
                          editingRootId: undefined,
                          initialPath: rootsList[0]?.path,
                        })
                      }
                    >
                      <FolderPlus data-icon="inline-start" />
                      添加目录
                    </Button>
                  )}
                </div>
              </div>
            )}

            {!agent &&
              projects.isSuccess &&
              browseRoots.isSuccess &&
              !hasBrowseRoots &&
              !hasProjects && (
                <p className="profile-note mt-2">
                  该设备尚未配置可浏览目录。请在目标设备「远程与设备」添加允许目录，或通过
                  SSH 重新连接以自动初始化。
                </p>
              )}
          </div>
        </div>
      </section>

      {/* 3. Delegations — core top-level section aligned with Profile Tab */}
      <section
        className="profile-section"
        aria-labelledby={`${scopeId}-delegation`}
      >
        <div className="profile-section-head">
          <div className="profile-section-title-group">
            <h3 id={`${scopeId}-delegation`} className="profile-section-title">
              委派协作
            </h3>
          </div>
        </div>
        <div className="profile-panel panel-surface">
          <div className="profile-panel-row is-responsive">
            <div className="profile-row-copy">
              <span className="profile-row-label">委派策略</span>
              <span className="profile-note">
                {(delegationPolicy || "none") === "all"
                  ? `允许自动委派给 ${node.name} 上所有接受委派的 Agent。`
                  : delegationPolicy === "selected"
                    ? "仅允许委派给下方勾选的协作 Agent。"
                    : "默认不主动向其他 Agent 委派子任务。"}
              </span>
            </div>
            <ToggleGroup
              type="single"
              variant="segmented"
              size="sm"
              className="flex-wrap"
              aria-label="委派策略"
              value={delegationPolicy || "none"}
              onValueChange={(v) => {
                if (v === "none" || v === "all" || v === "selected") {
                  setDelegationPolicy(v);
                }
              }}
            >
              <ToggleGroupItem value="none">不允许</ToggleGroupItem>
              <ToggleGroupItem value="all">全部</ToggleGroupItem>
              <ToggleGroupItem value="selected">指定</ToggleGroupItem>
            </ToggleGroup>
          </div>

          {delegationPolicy === "selected" && (
            <div className="profile-panel-block">
              {nodeAgents.filter((a) => a.id !== agent?.id && !a.archived)
                .length === 0 ? (
                <p className="profile-note">
                  {node.name} 上暂无其他可选协作 Agent。
                </p>
              ) : (
                <div className="profile-sub-list">
                  {nodeAgents
                    .filter((a) => a.id !== agent?.id && !a.archived)
                    .map((target) => {
                      const checked = delegations.some(
                        (d) => !d.deviceId && d.agentId === target.id,
                      );
                      return (
                        <div
                          key={target.id}
                          className="profile-delegation profile-collab-row"
                        >
                          <Checkbox
                            id={`${scopeId}-del-${target.id}`}
                            checked={checked}
                            onCheckedChange={(next) =>
                              setDelegations((prev) =>
                                next === true
                                  ? [
                                      ...prev,
                                      { agentId: target.id, confirm: false },
                                    ]
                                  : prev.filter(
                                      (d) =>
                                        d.deviceId || d.agentId !== target.id,
                                    ),
                              )
                            }
                          />
                          <label
                            htmlFor={`${scopeId}-del-${target.id}`}
                            className="profile-collab-label"
                          >
                            <AgentAvatar
                              agent={target}
                              nodeId={id}
                              size="xs"
                            />
                            <span className="truncate font-medium">
                              {target.name}
                            </span>
                          </label>
                        </div>
                      );
                    })}
                </div>
              )}
            </div>
          )}

          {delegationPolicy && delegationPolicy !== "none" && (
            <>
              <div className="profile-panel-row is-responsive">
                <div className="profile-row-copy">
                  <span className="profile-row-label">等待方式</span>
                  <span className="profile-note">
                    控制委派子任务后默认异步继续还是等待结果返回。
                  </span>
                </div>
                <ToggleGroup
                  type="single"
                  variant="segmented"
                  size="sm"
                  aria-label="等待方式"
                  value={delegationWaitMode || "inherit"}
                  onValueChange={(v) => {
                    if (v === "inherit") setDelegationWaitMode("");
                    else if (v === "async" || v === "auto")
                      setDelegationWaitMode(v);
                  }}
                >
                  <ToggleGroupItem value="inherit">跟随默认</ToggleGroupItem>
                  <ToggleGroupItem value="async">异步</ToggleGroupItem>
                  <ToggleGroupItem value="auto">自动</ToggleGroupItem>
                </ToggleGroup>
              </div>
              <div className="profile-panel-row">
                <div className="profile-row-copy">
                  <span className="profile-row-label">最大嵌套深度</span>
                  <span className="profile-note">
                    限制多级委派链条的最大调用层数。
                  </span>
                </div>
                <ToggleGroup
                  type="single"
                  variant="segmented"
                  size="sm"
                  aria-label="最大嵌套深度"
                  value={String(maxDelegationDepth || 1)}
                  onValueChange={(v) => {
                    if (v) setMaxDelegationDepth(Number(v));
                  }}
                >
                  {[1, 2, 3].map((depth) => (
                    <ToggleGroupItem key={depth} value={String(depth)}>
                      {depth}
                    </ToggleGroupItem>
                  ))}
                </ToggleGroup>
              </div>
            </>
          )}

          <div className="profile-panel-row">
            <div className="profile-row-copy">
              <label
                htmlFor={`${scopeId}-accept-delegations`}
                className="profile-row-label cursor-pointer"
              >
                接受其他 Agent 委派
              </label>
              <span className="profile-note">
                开启后，其他 Agent 可将子任务委派给此 Agent 执行。
              </span>
            </div>
            <Switch
              id={`${scopeId}-accept-delegations`}
              size="sm"
              checked={acceptDelegations}
              onCheckedChange={setAcceptDelegations}
            />
          </div>
        </div>
      </section>

      {/* 4. More Options: Skills — aligned with Profile Tab */}
      {!!skills.data?.length && (
        <CreateAgentOptions
          open={moreOptions}
          onOpenChange={setMoreOptions}
          summary={`技能（${enabledSkillCount}/${skills.data.length}）`}
        >
          <section className="profile-section">
            <div className="profile-section-head">
              <div className="profile-section-title-group">
                <h3 className="profile-section-title">技能</h3>
              </div>
            </div>
            <div className="profile-panel panel-surface">
              <div className="profile-panel-block grid gap-2 sm:grid-cols-2">
                {skills.data.map((skill) => {
                  const enabled = isNodeSkillEnabled(skill);
                  const originLabel =
                    (skill.originKind && SKILL_ORIGIN_LABEL[skill.originKind]) ||
                    skill.source ||
                    (skill.autoLoaded ? "自动" : "附加");
                  return (
                    <div
                      key={skill.id}
                      className={cn(
                        "flex items-center justify-between gap-2 rounded-lg border border-(--surface-border) bg-background px-3 py-2 text-[13px]",
                        !enabled && "opacity-60",
                      )}
                    >
                      <div className="flex min-w-0 items-center gap-1.5">
                        <span
                          className="truncate font-mono text-[12.5px]"
                          title={
                            [skill.title || skill.name, skill.description]
                              .filter(Boolean)
                              .join(" · ")
                          }
                        >
                          {skill.name}
                        </span>
                        <Badge
                          variant={skill.autoLoaded ? "secondary" : "outline"}
                          className="h-[18px] shrink-0 px-1.5 text-[10px]"
                        >
                          {originLabel}
                        </Badge>
                      </div>
                      <Switch
                        size="sm"
                        checked={enabled}
                        aria-label={`启停技能 ${skill.name}`}
                        onCheckedChange={(checked) =>
                          toggleNodeSkill(skill, checked)
                        }
                      />
                    </div>
                  );
                })}
              </div>
            </div>
          </section>
        </CreateAgentOptions>
      )}
    </>
  );

  return (
    <div
      className={
        inDialog
          ? "agent-create-form"
          : "profile-form profile-sheet-root mx-auto w-full max-w-3xl p-4"
      }
    >
      <form
        id={formId}
        hidden
        onSubmit={(e) => {
          e.preventDefault();
          if (canSubmit) save.mutate(false);
        }}
      />

      {inDialog && (
        <DialogHeader className="agent-create-header">
          <DialogTitle>{agent ? "编辑 Agent" : "创建 Agent"}</DialogTitle>
          <DialogDescription className="sr-only">
            在 {node.name} 上创建新的远程 Agent
          </DialogDescription>
        </DialogHeader>
      )}

      <div
        className={
          inDialog ? "agent-create-body" : "flex flex-col gap-5"
        }
      >
        {formBody}
      </div>

      <footer
        className={
          inDialog
            ? "profile-actions"
            : "mt-5 flex items-center justify-end gap-2 border-t border-border pt-4"
        }
      >
        {error && <ErrorNotice error={error} />}
        {agent && (
          <Button
            type="button"
            variant="ghost"
            className="mr-auto text-muted-foreground hover:text-destructive"
            disabled={save.isPending || !canManage(node)}
            onClick={() => {
              if (confirm("归档此 Agent？")) save.mutate(true);
            }}
          >
            <Archive data-icon="inline-start" />
            归档
          </Button>
        )}
        {inDialog && (
          <DialogClose asChild>
            <Button type="button" variant="ghost" disabled={save.isPending}>
              取消
            </Button>
          </DialogClose>
        )}
        <Button type="submit" form={formId} disabled={!canSubmit}>
          {save.isPending
            ? "保存中…"
            : agent
              ? "保存修改"
              : "创建 Agent"}
        </Button>
      </footer>

      <RemoteFolderPickerDialog
        open={pickerState.open}
        onOpenChange={(open) => setPickerState((prev) => ({ ...prev, open }))}
        nodeId={id}
        nodeName={node.name}
        initialPath={pickerState.initialPath}
        onConfirm={handleConfirmFolder}
      />
    </div>
  );
}
