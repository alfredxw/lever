package app

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"lever/internal/device"
)

// A cleared CLI token intentionally suppresses fallback to a saved MCP token.
// Never copy the MCP credential or change it when editing the CLI setting.
func (a *App) browserToken() (string, error) {
	data, err := os.ReadFile(filepath.Join(a.Store.Dir, "playwright-extension.token"))
	if !errors.Is(err, os.ErrNotExist) {
		return string(data), err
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
	return writePrivateSecret(filepath.Join(a.Store.Dir, "playwright-extension.token"), []byte(token))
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
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	stop := context.AfterFunc(owner.ctx, cancel)
	defer stop()
	if _, err := device.OutputCommand(ctx, cmd); err != nil {
		return "", conflict("Playwright automatic connection failed. Check the Chrome extension and its token in Browser settings.")
	}
	return dir, nil
}
