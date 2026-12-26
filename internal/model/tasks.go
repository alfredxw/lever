package model

import "encoding/json"

type TaskNoteState string

const (
	TaskNoteActive   TaskNoteState = "active"
	TaskNoteArchived TaskNoteState = "archived"
	TaskNoteDeleted  TaskNoteState = "deleted"
)

type TaskNote struct {
	ID        string        `json:"id"`
	Title     string        `json:"title"`
	Project   string        `json:"project,omitempty"`
	State     TaskNoteState `json:"state"`
	Version   string        `json:"version"`
	Path      string        `json:"path"`
	Directory string        `json:"directory,omitempty"`
	Markdown  string        `json:"markdown"`
	// Base is the saved note at Version. A save against an older version
	// merges the independent changes instead of failing.
	Base *TaskNoteBase `json:"base,omitempty"`
	// MutationID is an optional client-generated idempotency key for note
	// creates and saves so retries after a dropped response do not self-conflict.
	MutationID string `json:"mutationId,omitempty"`
	// PrevMutationID is an optional previous MutationID from the same client
	// whose response was queued offline (without a live Host version ACK). When
	// the Host's current version still equals that mutation's saved version,
	// subsequent offline edits can fast-forward cleanly without self-conflicting.
	PrevMutationID string `json:"prevMutationId,omitempty"`
	// PrevMutationIDs is an optional bounded list of prior offline MutationIDs
	// from the same client (ordered newest-first) so fast-forward still matches
	// an earlier applied mutation even if an intermediate queued write was
	// superseded by a Dropbox ReplaceKey before draining.
	PrevMutationIDs []string `json:"prevMutationIds,omitempty"`
	// Merged reports whether the saved response differs from the submitted note
	// because concurrent changes on the Host were merged into it.
	Merged bool `json:"merged,omitempty"`
	// Force bypasses optimistic version conflict checking when explicitly
	// chosen by a client resolving a conflict.
	Force bool `json:"force,omitempty"`
}

type TaskNoteBase struct {
	Title    string `json:"title"`
	Project  string `json:"project,omitempty"`
	Markdown string `json:"markdown"`
}

type NoteTaskStats struct {
	Total     int `json:"total"`
	Done      int `json:"done"`
	Running   int `json:"running"`
	Attention int `json:"attention"`
	Review    int `json:"review"`
}

type TaskNoteSummary struct {
	Links        []string       `json:"links,omitempty"`
	SessionLinks []string       `json:"sessionLinks,omitempty"`
	ID           string         `json:"id"`
	Title        string         `json:"title"`
	Project      string         `json:"project,omitempty"`
	Version      string         `json:"version,omitempty"`
	UpdatedAt    int64          `json:"updatedAt,omitempty"`
	State        TaskNoteState  `json:"state"`
	Directory    string         `json:"directory,omitempty"`
	Conflict     string         `json:"conflict,omitempty"`
	TaskStats    *NoteTaskStats `json:"taskStats,omitempty"`
}

// WorksOrganizationSettings stores user-chosen pinning and custom ordering for
// Projects and Notes, synced across Desktop, Hub Web, and paired mobile clients.
type WorksOrganizationSettings struct {
	PinnedProjectIDs []string `json:"pinnedProjectIds,omitempty"`
	ProjectOrder     []string `json:"projectOrder,omitempty"`
	PinnedNoteIDs    []string `json:"pinnedNoteIds,omitempty"`
	NoteOrder        []string `json:"noteOrder,omitempty"`
}

// WorksSnapshot contains everything a remote Works board reads in one request.
type WorksSnapshot struct {
	Projects         []Project                 `json:"projects,omitempty"`
	Issues           []Issue                   `json:"issues"`
	Notes            []TaskNoteSummary         `json:"notes"`
	Views            []TaskView                `json:"views"`
	Sources          []TaskSource              `json:"sources"`
	ReminderSettings TaskReminderSettings      `json:"reminderSettings"`
	DispatchSettings TaskDispatchSettings      `json:"dispatchSettings"`
	BookmarkNoteID   string                    `json:"bookmarkNoteId,omitempty"`
	DraftNoteID      string                    `json:"draftNoteId,omitempty"`
	Organization     WorksOrganizationSettings `json:"organization"`
	TriageSnapshot   *TaskTriageSnapshot       `json:"triageSnapshot,omitempty"`
	NotesError       string                    `json:"notesError,omitempty"`
}

type NoteHandover struct {
	AgentID  string `json:"agentId,omitempty"`
	ChatID   string `json:"chatId,omitempty"`
	OneClick bool   `json:"oneClick,omitempty"`
}

type BookmarkNoteSettings struct {
	NoteID string `json:"noteId,omitempty"`
}

type DraftNoteSettings struct {
	NoteID string `json:"noteId,omitempty"`
}

type TaskNotesDirectory struct {
	Path string `json:"path"`
}

