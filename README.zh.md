<div align="center">

<p>
  <img src="./desktop/build/icon.png" alt="Lever" width="112" height="112" />
</p>

<p><strong>号令群雄的 Agent 工作台，可驭千军万马的天然高并发多设备架构，撬动地球的设计思想</strong></p>

<p>
  跨桌面端、Cloud Web、移动端与多台配对电脑，统一编排 <strong>Codex</strong>、<strong>Claude Code</strong>、<strong>Pi</strong>、<strong>DeepSeek Harness</strong>、<strong>Antigravity</strong> 与 <strong>ACP</strong> 原生运行时。<br />
  以本机优先架构融合统一<strong>全部会话</strong>、主 Agent <strong>悬浮待处理</strong>、跨 Provider 多 Agent 委派、内置审阅与终端联动、托管 MCP 网关、Works 看板、自动化与零知识端到端多端协同。
</p>

<p>
  <a href="https://github.com/alfredxw/lever/releases"><img src="https://img.shields.io/github/v/release/alfredxw/lever?include_prereleases&style=flat&label=Release&color=18181b&labelColor=27272a" alt="最新版本" /></a>
  <a href="LICENCE"><img src="https://img.shields.io/badge/License-Apache%202.0-18181b?style=flat&labelColor=27272a" alt="Apache 2.0 许可证" /></a>
  <img src="https://img.shields.io/badge/App-Desktop%20%C2%B7%20Cloud%20Web%20%C2%B7%20Mobile-6366f1?style=flat&labelColor=27272a" alt="桌面端、Cloud Web 与移动端" />
  <img src="https://img.shields.io/badge/Protocols-Native%20CLIs%20%C2%B7%20ACP%20%C2%B7%20MCP-10b981?style=flat&labelColor=27272a" alt="原生 CLI、ACP 与 MCP" />
  <img src="https://img.shields.io/badge/Data-Local--First%20SQLite-f59e0b?style=flat&logo=sqlite&logoColor=white&labelColor=27272a" alt="本机优先 SQLite" />
</p>

<p>
  <a href="README.md">English</a> · <strong>简体中文</strong>
</p>

<p>
  <a href="#设计理念">设计理念</a> ·
  <a href="#特色功能">特色功能</a> ·
  <a href="#快速开始">快速开始</a> ·
  <a href="#支持的运行时">运行时</a> ·
  <a href="https://alfredxw.github.io/lever/zh/">官网</a>
</p>

</div>

![Lever Agents](./docs/images/agents.zh.png)

<details>
<summary>查看更多界面截图</summary>

### 工作

![Lever 工作](./docs/images/works.zh.png)

### 自动化

![Lever 自动化](./docs/images/automations.zh.png)

</details>

## 设计理念

早期的 AI 工具把我们训练成了「长对话」工作流：把所有新任务不断往同一条聊天里堆直到上下文变脏；要么就不停新开临时窗口，最后散落一地、失去全局视野。

今天 Agent 对意图的理解已经足够准确，大多数任务本身彼此独立——说清目标即可并发交付，只在需要纠偏、验收或拍板时介入。Lever 将对话与话题彻底统一为**「全部会话一处总览 + 独立会话对称深挖」**，并辅以跨 Agent 的**主 Agent 悬浮待处理叠卡**：

![Lever 协作模型：统一全部会话 + 主 Agent 悬浮待处理 = 高并发多端协作](./docs/images/idea.zh.png)

- **全部会话一处总览**：每个 Agent 默认打开**「全部会话」**实时卡片流，在底部输入框直接发消息即可开启新会话并留在列表查看进展、分支、变更统计与证据图钉——不再割裂「主聊天」与「话题」，上下文也互不污染。
- **独立会话对称深挖**：「全部会话」可自由摆放在左栏或右栏，点开任意卡片即在对侧分栏展开对称的独立标签页——拥有独立的运行时、模型、Worktree 目录组、消息队列，并支持从任意已完成回复原生分叉（**Fork**）。
- **主 Agent 悬浮待处理**：来自所有 Agent、全部 6 类运行时、自动化与配对设备的待审批、待提问、脚本决策与待分诊工单，统一汇聚在默认主 Agent **「Lever · 待处理」**的悬浮叠卡中，让你高并发推进时不漏掉任何关键拍板。

