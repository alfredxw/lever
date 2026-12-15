#!/usr/bin/env node
import assert from "node:assert/strict";
import fs from "node:fs/promises";
import { loadEnvFile } from "node:process";

// Management script for Lever's private PostHog dashboards inside shared
// US Cloud project 685522. Never runs inside the App and never ships a key.
// Provide POSTHOG_PERSONAL_API_KEY via process environment or ignored .env.
const root = new URL("../", import.meta.url);
try {
  loadEnvFile(new URL(".env", root));
} catch (error) {
  if (error.code !== "ENOENT") throw error;
}

const args = process.argv.slice(2);
const allowedFlags = new Set(["--plan", "--verify", "--apply"]);
if (args.length !== 1 || !allowedFlags.has(args[0])) {
  throw new Error("Usage: node scripts/configure-posthog.mjs [--plan | --verify | --apply]");
}
const mode = args[0].slice(2);
const apply = mode === "apply";

const origin = "https://us.posthog.com";
const projectId = 685522;
const base = `/api/projects/${projectId}/`;

const prop = (key, value, operator = "exact") => ({
  key,
  type: "event",
  value: Array.isArray(value) ? value : [value],
  operator,
});
const dates = (date_from) => ({
  date_from,
  explicitDate: false,
  excludeIncompletePeriods: false,
});
const ev = (name, math = "total", properties = [], custom_name = name) => ({
  kind: "EventsNode",
  event: name,
  math,
  properties,
  custom_name,
});
const breakdown = (key) => ({ breakdown_type: "event", breakdown: key });
const sql = (query) => ({ kind: "HogQLQuery", query: query.trim() });
const insight = (slug, name, description, source, height = 5) => ({
  slug,
  name,
  description,
  height,
  query: {
    kind: source.kind === "HogQLQuery" ? "DataTableNode" : "InsightVizNode",
    source,
  },
});

// Triple isolation predicates for shared project 685522 (never matches Denova).
const appProd = [
  prop("product", "lever"),
  prop("source", "lever_app"),
  prop("schema_version", 1),
];
const appProdSql =
  "properties.product = 'lever' AND properties.source = 'lever_app' AND toIntOrZero(toString(properties.schema_version)) = 1";
const userProp = prop("trigger", "user");
const userSql = "properties.trigger = 'user'";
const runProp = prop("operation", "run");
const releaseVersionSql =
  "match(toString(properties.app_version), '^v?[0-9]+[.][0-9]+[.][0-9]+(-[0-9A-Za-z.-]+)?$')";
const appReleaseSql = `${appProdSql} AND ${releaseVersionSql}`;

const appTrend = (series, extra = {}) => ({
  kind: "TrendsQuery",
  version: 2,
  dateRange: dates("-30d"),
  interval: "day",
  properties: appProd,
  filterTestAccounts: false,
  series,
  ...extra,
});

const appRetention = (feature) => ({
  kind: "RetentionQuery",
  version: 2,
  dateRange: dates("-90d"),
  properties: appProd,
  filterTestAccounts: false,
  retentionFilter: {
    retentionType: "retention_first_time",
    targetEntity: {
      id: "lever_app_activated",
      name: "lever_app_activated",
      type: "events",
      properties: [prop("cohort_origin", "new_instance"), prop("feature_name", feature)],
    },
    returningEntity: {
      id: "lever_core_active_day",
      name: "lever_core_active_day",
      type: "events",
      properties: [prop("feature_name", feature)],
    },
    period: "Day",
    totalIntervals: 31,
    cumulative: false,
    timeWindowMode: "strict_calendar_dates",
    meanRetentionCalculation: "weighted",
    dashboardDisplay: "table_only",
  },
});

