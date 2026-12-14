package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"lever/internal/model"
)

func TestWalkPSAncestorCommsAndHostAppDetection(t *testing.T) {
	psSample := strings.Join([]string{
		"  1446     1 /Applications/iTerm.app/Contents/MacOS/iTerm2",
		"  2116  1446 /tmp/test-home/Library/Application Support/iTerm2/iTermServer-3.4.23",
		" 96955  2116 login",
		" 96958 96955 -zsh",
		" 26890 96958 node",
		" 27096 26890 /tmp/test-home/lever/desktop/node_modules/electron/dist/Electron.app/Contents/MacOS/Electron",
		" 27132 27096 /tmp/test-home/lever/bin/desktop/lever",
		" 30001     1 /Applications/Lever.app/Contents/MacOS/Lever",
		" 30002 30001 /Applications/Lever.app/Contents/Resources/bin/lever",
		" 40001     1 /Applications/Visual Studio Code.app/Contents/MacOS/Electron",
		" 40002 40001 /tmp/test-home/lever/bin/desktop/lever",
	}, "\n")

	devChain := walkPSAncestorComms(psSample, 27132)
	host, isDev := detectMacHostAppDetails("darwin", "/tmp/test-home/lever/bin/desktop/lever", "", devChain)
	if host != "iTerm" || !isDev {
		t.Fatalf("dev chain = (%q, %v), want (\"iTerm\", true); chain=%v", host, isDev, devChain)
	}

	packagedChain := walkPSAncestorComms(psSample, 30002)
	host, isDev = detectMacHostAppDetails("darwin", "/Applications/Lever.app/Contents/Resources/bin/lever", "iTerm.app", packagedChain)
	if host != "Lever" || isDev {
		t.Fatalf("packaged chain = (%q, %v), want (\"Lever\", false); chain=%v", host, isDev, packagedChain)
	}

	vscodeChain := walkPSAncestorComms(psSample, 40002)
	host, isDev = detectMacHostAppDetails("darwin", "/tmp/test-home/lever/bin/desktop/lever", "", vscodeChain)
	if host != "Visual Studio Code" || !isDev {
		t.Fatalf("vscode chain = (%q, %v), want (\"Visual Studio Code\", true); chain=%v", host, isDev, vscodeChain)
	}

	host, isDev = detectMacHostAppDetails("linux", "/opt/lever/bin/lever", "iTerm.app", devChain)
	if host != "" || isDev {
		t.Fatalf("linux = (%q, %v), want (\"\", false)", host, isDev)
	}
}

