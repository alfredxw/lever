package provider

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"lever/internal/model"
)

var antigravitySettingsMu sync.Mutex

func isAntigravityPresetKey(key string) bool {
	switch key {
	case "toolPermission", "enableTerminalSandbox", "allowNonWorkspaceAccess":
		return true
	default:
		return false
	}
}

func snapshotAntigravityUserKeys(settings object) map[string][]byte {
	snap := make(map[string][]byte, len(settings))
	for key, val := range settings {
		if isAntigravityPresetKey(key) {
			continue
		}
		if raw, err := json.Marshal(val); err == nil {
			snap[key] = raw
		}
	}
	return snap
}

// syncAntigravityUserSettings merges non-preset keys modified inside the
// per-turn settings copy (for example execute_url domain allowlists saved via
// "Always allow" during /browser) back into the user's real settings.json.
// When nothing outside the preset keys changed, the user file is left untouched.
func syncAntigravityUserSettings(userPath, tempPath string, baseline map[string][]byte) {
	data, err := os.ReadFile(tempPath)
	if err != nil {
		return
	}
	var current object
	if err := json.Unmarshal(data, &current); err != nil || current == nil {
		return
	}
	next := snapshotAntigravityUserKeys(current)
	changed := map[string]any{}
	deleted := []string{}
	for key, raw := range next {
		if prev, ok := baseline[key]; !ok || !bytes.Equal(prev, raw) {
			changed[key] = current[key]
		}
	}
	for key := range baseline {
		if _, ok := next[key]; !ok {
			deleted = append(deleted, key)
		}
	}
	if len(changed) == 0 && len(deleted) == 0 {
		return
	}
	antigravitySettingsMu.Lock()
	defer antigravitySettingsMu.Unlock()
	merged := object{}
	if existing, err := os.ReadFile(userPath); err == nil {
		if err := json.Unmarshal(existing, &merged); err != nil || merged == nil {
			return
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return
	}
	for key, val := range changed {
		merged[key] = val
	}
	for _, key := range deleted {
		delete(merged, key)
	}
	if err := writeProfileFile(userPath, []byte(pretty(merged))); err != nil {
		return
	}
	clear(baseline)
	for key, raw := range next {
		baseline[key] = raw
	}
}

type antigravityPreset struct {
	id, mode, nativeMode, toolPermission string
	sandbox                              bool
}

const antigravityTurbo = "turbo"

var antigravityPresets = []antigravityPreset{
	{id: "request-review", mode: "request_review", nativeMode: "default", toolPermission: "request-review"},
	{id: "default", mode: "ask", nativeMode: "default", toolPermission: "proceed-in-sandbox", sandbox: true},
	{id: "auto", mode: "auto", nativeMode: "auto", toolPermission: "request-review", sandbox: true},
	{id: antigravityTurbo, mode: "full_access", nativeMode: "default", toolPermission: "always-proceed"},
}

func antigravityCLIPreset(id string) *antigravityPreset {
	for i := range antigravityPresets {
		if antigravityPresets[i].id == id {
			return &antigravityPresets[i]
		}
	}
	return nil
}

func antigravityPermissions(config model.Provider, catalog model.Catalog) model.Catalog {
	native := slices.Concat(catalog.Permissions, catalog.LegacyPermissions)
	catalog.Permissions, catalog.LegacyPermissions = []model.PermissionInfo{}, nil
	cli := IsAntigravityCLI(config, catalog.Path)
	hasMode := func(id string) bool {
		return slices.ContainsFunc(native, func(option model.PermissionInfo) bool { return option.ID == id })
	}
	showPresets := cli && hasMode("default")
	if showPresets {
		for _, preset := range antigravityPresets {
			if hasMode(preset.nativeMode) {
				catalog.Permissions = append(catalog.Permissions, model.PermissionInfo{ID: preset.id, Mode: preset.mode, NextTurnOnly: true})
			}
		}
		if !hasMode(catalog.DefaultPermission) || antigravityCLIPreset(catalog.DefaultPermission) == nil {
			catalog.DefaultPermission = "default"
		}
	}
	for _, option := range native {
		switch option.ID {
		case "accept-edits", "auto_edit":
			option.Mode = "accept_edits"
		case "plan":
			option.Mode = "plan"
		case "yolo":
			option.Mode = "full_access"
		default:
			if preset := antigravityCLIPreset(option.ID); preset != nil {
				if showPresets {
					continue
				}
				option.Mode = preset.mode
			}
		}
		if showPresets || option.ID == "accept-edits" || option.ID == "auto_edit" || option.ID == "plan" {
			catalog.LegacyPermissions = append(catalog.LegacyPermissions, option)
		} else {
			catalog.Permissions = append(catalog.Permissions, option)
		}
	}
	return catalog
}

func antigravityCLIHome(cwd string) (string, error) {
	if dir := os.Getenv("GEMINI_HOME"); dir != "" {
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(cwd, dir)
		}
		return dir, nil
	}
	home, err := os.UserHomeDir()
	return filepath.Join(home, ".gemini"), err
}

// agy's ACP command reads settings from its CLI subdirectory. A per-turn copy
// changes the preset without changing the account, conversation store, or user
// preset keys, while syncing back any newly saved rules (such as browser domain
// allowlists) to the user's settings.json.
func antigravityPresetArgs(cwd string, preset *antigravityPreset) ([]string, func(), func(), error) {
	geminiDir, err := antigravityCLIHome(cwd)
	if err != nil {
		return nil, nil, nil, err
	}
	cliDir := filepath.Join(geminiDir, "antigravity-cli")
	userPath := filepath.Join(cliDir, "settings.json")
	settings := object{}
	data, err := os.ReadFile(userPath)
	if err == nil {
		if err := json.Unmarshal(data, &settings); err != nil || settings == nil {
			return nil, nil, nil, errors.New("Antigravity CLI settings.json must contain a valid JSON object")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil, err
	}
	baseline := snapshotAntigravityUserKeys(settings)
	settings["toolPermission"] = preset.toolPermission
	settings["enableTerminalSandbox"] = preset.sandbox
	settings["allowNonWorkspaceAccess"] = preset.id == antigravityTurbo
	if err := os.MkdirAll(cliDir, 0700); err != nil {
		return nil, nil, nil, err
	}
	dir, err := os.MkdirTemp(cliDir, ".lever-permissions-")
	if err != nil {
		return nil, nil, nil, err
	}
	tempPath := filepath.Join(dir, "settings.json")
	var syncMu sync.Mutex
	syncFn := func() {
		syncMu.Lock()
		defer syncMu.Unlock()
		syncAntigravityUserSettings(userPath, tempPath, baseline)
	}
	cleanup := func() {
		syncFn()
		_ = os.RemoveAll(dir)
	}
	if err := os.WriteFile(tempPath, []byte(pretty(settings)), 0600); err != nil {
		_ = os.RemoveAll(dir)
		return nil, nil, nil, err
	}
	args := []string{"--gemini-dir", geminiDir, "--cli_dir_name", filepath.Base(dir)}
	if preset.id == antigravityTurbo {
		args = append(args, "--dangerously-skip-permissions", "--sandbox=false")
	}
	return args, syncFn, cleanup, nil
}
