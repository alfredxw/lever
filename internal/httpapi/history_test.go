package httpapi_test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"

	"lever/internal/model"
	"lever/internal/store"
)

func TestHistoryDefersToolTextUntilRequested(t *testing.T) {
	f := newFixture(t)
	chat := f.chat(f.agent("codex"))
	run := f.wait(f.send(chat.ID, "topic", "", "inspect files").ID, "completed")
	items := []model.Item{
		{ID: "read/文件", Kind: "tool", Title: "Read files", Text: strings.Repeat("build output\n", 300), Status: "completed", ToolAction: model.ToolActionRead,
			ImageFiles: []model.ImageFile{{Path: "image.png"}}},
		{ID: "short", Kind: "tool", Text: "ok", Status: "completed"},
		{ID: "answer", Kind: "text", Text: "Final answer", Status: "completed"},
	}
	setItems := func() {
		t.Helper()
		data, err := json.Marshal(items)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.a.Store.DB.Exec("UPDATE runs SET data=json_set(data,'$.items',json(?)) WHERE id=?", string(data), run.ID); err != nil {
			t.Fatal(err)
		}
	}
	setItems()
	want := slices.Clone(items)
	want[0].Text, want[0].DetailIDs = "", []string{items[0].ID}
	var chatPage model.ChatView
	var info model.SessionView
	var history model.SessionRuns
	query := "?toolOutput=lazy"
	sessionPath := "/sessions/" + run.SessionID
	f.request("GET", "/chats/"+chat.ID+query, nil, 200, &chatPage)
	f.request("GET", sessionPath+query, nil, 200, &info)
	f.request("GET", sessionPath+"/runs"+query, nil, 200, &history)
	for _, result := range []model.Run{chatPage.Runs[0], *info.Root, history.Runs[0]} {
		if !reflect.DeepEqual(result.Items, want) {
			t.Fatal("compact history lost item ordering, metadata or reply text")
		}
	}
	var detail string
	runPath := "/runs/" + run.ID
	f.request("GET", runPath+"/details/"+url.PathEscape(items[0].ID), nil, 200, &detail)
	if detail != items[0].Text {
		t.Fatal("expanded tool output differs from the original")
	}
	f.request("GET", runPath+"/details/answer", nil, 404, nil)
	f.request("GET", "/runs/missing/details/"+url.PathEscape(items[0].ID), nil, 404, nil)
	var full model.Run
	f.request("GET", runPath, nil, 200, &full)
	if !reflect.DeepEqual(full.Items, items) {
		t.Fatal("full run changed after projecting its history")
	}
	// Legacy replies resolve their raw citation markers against tool text.
	items[2].Text = "Source \ue200cite\ue202turn0search0\ue201"
	setItems()
	var legacy model.SessionRuns
	f.request("GET", sessionPath+"/runs"+query, nil, 200, &legacy)
	if !reflect.DeepEqual(legacy.Runs[0].Items, items) {
		t.Fatal("legacy citation sources missing from history")
	}
	items[2].Text = "Final answer"
	items[1].ID = items[0].ID
	setItems()
	var duplicate model.SessionRuns
	f.request("GET", sessionPath+"/runs"+query, nil, 200, &duplicate)
	if !reflect.DeepEqual(duplicate.Runs[0].Items, items) {
		t.Fatal("tool outputs with ambiguous IDs must stay inline")
	}
	items[1].ID = "short"
	items[1].Text = strings.Repeat("live output\n", 300)
	items[1].Status = "running"
	setItems()
	if _, err := f.a.Store.DB.Exec("UPDATE runs SET status='running', data=json_set(data,'$.status','running') WHERE id=?", run.ID); err != nil {
		t.Fatal(err)
	}
	wantLive := slices.Clone(items)
	wantLive[0].Text, wantLive[0].DetailIDs = "", []string{items[0].ID}
	var live model.SessionRuns
	var overview model.Overview
	f.request("GET", sessionPath+"/runs"+query, nil, 200, &live)
	f.request("GET", "/overview?scope=local&toolOutput=lazy", nil, 200, &overview)
	if !reflect.DeepEqual(live.Runs[0].Items, wantLive) {
		t.Fatal("active run must defer finished tool output while keeping running tool output inline")
	}
	if len(overview.Runs) != 1 || !reflect.DeepEqual(overview.Runs[0].Items, wantLive) {
		t.Fatal("compact overview must defer finished tool output on active runs")
	}
}

