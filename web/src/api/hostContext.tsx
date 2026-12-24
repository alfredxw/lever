import {
  createContext,
  memo,
  useContext,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useSyncExternalStore,
  type Context,
  type ReactNode,
} from "react";
import {
  QueryClientProvider,
  useQuery,
  type QueryClient,
} from "@tanstack/react-query";
import type { NodeDescriptor } from "./hub.gen";
import type { Event as LeverEvent, Overview } from "./types.gen";
import {
  selectWorkbenchOverview,
  type WorkbenchOverview,
} from "@/components/workbench/workbenchOverview";
import {
  clearPeerCache,
  clientApi,
  connectEvents,
  createQueryClient,
  fetchLocalOverview,
  localQueryClient,
  peerApiBaseUrl,
  peerApiUrl,
  peerRealtimeConfig,
  registerClientPeer,
  type PeerNodeConfig,
  type PeerRealtimeConfig,
} from "./client";
import type { NodeDiagnostics, NodeOverview } from "@/features/nodes/nodes";
import {
  DraftScope,
  deviceDraftPrefix,
} from "@/features/chat/composerDraft";
import type { WorkspaceTool } from "@/features/settings/Preferences";
import { flushDirtyClientNoteDrafts } from "@/features/tasks/useTaskNote";

export const LOCAL_HOST_ID = "local" as const;
export type HostId = typeof LOCAL_HOST_ID | (string & {});

export function agentAddressKey(hostId: HostId, agentId: string): string {
  return hostId === LOCAL_HOST_ID ? agentId : `node/${hostId}/${agentId}`;
}

export function parseAgentAddress(key: string): {
  hostId: HostId;
  agentId: string;
} {
  if (key.startsWith("node/")) {
    const rest = key.slice(5);
    const slash = rest.indexOf("/");
    if (slash > 0 && slash < rest.length - 1) {
      return { hostId: rest.slice(0, slash), agentId: rest.slice(slash + 1) };
    }
  }
  return { hostId: LOCAL_HOST_ID, agentId: key };
}

export interface HostCapabilities {
  readonly online: boolean;
  readonly draining: boolean;
  readonly canControl: boolean;
  readonly canManage: boolean;
  readonly files: boolean;
  readonly diff: boolean;
  readonly terminal: boolean;
  readonly terminalV3: boolean;
  readonly profile: boolean;
  readonly browser: boolean;
  readonly notes: boolean;
  readonly plugins: boolean;
  readonly automations: boolean;
  readonly works: boolean;
  readonly allowedTools?: readonly WorkspaceTool[];
}

const LOCAL_CAPABILITIES: HostCapabilities = {
  online: true,
  draining: false,
  canControl: true,
  canManage: true,
  files: true,
  diff: true,
  terminal: true,
  terminalV3: true,
  profile: true,
  browser: true,
  notes: true,
  plugins: true,
  automations: true,
  works: true,
  allowedTools: undefined,
};

export function computeHostCapabilities(
  node?: NodeDescriptor,
): HostCapabilities {
  if (!node) return LOCAL_CAPABILITIES;
  const online = Boolean(node.online);
  const draining = Boolean(node.draining);
  const canControl = online && !draining && node.canControl !== false;
  const canManage =
    online &&
    !draining &&
    node.accessLevel === "admin" &&
    Boolean(node.features?.includes("agent_manage_v1"));
  const canWorkspace = ["workspace", "admin"].includes(node.accessLevel);
  const files = Boolean(node.features?.includes("fs_v1") && canWorkspace);
  const diff = files;
  const terminal =
    node.accessLevel === "admin" &&
    Boolean(node.features?.includes("terminal_v1"));
  const terminalV3 =
    terminal && Boolean(node.features?.includes("terminal_v3"));
  const remoteBrowser =
    node.accessLevel === "admin" &&
    !node.readOnlyFs &&
    Boolean(node.features?.includes("browser_v1"));
  const profile = canManage;
  const automations = Boolean(
    canWorkspace && node.features?.includes("automations_v1"),
  );
  const allowedTools: WorkspaceTool[] = [];
  if (files) allowedTools.push("files", "diff");
  if (terminal) allowedTools.push("terminal");
  if (remoteBrowser) allowedTools.push("browser");
  if (node.accessLevel === "admin" && node.features?.includes("desktop_v1"))
    allowedTools.push("desktop");
  if (profile) allowedTools.push("profile");
  return {
    online,
    draining,
    canControl,
    canManage,
    files,
    diff,
    terminal,
    terminalV3,
    profile,
    browser: remoteBrowser,
    notes: canWorkspace,
    plugins: false,
    automations,
    works: canWorkspace,
    allowedTools,
  };
}

