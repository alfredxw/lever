package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"lever/internal/model"
	"lever/internal/provider"
)

const (
	chromeProbeErrMacPermission      = "chrome_macos_permission"
	chromeProbeErrRemoteDebuggingOff = "chrome_remote_debugging_off"
	chromePreflightDialTimeout       = 800 * time.Millisecond
)

type chromeDevToolsPreflightConfig struct {
	goos          string
	homeDir       func() (string, error)
	localAppData  func() string
	readFile      func(string) ([]byte, error)
	dialPort      func(ctx context.Context, port int) error
	ancestorComms func(ctx context.Context) []string
}

func defaultChromeDevToolsPreflightConfig() chromeDevToolsPreflightConfig {
	return chromeDevToolsPreflightConfig{
		goos:          runtime.GOOS,
		homeDir:       os.UserHomeDir,
		localAppData:  func() string { return os.Getenv("LOCALAPPDATA") },
		readFile:      os.ReadFile,
		dialPort:      dialLoopbackPort,
		ancestorComms: defaultMacAncestorComms,
	}
}

func (a *App) chromePreflightCfg() chromeDevToolsPreflightConfig {
	cfg := defaultChromeDevToolsPreflightConfig()
	if a == nil || a.chromePreflight == nil {
		return cfg
	}
	ov := a.chromePreflight
	if ov.goos != "" {
		cfg.goos = ov.goos
	}
	if ov.homeDir != nil {
		cfg.homeDir = ov.homeDir
	}
	if ov.localAppData != nil {
		cfg.localAppData = ov.localAppData
	}
	if ov.readFile != nil {
		cfg.readFile = ov.readFile
	}
	if ov.dialPort != nil {
		cfg.dialPort = ov.dialPort
	}
	if ov.ancestorComms != nil {
		cfg.ancestorComms = ov.ancestorComms
	}
	return cfg
}

func dialLoopbackPort(ctx context.Context, port int) error {
	portStr := strconv.Itoa(port)
	var lastErr error
	for _, host := range []string{"127.0.0.1", "::1"} {
		dialCtx, cancel := context.WithTimeout(ctx, chromePreflightDialTimeout)
		conn, err := (&net.Dialer{Timeout: chromePreflightDialTimeout}).DialContext(dialCtx, "tcp", net.JoinHostPort(host, portStr))
		cancel()
		if err == nil {
			_ = conn.Close()
			return nil
		}
		lastErr = err
	}
	return lastErr
}

func isChromeDevToolsMCPToken(token string) bool {
	trimmed := strings.TrimSpace(token)
	if trimmed == "" {
		return false
	}
	// Strip npm version suffix like chrome-devtools-mcp@latest or @scope/pkg@1.0.
	base := strings.ToLower(trimmed)
	if idx := strings.LastIndexAny(base, "/\\"); idx >= 0 {
		base = base[idx+1:]
	}
	if at := strings.IndexByte(base, '@'); at > 0 {
		base = base[:at]
	}
	base = strings.TrimSuffix(base, ".exe")
	base = strings.TrimSuffix(base, ".cmd")
	return base == "chrome-devtools-mcp"
}

func isChromeDevToolsMCPServer(resolved provider.ManagedMCPServer) bool {
	if resolved.Transport != "stdio" {
		return false
	}
	if isChromeDevToolsMCPToken(resolved.Command) {
		return true
	}
	for _, arg := range resolved.Args {
		if isChromeDevToolsMCPToken(arg) {
			return true
		}
	}
	return false
}

func parseBoolFlag(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "1", "true", "yes":
		return true
	case "0", "false", "no":
		return false
	default:
		return true
	}
}

