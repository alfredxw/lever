import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import {
  applyBaselineUpdate,
  auditStartupBundle,
  detectPerfProfile,
  evaluatePerfReport,
  formatPerfReportMarkdown,
  resolveTimingMode,
} from "../tests/perf/perf-gate.mjs";

const baseline = JSON.parse(
  readFileSync(new URL("../tests/perf/baseline.json", import.meta.url), "utf8"),
);

test("detectPerfProfile distinguishes local, CI, and explicit overrides", () => {
  assert.equal(detectPerfProfile({}, "darwin", "arm64"), "local-macos-arm64");
  assert.equal(
    detectPerfProfile({ GITHUB_ACTIONS: "true" }, "darwin", "arm64"),
    "ci-macos-arm64",
  );
  assert.equal(
    detectPerfProfile({ GITHUB_ACTIONS: "true" }, "linux", "x64"),
    "ci-linux-x64",
  );
  assert.equal(
    detectPerfProfile({ PERF_PROFILE: "custom-bench" }, "darwin", "arm64"),
    "custom-bench",
  );
});

test("resolveTimingMode defaults to ceilings on CI and strict locally", () => {
  assert.equal(resolveTimingMode({}), "strict");
  assert.equal(resolveTimingMode({ GITHUB_ACTIONS: "true" }), "ceilings");
  assert.equal(
    resolveTimingMode({ GITHUB_ACTIONS: "true" }, "strict"),
    "strict",
  );
  assert.equal(resolveTimingMode({}, "ceilings"), "ceilings");
  assert.throws(() => resolveTimingMode({}, "invalid"), /Invalid timing mode/);
});

