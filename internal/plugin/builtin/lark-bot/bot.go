package larkbot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	larkws "github.com/larksuite/oapi-sdk-go/v3/ws"

	"lever/internal/channelcore"
	"lever/internal/model"
	"lever/internal/plugin"
)

const (
	PluginID  = "lever.feishu"
	ChannelID = "feishu"
	Feishu    = "feishu"
	Lark      = "lark"
)

const (
	feishuPermissionDeniedCode            = 230027
	feishuMessageWithdrawnCode            = 230011
	feishuMessageUpdateExpiredCode        = 230014
	feishuCardRateLimitCode               = 230020
	feishuMessageBeingSent                = 230049
	feishuThreadUnsupportedCode           = 230071
	feishuAggregatedThreadUnsupportedCode = 230072
	feishuMessageDeletedCode              = 230110
	feishuCardUUIDUsedCode                = 200770
	feishuCardStreamClosedCode            = 300309
	feishuScopeMissingCode                = 99991672
	feishuCrossAppOpenIDCode              = 99992361
	feishuRateLimitCode                   = 99991400
)

var errRetryable = errors.New("retryable Feishu delivery error")

var wsQueryParamRe = regexp.MustCompile(`\?[^\s"'<>]+`)

func sanitizeWSError(err error) string {
	if err == nil {
		return ""
	}
	return wsQueryParamRe.ReplaceAllString(err.Error(), "?[redacted]")
}

type Bot struct {
	appID, secret string
	base          string
	client        *http.Client
	gate          *channelcore.RateGate
	mu            sync.Mutex
	token         string
	expires       time.Time
}

func New(appID, secret, brand string) *Bot {
	base := "https://open.feishu.cn"
	if brand == Lark {
		base = "https://open.larksuite.com"
	}
	return &Bot{
		appID: appID, secret: secret, base: base,
		client: &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
		gate: channelcore.NewRateGate(channelcore.RateGateConfig{
			QPS:              15,
			Burst:            15,
			FailureThreshold: 5,
			FailureWindow:    30 * time.Second,
			ProbeInterval:    30 * time.Second,
		}),
	}
}

func (b *Bot) Listen(ctx context.Context, state func(string), receive func(context.Context, plugin.ChannelMessage) error) error {
	handler := dispatcher.NewEventDispatcher("", "").OnP2MessageReceiveV1(func(ctx context.Context, e *larkim.P2MessageReceiveV1) error {
		if e == nil || e.EventV2Base == nil || e.EventV2Base.Header == nil || e.EventV2Base.Header.AppID != b.appID || e.Event == nil {
			return nil
		}
		m, s := e.Event.Message, e.Event.Sender
		if m == nil || s == nil || s.SenderId == nil {
			return nil
		}
		chatType := value(m.ChatType)
		if chatType != "p2p" && chatType != "group" {
			return nil
		}
		senderType := value(s.SenderType)
		if senderType != "user" && senderType != "app" && senderType != "bot" {
			return nil
		}
		userID := value(s.SenderId.OpenId)
		if userID == "" {
			userID = value(s.SenderId.UserId)
		}
		msgType := value(m.MessageType)
		rawContent := value(m.Content)
		msg := plugin.ChannelMessage{
			ID:          value(m.MessageId),
			ChatID:      value(m.ChatId),
			ChatType:    chatType,
			UserID:      userID,
			SenderType:  senderType,
			Tenant:      e.TenantKey(),
			MessageType: msgType,
			CreateTime:  value(m.CreateTime),
			RootID:      value(m.RootId),
			ParentID:    value(m.ParentId),
			ThreadID:    value(m.ThreadId),
		}
		if msg.ID == "" || msg.ChatID == "" || msg.UserID == "" || msg.Tenant == "" {
			return nil
		}
		msg.Text = extractMessageText(msgType, rawContent)
		if msg.Text == "" {
			msg.Summary = extractMessageSummary(msgType, rawContent)
			if msg.Summary == "" {
				return nil
			}
		}
		for _, mention := range m.Mentions {
			if mention == nil {
				continue
			}
			openID := ""
			if mention.Id != nil {
				openID = value(mention.Id.OpenId)
			}
			msg.Mentions = append(msg.Mentions, plugin.ChannelMention{
				Key:    value(mention.Key),
				Name:   value(mention.Name),
				OpenID: openID,
			})
		}
		ctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
		defer cancel()
		return receive(ctx, msg)
	})
	handler.Config.Logger = quietFeishuLogger{}
	client := larkws.NewClient(b.appID, b.secret, larkws.WithDomain(b.base), larkws.WithHttpClient(b.client),
		larkws.WithAutoReconnect(false),
		larkws.WithLogger(quietFeishuLogger{}), larkws.WithEventHandler(handler),
		larkws.WithOnReady(func() { state("online") }),
		larkws.WithOnReconnected(func() { state("online") }),
		larkws.WithOnDisconnected(func() { state("connecting") }),
		larkws.WithOnError(func(err error) {
			slog.Warn("Feishu WebSocket error", "appId", b.appID, "error", sanitizeWSError(err))
		}),
	)
	err := client.Start(ctx)
	if err != nil && ctx.Err() == nil {
		slog.Warn("Feishu WebSocket stopped", "appId", b.appID, "error", sanitizeWSError(err))
		if isTerminalFeishuWSError(err) {
			return channelcore.MarkTerminal("error", err)
		}
	}
	return err
}

func isTerminalFeishuWSError(err error) bool {
	var ce *larkws.ClientError
	if !errors.As(err, &ce) {
		return false
	}
	switch ce.Code {
	case 10003, 10014, 20001, 1000040343, 1000040344:
		return true
	}
	msg := strings.ToLower(ce.Msg)
	return strings.Contains(msg, "invalid app") || strings.Contains(msg, "app_secret")
}

type feishuPostElement struct {
	Tag      string `json:"tag"`
	Text     string `json:"text"`
	Href     string `json:"href"`
	UserID   string `json:"user_id"`
	UserName string `json:"user_name"`
}

type feishuPostBody struct {
	Title   string                `json:"title"`
	Content [][]feishuPostElement `json:"content"`
}

