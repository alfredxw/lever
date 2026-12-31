package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	larkws "github.com/larksuite/oapi-sdk-go/v3/ws"
	"lever/internal/app"
	"lever/internal/model"
)

type feishuPost struct {
	parent, uuid, text, rawContent, host, msgType, receiveType string
	inThread                                                   bool
}

func TestFeishuChannelPrivateChatDelivery(t *testing.T) {
	const appID = "cli_test"
	const secret = "fixture-app-secret"
	feishu := newFeishuFixture(t, nil)
	f := newFixture(t)
	agent := f.agent("codex")
	nextAgent := f.agent("codex")

	var channel model.ChannelView
	f.request("GET", "/channels/feishu", nil, 200, &channel)
	if !channel.Enabled || channel.Configured {
		t.Fatal(channel)
	}
	f.request("POST", "/channels/feishu/bots", model.FeishuBotCreateInput{
		AppID:     appID,
		AppSecret: secret,
		Settings: &model.FeishuBotSettings{
			DMMode:     "continuous",
			ReplyStyle: "text",
			DMAccess:   "admin",
		},
	}, 200, &channel)
	botID := channel.Bots[0].ID
	socket := feishu.nextSocket()
	feishu.waitChannel(f, func(c model.ChannelView) bool { return c.Connection == "online" })
	f.request("POST", "/channels/feishu/bots/"+botID+"/pair", nil, 200, &channel)
	command := "/pair " + channel.PairCode
	feishu.event(socket, appID, "pair-group", "oc_group", "ou_owner", "group", "user", command)
	f.request("GET", "/channels/feishu", nil, 200, &channel)
	if channel.PairCandidate != "" {
		t.Fatal("group message entered pairing")
	}
	feishu.event(socket, appID, "pair-dm", "oc_owner", "ou_owner", "p2p", "user", command)
	channel = feishu.waitChannel(f, func(c model.ChannelView) bool { return c.PairCandidate == "ou_owner" })
	f.request("POST", "/channels/feishu/bots/"+botID+"/binding", map[string]string{"agentId": agent.ID, "candidate": "ou_other"}, 409, nil)
	f.request("POST", "/channels/feishu/bots/"+botID+"/binding", map[string]string{"agentId": agent.ID, "candidate": channel.PairCandidate, "name": "Owner"}, 200, nil)
	channel = feishu.waitChannel(f, func(c model.ChannelView) bool { return c.ChatID != "" })
	chatID := channel.ChatID
	if chatID == "" || channel.OwnerName != "Owner" || channel.PairCandidate != "" {
		t.Fatal(channel)
	}
	var raw json.RawMessage
	f.request("GET", "/channels/feishu", nil, 200, &raw)
	if bytes.Contains(raw, []byte(secret)) || bytes.Contains(raw, []byte("oc_owner")) {
		t.Fatal("channel view exposed secret or routing data")
	}
	// Canonical main Chat remains usable from Desktop; Feishu DM lands in its own read-only Topic.
	desktopMain := f.send(chatID, "main", "", "desktop input")
	f.wait(desktopMain.ID, "completed")
	f.request("POST", "/channels/feishu/bots/"+botID+"/test", nil, 200, nil)
	if test := feishu.nextPost(); test.parent != "oc_owner" {
		t.Fatal("test message was not sent to the paired chat", test)
	}

	feishu.event(socket, appID, "ignored", "oc_owner", "ou_other", "p2p", "user", "not the owner")
	denied := feishu.nextPost()
	if denied.parent != "ignored" || !strings.Contains(denied.text, "ou_other") || !strings.Contains(denied.text, "permission") {
		t.Fatal("unauthorized DM did not receive a permission-denied reply", denied)
	}
	feishu.event(socket, appID, "bot", "oc_owner", "ou_owner", "p2p", "bot", "bot output")
	feishu.event(socket, appID, "approval", "oc_owner", "ou_owner", "p2p", "user", "[approval]")
	feishu.event(socket, appID, "approval", "oc_owner", "ou_owner", "p2p", "user", "[approval]")
	waiting := feishu.nextPost()
	if waiting.parent != "approval" || !strings.Contains(waiting.text, "Open Lever") {
		t.Fatal("approval did not point back to Lever", waiting)
	}
	var dmSessionID string
	f.request("GET", "/channels/feishu", nil, 200, &channel)
	if len(channel.Bots) > 0 {
		dmSessionID = channel.Bots[0].DMSessionID
	}
	if dmSessionID == "" {
		t.Fatal("expected bot DMSessionID after Feishu DM")
	}
	f.request("POST", "/messages", model.SendInput{ChatID: chatID, SessionID: dmSessionID, CommandID: app.ID(), Operation: "reply", Text: "desktop reply to bot topic"}, 409, nil)
	var overview model.Overview
	f.request("GET", "/overview", nil, 200, &overview)
	if len(overview.Requests) != 1 {
		t.Fatal("unexpected approval count", overview.Requests)
	}
	feishu.event(socket, appID, "followup", "oc_owner", "ou_owner", "p2p", "user", "channel follow-up")
	f.request("GET", "/overview", nil, 200, &overview)
	if len(overview.Runs) != 2 || overview.Runs[1].Status != "queued" {
		t.Fatal("second message did not wait for approval", overview.Runs)
	}
	f.request("POST", "/requests/"+overview.Requests[0].ID+"/answer", model.Answer{Allow: true}, 200, nil)
	if answer := feishu.nextPost(); answer.parent != "approval" || answer.uuid == waiting.uuid {
		t.Fatal("wrong approval turn reply", answer)
	}
	if answer := feishu.nextPost(); answer.parent != "followup" || !strings.Contains(answer.text, "channel follow-up") {
		t.Fatal("wrong follow-up reply", answer)
	}

	feishu.event(socket, appID, "reject-once", "oc_owner", "ou_owner", "p2p", "user", "retry the delivery")
	rejected := feishu.nextPost()
	run := feishu.waitReply(f, chatID, "retry the delivery", "failed")
	f.request("POST", "/runs/"+run.ID+"/channel-reply/retry", nil, 200, nil)
	if retried := feishu.nextPost(); retried != rejected {
		t.Fatal("retry changed recipient, reply, or delivery key", rejected, retried)
	}
	feishu.waitReply(f, chatID, "retry the delivery", "sent")
	feishu.event(socket, appID, "ambiguous", "oc_owner", "ou_owner", "p2p", "user", "unconfirmed delivery")
	feishu.nextPost()
	run = feishu.waitReply(f, chatID, "unconfirmed delivery", "unknown")
	f.request("POST", "/runs/"+run.ID+"/channel-reply/retry", nil, 409, nil)

	f.request("PUT", "/channels/feishu/bots/"+botID+"/enabled", map[string]bool{"enabled": false}, 200, &channel)
	feishu.event(socket, appID, "paused", "oc_owner", "ou_owner", "p2p", "user", "paused input")
	nextSettings := channel.Bots[0].Settings
	nextSettings.AgentID = nextAgent.ID
	f.request("PUT", "/channels/feishu/bots/"+botID+"/settings", nextSettings, 200, &channel)
	if channel.ChatID == chatID || !channel.Paused {
		t.Fatal("changing Agent failed to isolate the Chat", channel)
	}
	f.request("PUT", "/channels/feishu/bots/"+botID+"/enabled", map[string]bool{"enabled": true}, 200, nil)
	feishu.event(socket, appID, "followup", "oc_owner", "ou_owner", "p2p", "user", "channel follow-up")
	feishu.event(socket, appID, "new-chat", "oc_owner", "ou_owner", "p2p", "user", "new Agent chat")
	if post := feishu.nextPost(); post.parent != "new-chat" {
		t.Fatal("redelivery was rerouted to the new Agent", post)
	}
	feishu.waitReply(f, channel.ChatID, "new Agent chat", "sent")
	var oldDM struct {
		Runs []model.Run `json:"runs"`
	}
	f.request("GET", "/sessions/"+dmSessionID+"/runs", nil, 200, &oldDM)
	if len(oldDM.Runs) != 4 {
		t.Fatal("duplicate, paused, or unauthorized input was accepted", oldDM.Runs)
	}

	if err := socket.CloseNow(); err != nil {
		t.Fatal(err)
	}
	socket = feishu.nextSocket()
	feishu.waitChannel(f, func(c model.ChannelView) bool { return c.Connection == "online" })
	currentChat := channel.ChatID
	restartProviderFixture(t, f)
	socket = feishu.nextSocket()
	channel = feishu.waitChannel(f, func(c model.ChannelView) bool { return c.Connection == "online" })
	if channel.ChatID != currentChat || channel.AgentID != nextAgent.ID || channel.LastMessageAt == "" {
		t.Fatal("binding was not restored on restart", channel)
	}
	feishu.event(socket, appID, "new-chat", "oc_owner", "ou_owner", "p2p", "user", "new Agent chat")
	feishu.event(socket, appID, "after-restart", "oc_owner", "ou_owner", "p2p", "user", "same chat after restart")
	if post := feishu.nextPost(); post.parent != "after-restart" {
		t.Fatal("restart repeated an old delivery", post)
	}
	feishu.waitReply(f, currentChat, "same chat after restart", "sent")

	f.request("DELETE", "/channels/feishu/bots/"+botID+"/binding", nil, 200, nil)
	channel = feishu.waitChannel(f, func(c model.ChannelView) bool { return c.ChatID == "" })
	if channel.ChatID != "" || channel.OwnerName != "" {
		t.Fatal("binding still active", channel)
	}
	// After unbinding DM (with Admins still empty), an unauthenticated DM must be rejected
	// rather than silently hijacking admin ownership or executing the Agent.
	feishu.event(socket, appID, "post-unbind-attacker", "oc_attacker", "ou_attacker", "p2p", "user", "hijack attempt")
	postUnbindReply := feishu.nextPost()
	if postUnbindReply.parent != "post-unbind-attacker" || !strings.Contains(postUnbindReply.text, "ou_attacker") || strings.Contains(postUnbindReply.text, "hijack attempt") {
		t.Fatalf("expected post-unbind DM rejection without execution, got %+v", postUnbindReply)
	}
	channel = feishu.waitChannel(f, func(c model.ChannelView) bool {
		return len(c.Bots) == 1 && !c.Bots[0].Paired && len(c.Bots[0].Settings.Admins) == 0 && len(c.Bots[0].PendingRequests) == 1
	})
	if channel.Bots[0].PendingRequests[0].OpenID != "ou_attacker" {
		t.Fatalf("expected pending request for ou_attacker, got %+v", channel.Bots[0].PendingRequests)
	}
	f.request("GET", "/chats/"+chatID, nil, 200, nil)
}

func TestFeishuRegistrationCreatesAgentAtPairing(t *testing.T) {
	const appID, secret = "cli_registered", "fixture-registered-secret"
	const basePath = "/channels/feishu"
	approved := make(chan struct{})
	var starts atomic.Int32
	feishu := newFeishuFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.FormValue("action") {
		case "begin":
			if r.FormValue("archetype") != "PersonalAgent" {
				http.Error(w, "missing app template", http.StatusBadRequest)
				return
			}
			starts.Add(1)
			fmt.Fprint(w, `{"device_code":"device-fixture","verification_uri_complete":"https://accounts.feishu.cn/create?user_code=fixture","interval":1,"expire_in":60}`)
		case "poll":
			if r.Header.Get("X-Fixture-Host") == "accounts.feishu.cn" {
				fmt.Fprint(w, `{"error":"authorization_pending","user_info":{"tenant_brand":"lark"}}`)
				return
			}
			select {
			case <-approved:
				fmt.Fprintf(w, `{"client_id":%q,"client_secret":%q}`, appID, secret)
			case <-r.Context().Done():
			}
		default:
			http.Error(w, "unknown registration action", http.StatusBadRequest)
		}
	})
	f := newFixture(t)
	waitPhase := func(phase string) model.ChannelView {
		return feishu.waitChannel(f, func(c model.ChannelView) bool {
			return c.Registration != nil && c.Registration.Phase == phase
		})
	}
	f.request("POST", basePath+"/bots/registration", nil, 200, nil)
	channel := waitPhase("waiting")
	link, err := url.Parse(channel.Registration.URL)
	if err != nil {
		t.Fatal(err)
	}
	options := link.Query()
	if options.Has("createOnly") || options.Has("clientID") {
		t.Fatal("setup link must allow creating a bot or choosing an existing one")
	}
	if options.Get("addons") == "" {
		t.Fatal("setup link omitted the bot's permissions and events")
	}
	f.request("POST", basePath+"/bots/registration", nil, 200, nil)
	if starts.Load() != 1 {
		t.Fatal("a second registration started")
	}
	f.request("DELETE", basePath+"/bots/registration", nil, 200, nil)
	channel = waitPhase("cancelled")
	if channel.Configured || channel.Registration.URL != "" {
		t.Fatal("cancelled registration still active", channel)
	}
	f.request("POST", basePath+"/bots/registration", nil, 200, nil)
	waitPhase("waiting")
	close(approved)
	socket := feishu.nextSocket()
	channel = feishu.waitChannel(f, func(c model.ChannelView) bool { return c.Connection == "online" })
	if !channel.Configured || channel.AppID != appID || channel.Brand != "lark" || channel.BotName != "Fixture Bot" || channel.Registration != nil {
		t.Fatal("registered bot not ready for pairing", channel)
	}
	botID := channel.Bots[0].ID
	f.request("POST", basePath+"/bots/"+botID+"/pair", nil, 200, &channel)
	if channel.PairCode == "" {
		t.Fatal("expected pair code for registered bot", channel)
	}
	var raw json.RawMessage
	f.request("GET", basePath, nil, 200, &raw)
	if bytes.Contains(raw, []byte(secret)) {
		t.Fatal("channel view exposed registration secret")
	}

	feishu.event(socket, appID, "pair-new", "oc_owner", "ou_owner", "p2p", "user", "/pair "+channel.PairCode)
	channel = feishu.waitChannel(f, func(c model.ChannelView) bool { return c.PairCandidate == "ou_owner" })
	input := model.ChannelPairInput{Candidate: channel.PairCandidate, NewAgent: &model.ChannelAgentDraft{Provider: "codex", Directory: f.root}}
	if _, err := f.a.Store.DB.Exec(`CREATE TRIGGER reject_channel_chat BEFORE INSERT ON chats BEGIN SELECT RAISE(ABORT, 'fixture write failure'); END`); err != nil {
		t.Fatal(err)
	}
	f.request("POST", basePath+"/bots/"+botID+"/binding", input, 500, nil)
	var overview model.Overview
	f.request("GET", "/overview", nil, 200, &overview)
	if len(overview.Agents) != 0 || len(overview.Chats) != 0 {
		t.Fatal("pairing left an Agent or Chat after rollback")
	}
	if _, err := f.a.Store.DB.Exec("DROP TRIGGER reject_channel_chat"); err != nil {
		t.Fatal(err)
	}
	f.request("POST", basePath+"/bots/"+botID+"/binding", input, 200, &channel)
	f.request("POST", basePath+"/bots/"+botID+"/binding", input, 409, nil)
	f.request("GET", "/overview", nil, 200, &overview)
	if len(overview.Agents) != 1 || len(overview.Chats) != 1 || channel.ChatID != overview.Chats[0].ID {
		t.Fatal("pairing did not create one Agent and Chat", channel)
	}
	agent := overview.Agents[0]
	dir, err := filepath.EvalSymlinks(f.root)
	if err != nil || agent.ID != channel.AgentID || agent.Name != "Fixture Bot" || agent.Profile.Provider != "codex" || len(agent.Profile.Roots) != 1 || agent.Profile.Roots[0].Path != dir {
		t.Fatal("unexpected paired Agent", agent, err)
	}
	feishu.event(socket, appID, "registered-dm", "oc_owner", "ou_owner", "p2p", "user", "hello new agent")
	if reply := feishu.nextPost(); reply.parent != "registered-dm" || reply.host != "open.larksuite.com" || !strings.Contains(reply.text, "hello new agent") {
		t.Fatal("wrong registered bot reply", reply)
	}
}

type feishuReactionCall struct {
	method, messageID, emoji, reactionID string
}

type feishuCardKitCall struct {
	method, path, rawBody string
}

type feishuPatchCall struct {
	messageID, rawContent string
}

type feishuFixture struct {
	t                 *testing.T
	sockets           chan *websocket.Conn
	posts             chan feishuPost
	reactions         chan feishuReactionCall
	cardKitCalls      chan feishuCardKitCall
	patches           chan feishuPatchCall
	denyContactScope  atomic.Bool
	denyCardKitScope  atomic.Bool
	expireCardKitOnce atomic.Bool
	cardKitSeq        atomic.Int32
	historyDelay      atomic.Int64
	mu                sync.Mutex
	botAppName        string
	getMessageHook    func(r *http.Request, w http.ResponseWriter) bool
	replyReceiptHook  func(parent string, inThread bool) (messageID, rootID, threadID string)
}

// Route the Feishu and Lark origins to a local test platform. The SDK
// still performs its HTTP bootstrap, WebSocket handshake and protobuf ACKs.
type feishuTestTransport struct {
	server *httptest.Server
	base   http.RoundTripper
}

func (tr feishuTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	switch r.URL.Host {
	case "open.feishu.cn", "open.larksuite.com", "accounts.feishu.cn", "accounts.larksuite.com":
	default:
		return tr.base.RoundTrip(r)
	}
	r = r.Clone(r.Context())
	r.Header.Set("X-Fixture-Host", r.URL.Host)
	r.URL.Scheme = "http"
	r.URL.Host = strings.TrimPrefix(tr.server.URL, "http://")
	r.Host = r.URL.Host
	return tr.server.Client().Transport.RoundTrip(r)
}