func defaultChromeUserDataDir(goos, home, localAppData, channel string) string {
	ch := strings.ToLower(strings.TrimSpace(channel))
	switch goos {
	case "darwin":
		if home == "" {
			return ""
		}
		dirName := "Chrome"
		switch ch {
		case "beta":
			dirName = "Chrome Beta"
		case "dev":
			dirName = "Chrome Dev"
		case "canary":
			dirName = "Chrome Canary"
		}
		return filepath.Join(home, "Library", "Application Support", "Google", dirName)
	case "linux":
		if home == "" {
			return ""
		}
		dirName := "google-chrome"
		switch ch {
		case "beta":
			dirName = "google-chrome-beta"
		case "dev":
			dirName = "google-chrome-unstable"
		case "canary":
			dirName = "google-chrome-canary"
		}
		return filepath.Join(home, ".config", dirName)
	case "windows":
		base := strings.TrimSpace(localAppData)
		if base == "" && home != "" {
			base = filepath.Join(home, "AppData", "Local")
		}
		if base == "" {
			return ""
		}
		dirName := "Chrome"
		switch ch {
		case "beta":
			dirName = "Chrome Beta"
		case "dev":
			dirName = "Chrome Dev"
		case "canary":
			dirName = "Chrome SxS"
		}
		return filepath.Join(base, "Google", dirName, "User Data")
	default:
		return ""
	}
}

