<div align="center">

<p>
  <img src="./desktop/build/icon.png" alt="Lever" width="112" height="112" />
</p>

<p><strong>One Agent workbench to rule them all, a natively concurrent multi-device architecture built to command legions, and a design philosophy to move the world.</strong></p>

<p>
  Orchestrate native <strong>Codex</strong>, <strong>Claude Code</strong>, <strong>Pi</strong>, <strong>DeepSeek Harness</strong>, <strong>Antigravity</strong>, and <strong>ACP</strong> CLIs across Desktop, Cloud Web, Mobile, and paired computers.<br />
  Combine unified <strong>All Sessions</strong>, a cross-Agent <strong>Pending</strong> deck, cross-provider delegation, built-in review &amp; terminal linkage, MCP gateway, Works, Automations, and zero-knowledge E2EE sync — local-first, without vendor lock-in.
</p>

<p>
  <a href="https://github.com/alfredxw/lever/releases"><img src="https://img.shields.io/github/v/release/alfredxw/lever?include_prereleases&style=flat&label=Release&color=18181b&labelColor=27272a" alt="Latest Release" /></a>
  <a href="LICENCE"><img src="https://img.shields.io/badge/License-Apache%202.0-18181b?style=flat&labelColor=27272a" alt="Apache 2.0 License" /></a>
  <img src="https://img.shields.io/badge/App-Desktop%20%C2%B7%20Cloud%20Web%20%C2%B7%20Mobile-6366f1?style=flat&labelColor=27272a" alt="Desktop, Cloud Web, and Mobile" />
  <img src="https://img.shields.io/badge/Protocols-Native%20CLIs%20%C2%B7%20ACP%20%C2%B7%20MCP-10b981?style=flat&labelColor=27272a" alt="Native CLIs, ACP, and MCP" />
  <img src="https://img.shields.io/badge/Data-Local--First%20SQLite-f59e0b?style=flat&logo=sqlite&logoColor=white&labelColor=27272a" alt="Local-First SQLite" />
</p>

<p>
  <strong>English</strong> · <a href="README.zh.md">简体中文</a>
</p>

<p>
  <a href="#the-idea">The Idea</a> ·
  <a href="#highlights">Highlights</a> ·
  <a href="#quick-start">Quick Start</a> ·
  <a href="#supported-runtimes">Runtimes</a> ·
  <a href="https://alfredxw.github.io/lever/">Website</a>
</p>

</div>

![Lever Agents](./docs/images/agents.png)

<details>
<summary>View more screenshots</summary>

### Works

![Lever Works](./docs/images/works.png)

### Automations

![Lever Automations](./docs/images/automations.png)

</details>

## The Idea

Early AI tools trained us to work in long, linear chats: pile every new task onto the same thread until context rots, or scatter work across dozens of disposable windows that quickly become impossible to track.

Modern Agents understand intent well enough that most tasks are independent units of work—state a clear goal, let the Agent execute in parallel, and step in only when you need to steer, verify, or decide. Lever unifies every conversation into one consistent **All Sessions + symmetric single-session** model, paired with a cross-Agent **Master Pending Deck**:

![Lever workflow model: Unified All Sessions + Master Pending Deck = High concurrency](./docs/images/idea.png)

- **All Sessions in one live stream:** Every Agent opens to **All Sessions**, where you launch new sessions straight from the bottom composer and watch live progress, branches, diff stats, and evidence pins in one place—without splitting "main chat" from "topics" or bleeding context between tasks.
- **Symmetric depth per session:** Place **All Sessions** in either the left or right pane; clicking any card opens it symmetrically in the opposite pane as a full session tab with its own runtime, model, worktree group, queue, and native **Fork** from any completed turn.
- **One Master Agent Pending deck:** Approvals, questions, script confirmations, automation alerts, and Works triage from all Agents, runtimes, and paired devices converge in the default **Lever** Master Agent as a floating decision deck above the composer—so nothing blocks silently while you work in parallel.

## Highlights

### Unified Parallel Sessions and Master Pending Deck

