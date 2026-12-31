package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"lever/internal/device"
	"lever/internal/model"
)

const (
	egoLiteAppName         = "ego lite.app"
	egoLiteAppleTeamID     = "JGQLC6YQYJ"
	egoLiteDownloadBaseURL = "https://cdn.ego.app/setup/macos"
	egoLiteDownloadSlug    = "egolite-Y7MbxKIuhzFB.dmg"
	egoLiteMaxDMGBytes     = 1 << 30 // 1 GiB
	egoLiteInstallTimeout  = 10 * time.Minute
)

var plistShortVersionRE = regexp.MustCompile(`<key>CFBundleShortVersionString</key>\s*<string>([^<]+)</string>`)

type egoLiteSetupState struct {
	state  model.EgoLiteSetup
	cancel context.CancelFunc
}

type egoInstallerConfig struct {
	goos           string
	goarch         string
	homeDir        func() (string, error)
	downloadURL    func(goarch string) string
	httpClient     *http.Client
	lookExecutable func(string) (string, error)
	dirWritable    func(string) bool
	runCommand     func(ctx context.Context, name string, args ...string) ([]byte, error)
	systemAppsDir  string
}

func defaultEgoInstallerConfig() egoInstallerConfig {
	return egoInstallerConfig{
		goos:           runtime.GOOS,
		goarch:         runtime.GOARCH,
		homeDir:        os.UserHomeDir,
		downloadURL:    egoLiteOfficialDMGURL,
		lookExecutable: device.Executable,
		dirWritable:    isDirWritable,
		runCommand: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return exec.CommandContext(ctx, name, args...).CombinedOutput()
		},
		systemAppsDir: "/Applications",
	}
}

func egoLiteOfficialDMGURL(goarch string) string {
	arch := "arm64"
	if goarch == "amd64" {
		arch = "x64"
	}
	return fmt.Sprintf("%s/%s/%s", egoLiteDownloadBaseURL, arch, egoLiteDownloadSlug)
}

func (a *App) egoInstallerCfg() egoInstallerConfig {
	cfg := defaultEgoInstallerConfig()
	if a == nil || a.egoInstaller == nil {
		return cfg
	}
	ov := a.egoInstaller
	if ov.goos != "" {
		cfg.goos = ov.goos
	}
	if ov.goarch != "" {
		cfg.goarch = ov.goarch
	}
	if ov.homeDir != nil {
		cfg.homeDir = ov.homeDir
	}
	if ov.downloadURL != nil {
		cfg.downloadURL = ov.downloadURL
	}
	if ov.httpClient != nil {
		cfg.httpClient = ov.httpClient
	}
	if ov.lookExecutable != nil {
		cfg.lookExecutable = ov.lookExecutable
	}
	if ov.dirWritable != nil {
		cfg.dirWritable = ov.dirWritable
	}
	if ov.runCommand != nil {
		cfg.runCommand = ov.runCommand
	}
	if ov.systemAppsDir != "" {
		cfg.systemAppsDir = ov.systemAppsDir
	}
	return cfg
}

func egoLiteAppPathFor(cfg egoInstallerConfig) string {
	if cfg.goos != "darwin" {
		return ""
	}
	dirs := []string{cfg.systemAppsDir}
	if home, err := cfg.homeDir(); err == nil && home != "" {
		dirs = append(dirs, filepath.Join(home, "Applications"))
	}
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		candidate := filepath.Join(dir, egoLiteAppName)
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			return candidate
		}
	}
	return ""
}

func readMacAppShortVersion(appPath string) string {
	if appPath == "" {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(appPath, "Contents", "Info.plist"))
	if err != nil {
		return ""
	}
	if m := plistShortVersionRE.FindSubmatch(raw); m != nil {
		return strings.TrimSpace(string(m[1]))
	}
	return ""
}

func egoLiteCLIAvailableFor(cfg egoInstallerConfig) bool {
	if _, err := cfg.lookExecutable("ego-browser"); err == nil {
		return true
	}
	if home, err := cfg.homeDir(); err == nil && home != "" {
		p := filepath.Join(home, ".local", "bin", "ego-browser")
		if info, err := os.Stat(p); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return true
		}
	}
	return false
}