func newFeishuFixture(t *testing.T, register http.HandlerFunc) *feishuFixture {
	t.Helper()
	f := &feishuFixture{
		t:            t,
		sockets:      make(chan *websocket.Conn, 4),
		posts:        make(chan feishuPost, 64),
		reactions:    make(chan feishuReactionCall, 64),
		cardKitCalls: make(chan feishuCardKitCall, 128),
		patches:      make(chan feishuPatchCall, 128),
	}
	var rejected sync.Map
	var transient503 atomic.Int32
	var transientExhaust atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		write := func(body string) { _, _ = fmt.Fprint(w, body) }
		switch r.URL.Path {
		case "/oauth/v1/app/registration":
			if register == nil {
				http.NotFound(w, r)
				return
			}
			register(w, r)
		case "/open-apis/auth/v3/tenant_access_token/internal":
			write(`{"code":0,"tenant_access_token":"tenant-fixture","expire":7200}`)
		case "/open-apis/bot/v3/info":
			f.mu.Lock()
			appName := f.botAppName
			f.mu.Unlock()
			if appName == "" {
				appName = "Fixture Bot"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"bot": map[string]any{
					"app_name": appName,
					"open_id":  "ou_bot",
				},
			})
		case "/callback/ws/endpoint":
			write(fmt.Sprintf(`{"code":0,"data":{"URL":"ws://%s/events?device_id=test&service_id=17","ClientConfig":{"PingInterval":30,"ReconnectCount":3,"ReconnectNonce":0,"ReconnectInterval":1}}}`, r.Host))
		case "/events":
			conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
			if err == nil {
				conn.SetReadLimit(4 << 20)
				f.sockets <- conn
			}
		case "/open-apis/im/v1/chats":
			write(`{"code":0,"data":{"items":[{"chat_id":"oc_dev_group","name":"Lever 研发群"},{"chat_id":"oc_oncall","name":"Oncall 值班群"}]}}`)
		case "/open-apis/contact/v3/scopes":
			if f.denyContactScope.Load() {
				w.WriteHeader(http.StatusForbidden)
				write(`{"code":99991672,"msg":"Access denied. One of the following scopes is required: [contact:contact.base:readonly]"}`)
				return
			}
			write(`{"code":0,"data":{"department_ids":["od_eng"],"user_ids":["ou_direct"]}}`)
		case "/open-apis/contact/v3/users/batch":
			if f.denyContactScope.Load() {
				w.WriteHeader(http.StatusForbidden)
				write(`{"code":99991672,"msg":"scope missing"}`)
				return
			}
			write(`{"code":0,"data":{"items":[{"open_id":"ou_direct","name":"王直属","en_name":"Direct Wang","email":"direct@example.com","avatar":{"avatar_72":"https://cdn.example.com/direct.png"}}]}}`)
		case "/open-apis/contact/v3/users/find_by_department":
			if f.denyContactScope.Load() {
				w.WriteHeader(http.StatusForbidden)
				write(`{"code":99991672,"msg":"scope missing"}`)
				return
			}
			write(`{"code":0,"data":{"items":[{"open_id":"ou_alice","name":"张爱丽","en_name":"Alice Zhang","enterprise_email":"alice@example.com","avatar":{"avatar_72":"https://cdn.example.com/alice.png"}}],"has_more":false}}`)
		case "/open-apis/contact/v3/users/batch_get_id":
			if f.denyContactScope.Load() {
				w.WriteHeader(http.StatusForbidden)
				write(`{"code":99991672,"msg":"scope missing"}`)
				return
			}
			var qbody struct {
				Emails  []string `json:"emails"`
				Mobiles []string `json:"mobiles"`
			}
			_ = json.NewDecoder(r.Body).Decode(&qbody)
			list := make([]map[string]string, 0)
			for _, e := range qbody.Emails {
				if strings.EqualFold(e, "bob@example.com") {
					list = append(list, map[string]string{"email": e, "user_id": "ou_bob"})
				}
			}
			for _, m := range qbody.Mobiles {
				if m == "13800138000" {
					list = append(list, map[string]string{"mobile": m, "user_id": "ou_mobile"})
				}
			}
			rawList, _ := json.Marshal(map[string]any{"code": 0, "data": map[string]any{"user_list": list}})
			write(string(rawList))
		default:
			if strings.HasPrefix(r.URL.Path, "/open-apis/contact/v3/departments/") && strings.HasSuffix(r.URL.Path, "/children") {
				write(`{"code":0,"data":{"items":[],"has_more":false}}`)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/open-apis/contact/v3/users/") {
				if f.denyContactScope.Load() {
					w.WriteHeader(http.StatusForbidden)
					write(`{"code":99991672,"msg":"scope missing"}`)
					return
				}
				uid := strings.TrimPrefix(r.URL.Path, "/open-apis/contact/v3/users/")
				switch uid {
				case "ou_foreign":
					w.WriteHeader(http.StatusBadRequest)
					write(`{"code":99992361,"msg":"open_id cross app"}`)
				case "ou_bob", "on_bob":
					write(`{"code":0,"data":{"user":{"open_id":"ou_bob","name":"李鲍勃","en_name":"Bob Li","email":"bob@example.com","avatar":{"avatar_72":"https://cdn.example.com/bob.png"}}}}`)
				case "ou_mobile":
					write(`{"code":0,"data":{"user":{"open_id":"ou_mobile","name":"陈手机","en_name":"Mobile Chen"}}}`)
				case "ou_first":
					write(`{"code":0,"data":{"user":{"open_id":"ou_first","name":"首条管理员","en_name":"First Admin","avatar":{"avatar_72":"https://cdn.example.com/first.png"}}}}`)
				case "ou_requester":
					write(`{"code":0,"data":{"user":{"open_id":"ou_requester","name":"赵访客","en_name":"Guest Zhao","avatar":{"avatar_72":"https://cdn.example.com/guest.png"}}}}`)
				default:
					write(`{"code":41012,"msg":"no such user"}`)
				}
				return
			}
			if strings.HasPrefix(r.URL.Path, "/open-apis/im/v1/chats/") && strings.HasSuffix(r.URL.Path, "/members") {
				write(`{"code":0,"data":{"items":[{"member_id":"ou_chat_member","name":"群成员小周"},{"member_id":"ou_alice","name":"张爱丽"}],"has_more":false}}`)
				return
			}
			if strings.Contains(r.URL.Path, "/reactions") {
				rest := strings.TrimPrefix(r.URL.Path, "/open-apis/im/v1/messages/")
				parts := strings.Split(rest, "/")
				msgID := ""
				if len(parts) > 0 {
					msgID = parts[0]
				}
				call := feishuReactionCall{method: r.Method, messageID: msgID}
				if r.Method == http.MethodPost {
					var rbody struct {
						ReactionType struct {
							EmojiType string `json:"emoji_type"`
						} `json:"reaction_type"`
					}
					_ = json.NewDecoder(r.Body).Decode(&rbody)
					call.emoji = rbody.ReactionType.EmojiType
				} else if r.Method == http.MethodDelete && len(parts) >= 3 {
					call.reactionID = parts[2]
				}
				select {
				case f.reactions <- call:
				default:
				}
				write(`{"code":0,"data":{"reaction_id":"react_1"}}`)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/open-apis/cardkit/v1/cards") {
				var rawBuf bytes.Buffer
				_, _ = rawBuf.ReadFrom(r.Body)
				rawStr := rawBuf.String()
				if r.Method == http.MethodPost && r.URL.Path == "/open-apis/cardkit/v1/cards" {
					if f.denyCardKitScope.Load() {
						w.WriteHeader(http.StatusForbidden)
						write(`{"code":99991672,"msg":"Access denied. Required scopes: [cardkit:card:write]"}`)
						return
					}
					select {
					case f.cardKitCalls <- feishuCardKitCall{method: r.Method, path: r.URL.Path, rawBody: rawStr}:
					default:
					}
					id := fmt.Sprintf("card_%d", f.cardKitSeq.Add(1))
					write(fmt.Sprintf(`{"code":0,"data":{"card_id":%q}}`, id))
					return
				}
				select {
				case f.cardKitCalls <- feishuCardKitCall{method: r.Method, path: r.URL.Path, rawBody: rawStr}:
				default:
				}
				if r.Method == http.MethodPut && f.expireCardKitOnce.CompareAndSwap(true, false) {
					write(`{"code":300309,"msg":"streaming mode closed"}`)
					return
				}
				write(`{"code":0,"data":{}}`)
				return
			}
			if !strings.HasPrefix(r.URL.Path, "/open-apis/im/v1/messages") {
				http.NotFound(w, r)
				return
			}
			if r.Method == http.MethodPatch {
				var pbody map[string]any
				_ = json.NewDecoder(r.Body).Decode(&pbody)
				contentStr, _ := pbody["content"].(string)
				msgID := strings.TrimPrefix(r.URL.Path, "/open-apis/im/v1/messages/")
				select {
				case f.patches <- feishuPatchCall{messageID: msgID, rawContent: contentStr}:
				default:
				}
				write(`{"code":0,"data":{}}`)
				return
			}
			if r.Method == http.MethodGet {
				if delay := time.Duration(f.historyDelay.Load()); delay > 0 {
					time.Sleep(delay)
				}
				f.mu.Lock()
				hook := f.getMessageHook
				f.mu.Unlock()
				if hook != nil && hook(r, w) {
					return
				}
				write(`{"code":0,"data":{"items":[]}}`)
				return
			}
			var body map[string]any
			if json.NewDecoder(r.Body).Decode(&body) != nil || r.Header.Get("Authorization") != "Bearer tenant-fixture" {
				http.Error(w, "invalid Feishu request", http.StatusBadRequest)
				return
			}
			str := func(k string) string { s, _ := body[k].(string); return s }
			inThread, _ := body["reply_in_thread"].(bool)
			msgType := str("msg_type")
			rawContent := str("content")
			text := ""
			if msgType == "interactive" {
				var card struct {
					Body struct {
						Elements []struct {
							Content string `json:"content"`
						} `json:"elements"`
					} `json:"body"`
				}
				_ = json.Unmarshal([]byte(rawContent), &card)
				if len(card.Body.Elements) > 0 {
					text = card.Body.Elements[0].Content
				}
			} else {
				var content map[string]string
				_ = json.Unmarshal([]byte(rawContent), &content)
				text = content["text"]
			}
			parent := str("receive_id")
			if parent == "" {
				parent = strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/open-apis/im/v1/messages/"), "/reply")
			}
			f.posts <- feishuPost{
				parent:      parent,
				uuid:        str("uuid"),
				text:        text,
				rawContent:  rawContent,
				host:        r.Header.Get("X-Fixture-Host"),
				msgType:     msgType,
				receiveType: r.URL.Query().Get("receive_id_type"),
				inThread:    inThread,
			}
			switch parent {
			case "reject-once":
				if _, retry := rejected.LoadOrStore(parent, true); !retry {
					write(`{"code":230027,"msg":"permission denied"}`)
					return
				}
			case "transient-503":
				if transient503.Add(1) <= 2 {
					w.WriteHeader(http.StatusServiceUnavailable)
					write(`{"code":99999,"msg":"service unavailable"}`)
					return
				}
			case "transient-exhaust":
				if transientExhaust.Add(1) <= 4 {
					w.WriteHeader(http.StatusServiceUnavailable)
					write(`{"code":99999,"msg":"service unavailable"}`)
					return
				}
			case "ambiguous":
				w.WriteHeader(http.StatusBadRequest)
				write(`{"code":230049,"msg":"The message is being sent."}`)
				return
			case "no-thread-fallback":
				if inThread {
					w.WriteHeader(http.StatusBadRequest)
					write(`{"code":230071,"msg":"The group to which the message belongs does not support reply in thread."}`)
					return
				}
			}
			f.mu.Lock()
			receiptHook := f.replyReceiptHook
			f.mu.Unlock()
			respID, respRoot, respThread := "om_sent", "", ""
			if receiptHook != nil {
				if id, root, thread := receiptHook(parent, inThread); id != "" {
					respID, respRoot, respThread = id, root, thread
				}
			}
			rawResp, _ := json.Marshal(map[string]any{
				"code": 0,
				"data": map[string]string{
					"message_id": respID,
					"root_id":    respRoot,
					"thread_id":  respThread,
				},
			})
			write(string(rawResp))
		}
	}))
	previous := http.DefaultTransport
	http.DefaultTransport = feishuTestTransport{server: server, base: previous}
	t.Cleanup(func() {
		http.DefaultTransport = previous
		server.Close()
	})
	return f
}

func (f *feishuFixture) nextSocket() *websocket.Conn {
	f.t.Helper()
	select {
	case conn := <-f.sockets:
		f.t.Cleanup(func() { _ = conn.CloseNow() })
		return conn
	case <-time.After(5 * time.Second):
		f.t.Fatal("Feishu WebSocket not connected")
		return nil
	}
}

func (f *feishuFixture) event(conn *websocket.Conn, appID, id, chat, user, kind, sender, text string) {
	f.t.Helper()
	content, _ := json.Marshal(map[string]string{"text": text})
	payload, _ := json.Marshal(map[string]any{
		"schema": "2.0",
		"header": map[string]string{"event_id": id, "event_type": "im.message.receive_v1", "app_id": appID, "tenant_key": "tenant"},
		"event": map[string]any{
			"message": map[string]string{"message_id": id, "chat_id": chat, "chat_type": kind, "message_type": "text", "content": string(content)},
			"sender":  map[string]any{"sender_type": sender, "sender_id": map[string]string{"open_id": user}},
		},
	})
	frame := larkws.Frame{Method: 1, Service: 17, Payload: payload, Headers: []larkws.Header{
		{Key: "type", Value: "event"}, {Key: "message_id", Value: id}, {Key: "sum", Value: "1"}, {Key: "seq", Value: "0"},
	}}
	raw, _ := frame.Marshal()
	ctx, cancel := context.WithTimeout(f.t.Context(), 3*time.Second)
	defer cancel()
	if err := conn.Write(ctx, websocket.MessageBinary, raw); err != nil {
		f.t.Fatal(err)
	}
	for {
		_, raw, err := conn.Read(ctx)
		if err != nil {
			f.t.Fatal(err)
		}
		var ack larkws.Frame
		if err := ack.Unmarshal(raw); err != nil {
			f.t.Fatal(err)
		}
		if ack.Method == 0 {
			continue
		}
		var response struct{ Code int }
		if json.Unmarshal(ack.Payload, &response) != nil || response.Code != http.StatusOK {
			f.t.Fatalf("Feishu ACK: %s", ack.Payload)
		}
		return
	}
}

func (f *feishuFixture) nextPost() feishuPost {
	f.t.Helper()
	select {
	case post := <-f.posts:
		return post
	case <-time.After(8 * time.Second):
		f.t.Fatal("no outbound Feishu message")
		return feishuPost{}
	}
}

func (f *feishuFixture) waitChannel(lever *fixture, ready func(model.ChannelView) bool) model.ChannelView {
	f.t.Helper()
	var c model.ChannelView
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		c = model.ChannelView{}
		lever.request("GET", "/channels/feishu", nil, 200, &c)
		if ready(c) {
			return c
		}
	}
	f.t.Fatal("channel did not reach expected state", c)
	return c
}

