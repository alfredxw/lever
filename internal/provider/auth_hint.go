package provider

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"lever/internal/model"
)

// HasLocalAuthHint performs a fast, read-only local check for existing CLI
// credentials or configured API keys without starting subprocesses or querying
// interactive OS keychains. A false result is inconclusive (e.g. macOS Keychain
// OAuth tokens require LoginStatus).
func HasLocalAuthHint(ctx context.Context, config model.Provider) bool {
	envPresent := func(keys ...string) bool {
		for _, key := range keys {
			if strings.TrimSpace(config.Env[key]) != "" {
				return true
			}
			if !config.ManagedProfile && strings.TrimSpace(os.Getenv(key)) != "" {
				return true
			}
		}
		return false
	}

	switch config.PluginID {
	case "lever.codex":
		if envPresent("OPENAI_API_KEY", "CODEX_API_KEY", "CODEX_ACCESS_TOKEN") {
			return true
		}
		if dir := ConfigurationDirectory(config); dir != "" {
			return hasCodexAuthFile(filepath.Join(dir, "auth.json"))
		}
	case "lever.claude":
		if envPresent(
			"ANTHROPIC_API_KEY",
			"ANTHROPIC_AUTH_TOKEN",
			"CLAUDE_CODE_OAUTH_TOKEN",
			"CLAUDE_CODE_USE_BEDROCK",
			"CLAUDE_CODE_USE_VERTEX",
			"CLAUDE_CODE_USE_FOUNDRY",
		) {
			return true
		}
		if dir := ConfigurationDirectory(config); dir != "" {
			if hasNonEmptyJSONObject(filepath.Join(dir, ".credentials.json")) {
				return true
			}
			if hasClaudeSettingsAuth(filepath.Join(dir, "settings.json")) {
				return true
			}
		}
	case "lever.pi":
		if envPresent(
			"ANTHROPIC_API_KEY",
			"OPENAI_API_KEY",
			"GEMINI_API_KEY",
			"OPENROUTER_API_KEY",
			"GROQ_API_KEY",
			"XAI_API_KEY",
			"MISTRAL_API_KEY",
			"DEEPSEEK_API_KEY",
		) {
			return true
		}
		if dir := ConfigurationDirectory(config); dir != "" {
			return hasNonEmptyJSONObject(filepath.Join(dir, "auth.json"))
		}
	case "lever.dsh":
		if envPresent("DEEPSEEK_API_KEY") {
			return true
		}
		if dir := dshHomeDir(config); dir != "" {
			return hasNonEmptyRegularFile(filepath.Join(dir, ".credentials.yaml"))
		}
	case "lever.antigravity":
		if config.AuthMethod == "gemini-api-key" || config.AuthMethod == "agent-platform" {
			if file, err := antigravityKeyPath(ctx, config.ID); err == nil {
				if hasNonEmptyRegularFile(file) {
					return true
				}
			}
		}
		if IsAntigravityCLI(config, config.Command) {
			if envPresent("GEMINI_API_KEY", "GOOGLE_API_KEY") {
				return true
			}
			if home, err := os.UserHomeDir(); err == nil && home != "" {
				if hasNonEmptyJSONObject(filepath.Join(home, ".gemini", "oauth_creds.json")) ||
					hasNonEmptyJSONObject(filepath.Join(home, ".gemini", "antigravity-cli", "oauth_creds.json")) {
					return true
				}
			}
		}
	}
	return false
}

func dshHomeDir(config model.Provider) string {
	if raw := strings.TrimSpace(config.Env["DSH_HOME"]); raw != "" {
		return expandUserHome(raw)
	}
	if !config.ManagedProfile {
		if raw := strings.TrimSpace(os.Getenv("DSH_HOME")); raw != "" {
			return expandUserHome(raw)
		}
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".dsh")
}

func hasNonEmptyRegularFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > 1<<20 {
		return false
	}
	data, err := os.ReadFile(path)
	return err == nil && strings.TrimSpace(string(data)) != ""
}

func hasNonEmptyJSONObject(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > 1<<20 {
		return false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var raw map[string]any
	return json.Unmarshal(data, &raw) == nil && len(raw) > 0
}

func hasCodexAuthFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > 1<<20 {
		return false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var raw map[string]any
	if json.Unmarshal(data, &raw) != nil || len(raw) == 0 {
		return false
	}
	if s, ok := raw["OPENAI_API_KEY"].(string); ok && strings.TrimSpace(s) != "" {
		return true
	}
	if s, ok := raw["access_token"].(string); ok && strings.TrimSpace(s) != "" {
		return true
	}
	if tokens, ok := raw["tokens"].(map[string]any); ok && len(tokens) > 0 {
		return true
	}
	return false
}

func hasClaudeSettingsAuth(path string) bool {
	var settings struct {
		Env map[string]string `json:"env"`
	}
	if readSharedJSON(path, &settings) != nil || len(settings.Env) == 0 {
		return false
	}
	for _, key := range []string{
		"ANTHROPIC_API_KEY",
		"ANTHROPIC_AUTH_TOKEN",
		"CLAUDE_CODE_OAUTH_TOKEN",
		"CLAUDE_CODE_USE_BEDROCK",
		"CLAUDE_CODE_USE_VERTEX",
		"CLAUDE_CODE_USE_FOUNDRY",
	} {
		if strings.TrimSpace(settings.Env[key]) != "" {
			return true
		}
	}
	return false
}
