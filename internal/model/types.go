// Package model defines Lever's persisted and HTTP data contracts.
package model

type Root struct {
	ID   string `json:"id"`
	Path string `json:"path"`
}

const (
	SkillEntry               = "SKILL.md"
	MaxAgentMemoryBytes      = 8192
	MaxAutomationMemoryBytes = 16384
	MaxMemorySuggestions     = 8
	MaxMemoryIgnored         = 50
)

type MemorySuggestion struct {
	ID           string `json:"id"`
	Action       string `json:"action" tstype:"'add' | 'replace'"`
	Text         string `json:"text"`
	OldText      string `json:"oldText,omitempty"`
	Reason       string `json:"reason,omitempty"`
	ChatID       string `json:"chatId,omitempty"`
	SessionID    string `json:"sessionId,omitempty"`
	SessionTitle string `json:"sessionTitle,omitempty"`
	RunID        string `json:"runId,omitempty"`
	CreatedAt    string `json:"createdAt"`
}

type MemoryAutoUpdate struct {
	RunID           string   `json:"runId,omitempty"`
	ChatID          string   `json:"chatId,omitempty"`
	SessionID       string   `json:"sessionId,omitempty"`
	UpdatedAt       string   `json:"updatedAt"`
	PreviousContent string   `json:"previousContent"`
	AddedLines      []string `json:"addedLines,omitempty"`
	RemovedLines    []string `json:"removedLines,omitempty"`
}

type AgentMemory struct {
	Content        string             `json:"content"`
	Bytes          int                `json:"bytes"`
	MaxBytes       int                `json:"maxBytes"`
	Path           string             `json:"path,omitempty"`
	Truncated      bool               `json:"truncated,omitempty"`
	LastReviewedAt string             `json:"lastReviewedAt,omitempty"`
	Pending        []MemorySuggestion `json:"pending,omitempty"`
	Ignored        []string           `json:"ignored,omitempty"`
	LastAutoUpdate *MemoryAutoUpdate  `json:"lastAutoUpdate,omitempty"`
}

type AgentMemoryUpdate struct {
	Content string `json:"content"`
}

type MemorySuggestionAction struct {
	Action string  `json:"action" tstype:"'accept' | 'dismiss'"`
	Text   *string `json:"text,omitempty"`
}

type MemoryIgnoredRemove struct {
	Text string `json:"text"`
}

type MemoryAutoUpdateAction struct {
	Action string `json:"action" tstype:"'undo' | 'dismiss' | 'remove_line'"`
	Line   string `json:"line,omitempty"`
	Ignore bool   `json:"ignore,omitempty"`
}

type SkillDiagnostic struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type Skill struct {
	ID                     string            `json:"id"`
	Path                   string            `json:"path"`
	Name                   string            `json:"name"`
	Title                  string            `json:"title,omitempty"`
	Description            string            `json:"description"`
	Managed                bool              `json:"managed"`
	Available              bool              `json:"available"`
	AgentIDs               []string          `json:"agentIds"`
	Origin                 *SkillOrigin      `json:"origin,omitempty"`
	SubscriptionID         string            `json:"subscriptionId,omitempty"`
	SubscriptionName       string            `json:"subscriptionName,omitempty"`
	UpdateAvailable        bool              `json:"updateAvailable,omitempty"`
	LocalModified          bool              `json:"localModified,omitempty"`
	FileCount              int               `json:"fileCount,omitempty"`
	DisableModelInvocation bool              `json:"disableModelInvocation,omitempty"`
	UserInvocable          *bool             `json:"userInvocable,omitempty"`
	Diagnostics            []SkillDiagnostic `json:"diagnostics,omitempty"`
}

type UpdateSettings struct {
	Mode     string `json:"mode" tstype:"'auto' | 'notify' | 'manual'"`
	Interval string `json:"interval" tstype:"'1h' | '6h' | '24h'"`
}

type SkillSubscription struct {
	ID              string          `json:"id"`
	Name            string          `json:"name"`
	Directory       string          `json:"directory,omitempty"`
	Source          PluginGitSource `json:"source"`
	Commit          string          `json:"commit"`
	Tree            string          `json:"tree"`
	UpdatePolicy    string          `json:"updatePolicy" tstype:"'inherit' | 'auto' | 'notify' | 'manual'"`
	LastCheckedAt   string          `json:"lastCheckedAt,omitempty"`
	LastSyncedAt    string          `json:"lastSyncedAt,omitempty"`
	Available       bool            `json:"available,omitempty"`
	AvailableCommit string          `json:"availableCommit,omitempty"`
	Error           string          `json:"error,omitempty"`
	SkillCount      int             `json:"skillCount"`
	ModifiedCount   int             `json:"modifiedCount,omitempty"`
}

type SkillSubscriptionInput struct {
	Name         string `json:"name,omitempty"`
	URL          string `json:"url"`
	Path         string `json:"path,omitempty"`
	Ref          string `json:"ref,omitempty"`
	UpdatePolicy string `json:"updatePolicy,omitempty" tstype:"'inherit' | 'auto' | 'notify' | 'manual'"`
}

type SkillSubscriptionSyncResult struct {
	Subscription    SkillSubscription `json:"subscription"`
	Added           int               `json:"added"`
	Updated         int               `json:"updated"`
	Removed         int               `json:"removed"`
	SkippedModified int               `json:"skippedModified"`
}

type SkillRemovalResult struct {
	Deleted            bool   `json:"deleted"`
	RemainingDirectory string `json:"remainingDirectory,omitempty"`
}

type SkillOrigin struct {
	Directory string   `json:"directory"`
	ScopePath string   `json:"scopePath,omitempty"`
	Providers []string `json:"providers,omitempty"`
}

type SkillSource struct {
	Path        string  `json:"path"`
	ScopeRootID string  `json:"scopeRootId,omitempty"`
	Skills      []Skill `json:"skills"`
}

type DelegationPolicy string

const (
	DelegationPolicyNone     DelegationPolicy = "none"
	DelegationPolicyAll      DelegationPolicy = "all"
	DelegationPolicySelected DelegationPolicy = "selected"
)

func (p DelegationPolicy) Valid() bool {
	return p == "" || p == DelegationPolicyNone || p == DelegationPolicyAll || p == DelegationPolicySelected
}

type DelegationVisibility string

const (
	DelegationVisibilitySilent      DelegationVisibility = "silent"
	DelegationVisibilityRunningOnly DelegationVisibility = "running"
	DelegationVisibilityAlways      DelegationVisibility = "always"
)

func (v DelegationVisibility) Valid() bool {
	return v == "" || v == DelegationVisibilitySilent || v == DelegationVisibilityRunningOnly || v == DelegationVisibilityAlways
}

type DelegationChatMode string

const (
	DelegationChatModeSingle   DelegationChatMode = "single"
	DelegationChatModeBySender DelegationChatMode = "bySender"
	DelegationChatModeNewChat  DelegationChatMode = "newChat"
)

func (m DelegationChatMode) Valid() bool {
	return m == "" || m == DelegationChatModeSingle || m == DelegationChatModeBySender || m == DelegationChatModeNewChat
}

type DelegationWaitMode string

const (
	DelegationWaitModeAsync DelegationWaitMode = "async"
	DelegationWaitModeAuto  DelegationWaitMode = "auto"
)

func (m DelegationWaitMode) Valid() bool {
	return m == "" || m == DelegationWaitModeAsync || m == DelegationWaitModeAuto
}

type DelegationSettings struct {
	DefaultPolicy DelegationPolicy     `json:"defaultPolicy" tstype:"'none' | 'all'"`
	MaxDepth      int                  `json:"maxDepth,omitempty"`
	MaxConcurrent int                  `json:"maxConcurrent,omitempty"`
	Visibility    DelegationVisibility `json:"visibility,omitempty" tstype:"'silent' | 'running' | 'always'"`
	ChatMode      DelegationChatMode   `json:"chatMode,omitempty" tstype:"'single' | 'bySender' | 'newChat'"`
	WaitMode      DelegationWaitMode   `json:"waitMode,omitempty" tstype:"'async' | 'auto'"`
}

const MaxDelegationHops = 3

func (s DelegationSettings) EffectiveMaxDepth() int {
	return max(1, min(s.MaxDepth, MaxDelegationHops))
}

func (s DelegationSettings) EffectiveMaxConcurrent() int {
	if s.MaxConcurrent >= 1 && s.MaxConcurrent <= 20 {
		return s.MaxConcurrent
	}
	return 5
}

func (s DelegationSettings) EffectiveVisibility() DelegationVisibility {
	switch s.Visibility {
	case DelegationVisibilitySilent, DelegationVisibilityRunningOnly, DelegationVisibilityAlways:
		return s.Visibility
	default:
		return DelegationVisibilitySilent
	}
}

func (s DelegationSettings) EffectiveChatMode() DelegationChatMode {
	switch s.ChatMode {
	case DelegationChatModeSingle, DelegationChatModeBySender, DelegationChatModeNewChat:
		return s.ChatMode
	default:
		return DelegationChatModeSingle
	}
}

func (s DelegationSettings) EffectiveWaitMode() DelegationWaitMode {
	switch s.WaitMode {
	case DelegationWaitModeAsync, DelegationWaitModeAuto:
		return s.WaitMode
	default:
		return DelegationWaitModeAsync
	}
}

type DefaultPermissionMode string

const (
	DefaultPermissionAuto DefaultPermissionMode = "auto"
	DefaultPermissionYOLO DefaultPermissionMode = "yolo"
)

func (m DefaultPermissionMode) Valid() bool {
	return m == DefaultPermissionAuto || m == DefaultPermissionYOLO
}

type PermissionSettings struct {
	DefaultMode DefaultPermissionMode `json:"defaultMode" tstype:"'auto' | 'yolo'"`
	NeedsSetup  bool                  `json:"needsSetup,omitempty"`
}

const (
	DefaultQuestionTimeoutSeconds = 180
	MaxQuestionTimeoutSeconds     = 3600
	QuestionTimeoutFallbackAnswer = "No user response before timeout. Please proceed with your recommended option."

	DefaultMaxTransientRetries = 5
	MaxTransientRetriesLimit   = 12
)

type QuestionSettings struct {
	TimeoutSeconds int `json:"timeoutSeconds"`
}

type AutoRetrySettings struct {
	Enabled             bool `json:"enabled"`
	MaxTransientRetries int  `json:"maxTransientRetries"`
	WaitForUsageReset   bool `json:"waitForUsageReset"`
}

type GuardrailSettings struct {
	Enabled bool `json:"enabled"`
}

type KeepAwakeMode string

const (
	KeepAwakeOff      KeepAwakeMode = "off"
	KeepAwakeActive   KeepAwakeMode = "active"
	KeepAwakeRemoteAC KeepAwakeMode = "remote_ac"
	KeepAwakeAlways   KeepAwakeMode = "always"
)

type KeepAwakeSettings struct {
	Enabled   bool          `json:"enabled"`
	Mode      KeepAwakeMode `json:"mode,omitempty" tstype:"'off' | 'active' | 'remote_ac' | 'always'"`
	Active    bool          `json:"active,omitempty"`
	Reason    string        `json:"reason,omitempty"`
	OnACPower *bool         `json:"onAcPower,omitempty"`
}

// TerminalShellOption describes an interactive shell detected on this host.
type TerminalShellOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Path string `json:"path,omitempty"`
}

// TerminalSettings configures the host's default interactive terminal shell.
// An empty Shell selects the automatic host default.
type TerminalSettings struct {
	Shell     string                `json:"shell"`
	Available []TerminalShellOption `json:"available,omitempty"`
	Resolved  string                `json:"resolved,omitempty"`
}

// RunGuardrail records why Lever's runtime watchdog stopped or paused a run.
// It contains no raw tool arguments or outputs.
type RunGuardrail struct {
	Kind        string `json:"kind" tstype:"'stall' | 'loop'"`
	Tool        string `json:"tool,omitempty"`
	Count       int    `json:"count,omitempty"`
	Period      int    `json:"period,omitempty"`
	Failed      bool   `json:"failed,omitempty"`
	TriggeredAt string `json:"triggeredAt,omitempty"`
}

type ChangeActionMode string

const (
	ChangeActionModeFill        ChangeActionMode = "fill"
	ChangeActionModeSend        ChangeActionMode = "send"
	ChangeActionModeTopic       ChangeActionMode = "topic"
	ChangeActionModeSilentTopic ChangeActionMode = "silent_topic"

	MaxChangeActions      = 30
	MaxChangeActionLabel  = 60
	MaxChangeActionPrompt = 16 << 10
)

type ChangeAction struct {
	ID      string           `json:"id"`
	Label   string           `json:"label"`
	Prompt  string           `json:"prompt"`
	Mode    ChangeActionMode `json:"mode,omitempty" tstype:"'' | 'fill' | 'send' | 'topic' | 'silent_topic'"`
	Enabled bool             `json:"enabled"`
}

