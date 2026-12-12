package httpapi_test

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lever/internal/cli"
	"lever/internal/model"
	"lever/internal/plugin/builtin/larkx"
	_ "lever/internal/sqlitedb"
)

func seedHTTPArchiveDB(t *testing.T, archiveDir string, now int64) {
	t.Helper()
	if err := os.MkdirAll(archiveDir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(archiveDir, larkx.ArchiveDBFile))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`
		CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
		CREATE TABLE messages (
			msg_id TEXT PRIMARY KEY, chat_id TEXT NOT NULL, chat_name TEXT NOT NULL DEFAULT '',
			chat_type TEXT NOT NULL DEFAULT 'group', thread_key TEXT NOT NULL, thread_id TEXT NOT NULL DEFAULT '',
			parent_id TEXT NOT NULL DEFAULT '', position INTEGER NOT NULL DEFAULT 0,
			sender_id TEXT NOT NULL DEFAULT '', sender_name TEXT NOT NULL DEFAULT '',
			from_bot INTEGER NOT NULL DEFAULT 0, is_mine INTEGER NOT NULL DEFAULT 0,
			is_at_me INTEGER NOT NULL DEFAULT 0, is_at_all INTEGER NOT NULL DEFAULT 0,
			msg_type INTEGER NOT NULL DEFAULT 4, text TEXT NOT NULL DEFAULT '',
			links_json TEXT NOT NULL DEFAULT '[]', app_link TEXT NOT NULL DEFAULT '',
			trigger_reason TEXT NOT NULL DEFAULT '', is_context_only INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL DEFAULT 0, captured_at INTEGER NOT NULL DEFAULT 0
		);
		CREATE TABLE threads (
			thread_key TEXT PRIMARY KEY, chat_id TEXT NOT NULL, chat_name TEXT NOT NULL DEFAULT '',
			chat_type TEXT NOT NULL DEFAULT 'group', thread_id TEXT NOT NULL DEFAULT '',
			title TEXT NOT NULL DEFAULT '', triggers TEXT NOT NULL DEFAULT '',
			participants_json TEXT NOT NULL DEFAULT '[]', message_count INTEGER NOT NULL DEFAULT 0,
			signal_count INTEGER NOT NULL DEFAULT 0, first_msg_at INTEGER NOT NULL DEFAULT 0,
			last_msg_at INTEGER NOT NULL DEFAULT 0, last_msg_id TEXT NOT NULL DEFAULT '',
			last_signal_at INTEGER NOT NULL DEFAULT 0, last_signal_id TEXT NOT NULL DEFAULT '',
			last_sender_id TEXT NOT NULL DEFAULT '', last_sender_name TEXT NOT NULL DEFAULT '',
			last_sender_is_me INTEGER NOT NULL DEFAULT 0, last_preview TEXT NOT NULL DEFAULT '',
			my_last_reply_at INTEGER NOT NULL DEFAULT 0, other_last_msg_at INTEGER NOT NULL DEFAULT 0,
			app_link TEXT NOT NULL DEFAULT '', updated_seq INTEGER NOT NULL DEFAULT 0
		);
		CREATE TABLE watched_threads (
			chat_id TEXT NOT NULL, thread_id TEXT NOT NULL, reason TEXT NOT NULL DEFAULT '',
			updated_at INTEGER NOT NULL DEFAULT 0, expires_at INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (chat_id, thread_id)
		);
		INSERT INTO messages(msg_id,chat_id,chat_name,chat_type,thread_key,thread_id,sender_id,sender_name,is_at_me,text,trigger_reason,created_at)
		VALUES('501','66','研发群','group','thread:66:501','501','34','张三',1,'网关灰度方案确认了吗','mention',?);
		INSERT INTO threads(thread_key,chat_id,chat_name,chat_type,thread_id,title,triggers,participants_json,message_count,signal_count,first_msg_at,last_msg_at,last_msg_id,last_signal_at,last_signal_id,last_sender_id,last_sender_name,last_sender_is_me,last_preview,my_last_reply_at,other_last_msg_at,updated_seq)
		VALUES('thread:66:501','66','研发群','group','501','研发群 · 网关灰度','mention','["张三"]',1,1,?,?,'501',?,'501','34','张三',0,'网关灰度方案确认了吗',0,?,1);
	`, now-120, now-120, now-120, now-120, now-120)
	if err != nil {
		t.Fatal(err)
	}
}

