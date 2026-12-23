package model

type AutomationSchedule struct {
	Date            string `json:"date,omitempty"` // One-time date, in the chosen time zone.
	Time            string `json:"time,omitempty"` // HH:MM, omitted for fixed intervals.
	Timezone        string `json:"timezone,omitempty"`
	Weekdays        []int  `json:"weekdays,omitempty"`        // Sunday = 0. With no date, weekdays, day of month, or interval, runs daily.
	DayOfMonth      int    `json:"dayOfMonth,omitempty"`      // 1–31. Months without the day are skipped.
	IntervalMinutes int    `json:"intervalMinutes,omitempty"` // Elapsed minutes between runs.
	AfterFinish     bool   `json:"afterFinish,omitempty"`     // Schedule next interval from previous run completion instead of fixed phase.
	ExpiresAt       int64  `json:"expiresAt,omitempty"`       // Optional Unix timestamp (seconds) after which the schedule auto-pauses.
}

type AutomationPreRunHook struct {
	Kind           string `json:"kind,omitempty" tstype:"'' | 'command' | 'larkx_digest' | 'larkx_assistant'"`
	Command        string `json:"command,omitempty"`        // Shell command (kind='' or 'command'): exit 0=run, 2=skip zero-token, other=fail.
	TimeoutSeconds int    `json:"timeoutSeconds,omitempty"` // Optional timeout in seconds (default 30, max 300).
}

func (h *AutomationPreRunHook) EffectiveKind() string {
	if h == nil {
		return ""
	}
	if h.Kind != "" {
		return h.Kind
	}
	if h.Command != "" {
		return "command"
	}
	return ""
}

func (h *AutomationPreRunHook) Active() bool {
	if h == nil {
		return false
	}
	switch h.EffectiveKind() {
	case "larkx_digest", "larkx_assistant":
		return true
	case "command":
		return h.Command != ""
	case "browser_text_changed":
		// Keep legacy v0.4.0 hooks active so firing reports an explicit migration error
		// instead of silently bypassing the pre-run gate.
		return true
	default:
		return false
	}
}

type AutomationTrigger struct {
	Kind      string                 `json:"kind" tstype:"'schedule' | 'event'"`
	Schedule  *AutomationSchedule    `json:"schedule,omitempty"`
	BatchSize int                    `json:"batchSize,omitempty"`
	Source    *AutomationEventSource `json:"source,omitempty"` // Empty uses the custom webhook.
}

type AutomationEventSource struct {
	PluginID       string            `json:"pluginId"`
	ContributionID string            `json:"contributionId"`
	Config         map[string]string `json:"config,omitempty"`
}

type AutomationDestination struct {
	Mode          string `json:"mode" tstype:"'topic' | 'chat' | 'newChat' | 'session'"`
	ChatID        string `json:"chatId,omitempty"` // Empty with topic or chat creates a dedicated Chat on first run.
	SessionID     string `json:"sessionId,omitempty"`
	AgentID       string `json:"agentId,omitempty"`
	WorkingCopyID string `json:"workingCopyId,omitempty"`
}

type AutomationTarget struct {
	ID            string     `json:"id"`
	AgentID       string     `json:"agentId"`
	ChatID        string     `json:"chatId,omitempty"`
	WorkingCopyID string     `json:"workingCopyId,omitempty"`
	Selection     *Selection `json:"selection,omitempty"`
	Prompt        string     `json:"prompt,omitempty"`  // Optional per-target supplemental instructions.
	Enabled       *bool      `json:"enabled,omitempty"` // Defaults to true.
}

func (t AutomationTarget) IsEnabled() bool { return t.Enabled == nil || *t.Enabled }

