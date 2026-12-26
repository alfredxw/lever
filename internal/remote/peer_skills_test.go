package remote

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"lever/internal/app"
	"lever/internal/model"
	p "lever/internal/remoteproto"
	"lever/internal/store"
)

func TestPeerSkillsAutoLoadedManagedAndDisabledContract(t *testing.T) {
	a, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	managed, err := a.CreateSkill("team-lint")
	if err != nil {
		t.Fatal(err)
	}
	extDir := filepath.Join(t.TempDir(), "manual-only-skill")
	if err := os.MkdirAll(extDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extDir, model.SkillEntry), []byte("---\nname: manual-only-skill\ndescription: Manual workflow\ndisable-model-invocation: true\n---\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ext, err := a.AddSkillDirectory(t.Context(), extDir)
	if err != nil {
		t.Fatal(err)
	}

	agent := model.Agent{
		ID:   "agent-1",
		Name: "Coder",
		Profile: model.Profile{
			Provider:       "codex",
			DisabledSkills: []string{managed.Name},
			Scope: model.Scope{
				PrimaryRootID: "root-1",
				Roots:         []model.Root{{ID: "root-1", Path: t.TempDir()}},
			},
		},
	}
	hubID := a.Store.DeviceID
	cred := p.Membership{Hub: p.Identity{ID: hubID}, SpaceID: hubID, SpaceKind: "personal", UserID: "local", DeviceID: hubID, Role: p.Workstation}
	if err := a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO remote_memberships(hub,space,origin,credential,expose_all,lan,policy,epoch) VALUES(?,?,?,?,1,1,1,'e1')`,
			hubID, hubID, "", store.JSON(cred)); err != nil {
			return err
		}
		prov := model.Provider{ID: "codex", PluginID: "lever.codex", ContributionID: "codex", Type: "codex", Name: "Codex", Enabled: true}
		if _, err := tx.Exec("INSERT OR REPLACE INTO providers(id,data) VALUES(?,?)", prov.ID, store.JSON(prov)); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT INTO agents(id,data) VALUES(?,?)", agent.ID, store.JSON(agent))
		return err
	}); err != nil {
		t.Fatal(err)
	}

	q := &peerRequest{
		host:   &Host{App: a},
		actor:  peerActor{scope: model.SharedScope{HubID: hubID, SpaceID: hubID}},
		policy: peerPolicy{level: p.AccessAdmin},
	}
	req := httptest.NewRequest(http.MethodGet, "/peer/v1/skills?agent=agent-1", nil)
	req.Pattern = "GET /peer/v1/skills"
	w := httptest.NewRecorder()
	res, err := q.adminInfo(w, req)
	if err != nil {
		t.Fatalf("GET /peer/v1/skills failed: %v", err)
	}
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	var got []struct {
		ID                     string `json:"id"`
		Name                   string `json:"name"`
		AutoLoaded             bool   `json:"autoLoaded"`
		Disabled               bool   `json:"disabled"`
		OriginKind             string `json:"originKind"`
		DisableModelInvocation bool   `json:"disableModelInvocation"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}

	byID := map[string]int{}
	for i, item := range got {
		byID[item.ID] = i
	}
	mi, ok := byID[managed.ID]
	if !ok {
		t.Fatalf("missing managed skill in peer response: %s", raw)
	}
	if !got[mi].AutoLoaded || !got[mi].Disabled || got[mi].OriginKind != "managed" {
		t.Fatalf("managed skill must report autoLoaded=true, disabled=true, originKind=managed; got %+v", got[mi])
	}
	ei, ok := byID[ext.ID]
	if !ok {
		t.Fatalf("missing external skill in peer response: %s", raw)
	}
	if got[ei].AutoLoaded || got[ei].OriginKind != "external" || !got[ei].DisableModelInvocation {
		t.Fatalf("external skill mismatch: got %+v", got[ei])
	}
}