export function canWriteHostNotes(host: HostRuntime): boolean {
  if (!host.isRemote) return host.capabilities.notes;
  return (
    host.capabilities.notes &&
    host.capabilities.online &&
    !host.node?.readOnlyFs
  );
}

export interface HostDescriptorDelta {
  publicKeyChanged: boolean;
  scopeChanged: boolean;
  onlineChanged: boolean;
}

export interface HostRuntime {
  readonly id: HostId;
  readonly isRemote: boolean;
  readonly spaceId: string;
  readonly client: QueryClient;
  readonly draftPrefix: string;
  readonly peer: PeerNodeConfig | null;
  readonly node: NodeDescriptor | undefined;
  readonly route: string | undefined;
  readonly rttMs: number | undefined;
  readonly reconnecting: boolean;
  readonly connecting: boolean;
  readonly diagnostics: NodeDiagnostics | undefined;
  readonly capabilities: HostCapabilities;
  readonly api: <T>(
    path: string,
    body?: unknown,
    method?: string,
    signal?: AbortSignal,
  ) => Promise<T>;
  readonly apiUrl: (path: string) => string;
  readonly apiBaseUrl: () => string;
  readonly realtimeConfig: () => PeerRealtimeConfig;
  readonly observeEvents: (listener: (event: LeverEvent) => void) => () => void;
  readonly dispatchEvent: (event: LeverEvent) => void;
  readonly subscribeMeta: (listener: () => void) => () => void;
  readonly getMetaVersion: () => number;
  readonly updateDescriptor: (
    node?: NodeDescriptor,
    route?: string,
    rttMs?: number,
    spaceId?: string,
    reconnecting?: boolean,
    diagnostics?: NodeDiagnostics,
    connecting?: boolean,
  ) => HostDescriptorDelta;
}

function sameNodeScope(a?: NodeDescriptor, b?: NodeDescriptor): boolean {
  if (!a || !b) return a === b;
  return (
    a.nodeId === b.nodeId &&
    a.publicKey === b.publicKey &&
    a.accessLevel === b.accessLevel &&
    a.canControl === b.canControl &&
    a.readOnlyFs === b.readOnlyFs &&
    JSON.stringify(a.features ?? []) === JSON.stringify(b.features ?? [])
  );
}

function sameDiagnostics(
  a?: NodeDiagnostics,
  b?: NodeDiagnostics,
  includeTimestamps = false,
): boolean {
  if (
    (a?.accessMode ?? "") !== (b?.accessMode ?? "") ||
    Boolean(a?.cloudManaged) !== Boolean(b?.cloudManaged) ||
    (a?.lastRoute ?? "") !== (b?.lastRoute ?? "") ||
    (a?.disconnectStage ?? "") !== (b?.disconnectStage ?? "") ||
    (a?.disconnectReason ?? "") !== (b?.disconnectReason ?? "")
  ) {
    return false;
  }
  if (!includeTimestamps) return true;
  return (
    (a?.lastSeenAt ?? "") === (b?.lastSeenAt ?? "") &&
    (a?.lastSyncedAt ?? "") === (b?.lastSyncedAt ?? "")
  );
}

function sameNodeDisplay(
  aNode?: NodeDescriptor,
  bNode?: NodeDescriptor,
  aRoute?: string,
  bRoute?: string,
  aReconnecting = false,
  bReconnecting = false,
  aDiag?: NodeDiagnostics,
  bDiag?: NodeDiagnostics,
  aConnecting = false,
  bConnecting = false,
): boolean {
  if (
    aRoute !== bRoute ||
    aReconnecting !== bReconnecting ||
    aConnecting !== bConnecting ||
    !sameDiagnostics(aDiag, bDiag, !bNode?.online)
  ) {
    return false;
  }
  if (!aNode || !bNode) return aNode === bNode;
  return (
    sameNodeScope(aNode, bNode) &&
    aNode.name === bNode.name &&
    aNode.online === bNode.online &&
    aNode.draining === bNode.draining &&
    aNode.platform === bNode.platform
  );
}

