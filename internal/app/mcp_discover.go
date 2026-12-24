package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/BurntSushi/toml"
	"lever/internal/model"
	"lever/internal/provider"
	"lever/internal/store"
)

var (
	mcpSecretKeyRe = regexp.MustCompile(`(?i)(^|[_-])(token|secret|password|passwd|pwd|api[_-]?key|access[_-]?key|private[_-]?key|auth|authorization|cookie|credential|dsn|connection[_-]?string|database[_-]?url|database[_-]?uri)($|[_-])`)
	mcpSanitizeRe  = regexp.MustCompile(`[^a-z0-9_-]+`)
	mcpLeadTrimRe  = regexp.MustCompile(`^[^a-z0-9]+`)
)

type discoveredRawEntry struct {
	meta          model.DiscoveredMCPServer
	secretEnv     map[string]string
	secretHeaders map[string]string
	disabledTools []string
}

type discoverySource struct {
	id      string
	label   string
	relPath string
	display string
	format  string // "json" | "codex-toml"
}

var externalMCPSources = []discoverySource{
	{
		id:      "claude",
		label:   "Claude Code",
		relPath: ".claude.json",
		display: "~/.claude.json",
		format:  "json",
	},
	{
		id:      "claude-settings",
		label:   "Claude Code",
		relPath: filepath.Join(".claude", "settings.json"),
		display: "~/.claude/settings.json",
		format:  "json",
	},
	{
		id:      "codex",
		label:   "Codex",
		relPath: filepath.Join(".codex", "config.toml"),
		display: "~/.codex/config.toml",
		format:  "codex-toml",
	},
	{
		id:      "antigravity",
		label:   "Antigravity",
		relPath: filepath.Join(".gemini", "antigravity", "mcp_config.json"),
		display: "~/.gemini/antigravity/mcp_config.json",
		format:  "json",
	},
	{
		id:      "antigravity-cli",
		label:   "Antigravity",
		relPath: filepath.Join(".gemini", "antigravity-cli", "mcp_config.json"),
		display: "~/.gemini/antigravity-cli/mcp_config.json",
		format:  "json",
	},
}

func looksLikeMCPSecretKey(key string) bool {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	return lower == "authorization" || lower == "x-api-key" || mcpSecretKeyRe.MatchString(trimmed)
}

func sanitizeDiscoveredMCPID(raw string) string {
	cleaned := strings.ToLower(strings.TrimSpace(raw))
	cleaned = mcpSanitizeRe.ReplaceAllString(cleaned, "-")
	cleaned = mcpLeadTrimRe.ReplaceAllString(cleaned, "")
	if len(cleaned) > 64 {
		cleaned = cleaned[:64]
	}
	return cleaned
}

