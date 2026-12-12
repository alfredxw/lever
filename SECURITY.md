# Security Model

Lever Host is a local-first orchestration daemon running as your OS user. **Lever Host is not an OS process sandbox**: local agent subprocesses, terminals, and local plugin executables inherit the privileges of the OS user running Lever unless isolated by the underlying runtime or an outer boundary.

## What Lever enforces

1. **Provider-native sandboxes & Git worktrees**: Lever forwards permission levels directly to each runtime's native sandbox and approval system (for example Codex `read-only` / `workspace-write`, Claude Code permissions/sandbox, and Antigravity terminal sandbox) and isolates parallel work with Git worktrees.
2. **Scoped capability tokens & approval gates**: Each agent turn receives an execution-scoped token (`LEVER_EXECUTION_TOKEN`) routed through a allowlisted loopback relay (`agentCLIRelay`) and unified CLI approval policy (`cli_policy`). Operator CLI access requires the private `cli-operator.token` file; remote nodes and Hub clients authenticate with explicit paired credentials and role scopes.
3. **Browser sandbox for custom views & previews**: Plugin view pages run on an isolated loopback origin inside a sandboxed `<iframe>` with strict `Content-Security-Policy` (`connect-src` restricted to `'self'` plus manifest-declared `connectOrigins`) and an explicit `MessageChannel` permission bridge. Untrusted file previews are served with `Content-Security-Policy: sandbox; default-src 'none'`.
4. **Trust-on-install for local plugin executables**: Packages declaring local commands (`providers`, `channels`, `eventSources`, `taskSources`, `resourceSources`, or view `backend: action-stdio-v1`) show their source and launch commands for review before installing or updating. Lever strips its own control-plane environment variables before spawning external plugin commands, but does not wrap them in a custom OS sandbox—only install packages with local executables that you trust.

## What is not a security boundary

- **Host filesystem & network for unsandboxed runtimes or local plugin binaries**: When a runtime runs in full-access mode or a plugin executes a local command, it can read/write files and access networks reachable by the OS user running Lever.
- **Strong isolation**: If you need hard filesystem, credential, or network containment for autonomous agents or untrusted repositories, run the Lever Host node inside a dedicated OS user, container, or VM and connect to it as a remote node.