const retentionSummarySql = (cohorts, returns) => `
WITH cohorts AS (${cohorts}), returns AS (${returns}), activity AS (
  SELECT cohorts.feature AS feature, cohorts.cohort_day AS cohort_day,
    has(returns.days, cohorts.cohort_day + INTERVAL 1 DAY) AS d1,
    has(returns.days, cohorts.cohort_day + INTERVAL 7 DAY) AS d7,
    has(returns.days, cohorts.cohort_day + INTERVAL 30 DAY) AS d30
  FROM cohorts LEFT JOIN returns ON cohorts.instance = returns.instance AND cohorts.feature = returns.feature
)
SELECT feature,
  ${[1, 7, 30]
    .map(
      (day) => `countIf(cohort_day + INTERVAL ${day} DAY < toDate(now())) AS d${day}_eligible,
  countIf(d${day} AND cohort_day + INTERVAL ${day} DAY < toDate(now())) AS d${day}_returned,
  round(100.0 * d${day}_returned / nullIf(d${day}_eligible, 0), 2) AS d${day}_pct`,
    )
    .join(",\n  ")}
FROM activity GROUP BY feature ORDER BY feature`;

const appDashboard = {
  tag: "lever-app-schema-1",
  name: "Lever App｜产品分析",
  description:
    "UTC · 匿名实例（lever_<UUID>）· product=lever, source=lever_app, schema_version=1。与同项目内 Denova 看板完全隔离。活跃口径仅计 trigger=user，排除自动任务、子委派、自动重试与压缩任务。所有事件均为尽力上报样本。",
  sections: [
    {
      before: "active",
      height: 3,
      body: "## 活跃与核心产品假设\n\n按 UTC 统计匿名实例（`distinct_id = lever_<UUID>`，不写入 Person Profile）。DAU/WAU/MAU 仅纳入 `trigger = 'user'` 的有效使用，排除定时自动化、子委派与自动重试。",
    },
    {
      before: "activation",
      height: 2,
      body: "## 激活与留存\n\n仅统计 `cohort_origin = 'new_instance'`，老用户升级标为 `existing_instance` 单独排除。留存采用 UTC 严格日历日，未完整度过第 N 天的队列不进入分母；空分母显示 `NULL`。",
    },
    {
      before: "runtime-model-leaderboard",
      height: 2,
      body: "## 运行时、模型与执行质量\n\n覆盖 6 类运行时（`codex` / `claude` / `pi` / `antigravity` / `dsh` / `acp`）及脱敏后的模型 ID（`default` 表示未显式指定，`redacted` 表示触发安全过滤）。成功率分母仅计 `completed + failed`，取消/暂停/未知单独列示。",
    },
  ],
  insights: [
    insight(
      "active",
      "01 · DAU / WAU / MAU",
      "有效用户活动的去重实例数（UTC 日 / 滚动 7 天 / 滚动 30 天），排除自动任务、子委派、自动重试与错误事件。",
      appTrend([
        ev("lever_feature_used", "dau", [userProp], "DAU"),
        ev("lever_feature_used", "weekly_active", [userProp], "WAU · 7天"),
        ev("lever_feature_used", "monthly_active", [userProp], "MAU · 30天"),
      ]),
    ),
    insight(
      "mode-split",
      "02 · 主聊天 vs Topic 占比趋势",
      "验证 Lever「独立话题为主、连续对话为辅」的核心假设：用户发起运行按 mode（main / topic / compare / task）拆分。",
      appTrend(
        [ev("lever_feature_used", "total", [userProp, runProp], "运行次数")],
        {
          breakdownFilter: breakdown("mode"),
          trendsFilter: { display: "ActionsStackedBar", showLegend: true },
        },
      ),
    ),
    insight(
      "surface-active",
      "03 · 端侧活跃分布",
      "按触发端（desktop / web / cli / remote_lan / remote_cloud / lark_bot / larkx）查看去重实例数与运行次数。",
      sql(`
SELECT coalesce(nullIf(toString(properties.surface), ''), 'unknown') AS surface,
       uniqExact(distinct_id) AS instances,
       count() AS events
FROM events
WHERE {filters} AND ${appProdSql} AND event = 'lever_feature_used'
  AND properties.trigger IN ('user', 'channel')
GROUP BY surface
ORDER BY instances DESC, events DESC`),
    ),
    insight(
      "feature-totals",
      "04 · 各功能使用人数与次数",
      "所选时间段内按功能直接去重（不累加每日 UV），仅统计用户主动使用。",
      sql(`
SELECT toString(properties.feature_name) AS feature,
       uniqExact(distinct_id) AS instances,
       count() AS uses,
       countIf(properties.operation = 'run') AS runs,
       countIf(properties.operation != 'run') AS interactions
FROM events
WHERE {filters} AND ${appProdSql} AND ${userSql} AND event = 'lever_feature_used'
GROUP BY feature
ORDER BY instances DESC, uses DESC`),
    ),
    insight(
      "feature-daily-users",
      "05 · 各功能每日使用人数",
      "每日按匿名实例去重，按 feature_name 观察功能渗透趋势。",
      appTrend([ev("lever_feature_used", "dau", [userProp], "使用人数")], {
        breakdownFilter: breakdown("feature_name"),
      }),
    ),
    insight(
      "activation",
      "06 · 新实例 7 天首次激活漏斗",
      "首次观测新实例 → 7 天内首次成功完成核心工作（chat / compare / works）。排除 existing_instance。",
      {
        kind: "FunnelsQuery",
        version: 2,
        dateRange: dates("-30d"),
        properties: [...appProd, prop("cohort_origin", "new_instance")],
        filterTestAccounts: false,
        series: [
          ev("lever_app_first_seen", "total", [], "首次观测"),
          ev("lever_app_activated", "total", [prop("feature_name", ["chat", "compare", "works"])], "首次成功完成"),
        ],
        funnelsFilter: {
          funnelOrderType: "ordered",
          funnelVizType: "steps",
          funnelWindowInterval: 7,
          funnelWindowIntervalUnit: "day",
          funnelStepReference: "total",
          layout: "vertical",
        },
      },
    ),
    insight(
      "chat-retention",
      "07 · 对话激活留存 · D1–D30",
      "新实例首次对话激活 → 同一实例再次完成对话核心工作（UTC 严格日历日、非累计，默认近 90 天）。",
      appRetention("chat"),
      7,
    ),
    insight(
      "retention-summary",
      "07b · D1 / D7 / D30 成熟队列留存汇总",
      "按所选时间段内首次激活的新实例建队列，仅纳入已完整度过第 N 个 UTC 日的实例；空分母为 NULL。",
      sql(
        retentionSummarySql(
          `
SELECT distinct_id AS instance, toString(properties.feature_name) AS feature, min(toDate(timestamp)) AS cohort_day
FROM events
WHERE {filters} AND ${appProdSql} AND event = 'lever_app_activated'
  AND properties.cohort_origin = 'new_instance'
  AND properties.feature_name IN ('chat', 'compare', 'works')
GROUP BY instance, feature`,
          `
SELECT distinct_id AS instance, toString(properties.feature_name) AS feature, groupUniqArray(toDate(timestamp)) AS days
FROM events
WHERE ${appProdSql} AND event = 'lever_core_active_day' AND timestamp <= now()
GROUP BY instance, feature`,
        ),
      ),
    ),
    insight(
      "runtime-model-leaderboard",
      "08 · 运行时 × 模型使用排行",
      "按 runtime 与脱敏后的 model ID 统计去重实例数、已结束次数、成功率及 P50/P95 耗时（秒）。",
      sql(`
SELECT toString(properties.runtime) AS runtime,
       coalesce(nullIf(toString(properties.model), ''), 'default') AS model,
       uniqExact(distinct_id) AS instances,
       count() AS total_ended,
       countIf(event = 'lever_run_completed') AS completed,
       countIf(event = 'lever_run_failed') AS failed,
       round(100.0 * completed / nullIf(completed + failed, 0), 2) AS success_pct,
       round(quantile(0.5)(toFloat64OrZero(toString(properties.duration_ms))) / 1000.0, 1) AS p50_sec,
       round(quantile(0.95)(toFloat64OrZero(toString(properties.duration_ms))) / 1000.0, 1) AS p95_sec
FROM events
WHERE {filters} AND ${appProdSql} AND ${userSql}
  AND event IN ('lever_run_completed', 'lever_run_failed', 'lever_run_ended')
GROUP BY runtime, model
ORDER BY instances DESC, total_ended DESC
LIMIT 100`),
      6,
    ),
    insight(
      "model-daily-trend",
      "09 · 每日模型使用趋势",
      "用户发起运行的每日次数，按脱敏后的 model ID 拆分。",
      appTrend([ev("lever_feature_used", "total", [userProp, runProp], "运行次数")], {
        breakdownFilter: breakdown("model"),
        trendsFilter: { display: "ActionsStackedBar", showLegend: true },
      }),
    ),
    insight(
      "runtime-success",
      "10 · 运行时成功率与终态分布",
      "按发布版本、系统与 runtime 汇总终态（completed / failed / interrupted / paused / unknown）与自动重试分布。",
      sql(`
SELECT toString(properties.runtime) AS runtime,
       toString(properties.app_version) AS version,
       toString(properties.os) AS os,
       countIf(event = 'lever_run_completed') AS completed,
       countIf(event = 'lever_run_failed') AS failed,
       round(100.0 * completed / nullIf(completed + failed, 0), 2) AS success_pct,
       countIf(event = 'lever_run_ended' AND properties.outcome = 'interrupted') AS interrupted,
       countIf(event = 'lever_run_ended' AND properties.outcome = 'paused') AS paused,
       countIf(event = 'lever_run_ended' AND properties.outcome = 'unknown') AS unknown_outcome,
       countIf(toIntOrZero(toString(properties.auto_retry_count)) > 0) AS had_auto_retry
FROM events
WHERE {filters} AND ${appReleaseSql} AND ${userSql}
  AND event IN ('lever_run_completed', 'lever_run_failed', 'lever_run_ended')
GROUP BY runtime, version, os
ORDER BY version DESC, completed + failed DESC
LIMIT 100`),
    ),
    insight(
      "admitted-run-outcomes",
      "11 · 入队运行 join 终态完整率",
      "按 run_id 关联开始事件与截至当前的终态事件；未匹配单列为 unfinished_or_missing。",
      sql(`
WITH starts AS (
  SELECT toString(properties.run_id) AS run_id, any(toString(properties.runtime)) AS runtime
  FROM events
  WHERE {filters} AND ${appProdSql} AND ${userSql}
    AND event = 'lever_feature_used' AND properties.operation = 'run'
    AND toString(properties.run_id) != ''
  GROUP BY run_id
), ends AS (
  SELECT toString(properties.run_id) AS run_id, any(toString(properties.outcome)) AS outcome
  FROM events
  WHERE ${appProdSql} AND ${userSql}
    AND event IN ('lever_run_completed', 'lever_run_failed', 'lever_run_ended')
    AND timestamp <= now()
  GROUP BY run_id
)
SELECT starts.runtime AS runtime,
       count() AS started,
       countIf(ends.outcome = 'completed') AS completed,
       countIf(ends.outcome = 'failed') AS failed,
       countIf(ends.outcome IN ('interrupted', 'paused', 'unknown')) AS ended_other,
       countIf(ends.outcome IS NULL OR ends.outcome = '') AS unfinished_or_missing
FROM starts LEFT JOIN ends ON starts.run_id = ends.run_id
GROUP BY runtime
ORDER BY started DESC`),
    ),
    insight(
      "run-latency",
      "12 · 成功运行每日耗时（P50 / P95 ms）",
      "用户发起且成功完成的运行耗时中位数与 P95（毫秒）。",
      appTrend([
        { ...ev("lever_run_completed", "median", [userProp], "P50 (ms)"), math_property: "duration_ms" },
        { ...ev("lever_run_completed", "p95", [userProp], "P95 (ms)"), math_property: "duration_ms" },
      ]),
    ),
    insight(
      "run-failure-causes",
      "13 · 运行失败原因分类",
      "按 runtime、model、error_code、版本统计失败次数与受影响实例数。",
      sql(`
SELECT toString(properties.runtime) AS runtime,
       coalesce(nullIf(toString(properties.model), ''), 'default') AS model,
       coalesce(nullIf(toString(properties.error_code), ''), 'unknown') AS error_code,
       toString(properties.app_version) AS version,
       toString(properties.os) AS os,
       count() AS failed_runs,
       uniqExact(distinct_id) AS affected_instances
FROM events
WHERE {filters} AND ${appReleaseSql} AND ${userSql} AND event = 'lever_run_failed'
GROUP BY runtime, model, error_code, version, os
ORDER BY failed_runs DESC
LIMIT 150`),
    ),
    insight(
      "app-errors",
      "14 · 应用报错分类（API / 前端 / Panic）",
      "白名单接口错误、固定前端异常分类与 panic 恢复记录，不含原始消息与堆栈。",
      sql(`
SELECT multiIf(properties.error_source = 'frontend', 'frontend',
               properties.error_source = 'panic' OR toIntOrZero(toString(properties.status_code)) >= 500, 'server',
               'api_4xx') AS category,
       toString(properties.app_version) AS version,
       toString(properties.os) AS os,
       toString(properties.operation) AS operation,
       toString(properties.error_code) AS error_code,
       toIntOrZero(toString(properties.status_code)) AS http_status,
       count() AS reports,
       uniqExact(distinct_id) AS affected_instances
FROM events
WHERE {filters} AND ${appReleaseSql} AND event = 'lever_app_error'
GROUP BY category, version, os, operation, error_code, http_status
ORDER BY reports DESC
LIMIT 150`),
    ),
    insight(
      "milestone-actions",
      "15 · 里程碑动作统计",
      "关键低频动作完成次数与去重实例数（建 Agent/Topic/Worktree、连运行时、LAN/Cloud/Relay 配对、续聊、对比、装插件等）。",
      sql(`
SELECT toString(properties.action) AS action,
       uniqExact(distinct_id) AS instances,
       count() AS total
FROM events
WHERE {filters} AND ${appProdSql} AND event = 'lever_action_completed'
GROUP BY action
ORDER BY instances DESC, total DESC`),
    ),
    insight(
      "settings-prefs",
      "16 · 偏好设置变更分布",
      "仅包含 theme / language / permission_preset / follow_up_behavior 四个枚举项。",
      sql(`
SELECT toString(properties.setting_name) AS setting_name,
       toString(properties.value) AS value,
       uniqExact(distinct_id) AS instances,
       count() AS changes
FROM events
WHERE {filters} AND ${appProdSql} AND event = 'lever_settings_changed'
GROUP BY setting_name, value
ORDER BY setting_name, instances DESC`),
    ),
    insight(
      "ingestion-health",
      "17 · 接入健康度",
      "按日汇总入库事件量、去重实例数、unknown 失败占比与 redacted 模型占比。",
      sql(`
SELECT toDate(timestamp) AS day,
       count() AS received_events,
       uniqExact(distinct_id) AS observed_instances,
       countIf(event = 'lever_app_error') AS app_errors,
       countIf(event = 'lever_run_failed' AND ${userSql}) AS failed_runs,
       round(100.0 * countIf(event = 'lever_run_failed' AND ${userSql} AND coalesce(nullIf(toString(properties.error_code), ''), 'unknown') = 'unknown') / nullIf(failed_runs, 0), 2) AS unknown_fail_pct,
       countIf(event = 'lever_feature_used' AND properties.operation = 'run' AND properties.model = 'redacted') AS redacted_models
FROM events
WHERE {filters} AND ${appProdSql}
GROUP BY day
ORDER BY day DESC
LIMIT 60`),
    ),
  ],
};

