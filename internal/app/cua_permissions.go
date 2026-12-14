package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
	"lever/internal/model"
)

const (
	cuaPermStatusTimeout = 4 * time.Second
	cuaDaemonStopTimeout = 3 * time.Second
)

var cuaPermVerifyTimeout = 60 * time.Second

type cuaDirectCaptureVerification struct {
	Source                string `json:"source"`
	VerifiedAt            string `json:"verified_at"`
	VerifiedAtUnixSeconds int64  `json:"verified_at_unix_seconds"`
	BundleID              string `json:"bundle_id"`
}

func (v *cuaDirectCaptureVerification) isValid() bool {
	if v == nil {
		return false
	}
	return strings.TrimSpace(v.VerifiedAt) != "" ||
		v.VerifiedAtUnixSeconds > 0 ||
		strings.TrimSpace(v.Source) != ""
}

type cuaPermStatusPayload struct {
	Accessibility             bool                          `json:"accessibility"`
	ScreenRecording           bool                          `json:"screen_recording"`
	DirectCaptureStatus       string                        `json:"direct_capture_status"`
	DirectCaptureError        any                           `json:"direct_capture_error"`
	DirectCaptureVerification *cuaDirectCaptureVerification `json:"direct_capture_verification"`
	DaemonRunning             bool                          `json:"daemon_running"`
	Source                    *struct {
		BundleID              string `json:"bundle_id"`
		ResponsibleBundleID   string `json:"responsible_bundle_id"`
		ResponsibleExecutable string `json:"responsible_executable"`
	} `json:"source"`
}

func parseCuaPermissionsStatusJSON(raw []byte) (*model.CuaPermissionsReadiness, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("empty cua-driver permissions status output")
	}
	// Tolerate any leading non-JSON diagnostic line by locating the first '{'.
	if idx := bytes.IndexByte(trimmed, '{'); idx > 0 {
		trimmed = trimmed[idx:]
	}
	var payload cuaPermStatusPayload
	if err := json.Unmarshal(trimmed, &payload); err != nil {
		return nil, err
	}
	appName := ""
	if payload.Source != nil {
		if name := extractMacAppName(payload.Source.ResponsibleExecutable); name != "" {
			appName = name
		} else {
			bid := strings.TrimSpace(payload.Source.ResponsibleBundleID)
			if bid == "" {
				bid = strings.TrimSpace(payload.Source.BundleID)
			}
			switch bid {
			case "com.trycua.driver":
				appName = "CuaDriver"
			default:
				appName = bid
			}
		}
	}
	if appName == "" {
		appName = "CuaDriver"
	}
	dcStatus := normalizeCuaDirectCaptureStatus(payload.DirectCaptureStatus)
	if payload.ScreenRecording && payload.DirectCaptureError == nil &&
		(dcStatus == "not_checked" || dcStatus == "") &&
		payload.DirectCaptureVerification.isValid() {
		dcStatus = "ready"
	}
	return &model.CuaPermissionsReadiness{
		Status:              "ok",
		Accessibility:       payload.Accessibility,
		ScreenRecording:     payload.ScreenRecording,
		DirectCaptureStatus: dcStatus,
		DaemonRunning:       payload.DaemonRunning,
		ResponsibleApp:      appName,
	}, nil
}

func normalizeCuaDirectCaptureStatus(raw string) string {
	switch strings.TrimSpace(raw) {
	case "ready", "not_checked", "unavailable", "blocked_by_screen_recording", "probe_failed", "timed_out":
		return strings.TrimSpace(raw)
	default:
		return ""
	}
}

func probeCuaPermissionsStatus(ctx context.Context, cfg cuaInstallerConfig) *model.CuaPermissionsReadiness {
	if cfg.goos != "darwin" {
		return nil
	}
	if cfg.probePermissions != nil {
		return cfg.probePermissions(ctx, cfg)
	}
	bin, err := cfg.lookExecutable("cua-driver")
	if err != nil {
		return nil
	}
	pCtx, cancel := context.WithTimeout(ctx, cuaPermStatusTimeout)
	defer cancel()
	cmd := exec.CommandContext(pCtx, bin, "permissions", "status", "--json")
	cmd.WaitDelay = 500 * time.Millisecond
	if cfg.baseEnv != nil {
		cmd.Env = cfg.baseEnv()
	}
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(err.Error())
		if exitErr, ok := err.(*exec.ExitError); ok {
			if stderr := strings.TrimSpace(string(exitErr.Stderr)); stderr != "" {
				msg = clipRunes(stderr, 220)
			}
		}
		return &model.CuaPermissionsReadiness{
			Status:  "error",
			Message: msg,
		}
	}
	parsed, err := parseCuaPermissionsStatusJSON(out)
	if err != nil {
		return &model.CuaPermissionsReadiness{
			Status:  "error",
			Message: clipRunes(err.Error(), 220),
		}
	}
	return parsed
}

