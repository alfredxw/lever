package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"lever/internal/device"
	"lever/internal/gitforge"
	"lever/internal/model"
)

const (
	GitForgeStdioDriver      = "forge-stdio-v1"
	GitForgeKindGitLab       = "gitlab"
	GitForgeKindGitHub       = "github"
	MaxGitForgeContributions = 16
	MaxGitForgeHosts         = 32

	maxGitForgeOutputBytes       = 4 << 20
	maxGitForgeCheckOperations   = 16
	maxGitForgeOpLabelRunes      = 80
	maxGitForgeOpDescriptionRune = 240
)

// FormatGitForgeProvider returns the canonical provider ID for a plugin forge
// ("<pluginId>/<contributionId>").
func FormatGitForgeProvider(pluginID, contributionID string) string {
	return pluginID + "/" + contributionID
}

// ParseGitForgeProvider splits "<pluginId>/<contributionId>" when valid.
func ParseGitForgeProvider(provider string) (pluginID, contributionID string, ok bool) {
	parts := strings.Split(strings.TrimSpace(provider), "/")
	if len(parts) != 2 || !identifier.MatchString(parts[0]) || !identifier.MatchString(parts[1]) {
		return "", "", false
	}
	return parts[0], parts[1], true
}

// GitForgeEffectiveKind returns "github" when explicitly configured, defaulting
// to "gitlab" otherwise.
func GitForgeEffectiveKind(kind string) string {
	if strings.EqualFold(strings.TrimSpace(kind), GitForgeKindGitHub) {
		return GitForgeKindGitHub
	}
	return GitForgeKindGitLab
}