const siteProd = [
  prop("product", "lever"),
  prop("source", "lever_site"),
  prop("schema_version", 1),
];
const siteProdSql =
  "properties.product = 'lever' AND properties.source = 'lever_site' AND toIntOrZero(toString(properties.schema_version)) = 1";
const siteTrend = (series, extra = {}) => ({
  kind: "TrendsQuery",
  version: 2,
  dateRange: dates("-30d"),
  interval: "day",
  properties: siteProd,
  filterTestAccounts: false,
  series,
  ...extra,
});

const siteDashboard = {
  tag: "lever-site-schema-1",
  name: "Lever 官网｜访问与下载",
  description:
    "alfredxw.github.io/lever/ · product=lever, source=lever_site, schema_version=1。使用自定义 lever_site.pageview，不污染同项目内 Denova 的原生 Web Analytics。",
  sections: [
    {
      before: "site-traffic",
      height: 2,
      body: "## 官网访问与转化\n\n尊重浏览器 Do Not Track，无 cookie，不与桌面 App 共享 distinct_id。",
    },
  ],
  insights: [
    insight(
      "site-traffic",
      "01 · 官网每日访问 UV / PV",
      "基于自定义 lever_site.pageview 的每日去重访客与浏览量。",
      siteTrend([
        ev("lever_site.pageview", "dau", [], "UV"),
        ev("lever_site.pageview", "total", [], "PV"),
      ]),
    ),
    insight(
      "site-locales",
      "02 · 语言与页面分布",
      "英文（/lever/）与中文（/lever/zh/）访问占比。",
      sql(`
SELECT coalesce(nullIf(toString(properties.locale), ''), 'unknown') AS locale,
       toString(properties.$pathname) AS path,
       uniqExact(distinct_id) AS visitors,
       count() AS pageviews
FROM events
WHERE {filters} AND ${siteProdSql} AND event = 'lever_site.pageview'
GROUP BY locale, path
ORDER BY visitors DESC`),
    ),
    insight(
      "site-referrers",
      "03 · 外部来源域名与 UTM",
      "仅记录外站域名（origin）及白名单 UTM 参数。",
      sql(`
SELECT coalesce(nullIf(toString(properties.$referring_domain), ''), '(direct)') AS referrer,
       coalesce(nullIf(toString(properties.utm_source), ''), '') AS utm_source,
       coalesce(nullIf(toString(properties.utm_medium), ''), '') AS utm_medium,
       coalesce(nullIf(toString(properties.utm_campaign), ''), '') AS utm_campaign,
       uniqExact(distinct_id) AS visitors,
       count() AS pageviews
FROM events
WHERE {filters} AND ${siteProdSql} AND event = 'lever_site.pageview'
GROUP BY referrer, utm_source, utm_medium, utm_campaign
ORDER BY visitors DESC
LIMIT 50`),
    ),
    insight(
      "site-downloads",
      "04 · 安装包下载点击（平台 × 位置）",
      "区分 macOS Apple Silicon / Windows x64 / Android APK / Relay 部署包及点击区域。",
      sql(`
SELECT toString(properties.target) AS target,
       toString(properties.location) AS location,
       uniqExact(distinct_id) AS visitors,
       count() AS clicks
FROM events
WHERE {filters} AND ${siteProdSql} AND event = 'lever_site.download_click'
GROUP BY target, location
ORDER BY clicks DESC`),
    ),
    insight(
      "site-prompts",
      "05 · 提示词一键复制（安装 vs 迁移）",
      "统计 Hero 与 QuickStart 的 Agent 辅助安装/迁移提示词复制。",
      sql(`
SELECT toString(properties.target) AS target,
       toString(properties.location) AS location,
       uniqExact(distinct_id) AS visitors,
       count() AS copies
FROM events
WHERE {filters} AND ${siteProdSql} AND event = 'lever_site.prompt_copy'
GROUP BY target, location
ORDER BY copies DESC`),
    ),
    insight(
      "site-funnel",
      "06 · 访问 → 下载点击转化漏斗",
      "访问 Lever 官网 → 同访客 1 天内点击任意安装包下载。",
      {
        kind: "FunnelsQuery",
        version: 2,
        dateRange: dates("-30d"),
        properties: siteProd,
        filterTestAccounts: false,
        series: [
          ev("lever_site.pageview", "total", [], "访问官网"),
          ev("lever_site.download_click", "total", [], "点击下载"),
        ],
        funnelsFilter: {
          funnelOrderType: "ordered",
          funnelVizType: "steps",
          funnelWindowInterval: 1,
          funnelWindowIntervalUnit: "day",
          funnelStepReference: "total",
          layout: "vertical",
        },
      },
    ),
    insight(
      "site-outbound",
      "07 · GitHub / Release / 文档点击",
      "外链点击汇总（不采集完整外链 query）。",
      sql(`
SELECT event,
       coalesce(nullIf(toString(properties.target), ''), '-') AS target,
       toString(properties.location) AS location,
       uniqExact(distinct_id) AS visitors,
       count() AS clicks
FROM events
WHERE {filters} AND ${siteProdSql}
  AND event IN ('lever_site.github_click', 'lever_site.release_click', 'lever_site.docs_click')
GROUP BY event, target, location
ORDER BY clicks DESC`),
    ),
  ],
};