func TestSessionHistoryCursorAcrossPageSizes(t *testing.T) {
	f := newFixture(t)
	chat := f.chat(f.agent("codex"))
	first := f.wait(f.send(chat.ID, "topic", "", "first").ID, "completed")
	second := f.wait(f.send(chat.ID, "reply", first.SessionID, "second").ID, "completed")
	last := f.wait(f.send(chat.ID, "reply", first.SessionID, "last").ID, "completed")
	path := "/sessions/" + first.SessionID + "/runs"
	var head, tail model.SessionRuns
	f.request("GET", path+"?limit=1", nil, 200, &head)
	if len(head.Runs) != 1 || head.Runs[0].ID != last.ID || head.NextBefore != last.Sequence {
		t.Fatal("first page did not return the exclusive position of its oldest run")
	}
	f.request("GET", fmt.Sprintf("%s?limit=2&before=%d", path, head.NextBefore), nil, 200, &tail)
	if len(tail.Runs) != 2 || tail.Runs[0].ID != second.ID || tail.Runs[1].ID != first.ID || tail.NextBefore != 0 {
		t.Fatal("an exactly full final page must contain every remaining run and end pagination")
	}
}

func TestStreamingToolSnapshotReplacesAndRemovesDetails(t *testing.T) {
	f := newFixture(t)
	chat := f.chat(f.agent("codex"))
	run := f.wait(f.send(chat.ID, "main", "", "tools").ID, "completed")
	tool := model.Item{ID: "read", Kind: "tool", Status: "completed", Text: strings.Repeat("x", 4096)}
	run.Items = []model.Item{tool}
	save := func() {
		t.Helper()
		snapshot := run
		if err := f.a.Store.Write(t.Context(), func(tx *sql.Tx) error { return store.SaveRunSnapshot(tx, &snapshot) }); err != nil {
			t.Fatal(err)
		}
		run = snapshot
	}
	save()
	if run.Items[0].Text != "" || !slices.Equal(run.Items[0].DetailIDs, []string{tool.ID}) {
		t.Fatal("live snapshot retained the tool body")
	}
	db := f.a.Store.DB
	if _, err := db.Exec(`CREATE TEMP TRIGGER forbid_rebinding BEFORE INSERT ON run_tool_outputs
BEGIN SELECT raise(ABORT, 'unchanged tool rebound'); END`); err != nil {
		t.Fatal(err)
	}
	run.Items = append(run.Items, model.Item{ID: "answer", Kind: "text", Text: "more"})
	save()
	if _, err := db.Exec("DROP TRIGGER forbid_rebinding"); err != nil {
		t.Fatal(err)
	}
	path := "/runs/" + run.ID + "/details/read"
	var detail string
	f.request("GET", path, nil, 200, &detail)
	if detail != tool.Text {
		t.Fatal("unmodified reference no longer resolves")
	}
	for _, text := range []string{strings.Repeat("z", 4096), "ok", tool.Text} {
		run.Items[0] = tool
		run.Items[0].Text = text
		save()
		f.request("GET", path, nil, 200, &detail)
		if detail != text {
			t.Fatalf("changed tool: got %d bytes, want %d", len(detail), len(text))
		}
	}
	run.Items[1].Text = "Source \ue200cite\ue202turn0search0\ue201"
	save()
	if run.Items[0].Text != tool.Text || len(run.Items[0].DetailIDs) != 0 {
		t.Fatal("legacy citations need the original inline tool output")
	}
	run.Items = run.Items[:1]
	save()
	run.Items = nil
	save()
	var count int
	if err := db.QueryRow("SELECT count(*) FROM run_tool_outputs WHERE run_id=?", run.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("obsolete tool rows: %d (%v)", count, err)
	}
	f.request("GET", path, nil, 404, nil)
}

