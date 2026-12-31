package httpapi_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"lever/internal/lanclient"
	"lever/internal/model"
	"lever/internal/multinode"
	"lever/internal/remote"
	p "lever/internal/remoteproto"
)

func TestRemoteTaskAndPeerExposure(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	defer func() { f.s.Remote.Close() }()
	agent := f.agent("codex")
	_ = f.chat(agent)

	rawTicket, err := f.s.Remote.Manage(ctx, remote.Management{Action: "lan_ticket"})
	if err != nil {
		t.Fatal(err)
	}
	ticket := rawTicket.(remote.LANTicketResult)
	scope := ticket.Scope

	var phone multinode.Accounts
	if err := phone.Pair(ctx, ticket.Link, "Phone", "ios"); err != nil {
		t.Fatal(err)
	}
	var lan lanclient.Client
	var dir multinode.MobileDirectory
	dir.Refresh(ctx, phone, &lan)

	manage := func(in remote.Management) {
		t.Helper()
		if _, err := f.s.Remote.Manage(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	manage(remote.Management{Action: "access", Scope: scope, AccessLevel: p.AccessChat})
	manage(remote.Management{Action: "expose_all", Scope: scope, Enabled: false})
	manage(remote.Management{Action: "expose", Scope: scope, AgentID: agent.ID})

	nodeBase := "/api/nodes/" + f.a.Store.DeviceID
	phoneCall := func(method, path string, input any, out any) error {
		t.Helper()
		var body string
		if input != nil {
			b, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			body = string(b)
		}
		raw, _, matched, err := dir.Request(ctx, phone.SpacePath(), method, path, body)
		if !matched {
			t.Fatalf("unmatched peer path: %s", path)
		}
		if err != nil {
			return err
		}
		if out != nil {
			return json.Unmarshal(raw, out)
		}
		return nil
	}
	wait := func(t *testing.T, check func() bool) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if check() {
				return
			}
			time.Sleep(30 * time.Millisecond)
		}
		t.Fatal("timed out waiting for shared state")
	}

	var overviewRaw json.RawMessage
	wait(t, func() bool {
		if err := phoneCall("GET", nodeBase+"/overview", nil, &overviewRaw); err != nil {
			return false
		}
		var ov p.NodeOverview
		return json.Unmarshal(overviewRaw, &ov) == nil && len(ov.Agents) == 1 && ov.Agents[0].ID == agent.ID
	})
	if raw := string(overviewRaw); strings.Contains(raw, "profile-v1") || strings.Contains(raw, f.root) {
		t.Fatal("sensitive host data leaked in peer overview", raw)
	}

	var sharedChatID string
	t.Run("personal phone sends and answers over peer_v1 with idempotent retries", func(t *testing.T) {
		cmdID := p.NewID()
		sendBody := model.SendInput{CommandID: cmdID, AgentID: agent.ID, Operation: "main", Text: "[approval] from phone"}
		var sent p.Receipt
		if err := phoneCall("POST", nodeBase+"/messages", sendBody, &sent); err != nil {
			t.Fatal(err)
		}
		sharedChatID = sent.ChatID

		var dup p.Receipt
		if err := phoneCall("POST", nodeBase+"/messages", sendBody, &dup); err != nil {
			t.Fatal(err)
		}
		if dup.RunID != sent.RunID {
			t.Fatalf("duplicate run: %+v vs %+v", dup, sent)
		}

		var lookedUp p.Receipt
		if err := phoneCall("GET", nodeBase+"/commands/"+cmdID, nil, &lookedUp); err != nil || lookedUp.RunID != sent.RunID {
			t.Fatalf("command lookup mismatch: %+v err=%v", lookedUp, err)
		}

		waitRequest := func(run p.Receipt, status string) model.Request {
			t.Helper()
			var found model.Request
			wait(t, func() bool {
				var cv model.ChatView
				if err := phoneCall("GET", nodeBase+"/chats/"+run.ChatID+"?limit=20&steps=lazy", nil, &cv); err != nil {
					return false
				}
				for _, r := range cv.Requests {
					if r.RunID == run.RunID && r.Status == status {
						found = r
						return true
					}
				}
				return false
			})
			return found
		}

		approval := waitRequest(sent, "pending")
		type peerAnswer struct {
			CommandID string `json:"commandId"`
			model.Answer
		}
		ans := peerAnswer{CommandID: p.NewID(), Answer: model.Answer{Allow: true}}
		for _, o := range approval.Options {
			if o.Allow {
				ans.OptionID = o.ID
				break
			}
		}
		if err := phoneCall("POST", nodeBase+"/requests/"+approval.ID+"/answer", ans, nil); err != nil {
			t.Fatal(err)
		}
		if err := phoneCall("POST", nodeBase+"/requests/"+approval.ID+"/answer", ans, nil); err != nil {
			t.Fatal(err)
		}
		if err := phoneCall("POST", nodeBase+"/requests/"+approval.ID+"/answer", peerAnswer{CommandID: p.NewID(), Answer: model.Answer{Allow: false}}, nil); err == nil {
			t.Fatal("stale answer after approval should be rejected")
		}
		if r := waitRequest(sent, "answered"); r.Answer == nil || !r.Answer.Allow {
			t.Fatal("phone answer did not stick", r)
		}
		var n int
		if err := f.a.Store.DB.QueryRow("SELECT count(*) FROM runs WHERE chat_id=?", sent.ChatID).Scan(&n); err != nil || n != 1 {
			t.Fatal(n, err)
		}

		// An accepted answer unblocks the provider. The main session is still
		// busy until the provider finishes the first turn.
		f.wait(sent.RunID, "completed")
		sendBody2 := model.SendInput{CommandID: p.NewID(), ChatID: sent.ChatID, Operation: "main", Text: "[approval] second"}
		var second p.Receipt
		if err := phoneCall("POST", nodeBase+"/messages", sendBody2, &second); err != nil {
			t.Fatal(err)
		}
		card := waitRequest(second, "pending")
		if err := f.a.Answer(ctx, card.ID, model.Answer{Allow: false}); err != nil {
			t.Fatal(err)
		}
		if err := phoneCall("POST", nodeBase+"/requests/"+card.ID+"/answer", peerAnswer{CommandID: p.NewID(), Answer: ans.Answer}, nil); err == nil {
			t.Fatal("late phone answer after desktop answer should be rejected")
		}
		if r := waitRequest(second, "answered"); r.Answer == nil || r.Answer.Allow {
			t.Fatal("old phone notification replaced the desktop answer", r)
		}
	})

	t.Run("peer cleared state updates Desktop Host DB", func(t *testing.T) {
		var mainSessionID string
		var unreadSeq int64
		wait(t, func() bool {
			var ov p.NodeOverview
			if err := phoneCall("GET", nodeBase+"/overview", nil, &ov); err != nil {
				return false
			}
			for _, conv := range ov.Conversations {
				if conv.ChatID == sharedChatID && conv.UnreadSequence > 0 {
					mainSessionID = conv.ID
					unreadSeq = conv.UnreadSequence
					return true
				}
			}
			return false
		})
		if err := phoneCall("POST", nodeBase+"/sessions/cleared", map[string]any{
			"items": []p.ClearMark{{SessionID: mainSessionID, Sequence: unreadSeq}},
		}, nil); err != nil {
			t.Fatal(err)
		}
		wait(t, func() bool {
			var clearedSeq int64
			err := f.a.Store.DB.QueryRow("SELECT coalesce(json_extract(activity,'$.clearedSequence'),0) FROM sessions WHERE id=?", mainSessionID).Scan(&clearedSeq)
			return err == nil && clearedSeq >= unreadSeq
		})
	})

	t.Run("expose_all includes newly created agents automatically", func(t *testing.T) {
		manage(remote.Management{Action: "expose_all", Scope: scope, Enabled: true})
		fresh := f.agent("codex")
		wait(t, func() bool {
			var ov p.NodeOverview
			if err := phoneCall("GET", nodeBase+"/overview", nil, &ov); err != nil {
				return false
			}
			for _, a := range ov.Agents {
				if a.ID == fresh.ID {
					return true
				}
			}
			return false
		})
		manage(remote.Management{Action: "expose_all", Scope: scope, Enabled: false})
		wait(t, func() bool {
			var ov p.NodeOverview
			if err := phoneCall("GET", nodeBase+"/overview", nil, &ov); err != nil {
				return false
			}
			hasOrig, hasFresh := false, false
			for _, a := range ov.Agents {
				if a.ID == agent.ID {
					hasOrig = true
				}
				if a.ID == fresh.ID {
					hasFresh = true
				}
			}
			return hasOrig && !hasFresh
		})
	})

	manage(remote.Management{Scope: scope, Action: "hide", AgentID: agent.ID})
	wait(t, func() bool {
		var ov p.NodeOverview
		if err := phoneCall("GET", nodeBase+"/overview", nil, &ov); err != nil {
			return false
		}
		return len(ov.Agents) == 0
	})

	manage(remote.Management{Action: "untrust", Scope: scope, ControllerID: phone.Membership.DeviceID})
	if err := phoneCall("GET", nodeBase+"/overview", nil, nil); err == nil {
		t.Fatal("revoked controller accepted")
	}
}