func (f *feishuFixture) waitReply(lever *fixture, chat, input, state string) model.Run {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	var view model.ChatView
	for ctx.Err() == nil {
		lever.request("GET", "/chats/"+chat, nil, 200, &view)
		for _, run := range view.Runs {
			if run.Input == input && run.Channel != nil && run.Channel.Status == state {
				return run
			}
		}
		for _, sess := range view.Sessions {
			if sess.Kind != "topic" {
				continue
			}
			var rpage struct {
				Runs []model.Run `json:"runs"`
			}
			lever.request("GET", "/sessions/"+sess.ID+"/runs", nil, 200, &rpage)
			for _, run := range rpage.Runs {
				if run.Input == input && run.Channel != nil && run.Channel.Status == state {
					return run
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	f.t.Fatalf("channel reply for %q did not reach %s", input, state)
	return model.Run{}
}

func (f *feishuFixture) rawEvent(conn *websocket.Conn, appID, id, chat, user, chatType, senderType, msgType, rawContent, rootID, parentID, threadID, createTime string, mentions []map[string]any) {
	f.t.Helper()
	msg := map[string]any{
		"message_id":   id,
		"chat_id":      chat,
		"chat_type":    chatType,
		"message_type": msgType,
		"content":      rawContent,
	}
	if rootID != "" {
		msg["root_id"] = rootID
	}
	if parentID != "" {
		msg["parent_id"] = parentID
	}
	if threadID != "" {
		msg["thread_id"] = threadID
	}
	if createTime != "" {
		msg["create_time"] = createTime
	}
	if len(mentions) > 0 {
		msg["mentions"] = mentions
	}
	payload, _ := json.Marshal(map[string]any{
		"schema": "2.0",
		"header": map[string]string{"event_id": id, "event_type": "im.message.receive_v1", "app_id": appID, "tenant_key": "tenant"},
		"event": map[string]any{
			"message": msg,
			"sender":  map[string]any{"sender_type": senderType, "sender_id": map[string]string{"open_id": user}},
		},
	})
	frame := larkws.Frame{Method: 1, Service: 17, Payload: payload, Headers: []larkws.Header{
		{Key: "type", Value: "event"}, {Key: "message_id", Value: id}, {Key: "sum", Value: "1"}, {Key: "seq", Value: "0"},
	}}
	raw, _ := frame.Marshal()
	ctx, cancel := context.WithTimeout(f.t.Context(), 3*time.Second)
	defer cancel()
	if err := conn.Write(ctx, websocket.MessageBinary, raw); err != nil {
		f.t.Fatal(err)
	}
	for {
		_, raw, err := conn.Read(ctx)
		if err != nil {
			f.t.Fatal(err)
		}
		var ack larkws.Frame
		if err := ack.Unmarshal(raw); err != nil {
			f.t.Fatal(err)
		}
		if ack.Method == 0 {
			continue
		}
		return
	}
}

func (f *feishuFixture) groupEvent(conn *websocket.Conn, appID, id, chat, user, rootID, text string, mentions []map[string]any) {
	f.t.Helper()
	content, _ := json.Marshal(map[string]string{"text": text})
	f.rawEvent(conn, appID, id, chat, user, "group", "user", "text", string(content), rootID, "", "", "", mentions)
}

func TestFeishuMultiBotConfigAndGroupOverrides(t *testing.T) {
	feishu := newFeishuFixture(t, nil)
	f := newFixture(t)
	agentDev := f.agent("codex")
	agentOps := f.agent("codex")

	// 1. Bind two independent bots to two different Agents using presets.
	var view model.ChannelView
	f.request("POST", "/channels/feishu/bots", model.FeishuBotCreateInput{
		AppID:       "cli_dev_bot",
		AppSecret:   "secret-dev-bot",
		Brand:       "feishu",
		DisplayName: "代码评审助手",
		AgentID:     agentDev.ID,
		Preset:      "dev",
	}, 200, &view)
	sockDev := feishu.nextSocket()

	f.request("POST", "/channels/feishu/bots", model.FeishuBotCreateInput{
		AppID:       "cli_ops_bot",
		AppSecret:   "secret-ops-bot",
		Brand:       "lark",
		DisplayName: "Oncall 助手",
		AgentID:     agentOps.ID,
		Preset:      "oncall",
	}, 200, &view)
	sockOps := feishu.nextSocket()

	// Duplicate AppID+Brand must be rejected.
	f.request("POST", "/channels/feishu/bots", model.FeishuBotCreateInput{
		AppID:     "cli_dev_bot",
		AppSecret: "secret-dev-bot",
		Brand:     "feishu",
	}, 409, nil)

	view = feishu.waitChannel(f, func(c model.ChannelView) bool {
		return len(c.Bots) == 2 && c.Bots[0].Connection == "online" && c.Bots[1].Connection == "online"
	})
	botDev, botOps := view.Bots[0], view.Bots[1]
	if botDev.Settings.AgentID != agentDev.ID || botOps.Settings.AgentID != agentOps.ID {
		t.Fatalf("unexpected agent bindings: %+v %+v", botDev.Settings, botOps.Settings)
	}

	// Ensure secrets are never exposed in GET /channels/feishu.
	var rawView json.RawMessage
	f.request("GET", "/channels/feishu", nil, 200, &rawView)
	if bytes.Contains(rawView, []byte("secret-dev-bot")) || bytes.Contains(rawView, []byte("secret-ops-bot")) {
		t.Fatal("channel view exposed bot secrets")
	}

	// 2. Fetch joined chats list for group rule picker.
	var chats []model.FeishuKnownChat
	f.request("GET", "/channels/feishu/bots/"+botDev.ID+"/chats", nil, 200, &chats)
	if len(chats) != 2 || chats[0].ChatID != "oc_dev_group" {
		t.Fatalf("unexpected joined chats: %+v", chats)
	}

	// 3. Configure per-group override (identity prompt + model override + dm_first + text + hideLocalAddresses).
	devSettings := botDev.Settings
	devSettings.DefaultPrompt = "默认飞书助手提示"
	devSettings.Admins = []string{"ou_admin"}
	devSettings.Advanced.BlockedUsers = []string{"ou_blocked"}
	devSettings.Advanced.HideLocalAddresses = true
	devSettings.ChatOverrides = []model.FeishuChatOverride{
		{
			ID:               "rule-dev",
			ChatID:           "oc_dev_group",
			ChatName:         "Lever 研发群",
			Enabled:          true,
			PromptMode:       "append",
			Prompt:           "专注 PR 审查",
			Selection:        &model.Selection{Provider: "codex", Model: "override-model"},
			GroupMention:     "at_only",
			GroupReplyTarget: "topic",
			ReplyStyle:       "card",
		},
		{
			ID:               "rule-dmfirst",
			ChatID:           "oc_quiet_group",
			ChatName:         "静默群",
			Enabled:          true,
			PromptMode:       "replace",
			Prompt:           "只私聊回复",
			GroupMention:     "yield",
			GroupReplyTarget: "dm_first",
			ReplyStyle:       "text",
		},
	}
	f.request("PUT", "/channels/feishu/bots/"+botDev.ID+"/settings", devSettings, 200, &view)

	// Blocked user is ignored in DM even when dmAccess == "all".
	feishu.event(sockDev, "cli_dev_bot", "blocked-dm", "oc_dm_blocked", "ou_blocked", "p2p", "user", "should ignore")

	// Unlisted group @mention gets an explicit permission-denied reply (while unmentioned chatter stays silent).
	feishu.groupEvent(sockDev, "cli_dev_bot", "unlisted-chatter", "oc_unknown", "ou_alice", "", "just chatting", nil)
	feishu.groupEvent(sockDev, "cli_dev_bot", "unlisted-grp", "oc_unknown", "ou_alice", "", "@_user_1 hello", []map[string]any{
		{"key": "@_user_1", "name": "Fixture Bot", "id": map[string]string{"open_id": "ou_bot"}},
	})
	groupDenied := feishu.nextPost()
	if groupDenied.parent != "unlisted-grp" || !strings.Contains(groupDenied.text, "oc_unknown") {
		t.Fatalf("expected group allowlist denied notice, got %+v", groupDenied)
	}

	// Mentioning dev bot in oc_dev_group triggers card reply in thread with model override and prompt.
	fixtureHome := path.Join("/Users", "fixture-user")
	feishu.groupEvent(sockDev, "cli_dev_bot", "grp-at-1", "oc_dev_group", "ou_alice", "", "@_user_1 review "+fixtureHome+"/app http://127.0.0.1:8080", []map[string]any{
		{"key": "@_user_1", "name": "Fixture Bot", "id": map[string]string{"open_id": "ou_bot"}},
	})
	post := feishu.nextPost()
	if post.parent != "grp-at-1" || !post.inThread || post.msgType != "interactive" {
		t.Fatalf("expected interactive thread reply, got %+v", post)
	}
	if strings.Contains(post.text, fixtureHome) || strings.Contains(post.text, "127.0.0.1") {
		t.Fatalf("expected local paths and addresses redacted, got %q", post.text)
	}
	if !strings.Contains(post.text, "<at id=ou_alice></at>") {
		t.Fatalf("expected requester mention in group card reply, got %q", post.text)
	}

	var preview struct {
		Config struct {
			Summary struct {
				Content string
			}
		}
	}
	if err := json.Unmarshal([]byte(post.rawContent), &preview); err != nil {
		t.Fatal(err)
	}
	if summary := preview.Config.Summary.Content; !strings.HasPrefix(summary, "@") || strings.Contains(summary, "ou_alice") || strings.Contains(summary, "<at") {
		t.Fatalf("expected plain-text requester mention in thread preview, got %q", summary)
	}

	// Verify run persisted model override + composed identity prompt.
	var storedModel, storedPrompt string
	if err := f.a.Store.DB.QueryRow(`SELECT json_extract(r.data,'$.selection.model'), COALESCE(json_extract(r.data,'$.channelPrompt'),'')
FROM runs r JOIN channel_deliveries d ON d.run_id=r.id WHERE d.message_id='grp-at-1' AND d.part='answer'`).Scan(&storedModel, &storedPrompt); err != nil {
		t.Fatal(err)
	}
	if storedModel != "override-model" || !strings.Contains(storedPrompt, "默认飞书助手提示") || !strings.Contains(storedPrompt, "专注 PR 审查") {
		t.Fatalf("unexpected model/prompt: model=%q prompt=%q", storedModel, storedPrompt)
	}

	// Yield mode in oc_quiet_group: message @mentioning someone else is ignored; unmentioned message replies via dm_first!
	feishu.groupEvent(sockDev, "cli_dev_bot", "grp-yield-skip", "oc_quiet_group", "ou_alice", "", "@_user_1 ask bob", []map[string]any{
		{"key": "@_user_1", "name": "Bob", "id": map[string]string{"open_id": "ou_bob"}},
	})
	feishu.groupEvent(sockDev, "cli_dev_bot", "grp-yield-hit", "oc_quiet_group", "ou_alice", "", "quiet check", nil)
	dmPost := feishu.nextPost()
	if dmPost.receiveType != "open_id" || dmPost.parent != "ou_alice" || dmPost.msgType != "text" {
		t.Fatalf("expected dm_first text reply to ou_alice, got %+v", dmPost)
	}

	// Second bot routes independently to agentOps over Lark domain!
	opsSettings := botOps.Settings
	opsSettings.DMAccess = "whitelist"
	opsSettings.DMWhitelist = []string{"ou_sre"}
	f.request("PUT", "/channels/feishu/bots/"+botOps.ID+"/settings", opsSettings, 200, &view)
	feishu.event(sockOps, "cli_ops_bot", "ops-denied", "oc_ops_dm", "ou_stranger", "p2p", "user", "denied dm")
	opsDenied := feishu.nextPost()
	if opsDenied.parent != "ops-denied" || !strings.Contains(opsDenied.text, "ou_stranger") {
		t.Fatalf("expected DM permission-denied reply for ou_stranger, got %+v", opsDenied)
	}
	feishu.event(sockOps, "cli_ops_bot", "ops-ok", "oc_ops_dm", "ou_sre", "p2p", "user", "check alert")
	opsPost := feishu.nextPost()
	if opsPost.parent != "ops-ok" || opsPost.host != "open.larksuite.com" || !strings.Contains(opsPost.text, "check alert") {
		t.Fatalf("unexpected second bot reply: %+v", opsPost)
	}

	// 4. Pause / enable, check-scopes, update credentials, persist across restart, and delete bot.
	f.request("PUT", "/channels/feishu/bots/"+botOps.ID+"/enabled", map[string]bool{"enabled": false}, 200, &view)
	if view.Bots[1].Enabled {
		t.Fatal("expected botOps to be paused")
	}
	f.request("POST", "/channels/feishu/bots/"+botDev.ID+"/check-scopes", nil, 200, &view)
	f.request("PUT", "/channels/feishu/bots/"+botDev.ID+"/credentials", model.FeishuBotCredentialsInput{
		DisplayName: "研发审查 Bot",
		AppID:       "cli_dev_bot",
		Brand:       "feishu",
	}, 200, &view)
	if view.Bots[0].Settings.DisplayName != "研发审查 Bot" {
		t.Fatalf("displayName not updated: %+v", view.Bots[0].Settings)
	}

	// Persistence across backend restart!
	restartProviderFixture(t, f)
	_ = feishu.nextSocket()
	_ = feishu.nextSocket()
	view = feishu.waitChannel(f, func(c model.ChannelView) bool {
		return len(c.Bots) == 2 && c.Bots[0].Connection == "online" && c.Bots[1].Connection == "online"
	})
	if view.Bots[0].Settings.DisplayName != "研发审查 Bot" || len(view.Bots[0].Settings.ChatOverrides) != 2 || view.Bots[1].Enabled {
		t.Fatalf("multi-bot config did not survive restart: %+v", view.Bots)
	}

	// Delete second bot cleanly.
	f.request("DELETE", "/channels/feishu/bots/"+botOps.ID, nil, 200, &view)
	if len(view.Bots) != 1 || view.Bots[0].ID != botDev.ID {
		t.Fatalf("expected 1 remaining bot after delete, got %+v", view.Bots)
	}
}

func TestFeishuMultiBotRegistrationWithDirectSettings(t *testing.T) {
	const appID, secret = "cli_qr_direct", "secret-qr-direct"
	approved := make(chan struct{})
	var starts atomic.Int32
	feishu := newFeishuFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.FormValue("action") {
		case "begin":
			starts.Add(1)
			fmt.Fprint(w, `{"device_code":"device-multi","verification_uri_complete":"https://accounts.feishu.cn/create?user_code=multi","interval":1,"expire_in":60}`)
		case "poll":
			select {
			case <-approved:
				fmt.Fprintf(w, `{"client_id":%q,"client_secret":%q}`, appID, secret)
			case <-r.Context().Done():
			}
		default:
			http.Error(w, "unknown registration action", http.StatusBadRequest)
		}
	})
	f := newFixture(t)
	agentA := f.agent("codex")
	agentB := f.agent("codex")

	// Start QR registration with direct settings (no preset).
	var view model.ChannelView
	f.request("POST", "/channels/feishu/bots/registration", model.FeishuRegistrationInput{
		AgentID: agentA.ID,
		Settings: &model.FeishuBotSettings{
			DMAccess:     "admin",
			DMMode:       "continuous",
			ReplyStyle:   "card",
			GroupEnabled: false,
		},
	}, 200, &view)
	view = feishu.waitChannel(f, func(c model.ChannelView) bool {
		return c.Registration != nil && c.Registration.Phase == "waiting" && c.Registration.URL != ""
	})
	if starts.Load() != 1 {
		t.Fatalf("expected 1 registration start, got %d", starts.Load())
	}

	// Update the pending registration draft while QR is waiting (must not start a second registration).
	f.request("PUT", "/channels/feishu/bots/registration", model.FeishuRegistrationInput{
		DisplayName: "我的群聊助手",
		AgentID:     agentB.ID,
		Settings: &model.FeishuBotSettings{
			DMAccess:         "whitelist",
			DMWhitelist:      []string{"ou_alice"},
			DMMode:           "topic",
			ReplyStyle:       "text",
			GroupEnabled:     true,
			GroupAccess:      "any",
			GroupMention:     "at_only",
			GroupReplyTarget: "quote",
		},
	}, 200, &view)
	if starts.Load() != 1 {
		t.Fatalf("updating draft started a second registration: %d", starts.Load())
	}

	// Cancel and immediately restart must not get stuck in cancelling state.
	f.request("DELETE", "/channels/feishu/bots/registration", nil, 200, &view)
	f.request("POST", "/channels/feishu/bots/registration", model.FeishuRegistrationInput{
		DisplayName: "我的群聊助手",
		AgentID:     agentB.ID,
		Settings: &model.FeishuBotSettings{
			DMAccess:         "whitelist",
			DMWhitelist:      []string{"ou_alice"},
			DMMode:           "topic",
			ReplyStyle:       "text",
			GroupEnabled:     true,
			GroupAccess:      "any",
			GroupMention:     "at_only",
			GroupReplyTarget: "quote",
		},
	}, 200, &view)
	view = feishu.waitChannel(f, func(c model.ChannelView) bool {
		return c.Registration != nil && c.Registration.Phase == "waiting" && c.Registration.URL != ""
	})
	if starts.Load() != 2 {
		t.Fatalf("expected restart after cancel to start registration #2, got %d", starts.Load())
	}

	// Complete QR authorization and verify the bot uses the direct settings + default advanced safety flags.
	close(approved)
	_ = feishu.nextSocket()
	view = feishu.waitChannel(f, func(c model.ChannelView) bool {
		return c.Registration == nil && len(c.Bots) == 1 && c.Bots[0].Connection == "online"
	})
	got := view.Bots[0].Settings
	if got.DisplayName != "我的群聊助手" || got.AgentID != agentB.ID ||
		got.DMAccess != "whitelist" || len(got.DMWhitelist) != 1 || got.DMWhitelist[0] != "ou_alice" ||
		got.DMMode != "topic" || got.ReplyStyle != "text" ||
		!got.GroupEnabled || got.GroupAccess != "any" || got.GroupMention != "at_only" || got.GroupReplyTarget != "quote" {
		t.Fatalf("unexpected bot settings after QR registration: %+v", got)
	}
	if !got.Advanced.ReactionAck || !got.Advanced.SenderTag || !got.Advanced.HideLocalAddresses || got.Advanced.HistoryLimit != 20 {
		t.Fatalf("default advanced settings were not preserved: %+v", got.Advanced)
	}

	// Creating a second bot manually with direct settings (no preset) also preserves advanced defaults.
	f.request("POST", "/channels/feishu/bots", model.FeishuBotCreateInput{
		AppID:       "cli_manual_direct",
		AppSecret:   "secret-manual-direct",
		Brand:       "feishu",
		DisplayName: "手动直配机器人",
		AgentID:     agentA.ID,
		Settings: &model.FeishuBotSettings{
			DMAccess:     "all",
			DMMode:       "continuous",
			ReplyStyle:   "card",
			GroupEnabled: false,
		},
	}, 200, &view)
	_ = feishu.nextSocket()
	if len(view.Bots) != 2 {
		t.Fatalf("expected 2 bots, got %d", len(view.Bots))
	}
	manual := view.Bots[1].Settings
	if manual.DMAccess != "all" || manual.GroupEnabled || !manual.Advanced.HideLocalAddresses || manual.Advanced.HistoryLimit != 20 {
		t.Fatalf("unexpected manual bot settings: %+v", manual)
	}
}

func TestFeishuQRAdminReactionsAndContinuousDM(t *testing.T) {
	// These assertions inspect the final reply in the initial POST. Keep
	// slow test runs on that path. CardKit streaming is tested separately.
	t.Cleanup(app.SetFeishuStreamTimings(10*time.Second, 40*time.Millisecond, 80*time.Millisecond))
	const appID, secret = "cli_qr_admin", "secret-qr-admin"
	feishu := newFeishuFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.FormValue("action") {
		case "begin":
			fmt.Fprint(w, `{"device_code":"device-admin","verification_uri_complete":"https://accounts.feishu.cn/create?user_code=admin","interval":1,"expire_in":60}`)
		case "poll":
			fmt.Fprintf(w, `{"client_id":%q,"client_secret":%q,"user_info":{"open_id":"ou_scanner","tenant_brand":"feishu"}}`, appID, secret)
		default:
			http.Error(w, "unknown action", http.StatusBadRequest)
		}
	})
	f := newFixture(t)
	agent := f.agent("codex")

	// 1. QR registration with default dmAccess:"admin" automatically grants admin to the scanning user.
	var view model.ChannelView
	f.request("POST", "/channels/feishu/bots/registration", model.FeishuRegistrationInput{
		AgentID: agent.ID,
		Settings: &model.FeishuBotSettings{
			DMAccess:     "admin",
			DMMode:       "continuous",
			ReplyStyle:   "card",
			GroupEnabled: false,
		},
	}, 200, &view)
	sock := feishu.nextSocket()
	view = feishu.waitChannel(f, func(c model.ChannelView) bool {
		return c.Registration == nil && len(c.Bots) == 1 && c.Bots[0].Connection == "online"
	})
	bot := view.Bots[0]
	if len(bot.Settings.Admins) != 1 || bot.Settings.Admins[0] != "ou_scanner" {
		t.Fatalf("expected QR scanner open_id auto-added to admins, got %+v", bot.Settings.Admins)
	}
	if bot.Settings.Reaction != "OnIt" || bot.Settings.ReactionDone != "DONE" {
		t.Fatalf("expected default OnIt -> DONE reactions, got %q -> %q", bot.Settings.Reaction, bot.Settings.ReactionDone)
	}

	// 2. Customize reactions to THINKING -> PARTY and reject invalid emoji keys.
	badSettings := bot.Settings
	badSettings.Reaction = "not valid!"
	f.request("PUT", "/channels/feishu/bots/"+bot.ID+"/settings", badSettings, 400, nil)

	customSettings := bot.Settings
	customSettings.Reaction = "THINKING"
	customSettings.ReactionDone = "PARTY"
	f.request("PUT", "/channels/feishu/bots/"+bot.ID+"/settings", customSettings, 200, &view)

	// Scanner can immediately DM, and two consecutive messages stay in the SAME session.
	feishu.event(sock, appID, "dm-1", "oc_scanner_dm", "ou_scanner", "p2p", "user", "first continuous dm")
	firstPost := feishu.nextPost()
	if firstPost.parent != "dm-1" || !strings.Contains(firstPost.text, "first continuous dm") {
		t.Fatalf("unexpected first DM reply: %+v", firstPost)
	}

	// Verify THINKING was added and swapped to PARTY.
	var addedEmojis []string
	deadline := time.After(3 * time.Second)
	for len(addedEmojis) < 2 {
		select {
		case rc := <-feishu.reactions:
			if rc.messageID == "dm-1" && rc.method == http.MethodPost {
				addedEmojis = append(addedEmojis, rc.emoji)
			}
		case <-deadline:
			t.Fatalf("expected THINKING and PARTY reactions, got %v", addedEmojis)
		}
	}
	if addedEmojis[0] != "THINKING" || addedEmojis[1] != "PARTY" {
		t.Fatalf("unexpected reaction sequence: %v", addedEmojis)
	}

	// Keep-original reaction mode (Reaction: "Get", ReactionDone: "") should only add Get.
	keepSettings := view.Bots[0].Settings
	keepSettings.Reaction = "Get"
	keepSettings.ReactionDone = ""
	view = model.ChannelView{}
	f.request("PUT", "/channels/feishu/bots/"+bot.ID+"/settings", keepSettings, 200, &view)
	if view.Bots[0].Settings.Reaction != "Get" || view.Bots[0].Settings.ReactionDone != "" {
		t.Fatalf("keep-original reaction settings not preserved: %+v", view.Bots[0].Settings)
	}

	feishu.event(sock, appID, "dm-2", "oc_scanner_dm", "ou_scanner", "p2p", "user", "second continuous dm")
	secondPost := feishu.nextPost()
	if secondPost.parent != "dm-2" || !strings.Contains(secondPost.text, "second continuous dm") {
		t.Fatalf("unexpected second DM reply: %+v", secondPost)
	}
	gotGet := false
	getDeadline := time.After(2 * time.Second)
	for !gotGet {
		select {
		case rc := <-feishu.reactions:
			if rc.messageID == "dm-2" && rc.method == http.MethodPost && rc.emoji == "Get" {
				gotGet = true
			} else if rc.messageID == "dm-2" {
				t.Fatalf("unexpected reaction on keep-original turn: %+v", rc)
			}
		case <-getDeadline:
			t.Fatal("expected Get reaction on dm-2")
		}
	}

	// Both continuous DM runs must share the exact same Lever chat_id and session_id, and bot.ChatID must be populated.
	var chat1, sess1, chat2, sess2 string
	if err := f.a.Store.DB.QueryRow(`SELECT r.chat_id, r.session_id FROM runs r JOIN channel_deliveries d ON d.run_id=r.id WHERE d.message_id='dm-1' AND d.part='answer'`).Scan(&chat1, &sess1); err != nil {
		t.Fatal(err)
	}
	if err := f.a.Store.DB.QueryRow(`SELECT r.chat_id, r.session_id FROM runs r JOIN channel_deliveries d ON d.run_id=r.id WHERE d.message_id='dm-2' AND d.part='answer'`).Scan(&chat2, &sess2); err != nil {
		t.Fatal(err)
	}
	if chat1 == "" || chat1 != chat2 || sess1 == "" || sess1 != sess2 {
		t.Fatalf("continuous DM split across sessions: msg1=(%s,%s) msg2=(%s,%s)", chat1, sess1, chat2, sess2)
	}
	f.request("GET", "/channels/feishu", nil, 200, &view)
	if view.Bots[0].ChatID != chat1 {
		t.Fatalf("expected bot.ChatID=%q from ChatMap, got %q", chat1, view.Bots[0].ChatID)
	}

	// Group @mention when groupEnabled=false replies with group-disabled notice.
	feishu.groupEvent(sock, appID, "grp-disabled", "oc_some_grp", "ou_scanner", "", "@_user_1 ping", []map[string]any{
		{"key": "@_user_1", "name": "Fixture Bot", "id": map[string]string{"open_id": "ou_bot"}},
	})
	grpNotice := feishu.nextPost()
	if grpNotice.parent != "grp-disabled" || !strings.Contains(grpNotice.text, "Group chat is disabled") {
		t.Fatalf("expected group-disabled notice, got %+v", grpNotice)
	}

	// DM topic mode reply_in_thread falls back cleanly to quote reply on Feishu code 230071.
	topicSettings := view.Bots[0].Settings
	topicSettings.DMMode = "topic"
	f.request("PUT", "/channels/feishu/bots/"+bot.ID+"/settings", topicSettings, 200, &view)
	feishu.event(sock, appID, "no-thread-fallback", "oc_scanner_dm", "ou_scanner", "p2p", "user", "fallback test")
	attempt1 := feishu.nextPost()
	attempt2 := feishu.nextPost()
	if !attempt1.inThread || attempt2.inThread || attempt2.parent != "no-thread-fallback" {
		t.Fatalf("expected thread fallback retry, got attempt1=%+v attempt2=%+v", attempt1, attempt2)
	}
}