// AutomationEnvironment returns lightweight, non-sensitive host availability
// and live readiness signals for browser and desktop control setup guidance.
func (a *App) AutomationEnvironment(ctx context.Context) model.AutomationEnvironment {
	if ctx == nil {
		ctx = context.Background()
	}
	cfg := a.cuaInstallerCfg()
	chromeCfg := a.chromePreflightCfg()
	_, npxErr := cfg.lookExecutable("npx")
	_, cuaErr := cfg.lookExecutable("cua-driver")
	installable, reason := cuaInstallCapabilityFor(cfg.goos, cfg.goarch, cfg.lookExecutable, cfg.dirWritable)
	exePath, _ := os.Executable()

	chromeServer := provider.ManagedMCPServer{
		ID:        "chrome-devtools",
		Transport: "stdio",
		Command:   "npx",
		Args:      []string{"-y", "chrome-devtools-mcp@latest", "--autoConnect"},
	}
	if a != nil && a.Store != nil {
		if saved, err := store.Get[model.MCPServer](ctx, a.Store.ReadDB(), "SELECT data FROM mcp_servers WHERE id=?", "chrome-devtools"); err == nil {
			chromeServer = provider.ManagedMCPServer{
				ID:        saved.ID,
				Transport: saved.Transport,
				Command:   saved.Command,
				Args:      append([]string(nil), saved.Args...),
			}
		}
	}

	var (
		wg          sync.WaitGroup
		macHostApp  string
		macIsDev    bool
		chromeReady *model.ChromeReadiness
		cuaPerms    *model.CuaPermissionsReadiness
	)

	wg.Add(1)
	go func() {
		defer wg.Done()
		var ancestors []string
		if chromeCfg.goos == "darwin" && chromeCfg.ancestorComms != nil {
			ancestors = chromeCfg.ancestorComms(ctx)
		}
		macHostApp, macIsDev = detectMacHostAppDetails(chromeCfg.goos, exePath, os.Getenv("TERM_PROGRAM"), ancestors)
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		if r, ok := checkChromeDevToolsReadiness(ctx, chromeServer, chromeCfg); ok {
			chromeReady = r
		}
	}()

	if cuaErr == nil && cfg.goos == "darwin" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cuaPerms = probeCuaPermissionsStatus(ctx, cfg)
		}()
	}

	wg.Wait()

	browserCLI, _ := a.browserCLI(ctx)
	return model.AutomationEnvironment{
		BrowserCLI:             browserCLI,
		BrowserTokenSaved:      a.hasBrowserToken(),
		EgoLite:                a.probeEgoLiteStatus(),
		OS:                     cfg.goos,
		Arch:                   cfg.goarch,
		NpxAvailable:           npxErr == nil,
		MacHostApp:             macHostApp,
		MacHostAppIsDev:        macIsDev,
		CuaDriverAvailable:     cuaErr == nil,
		CuaDriverInstallable:   installable,
		CuaDriverInstallReason: reason,
		Chrome:                 chromeReady,
		CuaPermissions:         cuaPerms,
	}
}

func macPrivacySettingsURL(pane string) (string, error) {
	switch strings.TrimSpace(pane) {
	case "accessibility":
		return "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility", nil
	case "screenRecording":
		return "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture", nil
	case "filesAndFolders":
		return "x-apple.systempreferences:com.apple.preference.security?Privacy_FilesAndFolders", nil
	case "fullDiskAccess":
		return "x-apple.systempreferences:com.apple.preference.security?Privacy_AllFiles", nil
	default:
		return "", invalid("Unsupported privacy pane")
	}
}

