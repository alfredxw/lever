# Lever Product Analytics (PostHog)

Packaged release builds of Lever optionally send content-free product telemetry to **PostHog US Cloud** (shared project `685522`, endpoint `https://us.i.posthog.com/i/v0/e`).

The public capture-only token (`phc_...`) lives in `internal/analytics/project.go` and `site/public/analytics.js`. It grants ingestion only. Management keys (`phx_...` / `phs_...`) must never enter source code, build inputs, documentation, or Git history, and are blocked by `scripts/privacy_check.py`.

## Shared-Project Isolation (Project `685522`)

Because PostHog's Free plan allows one project per organization, Lever shares project `685522` with strict triple-layer isolation so existing dashboards (including Denova dashboard `2256487` and native Web Analytics) are never polluted:

| Dimension | Lever App | Lever Site |
| --- | --- | --- |
| **Event prefix** | `lever_*` (smoke: `lever_analytics_smoke_test`) | `lever_site.*` (uses `lever_site.pageview`, never `$pageview`) |
| **Core properties** | `product="lever"`, `source="lever_app"`, `schema_version=1`, `$lib="lever-app"`, `$lib_version=<app_version>` | `product="lever"`, `source="lever_site"`, `schema_version=1`, `$lib="lever-site"`, `$lib_version="1"` |
| **Person profile** | `$process_person_profile: false` | `$process_person_profile: false` |
| **Identity** | Random `lever_<UUIDv4>` in `<dataDir>/analytics.json` (`0600`) | Random `lever_site_<UUIDv7>` in `localStorage` (`lever_site_distinct_id`) |
| **Dashboard tag** | `lever-app-schema-1` (`Lever App｜产品分析`) | `lever-site-schema-1` (`Lever 官网｜访问与下载`) |

App and site identities are never linked. `Store.DeviceID` (the Ed25519 remote pairing identity) is never used as a telemetry ID.

## Consent, Release Gating, and Cross-Surface Boundaries

- **Desktop packaged releases (`desktop/` + `cmd/lever --desktop-attach`)**: Telemetry is available only when `app.isPackaged && !isDev && semver(version) && devOrigin == ""` (forwarded via `--packaged`, `--desktop-version`, and `--dev` when in dev mode).
  - On first launch (sequenced after the initial permission setup dialog) or upgrade, a non-modal disclosure banner (`AnalyticsNoticeDialog`) explains what is collected (including sanitized model IDs) and lets the user **Continue** or **Disable**. Nothing is sent before acknowledgement.
  - Users can toggle sharing anytime in **Settings → Storage → Privacy & diagnostics** (**Anonymous usage statistics**; zh-CN: **设置 → 存储 → 隐私与诊断 → 匿名使用统计**). Turning it off increments the generation fence, cancels in-flight HTTP requests, empties the 128-event bounded queue, and invalidates active run handles.
  - If `<dataDir>/analytics.json` is corrupt on startup, telemetry fails closed and stays disabled without interrupting startup. If saving a preference fails, collection is fenced off in memory.
  - Instances that already have rows in `runs` when first initialized are tagged `cohort_origin="existing_instance"` with `first_app_version="unknown"` and do not emit `lever_app_first_active`.
- **Source / dev builds (`cmd/lever`, `make desktop`, `--dev-origin`, `go test`)**: Always disabled (`available=false`). Attaching a `--dev-origin` to a running backend also calls `DisableAnalytics()`.
- **Mobile (iOS & Android)**: No native analytics SDK is bundled. Runs triggered from paired mobile apps execute on the host and are counted on the host as `surface="remote_lan"` or `surface="remote_cloud"`, governed by the host's toggle (note: remote note edits currently fall back to `surface="desktop"` on the host).
- **Self-hosted Relay & headless Node (`cmd/lever-relay`, `lever serve`)**: Disabled by default; no outbound telemetry requests are sent.
- **Public website (`site/`)**: Uses `site/public/analytics.js` with zero third-party SDK, active only on `alfredxw.github.io`, honoring `navigator.doNotTrack === "1"` and skipping `navigator.webdriver === true`.
- **CSP preserved**: Host (`internal/httpapi/server.go`) keeps `connect-src 'self'`; all app telemetry exits through the Go backend.

## Privacy Boundaries & Model Sanitization

**Collected (allowlist only)**:
- Common metadata: `app_version`, `os`, `arch`, UTC cohort metadata (`cohort_origin`, `cohort_date`, `first_seen_date`, `first_app_version`).
- Closed-enum event attributes: `feature_name`, `operation`, `runtime` (`codex`, `claude`, `pi`, `antigravity`, `dsh`, `acp`), `trigger`, `surface`, `mode`, `delivery`, `handoff`, `outcome`, `duration_ms`, `auto_retry_count`, ephemeral `run_id`, `action`, `setting_name`/`value`, `error_source`, `error_code`, `status_code`.
- **Sanitized `model` IDs on run events**:
  - Leading/trailing whitespace is trimmed first; empty value → `"default"`.
  - Allowed format: `^[A-Za-z0-9][A-Za-z0-9._:@/+[\]-]{0,119}$` (covers IDs such as `gpt-5.4`, `claude-opus-4-6[1m]`, `gemini-2.5-pro@20250101`, `openai/gpt-5.3-codex`, `ollama:llama3.3:70b`).
  - Any input with internal whitespace, `://`, `..`, backslashes, home paths (`users/`, `home/`), email addresses, token prefixes (`sk-`, `phc_`, `phx_`, `phs_`, `ghp_`, `gho_`, `ghu_`, `ghs_`, `ghr_`, `github_pat_`, `AKIA`, `ASIA`, `xox`, `eyJ` matched case-insensitively on `/`, `:`, `@`-delimited segments of length ≥ 12), or length > 120 → `"redacted"`.

