package provider

import (
	"errors"
	"slices"
	"strings"

	"lever/internal/model"
)

// Permissions lists only policies the adapter can enforce natively.
func Permissions(kind string) []string {
	return drivers[kind].permissions
}

func normalizePermissionKey(text string) string {
	text = strings.TrimSpace(strings.ToLower(text))
	if text == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(text))
	sep := false
	for _, r := range text {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '-' || r == '_' {
			if !sep && b.Len() > 0 {
				b.WriteByte('_')
				sep = true
			}
			continue
		}
		b.WriteRune(r)
		sep = false
	}
	return strings.TrimSuffix(b.String(), "_")
}

var (
	readOnlyPermissionPreference = []string{
		"read_only",
		"plan",
		"request_review",
		"ask",
	}
	askPermissionPreference = []string{
		"ask",
		"request_review",
		"default",
	}
	autoPermissionPreference = []string{
		"auto",
		"auto_review",
		"accept_edits",
		"auto_edit",
		"workspace_edit",
	}
	fullPermissionPreference = []string{"full_access", "bypass_permissions", "yolo", "turbo"}
	yoloPermissionPreference = slices.Concat(fullPermissionPreference, autoPermissionPreference)
)

func catalogPermissionMatch(options []model.PermissionInfo, prefs []string) string {
	for _, target := range prefs {
		for _, option := range options {
			if option.Mode != "" {
				if option.Mode == target {
					return option.ID
				}
				continue
			}
			if normalizePermissionKey(option.ID) == target || normalizePermissionKey(option.Name) == target {
				return option.ID
			}
		}
	}
	return ""
}

func NeedsPermissionDiscovery(config model.Provider) bool {
	return drivers[config.Type].acp && !(config.Type == "antigravity" && IsAntigravityCLI(config, config.Command))
}

// permissionCatalog supplies built-in adapter modes before a runtime has been probed.
// Other ACP runtimes advertise their modes during discovery.
func permissionCatalog(config model.Provider, discovered *model.Catalog) model.Catalog {
	if discovered != nil {
		return *discovered
	}
	if config.Type == "antigravity" && IsAntigravityCLI(config, config.Command) {
		catalog := model.Catalog{DefaultPermission: "default"}
		for _, preset := range antigravityPresets {
			catalog.Permissions = append(catalog.Permissions, model.PermissionInfo{ID: preset.id, Mode: preset.mode})
		}
		return catalog
	}
	return NormalizeCatalog(config, model.Catalog{})
}

// PermissionForPolicy resolves an Agent policy against the target runtime only.
// An empty native ID is valid for an inherited, runtime-managed default.
func PermissionForPolicy(config model.Provider, discovered *model.Catalog, policy model.AgentPermissionPolicy, globalMode model.DefaultPermissionMode) (string, bool) {
	catalog := permissionCatalog(config, discovered)
	var prefs []string
	switch policy {
	case model.AgentPermissionInherit:
		return DefaultPermissionForCatalog(catalog, globalMode), true
	case model.AgentPermissionAsk:
		prefs = askPermissionPreference
	case model.AgentPermissionAuto:
		prefs = autoPermissionPreference
	case model.AgentPermissionFullAccess:
		prefs = fullPermissionPreference
	case model.AgentPermissionReadOnly:
		prefs = readOnlyPermissionPreference
		if config.Type == "antigravity" && IsAntigravityCLI(config, catalog.Path) {
			prefs = []string{"read_only", "request_review", "plan", "ask"}
		}
	default:
		return "", false
	}
	id := catalogPermissionMatch(slices.Concat(catalog.Permissions, catalog.LegacyPermissions), prefs)
	return id, id != ""
}

// DefaultPermissionForMode is the global default before runtime discovery.
func DefaultPermissionForMode(config model.Provider, mode model.DefaultPermissionMode) string {
	return DefaultPermissionForCatalog(permissionCatalog(config, nil), mode)
}

