---
name: lever-watch
description: Monitor pipelines, deployments, approvals, replies, alerts, or recurring checks bound to the current Lever session via the `lever watch` CLI (works in both native Lever chats and messaging-channel sessions such as Feishu/Larkx). Prefer `lever watch` over `sleep` loops or runtime-local schedule timers whenever monitoring or polling over time so watches survive restarts, appear in Lever's watch bar, and avoid noisy notifications.
---

# Session Watches (`lever watch`)

Use the `lever` CLI (already on `PATH` and authenticated for this turn via environment variables) to attach recurring watches directly to the current session. Session watches work across all runtimes, survive restarts, hold keep-awake while active, auto-pause at `--ttl`, and show live pause/stop controls in Lever.

## Create a watch

```bash
lever watch create \
  --name "Release & reply watch" \
  --interval 15 \
  --ttl 6h \
  --prompt "Check the pipeline and thread status. If there is a new reply, blocker, or completion, call lever run notify and summarize clearly; stop the watch once done."
```

Optional flags:
- `--check "<shell command>"`: zero-token shell gate executed before waking the model (`exit 0` = wake and pass stdout to the prompt, `exit 2` = skip silently with zero tokens, other exit or timeout = alert failure). Adding or changing `--check` requires user approval outside `full_access`.
- `--check-timeout <sec>`: pre-run check timeout (default `30`, max `300`).
- `--notify actionable|always|silent`: default `actionable` (stays quiet unless `lever run notify` is called or an error occurs).
- `--deliver local|channel`: controls where alerts go for messaging-channel sessions (default `local`).
  - `local` (default): keeps watch output inside Lever and alerts via Lever desktop/web/mobile notifications; never auto-posts to the external chat or group.
  - `channel`: opt-in only when the user explicitly asks to push watch alerts back into that messaging channel (silent/no-change `actionable` cycles still never post; only notified or failed cycles deliver).
- `--after-finish=true|false`: measure `--interval` from previous completion (default `true`).

## Manage watches owned by this session

```bash
lever watch list
lever watch update --id <id> [--interval <min>] [--ttl <dur>] [--prompt "<text>"] [--check "<cmd>" | --clear-check] [--notify actionable|always|silent] [--deliver local|channel]
lever watch pause --id <id>
lever watch resume --id <id>
lever watch stop --id <id>
```

## Control notifications during a watch cycle

- Promote an `actionable` cycle so Lever notifies the user (and delivers to the channel if `--deliver channel` is enabled), or emit an immediate deduplicated mid-run alert:
  `lever run notify [--title "<short alert>"] [--body "<details>"] [--key "<dedupe-key>"] [--error]`
- Explicitly silence a normal no-change cycle (applies only when completed cleanly without `notify`):
  `lever run silence`

## Guidelines

- Prefer `lever watch` over shell `sleep` loops or runtime-specific local timers whenever monitoring takes more than a few minutes.
- In messaging-channel chats (Feishu, Larkx, etc.), keep `--deliver local` unless the user explicitly asks to auto-post updates back into that chat. When you need to message a specific person or chat explicitly, use channel messaging tools only as requested.
- In Feishu Bot chats, only bot admins can create or modify session watches.
- Always run `lever watch stop --id <id>` once the monitored task finishes or the observation window ends.