// OpenMacPrivacySettings opens one allowlisted macOS Privacy & Security pane on
// the local host machine.
func (a *App) OpenMacPrivacySettings(pane string) error {
	if runtime.GOOS != "darwin" {
		return invalid("macOS Privacy & Security settings are only available on macOS")
	}
	target, err := macPrivacySettingsURL(pane)
	if err != nil {
		return err
	}
	cmd := exec.Command("open", target)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("open System Settings: %w", err)
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func chromeChannelFromArgs(args []string) string {
	for i := 0; i < len(args); i++ {
		arg := strings.TrimSpace(args[i])
		if arg == "" {
			continue
		}
		flagName, flagVal, hasEq := strings.Cut(arg, "=")
		if strings.ToLower(flagName) != "--channel" {
			continue
		}
		val := flagVal
		if !hasEq && i+1 < len(args) {
			i++
			val = args[i]
		}
		if trimmed := strings.ToLower(strings.TrimSpace(val)); trimmed != "" {
			return trimmed
		}
	}
	return "stable"
}

func chromeLaunchCommand(goos, channel string, lookPath func(string) (string, error)) (string, []string, bool) {
	ch := strings.ToLower(strings.TrimSpace(channel))
	switch goos {
	case "darwin":
		appName := "Google Chrome"
		switch ch {
		case "beta":
			appName = "Google Chrome Beta"
		case "dev":
			appName = "Google Chrome Dev"
		case "canary":
			appName = "Google Chrome Canary"
		}
		return "open", []string{"-a", appName}, true
	case "linux":
		var candidates []string
		switch ch {
		case "beta":
			candidates = []string{"google-chrome-beta", "google-chrome"}
		case "dev":
			candidates = []string{"google-chrome-unstable", "google-chrome"}
		case "canary":
			candidates = []string{"google-chrome-canary", "google-chrome"}
		default:
			candidates = []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser"}
		}
		for _, bin := range candidates {
			if p, err := lookPath(bin); err == nil && strings.TrimSpace(p) != "" {
				return p, nil, true
			}
		}
		return "", nil, false
	case "windows":
		return "cmd", []string{"/C", "start", "", "chrome"}, true
	default:
		return "", nil, false
	}
}

// OpenChromeBrowser activates or launches the local Google Chrome application
// matching the configured chrome-devtools MCP channel. Chromium intentionally
// blocks external navigation to chrome:// URLs, so the UI copies the inspect
// URL and brings Chrome to the foreground for immediate paste.
func (a *App) OpenChromeBrowser(ctx context.Context) error {
	channel := "stable"
	if servers, err := a.MCPServers(ctx); err == nil {
		for _, srv := range servers {
			if srv.ID == "chrome-devtools" {
				channel = chromeChannelFromArgs(srv.Args)
				break
			}
		}
	}

	name, args, ok := chromeLaunchCommand(runtime.GOOS, channel, exec.LookPath)
	if !ok {
		return invalid("Google Chrome was not found on this machine")
	}

	if runtime.GOOS == "darwin" {
		runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if err := exec.CommandContext(runCtx, name, args...).Run(); err != nil {
			return fmt.Errorf("activate Chrome: %w", err)
		}
		return nil
	}

	cmd := exec.Command(name, args...)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("launch Chrome: %w", err)
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// DiscoverExternalMCPServers scans user-home CLI config files read-only and
// returns sanitized MCP server entries without secret values.
func (a *App) DiscoverExternalMCPServers(ctx context.Context) ([]model.DiscoveredMCPServer, error) {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return []model.DiscoveredMCPServer{}, nil
	}
	return a.discoverExternalMCPServersInHome(ctx, home)
}

func (a *App) discoverExternalMCPServersInHome(ctx context.Context, home string) ([]model.DiscoveredMCPServer, error) {
	existing, err := a.MCPServers(ctx)
	if err != nil {
		return nil, err
	}
	managedIDs := make(map[string]bool, len(existing))
	for _, srv := range existing {
		managedIDs[srv.ID] = true
	}

	rawEntries := scanExternalMCPConfigs(home)
	out := make([]model.DiscoveredMCPServer, 0, len(rawEntries))
	for _, entry := range rawEntries {
		meta := entry.meta
		meta.AlreadyManaged = managedIDs[meta.SuggestedID]
		out = append(out, meta)
	}
	return out, nil
}

// ImportDiscoveredMCPServer re-reads one entry from the host's CLI config and
// registers it as a Lever-managed MCP server, writing secret env/headers
// directly into the 0600 secrets file without sending secret values over HTTP.
func (a *App) ImportDiscoveredMCPServer(ctx context.Context, in model.ImportDiscoveredMCPInput) (model.MCPServer, error) {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return model.MCPServer{}, invalid("Cannot resolve user home directory")
	}
	return a.importDiscoveredMCPServerFromHome(ctx, home, in)
}

