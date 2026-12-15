package app

import (
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
)

var mcpEnvRefRe = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?::-([^}]*))?\}`)

// expandMCPEnvString expands ${VAR} and ${VAR:-default} placeholders at runtime
// using lookup (defaulting to os.LookupEnv). Expanded values are also collected
// in secretVals when collectSecret is true so probe/runtime errors never leak them.
func expandMCPEnvString(raw string, lookup func(string) (string, bool)) (expanded string, missing []string, resolvedVals []string) {
	if !strings.Contains(raw, "${") {
		return raw, nil, nil
	}
	if lookup == nil {
		lookup = os.LookupEnv
	}
	missingSet := map[string]bool{}
	out := mcpEnvRefRe.ReplaceAllStringFunc(raw, func(match string) string {
		sub := mcpEnvRefRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return match
		}
		name := sub[1]
		hasDefault := strings.Contains(match, ":-")
		defVal := ""
		if len(sub) >= 3 {
			defVal = sub[2]
		}
		if val, ok := lookup(name); ok && (!hasDefault || val != "") {
			if len(val) >= 4 {
				resolvedVals = append(resolvedVals, val)
			}
			return val
		}
		if hasDefault {
			return defVal
		}
		missingSet[name] = true
		return match
	})
	if len(missingSet) > 0 {
		missing = slices.Sorted(maps.Keys(missingSet))
	}
	return out, missing, resolvedVals
}

func expandMCPMap(in map[string]string, lookup func(string) (string, bool)) (out map[string]string, missing []string, resolvedVals []string) {
	if len(in) == 0 {
		return nil, nil, nil
	}
	out = make(map[string]string, len(in))
	missingSet := map[string]bool{}
	for k, v := range in {
		exp, miss, vals := expandMCPEnvString(v, lookup)
		out[k] = exp
		for _, m := range miss {
			missingSet[m] = true
		}
		resolvedVals = append(resolvedVals, vals...)
	}
	if len(missingSet) > 0 {
		missing = slices.Sorted(maps.Keys(missingSet))
	}
	return out, missing, resolvedVals
}

func expandMCPSlice(in []string, lookup func(string) (string, bool)) (out []string, missing []string, resolvedVals []string) {
	if len(in) == 0 {
		return nil, nil, nil
	}
	out = make([]string, len(in))
	missingSet := map[string]bool{}
	for i, v := range in {
		exp, miss, vals := expandMCPEnvString(v, lookup)
		out[i] = exp
		for _, m := range miss {
			missingSet[m] = true
		}
		resolvedVals = append(resolvedVals, vals...)
	}
	if len(missingSet) > 0 {
		missing = slices.Sorted(maps.Keys(missingSet))
	}
	return out, missing, resolvedVals
}
