package app

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"lever/internal/device"
	"lever/internal/model"
	"lever/internal/provider"
	"lever/internal/store"
)

const browserCLIKey = "browser_cli"

func (a *App) browserCLI(ctx context.Context) (*model.BrowserCLI, error) {
	if a == nil || a.Store == nil {
		return nil, nil
	}
	c, err := store.Get[model.BrowserCLI](ctx, a.Store.ReadDB(), "SELECT value FROM settings WHERE key=?", browserCLIKey)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

var browserMCPIDs = []string{"chrome-devtools", "playwright", "agent-browser"}

// The MCP editor can also enable a saved browser outside Browser settings.
func pauseBrowserCLI(tx *sql.Tx, srv model.MCPServer) error {
	if !srv.Enabled || !slices.Contains(browserMCPIDs, srv.ID) {
		return nil
	}
	_, err := tx.Exec("UPDATE settings SET value=json_set(value,'$.enabled',json('false'),'$.lastMcp',?) WHERE key=?", srv.ID, browserCLIKey)
	return err
}

func browserCommand(mode string) ([]string, error) {
	var name, pkg string
	switch mode {
	case "extension", "standalone":
		name, pkg = "playwright-cli", "@playwright/cli@0.1.26"
	case "agent-browser":
		name, pkg = "agent-browser", "agent-browser@0.45.1"
	case "ego-lite":
		return []string{"ego-browser"}, nil
	default:
		return nil, invalid("unknown browser CLI mode")
	}
	if _, err := device.Executable(name); err == nil {
		return []string{name}, nil
	}
	return []string{"npx", "-y", pkg}, nil
}

func checkBrowserCLI(ctx context.Context, mode string) error {
	cmd, err := browserCommand(mode)
	if err != nil {
		return err
	}
	args := []string{"--version"}
	if mode == "extension" {
		args = []string{"--help", "attach"}
	}
	if mode == "ego-lite" {
		args = []string{"skill"}
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	out, err := device.Output(ctx, cmd[0], append(cmd[1:], args...)...)
	if err != nil {
		return invalid(fmt.Sprintf("%s: %v", cmd[0], err))
	}
	if mode == "extension" && !strings.Contains(string(out), "--extension") {
		return invalid("playwright-cli attach --extension unavailable")
	}
	return nil
}

// Verify before changing the active mode. Keep saved MCP arguments, secrets and assignments.
func (a *App) SetBrowserCLI(ctx context.Context, c model.BrowserCLI) (model.BrowserCLI, error) {
	if c.AgentScope != model.AgentScopeAll && c.AgentScope != model.AgentScopeSelected {
		return c, invalid("invalid browser agent scope")
	}
	c.LastMCP = ""
	if _, err := browserCommand(c.Mode); err != nil {
		return c, err
	}
	old, err := a.browserCLI(ctx)
	if err != nil {
		return c, err
	}
	if c.Enabled && (old == nil || !old.Enabled || old.Mode != c.Mode) {
		if err := checkBrowserCLI(ctx, c.Mode); err != nil {
			return c, err
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	var paused []model.MCPServer
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		if c.Enabled {
			for _, id := range browserMCPIDs {
				srv, err := store.Get[model.MCPServer](ctx, tx, "SELECT data FROM mcp_servers WHERE id=?", id)
				if errors.Is(err, sql.ErrNoRows) {
					continue
				}
				if err != nil {
					return err
				}
				if !srv.Enabled {
					continue
				}
				srv.Enabled = false
				srv.UpdatedAt = now()
				if _, err = tx.ExecContext(ctx, "UPDATE mcp_servers SET data=? WHERE id=?", store.JSON(srv), id); err != nil {
					return err
				}
				paused = append(paused, srv)
			}
		}
		if _, err := tx.ExecContext(ctx, "INSERT OR REPLACE INTO settings(key,value) VALUES(?,?)", browserCLIKey, store.JSON(c)); err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "mcp-servers"})
	})
	if err == nil {
		for _, srv := range paused {
			a.mcpGateway.InvalidateServer(srv.ID)
			scope := effectiveMCPServerAgentScope(srv)
			a.evictAgentsForMCPServer(ctx, srv.ID, scope, scope, true, false, nil)
		}
	}
	return c, err
}

func browserSessionName(sessionID string) string {
	return fmt.Sprintf("lever-%x", sha256.Sum256([]byte(sessionID)))[:18]
}

func browserGuide(mode, sessionID string, command []string, automatic bool) string {
	session := browserSessionName(sessionID)
	cmd := strings.Join(command, " ")
	switch mode {
	case "ego-lite":
		return fmt.Sprintf("If the task requires a browser, run `ego-browser skill` and follow the installed guide. Use dedicated taskSpace(%q) for this conversation.", session)
	case "agent-browser":
		return fmt.Sprintf("If the task requires a browser, use `%s --session %s open <url>`, then snapshot -i and interact by ref. Keep --session %s on every call. If the browser binary is missing use `%s install`.", cmd, session, session, cmd)
	}

	cli := cmd + " -s=" + session
	var connect string
	if mode == "extension" && automatic {
		connect = "If disconnected, run `lever browser attach` and work from the returned directory. Never request or print credentials. If connection fails, report the error instead of opening a manual connection."
	} else {
		start := "open --headed --persistent"
		if mode == "extension" {
			start = "attach --extension=chrome"
		}
		connect = fmt.Sprintf("If disconnected, run `%s %s`. If approval is required, wait for the user.", cli, start)
	}
	return "If the task requires a browser, reuse this conversation's Playwright session. " + connect +
		" Keep the same directory and -s flag for every command. Do not switch browsers or close other sessions.\n" +
		"- Reuse the empty startup tab (about:blank) for the first destination with `" + cli + " goto <url>`. Verify the destination with `" + cli + " snapshot`. If navigation fails, check the error before opening more tabs.\n" +
		"- Use `tab-new <url>` only for parallel work or to preserve an existing page. Open the real destination directly. Never navigate to about:blank or its fragments as a placeholder or test. Do not test browser edge cases in a user's live profile.\n" +
		"- At task end, close only unused blank tabs you created and can still identify. Preserve user tabs and pages with content. Avoid `tab-list` or `snapshot` after closing the last tab because they can open another blank tab."
}

func browserAssigned(c *model.BrowserCLI, session model.Session, profile model.Profile) bool {
	return c != nil && c.Enabled && !model.SkillDisabled(profile.DisabledSkills, "lever-browser") &&
		(c.AgentScope == model.AgentScopeAll || slices.Contains(c.AgentIDs, session.AgentID))
}

// Advertise the browser as a skill, with inline instructions only for runtimes
// that cannot discover skills. Browser availability is not a turn task.
func (a *App) browserSkill(ctx context.Context, session model.Session, profile model.Profile, config model.Provider) (string, string, error) {
	c, err := a.browserCLI(ctx)
	if err != nil || !browserAssigned(c, session, profile) {
		return "", "", err
	}
	cmd, err := browserCommand(c.Mode)
	if err != nil {
		return "", "", err
	}
	guide := browserGuide(c.Mode, session.ID, cmd, c.Mode == "extension" && a.hasBrowserToken())
	if !provider.ConfiguredCapabilities(config).Skills {
		return "", guide, nil
	}
	dir := filepath.Join(a.Store.Dir, "sessions", session.ID, "browser-source", "lever-browser")
	path, err := writeBuiltinSkill(dir, []byte("---\nname: lever-browser\ndescription: When a task requires web navigation, page interaction, form entry or page screenshots, use the browser selected for this Lever session.\n---\n\n"+guide+"\n"))
	return path, "", err
}