// DefaultPermissionForCatalog picks the permission option in catalog that best
// matches the user's global Auto or YOLO default mode, falling back to the
// catalog's native default when no matching option is advertised.
func DefaultPermissionForCatalog(catalog model.Catalog, mode model.DefaultPermissionMode) string {
	prefs := autoPermissionPreference
	if mode == model.DefaultPermissionYOLO {
		prefs = yoloPermissionPreference
	}
	if id := catalogPermissionMatch(catalog.Permissions, prefs); id != "" {
		return id
	}
	return catalog.DefaultPermission
}

// ApplyDefaultPermission returns catalog with DefaultPermission updated to
// reflect the user's global Auto or YOLO default permission mode.
func ApplyDefaultPermission(config model.Provider, catalog model.Catalog, mode model.DefaultPermissionMode) model.Catalog {
	catalog.DefaultPermission = DefaultPermissionForCatalog(catalog, mode)
	if catalog.DefaultPermission == "" {
		catalog.DefaultPermission = DefaultPermissionForMode(config, mode)
	}
	catalog.PolicyPermissions = make(map[string]string)
	for _, policy := range []model.AgentPermissionPolicy{model.AgentPermissionAsk, model.AgentPermissionAuto, model.AgentPermissionFullAccess, model.AgentPermissionReadOnly} {
		if id, ok := PermissionForPolicy(config, &catalog, policy, mode); ok {
			catalog.PolicyPermissions[string(policy)] = id
		}
	}
	return catalog
}

// A declared mode takes precedence over an option's name and native ID.
func delegationMode(option model.PermissionInfo) string {
	keys := []string{option.Mode}
	if option.Mode == "" {
		keys = []string{option.ID, option.Name}
	}
	for _, key := range keys {
		switch normalizePermissionKey(key) {
		case "read_only", "plan":
			return "read_only"
		case "ask", "request_review", "default", "dont_ask":
			return "ask"
		case "accept_edits", "auto_edit", "workspace_edit":
			return "accept_edits"
		case "auto", "auto_review":
			return "auto"
		case "full_access", "bypass_permissions", "turbo", "yolo":
			return "full_access"
		}
	}
	return ""
}

// NormalizedPermissionMode maps a raw permission ID or label to Lever's
// canonical permission level when a runtime catalog does not advertise it.
func NormalizedPermissionMode(id string) string {
	return delegationMode(model.PermissionInfo{ID: id})
}

var delegationModes = []string{"read_only", "ask", "accept_edits", "auto", "full_access"}

func DelegationPermissionMode(config model.Provider, discovered *model.Catalog, id string) string {
	catalog := permissionCatalog(config, discovered)
	if id == "" {
		id = catalog.DefaultPermission
	}
	for _, option := range slices.Concat(catalog.Permissions, catalog.LegacyPermissions) {
		if option.ID == id {
			return delegationMode(option)
		}
	}
	return ""
}

// CapPermission selects a native mode at or below the delegating run's ceiling.
func CapPermission(config model.Provider, discovered *model.Catalog, desired, ceiling string) (string, bool) {
	catalog := permissionCatalog(config, discovered)
	limit := slices.Index(delegationModes, delegationMode(model.PermissionInfo{ID: ceiling}))
	best, bestRank := "", -1
	for _, option := range slices.Concat(catalog.Permissions, catalog.LegacyPermissions) {
		rank := slices.Index(delegationModes, delegationMode(option))
		if rank < 0 || rank > limit {
			continue
		}
		if option.ID == desired {
			return desired, true
		}
		if rank > bestRank {
			best, bestRank = option.ID, rank
		}
	}
	return best, best != ""
}