func TestFeishuDirectMessageBindAndContactSearch(t *testing.T) {
	const appID, secret = "cli_direct_bind", "secret-direct-bind"
	feishu := newFeishuFixture(t, nil)
	f := newFixture(t)
	agent := f.agent("codex")

	// 1. Create a manual bot with default admin-only DM policy and NO admins configured yet.
	var view model.ChannelView
	f.request("POST", "/channels/feishu/bots", model.FeishuBotCreateInput{
		AppID:       appID,
		AppSecret:   secret,
		Brand:       "feishu",
		DisplayName: "直连助手",
		AgentID:     agent.ID,
		Settings: &model.FeishuBotSettings{
			DMAccess:     "admin",
			DMMode:       "continuous",
			ReplyStyle:   "card",
			Reaction:     "OnIt",
			ReactionDone: "DONE",
		},
	}, 200, &view)
	sock := feishu.nextSocket()
	view = feishu.waitChannel(f, func(c model.ChannelView) bool {
		return len(c.Bots) == 1 && c.Bots[0].Connection == "online"
	})
	botID := view.Bots[0].ID

	// 2. Unauthenticated first DM MUST NOT auto-bind as admin or execute the Agent;
	// instead it is denied and recorded as a pending access request requiring local approval in Lever.
	feishu.event(sock, appID, "direct-dm-0", "oc_first_dm", "ou_first", "p2p", "user", "unauthorized first dm")
	unauthReply := feishu.nextPost()
	if unauthReply.parent != "direct-dm-0" || !strings.Contains(unauthReply.text, "ou_first") || strings.Contains(unauthReply.text, "unauthorized first dm") {
		t.Fatalf("expected unauthorized DM rejection without agent execution, got %+v", unauthReply)
	}
	view = feishu.waitChannel(f, func(c model.ChannelView) bool {
		return len(c.Bots) == 1 && !c.Bots[0].Paired && len(c.Bots[0].Settings.Admins) == 0 && len(c.Bots[0].PendingRequests) == 1 && c.Bots[0].PendingRequests[0].OpenID == "ou_first"
	})

	// 2b. Local Lever owner explicitly grants admin via access-requests; the approved admin's
	// next DM then captures the DM binding and executes normally.
	f.request("POST", "/channels/feishu/bots/"+botID+"/access-requests", model.FeishuAccessRequestInput{
		OpenID: "ou_first",
		Action: "grant_admin",
	}, 200, &view)
	adminNotice := feishu.nextPost()
	if adminNotice.parent != "oc_first_dm" {
		t.Fatalf("expected admin grant notice, got %+v", adminNotice)
	}
	feishu.event(sock, appID, "direct-dm-1", "oc_first_dm", "ou_first", "p2p", "user", "hello after approval")
	firstReply := feishu.nextPost()
	if firstReply.parent != "direct-dm-1" || !strings.Contains(firstReply.text, "hello after approval") {
		t.Fatalf("expected immediate reply after approved admin DM bind, got %+v", firstReply)
	}
	view = feishu.waitChannel(f, func(c model.ChannelView) bool {
		return len(c.Bots) == 1 && c.Bots[0].Paired && len(c.Bots[0].Settings.Admins) == 1 && c.Bots[0].OwnerName == "首条管理员"
	})
	if view.Bots[0].Settings.Admins[0] != "ou_first" || view.Bots[0].ChatID == "" {
		t.Fatalf("expected bound admin and chatId, got %+v", view.Bots[0])
	}

	// 3. Another unauthorized user DMs the now-bound bot -> gets permission-denied reply
	// and appears in PendingRequests with hydrated name/avatar (and NO oc_ chat ID exposed in JSON).
	feishu.event(sock, appID, "guest-dm-1", "oc_guest_dm", "ou_requester", "p2p", "user", "请问可以帮我看看吗")
	denied := feishu.nextPost()
	if denied.parent != "guest-dm-1" || !strings.Contains(denied.text, "ou_requester") {
		t.Fatalf("expected permission-denied reply for guest, got %+v", denied)
	}
	view = feishu.waitChannel(f, func(c model.ChannelView) bool {
		return len(c.Bots) == 1 && len(c.Bots[0].PendingRequests) == 1 && c.Bots[0].PendingRequests[0].Name == "赵访客"
	})
	var rawChannel json.RawMessage
	f.request("GET", "/channels/feishu", nil, 200, &rawChannel)
	if bytes.Contains(rawChannel, []byte("oc_guest_dm")) || bytes.Contains(rawChannel, []byte("oc_first_dm")) {
		t.Fatal("channel view leaked Feishu chat routing ID")
	}

	// 4. Approve the pending requester with 1-click allow_dm -> switches dmAccess to whitelist,
	// adds ou_requester, clears pending request, sends confirmation DM, and subsequent DM succeeds!
	view = model.ChannelView{}
	f.request("POST", "/channels/feishu/bots/"+botID+"/access-requests", model.FeishuAccessRequestInput{
		OpenID: "ou_requester",
		Action: "allow_dm",
	}, 200, &view)
	if view.Bots[0].Settings.DMAccess != "whitelist" || !slices.Contains(view.Bots[0].Settings.DMWhitelist, "ou_requester") || len(view.Bots[0].PendingRequests) != 0 {
		t.Fatalf("unexpected bot state after approving access request: %+v", view.Bots[0])
	}
	grantNotice := feishu.nextPost()
	if grantNotice.parent != "oc_guest_dm" || !strings.Contains(grantNotice.text, "私聊权限") {
		t.Fatalf("expected confirmation DM to approved user, got %+v", grantNotice)
	}
	feishu.event(sock, appID, "guest-dm-2", "oc_guest_dm", "ou_requester", "p2p", "user", "approved hello")
	guestReply := feishu.nextPost()
	if guestReply.parent != "guest-dm-2" || !strings.Contains(guestReply.text, "approved hello") {
		t.Fatalf("expected reply for newly approved guest, got %+v", guestReply)
	}

	// 5. Contact search: directory + chat members, name filter, email/mobile/union_id resolution,
	// cross-app open_id warning, and missing-scope graceful fallback.
	var searchRes model.FeishuContactSearchResult
	f.request("GET", "/channels/feishu/bots/"+botID+"/contacts", nil, 200, &searchRes)
	foundIDs := map[string]bool{}
	for _, c := range searchRes.Contacts {
		foundIDs[c.OpenID] = true
	}
	for _, want := range []string{"ou_direct", "ou_alice", "ou_chat_member", "ou_first"} {
		if !foundIDs[want] {
			t.Fatalf("expected contact %s in empty-query list, got %+v", want, searchRes.Contacts)
		}
	}

	// Name search
	searchRes = model.FeishuContactSearchResult{}
	f.request("GET", "/channels/feishu/bots/"+botID+"/contacts?q="+url.QueryEscape("小周"), nil, 200, &searchRes)
	if len(searchRes.Contacts) != 1 || searchRes.Contacts[0].OpenID != "ou_chat_member" {
		t.Fatalf("expected chat member match for 小周, got %+v", searchRes.Contacts)
	}

	// Email exact lookup via batch_get_id
	searchRes = model.FeishuContactSearchResult{}
	f.request("GET", "/channels/feishu/bots/"+botID+"/contacts?q="+url.QueryEscape("bob@example.com"), nil, 200, &searchRes)
	if len(searchRes.Contacts) == 0 || searchRes.Contacts[0].OpenID != "ou_bob" || searchRes.Contacts[0].Name != "李鲍勃" {
		t.Fatalf("expected email lookup to resolve ou_bob, got %+v", searchRes)
	}

	// Mobile exact lookup via batch_get_id
	searchRes = model.FeishuContactSearchResult{}
	f.request("GET", "/channels/feishu/bots/"+botID+"/contacts?q=13800138000", nil, 200, &searchRes)
	if len(searchRes.Contacts) == 0 || searchRes.Contacts[0].OpenID != "ou_mobile" || searchRes.Contacts[0].Name != "陈手机" {
		t.Fatalf("expected mobile lookup to resolve ou_mobile, got %+v", searchRes)
	}

	// Union ID resolution
	searchRes = model.FeishuContactSearchResult{}
	f.request("GET", "/channels/feishu/bots/"+botID+"/contacts?q=on_bob", nil, 200, &searchRes)
	if len(searchRes.Contacts) == 0 || searchRes.Contacts[0].OpenID != "ou_bob" {
		t.Fatalf("expected union_id lookup to resolve ou_bob, got %+v", searchRes)
	}

	// Cross-app Open ID warning
	searchRes = model.FeishuContactSearchResult{}
	f.request("GET", "/channels/feishu/bots/"+botID+"/contacts?q=ou_foreign", nil, 200, &searchRes)
	if searchRes.Warning != "cross_app_open_id" {
		t.Fatalf("expected cross_app_open_id warning, got %+v", searchRes)
	}

	// Missing contact scopes gracefully reports missingScopes while still returning chat members.
	feishu.denyContactScope.Store(true)
	searchRes = model.FeishuContactSearchResult{}
	f.request("GET", "/channels/feishu/bots/"+botID+"/contacts?refresh=1&q="+url.QueryEscape("小周"), nil, 200, &searchRes)
	if len(searchRes.MissingScopes) == 0 || len(searchRes.Contacts) != 1 || searchRes.Contacts[0].OpenID != "ou_chat_member" {
		t.Fatalf("expected missingScopes + chat member fallback, got %+v", searchRes)
	}
}

func TestFeishuQueueContinuesAfterStopResetAndMultiApproval(t *testing.T) {
	const appID, secret = "cli_queue_reset", "secret-queue-reset"
	feishu := newFeishuFixture(t, nil)
	f := newFixture(t)
	agent := f.agent("codex")

	var view model.ChannelView
	f.request("POST", "/channels/feishu/bots", model.FeishuBotCreateInput{
		AppID:     appID,
		AppSecret: secret,
		AgentID:   agent.ID,
		Settings: &model.FeishuBotSettings{
			DMAccess:   "admin",
			Admins:     []string{"ou_admin_q"},
			DMMode:     "continuous",
			ReplyStyle: "text",
		},
	}, 200, &view)
	sock := feishu.nextSocket()
	feishu.waitChannel(f, func(c model.ChannelView) bool { return len(c.Bots) == 1 && c.Bots[0].Connection == "online" })

	// 1. Auto-bind on DM #1 ([approval]) and queue DM #2 behind it.
	feishu.event(sock, appID, "q-1", "oc_dm_q", "ou_admin_q", "p2p", "user", "[approval]")
	waitNotice := feishu.nextPost()
	if waitNotice.parent != "q-1" || !strings.Contains(waitNotice.text, "Open Lever") {
		t.Fatalf("expected approval notice for q-1, got %+v", waitNotice)
	}
	feishu.event(sock, appID, "q-2", "oc_dm_q", "ou_admin_q", "p2p", "user", "queued after stop")
	var overview model.Overview
	f.request("GET", "/overview", nil, 200, &overview)
	if len(overview.Runs) != 2 || overview.Runs[1].Status != "queued" {
		t.Fatalf("expected q-2 queued behind q-1, got %+v", overview.Runs)
	}

	// Stop run #1 (interrupted). Previously this paused the channel session queue forever.
	f.request("POST", "/runs/"+overview.Runs[0].ID+"/stop", nil, 200, nil)
	got1, got2 := false, false
	for !got1 || !got2 {
		post := feishu.nextPost()
		switch post.parent {
		case "q-1":
			got1 = true
		case "q-2":
			if !strings.Contains(post.text, "queued after stop") {
				t.Fatalf("unexpected q-2 reply: %+v", post)
			}
			got2 = true
		}
	}

	// Confirm q-1 and q-2 shared the same initial continuous DM session.
	var sess1, sess2 string
	if err := f.a.Store.DB.QueryRow(`SELECT r.session_id FROM runs r JOIN channel_deliveries d ON d.run_id=r.id WHERE d.message_id='q-1' AND d.part='answer'`).Scan(&sess1); err != nil {
		t.Fatal(err)
	}
	if err := f.a.Store.DB.QueryRow(`SELECT r.session_id FROM runs r JOIN channel_deliveries d ON d.run_id=r.id WHERE d.message_id='q-2' AND d.part='answer'`).Scan(&sess2); err != nil {
		t.Fatal(err)
	}
	if sess1 == "" || sess1 != sess2 {
		t.Fatalf("expected q-1 and q-2 in same continuous DM session: %q vs %q", sess1, sess2)
	}

	// 2. Admin /reset in continuous DM MUST actually start a new session on next message.
	feishu.event(sock, appID, "reset-1", "oc_dm_q", "ou_admin_q", "p2p", "user", "/reset")
	resetAck := feishu.nextPost()
	if resetAck.parent != "reset-1" || !strings.Contains(resetAck.text, "已重置") {
		t.Fatalf("expected /reset notice, got %+v", resetAck)
	}
	feishu.event(sock, appID, "q-3", "oc_dm_q", "ou_admin_q", "p2p", "user", "after reset first")
	if post := feishu.nextPost(); post.parent != "q-3" || !strings.Contains(post.text, "after reset first") {
		t.Fatalf("unexpected q-3 reply: %+v", post)
	}
	feishu.event(sock, appID, "q-4", "oc_dm_q", "ou_admin_q", "p2p", "user", "after reset second")
	if post := feishu.nextPost(); post.parent != "q-4" || !strings.Contains(post.text, "after reset second") {
		t.Fatalf("unexpected q-4 reply: %+v", post)
	}

	var sess3, sess4 string
	if err := f.a.Store.DB.QueryRow(`SELECT r.session_id FROM runs r JOIN channel_deliveries d ON d.run_id=r.id WHERE d.message_id='q-3' AND d.part='answer'`).Scan(&sess3); err != nil {
		t.Fatal(err)
	}
	if err := f.a.Store.DB.QueryRow(`SELECT r.session_id FROM runs r JOIN channel_deliveries d ON d.run_id=r.id WHERE d.message_id='q-4' AND d.part='answer'`).Scan(&sess4); err != nil {
		t.Fatal(err)
	}
	if sess3 == "" || sess3 == sess1 {
		t.Fatalf("/reset did not open a fresh session for paired continuous DM: old=%q new=%q", sess1, sess3)
	}
	if sess4 != sess3 {
		t.Fatalf("follow-up after /reset did not continue new topic session: %q vs %q", sess3, sess4)
	}

	// 3. Multiple approvals in a single turn ([approval-chain]) notify Feishu on BOTH requests with distinct UUIDs.
	feishu.event(sock, appID, "chain-1", "oc_dm_q", "ou_admin_q", "p2p", "user", "[approval-chain]")
	req1Notice := feishu.nextPost()
	if req1Notice.parent != "chain-1" || !strings.Contains(req1Notice.text, "Open Lever") {
		t.Fatalf("expected 1st approval notice, got %+v", req1Notice)
	}
	f.request("GET", "/overview", nil, 200, &overview)
	if len(overview.Requests) != 1 {
		t.Fatalf("expected 1st pending request, got %+v", overview.Requests)
	}
	f.request("POST", "/requests/"+overview.Requests[0].ID+"/answer", model.Answer{Allow: true}, 200, nil)

	req2Notice := feishu.nextPost()
	if req2Notice.parent != "chain-1" || !strings.Contains(req2Notice.text, "Open Lever") || req2Notice.uuid == req1Notice.uuid {
		t.Fatalf("expected distinct 2nd approval notice, got req1=%+v req2=%+v", req1Notice, req2Notice)
	}
	f.request("GET", "/overview", nil, 200, &overview)
	if len(overview.Requests) != 1 {
		t.Fatalf("expected 2nd pending request, got %+v", overview.Requests)
	}
	f.request("POST", "/requests/"+overview.Requests[0].ID+"/answer", model.Answer{Allow: true}, 200, nil)

	chainAnswer := feishu.nextPost()
	if chainAnswer.parent != "chain-1" || chainAnswer.uuid == req2Notice.uuid {
		t.Fatalf("expected final answer after approval chain, got %+v", chainAnswer)
	}
}