func (a *App) importDiscoveredMCPServerFromHome(ctx context.Context, home string, in model.ImportDiscoveredMCPInput) (model.MCPServer, error) {
	source := strings.TrimSpace(in.Source)
	key := strings.TrimSpace(in.Key)
	if source == "" || key == "" {
		return model.MCPServer{}, invalid("source and key are required")
	}
	var match *discoveredRawEntry
	for _, entry := range scanExternalMCPConfigs(home) {
		if entry.meta.Source == source && entry.meta.Key == key {
			copyEntry := entry
			match = &copyEntry
			break
		}
	}
	if match == nil {
		return model.MCPServer{}, notFound(fmt.Sprintf("Discovered MCP server %q in %s not found", key, source))
	}

	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = match.meta.SuggestedID
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = match.meta.Name
	}
	enabled := !match.meta.Disabled
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	authMode := ""
	if match.meta.OAuth {
		authMode = model.MCPAuthModeOAuth
	}
	return a.CreateMCPServer(ctx, model.MCPServerInput{
		ID:            id,
		Name:          name,
		Description:   strings.TrimSpace(in.Description),
		Transport:     match.meta.Transport,
		Enabled:       enabled,
		AgentScope:    strings.TrimSpace(in.AgentScope),
		AuthMode:      authMode,
		DisabledTools: match.disabledTools,
		Command:       match.meta.Command,
		Args:          match.meta.Args,
		Env:           match.meta.Env,
		SecretEnv:     match.secretEnv,
		URL:           match.meta.URL,
		Headers:       match.meta.Headers,
		SecretHeaders: match.secretHeaders,
	})
}

func scanExternalMCPConfigs(home string) []discoveredRawEntry {
	var out []discoveredRawEntry
	seen := map[string]bool{}
	for _, src := range externalMCPSources {
		data, err := os.ReadFile(filepath.Join(home, src.relPath))
		if err != nil || len(data) == 0 || len(data) > 4<<20 {
			continue
		}
		var entries []discoveredRawEntry
		switch src.format {
		case "json":
			entries = parseJSONMCPConfig(src, data)
		case "codex-toml":
			entries = parseCodexTOMLMCPConfig(src, string(data))
		}
		for _, entry := range entries {
			dedupeKey := entry.meta.Source + "\x00" + entry.meta.Key
			if seen[dedupeKey] {
				continue
			}
			seen[dedupeKey] = true
			out = append(out, entry)
		}
	}
	return out
}

func buildDiscoveredEntry(
	src discoverySource,
	rawKey string,
	explicitType string,
	command string,
	args []string,
	rawURL string,
	rawEnv map[string]string,
	rawHeaders map[string]string,
	disabled bool,
	hasOAuth bool,
	disabledTools []string,
) (discoveredRawEntry, bool) {
	key := strings.TrimSpace(rawKey)
	id := sanitizeDiscoveredMCPID(key)
	if id == "" || id == "lever" || !mcpServerIDRe.MatchString(id) {
		return discoveredRawEntry{}, false
	}

	command = strings.TrimSpace(command)
	rawURL = strings.TrimSpace(rawURL)
	explicitType = strings.ToLower(strings.TrimSpace(explicitType))
	isSSE := explicitType == "sse"
	isHTTP := explicitType == "http" || explicitType == "streamable-http" || explicitType == "streamable_http" || (!isSSE && command == "" && rawURL != "")
	isStdio := explicitType == "stdio" || (!isHTTP && !isSSE && command != "")
	if !isHTTP && !isSSE && !isStdio {
		return discoveredRawEntry{}, false
	}

	meta := model.DiscoveredMCPServer{
		Source:      src.id,
		SourceLabel: src.label,
		SourceFile:  src.display,
		Key:         key,
		SuggestedID: id,
		Name:        key,
		Disabled:    disabled,
		OAuth:       hasOAuth && (isHTTP || isSSE),
	}
	entry := discoveredRawEntry{disabledTools: slices.Clone(disabledTools)}

	if isHTTP || isSSE {
		parsed, err := url.Parse(rawURL)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil {
			return discoveredRawEntry{}, false
		}
		if isSSE {
			meta.Transport = "sse"
		} else {
			meta.Transport = "http"
		}
		meta.URL = rawURL
		plain, secrets, secretKeys := splitDiscoveredMap(rawHeaders, true)
		meta.Headers = plain
		meta.SecretHeaderKeys = secretKeys
		entry.secretHeaders = secrets
	} else {
		meta.Transport = "stdio"
		meta.Command = command
		if len(args) > 0 && len(args) <= maxMCPServerArgs {
			meta.Args = append([]string(nil), args...)
		}
		plain, secrets, secretKeys := splitDiscoveredMap(rawEnv, false)
		meta.Env = plain
		meta.SecretEnvKeys = secretKeys
		entry.secretEnv = secrets
	}
	entry.meta = meta
	return entry, true
}

