package remoteproto

import (
	"errors"
	"lever/internal/model"
	"net/url"
	"slices"
	"strings"
)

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

type HubPairParams struct {
	Origin string
	Code   string
	TLSPin string
}

func ParseHubPairLink(link string) (HubPairParams, error) {
	var out HubPairParams
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil || u.Scheme != "leverdevice" || u.Host != "pair" || u.User != nil || u.Query().Get("lan") != "" {
		return out, errors.New("invalid Hub pairing link")
	}
	origin, err := Origin(u.Query().Get("hub"))
	code := strings.TrimSpace(u.Query().Get("code"))
	if err != nil || code == "" {
		return out, errors.New("Hub pairing link requires a Hub and a pairing code")
	}
	pin := strings.TrimSpace(u.Query().Get("tls"))
	if pin != "" {
		if !ValidTLSPin(pin) {
			return out, errors.New("invalid Hub TLS fingerprint in pairing link")
		}
		if !strings.HasPrefix(origin, "https://") {
			return out, errors.New("pinned Hub pairing requires an HTTPS Hub origin")
		}
	}
	return HubPairParams{Origin: origin, Code: code, TLSPin: pin}, nil
}

func HubPairLink(link string) (origin, code string, err error) {
	params, err := ParseHubPairLink(link)
	if err != nil {
		return "", "", err
	}
	return params.Origin, params.Code, nil
}

func HubPairLinkURL(origin, code, tlsPin string) string {
	q := url.Values{}
	q.Set("hub", origin)
	q.Set("code", code)
	if tlsPin != "" {
		q.Set("tls", tlsPin)
	}
	return "leverdevice://pair?" + q.Encode()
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
	Chats                []model.Chat                `json:"chats"`
	Conversations        []model.Conversation        `json:"conversations"`
	Cursor               int64                       `json:"cursor"`
	SyncCursor           *model.SyncCursor           `json:"syncCursor,omitempty"`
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
	ProviderID  string              `json:"providerId"`
	ProviderIDs []string            `json:"providerIds,omitempty"`
	Name        string              `json:"name"`
	Type        string              `json:"type"`
	PluginID    string              `json:"pluginId,omitempty"`
	Windows     []model.UsageWindow `json:"windows"`
	SampledAt   string              `json:"sampledAt,omitempty"`
	Stale       bool                `json:"stale,omitempty"`
	Notice      string              `json:"notice,omitempty"` // "last_reading" | "read_failed"
	AccountKey  string              `json:"accountKey,omitempty"`
}

// PeerUsageOverview combines deduplicated subscription quota windows with the
// host's Today / 7d local usage quick summary in a single peer round-trip.
type PeerUsageOverview struct {
	Subscriptions []PeerProviderUsage           `json:"subscriptions"`
	Local         *model.LocalStatsQuickSummary `json:"local,omitempty"`
	FetchedAt     string                        `json:"fetchedAt"`
}
