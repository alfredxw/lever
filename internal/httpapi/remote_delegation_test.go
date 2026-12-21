package httpapi_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"lever/internal/model"
	"lever/internal/remote"
	p "lever/internal/remoteproto"
)

func TestCrossDeviceDelegationEndToEnd(t *testing.T) {
	// Workstation A (caller) and Workstation B (remote executor) paired directly over LAN.
	hostA := newFixture(t)
	defer hostA.s.Remote.Close()
	hostB := newFixture(t)
	defer hostB.s.Remote.Close()

	rawTicket, err := hostB.s.Remote.Manage(t.Context(), remote.Management{Action: "lan_ticket"})
	if err != nil {
		t.Fatal(err)
	}
	ticketB := rawTicket.(remote.LANTicketResult)
	scopeB := ticketB.Scope

	if _, err := hostA.s.Remote.Manage(t.Context(), remote.Management{
		Action: "pair",
		Pair:   remote.PairConfig{Link: ticketB.Link, Role: p.Workstation, Name: "MacBook-A"},
	}); err != nil {
		t.Fatal(err)
	}
	scopeA := model.SharedScope{HubID: hostA.a.Store.DeviceID, SpaceID: hostA.a.Store.DeviceID}

	// Configure exposed agents on Host B: workerB (accepts delegations, full_access) and privateB (acceptDelegations=false).
	workerB := hostB.agent("codex")
	workerB.Name = "GPU Builder"
	workerB.Profile.Description = "Runs Linux builds and tests"
	workerB.Profile.Permission = "full_access"
	hostB.request("PUT", "/agents/"+workerB.ID, workerB, 200, &workerB)

	acceptFalse := false
	privateProfile := workerB.Profile
	privateProfile.AcceptDelegations = &acceptFalse
	var privateB model.Agent
	hostB.request("POST", "/agents", model.Agent{Name: "Private B", Profile: privateProfile}, 200, &privateB)

	if _, err := hostA.s.Remote.Manage(t.Context(), remote.Management{
		Action: "expose_all", Scope: scopeA, Enabled: false,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := hostB.s.Remote.Manage(t.Context(), remote.Management{
		Action: "expose_all", Scope: scopeB, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}

	// Configure Lead on Host A with permission="ask" and delegationPolicy="all".
	leadA := hostA.agent("codex")
	leadA.Name = "Lead A"
	leadA.Profile.Permission = "ask"
	leadA.Profile.DelegationPolicy = model.DelegationPolicyAll
	hostA.request("PUT", "/agents/"+leadA.ID, leadA, 200, &leadA)
	chatA := hostA.chat(leadA)

	waitCond := func(msg string, check func() bool) {
		t.Helper()
		deadline := time.Now().Add(12 * time.Second)
		for time.Now().Before(deadline) {
			if check() {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("timed out: " + msg)
	}

	var remoteTargets []model.RemoteAgentTarget
	waitCond("discover workerB from Host A", func() bool {
		hostA.request("GET", "/delegation/remote-targets?chatId="+chatA.ID+"&agentId="+leadA.ID, nil, 200, &remoteTargets)
		for _, rt := range remoteTargets {
			if rt.DeviceID == hostB.a.Store.DeviceID && rt.AgentID == workerB.ID && rt.Online {
				return true
			}
		}
		return false
	})
	for _, rt := range remoteTargets {
		if rt.AgentID == privateB.ID {
			t.Fatalf("privateB (acceptDelegations=false) must not appear in remote targets: %+v", remoteTargets)
		}
	}

	// 1. Verify delegate_targets, reject workspace="inherit", and start cross-device delegation with [approval].
	parentTurn1, r1 := runMCPTurn(hostA, chatA.ID, "main", "",
		mcpCall{Name: "delegate_targets", Arguments: map[string]any{}},
		mcpCall{Name: "delegate_start", Arguments: map[string]any{
			"deviceId": hostB.a.Store.DeviceID, "agentId": workerB.ID,
			"requestKey": "bad-inherit", "workspace": "inherit", "task": "should fail",
		}},
		mcpCall{Name: "delegate_start", Arguments: map[string]any{
			"deviceId": hostB.a.Store.DeviceID, "agentId": workerB.ID,
			"requestKey": "remote-build-1", "task": "[approval] build release artifact",
		}},
	)
	if r1.Results[0].Error != "" {
		t.Fatalf("delegate_targets failed: %s", r1.Results[0].Error)
	}
	var listedTargets struct {
		Targets []struct {
			ID          string `json:"id"`
			DeviceID    string `json:"deviceId"`
			DeviceName  string `json:"deviceName"`
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"targets"`
	}
	if err := json.Unmarshal(r1.Results[0].Body, &listedTargets); err != nil {
		t.Fatalf("parse delegate_targets: %v", err)
	}
	foundWorkerB, foundPrivateB := false, false
	for _, item := range listedTargets.Targets {
		if item.DeviceID == hostB.a.Store.DeviceID && item.ID == workerB.ID && item.Description == "Runs Linux builds and tests" {
			foundWorkerB = true
		}
		if item.ID == privateB.ID {
			foundPrivateB = true
		}
	}
	if !foundWorkerB || foundPrivateB {
		t.Fatalf("unexpected remote delegate_targets result: %+v", listedTargets.Targets)
	}
	if !strings.Contains(r1.Results[1].Error, "workspace='inherit'") {
		t.Fatalf("expected workspace='inherit' rejection for remote target, got %+v", r1.Results[1])
	}
	if r1.Results[2].Error != "" {
		t.Fatalf("remote delegate_start failed: %+v", r1.Results[2])
	}
	var dRemote model.Delegation
	if err := json.Unmarshal(r1.Results[2].Body, &dRemote); err != nil {
		t.Fatal(err)
	}
	if dRemote.DeviceID != hostB.a.Store.DeviceID || dRemote.ChatID == "" || dRemote.RunID == "" {
		t.Fatalf("expected auto-accepted remote delegation with remote chatId/runId, got %+v", dRemote)
	}

	// Verify Host B's child run got capped permission ("ask", NOT "full_access") and remote source metadata.
	remoteRunB := hostB.wait(dRemote.RunID, "waiting_user")
	if remoteRunB.Selection.Permission != "ask" {
		t.Fatalf("expected remote child permission capped to 'ask', got %q", remoteRunB.Selection.Permission)
	}
	var linksB model.ChatDelegations
	hostB.request("GET", "/chats/"+dRemote.ChatID+"/delegations", nil, 200, &linksB)
	sourceB, ok := linksB.Sources[dRemote.SessionID]
	if !ok || sourceB.DeviceID != hostA.a.Store.DeviceID || sourceB.AgentID != leadA.ID {
		t.Fatalf("unexpected remote source on Host B: %+v", linksB)
	}
	if remoteRunB.Quiet || remoteRunB.LocalDelegation {
		t.Fatalf("incoming remote delegation must stay visible on Host B: %+v", remoteRunB)
	}

	// 2. Wait for Host A's follower to bubble Host B's pending approval into ChatDelegations.Outgoing.
	var linksA model.ChatDelegations
	var remoteRowID, remoteReqID string
	waitCond("bubble remote pending request to Host A", func() bool {
		hostA.request("GET", "/chats/"+chatA.ID+"/delegations", nil, 200, &linksA)
		runs := linksA.Outgoing[parentTurn1.ID]
		if len(runs) != 1 || runs[0].Status != "waiting_user" || len(runs[0].RemoteRequests) == 0 {
			return false
		}
		remoteRowID = runs[0].RemoteRowID
		remoteReqID = runs[0].RemoteRequests[0].ID
		return remoteRowID != "" && remoteReqID != ""
	})

	// 3. Approve remote request from Host A -> Host B finishes -> autoWake delivers receipt to Host A!
	hostA.request("POST", "/delegations/remote/"+remoteRowID+"/answer", map[string]any{
		"requestId": remoteReqID,
		"answer":    model.Answer{Allow: true},
	}, 200, nil)
	hostB.wait(dRemote.RunID, "completed")

	var pageA model.ChatView
	var wakeRun *model.Run
	waitCond("autoWake remote delegation receipt on Host A", func() bool {
		hostA.request("GET", "/chats/"+chatA.ID, nil, 200, &pageA)
		for i := range pageA.Runs {
			if len(pageA.Runs[i].DelegationReceipts) > 0 {
				r := pageA.Runs[i]
				wakeRun = &r
				return true
			}
		}
		return false
	})
	hostA.wait(wakeRun.ID, "completed")
	if wakeRun.DelegationReceipts[0].DeviceID != hostB.a.Store.DeviceID ||
		wakeRun.DelegationReceipts[0].AgentName != "GPU Builder" ||
		wakeRun.DelegationReceipts[0].Status != "completed" {
		t.Fatalf("unexpected remote delegation receipt: %+v", wakeRun.DelegationReceipts[0])
	}
	hostA.request("GET", "/chats/"+chatA.ID+"/delegations", nil, 200, &linksA)
	if len(linksA.Outgoing[parentTurn1.ID]) != 1 || linksA.Outgoing[parentTurn1.ID][0].ReceiptCompletedAt == "" {
		t.Fatalf("expected remote delegation receiptCompletedAt after wake completed: %+v", linksA.Outgoing[parentTurn1.ID])
	}

	// 4. Multi-turn delegate_reply continues the same remote chat & session on Host B,
	//    and verifies cross-device depth = 1 (workerB's delegated session has NO delegation tools even with policy="all").
	workerB.Profile.DelegationPolicy = model.DelegationPolicyAll
	hostB.request("PUT", "/agents/"+workerB.ID, workerB, 200, &workerB)
	_, r2 := runMCPTurn(hostA, chatA.ID, "main", "", mcpCall{
		Name: "delegate_reply",
		Arguments: map[string]any{
			"id": dRemote.ID, "requestKey": "remote-round-2", "message": "[chat-context] []", "autoWake": false,
		},
	})
	if r2.Results[0].Error != "" {
		t.Fatalf("remote delegate_reply failed: %+v", r2.Results[0])
	}
	var dRemote2 model.Delegation
	_ = json.Unmarshal(r2.Results[0].Body, &dRemote2)
	if dRemote2.ChatID != dRemote.ChatID || dRemote2.SessionID != dRemote.SessionID || dRemote2.Turn != 2 {
		t.Fatalf("remote delegate_reply did not continue same remote session: %+v vs %+v", dRemote2, dRemote)
	}
	run2B := hostB.wait(dRemote2.RunID, "completed")
	if len(run2B.Items) > 0 && strings.HasPrefix(run2B.Items[0].Text, "context:") {
		var nestedReceipt mcpTurnReceipt
		if err := json.Unmarshal([]byte(strings.TrimPrefix(run2B.Items[0].Text, "context:")), &nestedReceipt); err != nil {
			t.Fatalf("parse nested receipt: %v", err)
		}
		for _, tool := range nestedReceipt.Tools {
			if strings.HasPrefix(tool, "delegate_") {
				t.Fatalf("remote delegated child must enforce depth=1 and expose no delegation tools, got %v", nestedReceipt.Tools)
			}
		}
	}

	// 5. Turning off allow_delegation on Host B stops auto-accept and leaves new delegations pending in Inbox.
	if _, err := hostB.s.Remote.Manage(t.Context(), remote.Management{
		Action: "allow_delegation", Scope: scopeB, Enabled: false,
	}); err != nil {
		t.Fatal(err)
	}
	var bindingsB []remote.Binding
	hostB.request("POST", "/remote", remote.Management{Action: "status"}, 200, &bindingsB)
	if len(bindingsB) != 1 || bindingsB[0].AllowDelegation {
		t.Fatalf("expected allowDelegation=false after toggle, got %+v", bindingsB)
	}
	_, rPending := runMCPTurn(hostA, chatA.ID, "main", "", mcpCall{
		Name: "delegate_start",
		Arguments: map[string]any{
			"deviceId": hostB.a.Store.DeviceID, "agentId": workerB.ID,
			"requestKey": "pending-when-disabled", "task": "needs manual review", "autoWake": false,
		},
	})
	if rPending.Results[0].Error != "" {
		t.Fatalf("delegate_start with allow_delegation=false failed unexpectedly: %+v", rPending.Results[0])
	}
	var dPending model.Delegation
	_ = json.Unmarshal(rPending.Results[0].Body, &dPending)
	if dPending.RunID != "" {
		t.Fatalf("expected delegation to stay pending (not auto-accepted) when allow_delegation=false, got %+v", dPending)
	}
	var inboxB []p.InboxItem
	waitCond("pending delegation visible in Host B inbox", func() bool {
		hostB.request("POST", "/remote", remote.Management{Action: "inbox", Scope: scopeB}, 200, &inboxB)
		for _, item := range inboxB {
			if item.Intent.Delegation != nil && item.Intent.Delegation.DelegationID == dPending.ID && item.Receipt.Status == "pending" {
				return true
			}
		}
		return false
	})
}