func egoLiteInstallTargetDir(cfg egoInstallerConfig) (string, bool) {
	if cfg.systemAppsDir != "" && cfg.dirWritable(cfg.systemAppsDir) {
		return cfg.systemAppsDir, true
	}
	if home, err := cfg.homeDir(); err == nil && home != "" {
		userApps := filepath.Join(home, "Applications")
		if err := os.MkdirAll(userApps, 0o755); err == nil && cfg.dirWritable(userApps) {
			return userApps, true
		}
	}
	return "", false
}

func egoLiteInstallCapability(cfg egoInstallerConfig) (bool, string) {
	if cfg.goos != "darwin" || (cfg.goarch != "arm64" && cfg.goarch != "amd64") {
		return false, "unsupported_platform"
	}
	for _, tool := range []string{"/usr/bin/hdiutil", "/usr/bin/codesign", "/usr/sbin/spctl", "/usr/bin/ditto"} {
		if _, err := os.Stat(tool); err != nil {
			return false, "missing_tools"
		}
	}
	if _, ok := egoLiteInstallTargetDir(cfg); !ok {
		return false, "applications_not_writable"
	}
	return true, ""
}

func (a *App) probeEgoLiteStatus() *model.EgoLiteStatus {
	cfg := a.egoInstallerCfg()
	appPath := egoLiteAppPathFor(cfg)
	cliAvail := egoLiteCLIAvailableFor(cfg)
	installable, reason := egoLiteInstallCapability(cfg)
	return &model.EgoLiteStatus{
		Installed:     appPath != "" || cliAvail,
		CLIAvailable:  cliAvail,
		Version:       readMacAppShortVersion(appPath),
		AppPath:       appPath,
		Installable:   installable,
		InstallReason: reason,
	}
}

func isEgoSetupBusyPhase(phase string) bool {
	switch phase {
	case "downloading", "verifying", "installing", "opening", "cancelling":
		return true
	default:
		return false
	}
}

func (a *App) EgoLiteSetup() model.EgoLiteSetup {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.egoSetup == nil {
		return model.EgoLiteSetup{Phase: "idle"}
	}
	return a.egoSetup.state
}

func (a *App) setEgoSetupPhase(phase, version, appPath, errMsg string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.egoSetup == nil {
		a.egoSetup = &egoLiteSetupState{}
	}
	a.egoSetup.state.Phase = phase
	if version != "" {
		a.egoSetup.state.Version = version
	}
	if appPath != "" {
		a.egoSetup.state.AppPath = appPath
	}
	a.egoSetup.state.Error = errMsg
}