// ValidateGitForgeHostPattern validates a host or leading subdomain wildcard
// ("code.example.org", "code.example.org:8443", "*.example.org", "*.example.org:8443").
// Schemes, paths, queries, fragments, credentials, whitespace, and non-leading
// or bare wildcards are rejected.
func ValidateGitForgeHostPattern(raw string) error {
	if raw == "" || raw != strings.TrimSpace(raw) || len(raw) > 259 {
		return fmt.Errorf("Invalid git forge host: %s", raw)
	}
	if strings.Contains(raw, "://") {
		return fmt.Errorf("Git forge host must not include a scheme: %s", raw)
	}
	for _, r := range raw {
		if r <= 0x20 || r == 0x7f || strings.ContainsRune(`/?#@\`, r) {
			return fmt.Errorf("Invalid git forge host: %s", raw)
		}
	}
	wildcard := strings.HasPrefix(raw, "*.")
	hostPart := raw
	if wildcard {
		hostPart = strings.TrimPrefix(raw, "*.")
	}
	if hostPart == "" || strings.Contains(hostPart, "*") {
		return fmt.Errorf("Git forge host only allows an optional leading *. subdomain wildcard: %s", raw)
	}
	if err := gitforge.ValidateHost(hostPart); err != nil {
		return fmt.Errorf("Invalid git forge host: %s", raw)
	}
	if wildcard {
		hostname := hostPart
		if h, _, err := net.SplitHostPort(hostPart); err == nil {
			hostname = h
		}
		if net.ParseIP(hostname) != nil || !strings.Contains(hostname, ".") {
			return fmt.Errorf("Wildcard git forge host must target a multi-label domain: %s", raw)
		}
	}
	return nil
}

func splitHostAndPort(raw string) (hostname, port string) {
	h := strings.ToLower(strings.TrimSpace(raw))
	if h == "" {
		return "", ""
	}
	if parsedHost, parsedPort, err := net.SplitHostPort(h); err == nil && parsedHost != "" {
		return parsedHost, parsedPort
	}
	return h, ""
}

// MatchGitForgeHost reports whether host matches a validated host pattern
// (exact hostname or leading *. subdomain wildcard) with matching port.
func MatchGitForgeHost(pattern, host string) bool {
	if err := ValidateGitForgeHostPattern(pattern); err != nil {
		return false
	}
	if err := gitforge.ValidateHost(host); err != nil {
		return false
	}
	patHost, patPort := splitHostAndPort(pattern)
	targetHost, targetPort := splitHostAndPort(host)
	if patPort != targetPort {
		return false
	}
	if strings.HasPrefix(patHost, "*.") {
		suffix := strings.TrimPrefix(patHost, "*") // ".example.org"
		return len(targetHost) > len(suffix) && strings.HasSuffix(targetHost, suffix)
	}
	return patHost == targetHost
}

// GitForgeHostMatchScore ranks specificity of a host match so exact hosts take
// precedence over wildcards and deeper wildcard suffixes win over broader ones.
// Returns 0 when pattern does not match host.
func GitForgeHostMatchScore(pattern, host string) int {
	if !MatchGitForgeHost(pattern, host) {
		return 0
	}
	patHost, _ := splitHostAndPort(pattern)
	if strings.HasPrefix(patHost, "*.") {
		return len(strings.TrimPrefix(patHost, "*."))
	}
	return 10_000 + len(patHost)
}

// GitForgeCheckOperationResult captures the response of operate_check.
type GitForgeCheckOperationResult struct {
	OK      bool   `json:"ok"`
	Message string `json:"message,omitempty"`
}

// StdioGitForge executes a package-relative forge-stdio-v1 binary for PR/MR
// discovery, status polling, and optional check operations.
type StdioGitForge struct {
	PluginID       string
	Directory      string
	ContributionID string
	Name           string
	Kind           string
	Command        string
	DataDir        string
	CacheDir       string
}

type gitForgeStdioRequest struct {
	ProtocolVersion int    `json:"protocolVersion"`
	Forge           string `json:"forge"`
	Action          string `json:"action"`
	Host            string `json:"host,omitempty"`
	Repo            string `json:"repo,omitempty"`
	Branch          string `json:"branch,omitempty"`
	Number          int    `json:"number,omitempty"`
	CheckRunID      string `json:"checkRunId,omitempty"`
	OperationID     string `json:"operationId,omitempty"`
}

type gitForgeStdioErrorEnvelope struct {
	Error *struct {
		Code      string          `json:"code"`
		Message   string          `json:"message"`
		Status    int             `json:"status"`
		RetryAt   json.RawMessage `json:"retryAt,omitempty"`
		Permanent *bool           `json:"permanent,omitempty"`
	} `json:"error,omitempty"`
}

type gitForgeStatusPayload struct {
	Number             int                     `json:"number"`
	URL                string                  `json:"url"`
	Title              string                  `json:"title"`
	Branch             string                  `json:"branch"`
	BaseBranch         string                  `json:"baseBranch"`
	HeadSHA            string                  `json:"headSha"`
	State              string                  `json:"state"`
	Mergeable          bool                    `json:"mergeable"`
	HasConflicts       bool                    `json:"hasConflicts"`
	MergeStatus        string                  `json:"mergeStatus"`
	Approved           bool                    `json:"approved"`
	UpdatedAt          string                  `json:"updatedAt"`
	FailedLogExcerpt   string                  `json:"failedLogExcerpt"`
	Checks             []model.PRCheckItem     `json:"checks"`
	UnresolvedComments []model.PRReviewComment `json:"unresolvedComments"`
}

type gitForgeStatusResponse struct {
	Status *gitForgeStatusPayload `json:"status"`
}

func (s StdioGitForge) ProviderID() string {
	return FormatGitForgeProvider(s.PluginID, s.ContributionID)
}

func (s StdioGitForge) run(ctx context.Context, req gitForgeStdioRequest, into any) error {
	path, err := PackageExecutable(s.Directory, s.Command)
	if err != nil {
		return &gitforge.APIError{StatusCode: http.StatusBadGateway, Code: "response", Message: err.Error(), Permanent: true}
	}
	req.ProtocolVersion = 1
	req.Forge = s.ContributionID
	input, err := json.Marshal(req)
	if err != nil {
		return &gitforge.APIError{StatusCode: http.StatusBadGateway, Code: "response", Message: err.Error()}
	}
	cmd := device.Command(path)
	cmd.Dir = s.Directory
	cmd.Stdin = bytes.NewReader(input)
	cmd.Env = append(SanitizeEnv(cmd.Env), "LEVER_PLUGIN_DIR="+s.Directory)
	if s.DataDir != "" {
		if err := os.MkdirAll(s.DataDir, 0700); err != nil {
			return &gitforge.APIError{StatusCode: http.StatusBadGateway, Code: "response", Message: err.Error()}
		}
		cmd.Env = append(cmd.Env, "LEVER_PLUGIN_DATA_DIR="+s.DataDir)
	}
	if s.CacheDir != "" {
		if err := os.MkdirAll(s.CacheDir, 0700); err != nil {
			return &gitforge.APIError{StatusCode: http.StatusBadGateway, Code: "response", Message: err.Error()}
		}
		cmd.Env = append(cmd.Env, "LEVER_PLUGIN_CACHE_DIR="+s.CacheDir)
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	out := &boundedBuffer{limit: maxGitForgeOutputBytes, onOverflow: cancel}
	err = device.WriteCommandOutput(runCtx, cmd, out)
	if out.overflowed {
		return &gitforge.APIError{StatusCode: http.StatusBadGateway, Code: "response", Message: "The git forge output exceeded 4 MiB"}
	}
	if err != nil {
		if ctx.Err() != nil {
			return &gitforge.APIError{StatusCode: http.StatusGatewayTimeout, Code: "offline", Message: "The git forge request timed out"}
		}
		var outErr *device.OutputError
		if errors.As(err, &outErr) {
			if parsed := parseGitForgeStdioError(outErr.Stderr); parsed != nil {
				return parsed
			}
			if message := summarizePluginError(outErr.Stderr); message != "" {
				return &gitforge.APIError{StatusCode: http.StatusBadGateway, Code: "response", Message: message}
			}
		}
		return &gitforge.APIError{StatusCode: http.StatusBadGateway, Code: "response", Message: fmt.Sprintf("Run git forge %s: %v", s.ContributionID, err)}
	}
	raw := out.buf.Bytes()
	var env gitForgeStdioErrorEnvelope
	if json.Unmarshal(raw, &env) == nil && env.Error != nil && (env.Error.Message != "" || env.Error.Code != "") {
		return buildGitForgeAPIError(env.Error.Status, env.Error.Code, env.Error.Message, env.Error.RetryAt, env.Error.Permanent)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if err := decoder.Decode(into); err != nil {
		return &gitforge.APIError{StatusCode: http.StatusBadGateway, Code: "response", Message: "The git forge returned invalid JSON"}
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return &gitforge.APIError{StatusCode: http.StatusBadGateway, Code: "response", Message: "The git forge must output a single JSON object"}
	}
	return nil
}

func parseGitForgeStdioError(stderr string) *gitforge.APIError {
	trimmed := strings.TrimSpace(stderr)
	if trimmed == "" {
		return nil
	}
	candidates := []string{trimmed}
	if !strings.HasPrefix(trimmed, "{") {
		lines := strings.Split(trimmed, "\n")
		for i := len(lines) - 1; i >= 0; i-- {
			line := strings.TrimSpace(lines[i])
			if strings.HasPrefix(line, "{") {
				candidates = append(candidates, line)
				break
			}
		}
	}
	for _, candidate := range candidates {
		if !strings.HasPrefix(candidate, "{") {
			continue
		}
		var env gitForgeStdioErrorEnvelope
		if json.Unmarshal([]byte(candidate), &env) == nil && env.Error != nil && (env.Error.Message != "" || env.Error.Code != "") {
			return buildGitForgeAPIError(env.Error.Status, env.Error.Code, env.Error.Message, env.Error.RetryAt, env.Error.Permanent)
		}
	}
	return nil
}

func parseGitForgeRetryAt(raw json.RawMessage) time.Time {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return time.Time{}
	}
	if strings.HasPrefix(trimmed, `"`) {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			s = strings.TrimSpace(s)
			if s == "" {
				return time.Time{}
			}
			if ts, err := time.Parse(time.RFC3339Nano, s); err == nil {
				return ts
			}
			if ts, err := time.Parse(time.RFC3339, s); err == nil {
				return ts
			}
			if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 0 {
				return unixTimestampToTime(n)
			}
		}
		return time.Time{}
	}
	var n int64
	if json.Unmarshal(raw, &n) == nil && n > 0 {
		return unixTimestampToTime(n)
	}
	var f float64
	if json.Unmarshal(raw, &f) == nil && f > 0 {
		return unixTimestampToTime(int64(f))
	}
	return time.Time{}
}