export function sameHostList(
  a: readonly HostRuntime[],
  b: readonly HostRuntime[],
): boolean {
  return a.length === b.length && a.every((host, index) => host === b[index]);
}

export function createHostRuntime(options: {
  id: HostId;
  client?: QueryClient;
  node?: NodeDescriptor;
  spaceId?: string;
  route?: string;
  rttMs?: number;
  reconnecting?: boolean;
  connecting?: boolean;
  diagnostics?: NodeDiagnostics;
}): HostRuntime {
  const isRemote = options.id !== LOCAL_HOST_ID;
  const client = options.client ?? createQueryClient();
  let spaceId = options.spaceId ?? "";
  let currentNode = options.node;
  let currentRoute = options.route;
  let currentRttMs = options.rttMs;
  let currentReconnecting = Boolean(options.reconnecting);
  let currentConnecting = Boolean(options.connecting);
  let currentDiagnostics = options.diagnostics;
  let currentPeer: PeerNodeConfig | null =
    isRemote && currentNode
      ? { nodeId: currentNode.nodeId, node: currentNode, spaceId }
      : null;
  let currentCaps = computeHostCapabilities(currentNode);
  let metaVersion = 0;

  registerClientPeer(client, currentPeer);

  const eventListeners = new Set<(event: LeverEvent) => void>();
  const metaListeners = new Set<() => void>();

  const runtime: HostRuntime = {
    id: options.id,
    isRemote,
    get spaceId() {
      return spaceId;
    },
    client,
    draftPrefix: isRemote ? deviceDraftPrefix(options.id) : "",
    get peer() {
      return currentPeer;
    },
    get node() {
      return currentNode;
    },
    get route() {
      return currentRoute;
    },
    get rttMs() {
      return currentRttMs;
    },
    get reconnecting() {
      return currentReconnecting;
    },
    get connecting() {
      return currentConnecting;
    },
    get diagnostics() {
      return currentDiagnostics;
    },
    get capabilities() {
      return currentCaps;
    },
    api<T>(
      path: string,
      body?: unknown,
      method?: string,
      signal?: AbortSignal,
    ) {
      return clientApi<T>(client, path, body, method, signal);
    },
    apiUrl(path: string) {
      return peerApiUrl(currentPeer, path);
    },
    apiBaseUrl() {
      return peerApiBaseUrl(currentPeer);
    },
    realtimeConfig() {
      return peerRealtimeConfig(currentPeer);
    },
    observeEvents(listener) {
      eventListeners.add(listener);
      return () => {
        eventListeners.delete(listener);
      };
    },
    dispatchEvent(event) {
      for (const listener of eventListeners) {
        listener(event);
      }
    },
    subscribeMeta(listener) {
      metaListeners.add(listener);
      return () => {
        metaListeners.delete(listener);
      };
    },
    getMetaVersion() {
      return metaVersion;
    },
    updateDescriptor(
      nextNode,
      nextRoute,
      nextRttMs,
      nextSpaceId,
      nextReconnecting,
      nextDiagnostics,
      nextConnecting,
    ) {
      const resolvedSpace = nextSpaceId ?? spaceId;
      const resolvedReconnecting =
        nextReconnecting !== undefined ? nextReconnecting : currentReconnecting;
      const resolvedConnecting =
        nextConnecting !== undefined ? nextConnecting : currentConnecting;
      const resolvedDiagnostics =
        nextDiagnostics !== undefined ? nextDiagnostics : currentDiagnostics;
      // Update latency & sync timestamp telemetry silently while online so
      // 1ms jitter or periodic overview polls do not re-render every useHost().
      currentRttMs = nextRttMs;
      if (resolvedDiagnostics && currentDiagnostics && nextNode?.online) {
        currentDiagnostics = {
          ...currentDiagnostics,
          lastSeenAt: resolvedDiagnostics.lastSeenAt ?? currentDiagnostics.lastSeenAt,
          lastSyncedAt:
            resolvedDiagnostics.lastSyncedAt ?? currentDiagnostics.lastSyncedAt,
        };
      }
      const publicKeyChanged =
        Boolean(currentNode?.publicKey) &&
        Boolean(nextNode?.publicKey) &&
        currentNode!.publicKey !== nextNode!.publicKey;
      const scopeChanged =
        !sameNodeScope(currentNode, nextNode) || resolvedSpace !== spaceId;
      const onlineChanged =
        Boolean(currentNode?.online) !== Boolean(nextNode?.online);
      const changed =
        scopeChanged ||
        !sameNodeDisplay(
          currentNode,
          nextNode,
          currentRoute,
          nextRoute,
          currentReconnecting,
          resolvedReconnecting,
          currentDiagnostics,
          resolvedDiagnostics,
          currentConnecting,
          resolvedConnecting,
        );
      if (!changed) {
        return {
          publicKeyChanged: false,
          scopeChanged: false,
          onlineChanged: false,
        };
      }
      spaceId = resolvedSpace;
      currentNode = nextNode;
      currentRoute = nextRoute;
      currentReconnecting = resolvedReconnecting;
      currentConnecting = resolvedConnecting;
      currentDiagnostics = resolvedDiagnostics;
      currentPeer =
        isRemote && nextNode
          ? { nodeId: nextNode.nodeId, node: nextNode, spaceId }
          : null;
      currentCaps = computeHostCapabilities(nextNode);
      registerClientPeer(client, currentPeer);
      if (publicKeyChanged) {
        clearPeerCache(client);
        client.clear();
      } else if (scopeChanged) {
        clearPeerCache(client);
      }
      metaVersion += 1;
      for (const listener of metaListeners) {
        listener();
      }
      return { publicKeyChanged, scopeChanged, onlineChanged };
    },
  };

  return runtime;
}

