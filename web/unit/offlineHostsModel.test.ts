import test from "node:test";
import assert from "node:assert/strict";
import type { OfflineHostAttentionInfo } from "../src/features/inbox/attentionModel.ts";
import {
  formatOfflineDiagnosis,
  formatOfflineRouteLabel,
  isOfflineHostUrgent,
  muteOfflineHost,
  parseMutedOfflineHosts,
  partitionOfflineHosts,
  reconcileMutedOfflineHosts,
  unmuteOfflineHost,
} from "../src/features/inbox/offlineHostsModel.ts";

function makeHost(
  overrides: Partial<OfflineHostAttentionInfo> = {},
): OfflineHostAttentionInfo {
  return {
    hostId: "node-win",
    name: "WIN-H73AERKLPCJ",
    platform: "windows",
    accessMode: "cloud",
    disconnectStage: "host_offline",
    cachedPendingCount: 0,
    ...overrides,
  };
}

test("isOfflineHostUrgent only flags cached pending items or cloud auth expiry", () => {
  assert.equal(isOfflineHostUrgent(makeHost()), false);
  assert.equal(
    isOfflineHostUrgent(makeHost({ disconnectStage: "ssh_unreachable" })),
    false,
  );
  assert.equal(isOfflineHostUrgent(makeHost({ cachedPendingCount: 2 })), true);
  assert.equal(
    isOfflineHostUrgent(makeHost({ disconnectStage: "cloud_auth_expired" })),
    true,
  );
});

test("muting hides offline host until it reconnects, gains new cached items, or auth expires", () => {
  const host = makeHost();
  const muted = muteOfflineHost({}, host, 1000);

  const partitioned = partitionOfflineHosts([host], muted);
  assert.equal(partitioned.visible.length, 0);
  assert.equal(partitioned.hidden.length, 1);
  assert.equal(partitioned.hasUrgent, false);

  // Coming back online removes the host from offlineHosts and prunes mute record.
  const onlineReconcile = reconcileMutedOfflineHosts(muted, []);
  assert.equal(onlineReconcile.changed, true);
  assert.deepEqual(onlineReconcile.next, {});

  // Staying offline with new cached pending items automatically unmutes it.
  const withCached = makeHost({ cachedPendingCount: 1 });
  const cachedReconcile = reconcileMutedOfflineHosts(muted, [withCached]);
  assert.equal(cachedReconcile.changed, true);
  assert.deepEqual(cachedReconcile.next, {});
  const cachedPartition = partitionOfflineHosts([withCached], muted);
  assert.equal(cachedPartition.visible.length, 1);
  assert.equal(cachedPartition.hasUrgent, true);

  // Hitting cloud_auth_expired also unmutes automatically.
  const authExpired = makeHost({ disconnectStage: "cloud_auth_expired" });
  const authReconcile = reconcileMutedOfflineHosts(muted, [authExpired]);
  assert.equal(authReconcile.changed, true);
  assert.deepEqual(authReconcile.next, {});

  // Explicit unmute removes only the targeted host.
  const other = makeHost({ hostId: "node-linux", name: "dev-box" });
  const bothMuted = muteOfflineHost(muted, other, 2000);
  const afterUnmute = unmuteOfflineHost(bothMuted, host.hostId);
  assert.equal(host.hostId in afterUnmute, false);
  assert.equal(other.hostId in afterUnmute, true);
});

test("parseMutedOfflineHosts ignores malformed JSON and clamps invalid fields", () => {
  assert.deepEqual(parseMutedOfflineHosts(null), {});
  assert.deepEqual(parseMutedOfflineHosts("not-json"), {});
  assert.deepEqual(
    parseMutedOfflineHosts(
      JSON.stringify({
        a: { mutedAt: 123, cachedPendingCount: 2 },
        b: { mutedAt: 456, cachedPendingCount: -5 },
        c: { mutedAt: "bad" },
      }),
    ),
    {
      a: { mutedAt: 123, cachedPendingCount: 2 },
      b: { mutedAt: 456, cachedPendingCount: 0 },
    },
  );
});

test("formatOfflineRouteLabel and formatOfflineDiagnosis localize cleanly in en and zh", () => {
  assert.equal(
    formatOfflineRouteLabel({ accessMode: "cloud" }, false),
    "Cloud Relay",
  );
  assert.equal(
    formatOfflineRouteLabel({ accessMode: "cloud" }, true),
    "云端中继",
  );
  assert.equal(
    formatOfflineRouteLabel({ route: "ssh" }, false),
    "SSH Direct",
  );
  assert.equal(
    formatOfflineRouteLabel({ route: "lan", accessMode: "lan_only" }, true),
    "内网直连",
  );

  const enOffline = formatOfflineDiagnosis(makeHost(), false);
  assert.match(enOffline.headline, /powered off|asleep/i);

  const zhWake = formatOfflineDiagnosis(makeHost({ canWakeSsh: true }), true);
  assert.match(zhWake.headline, /SSH 唤醒/);

  const activeReconn = formatOfflineDiagnosis(makeHost(), false, true);
  assert.match(activeReconn.headline, /Reconnecting/i);
});
