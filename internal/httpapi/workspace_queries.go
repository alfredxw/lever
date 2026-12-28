package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"lever/internal/app"
	"lever/internal/cliops"
	"lever/internal/localstats"
	"lever/internal/model"
	"lever/internal/store"
)

func (s *Server) workspaceQuery(r *http.Request, name string, identity app.CLIIdentity) (any, error) {
	ctx, q, a := r.Context(), r.URL.Query(), s.App
	db := a.Store.ReadDB()
	id := q.Get("id")
	switch name {
	case "whoami":
		return identity, nil
	case "capabilities":
		access := map[string]string{}
		readAccess := "read"
		if identity.Isolated {
			readAccess = "denied"
		}
		for _, op := range strings.Fields("run.get run.wait chat.list topic.list agent.get agent.list providers.models providers.list notes.list notes.get project.get project.list events.tail automations.list issues.list task-sources.list") {
			access[strings.Replace(op, ".", " ", 1)] = readAccess
		}
		for _, op := range strings.Fields("request.approve request.deny request.answer run.answer") {
			if identity.Role == "operator" {
				access[strings.Replace(op, ".", " ", 1)] = identity.Writes
			} else {
				access[strings.Replace(op, ".", " ", 1)] = "denied"
			}
		}
		for _, op := range strings.Fields("run.stop run.pause run.resume chat.send chat.create project.create project.update project.delete notes.create notes.update notes.append agent.update") {
			access[strings.Replace(op, ".", " ", 1)] = identity.Writes
		}
		for _, c := range cliops.Commands {
			v := readAccess
			if c.Name == "whoami" || c.Name == "capabilities" {
				v = "read"
			} else if c.Method() == "POST" {
				v = identity.Writes
			}
			if identity.Role != "operator" && operatorOnly(c.Name, "") {
				v = "denied"
			}
			access[c.Name] = v
		}
		return map[string]any{"identity": identity, "operations": access, "operatorOnlySettings": []string{"permissions", "guardrails"}}, nil
	case "stats":
		period := q.Get("period")
		if q.Has("since") {
			if q.Has("period") {
				return nil, cliInvalid("Choose --period or --since")
			}
			period = q.Get("since")
		}
		if !slices.Contains([]string{"", "24h", "7d", "30d", "90d"}, period) || !slices.Contains([]string{"", "all", "lever"}, q.Get("scope")) {
			return nil, cliInvalid("Expected period 24h/7d/30d/90d and scope lever/all")
		}
		stats, err := a.LocalStats(ctx, localstats.Query{Period: period, Scope: q.Get("scope"), TimeZone: q.Get("tz"), Refresh: q.Get("refresh") == "true"})
		if err != nil {
			return nil, err
		}
		switch q.Get("by") {
		case "":
			return stats, nil
		case "agent":
			return stats.Agents, nil
		case "provider":
			return stats.Providers, nil
		case "model":
			return stats.Models, nil
		case "project":
			return stats.Projects, nil
		default:
			return nil, cliInvalid("Expected --by agent, provider, model or project")
		}
	case "search":
		return s.cliSearch(ctx, q)
	case "status":
		return cliStatus(ctx, db)
	case "doctor":
		return s.cliDoctor(ctx, q)
	case "diagnostics footprints":
		limit := 200
		if raw := q.Get("limit"); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > 2000 {
				return nil, cliInvalid("limit must be 1 to 2000")
			}
			limit = n
		}
		snap := a.DiagnosticFootprints(limit)
		return map[string]any{
			"total":  snap.Total,
			"counts": snap.Counts,
			"recent": snap.Recent,
			"text":   snap.ExportText,
		}, nil
	case "run list", "queue list", "session list", "delegation list":
		return cliList(ctx, db, name, q)
	case "run result":
		run, err := store.Get[model.Run](ctx, db, "SELECT data FROM runs WHERE id=?", id)
		if err != nil {
			return nil, err
		}
		return map[string]any{"id": id, "status": run.Status, "text": app.RunOutputText(run), "error": run.Error, "sessionId": run.SessionID, "chatId": run.ChatID, "agentId": run.AgentID}, nil
	case "run tree":
		return s.cliRunTree(ctx, id)
	case "request get":
		return store.Get[model.Request](ctx, db, "SELECT data FROM requests WHERE id=? AND status='pending'", id)
	case "request list", "inbox list":
		pending, err := store.List[model.Request](ctx, db, `SELECT p.data FROM requests p JOIN runs r ON r.id=p.run_id
 WHERE p.status='pending' AND (?1='' OR r.agent_id=?1) AND (?2='' OR r.chat_id=?2) AND (?3='' OR r.id=?3) ORDER BY p.rowid`, q.Get("agent"), q.Get("chat"), q.Get("run"))
		if name == "request list" || err != nil {
			return pending, err
		}
		decisions, err := a.ListScriptDecisions(ctx, "pending")
		if err != nil {
			return nil, err
		}
		remote, err := store.List[json.RawMessage](ctx, db, `SELECT json_object('remoteRowId',id,'parentRunId',parent_run_id,'agentId',agent_id,'requests',json(requests)) FROM remote_delegation_runs WHERE status='waiting_user' AND json_array_length(requests)>0`)
		return map[string]any{"requests": pending, "decisions": decisions, "remote": remote}, err
	case "delegation get":
		return store.Get[model.Delegation](ctx, db, "SELECT data FROM delegations WHERE id=?", id)
	case "notes search":
		return a.SearchNotes(ctx, q.Get("query"))
	case "notes move":
		n, err := a.TaskNote(ctx, id)
		if err != nil {
			return nil, err
		}
		n.Base = &model.TaskNoteBase{Title: n.Title, Project: n.Project, Markdown: n.Markdown}
		n.Project = q.Get("project")
		return a.SaveTaskNote(ctx, id, n)
	case "settings list":
		return strings.Fields(cliops.Settings), nil
	case "providers get", "providers test", "providers capabilities":
		providers, err := a.Providers(ctx, name == "providers test")
		if err != nil {
			return nil, err
		}
		for _, p := range providers {
			if p.ID == id {
				if name == "providers capabilities" {
					return p.Capabilities, nil
				}
				return p, nil
			}
		}
		return nil, sql.ErrNoRows
	case "providers enable", "providers disable":
		return a.SetProviderEnabled(ctx, id, name == "providers enable")
	case "skills get":
		skills, err := a.Skills(ctx)
		if err != nil {
			return nil, err
		}
		for _, skill := range skills {
			if skill.ID == id {
				return skill, nil
			}
		}
		return nil, sql.ErrNoRows
	case "skills enable", "skills disable", "skills attach", "skills detach":
		return a.SetCLISkill(ctx, q.Get("agent"), strings.TrimPrefix(name, "skills "), q.Get("name"), q.Get("directory"))
	}
	return nil, cliInvalid("Unknown workspace operation")
}

