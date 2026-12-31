package provider

import (
	"context"
	_ "embed"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"lever/internal/device"
	"lever/internal/model"
)

//go:embed dsh_policy.mjs
var dshPolicyPlugin []byte

//go:embed dsh_bridge.mjs
var dshBridgePlugin []byte

const (
	dshFlashModel       = `["deepseek-official","deepseek-flash"]`
	dshLegacyFlashModel = `["deepseek-official","deepseek-v4-flash"]`

	dshReadOnly         = "read-only"
	dshWorkspaceWrite   = "workspace-write"
	dshDangerFullAccess = "danger-full-access"
	dshPermissionEnv    = "DSH_PERMISSION_MODE"
)

type dshPermissionPreset struct {
	id, name, description, mode string
	legacy                      bool
}

var dshPermissionPresets = []dshPermissionPreset{
	{
		id:          dshWorkspaceWrite,
		name:        "Workspace write",
		description: "Writes within the workspace sandbox and asks before expanding access.",
		mode:        "ask",
	},
	{
		id:          dshDangerFullAccess,
		name:        "Full access",
		description: "Runs outside the sandbox without approval prompts.",
		mode:        "full_access",
	},
	{
		id:          dshReadOnly,
		name:        "Read-only sandbox",
		description: "Blocks file edits and asks before expanding access.",
		mode:        "read_only",
		legacy:      true,
	},
}

func isDSH(config model.Provider) bool {
	return config.Type == "acp" && config.PluginID == "lever.dsh"
}

func isDSHACP(config model.Provider) bool {
	return isDSH(config) &&
		(len(config.Args) == 0 || slices.Equal(config.Args, []string{"--profile", "acp"}))
}

func dshPreset(id string) *dshPermissionPreset {
	for i := range dshPermissionPresets {
		if dshPermissionPresets[i].id == id {
			return &dshPermissionPresets[i]
		}
	}
	return nil
}

// Synthesize Lever-managed permission presets when the runtime's ACP bridge
// does not advertise native permission modes. Native ACP modes win if present.
func dshPermissions(catalog model.Catalog) model.Catalog {
	if len(catalog.Permissions) > 0 || len(catalog.LegacyPermissions) > 0 {
		return catalog
	}
	catalog.DefaultPermission = dshWorkspaceWrite
	for _, preset := range dshPermissionPresets {
		desc := preset.description
		option := model.PermissionInfo{
			ID:           preset.id,
			Name:         preset.name,
			Description:  &desc,
			Mode:         preset.mode,
			NextTurnOnly: true,
		}
		if preset.legacy {
			catalog.LegacyPermissions = append(catalog.LegacyPermissions, option)
		} else {
			catalog.Permissions = append(catalog.Permissions, option)
		}
	}
	return catalog
}

// Always scrub inherited DSH_PERMISSION_MODE so discovery probes and Ask/Read-only
// runs cannot silently inherit a wider host setting, then set the explicit preset.
func applyDSHPermissionEnv(env []string, permission string) []string {
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		if strings.EqualFold(key, dshPermissionEnv) {
			continue
		}
		out = append(out, entry)
	}
	if preset := dshPreset(permission); preset != nil {
		out = append(out, dshPermissionEnv+"="+preset.id)
	}
	return out
}

