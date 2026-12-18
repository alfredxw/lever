package provider

import (
	"strings"

	"lever/internal/model"
)

type mcpHubToolPresentation struct {
	Title        string
	Action       model.ToolAction
	DisplayInput any
}

func parseMCPHubToolName(raw string) (tool string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	lower := strings.ToLower(trimmed)
	for _, prefix := range []string{
		"mcp__" + model.MCPHubServerID + "__",
		"mcp__claude_ai_" + model.MCPHubServerID + "__",
		model.MCPHubServerID + "__",
		model.MCPHubServerID + " / ",
		model.MCPHubServerID + "/",
		model.MCPHubServerID + ":",
		model.MCPHubServerID + ".",
	} {
		if strings.HasPrefix(lower, prefix) {
			return strings.TrimSpace(trimmed[len(prefix):]), true
		}
	}
	// ACP adapters decorate tool titles like "Running call_tool" or "Run search_tools?".
	for _, verb := range []string{"run ", "running ", "call ", "calling ", "use ", "using "} {
		if strings.HasPrefix(lower, verb) {
			rest := strings.TrimSuffix(strings.TrimSpace(lower[len(verb):]), "?")
			switch rest {
			case "search_tools", "call_readonly_tool", "call_tool":
				return rest, true
			}
		}
	}
	switch lower {
	case "search_tools", "call_readonly_tool", "call_tool":
		return lower, true
	}
	return "", false
}

// mcpHubToolDisplay unwraps Lever's progressive-disclosure MCP hub meta-tools
// (search_tools, call_readonly_tool, call_tool) into user-readable titles and
// unwrapped arguments across all runtimes and approval cards.
func mcpHubToolDisplay(server, tool string, input object) (mcpHubToolPresentation, bool) {
	normServer := strings.ToLower(strings.TrimSpace(server))
	normTool := strings.TrimSpace(tool)
	if normServer == "" {
		parsed, ok := parseMCPHubToolName(normTool)
		if !ok {
			return mcpHubToolPresentation{}, false
		}
		normTool = parsed
	} else if normServer != model.MCPHubServerID {
		return mcpHubToolPresentation{}, false
	}

	switch strings.ToLower(normTool) {
	case "search_tools":
		query := strings.TrimSpace(str(input["query"]))
		targetServer := strings.TrimSpace(str(input["server"]))
		title := "Search MCP tools"
		switch {
		case targetServer != "" && query != "":
			title = "MCP tools · " + targetServer + " · " + query
		case query != "":
			title = "MCP tools · " + query
		case targetServer != "":
			title = "MCP tools · " + targetServer
		}
		return mcpHubToolPresentation{
			Title:        title,
			Action:       model.ToolActionSearch,
			DisplayInput: input,
		}, true
	case "call_readonly_tool", "call_tool":
		targetServer := strings.TrimSpace(str(input["server"]))
		targetTool := strings.TrimSpace(str(input["tool"]))
		if targetServer == "" || targetTool == "" {
			return mcpHubToolPresentation{}, false
		}
		displayInput := any(input)
		if unwrapped, exists := input["arguments"]; exists && unwrapped != nil {
			displayInput = unwrapped
		}
		return mcpHubToolPresentation{
			Title:        targetServer + " / " + targetTool,
			DisplayInput: displayInput,
		}, true
	default:
		return mcpHubToolPresentation{}, false
	}
}