## 特色功能

### 统一全部会话与主待处理中枢

- **全部会话与自由左右分栏**：在**「全部会话」**底部直接发消息并发起多个任务，自由将全部会话放在左栏或右栏、对侧对称展开单会话，并与 **文件**、**变更（Diff）**、**终端**和**工作区浏览器**同屏配合；桌面端、Cloud Web、iOS 与 Android 全端体验一致。
- **Steer、Queue、暂停继续与原生分叉（Fork）**：运行中按 <kbd>Enter</kbd> 实时 **Steer** 纠偏，按 <kbd>⌘</kbd> / <kbd>Ctrl</kbd>+<kbd>Enter</kbd> **Queue** 排队后续指令；受支持的运行时可随时暂停并保留已生成内容继续；任意已完成回复均支持一键**从此处分叉新会话**（优先调用运行时原生分叉，顶部可折叠回看上游上下文）。
- **主 Agent「Lever」与悬浮待处理叠卡**：按 <kbd>⌘.</kbd> / <kbd>Ctrl+.</kbd> 或点击侧栏顶部 **「Lever · 待处理」**集中处理跨 Agent、跨设备事项。待处理卡片以叠堆悬浮在主对话输入框上方，严格区分「必须你拍板」与「异步确认与汇报」，支持 `J`/`K` 连续切换、就地铺平批量清理与撤销，或点击**「问 Lever」**带着上下文讨论；安全、简短的单步审批还可在桌面端与移动端系统通知中直接原生内联「允许 / 拒绝」。
- **后台独立运行不中断**：关闭桌面窗口或触发应用内重启更新均不中止运行中的任务，重新打开即可无缝接回实时输出、队列与待审批请求。

### 持久化 Agent、跨模型委派、MCP 网关与多 CLI

- **一次配置，随手开跑**：为每个 Agent 设好多仓库 **Scope**、可复用的 Git **worktree 目录组**、系统指令、**Skills**、持久记忆（`MEMORY.md`）与权限策略，新建会话自动继承。
- **跨 Provider、跨设备并行委派**：绑定不同运行时与模型（如 Codex、Claude Code、Antigravity、Pi、DeepSeek Harness、ACP）的 Agent 可以相互发现并**并行委派**子任务，支持共享当前目录、独立 Worktree 或已配对远程主机隔离执行。Lever 自动封顶子任务权限、保留协作者多轮上下文，并在子任务完工后自动唤醒主会话汇总。
- **MCP 宿主统一网关与辅助文本模型**：在 **插件 → MCP 服务器** 统一配置外部 MCP（支持浏览器 OAuth 授权、从本机 CLI 只读发现一键导入、工具级禁用/只读控制与按 Agent 作用域控制）；在 **设置 → 辅助模型** 配置轻量文本模型（支持 OpenAI 兼容、Anthropic 与本地 Ollama），统一为全部 6 类运行时自动起标题。
- **多账号并行、热切、`/compare` 与原生续聊**：同一 CLI 可同时维护个人与工作账号；会话中途切换运行时自动携带历史交接；用 `/compare` 同题并发对比多模型；在 **智能体 → 最近**可直接续聊本机 **Codex App** 与 **Claude Code** 原生会话。

### 内置审阅工作台与终端双向联动