func openDSH(ctx context.Context, config model.Provider, cwd string, sink Sink, permission string) (*acpRuntime, error) {
	path, err := Executable(ctx, config)
	if err != nil {
		return nil, err
	}
	preset := dshPreset(permission)
	var probe *dshConfigProbe
	if slices.Equal(config.Args, []string{"--profile", "acp"}) {
		probe, err = inspectDSHConfig(ctx, path, cwd, config)
		if err != nil {
			return nil, err
		}
	}
	attachPreset := func(c *acpRuntime, cleanup func()) *acpRuntime {
		c.mu.Lock()
		if preset != nil {
			c.dshPreset = preset
			c.dshAutoApprove = preset.id == dshDangerFullAccess
		}
		if cleanup != nil {
			prev := c.cleanup
			c.cleanup = func() {
				if prev != nil {
					prev()
				}
				cleanup()
			}
		}
		c.mu.Unlock()
		return c
	}

	if probe != nil && probe.hasBridge && probe.hasACPAppStartup && os.Getenv("LEVER_DSH_DISABLE_BRIDGE") == "" {
		patchPath, cleanup, err := writeDSHBridgePatch(dshBridgeConfig(probe), preset)
		if err != nil {
			return nil, err
		}
		patched := config
		patched.Args = append(slices.Clone(config.Args), "--patch", patchPath)
		c, err := openACPWithAuth(ctx, patched, cwd, sink, nil, permission)
		if err == nil {
			c.dshFlash = true
			return attachPreset(c, cleanup), nil
		}
		cleanup()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// Fall back to stock dsh-acp with a default-model patch if the bridge plugin
		// cannot start on this installation.
	}

	if flashRow := dshFallbackPatchRow(probe); flashRow != nil {
		patchPath, cleanup, err := writeDSHPatch(flashRow, preset)
		if err != nil {
			return nil, err
		}
		patched := config
		patched.Args = append(slices.Clone(config.Args), "--patch", patchPath)
		c, err := openACPWithAuth(ctx, patched, cwd, sink, nil, permission)
		if err == nil {
			if c.capabilities().Images {
				c.dshFlash = true
				return attachPreset(c, cleanup), nil
			}
			c.close()
		}
		cleanup()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// Keep going if this installation cannot negotiate images with the default-model patch.
	}

	if preset != nil {
		patchPath, cleanup, err := writeDSHPatch(nil, preset)
		if err != nil {
			return nil, err
		}
		patched := config
		patched.Args = append(slices.Clone(config.Args), "--patch", patchPath)
		c, err := openACPWithAuth(ctx, patched, cwd, sink, nil, permission)
		if err == nil {
			return attachPreset(c, cleanup), nil
		}
		cleanup()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// Fall back to unpatched startup (with DSH_PERMISSION_MODE + client fallback)
		// if an older installation does not accept --patch or file:// plugins.
	}

	c, err := openACPWithAuth(ctx, config, cwd, sink, nil, permission)
	if err != nil {
		return nil, err
	}
	return attachPreset(c, nil), nil
}

func dshPermissionInsertRow(dir string, preset *dshPermissionPreset) (map[string]any, error) {
	if preset == nil {
		return nil, nil
	}
	pluginPath := filepath.Join(dir, "permission.mjs")
	if err := os.WriteFile(pluginPath, dshPolicyPlugin, 0o600); err != nil {
		return nil, err
	}
	return map[string]any{
		"id":   "lever-dsh-permission",
		"name": acpFileURI(pluginPath),
		"config": map[string]any{
			"preset": preset.id,
		},
	}, nil
}

func writeDSHBridgePatch(bridgeConfig map[string]yaml.Node, preset *dshPermissionPreset) (string, func(), error) {
	dir, err := os.MkdirTemp("", "lever-dsh-*")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	bridgePath := filepath.Join(dir, "bridge.mjs")
	if err := os.WriteFile(bridgePath, dshBridgePlugin, 0o600); err != nil {
		cleanup()
		return "", nil, err
	}
	bridgeEntry := map[string]any{
		"id":     "lever-dsh-acp",
		"name":   acpFileURI(bridgePath),
		"inject": []string{"acpAppStartup"},
	}
	if len(bridgeConfig) > 0 {
		bridgeEntry["config"] = bridgeConfig
	}
	inserts := []any{bridgeEntry}
	if permRow, err := dshPermissionInsertRow(dir, preset); err != nil {
		cleanup()
		return "", nil, err
	} else if permRow != nil {
		inserts = append(inserts, permRow)
	}
	rows := []any{
		map[string]any{"id": "acp", "disabled": true},
		map[string]any{"insert": inserts},
	}
	patch, err := yaml.Marshal(rows)
	if err != nil {
		cleanup()
		return "", nil, err
	}
	patchPath := filepath.Join(dir, "patch.yaml")
	if err := os.WriteFile(patchPath, patch, 0o600); err != nil {
		cleanup()
		return "", nil, err
	}
	return patchPath, cleanup, nil
}

