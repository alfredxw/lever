package discord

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
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"lever/internal/channelcore"
	"lever/internal/plugin"
)

const (
	PluginID          = "lever.discord"
	ChannelID         = "discord"
	defaultAPIBaseURL = "https://discord.com/api/v10"
	gatewayIntents    = (1 << 0) | (1 << 9) | (1 << 12) | (1 << 15) // GUILDS | GUILD_MESSAGES | DIRECT_MESSAGES | MESSAGE_CONTENT
)

//go:embed icon.svg
var IconSVG string

// Driver implements plugin.BotChannelDriver for Discord Gateway v10 + REST API.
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
	token := normalizeBotToken(creds["botToken"])
	if token == "" {
		return plugin.BotIdentity{}, errors.New("Discord Bot Token is required")
	}
	inst := &instance{driver: d, token: token}
	return inst.currentUser(ctx)
}

func (d *Driver) NewInstance(creds map[string]string) (plugin.BotChannelInstance, error) {
	token := normalizeBotToken(creds["botToken"])
	if token == "" {
		return nil, errors.New("Discord Bot Token is required")
	}
	allowed := map[string]bool{}
	for _, part := range strings.FieldsFunc(creds["allowedGuildIds"], func(r rune) bool {
		return r == ',' || r == ';' || r == '\n' || r == ' '
	}) {
		if id := strings.TrimSpace(part); id != "" {
			allowed[id] = true
		}
	}
	return &instance{
		driver:        d,
		token:         token,
		allowedGuilds: allowed,
	}, nil
}

func normalizeBotToken(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "Bot ")
	return strings.TrimSpace(s)
}

type instance struct {
	driver        *Driver
	token         string
	allowedGuilds map[string]bool

	mu               sync.Mutex
	botID            string
	botName          string
	botUsername      string
	sessionID        string
	resumeGatewayURL string
	lastSeq          int64
}

func (in *instance) doREST(ctx context.Context, method, path string, payload any, out any) error {
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, in.driver.apiBase()+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bot "+in.token)
	req.Header.Set("User-Agent", "LeverBot (https://lever.app, 1.0)")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := in.driver.client(15 * time.Second).Do(req)
	if err != nil {
		if method == http.MethodPost && strings.HasSuffix(path, "/messages") {
			return &plugin.BotDeliverError{Err: plugin.ChannelDeliveryUnknown, Unknown: true}
		}
		return &plugin.BotDeliverError{Err: err, Retryable: true}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		if method == http.MethodPost && strings.HasSuffix(path, "/messages") {
			return &plugin.BotDeliverError{Err: plugin.ChannelDeliveryUnknown, Unknown: true}
		}
		return &plugin.BotDeliverError{Err: err, Retryable: true}
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return &plugin.BotDeliverError{
			Err:           channelcore.MarkTerminal("auth_failed", errors.New("Discord rejected the bot token (401 Unauthorized)")),
			TerminalState: "auth_failed",
		}
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		wait := 3 * time.Second
		var rl struct {
			RetryAfter float64 `json:"retry_after"`
		}
		if json.Unmarshal(raw, &rl) == nil && rl.RetryAfter > 0 {
			wait = time.Duration(rl.RetryAfter*float64(time.Second)) + 200*time.Millisecond
		} else if h := strings.TrimSpace(resp.Header.Get("Retry-After")); h != "" {
			if secs, err := strconv.ParseFloat(h, 64); err == nil && secs > 0 {
				wait = time.Duration(secs * float64(time.Second))
			}
		}
		return &plugin.BotDeliverError{Err: errors.New("Discord API rate limited (429)"), Retryable: true, RetryAfter: wait}
	}
	if resp.StatusCode >= 500 {
		return &plugin.BotDeliverError{Err: fmt.Errorf("Discord API HTTP %d", resp.StatusCode), Retryable: true}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var apiErr struct {
			Message string `json:"message"`
			Code    int    `json:"code"`
		}
		_ = json.Unmarshal(raw, &apiErr)
		if apiErr.Message != "" {
			return fmt.Errorf("Discord %s %s (%d): %s", method, path, resp.StatusCode, apiErr.Message)
		}
		return fmt.Errorf("Discord %s %s failed (HTTP %d)", method, path, resp.StatusCode)
	}
	if out != nil && len(raw) > 0 {
		return json.Unmarshal(raw, out)
	}
	return nil
}

