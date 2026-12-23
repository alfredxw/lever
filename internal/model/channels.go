package model

// ChannelView is the renderer's view of a built-in channel connection.
// Credentials and routing identifiers stay in the host. The pending pair
// exposes only the sender's app-scoped open ID for local confirmation.
type ChannelView struct {
	Configured    bool                 `json:"configured"`
	Enabled       bool                 `json:"enabled"`
	Connection    string               `json:"connection"`
	AppID         string               `json:"appId,omitempty"`
	Brand         string               `json:"brand,omitempty"`
	BotName       string               `json:"botName,omitempty"`
	OwnerName     string               `json:"ownerName,omitempty"`
	AgentID       string               `json:"agentId,omitempty"`
	ChatID        string               `json:"chatId,omitempty"`
	Paused        bool                 `json:"paused"`
	PairCode      string               `json:"pairCode,omitempty"`
	PairCandidate string               `json:"pairCandidate,omitempty"`
	PairLocked    bool                 `json:"pairLocked,omitempty"`
	LastMessageAt string               `json:"lastMessageAt,omitempty"`
	Registration  *ChannelRegistration `json:"registration,omitempty"`
	Bots          []FeishuBotView      `json:"bots,omitempty"`
}

type FeishuBotView struct {
	ID              string                `json:"id"`
	AppID           string                `json:"appId"`
	Brand           string                `json:"brand"`
	BotName         string                `json:"botName,omitempty"`
	Enabled         bool                  `json:"enabled"`
	Connection      string                `json:"connection"`
	OwnerName       string                `json:"ownerName,omitempty"`
	ChatID          string                `json:"chatId,omitempty"`
	DMSessionID     string                `json:"dmSessionId,omitempty"`
	Paired          bool                  `json:"paired"`
	PairCode        string                `json:"pairCode,omitempty"`
	PairCandidate   string                `json:"pairCandidate,omitempty"`
	PairLocked      bool                  `json:"pairLocked,omitempty"`
	LastMessageAt   string                `json:"lastMessageAt,omitempty"`
	MissingScopes   []string              `json:"missingScopes,omitempty"`
	PendingRequests []FeishuAccessRequest `json:"pendingRequests,omitempty"`
	KnownUsers      []FeishuContact       `json:"knownUsers,omitempty"`
	Settings        FeishuBotSettings     `json:"settings"`
}

type FeishuContact struct {
	OpenID     string `json:"openId"`
	Name       string `json:"name,omitempty"`
	EnName     string `json:"enName,omitempty"`
	Email      string `json:"email,omitempty"`
	AvatarURL  string `json:"avatarUrl,omitempty"`
	Department string `json:"department,omitempty"`
	Source     string `json:"source,omitempty"` // "contact" | "directory" | "chat" | "recent" | "lookup"
}

type FeishuContactSearchResult struct {
	Contacts      []FeishuContact `json:"contacts"`
	MissingScopes []string        `json:"missingScopes,omitempty"`
	Warning       string          `json:"warning,omitempty"` // e.g. "cross_app_open_id"
}

type FeishuAccessRequest struct {
	OpenID      string `json:"openId"`
	Name        string `json:"name,omitempty"`
	AvatarURL   string `json:"avatarUrl,omitempty"`
	Preview     string `json:"preview,omitempty"`
	RequestedAt string `json:"requestedAt"`
}

type FeishuAccessRequestInput struct {
	OpenID    string `json:"openId"`
	Action    string `json:"action"` // "allow_dm" | "grant_admin" | "block" | "dismiss"
	Name      string `json:"name,omitempty"`
	AvatarURL string `json:"avatarUrl,omitempty"`
	Email     string `json:"email,omitempty"`
}