export const defaultLocalHost = createHostRuntime({
  id: LOCAL_HOST_ID,
  client: localQueryClient,
});

// Preserve React Context identities across Vite HMR re-executions so rapid
// overlapping updates cannot split Providers and Consumers across module
// instances or remount the subtree under HostRegistryProvider / HostProvider.
type HostContextHotData = {
  HostContext?: Context<HostRuntime>;
  HostRegistryContext?: Context<HostRegistry>;
};
const hostContextHotData = import.meta.hot?.data as
  | HostContextHotData
  | undefined;

const HostContext =
  hostContextHotData?.HostContext ??
  createContext<HostRuntime>(defaultLocalHost);
if (hostContextHotData) {
  hostContextHotData.HostContext = HostContext;
}

export function HostProvider({
  host,
  children,
}: {
  host: HostRuntime;
  children: ReactNode;
}) {
  return (
    <HostContext value={host}>
      <QueryClientProvider client={host.client}>
        <DraftScope.Provider value={host.draftPrefix}>
          {children}
        </DraftScope.Provider>
      </QueryClientProvider>
    </HostContext>
  );
}

/**
 * Returns the enclosing HostRuntime and subscribes to host descriptor changes
 * (online/draining/name/permissions/route) so UI reacts cleanly without remounting.
 */
export function useHost(): HostRuntime {
  const host = useContext(HostContext);
  useSyncExternalStore(host.subscribeMeta, host.getMetaVersion);
  return host;
}

export function useHostApi() {
  return useHost().api;
}

export interface HostOverviewEntry {
  readonly host: HostRuntime;
  readonly data?: WorkbenchOverview;
  readonly isPending: boolean;
  readonly isSuccess: boolean;
  readonly error: Error | null;
  readonly online?: boolean;
  readonly reconnecting?: boolean;
  readonly connecting?: boolean;
  readonly refetch: () => Promise<unknown>;
}

export interface HostRegistry {
  readonly hosts: readonly HostRuntime[];
  readonly localHost: HostRuntime | null;
  readonly remoteHosts: readonly HostRuntime[];
  readonly defaultHost: HostRuntime;
  readonly nodeDirectory: readonly NodeOverview[];
  readonly nodeDirectoryLoaded: boolean;
  readonly getHost: (hostId: HostId) => HostRuntime | undefined;
  readonly overviews: ReadonlyMap<HostId, HostOverviewEntry>;
  readonly reconnectSSH?: (nodeId: string) => Promise<void>;
  readonly reconnectPeer?: (nodeId: string) => Promise<void>;
  readonly wakeSSH?: (nodeId: string) => Promise<void>;
}