// NormalizeCatalog applies the current adapter's capabilities and permission
// presets to both live discovery and catalogs saved by previous builds.
func NormalizeCatalog(config model.Provider, catalog model.Catalog) model.Catalog {
	d := drivers[config.Type]
	if d.acp {
		configured := ConfiguredCapabilities(config)
		catalog.Capabilities.Skills, catalog.Capabilities.SkillContext = configured.Skills, configured.SkillContext
		if !catalog.Capabilities.Files {
			catalog.Capabilities.Files, catalog.Capabilities.FileLinksOnly = true, true
		}
		catalog.Capabilities.DirectoryContext = acpDirectoryContext(catalog.Capabilities)
		catalog.Capabilities.MCP = true
	} else {
		catalog.Capabilities = ConfiguredCapabilities(config)
		catalog.DefaultPermission = d.defaultPermission
		catalog.Permissions = make([]model.PermissionInfo, 0, len(d.permissions))
		catalog.LegacyPermissions = nil
		for _, id := range d.permissions {
			mode := id
			if id == "auto_review" {
				mode = "auto"
			}
			option := model.PermissionInfo{ID: id, Mode: mode, NextTurnOnly: config.Type == "pi"}
			switch id {
			case "read_only", "dont_ask":
				catalog.LegacyPermissions = append(catalog.LegacyPermissions, option)
			default:
				catalog.Permissions = append(catalog.Permissions, option)
			}
		}
	}
	if len(catalog.Models) > 0 {
		models := make([]model.ModelInfo, len(catalog.Models))
		for i, entry := range catalog.Models {
			entry.Speeds = model.CanonicalSpeeds(entry.Speeds, entry.Fast)
			entry.Fast = slices.Contains(entry.Speeds, model.SpeedFast)
			models[i] = entry
		}
		catalog.Models = models
	}
	if config.Type == "pi" && len(catalog.Commands) > 0 {
		catalog.Commands = slices.DeleteFunc(slices.Clone(catalog.Commands), func(command model.NativeCommand) bool {
			return strings.HasPrefix(command.Name, "skill:")
		})
	}
	if config.Type == "antigravity" {
		return antigravityPermissions(config, catalog)
	}
	return catalog
}

// ResolveSelection preserves omitted permissions for the same provider, including
// older stored selections. Switching providers starts with the new provider's default.
func ResolveSelection(selection, fallback model.Selection, config model.Provider) (model.Selection, error) {
	return ResolveSelectionWithDefault(selection, fallback, config, DefaultPermissionForMode(config, model.DefaultPermissionAuto))
}

// ResolveSelectionWithDefault resolves omitted permissions using defaultPermission
// when starting fresh or switching to a different provider.
func ResolveSelectionWithDefault(selection, fallback model.Selection, config model.Provider, defaultPermission string) (model.Selection, error) {
	if selection.Provider == "" {
		selection = fallback
	}
	driver := drivers[config.Type]
	isACP := driver.acp
	if selection.Permission == "" {
		if selection.Provider == fallback.Provider && fallback.Permission != "" {
			selection.Permission = fallback.Permission
		} else if defaultPermission != "" {
			selection.Permission = defaultPermission
		} else {
			selection.Permission = driver.defaultPermission
		}
	}
	// Older clients could carry the portable full_access value into an agy
	// session. Resolve it for both explicit retries and inherited selections.
	if config.Type == "antigravity" && selection.Permission == "full_access" && IsAntigravityCLI(config, config.Command) {
		selection.Permission = antigravityTurbo
	}
	if !isACP && (selection.Permission != "" || driver.defaultPermission != "") && !slices.Contains(Permissions(config.Type), selection.Permission) {
		return selection, errors.New("Unsupported permission policy for this provider")
	}
	efforts := []string{"none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"}
	switch config.Type {
	case "codex":
		efforts = append(efforts, "persistent")
	case "pi":
		efforts = piThinkingLevels
	}
	if !isACP && selection.Effort != "" && !slices.Contains(efforts, selection.Effort) {
		return selection, errors.New("Unsupported reasoning effort")
	}
	if _, ok := model.NormalizeSpeed(selection.Speed); !ok {
		return selection, errors.New("Unsupported speed mode")
	}
	selection.SyncSpeed()
	switch selection.Speed {
	case model.SpeedFast:
		if isACP {
			return selection, errors.New("This runtime does not support Fast mode")
		}
	case model.SpeedUltrafast:
		if isACP {
			return selection, errors.New("This runtime does not support Ultrafast mode")
		}
		if config.Type == "claude" {
			return selection, errors.New("Claude Code does not support Ultrafast mode")
		}
	}
	return selection, nil
}
