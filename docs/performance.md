# 性能基线与发版回归守护

Lever 维护一套可复现的桌面/Web 性能基线，用于在每次新版本发布（`v*.*.*` Tag 与 Release 工作流）以及日常性能改动时自动复测，防止冷切换、滚动、并发流打字或首屏打包体积出现明显劣化。

## 文件位置

- 基线与阈值定义：[web/tests/perf/baseline.json](../web/tests/perf/baseline.json)
- 一键运行与门禁脚本：[web/tests/perf/check-perf.mjs](../web/tests/perf/check-perf.mjs)
- 判定逻辑与报告生成：[web/tests/perf/perf-gate.mjs](../web/tests/perf/perf-gate.mjs)
- 冷/热会话切换基准：[web/tests/perf/cold-switch-perf.spec.ts](../web/tests/perf/cold-switch-perf.spec.ts)
- 8 路并发实时流基准：[web/tests/perf/streaming-perf.spec.ts](../web/tests/perf/streaming-perf.spec.ts)
- 发版流水线集成：[.github/workflows/release.yml](../.github/workflows/release.yml)（三阶段流水线均运行在 `ubuntu-24.04`：`perf-prepare` 预构建 `web/dist` 与测试二进制 → `perf-suite` 按 `cold1x` / `cold4x` / `streaming1x` 三路矩阵并行执行 → `perf` 合并汇总写入 Job Summary 并归档 `perf-report`，与 `web-assets` → `build` 及 `checks` 并行作为 `publish` 门禁；同时 `web-assets` 阶段也会执行 `pnpm --dir web perf:bundle`）
- 常规检查集成：[.github/workflows/checks.yml](../.github/workflows/checks.yml)（通过手动 `workflow_dispatch` 或由 `release.yml` 经 `workflow_call` 触发，构建 Web 产物后自动执行 `pnpm --dir web perf:bundle` 首屏体积与禁用模块校验）

## 测量维度与门禁策略

`pnpm --dir web perf:check`（或 `make perf`）按顺序执行三项检查：

1. **首屏资源与禁止提前打入的模块（跨环境强门禁）**
   - 统计 `web/dist/index.html` 引用的全部首屏 JS/CSS 字节数，相对基线 JS 增长 >5% 告警、>10% 失败（CSS >10% 告警、>20% 失败）。
   - 校验 `katex`、`SettingsPage`、`monaco`、`drawnix`、`pdfjs`、`recharts` 等重型按需模块未误打入首屏。
   - 在 `Checks` 与 `release.yml` 的 `web-assets` 阶段通过 `pnpm --dir web perf:bundle` 秒级提前拦截，不必等到完整浏览器基准跑完才发现。
2. **网络请求不变量（跨环境强门禁）**
   - 热回切同 Agent 会话不得重新拉取 session runs（`warmSameAgentSessionFetches <= 0`）。
   - 冷切换 `/api/sessions/*` 请求数受硬上限约束（基线单次切换为元数据 + runs 共 2 次请求；6 次同 Agent 冷切换 `coldSameAgentSessionFetches <= 18`，4 次跨 Agent 冷切换 `coldCrossAgentSessionFetches <= 12`），防止重复拉取放大；8 路并发流下回切保留会话总 `/api/*` HTTP 请求数 `<= 2`（`streamingSwitchingMaxHttpRequests <= 2`，防止 `/api/overview` 刷屏）。
3. **交互耗时与帧率回归（区分本地专用机与共享 CI 虚拟机）**
   - 自动识别当前环境 Profile（如 `local-macos-arm64`、`ci-linux-x64`），也可通过 `--profile <name>` 指定。
   - **本地严格模式（默认 `--timing-mode strict`）**：以对应已校准 Profile 的基线数值为基准，结合「百分比 + 绝对下限（毫秒或帧数）」容差触发 `WARN` / `FAIL`，适合在本地稳定硬件上精准捕捉性能回退。
   - **共享 CI 安全上限模式（`GITHUB_ACTIONS=true` 时默认 `--timing-mode ceilings`）**：仍强制执行首屏体积、网络请求不变量和灾难级绝对安全上限（`ceilings`），同时将相对基线的耗时变化以 `WARN` 形式写入 Job Summary 与 `perf-report` 产物，避免因多租户 CI 虚拟机的突发 CPU 抖动误杀发版；且每个 Playwright benchmark 在 CI 下默认自动重试 1 次（`--retries 1`）以吸收偶发浏览器调度抖动。

## 日常与发版使用方式

```bash
# 发版前本地完整构建并校验基线（含 1x + 4x CPU 冷切换与 8 路并发流）
make perf

# 仅执行首屏体积与禁用模块审计（毫秒级，无需浏览器）
pnpm --dir web perf:bundle

# 已构建 web/dist 后直接复测
pnpm --dir web perf:check

# 本地快速迭代（跳过 4x CPU 压测）
pnpm --dir web perf:check -- --quick

# 仅输出报告，不因超阈返回非零退出码
pnpm --dir web perf:check -- --report-only
```

## 更新或校准基线

当完成有明确收益的性能优化、有意引入新增首屏能力，或需要为新的 CI Runner 校准基线时：

```bash
# 本地重跑并更新当前 Profile 的 baseline.json（同时记录 history 快照）
pnpm --dir web perf:update

# 直接使用 CI 产物中的 latest.json 校准指定 CI Profile（无需本地重跑；相对路径基于 web/ 解析）
pnpm --dir web perf:update -- --profile ci-linux-x64 --from test-results-perf/latest.json
```

每次更新会同步维护 `baseline.json` 中的 `history`（按「版本 + Profile」去重并保留最近 12 条快照），便于按版本号追踪长期趋势。
