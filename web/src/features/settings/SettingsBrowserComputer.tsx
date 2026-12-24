import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import {
  AlertCircle,
  ArrowUpRight,
  Check,
  ChevronDown,
  ChevronRight,
  Compass,
  Copy,
  Download,
  ExternalLink,
  Lock,
  Monitor,
  RefreshCw,
  Wrench,
} from "lucide-react";
import { toast } from "sonner";
import type { QueryClient } from "@tanstack/react-query";
import { clientApi } from "@/api/client";
import { useHost } from "@/api/hostContext";
import type {
  Agent,
  AutomationEnvironment,
  BrowserCLI,
  CuaDriverSetup,
  EgoLiteSetup,
  MCPServer,
  Overview,
  ProviderInfo,
} from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import { SettingsBrowserProfiles } from "@/features/browser/SettingsBrowserProfiles";
import {
  AGENT_BROWSER_MCP_ID,
  BROWSER_CAPABILITY_MCP_IDS,
  BROWSER_MCP_PRESET_INPUTS,
  CHROME_DEVTOOLS_MCP_ID,
  CHROME_REMOTE_DEBUGGING_URL,
  CUA_DRIVER_MCP_ID,
  CUA_DRIVER_MCP_INPUT,
  CUA_DRIVER_RELEASES_URL,
  CUA_SPACES_DOWNLOAD_URL,
  PLAYWRIGHT_EXTENSION_DOCS_URL,
  PLAYWRIGHT_EXTENSION_STORE_URL,
  PLAYWRIGHT_EXTENSION_TOKEN_ENV,
  PLAYWRIGHT_MCP_ID,
  buildCuaDriverServerInput,
  buildPlaywrightServerInput,
  cuaExistingProfileEnabled,
  cuaInstallDestinationSummary,
  cuaManualInstallCommand,
  formatTokenCount,
  hasPlaywrightExtensionToken,
  isBrowserCapabilityMcpId,
  mcpEndpointSummary,
  mcpFallbackDescriptionKey,
  normalizePlaywrightExtensionToken,
  playwrightConnectionModeOf,
  type BrowserCapabilityMcpId,
  type PlaywrightConnectionMode,
} from "@/features/plugins/mcpPresets";
import {
  automationEnvironmentQuery,
  createMcpServer,
  cuaDriverSetupQuery,
  egoLiteSetupQuery,
  isCuaSetupBusy,
  isEgoSetupBusy,
  mcpServersQuery,
  openChromeBrowser,
  openMacPrivacySettings,
  probeMcpServer,
  runCuaDriverSetup,
  runEgoLiteSetup,
  setMcpServerAgentScope,
  setMcpServerEnabled,
  updateMcpServer,
  verifyCuaPermissions,
  type MacPrivacyPane,
} from "@/features/plugins/mcpQuery";
import { copyTextToClipboard } from "@/lib/clipboard";
import { cn } from "@/lib/utils";
import {
  ChromeSetupStepper,
  CuaPermissionsSublist,
  SetupQuietStatus,
  SetupReadyBar,
  SetupStep,
  type SetupStepStatus,
} from "./AutomationSetupStepper";
import {
  buildAutomationReadiness,
  isCuaDirectCaptureReady,
} from "./automationReadiness";

export type CapabilityTone = "muted" | "positive" | "attention" | "error";
export type BrowserControlMode = BrowserCapabilityMcpId;

export const browserComputerSearchFields = [
  "browserComputerDescription",
  "browserComputerBrowser",
  "browserComputerChrome",
  "browserComputerProfiles",
  "browserComputerDesktop",
  "browserComputerPermissions",
] as const;

function findBrowserServer(
  servers: readonly MCPServer[] | undefined,
  mode: BrowserControlMode,
): MCPServer | undefined {
  return servers?.find((item) => item.id === mode);
}

function activeBrowserServerFrom(
  servers: readonly MCPServer[] | undefined,
): MCPServer | undefined {
  if (!servers) return undefined;
  for (const id of BROWSER_CAPABILITY_MCP_IDS) {
    const match = servers.find((item) => item.id === id && item.enabled);
    if (match) return match;
  }
  return undefined;
}

function preferredBrowserModeFrom(
  servers: readonly MCPServer[] | undefined,
): BrowserControlMode {
  const enabled = activeBrowserServerFrom(servers);
  if (enabled && isBrowserCapabilityMcpId(enabled.id)) {
    return enabled.id;
  }
  if (servers) {
    for (const id of BROWSER_CAPABILITY_MCP_IDS) {
      if (servers.some((item) => item.id === id)) {
        return id;
      }
    }
  }
  return CHROME_DEVTOOLS_MCP_ID;
}

function browserModeDescriptionKey(mode: BrowserControlMode): string {
  switch (mode) {
    case CHROME_DEVTOOLS_MCP_ID:
      return "automation.browser.chromeModeDesc";
    case PLAYWRIGHT_MCP_ID:
      return "automation.browser.playwrightModeDesc";
    case AGENT_BROWSER_MCP_ID:
      return "automation.browser.agentBrowserModeDesc";
  }
}

export function browserCapabilityStatus(
  servers: readonly MCPServer[] | undefined,
  env: AutomationEnvironment | undefined,
  t: TFunction,
): {
  enabled: boolean;
  mode: BrowserControlMode | BrowserCLI["mode"];
  server?: MCPServer;
  tone: CapabilityTone;
  label: string;
} {
  const active = activeBrowserServerFrom(servers);
  const mode = preferredBrowserModeFrom(servers);
  if (env?.browserCLI?.enabled) {
    return {
      enabled: true,
      mode: env.browserCLI.mode,
      tone: "positive",
      label: t("automation.browser.cliEnabled"),
    };
  }
  if (!active) {
    return {
      enabled: false,
      mode,
      tone: "muted",
      label: t("automation.status.off"),
    };
  }
  if (env && !env.npxAvailable) {
    return {
      enabled: true,
      mode,
      server: active,
      tone: "attention",
      label: t("automation.browser.npxMissing"),
    };
  }
  if (mode === CHROME_DEVTOOLS_MCP_ID && env?.chrome) {
    if (env.chrome.status === "macos_permission") {
      return {
        enabled: true,
        mode,
        server: active,
        tone: "attention",
        label: t("automation.browser.permissionRequired"),
      };
    }
    if (
      env.chrome.status === "remote_debugging_off" ||
      env.chrome.status === "error"
    ) {
      return {
        enabled: true,
        mode,
        server: active,
        tone: "attention",
        label: t("automation.status.needsCheck"),
      };
    }
  }
  if (active.probe?.ok) {
    return {
      enabled: true,
      mode,
      server: active,
      tone: "positive",
      label:
        mode === CHROME_DEVTOOLS_MCP_ID
          ? t("automation.browser.chromeConnected")
          : t("automation.status.ready"),
    };
  }
  if (active.probe && !active.probe.ok) {
    return {
      enabled: true,
      mode,
      server: active,
      tone: "attention",
      label:
        active.probe.errorCode === "chrome_macos_permission"
          ? t("automation.browser.permissionRequired")
          : t("automation.status.needsCheck"),
    };
  }
  return {
    enabled: true,
    mode,
    server: active,
    tone: "attention",
    label: t("automation.browser.pendingVerify"),
  };
}

export function computerCapabilityStatus(
  cuaServer: MCPServer | undefined,
  env: AutomationEnvironment | undefined,
  t: TFunction,
): {
  enabled: boolean;
  tone: CapabilityTone;
  label: string;
  doneSteps: number;
  totalSteps: number;
} {
  const enabled = cuaServer?.enabled === true;
  const isMac = env?.os === "darwin";
  const driverReady = env?.cuaDriverAvailable === true;
  const probeOk = cuaServer?.probe?.ok === true;
  const cuaPerms = env?.cuaPermissions;
  const macPermsKnown = isMac && cuaPerms?.status === "ok";
  const macPermsReady = macPermsKnown
    ? cuaPerms.accessibility &&
      cuaPerms.screenRecording &&
      isCuaDirectCaptureReady(cuaPerms.directCaptureStatus)
    : isMac && cuaPerms?.status === "error"
      ? false
      : probeOk;
  const totalSteps = isMac ? 2 : 1;
  const doneSteps = (driverReady ? 1 : 0) + (isMac && macPermsReady ? 1 : 0);

  if (!enabled) {
    return {
      enabled: false,
      tone: "muted",
      label: t("automation.status.off"),
      doneSteps: 0,
      totalSteps,
    };
  }
  if (env && !driverReady) {
    return {
      enabled: true,
      tone: "attention",
      label: t("automation.computer.driverMissing"),
      doneSteps,
      totalSteps,
    };
  }
  if (isMac && cuaPerms?.status === "ok" && !macPermsReady) {
    return {
      enabled: true,
      tone: "attention",
      label:
        !cuaPerms.accessibility || !cuaPerms.screenRecording
          ? t("automation.browser.permissionRequired")
          : t("automation.status.needsCheck"),
      doneSteps,
      totalSteps,
    };
  }
  if (isMac && cuaPerms?.status === "error") {
    return {
      enabled: true,
      tone: "attention",
      label: t("automation.status.needsCheck"),
      doneSteps,
      totalSteps,
    };
  }
  if (probeOk) {
    return {
      enabled: true,
      tone: "positive",
      label: t("automation.status.ready"),
      doneSteps: totalSteps,
      totalSteps,
    };
  }
  if (cuaServer?.probe && !cuaServer.probe.ok) {
    return {
      enabled: true,
      tone: "attention",
      label: t("automation.status.needsCheck"),
      doneSteps,
      totalSteps,
    };
  }
  return {
    enabled: true,
    tone: "attention",
    label: t("automation.computer.pendingProbe"),
    doneSteps,
    totalSteps,
  };
}

export function browserComputerNeedsAttention(
  servers: readonly MCPServer[] | undefined,
  env: AutomationEnvironment | undefined,
): boolean {
  const readiness = buildAutomationReadiness(servers, env);
  if (readiness.requiredPendingCount > 0) return true;
  const activeBrowser = activeBrowserServerFrom(servers);
  const cua = servers?.find((s) => s.id === CUA_DRIVER_MCP_ID);
  if (activeBrowser) {
    if (env && !env.npxAvailable) return true;
    if (!activeBrowser.probe?.ok) return true;
  }
  if (cua?.enabled) {
    if (env && !env.cuaDriverAvailable) return true;
    if (!cua.probe?.ok) return true;
  }
  return false;
}

function dotClass(tone: CapabilityTone): string {
  switch (tone) {
    case "positive":
      return "bg-[var(--status-positive)]";
    case "attention":
      return "bg-[var(--status-attention)]";
    case "error":
      return "bg-destructive";
    default:
      return "bg-muted-foreground/50";
  }
}

function pillClass(tone: CapabilityTone): string {
  switch (tone) {
    case "positive":
      return "border-transparent bg-[color-mix(in_srgb,var(--status-positive)_12%,transparent)] text-[var(--status-positive)]";
    case "attention":
      return "border-transparent bg-[color-mix(in_srgb,var(--status-attention)_14%,transparent)] text-[var(--status-attention)]";
    case "error":
      return "border-transparent bg-[color-mix(in_srgb,var(--destructive)_12%,transparent)] text-destructive";
    default:
      return "border-border bg-muted/60 text-muted-foreground";
  }
}

function StatusPill({ tone, label }: { tone: CapabilityTone; label: string }) {
  return (
    <span
      className={cn(
        "inline-flex h-5 items-center gap-1.5 rounded-full border px-2 text-[11px] font-medium tabular-nums",
        pillClass(tone),
      )}
    >
      <span className={cn("size-1.5 shrink-0 rounded-full", dotClass(tone))} />
      <span>{label}</span>
    </span>
  );
}

function updateServerInCache(queryClient: QueryClient, updated: MCPServer) {
  queryClient.setQueryData<MCPServer[]>(mcpServersQuery.queryKey, (prev) => {
    if (!prev) return [updated];
    return prev.some((item) => item.id === updated.id)
      ? prev.map((item) => (item.id === updated.id ? updated : item))
      : [...prev, updated];
  });
}

function updateAgentInOverviewCache(queryClient: QueryClient, saved: Agent) {
  queryClient.setQueryData<Overview>(
    ["overview"],
    (data) =>
      data && {
        ...data,
        agents: data.agents.map((item) => (item.id === saved.id ? saved : item)),
      },
  );
}

