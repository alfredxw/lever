package remoteproto

import (
	"lever/internal/model"
	"slices"
)

// HeaderRevalidate opts a native reader into conditional peer snapshot responses.
const HeaderRevalidate = "X-Lever-Revalidate"

// MaxPeerBody includes multipart overhead or escaped JSON for a workspace file.
const MaxPeerBody = 21 << 20

func (l AccessLevel) Allows(required AccessLevel) bool {
	switch required {
	case AccessChat:
		return l == AccessChat || l == AccessWorkspace || l == AccessAdmin
	case AccessWorkspace:
		return l == AccessWorkspace || l == AccessAdmin
	case AccessAdmin:
		return l == AccessAdmin
	}
	return false
}

func (n NodeDescriptor) Supports(feature string) bool {
	return n.MinCompatibleProtocol > 0 && n.MinCompatibleProtocol <= Version && n.ProtocolVersion >= Version && slices.Contains(n.Features, feature)
}

// MaxHistoryPageSize is the shared upper bound for paginated peer and cached history queries.
const MaxHistoryPageSize = 40

// NodeOverview contains the same resource types that the local workbench uses.
type NodeOverview struct {
	DelegationSettings   *model.DelegationSettings   `json:"delegationSettings,omitempty"`
	PermissionSettings   *model.PermissionSettings   `json:"permissionSettings,omitempty"`
	ChangeActionSettings *model.ChangeActionSettings `json:"changeActionSettings,omitempty"`
	ActiveRuns           *[]Record                   `json:"activeRuns,omitempty"` // Present only on a live progress request.
	Runs                 []model.Run                 `json:"runs,omitempty"`       // Live, queued, and paused runs on a progress request.
	Requests             []model.Request             `json:"requests,omitempty"`   // Pending approval/question requests on a progress request.
	Node                 NodeDescriptor              `json:"node"`
	Agents               []model.Agent               `json:"agents"`
	Projects             []model.Project             `json:"projects,omitempty"`
	AgentGroups          map[string][]Group          `json:"agentGroups,omitempty"`
	Chats                []model.Chat                `json:"chats"`
	Conversations        []model.Conversation        `json:"conversations"`
	Cursor               int64                       `json:"cursor"`
	SyncCursor           *model.SyncCursor           `json:"syncCursor,omitempty"`
	Incremental          bool                        `json:"incremental,omitempty"`
	NoChanges            bool                        `json:"noChanges,omitempty"`
	Reset                bool                        `json:"reset,omitempty"`
	AllAgentIDs          []string                    `json:"allAgentIds,omitempty"`
	AllChatIDs           []string                    `json:"allChatIds,omitempty"`
	AllConversationIDs   []string                    `json:"allConversationIds,omitempty"`
}

func (v *NodeOverview) TagResources() {
	for i := range v.Agents {
		v.Agents[i].NodeID = v.Node.NodeID
	}
	for i := range v.Chats {
		v.Chats[i].NodeID = v.Node.NodeID
	}
	for i := range v.Conversations {
		v.Conversations[i].NodeID = v.Node.NodeID
	}
	for i := range v.Requests {
		v.Requests[i].NodeID = v.Node.NodeID
	}
}

type PeerComparison struct {
	Results  []model.ComparisonResult `json:"results"`
	Requests []model.Request          `json:"requests"`
}

// PeerProviderUsage is the sanitized subscription-quota view exposed to paired
// clients. It intentionally omits executable paths, config paths, and raw CLI errors.
type PeerProviderUsage struct {
	ProviderID   string              `json:"providerId"`
	ProviderIDs  []string            `json:"providerIds,omitempty"`
	Name         string              `json:"name"`
	Type         string              `json:"type"`
	PluginID     string              `json:"pluginId,omitempty"`
	Windows      []model.UsageWindow `json:"windows"`
	SampledAt    string              `json:"sampledAt,omitempty"`
	Stale        bool                `json:"stale,omitempty"`
	Notice       string              `json:"notice,omitempty"` // "last_reading" | "read_failed"
	AccountKey   string              `json:"accountKey,omitempty"`
	AccountLabel string              `json:"accountLabel,omitempty"`
	Plan         string              `json:"plan,omitempty"`
}

// PeerUsageOverview combines deduplicated subscription quota windows with the
// host's Today / 7d local usage quick summary in a single peer round-trip.
type PeerUsageOverview struct {
	Subscriptions []PeerProviderUsage           `json:"subscriptions"`
	Local         *model.LocalStatsQuickSummary `json:"local,omitempty"`
	FetchedAt     string                        `json:"fetchedAt"`
}