func (in *instance) currentUser(ctx context.Context) (plugin.BotIdentity, error) {
	var u struct {
		ID         string `json:"id"`
		Username   string `json:"username"`
		GlobalName string `json:"global_name"`
	}
	if err := in.doREST(ctx, http.MethodGet, "/users/@me", nil, &u); err != nil {
		return plugin.BotIdentity{}, err
	}
	name := strings.TrimSpace(u.GlobalName)
	if name == "" {
		name = u.Username
	}
	in.mu.Lock()
	in.botID = u.ID
	in.botName = name
	in.botUsername = u.Username
	in.mu.Unlock()
	return plugin.BotIdentity{ID: u.ID, Name: name, Username: u.Username}, nil
}

func (in *instance) clearSession() {
	in.mu.Lock()
	in.sessionID = ""
	in.resumeGatewayURL = ""
	in.lastSeq = 0
	in.mu.Unlock()
}

func (in *instance) gatewayURL(ctx context.Context) (string, bool, error) {
	in.mu.Lock()
	resume := in.resumeGatewayURL
	hasSession := in.sessionID != "" && in.lastSeq > 0
	in.mu.Unlock()
	if hasSession && resume != "" {
		return appendGatewayQuery(resume), true, nil
	}
	var res struct {
		URL string `json:"url"`
	}
	if err := in.doREST(ctx, http.MethodGet, "/gateway/bot", nil, &res); err != nil {
		return "", false, err
	}
	if strings.TrimSpace(res.URL) == "" {
		return "", false, errors.New("Discord /gateway/bot returned empty URL")
	}
	return appendGatewayQuery(res.URL), false, nil
}

func appendGatewayQuery(base string) string {
	u, err := url.Parse(base)
	if err != nil {
		return base
	}
	q := u.Query()
	if q.Get("v") == "" {
		q.Set("v", "10")
	}
	if q.Get("encoding") == "" {
		q.Set("encoding", "json")
	}
	u.RawQuery = q.Encode()
	return u.String()
}

type gatewayPayload struct {
	Op int             `json:"op"`
	D  json.RawMessage `json:"d,omitempty"`
	S  *int64          `json:"s,omitempty"`
	T  string          `json:"t,omitempty"`
}

