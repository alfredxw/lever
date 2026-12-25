package remote

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"lever/internal/model"
	p "lever/internal/remoteproto"
	"lever/internal/store"
)

func TestPeerHistoryExpandsStepsAndOpaqueToolIDs(t *testing.T) {
	host, actor, _ := setupPeerTestHost(t, p.AccessChat)
	chat := model.Chat{ID: "history-chat", AgentID: "agent-a"}
	session := model.Session{ID: "history-main", ChatID: chat.ID, AgentID: chat.AgentID, Kind: "main"}
	tool := model.Item{ID: "read/进度 50%", Title: "Read", Kind: "tool", Status: "completed", Text: strings.Repeat("result", 128*1024)}
	run := model.Run{ID: "history-run", AgentID: chat.AgentID, ChatID: chat.ID, SessionID: session.ID, Status: "completed",
		Items: []model.Item{tool, {ID: "answer", Kind: "text", Text: "Done", Status: "completed"}}}
	if err := host.App.Store.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", chat.ID, chat.AgentID, store.JSON(chat)); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)", session.ID, chat.ID, session.Kind, store.JSON(session)); err != nil {
			return err
		}
		return store.InsertRun(tx, &run, run.ID, run.ID)
	}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/chats/" + chat.ID, "/sessions/" + session.ID + "/runs"} {
		for _, mode := range []string{"lazy", "collapsed"} {
			var page model.SessionRuns
			body := callPeer(t, host, actor, http.MethodGet, "/peer/v1"+path+"?limit=12&steps="+mode+"&toolOutput=lazy", nil, 200)
			if err := json.Unmarshal(body, &page); err != nil || len(body) >= 4096 || len(page.Runs) != 1 || page.Runs[0].StepCount != 1 || len(page.Runs[0].Items) != 1 || page.Runs[0].Items[0].Text != "Done" {
				t.Fatalf("unexpected %s %s: %d bytes, %+v, %v", mode, path, len(body), page.Runs, err)
			}
		}
	}
	path := "/peer/v1/runs/" + run.ID
	var detail model.Run
	body := callPeer(t, host, actor, http.MethodGet, path+"?toolOutput=lazy", nil, 200)
	if err := json.Unmarshal(body, &detail); err != nil || len(body) >= 4096 || detail.ID != run.ID || len(detail.Items) != 2 || !slices.Equal(detail.Items[0].DetailIDs, []string{tool.ID}) {
		t.Fatal("expanding steps fetched or lost the tool output", err)
	}
	var reqs []model.Request
	body = callPeer(t, host, actor, http.MethodGet, path+"/requests", nil, 200)
	if err := json.Unmarshal(body, &reqs); err != nil || len(reqs) != 0 {
		t.Fatalf("unexpected run requests: %s (%v)", body, err)
	}
	body = callPeer(t, host, actor, http.MethodGet, path+"/details/"+url.PathEscape(tool.ID), nil, 200)
	var text string
	if err := json.Unmarshal(body, &text); err != nil || text != tool.Text {
		t.Fatal("expanded output differs", err)
	}
	callPeer(t, host, actor, http.MethodGet, path+"/details/answer", nil, 404)
	callPeer(t, host, actor, http.MethodGet, "/peer/v1/chats/"+chat.ID+"?limit=41", nil, 400)
}