func TestFeishuGroupDeliverySurvivesDMAutoBindAndUnbind(t *testing.T) {
	const appID, secret = "cli_stable_binding", "secret-stable-binding"
	feishu := newFeishuFixture(t, nil)
	f := newFixture(t)
	agent := f.agent("codex")

	// Bot starts with NO DM binding (Binding.ID == "") and group chat enabled.
	var view model.ChannelView
	f.request("POST", "/channels/feishu/bots", model.FeishuBotCreateInput{
		AppID:     appID,
		AppSecret: secret,
		AgentID:   agent.ID,
		Settings: &model.FeishuBotSettings{
			DMAccess:         "admin",
			Admins:           []string{"ou_first"},
			DMMode:           "continuous",
			GroupEnabled:     true,
			GroupAccess:      "any",
			GroupMention:     "at_only",
			GroupReplyTarget: "quote",
			ReplyStyle:       "text",
		},
	}, 200, &view)
	botID := view.Bots[0].ID
	sock := feishu.nextSocket()
	feishu.waitChannel(f, func(c model.ChannelView) bool { return len(c.Bots) == 1 && c.Bots[0].Connection == "online" })

	// Start an in-flight group turn before DM auto-bind.
	feishu.groupEvent(sock, appID, "grp-inflight", "oc_team_grp", "ou_member", "", "@_user_1 [approval]", []map[string]any{
		{"key": "@_user_1", "name": "Fixture Bot", "id": map[string]string{"open_id": "ou_bot"}},
	})
	grpReq := feishu.nextPost()
	if grpReq.parent != "grp-inflight" || !strings.Contains(grpReq.text, "Open Lever") {
		t.Fatalf("expected group approval notice, got %+v", grpReq)
	}
	var overview model.Overview
	f.request("GET", "/overview", nil, 200, &overview)
	if len(overview.Requests) != 1 {
		t.Fatalf("expected pending group approval, got %+v", overview.Requests)
	}
	reqID := overview.Requests[0].ID

	// While group turn is in flight, admin sends first DM -> triggers auto-bind (Binding.ID becomes non-empty).
	feishu.event(sock, appID, "dm-autobind", "oc_admin_dm", "ou_first", "p2p", "user", "hello admin dm")
	dmReply := feishu.nextPost()
	if dmReply.parent != "dm-autobind" {
		t.Fatalf("expected DM reply after auto-bind, got %+v", dmReply)
	}
	view = feishu.waitChannel(f, func(c model.ChannelView) bool { return len(c.Bots) == 1 && c.Bots[0].Paired })

	// Approve the in-flight group turn -> reply MUST still be delivered (previously orphaned by deliveryBindingID switch).
	f.request("POST", "/requests/"+reqID+"/answer", model.Answer{Allow: true}, 200, nil)
	grpAnswer := feishu.nextPost()
	if grpAnswer.parent != "grp-inflight" {
		t.Fatalf("expected in-flight group reply delivered after DM auto-bind, got %+v", grpAnswer)
	}

	// Trigger a permanent-failure group delivery, then unbind DM -> manual retry MUST still return 200 and deliver!
	feishu.groupEvent(sock, appID, "reject-once", "oc_team_grp", "ou_member", "", "@_user_1 group retry test", []map[string]any{
		{"key": "@_user_1", "name": "Fixture Bot", "id": map[string]string{"open_id": "ou_bot"}},
	})
	rejected := feishu.nextPost()
	if rejected.parent != "reject-once" {
		t.Fatalf("expected rejected group post, got %+v", rejected)
	}
	var failedRunID string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		var status string
		err := f.a.Store.DB.QueryRow(`SELECT run_id, status FROM channel_deliveries WHERE message_id='reject-once' AND part='answer'`).Scan(&failedRunID, &status)
		if err == nil && status == "failed" {
			break
		}
		failedRunID = ""
	}
	if failedRunID == "" {
		t.Fatal("group delivery did not reach failed status")
	}

	f.request("DELETE", "/channels/feishu/bots/"+botID+"/binding", nil, 200, nil)
	f.request("POST", "/runs/"+failedRunID+"/channel-reply/retry", nil, 200, nil)
	retried := feishu.nextPost()
	if retried != rejected {
		t.Fatalf("group retry after DM unbind changed payload/uuid: %+v vs %+v", rejected, retried)
	}
}

func TestFeishuTransientDeliveryAutoRetryAndManualRetry(t *testing.T) {
	restore := app.SetChannelRetryDelays([]time.Duration{20 * time.Millisecond, 40 * time.Millisecond, 60 * time.Millisecond})
	defer restore()

	const appID, secret = "cli_auto_retry", "secret-auto-retry"
	feishu := newFeishuFixture(t, nil)
	f := newFixture(t)
	agent := f.agent("codex")

	var view model.ChannelView
	f.request("POST", "/channels/feishu/bots", model.FeishuBotCreateInput{
		AppID:     appID,
		AppSecret: secret,
		AgentID:   agent.ID,
		Settings: &model.FeishuBotSettings{
			DMAccess:   "admin",
			Admins:     []string{"ou_retry"},
			DMMode:     "continuous",
			ReplyStyle: "text",
		},
	}, 200, &view)
	sock := feishu.nextSocket()
	feishu.waitChannel(f, func(c model.ChannelView) bool { return len(c.Bots) == 1 && c.Bots[0].Connection == "online" })

	// 1. Transient 503 x2 -> succeeds automatically on attempt #3 with identical DeliveryID.
	feishu.event(sock, appID, "transient-503", "oc_retry_dm", "ou_retry", "p2p", "user", "auto heal me")
	p1 := feishu.nextPost()
	p2 := feishu.nextPost()
	p3 := feishu.nextPost()
	if p1.parent != "transient-503" || p1.uuid != p2.uuid || p2.uuid != p3.uuid {
		t.Fatalf("expected 3 attempts with identical idempotency uuid, got %+v %+v %+v", p1, p2, p3)
	}
	view = feishu.waitChannel(f, func(c model.ChannelView) bool { return c.ChatID != "" })
	feishu.waitReply(f, view.ChatID, "auto heal me", "sent")

	// 2. Transient 503 x4 -> exhausts 3 auto retries -> transitions to failed -> manual retry resets attempts and succeeds.
	feishu.event(sock, appID, "transient-exhaust", "oc_retry_dm", "ou_retry", "p2p", "user", "exhaust retries")
	for i := 0; i < 4; i++ {
		if post := feishu.nextPost(); post.parent != "transient-exhaust" {
			t.Fatalf("unexpected post on attempt %d: %+v", i+1, post)
		}
	}
	failedRun := feishu.waitReply(f, view.ChatID, "exhaust retries", "failed")
	f.request("POST", "/runs/"+failedRun.ID+"/channel-reply/retry", nil, 200, nil)
	if post := feishu.nextPost(); post.parent != "transient-exhaust" {
		t.Fatalf("unexpected manual retry post: %+v", post)
	}
	feishu.waitReply(f, view.ChatID, "exhaust retries", "sent")
}

func TestFeishuConcurrentResetHydrationAndHistoryRace(t *testing.T) {
	const appID, secret = "cli_race_safe", "secret-race-safe"
	feishu := newFeishuFixture(t, nil)
	feishu.historyDelay.Store(int64(120 * time.Millisecond))
	f := newFixture(t)
	agent := f.agent("codex")

	var view model.ChannelView
	f.request("POST", "/channels/feishu/bots", model.FeishuBotCreateInput{
		AppID:     appID,
		AppSecret: secret,
		AgentID:   agent.ID,
		Settings: &model.FeishuBotSettings{
			DMAccess:         "admin",
			DMMode:           "continuous",
			GroupEnabled:     true,
			GroupAccess:      "any",
			GroupMention:     "at_only",
			GroupReplyTarget: "topic",
			ReplyStyle:       "text",
			Admins:           []string{"ou_first"},
			Advanced: model.FeishuBotAdvanced{
				HistoryLimit: 10,
			},
		},
	}, 200, &view)
	sock := feishu.nextSocket()
	feishu.waitChannel(f, func(c model.ChannelView) bool { return len(c.Bots) == 1 && c.Bots[0].Connection == "online" })

	// 1. Burst two rapid messages in the same new group thread while FetchHistory is slow (120ms):
	// atomic channel_routes resolution must keep both messages in the SAME Topic session.
	mention := []map[string]any{{"key": "@_user_1", "name": "Fixture Bot", "id": map[string]string{"open_id": "ou_bot"}}}
	feishu.groupEvent(sock, appID, "burst-1", "oc_burst_grp", "ou_first", "root-burst", "@_user_1 burst one", mention)
	feishu.groupEvent(sock, appID, "burst-2", "oc_burst_grp", "ou_first", "root-burst", "@_user_1 burst two", mention)
	seen := map[string]bool{}
	for len(seen) < 2 {
		post := feishu.nextPost()
		if post.parent == "burst-1" || post.parent == "burst-2" {
			seen[post.parent] = true
		}
	}
	var s1, s2 string
	if err := f.a.Store.DB.QueryRow(`SELECT r.session_id FROM runs r JOIN channel_deliveries d ON d.run_id=r.id WHERE d.message_id='burst-1' AND d.part='answer'`).Scan(&s1); err != nil {
		t.Fatal(err)
	}
	if err := f.a.Store.DB.QueryRow(`SELECT r.session_id FROM runs r JOIN channel_deliveries d ON d.run_id=r.id WHERE d.message_id='burst-2' AND d.part='answer'`).Scan(&s2); err != nil {
		t.Fatal(err)
	}
	if s1 == "" || s1 != s2 {
		t.Fatalf("FetchHistory race split same thread across duplicate topics: %q vs %q", s1, s2)
	}

	// 2. Hammer concurrent /reset, incoming DMs, and owner hydration under -race (previously fatal map crash).
	feishu.historyDelay.Store(0)
	for i := 0; i < 6; i++ {
		feishu.event(sock, appID, fmt.Sprintf("race-dm-%d", i), "oc_race_dm", "ou_first", "p2p", "user", fmt.Sprintf("dm %d", i))
		feishu.event(sock, appID, fmt.Sprintf("race-rst-%d", i), "oc_race_dm", "ou_first", "p2p", "user", "/reset")
	}
	for i := 0; i < 12; i++ {
		_ = feishu.nextPost()
	}
}

func TestFeishuV020MigrationFromLegacyMapsAndBindingID(t *testing.T) {
	const appID, secret = "cli_v020_mig", "secret-v020-mig"
	feishu := newFeishuFixture(t, nil)
	f := newFixture(t)
	agent := f.agent("codex")

	// Create a bot normally first to provision credentials file, then overwrite DB rows with v0.2.0 schema layout.
	var view model.ChannelView
	f.request("POST", "/channels/feishu/bots", model.FeishuBotCreateInput{
		AppID:     appID,
		AppSecret: secret,
		AgentID:   agent.ID,
		Settings: &model.FeishuBotSettings{
			DMAccess:         "admin",
			DMMode:           "continuous",
			GroupEnabled:     true,
			GroupAccess:      "any",
			GroupMention:     "thread_free",
			GroupReplyTarget: "topic",
			ReplyStyle:       "text",
		},
	}, 200, &view)
	botID := view.Bots[0].ID
	_ = feishu.nextSocket()
	feishu.waitChannel(f, func(c model.ChannelView) bool { return len(c.Bots) == 1 && c.Bots[0].Connection == "online" })

	// Seed legacy Chat, main session (stuck with queuePaused=true), group topic session,
	// legacy Binding.ID delivery row, and v0.2.0 JSON with chatMap/threadMap.
	var rawConn string
	if err := f.a.Store.DB.QueryRow("SELECT data FROM channel_connections WHERE kind='feishu'").Scan(&rawConn); err != nil {
		t.Fatal(err)
	}
	var connDoc struct {
		Bots []map[string]any `json:"Bots"`
	}
	if err := json.Unmarshal([]byte(rawConn), &connDoc); err != nil {
		t.Fatal(err)
	}

	legacyChatID := app.ID()
	legacyMainSessID := app.ID()
	legacyTopicSessID := app.ID()
	legacyRunID := app.ID()
	legacyBindingID := "legacy-binding-uuid"
	ts := time.Now().UTC().Format(time.RFC3339Nano)

	legacyChat := model.Chat{ID: legacyChatID, AgentID: agent.ID, Title: "Feishu · Owner", Source: "channel", Channel: "feishu", CreatedAt: ts, UpdatedAt: ts}
	legacyMain := model.Session{ID: legacyMainSessID, ChatID: legacyChatID, AgentID: agent.ID, Kind: "main", Selection: model.Selection{Provider: agent.Profile.Provider}, QueuePaused: true, CreatedAt: ts}
	legacyTopic := model.Session{ID: legacyTopicSessID, ChatID: legacyChatID, AgentID: agent.ID, Kind: "topic", Title: "Legacy Thread", Selection: model.Selection{Provider: agent.Profile.Provider}, CreatedAt: ts}
	legacyRun := model.Run{ID: legacyRunID, SessionID: legacyMainSessID, ChatID: legacyChatID, AgentID: agent.ID, Input: "old failed", Status: "completed", Items: []model.Item{{ID: "t1", Kind: "text", Text: "migrated reply"}}, CreatedAt: ts}

	chatJSON, _ := json.Marshal(legacyChat)
	mainJSON, _ := json.Marshal(legacyMain)
	topicJSON, _ := json.Marshal(legacyTopic)
	runJSON, _ := json.Marshal(legacyRun)

	connDoc.Bots[0]["binding"] = map[string]any{
		"ID":            legacyBindingID,
		"Name":          "LegacyOwner",
		"UserID":        "ou_legacy",
		"ChatID":        "oc_legacy_dm",
		"Tenant":        "tenant",
		"AgentID":       agent.ID,
		"LeverChatID":   legacyChatID,
		"LastMessageAt": ts,
	}
	connDoc.Bots[0]["chatMap"] = map[string]string{"bot:" + botID: legacyChatID}
	connDoc.Bots[0]["threadMap"] = map[string]string{"oc_legacy_grp:root_legacy": legacyTopicSessID}
	updatedConn, _ := json.Marshal(connDoc)

	if _, err := f.a.Store.DB.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", legacyChatID, agent.ID, string(chatJSON)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.a.Store.DB.Exec("INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)", legacyMainSessID, legacyChatID, "main", string(mainJSON)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.a.Store.DB.Exec("INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)", legacyTopicSessID, legacyChatID, "topic", string(topicJSON)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.a.Store.DB.Exec("INSERT INTO runs(id,session_id,chat_id,agent_id,status,command_id,input_hash,data) VALUES(?,?,?,?,?,?,?,?)",
		legacyRunID, legacyMainSessID, legacyChatID, agent.ID, "completed", "legacy-cmd", "legacy-hash", string(runJSON)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.a.Store.DB.Exec("INSERT INTO channel_deliveries(run_id,binding_id,message_id,part,status) VALUES(?,?,?,?,?)",
		legacyRunID, legacyBindingID, "legacy-msg-failed", "answer", "failed"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.a.Store.DB.Exec("UPDATE channel_connections SET data=? WHERE kind='feishu'", string(updatedConn)); err != nil {
		t.Fatal(err)
	}

	// Restart triggers idempotent v0.2.0 migration.
	restartProviderFixture(t, f)
	sock := feishu.nextSocket()
	feishu.waitChannel(f, func(c model.ChannelView) bool { return len(c.Bots) == 1 && c.Bots[0].Connection == "online" })

	// Verify legacy JSON fields stripped, channel_routes populated, delivery binding_id migrated, and queuePaused cleared.
	var migratedConn string
	if err := f.a.Store.DB.QueryRow("SELECT data FROM channel_connections WHERE kind='feishu'").Scan(&migratedConn); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(migratedConn, `"chatMap"`) || strings.Contains(migratedConn, `"threadMap"`) {
		t.Fatalf("legacy chatMap/threadMap were not stripped on migration: %s", migratedConn)
	}
	var migratedBinding string
	if err := f.a.Store.DB.QueryRow("SELECT binding_id FROM channel_deliveries WHERE run_id=? AND part='answer'", legacyRunID).Scan(&migratedBinding); err != nil {
		t.Fatal(err)
	}
	if migratedBinding != botID {
		t.Fatalf("expected channel_deliveries.binding_id migrated to %q, got %q", botID, migratedBinding)
	}
	var paused int
	if err := f.a.Store.DB.QueryRow("SELECT coalesce(json_extract(data,'$.queuePaused'),0) FROM sessions WHERE id=?", legacyMainSessID).Scan(&paused); err != nil {
		t.Fatal(err)
	}
	if paused != 0 {
		t.Fatal("migrated channel session still had queuePaused=true")
	}

	// Manual retry of the pre-migration failed delivery now succeeds via migrated bot.ID!
	f.request("POST", "/runs/"+legacyRunID+"/channel-reply/retry", nil, 200, nil)
	if post := feishu.nextPost(); post.parent != "legacy-msg-failed" || !strings.Contains(post.text, "migrated reply") {
		t.Fatalf("migrated failed delivery did not retry cleanly: %+v", post)
	}

	// Under single-mainline unification, post-migration DM cuts over cleanly to a
	// new Topic on the Agent's canonical main Chat while keeping the legacy channel Chat readable.
	feishu.event(sock, appID, "post-mig-dm", "oc_legacy_dm", "ou_legacy", "p2p", "user", "continue legacy dm")
	if post := feishu.nextPost(); post.parent != "post-mig-dm" {
		t.Fatalf("unexpected post-migration DM reply: %+v", post)
	}
	var dmChatID, dmSess, dmKind string
	if err := f.a.Store.DB.QueryRow(`SELECT r.chat_id, r.session_id, s.kind FROM runs r JOIN sessions s ON s.id=r.session_id JOIN channel_deliveries d ON d.run_id=r.id WHERE d.message_id='post-mig-dm' AND d.part='answer'`).Scan(&dmChatID, &dmSess, &dmKind); err != nil {
		t.Fatal(err)
	}
	if dmChatID == legacyChatID || dmSess == legacyMainSessID || dmKind != "topic" {
		t.Fatalf("post-migration DM should cut over to a Topic on canonical main Chat: chat=%q sess=%q kind=%q (legacy chat=%q sess=%q)", dmChatID, dmSess, dmKind, legacyChatID, legacyMainSessID)
	}
	// Legacy channel chat remains intact and readable.
	var legacyView model.ChatView
	f.request("GET", "/chats/"+legacyChatID, nil, 200, &legacyView)
	if legacyView.Chat.ID != legacyChatID {
		t.Fatalf("legacy channel chat should remain readable: %+v", legacyView.Chat)
	}

	// Subsequent DM reuses the new continuous DM Topic on canonical main Chat.
	feishu.event(sock, appID, "post-mig-dm-2", "oc_legacy_dm", "ou_legacy", "p2p", "user", "followup dm")
	if post := feishu.nextPost(); post.parent != "post-mig-dm-2" {
		t.Fatalf("unexpected post-migration DM followup reply: %+v", post)
	}
	var dmSess2 string
	if err := f.a.Store.DB.QueryRow(`SELECT r.session_id FROM runs r JOIN channel_deliveries d ON d.run_id=r.id WHERE d.message_id='post-mig-dm-2' AND d.part='answer'`).Scan(&dmSess2); err != nil {
		t.Fatal(err)
	}
	if dmSess2 != dmSess {
		t.Fatalf("followup DM should reuse the new continuous DM Topic: got %q want %q", dmSess2, dmSess)
	}
}