func TestHistoryOffloadsToolsStepsAndThroughReveal(t *testing.T) {
	f := newFixture(t)
	chat := f.chat(f.agent("codex"))
	oldest := f.wait(f.send(chat.ID, "topic", "", "oldest topic").ID, "completed")
	f.wait(f.send(chat.ID, "reply", oldest.SessionID, "oldest reply").ID, "completed")
	for i := 0; i < 6; i++ {
		f.wait(f.send(chat.ID, "topic", "", fmt.Sprintf("topic %d", i)).ID, "completed")
	}
	latest := f.wait(f.send(chat.ID, "topic", "", "latest topic").ID, "completed")
	f.wait(f.send(chat.ID, "reply", latest.SessionID, "latest reply").ID, "completed")

	bigTool := strings.Repeat("tool-output-line\n", 200)
	fullItems := []model.Item{
		{ID: "thought-1", Kind: "reasoning", Text: "Checking directory layout.", Status: "completed"},
		{ID: "tool-1", Kind: "tool", Title: "Read files", Text: bigTool, Status: "completed", ToolAction: model.ToolActionRead},
		{ID: "final", Kind: "text", Text: "Summary complete.", Status: "completed"},
	}
	if err := f.a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		run, err := store.Get[model.Run](t.Context(), tx, "SELECT data FROM runs WHERE id=?", latest.ID)
		if err != nil {
			return err
		}
		run.Items = fullItems
		return store.SaveRun(tx, run)
	}); err != nil {
		t.Fatal(err)
	}

	var storedLen int
	if err := f.a.Store.ReadDB().QueryRow("SELECT length(data) FROM runs WHERE id=?", latest.ID).Scan(&storedLen); err != nil {
		t.Fatal(err)
	}
	if storedLen >= len(bigTool) {
		t.Fatalf("expected SaveRun to offload large tool output out of runs.data, got length %d", storedLen)
	}

	var chatPage model.ChatView
	f.request("GET", "/chats/"+chat.ID+"?limit=2&toolOutput=lazy&steps=lazy", nil, 200, &chatPage)
	if len(chatPage.TopicPreviews[latest.SessionID]) == 0 {
		t.Fatal("expected ChatView to include topicPreviews for visible replied topics")
	}
	var projected *model.Run
	for i := range chatPage.Runs {
		if chatPage.Runs[i].ID == latest.ID {
			projected = &chatPage.Runs[i]
		}
	}
	if projected == nil || projected.StepCount != 2 || len(projected.Items) != 1 || projected.Items[0].ID != "final" {
		t.Fatalf("unexpected steps=lazy projection: %+v", projected)
	}

	// The first page may contain only a reply. Its bundled root must still
	// match the standalone session response, including deferred tool steps.
	sessionPath := "/sessions/" + latest.SessionID
	var info model.SessionView
	var history model.SessionRuns
	f.request("GET", sessionPath+"?toolOutput=lazy&steps=lazy", nil, 200, &info)
	f.request("GET", sessionPath+"/runs?limit=1&toolOutput=lazy&steps=lazy&includeSession=1", nil, 200, &history)
	if len(history.Runs) != 1 || history.Runs[0].ID == latest.ID {
		t.Fatal("bundling the session changed the requested history window")
	}
	if info.Root == nil || info.Root.ID != latest.ID || !reflect.DeepEqual(history.SessionView, &info) {
		t.Fatal("bundled session does not match the standalone lazy session")
	}

	var lazyStepsRun, fullRun model.Run
	f.request("GET", "/runs/"+latest.ID+"?toolOutput=lazy", nil, 200, &lazyStepsRun)
	if len(lazyStepsRun.Items) != 3 || lazyStepsRun.Items[1].Text != "" || !slices.Equal(lazyStepsRun.Items[1].DetailIDs, []string{"tool-1"}) {
		t.Fatalf("expected /runs/{id}?toolOutput=lazy to return all items with deferred tool output: %+v", lazyStepsRun.Items)
	}
	f.request("GET", "/runs/"+latest.ID, nil, 200, &fullRun)
	if !reflect.DeepEqual(fullRun.Items, fullItems) {
		t.Fatal("expected /runs/{id} without lazy flag to hydrate full tool output")
	}
	var detail string
	f.request("GET", "/runs/"+latest.ID+"/details/tool-1", nil, 200, &detail)
	if detail != bigTool {
		t.Fatal("LookupRunToolOutput did not return offloaded tool output")
	}

	// Single-roundtrip through= reveal reaches oldest topic despite limit=2.
	var throughPage model.ChatView
	f.request("GET", fmt.Sprintf("/chats/%s?before=%d&limit=2&toolOutput=lazy&steps=lazy&through=%s",
		chat.ID, chatPage.Entries[0].Sequence, oldest.SessionID), nil, 200, &throughPage)
	if !slices.ContainsFunc(throughPage.Entries, func(e model.TimelineEntry) bool { return e.SessionID == oldest.SessionID }) {
		t.Fatal("expected through= query to reach target topic in a single request")
	}
}

