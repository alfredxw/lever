package httpapi

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"lever/internal/app"
	"lever/internal/localipc"
	"lever/internal/model"
	"lever/internal/store"
)

type cliRunView struct {
	model.Run
	PendingRequests []model.Request `json:"pendingRequests,omitempty"`
}

type cliTaskSourceType struct {
	PluginID       string `json:"pluginId"`
	PluginName     string `json:"pluginName"`
	PluginEnabled  bool   `json:"pluginEnabled"`
	ContributionID string `json:"contributionId"`
	Name           string `json:"name"`
	Driver         string `json:"driver,omitempty"`
	MultiInstance  bool   `json:"multiInstance,omitempty"`
	CustomName     bool   `json:"customName,omitempty"`
}

func (s *Server) requireExecutionOrOperatorAuth(w http.ResponseWriter, r *http.Request, requireExec bool, message string) bool {
	if requireExec {
		if r.Header.Get("Origin") != "" {
			respond(w, nil, &app.Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"})
			return false
		}
		auth := strings.TrimSpace(r.Header.Get("Authorization"))
		if auth == "" || !s.App.HasActiveExecution(auth) {
			respond(w, nil, &app.Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"})
			return false
		}
		return true
	}
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); auth != "" {
		if !s.App.HasActiveExecution(auth) {
			respond(w, nil, &app.Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"})
			return false
		}
		return true
	}
	if s.cliOperatorToken == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get(localipc.OperatorHeader)), []byte(s.cliOperatorToken)) != 1 {
		respond(w, nil, &app.Error{Status: http.StatusForbidden, Message: message})
		return false
	}
	return true
}

func (s *Server) requireOperatorAuth(w http.ResponseWriter, r *http.Request, requireExec bool, message string) bool {
	if !s.requireExecutionOrOperatorAuth(w, r, requireExec, message) {
		return false
	}
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); auth != "" {
		if err := s.App.AuthorizeOperatorCLIRead(r.Context(), auth); err != nil {
			respond(w, nil, err)
			return false
		}
	}
	return true
}

func (s *Server) requireStrictOperatorAuth(w http.ResponseWriter, r *http.Request, message string) bool {
	if s.cliOperatorToken == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get(localipc.OperatorHeader)), []byte(s.cliOperatorToken)) != 1 {
		respond(w, nil, &app.Error{Status: http.StatusForbidden, Message: message})
		return false
	}
	return true
}

func (s *Server) requireOperatorWriteApproval(w http.ResponseWriter, r *http.Request, action app.CLIAccessAction) bool {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if auth == "" {
		return true
	}
	_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
	if err := s.App.AuthorizeOperatorCLIWrite(r.Context(), auth, action); err != nil {
		respond(w, nil, err)
		return false
	}
	return true
}

func isReadOnlyRemoteAction(action string) bool {
	switch strings.TrimSpace(action) {
	case "status", "diagnostics", "local_info", "peers", "discover_peers",
		"browse_roots", "ssh_list", "inbox", "trusted", "pending_controllers", "login_status",
		"relay_status", "cloud_status", "cloud_providers", "cloud_identities":
		return true
	default:
		return false
	}
}

func parsePortTunnelRoute(route string) (string, bool) {
	rest, ok := strings.CutPrefix(route, "ports/")
	if !ok {
		return "", false
	}
	portStr, ok := strings.CutSuffix(rest, "/connect")
	if !ok || portStr == "" {
		return "", false
	}
	for i := 0; i < len(portStr); i++ {
		if portStr[i] < '0' || portStr[i] > '9' {
			return "", false
		}
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 || strconv.Itoa(port) != portStr {
		return "", false
	}
	return portStr, true
}

func decodeTopicCreatePayload(w http.ResponseWriter, r *http.Request) ([]app.TopicCreateItem, bool, error) {
	var raw json.RawMessage
	if err := readLimit(w, r, &raw, 512<<10); err != nil {
		return nil, false, err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, false, &app.Error{Status: http.StatusBadRequest, Message: "Provide at least one topic to create"}
	}
	if trimmed[0] == '[' {
		var items []app.TopicCreateItem
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&items); err != nil {
			return nil, true, &app.Error{Status: http.StatusBadRequest, Message: "Invalid JSON"}
		}
		return items, true, nil
	}
	var item app.TopicCreateItem
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&item); err != nil {
		return nil, false, &app.Error{Status: http.StatusBadRequest, Message: "Invalid JSON"}
	}
	return []app.TopicCreateItem{item}, false, nil
}

func (s *Server) handleListTopicsCLI(w http.ResponseWriter, r *http.Request, requireExec bool) {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if requireExec {
		if r.Header.Get("Origin") != "" || auth == "" {
			respond(w, nil, &app.Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"})
			return
		}
	} else if auth == "" && !s.requireOperatorAuth(w, r, false, "Topic listing requires a local operator or execution capability") {
		return
	}
	limit := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 100 {
			respond(w, nil, &app.Error{Status: http.StatusBadRequest, Message: "limit must be between 1 and 100"})
			return
		}
		limit = n
	}
	out, err := s.App.ListTopicsCLI(r.Context(), auth, app.ListTopicsCLIInput{
		ChatID: r.URL.Query().Get("chat"),
		Limit:  limit,
	})
	respond(w, out, err)
}