func (in *instance) Listen(ctx context.Context, onState func(state string, identity *plugin.BotIdentity), onMessage func(context.Context, plugin.BotInboundMessage) error) error {
	if _, err := in.currentUser(ctx); err != nil {
		return err
	}
	wsURL, usedResumeURL, err := in.gatewayURL(ctx)
	if err != nil {
		return err
	}
	dialCtx, dialCancel := context.WithTimeout(ctx, 20*time.Second)
	conn, _, err := websocket.Dial(dialCtx, wsURL, nil)
	dialCancel()
	if err != nil {
		if usedResumeURL {
			in.clearSession()
		}
		return err
	}
	defer conn.Close(websocket.StatusNormalClosure, "")
	conn.SetReadLimit(4 << 20)

	genCtx, genCancel := context.WithCancel(ctx)
	msgQueue := make(chan plugin.BotInboundMessage, 128)
	var workerWG sync.WaitGroup
	workerWG.Add(1)
	go func() {
		defer workerWG.Done()
		for {
			select {
			case <-genCtx.Done():
				return
			case msg := <-msgQueue:
				_ = onMessage(genCtx, msg)
			}
		}
	}()
	defer func() {
		genCancel()
		workerWG.Wait()
	}()

	var writeMu sync.Mutex
	sendJSON := func(v any) error {
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		wctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		return conn.Write(wctx, websocket.MessageText, raw)
	}

	// Expect Op 10 Hello first.
	_, helloRaw, err := conn.Read(ctx)
	if err != nil {
		return classifyDiscordClose(ctx, err)
	}
	var hello gatewayPayload
	if err := json.Unmarshal(helloRaw, &hello); err != nil || hello.Op != 10 {
		return errors.New("Discord Gateway did not send Op 10 Hello")
	}
	var helloData struct {
		HeartbeatInterval int `json:"heartbeat_interval"`
	}
	if err := json.Unmarshal(hello.D, &helloData); err != nil || helloData.HeartbeatInterval <= 0 {
		helloData.HeartbeatInterval = 41250
	}

	var hbAcked atomic.Bool
	hbAcked.Store(true)
	hbDone := make(chan struct{})
	defer close(hbDone)
	sendHeartbeat := func() error {
		in.mu.Lock()
		seq := in.lastSeq
		in.mu.Unlock()
		var d any
		if seq > 0 {
			d = seq
		}
		return sendJSON(map[string]any{"op": 1, "d": d})
	}
	go func() {
		interval := time.Duration(helloData.HeartbeatInterval) * time.Millisecond
		if interval < 200*time.Millisecond {
			interval = 200 * time.Millisecond
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-hbDone:
				return
			case <-ticker.C:
				if !hbAcked.Swap(false) {
					_ = conn.Close(websocket.StatusGoingAway, "heartbeat ack missed")
					return
				}
				if err := sendHeartbeat(); err != nil {
					_ = conn.Close(websocket.StatusGoingAway, "heartbeat write failed")
					return
				}
			}
		}
	}()

	// Identify or Resume.
	in.mu.Lock()
	sessionID := in.sessionID
	seq := in.lastSeq
	in.mu.Unlock()
	attemptedResume := false
	resumedOK := false
	if sessionID != "" && seq > 0 {
		attemptedResume = true
		err = sendJSON(map[string]any{
			"op": 6,
			"d": map[string]any{
				"token":      in.token,
				"session_id": sessionID,
				"seq":        seq,
			},
		})
	} else {
		err = sendJSON(map[string]any{
			"op": 2,
			"d": map[string]any{
				"token":   in.token,
				"intents": gatewayIntents,
				"properties": map[string]string{
					"os":      runtime.GOOS,
					"browser": "lever",
					"device":  "lever",
				},
			},
		})
	}
	if err != nil {
		if attemptedResume {
			in.clearSession()
		}
		return err
	}

	for {
		_, data, err := conn.Read(genCtx)
		if err != nil {
			status := int(websocket.CloseStatus(err))
			if status == 4007 || status == 4009 || (attemptedResume && !resumedOK) {
				in.clearSession()
			}
			return classifyDiscordClose(ctx, err)
		}
		var gp gatewayPayload
		if err := json.Unmarshal(data, &gp); err != nil {
			continue
		}
		if gp.S != nil {
			in.mu.Lock()
			if *gp.S > in.lastSeq {
				in.lastSeq = *gp.S
			}
			in.mu.Unlock()
		}
		switch gp.Op {
		case 1:
			_ = sendHeartbeat()
		case 11:
			hbAcked.Store(true)
		case 7:
			return errors.New("Discord Gateway requested reconnect")
		case 9:
			var resumable bool
			_ = json.Unmarshal(gp.D, &resumable)
			if !resumable {
				in.clearSession()
			}
			return errors.New("Discord Gateway invalid session")
		case 0:
			switch gp.T {
			case "READY":
				resumedOK = true
				var ready struct {
					SessionID        string `json:"session_id"`
					ResumeGatewayURL string `json:"resume_gateway_url"`
					User             struct {
						ID         string `json:"id"`
						Username   string `json:"username"`
						GlobalName string `json:"global_name"`
					} `json:"user"`
				}
				if json.Unmarshal(gp.D, &ready) == nil {
					name := strings.TrimSpace(ready.User.GlobalName)
					if name == "" {
						name = ready.User.Username
					}
					in.mu.Lock()
					in.sessionID = ready.SessionID
					in.resumeGatewayURL = ready.ResumeGatewayURL
					if ready.User.ID != "" {
						in.botID = ready.User.ID
						in.botName = name
						in.botUsername = ready.User.Username
					}
					ident := plugin.BotIdentity{ID: in.botID, Name: in.botName, Username: in.botUsername}
					in.mu.Unlock()
					if onState != nil {
						onState("online", &ident)
					}
				}
			case "RESUMED":
				resumedOK = true
				in.mu.Lock()
				ident := plugin.BotIdentity{ID: in.botID, Name: in.botName, Username: in.botUsername}
				in.mu.Unlock()
				if onState != nil {
					onState("online", &ident)
				}
			case "MESSAGE_CREATE":
				msg, ok := in.convertMessageCreate(gp.D)
				if ok {
					select {
					case msgQueue <- msg:
					default:
					}
				}
			}
		}
	}
}

