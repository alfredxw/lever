// Package remoteproto is the wire contract shared by Hub and paired clients.
// Its archive types intentionally contain no provider configuration or paths.
package remoteproto

const Version = 1
const MaxFrame = 2 << 20

type Role string

const (
	Workstation Role = "workstation"
	Executor    Role = "executor"
	Controller  Role = "controller"
)

func (r Role) Valid() bool    { return r == Workstation || r == Executor || r == Controller }
func (r Role) Controls() bool { return r == Workstation || r == Controller }
func (r Role) Executes() bool { return r == Workstation || r == Executor }

type Identity struct {
	ID        string `json:"id"`
	PublicKey []byte `json:"publicKey"`
}
type DirectPairReceipt struct {
	PendingApproval bool       `json:"pendingApproval,omitempty"`
	Membership      Membership `json:"membership"`
	Grant           string     `json:"grant"`
	Host            Device     `json:"host"`
	LANAddr         string     `json:"lanAddr,omitempty"`
}

type PairInput struct {
	Reciprocal *DirectPairReceipt `json:"reciprocal,omitempty"`
	Code       string             `json:"code"`
	Identity   `tstype:",extends"`
	Name       string `json:"name"`
	Platform   string `json:"platform"`
	Role       Role   `json:"role"`
	Proof      []byte `json:"proof"`
}
type Membership struct {
	Features  []string `json:"features,omitempty"`
	Hub       Identity `json:"hub"`
	SpaceID   string   `json:"spaceId"`
	SpaceKind string   `json:"spaceKind,omitempty"`
	UserID    string   `json:"userId"`
	DeviceID  string   `json:"deviceId"`
	Role      Role     `json:"role"`
	Token     string   `json:"token"`
	TLSPin    string   `json:"tlsPin,omitempty"`
}
type Space struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}
type Device struct {
	Node          *NodeDescriptor `json:"node,omitempty"`
	Identity      `tstype:",extends"`
	SpaceID       string `json:"spaceId"`
	Name          string `json:"name"`
	Role          Role   `json:"role"`
	Platform      string `json:"platform"`
	Online        bool   `json:"online"`
	DesktopActive bool   `json:"desktopActive,omitempty"`
	Draining      bool   `json:"draining"`
	Revoked       bool   `json:"revoked"`
	LastSeen      int64  `json:"lastSeen"`
	// Always 0; kept on the wire so installed v0.3.0 iOS clients decode DeviceInfo safely.
	Version          int64  `json:"version"`
	Route            string `json:"route,omitempty"`
	RTT              int64  `json:"rttMs,omitempty"`
	RelayNodeID      string `json:"relayNodeId,omitempty"`
	RelayRegion      string `json:"relayRegion,omitempty"`
	AccessMode       string `json:"accessMode,omitempty"` // "cloud" | "standalone_relay" | "lan_only" | "ssh"
	CloudManaged     bool   `json:"cloudManaged,omitempty"`
	LastRoute        string `json:"lastRoute,omitempty"`
	DisconnectStage  string `json:"disconnectStage,omitempty"` // "local_offline" | "cloud_auth_expired" | "cloud_unreachable" | "relay_unreachable" | "relay_timeout" | "host_offline" | "lan_unreachable" | "ssh_unreachable" | "revoked" | "denied"
	DisconnectReason string `json:"disconnectReason,omitempty"`
}

// TransportError attaches a structured three-segment disconnect stage so UIs
// can distinguish control-plane auth/network issues, relay outages, and offline target hosts.
type TransportError struct {
	Stage   string
	Message string
	Err     error `tstype:"unknown"`
}

func (e *TransportError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return e.Stage
}

