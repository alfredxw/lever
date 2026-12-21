package model

// PRCheckItem represents a single CI check run / commit status / pipeline job
// on a GitHub PR or GitLab MR.
type PRCheckItem struct {
	Name    string `json:"name"`
	Status  string `json:"status" tstype:"'pending' | 'running' | 'passed' | 'failed' | 'neutral'"`
	URL     string `json:"url,omitempty"`
	JobID   string `json:"jobId,omitempty"`
	Summary string `json:"summary,omitempty"`
}

// PRReviewComment represents an unresolved review comment or discussion thread
// on a GitHub PR or GitLab MR.
type PRReviewComment struct {
	ID        string `json:"id"`
	Author    string `json:"author"`
	Path      string `json:"path,omitempty"`
	Line      int    `json:"line,omitempty"`
	Body      string `json:"body"`
	URL       string `json:"url,omitempty"`
	CommitSHA string `json:"commitSha,omitempty"`
	CreatedAt string `json:"createdAt,omitempty"`
	Resolved  bool   `json:"resolved,omitempty"`
}

// SessionPRBinding links a Lever Session to a GitHub Pull Request or GitLab
// Merge Request at a concrete head commit SHA.
type SessionPRBinding struct {
	Provider            string            `json:"provider" tstype:"'github' | 'gitlab'"`
	Host                string            `json:"host"`
	Repo                string            `json:"repo"`
	Number              int               `json:"number"`
	Title               string            `json:"title,omitempty"`
	URL                 string            `json:"url"`
	Branch              string            `json:"branch,omitempty"`
	BaseBranch          string            `json:"baseBranch,omitempty"`
	HeadSHA             string            `json:"headSha"`
	State               string            `json:"state" tstype:"'open' | 'draft' | 'merged' | 'closed'"`
	Mergeable           bool              `json:"mergeable"`
	HasConflicts        bool              `json:"hasConflicts,omitempty"`
	MergeStatus         string            `json:"mergeStatus,omitempty"`
	Approved            bool              `json:"approved,omitempty"`
	WatchEnabled        bool              `json:"watchEnabled"`
	WatchIntervalSec    int               `json:"watchIntervalSec,omitempty"`
	WatchPausedReason   string            `json:"watchPausedReason,omitempty"`
	ConsecutiveFailures int               `json:"consecutiveFailures,omitempty"`
	Checks              []PRCheckItem     `json:"checks,omitempty"`
	UnresolvedComments  []PRReviewComment `json:"unresolvedComments,omitempty"`
	LastPolledAt        string            `json:"lastPolledAt,omitempty"`
	UpdatedAt           string            `json:"updatedAt,omitempty"`
}

// PRWatchAlert is a deduplicated actionable alert surfaced by PR/MR Watch
// (CI failure, new review comments, merge conflict, or consecutive read failures).
type PRWatchAlert struct {
	ID         string `json:"id"`
	SessionID  string `json:"sessionId"`
	ChatID     string `json:"chatId"`
	AgentID    string `json:"agentId"`
	Provider   string `json:"provider" tstype:"'github' | 'gitlab'"`
	Host       string `json:"host"`
	Repo       string `json:"repo"`
	PRNumber   int    `json:"prNumber"`
	HeadSHA    string `json:"headSha,omitempty"`
	Kind       string `json:"kind" tstype:"'ci_failure' | 'review_comments' | 'merge_conflict' | 'watch_paused'"`
	DedupeKey  string `json:"dedupeKey"`
	Title      string `json:"title"`
	Summary    string `json:"summary,omitempty"`
	LogExcerpt string `json:"logExcerpt,omitempty"`
	URL        string `json:"url,omitempty"`
	Status     string `json:"status" tstype:"'open' | 'sent' | 'resolved'"`
	SentAt     string `json:"sentAt,omitempty"`
	CreatedAt  string `json:"createdAt"`
	UpdatedAt  string `json:"updatedAt"`
}

// SessionPRStatusResponse returns detected remote metadata, active PR/MR binding,
// and open alerts for a Session (used by GitStatusControl and Topic views).
type SessionPRStatusResponse struct {
	DetectedProvider string            `json:"detectedProvider,omitempty" tstype:"'github' | 'gitlab' | ''"`
	DetectedHost     string            `json:"detectedHost,omitempty"`
	DetectedRepo     string            `json:"detectedRepo,omitempty"`
	DetectedBranch   string            `json:"detectedBranch,omitempty"`
	DetectedHeadSHA  string            `json:"detectedHeadSha,omitempty"`
	Binding          *SessionPRBinding `json:"binding,omitempty"`
	Alerts           []PRWatchAlert    `json:"alerts"`
	AuthError        string            `json:"authError,omitempty"`
}

// BindPRWatchInput binds or refreshes a PR/MR Watch on a Session.
type BindPRWatchInput struct {
	URL      string `json:"url,omitempty"`
	Provider string `json:"provider,omitempty"`
	Host     string `json:"host,omitempty"`
	Repo     string `json:"repo,omitempty"`
	Number   int    `json:"number,omitempty"`
	Enabled  *bool  `json:"enabled,omitempty"`
}