func TestFeishuGroupQuoteContextThreadHistoryAndMentions(t *testing.T) {
	const appID, secret = "cli_ctx_bot", "secret-ctx-bot"
	feishu := newFeishuFixture(t, nil)
	f := newFixture(t)
	agent := f.agent("codex")

	var historyTurn atomic.Int32
	var seenThreadContainer atomic.Bool
	feishu.mu.Lock()
	feishu.getMessageHook = func(r *http.Request, w http.ResponseWriter) bool {
		switch {
		case r.URL.Path == "/open-apis/im/v1/messages/om_bob_q":
			_, _ = fmt.Fprint(w, `{"code":0,"data":{"items":[{"message_id":"om_bob_q","chat_id":"oc_ctx_grp","msg_type":"text","create_time":"1000","sender":{"id":"ou_bob","id_type":"open_id","sender_type":"user"},"body":{"content":"{\"text\":\"这周发布计划改到周四下午三点了吗？\"}"}}]}}`)
			return true
		case r.URL.Path == "/open-apis/im/v1/messages/om_dm_old":
			_, _ = fmt.Fprint(w, `{"code":0,"data":{"items":[{"message_id":"om_dm_old","chat_id":"oc_ctx_dm","msg_type":"text","create_time":"1000","sender":{"id":"ou_first","id_type":"open_id","sender_type":"user"},"body":{"content":"{\"text\":\"上次讨论的方案 A 预算为 5 万\"}"}}]}}`)
			return true
		case r.URL.Path == "/open-apis/im/v1/messages/om_thread_root":
			_, _ = fmt.Fprint(w, `{"code":0,"data":{"items":[{"message_id":"om_thread_root","chat_id":"oc_ctx_grp","msg_type":"text","create_time":"2000","sender":{"id":"ou_bob","id_type":"open_id","sender_type":"user"},"body":{"content":"{\"text\":\"订单服务出现 502，大家一起排查\"}"}}]}}`)
			return true
		case r.URL.Path == "/open-apis/im/v1/messages/om_thread_mid":
			_, _ = fmt.Fprint(w, `{"code":0,"data":{"items":[{"message_id":"om_thread_mid","chat_id":"oc_ctx_grp","msg_type":"text","create_time":"2100","sender":{"id":"ou_alice","id_type":"open_id","sender_type":"user"},"body":{"content":"{\"text\":\"日志里看到 Redis 连接池打满了\"}"}}]}}`)
			return true
		case r.URL.Path == "/open-apis/im/v1/messages":
			if r.URL.Query().Get("container_id_type") == "thread" && r.URL.Query().Get("container_id") == "omt_inc_1" {
				seenThreadContainer.Store(true)
				_, _ = fmt.Fprint(w, `{"code":0,"data":{"items":[
					{"message_id":"om_thread_ask","msg_type":"text","create_time":"2200","sender":{"id":"ou_first","sender_type":"user"},"body":{"content":"{\"text\":\"@_user_1 总结下原因\"}"}},
					{"message_id":"om_thread_mid","msg_type":"text","create_time":"2100","sender":{"id":"ou_alice","sender_type":"user"},"body":{"content":"{\"text\":\"日志里看到 Redis 连接池打满了\"}"}},
					{"message_id":"om_thread_extra","msg_type":"text","create_time":"2050","sender":{"id":"ou_chat_member","sender_type":"user"},"body":{"content":"{\"text\":\"网关超时从 15:02 开始\"}"}}
				]}}`)
				return true
			}
			if historyTurn.Load() >= 2 {
				_, _ = fmt.Fprint(w, `{"code":0,"data":{"items":[
					{"message_id":"om_turn2_other","msg_type":"text","create_time":"1600","sender":{"id":"ou_bob","sender_type":"user"},"body":{"content":"{\"text\":\"顺便确认下回滚脚本准备好了吗？\"}"}}
				]}}`)
				return true
			}
			_, _ = fmt.Fprint(w, `{"code":0,"data":{"items":[
				{"message_id":"om_bare_quote","msg_type":"text","create_time":"1500","sender":{"id":"ou_first","sender_type":"user"},"body":{"content":"{\"text\":\"@_user_1\"}"}},
				{"message_id":"om_deleted","msg_type":"text","create_time":"1400","deleted":true,"sender":{"id":"ou_alice","sender_type":"user"},"body":{"content":"{\"text\":\"不该出现的撤回消息\"}"}},
				{"message_id":"om_card_hist","msg_type":"interactive","create_time":"1300","sender":{"id":"cli_ctx_bot","sender_type":"app"},"body":{"content":"{\"schema\":\"2.0\",\"body\":{\"elements\":[{\"tag\":\"markdown\",\"content\":\"上周评审纪要已归档\"}]}}"}},
				{"message_id":"om_post_hist","msg_type":"post","create_time":"1200","sender":{"id":"ou_alice","sender_type":"user"},"body":{"content":"{\"zh_cn\":{\"title\":\"测试进度\",\"content\":[[{\"tag\":\"text\",\"text\":\"自动化用例全部通过\"}]]}}"}},
				{"message_id":"om_bob_q","msg_type":"text","create_time":"1000","sender":{"id":"ou_bob","sender_type":"user"},"body":{"content":"{\"text\":\"这周发布计划改到周四下午三点了吗？\"}"}}
			]}}`)
			return true
		}
		return false
	}
	feishu.mu.Unlock()

	var view model.ChannelView
	f.request("POST", "/channels/feishu/bots", model.FeishuBotCreateInput{
		AppID:       appID,
		AppSecret:   secret,
		DisplayName: "项目助手",
		AgentID:     agent.ID,
		Settings: &model.FeishuBotSettings{
			DMAccess:         "admin",
			DMMode:           "continuous",
			GroupEnabled:     true,
			GroupAccess:      "any",
			GroupMention:     "at_only",
			GroupReplyTarget: "main",
			ReplyStyle:       "text",
			Admins:           []string{"ou_first"},
			Advanced: model.FeishuBotAdvanced{
				SenderTag:    true,
				HistoryLimit: 10,
			},
		},
	}, 200, &view)
	sock := feishu.nextSocket()
	feishu.waitChannel(f, func(c model.ChannelView) bool { return len(c.Bots) == 1 && c.Bots[0].Connection == "online" })

	botMention := []map[string]any{
		{"key": "@_user_1", "name": "Fixture Bot", "id": map[string]string{"open_id": "ou_bot"}},
	}

	// 1. User quotes another user's message with bare "@Bot" (no extra text) -> must NOT be dropped,
	// must include quoted content, group history (cards + locale post + resolved names), and channel prompt.
	historyTurn.Store(1)
	bareText, _ := json.Marshal(map[string]string{"text": "@_user_1"})
	feishu.rawEvent(sock, appID, "om_bare_quote", "oc_ctx_grp", "ou_first", "group", "user", "text", string(bareText), "om_bob_q", "om_bob_q", "", "1500", botMention)
	post1 := feishu.nextPost()
	if post1.parent != "oc_ctx_grp" {
		t.Fatalf("expected main-chat reply for bare quote trigger, got %+v", post1)
	}

	var run1Input, run1Ctx, run1Prompt, run1Sess string
	if err := f.a.Store.DB.QueryRow(`SELECT r.session_id, json_extract(r.data,'$.input'), COALESCE(json_extract(r.data,'$.channelContext'),''), COALESCE(json_extract(r.data,'$.channelPrompt'),'')
FROM runs r JOIN channel_deliveries d ON d.run_id=r.id WHERE d.message_id='om_bare_quote' AND d.part='answer'`).Scan(&run1Sess, &run1Input, &run1Ctx, &run1Prompt); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(run1Input, "请根据引用或当前上下文回答") {
		t.Fatalf("expected fallback input for bare @Bot quote, got %q", run1Input)
	}
	for _, want := range []string{
		"[发言人: 首条管理员 (ou_first)]",
		"[引用消息]",
		"李鲍勃 (ou_bob): 这周发布计划改到周四下午三点了吗？",
		"[近期群聊消息]",
		"张爱丽 (ou_alice): 测试进度\n自动化用例全部通过",
		"项目助手 (本机器人): 上周评审纪要已归档",
	} {
		if !strings.Contains(run1Ctx, want) {
			t.Fatalf("missing %q in group channelContext:\n%s", want, run1Ctx)
		}
	}
	if strings.Contains(run1Ctx, "不该出现的撤回消息") {
		t.Fatalf("deleted message leaked into channelContext:\n%s", run1Ctx)
	}
	if !strings.Contains(run1Prompt, "自动以机器人身份直接发送到该群聊") {
		t.Fatalf("expected built-in Feishu channel delivery prompt, got %q", run1Prompt)
	}

	// 2. Second turn in the SAME main-chat route mentions both @Bot and @李鲍勃:
	// must stay in the same session, preserve @李鲍勃, and STILL refresh recent group history.
	historyTurn.Store(2)
	bothMentions := []map[string]any{
		{"key": "@_user_1", "name": "Fixture Bot", "id": map[string]string{"open_id": "ou_bot"}},
		{"key": "@_user_2", "name": "李鲍勃", "id": map[string]string{"open_id": "ou_bob"}},
	}
	feishu.groupEvent(sock, appID, "om_turn2", "oc_ctx_grp", "ou_first", "", "@_user_1 帮我回复一下 @_user_2 刚才问的问题", bothMentions)
	_ = feishu.nextPost()
	var run2Input, run2Ctx, run2Sess string
	if err := f.a.Store.DB.QueryRow(`SELECT r.session_id, json_extract(r.data,'$.input'), COALESCE(json_extract(r.data,'$.channelContext'),'')
FROM runs r JOIN channel_deliveries d ON d.run_id=r.id WHERE d.message_id='om_turn2' AND d.part='answer'`).Scan(&run2Sess, &run2Input, &run2Ctx); err != nil {
		t.Fatal(err)
	}
	if run2Sess != run1Sess {
		t.Fatalf("main-chat quote and follow-up split sessions: %q vs %q", run1Sess, run2Sess)
	}
	if run2Input != "帮我回复一下 @李鲍勃 刚才问的问题" {
		t.Fatalf("expected other user @mention preserved, got %q", run2Input)
	}
	if !strings.Contains(run2Ctx, "顺便确认下回滚脚本准备好了吗？") {
		t.Fatalf("follow-up turn did not refresh recent group history:\n%s", run2Ctx)
	}

	// 3. Thread reply with distinct root_id + parent_id + thread_id uses container_id_type=thread.
	threadText, _ := json.Marshal(map[string]string{"text": "@_user_1 总结下原因"})
	feishu.rawEvent(sock, appID, "om_thread_ask", "oc_ctx_grp", "ou_first", "group", "user", "text", string(threadText), "om_thread_root", "om_thread_mid", "omt_inc_1", "2200", botMention)
	_ = feishu.nextPost()
	var threadCtx string
	if err := f.a.Store.DB.QueryRow(`SELECT COALESCE(json_extract(r.data,'$.channelContext'),'')
FROM runs r JOIN channel_deliveries d ON d.run_id=r.id WHERE d.message_id='om_thread_ask' AND d.part='answer'`).Scan(&threadCtx); err != nil {
		t.Fatal(err)
	}
	if !seenThreadContainer.Load() {
		t.Fatal("expected thread history fetch with container_id_type=thread")
	}
	for _, want := range []string{
		"[引用消息]\n张爱丽 (ou_alice): 日志里看到 Redis 连接池打满了",
		"[话题根消息]\n李鲍勃 (ou_bob): 订单服务出现 502，大家一起排查",
		"[近期话题消息]",
		"群成员小周 (ou_chat_member): 网关超时从 15:02 开始",
	} {
		if !strings.Contains(threadCtx, want) {
			t.Fatalf("missing %q in thread channelContext:\n%s", want, threadCtx)
		}
	}

	// 4. DM quote also fetches the quoted message.
	dmQuoteText, _ := json.Marshal(map[string]string{"text": "这个预算还够吗？"})
	feishu.rawEvent(sock, appID, "om_dm_quote", "oc_ctx_dm", "ou_first", "p2p", "user", "text", string(dmQuoteText), "om_dm_old", "om_dm_old", "", "3000", nil)
	_ = feishu.nextPost()
	var dmCtx string
	if err := f.a.Store.DB.QueryRow(`SELECT COALESCE(json_extract(r.data,'$.channelContext'),'')
FROM runs r JOIN channel_deliveries d ON d.run_id=r.id WHERE d.message_id='om_dm_quote' AND d.part='answer'`).Scan(&dmCtx); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(dmCtx, "[引用消息]") || !strings.Contains(dmCtx, "上次讨论的方案 A 预算为 5 万") {
		t.Fatalf("DM quote did not attach quoted content:\n%s", dmCtx)
	}
}

