import assert from "node:assert/strict";
import test from "node:test";
import {
  isHostOverviewPending,
  isSelectedAgentStillResolving,
  resolveAutoSelectedAgent,
  type HostLoadSnapshot,
} from "../src/features/agents/agentSelection.ts";

const LOCAL = "local";

function host(
  id: string,
  overrides: Partial<HostLoadSnapshot> = {},
): HostLoadSnapshot {
  return {
    id,
    online: true,
    reconnecting: false,
    connecting: false,
    hasOverview: false,
    overviewError: false,
    ...overrides,
  };
}

test("Desktop reload: remote peer seeded from /api/nodes before local /api/overview does not hijack saved local agent", () => {
  const hosts = [
    host(LOCAL, { online: true, hasOverview: false }),
    host("win-node", { online: true, hasOverview: true }),
  ];
  const selectedAddr = { hostId: LOCAL, agentId: "mac-lever" };

  assert.equal(
    isSelectedAgentStillResolving({
      selectedAddr,
      hosts,
      nodeDirectoryLoaded: true,
      localHostId: LOCAL,
    }),
    true,
  );

  assert.equal(
    resolveAutoSelectedAgent({
      hasResolvedAgent: false,
      sharedWorkspace: false,
      standaloneInbox: false,
      isHub: false,
      selectedAddr,
      hosts,
      nodeDirectoryLoaded: true,
      localHostId: LOCAL,
      rows: [{ key: "node/win-node/leverwin", archived: false }],
    }),
    undefined,
  );
});

test("Desktop reload: local /api/overview arriving before /api/nodes does not hijack saved remote agent", () => {
  const hosts = [host(LOCAL, { online: true, hasOverview: true })];
  const selectedAddr = { hostId: "win-node", agentId: "leverwin" };

  assert.equal(
    isSelectedAgentStillResolving({
      selectedAddr,
      hosts,
      nodeDirectoryLoaded: false,
      localHostId: LOCAL,
    }),
    true,
  );

  assert.equal(
    resolveAutoSelectedAgent({
      hasResolvedAgent: false,
      sharedWorkspace: false,
      standaloneInbox: false,
      isHub: false,
      selectedAddr,
      hosts,
      nodeDirectoryLoaded: false,
      localHostId: LOCAL,
      rows: [{ key: "mac-only", archived: false }],
    }),
    undefined,
  );
});

test("Desktop empty selection waits for all online hosts and nodeDirectory before single-agent auto-select", () => {
  // Remote peer arrived first with 1 agent, local overview still loading.
  assert.equal(
    resolveAutoSelectedAgent({
      hasResolvedAgent: false,
      sharedWorkspace: false,
      standaloneInbox: false,
      isHub: false,
      selectedAddr: null,
      hosts: [
        host(LOCAL, { online: true, hasOverview: false }),
        host("win-node", { online: true, hasOverview: true }),
      ],
      nodeDirectoryLoaded: true,
      localHostId: LOCAL,
      rows: [{ key: "node/win-node/leverwin", archived: false }],
    }),
    undefined,
  );

  // Local loaded 1 agent, but nodeDirectory is still loading.
  assert.equal(
    resolveAutoSelectedAgent({
      hasResolvedAgent: false,
      sharedWorkspace: false,
      standaloneInbox: false,
      isHub: false,
      selectedAddr: null,
      hosts: [host(LOCAL, { online: true, hasOverview: true })],
      nodeDirectoryLoaded: false,
      localHostId: LOCAL,
      rows: [{ key: "mac-only", archived: false }],
    }),
    undefined,
  );

  // Once both local overview and nodeDirectory settle with 1 unarchived agent, auto-select succeeds.
  assert.equal(
    resolveAutoSelectedAgent({
      hasResolvedAgent: false,
      sharedWorkspace: false,
      standaloneInbox: false,
      isHub: false,
      selectedAddr: null,
      hosts: [
        host(LOCAL, { online: true, hasOverview: true }),
        host("offline-win", {
          online: false,
          reconnecting: false,
          connecting: false,
          hasOverview: false,
        }),
      ],
      nodeDirectoryLoaded: true,
      localHostId: LOCAL,
      rows: [{ key: "mac-only", archived: false }],
    }),
    "mac-only",
  );
});

test("Desktop auto-select ignores archived single agent and multi-agent settled workspaces", () => {
  const settledHosts = [host(LOCAL, { online: true, hasOverview: true })];

  assert.equal(
    resolveAutoSelectedAgent({
      hasResolvedAgent: false,
      sharedWorkspace: false,
      standaloneInbox: false,
      isHub: false,
      selectedAddr: null,
      hosts: settledHosts,
      nodeDirectoryLoaded: true,
      localHostId: LOCAL,
      rows: [{ key: "archived-only", archived: true }],
    }),
    undefined,
  );

  assert.equal(
    resolveAutoSelectedAgent({
      hasResolvedAgent: false,
      sharedWorkspace: false,
      standaloneInbox: false,
      isHub: false,
      selectedAddr: { hostId: LOCAL, agentId: "deleted-agent" },
      hosts: settledHosts,
      nodeDirectoryLoaded: true,
      localHostId: LOCAL,
      rows: [
        { key: "agent-a", archived: false },
        { key: "agent-b", archived: false },
      ],
    }),
    undefined,
  );
});