func cliStatus(ctx context.Context, db store.Queryer) (any, error) {
	return store.Get[json.RawMessage](ctx, db, `SELECT json_object(
 'active',(SELECT json_group_array(json_object('id',id,'agentId',agent_id,'chatId',chat_id,'sessionId',session_id,'status',status)) FROM runs WHERE status IN ('starting','running','waiting_user','cancelling','unknown','queued','steering','paused')),
 'agents',(SELECT count(*) FROM agents WHERE json_extract(data,'$.archived') IS NOT 1),
 'pendingRequests',(SELECT count(*) FROM requests WHERE status='pending'),
 'runs',(SELECT json_group_object(status,n) FROM (SELECT status,count(*) n FROM runs GROUP BY status)),
 'failed24h',(SELECT count(*) FROM runs WHERE status='failed' AND julianday(coalesce(json_extract(data,'$.finishedAt'),json_extract(data,'$.createdAt'))) >= julianday('now','-1 day')))`)
}

func cliList(ctx context.Context, db store.Queryer, name string, q url.Values) (any, error) {
	limit := 50
	if q.Has("limit") {
		n, err := strconv.Atoi(q.Get("limit"))
		if err != nil || n < 1 || n > 200 {
			return nil, cliInvalid("limit must be 1 to 200")
		}
		limit = n
	}
	var before int64
	if q.Has("before") {
		n, err := strconv.ParseInt(q.Get("before"), 10, 64)
		if err != nil || n < 1 {
			return nil, cliInvalid("Invalid before cursor")
		}
		before = n
	}
	if name == "session list" {
		return store.List[json.RawMessage](ctx, db, `SELECT json_set(data,'$.cursor',rowid) FROM sessions WHERE chat_id=? AND (?=0 OR rowid<?) ORDER BY rowid DESC LIMIT ?`, q.Get("chat"), before, before, limit)
	}
	if name == "delegation list" {
		return store.List[json.RawMessage](ctx, db, `SELECT json_set(d.data,'$.cursor',d.rowid) FROM delegations d JOIN runs r ON r.id=d.parent_run_id
 WHERE (?1=0 OR d.rowid<?1) AND (?2='' OR r.agent_id=?2) AND (?3='' OR r.chat_id=?3) AND (?4='' OR r.id=?4 OR EXISTS (SELECT 1 FROM delegation_runs t WHERE t.delegation_id=d.id AND t.parent_run_id=?4) OR EXISTS (SELECT 1 FROM remote_delegation_runs t WHERE t.delegation_id=d.id AND t.parent_run_id=?4)) ORDER BY d.rowid DESC LIMIT ?5`, before, q.Get("agent"), q.Get("chat"), q.Get("run"), limit)
	}
	if name == "queue list" {
		q.Set("status", "queued")
	}
	query := `SELECT json_object('id',id,'sequence',sequence,'sessionId',session_id,'chatId',chat_id,'agentId',agent_id,'status',status,
 'superseded',json(CASE WHEN json_extract(data,'$.superseded') THEN 'true' ELSE 'false' END),
 'input',substr(json_extract(data,'$.input'),1,180),'createdAt',json_extract(data,'$.createdAt'),'finishedAt',json_extract(data,'$.finishedAt'),
 'error',substr(json_extract(data,'$.error'),1,400)) FROM runs WHERE 1=1`
	var args []any
	for _, filter := range [][2]string{{"agent", "agent_id"}, {"chat", "chat_id"}, {"session", "session_id"}, {"status", "status"}} {
		if v := q.Get(filter[0]); v != "" {
			query += " AND " + filter[1] + "=?"
			args = append(args, v)
		}
	}
	if before != 0 {
		query += " AND sequence<?"
		args = append(args, before)
	}
	if since := q.Get("since"); since != "" {
		t, err := time.Parse(time.RFC3339, since)
		if err != nil {
			d, e := time.ParseDuration(since)
			if e != nil || d <= 0 {
				return nil, cliInvalid("since must be a positive duration or RFC3339 timestamp")
			}
			t = time.Now().Add(-d)
		}
		query += " AND julianday(json_extract(data,'$.createdAt'))>=julianday(?)"
		args = append(args, t.UTC().Format(time.RFC3339Nano))
	}
	return store.List[json.RawMessage](ctx, db, query+" ORDER BY sequence DESC LIMIT ?", append(args, limit)...)
}