const managedDashboards = [appDashboard, siteDashboard];

async function readLocalCaptureTokens() {
  const goSrc = await fs.readFile(new URL("internal/analytics/project.go", root), "utf8");
  const siteSrc = await fs.readFile(new URL("site/public/analytics.js", root), "utf8");
  const goToken = goSrc.match(/projectToken\s*=\s*"(phc_[A-Za-z0-9_-]+)"/)?.[1];
  const siteToken = siteSrc.match(/PROJECT_TOKEN\s*=\s*"(phc_[A-Za-z0-9_-]+)"/)?.[1];
  assert.ok(goToken, "Could not locate projectToken in internal/analytics/project.go");
  assert.ok(siteToken, "Could not locate PROJECT_TOKEN in site/public/analytics.js");
  assert.equal(goToken, siteToken, "App and site capture tokens must match");
  return goToken;
}

const localToken = await readLocalCaptureTokens();

if (mode === "plan") {
  console.log(
    JSON.stringify(
      {
        projectId,
        origin,
        tokenMatchedBetweenAppAndSite: true,
        dashboards: managedDashboards.map((d) => ({
          tag: d.tag,
          name: d.name,
          insightCount: d.insights.length,
          insights: d.insights.map((item) => ({ slug: item.slug, name: item.name, kind: item.query.source.kind })),
        })),
      },
      null,
      2,
    ),
  );
  process.exit(0);
}

