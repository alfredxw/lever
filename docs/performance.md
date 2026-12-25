# 性能基线与发版回归守护

Lever 维护一套可复现的桌面/Web 性能基线，用于在每次新版本发布（`v*.*.*` Tag 与 Release 工作流）以及日常性能改动时自动复测，防止冷切换、滚动、并发流打字或首屏打包体积出现明显劣化。

## 文件位置

- 基线与阈值定义：[web/tests/perf/baseline.json](../web/tests/perf/baseline.json)
- 一键运行与门禁脚本：[web/tests/perf/check-perf.mjs](../web/tests/perf/check-perf.mjs)
- 判定逻辑与报告生成：[web/tests/perf/perf-gate.mjs](../web/tests/perf/perf-gate.mjs)
- 冷/热会话切换基准：[web/tests/perf/cold-switch-perf.spec.ts](../web/tests/perf/cold-switch-perf.spec.ts)
- 8 路并发实时流基准：[web/tests/perf/streaming-perf.spec.ts](../web/tests/perf/streaming-perf.spec.ts)
- 发版流水线集成：[.github/workflows/release.yml](../.github/workflows/release.yml)（`perf` Job 运行在 `ubuntu-24.04`，与 `build`、`checks` 并行运行，结果写入 Job Summary 并归档 `perf-report`）
- 常规检查集成：[.github/workflows/checks.yml](../.github/workflows/checks.yml)（构建 Web 产物后自动执行 `pnpm --dir web perf:bundle` 首屏体积与禁用模块校验）

## 测量维度与门禁策略

`pnpm --dir web perf:check`（或 `make perf`）按顺序执行三项检查：

1. **首屏资源与禁止提前打入的模块（跨环境强门禁）**
   - 统计 `web/dist/index.html` 引用的全部首屏 JS/CSS 字节数，相对基线 JS 增长 >5% 告警、>10% 失败（CSS >10% 告警、>20% 失败）。
   - 校验 `katex`、`SettingsPage`、`monaco`、`drawnix`、`pdfjs`、`recharts` 等重型按需模块未误打入首屏。
   - 在常规 CI（`Checks`）中通过 `pnpm --dir web perf:bundle` 秒级提前拦截，不必等到发版才发现。
2. **网络请求不变量（跨环境强门禁）**
   - 热回切同 Agent 会话不得重新拉取 session runs（`warmSameAgentSessionFetches <= 0`）。
   - 冷切换单次只拉取 1 次目标会话，不出现重复拉取放大；并发流切换保留会话不触发 `/api/overview` 刷屏。
3. **交互耗时与帧率回归（区分本地专用机与共享 CI 虚拟机）**
   - 自动识别当前环境 Profile（如 `local-macos-arm64`、`ci-linux-x64`），也可通过 `--profile <name>` 指定。
   - **本地严格模式（默认 `--timing-mode strict`）**：以对应已校准 Profile 的基线数值为基准，结合「百分比 + 绝对毫秒下限」容差触发 `WARN` / `FAIL`，适合在本地稳定硬件上精准捕捉性能回退。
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

# 直接使用 CI 产物中的 latest.json 校准指定 CI Profile（无需本地重跑）
pnpm --dir web perf:update -- --profile ci-macos-arm64 --from path/to/latest.json
```

每次更新会同步维护 `baseline.json` 中的 `history`（保留最近 12 次版本快照），便于按版本号追踪长期趋势。
