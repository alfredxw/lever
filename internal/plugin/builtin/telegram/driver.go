package telegram

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"lever/internal/channelcore"
	"lever/internal/plugin"
)

const (
	PluginID       = "lever.telegram"
	ChannelID      = "telegram"
	defaultBaseURL = "https://api.telegram.org"
)

//go:embed icon.svg
var IconSVG string

// Driver implements plugin.BotChannelDriver for Telegram Bot API (HTTPS Long Polling).
type Driver struct {
	BaseURL    string
	HTTPClient *http.Client
}

func NewDriver() *Driver {
	return &Driver{BaseURL: defaultBaseURL}
}

func (d *Driver) baseURL() string {
	if strings.TrimSpace(d.BaseURL) != "" {
		return strings.TrimRight(strings.TrimSpace(d.BaseURL), "/")
	}
	return defaultBaseURL
}

func (d *Driver) client(timeout time.Duration) *http.Client {
	if d.HTTPClient != nil {
		return d.HTTPClient
	}
	return &http.Client{Timeout: timeout}
}

func validateTelegramToken(token string) error {
	if token == "" {
		return errors.New("Telegram Bot Token is required")
	}
	if strings.ContainsAny(token, "/?#@ \t\r\n") {
		return errors.New("Telegram Bot Token contains invalid characters")
	}
	return nil
}

func (d *Driver) Verify(ctx context.Context, creds map[string]string) (plugin.BotIdentity, error) {
	token := strings.TrimSpace(creds["botToken"])
	if err := validateTelegramToken(token); err != nil {
		return plugin.BotIdentity{}, err
	}
	inst := &instance{driver: d, token: token}
	return inst.getMe(ctx)
}

func (d *Driver) NewInstance(creds map[string]string) (plugin.BotChannelInstance, error) {
	token := strings.TrimSpace(creds["botToken"])
	if err := validateTelegramToken(token); err != nil {
		return nil, err
	}
	return &instance{driver: d, token: token}, nil
}

type instance struct {
	driver      *Driver
	token       string
	mu          sync.Mutex
	offset      int64
	botID       string
	botUsername string
}

type tgEnvelope struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	ErrorCode   int             `json:"error_code"`
	Description string          `json:"description"`
	Parameters  *tgParameters   `json:"parameters"`
}

type tgParameters struct {
	RetryAfter int `json:"retry_after"`
}

type tgUser struct {
	ID        int64  `json:"id"`
	IsBot     bool   `json:"is_bot"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Username  string `json:"username"`
}

type tgChat struct {
	ID        int64  `json:"id"`
	Type      string `json:"type"`
	Title     string `json:"title"`
	Username  string `json:"username"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
}

type tgEntity struct {
	Type   string `json:"type"`
	Offset int    `json:"offset"`
	Length int    `json:"length"`
}

type tgMessage struct {
	MessageID       int64      `json:"message_id"`
	MessageThreadID int64      `json:"message_thread_id"`
	From            *tgUser    `json:"from"`
	Chat            tgChat     `json:"chat"`
	Date            int64      `json:"date"`
	Text            string     `json:"text"`
	Caption         string     `json:"caption"`
	Entities        []tgEntity `json:"entities"`
	CaptionEntities []tgEntity `json:"caption_entities"`
	ReplyToMessage  *tgMessage `json:"reply_to_message"`
}

type tgUpdate struct {
	UpdateID int64      `json:"update_id"`
	Message  *tgMessage `json:"message"`
}

func (in *instance) sanitizeErr(err error) error {
	if err == nil || in.token == "" {
		return err
	}
	s := strings.ReplaceAll(err.Error(), in.token, "<redacted>")
	if s == err.Error() {
		return err
	}
	return errors.New(s)
}

