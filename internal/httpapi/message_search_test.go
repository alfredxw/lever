package httpapi_test

import (
	"slices"
	"testing"

	"lever/internal/app"
	"lever/internal/model"
)

func TestMessageSearchFiltersChatMessageKinds(t *testing.T) {
	f := newFixture(t)
	owner, other := f.agent("codex"), f.agent("codex")
	chat := f.chat(owner)
	main := f.wait(f.send(chat.ID, "main", "", "kind-needle main").ID, "completed")
	topic := f.wait(f.send(chat.ID, "topic", "", "kind-needle topic").ID, "completed")
	compare := func(text string, status string) []string {
		t.Helper()
		var comparison model.Comparison
		f.request("POST", "/comparisons", model.ComparisonInput{
			CommandID: app.ID(), ChatID: chat.ID, AgentIDs: []string{owner.ID, other.ID}, Text: text,
		}, 200, &comparison)
		var results []model.ComparisonResult
		f.request("GET", "/comparisons/"+comparison.ID, nil, 200, &results)
		ids := []string{}
		for _, result := range results {
			ids = append(ids, f.wait(result.Run.ID, status).ID)
		}
		return ids
	}
	// The other Agent's reply belongs to its own Chat and appears in this Chat's comparison.
	replies := compare("kind-needle compare", "completed")
	search := func(query, kind string) []string {
		t.Helper()
		var matches []model.MessageMatch
		f.request("GET", "/search/messages?query="+query+"&chatId="+chat.ID+"&kind="+kind, nil, 200, &matches)
		ids := []string{}
		for _, match := range matches {
			ids = append(ids, match.RunID)
		}
		slices.Sort(ids)
		return ids
	}
	sorted := func(ids ...string) []string {
		slices.Sort(ids)
		return ids
	}
	for kind, want := range map[string][]string{
		"":           sorted(main.ID, topic.ID, replies[0], replies[1]),
		"main":       {main.ID},
		"topic":      {topic.ID},
		"comparison": sorted(replies...),
	} {
		if got := search("kind-needle", kind); !slices.Equal(got, want) {
			t.Fatalf("kind %q returned %v, want %v", kind, got, want)
		}
	}
	f.request("GET", "/search/messages?query=kind-needle&kind=reply", nil, 400, nil)

	// Every comparison Topic stores the shared prompt; show the prompt once.
	compare("shared-prompt [hang]", "running")
	if got := search("shared-prompt", "comparison"); len(got) != 1 {
		t.Fatalf("expected one shared prompt, got %v", got)
	}
}

func TestMessageSearchReturnsCreatedAtNewestFirst(t *testing.T) {
	f := newFixture(t)
	agent := f.agent("codex")
	chat := f.chat(agent)

	first := f.wait(f.send(chat.ID, "main", "", "chrono-needle oldest").ID, "completed")
	second := f.wait(f.send(chat.ID, "topic", "", "chrono-needle middle").ID, "completed")
	third := f.wait(f.send(chat.ID, "main", "", "chrono-needle newest").ID, "completed")

	var matches []model.MessageMatch
	f.request("GET", "/search/messages?query=chrono-needle", nil, 200, &matches)
	gotIDs := make([]string, len(matches))
	for i, m := range matches {
		if m.CreatedAt == "" {
			t.Fatalf("expected CreatedAt on match %+v", m)
		}
		gotIDs[i] = m.RunID
	}
	wantIDs := []string{third.ID, second.ID, first.ID}
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("message search order = %v, want newest-first %v", gotIDs, wantIDs)
	}
}

