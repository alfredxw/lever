package plugin

import "strings"

// SanitizeEnv strips Lever control-plane and execution-capability variables
// before launching an external plugin subprocess while keeping ordinary user
// toolchains and environment intact.
func SanitizeEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(key) {
		case "LEVER_EXECUTION_TOKEN",
			"LEVER_AGENT_URL",
			"LEVER_MCP_TOKEN",
			"LEVER_MCP_URL",
			"LEVER_MCP_BRIDGE_URL",
			"LEVER_MCP_BRIDGE_HEADERS",
			"LEVER_DATA_DIR",
			"LEVER_PUSH_CONFIG":
			continue
		}
		out = append(out, entry)
	}
	return out
}
