package slack

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"lever/internal/channelcore"
	"lever/internal/model"
	"lever/internal/plugin"
)

const (
	PluginID          = "lever.slack"
	ChannelID         = "slack"
	defaultAPIBaseURL = "https://slack.com/api"
)

//go:embed icon.svg
var IconSVG string

//go:embed setup-manifest.json
var SetupGuide string

// Driver implements plugin.BotChannelDriver for Slack Socket Mode + Web API.
type Driver struct {
	APIBaseURL string
	HTTPClient *http.Client
}

func NewDriver() *Driver {
	return &Driver{APIBaseURL: defaultAPIBaseURL}
}

func (d *Driver) apiBase() string {
	if strings.TrimSpace(d.APIBaseURL) != "" {
		return strings.TrimRight(strings.TrimSpace(d.APIBaseURL), "/")
	}
	return defaultAPIBaseURL
}

func (d *Driver) client(timeout time.Duration) *http.Client {
	if d.HTTPClient != nil {
		return d.HTTPClient
	}
	return &http.Client{Timeout: timeout}
}

func (d *Driver) Verify(ctx context.Context, creds map[string]string) (plugin.BotIdentity, error) {
	appToken := strings.TrimSpace(creds["appToken"])
	botToken := strings.TrimSpace(creds["botToken"])
	if appToken == "" {
		return plugin.BotIdentity{}, errors.New("Slack App-Level Token (xapp-) is required")
	}
	if botToken == "" {
		return plugin.BotIdentity{}, errors.New("Slack Bot User OAuth Token (xoxb-) is required")
	}
	if d.apiBase() == defaultAPIBaseURL {
		if !strings.HasPrefix(appToken, "xapp-") {
			return plugin.BotIdentity{}, errors.New("Slack App-Level Token must start with xapp-")
		}
		if !strings.HasPrefix(botToken, "xoxb-") {
			return plugin.BotIdentity{}, errors.New("Slack Bot Token must start with xoxb-")
		}
	}
	inst := &instance{driver: d, appToken: appToken, botToken: botToken, userNames: map[string]string{}, chatNames: map[string]string{}}
	ident, err := inst.authTest(ctx)
	if err != nil {
		return plugin.BotIdentity{}, err
	}
	if _, err := inst.openSocketURL(ctx); err != nil {
		return plugin.BotIdentity{}, err
	}
	return ident, nil
}

func (d *Driver) NewInstance(creds map[string]string) (plugin.BotChannelInstance, error) {
	appToken := strings.TrimSpace(creds["appToken"])
	botToken := strings.TrimSpace(creds["botToken"])
	if appToken == "" || botToken == "" {
		return nil, errors.New("Slack appToken and botToken are required")
	}
	return &instance{
		driver:    d,
		appToken:  appToken,
		botToken:  botToken,
		userNames: make(map[string]string),
		chatNames: make(map[string]string),
	}, nil
}

type instance struct {
	driver    *Driver
	appToken  string
	botToken  string
	mu        sync.Mutex
	botUserID string
	botID     string
	botName   string
	userNames map[string]string
	chatNames map[string]string
}

func (in *instance) callJSON(ctx context.Context, method, token string, payload any, out any) error {
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, in.driver.apiBase()+"/"+method, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	return in.doSlackRequest(req, method, out)
}