const defaultOverviewMap: ReadonlyMap<HostId, HostOverviewEntry> = new Map();

const defaultHostRegistry: HostRegistry = {
  hosts: [defaultLocalHost],
  localHost: defaultLocalHost,
  remoteHosts: [],
  defaultHost: defaultLocalHost,
  nodeDirectory: [],
  nodeDirectoryLoaded: false,
  getHost: (id) => (id === LOCAL_HOST_ID ? defaultLocalHost : undefined),
  overviews: defaultOverviewMap,
};

const HostRegistryContext =
  hostContextHotData?.HostRegistryContext ??
  createContext<HostRegistry>(defaultHostRegistry);
if (hostContextHotData) {
  hostContextHotData.HostRegistryContext = HostRegistryContext;
}

export function useOptionalHostRegistry(): HostRegistry | null {
  return useContext(HostRegistryContext);
}

export function useHostRegistry(): HostRegistry {
  return useContext(HostRegistryContext);
}

/**
 * Reactive store for all host Overviews inside a HostRegistryProvider.
 * Each mounted HostConnectionBridge reports its React Query overview result here.
 */
export function createHostOverviewStore() {
  const listeners = new Set<() => void>();
  let entries = new Map<HostId, HostOverviewEntry>();

  function emit() {
    for (const listener of listeners) listener();
  }

  return {
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    getSnapshot(): ReadonlyMap<HostId, HostOverviewEntry> {
      return entries;
    },
    set(hostId: HostId, next: HostOverviewEntry) {
      const prev = entries.get(hostId);
      if (
        prev &&
        prev.host === next.host &&
        prev.data === next.data &&
        prev.isPending === next.isPending &&
        prev.isSuccess === next.isSuccess &&
        prev.error === next.error &&
        prev.online === next.online &&
        prev.reconnecting === next.reconnecting &&
        prev.connecting === next.connecting
      ) {
        return;
      }
      const copy = new Map(entries);
      copy.set(hostId, next);
      entries = copy;
      emit();
    },
    prune(activeIds: ReadonlySet<HostId>) {
      let changed = false;
      for (const id of entries.keys()) {
        if (!activeIds.has(id)) {
          changed = true;
          break;
        }
      }
      if (!changed) return;
      const copy = new Map<HostId, HostOverviewEntry>();
      for (const [id, entry] of entries) {
        if (activeIds.has(id)) copy.set(id, entry);
      }
      entries = copy;
      emit();
    },
  };
}

export type HostOverviewStore = ReturnType<typeof createHostOverviewStore>;

const HostConnectionObserver = memo(function HostConnectionObserver({
  host,
  store,
}: {
  host: HostRuntime;
  store: HostOverviewStore;
}) {
  useSyncExternalStore(host.subscribeMeta, host.getMetaVersion);
  const online = !host.isRemote || Boolean(host.node?.online);
  // Keep Centrifuge mounted across brief E2EE tunnel reconnecting flaps so
  // subscription (offset, epoch) recovery state survives without a full resync.
  const realtimeActive = online || host.reconnecting;
  const wasDisconnected = useRef(!realtimeActive);
  const wasOnline = useRef(online);

  useEffect(() => {
    if (online && !wasOnline.current) {
      flushDirtyClientNoteDrafts(host.client);
    }
    wasOnline.current = online;
  }, [host.client, online]);

  useEffect(() => {
    if (!realtimeActive) {
      wasDisconnected.current = true;
      return;
    }
    if (wasDisconnected.current) {
      wasDisconnected.current = false;
      void host.client.invalidateQueries();
    }
    return connectEvents(0, host.dispatchEvent, {
      client: host.client,
      peer: host.peer,
    });
  }, [
    host,
    realtimeActive,
    host.spaceId,
    host.node?.publicKey,
    host.node?.accessLevel,
  ]);

  const overview = useQuery({
    queryKey: ["overview"],
    queryFn: fetchLocalOverview,
    staleTime: Infinity,
    refetchOnMount: host.isRemote ? "always" : true,
    enabled: online,
    // Project shell-only metadata so TanStack Query's structural sharing
    // absorbs 60fps run-progress streaming updates without notifying HostRegistry.
    select: selectWorkbenchOverview,
  });

  const refetchRef = useRef(overview.refetch);
  refetchRef.current = overview.refetch;
  const stableRefetch = useMemo(() => () => refetchRef.current(), []);

  useLayoutEffect(() => {
    store.set(host.id, {
      host,
      data: overview.data,
      isPending: overview.isPending,
      isSuccess: overview.isSuccess,
      error: overview.error,
      online,
      reconnecting: host.reconnecting,
      connecting: host.connecting,
      refetch: stableRefetch,
    });
  }, [
    store,
    host,
    overview.data,
    overview.isPending,
    overview.isSuccess,
    overview.error,
    online,
    host.reconnecting,
    host.connecting,
    stableRefetch,
  ]);

  return null;
});

