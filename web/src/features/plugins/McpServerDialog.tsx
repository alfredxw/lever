import { useEffect, useId, useMemo, useState, type ClipboardEvent } from "react";
import { useMutation, type QueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  AlertCircle,
  ArrowRight,
  Check,
  Eye,
  EyeOff,
  Globe,
  KeyRound,
  Loader2,
  Lock,
  LockOpen,
  Pencil,
  Plus,
  Terminal,
  Trash2,
  Wifi,
  X,
} from "lucide-react";
import { toast } from "sonner";
import type {
  Agent,
  MCPProbeResult,
  MCPServer,
  MCPServerInput,
  Overview,
  ProviderInfo,
} from "@/api/types.gen";
import { clientApi } from "@/api/client";
import { useHost } from "@/api/hostContext";
import { ErrorNotice } from "@/components/common";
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
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import {
  effectiveMcpToolLoading,
  formatCommandLine,
  formatTokenCount,
  isRemoteMcpTransport,
  looksLikeSecretKey,
  MCP_HUB_SERVER_ID,
  mcpTransportBadge,
  parseCommandLine,
  parseKeyValueLines,
  parseMcpServersJson,
  sanitizeMcpId,
  suggestUniqueMcpId,
  type EffectiveMcpToolLoading,
  type ParsedMcpEntry,
} from "./mcpPresets";
import {
  createMcpServer,
  mcpServersQuery,
  probeMcpServer,
  probeMcpServerInput,
  setMcpServerAgentScope,
  updateMcpServer,
} from "./mcpQuery";

type AddMode = "form" | "json";
type AgentScope = "all" | "selected";

type KvRow = {
  id: number;
  key: string;
  value: string;
  secret: boolean;
  reveal: boolean;
  savedSecret?: boolean;
};

let nextKvId = 1;
const makeRow = (partial?: Partial<Omit<KvRow, "id">>): KvRow => ({
  id: nextKvId++,
  key: "",
  value: "",
  secret: false,
  reveal: false,
  ...partial,
});

function rowsFromServer(server?: MCPServer): KvRow[] {
  if (!server) return [];
  const rows: KvRow[] = [];
  const isRemote = isRemoteMcpTransport(server.transport);
  const plain = isRemote ? server.headers : server.env;
  const secretKeys = isRemote
    ? server.secretHeaderKeys
    : server.secretEnvKeys;
  for (const [key, value] of Object.entries(plain ?? {})) {
    rows.push(makeRow({ key, value, secret: false }));
  }
  for (const key of secretKeys ?? []) {
    rows.push(makeRow({ key, value: "", secret: true, savedSecret: true }));
  }
  rows.sort((a, b) => a.key.localeCompare(b.key));
  return rows;
}

function rowsFromInput(input: MCPServerInput): KvRow[] {
  const rows: KvRow[] = [];
  const isRemote = isRemoteMcpTransport(input.transport);
  const plain = isRemote ? input.headers : input.env;
  const secret = isRemote ? input.secretHeaders : input.secretEnv;
  for (const [key, value] of Object.entries(plain ?? {})) {
    rows.push(makeRow({ key, value, secret: false }));
  }
  for (const [key, value] of Object.entries(secret ?? {})) {
    rows.push(makeRow({ key, value, secret: true }));
  }
  rows.sort((a, b) => a.key.localeCompare(b.key));
  return rows;
}

