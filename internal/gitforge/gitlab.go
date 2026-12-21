package gitforge

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"lever/internal/model"
)

// GitLabClient queries read-only Merge Request, Pipeline jobs, failed job logs,
// and unresolved discussions from gitlab.com or self-hosted GitLab instances.
type GitLabClient struct {
	HTTPClient   *http.Client
	BaseURL      string // optional override for testing
	TokenResolve func(ctx context.Context, host string) string
}

func NewGitLabClient(httpClient *http.Client) *GitLabClient {
	if httpClient == nil {
		httpClient = defaultHTTPClient()
	}
	return &GitLabClient{
		HTTPClient:   httpClient,
		TokenResolve: resolveGitLabToken,
	}
}

// resolveGitLabToken checks host-scoped GITLAB_TOKEN / GL_TOKEN and falls back
// to reading the per-host token configured in glab's local config.yml.
func resolveGitLabToken(_ context.Context, host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		h = "gitlab.com"
	}
	if ValidateHost(h) != nil {
		return ""
	}
	envHost := normalizeEnvHost(os.Getenv("GITLAB_HOST"))
	if envHost == "" {
		envHost = "gitlab.com"
	}
	if strings.EqualFold(h, envHost) {
		for _, key := range []string{"GITLAB_TOKEN", "GL_TOKEN"} {
			if tok := strings.TrimSpace(os.Getenv(key)); tok != "" {
				return tok
			}
		}
	}
	return readGlabHostToken(h)
}

func readGlabHostToken(host string) string {
	candidates := []string{}
	seen := make(map[string]struct{})
	addCandidate := func(p string) {
		if p == "" {
			return
		}
		if _, dup := seen[p]; dup {
			return
		}
		seen[p] = struct{}{}
		candidates = append(candidates, p)
	}
	if cfgDir := strings.TrimSpace(os.Getenv("GLAB_CONFIG_DIR")); cfgDir != "" {
		addCandidate(filepath.Join(cfgDir, "config.yml"))
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		addCandidate(filepath.Join(xdg, "glab-cli", "config.yml"))
	}
	if userCfg, err := os.UserConfigDir(); err == nil && userCfg != "" {
		addCandidate(filepath.Join(userCfg, "glab-cli", "config.yml"))
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		addCandidate(filepath.Join(home, ".config", "glab-cli", "config.yml"))
		addCandidate(filepath.Join(home, "Library", "Application Support", "glab-cli", "config.yml"))
	}
	targetHost := strings.ToLower(strings.TrimSpace(host))
	for _, path := range candidates {
		if tok := parseGlabConfigToken(path, targetHost); tok != "" {
			return tok
		}
	}
	return ""
}

// parseGlabConfigToken extracts hosts.<host>.token from a glab config.yml file
// without pulling an extra YAML dependency.
func parseGlabConfigToken(path, targetHost string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	inHosts := false
	inTarget := false
	hostIndent := -1
	for sc.Scan() {
		raw := sc.Text()
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(raw) - len(strings.TrimLeft(raw, " "))
		if indent == 0 {
			inHosts = trimmed == "hosts:"
			inTarget = false
			hostIndent = -1
			continue
		}
		if !inHosts {
			continue
		}
		if strings.HasSuffix(trimmed, ":") && (hostIndent == -1 || indent <= hostIndent) {
			key := strings.ToLower(strings.Trim(strings.TrimSuffix(trimmed, ":"), `"' `))
			hostIndent = indent
			inTarget = key == targetHost
			continue
		}
		if inTarget && indent > hostIndent {
			if k, v, ok := strings.Cut(trimmed, ":"); ok && strings.TrimSpace(k) == "token" {
				val := strings.Trim(strings.TrimSpace(v), `"'`)
				if val != "" {
					return val
				}
			}
		}
	}
	return ""
}

func (c *GitLabClient) apiBase(host string) string {
	if c.BaseURL != "" {
		return strings.TrimRight(c.BaseURL, "/")
	}
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		h = "gitlab.com"
	}
	return "https://" + h + "/api/v4"
}

func (c *GitLabClient) token(ctx context.Context, host string) string {
	if c.TokenResolve != nil {
		return c.TokenResolve(ctx, host)
	}
	return resolveGitLabToken(ctx, host)
}