type TaskNotesDirectoryUpdate struct {
	CurrentPath string `json:"currentPath"`
	Path        string `json:"path"`
	NewFolder   string `json:"newFolder,omitempty"`
}

type TaskView struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	ProjectID   string          `json:"projectId,omitempty"`
	Display     string          `json:"display,omitempty" tstype:"'' | 'list' | 'board'"`
	Group       string          `json:"group" tstype:"'status' | 'project' | 'agent'"`
	Sort        string          `json:"sort,omitempty" tstype:"'' | 'deadline' | 'priority'"`
	Filters     TaskViewFilters `json:"filters"`
	QuickFilter string          `json:"quickFilter,omitempty" tstype:"'agent' | 'kind' | 'status' | 'project' | 'none'"`
	Revision    int64           `json:"revision"`
}

type TaskViewFilters struct {
	Status  []string `json:"status,omitempty"`
	Project []string `json:"project,omitempty"`
	Agent   []string `json:"agent,omitempty"`
	Note    []string `json:"note,omitempty"`
	Source  []string `json:"source,omitempty"`
	Kind    []string `json:"kind,omitempty"`
	Remote  []string `json:"remote,omitempty"`
	Due     []string `json:"due,omitempty"`
}

type TaskDispatch struct {
	TaskID             string           `json:"taskId"`
	NoteID             string           `json:"noteId,omitempty"`
	Version            string           `json:"version,omitempty"`
	CommandID          string           `json:"commandId"`
	AgentID            string           `json:"agentId"`
	WorkingCopyID      string           `json:"workingCopyId,omitempty"`
	Selection          *Selection       `json:"selection,omitempty"`
	Title              string           `json:"title"`
	Text               string           `json:"text"`
	Note               string           `json:"note,omitempty"`
	Mode               TaskDispatchMode `json:"mode,omitempty"`
	IncludeDefaultNote *bool            `json:"includeDefaultNote,omitempty"`
	ReadOnly           bool             `json:"readOnly,omitempty"`
	CreateWorktree     bool             `json:"createWorktree,omitempty"`
}

type ExternalTaskDispatch struct {
	CommandID          string           `json:"commandId"`
	AgentID            string           `json:"agentId"`
	WorkingCopyID      string           `json:"workingCopyId,omitempty"`
	Selection          *Selection       `json:"selection,omitempty"`
	Note               string           `json:"note,omitempty"`
	Mode               TaskDispatchMode `json:"mode,omitempty"`
	IncludeDefaultNote *bool            `json:"includeDefaultNote,omitempty"`
	ReadOnly           bool             `json:"readOnly,omitempty"`
	CreateWorktree     bool             `json:"createWorktree,omitempty"`
}

type IssueBatchDispatchItem struct {
	TaskID  string     `json:"taskId"`
	Record  TaskRecord `json:"record,omitempty"`
	AgentID string     `json:"agentId"`
	NoteID  string     `json:"noteId,omitempty"`
	Version string     `json:"version,omitempty"`
	Title   string     `json:"title,omitempty"`
	Text    string     `json:"text,omitempty"`
}

type IssueBatchDispatchInput struct {
	CommandID string                   `json:"commandId"`
	Mode      TaskDispatchMode         `json:"mode,omitempty"`
	ReadOnly  bool                     `json:"readOnly,omitempty"`
	Note      string                   `json:"note,omitempty"`
	Items     []IssueBatchDispatchItem `json:"items"`
}

type IssueBatchDispatchGroup struct {
	AgentID   string   `json:"agentId"`
	ChatID    string   `json:"chatId"`
	SessionID string   `json:"sessionId"`
	RunID     string   `json:"runId"`
	TaskIDs   []string `json:"taskIds"`
}