func TestConversationFindScopesAndCounts(t *testing.T) {
	f := newFixture(t)
	agent := f.agent("codex")
	chat := f.chat(agent)

	// Main runs with repeated keyword in chronological order.
	main1 := f.wait(f.send(chat.ID, "main", "", "alpha one alpha").ID, "completed")
	main2 := f.wait(f.send(chat.ID, "main", "", "unrelated main turn").ID, "completed")
	// Topic started on Main Chat timeline with 7 replies so reply #1 falls outside the 5-item card preview.
	topicRoot := f.wait(f.send(chat.ID, "topic", "", "topic root alpha").ID, "completed")
	oldTopicReply := f.wait(f.send(chat.ID, "reply", topicRoot.SessionID, "buried-needle old reply").ID, "completed")
	for i := 0; i < 6; i++ {
		f.wait(f.send(chat.ID, "reply", topicRoot.SessionID, "filler reply").ID, "completed")
	}
	latestTopicReply := f.wait(f.send(chat.ID, "reply", topicRoot.SessionID, "recent-preview alpha").ID, "completed")
	main3 := f.wait(f.send(chat.ID, "main", "", "final ALPHA check").ID, "completed")

	// Main Chat find returns main1, topicRoot (card root + recent preview), main3 in chronological order.
	var chatMatches []model.ConversationFindMatch
	f.request("GET", "/search/conversation?chatId="+chat.ID+"&query=alpha", nil, 200, &chatMatches)
	gotIDs := make([]string, len(chatMatches))
	for i, m := range chatMatches {
		gotIDs[i] = m.EntryID
	}
	wantIDs := []string{main1.ID, topicRoot.ID, main3.ID}
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("chat find IDs = %v, want %v (matches=%+v)", gotIDs, wantIDs, chatMatches)
	}
	for _, m := range chatMatches {
		if m.Count < 1 {
			t.Fatalf("expected positive count for %+v", m)
		}
	}

	// A word buried in an older topic reply (outside the 5-item card preview) must NOT match in Main Chat...
	var buriedChat []model.ConversationFindMatch
	f.request("GET", "/search/conversation?chatId="+chat.ID+"&query=buried-needle", nil, 200, &buriedChat)
	if len(buriedChat) != 0 {
		t.Fatalf("expected buried topic reply to not match Main Chat card, got %+v", buriedChat)
	}
	// ...but MUST match when searching inside that Topic's sessionId!
	var buriedTopic []model.ConversationFindMatch
	f.request("GET", "/search/conversation?sessionId="+topicRoot.SessionID+"&query=buried-needle", nil, 200, &buriedTopic)
	if len(buriedTopic) != 1 || buriedTopic[0].EntryID != oldTopicReply.ID {
		t.Fatalf("expected buried reply %s in topic find, got %+v", oldTopicReply.ID, buriedTopic)
	}

	// Topic find must ONLY include runs in that topic, never main1/main3.
	var topicMatches []model.ConversationFindMatch
	f.request("GET", "/search/conversation?sessionId="+topicRoot.SessionID+"&query=alpha", nil, 200, &topicMatches)
	gotTopicIDs := make([]string, len(topicMatches))
	for i, m := range topicMatches {
		gotTopicIDs[i] = m.EntryID
	}
	wantTopicIDs := []string{topicRoot.ID, latestTopicReply.ID}
	if !slices.Equal(gotTopicIDs, wantTopicIDs) {
		t.Fatalf("topic find IDs = %v, want %v", gotTopicIDs, wantTopicIDs)
	}

	// Topic branched from a main turn includes TopicSource with AnchorID pointing to the first topic run.
	var branched model.SessionView
	f.request("POST", "/chats/"+chat.ID+"/topics", map[string]string{"sourceRunId": main2.ID}, 200, &branched)
	branchReply := f.wait(f.send(chat.ID, "reply", branched.Session.ID, "unrelated follow up").ID, "completed")
	var sourceMatches []model.ConversationFindMatch
	f.request("GET", "/search/conversation?sessionId="+branched.Session.ID+"&query=unrelated", nil, 200, &sourceMatches)
	if len(sourceMatches) != 2 || sourceMatches[0].EntryID != main2.ID || sourceMatches[0].AnchorID != branchReply.ID || sourceMatches[1].EntryID != branchReply.ID {
		t.Fatalf("expected source + reply matches, got %+v", sourceMatches)
	}

	// Validation errors and empty query behavior.
	f.request("GET", "/search/conversation?query=alpha", nil, 400, nil)
	f.request("GET", "/search/conversation?chatId="+chat.ID+"&sessionId="+topicRoot.SessionID+"&query=alpha", nil, 400, nil)
	var emptyMatches []model.ConversationFindMatch
	f.request("GET", "/search/conversation?chatId="+chat.ID+"&query=%20%20", nil, 200, &emptyMatches)
	if len(emptyMatches) != 0 {
		t.Fatalf("expected empty query to return 0 matches, got %+v", emptyMatches)
	}
}

func TestMessageSearchMultiWordAndLimitAndNoteFTS(t *testing.T) {
	f := newFixture(t)
	agent := f.agent("codex")
	chat := f.chat(agent)

	r1 := f.wait(f.send(chat.ID, "main", "", "QUIC 协议栈在网络切换后自动重连").ID, "completed")
	r2 := f.wait(f.send(chat.ID, "main", "", "QUIC 协议单独出现").ID, "completed")
	_ = r2

	// Multi-word non-contiguous AND via HTTP API.
	var matches []model.MessageMatch
	f.request("GET", "/search/messages?query=QUIC+%E9%87%8D%E8%BF%9E&limit=5", nil, 200, &matches)
	if len(matches) != 1 || matches[0].RunID != r1.ID {
		t.Fatalf("multi-word search = %+v, want [%s]", matches, r1.ID)
	}

	// Indexed Note search supports multi-word AND + 2-char CJK.
	var note model.TaskNote
	f.request("POST", "/tasks/notes", model.TaskNote{
		ID:       app.ID(),
		Title:    "权限策略记录",
		Project:  "security",
		Markdown: "SearchMessages 需要支持两字中文词与多词检索",
	}, 200, &note)
	notesFound, err := f.a.SearchNotes(t.Context(), "权限 Messages")
	if err != nil || len(notesFound) != 1 || notesFound[0].ID != note.ID {
		t.Fatalf("SearchNotes = (%+v, %v), want [%s]", notesFound, err, note.ID)
	}
	status, err := f.a.Store.VerifySearchIndex(t.Context())
	if err != nil || !status.OK || status.NoteRows < 1 {
		t.Fatalf("VerifySearchIndex = (%+v, %v), want OK with >=1 note row", status, err)
	}
}