func unixTimestampToTime(n int64) time.Time {
	// Treat values >= 1e12 as Unix milliseconds for resilience across languages.
	if n >= 1_000_000_000_000 {
		return time.UnixMilli(n)
	}
	return time.Unix(n, 0)
}

func buildGitForgeAPIError(status int, code, message string, retryAtRaw json.RawMessage, permanent *bool) *gitforge.APIError {
	code = strings.ToLower(strings.TrimSpace(code))
	if code == "" {
		switch status {
		case http.StatusUnauthorized, http.StatusForbidden:
			code = "auth"
		case http.StatusNotFound:
			code = "not_found"
		case http.StatusTooManyRequests:
			code = "rate_limit"
		default:
			code = "response"
		}
	}
	if status < 400 || status > 599 {
		switch code {
		case "auth":
			status = http.StatusUnauthorized
		case "not_found":
			status = http.StatusNotFound
		case "rate_limit":
			status = http.StatusTooManyRequests
		case "offline":
			status = http.StatusServiceUnavailable
		default:
			status = http.StatusBadGateway
		}
	}
	message = strings.TrimSpace(message)
	if message == "" {
		message = "Git forge error"
	}
	perm := false
	if permanent != nil {
		perm = *permanent
	}
	return &gitforge.APIError{
		StatusCode: status,
		Code:       code,
		Message:    message,
		RetryAt:    parseGitForgeRetryAt(retryAtRaw),
		Permanent:  perm,
	}
}