type IssueBatchDispatchItemResult struct {
	TaskID    string `json:"taskId"`
	AgentID   string `json:"agentId,omitempty"`
	ChatID    string `json:"chatId,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
	RunID     string `json:"runId,omitempty"`
	Outcome   string `json:"outcome" tstype:"'dispatched' | 'skipped'"`
	Message   string `json:"message,omitempty"`
}

type IssueBatchDispatchResult struct {
	Dispatched int                            `json:"dispatched"`
	Skipped    int                            `json:"skipped"`
	Groups     []IssueBatchDispatchGroup      `json:"groups,omitempty"`
	Results    []IssueBatchDispatchItemResult `json:"results"`
}

type TaskTriagePermissionTier string

const (
	TaskTriagePermSandboxReadOnly TaskTriagePermissionTier = "sandbox_readonly"
	TaskTriagePermPlanReadOnly    TaskTriagePermissionTier = "plan_readonly"
	TaskTriagePermAskFallback     TaskTriagePermissionTier = "ask_fallback"
	TaskTriagePermUnverified      TaskTriagePermissionTier = "unverified"
)

type TaskTriageAction string

const (
	TaskTriageActionEnqueue TaskTriageAction = "enqueue"
	TaskTriageActionReview  TaskTriageAction = "review"
	TaskTriageActionClarify TaskTriageAction = "clarify"
	TaskTriageActionDefer   TaskTriageAction = "defer"
)

type TaskTriageTarget struct {
	ID           string `json:"id"`
	TaskLocation `tstype:",extends"`
}

type TaskTriageInput struct {
	CommandID         string             `json:"commandId"`
	AgentID           string             `json:"agentId"`
	ScopeLabel        string             `json:"scopeLabel,omitempty"`
	Tasks             []TaskTriageTarget `json:"tasks"`
	TotalCandidates   int                `json:"totalCandidates,omitempty"`
	ConfirmUnverified bool               `json:"confirmUnverified,omitempty"`
	Language          string             `json:"language,omitempty"`
}

type TaskTriageAgentCapability struct {
	AgentID             string                   `json:"agentId"`
	ProviderID          string                   `json:"providerId"`
	ProviderType        string                   `json:"providerType"`
	ProviderName        string                   `json:"providerName"`
	PermissionTier      TaskTriagePermissionTier `json:"permissionTier" tstype:"'sandbox_readonly' | 'plan_readonly' | 'ask_fallback' | 'unverified'"`
	EffectivePermission string                   `json:"effectivePermission,omitempty"`
}

type TaskTriageItem struct {
	TaskID             string           `json:"taskId"`
	Action             TaskTriageAction `json:"action" tstype:"'enqueue' | 'review' | 'clarify' | 'defer'"`
	Reason             string           `json:"reason"`
	RecommendedAgentID string           `json:"recommendedAgentId,omitempty"`
	VerifyHint         string           `json:"verifyHint,omitempty"`
	Questions          []string         `json:"questions,omitempty"`
	DuplicateOf        string           `json:"duplicateOf,omitempty"`
}

type TaskTriageStep struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"`
}

type TaskTriageSnapshot struct {
	RunID               string                   `json:"runId"`
	ChatID              string                   `json:"chatId"`
	SessionID           string                   `json:"sessionId"`
	AgentID             string                   `json:"agentId"`
	ScopeLabel          string                   `json:"scopeLabel,omitempty"`
	TaskIDs             []string                 `json:"taskIds"`
	TotalCandidates     int                      `json:"totalCandidates,omitempty"`
	PermissionTier      TaskTriagePermissionTier `json:"permissionTier" tstype:"'sandbox_readonly' | 'plan_readonly' | 'ask_fallback' | 'unverified'"`
	EffectivePermission string                   `json:"effectivePermission,omitempty"`
	CreatedAt           string                   `json:"createdAt"`
	StartedAt           string                   `json:"startedAt,omitempty"`
	FinishedAt          string                   `json:"finishedAt,omitempty"`
	Status              string                   `json:"status"`
	Error               string                   `json:"error,omitempty"`
	Items               []TaskTriageItem         `json:"items,omitempty"`
	UnclassifiedIDs     []string                 `json:"unclassifiedIds,omitempty"`
	Fallback            bool                     `json:"fallback,omitempty"`
	RawMarkdown         string                   `json:"rawMarkdown,omitempty"`
	Steps               []TaskTriageStep         `json:"steps,omitempty"`
}

type TaskExecution struct {
	AutomationID string     `json:"automationId,omitempty"`
	Title        string     `json:"title,omitempty"`
	Topic        bool       `json:"topic,omitempty"`
	Record       TaskRecord `json:"record,omitempty"`
	TaskID       string     `json:"taskId"`
	NoteID       string     `json:"noteId,omitempty"`
	ChatID       string     `json:"chatId"`
	AgentID      string     `json:"agentId"`
	SessionID    string     `json:"sessionId"`
	RunID        string     `json:"runId"`
	Status       string     `json:"status"`
	DispatchedAt string     `json:"dispatchedAt,omitempty"`
	ActivityAt   string     `json:"activityAt,omitempty"` // Finish, start, or creation time of the selected run.
	ReplyCount   int        `json:"replyCount,omitempty"`
	// NotificationState reports whether this execution's completed turn stayed
	// quiet or was handled. Empty for non-automation executions and old hosts.
	NotificationState string `json:"notificationState,omitempty" tstype:"'' | 'quiet' | 'active' | 'handled'"`
	ExplicitNotify    bool   `json:"explicitNotify,omitempty"` // A custom notice or an explicit completion alert.
	// ResultSequence and ReportState describe the displayed turn, even if
	// other messages arrived in this session after it.
	ResultSequence int64  `json:"resultSequence,omitempty"`
	ReportState    string `json:"reportState,omitempty" tstype:"'unread' | 'read' | 'kept'"`
	SessionRead    bool   `json:"sessionRead,omitempty"`
	SessionCleared bool   `json:"sessionCleared,omitempty"`
	Done           bool   `json:"done"`
}