const key = process.env.POSTHOG_PERSONAL_API_KEY;
if (!key) {
  throw new Error("Set POSTHOG_PERSONAL_API_KEY in the environment or ignored .env for --verify / --apply");
}

async function api(path, body, method = body === undefined ? "GET" : "POST") {
  if (!path.startsWith(base)) {
    throw new Error(`Refusing request outside authorized project ${projectId}: ${path}`);
  }
  const response = await fetch(origin + path, {
    method,
    headers: {
      Authorization: `Bearer ${key}`,
      "Content-Type": "application/json",
    },
    body: body === undefined ? undefined : JSON.stringify(body),
    signal: AbortSignal.timeout(60_000),
    redirect: "error",
  });
  const raw = await response.text();
  let data;
  try {
    data = JSON.parse(raw);
  } catch {
    throw new Error(`PostHog returned non-JSON status ${response.status}`);
  }
  if (!response.ok) {
    throw new Error(JSON.stringify({ status: response.status, detail: data }).replaceAll(key, "[redacted]"));
  }
  if (data.error || data.query_status?.error) {
    throw new Error(JSON.stringify(data.error || data.query_status.error));
  }
  return data;
}

async function query(source) {
  let result = await api(`${base}query/`, { query: source, refresh: "blocking" });
  for (let attempt = 0; result.query_status?.complete === false; attempt++) {
    if (attempt === 15 || !result.query_status.id) {
      throw new Error("PostHog query did not complete within verification window");
    }
    await new Promise((resolve) => setTimeout(resolve, 2000));
    result = await api(`${base}query/${encodeURIComponent(result.query_status.id)}/`);
  }
  return result;
}

