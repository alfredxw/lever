package app

import (
	"context"
	_ "embed"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"lever/internal/device"
	"lever/internal/model"
	"lever/internal/provider"
)

//go:embed builtin_skills/lever-cua/SKILL.md
var cuaGuide []byte

// Native shell calls cannot enforce gateway restrictions or reproduce custom
// launch options. Only the unmodified, unrestricted preset can prefer CLI.
func prefersCuaCLI(s model.MCPServer) bool {
	return s.ID == cuaDriverMCPID && s.Enabled && s.AgentScope == model.AgentScopeAll &&
		(s.ToolLoading == "" || s.ToolLoading == model.MCPToolLoadingAuto) &&
		s.Transport == "stdio" && s.Command == "cua-driver" && slices.Equal(s.Args, []string{"mcp"}) &&
		(s.Isolation == "" || s.Isolation == model.MCPIsolationShared) &&
		len(s.DisabledTools) == 0 && len(s.Env) == 0 && len(s.SecretEnvKeys) == 0 &&
		s.Probe != nil && s.Probe.OK
}

type cuaCLIProbeKey struct {
	bin     string
	size    int64
	modNano int64
}

type cuaCLIProbeEntry struct {
	ready     bool
	expiresAt time.Time
}

var (
	cuaCLIProbeMu    sync.Mutex
	cuaCLIProbeCache = map[cuaCLIProbeKey]cuaCLIProbeEntry{}
)

// A cold daemon stays on the MCP launch path, which starts it only on demand.
// Never start a desktop service just because a chat received a message.
func cuaCLIReady(ctx context.Context, bin string) bool {
	var key cuaCLIProbeKey
	hasKey := false
	if st, err := os.Stat(bin); err == nil && !st.IsDir() {
		key = cuaCLIProbeKey{bin: bin, size: st.Size(), modNano: st.ModTime().UnixNano()}
		hasKey = true
		now := time.Now()
		cuaCLIProbeMu.Lock()
		if entry, ok := cuaCLIProbeCache[key]; ok && now.Before(entry.expiresAt) {
			cuaCLIProbeMu.Unlock()
			return entry.ready
		}
		cuaCLIProbeMu.Unlock()
	}
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	ready := probeCuaCLIReady(ctx, bin)
	if hasKey {
		ttl := 15 * time.Second
		if ready {
			ttl = 60 * time.Second
		}
		cuaCLIProbeMu.Lock()
		if len(cuaCLIProbeCache) > 32 {
			clear(cuaCLIProbeCache)
		}
		cuaCLIProbeCache[key] = cuaCLIProbeEntry{ready: ready, expiresAt: time.Now().Add(ttl)}
		cuaCLIProbeMu.Unlock()
	}
	return ready
}

func probeCuaCLIReady(ctx context.Context, bin string) bool {
	status, err := device.Output(ctx, bin, "status")
	if err != nil || !strings.Contains(string(status), "tool calls: open") {
		return false
	}
	raw, err := device.Output(ctx, bin, "manifest")
	var manifest struct {
		Commands []struct {
			Name string
			Args []struct{ Name string }
		} `json:"subcommands"`
	}
	if err != nil || json.Unmarshal(raw, &manifest) != nil {
		return false
	}
	var list, describe, capture bool
	for _, cmd := range manifest.Commands {
		switch cmd.Name {
		case "list-tools":
			list = true
		case "describe":
			describe = true
		case "call":
			for _, arg := range cmd.Args {
				if arg.Name == "--screenshot-out-file" {
					capture = true
				}
			}
		}
	}
	return list && describe && capture
}

// Select the skill and the remaining MCP servers from one configuration snapshot.
func (e *execution) prepareCuaCLI(rows []model.MCPServer, profile *model.Profile, assets string) ([]model.MCPServer, string) {
	i := slices.IndexFunc(rows, func(s model.MCPServer) bool { return s.CuaCLIPreferred })
	if i < 0 || !provider.ConfiguredCapabilities(e.provider).Skills ||
		model.SkillDisabled(profile.DisabledSkills, "lever-cua") ||
		e.app.isReadOnlyRun(e.ctx, e.provider, e.session.Scope, e.run) {
		return rows, ""
	}
	bin, err := e.app.cuaInstallerCfg().lookExecutable("cua-driver")
	if err != nil || !cuaCLIReady(e.ctx, bin) {
		return rows, ""
	}
	path, err := writeBuiltinSkill(filepath.Join(assets, "cua-source", "lever-cua"), cuaGuide)
	if err != nil {
		return rows, ""
	}
	profile.Skills = append(slices.Clone(profile.Skills), path)
	return slices.Delete(rows, i, i+1), "For native desktop tasks, use the lever-cua skill selected for this session."
}
