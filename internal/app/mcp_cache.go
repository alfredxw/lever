package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"lever/internal/model"
	"lever/internal/secretstore"
)

// mcpCachedSchema stores the discovered MCP tool definitions on the Lever Host
// so tools/list and /mcp/hub searches respond without eagerly spawning upstream
// processes on turn 1. Never stores credentials, headers, or env values.
type mcpCachedSchema struct {
	Revision     string      `json:"revision"`
	CachedAt     string      `json:"cachedAt"`
	Instructions string      `json:"instructions,omitempty"`
	Tools        []*mcp.Tool `json:"tools"`
}

func (a *App) mcpCacheDir() string {
	return filepath.Join(a.Store.Dir, "mcp-cache")
}

func mcpCacheScopeCWD(srv model.MCPServer, cwd string) string {
	if srv.Transport == "stdio" && srv.Isolation == model.MCPIsolationWorkspace {
		return strings.TrimSpace(cwd)
	}
	return ""
}

func (a *App) mcpCachePath(srv model.MCPServer, cwd string) string {
	scopeCWD := mcpCacheScopeCWD(srv, cwd)
	if scopeCWD == "" {
		return filepath.Join(a.mcpCacheDir(), srv.ID+".json")
	}
	sum := sha256.Sum256([]byte(scopeCWD))
	return filepath.Join(a.mcpCacheDir(), srv.ID+"."+hex.EncodeToString(sum[:4])+".json")
}