test("auditStartupBundle sums unique startup JS/CSS assets from index.html", () => {
  const dir = mkdtempSync(join(tmpdir(), "lever-bundle-audit-"));
  try {
    mkdirSync(join(dir, "assets"), { recursive: true });
    writeFileSync(join(dir, "assets", "index-abc.js"), "a".repeat(1200));
    writeFileSync(join(dir, "assets", "vendor-xyz.js"), "b".repeat(800));
    writeFileSync(join(dir, "assets", "index-css.css"), "c".repeat(300));
    writeFileSync(
      join(dir, "index.html"),
      [
        '<script type="module" src="/assets/index-abc.js"></script>',
        '<link rel="modulepreload" href="/assets/vendor-xyz.js">',
        '<link rel="modulepreload" href="/assets/vendor-xyz.js">',
        '<link rel="stylesheet" href="/assets/index-css.css">',
      ].join("\n"),
    );

    const result = auditStartupBundle(dir);
    assert.equal(result.startupJsBytes, 2000);
    assert.equal(result.startupJsChunks, 2);
    assert.equal(result.startupCssBytes, 300);
    assert.equal(result.startupCssChunks, 1);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test("evaluatePerfReport passes calibrated baseline within jitter floor and flags real regressions", () => {
  const localMetrics = structuredClone(
    baseline.profiles["local-macos-arm64"].metrics,
  );
  const okBundle = {
    startupJsBytes: baseline.bundle.startupJsBytes,
    startupCssBytes: baseline.bundle.startupCssBytes,
    assets: ["/assets/index-main.js", "/assets/index-main.css"],
  };

  // Small sub-floor jitter (+5ms on warm revisit) must pass cleanly.
  const noisyMetrics = structuredClone(localMetrics);
  noisyMetrics.cold1x.warmSameAgentAvgMs += 5;
  const passEval = evaluatePerfReport({
    baseline,
    currentBundle: okBundle,
    currentMetrics: noisyMetrics,
    profile: "local-macos-arm64",
  });
  assert.equal(passEval.passed, true);
  assert.equal(passEval.failures.length, 0);
  assert.equal(passEval.warnings.length, 0);

  // Severe regressions across bundle, forbidden chunks, fetch invariant, and timing must fail.
  const regressedMetrics = structuredClone(localMetrics);
  regressedMetrics.cold1x.coldSameAgentAvgMs = 150;
  regressedMetrics.cold1x.warmSameAgentSessionFetches = 4;
  const badBundle = {
    startupJsBytes: Math.round(baseline.bundle.startupJsBytes * 1.15),
    startupCssBytes: baseline.bundle.startupCssBytes,
    assets: ["/assets/index-main.js", "/assets/katex-auto.js"],
  };
  const failEval = evaluatePerfReport({
    baseline,
    currentBundle: badBundle,
    currentMetrics: regressedMetrics,
    profile: "local-macos-arm64",
  });
  assert.equal(failEval.passed, false);
  const failedIds = new Set(failEval.failures.map((item) => item.id));
  assert.ok(failedIds.has("bundle.startupJsBytes"));
  assert.ok(failedIds.has("bundle.forbiddenStartupChunks"));
  assert.ok(failedIds.has("invariant.warmSameAgentSessionFetches"));
  assert.ok(failedIds.has("cold1x.coldSameAgentAvgMs"));
});

test("evaluatePerfReport enforces safety ceilings without false-failing uncalibrated CI runners", () => {
  const ciMetrics = structuredClone(
    baseline.profiles["local-macos-arm64"].metrics,
  );
  // Slower than local Mac (above local ref fail limit) but well within CI safety ceilings.
  ciMetrics.cold1x.coldSameAgentAvgMs = 135;
  ciMetrics.cold4x.coldSameAgentAvgMs = 380;

  const evalWarn = evaluatePerfReport({
    baseline,
    currentBundle: {
      startupJsBytes: baseline.bundle.startupJsBytes,
      startupCssBytes: baseline.bundle.startupCssBytes,
      assets: ["/assets/index-main.js"],
    },
    currentMetrics: ciMetrics,
    profile: "ci-linux-x64",
  });
  assert.equal(evalWarn.calibrated, false);
  assert.equal(evalWarn.passed, true);
  assert.ok(evalWarn.warnings.some((item) => item.id === "cold1x.coldSameAgentAvgMs"));

  const md = formatPerfReportMarkdown(evalWarn, {
    version: "0.3.1",
    recordedAt: "2026-12-09",
  });
  assert.match(md, /PASS \(WITH WARNINGS\)/);
  assert.match(md, /not yet calibrated/);

  // Catastrophic slowdown breaches ceiling even on uncalibrated CI runner.
  ciMetrics.cold1x.coldSameAgentAvgMs = 1500;
  const evalFail = evaluatePerfReport({
    baseline,
    currentBundle: {
      startupJsBytes: baseline.bundle.startupJsBytes,
      startupCssBytes: baseline.bundle.startupCssBytes,
      assets: ["/assets/index-main.js"],
    },
    currentMetrics: ciMetrics,
    profile: "ci-linux-x64",
  });
  assert.equal(evalFail.passed, false);
  assert.ok(evalFail.failures.some((item) => item.id === "cold1x.coldSameAgentAvgMs"));
});

test("evaluatePerfReport ceilings mode warns on shared-VM jitter while still blocking invariants and ceilings", () => {
  const ciProfile = baseline.profiles["ci-macos-arm64"];
  assert.ok(ciProfile, "ci-macos-arm64 profile should be calibrated");
  const okBundle = {
    startupJsBytes: baseline.bundle.startupJsBytes,
    startupCssBytes: baseline.bundle.startupCssBytes,
    assets: ["/assets/index-main.js", "/assets/index-main.css"],
  };

  // Noisy shared-VM spike (above calibrated budget, below safety ceiling) warns without failing.
  const noisy = structuredClone(ciProfile.metrics);
  noisy.cold1x.coldSameAgentAvgMs = 700;
  noisy.cold1x.coldSameAgentLongTasksMs = 9500;
  const warnEval = evaluatePerfReport({
    baseline,
    currentBundle: okBundle,
    currentMetrics: noisy,
    profile: "ci-macos-arm64",
    timingMode: "ceilings",
  });
  assert.equal(warnEval.passed, true);
  assert.equal(warnEval.timingMode, "ceilings");
  assert.ok(warnEval.warnings.some((item) => item.id === "cold1x.coldSameAgentAvgMs"));
  assert.ok(
    warnEval.warnings.some((item) => item.id === "cold1x.coldSameAgentLongTasksMs"),
  );

  // Catastrophic ceiling breach and fetch invariant violations still fail strictly.
  const broken = structuredClone(ciProfile.metrics);
  broken.cold1x.coldSameAgentAvgMs = 1500;
  broken.cold1x.warmSameAgentSessionFetches = 2;
  const failEval = evaluatePerfReport({
    baseline,
    currentBundle: okBundle,
    currentMetrics: broken,
    profile: "ci-macos-arm64",
    timingMode: "ceilings",
  });
  assert.equal(failEval.passed, false);
  const failedIds = new Set(failEval.failures.map((item) => item.id));
  assert.ok(failedIds.has("cold1x.coldSameAgentAvgMs"));
  assert.ok(failedIds.has("invariant.warmSameAgentSessionFetches"));

  // Bundle-only mode omits uncalibrated timing note and evaluates startup budgets cleanly.
  const bundleOnly = evaluatePerfReport({
    baseline,
    currentBundle: okBundle,
    currentMetrics: {},
    profile: "ci-linux-x64",
    timingMode: "ceilings",
  });
  assert.equal(bundleOnly.passed, true);
  const bundleMd = formatPerfReportMarkdown(bundleOnly, {
    version: "0.7.0",
    recordedAt: "2026-12-24",
  });
  assert.match(bundleMd, /bundle audit only/);
  assert.doesNotMatch(bundleMd, /not yet calibrated/);
});

test("applyBaselineUpdate preserves other profiles and records release history", () => {
  const next = applyBaselineUpdate({
    baseline,
    currentBundle: {
      startupJsBytes: 4000000,
      startupCssBytes: 410000,
    },
    currentMetrics: baseline.profiles["local-macos-arm64"].metrics,
    profile: "ci-linux-x64",
    version: "0.3.1",
    recordedAt: "2026-12-10",
  });
  assert.ok(next.profiles["local-macos-arm64"]);
  assert.ok(next.profiles["ci-linux-x64"]);
  assert.equal(next.bundle.startupJsBytes, 4000000);
  assert.ok(
    next.history.some(
      (entry: { version: string; profile: string }) =>
        entry.version === "0.3.1" && entry.profile === "ci-linux-x64",
    ),
  );
});

test("evaluatePerfReport honors per-profile budgets for calibrated CI runners", () => {
  const ciProfile = baseline.profiles["ci-macos-arm64"];
  assert.ok(ciProfile, "ci-macos-arm64 profile should be calibrated");
  const okBundle = {
    startupJsBytes: baseline.bundle.startupJsBytes,
    startupCssBytes: baseline.bundle.startupCssBytes,
    assets: ["/assets/index-main.js", "/assets/index-main.css"],
  };
  const jittered = structuredClone(ciProfile.metrics);
  jittered.cold1x.coldSameAgentAvgMs = Math.round(
    ciProfile.metrics.cold1x.coldSameAgentAvgMs * 1.4,
  );
  const passEval = evaluatePerfReport({
    baseline,
    currentBundle: okBundle,
    currentMetrics: jittered,
    profile: "ci-macos-arm64",
  });
  assert.equal(passEval.calibrated, true);
  assert.equal(passEval.passed, true);

  const severe = structuredClone(ciProfile.metrics);
  severe.cold1x.coldSameAgentAvgMs = Math.round(
    ciProfile.metrics.cold1x.coldSameAgentAvgMs * 3,
  );
  const failEval = evaluatePerfReport({
    baseline,
    currentBundle: okBundle,
    currentMetrics: severe,
    profile: "ci-macos-arm64",
  });
  assert.equal(failEval.passed, false);
  assert.ok(
    failEval.failures.some((item) => item.id === "cold1x.coldSameAgentAvgMs"),
  );
});
