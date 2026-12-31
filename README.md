<div align="center">

<p>
  <img src="./desktop/build/icon.png" alt="Lever" width="112" height="112" />
</p>

<p><strong>One Agent workbench to rule them all, a natively concurrent multi-device architecture built to command agents, and a design philosophy to move the world.</strong></p>

<p>
  Orchestrate native <strong>Codex</strong>, <strong>Claude Code</strong>, <strong>Pi</strong>, <strong>DeepSeek Harness</strong>, <strong>Antigravity</strong>, and <strong>ACP</strong> CLIs across Desktop, Cloud Web, Mobile, and paired computers.<br />
  Combine a unified <strong>Main Chat + parallel Topics</strong> model, a cross-Agent <strong>Master Tasks Pad</strong>, cross-provider delegation, built-in review &amp; Terminal v3 linkage, Remote Desktop &amp; live browser takeover, progressive MCP gateway, Plugin Marketplace, project-centered Works, Automations, and zero-knowledge E2EE sync — local-first, without vendor lock-in.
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
  <a href="#architecture--local-development">Architecture &amp; Dev</a> ·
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

Modern Agents understand intent well enough that most tasks are independent units of work—state a clear goal, let the Agent execute in parallel, and step in only when you need to steer, verify, or decide. Lever converges every Agent onto **one canonical Main Chat + parallel Topics** (with `/side` branching anytime), paired with a cross-Agent **Master Floating Tasks Pad**:

![Lever workflow model: Canonical Main Chat + Parallel Topics + Master Tasks Pad = High concurrency](./docs/images/idea.png)

- **One canonical Main Chat, zero clutter:** Every Agent maintains one continuous **Main Chat** where you steer day-to-day work naturally—with undoable context resets and `/side` branches whenever you want to explore a tangent without polluting context.
- **Parallel Topics in depth:** Heavy, queued, or delegated tasks spin off into isolated **Topics** with their own Git worktree, runtime, model, diff stats, and native **Fork**—docked cleanly beside **Diff**, **Files**, **Terminal v3**, and **Browser** in flexible split panes.
- **Master Agent Floating Tasks Pad:** Approvals, questions, script confirmations, automation patrols, and Works triage from all Agents, runtimes, and paired devices converge in the default **Lever** Master Agent's floating tasks pad (and global floating bottom capsule on iOS/Android)—so nothing blocks silently while you work in parallel.

## Highlights

### Canonical Main Chat, Parallel Topics, and Master Tasks Pad

- **Continuous chat + parallel Topics & split panes:** Stay in flow inside each Agent's canonical **Main Chat**, spin off parallel background **Topics** or `/side` branches with isolated worktrees, and work side by side with **Files**, **Diff**, **Terminal v3**, **Browser**, and pinned plugin toolbar views across Desktop, Cloud Web, iOS, and Android.
- **Steer, Queue, Pause, Resume, Context Reset, and Native Fork:** Guide active turns in flight (<kbd>Enter</kbd>), queue follow-ups (<kbd>⌘</kbd> / <kbd>Ctrl</kbd>+<kbd>Enter</kbd>), pause and resume replies without losing generated output, reset context with undo, or **Fork** a new Topic natively from any completed turn.
- **Master Agent `Lever` & Floating Tasks Pad:** Press <kbd>⌘.</kbd> / <kbd>Ctrl+.</kbd> or click **Lever** at the top of the sidebar to open the floating tasks pad above the composer. Blocking approvals/questions stay protected from bulk cleanup while async reports can be expanded in place, batch-cleared with undo, or discussed via **Ask Lever**; iOS (native `tabViewBottomAccessory` on iOS 26.1+) and Android unify pending actions into a global bottom floating capsule with swipe and multi-select bulk triage. Safe single-step approvals also support native inline **Allow / Deny** in notifications.
- **Uninterrupted background runs:** Closing the desktop window or triggering an in-app update does not lose active runs—reopen Lever to reconnect to live output, queues, and pending approvals.

### Persistent Agents, Subagent Models, Progressive MCP, and Plugin Marketplace

