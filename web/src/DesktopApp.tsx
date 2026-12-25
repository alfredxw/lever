import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import App from "./App";
import { migrateDeviceDrafts } from "@/features/chat/composerDraft";
import { clearClientNoteDrafts } from "@/features/tasks/useTaskNote";
import {
  hasDirectoryOverview,
  preparePeerOverview,
  shouldApplyDirectoryOverview,
} from "@/api/peerTransport";
import { clearPeerCache, localApi } from "@/api/client";
import {
  createHostRuntime,
  HostProvider,
  HostRegistryProvider,
  LOCAL_HOST_ID,
  sameHostList,
  useHostRegistry,
  type HostRuntime,
} from "@/api/hostContext";
import type { Overview } from "@/api/types.gen";
import type { NodeOverview } from "@/features/nodes/nodes";
import { useNodeDirectory } from "@/features/nodes/NodeDirectory";

const noNodes: NodeOverview[] = [];

// Migrate legacy per-device draft keys once local + peer overviews exist.
function DesktopDraftMigrator() {
  const registry = useHostRegistry();
  const localOverview = registry.overviews.get(LOCAL_HOST_ID)?.data;
  const migratedRef = useRef<Set<string>>(new Set());

  useLayoutEffect(() => {
    if (!localOverview) return;
    for (const entry of registry.nodeDirectory) {
      const nodeId = entry.node.nodeId;
      if (migratedRef.current.has(nodeId) || !entry.agents?.length) continue;
      migrateDeviceDrafts(nodeId, entry, [
        localOverview,
        ...registry.nodeDirectory.filter((other) => other !== entry),
      ]);
      migratedRef.current.add(nodeId);
    }
  }, [localOverview, registry.nodeDirectory]);

  return null;
}