type TaskLocation struct {
	Record TaskRecord `json:"record"`
	NoteID string     `json:"noteId,omitempty"`
}

// RunTask binds the completion capability to the item this turn was asked to deliver.
type RunTask struct {
	ID        string     `json:"id"`
	Record    TaskRecord `json:"record,omitempty"` // Task follow-ups resolve their source at execution.
	NoteID    string     `json:"noteId,omitempty"`
	Version   string     `json:"version,omitempty"`   // Version of the dispatched task's blocks.
	Directory string     `json:"directory,omitempty"` // Notes library at dispatch.
}

type TaskRecord string

const (
	TaskRecordNote       TaskRecord = "note"
	TaskRecordExternal   TaskRecord = "external"
	TaskRecordAutomation TaskRecord = "automation"
	TaskRecordWorkItem   TaskRecord = "workItem"
)

type WorkItemInput struct {
	Title      string           `json:"title" jsonschema:"A specific work item title"`
	Body       string           `json:"body,omitempty" jsonschema:"Task details and context for a future execution"`
	LocalNote  string           `json:"localNote,omitempty"`
	Project    string           `json:"project,omitempty"`
	Priority   WorkItemPriority `json:"priority,omitempty" tstype:"'' | 'urgent' | 'high' | 'medium' | 'low'"`
	Status     IssueStatus      `json:"status,omitempty"`
	RequestKey string           `json:"requestKey,omitempty" jsonschema:"Stable key for this task; reuse the key to retry the same creation"`
}

type RunLocation struct {
	ChatID    string `json:"chatId"`
	SessionID string `json:"sessionId"`
	RunID     string `json:"runId"`
	Topic     bool   `json:"topic,omitempty"`
}

type WorkItemPriority string

const (
	WorkItemPriorityUrgent WorkItemPriority = "urgent"
	WorkItemPriorityHigh   WorkItemPriority = "high"
	WorkItemPriorityMedium WorkItemPriority = "medium"
	WorkItemPriorityLow    WorkItemPriority = "low"
)

type TaskSourceKind string

const (
	TaskSourceKindIssue TaskSourceKind = "issue"
	TaskSourceKindPR    TaskSourceKind = "pr"
	TaskSourceKindBoth  TaskSourceKind = "both"
)

func (kind TaskSourceKind) Valid() bool {
	return kind == TaskSourceKindIssue || kind == TaskSourceKindPR || kind == TaskSourceKindBoth
}

type TaskSourceIntakeMode string

const (
	TaskSourceIntakeModeTriage     TaskSourceIntakeMode = "triage"
	TaskSourceIntakeModeTodo       TaskSourceIntakeMode = "todo"
	TaskSourceIntakeModeAutoAssign TaskSourceIntakeMode = "auto_assign"
)

func (mode TaskSourceIntakeMode) Valid() bool {
	return mode == TaskSourceIntakeModeTriage || mode == TaskSourceIntakeModeTodo || mode == TaskSourceIntakeModeAutoAssign
}

type LarkTaskSection struct {
	GUID  string            `json:"guid"`
	Name  string            `json:"name"`
	Tasks []LarkPreviewTask `json:"tasks"`
}

type LarkPreviewTask struct {
	GUID      string `json:"guid"`
	Title     string `json:"title"`
	URL       string `json:"url,omitempty"`
	UpdatedAt int64  `json:"updatedAt,omitempty"` // Unix milliseconds from Lark.
	DueAt     int64  `json:"dueAt,omitempty"`     // Unix milliseconds, including the full local due date for all-day tasks.
	DueDate   string `json:"dueDate,omitempty"`   // The calendar date of an all-day deadline.
	Recurring bool   `json:"recurring,omitempty"`
}

type LarkTaskPreview struct {
	Target       string            `json:"target"`
	Name         string            `json:"name"`
	AsOf         int64             `json:"asOf"` // Unix milliseconds when the preview was fetched.
	Tasks        []LarkPreviewTask `json:"tasks"`
	Sections     []LarkTaskSection `json:"sections"`
	SectionError string            `json:"sectionError,omitempty"`
}

type LarkTaskDueWindow string

const (
	LarkTaskDueWindowOverdue LarkTaskDueWindow = "overdue"
	LarkTaskDueWindowWeek    LarkTaskDueWindow = "week"
	LarkTaskDueWindowNone    LarkTaskDueWindow = "none"
)

type LarkTaskFilters struct {
	DueWindow     LarkTaskDueWindow `json:"dueWindow,omitempty"`
	TitleIncludes []string          `json:"titleIncludes,omitempty"`
	TitleExcludes []string          `json:"titleExcludes,omitempty"`
	SkipRecurring bool              `json:"skipRecurring,omitempty"`
}

