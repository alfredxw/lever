package provider

import (
	"encoding/json"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"lever/internal/model"
)

const claudeEntrypoint = "lever"

// applyClaudeEnvironment isolates Lever-launched Claude processes from any host
// Claude session and labels them with Lever's entrypoint unless overridden in
// the profile's settings.json.
func applyClaudeEnvironment(cmd *exec.Cmd, config model.Provider) {
	hadChildSession := envValue(cmd.Env, "CLAUDE_CODE_CHILD_SESSION") != ""
	cmd.Env = slices.DeleteFunc(cmd.Env, func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(key) {
		case "CLAUDE_CODE_ENTRYPOINT",
			"CLAUDECODE",
			"CLAUDE_CODE_SESSION_ID",
			"CLAUDE_CODE_HOST_SESSION_ID",
			"CLAUDE_CODE_CHILD_SESSION",
			"CLAUDE_CODE_SESSION_ATTENDED",
			"CLAUDE_CODE_MESSAGING_SOCKET",
			"CLAUDE_CODE_MESSAGING_TOKEN",
			"CLAUDE_CODE_EXECPATH",
			"CLAUDE_CODE_DESKTOP_APP_VERSION",
			"CLAUDE_EFFORT",
			"CLAUDE_PID",
			"CLAUDE_AGENT_SDK_VERSION",
			"CLAUDE_PLUGIN_DATA",
			"ELECTRON_RUN_AS_NODE":
			return true
		}
		return false
	})
	cmd.Env = append(cmd.Env, "CLAUDE_CODE_ENTRYPOINT="+claudeProcessEntrypoint(config))
	if hadChildSession && envValue(cmd.Env, "CLAUDE_CODE_FORCE_SESSION_PERSISTENCE") == "" {
		cmd.Env = append(cmd.Env, "CLAUDE_CODE_FORCE_SESSION_PERSISTENCE=1")
	}
}

// applyClaudeGatewayEnv sets safe defaults when talking to a non-Anthropic
// ANTHROPIC_BASE_URL proxy/gateway unless the user explicitly configured them.
func applyClaudeGatewayEnv(cmd *exec.Cmd) {
	rawBase := strings.TrimSpace(envValue(cmd.Env, "ANTHROPIC_BASE_URL"))
	if rawBase == "" {
		return
	}
	parsed, err := url.Parse(rawBase)
	if err != nil || parsed.Hostname() == "" || strings.EqualFold(parsed.Hostname(), "api.anthropic.com") {
		return
	}
	if envValue(cmd.Env, "ENABLE_TOOL_SEARCH") == "" {
		cmd.Env = append(cmd.Env, "ENABLE_TOOL_SEARCH=false")
	}
	if envValue(cmd.Env, "CLAUDE_CODE_DISABLE_REFUSAL_FALLBACK") == "" {
		cmd.Env = append(cmd.Env, "CLAUDE_CODE_DISABLE_REFUSAL_FALLBACK=1")
	}
}