- **All Sessions & flexible split panes:** Launch concurrent sessions from the bottom of **All Sessions** and stay in the overview stream, or open individual sessions side by side with **Files**, **Diff**, **Terminal**, and **Browser** across Desktop, Cloud Web, iOS, and Android.
- **Steer, Queue, Pause, Resume, and Native Fork:** Guide an active turn in flight (<kbd>Enter</kbd>), queue follow-ups (<kbd>⌘</kbd> / <kbd>Ctrl</kbd>+<kbd>Enter</kbd>), pause and resume replies without losing generated output, or **Fork** a new session with inherited context from any completed turn (using native runtime forks where supported).
- **Master Agent `Lever` & floating Pending deck:** Press <kbd>⌘.</kbd> / <kbd>Ctrl+.</kbd> or select **Lever · Pending** at the top of the sidebar to triage cross-Agent, cross-device items without leaving conversation. Blocking approvals/questions stay protected from bulk cleanup while async reports can be expanded in place, batch-cleared with undo, or discussed via **Ask Lever**. Safe single-step approvals also support native inline **Allow / Deny** directly in desktop and mobile notifications.
- **Uninterrupted background runs:** Closing the desktop window or triggering an in-app update does not lose active runs—reopen Lever to reconnect to live output, queues, and pending approvals.

### Persistent Agents, Cross-Provider Delegation, MCP Gateway, and Multi-CLI

- **Configure once, reuse everywhere:** Define an Agent's multi-repo **Scope**, reusable Git **worktree groups**, instructions, **Skills**, persistent `MEMORY.md`, and unified permission policy once. Every new session starts ready.
- **Cross-provider, cross-device delegation:** Agents across Codex, Claude Code, Antigravity, Pi, DeepSeek Harness, and ACP can **delegate** subtasks in parallel—sharing the current checkout, running in isolated worktrees, or executing on paired computers. Lever caps child permissions, preserves multi-turn collaborator context, and wakes the parent automatically.
- **Unified MCP Host Gateway & auxiliary text models:** Manage external MCP servers centrally under **Plugins → MCP Servers** with browser OAuth, one-click discovery/import from local CLIs, per-tool read-only/disable switches, and per-Agent scoping. Configure lightweight models (**Settings → Text models**, including OpenAI-compatible, Anthropic, or local Ollama) for fast auto-titling across all 6 runtimes.
- **Multi-account, hot-switch, `/compare`, and native continuity:** Sign in to personal and work accounts for the same CLI side by side, switch runtimes mid-session with automatic history handoff, `/compare` multiple Agents or models on one prompt, or resume local **Codex App** and **Claude Code** sessions under **Agents → Recent**.

### Built-in Review Workbench and Terminal Linkage

- **Terminal-to-Chat semantic linkage:** Select output in persistent split terminals to **Quote to chat** or **Ask Agent to fix** (<kbd>⌘⇧L</kbd> / <kbd>Ctrl+Shift+L</kbd>), capture cleaned recent output in one click, `@`-reference live terminals, and work with `OSC 133` command blocks—plus one-tap capture back to chat from iOS and Android remote terminals.
- **Read-only Diff & zero-intrusion turn snapshots:** Workspace diffs are strictly read-only, with drag-selected inline line feedback back to the originating session and compressed per-turn snapshots stored in Lever's local SQLite—never writing refs or objects into your Git repository.
- **Workspace Browser & browser/desktop control:** Preview local dev servers beside the chat with per-Agent multi-profile isolation, system browser cookie import (Chrome, Firefox, etc.), one-click DOM element picking, and screenshots. Under **Settings → Browser & desktop**, use Playwright CLI with the official extension to reuse browser sign-ins, or choose standalone Playwright, Ego Lite, agent-browser, or Chrome remote debugging. Existing browser MCP configurations remain available. Desktop control uses `cua-driver`.
- **25+ file previews & isolated HTML preview:** Edit code in place, preview images, PDF, Mermaid, Office, SQLite, isolated-origin HTML, and up to 200 MiB video attachments.

### Works, Automations, Channels, and Zero-Knowledge Multi-Device