func (s StdioGitForge) normalizeStatus(host, repo string, fallbackNumber int, payload *gitForgeStatusPayload) (*gitforge.Status, error) {
	if payload == nil {
		return nil, nil
	}
	number := payload.Number
	if number <= 0 {
		number = fallbackNumber
	}
	if number <= 0 {
		return nil, &gitforge.APIError{StatusCode: http.StatusBadGateway, Code: "response", Message: "Git forge status missing valid change request number"}
	}
	state := strings.ToLower(strings.TrimSpace(payload.State))
	switch state {
	case "open", "draft", "merged", "closed":
	case "":
		state = "open"
	default:
		state = "open"
	}
	checks := make([]model.PRCheckItem, 0, len(payload.Checks))
	for _, chk := range payload.Checks {
		name := strings.TrimSpace(chk.Name)
		if name == "" {
			continue
		}
		st := strings.ToLower(strings.TrimSpace(chk.Status))
		switch st {
		case "pending", "running", "passed", "failed", "neutral":
		default:
			st = "neutral"
		}
		var ops []model.PRCheckOperation
		if len(chk.Operations) > 0 {
			ops = make([]model.PRCheckOperation, 0, min(len(chk.Operations), maxGitForgeCheckOperations))
			seenOps := map[string]bool{}
			for _, op := range chk.Operations {
				if len(ops) >= maxGitForgeCheckOperations {
					break
				}
				opID := strings.TrimSpace(op.ID)
				opLabel := clipSingleLineRunes(op.Label, maxGitForgeOpLabelRunes)
				if opID == "" || opLabel == "" || strings.ContainsAny(opID, "\x00\r\n") || seenOps[opID] {
					continue
				}
				seenOps[opID] = true
				ops = append(ops, model.PRCheckOperation{
					ID:          opID,
					Label:       opLabel,
					Description: clipSingleLineRunes(op.Description, maxGitForgeOpDescriptionRune),
				})
			}
		}
		checks = append(checks, model.PRCheckItem{
			Name:       name,
			Status:     st,
			URL:        gitforge.SanitizeWebURL(chk.URL),
			JobID:      strings.TrimSpace(chk.JobID),
			Summary:    strings.TrimSpace(chk.Summary),
			Operations: ops,
		})
	}
	comments := make([]model.PRReviewComment, 0, len(payload.UnresolvedComments))
	for _, cm := range payload.UnresolvedComments {
		body := strings.TrimSpace(cm.Body)
		if body == "" {
			continue
		}
		comments = append(comments, model.PRReviewComment{
			ID:        strings.TrimSpace(cm.ID),
			Author:    strings.TrimSpace(cm.Author),
			Path:      strings.TrimSpace(cm.Path),
			Line:      cm.Line,
			Body:      body,
			URL:       gitforge.SanitizeWebURL(cm.URL),
			CommitSHA: strings.TrimSpace(cm.CommitSHA),
			CreatedAt: strings.TrimSpace(cm.CreatedAt),
			Resolved:  cm.Resolved,
		})
	}
	return &gitforge.Status{
		Ref: gitforge.Ref{
			Provider: s.ProviderID(),
			Host:     host,
			Repo:     repo,
			Number:   number,
		},
		URL:                gitforge.SanitizeWebURL(payload.URL),
		Title:              strings.TrimSpace(payload.Title),
		Branch:             strings.TrimSpace(payload.Branch),
		BaseBranch:         strings.TrimSpace(payload.BaseBranch),
		HeadSHA:            strings.TrimSpace(payload.HeadSHA),
		State:              state,
		Mergeable:          payload.Mergeable,
		HasConflicts:       payload.HasConflicts,
		MergeStatus:        strings.TrimSpace(payload.MergeStatus),
		Approved:           payload.Approved,
		Checks:             checks,
		FailedLogExcerpt:   gitforge.TailLogExcerpt(payload.FailedLogExcerpt),
		UnresolvedComments: comments,
		UpdatedAt:          strings.TrimSpace(payload.UpdatedAt),
	}, nil
}

