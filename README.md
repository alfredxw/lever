<div align="center">

<p>
  <img src="./desktop/build/icon.png" alt="Lever" width="112" height="112" />
</p>

<p><strong>One Agent workbench to rule them all, a natively concurrent multi-device architecture built to command legions, and a design philosophy to move the world.</strong></p>

<p>
  Orchestrate native <strong>Codex</strong>, <strong>Claude Code</strong>, <strong>Pi</strong>, <strong>DeepSeek Harness</strong>, <strong>Antigravity</strong>, and <strong>ACP</strong> CLIs across Desktop, Web, Mobile, and paired computers.<br />
  Combine parallel Topics, cross-provider multi-Agent delegation, built-in review tools, Works, and Automations — local-first, without vendor lock-in.
</p>

<p>
  <a href="https://github.com/alfredxw/lever/releases"><img src="https://img.shields.io/github/v/release/alfredxw/lever?include_prereleases&style=flat&label=Release&color=18181b&labelColor=27272a" alt="Latest Release" /></a>
  <a href="LICENCE"><img src="https://img.shields.io/badge/License-Apache%202.0-18181b?style=flat&labelColor=27272a" alt="Apache 2.0 License" /></a>
  <img src="https://img.shields.io/badge/App-Desktop%20%C2%B7%20Web%20%C2%B7%20Mobile-6366f1?style=flat&labelColor=27272a" alt="Desktop, Web, and Mobile" />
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
  <a href="#supported-runtimes">Runtimes</a>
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

Early AI tools trained us to work in long, linear chats: explain the background, wait for a partial answer, nudge it three times, and keep piling new tasks onto the same thread. The alternative was scattering work across dozens of disposable windows that quickly became impossible to track.

Modern Agents understand intent well enough that most tasks no longer need ten rounds of back-and-forth. You state a clear goal, let the Agent execute, and step in only when you want to refine or verify the result. Lever shifts the default workflow from **continuous chat first** to **independent Topics first, with continuous Chat as support**:

![Lever workflow model: weakly coupled across Topics and strongly continuous within each Topic](./docs/images/idea.png)

- **Weak coupling across Topics:** Every Topic appears on the same Chat timeline as a live summary and inherits the Agent's directories, worktrees, and Skills. You keep the full picture in one stream without Topics blocking each other or polluting each other's context.
- **Strong continuity per Topic:** Open any Topic in the side pane whenever a task needs deep iteration. Each Topic owns an isolated session with its own runtime, model, worktree group, draft, and message queue.
- **High concurrency by default:** Run your main Chat and multiple Topics simultaneously under one Agent, then review files, diffs, terminals, and live web previews right beside the conversation.

## Highlights

### Parallel Topics and Live Execution Control

- **Mixed Chat and Topic timeline:** Stay in the main Chat for open-ended alignment, or send any task as an independent **Topic** to run in parallel.
- **Steer, Queue, Pause, and Resume:** Guide an active turn in flight (<kbd>Enter</kbd>), queue follow-up prompts (<kbd>⌘</kbd> or <kbd>Ctrl</kbd>+<kbd>Enter</kbd>), promote a queued message into its own Topic, or pause and resume replies while keeping generated output intact.
- **Uninterrupted background runs:** Each turn runs in an isolated process. Closing the desktop window does not stop running Agents; reopen Lever to reconnect to live output and pending approvals.

### Persistent Agents, Cross-Provider Delegation, and Multi-CLI

- **Configure once, reuse everywhere:** Define an Agent's multi-repo **Scope**, reusable Git **worktree groups**, instructions, **Skills**, and permissions once. Every new Topic starts ready.
- **Cross-provider, cross-model delegation:** Agents on different CLIs and models (such as Codex, Claude Code, Antigravity, Pi, or ACP) can **delegate** tasks to each other in parallel. Collaborators can share the current checkout, use isolated worktrees, or run on paired computers. Lever caps child permissions, keeps multi-turn collaborator context, and wakes the parent when subtasks finish.
- **Multiple accounts and mid-session switching:** Sign in to personal and work accounts for the same CLI side by side. Switch runtimes mid-session and Lever hands over conversation history automatically.
- **Side-by-side comparison and session continuity:** Use `/compare` to send one prompt to multiple Agents or models at once, or open **Agents → Recent** to continue local **Codex App** and **Claude Code** sessions.

### Built-in Review Workbench

- **Workspace Browser (Desktop):** Preview local dev servers or websites beside the chat. Click **Select an element** to insert a DOM selector and visible text into your draft, attach screenshots in one click, and keep isolated login sessions per Agent.
- **Files, Diffs, and Terminals:** Edit code and preview over 25 file formats (images, PDF, Mermaid, Office, HTML, SQLite, and more) in place. Select lines in **Diff** to send inline feedback straight back to the originating Topic, and keep persistent local terminals in saved per-Agent split layouts.

### Works, Automations, and Multi-Device Access

- **Works (Notes and Board):** Capture block **Notes** with inline tasks, Markdown editing, and Drawnix whiteboards. Track everything on a Kanban **Board** that syncs **GitHub Issues and PRs** and **Lark Todos** into dispatchable work items.
- **Automations:** Let Agents run on schedules, incoming **IMAP Mail**, or custom **Webhooks**, delivering results into fresh Topics, existing Chats, or Board items.
- **Channels and Multi-Device:** Trigger Agents from **Lark Bot** or **Larkx**, or pair **Android**, **iOS**, and other computers over LAN, **Lever Cloud**, or a self-hosted **Zero-Knowledge Blind Relay** (`lever-relay`) to monitor progress, approve requests, and continue conversations away from your desk.

