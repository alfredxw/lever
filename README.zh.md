<div align="center">

<p>
  <img src="./desktop/build/icon.png" alt="Lever" width="112" height="112" />
</p>

<p><strong>号令群雄的 Agent 工作台，可驭千军万马的天然高并发多设备架构，撬动地球的设计思想</strong></p>

<p>
  跨桌面端、Web、移动端与多台配对电脑，统一编排 <strong>Codex</strong>、<strong>Claude Code</strong>、<strong>Pi</strong>、<strong>DeepSeek Harness</strong>、<strong>Antigravity</strong> 与 <strong>ACP</strong> 原生运行时。<br />
  以本机优先架构融合并行 Topic、跨 Provider 多 Agent 委派协作、内置审阅工具、Works 看板与自动化。
</p>

<p>
  <a href="https://github.com/alfredxw/lever/releases"><img src="https://img.shields.io/github/v/release/alfredxw/lever?include_prereleases&style=flat&label=Release&color=18181b&labelColor=27272a" alt="最新版本" /></a>
  <a href="LICENCE"><img src="https://img.shields.io/badge/License-Apache%202.0-18181b?style=flat&labelColor=27272a" alt="Apache 2.0 许可证" /></a>
  <img src="https://img.shields.io/badge/App-Desktop%20%C2%B7%20Web%20%C2%B7%20Mobile-6366f1?style=flat&labelColor=27272a" alt="桌面端、Web 端与移动端" />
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
  <a href="#支持的运行时">运行时</a>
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

早期的 AI 工具把我们训练成了「长对话」工作流：先铺垫背景，等一段不完整的回复，再追问纠偏三四轮，所有新任务不断往同一条聊天里堆；要么就不停新开临时窗口，最后散落一地、找不到上下文。

今天 Agent 对意图的理解已经足够准确，大多数任务本身彼此独立——说清目标即可交付执行，只在需要时深入追问或验收结果。因此，Lever 把默认交互从**「连续对话为主」**转向**「独立话题为主、连续对话为辅」**：

![Lever 协作模型：Topic 间弱联系 + Topic 内强连续 = 高并发协作](./docs/images/idea.zh.png)

- **Topic 间弱联系**：所有 Topic 共享同一个 Agent 的配置，并以实时摘要呈现在同一条 Chat 时间线上，一眼掌握全局进展，却不会互相污染上下文或彼此阻塞。
- **Topic 内强连续**：需要反复打磨时，点开摘要即可在侧栏进入专属会话——拥有独立的运行时、模型、Worktree 目录组、草稿与消息队列。
- **天生高并发**：同一个 Agent 下同时推进主聊天与多条并行 Topic，并在旁边直接审阅文件、Diff、终端与网页预览。

## 特色功能

### 并行 Topic 与实时掌控

- **主聊天 + 并行 Topic 混合时间线**：需要连续探索时在主聊天对话，遇到独立任务随时发成 **Topic** 并行推进。
- **Steer、Queue、暂停与继续**：运行中可用 **Steer**（<kbd>Enter</kbd>）实时纠偏，或用 **Queue**（<kbd>⌘</kbd> / <kbd>Ctrl</kbd>+<kbd>Enter</kbd>）排队后续指令并支持一键转成独立 Topic；受支持的运行时还可随时暂停与继续，保留已生成内容。
- **后台独立运行不中断**：每轮由独立进程承载，关闭桌面窗口不会中止运行中的 Agent，重新打开即可接回实时输出与待审批请求。

### 持久化 Agent、跨模型委派协作与多 CLI

- **一次配置，随手开跑**：为每个 Agent 设好多仓库 **Scope**、可复用的 Git **worktree 目录组**、系统指令、**Skills** 与权限策略，新建 Topic 自动继承。
- **跨 Provider、跨模型多 Agent 委派**：绑定不同运行时与模型（如 Codex、Claude Code、Antigravity、Pi、ACP）的 Agent 可以相互发现并**并行委派**子任务，既可共享当前代码目录紧密协作，也可在独立 Worktree 或已配对远程电脑上分头执行。Lever 自动约束子任务权限上限、保留协作者多轮上下文，并在子任务完成后自动唤醒主会话汇总结果。
- **多账号并行与跨运行时热切**：同一 CLI 可同时维护个人与工作账号；会话中途切换运行时时，Lever 会自动携带历史平滑交接。
- **多模型对比与原生续聊**：用 `/compare` 将同一提示词同时发给多位不同模型或运行时的 Agent 横向对比；在 **Agents → 最近**可直接续聊本机 **Codex App** 与 **Claude Code** 会话。

### 内置审阅与验收工作台

- **工作区浏览器（桌面端）**：在对话旁预览本机开发服务或网页，点击**选择元素**即可把 DOM 选择器与可见文本直接引用进输入框，一键附带截图，并按 Agent 隔离登录态。
- **文件、Diff 与持久终端**：原地编辑代码并预览 25+ 种常见格式（图片、PDF、Mermaid、Office、HTML、SQLite 等）；在 **Diff** 中拖选行号即可把划行反馈发回原 Topic；支持持久本机终端与按 Agent 记忆的分栏布局。

### Works、自动化与多端协作

- **Works（笔记与看板）**：用块**笔记**记录想法（支持内嵌待办、Markdown 原地编辑与 Drawnix 画板），在 **Board** 看板统一管理，并自动同步 **GitHub Issue / PR** 与 **Lark Todos** 一键派发。
- **自动化**：按定时计划、**IMAP 邮件**或自定义 **Webhook** 主动触发 Agent，结果自动进入新 Topic、原 Chat 或看板工作项。
- **消息渠道与多设备协同**：支持通过 **Lark Bot** 与 **Larkx** 在飞书直接调用 Agent，也可将 **Android**、**iOS** 或另一台电脑经局域网直连、**Lever Cloud** 或自建**零知识盲中继（`lever-relay`）**配对，离开工位也能随时跟进进度、审批请求与继续对话。

