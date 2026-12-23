package provider

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"lever/internal/device"
	"lever/internal/model"
)

const (
	nativeUsageTimeout        = 20 * time.Second
	antigravityVersionTimeout = 10 * time.Second
	antigravityUsageTimeout   = 45 * time.Second
	codexRolloutTailBytes     = 256 << 10
	codexRolloutScanLimit     = 16
)

// ErrUsageUnsupported reports that this runtime or CLI version does not expose subscription usage.
var ErrUsageUnsupported = errors.New("runtime does not report subscription usage")

func reportsProtocolUsage(kind string) bool { return kind == "codex" || kind == "claude" }

func SupportsUsage(config model.Provider) bool {
	return reportsProtocolUsage(config.Type) || config.Type == "antigravity"
}

func supportsAntigravityUsage(version string) bool {
	// Before 1.1.11, print-mode /usage could fall through to an agent turn.
	return versionAtLeast(runtimeVersion(version), "1.1.11")
}

func antigravityUsageArgs(version string) []string {
	// agy 1.5.22 added the dedicated `agy usage --json` subcommand.
	if versionAtLeast(runtimeVersion(version), "1.5.22") {
		return []string{"usage", "--json"}
	}
	return []string{"--print", "/usage", "--output-format", "json"}
}

// UsageReport bundles live subscription allowance windows with an optional
// privacy-preserving account fingerprint and display metadata (email/plan).
type UsageReport struct {
	Windows      []model.UsageWindow
	AccountKey   string
	AccountLabel string
	Plan         string
}

// Usage asks the configured CLI for the signed-in account's allowance without
// inspecting credentials or sending a prompt. Empty windows with a nil error
// mean the account has no subscription allowance; errors report probe failures.
func Usage(ctx context.Context, config model.Provider) (UsageReport, error) {
	if !SupportsUsage(config) {
		return UsageReport{}, ErrUsageUnsupported
	}
	probeDir, err := os.MkdirTemp("", "lever-usage-*")
	if err != nil {
		return UsageReport{}, err
	}
	defer os.RemoveAll(probeDir)
	if config.Type == "antigravity" {
		windows, err := readAntigravityUsage(ctx, config, probeDir)
		return UsageReport{Windows: windows}, err
	}
	var probeOpts []string
	if config.Type == "claude" {
		probeOpts = append(claudeProbeFlags(true), "--settings", `{"disableAllHooks":true}`)
	}
	d, err := openNativeClient(ctx, config, probeDir, probeOpts, nativeUsageTimeout)
	if err != nil {
		return UsageReport{}, err
	}
	defer d.close()
	if config.Type == "codex" {
		var acct object
		if readAcct, err := d.call("account/read", object{"refreshToken": false}); err == nil {
			acct = readAcct
			kind := str(obj(acct["account"])["type"])
			if acct["requiresOpenaiAuth"] == false || (acct["account"] == nil && acct["requiresOpenaiAuth"] == true) || (kind != "" && kind != "chatgpt") {
				return UsageReport{}, nil
			}
		}
		result, err := d.call("account/rateLimits/read", nil)
		if err != nil {
			return UsageReport{}, err
		}
		label, plan := codexAccountMeta(acct, result)
		return UsageReport{
			Windows:      codexUsage(result),
			AccountKey:   codexAccountKey(acct, result),
			AccountLabel: label,
			Plan:         plan,
		}, nil
	}
	result, err := d.call("get_usage", object{"skip_behaviors": true})
	if err != nil {
		return UsageReport{}, err
	}
	if result["rate_limits_available"] == true && obj(result["rate_limits"]) == nil {
		return UsageReport{}, errors.New("Claude did not return a usage report")
	}
	label, plan := claudeAccountMeta(d.initial, result)
	return UsageReport{
		Windows:      claudeUsage(result),
		AccountKey:   claudeAccountKey(d.initial),
		AccountLabel: label,
		Plan:         plan,
	}, nil
}