func classifyDiscordClose(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return nil
	}
	status := websocket.CloseStatus(err)
	switch int(status) {
	case 4004:
		return channelcore.MarkTerminal("auth_failed", errors.New("Discord Gateway authentication failed (4004)"))
	case 4010, 4011, 4012:
		return channelcore.MarkTerminal("error", fmt.Errorf("Discord Gateway fatal error (%d)", int(status)))
	case 4013:
		return channelcore.MarkTerminal("auth_failed", errors.New("Discord Gateway invalid intents (4013)"))
	case 4014:
		return channelcore.MarkTerminal("auth_failed", errors.New("Discord disallowed intent (4014): enable Message Content Intent in the Discord Developer Portal -> Bot -> Privileged Gateway Intents"))
	default:
		return err
	}
}

func (in *instance) convertMessageCreate(raw json.RawMessage) (plugin.BotInboundMessage, bool) {
	var ev struct {
		ID        string `json:"id"`
		ChannelID string `json:"channel_id"`
		GuildID   string `json:"guild_id"`
		Content   string `json:"content"`
		Timestamp string `json:"timestamp"`
		Author    struct {
			ID         string `json:"id"`
			Username   string `json:"username"`
			GlobalName string `json:"global_name"`
			Bot        bool   `json:"bot"`
		} `json:"author"`
		Mentions []struct {
			ID         string `json:"id"`
			Username   string `json:"username"`
			GlobalName string `json:"global_name"`
		} `json:"mentions"`
		ReferencedMessage *struct {
			ID     string `json:"id"`
			Author struct {
				ID string `json:"id"`
			} `json:"author"`
		} `json:"referenced_message"`
	}
	if err := json.Unmarshal(raw, &ev); err != nil {
		return plugin.BotInboundMessage{}, false
	}
	if ev.Author.Bot || ev.ID == "" || ev.ChannelID == "" {
		return plugin.BotInboundMessage{}, false
	}
	in.mu.Lock()
	botID := in.botID
	botName := in.botName
	in.mu.Unlock()
	if ev.Author.ID == botID {
		return plugin.BotInboundMessage{}, false
	}
	if ev.GuildID != "" && len(in.allowedGuilds) > 0 && !in.allowedGuilds[ev.GuildID] {
		return plugin.BotInboundMessage{}, false
	}
	text := strings.TrimSpace(ev.Content)
	if text == "" {
		return plugin.BotInboundMessage{}, false
	}
	chatType := "group"
	if ev.GuildID == "" {
		chatType = "dm"
	}

	var mentions []plugin.BotMention
	selfMentioned := false
	for _, m := range ev.Mentions {
		isSelf := botID != "" && m.ID == botID
		if isSelf {
			selfMentioned = true
		}
		key := "<@" + m.ID + ">"
		if strings.Contains(text, "<@!"+m.ID+">") {
			key = "<@!" + m.ID + ">"
		}
		name := strings.TrimSpace(m.GlobalName)
		if name == "" {
			name = m.Username
		}
		mentions = append(mentions, plugin.BotMention{
			Key:    key,
			ID:     m.ID,
			Name:   name,
			IsSelf: isSelf,
		})
	}
	if !selfMentioned && ev.ReferencedMessage != nil && botID != "" && ev.ReferencedMessage.Author.ID == botID {
		mentions = append(mentions, plugin.BotMention{
			ID:     botID,
			Name:   botName,
			IsSelf: true,
		})
	}

	userName := strings.TrimSpace(ev.Author.GlobalName)
	if userName == "" {
		userName = ev.Author.Username
	}
	var createdAt int64
	if ts, err := time.Parse(time.RFC3339, ev.Timestamp); err == nil {
		createdAt = ts.Unix()
	}
	var parentID string
	if ev.ReferencedMessage != nil {
		parentID = ev.ReferencedMessage.ID
	}

	return plugin.BotInboundMessage{
		ID:         ev.ID,
		ChatID:     ev.ChannelID,
		ChatName:   mapIfDM(chatType == "dm", userName),
		ChatType:   chatType,
		UserID:     ev.Author.ID,
		UserName:   userName,
		SenderType: "user",
		Text:       text,
		ParentID:   parentID,
		Mentions:   mentions,
		CreatedAt:  createdAt,
	}, true
}

