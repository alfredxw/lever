---
name: lever-cua
description: Operate native desktop apps on this host with the installed cua-driver CLI. Use Lever's selected browser integration for web tasks.
---

Use the native `cua-driver` executable in the shell. Keep the current driver and permission settings. Never change grants, restart the daemon or bypass a denied action.

1. Locate the intended app and window with `cua-driver call list_apps '{}'` and `cua-driver call list_windows '{"pid":123}'`. Replace example IDs with the live values.
2. Use `cua-driver list-tools` to find an operation and `cua-driver describe TOOL` to check its current arguments. Run `cua-driver call TOOL 'JSON_OBJECT'` or pipe a JSON object on stdin. Avoid putting sensitive values in command arguments.
3. Inspect the target with `cua-driver call get_window_state '{"pid":123,"window_id":456}' --screenshot-out-file PATH`. Use a fresh private temporary path outside the repository. Read the resulting image with the image viewer when needed, then remove only your own temporary captures. Never dump base64 into chat.
4. Prefer window-scoped actions and fresh element tokens. Verify the resulting state before continuing. If the target changed or the result is uncertain, inspect again before any further input. Never repeat a potentially completed action blindly.
5. If disconnected, check `cua-driver status`. Report permission or connection failures and stop desktop input. Lever reselects the integration on the next turn.
