package gitforge

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"lever/internal/device"
	"lever/internal/model"
)

// GitHubClient queries read-only Pull Request, CI checks, job logs, and review
// comments from github.com or GitHub Enterprise Server.
type GitHubClient struct {
	HTTPClient   *http.Client
	BaseURL      string // optional override for testing
	TokenResolve func(ctx context.Context, host string) string
}

func NewGitHubClient(httpClient *http.Client) *GitHubClient {
	if httpClient == nil {
		httpClient = defaultHTTPClient()
	}
	return &GitHubClient{
		HTTPClient:   httpClient,
		TokenResolve: resolveGitHubToken,
	}
}

func stripGitHubEnvTokens(env []string) []string {
	out := make([]string, 0, len(env))
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(key) {
		case "GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "GH_HOST":
			continue
		}
		out = append(out, entry)
	}
	return out
}

func resolveGitHubToken(ctx context.Context, host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		h = "github.com"
	}
	if ValidateHost(h) != nil {
		return ""
	}
	if strings.EqualFold(h, "github.com") {
		for _, key := range []string{"GH_TOKEN", "GITHUB_TOKEN"} {
			if token := strings.TrimSpace(os.Getenv(key)); token != "" {
				return token
			}
		}
	} else if ghHost := normalizeEnvHost(os.Getenv("GH_HOST")); ghHost != "" && strings.EqualFold(ghHost, h) {
		if token := strings.TrimSpace(os.Getenv("GH_ENTERPRISE_TOKEN")); token != "" {
			return token
		}
	}
	ghPath, err := exec.LookPath("gh")
	if err != nil {
		ghPath, err = device.Executable("gh")
		if err != nil {
			return ""
		}
	}
	tctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(tctx, ghPath, "auth", "token", "--hostname", h)
	cmd.Env = append(stripGitHubEnvTokens(device.StripControlPlaneEnv(device.Environment())), "GH_PROMPT_DISABLED=1")
	device.HideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func escapeGitHubRepo(repo string) (owner, escaped string, err error) {
	if err := ValidateRepo(ProviderGitHub, repo); err != nil {
		return "", "", err
	}
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || owner == "" || name == "" {
		return "", "", fmt.Errorf("invalid GitHub repository %q", repo)
	}
	return owner, url.PathEscape(owner) + "/" + url.PathEscape(name), nil
}

func (c *GitHubClient) apiBase(host string) string {
	if c.BaseURL != "" {
		return strings.TrimRight(c.BaseURL, "/")
	}
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" || h == "github.com" {
		return "https://api.github.com"
	}
	return "https://" + h + "/api/v3"
}

func (c *GitHubClient) token(ctx context.Context, host string) string {
	if c.TokenResolve != nil {
		return c.TokenResolve(ctx, host)
	}
	return resolveGitHubToken(ctx, host)
}