type ChangeActionSettings struct {
	Customized bool           `json:"customized"`
	Actions    []ChangeAction `json:"actions"`
}

type DelegationRule struct {
	DeviceID string `json:"deviceId,omitempty"`
	AgentID  string `json:"agentId"`
	Confirm  bool   `json:"confirm"`
}

type Scope struct {
	Roots         []Root `json:"roots"`
	PrimaryRootID string `json:"primaryRootId"`
}

// Project is a named, shareable Scope (directories and worktree setup) that
// multiple Agents and Sessions can reference.
type Project struct {
	ID                   string `json:"id"`
	Name                 string `json:"name"`
	Scope                `tstype:",extends"`
	WorktreeSetup        map[string]string `json:"worktreeSetup,omitempty"`        // Keyed by the Git common directory.
	WorktreeSyncLocalEnv *bool             `json:"worktreeSyncLocalEnv,omitempty"` // Default true: copy ignored .env* files from primary repo into new worktrees.
	ChangeActions        []ChangeAction    `json:"changeActions,omitempty"`
	CreatedAt            string            `json:"createdAt"`
	UpdatedAt            string            `json:"updatedAt"`
}

func (p Project) EffectiveWorktreeSyncLocalEnv() bool {
	return p.WorktreeSyncLocalEnv == nil || *p.WorktreeSyncLocalEnv
}

// ModelTarget pins a connection and model, never a permission or workspace.
type ModelTarget struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

type Profile struct {
	BackgroundTopicModel     *ModelTarget `json:"backgroundTopicModel,omitempty"`
	SubagentModel            *ModelTarget `json:"subagentModel,omitempty"`
	ProjectID                string         `json:"projectId,omitempty"`
	Description              string `json:"description,omitempty"`
	Scope                    `tstype:",extends"`
	Instructions             string                `json:"instructions"`
	Provider                 string                `json:"provider"`
	Model                    string                `json:"model"`
	Effort                   string                `json:"effort,omitempty"`
	Fast                     bool                  `json:"fast,omitempty"`
	Speed                    string                `json:"speed,omitempty" tstype:"'' | 'fast' | 'ultrafast'"`
	Permission               AgentPermissionPolicy `json:"permission" tstype:"'' | 'ask' | 'auto' | 'full_access' | 'read_only'"`
	Skills                   []string              `json:"skills"`
	DisabledSkills           []string              `json:"disabledSkills,omitempty"`
	MCPServers               []string              `json:"mcpServers,omitempty"`
	DelegationPolicy         DelegationPolicy      `json:"delegationPolicy,omitempty" tstype:"'' | 'none' | 'all' | 'selected'"`
	Delegations              []DelegationRule      `json:"delegations"`
	AcceptDelegations        *bool                 `json:"acceptDelegations,omitempty"`
	AllowRemoteDelegation    *bool                 `json:"allowRemoteDelegation,omitempty"`
	MaxDelegationDepth       int                   `json:"maxDelegationDepth,omitempty"`
	DelegationWaitMode       DelegationWaitMode    `json:"delegationWaitMode,omitempty" tstype:"'' | 'async' | 'auto'"`
	WorktreeSetup            map[string]string     `json:"worktreeSetup,omitempty"`        // Keyed by the Git common directory.
	WorktreeSyncLocalEnv     *bool                 `json:"worktreeSyncLocalEnv,omitempty"` // Default true: copy ignored .env* files from primary repo into new worktrees.
	ChangeActions            []ChangeAction        `json:"changeActions,omitempty"`
	MemoryEnabled            *bool                 `json:"memoryEnabled,omitempty"`
	MemoryIsolateExternal    *bool                 `json:"memoryIsolateExternal,omitempty"`
	DisableNativeMemory      bool                  `json:"disableNativeMemory,omitempty"`
}

func (p Profile) EffectiveWorktreeSyncLocalEnv() bool {
	return p.WorktreeSyncLocalEnv == nil || *p.WorktreeSyncLocalEnv
}

func (p Profile) EffectiveMemoryEnabled() bool {
	return p.MemoryEnabled == nil || *p.MemoryEnabled
}

func (p Profile) EffectiveMemoryIsolateExternal() bool {
	return p.MemoryIsolateExternal == nil || *p.MemoryIsolateExternal
}

func (p Profile) EffectiveDelegationPolicy(defaults DelegationSettings) DelegationPolicy {
	if p.DelegationPolicy != "" {
		return p.DelegationPolicy
	}
	if len(p.Delegations) > 0 {
		return DelegationPolicySelected
	}
	if defaults.DefaultPolicy == DelegationPolicyAll {
		return DelegationPolicyAll
	}
	return DelegationPolicyNone
}

func (p Profile) EffectiveMaxDelegationDepth(defaults DelegationSettings) int {
	if p.MaxDelegationDepth > 0 {
		return min(p.MaxDelegationDepth, MaxDelegationHops)
	}
	return defaults.EffectiveMaxDepth()
}

func (p Profile) EffectiveDelegationWaitMode(defaults DelegationSettings) DelegationWaitMode {
	switch p.DelegationWaitMode {
	case DelegationWaitModeAsync, DelegationWaitModeAuto:
		return p.DelegationWaitMode
	default:
		return defaults.EffectiveWaitMode()
	}
}

func (p Profile) CanAcceptDelegations() bool {
	return p.AcceptDelegations == nil || *p.AcceptDelegations
}

func (p Profile) AllowsRemoteDelegation() bool {
	return p.AllowRemoteDelegation == nil || *p.AllowRemoteDelegation
}

const (
	DefaultAvatarColor = "gradient-prism"
	DefaultAvatarEmoji = "🤖"
)

const StarterAvatarPreset = "lever"

type AvatarSource struct {
	Kind  string `json:"kind"`
	Value string `json:"value,omitempty"` // An empty monogram uses the Agent's current initials.
	Color string `json:"color,omitempty"`
}

type Avatar struct {
	Kind   string        `json:"kind"`
	Value  string        `json:"value"` // An empty monogram uses the Agent's current initials.
	Color  string        `json:"color,omitempty"`
	Source *AvatarSource `json:"source,omitempty"`
}

type Agent struct {
	NodeID string `json:"nodeId,omitempty"` // Assigned by the multi-device HTTP gateway.

	LocalOnly bool    `json:"localOnly,omitempty"`
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Avatar    *Avatar `json:"avatar,omitempty"`
	Profile   Profile `json:"profile"`
	Archived  bool    `json:"archived"`
	CreatedAt string  `json:"createdAt"`
	UpdatedAt string  `json:"updatedAt"`
}

type SharedScope struct {
	HubID   string `json:"hubId"`
	SpaceID string `json:"spaceId"`
}
type SharedTaskRef struct {
	SharedScope `tstype:",extends"`
	TaskID      string `json:"taskId"`
	DispatchID  string `json:"dispatchId"`
}
type DelegationSender struct {
	DeviceID   string `json:"deviceId,omitempty"`
	DeviceName string `json:"deviceName,omitempty"`
	AgentID    string `json:"agentId"`
	AgentName  string `json:"agentName,omitempty"`
}

type Chat struct {
	NodeID string `json:"nodeId,omitempty"` // Assigned by the multi-device HTTP gateway.

	LocalOnly        bool              `json:"localOnly,omitempty"`
	SharedScope      *SharedScope      `json:"sharedScope,omitempty"`
	SharedTaskRef    *SharedTaskRef    `json:"sharedTaskRef,omitempty"`
	ID               string            `json:"id"`
	AgentID          string            `json:"agentId"`
	TaskID           string            `json:"taskId,omitempty"`
	NoteID           string            `json:"noteId,omitempty"`
	TaskSourceID     string            `json:"taskSourceId,omitempty"`
	DelegationGroup  string            `json:"delegationGroup,omitempty"`
	DelegationSender *DelegationSender `json:"delegationSender,omitempty"`
	Channel          string            `json:"channel,omitempty"`
	Title            string            `json:"title"`
	TitleIsCustom    bool              `json:"titleIsCustom,omitempty"`
	Source           string            `json:"source"`
	CreatedAt        string            `json:"createdAt"`
	UpdatedAt        string            `json:"updatedAt"`
}

// Conversation is the sidebar projection of a main or Topic session. Its
// unread cursor advances when its view has loaded or the user marks it read.
type Conversation struct {
	NodeID string `json:"nodeId,omitempty"` // Assigned by the multi-device HTTP gateway.

	BackgroundOnly  bool              `json:"backgroundOnly,omitempty"` // No foreground activity in this session yet.
	Comparison      *ComparisonOrigin `json:"comparison,omitempty"`
	WorkingCopyID   string            `json:"workingCopyId,omitempty"`
	WorkingCopyName string            `json:"workingCopyName,omitempty"`
	UsesAgentScope  bool              `json:"usesAgentScope,omitempty"`
	PrimaryRootID   string            `json:"primaryRootId,omitempty"`
	ID              string            `json:"id"`
	ChatID          string            `json:"chatId"`
	AgentID         string            `json:"agentId"`
	Kind            string            `json:"kind"`
	Title           string            `json:"title"`
	Preview         string            `json:"preview"`
	CreatedAt       string            `json:"createdAt,omitempty"`
	MessageAt       string            `json:"messageAt"`
	FinishedAt      string            `json:"finishedAt,omitempty"`
	UnreadSequence       int64             `json:"unreadSequence"`
	ReadSequence         int64             `json:"readSequence,omitempty"`
	ReadAt               int64             `json:"readAt,omitempty"`
	ManualUnreadSequence int64             `json:"manualUnreadSequence,omitempty"`
	ReadAhead            []ReadRange       `json:"readAhead,omitempty"`
	KeptReports          []ReadRange       `json:"keptReports,omitempty"`
	ClearedSequence      int64             `json:"clearedSequence,omitempty"`
	ClearedAt            int64             `json:"clearedAt,omitempty"`
	PinnedAt             int64             `json:"pinnedAt,omitempty"`
	ProtectedAttention   bool              `json:"protectedAttention,omitempty"`
	SyncSeq              int64             `json:"syncSeq,omitempty"`
	Evidences            []SessionEvidence `json:"evidences,omitempty"`
	PRBinding            *SessionPRBinding `json:"prBinding,omitempty"`
	Channel              *ChannelOrigin    `json:"channel,omitempty"`
	Source               string            `json:"source,omitempty"`
	AutomationID         string            `json:"automationId,omitempty"`
	TaskID               string            `json:"taskId,omitempty"`
	DelegationSender     *DelegationSender `json:"delegationSender,omitempty"`
}

// ReadRange covers (After, Through] in one session's event sequence.
type ReadRange struct {
	After   int64 `json:"after"`
	Through int64 `json:"through"`
}

type ReadMark struct {
	SessionID string `json:"sessionId"`
	Sequence  int64  `json:"sequence"`
	Unread    bool   `json:"unread,omitempty"`
}

type ClearMark struct {
	SessionID string `json:"sessionId"`
	Sequence  int64  `json:"sequence"`
	MarkRead  bool   `json:"markRead,omitempty"`
}

type PinMark struct {
	SessionID string `json:"sessionId"`
	PinnedAt  int64  `json:"pinnedAt"`
}

type ClearRejection struct {
	SessionID string `json:"sessionId"`
	Reason    string `json:"reason"`
}

type ClearSessionsResult struct {
	Applied  []string         `json:"applied,omitempty"`
	Rejected []ClearRejection `json:"rejected,omitempty"`
}

// SyncMutation represents an ordered, idempotent state mutation persisted in a
// client's durable outbox and replayed to the Host in ascending ID order.
type SyncMutation struct {
	ID        int64  `json:"id"`
	Kind      string `json:"kind"` // "read" | "unread" | "clear" | "restore" | "pin"
	SessionID string `json:"sessionId"`
	Sequence  int64  `json:"sequence,omitempty"`
	PinnedAt  int64  `json:"pinnedAt,omitempty"`
	MarkRead  bool   `json:"markRead,omitempty"`
}