func expandHomePath(p, home string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" || home == "" {
		return trimmed
	}
	if trimmed == "~" {
		return home
	}
	if strings.HasPrefix(trimmed, "~/") || strings.HasPrefix(trimmed, `~\`) {
		return filepath.Join(home, trimmed[2:])
	}
	return trimmed
}

// chromeAutoConnectPortFile returns the expected DevToolsActivePort path when
// resolved configures chrome-devtools-mcp with --autoConnect (without explicit
// --browserUrl/--wsEndpoint/--isolated overrides).
func chromeAutoConnectPortFile(resolved provider.ManagedMCPServer, cfg chromeDevToolsPreflightConfig) (string, bool) {
	if !isChromeDevToolsMCPServer(resolved) {
		return "", false
	}

	autoConnect := false
	channel := "stable"
	userDataDir := ""

	args := resolved.Args
	for i := 0; i < len(args); i++ {
		arg := strings.TrimSpace(args[i])
		if arg == "" {
			continue
		}
		flagName, flagVal, hasEq := strings.Cut(arg, "=")
		lowerFlag := strings.ToLower(flagName)

		switch lowerFlag {
		case "--autoconnect", "--auto-connect":
			if hasEq {
				autoConnect = parseBoolFlag(flagVal)
			} else {
				autoConnect = true
			}
		case "--isolated":
			if !hasEq || parseBoolFlag(flagVal) {
				return "", false
			}
		case "--browserurl", "--browser-url", "--wsendpoint", "--ws-endpoint":
			val := flagVal
			if !hasEq && i+1 < len(args) {
				i++
				val = args[i]
			}
			if strings.TrimSpace(val) != "" {
				return "", false
			}
		case "--channel":
			val := flagVal
			if !hasEq && i+1 < len(args) {
				i++
				val = args[i]
			}
			if trimmed := strings.TrimSpace(val); trimmed != "" {
				channel = trimmed
			}
		case "--userdatadir", "--user-data-dir":
			val := flagVal
			if !hasEq && i+1 < len(args) {
				i++
				val = args[i]
			}
			if trimmed := strings.TrimSpace(val); trimmed != "" {
				userDataDir = trimmed
			}
		}
	}

	if !autoConnect {
		return "", false
	}

	home := ""
	if cfg.homeDir != nil {
		home, _ = cfg.homeDir()
	}
	if userDataDir != "" {
		userDataDir = expandHomePath(userDataDir, home)
	} else {
		localAppData := ""
		if cfg.localAppData != nil {
			localAppData = cfg.localAppData()
		}
		userDataDir = defaultChromeUserDataDir(cfg.goos, home, localAppData, channel)
	}
	if userDataDir == "" {
		return "", false
	}
	return filepath.Join(userDataDir, "DevToolsActivePort"), true
}

func isPermissionDeniedErr(err error) bool {
	return errors.Is(err, os.ErrPermission) ||
		errors.Is(err, syscall.EPERM) ||
		errors.Is(err, syscall.EACCES)
}

func parseDevToolsActivePort(raw []byte) (int, bool) {
	lines := make([]string, 0, 2)
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			lines = append(lines, trimmed)
		}
	}
	if len(lines) < 2 {
		return 0, false
	}
	port, err := strconv.Atoi(lines[0])
	if err != nil || port <= 0 || port > 65535 {
		return 0, false
	}
	if !strings.HasPrefix(lines[1], "/") {
		return 0, false
	}
	return port, true
}

// checkChromeDevToolsReadiness performs a non-intrusive live check of Chrome's
// DevToolsActivePort file and loopback listener when resolved uses --autoConnect.
// Returns (nil, false) when the server does not use --autoConnect.
func checkChromeDevToolsReadiness(ctx context.Context, resolved provider.ManagedMCPServer, cfg chromeDevToolsPreflightConfig) (*model.ChromeReadiness, bool) {
	portPath, ok := chromeAutoConnectPortFile(resolved, cfg)
	if !ok {
		return nil, false
	}
	raw, err := cfg.readFile(portPath)
	if err != nil {
		if isPermissionDeniedErr(err) {
			if cfg.goos == "darwin" {
				return &model.ChromeReadiness{
					Status:  "macos_permission",
					Message: "macOS blocked reading Chrome's DevToolsActivePort. Grant access to Google Chrome in System Settings > Privacy & Security > Files & Folders (or Full Disk Access), then recheck.",
				}, true
			}
			return &model.ChromeReadiness{
				Status:  "error",
				Message: fmt.Sprintf("Permission denied reading Chrome DevToolsActivePort (%s). Check file permissions on the Chrome profile directory and recheck.", portPath),
			}, true
		}
		if errors.Is(err, os.ErrNotExist) {
			return &model.ChromeReadiness{
				Status:  "remote_debugging_off",
				Message: "Chrome remote debugging is not enabled (DevToolsActivePort not found). Open chrome://inspect/#remote-debugging in Chrome, allow remote debugging, and recheck.",
			}, true
		}
		return &model.ChromeReadiness{
			Status:  "error",
			Message: fmt.Sprintf("Could not read Chrome DevToolsActivePort: %v", err),
		}, true
	}

	port, valid := parseDevToolsActivePort(raw)
	if !valid {
		return &model.ChromeReadiness{
			Status:  "remote_debugging_off",
			Message: "Chrome DevToolsActivePort is incomplete or invalid. Re-enable remote debugging at chrome://inspect/#remote-debugging in Chrome and recheck.",
		}, true
	}

	if cfg.dialPort != nil {
		if err := cfg.dialPort(ctx, port); err != nil {
			return &model.ChromeReadiness{
				Status:  "remote_debugging_off",
				Port:    port,
				Message: fmt.Sprintf("Chrome is not listening on remote debugging port %d. Keep Chrome open with remote debugging enabled at chrome://inspect/#remote-debugging and recheck.", port),
			}, true
		}
	}
	return &model.ChromeReadiness{
		Status: "ready",
		Port:   port,
	}, true
}

// preflightChromeDevTools verifies that DevToolsActivePort is readable and
// actively listening before probing chrome-devtools-mcp --autoConnect so macOS
// TCC blocks and disabled remote debugging surface immediately instead of
// falsely succeeding on MCP tools/list.
func preflightChromeDevTools(ctx context.Context, resolved provider.ManagedMCPServer, cfg chromeDevToolsPreflightConfig) (string, string) {
	readiness, ok := checkChromeDevToolsReadiness(ctx, resolved, cfg)
	if !ok || readiness == nil || readiness.Status == "ready" {
		return "", ""
	}
	switch readiness.Status {
	case "macos_permission":
		return chromeProbeErrMacPermission, readiness.Message
	case "remote_debugging_off":
		return chromeProbeErrRemoteDebuggingOff, readiness.Message
	default:
		return "", readiness.Message
	}
}

func extractMacAppName(path string) string {
	normalized := filepath.ToSlash(strings.TrimSpace(path))
	idx := strings.Index(normalized, ".app/Contents/")
	if idx <= 0 {
		return ""
	}
	prefix := normalized[:idx]
	if slash := strings.LastIndexByte(prefix, '/'); slash >= 0 {
		prefix = prefix[slash+1:]
	}
	return strings.TrimSpace(prefix)
}

func defaultMacAncestorComms(ctx context.Context) []string {
	if runtime.GOOS != "darwin" {
		return nil
	}
	return readMacAncestorComms(ctx, os.Getpid())
}

// readMacAncestorComms walks the parent process chain from startPID up to PID 1
// using standard POSIX ps output (no private Apple APIs) so macOS TCC attribution
// accurately identifies the outermost responsible .app host (e.g. iTerm in dev
// mode vs Lever when launched as a packaged bundle).
func readMacAncestorComms(ctx context.Context, startPID int) []string {
	if startPID <= 1 {
		return nil
	}
	pCtx, cancel := context.WithTimeout(ctx, 1*time.Second)
	defer cancel()
	out, err := exec.CommandContext(pCtx, "ps", "-axo", "pid=,ppid=,comm=").Output()
	if err != nil {
		return nil
	}
	return walkPSAncestorComms(string(out), startPID)
}

func walkPSAncestorComms(psOutput string, startPID int) []string {
	type procEntry struct {
		ppid int
		comm string
	}
	procs := make(map[int]procEntry, 128)
	for _, rawLine := range strings.Split(psOutput, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		if err1 != nil || err2 != nil || pid <= 0 {
			continue
		}
		// Preserve spaces in macOS app bundle paths like "Visual Studio Code.app".
		idx1 := strings.Index(line, fields[0])
		rest := strings.TrimSpace(line[idx1+len(fields[0]):])
		idx2 := strings.Index(rest, fields[1])
		comm := strings.TrimSpace(rest[idx2+len(fields[1]):])
		procs[pid] = procEntry{ppid: ppid, comm: comm}
	}

	var chain []string
	seen := make(map[int]bool, 16)
	cur := startPID
	for step := 0; step < 32 && cur > 1 && !seen[cur]; step++ {
		seen[cur] = true
		entry, ok := procs[cur]
		if !ok {
			break
		}
		if entry.comm != "" {
			chain = append(chain, entry.comm)
		}
		if entry.ppid <= 1 || entry.ppid == cur {
			break
		}
		cur = entry.ppid
	}
	return chain
}

// detectMacHostAppDetails resolves both the responsible macOS host app name for
// TCC grants and whether Lever is running outside a packaged Lever.app bundle.
func detectMacHostAppDetails(goos, exePath, termProgram string, ancestorComms []string) (string, bool) {
	if goos != "darwin" {
		return "", false
	}
	exeApp := extractMacAppName(exePath)
	isPackagedLever := strings.EqualFold(exeApp, "Lever")

	outermostApp := ""
	for _, comm := range ancestorComms {
		if appName := extractMacAppName(comm); appName != "" {
			outermostApp = appName
		}
	}
	if outermostApp != "" {
		return outermostApp, !isPackagedLever || !strings.EqualFold(outermostApp, "Lever")
	}
	fallback := detectMacHostApp(goos, exePath, termProgram)
	return fallback, !isPackagedLever || (fallback != "" && !strings.EqualFold(fallback, "Lever"))
}

// detectMacHostApp returns the best-effort macOS app name responsible for TCC
// permissions (e.g. "Lever" when packaged as an .app bundle, or the parent
// terminal app name in dev/CLI mode).
func detectMacHostApp(goos, exePath, termProgram string) string {
	if goos != "darwin" {
		return ""
	}
	if appName := extractMacAppName(exePath); appName != "" {
		return appName
	}
	switch strings.TrimSpace(termProgram) {
	case "iTerm.app":
		return "iTerm"
	case "Apple_Terminal":
		return "Terminal"
	case "WezTerm":
		return "WezTerm"
	case "ghostty":
		return "Ghostty"
	case "vscode":
		return "Visual Studio Code"
	case "WarpTerminal":
		return "Warp"
	case "Hyper":
		return "Hyper"
	case "kitty":
		return "kitty"
	case "Alacritty":
		return "Alacritty"
	default:
		return ""
	}
}
