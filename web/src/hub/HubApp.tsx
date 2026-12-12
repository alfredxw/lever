import {
  queryClient,
  setPeerNode,
} from "@/api/client";
import { subscribeChannel } from "@/api/realtime";
import {
  useCallback,
  useEffect,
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
import { SecondarySidebar } from "@/components/workbench/SecondarySidebar";
import { usePreferences } from "@/features/settings/Preferences";
import { useTheme, type Theme } from "@/hooks/useTheme";
import { cn } from "@/lib/utils";
import type { Device, NodeDescriptor } from "@/api/hub.gen";
import { canUsePeerChat } from "@/features/nodes/nodes";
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

function isHubQueryKey(first: unknown): boolean {
  const s = String(first ?? "");
  return s === "me" || s === "hub" || s.startsWith("lever:hub:");
}

function clearWorkbenchQueries() {
  queryClient.removeQueries({
    predicate: (query) => !isHubQueryKey(query.queryKey[0]),
  });
}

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
  useEffect(() => {
    if (!me.data) {
      setPeerNode(null);
      clearWorkbenchQueries();
    }
  }, [me.data]);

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
          setPeerNode(null);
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
      : parts[2] === "settings" || parts[2] === "me"
        ? "settings"
        : isDevicesTab
          ? "devices"
          : "agents";

  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [sidebarOpen, setSidebarOpen] = useState(true);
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

  useEffect(() => {
    const sync = () => {
      void qc.invalidateQueries(
        { queryKey: [key] },
        { cancelRefetch: false },
      );
      void queryClient.invalidateQueries(
        { queryKey: ["overview"] },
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
          canUsePeerChat(d.node) &&
          d.online,
      ),
    [list],
  );

  const [savedDeviceId, setSavedDeviceId] = useSavedFilter(
    key + ":active-peer-device",
    "",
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

  const activePeerDevice = useMemo(() => {
    if (routeDevice && peerDevices.some((d) => d.id === routeDevice.id)) {
      return routeDevice;
    }
    if (savedDeviceId) {
      const saved = peerDevices.find((d) => d.id === savedDeviceId);
      if (saved) return saved;
    }
    return peerDevices.find((d) => d.online) ?? peerDevices[0];
  }, [routeDevice, peerDevices, savedDeviceId]);

  const activeNodeDescriptor = useMemo<NodeDescriptor | undefined>(() => {
    if (!activePeerDevice?.node) return undefined;
    return {
      ...activePeerDevice.node,
      name: activePeerDevice.name,
      online: activePeerDevice.online,
      draining: activePeerDevice.draining,
    };
  }, [activePeerDevice]);

  // Synchronously bind peer transport before <App /> mounts or switches devices.
  const prevPeerIdRef = useRef<string | null>(null);
  const nextPeerId = activeNodeDescriptor ? activePeerDevice!.id : null;
  if (nextPeerId !== prevPeerIdRef.current) {
    prevPeerIdRef.current = nextPeerId;
    setPeerNode(
      activeNodeDescriptor && activePeerDevice
        ? {
            nodeId: activePeerDevice.id,
            node: activeNodeDescriptor,
            spaceId: space.id,
          }
        : null,
    );
    clearWorkbenchQueries();
  } else if (activeNodeDescriptor && activePeerDevice) {
    setPeerNode({
      nodeId: activePeerDevice.id,
      node: activeNodeDescriptor,
      spaceId: space.id,
    });
  }

  useEffect(() => {
    return () => {
      setPeerNode(null);
    };
  }, []);

  const prevPeerOnlineRef = useRef<boolean | undefined>(undefined);
  useEffect(() => {
    const online = activeNodeDescriptor?.online;
    if (prevPeerOnlineRef.current === false && online === true) {
      void queryClient.invalidateQueries();
    }
    prevPeerOnlineRef.current = online;
  }, [activeNodeDescriptor?.nodeId, activeNodeDescriptor?.online]);

  // Translate Hub conversation URLs into Desktop App navigation targets.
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
    if (!routeNavSig || routeNavSig === lastNavSigRef.current) return;
    lastNavSigRef.current = routeNavSig;
    setNavigateTarget({
      agentId: routeAgent,
      chatId: routeChat,
      topicId: routeTopic,
      runId: routeRecordKind === "runs" ? routeRecordId : undefined,
      requestId: routeRecordKind === "requests" ? routeRecordId : undefined,
      key: ++navKeyRef.current,
    });
  }, [routeNavSig, routeAgent, routeChat, routeTopic, routeRecordKind, routeRecordId]);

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

          <button
            type="button"
            className={cn(
              "navigation-item",
              section === "settings" && "active",
            )}
            aria-label={isMobileUI ? t("hub.nav.me") : t("hub.nav.settings")}
            title={t("hub.nav.settings")}
            aria-current={section === "settings" ? "page" : undefined}
            onClick={() => go("settings")}
          >
            <HubNavIcon name="settings" />
            <span>{isMobileUI ? t("hub.nav.me") : t("hub.nav.settings")}</span>
          </button>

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
      space.id,
      prefix,
      transport.kind,
      go,
      t,
    ],
  );

  const deviceSelector = useMemo(() => {
    if (!activePeerDevice) return undefined;
    if (
      peerDevices.length <= 1 &&
      activePeerDevice.online &&
      !activePeerDevice.draining
    ) {
      return undefined;
    }
    return (
      <div className="mx-(--sidebar-gutter) mb-1 flex flex-col gap-1">
        {peerDevices.length > 1 ? (
          <Select
            value={activePeerDevice.id}
            onValueChange={(nextId) => {
              setSavedDeviceId(nextId);
              if (isConversationRoute) go("agents");
            }}
          >
            <SelectTrigger
              size="sm"
              className="h-8 w-full text-xs"
              aria-label={t("hub.nav.switchDevice")}
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {peerDevices.map((d) => (
                <SelectItem key={d.id} value={d.id}>
                  <span className="inline-flex items-center gap-1.5">
                    <span
                      className={cn(
                        "size-1.5 rounded-full",
                        d.online && !d.draining
                          ? "bg-emerald-500"
                          : d.draining
                            ? "bg-amber-500"
                            : "bg-muted-foreground/45",
                      )}
                    />
                    <span>{d.name}</span>
                  </span>
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        ) : (
          <div className="flex items-center gap-1.5 rounded-md border border-(--surface-border) bg-muted/40 px-2.5 py-1 text-[11px] text-muted-foreground">
            <span
              className={cn(
                "size-1.5 shrink-0 rounded-full",
                activePeerDevice.draining
                  ? "bg-amber-500"
                  : "bg-muted-foreground/50",
              )}
            />
            <span className="truncate">
              {activePeerDevice.name} ·{" "}
              {activePeerDevice.draining
                ? t("hub.device.status.draining")
                : t("hub.device.status.offline")}
            </span>
          </div>
        )}
      </div>
    );
  }, [
    activePeerDevice,
    peerDevices,
    setSavedDeviceId,
    isConversationRoute,
    go,
    t,
  ]);

  const renderHubPage = useCallback(
    (page: Exclude<HubPrimaryPage, "agents" | "tasks">) => (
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
    if (!activeNodeDescriptor || !activePeerDevice) return undefined;
    return {
      page: section,
      onPageChange: handlePageChange,
      activeNode: activeNodeDescriptor,
      deviceSelector,
      renderNavigation,
      renderPage: renderHubPage,
      navigateTarget,
    };
  }, [
    activeNodeDescriptor,
    activePeerDevice,
    section,
    handlePageChange,
    deviceSelector,
    renderNavigation,
    renderHubPage,
    navigateTarget,
  ]);

  if (hubHost && activePeerDevice) {
    return <App key={activePeerDevice.id} hub={hubHost} />;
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
      onAutomations={noop}
      onSkills={noop}
      onUsageStats={noop}
      onSettings={() => go("settings")}
      onPlugins={noop}
    >
      {section !== "agents" && section !== "tasks" ? (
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
                    {section === "tasks" ? t("hub.nav.tasks") : "Lever Hub"}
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
