package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"lever/internal/device"
	"lever/internal/model"
	"lever/internal/provider"
	"lever/internal/store"
)

const (
	providerCLIInstallTimeout  = 10 * time.Minute
	providerCLIInstallLogLimit = 8 << 10
)

type providerCLIInstall struct {
	state  model.ProviderCLIInstall
	cancel context.CancelFunc
}

type cliInstallSpec struct {
	contributionID string
	managed        bool
	execPath       string
	args           []string
	displayCmd     string
}

func resolveCLIInstallSpec(goos, pluginID string, lookExecutable func(string) (string, error)) (cliInstallSpec, error) {
	switch pluginID {
	case "lever.antigravity":
		return cliInstallSpec{
			contributionID: "antigravity",
			managed:        true,
			displayCmd:     "Install managed Antigravity runtime from the official ACP registry",
		}, nil
	case "lever.claude":
		if goos == "windows" {
			ps, err := findPowerShell(lookExecutable)
			if err != nil {
				return cliInstallSpec{}, err
			}
			return cliInstallSpec{
				contributionID: "claude",
				execPath:       ps,
				args:           []string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", "irm https://claude.ai/install.ps1 | iex"},
				displayCmd:     "irm https://claude.ai/install.ps1 | iex",
			}, nil
		}
		bash, err := lookExecutable("bash")
		if err != nil {
			return cliInstallSpec{}, invalid("bash was not found on this machine")
		}
		if _, err := lookExecutable("curl"); err != nil {
			return cliInstallSpec{}, invalid("curl was not found on this machine")
		}
		return cliInstallSpec{
			contributionID: "claude",
			execPath:       bash,
			args:           []string{"-c", "set -o pipefail; curl -fsSL https://claude.ai/install.sh | bash"},
			displayCmd:     "curl -fsSL https://claude.ai/install.sh | bash",
		}, nil
	case "lever.codex":
		if goos == "windows" {
			ps, err := findPowerShell(lookExecutable)
			if err != nil {
				return cliInstallSpec{}, err
			}
			return cliInstallSpec{
				contributionID: "codex",
				execPath:       ps,
				args:           []string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", "irm https://chatgpt.com/codex/install.ps1 | iex"},
				displayCmd:     "irm https://chatgpt.com/codex/install.ps1 | iex",
			}, nil
		}
		sh, err := lookExecutable("sh")
		if err != nil {
			return cliInstallSpec{}, invalid("sh was not found on this machine")
		}
		if _, err := lookExecutable("curl"); err != nil {
			return cliInstallSpec{}, invalid("curl was not found on this machine")
		}
		return cliInstallSpec{
			contributionID: "codex",
			execPath:       sh,
			args:           []string{"-c", "curl -fsSL https://chatgpt.com/codex/install.sh | sh"},
			displayCmd:     "curl -fsSL https://chatgpt.com/codex/install.sh | sh",
		}, nil
	case "lever.pi":
		if goos == "windows" {
			npm, err := lookExecutable("npm")
			if err != nil {
				return cliInstallSpec{}, invalid("npm was not found on this machine; install Node.js first")
			}
			return cliInstallSpec{
				contributionID: "pi",
				execPath:       npm,
				args:           []string{"install", "-g", "--ignore-scripts", "@earendil-works/pi-coding-agent"},
				displayCmd:     "npm install -g --ignore-scripts @earendil-works/pi-coding-agent",
			}, nil
		}
		sh, err := lookExecutable("sh")
		if err != nil {
			return cliInstallSpec{}, invalid("sh was not found on this machine")
		}
		if _, err := lookExecutable("curl"); err != nil {
			return cliInstallSpec{}, invalid("curl was not found on this machine")
		}
		return cliInstallSpec{
			contributionID: "pi",
			execPath:       sh,
			args:           []string{"-c", "curl -fsSL https://pi.dev/install.sh | sh"},
			displayCmd:     "curl -fsSL https://pi.dev/install.sh | sh",
		}, nil
	default:
		return cliInstallSpec{}, invalid("One-click installation is not available for this runtime")
	}
}

func findPowerShell(lookExecutable func(string) (string, error)) (string, error) {
	if p, err := lookExecutable("pwsh"); err == nil {
		return p, nil
	}
	if p, err := lookExecutable("powershell"); err == nil {
		return p, nil
	}
	return "", invalid("PowerShell was not found on this machine")
}

// ProviderCLIInstalls returns transient host-owned one-click CLI install states.
func (a *App) ProviderCLIInstalls() map[string]model.ProviderCLIInstall {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make(map[string]model.ProviderCLIInstall, len(a.cliInstalls))
	for id, entry := range a.cliInstalls {
		if entry != nil {
			out[id] = entry.state
		}
	}
	return out
}