func (in *instance) callAPI(ctx context.Context, method string, payload any, timeout time.Duration) (json.RawMessage, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	endpoint := fmt.Sprintf("%s/bot%s/%s", in.driver.baseURL(), url.PathEscape(in.token), method)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, in.sanitizeErr(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := in.driver.client(timeout).Do(req)
	if err != nil {
		if method == "sendMessage" {
			return nil, &plugin.BotDeliverError{Err: plugin.ChannelDeliveryUnknown, Unknown: true}
		}
		return nil, &plugin.BotDeliverError{Err: in.sanitizeErr(err), Retryable: true}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		if method == "sendMessage" {
			return nil, &plugin.BotDeliverError{Err: plugin.ChannelDeliveryUnknown, Unknown: true}
		}
		return nil, &plugin.BotDeliverError{Err: in.sanitizeErr(err), Retryable: true}
	}
	var env tgEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		if resp.StatusCode == http.StatusUnauthorized {
			return nil, channelcore.MarkTerminal("auth_failed", errors.New("Telegram rejected the bot token (401 Unauthorized)"))
		}
		if resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests {
			return nil, &plugin.BotDeliverError{Err: fmt.Errorf("Telegram API HTTP %d", resp.StatusCode), Retryable: true}
		}
		return nil, fmt.Errorf("Telegram API invalid response (HTTP %d)", resp.StatusCode)
	}
	if !env.OK {
		desc := strings.TrimSpace(env.Description)
		if desc == "" {
			desc = fmt.Sprintf("Telegram API error %d", env.ErrorCode)
		}
		code := env.ErrorCode
		if code == 0 {
			code = resp.StatusCode
		}
		switch code {
		case http.StatusUnauthorized:
			return nil, &plugin.BotDeliverError{
				Err:           channelcore.MarkTerminal("auth_failed", errors.New(desc)),
				TerminalState: "auth_failed",
			}
		case http.StatusConflict:
			if method == "getUpdates" {
				return nil, channelcore.MarkTerminal("conflict", errors.New("Telegram polling conflict (409): another bot instance or webhook is active for this token"))
			}
			return nil, fmt.Errorf("telegram %s (%d): %s", method, code, desc)
		case http.StatusTooManyRequests:
			wait := 3 * time.Second
			if env.Parameters != nil && env.Parameters.RetryAfter > 0 {
				wait = time.Duration(env.Parameters.RetryAfter) * time.Second
			}
			return nil, &plugin.BotDeliverError{Err: errors.New(desc), Retryable: true, RetryAfter: wait}
		default:
			if code >= 500 {
				return nil, &plugin.BotDeliverError{Err: errors.New(desc), Retryable: true}
			}
			return nil, fmt.Errorf("telegram %s (%d): %s", method, code, desc)
		}
	}
	return env.Result, nil
}

func (in *instance) getMe(ctx context.Context) (plugin.BotIdentity, error) {
	raw, err := in.callAPI(ctx, "getMe", map[string]any{}, 15*time.Second)
	if err != nil {
		return plugin.BotIdentity{}, err
	}
	var u tgUser
	if err := json.Unmarshal(raw, &u); err != nil {
		return plugin.BotIdentity{}, err
	}
	name := strings.TrimSpace(strings.TrimSpace(u.FirstName + " " + u.LastName))
	if name == "" {
		name = u.Username
	}
	id := strconv.FormatInt(u.ID, 10)
	in.mu.Lock()
	in.botID = id
	in.botUsername = u.Username
	in.mu.Unlock()
	return plugin.BotIdentity{ID: id, Name: name, Username: u.Username}, nil
}

func (in *instance) Listen(ctx context.Context, onState func(state string, identity *plugin.BotIdentity), onMessage func(context.Context, plugin.BotInboundMessage) error) error {
	ident, err := in.getMe(ctx)
	if err != nil {
		return err
	}
	if onState != nil {
		onState("online", &ident)
	}

	pollTimeout := 25
	for ctx.Err() == nil {
		in.mu.Lock()
		offset := in.offset
		botID := in.botID
		botUsername := in.botUsername
		in.mu.Unlock()

		payload := map[string]any{
			"timeout":         pollTimeout,
			"allowed_updates": []string{"message"},
		}
		if offset > 0 {
			payload["offset"] = offset
		}
		raw, err := in.callAPI(ctx, "getUpdates", payload, time.Duration(pollTimeout+12)*time.Second)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if retryable, wait := plugin.IsBotDeliverRetryable(err); retryable && wait > 0 {
				select {
				case <-ctx.Done():
					return nil
				case <-time.After(wait):
					continue
				}
			}
			return err
		}
		var updates []tgUpdate
		if err := json.Unmarshal(raw, &updates); err != nil {
			return err
		}
		for _, upd := range updates {
			if upd.Message != nil {
				msg, ok := convertTelegramMessage(upd.Message, botID, botUsername)
				if ok {
					if herr := onMessage(ctx, msg); herr != nil {
						return herr
					}
				}
			}
			in.mu.Lock()
			if upd.UpdateID+1 > in.offset {
				in.offset = upd.UpdateID + 1
			}
			in.mu.Unlock()
		}
	}
	return nil
}

