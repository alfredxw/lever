package provider

import (
	"errors"
	"slices"
	"strings"
	"unicode"

	"lever/internal/model"
)

// Permissions lists only policies the adapter can enforce natively.
func Permissions(kind string) []string {
	return drivers[kind].permissions
}

func normalizePermissionKey(text string) string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) == 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(len(runes) + 4)
	sep := false
	for i, r := range runes {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '-' || r == '_' {
			if !sep && b.Len() > 0 {
				b.WriteByte('_')
				sep = true
			}
			continue
		}
		if unicode.IsUpper(r) && !sep && b.Len() > 0 {
			prev := runes[i-1]
			nextLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
			if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextLower) {
				b.WriteByte('_')
			}
		}
		b.WriteRune(unicode.ToLower(r))
		sep = false
	}
	return strings.TrimSuffix(b.String(), "_")
}

var (
	readOnlyExactPreference = []string{
		"read_only",
		"readonly",
		"plan",
		"plan_mode",
	}
	readOnlyAskFallbackPreference = []string{
		"request_review",
		"ask",
	}
	askPermissionPreference = []string{
		"ask",
		"request_review",
		"default",
		"supervised",
		"manual",
		"approval_required",
		"ask_for_approval",
		"confirm",
		"dont_ask",
	}
	acceptEditsPermissionPreference = []string{
		"accept_edits",
		"auto_edit",
		"auto_edits",
		"auto_accept_edits",
		"workspace_edit",
		"workspace_write",
	}
	autoExactPreference = []string{
		"auto",
		"auto_review",
		"auto_approve",
	}
	autoPermissionPreference = slices.Concat(autoExactPreference, acceptEditsPermissionPreference)
	fullPermissionPreference = []string{
		"full_access",
		"bypass_permissions",
		"danger_full_access",
		"yolo",
		"turbo",
		"unrestricted",
		"allow_all",
	}
	tierPreferences = [][]string{
		readOnlyExactPreference,
		askPermissionPreference,
		acceptEditsPermissionPreference,
		autoExactPreference,
		fullPermissionPreference,
	}
)