- **Configure once, reuse everywhere:** Define an Agent's shared **Project**, multi-repo **Scope**, reusable Git **worktree groups**, instructions, **Skills**, persistent `MEMORY.md`, per-Agent **subagent & background topic models**, and unified permission ceiling once. Every new run inherits them automatically.
- **Cross-provider, cross-device delegation:** Agents across Codex, Claude Code, Antigravity, Pi, DeepSeek Harness, and ACP can **delegate** subtasks in parallel—sharing the current checkout, running in isolated worktrees, or executing on paired computers. Lever enforces strict permission ceilings and read-only locks, preserves multi-turn collaborator context, and wakes the parent automatically.
- **Progressive MCP Host Gateway & Plugin Marketplace:** Manage external MCP servers centrally under **Plugins → MCP Servers** with browser OAuth, one-click CLI discovery/import, per-tool switches, and **Auto / Direct / On-Demand** progressive discovery that keeps large MCP bundles out of your initial prompt context. Browse official picks, GitHub Topics, private multi-plugin Git repos, or Ed25519-signed HTTPS indexes in the **Plugin Marketplace** with unified capability/permission previews before install or update.
- **Multi-account, hot-switch, `/compare`, and native continuity:** Sign in to personal and work accounts for the same CLI side by side (including Codex shared-config profiles and quota-limit account switching), switch runtimes mid-session with automatic handoff, `/compare` multiple models on one prompt, or resume local **Codex App** and **Claude Code** sessions.

### Built-in Review Workbench, Terminal v3, Remote Desktop & Live Browser

- **Terminal v3 multi-viewer linkage:** Backed by a headless VT mirror with history persistence, persistent split terminals synchronize observe/control state across Desktop, Cloud Web, iOS, and Android. Select output to **Quote to chat** or **Ask Agent to fix** (<kbd>⌘⇧L</kbd> / <kbd>Ctrl+Shift+L</kbd>), capture cleaned logs, `@`-reference live terminals, and work with `OSC 133` command blocks.
- **Read-only Diff, PR/MR delivery watch & zero-intrusion turn snapshots:** Workspace diffs are strictly read-only with drag-selected inline line feedback and GitHub/GitLab PR/MR CI check integration; compressed per-turn snapshots live in Lever's local SQLite—never writing refs or objects into your Git repository.
- **Workspace Browser, Remote Desktop & Live Browser Takeover:** Preview local dev servers with per-Agent profiles, cookie import, DOM element picking, multi-box annotations, and silent recording; install **Ego Lite** on macOS in one click or use Playwright CLI / Chrome remote debugging. Paired administrators can view or control Mac and Windows **[Remote Desktops](docs/remote-desktop.md)** (display switching, privacy curtain, lock-screen sign-in) and take over **live remote browser streams** across Desktop, Web, and iOS.
- **25+ file previews, popout windows & isolated HTML preview:** Edit code in place, pop out HTML, media, or notes into auxiliary windows, and preview images, PDF, Mermaid, Office, SQLite, isolated-origin HTML, and up to 200 MiB video attachments.

### Project-Centered Works, Automations, Channels, and Zero-Knowledge Multi-Device