func usageAccountKey(providerType, kind, canonicalID string) string {
	canonicalID = strings.TrimSpace(canonicalID)
	if providerType == "" || kind == "" || canonicalID == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("lever-usage-account-v1\x00" + providerType + "\x00" + kind + "\x00" + canonicalID))
	return providerType + ":" + kind + ":" + hex.EncodeToString(sum[:12])
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func codexAccountKey(acct, rateLimits object) string {
	accountObj := obj(acct["account"])
	routingObj := obj(acct["workspaceRouting"])
	if accountID := firstNonEmptyString(
		str(rateLimits["accountId"]),
		str(routingObj["chatgptAccountId"]),
		str(accountObj["accountId"]),
	); accountID != "" {
		return usageAccountKey("codex", "acct", accountID)
	}
	if userID := firstNonEmptyString(
		str(acct["userId"]),
		str(accountObj["userId"]),
	); userID != "" {
		return usageAccountKey("codex", "user", userID)
	}
	if email := strings.ToLower(strings.TrimSpace(str(accountObj["email"]))); email != "" {
		plan := strings.ToLower(strings.TrimSpace(firstNonEmptyString(
			str(obj(rateLimits["rateLimits"])["planType"]),
			str(accountObj["planType"]),
		)))
		canonical := email
		if plan != "" {
			canonical += "|" + plan
		}
		return usageAccountKey("codex", "email", canonical)
	}
	return ""
}

func claudeAccountKey(initial object) string {
	acct := obj(initial["account"])
	if acct == nil {
		return ""
	}
	email := strings.ToLower(strings.TrimSpace(firstNonEmptyString(
		str(acct["email"]),
		str(acct["emailAddress"]),
		str(acct["email_address"]),
	)))
	user := firstNonEmptyString(
		str(acct["accountUuid"]),
		str(acct["userId"]),
		str(acct["account_uuid"]),
		str(acct["user_id"]),
		email,
	)
	if user == "" {
		return ""
	}
	org := firstNonEmptyString(
		str(acct["organizationUuid"]),
		str(acct["orgId"]),
		str(acct["organization_uuid"]),
		str(acct["org_id"]),
		str(acct["organization"]),
	)
	return usageAccountKey("claude", "acct", org+"|"+user)
}

func cleanUsageMeta(raw string, maxRunes int) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var b strings.Builder
	count := 0
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			continue
		}
		if count >= maxRunes {
			break
		}
		b.WriteRune(r)
		count++
	}
	return strings.TrimSpace(b.String())
}

func normalizeUsagePlan(raw string) string {
	cleaned := cleanUsageMeta(raw, 48)
	if cleaned == "" {
		return ""
	}
	lower := strings.ToLower(cleaned)
	switch lower {
	case "prolite", "pro_lite", "pro-lite":
		return "Pro Lite"
	case "chatgpt_plus", "plus":
		return "Plus"
	case "chatgpt_pro", "pro":
		return "Pro"
	case "chatgpt_team", "team":
		return "Team"
	case "chatgpt_enterprise", "enterprise":
		return "Enterprise"
	case "claude_max", "max":
		return "Max"
	case "claude_pro":
		return "Pro"
	case "claude_team":
		return "Team"
	case "claude_enterprise":
		return "Enterprise"
	}
	// Strip redundant product prefix when followed by tier detail (e.g. "claude_max_20x" -> "Max 20x").
	for _, prefix := range []string{"claude_", "claude-", "codex_", "codex-", "chatgpt_", "chatgpt-"} {
		if rest, ok := strings.CutPrefix(lower, prefix); ok && rest != "" {
			cleaned = rest
			break
		}
	}
	cleaned = strings.NewReplacer("_", " ", "-", " ").Replace(cleaned)
	words := strings.Fields(cleaned)
	for i, w := range words {
		lw := strings.ToLower(w)
		switch lw {
		case "api", "ai", "vip", "gpt", "llm", "sso":
			words[i] = strings.ToUpper(lw)
		default:
			if len(lw) >= 2 && lw[len(lw)-1] == 'x' {
				allDigits := true
				for _, ch := range lw[:len(lw)-1] {
					if ch < '0' || ch > '9' {
						allDigits = false
						break
					}
				}
				if allDigits {
					words[i] = lw
					continue
				}
			}
			words[i] = strings.ToUpper(lw[:1]) + lw[1:]
		}
	}
	return strings.Join(words, " ")
}

func codexAccountMeta(acct, rateLimits object) (label, plan string) {
	accountObj := obj(acct["account"])
	mainLimits := obj(obj(rateLimits["rateLimitsByLimitId"])["codex"])
	if mainLimits == nil {
		mainLimits = obj(rateLimits["rateLimits"])
	}
	label = cleanUsageMeta(firstNonEmptyString(
		str(accountObj["email"]),
		str(acct["email"]),
		str(accountObj["name"]),
	), 128)
	plan = normalizeUsagePlan(firstNonEmptyString(
		str(mainLimits["planType"]),
		str(obj(rateLimits["rateLimits"])["planType"]),
		str(accountObj["planType"]),
		str(acct["planType"]),
	))
	return label, plan
}