type SyncMutationResult struct {
	ID        int64  `json:"id"`
	Status    string `json:"status"` // "applied" | "rejected" | "ignored"
	Reason    string `json:"reason,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
}

type SyncMutationsRequest struct {
	ClientID  string         `json:"clientId,omitempty"`
	Mutations []SyncMutation `json:"mutations"`
}

type SyncMutationsResponse struct {
	LastMutationID int64                `json:"lastMutationId"`
	SyncCursor     *SyncCursor          `json:"syncCursor,omitempty"`
	Results        []SyncMutationResult `json:"results"`
}

// Selection belongs to a turn. Runtime overrides do not change the Agent profile.
type Selection struct {
	Provider          string            `json:"provider"`
	Model             string            `json:"model"`
	Permission        string            `json:"permission,omitempty"`
	PendingPermission PendingPermission `json:"pendingPermission,omitempty,omitzero"`
	Effort            string            `json:"effort"`
	Fast              bool              `json:"fast"`
	Speed             string            `json:"speed,omitempty" tstype:"'' | 'fast' | 'ultrafast'"`
}

type ModelInfo struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Images          *bool    `json:"images,omitempty"` // Omitted when the runtime only reports a connection-wide capability.
	ResolvedModel   string   `json:"resolvedModel,omitempty"`
	RequiresVersion string   `json:"requiresVersion,omitempty"`
	Default         bool     `json:"default"`
	Efforts         []string `json:"efforts"`
	DefaultEffort   string   `json:"defaultEffort"`
	Fast            bool     `json:"fast"`
	Speeds          []string `json:"speeds,omitempty"`
}

type Catalog struct {
	Commands          []NativeCommand      `json:"commands,omitempty"`
	Provider          string               `json:"provider"`
	Version           string               `json:"version,omitempty"`
	Path              string               `json:"path,omitempty"`
	Models            []ModelInfo          `json:"models"`
	Provisional       bool                 `json:"provisional,omitempty"` // The latest model refresh could not be confirmed.
	FastUnavailable   string               `json:"fastUnavailable,omitempty"`
	Permissions       []PermissionInfo     `json:"permissions"`
	LegacyPermissions []PermissionInfo     `json:"legacyPermissions,omitempty"`
	DefaultPermission string                          `json:"defaultPermission"`
	PolicyPermissions map[string]string               `json:"policyPermissions,omitempty"` // Supported Agent policies and their native permission IDs.
	PolicyResolutions map[string]PermissionResolution `json:"policyResolutions,omitempty"` // Structured resolution outcomes for Agent permission policies.
	Capabilities      ProviderCapabilities            `json:"capabilities"`
}

// NativeCommand is executed by the selected runtime at the start of a prompt.
type NativeCommand struct {
	Name         string `json:"name"`
	Description  string `json:"description,omitempty"`
	ArgumentHint string `json:"argumentHint,omitempty"`
}

type SessionGoal struct {
	Objective string `json:"objective"`
	Status    string `json:"status"`
}

type ContextUsage struct {
	PromptCacheExpiresAt  int64  `json:"promptCacheExpiresAt,omitempty"`
	PromptCacheTTLSeconds int64  `json:"promptCacheTtlSeconds,omitempty"`
	CacheRunID            string `json:"cacheRunId,omitempty"`
	AutoCompactThreshold  int64  `json:"autoCompactThreshold,omitempty"`
	Used                  int64  `json:"used"`
	Window                int64  `json:"window"`
}

// Runtime state belongs to the bound native session, including each Topic.
type SessionRuntime struct {
	Goal    *SessionGoal  `json:"goal,omitempty"`
	Context *ContextUsage `json:"context,omitempty"`
	// nil means the agent has yet to advertise commands. An empty list revokes them.
	Commands *[]NativeCommand `json:"commands,omitempty"`
	// PromptedAt records the Agent.UpdatedAt whose instructions were delivered
	// to an ACP native session. Cleared on compaction or session reset.
	PromptedAt string `json:"promptedAt,omitempty"`
	// MemoryInjected records whether this native session has already received
	// its frozen <lever-memory> turn-1 snapshot. Cleared on compaction or reset.
	MemoryInjected bool `json:"memoryInjected,omitempty"`
}

// Provider is a configured runtime. Its ID, rather than its Type, owns native sessions.
type Provider struct {
	PluginID          string            `json:"pluginId"`
	ContributionID    string            `json:"contributionId"`
	ID                string            `json:"id"`
	Type              string            `json:"type"`
	Name              string            `json:"name"`
	Enabled           bool              `json:"enabled"`
	Command           string            `json:"command"`
	Args              []string          `json:"args"`
	Env               map[string]string `json:"env,omitempty"`
	ConfigDir         string            `json:"configDir,omitempty"`
	ShadowHome        string            `json:"shadowHome,omitempty"`
	AutoCompactWindow int               `json:"autoCompactWindow,omitempty"`
	IdleCompaction    string            `json:"idleCompaction,omitempty"`
	Chrome            bool              `json:"chrome,omitempty"`
	NativeTitles      *bool             `json:"nativeTitles,omitempty"`
	AuthMethod        string            `json:"authMethod,omitempty"`
	GCPProject        string            `json:"gcpProject,omitempty"`
	GCPLocation       string            `json:"gcpLocation,omitempty"`
	ManagedProfile    bool              `json:"managedProfile,omitempty"`
	HiddenModels      []string          `json:"hiddenModels,omitempty"`
}

func (p Provider) UsesNativeTitles() bool {
	return p.NativeTitles == nil || *p.NativeTitles
}

type ProviderType struct {
	ID                  string   `json:"id"`
	Name                string   `json:"name"`
	Arguments           bool     `json:"arguments"`
	ConfigEnv           string   `json:"configEnv,omitempty"`
	ShadowHome          bool     `json:"shadowHome,omitempty"`
	AutoCompactWindow   bool     `json:"autoCompactWindow,omitempty"`
	IdleCompactionModes []string `json:"idleCompactionModes,omitempty"`
	Chrome              bool     `json:"chrome,omitempty"`
	NativeTitles        bool     `json:"nativeTitles,omitempty"`
	AuthMethods         []string `json:"authMethods,omitempty"`
}

// MCPToolSummary summarizes one tool discovered during an on-demand MCP probe.
type MCPToolSummary struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Tokens      int    `json:"tokens,omitempty"`
	ReadOnly    bool   `json:"readOnly,omitempty"`
}

// MCPProbeResult records the latest on-demand tool discovery attempt for a managed MCP server.
type MCPProbeResult struct {
	OK              bool             `json:"ok"`
	ProbedAt        string           `json:"probedAt"`
	Error           string           `json:"error,omitempty"`
	ErrorCode       string           `json:"errorCode,omitempty" tstype:"'chrome_macos_permission' | 'chrome_remote_debugging_off' | 'oauth_required' | ''"`
	AuthRequired    bool             `json:"authRequired,omitempty"`
	ToolCount       int              `json:"toolCount"`
	EstimatedTokens int              `json:"estimatedTokens"`
	Tools           []MCPToolSummary `json:"tools,omitempty"`
}

// MCPOAuthConfig stores optional OAuth 2.1 client overrides for a remote HTTP/SSE MCP server.
type MCPOAuthConfig struct {
	ClientID     string   `json:"clientId,omitempty"`
	Scopes       []string `json:"scopes,omitempty"`
	Resource     string   `json:"resource,omitempty"`
	CallbackPort int      `json:"callbackPort,omitempty"`
}

// MCPOAuthStartResult is returned when initiating an OAuth 2.1 login flow for a managed MCP server.
type MCPOAuthStartResult struct {
	AuthorizeURL   string `json:"authorizeUrl"`
	State          string `json:"state"`
	RedirectURI    string `json:"redirectUri"`
	ExpiresAt      string `json:"expiresAt"`
	OpenedBrowser  bool   `json:"openedBrowser,omitempty"`
	ManualFallback bool   `json:"manualFallback,omitempty"`
}

const (
	AgentScopeAll      = "all"
	AgentScopeSelected = "selected"

	MCPIsolationShared    = "shared"
	MCPIsolationWorkspace = "workspace"

	MCPAuthModeNone    = "none"
	MCPAuthModeHeaders = "headers"
	MCPAuthModeOAuth   = "oauth"

	MCPAuthStatusNone          = "none"
	MCPAuthStatusAuthenticated = "authenticated"
	MCPAuthStatusNeedsAuth     = "needs_auth"
	MCPAuthStatusExpired       = "expired"

	MCPToolLoadingAuto     = "auto"
	MCPToolLoadingDirect   = "direct"
	MCPToolLoadingOnDemand = "on_demand"

	MCPHubServerID = "lever-tools"
)

// MCPServer is a Lever-managed external MCP server definition. Secret values are
// stored in private 0600 files outside SQLite and are never returned to clients.
type MCPServer struct {
	ID               string            `json:"id"`
	Name             string            `json:"name"`
	Description      string            `json:"description,omitempty"`
	Transport        string            `json:"transport" tstype:"'stdio' | 'http' | 'sse'"`
	Enabled          bool              `json:"enabled"`
	AgentScope       string            `json:"agentScope,omitempty" tstype:"'all' | 'selected'"`
	ToolLoading      string            `json:"toolLoading,omitempty" tstype:"'auto' | 'direct' | 'on_demand' | ''"`
	AuthMode         string            `json:"authMode,omitempty" tstype:"'none' | 'headers' | 'oauth' | ''"`
	AuthStatus       string            `json:"authStatus,omitempty" tstype:"'none' | 'authenticated' | 'needs_auth' | 'expired' | ''"`
	OAuth            *MCPOAuthConfig   `json:"oauth,omitempty"`
	Isolation        string            `json:"isolation,omitempty" tstype:"'shared' | 'workspace' | ''"`
	DisabledTools    []string          `json:"disabledTools,omitempty"`
	CuaCLIPreferred  bool              `json:"cuaCliPreferred,omitempty"`
	SchemaCached     bool              `json:"schemaCached,omitempty"`
	RuntimeStatus    string            `json:"runtimeStatus,omitempty" tstype:"'idle' | 'connecting' | 'ready' | 'needs_auth' | 'backoff' | ''"`
	RuntimeError     string            `json:"runtimeError,omitempty"`
	Command          string            `json:"command,omitempty"`
	Args             []string          `json:"args,omitempty"`
	Env              map[string]string `json:"env,omitempty"`
	SecretEnvKeys    []string          `json:"secretEnvKeys,omitempty"`
	URL              string            `json:"url,omitempty"`
	Headers          map[string]string `json:"headers,omitempty"`
	SecretHeaderKeys []string          `json:"secretHeaderKeys,omitempty"`
	Probe            *MCPProbeResult   `json:"probe,omitempty"`
	CreatedAt        string            `json:"createdAt"`
	UpdatedAt        string            `json:"updatedAt"`
}

// MCPServerInput creates or updates a Lever-managed MCP server. Omitted or empty
// values in SecretEnv/SecretHeaders preserve previously saved secrets unless the
// key is listed in ClearSecrets.
type MCPServerInput struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Description   string            `json:"description,omitempty"`
	Transport     string            `json:"transport" tstype:"'stdio' | 'http' | 'sse'"`
	Enabled       bool              `json:"enabled"`
	AgentScope    string            `json:"agentScope,omitempty" tstype:"'all' | 'selected' | ''"`
	ToolLoading   string            `json:"toolLoading,omitempty" tstype:"'auto' | 'direct' | 'on_demand' | ''"`
	AuthMode      string            `json:"authMode,omitempty" tstype:"'none' | 'headers' | 'oauth' | ''"`
	OAuth         *MCPOAuthConfig   `json:"oauth,omitempty"`
	Isolation     string            `json:"isolation,omitempty" tstype:"'shared' | 'workspace' | ''"`
	DisabledTools []string          `json:"disabledTools,omitempty"`
	Command       string            `json:"command,omitempty"`
	Args          []string          `json:"args,omitempty"`
	Env           map[string]string `json:"env,omitempty"`
	SecretEnv     map[string]string `json:"secretEnv,omitempty"`
	ClearSecrets  []string          `json:"clearSecrets,omitempty"`
	URL           string            `json:"url,omitempty"`
	Headers       map[string]string `json:"headers,omitempty"`
	SecretHeaders map[string]string `json:"secretHeaders,omitempty"`
}

// DiscoveredMCPServer is a read-only, secret-redacted MCP server definition
// detected in a local CLI's own configuration file (e.g. Claude Code, Codex,
// or Antigravity). Secret values never leave the host over HTTP.
type DiscoveredMCPServer struct {
	Source           string            `json:"source" tstype:"'claude' | 'claude-settings' | 'codex' | 'antigravity' | 'antigravity-cli'"`
	SourceLabel      string            `json:"sourceLabel"`
	SourceFile       string            `json:"sourceFile"`
	Key              string            `json:"key"`
	SuggestedID      string            `json:"suggestedId"`
	Name             string            `json:"name"`
	Transport        string            `json:"transport" tstype:"'stdio' | 'http' | 'sse'"`
	Disabled         bool              `json:"disabled,omitempty"`
	OAuth            bool              `json:"oauth,omitempty"`
	Command          string            `json:"command,omitempty"`
	Args             []string          `json:"args,omitempty"`
	Env              map[string]string `json:"env,omitempty"`
	SecretEnvKeys    []string          `json:"secretEnvKeys,omitempty"`
	URL              string            `json:"url,omitempty"`
	Headers          map[string]string `json:"headers,omitempty"`
	SecretHeaderKeys []string          `json:"secretHeaderKeys,omitempty"`
	AlreadyManaged   bool              `json:"alreadyManaged"`
}

// ImportDiscoveredMCPInput selects one locally discovered MCP entry to import
// directly on the host so detected secret values are written to 0600 storage
// without crossing HTTP.
type ImportDiscoveredMCPInput struct {
	Source      string `json:"source"`
	Key         string `json:"key"`
	ID          string `json:"id,omitempty"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Enabled     *bool  `json:"enabled,omitempty"`
	AgentScope  string `json:"agentScope,omitempty" tstype:"'all' | 'selected' | ''"`
}