type LarkTaskScope struct {
	AllAssigned     bool             `json:"allAssigned,omitempty"`
	SectionIDs      []string         `json:"sectionIds"`
	ExcludedTaskIDs []string         `json:"excludedTaskIds"`
	Filters         *LarkTaskFilters `json:"filters,omitempty"`
}

type TaskSourceOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
	Sub   string `json:"sub,omitempty"`
	Group string `json:"group,omitempty"`
}

type TaskSourceAction struct {
	Label   string `json:"label"`
	Command string `json:"command,omitempty"`
	Retry   bool   `json:"retry,omitempty"`
}

type TaskSourceNotice struct {
	Tone    string             `json:"tone" tstype:"'info' | 'attention' | 'error'"`
	Title   string             `json:"title,omitempty"`
	Message string             `json:"message"`
	Actions []TaskSourceAction `json:"actions,omitempty"`
}

type TaskSourceFieldPreset struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

type TaskSourceParsedBadge struct {
	Tone    string `json:"tone,omitempty" tstype:"'neutral' | 'positive' | 'attention' | 'error'"`
	Badge   string `json:"badge,omitempty"`
	Title   string `json:"title,omitempty"`
	Code    string `json:"code,omitempty"`
	Detail  string `json:"detail,omitempty"`
	Invalid bool   `json:"invalid,omitempty"`
}

type TaskSourceField struct {
	Key         string                  `json:"key"`
	Label       string                  `json:"label"`
	Description string                  `json:"description,omitempty"`
	Kind        string                  `json:"kind" tstype:"'toggle' | 'multiToggle' | 'switch' | 'text' | 'textarea' | 'select' | 'multiSelect' | 'code'"`
	Section     string                  `json:"section,omitempty"`
	Joined      bool                    `json:"joined,omitempty"`
	Stacked     bool                    `json:"stacked,omitempty"`
	Advanced    bool                    `json:"advanced,omitempty"`
	Placeholder string                  `json:"placeholder,omitempty"`
	Options     []TaskSourceOption      `json:"options,omitempty"`
	Presets     []TaskSourceFieldPreset `json:"presets,omitempty"`
	Parsed      *TaskSourceParsedBadge  `json:"parsed,omitempty"`
	Searchable  bool                    `json:"searchable,omitempty"`
	ReadOnly    bool                    `json:"readOnly,omitempty"`
	Value       any                     `json:"value,omitempty" tstype:"unknown"`
}

type TaskSourceInspectRequest struct {
	PluginID       string          `json:"pluginId"`
	ContributionID string          `json:"contributionId"`
	SourceID       string          `json:"sourceId,omitempty"`
	Config         json.RawMessage `json:"config,omitempty" tstype:"{ [key: string]: unknown }"`
	SearchField    string          `json:"searchField,omitempty"`
	SearchQuery    string          `json:"searchQuery,omitempty"`
	Refresh        bool            `json:"refresh,omitempty"`
}

type TaskSourceInspect struct {
	Ready         bool               `json:"ready"`
	Account       string             `json:"account,omitempty"`
	Target        string             `json:"target,omitempty"`
	SuggestedName string             `json:"suggestedName,omitempty"`
	Summary       string             `json:"summary,omitempty"`
	Config        json.RawMessage    `json:"config,omitempty" tstype:"{ [key: string]: unknown }"`
	Fields        []TaskSourceField  `json:"fields,omitempty"`
	AdvancedLabel string             `json:"advancedLabel,omitempty"`
	Notices       []TaskSourceNotice `json:"notices,omitempty"`
	CanSave       bool               `json:"canSave"`
}

type TaskSourcePreviewRequest struct {
	PluginID       string          `json:"pluginId"`
	ContributionID string          `json:"contributionId"`
	SourceID       string          `json:"sourceId,omitempty"`
	Config         json.RawMessage `json:"config,omitempty" tstype:"{ [key: string]: unknown }"`
	Refresh        bool            `json:"refresh,omitempty"`
}

type TaskSourcePreviewItem struct {
	ExternalID string   `json:"externalId"`
	Title      string   `json:"title"`
	URL        string   `json:"url,omitempty"`
	Badge      string   `json:"badge,omitempty"`
	BadgeTone  string   `json:"badgeTone,omitempty" tstype:"'' | 'danger' | 'attention' | 'neutral'"`
	Meta       []string `json:"meta,omitempty"`
	DueText    string   `json:"dueText,omitempty"`
	Overdue    bool     `json:"overdue,omitempty"`
	DueAt      int64    `json:"dueAt,omitempty"`
	DueDate    string   `json:"dueDate,omitempty"`
	UpdatedAt  int64    `json:"updatedAt,omitempty"`
}

type TaskSourcePreview struct {
	AsOf      int64                   `json:"asOf"`
	Total     int                     `json:"total"`
	Limit     int                     `json:"limit,omitempty"`
	Truncated bool                    `json:"truncated,omitempty"`
	Items     []TaskSourcePreviewItem `json:"items"`
	Notices   []TaskSourceNotice      `json:"notices,omitempty"`
}

