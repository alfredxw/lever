package model

const (
	MaxComparisonAgents             = 16
	MaxIsolatedComparisonContenders = 4

	ComparisonModeChat     = "chat"
	ComparisonModeWorktree = "worktree"

	ComparisonDecisionAdopted   = "adopted"
	ComparisonDecisionDiscarded = "discarded"

	ComparisonAdoptApplyToBase  = "apply_to_base"
	ComparisonAdoptKeepWorktree = "keep_worktree"
	ComparisonAdoptTopic        = "adopt_topic"
)

// ComparisonContender identifies one model/runtime slot in a comparison.
// Multiple contenders may share the same AgentID with different runtimes or models.
type ComparisonContender struct {
	AgentID   string              `json:"agentId"`
	Selection ComparisonSelection `json:"selection"`
}

type ComparisonInput struct {
	CommandID     string                         `json:"commandId"`
	ChatID        string                         `json:"chatId"`
	AgentID       string                         `json:"agentId,omitempty"`
	AgentIDs      []string                       `json:"agentIds,omitempty"`
	Contenders    []ComparisonContender          `json:"contenders,omitempty"`
	Mode          string                         `json:"mode,omitempty"`
	SharedScope   bool                           `json:"sharedScope,omitempty"`
	Selections    map[string]ComparisonSelection `json:"selections,omitempty"`
	Text          string                         `json:"text"`
	AttachmentIDs []string                       `json:"attachmentIds,omitempty"`
	References    []Reference                    `json:"references,omitempty"`
	Quote         *MessageQuote                  `json:"quote,omitempty"`
}

// ModelName captures the runtime's display name for model IDs such as "default".
type ComparisonSelection struct {
	Selection `tstype:",extends"`
	ModelName string `json:"modelName,omitempty"`
}

type ComparisonDecision struct {
	Status           string `json:"status"`
	WinnerSessionID  string `json:"winnerSessionId,omitempty"`
	Strategy         string `json:"strategy,omitempty"`
	DecidedAt        string `json:"decidedAt"`
	CleanedWorktrees int    `json:"cleanedWorktrees,omitempty"`
}

// A comparison uses its first accepted run's position in the source Chat.
// Each participant keeps an ordinary Topic session and its own transcript.
type Comparison struct {
	ID          string              `json:"id"`
	ChatID      string              `json:"chatId"`
	Sequence    int64               `json:"sequence"`
	SessionIDs  []string            `json:"sessionIds"`
	Message     Message             `json:"message"`
	Mode        string              `json:"mode,omitempty"`
	BaseCommits map[string]string   `json:"baseCommits,omitempty"`
	Decision    *ComparisonDecision `json:"decision,omitempty"`
}

type ComparisonOrigin struct {
	ID        string `json:"id"`
	ChatID    string `json:"chatId"`
	ModelName string `json:"modelName,omitempty"`
	SlotIndex int    `json:"slotIndex,omitempty"`
	Isolated  bool   `json:"isolated,omitempty"`
}

type ComparisonResult struct {
	Session          Session   `json:"session"`
	Run              Run       `json:"run"`
	Requests         []Request `json:"requests,omitempty"`
	WorkingCopyState string    `json:"workingCopyState,omitempty"`
	WorkingCopyError string    `json:"workingCopyError,omitempty"`
}

type ComparisonAdoptPreflight struct {
	ComparisonID      string `json:"comparisonId"`
	SessionID         string `json:"sessionId"`
	CanApplyToBase    bool   `json:"canApplyToBase"`
	ApplyBlocker      string `json:"applyBlocker,omitempty"`
	CanKeepWorktree   bool   `json:"canKeepWorktree"`
	KeepBlocker       string `json:"keepBlocker,omitempty"`
	RecommendedAction string `json:"recommendedAction"`
	HasChanges        bool   `json:"hasChanges"`
	FilesChanged      int    `json:"filesChanged,omitempty"`
	FastForward       bool   `json:"fastForward,omitempty"`
}

type ComparisonAdoptInput struct {
	SessionID string `json:"sessionId"`
	Strategy  string `json:"strategy,omitempty"`
}

type ComparisonScopeInfo struct {
	HasGitRepo bool   `json:"hasGitRepo"`
	Dirty      bool   `json:"dirty"`
	HeadShort  string `json:"headShort,omitempty"`
	HasSetup   bool   `json:"hasSetup"`
}
