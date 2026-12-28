package app

import (
	"context"
	_ "embed"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"lever/internal/device"
	"lever/internal/secretstore"
	"lever/internal/store"
)

const browserExtensionSecretKey = "browser:playwright-extension"

// A cleared CLI token intentionally suppresses fallback to a saved MCP token.
// Never copy the MCP credential or change it when editing the CLI setting.
func (a *App) browserToken() (string, error) {
	if a.Store.Secrets != nil {
		raw, ok, err := a.Store.Secrets.Get(store.HostSecretNamespace, browserExtensionSecretKey)
		if err != nil {
			return "", err
		}
		if ok {
			tok := string(raw)
			clear(raw)
			return tok, nil
		}
	}
	secrets, err := a.readMCPSecrets("playwright")
	return normalizePlaywrightExtensionToken(secrets.Env[playwrightExtensionTokenEnv]), err
}

func (a *App) hasBrowserToken() bool {
	if a == nil || a.Store == nil {
		return false
	}
	token, err := a.browserToken()
	return err == nil && token != ""
}

func (a *App) SetBrowserToken(raw string) error {
	token := normalizePlaywrightExtensionToken(raw)
	if raw != "" && (token == "" || len(token) > 16384 || strings.ContainsAny(token, "\x00\r\n\t ")) {
		return invalid("Invalid Playwright extension token")
	}
	return a.Store.Secrets.Set(store.HostSecretNamespace, browserExtensionSecretKey, []byte(token))
}

// Only the fixed attach command receives the secret. Do not inherit project npm
// configuration, accept caller-supplied arguments, or forward subprocess output.
func (a *App) AttachBrowserCLI(ctx context.Context, auth string) (string, error) {
	owner := a.activeExecutionByToken(auth)
	if owner == nil {
		return "", &Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"}
	}
	owner.mu.Lock()
	session, profile := owner.session, owner.profile
	blocked := owner.finished || owner.ctx.Err() != nil || a.isReadOnlyExecutionLocked(ctx, owner)
	owner.mu.Unlock()
	if blocked {
		return "", conflict("Browser connection unavailable for this run")
	}
	c, err := a.browserCLI(ctx)
	if err != nil {
		return "", err
	}
	if !browserAssigned(c, session, profile) || c.Mode != "extension" {
		return "", conflict("Playwright extension is not enabled for this agent")
	}
	token, err := a.browserToken()
	if err != nil || token == "" {
		return "", conflict("Configure automatic connection in Browser settings")
	}
	argv, err := browserCommand(c.Mode)
	if err != nil {
		return "", err
	}
	exe, err := device.Executable(argv[0])
	if err != nil {
		return "", err
	}
	dir := filepath.Join(a.Store.Dir, "sessions", session.ID, "browser")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	args := append(argv[1:], "-s="+browserSessionName(session.ID), "attach", "--extension=chrome")
	cmd := device.Command(exe, args...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Env, playwrightExtensionTokenEnv+"="+token)
	cmd.Env = append(cmd.Env, a.browserStartupTabEnv(owner.ctx, dir)...)
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	stop := context.AfterFunc(owner.ctx, cancel)
	defer stop()
	if _, err := device.OutputCommandPreserveDescendants(ctx, cmd); err != nil {
		return "", conflict("Playwright automatic connection failed. Check the Chrome extension and its token in Browser settings.")
	}
	return dir, nil
}

//go:embed browser_startup_tab.cjs
var browserStartupTabHook []byte

// The Playwright daemon outlives both the attach request and the turn. Signal
// the original Page at turn end instead of enumerating tabs: even tab-list can
// create a new blank tab when the user has already closed the last one.
func (a *App) browserStartupTabEnv(turn context.Context, dir string) []string {
	// Leave custom initialization and resumed tab groups in the user's hands.
	if os.Getenv("PLAYWRIGHT_MCP_INIT_PAGE") != "" || os.Getenv("PLAYWRIGHT_MCP_RESUME_SESSION") != "" || os.Getenv("PLAYWRIGHT_MCP_CONFIG") != "" {
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	for _, base := range []string{home, dir} {
		if _, err := os.Stat(filepath.Join(base, ".playwright", "cli.config.json")); !errors.Is(err, os.ErrNotExist) {
			return nil
		}
	}
	hook := filepath.Join(a.Store.Dir, "tools", "browser-startup-tab.cjs")
	if err := secretstore.WritePrivateFileAtomic(hook, browserStartupTabHook); err != nil {
		return nil
	}
	marker, err := os.CreateTemp(dir, ".attach-*")
	if err != nil {
		return nil
	}
	_ = marker.Close()
	context.AfterFunc(turn, func() { _ = os.Remove(marker.Name()) })
	return []string{"PLAYWRIGHT_MCP_INIT_PAGE=" + hook, "LEVER_BROWSER_TURN=" + marker.Name()}
}