func TestLarkxArchiveSettingsResourcesAndLogoutIsolation(t *testing.T) {
	f := newUnconfiguredFixture(t)
	p := builtinLarkx(t, f)

	// Verify manifest declares channel + event source + resource source together.
	if len(p.Manifest.Contributes.Channels) != 1 || len(p.Manifest.Contributes.EventSources) != 1 || len(p.Manifest.Contributes.ResourceSources) != 1 {
		t.Fatalf("unexpected larkx contributions: %+v", p.Manifest.Contributes)
	}

	// Default archive settings are exposed disabled.
	var view model.PersonalChannelView
	f.request("GET", "/plugins/"+p.ID+"/channel", nil, 200, &view)
	if view.Settings.Archive == nil || view.Settings.Archive.Enabled || view.Settings.Archive.RetentionDays != 30 {
		t.Fatalf("unexpected default archive settings: %+v", view.Settings.Archive)
	}

	// Simulate signed-in session (credentials in personal-channels, archive isolated in channel-archives).
	sessionID := "sess-1"
	connData := map[string]any{
		"region":       "feishu",
		"account":      "12",
		"session":      sessionID,
		"listening":    false,
		"chatMode":     "single",
		"threadReply":  true,
		"contextLimit": 20,
		"signature":    larkx.DefaultSignature,
		"routes":       []any{},
		"chatIds":      []any{},
	}
	rawConn, _ := json.Marshal(connData)
	if _, err := f.a.Store.DB.Exec("INSERT INTO channel_connections(kind,data) VALUES(?,?) ON CONFLICT(kind) DO UPDATE SET data=excluded.data", p.ID, string(rawConn)); err != nil {
		t.Fatal(err)
	}
	credDir := filepath.Join(f.a.Store.Dir, "personal-channels", p.ID, sessionID)
	if err := os.MkdirAll(credDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(credDir, "credentials.json"), []byte(`{"cookie":"secret"}`), 0600); err != nil {
		t.Fatal(err)
	}
	archiveDir := filepath.Join(f.a.Store.Dir, "channel-archives", p.ID, sessionID)
	seedHTTPArchiveDB(t, archiveDir, time.Now().Unix())

	// Enable archive settings and verify validation.
	view.Settings.Archive.Enabled = true
	view.Settings.Archive.RetentionDays = 90
	view.Settings.Archive.WatchedChats = []string{"66"}
	view.Settings.Archive.ExcludedChats = []string{"999"}
	f.request("PUT", "/plugins/"+p.ID+"/channel", view.Settings, 200, nil)

	// Invalid retention rejected.
	bad := view.Settings
	badArchive := *view.Settings.Archive
	badArchive.RetentionDays = 999
	bad.Archive = &badArchive
	f.request("PUT", "/plugins/"+p.ID+"/channel", bad, 400, nil)

	// Omitting archive preserves existing archive settings (older client compatibility).
	legacy := view.Settings
	legacy.Archive = nil
	f.request("PUT", "/plugins/"+p.ID+"/channel", legacy, 200, nil)
	var afterLegacy model.PersonalChannelView
	f.request("GET", "/plugins/"+p.ID+"/channel", nil, 200, &afterLegacy)
	if afterLegacy.Settings.Archive == nil || !afterLegacy.Settings.Archive.Enabled || afterLegacy.Settings.Archive.RetentionDays != 90 {
		t.Fatalf("archive settings were wiped by legacy save: %+v", afterLegacy.Settings.Archive)
	}
	if afterLegacy.ArchiveStats == nil || afterLegacy.ArchiveStats.Messages != 1 || afterLegacy.ArchiveStats.Threads != 1 {
		t.Fatalf("unexpected archive stats: %+v", afterLegacy.ArchiveStats)
	}

	// Verify archive-config.json is in channel-archives, NOT mixed with credentials.json.
	if _, err := os.Stat(filepath.Join(archiveDir, larkx.ArchiveConfigFile)); err != nil {
		t.Fatalf("expected archive-config.json in isolated archive dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(archiveDir, "credentials.json")); !os.IsNotExist(err) {
		t.Fatal("credentials.json must not exist in archive directory")
	}

	// Composer @ references & read endpoint.
	var groups []model.ResourceReferenceGroup
	f.request("GET", "/references/resources?q=%E7%81%B0%E5%BA%A6", nil, 200, &groups)
	if len(groups) != 1 || len(groups[0].References) != 1 || groups[0].References[0].Kind != "externalContext" {
		t.Fatalf("unexpected resource reference groups: %+v", groups)
	}
	refID := groups[0].References[0].ID

	var doc model.ResourceDocument
	f.request("GET", "/references/resources/read?id="+refID, nil, 200, &doc)
	if !doc.Untrusted || !strings.Contains(doc.Text, "网关灰度方案确认了吗") || !strings.Contains(doc.Text, "张三") {
		t.Fatalf("unexpected resource document: %+v", doc)
	}

	// Generic /api/resources endpoints.
	var sources []model.ResourceSourceInfo
	f.request("GET", "/resources", nil, 200, &sources)
	if len(sources) != 1 || !sources[0].Ready || sources[0].ID != p.ID+"/messages" {
		t.Fatalf("unexpected resource sources: %+v", sources)
	}

	// Verify /agent-cli/resources rejects unauthenticated requests.
	res, err := http.Get(f.s.URL + "/agent-cli/resources")
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated /agent-cli/resources, got %d", res.StatusCode)
	}

	// Disabling plugin hides its resource source.
	f.request("PUT", "/plugins/"+p.ID, map[string]bool{"enabled": false}, 200, nil)
	f.request("GET", "/resources", nil, 200, &sources)
	if len(sources) != 0 {
		t.Fatalf("expected disabled plugin resource source hidden, got %+v", sources)
	}
	f.request("PUT", "/plugins/"+p.ID, map[string]bool{"enabled": true}, 200, nil)

	// Clear archive endpoint deletes archive DB while keeping credentials intact.
	f.request("DELETE", "/plugins/"+p.ID+"/channel/archive", nil, 200, nil)
	f.request("GET", "/plugins/"+p.ID+"/channel", nil, 200, &view)
	if view.ArchiveStats.Messages != 0 {
		t.Fatalf("expected 0 messages after clear, got %+v", view.ArchiveStats)
	}
	if _, err := os.Stat(filepath.Join(credDir, "credentials.json")); err != nil {
		t.Fatalf("clearing archive must not remove credentials: %v", err)
	}

	// Re-seed archive, then logout removes both credential dir and isolated archive dir.
	seedHTTPArchiveDB(t, archiveDir, time.Now().Unix())
	f.request("POST", "/plugins/"+p.ID+"/channel/logout", map[string]string{}, 200, nil)
	if _, err := os.Stat(archiveDir); !os.IsNotExist(err) {
		t.Fatalf("expected logout to remove archive dir %s", archiveDir)
	}
	if _, err := os.Stat(credDir); !os.IsNotExist(err) {
		t.Fatalf("expected logout to remove cred dir %s", credDir)
	}
}

