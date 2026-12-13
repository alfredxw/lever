import assert from "node:assert/strict";
import test from "node:test";
import type { ChangeAction, Run } from "../src/api/types.gen.ts";
import {
  effectiveChangeActionMode,
  findLatestChangeRunId,
  formatChangeActionPrompt,
  isBackgroundTopicMode,
  resolveEffectiveChangeActions,
  resolveGlobalChangeActions,
  runHasVisibleChanges,
} from "../src/features/diff/changeActionsLogic.ts";

const defaults: ChangeAction[] = [
  { id: "builtin-commit", label: "Commit", prompt: "Commit changes", mode: "fill", enabled: true },
  { id: "builtin-push", label: "Push", prompt: "Push branch", mode: "fill", enabled: true },
];

test("resolveGlobalChangeActions falls back to defaults until customized", () => {
  assert.deepEqual(
    resolveGlobalChangeActions(undefined, defaults).map((a) => a.id),
    ["builtin-commit", "builtin-push"],
  );
  assert.deepEqual(
    resolveGlobalChangeActions({ customized: false, actions: [] }, defaults).map((a) => a.id),
    ["builtin-commit", "builtin-push"],
  );
  assert.deepEqual(
    resolveGlobalChangeActions({ customized: true, actions: [] }, defaults),
    [],
  );
  const custom = resolveGlobalChangeActions(
    {
      customized: true,
      actions: [{ id: "c1", label: "Ship", prompt: "Ship it", enabled: true }],
    },
    defaults,
  );
  assert.equal(custom[0]?.mode, "fill");
});

test("resolveEffectiveChangeActions prioritizes enabled scoped actions before global actions", () => {
  const scoped: ChangeAction[] = [
    { id: "ppe", label: "Deploy PPE", prompt: "Deploy to PPE", mode: "send", enabled: true },
    { id: "bg", label: "Run tests", prompt: "Run tests", mode: "topic", enabled: true },
    { id: "off", label: "Disabled", prompt: "Skip me", mode: "fill", enabled: false },
  ];
  const settings = {
    customized: true,
    actions: [
      { id: "g1", label: "Commit", prompt: "Commit", mode: "fill" as const, enabled: false },
      { id: "g2", label: "Push", prompt: "Push", mode: "silent_topic" as const, enabled: true },
    ],
  };
  const resolved = resolveEffectiveChangeActions(settings, scoped, defaults);
  assert.deepEqual(
    resolved.map((a) => ({ key: a.key, scope: a.scope, mode: a.mode })),
    [
      { key: "scoped:ppe", scope: "scoped", mode: "send" },
      { key: "scoped:bg", scope: "scoped", mode: "topic" },
      { key: "global:g2", scope: "global", mode: "silent_topic" },
    ],
  );
  assert.equal(effectiveChangeActionMode(undefined), "fill");
  assert.equal(effectiveChangeActionMode("topic"), "topic");
  assert.equal(effectiveChangeActionMode("silent_topic"), "silent_topic");
  assert.equal(isBackgroundTopicMode("fill"), false);
  assert.equal(isBackgroundTopicMode("send"), false);
  assert.equal(isBackgroundTopicMode("topic"), true);
  assert.equal(isBackgroundTopicMode("silent_topic"), true);
});

test("formatChangeActionPrompt stays verbatim for single root and handles tokens/multi-root", () => {
  assert.equal(
    formatChangeActionPrompt("  Commit all changes  ", {
      multiRoot: false,
      repoName: "lever",
    }),
    "Commit all changes",
  );
  assert.equal(
    formatChangeActionPrompt("Deploy {{repo}} on {{branch}} ({{path}})", {
      multiRoot: true,
      repoName: "lever",
      branch: "feat/actions",
      rootPath: "/code/lever",
    }),
    "Deploy lever on feat/actions (/code/lever)",
  );
  assert.equal(
    formatChangeActionPrompt("Commit all changes", {
      multiRoot: true,
      repoName: "lever",
    }),
    "[lever] Commit all changes",
  );
  assert.equal(
    formatChangeActionPrompt("Commit lever changes", {
      multiRoot: true,
      repoName: "lever",
    }),
    "Commit lever changes",
  );
  assert.equal(
    formatChangeActionPrompt("Commit all changes", {
      multiRoot: true,
      repos: [
        { name: "lever", path: "/code/lever" },
        { name: "lever-cloud", path: "/code/lever-cloud" },
      ],
    }),
    "[lever, lever-cloud] Commit all changes",
  );
  assert.equal(
    formatChangeActionPrompt("Check {{repo}} at {{path}}", {
      multiRoot: true,
      repos: [
        { name: "lever", path: "/code/lever" },
        { name: "lever-cloud", path: "/code/lever-cloud" },
      ],
    }),
    "Check lever, lever-cloud at /code/lever, /code/lever-cloud",
  );
});

test("findLatestChangeRunId skips running, empty, errored, and unreported native runs", () => {
  const makeRun = (
    id: string,
    overrides: Partial<Pick<Run, "finishedAt" | "status" | "turnDiff" | "changes">>,
  ) => ({
    id,
    status: "completed",
    finishedAt: "2026-12-05T00:00:00Z",
    ...overrides,
  });

  const file = { path: "a.ts", status: "M", additions: 2, deletions: 1 };
  const root = { id: "r1", path: "/repo" };

  const runs = [
    makeRun("r1", { changes: [{ root, files: [file] }] }),
    makeRun("r2", { changes: [{ root, files: [] }] }),
    makeRun("r3", { changes: [{ root, files: [file], error: "git failed" }] }),
    makeRun("r4", { status: "paused", finishedAt: "", changes: [{ root, files: [file] }] }),
    makeRun("r5", { turnDiff: { root, reported: false, files: [file] } }),
    makeRun("r6", { status: "running", finishedAt: "", changes: [{ root, files: [file] }] }),
  ];

  assert.equal(runHasVisibleChanges(runs[3]), true);
  assert.equal(runHasVisibleChanges(runs[4]), false);
  assert.equal(runHasVisibleChanges(runs[5]), false);
  assert.equal(findLatestChangeRunId(runs), "r4");
});
