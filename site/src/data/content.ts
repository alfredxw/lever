export type Locale = "en" | "zh";

export type RuntimeId = "codex" | "claude" | "pi" | "antigravity" | "dsh" | "acp";

export interface ShowcaseTab {
  id: "topics" | "review" | "works" | "automations";
  label: string;
  caption: string;
  specs: { label: string; detail: string }[];
  imageAlt: string;
}

export interface ArchitectureChapter {
  index: string;
  title: string;
  summary: string;
  diagram: "idea" | "delegation";
  imageAlt: string;
  specs: { label: string; detail: string }[];
}

export interface CapabilityCell {
  icon: "accounts" | "worktree" | "devices" | "local";
  eyebrow: string;
  title: string;
  body: string;
}

export interface RuntimeCell {
  id: RuntimeId;
  name: string;
  protocol: string;
  capability: string;
  nativeResume: boolean;
}

export interface SiteCopy {
  lang: Locale;
  htmlLang: string;
  meta: {
    title: string;
    description: string;
    ogImage: string;
  };
  nav: {
    workbench: string;
    architecture: string;
    capabilities: string;
    install: string;
    download: string;
    github: string;
    switchLangLabel: string;
    switchLangShort: string;
    themeToggle: string;
  };
  hero: {
    badgeText: string;
    headlineLine1: string;
    headlineLine2: string;
    subtitle: string;
    primaryCtaDefault: string;
    primaryCtaMac: string;
    primaryCtaWin: string;
    primaryCtaIos: string;
    primaryCtaAndroid: string;
    secondaryCta: string;
    copiedCta: string;
    platformsPrefix: string;
    allReleases: string;
    heroImageAlt: string;
    runtimeCaption: string;
  };
  workbench: {
    eyebrow: string;
    title: string;
    subtitle: string;
    tabs: ShowcaseTab[];
  };
  architecture: {
    eyebrow: string;
    chapters: ArchitectureChapter[];
  };
  capabilities: {
    eyebrow: string;
    title: string;
    subtitle: string;
    cells: CapabilityCell[];
    runtimesLabel: string;
    runtimesSub: string;
    matrixLink: string;
    runtimes: RuntimeCell[];
  };
  quickStart: {
    eyebrow: string;
    title: string;
    subtitle: string;
    terminalLabel: string;
    copyBtn: string;
    copiedBtn: string;
    installHint: string;
    installPrompt: string;
    downloadHeading: string;
    platforms: {
      key: "macos" | "windows" | "ios" | "android" | "relay";
      name: string;
      spec: string;
      action: string;
    }[];
    footnoteUpdate: string;
    footnoteChecksums: string;
    footnoteSource: string;
  };
  footer: {
    tagline: string;
    links: { label: string; kind: "matrix" | "cli" | "plugins" | "security" | "releases" | "changelog" | "github" | "license" }[];
  };
}