func (a *App) cancelEgoLiteSetup() {
	a.mu.Lock()
	var cancel context.CancelFunc
	if a.egoSetup != nil && isEgoSetupBusyPhase(a.egoSetup.state.Phase) {
		a.egoSetup.state.Phase = "cancelling"
		cancel = a.egoSetup.cancel
	}
	a.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// SetupEgoLite starts a verified macOS one-click install, opens the installed
// app to complete first-run onboarding, or cancels an active install.
func (a *App) SetupEgoLite(ctx context.Context, action string) (model.EgoLiteSetup, error) {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "cancel":
		a.cancelEgoLiteSetup()
		return a.EgoLiteSetup(), nil

	case "open":
		cfg := a.egoInstallerCfg()
		if cfg.goos != "darwin" {
			return a.EgoLiteSetup(), invalid("Opening Ego Lite automatically is currently supported on macOS")
		}
		appPath := egoLiteAppPathFor(cfg)
		if appPath == "" {
			return a.EgoLiteSetup(), conflict("Ego Lite is not installed yet")
		}
		if out, err := cfg.runCommand(ctx, "/usr/bin/open", appPath); err != nil {
			return a.EgoLiteSetup(), conflict(fmt.Sprintf("Failed to open Ego Lite: %s", strings.TrimSpace(string(out))))
		}
		return a.EgoLiteSetup(), nil

	case "install":
		cfg := a.egoInstallerCfg()
		if installable, reason := egoLiteInstallCapability(cfg); !installable {
			return a.EgoLiteSetup(), invalid("Ego Lite one-click install unavailable: " + reason)
		}
		a.mu.Lock()
		if a.closed {
			a.mu.Unlock()
			return a.EgoLiteSetup(), conflict("Backend is shutting down")
		}
		if a.egoSetup != nil && isEgoSetupBusyPhase(a.egoSetup.state.Phase) {
			st := a.egoSetup.state
			a.mu.Unlock()
			return st, nil
		}
		runCtx, cancel := context.WithTimeout(a.ctx, egoLiteInstallTimeout)
		a.egoSetup = &egoLiteSetupState{
			state:  model.EgoLiteSetup{Phase: "downloading"},
			cancel: cancel,
		}
		st := a.egoSetup.state
		a.wg.Add(1)
		a.mu.Unlock()

		go func() {
			defer a.wg.Done()
			defer cancel()
			a.runEgoLiteInstall(runCtx, cfg)
		}()
		return st, nil

	default:
		return a.EgoLiteSetup(), invalid("action must be 'install', 'open', or 'cancel'")
	}
}

func (a *App) runEgoLiteInstall(ctx context.Context, cfg egoInstallerConfig) {
	finishErr := func(err error) {
		if errors.Is(err, context.Canceled) || ctx.Err() == context.Canceled {
			a.setEgoSetupPhase("cancelled", "", "", "")
			return
		}
		a.setEgoSetupPhase("failed", "", "", strings.TrimSpace(err.Error()))
	}

	// If already installed, verify and open it directly for onboarding.
	if existing := egoLiteAppPathFor(cfg); existing != "" {
		a.setEgoSetupPhase("verifying", readMacAppShortVersion(existing), existing, "")
		if err := verifyMacEgoLiteApp(ctx, cfg, existing); err == nil {
			a.setEgoSetupPhase("opening", readMacAppShortVersion(existing), existing, "")
			_, _ = cfg.runCommand(ctx, "/usr/bin/open", existing)
			a.setEgoSetupPhase("installed", readMacAppShortVersion(existing), existing, "")
			return
		}
	}

	tmpDir, err := os.MkdirTemp("", "lever-ego-install-")
	if err != nil {
		finishErr(fmt.Errorf("create temp dir: %w", err))
		return
	}
	defer os.RemoveAll(tmpDir)

	dmgPath := filepath.Join(tmpDir, "egolite.dmg")
	if err := downloadEgoLiteDMG(ctx, cfg, cfg.downloadURL(cfg.goarch), dmgPath); err != nil {
		finishErr(err)
		return
	}

	a.setEgoSetupPhase("verifying", "", "", "")
	mountDir := filepath.Join(tmpDir, "mnt")
	if err := os.MkdirAll(mountDir, 0o700); err != nil {
		finishErr(fmt.Errorf("prepare mount dir: %w", err))
		return
	}
	if out, err := cfg.runCommand(ctx, "/usr/bin/hdiutil", "attach", "-readonly", "-nobrowse", "-noautoopen", "-mountpoint", mountDir, dmgPath); err != nil {
		finishErr(fmt.Errorf("mount installer image: %s", firstNonEmptyLine(string(out), err.Error())))
		return
	}
	defer func() {
		detachCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = cfg.runCommand(detachCtx, "/usr/bin/hdiutil", "detach", "-force", mountDir)
	}()

	srcApp := filepath.Join(mountDir, egoLiteAppName)
	if info, err := os.Stat(srcApp); err != nil || !info.IsDir() {
		finishErr(errors.New("installer image does not contain ego lite.app"))
		return
	}
	if err := verifyMacEgoLiteApp(ctx, cfg, srcApp); err != nil {
		finishErr(err)
		return
	}
	ver := readMacAppShortVersion(srcApp)

	a.setEgoSetupPhase("installing", ver, "", "")
	targetDir, ok := egoLiteInstallTargetDir(cfg)
	if !ok {
		finishErr(errors.New("Applications folder is not writable"))
		return
	}
	destApp := filepath.Join(targetDir, egoLiteAppName)
	stageApp := filepath.Join(targetDir, fmt.Sprintf(".ego-lite-install-%d.app", time.Now().UnixNano()))
	if out, err := cfg.runCommand(ctx, "/usr/bin/ditto", srcApp, stageApp); err != nil {
		_ = os.RemoveAll(stageApp)
		finishErr(fmt.Errorf("copy app bundle: %s", firstNonEmptyLine(string(out), err.Error())))
		return
	}
	if err := verifyMacEgoLiteApp(ctx, cfg, stageApp); err != nil {
		_ = os.RemoveAll(stageApp)
		finishErr(err)
		return
	}
	// Replace existing broken bundle atomically when possible.
	backupApp := ""
	if _, err := os.Stat(destApp); err == nil {
		backupApp = filepath.Join(targetDir, fmt.Sprintf(".ego-lite-backup-%d.app", time.Now().UnixNano()))
		if err := os.Rename(destApp, backupApp); err != nil {
			_ = os.RemoveAll(stageApp)
			finishErr(fmt.Errorf("replace existing app: %w", err))
			return
		}
	}
	if err := os.Rename(stageApp, destApp); err != nil {
		if backupApp != "" {
			_ = os.Rename(backupApp, destApp)
		}
		_ = os.RemoveAll(stageApp)
		finishErr(fmt.Errorf("finalize app install: %w", err))
		return
	}
	if backupApp != "" {
		_ = os.RemoveAll(backupApp)
	}

	a.setEgoSetupPhase("opening", ver, destApp, "")
	_, _ = cfg.runCommand(ctx, "/usr/bin/open", destApp)
	a.setEgoSetupPhase("installed", ver, destApp, "")
}