// ChromeReadiness summarizes live, non-intrusive host checks for connecting to
// the user's running Chrome via DevToolsActivePort (--autoConnect).
type ChromeReadiness struct {
	Status  string `json:"status" tstype:"'ready' | 'macos_permission' | 'remote_debugging_off' | 'error'"`
	Message string `json:"message,omitempty"`
	Port    int    `json:"port,omitempty"`
}

// CuaPermissionsReadiness summarizes live, read-only permission status reported
// by the installed cua-driver binary (without raising macOS consent dialogs).
type CuaPermissionsReadiness struct {
	Status              string `json:"status" tstype:"'ok' | 'unavailable' | 'error'"`
	Accessibility       bool   `json:"accessibility"`
	ScreenRecording     bool   `json:"screenRecording"`
	DirectCaptureStatus string `json:"directCaptureStatus,omitempty" tstype:"'ready' | 'not_checked' | 'unavailable' | 'blocked_by_screen_recording' | 'probe_failed' | 'timed_out' | ''"`
	DaemonRunning       bool   `json:"daemonRunning"`
	ResponsibleApp      string `json:"responsibleApp,omitempty"`
	Message             string `json:"message,omitempty"`
}

type BrowserCLI struct {
	LastMCP    string   `json:"lastMcp,omitempty"`
	Mode       string   `json:"mode" tstype:"'extension' | 'standalone' | 'agent-browser' | 'ego-lite'"`
	Enabled    bool     `json:"enabled"`
	AgentScope string   `json:"agentScope" tstype:"'all' | 'selected'"`
	AgentIDs   []string `json:"agentIds,omitempty"`
}

type BrowserTabInfo struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	URL    string `json:"url"`
	Active bool   `json:"active"`
}

type BrowserLiveSession struct {
	SessionID   string `json:"sessionId,omitempty"`
	SessionName string `json:"sessionName"`
	Backend     string `json:"backend"`
	Title       string `json:"title,omitempty"`
	URL         string `json:"url,omitempty"`
	TabCount    int    `json:"tabCount,omitempty"`
	Active      bool   `json:"active,omitempty"`
}

type BrowserLiveStatus struct {
	Enabled     bool                 `json:"enabled"`
	Mode        string               `json:"mode"`
	Ready       bool                 `json:"ready"`
	Connected   bool                 `json:"connected"`
	HasToken    bool                 `json:"hasToken,omitempty"`
	OS          string               `json:"os"`
	SessionID   string               `json:"sessionId,omitempty"`
	SessionName string               `json:"sessionName,omitempty"`
	ReasonCode  string               `json:"reasonCode,omitempty"`
	Note        string               `json:"note,omitempty"`
	Recovery    []string             `json:"recovery,omitempty"`
	Sessions    []BrowserLiveSession `json:"sessions,omitempty"`
}

type EgoLiteStatus struct {
	Installed     bool   `json:"installed"`
	CLIAvailable  bool   `json:"cliAvailable"`
	Version       string `json:"version,omitempty"`
	AppPath       string `json:"appPath,omitempty"`
	Installable   bool   `json:"installable,omitempty"`
	InstallReason string `json:"installReason,omitempty" tstype:"'unsupported_platform' | 'applications_not_writable' | 'missing_tools' | ''"`
}

type EgoLiteSetup struct {
	Phase   string `json:"phase" tstype:"'idle' | 'downloading' | 'verifying' | 'installing' | 'opening' | 'cancelling' | 'installed' | 'cancelled' | 'failed'"`
	Version string `json:"version,omitempty"`
	AppPath string `json:"appPath,omitempty"`
	Error   string `json:"error,omitempty"`
}

// AutomationEnvironment reports lightweight, non-sensitive host availability
// and live readiness signals for browser and desktop automation setup guidance.
type AutomationEnvironment struct {
	BrowserTokenSaved      bool                     `json:"browserTokenSaved,omitempty"`
	BrowserCLI             *BrowserCLI              `json:"browserCLI,omitempty"`
	EgoLite                *EgoLiteStatus           `json:"egoLite,omitempty"`
	OS                     string                   `json:"os"`
	Arch                   string                   `json:"arch,omitempty"`
	NpxAvailable           bool                     `json:"npxAvailable"`
	MacHostApp             string                   `json:"macHostApp,omitempty"`
	MacHostAppIsDev        bool                     `json:"macHostAppIsDev,omitempty"`
	CuaDriverAvailable     bool                     `json:"cuaDriverAvailable"`
	CuaDriverInstallable   bool                     `json:"cuaDriverInstallable,omitempty"`
	CuaDriverInstallReason string                   `json:"cuaDriverInstallReason,omitempty" tstype:"'unsupported_platform' | 'applications_not_writable' | 'missing_shell_tools' | ''"`
	Chrome                 *ChromeReadiness         `json:"chrome,omitempty"`
	CuaPermissions         *CuaPermissionsReadiness `json:"cuaPermissions,omitempty"`
}

// CuaDriverSetup is transient host-owned Cua Driver installation progress.
type CuaDriverSetup struct {
	Phase   string `json:"phase" tstype:"'idle' | 'resolving' | 'installing' | 'cancelling' | 'installed' | 'cancelled' | 'failed'"`
	Version string `json:"version,omitempty"`
	Log     string `json:"log,omitempty"`
	Error   string `json:"error,omitempty"`
}

// ProviderCandidate is a local launch source offered by an enabled plugin.
type ProviderCandidate struct {
	PluginID       string `json:"pluginId"`
	ContributionID string `json:"contributionId"`
	Name           string `json:"name"`
	Path           string `json:"path"`
	ConfigPath     string `json:"configPath,omitempty"`
}

// ProviderSetup is transient host-owned installation or sign-in progress.
type ProviderSetup struct {
	Phase   string `json:"phase"`
	Version string `json:"version,omitempty"`
	URL     string `json:"url,omitempty"`
	Error   string `json:"error,omitempty"`
}

// ProviderCLIInstall is transient host-owned one-click CLI installation state.
type ProviderCLIInstall struct {
	PluginID    string `json:"pluginId"`
	Phase       string `json:"phase" tstype:"'idle' | 'installing' | 'cancelling' | 'installed' | 'cancelled' | 'failed'"`
	Version     string `json:"version,omitempty"`
	Log         string `json:"log,omitempty"`
	Error       string `json:"error,omitempty"`
	ProviderID  string `json:"providerId,omitempty"`
	LoginStatus string `json:"loginStatus,omitempty"`
}

type PermissionInfo struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	Description  *string `json:"description,omitempty"`
	Mode         string  `json:"mode,omitempty"` // Equivalent permission in another provider.
	NextTurnOnly bool    `json:"nextTurnOnly,omitempty"`
}

type ProviderCapabilities struct {
	Steering         bool `json:"steering"`
	Images           bool `json:"images"`
	Audio            bool `json:"audio,omitempty"`
	Files            bool `json:"files"`
	FileLinksOnly    bool `json:"fileLinksOnly,omitempty"`
	MultiRoot        bool `json:"multiRoot"`
	DirectoryContext bool `json:"directoryContext,omitempty"` // Additional paths can be included as context under the runtime's own permissions.
	MCP              bool `json:"mcp"`
	MCPToolSearch    bool `json:"mcpToolSearch,omitempty"`
	Skills           bool `json:"skills"`
	SkillContext     bool `json:"skillContext,omitempty"`
	Resume           bool `json:"resume"`
	Fork             bool `json:"fork,omitempty"`
	ForkTurn         bool `json:"forkTurn,omitempty"`
}

const (
	MaxAttachmentBytes           = 200 << 20
	MaxTotalAttachmentBytes      = 400 << 20
	MaxImageAttachmentBytes      = 5 << 20
	MaxTotalImageAttachmentBytes = 20 << 20
	MaxSingleShotAttachmentBytes = 20 << 20
	AttachmentUploadChunkBytes   = 1 << 20
)

type Attachment struct {
	ID        string `json:"id"`
	ChatID    string `json:"chatId"`
	Name      string `json:"name"`
	MediaType string `json:"mediaType"`
	Size      int64  `json:"size"`
}

type AttachmentUploadSession struct {
	UploadID string `json:"uploadId"`
	// When present, complete can be replayed to recover this attachment.
	AttachmentID string `json:"attachmentId,omitempty"`
	Name         string `json:"name"`
	Size         int64  `json:"size"`
	ChunkBytes   int    `json:"chunkBytes"`
	Offset       int64  `json:"offset"`
	ExpiresAt    string `json:"expiresAt"`
}

const (
	MaxTerminalSnippetBytes = 16 << 10
	MaxTerminalCommandBytes = 512
	MaxTerminalCwdBytes     = 1024
)

// Reference identifies a scoped file or skill, a local Lever object, a selected webpage element, or captured terminal output.
// Chat and Topic references both identify exactly one session. Offsets are UTF-16.
type Reference struct {
	ArgumentHint string           `json:"argumentHint,omitempty"`
	Kind         string           `json:"kind"`
	Name         string           `json:"name"`
	ID           string           `json:"id,omitempty"`
	DeviceID     string           `json:"deviceId,omitempty"`
	DeviceName   string           `json:"deviceName,omitempty"`
	Path         string           `json:"path"`
	Provider     string           `json:"provider,omitempty"`
	Description  string           `json:"description,omitempty"`
	Element      *BrowserElement  `json:"element,omitempty"`
	Terminal     *TerminalSnippet `json:"terminal,omitempty"`
	Secret       *SecretReference `json:"secret,omitempty"`
	Start        *int             `json:"start,omitempty"`
	End          *int             `json:"end,omitempty"`
}

// SecretReference describes an ephemeral or password-manager-resolved secret
// attached to a message. It carries display and lifecycle metadata only and
// never stores plaintext secret material.
type SecretReference struct {
	ID        string `json:"id"`
	Source    string `json:"source,omitempty" tstype:"'inline' | '1password'"`
	Hint      string `json:"hint,omitempty"`
	Provider  string `json:"provider,omitempty"`
	ExpiresAt string `json:"expiresAt,omitempty"`
	Revoked   bool   `json:"revoked,omitempty"`
}

