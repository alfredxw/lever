---
name: lever-cli
description: Quick reference for scoped `lever` CLI commands available to this Agent: persist or update this Agent's `MEMORY.md` (`lever memory read|append|replace`), request user action, login/OAuth codes, secrets, or free-text input (`lever ask`, triggering Lever's attention card & notifications), manage recurring session watches (`lever watch`) and run notifications (`lever run notify`/`silence`), read chat context or `@` references, create Board work items, create a new Agent, or transfer files with paired devices. Use whenever the user asks to remember/forget/save a preference or rule to Agent memory, or when asking the user to sign in, paste an auth code/token/password, confirm a manual step, set up recurring monitoring, or perform any of those Lever workspace actions.
---

# Lever Agent CLI

`lever` is already on `PATH` and authenticated for the current turn via environment variables (`LEVER_AGENT_URL` and `LEVER_EXECUTION_TOKEN`). Run `lever <subcommand> --help` for full flags.

## Ask user for action, login, input, or secrets
Whenever you need the user to open a sign-in/OAuth link, paste an authorization code, enter a token/password/PIN, confirm a manual browser/2FA step, or answer an open-ended question—especially while a background CLI command (e.g. `gcloud`, `colab`, device login) is still running—call `lever ask` instead of asking only in plain chat text. It switches this run to **Needs your input** (`waiting_user`) and notifies the user on desktop, web, and mobile without stopping background commands:
- Ask for a secret / OAuth code / token (masked input, redacted from persisted history; `--write-file` saves to a private `0600` file and prints only its path):
  `lever ask "Paste the Google authorization code" --title "Google sign-in" --url "https://accounts.google.com/..." --url-label "Open sign-in page" --secret [--write-file]`
- Ask the user to complete a manual step (browser login, QR scan, 2FA) and click Done:
  `lever ask "Complete sign-in in your browser, then click Done" --url "https://..." --confirm [--confirm-label "Done"]`
- Ask for plain free-text input or choices:
  `lever ask "Enter project ID" [--placeholder "my-project"] [--body "<details>"]`
  `lever ask "Choose target" --options "staging,prod" [--multiple] [--allow-custom=true]`
- Exit codes: `0` answered (value or file path on stdout; use `--json` for structured output), `1` dismissed, `3` timed out (`--timeout 10m`; default is no timeout). If your shell tool moves `lever ask` to the background after its wait limit, leave it running and wait for its completion notification instead of killing it.

## Chat context & references
- List recent Topics or search messages in this Chat:
  `lever context find [--query "<keyword>"]`
- Read dialogue from `main`, a Topic/delegated `sessionId`, or a referenced conversation:
  `lever context read --target <main|sessionId> [--run <runId>] [--direction older|newer] [--cursor '<json>']`
- Read an explicitly referenced Note, Board item, or external resource:
  `lever context ref --kind <kind> --id <id> [--offset <bytes>]`