func claudeAccountMeta(initial, result object) (label, plan string) {
	acct := obj(initial["account"])
	label = cleanUsageMeta(firstNonEmptyString(
		str(acct["email"]),
		str(acct["emailAddress"]),
		str(acct["email_address"]),
		str(acct["organization"]),
	), 128)
	plan = normalizeUsagePlan(firstNonEmptyString(
		str(result["subscription_type"]),
		str(result["subscriptionType"]),
		str(result["plan"]),
		str(acct["subscriptionType"]),
		str(acct["subscription_type"]),
		str(acct["plan"]),
		str(acct["billingType"]),
	))
	return label, plan
}

func readAntigravityUsage(ctx context.Context, config model.Provider, probeDir string) ([]model.UsageWindow, error) {
	path, err := Executable(ctx, config)
	if err != nil {
		return nil, err
	}
	if !IsAntigravityCLI(config, path) {
		return nil, ErrUsageUnsupported
	}
	verCtx, verCancel := context.WithTimeout(ctx, antigravityVersionTimeout)
	version, err := profileOutput(verCtx, config, path, "--version")
	verCancel()
	if err != nil {
		return nil, errors.New("Could not check the agy version")
	}
	if !supportsAntigravityUsage(string(version)) {
		return nil, ErrUsageUnsupported
	}
	usageCtx, usageCancel := context.WithTimeout(ctx, antigravityUsageTimeout)
	defer usageCancel()
	cmd := device.Command(path, antigravityUsageArgs(string(version))...)
	cmd.Dir = probeDir
	// Keep usage probes strictly non-interactive: agy treats os.DevNull (ModeCharDevice)
	// or an inherited CONIN$//dev/tty as a controlling terminal and opens a browser
	// OAuth login page whenever silent auth fails or times out during token refresh.
	cmd.Stdin = strings.NewReader("")
	device.Detach(cmd)
	if err := applyProfile(cmd, config); err != nil {
		return nil, err
	}
	cmd.Env = setEnv(cmd.Env, "AGY_CLI_DISABLE_AUTO_UPDATE=true")
	data, err := device.OutputCommand(usageCtx, cmd)
	if err != nil {
		if detail := antigravityUsageFailureDetail(data, err); detail != "" {
			slog.Warn("antigravity usage probe failed", "provider", config.ID, "detail", detail)
		}
		return nil, errors.New("agy could not read subscription usage")
	}
	result, err := decode(data)
	command := obj(result["command"])
	groups := arr(obj(command["data"])["groups"])
	if err != nil || result["status"] != "SUCCESS" || command["name"] != "usage" || groups == nil {
		if detail := antigravityUsageFailureDetail(data, err); detail != "" {
			slog.Warn("antigravity usage report invalid", "provider", config.ID, "detail", detail)
		}
		return nil, errors.New("agy did not return a usage report")
	}
	var windows []model.UsageWindow
	seen := make(map[string]bool)
	for _, entry := range groups {
		group := obj(entry)
		name := strings.TrimSpace(str(group["name"]))
		for _, entry := range arr(group["buckets"]) {
			bucket := obj(entry)
			id := str(bucket["id"])
			remaining, ok := bucket["remaining_fraction"].(float64)
			if id == "" || seen[id] || !ok || remaining < 0 || remaining > 1 {
				continue
			}
			var minutes int
			switch bucket["window"] {
			case "5h":
				minutes = 5 * 60
			case "weekly":
				minutes = 7 * 24 * 60
			}
			seen[id] = true
			windows = append(windows, model.UsageWindow{
				ID: id, Group: name, Minutes: minutes,
				UsedPercent: (1 - remaining) * 100,
				ResetsAt:    usageISOTime(bucket["reset_time"]),
			})
		}
	}
	return windows, nil
}

// LiveUsageWindows drops windows whose reset timestamp has already passed.
func LiveUsageWindows(windows []model.UsageWindow, now time.Time) []model.UsageWindow {
	var live []model.UsageWindow
	for _, window := range windows {
		if window.ResetsAt != "" {
			if reset, err := time.Parse(time.RFC3339, window.ResetsAt); err == nil && !reset.After(now) {
				continue
			}
		}
		live = append(live, window)
	}
	return live
}