func TestFeishuScopeAutoDiagnosisCacheFallbackAndThreadReceiptRouting(t *testing.T) {
	const appID, secret = "cli_scope_ctx", "secret-scope-ctx"
	feishu := newFeishuFixture(t, nil)
	f := newFixture(t)
	agent := f.agent("codex")

	var denyGroupRead atomic.Bool
	denyGroupRead.Store(true)
	feishu.mu.Lock()
	feishu.getMessageHook = func(r *http.Request, w http.ResponseWriter) bool {
		if denyGroupRead.Load() {
			w.WriteHeader(http.StatusForbidden)
			_, _ = fmt.Fprint(w, `{"code":99991672,"msg":"Access denied. One of the following scopes is required: [im:message, im:message:readonly, im:message.group_msg]"}`)
			return true
		}
		_, _ = fmt.Fprint(w, `{"code":0,"data":{"items":[{"message_id":"om_restored","msg_type":"text","create_time":"100","sender":{"id":"ou_bob","sender_type":"user"},"body":{"content":"{\"text\":\"恢复权限后的群消息\"}"}}]}}`)
		return true
	}
	feishu.replyReceiptHook = func(parent string, inThread bool) (string, string, string) {
		if parent == "om_quote_trigger" && inThread {
			// Simulate Feishu creating a thread rooted at the quote-reply trigger message.
			return "om_bot_thread_reply", "om_quote_trigger", "omt_quote_thread"
		}
		return "om_bot_sent_" + parent, parent, ""
	}
	feishu.mu.Unlock()

	var view model.ChannelView
	f.request("POST", "/channels/feishu/bots", model.FeishuBotCreateInput{
		AppID:     appID,
		AppSecret: secret,
		AgentID:   agent.ID,
		Settings: &model.FeishuBotSettings{
			DMAccess:         "admin",
			DMMode:           "continuous",
			GroupEnabled:     true,
			GroupAccess:      "any",
			GroupMention:     "thread_free",
			GroupReplyTarget: "topic",
			ReplyStyle:       "text",
			Admins:           []string{"ou_first"},
			Advanced: model.FeishuBotAdvanced{
				SenderTag:    true,
				HistoryLimit: 10,
			},
		},
	}, 200, &view)
	sock := feishu.nextSocket()
	feishu.waitChannel(f, func(c model.ChannelView) bool { return len(c.Bots) == 1 && c.Bots[0].Connection == "online" })

	botMention := []map[string]any{
		{"key": "@_user_1", "name": "Fixture Bot", "id": map[string]string{"open_id": "ou_bot"}},
	}

	// 1. Passive WS message (e.g. another user's message observed earlier, not mentioning bot) is cached locally.
	otherRaw, _ := json.Marshal(map[string]string{"text": "请问新版本什么时候发？"})
	feishu.rawEvent(sock, appID, "om_other_cached", "oc_scope_grp", "ou_bob", "group", "user", "text", string(otherRaw), "", "", "", "1000", nil)

	// 2. Quote an UNCACHED message while scopes are missing -> missingScopes auto-updated + honest hint in context.
	askUncached, _ := json.Marshal(map[string]string{"text": "@_user_1 帮我回复这条"})
	feishu.rawEvent(sock, appID, "om_ask_uncached", "oc_scope_grp", "ou_first", "group", "user", "text", string(askUncached), "om_unseen", "om_unseen", "", "1100", botMention)
	_ = feishu.nextPost()

	var uncachedCtx string
	if err := f.a.Store.DB.QueryRow(`SELECT COALESCE(json_extract(r.data,'$.channelContext'),'')
FROM runs r JOIN channel_deliveries d ON d.run_id=r.id WHERE d.message_id='om_ask_uncached' AND d.part='answer'`).Scan(&uncachedCtx); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(uncachedCtx, "[权限提示]") || !strings.Contains(uncachedCtx, "im:message.group_msg") {
		t.Fatalf("expected missing scope hint in channelContext:\n%s", uncachedCtx)
	}
	view = feishu.waitChannel(f, func(c model.ChannelView) bool {
		return len(c.Bots) == 1 && slices.Contains(c.Bots[0].MissingScopes, "im:message.group_msg")
	})
	if !slices.Contains(view.Bots[0].MissingScopes, "im:message:readonly") {
		t.Fatalf("expected im:message:readonly recorded in MissingScopes, got %+v", view.Bots[0].MissingScopes)
	}

	// 3. Quote the locally cached message -> fallback recovers exact quoted content even when API denies scope!
	// Also verify delivery receipt root_id sync allows thread_free follow-up without @Bot in the same Topic.
	askCached, _ := json.Marshal(map[string]string{"text": "@_user_1 帮我回复一下"})
	feishu.rawEvent(sock, appID, "om_quote_trigger", "oc_scope_grp", "ou_first", "group", "user", "text", string(askCached), "om_other_cached", "om_other_cached", "", "1200", botMention)
	_ = feishu.nextPost()

	var cachedCtx, quoteSess string
	if err := f.a.Store.DB.QueryRow(`SELECT r.session_id, COALESCE(json_extract(r.data,'$.channelContext'),'')
FROM runs r JOIN channel_deliveries d ON d.run_id=r.id WHERE d.message_id='om_quote_trigger' AND d.part='answer'`).Scan(&quoteSess, &cachedCtx); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cachedCtx, "[引用消息]") || !strings.Contains(cachedCtx, "请问新版本什么时候发？") {
		t.Fatalf("expected passive cache fallback to recover quoted message:\n%s", cachedCtx)
	}
	// Wait for the delivery receipt transaction (which persists status='sent' and the thread root route) to commit.
	receiptDeadline := time.Now().Add(5 * time.Second)
	for {
		var status string
		if err := f.a.Store.DB.QueryRow(`SELECT status FROM channel_deliveries WHERE message_id='om_quote_trigger' AND part='answer'`).Scan(&status); err == nil && status == "sent" {
			break
		}
		if time.Now().After(receiptDeadline) {
			t.Fatal("timed out waiting for om_quote_trigger delivery receipt to persist")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Follow-up in the thread created on om_quote_trigger WITHOUT @Bot -> thread_free matches receipt.RootID!
	followRaw, _ := json.Marshal(map[string]string{"text": "再补充下灰度计划"})
	feishu.rawEvent(sock, appID, "om_thread_followup", "oc_scope_grp", "ou_first", "group", "user", "text", string(followRaw), "om_quote_trigger", "om_bot_thread_reply", "omt_quote_thread", "1300", nil)
	followPost := feishu.nextPost()
	if followPost.parent != "om_thread_followup" {
		t.Fatalf("expected thread_free follow-up reply, got %+v", followPost)
	}
	var followSess string
	if err := f.a.Store.DB.QueryRow(`SELECT r.session_id FROM runs r JOIN channel_deliveries d ON d.run_id=r.id WHERE d.message_id='om_thread_followup' AND d.part='answer'`).Scan(&followSess); err != nil {
		t.Fatal(err)
	}
	if followSess != quoteSess {
		t.Fatalf("thread_free follow-up did not continue same topic via receipt root_id: %q vs %q", followSess, quoteSess)
	}

	// 4. Once scopes are restored and a group message succeeds, MissingScopes clears automatically.
	denyGroupRead.Store(false)
	feishu.groupEvent(sock, appID, "om_after_scope", "oc_scope_grp", "ou_first", "", "@_user_1 现在能看到历史了吗", botMention)
	_ = feishu.nextPost()
	view = feishu.waitChannel(f, func(c model.ChannelView) bool {
		return len(c.Bots) == 1 && !slices.Contains(c.Bots[0].MissingScopes, "im:message.group_msg") && !slices.Contains(c.Bots[0].MissingScopes, "im:message:readonly")
	})
}

func (f *feishuFixture) nextCardKit() feishuCardKitCall {
	f.t.Helper()
	select {
	case c := <-f.cardKitCalls:
		return c
	case <-time.After(10 * time.Second):
		f.t.Fatal("timed out waiting for Feishu CardKit call")
		return feishuCardKitCall{}
	}
}

func (f *feishuFixture) nextPatch() feishuPatchCall {
	f.t.Helper()
	select {
	case p := <-f.patches:
		return p
	case <-time.After(10 * time.Second):
		f.t.Fatal("timed out waiting for Feishu PATCH card call")
		return feishuPatchCall{}
	}
}

func TestFeishuCardKitStreamingAndThinking(t *testing.T) {
	const appID = "cli_stream_think"
	// Keep initialDelay large during fast-turn checks so slow -race runs don't
	// race into streaming before [thinking] completes, while keeping tick fast.
	restoreTimings := app.SetFeishuStreamTimings(10*time.Second, 40*time.Millisecond, 80*time.Millisecond)
	defer restoreTimings()

	feishu := newFeishuFixture(t, nil)
	f := newFixture(t)
	agent := f.agent("codex")

	var view model.ChannelView
	f.request("POST", "/channels/feishu/bots", model.FeishuBotCreateInput{
		AppID:       appID,
		AppSecret:   "secret-stream",
		DisplayName: "Stream Bot",
		AgentID:     agent.ID,
		Settings: &model.FeishuBotSettings{
			DMAccess: "admin",
			Admins:   []string{"ou_owner"},
		},
	}, 200, &view)
	botID := view.Bots[0].ID
	if view.Bots[0].Settings.ShowThinking {
		t.Fatal("expected ShowThinking to default to false")
	}
	sock := feishu.nextSocket()
	feishu.waitChannel(f, func(c model.ChannelView) bool {
		return len(c.Bots) == 1 && c.Bots[0].Connection == "online"
	})

	// 1. Default ShowThinking=false: [thinking] completes cleanly with no collapsible_panel.
	feishu.event(sock, appID, "om_think_off", "oc_dm_stream", "ou_owner", "p2p", "user", "[thinking]")
	offReply := feishu.nextPost()
	if offReply.parent != "om_think_off" || offReply.msgType != "interactive" {
		t.Fatalf("unexpected reply when ShowThinking=false: %+v", offReply)
	}
	if strings.Contains(offReply.rawContent, `"collapsible_panel"`) {
		t.Fatalf("expected no collapsible_panel when ShowThinking=false, got: %s", offReply.rawContent)
	}
	if !strings.Contains(offReply.rawContent, "Done.") {
		t.Fatalf("expected final answer Done., got: %s", offReply.rawContent)
	}

	// 2. Enable ShowThinking=true and verify fast [thinking] renders a collapsed thinking panel.
	settings := view.Bots[0].Settings
	settings.ShowThinking = true
	settings.GroupEnabled = true
	settings.GroupAccess = "any"
	offVal := false
	settings.ChatOverrides = []model.FeishuChatOverride{{
		ID:           "ov-no-think",
		ChatID:       "oc_grp_no_think",
		ChatName:     "No Think Group",
		Enabled:      true,
		ShowThinking: &offVal,
	}}
	f.request("PUT", "/channels/feishu/bots/"+botID+"/settings", settings, 200, &view)
	if !view.Bots[0].Settings.ShowThinking {
		t.Fatal("ShowThinking did not persist as true")
	}

	feishu.event(sock, appID, "om_think_on", "oc_dm_stream", "ou_owner", "p2p", "user", "[thinking]")
	onReply := feishu.nextPost()
	if !strings.Contains(onReply.rawContent, `"collapsible_panel"`) ||
		!strings.Contains(onReply.rawContent, `"expanded":false`) ||
		!strings.Contains(onReply.rawContent, "已完成，用时") ||
		!strings.Contains(onReply.rawContent, "Confirm the answer.") ||
		!strings.Contains(onReply.rawContent, "Done.") {
		t.Fatalf("expected collapsed thinking panel + final answer, got: %s", onReply.rawContent)
	}

	// 3. Long-running turn with tools: verifies CardKit streaming create -> entity reply -> 300309 auto-renew -> stop -> streaming_mode:false + collapsed PATCH!
	app.SetFeishuStreamTimings(30*time.Millisecond, 40*time.Millisecond, 80*time.Millisecond)
	feishu.expireCardKitOnce.Store(true)
	feishu.event(sock, appID, "om_tool_stream", "oc_dm_stream", "ou_owner", "p2p", "user", "[tool-activity]")

	createCall := feishu.nextCardKit()
	if createCall.method != http.MethodPost || createCall.path != "/open-apis/cardkit/v1/cards" ||
		!strings.Contains(createCall.rawBody, `streaming_mode\":true`) {
		t.Fatalf("expected CardKit create with streaming_mode:true, got %+v", createCall)
	}

	entityPost := feishu.nextPost()
	if entityPost.parent != "om_tool_stream" || !strings.Contains(entityPost.rawContent, `"card_id":"card_`) {
		t.Fatalf("expected interactive card_id entity post, got %+v", entityPost)
	}

	// Wait until at least one CardKit live update hits 300309 and re-enables streaming_mode:true.
	sawRenew := false
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && !sawRenew {
		select {
		case c := <-feishu.cardKitCalls:
			if c.method == http.MethodPatch && strings.HasSuffix(c.path, "/settings") && strings.Contains(c.rawBody, `streaming_mode\":true`) {
				sawRenew = true
			}
		case <-time.After(25 * time.Millisecond):
		}
	}
	if !sawRenew {
		t.Fatal("expected CardKit 300309 to trigger SetCardStreaming(true) renewal")
	}

	// Cancel the in-flight run so terminal settlement closes streaming and collapses the panel.
	var runID string
	if err := f.a.Store.DB.QueryRow(`SELECT run_id FROM channel_deliveries WHERE message_id='om_tool_stream' AND part='answer'`).Scan(&runID); err != nil {
		t.Fatalf("lookup tool stream run: %v", err)
	}
	waitFeishuRunToolCount(t, f, runID, 4)
	f.request("POST", "/runs/"+runID+"/stop", nil, 200, nil)

	finalPatch := feishu.nextPatch()
	for !strings.Contains(finalPatch.rawContent, "已停止，用时") {
		finalPatch = feishu.nextPatch()
	}
	if !strings.Contains(finalPatch.rawContent, `"expanded":false`) ||
		!strings.Contains(finalPatch.rawContent, "4 次工具调用") ||
		!strings.Contains(finalPatch.rawContent, "Review the workspace.") {
		t.Fatalf("unexpected finalized streaming card PATCH: %s", finalPatch.rawContent)
	}
	// Verify streaming_mode:false was also sent to CardKit settings.
	sawClose := false
	closeDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(closeDeadline) && !sawClose {
		select {
		case c := <-feishu.cardKitCalls:
			if c.method == http.MethodPatch && strings.HasSuffix(c.path, "/settings") && strings.Contains(c.rawBody, `streaming_mode\":false`) {
				sawClose = true
			}
		case <-time.After(20 * time.Millisecond):
		}
	}
	if !sawClose {
		t.Fatal("expected CardKit SetCardStreaming(false) on final settlement")
	}

	// 4. Per-group override ShowThinking=false suppresses the panel even when bot default is true.
	botMention := []map[string]any{{"key": "@_user_1", "name": "Stream Bot", "id": map[string]string{"open_id": "ou_bot"}}}
	feishu.groupEvent(sock, appID, "om_grp_override", "oc_grp_no_think", "ou_owner", "", "@_user_1 [thinking]", botMention)
	grpPost := feishu.nextPost()
	if grpPost.parent != "om_grp_override" {
		t.Fatalf("unexpected group reply: %+v", grpPost)
	}
	if strings.Contains(grpPost.rawContent, `"collapsible_panel"`) {
		t.Fatalf("expected group ShowThinking=false override to hide panel, got: %s", grpPost.rawContent)
	}
}

func TestFeishuCardKitScopeMissingFallbackToPatch(t *testing.T) {
	const appID = "cli_stream_fallback"
	restoreTimings := app.SetFeishuStreamTimings(30*time.Millisecond, 40*time.Millisecond, 80*time.Millisecond)
	defer restoreTimings()

	feishu := newFeishuFixture(t, nil)
	feishu.denyCardKitScope.Store(true)
	f := newFixture(t)
	agent := f.agent("codex")

	var view model.ChannelView
	f.request("POST", "/channels/feishu/bots", model.FeishuBotCreateInput{
		AppID:       appID,
		AppSecret:   "secret-fallback",
		DisplayName: "Fallback Bot",
		AgentID:     agent.ID,
		Settings: &model.FeishuBotSettings{
			DMMode:       "continuous",
			ReplyStyle:   "card",
			ShowThinking: true,
			DMAccess:     "admin",
			Admins:       []string{"ou_owner"},
		},
	}, 200, &view)
	sock := feishu.nextSocket()
	feishu.waitChannel(f, func(c model.ChannelView) bool {
		return len(c.Bots) == 1 && c.Bots[0].Connection == "online"
	})

	feishu.event(sock, appID, "om_fallback_stream", "oc_dm_fb", "ou_owner", "p2p", "user", "[tool-activity]")

	// CardKit CreateCard is denied (99991672), so fallback posts a normal Card 2.0 directly.
	fallbackPost := feishu.nextPost()
	if fallbackPost.parent != "om_fallback_stream" || fallbackPost.msgType != "interactive" {
		t.Fatalf("expected fallback interactive card post, got %+v", fallbackPost)
	}
	if strings.Contains(fallbackPost.rawContent, `"card_id"`) || !strings.Contains(fallbackPost.rawContent, `"collapsible_panel"`) {
		t.Fatalf("expected direct Card 2.0 JSON on CardKit fallback, got: %s", fallbackPost.rawContent)
	}

	// Missing cardkit:card:write scope should be recorded automatically on the bot view.
	feishu.waitChannel(f, func(c model.ChannelView) bool {
		return len(c.Bots) == 1 && slices.Contains(c.Bots[0].MissingScopes, "cardkit:card:write")
	})

	// Cancel the run and verify final PATCH collapses the fallback card cleanly.
	var runID string
	if err := f.a.Store.DB.QueryRow(`SELECT run_id FROM channel_deliveries WHERE message_id='om_fallback_stream' AND part='answer'`).Scan(&runID); err != nil {
		t.Fatalf("lookup fallback run: %v", err)
	}
	waitFeishuRunToolCount(t, f, runID, 4)
	f.request("POST", "/runs/"+runID+"/stop", nil, 200, nil)

	finalPatch := feishu.nextPatch()
	for !strings.Contains(finalPatch.rawContent, "已停止，用时") {
		finalPatch = feishu.nextPatch()
	}
	if !strings.Contains(finalPatch.rawContent, `"expanded":false`) || !strings.Contains(finalPatch.rawContent, "4 次工具调用") {
		t.Fatalf("unexpected fallback final PATCH: %s", finalPatch.rawContent)
	}
}

func TestFeishuGroupSessionModesPinnedTopicAndIdleReset(t *testing.T) {
	const appID = "cli_feishu_modes"
	feishu := newFeishuFixture(t, nil)
	f := newFixture(t)
	agentMain := f.agent("codex")
	agentOther := f.agent("codex")

	// Seed an existing Chat + Main + Topic under agentMain, and another Chat + Topic under agentOther.
	mainChat := f.chat(agentMain)
	mainRun := f.send(mainChat.ID, "main", "", "项目主对话初始化")
	f.wait(mainRun.ID, "completed")

	pinnedTopicRun := f.send(mainChat.ID, "topic", "", "Q3 架构改造与飞书插件设计")
	f.wait(pinnedTopicRun.ID, "completed")

	otherChat := f.chat(agentOther)
	otherRun := f.send(otherChat.ID, "main", "", "其他 Agent 对话")
	f.wait(otherRun.ID, "completed")

	var view model.ChannelView
	f.request("POST", "/channels/feishu/bots", model.FeishuBotCreateInput{
		AppID:       appID,
		AppSecret:   "secret-modes",
		DisplayName: "研发助手",
		AgentID:     agentMain.ID,
		Settings: &model.FeishuBotSettings{
			DMMode:              "continuous",
			ReplyStyle:          "text",
			GroupEnabled:        true,
			GroupSessionMode:    "per_group",
			GroupIdleResetHours: 24,
			GroupAccess:         "any",
			GroupMention:        "at_only",
			GroupReplyTarget:    "quote",
			DMAccess:            "admin",
			Admins:              []string{"ou_admin"},
			Advanced: model.FeishuBotAdvanced{
				HistoryLimit:   10,
				SessionMapping: "single_chat_topics",
			},
		},
	}, 200, &view)
	sock := feishu.nextSocket()
	view = feishu.waitChannel(f, func(c model.ChannelView) bool {
		return len(c.Bots) == 1 && c.Bots[0].Connection == "online"
	})
	bot := view.Bots[0]

	// 1. Target picker endpoint must only return sessions belonging to agentMain.
	var targets []model.FeishuLeverTarget
	f.request("GET", "/channels/feishu/bots/"+bot.ID+"/targets", nil, 200, &targets)
	foundPinned := false
	for _, tgt := range targets {
		if tgt.SessionID == otherRun.SessionID {
			t.Fatalf("targets leaked another agent's session: %+v", tgt)
		}
		if tgt.SessionID == pinnedTopicRun.SessionID && tgt.ChatID == pinnedTopicRun.ChatID && tgt.Kind == "topic" {
			foundPinned = true
		}
	}
	if !foundPinned {
		t.Fatalf("expected pinned topic %s in targets, got %+v", pinnedTopicRun.SessionID, targets)
	}

	// 2. Reject pinning a group to another agent's session.
	badSettings := bot.Settings
	badSettings.ChatOverrides = []model.FeishuChatOverride{{
		ID:              "rule-bad",
		ChatID:          "oc_pinned_grp",
		ChatName:        "跨 Agent 群",
		Enabled:         true,
		SessionMode:     "pinned",
		TargetSessionID: otherRun.SessionID,
	}}
	f.request("PUT", "/channels/feishu/bots/"+bot.ID+"/settings", badSettings, 400, nil)

	// 3. Pin oc_pinned_grp to agentMain's existing topic (with per-group HistoryLimit=0 override).
	zeroHist := 0
	goodSettings := bot.Settings
	goodSettings.ChatOverrides = []model.FeishuChatOverride{{
		ID:              "rule-pin",
		ChatID:          "oc_pinned_grp",
		ChatName:        "核心研发群",
		Enabled:         true,
		SessionMode:     "pinned",
		TargetChatID:    pinnedTopicRun.ChatID,
		TargetSessionID: pinnedTopicRun.SessionID,
		HistoryLimit:    &zeroHist,
	}}
	f.request("PUT", "/channels/feishu/bots/"+bot.ID+"/settings", goodSettings, 200, &view)

	botMention := []map[string]any{
		{"key": "@_user_1", "name": "Fixture Bot", "id": map[string]string{"open_id": "ou_bot"}},
	}
	sendGrp := func(msgID, chatID, text, rootID, parentID, threadID string) string {
		raw, _ := json.Marshal(map[string]string{"text": text})
		feishu.rawEvent(sock, appID, msgID, chatID, "ou_admin", "group", "user", "text", string(raw), rootID, parentID, threadID, "1700", botMention)
		post := feishu.nextPost()
		if post.parent != msgID {
			t.Fatalf("expected quote reply on %s, got %+v", msgID, post)
		}
		var sessID string
		if err := f.a.Store.DB.QueryRow(`SELECT r.session_id FROM runs r JOIN channel_deliveries d ON d.run_id=r.id WHERE d.message_id=? AND d.part='answer'`, msgID).Scan(&sessID); err != nil {
			t.Fatalf("lookup session for %s: %v", msgID, err)
		}
		return sessID
	}

	// 4. Decoupled per_group + quote reply: two main-timeline messages share ONE continuous Lever Topic.
	autoS1 := sendGrp("om_auto_1", "oc_auto_grp", "@_user_1 第一轮讨论", "", "", "")
	autoS2 := sendGrp("om_auto_2", "oc_auto_grp", "@_user_1 第二轮继续", "", "", "")
	if autoS1 == "" || autoS1 != autoS2 {
		t.Fatalf("per_group + quote reply must share one continuous Lever topic: %q vs %q", autoS1, autoS2)
	}

	// 5. Pulling up a Feishu native thread inside a per_group chat branches into a separate Lever Topic.
	branch1 := sendGrp("om_thr_1", "oc_auto_grp", "@_user_1 话题串支线问题", "om_thr_root", "om_thr_root", "omt_auto_branch")
	if branch1 == "" || branch1 == autoS1 {
		t.Fatalf("expected Feishu thread in per_group chat to branch into a new Lever topic, got %q (main=%q)", branch1, autoS1)
	}
	branch2 := sendGrp("om_thr_2", "oc_auto_grp", "@_user_1 话题串内追问", "om_thr_root", "om_thr_1", "omt_auto_branch")
	if branch2 != branch1 {
		t.Fatalf("expected follow-up in same Feishu thread to stay in %q, got %q", branch1, branch2)
	}

	// 6. Idle auto-reset (> 24h) rotates the continuous per_group topic into a fresh Lever Topic.
	oldTime := time.Now().Add(-30 * time.Hour).UTC().Format(time.RFC3339)
	if _, err := f.a.Store.DB.Exec(`UPDATE runs SET data=json_set(data,'$.createdAt',?) WHERE session_id=?`, oldTime, autoS1); err != nil {
		t.Fatalf("backdate runs: %v", err)
	}
	if _, err := f.a.Store.DB.Exec(`UPDATE channel_routes SET updated_at=? WHERE route_kind='session' AND route_key='oc_auto_grp:main'`, oldTime); err != nil {
		t.Fatalf("backdate channel_routes: %v", err)
	}
	autoS3 := sendGrp("om_auto_3", "oc_auto_grp", "@_user_1 隔天的新议题", "", "", "")
	if autoS3 == "" || autoS3 == autoS1 {
		t.Fatalf("expected idle timeout to start a new Lever topic, still got %q", autoS3)
	}
	autoS4 := sendGrp("om_auto_4", "oc_auto_grp", "@_user_1 新议题继续", "", "", "")
	if autoS4 != autoS3 {
		t.Fatalf("expected subsequent message to continue rotated topic %q, got %q", autoS3, autoS4)
	}

	// 7. Pinned Lever topic: immune to idle reset even when backdated 5 days ago!
	fiveDaysAgo := time.Now().Add(-120 * time.Hour).UTC().Format(time.RFC3339)
	if _, err := f.a.Store.DB.Exec(`UPDATE runs SET data=json_set(data,'$.createdAt',?) WHERE session_id=?`, fiveDaysAgo, pinnedTopicRun.SessionID); err != nil {
		t.Fatalf("backdate pinned topic: %v", err)
	}
	pinS1 := sendGrp("om_pin_1", "oc_pinned_grp", "@_user_1 汇报架构改造进展", "", "", "")
	if pinS1 != pinnedTopicRun.SessionID {
		t.Fatalf("expected pinned group main timeline to route into %q, got %q", pinnedTopicRun.SessionID, pinS1)
	}

	// 8. /reset on main timeline of a pinned group refuses cleanly without unbinding.
	resetRaw, _ := json.Marshal(map[string]string{"text": "@_user_1 /reset"})
	feishu.rawEvent(sock, appID, "om_pin_reset", "oc_pinned_grp", "ou_admin", "group", "user", "text", string(resetRaw), "", "", "", "1710", botMention)
	resetReply := feishu.nextPost()
	if !strings.Contains(resetReply.text, "固定绑定") {
		t.Fatalf("expected pinned /reset refusal notice, got %+v", resetReply)
	}
	pinS2 := sendGrp("om_pin_2", "oc_pinned_grp", "@_user_1 确认仍在固定话题", "", "", "")
	if pinS2 != pinnedTopicRun.SessionID {
		t.Fatalf("expected pinned group to remain on %q after /reset, got %q", pinnedTopicRun.SessionID, pinS2)
	}

	// 9. Pulling up a Feishu thread inside a pinned group branches into a new Topic inside the pinned Chat.
	pinBranch := sendGrp("om_pin_thr", "oc_pinned_grp", "@_user_1 顺手讨论支线问题", "om_pin_root", "om_pin_root", "omt_pin_branch")
	if pinBranch == "" || pinBranch == pinnedTopicRun.SessionID {
		t.Fatalf("expected Feishu thread in pinned group to branch, got %q", pinBranch)
	}
	var branchChatID string
	if err := f.a.Store.DB.QueryRow(`SELECT chat_id FROM sessions WHERE id=?`, pinBranch).Scan(&branchChatID); err != nil {
		t.Fatalf("lookup branch chat: %v", err)
	}
	if branchChatID != pinnedTopicRun.ChatID {
		t.Fatalf("expected pinned thread branch to live in pinned chat %q, got %q", pinnedTopicRun.ChatID, branchChatID)
	}

	// 10. Deleting the pinned session causes graceful fallback to a new continuous group topic.
	if _, err := f.a.Store.DB.Exec(`DELETE FROM runs WHERE session_id=?`, pinnedTopicRun.SessionID); err != nil {
		t.Fatalf("delete pinned runs: %v", err)
	}
	if _, err := f.a.Store.DB.Exec(`DELETE FROM sessions WHERE id=?`, pinnedTopicRun.SessionID); err != nil {
		t.Fatalf("delete pinned session: %v", err)
	}
	pinFallback := sendGrp("om_pin_fb", "oc_pinned_grp", "@_user_1 话题删了也要能回复", "", "", "")
	if pinFallback == "" || pinFallback == pinnedTopicRun.SessionID {
		t.Fatalf("expected graceful fallback topic when pinned session deleted, got %q", pinFallback)
	}

	// 11. Switching bot's target agent clears stale pinned target and downgrades to per_group.
	switched := view.Bots[0].Settings
	switched.AgentID = agentOther.ID
	var switchedView model.ChannelView
	f.request("PUT", "/channels/feishu/bots/"+bot.ID+"/settings", switched, 200, &switchedView)
	gotRule := switchedView.Bots[0].Settings.ChatOverrides[0]
	if gotRule.SessionMode != "per_group" || gotRule.TargetSessionID != "" || gotRule.TargetChatID != "" {
		t.Fatalf("expected agent switch to clear stale pinned target, got %+v", gotRule)
	}
}

func TestFeishuBotNameSyncAndChatTitleAlignment(t *testing.T) {
	const appID = "cli_name_sync_bot"
	feishu := newFeishuFixture(t, nil)
	feishu.mu.Lock()
	feishu.botAppName = "老王的助手"
	feishu.mu.Unlock()
	f := newFixture(t)
	agent := f.agent("codex")

	// 1. Binding without custom DisplayName keeps DisplayName empty and tracks live Feishu BotName.
	var view model.ChannelView
	f.request("POST", "/channels/feishu/bots", model.FeishuBotCreateInput{
		AppID:     appID,
		AppSecret: "secret-name-sync",
		Brand:     "feishu",
		AgentID:   agent.ID,
		Settings: &model.FeishuBotSettings{
			DMAccess:   "all",
			DMMode:     "continuous",
			ReplyStyle: "text",
		},
	}, 200, &view)
	bot := view.Bots[0]
	if bot.BotName != "老王的助手" || bot.Settings.DisplayName != "" {
		t.Fatalf("expected live BotName without frozen DisplayName, got botName=%q displayName=%q", bot.BotName, bot.Settings.DisplayName)
	}
	sock := feishu.nextSocket()
	feishu.waitChannel(f, func(c model.ChannelView) bool {
		return len(c.Bots) == 1 && c.Bots[0].Connection == "online"
	})

	// 2. Receive DM so Lever creates the DM Topic on the Agent's canonical user main Chat
	// (canonical main Chat title is NOT overwritten by the bot name, while the DM Topic carries botName).
	feishu.event(sock, appID, "om_sync_dm_1", "oc_sync_dm", "ou_user_sync", "p2p", "user", "你好")
	_ = feishu.nextPost()
	var afterDM model.ChannelView
	f.request("GET", "/channels/feishu", nil, 200, &afterDM)
	chatID := afterDM.Bots[0].ChatID
	dmSessionID := afterDM.Bots[0].DMSessionID
	if chatID == "" || dmSessionID == "" {
		t.Fatalf("expected canonical chat id and dmSessionId after DM, got %+v", afterDM.Bots[0])
	}
	readChat := func(id string) model.Chat {
		var raw string
		if err := f.a.Store.DB.QueryRow(`SELECT data FROM chats WHERE id=?`, id).Scan(&raw); err != nil {
			t.Fatalf("read chat %s: %v", id, err)
		}
		var chat model.Chat
		if err := json.Unmarshal([]byte(raw), &chat); err != nil {
			t.Fatalf("unmarshal chat %s: %v", id, err)
		}
		return chat
	}
	if c := readChat(chatID); c.Source != "user" || c.Title != "New chat" {
		t.Fatalf("canonical main Chat should remain user source and untitled, got source=%q title=%q", c.Source, c.Title)
	}
	var dmSessView model.SessionView
	f.request("GET", "/sessions/"+dmSessionID, nil, 200, &dmSessView)
	if dmSessView.Session.Channel == nil || dmSessView.Session.Channel.BotName != "老王的助手" {
		t.Fatalf("expected DM Topic channel.botName='老王的助手', got %+v", dmSessView.Session.Channel)
	}

	// Also seed a legacy source="channel" chat route to verify legacy channel chat titles still sync.
	legacyChatID := app.ID()
	legacyTS := time.Now().UTC().Format(time.RFC3339Nano)
	legacyChatJSON, _ := json.Marshal(model.Chat{
		ID: legacyChatID, AgentID: agent.ID, Title: "Feishu · 老王的助手", Source: "channel", Channel: "feishu", CreatedAt: legacyTS, UpdatedAt: legacyTS,
	})
	if _, err := f.a.Store.DB.Exec(`INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)`, legacyChatID, agent.ID, string(legacyChatJSON)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.a.Store.DB.Exec(`INSERT OR REPLACE INTO channel_routes(channel,bot_id,route_kind,route_key,chat_id,session_id,updated_at) VALUES(?,?,?,?,?,?,?)`,
		"feishu", bot.ID, "chat", "legacy:"+bot.ID, legacyChatID, "", legacyTS); err != nil {
		t.Fatal(err)
	}

	// 3. Rename bot on Feishu Open Platform and reconnect: Lever syncs BotName and aligns legacy channel chat title without touching canonical main Chat.
	feishu.mu.Lock()
	feishu.botAppName = "研发新助手"
	feishu.mu.Unlock()
	f.request("POST", "/channels/feishu/bots/"+bot.ID+"/reconnect", nil, 200, nil)
	_ = feishu.nextSocket()
	synced := feishu.waitChannel(f, func(c model.ChannelView) bool {
		return len(c.Bots) == 1 && c.Bots[0].Connection == "online" && c.Bots[0].BotName == "研发新助手"
	})
	if synced.Bots[0].Settings.DisplayName != "" {
		t.Fatalf("expected empty DisplayName after Feishu rename, got %q", synced.Bots[0].Settings.DisplayName)
	}
	if got := readChat(chatID).Title; got != "New chat" {
		t.Fatalf("canonical main Chat title must not be overwritten, got %q", got)
	}
	if got := readChat(legacyChatID).Title; got != "Feishu · 研发新助手" {
		t.Fatalf("expected legacy channel chat title 'Feishu · 研发新助手', got %q", got)
	}

	// 4. Custom alias can be set and cleared via credentials endpoint, keeping legacy channel chat title aligned.
	var aliased model.ChannelView
	f.request("PUT", "/channels/feishu/bots/"+bot.ID+"/credentials", model.FeishuBotCredentialsInput{
		AppID:       appID,
		Brand:       "feishu",
		DisplayName: "本地别名",
	}, 200, &aliased)
	if aliased.Bots[0].Settings.DisplayName != "本地别名" || readChat(legacyChatID).Title != "Feishu · 本地别名" {
		t.Fatalf("expected custom alias and aligned legacy chat title, got displayName=%q chatTitle=%q", aliased.Bots[0].Settings.DisplayName, readChat(legacyChatID).Title)
	}

	var cleared model.ChannelView
	f.request("PUT", "/channels/feishu/bots/"+bot.ID+"/credentials", model.FeishuBotCredentialsInput{
		AppID:       appID,
		Brand:       "feishu",
		DisplayName: "",
	}, 200, &cleared)
	if cleared.Bots[0].Settings.DisplayName != "" || cleared.Bots[0].BotName != "研发新助手" || readChat(legacyChatID).Title != "Feishu · 研发新助手" {
		t.Fatalf("expected clearing DisplayName to re-sync to Feishu BotName, got displayName=%q botName=%q chatTitle=%q",
			cleared.Bots[0].Settings.DisplayName, cleared.Bots[0].BotName, readChat(legacyChatID).Title)
	}
}

func TestFeishuOnDemandScopeCheckAndSettingsClear(t *testing.T) {
	const appID, secret = "cli_ondemand_scope", "secret-ondemand-scope"
	feishu := newFeishuFixture(t, nil)
	f := newFixture(t)
	agent := f.agent("codex")

	var listMsgCalls atomic.Int32
	var listMsgErrorMode atomic.Int32 // 0 = 230027, 1 = 99991672 with both readonly + group_msg
	feishu.mu.Lock()
	feishu.getMessageHook = func(r *http.Request, w http.ResponseWriter) bool {
		// Single quoted message lookup (im:message:readonly) succeeds even without im:message.group_msg.
		if r.URL.Path == "/open-apis/im/v1/messages/om_quoted_ok" {
			_, _ = fmt.Fprint(w, `{"code":0,"data":{"items":[{"message_id":"om_quoted_ok","msg_type":"text","create_time":"900","sender":{"id":"ou_bob","sender_name":"李鲍勃","sender_type":"user"},"body":{"content":"{\"text\":\"这是被引用的群消息\"}"}}]}}`)
			return true
		}
		// Group history list (GET /open-apis/im/v1/messages) fails due to missing im:message.group_msg.
		if r.URL.Path == "/open-apis/im/v1/messages" {
			listMsgCalls.Add(1)
			if listMsgErrorMode.Load() == 1 {
				w.WriteHeader(http.StatusForbidden)
				_, _ = fmt.Fprint(w, `{"code":99991672,"msg":"Access denied. One of the following scopes is required: [im:message, im:message:readonly, im:message.group_msg]"}`)
				return true
			}
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprint(w, `{"code":230027,"msg":"Lack of necessary permissions"}`)
			return true
		}
		return false
	}
	feishu.mu.Unlock()

	// Start with group enabled, thread_free + historyLimit=20 (requires im:message.group_msg) and CardKit denied.
	feishu.denyCardKitScope.Store(true)
	var view model.ChannelView
	f.request("POST", "/channels/feishu/bots", model.FeishuBotCreateInput{
		AppID:     appID,
		AppSecret: secret,
		AgentID:   agent.ID,
		Settings: &model.FeishuBotSettings{
			DMAccess:         "admin",
			DMMode:           "continuous",
			ReplyStyle:       "card",
			GroupEnabled:     true,
			GroupAccess:      "any",
			GroupMention:     "thread_free",
			GroupReplyTarget: "quote",
			Admins:           []string{"ou_first"},
			Advanced: model.FeishuBotAdvanced{
				SenderTag:    true,
				HistoryLimit: 20,
			},
		},
	}, 200, &view)
	botID := view.Bots[0].ID
	sock := feishu.nextSocket()
	feishu.waitChannel(f, func(c model.ChannelView) bool { return len(c.Bots) == 1 && c.Bots[0].Connection == "online" })

	// 1. Check scopes reports im:message.group_msg (NOT im:message:readonly on 230027) and cardkit:card:write.
	var checked model.ChannelView
	f.request("POST", "/channels/feishu/bots/"+botID+"/check-scopes", nil, 200, &checked)
	if !slices.Contains(checked.Bots[0].MissingScopes, "im:message.group_msg") ||
		!slices.Contains(checked.Bots[0].MissingScopes, "cardkit:card:write") ||
		slices.Contains(checked.Bots[0].MissingScopes, "im:message:readonly") {
		t.Fatalf("unexpected initial MissingScopes: %+v", checked.Bots[0].MissingScopes)
	}
	if listMsgCalls.Load() != 1 {
		t.Fatalf("expected 1 list-messages probe, got %d", listMsgCalls.Load())
	}

	// 2. Switch to at_only + historyLimit=0 + text reply: stale missing scopes clear immediately,
	// and re-checking scopes skips im/v1/messages and CardKit probes completely!
	settings := checked.Bots[0].Settings
	settings.GroupMention = "at_only"
	settings.Advanced.HistoryLimit = 0
	settings.ReplyStyle = "text"
	var clearedView model.ChannelView
	f.request("PUT", "/channels/feishu/bots/"+botID+"/settings", settings, 200, &clearedView)
	if len(clearedView.Bots[0].MissingScopes) != 0 {
		t.Fatalf("expected stale missing scopes cleared immediately on settings update, got %+v", clearedView.Bots[0].MissingScopes)
	}
	beforeCalls := listMsgCalls.Load()
	var recheckedView model.ChannelView
	f.request("POST", "/channels/feishu/bots/"+botID+"/check-scopes", nil, 200, &recheckedView)
	if len(recheckedView.Bots[0].MissingScopes) != 0 || listMsgCalls.Load() != beforeCalls {
		t.Fatalf("expected no missing scopes and no list-messages probe under at_only+history=0, got scopes=%+v calls=%d->%d",
			recheckedView.Bots[0].MissingScopes, beforeCalls, listMsgCalls.Load())
	}

	// 3. Quoting a message in group under at_only + historyLimit=0 loads quoted content via
	// im:message:readonly without calling ListMessages or recording im:message.group_msg.
	botMention := []map[string]any{
		{"key": "@_user_1", "name": "Fixture Bot", "id": map[string]string{"open_id": "ou_bot"}},
	}
	quoteAsk, _ := json.Marshal(map[string]string{"text": "@_user_1 总结这条引用"})
	feishu.rawEvent(sock, appID, "om_quote_at_only", "oc_ondemand_grp", "ou_first", "group", "user", "text", string(quoteAsk), "om_quoted_ok", "om_quoted_ok", "", "1000", botMention)
	_ = feishu.nextPost()
	var quoteCtx string
	if err := f.a.Store.DB.QueryRow(`SELECT COALESCE(json_extract(r.data,'$.channelContext'),'')
FROM runs r JOIN channel_deliveries d ON d.run_id=r.id WHERE d.message_id='om_quote_at_only' AND d.part='answer'`).Scan(&quoteCtx); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(quoteCtx, "这是被引用的群消息") || strings.Contains(quoteCtx, "[权限提示]") {
		t.Fatalf("expected clean quoted context without permission warning:\n%s", quoteCtx)
	}
	if listMsgCalls.Load() != beforeCalls {
		t.Fatalf("expected ListMessages not called when historyLimit=0, got %d->%d", beforeCalls, listMsgCalls.Load())
	}

	// 4. Enabling a per-group override with historyLimit=10 makes im:message.group_msg required again.
	hist10 := 10
	settings.ChatOverrides = []model.FeishuChatOverride{{
		ID:           "rule-1",
		ChatID:       "oc_ondemand_grp",
		ChatName:     "按需群",
		Enabled:      true,
		HistoryLimit: &hist10,
	}}
	f.request("PUT", "/channels/feishu/bots/"+botID+"/settings", settings, 200, nil)
	var overrideChecked model.ChannelView
	f.request("POST", "/channels/feishu/bots/"+botID+"/check-scopes", nil, 200, &overrideChecked)
	if !slices.Equal(overrideChecked.Bots[0].MissingScopes, []string{"im:message.group_msg"}) {
		t.Fatalf("expected only [im:message.group_msg] when override enables history, got %+v", overrideChecked.Bots[0].MissingScopes)
	}

	// 5. Parallel GetMessage success + ListMessages 99991672 (listing both readonly and group_msg)
	// strips im:message:readonly since GetMessage just proved it is granted.
	listMsgErrorMode.Store(1)
	quoteWithHist, _ := json.Marshal(map[string]string{"text": "@_user_1 结合上下文回答"})
	feishu.rawEvent(sock, appID, "om_quote_with_hist", "oc_ondemand_grp", "ou_first", "group", "user", "text", string(quoteWithHist), "om_quoted_ok", "om_quoted_ok", "", "1100", botMention)
	_ = feishu.nextPost()
	var mixedCtx string
	if err := f.a.Store.DB.QueryRow(`SELECT COALESCE(json_extract(r.data,'$.channelContext'),'')
FROM runs r JOIN channel_deliveries d ON d.run_id=r.id WHERE d.message_id='om_quote_with_hist' AND d.part='answer'`).Scan(&mixedCtx); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(mixedCtx, "这是被引用的群消息") || !strings.Contains(mixedCtx, "im:message.group_msg") || strings.Contains(mixedCtx, "im:message:readonly") {
		t.Fatalf("expected quote content + group_msg-only hint (without readonly):\n%s", mixedCtx)
	}
	var afterMixed model.ChannelView
	f.request("GET", "/channels/feishu", nil, 200, &afterMixed)
	if !slices.Equal(afterMixed.Bots[0].MissingScopes, []string{"im:message.group_msg"}) {
		t.Fatalf("expected only [im:message.group_msg] after GetMessage succeeded, got %+v", afterMixed.Bots[0].MissingScopes)
	}

	// 6. Whitelist mode where all enabled rules override both mention=at_only and historyLimit=0
	// clears im:message.group_msg even if bot defaults are thread_free + historyLimit=20.
	hist0 := 0
	settings.GroupAccess = "whitelist"
	settings.GroupMention = "thread_free"
	settings.Advanced.HistoryLimit = 20
	settings.ChatOverrides = []model.FeishuChatOverride{{
		ID:           "rule-1",
		ChatID:       "oc_ondemand_grp",
		ChatName:     "按需群",
		Enabled:      true,
		GroupMention: "at_only",
		HistoryLimit: &hist0,
	}}
	var whitelistView model.ChannelView
	f.request("PUT", "/channels/feishu/bots/"+botID+"/settings", settings, 200, &whitelistView)
	if len(whitelistView.Bots[0].MissingScopes) != 0 {
		t.Fatalf("expected whitelist with at_only+history=0 overrides to clear MissingScopes, got %+v", whitelistView.Bots[0].MissingScopes)
	}
	beforeWhitelistProbe := listMsgCalls.Load()
	var whitelistChecked model.ChannelView
	f.request("POST", "/channels/feishu/bots/"+botID+"/check-scopes", nil, 200, &whitelistChecked)
	if len(whitelistChecked.Bots[0].MissingScopes) != 0 || listMsgCalls.Load() != beforeWhitelistProbe {
		t.Fatalf("expected whitelist at_only+history=0 check-scopes to stay healthy without probing im/v1/messages, got scopes=%+v", whitelistChecked.Bots[0].MissingScopes)
	}
}

func waitFeishuRunToolCount(t *testing.T, f *fixture, runID string, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var raw string
		if err := f.a.Store.DB.QueryRow(`SELECT data FROM runs WHERE id=?`, runID).Scan(&raw); err == nil {
			var run model.Run
			if json.Unmarshal([]byte(raw), &run) == nil {
				tools := 0
				for _, item := range run.Items {
					if item.Kind == "tool" {
						tools++
					}
				}
				if tools >= want {
					return
				}
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for run %s to record %d tool calls", runID, want)
}