func TestParseCuaPermissionsStatusJSON(t *testing.T) {
	raw := []byte(`{"accessibility":true,"daemon_running":true,"direct_capture_status":"not_checked","screen_recording":true,"source":{"bundle_id":"com.trycua.driver","responsible_bundle_id":"com.trycua.driver","responsible_executable":"/Applications/CuaDriver.app/Contents/MacOS/cua-driver"}}`)
	got, err := parseCuaPermissionsStatusJSON(raw)
	if err != nil {
		t.Fatalf("parseCuaPermissionsStatusJSON: %v", err)
	}
	if got.Status != "ok" || !got.Accessibility || !got.ScreenRecording || got.DirectCaptureStatus != "not_checked" || !got.DaemonRunning || got.ResponsibleApp != "CuaDriver" {
		t.Fatalf("unexpected parsed readiness: %+v", got)
	}

	// Leading diagnostic text + bundle ID fallback when executable is absent.
	noisy := []byte("starting daemon...\n{\"accessibility\":false,\"daemon_running\":false,\"direct_capture_status\":\"blocked_by_screen_recording\",\"screen_recording\":false,\"source\":{\"bundle_id\":\"com.trycua.driver\"}}")
	got2, err := parseCuaPermissionsStatusJSON(noisy)
	if err != nil {
		t.Fatalf("noisy parse: %v", err)
	}
	if got2.Accessibility || got2.ScreenRecording || got2.DirectCaptureStatus != "blocked_by_screen_recording" || got2.ResponsibleApp != "CuaDriver" {
		t.Fatalf("unexpected noisy readiness: %+v", got2)
	}

	// Read-only `permissions status --json` leaves direct_capture_status as
	// "not_checked" even after `permissions grant` succeeds, attaching
	// persisted direct_capture_verification proof instead.
	verified := []byte(`{"accessibility":true,"daemon_running":true,"direct_capture_error":null,"direct_capture_status":"not_checked","direct_capture_verification":{"source":"permissions_grant","verified_at":"2026-12-14T12:00:00Z","bundle_id":"com.trycua.driver"},"screen_recording":true,"source":{"bundle_id":"com.trycua.driver"}}`)
	got3, err := parseCuaPermissionsStatusJSON(verified)
	if err != nil {
		t.Fatalf("verified parse: %v", err)
	}
	if got3.DirectCaptureStatus != "ready" {
		t.Fatalf("expected directCaptureStatus=ready from direct_capture_verification, got %+v", got3)
	}

	// Persisted verification must NOT promote directCaptureStatus when Screen Recording is off.
	revokedSR := []byte(`{"accessibility":true,"daemon_running":true,"direct_capture_error":null,"direct_capture_status":"not_checked","direct_capture_verification":{"source":"permissions_grant","verified_at":"2026-12-14T12:00:00Z","bundle_id":"com.trycua.driver"},"screen_recording":false,"source":{"bundle_id":"com.trycua.driver"}}`)
	got4, err := parseCuaPermissionsStatusJSON(revokedSR)
	if err != nil {
		t.Fatalf("revoked screen recording parse: %v", err)
	}
	if got4.DirectCaptureStatus != "not_checked" {
		t.Fatalf("expected directCaptureStatus=not_checked when screen_recording=false, got %+v", got4)
	}

	// Explicit probe_failed must not be overridden by stale verification metadata.
	failedProbe := []byte(`{"accessibility":true,"daemon_running":true,"direct_capture_error":{"code":"probe_failed"},"direct_capture_status":"probe_failed","direct_capture_verification":{"source":"permissions_grant","verified_at":"2026-12-14T12:00:00Z"},"screen_recording":true,"source":{"bundle_id":"com.trycua.driver"}}`)
	got5, err := parseCuaPermissionsStatusJSON(failedProbe)
	if err != nil {
		t.Fatalf("failed probe parse: %v", err)
	}
	if got5.DirectCaptureStatus != "probe_failed" {
		t.Fatalf("expected directCaptureStatus=probe_failed, got %+v", got5)
	}
}