// InstallProviderCLI starts or cancels an explicit user-triggered one-click
// installation for a supported built-in runtime plugin.
func (a *App) InstallProviderCLI(ctx context.Context, pluginID, action string) (model.ProviderCLIInstall, error) {
	pluginID = strings.TrimSpace(pluginID)
	action = strings.TrimSpace(action)
	if pluginID == "" {
		return model.ProviderCLIInstall{}, invalid("pluginId is required")
	}

	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return model.ProviderCLIInstall{}, conflict("Application is closing")
	}
	if action == "cancel" {
		if entry := a.cliInstalls[pluginID]; entry != nil && entry.cancel != nil {
			entry.cancel()
			entry.state.Phase = "cancelling"
			st := entry.state
			a.mu.Unlock()
			return st, nil
		}
		a.mu.Unlock()
		return model.ProviderCLIInstall{PluginID: pluginID, Phase: "idle"}, nil
	}
	if action != "install" {
		a.mu.Unlock()
		return model.ProviderCLIInstall{}, invalid("Unsupported install action")
	}
	if entry := a.cliInstalls[pluginID]; entry != nil && entry.cancel != nil {
		a.mu.Unlock()
		return model.ProviderCLIInstall{}, conflict("Installation is already in progress for this runtime")
	}

	p, err := store.Get[model.Plugin](ctx, a.Store.DB, "SELECT data FROM plugins WHERE id=?", pluginID)
	if err != nil {
		a.mu.Unlock()
		return model.ProviderCLIInstall{}, err
	}
	if !p.Builtin || !p.Installed || !p.Enabled {
		a.mu.Unlock()
		return model.ProviderCLIInstall{}, invalid("This runtime plugin is disabled or unavailable")
	}

	spec, err := resolveCLIInstallSpec(runtime.GOOS, pluginID, device.Executable)
	if err != nil {
		a.mu.Unlock()
		return model.ProviderCLIInstall{}, err
	}

	work, cancel := context.WithTimeout(a.ctx, providerCLIInstallTimeout)
	entry := &providerCLIInstall{
		state: model.ProviderCLIInstall{
			PluginID: pluginID,
			Phase:    "installing",
			Log:      "$ " + spec.displayCmd,
		},
		cancel: cancel,
	}
	if a.cliInstalls == nil {
		a.cliInstalls = map[string]*providerCLIInstall{}
	}
	a.cliInstalls[pluginID] = entry
	initial := entry.state
	a.wg.Add(1)
	a.mu.Unlock()

	go func() {
		defer a.wg.Done()
		defer cancel()

		var (
			version     string
			providerID  string
			loginStatus string
			runErr      error
		)

		logTail := newCuaLogTail(providerCLIInstallLogLimit, func(snapshot string) {
			a.mu.Lock()
			if a.cliInstalls[pluginID] == entry {
				entry.state.Log = snapshot
			}
			a.mu.Unlock()
		})
		_, _ = fmt.Fprintf(logTail, "$ %s\n", spec.displayCmd)

		if spec.managed {
			version, providerID, loginStatus, runErr = a.runManagedAntigravityInstall(work, logTail)
		} else {
			version, providerID, loginStatus, runErr = a.runOfficialCLIInstall(work, pluginID, spec, logTail)
		}

		finalLog := logTail.String()
		a.mu.Lock()
		if a.cliInstalls[pluginID] == entry {
			entry.cancel = nil
			entry.state.Log = finalLog
			switch {
			case errors.Is(work.Err(), context.Canceled):
				entry.state.Phase = "cancelled"
				entry.state.Error = ""
			case errors.Is(work.Err(), context.DeadlineExceeded):
				entry.state.Phase = "failed"
				entry.state.Error = "Installation timed out. Try again or install manually in your terminal."
			case runErr != nil:
				entry.state.Phase = "failed"
				entry.state.Error = clipInstallError(runErr.Error())
			default:
				entry.state.Phase = "installed"
				entry.state.Version = version
				entry.state.ProviderID = providerID
				entry.state.LoginStatus = loginStatus
				entry.state.Error = ""
			}
		}
		a.mu.Unlock()
	}()

	return initial, nil
}