func (s *Server) cliRunTree(ctx context.Context, id string) (any, error) {
	var chat string
	if err := s.App.Store.ReadDB().QueryRowContext(ctx, "SELECT chat_id FROM runs WHERE id=?", id).Scan(&chat); err != nil {
		return nil, err
	}
	views := map[string]model.ChatDelegations{}
	edges := map[string][]model.DelegatedRun{}
	todo := []model.RunLocation{{ChatID: chat, RunID: id}}
	for len(todo) > 0 {
		parent := todo[0]
		todo = todo[1:]
		if _, ok := edges[parent.RunID]; ok {
			continue
		}
		view, ok := views[parent.ChatID]
		if !ok {
			var err error
			view, err = s.App.Store.ChatDelegations(ctx, parent.ChatID)
			if err != nil {
				return nil, err
			}
			views[parent.ChatID] = view
		}
		children := view.Outgoing[parent.RunID]
		edges[parent.RunID] = children
		for _, child := range children {
			if child.RemoteRowID == "" && child.RunID != "" {
				todo = append(todo, child.RunLocation)
			}
		}
	}
	return map[string]any{"root": id, "outgoing": edges}, nil
}

func (s *Server) cliDoctor(ctx context.Context, q url.Values) (any, error) {
	a := s.App
	agents, err := store.List[model.Agent](ctx, a.Store.ReadDB(), "SELECT data FROM agents WHERE (?1='' AND json_extract(data,'$.archived') IS NOT 1) OR id=?1", q.Get("agent"))
	if err != nil {
		return nil, err
	}
	if q.Has("agent") && len(agents) == 0 {
		return nil, sql.ErrNoRows
	}
	checks := []map[string]any{}
	add := func(kind, id string, ok bool, detail string) {
		checks = append(checks, map[string]any{"kind": kind, "id": id, "ok": ok, "detail": detail})
	}
	for _, agent := range agents {
		for _, root := range agent.Profile.Roots {
			fi, err := os.Stat(root.Path)
			add("directory", agent.ID, err == nil && fi.IsDir(), root.Path)
		}
	}
	providers, err := a.Providers(ctx, true)
	if err != nil {
		return nil, err
	}
	found := false
	for _, p := range providers {
		if q.Has("provider") && p.ID != q.Get("provider") {
			continue
		}
		found = true
		if p.Enabled || q.Has("provider") {
			add("provider", p.ID, p.Available && p.Installed && p.Error == "" && p.LoginStatus != "signedOut", strings.TrimSpace(p.LoginStatus+" "+p.Error))
		}
	}
	if !found && q.Has("provider") {
		return nil, sql.ErrNoRows
	}
	servers, err := a.MCPServers(ctx)
	if err != nil {
		return nil, err
	}
	for _, server := range servers {
		if server.Enabled && server.Probe != nil {
			add("mcp-last-probe", server.ID, server.Probe.OK, server.Probe.Error)
		}
	}
	plugins, err := a.Plugins(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range plugins {
		if p.Enabled && p.Directory != "" {
			fi, err := os.Stat(p.Directory)
			add("plugin-directory", p.ID, err == nil && fi.IsDir(), p.Directory)
		}
	}
	if a.Store.Secrets != nil {
		st := a.Store.Secrets.Status()
		detail := st.Backend
		if st.FallbackReason != "" {
			detail += " (" + st.FallbackReason + ")"
		}
		add("secret-store", st.Backend, st.Encrypted, detail)
	}
	if searchStatus, err := a.Store.VerifySearchIndex(ctx); err == nil {
		add("search-index", "fts5-v"+searchStatus.IndexVersion, searchStatus.OK, searchStatus.Detail)
	} else {
		add("search-index", "fts5", false, err.Error())
	}
	if s.Remote != nil {
		for _, node := range s.Remote.Nodes() {
			add("node", node.Node.NodeID, node.Node.Online, node.Route)
		}
	}
	recent, err := cliList(ctx, a.Store.ReadDB(), "run list", url.Values{"status": {"failed"}, "limit": {"5"}})
	if err != nil {
		return nil, err
	}
	status, err := cliStatus(ctx, a.Store.ReadDB())
	out := map[string]any{"nodeId": a.Store.DeviceID, "backendVersion": a.Version, "status": status, "checks": checks, "recentFailures": recent}
	if q.Get("footprints") == "true" || q.Get("footprints") == "1" {
		out["footprints"] = a.DiagnosticFootprints(50)
	}
	return out, err
}

// Message search remains the default. Explicit workspace searches return
// lightweight matches and preserve available results if Notes is offline.
func (s *Server) cliSearch(ctx context.Context, q url.Values) (any, error) {
	a := s.App
	query := q.Get("query")
	scope := q.Get("scope")
	if scope != "" && scope != "messages" && scope != "all" {
		return nil, cliInvalid("Use --scope messages or all")
	}
	if scope == "all" && (q.Has("agent") || q.Has("chat") || q.Has("kind")) {
		return nil, cliInvalid("Agent, chat and kind filters apply only to message search")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	messages, err := a.SearchMessages(ctx, query, q.Get("agent"), q.Get("chat"), q.Get("kind"))
	if err != nil || scope != "all" {
		return messages, err
	}
	resources, err := store.List[json.RawMessage](ctx, a.Store.ReadDB(), `SELECT json_object('kind',kind,'id',id,'title',title) FROM (
 SELECT 'agent' kind,id,json_extract(data,'$.name') title FROM agents WHERE json_extract(data,'$.archived') IS NOT 1
 UNION ALL SELECT 'automation',id,json_extract(data,'$.name') FROM automations WHERE state<>'archived'
 UNION ALL SELECT 'issue',id,title FROM issues WHERE deleted=0
 UNION ALL SELECT 'chat',id,json_extract(data,'$.title') FROM chats
 UNION ALL SELECT 'topic',id,json_extract(data,'$.title') FROM sessions WHERE kind='topic'
 ) WHERE instr(lower(title),lower(?))>0 ORDER BY kind,id LIMIT 100`, query)
	if err != nil {
		return nil, err
	}
	notes, err := a.SearchNotes(ctx, query)
	result := map[string]any{"messages": messages, "resources": resources, "notes": notes}
	if err != nil {
		result["notesError"] = err.Error()
	}
	return result, nil
}