function HostConnectionBridge({
  host,
  store,
}: {
  host: HostRuntime;
  store: HostOverviewStore;
}) {
  return (
    <QueryClientProvider client={host.client}>
      <HostConnectionObserver host={host} store={store} />
    </QueryClientProvider>
  );
}

export function HostRegistryProvider({
  hosts,
  localHost,
  nodeDirectory,
  nodeDirectoryLoaded,
  reconnectSSH,
  reconnectPeer,
  wakeSSH,
  children,
}: {
  hosts: readonly HostRuntime[];
  localHost: HostRuntime | null;
  nodeDirectory: readonly NodeOverview[];
  nodeDirectoryLoaded: boolean;
  reconnectSSH?: (nodeId: string) => Promise<void>;
  reconnectPeer?: (nodeId: string) => Promise<void>;
  wakeSSH?: (nodeId: string) => Promise<void>;
  children: ReactNode;
}) {
  const storeRef = useRef<HostOverviewStore | null>(null);
  if (!storeRef.current) storeRef.current = createHostOverviewStore();
  const store = storeRef.current;

  const overviews = useSyncExternalStore(store.subscribe, store.getSnapshot);

  useEffect(() => {
    store.prune(new Set(hosts.map((h) => h.id)));
  }, [hosts, store]);

  const registry = useMemo<HostRegistry>(() => {
    const byId = new Map(hosts.map((h) => [h.id, h]));
    const remoteHosts = hosts.filter((h) => h.isRemote);
    const defaultHost = localHost ?? hosts[0] ?? defaultLocalHost;
    let resolvedOverviews = overviews;
    let patched: Map<HostId, HostOverviewEntry> | null = null;
    for (const host of hosts) {
      if (!overviews.has(host.id)) {
        const seeded = host.client.getQueryData<Overview>(["overview"]);
        if (seeded) {
          if (!patched) patched = new Map(overviews);
          patched.set(host.id, {
            host,
            data: selectWorkbenchOverview(seeded),
            isPending: false,
            isSuccess: true,
            error: null,
            online: host.capabilities.online,
            reconnecting: host.reconnecting,
            connecting: host.connecting,
            refetch: () =>
              host.client.invalidateQueries({ queryKey: ["overview"] }),
          });
        }
      }
    }
    if (patched) resolvedOverviews = patched;
    return {
      hosts,
      localHost,
      remoteHosts,
      defaultHost,
      nodeDirectory,
      nodeDirectoryLoaded,
      getHost: (id) => byId.get(id),
      overviews: resolvedOverviews,
      reconnectSSH,
      reconnectPeer: reconnectPeer ?? reconnectSSH,
      wakeSSH,
    };
  }, [
    hosts,
    localHost,
    nodeDirectory,
    nodeDirectoryLoaded,
    overviews,
    reconnectSSH,
    reconnectPeer,
    wakeSSH,
  ]);

  return (
    <HostRegistryContext value={registry}>
      {hosts.map((host) => (
        <HostConnectionBridge key={host.id} host={host} store={store} />
      ))}
      {children}
    </HostRegistryContext>
  );
}