func TestPeerAgentTopicsLazyStepsAndOverviewRequests(t *testing.T) {
	host, actor, _ := setupPeerTestHost(t, p.AccessChat)
	chat := model.Chat{ID: "topics-chat", AgentID: "agent-a", Source: "user"}
	topic := model.Session{ID: "topics-sess", ChatID: chat.ID, AgentID: chat.AgentID, Kind: "topic", Title: "Topic A"}
	hiddenChat := model.Chat{ID: "hidden-chat", AgentID: "agent-hidden", Source: "user"}
	hiddenSess := model.Session{ID: "hidden-sess", ChatID: hiddenChat.ID, AgentID: hiddenChat.AgentID, Kind: "main"}
	completed := model.Run{
		ID: "run-topic-done", AgentID: chat.AgentID, ChatID: chat.ID, SessionID: topic.ID, Status: "completed",
		Input: "Check build",
		Items: []model.Item{
			{ID: "t1", Kind: "tool", Status: "completed", Text: "ok"},
			{ID: "r1", Kind: "reasoning", Status: "completed", Text: "thought"},
			{ID: "a1", Kind: "text", Status: "completed", Text: "All good"},
		},
	}
	waiting := model.Run{
		ID: "run-topic-wait", AgentID: chat.AgentID, ChatID: chat.ID, SessionID: topic.ID, Status: "waiting_user",
		Input: "Need approval",
	}
	visibleReq := model.Request{ID: "req-visible", RunID: waiting.ID, ChatID: chat.ID, SessionID: topic.ID, Kind: "approval", Status: "pending", Title: "Approve visible"}
	resolvedReq := model.Request{ID: "req-resolved", RunID: completed.ID, ChatID: chat.ID, SessionID: topic.ID, Kind: "approval", Status: "resolved", Title: "Already answered"}
	hiddenReq := model.Request{ID: "req-hidden", RunID: "run-hidden", ChatID: hiddenChat.ID, SessionID: hiddenSess.ID, Kind: "approval", Status: "pending", Title: "Approve hidden"}
	if err := host.App.Store.Write(t.Context(), func(tx *sql.Tx) error {
		for _, c := range []model.Chat{chat, hiddenChat} {
			if _, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", c.ID, c.AgentID, store.JSON(c)); err != nil {
				return err
			}
		}
		for _, s := range []model.Session{topic, hiddenSess} {
			if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)", s.ID, s.ChatID, s.Kind, store.JSON(s)); err != nil {
				return err
			}
		}
		if err := store.InsertRun(tx, &completed, completed.ID, completed.ID); err != nil {
			return err
		}
		if err := store.InsertRun(tx, &waiting, waiting.ID, waiting.ID); err != nil {
			return err
		}
		hiddenRun := model.Run{ID: "run-hidden", AgentID: hiddenChat.AgentID, ChatID: hiddenChat.ID, SessionID: hiddenSess.ID, Status: "waiting_user"}
		if err := store.InsertRun(tx, &hiddenRun, hiddenRun.ID, hiddenRun.ID); err != nil {
			return err
		}
		for _, req := range []model.Request{visibleReq, resolvedReq, hiddenReq} {
			if _, err := tx.Exec("INSERT INTO requests(id,run_id,chat_id,status,data) VALUES(?,?,?,?,?)", req.ID, req.RunID, req.ChatID, req.Status, store.JSON(req)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	var topics model.AgentTopicsView
	raw := callPeer(t, host, actor, http.MethodGet, "/peer/v1/agents/agent-a/topics?limit=12&toolOutput=lazy&steps=lazy", nil, 200)
	if err := json.Unmarshal(raw, &topics); err != nil {
		t.Fatal(err)
	}
	var foundRun *model.Run
	for i := range topics.Runs {
		if topics.Runs[i].ID == completed.ID {
			foundRun = &topics.Runs[i]
		}
	}
	if foundRun == nil || foundRun.StepCount != 2 || len(foundRun.Items) != 1 || foundRun.Items[0].Text != "All good" {
		t.Fatalf("expected agentTopics lazy stepCount=2 preserved, got %+v", foundRun)
	}
	var foundPreview *model.Run
	for i := range topics.TopicPreviews[topic.ID] {
		if topics.TopicPreviews[topic.ID][i].ID == completed.ID {
			foundPreview = &topics.TopicPreviews[topic.ID][i]
		}
	}
	if foundPreview != nil && foundPreview.StepCount != 2 {
		t.Fatalf("expected topicPreview lazy stepCount=2 preserved, got %+v", foundPreview)
	}

	var runReqs []model.Request
	raw = callPeer(t, host, actor, http.MethodGet, "/peer/v1/runs/"+waiting.ID+"/requests", nil, 200)
	if err := json.Unmarshal(raw, &runReqs); err != nil || len(runReqs) != 1 || runReqs[0].ID != visibleReq.ID {
		t.Fatalf("expected 1 pending request on run, got %+v (%v)", runReqs, err)
	}

	var ov p.NodeOverview
	raw = callPeer(t, host, actor, http.MethodGet, "/peer/v1/overview?progress=1", nil, 200)
	if err := json.Unmarshal(raw, &ov); err != nil {
		t.Fatal(err)
	}
	if len(ov.RequestList()) != 1 || ov.RequestList()[0].ID != visibleReq.ID {
		t.Fatalf("expected only visible pending request in overview, got %+v", ov.RequestList())
	}
	if ov.RequestList()[0].NodeID != host.App.Store.DeviceID {
		t.Fatalf("expected request tagged with nodeId %q, got %q", host.App.Store.DeviceID, ov.RequestList()[0].NodeID)
	}

	var reqOnlyOv p.NodeOverview
	raw = callPeer(t, host, actor, http.MethodGet, "/peer/v1/overview?requests=1", nil, 200)
	if err := json.Unmarshal(raw, &reqOnlyOv); err != nil {
		t.Fatal(err)
	}
	if len(reqOnlyOv.RequestList()) != 1 || reqOnlyOv.RequestList()[0].ID != visibleReq.ID || reqOnlyOv.RequestList()[0].NodeID != host.App.Store.DeviceID {
		t.Fatalf("expected tagged pending request on ?requests=1, got %+v", reqOnlyOv.RequestList())
	}
	if reqOnlyOv.Runs != nil {
		t.Fatalf("expected ?requests=1 not to include runs, got %+v", reqOnlyOv.Runs)
	}
	var directory p.NodeOverview
	raw = callPeer(t, host, actor, http.MethodGet, "/peer/v1/overview?requests=1&runs=1", nil, 200)
	if err := json.Unmarshal(raw, &directory); err != nil || len(directory.RunList()) != 1 || directory.RunList()[0].ID != waiting.ID || directory.ActiveRuns != nil {
		t.Fatalf("expected only visible live runs without step counts, got %+v (%v)", directory.RunList(), err)
	}
}

func TestPeerHistoryWindowRunIDsPrunesSupersededRuns(t *testing.T) {
	host, actor, _ := setupPeerTestHost(t, p.AccessChat)
	chat := model.Chat{ID: "prune-chat", AgentID: "agent-a"}
	session := model.Session{ID: "prune-main", ChatID: chat.ID, AgentID: chat.AgentID, Kind: "main"}
	r1 := model.Run{ID: "run-keep", AgentID: chat.AgentID, ChatID: chat.ID, SessionID: session.ID, Status: "completed"}
	r2 := model.Run{ID: "run-superseded", AgentID: chat.AgentID, ChatID: chat.ID, SessionID: session.ID, Status: "completed", Superseded: true}
	if err := host.App.Store.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", chat.ID, chat.AgentID, store.JSON(chat)); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)", session.ID, chat.ID, session.Kind, store.JSON(session)); err != nil {
			return err
		}
		if err := store.InsertRun(tx, &r1, r1.ID, r1.ID); err != nil {
			return err
		}
		return store.InsertRun(tx, &r2, r2.ID, r2.ID)
	}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/chats/" + chat.ID, "/sessions/" + session.ID + "/runs"} {
		// Even when Mobile delta `before=0&after=...` filters out unchanged runs,
		// windowRunIds must still report the live window so clients can
		// deterministically prune superseded/cancelled ghost runs.
		body := callPeer(t, host, actor, http.MethodGet, "/peer/v1"+path+"?limit=15&before=0&after=999999", nil, 200)
		var out struct {
			Runs              []model.Run `json:"runs"`
			WindowRunIDs      []string    `json:"windowRunIds"`
			WindowMinSequence int64       `json:"windowMinSequence"`
		}
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
		if len(out.Runs) != 0 {
			t.Fatalf("%s expected delta-filtered runs to be empty, got %d", path, len(out.Runs))
		}
		if !slices.Equal(out.WindowRunIDs, []string{"run-keep"}) || out.WindowMinSequence <= 0 {
			t.Fatalf("%s expected windowRunIds=[run-keep] with positive windowMinSequence, got ids=%v minSeq=%d", path, out.WindowRunIDs, out.WindowMinSequence)
		}
	}
}