export function DesktopApp() {
  const localClient = useQueryClient();
  const [localHost] = useState(() =>
    createHostRuntime({ id: LOCAL_HOST_ID, client: localClient }),
  );
  const peerHostsRef = useRef<Map<string, HostRuntime>>(new Map());
  const prevRemoteHostsRef = useRef<readonly HostRuntime[]>([]);
  const nodeDirectory = useNodeDirectory(true);
  const directoryEntries = nodeDirectory.data ?? noNodes;

  // Build stable HostRuntime instances for every known peer and synchronously
  // pre-seed newly discovered peers from /api/nodes snapshots so switching never blocks.
  const remoteHosts = useMemo<readonly HostRuntime[]>(() => {
    const list: HostRuntime[] = [];
    for (const entry of directoryEntries) {
      const nodeId = entry.node.nodeId;
      let host = peerHostsRef.current.get(nodeId);
      if (!host) {
        host = createHostRuntime({
          id: nodeId,
          node: entry.node,
          route: entry.route,
          rttMs: entry.rttMs,
          spaceId: "",
          diagnostics: {
            accessMode: entry.accessMode,
            cloudManaged: entry.cloudManaged,
            lastRoute: entry.lastRoute,
            disconnectStage: entry.disconnectStage,
            disconnectReason: entry.disconnectReason,
            lastSeenAt: entry.lastSeenAt,
            lastSyncedAt: entry.lastSyncedAt,
            sshHost: entry.sshHost,
            canWakeSsh: entry.canWakeSsh,
          },
        });
        peerHostsRef.current.set(nodeId, host);
        if (hasDirectoryOverview(entry)) {
          host.client.setQueryData(
            ["overview"],
            preparePeerOverview(entry, entry.node, host.client),
          );
        }
      }
      list.push(host);
    }
    if (sameHostList(prevRemoteHostsRef.current, list)) {
      return prevRemoteHostsRef.current;
    }
    prevRemoteHostsRef.current = list;
    return list;
  }, [directoryEntries]);

  // Propagate descriptor & fresher overview snapshots outside render so
  // useSyncExternalStore listeners never fire synchronously during render.
  useLayoutEffect(() => {
    for (const entry of directoryEntries) {
      const host = peerHostsRef.current.get(entry.node.nodeId);
      if (!host) continue;
      const isTransientReconnect =
        !entry.node.online &&
        Boolean(entry.lastRoute || host.capabilities.online) &&
        entry.disconnectStage !== "revoked" &&
        entry.disconnectStage !== "denied" &&
        entry.disconnectStage !== "host_offline" &&
        entry.disconnectStage !== "cloud_auth_expired";
      host.updateDescriptor(
        entry.node,
        entry.route,
        entry.rttMs,
        "",
        isTransientReconnect,
        {
          accessMode: entry.accessMode,
          cloudManaged: entry.cloudManaged,
          lastRoute: entry.lastRoute,
          disconnectStage: entry.disconnectStage,
          disconnectReason: entry.disconnectReason,
          lastSeenAt: entry.lastSeenAt,
          lastSyncedAt: entry.lastSyncedAt,
          sshHost: entry.sshHost,
          canWakeSsh: entry.canWakeSsh,
        },
      );
      if (hasDirectoryOverview(entry)) {
        const cache = host.client;
        const overviewQuery = cache
          .getQueryCache()
          .find({ queryKey: ["overview"] });
        const previous = overviewQuery?.state.data as Overview | undefined;
        if (
          shouldApplyDirectoryOverview(previous, entry, overviewQuery?.state)
        ) {
          const wasInvalidated = overviewQuery?.state.isInvalidated ?? false;
          cache.setQueryData(
            ["overview"],
            preparePeerOverview(entry, entry.node, cache),
          );
          if (wasInvalidated && overviewQuery) {
            overviewQuery.setState({ isInvalidated: true });
          }
        }
      }
    }
  }, [directoryEntries]);

  useEffect(() => {
    if (!nodeDirectory.isSuccess) return;
    const activeIds = new Set(directoryEntries.map((entry) => entry.node.nodeId));
    for (const [nodeId, host] of peerHostsRef.current) {
      if (activeIds.has(nodeId)) continue;
      clearClientNoteDrafts(host.client);
      clearPeerCache(host.client);
      host.client.clear();
      peerHostsRef.current.delete(nodeId);
    }
  }, [nodeDirectory.isSuccess, directoryEntries]);

  useEffect(
    () => () => {
      for (const host of peerHostsRef.current.values()) {
        clearClientNoteDrafts(host.client);
        clearPeerCache(host.client);
        host.client.clear();
      }
      peerHostsRef.current.clear();
    },
    [],
  );

  const hosts = useMemo<readonly HostRuntime[]>(
    () => [localHost, ...remoteHosts],
    [localHost, remoteHosts],
  );

  const handleReconnectPeer = useCallback(
    async (nodeId: string) => {
      try {
        const peerHost = peerHostsRef.current.get(nodeId);
        const isSsh =
          peerHost?.route === "ssh" ||
          peerHost?.diagnostics?.accessMode === "ssh";
        await localApi("/remote", { action: "peer_reconnect", id: nodeId });
        await Promise.all([
          localClient.invalidateQueries({ queryKey: ["remote", "nodes"] }),
          localClient.invalidateQueries({ queryKey: ["remote", "ssh"] }),
          localClient.invalidateQueries({ queryKey: ["remote", "cloud-status"] }),
          peerHost?.client.invalidateQueries({ queryKey: ["overview"] }),
        ]);
        toast.success(
          isSsh
            ? "已重新发起 SSH 连接，正在检测状态"
            : "已重新发起远程连接，正在检测状态",
        );
      } catch (e) {
        toast.error(e instanceof Error ? e.message : String(e));
      }
    },
    [localClient],
  );

  const handleWakeSSH = useCallback(
    async (nodeId: string) => {
      try {
        const peerHost = peerHostsRef.current.get(nodeId);
        await localApi("/remote", { action: "ssh_wake", id: nodeId });
        await Promise.all([
          localClient.invalidateQueries({ queryKey: ["remote", "nodes"] }),
          localClient.invalidateQueries({ queryKey: ["remote", "ssh"] }),
          localClient.invalidateQueries({ queryKey: ["remote", "cloud-status"] }),
          peerHost?.client.invalidateQueries({ queryKey: ["overview"] }),
        ]);
        toast.success("已通过 SSH 唤醒远端节点，正在恢复连接");
      } catch (e) {
        toast.error(e instanceof Error ? e.message : String(e));
      }
    },
    [localClient],
  );

  return (
    <HostRegistryProvider
      hosts={hosts}
      localHost={localHost}
      nodeDirectory={directoryEntries}
      nodeDirectoryLoaded={nodeDirectory.isSuccess}
      reconnectSSH={handleReconnectPeer}
      reconnectPeer={handleReconnectPeer}
      wakeSSH={handleWakeSSH}
    >
      <DesktopDraftMigrator />
      <HostProvider host={localHost}>
        <App />
      </HostProvider>
    </HostRegistryProvider>
  );
}