func TestAutomationEnvironmentLiveReadiness(t *testing.T) {
	ctx := context.Background()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { a.Shutdown() })

	a.cuaInstaller = &cuaInstallerConfig{
		goos:   "darwin",
		goarch: "arm64",
		lookExecutable: func(name string) (string, error) {
			if name == "npx" || name == "cua-driver" || name == "bash" || name == "curl" || name == "codesign" {
				return "/usr/local/bin/" + name, nil
			}
			return "", errors.New("not found")
		},
		dirWritable: func(string) bool { return true },
		probePermissions: func(context.Context, cuaInstallerConfig) *model.CuaPermissionsReadiness {
			return &model.CuaPermissionsReadiness{
				Status:              "ok",
				Accessibility:       true,
				ScreenRecording:     false,
				DirectCaptureStatus: "blocked_by_screen_recording",
				DaemonRunning:       true,
				ResponsibleApp:      "CuaDriver",
			}
		},
	}
	a.chromePreflight = &chromeDevToolsPreflightConfig{
		goos:    "darwin",
		homeDir: func() (string, error) { return "/tmp/test-home", nil },
		readFile: func(p string) ([]byte, error) {
			if p != filepath.Join("/tmp/test-home", "Library", "Application Support", "Google", "Chrome", "DevToolsActivePort") {
				return nil, fmt.Errorf("unexpected path %q", p)
			}
			return nil, &os.PathError{Op: "open", Path: p, Err: syscall.EPERM}
		},
		ancestorComms: func(context.Context) []string {
			return []string{
				"/tmp/bin/lever",
				"/Applications/iTerm.app/Contents/MacOS/iTerm2",
			}
		},
	}

	env := a.AutomationEnvironment(ctx)
	if env.MacHostApp != "iTerm" || !env.MacHostAppIsDev {
		t.Fatalf("host app = (%q, %v), want (\"iTerm\", true)", env.MacHostApp, env.MacHostAppIsDev)
	}
	if env.Chrome == nil || env.Chrome.Status != "macos_permission" {
		t.Fatalf("chrome readiness = %+v, want macos_permission", env.Chrome)
	}
	if env.CuaPermissions == nil || env.CuaPermissions.Status != "ok" || !env.CuaPermissions.Accessibility || env.CuaPermissions.ScreenRecording || env.CuaPermissions.DirectCaptureStatus != "blocked_by_screen_recording" {
		t.Fatalf("cua permissions = %+v", env.CuaPermissions)
	}

	// Custom saved chrome-devtools with --isolated should omit Chrome --autoConnect readiness.
	if _, err := a.CreateMCPServer(ctx, model.MCPServerInput{
		ID:         "chrome-devtools",
		Name:       "Chrome DevTools",
		Transport:  "stdio",
		Enabled:    true,
		AgentScope: model.AgentScopeAll,
		Command:    "npx",
		Args:       []string{"-y", "chrome-devtools-mcp@latest", "--autoConnect", "--isolated"},
	}); err != nil {
		t.Fatalf("CreateMCPServer: %v", err)
	}
	envIsolated := a.AutomationEnvironment(ctx)
	if envIsolated.Chrome != nil {
		t.Fatalf("expected nil Chrome readiness when --isolated is set, got %+v", envIsolated.Chrome)
	}

	// Live listener check with custom --channel=canary.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	if _, err := a.UpdateMCPServer(ctx, "chrome-devtools", model.MCPServerInput{
		ID:         "chrome-devtools",
		Name:       "Chrome DevTools",
		Transport:  "stdio",
		Enabled:    true,
		AgentScope: model.AgentScopeAll,
		Command:    "npx",
		Args:       []string{"-y", "chrome-devtools-mcp@latest", "--autoConnect", "--channel=canary"},
	}); err != nil {
		t.Fatalf("UpdateMCPServer: %v", err)
	}
	a.chromePreflight.readFile = func(p string) ([]byte, error) {
		if p != filepath.Join("/tmp/test-home", "Library", "Application Support", "Google", "Chrome Canary", "DevToolsActivePort") {
			return nil, os.ErrNotExist
		}
		return []byte(fmt.Sprintf("%d\n/devtools/browser/test\n", port)), nil
	}
	a.chromePreflight.dialPort = dialLoopbackPort

	envReady := a.AutomationEnvironment(ctx)
	if envReady.Chrome == nil || envReady.Chrome.Status != "ready" || envReady.Chrome.Port != port {
		t.Fatalf("expected Chrome ready on port %d, got %+v", port, envReady.Chrome)
	}
}

