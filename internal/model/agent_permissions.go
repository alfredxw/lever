package model

import (
	"strings"
	"unicode"
)

// AgentPermissionPolicy is the Agent's intent. Selection.Permission holds a
// concrete mode for a single runtime instead.
type AgentPermissionPolicy string

const (
	AgentPermissionInherit    AgentPermissionPolicy = ""
	AgentPermissionAsk        AgentPermissionPolicy = "ask"
	AgentPermissionAuto       AgentPermissionPolicy = "auto"
	AgentPermissionFullAccess AgentPermissionPolicy = "full_access"
	// Kept for profiles saved before read-only was removed from the editor.
	AgentPermissionReadOnly AgentPermissionPolicy = "read_only"
)

// PermissionResolutionStatus describes how an Agent permission policy resolves
// against a target runtime's advertised permission modes.
type PermissionResolutionStatus string

const (
	PermissionResolutionExact          PermissionResolutionStatus = "exact"
	PermissionResolutionSteppedDown    PermissionResolutionStatus = "stepped_down"
	PermissionResolutionRuntimeManaged PermissionResolutionStatus = "runtime_managed"
	PermissionResolutionRuntimeDefault PermissionResolutionStatus = "runtime_default"
	PermissionResolutionUnsupported    PermissionResolutionStatus = "unsupported"
)

// PermissionResolution is the single-source-of-truth outcome of applying an
// Agent permission policy to a runtime catalog.
type PermissionResolution struct {
	Permission string                     `json:"permission,omitempty"`
	Status     PermissionResolutionStatus `json:"status" tstype:"'exact' | 'stepped_down' | 'runtime_managed' | 'runtime_default' | 'unsupported'"`
}

// PendingPermission captures a queued turn's choices until an ACP runtime
// first advertises its native modes for the selected workspace.
type PendingPermission struct {
	Policy      AgentPermissionPolicy `json:"policy,omitempty"`
	DefaultMode DefaultPermissionMode `json:"defaultMode,omitempty"`
	Ceiling     string                `json:"ceiling,omitempty"`
}

func normalizeAgentPermissionKey(raw string) string {
	runes := []rune(strings.TrimSpace(raw))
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

// ParseAgentPermissionPolicy also understands IDs written by older clients.
func ParseAgentPermissionPolicy(raw string) (AgentPermissionPolicy, bool) {
	switch normalizeAgentPermissionKey(raw) {
	case "":
		return AgentPermissionInherit, true
	case "ask", "default", "dont_ask", "dontask", "supervised", "manual", "approval_required", "ask_for_approval", "confirm":
		return AgentPermissionAsk, true
	case "auto", "auto_review", "auto_approve", "accept_edits", "acceptedits", "auto_edit", "auto_edits", "auto_accept_edits", "workspace_edit", "workspace_write":
		return AgentPermissionAuto, true
	case "full_access", "bypass_permissions", "bypasspermissions", "danger_full_access", "yolo", "turbo", "unrestricted", "allow_all":
		return AgentPermissionFullAccess, true
	case "read_only", "readonly", "plan", "plan_mode", "request_review":
		return AgentPermissionReadOnly, true
	default:
		return AgentPermissionAsk, false
	}
}
