package plugin

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"lever/internal/model"
	"lever/internal/workspace"
)

// BotIdentity identifies the connected bot account on a messaging platform.
type BotIdentity struct {
	ID       string `json:"id,omitempty"`
	Name     string `json:"name,omitempty"`
	Username string `json:"username,omitempty"`
}

// BotMention represents a normalized @mention inside an inbound message.
type BotMention struct {
	Key    string `json:"key,omitempty"`
	ID     string `json:"id,omitempty"`
	Name   string `json:"name,omitempty"`
	IsSelf bool   `json:"isSelf,omitempty"`
}

// BotAttachment represents an inbound file/image staged locally by a driver.
type BotAttachment struct {
	Path      string `json:"path"`
	Name      string `json:"name,omitempty"`
	MediaType string `json:"mediaType,omitempty"`
}

// BotInboundMessage is the platform-agnostic inbound message contract shared by
// built-in Go bot drivers and external bot-stdio-v1 plugins.
type BotInboundMessage struct {
	ID          string          `json:"id"`
	ChatID      string          `json:"chatId"`
	ChatName    string          `json:"chatName,omitempty"`
	ChatType    string          `json:"chatType"` // "dm" | "group"
	UserID      string          `json:"userId"`
	UserName    string          `json:"userName,omitempty"`
	SenderType  string          `json:"senderType,omitempty"` // "user" | "bot"
	Text        string          `json:"text"`
	Summary     string          `json:"summary,omitempty"`
	RootID      string          `json:"rootId,omitempty"`
	ParentID    string          `json:"parentId,omitempty"`
	ThreadID    string          `json:"threadId,omitempty"`
	Mentions    []BotMention    `json:"mentions,omitempty"`
	Attachments []BotAttachment `json:"attachments,omitempty"`
	CreatedAt   int64           `json:"createdAt,omitempty"`
}

// BotDeliverRequest carries an outbound message to deliver to a messaging platform.
type BotDeliverRequest struct {
	ChatID        string `json:"chatId,omitempty"`
	MessageID     string `json:"messageId,omitempty"`
	ThreadID      string `json:"threadId,omitempty"`
	UserID        string `json:"userId,omitempty"`
	DeliveryID    string `json:"deliveryId,omitempty"`
	Text          string `json:"text"`
	ReplyInThread bool   `json:"replyInThread,omitempty"`
	QuoteReply    bool   `json:"quoteReply,omitempty"`
	Markdown      bool   `json:"markdown,omitempty"`
}

// BotDeliverReceipt records the remote message coordinates returned on delivery.
type BotDeliverReceipt struct {
	MessageID string `json:"messageId,omitempty"`
	RootID    string `json:"rootId,omitempty"`
	ThreadID  string `json:"threadId,omitempty"`
}

// BotDeliverError classifies delivery failures for retry/backoff handling.
type BotDeliverError struct {
	Err           error
	Retryable     bool
	RetryAfter    time.Duration
	Unknown       bool
	TerminalState string
}

func (e *BotDeliverError) Error() string {
	if e == nil || e.Err == nil {
		return "channel delivery failed"
	}
	return e.Err.Error()
}

func (e *BotDeliverError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// IsBotDeliverRetryable reports whether err is a transient failure safe to retry.
func IsBotDeliverRetryable(err error) (bool, time.Duration) {
	var de *BotDeliverError
	if errors.As(err, &de) && de.Retryable {
		return true, de.RetryAfter
	}
	return false, 0
}

// IsBotDeliverUnknown reports whether the delivery outcome is unconfirmed.
func IsBotDeliverUnknown(err error) bool {
	if errors.Is(err, ChannelDeliveryUnknown) {
		return true
	}
	var de *BotDeliverError
	return errors.As(err, &de) && de.Unknown
}

// BotChannelDriver verifies credentials and instantiates runtime connections
// for a single bot channel kind (built-in Go or external bot-stdio-v1).
type BotChannelDriver interface {
	Verify(ctx context.Context, creds map[string]string) (BotIdentity, error)
	NewInstance(creds map[string]string) (BotChannelInstance, error)
}

// BotChannelInstance manages one bot connection and outbound message delivery.
type BotChannelInstance interface {
	Listen(ctx context.Context, onState func(state string, identity *BotIdentity), onMessage func(context.Context, BotInboundMessage) error) error
	Deliver(ctx context.Context, req BotDeliverRequest) (BotDeliverReceipt, error)
}

// BotEditableInstance is an optional capability for channels supporting in-place
// message edits (used for throttled streaming progress updates).
type BotEditableInstance interface {
	EditMessage(ctx context.Context, chatID, messageID, text string) error
}

// BotReactionInstance is an optional capability for channels supporting emoji
// receipt acknowledgements.
type BotReactionInstance interface {
	AddReaction(ctx context.Context, chatID, messageID, emoji string) error
	RemoveReaction(ctx context.Context, chatID, messageID, emoji string) error
}

// BotDirectoryInstance is an optional capability for listing joined chats/channels.
type BotDirectoryInstance interface {
	ListChats(ctx context.Context) ([]model.BotKnownChat, error)
}

// ReadChannelSetupGuide reads a small UTF-8 setup guide file (for example a
// Slack App Manifest JSON) from inside a plugin directory.
func ReadChannelSetupGuide(directory, rel string) (string, error) {
	if directory == "" || !filepath.IsLocal(rel) {
		return "", errors.New("Channel setupGuide must stay inside the plugin package")
	}
	path, err := filepath.EvalSymlinks(filepath.Join(directory, rel))
	if err != nil {
		return "", err
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || !workspace.Contains(directory, path) {
		return "", errors.New("Channel setupGuide must be a regular file inside the plugin package")
	}
	if info.Size() > 64<<10 {
		return "", errors.New("Channel setupGuide exceeds 64 KiB")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}