func downloadEgoLiteDMG(ctx context.Context, cfg egoInstallerConfig, rawURL, destPath string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	client := cfg.httpClient
	if client == nil {
		client = &http.Client{Timeout: 8 * time.Minute}
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("download installer: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download installer: HTTP %d", resp.StatusCode)
	}
	f, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	n, copyErr := io.Copy(f, io.LimitReader(resp.Body, egoLiteMaxDMGBytes+1))
	closeErr := f.Close()
	if copyErr != nil {
		return fmt.Errorf("download installer: %w", copyErr)
	}
	if closeErr != nil {
		return closeErr
	}
	if n > egoLiteMaxDMGBytes {
		return errors.New("installer download exceeded size limit")
	}
	return nil
}

func verifyMacEgoLiteApp(ctx context.Context, cfg egoInstallerConfig, appPath string) error {
	if out, err := cfg.runCommand(ctx, "/usr/bin/codesign", "--verify", "--deep", appPath); err != nil {
		return fmt.Errorf("code signature check failed: %s", firstNonEmptyLine(string(out), err.Error()))
	}
	infoOut, err := cfg.runCommand(ctx, "/usr/bin/codesign", "-dv", "--verbose=2", appPath)
	if err != nil || !strings.Contains(string(infoOut), "TeamIdentifier="+egoLiteAppleTeamID) {
		return errors.New("signature TeamIdentifier does not match Citro Labs")
	}
	spctlOut, err := cfg.runCommand(ctx, "/usr/sbin/spctl", "-a", "-vv", "-t", "exec", appPath)
	text := string(spctlOut)
	if err != nil || !strings.Contains(text, "accepted") || !strings.Contains(text, "Notarized") {
		return fmt.Errorf("Apple notarization check failed: %s", firstNonEmptyLine(text, fmt.Sprint(err)))
	}
	return nil
}

func firstNonEmptyLine(text, fallback string) string {
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			if len(trimmed) > 220 {
				return trimmed[:220] + "…"
			}
			return trimmed
		}
	}
	return fallback
}