// ClaudeUsesNativeToolSearch reports whether a Claude Code connection will keep
// native Tool Search enabled (direct official Anthropic endpoint without an
// explicit ENABLE_TOOL_SEARCH=false override). Non-Claude providers and Claude
// connections routed through third-party proxies return false so Lever's host
// MCP hub can handle progressive tool disclosure instead.
func ClaudeUsesNativeToolSearch(config model.Provider) bool {
	if config.Type != "claude" {
		return false
	}
	env := slices.Clone(os.Environ())
	if config.ManagedProfile || config.ShadowHome != "" {
		env = slices.DeleteFunc(env, func(entry string) bool {
			key, _, _ := strings.Cut(entry, "=")
			switch strings.ToUpper(key) {
			case "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL", "CLAUDE_CODE_OAUTH_TOKEN",
				"CLAUDE_CODE_OAUTH_TOKEN_FILE_DESCRIPTOR", "CLAUDE_CODE_API_KEY_FILE_DESCRIPTOR",
				"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY":
				return true
			}
			return false
		})
	}
	for k, v := range config.Env {
		env = setEnv(env, k+"="+v)
	}
	envVal := func(name string) string {
		return strings.TrimSpace(envValue(env, name))
	}
	isTruthy := func(raw string) bool {
		v := strings.ToLower(strings.TrimSpace(raw))
		return v != "false" && v != "0" && v != "off" && v != "no"
	}
	isCustomGateway := func(rawBase string) bool {
		if rawBase == "" {
			return false
		}
		parsed, err := url.Parse(rawBase)
		return err != nil || parsed.Hostname() == "" || !strings.EqualFold(parsed.Hostname(), "api.anthropic.com")
	}

	// Process env + Provider.Env take precedence and mirror applyClaudeGatewayEnv
	// (which injects ENABLE_TOOL_SEARCH=false whenever ANTHROPIC_BASE_URL points
	// to a non-Anthropic host and ENABLE_TOOL_SEARCH is not explicitly set).
	if raw := envVal("ENABLE_TOOL_SEARCH"); raw != "" {
		return isTruthy(raw)
	}
	if isCustomGateway(envVal("ANTHROPIC_BASE_URL")) {
		return false
	}

	var settingsEnv map[string]string
	if dir := ConfigurationDirectory(config); dir != "" {
		var settings struct {
			Env map[string]string `json:"env"`
		}
		if readSharedJSON(filepath.Join(dir, "settings.json"), &settings) == nil {
			settingsEnv = settings.Env
		}
	}
	if settingsEnv != nil {
		if raw := strings.TrimSpace(settingsEnv["ENABLE_TOOL_SEARCH"]); raw != "" {
			return isTruthy(raw)
		}
		if isCustomGateway(strings.TrimSpace(settingsEnv["ANTHROPIC_BASE_URL"])) {
			return false
		}
	}
	return true
}

func isDefaultClaudeConfigDir(dir string) bool {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return false
	}
	def := filepath.Join(home, ".claude")
	cleanDir := filepath.Clean(expandUserHome(dir))
	if cleanDir == filepath.Clean(def) {
		return true
	}
	rDir, err1 := filepath.EvalSymlinks(cleanDir)
	rDef, err2 := filepath.EvalSymlinks(def)
	return err1 == nil && err2 == nil && rDir == rDef
}