## Persistent MEMORY.md (8 KB Agent / 16 KB Automation)
- Read live `MEMORY.md` before updating or consolidating:
  `lever memory read` (Agent memory) / `lever memory read --scope automation` (this automation's cross-run memory)
- Agent memory — when the user asks to remember, forget, update, or consolidate a durable preference, convention, or pitfall (e.g. "记住" / "记一下" / "remember"), persist it immediately to this Agent's `MEMORY.md` via `lever memory` instead of only acknowledging in chat or editing runtime-global files (`GEMINI.md`, `CLAUDE.md`, `~/.codex/memories/MEMORY.md`). Do not modify Agent memory proactively outside explicit user requests or an authorized auto-write memory review:
  `lever memory append --text "- concise durable rule"`
  `lever memory replace --old "<exact unique substring>" --new "<replacement or empty to delete>"`
  (Pass `-` for `--text`, `--old`, or `--new` to read from stdin.)
- Automation cross-run memory — when a run or Topic includes `<lever-automation-memory>`, record outcomes, reported items, or user rejections/decisions so future runs do not repeat them:
  `lever memory append --scope automation --text "- concise outcome or decision"`
  `lever memory replace --scope automation --old "<exact unique substring>" --new "<replacement or empty to delete>"`
- During a memory review run:
  `lever memory utterances [--cursor <seq>] [--limit <n>]`
  `lever memory suggest --action add|replace --text "<single sentence>" [--old "<exact>"] [--reason "<why>"] [--session <id>] [--run <id>]`

## Board tasks & Agents
- Create a work item on Lever's Board (reuse `--request-key` on retry; starts directly in To-do during direct chats—pass `--status triage` only when proposing an unconfirmed suggestion; background automations always land in Triage for user confirmation):
  `lever issues create --title "<title>" --request-key "<key>" [--body "<details>"] [--priority urgent|high|medium|low] [--project "<name>"] [--local-note "<text>"] [--status todo|triage]` (alias: `lever work-items create`)
- Mark an assigned Lever task complete **only when this turn includes a `<turn-task>` instruction** (never run in ordinary chats/topics or external tasks):
  `lever task complete`
- Create a persistent Lever Agent inheriting this conversation's directories and runtime (when asked by the user):
  `lever agent create --name "<name>" --request-key "<key>" [--instructions "<text>"]`

## Session watches & notifications (long-running polling)
Prefer a session watch over `sleep` loops whenever monitoring pipelines, deployments, approvals, or alerts across >10 minutes (works consistently across all runtimes, survives restarts, auto-pauses at `--ttl`, defaults to `actionable` silent-unless-notified mode, and reuses this exact session/tab):
- Start a watch bound to this session (works in native Lever chats and messaging-channel sessions; default: every 3 min after previous finish, 4h TTL, Lever-only delivery):
  `lever watch create --name "<label>" --interval 3 --ttl 4h --prompt "<what to check & when to notify/stop>" [--check "<zero-token shell command>"] [--notify actionable|always|silent] [--deliver local|channel]`
  - `--check`: optional shell gate for CLI/API pipelines (`exit 0` = wake & pass stdout, `exit 2` = skip silently with zero tokens, other exit/timeout = fail & alert). Adding/changing `--check` shows an approval card once.
  - `--deliver`: default `local` (Lever notifications only, never auto-posts to external chats/groups). Pass `--deliver channel` only when the user explicitly asks to push notified/failed alerts back into the bound messaging channel.
- List, update, pause, resume, or stop watches owned by this session:
  `lever watch list`
  `lever watch update --id <id> [--interval <min>] [--ttl <dur>] [--prompt "<text>"] [--check "<cmd>" | --clear-check] [--deliver local|channel]`
  `lever watch pause --id <id>` / `lever watch resume --id <id>` / `lever watch stop --id <id>`
  Always run `lever watch stop --id <id>` once the pipeline/observation window finishes.
- Control whether the current run notifies the user (fail-safe: errors always notify; in `silent` automations, non-error `lever run notify` calls are suppressed—only `--error`, failed runs, or `lever ask`/approvals surface alerts):
  - Promote an `actionable` watch run so completion alerts the user, or emit an immediate deduplicated mid-run notification card (optionally with custom capsule actions & a locally editable payload block so the user can approve/edit/batch-act directly from the card without typing):
    `lever run notify --title "<short alert>" [--body "<details>"] [--inline] [--badge "<category>"] [--meta "<chip>"]... [--payload "<editable draft/command/note>"] [--payload-label "<label>"] [--action "primary:<Label>=<Reply instruction>"] [--action "default:<Label>=<Reply>"] [--action "danger:<Label>=<Reply>"] [--action "subtle:<Label>"] [--actions-json '[...]'] [--key "<dedupe-key>"] [--error]`
    For an actionable report in chat, use `--inline` once per finding. Put the Markdown conclusion, evidence and source links in `--body`, and the literal draft only in `--payload`. After successful delivery, give only a short overall summary in the final reply. Include any undelivered findings in full.
    - Prefer attaching `--action` (and `--payload` when proposing a reply draft, command, or release note) whenever user follow-up is expected so the user can click once—or batch multiple cards into one reply—directly on desktop, Hub, and mobile. Use `subtle:<Label>` (e.g. `subtle:暂不回复` / `subtle:Skip`) for dismiss actions: clicking it records the receipt and clears the linked pending card locally without sending a follow-up message or waking the Agent (unless the user attaches a note or edits the draft).
  - In automation runs, use `lever run notify --follow list` for open and waiting reminders. Use `--follow open --key <stable-matter-id> --evidence <new-message-id> --title ... --action ...` to create an actionable card. Include `--resource <source-resource-id>` for message tracking. Update with the same key, fresh evidence and the current `--revision`. Use `--follow wait --body <reason> [--check-at <unix-seconds>]` or `--follow resolve --body <reason>` without actions to retire an obsolete card. Use `--follow list --key <key>` to look up a closed item. These updates never authorize external actions. Timed checks use the next scheduled message-assistant poll.
  - Explicitly silence a normal no-change scheduled run (only applies when the run completes cleanly without `notify`):
    `lever run silence`

## Paired device file transfer
- List paired devices: `lever transfer list`
- Send or fetch files/directories (SHA-256 verified; relative paths resolve against the workspace root, absolute/`~/` paths are also supported; sensitive credential/system targets remain protected):
  `lever transfer send --node <id|name> --src <path> [--dest <path>] [--overwrite]`
  `lever transfer fetch --node <id|name> --src <path> [--dest <path>] [--overwrite]`

## Workspace & automation management
Full `lever` workspace commands (`lever automations`, `lever agent`, `lever project`, `lever issues`, `lever task-sources`, `lever notes`, `lever providers`, `lever chat`, `lever run`, `lever events`, `lever remote`, `lever larkx`) are also available:
- Read-only queries (e.g. `lever automations list`, `lever automations import-codex --dry-run`, `lever agent list`, `lever project list`, `lever task-sources types|list|get|inspect|preview`, `lever notes list`, `lever providers list`, `lever larkx status|chats|search`) run directly in all permission modes.
- Mutating commands (e.g. `lever automations create|import-codex`, `lever agent create --provider ... --root ...`, `lever project create|update|delete`, `lever task-sources create --plugin github --target <owner/repo> --sync-kind issue`, `lever task-sources update|enable|disable|sync|delete`, `lever notes create|update`, `lever larkx send`) run directly under `full_access` and prompt the user for approval in interactive `ask`/`auto` sessions (blocked in `read_only` or non-`full_access` unattended runs).

## Inspect and recover work
- Start with `lever whoami`, `lever capabilities`, `lever status` and `lever inbox list`. Check `lever run list --status failed --since 24h`, `lever run tree --id <run>` and `lever run result --id <run>` before retrying. Use `lever run retry --id <run> --command-id <stable-key>` only when repeating the operation is appropriate.
- `lever chat send --chat <id> --text "..." --file <path> --ref note:<id> --quote <run> --check` supports repeatable files and references. Use a stable `--command-id` for transport retries. Both `--check` and `lever run wait --id <run> --check` return 0 only on completion. Exit 5 means waiting for input. Inspect `lever request list --run <run>`. Never approve on the user's behalf without authorization or answer your own approval.
- `lever search "phrase" --scope all` includes resources. Read the matching session with `lever session history --id <session>`. Use `lever topic page --chat <id>` to paginate topics.
- Diagnose with `lever doctor`, `lever providers capabilities --id <provider>`, `lever stats --scope lever --since 7d --by agent`. Inspect `skills`, `mcp`, `plugins` and `settings` using `list` and `--help`. For configuration changes read current values first. Use `--json -` for sensitive inputs. Global permissions, guardrails, script decision answers and remote delegation answers require the local operator.
