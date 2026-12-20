package httpapi_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lever/internal/app"
	"lever/internal/model"
)

func TestBackgroundTopicModel(t *testing.T) {
	for _, kind := range []string{"inherit", "pi", "claude", "codex", "acp", "antigravity", "dsh", "unavailable"} {
		t.Run(kind, func(t *testing.T) {
			f := newFixture(t)
			agent := f.piAgent()
			agent.Name = "Lever"
			agent.Profile.Permission = "full_access"
			agent.Profile.SubagentModel = &model.ModelTarget{Provider: "codex", Model: "gpt-test"}
			target := model.ModelTarget{Provider: "pi", Model: "gateway/org/reasoner"}
			if kind != "inherit" {
				id := kind
				if kind == "acp" {
					id = f.acpProvider("background", "--named-permissions").ID
				}
				if kind == "unavailable" {
					target = model.ModelTarget{Provider: "pi", Model: "removed-model"}
				} else {
					catalog, err := f.a.Catalog(t.Context(), id, f.root, false)
					if err != nil || catalog == nil || len(catalog.Models) == 0 {
						t.Fatalf("catalog: %v", err)
					}
					target = model.ModelTarget{Provider: id, Model: catalog.Models[0].ID}
				}
				agent.Profile.BackgroundTopicModel = &target
			}
			f.request("PUT", "/agents/"+agent.ID, agent, 200, &agent)
			chat := f.chat(agent)
			var parent model.Run
			f.request("POST", "/messages", model.SendInput{
				CommandID: app.ID(), ChatID: chat.ID, Operation: "main", Text: "[pi-question]",
				Selection: &model.Selection{Provider: "pi", Model: "gateway/org/reasoner", Effort: "xhigh", Permission: "ask"},
			}, 200, &parent)
			parent = f.wait(parent.ID, "waiting_user")
			raw, err := os.ReadFile(filepath.Join(f.root, "pi-execution-token"))
			if err != nil {
				t.Fatal(err)
			}
			token := "Bearer " + strings.TrimSpace(string(raw))
			items := []app.TopicCreateItem{
				{Title: "Run", RequestKey: "run", Brief: "inspect", AutoRun: true},
				{Title: "Draft", RequestKey: "draft"},
			}
			topics, err := f.a.CreateTopicsCLI(t.Context(), token, items)
			if kind == "unavailable" || kind == "dsh" {
				want := "removed-model"
				if kind == "dsh" {
					want = "permission"
				}
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Fatalf("expected %s rejection, got %v %v", want, topics, err)
				}
				if draft, err := f.a.CreateTopicsCLI(t.Context(), token, items[1:]); err != nil || !draft[0].Created {
					t.Fatalf("draft blocked or partial batch committed: %v %v", draft, err)
				}
				return
			}
			if err != nil || len(topics) != 2 || !topics[0].AutoStarted || topics[1].AutoStarted {
				t.Fatal(topics, err)
			}
			var draft, worker model.SessionView
			f.request("GET", "/sessions/"+topics[1].SessionID, nil, 200, &draft)
			f.request("GET", "/sessions/"+topics[0].SessionID, nil, 200, &worker)
			if draft.Session.Selection != parent.Selection || worker.Root == nil {
				t.Fatal(draft.Session.Selection, parent.Selection, worker.Root)
			}
			child := f.wait(worker.Root.ID, "completed")
			sel := child.Selection
			if sel != worker.Session.Selection || sel.Provider != target.Provider || sel.Model != target.Model ||
				sel.Permission == "full_access" || kind == "acp" && sel.Permission != "review-mode" || (kind == "inherit" && sel != parent.Selection) ||
				(kind != "inherit" && sel.Effort != "") || child.AgentID != agent.ID || worker.Session.Subagent {
				t.Fatalf("wrong background selection: %+v session=%+v target=%+v", sel, worker.Session.Selection, target)
			}
			if kind == "claude" {
				agent.Profile.BackgroundTopicModel = nil
				f.request("PUT", "/agents/"+agent.ID, agent, 200, &agent)
				reply, err := f.a.ReplyTopicCLI(t.Context(), token, app.TopicReplyInput{SessionID: worker.Session.ID, RequestKey: "again", Text: "continue"})
				if err != nil {
					t.Fatal(err)
				}
				if got := f.wait(reply.RunID, "completed").Selection; got != sel {
					t.Fatalf("follow-up changed model: %+v -> %+v", sel, got)
				}
			}
		})
	}
}