type TaskSourceCreate struct {
	PluginID       string `json:"pluginId"`
	ContributionID string `json:"contributionId"`
	Target         string `json:"target,omitempty"`
	// Name overrides the default display name for sources that support renaming.
	Name           string               `json:"name,omitempty"`
	ProjectID      string               `json:"projectId,omitempty"`
	SyncKind       TaskSourceKind       `json:"syncKind,omitempty"`
	IntakeMode     TaskSourceIntakeMode `json:"intakeMode,omitempty"`
	DefaultAgentID string               `json:"defaultAgentId,omitempty"`
	LarkScope      *LarkTaskScope       `json:"larkScope,omitempty"`
	Config         json.RawMessage      `json:"config,omitempty" tstype:"{ [key: string]: unknown }"`
}

type TaskSource struct {
	ID             string               `json:"id"`
	PluginID       string               `json:"pluginId"`
	ContributionID string               `json:"contributionId"`
	Name           string               `json:"name"`
	ProjectID      string               `json:"projectId,omitempty"`
	Summary        string               `json:"summary,omitempty"`
	SyncKind       TaskSourceKind       `json:"syncKind"`
	IntakeMode     TaskSourceIntakeMode `json:"intakeMode,omitempty"`
	DefaultAgentID string               `json:"defaultAgentId,omitempty"`
	LarkScope      *LarkTaskScope       `json:"larkScope,omitempty"`
	Config         json.RawMessage      `json:"config,omitempty" tstype:"{ [key: string]: unknown }"`
	Enabled        bool                 `json:"enabled"`
	PluginEnabled  bool                 `json:"pluginEnabled"`
	SyncPending    bool                 `json:"syncPending"`
	LastSyncedAt   int64                `json:"lastSyncedAt,omitempty"`
	Error          string               `json:"error,omitempty"`
}

type TaskSourceUpdate struct {
	Name           *string               `json:"name,omitempty"`
	ProjectID      *string               `json:"projectId,omitempty"`
	Enabled        *bool                 `json:"enabled,omitempty"`
	SyncKind       *TaskSourceKind       `json:"syncKind,omitempty"`
	IntakeMode     *TaskSourceIntakeMode `json:"intakeMode,omitempty"`
	DefaultAgentID *string               `json:"defaultAgentId,omitempty"`
	LarkScope      *LarkTaskScope        `json:"larkScope,omitempty"`
	Config         json.RawMessage       `json:"config,omitempty" tstype:"{ [key: string]: unknown }"`
}

type TaskDeadlineInput struct {
	DueAt         int64  `json:"dueAt"`
	DueDate       string `json:"dueDate,omitempty"`
	RemindOffsets *[]int `json:"remindOffsets,omitempty"` // nil = use default reminder offsets; non-nil = explicit list
}

type TaskReminderSettings struct {
	KeepReadReports               *bool  `json:"keepReadReports,omitempty"`
	DefaultRemindOffsets          []int  `json:"defaultRemindOffsets"` // Lead minutes (e.g. [30]); empty = disabled by default
	AllDayReminderTime            string `json:"allDayReminderTime"`   // "HH:MM" local wall time, default "09:00"
	SidebarAutoClearMinutes       *int   `json:"sidebarAutoClearMinutes,omitempty"`       // nil or 0 = disabled (default); 10, 1440, 4320, 10080, 20160
	SidebarAutoClearNoticeMinutes *int   `json:"sidebarAutoClearNoticeMinutes,omitempty"` // nil or 0 = disabled; 3, 360, 720, 1440, 2880, 4320
	CardDoneClearMode             string `json:"cardDoneClearMode,omitempty" tstype:"'' | 'off' | '10m' | 'immediate'"`
	RecoveryAutoConverge          *bool  `json:"recoveryAutoConverge,omitempty"` // nil/true = auto-converge failed automation when follow-up succeeds
}

type TaskChatMode string

const (
	TaskChatModeSingle   TaskChatMode = "single"
	TaskChatModeBySource TaskChatMode = "bySource"
	TaskChatModeNewChat  TaskChatMode = "newChat"
)

func (mode TaskChatMode) Valid() bool {
	return mode == TaskChatModeSingle || mode == TaskChatModeBySource || mode == TaskChatModeNewChat
}

type TaskDispatchMode string

const (
	TaskDispatchModeExecute TaskDispatchMode = "execute"
	TaskDispatchModePlan    TaskDispatchMode = "plan"
	TaskDispatchModeClarify TaskDispatchMode = "clarify"
)

func (mode TaskDispatchMode) Valid() bool {
	return mode == "" || mode == TaskDispatchModeExecute || mode == TaskDispatchModePlan || mode == TaskDispatchModeClarify
}

type TaskDispatchSettings struct {
	ChatMode    TaskChatMode     `json:"chatMode"`
	DefaultMode TaskDispatchMode `json:"defaultMode,omitempty"`
	DefaultNote string           `json:"defaultNote,omitempty"`
}

