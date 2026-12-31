// Package realtime embeds a Centrifuge Pub/Sub broker for Lever Host and Hub.
//
// Channel topology:
//   - space:<spaceId>                 Space membership, online state, read/cleared, shared tasks
//   - node:<nodeId>:overview          Remote node overview / agents / chats / conversations / runs summary
//   - node:<nodeId>:chat:<chatId>     Persisted run/request/conversation events (history + recovery)
//   - node:<nodeId>:live:<chatId>     Ephemeral 60ms latest-wins streaming progress (no history)
//   - node:<nodeId>:ws:<spec>         Ephemeral on-demand workspace file/Git invalidation (no history)
//   - node:<nodeId>:works             Remote node Works / Automations events
//   - local:overview                  Local desktop Host overview events
//   - local:chat:<chatId>             Local desktop Host persisted chat events
//   - local:live:<chatId>             Local desktop Host ephemeral streaming progress
//   - local:ws:<spec>                 Local desktop Host ephemeral workspace file/Git invalidation
//   - local:works                     Local desktop Host Works / Automations events
package realtime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/centrifugal/centrifuge"
)

const (
	DefaultHistorySize       = 256
	DefaultSignalHistorySize = 1024
	DefaultHistoryTTL        = 5 * time.Minute
	DefaultMaxQueue          = 4 << 20 // 4 MiB slow-client protection cap
)

const (
	LocalOverviewChannel = "local:overview"
	LocalWorksChannel    = "local:works"
)

func NodeOverviewChannel(nodeID string) string        { return "node:" + nodeID + ":overview" }
func NodeChatChannel(nodeID, chatID string) string    { return "node:" + nodeID + ":chat:" + chatID }
func NodeLiveChannel(nodeID, chatID string) string    { return "node:" + nodeID + ":live:" + chatID }
func NodeWorkspaceChannel(nodeID, spec string) string { return "node:" + nodeID + ":ws:" + spec }
func NodeWorksChannel(nodeID string) string           { return "node:" + nodeID + ":works" }
func LocalChatChannel(chatID string) string           { return "local:chat:" + chatID }
func LocalLiveChannel(chatID string) string           { return "local:live:" + chatID }
func LocalWorkspaceChannel(spec string) string        { return "local:ws:" + spec }
func IsEphemeralChannel(channel string) bool {
	return strings.Contains(channel, ":live:") || strings.Contains(channel, ":ws:")
}

// FormatWorkspaceWatchSpec encodes a workspace watch target into a
// Centrifuge-safe channel suffix shared by Host, Web, and Mobile clients.
func FormatWorkspaceWatchSpec(agentID, sessionID, workingCopyID string) string {
	agentID = strings.TrimSpace(agentID)
	sessionID = strings.TrimSpace(sessionID)
	workingCopyID = strings.TrimSpace(workingCopyID)
	if agentID == "" {
		return ""
	}
	if sessionID != "" {
		return agentID + ":s:" + sessionID
	}
	if workingCopyID != "" {
		return agentID + ":w:" + workingCopyID
	}
	return agentID
}

// ParseWorkspaceWatchSpec decodes a spec created by FormatWorkspaceWatchSpec.
func ParseWorkspaceWatchSpec(spec string) (agentID, sessionID, workingCopyID string, ok bool) {
	if spec == "" || len(spec) > 256 || strings.ContainsAny(spec, " \t\r\n/\\") {
		return "", "", "", false
	}
	parts := strings.Split(spec, ":")
	switch len(parts) {
	case 1:
		if parts[0] == "" {
			return "", "", "", false
		}
		return parts[0], "", "", true
	case 3:
		if parts[0] == "" || parts[2] == "" {
			return "", "", "", false
		}
		switch parts[1] {
		case "s":
			return parts[0], parts[2], "", true
		case "w":
			return parts[0], "", parts[2], true
		default:
			return "", "", "", false
		}
	default:
		return "", "", "", false
	}
}