func mapIfDM(isDM bool, name string) string {
	if isDM {
		return name
	}
	return ""
}

func (in *instance) Deliver(ctx context.Context, req plugin.BotDeliverRequest) (plugin.BotDeliverReceipt, error) {
	if strings.TrimSpace(req.ChatID) == "" {
		return plugin.BotDeliverReceipt{}, errors.New("Discord channel ID is required")
	}
	payload := map[string]any{
		"content": req.Text,
	}
	if req.MessageID != "" && (req.ReplyInThread || req.QuoteReply) {
		payload["message_reference"] = map[string]any{
			"message_id":         req.MessageID,
			"fail_if_not_exists": false,
		}
	}
	var sent struct {
		ID string `json:"id"`
	}
	path := fmt.Sprintf("/channels/%s/messages", url.PathEscape(req.ChatID))
	if err := in.doREST(ctx, http.MethodPost, path, payload, &sent); err != nil {
		return plugin.BotDeliverReceipt{}, err
	}
	return plugin.BotDeliverReceipt{MessageID: sent.ID}, nil
}

func (in *instance) EditMessage(ctx context.Context, chatID, messageID, text string) error {
	if chatID == "" || messageID == "" {
		return errors.New("Discord channelId and messageId are required")
	}
	path := fmt.Sprintf("/channels/%s/messages/%s", url.PathEscape(chatID), url.PathEscape(messageID))
	return in.doREST(ctx, http.MethodPatch, path, map[string]any{"content": text}, nil)
}

func (in *instance) AddReaction(ctx context.Context, chatID, messageID, emoji string) error {
	e := normalizeDiscordEmoji(emoji)
	if chatID == "" || messageID == "" || e == "" {
		return nil
	}
	path := fmt.Sprintf("/channels/%s/messages/%s/reactions/%s/@me",
		url.PathEscape(chatID), url.PathEscape(messageID), url.PathEscape(e))
	return in.doREST(ctx, http.MethodPut, path, nil, nil)
}

func (in *instance) RemoveReaction(ctx context.Context, chatID, messageID, emoji string) error {
	e := normalizeDiscordEmoji(emoji)
	if chatID == "" || messageID == "" || e == "" {
		return nil
	}
	path := fmt.Sprintf("/channels/%s/messages/%s/reactions/%s/@me",
		url.PathEscape(chatID), url.PathEscape(messageID), url.PathEscape(e))
	return in.doREST(ctx, http.MethodDelete, path, nil, nil)
}

func normalizeDiscordEmoji(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "none":
		return ""
	case "eyes", "typing", "get":
		return "👀"
	case "done", "check", "white_check_mark":
		return "✅"
	case "ok", "thumbsup", "+1":
		return "👍"
	default:
		return strings.TrimSpace(raw)
	}
}
