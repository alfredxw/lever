package gitforge

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"lever/internal/model"
)

const (
	ProviderGitHub = "github"
	ProviderGitLab = "gitlab"

	maxFailedLogExcerptBytes = 4096
)

// Ref uniquely identifies a GitHub Pull Request or GitLab Merge Request.
type Ref struct {
	Provider string // "github" | "gitlab"
	Host     string // e.g. "github.com", "gitlab.com", "gitlab.corp.internal"
	Repo     string // e.g. "owner/repo" or "group/subgroup/project"
	Number   int
}

// Status is the unified, read-only delivery state snapshot of a PR or MR at its
// concrete HeadSHA.
type Status struct {
	Ref                Ref
	URL                string
	Title              string
	Branch             string
	BaseBranch         string
	HeadSHA            string
	State              string // "open" | "draft" | "merged" | "closed"
	Mergeable          bool
	HasConflicts       bool
	MergeStatus        string
	Approved           bool
	Checks             []model.PRCheckItem
	FailedLogExcerpt   string
	UnresolvedComments []model.PRReviewComment
	UpdatedAt          string
}

// APIError captures structured upstream forge errors including rate-limit
// backoff and permanent access failures.
type APIError struct {
	StatusCode int
	Code       string // "auth" | "not_found" | "rate_limit" | "offline" | "response"
	Message    string
	RetryAt    time.Time
	Permanent  bool
}

func (e *APIError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("forge api error (%s, status %d)", e.Code, e.StatusCode)
}

// IsPermanentError reports whether retrying without user intervention will not succeed.
func IsPermanentError(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Permanent
}

// RateLimitRetryAt extracts a RetryAt deadline if err is a rate-limit error.
func RateLimitRetryAt(err error) (time.Time, bool) {
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.Code == "rate_limit" && !apiErr.RetryAt.IsZero() {
		return apiErr.RetryAt, true
	}
	return time.Time{}, false
}

// ValidateHost validates a Git forge host ("hostname" or "hostname:port")
// against URL/path/flag injection and invalid hostnames.
func ValidateHost(host string) error {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		return errors.New("git forge host is required")
	}
	if strings.HasPrefix(h, "-") {
		return fmt.Errorf("invalid git forge host %q", host)
	}
	for _, r := range h {
		if r <= 0x20 || r == 0x7f || strings.ContainsRune(`/?#@\`, r) {
			return fmt.Errorf("invalid git forge host %q", host)
		}
	}

	hostname := h
	if strings.Contains(h, ":") {
		parsedHost, portStr, err := net.SplitHostPort(h)
		if err != nil || parsedHost == "" || portStr == "" {
			return fmt.Errorf("invalid git forge host %q", host)
		}
		for i := 0; i < len(portStr); i++ {
			if portStr[i] < '0' || portStr[i] > '9' {
				return fmt.Errorf("invalid git forge port in host %q", host)
			}
		}
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 1 || port > 65535 {
			return fmt.Errorf("invalid git forge port in host %q", host)
		}
		hostname = parsedHost
	}

	if strings.HasPrefix(hostname, "-") || strings.HasPrefix(hostname, ".") || strings.HasSuffix(hostname, ".") || strings.Contains(hostname, "..") {
		return fmt.Errorf("invalid git forge host %q", host)
	}
	if net.ParseIP(hostname) == nil {
		if len(hostname) > 253 {
			return fmt.Errorf("invalid git forge host %q", host)
		}
		if hostname != "localhost" && !strings.Contains(hostname, ".") {
			return fmt.Errorf("invalid git forge host %q", host)
		}
		for _, label := range strings.Split(hostname, ".") {
			if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
				return fmt.Errorf("invalid git forge host %q", host)
			}
			for i := 0; i < len(label); i++ {
				ch := label[i]
				if !((ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '-') {
					return fmt.Errorf("invalid git forge host %q", host)
				}
			}
		}
	}

	u, err := url.Parse("https://" + h)
	if err != nil || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("invalid git forge host %q", host)
	}
	return nil
}

// ValidateRepo validates a repository path ("owner/repo" for GitHub, or
// "group/[subgroup/...]project" for GitLab).
func ValidateRepo(provider, repo string) error {
	r := strings.TrimSpace(repo)
	if r == "" || r != repo {
		return errors.New("repository path is required")
	}
	if strings.HasPrefix(r, "-") || strings.HasPrefix(r, "/") || strings.HasSuffix(r, "/") {
		return fmt.Errorf("invalid repository path %q", repo)
	}
	for _, ch := range r {
		if ch <= 0x20 || ch == 0x7f || strings.ContainsRune(`?#@\`, ch) {
			return fmt.Errorf("invalid repository path %q", repo)
		}
	}
	segs := strings.Split(r, "/")
	if len(segs) < 2 {
		return fmt.Errorf("invalid repository path %q", repo)
	}
	if strings.EqualFold(strings.TrimSpace(provider), ProviderGitHub) && len(segs) != 2 {
		return fmt.Errorf("GitHub repository must be owner/repo (got %q)", repo)
	}
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." || strings.Contains(seg, "..") {
			return fmt.Errorf("invalid repository path %q", repo)
		}
	}
	return nil
}