func convertTelegramMessage(m *tgMessage, botID, botUsername string) (plugin.BotInboundMessage, bool) {
	if m == nil || m.From == nil || m.From.IsBot {
		return plugin.BotInboundMessage{}, false
	}
	rawText := m.Text
	entities := m.Entities
	if rawText == "" {
		rawText = m.Caption
		entities = m.CaptionEntities
	}
	text := strings.TrimSpace(rawText)
	if text == "" {
		return plugin.BotInboundMessage{}, false
	}
	chatType := "group"
	if m.Chat.Type == "private" {
		chatType = "dm"
	}
	userName := strings.TrimSpace(m.From.FirstName + " " + m.From.LastName)
	if userName == "" {
		userName = m.From.Username
	}
	chatName := strings.TrimSpace(m.Chat.Title)
	if chatName == "" {
		chatName = userName
	}

	var mentions []plugin.BotMention
	selfMentioned := false
	for _, ent := range entities {
		if ent.Type != "mention" {
			continue
		}
		key := utf16Slice(rawText, ent.Offset, ent.Length)
		if key == "" {
			continue
		}
		isSelf := botUsername != "" && strings.EqualFold(strings.TrimPrefix(key, "@"), botUsername)
		if isSelf {
			selfMentioned = true
		}
		mentions = append(mentions, plugin.BotMention{
			Key:    key,
			ID:     mapIf(isSelf, botID),
			Name:   strings.TrimPrefix(key, "@"),
			IsSelf: isSelf,
		})
	}
	if !selfMentioned && m.ReplyToMessage != nil && m.ReplyToMessage.From != nil && botID != "" {
		if strconv.FormatInt(m.ReplyToMessage.From.ID, 10) == botID {
			mentions = append(mentions, plugin.BotMention{
				ID:     botID,
				Name:   botUsername,
				IsSelf: true,
			})
		}
	}

	var threadID, parentID string
	if m.MessageThreadID != 0 {
		threadID = strconv.FormatInt(m.MessageThreadID, 10)
	}
	if m.ReplyToMessage != nil && m.ReplyToMessage.MessageID != 0 {
		parentID = strconv.FormatInt(m.ReplyToMessage.MessageID, 10)
	}

	return plugin.BotInboundMessage{
		ID:         strconv.FormatInt(m.Chat.ID, 10) + ":" + strconv.FormatInt(m.MessageID, 10),
		ChatID:     strconv.FormatInt(m.Chat.ID, 10),
		ChatName:   chatName,
		ChatType:   chatType,
		UserID:     strconv.FormatInt(m.From.ID, 10),
		UserName:   userName,
		SenderType: "user",
		Text:       text,
		ParentID:   parentID,
		ThreadID:   threadID,
		Mentions:   mentions,
		CreatedAt:  m.Date,
	}, true
}

func mapIf(cond bool, val string) string {
	if cond {
		return val
	}
	return ""
}

func utf16Slice(s string, offset, length int) string {
	if offset < 0 || length <= 0 {
		return ""
	}
	units := utf16.Encode([]rune(s))
	if offset >= len(units) {
		return ""
	}
	end := offset + length
	if end > len(units) {
		end = len(units)
	}
	return string(utf16.Decode(units[offset:end]))
}

func parseTelegramMessageID(raw string) int64 {
	raw = strings.TrimSpace(raw)
	if idx := strings.LastIndex(raw, ":"); idx >= 0 {
		raw = raw[idx+1:]
	}
	n, _ := strconv.ParseInt(raw, 10, 64)
	return n
}

func (in *instance) Deliver(ctx context.Context, req plugin.BotDeliverRequest) (plugin.BotDeliverReceipt, error) {
	if strings.TrimSpace(req.ChatID) == "" {
		return plugin.BotDeliverReceipt{}, errors.New("Telegram chatId is required")
	}
	payload := map[string]any{
		"chat_id": req.ChatID,
		"text":    req.Text,
	}
	if req.Markdown {
		payload["text"] = markdownToTelegramHTML(req.Text)
		payload["parse_mode"] = "HTML"
	}
	if tid, err := strconv.ParseInt(strings.TrimSpace(req.ThreadID), 10, 64); err == nil && tid > 0 {
		payload["message_thread_id"] = tid
	}
	if replyID := parseTelegramMessageID(req.MessageID); replyID > 0 && (req.ReplyInThread || req.QuoteReply) {
		payload["reply_parameters"] = map[string]any{
			"message_id":                  replyID,
			"allow_sending_without_reply": true,
		}
	}

	raw, err := in.callAPI(ctx, "sendMessage", payload, 15*time.Second)
	if err != nil && req.Markdown && strings.Contains(strings.ToLower(err.Error()), "parse") {
		delete(payload, "parse_mode")
		payload["text"] = req.Text
		raw, err = in.callAPI(ctx, "sendMessage", payload, 15*time.Second)
	}
	if err != nil {
		return plugin.BotDeliverReceipt{}, err
	}
	var sent tgMessage
	_ = json.Unmarshal(raw, &sent)
	rec := plugin.BotDeliverReceipt{}
	if sent.MessageID != 0 {
		rec.MessageID = strconv.FormatInt(sent.MessageID, 10)
	}
	if sent.MessageThreadID != 0 {
		rec.ThreadID = strconv.FormatInt(sent.MessageThreadID, 10)
	} else {
		rec.ThreadID = req.ThreadID
	}
	return rec, nil
}

