export interface AutoSelectRow {
  readonly key: string;
  readonly archived: boolean;
}

export interface HostLoadSnapshot {
  readonly id: string;
  readonly online: boolean;
  readonly reconnecting: boolean;
  readonly connecting?: boolean;
  readonly hasOverview: boolean;
  readonly overviewError: boolean;
}

/**
 * Returns true when a host is expected to deliver an overview snapshot soon
 * (online, reconnecting, or completing an initial E2EE handshake) and has
 * neither loaded data nor settled with an error yet.
 */
export function isHostOverviewPending(host: HostLoadSnapshot): boolean {
  return (
    (host.online || host.reconnecting || Boolean(host.connecting)) &&
    !host.hasOverview &&
    !host.overviewError
  );
}

/**
 * Returns true when the currently persisted/selected agent address cannot be
 * judged missing yet because its owning host is still being discovered or
 * loading its overview.
 */
export function isSelectedAgentStillResolving(params: {
  selectedAddr: { hostId: string; agentId: string } | null;
  hosts: readonly HostLoadSnapshot[];
  nodeDirectoryLoaded: boolean;
  localHostId: string;
}): boolean {
  const { selectedAddr, hosts, nodeDirectoryLoaded, localHostId } = params;
  if (!selectedAddr) return false;
  const host = hosts.find((item) => item.id === selectedAddr.hostId);
  if (!host) {
    return selectedAddr.hostId !== localHostId && !nodeDirectoryLoaded;
  }
  return isHostOverviewPending(host);
}

/**
 * Computes whether the workbench should auto-select an Agent when no Agent is
 * currently resolved. Never overrides a persisted selection while its owning
 * host is still loading, and on Desktop only treats the workspace as a
 * single-Agent workspace once all active hosts and the peer directory have
 * settled.
 */
export function resolveAutoSelectedAgent(params: {
  hasResolvedAgent: boolean;
  sharedWorkspace: boolean;
  standaloneInbox: boolean;
  isHub: boolean;
  selectedAddr: { hostId: string; agentId: string } | null;
  hosts: readonly HostLoadSnapshot[];
  nodeDirectoryLoaded: boolean;
  localHostId: string;
  rows: readonly AutoSelectRow[];
}): string | undefined {
  const {
    hasResolvedAgent,
    sharedWorkspace,
    standaloneInbox,
    isHub,
    selectedAddr,
    hosts,
    nodeDirectoryLoaded,
    localHostId,
    rows,
  } = params;
  if (
    hasResolvedAgent ||
    sharedWorkspace ||
    standaloneInbox ||
    rows.length === 0
  ) {
    return undefined;
  }
  if (
    isSelectedAgentStillResolving({
      selectedAddr,
      hosts,
      nodeDirectoryLoaded,
      localHostId,
    })
  ) {
    return undefined;
  }
  if (isHub) {
    return (rows.find((row) => !row.archived) ?? rows[0])?.key;
  }
  const anyHostPending =
    !nodeDirectoryLoaded || hosts.some((host) => isHostOverviewPending(host));
  if (anyHostPending) {
    return undefined;
  }
  if (rows.length === 1 && !rows[0].archived) {
    return rows[0].key;
  }
  return undefined;
}