func (e *TransportError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

type AvatarSource struct {
	Kind  string `json:"kind"`
	Value string `json:"value,omitempty"`
	Color string `json:"color,omitempty"`
}
type AvatarSpec struct {
	Kind   string        `json:"kind"`
	Value  string        `json:"value,omitempty"`
	Color  string        `json:"color,omitempty"`
	Source *AvatarSource `json:"source,omitempty"`
}
type ModelOption struct {
	ID            string   `json:"id"`
	Name          string   `json:"name,omitempty"`
	Images        *bool    `json:"images,omitempty"`
	Description   string   `json:"description,omitempty"`
	ResolvedModel string   `json:"resolvedModel,omitempty"`
	Efforts       []string `json:"efforts,omitempty"`
	DefaultEffort string   `json:"defaultEffort,omitempty"`
	Fast          bool     `json:"fast,omitempty"`
	Speeds        []string `json:"speeds,omitempty"`
}
type ModelSelection struct {
	Provider   string `json:"provider,omitempty"`
	Model      string `json:"model,omitempty"`
	Effort     string `json:"effort,omitempty"`
	Fast       bool   `json:"fast,omitempty"`
	Speed      string `json:"speed,omitempty"`
	Permission string `json:"permission,omitempty"`
}
type AttachmentRef struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	MediaType string `json:"mediaType,omitempty"`
	Size      int64  `json:"size,omitempty"`
}
type Reference struct {
	Kind         string `json:"kind"`
	Name         string `json:"name"`
	ID           string `json:"id,omitempty"`
	DeviceID     string `json:"deviceId,omitempty"`
	DeviceName   string `json:"deviceName,omitempty"`
	Path         string `json:"path,omitempty"`
	Provider     string `json:"provider,omitempty"`
	Description  string `json:"description,omitempty"`
	ArgumentHint string `json:"argumentHint,omitempty"`
	Start        *int   `json:"start,omitempty"`
	End          *int   `json:"end,omitempty"`
}
type SlashCommand struct {
	Name         string `json:"name"`
	Description  string `json:"description,omitempty"`
	ArgumentHint string `json:"argumentHint,omitempty"`
}
type ProviderCapabilities struct {
	Steering bool `json:"steering,omitempty"`
	Images   bool `json:"images,omitempty"`
	Files    bool `json:"files,omitempty"`
	MCP      bool `json:"mcp,omitempty"`
	Skills   bool `json:"skills,omitempty"`
	Resume   bool `json:"resume,omitempty"`
	Fork     bool `json:"fork,omitempty"`
	ForkTurn bool `json:"forkTurn,omitempty"`
}
type PermissionOption struct {
	ID           string `json:"id"`
	Name         string `json:"name,omitempty"`
	Description  string `json:"description,omitempty"`
	Mode         string `json:"mode,omitempty"`
	NextTurnOnly bool   `json:"nextTurnOnly,omitempty"`
}
type PermissionResolution struct {
	Permission string `json:"permission,omitempty"`
	Status     string `json:"status" tstype:"'exact' | 'stepped_down' | 'runtime_managed' | 'runtime_default' | 'unsupported'"`
}
type ProviderCatalog struct {
	ID                string                          `json:"id"`
	Name              string                          `json:"name"`
	Type              string                          `json:"type"`
	PluginID          string                          `json:"pluginId,omitempty"`
	Models            []ModelOption                   `json:"models,omitempty"`
	Commands          []SlashCommand                  `json:"commands,omitempty"`
	Capabilities      *ProviderCapabilities           `json:"capabilities,omitempty"`
	Permissions       []PermissionOption              `json:"permissions,omitempty"`
	LegacyPermissions []PermissionOption              `json:"legacyPermissions,omitempty"`
	DefaultPermission string                          `json:"defaultPermission,omitempty"`
	PolicyPermissions map[string]string               `json:"policyPermissions,omitempty"`
	PolicyResolutions map[string]PermissionResolution `json:"policyResolutions,omitempty"`
}
type ComposerMeta struct {
	Providers      []ProviderCatalog   `json:"providers"`
	StarredModels  map[string][]string `json:"starredModels"`
	Skills         []Reference         `json:"skills"`
	ProviderErrors map[string]string   `json:"providerErrors,omitempty"`
}
type Group struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	State string `json:"state,omitempty"`
}
type Item struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Phase     string `json:"phase,omitempty"`
	Title     string `json:"title,omitempty"`
	Text      string `json:"text,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}
type Option struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Preview     string `json:"preview,omitempty"`
	Recommended bool   `json:"recommended,omitempty"`
	Allow       bool   `json:"allow,omitempty"`
}
type Question struct {
	ID               string   `json:"id"`
	Header           string   `json:"header,omitempty"`
	Text             string   `json:"text"`
	ActionURL        string   `json:"actionUrl,omitempty"`
	ActionLabel      string   `json:"actionLabel,omitempty"`
	Multiple         bool     `json:"multiple,omitempty"`
	AllowAttachments bool     `json:"allowAttachments,omitempty"`
	AllowCustom      *bool    `json:"allowCustom,omitempty"`
	Required         *bool    `json:"required,omitempty"`
	InitialAnswer    string   `json:"initialAnswer,omitempty"`
	Placeholder      string   `json:"placeholder,omitempty"`
	InputType        string   `json:"inputType,omitempty"`
	Secret           bool     `json:"secret,omitempty"`
	Options          []Option `json:"options,omitempty"`
}
type Answer struct {
	AttachmentIDs map[string][]string `json:"attachmentIds,omitempty"`
	Allow         bool                `json:"allow"`
	OptionID      string              `json:"optionId,omitempty"`
	Answers       map[string][]string `json:"answers,omitempty"`
}
type MessageQuote struct {
	RunID  string `json:"runId"`
	Role   string `json:"role"`
	Author string `json:"author,omitempty"`
	Text   string `json:"text,omitempty"`
}

// Record is a projection of a shared entity. ID is unique within (device, kind).
type FileStat struct {
	Name      string `json:"name"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
}
type DiffSummary struct {
	Files     int `json:"files,omitempty"`
	Additions int `json:"additions,omitempty"`
	Deletions int `json:"deletions,omitempty"`
}
type Record struct {
	CanSteer          bool            `json:"canSteer,omitempty"`
	Files             []FileStat      `json:"files,omitempty"`
	Diff              *DiffSummary    `json:"diff,omitempty"`
	Error             string          `json:"error,omitempty"`
	WorkingCopyID     string          `json:"workingCopyId,omitempty"`
	WorkingCopyName   string          `json:"workingCopyName,omitempty"`
	AnsweredByUserID  string          `json:"answeredByUserId,omitempty"`
	Avatar            string          `json:"avatar,omitempty"`
	AvatarSpec        *AvatarSpec     `json:"avatarSpec,omitempty"`
	Description       string          `json:"description,omitempty"`
	Permission        string          `json:"permission,omitempty"`
	AcceptDelegations *bool           `json:"acceptDelegations,omitempty"`
	Private           bool            `json:"private,omitempty"`
	Kind              string          `json:"kind"`
	ID                string          `json:"id"`
	CommandID         string          `json:"commandId,omitempty"`
	AgentID           string          `json:"agentId,omitempty"`
	ChatID            string          `json:"chatId,omitempty"`
	SessionID         string          `json:"sessionId,omitempty"`
	RunID             string          `json:"runId,omitempty"`
	TaskID            string          `json:"taskId,omitempty"`
	DispatchID        string          `json:"dispatchId,omitempty"`
	Title             string          `json:"title,omitempty"`
	Status            string          `json:"status,omitempty"`
	Type              string          `json:"type,omitempty"`
	Model             string          `json:"model,omitempty"`
	Effort            string          `json:"effort,omitempty"`
	Fast              bool            `json:"fast,omitempty"`
	Speed             string          `json:"speed,omitempty"`
	Provider          string          `json:"provider,omitempty"`
	Models            []ModelOption   `json:"models,omitempty"`
	Groups            []Group         `json:"groups,omitempty"`
	Attachments       []AttachmentRef `json:"attachments,omitempty"`
	Text              string          `json:"text,omitempty"`
	Items             []Item          `json:"items,omitempty"`
	StepCount         int             `json:"stepCount,omitempty"`
	Truncated         bool            `json:"truncated,omitempty"`
	Superseded        bool            `json:"superseded,omitempty"`
	QueuePaused       bool            `json:"queuePaused,omitempty"`
	UnreadSequence    int64           `json:"unreadSequence,omitempty"`
	ReadSequence      int64           `json:"readSequence,omitempty"`
	ClearedSequence   int64           `json:"clearedSequence,omitempty"`
	ClearedAt         int64           `json:"clearedAt,omitempty"`
	PinnedAt          int64           `json:"pinnedAt,omitempty"`
	Preview           string          `json:"preview,omitempty"`
	MessageAt         string          `json:"messageAt,omitempty"`
	StartedAt         string          `json:"startedAt,omitempty"`
	FinishedAt        string          `json:"finishedAt,omitempty"`
	ActiveStatus      string          `json:"activeStatus,omitempty"`
	PendingCount      int             `json:"pendingCount,omitempty"`
	ReplyCount        int             `json:"replyCount,omitempty"`
	SourceRunID       string          `json:"sourceRunId,omitempty"`
	Sequence          int64           `json:"sequence,omitempty"`
	CreatedAt         string          `json:"createdAt,omitempty"`
	UpdatedAt         string          `json:"updatedAt,omitempty"`
	Questions         []Question      `json:"questions,omitempty"`
	Options           []Option        `json:"options,omitempty"`
	Answer            *Answer         `json:"answer,omitempty"`
	AllowOnce         *Answer         `json:"allowOnce,omitempty"`
	ExpiresAt         string          `json:"expiresAt,omitempty"`
	AutoAnswered      bool            `json:"autoAnswered,omitempty"`
}
type Change struct {
	Record  `tstype:",extends"`
	Deleted bool `json:"deleted,omitempty"`
}