- **Works (Standard Markdown Notes & Unified Board):** Single-track YAML Frontmatter + GFM `.md` **Notes** with full WYSIWYG editing across Desktop, Cloud Web, iOS, and Android (natively compatible with Obsidian, VS Code, and Git), Drawnix whiteboards, three-way offline merge, bidirectional `@` session links, and on-demand task promotion. The unified **Board** combines manual, **GitHub Issue/PR**, **Lark Todos**, and automation items with AI triage, snoozing, and 5-second undoable dispatch.
- **Automations & Session Watches:** Trigger Agents on cron schedules, incoming **IMAP Mail**, custom **Webhooks**, or cross-channel session watches (`lever watch`), backed by per-automation cross-turn `MEMORY.md`. Quiet routine patrols stay in history without spamming your Pending deck, while failures, approvals, and actionable proposals surface automatically.
- **Lark Channels:** Invoke Agents from **Lark Bot** (CardKit streaming thought cards and group topic mapping) or the **Larkx** personal channel (macOS and Linux, with 4 reply modes and local high-signal chat archiving).
- **Zero-Knowledge Multi-Device (`LAN` · `SSH` · `Lever Cloud` · `Blind Relay`):**
  - **Zero-deployment direct access:** Pair **iOS**, **Android**, and extra computers directly over **LAN** (QR + TLS 1.3 pinning), or attach Linux/macOS devboxes over **SSH** (`Settings → Remote & Devices` / `lever remote ssh add`) with automatic binary deployment and optional sharing to your other trusted personal devices.
  - **Lever Cloud & zero-install Cloud Web:** Sign in via Apple, Google, GitHub, or Email OTP to auto-discover devices over zero-knowledge end-to-end encryption (`mtls-v1` for native apps, `web-e2ee-v2` for browsers) anchored by an Ed25519 device endorsement chain—with APNs/FCM lock-screen push and [Cloud Web (`app.lever.wang`)](https://app.lever.wang) QR temporary or burn-on-close sessions.
  - **Self-hosted Blind Relay (`lever-relay`):** Deploy a stateless zero-knowledge relay with Docker Compose (no account/chat DB, auto-generated `relay.secret`, built-in Cloud Web workbench, ACME or self-signed SPKI pinning, and optional headless `lever-node`).
- **[Remote Desktop](docs/remote-desktop.md)** lets paired administrators view or control a Mac or Windows PC, switch displays, and add a screenshot to the current draft. Enable system sign-in in advance for access while locked. The setup guide is in Chinese.

## Quick Start

### Install and Migrate with Your Agent (Recommended)

The fastest way to set up Lever is through an existing local Agent such as Codex, Claude Code, Pi, or Antigravity. Paste this single prompt to install and launch Lever first, then optionally migrate existing **projects** (as Lever **Agents** with directory **Scopes**) and **scheduled tasks** (as **Automations**) only if you choose to:

```text
Install and set up Lever (https://github.com/alfredxw/lever) on this machine in two steps:

1. Install & launch: Check the README and GitHub Releases first. Install the desktop package for my OS if available; otherwise clone the repo, verify Go 1.27.3, Node.js 24, and pnpm 11, and build the Desktop app (`make desktop`, or `make build` for the Web UI). Launch Lever and confirm which local runtime CLIs (such as Codex, Claude Code, Pi, Antigravity, or DeepSeek Harness) are detected.
2. Optional migration (ask me first): Once Lever is running, ask if I also want to migrate existing projects and scheduled tasks from other local Agent apps (such as Codex App or Claude Code) into Lever; if I skip, stop there. If I confirm, scan and show me a migration plan first (mapping projects to Lever Agents with directory Scopes via `agent create`, and schedules to Automations via `automations import-codex --dry-run` for Codex App or `automations create` for other tools), and wait for my confirmation before creating anything or disabling the original schedules.
```

### Manual installation

For iOS, join the TestFlight beta below. For other platforms, download the latest release from [GitHub Releases](https://github.com/alfredxw/lever/releases/latest) (see all versions on the [Releases page](https://github.com/alfredxw/lever/releases)):

| Platform | Download | How to Install |
| :--- | :--- | :--- |
| **macOS (Apple Silicon)** | `lever-<version>-macos-arm64.dmg` | Open the DMG and drag **Lever** into **Applications**. |
| **Windows (x64)** | `lever-<version>-windows-amd64-setup.exe` | Run the installer. Windows SmartScreen may show a warning because the installer is unsigned. |
| **iOS** | [Join the TestFlight beta](https://testflight.apple.com/join/Jg2qQPQw) | Open the invitation on your iPhone, install TestFlight if needed, then accept the invitation and install Lever. |
| **Android** | `lever-mobile-<version>-android.apk` | Install the APK (includes offline Demo Mode), then pair via LAN Direct, Lever Cloud, or Blind Relay. |
| **Self-hosted Blind Relay (Linux)** | `lever-relay-<version>-linux-<arch>.tar.gz` + `lever-relay-deploy-<version>.tar.gz` | Choose `amd64` or `arm64` (includes stateless `lever-relay`, bundled zero-knowledge Web workbench, and optional `lever-node`), then follow the [Relay deployment guide](deploy/relay/README.md). |

> [!TIP]
> - Desktop apps on macOS and Windows support differential in-app auto-updates under **Settings → Updates** (signed and notarized on macOS; verified over HTTPS with SHA512 on Windows while unsigned) and pause/resume running tasks cleanly across restarts. Every release includes `SHA256SUMS`.
> - For native **iOS** (SwiftUI + Go Core, with Live Activities, Share Extension, and Demo Mode), see the [Mobile App Guide](mobile/README.md) for Xcode / TestFlight builds. To access your paired hosts from any browser without installing an app, open [Cloud Web (`app.lever.wang`)](https://app.lever.wang) or your self-hosted Relay URL.

### First-Run Setup

1. **Connect a CLI:** Open **Settings → Runtimes** (via the bottom-left account menu or <kbd>⌘,</kbd> / <kbd>Ctrl+,</kbd>), enable a detected CLI, or click **Add connection** to sign in to another account.
2. **Set up an Agent:** Create a project Agent and configure its **Scope** directories, Git worktree groups, MCP servers, and permissions in **Profile**.
3. **Work in parallel & pair devices:** Launch parallel sessions from **All Sessions**, triage cross-Agent approvals in **Lever · Pending** (<kbd>⌘.</kbd> / <kbd>Ctrl+.</kbd>), and optionally sign in to **Lever Cloud** or connect **LAN / SSH / Blind Relay** devices under **Settings → Remote & Devices**.

<details>
<summary><strong>Or build from source (Web UI or other platforms)</strong></summary>

Requires Go `1.27.3`, Node.js `24`, pnpm `11` (`11.15.1`), and at least one signed-in runtime CLI.

- **Desktop App:** `make desktop && pnpm --dir desktop start`
- **Web UI:** `make build && ./bin/lever` (opens a loopback-only local URL at `127.0.0.1:4778` by default)

Web and Desktop share the same local data directory (`<user-config-dir>/Lever`, overridable via `--data-dir` or `LEVER_DATA_DIR`).

</details>

## Supported Runtimes

Lever orchestrates the CLIs already installed on your machine. It reuses your existing logins and subscriptions without modifying global CLI config files.

| Runtime | Integration | Highlights |
| :--- | :--- | :--- |
| **Codex** | Native (`app-server`) | Multi-account, Steer, Pause & Resume, native Fork (any turn), Skills, Fast mode, Codex App continuity |
| **Claude Code** | Native (`stream-json`) | Multi-account, Steer (safe-point), Pause & Resume, native Fork, Skills, Fast mode, persistent reuse, Desktop/CLI continuity |
| **Pi** | Native RPC | Multi-account, Steer, native tree Fork (any turn), Skills, per-run Lever & MCP tools |
| **Antigravity** | Local `agy` or Managed ACP | Local `agy acp` 1.5.0+ Steer, native Fork & Skills; managed connections negotiate capabilities automatically |
| **DeepSeek Harness** | Built-in ACP (`dsh`) | Auto-detects the CLI and macOS desktop app |
| **Custom ACP** | Generic ACP v1 | Any ACP command and arguments, or a `lever-plugin.json` package |

See the [runtime capabilities matrix](docs/provider-capabilities.md) for per-runtime support details.

> [!TIP]
> Beyond the 6 runtimes above, Lever includes a unified **MCP Host Gateway** plus built-in plugins for **GitHub**, **Lark Todos**, **IMAP Mail**, **Lark Bot**, and the **Larkx** personal channel (macOS and Linux). Manage built-in and custom Git or local plugins under **Plugins** in the sidebar.

## Documentation and License

- [Security Model](SECURITY.md) — Trust boundaries, E2EE (`mtls-v1` / `web-e2ee-v2`), runtime sandboxes, and plugin isolation
- [Runtime Capabilities (Chinese)](docs/provider-capabilities.md) — Per-runtime support for Steer, Pause/Resume, Fork, MCP, and Skills
- [CLI Reference (Chinese)](docs/cli.md) — Operate runs, approvals, queues, sessions, notes, watches, and remote nodes from the terminal
- [Plugin Specification (Chinese)](docs/plugins.md) — Plugin manifests (`lever-plugin.json`), runtimes, sources, channels, and sandboxed UI views
- [Mobile App Guide (Chinese)](mobile/README.md) — LAN Direct, Lever Cloud, Blind Relay, and iOS / Android builds
- [Relay Deployment Guide (Chinese)](deploy/relay/README.md) — Self-hosting the zero-knowledge Blind Relay, Cloud Web workbench, headless `lever-node`, and push forwarding
- [Changelog (Chinese)](CHANGELOG.md) — Release history and user-visible changes

Lever is licensed under the [Apache License 2.0](LICENCE).
