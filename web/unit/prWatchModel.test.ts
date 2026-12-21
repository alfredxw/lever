import assert from "node:assert/strict";
import test from "node:test";
import {
  formatChangeRequestRef,
  formatForgeBadge,
  formatForgeSourceLabel,
  resolveForgeKind,
  resolveForgePlatformName,
} from "../src/features/diff/prWatchModel.ts";
import { selectUnifiedAttentionItems } from "../src/features/inbox/attentionModel.ts";

test("prWatchModel resolves kind, labels, and badges for built-in and plugin forges", () => {
  assert.equal(resolveForgeKind("github"), "github");
  assert.equal(resolveForgeKind("gitlab"), "gitlab");
  assert.equal(resolveForgeKind("inhouse.codebase/codebase"), "gitlab");
  assert.equal(resolveForgeKind("inhouse.codebase/codebase", "github"), "github");

  assert.equal(resolveForgePlatformName("github"), "GitHub");
  assert.equal(resolveForgePlatformName("gitlab"), "GitLab");
  assert.equal(
    resolveForgePlatformName("inhouse.codebase/codebase", "gitlab", "Codebase"),
    "Codebase",
  );
  assert.equal(
    resolveForgePlatformName("inhouse.codebase/codebase"),
    "Codebase",
  );

  assert.equal(formatChangeRequestRef(42, "github"), "PR #42");
  assert.equal(formatChangeRequestRef(42, "gitlab"), "MR !42");
  assert.equal(
    formatChangeRequestRef(42, "inhouse.codebase/codebase", "gitlab"),
    "MR !42",
  );
  assert.equal(
    formatChangeRequestRef(42, "custom.forge/gh", "github"),
    "PR #42",
  );

  assert.equal(
    formatForgeSourceLabel("inhouse.codebase/codebase", "gitlab", "Codebase"),
    "Codebase MR",
  );
  assert.equal(
    formatForgeBadge("inhouse.codebase/codebase", "gitlab", "Codebase", 108),
    "Codebase MR !108",
  );
  assert.equal(
    formatForgeBadge("custom.forge/gh", "github", "Internal GH", 7),
    "Internal GH PR #7",
  );
});

test("attentionModel surfaces plugin forge PRWatchAlert with custom platform label", () => {
  const result = selectUnifiedAttentionItems({
    hosts: [
      {
        hostId: "local",
        online: true,
        canControl: true,
        isRemote: false,
        overview: {
          cursor: 1,
          agents: [],
          projects: [],
          chats: [],
          conversations: [],
          runs: [],
          requests: [],
          delegationSettings: {
            mode: "off",
            autoAnswer: false,
            maxDepth: 1,
          },
          permissionSettings: { mode: "default" },
          questionSettings: { timeoutSeconds: 0 },
          autoRetrySettings: { enabled: false, maxAttempts: 0 },
          guardrailSettings: { loopDetection: false },
          keepAwakeSettings: { enabled: false },
          changeActionSettings: {},
          dataDir: "",
          homeDir: "",
          deviceId: "dev-1",
          deviceName: "Local",
          platform: "darwin",
        } as never,
        prAlerts: [
          {
            id: "pra-1",
            sessionId: "sess-1",
            chatId: "chat-1",
            agentId: "agent-1",
            provider: "inhouse.codebase/codebase",
            providerKind: "gitlab",
            providerName: "Codebase",
            host: "code.example.org",
            repo: "ee/sub/lever",
            prNumber: 108,
            headSha: "112233445566",
            kind: "ci_failure",
            dedupeKey: "ci:1",
            title: "MR !108 · CI failed: ci/test (1122334)",
            summary: "ci/test",
            status: "open",
            createdAt: "2026-12-21T10:00:00Z",
            updatedAt: "2026-12-21T10:01:00Z",
          },
        ],
      },
    ],
  });

  assert.equal(result.pending.length, 1);
  assert.equal(result.pending[0].kind, "pr_watch");
  assert.equal(result.pending[0].sourceLabel, "Codebase MR");
  assert.equal(result.pending[0].agentName, "Codebase MR");
});