type FeishuBotSettings struct {
	DisplayName         string               `json:"displayName,omitempty"`
	AgentID             string               `json:"agentId,omitempty"`
	Selection           *Selection           `json:"selection,omitempty"`
	DMMode              string               `json:"dmMode,omitempty"`       // "continuous" | "topic"
	ReplyStyle          string               `json:"replyStyle,omitempty"`   // "card" | "text"
	ShowThinking        bool                 `json:"showThinking,omitempty"` // Stream a collapsible thinking/process panel in card replies; default false.
	Reaction            string               `json:"reaction,omitempty"`     // Feishu emoji_type on receipt; "" disables reaction ack.
	ReactionDone        string               `json:"reactionDone,omitempty"` // Optional Feishu emoji_type swapped on completion; "" keeps Reaction.
	GroupEnabled        bool                 `json:"groupEnabled"`
	GroupSessionMode    string               `json:"groupSessionMode,omitempty"`    // "per_group" | "per_thread"
	GroupIdleResetHours int                  `json:"groupIdleResetHours,omitempty"` // 0 (disabled) or positive hours before a continuous group topic starts a new Lever topic.
	GroupMention        string               `json:"groupMention,omitempty"`        // "at_only" | "thread_free" | "yield" | "free"
	GroupReplyTarget    string               `json:"groupReplyTarget,omitempty"`    // "topic" | "main" | "quote"
	DMAccess            string               `json:"dmAccess,omitempty"`            // "admin" | "whitelist" | "all"
	DMWhitelist         []string             `json:"dmWhitelist,omitempty"`
	GroupAccess         string               `json:"groupAccess,omitempty"`  // "whitelist" | "any"
	ReplyMention        string               `json:"replyMention,omitempty"` // "none" | "requester" | "members"
	Admins              []string             `json:"admins,omitempty"`
	DefaultPrompt       string               `json:"defaultPrompt,omitempty"`
	ChatOverrides       []FeishuChatOverride `json:"chatOverrides,omitempty"`
	Advanced            FeishuBotAdvanced    `json:"advanced"`
}

type FeishuChatOverride struct {
	ID               string     `json:"id"`
	ChatID           string     `json:"chatId"`
	ChatName         string     `json:"chatName,omitempty"`
	Enabled          bool       `json:"enabled"`
	SessionMode      string     `json:"sessionMode,omitempty"`     // "" (inherit) | "per_group" | "per_thread" | "pinned"
	TargetChatID     string     `json:"targetChatId,omitempty"`    // Lever chat ID when SessionMode == "pinned"
	TargetSessionID  string     `json:"targetSessionId,omitempty"` // Lever session/topic ID when SessionMode == "pinned"
	TargetTitle      string     `json:"targetTitle,omitempty"`     // Cached Lever session title for UI display
	IdleResetHours   *int       `json:"idleResetHours,omitempty"`  // nil (inherit) | 0 (off) | positive hours (only for per_group)
	HistoryLimit     *int       `json:"historyLimit,omitempty"`    // nil (inherit) | 0..50
	PromptMode       string     `json:"promptMode,omitempty"`      // "append" | "replace"
	Prompt           string     `json:"prompt,omitempty"`
	Selection        *Selection `json:"selection,omitempty"`
	GroupMention     string     `json:"groupMention,omitempty"`     // "" (inherit) | "at_only" | "thread_free" | "yield" | "free"
	GroupReplyTarget string     `json:"groupReplyTarget,omitempty"` // "" (inherit) | "topic" | "main" | "quote" | "dm_first"
	ReplyStyle       string     `json:"replyStyle,omitempty"`       // "" (inherit) | "card" | "text"
	ShowThinking     *bool      `json:"showThinking,omitempty"`     // nil (inherit) | true | false
}

type FeishuLeverTarget struct {
	ChatID    string `json:"chatId"`
	ChatTitle string `json:"chatTitle"`
	SessionID string `json:"sessionId"`
	Kind      string `json:"kind"` // "main" | "topic"
	Title     string `json:"title"`
	UpdatedAt string `json:"updatedAt,omitempty"`
}

type FeishuBotAdvanced struct {
	ReactionAck        bool     `json:"reactionAck"`
	SenderTag          bool     `json:"senderTag"`
	HideLocalAddresses bool     `json:"hideLocalAddresses"`
	HistoryLimit       int      `json:"historyLimit"`
	TrustSameOwnerBots bool     `json:"trustSameOwnerBots"`
	SessionMapping     string   `json:"sessionMapping,omitempty"` // "single_chat_topics" | "per_feishu_chat"
	ApprovalMode       string   `json:"approvalMode,omitempty"`   // "lever" | "feishu_card"
	BlockedUsers       []string `json:"blockedUsers,omitempty"`
}

