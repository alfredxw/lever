#!/usr/bin/env node
/**
 * Release & local performance baseline runner and regression gate.
 *
 * Runs:
 *   1. Startup bundle audit (web/dist JS/CSS byte budgets & forbidden eager chunks)
 *   2. Cold/warm session switch + scroll + typing benchmark (1x & 4x CPU, Chromium)
 *   3. 8-stream concurrent live workload benchmark (1x CPU, Chromium)
 *
 * Usage (from web/ directory):
 *   pnpm perf:check                  # Run full suite and gate against baseline.json
 *   pnpm perf:check -- --quick       # Skip 4x CPU pass for faster local iteration
 *   pnpm perf:update                 # Re-run and update baseline.json for current profile
 *   pnpm perf:update -- --from test-results-perf/latest.json --profile ci-macos-arm64
 */
import { execFileSync } from "node:child_process";
import {
  appendFileSync,
  existsSync,
  mkdirSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import {
  applyBaselineUpdate,
  auditStartupBundle,
  detectPerfProfile,
  evaluatePerfReport,
  extractAllMetrics,
  formatPerfReportMarkdown,
  resolveTimingMode,
} from "./perf-gate.mjs";

const perfDir = dirname(fileURLToPath(import.meta.url));
const webDir = resolve(perfDir, "../..");
const repoDir = resolve(webDir, "..");
const baselinePath = join(perfDir, "baseline.json");
const outDir = join(webDir, "test-results-perf");
const distDir = join(webDir, "dist");
const VALID_SUITES = new Set(["cold1x", "cold4x", "streaming1x"]);

function parseArgs(argv) {
  const opts = {
    build: false,
    bundleOnly: false,
    quick: false,
    skipCold: false,
    skipStreaming: false,
    only: null,
    merge: [],
    updateBaseline: false,
    reportOnly: false,
    from: null,
    profile: null,
    timingMode: null,
    retries: process.env.GITHUB_ACTIONS === "true" ? 1 : 0,
    port: process.env.LEVER_TEST_PORT || "4797",
  };
  for (let i = 0; i < argv.length; i += 1) {
    const arg = argv[i];
    if (arg === "--") continue;
    if (arg === "--build") opts.build = true;
    else if (arg === "--bundle-only") {
      opts.bundleOnly = true;
      opts.skipCold = true;
      opts.skipStreaming = true;
    } else if (arg === "--quick") opts.quick = true;
    else if (arg === "--skip-cold") opts.skipCold = true;
    else if (arg === "--skip-streaming") opts.skipStreaming = true;
    else if (arg === "--only" && argv[i + 1]) {
      const suite = argv[++i];
      if (!VALID_SUITES.has(suite)) {
        throw new Error(
          `Invalid --only suite "${suite}" (expected cold1x, cold4x, or streaming1x).`,
        );
      }
      opts.only = suite;
    } else if (arg === "--merge" && argv[i + 1]) {
      for (const file of argv[++i].split(",").map((s) => s.trim()).filter(Boolean)) {
        opts.merge.push(file);
      }
    } else if (arg === "--update-baseline") opts.updateBaseline = true;
    else if (arg === "--report-only") opts.reportOnly = true;
    else if (arg === "--from" && argv[i + 1]) opts.from = argv[++i];
    else if (arg === "--profile" && argv[i + 1]) opts.profile = argv[++i];
    else if (arg === "--timing-mode" && argv[i + 1]) {
      opts.timingMode = argv[++i];
    } else if (arg === "--retries" && argv[i + 1]) {
      const parsed = Number(argv[++i]);
      if (!Number.isInteger(parsed) || parsed < 0) {
        throw new Error(`Invalid --retries value: ${argv[i]}`);
      }
      opts.retries = parsed;
    } else if (arg === "--port" && argv[i + 1]) opts.port = argv[++i];
    else if (arg === "-h" || arg === "--help") {
      console.log(
        [
          "Usage: node tests/perf/check-perf.mjs [options]",
          "  --build                     Rebuild web/dist before running",
          "  --bundle-only               Audit startup bundle budgets only (no browser)",
          "  --quick                     Skip 4x CPU pass (faster local check)",
          "  --skip-cold                 Skip cold-switch-perf.spec.ts",
          "  --skip-streaming            Skip streaming-perf.spec.ts",
          "  --only <suite>              Run one suite only (cold1x, cold4x, streaming1x)",
          "  --merge <file1,file2,...>   Merge suite JSON files and evaluate perf gate",
          "  --update-baseline           Record current run into baseline.json",
          "  --from <file>               Evaluate/update from an existing latest.json",
          "  --profile <name>            Override detected runner profile name",
          "  --timing-mode <mode>        Timing gate: strict (local default) or ceilings (CI default)",
          "  --retries <n>               Playwright retries per spec (default 1 in CI, 0 locally)",
          "  --report-only               Print report without failing exit code",
          "  --port <port>               Fixture server port (default 4797)",
        ].join("\n"),
      );
      process.exit(0);
    } else {
      throw new Error(`Unknown argument: ${arg}`);
    }
  }
  return opts;
}

function ensureFixtureBinaries() {
  const env = {};
  const ext = process.platform === "win32" ? ".exe" : "";
  const binDir = join(outDir, "bin");
  if (process.env.LEVER_TEST_BIN && existsSync(process.env.LEVER_TEST_BIN)) {
    env.LEVER_TEST_BIN = resolve(process.env.LEVER_TEST_BIN);
  } else {
    mkdirSync(binDir, { recursive: true });
    const leverPath = join(binDir, `lever${ext}`);
    console.log("[perf] Pre-building lever binary once for all perf suites...");
    execFileSync("go", ["build", "-o", leverPath, "./cmd/lever"], {
      cwd: repoDir,
      stdio: "inherit",
    });
    env.LEVER_TEST_BIN = leverPath;
  }
  if (
    process.env.LEVER_TEST_FAKERUNTIME_BIN &&
    existsSync(process.env.LEVER_TEST_FAKERUNTIME_BIN)
  ) {
    env.LEVER_TEST_FAKERUNTIME_BIN = resolve(
      process.env.LEVER_TEST_FAKERUNTIME_BIN,
    );
  } else {
    mkdirSync(binDir, { recursive: true });
    const fakePath = join(binDir, `fakeruntime${ext}`);
    console.log("[perf] Pre-building fakeruntime binary once for all perf suites...");
    execFileSync(
      "go",
      ["build", "-o", fakePath, "./internal/testutil/fakeruntime"],
      {
        cwd: repoDir,
        stdio: "inherit",
      },
    );
    env.LEVER_TEST_FAKERUNTIME_BIN = fakePath;
  }
  return env;
}

function cleanFixtureEnv(extra = {}) {
  const env = { ...process.env };
  // Prevent ambient Lever session credentials from leaking into the fixture server.
  for (const key of Object.keys(env)) {
    if (key.startsWith("LEVER_") && !key.startsWith("LEVER_TEST_")) {
      delete env[key];
    }
  }
  return { ...env, ...extra };
}

function runPnpm(args, extraEnv = {}) {
  const cmd = process.platform === "win32" ? "pnpm.cmd" : "pnpm";
  execFileSync(cmd, args, {
    cwd: webDir,
    stdio: "inherit",
    shell: process.platform === "win32",
    env: cleanFixtureEnv(extraEnv),
  });
}

function runPlaywrightSpec({ spec, outFile, port, retries = 0, extraEnv = {} }) {
  const contextPath = join(outDir, "perf-context.json");
  rmSync(contextPath, { force: true });
  rmSync(outFile, { force: true });
  runPnpm(
    [
      "exec",
      "playwright",
      "test",
      "-c",
      "playwright.perf.config.ts",
      "--project=chromium",
      ...(retries > 0 ? [`--retries=${retries}`] : []),
      spec,
    ],
    {
      LEVER_TEST_PORT: String(port),
      LEVER_TEST_CONTEXT: contextPath,
      PERF_OUT: outFile,
      ...extraEnv,
    },
  );
  if (!existsSync(outFile)) {
    throw new Error(`Expected perf output file was not produced: ${outFile}`);
  }
  return JSON.parse(readFileSync(outFile, "utf8"));
}

function main() {
  const opts = parseArgs(process.argv.slice(2));
  const pkg = JSON.parse(readFileSync(join(webDir, "package.json"), "utf8"));
  const baseline = JSON.parse(readFileSync(baselinePath, "utf8"));
  const profile = opts.profile || detectPerfProfile();
  const timingMode = resolveTimingMode(process.env, opts.timingMode);
  const recordedAt = new Date().toISOString().slice(0, 10);

  mkdirSync(outDir, { recursive: true });

  let currentBundle;
  let currentMetrics;
  let raw = {};

  if (opts.merge.length > 0) {
    console.log("[perf] Auditing startup bundle...");
    currentBundle = auditStartupBundle(distDir);
    for (const file of opts.merge) {
      const loaded = JSON.parse(readFileSync(resolve(webDir, file), "utf8"));
      Object.assign(raw, loaded.raw ?? loaded);
    }
    currentMetrics = extractAllMetrics(raw);
  } else if (opts.from) {
    const sourcePath = resolve(webDir, opts.from);
    const loaded = JSON.parse(readFileSync(sourcePath, "utf8"));
    currentBundle = loaded.bundle ?? null;
    currentMetrics = loaded.metrics ?? extractAllMetrics(loaded.raw ?? {});
    raw = loaded.raw ?? {};
  } else {
    if (opts.build || !existsSync(join(distDir, "index.html"))) {
      console.log("[perf] Building web assets...");
      runPnpm(["build"]);
    }

    const runCold1x = opts.only ? opts.only === "cold1x" : !opts.skipCold;
    const runCold4x = opts.only
      ? opts.only === "cold4x"
      : !opts.skipCold && !opts.quick;
    const runStreaming1x = opts.only
      ? opts.only === "streaming1x"
      : !opts.skipStreaming;

    if (!opts.only) {
      console.log("[perf] Auditing startup bundle...");
      currentBundle = auditStartupBundle(distDir);
    }

    const fixtureBinEnv =
      runCold1x || runCold4x || runStreaming1x ? ensureFixtureBinaries() : {};

    if (runCold1x) {
      console.log("[perf] Running cold-switch benchmark (1x CPU)...");
      raw.cold1x = runPlaywrightSpec({
        spec: "tests/perf/cold-switch-perf.spec.ts",
        outFile: join(outDir, "cold-1x.json"),
        port: opts.port,
        retries: opts.retries,
        extraEnv: {
          ...fixtureBinEnv,
          PERF_CPU_THROTTLE: "1",
          PERF_API_DELAY_MS: "12",
        },
      });
    }

    if (runCold4x) {
      console.log("[perf] Running cold-switch benchmark (4x CPU stress)...");
      raw.cold4x = runPlaywrightSpec({
        spec: "tests/perf/cold-switch-perf.spec.ts",
        outFile: join(outDir, "cold-4x.json"),
        port: opts.port,
        retries: opts.retries,
        extraEnv: {
          ...fixtureBinEnv,
          PERF_CPU_THROTTLE: "4",
          PERF_API_DELAY_MS: "12",
        },
      });
    }

    if (runStreaming1x) {
      console.log("[perf] Running 8-stream concurrent benchmark (1x CPU)...");
      raw.streaming1x = runPlaywrightSpec({
        spec: "tests/perf/streaming-perf.spec.ts",
        outFile: join(outDir, "streaming-1x.json"),
        port: opts.port,
        retries: opts.retries,
        extraEnv: {
          ...fixtureBinEnv,
          PERF_CPU_THROTTLE: "1",
        },
      });
    }

    if (opts.only) {
      const suitePath = join(outDir, `suite-${opts.only}.json`);
      writeFileSync(
        suitePath,
        `${JSON.stringify({ suite: opts.only, profile, recordedAt, raw }, null, 2)}\n`,
      );
      console.log(`[perf] Wrote suite output to ${suitePath}`);
      return;
    }

    currentMetrics = extractAllMetrics(raw);
  }

  if (!opts.bundleOnly) {
    const latestPayload = {
      version: pkg.version,
      recordedAt,
      profile,
      timingMode,
      bundle: currentBundle,
      metrics: currentMetrics,
      calibratedProfile: {
        [profile]: {
          meta: {
            version: pkg.version,
            recordedAt,
          },
          metrics: currentMetrics,
        },
      },
      raw,
    };
    writeFileSync(
      join(outDir, "latest.json"),
      `${JSON.stringify(latestPayload, null, 2)}\n`,
    );
  }

  if (opts.updateBaseline) {
    const updated = applyBaselineUpdate({
      baseline,
      currentBundle,
      currentMetrics,
      profile,
      version: pkg.version,
      recordedAt,
    });
    writeFileSync(baselinePath, `${JSON.stringify(updated, null, 2)}\n`);
    console.log(
      `[perf] Updated ${baselinePath} for profile "${profile}" (v${pkg.version}).`,
    );
  }

  const activeBaseline = opts.updateBaseline
    ? JSON.parse(readFileSync(baselinePath, "utf8"))
    : baseline;
  const evaluation = evaluatePerfReport({
    baseline: activeBaseline,
    currentBundle,
    currentMetrics,
    profile,
    timingMode,
  });

  const markdown = formatPerfReportMarkdown(evaluation, {
    version: pkg.version,
    recordedAt,
  });
  if (!opts.bundleOnly) {
    writeFileSync(join(outDir, "report.md"), markdown);
  }
  console.log(`\n${markdown}`);

  if (process.env.GITHUB_STEP_SUMMARY) {
    appendFileSync(process.env.GITHUB_STEP_SUMMARY, `\n${markdown}\n`);
  }

  if (!evaluation.passed && !opts.reportOnly) {
    console.error(
      `[perf] Performance gate FAILED (${evaluation.failures.length} regression(s)).`,
    );
    process.exit(1);
  }
}

main();