type AutomationInput struct {
	Name             string                `json:"name"`
	Prompt           string                `json:"prompt"`
	Trigger          AutomationTrigger     `json:"trigger"`
	Destination      AutomationDestination `json:"destination"`
	Selection        *Selection            `json:"selection,omitempty"`  // Optional task-level model/effort/fast/permission override.
	Targets          []AutomationTarget    `json:"targets,omitempty"`    // Optional multi-Agent / multi-Scope execution targets.
	PreRunHook       *AutomationPreRunHook `json:"preRunHook,omitempty"` // Optional zero-token shell gate run before dispatching scheduled runs.
	SessionBound     bool                  `json:"sessionBound,omitempty"`
	DeliverToChannel bool                  `json:"deliverToChannel,omitempty"` // Opt-in: deliver non-quiet watch results back to the bound messaging channel (default false: Lever only).
	NotifyPolicy     string                `json:"notifyPolicy,omitempty" tstype:"'' | 'always' | 'actionable' | 'silent'"`
	DeliveryMode     string                `json:"deliveryMode,omitempty" tstype:"'' | 'deliver' | 'audit' | 'propose' | 'curate'"`
	MemoryReview     string                `json:"memoryReview,omitempty" tstype:"'' | 'review' | 'auto'"`
	MemoryEnabled    *bool                 `json:"memoryEnabled,omitempty"` // Cross-run MEMORY.md; omitted on legacy v0.4.0 automations defaults to false.
	WorkItem         *bool                 `json:"workItem,omitempty"`      // Defaults to true for existing automations.
	Quiet            bool                  `json:"quiet,omitempty"`         // Surface only activity that needs attention.
}

func (a AutomationInput) CreatesWorkItem() bool { return a.WorkItem == nil || *a.WorkItem }

func (a AutomationInput) EffectiveMemoryEnabled() bool {
	if a.SessionBound || a.MemoryReview != "" {
		return false
	}
	return a.MemoryEnabled != nil && *a.MemoryEnabled
}

func DefaultAutomationMemoryEnabled(mode string) bool {
	return mode == "" || mode == "topic" || mode == "newChat"
}