func TestVerifyCuaPermissionsAndExistingProfileDaemonStop(t *testing.T) {
	ctx := context.Background()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { a.Shutdown() })

	verified := false
	stopCalls := 0
	a.cuaInstaller = &cuaInstallerConfig{
		goos:   "darwin",
		goarch: "arm64",
		lookExecutable: func(name string) (string, error) {
			return "/usr/local/bin/" + name, nil
		},
		dirWritable: func(string) bool { return true },
		probePermissions: func(context.Context, cuaInstallerConfig) *model.CuaPermissionsReadiness {
			dc := "not_checked"
			if verified {
				dc = "ready"
			}
			return &model.CuaPermissionsReadiness{
				Status:              "ok",
				Accessibility:       true,
				ScreenRecording:     true,
				DirectCaptureStatus: dc,
				DaemonRunning:       true,
				ResponsibleApp:      "CuaDriver",
			}
		},
		verifyPermissions: func(context.Context, cuaInstallerConfig) error {
			verified = true
			return nil
		},
		stopDaemon: func(context.Context, cuaInstallerConfig) error {
			stopCalls++
			return nil
		},
	}
	a.chromePreflight = &chromeDevToolsPreflightConfig{
		goos:     "darwin",
		homeDir:  func() (string, error) { return "/tmp/test-home", nil },
		readFile: func(string) ([]byte, error) { return nil, os.ErrNotExist },
		ancestorComms: func(context.Context) []string {
			return []string{"/Applications/Lever.app/Contents/MacOS/Lever"}
		},
	}

	refreshed, err := a.VerifyCuaPermissions(ctx)
	if err != nil {
		t.Fatalf("VerifyCuaPermissions: %v", err)
	}
	if !verified || refreshed.CuaPermissions == nil || refreshed.CuaPermissions.DirectCaptureStatus != "ready" {
		t.Fatalf("expected directCaptureStatus=ready after verify, got %+v", refreshed.CuaPermissions)
	}

	// Creating cua-driver without existing-profile grant does not stop daemon.
	if _, err := a.CreateMCPServer(ctx, model.MCPServerInput{
		ID:         "cua-driver",
		Name:       "Cua Driver",
		Transport:  "stdio",
		Enabled:    true,
		AgentScope: model.AgentScopeAll,
		Command:    "cua-driver",
		Args:       []string{"mcp"},
	}); err != nil {
		t.Fatalf("CreateMCPServer cua-driver: %v", err)
	}
	if stopCalls != 0 {
		t.Fatalf("stopCalls = %d, want 0", stopCalls)
	}

	// Enabling --grant existing-profile stops the stale daemon so next launch inherits the grant.
	if _, err := a.UpdateMCPServer(ctx, "cua-driver", model.MCPServerInput{
		ID:         "cua-driver",
		Name:       "Cua Driver",
		Transport:  "stdio",
		Enabled:    true,
		AgentScope: model.AgentScopeAll,
		Command:    "cua-driver",
		Args:       []string{"mcp", "--grant", "existing-profile"},
	}); err != nil {
		t.Fatalf("UpdateMCPServer enable grant: %v", err)
	}
	if stopCalls != 1 {
		t.Fatalf("stopCalls = %d, want 1 after enabling grant", stopCalls)
	}

	// Updating description without changing grant should NOT stop daemon again.
	if _, err := a.UpdateMCPServer(ctx, "cua-driver", model.MCPServerInput{
		ID:          "cua-driver",
		Name:        "Cua Driver",
		Description: "Updated description",
		Transport:   "stdio",
		Enabled:     true,
		AgentScope:  model.AgentScopeAll,
		Command:     "cua-driver",
		Args:        []string{"mcp", "--grant=existing-profile"},
	}); err != nil {
		t.Fatalf("UpdateMCPServer description only: %v", err)
	}
	if stopCalls != 1 {
		t.Fatalf("stopCalls = %d, want 1 when grant unchanged", stopCalls)
	}

	// Disabling --grant existing-profile stops daemon again.
	if _, err := a.UpdateMCPServer(ctx, "cua-driver", model.MCPServerInput{
		ID:         "cua-driver",
		Name:       "Cua Driver",
		Transport:  "stdio",
		Enabled:    true,
		AgentScope: model.AgentScopeAll,
		Command:    "cua-driver",
		Args:       []string{"mcp"},
	}); err != nil {
		t.Fatalf("UpdateMCPServer disable grant: %v", err)
	}
	if stopCalls != 2 {
		t.Fatalf("stopCalls = %d, want 2 after disabling grant", stopCalls)
	}
}

func TestVerifyCuaPermissionsCLIExecution(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	argsLog := filepath.Join(tmpDir, "args.log")
	stateFile := filepath.Join(tmpDir, "verified")
	modeFile := filepath.Join(tmpDir, "mode")
	fakeBin := filepath.Join(tmpDir, "cua-driver")

	script := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$*" >> %q
if [ "$1" = "permissions" ] && [ "$2" = "status" ]; then
  if [ -f %q ]; then
    printf '{"accessibility":true,"daemon_running":true,"direct_capture_error":null,"direct_capture_status":"not_checked","direct_capture_verification":{"source":"permissions_grant","verified_at":"2026-12-14T12:00:00Z","bundle_id":"com.trycua.driver"},"screen_recording":true,"source":{"bundle_id":"com.trycua.driver"}}\n'
  else
    printf '{"accessibility":true,"daemon_running":true,"direct_capture_error":null,"direct_capture_status":"not_checked","screen_recording":true,"source":{"bundle_id":"com.trycua.driver"}}\n'
  fi
  exit 0
fi
if [ "$1" = "permissions" ] && [ "$2" = "grant" ]; then
  mode=""
  if [ -f %q ]; then
    mode=$(cat %q)
  fi
  case "$mode" in
    fail)
      printf '\033[33mOpening Cua Driver to set up its permissions.\033[0m\n'
      printf 'A small window walks you through two switches in System Settings: Accessibility, then Screen Recording. This command continues by itself.\n'
      printf 'Accessibility and Screen Recording are on.\n'
      printf 'Taking a test screenshot\n'
      printf 'Cua Driver still can'\''t take a screenshot.\n'
      printf 'Screen Recording is on, but the "screenshots without a picker" question was declined or the test screenshot failed.\n'
      exit 1
      ;;
    slow)
      sleep 5
      exit 0
      ;;
    *)
      touch %q
      printf 'All set. Cua Driver can now use this Mac.\n'
      exit 0
      ;;
  esac