func (c *GitHubClient) getJSON(ctx context.Context, host, endpoint string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return &APIError{Code: "response", Message: "Invalid GitHub API URL"}
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if tok := c.token(ctx, host); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	res, err := c.HTTPClient.Do(req)
	if err != nil {
		return &APIError{Code: "offline", Message: "Could not connect to GitHub"}
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return parseGitHubHTTPError(res)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(into); err != nil {
		return &APIError{Code: "response", Message: "GitHub returned an invalid JSON response"}
	}
	return nil
}

func (c *GitHubClient) getText(ctx context.Context, host, endpoint string, maxBytes int64) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if tok := c.token(ctx, host); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	res, err := c.HTTPClient.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("status %d", res.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxBytes))
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func parseGitHubHTTPError(res *http.Response) *APIError {
	switch res.StatusCode {
	case http.StatusTooManyRequests, http.StatusForbidden:
		retry := res.Header.Get("Retry-After")
		limited := res.StatusCode == http.StatusTooManyRequests || retry != "" || res.Header.Get("X-RateLimit-Remaining") == "0"
		if !limited {
			body, _ := io.ReadAll(io.LimitReader(res.Body, 2048))
			limited = strings.Contains(strings.ToLower(string(body)), "rate limit")
		}
		if limited {
			waitUntil, _ := http.ParseTime(retry)
			if seconds, err := strconv.Atoi(retry); err == nil {
				waitUntil = time.Now().Add(time.Duration(seconds) * time.Second)
			}
			if res.Header.Get("X-RateLimit-Remaining") == "0" {
				if sec, err := strconv.ParseInt(res.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil && time.Unix(sec, 0).After(waitUntil) {
					waitUntil = time.Unix(sec, 0)
				}
			}
			if waitUntil.IsZero() {
				waitUntil = time.Now().Add(2 * time.Minute)
			}
			return &APIError{StatusCode: 429, Code: "rate_limit", Message: "GitHub API rate limit reached", RetryAt: waitUntil}
		}
		return &APIError{StatusCode: res.StatusCode, Code: "auth", Message: "GitHub denied access; check gh CLI sign-in or token permissions", Permanent: true}
	case http.StatusUnauthorized:
		return &APIError{StatusCode: 401, Code: "auth", Message: "GitHub authentication required; sign in via gh auth login or GH_TOKEN", Permanent: true}
	case http.StatusNotFound, http.StatusGone:
		return &APIError{StatusCode: res.StatusCode, Code: "not_found", Message: "GitHub repository or pull request not found", Permanent: true}
	default:
		return &APIError{StatusCode: res.StatusCode, Code: "response", Message: fmt.Sprintf("GitHub API error (HTTP %d)", res.StatusCode)}
	}
}

type ghPull struct {
	Number         int        `json:"number"`
	Title          string     `json:"title"`
	HTMLURL        string     `json:"html_url"`
	State          string     `json:"state"`
	Draft          bool       `json:"draft"`
	Merged         bool       `json:"merged"`
	MergedAt       *time.Time `json:"merged_at"`
	Mergeable      *bool      `json:"mergeable"`
	MergeableState string     `json:"mergeable_state"`
	UpdatedAt      string     `json:"updated_at"`
	User           struct {
		Login string `json:"login"`
	} `json:"user"`
	Head struct {
		Ref string `json:"ref"`
		SHA string `json:"sha"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
}

func (c *GitHubClient) FindOpenByBranch(ctx context.Context, host, repo, branch string) (*Status, error) {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		host = "github.com"
	}
	if err := ValidateHost(host); err != nil {
		return nil, &APIError{Code: "response", Message: err.Error(), Permanent: true}
	}
	owner, escapedRepo, err := escapeGitHubRepo(repo)
	if err != nil {
		return nil, &APIError{Code: "response", Message: err.Error(), Permanent: true}
	}
	if strings.TrimSpace(branch) == "" {
		return nil, nil
	}
	base := c.apiBase(host)
	q := url.Values{"state": {"open"}, "head": {owner + ":" + branch}, "per_page": {"5"}}
	var pulls []ghPull
	if err := c.getJSON(ctx, host, base+"/repos/"+escapedRepo+"/pulls?"+q.Encode(), &pulls); err != nil {
		return nil, err
	}
	if len(pulls) == 0 {
		// Fallback for fork PRs where head owner differs from base repo owner.
		q2 := url.Values{"state": {"open"}, "per_page": {"30"}}
		var openPulls []ghPull
		if err := c.getJSON(ctx, host, base+"/repos/"+escapedRepo+"/pulls?"+q2.Encode(), &openPulls); err != nil {
			if shouldPropagateSubError(err) {
				return nil, err
			}
		} else {
			for _, pr := range openPulls {
				if pr.Head.Ref == branch {
					pulls = append(pulls, pr)
					break
				}
			}
		}
	}
	if len(pulls) == 0 {
		return nil, nil
	}
	return c.GetStatus(ctx, Ref{Provider: ProviderGitHub, Host: host, Repo: repo, Number: pulls[0].Number})
}

func (c *GitHubClient) GetStatus(ctx context.Context, ref Ref) (*Status, error) {
	ref.Host = strings.ToLower(strings.TrimSpace(ref.Host))
	if ref.Host == "" {
		ref.Host = "github.com"
	}
	if err := ValidateHost(ref.Host); err != nil {
		return nil, &APIError{Code: "response", Message: err.Error(), Permanent: true}
	}
	_, escapedRepo, err := escapeGitHubRepo(ref.Repo)
	if err != nil {
		return nil, &APIError{Code: "response", Message: err.Error(), Permanent: true}
	}
	if ref.Number <= 0 {
		return nil, &APIError{Code: "response", Message: "Pull request number must be positive", Permanent: true}
	}
	base := c.apiBase(ref.Host)
	var pr ghPull
	if err := c.getJSON(ctx, ref.Host, fmt.Sprintf("%s/repos/%s/pulls/%d", base, escapedRepo, ref.Number), &pr); err != nil {
		return nil, err
	}

	state := "open"
	if pr.Merged || pr.MergedAt != nil {
		state = "merged"
	} else if pr.State == "closed" {
		state = "closed"
	} else if pr.Draft {
		state = "draft"
	}

	hasConflicts := strings.EqualFold(pr.MergeableState, "dirty") || (pr.Mergeable != nil && !*pr.Mergeable && strings.EqualFold(pr.MergeableState, "dirty"))
	mergeable := state == "open" && !hasConflicts && (pr.Mergeable == nil || *pr.Mergeable)

	status := &Status{
		Ref:          Ref{Provider: ProviderGitHub, Host: ref.Host, Repo: ref.Repo, Number: pr.Number},
		URL:          sanitizeWebURL(pr.HTMLURL),
		Title:        pr.Title,
		Branch:       pr.Head.Ref,
		BaseBranch:   pr.Base.Ref,
		HeadSHA:      pr.Head.SHA,
		State:        state,
		Mergeable:    mergeable,
		HasConflicts: hasConflicts,
		MergeStatus:  pr.MergeableState,
		UpdatedAt:    pr.UpdatedAt,
	}

	if state == "merged" || state == "closed" || pr.Head.SHA == "" {
		return status, nil
	}

	escapedSHA := url.PathEscape(pr.Head.SHA)

	// 1. Check Runs + Commit Statuses bound strictly to pr.Head.SHA.
	var checkRunsResp struct {
		CheckRuns []struct {
			ID         int64  `json:"id"`
			Name       string `json:"name"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
			HTMLURL    string `json:"html_url"`
			Output     struct {
				Title   string `json:"title"`
				Summary string `json:"summary"`
			} `json:"output"`
		} `json:"check_runs"`
	}
	checkIdxByName := make(map[string]int)
	checkIDByName := make(map[string]int64)
	if err := c.getJSON(ctx, ref.Host, fmt.Sprintf("%s/repos/%s/commits/%s/check-runs?per_page=100", base, escapedRepo, escapedSHA), &checkRunsResp); err != nil {
		if shouldPropagateSubError(err) {
			return nil, err
		}
	} else {
		for _, cr := range checkRunsResp.CheckRuns {
			st := mapGitHubCheckStatus(cr.Status, cr.Conclusion)
			summary := strings.TrimSpace(cr.Output.Title)
			if summary == "" {
				summary = strings.TrimSpace(cr.Output.Summary)
			}
			summary = clipTextRunes(summary, 300)
			jobID := ""
			if cr.ID > 0 {
				jobID = strconv.FormatInt(cr.ID, 10)
			}
			item := model.PRCheckItem{
				Name:    cr.Name,
				Status:  st,
				URL:     sanitizeWebURL(cr.HTMLURL),
				JobID:   jobID,
				Summary: summary,
			}
			if idx, dup := checkIdxByName[cr.Name]; dup {
				if cr.ID >= checkIDByName[cr.Name] {
					status.Checks[idx] = item
					checkIDByName[cr.Name] = cr.ID
				}
				continue
			}
			checkIdxByName[cr.Name] = len(status.Checks)
			checkIDByName[cr.Name] = cr.ID
			status.Checks = append(status.Checks, item)
		}
	}

	var combinedResp struct {
		Statuses []struct {
			Context     string `json:"context"`
			State       string `json:"state"`
			Description string `json:"description"`
			TargetURL   string `json:"target_url"`
		} `json:"statuses"`
	}
	if err := c.getJSON(ctx, ref.Host, fmt.Sprintf("%s/repos/%s/commits/%s/status", base, escapedRepo, escapedSHA), &combinedResp); err != nil {
		if shouldPropagateSubError(err) {
			return nil, err
		}
	} else {
		for _, cs := range combinedResp.Statuses {
			if _, dup := checkIdxByName[cs.Context]; dup {
				continue
			}
			checkIdxByName[cs.Context] = len(status.Checks)
			status.Checks = append(status.Checks, model.PRCheckItem{
				Name:    cs.Context,
				Status:  mapGitHubCommitState(cs.State),
				URL:     sanitizeWebURL(cs.TargetURL),
				Summary: clipTextRunes(cs.Description, 300),
			})
		}
	}

	// Best-effort bounded log excerpt for the first currently failing Actions job.
	var firstFailedJobID int64
	for _, chk := range status.Checks {
		if chk.Status == "failed" && chk.JobID != "" {
			if id, parseErr := strconv.ParseInt(chk.JobID, 10, 64); parseErr == nil && id > 0 {
				firstFailedJobID = id
				break
			}
		}
	}
	if firstFailedJobID > 0 {
		if rawLog, err := c.getText(ctx, ref.Host, fmt.Sprintf("%s/repos/%s/actions/jobs/%d/logs", base, escapedRepo, firstFailedJobID), 512<<10); err == nil {
			status.FailedLogExcerpt = tailLogExcerpt(rawLog, maxFailedLogExcerptBytes)
		}
	}

	// 2. Reviews (latest decision per reviewer + active changes_requested bodies).
	type ghReview struct {
		ID          int64  `json:"id"`
		State       string `json:"state"`
		Body        string `json:"body"`
		CommitID    string `json:"commit_id"`
		HTMLURL     string `json:"html_url"`
		SubmittedAt string `json:"submitted_at"`
		User        struct {
			Login string `json:"login"`
			Type  string `json:"type"`
		} `json:"user"`
	}
	var reviews []ghReview
	for page := 1; page <= 3; page++ {
		var batch []ghReview
		endpoint := fmt.Sprintf("%s/repos/%s/pulls/%d/reviews?per_page=100&page=%d", base, escapedRepo, pr.Number, page)
		if err := c.getJSON(ctx, ref.Host, endpoint, &batch); err != nil {
			if shouldPropagateSubError(err) {
				return nil, err
			}
			break
		}
		reviews = append(reviews, batch...)
		if len(batch) < 100 {
			break
		}
	}
	latestByUser := make(map[string]string)
	for _, rev := range reviews {
		if strings.EqualFold(rev.User.Type, "Bot") {
			continue
		}
		st := strings.ToUpper(rev.State)
		if st == "APPROVED" || st == "CHANGES_REQUESTED" {
			latestByUser[rev.User.Login] = st
		}
	}
	for _, rev := range reviews {
		if strings.EqualFold(rev.User.Type, "Bot") {
			continue
		}
		if strings.ToUpper(rev.State) == "CHANGES_REQUESTED" &&
			latestByUser[rev.User.Login] == "CHANGES_REQUESTED" &&
			strings.TrimSpace(rev.Body) != "" {
			status.UnresolvedComments = append(status.UnresolvedComments, model.PRReviewComment{
				ID:        fmt.Sprintf("review-%d", rev.ID),
				Author:    rev.User.Login,
				Body:      strings.TrimSpace(rev.Body),
				URL:       sanitizeWebURL(rev.HTMLURL),
				CommitSHA: rev.CommitID,
				CreatedAt: rev.SubmittedAt,
			})
		}
	}
	hasApprove, hasChangesReq := false, false
	for _, st := range latestByUser {
		if st == "APPROVED" {
			hasApprove = true
		}
		if st == "CHANGES_REQUESTED" {
			hasChangesReq = true
		}
	}
	status.Approved = hasApprove && !hasChangesReq

	// 3. Inline review comments on active lines (excluding outdated positions, bots, and PR author's own comments).
	type ghComment struct {
		ID           int64  `json:"id"`
		Path         string `json:"path"`
		Line         *int   `json:"line"`
		OriginalLine *int   `json:"original_line"`
		Position     *int   `json:"position"`
		Body         string `json:"body"`
		CommitID     string `json:"commit_id"`
		HTMLURL      string `json:"html_url"`
		CreatedAt    string `json:"created_at"`
		User         struct {
			Login string `json:"login"`
			Type  string `json:"type"`
		} `json:"user"`
	}
	var comments []ghComment
	for page := 1; page <= 3; page++ {
		var batch []ghComment
		endpoint := fmt.Sprintf("%s/repos/%s/pulls/%d/comments?per_page=100&page=%d", base, escapedRepo, pr.Number, page)
		if err := c.getJSON(ctx, ref.Host, endpoint, &batch); err != nil {
			if shouldPropagateSubError(err) {
				return nil, err
			}
			break
		}
		comments = append(comments, batch...)
		if len(batch) < 100 {
			break
		}
	}
	for _, cm := range comments {
		if strings.EqualFold(cm.User.Type, "Bot") || strings.TrimSpace(cm.Body) == "" {
			continue
		}
		if pr.User.Login != "" && strings.EqualFold(cm.User.Login, pr.User.Login) {
			continue
		}
		// Outdated diff comments have position == nil on GitHub REST.
		if cm.Position == nil && cm.CommitID != pr.Head.SHA {
			continue
		}
		line := 0
		if cm.Line != nil {
			line = *cm.Line
		} else if cm.OriginalLine != nil {
			line = *cm.OriginalLine
		}
		status.UnresolvedComments = append(status.UnresolvedComments, model.PRReviewComment{
			ID:        fmt.Sprintf("comment-%d", cm.ID),
			Author:    cm.User.Login,
			Path:      cm.Path,
			Line:      line,
			Body:      strings.TrimSpace(cm.Body),
			URL:       sanitizeWebURL(cm.HTMLURL),
			CommitSHA: cm.CommitID,
			CreatedAt: cm.CreatedAt,
		})
	}

	return status, nil
}

func mapGitHubCheckStatus(status, conclusion string) string {
	switch strings.ToLower(status) {
	case "queued", "waiting", "pending", "requested":
		return "pending"
	case "in_progress":
		return "running"
	case "completed":
		switch strings.ToLower(conclusion) {
		case "success":
			return "passed"
		case "failure", "timed_out", "action_required", "startup_failure":
			return "failed"
		default:
			return "neutral"
		}
	default:
		return "pending"
	}
}

func mapGitHubCommitState(state string) string {
	switch strings.ToLower(state) {
	case "success":
		return "passed"
	case "failure", "error":
		return "failed"
	case "pending":
		return "running"
	default:
		return "neutral"
	}
}