// ParseWorkspaceChannel extracts (nodeID, spec, isLocal) from a workspace
// invalidation channel (`local:ws:<spec>` or `node:<nodeId>:ws:<spec>`).
func ParseWorkspaceChannel(channel string) (nodeID, spec string, isLocal, ok bool) {
	if rest, cut := strings.CutPrefix(channel, "local:ws:"); cut {
		if _, _, _, valid := ParseWorkspaceWatchSpec(rest); valid {
			return "", rest, true, true
		}
		return "", "", false, false
	}
	if rest, cut := strings.CutPrefix(channel, "node:"); cut {
		idx := strings.Index(rest, ":ws:")
		if idx <= 0 {
			return "", "", false, false
		}
		nid := rest[:idx]
		sp := rest[idx+len(":ws:"):]
		if _, _, _, valid := ParseWorkspaceWatchSpec(sp); valid {
			return nid, sp, false, true
		}
	}
	return "", "", false, false
}

var (
	// DisconnectRevoked terminates revoked devices or logged-out browser sessions
	// with Centrifuge's terminal code (3503) so clients stop reconnecting.
	DisconnectRevoked = centrifuge.DisconnectForceNoReconnect
	// DisconnectInvalidated disconnects clients after policy or visibility changes
	// (code 3014) so SDKs drop cached tokens/recovery offsets and resync cleanly.
	DisconnectInvalidated = centrifuge.DisconnectStateInvalidated
)

// Config configures an embedded Centrifuge Broker.
type Config struct {
	HistorySize       int
	HistoryTTL        time.Duration
	Authorize         func(ctx context.Context, userID, channel string) bool
	AllowRecovery     func(ctx context.Context, channel string) bool
	OnSubscribe       func(ctx context.Context, userID, channel string)
	OnUnsubscribe     func(ctx context.Context, userID, channel string)
	AuthenticateToken func(ctx context.Context, token string) (string, error)
	Labels            func(userID string) map[string]string
	CheckOrigin       func(r *http.Request) bool
}

// Broker wraps an embedded Centrifuge Node with Lever's channel policy,
// recovery history, slow-client protection, and HTTP WebSocket entry point.
type Broker struct {
	node              *centrifuge.Node
	wsHandler         http.Handler
	historySize       int
	historyTTL        time.Duration
	authenticateToken func(ctx context.Context, token string) (string, error)
	histMu            sync.Mutex
	histChannels      map[string]struct{}
	gapMarked         map[string]struct{}
	closeOnce         sync.Once
}