type ArchiveCursor struct {
	Epoch   string `json:"epoch"`
	Version int64  `json:"version"`
	Stream  string `json:"stream"`
}
type ArchivePage struct {
	Cursor  ArchiveCursor `json:"cursor"`
	Full    bool          `json:"full"`
	Changes []Change      `json:"changes"`
}

// Sealed end-to-end with the phone's push key before crossing APNs/FCM or a
// push relay. Never includes raw prompts, commands, or message bodies.
type PushNotice struct {
	HubID         string `json:"hubId"`
	SpaceID       string `json:"spaceId"`
	DeviceID      string `json:"deviceId"`
	ChatID        string `json:"chatId,omitempty"`
	SessionID     string `json:"sessionId,omitempty"`
	RunID         string `json:"runId,omitempty"`
	RequestID     string `json:"requestId,omitempty"`
	RequestKind   string `json:"requestKind,omitempty"`
	AllowOptionID string `json:"allowOptionId,omitempty"`
	DenyOptionID  string `json:"denyOptionId,omitempty"`
	Kind          string `json:"kind"`
	SubKind       string `json:"subKind,omitempty"`
	NoticeID      string `json:"noticeId,omitempty"`
	DeviceName    string `json:"deviceName,omitempty"`
	AgentID       string `json:"agentId,omitempty"`
	AgentName     string `json:"agentName,omitempty"`
	SessionTitle  string `json:"sessionTitle,omitempty"`
	Summary       string `json:"summary,omitempty"`
}
type FirebaseClient struct {
	ProjectID string `json:"projectId"`
	AppID     string `json:"appId"`
	APIKey    string `json:"apiKey"`
	SenderID  string `json:"senderId"`
}
type PushSettings struct {
	Available                bool            `json:"available"`
	Enabled                  bool            `json:"enabled"`
	SilenceWhenDesktopActive bool            `json:"silenceWhenDesktopActive"`
	NotifyRequests           bool            `json:"notifyRequests"`
	NotifyAlerts             *bool           `json:"notifyAlerts,omitempty"`
	NotifyResults            bool            `json:"notifyResults"`
	NotifyFailures           bool            `json:"notifyFailures"`
	LiveActivityMode         string          `json:"liveActivityMode,omitempty"`
	LiveActivitySilence      bool            `json:"liveActivitySilence"`
	Firebase                 *FirebaseClient `json:"firebase,omitempty"`
}
type PushPreferences struct {
	SilenceWhenDesktopActive *bool   `json:"silenceWhenDesktopActive,omitempty"`
	NotifyRequests           *bool   `json:"notifyRequests,omitempty"`
	NotifyAlerts             *bool   `json:"notifyAlerts,omitempty"`
	NotifyResults            *bool   `json:"notifyResults,omitempty"`
	NotifyFailures           *bool   `json:"notifyFailures,omitempty"`
	LiveActivityMode         *string `json:"liveActivityMode,omitempty"`
	LiveActivitySilence      *bool   `json:"liveActivitySilence,omitempty"`
	Locale                   *string `json:"locale,omitempty"`
}
type ReadMark struct {
	SessionID string `json:"sessionId"`
	Sequence  int64  `json:"sequence"`
	Unread    bool   `json:"unread,omitempty"`
}
type ReadSync struct {
	DeviceID string     `json:"deviceId,omitempty"`
	Items    []ReadMark `json:"items"`
}
type ClearMark struct {
	SessionID string `json:"sessionId"`
	Sequence  int64  `json:"sequence"`
}
type ClearSync struct {
	DeviceID string      `json:"deviceId,omitempty"`
	Items    []ClearMark `json:"items"`
}
type LiveRunItem struct {
	RunID      string `json:"runId"`
	SessionID  string `json:"sessionId,omitempty"`
	Phase      string `json:"phase"`
	Pending    int    `json:"pending,omitempty"`
	StartedAt  int64  `json:"startedAt,omitempty"`
	FinishedAt int64  `json:"finishedAt,omitempty"`
}