type CreateEphemeralSecretInput struct {
	ChatID    string `json:"chatId,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
	Name      string `json:"name,omitempty"`
	Source    string `json:"source,omitempty" tstype:"'inline' | '1password'"`
	Value     string `json:"value"`
}

type SecretProvidersConfig struct {
	OnePassword *OnePasswordProviderConfig `json:"onePassword,omitempty"`
}

type OnePasswordProviderConfig struct {
	Enabled                  bool   `json:"enabled"`
	Mode                     string `json:"mode,omitempty" tstype:"'desktop' | 'service_account' | 'connect'"`
	Account                  string `json:"account,omitempty"`
	ConnectHost              string `json:"connectHost,omitempty"`
	HasServiceAccountToken   bool   `json:"hasServiceAccountToken,omitempty"`
	HasConnectToken          bool   `json:"hasConnectToken,omitempty"`
	ServiceAccountToken      string `json:"serviceAccountToken,omitempty"`
	ClearServiceAccountToken bool   `json:"clearServiceAccountToken,omitempty"`
	ConnectToken             string `json:"connectToken,omitempty"`
	ClearConnectToken        bool   `json:"clearConnectToken,omitempty"`
}

type OnePasswordProviderStatus struct {
	CLIInstalled bool   `json:"cliInstalled"`
	CLIVersion   string `json:"cliVersion,omitempty"`
	Ready        bool   `json:"ready"`
	Locked       bool   `json:"locked,omitempty"`
	Account      string `json:"account,omitempty"`
	Message      string `json:"message,omitempty"`
}

type SecretProvidersResponse struct {
	Config      SecretProvidersConfig     `json:"config"`
	OnePassword OnePasswordProviderStatus `json:"onePassword"`
}

type BrowserElement struct {
	URL      string `json:"url"`
	Tag      string `json:"tag"`
	Text     string `json:"text"`
	Selector string `json:"selector"`
}

type TerminalSnippet struct {
	TerminalID    string `json:"terminalId,omitempty"`
	Cwd           string `json:"cwd,omitempty"`
	Command       string `json:"command,omitempty"`
	ExitCode      *int   `json:"exitCode,omitempty"`
	Text          string `json:"text"`
	Lines         int    `json:"lines,omitempty"`
	Truncated     bool   `json:"truncated,omitempty"`
	SensitiveHint bool   `json:"sensitiveHint,omitempty"`
}

func (ref Reference) RequiresMCP() bool {
	return ref.MCPTool() != ""
}

func (ref Reference) MCPTool() string {
	switch ref.Kind {
	case "chat", "topic":
		return "read_chat_context"
	case "note", "workItem", "noteTask", "externalTask", "automationTask", "externalContext":
		return "read_reference"
	case "agent":
		return "delegate_start"
	}
	return ""
}

type RemoteDelegationSource struct {
	HubID      string `json:"hubId,omitempty"`
	SpaceID    string `json:"spaceId,omitempty"`
	DeviceID   string `json:"deviceId"`
	DeviceName string `json:"deviceName,omitempty"`
	AgentID    string `json:"agentId"`
	AgentName  string `json:"agentName,omitempty"`
	ChatID     string `json:"chatId"`
	SessionID  string `json:"sessionId"`
	RunID      string `json:"runId"`
}

type SessionHandoff struct {
	SessionID    string `json:"sessionId"`
	Kind         string `json:"kind"`
	UpToSequence int64  `json:"upToSequence"`
	UpToRunID    string `json:"upToRunId,omitempty"`
	Mode         string `json:"mode,omitempty" tstype:"'native' | 'handoff'"`
	TurnCount    int    `json:"turnCount,omitempty"`
}

type ForkSessionInput struct {
	UpToRunID     string `json:"upToRunId,omitempty"`
	WorkingCopyID string `json:"workingCopyId,omitempty"`
}

type InheritedRuns struct {
	Runs      []Run `json:"runs"`
	Total     int   `json:"total"`
	Truncated bool  `json:"truncated,omitempty"`
}

// TopicOpening stores the initial brief and origin for a standalone Topic created without an opening turn.
type TopicOpening struct {
	Brief           string `json:"brief"`
	OriginRunID     string `json:"originRunId,omitempty"`
	OriginSessionID string `json:"originSessionId,omitempty"`
	OriginTopic     bool   `json:"originTopic,omitempty"`
	AutoCreated     bool   `json:"autoCreated,omitempty"`
}

// ContextReset marks an in-stream context boundary inside a continuous logical session.
// Messages before AfterSequence remain visible and searchable in the transcript while
// the runtime begins a clean native session from this boundary.
type ContextReset struct {
	ID               string        `json:"id"`
	Epoch            int           `json:"epoch"`
	Mode             string        `json:"mode" tstype:"'summary' | 'clear'"`
	Trigger          string        `json:"trigger,omitempty" tstype:"'manual' | 'idle'"`
	AfterSequence    int64         `json:"afterSequence"`
	AfterRunID       string        `json:"afterRunId,omitempty"`
	Summary          string        `json:"summary,omitempty"`
	Bullets          []string      `json:"bullets,omitempty"`
	PreviousNativeID string        `json:"previousNativeId,omitempty"`
	PreviousContext  *ContextUsage `json:"previousContext,omitempty"`
	CreatedAt        string        `json:"createdAt"`
}

type ContextResetInput struct {
	Mode        string `json:"mode,omitempty" tstype:"'summary' | 'clear'"`
	ExpectEpoch *int   `json:"expectEpoch,omitempty"`
}

type ContextResetResult struct {
	Session Session      `json:"session"`
	Reset   ContextReset `json:"reset"`
}

// SessionEvidence stores a lightweight pinned verification status, preview link, or artifact on a Session.
type SessionEvidence struct {
	Key             string `json:"key"`
	Kind            string `json:"kind,omitempty" tstype:"'check' | 'preview' | 'link' | 'artifact'"`
	Label           string `json:"label"`
	Status          string `json:"status,omitempty" tstype:"'pending' | 'running' | 'passed' | 'failed' | 'info'"`
	Summary         string `json:"summary,omitempty"`
	URL             string `json:"url,omitempty"`
	Source          string `json:"source,omitempty"`
	Provider        string `json:"provider,omitempty"`
	ProviderKind    string `json:"providerKind,omitempty" tstype:"'github' | 'gitlab' | ''"`
	ProviderName    string `json:"providerName,omitempty"`
	Host            string `json:"host,omitempty"`
	Repo            string `json:"repo,omitempty"`
	PRNumber        int    `json:"prNumber,omitempty"`
	HeadSHA         string `json:"headSha,omitempty"`
	Stale           bool   `json:"stale,omitempty"`
	StaleReason     string `json:"staleReason,omitempty"`
	SupersededBySHA string `json:"supersededBySha,omitempty"`
	CheckedAt       string `json:"checkedAt,omitempty"`
	UpdatedAt       string `json:"updatedAt,omitempty"`
}

// SessionEvidenceInput upserts a pinned status or link on a Session.
type SessionEvidenceInput struct {
	SessionID string `json:"sessionId,omitempty"`
	Key       string `json:"key,omitempty"`
	Kind      string `json:"kind,omitempty" tstype:"'check' | 'preview' | 'link' | 'artifact'"`
	Label     string `json:"label"`
	Status    string `json:"status,omitempty" tstype:"'pending' | 'running' | 'passed' | 'failed' | 'info'"`
	Summary   string `json:"summary,omitempty"`
	URL       string `json:"url,omitempty"`
	Source    string `json:"source,omitempty"`
	Provider  string `json:"provider,omitempty"`
	Host      string `json:"host,omitempty"`
	Repo      string `json:"repo,omitempty"`
	PRNumber  int    `json:"prNumber,omitempty"`
	HeadSHA   string `json:"headSha,omitempty"`
}

type Session struct {
	Subagent           bool            `json:"subagent,omitempty"`
	Runtime            *SessionRuntime `json:"runtime,omitempty"`
	ProjectID          string          `json:"projectId,omitempty"`
	WorkingCopyID      string          `json:"workingCopyId,omitempty"`
	WorkingCopyName    string          `json:"workingCopyName,omitempty"`
	Title              string          `json:"title,omitempty"`
	Scope              `tstype:",extends"`
	ID                 string                  `json:"id"`
	ChatID             string                  `json:"chatId"`
	AgentID            string                  `json:"agentId"`
	Kind               string                  `json:"kind"`
	Source             string                  `json:"source,omitempty"`
	AutomationID       string                  `json:"automationId,omitempty"`
	TaskID             string                  `json:"taskId,omitempty"`
	DelegationSender   *DelegationSender       `json:"delegationSender,omitempty"`
	Channel            *ChannelOrigin          `json:"channel,omitempty"`
	NativeID           string                  `json:"nativeId"`
	Selection          Selection               `json:"selection"`
	ParentRunID        string                  `json:"parentRunId,omitempty"`
	DelegatedFrom      *RemoteDelegationSource `json:"delegatedFrom,omitempty"`
	DelegationDepth    int                     `json:"delegationDepth,omitempty"`
	DelegationMaxDepth int                     `json:"delegationMaxDepth,omitempty"`
	DelegationChain    []string                `json:"delegationChain,omitempty"`
	SourceRunID        string                  `json:"sourceRunId,omitempty"`
	Opening            *TopicOpening           `json:"opening,omitempty"`
	HandoffFrom        *SessionHandoff         `json:"handoffFrom,omitempty"`
	Comparison         *ComparisonOrigin       `json:"comparison,omitempty"`
	Evidences          []SessionEvidence       `json:"evidences,omitempty"`
	PRBinding          *SessionPRBinding       `json:"prBinding,omitempty"`
	ContextResets      []ContextReset          `json:"contextResets,omitempty"`
	QueuePaused        bool                    `json:"queuePaused,omitempty"`
	CreatedAt          string                  `json:"createdAt"`
}

func (s Session) EffectiveDelegationDepth() int {
	if s.ParentRunID == "" && s.DelegatedFrom == nil {
		return 0
	}
	if s.DelegationDepth > 0 {
		return s.DelegationDepth
	}
	return 1
}

func (s Session) DelegationDepthAllowsMore() bool {
	if s.ParentRunID == "" && s.DelegatedFrom == nil {
		return true
	}
	return s.DelegationMaxDepth > s.EffectiveDelegationDepth()
}

type Item struct {
	ID         string            `json:"id"`
	Kind       string            `json:"kind"`
	Phase      ItemPhase         `json:"phase,omitempty"`
	Title      string            `json:"title"`
	Text       string            `json:"text"`
	Status     string            `json:"status"`
	ToolAction ToolAction        `json:"toolAction,omitempty"`
	ExitCode   *int              `json:"exitCode,omitempty"`
	Message    *Message          `json:"message,omitempty"`
	Subagent   *SubagentActivity `json:"subagent,omitempty"`
	Citations  []Citation        `json:"citations,omitempty"`
	ImageFiles []ImageFile       `json:"imageFiles,omitempty"`
	DetailIDs  []string          `json:"detailIds,omitempty"` // Text available on demand in a history response.
	ToolInput  string            `json:"-"`                   // In-memory raw tool input consumed by loop guardrail; never persisted.
}

type ItemPhase string

const (
	ItemPhaseCommentary ItemPhase = "commentary"
	ItemPhaseFinal      ItemPhase = "final"
)

// ImageFile identifies a local image generated, returned, or inspected by an item.
type ImageFile struct {
	Path string `json:"path"`
	Name string `json:"name,omitempty"`
}

// Citation anchors one or more web sources at a UTF-16 offset in Item.Text.
type Citation struct {
	Offset  int              `json:"offset"`
	Sources []CitationSource `json:"sources"`
}

type CitationSource struct {
	Title string `json:"title,omitempty"`
	URL   string `json:"url"`
}

type ToolAction string

const (
	ToolActionCommand ToolAction = "command"
	ToolActionEdit    ToolAction = "edit"
	ToolActionImage   ToolAction = "image"
	ToolActionList    ToolAction = "list"
	ToolActionRead    ToolAction = "read"
	ToolActionSearch  ToolAction = "search"
)

type SubagentActivity struct {
	Model      string `json:"model,omitempty"`
	Prompt     string `json:"prompt,omitempty"`
	Progress   string `json:"progress,omitempty"`
	StartedAt  string `json:"startedAt"`
	FinishedAt string `json:"finishedAt,omitempty"`
}

// Message is user input embedded at its delivery position in an active run.
type Message struct {
	ID          string        `json:"id"`
	Input       string        `json:"input"`
	Attachments []Attachment  `json:"attachments"`
	References  []Reference   `json:"references,omitempty"`
	Quote       *MessageQuote `json:"quote,omitempty"`
	CreatedAt   string        `json:"createdAt"`
}

// MessageQuote keeps the referenced message separate from the reply text.
// Author and Text are resolved from the source run when the reply is accepted.
type MessageQuote struct {
	RunID  string `json:"runId"`
	Role   string `json:"role"`
	Author string `json:"author"`
	Text   string `json:"text"`
}

// CreatedAgent records the result and idempotency key of an Agent creation in a Run.
type CreatedAgent struct {
	AgentID    string `json:"agentId"`
	Name       string `json:"name"`
	RequestKey string `json:"requestKey"`
	InputHash  string `json:"inputHash"`
}

// CreatedTopic records the result and idempotency key of a Topic creation in a Run.
type CreatedTopic struct {
	SessionID  string `json:"sessionId"`
	ChatID     string `json:"chatId"`
	Title      string `json:"title"`
	RequestKey string `json:"requestKey"`
	InputHash  string `json:"inputHash"`
}

// BackgroundTask describes an asynchronous task (shell command, detached
// subagent, schedule, or monitor) owned by a run while awaiting callback.
type BackgroundTask struct {
	ID             string `json:"id"`
	Kind           string `json:"kind" tstype:"'command' | 'subagent' | 'schedule' | 'monitor'"`
	Title          string `json:"title"`
	Command        string `json:"command,omitempty"`
	Status         string `json:"status" tstype:"'running' | 'quiet' | 'completed' | 'stopped' | 'interrupted' | 'failed'"`
	StartedAt      string `json:"startedAt,omitempty"`
	SilentSince    string `json:"silentSince,omitempty"`
	RedirectTarget string `json:"redirectTarget,omitempty"`
	OutputPreview  string `json:"outputPreview,omitempty"`
	CanStop        bool   `json:"canStop,omitempty"`
	AutoCallback   bool   `json:"autoCallback,omitempty"`
	DetailID       string `json:"detailId,omitempty"`
}

type Run struct {
	ID                      string         `json:"id"`
	CommandID               string         `json:"commandId,omitempty"`
	SessionID               string         `json:"sessionId"`
	ChatID                  string         `json:"chatId"`
	AgentID                 string         `json:"agentId"`
	ComparisonID            string         `json:"comparisonId,omitempty"`
	AutomationID            string         `json:"automationId,omitempty"`
	MemoryReview            string         `json:"memoryReview,omitempty" tstype:"'' | 'review' | 'auto'"`
	MemoryReviewCeiling     int64          `json:"memoryReviewCeiling,omitempty"`
	Quiet                   bool           `json:"quiet,omitempty"`
	QuietFailure            bool           `json:"quietFailure,omitempty"`
	AutoWakeReceipt         bool           `json:"autoWakeReceipt,omitempty"` // Child run auto-wakes its parent conversation with a receipt; suppress duplicate terminal alerts.
	NotifyPromoted          bool           `json:"notifyPromoted,omitempty"`  // Explicit request for a generic completion alert.
	CustomNotified          bool           `json:"customNotified,omitempty"` // Run emitted a custom lever run notify alert; skip redundant generic completion alert.
	LocalDelegation         bool           `json:"localDelegation,omitempty"`
	DisableWriteTools       bool           `json:"disableWriteTools,omitempty"`
	MaxPermissionMode       string         `json:"maxPermissionMode,omitempty"`
	Task                    *RunTask       `json:"task,omitempty"`
	TaskCompletionRequested bool           `json:"taskCompletionRequested,omitempty"` // Explicit delivery requested by this execution.
	Sequence                int64          `json:"sequence"`                          // Position in the conversation timeline.
	PreviousUnreadSequence  *int64         `json:"previousUnreadSequence,omitempty"`
	UnreadSequence          int64          `json:"unreadSequence,omitempty"`          // Event sequence when this turn last surfaced an unread result or pending request.
	Input                   string         `json:"input"`
	ChannelPrompt           string         `json:"channelPrompt,omitempty"`  // Additional instructions captured when a personal channel accepts this turn.
	ChannelContext          string         `json:"channelContext,omitempty"` // External conversation context attached by a personal channel; passed to the runtime without polluting visible titles.
	Selection               Selection      `json:"selection"`
	PermissionMutable       bool           `json:"permissionMutable,omitempty"`
	AllowApprovals          bool           `json:"allowApprovals,omitempty"`
	Attachments             []Attachment   `json:"attachments"`
	References              []Reference    `json:"references,omitempty"`
	Quote                   *MessageQuote  `json:"quote,omitempty"`
	Handoff                 bool           `json:"handoff"`
	Status                  string         `json:"status"`
	Superseded              bool           `json:"superseded,omitempty"` // Excluded from the active conversation.
	Items                   []Item         `json:"items"`
	StepCount               int            `json:"stepCount,omitempty"` // Omitted non-text/non-user steps count when projected lazily.
	CreatedAgents           []CreatedAgent       `json:"createdAgents,omitempty"`
	CreatedTopics           []CreatedTopic       `json:"createdTopics,omitempty"`
	Notifications           []ScriptNotification `json:"notifications,omitempty"`
	Error                   string         `json:"error,omitempty"`
	CreatedAt               string         `json:"createdAt"`
	StartedAt               string         `json:"startedAt,omitempty"`
	FinishedAt              string         `json:"finishedAt,omitempty"`
	// A nil native turn ID permits lookup by the original client message ID.
	// An empty ID records a continuation whose delivery has yet to be confirmed.
	NativeTurnID          *string             `json:"nativeTurnId,omitempty"`
	CanPause              bool                `json:"canPause,omitempty"`
	ModelQueuePosition    *int                `json:"modelQueuePosition,omitempty"` // Zero means queued without a known position.
	CanFinishWaiting      bool                `json:"canFinishWaiting,omitempty"`
	BackgroundTasks       []BackgroundTask    `json:"backgroundTasks,omitempty"`
	BackgroundOutcome     string              `json:"backgroundOutcome,omitempty" tstype:"'' | 'completed' | 'stopped' | 'timed_out' | 'interrupted'"`
	CanSteer              bool                `json:"canSteer,omitempty"`
	SteerPending          bool                `json:"steerPending,omitempty"`
	PauseRequested        bool                `json:"pauseRequested,omitempty"`
	Continued             bool                `json:"continued,omitempty"`
	ContinuationCommandID string              `json:"continuationCommandId,omitempty"`
	ResumeAfterShutdown   bool                `json:"resumeAfterShutdown,omitempty"`
	AutoRetryAt           string              `json:"autoRetryAt,omitempty"`
	AutoRetryCount        int                 `json:"autoRetryCount,omitempty"`
	AutoRetryReason       string              `json:"autoRetryReason,omitempty" tstype:"'' | 'transient' | 'usage_limit'"`
	Guardrail             *RunGuardrail       `json:"guardrail,omitempty"`
	Operation             string              `json:"operation,omitempty"`
	Delivery              string              `json:"delivery,omitempty"`
	SteerRunID            string              `json:"steerRunId,omitempty"`
	AfterRunIDs           []string            `json:"afterRunIds,omitempty"`
	WaitingOn             []RunDependency     `json:"waitingOn,omitempty"`
	ScopePaths            []string            `json:"scopePaths,omitempty"`
	Diff                  *RunDiffSummary     `json:"diff,omitempty"`
	TurnDiff              *TurnPatch          `json:"turnDiff,omitempty"`
	Changes               []RunChanges        `json:"changes,omitempty"`
	Channel               *ChannelTurn        `json:"channel,omitempty"`
	DelegationReceipts    []DelegationReceipt `json:"delegationReceipts,omitempty"`
}

// RunDependency is the live status projection of an upstream run this turn waits on.
type RunDependency struct {
	RunID     string `json:"runId"`
	SessionID string `json:"sessionId"`
	ChatID    string `json:"chatId"`
	AgentID   string `json:"agentId"`
	Topic     bool   `json:"topic,omitempty"`
	Title     string `json:"title"`
	Status    string `json:"status"`
	Blocked   bool   `json:"blocked,omitempty"`
}

func (run Run) UserMessage() *Message {
	return &Message{ID: run.ID, Input: run.Input, Attachments: run.Attachments, References: run.References, Quote: run.Quote, CreatedAt: run.CreatedAt}
}

// RunDiffSummary is a path-free aggregate of files edited during a run,
// projected onto peer responses when raw TurnDiff/Changes are stripped.
type RunDiffSummary struct {
	Files     int `json:"files,omitempty"`
	Additions int `json:"additions,omitempty"`
	Deletions int `json:"deletions,omitempty"`
}

// TurnPatch summarizes the native Codex diff. The raw patch is stored separately
// from chat history. Paths in it are relative to the runtime cwd or absolute.
type TurnPatch struct {
	Root     Root       `json:"root"`
	Reported bool       `json:"reported"`
	Files    []DiffFile `json:"files"`
	Error    string     `json:"error,omitempty"`
}

// TurnReview pins both review sources to the same execution for subsequent file requests.
type TurnReview struct {
	RunID    string       `json:"runId"`
	TurnDiff *TurnPatch   `json:"turnDiff,omitempty"`
	Changes  []RunChanges `json:"changes"`
}

// RunChanges summarizes workspace edits for one execution, independently of
// HEAD and the user's staging area. Roots follow the session's scope.
// Before, After, GitDir, and Relative are legacy fields retained only to read
// snapshots recorded by older builds.
type RunChanges struct {
	GitDir    string     `json:"gitDir,omitempty"`
	Relative  string     `json:"relative,omitempty"`
	Root      Root       `json:"root"`
	Before    string     `json:"before,omitempty"`
	After     string     `json:"after,omitempty"`
	Available bool       `json:"available,omitempty"`
	Truncated bool       `json:"truncated,omitempty"`
	Files     []DiffFile `json:"files"`
	Error     string     `json:"error,omitempty"`
}

type DiffFile struct {
	Path      string `json:"path"`
	Status    string `json:"status"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Binary    bool   `json:"binary,omitempty"`
}