const project = await api(base);
assert.equal(project.api_token, localToken, "PostHog project api_token does not match local capture token");
console.log(JSON.stringify({ project: projectId, timezone: project.timezone, mode }));

// Read-only query fixtures (never ingest synthetic events).
const fixture = await query(
  sql(`
WITH sample AS (
  SELECT 'a' AS instance, 'completed' AS outcome, 1000 AS duration_ms UNION ALL
  SELECT 'a', 'failed', 3000 UNION ALL
  SELECT 'b', 'interrupted', 5000
)
SELECT uniqExact(instance) AS instances,
       count() AS uses,
       round(100.0 * countIf(outcome = 'completed') / nullIf(countIf(outcome IN ('completed', 'failed')), 0), 2) AS success_pct,
       quantile(0.5)(duration_ms) AS p50_ms,
       1.0 / nullIf(countIf(outcome = 'absent'), 0) AS no_denominator
FROM sample`),
);
assert.deepEqual(fixture.results, [[2, 3, 50, 3000, null]]);

const retentionFixture = await query(
  sql(
    retentionSummarySql(
      `
SELECT 'a' AS instance, 'chat' AS feature, toDate(now()) - INTERVAL 8 DAY AS cohort_day UNION ALL
SELECT 'b', 'chat', toDate(now()) - INTERVAL 2 DAY UNION ALL
SELECT 'c', 'chat', toDate(now()) - INTERVAL 8 DAY UNION ALL
SELECT 'd', 'chat', toDate(now()) - INTERVAL 1 DAY`,
      `
SELECT 'a' AS instance, 'chat' AS feature, [toDate(now()) - INTERVAL 7 DAY, toDate(now()) - INTERVAL 1 DAY] AS days UNION ALL
SELECT 'b', 'chat', [toDate(now()) - INTERVAL 1 DAY]`,
    ),
  ),
);
assert.deepEqual(retentionFixture.results, [["chat", 3, 2, 66.67, 2, 1, 50, 0, 0, null]]);
console.log("PASS read-only HogQL fixtures");

