package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"lever/internal/model"
	"lever/internal/store"
	"lever/internal/terminal"
)

const terminalSettingsKey = "terminal_settings"

func terminalSettings(ctx context.Context, q store.Queryer) (model.TerminalSettings, error) {
	var raw string
	err := q.QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", terminalSettingsKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return model.TerminalSettings{}, nil
	}
	if err != nil {
		return model.TerminalSettings{}, err
	}
	var parsed model.TerminalSettings
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return model.TerminalSettings{}, nil
	}
	return model.TerminalSettings{Shell: strings.TrimSpace(parsed.Shell)}, nil
}

func enrichTerminalSettings(cfg model.TerminalSettings) model.TerminalSettings {
	cfg.Available = terminal.AvailableShells()
	cfg.Resolved = terminal.DefaultShellLabel()
	return cfg
}

func (a *App) TerminalSettings(ctx context.Context) (model.TerminalSettings, error) {
	cfg, err := terminalSettings(ctx, a.Store.ReadDB())
	if err != nil {
		return cfg, err
	}
	return enrichTerminalSettings(cfg), nil
}

func (a *App) SaveTerminalSettings(ctx context.Context, input model.TerminalSettings) (model.TerminalSettings, error) {
	shell, err := terminal.ValidateShell(input.Shell)
	if err != nil {
		return model.TerminalSettings{}, invalid(err.Error())
	}
	stored := model.TerminalSettings{Shell: shell}
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO settings(key,value) VALUES(?,?)
ON CONFLICT(key) DO UPDATE SET value=excluded.value`, terminalSettingsKey, store.JSON(stored)); err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "terminal-settings"})
	})
	if err != nil {
		return model.TerminalSettings{}, err
	}
	a.Terminals.SetDefaultShell(stored.Shell)
	return enrichTerminalSettings(stored), nil
}