func formatPostBody(body feishuPostBody) string {
	var parts []string
	if title := strings.TrimSpace(body.Title); title != "" {
		parts = append(parts, title)
	}
	for _, line := range body.Content {
		var lineBuf strings.Builder
		for _, elem := range line {
			switch elem.Tag {
			case "at":
				switch {
				case strings.HasPrefix(elem.UserID, "@_"):
					lineBuf.WriteString(elem.UserID)
				case strings.TrimSpace(elem.UserName) != "":
					lineBuf.WriteString("@" + strings.TrimSpace(elem.UserName))
				case strings.TrimSpace(elem.UserID) != "":
					lineBuf.WriteString("@" + strings.TrimSpace(elem.UserID))
				}
			case "a":
				t := strings.TrimSpace(elem.Text)
				href := strings.TrimSpace(elem.Href)
				switch {
				case t != "" && href != "" && !strings.Contains(t, href):
					lineBuf.WriteString(t + " (" + href + ")")
				case t != "":
					lineBuf.WriteString(t)
				case href != "":
					lineBuf.WriteString(href)
				}
			case "img":
				lineBuf.WriteString("[图片]")
			case "media":
				lineBuf.WriteString("[视频]")
			case "hr":
				lineBuf.WriteString("\n---\n")
			default:
				if elem.Text != "" {
					lineBuf.WriteString(elem.Text)
				}
			}
		}
		if s := strings.TrimSpace(lineBuf.String()); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}

func extractPostText(raw string) string {
	var direct feishuPostBody
	if json.Unmarshal([]byte(raw), &direct) == nil {
		if text := formatPostBody(direct); text != "" {
			return text
		}
	}
	var localized map[string]feishuPostBody
	if json.Unmarshal([]byte(raw), &localized) != nil || len(localized) == 0 {
		return ""
	}
	for _, key := range []string{"zh_cn", "en_us", "ja_jp"} {
		if body, ok := localized[key]; ok {
			if text := formatPostBody(body); text != "" {
				return text
			}
		}
	}
	for _, body := range localized {
		if text := formatPostBody(body); text != "" {
			return text
		}
	}
	return ""
}

func extractInteractiveText(raw string) string {
	// 1. Feishu GET /im/v1/messages simplified card shape: {"title":"...","elements":[[{tag,text,...}]]}.
	var stripped struct {
		Title    string                `json:"title"`
		Elements [][]feishuPostElement `json:"elements"`
	}
	if json.Unmarshal([]byte(raw), &stripped) == nil && (strings.TrimSpace(stripped.Title) != "" || len(stripped.Elements) > 0) {
		if text := formatPostBody(feishuPostBody{Title: stripped.Title, Content: stripped.Elements}); text != "" {
			return text
		}
	}
	// 2. Card JSON 1.0 / 2.0 structured walk.
	var doc map[string]any
	if json.Unmarshal([]byte(raw), &doc) != nil || len(doc) == 0 {
		return ""
	}
	var parts []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" {
			parts = append(parts, s)
		}
	}
	var walk func(v any, depth int)
	walk = func(v any, depth int) {
		if depth > 10 || v == nil {
			return
		}
		switch node := v.(type) {
		case []any:
			for _, item := range node {
				walk(item, depth+1)
			}
		case map[string]any:
			tag, _ := node["tag"].(string)
			switch tag {
			case "markdown", "lark_md", "plain_text":
				if c, ok := node["content"].(string); ok {
					add(c)
				}
				if t, ok := node["text"].(string); ok {
					add(t)
				}
				return
			case "text":
				if t, ok := node["text"].(string); ok {
					add(t)
					return
				}
			}
			if header, ok := node["header"].(map[string]any); ok {
				if title, ok := header["title"]; ok {
					walk(title, depth+1)
				}
				if sub, ok := header["subtitle"]; ok {
					walk(sub, depth+1)
				}
			}
			if title, ok := node["title"].(string); ok {
				add(title)
			}
			if content, ok := node["content"].(string); ok && tag == "" {
				add(content)
			}
			for _, key := range []string{"text", "body", "elements", "fields", "columns", "extra", "i18n_elements"} {
				if child, ok := node[key]; ok {
					walk(child, depth+1)
				}
			}
		}
	}
	walk(doc, 0)
	return strings.TrimSpace(strings.Join(parts, "\n"))
}

func extractMessageText(msgType, raw string) string {
	switch msgType {
	case "text":
		var content struct {
			Text string `json:"text"`
		}
		if json.Unmarshal([]byte(raw), &content) != nil {
			return ""
		}
		return strings.TrimSpace(content.Text)
	case "post":
		return extractPostText(raw)
	default:
		return ""
	}
}

func extractMessageSummary(msgType, raw string) string {
	switch msgType {
	case "text", "post":
		return extractMessageText(msgType, raw)
	case "interactive":
		if text := extractInteractiveText(raw); text != "" {
			return text
		}
		return "[卡片消息]"
	case "image":
		return "[图片]"
	case "file":
		var content struct {
			FileName string `json:"file_name"`
		}
		if json.Unmarshal([]byte(raw), &content) == nil && strings.TrimSpace(content.FileName) != "" {
			return "[文件: " + strings.TrimSpace(content.FileName) + "]"
		}
		return "[文件]"
	case "audio":
		return "[语音]"
	case "media":
		var content struct {
			FileName string `json:"file_name"`
		}
		if json.Unmarshal([]byte(raw), &content) == nil && strings.TrimSpace(content.FileName) != "" {
			return "[视频: " + strings.TrimSpace(content.FileName) + "]"
		}
		return "[视频]"
	case "sticker":
		return "[表情]"
	case "share_chat":
		return "[分享群聊]"
	case "share_user":
		return "[分享名片]"
	case "merge_forward":
		return "[合并转发消息]"
	default:
		if strings.TrimSpace(msgType) != "" {
			return "[" + strings.TrimSpace(msgType) + " 消息]"
		}
		return ""
	}
}

// SDK errors can include the credential-bearing connection URL.
type quietFeishuLogger struct{}

func (quietFeishuLogger) Debug(context.Context, ...any) {}
func (quietFeishuLogger) Info(context.Context, ...any)  {}
func (quietFeishuLogger) Warn(context.Context, ...any)  {}
func (quietFeishuLogger) Error(context.Context, ...any) {}