type IssueSourceKind string

const (
	IssueSourceManual     IssueSourceKind = "manual"
	IssueSourceNote       IssueSourceKind = "note"
	IssueSourceExternal   IssueSourceKind = "external"
	IssueSourceAutomation IssueSourceKind = "automation"
)

type IssueStatus string

const (
	IssueStatusTriage     IssueStatus = "triage"
	IssueStatusTodo       IssueStatus = "todo"
	IssueStatusInProgress IssueStatus = "in_progress"
	IssueStatusInReview   IssueStatus = "in_review"
	IssueStatusDone       IssueStatus = "done"
	IssueStatusCancelled  IssueStatus = "cancelled"
)

func (s IssueStatus) Valid() bool {
	switch s {
	case IssueStatusTriage, IssueStatusTodo, IssueStatusInProgress, IssueStatusInReview, IssueStatusDone, IssueStatusCancelled:
		return true
	default:
		return false
	}
}

type IssueBoardStatus string

const (
	IssueBoardStatusTriage    IssueBoardStatus = "triage"
	IssueBoardStatusTodo      IssueBoardStatus = "todo"
	IssueBoardStatusRunning   IssueBoardStatus = "running"
	IssueBoardStatusAttention IssueBoardStatus = "attention"
	IssueBoardStatusReview    IssueBoardStatus = "review"
	IssueBoardStatusDone      IssueBoardStatus = "done"
	IssueBoardStatusCancelled IssueBoardStatus = "cancelled"
	IssueBoardStatusArchived  IssueBoardStatus = "archived"
)

type Issue struct {
	ID                 string           `json:"id"`
	SourceKind         IssueSourceKind  `json:"sourceKind"`
	Source             string           `json:"source"`
	SourceID           string           `json:"sourceId,omitempty"`
	SourceName         string           `json:"sourceName,omitempty"`
	PluginID           string           `json:"pluginId,omitempty"`
	ContributionID     string           `json:"contributionId,omitempty"`
	DefaultAgentID     string           `json:"defaultAgentId,omitempty"`
	ExternalID         string           `json:"externalId,omitempty"`
	ExternalRef        string           `json:"externalRef,omitempty"`
	ExternalURL        string           `json:"externalUrl,omitempty"`
	ExternalKind       string           `json:"externalKind,omitempty"`
	ExternalState      string           `json:"externalState,omitempty"`
	NoteID             string           `json:"noteId,omitempty"`
	NoteTaskID         string           `json:"noteTaskId,omitempty"`
	AutomationID       string           `json:"automationId,omitempty"`
	Origin             *RunLocation     `json:"origin,omitempty"`
	Title              string           `json:"title"`
	Body               string           `json:"body,omitempty"`
	Summary            string           `json:"summary,omitempty"`
	LocalNote          string           `json:"localNote,omitempty"`
	Meta               []string         `json:"meta,omitempty"`
	Project            string           `json:"project,omitempty"`
	Status             IssueStatus      `json:"status"`
	BoardStatus        IssueBoardStatus `json:"boardStatus,omitempty" tstype:"'triage' | 'todo' | 'running' | 'attention' | 'review' | 'done' | 'cancelled' | 'archived'"`
	Resolution         string           `json:"resolution,omitempty" tstype:"'' | 'cancelled' | 'duplicate'"`
	DecisionReason     string           `json:"decisionReason,omitempty"`
	DuplicateOfIssueID string           `json:"duplicateOfIssueId,omitempty"`
	ResolvedAt         string           `json:"resolvedAt,omitempty"`
	ReturnedTodo       bool             `json:"returnedTodo,omitempty"`
	Priority           WorkItemPriority `json:"priority,omitempty" tstype:"'' | 'urgent' | 'high' | 'medium' | 'low'"`
	AssigneeAgentID    string           `json:"assigneeAgentId,omitempty"`
	CreatedByAgentID   string           `json:"createdByAgentId,omitempty"`
	DueAt              int64            `json:"dueAt,omitempty"`
	DueDate            string           `json:"dueDate,omitempty"`
	LocalDueOverride   bool             `json:"localDueOverride,omitempty"`
	RemindOffsets      *[]int           `json:"remindOffsets,omitempty"`
	SnoozedUntil       int64            `json:"snoozedUntil,omitempty"`
	Archived           bool             `json:"archived,omitempty"`
	Done               bool             `json:"done"`
	Execution          *TaskExecution   `json:"execution,omitempty"`
	CreatedAt          string           `json:"createdAt"`
	UpdatedAt          string           `json:"updatedAt"`
}

