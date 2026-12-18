---
name: lever-topics
description: Split ideas, proposals, or parallel workstreams into standalone Lever Topics in the current Chat via the `lever topic` CLI. By default Topics stay idle for user alignment; pass `--run` when offloading heavy, multi-step, or long-output work into a background Topic so the main chat stays clean.
---

# Create Lever Topics

Use the `lever` CLI (already on `PATH` and authenticated for this turn via environment variables) to create standalone Topics in the current Chat.

- **Default (no `--run`)**: Topic stays idle with an opening brief until the user opens it and replies (ideal for proposals, options, or discussion points).
- **Background execution (`--run`)**: Immediately starts executing the brief in an isolated Topic context (up to 3 concurrent auto-running Topics per Chat). Use `--run` when a task in your own scope is multi-step, noisy, or long-running and would otherwise bloat the main conversation; delegate to a specialist Agent instead when the work belongs to a different repository, machine, or specialist role.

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