func (c *GitLabClient) getJSON(ctx context.Context, host, endpoint string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return &APIError{Code: "response", Message: "Invalid GitLab API URL"}
	}
	req.Header.Set("Accept", "application/json")
	if tok := c.token(ctx, host); tok != "" {
		req.Header.Set("PRIVATE-TOKEN", tok)
	}
	res, err := c.HTTPClient.Do(req)
	if err != nil {
		return &APIError{Code: "offline", Message: "Could not connect to GitLab"}
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return parseGitLabHTTPError(res)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(into); err != nil {
		return &APIError{Code: "response", Message: "GitLab returned an invalid JSON response"}
	}
	return nil
}

func (c *GitLabClient) getText(ctx context.Context, host, endpoint string, maxBytes int64) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	if tok := c.token(ctx, host); tok != "" {
		req.Header.Set("PRIVATE-TOKEN", tok)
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

func parseGitLabHTTPError(res *http.Response) *APIError {
	switch res.StatusCode {
	case http.StatusTooManyRequests:
		waitUntil := time.Now().Add(2 * time.Minute)
		if retry := res.Header.Get("Retry-After"); retry != "" {
			if sec, err := strconv.Atoi(retry); err == nil {
				waitUntil = time.Now().Add(time.Duration(sec) * time.Second)
			}
		}
		return &APIError{StatusCode: 429, Code: "rate_limit", Message: "GitLab API rate limit reached", RetryAt: waitUntil}
	case http.StatusUnauthorized:
		return &APIError{StatusCode: 401, Code: "auth", Message: "GitLab authentication required; configure glab auth login or GITLAB_TOKEN", Permanent: true}
	case http.StatusForbidden:
		return &APIError{StatusCode: 403, Code: "auth", Message: "GitLab denied access; check token scope (read_api)", Permanent: true}
	case http.StatusNotFound, http.StatusGone:
		return &APIError{StatusCode: res.StatusCode, Code: "not_found", Message: "GitLab project or merge request not found", Permanent: true}
	default:
		return &APIError{StatusCode: res.StatusCode, Code: "response", Message: fmt.Sprintf("GitLab API error (HTTP %d)", res.StatusCode)}
	}
}

type glMergeRequest struct {
	IID                 int    `json:"iid"`
	Title               string `json:"title"`
	WebURL              string `json:"web_url"`
	State               string `json:"state"`
	Draft               bool   `json:"draft"`
	WorkInProgress      bool   `json:"work_in_progress"`
	SourceBranch        string `json:"source_branch"`
	TargetBranch        string `json:"target_branch"`
	SHA                 string `json:"sha"`
	HasConflicts        bool   `json:"has_conflicts"`
	MergeStatus         string `json:"merge_status"`
	DetailedMergeStatus string `json:"detailed_merge_status"`
	UpdatedAt           string `json:"updated_at"`
	DiffRefs            *struct {
		HeadSHA string `json:"head_sha"`
	} `json:"diff_refs"`
	HeadPipeline *struct {
		ID     int64  `json:"id"`
		SHA    string `json:"sha"`
		Ref    string `json:"ref"`
		Source string `json:"source"`
		Status string `json:"status"`
		WebURL string `json:"web_url"`
	} `json:"head_pipeline"`
}

func (c *GitLabClient) FindOpenByBranch(ctx context.Context, host, repo, branch string) (*Status, error) {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		host = "gitlab.com"
	}
	if err := ValidateHost(host); err != nil {
		return nil, &APIError{Code: "response", Message: err.Error(), Permanent: true}
	}
	if err := ValidateRepo(ProviderGitLab, repo); err != nil {
		return nil, &APIError{Code: "response", Message: err.Error(), Permanent: true}
	}
	if strings.TrimSpace(branch) == "" {
		return nil, nil
	}
	base := c.apiBase(host)
	project := url.PathEscape(repo)
	q := url.Values{"state": {"opened"}, "source_branch": {branch}, "per_page": {"5"}}
	var mrs []glMergeRequest
	if err := c.getJSON(ctx, host, fmt.Sprintf("%s/projects/%s/merge_requests?%s", base, project, q.Encode()), &mrs); err != nil {
		return nil, err
	}
	if len(mrs) == 0 {
		return nil, nil
	}
	return c.GetStatus(ctx, Ref{Provider: ProviderGitLab, Host: host, Repo: repo, Number: mrs[0].IID})
}