type FeishuKnownChat struct {
	ChatID  string `json:"chatId"`
	Name    string `json:"name"`
	Members int    `json:"members,omitempty"`
}

type FeishuBotCreateInput struct {
	AppID       string             `json:"appId"`
	AppSecret   string             `json:"appSecret"`
	Brand       string             `json:"brand,omitempty"`
	DisplayName string             `json:"displayName,omitempty"`
	AgentID     string             `json:"agentId,omitempty"`
	Preset      string             `json:"preset,omitempty"` // "personal" | "dev" | "oncall"
	Settings    *FeishuBotSettings `json:"settings,omitempty"`
}

type FeishuBotCredentialsInput struct {
	DisplayName string `json:"displayName,omitempty"`
	AppID       string `json:"appId"`
	AppSecret   string `json:"appSecret,omitempty"`
	Brand       string `json:"brand,omitempty"`
}

type FeishuRegistrationInput struct {
	DisplayName string             `json:"displayName,omitempty"`
	AgentID     string             `json:"agentId,omitempty"`
	Preset      string             `json:"preset,omitempty"`
	Brand       string             `json:"brand,omitempty"`
	Settings    *FeishuBotSettings `json:"settings,omitempty"`
}

type ChannelRegistration struct {
	Phase string `json:"phase"`
	URL   string `json:"url,omitempty"`
	AppID string `json:"appId,omitempty"`
	Brand string `json:"brand,omitempty"`
}

type ChannelPairInput struct {
	Candidate string             `json:"candidate"`
	AgentID   string             `json:"agentId,omitempty"`
	Name      string             `json:"name,omitempty"`
	NewAgent  *ChannelAgentDraft `json:"newAgent,omitempty"`
}

type ChannelAgentDraft struct {
	Provider  string `json:"provider"`
	Directory string `json:"directory"`
}

type ChannelTurn struct {
	Status string `json:"status"`
}

type ChannelRetryInput struct {
	ConfirmUnknown bool `json:"confirmUnknown,omitempty"`
}

type ChannelInstanceStatus struct {
	BindingID  string `json:"bindingId"`
	Name       string `json:"name"`
	Enabled    bool   `json:"enabled"`
	Connection string `json:"connection"`
	Error      string `json:"error,omitempty"`
}

// ChannelSummary exposes cross-platform metadata and health for every built-in
// or plugin-provided messaging channel.
type ChannelSummary struct {
	Channel     string                  `json:"channel"`
	PluginID    string                  `json:"pluginId"`
	Name        string                  `json:"name"`
	Mode        string                  `json:"mode"` // "bot" | "personal"
	ReadOnly    bool                    `json:"readOnly"`
	Enabled     bool                    `json:"enabled"`
	Configured  bool                    `json:"configured"`
	Connection  string                  `json:"connection"`
	BuiltinIcon string                  `json:"builtinIcon,omitempty"` // "feishu" | "larkx" | "telegram" | "slack" | "discord"
	HasIcon     bool                    `json:"hasIcon,omitempty"`
	BotCount    int                     `json:"botCount,omitempty"`
	OnlineCount int                     `json:"onlineCount,omitempty"`
	Error       string                  `json:"error,omitempty"`
	Instances   []ChannelInstanceStatus `json:"instances,omitempty"`
}

type BotChannelView struct {
	PluginID     string               `json:"pluginId"`
	ChannelID    string               `json:"channelId"`
	Name         string               `json:"name"`
	Enabled      bool                 `json:"enabled"`
	Configured   bool                 `json:"configured"`
	Connection   string               `json:"connection"`
	Fields       []EventSourceField   `json:"fields"`
	Capabilities ChannelCapabilities  `json:"capabilities"`
	SetupGuide   string               `json:"setupGuide,omitempty"`
	Bots         []BotInstanceView    `json:"bots"`
}

