# Security Model

Lever Host is a local-first orchestration daemon running as your OS user. **Lever Host is not an OS process sandbox**: local agent subprocesses, terminals, and local plugin executables inherit the privileges of the OS user running Lever unless isolated by the underlying runtime or an outer boundary.

## What Lever enforces

1. **Provider-native sandboxes & Git worktrees**: Lever forwards permission levels directly to each runtime's native sandbox and approval system (for example Codex `read-only` / `workspace-write`, Claude Code permissions/sandbox, and Antigravity terminal sandbox) and isolates parallel work with Git worktrees.
2. **Scoped capability tokens & approval gates**: Each agent turn receives an execution-scoped token (`LEVER_EXECUTION_TOKEN`) routed through an allowlisted loopback relay (`agentCLIRelay`) and unified CLI approval policy (`cli_policy`). Operator CLI access requires the private `cli-operator.token` file; remote devices authenticate with per-device Ed25519 identities and explicit role/permission scopes.
3. **Zero-Knowledge Blind Relay & End-to-End Encryption (`mtls-v1` / `web-e2ee-v2`)**: Remote traffic across LAN, **Lever Cloud**, or a self-hosted Standalone Blind Relay (`lever-relay`) is always end-to-end encrypted directly between peers:
   - Native clients (Desktop, headless `lever-node`, iOS, Android) establish mutually authenticated TLS 1.3 (`mtls-v1`) directly with the target Host.
   - Browser clients (Cloud Web and the bundled Relay Web workbench) establish an end-to-end encrypted session (`web-e2ee-v2`: ephemeral X25519 ECDH + HKDF-SHA256 + AES-256-GCM framing bound to Ed25519 peer identities).
   - `lever-relay` is a stateless blind forwarder with no account/chat database and no decryption keys (supporting optional encrypted offline dropbox blobs, opaque push wake forwarding, and SPKI TLS pinning for self-signed standalone deployments).
   - In Lever Cloud mode, the control plane (`lever-cloud`) handles login, device discovery, and rotating Ed25519-signed relay admission tickets, while device trust is anchored in a client-signed **Ed25519 root-to-device endorsement chain** verified end-to-end by peers—so neither the control plane nor any relay can inject an unendorsed device or decrypt workspace data.
4. **Browser sandbox for custom views & previews**: Plugin view pages run on an isolated loopback origin inside a sandboxed `<iframe>` with strict `Content-Security-Policy` (`connect-src` restricted to `'self'` plus manifest-declared `connectOrigins`) and an explicit `MessageChannel` permission bridge. Untrusted file previews are served with `Content-Security-Policy: sandbox; default-src 'none'`.
5. **Trust-on-install for local plugin executables**: Packages declaring local commands (`providers`, `channels`, `eventSources`, `taskSources`, `resourceSources`, or view `backend: action-stdio-v1`) show their source and launch commands for review before installing or updating. Lever strips its own control-plane environment variables before spawning external plugin commands, but does not wrap them in a custom OS sandbox—only install packages with local executables that you trust.

## What is not a security boundary

- **Host filesystem & network for unsandboxed runtimes or local plugin binaries**: When a runtime runs in full-access mode or a plugin executes a local command, it can read/write files and access networks reachable by the OS user running Lever.
- **Strong isolation**: If you need hard filesystem, credential, or network containment for autonomous agents or untrusted repositories, run the Lever Host node inside a dedicated OS user, container, or VM and connect to it as a remote node.
