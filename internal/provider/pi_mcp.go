package provider

import (
	_ "embed"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	piMCPGatewaysEnv = "LEVER_PI_MCP_GATEWAYS"
	mcpTokenFileEnv  = "LEVER_MCP_TOKEN_FILE"
)

func piAllowsMCP(args []string) bool {
	return !slices.Contains(args, "--no-mcp") && !slices.Contains(args, "--no-tools") && !slices.Contains(args, "-nt")
}

//go:embed pi_mcp.mjs
var piMCPExtension []byte

type piMCPGatewayEntry struct {
	ID  string `json:"id"`
	URL string `json:"url"`
}

func piMCPTempBase(in Input) string {
	if base := strings.TrimSpace(in.LeverDataDir); base != "" {
		dir := filepath.Join(base, "tmp")
		if err := os.MkdirAll(dir, 0700); err == nil {
			return dir
		}
	}
	return os.TempDir()
}

func preparePiMCP(in Input) (dir string, env []string, err error) {
	hasLever := in.MCPURL != "" && in.MCPToken != ""
	var gateways []piMCPGatewayEntry
	for _, s := range in.MCPServers {
		if s.ID == "" || isReservedMCPServerID(s.ID) || s.URL == "" {
			continue
		}
		if err := validateLoopbackMCPURL(s.URL); err != nil {
			return "", nil, err
		}
		gateways = append(gateways, piMCPGatewayEntry{ID: s.ID, URL: s.URL})
	}
	hasManaged := len(gateways) > 0
	if (!hasLever && !hasManaged) || !piAllowsMCP(in.Provider.Args) {
		if in.RequireMCP {
			return "", nil, errors.New("This Pi run needs Lever tools, but its MCP connection or tools are disabled")
		}
		return "", nil, nil
	}
	if hasLever {
		if err := validateLoopbackMCPURL(in.MCPURL); err != nil {
			return "", nil, err
		}
	} else if in.RequireMCP {
		return "", nil, errors.New("This Pi run needs Lever tools, but its MCP connection or tools are disabled")
	}
	if hasManaged && in.MCPToken == "" {
		return "", nil, errors.New("MCP capability token is missing for Pi managed MCP servers")
	}
	exe, err := os.Executable()
	if err != nil {
		return "", nil, err
	}
	dir, err = os.MkdirTemp(piMCPTempBase(in), "pi-mcp-")
	if err != nil {
		return "", nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "lever.js"), piMCPExtension, 0600); err != nil {
		os.RemoveAll(dir)
		return "", nil, err
	}
	tokenFile := filepath.Join(dir, "token")
	if err := os.WriteFile(tokenFile, []byte(in.MCPToken), 0600); err != nil {
		os.RemoveAll(dir)
		return "", nil, err
	}
	outEnv := []string{
		"LEVER_PI_BRIDGE=" + exe,
		"LEVER_PI_READY=" + filepath.Join(dir, "ready"),
		mcpTokenFileEnv + "=" + tokenFile,
	}
	if hasLever {
		var required []string
		if in.DelegationEnabled || (in.Session.DelegationDepthAllowsMore() && len(in.Profile.Delegations) > 0) {
			required = []string{"delegate_targets", "delegate_start", "delegate_reply", "delegate_list", "delegate_cancel"}
			if in.DelegationAllowWait {
				required = append(required, "delegate_wait")
			}
		}
		if in.ManagedSubagents {
			required = append(required, "subagent_start")
		}
		for _, ref := range in.References {
			if tool := ref.MCPTool(); tool != "" && !slices.Contains(required, tool) {
				required = append(required, tool)
			}
		}
		outEnv = append(outEnv, mcpURLEnv+"="+in.MCPURL, "LEVER_PI_REQUIRED="+strings.Join(required, ","))
	}
	if hasManaged {
		raw, err := json.Marshal(gateways)
		if err != nil {
			os.RemoveAll(dir)
			return "", nil, err
		}
		outEnv = append(outEnv, piMCPGatewaysEnv+"="+string(raw))
	}
	return dir, outEnv, nil
}
