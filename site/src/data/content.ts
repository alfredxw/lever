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
        "One Agent workbench to rule them all, a natively concurrent multi-device architecture built to command agents, and a design philosophy to move the world.",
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
        "A natively concurrent multi-device architecture built to command agents, and a design philosophy to move the world — orchestrating Codex, Claude Code, Pi, Antigravity, DeepSeek Harness, and ACP across Desktop, Cloud Web, Mobile, and paired computers.",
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
          label: "Agents & Topics",
          caption:
            "Flow naturally in each Agent's canonical Main Chat, spin off parallel background Topics or /side branches, and triage cross-Agent approvals in the Master Floating Tasks Pad.",
          specs: [
            { label: "Canonical Chat, Topics & /side", detail: "Keep main context continuous with undoable resets, branch via /side anytime, and run heavy work in parallel worktree Topics." },
            { label: "Master Floating Tasks Pad (⌘.)", detail: "Cross-Agent, cross-device approvals, questions, and patrol proposals float above the Lever composer—with native inline notification actions." },
            { label: "Mobile & Cloud Web sync", detail: "Track Live Activities & bottom floating capsule on iOS/Android, inspect diffs, and continue from zero-install Cloud Web." },
          ],
          imageAlt: "Lever Agents workbench showing canonical chat, parallel Topics, live Diff review, 3-ring usage, and paired iPhone companion",
        },
        {
          id: "review",
          label: "Review & Browser",
          caption:
            "Inspect strictly read-only Git diffs, control live web previews and remote desktops beside chat, and share Terminal v3 sessions across devices.",
          specs: [
            { label: "Terminal v3 & Chat Linkage (⌘⇧L)", detail: "Multi-viewer observe/control sync across Desktop, Web & Mobile, one-click quote/fix selection, and OSC 133 command blocks." },
            { label: "Read-only Diff & PR/MR Watch", detail: "Drag-select Diff lines back to chat, track GitHub/GitLab checks in place, and store compressed turn snapshots cleanly in SQLite." },
            { label: "Live Browser & Remote Desktop", detail: "Isolated profiles, DOM picking, multi-box annotations, Ego Lite one-click setup, plus paired Mac/Windows remote desktop & browser takeover." },
          ],
          imageAlt: "Lever Built-in Review Workbench showing Web Studio chat with inline citations alongside live interactive Checkout preview",
        },
        {
          id: "works",
          label: "Works",
          caption:
            "Organize shared Projects with Requirements, Kanban Boards, Global Review, and standard Markdown notes synced across all your devices.",
          specs: [
            { label: "Project-Centered & Global Review", detail: "Group Requirements, Boards, and Notes under shared Projects with cross-device pinning/ordering and a Global Review decision ledger." },
            { label: "Standard .md Notes & Drawnix", detail: "Single-track GFM Markdown compatible with Obsidian, VS Code & Git, with Drawnix whiteboards, 3-way merge, and @ session links." },
            { label: "Plan-First Triage & Safe Dispatch", detail: "Unify GitHub Issues/PRs, Lark Todos, and automation proposals with plan-first triage, grouped dispatch, and 5-second undo." },
          ],
          imageAlt: "Lever project-centered Works view showing Focus sidebar, Project Board columns, Markdown notes, and cross-device priorities",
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
          title: "One canonical chat. Parallel topics in depth.",
          summary:
            "Keep day-to-day flow in one continuous Main Chat per Agent, branch tangents with /side anytime, and offload heavy work into parallel worktree Topics—while the Master Floating Tasks Pad keeps every approval in sight.",
          diagram: "idea",
          imageAlt:
            "Lever workflow model showing Persistent Agent, Canonical Main Chat with Parallel Topics and Master Floating Tasks Pad, and Split-Pane Review & Multi-Device Sync",
          specs: [
            { label: "Canonical Chat & /side", detail: "One clean main stream per Agent with undoable context resets and instant /side branches—zero accidental context bleed." },
            { label: "Parallel Topics & Native Fork", detail: "Run heavy tasks concurrently in isolated Git worktrees with independent runtimes, models, diff stats, and native Fork." },
            { label: "Master Floating Tasks Pad", detail: "Cross-Agent approvals, questions, and patrols float above the Lever composer while background runs survive closes and updates." },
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
          eyebrow: "Multi-Runtime & Progressive MCP",
          title: "Multi-account, Progressive MCP & Marketplace",
          body: "Run personal and work accounts side by side with quota-limit switching, manage MCP servers with on-demand progressive discovery, and discover signed plugins in the Plugin Marketplace.",
        },
        {
          icon: "worktree",
          eyebrow: "Configure Once",
          title: "Projects, Worktrees, Sub-models & MEMORY.md",
          body: "Define shared Projects, reusable Git worktrees, per-Agent subagent models, Skills, persistent memory, and strict permission ceilings once—every chat and Topic inherits them ready.",
        },
        {
          icon: "devices",
          eyebrow: "Zero-Knowledge Sync",
          title: "LAN, SSH Wake, Lever Cloud & 1-Click Relay",
          body: "Connect iOS, Android, and SSH devboxes directly with LAN upgrades & Wake-on-SSH, use Lever Cloud (Free soft-throttle / unmetered Pro & Max + referrals), or 1-click SSH deploy your own Blind Relay.",
        },
        {
          icon: "local",
          eyebrow: "Hardened & Local-First",
          title: "Encrypted Vault, Non-Extractable Keys & Plugins",
          body: "Host secrets stay encrypted in local Vaults, Cloud Web keys remain non-extractable in IndexedDB, diffs stay strictly read-only, and plugin views can pin right onto your workspace toolbar.",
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
        { id: "dsh", name: "DeepSeek", protocol: "Built-in ACP", capability: "Steer · Presets · Vision", nativeResume: false },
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
          label: "智能体与话题",
          caption: "在每个 Agent 的单一主对话中连续推进，耗时任务分流至并行后台话题或 /side 分支，并在主 Agent 悬浮待办卡集中拍板。",
          specs: [
            { label: "单一主对话、并行话题与 /side", detail: "主对话保持连贯并支持可撤回上下文重置，随时 /side 旁路分叉，重任务在独立 Worktree 话题并行。" },
            { label: "主 Agent 悬浮待办卡（⌘.）", detail: "跨 Agent / 多设备审批、提问与巡检提案随时悬浮展开，安全单步审批支持系统通知原生内联放行。" },
            { label: "移动端与 Cloud Web 协同", detail: "iOS 锁屏实时活动与底部悬浮胶囊、Android 原生端及零安装 Cloud Web，离开工位也能随时接管。" },
          ],
          imageAlt: "Lever 智能体工作台：单一主对话、并行后台话题、右侧 Diff 审阅、三环用量与同步的 iPhone 移动端",
        },
        {
          id: "review",
          label: "审阅与浏览器",
          caption: "在会话旁直接审阅严格只读 Diff、预览点选本地页面、接管远程桌面与浏览器，并与多端共享终端 v3。",
          specs: [
            { label: "终端 v3 多端协同与联动（⌘⇧L）", detail: "桌面、Web 与移动端实时同步观看/接管同一终端，划选输出一键引用修复，支持 OSC 133 命令块。" },
            { label: "只读 Diff 与 PR/MR 交付盯盘", detail: "拖选代码行直发意见，就地查看 GitHub/GitLab 检查项；轮次快照存于 SQLite，不写入用户 Git 仓库。" },
            { label: "实时浏览器与远程桌面接管", detail: "多 Profile、DOM 点选、多处标注与 Ego Lite 一键安装，并支持跨端操控 Mac/Windows 远程桌面与浏览器。" },
          ],
          imageAlt: "Lever 内置审阅工作台：Web Studio 对话含代码引用，右侧同步展示实时交互页面预览",
        },
        {
          id: "works",
          label: "Works 项目",
          caption: "围绕共享项目组织需求列表、看板、全局回顾与标准 Markdown 笔记，跨端置顶排序并安全派发执行。",
          specs: [
            { label: "项目制视图与全局回顾", detail: "按共享项目聚合需求列表、看板与文档，支持跨端置顶排序与全局交付/决策审计记录。" },
            { label: "标准 .md 笔记 + Drawnix 画板", detail: "全端所见即所得编辑标准 Markdown（兼容 Obsidian / VS Code / Git），支持三方合并与会话双向 @ 关联。" },
            { label: "方案先行分诊与安全派发", detail: "统一汇总 GitHub Issues/PR、飞书待办与自动化提案，支持方案先行分诊、分组派发与 5 秒撤回。" },
          ],
          imageAlt: "Lever 项目制 Works 界面：左侧聚焦与项目树导航、项目看板列与跨端优先级管理",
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
          title: "单一主对话收口，后台话题并行深挖。",
          summary:
            "每个 Agent 保留一条连贯的主对话承接日常推进，随时用 /side 拉起旁路分支，耗时任务在独立 Worktree 后台话题并行执行，关键审批汇聚在主 Agent 悬浮待办卡中。",
          diagram: "idea",
          imageAlt: "Lever 协作模型图：持久化 Agent、单一主对话与并行后台话题及主 Agent 悬浮待办卡、审阅工作台与多端同步",
          specs: [
            { label: "单一主对话与 /side 分支", detail: "一条干净主线承接持续沟通，支持可撤回上下文重置与随时 /side 旁路深挖，互不污染。" },
            { label: "并行话题与原生 Fork", detail: "重任务在隔离 Git Worktree 中并发运行，独立运行时、模型与变更统计，支持任意轮次原生分叉。" },
            { label: "主 Agent 悬浮待办卡", detail: "跨 Agent 与多设备审批随时在 Lever 悬浮展开，支持通知内联放行，关窗口或更新不中断任务。" },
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
          eyebrow: "多运行时与渐进式 MCP",
          title: "多账号切换、渐进式 MCP 与插件市场",
          body: "同一 CLI 多账号并行且支持额度超限切换，托管 MCP 支持按需渐进式加载大幅节省上下文，并在插件市场一键安装验签扩展。",
        },
        {
          icon: "worktree",
          eyebrow: "一次配置",
          title: "共享项目、Worktree、子模型与 MEMORY.md",
          body: "一次配好共享项目、可复用 Git worktree、独立子 Agent 模型、Skills、持久记忆与权限天花板，所有主对话与话题自动继承。",
        },
        {
          icon: "devices",
          eyebrow: "零知识多端",
          title: "局域网直连、SSH 唤醒、Cloud 与一键盲中继",
          body: "局域网线索自动升级直连、SSH 节点离线唤醒，或用 Lever Cloud（Free 软限速保底 / Pro & Max 不限流量 + 双向邀请）与桌面端一键 SSH 部署盲中继。",
        },
        {
          icon: "local",
          eyebrow: "安全加固与本机优先",
          title: "Vault 凭据库、不可导出密钥与工具栏插件",
          body: "宿主机凭据加密存入本地 Vault，Cloud Web 私钥不可导出，Diff 严格只读，桌面端增量热更新，并支持将插件视图固定到工作区工具栏。",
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
        { id: "dsh", name: "DeepSeek", protocol: "内置 ACP", capability: "Steer · 预设 · 图片", nativeResume: false },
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