func (s *Server) handleCreateTopicsCLI(w http.ResponseWriter, r *http.Request, requireExec bool) {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if requireExec {
		if r.Header.Get("Origin") != "" || auth == "" {
			respond(w, nil, &app.Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"})
			return
		}
	} else if auth == "" && !s.requireOperatorAuth(w, r, false, "Topic creation requires a local operator or execution capability") {
		return
	}
	items, batch, err := decodeTopicCreatePayload(w, r)
	if err != nil {
		respond(w, nil, err)
		return
	}
	if auth != "" {
		_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
	}
	results, err := s.App.CreateTopicsCLI(r.Context(), auth, items)
	if err != nil {
		respond(w, nil, err)
		return
	}
	if batch {
		respond(w, results, nil)
		return
	}
	respond(w, results[0], nil)
}

func (s *Server) handleListEvidencesCLI(w http.ResponseWriter, r *http.Request, requireExec bool) {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if requireExec {
		if r.Header.Get("Origin") != "" || auth == "" {
			respond(w, nil, &app.Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"})
			return
		}
	} else if auth == "" && !s.requireOperatorAuth(w, r, false, "Listing evidences requires a local operator or execution capability") {
		return
	}
	out, err := s.App.ListSessionEvidencesCLI(r.Context(), auth, r.URL.Query().Get("session"))
	respond(w, out, err)
}

func (s *Server) handleUpsertEvidenceCLI(w http.ResponseWriter, r *http.Request, requireExec bool) {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if requireExec {
		if r.Header.Get("Origin") != "" || auth == "" {
			respond(w, nil, &app.Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"})
			return
		}
	} else if auth == "" && !s.requireOperatorAuth(w, r, false, "Updating evidences requires a local operator or execution capability") {
		return
	}
	var input model.SessionEvidenceInput
	if err := readLimit(w, r, &input, 32<<10); err != nil {
		respond(w, nil, err)
		return
	}
	if auth != "" {
		_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
	}
	out, err := s.App.UpsertSessionEvidenceCLI(r.Context(), auth, input)
	respond(w, out, err)
}

func (s *Server) handleRemoveEvidenceCLI(w http.ResponseWriter, r *http.Request, requireExec bool) {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if requireExec {
		if r.Header.Get("Origin") != "" || auth == "" {
			respond(w, nil, &app.Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"})
			return
		}
	} else if auth == "" && !s.requireOperatorAuth(w, r, false, "Removing evidences requires a local operator or execution capability") {
		return
	}
	if auth != "" {
		_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
	}
	out, err := s.App.RemoveSessionEvidenceCLI(r.Context(), auth, r.URL.Query().Get("session"), r.URL.Query().Get("key"))
	respond(w, out, err)
}

func (s *Server) mountAgentCLIRoutes(mux *http.ServeMux) {
	agentMux := http.NewServeMux()
	s.mountSharedCLIRoutes(agentMux, true)
	agentMux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		respond(w, nil, &app.Error{Status: http.StatusForbidden, Message: "This command is not available with an execution capability"})
	})
	mux.Handle("/agent-cli/", http.StripPrefix("/agent-cli", agentMux))
}

func (s *Server) mountSharedCLIRoutes(mux *http.ServeMux, requireExec bool) {
	a := s.App
	s.mountWorkspaceCLI(mux, requireExec)
	requireExecCap := func(w http.ResponseWriter, r *http.Request, missingMsg string) (string, bool) {
		auth := strings.TrimSpace(r.Header.Get("Authorization"))
		if requireExec {
			if r.Header.Get("Origin") != "" || auth == "" {
				respond(w, nil, &app.Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"})
				return "", false
			}
			return auth, true
		}
		if auth == "" {
			respond(w, nil, &app.Error{Status: http.StatusUnauthorized, Message: missingMsg})
			return "", false
		}
		return auth, true
	}
	requireAuthOrExec := func(w http.ResponseWriter, r *http.Request, missingOperatorMsg string) (string, bool) {
		auth := strings.TrimSpace(r.Header.Get("Authorization"))
		if requireExec {
			if r.Header.Get("Origin") != "" || auth == "" {
				respond(w, nil, &app.Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"})
				return "", false
			}
			return auth, true
		}
		if auth == "" && !s.requireOperatorAuth(w, r, false, missingOperatorMsg) {
			return "", false
		}
		return auth, true
	}

	// Remote & networking CLI routes.
	mux.HandleFunc("POST /remote", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "device management requires a local operator") {
			return
		}
		if s.Remote == nil {
			respond(w, nil, &app.Error{Status: 503, Message: "Remote networking is unavailable"})
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil {
			respond(w, nil, &app.Error{Status: http.StatusRequestEntityTooLarge, Message: "Request payload is too large"})
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))
		var peek struct {
			Action string `json:"action"`
			Cloud  *struct {
				ControlPlaneURL string `json:"controlPlaneUrl"`
			} `json:"cloud"`
		}
		peekErr := json.Unmarshal(raw, &peek)
		act := strings.TrimSpace(peek.Action)
		customControlPlane := peek.Cloud != nil && strings.TrimSpace(peek.Cloud.ControlPlaneURL) != ""
		if peekErr != nil || !isReadOnlyRemoteAction(act) || (act == "cloud_providers" && customControlPlane) {
			detail := "Run Lever remote management action"
			if act != "" {
				detail = fmt.Sprintf("Run lever remote action %q", act)
			}
			if act == "cloud_providers" && customControlPlane {
				detail = fmt.Sprintf("Query cloud providers from custom control plane %q", strings.TrimSpace(peek.Cloud.ControlPlaneURL))
			}
			if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{
				Title:  "Remote device management",
				Detail: detail,
			}) {
				return
			}
		}
		s.Remote.Handler().ServeHTTP(w, r)
	})
	mux.HandleFunc("GET /nodes", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "node listing requires a local operator") {
			return
		}
		if s.Remote == nil {
			respond(w, nil, &app.Error{Status: 503, Message: "Remote networking is unavailable"})
			return
		}
		respond(w, s.Remote.Nodes(), nil)
	})
	mux.HandleFunc("GET /nodes/{node}/{route...}", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "node tunneling requires a local operator") {
			return
		}
		if s.Remote == nil {
			respond(w, nil, &app.Error{Status: 503, Message: "Remote networking is unavailable"})
			return
		}
		nodeID := r.PathValue("node")
		route := r.PathValue("route")
		portStr, ok := parsePortTunnelRoute(route)
		if !ok || !strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "websocket") {
			respond(w, nil, &app.Error{Status: http.StatusForbidden, Message: "Only WebSocket port tunnel routes are allowed"})
			return
		}
		if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{
			Title:  "Open remote port tunnel",
			Detail: fmt.Sprintf("Connect tunnel to %s/%s", nodeID, route),
		}) {
			return
		}
		clearSocketDeadlines(w)
		if nodeID == s.App.Store.DeviceID || nodeID == "local" {
			r.SetPathValue("port", portStr)
			s.connectPort(w, r)
			return
		}
		s.Remote.RouteNode(w, r)
	})
	mux.HandleFunc("GET /ports", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "port discovery requires a local operator") {
			return
		}
		s.listPorts(w, r)
	})
	mux.HandleFunc("GET /remote/exposed-ports", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "exposed ports require a local operator") {
			return
		}
		s.exposedPorts(w, r)
	})
	mux.HandleFunc("PUT /remote/exposed-ports", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "exposed ports require a local operator") {
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
		if err != nil {
			respond(w, nil, &app.Error{Status: http.StatusRequestEntityTooLarge, Message: "Request payload is too large"})
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))
		var cfg model.ExposedPortsConfig
		_ = json.Unmarshal(raw, &cfg)
		if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{
			Title:  "Update exposed ports",
			Detail: fmt.Sprintf("Set exposed local ports: %v", cfg.Ports),
		}) {
			return
		}
		s.saveExposedPorts(w, r)
	})
	mux.HandleFunc("POST /remote/transfer", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "cross-node file transfer requires a local operator") {
			return
		}
		if s.Remote == nil {
			respond(w, nil, &app.Error{Status: 503, Message: "Remote networking is unavailable"})
			return
		}
		var in model.FileTransferRequest
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{
			Title:  "Cross-node file transfer",
			Detail: fmt.Sprintf("Transfer %s:%s -> %s:%s", in.SourceNode, in.SourcePath, in.DestNode, in.DestPath),
		}) {
			return
		}
		res, err := s.Remote.TransferFile(r.Context(), in)
		respond(w, res, err)
	})

	// Script CLI routes.
	mux.HandleFunc("POST /script/ask", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "script ask requires a local operator") {
			return
		}
		var in model.ScriptDecisionInput
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{
			Title:  "Create script ask prompt",
			Detail: strings.TrimSpace(in.Title),
		}) {
			return
		}
		// Clear localCLI's 10s ReadTimeout so blocking `lever ask` waits for user decision.
		_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
		res, err := a.AskScript(r.Context(), in)
		respond(w, res, err)
	})
	mux.HandleFunc("POST /script/notify", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "script notify requires a local operator") {
			return
		}
		var in struct {
			Title    string `json:"title"`
			Body     string `json:"body"`
			Severity string `json:"severity"`
		}
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{
			Title:  "Send Lever notification",
			Detail: strings.TrimSpace(in.Title),
		}) {
			return
		}
		res, err := a.SendScriptNotification(r.Context(), in.Title, in.Body, in.Severity)
		respond(w, res, err)
	})
	mux.HandleFunc("POST /script/decisions", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "script decisions require a local operator") {
			return
		}
		var in model.ScriptDecisionInput
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{
			Title:  "Create pending decision",
			Detail: strings.TrimSpace(in.Title),
		}) {
			return
		}
		res, err := a.CreateScriptDecision(r.Context(), in)
		respond(w, res, err)
	})
	mux.HandleFunc("GET /script/decisions", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "script decisions require a local operator") {
			return
		}
		res, err := a.ListScriptDecisions(r.Context(), r.URL.Query().Get("status"))
		respond(w, res, err)
	})
	mux.HandleFunc("GET /script/decisions/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "script decisions require a local operator") {
			return
		}
		res, err := a.GetScriptDecision(r.Context(), r.PathValue("id"))
		respond(w, res, err)
	})
	mux.HandleFunc("POST /script/decisions/{id}/withdraw", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "script decisions require a local operator") {
			return
		}
		id := r.PathValue("id")
		if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{
			Title:  "Withdraw pending decision",
			Detail: fmt.Sprintf("Withdraw decision %s", id),
		}) {
			return
		}
		res, err := a.WithdrawScriptDecision(r.Context(), id)
		respond(w, res, err)
	})

	// Agent & provider management CLI routes.
	mux.HandleFunc("GET /agents", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Agent management requires a local operator") {
			return
		}
		if r.URL.Query().Get("full") == "true" {
			where := " WHERE json_extract(data,'$.archived') IS NOT 1"
			if r.URL.Query().Get("archived") == "true" {
				where = ""
			}
			items, err := store.List[model.Agent](r.Context(), a.Store.DB, `SELECT data FROM agents`+where+` ORDER BY json_extract(data,'$.name') COLLATE NOCASE,id`)
			respond(w, items, err)
			return
		}
		type agent struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		items, err := store.List[agent](r.Context(), a.Store.DB, `SELECT json_object('id',id,'name',json_extract(data,'$.name'))
FROM agents WHERE json_extract(data,'$.archived') IS NOT 1 ORDER BY json_extract(data,'$.name') COLLATE NOCASE,id`)
		respond(w, items, err)
	})
	mux.HandleFunc("GET /agents/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Agent management requires a local operator") {
			return
		}
		agent, err := store.Get[model.Agent](r.Context(), a.Store.DB, "SELECT data FROM agents WHERE id=?", r.PathValue("id"))
		respond(w, agent, err)
	})
	mux.HandleFunc("POST /agents", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Agent management requires a local operator") {
			return
		}
		var raw json.RawMessage
		if err := readLimit(w, r, &raw, 2<<20); err != nil {
			respond(w, nil, err)
			return
		}
		if auth := strings.TrimSpace(r.Header.Get("Authorization")); auth != "" {
			var probe map[string]json.RawMessage
			if err := json.Unmarshal(raw, &probe); err != nil {
				respond(w, nil, &app.Error{Status: http.StatusBadRequest, Message: "Invalid JSON"})
				return
			}
			if _, hasProfile := probe["profile"]; !hasProfile {
				var input app.AgentCreateInput
				if err := json.Unmarshal(raw, &input); err != nil {
					respond(w, nil, &app.Error{Status: http.StatusBadRequest, Message: "Invalid JSON"})
					return
				}
				out, err := a.CreateAgentCLI(r.Context(), auth, input)
				respond(w, out, err)
				return
			}
		}
		var v model.Agent
		if err := json.Unmarshal(raw, &v); err != nil {
			respond(w, nil, &app.Error{Status: http.StatusBadRequest, Message: "Invalid JSON"})
			return
		}
		if v.ID != "" {
			respond(w, nil, &app.Error{Status: 400, Message: "Use PUT to edit an agent"})
			return
		}
		detail := fmt.Sprintf("Create Agent %q", strings.TrimSpace(v.Name))
		if v.Profile.Provider != "" {
			detail += " (" + v.Profile.Provider + ")"
		}
		if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{
			Title:  "Create Lever Agent",
			Detail: detail,
		}) {
			return
		}
		v, err := a.SaveAgent(r.Context(), v)
		respond(w, v, err)
	})
	mux.HandleFunc("PUT /agents/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Agent management requires a local operator") {
			return
		}
		var v model.Agent
		if err := read(w, r, &v); err != nil {
			respond(w, nil, err)
			return
		}
		v.ID = r.PathValue("id")
		if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{
			Title:  "Update Lever Agent",
			Detail: fmt.Sprintf("Update Agent %s (%q)", v.ID, strings.TrimSpace(v.Name)),
		}) {
			return
		}
		v, err := a.SaveAgent(r.Context(), v)
		respond(w, v, err)
	})

	// Shared project management CLI routes.
	mux.HandleFunc("GET /projects", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Project management requires a local operator") {
			return
		}
		items, err := a.Projects(r.Context())
		respond(w, items, err)
	})
	mux.HandleFunc("GET /projects/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Project management requires a local operator") {
			return
		}
		project, err := store.Get[model.Project](r.Context(), a.Store.DB, "SELECT data FROM projects WHERE id=?", r.PathValue("id"))
		respond(w, project, err)
	})
	mux.HandleFunc("POST /projects", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Project management requires a local operator") {
			return
		}
		var v model.Project
		if err := read(w, r, &v); err != nil {
			respond(w, nil, err)
			return
		}
		if v.ID != "" {
			respond(w, nil, &app.Error{Status: http.StatusBadRequest, Message: "Use PUT to edit a project"})
			return
		}
		if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{
			Title:  "Create Lever Project",
			Detail: fmt.Sprintf("Create shared project %q", strings.TrimSpace(v.Name)),
		}) {
			return
		}
		v, err := a.SaveProject(r.Context(), v)
		respond(w, v, err)
	})
	mux.HandleFunc("PUT /projects/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Project management requires a local operator") {
			return
		}
		var v model.Project
		if err := read(w, r, &v); err != nil {
			respond(w, nil, err)
			return
		}
		v.ID = r.PathValue("id")
		if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{
			Title:  "Update Lever Project",
			Detail: fmt.Sprintf("Update shared project %s (%q)", v.ID, strings.TrimSpace(v.Name)),
		}) {
			return
		}
		v, err := a.SaveProject(r.Context(), v)
		respond(w, v, err)
	})
	mux.HandleFunc("DELETE /projects/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Project management requires a local operator") {
			return
		}
		id := r.PathValue("id")
		if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{
			Title:  "Delete Lever Project",
			Detail: fmt.Sprintf("Delete shared project %s", id),
		}) {
			return
		}
		respond(w, map[string]bool{"deleted": true}, a.DeleteProject(r.Context(), id))
	})

	mux.HandleFunc("GET /providers", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Provider queries require a local operator") {
			return
		}
		items, err := a.Providers(r.Context(), r.URL.Query().Get("login") == "true")
		respond(w, items, err)
	})
	mux.HandleFunc("GET /providers/{id}/models", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Provider queries require a local operator") {
			return
		}
		catalog, err := a.Catalog(r.Context(), r.PathValue("id"), r.URL.Query().Get("cwd"), r.URL.Query().Get("refresh") == "true")
		respond(w, catalog, err)
	})

	// Unified Issue CLI routes.
	mux.HandleFunc("POST /agents/{id}/issues", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Issue commands require a local operator") {
			return
		}
		var input model.WorkItemInput
		if err := readLimit(w, r, &input, 256<<10); err != nil {
			respond(w, nil, err)
			return
		}
		agentID := r.PathValue("id")
		if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{
			Title:  "Create issue",
			Detail: fmt.Sprintf("Create issue %q for Agent %s", strings.TrimSpace(input.Title), agentID),
		}) {
			return
		}
		item, err := a.CreateAgentIssue(r.Context(), agentID, nil, input)
		respond(w, item, err)
	})
	mux.HandleFunc("POST /issues", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Issue commands require a local operator") {
			return
		}
		var input model.IssueCreate
		if err := readLimit(w, r, &input, 256<<10); err != nil {
			respond(w, nil, err)
			return
		}
		if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{
			Title:  "Create issue",
			Detail: fmt.Sprintf("Create issue %q", strings.TrimSpace(input.Title)),
		}) {
			return
		}
		item, err := a.CreateIssue(r.Context(), input)
		respond(w, item, err)
	})
	mux.HandleFunc("GET /issues", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Issue commands require a local operator") {
			return
		}
		items, err := a.Issues(r.Context())
		if err != nil {
			respond(w, nil, err)
			return
		}
		agentID := strings.TrimSpace(r.URL.Query().Get("agent"))
		sourceKind := strings.TrimSpace(r.URL.Query().Get("source_kind"))
		status := strings.TrimSpace(r.URL.Query().Get("status"))
		boardStatus := strings.TrimSpace(r.URL.Query().Get("board_status"))
		doneRaw := strings.TrimSpace(r.URL.Query().Get("done"))
		archivedRaw := strings.TrimSpace(r.URL.Query().Get("archived"))
		var filterDone, filterArchived *bool
		if doneRaw != "" {
			v, err := strconv.ParseBool(doneRaw)
			if err != nil {
				respond(w, nil, &app.Error{Status: http.StatusBadRequest, Message: "done must be true or false"})
				return
			}
			filterDone = &v
		}
		if archivedRaw != "" {
			v, err := strconv.ParseBool(archivedRaw)
			if err != nil {
				respond(w, nil, &app.Error{Status: http.StatusBadRequest, Message: "archived must be true or false"})
				return
			}
			filterArchived = &v
		}
		if agentID != "" || sourceKind != "" || status != "" || boardStatus != "" || filterDone != nil || filterArchived != nil {
			filtered := make([]model.Issue, 0, len(items))
			for _, item := range items {
				if agentID != "" && item.AssigneeAgentID != agentID && item.CreatedByAgentID != agentID {
					continue
				}
				if sourceKind != "" && string(item.SourceKind) != sourceKind {
					continue
				}
				if status != "" && string(item.Status) != status {
					continue
				}
				if boardStatus != "" && string(item.BoardStatus) != boardStatus {
					continue
				}
				if filterDone != nil && item.Done != *filterDone {
					continue
				}
				if filterArchived != nil && item.Archived != *filterArchived {
					continue
				}
				filtered = append(filtered, item)
			}
			items = filtered
		}
		respond(w, items, nil)
	})
	mux.HandleFunc("GET /issues/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Issue commands require a local operator") {
			return
		}
		item, err := a.Issue(r.Context(), r.PathValue("id"))
		respond(w, item, err)
	})
	mux.HandleFunc("PATCH /issues/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Issue commands require a local operator") {
			return
		}
		var input model.IssueUpdate
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		id := r.PathValue("id")
		if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{
			Title:  "Update issue",
			Detail: fmt.Sprintf("Update issue %s", id),
		}) {
			return
		}
		item, err := a.UpdateIssue(r.Context(), id, input)
		respond(w, item, err)
	})
	mux.HandleFunc("DELETE /issues/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Issue commands require a local operator") {
			return
		}
		id := r.PathValue("id")
		if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{
			Title:  "Delete issue",
			Detail: fmt.Sprintf("Delete issue %s", id),
		}) {
			return
		}
		respond(w, map[string]bool{"deleted": true}, a.DeleteIssue(r.Context(), id))
	})
	mux.HandleFunc("POST /issues/{id}/dispatch", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Issue commands require a local operator") {
			return
		}
		var input model.IssueDispatchInput
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		id := r.PathValue("id")
		if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{
			Title:  "Dispatch issue",
			Detail: fmt.Sprintf("Dispatch issue %s to Agent %s", id, strings.TrimSpace(input.AgentID)),
		}) {
			return
		}
		res, err := a.DispatchIssue(r.Context(), id, input)
		respond(w, res, err)
	})

	// Task sources CLI routes.
	mux.HandleFunc("GET /task-sources/types", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Task source commands require a local operator") {
			return
		}
		plugins, err := a.Plugins(r.Context())
		if err != nil {
			respond(w, nil, err)
			return
		}
		types := make([]cliTaskSourceType, 0)
		for _, p := range plugins {
			if !p.Installed {
				continue
			}
			for _, ts := range p.Manifest.Contributes.TaskSources {
				types = append(types, cliTaskSourceType{
					PluginID:       p.ID,
					PluginName:     p.Manifest.Name,
					PluginEnabled:  p.Enabled,
					ContributionID: ts.ID,
					Name:           ts.Name,
					Driver:         ts.Driver,
					MultiInstance:  ts.MultiInstance,
					CustomName:     ts.CustomName,
				})
			}
		}
		respond(w, types, nil)
	})
	mux.HandleFunc("GET /task-sources", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Task source commands require a local operator") {
			return
		}
		items, err := a.TaskSources(r.Context())
		if err != nil {
			respond(w, nil, err)
			return
		}
		pluginID := strings.TrimSpace(r.URL.Query().Get("plugin"))
		contributionID := strings.TrimSpace(r.URL.Query().Get("contribution"))
		enabledRaw := strings.TrimSpace(r.URL.Query().Get("enabled"))
		var filterEnabled *bool
		if enabledRaw != "" {
			v, err := strconv.ParseBool(enabledRaw)
			if err != nil {
				respond(w, nil, &app.Error{Status: http.StatusBadRequest, Message: "enabled must be true or false"})
				return
			}
			filterEnabled = &v
		}
		if pluginID != "" || contributionID != "" || filterEnabled != nil {
			filtered := make([]model.TaskSource, 0, len(items))
			for _, item := range items {
				if pluginID != "" && item.PluginID != pluginID {
					continue
				}
				if contributionID != "" && item.ContributionID != contributionID {
					continue
				}
				if filterEnabled != nil && item.Enabled != *filterEnabled {
					continue
				}
				filtered = append(filtered, item)
			}
			items = filtered
		}
		respond(w, items, nil)
	})
	mux.HandleFunc("GET /task-sources/lark-preview", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Task source commands require a local operator") {
			return
		}
		preview, err := a.LarkTaskPreview(r.Context(), strings.TrimSpace(r.URL.Query().Get("sourceId")))
		respond(w, preview, err)
	})
	mux.HandleFunc("POST /task-sources/inspect", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Task source commands require a local operator") {
			return
		}
		var input model.TaskSourceInspectRequest
		if err := readLimit(w, r, &input, 512<<10); err != nil {
			respond(w, nil, err)
			return
		}
		result, err := a.InspectTaskSource(r.Context(), input)
		respond(w, result, err)
	})
	mux.HandleFunc("POST /task-sources/preview", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Task source commands require a local operator") {
			return
		}
		var input model.TaskSourcePreviewRequest
		if err := readLimit(w, r, &input, 512<<10); err != nil {
			respond(w, nil, err)
			return
		}
		result, err := a.PreviewTaskSource(r.Context(), input)
		respond(w, result, err)
	})
	mux.HandleFunc("GET /task-sources/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Task source commands require a local operator") {
			return
		}
		source, err := a.TaskSource(r.Context(), r.PathValue("id"))
		respond(w, source, err)
	})
	mux.HandleFunc("POST /task-sources", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Task source commands require a local operator") {
			return
		}
		var input model.TaskSourceCreate
		if err := readLimit(w, r, &input, 512<<10); err != nil {
			respond(w, nil, err)
			return
		}
		detail := fmt.Sprintf("Add task source %s/%s", strings.TrimSpace(input.PluginID), strings.TrimSpace(input.ContributionID))
		if target := strings.TrimSpace(input.Target); target != "" {
			detail += fmt.Sprintf(" (%s)", target)
		} else if name := strings.TrimSpace(input.Name); name != "" {
			detail += fmt.Sprintf(" (%s)", name)
		}
		if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{
			Title:  "Add task source",
			Detail: detail,
		}) {
			return
		}
		source, err := a.AddTaskSource(r.Context(), input)
		respond(w, source, err)
	})
	mux.HandleFunc("PUT /task-sources/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Task source commands require a local operator") {
			return
		}
		var input model.TaskSourceUpdate
		if err := readLimit(w, r, &input, 512<<10); err != nil {
			respond(w, nil, err)
			return
		}
		id := r.PathValue("id")
		if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{
			Title:  "Update task source",
			Detail: fmt.Sprintf("Update task source %s", id),
		}) {
			return
		}
		if err := a.UpdateTaskSource(r.Context(), id, input); err != nil {
			respond(w, nil, err)
			return
		}
		updated, err := a.TaskSource(r.Context(), id)
		respond(w, updated, err)
	})
	mux.HandleFunc("POST /task-sources/{id}/sync", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Task source commands require a local operator") {
			return
		}
		id := r.PathValue("id")
		if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{
			Title:  "Sync task source",
			Detail: fmt.Sprintf("Trigger sync for task source %s", id),
		}) {
			return
		}
		if err := a.RequestTaskSync(r.Context(), id); err != nil {
			respond(w, nil, err)
			return
		}
		source, err := a.TaskSource(r.Context(), id)
		respond(w, source, err)
	})
	mux.HandleFunc("DELETE /task-sources/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Task source commands require a local operator") {
			return
		}
		id := r.PathValue("id")
		if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{
			Title:  "Delete task source",
			Detail: fmt.Sprintf("Remove task source %s", id),
		}) {
			return
		}
		respond(w, map[string]bool{"deleted": true}, a.RemoveTaskSource(r.Context(), id))
	})

	// Notes CLI routes.
	mux.HandleFunc("GET /notes", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Notes commands require a local operator") {
			return
		}
		notes, err := a.TaskNotes(r.Context())
		respond(w, notes, err)
	})
	mux.HandleFunc("GET /notes/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Notes commands require a local operator") {
			return
		}
		note, err := a.TaskNote(r.Context(), r.PathValue("id"))
		respond(w, note, err)
	})
	mux.HandleFunc("POST /notes", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Notes commands require a local operator") {
			return
		}
		var input model.TaskNote
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{
			Title:  "Create note",
			Detail: fmt.Sprintf("Create note %q", strings.TrimSpace(input.Title)),
		}) {
			return
		}
		note, err := a.CreateTaskNote(r.Context(), input)
		respond(w, note, err)
	})
	mux.HandleFunc("PATCH /notes/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Notes commands require a local operator") {
			return
		}
		var patch struct {
			Title      *string `json:"title,omitempty"`
			Project    *string `json:"project,omitempty"`
			Text       *string `json:"text,omitempty"`
			AppendText *string `json:"appendText,omitempty"`
		}
		if err := readLimit(w, r, &patch, 2<<20); err != nil {
			respond(w, nil, err)
			return
		}
		id := r.PathValue("id")
		if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{
			Title:  "Update note",
			Detail: fmt.Sprintf("Update note %s", id),
		}) {
			return
		}
		existing, err := a.TaskNote(r.Context(), id)
		if err != nil {
			respond(w, nil, err)
			return
		}
		next := existing
		next.Base = &model.TaskNoteBase{
			Title:    existing.Title,
			Project:  existing.Project,
			Markdown: existing.Markdown,
		}
		if patch.Title != nil {
			next.Title = strings.TrimSpace(*patch.Title)
		}
		if patch.Project != nil {
			next.Project = strings.TrimSpace(*patch.Project)
		}
		if patch.Text != nil {
			next.Markdown = *patch.Text
		} else if patch.AppendText != nil {
			addition := strings.TrimLeft(*patch.AppendText, "\r\n")
			if strings.TrimSpace(existing.Markdown) == "" {
				next.Markdown = addition
			} else if addition != "" {
				next.Markdown = strings.TrimRight(existing.Markdown, "\r\n") + "\n\n" + addition
			}
		}
		saved, err := a.SaveTaskNote(r.Context(), id, next)
		respond(w, saved, err)
	})

	// Automation CLI routes.
	mux.HandleFunc("GET /automations", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Automation commands require a local operator") {
			return
		}
		if r.URL.Query().Get("full") == "true" {
			plans, err := a.Automations(r.Context())
			for i := range plans {
				s.setAutomationEventURL(&plans[i])
			}
			respond(w, plans, err)
			return
		}
		type automation struct {
			ID            string `json:"id"`
			Name          string `json:"name"`
			Trigger       string `json:"trigger"`
			Enabled       bool   `json:"enabled"`
			AcceptsEvents bool   `json:"acceptsEvents"`
		}
		items, err := store.List[automation](r.Context(), a.Store.DB, `SELECT json_object(
'id',id,
'name',COALESCE(json_extract(data,'$.name'),''),
'trigger',COALESCE(json_extract(data,'$.trigger.kind'),''),
'enabled',json(CASE state WHEN 'active' THEN 'true' ELSE 'false' END),
'acceptsEvents',json(CASE WHEN event_token<>'' THEN 'true' ELSE 'false' END)
) FROM automations WHERE state<>'archived' ORDER BY rowid DESC`)
		respond(w, items, err)
	})
	mux.HandleFunc("GET /automations/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Automation commands require a local operator") {
			return
		}
		plan, err := a.Automation(r.Context(), r.PathValue("id"))
		if err == nil {
			s.setAutomationEventURL(&plan)
		}
		respond(w, plan, err)
	})
	saveAutomation := func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Automation commands require a local operator") {
			return
		}
		var input model.AutomationInput
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		id := r.PathValue("id")
		title := "Create automation"
		if id != "" {
			title = "Update automation"
		}
		detail := fmt.Sprintf("%s %q", title, strings.TrimSpace(input.Name))
		if input.Trigger.Kind != "" {
			detail += " (" + input.Trigger.Kind + ")"
		}
		if input.Selection != nil && strings.TrimSpace(input.Selection.Permission) != "" {
			detail += " [" + strings.TrimSpace(input.Selection.Permission) + "]"
		}
		if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{
			Title:  title,
			Detail: detail,
		}) {
			return
		}
		plan, err := a.SaveAutomation(r.Context(), id, input)
		if err == nil {
			s.setAutomationEventURL(&plan)
		}
		respond(w, plan, err)
	}
	mux.HandleFunc("POST /automations", saveAutomation)
	mux.HandleFunc("PUT /automations/{id}", saveAutomation)
	mux.HandleFunc("PATCH /automations/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Automation commands require a local operator") {
			return
		}
		var input struct {
			Enabled       *bool `json:"enabled"`
			MemoryEnabled *bool `json:"memoryEnabled"`
		}
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		if input.Enabled == nil && input.MemoryEnabled == nil {
			respond(w, nil, &app.Error{Status: 400, Message: "Choose whether the automation or its memory is enabled"})
			return
		}
		id := r.PathValue("id")
		if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{
			Title:  "Update automation",
			Detail: fmt.Sprintf("Update automation %s", id),
		}) {
			return
		}
		out := map[string]bool{}
		if input.Enabled != nil {
			if err := a.SetAutomationEnabled(r.Context(), id, *input.Enabled); err != nil {
				respond(w, nil, err)
				return
			}
			out["enabled"] = *input.Enabled
		}
		if input.MemoryEnabled != nil {
			if err := a.SetAutomationMemoryEnabled(r.Context(), id, *input.MemoryEnabled); err != nil {
				respond(w, nil, err)
				return
			}
			out["memoryEnabled"] = *input.MemoryEnabled
		}
		respond(w, out, nil)
	})
	mux.HandleFunc("GET /automations/{id}/memory", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Automation commands require a local operator") {
			return
		}
		v, err := a.AutomationMemory(r.Context(), r.PathValue("id"))
		respond(w, v, err)
	})
	mux.HandleFunc("PUT /automations/{id}/memory", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Automation commands require a local operator") {
			return
		}
		var in model.AutomationMemoryUpdate
		if err := readLimit(w, r, &in, 64<<10); err != nil {
			respond(w, nil, err)
			return
		}
		id := r.PathValue("id")
		if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{
			Title:  "Update automation memory",
			Detail: fmt.Sprintf("Update MEMORY.md for automation %s", id),
		}) {
			return
		}
		v, err := a.SaveAutomationMemory(r.Context(), id, in.Content)
		respond(w, v, err)
	})
	mux.HandleFunc("DELETE /automations/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Automation commands require a local operator") {
			return
		}
		id := r.PathValue("id")
		if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{
			Title:  "Archive automation",
			Detail: fmt.Sprintf("Archive automation %s", id),
		}) {
			return
		}
		err := a.ArchiveAutomation(r.Context(), id)
		respond(w, map[string]bool{"archived": true}, err)
	})
	mux.HandleFunc("POST /automations/{id}/run", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Automation commands require a local operator") {
			return
		}
		var input struct {
			CommandID string `json:"commandId"`
			TargetID  string `json:"targetId"`
		}
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		id := r.PathValue("id")
		if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{
			Title:  "Run automation",
			Detail: fmt.Sprintf("Trigger automation %s now", id),
		}) {
			return
		}
		err := a.RunAutomationNow(r.Context(), id, input.CommandID, input.TargetID)
		respond(w, map[string]bool{"started": true}, err)
	})
	mux.HandleFunc("GET /automations/{id}/history", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Automation commands require a local operator") {
			return
		}
		history, err := a.AutomationRuns(r.Context(), r.PathValue("id"))
		respond(w, history, err)
	})
	mux.HandleFunc("GET /automation-runs", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Automation commands require a local operator") {
			return
		}
		limit := 50
		if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > 300 {
				respond(w, nil, &app.Error{Status: http.StatusBadRequest, Message: "limit must be between 1 and 300"})
				return
			}
			limit = n
		}
		runs, err := a.AllAutomationRuns(r.Context(), limit)
		respond(w, runs, err)
	})
	mux.HandleFunc("POST /automations/{id}/events", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Automation commands require a local operator") {
			return
		}
		var payload json.RawMessage
		if err := readLimit(w, r, &payload, app.MaxAutomationEventBytes); err != nil {
			respond(w, nil, err)
			return
		}
		id := r.PathValue("id")
		if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{
			Title:  "Emit automation event",
			Detail: fmt.Sprintf("Emit event to automation %s", id),
		}) {
			return
		}
		err := a.AppendLocalAutomationEvent(r.Context(), id, r.Header.Get("Idempotency-Key"), payload)
		respond(w, map[string]bool{"accepted": true}, err)
	})

	// Chat, run & event CLI routes.
	mux.HandleFunc("GET /chats", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Chat listing requires a local operator") {
			return
		}
		type chat struct {
			ID        string `json:"id"`
			AgentID   string `json:"agentId"`
			AgentName string `json:"agentName,omitempty"`
			Title     string `json:"title"`
			Source    string `json:"source"`
			UpdatedAt string `json:"updatedAt"`
		}
		agentID := strings.TrimSpace(r.URL.Query().Get("agent"))
		limit := 20
		if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > 100 {
				respond(w, nil, &app.Error{Status: http.StatusBadRequest, Message: "limit must be between 1 and 100"})
				return
			}
			limit = n
		}
		items, err := store.List[chat](r.Context(), a.Store.DB, `SELECT json_object(
'id',c.id,
'agentId',c.agent_id,
'agentName',COALESCE(json_extract(a.data,'$.name'),''),
'title',COALESCE(json_extract(c.data,'$.title'),''),
'source',COALESCE(json_extract(c.data,'$.source'),''),
'updatedAt',COALESCE(json_extract(c.data,'$.updatedAt'),'')
) FROM chats c LEFT JOIN agents a ON a.id=c.agent_id
WHERE (?='' OR c.agent_id=?)
AND (?3='' OR (json_extract(c.data,'$.updatedAt'),c.rowid) <
 (SELECT json_extract(data,'$.updatedAt'),rowid FROM chats WHERE id=?3))
ORDER BY json_extract(c.data,'$.updatedAt') DESC, c.rowid DESC LIMIT ?4`, agentID, agentID, r.URL.Query().Get("before"), limit)
		respond(w, items, err)
	})
	mux.HandleFunc("POST /chats", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Chat management requires a local operator") {
			return
		}
		var in struct {
			AgentID string `json:"agentId"`
			Title   string `json:"title"`
		}
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{
			Title:  "Create chat",
			Detail: fmt.Sprintf("Create chat %q for Agent %s", strings.TrimSpace(in.Title), strings.TrimSpace(in.AgentID)),
		}) {
			return
		}
		v, err := a.CreateChat(r.Context(), in.AgentID, in.Title)
		respond(w, v, err)
	})
	mux.HandleFunc("POST /messages", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Sending messages via CLI requires a local operator") {
			return
		}
		s.sendCLIMessage(w, r)
	})
	mux.HandleFunc("GET /runs/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Run commands require a local operator") {
			return
		}
		view, err := s.cliRunView(r.Context(), r.PathValue("id"))
		respond(w, view, err)
	})
	mux.HandleFunc("GET /runs/{id}/wait", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Run commands require a local operator") {
			return
		}
		_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
		runID := r.PathValue("id")
		var timeoutCh <-chan time.Time
		if raw := strings.TrimSpace(r.URL.Query().Get("timeout")); raw != "" {
			dur, err := time.ParseDuration(raw)
			if err != nil || dur < 0 {
				respond(w, nil, &app.Error{Status: http.StatusBadRequest, Message: "Invalid timeout duration"})
				return
			}
			if dur > 0 {
				timer := time.NewTimer(dur)
				defer timer.Stop()
				timeoutCh = timer.C
			}
		}
		ch, unsubscribe := a.Store.Subscribe()
		defer unsubscribe()
		for {
			view, err := s.cliRunView(r.Context(), runID)
			if err != nil {
				respond(w, nil, err)
				return
			}
			// A confirmed Steer belongs to its target turn. Unknown delivery
			// must not be retried or reported as successful.
			if view.Status == "steered" && view.Error == "" && view.SteerRunID != "" && view.SteerRunID != runID && runID == r.PathValue("id") {
				runID = view.SteerRunID
				continue
			}
			if isCLIWaitDone(view) {
				respond(w, view, nil)
				return
			}
			select {
			case <-ch:
			case <-timeoutCh:
				respond(w, nil, &app.Error{Status: http.StatusRequestTimeout, Message: "Timed out waiting for run " + runID})
				return
			case <-r.Context().Done():
				return
			}
		}
	})
	mux.HandleFunc("POST /runs/{id}/stop", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Run commands require a local operator") {
			return
		}
		id := r.PathValue("id")
		if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{
			Title:  "Stop Lever run",
			Detail: fmt.Sprintf("Stop run %s", id),
		}) {
			return
		}
		respond(w, map[string]bool{"accepted": true}, a.Stop(r.Context(), id))
	})
	mux.HandleFunc("POST /runs/{id}/finish-waiting", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Run commands require a local operator") {
			return
		}
		id := r.PathValue("id")
		if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{
			Title:  "Finish waiting on background commands",
			Detail: fmt.Sprintf("Finish waiting on run %s", id),
		}) {
			return
		}
		respond(w, map[string]bool{"accepted": true}, a.FinishWaiting(r.Context(), id))
	})
	mux.HandleFunc("POST /runs/{id}/pause", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Run commands require a local operator") {
			return
		}
		id := r.PathValue("id")
		if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{
			Title:  "Pause Lever run",
			Detail: fmt.Sprintf("Pause run %s", id),
		}) {
			return
		}
		respond(w, map[string]bool{"accepted": true}, a.Pause(r.Context(), id))
	})
	mux.HandleFunc("POST /runs/{id}/resume", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Run commands require a local operator") {
			return
		}
		var in struct {
			NativeTurnID string `json:"nativeTurnId"`
		}
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		id := r.PathValue("id")
		if !s.requireOperatorWriteApproval(w, r, app.CLIAccessAction{
			Title:  "Resume Lever run",
			Detail: fmt.Sprintf("Resume run %s", id),
		}) {
			return
		}
		respond(w, map[string]bool{"accepted": true}, a.Resume(r.Context(), id, in.NativeTurnID))
	})
	mux.HandleFunc("POST /requests/{id}/answer", func(w http.ResponseWriter, r *http.Request) {
		if requireExec || strings.TrimSpace(r.Header.Get("Authorization")) != "" {
			respond(w, nil, &app.Error{Status: http.StatusForbidden, Message: "Request approval commands require a local operator"})
			return
		}
		if !s.requireStrictOperatorAuth(w, r, "Request approval commands require a local operator") {
			return
		}
		var v model.Answer
		if err := read(w, r, &v); err != nil {
			respond(w, nil, err)
			return
		}
		id := r.PathValue("id")
		pending, err := store.Get[model.Request](r.Context(), a.Store.ReadDB(), "SELECT data FROM requests WHERE id=?", id)
		if err != nil {
			respond(w, nil, err)
			return
		}
		if pending.Kind != "question" && len(v.Answers) > 0 {
			respond(w, nil, cliInvalid("Permission requests require an explicit approve or deny"))
			return
		}
		respond(w, map[string]bool{"accepted": true}, a.Answer(r.Context(), id, v))
	})
	mux.HandleFunc("GET /events", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, requireExec, "Event streaming requires a local operator") {
			return
		}
		_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
		flusher, ok := w.(http.Flusher)
		if !ok {
			respond(w, nil, &app.Error{Status: http.StatusInternalServerError, Message: "Streaming unavailable"})
			return
		}
		q := r.URL.Query()
		var cursor int64
		if raw := strings.TrimSpace(q.Get("after")); raw != "" {
			v, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || v < 0 {
				respond(w, nil, &app.Error{Status: http.StatusBadRequest, Message: "after must be a non-negative integer"})
				return
			}
			cursor = v
		} else {
			if err := a.Store.DB.QueryRowContext(r.Context(), "SELECT COALESCE(MAX(sequence),0) FROM events").Scan(&cursor); err != nil {
				respond(w, nil, err)
				return
			}
		}
		var limit int
		if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
			v, err := strconv.Atoi(raw)
			if err != nil || v < 1 {
				respond(w, nil, &app.Error{Status: http.StatusBadRequest, Message: "limit must be a positive integer"})
				return
			}
			limit = v
		}
		var timeoutCh <-chan time.Time
		if raw := strings.TrimSpace(q.Get("timeout")); raw != "" {
			dur, err := time.ParseDuration(raw)
			if err != nil || dur < 0 {
				respond(w, nil, &app.Error{Status: http.StatusBadRequest, Message: "Invalid timeout duration"})
				return
			}
			if dur > 0 {
				timer := time.NewTimer(dur)
				defer timer.Stop()
				timeoutCh = timer.C
			}
		}
		var types []string
		if raw := strings.TrimSpace(q.Get("type")); raw != "" {
			for _, part := range strings.Split(raw, ",") {
				if part = strings.TrimSpace(part); part != "" {
					types = append(types, part)
				}
			}
		}
		chatFilter := strings.TrimSpace(q.Get("chat"))
		ch, unsubscribe := a.Store.Subscribe()
		defer unsubscribe()
		w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		flusher.Flush()
		sent := 0
		for {
			page, err := a.Store.ReplayPage(r.Context(), cursor)
			if err != nil {
				return
			}
			cursor = page.Cursor
			events := slices.DeleteFunc(page.Events, func(event model.Event) bool {
				return (len(types) > 0 && !slices.Contains(types, event.Type)) || (chatFilter != "" && event.ChatID != chatFilter)
			})
			if page.Reset {
				events = []model.Event{{Type: "reset", Sequence: cursor}}
			} else {
				var err error
				events, err = a.Store.HydrateEvents(r.Context(), events, false)
				if err != nil {
					return
				}
			}
			for _, event := range events {
				if _, err := fmt.Fprintln(w, store.JSON(event)); err != nil {
					return
				}
				flusher.Flush()
				sent++
				if limit > 0 && sent >= limit {
					return
				}
			}
			if page.Full {
				continue
			}
			select {
			case <-ch:
			case <-timeoutCh:
				return
			case <-r.Context().Done():
				return
			}
		}
	})

	// Session-scoped & dual-mode CLI routes.
	mux.HandleFunc("GET /topics", func(w http.ResponseWriter, r *http.Request) {
		s.handleListTopicsCLI(w, r, requireExec)
	})
	mux.HandleFunc("POST /topics", func(w http.ResponseWriter, r *http.Request) {
		s.handleCreateTopicsCLI(w, r, requireExec)
	})
	mux.HandleFunc("POST /topics/reply", func(w http.ResponseWriter, r *http.Request) {
		if !s.requireOperatorAuth(w, r, true, "Topic replies require an execution capability") {
			return
		}
		var input app.TopicReplyInput
		if err := readLimit(w, r, &input, 128<<10); err != nil {
			respond(w, nil, err)
			return
		}
		out, err := s.App.ReplyTopicCLI(r.Context(), r.Header.Get("Authorization"), input)
		respond(w, out, err)
	})
	mux.HandleFunc("GET /evidences", func(w http.ResponseWriter, r *http.Request) {
		s.handleListEvidencesCLI(w, r, requireExec)
	})
	mux.HandleFunc("PUT /evidences", func(w http.ResponseWriter, r *http.Request) {
		s.handleUpsertEvidenceCLI(w, r, requireExec)
	})
	mux.HandleFunc("DELETE /evidences", func(w http.ResponseWriter, r *http.Request) {
		s.handleRemoveEvidenceCLI(w, r, requireExec)
	})
	mux.HandleFunc("POST /context/find", func(w http.ResponseWriter, r *http.Request) {
		auth, ok := requireAuthOrExec(w, r, "Context lookup requires a local operator or execution capability")
		if !ok {
			return
		}
		var input app.FindContextCLIInput
		if err := readLimit(w, r, &input, 32<<10); err != nil {
			respond(w, nil, err)
			return
		}
		out, err := a.FindChatContextCLI(r.Context(), auth, input)
		respond(w, out, err)
	})
	mux.HandleFunc("GET /resources", func(w http.ResponseWriter, r *http.Request) {
		auth, ok := requireAuthOrExec(w, r, "Resource lookup requires a local operator or execution capability")
		if !ok {
			return
		}
		out, err := a.ResourceSourcesCLI(r.Context(), auth)
		respond(w, out, err)
	})
	mux.HandleFunc("POST /resources/query", func(w http.ResponseWriter, r *http.Request) {
		auth, ok := requireAuthOrExec(w, r, "Resource lookup requires a local operator or execution capability")
		if !ok {
			return
		}
		var input model.ResourceQueryInput
		if err := readLimit(w, r, &input, 32<<10); err != nil {
			respond(w, nil, err)
			return
		}
		out, err := a.QueryResourceSourceCLI(r.Context(), auth, input)
		respond(w, out, err)
	})
	mux.HandleFunc("POST /resources/read", func(w http.ResponseWriter, r *http.Request) {
		auth, ok := requireAuthOrExec(w, r, "Resource reading requires a local operator or execution capability")
		if !ok {
			return
		}
		var input model.ResourceReadInput
		if err := readLimit(w, r, &input, 16<<10); err != nil {
			respond(w, nil, err)
			return
		}
		out, err := a.ReadResourceDocumentCLI(r.Context(), auth, input)
		respond(w, out, err)
	})
	mux.HandleFunc("GET /larkx/status", func(w http.ResponseWriter, r *http.Request) {
		auth, ok := requireAuthOrExec(w, r, "Larkx status requires a local operator or execution capability")
		if !ok {
			return
		}
		out, err := a.LarkxStatusCLI(r.Context(), auth)
		respond(w, out, err)
	})
	mux.HandleFunc("GET /larkx/chats", func(w http.ResponseWriter, r *http.Request) {
		auth, ok := requireAuthOrExec(w, r, "Listing Larkx chats requires a local operator or execution capability")
		if !ok {
			return
		}
		limit := 0
		if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > 50 {
				respond(w, nil, &app.Error{Status: http.StatusBadRequest, Message: "limit must be between 1 and 50"})
				return
			}
			limit = n
		}
		out, err := a.LarkxChatsCLI(r.Context(), auth, limit)
		respond(w, out, err)
	})
	mux.HandleFunc("GET /larkx/search", func(w http.ResponseWriter, r *http.Request) {
		auth, ok := requireAuthOrExec(w, r, "Searching Larkx contacts and groups requires a local operator or execution capability")
		if !ok {
			return
		}
		limit := 0
		if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > 50 {
				respond(w, nil, &app.Error{Status: http.StatusBadRequest, Message: "limit must be between 1 and 50"})
				return
			}
			limit = n
		}
		out, err := a.LarkxSearchCLI(r.Context(), auth, r.URL.Query().Get("q"), limit)
		respond(w, out, err)
	})
	mux.HandleFunc("POST /larkx/send", func(w http.ResponseWriter, r *http.Request) {
		auth, ok := requireAuthOrExec(w, r, "Sending Larkx messages requires a local operator or execution capability")
		if !ok {
			return
		}
		var input model.PersonalChannelSendInput
		if err := readLimit(w, r, &input, 128<<10); err != nil {
			respond(w, nil, err)
			return
		}
		if auth != "" {
			_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
		}
		out, err := a.LarkxSendCLI(r.Context(), auth, input)
		respond(w, out, err)
	})
	mux.HandleFunc("POST /context/read", func(w http.ResponseWriter, r *http.Request) {
		auth, ok := requireAuthOrExec(w, r, "Context reading requires a local operator or execution capability")
		if !ok {
			return
		}
		var input app.ReadContextCLIInput
		if err := readLimit(w, r, &input, 32<<10); err != nil {
			respond(w, nil, err)
			return
		}
		out, err := a.ReadChatContextCLI(r.Context(), auth, input)
		respond(w, out, err)
	})
	mux.HandleFunc("POST /context/reference", func(w http.ResponseWriter, r *http.Request) {
		auth, ok := requireExecCap(w, r, "Reading references requires an active execution capability")
		if !ok {
			return
		}
		var input app.ReadReferenceInput
		if err := readLimit(w, r, &input, 16<<10); err != nil {
			respond(w, nil, err)
			return
		}
		out, err := a.ReadReferenceCLI(r.Context(), auth, input)
		respond(w, out, err)
	})
	mux.HandleFunc("GET /memory", func(w http.ResponseWriter, r *http.Request) {
		auth, ok := requireAuthOrExec(w, r, "Memory reading requires a local operator or execution capability")
		if !ok {
			return
		}
		q := r.URL.Query()
		out, err := a.MemoryReadCLI(r.Context(), auth, q.Get("scope"), q.Get("agent"), q.Get("automation"))
		respond(w, out, err)
	})
	mux.HandleFunc("POST /memory/write", func(w http.ResponseWriter, r *http.Request) {
		auth, ok := requireAuthOrExec(w, r, "Memory writing requires a local operator or execution capability")
		if !ok {
			return
		}
		var input app.MemoryWriteInput
		if err := readLimit(w, r, &input, 64<<10); err != nil {
			respond(w, nil, err)
			return
		}
		if auth != "" {
			_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
		}
		out, err := a.MemoryWriteCLI(r.Context(), auth, input)
		respond(w, out, err)
	})
	mux.HandleFunc("POST /memory/review/utterances", func(w http.ResponseWriter, r *http.Request) {
		auth, ok := requireExecCap(w, r, "Memory review requires an active execution capability")
		if !ok {
			return
		}
		var input app.MemoryReviewUtterancesInput
		if err := readLimit(w, r, &input, 16<<10); err != nil {
			respond(w, nil, err)
			return
		}
		out, err := a.MemoryReviewUtterancesCLI(r.Context(), auth, input)
		respond(w, out, err)
	})
	mux.HandleFunc("POST /memory/review/suggest", func(w http.ResponseWriter, r *http.Request) {
		auth, ok := requireExecCap(w, r, "Memory suggestions require an active execution capability")
		if !ok {
			return
		}
		var input app.MemorySuggestInput
		if err := readLimit(w, r, &input, 32<<10); err != nil {
			respond(w, nil, err)
			return
		}
		out, err := a.MemorySuggestCLI(r.Context(), auth, input)
		respond(w, out, err)
	})
	mux.HandleFunc("POST /issues/propose", func(w http.ResponseWriter, r *http.Request) {
		auth, ok := requireExecCap(w, r, "Scoped issue creation requires an active execution capability")
		if !ok {
			return
		}
		var input model.WorkItemInput
		if err := readLimit(w, r, &input, 64<<10); err != nil {
			respond(w, nil, err)
			return
		}
		out, err := a.CreateAgentIssueCLI(r.Context(), auth, input)
		respond(w, out, err)
	})
	mux.HandleFunc("POST /browser/attach", func(w http.ResponseWriter, r *http.Request) {
		auth, ok := requireExecCap(w, r, "Browser connection requires an active execution")
		if !ok {
			return
		}
		dir, err := a.AttachBrowserCLI(r.Context(), auth)
		respond(w, map[string]string{"directory": dir}, err)
	})
	mux.HandleFunc("POST /task/complete", func(w http.ResponseWriter, r *http.Request) {
		auth, ok := requireExecCap(w, r, "Completing a task requires an active execution capability")
		if !ok {
			return
		}
		out, err := a.CompleteCurrentTaskCLI(r.Context(), auth)
		respond(w, out, err)
	})
	mux.HandleFunc("GET /transfer/nodes", func(w http.ResponseWriter, r *http.Request) {
		auth, ok := requireExecCap(w, r, "Listing transfer nodes requires an active execution capability")
		if !ok {
			return
		}
		out, err := a.FileTransferCLI(r.Context(), auth, app.FileTransferInput{Action: "list"})
		respond(w, out, err)
	})
	mux.HandleFunc("POST /transfer", func(w http.ResponseWriter, r *http.Request) {
		auth, ok := requireExecCap(w, r, "File transfer requires an active execution capability")
		if !ok {
			return
		}
		var input app.FileTransferInput
		if err := readLimit(w, r, &input, 32<<10); err != nil {
			respond(w, nil, err)
			return
		}
		_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
		out, err := a.FileTransferCLI(r.Context(), auth, input)
		respond(w, out, err)
	})
	mux.HandleFunc("POST /run/ask", func(w http.ResponseWriter, r *http.Request) {
		auth, ok := requireExecCap(w, r, "Run ask requires an active execution capability")
		if !ok {
			return
		}
		var input app.RunAskInput
		if err := readLimit(w, r, &input, 64<<10); err != nil {
			respond(w, nil, err)
			return
		}
		_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
		out, err := a.RunAskCLI(r.Context(), auth, input)
		respond(w, out, err)
	})
	mux.HandleFunc("POST /run/notify", func(w http.ResponseWriter, r *http.Request) {
		auth, ok := requireExecCap(w, r, "Run notifications require an active execution capability")
		if !ok {
			return
		}
		var input app.RunNotifyInput
		if r.ContentLength != 0 {
			if err := readLimit(w, r, &input, 64<<10); err != nil {
				respond(w, nil, err)
				return
			}
		}
		out, err := a.RunNotifyCLI(r.Context(), auth, input)
		respond(w, out, err)
	})
	mux.HandleFunc("POST /run/silence", func(w http.ResponseWriter, r *http.Request) {
		auth, ok := requireExecCap(w, r, "Run silencing requires an active execution capability")
		if !ok {
			return
		}
		out, err := a.RunSilenceCLI(r.Context(), auth)
		respond(w, out, err)
	})
	mux.HandleFunc("GET /watches", func(w http.ResponseWriter, r *http.Request) {
		auth, ok := requireExecCap(w, r, "Watch listing requires an active execution capability")
		if !ok {
			return
		}
		out, err := a.ListSessionWatchesCLI(r.Context(), auth)
		respond(w, out, err)
	})
	mux.HandleFunc("POST /watches", func(w http.ResponseWriter, r *http.Request) {
		auth, ok := requireExecCap(w, r, "Watch creation requires an active execution capability")
		if !ok {
			return
		}
		var input app.WatchCreateInput
		if err := readLimit(w, r, &input, 64<<10); err != nil {
			respond(w, nil, err)
			return
		}
		_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
		out, err := a.CreateSessionWatchCLI(r.Context(), auth, input)
		respond(w, out, err)
	})
	mux.HandleFunc("PATCH /watches/{id}", func(w http.ResponseWriter, r *http.Request) {
		auth, ok := requireExecCap(w, r, "Watch updates require an active execution capability")
		if !ok {
			return
		}
		var input app.WatchUpdateInput
		if err := readLimit(w, r, &input, 64<<10); err != nil {
			respond(w, nil, err)
			return
		}
		_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
		out, err := a.UpdateSessionWatchCLI(r.Context(), auth, r.PathValue("id"), input)
		respond(w, out, err)
	})
	mux.HandleFunc("DELETE /watches/{id}", func(w http.ResponseWriter, r *http.Request) {
		auth, ok := requireExecCap(w, r, "Watch archiving requires an active execution capability")
		if !ok {
			return
		}
		if err := a.ArchiveSessionWatchCLI(r.Context(), auth, r.PathValue("id")); err != nil {
			respond(w, nil, err)
			return
		}
		respond(w, map[string]bool{"archived": true}, nil)
	})
}

