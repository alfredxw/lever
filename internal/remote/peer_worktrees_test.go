package remote

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"lever/internal/app"
	"lever/internal/model"
	p "lever/internal/remoteproto"
	"lever/internal/store"
	"lever/internal/workspace"
)

func TestPeerWorkingCopiesAndOverviewAgentGroups(t *testing.T) {
	ctx := t.Context()
	host, actor, _ := setupPeerTestHost(t, p.AccessChat)

	root, err := workspace.Canonical(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(root, "service-repo")
	if err := os.Mkdir(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit("init", "-q")
	runGit("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "--allow-empty", "-qm", "Initial")
	headSHA := runGit("rev-parse", "HEAD")

	agent := model.Agent{
		ID:   app.ID(),
		Name: "Split Agent",
		Profile: model.Profile{
			Scope: model.Scope{
				Roots:         []model.Root{{ID: "r1", Path: repo}},
				PrimaryRootID: "r1",
			},
		},
	}
	if _, err := host.App.Store.DB.ExecContext(ctx, "INSERT INTO agents(id,data) VALUES(?,?)", agent.ID, store.JSON(agent)); err != nil {
		t.Fatal(err)
	}
	// Expose agent in the peer scope.
	if _, err := host.App.Store.DB.ExecContext(ctx,
		"INSERT OR IGNORE INTO hub_exposed_agents(hub,space,agent_id) VALUES(?,?,?)",
		actor.scope.HubID, actor.scope.SpaceID, agent.ID); err != nil {
		t.Fatal(err)
	}

	reqID := app.ID()
	wc, err := host.App.SaveWorkingCopy(ctx, agent.ID, "", model.CreateWorkingCopy{
		ID:    reqID,
		Name:  "Feature Split",
		Scope: agent.Profile.Scope,
		Choices: []model.CopyChoice{
			{Source: repo, Base: headSHA},
		},
	})
	if err != nil || wc.State != "ready" {
		t.Fatalf("SaveWorkingCopy: %+v, err=%v", wc, err)
	}

	// 1. /peer/v1/overview must include agentGroups for mobile clients without local paths.
	ovReq := httptest.NewRequest(http.MethodGet, "/peer/v1/overview", nil)
	ovRec := httptest.NewRecorder()
	host.servePeer(ovRec, ovReq, actor)
	if ovRec.Code != http.StatusOK {
		t.Fatalf("GET /peer/v1/overview status=%d body=%s", ovRec.Code, ovRec.Body.String())
	}
	var ov p.NodeOverview
	if err := json.Unmarshal(ovRec.Body.Bytes(), &ov); err != nil {
		t.Fatalf("decode overview: %v", err)
	}
	groups := ov.AgentGroupMap()[agent.ID]
	if len(groups) != 1 || groups[0].ID != wc.ID || groups[0].Name != "Feature Split" || groups[0].State != "ready" {
		t.Fatalf("unexpected overview agentGroups[%s] = %+v", agent.ID, groups)
	}

	// 2. /peer/v1/agents/{id}/working-copies under AccessChat must succeed and scrub host paths.
	wcReq := httptest.NewRequest(http.MethodGet, "/peer/v1/agents/"+agent.ID+"/working-copies", nil)
	wcRec := httptest.NewRecorder()
	host.servePeer(wcRec, wcReq, actor)
	if wcRec.Code != http.StatusOK {
		t.Fatalf("GET /peer/v1/agents/{id}/working-copies status=%d body=%s", wcRec.Code, wcRec.Body.String())
	}
	var peerCopies []model.WorkingCopy
	if err := json.Unmarshal(wcRec.Body.Bytes(), &peerCopies); err != nil {
		t.Fatalf("decode peer working copies: %v", err)
	}
	if len(peerCopies) != 1 || peerCopies[0].ID != wc.ID {
		t.Fatalf("unexpected peer copies: %+v", peerCopies)
	}
	if len(peerCopies[0].Roots) != 0 || peerCopies[0].Checkouts[0].Path != "" || peerCopies[0].Checkouts[0].GitDir != "" || peerCopies[0].Checkouts[0].Source != "service-repo" {
		t.Fatalf("expected AccessChat peer working copy to scrub host paths, got %+v", peerCopies[0])
	}

	// 3. Deleting the group emits a "worktrees" event visible on chat-less peer streams
	// and causes incremental overview sync to clear agentGroups.
	ev := model.Event{Type: "worktrees"}
	if vis, err := host.peerEventVisible(ctx, actor.scope, false, "", &ev); err != nil || !vis {
		t.Fatalf("expected worktrees event to be visible on overview peer stream, got vis=%v err=%v", vis, err)
	}
	if err := host.App.DeleteWorkingCopy(ctx, agent.ID, wc.ID); err != nil {
		t.Fatal(err)
	}
	incURL := fmt.Sprintf("/peer/v1/overview?after=%d&epoch=%s", ov.SyncCursor.Sequence, ov.SyncCursor.Epoch)
	incReq := httptest.NewRequest(http.MethodGet, incURL, nil)
	incRec := httptest.NewRecorder()
	host.servePeer(incRec, incReq, actor)
	if incRec.Code != http.StatusOK {
		t.Fatalf("incremental overview status=%d body=%s", incRec.Code, incRec.Body.String())
	}
	var inc p.NodeOverview
	if err := json.Unmarshal(incRec.Body.Bytes(), &inc); err != nil {
		t.Fatalf("decode incremental overview: %v", err)
	}
	if !inc.Incremental || len(inc.Agents) == 0 {
		t.Fatalf("expected incremental overview with refreshed agents after worktree delete, got %+v", inc)
	}
	if inc.AgentGroups == nil {
		t.Fatalf("expected explicit agentGroups map after DeleteWorkingCopy, got nil")
	}
	if len(inc.AgentGroupMap()[agent.ID]) != 0 {
		t.Fatalf("expected cleared agentGroups after DeleteWorkingCopy, got %+v", inc.AgentGroupMap()[agent.ID])
	}
}