export const SITE_COPY: Record<Locale, SiteCopy> = {
  en: {
    lang: "en",
    htmlLang: "en",
    meta: {
      title: "Lever — One Agent workbench to rule them all.",
      description:
        "One Agent workbench to rule them all, a natively concurrent multi-device architecture built to command legions, and a design philosophy to move the world.",
      ogImage: "og-en.png",
    },
    nav: {
      workbench: "Workbench",
      architecture: "Architecture",
      capabilities: "Capabilities",
      install: "Install",
      download: "Download",
      github: "GitHub",
      switchLangLabel: "切换到简体中文",
      switchLangShort: "中文",
      themeToggle: "Toggle color theme",
    },
    hero: {
      badgeText: "Open Source · Multi-Device · Local-First",
      headlineLine1: "One Agent workbench",
      headlineLine2: "to rule them all.",
      subtitle:
        "A natively concurrent multi-device architecture built to command legions, and a design philosophy to move the world — orchestrating Codex, Claude Code, Pi, Antigravity, DeepSeek Harness, and ACP across Desktop, Cloud Web, Mobile, and paired computers.",
      primaryCtaDefault: "Download Lever",
      primaryCtaMac: "Download for macOS",
      primaryCtaWin: "Download for Windows",
      primaryCtaIos: "Join the TestFlight beta",
      primaryCtaAndroid: "Download Android APK",
      secondaryCta: "Install via your Agent",
      copiedCta: "Install prompt copied",
      platformsPrefix: "Also for",
      allReleases: "All releases",
      heroImageAlt:
        "Lever desktop workbench running concurrent sessions with an inline Diff pane alongside the synced iOS companion app",
      runtimeCaption: "Reuses your existing local CLIs & subscriptions · Never touches global config",
    },
    workbench: {
      eyebrow: "Workbench",
      title: "Built to steer, verify, and ship.",
      subtitle:
        "Every surface lives side by side across Desktop, Cloud Web, iOS, Android, and paired computers—local-first and E2EE synced in real time.",
      tabs: [
        {
          id: "topics",
          label: "All Sessions",
          caption:
            "Manage every conversation in one unified All Sessions stream, open any session symmetrically in split panes, and triage cross-Agent approvals in the Master Pending Deck.",
          specs: [
            { label: "Steer, Queue & Native Fork", detail: "Guide turns in flight (Enter), queue follow-ups (⌘+Enter), or Fork a new session natively from any completed turn." },
            { label: "Master Pending Deck (⌘.)", detail: "Cross-Agent, cross-device approvals, questions, and patrol reports float above the Lever composer—with native inline notification actions." },
            { label: "Mobile & Cloud Web sync", detail: "Track Live Activities on iOS, approve runs, inspect diffs, and continue from Android or zero-install Cloud Web." },
          ],
          imageAlt: "Lever Agents view showing concurrent sessions, side Diff review, and paired iPhone companion",
        },
        {
          id: "review",
          label: "Review & Terminal",
          caption:
            "Send terminal output straight to chat, review strictly read-only Git diffs with line feedback, and inspect live web apps beside the session.",
          specs: [
            { label: "Terminal-to-Chat (⌘⇧L)", detail: "Select terminal output to quote or ask Agent to fix, capture cleaned logs, and work with OSC 133 blocks across Desktop, Web, and Mobile." },
            { label: "Read-only Diff & zero-write Git", detail: "Drag-select Diff lines back to the session; compressed turn snapshots live in local SQLite without writing refs into your Git repo." },
            { label: "Browser profiles & MCP control", detail: "Isolate login profiles, import system cookies, pick DOM elements, or enable Chrome DevTools, Playwright, and cua-driver MCP." },
          ],
          imageAlt: "Lever Built-in Review Workbench showing Workspace Browser element picker and inline Diff review",
        },
        {
          id: "works",
          label: "Works",
          caption:
            "Write standard Markdown notes and Drawnix whiteboards, unify GitHub, Lark & automation items, and dispatch safely to Agents.",
          specs: [
            { label: "Standard .md Notes & Drawnix", detail: "Single-track GFM Markdown editable in Obsidian, VS Code, or Git, with Drawnix boards, 3-way offline merge, and bidirectional @ session links." },
            { label: "Unified Board & AI Triage", detail: "Combine manual tasks, GitHub Issues/PRs, Lark Todos, and automation proposals with AI triage and snoozing." },
            { label: "Safe drag-to-queue dispatch", detail: "Drop cards onto Agents with default dispatch modes (implement, plan, or clarify) and 5-second undo (Z)." },
          ],
          imageAlt: "Lever Works view showing Kanban columns, GitHub sync, and drag-to-queue Agent bar",
        },
        {
          id: "automations",
          label: "Automations",
          caption:
            "Put recurring PR triage, mail/webhook handlers, and session watches on autopilot with cross-turn memory and quiet patrol filtering.",
          specs: [
            { label: "Schedules, Mail, Webhooks & Watch", detail: "Trigger Agents via cron schedules, IMAP Mail, custom Webhooks, or cross-channel session watches (lever watch)." },
            { label: "Cross-turn MEMORY.md & quiet runs", detail: "Persist per-automation memory across runs; quiet routine patrols stay in history without cluttering your Pending deck." },
            { label: "Actionable inbox & Codex import", detail: "Inspect PR diffs, continue any run in place, or preview and migrate Codex App schedules with one CLI command." },
          ],
          imageAlt: "Lever Automations view showing Morning PR & CI Triage runs, PR diff actions, and inline follow-up pane",
        },
      ],
    },
    architecture: {
      eyebrow: "Architecture",
      chapters: [
        {
          index: "01",
          title: "All Sessions in one stream. Any session in depth.",
          summary:
            "Stop stuffing unrelated tasks into one polluted thread—or splitting work across incompatible chat and topic modes. Every conversation is a first-class session in All Sessions, backed by a cross-Agent Master Pending Deck.",
          diagram: "idea",
          imageAlt:
            "Lever workflow model showing Persistent Agent, Unified All Sessions with Master Pending Deck, and Symmetric Split-Pane Sessions & Review",
          specs: [
            { label: "Unified All Sessions", detail: "Launch new sessions straight from the bottom composer and track branches, diff stats, and evidence pins with zero context bleed." },
            { label: "Symmetric split & native Fork", detail: "Dock All Sessions left or right, open any session symmetrically on the opposite pane, and Fork natively from any completed turn." },
            { label: "Master Agent Pending Deck", detail: "Cross-Agent approvals, questions, and alerts float above the Lever composer while background runs survive closes and updates." },
          ],
        },
        {
          index: "02",
          title: "Cross-provider, cross-model delegation.",
          summary:
            "Let Claude Code plan, Codex refactor in a worktree, Antigravity verify the browser UI, and Pi benchmark on a paired Mac Mini or SSH devbox—all coordinated in parallel with bounded permissions and automatic wakeup.",
          diagram: "delegation",
          imageAlt:
            "Lever cross-provider multi-Agent delegation showing Claude Code delegating to Codex, Antigravity, and Pi across worktrees and paired devices",
          specs: [
            { label: "Permission ceiling enforced", detail: "Subtasks inherit strict upper bounds from the parent and never escalate silently." },
            { label: "Worktrees & paired devices", detail: "Run in shared checkouts, isolated Git worktrees, or remote machines over LAN, SSH, Lever Cloud, or Blind Relay." },
            { label: "Multi-turn & auto-wake", detail: "Each collaborator retains context for follow-ups while waking the parent on completion." },
          ],
        },
      ],
    },
    capabilities: {
      eyebrow: "Engineered for Depth",
      title: "Local-first speed. Zero vendor lock-in.",
      subtitle:
        "Keep your existing subscriptions, switch models mid-flight, and connect every device with zero-knowledge encryption.",
      cells: [
        {
          icon: "accounts",
          eyebrow: "Multi-Runtime & MCP",
          title: "Multi-account, MCP Gateway & /compare",
          body: "Run personal and work accounts side by side, hot-switch runtimes with automatic handoff, manage external MCP servers in one OAuth-ready host gateway, /compare models, or resume Codex App & Claude Code sessions.",
        },
        {
          icon: "worktree",
          eyebrow: "Configure Once",
          title: "Persistent Scopes, worktrees & MEMORY.md",
          body: "Define multi-repo directories, reusable Git worktree groups, Skills, persistent Agent memory, auxiliary title models, and unified permission policies once—every new session starts isolated and ready.",
        },
        {
          icon: "devices",
          eyebrow: "Zero-Knowledge Sync",
          title: "LAN, SSH Devboxes, Lever Cloud & Blind Relay",
          body: "Connect iOS, Android, extra Macs, and SSH devboxes directly with zero servers, or use Lever Cloud (mtls-v1 / web-e2ee-v2), zero-install Cloud Web (app.lever.wang), self-hosted lever-relay, and Lark Bot / Larkx.",
        },
        {
          icon: "local",
          eyebrow: "Open & Transparent",
          title: "Local-First SQLite, Security Model & Plugins",
          body: "Data stays local in SQLite with provider-native sandboxes, read-only Git diffs, signed desktop delta auto-updates, and extensible ACP, source, channel, or sandboxed iframe UI plugins.",
        },
      ],
      runtimesLabel: "Native Runtime Protocols",
      runtimesSub: "No lowest-common-denominator hacks—every runtime declares its exact native capabilities.",
      matrixLink: "Full capability matrix",
      runtimes: [
        { id: "codex", name: "Codex", protocol: "app-server", capability: "Steer · Resume · Fork", nativeResume: true },
        { id: "claude", name: "Claude Code", protocol: "stream-json", capability: "Steer · Resume · Fork", nativeResume: true },
        { id: "pi", name: "Pi", protocol: "Native RPC", capability: "RPC Steer · Tree Fork", nativeResume: false },
        { id: "antigravity", name: "Antigravity", protocol: "agy / ACP", capability: "Steer 1.5+ · Fork", nativeResume: false },
        { id: "dsh", name: "DeepSeek", protocol: "Built-in ACP", capability: "Auto-detect · Queue", nativeResume: false },
        { id: "acp", name: "Custom ACP", protocol: "ACP v1", capability: "Any CLI or plugin", nativeResume: false },
      ],
    },
    quickStart: {
      eyebrow: "Get Started",
      title: "Up and running in two minutes.",
      subtitle:
        "Paste this prompt into Codex, Claude Code, Pi, or Antigravity to install Lever and optionally migrate existing projects & schedules—or download an installer below.",
      terminalLabel: "Paste into your current local Agent",
      copyBtn: "Copy prompt",
      copiedBtn: "Copied",
      installHint:
        "Installs Lever and verifies local CLIs first, then asks if you want to migrate existing projects & schedules (dry-run before any change).",
      installPrompt: `Install and set up Lever (https://github.com/alfredxw/lever) on this machine in two steps:

1. Install & launch: Check the README and GitHub Releases first. Install the desktop package for my OS if available; otherwise clone the repo, verify Go 1.27.3, Node.js 24, and pnpm 11, and build the Desktop app (\`make desktop\`, or \`make build\` for the Web UI). Launch Lever and confirm which local runtime CLIs (such as Codex, Claude Code, Pi, Antigravity, or DeepSeek Harness) are detected.
2. Optional migration (ask me first): Once Lever is running, ask if I also want to migrate existing projects and scheduled tasks from other local Agent apps (such as Codex App or Claude Code) into Lever; if I skip, stop there. If I confirm, scan and show me a migration plan first (mapping projects to Lever Agents with directory Scopes via \`agent create\`, and schedules to Automations via \`automations import-codex --dry-run\` for Codex App or \`automations create\` for other tools), and wait for my confirmation before creating anything or disabling the original schedules.`,
      downloadHeading: "Or download directly",
      platforms: [
        { key: "macos", name: "macOS", spec: "Apple Silicon (.dmg)", action: "Download" },
        { key: "windows", name: "Windows", spec: "x64 Installer (.exe)", action: "Download" },
        { key: "ios", name: "iOS", spec: "TestFlight", action: "Join beta" },
        { key: "android", name: "Android", spec: "Companion (.apk)", action: "Download" },
        { key: "relay", name: "Linux Relay", spec: "amd64 · arm64 · Compose", action: "Deploy kit" },
      ],
      footnoteUpdate: "Signed in-app delta auto-updates on macOS & Windows",
      footnoteChecksums: "SHA256SUMS",
      footnoteSource: "Build from source: make desktop",
    },
    footer: {
      tagline: "Multi-device Agent workbench · Apache License 2.0",
      links: [
        { label: "Runtimes", kind: "matrix" },
        { label: "CLI", kind: "cli" },
        { label: "Plugins", kind: "plugins" },
        { label: "Security", kind: "security" },
        { label: "Releases", kind: "releases" },
        { label: "Changelog", kind: "changelog" },
        { label: "GitHub", kind: "github" },
      ],
    },
  },

  zh: {
    lang: "zh",
    htmlLang: "zh-CN",
    meta: {
      title: "Lever — 号令群雄的 Agent 工作台",
      description:
        "号令群雄的 Agent 工作台，可驭千军万马的天然高并发多设备架构，撬动地球的设计思想。",
      ogImage: "og-zh.png",
    },
    nav: {
      workbench: "工作台",
      architecture: "架构",
      capabilities: "能力",
      install: "安装",
      download: "下载",
      github: "GitHub",
      switchLangLabel: "Switch to English",
      switchLangShort: "EN",
      themeToggle: "切换浅色/深色主题",
    },
    hero: {
      badgeText: "开源 · 多设备架构 · 本机优先",
      headlineLine1: "号令群雄的 Agent 工作台",
      headlineLine2: "撬动地球的设计思想。",
      subtitle:
        "可驭千军万马的天然高并发多设备架构——跨桌面端、Cloud Web、移动端与多台配对电脑，统一编排 Codex、Claude Code、Pi、Antigravity、DeepSeek Harness 与 ACP 运行时。",
      primaryCtaDefault: "下载 Lever",
      primaryCtaMac: "下载 macOS 版",
      primaryCtaWin: "下载 Windows 版",
      primaryCtaIos: "加入 TestFlight 测试",
      primaryCtaAndroid: "下载 Android APK",
      secondaryCta: "让现有 Agent 帮你装",
      copiedCta: "已复制安装提示词",
      platformsPrefix: "同时提供",
      allReleases: "全部版本",
      heroImageAlt:
        "Lever 桌面端并发会话与侧栏 Diff 审阅界面，以及右下角实时同步的 iPhone 移动端界面",
      runtimeCaption: "沿用本机已有 CLI 登录态与订阅额度 · 不修改全局配置",
    },
    workbench: {
      eyebrow: "工作台",
      title: "把推进、审阅与交付闭环在同一处。",
      subtitle: "桌面端、Cloud Web、iOS、Android 与多台配对电脑端到端实时协同，本机优先、全局掌控。",
      tabs: [
        {
          id: "topics",
          label: "全部会话",
          caption: "在统一「全部会话」中并发发起和总览任务，对称分栏深挖单会话，并在主 Agent 悬浮待处理叠卡集中拍板。",
          specs: [
            { label: "Steer、Queue 与原生 Fork", detail: "运行中按 Enter 实时纠偏，⌘+Enter 排队，或从任意已完成轮次原生分叉新会话。" },
            { label: "主 Agent 悬浮待处理（⌘.）", detail: "跨 Agent / 跨设备审批、提问与巡检提案汇聚于 Lever 对话上方叠卡，安全审批支持系统通知原生内联放行。" },
            { label: "移动端与 Cloud Web 协同", detail: "iOS 锁屏实时活动、Android 原生客户端与零安装 Cloud Web，离开工位也能随时接管。" },
          ],
          imageAlt: "Lever Agents 工作台：并发会话视图、右侧 Diff 审阅与同步的 iPhone 移动端",
        },
        {
          id: "review",
          label: "审阅与终端",
          caption: "划选终端输出直发对话修复、审阅严格只读的 Git Diff 划行反馈，并在工作区浏览器实时点选页面验收。",
          specs: [
            { label: "终端与对话双向联动（⌘⇧L）", detail: "划选输出一键引用或交给 Agent 修复，支持最近输出清洗截取、OSC 133 命令块及移动端远程终端发回草稿。" },
            { label: "只读 Diff 与无侵入轮次快照", detail: "拖选代码行直发审阅意见；轮次变更物化于本地 SQLite，不向用户 Git 仓库写入任何引用或对象。" },
            { label: "浏览器多 Profile 与 MCP 操控", detail: "工作区浏览器支持导入系统 Cookie 与拾取 DOM，并内置 Chrome DevTools / Playwright / cua-driver 标准 MCP。" },
          ],
          imageAlt: "Lever 内置审阅工作台：右侧工作区浏览器选中 DOM 元素与左侧会话及变更反馈",
        },
        {
          id: "works",
          label: "Works 看板",
          caption: "用标准 Markdown 笔记与 Drawnix 画板沉淀方案，统一汇总 GitHub、飞书待办与自动化提案，安全派发执行。",
          specs: [
            { label: "标准 .md 笔记 + Drawnix 画板", detail: "全端所见即所得编辑标准 Markdown（兼容 Obsidian / VS Code / Git），支持三方合并与会话双向 @ 关联。" },
            { label: "统一看板与 AI 分诊", detail: "自动汇总手工任务、GitHub Issues/PR、飞书待办与自动化提案，支持 AI 分诊与延后处理。" },
            { label: "安全派发与 5 秒撤回", detail: "将卡片拖给目标 Agent 即刻入队，支持默认派发模式（实现 / 方案 / 澄清）与按 Z 撤回。" },
          ],
          imageAlt: "Lever Works 看板视图：待办、排队、进行中与待验收列及顶部拖拽入队栏",
        },
        {
          id: "automations",
          label: "自动化",
          caption: "按定时、邮件、Webhook 或会话巡检主动唤醒 Agent，配合跨轮记忆与静默巡检降噪，产物一处收拢。",
          specs: [
            { label: "定时 · 邮件 · Webhook · Watch", detail: "覆盖定时巡检、IMAP 邮件、自定义 Webhook 与跨渠道持续会话盯盘（lever watch）。" },
            { label: "跨轮记忆与静默巡检降噪", detail: "每个自动化支持独立 MEMORY.md；静默完成的例行巡检不刷屏待处理，异常与提案即时浮出。" },
            { label: "产物收件箱与一键迁移", detail: "直出 PR 差异审阅入口并支持一键续聊，一行 CLI 即可预览迁移 Codex App 存量定时任务。" },
          ],
          imageAlt: "Lever 自动化界面：早间 PR 与 CI 巡检记录、PR 差异审阅入口及右侧详情续聊面板",
        },
      ],
    },
    architecture: {
      eyebrow: "核心架构",
      chapters: [
        {
          index: "01",
          title: "全部会话一处总览，独立会话对称深挖。",
          summary:
            "不再把主聊天与话题割裂成两套心智，也不再把无关任务塞进一条越聊越脏的长对话。每条会话都是一等公民，实时汇入「全部会话」，关键审批则汇聚在主 Agent 悬浮叠卡中。",
          diagram: "idea",
          imageAlt: "Lever 协作模型图：一次配置持久化 Agent、统一全部会话与主 Agent 待处理叠卡、对称左右分栏单会话与审阅工具",
          specs: [
            { label: "统一全部会话", detail: "底部直接发消息开启新会话，留在列表一眼掌握分支、变更统计与证据图钉，上下文互不污染。" },
            { label: "自由分栏与原生 Fork", detail: "「全部会话」可放左栏或右栏，点击卡片在对侧对称展开，任意已完成轮次支持原生分叉。" },
            { label: "主 Agent 悬浮待处理", detail: "跨 Agent 与多设备审批浮于 Lever 输入框上方，支持通知内联审批，关窗口或更新均不中断任务。" },
          ],
        },
        {
          index: "02",
          title: "跨 Provider、跨模型多 Agent 委派。",
          summary:
            "让 Claude Code 统筹、Codex 在独立 Worktree 写代码、Antigravity 验收页面、Pi 在局域网 Mac Mini 或 SSH 开发机跑基准——并行派单、权限自动封顶、完工自动唤醒汇总。",
          diagram: "delegation",
          imageAlt: "Lever 跨模型委派协作架构图：Claude Code 并行委派给 Codex、Antigravity 与配对 Mac Mini 上的 Pi",
          specs: [
            { label: "子任务权限自动封顶", detail: "协作者严格受限于发起方权限上限，敏感操作可在本机或手机就地审批。" },
            { label: "Worktree 与跨设备协同", detail: "支持共享代码目录、隔离 Worktree，以及经局域网、SSH、Lever Cloud 或零知识盲中继委派远程主机。" },
            { label: "保留上下文与自动唤醒", detail: "协作者保留独立多轮上下文可继续追问，完工自动唤醒主会话汇总。" },
          ],
        },
      ],
    },
    capabilities: {
      eyebrow: "工程深度",
      title: "本机优先的响应，零厂商绑定。",
      subtitle: "保留你已有的订阅与工作流，按需热切模型、扩展 MCP 与插件，并用零知识端到端加密打通所有设备。",
      cells: [
        {
          icon: "accounts",
          eyebrow: "多运行时与 MCP",
          title: "多账号并行、MCP 网关与 /compare",
          body: "同一 CLI 同时维护个人与工作账号，会话中途热切运行时自动交接；统一托管外部 MCP（支持 OAuth、本机导入与按 Agent 授权）；用 /compare 并发对比模型或续聊 Codex App / Claude Code 会话。",
        },
        {
          icon: "worktree",
          eyebrow: "一次配置",
          title: "持久化 Scope、Worktree 与 MEMORY.md",
          body: "按 Agent 沉淀多仓库目录、可复用 Git worktree、Skills、持久记忆、辅助起标题模型与通用权限策略，每次新建会话自动继承、隔离即跑。",
        },
        {
          icon: "devices",
          eyebrow: "零知识多端",
          title: "局域网、SSH 开发机、Lever Cloud 与盲中继",
          body: "免部署直连同 Wi-Fi 手机与 SSH 开发机（支持共享给同账号可信设备），或通过 Lever Cloud（mtls-v1 / web-e2ee-v2）、零安装 Cloud Web（app.lever.wang）、自建 lever-relay 与 Lark Bot / Larkx 随时接入。",
        },
        {
          icon: "local",
          eyebrow: "开源与透明边界",
          title: "Local-First SQLite、安全模型与插件",
          body: "数据保存在本机 SQLite，委托运行时原生沙箱与只读 Diff（见 SECURITY.md），桌面端支持签名增量热更新；开放插件清单支持自定义 ACP、外部数据源、消息渠道与隔离沙箱 UI 视图。",
        },
      ],
      runtimesLabel: "原生协议直连",
      runtimesSub: "优先原生协议接入，能力与边界如实声明，不拿取消重发冒充 Steer。",
      matrixLink: "查看完整能力差异表",
      runtimes: [
        { id: "codex", name: "Codex", protocol: "app-server", capability: "Steer · 续接 · Fork", nativeResume: true },
        { id: "claude", name: "Claude Code", protocol: "stream-json", capability: "安全点 · 续接 · Fork", nativeResume: true },
        { id: "pi", name: "Pi", protocol: "原生 RPC", capability: "RPC Steer · 树分叉", nativeResume: false },
        { id: "antigravity", name: "Antigravity", protocol: "agy / ACP", capability: "Steer 1.5+ · Fork", nativeResume: false },
        { id: "dsh", name: "DeepSeek", protocol: "内置 ACP", capability: "自动识别 · Queue", nativeResume: false },
        { id: "acp", name: "自定义 ACP", protocol: "ACP v1", capability: "任意 CLI 或插件包", nativeResume: false },
      ],
    },
    quickStart: {
      eyebrow: "快速开始",
      title: "两分钟启动，零痛点迁移。",
      subtitle:
        "把下方提示词贴给 Codex、Claude Code、Pi 或 Antigravity，一站完成安装并可选迁移已有项目与定时任务；也可在下方直接下载。",
      terminalLabel: "粘贴给你当前正在用的本机 Agent",
      copyBtn: "复制提示词",
      copiedBtn: "已复制",
      installHint:
        "先识别系统安装 Lever 并核对本机 CLI，再询问是否迁移已有项目与定时任务（改动前先预览确认）。",
      installPrompt: `帮我在这台电脑上安装并配置 Lever（https://github.com/alfredxw/lever），按下面两步推进：

1. 安装与启动：先查看仓库 README 和 GitHub Releases，如果已有适配当前系统的桌面安装包就直接下载安装；否则克隆仓库，检查 Go 1.27.3、Node.js 24 和 pnpm 11 后编译桌面应用（\`make desktop\`，或用 \`make build\` 构建 Web 版）。启动 Lever，并确认本机已登录的运行时 CLI（如 Codex、Claude Code、Pi、Antigravity、DeepSeek Harness）可以正常识别。
2. 可选迁移（先问我再执行）：Lever 启动就绪后，询问我是否需要把其他本机 Agent 应用（如 Codex App、Claude Code 等）里现有的项目（Projects）和定时任务一起迁移到 Lever；如果我选择跳过，直接结束即可。如果我确认迁移，先扫描并列出迁移清单（项目映射为带对应目录 Scope 的 Agent，定时任务映射为 Automations；Codex App 先用 \`automations import-codex --dry-run\` 预览），等我确认后再通过 Lever 本机 CLI（\`agent create\`、\`automations import-codex\` / \`automations create\`）执行；停用原应用定时任务前也先征得我确认。`,
      downloadHeading: "或直接下载安装包",
      platforms: [
        { key: "macos", name: "macOS", spec: "Apple Silicon (.dmg)", action: "下载" },
        { key: "windows", name: "Windows", spec: "x64 安装器 (.exe)", action: "下载" },
        { key: "ios", name: "iOS", spec: "TestFlight", action: "加入测试" },
        { key: "android", name: "Android", spec: "移动端 (.apk)", action: "下载" },
        { key: "relay", name: "Linux Relay", spec: "amd64 · arm64 · Compose", action: "部署包" },
      ],
      footnoteUpdate: "macOS 与 Windows 桌面端内置签名增量自动更新",
      footnoteChecksums: "SHA256SUMS 校验",
      footnoteSource: "源码构建：make desktop",
    },
    footer: {
      tagline: "多设备 Agent 工作台 · Apache License 2.0",
      links: [
        { label: "能力差异表", kind: "matrix" },
        { label: "CLI 命令", kind: "cli" },
        { label: "插件规范", kind: "plugins" },
        { label: "安全模型", kind: "security" },
        { label: "Releases", kind: "releases" },
        { label: "更新日志", kind: "changelog" },
        { label: "GitHub", kind: "github" },
      ],
    },
  },
};