func isCLIWaitDone(view cliRunView) bool {
	switch view.Status {
	case "completed", "failed", "interrupted", "paused", "cancelled", "unknown", "steered":
		return true
	case "waiting_user":
		return len(view.PendingRequests) > 0
	}
	return false
}

func (s *Server) cliRunView(ctx context.Context, id string) (cliRunView, error) {
	run, err := store.Get[model.Run](ctx, s.App.Store.DB, `SELECT `+store.RunWithWaitingOn+` FROM runs r
LEFT JOIN channel_deliveries d ON d.run_id=r.id AND d.part='answer' WHERE r.id=?`, id)
	if err != nil {
		return cliRunView{}, err
	}
	if err := store.HydrateRunToolOutputs(ctx, s.App.Store.DB, &run); err != nil {
		return cliRunView{}, err
	}
	pending, err := store.List[model.Request](ctx, s.App.Store.DB, `SELECT data FROM requests WHERE run_id=? AND status='pending' ORDER BY rowid`, id)
	if err != nil {
		return cliRunView{}, err
	}
	return cliRunView{Run: run, PendingRequests: pending}, nil
}

// StartLocalCLI serves commands and desktop pairing over an OS-protected socket or pipe.
func (s *Server) StartLocalCLI(desktop http.Handler) error {
	if s.localCLI != nil {
		return nil
	}
	opToken := app.ID() + app.ID()
	if err := localipc.WriteOperatorToken(s.App.Store.Dir, opToken); err != nil {
		return err
	}
	l, err := localipc.Listen(s.App.Store.Dir)
	if err != nil {
		localipc.RemoveOperatorToken(s.App.Store.Dir)
		return err
	}
	s.cliOperatorToken = opToken
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", s.App.MCP)
	if desktop != nil {
		guardDesktop := func(w http.ResponseWriter, r *http.Request) {
			if !s.requireStrictOperatorAuth(w, r, "Desktop control requires a local operator token") {
				return
			}
			desktop.ServeHTTP(w, r)
		}
		mux.HandleFunc("POST /desktop/attach", guardDesktop)
		mux.HandleFunc("POST /desktop/restart", guardDesktop)
	}
	s.mountSharedCLIRoutes(mux, false)
	parentCtx := s.serverCtx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	cliCtx, cliCancel := context.WithCancel(parentCtx)
	local := &http.Server{
		Handler:           mux,
		BaseContext:       func(net.Listener) context.Context { return cliCtx },
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		MaxHeaderBytes:    32 << 10,
	}
	s.localCLI = local
	s.localCLICancel = cliCancel
	go func() {
		if err := local.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("serve local CLI", "error", err)
		}
	}()
	return nil
}

func (s *Server) CloseLocalCLI(ctx context.Context) error {
	if s.localCLI == nil {
		return nil
	}
	if s.localCLICancel != nil {
		s.localCLICancel()
	}
	defer func() {
		localipc.RemoveOperatorToken(s.App.Store.Dir)
	}()
	if err := s.localCLI.Shutdown(ctx); err != nil {
		_ = s.localCLI.Close()
		return err
	}
	return nil
}
