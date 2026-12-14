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
	"strconv"
	"strings"
	"sync"
	"time"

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

	return model.AutomationEnvironment{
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
	return a.CreateMCPServer(ctx, model.MCPServerInput{
		ID:            id,
		Name:          name,
		Description:   strings.TrimSpace(in.Description),
		Transport:     match.meta.Transport,
		Enabled:       true,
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
) (discoveredRawEntry, bool) {
	key := strings.TrimSpace(rawKey)
	id := sanitizeDiscoveredMCPID(key)
	if id == "" || id == "lever" || !mcpServerIDRe.MatchString(id) {
		return discoveredRawEntry{}, false
	}

	command = strings.TrimSpace(command)
	rawURL = strings.TrimSpace(rawURL)
	explicitType = strings.ToLower(strings.TrimSpace(explicitType))
	if explicitType == "sse" {
		return discoveredRawEntry{}, false
	}
	isHTTP := explicitType == "http" || explicitType == "streamable-http" || explicitType == "streamable_http" || (command == "" && rawURL != "")
	isStdio := explicitType == "stdio" || (!isHTTP && command != "")
	if !isHTTP && !isStdio {
		return discoveredRawEntry{}, false
	}

	meta := model.DiscoveredMCPServer{
		Source:      src.id,
		SourceLabel: src.label,
		SourceFile:  src.display,
		Key:         key,
		SuggestedID: id,
		Name:        key,
	}
	entry := discoveredRawEntry{}

	if isHTTP {
		parsed, err := url.Parse(rawURL)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil {
			return discoveredRawEntry{}, false
		}
		meta.Transport = "http"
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
		if entry, ok := buildDiscoveredEntry(src, k, explicitType, command, args, rawURL, env, headers); ok {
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

type codexTOMLMCPBlock struct {
	key        string
	command    string
	args       []string
	url        string
	bearerEnv  string
	env        map[string]string
	headers    map[string]string
	transport  string
}

// parseCodexTOMLMCPConfig extracts [mcp_servers.<name>] tables (plus nested
// .env / .http_headers subtables and inline arrays/tables) from Codex's
// ~/.codex/config.toml without pulling in a third-party TOML dependency.
func parseCodexTOMLMCPConfig(src discoverySource, content string) []discoveredRawEntry {
	blocks := map[string]*codexTOMLMCPBlock{}
	var order []string
	ensure := func(key string) *codexTOMLMCPBlock {
		b, ok := blocks[key]
		if !ok {
			b = &codexTOMLMCPBlock{key: key}
			blocks[key] = b
			order = append(order, key)
		}
		return b
	}

	lines := strings.Split(content, "\n")
	var currentKey, currentSub string
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(stripTOMLComment(lines[i]))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") && !strings.HasPrefix(line, "[[") {
			parts := splitTOMLKeyPath(strings.TrimSpace(line[1 : len(line)-1]))
			currentKey, currentSub = "", ""
			if len(parts) >= 2 && parts[0] == "mcp_servers" {
				currentKey = parts[1]
				ensure(currentKey)
				if len(parts) == 3 && (parts[2] == "env" || parts[2] == "http_headers" || parts[2] == "headers") {
					currentSub = parts[2]
				} else if len(parts) > 2 {
					currentKey = ""
				}
			}
			continue
		}
		if currentKey == "" {
			continue
		}
		eqIdx := findTOMLEquals(line)
		if eqIdx <= 0 {
			continue
		}
		kParts := splitTOMLKeyPath(strings.TrimSpace(line[:eqIdx]))
		if len(kParts) != 1 || kParts[0] == "" {
			continue
		}
		field := kParts[0]
		val := strings.TrimSpace(line[eqIdx+1:])
		// Collect multiline [...] array values.
		for strings.HasPrefix(val, "[") && !isTOMLBracketsBalanced(val) && i+1 < len(lines) {
			i++
			next := strings.TrimSpace(stripTOMLComment(lines[i]))
			if next != "" {
				val += " " + next
			}
		}

		blk := ensure(currentKey)
		if currentSub == "env" {
			if s, ok := parseTOMLString(val); ok {
				if blk.env == nil {
					blk.env = map[string]string{}
				}
				blk.env[field] = s
			}
			continue
		}
		if currentSub == "http_headers" || currentSub == "headers" {
			if s, ok := parseTOMLString(val); ok {
				if blk.headers == nil {
					blk.headers = map[string]string{}
				}
				blk.headers[field] = s
			}
			continue
		}
		switch field {
		case "command":
			if s, ok := parseTOMLString(val); ok {
				blk.command = s
			}
		case "url":
			if s, ok := parseTOMLString(val); ok {
				blk.url = s
			}
		case "type", "transport":
			if s, ok := parseTOMLString(val); ok {
				blk.transport = s
			}
		case "bearer_token_env_var":
			if s, ok := parseTOMLString(val); ok {
				blk.bearerEnv = s
			}
		case "args":
			if arr, ok := parseTOMLStringArray(val); ok {
				blk.args = arr
			}
		case "env":
			if tbl, ok := parseTOMLInlineTable(val); ok {
				if blk.env == nil {
					blk.env = map[string]string{}
				}
				for k, v := range tbl {
					blk.env[k] = v
				}
			}
		case "http_headers", "headers":
			if tbl, ok := parseTOMLInlineTable(val); ok {
				if blk.headers == nil {
					blk.headers = map[string]string{}
				}
				for k, v := range tbl {
					blk.headers[k] = v
				}
			}
		}
	}

	out := make([]discoveredRawEntry, 0, len(order))
	for _, k := range order {
		blk := blocks[k]
		headers := blk.headers
		if blk.bearerEnv != "" {
			if tok := strings.TrimSpace(os.Getenv(blk.bearerEnv)); tok != "" {
				if headers == nil {
					headers = map[string]string{}
				}
				if _, exists := headers["Authorization"]; !exists {
					headers["Authorization"] = "Bearer " + tok
				}
			}
		}
		if entry, ok := buildDiscoveredEntry(src, blk.key, blk.transport, blk.command, blk.args, blk.url, blk.env, headers); ok {
			out = append(out, entry)
		}
	}
	return out
}

func stripTOMLComment(line string) string {
	var quote byte
	escaped := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if escaped {
			escaped = false
			continue
		}
		if quote == '"' && ch == '\\' {
			escaped = true
			continue
		}
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			continue
		}
		if ch == '#' {
			return line[:i]
		}
	}
	return line
}

func findTOMLEquals(line string) int {
	var quote byte
	escaped := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if escaped {
			escaped = false
			continue
		}
		if quote == '"' && ch == '\\' {
			escaped = true
			continue
		}
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			continue
		}
		if ch == '=' {
			return i
		}
	}
	return -1
}

func splitTOMLKeyPath(raw string) []string {
	var parts []string
	var cur strings.Builder
	var quote byte
	escaped := false
	hasQuoted := false
	flush := func() {
		if hasQuoted {
			parts = append(parts, cur.String())
		} else if t := strings.TrimSpace(cur.String()); t != "" {
			parts = append(parts, t)
		}
		cur.Reset()
		hasQuoted = false
	}
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if escaped {
			cur.WriteByte(ch)
			escaped = false
			continue
		}
		if quote == '"' && ch == '\\' {
			escaped = true
			continue
		}
		if quote != 0 {
			if ch == quote {
				quote = 0
			} else {
				cur.WriteByte(ch)
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			hasQuoted = true
			continue
		}
		if ch == '.' {
			flush()
			continue
		}
		cur.WriteByte(ch)
	}
	flush()
	return parts
}

func parseTOMLString(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		u, err := strconv.Unquote(s)
		if err != nil {
			return s[1 : len(s)-1], true
		}
		return u, true
	}
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return s[1 : len(s)-1], true
	}
	return "", false
}