type BotInstanceView struct {
	ID              string              `json:"id"`
	BotID           string              `json:"botId,omitempty"`
	BotName         string              `json:"botName,omitempty"`
	BotUsername     string              `json:"botUsername,omitempty"`
	Enabled         bool                `json:"enabled"`
	Connection      string              `json:"connection"`
	Error           string              `json:"error,omitempty"`
	OwnerName       string              `json:"ownerName,omitempty"`
	ChatID          string              `json:"chatId,omitempty"`
	DMSessionID     string              `json:"dmSessionId,omitempty"`
	Paired          bool                `json:"paired"`
	PairCode        string              `json:"pairCode,omitempty"`
	PairCandidate   string              `json:"pairCandidate,omitempty"`
	PairLocked      bool                `json:"pairLocked,omitempty"`
	LastMessageAt   string              `json:"lastMessageAt,omitempty"`
	ConfiguredFields map[string]string  `json:"configuredFields,omitempty"`
	PendingRequests []BotAccessRequest  `json:"pendingRequests,omitempty"`
	Settings        BotInstanceSettings `json:"settings"`
}

type BotAccessRequest struct {
	UserID      string `json:"userId"`
	Name        string `json:"name,omitempty"`
	Preview     string `json:"preview,omitempty"`
	RequestedAt string `json:"requestedAt"`
}

type BotAccessRequestInput struct {
	UserID string `json:"userId"`
	Action string `json:"action"` // "allow_dm" | "grant_admin" | "block" | "dismiss"
	Name   string `json:"name,omitempty"`
}

type BotInstanceSettings struct {
	DisplayName         string            `json:"displayName,omitempty"`
	AgentID             string            `json:"agentId,omitempty"`
	Selection           *Selection        `json:"selection,omitempty"`
	DMMode              string            `json:"dmMode,omitempty"` // "continuous" | "topic"
	Streaming           bool              `json:"streaming"`
	Reaction            string            `json:"reaction,omitempty"`
	ReactionDone        string            `json:"reactionDone,omitempty"`
	GroupEnabled        bool              `json:"groupEnabled"`
	GroupSessionMode    string            `json:"groupSessionMode,omitempty"` // "per_group" | "per_thread"
	GroupIdleResetHours int               `json:"groupIdleResetHours,omitempty"`
	GroupMention        string            `json:"groupMention,omitempty"`     // "at_only" | "thread_free" | "yield" | "free"
	GroupReplyTarget    string            `json:"groupReplyTarget,omitempty"` // "topic" | "quote" | "main"
	DMAccess            string            `json:"dmAccess,omitempty"`         // "admin" | "whitelist" | "all"
	DMWhitelist         []string          `json:"dmWhitelist,omitempty"`
	GroupAccess         string            `json:"groupAccess,omitempty"` // "whitelist" | "any"
	Admins              []string          `json:"admins,omitempty"`
	BlockedUsers        []string          `json:"blockedUsers,omitempty"`
	HideLocalAddresses  bool              `json:"hideLocalAddresses"`
	DefaultPrompt       string            `json:"defaultPrompt,omitempty"`
	ChatOverrides       []BotChatOverride `json:"chatOverrides,omitempty"`
}

type BotChatOverride struct {
	ID               string     `json:"id"`
	ChatID           string     `json:"chatId"`
	ChatName         string     `json:"chatName,omitempty"`
	Enabled          bool       `json:"enabled"`
	SessionMode      string     `json:"sessionMode,omitempty"` // "" | "per_group" | "per_thread" | "pinned"
	TargetChatID     string     `json:"targetChatId,omitempty"`
	TargetSessionID  string     `json:"targetSessionId,omitempty"`
	TargetTitle      string     `json:"targetTitle,omitempty"`
	IdleResetHours   *int       `json:"idleResetHours,omitempty"`
	PromptMode       string     `json:"promptMode,omitempty"` // "append" | "replace"
	Prompt           string     `json:"prompt,omitempty"`
	Selection        *Selection `json:"selection,omitempty"`
	GroupMention     string     `json:"groupMention,omitempty"`
	GroupReplyTarget string     `json:"groupReplyTarget,omitempty"`
}

type BotKnownChat struct {
	ChatID  string `json:"chatId"`
	Name    string `json:"name"`
	Members int    `json:"members,omitempty"`
}

