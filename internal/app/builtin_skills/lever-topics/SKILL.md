---
name: lever-topics
description: Split ideas, proposals, or parallel workstreams into standalone Lever Topics in the current Chat via the `lever topic` CLI. By default Topics stay idle for user alignment; pass `--run` when offloading heavy, multi-step, or long-output work into a background Topic so the main chat stays clean.
---

# Create Lever Topics

Use the `lever` CLI (already on `PATH` and authenticated for this turn via environment variables) to create standalone Topics in the current Chat.

- **Default (no `--run`)**: Topic stays idle with an opening brief until the user opens it and replies (ideal for proposals, options, or discussion points).
- **Background execution (`--run`)**: Immediately starts executing the brief in an isolated Topic context (up to 3 concurrent auto-running Topics per Chat). Use `--run` when a task in your own scope is multi-step, noisy, or long-running and would otherwise bloat the main conversation; delegate to a specialist Agent instead when the work belongs to a different repository, machine, or specialist role.

## Main Agent coordination

In the main Agent's direct chat, handle quick requests yourself. For substantial work, prefer background Topics over provider subagents. Process each intent in a new message or steer independently. Keep existing work running unless the user changes it. Use a named collaborator when requested or when its role, workspace or device is needed.

- For multiple independent assignments, set `"autoRun":true` on each task in a batch. Use distinct keys, pass necessary context and avoid overlapping writes. A proposal alone does not authorize execution.
- Check `autoStarted` for each task. A created Topic may be idle. Report any start error or capacity limit and avoid duplicate dispatch. End the turn promptly after dispatch. Lever returns results automatically.
- For an update to a background Topic dispatched by this main chat, run `lever topic reply --session <sessionId> --request-key <new-key> --text <update>`. If busy, it queues the update in that Topic. Use `delegate_reply` for named collaborators.
- Inside a dispatched Topic, execute the assignment there. Use available subagents for internal parallel work when appropriate.

## Create one Topic

```bash
lever topic create \
  --title "Short single-line title (<= 120 chars)" \
  --request-key "idea-1" \
  --brief - <<'EOF'
Background, proposal summary, and open questions to align on.
EOF
```

Add `--run` when you want the Topic to execute immediately in the background:

```bash
lever topic create \
  --title "Audit 24h relay reconnect logs" \
  --request-key "audit-relay-logs" \
  --run \
  --brief - <<'EOF'
Inspect the past 24h reconnect logs across local and remote nodes, summarize disconnect causes, and list actionable findings.
EOF
```

## Create multiple Topics in one call

Prefer a single batch call when splitting several ideas:

```bash
lever topic create --json - <<'EOF'
[
  {
    "requestKey": "idea-1",
    "title": "Option 1: ...",
    "brief": "Background, proposal, and key questions to align on."
  },
  {
    "requestKey": "idea-2",
    "title": "Option 2: ...",
    "brief": "Background, proposal, and key questions to align on."
  }
]
EOF
```

## Guidelines

- Pass a stable `requestKey` per Topic (for example `idea-1`, `idea-2`) and reuse the exact same key and content when retrying.
- Do not pass `--chat`; execution credentials automatically scope Topics to the current Chat.
- Omit `carryContext` unless the new Topic genuinely needs the full prior transcript; a focused `brief` keeps follow-up context small.
- Up to 10 Topics may be created per turn. Each `brief` must be self-contained Markdown (<= 32 KiB).
- Run `lever topic list` to inspect recent Topics in the current Chat.
