package model

// AttentionSummary is a lightweight cross-host pending & running summary served
// by GET /api/attention/summary using local SQLite plus already-maintained peer
// caches (never triggering extra multi-host polling).
type AttentionSummary struct {
	UpdatedAt    string                 `json:"updatedAt"`
	Counts       AttentionSummaryCounts `json:"counts"`
	OfflineHosts []AttentionOfflineHost `json:"offlineHosts"`
	Pending      []AttentionSummaryItem `json:"pending"`
	Running      []AttentionRunningItem `json:"running"`
}

type AttentionSummaryCounts struct {
	TotalPending         int `json:"totalPending"`
	OnlinePending        int `json:"onlinePending"`
	OfflineCachedPending int `json:"offlineCachedPending"`
	BlockerCount         int `json:"blockerCount"`
	CleanableCount       int `json:"cleanableCount"`
	RunningCount         int `json:"runningCount"`
	OfflineHostCount     int `json:"offlineHostCount"`
}

type AttentionOfflineHost struct {
	HostID             string `json:"hostId"`
	Name               string `json:"name"`
	LastSyncedAt       string `json:"lastSyncedAt,omitempty"`
	LastSeenAt         string `json:"lastSeenAt,omitempty"`
	DisconnectStage    string `json:"disconnectStage,omitempty"`
	DisconnectReason   string `json:"disconnectReason,omitempty"`
	CachedPendingCount int    `json:"cachedPendingCount"`
}

type AttentionSummaryItem struct {
	ID                    string          `json:"id"`
	HostID                string          `json:"hostId"`
	HostName              string          `json:"hostName"`
	IsRemote              bool            `json:"isRemote"`
	Online                bool            `json:"online"`
	CanControl            bool            `json:"canControl"`
	Domain                string          `json:"domain" tstype:"'agent' | 'automation' | 'works'"`
	Kind                  string          `json:"kind" tstype:"'approval' | 'question' | 'script' | 'automation_run' | 'work_item' | 'pr_watch'"`
	Blocking              bool            `json:"blocking"`
	Cleanable             bool            `json:"cleanable"`
	Title                 string          `json:"title"`
	Subtitle              string          `json:"subtitle,omitempty"`
	Detail                string          `json:"detail,omitempty"`
	AgentID               string          `json:"agentId,omitempty"`
	AgentName             string          `json:"agentName,omitempty"`
	ChatID                string          `json:"chatId,omitempty"`
	SessionID             string          `json:"sessionId,omitempty"`
	TopicID               string          `json:"topicId,omitempty"`
	RunID                 string          `json:"runId,omitempty"`
	RequestID             string          `json:"requestId,omitempty"`
	HasQuestions          bool            `json:"hasQuestions,omitempty"`
	AllowOnce             *Answer         `json:"allowOnce,omitempty"`
	Options               []RequestOption `json:"options,omitempty"`
	ScriptDecisionID      string          `json:"scriptDecisionId,omitempty"`
	AutomationID          string          `json:"automationId,omitempty"`
	AutomationRunID       string          `json:"automationRunId,omitempty"`
	AutomationRunSequence int64           `json:"automationRunSequence,omitempty"`
	HasLinkedIssues       bool            `json:"hasLinkedIssues,omitempty"`
	IssueID               string          `json:"issueId,omitempty"`
	WorkReason            string          `json:"workReason,omitempty"`
	PRAlertID             string          `json:"prAlertId,omitempty"`
	PRAlertKind           string          `json:"prAlertKind,omitempty"`
	URL                   string          `json:"url,omitempty"`
	CreatedAt             string          `json:"createdAt,omitempty"`
}

type AttentionRunningItem struct {
	ID        string `json:"id"`
	HostID    string `json:"hostId"`
	HostName  string `json:"hostName"`
	IsRemote  bool   `json:"isRemote"`
	SessionID string `json:"sessionId"`
	ChatID    string `json:"chatId"`
	TopicID   string `json:"topicId,omitempty"`
	AgentID   string `json:"agentId,omitempty"`
	AgentName string `json:"agentName,omitempty"`
	Title     string `json:"title"`
	Subtitle  string `json:"subtitle,omitempty"`
	Status    string `json:"status"`
	StartedAt string `json:"startedAt,omitempty"`
}