type BotCreateInput struct {
	DisplayName string               `json:"displayName,omitempty"`
	AgentID     string               `json:"agentId,omitempty"`
	Preset      string               `json:"preset,omitempty"` // "personal" | "dev" | "oncall"
	Credentials map[string]string    `json:"credentials"`
	Settings    *BotInstanceSettings `json:"settings,omitempty"`
}

type BotCredentialsInput struct {
	DisplayName string            `json:"displayName,omitempty"`
	Credentials map[string]string `json:"credentials"`
}

type ChannelOrigin struct {
	Channel  string `json:"channel"`
	BotID    string `json:"botId,omitempty"`
	BotName  string `json:"botName,omitempty"`
	ChatID   string `json:"chatId,omitempty"`
	ChatName string `json:"chatName,omitempty"`
	Kind     string `json:"kind,omitempty"`
	Command  string `json:"command,omitempty"`
}

type PersonalChannelChatMode string

const (
	PersonalChannelChatSingle PersonalChannelChatMode = "single"
	PersonalChannelChatByChat PersonalChannelChatMode = "byChat"
)

func (mode PersonalChannelChatMode) Valid() bool {
	return mode == PersonalChannelChatSingle || mode == PersonalChannelChatByChat
}

type PersonalChannelReplyMode string

const (
	PersonalChannelReplyThread PersonalChannelReplyMode = "thread"
	PersonalChannelReplyQuote  PersonalChannelReplyMode = "quote"
	PersonalChannelReplyPlain  PersonalChannelReplyMode = "plain"
	PersonalChannelReplyLever  PersonalChannelReplyMode = "lever"
)

func (mode PersonalChannelReplyMode) Valid() bool {
	switch mode {
	case PersonalChannelReplyThread, PersonalChannelReplyQuote, PersonalChannelReplyPlain, PersonalChannelReplyLever:
		return true
	default:
		return false
	}
}

type PersonalChannelRoute struct {
	AgentID      string                   `json:"agentId"`
	Commands     []string                 `json:"commands"`
	Enabled      bool                     `json:"enabled"`
	Selection    *Selection               `json:"selection,omitempty"`    // nil follows the Agent's current profile.
	ReplyMode    PersonalChannelReplyMode `json:"replyMode,omitempty"`    // "" follows channel default.
	ChatMode     PersonalChannelChatMode  `json:"chatMode,omitempty"`     // "" follows channel default.
	Reaction     *string                  `json:"reaction,omitempty"`     // nil follows channel default; "" disables reaction for this route.
	Signature    *string                  `json:"signature,omitempty"`    // nil follows channel default; "" disables suffix for this route.
	Prompt       *string                  `json:"prompt,omitempty"`       // nil follows channel default; "" clears custom instructions for this route.
	ContextLimit *int                     `json:"contextLimit,omitempty"` // nil follows channel default; 0 = quoted only; 1..50 = recent messages.
}

type PersonalChannelArchiveSettings struct {
	Enabled        bool     `json:"enabled"`
	Mentions       bool     `json:"mentions"`
	IncludeAll     bool     `json:"includeAll"`
	DirectMessages bool     `json:"directMessages"`
	MyReplies      bool     `json:"myReplies"`
	WatchedChats   []string `json:"watchedChats,omitempty"`
	ExcludedChats  []string `json:"excludedChats,omitempty"`
	RetentionDays  int      `json:"retentionDays,omitempty"`
	ContextBefore  int      `json:"contextBefore,omitempty"`
	ContextAfter   int      `json:"contextAfter,omitempty"`
}

func DefaultPersonalChannelArchiveSettings() PersonalChannelArchiveSettings {
	return PersonalChannelArchiveSettings{
		Enabled:        false,
		Mentions:       true,
		IncludeAll:     false,
		DirectMessages: true,
		MyReplies:      true,
		WatchedChats:   []string{},
		ExcludedChats:  []string{},
		RetentionDays:  30,
		ContextBefore:  12,
		ContextAfter:   6,
	}
}