// PushNoticeEvent is a lightweight, privacy-filtered notification emitted by a
// Host over the tunnel control stream when a push-worthy event occurs.
type PushNoticeEvent struct {
	EventID       string `json:"eventId"`
	EventSeq      int64  `json:"eventSeq,omitempty"`
	Kind          string `json:"kind"`              // "request" | "result" | "failure"
	SubKind       string `json:"subKind,omitempty"` // "approval" | "question" | "completed" | "failed" | "interrupted" | "guardrail_loop_paused" | "guardrail_loop_stopped" | "guardrail_stall" | "script_notice"
	ChatID        string `json:"chatId"`
	SessionID     string `json:"sessionId,omitempty"`
	RunID         string `json:"runId,omitempty"`
	RequestID     string `json:"requestId,omitempty"`
	AgentID       string `json:"agentId,omitempty"`
	AgentName     string `json:"agentName,omitempty"`
	SessionTitle  string `json:"sessionTitle,omitempty"`
	Title         string `json:"title,omitempty"`
	AllowOptionID string `json:"allowOptionId,omitempty"`
	DenyOptionID  string `json:"denyOptionId,omitempty"`
	CreatedAt     int64  `json:"createdAt,omitempty"`
}

type Frame struct {
	Features      []string          `json:"features,omitempty"`
	TunnelID      string            `json:"tunnelId,omitempty"`
	Node          *NodeDescriptor   `json:"node,omitempty"`
	ControllerID  string            `json:"controllerId,omitempty"`
	Delegation    bool              `json:"delegation,omitempty"`
	Digest        string            `json:"digest,omitempty"`
	Receipt       *Receipt          `json:"receipt,omitempty"`
	Completed     bool              `json:"completed,omitempty"`
	Policy        int64             `json:"policy,omitempty"`
	RPCID         string            `json:"rpcId,omitempty"`
	SessionID     string            `json:"sessionId,omitempty"`
	RunID         string            `json:"runId,omitempty"`
	Idle          bool              `json:"idle,omitempty"`
	DesktopActive bool              `json:"desktopActive,omitempty"`
	Type          string            `json:"type"`
	Protocol      int               `json:"protocol,omitempty"`
	SpaceID       string            `json:"spaceId"`
	DeviceID      string            `json:"deviceId"`
	Epoch         string            `json:"epoch,omitempty"`
	Base          int64             `json:"base,omitempty"`
	Version       int64             `json:"version,omitempty"`
	AckSeq        int64             `json:"ackSeq,omitempty"`
	Full          bool              `json:"full,omitempty"`
	Changes       []Change          `json:"changes,omitempty"`
	ReadMarks     []ReadMark        `json:"readMarks,omitempty"`
	ClearMarks    []ClearMark       `json:"clearMarks,omitempty"`
	LiveRuns      []LiveRunItem     `json:"liveRuns,omitempty"`
	PushNotices   []PushNoticeEvent `json:"pushNotices,omitempty"`
}
type ChatRef struct {
	DeviceID  string `json:"deviceId"`
	ChatID    string `json:"chatId"`
	SessionID string `json:"sessionId,omitempty"`
}