## 快速开始

### 用提示词让 Agent 帮你安装与迁移（推荐）

如果你已经在用 Codex、Claude Code、Pi、Antigravity 等本机 Agent，推荐直接复制下面这一段提示词：它会**先完成安装与启动，再询问你是否需要顺手把其他应用里的项目（Projects）和定时任务迁移过来**（不想迁移可直接跳过；项目映射为带目录 **Scope** 的 Lever **Agent**，定时任务映射为 **Automations**）：

```text
帮我在这台电脑上安装并配置 Lever（https://github.com/alfredxw/lever），按下面两步推进：

1. 安装与启动：先查看仓库 README 和 GitHub Releases，如果已有适配当前系统的桌面安装包就直接下载安装；否则克隆仓库，检查 Go 1.27.3、Node.js 24 和 pnpm 11 后编译桌面应用（`make desktop`，或用 `make build` 构建 Web 版）。启动 Lever，并确认本机已登录的运行时 CLI（如 Codex、Claude Code、Pi、Antigravity、DeepSeek Harness）可以正常识别。
2. 可选迁移（先问我再执行）：Lever 启动就绪后，询问我是否需要把其他本机 Agent 应用（如 Codex App、Claude Code 等）里现有的项目（Projects）和定时任务一起迁移到 Lever；如果我选择跳过，直接结束即可。如果我确认迁移，先扫描并列出迁移清单（项目映射为带对应目录 Scope 的 Agent，定时任务映射为 Automations；Codex App 先用 `automations import-codex --dry-run` 预览），等我确认后再通过 Lever 本机 CLI（`agent create`、`automations import-codex` / `automations create`）执行；停用原应用定时任务前也先征得我确认。
```

### 手动下载安装包

也可以前往 [GitHub Releases](https://github.com/alfredxw/lever/releases/latest) 直接下载最新版本安装包（历史版本见 [Releases 列表](https://github.com/alfredxw/lever/releases)）：

| 平台 | 发布包 | 安装方式 |
| :--- | :--- | :--- |
| **macOS（Apple Silicon）** | `lever-<version>-macos-arm64.dmg` | 打开 DMG，将 **Lever** 拖入「应用程序」。 |
| **Windows（x64）** | `lever-<version>-windows-amd64-setup.exe` | 运行安装程序。安装器未签名，可能出现 SmartScreen 提示。 |
| **Android** | `lever-mobile-<version>-android.apk` | 安装 APK 后，通过局域网直连、Lever Cloud 或自建独立盲中继（Relay）与电脑配对。 |
| **自托管盲中继（Linux）** | `lever-relay-<version>-linux-<arch>.tar.gz` + `lever-relay-deploy-<version>.tar.gz` | 按服务器架构选择 `amd64` 或 `arm64`（含零知识盲中继、内置 Cloud Web 工作台与可选 `lever-node`），参考 [Relay 部署说明](deploy/relay/README.md)。 |

> [!TIP]
> macOS 与 Windows 桌面端支持在 **设置 → 更新** 中基于 GitHub Releases 检查并自动更新。每次发布均附带 `SHA256SUMS` 供校验文件完整性。

### 启动后三步上手

1. **连接 CLI**：打开 **设置 → 运行时**，启用本机发现的 CLI，或点击 **添加连接** 配置多账号。
2. **配置 Agent**：直接使用默认 **Lever** 或新建专属 Agent，在 **Profile** 中设置 **Scope** 目录与权限。
3. **高并发协作**：日常在主聊天沟通，遇到独立任务随时发成 **Topic** 并行推进，旁边随时打开 **Files**、**Diff**、**Terminal** 与**工作区浏览器**验收。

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
| **Codex** | 原生协议（`app-server`） | 多账号、Steer、暂停与继续、Skills、Fast 模式、Codex App 续聊 |
| **Claude Code** | 原生协议（`stream-json`） | 多账号、Steer、暂停与继续、Skills、Fast 模式、桌面与 CLI 续聊 |
| **Pi** | 原生 RPC | 多账号、Steer、Skills、每轮授权的 Lever 工具 |
| **Antigravity** | 本机 `agy` 或托管 ACP | 本机 `agy acp` 1.5.0+ 支持 Steer；托管连接按握手自动启用能力 |
| **DeepSeek Harness** | 内置 ACP（`dsh`） | 自动识别 CLI 与 macOS 桌面版 |
| **自定义 ACP** | 通用 ACP v1 | 任意 ACP 可执行命令与参数，或 `lever-plugin.json` 插件包 |

各运行时的详细能力对比见[运行时基础能力表](docs/provider-capabilities.md)。

> [!TIP]
> 除上述 6 个运行时外，Lever 还内置 **GitHub**、**Lark Todos**、**IMAP Mail**、**Lark Bot** 与 **Larkx 个人渠道**（支持 macOS 和 Linux），可在侧栏 **插件** 中统一管理，并支持从 Git 仓库或本地目录安装扩展插件。

## 更多文档与许可证

- [插件说明](docs/plugins.md) — 插件清单（`lever-plugin.json`）、运行时、来源与消息渠道
- [移动端说明](mobile/README.md) — 局域网直连、Lever Cloud、独立盲中继与 iOS / Android 说明
- [Relay 部署说明](deploy/relay/README.md) — 自建零知识盲中继、Cloud Web 工作台、无界面执行节点与推送转发
- [更新日志](CHANGELOG.md) — 版本发布记录与主要变更

本项目采用 [Apache License 2.0](LICENCE) 开源。