type GitCommit struct {
	Hash        string `json:"hash"`
	Subject     string `json:"subject"`
	CommittedAt string `json:"committedAt,omitempty"`
}

type GitRootSummary struct {
	Root      Root   `json:"root"`
	Branch    string `json:"branch,omitempty"`
	Head      string `json:"head,omitempty"`
	Upstream  string `json:"upstream,omitempty"`
	Ahead     int    `json:"ahead,omitempty"`
	Behind    int    `json:"behind,omitempty"`
	Files     int    `json:"files"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Truncated bool   `json:"truncated,omitempty"`
	Error     string `json:"error,omitempty"`
}

type GitBranch struct {
	Name string `json:"name"`
	Ref  string `json:"ref"`
}

type GitBranches struct {
	Branches    []GitBranch `json:"branches"`
	Current     string      `json:"current"`
	DefaultBase string      `json:"defaultBase"`
}

type QuestionOption struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Preview     string `json:"preview,omitempty"`
	Recommended bool   `json:"recommended,omitempty"`
}

type Question struct {
	ID               string           `json:"id"`
	Header           string           `json:"header,omitempty"`
	Text             string           `json:"text"`
	ActionURL        string           `json:"actionUrl,omitempty"`
	ActionLabel      string           `json:"actionLabel,omitempty"`
	Options          []QuestionOption `json:"options"`
	Multiple         bool             `json:"multiple"`
	AllowAttachments bool             `json:"allowAttachments,omitempty"`
	AllowCustom      *bool            `json:"allowCustom,omitempty"`
	Required         *bool            `json:"required,omitempty"`
	InitialAnswer    string           `json:"initialAnswer,omitempty"`
	Placeholder      string           `json:"placeholder,omitempty"`
	InputType        string           `json:"inputType,omitempty"`
	Secret           bool             `json:"secret,omitempty"`
}

func (q Question) IsRequired() bool {
	return q.Required == nil || *q.Required
}

func (q Question) AllowsCustom() bool {
	return q.AllowCustom == nil || *q.AllowCustom
}

type RequestClarification struct {
	ID         string `json:"id"`
	Question   string `json:"question"`
	Answer     string `json:"answer,omitempty"`
	Status     string `json:"status" tstype:"'pending' | 'answered' | 'failed'"`
	Error      string `json:"error,omitempty"`
	CreatedAt  string `json:"createdAt"`
	AnsweredAt string `json:"answeredAt,omitempty"`
}

type Request struct {
	UnreadSequence         int64  `json:"unreadSequence,omitempty"`
	PreviousUnreadSequence *int64 `json:"previousUnreadSequence,omitempty"`

	NodeID            string                 `json:"nodeId,omitempty"`
	AnsweredByUserID  string                 `json:"answeredByUserId,omitempty"`
	ID                string                 `json:"id"`
	RunID             string                 `json:"runId"`
	ChatID            string                 `json:"chatId"`
	SessionID         string                 `json:"sessionId"`
	Kind              string                 `json:"kind"`
	Title             string                 `json:"title"`
	Detail            string                 `json:"detail"`
	DelegationAgentID string                 `json:"delegationAgentId,omitempty"`
	SubagentID        string                 `json:"subagentId,omitempty"`
	Questions         []Question             `json:"questions"`
	Options           []RequestOption        `json:"options,omitempty"`
	AllowOnce         *Answer                `json:"allowOnce,omitempty"`
	NoTimeout         bool                   `json:"noTimeout,omitempty"`
	ExpiresAt         string                 `json:"expiresAt,omitempty"`
	AutoAnswered      bool                   `json:"autoAnswered,omitempty"`
	Clarifications    []RequestClarification `json:"clarifications,omitempty"`
	Status            string                 `json:"status"`
	Answer            *Answer                `json:"answer,omitempty"`
}

type RequestOption struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Allow bool   `json:"allow"`
}

type Answer struct {
	AttachmentIDs map[string][]string `json:"attachmentIds,omitempty"`
	Allow         bool                `json:"allow"`
	Answers       map[string][]string `json:"answers"`
	OptionID      string              `json:"optionId,omitempty"`
}

type ResultReceipt struct {
	RunID    string `json:"runId"`
	Sequence int64  `json:"sequence"`
}

type SendInput struct {
	ReadResult *ResultReceipt `json:"readResult,omitempty"`

	SharedScope          *SharedScope  `json:"sharedScope,omitempty"`
	WorkingCopyID        string        `json:"workingCopyId,omitempty"`
	CommandID            string        `json:"commandId"`
	ChatID               string        `json:"chatId"`
	AgentID              string        `json:"agentId,omitempty"`
	Operation            string        `json:"operation"`
	SessionID            string        `json:"sessionId,omitempty"`
	Text                 string        `json:"text"`
	Selection            *Selection    `json:"selection,omitempty"`
	AttachmentIDs        []string      `json:"attachmentIds,omitempty"`
	References           []Reference   `json:"references,omitempty"`
	Quote                *MessageQuote `json:"quote,omitempty"`
	Delivery             string        `json:"delivery,omitempty"`
	SteerRunID           string        `json:"steerRunId,omitempty"`
	AfterRunIDs          []string      `json:"afterRunIds,omitempty"`
	EditRunID            string        `json:"editRunId,omitempty"`
	ReplaceRunID         string        `json:"replaceRunId,omitempty"`
	HandoffFromSessionID string        `json:"handoffFromSessionId,omitempty"`
	ReferenceSource      bool          `json:"referenceSource,omitempty"`
	Quiet                bool          `json:"quiet,omitempty"`
}

type TimelineEntry struct {
	SessionID     string `json:"sessionId"`
	RunID         string `json:"runId"`
	Kind          string `json:"kind"`
	Sequence      int64  `json:"sequence"`
	ReplyCount    int    `json:"replyCount"`
	ComparisonID  string `json:"comparisonId,omitempty"`
	SourceTopicID string `json:"sourceTopicId,omitempty"`
}

type SyncCursor struct {
	Epoch    string `json:"epoch"`
	Sequence int64  `json:"sequence"`
}

type ChatView struct {
	Chat          Chat               `json:"chat"`
	Sessions      []Session          `json:"sessions"`
	Entries       []TimelineEntry    `json:"entries"`
	Runs          []Run              `json:"runs"`
	TopicPreviews map[string][]Run   `json:"topicPreviews,omitempty"`
	Requests      []Request          `json:"requests"`
	Comparisons   []Comparison       `json:"comparisons,omitempty"`
	Cursor        int64              `json:"cursor"`
	SyncCursor    *SyncCursor        `json:"syncCursor,omitempty"`
	HasMore       bool               `json:"hasMore"`
	NextAfter     int64              `json:"nextAfter,omitempty"`
}

// AgentTopicsView is a paginated timeline of Topic sessions across an Agent's
// Chats, ordered chronologically by each Topic root run's creation position.
type AgentTopicsView struct {
	AgentID       string           `json:"agentId"`
	Chats         []Chat           `json:"chats"`
	Sessions      []Session        `json:"sessions"`
	Entries       []TimelineEntry  `json:"entries"`
	Runs          []Run            `json:"runs"`
	TopicPreviews map[string][]Run `json:"topicPreviews,omitempty"`
	Requests      []Request        `json:"requests"`
	Comparisons   []Comparison     `json:"comparisons,omitempty"`
	Delegations   *ChatDelegations `json:"delegations,omitempty"`
	Cursor        int64            `json:"cursor"`
	SyncCursor    *SyncCursor      `json:"syncCursor,omitempty"`
	HasMore       bool             `json:"hasMore"`
	NextAfter     int64            `json:"nextAfter,omitempty"`
}

type SessionView struct {
	Session Session      `json:"session"`
	Root    *Run         `json:"root,omitempty"`
	Source  *TopicSource `json:"source,omitempty"`
}

// TopicSource is the visible dialogue from a Topic's original Chat turn.
type TopicSource struct {
	Message    Message `json:"message"`
	Items      []Item  `json:"items"`
	FinishedAt string  `json:"finishedAt"`
}

type TopicSummary struct {
	ID        string `json:"id"`
	RootRunID string `json:"rootRunId,omitempty"`
	Title     string `json:"title"`
	Status    string `json:"status,omitempty"`
	CreatedAt string `json:"createdAt"`
}

type ChatTopicsPage struct {
	Topics     []TopicSummary `json:"topics"`
	NextBefore int64          `json:"nextBefore,omitempty"`
}

type MessageMatch struct {
	NodeID    string             `json:"nodeId,omitempty"`
	NodeName  string             `json:"nodeName,omitempty"`
	AgentID   string             `json:"agentId,omitempty"`
	ChatID    string             `json:"chatId"`
	TopicID   string             `json:"topicId,omitempty"`
	RunID     string             `json:"runId"`
	CreatedAt string             `json:"createdAt,omitempty"`
	Text      string             `json:"text"`
	Preview   []MessageMatchPart `json:"preview,omitempty"`
}

type ConversationFindMatch struct {
	EntryID      string `json:"entryId"`
	AnchorID     string `json:"anchorId,omitempty"`
	SubSessionID string `json:"subSessionId,omitempty"`
	Count        int    `json:"count"`
}

type MessageMatchPart struct {
	Text      string   `json:"text"`
	Tags      []string `json:"tags,omitempty"`
	Highlight bool     `json:"highlight,omitempty"`
}

type SessionRuns struct {
	Runs        []Run        `json:"runs"`
	Requests    []Request    `json:"requests,omitempty"`
	Cursor      int64        `json:"cursor"`
	SyncCursor  *SyncCursor  `json:"syncCursor,omitempty"`
	NextBefore  int64        `json:"nextBefore,omitempty"`
	NextAfter   int64        `json:"nextAfter,omitempty"`
	SessionView *SessionView `json:"sessionView,omitempty"`
}

type ProviderInfo struct {
	ContributionName string `json:"contributionName,omitempty"`
	LoginStatus      string `json:"loginStatus,omitempty"` // signedIn, signedOut, or omitted when unconfirmed.
	Available        bool   `json:"available"`
	Provider         `tstype:",extends"`
	Path             string               `json:"path"`
	Version          string               `json:"version"`
	Installed        bool                 `json:"installed"`
	CanLogin         bool                 `json:"canLogin,omitempty"`
	HasAPIKey        bool                 `json:"hasApiKey,omitempty"`
	ReportsUsage     bool                 `json:"reportsUsage"`
	Auth             string               `json:"auth"`
	ConfigPath       string               `json:"configPath,omitempty"`
	Error            string               `json:"error,omitempty"`
	Capabilities     ProviderCapabilities `json:"capabilities"`
}

type UsageWindow struct {
	ID          string  `json:"id"`
	Group       string  `json:"group,omitempty"`
	Minutes     int     `json:"minutes,omitempty"`
	UsedPercent float64 `json:"usedPercent"`
	ResetsAt    string  `json:"resetsAt,omitempty"`
}

type ProviderUsage struct {
	Windows      []UsageWindow `json:"windows"`
	SampledAt    string        `json:"sampledAt,omitempty"`
	Stale        bool          `json:"stale,omitempty"` // The reading is older than the freshness threshold or the latest refresh failed.
	AccountKey   string        `json:"accountKey,omitempty"`
	AccountLabel string        `json:"accountLabel,omitempty"`
	Plan         string        `json:"plan,omitempty"`
}

// Plugin installations retain their identity after uninstall so conversations
// can display their original provider without executing uninstalled code.
type Plugin struct {
	ID           string         `json:"id"`
	Manifest     PluginManifest `json:"manifest"`
	Enabled      bool           `json:"enabled"`
	Installed    bool           `json:"installed"`
	Builtin      bool           `json:"builtin"`
	Directory    string         `json:"directory"`
	Revision     int64          `json:"revision,omitempty"`
	Current      *PluginRelease `json:"current,omitempty"`
	Previous     *PluginRelease `json:"previous,omitempty"`
	UpdatePolicy string         `json:"updatePolicy,omitempty" tstype:"'inherit' | 'auto' | 'notify' | 'manual'"`
}

// Ref is the resolved branch or tag name, or a full commit for a pinned revision.
type PluginGitSource struct {
	URL  string `json:"url"`
	Path string `json:"path,omitempty"`
	Ref  string `json:"ref"`
	Kind string `json:"kind" tstype:"'branch' | 'tag' | 'commit'"`
}

type PluginRelease struct {
	Source  PluginGitSource `json:"source"`
	Commit  string          `json:"commit"`
	Tree    string          `json:"tree"`
	Version string          `json:"version"`
	Package string          `json:"package"`
}

type PluginPreview struct {
	ID       string         `json:"id"`
	Manifest PluginManifest `json:"manifest"`
	Release  PluginRelease  `json:"release"`
	Blockers []string       `json:"blockers"`
}

type PluginPreviewInput struct {
	URL      string `json:"url,omitempty"`
	Ref      string `json:"ref,omitempty"`
	Path     string `json:"path,omitempty"`
	Commit   string `json:"commit,omitempty"`
	Revision int64  `json:"revision,omitempty"`
}

type PluginUpdate struct {
	Available bool   `json:"available"`
	Commit    string `json:"commit"`
}

type PluginManifest struct {
	ManifestVersion int                 `json:"manifestVersion"`
	ID              string              `json:"id"`
	Name            string              `json:"name"`
	Version         string              `json:"version"`
	Description     string              `json:"description,omitempty"`
	Contributes     PluginContributions `json:"contributes"`
}

type PluginContributions struct {
	Providers       []ProviderContribution       `json:"providers"`
	TaskSources     []TaskSourceContribution     `json:"taskSources,omitempty"`
	Channels        []ChannelContribution        `json:"channels,omitempty"`
	EventSources    []EventSourceContribution    `json:"eventSources,omitempty"`
	ResourceSources []ResourceSourceContribution `json:"resourceSources,omitempty"`
	GitForges       []GitForgeContribution       `json:"gitForges,omitempty"`
	Views           []ViewContribution           `json:"views,omitempty"`
}

type GitForgeContribution struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Driver  string   `json:"driver,omitempty"`
	Command string   `json:"command,omitempty"`
	Hosts   []string `json:"hosts"`
	Kind    string   `json:"kind,omitempty" tstype:"'gitlab' | 'github' | ''"`
}

type EventSourceContribution struct {
	ID      string             `json:"id"`
	Name    string             `json:"name"`
	Driver  string             `json:"driver,omitempty"`
	Command string             `json:"command,omitempty"`
	Fields  []EventSourceField `json:"fields"`
}

type EventSourceField struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Kind        string `json:"kind" tstype:"'text' | 'secret'"`
	Required    bool   `json:"required,omitempty"`
	Default     string `json:"default,omitempty"`
	Placeholder string `json:"placeholder,omitempty"`
}

type ChannelCapabilities struct {
	DM              bool `json:"dm,omitempty"`
	Group           bool `json:"group,omitempty"`
	Threads         bool `json:"threads,omitempty"`
	EditMessage     bool `json:"editMessage,omitempty"`
	Reactions       bool `json:"reactions,omitempty"`
	History         bool `json:"history,omitempty"`
	ListChats       bool `json:"listChats,omitempty"`
	Contacts        bool `json:"contacts,omitempty"`
	MediaInbound    bool `json:"mediaInbound,omitempty"`
	MediaOutbound   bool `json:"mediaOutbound,omitempty"`
	ProactiveSend   bool `json:"proactiveSend,omitempty"`
	MaxMessageChars int  `json:"maxMessageChars,omitempty"`
}

type ChannelContribution struct {
	ID           string               `json:"id"`
	Name         string               `json:"name"`
	Driver       string               `json:"driver,omitempty"`
	Command      string               `json:"command,omitempty"`
	Icon         string               `json:"icon,omitempty"`
	Fields       []EventSourceField   `json:"fields,omitempty"`
	Capabilities *ChannelCapabilities `json:"capabilities,omitempty"`
	SetupGuide   string               `json:"setupGuide,omitempty"`
}

type TaskSourceContribution struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Driver        string `json:"driver,omitempty"`
	Command       string `json:"command,omitempty"`
	MultiInstance bool   `json:"multiInstance,omitempty"`
	CustomName    bool   `json:"customName,omitempty"`
}

type ProviderContribution struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Driver  string   `json:"driver"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

type Overview struct {
	Cursor             int64              `json:"cursor"`
	SyncCursor         *SyncCursor        `json:"syncCursor,omitempty"`
	Agents             []Agent            `json:"agents"`
	Projects           []Project          `json:"projects"`
	Chats              []Chat             `json:"chats"`
	Conversations      []Conversation     `json:"conversations"`
	Runs               []Run              `json:"runs"`
	Requests           []Request          `json:"requests"`
	DelegationSettings DelegationSettings `json:"delegationSettings"`
	PermissionSettings PermissionSettings `json:"permissionSettings"`
	QuestionSettings   QuestionSettings   `json:"questionSettings"`
	AutoRetrySettings    AutoRetrySettings    `json:"autoRetrySettings"`
	GuardrailSettings    GuardrailSettings    `json:"guardrailSettings"`
	KeepAwakeSettings    KeepAwakeSettings    `json:"keepAwakeSettings"`
	ChangeActionSettings ChangeActionSettings `json:"changeActionSettings"`
	LastSelection        *Selection           `json:"lastSelection,omitempty"`
	DataDir            string             `json:"dataDir"`
	HomeDir            string             `json:"homeDir"`
	DeviceID           string             `json:"deviceId"`
	DeviceName         string             `json:"deviceName"`
	Platform           string             `json:"platform"`
	HasProviders       bool               `json:"hasProviders,omitempty"`
}

type Event struct {
	ReadAheadChanged bool `json:"readAheadChanged,omitempty"`

	Progress             *TextProgress `json:"progress,omitempty"`
	ReadSequence         int64         `json:"readSequence,omitempty"`
	ReadAt               int64         `json:"readAt,omitempty"`
	ManualUnreadSequence int64         `json:"manualUnreadSequence,omitempty"`
	ClearedSequence      int64         `json:"clearedSequence,omitempty"`
	ClearedAt            int64         `json:"clearedAt,omitempty"`
	NodeID          string        `json:"nodeId,omitempty"` // Assigned by the multi-device HTTP gateway.
	Epoch           string        `json:"epoch,omitempty"`  // Durable SQLite db_epoch for monotonic reset detection.

	SessionID       string              `json:"sessionId,omitempty"`
	RunID           string              `json:"runId,omitempty"`
	RunStatus       string              `json:"runStatus,omitempty"`
	RunWaiting      bool                `json:"runWaiting,omitempty"`
	RunModelQueuePosition *int                `json:"runModelQueuePosition,omitempty"`
	RunCanPause     bool                `json:"runCanPause,omitempty"`
	RequestID       string              `json:"requestId,omitempty"`
	Sequence     int64               `json:"sequence"`
	Type            string              `json:"type"`
	AgentID         string              `json:"agentId,omitempty"`
	AutomationID    string              `json:"automationId,omitempty"`
	ChatID          string              `json:"chatId,omitempty"`
	TaskNoteID      string              `json:"taskNoteId,omitempty"`
	TaskNoteVersion string              `json:"taskNoteVersion,omitempty"`
	Run             *Run                `json:"run,omitempty"`
	Request      *Request            `json:"request,omitempty"`
	Conversation       *Conversation       `json:"conversation,omitempty"`
	Runtime            *SessionRuntime     `json:"runtime,omitempty"`
	TaskReminder       *TaskReminderNotice `json:"taskReminder,omitempty"`
	ScriptDecision     *ScriptDecision     `json:"scriptDecision,omitempty"`
	ScriptNotification *ScriptNotification `json:"scriptNotification,omitempty"`
}

type FileEntry struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	Directory  bool   `json:"directory"`
	Size       int64  `json:"size"`
	GitIgnored bool   `json:"gitIgnored,omitempty"`
}