func normalizeEnvHost(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" {
		return ""
	}
	if strings.Contains(v, "://") {
		u, err := url.Parse(v)
		if err != nil || u.Hostname() == "" {
			return ""
		}
		h := strings.ToLower(u.Hostname())
		p := u.Port()
		scheme := strings.ToLower(u.Scheme)
		if p != "" && !((scheme == "https" && p == "443") || (scheme == "http" && p == "80")) {
			if strings.Contains(h, ":") {
				return "[" + h + "]:" + p
			}
			return h + ":" + p
		}
		return h
	}
	return strings.ToLower(strings.TrimRight(v, "/"))
}

// SanitizeWebURL allows only single-line http(s) URLs with a non-empty host.
func SanitizeWebURL(raw string) string {
	return sanitizeWebURL(raw)
}

// TailLogExcerpt strips ANSI sequences and returns the trailing 4 KiB of log text.
func TailLogExcerpt(raw string) string {
	return tailLogExcerpt(raw, maxFailedLogExcerptBytes)
}

func sanitizeWebURL(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" || strings.ContainsAny(v, "\r\n\x00") {
		return ""
	}
	u, err := url.Parse(v)
	if err != nil {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Host == "" {
		return ""
	}
	return v
}

func shouldPropagateSubError(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Code {
		case "auth", "rate_limit", "offline":
			return true
		}
		return apiErr.StatusCode >= 500
	}
	return true
}

func urlEffectivePort(u *url.URL) string {
	if u == nil {
		return ""
	}
	if p := u.Port(); p != "" {
		return p
	}
	switch strings.ToLower(u.Scheme) {
	case "http":
		return "80"
	case "https":
		return "443"
	default:
		return ""
	}
}

func sameURLOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	return strings.EqualFold(a.Scheme, b.Scheme) &&
		strings.EqualFold(a.Hostname(), b.Hostname()) &&
		urlEffectivePort(a) == urlEffectivePort(b)
}

// Client abstracts read-only PR/MR status inspection across GitHub and GitLab.
type Client interface {
	FindOpenByBranch(ctx context.Context, provider, host, repo, branch string) (*Status, error)
	GetStatus(ctx context.Context, ref Ref) (*Status, error)
}

// MultiClient dispatches requests to GitHubClient and GitLabClient.
type MultiClient struct {
	GitHub *GitHubClient
	GitLab *GitLabClient
}

func NewDefaultClient() *MultiClient {
	return &MultiClient{
		GitHub: NewGitHubClient(nil),
		GitLab: NewGitLabClient(nil),
	}
}

func (c *MultiClient) FindOpenByBranch(ctx context.Context, provider, host, repo, branch string) (*Status, error) {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case ProviderGitHub:
		return c.GitHub.FindOpenByBranch(ctx, host, repo, branch)
	case ProviderGitLab:
		return c.GitLab.FindOpenByBranch(ctx, host, repo, branch)
	default:
		return nil, &APIError{Code: "response", Message: fmt.Sprintf("Unsupported git forge provider %q", provider), Permanent: true}
	}
}

func (c *MultiClient) GetStatus(ctx context.Context, ref Ref) (*Status, error) {
	switch strings.ToLower(strings.TrimSpace(ref.Provider)) {
	case ProviderGitHub:
		return c.GitHub.GetStatus(ctx, ref)
	case ProviderGitLab:
		return c.GitLab.GetStatus(ctx, ref)
	default:
		return nil, &APIError{Code: "response", Message: fmt.Sprintf("Unsupported git forge provider %q", ref.Provider), Permanent: true}
	}
}

func defaultHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 20 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			for _, prev := range via {
				if strings.EqualFold(prev.URL.Scheme, "https") && strings.EqualFold(req.URL.Scheme, "http") {
					return errors.New("refusing redirect downgrade from https to http")
				}
			}
			if len(via) > 0 && (!sameURLOrigin(req.URL, via[0].URL) || !sameURLOrigin(req.URL, via[len(via)-1].URL)) {
				req.Header.Del("Authorization")
				req.Header.Del("PRIVATE-TOKEN")
			}
			return nil
		},
	}
}

func clipTextRunes(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return strings.TrimSpace(s[:i]) + "…"
		}
		count++
	}
	return s
}

func tailLogExcerpt(raw string, maxBytes int) string {
	s := strings.TrimSpace(strings.ReplaceAll(raw, "\r\n", "\n"))
	if s == "" {
		return ""
	}
	// Strip common ANSI escape sequences so logs stay readable in UI cards.
	s = stripANSI(s)
	if len(s) <= maxBytes {
		return s
	}
	cut := len(s) - maxBytes
	if nl := strings.IndexByte(s[cut:], '\n'); nl >= 0 && cut+nl+1 < len(s) {
		cut += nl + 1
	} else {
		for cut < len(s) && !utf8.RuneStart(s[cut]) {
			cut++
		}
	}
	return "…\n" + strings.TrimSpace(s[cut:])
}

func stripANSI(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && !((s[j] >= 'A' && s[j] <= 'Z') || (s[j] >= 'a' && s[j] <= 'z')) {
				j++
			}
			if j < len(s) {
				i = j
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