type PersonalChannelArchiveStats struct {
	Enabled         bool  `json:"enabled"`
	Messages        int64 `json:"messages"`
	Threads         int64 `json:"threads"`
	WatchedThreads  int64 `json:"watchedThreads"`
	LatestMessageAt int64 `json:"latestMessageAt,omitempty"`
	SizeBytes       int64 `json:"sizeBytes,omitempty"`
}

type PersonalChannelSettings struct {
	Routes        []PersonalChannelRoute          `json:"routes"`
	ChatIDs       []string                        `json:"chatIds"`
	ChatMode      PersonalChannelChatMode         `json:"chatMode"`
	ReplyMode     PersonalChannelReplyMode        `json:"replyMode"`
	ThreadReply   bool                            `json:"threadReply"`
	Reaction      string                          `json:"reaction"`
	Prompt        string                          `json:"prompt"`
	Signature     string                          `json:"signature"`
	SendSignature *string                         `json:"sendSignature,omitempty"` // nil follows Signature; "" disables suffix for outbound sends.
	ContextLimit  int                             `json:"contextLimit"`
	Archive       *PersonalChannelArchiveSettings `json:"archive,omitempty"`
}

type PersonalChannelMention struct {
	UserID string `json:"userId"`
	Name   string `json:"name"`
}

type PersonalChannelSendInput struct {
	ChatID   string                   `json:"chatId,omitempty"`
	UserID   string                   `json:"userId,omitempty"`
	Text     string                   `json:"text"`
	ReplyTo  string                   `json:"replyTo,omitempty"`
	InThread bool                     `json:"inThread,omitempty"`
	Mentions []PersonalChannelMention `json:"mentions,omitempty"`
}

type PersonalChannelSendResult struct {
	Status    string `json:"status"`
	ChatID    string `json:"chatId"`
	MessageID string `json:"messageId,omitempty"`
	Signature string `json:"signature,omitempty"`
	Account   string `json:"account,omitempty"`
	Region    string `json:"region,omitempty"`
}

type PersonalChannelChatItem struct {
	ChatID    string `json:"chatId"`
	Name      string `json:"name,omitempty"`
	ChatType  string `json:"chatType,omitempty"` // "dm" | "group" | "topic"
	UpdatedAt int64  `json:"updatedAt,omitempty"`
}

type PersonalChannelSearchItem struct {
	Type    string `json:"type"` // "user" | "group"
	ID      string `json:"id"`
	Name    string `json:"name"`
	Summary string `json:"summary,omitempty"`
}

type LarkxStatusView struct {
	PluginID            string `json:"pluginId"`
	Enabled             bool   `json:"enabled"`
	State               string `json:"state"`
	Region              string `json:"region,omitempty"`
	Account             string `json:"account,omitempty"`
	Ready               bool   `json:"ready"`
	Reason              string `json:"reason,omitempty"`
	DefaultSignature    string `json:"defaultSignature"`
	SendSignature       string `json:"sendSignature"`
	SendSignatureCustom bool   `json:"sendSignatureCustom"`
	ArchiveEnabled      bool   `json:"archiveEnabled"`
}

type PersonalChannelView struct {
	Settings     PersonalChannelSettings      `json:"settings"`
	State        string                       `json:"state"`
	Region       string                       `json:"region"`
	Account      string                       `json:"account,omitempty"`
	QR           string                       `json:"qr,omitempty"`
	Last         *PersonalChannelReceipt      `json:"last,omitempty"`
	ArchiveStats *PersonalChannelArchiveStats `json:"archiveStats,omitempty"`
}

type PersonalChannelReceipt struct {
	Command        string    `json:"command"`
	ChatID         string    `json:"chatId"`
	SessionID      string    `json:"sessionId,omitempty"`
	RunID          string    `json:"runId,omitempty"`
	Topic          bool      `json:"topic,omitempty"`
	ChatName       string    `json:"chatName,omitempty"`
	AgentID        string    `json:"agentId"`
	Status         string    `json:"status"`
	RunStatus      string    `json:"runStatus"`
	Selection      Selection `json:"selection"`
	ContextReady   bool      `json:"contextReady"`
	Reaction       string    `json:"reaction,omitempty"`
	ReactionStatus string    `json:"reactionStatus,omitempty"` // Empty for turns accepted before reaction tracking.
}