// mcpSchemaCacheRevision tracks only fields that can change an upstream server's
// tool catalog, so toggling enabled/scope/disabledTools/toolLoading keeps the
// cached tool definitions warm.
func mcpSchemaCacheRevision(srv model.MCPServer) string {
	h := sha256.New()
	raw, _ := json.Marshal(struct {
		ID        string   `json:"id"`
		Transport string   `json:"transport"`
		Command   string   `json:"command,omitempty"`
		Args      []string `json:"args,omitempty"`
		URL       string   `json:"url,omitempty"`
		Isolation string   `json:"isolation,omitempty"`
	}{
		ID:        srv.ID,
		Transport: srv.Transport,
		Command:   srv.Command,
		Args:      srv.Args,
		URL:       srv.URL,
		Isolation: srv.Isolation,
	})
	h.Write(raw)
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func (a *App) readMCPToolCache(srv model.MCPServer, cwd string) (*mcpCachedSchema, bool) {
	if a == nil || a.Store == nil || !mcpServerIDRe.MatchString(srv.ID) {
		return nil, false
	}
	raw, err := os.ReadFile(a.mcpCachePath(srv, cwd))
	if err != nil {
		return nil, false
	}
	var cached mcpCachedSchema
	if err := json.Unmarshal(raw, &cached); err != nil {
		return nil, false
	}
	if cached.Revision != mcpSchemaCacheRevision(srv) {
		return nil, false
	}
	if cached.Tools == nil {
		cached.Tools = []*mcp.Tool{}
	}
	return &cached, true
}

func (a *App) writeMCPToolCache(srv model.MCPServer, cwd, instructions string, tools []*mcp.Tool) error {
	if a == nil || a.Store == nil || !mcpServerIDRe.MatchString(srv.ID) {
		return nil
	}
	copied := make([]*mcp.Tool, 0, len(tools))
	for _, tool := range tools {
		if tool == nil || tool.Name == "" {
			continue
		}
		cp := *tool
		copied = append(copied, &cp)
	}
	sortMCPTools(copied)
	payload := mcpCachedSchema{
		Revision:     mcpSchemaCacheRevision(srv),
		CachedAt:     now(),
		Instructions: instructions,
		Tools:        copied,
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return secretstore.WritePrivateFileAtomic(a.mcpCachePath(srv, cwd), data)
}

func (a *App) removeMCPToolCache(serverID string) {
	if a == nil || a.Store == nil || !mcpServerIDRe.MatchString(serverID) {
		return
	}
	dir := a.mcpCacheDir()
	_ = os.Remove(filepath.Join(dir, serverID+".json"))
	matches, err := filepath.Glob(filepath.Join(dir, serverID+".*.json"))
	if err == nil {
		for _, match := range matches {
			_ = os.Remove(match)
		}
	}
}

func (a *App) hasMCPToolCache(srv model.MCPServer) bool {
	if a == nil || a.Store == nil || !mcpServerIDRe.MatchString(srv.ID) {
		return false
	}
	if _, ok := a.readMCPToolCache(srv, ""); ok {
		return true
	}
	if srv.Transport == "stdio" && srv.Isolation == model.MCPIsolationWorkspace {
		matches, err := filepath.Glob(filepath.Join(a.mcpCacheDir(), srv.ID+".*.json"))
		if err != nil {
			return false
		}
		expectedRev := mcpSchemaCacheRevision(srv)
		for _, match := range matches {
			raw, readErr := os.ReadFile(match)
			if readErr != nil {
				continue
			}
			var cached mcpCachedSchema
			if json.Unmarshal(raw, &cached) == nil && cached.Revision == expectedRev {
				return true
			}
		}
	}
	return false
}

func mcpToolsEqual(a, b []*mcp.Tool) bool {
	if len(a) != len(b) {
		return false
	}
	rawA, errA := json.Marshal(a)
	rawB, errB := json.Marshal(b)
	if errA != nil || errB != nil {
		return false
	}
	return string(rawA) == string(rawB)
}

func estimateMCPToolsStats(tools []*mcp.Tool, disabledSet map[string]bool) (count, tokens int) {
	for _, tool := range tools {
		if tool == nil || tool.Name == "" || disabledSet[tool.Name] {
			continue
		}
		raw, _ := json.Marshal(tool)
		count++
		tokens += max(1, (len(raw)+3)/4)
	}
	return count, tokens
}

// effectiveMCPServerFootprint estimates the enabled tool count and schema token
// footprint of a server after applying DisabledTools, using cached schemas when
// available and falling back to persisted probe summaries.
func (a *App) effectiveMCPServerFootprint(srv model.MCPServer, cwd string) (toolsCount, tokens int, known bool) {
	disabledSet := make(map[string]bool, len(srv.DisabledTools))
	for _, name := range srv.DisabledTools {
		disabledSet[name] = true
	}
	if cached, ok := a.readMCPToolCache(srv, cwd); ok {
		c, t := estimateMCPToolsStats(cached.Tools, disabledSet)
		return c, t, true
	}
	if srv.Probe == nil || !srv.Probe.OK {
		return 0, 0, false
	}
	if len(disabledSet) == 0 {
		return srv.Probe.ToolCount, srv.Probe.EstimatedTokens, true
	}
	disabledCount := 0
	disabledTokens := 0
	for _, tool := range srv.Probe.Tools {
		if disabledSet[tool.Name] {
			disabledCount++
			disabledTokens += tool.Tokens
		}
	}
	return max(0, srv.Probe.ToolCount-disabledCount), max(0, srv.Probe.EstimatedTokens-disabledTokens), true
}

func summarizeMCPToolsForProbe(rawTools []*mcp.Tool) (summaries []model.MCPToolSummary, totalTokens int) {
	sorted := slices.Clone(rawTools)
	sortMCPTools(sorted)
	for _, tool := range sorted {
		if tool == nil || tool.Name == "" {
			continue
		}
		raw, _ := json.Marshal(tool)
		est := max(1, (len(raw)+3)/4)
		totalTokens += est
		if len(summaries) < maxMCPProbeToolsStored {
			summaries = append(summaries, model.MCPToolSummary{
				Name:        tool.Name,
				Description: clipRunes(strings.TrimSpace(tool.Description), mcpProbeToolDescMaxRune),
				Tokens:      est,
				ReadOnly:    tool.Annotations != nil && tool.Annotations.ReadOnlyHint,
			})
		}
	}
	return summaries, totalTokens
}

func isMCPToolUnknownError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unknown tool") ||
		strings.Contains(msg, "tool not found") ||
		strings.Contains(msg, "no such tool") ||
		strings.Contains(msg, "invalid tool")
}