func TestPeerHistoryThroughForwardAfterAndDeltaMutatedRuns(t *testing.T) {
	host, actor, _ := setupPeerTestHost(t, p.AccessChat)
	chat := model.Chat{ID: "page-chat", AgentID: "agent-a"}
	session := model.Session{ID: "page-main", ChatID: chat.ID, AgentID: chat.AgentID, Kind: "main"}
	var inserted []model.Run
	var eventBeforeMutation int64
	if err := host.App.Store.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", chat.ID, chat.AgentID, store.JSON(chat)); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)", session.ID, chat.ID, session.Kind, store.JSON(session)); err != nil {
			return err
		}
		for i := range 6 {
			r := model.Run{
				ID:        "run-" + string(rune('a'+i)),
				AgentID:   chat.AgentID,
				ChatID:    chat.ID,
				SessionID: session.ID,
				Status:    "completed",
				Input:     "turn",
			}
			if err := store.InsertRun(tx, &r, r.ID, r.ID); err != nil {
				return err
			}
			inserted = append(inserted, r)
		}
		if err := store.Event(tx, model.Event{Type: "chats", ChatID: chat.ID}); err != nil {
			return err
		}
		if err := tx.QueryRow("SELECT MAX(sequence) FROM events").Scan(&eventBeforeMutation); err != nil {
			return err
		}
		// Post-completion mutation on older run-b (sequence <= eventBeforeMutation) emits a run event.
		return store.Event(tx, model.Event{Type: "run", ChatID: chat.ID, SessionID: session.ID, RunID: "run-b"})
	}); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{"/chats/" + chat.ID, "/sessions/" + session.ID + "/runs"} {
		// 1. Web `through` pagination reveals older run-b with NextAfter > 0 and does not apply filterRunsAfter.
		body := callPeer(t, host, actor, http.MethodGet, "/peer/v1"+path+"?limit=2&through=run-b", nil, 200)
		var throughOut struct {
			Runs      []model.Run `json:"runs"`
			NextAfter int64       `json:"nextAfter"`
		}
		if err := json.Unmarshal(body, &throughOut); err != nil {
			t.Fatal(err)
		}
		if len(throughOut.Runs) != 2 || throughOut.NextAfter == 0 {
			t.Fatalf("%s through=run-b expected 2 runs and nextAfter>0, got runs=%d nextAfter=%d", path, len(throughOut.Runs), throughOut.NextAfter)
		}

		// 2. Web forward `after` pagination (no `before` param) returns newer runs.
		fwdBody := callPeer(t, host, actor, http.MethodGet, "/peer/v1"+path+"?limit=2&after="+strconv.FormatInt(throughOut.NextAfter, 10), nil, 200)
		var fwdOut struct {
			Runs []model.Run `json:"runs"`
		}
		if err := json.Unmarshal(fwdBody, &fwdOut); err != nil {
			t.Fatal(err)
		}
		if len(fwdOut.Runs) != 2 {
			t.Fatalf("%s forward after expected 2 runs, got %d", path, len(fwdOut.Runs))
		}

		// 3. Mobile delta mode (`before=0&after=...`) retains older completed run-b because
		// a run event for run-b was emitted after eventBeforeMutation.
		deltaAfter := max(eventBeforeMutation, inserted[len(inserted)-1].Sequence)
		if eventBeforeMutation < inserted[len(inserted)-1].Sequence {
			// Ensure our mutation event sequence is strictly greater than deltaAfter.
			if err := host.App.Store.Write(t.Context(), func(tx *sql.Tx) error {
				return store.Event(tx, model.Event{Type: "run", ChatID: chat.ID, SessionID: session.ID, RunID: "run-b"})
			}); err != nil {
				t.Fatal(err)
			}
		}
		deltaBody := callPeer(t, host, actor, http.MethodGet, "/peer/v1"+path+"?limit=15&before=0&after="+strconv.FormatInt(deltaAfter, 10), nil, 200)
		var deltaOut struct {
			Runs         []model.Run `json:"runs"`
			WindowRunIDs []string    `json:"windowRunIds"`
		}
		if err := json.Unmarshal(deltaBody, &deltaOut); err != nil {
			t.Fatal(err)
		}
		if len(deltaOut.Runs) != 1 || deltaOut.Runs[0].ID != "run-b" {
			t.Fatalf("%s delta mode expected mutated older run-b retained, got %+v", path, deltaOut.Runs)
		}
		if len(deltaOut.WindowRunIDs) != 6 {
			t.Fatalf("%s delta mode expected all 6 windowRunIds, got %v", path, deltaOut.WindowRunIDs)
		}
	}
}