func TestAgentTopicsEndpointAggregatesAcrossChatsInCreationOrder(t *testing.T) {
	f := newFixture(t)
	agent := f.agent("codex")
	otherAgent := f.agent("codex")
	chatA := f.chat(agent)
	chatB := f.chat(agent)
	otherChat := f.chat(otherAgent)

	// Interleave main turns, topics across chatA & chatB, and another agent's topic.
	m1 := f.wait(f.send(chatA.ID, "main", "", "chatA main message").ID, "completed")
	f.wait(f.send(chatA.ID, "main", "", "chatA main follow-up").ID, "completed")
	t1 := f.wait(f.send(chatA.ID, "topic", "", "topic one in A").ID, "completed")
	f.wait(f.send(otherChat.ID, "topic", "", "other agent topic").ID, "completed")
	t2 := f.wait(f.send(chatB.ID, "topic", "", "topic two in B").ID, "completed")
	// Add a reply to t1 AFTER t2 was created: ordering must stay by creation time (t1 before t2).
	f.wait(f.send(chatA.ID, "reply", t1.SessionID, "follow-up on t1").ID, "completed")
	t3 := f.wait(f.send(chatA.ID, "topic", "", "topic three in A").ID, "completed")

	var page1 model.AgentTopicsView
	f.request("GET", "/agents/"+agent.ID+"/topics?limit=2&toolOutput=lazy&steps=lazy", nil, 200, &page1)
	if !page1.HasMore {
		t.Fatal("expected hasMore=true on first page of 3 topics with limit=2")
	}
	if len(page1.Entries) != 2 || page1.Entries[0].SessionID != t2.SessionID || page1.Entries[1].SessionID != t3.SessionID {
		t.Fatalf("expected [t2, t3] in creation order, got %+v", page1.Entries)
	}
	if len(page1.Chats) != 2 {
		t.Fatalf("expected 2 distinct chats referenced on page1, got %d", len(page1.Chats))
	}

	var page2 model.AgentTopicsView
	f.request("GET", fmt.Sprintf("/agents/%s/topics?before=%d&limit=2&toolOutput=lazy&steps=lazy", agent.ID, page1.Entries[0].Sequence), nil, 200, &page2)
	if page2.HasMore {
		t.Fatal("expected hasMore=false on oldest page")
	}
	if len(page2.Entries) != 1 || page2.Entries[0].SessionID != t1.SessionID {
		t.Fatalf("expected [t1] on page2, got %+v", page2.Entries)
	}
	if page2.Entries[0].ReplyCount != 1 {
		t.Fatalf("expected replyCount=1 on t1, got %d", page2.Entries[0].ReplyCount)
	}
	if len(page2.TopicPreviews[t1.SessionID]) == 0 {
		t.Fatal("expected topicPreviews populated for replied cross-chat topic t1")
	}

	// Single-roundtrip through= reveal reaches t1 across chats.
	var revealed model.AgentTopicsView
	f.request("GET", fmt.Sprintf("/agents/%s/topics?limit=2&through=%s", agent.ID, t1.SessionID), nil, 200, &revealed)
	if !slices.ContainsFunc(revealed.Entries, func(e model.TimelineEntry) bool { return e.SessionID == t1.SessionID }) {
		t.Fatal("expected through= to include target cross-chat topic t1")
	}

	// includeMain=1 unifies non-empty main sessions into the same creation-ordered timeline with reply counts & previews.
	var unified model.AgentTopicsView
	f.request("GET", "/agents/"+agent.ID+"/topics?limit=10&includeMain=1&toolOutput=lazy&steps=lazy", nil, 200, &unified)
	if len(unified.Entries) != 4 || unified.Entries[0].SessionID != m1.SessionID || unified.Entries[0].Kind != "main" {
		t.Fatalf("expected [m1(main), t1, t2, t3], got %+v", unified.Entries)
	}
	if unified.Entries[0].ReplyCount != 1 || len(unified.TopicPreviews[m1.SessionID]) == 0 {
		t.Fatalf("expected main session replyCount=1 and populated preview, got replyCount=%d preview=%d",
			unified.Entries[0].ReplyCount, len(unified.TopicPreviews[m1.SessionID]))
	}

	// Unknown agent yields 404.
	f.request("GET", "/agents/missing-agent/topics", nil, 404, nil)
}