// VerifyCuaPermissions invokes Cua Driver's official trusted-host `permissions grant`
// flow on macOS (which verifies ScreenCaptureKit direct capture and records the
// verification evidence) and returns the refreshed host readiness.
func (a *App) VerifyCuaPermissions(ctx context.Context) (model.AutomationEnvironment, error) {
	cfg := a.cuaInstallerCfg()
	if cfg.goos != "darwin" {
		return model.AutomationEnvironment{}, invalid("Cua Driver macOS permission verification is only available on macOS")
	}
	if cfg.verifyPermissions != nil {
		if err := cfg.verifyPermissions(ctx, cfg); err != nil {
			return model.AutomationEnvironment{}, err
		}
		return a.AutomationEnvironment(ctx), nil
	}
	bin, err := cfg.lookExecutable("cua-driver")
	if err != nil {
		return model.AutomationEnvironment{}, invalid("cua-driver is not installed on this host")
	}

	// Run Cua Driver's official `permissions grant` CLI flow rather than
	// `call check_permissions {"prompt":true}`, which Cua Driver refuses on the
	// agent tool path (`os_permission_prompt_requires_trusted_host`).
	vCtx, cancel := context.WithTimeout(ctx, cuaPermVerifyTimeout)
	defer cancel()
	cmd := exec.CommandContext(vCtx, bin, "permissions", "grant")
	cmd.WaitDelay = 500 * time.Millisecond
	if cfg.baseEnv != nil {
		cmd.Env = cfg.baseEnv()
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return model.AutomationEnvironment{}, ctx.Err()
		}
		// If the macOS permission prompt or CuaDriver onboarding window is still
		// open awaiting user action when our bounded wait elapses, return the
		// refreshed status so the UI can guide the user and auto-recheck on focus.
		if errors.Is(vCtx.Err(), context.DeadlineExceeded) {
			return a.AutomationEnvironment(ctx), nil
		}
		return model.AutomationEnvironment{}, fmt.Errorf(
			"verify Cua Driver permissions: %s",
			formatCuaPermissionsGrantError(stdout.Bytes(), stderr.Bytes(), err),
		)
	}
	return a.AutomationEnvironment(ctx), nil
}

func formatCuaPermissionsGrantError(stdout, stderr []byte, err error) string {
	for _, raw := range [][]byte{stderr, stdout} {
		if msg := extractCuaJSONRefusalMessage(raw); msg != "" {
			return clipRunes(msg, 240)
		}
	}
	if cleanErr := summarizeCuaCLIOutput(string(stderr)); cleanErr != "" {
		return clipRunes(cleanErr, 240)
	}
	if cleanOut := summarizeCuaCLIOutput(string(stdout)); cleanOut != "" {
		return clipRunes(cleanOut, 240)
	}
	return clipRunes(strings.TrimSpace(err.Error()), 240)
}

func extractCuaJSONRefusalMessage(raw []byte) string {
	trimmed := bytes.TrimSpace([]byte(ansi.Strip(string(raw))))
	if len(trimmed) == 0 {
		return ""
	}
	if idx := bytes.IndexByte(trimmed, '{'); idx > 0 {
		trimmed = trimmed[idx:]
	}
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return ""
	}
	var payload struct {
		Hint    string `json:"hint"`
		Message string `json:"message"`
		Refusal *struct {
			Message string `json:"message"`
		} `json:"refusal"`
	}
	if err := json.Unmarshal(trimmed, &payload); err != nil {
		return ""
	}
	if payload.Refusal != nil && strings.TrimSpace(payload.Refusal.Message) != "" {
		return strings.TrimSpace(payload.Refusal.Message)
	}
	if strings.TrimSpace(payload.Message) != "" {
		return strings.TrimSpace(payload.Message)
	}
	return strings.TrimSpace(payload.Hint)
}

func summarizeCuaCLIOutput(raw string) string {
	cleaned := ansi.Strip(raw)
	lines := strings.Split(strings.ReplaceAll(cleaned, "\r\n", "\n"), "\n")
	nonEmpty := make([]string, 0, len(lines))
	for _, line := range lines {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			nonEmpty = append(nonEmpty, trimmed)
		}
	}
	if len(nonEmpty) == 0 {
		return ""
	}
	for i, line := range nonEmpty {
		lower := strings.ToLower(line)
		if strings.Contains(lower, "still can't") ||
			strings.Contains(lower, "declined") ||
			strings.Contains(lower, "failed") ||
			strings.Contains(lower, "error") ||
			strings.Contains(lower, "denied") ||
			strings.Contains(lower, "refused") {
			end := i + 2
			if end > len(nonEmpty) {
				end = len(nonEmpty)
			}
			return strings.Join(nonEmpty[i:end], " ")
		}
	}
	start := len(nonEmpty) - 2
	if start < 0 {
		start = 0
	}
	return strings.Join(nonEmpty[start:], " ")
}

// cuaHasExistingProfileGrant returns true when cua-driver MCP args include
// --grant existing-profile (or --grant=existing-profile).
func cuaHasExistingProfileGrant(args []string) bool {
	for i := 0; i < len(args); i++ {
		arg := strings.TrimSpace(args[i])
		if strings.EqualFold(arg, "--grant=existing-profile") {
			return true
		}
		if strings.EqualFold(arg, "--grant") && i+1 < len(args) {
			if strings.EqualFold(strings.TrimSpace(args[i+1]), "existing-profile") {
				return true
			}
		}
	}
	return false
}

// stopCuaDaemon asks any running Cua Driver daemon to stop gracefully so the
// next MCP launch picks up updated startup grants (such as --grant existing-profile).
func (a *App) stopCuaDaemon(ctx context.Context) {
	cfg := a.cuaInstallerCfg()
	if cfg.stopDaemon != nil {
		_ = cfg.stopDaemon(ctx, cfg)
		return
	}
	bin, err := cfg.lookExecutable("cua-driver")
	if err != nil {
		return
	}
	sCtx, cancel := context.WithTimeout(ctx, cuaDaemonStopTimeout)
	defer cancel()
	cmd := exec.CommandContext(sCtx, bin, "stop")
	if cfg.baseEnv != nil {
		cmd.Env = cfg.baseEnv()
	}
	_ = cmd.Run()
}