func catalogPermissionMatch(options []model.PermissionInfo, prefs []string) string {
	for _, target := range prefs {
		for _, option := range options {
			if option.Mode != "" {
				if normalizePermissionKey(option.Mode) == target {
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
	if config.Type == "antigravity" && IsAntigravityCLI(config, config.Command) {
		return false
	}
	if isDSHACP(config) {
		return false
	}
	return drivers[config.Type].acp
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

func targetTierForPolicy(policy model.AgentPermissionPolicy, globalMode model.DefaultPermissionMode) (int, bool) {
	switch policy {
	case model.AgentPermissionInherit:
		if globalMode == model.DefaultPermissionYOLO {
			return slices.Index(delegationModes, "full_access"), true
		}
		return slices.Index(delegationModes, "auto"), true
	case model.AgentPermissionReadOnly:
		return slices.Index(delegationModes, "read_only"), true
	case model.AgentPermissionAsk:
		return slices.Index(delegationModes, "ask"), true
	case model.AgentPermissionAuto:
		return slices.Index(delegationModes, "auto"), true
	case model.AgentPermissionFullAccess:
		return slices.Index(delegationModes, "full_access"), true
	default:
		return -1, false
	}
}

func exactPreferencesForTier(rank int) []string {
	switch rank {
	case 0:
		return readOnlyExactPreference
	case 1:
		return askPermissionPreference
	case 2:
		return acceptEditsPermissionPreference
	case 3:
		return autoPermissionPreference
	case 4:
		return fullPermissionPreference
	default:
		return nil
	}
}

func bestOptionBelowTier(options []model.PermissionInfo, limit int) string {
	for rank := limit - 1; rank >= 0; rank-- {
		if id := catalogPermissionMatch(options, tierPreferences[rank]); id != "" {
			return id
		}
	}
	return ""
}

// ResolvePermissionPolicy resolves an Agent permission policy against a target
// runtime using a single monotonic safety lattice:
//
//	read_only (0) < ask (1) < accept_edits (2) < auto (3) < full_access (4)
//
// Follow-global ("") expands to the user's global Auto or YOLO target and runs
// through the same pipeline so inherited and explicit policies stay consistent.
// Policies may safely step down to a more conservative mode on the target
// runtime, but never silently escalate above the requested tier.
func ResolvePermissionPolicy(config model.Provider, discovered *model.Catalog, policy model.AgentPermissionPolicy, globalMode model.DefaultPermissionMode) model.PermissionResolution {
	targetRank, valid := targetTierForPolicy(policy, globalMode)
	if !valid {
		return model.PermissionResolution{Status: model.PermissionResolutionUnsupported}
	}
	catalog := permissionCatalog(config, discovered)
	allOptions := slices.Concat(catalog.Permissions, catalog.LegacyPermissions)

	// 1. No advertised permission options.
	if len(allOptions) == 0 {
		if policy == model.AgentPermissionInherit {
			return model.PermissionResolution{
				Permission: catalog.DefaultPermission,
				Status:     model.PermissionResolutionRuntimeManaged,
			}
		}
		if discovered != nil && drivers[config.Type].acp && policy != model.AgentPermissionReadOnly {
			return model.PermissionResolution{Status: model.PermissionResolutionRuntimeManaged}
		}
		return model.PermissionResolution{Status: model.PermissionResolutionUnsupported}
	}

	// 2. Legacy read_only stays fail-closed: only read_only/plan (exact) or
	//    interactive ask/request_review fallback are accepted.
	if policy == model.AgentPermissionReadOnly {
		if config.Type == "antigravity" && IsAntigravityCLI(config, catalog.Path) {
			if id := catalogPermissionMatch(allOptions, []string{"read_only", "readonly"}); id != "" {
				return model.PermissionResolution{Permission: id, Status: model.PermissionResolutionExact}
			}
			if id := catalogPermissionMatch(allOptions, []string{"request_review"}); id != "" {
				return model.PermissionResolution{Permission: id, Status: model.PermissionResolutionSteppedDown}
			}
			if id := catalogPermissionMatch(allOptions, []string{"plan", "plan_mode"}); id != "" {
				return model.PermissionResolution{Permission: id, Status: model.PermissionResolutionExact}
			}
			if id := catalogPermissionMatch(allOptions, []string{"ask"}); id != "" {
				return model.PermissionResolution{Permission: id, Status: model.PermissionResolutionSteppedDown}
			}
			return model.PermissionResolution{Status: model.PermissionResolutionUnsupported}
		}
		if id := catalogPermissionMatch(allOptions, readOnlyExactPreference); id != "" {
			return model.PermissionResolution{Permission: id, Status: model.PermissionResolutionExact}
		}
		if id := catalogPermissionMatch(allOptions, readOnlyAskFallbackPreference); id != "" {
			return model.PermissionResolution{Permission: id, Status: model.PermissionResolutionSteppedDown}
		}
		return model.PermissionResolution{Status: model.PermissionResolutionUnsupported}
	}

	// 3. Exact match for the target policy tier (prefer active options over legacy).
	exactPrefs := exactPreferencesForTier(targetRank)
	if id := catalogPermissionMatch(catalog.Permissions, exactPrefs); id != "" {
		return model.PermissionResolution{Permission: id, Status: model.PermissionResolutionExact}
	}
	if id := catalogPermissionMatch(catalog.LegacyPermissions, exactPrefs); id != "" {
		return model.PermissionResolution{Permission: id, Status: model.PermissionResolutionExact}
	}

	// 4. Monotonic step-down: pick the highest known tier strictly below targetRank.
	if id := bestOptionBelowTier(catalog.Permissions, targetRank); id != "" {
		return model.PermissionResolution{Permission: id, Status: model.PermissionResolutionSteppedDown}
	}
	if id := bestOptionBelowTier(catalog.LegacyPermissions, targetRank); id != "" {
		return model.PermissionResolution{Permission: id, Status: model.PermissionResolutionSteppedDown}
	}

	// 5. Opaque/custom modes: use the runtime's advertised default mode unless
	//    that default is known to exceed targetRank (never escalate).
	if def := catalog.DefaultPermission; def != "" {
		defRank := -1
		for _, opt := range allOptions {
			if opt.ID == def {
				defRank = slices.Index(delegationModes, delegationMode(opt))
				break
			}
		}
		if defRank < 0 || defRank <= targetRank {
			return model.PermissionResolution{Permission: def, Status: model.PermissionResolutionRuntimeDefault}
		}
	}

	return model.PermissionResolution{Status: model.PermissionResolutionUnsupported}
}

// PermissionForPolicy resolves an Agent policy against the target runtime only.
// An empty native ID is valid when the runtime manages permissions itself
// without advertising selectable modes.
func PermissionForPolicy(config model.Provider, discovered *model.Catalog, policy model.AgentPermissionPolicy, globalMode model.DefaultPermissionMode) (string, bool) {
	res := ResolvePermissionPolicy(config, discovered, policy, globalMode)
	return res.Permission, res.Status != model.PermissionResolutionUnsupported
}

// DefaultPermissionForMode is the global default before runtime discovery.
func DefaultPermissionForMode(config model.Provider, mode model.DefaultPermissionMode) string {
	return DefaultPermissionForCatalog(permissionCatalog(config, nil), mode)
}

// DefaultPermissionForCatalog picks the permission option in catalog that best
// matches the user's global Auto or YOLO default mode without escalating above
// it, falling back to the catalog's native default for opaque modes.
func DefaultPermissionForCatalog(catalog model.Catalog, mode model.DefaultPermissionMode) string {
	return ResolvePermissionPolicy(model.Provider{}, &catalog, model.AgentPermissionInherit, mode).Permission
}

// ApplyDefaultPermission returns catalog with DefaultPermission,
// PolicyPermissions, and PolicyResolutions updated to reflect the user's
// global Auto or YOLO default permission mode.
func ApplyDefaultPermission(config model.Provider, catalog model.Catalog, mode model.DefaultPermissionMode) model.Catalog {
	source := catalog
	catalog.PolicyPermissions = make(map[string]string)
	catalog.PolicyResolutions = make(map[string]model.PermissionResolution, 5)
	for _, policy := range []model.AgentPermissionPolicy{
		model.AgentPermissionInherit,
		model.AgentPermissionAsk,
		model.AgentPermissionAuto,
		model.AgentPermissionFullAccess,
		model.AgentPermissionReadOnly,
	} {
		res := ResolvePermissionPolicy(config, &source, policy, mode)
		catalog.PolicyResolutions[string(policy)] = res
		if policy != model.AgentPermissionInherit && res.Status != model.PermissionResolutionUnsupported {
			catalog.PolicyPermissions[string(policy)] = res.Permission
		}
	}
	inheritRes := catalog.PolicyResolutions[string(model.AgentPermissionInherit)]
	catalog.DefaultPermission = inheritRes.Permission
	if catalog.DefaultPermission == "" && inheritRes.Status != model.PermissionResolutionUnsupported {
		catalog.DefaultPermission = DefaultPermissionForMode(config, mode)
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
		case "read_only", "readonly", "plan", "plan_mode":
			return "read_only"
		case "ask", "request_review", "default", "dont_ask", "supervised", "manual", "approval_required", "ask_for_approval", "confirm":
			return "ask"
		case "accept_edits", "auto_edit", "auto_edits", "auto_accept_edits", "workspace_edit", "workspace_write":
			return "accept_edits"
		case "auto", "auto_review", "auto_approve":
			return "auto"
		case "full_access", "bypass_permissions", "danger_full_access", "turbo", "yolo", "unrestricted", "allow_all":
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

// PermissionWithinCeiling reports whether mode is at or below ceiling in the
// canonical permission ladder. Empty ceiling allows any mode; unknown modes or
// ceilings fail closed when a ceiling is active.
func PermissionWithinCeiling(mode, ceiling string) bool {
	if ceiling == "" {
		return true
	}
	limit := slices.Index(delegationModes, NormalizedPermissionMode(ceiling))
	rank := slices.Index(delegationModes, NormalizedPermissionMode(mode))
	return limit >= 0 && rank >= 0 && rank <= limit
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
	if isDSHACP(config) {
		return dshPermissions(catalog)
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
