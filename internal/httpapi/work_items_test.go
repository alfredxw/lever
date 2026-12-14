package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lever/internal/app"
	"lever/internal/cli"
	"lever/internal/model"
)

func TestWorkItemsWithLocalCLIAndUnavailableNotes(t *testing.T) {
	f := newFixture(t)
	if err := f.s.StartLocalCLI(nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := f.s.CloseLocalCLI(ctx); err != nil {
			t.Error(err)
		}
	})
	creator, assignee := f.agent("codex"), f.agent("codex")
	archived := f.agent("codex")
	archived.Archived = true
	f.request("PUT", "/agents/"+archived.ID, archived, 200, nil)
	command := func(args []string, out any) error {
		t.Helper()
		var result, diagnostic bytes.Buffer
		handled, err := cli.Run(args, f.a.Store.Dir, &result, &diagnostic)
		if !handled {
			t.Fatalf("CLI did not handle %q", args)
		}
		if err == nil && out != nil {
			err = json.Unmarshal(result.Bytes(), out)
		}
		return err
	}
	var agents []struct{ ID, Name string }
	if err := command([]string{"agent", "list"}, &agents); err != nil {
		t.Fatal(err)
	}
	listed := map[string]string{}
	for _, agent := range agents {
		listed[agent.ID] = agent.Name
	}
	if len(listed) != 2 || listed[creator.ID] != creator.Name || listed[assignee.ID] != assignee.Name {
		t.Fatalf("unexpected CLI Agent list: %+v", agents)
	}
	if err := command([]string{"work-items", "create", "--agent", archived.ID, "--title", "Archived"}, nil); err == nil {
		t.Fatal("CLI allowed a Work Item for an archived Agent")
	}
	const path = "/tasks/issues"
	flags := []string{"work-items", "create", "--agent", creator.ID, "--title", "Follow up", "--body", "Add a timeout check", "--request-key", "follow-up"}
	var item, replay model.Issue
	if err := command(flags, &item); err != nil {
		t.Fatal(err)
	}
	if item.AssigneeAgentID != creator.ID || item.CreatedByAgentID != creator.ID || item.Done || item.Origin != nil ||
		item.Status != model.IssueStatusTodo || item.BoardStatus != model.IssueBoardStatusTodo {
		t.Fatalf("unexpected CLI item: %+v", item)
	}
	if err := command(flags, &replay); err != nil || replay.ID != item.ID {
		t.Fatalf("creation retry made a different item: %+v, %v", replay, err)
	}
	flags[5] = "Different title"
	if err := command(flags, nil); err == nil {
		t.Fatal("CLI allowed reusing a request key with a different title")
	}
	var overview model.Overview
	f.request("GET", "/overview", nil, 200, &overview)
	if len(overview.Chats) != 0 {
		t.Fatal("creating a Work Item started a Chat")
	}
	library := filepath.Join(f.a.Store.Dir, "notes")
	if err := os.Rename(library, library+"-unavailable"); err != nil {
		t.Fatal(err)
	}
	f.request("GET", "/tasks/notes", nil, 404, nil)
	var location model.TaskLocation
	f.request("GET", "/tasks/locate/"+item.ID, nil, 200, &location)
	if location.Record != model.TaskRecordWorkItem || location.NoteID != "" {
		t.Fatalf("unexpected work item location: %+v", location)
	}
	var dispatchRes model.IssueDispatchResult
	f.request("POST", path+"/"+item.ID+"/dispatch", model.IssueDispatchInput{
		CommandID: app.ID(), AgentID: assignee.ID, Note: "[hang]", Immediate: true,
	}, 200, &dispatchRes)
	run := *dispatchRes.Run
	f.wait(run.ID, "running")
	f.request("PATCH", path+"/"+item.ID, map[string]bool{"done": true}, 409, nil)
	f.request("POST", "/runs/"+run.ID+"/stop", nil, 200, nil)
	f.wait(run.ID, "interrupted")
	f.request("PATCH", path+"/"+item.ID, map[string]bool{"done": true}, 200, nil)
	var items []model.Issue
	f.request("GET", path, nil, 200, &items)
	if len(items) != 1 || !items[0].Done || items[0].AssigneeAgentID != assignee.ID || items[0].CreatedByAgentID != creator.ID {
		t.Fatalf("unexpected work items after completion: %+v", items)
	}
	if items[0].Execution == nil || items[0].Execution.Record != model.TaskRecordWorkItem || items[0].Execution.RunID != run.ID || !items[0].Execution.Done {
		t.Fatalf("unexpected work item execution: %+v", items[0].Execution)
	}
}