type AutomationMemory struct {
	Content   string `json:"content"`
	Bytes     int    `json:"bytes"`
	MaxBytes  int    `json:"maxBytes"`
	Path      string `json:"path,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

type AutomationMemoryUpdate struct {
	Content string `json:"content"`
}

func (a AutomationInput) EffectiveNotifyPolicy() string {
	switch a.NotifyPolicy {
	case "always", "actionable", "silent":
		return a.NotifyPolicy
	}
	if a.Quiet {
		return "silent"
	}
	return "always"
}

func (a AutomationInput) EffectiveTargets() []AutomationTarget {
	if len(a.Targets) == 0 {
		return []AutomationTarget{{
			AgentID:       a.Destination.AgentID,
			ChatID:        a.Destination.ChatID,
			WorkingCopyID: a.Destination.WorkingCopyID,
			Selection:     a.Selection,
		}}
	}
	out := make([]AutomationTarget, 0, len(a.Targets))
	for _, target := range a.Targets {
		if target.IsEnabled() {
			out = append(out, target)
		}
	}
	return out
}

type Automation struct {
	AutomationInput `tstype:",extends"`
	ID              string                 `json:"id"`
	Enabled         bool                   `json:"enabled"`
	NextAt          int64                  `json:"nextAt,omitempty"` // Unix time, in seconds.
	PendingEvents   int                    `json:"pendingEvents"`
	EventURL        string                 `json:"eventUrl,omitempty"`
	EventToken      string                 `json:"eventToken,omitempty"`
	Error           string                 `json:"error,omitempty"`
	BoundChatID     string                 `json:"boundChatId,omitempty"`
	BoundChats      map[string]string      `json:"boundChats,omitempty"`
	BoundSessionID  string                 `json:"boundSessionId,omitempty"`
	BoundSessions   map[string]string      `json:"boundSessions,omitempty"`
	SourceReady     bool                   `json:"sourceReady,omitempty"`
	SourceDisabled  bool                   `json:"sourceDisabled,omitempty"`
	SourceError     string                 `json:"sourceError,omitempty"`
	SourceSecrets   []string               `json:"sourceSecrets,omitempty"`
	RecentRuns      []AutomationRunSummary `json:"recentRuns,omitempty"`
}

type AutomationRunSummary struct {
	RunID     string `json:"runId,omitempty"`
	TargetID  string `json:"targetId,omitempty"`
	AgentID   string `json:"agentId,omitempty"`
	Status    string `json:"status"`
	Done      bool   `json:"done,omitempty"`
	CreatedAt string `json:"createdAt"`
}

type AutomationPullRequest struct {
	Repository string `json:"repository"`
	Number     string `json:"number"`
	Label      string `json:"label,omitempty"`
}

type AutomationChangeSummary struct {
	Files     int `json:"files"`
	Additions int `json:"additions"`
	Deletions int `json:"deletions"`
}

// AutomationEventType is an installed plugin's event source a remote editor can choose.
type AutomationEventType struct {
	PluginID     string                  `json:"pluginId"`
	Enabled      bool                    `json:"enabled"`
	Label        string                  `json:"label"`
	Contribution EventSourceContribution `json:"contribution"`
}

// AutomationSnapshot contains everything a remote Automations view reads in one request.
type AutomationSnapshot struct {
	Automations []Automation          `json:"automations"`
	Runs        []AutomationRun       `json:"runs"`
	EventTypes  []AutomationEventType `json:"eventTypes"`
}

type AutomationFollowUp struct {
	Key      string `json:"key"`
	Title    string `json:"title"`
	State    string `json:"state"`
	Revision string `json:"revision"`
	NoticeID string `json:"noticeId"`
	Evidence string `json:"evidence"`
	Reason   string `json:"reason,omitempty"`
	Resource string `json:"resource,omitempty"`
	CheckAt  int64  `json:"checkAt,omitempty"`
}

type AutomationRun struct {
	FollowUps        []AutomationFollowUp     `json:"followUps,omitempty"`
	CanPause         bool                     `json:"canPause,omitempty"`
	ID               string                   `json:"id"`
	AutomationID     string                   `json:"automationId"`
	TargetID         string                   `json:"targetId,omitempty"`
	AgentID          string                   `json:"agentId,omitempty"`
	Name             string                   `json:"name"`
	Trigger          string                   `json:"trigger" tstype:"'schedule' | 'event' | 'manual'"`
	CreatedAt        string                   `json:"createdAt"`
	FinishedAt       string                   `json:"finishedAt,omitempty"`
	PlannedAt        int64                    `json:"plannedAt,omitempty"`
	EventCount       int                      `json:"eventCount,omitempty"`
	EventPayload     string                   `json:"eventPayload,omitempty"`
	Status           string                   `json:"status"`
	Done             bool                     `json:"done,omitempty"`
	SnoozedUntil     int64                    `json:"snoozedUntil,omitempty"`
	Error            string                   `json:"error,omitempty"`
	Summary          string                   `json:"summary,omitempty"`
	PullRequests     []AutomationPullRequest  `json:"pullRequests,omitempty"`
	ReportItems      []string                 `json:"reportItems,omitempty"`
	ChangeSummary    *AutomationChangeSummary `json:"changeSummary,omitempty"`
	ScopePath        string                   `json:"scopePath,omitempty"`
	NextFireSequence int64                    `json:"nextFireSequence,omitempty"`
	ReplyCount       int                      `json:"replyCount,omitempty"`
	LatestRunID      string                   `json:"latestRunId,omitempty"`
	LatestStatus     string                   `json:"latestStatus,omitempty"`
	LatestError      string                   `json:"latestError,omitempty"`
	LatestSummary    string                   `json:"latestSummary,omitempty"`
	LatestFinishedAt string                   `json:"latestFinishedAt,omitempty"`
	LatestActivityAt string                   `json:"latestActivityAt,omitempty"`
	// NotificationState is the source run's attention result: quiet, active or handled.
	// Empty for skipped/fire-only records and older remote hosts.
	NotificationState        string         `json:"notificationState,omitempty" tstype:"'' | 'quiet' | 'active' | 'handled'"`
	LatestNotificationState  string         `json:"latestNotificationState,omitempty" tstype:"'' | 'quiet' | 'active' | 'handled'"`
	PendingNotificationRunID string         `json:"pendingNotificationRunId,omitempty"`
	WorkItemIDs              []string       `json:"workItemIds,omitempty"`
	Execution                *TaskExecution `json:"execution,omitempty"`
}

type AutomationRunBatchUpdate struct {
	ResultSequences     map[string]int64 `json:"resultSequences,omitempty"`
	IDs                 []string         `json:"ids"`
	Done                bool             `json:"done"`
	SnoozedUntil        *int64           `json:"snoozedUntil,omitempty"`
	AcceptLinkedIssues  bool             `json:"acceptLinkedIssues,omitempty"`
	DismissLinkedIssues bool             `json:"dismissLinkedIssues,omitempty"`
}

type AutomationRunBatchResult struct {
	Updated int `json:"updated"`
	Skipped int `json:"skipped"`
}
