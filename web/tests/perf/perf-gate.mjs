import { existsSync, readFileSync, statSync } from "node:fs";
import { join } from "node:path";

/**
 * Pure performance baseline evaluation, startup bundle audit, and Markdown
 * reporting helpers shared by `check-perf.mjs` and unit tests.
 */

export function resolveTimingMode(
  env = process.env,
  explicitMode = null,
) {
  if (explicitMode === "strict" || explicitMode === "ceilings") {
    return explicitMode;
  }
  if (explicitMode) {
    throw new Error(
      `Invalid timing mode "${explicitMode}" (expected "strict" or "ceilings").`,
    );
  }
  return env.GITHUB_ACTIONS === "true" ? "ceilings" : "strict";
}

export function detectPerfProfile(
  env = process.env,
  platform = process.platform,
  arch = process.arch,
) {
  if (env.PERF_PROFILE && env.PERF_PROFILE.trim()) {
    return env.PERF_PROFILE.trim();
  }
  const osName =
    platform === "darwin" ? "macos" : platform === "win32" ? "windows" : platform;
  const prefix = env.GITHUB_ACTIONS === "true" ? "ci" : "local";
  return `${prefix}-${osName}-${arch}`;
}

export function auditStartupBundle(distDir) {
  const htmlPath = join(distDir, "index.html");
  if (!existsSync(htmlPath)) {
    throw new Error(
      `Missing built web bundle at ${htmlPath}. Run "pnpm --dir web build" first.`,
    );
  }
  const html = readFileSync(htmlPath, "utf8");
  const jsRefs = [
    ...new Set(
      [...html.matchAll(/(?:src|href)="(\/assets\/[^"]+\.js)"/g)].map(
        (match) => match[1],
      ),
    ),
  ];
  const cssRefs = [
    ...new Set(
      [...html.matchAll(/href="(\/assets\/[^"]+\.css)"/g)].map(
        (match) => match[1],
      ),
    ),
  ];

  const sumBytes = (refs) =>
    refs.reduce((total, ref) => {
      const filePath = join(distDir, ref.replace(/^\//, ""));
      if (!existsSync(filePath)) {
        throw new Error(`Referenced startup asset missing on disk: ${ref}`);
      }
      return total + statSync(filePath).size;
    }, 0);

  return {
    startupJsBytes: sumBytes(jsRefs),
    startupJsChunks: jsRefs.length,
    startupCssBytes: sumBytes(cssRefs),
    startupCssChunks: cssRefs.length,
    assets: [...jsRefs, ...cssRefs],
  };
}

function round1(value) {
  if (typeof value !== "number" || !Number.isFinite(value)) return 0;
  return Math.round(value * 10) / 10;
}

export function extractColdMetrics(raw) {
  if (!raw) return null;
  return {
    coldSameAgentAvgMs: round1(raw.coldSameAgent?.latency?.avg),
    coldSameAgentP95Ms: round1(raw.coldSameAgent?.latency?.p95),
    coldSameAgentLongTasksMs: round1(raw.coldSameAgent?.longTasks?.totalMs),
    coldSameAgentSessionFetches: raw.coldSameAgent?.fetches?.sessionFetches ?? 0,
    coldPointerLeadAvgMs: round1(raw.coldWithPointerLead?.latency?.avg),
    coldPointerLeadP95Ms: round1(raw.coldWithPointerLead?.latency?.p95),
    coldCrossAgentAvgMs: round1(raw.coldCrossAgent?.latency?.avg),
    coldCrossAgentP95Ms: round1(raw.coldCrossAgent?.latency?.p95),
    coldCrossAgentSessionFetches:
      raw.coldCrossAgent?.fetches?.sessionFetches ?? 0,
    coldTopicsAvgMs: round1(raw.coldTopics?.latency?.avg),
    coldTopicsP95Ms: round1(raw.coldTopics?.latency?.p95),
    warmSameAgentAvgMs: round1(raw.warmSameAgent?.latency?.avg),
    warmSameAgentP95Ms: round1(raw.warmSameAgent?.latency?.p95),
    warmSameAgentLongTasksMs: round1(raw.warmSameAgent?.longTasks?.totalMs),
    warmSameAgentSessionFetches: raw.warmSameAgent?.fetches?.sessionFetches ?? 0,
    scrollLongTasksMs: round1(raw.scroll?.longTasks?.totalMs),
    scrollP95FrameMs: round1(raw.scroll?.frames?.p95),
    typingMaxFrameMs: round1(raw.typing?.frames?.max),
    typingKeyAvgMs: round1(raw.typing?.keyToFrame?.avg),
    typingKeyP95Ms: round1(raw.typing?.keyToFrame?.p95),
  };
}

export function extractStreamingMetrics(raw) {
  if (!raw) return null;
  return {
    firstVisitP50Ms: round1(raw.switching?.firstVisit?.p50),
    firstVisitMaxMs: round1(raw.switching?.firstVisit?.max),
    revisitP50Ms: round1(raw.switching?.revisit?.p50),
    revisitMaxMs: round1(raw.switching?.revisit?.max),
    revisitOver25ms: raw.switching?.frames?.over25ms ?? 0,
    switchingHttpRequests: raw.switching?.http?.apiRequests ?? 0,
    typingMaxFrameMs: round1(raw.typing?.frames?.max),
    typingKeyP95Ms: round1(raw.typing?.keyToFrame?.p95),
    liveScrollMaxFrameMs: round1(raw.liveScroll?.frames?.max),
    underLoadLongTasksMs: round1(raw.underLoad?.longTasks?.totalMs),
    underLoadOver50ms: raw.underLoad?.frames?.over50ms ?? 0,
  };
}

export function extractAllMetrics({ cold1x, cold4x, streaming1x }) {
  return {
    ...(cold1x ? { cold1x: extractColdMetrics(cold1x) } : {}),
    ...(cold4x ? { cold4x: extractColdMetrics(cold4x) } : {}),
    ...(streaming1x ? { streaming1x: extractStreamingMetrics(streaming1x) } : {}),
  };
}

export const METRIC_SPECS = [
  // Cold switch 1x CPU
  {
    section: "cold1x",
    key: "coldSameAgentAvgMs",
    label: "Cold Same-Agent Avg (1x)",
    unit: "ms",
    kind: "latency",
  },
  {
    section: "cold1x",
    key: "coldSameAgentP95Ms",
    label: "Cold Same-Agent P95 (1x)",
    unit: "ms",
    kind: "latency",
  },
  {
    section: "cold1x",
    key: "coldSameAgentLongTasksMs",
    label: "Cold Same-Agent LongTasks (1x)",
    unit: "ms",
    kind: "longTasks",
  },
  {
    section: "cold1x",
    key: "coldPointerLeadAvgMs",
    label: "Cold Pointer-Lead Avg (1x)",
    unit: "ms",
    kind: "latency",
  },
  {
    section: "cold1x",
    key: "coldCrossAgentAvgMs",
    label: "Cold Cross-Agent Avg (1x)",
    unit: "ms",
    kind: "latency",
  },
  {
    section: "cold1x",
    key: "coldTopicsAvgMs",
    label: "Cold Topic Avg (1x)",
    unit: "ms",
    kind: "latency",
  },
  {
    section: "cold1x",
    key: "coldTopicsP95Ms",
    label: "Cold Topic P95 (1x)",
    unit: "ms",
    kind: "latency",
  },
  {
    section: "cold1x",
    key: "warmSameAgentAvgMs",
    label: "Warm Same-Agent Revisit Avg (1x)",
    unit: "ms",
    kind: "latency",
  },
  {
    section: "cold1x",
    key: "warmSameAgentP95Ms",
    label: "Warm Same-Agent Revisit P95 (1x)",
    unit: "ms",
    kind: "latency",
  },
  {
    section: "cold1x",
    key: "scrollLongTasksMs",
    label: "Heavy Scroll LongTasks (1x)",
    unit: "ms",
    kind: "longTasks",
  },
  {
    section: "cold1x",
    key: "typingMaxFrameMs",
    label: "Composer Typing Max Frame (1x)",
    unit: "ms",
    kind: "maxFrame",
  },
  {
    section: "cold1x",
    key: "typingKeyP95Ms",
    label: "Composer Key-to-Frame P95 (1x)",
    unit: "ms",
    kind: "latency",
  },

  // Cold switch 4x CPU (stress)
  {
    section: "cold4x",
    key: "coldSameAgentAvgMs",
    label: "Cold Same-Agent Avg (4x CPU)",
    unit: "ms",
    kind: "latency",
  },
  {
    section: "cold4x",
    key: "coldSameAgentP95Ms",
    label: "Cold Same-Agent P95 (4x CPU)",
    unit: "ms",
    kind: "latency",
  },
  {
    section: "cold4x",
    key: "coldSameAgentLongTasksMs",
    label: "Cold Same-Agent LongTasks (4x CPU)",
    unit: "ms",
    kind: "longTasks",
  },
  {
    section: "cold4x",
    key: "coldPointerLeadAvgMs",
    label: "Cold Pointer-Lead Avg (4x CPU)",
    unit: "ms",
    kind: "latency",
  },
  {
    section: "cold4x",
    key: "coldCrossAgentAvgMs",
    label: "Cold Cross-Agent Avg (4x CPU)",
    unit: "ms",
    kind: "latency",
  },
  {
    section: "cold4x",
    key: "coldTopicsAvgMs",
    label: "Cold Topic Avg (4x CPU)",
    unit: "ms",
    kind: "latency",
  },
  {
    section: "cold4x",
    key: "warmSameAgentAvgMs",
    label: "Warm Same-Agent Revisit Avg (4x CPU)",
    unit: "ms",
    kind: "latency",
  },
  {
    section: "cold4x",
    key: "scrollLongTasksMs",
    label: "Heavy Scroll LongTasks (4x CPU)",
    unit: "ms",
    kind: "longTasks",
  },
  {
    section: "cold4x",
    key: "typingKeyP95Ms",
    label: "Composer Key-to-Frame P95 (4x CPU)",
    unit: "ms",
    kind: "latency",
  },

  // 8-stream concurrent load
  {
    section: "streaming1x",
    key: "firstVisitP50Ms",
    label: "Streaming First Visit P50",
    unit: "ms",
    kind: "latency",
  },
  {
    section: "streaming1x",
    key: "revisitP50Ms",
    label: "Streaming Revisit P50",
    unit: "ms",
    kind: "latency",
  },
  {
    section: "streaming1x",
    key: "revisitMaxMs",
    label: "Streaming Revisit Max",
    unit: "ms",
    kind: "latency",
  },
  {
    section: "streaming1x",
    key: "revisitOver25ms",
    label: "Streaming Revisit Frames >25ms",
    unit: "",
    kind: "frameCount",
  },
  {
    section: "streaming1x",
    key: "typingMaxFrameMs",
    label: "Streaming Typing Max Frame",
    unit: "ms",
    kind: "maxFrame",
  },
  {
    section: "streaming1x",
    key: "typingKeyP95Ms",
    label: "Streaming Typing Key-to-Frame P95",
    unit: "ms",
    kind: "latency",
  },
  {
    section: "streaming1x",
    key: "liveScrollMaxFrameMs",
    label: "Streaming Live Scroll Max Frame",
    unit: "ms",
    kind: "maxFrame",
  },
  {
    section: "streaming1x",
    key: "underLoadLongTasksMs",
    label: "Streaming Under-Load LongTasks",
    unit: "ms",
    kind: "longTasks",
  },
  {
    section: "streaming1x",
    key: "underLoadOver50ms",
    label: "Streaming Under-Load Frames >50ms",
    unit: "",
    kind: "frameCount",
  },
];

function computeLimits(baseValue, kind, budgets) {
  const rule = budgets[kind] ?? budgets.latency;
  const warnLimit = round1(
    Math.max(baseValue * (1 + rule.warnPct / 100), baseValue + rule.warnFloor),
  );
  const failLimit = round1(
    Math.max(baseValue * (1 + rule.failPct / 100), baseValue + rule.failFloor),
  );
  return { warnLimit, failLimit };
}

function formatDelta(current, base) {
  if (typeof base !== "number" || !Number.isFinite(base)) return "n/a";
  const diff = round1(current - base);
  const sign = diff > 0 ? "+" : "";
  if (base === 0) return `${sign}${diff}`;
  const pct = round1(((current - base) / base) * 100);
  return `${sign}${pct}% (${sign}${diff})`;
}

export function evaluatePerfReport({
  baseline,
  currentBundle,
  currentMetrics = {},
  profile,
  timingMode = "strict",
}) {
  const bundleChecks = [];
  const invariantChecks = [];
  const timingChecks = [];

  // 1. Hardware-independent startup bundle budgets
  if (currentBundle && baseline.bundle) {
    const jsBase = baseline.bundle.startupJsBytes;
    const jsWarn = Math.round(
      jsBase * (1 + (baseline.bundle.warnGrowthPct ?? 5) / 100),
    );
    const jsFail = Math.round(
      jsBase * (1 + (baseline.bundle.maxGrowthPct ?? 10) / 100),
    );
    bundleChecks.push({
      id: "bundle.startupJsBytes",
      label: "Startup JS Bytes",
      current: currentBundle.startupJsBytes,
      baseline: jsBase,
      limit: jsFail,
      unit: "B",
      delta: formatDelta(currentBundle.startupJsBytes, jsBase),
      status:
        currentBundle.startupJsBytes > jsFail
          ? "fail"
          : currentBundle.startupJsBytes > jsWarn
            ? "warn"
            : "pass",
    });

    const cssBase = baseline.bundle.startupCssBytes;
    const cssWarn = Math.round(
      cssBase * (1 + (baseline.bundle.cssWarnGrowthPct ?? 10) / 100),
    );
    const cssFail = Math.round(
      cssBase * (1 + (baseline.bundle.cssMaxGrowthPct ?? 20) / 100),
    );
    bundleChecks.push({
      id: "bundle.startupCssBytes",
      label: "Startup CSS Bytes",
      current: currentBundle.startupCssBytes,
      baseline: cssBase,
      limit: cssFail,
      unit: "B",
      delta: formatDelta(currentBundle.startupCssBytes, cssBase),
      status:
        currentBundle.startupCssBytes > cssFail
          ? "fail"
          : currentBundle.startupCssBytes > cssWarn
            ? "warn"
            : "pass",
    });

    const forbidden = baseline.bundle.forbiddenStartupChunks ?? [];
    const matched = forbidden.filter((token) =>
      currentBundle.assets.some((asset) =>
        asset.toLowerCase().includes(token.toLowerCase()),
      ),
    );
    bundleChecks.push({
      id: "bundle.forbiddenStartupChunks",
      label: "Forbidden Eager Chunks",
      current: matched.length,
      baseline: 0,
      limit: 0,
      unit: "",
      delta: matched.length ? `matched: ${matched.join(", ")}` : "none",
      status: matched.length > 0 ? "fail" : "pass",
    });
  }

  // 2. Hardware-independent fetch invariants
  const inv = baseline.invariants ?? {};
  const addInvariant = (id, label, actual, maxAllowed) => {
    if (typeof actual !== "number" || typeof maxAllowed !== "number") return;
    invariantChecks.push({
      id,
      label,
      current: actual,
      baseline: maxAllowed,
      limit: maxAllowed,
      unit: "",
      delta: actual <= maxAllowed ? "ok" : `+${actual - maxAllowed} over cap`,
      status: actual > maxAllowed ? "fail" : "pass",
    });
  };
  if (currentMetrics.cold1x) {
    addInvariant(
      "invariant.warmSameAgentSessionFetches",
      "Warm Revisit Session Fetches (1x)",
      currentMetrics.cold1x.warmSameAgentSessionFetches,
      inv.warmSameAgentMaxSessionFetches,
    );
    addInvariant(
      "invariant.coldSameAgentSessionFetches",
      "Cold Same-Agent Session Fetches (1x)",
      currentMetrics.cold1x.coldSameAgentSessionFetches,
      inv.coldSameAgentMaxSessionFetches,
    );
    addInvariant(
      "invariant.coldCrossAgentSessionFetches",
      "Cold Cross-Agent Session Fetches (1x)",
      currentMetrics.cold1x.coldCrossAgentSessionFetches,
      inv.coldCrossAgentMaxSessionFetches,
    );
  }
  if (currentMetrics.streaming1x) {
    addInvariant(
      "invariant.streamingSwitchingHttpRequests",
      "Streaming Revisit HTTP Requests",
      currentMetrics.streaming1x.switchingHttpRequests,
      inv.streamingSwitchingMaxHttpRequests,
    );
  }

  // 3. Timing regression checks (calibrated profile vs uncalibrated safety ceilings)
  const calibratedProfile = baseline.profiles?.[profile] ?? null;
  const referenceProfileName =
    calibratedProfile
      ? profile
      : baseline.defaultReferenceProfile ??
        Object.keys(baseline.profiles ?? {})[0] ??
        null;
  const referenceMetrics = referenceProfileName
    ? baseline.profiles?.[referenceProfileName]?.metrics ?? null
    : null;
  const calibrated = Boolean(calibratedProfile);
  const activeBudgets = calibratedProfile?.budgets
    ? { ...baseline.budgets, ...calibratedProfile.budgets }
    : baseline.budgets;

  for (const spec of METRIC_SPECS) {
    const sectionMetrics = currentMetrics[spec.section];
    if (!sectionMetrics || typeof sectionMetrics[spec.key] !== "number") {
      continue;
    }
    const current = sectionMetrics[spec.key];
    const base = referenceMetrics?.[spec.section]?.[spec.key];
    const ceiling = baseline.ceilings?.[spec.section]?.[spec.key];

    let status = "pass";
    let limit = typeof ceiling === "number" ? ceiling : null;
    let note = "";

    if (timingMode === "ceilings") {
      // Shared CI runners experience 2x-5x multi-tenant CPU jitter (especially
      // longtask >50ms cliffs and 4x CPU throttling). Strictly enforce
      // catastrophic safety ceilings while reporting relative drift as warnings.
      if (typeof ceiling === "number" && current > ceiling) {
        status = "fail";
        note = "exceeded safety ceiling";
      } else if (calibrated && typeof base === "number") {
        const { warnLimit, failLimit } = computeLimits(
          base,
          spec.kind,
          activeBudgets,
        );
        if (current > failLimit) {
          status = "warn";
          note = "above baseline (non-blocking in CI)";
        } else if (current > warnLimit) {
          status = "warn";
        }
      } else if (typeof base === "number") {
        const { failLimit } = computeLimits(base, spec.kind, baseline.budgets);
        if (current > failLimit) {
          status = "warn";
          note = `above ${referenceProfileName} ref`;
        }
      }
    } else if (calibrated && typeof base === "number") {
      const { warnLimit, failLimit } = computeLimits(
        base,
        spec.kind,
        activeBudgets,
      );
      limit = failLimit;
      if (current > limit) {
        status = "fail";
      } else if (current > warnLimit) {
        status = "warn";
      }
    } else {
      // Uncalibrated runner: enforce safety ceilings strictly; compare against
      // reference profile as informational/warn so first run on a new runner
      // catches catastrophic regressions without false-failing hardware variance.
      if (typeof ceiling === "number" && current > ceiling) {
        status = "fail";
        note = "exceeded ceiling";
      } else if (typeof base === "number") {
        const { failLimit } = computeLimits(base, spec.kind, baseline.budgets);
        if (current > failLimit) {
          status = "warn";
          note = `above ${referenceProfileName} ref`;
        }
      }
    }

    timingChecks.push({
      id: `${spec.section}.${spec.key}`,
      section: spec.section,
      label: spec.label,
      current,
      baseline: typeof base === "number" ? base : null,
      limit,
      unit: spec.unit,
      delta: formatDelta(current, base),
      status,
      note,
    });
  }

  const allChecks = [...bundleChecks, ...invariantChecks, ...timingChecks];
  const failures = allChecks.filter((item) => item.status === "fail");
  const warnings = allChecks.filter((item) => item.status === "warn");

  return {
    profile,
    calibrated,
    timingMode,
    referenceProfile: referenceProfileName,
    passed: failures.length === 0,
    failures,
    warnings,
    bundleChecks,
    invariantChecks,
    timingChecks,
  };
}

function fmtValue(value, unit) {
  if (value === null || value === undefined) return "—";
  if (unit === "B") {
    return `${(value / 1024).toFixed(1)} KiB`;
  }
  return unit ? `${value}${unit}` : String(value);
}

function statusBadge(status) {
  if (status === "fail") return "FAIL";
  if (status === "warn") return "WARN";
  return "PASS";
}

function renderTable(rows) {
  if (!rows.length) return "_No checks in this section._";
  const lines = [
    "| Metric | Current | Baseline | Limit | Delta | Status |",
    "| --- | ---: | ---: | ---: | ---: | :---: |",
  ];
  for (const row of rows) {
    const suffix = row.note ? ` (${row.note})` : "";
    lines.push(
      `| ${row.label} | ${fmtValue(row.current, row.unit)} | ${fmtValue(row.baseline, row.unit)} | ${fmtValue(row.limit, row.unit)} | ${row.delta} | ${statusBadge(row.status)}${suffix} |`,
    );
  }
  return lines.join("\n");
}

export function formatPerfReportMarkdown(evaluation, meta = {}) {
  const verdict = !evaluation.passed
    ? "FAIL"
    : evaluation.warnings.length > 0
      ? "PASS (WITH WARNINGS)"
      : "PASS";
  const profileDesc =
    evaluation.timingChecks.length === 0
      ? "bundle audit only"
      : evaluation.timingMode === "ceilings"
        ? `shared CI ceilings mode; comparing against \`${evaluation.referenceProfile ?? "none"}\` as non-blocking warnings`
        : evaluation.calibrated
          ? "calibrated"
          : `uncalibrated; comparing against \`${evaluation.referenceProfile ?? "none"}\` + strict safety ceilings`;
  const lines = [
    `## Lever Performance Baseline Report — ${verdict}`,
    "",
    `- **Profile**: \`${evaluation.profile}\` (${profileDesc})`,
  ];
  if (meta.version) lines.push(`- **Version**: \`${meta.version}\``);
  if (meta.recordedAt) lines.push(`- **Timestamp**: \`${meta.recordedAt}\``);
  lines.push(
    `- **Summary**: ${evaluation.failures.length} failed, ${evaluation.warnings.length} warnings`,
  );

  if (evaluation.failures.length > 0) {
    lines.push("", "### Failures");
    for (const item of evaluation.failures) {
      lines.push(
        `- **${item.label}**: ${fmtValue(item.current, item.unit)} > limit ${fmtValue(item.limit, item.unit)} (baseline ${fmtValue(item.baseline, item.unit)}, ${item.delta})`,
      );
    }
  }
  if (evaluation.warnings.length > 0) {
    lines.push("", "### Warnings");
    for (const item of evaluation.warnings) {
      lines.push(
        `- **${item.label}**: ${fmtValue(item.current, item.unit)} (baseline ${fmtValue(item.baseline, item.unit)}, ${item.delta}${item.note ? `, ${item.note}` : ""})`,
      );
    }
  }

  lines.push(
    "",
    "### Startup Bundle & Deterministic Invariants",
    renderTable([...evaluation.bundleChecks, ...evaluation.invariantChecks]),
  );

  const bySection = [
    ["cold1x", "Cold / Warm Session Switching & Interactions (1x CPU)"],
    ["cold4x", "Cold / Warm Session Switching Stress (4x CPU)"],
    ["streaming1x", "8-Stream Concurrent Load (Chromium)"],
  ];
  for (const [section, title] of bySection) {
    const rows = evaluation.timingChecks.filter((r) => r.section === section);
    if (rows.length > 0) {
      lines.push("", `### ${title}`, renderTable(rows));
    }
  }

  if (evaluation.timingChecks.length > 0 && !evaluation.calibrated) {
    lines.push(
      "",
      `> Note: Profile \`${evaluation.profile}\` is not yet calibrated in \`web/tests/perf/baseline.json\`. Bundle budgets, fetch invariants, and safety ceilings were strictly enforced. To calibrate this runner profile, merge the \`calibratedProfile\` block from \`latest.json\` (or run \`pnpm --dir web perf:update -- --profile ${evaluation.profile} --from test-results-perf/latest.json\`).`,
    );
  }

  return `${lines.join("\n")}\n`;
}

export function applyBaselineUpdate({
  baseline,
  currentBundle,
  currentMetrics,
  profile,
  version,
  recordedAt,
}) {
  const next = structuredClone(baseline);
  next.updatedAt = recordedAt;
  if (currentBundle) {
    next.bundle = {
      ...next.bundle,
      startupJsBytes: currentBundle.startupJsBytes,
      startupCssBytes: currentBundle.startupCssBytes,
    };
  }
  next.profiles = next.profiles ?? {};
  const prevProfile = next.profiles[profile] ?? {};
  const prevMetrics = prevProfile.metrics ?? {};
  next.profiles[profile] = {
    meta: {
      version,
      recordedAt,
    },
    ...(prevProfile.budgets ? { budgets: prevProfile.budgets } : {}),
    metrics: {
      ...prevMetrics,
      ...currentMetrics,
    },
  };

  const snapshot = {
    version,
    recordedAt,
    profile,
    ...(currentBundle
      ? {
          startupJsBytes: currentBundle.startupJsBytes,
          startupCssBytes: currentBundle.startupCssBytes,
        }
      : {}),
    ...(currentMetrics.cold1x
      ? {
          coldSameAgent1xAvgMs: currentMetrics.cold1x.coldSameAgentAvgMs,
          warmSameAgent1xAvgMs: currentMetrics.cold1x.warmSameAgentAvgMs,
          coldTopics1xAvgMs: currentMetrics.cold1x.coldTopicsAvgMs,
        }
      : {}),
    ...(currentMetrics.cold4x
      ? {
          coldSameAgent4xAvgMs: currentMetrics.cold4x.coldSameAgentAvgMs,
          warmSameAgent4xAvgMs: currentMetrics.cold4x.warmSameAgentAvgMs,
        }
      : {}),
    ...(currentMetrics.streaming1x
      ? {
          streamingRevisitP50Ms: currentMetrics.streaming1x.revisitP50Ms,
          streamingTypingMaxFrameMs: currentMetrics.streaming1x.typingMaxFrameMs,
        }
      : {}),
  };

  const history = Array.isArray(next.history) ? next.history.slice() : [];
  // Replace existing entry for the exact same version+profile to keep history tidy.
  const idx = history.findIndex(
    (entry) => entry.version === version && entry.profile === profile,
  );
  if (idx >= 0) {
    history[idx] = snapshot;
  } else {
    history.push(snapshot);
  }
  next.history = history.slice(-12);
  return next;
}