// New creates and starts an embedded Centrifuge Broker.
func New(cfg Config) (*Broker, error) {
	histSize := cfg.HistorySize
	if histSize <= 0 {
		histSize = DefaultHistorySize
	}
	histTTL := cfg.HistoryTTL
	if histTTL <= 0 {
		histTTL = DefaultHistoryTTL
	}
	node, err := centrifuge.New(centrifuge.Config{
		ClientQueueMaxSize: DefaultMaxQueue,
	})
	if err != nil {
		return nil, err
	}

	b := &Broker{
		node:              node,
		historySize:       histSize,
		historyTTL:        histTTL,
		authenticateToken: cfg.AuthenticateToken,
		histChannels:      map[string]struct{}{},
		gapMarked:         map[string]struct{}{},
	}

	replyFor := func(cred *centrifuge.Credentials) centrifuge.ConnectReply {
		reply := centrifuge.ConnectReply{Credentials: cred}
		if cfg.Labels != nil && cred != nil && cred.UserID != "" {
			reply.Labels = cfg.Labels(cred.UserID)
		}
		return reply
	}

	node.OnConnecting(func(ctx context.Context, e centrifuge.ConnectEvent) (centrifuge.ConnectReply, error) {
		if cred, ok := centrifuge.GetCredentials(ctx); ok && cred != nil && cred.UserID != "" {
			return replyFor(cred), nil
		}
		if e.Token != "" && b.authenticateToken != nil {
			uid, err := b.authenticateToken(ctx, e.Token)
			if err != nil || uid == "" {
				return centrifuge.ConnectReply{}, centrifuge.DisconnectInvalidToken
			}
			return replyFor(&centrifuge.Credentials{UserID: uid}), nil
		}
		return centrifuge.ConnectReply{}, centrifuge.DisconnectInvalidToken
	})

	node.OnConnect(func(client *centrifuge.Client) {
		var subMu sync.Mutex
		subscribed := map[string]bool{}
		if cfg.OnUnsubscribe != nil {
			client.OnUnsubscribe(func(e centrifuge.UnsubscribeEvent) {
				subMu.Lock()
				defer subMu.Unlock()
				if !subscribed[e.Channel] {
					return
				}
				delete(subscribed, e.Channel)
				cfg.OnUnsubscribe(client.Context(), client.UserID(), e.Channel)
			})
		}
		client.OnSubscribe(func(e centrifuge.SubscribeEvent, cb centrifuge.SubscribeCallback) {
			if cfg.Authorize != nil && !cfg.Authorize(client.Context(), client.UserID(), e.Channel) {
				cb(centrifuge.SubscribeReply{}, centrifuge.ErrorPermissionDenied)
				return
			}
			recoverable := !IsEphemeralChannel(e.Channel)
			if recoverable && cfg.AllowRecovery != nil {
				recoverable = cfg.AllowRecovery(client.Context(), e.Channel)
			}
			if recoverable {
				b.histMu.Lock()
				b.histChannels[e.Channel] = struct{}{}
				delete(b.gapMarked, e.Channel)
				b.histMu.Unlock()
			}
			cb(centrifuge.SubscribeReply{
				Options: centrifuge.SubscribeOptions{
					EnableRecovery:    recoverable,
					EnablePositioning: recoverable,
				},
			}, nil)
			if cfg.OnSubscribe != nil {
				subMu.Lock()
				defer subMu.Unlock()
				if client.IsSubscribed(e.Channel) && !subscribed[e.Channel] {
					subscribed[e.Channel] = true
					cfg.OnSubscribe(client.Context(), client.UserID(), e.Channel)
				}
			}
		})
	})

	if err := node.Run(); err != nil {
		return nil, err
	}

	checkOrigin := cfg.CheckOrigin
	if checkOrigin == nil {
		checkOrigin = func(r *http.Request) bool {
			origin := strings.TrimSpace(r.Header.Get("Origin"))
			if origin == "" {
				return true
			}
			u, err := url.Parse(origin)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
				return false
			}
			return strings.EqualFold(u.Host, r.Host)
		}
	}
	b.wsHandler = centrifuge.NewWebsocketHandler(node, centrifuge.WebsocketConfig{
		CheckOrigin:        checkOrigin,
		WriteTimeout:       12 * time.Second,
		UseWriteBufferPool: true,
		Compression:        true,
		MessageSizeLimit:   256 << 10,
		PingPongConfig: centrifuge.PingPongConfig{
			PingInterval: 10 * time.Second,
			PongTimeout:  5 * time.Second,
		},
	})
	return b, nil
}

// ServeClient hands an HTTP upgrade off to Centrifuge's WebSocket handler.
// When userID is non-empty, credentials are attached from HTTP auth (cookies /
// bearer). When userID is empty, AuthenticateToken must succeed in OnConnecting.
func (b *Broker) ServeClient(w http.ResponseWriter, r *http.Request, userID string) {
	if b == nil || b.wsHandler == nil {
		http.Error(w, "realtime broker unavailable", http.StatusServiceUnavailable)
		return
	}
	if userID == "" {
		if b.authenticateToken == nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		b.wsHandler.ServeHTTP(w, r)
		return
	}
	ctx := centrifuge.SetCredentials(r.Context(), &centrifuge.Credentials{UserID: userID})
	b.wsHandler.ServeHTTP(w, r.WithContext(ctx))
}

// NumClients reports the current number of active WebSocket clients.
func (b *Broker) NumClients() int {
	if b == nil || b.node == nil {
		return 0
	}
	return b.node.Hub().NumClients()
}

