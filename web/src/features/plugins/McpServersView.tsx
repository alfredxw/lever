import { useEffect, useMemo, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  AlertCircle,
  ArrowLeft,
  ArrowUpRight,
  ChevronRight,
  Compass,
  Copy,
  Download,
  ExternalLink,
  Globe,
  KeyRound,
  LogOut,
  Pencil,
  Plug,
  Plus,
  RefreshCw,
  RotateCw,
  Search,
  Terminal,
  Trash2,
  Wrench,
  X,
} from "lucide-react";
import { toast } from "sonner";
import { useHost } from "@/api/hostContext";
import type {
  Agent,
  DiscoveredMCPServer,
  MCPOAuthStartResult,
  MCPServer,
  Overview,
  ProviderInfo,
} from "@/api/types.gen";
import { ErrorNotice, Loading } from "@/components/common";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty";
import {
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
  InputGroupInput,
} from "@/components/ui/input-group";
import { Switch } from "@/components/ui/switch";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import { McpServerDialog } from "./McpServerDialog";
import {
  effectiveMcpServerStats,
  effectiveMcpToolLoading,
  formatTokenCount,
  isRemoteMcpTransport,
  isSystemCapabilityMcpId,
  mcpEndpointSummary,
  mcpFallbackDescriptionKey,
  mcpTransportBadge,
  RECOMMENDED_MCP_PRESETS,
  type EffectiveMcpToolLoading,
  type RecommendedMcpPreset,
} from "./mcpPresets";
import {
  cancelMcpOAuth,
  createMcpServer,
  deleteMcpServer,
  discoveredMcpServersQuery,
  importDiscoveredMcpServer,
  logoutMcpOAuth,
  mcpServersQuery,
  probeMcpServer,
  reconnectMcpServer,
  setMcpServerAgentScope,
  setMcpServerDisabledTools,
  setMcpServerEnabled,
  setMcpServerToolLoading,
  startMcpOAuth,
} from "./mcpQuery";

type StatusFilter = "all" | "enabled" | "off";

function formatProbeTime(raw: string): string {
  const date = new Date(raw);
  if (Number.isNaN(date.getTime())) return raw;
  return date.toLocaleString(undefined, {
    month: "numeric",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
  });
}