type IssueCreate struct {
	ID              string             `json:"id,omitempty"`
	SourceKind      IssueSourceKind    `json:"sourceKind,omitempty"`
	NoteID          string             `json:"noteId,omitempty"`
	NoteTaskID      string             `json:"noteTaskId,omitempty"`
	OriginRunID     string             `json:"originRunId,omitempty"`
	RequestKey      string             `json:"requestKey,omitempty"`
	Title           string             `json:"title"`
	Body            string             `json:"body,omitempty"`
	LocalNote       string             `json:"localNote,omitempty"`
	Project         string             `json:"project,omitempty"`
	Status          IssueStatus        `json:"status,omitempty"`
	Priority        WorkItemPriority   `json:"priority,omitempty" tstype:"'' | 'urgent' | 'high' | 'medium' | 'low'"`
	AssigneeAgentID string             `json:"assigneeAgentId,omitempty"`
	Deadline        *TaskDeadlineInput `json:"deadline,omitempty"`
}

type IssueUpdate struct {
	ResultSequence     int64              `json:"resultSequence,omitempty"`
	Title              *string            `json:"title,omitempty"`
	Body               *string            `json:"body,omitempty"`
	LocalNote          *string            `json:"localNote,omitempty"`
	Project            *string            `json:"project,omitempty"`
	Status             *IssueStatus       `json:"status,omitempty"`
	Resolution         *string            `json:"resolution,omitempty" tstype:"'' | 'cancelled' | 'duplicate'"`
	DecisionReason     *string            `json:"decisionReason,omitempty"`
	DuplicateOfIssueID *string            `json:"duplicateOfIssueId,omitempty"`
	Priority           *WorkItemPriority  `json:"priority,omitempty" tstype:"'' | 'urgent' | 'high' | 'medium' | 'low'"`
	AssigneeAgentID    *string            `json:"assigneeAgentId,omitempty"`
	Done               *bool              `json:"done,omitempty"`
	Archived           *bool              `json:"archived,omitempty"`
	SnoozedUntil       *int64             `json:"snoozedUntil,omitempty"`
	Deadline           *TaskDeadlineInput `json:"deadline,omitempty"`
	ClearDeadline      bool               `json:"clearDeadline,omitempty"`
	Action             string             `json:"action,omitempty" tstype:"'' | 'accept' | 'unaccept' | 'return_to_todo' | 'cancel' | 'duplicate' | 'reopen'"`
}

type IssueBatchUpdate struct {
	ResultSequences map[string]int64  `json:"resultSequences,omitempty"`
	IDs             []string          `json:"ids"`
	Action          string            `json:"action" tstype:"'accept' | 'unaccept' | 'todo' | 'return_to_todo' | 'done' | 'cancel' | 'reopen' | 'archive' | 'unarchive' | 'delete' | 'snooze' | 'unsnooze' | 'assign' | 'priority'"`
	DecisionReason  string            `json:"decisionReason,omitempty"`
	SnoozedUntil    int64             `json:"snoozedUntil,omitempty"`
	AssigneeAgentID string            `json:"assigneeAgentId,omitempty"`
	Priority        *WorkItemPriority `json:"priority,omitempty" tstype:"'' | 'urgent' | 'high' | 'medium' | 'low'"`
}

type IssueBatchItemResult struct {
	ID      string `json:"id"`
	Outcome string `json:"outcome" tstype:"'updated' | 'skipped'"`
	Message string `json:"message,omitempty"`
}

type IssueBatchResult struct {
	Updated int                    `json:"updated"`
	Skipped int                    `json:"skipped"`
	Results []IssueBatchItemResult `json:"results,omitempty"`
}

type IssueDispatchInput struct {
	CommandID          string           `json:"commandId"`
	AgentID            string           `json:"agentId"`
	NoteID             string           `json:"noteId,omitempty"`
	Version            string           `json:"version,omitempty"`
	Title              string           `json:"title,omitempty"`
	Text               string           `json:"text,omitempty"`
	WorkingCopyID      string           `json:"workingCopyId,omitempty"`
	Selection          *Selection       `json:"selection,omitempty"`
	Note               string           `json:"note,omitempty"`
	Mode               TaskDispatchMode `json:"mode,omitempty"`
	IncludeDefaultNote *bool            `json:"includeDefaultNote,omitempty"`
	ReadOnly           bool             `json:"readOnly,omitempty"`
	CreateWorktree     bool             `json:"createWorktree,omitempty"`
}

type IssueDispatchResult struct {
	Issue Issue `json:"issue"`
	Run   *Run  `json:"run,omitempty"`
}

type TaskReminderNotice struct {
	ID            string `json:"id"`
	TaskID        string `json:"taskId"`
	Title         string `json:"title"`
	DueAt         int64  `json:"dueAt"`
	DueDate       string `json:"dueDate,omitempty"`
	OffsetMinutes int    `json:"offsetMinutes"` // >= 0 for lead offset; -1 for snoozed reminder
	Snoozed       bool   `json:"snoozed,omitempty"`
	TriggeredAt   int64  `json:"triggeredAt"` // Unix ms
}