func TestPeerRunDiffSummary(t *testing.T) {
	host, actor, _ := setupPeerTestHost(t, p.AccessChat)
	chat := model.Chat{ID: "diff-chat", AgentID: "agent-a"}
	session := model.Session{ID: "diff-main", ChatID: chat.ID, AgentID: chat.AgentID, Kind: "main"}
	runs := []model.Run{
		{
			ID: "run-no-diff", AgentID: chat.AgentID, ChatID: chat.ID, SessionID: session.ID,
			Status: "completed", FinishedAt: "2026-12-14T00:00:01Z",
			Changes: []model.RunChanges{{Root: model.Root{ID: "r1", Path: "/repo"}, Available: true, Files: []model.DiffFile{}}},
		},
		{
			ID: "run-changes-diff", AgentID: chat.AgentID, ChatID: chat.ID, SessionID: session.ID,
			Status: "completed", FinishedAt: "2026-12-14T00:00:02Z",
			Changes: []model.RunChanges{
				{Root: model.Root{ID: "r1", Path: "/repo1"}, Available: true, Files: []model.DiffFile{{Path: "a.go", Additions: 10, Deletions: 3}}},
				{Root: model.Root{ID: "r2", Path: "/repo2"}, Available: true, Files: []model.DiffFile{{Path: "b.go", Additions: 5, Deletions: 2}}},
				{Root: model.Root{ID: "r3", Path: "/repo3"}, Error: "snapshot failed", Files: []model.DiffFile{{Path: "ignored.go", Additions: 99}}},
			},
		},
		{
			ID: "run-native-reported", AgentID: chat.AgentID, ChatID: chat.ID, SessionID: session.ID,
			Status: "completed", FinishedAt: "2026-12-14T00:00:03Z",
			TurnDiff: &model.TurnPatch{
				Root: model.Root{ID: "r1", Path: "/repo1"}, Reported: true,
				Files: []model.DiffFile{{Path: "codex.go", Additions: 7, Deletions: 1}},
			},
			Changes: []model.RunChanges{
				{Root: model.Root{ID: "r1", Path: "/repo1"}, Available: true, Files: []model.DiffFile{{Path: "external.go", Additions: 99, Deletions: 88}}},
			},
		},
		{
			ID: "run-native-unreported", AgentID: chat.AgentID, ChatID: chat.ID, SessionID: session.ID,
			Status: "completed", FinishedAt: "2026-12-14T00:00:04Z",
			TurnDiff: &model.TurnPatch{Root: model.Root{ID: "r1", Path: "/repo1"}, Reported: false},
			Changes: []model.RunChanges{
				{Root: model.Root{ID: "r1", Path: "/repo1"}, Available: true, Files: []model.DiffFile{{Path: "external.go", Additions: 12}}},
			},
		},
		{
			ID: "run-active-native", AgentID: chat.AgentID, ChatID: chat.ID, SessionID: session.ID,
			Status: "running",
			TurnDiff: &model.TurnPatch{
				Root: model.Root{ID: "r1", Path: "/repo1"}, Reported: true,
				Files: []model.DiffFile{{Path: "wip.go", Additions: 4}},
			},
		},
	}
	if err := host.App.Store.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", chat.ID, chat.AgentID, store.JSON(chat)); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)", session.ID, chat.ID, session.Kind, store.JSON(session)); err != nil {
			return err
		}
		for i := range runs {
			if err := store.InsertRun(tx, &runs[i], runs[i].ID, runs[i].ID); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	body := callPeer(t, host, actor, http.MethodGet, "/peer/v1/sessions/"+session.ID+"/runs?limit=12", nil, 200)
	var page model.SessionRuns
	if err := json.Unmarshal(body, &page); err != nil {
		t.Fatal(err)
	}
	byID := map[string]model.Run{}
	for _, r := range page.Runs {
		if r.TurnDiff != nil || len(r.Changes) != 0 {
			t.Fatalf("expected raw turnDiff/changes to stay stripped on peer run %s: %+v", r.ID, r)
		}
		byID[r.ID] = r
	}
	if got := byID["run-no-diff"].Diff; got != nil {
		t.Fatalf("expected nil diff for zero-file run, got %+v", got)
	}
	wantChanges := model.RunDiffSummary{Files: 2, Additions: 15, Deletions: 5}
	if got := byID["run-changes-diff"].Diff; got == nil || *got != wantChanges {
		t.Fatalf("expected %+v for snapshot run, got %+v", wantChanges, got)
	}
	wantNative := model.RunDiffSummary{Files: 1, Additions: 7, Deletions: 1}
	if got := byID["run-native-reported"].Diff; got == nil || *got != wantNative {
		t.Fatalf("expected %+v for native turnDiff run, got %+v", wantNative, got)
	}
	if got := byID["run-native-unreported"].Diff; got != nil {
		t.Fatalf("expected nil diff for unreported native turnDiff run, got %+v", got)
	}
	if got := byID["run-active-native"].Diff; got != nil {
		t.Fatalf("expected nil diff while run is still active, got %+v", got)
	}
}