func TestCLINotesUpdateAppendAndResourcesIPC(t *testing.T) {
	// Clear ambient agent execution env vars when tests run inside a Lever session.
	t.Setenv("LEVER_AGENT_URL", "")
	t.Setenv("LEVER_EXECUTION_TOKEN", "")
	f := newUnconfiguredFixture(t)
	f.startLocalCLI()

	// Create a Markdown note via CLI, then append and update it.
	var out, errOut bytes.Buffer
	ok, err := cli.RunWithInput([]string{"notes", "create", "--title", "Weekly", "--text", "## Plan\n\n- [ ] Line 1"}, f.a.Store.Dir, strings.NewReader(""), &out, &errOut)
	if !ok || err != nil {
		t.Fatalf("notes create failed: ok=%v err=%v stderr=%s", ok, err, errOut.String())
	}
	var created model.TaskNote
	if err := json.Unmarshal(out.Bytes(), &created); err != nil || created.ID == "" {
		t.Fatalf("unexpected notes create output: %s err=%v", out.String(), err)
	}
	if !strings.HasSuffix(created.Path, ".md") || !strings.Contains(created.Markdown, "## Plan") || !strings.Contains(created.Markdown, "- [ ] Line 1") {
		t.Fatalf("notes create did not persist raw Markdown: %+v", created)
	}
	out.Reset()
	errOut.Reset()
	ok, err = cli.RunWithInput([]string{"notes", "append", "--id", created.ID, "--text", "- [ ] Line 2"}, f.a.Store.Dir, strings.NewReader(""), &out, &errOut)
	if !ok || err != nil {
		t.Fatalf("notes append failed: ok=%v err=%v stderr=%s", ok, err, errOut.String())
	}
	if !strings.Contains(out.String(), "Line 1") || !strings.Contains(out.String(), "Line 2") {
		t.Fatalf("expected both lines after append, got: %s", out.String())
	}
	out.Reset()
	errOut.Reset()
	ok, err = cli.RunWithInput([]string{"notes", "update", "--id", created.ID, "--title", "Weekly Sync", "--text", "Replaced"}, f.a.Store.Dir, strings.NewReader(""), &out, &errOut)
	if !ok || err != nil {
		t.Fatalf("notes update failed: ok=%v err=%v stderr=%s", ok, err, errOut.String())
	}
	if !strings.Contains(out.String(), "Weekly Sync") || !strings.Contains(out.String(), "Replaced") || strings.Contains(out.String(), "Line 1") {
		t.Fatalf("unexpected update output: %s", out.String())
	}

	// External plain .md files also support CLI append and update cleanly.
	extPath := filepath.Join(f.a.TaskNotesDirectory().Path, "external-cli.md")
	if err := os.WriteFile(extPath, []byte("# External\n\nInitial line\n"), 0600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errOut.Reset()
	ok, err = cli.RunWithInput([]string{"notes", "list"}, f.a.Store.Dir, strings.NewReader(""), &out, &errOut)
	if !ok || err != nil {
		t.Fatalf("notes list failed: ok=%v err=%v stderr=%s", ok, err, errOut.String())
	}
	var listed []model.TaskNoteSummary
	if err := json.Unmarshal(out.Bytes(), &listed); err != nil {
		t.Fatalf("notes list json: %v %s", err, out.String())
	}
	var extID string
	for _, item := range listed {
		if item.Title == "external-cli" {
			extID = item.ID
		}
	}
	if extID == "" {
		t.Fatalf("external-cli.md missing from notes list: %+v", listed)
	}
	out.Reset()
	errOut.Reset()
	ok, err = cli.RunWithInput([]string{"notes", "append", "--id", extID, "--text", "Appended via CLI"}, f.a.Store.Dir, strings.NewReader(""), &out, &errOut)
	if !ok || err != nil {
		t.Fatalf("notes append on external .md failed: ok=%v err=%v stderr=%s", ok, err, errOut.String())
	}
	if !strings.Contains(out.String(), "Initial line") || !strings.Contains(out.String(), "Appended via CLI") {
		t.Fatalf("unexpected external append output: %s", out.String())
	}
	out.Reset()
	errOut.Reset()
	ok, err = cli.RunWithInput([]string{"notes", "update", "--id", extID, "--text", "# External\n\nUpdated via CLI"}, f.a.Store.Dir, strings.NewReader(""), &out, &errOut)
	if !ok || err != nil {
		t.Fatalf("notes update on external .md failed: ok=%v err=%v stderr=%s", ok, err, errOut.String())
	}
	if !strings.Contains(out.String(), "Updated via CLI") {
		t.Fatalf("unexpected external update output: %s", out.String())
	}

	// Run `lever resources list` over local IPC.
	out.Reset()
	errOut.Reset()
	ok, err = cli.RunWithInput([]string{"resources", "list"}, f.a.Store.Dir, strings.NewReader(""), &out, &errOut)
	if !ok || err != nil {
		t.Fatalf("resources list failed: ok=%v err=%v stderr=%s", ok, err, errOut.String())
	}
	if !strings.Contains(out.String(), "lever.larkx/messages") {
		t.Fatalf("expected lever.larkx/messages in resources list, got: %s", out.String())
	}
}