async function syncAgentServerAssignments({
  serverIds,
  activeAgents,
  desiredAgentIds,
  initialAgentIds,
  queryClient,
}: {
  serverIds: string[];
  activeAgents: Agent[];
  desiredAgentIds: ReadonlySet<string>;
  initialAgentIds?: ReadonlySet<string>;
  queryClient: QueryClient;
}): Promise<Agent[]> {
  if (!serverIds.length) return [];
  const updated: Agent[] = [];
  for (const agent of activeAgents) {
    const want = desiredAgentIds.has(agent.id);
    const had = initialAgentIds ? initialAgentIds.has(agent.id) : false;
    if (want === had) continue;
    const current = agent.profile.mcpServers ?? [];
    const next = want
      ? [...current, ...serverIds.filter((sid) => !current.includes(sid))]
      : current.filter((sid) => !serverIds.includes(sid));
    const saved = await clientApi<Agent>(
      queryClient,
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
    updated.push(saved);
  }
  if (updated.length > 0) {
    const byId = new Map(updated.map((a) => [a.id, a]));
    await queryClient.cancelQueries({ queryKey: ["overview"] });
    queryClient.setQueryData<Overview>(
      ["overview"],
      (data) =>
        data && {
          ...data,
          agents: data.agents.map((item) => byId.get(item.id) ?? item),
        },
    );
    void queryClient.invalidateQueries({ queryKey: ["overview"] });
  }
  return updated;
}

function triggerBackgroundProbe(serverId: string, queryClient: QueryClient) {
  void probeMcpServer(serverId, queryClient)
    .then((probed) => {
      queryClient.setQueryData<MCPServer[]>(mcpServersQuery.queryKey, (prev) =>
        prev?.map((item) => (item.id === probed.id ? probed : item)),
      );
    })
    .catch(() => {});
}

export function McpServerDialog({
  open,
  onOpenChange,
  editing,
  initialAssignServer,
  existingIds,
  agents = [],
  providers = [],
  onSaved,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  editing?: MCPServer;
  /** When set, opens directly in quick-assign mode (auto-probe + scope/Agent picker) for CLI-imported or preset servers. */
  initialAssignServer?: MCPServer;
  existingIds: ReadonlySet<string>;
  agents?: Agent[];
  providers?: ProviderInfo[];
  onSaved?: (server: MCPServer) => void;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const queryClient = host.client;
  const baseId = useId();
  const isEditing = !!editing;
  const isQuickAssign = !!initialAssignServer && !isEditing;

  const activeAgents = useMemo(
    () => agents.filter((item) => !item.archived),
    [agents],
  );
  const providerById = useMemo(
    () => new Map(providers.map((item) => [item.id, item])),
    [providers],
  );

  // Quick-assign state (used only when importing discovered CLI servers or presets)
  const [assignServer, setAssignServer] = useState<MCPServer | undefined>(
    undefined,
  );
  const [probingAssign, setProbingAssign] = useState(false);

  // Single-page Create/Edit state
  const [mode, setMode] = useState<AddMode>("form");
  const [jsonText, setJsonText] = useState("");
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [showDesc, setShowDesc] = useState(false);
  const [serverId, setServerId] = useState("");
  const [idTouched, setIdTouched] = useState(false);
  const [editingSlug, setEditingSlug] = useState(false);
  const [transport, setTransport] = useState<"stdio" | "http" | "sse">("http");
  const [commandLine, setCommandLine] = useState("");
  const [isolation, setIsolation] = useState<"shared" | "workspace">("shared");
  const [toolLoading, setToolLoading] =
    useState<EffectiveMcpToolLoading>("auto");
  const [url, setUrl] = useState("");
  const [authMode, setAuthMode] = useState<"none" | "headers" | "oauth">("none");
  const [showOAuthAdvanced, setShowOAuthAdvanced] = useState(false);
  const [oauthClientId, setOAuthClientId] = useState("");
  const [oauthScopes, setOAuthScopes] = useState("");
  const [oauthResource, setOAuthResource] = useState("");
  const [oauthCallbackPort, setOAuthCallbackPort] = useState("");
  const [rows, setRows] = useState<KvRow[]>([]);
  const [initialSecretKeys, setInitialSecretKeys] = useState<string[]>([]);
  const [agentScope, setAgentScope] = useState<AgentScope>("all");
  const [selectedAgentIds, setSelectedAgentIds] = useState<Set<string>>(
    () => new Set(),
  );
  const [initialSelectedAgentIds, setInitialSelectedAgentIds] = useState<
    Set<string>
  >(() => new Set());
  const [validationError, setValidationError] = useState<string | null>(null);
  const [probeResult, setProbeResult] = useState<MCPProbeResult | null>(null);
  const [probeError, setProbeError] = useState<string | null>(null);

  const effectiveId = useMemo(() => {
    if (isEditing && editing) return editing.id;
    if (idTouched) return sanitizeMcpId(serverId);
    if (!name.trim()) return "";
    return suggestUniqueMcpId(name, existingIds);
  }, [isEditing, editing, idTouched, serverId, name, existingIds]);

  const parsedCommand = useMemo(
    () => parseCommandLine(commandLine),
    [commandLine],
  );
  const parsedJson = useMemo(() => parseMcpServersJson(jsonText), [jsonText]);

  function clearProbeState() {
    setProbeResult(null);
    setProbeError(null);
  }

  useEffect(() => {
    if (!open) return;
    setValidationError(null);
    clearProbeState();
    setProbingAssign(false);

    if (initialAssignServer && !editing) {
      setAssignServer(initialAssignServer);
      setAgentScope(
        initialAssignServer.agentScope === "all" ? "all" : "selected",
      );
      setSelectedAgentIds(new Set());
      setInitialSelectedAgentIds(new Set());
      setProbingAssign(true);
      void probeMcpServer(initialAssignServer.id, queryClient)
        .then((probed) => {
          setAssignServer(probed);
          queryClient.setQueryData<MCPServer[]>(
            mcpServersQuery.queryKey,
            (prev) =>
              prev?.map((item) => (item.id === probed.id ? probed : item)),
          );
        })
        .catch(() => {})
        .finally(() => setProbingAssign(false));
      return;
    }

    setAssignServer(undefined);
    if (editing) {
      const assigned = new Set(
        activeAgents
          .filter((a) => a.profile.mcpServers?.includes(editing.id))
          .map((a) => a.id),
      );
      setMode("form");
      setName(editing.name);
      setDescription(editing.description ?? "");
      setShowDesc(Boolean(editing.description?.trim()));
      setServerId(editing.id);
      setIdTouched(true);
      setEditingSlug(false);
      const isRemote = isRemoteMcpTransport(editing.transport);
      setTransport(editing.transport);
      setCommandLine(formatCommandLine(editing.command, editing.args));
      setIsolation(editing.isolation === "workspace" ? "workspace" : "shared");
      setToolLoading(effectiveMcpToolLoading(editing));
      setUrl(editing.url ?? "");
      const initialAuth =
        editing.authMode === "oauth" || editing.authMode === "headers"
          ? editing.authMode
          : isRemote &&
              (Object.keys(editing.headers ?? {}).length > 0 ||
                (editing.secretHeaderKeys?.length ?? 0) > 0)
            ? "headers"
            : "none";
      setAuthMode(initialAuth);
      setOAuthClientId(editing.oauth?.clientId ?? "");
      setOAuthScopes((editing.oauth?.scopes ?? []).join(" "));
      setOAuthResource(editing.oauth?.resource ?? "");
      setOAuthCallbackPort(
        editing.oauth?.callbackPort ? String(editing.oauth.callbackPort) : "",
      );
      setShowOAuthAdvanced(
        Boolean(
          editing.oauth?.clientId ||
            editing.oauth?.scopes?.length ||
            editing.oauth?.resource ||
            editing.oauth?.callbackPort,
        ),
      );
      setRows(rowsFromServer(editing));
      setInitialSecretKeys(
        isRemote
          ? [...(editing.secretHeaderKeys ?? [])]
          : [...(editing.secretEnvKeys ?? [])],
      );
      setAgentScope(editing.agentScope === "all" ? "all" : "selected");
      setSelectedAgentIds(assigned);
      setInitialSelectedAgentIds(new Set(assigned));
    } else {
      setMode("form");
      setJsonText("");
      setName("");
      setDescription("");
      setShowDesc(false);
      setServerId("");
      setIdTouched(false);
      setEditingSlug(false);
      setTransport("http");
      setCommandLine("");
      setIsolation("shared");
      setToolLoading("auto");
      setUrl("");
      setAuthMode("none");
      setShowOAuthAdvanced(false);
      setOAuthClientId("");
      setOAuthScopes("");
      setOAuthResource("");
      setOAuthCallbackPort("");
      setRows([]);
      setInitialSecretKeys([]);
      setAgentScope("all");
      setSelectedAgentIds(new Set());
      setInitialSelectedAgentIds(new Set());
    }
  }, [open, editing, initialAssignServer]);

  function applyEntryToForm(entry: ParsedMcpEntry) {
    const { input } = entry;
    setName(input.name);
    setDescription(input.description ?? "");
    setShowDesc(Boolean(input.description?.trim()));
    const nextId = suggestUniqueMcpId(input.id, existingIds);
    setServerId(nextId);
    setIdTouched(nextId !== sanitizeMcpId(input.name));
    setEditingSlug(false);
    setTransport(input.transport);
    if (isRemoteMcpTransport(input.transport)) {
      setUrl(input.url ?? "");
      setCommandLine("");
      const hasHdrs =
        Object.keys(input.headers ?? {}).length > 0 ||
        Object.keys(input.secretHeaders ?? {}).length > 0;
      setAuthMode(
        input.authMode === "oauth"
          ? "oauth"
          : hasHdrs
            ? "headers"
            : "none",
      );
    } else {
      setCommandLine(formatCommandLine(input.command, input.args));
      setUrl("");
      setIsolation(input.isolation === "workspace" ? "workspace" : "shared");
    }
    setRows(rowsFromInput(input));
    setValidationError(null);
    clearProbeState();
  }

  function buildFormInput(forProbe: boolean): MCPServerInput | null {
    const trimmedName = name.trim();
    const trimmedDesc = description.replace(/[\r\n]+/g, " ").trim();
    const id = forProbe
      ? editing?.id || effectiveId || "probe-preview"
      : (editing ? editing.id : effectiveId).trim();

    if (!forProbe) {
      if (!trimmedName) {
        setValidationError(t("mcp.error.nameRequired"));
        return null;
      }
      if (!id || id === "lever" || id === MCP_HUB_SERVER_ID) {
        setValidationError(
          t(
            id === "lever" || id === MCP_HUB_SERVER_ID
              ? "mcp.error.reservedId"
              : "mcp.error.invalidId",
          ),
        );
        return null;
      }
      if (!editing && existingIds.has(id)) {
        setValidationError(t("mcp.error.duplicateId", { id }));
        return null;
      }
    }

    const plain: Record<string, string> = {};
    const secrets: Record<string, string> = {};
    const keptSecrets = new Set<string>();
    const seenKeys = new Set<string>();

    for (const row of rows) {
      const k = row.key.trim();
      if (!k && !row.value) continue;
      if (!k) {
        setValidationError(t("mcp.error.keyRequired"));
        return null;
      }
      const normKey = isRemoteMcpTransport(transport) ? k.toLowerCase() : k;
      if (seenKeys.has(normKey)) {
        setValidationError(t("mcp.error.duplicateKey", { key: k }));
        return null;
      }
      seenKeys.add(normKey);
      if (row.secret) {
        if (row.value) {
          secrets[k] = row.value;
          keptSecrets.add(k);
        } else if (row.savedSecret) {
          keptSecrets.add(k);
        }
      } else {
        plain[k] = row.value;
      }
    }

    const clearSecrets = editing
      ? initialSecretKeys.filter((k) => !keptSecrets.has(k))
      : [];

    if (transport === "stdio") {
      const { command, args } = parseCommandLine(commandLine);
      if (!command) {
        setValidationError(t("mcp.error.commandRequired"));
        return null;
      }
      return {
        id,
        name: trimmedName || "probe-preview",
        description: trimmedDesc || undefined,
        transport: "stdio",
        enabled: editing ? editing.enabled : true,
        agentScope,
        toolLoading,
        disabledTools: editing?.disabledTools,
        isolation,
        command,
        args,
        env: Object.keys(plain).length ? plain : undefined,
        secretEnv: Object.keys(secrets).length ? secrets : undefined,
        clearSecrets: clearSecrets.length ? clearSecrets : undefined,
      };
    }

    const endpoint = url.trim();
    if (!/^https?:\/\/\S+$/i.test(endpoint)) {
      setValidationError(t("mcp.error.invalidUrl"));
      return null;
    }
    const parsedPort = oauthCallbackPort.trim()
      ? Number.parseInt(oauthCallbackPort.trim(), 10)
      : 0;
    const oauthConfig =
      authMode === "oauth"
        ? {
            clientId: oauthClientId.trim() || undefined,
            scopes: oauthScopes.trim()
              ? oauthScopes.trim().split(/\s+/).filter(Boolean)
              : undefined,
            resource: oauthResource.trim() || undefined,
            callbackPort:
              Number.isFinite(parsedPort) && parsedPort > 0
                ? parsedPort
                : undefined,
          }
        : undefined;
    const hasOAuthOverrides =
      oauthConfig &&
      (oauthConfig.clientId ||
        oauthConfig.scopes?.length ||
        oauthConfig.resource ||
        oauthConfig.callbackPort);
    return {
      id,
      name: trimmedName || "probe-preview",
      description: trimmedDesc || undefined,
      transport,
      enabled: editing ? editing.enabled : true,
      agentScope,
      toolLoading,
      disabledTools: editing?.disabledTools,
      url: endpoint,
      authMode,
      oauth: hasOAuthOverrides ? oauthConfig : undefined,
      headers: Object.keys(plain).length ? plain : undefined,
      secretHeaders: Object.keys(secrets).length ? secrets : undefined,
      clearSecrets: clearSecrets.length ? clearSecrets : undefined,
    };
  }

  const probeMutation = useMutation({
    mutationFn: (input: MCPServerInput) =>
      probeMcpServerInput(input, editing?.id, queryClient),
    onSuccess: (res) => {
      setProbeResult(res);
      setProbeError(res.ok ? null : (res.error ?? t("mcp.form.probeFailedShort")));
    },
    onError: (err) => {
      setProbeResult(null);
      setProbeError(err instanceof Error ? err.message : t("common.error"));
    },
  });

  const saveFormMutation = useMutation({
    mutationFn: async (input: MCPServerInput) => {
      const saved = editing
        ? await updateMcpServer(editing.id, input, queryClient)
        : await createMcpServer(input, queryClient);
      if (agentScope === "selected") {
        await syncAgentServerAssignments({
          serverIds: [saved.id],
          activeAgents,
          desiredAgentIds: selectedAgentIds,
          initialAgentIds: editing ? initialSelectedAgentIds : undefined,
          queryClient,
        });
      }
      return saved;
    },
    onSuccess: (saved) => {
      queryClient.setQueryData<MCPServer[]>(mcpServersQuery.queryKey, (prev) => {
        if (!prev) return [saved];
        const exists = prev.some((item) => item.id === saved.id);
        return exists
          ? prev.map((item) => (item.id === saved.id ? saved : item))
          : [...prev, saved];
      });
      void queryClient.invalidateQueries({ queryKey: mcpServersQuery.queryKey });
      toast.success(
        t(editing ? "mcp.toast.updated" : "mcp.toast.created", {
          name: saved.name,
        }),
      );
      if (!editing) {
        triggerBackgroundProbe(saved.id, queryClient);
      }
      onSaved?.(saved);
      onOpenChange(false);
    },
  });

  const saveJsonMutation = useMutation({
    mutationFn: async (inputs: MCPServerInput[]) => {
      const created: MCPServer[] = [];
      for (const item of inputs) {
        created.push(
          await createMcpServer(
            {
              ...item,
              agentScope,
            },
            queryClient,
          ),
        );
      }
      if (agentScope === "selected" && selectedAgentIds.size > 0) {
        await syncAgentServerAssignments({
          serverIds: created.map((s) => s.id),
          activeAgents,
          desiredAgentIds: selectedAgentIds,
          queryClient,
        });
      }
      return created;
    },
    onSuccess: (created) => {
      queryClient.setQueryData<MCPServer[]>(mcpServersQuery.queryKey, (prev) =>
        prev ? [...prev, ...created] : created,
      );
      void queryClient.invalidateQueries({ queryKey: mcpServersQuery.queryKey });
      toast.success(t("mcp.toast.imported", { count: created.length }));
      if (created.length === 1) {
        triggerBackgroundProbe(created[0].id, queryClient);
        onSaved?.(created[0]);
      }
      onOpenChange(false);
    },
  });

  const quickAssignMutation = useMutation({
    mutationFn: async () => {
      if (!assignServer) return undefined;
      let target = assignServer;
      if (
        (target.agentScope === "all" ? "all" : "selected") !== agentScope
      ) {
        target = await setMcpServerAgentScope(
          target.id,
          agentScope,
          queryClient,
        );
        queryClient.setQueryData<MCPServer[]>(
          mcpServersQuery.queryKey,
          (prev) =>
            prev?.map((item) => (item.id === target.id ? target : item)),
        );
      }
      if (agentScope === "selected" && selectedAgentIds.size > 0) {
        const savedAgents = await syncAgentServerAssignments({
          serverIds: [target.id],
          activeAgents,
          desiredAgentIds: selectedAgentIds,
          queryClient,
        });
        if (savedAgents.length > 0) {
          toast.success(
            t("mcp.toast.assignedAgents", { count: savedAgents.length }),
          );
        }
      }
      return target;
    },
    onSuccess: (target) => {
      if (target) onSaved?.(target);
      onOpenChange(false);
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    },
  });

  const busy =
    saveFormMutation.isPending ||
    saveJsonMutation.isPending ||
    quickAssignMutation.isPending;
  const activeError = saveFormMutation.error ?? saveJsonMutation.error;

  function handleTestConnection() {
    setValidationError(null);
    clearProbeState();
    const input = buildFormInput(true);
    if (!input) return;
    probeMutation.mutate(input);
  }

  function submitForm() {
    setValidationError(null);
    const input = buildFormInput(false);
    if (!input) return;
    saveFormMutation.mutate(input);
  }

  function submitJson() {
    if (!parsedJson.entries?.length) return;
    const conflict = parsedJson.entries.find((e) =>
      existingIds.has(e.input.id),
    );
    if (conflict) {
      setValidationError(t("mcp.error.duplicateId", { id: conflict.input.id }));
      return;
    }
    setValidationError(null);
    saveJsonMutation.mutate(parsedJson.entries.map((e) => e.input));
  }

  function handleFormPaste(e: ClipboardEvent<HTMLFormElement>) {
    if (isEditing || busy) return;
    const raw = e.clipboardData.getData("text");
    if (!raw || !raw.trim().startsWith("{")) return;
    const parsed = parseMcpServersJson(raw);
    if (!parsed.entries?.length) return;
    e.preventDefault();
    if (parsed.entries.length === 1) {
      applyEntryToForm(parsed.entries[0]);
      toast.success(t("mcp.form.smartPasted"));
    } else {
      setJsonText(raw);
      setMode("json");
      setValidationError(null);
      toast.success(
        t("mcp.form.smartPastedMulti", { count: parsed.entries.length }),
      );
    }
  }

  function handleKvKeyPaste(rowId: number, e: ClipboardEvent<HTMLInputElement>) {
    const raw = e.clipboardData.getData("text");
    const parsed = parseKeyValueLines(raw, transport);
    if (!parsed) return;
    e.preventDefault();
    clearProbeState();
    setRows((prev) => {
      const idx = prev.findIndex((item) => item.id === rowId);
      const newRows = parsed.map((item) =>
        makeRow({ key: item.key, value: item.value, secret: item.secret }),
      );
      if (idx < 0) return [...prev, ...newRows];
      const target = prev[idx];
      const replaceCurrent = !target.key.trim() && !target.value.trim();
      return [
        ...prev.slice(0, replaceCurrent ? idx : idx + 1),
        ...newRows,
        ...prev.slice(idx + 1),
      ];
    });
    toast.success(t("mcp.form.pastedPairs", { count: parsed.length }));
  }

  function toggleSelectedAgent(agentId: string, on: boolean) {
    setSelectedAgentIds((prev) => {
      const next = new Set(prev);
      if (on) next.add(agentId);
      else next.delete(agentId);
      return next;
    });
  }

  function renderAgentScopeCard() {
    return (
      <section className="panel-surface flex flex-col gap-2.5 rounded-xl p-3.5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span className="text-[12.5px] font-semibold text-foreground">
            {t("automation.agentScope.title")}
          </span>
          <ToggleGroup
            type="single"
            variant="segmented"
            required
            size="sm"
            aria-label={t("automation.agentScope.title")}
            value={agentScope}
            disabled={busy}
            onValueChange={(value) => {
              if (value === "all" || value === "selected") {
                setAgentScope(value);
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

        {agentScope === "all" ? (
          <p className="text-xs leading-relaxed text-muted-foreground">
            {t("automation.agentScope.allDesc")}
          </p>
        ) : activeAgents.length === 0 ? (
          <p className="text-xs text-muted-foreground">
            {t("mcp.detail.noAgents")}
          </p>
        ) : (
          <div className="max-h-44 divide-y divide-border overflow-y-auto rounded-lg border border-border bg-background">
            {activeAgents.map((agent) => {
              const runtime = providerById.get(agent.profile.provider);
              const mcpSupported = !runtime || runtime.capabilities.mcp;
              const checked = selectedAgentIds.has(agent.id);
              return (
                <div
                  key={agent.id}
                  className="flex items-center justify-between gap-3 px-3 py-2"
                >
                  <div className="flex min-w-0 flex-1 items-center gap-2.5">
                    <AgentAvatar agent={agent} size="sm" />
                    <div className="min-w-0 flex-1">
                      <div className="truncate text-[13px] font-medium">
                        {agent.name}
                      </div>
                      <div className="truncate text-[11.5px] text-muted-foreground">
                        {runtime?.name ?? agent.profile.provider}
                        {!mcpSupported && ` · ${t("mcp.runtimeUnsupported")}`}
                      </div>
                    </div>
                  </div>
                  <Switch
                    size="sm"
                    checked={mcpSupported && checked}
                    disabled={busy || !mcpSupported}
                    aria-label={t("mcp.toggleAgent", {
                      agent: agent.name,
                      server: name.trim() || editing?.name || "MCP",
                    })}
                    onCheckedChange={(on) => toggleSelectedAgent(agent.id, on)}
                  />
                </div>
              );
            })}
          </div>
        )}
      </section>
    );
  }

  return (
    <Dialog open={open} onOpenChange={(next) => !busy && onOpenChange(next)}>
      <DialogContent
        showCloseButton={false}
        className={
          isQuickAssign
            ? "flex max-h-[85vh] flex-col gap-0 overflow-hidden p-0 sm:max-w-[520px]"
            : "flex max-h-[85vh] flex-col gap-0 overflow-hidden p-0 sm:max-w-[580px]"
        }
      >
        {isQuickAssign && assignServer ? (
          <>
            <DialogHeader className="flex-row items-start justify-between gap-3 border-b border-border px-5 py-4">
              <div className="min-w-0 flex-1 space-y-1">
                <DialogTitle>{t("mcp.assign.title")}</DialogTitle>
                <DialogDescription>
                  {t("mcp.assign.descSingle", { name: assignServer.name })}
                </DialogDescription>
              </div>
              <DialogClose asChild>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-sm"
                  disabled={busy}
                  aria-label={t("common.close")}
                >
                  <X />
                </Button>
              </DialogClose>
            </DialogHeader>

            <div className="flex flex-1 flex-col gap-3.5 overflow-y-auto px-5 py-4">
              <div
                className={
                  assignServer.probe?.ok
                    ? "flex items-center gap-2 rounded-lg border border-[color-mix(in_srgb,var(--status-positive)_28%,transparent)] bg-[color-mix(in_srgb,var(--status-positive)_10%,transparent)] px-3 py-2 text-xs text-foreground"
                    : assignServer.probe && !assignServer.probe.ok
                      ? "flex items-start gap-2 rounded-lg border border-border bg-muted/40 px-3 py-2 text-xs text-destructive"
                      : "flex items-center gap-2 rounded-lg border border-border bg-muted/40 px-3 py-2 text-xs text-muted-foreground"
                }
              >
                {probingAssign ? (
                  <>
                    <Loader2 className="size-3.5 shrink-0 animate-spin" />
                    <span>{t("mcp.assign.probing")}</span>
                  </>
                ) : assignServer.probe?.ok ? (
                  <>
                    <Check className="size-3.5 shrink-0 text-[var(--status-positive)]" />
                    <span className="tabular-nums">
                      {t("mcp.assign.probePassed", {
                        count: assignServer.probe.toolCount,
                        tokens: formatTokenCount(
                          assignServer.probe.estimatedTokens,
                        ),
                      })}
                    </span>
                  </>
                ) : assignServer.probe?.error ? (
                  <>
                    <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
                    <span className="break-all">
                      {t("mcp.assign.probeWarn", {
                        error: assignServer.probe.error,
                      })}
                    </span>
                  </>
                ) : null}
              </div>

              {renderAgentScopeCard()}

              {assignServer.probe?.ok &&
                assignServer.probe.estimatedTokens >= 4000 && (
                  <p className="text-xs text-muted-foreground">
                    {t("mcp.detail.toolLoadingAutoHint")}
                  </p>
                )}
            </div>

            <DialogFooter className="mx-0 mb-0 rounded-none border-t border-border bg-[var(--panel-background)] px-5 py-3">
              <Button
                type="button"
                variant="ghost"
                disabled={busy}
                onClick={() => {
                  onSaved?.(assignServer);
                  onOpenChange(false);
                }}
              >
                {t("mcp.assign.skip")}
              </Button>
              <Button
                type="button"
                disabled={busy}
                onClick={() => quickAssignMutation.mutate()}
              >
                {agentScope === "all"
                  ? t("mcp.assign.finishAll")
                  : selectedAgentIds.size > 0
                    ? t("mcp.assign.finishWithCount", {
                        count: selectedAgentIds.size,
                      })
                    : t("mcp.assign.finish")}
              </Button>
            </DialogFooter>
          </>
        ) : (
          <>
            <DialogHeader className="flex-row items-center justify-between gap-3 border-b border-border px-5 py-3.5">
              <DialogTitle className="truncate">
                {t(isEditing ? "mcp.dialog.editTitle" : "mcp.dialog.addTitle")}
              </DialogTitle>
              <DialogDescription className="sr-only">
                {t(isEditing ? "mcp.dialog.editDesc" : "mcp.dialog.addDesc")}
              </DialogDescription>
              <div className="flex shrink-0 items-center gap-2">
                {!isEditing && (
                  <ToggleGroup
                    type="single"
                    variant="segmented"
                    required
                    size="sm"
                    aria-label={t("mcp.dialog.mode")}
                    value={mode}
                    onValueChange={(value) => {
                      if (value === "json" || value === "form") {
                        setMode(value);
                        setValidationError(null);
                        saveFormMutation.reset();
                        saveJsonMutation.reset();
                      }
                    }}
                  >
                    <ToggleGroupItem value="form">
                      {t("mcp.dialog.modeForm")}
                    </ToggleGroupItem>
                    <ToggleGroupItem value="json">
                      {t("mcp.dialog.modeJson")}
                    </ToggleGroupItem>
                  </ToggleGroup>
                )}
                <DialogClose asChild>
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon-sm"
                    disabled={busy}
                    aria-label={t("common.close")}
                  >
                    <X />
                  </Button>
                </DialogClose>
              </div>
            </DialogHeader>

            <div className="flex flex-1 flex-col gap-3.5 overflow-y-auto px-5 py-4">
              {mode === "json" && !isEditing ? (
                <div className="flex flex-col gap-3.5">
                  <div className="flex flex-col gap-2">
                    <Label
                      htmlFor={`${baseId}-json`}
                      className="text-xs font-medium text-muted-foreground"
                    >
                      {t("mcp.json.label")}
                    </Label>
                    <Textarea
                      id={`${baseId}-json`}
                      rows={7}
                      spellCheck={false}
                      className="font-mono text-xs leading-relaxed"
                      value={jsonText}
                      onChange={(e) => {
                        setJsonText(e.target.value);
                        setValidationError(null);
                      }}
                      placeholder={`{\n  "mcpServers": {\n    "my-server": {\n      "url": "https://mcp.example.com/mcp",\n      "headers": { "Authorization": "Bearer <token>" }\n    }\n  }\n}`}
                    />
                  </div>

                  {jsonText.trim() !== "" && parsedJson.error && (
                    <div className="flex items-center gap-2 rounded-lg border border-border bg-muted/40 px-3 py-2 text-xs text-muted-foreground">
                      <AlertCircle className="size-3.5 shrink-0" />
                      <span>{t(`mcp.json.err.${parsedJson.error}`)}</span>
                    </div>
                  )}

                  {parsedJson.entries && parsedJson.entries.length > 0 && (
                    <div className="panel-surface divide-y divide-border overflow-hidden rounded-xl">
                      <div className="flex items-center justify-between gap-2 px-3.5 py-2 text-xs font-medium text-muted-foreground">
                        <span>
                          {t("mcp.json.preview", {
                            count: parsedJson.entries.length,
                          })}
                        </span>
                        {parsedJson.entries.length === 1 && (
                          <Button
                            type="button"
                            variant="ghost"
                            size="xs"
                            className="h-6 px-2 text-xs text-foreground"
                            onClick={() => {
                              applyEntryToForm(parsedJson.entries![0]);
                              setMode("form");
                            }}
                          >
                            {t("mcp.json.loadToForm")}
                            <ArrowRight data-icon="inline-end" />
                          </Button>
                        )}
                      </div>
                      {parsedJson.entries.map(({ input, secretKeys }) => {
                        const exists = existingIds.has(input.id);
                        return (
                          <div
                            key={input.id}
                            className="flex flex-col gap-0.5 px-3.5 py-2.5"
                          >
                            <div className="flex flex-wrap items-center gap-1.5">
                              <span className="text-[13px] font-medium">
                                {input.name}
                              </span>
                              <Badge
                                variant="outline"
                                className="font-mono text-[10px]"
                              >
                                {input.id}
                              </Badge>
                              <Badge variant="secondary" className="text-[10px]">
                                {mcpTransportBadge(input.transport)}
                              </Badge>
                              {exists && (
                                <Badge
                                  variant="destructive"
                                  className="text-[10px]"
                                >
                                  {t("mcp.json.exists")}
                                </Badge>
                              )}
                            </div>
                            <span className="truncate font-mono text-[11px] text-muted-foreground">
                              {isRemoteMcpTransport(input.transport)
                                ? input.url
                                : [input.command, ...(input.args ?? [])].join(
                                    " ",
                                  )}
                            </span>
                            {secretKeys.length > 0 && (
                              <span className="flex flex-wrap items-center gap-1 text-[11px] text-muted-foreground">
                                <KeyRound className="size-3 shrink-0" />
                                {t("mcp.json.detectedSecrets", {
                                  keys: secretKeys.join(", "),
                                })}
                              </span>
                            )}
                          </div>
                        );
                      })}
                    </div>
                  )}

                  {renderAgentScopeCard()}
                </div>
              ) : (
                <form
                  id={`${baseId}-form`}
                  className="flex flex-col gap-3.5"
                  onPaste={handleFormPaste}
                  onSubmit={(e) => {
                    e.preventDefault();
                    submitForm();
                  }}
                >
                  {/* Card 1: Identity (Name + Inline Demoted ID + Optional Description) */}
                  <section className="panel-surface flex flex-col gap-2.5 rounded-xl p-3.5">
                    <div className="flex flex-col gap-1.5">
                      <Label
                        htmlFor={`${baseId}-name`}
                        className="text-xs font-medium text-muted-foreground"
                      >
                        {t("mcp.form.name")}
                      </Label>
                      <Input
                        id={`${baseId}-name`}
                        className="bg-background"
                        value={name}
                        maxLength={100}
                        disabled={busy}
                        autoFocus={!isEditing}
                        placeholder={t("mcp.form.namePlaceholder")}
                        onChange={(e) => {
                          setName(e.target.value);
                          setValidationError(null);
                        }}
                      />
                    </div>

                    <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                      {editingSlug && !isEditing ? (
                        <div className="flex items-center gap-1.5">
                          <span className="text-[11.5px] text-muted-foreground">
                            ID:
                          </span>
                          <Input
                            id={`${baseId}-id`}
                            className="h-6 w-44 rounded-md bg-background px-2 font-mono text-[11.5px]"
                            value={idTouched ? serverId : effectiveId}
                            maxLength={64}
                            disabled={busy}
                            spellCheck={false}
                            autoFocus
                            placeholder="my-server"
                            onChange={(e) => {
                              setIdTouched(true);
                              setServerId(e.target.value.toLowerCase());
                              setValidationError(null);
                            }}
                            onKeyDown={(e) => {
                              if (e.key === "Enter") {
                                e.preventDefault();
                                setEditingSlug(false);
                              }
                            }}
                          />
                          <Button
                            type="button"
                            variant="ghost"
                            size="xs"
                            className="h-6 px-2 text-[11.5px]"
                            onClick={() => setEditingSlug(false)}
                          >
                            {t("mcp.assign.finish")}
                          </Button>
                        </div>
                      ) : isEditing ? (
                        <span className="inline-flex items-center gap-1 text-[11.5px] text-muted-foreground">
                          <span>ID:</span>
                          <code className="font-mono text-foreground/80">
                            {editing?.id}
                          </code>
                        </span>
                      ) : (
                        <Button
                          type="button"
                          variant="ghost"
                          size="xs"
                          className="-ml-1.5 h-6 gap-1 px-1.5 text-[11.5px] font-normal text-muted-foreground hover:text-foreground"
                          title={t("mcp.form.editId")}
                          onClick={() => {
                            if (!idTouched) setServerId(effectiveId);
                            setEditingSlug(true);
                          }}
                        >
                          <span>ID:</span>
                          <code
                            className={
                              effectiveId
                                ? "font-mono text-foreground/80"
                                : "font-mono text-muted-foreground/70"
                            }
                          >
                            {effectiveId || "my-server"}
                          </code>
                          <Pencil className="size-2.5 opacity-70" />
                        </Button>
                      )}

                      <Button
                        type="button"
                        variant="ghost"
                        size="xs"
                        className="-mr-1.5 h-6 px-1.5 text-[11.5px] font-normal text-muted-foreground hover:text-foreground"
                        onClick={() => setShowDesc((prev) => !prev)}
                      >
                        {!showDesc && <Plus className="size-3" />}
                        {t(
                          showDesc
                            ? "mcp.form.hideDescription"
                            : "mcp.form.addDescription",
                        )}
                      </Button>
                    </div>

                    {showDesc && (
                      <div className="flex flex-col gap-1.5 pt-0.5">
                        <Label
                          htmlFor={`${baseId}-desc`}
                          className="text-xs font-medium text-muted-foreground"
                        >
                          {t("mcp.form.description")}
                        </Label>
                        <Input
                          id={`${baseId}-desc`}
                          className="bg-background"
                          value={description}
                          maxLength={240}
                          disabled={busy}
                          placeholder={t("mcp.form.descriptionPlaceholder")}
                          onChange={(e) => setDescription(e.target.value)}
                        />
                      </div>
                    )}

                    <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border/60 pt-2.5">
                      <span className="text-xs font-medium text-muted-foreground">
                        {t("mcp.toolLoading.label")}
                      </span>
                      <ToggleGroup
                        type="single"
                        variant="segmented"
                        required
                        size="sm"
                        aria-label={t("mcp.toolLoading.label")}
                        value={toolLoading}
                        disabled={busy}
                        onValueChange={(value) => {
                          if (
                            value === "auto" ||
                            value === "direct" ||
                            value === "on_demand"
                          ) {
                            setToolLoading(value);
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
                  </section>

                  {/* Card 2: Connection (Transport + URL or Single-Line Command) */}
                  <section className="panel-surface flex flex-col gap-3 rounded-xl p-3.5">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <span className="text-[12.5px] font-semibold text-foreground">
                        {t("mcp.form.connection")}
                      </span>
                      <ToggleGroup
                        type="single"
                        variant="segmented"
                        required
                        size="sm"
                        aria-label={t("mcp.form.transport")}
                        value={transport}
                        disabled={busy}
                        onValueChange={(value) => {
                          if (
                            value === "stdio" ||
                            value === "http" ||
                            value === "sse"
                          ) {
                            const prevRemote = isRemoteMcpTransport(transport);
                            const nextRemote = isRemoteMcpTransport(value);
                            setTransport(value);
                            if (prevRemote !== nextRemote) {
                              setRows([]);
                            }
                            setValidationError(null);
                            clearProbeState();
                          }
                        }}
                      >
                        <ToggleGroupItem value="http">
                          <Globe className="size-3.5" data-icon="inline-start" />
                          {t("mcp.transport.httpShort")}
                        </ToggleGroupItem>
                        <ToggleGroupItem value="sse">
                          <Wifi className="size-3.5" data-icon="inline-start" />
                          {t("mcp.transport.sseShort")}
                        </ToggleGroupItem>
                        <ToggleGroupItem value="stdio">
                          <Terminal
                            className="size-3.5"
                            data-icon="inline-start"
                          />
                          {t("mcp.transport.stdioShort")}
                        </ToggleGroupItem>
                      </ToggleGroup>
                    </div>

                    {isRemoteMcpTransport(transport) ? (
                      <div className="flex flex-col gap-3">
                        <div className="flex flex-col gap-1.5">
                          <Label
                            htmlFor={`${baseId}-url`}
                            className="text-xs font-medium text-muted-foreground"
                          >
                            {t("mcp.form.url")}
                          </Label>
                          <Input
                            id={`${baseId}-url`}
                            className="bg-background font-mono text-xs"
                            value={url}
                            disabled={busy}
                            spellCheck={false}
                            placeholder={
                              transport === "sse"
                                ? "https://mcp.example.com/sse"
                                : "https://mcp.example.com/mcp"
                            }
                            onChange={(e) => {
                              setUrl(e.target.value);
                              setValidationError(null);
                              clearProbeState();
                            }}
                          />
                        </div>

                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <span className="text-xs font-medium text-muted-foreground">
                            {t("mcp.form.authMode")}
                          </span>
                          <ToggleGroup
                            type="single"
                            variant="segmented"
                            required
                            size="sm"
                            aria-label={t("mcp.form.authMode")}
                            value={authMode}
                            disabled={busy}
                            onValueChange={(value) => {
                              if (
                                value === "none" ||
                                value === "headers" ||
                                value === "oauth"
                              ) {
                                setAuthMode(value);
                                clearProbeState();
                              }
                            }}
                          >
                            <ToggleGroupItem value="none">
                              {t("mcp.form.authNone")}
                            </ToggleGroupItem>
                            <ToggleGroupItem value="headers">
                              {t("mcp.form.authHeaders")}
                            </ToggleGroupItem>
                            <ToggleGroupItem value="oauth">
                              {t("mcp.form.authOAuth")}
                            </ToggleGroupItem>
                          </ToggleGroup>
                        </div>

                        {authMode === "oauth" && (
                          <div className="flex flex-col gap-2 rounded-lg border border-border bg-background/60 px-3 py-2.5">
                            <p className="text-xs leading-relaxed text-muted-foreground">
                              {t("mcp.form.oauthAutoHint")}
                            </p>
                            <div>
                              <Button
                                type="button"
                                variant="ghost"
                                size="xs"
                                className="-ml-1.5 h-6 px-1.5 text-[11.5px] font-normal text-muted-foreground hover:text-foreground"
                                onClick={() =>
                                  setShowOAuthAdvanced((prev) => !prev)
                                }
                              >
                                {t("mcp.form.oauthAdvanced")}
                              </Button>
                            </div>
                            {showOAuthAdvanced && (
                              <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                                <div className="flex flex-col gap-1">
                                  <Label
                                    htmlFor={`${baseId}-oauth-client`}
                                    className="text-[11.5px] text-muted-foreground"
                                  >
                                    {t("mcp.form.oauthClientId")}
                                  </Label>
                                  <Input
                                    id={`${baseId}-oauth-client`}
                                    className="h-8 bg-background font-mono text-xs"
                                    value={oauthClientId}
                                    disabled={busy}
                                    spellCheck={false}
                                    onChange={(e) =>
                                      setOAuthClientId(e.target.value)
                                    }
                                  />
                                </div>
                                <div className="flex flex-col gap-1">
                                  <Label
                                    htmlFor={`${baseId}-oauth-port`}
                                    className="text-[11.5px] text-muted-foreground"
                                  >
                                    {t("mcp.form.oauthCallbackPort")}
                                  </Label>
                                  <Input
                                    id={`${baseId}-oauth-port`}
                                    className="h-8 bg-background font-mono text-xs"
                                    value={oauthCallbackPort}
                                    disabled={busy}
                                    inputMode="numeric"
                                    placeholder="0"
                                    onChange={(e) =>
                                      setOAuthCallbackPort(e.target.value)
                                    }
                                  />
                                </div>
                                <div className="flex flex-col gap-1 sm:col-span-2">
                                  <Label
                                    htmlFor={`${baseId}-oauth-scopes`}
                                    className="text-[11.5px] text-muted-foreground"
                                  >
                                    {t("mcp.form.oauthScopes")}
                                  </Label>
                                  <Input
                                    id={`${baseId}-oauth-scopes`}
                                    className="h-8 bg-background font-mono text-xs"
                                    value={oauthScopes}
                                    disabled={busy}
                                    spellCheck={false}
                                    placeholder="read write"
                                    onChange={(e) =>
                                      setOAuthScopes(e.target.value)
                                    }
                                  />
                                </div>
                                <div className="flex flex-col gap-1 sm:col-span-2">
                                  <Label
                                    htmlFor={`${baseId}-oauth-resource`}
                                    className="text-[11.5px] text-muted-foreground"
                                  >
                                    {t("mcp.form.oauthResource")}
                                  </Label>
                                  <Input
                                    id={`${baseId}-oauth-resource`}
                                    className="h-8 bg-background font-mono text-xs"
                                    value={oauthResource}
                                    disabled={busy}
                                    spellCheck={false}
                                    placeholder="https://mcp.example.com"
                                    onChange={(e) =>
                                      setOAuthResource(e.target.value)
                                    }
                                  />
                                </div>
                              </div>
                            )}
                          </div>
                        )}
                      </div>
                    ) : (
                      <div className="flex flex-col gap-3">
                        <div className="flex flex-col gap-1.5">
                          <div className="flex items-center justify-between gap-2">
                            <Label
                              htmlFor={`${baseId}-cmd`}
                              className="text-xs font-medium text-muted-foreground"
                            >
                              {t("mcp.form.commandLine")}
                            </Label>
                            <span className="text-[11px] text-muted-foreground">
                              {t("mcp.form.commandLineHint")}
                            </span>
                          </div>
                          <Input
                            id={`${baseId}-cmd`}
                            className="bg-background font-mono text-xs"
                            value={commandLine}
                            disabled={busy}
                            spellCheck={false}
                            placeholder={t("mcp.form.commandLinePlaceholder")}
                            onChange={(e) => {
                              setCommandLine(e.target.value);
                              setValidationError(null);
                              clearProbeState();
                            }}
                          />
                          {parsedCommand.command && (
                            <div className="flex flex-wrap items-center gap-1 pt-0.5">
                              <span className="rounded-md border border-border bg-background px-1.5 py-0.5 font-mono text-[11px] font-medium text-foreground">
                                {t("mcp.form.commandBinPrefix", {
                                  cmd: parsedCommand.command,
                                })}
                              </span>
                              {parsedCommand.args.map((arg, idx) => (
                                <span
                                  key={`${idx}-${arg}`}
                                  className="max-w-full truncate rounded-md border border-border bg-background px-1.5 py-0.5 font-mono text-[11px] text-muted-foreground"
                                >
                                  {arg}
                                </span>
                              ))}
                            </div>
                          )}
                        </div>

                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <span className="text-xs font-medium text-muted-foreground">
                            {t("mcp.form.isolation")}
                          </span>
                          <ToggleGroup
                            type="single"
                            variant="segmented"
                            required
                            size="sm"
                            aria-label={t("mcp.form.isolation")}
                            value={isolation}
                            disabled={busy}
                            onValueChange={(value) => {
                              if (value === "shared" || value === "workspace") {
                                setIsolation(value);
                              }
                            }}
                          >
                            <ToggleGroupItem value="shared">
                              {t("mcp.form.isolationShared")}
                            </ToggleGroupItem>
                            <ToggleGroupItem value="workspace">
                              {t("mcp.form.isolationWorkspace")}
                            </ToggleGroupItem>
                          </ToggleGroup>
                        </div>
                      </div>
                    )}

                    <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border/60 pt-2.5">
                      <span className="text-xs font-medium text-muted-foreground">
                        {t("mcp.toolLoading.label")}
                      </span>
                      <ToggleGroup
                        type="single"
                        variant="segmented"
                        required
                        size="sm"
                        aria-label={t("mcp.toolLoading.label")}
                        value={toolLoading}
                        disabled={busy}
                        onValueChange={(value) => {
                          if (
                            value === "auto" ||
                            value === "direct" ||
                            value === "on_demand"
                          ) {
                            setToolLoading(value);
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
                  </section>

                  {/* Card 3: HTTP Headers / Environment Variables */}
                  <section className="panel-surface flex flex-col gap-2.5 rounded-xl p-3.5">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="text-[12.5px] font-semibold text-foreground">
                          {t(
                            isRemoteMcpTransport(transport)
                              ? "mcp.form.headers"
                              : "mcp.form.env",
                          )}
                        </span>
                        <span
                          className="inline-flex items-center gap-1 text-[11px] text-muted-foreground"
                          title={t("mcp.form.secretStorageHint")}
                        >
                          <Lock className="size-3 shrink-0" />
                          {t("mcp.form.secretStorageShort")}
                        </span>
                      </div>
                      <Button
                        type="button"
                        size="xs"
                        variant="ghost"
                        className="-mr-1.5 h-6 px-2 text-xs text-muted-foreground hover:text-foreground"
                        disabled={busy}
                        onClick={() =>
                          setRows((prev) => [...prev, makeRow()])
                        }
                      >
                        <Plus data-icon="inline-start" />
                        {t("mcp.form.addPair")}
                      </Button>
                    </div>

                    {rows.length === 0 ? (
                      <p className="text-xs text-muted-foreground">
                        {t("mcp.form.noPairsShort")}
                      </p>
                    ) : (
                      <div className="flex flex-col gap-2">
                        {rows.map((row) => {
                          const canToggleReveal = row.secret && !row.savedSecret;
                          return (
                            <div
                              key={row.id}
                              className="grid grid-cols-1 items-center gap-1.5 sm:grid-cols-[minmax(0,148px)_minmax(0,1fr)_auto]"
                            >
                              <Input
                                className="bg-background font-mono text-xs"
                                value={row.key}
                                disabled={busy}
                                spellCheck={false}
                                aria-label={t("mcp.form.key")}
                                placeholder={
                                  isRemoteMcpTransport(transport)
                                    ? "Authorization"
                                    : "API_KEY"
                                }
                                onPaste={(e) => handleKvKeyPaste(row.id, e)}
                                onChange={(e) => {
                                  const nextKey = e.target.value;
                                  clearProbeState();
                                  setRows((prev) =>
                                    prev.map((item) =>
                                      item.id === row.id
                                        ? {
                                            ...item,
                                            key: nextKey,
                                            secret:
                                              item.savedSecret ||
                                              item.secret ||
                                              looksLikeSecretKey(nextKey),
                                          }
                                        : item,
                                    ),
                                  );
                                }}
                              />
                              <div className="relative flex min-w-0 items-center">
                                <Input
                                  className={
                                    canToggleReveal
                                      ? "bg-background pr-8 font-mono text-xs"
                                      : "bg-background font-mono text-xs"
                                  }
                                  type={
                                    row.secret && !row.reveal
                                      ? "password"
                                      : "text"
                                  }
                                  value={row.value}
                                  disabled={busy}
                                  autoComplete="new-password"
                                  spellCheck={false}
                                  aria-label={t("mcp.form.value")}
                                  placeholder={
                                    row.savedSecret
                                      ? t("mcp.form.secretSavedPlaceholder")
                                      : row.secret
                                        ? t("mcp.form.secretPlaceholder")
                                        : t("mcp.form.valuePlaceholder")
                                  }
                                  onChange={(e) => {
                                    const nextVal = e.target.value;
                                    clearProbeState();
                                    setRows((prev) =>
                                      prev.map((item) =>
                                        item.id === row.id
                                          ? {
                                              ...item,
                                              value: nextVal,
                                              savedSecret:
                                                nextVal.length > 0
                                                  ? false
                                                  : item.savedSecret,
                                            }
                                          : item,
                                      ),
                                    );
                                  }}
                                />
                                {canToggleReveal && (
                                  <Button
                                    type="button"
                                    variant="ghost"
                                    size="icon-xs"
                                    disabled={busy}
                                    className="absolute right-1 text-muted-foreground hover:text-foreground"
                                    aria-label={t(
                                      row.reveal
                                        ? "mcp.form.hideSecret"
                                        : "mcp.form.showSecret",
                                    )}
                                    onClick={() =>
                                      setRows((prev) =>
                                        prev.map((item) =>
                                          item.id === row.id
                                            ? { ...item, reveal: !item.reveal }
                                            : item,
                                        ),
                                      )
                                    }
                                  >
                                    {row.reveal ? <EyeOff /> : <Eye />}
                                  </Button>
                                )}
                              </div>
                              <div className="flex items-center justify-end gap-1">
                                <Button
                                  type="button"
                                  size="xs"
                                  variant="outline"
                                  disabled={busy}
                                  aria-pressed={row.secret}
                                  className={
                                    row.secret
                                      ? "h-8 gap-1 border-foreground/20 bg-control-selected px-2 text-xs font-medium text-foreground hover:bg-control-selected"
                                      : "h-8 gap-1 bg-background px-2 text-xs font-normal text-muted-foreground"
                                  }
                                  onClick={() => {
                                    clearProbeState();
                                    setRows((prev) =>
                                      prev.map((item) =>
                                        item.id === row.id
                                          ? {
                                              ...item,
                                              secret: !item.secret,
                                              reveal: false,
                                              savedSecret: !item.secret
                                                ? item.savedSecret
                                                : false,
                                            }
                                          : item,
                                      ),
                                    );
                                  }}
                                >
                                  {row.secret ? (
                                    <Lock className="size-3" />
                                  ) : (
                                    <LockOpen className="size-3" />
                                  )}
                                  {t("mcp.form.secret")}
                                </Button>
                                <Button
                                  type="button"
                                  size="icon-sm"
                                  variant="ghost"
                                  disabled={busy}
                                  className="text-muted-foreground hover:text-foreground"
                                  aria-label={t("common.delete")}
                                  onClick={() => {
                                    clearProbeState();
                                    setRows((prev) =>
                                      prev.filter((item) => item.id !== row.id),
                                    );
                                  }}
                                >
                                  <Trash2 className="size-3.5" />
                                </Button>
                              </div>
                            </div>
                          );
                        })}
                      </div>
                    )}

                    <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border/60 pt-2.5">
                      <span className="text-xs font-medium text-muted-foreground">
                        {t("mcp.toolLoading.label")}
                      </span>
                      <ToggleGroup
                        type="single"
                        variant="segmented"
                        required
                        size="sm"
                        aria-label={t("mcp.toolLoading.label")}
                        value={toolLoading}
                        disabled={busy}
                        onValueChange={(value) => {
                          if (
                            value === "auto" ||
                            value === "direct" ||
                            value === "on_demand"
                          ) {
                            setToolLoading(value);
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
                  </section>

                  {/* Card 4: Agent Scope (Same page, defaults to All Agents!) */}
                  {renderAgentScopeCard()}
                </form>
              )}

              {probeError && (
                <div
                  className={
                    probeResult?.authRequired
                      ? "flex items-start gap-2 rounded-lg border border-border bg-muted/40 px-3 py-2 text-xs text-foreground"
                      : "flex items-start gap-2 rounded-lg border border-destructive/30 bg-destructive/5 px-3 py-2 text-xs text-destructive"
                  }
                >
                  <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
                  <span className="break-all">
                    {probeResult?.authRequired
                      ? t("mcp.form.probeNeedsOAuth")
                      : probeError}
                  </span>
                </div>
              )}

              {validationError && (
                <div className="flex items-center gap-2 rounded-lg border border-destructive/30 bg-destructive/5 px-3 py-2 text-xs text-destructive">
                  <AlertCircle className="size-3.5 shrink-0" />
                  <span>{validationError}</span>
                </div>
              )}
              {activeError && <ErrorNotice error={activeError} />}
            </div>

            <DialogFooter className="mx-0 mb-0 flex-row flex-wrap items-center justify-between gap-2 rounded-none border-t border-border bg-[var(--panel-background)] px-5 py-3 sm:flex-nowrap sm:justify-between">
              <div className="flex min-w-0 items-center gap-2">
                {(mode === "form" || isEditing) && (
                  <>
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      disabled={busy || probeMutation.isPending}
                      onClick={handleTestConnection}
                    >
                      {probeMutation.isPending ? (
                        <Loader2
                          className="animate-spin"
                          data-icon="inline-start"
                        />
                      ) : (
                        <Wifi data-icon="inline-start" />
                      )}
                      {t(
                        probeMutation.isPending
                          ? "mcp.form.testingConnection"
                          : "mcp.form.testConnection",
                      )}
                    </Button>
                    {probeResult?.ok && (
                      <span className="inline-flex min-w-0 items-center gap-1 truncate text-xs font-medium text-[var(--status-positive)] tabular-nums">
                        <Check className="size-3.5 shrink-0" />
                        <span className="truncate">
                          {t("mcp.toolCountTokens", {
                            count: probeResult.toolCount,
                            tokens: formatTokenCount(
                              probeResult.estimatedTokens,
                            ),
                          })}
                        </span>
                      </span>
                    )}
                  </>
                )}
              </div>

              <div className="flex shrink-0 items-center gap-2">
                <DialogClose asChild>
                  <Button type="button" variant="ghost" disabled={busy}>
                    {t("common.cancel")}
                  </Button>
                </DialogClose>
                {mode === "json" && !isEditing ? (
                  <Button
                    type="button"
                    disabled={busy || !parsedJson.entries?.length}
                    onClick={submitJson}
                  >
                    {t("mcp.json.import", {
                      count: parsedJson.entries?.length ?? 0,
                    })}
                  </Button>
                ) : (
                  <Button
                    type="submit"
                    form={`${baseId}-form`}
                    disabled={busy}
                  >
                    {t(isEditing ? "common.save" : "mcp.form.create")}
                  </Button>
                )}
              </div>
            </DialogFooter>
          </>
        )}
      </DialogContent>
    </Dialog>
  );
}