## Quick Start

### Install and Migrate with Your Agent (Recommended)

The fastest way to set up Lever is through an existing local Agent such as Codex, Claude Code, Pi, or Antigravity. Paste this single prompt to install and launch Lever first, then optionally migrate existing **projects** (as Lever **Agents** with directory **Scopes**) and **scheduled tasks** (as **Automations**) only if you choose to:

```text
Install and set up Lever (https://github.com/alfredxw/lever) on this machine in two steps:

1. Install & launch: Check the README and GitHub Releases first. Install the desktop package for my OS if available; otherwise clone the repo, verify Go 1.27.3, Node.js 24, and pnpm 11, and build the Desktop app (`make desktop`, or `make build` for the Web UI). Launch Lever and confirm which local runtime CLIs (such as Codex, Claude Code, Pi, Antigravity, or DeepSeek Harness) are detected.
2. Optional migration (ask me first): Once Lever is running, ask if I also want to migrate existing projects and scheduled tasks from other local Agent apps (such as Codex App or Claude Code) into Lever; if I skip, stop there. If I confirm, scan and show me a migration plan first (mapping projects to Lever Agents with directory Scopes via `agent create`, and schedules to Automations via `automations import-codex --dry-run` for Codex App or `automations create` for other tools), and wait for my confirmation before creating anything or disabling the original schedules.
```

### Download Installers from GitHub Releases

If you prefer manual installation, download the latest release from [GitHub Releases](https://github.com/alfredxw/lever/releases/latest) (see all versions on the [Releases page](https://github.com/alfredxw/lever/releases)):

| Platform | Release Asset | How to Install |
| :--- | :--- | :--- |
| **macOS (Apple Silicon)** | `lever-<version>-macos-arm64.dmg` | Open the DMG and drag **Lever** into **Applications**. |
| **Windows (x64)** | `lever-<version>-windows-amd64-setup.exe` | Run the installer. Windows SmartScreen may show a warning because the installer is unsigned. |
| **Android** | `lever-mobile-<version>-android.apk` | Install the APK, then pair with your desktop over LAN, Lever Cloud, or a self-hosted Blind Relay. |
| **Self-hosted Blind Relay (Linux)** | `lever-relay-<version>-linux-<arch>.tar.gz` + `lever-relay-deploy-<version>.tar.gz` | Choose `amd64` or `arm64` (includes `lever-relay`, bundled zero-knowledge Web workbench, and optional `lever-node`), then follow the [Relay deployment guide](deploy/relay/README.md). |

> [!TIP]
> Desktop apps on macOS and Windows support differential in-app auto-updates from GitHub Releases under **Settings → Updates** (signed and notarized on macOS; verified over HTTPS with SHA512 on Windows while unsigned). Every release also includes `SHA256SUMS` to verify downloaded files.

### First-Run Setup

1. **Connect a CLI:** Open **Settings → Runtimes**, enable a detected CLI, or click **Add connection** to sign in to another account.
2. **Set up an Agent:** Use the default **Lever** Agent or create your own, then configure its **Scope** directories and permissions in **Profile**.
3. **Start working in parallel:** Chat continuously or branch off independent **Topics**, with **Files**, **Diff**, **Terminal**, and **Browser** beside the conversation.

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
| **Codex** | Native (`app-server`) | Multi-account, Steer, Pause and Resume, Skills, Fast mode, Codex App continuity |
| **Claude Code** | Native (`stream-json`) | Multi-account, Steer, Pause and Resume, Skills, Fast mode, Desktop and CLI continuity |
| **Pi** | Native RPC | Multi-account, Steer, Skills, per-run Lever tools |
| **Antigravity** | Local `agy` or Managed ACP | Local `agy acp` 1.5.0+ Steer; managed connections negotiate capabilities automatically |
| **DeepSeek Harness** | Built-in ACP (`dsh`) | Auto-detects the CLI and macOS desktop app |
| **Custom ACP** | Generic ACP v1 | Any ACP command and arguments, or a `lever-plugin.json` package |

See the [runtime capabilities matrix](docs/provider-capabilities.md) for per-runtime support details.

> [!TIP]
> Beyond the 6 runtimes above, Lever includes built-in plugins for **GitHub**, **Lark Todos**, **IMAP Mail**, **Lark Bot**, and the **Larkx** personal channel (macOS and Linux). Manage built-in and custom Git or local plugins under **Plugins** in the sidebar.

## Documentation and License

- [Plugin Specification (Chinese)](docs/plugins.md) — Plugin manifests (`lever-plugin.json`), runtimes, sources, and channels
- [Mobile App Guide (Chinese)](mobile/README.md) — LAN direct pairing, Lever Cloud, Blind Relay, and iOS or Android builds
- [Relay Deployment Guide (Chinese)](deploy/relay/README.md) — Self-hosting the zero-knowledge Blind Relay, Web workbench, headless execution nodes, and push forwarding
- [Changelog (Chinese)](CHANGELOG.md) — Release history and user-visible changes

Lever is licensed under the [Apache License 2.0](LICENCE).