export function McpServersView({
  agents,
  providers,
  initialServerId,
  onBack,
  onOpenBrowserComputerSettings,
}: {
  agents: Agent[];
  providers: ProviderInfo[];
  initialServerId?: string;
  onBack: () => void;
  onOpenBrowserComputerSettings?: () => void;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const peer = host.isRemote;
  const queryClient = host.client;
  const serversQuery = useQuery(mcpServersQuery);
  const discoveredQuery = useQuery(discoveredMcpServersQuery(!peer, host.id));
  const servers = serversQuery.data ?? [];
  const discovered = discoveredQuery.data ?? [];

  const [selectedId, setSelectedId] = useState<string | null>(
    initialServerId ?? null,
  );
  useEffect(() => {
    if (initialServerId) setSelectedId(initialServerId);
  }, [initialServerId]);

  const [search, setSearch] = useState("");
  const [statusFilter, setStatusFilter] = useState<StatusFilter>("all");
  const [toolSearch, setToolSearch] = useState("");
  const [dialogOpen, setDialogOpen] = useState(false);
  const [editing, setEditing] = useState<MCPServer | undefined>(undefined);
  const [assigningServer, setAssigningServer] = useState<MCPServer | undefined>(
    undefined,
  );
  const [deleting, setDeleting] = useState<MCPServer | null>(null);
  const [probingIds, setProbingIds] = useState<Set<string>>(() => new Set());
  const [reconnectingIds, setReconnectingIds] = useState<Set<string>>(
    () => new Set(),
  );
  const [pendingOAuth, setPendingOAuth] = useState<{
    serverId: string;
    result: MCPOAuthStartResult;
  } | null>(null);
  const [importingKey, setImportingKey] = useState<string | null>(null);
  const [addingPresetId, setAddingPresetId] = useState<string | null>(null);

  const existingIds = useMemo(
    () => new Set(servers.map((s) => s.id)),
    [servers],
  );
  const externalServers = useMemo(
    () => servers.filter((s) => !isSystemCapabilityMcpId(s.id)),
    [servers],
  );
  const importableDiscovered = useMemo(
    () =>
      discovered.filter(
        (d) =>
          !d.alreadyManaged &&
          !existingIds.has(d.suggestedId) &&
          !isSystemCapabilityMcpId(d.suggestedId),
      ),
    [discovered, existingIds],
  );
  const availablePresets = useMemo(
    () =>
      RECOMMENDED_MCP_PRESETS.filter(
        (preset) => !existingIds.has(preset.input.id),
      ),
    [existingIds],
  );
  const activeAgents = useMemo(
    () => agents.filter((a) => !a.archived),
    [agents],
  );
  const providerById = useMemo(
    () => new Map(providers.map((p) => [p.id, p])),
    [providers],
  );
  const selected = useMemo(
    () =>
      selectedId ? servers.find((item) => item.id === selectedId) : undefined,
    [selectedId, servers],
  );

  const agentCountByServer = useMemo(() => {
    const counts = new Map<string, number>();
    for (const agent of activeAgents) {
      for (const id of agent.profile.mcpServers ?? []) {
        counts.set(id, (counts.get(id) ?? 0) + 1);
      }
    }
    return counts;
  }, [activeAgents]);

  const filteredServers = useMemo(() => {
    const q = search.trim().toLowerCase();
    return externalServers.filter((srv) => {
      if (statusFilter === "enabled" && !srv.enabled) return false;
      if (statusFilter === "off" && srv.enabled) return false;
      if (!q) return true;
      const hay = [
        srv.name,
        srv.id,
        srv.description ?? "",
        srv.transport,
        mcpEndpointSummary(srv),
      ]
        .join(" ")
        .toLowerCase();
      return q.split(/\s+/).every((part) => hay.includes(part));
    });
  }, [externalServers, search, statusFilter]);

  const toggleMutation = useMutation({
    mutationFn: ({ id, enabled }: { id: string; enabled: boolean }) =>
      setMcpServerEnabled(id, enabled, queryClient),
    onSuccess: (updated) => {
      queryClient.setQueryData<MCPServer[]>(mcpServersQuery.queryKey, (prev) =>
        prev?.map((item) => (item.id === updated.id ? updated : item)),
      );
      void queryClient.invalidateQueries({ queryKey: mcpServersQuery.queryKey });
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    },
  });

  const scopeMutation = useMutation({
    mutationFn: ({
      id,
      agentScope,
    }: {
      id: string;
      agentScope: "all" | "selected";
    }) => setMcpServerAgentScope(id, agentScope, queryClient),
    onSuccess: (updated) => {
      queryClient.setQueryData<MCPServer[]>(mcpServersQuery.queryKey, (prev) =>
        prev?.map((item) => (item.id === updated.id ? updated : item)),
      );
      void queryClient.invalidateQueries({ queryKey: mcpServersQuery.queryKey });
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    },
  });

  const toolLoadingMutation = useMutation({
    mutationFn: ({
      id,
      toolLoading,
    }: {
      id: string;
      toolLoading: EffectiveMcpToolLoading;
    }) => setMcpServerToolLoading(id, toolLoading, queryClient),
    onSuccess: (updated) => {
      queryClient.setQueryData<MCPServer[]>(mcpServersQuery.queryKey, (prev) =>
        prev?.map((item) => (item.id === updated.id ? updated : item)),
      );
      void queryClient.invalidateQueries({ queryKey: mcpServersQuery.queryKey });
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    },
  });

  const disabledToolsMutation = useMutation({
    mutationFn: ({
      id,
      disabledTools,
    }: {
      id: string;
      disabledTools: string[];
    }) => setMcpServerDisabledTools(id, disabledTools, queryClient),
    onSuccess: (updated) => {
      queryClient.setQueryData<MCPServer[]>(mcpServersQuery.queryKey, (prev) =>
        prev?.map((item) => (item.id === updated.id ? updated : item)),
      );
      void queryClient.invalidateQueries({ queryKey: mcpServersQuery.queryKey });
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    },
  });

  const deleteMutation = useMutation({
    mutationFn: (id: string) => deleteMcpServer(id, queryClient),
    onSuccess: (_, id) => {
      queryClient.setQueryData<MCPServer[]>(mcpServersQuery.queryKey, (prev) =>
        prev?.filter((item) => item.id !== id),
      );
      void queryClient.invalidateQueries({ queryKey: mcpServersQuery.queryKey });
      void queryClient.invalidateQueries({ queryKey: ["mcp-servers-discover"] });
      void queryClient.invalidateQueries({ queryKey: ["overview"] });
      if (selectedId === id) setSelectedId(null);
      setDeleting(null);
      toast.success(t("mcp.toast.deleted"));
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    },
  });

  const probeMutation = useMutation({
    mutationFn: (id: string) => probeMcpServer(id, queryClient),
    onMutate: (id) => {
      setProbingIds((prev) => new Set(prev).add(id));
    },
    onSuccess: (updated) => {
      queryClient.setQueryData<MCPServer[]>(mcpServersQuery.queryKey, (prev) =>
        prev?.map((item) => (item.id === updated.id ? updated : item)),
      );
      if (updated.probe?.ok) {
        toast.success(
          t("mcp.toast.probeOk", {
            name: updated.name,
            count: updated.probe.toolCount,
          }),
        );
      } else if (updated.probe?.error) {
        toast.error(updated.probe.error);
      }
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    },
    onSettled: (_, __, id) => {
      setProbingIds((prev) => {
        const next = new Set(prev);
        next.delete(id);
        return next;
      });
    },
  });

  const reconnectMutation = useMutation({
    mutationFn: (id: string) => reconnectMcpServer(id, queryClient),
    onMutate: (id) => {
      setReconnectingIds((prev) => new Set(prev).add(id));
    },
    onSuccess: (updated) => {
      queryClient.setQueryData<MCPServer[]>(mcpServersQuery.queryKey, (prev) =>
        prev?.map((item) => (item.id === updated.id ? updated : item)),
      );
      toast.success(t("mcp.toast.reconnected", { name: updated.name }));
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t("common.error"));
      void queryClient.invalidateQueries({ queryKey: mcpServersQuery.queryKey });
    },
    onSettled: (_, __, id) => {
      setReconnectingIds((prev) => {
        const next = new Set(prev);
        next.delete(id);
        return next;
      });
    },
  });

  const startOAuthMutation = useMutation({
    mutationFn: (id: string) => startMcpOAuth(id, true, queryClient),
    onSuccess: (res, id) => {
      setPendingOAuth({ serverId: id, result: res });
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    },
  });

  const cancelOAuthMutation = useMutation({
    mutationFn: (id: string) => cancelMcpOAuth(id, queryClient),
    onSuccess: () => {
      setPendingOAuth(null);
    },
  });

  const logoutOAuthMutation = useMutation({
    mutationFn: (id: string) => logoutMcpOAuth(id, queryClient),
    onSuccess: (updated) => {
      queryClient.setQueryData<MCPServer[]>(mcpServersQuery.queryKey, (prev) =>
        prev?.map((item) => (item.id === updated.id ? updated : item)),
      );
      setPendingOAuth((cur) => (cur?.serverId === updated.id ? null : cur));
      toast.success(t("mcp.oauth.signedOut"));
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    },
  });

  useEffect(() => {
    if (!pendingOAuth) return;
    const srv = servers.find((s) => s.id === pendingOAuth.serverId);
    if (srv?.authStatus === "authenticated") {
      setPendingOAuth(null);
    }
  }, [pendingOAuth, servers]);

  const importMutation = useMutation({
    mutationFn: (item: DiscoveredMCPServer) =>
      importDiscoveredMcpServer(
        {
          source: item.source,
          key: item.key,
          id: item.suggestedId,
          name: item.name,
        },
        queryClient,
      ),
    onMutate: (item) => {
      setImportingKey(`${item.source}:${item.key}`);
    },
    onSuccess: (saved) => {
      queryClient.setQueryData<MCPServer[]>(mcpServersQuery.queryKey, (prev) =>
        prev ? [...prev, saved] : [saved],
      );
      void queryClient.invalidateQueries({ queryKey: mcpServersQuery.queryKey });
      void queryClient.invalidateQueries({ queryKey: ["mcp-servers-discover"] });
      toast.success(t("mcp.toast.created", { name: saved.name }));
      if (activeAgents.length > 0) {
        setEditing(undefined);
        setAssigningServer(saved);
        setDialogOpen(true);
      } else {
        setSelectedId(saved.id);
      }
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    },
    onSettled: () => {
      setImportingKey(null);
    },
  });

  const addPresetMutation = useMutation({
    mutationFn: (preset: RecommendedMcpPreset) =>
      createMcpServer(
        {
          ...preset.input,
          description: t(preset.descriptionKey),
        },
        queryClient,
      ),
    onMutate: (preset) => {
      setAddingPresetId(preset.input.id);
    },
    onSuccess: (saved) => {
      queryClient.setQueryData<MCPServer[]>(mcpServersQuery.queryKey, (prev) =>
        prev ? [...prev, saved] : [saved],
      );
      void queryClient.invalidateQueries({ queryKey: mcpServersQuery.queryKey });
      toast.success(t("mcp.toast.created", { name: saved.name }));
      if (activeAgents.length > 0) {
        setEditing(undefined);
        setAssigningServer(saved);
        setDialogOpen(true);
      } else {
        setSelectedId(saved.id);
      }
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    },
    onSettled: () => {
      setAddingPresetId(null);
    },
  });

  const toggleAgentMutation = useMutation({
    mutationFn: ({
      agent,
      serverId,
      enabled,
    }: {
      agent: Agent;
      serverId: string;
      enabled: boolean;
    }) => {
      const current = agent.profile.mcpServers ?? [];
      const next = enabled
        ? current.includes(serverId)
          ? current
          : [...current, serverId]
        : current.filter((item) => item !== serverId);
      return host.api<Agent>(
        `/agents/${encodeURIComponent(agent.id)}`,
        {
          ...agent,
          profile: {
            ...agent.profile,
            mcpServers: next.length ? next : undefined,
          },
        },
        "PUT",
      );
    },
    onSuccess: async (saved) => {
      await queryClient.cancelQueries({ queryKey: ["overview"] });
      queryClient.setQueryData<Overview>(
        ["overview"],
        (data) =>
          data && {
            ...data,
            agents: data.agents.map((item) =>
              item.id === saved.id ? saved : item,
            ),
          },
      );
      void queryClient.invalidateQueries({ queryKey: ["overview"] });
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    },
  });

  function openAddDialog() {
    setEditing(undefined);
    setAssigningServer(undefined);
    setDialogOpen(true);
  }

  function openEditDialog(server: MCPServer) {
    setEditing(server);
    setAssigningServer(undefined);
    setDialogOpen(true);
  }

  function serverDescription(server: MCPServer): string {
    if (server.description?.trim()) return server.description.trim();
    const fallbackKey = mcpFallbackDescriptionKey(server.id);
    if (fallbackKey) return t(fallbackKey);
    return mcpEndpointSummary(server);
  }

  if (selected) {
    const isProbing = probingIds.has(selected.id);
    const isReconnecting = reconnectingIds.has(selected.id);
    const isSystem = isSystemCapabilityMcpId(selected.id);
    const isRemote = isRemoteMcpTransport(selected.transport);
    const showOAuthBar =
      isRemote &&
      (selected.authMode === "oauth" ||
        selected.authStatus === "authenticated" ||
        selected.authStatus === "needs_auth" ||
        selected.authStatus === "expired" ||
        selected.runtimeStatus === "needs_auth" ||
        selected.probe?.authRequired);
    const activeOAuthFlow =
      pendingOAuth?.serverId === selected.id ? pendingOAuth.result : null;
    const transportLabel =
      selected.transport === "http"
        ? t("mcp.transport.http")
        : selected.transport === "sse"
          ? t("mcp.transport.sse")
          : t("mcp.transport.stdio");
    const plainEntries = Object.entries(
      (isRemote ? selected.headers : selected.env) ?? {},
    ).sort(([a], [b]) => a.localeCompare(b));
    const secretKeys = (
      (isRemote ? selected.secretHeaderKeys : selected.secretEnvKeys) ?? []
    )
      .slice()
      .sort();
    const probe = selected.probe;
    const toolLoadingMode = effectiveMcpToolLoading(selected);
    const serverStats = effectiveMcpServerStats(selected);
    const disabledToolSet = new Set(selected.disabledTools ?? []);
    const tq = toolSearch.trim().toLowerCase();
    const visibleTools = (probe?.tools ?? []).filter(
      (tool) =>
        !tq ||
        tool.name.toLowerCase().includes(tq) ||
        (tool.description ?? "").toLowerCase().includes(tq),
    );
    const toggleSingleTool = (toolName: string, enabled: boolean) => {
      const next = new Set(selected.disabledTools ?? []);
      if (enabled) next.delete(toolName);
      else next.add(toolName);
      disabledToolsMutation.mutate({
        id: selected.id,
        disabledTools: Array.from(next).sort(),
      });
    };

    return (
      <>
        <article className="plugins-detail">
          <div className="plugins-detail-topline">
            <Button
              variant="ghost"
              size="sm"
              className="plugins-back"
              onClick={() => {
                setSelectedId(null);
                setToolSearch("");
              }}
            >
              <ArrowLeft data-icon="inline-start" />
              {t("mcp.title")}
            </Button>
            <div className="flex items-center gap-2">
              {isSystem && onOpenBrowserComputerSettings && (
                <Button
                  variant="ghost"
                  size="xs"
                  onClick={onOpenBrowserComputerSettings}
                >
                  {t("plugins.openSettings")}
                  <ArrowUpRight data-icon="inline-end" />
                </Button>
              )}
              <span className="plugin-origin-pill">{transportLabel}</span>
            </div>
          </div>

          <div className="plugins-title">
            <div className="plugins-detail-identity">
              <span className="plugin-icon">
                {isRemote ? (
                  <Globe className="size-6 text-muted-foreground" />
                ) : (
                  <Terminal className="size-6 text-muted-foreground" />
                )}
              </span>
              <div className="min-w-0">
                <div className="plugins-detail-name">
                  <h2>{selected.name}</h2>
                  <Badge variant="outline" className="font-mono text-xs">
                    {selected.id}
                  </Badge>
                </div>
                <p className="mt-0.5 text-xs text-muted-foreground">
                  {serverDescription(selected)}
                </p>
              </div>
            </div>
            <div className="flex shrink-0 flex-wrap items-center gap-2">
              <Button
                size="sm"
                variant="outline"
                disabled={isProbing}
                onClick={() => probeMutation.mutate(selected.id)}
              >
                <RefreshCw
                  data-icon="inline-start"
                  className={isProbing ? "animate-spin" : undefined}
                />
                {t(isProbing ? "mcp.probing" : "mcp.probe")}
              </Button>
              {(selected.runtimeStatus === "backoff" ||
                selected.runtimeStatus === "ready" ||
                (probe && !probe.ok)) && (
                <Button
                  size="sm"
                  variant="outline"
                  disabled={isReconnecting}
                  onClick={() => reconnectMutation.mutate(selected.id)}
                >
                  <RotateCw
                    data-icon="inline-start"
                    className={isReconnecting ? "animate-spin" : undefined}
                  />
                  {t(isReconnecting ? "mcp.reconnecting" : "mcp.reconnect")}
                </Button>
              )}
              {!peer && (
                <>
                  <Button
                    size="sm"
                    variant="outline"
                    onClick={() => openEditDialog(selected)}
                  >
                    <Pencil data-icon="inline-start" />
                    {t("common.edit")}
                  </Button>
                  <Button
                    size="icon-sm"
                    variant="ghost"
                    aria-label={t("common.delete")}
                    title={t("common.delete")}
                    onClick={() => setDeleting(selected)}
                  >
                    <Trash2 />
                  </Button>
                </>
              )}
              <Switch
                aria-label={t("mcp.toggleServer", { name: selected.name })}
                checked={selected.enabled}
                disabled={toggleMutation.isPending}
                onCheckedChange={(enabled) =>
                  toggleMutation.mutate({ id: selected.id, enabled })
                }
              />
            </div>
          </div>

          <div className="mt-6 flex flex-col gap-6">
            <section className="flex flex-col gap-2">
              <h3 className="text-sm font-semibold">
                {t("mcp.detail.connection")}
              </h3>
              <div className="panel-surface divide-y divide-border overflow-hidden rounded-lg text-[13px]">
                <div className="flex flex-wrap items-center justify-between gap-2 px-4 py-2.5">
                  <span className="text-muted-foreground">
                    {t("mcp.form.transport")}
                  </span>
                  <span>{transportLabel}</span>
                </div>
                <div className="flex flex-wrap items-start justify-between gap-2 px-4 py-2.5">
                  <span className="text-muted-foreground">
                    {t(isRemote ? "mcp.form.url" : "mcp.form.command")}
                  </span>
                  <span className="max-w-full break-all text-end font-mono text-xs">
                    {mcpEndpointSummary(selected)}
                  </span>
                </div>
                {!isRemote && (
                  <div className="flex flex-wrap items-center justify-between gap-2 px-4 py-2.5">
                    <span className="text-muted-foreground">
                      {t("mcp.detail.isolation")}
                    </span>
                    <span>
                      {t(
                        selected.isolation === "workspace"
                          ? "mcp.form.isolationWorkspace"
                          : "mcp.form.isolationShared",
                      )}
                    </span>
                  </div>
                )}
                <div className="flex flex-col gap-1.5 px-4 py-2.5">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <span className="text-muted-foreground">
                      {t("mcp.toolLoading.label")}
                    </span>
                    <ToggleGroup
                      type="single"
                      variant="segmented"
                      required
                      size="sm"
                      aria-label={t("mcp.toolLoading.label")}
                      value={toolLoadingMode}
                      disabled={toolLoadingMutation.isPending}
                      onValueChange={(value) => {
                        if (
                          (value === "auto" ||
                            value === "direct" ||
                            value === "on_demand") &&
                          value !== toolLoadingMode
                        ) {
                          toolLoadingMutation.mutate({
                            id: selected.id,
                            toolLoading: value,
                          });
                        }
                      }}
                    >
                      <ToggleGroupItem value="auto">
                        {t("mcp.toolLoading.auto")}
                      </ToggleGroupItem>
                      <ToggleGroupItem value="direct">
                        {t("mcp.toolLoading.direct")}
                      </ToggleGroupItem>
                      <ToggleGroupItem value="on_demand">
                        {t("mcp.toolLoading.onDemand")}
                      </ToggleGroupItem>
                    </ToggleGroup>
                  </div>
                  <p className="text-xs text-muted-foreground">
                    {t(
                      toolLoadingMode === "direct"
                        ? "mcp.toolLoading.directDesc"
                        : toolLoadingMode === "on_demand"
                          ? "mcp.toolLoading.onDemandDesc"
                          : selected.cuaCliPreferred
                            ? "mcp.toolLoading.cuaAutoDesc"
                            : "mcp.toolLoading.autoDesc",
                    )}
                  </p>
                </div>
                {((selected.runtimeStatus &&
                  selected.runtimeStatus !== "idle") ||
                  selected.schemaCached) && (
                  <div className="flex flex-wrap items-center justify-between gap-2 px-4 py-2.5">
                    <span className="text-muted-foreground">
                      {t("mcp.detail.runtimeStatus")}
                    </span>
                    <span className="text-xs">
                      {selected.runtimeStatus &&
                      selected.runtimeStatus !== "idle"
                        ? t(`mcp.runtime.${selected.runtimeStatus}`)
                        : t("mcp.runtime.cachedLazy")}
                    </span>
                  </div>
                )}
                {showOAuthBar && (
                  <div className="flex flex-col gap-2.5 px-4 py-3">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <span className="text-muted-foreground">
                        {t("mcp.detail.auth")}
                      </span>
                      <div className="flex flex-wrap items-center gap-2">
                        <Badge
                          variant={
                            selected.authStatus === "authenticated"
                              ? "secondary"
                              : "outline"
                          }
                          className="text-xs"
                        >
                          {selected.authStatus === "authenticated"
                            ? t("mcp.oauth.authenticated")
                            : selected.authStatus === "expired"
                              ? t("mcp.oauth.expired")
                              : t("mcp.oauth.needsAuth")}
                        </Badge>
                        {!peer && (
                          <Button
                            size="xs"
                            variant={
                              selected.authStatus === "authenticated"
                                ? "outline"
                                : "default"
                            }
                            disabled={startOAuthMutation.isPending}
                            onClick={() =>
                              startOAuthMutation.mutate(selected.id)
                            }
                          >
                            <ExternalLink data-icon="inline-start" />
                            {t(
                              selected.authStatus === "authenticated"
                                ? "mcp.oauth.reauthorize"
                                : "mcp.oauth.signIn",
                            )}
                          </Button>
                        )}
                        {selected.authStatus === "authenticated" && (
                          <Button
                            size="xs"
                            variant="ghost"
                            disabled={logoutOAuthMutation.isPending}
                            onClick={() =>
                              logoutOAuthMutation.mutate(selected.id)
                            }
                          >
                            <LogOut data-icon="inline-start" />
                            {t("mcp.oauth.signOut")}
                          </Button>
                        )}
                      </div>
                    </div>
                    {peer && selected.authStatus !== "authenticated" && (
                      <p className="text-xs text-muted-foreground">
                        {t("mcp.oauth.remoteHostOnly")}
                      </p>
                    )}
                    {activeOAuthFlow && (
                      <div className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-border bg-background px-3 py-2 text-xs">
                        <span className="text-muted-foreground">
                          {t("mcp.oauth.waiting")}
                        </span>
                        <div className="flex items-center gap-1.5">
                          <Button
                            type="button"
                            size="xs"
                            variant="outline"
                            onClick={() => {
                              void navigator.clipboard.writeText(
                                activeOAuthFlow.authorizeUrl,
                              );
                              toast.success(t("mcp.oauth.copied"));
                            }}
                          >
                            <Copy data-icon="inline-start" />
                            {t("mcp.oauth.copyLink")}
                          </Button>
                          <Button
                            type="button"
                            size="xs"
                            variant="ghost"
                            disabled={cancelOAuthMutation.isPending}
                            onClick={() =>
                              cancelOAuthMutation.mutate(selected.id)
                            }
                          >
                            {t("mcp.oauth.cancel")}
                          </Button>
                        </div>
                      </div>
                    )}
                  </div>
                )}
                {plainEntries.map(([key, value]) => (
                  <div
                    key={`plain:${key}`}
                    className="flex flex-wrap items-center justify-between gap-2 px-4 py-2.5"
                  >
                    <span className="font-mono text-xs text-muted-foreground">
                      {key}
                    </span>
                    <span className="max-w-full break-all font-mono text-xs">
                      {value}
                    </span>
                  </div>
                ))}
                {secretKeys.map((key) => (
                  <div
                    key={`secret:${key}`}
                    className="flex flex-wrap items-center justify-between gap-2 px-4 py-2.5"
                  >
                    <span className="flex items-center gap-1.5 font-mono text-xs text-muted-foreground">
                      <KeyRound className="size-3" />
                      {key}
                    </span>
                    <span className="text-xs text-muted-foreground">
                      {t("mcp.detail.secretStored")}
                    </span>
                  </div>
                ))}
              </div>
              <p className="text-xs text-muted-foreground">
                {t("mcp.detail.bridgeNote")}
              </p>
            </section>

            <section className="flex flex-col gap-2">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <h3 className="text-sm font-semibold">
                  {t("mcp.detail.tools")}
                </h3>
                <div className="flex flex-wrap items-center gap-2">
                  {probe?.ok && disabledToolSet.size > 0 && (
                    <Button
                      size="xs"
                      variant="ghost"
                      disabled={disabledToolsMutation.isPending}
                      onClick={() =>
                        disabledToolsMutation.mutate({
                          id: selected.id,
                          disabledTools: [],
                        })
                      }
                    >
                      {t("mcp.detail.enableAllTools")}
                    </Button>
                  )}
                  {probe && (
                    <span className="text-xs text-muted-foreground tabular-nums">
                      {probe.ok
                        ? serverStats.disabledCount > 0
                          ? t("mcp.detail.toolsEnabledSummary", {
                              enabled: serverStats.enabledTools,
                              total: serverStats.totalTools,
                              tokens: formatTokenCount(
                                serverStats.effectiveTokens,
                              ),
                              time: formatProbeTime(probe.probedAt),
                            })
                          : t("mcp.probeSummary", {
                              count: probe.toolCount,
                              tokens: formatTokenCount(probe.estimatedTokens),
                              time: formatProbeTime(probe.probedAt),
                            })
                        : t("mcp.probeFailedAt", {
                            time: formatProbeTime(probe.probedAt),
                          })}
                    </span>
                  )}
                </div>
              </div>
              <div className="panel-surface overflow-hidden rounded-lg">
                {!probe ? (
                  <div className="flex flex-wrap items-center justify-between gap-3 px-4 py-3 text-xs text-muted-foreground">
                    <span>{t("mcp.detail.notProbed")}</span>
                    <Button
                      size="xs"
                      variant="outline"
                      disabled={isProbing}
                      onClick={() => probeMutation.mutate(selected.id)}
                    >
                      <RefreshCw
                        data-icon="inline-start"
                        className={isProbing ? "animate-spin" : undefined}
                      />
                      {t("mcp.probeNow")}
                    </Button>
                  </div>
                ) : !probe.ok ? (
                  <div className="flex items-start gap-2 px-4 py-3 text-xs text-destructive">
                    <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
                    <span className="break-all">{probe.error}</span>
                  </div>
                ) : (
                  <>
                    {(probe.tools?.length ?? 0) > 6 && (
                      <div className="border-b border-border px-3 py-2">
                        <InputGroup className="h-8">
                          <InputGroupAddon>
                            <Search />
                          </InputGroupAddon>
                          <InputGroupInput
                            type="search"
                            value={toolSearch}
                            placeholder={t("mcp.detail.searchTools")}
                            onChange={(e) => setToolSearch(e.target.value)}
                          />
                          {toolSearch && (
                            <InputGroupAddon align="inline-end">
                              <InputGroupButton
                                size="icon-xs"
                                aria-label={t("plugins.clearSearch")}
                                onClick={() => setToolSearch("")}
                              >
                                <X />
                              </InputGroupButton>
                            </InputGroupAddon>
                          )}
                        </InputGroup>
                      </div>
                    )}
                    {visibleTools.length === 0 ? (
                      <p className="px-4 py-3 text-xs text-muted-foreground">
                        {t("mcp.detail.noTools")}
                      </p>
                    ) : (
                      <div className="max-h-72 divide-y divide-border overflow-y-auto">
                        {visibleTools.map((tool) => {
                          const toolEnabled = !disabledToolSet.has(tool.name);
                          return (
                            <div
                              key={tool.name}
                              className="flex items-start justify-between gap-3 px-4 py-2.5"
                            >
                              <div
                                className={
                                  toolEnabled
                                    ? "min-w-0 flex-1"
                                    : "min-w-0 flex-1 opacity-55"
                                }
                              >
                                <div className="flex items-center gap-1.5 font-mono text-xs font-medium">
                                  <Wrench className="size-3 shrink-0 text-muted-foreground" />
                                  <span className="truncate">{tool.name}</span>
                                  {tool.readOnly && (
                                    <Badge
                                      variant="secondary"
                                      className="font-sans text-[10px] font-normal"
                                    >
                                      {t("mcp.toolReadOnly")}
                                    </Badge>
                                  )}
                                </div>
                                {tool.description && (
                                  <p className="mt-0.5 text-xs text-muted-foreground">
                                    {tool.description}
                                  </p>
                                )}
                              </div>
                              <div className="flex shrink-0 items-center gap-3 pt-0.5">
                                {tool.tokens ? (
                                  <span className="font-mono text-[11px] text-muted-foreground tabular-nums">
                                    {formatTokenCount(tool.tokens)}
                                  </span>
                                ) : null}
                                <Switch
                                  size="sm"
                                  aria-label={t("mcp.detail.toggleTool", {
                                    name: tool.name,
                                  })}
                                  checked={toolEnabled}
                                  disabled={disabledToolsMutation.isPending}
                                  onCheckedChange={(checked) =>
                                    toggleSingleTool(tool.name, checked)
                                  }
                                />
                              </div>
                            </div>
                          );
                        })}
                      </div>
                    )}
                  </>
                )}
              </div>
              {probe?.ok &&
                !selected.cuaCliPreferred &&
                serverStats.effectiveTokens >= 4000 && (
                  <p className="text-xs text-muted-foreground">
                    {t(
                      toolLoadingMode === "direct"
                        ? "mcp.detail.tokenBudgetHint"
                        : "mcp.detail.toolLoadingAutoHint",
                    )}
                  </p>
                )}
            </section>

            <section className="flex flex-col gap-2">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2">
                  <h3 className="text-sm font-semibold">
                    {t("mcp.detail.agents")}
                  </h3>
                  <span className="text-xs text-muted-foreground tabular-nums">
                    {selected.agentScope === "all"
                      ? t("automation.agentScope.all")
                      : t("mcp.agentCount", {
                          count: agentCountByServer.get(selected.id) ?? 0,
                        })}
                  </span>
                </div>
                <ToggleGroup
                  type="single"
                  variant="segmented"
                  size="sm"
                  aria-label={t("automation.agentScope.title")}
                  value={selected.agentScope === "all" ? "all" : "selected"}
                  disabled={scopeMutation.isPending}
                  onValueChange={(value) => {
                    if (
                      (value === "all" || value === "selected") &&
                      value !==
                        (selected.agentScope === "all" ? "all" : "selected")
                    ) {
                      scopeMutation.mutate({
                        id: selected.id,
                        agentScope: value,
                      });
                    }
                  }}
                >
                  <ToggleGroupItem value="all">
                    {t("automation.agentScope.all")}
                  </ToggleGroupItem>
                  <ToggleGroupItem value="selected">
                    {t("automation.agentScope.selected")}
                  </ToggleGroupItem>
                </ToggleGroup>
              </div>
              {selected.agentScope === "all" ? (
                <div className="panel-surface rounded-lg px-4 py-3 text-xs leading-relaxed text-muted-foreground">
                  {t("automation.agentScope.allDesc")}
                </div>
              ) : activeAgents.length === 0 ? (
                <p className="text-xs text-muted-foreground">
                  {t("mcp.detail.noAgents")}
                </p>
              ) : (
                <div className="panel-surface divide-y divide-border overflow-hidden rounded-lg">
                  {activeAgents.map((agent) => {
                    const checked = (agent.profile.mcpServers ?? []).includes(
                      selected.id,
                    );
                    const runtime = providerById.get(agent.profile.provider);
                    const mcpSupported = !runtime || runtime.capabilities.mcp;
                    const rowPending =
                      toggleAgentMutation.isPending &&
                      toggleAgentMutation.variables?.agent.id === agent.id;
                    return (
                      <div
                        key={agent.id}
                        className="flex items-center justify-between gap-3 px-4 py-2.5"
                      >
                        <div className="flex min-w-0 flex-1 items-center gap-2.5">
                          <AgentAvatar agent={agent} size="sm" />
                          <div className="min-w-0 flex-1">
                            <div className="truncate text-[13px] font-medium">
                              {agent.name}
                            </div>
                            <div className="truncate text-xs text-muted-foreground">
                              {runtime?.name ?? agent.profile.provider}
                              {!mcpSupported &&
                                ` · ${t("mcp.runtimeUnsupported")}`}
                            </div>
                          </div>
                        </div>
                        <Switch
                          size="sm"
                          aria-label={t("mcp.toggleAgent", {
                            agent: agent.name,
                            server: selected.name,
                          })}
                          checked={checked}
                          disabled={rowPending || !mcpSupported}
                          onCheckedChange={(enabled) =>
                            toggleAgentMutation.mutate({
                              agent,
                              serverId: selected.id,
                              enabled,
                            })
                          }
                        />
                      </div>
                    );
                  })}
                </div>
              )}
              <p className="text-xs text-muted-foreground">
                {t("mcp.detail.nextTurnHint")}
              </p>
            </section>
          </div>
        </article>

        <McpServerDialog
          open={dialogOpen}
          onOpenChange={(next) => {
            setDialogOpen(next);
            if (!next) setAssigningServer(undefined);
          }}
          editing={editing}
          initialAssignServer={assigningServer}
          existingIds={existingIds}
          agents={agents}
          providers={providers}
        />

        <DeleteMcpDialog
          server={deleting}
          agentCount={deleting ? (agentCountByServer.get(deleting.id) ?? 0) : 0}
          pending={deleteMutation.isPending}
          onOpenChange={(open) => !open && setDeleting(null)}
          onConfirm={() => deleting && deleteMutation.mutate(deleting.id)}
        />
      </>
    );
  }

  return (
    <>
      <section className="plugins-library" aria-labelledby="mcp-servers-title">
        <div className="plugins-detail-topline">
          <Button
            variant="ghost"
            size="sm"
            className="plugins-back"
            onClick={onBack}
          >
            <ArrowLeft data-icon="inline-start" />
            {t("plugins.back")}
          </Button>
        </div>

        <header className="plugins-library-heading">
          <div className="min-w-0 flex-1">
            <div className="flex min-w-0 flex-wrap items-baseline gap-x-3 gap-y-1">
              <h2 id="mcp-servers-title">{t("mcp.title")}</h2>
              <div className="plugins-results tabular-nums" role="status">
                {t("mcp.count", { count: filteredServers.length })}
              </div>
            </div>
            <p className="plugins-library-subtitle">{t("mcp.subtitle")}</p>
          </div>

          <div className="plugins-overview-actions">
            <ToggleGroup
              type="single"
              variant="segmented"
              size="sm"
              className="flex-wrap"
              aria-label={t("plugins.filterStatus")}
              value={statusFilter}
              onValueChange={(value) => {
                if (value === "all" || value === "enabled" || value === "off") {
                  setStatusFilter(value);
                }
              }}
            >
              <ToggleGroupItem value="all">
                {t("plugins.filter.all")}
              </ToggleGroupItem>
              <ToggleGroupItem value="enabled">
                {t("plugins.filter.enabled")}
              </ToggleGroupItem>
              <ToggleGroupItem value="off">
                {t("plugins.filter.off")}
              </ToggleGroupItem>
            </ToggleGroup>
            {!peer && (
              <Button size="sm" onClick={openAddDialog}>
                <Plus data-icon="inline-start" />
                {t("mcp.add")}
              </Button>
            )}
          </div>
        </header>

        {externalServers.length > 0 && (
          <div className="max-w-xs">
            <InputGroup className="h-8">
              <InputGroupAddon>
                <Search />
              </InputGroupAddon>
              <InputGroupInput
                type="search"
                value={search}
                placeholder={t("mcp.searchPlaceholder")}
                onChange={(e) => setSearch(e.target.value)}
              />
              {search && (
                <InputGroupAddon align="inline-end">
                  <InputGroupButton
                    size="icon-xs"
                    aria-label={t("plugins.clearSearch")}
                    onClick={() => setSearch("")}
                  >
                    <X />
                  </InputGroupButton>
                </InputGroupAddon>
              )}
            </InputGroup>
          </div>
        )}

        {serversQuery.error && (
          <ErrorNotice
            error={serversQuery.error}
            retry={() => void serversQuery.refetch()}
          />
        )}

        {serversQuery.isPending ? (
          <Loading />
        ) : externalServers.length > 0 && filteredServers.length === 0 ? (
          <Empty className="py-10">
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <Plug />
              </EmptyMedia>
              <EmptyTitle>{t("mcp.emptyFilteredTitle")}</EmptyTitle>
              <EmptyDescription>{t("mcp.emptyFilteredDesc")}</EmptyDescription>
            </EmptyHeader>
            <Button
              size="sm"
              variant="outline"
              onClick={() => {
                setSearch("");
                setStatusFilter("all");
              }}
            >
              {t("plugins.resetFilters")}
            </Button>
          </Empty>
        ) : (
          <div className="flex flex-col gap-6">
            <section className="flex flex-col gap-2">
              <div className="plugins-group-heading">
                <Plug size={15} aria-hidden="true" />
                <h3>{t("mcp.sectionConnected")}</h3>
                <span className="tabular-nums">{filteredServers.length}</span>
              </div>
              {filteredServers.length === 0 &&
              importableDiscovered.length === 0 ? (
                <Empty className="py-12">
                  <EmptyHeader>
                    <EmptyMedia variant="icon">
                      <Plug />
                    </EmptyMedia>
                    <EmptyTitle>{t("mcp.emptyTitle")}</EmptyTitle>
                    <EmptyDescription>{t("mcp.emptyDesc")}</EmptyDescription>
                  </EmptyHeader>
                  {!peer && (
                    <Button size="sm" onClick={openAddDialog}>
                      <Plus data-icon="inline-start" />
                      {t("mcp.addFirst")}
                    </Button>
                  )}
                </Empty>
              ) : (
                <div className="plugins-grid">
                  {filteredServers.map((srv) => {
                    const count = agentCountByServer.get(srv.id) ?? 0;
                    const needsAuth =
                      srv.authStatus === "needs_auth" ||
                      srv.authStatus === "expired" ||
                      srv.runtimeStatus === "needs_auth" ||
                      srv.probe?.authRequired;
                    const isBackoff = srv.runtimeStatus === "backoff";
                    const tone = !srv.enabled
                      ? "muted"
                      : needsAuth || isBackoff
                        ? "attention"
                        : srv.probe?.ok
                          ? "positive"
                          : srv.probe && !srv.probe.ok
                            ? "error"
                            : "muted";
                    const cardStats = effectiveMcpServerStats(srv);
                    const statusLabel = !srv.enabled
                      ? t("plugins.off")
                      : needsAuth
                        ? t("mcp.oauth.needsAuth")
                        : isBackoff
                          ? t("mcp.runtime.backoff")
                          : cardStats.known
                            ? t("mcp.toolCountTokens", {
                                count: cardStats.enabledTools,
                                tokens: formatTokenCount(
                                  cardStats.effectiveTokens,
                                ),
                              })
                            : srv.probe && !srv.probe.ok
                              ? t("mcp.probeErrorBadge")
                              : t("mcp.notProbedShort");
                    const desc = serverDescription(srv);
                    const isMonoDesc = !srv.description?.trim();
                    return (
                      <div
                        key={srv.id}
                        className="plugin-card"
                        data-enabled={srv.enabled}
                        role="group"
                        aria-label={srv.name}
                      >
                        <div className="plugin-card-top">
                          <span className="plugin-card-mark">
                            {isRemoteMcpTransport(srv.transport) ? (
                              <Globe className="size-4" aria-hidden="true" />
                            ) : (
                              <Terminal className="size-4" aria-hidden="true" />
                            )}
                          </span>
                          <div className="plugin-card-copy">
                            <div className="plugin-card-title">
                              <Button
                                variant="ghost"
                                className="plugin-card-open"
                                title={srv.name}
                                aria-label={t("mcp.openDetail", {
                                  name: srv.name,
                                })}
                                onClick={() => setSelectedId(srv.id)}
                              >
                                <span className="truncate">{srv.name}</span>
                              </Button>
                              <span className="plugin-origin-pill">
                                {mcpTransportBadge(srv.transport)}
                              </span>
                            </div>
                            <p
                              className={`plugin-card-description line-clamp-2 ${isMonoDesc ? "font-mono text-[11px]" : ""}`}
                              title={mcpEndpointSummary(srv)}
                            >
                              {desc}
                            </p>
                          </div>
                          <div className="plugin-card-switch">
                            <Switch
                              size="sm"
                              aria-label={t("mcp.toggleServer", {
                                name: srv.name,
                              })}
                              checked={srv.enabled}
                              disabled={toggleMutation.isPending}
                              onCheckedChange={(enabled) =>
                                toggleMutation.mutate({ id: srv.id, enabled })
                              }
                            />
                          </div>
                        </div>
                        <div className="plugin-card-strip">
                          <div
                            className="plugin-card-meta"
                            title={`${statusLabel} · ${srv.agentScope === "all" ? t("automation.agentScope.all") : t("mcp.agentCount", { count })}`}
                          >
                            <span
                              className="plugins-status-dot"
                              data-tone={tone}
                              aria-hidden="true"
                            />
                            <span
                              className="plugin-signal-label truncate"
                              data-tone={tone}
                            >
                              {statusLabel}
                            </span>
                            <span aria-hidden="true">·</span>
                            <span className="shrink-0">
                              {srv.agentScope === "all"
                                ? t("automation.agentScope.all")
                                : t("mcp.agentCountShort", { count })}
                            </span>
                          </div>
                          <span className="plugin-card-cta" aria-hidden="true">
                            {t("plugins.configureAction")}
                            <ChevronRight className="size-3" />
                          </span>
                        </div>
                      </div>
                    );
                  })}

                  {!peer && (
                    <button
                      type="button"
                      className="flex min-h-[112px] flex-col items-center justify-center gap-1.5 rounded-[10px] border border-dashed border-border bg-transparent px-4 py-5 text-xs font-medium text-muted-foreground transition-colors outline-none hover:bg-[var(--control-hover)] hover:text-foreground focus-visible:bg-[var(--control-focus)] focus-visible:text-foreground"
                      onClick={openAddDialog}
                    >
                      <Plus className="size-4" aria-hidden="true" />
                      <span>{t("mcp.addCardCta")}</span>
                    </button>
                  )}
                </div>
              )}
            </section>

            {!peer && importableDiscovered.length > 0 && (
              <section className="flex flex-col gap-2">
                <div className="plugins-group-heading">
                  <Download size={15} aria-hidden="true" />
                  <h3>{t("mcp.sectionDiscovered")}</h3>
                  <span className="tabular-nums">
                    {importableDiscovered.length}
                  </span>
                  <span className="plugins-group-target">
                    {t("mcp.sectionDiscoveredHint")}
                  </span>
                </div>
                <div className="plugins-grid">
                  {importableDiscovered.map((item) => {
                    const rowKey = `${item.source}:${item.key}`;
                    const busy = importingKey === rowKey;
                    const secretCount =
                      (item.secretEnvKeys?.length ?? 0) +
                      (item.secretHeaderKeys?.length ?? 0);
                    const endpoint = mcpEndpointSummary(item);
                    return (
                      <div
                        key={rowKey}
                        className="plugin-card"
                        data-enabled="true"
                        role="group"
                        aria-label={item.name}
                      >
                        <div className="plugin-card-top">
                          <span className="plugin-card-mark">
                            {isRemoteMcpTransport(item.transport) ? (
                              <Globe className="size-4" aria-hidden="true" />
                            ) : (
                              <Terminal className="size-4" aria-hidden="true" />
                            )}
                          </span>
                          <div className="plugin-card-copy">
                            <div className="plugin-card-title">
                              <span className="truncate">{item.name}</span>
                              <span className="plugin-origin-pill">
                                {mcpTransportBadge(item.transport)}
                              </span>
                              {item.disabled && (
                                <span className="plugin-origin-pill">
                                  {t("mcp.discoveredDisabled")}
                                </span>
                              )}
                              {item.oauth && (
                                <span className="plugin-origin-pill">
                                  {t("mcp.discoveredOAuth")}
                                </span>
                              )}
                            </div>
                            <p
                              className="plugin-card-description line-clamp-2 font-mono text-[11px]"
                              title={endpoint}
                            >
                              {endpoint}
                            </p>
                          </div>
                        </div>
                        <div className="plugin-card-strip">
                          <div
                            className="plugin-card-meta"
                            title={item.sourceFile}
                          >
                            <span className="truncate">
                              {t("mcp.discoveredFrom", {
                                source: item.sourceLabel,
                              })}
                            </span>
                            {secretCount > 0 && (
                              <>
                                <span aria-hidden="true">·</span>
                                <span
                                  className="inline-flex shrink-0 items-center gap-0.5"
                                  title={t("mcp.discoveredSecretsTitle")}
                                >
                                  <KeyRound className="size-2.5" />
                                  {secretCount}
                                </span>
                              </>
                            )}
                          </div>
                          <Button
                            type="button"
                            size="xs"
                            variant="outline"
                            className="relative z-10 h-6 px-2 text-[11.5px]"
                            disabled={importingKey !== null}
                            onClick={() => importMutation.mutate(item)}
                          >
                            {t(
                              busy
                                ? "mcp.discoveredImporting"
                                : "mcp.discoveredImport",
                            )}
                          </Button>
                        </div>
                      </div>
                    );
                  })}
                </div>
              </section>
            )}

            {!peer && availablePresets.length > 0 && (
              <section className="flex flex-col gap-2">
                <div className="plugins-group-heading">
                  <Compass size={15} aria-hidden="true" />
                  <h3>{t("mcp.sectionPresets")}</h3>
                  <span className="tabular-nums">{availablePresets.length}</span>
                </div>
                <div className="plugins-grid">
                  {availablePresets.map((preset) => {
                    const busy = addingPresetId === preset.input.id;
                    const endpoint = mcpEndpointSummary(preset.input);
                    return (
                      <div
                        key={preset.input.id}
                        className="plugin-card"
                        data-enabled="true"
                        role="group"
                        aria-label={preset.input.name}
                      >
                        <div className="plugin-card-top">
                          <span className="plugin-card-mark">
                            <Compass className="size-4" aria-hidden="true" />
                          </span>
                          <div className="plugin-card-copy">
                            <div className="plugin-card-title">
                              <span className="truncate">
                                {preset.input.name}
                              </span>
                              <span className="plugin-origin-pill">Stdio</span>
                            </div>
                            <p className="plugin-card-description line-clamp-2">
                              {t(preset.descriptionKey)}
                            </p>
                          </div>
                        </div>
                        <div className="plugin-card-strip">
                          <div
                            className="plugin-card-meta font-mono text-[11px]"
                            title={endpoint}
                          >
                            <span className="truncate">{endpoint}</span>
                          </div>
                          <Button
                            type="button"
                            size="xs"
                            variant="outline"
                            className="relative z-10 h-6 px-2 text-[11.5px]"
                            disabled={addingPresetId !== null}
                            onClick={() => addPresetMutation.mutate(preset)}
                          >
                            {t(busy ? "mcp.discoveredImporting" : "mcp.preset.add")}
                          </Button>
                        </div>
                      </div>
                    );
                  })}
                </div>
              </section>
            )}
          </div>
        )}
      </section>

      <McpServerDialog
        open={dialogOpen}
        onOpenChange={(next) => {
          setDialogOpen(next);
          if (!next) setAssigningServer(undefined);
        }}
        editing={editing}
        initialAssignServer={assigningServer}
        existingIds={existingIds}
        agents={agents}
        providers={providers}
        onSaved={(saved) => setSelectedId(saved.id)}
      />

      <DeleteMcpDialog
        server={deleting}
        agentCount={deleting ? (agentCountByServer.get(deleting.id) ?? 0) : 0}
        pending={deleteMutation.isPending}
        onOpenChange={(open) => !open && setDeleting(null)}
        onConfirm={() => deleting && deleteMutation.mutate(deleting.id)}
      />
    </>
  );
}

function DeleteMcpDialog({
  server,
  agentCount,
  pending,
  onOpenChange,
  onConfirm,
}: {
  server: MCPServer | null;
  agentCount: number;
  pending: boolean;
  onOpenChange: (open: boolean) => void;
  onConfirm: () => void;
}) {
  const { t } = useTranslation();
  return (
    <Dialog
      open={!!server}
      onOpenChange={(open) => !pending && onOpenChange(open)}
    >
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>
            {t("mcp.delete.title", { name: server?.name ?? "" })}
          </DialogTitle>
          <DialogDescription>
            {agentCount > 0
              ? t("mcp.delete.descWithAgents", { count: agentCount })
              : t("mcp.delete.desc")}
          </DialogDescription>
        </DialogHeader>
        <DialogFooter>
          <DialogClose asChild>
            <Button variant="ghost" disabled={pending}>
              {t("common.cancel")}
            </Button>
          </DialogClose>
          <Button
            variant="destructive"
            disabled={pending}
            onClick={onConfirm}
          >
            {t("common.delete")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