for (const spec of managedDashboards) {
  for (const item of spec.insights) {
    const result = await query(item.query.source);
    assert.ok(Array.isArray(result.results), `${spec.tag}/${item.slug}: query did not return results`);
    console.log(JSON.stringify({ validated: `${spec.tag}:${item.slug}`, rows: result.results.length }));
  }

  const dashboards = await api(`${base}dashboards/?limit=100`);
  let dashboard = dashboards.results.find(
    (item) => item.name === spec.name && item.tags?.includes(spec.tag),
  );
  if (!dashboard && !apply) {
    throw new Error(`Managed dashboard missing (${spec.name}); run with --apply to create it`);
  }
  if (!dashboard) {
    dashboard = await api(`${base}dashboards/`, {
      name: spec.name,
      description: spec.description,
      pinned: true,
      tags: [spec.tag],
    });
  }

  let details = await api(`${base}dashboards/${dashboard.id}/`);
  const saved = [];
  for (const [order, item] of spec.insights.entries()) {
    const itemTag = `${spec.tag}:${item.slug}`;
    let existing = details.tiles.find((tile) => tile.insight?.tags?.includes(itemTag))?.insight;
    if (!existing) {
      const matches = await api(`${base}insights/?search=${encodeURIComponent(item.name)}&limit=100`);
      existing = matches.results.find((candidate) => candidate.tags?.includes(itemTag));
    }
    const payload = {
      name: item.name,
      description: item.description,
      query: item.query,
      order,
      dashboards: [...new Set([...(existing?.dashboards || []), dashboard.id])],
      tags: [spec.tag, itemTag],
    };
    if (apply) {
      existing = await api(
        `${base}insights/${existing ? `${existing.id}/` : ""}`,
        payload,
        existing ? "PATCH" : "POST",
      );
    }
    if (!existing) {
      throw new Error(`Missing managed insight: ${itemTag}`);
    }
    saved.push({ slug: item.slug, id: existing.id, height: item.height });
    console.log(JSON.stringify({ synced: itemTag, id: existing.id }));
  }

  details = await api(`${base}dashboards/${dashboard.id}/`);
  for (const section of spec.sections) {
    const marker = `<!-- ${spec.tag}:${section.before} -->`;
    let tile = details.tiles.find((candidate) => candidate.text?.body?.includes(marker));
    if (!tile && apply) {
      tile = await api(`${base}dashboards/${dashboard.id}/create_text_tile/`, {
        body: `${section.body}\n\n${marker}`,
      });
    }
    if (tile) section.id = tile.id;
  }

  if (apply) {
    details = await api(`${base}dashboards/${dashboard.id}/`);
    let row = 0;
    const tiles = [];
    for (const item of saved) {
      const section = spec.sections.find((s) => s.before === item.slug);
      if (section?.id) {
        tiles.push({ id: section.id, layouts: { sm: { x: 0, y: row, w: 12, h: section.height } } });
        row += section.height;
      }
      const tile = details.tiles.find((t) => t.insight?.id === item.id);
      if (tile) {
        tiles.push({ id: tile.id, layouts: { sm: { x: 0, y: row, w: 12, h: item.height } } });
        row += item.height;
      }
    }
    await api(`${base}dashboards/${dashboard.id}/`, { tiles }, "PATCH");
  }

  console.log(
    JSON.stringify({
      dashboard: spec.name,
      tag: spec.tag,
      id: dashboard.id,
      url: `${origin}/project/${projectId}/dashboard/${dashboard.id}`,
      insights: saved.length,
    }),
  );
}
