package model

// PRCheckOperation describes a plugin-provided interactive action on a check run
// (for example retrying a failed job or triggering an optional check).
type PRCheckOperation struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// PRCheckItem represents a single CI check run / commit status / pipeline job
// on a GitHub PR, GitLab MR, or plugin Git forge change request.
type PRCheckItem struct {
	Name       string             `json:"name"`
	Status     string             `json:"status" tstype:"'pending' | 'running' | 'passed' | 'failed' | 'neutral'"`
	URL        string             `json:"url,omitempty"`
	JobID      string             `json:"jobId,omitempty"`
	Summary    string             `json:"summary,omitempty"`
	Operations []PRCheckOperation `json:"operations,omitempty"`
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

// SessionPRBinding links a Lever Session to a GitHub Pull Request, GitLab
// Merge Request, or plugin Git forge change request at a concrete head commit SHA.
type SessionPRBinding struct {
	Provider            string            `json:"provider"`
	ProviderKind        string            `json:"providerKind,omitempty" tstype:"'github' | 'gitlab' | ''"`
	ProviderName        string            `json:"providerName,omitempty"`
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
	ID           string `json:"id"`
	SessionID    string `json:"sessionId"`
	ChatID       string `json:"chatId"`
	AgentID      string `json:"agentId"`
	Provider     string `json:"provider"`
	ProviderKind string `json:"providerKind,omitempty" tstype:"'github' | 'gitlab' | ''"`
	ProviderName string `json:"providerName,omitempty"`
	Host         string `json:"host"`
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
	DetectedProvider     string            `json:"detectedProvider,omitempty"`
	DetectedProviderKind string            `json:"detectedProviderKind,omitempty" tstype:"'github' | 'gitlab' | ''"`
	DetectedProviderName string            `json:"detectedProviderName,omitempty"`
	DetectedHost         string            `json:"detectedHost,omitempty"`
	DetectedRepo         string            `json:"detectedRepo,omitempty"`
	DetectedBranch       string            `json:"detectedBranch,omitempty"`
	DetectedHeadSHA      string            `json:"detectedHeadSha,omitempty"`
	Binding              *SessionPRBinding `json:"binding,omitempty"`
	Alerts               []PRWatchAlert    `json:"alerts"`
	AuthError            string            `json:"authError,omitempty"`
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

// OperatePRCheckInput invokes a plugin-declared operation on a PR/MR check run.
type OperatePRCheckInput struct {
	CheckRunID  string `json:"checkRunId"`
	OperationID string `json:"operationId"`
}

// OperatePRCheckResponse reports the operation result together with refreshed PR status.
type OperatePRCheckResponse struct {
	OK      bool                    `json:"ok"`
	Message string                  `json:"message,omitempty"`
	Status  SessionPRStatusResponse `json:"status"`
}