type DelegationOrigin struct {
	DeviceID          string   `json:"deviceId"`
	DeviceName        string   `json:"deviceName,omitempty"`
	AgentID           string   `json:"agentId"`
	AgentName         string   `json:"agentName,omitempty"`
	ChatID            string   `json:"chatId"`
	SessionID         string   `json:"sessionId"`
	RunID             string   `json:"runId"`
	DelegationID      string   `json:"delegationId"`
	MaxPermissionMode string   `json:"maxPermissionMode,omitempty"`
	Depth             int      `json:"depth,omitempty"`
	MaxDepth          int      `json:"maxDepth,omitempty"`
	Chain             []string `json:"chain,omitempty"`
}

// Intent is a proposed user action. Execution credentials, providers and paths
// are never chosen by a controller. Only the owning Host can record a receipt.
type Intent struct {
	Private              bool              `json:"private,omitempty"`
	ID                   string            `json:"id"`
	Kind                 string            `json:"kind"`
	DeviceID             string            `json:"deviceId"`
	AgentID              string            `json:"agentId,omitempty"`
	WorkingCopyID        string            `json:"workingCopyId,omitempty"`
	ChatID               string            `json:"chatId,omitempty"`
	SessionID            string            `json:"sessionId,omitempty"`
	RunID                string            `json:"runId,omitempty"`
	RequestID            string            `json:"requestId,omitempty"`
	TaskID               string            `json:"taskId,omitempty"`
	Operation            string            `json:"operation,omitempty"`
	Delivery             string            `json:"delivery,omitempty"`
	SteerRunID           string            `json:"steerRunId,omitempty"`
	AfterRunIDs          []string          `json:"afterRunIds,omitempty"`
	EditRunID            string            `json:"editRunId,omitempty"`
	ReplaceRunID         string            `json:"replaceRunId,omitempty"`
	HandoffFromSessionID string            `json:"handoffFromSessionId,omitempty"`
	ReferenceSource      bool              `json:"referenceSource,omitempty"`
	Quiet                bool              `json:"quiet,omitempty"`
	AllowApprovals       *bool             `json:"allowApprovals,omitempty"`
	Permission           string            `json:"permission,omitempty"`
	Provider             string            `json:"provider,omitempty"`
	Text                 string            `json:"text,omitempty"`
	Selection            *ModelSelection   `json:"selection,omitempty"`
	AttachmentIDs        []string          `json:"attachmentIds,omitempty"`
	References           []Reference       `json:"references,omitempty"`
	Quote                *MessageQuote     `json:"quote,omitempty"`
	Answer               *Answer           `json:"answer,omitempty"`
	Delegation           *DelegationOrigin `json:"delegation,omitempty"`
	ActorUserID          string            `json:"actorUserId,omitempty"`
	OriginDeviceID       string            `json:"originDeviceId,omitempty"`
}
type Receipt struct {
	ID        string `json:"id"`
	Status    string `json:"status"`
	ChatID    string `json:"chatId,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
	RunID     string `json:"runId,omitempty"`
	Detail    string `json:"detail,omitempty"`
}
type InboxItem struct {
	Intent  Intent  `json:"intent"`
	Receipt Receipt `json:"receipt"`
}

// Features describe the binary. AccessLevel describes the owner's current grant.
type AccessLevel string

const (
	AccessNone      AccessLevel = "none"
	AccessChat      AccessLevel = "chat"
	AccessWorkspace AccessLevel = "workspace"
	AccessAdmin     AccessLevel = "admin"
)

const (
	FeatureWorkspaceAssets   = "workspace_assets_v1"
	FeatureSSHGateway        = "ssh_gateway_v1"
	FeatureSSHIngress        = "ssh_ingress_v1"
	FeatureNativeBootstrap   = "native_bootstrap_v1"
	FeatureAgentSkills       = "agent_skills_v1"
	FeatureHealth            = "peer_health_v1"
	FeatureChatControls      = "chat_controls_v1"
	FeatureDesktop           = "desktop_v1"
	FeatureRemoteBrowser     = "browser_v1"
	FeatureTerminal          = "terminal_v1"
	FeatureTerminalV2        = "terminal_v2"
	FeatureTerminalV3        = "terminal_v3"
	FeatureDelegationTargets = "delegation_targets_v1"
	FeatureDelegate          = "delegation_v1"
	FeatureManage            = "agent_manage_v1"
	FeatureGit               = "git_v1"
	FeaturePeer              = "peer_v1"
	FeatureTunnel            = "tunnel_v1"
	FeatureFiles             = "fs_v1"
	FeatureHostFiles         = "host_files_v1"
	FeatureWorks             = "works_v1"
	FeatureAutomations       = "automations_v1"
	FeatureMailbox           = "mailbox_v1"
	FeatureLiveRuns          = "live_runs_v1"
	FeaturePushNotices       = "push_notices_v1"
	FeatureClearSync         = "clear_sync_v1"
	FeatureUsage             = "usage_v1"
	FeatureBackgroundTopicModel = "background_topic_model_v1"
	FeatureSubagentModel     = "subagent_model_v1"
	FeatureModelRefresh      = "model_refresh_v1"
)

type BrowseRootInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type NodeDescriptor struct {
	BrowseRoots           []BrowseRootInfo `json:"browseRoots,omitempty"`
	LANAddrs              []string         `json:"lanAddrs,omitempty"`
	LeverVersion          string           `json:"leverVersion,omitempty"`
	DelegationEnabled     *bool            `json:"delegationEnabled,omitempty"`
	NodeID                string           `json:"nodeId"`
	PublicKey             []byte           `json:"publicKey"`
	Name                  string           `json:"name"`
	Platform              string           `json:"platform"`
	ProtocolVersion       int              `json:"protocolVersion"`
	MinCompatibleProtocol int              `json:"minCompatibleProtocol"`
	Features              []string         `json:"features"`
	Online                bool             `json:"online"`
	Draining              bool             `json:"draining"`
	CanControl            bool             `json:"canControl"`
	RequireApproval       bool             `json:"requireApproval,omitempty"`
	AccessLevel           AccessLevel      `json:"accessLevel"`
	ReadOnlyFS            bool             `json:"readOnlyFs"`
}