- **工作区终端与对话双向语义联动**：在内置持久终端划选输出可一键**「引用到对话 / 交给 Agent 修复」**（<kbd>⌘⇧L</kbd> / <kbd>Ctrl+Shift+L</kbd>），一键截取清洗后的最近输出、`@` 引用活跃终端并被动识别 `OSC 133` 语义命令块；iOS 与 Android 远程终端同样支持一键发回原对话草稿。
- **严格只读 Diff 与无侵入轮次快照**：工作区 Diff 严格只读，拖选行号即可把划行意见直接发回原会话；轮次变更快照压缩物化在 Lever 本地 SQLite 中，**不向用户 Git 仓库写入任何引用或对象**。
- **工作区浏览器与浏览器 / 桌面操控**：桌面端内置工作区浏览器支持多 Profile 隔离、按域名从 Chrome/Firefox 等系统浏览器导入 Cookie、点选 DOM 元素与截图直插输入框；在 **设置 → 浏览器与桌面** 推荐通过 Playwright CLI 和官方扩展复用日常浏览器的登录态，也可选择独立 Playwright、Ego Lite、agent-browser 或 Chrome 远程调试。已有浏览器 MCP 配置继续可用。桌面操控使用 `cua-driver`。
- **25+ 文件预览与隔离源 HTML 预览**：原地编辑代码并预览图片、PDF、Mermaid、Office、SQLite、隔离源 HTML 与最大 200 MiB 视频附件。

### Works、自动化、飞书渠道与零知识多端协同

