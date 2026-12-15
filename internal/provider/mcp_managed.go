package provider

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	acp "github.com/coder/acp-go-sdk"
)

func isReservedMCPServerID(id string) bool {
	return strings.EqualFold(strings.TrimSpace(id), "lever")
}

func mcpConfigTempDir(stateDir, dataDir string) string {
	base := strings.TrimSpace(stateDir)
	if base == "" {
		base = strings.TrimSpace(dataDir)
	}
	if base != "" {
		return filepath.Join(base, "tmp", "mcp-configs")
	}
	return filepath.Join(os.TempDir(), "lever-mcp-configs")
}

func validateBridgeHTTPURL(rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return errors.New("HTTP MCP server requires an http:// or https:// URL without embedded credentials")
	}
	return nil
}

func normalizeManagedMCPServers(servers []ManagedMCPServer) []ManagedMCPServer {
	if len(servers) == 0 {
		return nil
	}
	normalized := make([]ManagedMCPServer, 0, len(servers))
	for _, s := range servers {
		if s.ID == "" || isReservedMCPServerID(s.ID) {
			continue
		}
		if s.Gateway {
			// Keep pool-matching spec invariant across bearer/OAuth token refreshes;
			// Revision tracks tool-surface changes without embedding secrets.
			normalized = append(normalized, ManagedMCPServer{
				ID:        s.ID,
				Transport: "http",
				URL:       s.URL,
				Gateway:   true,
				Revision:  s.Revision,
			})
			continue
		}
		normalized = append(normalized, ManagedMCPServer{
			ID:        s.ID,
			Transport: s.Transport,
			Command:   s.Command,
			Args:      normStrings(s.Args),
			Env:       normStringMap(s.Env),
			URL:       s.URL,
			Headers:   normStringMap(s.Headers),
		})
	}
	if len(normalized) == 0 {
		return nil
	}
	slices.SortFunc(normalized, func(a, b ManagedMCPServer) int {
		return strings.Compare(a.ID, b.ID)
	})
	return normalized
}

func mcpServersFingerprint(servers []ManagedMCPServer) string {
	normalized := normalizeManagedMCPServers(servers)
	if len(normalized) == 0 {
		return ""
	}
	raw, _ := json.Marshal(normalized)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func claudeMCPServersConfig(leverEntry object, servers []ManagedMCPServer) object {
	out := object{}
	for _, s := range servers {
		if s.ID == "" || isReservedMCPServerID(s.ID) {
			continue
		}
		switch s.Transport {
		case "stdio":
			entry := object{
				"type":    "stdio",
				"command": s.Command,
				"args":    nonNilStrings(s.Args),
			}
			if len(s.Env) > 0 {
				entry["env"] = stringMapObject(s.Env)
			}
			out[s.ID] = entry
		case "http":
			entry := object{
				"type": "http",
				"url":  s.URL,
			}
			if len(s.Headers) > 0 {
				entry["headers"] = stringMapObject(s.Headers)
			}
			out[s.ID] = entry
		}
	}
	if leverEntry != nil {
		out["lever"] = leverEntry
	}
	return out
}

func applyCodexMCPServers(config object, servers []ManagedMCPServer) {
	for _, s := range servers {
		if s.ID == "" || isReservedMCPServerID(s.ID) {
			continue
		}
		key := "mcp_servers." + s.ID
		switch s.Transport {
		case "stdio":
			entry := object{
				"command": s.Command,
				"args":    nonNilStrings(s.Args),
			}
			if len(s.Env) > 0 {
				entry["env"] = stringMapObject(s.Env)
			}
			config[key] = entry
		case "http":
			entry := object{
				"url": s.URL,
			}
			if len(s.Headers) > 0 {
				entry["http_headers"] = stringMapObject(s.Headers)
			}
			config[key] = entry
		}
	}
}

func extractBearerToken(headers map[string]string, fallback string) string {
	for k, v := range headers {
		if strings.EqualFold(k, "Authorization") {
			if rest, ok := strings.CutPrefix(strings.TrimSpace(v), "Bearer "); ok && rest != "" {
				return rest
			}
		}
	}
	return fallback
}

func acpManagedMCPServers(servers []ManagedMCPServer, httpNative bool, sessionToken string) ([]acp.McpServer, error) {
	if len(servers) == 0 {
		return nil, nil
	}
	out := make([]acp.McpServer, 0, len(servers))
	for _, s := range servers {
		if s.ID == "" || isReservedMCPServerID(s.ID) {
			continue
		}
		switch s.Transport {
		case "stdio":
			env := make([]acp.EnvVariable, 0, len(s.Env))
			for _, k := range slices.Sorted(maps.Keys(s.Env)) {
				env = append(env, acp.EnvVariable{Name: k, Value: s.Env[k]})
			}
			out = append(out, acp.McpServer{Stdio: &acp.McpServerStdio{
				Name:    s.ID,
				Command: s.Command,
				Args:    nonNilStrings(s.Args),
				Env:     env,
			}})
		case "http":
			if s.Gateway {
				if err := validateLoopbackMCPURL(s.URL); err != nil {
					return nil, err
				}
			} else if err := validateBridgeHTTPURL(s.URL); err != nil {
				return nil, err
			}
			if httpNative {
				headers := make([]acp.HttpHeader, 0, len(s.Headers))
				for _, k := range slices.Sorted(maps.Keys(s.Headers)) {
					headers = append(headers, acp.HttpHeader{Name: k, Value: s.Headers[k]})
				}
				if len(headers) == 0 && s.Gateway && sessionToken != "" {
					headers = append(headers, acp.HttpHeader{Name: "Authorization", Value: "Bearer " + sessionToken})
				}
				out = append(out, acp.McpServer{Http: &acp.McpServerHttpInline{
					Name:    s.ID,
					Url:     s.URL,
					Headers: headers,
				}})
			} else {
				token := extractBearerToken(s.Headers, sessionToken)
				stdio, err := mcpStdioServer(s.ID, s.URL, token)
				if err != nil {
					return nil, err
				}
				out = append(out, stdio)
			}
		}
	}
	return out, nil
}

func nonNilStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	return slices.Clone(in)
}

func stringMapObject(in map[string]string) object {
	out := make(object, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