type FileContent struct {
	Path      string `json:"path"`
	Content   string `json:"content"`
	Truncated bool   `json:"truncated"`
	Version   string `json:"version"`
}

type FileWrite struct {
	Content  string `json:"content"`
	Version  string `json:"version"`
	RootPath string `json:"rootPath"`
}

type FileMatch struct {
	RootID    string `json:"rootId"`
	Path      string `json:"path"`
	Line      int    `json:"line"`
	Column    int    `json:"column"`
	EndColumn int    `json:"endColumn"`
	Text      string `json:"text"`
}

type FileSearch struct {
	Matches         []FileMatch     `json:"matches"`
	Truncated       bool            `json:"truncated"`
	TruncatedReason string          `json:"truncatedReason,omitempty"`
	CappedFiles     map[string]bool `json:"cappedFiles,omitempty"`
}

type DiffResult struct {
	Repository string     `json:"repository"`
	Patch      string     `json:"patch"`
	Untracked  []string   `json:"untracked"`
	Files      []DiffFile `json:"files"`
	SingleFile bool       `json:"singleFile"`
}

type Delegation struct {
	ID              string   `json:"id"`
	ParentSessionID string   `json:"parentSessionId,omitempty"`
	ParentRunID     string   `json:"parentRunId"`
	HubID           string   `json:"hubId,omitempty"`
	SpaceID         string   `json:"spaceId,omitempty"`
	DeviceID        string   `json:"deviceId,omitempty"`
	DeviceName      string   `json:"deviceName,omitempty"`
	AgentID         string   `json:"agentId,omitempty"`
	AgentName       string   `json:"agentName,omitempty"`
	SessionID       string   `json:"sessionId"`
	ChatID          string   `json:"chatId"`
	RunID           string   `json:"runId"`
	RunIDs          []string `json:"runIds,omitempty"`
	Turn            int      `json:"turn,omitempty"`
	Workspace       string   `json:"workspace,omitempty"`
	WorkingCopyID   string   `json:"workingCopyId,omitempty"`
	WorkingCopyName string   `json:"workingCopyName,omitempty"`
	AutoWake        bool     `json:"autoWake,omitempty"`
}