// Publish marshals v as JSON and publishes it to channel.
// Persisted channels retain a bounded recovery ring; ephemeral `:live:` channels
// skip history so rapid streaming updates never bloat recovery storage.
func (b *Broker) Publish(channel string, v any) (centrifuge.PublishResult, error) {
	return b.publish(channel, v, true)
}

// PublishNoHistory marshals v as JSON and forwards it only to live subscribers
// without retaining anything in the in-memory recovery ring.
func (b *Broker) PublishNoHistory(channel string, v any) (centrifuge.PublishResult, error) {
	return b.publish(channel, v, false)
}

func (b *Broker) publish(channel string, v any, retainHistory bool) (centrifuge.PublishResult, error) {
	if b == nil || b.node == nil {
		return centrifuge.PublishResult{}, errors.New("broker closed")
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return centrifuge.PublishResult{}, err
	}
	return b.publishRaw(channel, raw, retainHistory)
}

func (b *Broker) publishRaw(channel string, data []byte, retainHistory bool) (centrifuge.PublishResult, error) {
	if b == nil || b.node == nil {
		return centrifuge.PublishResult{}, errors.New("broker closed")
	}
	if !retainHistory || IsEphemeralChannel(channel) {
		return b.node.Publish(channel, data)
	}
	b.histMu.Lock()
	b.histChannels[channel] = struct{}{}
	delete(b.gapMarked, channel)
	b.histMu.Unlock()
	historySize := b.historySize
	if historySize == DefaultHistorySize && (strings.HasSuffix(channel, ":overview") || strings.HasSuffix(channel, ":works")) {
		historySize = DefaultSignalHistorySize
	}
	return b.node.Publish(channel, data, centrifuge.WithHistory(historySize, b.historyTTL))
}

// MarkRecoveryGapPrefix invalidates in-memory recovery for every tracked
// recoverable channel matching prefix when committed events were skipped
// (for example, while zero clients were connected). Because Centrifuge's
// RemoveHistory retains the stream's top offset and epoch, advancing the
// stream past a 1-item history window once per idle gap guarantees that any
// returning client attempting offset recovery receives WasRecovering=true,
// Recovered=false instead of a false-positive Recovered=true.
func (b *Broker) MarkRecoveryGapPrefix(prefix string) {
	if b == nil || b.node == nil || prefix == "" {
		return
	}
	var targets []string
	b.histMu.Lock()
	for ch := range b.histChannels {
		if !strings.HasPrefix(ch, prefix) || IsEphemeralChannel(ch) {
			continue
		}
		if _, already := b.gapMarked[ch]; already {
			continue
		}
		b.gapMarked[ch] = struct{}{}
		targets = append(targets, ch)
	}
	b.histMu.Unlock()
	if len(targets) == 0 {
		return
	}
	marker := []byte(`{"type":"reset"}`)
	for _, ch := range targets {
		_ = b.node.RemoveHistory(ch)
		_, _ = b.node.Publish(ch, marker, centrifuge.WithHistory(1, b.historyTTL))
		_, _ = b.node.Publish(ch, marker, centrifuge.WithHistory(1, b.historyTTL))
	}
}

// DisconnectUserWith disconnects all active connections for userID with a
// specific Centrifuge disconnect code/reason.
func (b *Broker) DisconnectUserWith(userID string, d centrifuge.Disconnect) error {
	if b == nil || b.node == nil || userID == "" {
		return nil
	}
	return b.node.Disconnect(userID, centrifuge.WithCustomDisconnect(d))
}

// DisconnectAll disconnects every active connection on the broker.
func (b *Broker) DisconnectAll(d centrifuge.Disconnect) error {
	if b == nil || b.node == nil {
		return nil
	}
	return b.node.Disconnect("",
		centrifuge.WithDisconnectAllUsers(true),
		centrifuge.WithCustomDisconnect(d),
	)
}

// Close gracefully shuts down the embedded Centrifuge node.
func (b *Broker) Close(ctx context.Context) error {
	if b == nil || b.node == nil {
		return nil
	}
	var err error
	b.closeOnce.Do(func() {
		err = b.node.Shutdown(ctx)
	})
	return err
}