fi
printf 'unexpected invocation: %%s\n' "$*" >&2
exit 2
`, argsLog, stateFile, modeFile, modeFile, stateFile)
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake cua-driver: %v", err)
	}

	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { a.Shutdown() })

	a.cuaInstaller = &cuaInstallerConfig{
		goos:   "darwin",
		goarch: "arm64",
		lookExecutable: func(name string) (string, error) {
			if name == "cua-driver" {
				return fakeBin, nil
			}
			return "", errors.New("not found")
		},
		dirWritable: func(string) bool { return true },
	}
	a.chromePreflight = &chromeDevToolsPreflightConfig{
		goos:     "darwin",
		homeDir:  func() (string, error) { return tmpDir, nil },
		readFile: func(string) ([]byte, error) { return nil, os.ErrNotExist },
		ancestorComms: func(context.Context) []string {
			return []string{"/Applications/Lever.app/Contents/MacOS/Lever"}
		},
	}

	// 1. Happy path: runs `cua-driver permissions grant` and sees ready via direct_capture_verification.
	refreshed, err := a.VerifyCuaPermissions(ctx)
	if err != nil {
		t.Fatalf("VerifyCuaPermissions happy path: %v", err)
	}
	if refreshed.CuaPermissions == nil || refreshed.CuaPermissions.DirectCaptureStatus != "ready" {
		t.Fatalf("expected directCaptureStatus=ready, got %+v", refreshed.CuaPermissions)
	}
	loggedBytes, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatalf("read args log: %v", err)
	}
	logged := string(loggedBytes)
	if !strings.Contains(logged, "permissions grant") || strings.Contains(logged, "check_permissions") {
		t.Fatalf("expected `permissions grant` invocation without `check_permissions`, got:\n%s", logged)
	}

	// 2. Failure path: strips ANSI and surfaces the real failure lines instead of truncated preamble.
	_ = os.Remove(stateFile)
	if err := os.WriteFile(modeFile, []byte("fail"), 0o600); err != nil {
		t.Fatalf("write fail mode: %v", err)
	}
	_, err = a.VerifyCuaPermissions(ctx)
	if err == nil {
		t.Fatalf("expected error on failed permissions grant")
	}
	if strings.Contains(err.Error(), "\x1b[") {
		t.Fatalf("expected ANSI-stripped error, got %q", err.Error())
	}
	if !strings.Contains(err.Error(), "declined") {
		t.Fatalf("expected error to contain failure reason, got %q", err.Error())
	}

	// 3. Timeout waiting on OS consent dialog returns refreshed status without error.
	if err := os.WriteFile(modeFile, []byte("slow"), 0o600); err != nil {
		t.Fatalf("write slow mode: %v", err)
	}
	prevTimeout := cuaPermVerifyTimeout
	cuaPermVerifyTimeout = 150 * time.Millisecond
	t.Cleanup(func() { cuaPermVerifyTimeout = prevTimeout })

	pendingEnv, err := a.VerifyCuaPermissions(ctx)
	if err != nil {
		t.Fatalf("expected nil error on interactive grant timeout, got %v", err)
	}
	if pendingEnv.CuaPermissions == nil || pendingEnv.CuaPermissions.DirectCaptureStatus != "not_checked" {
		t.Fatalf("expected refreshed pending status on timeout, got %+v", pendingEnv.CuaPermissions)
	}

	// 4. JSON refusal formatting extracts refusal.message cleanly.
	refusalJSON := []byte(`{"hint":"ask user","refusal":{"code":"os_permission_prompt_requires_trusted_host","message":"operating-system permission prompts must be initiated by a trusted host"},"status":"refused"}`)
	if got := formatCuaPermissionsGrantError(refusalJSON, nil, errors.New("exit status 1")); !strings.Contains(got, "trusted host") || strings.Contains(got, "{") {
		t.Fatalf("expected extracted refusal message, got %q", got)
	}
}