func (a *App) runManagedAntigravityInstall(ctx context.Context, logTail *cuaLogTail) (version, providerID, loginStatus string, err error) {
	_, _ = fmt.Fprintln(logTail, "Checking official ACP registry for Antigravity…")
	stateCtx := provider.WithStateDir(ctx, a.Store.Dir)
	version, updated, err := provider.InstallAntigravity(stateCtx, model.Provider{
		PluginID:       "lever.antigravity",
		ContributionID: "antigravity",
		Type:           "antigravity",
	})
	if err != nil {
		return "", "", "", err
	}
	if updated {
		_, _ = fmt.Fprintf(logTail, "Installed Antigravity %s (SHA-256 verified).\n", version)
	} else {
		_, _ = fmt.Fprintf(logTail, "Antigravity %s is already up to date.\n", version)
	}

	configs, err := a.providerConfigs(ctx)
	if err != nil {
		return version, "", "", err
	}
	var managed *model.Provider
	for i := range configs {
		if configs[i].PluginID == "lever.antigravity" && configs[i].Command == "" {
			managed = &configs[i]
			break
		}
	}
	var saved model.Provider
	if managed == nil {
		saved, err = a.SaveProvider(ctx, ProviderInput{
			Provider: model.Provider{
				PluginID:       "lever.antigravity",
				ContributionID: "antigravity",
				Type:           "antigravity",
				Name:           "Antigravity",
				Enabled:        true,
				Command:        "",
				Args:           []string{},
			},
		})
		if err != nil {
			return version, "", "", err
		}
	} else if !managed.Enabled {
		updatedCfg := *managed
		updatedCfg.Enabled = true
		saved, err = a.SaveProvider(ctx, ProviderInput{Provider: updatedCfg})
		if err != nil {
			return version, "", "", err
		}
	} else {
		saved = *managed
		_ = a.InitStarterAgent()
		a.emitProvidersEvent(ctx)
	}

	if provider.HasLocalAuthHint(stateCtx, saved) {
		loginStatus = "signedIn"
	}
	return version, saved.ID, loginStatus, nil
}

func (a *App) runOfficialCLIInstall(ctx context.Context, pluginID string, spec cliInstallSpec, logTail *cuaLogTail) (version, providerID, loginStatus string, err error) {
	home, _ := os.UserHomeDir()
	cmd := device.Command(spec.execPath, spec.args...)
	if home != "" {
		cmd.Dir = home
	}
	cmd.Stdin = nil
	cmd.Stdout = logTail
	cmd.Stderr = logTail
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = device.StripControlPlaneEnv(cmd.Env)

	if err := cmd.Start(); err != nil {
		return "", "", "", fmt.Errorf("Start installer: %w", err)
	}
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			device.TerminateCommand(cmd)
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
		case <-done:
		}
	}()
	waitErr := cmd.Wait()
	close(done)
	if waitErr != nil {
		if ctx.Err() != nil {
			return "", "", "", ctx.Err()
		}
		if last := lastNonEmptyLine(logTail.String()); last != "" {
			return "", "", "", fmt.Errorf("Installer failed (%v): %s", waitErr, last)
		}
		return "", "", "", fmt.Errorf("Installer failed: %w", waitErr)
	}

	// Adopt the newly installed runtime (also handles previously opted-out local providers).
	saved, err := a.UseLocalProvider(ctx, pluginID, spec.contributionID)
	if err != nil {
		return "", "", "", fmt.Errorf("Installed, but Lever could not detect the CLI in PATH: %w", err)
	}
	if !saved.Enabled {
		saved.Enabled = true
		if updated, saveErr := a.SaveProvider(ctx, ProviderInput{Provider: saved}); saveErr == nil {
			saved = updated
		}
	}
	_ = a.InitStarterAgent()
	a.emitProvidersEvent(ctx)

	stateCtx := provider.WithStateDir(ctx, a.Store.Dir)
	info := provider.Probe(stateCtx, saved)
	version = info.Version
	if info.Installed && info.Error == "" {
		_, _ = fmt.Fprintf(logTail, "Detected %s (%s). Checking existing sign-in…\n", saved.Name, info.Path)
		loginStatus = provider.LoginStatus(stateCtx, saved, info.Path)
		if loginStatus == "signedIn" {
			_, _ = fmt.Fprintln(logTail, "Existing credentials detected — ready to use without signing in again.")
		}
	}
	return version, saved.ID, loginStatus, nil
}

func (a *App) emitProvidersEvent(ctx context.Context) {
	_ = a.Store.Write(ctx, func(tx *sql.Tx) error {
		return store.Event(tx, model.Event{Type: "providers"})
	})
}

func clipInstallError(raw string) string {
	s := strings.TrimSpace(raw)
	runes := []rune(s)
	if len(runes) > 360 {
		return string(runes[:360]) + "…"
	}
	return s
}