func clipSingleLineRunes(s string, maxRunes int) string {
	s = strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ", "\x00", "").Replace(s))
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	count := 0
	for i := range s {
		if count == maxRunes-1 {
			return strings.TrimSpace(s[:i]) + "…"
		}
		count++
	}
	return s
}

func (s StdioGitForge) FindOpenByBranch(ctx context.Context, host, repo, branch string) (*gitforge.Status, error) {
	if err := gitforge.ValidateHost(host); err != nil {
		return nil, &gitforge.APIError{StatusCode: http.StatusBadRequest, Code: "response", Message: err.Error(), Permanent: true}
	}
	if err := gitforge.ValidateRepo(s.ProviderID(), repo); err != nil {
		return nil, &gitforge.APIError{StatusCode: http.StatusBadRequest, Code: "response", Message: err.Error(), Permanent: true}
	}
	var res gitForgeStatusResponse
	if err := s.run(ctx, gitForgeStdioRequest{
		Action: "find_open_by_branch",
		Host:   host,
		Repo:   repo,
		Branch: branch,
	}, &res); err != nil {
		return nil, err
	}
	if res.Status == nil {
		return nil, nil
	}
	return s.normalizeStatus(host, repo, 0, res.Status)
}

func (s StdioGitForge) GetStatus(ctx context.Context, ref gitforge.Ref) (*gitforge.Status, error) {
	if err := gitforge.ValidateHost(ref.Host); err != nil {
		return nil, &gitforge.APIError{StatusCode: http.StatusBadRequest, Code: "response", Message: err.Error(), Permanent: true}
	}
	if err := gitforge.ValidateRepo(s.ProviderID(), ref.Repo); err != nil {
		return nil, &gitforge.APIError{StatusCode: http.StatusBadRequest, Code: "response", Message: err.Error(), Permanent: true}
	}
	if ref.Number <= 0 {
		return nil, &gitforge.APIError{StatusCode: http.StatusBadRequest, Code: "response", Message: "Change request number must be positive", Permanent: true}
	}
	var res gitForgeStatusResponse
	if err := s.run(ctx, gitForgeStdioRequest{
		Action: "get_status",
		Host:   ref.Host,
		Repo:   ref.Repo,
		Number: ref.Number,
	}, &res); err != nil {
		return nil, err
	}
	if res.Status == nil {
		return nil, &gitforge.APIError{StatusCode: http.StatusNotFound, Code: "not_found", Message: "Change request not found", Permanent: true}
	}
	return s.normalizeStatus(ref.Host, ref.Repo, ref.Number, res.Status)
}

func (s StdioGitForge) OperateCheck(ctx context.Context, ref gitforge.Ref, checkRunID, operationID string) (GitForgeCheckOperationResult, error) {
	if err := gitforge.ValidateHost(ref.Host); err != nil {
		return GitForgeCheckOperationResult{}, &gitforge.APIError{StatusCode: http.StatusBadRequest, Code: "response", Message: err.Error(), Permanent: true}
	}
	if err := gitforge.ValidateRepo(s.ProviderID(), ref.Repo); err != nil {
		return GitForgeCheckOperationResult{}, &gitforge.APIError{StatusCode: http.StatusBadRequest, Code: "response", Message: err.Error(), Permanent: true}
	}
	if ref.Number <= 0 {
		return GitForgeCheckOperationResult{}, &gitforge.APIError{StatusCode: http.StatusBadRequest, Code: "response", Message: "Change request number must be positive", Permanent: true}
	}
	checkRunID = strings.TrimSpace(checkRunID)
	operationID = strings.TrimSpace(operationID)
	if checkRunID == "" || operationID == "" {
		return GitForgeCheckOperationResult{}, &gitforge.APIError{StatusCode: http.StatusBadRequest, Code: "response", Message: "checkRunId and operationId are required", Permanent: true}
	}
	var res GitForgeCheckOperationResult
	if err := s.run(ctx, gitForgeStdioRequest{
		Action:      "operate_check",
		Host:        ref.Host,
		Repo:        ref.Repo,
		Number:      ref.Number,
		CheckRunID:  checkRunID,
		OperationID: operationID,
	}, &res); err != nil {
		return GitForgeCheckOperationResult{}, err
	}
	res.Message = strings.TrimSpace(res.Message)
	if !res.OK {
		msg := res.Message
		if msg == "" {
			msg = "Check operation failed"
		}
		return res, &gitforge.APIError{StatusCode: http.StatusBadGateway, Code: "response", Message: msg}
	}
	return res, nil
}