export function SettingsBrowserComputer({
  visible,
  deviceName,
  headingId,
  agents,
  providers,
  onOpenProviders,
  onOpenMcpServers,
}: {
  visible: boolean;
  deviceName?: string;
  headingId?: string;
  agents: Agent[];
  providers: ProviderInfo[];
  onOpenProviders: (pluginId?: string) => void;
  onOpenMcpServers: (serverId?: string) => void;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const peer = host.isRemote;
  const peerNode = host.peer;
  const queryClient = host.client;
  const canEditHost = !peer;
  const canEditAgents = !peer || peerNode?.node.accessLevel === "admin";
  const canEditBrowserCLI =
    canEditHost ||
    (canEditAgents &&
      !peerNode?.node.readOnlyFs &&
      Boolean(peerNode?.node.features?.includes("browser_v1")));

  const serversQuery = useQuery({
    ...mcpServersQuery,
    enabled: visible,
  });
  const envQuery = useQuery({
    ...automationEnvironmentQuery(visible, host.id),
  });
  const cuaSetupQuery = useQuery({
    ...cuaDriverSetupQuery(visible && canEditHost),
  });

  const servers = serversQuery.data ?? [];
  const env = envQuery.data;
  const cuaSetup = cuaSetupQuery.data;
  const cuaSetupPhase = cuaSetup?.phase ?? "idle";
  const cuaInstallBusy = isCuaSetupBusy(cuaSetupPhase);

  const cuaServer = useMemo(
    () => servers.find((item) => item.id === CUA_DRIVER_MCP_ID),
    [servers],
  );
  const activeAgents = useMemo(
    () => agents.filter((item) => !item.archived),
    [agents],
  );
  const providerById = useMemo(
    () => new Map(providers.map((item) => [item.id, item])),
    [providers],
  );
  const claudeNativeChromeProviders = useMemo(
    () =>
      providers.filter(
        (item) => item.enabled && item.type === "claude" && item.chrome === true,
      ),
    [providers],
  );

  const [browserModeDraft, setBrowserModeDraft] =
    useState<BrowserControlMode | null>(null);
  const [playwrightConnectionDraft, setPlaywrightConnectionDraft] =
    useState<PlaywrightConnectionMode | null>(null);
  const [playwrightTokenDraft, setPlaywrightTokenDraft] = useState("");
  const [browserGuideOpen, setBrowserGuideOpen] = useState(false);
  const [cuaGuideOpen, setCuaGuideOpen] = useState(false);
  const [browserAgentsOpen, setBrowserAgentsOpen] = useState(false);
  const [cuaAgentsOpen, setCuaAgentsOpen] = useState(false);
  const [cuaInstallConfirmOpen, setCuaInstallConfirmOpen] = useState(false);
  const [cuaManualOpen, setCuaManualOpen] = useState<boolean | null>(null);
  const [cuaLogOpen, setCuaLogOpen] = useState<boolean | null>(null);
  const [openingPrivacy, setOpeningPrivacy] = useState<MacPrivacyPane | null>(
    null,
  );
  const [openingChrome, setOpeningChrome] = useState(false);
  const [chromeStepsExpanded, setChromeStepsExpanded] = useState(false);
  const [cuaStepsExpanded, setCuaStepsExpanded] = useState(false);
  const [recheckingAll, setRecheckingAll] = useState(false);
  const pendingFocusRecheckRef = useRef(false);
  const lastFocusRecheckAtRef = useRef(0);
  const prevChromeAllReadyRef = useRef<boolean | undefined>(undefined);
  const prevCuaAllReadyRef = useRef<boolean | undefined>(undefined);
  const prevCuaSetupPhaseRef = useRef<CuaDriverSetup["phase"] | undefined>(
    undefined,
  );
  const syncedCuaInstalledRef = useRef(false);

  const enabledBrowserServer = useMemo(
    () => activeBrowserServerFrom(servers),
    [servers],
  );
  const cli = env?.browserCLI;
  const egoStatus = env?.egoLite;
  const lastMcp = cli?.lastMcp;
  const savedMode =
    lastMcp && isBrowserCapabilityMcpId(lastMcp) && findBrowserServer(servers, lastMcp)
      ? lastMcp
      : undefined;
  const effectiveBrowserMode: BrowserControlMode =
    enabledBrowserServer && isBrowserCapabilityMcpId(enabledBrowserServer.id)
      ? enabledBrowserServer.id
      : (browserModeDraft ?? savedMode ?? preferredBrowserModeFrom(servers));
  const selectedBrowserServer = useMemo(
    () => findBrowserServer(servers, effectiveBrowserMode),
    [servers, effectiveBrowserMode],
  );
  const [cliDraft, setCliDraft] = useState<BrowserCLI["mode"] | null>(null);
  const cliMode = cliDraft ?? (cli?.enabled ? cli.mode : null);
  const cliActive = cli?.enabled && cli.mode === cliMode;
  const egoSetupQuery = useQuery({
    ...egoLiteSetupQuery(visible && canEditBrowserCLI && cliMode === "ego-lite", host.id),
  });
  const egoSetup = egoSetupQuery.data;
  const egoSetupPhase = egoSetup?.phase ?? "idle";
  const egoInstallBusy = isEgoSetupBusy(egoSetupPhase);
  const prevEgoSetupPhaseRef = useRef<EgoLiteSetup["phase"] | undefined>(undefined);
  const egoSetupMutation = useMutation({
    mutationFn: (action: "install" | "open" | "cancel") =>
      runEgoLiteSetup(action, queryClient),
    onSuccess: (next, action) => {
      queryClient.setQueryData<EgoLiteSetup>(
        egoLiteSetupQuery(true, host.id).queryKey,
        next,
      );
      if (action === "open") {
        toast.success(t("automation.browser.egoOpenedToast"));
      }
    },
    onError: (err) =>
      toast.error(err instanceof Error ? err.message : t("common.error")),
  });
  useEffect(() => {
    const prev = prevEgoSetupPhaseRef.current;
    prevEgoSetupPhaseRef.current = egoSetupPhase;
    if (isEgoSetupBusy(prev) && !isEgoSetupBusy(egoSetupPhase)) {
      void queryClient.invalidateQueries({
        queryKey: automationEnvironmentQuery(true, host.id).queryKey,
      });
      if (egoSetupPhase === "installed") {
        toast.success(t("automation.browser.egoInstalledToast"));
      }
    }
  }, [egoSetupPhase, host.id, queryClient, t]);
  useEffect(() => {
    if (
      !visible ||
      cliMode !== "ego-lite" ||
      cliActive ||
      !egoStatus?.installed ||
      egoStatus.cliAvailable
    ) {
      return;
    }
    const timer = window.setInterval(() => {
      void queryClient.invalidateQueries({
        queryKey: automationEnvironmentQuery(true, host.id).queryKey,
      });
    }, 2500);
    return () => window.clearInterval(timer);
  }, [visible, cliMode, cliActive, egoStatus?.installed, egoStatus?.cliAvailable, host.id, queryClient]);
  const browserSwitchOn = Boolean(
    enabledBrowserServer || cli?.enabled || cliDraft || browserGuideOpen,
  );
  const saveCLI = useMutation({
    mutationFn: (value: BrowserCLI) =>
      clientApi<BrowserCLI>(
        queryClient,
        "/automation/browser-cli",
        value,
        "PUT",
      ),
    onSuccess: async (saved) => {
      queryClient.setQueryData<AutomationEnvironment>(
        automationEnvironmentQuery(true, host.id).queryKey,
        (prev) => prev && { ...prev, browserCLI: saved },
      );
      setCliDraft(null);
      setBrowserGuideOpen(false);
      await queryClient.invalidateQueries({
        queryKey: mcpServersQuery.queryKey,
      });
    },
    onError: (err) =>
      toast.error(err instanceof Error ? err.message : t("common.error")),
  });
  const updateCLI = (patch: Partial<BrowserCLI>) =>
    saveCLI.mutate({
      agentScope: enabledBrowserServer?.agentScope ?? "all",
      agentIds: enabledBrowserServer
        ? agents
            .filter((a) => a.profile.mcpServers?.includes(enabledBrowserServer.id))
            .map((a) => a.id)
        : [],
      ...cli,
      enabled: true,
      mode: cliMode ?? "extension",
      ...patch,
    });
  const [cliTokenDraft, setCliTokenDraft] = useState("");
  const cliToken = normalizePlaywrightExtensionToken(cliTokenDraft);
  const cliTokenSaved = env?.browserTokenSaved === true;
  const saveCliToken = useMutation({
    mutationFn: (action: "save" | "clear" | "enable") =>
      clientApi<{ saved: boolean }>(
        queryClient,
        "/automation/browser-cli/token",
        { token: action === "clear" ? "" : cliToken },
        "PUT",
      ),
    onSuccess: ({ saved }, action) => {
      setCliTokenDraft("");
      queryClient.setQueryData<AutomationEnvironment>(
        automationEnvironmentQuery(true, host.id).queryKey,
        (prev) => prev && { ...prev, browserTokenSaved: saved },
      );
      toast.success(t(saved
        ? "automation.browser.playwrightTokenSavedToast"
        : "automation.browser.playwrightTokenClearedToast"));
      if (action === "enable") updateCLI({});
    },
    onError: (err) =>
      toast.error(err instanceof Error ? err.message : t("common.error")),
  });
  useEffect(() => {
    if (!visible || cliMode !== "extension") setCliTokenDraft("");
  }, [visible, cliMode, host.id]);
  const cliIds = cli?.agentIds ?? [];
  const cliOptions = [
    ["extension", t("automation.browser.cliExtension")],
    ["ego-lite", "Ego Lite"],
    ["standalone", t("automation.browser.cliStandalone")],
    ["agent-browser", "agent-browser"],
  ] as const;

  const cuaSwitchOn =
    cuaServer?.enabled === true || cuaGuideOpen || cuaInstallBusy;

  const bSummary = browserCapabilityStatus(servers, env, t);
  const cSummary = computerCapabilityStatus(cuaServer, env, t);
  const effectiveBrowserSummary =
    cliMode && !cliActive
      ? { tone: "attention" as const, label: t("automation.browser.pendingVerify") }
      : !bSummary.enabled && browserGuideOpen
      ? {
          tone: "attention" as const,
          label:
            env && !env.npxAvailable
              ? t("automation.browser.npxMissing")
              : t("automation.browser.pendingVerify"),
        }
      : bSummary;
  const effectiveComputerSummary = cuaInstallBusy
    ? {
        tone: "attention" as const,
        label: t("automation.computer.installingShort"),
      }
    : !cSummary.enabled && cuaGuideOpen
      ? {
          tone: "attention" as const,
          label:
            env && !env.cuaDriverAvailable
              ? t("automation.computer.driverMissing")
              : t("automation.computer.pendingProbe"),
        }
      : cSummary;

  const browserAgentCount = useMemo(
    () =>
      activeAgents.filter((a) =>
        (a.profile.mcpServers ?? []).includes(effectiveBrowserMode),
      ).length,
    [activeAgents, effectiveBrowserMode],
  );
  const cuaAgentCount = useMemo(
    () =>
      activeAgents.filter((a) =>
        (a.profile.mcpServers ?? []).includes(CUA_DRIVER_MCP_ID),
      ).length,
    [activeAgents],
  );

  async function pauseOtherBrowserServers(keepId?: BrowserControlMode) {
    for (const id of BROWSER_CAPABILITY_MCP_IDS) {
      if (id === keepId) continue;
      const existing = findBrowserServer(servers, id);
      if (existing?.enabled) {
        const paused = await setMcpServerEnabled(id, false, queryClient);
        updateServerInCache(queryClient, paused);
      }
    }
  }

  async function ensureBrowserPresetServer(
    mode: BrowserControlMode,
    options?: {
      playwrightConnection?: PlaywrightConnectionMode;
      playwrightExtensionToken?: string;
      clearPlaywrightExtensionToken?: boolean;
    },
  ): Promise<MCPServer> {
    let target = findBrowserServer(servers, mode);
    const descKey = mcpFallbackDescriptionKey(mode);
    const desc = descKey ? t(descKey) : undefined;
    if (mode === PLAYWRIGHT_MCP_ID) {
      const connMode =
        options?.playwrightConnection ??
        (target
          ? playwrightConnectionModeOf(target)
          : (playwrightConnectionDraft ?? "standalone"));
      const normalizedToken = normalizePlaywrightExtensionToken(
        options?.playwrightExtensionToken,
      );
      const wantsUpdate =
        Boolean(options?.playwrightConnection) ||
        Boolean(normalizedToken) ||
        Boolean(options?.clearPlaywrightExtensionToken);
      if (!target) {
        target = await createMcpServer(
          buildPlaywrightServerInput(undefined, connMode, {
            description: desc,
            extensionToken: normalizedToken || undefined,
          }),
          queryClient,
        );
        updateServerInCache(queryClient, target);
      } else if (wantsUpdate) {
        target = await updateMcpServer(
          PLAYWRIGHT_MCP_ID,
          buildPlaywrightServerInput(
            { ...target, enabled: true },
            connMode,
            {
              description: desc,
              extensionToken: normalizedToken || undefined,
              clearExtensionToken: options?.clearPlaywrightExtensionToken,
            },
          ),
          queryClient,
        );
        updateServerInCache(queryClient, target);
      } else if (!target.enabled) {
        target = await setMcpServerEnabled(mode, true, queryClient);
        updateServerInCache(queryClient, target);
      }
      return target;
    }
    if (!target) {
      target = await createMcpServer(
        {
          ...BROWSER_MCP_PRESET_INPUTS[mode],
          description: desc,
        },
        queryClient,
      );
      updateServerInCache(queryClient, target);
    } else if (!target.enabled) {
      target = await setMcpServerEnabled(mode, true, queryClient);
      updateServerInCache(queryClient, target);
    }
    return target;
  }

  const toggleBrowserMutation = useMutation({
    mutationFn: async (nextEnabled: boolean) => {
      if (!nextEnabled) {
        if (cli?.enabled) await saveCLI.mutateAsync({ ...cli, enabled: false });
        setCliDraft(null);
        setBrowserGuideOpen(false);
        await pauseOtherBrowserServers(undefined);
        return;
      }
      if (cli && !savedMode) {
        setCliDraft(cli.mode);
        await saveCLI.mutateAsync({ ...cli, enabled: true });
        return;
      }
      if (!servers.some((s) => isBrowserCapabilityMcpId(s.id))) {
        setCliDraft("extension");
        return;
      }
      await pauseOtherBrowserServers(effectiveBrowserMode);
      const existing = findBrowserServer(servers, effectiveBrowserMode);
      if (existing) {
        if (!existing.enabled) {
          const updated = await setMcpServerEnabled(
            effectiveBrowserMode,
            true,
            queryClient,
          );
          updateServerInCache(queryClient, updated);
        }
        setBrowserGuideOpen(false);
        return;
      }
      if (
        effectiveBrowserMode === CHROME_DEVTOOLS_MCP_ID ||
        env?.npxAvailable === false
      ) {
        setBrowserGuideOpen(true);
        return;
      }
      await ensureBrowserPresetServer(effectiveBrowserMode);
      setBrowserGuideOpen(false);
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({
        queryKey: mcpServersQuery.queryKey,
      });
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    },
  });

  const switchBrowserModeMutation = useMutation({
    mutationFn: async (nextMode: BrowserControlMode) => {
      if (cli?.enabled && !findBrowserServer(servers, nextMode)) {
        await saveCLI.mutateAsync({ ...cli, enabled: false });
      }
      setCliDraft(null);
      setBrowserModeDraft(nextMode);
      await pauseOtherBrowserServers(nextMode);
      const existing = findBrowserServer(servers, nextMode);
      if (existing) {
        if (!existing.enabled) {
          const updated = await setMcpServerEnabled(
            nextMode,
            true,
            queryClient,
          );
          updateServerInCache(queryClient, updated);
          if (cli?.enabled) await envQuery.refetch();
        }
        setBrowserGuideOpen(false);
        return;
      }
      if (nextMode === CHROME_DEVTOOLS_MCP_ID || env?.npxAvailable === false) {
        setBrowserGuideOpen(true);
        return;
      }
      await ensureBrowserPresetServer(nextMode);
      setBrowserGuideOpen(false);
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({
        queryKey: mcpServersQuery.queryKey,
      });
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    },
  });

  const connectBrowserMutation = useMutation({
    mutationFn: async (mode: BrowserControlMode) => {
      await pauseOtherBrowserServers(mode);
      const pendingToken =
        mode === PLAYWRIGHT_MCP_ID
          ? normalizePlaywrightExtensionToken(playwrightTokenDraft)
          : "";
      const pwConn =
        mode === PLAYWRIGHT_MCP_ID
          ? (findBrowserServer(servers, PLAYWRIGHT_MCP_ID)
              ? playwrightConnectionModeOf(
                  findBrowserServer(servers, PLAYWRIGHT_MCP_ID),
                )
              : (playwrightConnectionDraft ?? "standalone"))
          : undefined;
      await ensureBrowserPresetServer(
        mode,
        mode === PLAYWRIGHT_MCP_ID
          ? {
              playwrightConnection:
                pendingToken && pwConn === "extension" ? "extension" : undefined,
              playwrightExtensionToken:
                pendingToken && pwConn === "extension"
                  ? pendingToken
                  : undefined,
            }
          : undefined,
      );
      if (pendingToken && pwConn === "extension") {
        setPlaywrightTokenDraft("");
      }
      setBrowserGuideOpen(false);
      const probed = await probeMcpServer(mode, queryClient);
      updateServerInCache(queryClient, probed);
      return probed;
    },
    onSuccess: (probed) => {
      void queryClient.invalidateQueries({ queryKey: mcpServersQuery.queryKey });
      void envQuery.refetch();
      if (probed.probe?.ok) {
        toast.success(
          t("mcp.toast.probeOk", {
            name: probed.name,
            count: probed.probe.toolCount,
          }),
        );
        if (probed.agentScope !== "all" && browserAgentCount === 0) {
          setBrowserAgentsOpen(true);
        }
      } else if (probed.probe?.errorCode === "chrome_macos_permission") {
        toast.error(t("automation.browser.chromeMacPermissionTitle"));
      } else if (probed.probe?.errorCode === "chrome_remote_debugging_off") {
        toast.error(t("automation.browser.chromeRemoteDebuggingOffDesc"));
      } else if (probed.probe?.error) {
        toast.error(probed.probe.error);
      }
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    },
  });

  const switchPlaywrightConnectionMutation = useMutation({
    mutationFn: async (nextConn: PlaywrightConnectionMode) => {
      setPlaywrightConnectionDraft(nextConn);
      const existing = findBrowserServer(servers, PLAYWRIGHT_MCP_ID);
      if (!existing) {
        if (nextConn === "extension") {
          setBrowserGuideOpen(true);
        }
        return null;
      }
      await pauseOtherBrowserServers(PLAYWRIGHT_MCP_ID);
      const updated = await ensureBrowserPresetServer(PLAYWRIGHT_MCP_ID, {
        playwrightConnection: nextConn,
      });
      setBrowserGuideOpen(false);
      return updated;
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: mcpServersQuery.queryKey });
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    },
  });

  const savePlaywrightTokenMutation = useMutation({
    mutationFn: async (action: { token?: string; clear?: boolean }) => {
      await pauseOtherBrowserServers(PLAYWRIGHT_MCP_ID);
      const updated = await ensureBrowserPresetServer(PLAYWRIGHT_MCP_ID, {
        playwrightConnection: "extension",
        playwrightExtensionToken: action.clear ? undefined : action.token,
        clearPlaywrightExtensionToken: action.clear,
      });
      setBrowserGuideOpen(false);
      return { updated, cleared: Boolean(action.clear) };
    },
    onSuccess: ({ cleared }) => {
      setPlaywrightTokenDraft("");
      void queryClient.invalidateQueries({ queryKey: mcpServersQuery.queryKey });
      toast.success(
        t(
          cleared
            ? "automation.browser.playwrightTokenClearedToast"
            : "automation.browser.playwrightTokenSavedToast",
        ),
      );
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    },
  });

  const toggleComputerMutation = useMutation({
    mutationFn: async (nextEnabled: boolean) => {
      if (!nextEnabled) {
        setCuaGuideOpen(false);
        if (cuaServer?.enabled) {
          const updated = await setMcpServerEnabled(
            CUA_DRIVER_MCP_ID,
            false,
            queryClient,
          );
          updateServerInCache(queryClient, updated);
        }
        return;
      }
      setCuaGuideOpen(true);
      if (cuaServer) {
        if (!cuaServer.enabled) {
          const updated = await setMcpServerEnabled(
            CUA_DRIVER_MCP_ID,
            true,
            queryClient,
          );
          updateServerInCache(queryClient, updated);
        }
      } else if (env?.cuaDriverAvailable) {
        const created = await createMcpServer(
          {
            ...CUA_DRIVER_MCP_INPUT,
            description: t("automation.computer.cuaDriverDesc"),
          },
          queryClient,
        );
        updateServerInCache(queryClient, created);
      }
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: mcpServersQuery.queryKey });
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    },
  });

  const probeCuaMutation = useMutation({
    mutationFn: async () => {
      const latestEnv = (await envQuery.refetch()).data ?? env;
      if (latestEnv && !latestEnv.cuaDriverAvailable) {
        return null;
      }
      let target = cuaServer;
      if (!target) {
        target = await createMcpServer(
          {
            ...CUA_DRIVER_MCP_INPUT,
            description: t("automation.computer.cuaDriverDesc"),
          },
          queryClient,
        );
        updateServerInCache(queryClient, target);
      } else if (!target.enabled) {
        target = await setMcpServerEnabled(CUA_DRIVER_MCP_ID, true, queryClient);
        updateServerInCache(queryClient, target);
      }
      const probed = await probeMcpServer(CUA_DRIVER_MCP_ID, queryClient);
      updateServerInCache(queryClient, probed);
      return probed;
    },
    onSuccess: (probed) => {
      void queryClient.invalidateQueries({ queryKey: mcpServersQuery.queryKey });
      void envQuery.refetch();
      if (!probed) {
        toast.info(t("automation.computer.driverStillMissing"));
        return;
      }
      if (probed.probe?.ok) {
        toast.success(
          t("mcp.toast.probeOk", {
            name: probed.name,
            count: probed.probe.toolCount,
          }),
        );
        if (probed.agentScope !== "all" && cuaAgentCount === 0) {
          setCuaAgentsOpen(true);
        }
      } else if (probed.probe?.error) {
        toast.error(probed.probe.error);
      }
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    },
  });

  const cuaSetupMutation = useMutation({
    mutationFn: (action: "install" | "cancel") => runCuaDriverSetup(action),
    onSuccess: (next, action) => {
      queryClient.setQueryData(cuaDriverSetupQuery().queryKey, next);
      if (action === "install") {
        setCuaGuideOpen(true);
        setCuaInstallConfirmOpen(false);
        setCuaLogOpen(null);
      }
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    },
  });

  // Refresh environment & MCP server state once a host Cua Driver install ends.
  const cuaSetupVersion = cuaSetup?.version;
  const refetchEnvForInstall = envQuery.refetch;
  const refetchServersForInstall = serversQuery.refetch;
  useEffect(() => {
    const prev = prevCuaSetupPhaseRef.current;
    prevCuaSetupPhaseRef.current = cuaSetupPhase;
    if (!canEditHost) return;
    if (cuaSetupPhase === "installed") {
      if (isCuaSetupBusy(prev)) {
        syncedCuaInstalledRef.current = true;
        toast.success(
          t("automation.computer.installSuccessToast", {
            version: cuaSetupVersion ? ` (v${cuaSetupVersion})` : "",
          }),
        );
        void Promise.all([
          refetchEnvForInstall(),
          refetchServersForInstall(),
        ]).then(([, serversRes]) => {
          const updatedCua = serversRes.data?.find(
            (item) => item.id === CUA_DRIVER_MCP_ID,
          );
          if (
            updatedCua?.probe?.ok &&
            updatedCua.agentScope !== "all" &&
            cuaAgentCount === 0
          ) {
            setCuaAgentsOpen(true);
          }
        });
      } else if (
        !syncedCuaInstalledRef.current &&
        env &&
        !env.cuaDriverAvailable
      ) {
        syncedCuaInstalledRef.current = true;
        void refetchEnvForInstall();
        void refetchServersForInstall();
      }
    } else {
      syncedCuaInstalledRef.current = false;
      if (cuaSetupPhase === "cancelled" && isCuaSetupBusy(prev)) {
        toast.info(t("automation.computer.installCancelledToast"));
      }
    }
  }, [
    canEditHost,
    cuaAgentCount,
    cuaSetupPhase,
    cuaSetupVersion,
    env,
    refetchEnvForInstall,
    refetchServersForInstall,
    t,
  ]);

  const setBrowserScopeMutation = useMutation({
    mutationFn: async (nextScope: "all" | "selected") => {
      const updated = await setMcpServerAgentScope(
        effectiveBrowserMode,
        nextScope,
        queryClient,
      );
      updateServerInCache(queryClient, updated);
      return nextScope;
    },
    onSuccess: (nextScope) => {
      if (nextScope === "selected") {
        setBrowserAgentsOpen(true);
      }
      void queryClient.invalidateQueries({ queryKey: mcpServersQuery.queryKey });
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    },
  });

  const setCuaScopeMutation = useMutation({
    mutationFn: async (nextScope: "all" | "selected") => {
      const updated = await setMcpServerAgentScope(
        CUA_DRIVER_MCP_ID,
        nextScope,
        queryClient,
      );
      updateServerInCache(queryClient, updated);
      return nextScope;
    },
    onSuccess: (nextScope) => {
      if (nextScope === "selected") {
        setCuaAgentsOpen(true);
      }
      void queryClient.invalidateQueries({ queryKey: mcpServersQuery.queryKey });
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    },
  });

  const batchAgentsMutation = useMutation({
    mutationFn: async ({
      enabled,
      serverId,
    }: {
      enabled: boolean;
      serverId: string;
    }) => {
      const eligible = activeAgents.filter((agent) => {
        const runtime = providerById.get(agent.profile.provider);
        const mcpSupported = !runtime || runtime.capabilities.mcp;
        if (!mcpSupported) return false;
        const has = (agent.profile.mcpServers ?? []).includes(serverId);
        return has !== enabled;
      });
      const updated: Agent[] = [];
      for (const agent of eligible) {
        const current = agent.profile.mcpServers ?? [];
        const next = enabled
          ? [...current, serverId]
          : current.filter((item) => item !== serverId);
        const saved = await host.api<Agent>(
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
      return updated;
    },
    onSuccess: async (savedList) => {
      if (savedList.length === 0) return;
      await queryClient.cancelQueries({ queryKey: ["overview"] });
      for (const saved of savedList) {
        updateAgentInOverviewCache(queryClient, saved);
      }
      void queryClient.invalidateQueries({ queryKey: ["overview"] });
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    },
  });

  const readiness = useMemo(
    () =>
      buildAutomationReadiness(servers, env, {
        chromeGuideActive:
          browserGuideOpen && effectiveBrowserMode === CHROME_DEVTOOLS_MCP_ID,
        cuaGuideActive: cuaGuideOpen,
      }),
    [servers, env, browserGuideOpen, effectiveBrowserMode, cuaGuideOpen],
  );

  // Auto-collapse each capability stepper once all its required checks turn green.
  const chromeAllReady = readiness.chrome?.allReady ?? false;
  useEffect(() => {
    const prev = prevChromeAllReadyRef.current;
    prevChromeAllReadyRef.current = chromeAllReady;
    if (prev !== undefined && prev !== chromeAllReady) {
      setChromeStepsExpanded(false);
    }
  }, [chromeAllReady]);

  const cuaAllReady = readiness.cua?.allReady ?? false;
  useEffect(() => {
    const prev = prevCuaAllReadyRef.current;
    prevCuaAllReadyRef.current = cuaAllReady;
    if (prev !== undefined && prev !== cuaAllReady) {
      setCuaStepsExpanded(false);
    }
  }, [cuaAllReady]);

  const verifyCuaCaptureMutation = useMutation({
    mutationFn: () => verifyCuaPermissions(queryClient),
    onSuccess: (nextEnv) => {
      queryClient.setQueryData(
        automationEnvironmentQuery(true, host.id).queryKey,
        nextEnv,
      );
      if (nextEnv.cuaPermissions?.directCaptureStatus === "ready") {
        toast.success(t("automation.readiness.captureVerifiedToast"));
      } else {
        pendingFocusRecheckRef.current = true;
        toast.info(t("automation.readiness.capturePendingToast"));
      }
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    },
  });

  const toggleCuaExistingProfileMutation = useMutation({
    mutationFn: async (enabled: boolean) => {
      const input = buildCuaDriverServerInput(cuaServer, {
        existingProfile: enabled,
        description: t("automation.computer.cuaDriverDesc"),
      });
      let saved: MCPServer;
      if (cuaServer) {
        saved = await updateMcpServer(CUA_DRIVER_MCP_ID, input, queryClient);
      } else {
        saved = await createMcpServer(input, queryClient);
      }
      updateServerInCache(queryClient, saved);
      try {
        const probed = await probeMcpServer(CUA_DRIVER_MCP_ID, queryClient);
        updateServerInCache(queryClient, probed);
      } catch {
        // The MCP config change and daemon stop already took effect; recheck will reflect probe status.
      }
      return enabled;
    },
    onSuccess: (enabled) => {
      void queryClient.invalidateQueries({ queryKey: mcpServersQuery.queryKey });
      void envQuery.refetch();
      toast.success(
        t(
          enabled
            ? "automation.readiness.existingProfileOnToast"
            : "automation.readiness.existingProfileOffToast",
        ),
      );
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    },
  });

  const refetchEnv = envQuery.refetch;
  const probeCuaPending = probeCuaMutation.isPending;
  const connectBrowserPending = connectBrowserMutation.isPending;
  const runFullRecheck = useCallback(
    async (opts?: { fromFocus?: boolean }) => {
      if (recheckingAll) return;
      const beforeReady = readiness.readyCount;
      setRecheckingAll(true);
      try {
        const envRes = await refetchEnv();
        const freshEnv = envRes.data ?? env;

        let latestServers = servers;
        if (canEditHost) {
          const chromeSrv = servers.find(
            (item) => item.id === CHROME_DEVTOOLS_MCP_ID && item.enabled,
          );
          if (
            chromeSrv &&
            !chromeSrv.probe?.ok &&
            freshEnv?.chrome?.status === "ready" &&
            !connectBrowserPending
          ) {
            try {
              const probed = await probeMcpServer(
                CHROME_DEVTOOLS_MCP_ID,
                queryClient,
              );
              updateServerInCache(queryClient, probed);
              latestServers = latestServers.map((item) =>
                item.id === probed.id ? probed : item,
              );
            } catch {
              // ignore; live readiness state already reflects current environment
            }
          }
          const activeCua = servers.find(
            (item) => item.id === CUA_DRIVER_MCP_ID && item.enabled,
          );
          if (
            activeCua &&
            !activeCua.probe?.ok &&
            freshEnv?.cuaDriverAvailable &&
            !probeCuaPending
          ) {
            try {
              const probed = await probeMcpServer(
                CUA_DRIVER_MCP_ID,
                queryClient,
              );
              updateServerInCache(queryClient, probed);
              latestServers = latestServers.map((item) =>
                item.id === probed.id ? probed : item,
              );
            } catch {
              // ignore
            }
          }
        }

        const nextReadiness = buildAutomationReadiness(
          latestServers,
          freshEnv,
          {
            chromeGuideActive:
              browserGuideOpen &&
              effectiveBrowserMode === CHROME_DEVTOOLS_MCP_ID,
            cuaGuideActive: cuaGuideOpen,
          },
        );
        if (opts?.fromFocus) {
          const gained = nextReadiness.readyCount - beforeReady;
          if (gained > 0) {
            toast.success(
              t("automation.readiness.autoResolvedToast", { count: gained }),
            );
          }
        } else if (nextReadiness.totalCount > 0) {
          toast.info(
            t("automation.readiness.recheckedToast", {
              done: nextReadiness.readyCount,
              total: nextReadiness.totalCount,
            }),
          );
        }
      } finally {
        setRecheckingAll(false);
      }
    },
    [
      recheckingAll,
      readiness.readyCount,
      refetchEnv,
      env,
      servers,
      canEditHost,
      connectBrowserPending,
      queryClient,
      probeCuaPending,
      browserGuideOpen,
      effectiveBrowserMode,
      cuaGuideOpen,
      t,
    ],
  );

  // Automatically run a full host readiness recheck when returning from macOS System Settings or Chrome.
  useEffect(() => {
    if (!visible || peer) return;
    const onFocus = () => {
      const armed = pendingFocusRecheckRef.current;
      const nowMs = Date.now();
      if (!armed) {
        if (readiness.requiredPendingCount === 0) return;
        if (nowMs - lastFocusRecheckAtRef.current < 2000) return;
      }
      pendingFocusRecheckRef.current = false;
      lastFocusRecheckAtRef.current = nowMs;
      void runFullRecheck({ fromFocus: true });
    };
    window.addEventListener("focus", onFocus);
    return () => window.removeEventListener("focus", onFocus);
  }, [visible, peer, readiness.requiredPendingCount, runFullRecheck]);

  const toggleAgentMcpMutation = useMutation({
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
      updateAgentInOverviewCache(queryClient, saved);
      void queryClient.invalidateQueries({ queryKey: ["overview"] });
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    },
  });

  async function handleOpenPrivacy(
    pane: MacPrivacyPane,
    recheckTarget: "cua" | "chrome" = "cua",
  ) {
    setOpeningPrivacy(pane);
    try {
      await openMacPrivacySettings(pane);
      pendingFocusRecheckRef.current = true;
      toast.info(
        t(
          recheckTarget === "chrome"
            ? "automation.browser.openedPrivacyToast"
            : "automation.computer.openedPrivacyToast",
        ),
      );
    } catch (err) {
      toast.error(err instanceof Error ? err.message : t("common.error"));
    } finally {
      setOpeningPrivacy(null);
    }
  }

  function handleCopyChromeDebugUrl() {
    pendingFocusRecheckRef.current = true;
    void copyTextToClipboard(CHROME_REMOTE_DEBUGGING_URL).then(
      () => toast.success(t("automation.readiness.copiedDebugUrlToast")),
      () => toast.error(t("automations.copyFailed")),
    );
  }

  async function handleOpenChromeDebug() {
    pendingFocusRecheckRef.current = true;
    const copied = await copyTextToClipboard(CHROME_REMOTE_DEBUGGING_URL).then(
      () => true,
      () => false,
    );
    if (!canEditHost) {
      if (copied) {
        toast.success(t("automation.readiness.copiedDebugUrlToast"));
      } else {
        toast.error(t("automations.copyFailed"));
      }
      return;
    }
    setOpeningChrome(true);
    try {
      await openChromeBrowser(queryClient);
      const shortcut = t(
        isMac
          ? "automation.stepper.pasteShortcutMac"
          : "automation.stepper.pasteShortcutOther",
      );
      toast.success(
        copied
          ? t("automation.stepper.openedChromeToast", { shortcut })
          : t("automation.stepper.openedChromeManualToast"),
      );
    } catch {
      if (copied) {
        toast.success(t("automation.readiness.copiedDebugUrlToast"));
      } else {
        toast.error(t("automations.copyFailed"));
      }
    } finally {
      setOpeningChrome(false);
    }
  }

  function copyText(text: string) {
    void copyTextToClipboard(text).then(
      () => toast.success(t("common.copied")),
      () => toast.error(t("automations.copyFailed")),
    );
  }

  const cuaManualCommand = cuaManualInstallCommand(env?.os);
  const cuaInstallDestination = cuaInstallDestinationSummary(env?.os);
  const showCuaManual =
    cuaManualOpen ??
    (env?.cuaDriverInstallable === false || cuaSetupPhase === "failed");
  const showCuaLog = cuaLogOpen ?? cuaSetupPhase === "failed";
  const cuaVersionLabel = cuaSetup?.version ? ` (v${cuaSetup.version})` : "";

  const hostName =
    (peer ? peerNode?.node.name : deviceName)?.trim() ||
    t("textModels.host.unnamed");
  const hostDisplay = t(
    peer ? "textModels.host.remote" : "textModels.host.local",
    { name: hostName },
  );
  const isMac = env?.os === "darwin";
  const browserAssignedAgents = useMemo(
    () =>
      activeAgents.filter((a) =>
        (a.profile.mcpServers ?? []).includes(effectiveBrowserMode),
      ),
    [activeAgents, effectiveBrowserMode],
  );
  const cuaAssignedAgents = useMemo(
    () =>
      activeAgents.filter((a) =>
        (a.profile.mcpServers ?? []).includes(CUA_DRIVER_MCP_ID),
      ),
    [activeAgents],
  );
  const browserBusy =
    saveCliToken.isPending ||
    saveCLI.isPending ||
    envQuery.isPending ||
    toggleBrowserMutation.isPending ||
    switchBrowserModeMutation.isPending ||
    switchPlaywrightConnectionMutation.isPending;
  const effectiveBrowserScope: "all" | "selected" = selectedBrowserServer
    ? selectedBrowserServer.agentScope === "all"
      ? "all"
      : "selected"
    : "all";
  const playwrightServer = useMemo(
    () => findBrowserServer(servers, PLAYWRIGHT_MCP_ID),
    [servers],
  );
  const playwrightConnectionMode: PlaywrightConnectionMode = playwrightServer
    ? playwrightConnectionModeOf(playwrightServer)
    : (playwrightConnectionDraft ?? "standalone");
  const playwrightHasSavedToken = hasPlaywrightExtensionToken(playwrightServer);
  const normalizedPlaywrightTokenDraft =
    normalizePlaywrightExtensionToken(playwrightTokenDraft);
  const selectedBrowserPreset =
    effectiveBrowserMode === PLAYWRIGHT_MCP_ID
      ? buildPlaywrightServerInput(playwrightServer, playwrightConnectionMode)
      : BROWSER_MCP_PRESET_INPUTS[effectiveBrowserMode];
  const selectedBrowserEndpoint = selectedBrowserServer
    ? mcpEndpointSummary(selectedBrowserServer)
    : mcpEndpointSummary(selectedBrowserPreset);
  const cuaScope: "all" | "selected" = cuaServer
    ? cuaServer.agentScope === "all"
      ? "all"
      : "selected"
    : "all";
  const cuaExistingProfileOn = cuaExistingProfileEnabled(cuaServer);
  const cuaReadiness = readiness.cua;
  const cuaHasMacPermsStage =
    isMac && Boolean(cuaReadiness && cuaReadiness.macPermissions.length > 0);
  const cuaDriverStageStatus: SetupStepStatus =
    env?.cuaDriverAvailable && cuaServer?.probe?.ok
      ? "ok"
      : !cuaInstallBusy &&
          (cuaSetupPhase === "failed" ||
            (cuaServer?.probe && !cuaServer.probe.ok))
        ? "error"
        : "active";
  const cuaMacPermsStageStatus: SetupStepStatus = !env?.cuaDriverAvailable
    ? "waiting"
    : cuaReadiness?.macPermissionsAllOk
      ? "ok"
      : cuaReadiness?.macPermissionsError
        ? "error"
        : "active";
  const cuaResponsibleApp = cuaReadiness?.macApp
    ? cuaReadiness.macApp.endsWith(".app")
      ? cuaReadiness.macApp
      : `${cuaReadiness.macApp}.app`
    : "CuaDriver.app";
  const cuaDriverTargetChip = cuaSetup?.version
    ? `cua-driver v${cuaSetup.version}`
    : "cua-driver";

  return (
    <div className="flex flex-col gap-6">
      <header className="flex flex-col gap-2">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <h2 id={headingId}>{t("settings.browserComputer")}</h2>
          <span className="inline-flex h-[26px] items-center gap-1.5 rounded-full border border-[var(--surface-border)] bg-[var(--panel-background)] px-2.5 text-xs text-muted-foreground">
            <Monitor className="size-3.5 shrink-0" aria-hidden="true" />
            <span className="truncate">{hostDisplay}</span>
          </span>
        </div>
        <p className="text-[13px] leading-relaxed text-muted-foreground">
          {t("settings.browserComputerDescription")}
        </p>
      </header>

      {peer && (
        <div className="flex items-start gap-2.5 rounded-lg border border-[color-mix(in_srgb,var(--status-attention)_28%,transparent)] bg-[color-mix(in_srgb,var(--status-attention)_10%,transparent)] px-3.5 py-2.5 text-xs leading-relaxed text-foreground">
          <Lock
            className="mt-0.5 size-3.5 shrink-0 text-[var(--status-attention)]"
            aria-hidden="true"
          />
          <span>{t("automation.peerReadOnlyBanner")}</span>
        </div>
      )}

      {/* Browser Control Card */}
      <section
        className="flex flex-col gap-2"
        aria-labelledby="automation-browser-heading"
      >
        <div className="flex flex-wrap items-center justify-between gap-2 px-0.5">
          <h3 id="automation-browser-heading" className="text-sm font-semibold">
            {t("automation.browser.sectionTitle")}
          </h3>
          <StatusPill
            tone={effectiveBrowserSummary.tone}
            label={effectiveBrowserSummary.label}
          />
        </div>

        <div className="panel-surface divide-y divide-border overflow-hidden rounded-[10px]">
          <div className="flex flex-wrap items-center justify-between gap-3 px-4 py-3.5">
            <div className="flex min-w-0 flex-1 items-start gap-3">
              <span className="mt-0.5 flex size-8 shrink-0 items-center justify-center rounded-lg border border-border bg-background text-foreground">
                <Compass className="size-4" aria-hidden="true" />
              </span>
              <div className="min-w-0 flex-1">
                <div className="text-sm font-medium leading-snug">
                  {t("automation.browser.enableTitle")}
                </div>
                <p className="mt-0.5 text-xs leading-relaxed text-muted-foreground">
                  {t("automation.browser.enableDesc")}
                </p>
              </div>
            </div>
            <Switch
              aria-label={t("automation.browser.enableTitle")}
              checked={browserSwitchOn}
              disabled={!canEditBrowserCLI || browserBusy || serversQuery.isPending}
              onCheckedChange={(checked) =>
                toggleBrowserMutation.mutate(checked)
              }
            />
          </div>

          {browserSwitchOn && (
            <>
              <div className="flex flex-wrap items-center justify-between gap-3 px-4 py-3">
                <div className="min-w-0 flex-[1_1_18rem]">
                  <div className="text-[13.5px] font-medium">
                    {t("automation.browser.modeTitle")}
                  </div>
                  <p className="mt-0.5 text-xs leading-relaxed text-muted-foreground">
                    {cliMode
                      ? t(`automation.browser.cliDesc.${cliMode}`)
                      : t(browserModeDescriptionKey(effectiveBrowserMode))}
                  </p>
                </div>
                <ToggleGroup
                  type="single"
                  variant="segmented"
                  size="sm"
                  style={{ flexWrap: "wrap" }}
                  aria-label={t("automation.browser.modeTitle")}
                  value={cliMode ? "cli-" + cliMode : effectiveBrowserMode}
                  disabled={!canEditBrowserCLI || browserBusy}
                  onValueChange={(value) => {
                    const option = cliOptions.find(
                      ([mode]) => "cli-" + mode === value,
                    );
                    if (option) setCliDraft(option[0]);
                    else if (
                      isBrowserCapabilityMcpId(value) &&
                      (cliMode || value !== effectiveBrowserMode)
                    )
                      switchBrowserModeMutation.mutate(value);
                  }}
                >
                  {cliOptions.map(([mode, label]) => (
                    <ToggleGroupItem key={mode} value={"cli-" + mode}>
                      {label}
                    </ToggleGroupItem>
                  ))}
                  <ToggleGroupItem value={CHROME_DEVTOOLS_MCP_ID}>
                    {t("automation.browser.modeChrome")}
                  </ToggleGroupItem>
                  {servers
                    .filter(
                      (s) =>
                        s.id === PLAYWRIGHT_MCP_ID ||
                        s.id === AGENT_BROWSER_MCP_ID,
                    )
                    .map((s) => (
                      <ToggleGroupItem key={s.id} value={s.id}>
                        {s.name} MCP
                      </ToggleGroupItem>
                    ))}
                </ToggleGroup>
              </div>

              {cliMode && (
                <>
                  {cliMode === "ego-lite" ? (
                    <div className="flex flex-col gap-2 px-4 py-3">
                      <div className="flex flex-wrap items-center gap-3">
                        <div className="min-w-0 flex-1 text-xs leading-relaxed text-muted-foreground">
                          {egoInstallBusy ? (
                            <span className="inline-flex items-center gap-1.5 text-foreground">
                              <RefreshCw className="size-3.5 animate-spin" />
                              {t(`automation.browser.egoPhase.${egoSetupPhase}`)}
                            </span>
                          ) : cliActive ? (
                            t("automation.browser.cliReady")
                          ) : egoStatus?.cliAvailable ? (
                            <span className="inline-flex items-center gap-1.5">
                              <span className="size-1.5 shrink-0 rounded-full bg-[var(--status-positive)]" />
                              {t("automation.browser.egoCliReady", {
                                version: egoStatus.version ? ` v${egoStatus.version}` : "",
                              })}
                            </span>
                          ) : egoStatus?.installed ? (
                            t("automation.browser.egoOnboardingHint", {
                              version: egoStatus.version ? ` v${egoStatus.version}` : "",
                            })
                          ) : egoStatus?.installable ? (
                            <>
                              {t("automation.browser.egoOneClickHint")}{" "}
                              <a
                                className="underline underline-offset-2 text-foreground"
                                target="_blank"
                                rel="noreferrer"
                                href="https://lite.ego.app/"
                              >
                                {t("automation.browser.egoManualLink")}
                              </a>
                            </>
                          ) : (
                            <>
                              <a
                                className="mr-2 underline underline-offset-2 text-foreground"
                                target="_blank"
                                rel="noreferrer"
                                href={
                                  env?.os === "windows"
                                    ? "https://cdn.ego.app/setup/windows/x64/egoliteSetup-Y7MbxKIuhzFB.exe"
                                    : "https://lite.ego.app/"
                                }
                              >
                                {t("automation.browser.installEgo")}
                              </a>
                              {t(
                                env?.os === "linux"
                                  ? "automation.browser.egoUnsupportedLinux"
                                  : "automation.browser.egoSetup",
                              )}
                            </>
                          )}
                        </div>
                        {!cliActive && (
                          <div className="flex shrink-0 flex-wrap items-center gap-1.5">
                            {egoInstallBusy ? (
                              <Button
                                size="sm"
                                variant="ghost"
                                disabled={!canEditBrowserCLI || egoSetupMutation.isPending}
                                onClick={() => egoSetupMutation.mutate("cancel")}
                              >
                                {t("common.cancel")}
                              </Button>
                            ) : !egoStatus?.installed && egoStatus?.installable ? (
                              <>
                                <Button
                                  size="sm"
                                  disabled={!canEditBrowserCLI || browserBusy || egoSetupMutation.isPending}
                                  onClick={() => egoSetupMutation.mutate("install")}
                                >
                                  <Download className="mr-1.5 size-3.5" />
                                  {t("automation.browser.egoOneClickInstall")}
                                </Button>
                                <Button
                                  size="sm"
                                  variant="outline"
                                  disabled={!canEditBrowserCLI || browserBusy}
                                  onClick={() => updateCLI({})}
                                >
                                  {saveCLI.isPending
                                    ? t("automation.browser.cliChecking")
                                    : t("automation.browser.cliEnable")}
                                </Button>
                              </>
                            ) : egoStatus?.installed && !egoStatus?.cliAvailable ? (
                              <>
                                <Button
                                  size="sm"
                                  disabled={!canEditBrowserCLI || egoSetupMutation.isPending}
                                  onClick={() => egoSetupMutation.mutate("open")}
                                >
                                  <ExternalLink className="mr-1.5 size-3.5" />
                                  {t("automation.browser.egoOpenApp")}
                                </Button>
                                <Button
                                  size="sm"
                                  variant="outline"
                                  disabled={!canEditBrowserCLI || browserBusy}
                                  onClick={() => updateCLI({})}
                                >
                                  {saveCLI.isPending
                                    ? t("automation.browser.cliChecking")
                                    : t("automation.browser.cliEnable")}
                                </Button>
                              </>
                            ) : (
                              <Button
                                size="sm"
                                disabled={!canEditBrowserCLI || browserBusy}
                                onClick={() => updateCLI({})}
                              >
                                {saveCLI.isPending
                                  ? t("automation.browser.cliChecking")
                                  : t("automation.browser.cliEnable")}
                              </Button>
                            )}
                          </div>
                        )}
                      </div>
                      {egoSetupPhase === "failed" && egoSetup?.error && (
                        <div className="flex items-start gap-2 rounded-md border border-border bg-muted/40 px-3 py-2 text-xs text-destructive">
                          <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
                          <span className="min-w-0 flex-1 break-words">
                            {egoSetup.error}
                          </span>
                        </div>
                      )}
                    </div>
                  ) : (
                  <div className="flex flex-wrap items-center gap-3 px-4 py-3">
                    <div className="min-w-0 flex-1 text-xs leading-relaxed text-muted-foreground">
                      {cliMode === "extension" && (
                        <a
                          className="mr-2 underline underline-offset-2 text-foreground"
                          target="_blank"
                          rel="noreferrer"
                          href={PLAYWRIGHT_EXTENSION_STORE_URL}
                        >
                          {t("automation.browser.playwrightExtStep1Title")}
                        </a>
                      )}
                      {cliActive
                        ? t(cliMode === "extension" && cliTokenSaved
                            ? "automation.browser.cliAutoReady"
                            : "automation.browser.cliReady")
                        : t("automation.browser.cliSetup")}
                    </div>
                    {!cliActive && (
                      <Button
                        size="sm"
                        disabled={!canEditBrowserCLI || browserBusy || (cliMode === "extension" && !!cliTokenDraft && !cliToken)}
                        onClick={() => cliMode === "extension" && cliToken
                          ? saveCliToken.mutate("enable")
                          : updateCLI({})}
                      >
                        {saveCLI.isPending
                          ? t("automation.browser.cliChecking")
                          : t("automation.browser.cliEnable")}
                      </Button>
                    )}
                  </div>
                  )}
                  {cliMode === "extension" && (
                    <div className="flex flex-wrap items-center gap-3 px-4 py-3">
                      <div className="min-w-0 flex-[1_1_16rem]">
                        <div className="text-[13px] font-medium">
                          {t("automation.browser.cliAutoTitle")}
                          {cliTokenSaved && (
                            <span className="ml-2 text-xs text-[var(--status-positive)]">
                              {t("automation.browser.playwrightTokenSaved")}
                            </span>
                          )}
                        </div>
                        <p className="mt-0.5 text-xs leading-relaxed text-muted-foreground">
                          {t(cliTokenSaved ? "automation.browser.cliAutoSaved" : "automation.browser.cliAutoHint")}
                        </p>
                      </div>
                      {canEditBrowserCLI && (
                        <div className="flex min-w-0 flex-[1_1_18rem] flex-wrap items-center gap-1.5">
                          <Input
                            type="password"
                            autoComplete="off"
                            spellCheck={false}
                            aria-label="Playwright Extension Token"
                            value={cliTokenDraft}
                            onChange={(e) => setCliTokenDraft(e.target.value)}
                            placeholder={t(cliTokenSaved
                              ? "automation.browser.playwrightTokenSavedPlaceholder"
                              : "automation.browser.playwrightTokenPlaceholder")}
                            disabled={browserBusy}
                            className="h-8 min-w-36 flex-1 text-xs"
                          />
                          {cliActive && (
                            <Button size="xs" variant="outline"
                              disabled={!cliToken || browserBusy}
                              onClick={() => saveCliToken.mutate("save")}>
                              {t("automation.browser.playwrightTokenSave")}
                            </Button>
                          )}
                          {cliTokenSaved && (
                            <Button size="xs" variant="ghost"
                              disabled={browserBusy}
                              onClick={() => saveCliToken.mutate("clear")}>
                              {t("automation.browser.playwrightTokenClear")}
                            </Button>
                          )}
                        </div>
                      )}
                    </div>
                  )}
                  {cliActive && (
                    <AgentAssignmentDisclosure
                      requiresMcp={false}
                      scope={cli.agentScope}
                      scopeDisabled={!canEditBrowserCLI || browserBusy}
                      allScopeNote={t("automation.browser.cliScope")}
                      onScopeChange={(agentScope) => updateCLI({ agentScope })}
                      open={browserAgentsOpen}
                      onOpenChange={setBrowserAgentsOpen}
                      activeAgents={activeAgents}
                      assignedAgents={activeAgents.filter((a) =>
                        cliIds.includes(a.id),
                      )}
                      providerById={providerById}
                      disabled={!canEditHost || browserBusy}
                      isChecked={(a) => cliIds.includes(a.id)}
                      isPending={() => saveCLI.isPending}
                      onBatchToggle={(enabled) =>
                        updateCLI({
                          agentIds: enabled
                            ? activeAgents.map((a) => a.id)
                            : [],
                        })
                      }
                      onToggle={(a, enabled) =>
                        updateCLI({
                          agentIds: enabled
                            ? [...cliIds, a.id]
                            : cliIds.filter((id) => id !== a.id),
                        })
                      }
                    />
                  )}
                </>
              )}
            </>
          )}
          {browserSwitchOn && !cliMode && (
            <>
              <div className="flex flex-col gap-2.5 px-4 py-3">
                {env && !env.npxAvailable && (
                  <div className="flex items-start gap-2 rounded-lg border border-border bg-background px-3 py-2 text-xs text-[var(--status-attention)]">
                    <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
                    <span>{t("automation.browser.npxMissingHint")}</span>
                  </div>
                )}

                {effectiveBrowserMode === CHROME_DEVTOOLS_MCP_ID &&
                readiness.chrome ? (
                  <>
                    <ChromeSetupStepper
                      chrome={readiness.chrome}
                      server={selectedBrowserServer}
                      isMac={isMac}
                      canEditHost={canEditHost}
                      npxAvailable={env?.npxAvailable !== false}
                      browserBusy={browserBusy}
                      openingPrivacy={openingPrivacy}
                      openingChrome={openingChrome}
                      rechecking={recheckingAll || envQuery.isFetching}
                      connecting={connectBrowserMutation.isPending}
                      expanded={chromeStepsExpanded}
                      onToggleExpanded={() =>
                        setChromeStepsExpanded((prev) => !prev)
                      }
                      onOpenPrivacy={(pane) =>
                        void handleOpenPrivacy(pane, "chrome")
                      }
                      onOpenChromeDebug={() => void handleOpenChromeDebug()}
                      onCopyDebugUrl={handleCopyChromeDebugUrl}
                      onRecheck={() => void runFullRecheck()}
                      onConnect={() =>
                        connectBrowserMutation.mutate(CHROME_DEVTOOLS_MCP_ID)
                      }
                      onInspectTools={() =>
                        onOpenMcpServers(CHROME_DEVTOOLS_MCP_ID)
                      }
                      onSwitchToPlaywright={() =>
                        switchBrowserModeMutation.mutate(PLAYWRIGHT_MCP_ID)
                      }
                    />

                    <p className="text-[11.5px] leading-relaxed text-muted-foreground">
                      {t("automation.browser.chromeBudgetNote")}
                    </p>
                  </>
                ) : effectiveBrowserMode === PLAYWRIGHT_MCP_ID ? (
                  <>
                    <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-border/70 bg-[var(--panel-background)] px-3 py-2.5">
                      <div className="min-w-0 flex-1">
                        <div className="text-[13px] font-medium">
                          {t("automation.browser.playwrightConnectionTitle")}
                        </div>
                        <p className="mt-0.5 text-xs leading-relaxed text-muted-foreground">
                          {t(
                            playwrightConnectionMode === "extension"
                              ? "automation.browser.playwrightConnExtensionDesc"
                              : "automation.browser.playwrightConnStandaloneDesc",
                          )}
                        </p>
                      </div>
                      <ToggleGroup
                        type="single"
                        variant="segmented"
                        size="sm"
                        aria-label={t(
                          "automation.browser.playwrightConnectionTitle",
                        )}
                        value={playwrightConnectionMode}
                        disabled={!canEditHost || browserBusy}
                        onValueChange={(value) => {
                          if (
                            (value === "standalone" || value === "extension") &&
                            value !== playwrightConnectionMode
                          ) {
                            switchPlaywrightConnectionMutation.mutate(value);
                          }
                        }}
                      >
                        <ToggleGroupItem value="standalone">
                          {t("automation.browser.playwrightConnStandalone")}
                        </ToggleGroupItem>
                        <ToggleGroupItem value="extension">
                          {t("automation.browser.playwrightConnExtension")}
                        </ToggleGroupItem>
                      </ToggleGroup>
                    </div>

                    {playwrightConnectionMode === "extension" && (
                      <div className="flex flex-wrap items-start justify-between gap-3 rounded-lg border border-border/70 bg-background px-3 py-2.5">
                        <div className="flex min-w-0 flex-1 items-start gap-2.5">
                          <span
                            className={cn(
                              "mt-0.5 flex size-5 shrink-0 items-center justify-center rounded-full text-[11px] font-semibold tabular-nums",
                              selectedBrowserServer?.probe?.ok
                                ? "bg-[color-mix(in_srgb,var(--status-positive)_14%,transparent)] text-[var(--status-positive)]"
                                : "bg-muted text-muted-foreground",
                            )}
                          >
                            {selectedBrowserServer?.probe?.ok ? (
                              <Check className="size-3" strokeWidth={2.5} />
                            ) : (
                              "1"
                            )}
                          </span>
                          <div className="min-w-0 flex-1">
                            <div className="text-[13px] font-medium">
                              {t("automation.browser.playwrightExtStep1Title")}
                            </div>
                            <p className="mt-0.5 text-xs leading-relaxed text-muted-foreground">
                              {t("automation.browser.playwrightExtStep1Desc")}
                            </p>
                            <div className="mt-2 flex flex-wrap items-center gap-3 text-[11.5px] text-muted-foreground">
                              <a
                                href={PLAYWRIGHT_EXTENSION_STORE_URL}
                                target="_blank"
                                rel="noreferrer"
                                className="inline-flex items-center gap-1 rounded px-0.5 font-medium text-foreground/90 underline-offset-2 transition-colors outline-none hover:text-foreground hover:underline focus-visible:bg-[var(--control-focus)] focus-visible:text-foreground"
                              >
                                <span>
                                  {t(
                                    "automation.browser.playwrightExtOpenStore",
                                  )}
                                </span>
                                <ExternalLink
                                  className="size-3"
                                  aria-hidden="true"
                                />
                              </a>
                              <a
                                href={PLAYWRIGHT_EXTENSION_DOCS_URL}
                                target="_blank"
                                rel="noreferrer"
                                className="inline-flex items-center gap-1 rounded px-0.5 underline-offset-2 transition-colors outline-none hover:text-foreground hover:underline focus-visible:bg-[var(--control-focus)] focus-visible:text-foreground"
                              >
                                <span>
                                  {t("automation.browser.playwrightExtOpenDocs")}
                                </span>
                                <ExternalLink
                                  className="size-3"
                                  aria-hidden="true"
                                />
                              </a>
                            </div>

                            <div className="mt-2.5 flex flex-col gap-1.5 rounded-md border border-border/70 bg-[var(--panel-background)] px-2.5 py-2">
                              <div className="flex flex-wrap items-center justify-between gap-2">
                                <span className="font-mono text-[11px] font-medium text-foreground/85">
                                  {PLAYWRIGHT_EXTENSION_TOKEN_ENV}
                                </span>
                                <span
                                  className={cn(
                                    "text-[11px]",
                                    playwrightHasSavedToken
                                      ? "font-medium text-[var(--status-positive)]"
                                      : "text-muted-foreground",
                                  )}
                                >
                                  {t(
                                    playwrightHasSavedToken
                                      ? "automation.browser.playwrightTokenSaved"
                                      : "automation.browser.playwrightTokenOptional",
                                  )}
                                </span>
                              </div>
                              {canEditHost && (
                                <div className="flex flex-wrap items-center gap-1.5">
                                  <Input
                                    type="password"
                                    autoComplete="off"
                                    spellCheck={false}
                                    value={playwrightTokenDraft}
                                    onChange={(e) =>
                                      setPlaywrightTokenDraft(e.target.value)
                                    }
                                    placeholder={t(
                                      playwrightHasSavedToken
                                        ? "automation.browser.playwrightTokenSavedPlaceholder"
                                        : "automation.browser.playwrightTokenPlaceholder",
                                    )}
                                    disabled={
                                      savePlaywrightTokenMutation.isPending ||
                                      connectBrowserMutation.isPending
                                    }
                                    className="h-7 min-w-[180px] flex-1 font-mono text-xs"
                                  />
                                  <Button
                                    type="button"
                                    size="xs"
                                    variant="outline"
                                    disabled={
                                      !normalizedPlaywrightTokenDraft ||
                                      savePlaywrightTokenMutation.isPending ||
                                      connectBrowserMutation.isPending
                                    }
                                    onClick={() =>
                                      savePlaywrightTokenMutation.mutate({
                                        token: normalizedPlaywrightTokenDraft,
                                      })
                                    }
                                  >
                                    {t("automation.browser.playwrightTokenSave")}
                                  </Button>
                                  {playwrightHasSavedToken && (
                                    <Button
                                      type="button"
                                      size="xs"
                                      variant="ghost"
                                      disabled={
                                        savePlaywrightTokenMutation.isPending ||
                                        connectBrowserMutation.isPending
                                      }
                                      onClick={() =>
                                        savePlaywrightTokenMutation.mutate({
                                          clear: true,
                                        })
                                      }
                                    >
                                      {t(
                                        "automation.browser.playwrightTokenClear",
                                      )}
                                    </Button>
                                  )}
                                </div>
                              )}
                            </div>
                          </div>
                        </div>
                      </div>
                    )}

                    <div className="flex flex-wrap items-start justify-between gap-3 rounded-lg border border-border/70 bg-background px-3 py-2.5">
                      <div className="flex min-w-0 flex-1 items-start gap-2.5">
                        <span
                          className={cn(
                            "mt-0.5 flex size-5 shrink-0 items-center justify-center rounded-full text-[11px] font-semibold tabular-nums",
                            selectedBrowserServer?.probe?.ok
                              ? "bg-[color-mix(in_srgb,var(--status-positive)_14%,transparent)] text-[var(--status-positive)]"
                              : "bg-muted text-muted-foreground",
                          )}
                        >
                          {selectedBrowserServer?.probe?.ok ? (
                            <Check className="size-3" strokeWidth={2.5} />
                          ) : playwrightConnectionMode === "extension" ? (
                            "2"
                          ) : (
                            "1"
                          )}
                        </span>
                        <div className="min-w-0 flex-1">
                          <div className="flex flex-wrap items-center gap-1.5 text-[13px] font-medium">
                            <span>
                              {playwrightConnectionMode === "extension"
                                ? t("automation.browser.playwrightExtStep2Title")
                                : `${selectedBrowserPreset.name} MCP`}
                            </span>
                            {selectedBrowserServer?.probe?.ok && (
                              <span className="font-mono text-[11px] font-normal text-muted-foreground tabular-nums">
                                {t("mcp.toolCountTokens", {
                                  count: selectedBrowserServer.probe.toolCount,
                                  tokens: formatTokenCount(
                                    selectedBrowserServer.probe.estimatedTokens,
                                  ),
                                })}
                              </span>
                            )}
                          </div>
                          <p className="mt-0.5 text-xs leading-relaxed text-muted-foreground">
                            {t(
                              playwrightConnectionMode === "extension"
                                ? "automation.browser.playwrightExtStep2Desc"
                                : "automation.browser.mcpStepDesc",
                            )}
                          </p>
                          <div className="mt-1.5 inline-flex max-w-full items-center gap-1.5 rounded-md border border-border bg-[var(--panel-background)] px-2 py-0.5 font-mono text-[11px] text-foreground/85">
                            <span className="truncate">
                              {selectedBrowserEndpoint}
                            </span>
                          </div>
                          {selectedBrowserServer?.probe &&
                            !selectedBrowserServer.probe.ok && (
                              <p className="mt-1.5 flex items-start gap-1.5 break-all text-xs text-destructive">
                                <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
                                <span>{selectedBrowserServer.probe.error}</span>
                              </p>
                            )}
                        </div>
                      </div>
                      <div className="flex shrink-0 flex-wrap items-center gap-1.5">
                        {selectedBrowserServer && (
                          <Button
                            type="button"
                            size="xs"
                            variant="ghost"
                            onClick={() => onOpenMcpServers(PLAYWRIGHT_MCP_ID)}
                          >
                            <Wrench data-icon="inline-start" />
                            {t("automation.inspectTools")}
                          </Button>
                        )}
                        {canEditHost && (
                          <Button
                            type="button"
                            size="xs"
                            variant={
                              selectedBrowserServer?.probe?.ok
                                ? "outline"
                                : "default"
                            }
                            disabled={
                              connectBrowserMutation.isPending ||
                              savePlaywrightTokenMutation.isPending ||
                              env?.npxAvailable === false
                            }
                            onClick={() =>
                              connectBrowserMutation.mutate(PLAYWRIGHT_MCP_ID)
                            }
                          >
                            <RefreshCw
                              data-icon="inline-start"
                              className={
                                connectBrowserMutation.isPending
                                  ? "animate-spin"
                                  : undefined
                              }
                            />
                            {connectBrowserMutation.isPending
                              ? t("mcp.probing")
                              : selectedBrowserServer?.probe
                                ? t("automation.recheck")
                                : t("automation.browser.verifyAndConnect")}
                          </Button>
                        )}
                      </div>
                    </div>
                  </>
                ) : (
                  <div className="flex flex-wrap items-start justify-between gap-3 rounded-lg border border-border/70 bg-background px-3 py-2.5">
                    <div className="flex min-w-0 flex-1 items-start gap-2.5">
                      <span
                        className={cn(
                          "mt-0.5 flex size-5 shrink-0 items-center justify-center rounded-full text-[11px] font-semibold tabular-nums",
                          selectedBrowserServer?.probe?.ok
                            ? "bg-[color-mix(in_srgb,var(--status-positive)_14%,transparent)] text-[var(--status-positive)]"
                            : "bg-muted text-muted-foreground",
                        )}
                      >
                        {selectedBrowserServer?.probe?.ok ? (
                          <Check className="size-3" strokeWidth={2.5} />
                        ) : (
                          "1"
                        )}
                      </span>
                      <div className="min-w-0 flex-1">
                        <div className="flex flex-wrap items-center gap-1.5 text-[13px] font-medium">
                          <span>{selectedBrowserPreset.name} MCP</span>
                          {selectedBrowserServer?.probe?.ok && (
                            <span className="font-mono text-[11px] font-normal text-muted-foreground tabular-nums">
                              {t("mcp.toolCountTokens", {
                                count: selectedBrowserServer.probe.toolCount,
                                tokens: formatTokenCount(
                                  selectedBrowserServer.probe.estimatedTokens,
                                ),
                              })}
                            </span>
                          )}
                        </div>
                        <p className="mt-0.5 text-xs leading-relaxed text-muted-foreground">
                          {t("automation.browser.mcpStepDesc")}
                        </p>
                        <div className="mt-1.5 inline-flex max-w-full items-center gap-1.5 rounded-md border border-border bg-[var(--panel-background)] px-2 py-0.5 font-mono text-[11px] text-foreground/85">
                          <span className="truncate">
                            {selectedBrowserEndpoint}
                          </span>
                        </div>
                        {selectedBrowserServer?.probe &&
                          !selectedBrowserServer.probe.ok && (
                            <p className="mt-1.5 flex items-start gap-1.5 break-all text-xs text-destructive">
                              <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
                              <span>{selectedBrowserServer.probe.error}</span>
                            </p>
                          )}
                      </div>
                    </div>
                    <div className="flex shrink-0 flex-wrap items-center gap-1.5">
                      {selectedBrowserServer && (
                        <Button
                          type="button"
                          size="xs"
                          variant="ghost"
                          onClick={() => onOpenMcpServers(effectiveBrowserMode)}
                        >
                          <Wrench data-icon="inline-start" />
                          {t("automation.inspectTools")}
                        </Button>
                      )}
                      {canEditHost && (
                        <Button
                          type="button"
                          size="xs"
                          variant={
                            selectedBrowserServer?.probe?.ok
                              ? "outline"
                              : "default"
                          }
                          disabled={
                            connectBrowserMutation.isPending ||
                            env?.npxAvailable === false
                          }
                          onClick={() =>
                            connectBrowserMutation.mutate(effectiveBrowserMode)
                          }
                        >
                          <RefreshCw
                            data-icon="inline-start"
                            className={
                              connectBrowserMutation.isPending
                                ? "animate-spin"
                                : undefined
                            }
                          />
                          {connectBrowserMutation.isPending
                            ? t("mcp.probing")
                            : selectedBrowserServer?.probe
                              ? t("automation.recheck")
                              : t("automation.browser.verifyAndConnect")}
                        </Button>
                      )}
                    </div>
                  </div>
                )}
              </div>

              {/* Per-Agent Assignment & Scope */}
              <AgentAssignmentDisclosure
                scope={effectiveBrowserScope}
                scopeDisabled={
                  !canEditHost ||
                  setBrowserScopeMutation.isPending ||
                  !selectedBrowserServer
                }
                onScopeChange={(nextScope) =>
                  setBrowserScopeMutation.mutate(nextScope)
                }
                open={browserAgentsOpen}
                onOpenChange={setBrowserAgentsOpen}
                activeAgents={activeAgents}
                assignedAgents={browserAssignedAgents}
                providerById={providerById}
                disabled={
                  !canEditAgents ||
                  batchAgentsMutation.isPending ||
                  !selectedBrowserServer
                }
                disabledHint={
                  !selectedBrowserServer
                    ? t("automation.browser.connectFirstForAgents")
                    : undefined
                }
                batchPending={batchAgentsMutation.isPending}
                onBatchToggle={(enabled) =>
                  batchAgentsMutation.mutate({
                    serverId: effectiveBrowserMode,
                    enabled,
                  })
                }
                agentNote={(_agent, runtime) => {
                  if (
                    runtime?.type === "claude" &&
                    runtime.chrome === true
                  ) {
                    return t("automation.browser.agentNativeChromeHint");
                  }
                  if (
                    runtime?.type === "antigravity" &&
                    effectiveBrowserMode === CHROME_DEVTOOLS_MCP_ID
                  ) {
                    return t("automation.browser.agentBudgetHint");
                  }
                  return undefined;
                }}
                isChecked={(agent) =>
                  (agent.profile.mcpServers ?? []).includes(
                    effectiveBrowserMode,
                  )
                }
                isPending={(agentId) =>
                  toggleAgentMcpMutation.isPending &&
                  toggleAgentMcpMutation.variables?.agent.id === agentId &&
                  toggleAgentMcpMutation.variables?.serverId ===
                    effectiveBrowserMode
                }
                onToggle={(agent, enabled) =>
                  toggleAgentMcpMutation.mutate({
                    agent,
                    serverId: effectiveBrowserMode,
                    enabled,
                  })
                }
              />

              {claudeNativeChromeProviders.length > 0 && (
                <div className="flex flex-wrap items-center justify-between gap-2 bg-muted/30 px-4 py-2 text-[11.5px] text-muted-foreground">
                  <span>{t("automation.browser.claudeNativeChromeNotice")}</span>
                  <Button
                    type="button"
                    size="xs"
                    variant="ghost"
                    className="h-6 px-1.5 text-[11.5px] text-foreground/80 hover:text-foreground"
                    onClick={() => onOpenProviders("lever.claude")}
                  >
                    {t("automation.viewRuntimeConnections")}
                    <ArrowUpRight data-icon="inline-end" className="size-3" />
                  </Button>
                </div>
              )}
            </>
          )}
        </div>
        {!browserSwitchOn && (
          <p className="px-0.5 text-xs text-muted-foreground">
            {t("automation.browser.offHint")}
          </p>
        )}
      </section>

      {/* Built-in Browser Profiles & Cookie Import Card */}
      <SettingsBrowserProfiles />

      {/* Computer Use Card */}
      <section
        className="flex flex-col gap-2"
        aria-labelledby="automation-computer-heading"
      >
        <div className="flex flex-wrap items-center justify-between gap-2 px-0.5">
          <h3 id="automation-computer-heading" className="text-sm font-semibold">
            {t("automation.computer.sectionTitle")}
          </h3>
          <StatusPill
            tone={effectiveComputerSummary.tone}
            label={effectiveComputerSummary.label}
          />
        </div>

        <div className="panel-surface divide-y divide-border overflow-hidden rounded-[10px]">
          <div className="flex flex-wrap items-center justify-between gap-3 px-4 py-3.5">
            <div className="flex min-w-0 flex-1 items-start gap-3">
              <span className="mt-0.5 flex size-8 shrink-0 items-center justify-center rounded-lg border border-border bg-background text-foreground">
                <Monitor className="size-4" aria-hidden="true" />
              </span>
              <div className="min-w-0 flex-1">
                <div className="text-sm font-medium leading-snug">
                  {t("automation.computer.enableTitle")}
                </div>
                <p className="mt-0.5 text-xs leading-relaxed text-muted-foreground">
                  {t(
                    cuaServer?.cuaCliPreferred
                      ? "mcp.toolLoading.cuaAutoDesc"
                      : "automation.computer.enableDesc",
                  )}
                </p>
              </div>
            </div>
            <Switch
              aria-label={t("automation.computer.enableTitle")}
              checked={cuaSwitchOn}
              disabled={
                !canEditHost ||
                cuaInstallBusy ||
                toggleComputerMutation.isPending ||
                serversQuery.isPending
              }
              onCheckedChange={(checked) =>
                toggleComputerMutation.mutate(checked)
              }
            />
          </div>

          {cuaSwitchOn && (
            <>
              <div className="flex flex-col gap-2.5 px-4 py-3">
                {cuaReadiness?.allReady && !cuaStepsExpanded ? (
                  <SetupReadyBar
                    title={t("automation.stepper.cuaReadyTitle")}
                    meta={
                      cuaHasMacPermsStage
                        ? t("automation.stepper.cuaReadyMacMeta", {
                            driver: cuaDriverTargetChip,
                            tools: cuaServer?.probe?.toolCount ?? 0,
                          })
                        : t("automation.stepper.cuaReadyMeta", {
                            driver: cuaDriverTargetChip,
                            tools: cuaServer?.probe?.toolCount ?? 0,
                          })
                    }
                    actions={
                      <>
                        {cuaServer && (
                          <Button
                            type="button"
                            size="xs"
                            variant="ghost"
                            onClick={() => onOpenMcpServers(CUA_DRIVER_MCP_ID)}
                          >
                            <Wrench data-icon="inline-start" />
                            {t("automation.inspectTools")}
                          </Button>
                        )}
                        {canEditHost && env?.cuaDriverInstallable && (
                          <Button
                            type="button"
                            size="xs"
                            variant="ghost"
                            disabled={
                              probeCuaMutation.isPending ||
                              cuaSetupMutation.isPending
                            }
                            onClick={() => setCuaInstallConfirmOpen(true)}
                          >
                            <Download data-icon="inline-start" />
                            {t("automation.computer.updateDriver")}
                          </Button>
                        )}
                        {canEditHost && (
                          <Button
                            type="button"
                            size="xs"
                            variant="outline"
                            disabled={
                              recheckingAll ||
                              probeCuaMutation.isPending ||
                              envQuery.isFetching
                            }
                            onClick={() => void runFullRecheck()}
                          >
                            <RefreshCw
                              data-icon="inline-start"
                              className={
                                recheckingAll ||
                                probeCuaMutation.isPending ||
                                envQuery.isFetching
                                  ? "animate-spin"
                                  : undefined
                              }
                            />
                            {t("automation.recheck")}
                          </Button>
                        )}
                        <Button
                          type="button"
                          size="xs"
                          variant="ghost"
                          onClick={() => setCuaStepsExpanded(true)}
                        >
                          {t("automation.stepper.showSteps")}
                          <ChevronRight
                            data-icon="inline-end"
                            aria-hidden="true"
                          />
                        </Button>
                      </>
                    }
                  />
                ) : (
                  <div className="flex flex-col">
                    {cuaReadiness?.allReady && (
                      <div className="mb-1.5 flex justify-end">
                        <Button
                          type="button"
                          size="xs"
                          variant="ghost"
                          onClick={() => setCuaStepsExpanded(false)}
                        >
                          {t("automation.stepper.hideSteps")}
                          <ChevronDown
                            data-icon="inline-end"
                            aria-hidden="true"
                          />
                        </Button>
                      </div>
                    )}

                    {/* Stage 1: Install & probe cua-driver */}
                    <SetupStep
                      stepNumber={1}
                      status={cuaDriverStageStatus}
                      isLast={!cuaHasMacPermsStage}
                      title={t("automation.computer.step1Title")}
                      target={cuaDriverTargetChip}
                      actions={
                        cuaInstallBusy ? (
                          canEditHost && (
                            <Button
                              type="button"
                              size="xs"
                              variant="ghost"
                              disabled={
                                cuaSetupMutation.isPending ||
                                cuaSetupPhase === "cancelling"
                              }
                              onClick={() => cuaSetupMutation.mutate("cancel")}
                            >
                              {t("common.cancel")}
                            </Button>
                          )
                        ) : !env?.cuaDriverAvailable ? (
                          canEditHost && (
                            <>
                              <Button
                                type="button"
                                size="xs"
                                variant="outline"
                                disabled={envQuery.isFetching}
                                onClick={() => void envQuery.refetch()}
                              >
                                <RefreshCw
                                  data-icon="inline-start"
                                  className={
                                    envQuery.isFetching
                                      ? "animate-spin"
                                      : undefined
                                  }
                                />
                                {t("automation.recheck")}
                              </Button>
                              <Button
                                type="button"
                                size="xs"
                                variant="default"
                                disabled={
                                  envQuery.isPending ||
                                  env?.cuaDriverInstallable === false ||
                                  cuaSetupMutation.isPending
                                }
                                onClick={() => setCuaInstallConfirmOpen(true)}
                              >
                                <Download data-icon="inline-start" />
                                {t("automation.computer.installDriver")}
                              </Button>
                            </>
                          )
                        ) : (
                          <>
                            {cuaServer && (
                              <Button
                                type="button"
                                size="xs"
                                variant="ghost"
                                onClick={() =>
                                  onOpenMcpServers(CUA_DRIVER_MCP_ID)
                                }
                              >
                                <Wrench data-icon="inline-start" />
                                {t("automation.inspectTools")}
                              </Button>
                            )}
                            {canEditHost && env.cuaDriverInstallable && (
                              <Button
                                type="button"
                                size="xs"
                                variant="ghost"
                                disabled={
                                  probeCuaMutation.isPending ||
                                  cuaSetupMutation.isPending
                                }
                                onClick={() => setCuaInstallConfirmOpen(true)}
                              >
                                <Download data-icon="inline-start" />
                                {t("automation.computer.updateDriver")}
                              </Button>
                            )}
                            {cuaDriverStageStatus === "ok" &&
                            cuaServer?.probe?.ok ? (
                              <SetupQuietStatus tone="ok">
                                {t("automation.stepper.driverInstalledTools", {
                                  count: cuaServer.probe.toolCount,
                                })}
                              </SetupQuietStatus>
                            ) : (
                              canEditHost && (
                                <Button
                                  type="button"
                                  size="xs"
                                  variant="default"
                                  disabled={
                                    probeCuaMutation.isPending ||
                                    envQuery.isFetching
                                  }
                                  onClick={() => probeCuaMutation.mutate()}
                                >
                                  <RefreshCw
                                    data-icon="inline-start"
                                    className={
                                      probeCuaMutation.isPending ||
                                      envQuery.isFetching
                                        ? "animate-spin"
                                        : undefined
                                    }
                                  />
                                  {probeCuaMutation.isPending
                                    ? t("mcp.probing")
                                    : cuaServer?.probe
                                      ? t("automation.recheck")
                                      : t("automation.computer.probeDriver")}
                                </Button>
                              )
                            )}
                          </>
                        )
                      }
                    >
                      {(cuaDriverStageStatus !== "ok" ||
                        cuaInstallBusy ||
                        (canEditHost && Boolean(cuaSetup?.log))) && (
                        <>
                          <p className="text-xs leading-[1.56] text-muted-foreground text-pretty">
                            {env?.cuaDriverAvailable
                              ? t("automation.computer.step1InstalledDesc")
                              : env?.cuaDriverInstallable && canEditHost
                                ? t(
                                    "automation.computer.step1MissingInstallableDesc",
                                  )
                                : t("automation.computer.step1MissingDesc")}
                          </p>
                          {!env?.cuaDriverAvailable &&
                            canEditHost &&
                            env &&
                            !env.cuaDriverInstallable &&
                            env.cuaDriverInstallReason && (
                              <div className="mt-2 flex items-start gap-1.5 rounded-md border border-border bg-[var(--panel-background)] px-2.5 py-2 text-[11.5px] leading-relaxed text-muted-foreground">
                                <AlertCircle className="mt-0.5 size-3.5 shrink-0 text-[var(--status-attention)]" />
                                <span>
                                  {t(
                                    `automation.computer.installUnavailable.${env.cuaDriverInstallReason}`,
                                  )}
                                </span>
                              </div>
                            )}
                          {canEditHost && cuaSetupPhase !== "idle" && (
                            <div
                              role="status"
                              className={cn(
                                "mt-2 flex items-start gap-1.5 text-xs leading-relaxed",
                                cuaSetupPhase === "failed"
                                  ? "text-destructive"
                                  : "text-muted-foreground",
                              )}
                            >
                              {cuaInstallBusy ? (
                                <RefreshCw
                                  className="mt-0.5 size-3.5 shrink-0 animate-spin"
                                  aria-hidden="true"
                                />
                              ) : cuaSetupPhase === "failed" ? (
                                <AlertCircle
                                  className="mt-0.5 size-3.5 shrink-0"
                                  aria-hidden="true"
                                />
                              ) : null}
                              <span className="break-all">
                                {cuaSetupPhase === "failed" && cuaSetup?.error
                                  ? cuaSetup.error
                                  : t(
                                      `automation.computer.setupPhase.${cuaSetupPhase}`,
                                      { version: cuaVersionLabel },
                                    )}
                              </span>
                            </div>
                          )}
                          {canEditHost && cuaSetup?.log && (
                            <Collapsible
                              open={showCuaLog}
                              onOpenChange={setCuaLogOpen}
                              className="mt-1.5"
                            >
                              <CollapsibleTrigger asChild>
                                <button
                                  type="button"
                                  className="inline-flex items-center gap-1 rounded px-1 py-0.5 text-[11.5px] text-muted-foreground transition-colors outline-none hover:bg-[var(--control-hover)] hover:text-foreground focus-visible:bg-[var(--control-focus)] focus-visible:text-foreground"
                                >
                                  {showCuaLog ? (
                                    <ChevronDown
                                      className="size-3"
                                      aria-hidden="true"
                                    />
                                  ) : (
                                    <ChevronRight
                                      className="size-3"
                                      aria-hidden="true"
                                    />
                                  )}
                                  <span>
                                    {t(
                                      showCuaLog
                                        ? "automation.computer.hideInstallLog"
                                        : "automation.computer.showInstallLog",
                                    )}
                                  </span>
                                </button>
                              </CollapsibleTrigger>
                              <CollapsibleContent>
                                <pre className="mt-1.5 max-h-40 overflow-auto rounded-md border border-border bg-[var(--panel-background)] p-2.5 font-mono text-[11px] leading-relaxed whitespace-pre-wrap break-all text-foreground/85">
                                  {cuaSetup.log}
                                </pre>
                              </CollapsibleContent>
                            </Collapsible>
                          )}
                          {(!env?.cuaDriverAvailable ||
                            cuaSetupPhase === "failed") &&
                            canEditHost && (
                              <Collapsible
                                open={showCuaManual}
                                onOpenChange={setCuaManualOpen}
                                className="mt-2"
                              >
                                <CollapsibleTrigger asChild>
                                  <button
                                    type="button"
                                    className="inline-flex items-center gap-1 rounded px-1 py-0.5 text-[11.5px] text-muted-foreground transition-colors outline-none hover:bg-[var(--control-hover)] hover:text-foreground focus-visible:bg-[var(--control-focus)] focus-visible:text-foreground"
                                  >
                                    {showCuaManual ? (
                                      <ChevronDown
                                        className="size-3"
                                        aria-hidden="true"
                                      />
                                    ) : (
                                      <ChevronRight
                                        className="size-3"
                                        aria-hidden="true"
                                      />
                                    )}
                                    <span>
                                      {t(
                                        "automation.computer.manualCommandToggle",
                                      )}
                                    </span>
                                  </button>
                                </CollapsibleTrigger>
                                <CollapsibleContent>
                                  <div className="mt-1.5 flex flex-col gap-1.5">
                                    <p className="text-[11.5px] leading-relaxed text-muted-foreground">
                                      {t(
                                        "automation.computer.manualCommandHint",
                                      )}
                                    </p>
                                    <div className="flex max-w-full items-center gap-1.5 rounded-md border border-border bg-[var(--panel-background)] px-2 py-1 font-mono text-[11px] text-foreground/85">
                                      <span className="min-w-0 flex-1 overflow-x-auto whitespace-nowrap">
                                        {cuaManualCommand}
                                      </span>
                                      <Button
                                        type="button"
                                        size="icon-xs"
                                        variant="ghost"
                                        className="size-5 shrink-0"
                                        aria-label={t("common.copy")}
                                        title={t("common.copy")}
                                        onClick={() =>
                                          copyText(cuaManualCommand)
                                        }
                                      >
                                        <Copy className="size-3" />
                                      </Button>
                                    </div>
                                    <div className="flex flex-wrap items-center gap-3 text-[11.5px] text-muted-foreground">
                                      <a
                                        href={CUA_DRIVER_RELEASES_URL}
                                        target="_blank"
                                        rel="noreferrer"
                                        className="inline-flex items-center gap-1 rounded px-0.5 underline-offset-2 transition-colors outline-none hover:text-foreground hover:underline focus-visible:bg-[var(--control-focus)] focus-visible:text-foreground"
                                      >
                                        <span>
                                          {t(
                                            "automation.computer.openReleases",
                                          )}
                                        </span>
                                        <ExternalLink
                                          className="size-3"
                                          aria-hidden="true"
                                        />
                                      </a>
                                      {isMac && (
                                        <a
                                          href={CUA_SPACES_DOWNLOAD_URL}
                                          target="_blank"
                                          rel="noreferrer"
                                          className="inline-flex items-center gap-1 rounded px-0.5 underline-offset-2 transition-colors outline-none hover:text-foreground hover:underline focus-visible:bg-[var(--control-focus)] focus-visible:text-foreground"
                                        >
                                          <span>
                                            {t(
                                              "automation.computer.openCuaSpaces",
                                            )}
                                          </span>
                                          <ExternalLink
                                            className="size-3"
                                            aria-hidden="true"
                                          />
                                        </a>
                                      )}
                                    </div>
                                  </div>
                                </CollapsibleContent>
                              </Collapsible>
                            )}
                          {!cuaInstallBusy &&
                            cuaServer?.probe &&
                            !cuaServer.probe.ok && (
                              <p className="mt-1.5 flex items-start gap-1.5 break-all text-xs text-destructive">
                                <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
                                <span>{cuaServer.probe.error}</span>
                              </p>
                            )}
                        </>
                      )}
                    </SetupStep>

                    {/* Stage 2 (macOS): Grouped CuaDriver.app permissions */}
                    {cuaHasMacPermsStage && cuaReadiness && (
                      <SetupStep
                        stepNumber={2}
                        status={cuaMacPermsStageStatus}
                        isLast
                        title={t("automation.stepper.cuaPermsTitle")}
                        target={cuaResponsibleApp}
                        actions={
                          cuaMacPermsStageStatus === "ok" ? (
                            <SetupQuietStatus tone="ok">
                              {t("automation.stepper.cuaPermsPassed", {
                                done: cuaReadiness.macPermissionsReadyCount,
                                total: cuaReadiness.macPermissions.length,
                              })}
                            </SetupQuietStatus>
                          ) : cuaMacPermsStageStatus === "waiting" ? (
                            <SetupQuietStatus tone="waiting">
                              {t("automation.stepper.waitingDriver")}
                            </SetupQuietStatus>
                          ) : (
                            <Button
                              type="button"
                              size="xs"
                              variant="ghost"
                              disabled={recheckingAll || envQuery.isFetching}
                              onClick={() => void runFullRecheck()}
                            >
                              <RefreshCw
                                data-icon="inline-start"
                                className={
                                  recheckingAll || envQuery.isFetching
                                    ? "animate-spin"
                                    : undefined
                                }
                                aria-hidden="true"
                              />
                              {t("automation.stepper.recheckShort")}
                            </Button>
                          )
                        }
                      >
                        {(cuaMacPermsStageStatus === "active" ||
                          cuaMacPermsStageStatus === "error") && (
                          <>
                            <p className="text-xs leading-[1.56] text-muted-foreground text-pretty">
                              {t("automation.stepper.cuaPermsDesc", {
                                done: cuaReadiness.macPermissionsReadyCount,
                                total: cuaReadiness.macPermissions.length,
                              })}
                            </p>
                            {cuaReadiness.macPermissionsError && (
                              <p className="mt-1.5 flex items-start gap-1.5 break-all text-xs text-destructive">
                                <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
                                <span>{cuaReadiness.macPermissionsError}</span>
                              </p>
                            )}
                            <CuaPermissionsSublist
                              items={cuaReadiness.macPermissions}
                              canEditHost={canEditHost}
                              openingPrivacy={openingPrivacy}
                              verifyingCapture={
                                verifyCuaCaptureMutation.isPending
                              }
                              onOpenPrivacy={(pane) =>
                                void handleOpenPrivacy(pane, "cua")
                              }
                              onVerifyCapture={() =>
                                verifyCuaCaptureMutation.mutate()
                              }
                            />
                          </>
                        )}
                      </SetupStep>
                    )}
                  </div>
                )}
              </div>

              {/* Independent Optional Option: Attach to existing logged-in browser */}
              <div className="flex flex-wrap items-center justify-between gap-3 px-4 py-3">
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-1.5 text-[13.5px] font-medium">
                    <span>
                      {t("automation.computer.existingProfileTitle")}
                    </span>
                    <span className="inline-flex h-[18px] items-center rounded-full border border-[var(--surface-border)] bg-background px-1.5 text-[10.5px] font-medium text-muted-foreground">
                      {t("automation.stepper.optionalBadge")}
                    </span>
                  </div>
                  <p className="mt-0.5 text-xs leading-relaxed text-muted-foreground text-pretty">
                    {t("automation.computer.existingProfileDesc")}
                  </p>
                </div>
                <Switch
                  aria-label={t(
                    "automation.readiness.action.toggleExistingProfile",
                  )}
                  checked={cuaExistingProfileOn}
                  disabled={
                    !canEditHost ||
                    !env?.cuaDriverAvailable ||
                    toggleCuaExistingProfileMutation.isPending
                  }
                  onCheckedChange={(enabled) =>
                    toggleCuaExistingProfileMutation.mutate(enabled)
                  }
                />
              </div>

              <AgentAssignmentDisclosure
                scope={cuaScope}
                scopeDisabled={
                  !canEditHost ||
                  setCuaScopeMutation.isPending ||
                  !cuaServer
                }
                onScopeChange={(nextScope) =>
                  setCuaScopeMutation.mutate(nextScope)
                }
                allScopeNote={t("automation.computer.allAgentsNote")}
                open={cuaAgentsOpen}
                onOpenChange={setCuaAgentsOpen}
                activeAgents={activeAgents}
                assignedAgents={cuaAssignedAgents}
                providerById={providerById}
                disabled={
                  !canEditAgents ||
                  batchAgentsMutation.isPending ||
                  !cuaServer
                }
                disabledHint={
                  !cuaServer
                    ? t("automation.computer.installFirstForAgents")
                    : undefined
                }
                batchPending={batchAgentsMutation.isPending}
                onBatchToggle={(enabled) =>
                  batchAgentsMutation.mutate({
                    serverId: CUA_DRIVER_MCP_ID,
                    enabled,
                  })
                }
                agentNote={(_agent, runtime) =>
                  runtime?.type === "codex"
                    ? t("automation.computer.agentNativeCodexHint")
                    : undefined
                }
                isChecked={(agent) =>
                  (agent.profile.mcpServers ?? []).includes(CUA_DRIVER_MCP_ID)
                }
                isPending={(agentId) =>
                  toggleAgentMcpMutation.isPending &&
                  toggleAgentMcpMutation.variables?.agent.id === agentId &&
                  toggleAgentMcpMutation.variables?.serverId === CUA_DRIVER_MCP_ID
                }
                onToggle={(agent, enabled) =>
                  toggleAgentMcpMutation.mutate({
                    agent,
                    serverId: CUA_DRIVER_MCP_ID,
                    enabled,
                  })
                }
              />
            </>
          )}
        </div>
        {!cuaSwitchOn && (
          <p className="px-0.5 text-xs text-muted-foreground">
            {t("automation.computer.offHint")}
          </p>
        )}
      </section>

      <div className="panel-surface flex flex-wrap items-center justify-between gap-2 rounded-[10px] px-4 py-2.5 text-xs text-muted-foreground">
        <span>{t("automation.externalMcpHint")}</span>
        <Button
          type="button"
          size="xs"
          variant="ghost"
          className="h-6 px-1.5 text-xs text-foreground/85 hover:text-foreground"
          onClick={() => onOpenMcpServers()}
        >
          {t("automation.openMcpServers")}
          <ArrowUpRight data-icon="inline-end" className="size-3" />
        </Button>
      </div>

      <Dialog
        open={cuaInstallConfirmOpen}
        onOpenChange={setCuaInstallConfirmOpen}
      >
        <DialogContent className="max-w-md">
          <DialogHeader>
            <DialogTitle>
              {t(
                env?.cuaDriverAvailable
                  ? "automation.computer.confirmUpdateTitle"
                  : "automation.computer.confirmInstallTitle",
              )}
            </DialogTitle>
            <DialogDescription className="text-xs leading-relaxed">
              {t("automation.computer.confirmDesc")}
            </DialogDescription>
          </DialogHeader>
          <dl className="flex flex-col gap-2.5 rounded-lg border border-border bg-[var(--panel-background)] px-3.5 py-3 text-xs">
            <div className="flex flex-col gap-0.5">
              <dt className="font-medium text-foreground">
                {t("automation.computer.confirmSourceLabel")}
              </dt>
              <dd className="leading-relaxed text-muted-foreground">
                {t("automation.computer.confirmSourceValue")}
              </dd>
            </div>
            <div className="flex flex-col gap-0.5">
              <dt className="font-medium text-foreground">
                {t("automation.computer.confirmTargetLabel")}
              </dt>
              <dd className="break-all font-mono text-[11px] text-foreground/85">
                {cuaInstallDestination}
              </dd>
            </div>
            <div className="flex flex-col gap-0.5">
              <dt className="font-medium text-foreground">
                {t("automation.computer.confirmIsolationLabel")}
              </dt>
              <dd className="leading-relaxed text-muted-foreground">
                {t("automation.computer.confirmIsolationValue")}
              </dd>
            </div>
          </dl>
          {isMac && (
            <p className="text-xs leading-relaxed text-muted-foreground">
              {t("automation.computer.confirmMacNote")}
            </p>
          )}
          <DialogFooter>
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={cuaSetupMutation.isPending}
              onClick={() => setCuaInstallConfirmOpen(false)}
            >
              {t("common.cancel")}
            </Button>
            <Button
              type="button"
              size="sm"
              variant="default"
              disabled={cuaSetupMutation.isPending || cuaInstallBusy}
              onClick={() => cuaSetupMutation.mutate("install")}
            >
              <Download data-icon="inline-start" />
              {t(
                env?.cuaDriverAvailable
                  ? "automation.computer.confirmUpdateAction"
                  : "automation.computer.confirmInstallAction",
              )}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}

function AgentAssignmentDisclosure({
  requiresMcp = true,
  scope,
  scopeDisabled,
  onScopeChange,
  allScopeNote,
  open,
  onOpenChange,
  activeAgents,
  assignedAgents,
  providerById,
  disabled,
  disabledHint,
  agentNote,
  batchPending,
  onBatchToggle,
  isChecked,
  isPending,
  onToggle,
}: {
  scope: "all" | "selected";
  requiresMcp?: boolean;
  scopeDisabled: boolean;
  onScopeChange: (nextScope: "all" | "selected") => void;
  allScopeNote?: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  activeAgents: Agent[];
  assignedAgents: Agent[];
  providerById: ReadonlyMap<string, ProviderInfo>;
  disabled: boolean;
  disabledHint?: string;
  agentNote?: (agent: Agent, runtime?: ProviderInfo) => string | undefined;
  batchPending?: boolean;
  onBatchToggle?: (enabled: boolean) => void;
  isChecked: (agent: Agent) => boolean;
  isPending: (agentId: string) => boolean;
  onToggle: (agent: Agent, enabled: boolean) => void;
}) {
  const { t } = useTranslation();
  const eligibleCount = activeAgents.filter((agent) => {
    const runtime = providerById.get(agent.profile.provider);
    return !requiresMcp || !runtime || runtime.capabilities.mcp;
  }).length;
  const allEligibleChecked =
    eligibleCount > 0 && assignedAgents.length >= eligibleCount;

  return (
    <div className="flex flex-col">
      <div className="flex flex-wrap items-center justify-between gap-3 px-4 py-3">
        <div className="min-w-0 flex-1">
          <div className="text-[13.5px] font-medium">
            {t("automation.agentScope.title")}
          </div>
          <p className="mt-0.5 text-xs leading-relaxed text-muted-foreground">
            {disabledHint
              ? disabledHint
              : scope === "all"
                ? (allScopeNote ?? t("automation.agentScope.allDesc"))
                : t("automation.agentScope.selectedDesc")}
          </p>
        </div>
        <ToggleGroup
          type="single"
          variant="segmented"
          size="sm"
          aria-label={t("automation.agentScope.title")}
          value={scope}
          disabled={scopeDisabled}
          onValueChange={(value) => {
            if ((value === "all" || value === "selected") && value !== scope) {
              onScopeChange(value);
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

      {scope === "selected" && (
        <Collapsible open={open} onOpenChange={onOpenChange}>
          <CollapsibleTrigger asChild>
            <button
              type="button"
              className="flex w-full items-center justify-between gap-3 border-t border-border/70 px-4 py-2 text-left text-[12.5px] transition-colors outline-none hover:bg-[var(--control-hover)] focus-visible:bg-[var(--control-focus)]"
            >
              <span className="flex min-w-0 items-center gap-2">
                {assignedAgents.length > 0 ? (
                  <>
                    <span className="flex items-center -space-x-1">
                      {assignedAgents.slice(0, 4).map((agent) => (
                        <span
                          key={agent.id}
                          className="rounded-full ring-1 ring-background"
                        >
                          <AgentAvatar agent={agent} size="xs" />
                        </span>
                      ))}
                    </span>
                    <span className="truncate text-foreground/85 tabular-nums">
                      {t("automation.assignedAgents", {
                        count: assignedAgents.length,
                      })}
                    </span>
                  </>
                ) : (
                  <span className="truncate text-muted-foreground">
                    {t("automation.noAssignedAgents")}
                  </span>
                )}
              </span>
              <span className="inline-flex shrink-0 items-center gap-1 text-xs text-muted-foreground">
                {t(
                  open
                    ? "automation.collapseAgents"
                    : "automation.manageAgents",
                )}
                {open ? (
                  <ChevronDown className="size-3.5" aria-hidden="true" />
                ) : (
                  <ChevronRight className="size-3.5" aria-hidden="true" />
                )}
              </span>
            </button>
          </CollapsibleTrigger>
          <CollapsibleContent>
            <div className="divide-y divide-border/70 border-t border-border/70 bg-background">
              {activeAgents.length > 1 && onBatchToggle && !disabled && (
                <div className="flex items-center justify-end gap-1 bg-muted/25 px-3 py-1.5">
                  <Button
                    type="button"
                    size="xs"
                    variant="ghost"
                    className="h-6 px-2 text-[11.5px]"
                    disabled={batchPending || allEligibleChecked}
                    onClick={() => onBatchToggle(true)}
                  >
                    {t("automation.agentScope.selectAll")}
                  </Button>
                  <Button
                    type="button"
                    size="xs"
                    variant="ghost"
                    className="h-6 px-2 text-[11.5px]"
                    disabled={batchPending || assignedAgents.length === 0}
                    onClick={() => onBatchToggle(false)}
                  >
                    {t("automation.agentScope.clearAll")}
                  </Button>
                </div>
              )}
              {activeAgents.length === 0 ? (
                <p className="px-4 py-3 text-xs text-muted-foreground">
                  {t("mcp.detail.noAgents")}
                </p>
              ) : (
                activeAgents.map((agent) => {
                  const runtime = providerById.get(agent.profile.provider);
                  const mcpSupported =
                    !requiresMcp || !runtime || runtime.capabilities.mcp;
                  const note = agentNote?.(agent, runtime);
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
                            {mcpSupported && note ? ` · ${note}` : ""}
                          </div>
                        </div>
                      </div>
                      <Switch
                        size="sm"
                        aria-label={t("automation.toggleAgent", {
                          agent: agent.name,
                        })}
                        checked={isChecked(agent)}
                        disabled={
                          disabled || !mcpSupported || isPending(agent.id)
                        }
                        onCheckedChange={(enabled) => onToggle(agent, enabled)}
                      />
                    </div>
                  );
                })
              )}
            </div>
          </CollapsibleContent>
        </Collapsible>
      )}
    </div>
  );
}