func codexUsage(result object) []model.UsageWindow {
	main := obj(obj(result["rateLimitsByLimitId"])["codex"])
	if main == nil {
		main = obj(result["rateLimits"])
		if id := str(main["limitId"]); id != "" && id != "codex" {
			return nil
		}
	}
	if main == nil {
		return nil
	}
	var windows []model.UsageWindow
	for _, id := range []string{"primary", "secondary"} {
		w := obj(main[id])
		if w == nil {
			continue
		}
		minutes, _ := w["windowDurationMins"].(float64)
		windows = appendUsage(windows, id, int(minutes), w["usedPercent"], usageUnixTime(w["resetsAt"]))
	}
	if limit := obj(main["individualLimit"]); limit != nil {
		if remaining, ok := limit["remainingPercent"].(float64); ok {
			windows = appendUsage(windows, "individual", 0, 100-remaining, usageUnixTime(limit["resetsAt"]))
		}
	}
	return windows
}

func claudeUsageWindowGroup(id string) string {
	if id == "extra_usage" {
		return "Extra usage"
	}
	if rest, ok := strings.CutPrefix(id, "seven_day_"); ok && rest != "" {
		parts := strings.Split(rest, "_")
		for i, p := range parts {
			if len(p) > 0 && i == 0 {
				parts[i] = strings.ToUpper(p[:1]) + p[1:]
			}
		}
		return strings.Join(parts, " ")
	}
	return ""
}

func appendGroupedUsage(windows []model.UsageWindow, id, group string, minutes int, value any, reset string) []model.UsageWindow {
	before := len(windows)
	windows = appendUsage(windows, id, minutes, value, reset)
	if len(windows) > before && group != "" {
		windows[len(windows)-1].Group = group
	}
	return windows
}

func claudeUsage(result object) []model.UsageWindow {
	if result["rate_limits_available"] != true {
		return nil
	}
	limits := obj(result["rate_limits"])
	fiveHour, weekly := obj(limits["five_hour"]), obj(limits["seven_day"])
	windows := appendUsage(nil, "five_hour", 5*60, fiveHour["utilization"], usageISOTime(fiveHour["resets_at"]))
	windows = appendUsage(windows, "seven_day", 7*24*60, weekly["utilization"], usageISOTime(weekly["resets_at"]))
	var scopedKeys []string
	for key := range limits {
		if strings.HasPrefix(key, "seven_day_") {
			scopedKeys = append(scopedKeys, key)
		}
	}
	sort.Strings(scopedKeys)
	for _, key := range scopedKeys {
		w := obj(limits[key])
		if w == nil {
			continue
		}
		windows = appendGroupedUsage(windows, key, claudeUsageWindowGroup(key), 7*24*60, w["utilization"], usageISOTime(w["resets_at"]))
	}
	if extra := obj(limits["extra_usage"]); extra != nil && extra["is_enabled"] != false {
		windows = appendGroupedUsage(windows, "extra_usage", claudeUsageWindowGroup("extra_usage"), 0, extra["utilization"], usageISOTime(extra["resets_at"]))
	}
	return windows
}