func value(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func (b *Bot) Verify(ctx context.Context) (string, error) {
	name, _, err := b.VerifyInfo(ctx)
	return name, err
}

func (b *Bot) VerifyInfo(ctx context.Context) (string, string, error) {
	token, err := b.accessToken(ctx)
	if err != nil {
		return "", "", err
	}
	var out struct {
		Bot struct {
			Name   string `json:"app_name"`
			OpenID string `json:"open_id"`
		} `json:"bot"`
	}
	if err := b.request(ctx, http.MethodGet, "/open-apis/bot/v3/info", token, nil, &out); err != nil {
		return "", "", err
	}
	if out.Bot.OpenID == "" {
		return "", "", errors.New("enable the Feishu app's bot capability first")
	}
	return out.Bot.Name, out.Bot.OpenID, nil
}

func (b *Bot) Reply(ctx context.Context, messageID, deliveryID, text string) error {
	return b.Deliver(ctx, plugin.ChannelSendOptions{
		MessageID:  messageID,
		DeliveryID: deliveryID,
		Text:       text,
	})
}

func (b *Bot) Send(ctx context.Context, chatID, deliveryID, text string) error {
	return b.Deliver(ctx, plugin.ChannelSendOptions{
		ChatID:     chatID,
		DeliveryID: deliveryID,
		Text:       text,
	})
}

type DeliveryReceipt struct {
	MessageID string
	RootID    string
	ThreadID  string
}

func (b *Bot) Deliver(ctx context.Context, opts plugin.ChannelSendOptions) error {
	_, err := b.DeliverWithReceipt(ctx, opts)
	return err
}

func (b *Bot) DeliverWithReceipt(ctx context.Context, opts plugin.ChannelSendOptions) (DeliveryReceipt, error) {
	msgType := "text"
	if opts.Card {
		msgType = "interactive"
	}
	contentStr := encodeMessageContent(opts.Text, opts.Card)
	return b.deliverContent(ctx, opts, msgType, contentStr)
}

func (b *Bot) deliverContent(ctx context.Context, opts plugin.ChannelSendOptions, msgType, contentStr string) (DeliveryReceipt, error) {
	token, err := b.accessToken(ctx)
	if err != nil {
		var fe *feishuError
		if !errors.As(err, &fe) || isRetryableFeishuError(fe) {
			return DeliveryReceipt{}, fmt.Errorf("%w: %v", errRetryable, err)
		}
		return DeliveryReceipt{}, err
	}
	path := ""
	receiveID := ""
	switch {
	case opts.OpenID != "":
		path = "/open-apis/im/v1/messages?receive_id_type=open_id"
		receiveID = opts.OpenID
	case opts.MessageID != "":
		path = "/open-apis/im/v1/messages/" + url.PathEscape(opts.MessageID) + "/reply"
	case opts.ChatID != "":
		path = "/open-apis/im/v1/messages?receive_id_type=chat_id"
		receiveID = opts.ChatID
	default:
		return DeliveryReceipt{}, errors.New("missing Feishu delivery target")
	}

	body := map[string]any{
		"msg_type": msgType,
		"content":  contentStr,
		"uuid":     opts.DeliveryID,
	}
	if receiveID != "" {
		body["receive_id"] = receiveID
	}
	if opts.MessageID != "" && opts.ReplyInThread {
		body["reply_in_thread"] = true
	}

	var out struct {
		Data struct {
			MessageID string `json:"message_id"`
			RootID    string `json:"root_id"`
			ThreadID  string `json:"thread_id"`
		} `json:"data"`
	}
	err = b.request(ctx, http.MethodPost, path, token, body, &out)
	var rejected *feishuError
	if errors.As(err, &rejected) &&
		(rejected.code == feishuThreadUnsupportedCode || rejected.code == feishuAggregatedThreadUnsupportedCode) &&
		opts.MessageID != "" && opts.ReplyInThread {
		slog.Info("Feishu chat does not support reply_in_thread, falling back to quote reply", "appId", b.appID, "code", rejected.code)
		delete(body, "reply_in_thread")
		out = struct {
			Data struct {
				MessageID string `json:"message_id"`
				RootID    string `json:"root_id"`
				ThreadID  string `json:"thread_id"`
			} `json:"data"`
		}{}
		err = b.request(ctx, http.MethodPost, path, token, body, &out)
		rejected = nil
	}
	if errors.As(err, &rejected) && rejected.code != feishuMessageBeingSent {
		return DeliveryReceipt{}, err
	}
	if err != nil || out.Data.MessageID == "" {
		return DeliveryReceipt{}, plugin.ChannelDeliveryUnknown
	}
	return DeliveryReceipt{
		MessageID: out.Data.MessageID,
		RootID:    out.Data.RootID,
		ThreadID:  out.Data.ThreadID,
	}, nil
}

func encodeMessageContent(text string, card bool) string {
	clipped := clipForFeishu(text)
	if card {
		payload := map[string]any{
			"schema": "2.0",
			"body": map[string]any{
				"elements": []map[string]any{
					{"tag": "markdown", "content": clipped},
				},
			},
		}
		raw, _ := json.Marshal(payload)
		return string(raw)
	}
	raw, _ := json.Marshal(map[string]string{"text": clipped})
	return string(raw)
}

func clipForFeishu(text string) string {
	// Feishu's text limit applies to the encoded content. Leave room for the
	// suffix and enclosing JSON when clipping a long answer.
	content, _ := json.Marshal(map[string]string{"text": text})
	if len(content) <= 24<<10 {
		return text
	}
	const previewRunes = 3500
	count := 0
	for i := range text {
		if count == previewRunes {
			return strings.TrimRightFunc(text[:i], unicode.IsSpace) + "\n\n[完整答复见 Lever · Full reply in Lever]"
		}
		count++
	}
	return text
}

func (b *Bot) AddReaction(ctx context.Context, messageID, emojiType string) (string, error) {
	if messageID == "" || emojiType == "" {
		return "", nil
	}
	token, err := b.accessToken(ctx)
	if err != nil {
		return "", err
	}
	body := map[string]any{
		"reaction_type": map[string]string{"emoji_type": emojiType},
	}
	var out struct {
		Data struct {
			ReactionID string `json:"reaction_id"`
		} `json:"data"`
	}
	path := "/open-apis/im/v1/messages/" + url.PathEscape(messageID) + "/reactions"
	if err := b.request(ctx, http.MethodPost, path, token, body, &out); err != nil {
		return "", err
	}
	return out.Data.ReactionID, nil
}

func (b *Bot) DeleteReaction(ctx context.Context, messageID, reactionID string) error {
	if messageID == "" || reactionID == "" {
		return nil
	}
	token, err := b.accessToken(ctx)
	if err != nil {
		return err
	}
	path := "/open-apis/im/v1/messages/" + url.PathEscape(messageID) + "/reactions/" + url.PathEscape(reactionID)
	var out struct{}
	return b.request(ctx, http.MethodDelete, path, token, nil, &out)
}

func (b *Bot) ListChats(ctx context.Context) ([]model.FeishuKnownChat, error) {
	token, err := b.accessToken(ctx)
	if err != nil {
		return nil, err
	}
	var out struct {
		Data struct {
			Items []struct {
				ChatID string `json:"chat_id"`
				Name   string `json:"name"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := b.request(ctx, http.MethodGet, "/open-apis/im/v1/chats?page_size=50", token, nil, &out); err != nil {
		return nil, err
	}
	chats := make([]model.FeishuKnownChat, 0, len(out.Data.Items))
	for _, item := range out.Data.Items {
		if item.ChatID == "" {
			continue
		}
		name := strings.TrimSpace(item.Name)
		if name == "" {
			name = item.ChatID
		}
		chats = append(chats, model.FeishuKnownChat{ChatID: item.ChatID, Name: name})
	}
	return chats, nil
}

type MessageDetail struct {
	MessageID      string
	RootID         string
	ParentID       string
	ThreadID       string
	ChatID         string
	MsgType        string
	CreateTime     string
	Deleted        bool
	SenderID       string
	SenderIDType   string
	SenderType     string
	SenderName     string
	OpenBotID      string
	UpperMessageID string
	Text           string
	Mentions       []plugin.ChannelMention
}

type feishuAPIItem struct {
	MessageID      string `json:"message_id"`
	RootID         string `json:"root_id"`
	ParentID       string `json:"parent_id"`
	ThreadID       string `json:"thread_id"`
	ChatID         string `json:"chat_id"`
	MsgType        string `json:"msg_type"`
	CreateTime     string `json:"create_time"`
	Deleted        bool   `json:"deleted"`
	UpperMessageID string `json:"upper_message_id"`
	Sender         struct {
		ID         string `json:"id"`
		IDType     string `json:"id_type"`
		SenderType string `json:"sender_type"`
		SenderName string `json:"sender_name"`
		OpenBotID  string `json:"open_bot_id"`
	} `json:"sender"`
	Body struct {
		Content string `json:"content"`
	} `json:"body"`
	Mentions []struct {
		Key    string `json:"key"`
		ID     string `json:"id"`
		IDType string `json:"id_type"`
		Name   string `json:"name"`
	} `json:"mentions"`
}

func (item feishuAPIItem) toDetail() MessageDetail {
	mentions := make([]plugin.ChannelMention, 0, len(item.Mentions))
	for _, m := range item.Mentions {
		openID := ""
		if m.IDType == "open_id" || strings.HasPrefix(m.ID, "ou_") {
			openID = strings.TrimSpace(m.ID)
		}
		mentions = append(mentions, plugin.ChannelMention{
			Key:    strings.TrimSpace(m.Key),
			Name:   strings.TrimSpace(m.Name),
			OpenID: openID,
		})
	}
	text := extractMessageSummary(item.MsgType, item.Body.Content)
	if text != "" && len(mentions) > 0 {
		for _, m := range mentions {
			if m.Key == "" {
				continue
			}
			label := m.Name
			if label == "" {
				label = m.OpenID
			}
			if label != "" {
				text = strings.ReplaceAll(text, m.Key, "@"+label)
			}
		}
		text = strings.TrimSpace(text)
	}
	return MessageDetail{
		MessageID:      strings.TrimSpace(item.MessageID),
		RootID:         strings.TrimSpace(item.RootID),
		ParentID:       strings.TrimSpace(item.ParentID),
		ThreadID:       strings.TrimSpace(item.ThreadID),
		ChatID:         strings.TrimSpace(item.ChatID),
		MsgType:        strings.TrimSpace(item.MsgType),
		CreateTime:     strings.TrimSpace(item.CreateTime),
		Deleted:        item.Deleted,
		SenderID:       strings.TrimSpace(item.Sender.ID),
		SenderIDType:   strings.TrimSpace(item.Sender.IDType),
		SenderType:     strings.TrimSpace(item.Sender.SenderType),
		SenderName:     strings.TrimSpace(item.Sender.SenderName),
		OpenBotID:      strings.TrimSpace(item.Sender.OpenBotID),
		UpperMessageID: strings.TrimSpace(item.UpperMessageID),
		Text:           text,
		Mentions:       mentions,
	}
}

// GetMessage fetches a single message (or merge_forward bundle) by message_id.
func (b *Bot) GetMessage(ctx context.Context, messageID string) (MessageDetail, error) {
	messageID = strings.TrimSpace(messageID)
	if messageID == "" {
		return MessageDetail{}, nil
	}
	token, err := b.accessToken(ctx)
	if err != nil {
		return MessageDetail{}, err
	}
	path := "/open-apis/im/v1/messages/" + url.PathEscape(messageID) + "?user_id_type=open_id"
	var out struct {
		Data struct {
			Items []feishuAPIItem `json:"items"`
		} `json:"data"`
	}
	if err := b.request(ctx, http.MethodGet, path, token, nil, &out); err != nil {
		return MessageDetail{}, err
	}
	if len(out.Data.Items) == 0 {
		return MessageDetail{}, nil
	}
	primary := out.Data.Items[0].toDetail()
	for _, item := range out.Data.Items {
		if item.MessageID == messageID {
			primary = item.toDetail()
			break
		}
	}
	if primary.MsgType == "merge_forward" && len(out.Data.Items) > 1 {
		var children []string
		for _, item := range out.Data.Items {
			if item.MessageID == primary.MessageID || item.Deleted {
				continue
			}
			d := item.toDetail()
			if d.Text == "" {
				continue
			}
			sender := d.SenderName
			if sender == "" {
				sender = d.SenderID
			}
			if sender != "" {
				children = append(children, "  - "+sender+": "+d.Text)
			} else {
				children = append(children, "  - "+d.Text)
			}
		}
		if len(children) > 0 {
			primary.Text = "[合并转发消息]\n" + strings.Join(children, "\n")
		}
	}
	return primary, nil
}

// ListMessages fetches up to limit recent messages from a chat ("chat") or thread ("thread")
// container in chronological order (oldest to newest), skipping deleted messages.
func (b *Bot) ListMessages(ctx context.Context, containerType, containerID string, limit int) ([]MessageDetail, error) {
	containerID = strings.TrimSpace(containerID)
	if containerID == "" || limit <= 0 {
		return nil, nil
	}
	if containerType != "thread" {
		containerType = "chat"
	}
	if limit > 50 {
		limit = 50
	}
	token, err := b.accessToken(ctx)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/open-apis/im/v1/messages?container_id_type=%s&container_id=%s&sort_type=ByCreateTimeDesc&page_size=%s",
		url.QueryEscape(containerType), url.QueryEscape(containerID), strconv.Itoa(limit))
	var out struct {
		Data struct {
			Items []feishuAPIItem `json:"items"`
		} `json:"data"`
	}
	if err := b.request(ctx, http.MethodGet, path, token, nil, &out); err != nil {
		return nil, err
	}
	items := out.Data.Items
	if len(items) == 0 {
		return nil, nil
	}
	msgs := make([]MessageDetail, 0, len(items))
	// Reverse from newest-first to chronological order.
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Deleted {
			continue
		}
		d := items[i].toDetail()
		if d.Text == "" {
			continue
		}
		msgs = append(msgs, d)
	}
	return msgs, nil
}

func (b *Bot) FetchHistory(ctx context.Context, chatID string, limit int) (string, error) {
	msgs, err := b.ListMessages(ctx, "chat", chatID, limit)
	if err != nil || len(msgs) == 0 {
		return "", err
	}
	lines := make([]string, 0, len(msgs))
	for _, msg := range msgs {
		sender := msg.SenderName
		if sender == "" {
			sender = msg.SenderID
		}
		if sender == "" {
			sender = msg.SenderType
		}
		if sender != "" {
			lines = append(lines, "["+sender+"]: "+msg.Text)
		} else {
			lines = append(lines, msg.Text)
		}
	}
	return strings.Join(lines, "\n"), nil
}

type feishuContactUser struct {
	OpenID          string `json:"open_id"`
	Name            string `json:"name"`
	EnName          string `json:"en_name"`
	Email           string `json:"email"`
	EnterpriseEmail string `json:"enterprise_email"`
	Avatar          struct {
		Avatar72  string `json:"avatar_72"`
		Avatar240 string `json:"avatar_240"`
	} `json:"avatar"`
}

func (u feishuContactUser) toModel(source string) model.FeishuContact {
	email := strings.TrimSpace(u.EnterpriseEmail)
	if email == "" {
		email = strings.TrimSpace(u.Email)
	}
	avatar := strings.TrimSpace(u.Avatar.Avatar72)
	if avatar == "" {
		avatar = strings.TrimSpace(u.Avatar.Avatar240)
	}
	return model.FeishuContact{
		OpenID:    strings.TrimSpace(u.OpenID),
		Name:      strings.TrimSpace(u.Name),
		EnName:    strings.TrimSpace(u.EnName),
		Email:     email,
		AvatarURL: avatar,
		Source:    source,
	}
}

// GetUser fetches a Feishu user's basic profile by open_id or union_id in this app's scope.
func (b *Bot) GetUser(ctx context.Context, userID, idType string) (model.FeishuContact, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return model.FeishuContact{}, errors.New("missing Feishu user id")
	}
	if idType == "" {
		idType = "open_id"
	}
	token, err := b.accessToken(ctx)
	if err != nil {
		return model.FeishuContact{}, err
	}
	path := "/open-apis/contact/v3/users/" + url.PathEscape(userID) + "?user_id_type=" + url.QueryEscape(idType)
	var out struct {
		Data struct {
			User feishuContactUser `json:"user"`
		} `json:"data"`
	}
	if err := b.request(ctx, http.MethodGet, path, token, nil, &out); err != nil {
		return model.FeishuContact{}, err
	}
	contact := out.Data.User.toModel("contact")
	if contact.OpenID == "" && idType == "open_id" {
		contact.OpenID = userID
	}
	return contact, nil
}

// ResolveUsersByContact resolves emails and/or mobile numbers into this app's open_ids.
func (b *Bot) ResolveUsersByContact(ctx context.Context, emails, mobiles []string) ([]string, error) {
	if len(emails) == 0 && len(mobiles) == 0 {
		return nil, nil
	}
	token, err := b.accessToken(ctx)
	if err != nil {
		return nil, err
	}
	body := map[string]any{
		"include_resigned": false,
	}
	if len(emails) > 0 {
		body["emails"] = emails
	}
	if len(mobiles) > 0 {
		body["mobiles"] = mobiles
	}
	var out struct {
		Data struct {
			UserList []struct {
				UserID string `json:"user_id"`
				Email  string `json:"email"`
				Mobile string `json:"mobile"`
			} `json:"user_list"`
		} `json:"data"`
	}
	if err := b.request(ctx, http.MethodPost, "/open-apis/contact/v3/users/batch_get_id?user_id_type=open_id", token, body, &out); err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(out.Data.UserList))
	ids := make([]string, 0, len(out.Data.UserList))
	for _, item := range out.Data.UserList {
		id := strings.TrimSpace(item.UserID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	return ids, nil
}

// ListDirectoryUsers lists users within the app's authorized contact visibility scope
// (up to maxUsers). Missing contact scopes are returned instead of aborting.
func (b *Bot) ListDirectoryUsers(ctx context.Context, maxUsers int) ([]model.FeishuContact, []string, error) {
	if maxUsers <= 0 {
		maxUsers = 200
	}
	token, err := b.accessToken(ctx)
	if err != nil {
		return nil, nil, err
	}
	var scopeOut struct {
		Data struct {
			DepartmentIDs []string `json:"department_ids"`
			UserIDs       []string `json:"user_ids"`
		} `json:"data"`
	}
	if err := b.request(ctx, http.MethodGet, "/open-apis/contact/v3/scopes?user_id_type=open_id&department_id_type=open_department_id&page_size=50", token, nil, &scopeOut); err != nil {
		if isScopeError(err) {
			return nil, []string{"contact:contact.base:readonly"}, nil
		}
		return nil, nil, err
	}

	var missing []string
	addMissing := func(scope string) {
		for _, s := range missing {
			if s == scope {
				return
			}
		}
		missing = append(missing, scope)
	}

	seen := make(map[string]bool)
	contacts := make([]model.FeishuContact, 0)
	addContact := func(c model.FeishuContact) {
		if c.OpenID == "" || seen[c.OpenID] || len(contacts) >= maxUsers {
			return
		}
		seen[c.OpenID] = true
		contacts = append(contacts, c)
	}

	// 1. Fetch direct users listed in scopes via batch endpoint (50 per call).
	directIDs := scopeOut.Data.UserIDs
	for i := 0; i < len(directIDs) && len(contacts) < maxUsers; i += 50 {
		end := min(i+50, len(directIDs))
		q := url.Values{}
		q.Set("user_id_type", "open_id")
		for _, id := range directIDs[i:end] {
			if trimmed := strings.TrimSpace(id); trimmed != "" {
				q.Add("user_ids", trimmed)
			}
		}
		var batchOut struct {
			Data struct {
				Items []feishuContactUser `json:"items"`
			} `json:"data"`
		}
		err := b.request(ctx, http.MethodGet, "/open-apis/contact/v3/users/batch?"+q.Encode(), token, nil, &batchOut)
		if isScopeError(err) {
			addMissing("contact:user.base:readonly")
			break
		}
		if err != nil {
			continue
		}
		for _, u := range batchOut.Data.Items {
			addContact(u.toModel("directory"))
		}
	}

	// 2. Breadth-first traverse authorized departments (bounded for responsiveness).
	const maxDepts = 20
	deptQueue := make([]string, 0, len(scopeOut.Data.DepartmentIDs))
	visitedDepts := make(map[string]bool)
	for _, id := range scopeOut.Data.DepartmentIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" && !visitedDepts[trimmed] {
			visitedDepts[trimmed] = true
			deptQueue = append(deptQueue, trimmed)
		}
	}
	deptNames := map[string]string{}
	processedDepts := 0
	for len(deptQueue) > 0 && len(contacts) < maxUsers && processedDepts < maxDepts {
		deptID := deptQueue[0]
		deptQueue = deptQueue[1:]
		processedDepts++

		pageToken := ""
		for page := 0; page < 4 && len(contacts) < maxUsers; page++ {
			q := url.Values{}
			q.Set("department_id", deptID)
			q.Set("department_id_type", "open_department_id")
			q.Set("user_id_type", "open_id")
			q.Set("page_size", "50")
			if pageToken != "" {
				q.Set("page_token", pageToken)
			}
			var deptUsers struct {
				Data struct {
					Items     []feishuContactUser `json:"items"`
					HasMore   bool                `json:"has_more"`
					PageToken string              `json:"page_token"`
				} `json:"data"`
			}
			err := b.request(ctx, http.MethodGet, "/open-apis/contact/v3/users/find_by_department?"+q.Encode(), token, nil, &deptUsers)
			if isScopeError(err) {
				addMissing("contact:user.base:readonly")
				break
			}
			if err != nil {
				break
			}
			for _, u := range deptUsers.Data.Items {
				c := u.toModel("directory")
				if c.Department == "" {
					c.Department = deptNames[deptID]
				}
				addContact(c)
			}
			if !deptUsers.Data.HasMore || deptUsers.Data.PageToken == "" {
				break
			}
			pageToken = deptUsers.Data.PageToken
		}

		// Queue child departments if budget remains.
		if len(contacts) < maxUsers && processedDepts+len(deptQueue) < maxDepts {
			var childOut struct {
				Data struct {
					Items []struct {
						OpenDepartmentID string `json:"open_department_id"`
						DepartmentID     string `json:"department_id"`
						Name             string `json:"name"`
					} `json:"items"`
				} `json:"data"`
			}
			childPath := "/open-apis/contact/v3/departments/" + url.PathEscape(deptID) + "/children?department_id_type=open_department_id&page_size=50"
			if err := b.request(ctx, http.MethodGet, childPath, token, nil, &childOut); err == nil {
				for _, child := range childOut.Data.Items {
					cid := strings.TrimSpace(child.OpenDepartmentID)
					if cid == "" {
						cid = strings.TrimSpace(child.DepartmentID)
					}
					if cid == "" || visitedDepts[cid] {
						continue
					}
					visitedDepts[cid] = true
					if name := strings.TrimSpace(child.Name); name != "" {
						deptNames[cid] = name
					}
					deptQueue = append(deptQueue, cid)
				}
			}
		}
	}

	return contacts, missing, nil
}

// ListChatMembers lists human members of a group chat with app-scoped open_ids and names.
func (b *Bot) ListChatMembers(ctx context.Context, chatID string, limit int) ([]model.FeishuContact, error) {
	chatID = strings.TrimSpace(chatID)
	if chatID == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 200
	}
	token, err := b.accessToken(ctx)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	members := make([]model.FeishuContact, 0)
	pageToken := ""
	for page := 0; page < 4 && len(members) < limit; page++ {
		q := url.Values{}
		q.Set("member_id_type", "open_id")
		q.Set("page_size", "100")
		if pageToken != "" {
			q.Set("page_token", pageToken)
		}
		var out struct {
			Data struct {
				Items []struct {
					MemberID string `json:"member_id"`
					Name     string `json:"name"`
				} `json:"items"`
				HasMore   bool   `json:"has_more"`
				PageToken string `json:"page_token"`
			} `json:"data"`
		}
		path := "/open-apis/im/v1/chats/" + url.PathEscape(chatID) + "/members?" + q.Encode()
		if err := b.request(ctx, http.MethodGet, path, token, nil, &out); err != nil {
			return nil, err
		}
		for _, item := range out.Data.Items {
			id := strings.TrimSpace(item.MemberID)
			if id == "" || seen[id] || len(members) >= limit {
				continue
			}
			seen[id] = true
			members = append(members, model.FeishuContact{
				OpenID: id,
				Name:   strings.TrimSpace(item.Name),
				Source: "chat",
			})
		}
		if !out.Data.HasMore || out.Data.PageToken == "" {
			break
		}
		pageToken = out.Data.PageToken
	}
	return members, nil
}

// ListAllChatMembers gathers deduplicated members from up to maxChats joined groups.
func (b *Bot) ListAllChatMembers(ctx context.Context, maxChats, maxUsers int) ([]model.FeishuContact, []string, error) {
	if maxChats <= 0 {
		maxChats = 10
	}
	if maxUsers <= 0 {
		maxUsers = 200
	}
	chats, err := b.ListChats(ctx)
	if err != nil {
		if isScopeError(err) {
			if parsed := MissingScopesFromError(err); len(parsed) > 0 {
				return nil, parsed, nil
			}
			return nil, []string{"im:chat:read"}, nil
		}
		return nil, nil, err
	}
	seen := make(map[string]bool)
	contacts := make([]model.FeishuContact, 0)
	var missing []string
	for i, chat := range chats {
		if i >= maxChats || len(contacts) >= maxUsers {
			break
		}
		members, err := b.ListChatMembers(ctx, chat.ChatID, maxUsers-len(contacts))
		if err != nil {
			if isScopeError(err) {
				missing = []string{"im:chat.members:read"}
				break
			}
			continue
		}
		for _, m := range members {
			if m.OpenID == "" || seen[m.OpenID] {
				continue
			}
			seen[m.OpenID] = true
			contacts = append(contacts, m)
		}
	}
	return contacts, missing, nil
}

// IsScopeError reports whether err is a Feishu missing-scope / forbidden API error.
func IsScopeError(err error) bool {
	return isScopeError(err)
}

// IsPermissionDeniedError reports whether err is Feishu code 230027 ("Lack of
// necessary permissions"), which IM endpoints return when the app passed basic
// gateway scope checks (e.g. im:message:readonly) but lacks chat-level scope
// such as im:message.group_msg.
func IsPermissionDeniedError(err error) bool {
	return isPermissionDeniedError(err)
}

// MissingScopesFromError returns canonical scope names reported by a Feishu
// permission error, if any were included in the API response.
func MissingScopesFromError(err error) []string {
	var fe *feishuError
	if !errors.As(err, &fe) || len(fe.scopes) == 0 {
		return nil
	}
	return append([]string(nil), fe.scopes...)
}

// IsCrossAppOpenIDError reports whether err indicates an open_id belongs to another app.
func IsCrossAppOpenIDError(err error) bool {
	var fe *feishuError
	return errors.As(err, &fe) && fe.code == feishuCrossAppOpenIDCode
}

// IsRetryableError reports whether err is a transient Feishu failure that is
// safe to retry automatically using the same idempotency uuid.
func IsRetryableError(err error) bool {
	if errors.Is(err, errRetryable) {
		return true
	}
	var fe *feishuError
	return errors.As(err, &fe) && isRetryableFeishuError(fe)
}

func isRetryableFeishuError(fe *feishuError) bool {
	return fe.status == http.StatusTooManyRequests ||
		fe.status == http.StatusRequestTimeout ||
		fe.status >= http.StatusInternalServerError ||
		fe.code == feishuRateLimitCode ||
		fe.code == feishuCardRateLimitCode
}

// ScopeCheckOptions controls which optional Feishu API probes CheckScopes runs
// based on the bot's active configuration.
type ScopeCheckOptions struct {
	ProbeChatID   string
	NeedsChatRead bool // Probe im:chat:read (joined groups list)
	NeedsGroupMsg bool // Probe im:message.group_msg (group history / non-@ triggers)
	NeedsCardKit  bool // Probe cardkit:card:write (Card 2.0 streaming)
}

// CheckScopes probes lightweight read endpoints to report missing scopes needed
// by the bot's current configuration.
func (b *Bot) CheckScopes(ctx context.Context, opts ScopeCheckOptions) []string {
	var missing []string
	addMissing := func(scopes ...string) {
		for _, s := range scopes {
			if s == "" {
				continue
			}
			dup := false
			for _, cur := range missing {
				if cur == s {
					dup = true
					break
				}
			}
			if !dup {
				missing = append(missing, s)
			}
		}
	}
	if !opts.NeedsChatRead && !opts.NeedsGroupMsg && !opts.NeedsCardKit {
		return nil
	}
	token, err := b.accessToken(ctx)
	if err != nil {
		return nil
	}
	probeChatID := strings.TrimSpace(opts.ProbeChatID)
	if opts.NeedsChatRead || (opts.NeedsGroupMsg && probeChatID == "") {
		var chatsOut struct {
			Data struct {
				Items []struct {
					ChatID string `json:"chat_id"`
				} `json:"items"`
			} `json:"data"`
		}
		err = b.request(ctx, http.MethodGet, "/open-apis/im/v1/chats?page_size=1", token, nil, &chatsOut)
		if isScopeError(err) {
			if opts.NeedsChatRead {
				if parsed := MissingScopesFromError(err); len(parsed) > 0 {
					addMissing(parsed...)
				} else {
					addMissing("im:chat:read")
				}
			}
		} else if err == nil && probeChatID == "" && len(chatsOut.Data.Items) > 0 {
			probeChatID = chatsOut.Data.Items[0].ChatID
		}
	}
	if opts.NeedsGroupMsg && probeChatID != "" {
		path := "/open-apis/im/v1/messages?container_id_type=chat&container_id=" + url.QueryEscape(probeChatID) + "&page_size=1"
		var msgOut struct{}
		if merr := b.request(ctx, http.MethodGet, path, token, nil, &msgOut); isScopeError(merr) {
			if parsed := MissingScopesFromError(merr); len(parsed) > 0 {
				addMissing(parsed...)
			} else if isPermissionDeniedError(merr) {
				addMissing("im:message.group_msg")
			} else {
				addMissing("im:message:readonly", "im:message.group_msg")
			}
		}
	}
	// Probe CardKit streaming scope via an unattached Card 2.0 entity creation.
	// Unattached entities are discarded without sending any IM message.
	if opts.NeedsCardKit {
		probeCard := BuildReplyCard(ReplyCardSpec{Answer: "probe"})
		if _, cerr := b.CreateCard(ctx, probeCard); isScopeError(cerr) {
			if parsed := MissingScopesFromError(cerr); len(parsed) > 0 {
				addMissing(parsed...)
			} else {
				addMissing("cardkit:card:write")
			}
		}
	}
	return missing
}

func isScopeError(err error) bool {
	var fe *feishuError
	return errors.As(err, &fe) && (fe.code == feishuScopeMissingCode || fe.code == feishuPermissionDeniedCode || fe.status == http.StatusForbidden)
}

func isPermissionDeniedError(err error) bool {
	var fe *feishuError
	return errors.As(err, &fe) && fe.code == feishuPermissionDeniedCode
}

var feishuScopeTokenRe = regexp.MustCompile(`\b(?:im|contact|cardkit):[a-z0-9_.:-]+\b`)

func extractFeishuErrorScopes(msg string, violations []string) []string {
	raw := make([]string, 0, len(violations)+4)
	raw = append(raw, violations...)
	for _, token := range feishuScopeTokenRe.FindAllString(msg, -1) {
		raw = append(raw, token)
	}
	if len(raw) == 0 {
		return nil
	}
	has := make(map[string]bool, len(raw))
	for _, s := range raw {
		s = strings.TrimSpace(s)
		if s != "" {
			has[s] = true
		}
	}
	// Prefer least-privilege canonical scopes when Feishu lists alternatives
	// (e.g. "[im:message, im:message:readonly]" -> "im:message:readonly").
	var out []string
	add := func(s string) {
		for _, cur := range out {
			if cur == s {
				return
			}
		}
		out = append(out, s)
	}
	if has["im:message:readonly"] || has["im:message"] {
		add("im:message:readonly")
	}
	if has["im:message.group_msg"] || has["im:message.group_msg:readonly"] {
		add("im:message.group_msg")
	}
	if has["im:chat:read"] || has["im:chat:readonly"] || has["im:chat"] {
		add("im:chat:read")
	}
	for _, s := range raw {
		s = strings.TrimSpace(s)
		switch s {
		case "", "im:message", "im:message:readonly", "im:message.group_msg", "im:message.group_msg:readonly", "im:chat", "im:chat:readonly", "im:chat:read":
			continue
		default:
			add(s)
		}
	}
	return out
}

type feishuError struct {
	code, status int
	msg          string
	scopes       []string
}

func (e *feishuError) Error() string {
	if e.msg != "" {
		return fmt.Sprintf("Feishu API rejected the request (HTTP %d, code %d: %s)", e.status, e.code, e.msg)
	}
	return fmt.Sprintf("Feishu API rejected the request (HTTP %d, code %d)", e.status, e.code)
}

func (b *Bot) accessToken(ctx context.Context) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if time.Now().Before(b.expires) {
		return b.token, nil
	}
	var out struct {
		Token  string `json:"tenant_access_token"`
		Expire int    `json:"expire"`
	}
	in := map[string]string{"app_id": b.appID, "app_secret": b.secret}
	if err := b.request(ctx, http.MethodPost, "/open-apis/auth/v3/tenant_access_token/internal", "", in, &out); err != nil {
		return "", err
	}
	if out.Token == "" {
		return "", errors.New("Feishu returned no tenant access token")
	}
	b.token, b.expires = out.Token, time.Now().Add(time.Duration(out.Expire-60)*time.Second)
	return b.token, nil
}

func (b *Bot) request(ctx context.Context, method, path, token string, body any, out any) error {
	gated := b.gate != nil && method != http.MethodGet && !strings.HasPrefix(path, "/open-apis/auth/")
	if gated {
		if err := b.gate.Acquire(ctx, b.appID); err != nil {
			if errors.Is(err, channelcore.ErrCircuitOpen) {
				return fmt.Errorf("%w: %v", errRetryable, err)
			}
			return err
		}
	}
	err := b.requestOnce(ctx, method, path, token, body, out)
	if gated {
		if err == nil {
			b.gate.RecordSuccess(b.appID)
		} else if IsRetryableError(err) || err.Error() == "cannot reach Feishu API" {
			b.gate.RecordFailure(b.appID)
		} else {
			b.gate.ReleaseProbe(b.appID)
		}
	}
	return err
}

func (b *Bot) requestOnce(ctx context.Context, method, path, token string, body any, out any) error {
	var raw []byte
	var reader io.Reader
	if body != nil {
		raw, _ = json.Marshal(body)
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, b.base+path, reader)
	if err != nil {
		return errors.New("cannot build Feishu API request")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := b.client.Do(req)
	if err != nil {
		return errors.New("cannot reach Feishu API")
	}
	defer res.Body.Close()
	if res.StatusCode >= 500 {
		return &feishuError{status: res.StatusCode, msg: "Feishu API is temporarily unavailable"}
	}
	if res.StatusCode == http.StatusRequestTimeout {
		return &feishuError{status: res.StatusCode, msg: "Feishu API request timed out"}
	}
	raw, err = io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return errors.New("invalid response from Feishu API")
	}
	var result struct {
		Code  *int   `json:"code"`
		Msg   string `json:"msg"`
		Error struct {
			PermissionViolations []struct {
				Subject string `json:"subject"`
			} `json:"permission_violations"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &result)
	fullMsg := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(result.Msg, "\r", " "), "\n", " "))
	violations := make([]string, 0, len(result.Error.PermissionViolations))
	for _, pv := range result.Error.PermissionViolations {
		if s := strings.TrimSpace(pv.Subject); s != "" {
			violations = append(violations, s)
		}
	}
	scopes := extractFeishuErrorScopes(fullMsg, violations)
	msg := fullMsg
	if len(msg) > 200 {
		msg = msg[:200]
	}
	if result.Code != nil && *result.Code != 0 {
		return &feishuError{code: *result.Code, status: res.StatusCode, msg: msg, scopes: scopes}
	}
	if res.StatusCode >= 400 {
		return &feishuError{status: res.StatusCode, msg: msg, scopes: scopes}
	}
	if res.StatusCode != http.StatusOK || result.Code == nil {
		return errors.New("invalid response from Feishu API")
	}
	if out != nil && json.Unmarshal(raw, out) != nil {
		return errors.New("invalid response from Feishu API")
	}
	return nil
}

var _ plugin.ChannelAdapter = (*Bot)(nil)
var _ larkcore.Logger = quietFeishuLogger{}