func TestAgentWorkItemRetainsOriginRun(t *testing.T) {
	f := newFixture(t)
	agent := f.agent("codex")
	chat := f.chat(agent)
	call := historyCall{Name: "work_item_create", Arguments: map[string]any{
		"title": "Add monitoring", "body": "Cover timeouts", "requestKey": "monitoring",
	}}
	run, results, _ := historyTurn(f, chat.ID, "topic", call, call)
	for _, result := range results {
		if result.Error != "" {
			t.Fatal(result.Error)
		}
	}
	var list []model.Issue
	f.request("GET", "/tasks/issues", nil, 200, &list)
	if len(list) != 1 || list[0].CreatedByAgentID != agent.ID || list[0].AssigneeAgentID != agent.ID || list[0].Done ||
		list[0].Status != model.IssueStatusTodo || list[0].BoardStatus != model.IssueBoardStatusTodo {
		t.Fatalf("unexpected Agent work items: %+v", list)
	}
	if origin := list[0].Origin; origin == nil || origin.ChatID != chat.ID || origin.RunID != run.ID || origin.SessionID != run.SessionID || !origin.Topic {
		t.Fatalf("unexpected origin: %+v", origin)
	}
	// Direct chat can still explicitly request triage plus metadata fields.
	triageCall := historyCall{Name: "work_item_create", Arguments: map[string]any{
		"title": "Optional suggestion", "body": "Confirm first", "priority": "high",
		"project": "lever", "localNote": "Needs sign-off", "status": "triage", "requestKey": "opt-triage",
	}}
	_, triageResults, _ := historyTurn(f, chat.ID, "topic", triageCall)
	if len(triageResults) != 1 || triageResults[0].Error != "" {
		t.Fatalf("explicit triage work_item_create failed: %+v", triageResults)
	}
	f.request("GET", "/tasks/issues", nil, 200, &list)
	var explicitTriage *model.Issue
	for i := range list {
		if list[i].Title == "Optional suggestion" {
			explicitTriage = &list[i]
			break
		}
	}
	if explicitTriage == nil || explicitTriage.Status != model.IssueStatusTriage || explicitTriage.BoardStatus != model.IssueBoardStatusTriage ||
		explicitTriage.Priority != model.WorkItemPriorityHigh || explicitTriage.Project != "lever" || explicitTriage.LocalNote != "Needs sign-off" {
		t.Fatalf("unexpected explicit triage item: %+v", explicitTriage)
	}
	var readOnly model.Run
	f.request("POST", "/messages", model.SendInput{
		CommandID: app.ID(), ChatID: chat.ID, Operation: "topic",
		Text:      `[chat-context] [{"name":"work_item_create","arguments":{"title":"Do not create","requestKey":"read-only"}}]`,
		Selection: &model.Selection{Provider: "codex", Permission: "read_only"},
	}, 200, &readOnly)
	f.wait(readOnly.ID, "completed")
	f.request("GET", "/tasks/issues", nil, 200, &list)
	if len(list) != 2 {
		t.Fatal("a read-only execution created a Work Item")
	}

	// Background automation runs always land proposed work items in triage, even if "status":"todo" is passed.
	plan := f.createAutomation(model.AutomationInput{
		Name:         "Scan follow-ups",
		Prompt:       `[chat-context] [{"name":"work_item_create","arguments":{"title":"Automation proposal","body":"Found in background","status":"todo","requestKey":"auto-prop-1"}}]`,
		DeliveryMode: "propose",
		WorkItem:     new(false),
		Trigger:      model.AutomationTrigger{Kind: "schedule", Schedule: &model.AutomationSchedule{IntervalMinutes: 1440}},
		Destination:  model.AutomationDestination{Mode: "topic", AgentID: agent.ID},
	})
	f.request("POST", "/tasks/automations/"+plan.ID+"/run", map[string]string{"commandId": app.ID()}, 200, nil)
	autoHistory := f.waitAutomationRuns(plan.ID, 1)
	autoRun := f.wait(autoHistory[0].Execution.RunID, "completed")
	f.request("GET", "/tasks/issues", nil, 200, &list)
	var autoProposal *model.Issue
	for i := range list {
		if list[i].Title == "Automation proposal" {
			autoProposal = &list[i]
			break
		}
	}
	if autoProposal == nil || autoProposal.Status != model.IssueStatusTriage || autoProposal.BoardStatus != model.IssueBoardStatusTriage ||
		autoProposal.Origin == nil || autoProposal.Origin.RunID != autoRun.ID {
		t.Fatalf("expected background automation work item in triage, got: %+v", autoProposal)
	}

	// Direct user follow-up inside that automation Topic creates a confirmed To-do work item.
	var followUp model.Run
	f.request("POST", "/messages", model.SendInput{
		CommandID: app.ID(), ChatID: autoRun.ChatID, Operation: "topic", SessionID: autoRun.SessionID,
		Text: `[chat-context] [{"name":"work_item_create","arguments":{"title":"Direct follow-up item","requestKey":"direct-followup-1"}}]`,
	}, 200, &followUp)
	f.wait(followUp.ID, "completed")
	f.request("GET", "/tasks/issues", nil, 200, &list)
	var directFollowUp *model.Issue
	for i := range list {
		if list[i].Title == "Direct follow-up item" {
			directFollowUp = &list[i]
			break
		}
	}
	if directFollowUp == nil || directFollowUp.Status != model.IssueStatusTodo || directFollowUp.BoardStatus != model.IssueBoardStatusTodo {
		t.Fatalf("expected direct user follow-up work item in todo, got: %+v", directFollowUp)
	}
}