- **Works（标准 Markdown 笔记与统一工单看板）**：全端（桌面端、Cloud Web、iOS、Android）统一采用标准 YAML Frontmatter + GFM `.md` 单轨存储与所见即所得编辑（兼容 Obsidian、VS Code 与 Git 直接读写），支持 Drawnix 画板、行级三方合并离线编辑、与会话双向 `@` 关联及待办按需晋升。统一**看板**汇总手工任务、**GitHub Issue / PR**、**Lark Todos** 与自动化工作项，支持 AI 分诊、延后（Snooze）与 5 秒可撤回安全派发。
- **自动化与会话巡检（`lever watch`）**：按定时计划、**IMAP 邮件**、自定义 **Webhook** 或跨渠道会话巡检（`lever watch`）主动唤醒 Agent，支持每个自动化独立的跨轮 `MEMORY.md`。静默完成的常规巡检不再刷屏进入「待处理」，失败、待审批与明确提案仍会及时提醒。
- **飞书消息渠道**：内置 **Lark Bot**（CardKit 流式思考卡片、群聊会话路由与指定 Lever 话题绑定）及 **Larkx 个人渠道**（macOS / Linux，支持 4 种回复模式与高信号消息本地归档）。
- **零知识多设备协同（局域网 · SSH · Lever Cloud · 自建盲中继）**：
  - **免部署直连**：同 Wi-Fi 下通过二维码（TLS 1.3 证书钉扎）与 **iOS / Android** 或其他电脑**局域网直连**；直接通过 **SSH** 接入远端 Linux / macOS 开发机或 Devbox（**设置 → 远程与设备** 或 `lever remote ssh add`），自动部署并建立加密隧道，还可开启共享让同账号下的其他可信设备经本机安全访问。
  - **Lever Cloud 与零安装 Cloud Web**：支持 Apple / Google / GitHub / 邮箱验证码登录，经由客户端签名的 Ed25519 设备背书链与零知识盲中继建立端到端加密通道（原生端 `mtls-v1`、浏览器 `web-e2ee-v2`），提供 APNs / FCM 锁屏推送；在任意陌生电脑打开 [Cloud Web（`app.lever.wang`）](https://app.lever.wang) 即可扫码 7 天临时登录或关闭标签页即焚，并支持零知识浏览器 Web Push。
  - **自建零知识盲中继（`lever-relay`）**：一条 Docker Compose 即可拉起无状态盲中继（无账号/聊天数据库、自动生成 `relay.secret`、内置 Cloud Web 工作台、支持 ACME 自动证书或自签名 SPKI 指纹固定，以及可选无界面执行节点 `lever-node`）。
- **[远程桌面](docs/remote-desktop.md)** 支持从已配对的管理员设备查看或控制 Mac 与 Windows 电脑，切换显示器，将截屏添加到当前对话草稿。锁屏后可使用预先开启的系统登录。

## 快速开始

### 用提示词让 Agent 帮你安装与迁移（推荐）

如果你已经在用 Codex、Claude Code、Pi、Antigravity 等本机 Agent，推荐直接复制下面这一段提示词：它会**先完成安装与启动，再询问你是否需要顺手把其他应用里的项目（Projects）和定时任务迁移过来**（不想迁移可直接跳过；项目映射为带目录 **Scope** 的 Lever **Agent**，定时任务映射为 **Automations**）：

```text
帮我在这台电脑上安装并配置 Lever（https://github.com/alfredxw/lever），按下面两步推进：

1. 安装与启动：先查看仓库 README 和 GitHub Releases，如果已有适配当前系统的桌面安装包就直接下载安装；否则克隆仓库，检查 Go 1.27.3、Node.js 24 和 pnpm 11 后编译桌面应用（`make desktop`，或用 `make build` 构建 Web 版）。启动 Lever，并确认本机已登录的运行时 CLI（如 Codex、Claude Code、Pi、Antigravity、DeepSeek Harness）可以正常识别。
2. 可选迁移（先问我再执行）：Lever 启动就绪后，询问我是否需要把其他本机 Agent 应用（如 Codex App、Claude Code 等）里现有的项目（Projects）和定时任务一起迁移到 Lever；如果我选择跳过，直接结束即可。如果我确认迁移，先扫描并列出迁移清单（项目映射为带对应目录 Scope 的 Agent，定时任务映射为 Automations；Codex App 先用 `automations import-codex --dry-run` 预览），等我确认后再通过 Lever 本机 CLI（`agent create`、`automations import-codex` / `automations create`）执行；停用原应用定时任务前也先征得我确认。
```

### 手动下载安装包

iOS 通过下方 TestFlight 邀请安装测试版。其他平台可前往 [GitHub Releases](https://github.com/alfredxw/lever/releases/latest) 直接下载最新版本安装包（历史版本见 [Releases 列表](https://github.com/alfredxw/lever/releases)）：

| 平台 | 下载入口 | 安装方式 |
| :--- | :--- | :--- |
| **macOS（Apple Silicon）** | `lever-<version>-macos-arm64.dmg` | 打开 DMG，将 **Lever** 拖入「应用程序」。 |
| **Windows（x64）** | `lever-<version>-windows-amd64-setup.exe` | 运行安装程序。安装器未签名，可能出现 SmartScreen 提示。 |
| **iOS** | [加入 TestFlight 测试](https://testflight.apple.com/join/Jg2qQPQw) | 在 iPhone 上打开邀请链接，按提示安装 TestFlight，接受邀请并安装 Lever。 |
| **Android** | `lever-mobile-<version>-android.apk` | 安装 APK（内置离线演示模式），再通过局域网直连、Lever Cloud 或自建独立盲中继与电脑配对。 |
| **自托管盲中继（Linux）** | `lever-relay-<version>-linux-<arch>.tar.gz` + `lever-relay-deploy-<version>.tar.gz` | 按服务器架构选择 `amd64` 或 `arm64`（含无状态盲中继、内置零知识 Cloud Web 工作台与可选 `lever-node`），参考 [Relay 部署说明](deploy/relay/README.md)。 |

> [!TIP]
> - macOS 与 Windows 桌面端支持在 **设置 → 更新** 中基于 GitHub Releases 检查并自动更新，重启更新时可一键暂停运行中任务并在重启后自动续跑。每次发布均附带 `SHA256SUMS` 供校验文件完整性。
> - 原生 **iOS** 客户端（SwiftUI + Go Core，支持灵动岛、系统分享扩展与离线演示模式）的构建与 TestFlight 发布详见 [移动端说明](mobile/README.md)；免安装远程访问可直接打开 [Cloud Web（`app.lever.wang`）](https://app.lever.wang) 或自建 Relay 地址。

### 启动后三步上手

1. **连接 CLI**：通过左下角账号菜单或 <kbd>⌘,</kbd> / <kbd>Ctrl+,</kbd> 打开 **设置 → 运行时**，启用本机发现的 CLI，或点击 **添加连接** 配置多账号。
2. **配置 Agent**：新建专属项目 Agent，在 **Profile** 中设置 **Scope** 目录、Worktree 目录组、MCP 服务器与权限策略。
3. **高并发协作与多端配对**：在 **全部会话** 底部直接并发发起任务，在 **Lever · 待处理**（<kbd>⌘.</kbd> / <kbd>Ctrl+.</kbd>）集中拍板；如需跨设备协同，在左下角登录 **Lever Cloud** 或前往 **设置 → 远程与设备** 接入局域网手机、SSH 开发机或自建盲中继。

<details>
<summary><strong>或从源码构建（Web 版或其他平台）</strong></summary>

需要 Go `1.27.3`、Node.js `24`、pnpm `11`（`11.15.1`）以及至少一个已登录的本机运行时 CLI。

- **桌面端**：`make desktop && pnpm --dir desktop start`
- **Web 版**：`make build && ./bin/lever`（默认监听仅本机可访问的 `127.0.0.1:4778`）

Web 与桌面端共用同一本机数据目录（默认 `<系统用户配置目录>/Lever`，可通过 `--data-dir` 或 `LEVER_DATA_DIR` 指定）。

</details>

## 支持的运行时

Lever 直接编排本机已安装的 CLI 与 ACP 服务，沿用你原有的登录态与订阅额度，不修改全局 CLI 配置。

| 运行时 | 接入方式 | 核心特性 |
| :--- | :--- | :--- |
| **Codex** | 原生协议（`app-server`） | 多账号、Steer、暂停与继续、任意轮次原生 Fork、Skills、Fast 模式、Codex App 续聊 |
| **Claude Code** | 原生协议（`stream-json`） | 多账号、安全点 Steer、暂停与继续、原生 Fork、Skills、Fast 模式、常驻进程复用、桌面与 CLI 续聊 |
| **Pi** | 原生 RPC | 多账号、Steer、任意轮次原生树分叉 Fork、Skills、每轮授权的 Lever 与 MCP 工具 |
| **Antigravity** | 本机 `agy` 或托管 ACP | 本机 `agy acp` 1.5.0+ 支持 Steer、原生 Fork 与 Skills；托管连接按握手自动启用能力 |
| **DeepSeek Harness** | 内置 ACP（`dsh`） | 自动识别 CLI 与 macOS 桌面版 |
| **自定义 ACP** | 通用 ACP v1 | 任意 ACP 可执行命令与参数，或 `lever-plugin.json` 插件包 |

各运行时的详细能力对比见[运行时基础能力表](docs/provider-capabilities.md)。

> [!TIP]
> 除上述 6 个运行时外，Lever 还提供统一 **MCP 宿主网关**，并内置 **GitHub**、**Lark Todos**、**IMAP Mail**、**Lark Bot** 与 **Larkx 个人渠道**（支持 macOS 和 Linux），可在侧栏 **插件** 中统一管理，并支持从 Git 仓库或本地目录安装扩展插件。

## 更多文档与许可证

- [安全模型（英文）](SECURITY.md) — 信任边界、端到端加密（`mtls-v1` / `web-e2ee-v2`）、运行时沙箱与插件隔离
- [运行时能力对比](docs/provider-capabilities.md) — 各运行时 Steer、暂停继续、Fork、MCP 与 Skills 支持边界
- [CLI 命令说明](docs/cli.md) — 通过命令行管理运行、审批、队列、会话、笔记、巡检与远端节点
- [插件说明](docs/plugins.md) — 插件清单（`lever-plugin.json`）、运行时、来源、消息渠道与沙箱 UI 视图
- [移动端说明](mobile/README.md) — 局域网直连、Lever Cloud、独立盲中继与 iOS / Android 说明
- [Relay 部署说明](deploy/relay/README.md) — 自建零知识盲中继、Cloud Web 工作台、无界面执行节点与推送转发
- [更新日志](CHANGELOG.md) — 版本发布记录与主要变更

本项目采用 [Apache License 2.0](LICENCE) 开源。