- **Project-Centered Works (Requirements, Board, Global Review & Standard `.md` Notes):** Organize shared **Projects** with integrated Requirements lists, Kanban **Boards**, **Global Review** delivery/decision audit, plan-first triage, cross-device project/note pinning & ordering, and single-track YAML Frontmatter + GFM `.md` **Notes** (natively compatible with Obsidian, VS Code, and Git, with Drawnix whiteboards and three-way offline merge). Unify manual, **GitHub Issue/PR**, **Lark Todos**, and automation items with 5-second undoable dispatch.
- **Automations & Session Watches:** Trigger Agents on cron schedules, incoming **IMAP Mail**, custom **Webhooks**, or cross-channel session watches (`lever watch`), backed by per-automation cross-turn `MEMORY.md` and multi-turn follow-up tracking. Quiet routine patrols stay in history without spamming your Tasks pad, while failures, approvals, and actionable proposals surface automatically.
- **Built-in & Custom Messaging Channels:** Invoke Agents from **Lark Bot** (CardKit streaming thought cards, DM & group topic routing), **Telegram**, **Slack**, and **Discord** bots (built-in, opt-in under **Plugins**), the **Larkx** personal channel (macOS and Linux, with batched assistant follow-ups, 4 reply modes, and local high-signal chat archiving), or custom `bot-stdio-v1` / `personal-stdio-v1` channel plugins.
- **End-to-End Encrypted Multi-Device (`LAN` · `SSH` · `Lever Cloud` · `Self-hosted Relay`):**
  - **Zero-deployment direct access & Wake-on-SSH:** Pair **iOS**, **Android**, and extra computers directly over **LAN** (automatic LAN-hint direct upgrade + TLS 1.3 pinning), or attach Linux/macOS devboxes over **SSH** (`Settings → Remote & Devices` / `lever remote ssh add`) with automatic direct TLS upgrade, offline wake, and optional sharing to your other trusted devices.
  - **Lever Cloud & zero-install Cloud Web:** Sign in via Apple, Google, GitHub, or Email OTP over end-to-end encryption (`mtls-v1` for native apps, `web-e2ee-v2` with non-extractable IndexedDB keys for browsers) anchored by an Ed25519 endorsement chain, with **Free / Pro / Max** plans (soft-throttled fallback at Free cap so chat & terminals never drop, unmetered Pro & Max, bilateral friend referrals), APNs/FCM lock-screen push, and [Cloud Web (`app.lever.wang`)](https://app.lever.wang).
  - **One-command Self-hosted Relay (`lever-relay`):** Deploy a stateless encrypted relay to your own Linux server over SSH straight from Desktop (or via Docker Compose)—no account/chat DB, ciphertext-only forwarding, built-in Cloud Web workbench, optional TURN, and optional headless `lever-node`.
- **Hardened local security:** Host secrets are encrypted in local **Vault** storage, browser identity keys stay non-extractable in IndexedDB, and plugin views & HTML previews run in isolated sandboxes (see [Security Model](SECURITY.md)).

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
| **Android** | `lever-mobile-<version>-android.apk` | Install the APK (includes offline Demo Mode), then pair via LAN Direct, Lever Cloud, or Self-hosted Relay. |
| **Self-hosted Relay (Linux)** | `lever-relay-<version>-linux-<arch>.tar.gz` + `lever-relay-deploy-<version>.tar.gz` | Choose `amd64` or `arm64` (includes stateless encrypted `lever-relay`, bundled E2EE Web workbench, and optional `lever-node`), then follow the [Relay deployment guide](deploy/relay/README.md). |

> [!TIP]
> - Desktop apps on macOS and Windows support differential in-app auto-updates under **Settings → Updates** (signed and notarized on macOS; verified over HTTPS with SHA512 on Windows while unsigned) and pause/resume running tasks cleanly across restarts. Every release includes `SHA256SUMS`.
> - For native **iOS** (SwiftUI + Go Core, with Live Activities, Share Extension, and Demo Mode), see the [Mobile App Guide](mobile/README.md) for Xcode / TestFlight builds. To access your paired hosts from any browser without installing an app, open [Cloud Web (`app.lever.wang`)](https://app.lever.wang) or your self-hosted Relay URL.

### First-Run Setup

1. **Connect a CLI:** Open **Settings → Runtimes** (via the bottom-left account menu or <kbd>⌘,</kbd> / <kbd>Ctrl+,</kbd>), enable a detected CLI, or click **Add runtime** to configure another account or custom ACP runtime.
2. **Set up an Agent:** Create a project Agent and configure its **Scope** directories, Git worktree groups, MCP servers, and permissions in **Profile**.
3. **Work in parallel & pair devices:** Work continuously in each Agent's **Main Chat** and spin off parallel **Topics**, triage cross-Agent approvals and reports in the **Lever** Master Agent's floating **Tasks Pad** (<kbd>⌘.</kbd> / <kbd>Ctrl+.</kbd>), and optionally sign in to **Lever Cloud** or connect **LAN / SSH / Self-hosted Relay** devices under **Settings → Remote & Devices**.

## Supported Runtimes

Lever orchestrates the CLIs already installed on your machine. It reuses your existing logins and subscriptions without modifying global CLI config files.

| Runtime | Integration | Highlights |
| :--- | :--- | :--- |
| **Codex** | Native (`app-server`) | Multi-account, Steer, Pause & Resume, native Fork (any turn), Skills, Fast mode, Codex App continuity |
| **Claude Code** | Native (`stream-json`) | Multi-account, Steer (safe-point), Pause & Resume, native Fork, Skills, Fast mode, persistent reuse, Desktop/CLI continuity |
| **Pi** | Native RPC | Multi-account, Steer, native tree Fork (any turn), Skills, per-run Lever & MCP tools |
| **Antigravity** | Local `agy` or Managed ACP | Local `agy acp` 1.5.0+ Steer, native Fork & Skills; managed connections negotiate capabilities automatically |
| **DeepSeek Harness** | Built-in ACP (`dsh`) | Auto-detects CLI & macOS app, streaming, Steer, permission presets, per-model image support |
| **Custom ACP** | Generic ACP v1 | Any ACP command and arguments, or a `lever-plugin.json` package |

See the [runtime capabilities matrix](docs/provider-capabilities.md) for per-runtime support details.

> [!TIP]
> Beyond the 6 runtimes above, Lever includes a unified **MCP Host Gateway** plus built-in plugins for **GitHub**, **Lark Todos**, **IMAP Mail**, **Lark Bot**, **Larkx** personal channel (macOS and Linux), and opt-in **Telegram**, **Slack**, and **Discord** bot channels (disabled by default). Manage built-in, marketplace, Git, and local directory plugins under **Plugins** in the sidebar.

## Architecture & Local Development

### System Architecture & Module Responsibilities

Lever runs a local-first Go Host daemon (`cmd/lever`) that owns SQLite state, encrypted local secrets, runtime subprocess orchestration, MCP gateway, terminal/file/Git services, and E2EE multi-device networking. On Desktop, the Electron shell (`desktop/`) attaches to a detached sidecar (`--desktop-attach` / `--serve-desktop`) over private local IPC so closing the window or updating does not interrupt active runs.

| Path | Responsibility |
| :--- | :--- |
| `cmd/lever` | Main binary: local Web Host, detached Desktop sidecar (`--desktop-attach` / `--serve-desktop`), headless execution node (`lever serve`), and CLI client. |
| `cmd/lever-relay` | Stateless zero-knowledge E2EE relay (`standalone` & `cloud` modes), optional WebRTC TURN (`POST /relay/v1/turn`), blind APNs/FCM push forwarding, and optional static Cloud Web hosting (`/srv/web`). |
| `internal/app` | Core domain orchestration: Agents, canonical Main Chat + Topics, queues, delegations, Works/Boards, Automations, session watches, MCP Hub, browser/desktop control, and channel workers. |
| `internal/provider` | Runtime adapters for the 5 drivers (`codex`, `claude`, `pi`, `antigravity`, `acp` including `dsh`), Steer, Pause/Resume, native Fork, and Skills context. |
| `internal/httpapi`, `internal/eventstream`, `internal/realtime` | Loopback HTTP/WebSocket API, Centrifuge/event streaming, isolated loopback servers for plugin views & HTML previews, and local CLI relay endpoints. |
| `internal/store`, `internal/sqlitedb`, `internal/secretstore` | Single-writer SQLite (`lever.db`) with `lever.lock` file lock, schema migrations, and envelope-encrypted local Vault (`<dataDir>/secrets/*.vault`, XChaCha20-Poly1305 + OS Keychain/DPAPI/Secret Service KEK with `0600` `master.key` fallback) plus output secret scrubbing. |
| `internal/plugin` | Manifest loader (`lever-plugin.json`), marketplace/Git installer, stdio bridges (`poll-stdio-v1`, `task-stdio-v1`, `resource-stdio-v1`, `personal-stdio-v1`, `bot-stdio-v1`, `forge-stdio-v1`, `action-stdio-v1`), and 14 built-in plugins in `internal/plugin/builtin/`. |
| `internal/remote`, `internal/remoteproto`, `internal/multinode`, `internal/cloudclient`, `internal/lanclient`, `internal/bonjour`, `internal/relay`, `internal/tunnelmux` | Multi-device networking: `mtls-v1` & `web-e2ee-v2`, Ed25519 endorsement chains, LAN Bonjour discovery, SSH/Wake-on-SSH hosts, remote desktop/browser streaming, port forwarding, and encrypted offline Dropbox. |
| `internal/workspace`, `internal/terminal`, `internal/notes`, `internal/gitforge`, `internal/textgen` | Read-only Git diffs & worktrees, headless VT Terminal v3 mirror, single-track `.md` Notes with 3-way merge, PR/MR forge integration, and stateless HTTP auxiliary text models. |
| `internal/cli`, `internal/cliops`, `internal/localipc`, `internal/host`, `internal/desktophelper` | Shared CLI commands & operator/execution-token IPC (`cli-operator.token`), Host lifecycle, and Desktop attach/tray helpers. |
| `internal/analytics`, `internal/footprint`, `internal/localstats` | Optional release-only PostHog telemetry (disabled in source/dev builds), local-only diagnostic footprints, and usage/cost statistics. |
| `web/` | React 19 + Vite 8 + Tailwind CSS 4 frontend with 4 build targets: Desktop/Web (`web/dist`, embedded in `cmd/lever`), Cloud Web (`--mode cloud` → `web/dist-cloud`), mobile offline Markdown note editor (`--mode mobile-note`), and Android offline terminal (`--mode mobile-terminal`). |
| `desktop/` | Electron shell: window/tray/menu lifecycle, macOS/Windows native addons, auto-updater, built-in browser host, and remote desktop host capture. |
| `mobile/` | Shared Go Core (`mobile/core`) compiled into native SwiftUI iOS (`mobile/ios`, `LeverCore.xcframework`) and Jetpack Compose Android (`mobile/android`, JNI `.so`). |
| `deploy/relay/`, `site/`, `examples/plugins/` | Self-hosted Relay Docker Compose / systemd / SSH installer (`deploy/relay`), Astro public website (`site`), and official reference plugin (`examples/plugins/api-studio`). |

### Local Development Startup

Requires **Go `1.27.3`**, **Node.js `24`**, **pnpm `11` (`11.15.1`)**, and at least one signed-in runtime CLI. On macOS, Xcode Command Line Tools (`clang`) are required for CGO (native Bonjour) and Electron native addons.

- **Web UI with hot reload (recommended for Go/Web dev):**
  ```sh
  # Terminal 1: Vite dev server on 127.0.0.1:5179 (proxies /api -> 127.0.0.1:4778)
  pnpm --dir web install --frozen-lockfile && pnpm --dir web dev

  # Terminal 2: Go backend in dev tag mode (skips web/dist embed, prints pairing URL)
  make dev
  ```
  Open the printed `Development: http://127.0.0.1:5179/#token=...` URL.

- **Desktop app with Vite hot reload:**
  - **macOS:** `bash scripts/restart-desktop.sh` builds the Go sidecar (`-tags dev`) and Electron shell, safely checks for active runs holding `lever.lock`, and launches `web/scripts/dev-desktop.mjs` (supports `--wait`, `-f`/`--force`, and `--data-dir <path>`). To reload only the frontend without interrupting running tasks, run `bash scripts/restart-frontend.sh`.
  - **Windows (PowerShell 7+):** `pwsh scripts/restart-desktop.ps1` (defaults to `-Port 4779` and `-DataDir .lever`; supports `-Force` and `-Wait`).

- **Production-like local build:**
  - **Desktop App:** `make desktop && pnpm --dir desktop start`
  - **Standalone Web UI:** `make build && ./bin/lever` (loopback-only `127.0.0.1:4778` by default)

- **Data directory & common dev commands:**
  - Web and Desktop share `<user-config-dir>/Lever` by default (macOS `~/Library/Application Support/Lever`, Windows `%AppData%\Lever`, Linux `${XDG_CONFIG_HOME:-~/.config}/Lever`). Pass `--data-dir <path>` or set `LEVER_DATA_DIR=<path>` to isolate a dev instance from your daily Lever installation.
  - Verification helpers: `make test` (privacy check, Go race tests, Larkx Python tests, Web + Cloud builds, Playwright E2E), `make privacy`, `make perf`, and `make generate` (regenerates `web/src/api/types.gen.ts` from `internal/model/tygo.yaml`).

### Troubleshooting

- **`pattern all:dist: no matching files found` on `go build` / `go run`:** Default builds embed `web/dist` (`web/assets.go`). Run `make web` first, or use `-tags dev` (`make dev`) during local development.
- **Data directory already in use (`lever.lock`) or active runs blocking restart:** Another Lever server is holding `<data-dir>/lever.lock`. Start the dev instance with an isolated `--data-dir /tmp/lever-dev --listen 127.0.0.1:4779`, inspect active blockers with `./bin/lever --print-restart-blockers`, or pass `--wait` / `-f` to `scripts/restart-desktop.sh`.
- **Port `4778` or `5179` conflict:** Override the backend port with `--listen 127.0.0.1:<port>` (Vite's dev server uses `strictPort: true` on `5179`; close any stale `pnpm --dir web dev` process if `5179` is busy).
- **Local CLI not detected, login expired, or MCP/Vault issues:** Run `lever doctor`, `lever providers discover`, `lever providers test --id <id>`, or `lever mcp test --id <id>` (see [CLI Reference](docs/cli.md)), and check `<data-dir>/desktop.log` for sidecar/Electron errors. On headless Linux/SSH hosts where OS keyrings are unavailable, the secret vault automatically falls back to `<data-dir>/secrets/master.key` (`0600`).
- **macOS build or Remote Desktop permission failures:** Ensure Xcode Command Line Tools are installed (`xcode-select --install`) so `clang` can link Apple Bonjour and native `.node` addons. Remote Desktop requires macOS **Screen & System Audio Recording** and **Accessibility** permissions (see [Remote Desktop Guide](docs/remote-desktop.md)).

## Documentation and License

- [Security Model](SECURITY.md) — Trust boundaries, encrypted local Vault, E2EE (`mtls-v1` / `web-e2ee-v2`), runtime sandboxes, and plugin isolation
- [Runtime Capabilities (Chinese)](docs/provider-capabilities.md) — Per-runtime support for Steer, Pause/Resume, Fork, MCP, browser/desktop control, and Skills
- [CLI Reference (Chinese)](docs/cli.md) — Operate runs, approvals, queues, sessions, works, automations, watches, notes, and remote nodes from the terminal
- [Plugin Specification (Chinese)](docs/plugins.md) — Plugin manifests (`lever-plugin.json`), runtimes, sources, channels, Git forges, and sandboxed UI views ([API Studio example](examples/plugins/api-studio/README.md))
- [Remote Desktop Guide (Chinese)](docs/remote-desktop.md) — Remote desktop viewing/control, privacy curtain, system login, and troubleshooting
- [Mobile App Guide (Chinese)](mobile/README.md) — LAN Direct, Lever Cloud, Self-hosted Relay, and iOS / Android builds
- [Relay Deployment Guide (Chinese)](deploy/relay/README.md) — Self-hosting the encrypted `lever-relay`, Cloud Web workbench, headless `lever-node`, TURN, and push forwarding
- [Performance Baseline (Chinese)](docs/performance.md) — Bundle budget, cold-switch & streaming benchmarks, and CI regression gates
- [Product Analytics](docs/analytics.md) — Optional release-only PostHog telemetry, privacy boundaries, and model sanitization
- [Changelog (Chinese)](CHANGELOG.md) — Release history and user-visible changes

Lever is licensed under the [Apache License 2.0](LICENCE).