func (in *instance) callGET(ctx context.Context, method, token string, params url.Values, out any) error {
	endpoint := in.driver.apiBase() + "/" + method
	if len(params) > 0 {
		endpoint += "?" + params.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	return in.doSlackRequest(req, method, out)
}

func (in *instance) doSlackRequest(req *http.Request, method string, out any) error {
	resp, err := in.driver.client(15 * time.Second).Do(req)
	if err != nil {
		if method == "chat.postMessage" {
			return &plugin.BotDeliverError{Err: plugin.ChannelDeliveryUnknown, Unknown: true}
		}
		return &plugin.BotDeliverError{Err: err, Retryable: true}
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		wait := 5 * time.Second
		if ra := strings.TrimSpace(resp.Header.Get("Retry-After")); ra != "" {
			if secs, err := strconv.Atoi(ra); err == nil && secs > 0 {
				wait = time.Duration(secs) * time.Second
			}
		}
		return &plugin.BotDeliverError{Err: fmt.Errorf("Slack %s rate limited (429)", method), Retryable: true, RetryAfter: wait}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		if method == "chat.postMessage" {
			return &plugin.BotDeliverError{Err: plugin.ChannelDeliveryUnknown, Unknown: true}
		}
		return &plugin.BotDeliverError{Err: err, Retryable: true}
	}
	if resp.StatusCode >= 500 {
		return &plugin.BotDeliverError{Err: fmt.Errorf("Slack %s HTTP %d", method, resp.StatusCode), Retryable: true}
	}
	var base struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(raw, &base); err != nil {
		return fmt.Errorf("Slack %s invalid JSON (HTTP %d)", method, resp.StatusCode)
	}
	if !base.OK {
		code := strings.TrimSpace(base.Error)
		switch code {
		case "invalid_auth", "not_authed", "token_revoked", "token_expired", "account_inactive", "not_allowed_token_type":
			return &plugin.BotDeliverError{
				Err:           channelcore.MarkTerminal("auth_failed", fmt.Errorf("Slack %s: %s", method, code)),
				TerminalState: "auth_failed",
			}
		case "ratelimited", "internal_error", "service_unavailable", "request_timeout":
			return &plugin.BotDeliverError{Err: fmt.Errorf("Slack %s: %s", method, code), Retryable: true, RetryAfter: 5 * time.Second}
		default:
			return fmt.Errorf("Slack %s: %s", method, code)
		}
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

func (in *instance) authTest(ctx context.Context) (plugin.BotIdentity, error) {
	var res struct {
		UserID string `json:"user_id"`
		BotID  string `json:"bot_id"`
		User   string `json:"user"`
		Team   string `json:"team"`
	}
	if err := in.callJSON(ctx, "auth.test", in.botToken, nil, &res); err != nil {
		return plugin.BotIdentity{}, err
	}
	in.mu.Lock()
	in.botUserID = res.UserID
	in.botID = res.BotID
	in.botName = res.User
	in.mu.Unlock()
	return plugin.BotIdentity{ID: res.UserID, Name: res.User, Username: res.BotID}, nil
}

func (in *instance) openSocketURL(ctx context.Context) (string, error) {
	var res struct {
		URL string `json:"url"`
	}
	if err := in.callJSON(ctx, "apps.connections.open", in.appToken, nil, &res); err != nil {
		return "", err
	}
	if strings.TrimSpace(res.URL) == "" {
		return "", errors.New("Slack apps.connections.open returned empty URL")
	}
	return res.URL, nil
}

type slackEnvelope struct {
	EnvelopeID string          `json:"envelope_id"`
	Type       string          `json:"type"`
	Payload    json.RawMessage `json:"payload"`
}

type slackEventPayload struct {
	Event slackEvent `json:"event"`
}

type slackEvent struct {
	Type        string `json:"type"`
	Subtype     string `json:"subtype"`
	Channel     string `json:"channel"`
	ChannelType string `json:"channel_type"`
	User        string `json:"user"`
	BotID       string `json:"bot_id"`
	Text        string `json:"text"`
	TS          string `json:"ts"`
	ThreadTS    string `json:"thread_ts"`
}

func (in *instance) Listen(ctx context.Context, onState func(state string, identity *plugin.BotIdentity), onMessage func(context.Context, plugin.BotInboundMessage) error) error {
	ident, err := in.authTest(ctx)
	if err != nil {
		return err
	}
	wsURL, err := in.openSocketURL(ctx)
	if err != nil {
		return err
	}
	dialCtx, dialCancel := context.WithTimeout(ctx, 20*time.Second)
	conn, _, err := websocket.Dial(dialCtx, wsURL, nil)
	dialCancel()
	if err != nil {
		return err
	}
	defer conn.Close(websocket.StatusNormalClosure, "")
	conn.SetReadLimit(4 << 20)

	if onState != nil {
		onState("online", &ident)
	}

	// Dispatch inbound events asynchronously so WebSocket reads and 3s envelope ACKs never block.
	genCtx, genCancel := context.WithCancel(ctx)
	eventQueue := make(chan slackEvent, 128)
	var workerWG sync.WaitGroup
	workerWG.Add(1)
	go func() {
		defer workerWG.Done()
		for {
			select {
			case <-genCtx.Done():
				return
			case ev := <-eventQueue:
				msg, ok := in.convertEvent(genCtx, ev)
				if !ok {
					continue
				}
				_ = onMessage(genCtx, msg)
			}
		}
	}()
	defer func() {
		genCancel()
		workerWG.Wait()
	}()

	// Keep WebSocket alive with periodic ping so silent disconnects surface quickly.
	pingDone := make(chan struct{})
	defer close(pingDone)
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-genCtx.Done():
				return
			case <-pingDone:
				return
			case <-ticker.C:
				pctx, cancel := context.WithTimeout(genCtx, 10*time.Second)
				err := conn.Ping(pctx)
				cancel()
				if err != nil {
					_ = conn.Close(websocket.StatusGoingAway, "ping timeout")
					return
				}
			}
		}
	}()

	for {
		_, data, err := conn.Read(genCtx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		var env slackEnvelope
		if err := json.Unmarshal(data, &env); err != nil {
			continue
		}
		// Immediately acknowledge Socket Mode envelope before doing any work.
		if env.EnvelopeID != "" {
			ack, _ := json.Marshal(map[string]string{"envelope_id": env.EnvelopeID})
			wctx, wcancel := context.WithTimeout(genCtx, 5*time.Second)
			_ = conn.Write(wctx, websocket.MessageText, ack)
			wcancel()
		}
		switch env.Type {
		case "disconnect":
			return errors.New("Slack requested Socket Mode reconnect")
		case "hello":
			continue
		case "events_api":
			var payload slackEventPayload
			if err := json.Unmarshal(env.Payload, &payload); err != nil {
				continue
			}
			select {
			case eventQueue <- payload.Event:
			default:
			}
		}
	}
}

func (in *instance) convertEvent(ctx context.Context, ev slackEvent) (plugin.BotInboundMessage, bool) {
	if ev.Type != "message" && ev.Type != "app_mention" {
		return plugin.BotInboundMessage{}, false
	}
	if ev.BotID != "" || ev.User == "" || ev.Channel == "" || ev.TS == "" {
		return plugin.BotInboundMessage{}, false
	}
	if ev.Subtype != "" && ev.Subtype != "file_share" && ev.Subtype != "thread_broadcast" {
		return plugin.BotInboundMessage{}, false
	}
	in.mu.Lock()
	botUserID := in.botUserID
	botName := in.botName
	in.mu.Unlock()
	if ev.User == botUserID {
		return plugin.BotInboundMessage{}, false
	}
	text := strings.TrimSpace(ev.Text)
	if text == "" {
		return plugin.BotInboundMessage{}, false
	}

	chatType := "group"
	if ev.ChannelType == "im" || strings.HasPrefix(ev.Channel, "D") {
		chatType = "dm"
	}

	var mentions []plugin.BotMention
	if botUserID != "" {
		tag := "<@" + botUserID + ">"
		if strings.Contains(text, tag) || ev.Type == "app_mention" {
			mentions = append(mentions, plugin.BotMention{
				Key:    tag,
				ID:     botUserID,
				Name:   botName,
				IsSelf: true,
			})
		}
	}

	createdAt := parseSlackTS(ev.TS)
	userName := in.lookupUserName(ctx, ev.User)
	chatName := ""
	if chatType == "dm" {
		chatName = userName
	} else {
		chatName = in.lookupChatName(ctx, ev.Channel)
	}

	return plugin.BotInboundMessage{
		ID:         ev.Channel + ":" + ev.TS,
		ChatID:     ev.Channel,
		ChatName:   chatName,
		ChatType:   chatType,
		UserID:     ev.User,
		UserName:   userName,
		SenderType: "user",
		Text:       text,
		ThreadID:   ev.ThreadTS,
		Mentions:   mentions,
		CreatedAt:  createdAt,
	}, true
}

func parseSlackTS(ts string) int64 {
	whole := ts
	if dot := strings.IndexByte(ts, '.'); dot >= 0 {
		whole = ts[:dot]
	}
	sec, _ := strconv.ParseInt(whole, 10, 64)
	return sec
}

func (in *instance) lookupUserName(ctx context.Context, userID string) string {
	in.mu.Lock()
	if name, ok := in.userNames[userID]; ok {
		in.mu.Unlock()
		return name
	}
	in.mu.Unlock()

	uctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var res struct {
		User struct {
			RealName string `json:"real_name"`
			Name     string `json:"name"`
			Profile  struct {
				DisplayName string `json:"display_name"`
			} `json:"profile"`
		} `json:"user"`
	}
	if err := in.callGET(uctx, "users.info", in.botToken, url.Values{"user": {userID}}, &res); err != nil {
		return ""
	}
	name := strings.TrimSpace(res.User.Profile.DisplayName)
	if name == "" {
		name = strings.TrimSpace(res.User.RealName)
	}
	if name == "" {
		name = strings.TrimSpace(res.User.Name)
	}
	if name != "" {
		in.mu.Lock()
		in.userNames[userID] = name
		in.mu.Unlock()
	}
	return name
}

func (in *instance) lookupChatName(ctx context.Context, channelID string) string {
	in.mu.Lock()
	if name, ok := in.chatNames[channelID]; ok {
		in.mu.Unlock()
		return name
	}
	in.mu.Unlock()

	cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var res struct {
		Channel struct {
			Name string `json:"name"`
		} `json:"channel"`
	}
	if err := in.callGET(cctx, "conversations.info", in.botToken, url.Values{"channel": {channelID}}, &res); err != nil {
		return ""
	}
	name := strings.TrimSpace(res.Channel.Name)
	if name != "" {
		in.mu.Lock()
		in.chatNames[channelID] = name
		in.mu.Unlock()
	}
	return name
}

func extractSlackTS(raw string) string {
	raw = strings.TrimSpace(raw)
	if idx := strings.LastIndex(raw, ":"); idx >= 0 {
		return raw[idx+1:]
	}
	return raw
}

func (in *instance) Deliver(ctx context.Context, req plugin.BotDeliverRequest) (plugin.BotDeliverReceipt, error) {
	if strings.TrimSpace(req.ChatID) == "" {
		return plugin.BotDeliverReceipt{}, errors.New("Slack channel ID is required")
	}
	text := req.Text
	if req.Markdown {
		text = markdownToSlackMrkdwn(text)
	}
	payload := map[string]any{
		"channel": req.ChatID,
		"text":    text,
	}
	threadTS := strings.TrimSpace(req.ThreadID)
	if threadTS == "" && req.ReplyInThread {
		threadTS = extractSlackTS(req.MessageID)
	}
	if threadTS != "" {
		payload["thread_ts"] = threadTS
	}
	var res struct {
		TS string `json:"ts"`
	}
	if err := in.callJSON(ctx, "chat.postMessage", in.botToken, payload, &res); err != nil {
		return plugin.BotDeliverReceipt{}, err
	}
	return plugin.BotDeliverReceipt{MessageID: res.TS, ThreadID: threadTS}, nil
}

func (in *instance) EditMessage(ctx context.Context, chatID, messageID, text string) error {
	ts := extractSlackTS(messageID)
	if chatID == "" || ts == "" {
		return errors.New("Slack channel and ts are required")
	}
	return in.callJSON(ctx, "chat.update", in.botToken, map[string]any{
		"channel": chatID,
		"ts":      ts,
		"text":    markdownToSlackMrkdwn(text),
	}, nil)
}

func (in *instance) AddReaction(ctx context.Context, chatID, messageID, emoji string) error {
	ts := extractSlackTS(messageID)
	name := normalizeSlackReaction(emoji)
	if chatID == "" || ts == "" || name == "" {
		return nil
	}
	err := in.callJSON(ctx, "reactions.add", in.botToken, map[string]any{
		"channel":   chatID,
		"timestamp": ts,
		"name":      name,
	}, nil)
	if err != nil && strings.Contains(err.Error(), "already_reacted") {
		return nil
	}
	return err
}

func (in *instance) RemoveReaction(ctx context.Context, chatID, messageID, emoji string) error {
	ts := extractSlackTS(messageID)
	name := normalizeSlackReaction(emoji)
	if chatID == "" || ts == "" || name == "" {
		return nil
	}
	err := in.callJSON(ctx, "reactions.remove", in.botToken, map[string]any{
		"channel":   chatID,
		"timestamp": ts,
		"name":      name,
	}, nil)
	if err != nil && strings.Contains(err.Error(), "no_reaction") {
		return nil
	}
	return err
}

func (in *instance) ListChats(ctx context.Context) ([]model.BotKnownChat, error) {
	var res struct {
		Channels []struct {
			ID       string `json:"id"`
			Name     string `json:"name"`
			IsMember bool   `json:"is_member"`
		} `json:"channels"`
	}
	params := url.Values{
		"types":            {"public_channel,private_channel"},
		"exclude_archived": {"true"},
		"limit":            {"100"},
	}
	if err := in.callGET(ctx, "conversations.list", in.botToken, params, &res); err != nil {
		return nil, err
	}
	out := make([]model.BotKnownChat, 0, len(res.Channels))
	for _, ch := range res.Channels {
		if !ch.IsMember || ch.ID == "" {
			continue
		}
		out = append(out, model.BotKnownChat{
			ChatID: ch.ID,
			Name:   "#" + ch.Name,
		})
	}
	return out, nil
}

func normalizeSlackReaction(raw string) string {
	s := strings.Trim(strings.TrimSpace(raw), ":")
	switch strings.ToLower(s) {
	case "", "none":
		return ""
	case "👀", "eyes", "typing", "get":
		return "eyes"
	case "✅", "done", "check", "white_check_mark":
		return "white_check_mark"
	case "👍", "ok", "+1", "thumbsup":
		return "thumbsup"
	default:
		return s
	}
}

var (
	reSlackLink    = regexp.MustCompile(`\[([^\]\n]+)\]\((https?://[^\)\s]+)\)`)
	reSlackBold    = regexp.MustCompile(`\*\*([^\*\n]+)\*\*`)
	reSlackHeading = regexp.MustCompile(`^#{1,6}\s+(.+)$`)
)

// markdownToSlackMrkdwn translates common Markdown constructs to Slack mrkdwn
// while leaving fenced code blocks verbatim.
func markdownToSlackMrkdwn(md string) string {
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	inCode := false
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inCode = !inCode
			continue
		}
		if inCode {
			continue
		}
		if m := reSlackHeading.FindStringSubmatch(line); len(m) == 2 {
			line = "*" + strings.TrimSpace(m[1]) + "*"
		}
		line = reSlackLink.ReplaceAllString(line, `<$2|$1>`)
		line = reSlackBold.ReplaceAllString(line, `*$1*`)
		lines[i] = line
	}
	return strings.Join(lines, "\n")
}