// claudeRateLimitEvent parses Claude Code's stream-json rate_limit_event.
// Stream utilization is a 0..1 fraction (unlike get_usage, which reports 0..100).
func claudeRateLimitEvent(frame object) []model.UsageWindow {
	if str(frame["type"]) != "rate_limit_event" {
		return nil
	}
	info := obj(frame["rate_limit_info"])
	if info == nil {
		return nil
	}
	if unified := obj(info["unifiedWindows"]); unified != nil {
		var windows []model.UsageWindow
		for _, spec := range []struct {
			id      string
			minutes int
		}{{"five_hour", 5 * 60}, {"seven_day", 7 * 24 * 60}} {
			w := obj(unified[spec.id])
			if w == nil {
				continue
			}
			if ratio, ok := w["utilization"].(float64); ok {
				windows = appendUsage(windows, spec.id, spec.minutes, usageFractionPercent(ratio), usageAnyTime(w["resetsAt"]))
			}
		}
		var scopedKeys []string
		for key := range unified {
			if strings.HasPrefix(key, "seven_day_") {
				scopedKeys = append(scopedKeys, key)
			}
		}
		sort.Strings(scopedKeys)
		for _, key := range scopedKeys {
			w := obj(unified[key])
			if w == nil {
				continue
			}
			if ratio, ok := w["utilization"].(float64); ok {
				windows = appendGroupedUsage(windows, key, claudeUsageWindowGroup(key), 7*24*60, usageFractionPercent(ratio), usageAnyTime(w["resetsAt"]))
			}
		}
		if len(windows) > 0 {
			return windows
		}
	}
	if ratio, ok := info["utilization"].(float64); ok {
		rlType := str(info["rateLimitType"])
		switch {
		case rlType == "five_hour":
			return appendUsage(nil, "five_hour", 5*60, usageFractionPercent(ratio), usageAnyTime(info["resetsAt"]))
		case rlType == "seven_day":
			return appendUsage(nil, rlType, 7*24*60, usageFractionPercent(ratio), usageAnyTime(info["resetsAt"]))
		case strings.HasPrefix(rlType, "seven_day_"):
			return appendGroupedUsage(nil, rlType, claudeUsageWindowGroup(rlType), 7*24*60, usageFractionPercent(ratio), usageAnyTime(info["resetsAt"]))
		}
	}
	return nil
}

// CodexRolloutUsage reads the newest live rate_limits sample from Codex session
// rollouts without inspecting credentials or launching a subprocess. Callers
// must skip this when the sessions directory is shared with another account.
func CodexRolloutUsage(config model.Provider, now time.Time, maxAge time.Duration) ([]model.UsageWindow, time.Time, bool) {
	if config.Type != "codex" || config.ShadowHome != "" {
		return nil, time.Time{}, false
	}
	home := ConfigurationDirectory(config)
	if home == "" {
		return nil, time.Time{}, false
	}
	paths, _ := filepath.Glob(filepath.Join(home, "sessions", "*", "*", "*", "rollout-*.jsonl"))
	if len(paths) == 0 {
		return nil, time.Time{}, false
	}
	type candidate struct {
		path    string
		modTime time.Time
	}
	files := make([]candidate, 0, len(paths))
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil || info.IsDir() || now.Sub(info.ModTime()) > maxAge {
			continue
		}
		files = append(files, candidate{path: path, modTime: info.ModTime()})
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].modTime.Equal(files[j].modTime) {
			return files[i].path > files[j].path
		}
		return files[i].modTime.After(files[j].modTime)
	})
	var best []model.UsageWindow
	var bestAt time.Time
	for i, file := range files {
		if i >= codexRolloutScanLimit {
			break
		}
		if !bestAt.IsZero() && !file.modTime.After(bestAt) {
			break
		}
		windows, at, ok := lastCodexRolloutUsage(file.path, now, maxAge)
		if ok && at.After(bestAt) {
			best, bestAt = windows, at
		}
	}
	return best, bestAt, len(best) > 0
}

func lastCodexRolloutUsage(path string, now time.Time, maxAge time.Duration) ([]model.UsageWindow, time.Time, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, time.Time{}, false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() == 0 {
		return nil, time.Time{}, false
	}
	offset := int64(0)
	if st.Size() > codexRolloutTailBytes {
		offset = st.Size() - codexRolloutTailBytes
	}
	buf := make([]byte, st.Size()-offset)
	n, err := f.ReadAt(buf, offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, time.Time{}, false
	}
	buf = buf[:n]
	if offset > 0 {
		i := bytes.IndexByte(buf, '\n')
		if i < 0 {
			return nil, time.Time{}, false
		}
		buf = buf[i+1:]
	}
	for end := len(buf); end > 0; {
		start := bytes.LastIndexByte(buf[:end], '\n') + 1
		if windows, at, ok := parseCodexRolloutRateLimits(buf[start:end], now, maxAge); ok {
			return windows, at, true
		}
		end = start - 1
	}
	return nil, time.Time{}, false
}

type codexRolloutWindow struct {
	UsedPercent   *float64 `json:"used_percent"`
	WindowMinutes *int     `json:"window_minutes"`
	ResetsAt      *float64 `json:"resets_at"`
}