func (in *instance) EditMessage(ctx context.Context, chatID, messageID, text string) error {
	mid := parseTelegramMessageID(messageID)
	if chatID == "" || mid == 0 {
		return errors.New("Telegram chatId and messageId are required")
	}
	payload := map[string]any{
		"chat_id":    chatID,
		"message_id": mid,
		"text":       markdownToTelegramHTML(text),
		"parse_mode": "HTML",
	}
	_, err := in.callAPI(ctx, "editMessageText", payload, 12*time.Second)
	if err != nil {
		lower := strings.ToLower(err.Error())
		if strings.Contains(lower, "message is not modified") {
			return nil
		}
		if strings.Contains(lower, "parse") {
			delete(payload, "parse_mode")
			payload["text"] = text
			_, err = in.callAPI(ctx, "editMessageText", payload, 12*time.Second)
			if err != nil && strings.Contains(strings.ToLower(err.Error()), "message is not modified") {
				return nil
			}
		}
	}
	return err
}

func (in *instance) AddReaction(ctx context.Context, chatID, messageID, emoji string) error {
	mid := parseTelegramMessageID(messageID)
	if chatID == "" || mid == 0 {
		return nil
	}
	mapped := normalizeTelegramEmoji(emoji)
	if mapped == "" {
		return nil
	}
	_, err := in.callAPI(ctx, "setMessageReaction", map[string]any{
		"chat_id":    chatID,
		"message_id": mid,
		"reaction":   []map[string]string{{"type": "emoji", "emoji": mapped}},
	}, 8*time.Second)
	return err
}

func (in *instance) RemoveReaction(ctx context.Context, chatID, messageID, _ string) error {
	mid := parseTelegramMessageID(messageID)
	if chatID == "" || mid == 0 {
		return nil
	}
	_, err := in.callAPI(ctx, "setMessageReaction", map[string]any{
		"chat_id":    chatID,
		"message_id": mid,
		"reaction":   []any{},
	}, 8*time.Second)
	return err
}

func normalizeTelegramEmoji(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "none":
		return ""
	case "eyes", "typing", "get":
		return "👀"
	case "ok", "thumbsup", "+1":
		return "👍"
	case "done", "check", "white_check_mark":
		return "👌"
	default:
		return strings.TrimSpace(raw)
	}
}

var (
	reTGInlineCode = regexp.MustCompile("`([^`\n]+)`")
	reTGBold       = regexp.MustCompile(`\*\*([^\*\n]+)\*\*`)
	reTGLink       = regexp.MustCompile(`\[([^\]\n]+)\]\((https?://[^\)\s]+)\)`)
)

// markdownToTelegramHTML converts common Markdown constructs into Telegram-safe
// HTML while keeping fenced code blocks intact.
func markdownToTelegramHTML(md string) string {
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	var out strings.Builder
	inCode := false
	var codeBuf strings.Builder
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			if !inCode {
				inCode = true
				codeBuf.Reset()
			} else {
				inCode = false
				out.WriteString("<pre><code>")
				out.WriteString(html.EscapeString(strings.TrimRight(codeBuf.String(), "\n")))
				out.WriteString("</code></pre>")
				if i < len(lines)-1 {
					out.WriteByte('\n')
				}
			}
			continue
		}
		if inCode {
			codeBuf.WriteString(line)
			codeBuf.WriteByte('\n')
			continue
		}
		escaped := html.EscapeString(line)
		// Preserve inline code spans before bold/link replacement.
		var codes []string
		escaped = reTGInlineCode.ReplaceAllStringFunc(escaped, func(m string) string {
			sub := reTGInlineCode.FindStringSubmatch(m)
			idx := len(codes)
			codes = append(codes, "<code>"+sub[1]+"</code>")
			return fmt.Sprintf("\x00CODE%d\x00", idx)
		})
		escaped = reTGLink.ReplaceAllString(escaped, `<a href="$2">$1</a>`)
		escaped = reTGBold.ReplaceAllString(escaped, `<b>$1</b>`)
		for idx, c := range codes {
			escaped = strings.ReplaceAll(escaped, fmt.Sprintf("\x00CODE%d\x00", idx), c)
		}
		out.WriteString(escaped)
		if i < len(lines)-1 {
			out.WriteByte('\n')
		}
	}
	if inCode {
		out.WriteString("<pre><code>")
		out.WriteString(html.EscapeString(strings.TrimRight(codeBuf.String(), "\n")))
		out.WriteString("</code></pre>")
	}
	return out.String()
}