func TestWorkItemDispatchUsesDedicatedChatTopicAndOriginReference(t *testing.T) {
	f := newFixture(t)
	owner, other := f.agent("codex"), f.agent("claude")

	// 1. Multiple standalone work items on the same Agent share the unified "works" Chat with separate Topics.
	var firstItem, secondItem, otherItem model.Issue
	f.request("POST", "/tasks/issues", model.IssueCreate{Title: "First board item", Body: "Detail one"}, 200, &firstItem)
	f.request("POST", "/tasks/issues", model.IssueCreate{Title: "Second board item", Body: "Detail two"}, 200, &secondItem)
	f.request("POST", "/tasks/issues", model.IssueCreate{Title: "Other agent item"}, 200, &otherItem)

	var firstRes model.IssueDispatchResult
	f.request("POST", "/tasks/issues/"+firstItem.ID+"/dispatch", model.IssueDispatchInput{
		CommandID: app.ID(), AgentID: owner.ID, Immediate: true,
	}, 200, &firstRes)
	firstRun := *firstRes.Run
	f.wait(firstRun.ID, "completed")

	f.request("POST", "/tasks/queue", model.TaskQueueInput{
		Record: model.TaskRecordWorkItem,
		TaskDispatch: model.TaskDispatch{
			TaskID: secondItem.ID, AgentID: owner.ID, CommandID: app.ID(),
		},
	}, 200, nil)
	secondExec := f.waitForTask(secondItem.ID, "completed")

	var otherRes model.IssueDispatchResult
	f.request("POST", "/tasks/issues/"+otherItem.ID+"/dispatch", model.IssueDispatchInput{
		CommandID: app.ID(), AgentID: other.ID, Immediate: true,
	}, 200, &otherRes)
	otherRun := *otherRes.Run
	f.wait(otherRun.ID, "completed")

	if !secondExec.Topic || secondExec.ChatID != firstRun.ChatID || secondExec.SessionID == firstRun.SessionID {
		t.Fatalf("work items on the same Agent did not share one Chat with distinct Topics: first=%+v second=%+v", firstRun, secondExec)
	}
	if otherRun.ChatID == firstRun.ChatID {
		t.Fatal("different Agents shared a workItem Chat")
	}
	var ownerChat model.ChatView
	f.request("GET", "/chats/"+firstRun.ChatID, nil, 200, &ownerChat)
	if ownerChat.Chat.Source != "works" || ownerChat.Chat.Title != "Works" || ownerChat.Chat.TaskID != "" || len(ownerChat.Sessions) != 2 {
		t.Fatalf("unexpected unified Works Chat: %+v", ownerChat)
	}
	titles := map[string]string{}
	for _, s := range ownerChat.Sessions {
		if s.Kind != "topic" || s.TaskID == "" {
			t.Fatalf("expected task Topic session: %+v", s)
		}
		titles[s.TaskID] = s.Title
	}
	if titles[firstItem.ID] != firstItem.Title || titles[secondItem.ID] != secondItem.Title {
		t.Fatalf("unexpected Topic titles: %+v", titles)
	}

	// 2. Origin-linked work items (from main or topic) do not disturb the origin Chat,
	//    and instead attach a conversation Reference readable via read_chat_context.
	originChat := f.chat(owner)
	mainSeed := f.wait(f.send(originChat.ID, "main", "", "main origin secret context").ID, "completed")
	topicSeed := f.wait(f.send(originChat.ID, "topic", "", "topic origin secret context").ID, "completed")

	var topicOriginItem, mainOriginItem model.Issue
	f.request("POST", "/tasks/issues", model.IssueCreate{
		Title:       "[chat-context]",
		OriginRunID: topicSeed.ID,
	}, 200, &topicOriginItem)
	f.request("POST", "/tasks/issues", model.IssueCreate{
		Title:       "[chat-context]",
		OriginRunID: mainSeed.ID,
	}, 200, &mainOriginItem)

	var beforeOrigin model.ChatView
	f.request("GET", "/chats/"+originChat.ID, nil, 200, &beforeOrigin)

	readPair := func(allowID, denyID string) string {
		calls, err := json.Marshal([]historyCall{
			{Name: "read_chat_context", Arguments: map[string]any{"target": allowID}},
			{Name: "read_chat_context", Arguments: map[string]any{"target": denyID}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return string(calls)
	}

	var topicOriginRes model.IssueDispatchResult
	f.request("POST", "/tasks/issues/"+topicOriginItem.ID+"/dispatch", model.IssueDispatchInput{
		CommandID: app.ID(), AgentID: owner.ID, Note: readPair(topicSeed.SessionID, mainSeed.SessionID), Immediate: true,
	}, 200, &topicOriginRes)
	topicOriginRun := f.wait(topicOriginRes.Run.ID, "completed")

	var mainOriginRes model.IssueDispatchResult
	f.request("POST", "/tasks/issues/"+mainOriginItem.ID+"/dispatch", model.IssueDispatchInput{
		CommandID: app.ID(), AgentID: owner.ID, Note: readPair(mainSeed.SessionID, topicSeed.SessionID), Immediate: true,
	}, 200, &mainOriginRes)
	mainOriginRun := f.wait(mainOriginRes.Run.ID, "completed")

	if topicOriginRun.ChatID != firstRun.ChatID || mainOriginRun.ChatID != firstRun.ChatID {
		t.Fatalf("origin work items should land in the Agent's dedicated workItem Chat, not originChat=%s: topic=%s main=%s",
			originChat.ID, topicOriginRun.ChatID, mainOriginRun.ChatID)
	}
	var afterOrigin model.ChatView
	f.request("GET", "/chats/"+originChat.ID, nil, 200, &afterOrigin)
	if afterOrigin.Chat.UpdatedAt != beforeOrigin.Chat.UpdatedAt || len(afterOrigin.Entries) != len(beforeOrigin.Entries) {
		t.Fatalf("dispatching origin work items disturbed originChat: before=(%s,%d) after=(%s,%d)",
			beforeOrigin.Chat.UpdatedAt, len(beforeOrigin.Entries), afterOrigin.Chat.UpdatedAt, len(afterOrigin.Entries))
	}

	checkOriginRef := func(run model.Run, wantKind, wantSessionID, wantText string) {
		t.Helper()
		if len(run.References) != 1 || run.References[0].Kind != wantKind || run.References[0].ID != wantSessionID || run.References[0].Name == "" {
			t.Fatalf("expected %s reference to %s, got %+v", wantKind, wantSessionID, run.References)
		}
		var receipt struct {
			Input   string
			Results []historyResult
		}
		if err := json.Unmarshal([]byte(strings.TrimPrefix(run.Items[0].Text, "context:")), &receipt); err != nil {
			t.Fatalf("runtime did not return a history receipt: %s", run.Items[0].Text)
		}
		if !strings.Contains(receipt.Input, "lever context read --target") || len(receipt.Results) != 2 {
			t.Fatalf("unexpected receipt: %+v", receipt)
		}
		if len(receipt.Results[0].Body.Messages) == 0 || !strings.Contains(receipt.Results[0].Body.Messages[0].Text, wantText) {
			t.Fatalf("origin reference did not grant access to %q: %+v", wantText, receipt.Results[0])
		}
		if receipt.Results[1].Error == "" {
			t.Fatalf("sibling session in origin Chat was unexpectedly readable: %+v", receipt.Results[1])
		}
	}
	checkOriginRef(topicOriginRun, "topic", topicSeed.SessionID, "topic origin secret context")
	checkOriginRef(mainOriginRun, "chat", mainSeed.SessionID, "main origin secret context")

	// 3. Cross-provider compatibility: dispatching an origin-linked work item to a non-MCP runtime
	//    still succeeds cleanly and omits the MCP-only conversation reference.
	limitedConfig := model.Provider{
		PluginID: "lever.pi", ContributionID: "pi", Type: "pi",
		Name: "Pi no-tools for work items", Command: "pi", Args: []string{"--no-tools"}, Enabled: true,
	}
	f.request("POST", "/providers", limitedConfig, 200, &limitedConfig)
	var catalog model.Catalog
	f.request("GET", "/providers/"+limitedConfig.ID+"/models", nil, 200, &catalog)
	if catalog.Capabilities.MCP {
		t.Fatal("disabled Pi tools advertised MCP")
	}
	limited := f.piAgent()
	limited.ID = ""
	limited.Name = "Limited Pi"
	limited.Profile.Provider = limitedConfig.ID
	f.request("POST", "/agents", limited, 200, &limited)

	var nonMCPItem model.Issue
	f.request("POST", "/tasks/issues", model.IssueCreate{
		Title:       "Non-MCP origin item",
		Body:        "Should run without MCP reference",
		OriginRunID: topicSeed.ID,
	}, 200, &nonMCPItem)
	var nonMCPRes model.IssueDispatchResult
	f.request("POST", "/tasks/issues/"+nonMCPItem.ID+"/dispatch", model.IssueDispatchInput{
		CommandID: app.ID(), AgentID: limited.ID, Immediate: true,
	}, 200, &nonMCPRes)
	nonMCPRun := f.wait(nonMCPRes.Run.ID, "completed")
	if len(nonMCPRun.References) != 0 {
		t.Fatalf("expected non-MCP runtime to omit conversation reference, got %+v", nonMCPRun.References)
	}
}

func TestUserWorkItemsCreateAndUpdate(t *testing.T) {
	f := newFixture(t)
	agent := f.agent("codex")
	other := f.agent("codex")
	archived := f.agent("codex")
	archived.Archived = true
	f.request("PUT", "/agents/"+archived.ID, archived, 200, nil)

	const path = "/tasks/issues"
	f.request("POST", path, model.IssueCreate{Title: "   "}, 400, nil)
	f.request("POST", path, model.IssueCreate{Title: "Bad prio", Priority: "extreme"}, 400, nil)
	f.request("POST", path, model.IssueCreate{Title: "Archived", AssigneeAgentID: archived.ID}, 409, nil)

	var item model.Issue
	f.request("POST", path, model.IssueCreate{
		Title:           "Quick board item",
		Body:            "Created directly from Works",
		Project:         "lever",
		Priority:        model.WorkItemPriorityHigh,
		AssigneeAgentID: agent.ID,
	}, 200, &item)
	if item.ID == "" || item.CreatedByAgentID != "" || item.AssigneeAgentID != agent.ID || item.Project != "lever" || item.Priority != model.WorkItemPriorityHigh || item.Done {
		t.Fatalf("unexpected user work item: %+v", item)
	}

	// Update metadata before dispatch.
	newTitle := "Renamed work item"
	newProject := "desktop"
	newPriority := model.WorkItemPriorityUrgent
	f.request("PATCH", path+"/"+item.ID, model.IssueUpdate{
		Title:           &newTitle,
		Project:         &newProject,
		Priority:        &newPriority,
		AssigneeAgentID: &other.ID,
	}, 200, &item)
	if item.Title != newTitle || item.Project != newProject || item.Priority != newPriority || item.AssigneeAgentID != other.ID {
		t.Fatalf("unexpected updated work item: %+v", item)
	}

	// Empty update is rejected.
	f.request("PATCH", path+"/"+item.ID, model.IssueUpdate{}, 400, nil)

	// Once dispatched, assignee cannot be reassigned directly via PATCH.
	var dispatchRes model.IssueDispatchResult
	f.request("POST", path+"/"+item.ID+"/dispatch", model.IssueDispatchInput{
		CommandID: app.ID(), AgentID: other.ID, Note: "[hang]", Immediate: true,
	}, 200, &dispatchRes)
	run := *dispatchRes.Run
	f.wait(run.ID, "running")
	f.request("PATCH", path+"/"+item.ID, model.IssueUpdate{AssigneeAgentID: &agent.ID}, 409, nil)
	f.request("POST", "/runs/"+run.ID+"/stop", nil, 200, nil)
	f.wait(run.ID, "interrupted")
}
