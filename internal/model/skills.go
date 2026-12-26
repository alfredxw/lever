package model

import (
	"path/filepath"
	"slices"
	"strings"
)

const DisabledSkillPathPrefix = "path:"

func ParseDisabledSkillPath(rule string) (string, bool) {
	if raw, ok := strings.CutPrefix(rule, DisabledSkillPathPrefix); ok {
		raw = strings.TrimSpace(raw)
		if raw != "" {
			return filepath.Clean(raw), true
		}
	}
	return "", false
}

func SkillDisabled(names []string, name string) bool {
	if name == "" {
		return false
	}
	short := name[strings.LastIndex(name, ":")+1:]
	return slices.ContainsFunc(names, func(disabled string) bool {
		if _, isPath := ParseDisabledSkillPath(disabled); isPath {
			return false
		}
		return strings.EqualFold(name, disabled) || strings.EqualFold(short, disabled)
	})
}

func SkillMatchesDisabled(rules []string, name, base, canonicalPath string) bool {
	if len(rules) == 0 {
		return false
	}
	if SkillDisabled(rules, name) || (base != "" && SkillDisabled(rules, base)) {
		return true
	}
	if canonicalPath == "" {
		return false
	}
	cleanDir := filepath.Clean(canonicalPath)
	cleanEntry := filepath.Join(cleanDir, SkillEntry)
	return slices.ContainsFunc(rules, func(rule string) bool {
		p, ok := ParseDisabledSkillPath(rule)
		return ok && (p == cleanDir || p == cleanEntry)
	})
}
