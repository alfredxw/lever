import { clearPeerCache } from "@/api/client";
import {
  createHostRuntime,
  HostProvider,
  HostRegistryProvider,
  sameHostList,
  type HostRuntime,
} from "@/api/hostContext";
import { preparePeerOverview } from "@/api/peerTransport";
import { subscribeChannel } from "@/api/realtime";
import type { Overview } from "@/api/types.gen";
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import i18n from "@/i18n";
import {
  Bell,
  Laptop,
  LogOut,
  Monitor,
  Plus,
  QrCode,
  Search,
  Settings2,
  Shield,
  Smartphone,
  User,
  Wifi,
  WifiOff,
  X,
} from "lucide-react";
import App, {
  type HubNavigateTarget,
  type HubPrimaryPage,
  type HubWorkbenchHost,
} from "@/App";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyTitle,
} from "@/components/ui/empty";
import { Input } from "@/components/ui/input";
import {
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
  InputGroupInput,
} from "@/components/ui/input-group";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import {
  ICON_RAIL_WIDTH,
  NAVIGATION_MAX_WIDTH,
  WorkbenchShell,
  type NavigationSizing,
} from "@/components/workbench/PrimaryNavigation";
import { NavigationSplitFooter } from "@/components/workbench/NavigationSplitFooter";
import { SecondarySidebar } from "@/components/workbench/SecondarySidebar";
import { emailInitial } from "@/features/cloud/cloudStatusModel";
import { usePreferences } from "@/features/settings/Preferences";
import { useTheme, type Theme } from "@/hooks/useTheme";
import { cn } from "@/lib/utils";
import type { Device, NodeDescriptor } from "@/api/hub.gen";
import { canUsePeerChat, type NodeOverview } from "@/features/nodes/nodes";
import {
  clearSaved,
  readLocal,
  saveLocal,
  type Account,
  type Transport,
} from "./client";
import {
  DevicesPanel,
  ProfilePanel,
  type DeviceFilterKind,
  type HubSettingsSection,
} from "./Devices";
import { HubNavIcon, LeverMark } from "./ui";
import "./hub.css";

export function HubApp({
  transport,
  origin,
}: {
  transport: Transport;
  origin?: string;
}) {
  return <Entry transport={transport} origin={origin} />;
}

export interface Workspace {
  transport: Transport;
  path: string;
  key: string;
  origin: string;
  refresh(): void;
  go(route: string): void;
  act(fn: () => Promise<void>): Promise<void>;
}

function useIsCompact() {
  const [compact, setCompact] = useState(() =>
    typeof window !== "undefined" ? window.innerWidth <= 760 : false,
  );
  useEffect(() => {
    const mq = window.matchMedia("(max-width: 760px)");
    const update = () => setCompact(mq.matches);
    update();
    mq.addEventListener("change", update);
    return () => mq.removeEventListener("change", update);
  }, []);
  return compact;
}

function Entry({
  transport,
  origin,
}: {
  transport: Transport;
  origin?: string;
}) {
  const { t } = useTranslation();
  const { theme, setTheme } = useTheme();
  const qc = useQueryClient();
  const me = useQuery({
    queryKey: ["me"],
    queryFn: () => transport.request<Account>("/api/me"),
    retry: false,
    staleTime: 1000,
  });
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const act = async (fn: () => Promise<void>) => {
    setError("");
    setBusy(true);
    try {
      await fn();
    } catch (e) {
      setError(String(e instanceof Error ? e.message : e));
    } finally {
      setBusy(false);
    }
  };
  if (me.isLoading) {
    return (
      <main className="hub-login">
        <div className="flex flex-col items-center gap-3">
          <LeverMark size={52} />
          <span className="text-xs text-muted-foreground">
            {t("hub.login.connecting")}
          </span>
        </div>
      </main>
    );
  }

  if (!me.data) {
    return (
      <main className="hub-login">
        <form
          className="hub-login-card dialog-surface"
          onSubmit={(e) => {
            e.preventDefault();
            const f = new FormData(e.currentTarget);
            void act(async () => {
              await transport.request("/api/login", "POST", {
                name: f.get("user"),
                password: f.get("password"),
              });
              await qc.invalidateQueries({ queryKey: ["me"] });
            });
          }}
        >
          <div className="flex flex-col items-center gap-2.5 text-center">
            <LeverMark size={56} />
            <div className="flex flex-col gap-0.5">
              <h1 className="text-[22px] font-semibold tracking-tight">
                {t("hub.login.title")}
              </h1>
              <p className="text-xs text-muted-foreground">
                {t("hub.login.subtitle")}
              </p>
            </div>
          </div>

          <div className="flex flex-col gap-3">
            <label className="flex flex-col gap-1.5 text-[13px] font-medium">
              {t("hub.login.username")}
              <Input
                name="user"
                autoComplete="username"
                defaultValue="admin"
                required
              />
            </label>
            <label className="flex flex-col gap-1.5 text-[13px] font-medium">
              {t("hub.login.password")}
              <Input
                name="password"
                type="password"
                autoComplete="current-password"
                required
              />
            </label>
          </div>

          <Button type="submit" className="h-9 w-full" disabled={busy}>
            {t("hub.login.submit")}
          </Button>
          {error && (
            <p role="alert" className="text-center text-xs text-destructive">
              {error}
            </p>
          )}
        </form>
      </main>
    );
  }

  return (
    <Workbench
      key={me.data.hub.id + me.data.userId}
      account={me.data}
      transport={transport}
      origin={origin ?? me.data.origin}
      theme={theme}
      onThemeChange={setTheme}
      onLogout={() =>
        void act(async () => {
          await transport.request("/api/logout", "POST", {});
          clearSaved(me.data.hub.id, me.data.userId);
          qc.clear();
          await me.refetch();
        })
      }
    />
  );
}