func isTOMLBracketsBalanced(raw string) bool {
	depth := 0
	var quote byte
	escaped := false
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if escaped {
			escaped = false
			continue
		}
		if quote == '"' && ch == '\\' {
			escaped = true
			continue
		}
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
		} else if ch == '[' {
			depth++
		} else if ch == ']' {
			depth--
			if depth == 0 {
				return true
			}
		}
	}
	return depth <= 0
}

func splitTOMLTopLevel(inner string) []string {
	var out []string
	var cur strings.Builder
	var quote byte
	depth := 0
	escaped := false
	for i := 0; i < len(inner); i++ {
		ch := inner[i]
		if escaped {
			cur.WriteByte(ch)
			escaped = false
			continue
		}
		if quote == '"' && ch == '\\' {
			cur.WriteByte(ch)
			escaped = true
			continue
		}
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			cur.WriteByte(ch)
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			cur.WriteByte(ch)
			continue
		}
		if ch == '[' || ch == '{' {
			depth++
			cur.WriteByte(ch)
			continue
		}
		if ch == ']' || ch == '}' {
			depth--
			cur.WriteByte(ch)
			continue
		}
		if ch == ',' && depth == 0 {
			if t := strings.TrimSpace(cur.String()); t != "" {
				out = append(out, t)
			}
			cur.Reset()
			continue
		}
		cur.WriteByte(ch)
	}
	if t := strings.TrimSpace(cur.String()); t != "" {
		out = append(out, t)
	}
	return out
}

func parseTOMLStringArray(raw string) ([]string, bool) {
	s := strings.TrimSpace(raw)
	if len(s) < 2 || s[0] != '[' || s[len(s)-1] != ']' {
		return nil, false
	}
	items := splitTOMLTopLevel(s[1 : len(s)-1])
	out := make([]string, 0, len(items))
	for _, item := range items {
		str, ok := parseTOMLString(item)
		if !ok {
			continue
		}
		out = append(out, str)
	}
	return out, true
}

func parseTOMLInlineTable(raw string) (map[string]string, bool) {
	s := strings.TrimSpace(raw)
	if len(s) < 2 || s[0] != '{' || s[len(s)-1] != '}' {
		return nil, false
	}
	items := splitTOMLTopLevel(s[1 : len(s)-1])
	out := make(map[string]string, len(items))
	for _, item := range items {
		eq := findTOMLEquals(item)
		if eq <= 0 {
			continue
		}
		kParts := splitTOMLKeyPath(strings.TrimSpace(item[:eq]))
		if len(kParts) != 1 || kParts[0] == "" {
			continue
		}
		if val, ok := parseTOMLString(item[eq+1:]); ok {
			out[kParts[0]] = val
		}
	}
	return out, true
}