func splitDiscoveredMap(raw map[string]string, isHeader bool) (map[string]string, map[string]string, []string) {
	if len(raw) == 0 {
		return nil, nil, nil
	}
	plain := map[string]string{}
	secrets := map[string]string{}
	var secretKeys []string
	for rawK, val := range raw {
		k := strings.TrimSpace(rawK)
		if k == "" || strings.ContainsAny(val, "\x00\r\n") {
			continue
		}
		if isHeader {
			if !mcpHeaderRe.MatchString(k) {
				continue
			}
		} else {
			if !mcpEnvKeyRe.MatchString(k) {
				continue
			}
		}
		if looksLikeMCPSecretKey(k) {
			if val != "" {
				secrets[k] = val
			}
			secretKeys = append(secretKeys, k)
		} else {
			plain[k] = val
		}
	}
	slices.Sort(secretKeys)
	if len(plain) == 0 {
		plain = nil
	}
	if len(secrets) == 0 {
		secrets = nil
	}
	if len(secretKeys) == 0 {
		secretKeys = nil
	}
	return plain, secrets, secretKeys
}

func parseJSONMCPConfig(src discoverySource, data []byte) []discoveredRawEntry {
	var root map[string]any
	if json.Unmarshal(data, &root) != nil || root == nil {
		return nil
	}
	servers, ok := root["mcpServers"].(map[string]any)
	if !ok || len(servers) == 0 {
		return nil
	}
	keys := make([]string, 0, len(servers))
	for k := range servers {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	out := make([]discoveredRawEntry, 0, len(keys))
	for _, k := range keys {
		cfg, ok := servers[k].(map[string]any)
		if !ok || cfg == nil {
			continue
		}
		explicitType, _ := cfg["type"].(string)
		command, _ := cfg["command"].(string)
		rawURL, _ := cfg["url"].(string)
		if rawURL == "" {
			rawURL, _ = cfg["serverUrl"].(string)
		}
		var args []string
		if rawArgs, ok := cfg["args"].([]any); ok {
			for _, item := range rawArgs {
				if s, ok := item.(string); ok {
					args = append(args, s)
				} else if item != nil {
					args = append(args, fmt.Sprint(item))
				}
			}
		}
		env := anyMapToStrings(cfg["env"])
		headers := anyMapToStrings(cfg["headers"])
		if len(headers) == 0 {
			headers = anyMapToStrings(cfg["http_headers"])
		}
		disabled, _ := cfg["disabled"].(bool)
		if enabledVal, hasEnabled := cfg["enabled"].(bool); hasEnabled && !enabledVal {
			disabled = true
		}
		_, hasOAuth := cfg["oauth"].(map[string]any)
		if entry, ok := buildDiscoveredEntry(src, k, explicitType, command, args, rawURL, env, headers, disabled, hasOAuth, nil); ok {
			out = append(out, entry)
		}
	}
	return out
}

func anyMapToStrings(v any) map[string]string {
	raw, ok := v.(map[string]any)
	if !ok || len(raw) == 0 {
		return nil
	}
	out := make(map[string]string, len(raw))
	for k, item := range raw {
		if item == nil {
			continue
		}
		if s, ok := item.(string); ok {
			out[k] = s
		} else {
			out[k] = fmt.Sprint(item)
		}
	}
	return out
}

type codexTOMLMCPDoc struct {
	MCPServers map[string]codexTOMLMCPServer `toml:"mcp_servers"`
}

type codexTOMLMCPServer struct {
	Command           string            `toml:"command"`
	Args              []string          `toml:"args"`
	URL               string            `toml:"url"`
	Type              string            `toml:"type"`
	Transport         string            `toml:"transport"`
	Enabled           *bool             `toml:"enabled"`
	Auth              string            `toml:"auth"`
	OAuth             map[string]any    `toml:"oauth"`
	BearerTokenEnvVar string            `toml:"bearer_token_env_var"`
	Env               map[string]string `toml:"env"`
	EnvVars           []any             `toml:"env_vars"`
	HTTPHeaders       map[string]string `toml:"http_headers"`
	Headers           map[string]string `toml:"headers"`
	EnvHTTPHeaders    map[string]string `toml:"env_http_headers"`
	DisabledTools     []string          `toml:"disabled_tools"`
}

// parseCodexTOMLMCPConfig extracts [mcp_servers.<name>] tables from Codex's
// ~/.codex/config.toml using a standard TOML decoder, preserving enabled state,
// dynamic env_vars / bearer_token_env_var references, and disabled_tools.
func parseCodexTOMLMCPConfig(src discoverySource, content string) []discoveredRawEntry {
	var doc codexTOMLMCPDoc
	if _, err := toml.Decode(content, &doc); err != nil || len(doc.MCPServers) == 0 {
		return nil
	}
	keys := make([]string, 0, len(doc.MCPServers))
	for k := range doc.MCPServers {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	out := make([]discoveredRawEntry, 0, len(keys))
	for _, k := range keys {
		blk := doc.MCPServers[k]
		transport := strings.TrimSpace(blk.Type)
		if transport == "" {
			transport = strings.TrimSpace(blk.Transport)
		}
		var env map[string]string
		if len(blk.Env) > 0 || len(blk.EnvVars) > 0 {
			env = make(map[string]string, len(blk.Env)+len(blk.EnvVars))
			for ek, ev := range blk.Env {
				env[ek] = ev
			}
			for _, rawVar := range blk.EnvVars {
				var name string
				switch v := rawVar.(type) {
				case string:
					name = strings.TrimSpace(v)
				case map[string]any:
					name, _ = v["name"].(string)
					name = strings.TrimSpace(name)
				}
				if name != "" && mcpEnvKeyRe.MatchString(name) {
					if _, exists := env[name]; !exists {
						env[name] = "${" + name + "}"
					}
				}
			}
		}
		var headers map[string]string
		if len(blk.HTTPHeaders) > 0 || len(blk.Headers) > 0 || len(blk.EnvHTTPHeaders) > 0 || strings.TrimSpace(blk.BearerTokenEnvVar) != "" {
			headers = make(map[string]string)
			for hk, hv := range blk.Headers {
				headers[hk] = hv
			}
			for hk, hv := range blk.HTTPHeaders {
				headers[hk] = hv
			}
			for hk, envName := range blk.EnvHTTPHeaders {
				envName = strings.TrimSpace(envName)
				if envName != "" && mcpEnvKeyRe.MatchString(envName) {
					if _, exists := headers[hk]; !exists {
						headers[hk] = "${" + envName + "}"
					}
				}
			}
			if envName := strings.TrimSpace(blk.BearerTokenEnvVar); envName != "" && mcpEnvKeyRe.MatchString(envName) {
				if _, exists := headers["Authorization"]; !exists {
					headers["Authorization"] = "Bearer ${" + envName + "}"
				}
			}
		}
		disabled := blk.Enabled != nil && !*blk.Enabled
		hasOAuth := strings.EqualFold(strings.TrimSpace(blk.Auth), "oauth") || len(blk.OAuth) > 0
		if entry, ok := buildDiscoveredEntry(src, k, transport, blk.Command, blk.Args, blk.URL, env, headers, disabled, hasOAuth, blk.DisabledTools); ok {
			out = append(out, entry)
		}
	}
	return out
}