func parseCodexRolloutRateLimits(line []byte, now time.Time, maxAge time.Duration) ([]model.UsageWindow, time.Time, bool) {
	if !bytes.Contains(line, []byte(`"rate_limits"`)) {
		return nil, time.Time{}, false
	}
	var entry struct {
		Timestamp string `json:"timestamp"`
		Payload   struct {
			Type       string `json:"type"`
			RateLimits *struct {
				LimitID         *string             `json:"limit_id"`
				Primary         *codexRolloutWindow `json:"primary"`
				Secondary       *codexRolloutWindow `json:"secondary"`
				IndividualLimit *struct {
					RemainingPercent *float64 `json:"remaining_percent"`
					ResetsAt         *float64 `json:"resets_at"`
				} `json:"individual_limit"`
			} `json:"rate_limits"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &entry) != nil || entry.Payload.Type != "token_count" || entry.Payload.RateLimits == nil {
		return nil, time.Time{}, false
	}
	rl := entry.Payload.RateLimits
	if rl.LimitID != nil && *rl.LimitID != "" && *rl.LimitID != "codex" {
		return nil, time.Time{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, entry.Timestamp)
	if err != nil || now.Sub(at) > maxAge {
		return nil, time.Time{}, false
	}
	var windows []model.UsageWindow
	for _, item := range []struct {
		id string
		w  *codexRolloutWindow
	}{{"primary", rl.Primary}, {"secondary", rl.Secondary}} {
		if item.w == nil || item.w.UsedPercent == nil {
			continue
		}
		minutes := 0
		if item.w.WindowMinutes != nil {
			minutes = *item.w.WindowMinutes
		}
		var reset string
		if item.w.ResetsAt != nil {
			reset = usageUnixTime(*item.w.ResetsAt)
		}
		windows = appendUsage(windows, item.id, minutes, *item.w.UsedPercent, reset)
	}
	if limit := rl.IndividualLimit; limit != nil && limit.RemainingPercent != nil {
		var reset string
		if limit.ResetsAt != nil {
			reset = usageUnixTime(*limit.ResetsAt)
		}
		windows = appendUsage(windows, "individual", 0, 100-*limit.RemainingPercent, reset)
	}
	windows = LiveUsageWindows(windows, now)
	if len(windows) == 0 {
		return nil, time.Time{}, false
	}
	return windows, at.UTC(), true
}

func usageFractionPercent(ratio float64) float64 {
	if math.IsNaN(ratio) || math.IsInf(ratio, 0) {
		return ratio
	}
	return math.Round(ratio*100*1e9) / 1e9
}

func appendUsage(windows []model.UsageWindow, id string, minutes int, value any, reset string) []model.UsageWindow {
	used, ok := value.(float64)
	if !ok || math.IsNaN(used) || math.IsInf(used, 0) {
		return windows
	}
	return append(windows, model.UsageWindow{ID: id, Minutes: max(0, minutes), UsedPercent: min(100, max(0, used)), ResetsAt: reset})
}

func usageUnixTime(value any) string {
	if seconds, ok := value.(float64); ok && seconds > 0 && seconds < 253402300800 {
		return time.Unix(int64(seconds), 0).UTC().Format(time.RFC3339)
	}
	return ""
}

func antigravityUsageFailureDetail(data []byte, err error) string {
	if result, decErr := decode(data); decErr == nil {
		if msg := strings.TrimSpace(str(result["error"])); msg != "" {
			return clipUsageDetail(msg)
		}
	}
	var outErr *device.OutputError
	if errors.As(err, &outErr) {
		if msg := strings.TrimSpace(outErr.Stderr); msg != "" {
			return clipUsageDetail(msg)
		}
	}
	if err != nil {
		return clipUsageDetail(err.Error())
	}
	return ""
}

func clipUsageDetail(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	const maxRunes = 256
	if runes := []rune(s); len(runes) > maxRunes {
		return string(runes[:maxRunes]) + "…"
	}
	return s
}

func usageISOTime(value any) string {
	if reset, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(str(value))); err == nil && reset.Unix() > 0 {
		return reset.UTC().Format(time.RFC3339)
	}
	return ""
}

func usageAnyTime(value any) string {
	switch v := value.(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
			return ""
		}
		if v >= 1e12 {
			ms := int64(v)
			if ms/1000 < 253402300800 {
				return time.UnixMilli(ms).UTC().Format(time.RFC3339)
			}
			return ""
		}
		return usageUnixTime(v)
	case string:
		if iso := usageISOTime(v); iso != "" {
			return iso
		}
		if num, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
			return usageAnyTime(num)
		}
	}
	return ""
}