**Never collected**: prompts, AI replies, code, diffs, notes, terminal output, clipboard, file/repo paths, URLs, Agent/Project/Topic/skill/external-plugin names, custom ACP commands, API keys, emails, Feishu IDs, raw error messages, or stack traces.

## Events

### App (`source="lever_app"`)

| Event | Trigger | Key properties |
| --- | --- | --- |
| `lever_app_first_seen` | Once per participating instance on first observed event | Cohort metadata |
| `lever_app_opened` | First authenticated UI open per backend process | `surface` (`desktop`/`web`) |
| `lever_app_first_active` | First effective user activity (`new_instance` only) | Cohort metadata |
| `lever_app_active_day` | First effective user activity per UTC day | Cohort metadata |
| `lever_feature_active` | First effective user use per feature per UTC day | `feature_name` |
| `lever_feature_used` | Admitted run, backend note create/save (`RecordCoreWork`), or debounced allowlisted frontend interaction | `feature_name`, `operation`, `trigger`, `surface`, plus run fields (`runtime`, `model`, `run_id`, `mode`, `delivery`, `handoff`, `auto_retry_count`) |
| `lever_run_completed` | Run terminal status `completed` | Run fields, `outcome="completed"`, `duration_ms` |
| `lever_run_failed` | Run terminal status `failed` | Run fields, `outcome="failed"`, `duration_ms`, `error_code` |
| `lever_run_ended` | Run terminal status `interrupted`, `paused`, or `unknown` | Run fields, `outcome`, `duration_ms` |
| `lever_app_activated` | First completed user core work per core feature (`chat`, `compare`, `works`) | `feature_name` |
| `lever_core_active_day` | First completed user core work per core feature per UTC day | `feature_name` |
| `lever_action_completed` | Discrete milestone action (`agent_created`, `topic_created`, `runtime_connected`, `worktree_created`, `native_session_resumed`, `device_paired_lan`, `automation_created`, `task_dispatched`, `plugin_installed`, `comparison_started`; `device_paired_cloud` is defined in schema and reserved) | `feature_name`, `action` |
| `lever_settings_changed` | Preference changed (`theme`, `language`, `permission_preset`, `follow_up_behavior`) | `setting_name`, `value` |
| `lever_app_error` | Allowlisted API 4xx/5xx (excluding 401 and cancelled), fixed frontend error kind, or recovered HTTP panic | `error_source`, `error_code`, `status_code`, `operation`, `feature_name` |

### Site (`source="lever_site"`)

- `lever_site.pageview`
- `lever_site.download_click` (`target`, `location`)
- `lever_site.prompt_copy` (`target`: currently emits `install`; `migrate` remains in the allowlist, `location`)
- `lever_site.github_click` (`location`, optional `target`)
- `lever_site.release_click` (`target`, `location`)
- `lever_site.docs_click` (`location`, optional `target` filtered by `TARGETS` allowlist in `site/public/analytics.js`)

## Delivery Semantics

Delivery is best effort: single 128-slot in-memory queue, 5-second HTTP timeout, no disk buffering or offline backfill; on backend shutdown, in-flight HTTP requests are cancelled and `Close()` waits at most 1 second for the background worker goroutine to exit (queued unsent events are dropped). Primary DAU/WAU/MAU queries use `lever_feature_used` filtered to `trigger="user"` so automated jobs, delegations, retries, and compaction never inflate user counts.

## Managing Cloud Dashboards

Managed private dashboards in shared project `685522` (timezone `UTC`):

- **Lever App｜产品分析** (`lever-app-schema-1`, 18 insights): `https://us.posthog.com/project/685522/dashboard/2466615`
- **Lever 官网｜访问与下载** (`lever-site-schema-1`, 7 insights): `https://us.posthog.com/project/685522/dashboard/2466619`

Use `scripts/configure-posthog.mjs` (Node 24+):

```sh
# Offline plan preview (no credentials or network required)
node scripts/configure-posthog.mjs --plan

# Validate read-only HogQL fixtures and query definitions against project 685522
POSTHOG_PERSONAL_API_KEY=... node scripts/configure-posthog.mjs --verify

# Idempotently create or update Lever's two tagged private dashboards
POSTHOG_PERSONAL_API_KEY=... node scripts/configure-posthog.mjs --apply
```

For manual live ingestion smoke tests, send `event="lever_analytics_smoke_test"` with `source="lever_app_test"` and `distinct_id="lever_test_<UUID>"` so production dashboards automatically exclude it.