function useSavedFilter<T>(key: string, initial: T): [T, (value: T) => void] {
  const [local, setLocal] = useState(() => ({
    key,
    value: readLocal(key, initial),
  }));
  return [
    local.key === key ? local.value : readLocal(key, initial),
    (value) => {
      saveLocal(key, value);
      setLocal({ key, value });
    },
  ];
}

function Workbench({
  account,
  transport,
  origin,
  theme,
  onThemeChange,
  onLogout,
}: {
  account: Account;
  transport: Transport;
  origin?: string;
  theme: Theme;
  onThemeChange: (next: Theme) => void;
  onLogout: () => void;
}) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const compact = useIsCompact();
  const isMobileUI = compact;
  const { preferences } = usePreferences();

  const prefix = `lever:hub:${account.hub.id}:${account.userId}:${account.deviceId || "browser"}:`;
  const [route, setRoute] = useState(() =>
    transport.kind === "web" && location.pathname.startsWith("/s/")
      ? location.pathname
      : readLocal(prefix + "route", ""),
  );
  const parts = route.split("/").filter(Boolean);
  const space =
    account.spaces.find((v) => v.id === parts[1]) ?? account.spaces[0];
  const base = "/s/" + space.id;

  const isConversationRoute =
    parts[2] === "devices" && parts.length >= 5 && !!parts[3];
  const isDevicesTab = parts[2] === "devices" && !isConversationRoute;
  const section: HubPrimaryPage =
    parts[2] === "tasks"
      ? "tasks"
      : parts[2] === "automations"
        ? "automations"
        : parts[2] === "settings" || parts[2] === "me"
          ? "settings"
          : isDevicesTab
            ? "devices"
            : "agents";

  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [sidebarOpen, setSidebarOpen] = useState(true);
  const [accountMenuOpen, setAccountMenuOpen] = useState(false);
  const [pairDialogOpen, setPairDialogOpen] = useState(
    () => isDevicesTab && parts[3] === "pair",
  );
  const [deviceFilterKind, setDeviceFilterKind] =
    useState<DeviceFilterKind>("all");
  const [settingsSection, setSettingsSection] =
    useState<HubSettingsSection>("general");

  useEffect(() => {
    if (isDevicesTab && parts[3] === "pair") {
      setPairDialogOpen(true);
    }
  }, [isDevicesTab, parts]);

  const path = "/api/spaces/" + space.id;
  const key = prefix + space.id;

  const go = useCallback(
    (s: string) => {
      const next = base + "/" + s;
      setRoute(next);
      saveLocal(prefix + "route", next);
      if (transport.kind === "web" && location.pathname !== next)
        history.pushState(null, "", next);
      setError("");
    },
    [base, prefix, transport.kind],
  );

  useEffect(() => {
    if (transport.kind !== "web") return;
    const pop = () => setRoute(location.pathname);
    window.addEventListener("popstate", pop);
    return () => window.removeEventListener("popstate", pop);
  }, [transport]);

  const refresh = useCallback(() => {
    void qc.invalidateQueries({ queryKey: [key] });
  }, [qc, key]);

  const peerHostsRef = useRef<Map<string, HostRuntime>>(new Map());

  useEffect(() => {
    const sync = () => {
      void qc.invalidateQueries(
        { queryKey: [key] },
        { cancelRefetch: false },
      );
    };
    const wake = () => {
      if (document.visibilityState !== "hidden") sync();
    };
    window.addEventListener("focus", wake);
    document.addEventListener("visibilitychange", wake);
    window.addEventListener("online", wake);
    const closeStream =
      transport.kind === "web"
        ? subscribeChannel(path + "/realtime", "space:" + space.id, {
            onMessage: sync,
            onGap: sync,
          })
        : undefined;
    const timer = setInterval(wake, closeStream ? 60000 : 4000);
    return () => {
      window.removeEventListener("online", wake);
      closeStream?.();
      clearInterval(timer);
      window.removeEventListener("focus", wake);
      document.removeEventListener("visibilitychange", wake);
    };
  }, [key, path, qc, transport, space.id]);

  const ws: Workspace = useMemo(
    () => ({
      transport,
      path,
      key,
      origin: origin ?? location.origin,
      refresh,
      go,
      act: async (fn) => {
        setBusy(true);
        setError("");
        try {
          await fn();
          refresh();
        } catch (e) {
          setError(e instanceof Error ? e.message : String(e));
        } finally {
          setBusy(false);
        }
      },
    }),
    [transport, path, key, origin, refresh, go],
  );

  const native = transport.kind !== "web";
  const cachedQuery = <T,>(resource: string) => ({
    queryKey: [key, resource],
    initialData: native
      ? readLocal<T | undefined>(key + ":" + resource, undefined)
      : undefined,
    initialDataUpdatedAt: 0,
    retry: false,
    staleTime: 1000,
    queryFn: async () => {
      const value = await transport.request<T>(path + "/" + resource);
      if (native) saveLocal(key + ":" + resource, value);
      return value;
    },
  });

  const devices = useQuery(cachedQuery<Device[]>("devices"));

  const resourceError = devices.error;
  const hubOffline =
    !error &&
    (resourceError?.message === "暂时无法连接 Hub" ||
      resourceError?.message === "Unable to connect to Hub right now");
  const list = devices.data ?? [];

  const peerDevices = useMemo(
    () =>
      list.filter(
        (d) =>
          !d.revoked &&
          d.role !== "controller" &&
          !!d.node &&
          canUsePeerChat(d.node),
      ),
    [list],
  );
  const onlinePeerDevices = useMemo(
    () => peerDevices.filter((d) => d.online),
    [peerDevices],
  );

  const routeDevice = isConversationRoute
    ? list.find((d) => d.id === parts[3])
    : undefined;
  const privateChat = isConversationRoute && parts[4] === "private";
  const routeChat =
    isConversationRoute && (parts[4] === "chats" || privateChat)
      ? parts[5]
      : undefined;
  const routeAgent =
    isConversationRoute && parts[4] === "agents" ? parts[5] : undefined;
  const routeTopic = parts[6] === "topics" ? parts[7] : undefined;
  const routeRecordKind = ["requests", "runs"].includes(parts.at(-2) ?? "")
    ? parts.at(-2)
    : undefined;
  const routeRecordId = routeRecordKind ? parts.at(-1) : undefined;

  // Translate Hub conversation URLs into flat App navigation targets.
  const routeNavSig =
    isConversationRoute && routeDevice
      ? `${routeDevice.id}|${routeAgent ?? ""}|${routeChat ?? ""}|${routeTopic ?? ""}|${routeRecordKind ?? ""}|${routeRecordId ?? ""}`
      : "";
  const lastNavSigRef = useRef("");
  const navKeyRef = useRef(0);
  const [navigateTarget, setNavigateTarget] = useState<
    HubNavigateTarget | undefined
  >(undefined);
  useEffect(() => {
    if (!routeNavSig || routeNavSig === lastNavSigRef.current || !routeDevice)
      return;
    lastNavSigRef.current = routeNavSig;
    setNavigateTarget({
      hostId: routeDevice.id,
      agentId: routeAgent,
      chatId: routeChat,
      topicId: routeTopic,
      runId: routeRecordKind === "runs" ? routeRecordId : undefined,
      requestId: routeRecordKind === "requests" ? routeRecordId : undefined,
      key: ++navKeyRef.current,
    });
  }, [
    routeNavSig,
    routeDevice,
    routeAgent,
    routeChat,
    routeTopic,
    routeRecordKind,
    routeRecordId,
  ]);

  const [search, setSearch] = useSavedFilter(
    key + ":" + section + ":search",
    "",
  );

  const deviceCounts = useMemo(() => {
    const active = list.filter((d) => !d.revoked);
    return {
      all: list.length,
      online: active.filter((d) => d.online).length,
      offline: active.filter((d) => !d.online).length,
      executors: active.filter((d) => d.role !== "controller").length,
      controllers: active.filter((d) => d.role === "controller").length,
    };
  }, [list]);

  const browser = !!account.sessionId;

  const handlePageChange = useCallback(
    (next: HubPrimaryPage) => {
      go(next);
    },
    [go],
  );

  const renderNavigation = useCallback(
    (navigation: NavigationSizing) => {
      const { sizing, restingWidth, width, resizing, toggle, handleProps } =
        navigation;
      return (
        <nav
          aria-label={t("hub.nav.workspace")}
          className="primary-navigation"
          data-expanded={sizing.expanded}
          data-resizing={resizing}
        >
          <div className="navigation-drag-area" aria-hidden="true">
            <span className="navigation-wordmark">Lever</span>
          </div>

          <button
            type="button"
            className={cn("navigation-item", section === "agents" && "active")}
            aria-label={t("hub.nav.agents")}
            title={t("hub.nav.agents")}
            aria-current={section === "agents" ? "page" : undefined}
            onClick={() => go("agents")}
          >
            <HubNavIcon name="agents" />
            <span>{t("hub.nav.agents")}</span>
          </button>

          <button
            type="button"
            className={cn("navigation-item", section === "tasks" && "active")}
            aria-label={t("hub.nav.tasks")}
            title={t("hub.nav.tasks")}
            aria-current={section === "tasks" ? "page" : undefined}
            onClick={() => go("tasks")}
          >
            <HubNavIcon name="tasks" />
            <span>{t("hub.nav.tasks")}</span>
          </button>

          <button
            type="button"
            className={cn(
              "navigation-item",
              section === "automations" && "active",
            )}
            aria-label={t("nav.automations")}
            title={t("nav.automations")}
            aria-current={section === "automations" ? "page" : undefined}
            onClick={() => go("automations")}
          >
            <HubNavIcon name="automations" />
            <span>{t("nav.automations")}</span>
          </button>

          <button
            type="button"
            className={cn("navigation-item", section === "devices" && "active")}
            aria-label={t("hub.nav.devices")}
            title={t("hub.nav.devices")}
            aria-current={section === "devices" ? "page" : undefined}
            onClick={() => go("devices")}
          >
            <HubNavIcon name="devices" />
            <span>{t("hub.nav.devices")}</span>
          </button>

          <div className="hub-nav-spacer flex-1" />

          {account.spaces.length > 1 && (
            <div className="hub-space-switcher">
              <Select
                value={space.id}
                onValueChange={(nextSpace) => {
                  const next = "/s/" + nextSpace + "/" + section;
                  setRoute(next);
                  saveLocal(prefix + "route", next);
                  if (transport.kind === "web" && location.pathname !== next)
                    history.pushState(null, "", next);
                }}
              >
                <SelectTrigger
                  size="sm"
                  aria-label={t("hub.nav.space")}
                  className="h-8 w-full border-(--surface-border) bg-background/70 text-xs"
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {account.spaces.map((s) => (
                    <SelectItem key={s.id} value={s.id}>
                      {s.name}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          )}

          <NavigationSplitFooter
            visualState="online"
            label={space.name || t("cloudNav.hubAccount")}
            initial={emailInitial(space.name || account.userId)}
            sublabel={t("cloudNav.hubAccount")}
            accountTitle={`${space.name || t("cloudNav.hubAccount")} · ${t("cloudNav.statusConnected")}`}
            accountAriaLabel={t("cloudNav.hubAccount")}
            popoverOpen={accountMenuOpen}
            onPopoverOpenChange={setAccountMenuOpen}
            popoverContent={
              <>
                <div className="cloud-pop-section">
                  <div className="cloud-pop-identity">
                    <span className="cloud-pop-avatar-lg" aria-hidden="true">
                      {emailInitial(space.name || account.userId)}
                      <span
                        className="cloud-nav-avatar-dot"
                        data-state="online"
                      />
                    </span>
                    <div className="cloud-pop-id-meta">
                      <div className="truncate text-[13px] font-semibold text-foreground">
                        {space.name || t("cloudNav.hubAccount")}
                      </div>
                      <div className="cloud-pop-badges">
                        <span className="cloud-pop-pill" data-tone="positive">
                          {t("cloudNav.statusConnected")}
                        </span>
                        <span className="cloud-pop-pill">Hub</span>
                      </div>
                    </div>
                  </div>
                </div>
                <div className="cloud-pop-menu">
                  <button
                    type="button"
                    className="cloud-pop-menu-item"
                    onClick={() => {
                      setAccountMenuOpen(false);
                      setSettingsSection("account");
                      go("settings");
                    }}
                  >
                    <User className="size-3.5" />
                    <span>{t("cloudNav.hubOpenSettings")}</span>
                  </button>
                  <div className="cloud-pop-menu-sep" role="separator" />
                  <button
                    type="button"
                    className="cloud-pop-menu-item is-danger"
                    onClick={() => {
                      setAccountMenuOpen(false);
                      onLogout();
                    }}
                  >
                    <LogOut className="size-3.5" />
                    <span>{t("cloudNav.hubSignOut")}</span>
                  </button>
                </div>
              </>
            }
            settings={{
              active: section === "settings",
              label: isMobileUI ? t("hub.nav.me") : t("hub.nav.settings"),
              title: t("hub.nav.settings"),
              icon: <HubNavIcon name="settings" size={18} />,
              onClick: () => go("settings"),
            }}
          />

          <div
            className="navigation-resize"
            role="separator"
            tabIndex={0}
            aria-label={t("hub.nav.resize")}
            aria-orientation="vertical"
            aria-valuemin={ICON_RAIL_WIDTH}
            aria-valuemax={NAVIGATION_MAX_WIDTH}
            aria-valuenow={resizing ? Math.round(width.get()) : restingWidth}
            onDoubleClick={toggle}
            {...handleProps}
          />
        </nav>
      );
    },
    [
      section,
      isMobileUI,
      account.spaces,
      account.userId,
      space.id,
      space.name,
      accountMenuOpen,
      onLogout,
      prefix,
      transport.kind,
      go,
      t,
    ],
  );

  // The aggregate may include other workstations. Only expose peers available
  // to the current space and session, using the same allowlist as navigation.
  // Live per-host updates flow over each host's Centrifuge subscription, so
  // re-seed from /api/nodes only on initial mount, online-set changes, or space sync.
  const onlinePeerSignature = useMemo(
    () =>
      onlinePeerDevices
        .map((d) => d.id)
        .sort()
        .join(","),
    [onlinePeerDevices],
  );
  const directory = useQuery({
    queryKey: [key, "agent-directory", onlinePeerSignature],
    queryFn: () => transport.request<NodeOverview[]>("/api/nodes"),
    enabled: onlinePeerDevices.length > 0,
    staleTime: 30_000,
    retry: false,
  });
  const nodeDirectory = useMemo<NodeOverview[]>(() => {
    const byId = new Map(
      directory.data?.map((entry) => [entry.node.nodeId, entry]),
    );
    return peerDevices.map((device) => {
      const node: NodeDescriptor = {
        ...device.node!,
        name: device.name,
        online: device.online,
        draining: device.draining,
      };
      const entry = byId.get(device.id);
      return entry
        ? { ...entry, node }
        : { node, agents: [], chats: [], conversations: [], cursor: 0 };
    });
  }, [directory.data, peerDevices]);

  const prevRemoteHostsRef = useRef<readonly HostRuntime[]>([]);
  const remoteHosts = useMemo<readonly HostRuntime[]>(() => {
    const listHosts: HostRuntime[] = [];
    for (const entry of nodeDirectory) {
      const cacheKey = `${space.id}:${entry.node.nodeId}`;
      let host = peerHostsRef.current.get(cacheKey);
      if (!host) {
        host = createHostRuntime({
          id: entry.node.nodeId,
          node: entry.node,
          route: entry.route,
          rttMs: entry.rttMs,
          spaceId: space.id,
        });
        peerHostsRef.current.set(cacheKey, host);
        if (entry.agents?.length) {
          host.client.setQueryData(
            ["overview"],
            preparePeerOverview(entry, entry.node, host.client),
          );
        }
      }
      listHosts.push(host);
    }
    if (sameHostList(prevRemoteHostsRef.current, listHosts)) {
      return prevRemoteHostsRef.current;
    }
    prevRemoteHostsRef.current = listHosts;
    return listHosts;
  }, [nodeDirectory, space.id]);

  useLayoutEffect(() => {
    for (const entry of nodeDirectory) {
      const cacheKey = `${space.id}:${entry.node.nodeId}`;
      const host = peerHostsRef.current.get(cacheKey);
      if (!host) continue;
      host.updateDescriptor(entry.node, entry.route, entry.rttMs, space.id);
      if (entry.agents?.length) {
        const cache = host.client;
        const previous = cache.getQueryData<Overview>(["overview"]);
        if (
          !previous ||
          previous.syncCursor?.epoch !== entry.syncCursor?.epoch ||
          previous.cursor < entry.cursor
        ) {
          cache.setQueryData(
            ["overview"],
            preparePeerOverview(entry, entry.node, cache),
          );
        }
      }
    }
  }, [nodeDirectory, space.id]);

  useEffect(() => {
    if (!devices.isSuccess) return;
    const activeKeys = new Set(
      nodeDirectory.map((entry) => `${space.id}:${entry.node.nodeId}`),
    );
    for (const [cacheKey, host] of peerHostsRef.current) {
      if (activeKeys.has(cacheKey)) continue;
      clearPeerCache(host.client);
      host.client.clear();
      peerHostsRef.current.delete(cacheKey);
    }
  }, [devices.isSuccess, nodeDirectory, space.id]);

  useEffect(
    () => () => {
      for (const host of peerHostsRef.current.values()) {
        clearPeerCache(host.client);
        host.client.clear();
      }
      peerHostsRef.current.clear();
    },
    [],
  );

  const defaultRemoteHost = useMemo(
    () =>
      remoteHosts.find((host) => host.node?.online) ?? remoteHosts[0] ?? null,
    [remoteHosts],
  );

  const renderHubPage = useCallback(
    (page: Exclude<HubPrimaryPage, "agents" | "tasks" | "automations">) => (
      <div
        className={cn(
          "workspace-frame",
          page === "settings" && "settings-page",
        )}
        aria-busy={busy}
      >
        <SecondarySidebar
          id={`hub-${page}-sidebar`}
          open={sidebarOpen}
          onOpenChange={setSidebarOpen}
          label={
            sidebarOpen ? t("hub.nav.hideSidebar") : t("hub.nav.showSidebar")
          }
        >
          {page === "devices" && (
            <>
              <div className="sidebar-heading">
                <h1>{t("hub.devices.title")}</h1>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-sm"
                  aria-label={t("hub.devices.pairNew")}
                  title={t("hub.devices.pairNew")}
                  onClick={() => setPairDialogOpen(true)}
                >
                  <Plus className="size-4" />
                </Button>
              </div>
              <div className="hub-sidebar-search">
                <InputGroup className="sidebar-search-control">
                  <InputGroupAddon>
                    <Search className="size-3.5" aria-hidden="true" />
                  </InputGroupAddon>
                  <InputGroupInput
                    type="search"
                    aria-label={t("hub.devices.search")}
                    placeholder={t("hub.devices.search")}
                    value={search}
                    onChange={(e) => setSearch(e.target.value)}
                  />
                  {search && (
                    <InputGroupAddon align="inline-end">
                      <InputGroupButton
                        size="icon-xs"
                        aria-label={t("hub.devices.clearSearch")}
                        onClick={() => setSearch("")}
                      >
                        <X />
                      </InputGroupButton>
                    </InputGroupAddon>
                  )}
                </InputGroup>
              </div>
              <nav
                className="hub-sidebar-nav"
                aria-label={t("hub.devices.filterAria")}
              >
                <div className="hub-sidebar-nav-group">
                  <div className="hub-sidebar-nav-label">
                    {t("hub.devices.views")}
                  </div>
                  {(
                    [
                      [
                        "all",
                        t("hub.devices.filterAll"),
                        Monitor,
                        deviceCounts.all,
                      ],
                      [
                        "online",
                        t("hub.device.status.online"),
                        Wifi,
                        deviceCounts.online,
                      ],
                      [
                        "offline",
                        t("hub.device.status.offline"),
                        WifiOff,
                        deviceCounts.offline,
                      ],
                      [
                        "executors",
                        t("hub.devices.filterExecutors"),
                        Laptop,
                        deviceCounts.executors,
                      ],
                      [
                        "controllers",
                        t("hub.device.role.controller"),
                        Smartphone,
                        deviceCounts.controllers,
                      ],
                    ] as const
                  ).map(([val, text, Icon, count]) => (
                    <Button
                      key={val}
                      type="button"
                      variant="ghost"
                      className="sidebar-nav-item hub-sidebar-nav-row"
                      aria-current={deviceFilterKind === val ? "page" : undefined}
                      onClick={() => {
                        setDeviceFilterKind(val);
                        if (compact) setSidebarOpen(false);
                      }}
                    >
                      <Icon className="size-3.5 shrink-0 opacity-75" />
                      <span className="min-w-0 flex-1 truncate text-left">
                        {text}
                      </span>
                      <span className="text-[11px] tabular-nums opacity-70">
                        {count}
                      </span>
                    </Button>
                  ))}
                </div>
              </nav>
            </>
          )}

          {page === "settings" && (
            <>
              <div className="sidebar-heading">
                <h1>{t("hub.settings.title")}</h1>
              </div>
              <nav
                className="settings-navigation pt-3"
                aria-label={t("hub.settings.navAria")}
              >
                <section className="settings-navigation-group">
                  <h2>{t("hub.settings.preferencesGroup")}</h2>
                  <Button
                    type="button"
                    variant="ghost"
                    className="sidebar-nav-item"
                    aria-current={
                      settingsSection === "general" ? "page" : undefined
                    }
                    onClick={() => {
                      setSettingsSection("general");
                      if (compact) setSidebarOpen(false);
                    }}
                  >
                    <Settings2 data-icon="inline-start" />
                    <span className="truncate">{t("hub.settings.general")}</span>
                  </Button>
                  {browser && (
                    <Button
                      type="button"
                      variant="ghost"
                      className="sidebar-nav-item"
                      aria-current={
                        settingsSection === "notifications" ? "page" : undefined
                      }
                      onClick={() => {
                        setSettingsSection("notifications");
                        if (compact) setSidebarOpen(false);
                      }}
                    >
                      <Bell data-icon="inline-start" />
                      <span className="truncate">
                        {t("hub.settings.notifications")}
                      </span>
                    </Button>
                  )}
                </section>
                <section className="settings-navigation-group">
                  <h2>{t("hub.settings.spaceSecurityGroup")}</h2>
                  {browser && (
                    <Button
                      type="button"
                      variant="ghost"
                      className="sidebar-nav-item"
                      aria-current={
                        settingsSection === "sessions" ? "page" : undefined
                      }
                      onClick={() => {
                        setSettingsSection("sessions");
                        if (compact) setSidebarOpen(false);
                      }}
                    >
                      <Shield data-icon="inline-start" />
                      <span className="truncate">
                        {t("hub.settings.sessions")}
                      </span>
                    </Button>
                  )}
                  <Button
                    type="button"
                    variant="ghost"
                    className="sidebar-nav-item"
                    aria-current={
                      settingsSection === "account" ? "page" : undefined
                    }
                    onClick={() => {
                      setSettingsSection("account");
                      if (compact) setSidebarOpen(false);
                    }}
                  >
                    <User data-icon="inline-start" />
                    <span className="truncate">{t("hub.settings.account")}</span>
                  </Button>
                </section>
              </nav>
            </>
          )}
        </SecondarySidebar>

        <main className="workbench">
          {(error || resourceError) && (
            <div
              className={cn(
                "mx-4 mt-3 flex items-center justify-between gap-2 rounded-xl border px-3 py-2 text-xs",
                hubOffline
                  ? "border-border bg-muted/50 text-muted-foreground"
                  : "border-destructive/30 bg-destructive/10 text-destructive",
              )}
              role={hubOffline ? "status" : "alert"}
            >
              <span>
                {hubOffline
                  ? t("hub.status.offline")
                  : error || resourceError?.message}
              </span>
              <Button type="button" size="xs" variant="ghost" onClick={refresh}>
                {t("hub.devices.refresh")}
              </Button>
            </div>
          )}

          {page === "devices" ? (
            <DevicesPanel
              ws={ws}
              devices={list}
              ownDevice={account.deviceId}
              spaceName={space.name}
              filter={isMobileUI ? "all" : deviceFilterKind}
              search={isMobileUI ? "" : search}
              pairOpen={pairDialogOpen}
              onPairOpenChange={setPairDialogOpen}
            />
          ) : (
            <ProfilePanel
              ws={ws}
              logout={onLogout}
              browser={browser}
              ownDevice={account.deviceId}
              spaceName={space.name}
              theme={theme}
              onThemeChange={onThemeChange}
              section={isMobileUI ? "all" : settingsSection}
            />
          )}
        </main>
      </div>
    ),
    [
      busy,
      sidebarOpen,
      search,
      list,
      compact,
      deviceCounts,
      deviceFilterKind,
      settingsSection,
      browser,
      error,
      resourceError,
      hubOffline,
      refresh,
      ws,
      account.deviceId,
      space.name,
      isMobileUI,
      onLogout,
      theme,
      onThemeChange,
      qc,
      setSearch,
      t,
    ],
  );

  const hubHost = useMemo<HubWorkbenchHost | undefined>(() => {
    if (!defaultRemoteHost || onlinePeerDevices.length === 0) return undefined;
    return {
      page: section,
      onPageChange: handlePageChange,
      onNavigateHandled(id) {
        setNavigateTarget((current) => (current?.key === id ? undefined : current));
      },
      renderNavigation,
      renderPage: renderHubPage,
      navigateTarget,
    };
  }, [
    defaultRemoteHost,
    onlinePeerDevices.length,
    section,
    handlePageChange,
    renderNavigation,
    renderHubPage,
    navigateTarget,
  ]);

  if (hubHost && defaultRemoteHost && remoteHosts.length > 0) {
    return (
      <HostRegistryProvider
        hosts={remoteHosts}
        localHost={null}
        nodeDirectory={nodeDirectory}
        nodeDirectoryLoaded={!directory.isPending}
      >
        <HostProvider host={defaultRemoteHost}>
          <App key={space.id} hub={hubHost} />
        </HostProvider>
      </HostRegistryProvider>
    );
  }

  // Fallback shell when no peer_v1 device is paired yet.
  const noop = () => {};
  return (
    <WorkbenchShell
      className="hub-workbench-shell"
      customNavigation={renderNavigation}
      secondarySidebarWidth={preferences.secondarySidebarWidth}
      page="agents"
      providers={[]}
      onPreview={noop}
      onAgents={() => go("agents")}
      onTasks={() => go("tasks")}
      onAutomations={() => go("automations")}
      onSkills={noop}
      onUsageStats={noop}
      onSettings={() => go("settings")}
      onPlugins={noop}
    >
      {section !== "agents" &&
      section !== "tasks" &&
      section !== "automations" ? (
        renderHubPage(section)
      ) : (
        <div className="workspace-frame agents-frame">
          <main className="workbench">
            <div className="flex flex-1 items-center justify-center p-6">
              <Empty>
                <EmptyHeader>
                  <div className="mb-2 flex justify-center">
                    <LeverMark size={52} />
                  </div>
                  <EmptyTitle>
                    {section === "tasks"
                      ? t("hub.nav.tasks")
                      : section === "automations"
                        ? t("nav.automations")
                        : "Lever Hub"}
                  </EmptyTitle>
                  <EmptyDescription>
                    {devices.isLoading
                      ? t("hub.empty.loadingDevices")
                      : list.length === 0
                        ? section === "tasks"
                          ? t("hub.empty.pairForTasks")
                          : t("hub.empty.pairForWorkbench")
                        : t("hub.empty.noOnlineDevices")}
                  </EmptyDescription>
                </EmptyHeader>
                {!devices.isLoading && (
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    onClick={() => {
                      if (list.length === 0) setPairDialogOpen(true);
                      go(list.length === 0 ? "devices/pair" : "devices");
                    }}
                  >
                    <QrCode data-icon="inline-start" />
                    {list.length === 0
                      ? t("hub.empty.pairFirstDevice")
                      : t("hub.empty.viewDeviceStatus")}
                  </Button>
                )}
              </Empty>
            </div>
          </main>
        </div>
      )}
    </WorkbenchShell>
  );
}

export function deviceStatus(d: Device) {
  return d.revoked
    ? i18n.t("hub.device.status.revoked")
    : d.draining
      ? i18n.t("hub.device.status.draining")
      : d.online
        ? i18n.t("hub.device.status.online")
        : i18n.t("hub.device.status.offline");
}