const DelegationCommandPrefix = "delegate:"

type DelegationTarget struct {
	RunLocation `tstype:",extends"`
	HubID       string `json:"hubId,omitempty"`
	SpaceID     string `json:"spaceId,omitempty"`
	DeviceID    string `json:"deviceId,omitempty"`
	DeviceName  string `json:"deviceName,omitempty"`
	AgentID     string `json:"agentId"`
	AgentName   string `json:"agentName,omitempty"`
	Title       string `json:"title"`
}

type DelegatedRun struct {
	Subagent         bool `json:"subagent,omitempty"`
	DelegationTarget `tstype:",extends"`
	DelegationID     string    `json:"delegationId,omitempty"`
	ParentSessionID  string    `json:"parentSessionId,omitempty"`
	RemoteRowID      string    `json:"remoteRowId,omitempty"`
	Status           string    `json:"status"`
	Turn             int       `json:"turn,omitempty"`
	Turns            int       `json:"turns,omitempty"`
	Provider         string    `json:"provider,omitempty"`
	Model            string    `json:"model,omitempty"`
	Workspace        string    `json:"workspace,omitempty"`
	WorkingCopyName  string    `json:"workingCopyName,omitempty"`
	Summary            string    `json:"summary,omitempty"`
	ReceiptCompletedAt string    `json:"receiptCompletedAt,omitempty"`
	RemoteRequests     []Request `json:"remoteRequests,omitempty"`
}

type DelegationReceipt struct {
	SubagentModel string `json:"subagentModel,omitempty"`
	DelegationID  string `json:"delegationId"`
	HubID         string `json:"hubId,omitempty"`
	SpaceID       string `json:"spaceId,omitempty"`
	DeviceID      string `json:"deviceId,omitempty"`
	DeviceName    string `json:"deviceName,omitempty"`
	AgentID       string `json:"agentId"`
	AgentName     string `json:"agentName"`
	ChatID        string `json:"chatId"`
	SessionID     string `json:"sessionId"`
	Topic         bool   `json:"topic,omitempty"`
	RunID         string `json:"runId"`
	Turn          int    `json:"turn,omitempty"`
	Status        string `json:"status"`
	Title         string `json:"title,omitempty"`
	Summary       string `json:"summary,omitempty"`
	Error         string `json:"error,omitempty"`
}

type RemoteWorkingCopy struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	State string `json:"state,omitempty"`
	Busy  bool   `json:"busy,omitempty"`
}

type RemoteAgentTarget struct {
	HubID          string              `json:"hubId"`
	SpaceID        string              `json:"spaceId"`
	SpaceKind      string              `json:"spaceKind,omitempty"`
	DeviceID       string              `json:"deviceId"`
	DeviceName     string              `json:"deviceName"`
	Online         bool                `json:"online"`
	Draining       bool                `json:"draining,omitempty"`
	AgentID        string              `json:"agentId"`
	Name           string              `json:"name"`
	Avatar         string              `json:"avatar,omitempty"`
	Description    string              `json:"description,omitempty"`
	Provider       string              `json:"provider,omitempty"`
	Model          string              `json:"model,omitempty"`
	PermissionMode string              `json:"permissionMode,omitempty"`
	DefaultBusy    bool                `json:"defaultBusy,omitempty"`
	WorkingCopies  []RemoteWorkingCopy `json:"workingCopies,omitempty"`
}

type ChatDelegations struct {
	Outgoing map[string][]DelegatedRun   `json:"outgoing"`
	Source   *DelegationTarget           `json:"source,omitempty"`
	Sources  map[string]DelegationTarget `json:"sources,omitempty"`
}

type DiscoveredPort struct {
	Port        int    `json:"port"`
	PID         int    `json:"pid,omitempty"`
	Process     string `json:"process,omitempty"`
	Address     string `json:"address,omitempty"`
	BindHost    string `json:"bindHost,omitempty"`
	ConnectHost string `json:"connectHost,omitempty"`
	SocketID    string `json:"socketId,omitempty"`
	Ownership   string `json:"ownership,omitempty"`
	URL         string `json:"url"`
	Title       string `json:"title,omitempty"`
	HTTP        bool   `json:"http"`
	Exposed     bool   `json:"exposed,omitempty"`
	Source      string `json:"source"`
}

type LaunchConfig struct {
	Name    string `json:"name"`
	Command string `json:"command"`
	Cwd     string `json:"cwd,omitempty"`
	Port    int    `json:"port,omitempty"`
	Source  string `json:"source"`
}

type ExposedPortsConfig struct {
	Ports []int `json:"ports"`
}

type ScriptDecisionOption struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Style       string `json:"style,omitempty" tstype:"'' | 'primary' | 'danger'"`
}

type ScriptDecision struct {
	ID         string                 `json:"id"`
	Ref        string                 `json:"ref,omitempty"`
	Kind       string                 `json:"kind" tstype:"'ask' | 'decision'"`
	Title      string                 `json:"title"`
	Body       string                 `json:"body,omitempty"`
	Source     string                 `json:"source,omitempty"`
	Options    []ScriptDecisionOption `json:"options,omitempty"`
	Status     string                 `json:"status" tstype:"'pending' | 'answered' | 'withdrawn' | 'expired'"`
	Allow      *bool                  `json:"allow,omitempty"`
	Selected   string                 `json:"selected,omitempty"`
	Note       string                 `json:"note,omitempty"`
	CreatedAt  string                 `json:"createdAt"`
	AnsweredAt string                 `json:"answeredAt,omitempty"`
	ExpiresAt  string                 `json:"expiresAt,omitempty"`
}

type ScriptDecisionInput struct {
	Ref            string                 `json:"ref,omitempty"`
	Kind           string                 `json:"kind,omitempty"`
	Title          string                 `json:"title"`
	Body           string                 `json:"body,omitempty"`
	Source         string                 `json:"source,omitempty"`
	Options        []ScriptDecisionOption `json:"options,omitempty"`
	TimeoutSeconds int                    `json:"timeoutSeconds,omitempty"`
}

type ScriptDecisionAnswer struct {
	Allow    bool   `json:"allow"`
	Selected string `json:"selected,omitempty"`
	Note     string `json:"note,omitempty"`
}

type NotificationAction struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Reply string `json:"reply,omitempty"`
	Style string `json:"style,omitempty" tstype:"'' | 'primary' | 'default' | 'danger' | 'subtle'"`
}

type NotificationPayload struct {
	Label    string `json:"label,omitempty"`
	Text     string `json:"text"`
	Editable *bool  `json:"editable,omitempty"`
}

type NotificationActionReceipt struct {
	ActionID   string `json:"actionId"`
	Label      string `json:"label"`
	EditedText string `json:"editedText,omitempty"`
	Note       string `json:"note,omitempty"`
	RunID      string `json:"runId"`
	CommandID  string `json:"commandId,omitempty"`
	ActedAt    string `json:"actedAt"`
	Muted      bool   `json:"muted,omitempty"`
}

type ScriptNotification struct {
	PreviousNoticeID string `json:"previousNoticeId,omitempty"`
	ID        string                     `json:"id"`
	Title     string                     `json:"title"`
	Body      string                     `json:"body,omitempty"`
	Severity  string                     `json:"severity" tstype:"'info' | 'error'"`
	CreatedAt string                     `json:"createdAt"`
	Inline    bool                       `json:"inline,omitempty"`
	Badge     string                     `json:"badge,omitempty"`
	Meta      []string                   `json:"meta,omitempty"`
	Payload   *NotificationPayload       `json:"payload,omitempty"`
	Actions   []NotificationAction       `json:"actions,omitempty"`
	Acted     *NotificationActionReceipt `json:"acted,omitempty"`
}

type NotificationActItem struct {
	NoticeID   string `json:"noticeId"`
	ActionID   string `json:"actionId,omitempty"`
	EditedText string `json:"editedText,omitempty"`
	Note       string `json:"note,omitempty"`
}

type NotificationActInput struct {
	CommandID string                `json:"commandId"`
	Items     []NotificationActItem `json:"items"`
	Note      string                `json:"note,omitempty"`
}

type NotificationActResult struct {
	Run       Run  `json:"run"`
	SourceRun Run  `json:"sourceRun"`
	Dismissed bool `json:"dismissed,omitempty"`
}

type FileTransferRequest struct {
	SourceNode string `json:"sourceNode,omitempty"`
	SourcePath string `json:"sourcePath"`
	DestNode   string `json:"destNode,omitempty"`
	DestPath   string `json:"destPath,omitempty"`
	Overwrite  bool   `json:"overwrite,omitempty"`
}

type FileTransferResult struct {
	SourceNode string `json:"sourceNode,omitempty"`
	SourcePath string `json:"sourcePath"`
	DestNode   string `json:"destNode,omitempty"`
	DestPath   string `json:"destPath"`
	Bytes      int64  `json:"bytes"`
	SHA256     string `json:"sha256"`
	Kind       string `json:"kind" tstype:"'file' | 'dir'"`
}

type TransferNodeSummary struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Online      bool   `json:"online"`
	AccessLevel string `json:"accessLevel,omitempty"`
	ReadOnlyFS  bool   `json:"readOnlyFs,omitempty"`
}

type SystemMetrics struct {
	CPUCores        int     `json:"cpuCores"`
	CPUUsagePercent float64 `json:"cpuUsagePercent"`
	LoadAvg1        float64 `json:"loadAvg1"`
	MemUsedBytes    uint64  `json:"memUsedBytes"`
	MemTotalBytes   uint64  `json:"memTotalBytes"`
	DiskUsedBytes   uint64  `json:"diskUsedBytes"`
	DiskTotalBytes  uint64  `json:"diskTotalBytes"`
	DiskFreeBytes   uint64  `json:"diskFreeBytes"`
	DiskPath        string  `json:"diskPath"`
	UptimeSeconds   uint64  `json:"uptimeSeconds"`
	CollectedAt     string  `json:"collectedAt"`
}

func Active(status string) bool {
	return status == "starting" || status == "running" || status == "waiting_user" || status == "cancelling" || status == "unknown"
}