func writeDSHPatch(flashRow map[string]any, preset *dshPermissionPreset) (string, func(), error) {
	if flashRow == nil && preset == nil {
		return "", nil, nil
	}
	dir, err := os.MkdirTemp("", "lever-dsh-*")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	rows := make([]any, 0, 2)
	if flashRow != nil {
		rows = append(rows, flashRow)
	}
	if permRow, err := dshPermissionInsertRow(dir, preset); err != nil {
		cleanup()
		return "", nil, err
	} else if permRow != nil {
		rows = append(rows, map[string]any{"insert": []any{permRow}})
	}
	patch, err := yaml.Marshal(rows)
	if err != nil {
		cleanup()
		return "", nil, err
	}
	patchPath := filepath.Join(dir, "patch.yaml")
	if err := os.WriteFile(patchPath, patch, 0o600); err != nil {
		cleanup()
		return "", nil, err
	}
	return patchPath, cleanup, nil
}

type dshConfigProbe struct {
	defaults         struct{ Provider, Model string }
	bridge           map[string]yaml.Node
	hasBridge        bool
	hasACPAppStartup bool
}

func inspectDSHConfig(ctx context.Context, path, cwd string, config model.Provider) (*dshConfigProbe, error) {
	probeCtx, cancel := context.WithTimeout(ctx, setupTimeout(config))
	defer cancel()
	cmd := device.Command(path, "--profile", "acp", "--dump-config")
	cmd.Dir = cwd
	if err := applyProfile(cmd, config); err != nil {
		return nil, err
	}
	cmd.Env = applyDSHPermissionEnv(cmd.Env, "")
	data, err := device.OutputCommand(probeCtx, cmd)
	if err != nil {
		// An older launcher may only implement the ACP protocol.
		return nil, ctx.Err()
	}
	var entries []struct {
		ID, Name string
		Config   yaml.Node
	}
	if yaml.Unmarshal(data, &entries) != nil {
		return nil, nil
	}
	out := &dshConfigProbe{}
	for _, entry := range entries {
		switch {
		case entry.ID == "agent-default-model" && entry.Name == "@deepseek-ai/dsh-agent-default-model":
			if entry.Config.Decode(&out.defaults) != nil {
				return nil, nil
			}
		case entry.ID == "acp" && entry.Name == "@deepseek-ai/dsh-acp":
			if entry.Config.Decode(&out.bridge) != nil {
				return nil, nil
			}
			out.hasBridge = true
		case entry.ID == "acp-app-startup" && entry.Name == "@deepseek-ai/dsh-acp-app":
			out.hasACPAppStartup = true
		}
	}
	return out, nil
}

func cloneDSHYAMLMap(src map[string]yaml.Node) map[string]yaml.Node {
	dst := make(map[string]yaml.Node, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func dshBridgeConfig(probe *dshConfigProbe) map[string]yaml.Node {
	if probe == nil {
		return nil
	}
	cfg := cloneDSHYAMLMap(probe.bridge)
	if probe.defaults.Provider != "" && probe.defaults.Model != "" {
		cfg["provider"] = yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: probe.defaults.Provider}
		cfg["model"] = yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: probe.defaults.Model}
	}
	return cfg
}

// Some dsh releases left the ACP bridge pinned to a retired model ID even when
// agent-default-model was updated or customized by the user. ACP fixes image
// capability at initialize, so align the bridge route with agent-default-model.
func dshFallbackPatchRow(probe *dshConfigProbe) map[string]any {
	if probe == nil || !probe.hasBridge || probe.defaults.Provider == "" || probe.defaults.Model == "" {
		return nil
	}
	if probe.bridge["provider"].Value == probe.defaults.Provider && probe.bridge["model"].Value == probe.defaults.Model {
		return nil
	}
	// dsh replaces the whole config of a patched row. Preserve its other fields.
	bridge := cloneDSHYAMLMap(probe.bridge)
	bridge["provider"] = yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: probe.defaults.Provider}
	bridge["model"] = yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: probe.defaults.Model}
	return map[string]any{"id": "acp", "config": bridge}
}

// Keep previously saved selections usable when dsh drops the old default ID
// from its catalog. Both IDs route to the same official Flash model.
func addDSHFlashAlias(catalog *model.Catalog) {
	if slices.ContainsFunc(catalog.Models, func(m model.ModelInfo) bool { return m.ID == dshLegacyFlashModel }) {
		return
	}
	for _, m := range catalog.Models {
		if m.ID == dshFlashModel {
			m.ID, m.Name, m.Default = dshLegacyFlashModel, "deepseek-v4-flash", false
			m.Efforts = slices.Clone(m.Efforts)
			if m.Images != nil {
				images := *m.Images
				m.Images = &images
			}
			catalog.Models = append(catalog.Models, m)
			return
		}
	}
}