func (c *GitLabClient) GetStatus(ctx context.Context, ref Ref) (*Status, error) {
	ref.Host = strings.ToLower(strings.TrimSpace(ref.Host))
	if ref.Host == "" {
		ref.Host = "gitlab.com"
	}
	if err := ValidateHost(ref.Host); err != nil {
		return nil, &APIError{Code: "response", Message: err.Error(), Permanent: true}
	}
	if err := ValidateRepo(ProviderGitLab, ref.Repo); err != nil {
		return nil, &APIError{Code: "response", Message: err.Error(), Permanent: true}
	}
	if ref.Number <= 0 {
		return nil, &APIError{Code: "response", Message: "Merge request number must be positive", Permanent: true}
	}
	base := c.apiBase(ref.Host)
	project := url.PathEscape(ref.Repo)
	var mr glMergeRequest
	if err := c.getJSON(ctx, ref.Host, fmt.Sprintf("%s/projects/%s/merge_requests/%d", base, project, ref.Number), &mr); err != nil {
		return nil, err
	}

	state := "open"
	switch strings.ToLower(mr.State) {
	case "merged":
		state = "merged"
	case "closed":
		state = "closed"
	default:
		if mr.Draft || mr.WorkInProgress {
			state = "draft"
		}
	}

	headSHA := mr.SHA
	if mr.DiffRefs != nil && strings.TrimSpace(mr.DiffRefs.HeadSHA) != "" {
		headSHA = strings.TrimSpace(mr.DiffRefs.HeadSHA)
	}
	mergeStatus := mr.DetailedMergeStatus
	if mergeStatus == "" {
		mergeStatus = mr.MergeStatus
	}
	hasConflicts := mr.HasConflicts || strings.EqualFold(mergeStatus, "conflict")
	mergeable := false
	if state == "open" && !hasConflicts {
		if mr.DetailedMergeStatus != "" {
			mergeable = strings.EqualFold(mr.DetailedMergeStatus, "mergeable")
		} else if mr.MergeStatus != "" {
			mergeable = strings.EqualFold(mr.MergeStatus, "can_be_merged")
		}
	}
	safeMRURL := sanitizeWebURL(mr.WebURL)

	status := &Status{
		Ref:          Ref{Provider: ProviderGitLab, Host: ref.Host, Repo: ref.Repo, Number: mr.IID},
		URL:          safeMRURL,
		Title:        mr.Title,
		Branch:       mr.SourceBranch,
		BaseBranch:   mr.TargetBranch,
		HeadSHA:      headSHA,
		State:        state,
		Mergeable:    mergeable,
		HasConflicts: hasConflicts,
		MergeStatus:  mergeStatus,
		UpdatedAt:    mr.UpdatedAt,
	}

	if state == "merged" || state == "closed" {
		return status, nil
	}

	// 1. Head Pipeline Jobs bound to current HeadSHA or Merged Results Pipeline.
	var firstFailedJobID int64
	pipelineMatchesHead := mr.HeadPipeline != nil && mr.HeadPipeline.ID > 0 &&
		(mr.HeadPipeline.SHA == "" || headSHA == "" || mr.HeadPipeline.SHA == headSHA ||
			strings.HasSuffix(mr.HeadPipeline.Ref, "/merge") ||
			strings.EqualFold(mr.HeadPipeline.Source, "merge_request_event"))
	if pipelineMatchesHead {
		var jobs []struct {
			ID           int64  `json:"id"`
			Name         string `json:"name"`
			Stage        string `json:"stage"`
			Status       string `json:"status"`
			AllowFailure bool   `json:"allow_failure"`
			WebURL       string `json:"web_url"`
		}
		jobsErr := c.getJSON(ctx, ref.Host, fmt.Sprintf("%s/projects/%s/pipelines/%d/jobs?per_page=100", base, project, mr.HeadPipeline.ID), &jobs)
		if jobsErr != nil {
			if shouldPropagateSubError(jobsErr) {
				return nil, jobsErr
			}
		}
		if jobsErr == nil && len(jobs) > 0 {
			// GitLab may return jobs newest-first or oldest-first; keep the highest job.ID per job name.
			latestIdx := make(map[string]int, len(jobs))
			latestID := make(map[string]int64, len(jobs))
			for _, job := range jobs {
				label := job.Name
				if job.Stage != "" {
					label = job.Stage + " / " + job.Name
				}
				st := mapGitLabJobStatus(job.Status)
				if st == "failed" && job.AllowFailure {
					st = "neutral"
				}
				item := model.PRCheckItem{
					Name:   label,
					Status: st,
					URL:    sanitizeWebURL(job.WebURL),
					JobID:  strconv.FormatInt(job.ID, 10),
				}
				if idx, exists := latestIdx[label]; exists {
					if job.ID > latestID[label] {
						status.Checks[idx] = item
						latestID[label] = job.ID
					}
				} else {
					latestIdx[label] = len(status.Checks)
					latestID[label] = job.ID
					status.Checks = append(status.Checks, item)
				}
			}
			for _, chk := range status.Checks {
				if chk.Status == "failed" && chk.JobID != "" {
					if id, err := strconv.ParseInt(chk.JobID, 10, 64); err == nil && id > 0 {
						firstFailedJobID = id
						break
					}
				}
			}
		} else {
			status.Checks = append(status.Checks, model.PRCheckItem{
				Name:   fmt.Sprintf("Pipeline #%d", mr.HeadPipeline.ID),
				Status: mapGitLabJobStatus(mr.HeadPipeline.Status),
				URL:    sanitizeWebURL(mr.HeadPipeline.WebURL),
			})
		}
	}

	if firstFailedJobID > 0 {
		if rawLog, err := c.getText(ctx, ref.Host, fmt.Sprintf("%s/projects/%s/jobs/%d/trace", base, project, firstFailedJobID), 512<<10); err == nil {
			status.FailedLogExcerpt = tailLogExcerpt(rawLog, maxFailedLogExcerptBytes)
		}
	}

	// 2. Unresolved resolvable discussions.
	var discussions []struct {
		ID    string `json:"id"`
		Notes []struct {
			ID         int64  `json:"id"`
			Body       string `json:"body"`
			System     bool   `json:"system"`
			Resolvable bool   `json:"resolvable"`
			Resolved   bool   `json:"resolved"`
			CreatedAt  string `json:"created_at"`
			Author     struct {
				Username string `json:"username"`
			} `json:"author"`
			Position *struct {
				NewPath string `json:"new_path"`
				NewLine int    `json:"new_line"`
				HeadSHA string `json:"head_sha"`
			} `json:"position"`
		} `json:"notes"`
	}
	if err := c.getJSON(ctx, ref.Host, fmt.Sprintf("%s/projects/%s/merge_requests/%d/discussions?per_page=100", base, project, mr.IID), &discussions); err != nil {
		if shouldPropagateSubError(err) {
			return nil, err
		}
	} else {
		for _, disc := range discussions {
			for _, note := range disc.Notes {
				if note.System || !note.Resolvable || note.Resolved || strings.TrimSpace(note.Body) == "" {
					continue
				}
				var path, sha string
				var line int
				if note.Position != nil {
					path = note.Position.NewPath
					line = note.Position.NewLine
					sha = note.Position.HeadSHA
				}
				noteURL := ""
				if safeMRURL != "" {
					noteURL = fmt.Sprintf("%s#note_%d", safeMRURL, note.ID)
				}
				status.UnresolvedComments = append(status.UnresolvedComments, model.PRReviewComment{
					ID:        fmt.Sprintf("disc-%s-%d", disc.ID, note.ID),
					Author:    note.Author.Username,
					Path:      path,
					Line:      line,
					Body:      strings.TrimSpace(note.Body),
					URL:       noteURL,
					CommitSHA: sha,
					CreatedAt: note.CreatedAt,
				})
				break // surface the opening comment of each unresolved thread
			}
		}
	}

	// 3. Approvals (best-effort; some CE tiers omit this endpoint).
	var approvals struct {
		Approved   bool `json:"approved"`
		ApprovedBy []struct {
			User struct {
				Username string `json:"username"`
			} `json:"user"`
		} `json:"approved_by"`
	}
	if err := c.getJSON(ctx, ref.Host, fmt.Sprintf("%s/projects/%s/merge_requests/%d/approvals", base, project, mr.IID), &approvals); err == nil {
		status.Approved = approvals.Approved || len(approvals.ApprovedBy) > 0
	}

	return status, nil
}

func mapGitLabJobStatus(status string) string {
	switch strings.ToLower(status) {
	case "success":
		return "passed"
	case "failed":
		return "failed"
	case "running":
		return "running"
	case "pending", "created", "waiting_for_resource", "preparing", "scheduled":
		return "pending"
	default:
		return "neutral"
	}
}