// parseClaudeAuthStatusJSON strips ANSI escapes and extracts the last JSON
// object containing a boolean loggedIn field (ignoring any shell banners).
func parseClaudeAuthStatusJSON(data []byte) (loggedIn bool, ok bool) {
	text := stripVTControl(string(data))
	var status struct {
		LoggedIn *bool `json:"loggedIn"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(text)), &status) == nil && status.LoggedIn != nil {
		return *status.LoggedIn, true
	}
	for i := len(text) - 1; i >= 0; i-- {
		if text[i] != '{' {
			continue
		}
		var candidate struct {
			LoggedIn *bool `json:"loggedIn"`
		}
		dec := json.NewDecoder(strings.NewReader(text[i:]))
		if dec.Decode(&candidate) == nil && candidate.LoggedIn != nil {
			return *candidate.LoggedIn, true
		}
	}
	return false, false
}

func applyClaudeMemoryEnv(cmd *exec.Cmd, disableNativeMemory bool) {
	if !disableNativeMemory {
		return
	}
	cmd.Env = slices.DeleteFunc(cmd.Env, func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		return strings.EqualFold(key, "CLAUDE_CODE_DISABLE_AUTO_MEMORY")
	})
	cmd.Env = append(cmd.Env, "CLAUDE_CODE_DISABLE_AUTO_MEMORY=1")
}

// claudeProcessEntrypoint resolves the entrypoint for a Claude Code process.
// Claude Code reads CLAUDE_CODE_ENTRYPOINT only from the process environment
// (ignoring settings.json's env block), so Lever applies a user's explicit
// settings.json override itself and otherwise identifies processes as "lever".
func claudeProcessEntrypoint(config model.Provider) string {
	if dir := ConfigurationDirectory(config); dir != "" {
		var settings struct {
			Env map[string]string `json:"env"`
		}
		if readSharedJSON(filepath.Join(dir, "settings.json"), &settings) == nil {
			if value := strings.TrimSpace(settings.Env["CLAUDE_CODE_ENTRYPOINT"]); value != "" {
				return value
			}
		}
	}
	return claudeEntrypoint
}

func claudeManagedBaseDir() string {
	switch runtime.GOOS {
	case "darwin":
		return "/Library/Application Support/ClaudeCode"
	case "windows":
		if pf := os.Getenv("ProgramFiles"); pf != "" {
			return filepath.Join(pf, "ClaudeCode")
		}
		return `C:\Program Files\ClaudeCode`
	default:
		return "/etc/claude-code"
	}
}

// managed-mcp.json excludes other MCP configs and forbids --strict-mcp-config.
func hasClaudeManagedMCPConfig() bool {
	info, err := os.Stat(filepath.Join(claudeManagedBaseDir(), "managed-mcp.json"))
	return err == nil && !info.IsDir()
}

func claudeProbeFlags(isolateSettings bool) []string {
	flags := []string{"--no-session-persistence", "--tools", ""}
	if !hasClaudeManagedMCPConfig() {
		flags = append(flags, "--strict-mcp-config")
	}
	if isolateSettings {
		flags = append(flags, "--setting-sources", "")
	}
	return flags
}

func applyClaudeProbeEnv(cmd *exec.Cmd) {
	cmd.Env = setEnv(cmd.Env,
		"ENABLE_CLAUDEAI_MCP_SERVERS=false",
		"CLAUDE_CODE_AUTO_CONNECT_IDE=0",
		"CLAUDE_CODE_IDE_SKIP_AUTO_INSTALL=1",
	)
}

func expandUserHome(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") || (runtime.GOOS == "windows" && strings.HasPrefix(path, `~\`)) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, path[1:])
		}
	}
	return path
}

func parseClaudeSettingsArg(raw string) (object, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, false
	}
	var data []byte
	if strings.HasPrefix(trimmed, "{") {
		data = []byte(trimmed)
	} else {
		var err error
		data, err = os.ReadFile(expandUserHome(trimmed))
		if err != nil {
			return nil, false
		}
	}
	var parsed object
	if json.Unmarshal(data, &parsed) != nil || parsed == nil {
		return nil, false
	}
	return parsed, true
}

func mergeClaudeSettings(base, overlay object) object {
	if len(base) == 0 && len(overlay) == 0 {
		return object{}
	}
	out := object{}
	maps.Copy(out, base)
	for k, v := range overlay {
		if k == "env" {
			if baseEnv, ok := out["env"].(map[string]any); ok {
				if overEnv, ok := v.(map[string]any); ok {
					mergedEnv := maps.Clone(baseEnv)
					maps.Copy(mergedEnv, overEnv)
					out["env"] = mergedEnv
					continue
				}
			}
		}
		out[k] = v
	}
	return out
}

func mergeClaudeSettingsInArgs(userSettings object, args []string) []string {
	if len(userSettings) == 0 {
		return args
	}
	out := slices.Clone(args)
	for i := len(out) - 1; i >= 0; i-- {
		if out[i] == "--settings" && i+1 < len(out) {
			if cur, ok := parseClaudeSettingsArg(out[i+1]); ok {
				out[i+1] = pretty(mergeClaudeSettings(userSettings, cur))
				return out
			}
		} else if raw, ok := strings.CutPrefix(out[i], "--settings="); ok {
			if cur, ok := parseClaudeSettingsArg(raw); ok {
				out[i] = "--settings=" + pretty(mergeClaudeSettings(userSettings, cur))
				return out
			}
		}
	}
	return append(out, "--settings", pretty(userSettings))
}

// extractClaudeUserArgs strips user --settings and --append-system-prompt(-file)
// flags from Provider.Args so Lever can merge them instead of silently
// overwriting them (Claude CLI keeps only the last --settings, and initialize's
// appendSystemPrompt overwrites CLI append flags).
func extractClaudeUserArgs(args []string) (filtered []string, userSettings object, extraPrompt string) {
	if len(args) == 0 {
		return nil, nil, ""
	}
	filtered = make([]string, 0, len(args))
	var promptFiles, promptInline []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			filtered = append(filtered, args[i:]...)
			break
		}
		switch {
		case arg == "--settings" && i+1 < len(args):
			if parsed, ok := parseClaudeSettingsArg(args[i+1]); ok {
				userSettings = mergeClaudeSettings(userSettings, parsed)
				i++
				continue
			}
		case strings.HasPrefix(arg, "--settings="):
			if parsed, ok := parseClaudeSettingsArg(strings.TrimPrefix(arg, "--settings=")); ok {
				userSettings = mergeClaudeSettings(userSettings, parsed)
				continue
			}
		case arg == "--append-system-prompt" && i+1 < len(args):
			if text := strings.TrimSpace(args[i+1]); text != "" {
				promptInline = append(promptInline, text)
			}
			i++
			continue
		case strings.HasPrefix(arg, "--append-system-prompt="):
			if text := strings.TrimSpace(strings.TrimPrefix(arg, "--append-system-prompt=")); text != "" {
				promptInline = append(promptInline, text)
			}
			continue
		case arg == "--append-system-prompt-file" && i+1 < len(args):
			if data, err := os.ReadFile(expandUserHome(args[i+1])); err == nil {
				text := strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")
				if strings.TrimSpace(text) != "" {
					promptFiles = append(promptFiles, text)
				}
				i++
				continue
			}
		case strings.HasPrefix(arg, "--append-system-prompt-file="):
			if data, err := os.ReadFile(expandUserHome(strings.TrimPrefix(arg, "--append-system-prompt-file="))); err == nil {
				text := strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")
				if strings.TrimSpace(text) != "" {
					promptFiles = append(promptFiles, text)
				}
				continue
			}
		}
		filtered = append(filtered, arg)
	}
	parts := append(promptFiles, promptInline...)
	return filtered, userSettings, strings.Join(parts, "\n\n")
}

func combineClaudeInstructions(base, extra string) string {
	base = strings.TrimSpace(base)
	extra = strings.TrimSpace(extra)
	switch {
	case base == "":
		return extra
	case extra == "":
		return base
	default:
		return base + "\n\n" + extra
	}
}

func claudeManagedSettingsPaths() []string {
	base := claudeManagedBaseDir()
	paths := []string{filepath.Join(base, "managed-settings.json")}
	if entries, err := os.ReadDir(filepath.Join(base, "managed-settings.d")); err == nil {
		var dropIns []string
		for _, entry := range entries {
			name := entry.Name()
			if !entry.IsDir() && strings.HasSuffix(name, ".json") && !strings.HasPrefix(name, ".") {
				dropIns = append(dropIns, filepath.Join(base, "managed-settings.d", name))
			}
		}
		slices.Sort(dropIns)
		paths = append(paths, dropIns...)
	}
	return paths
}

func claudeSettingDisabled(doc object, key string) bool {
	if doc == nil {
		return false
	}
	if strings.EqualFold(str(doc[key]), "disable") {
		return true
	}
	return strings.EqualFold(str(obj(doc["permissions"])[key]), "disable")
}

// resolveClaudePermissionMode checks local, remote, user --settings, and managed
// policy layers to downgrade disabled bypassPermissions or auto modes before launch.
func resolveClaudePermissionMode(config model.Provider, userSettings object, requested string) string {
	if requested != "bypassPermissions" && requested != "auto" {
		return requested
	}
	var docs []object
	if dir := ConfigurationDirectory(config); dir != "" {
		for _, name := range []string{"settings.json", "remote-settings.json"} {
			var doc object
			if readSharedJSON(filepath.Join(dir, name), &doc) == nil && doc != nil {
				docs = append(docs, doc)
			}
		}
	}
	if userSettings != nil {
		docs = append(docs, userSettings)
	}
	for _, path := range claudeManagedSettingsPaths() {
		var doc object
		if readSharedJSON(path, &doc) == nil && doc != nil {
			docs = append(docs, doc)
		}
	}
	bypassDisabled, autoDisabled := false, false
	for _, doc := range docs {
		if claudeSettingDisabled(doc, "disableBypassPermissionsMode") {
			bypassDisabled = true
		}
		if claudeSettingDisabled(doc, "disableAutoMode") {
			autoDisabled = true
		}
	}
	mode := requested
	if mode == "bypassPermissions" && bypassDisabled {
		mode = "auto"
	}
	if mode == "auto" && autoDisabled {
		mode = "default"
	}
	return mode
}

// claudeModeFallbackAllowed permits Claude's default "auto" mode to fall back
// to a strictly more restrictive approval mode (e.g. on API key or non-Auto plans)
// without ever relaxing security constraints.
func claudeModeFallbackAllowed(requested, reported string) bool {
	return requested == "auto" && (reported == "default" || reported == "acceptEdits")
}