test("Hub reload: waits for saved host while handshaking or fetching overview, then falls back if offline or removed", () => {
  // Saved host B is still completing initial E2EE handshake while host A is ready.
  const connectingHosts = [
    host("host-a", { online: true, hasOverview: true }),
    host("host-b", { online: false, connecting: true, hasOverview: false }),
  ];
  assert.equal(
    isSelectedAgentStillResolving({
      selectedAddr: { hostId: "host-b", agentId: "agent-b" },
      hosts: connectingHosts,
      nodeDirectoryLoaded: true,
      localHostId: LOCAL,
    }),
    true,
  );
  assert.equal(
    resolveAutoSelectedAgent({
      hasResolvedAgent: false,
      sharedWorkspace: false,
      standaloneInbox: false,
      isHub: true,
      selectedAddr: { hostId: "host-b", agentId: "agent-b" },
      hosts: connectingHosts,
      nodeDirectoryLoaded: true,
      localHostId: LOCAL,
      rows: [{ key: "node/host-a/agent-a", archived: false }],
    }),
    undefined,
  );

  // Saved host B finished handshake and is online, waiting on /api/overview.
  const overviewPendingHosts = [
    host("host-a", { online: true, hasOverview: true }),
    host("host-b", { online: true, connecting: false, hasOverview: false }),
  ];
  assert.equal(
    resolveAutoSelectedAgent({
      hasResolvedAgent: false,
      sharedWorkspace: false,
      standaloneInbox: false,
      isHub: true,
      selectedAddr: { hostId: "host-b", agentId: "agent-b" },
      hosts: overviewPendingHosts,
      nodeDirectoryLoaded: true,
      localHostId: LOCAL,
      rows: [{ key: "node/host-a/agent-a", archived: false }],
    }),
    undefined,
  );

  // Saved host B is confirmed offline (not connecting/reconnecting): Hub falls back cleanly.
  const offlineHosts = [
    host("host-a", { online: true, hasOverview: true }),
    host("host-b", {
      online: false,
      reconnecting: false,
      connecting: false,
      hasOverview: false,
    }),
  ];
  assert.equal(
    resolveAutoSelectedAgent({
      hasResolvedAgent: false,
      sharedWorkspace: false,
      standaloneInbox: false,
      isHub: true,
      selectedAddr: { hostId: "host-b", agentId: "agent-b" },
      hosts: offlineHosts,
      nodeDirectoryLoaded: true,
      localHostId: LOCAL,
      rows: [
        { key: "node/host-a/archived-a", archived: true },
        { key: "node/host-a/active-a", archived: false },
      ],
    }),
    "node/host-a/active-a",
  );

  // No saved selection on Hub: immediately selects the first active agent without waiting for slower hosts.
  assert.equal(
    resolveAutoSelectedAgent({
      hasResolvedAgent: false,
      sharedWorkspace: false,
      standaloneInbox: false,
      isHub: true,
      selectedAddr: null,
      hosts: connectingHosts,
      nodeDirectoryLoaded: true,
      localHostId: LOCAL,
      rows: [{ key: "node/host-a/agent-a", archived: false }],
    }),
    "node/host-a/agent-a",
  );
});

test("overview errors settle pending state and resolved/shared/inbox states never auto-select", () => {
  assert.equal(
    isHostOverviewPending(
      host(LOCAL, { online: true, hasOverview: false, overviewError: true }),
    ),
    false,
  );

  assert.equal(
    resolveAutoSelectedAgent({
      hasResolvedAgent: true,
      sharedWorkspace: false,
      standaloneInbox: false,
      isHub: true,
      selectedAddr: { hostId: "host-a", agentId: "agent-a" },
      hosts: [host("host-a", { online: true, hasOverview: true })],
      nodeDirectoryLoaded: true,
      localHostId: LOCAL,
      rows: [{ key: "node/host-a/agent-a", archived: false }],
    }),
    undefined,
  );

  assert.equal(
    resolveAutoSelectedAgent({
      hasResolvedAgent: false,
      sharedWorkspace: true,
      standaloneInbox: false,
      isHub: true,
      selectedAddr: null,
      hosts: [host("host-a", { online: true, hasOverview: true })],
      nodeDirectoryLoaded: true,
      localHostId: LOCAL,
      rows: [{ key: "node/host-a/agent-a", archived: false }],
    }),
    undefined,
  );

  assert.equal(
    resolveAutoSelectedAgent({
      hasResolvedAgent: false,
      sharedWorkspace: false,
      standaloneInbox: true,
      isHub: true,
      selectedAddr: null,
      hosts: [host("host-a", { online: true, hasOverview: true })],
      nodeDirectoryLoaded: true,
      localHostId: LOCAL,
      rows: [{ key: "node/host-a/agent-a", archived: false }],
    }),
    undefined,
  );
});
