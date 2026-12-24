package httpapi

import (
	"net/http"

	"lever/internal/app"
	"lever/internal/model"
)

func (s *Server) mcpServerRoutes(mux *http.ServeMux) {
	a := s.App
	mux.HandleFunc("GET /api/mcp-servers", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.MCPServers(r.Context())
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/mcp-servers", func(w http.ResponseWriter, r *http.Request) {
		var in model.MCPServerInput
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.CreateMCPServer(r.Context(), in)
		respond(w, v, err)
	})
	mux.HandleFunc("PUT /api/mcp-servers/{id}", func(w http.ResponseWriter, r *http.Request) {
		var in model.MCPServerInput
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.UpdateMCPServer(r.Context(), r.PathValue("id"), in)
		respond(w, v, err)
	})
	mux.HandleFunc("PATCH /api/mcp-servers/{id}/enabled", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Enabled *bool `json:"enabled"`
		}
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		if in.Enabled == nil {
			respond(w, nil, &app.Error{Status: http.StatusBadRequest, Message: "enabled is required"})
			return
		}
		v, err := a.SetMCPServerEnabled(r.Context(), r.PathValue("id"), *in.Enabled)
		respond(w, v, err)
	})
	mux.HandleFunc("PATCH /api/mcp-servers/{id}/scope", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			AgentScope string `json:"agentScope"`
		}
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.SetMCPServerAgentScope(r.Context(), r.PathValue("id"), in.AgentScope)
		respond(w, v, err)
	})
	mux.HandleFunc("PATCH /api/mcp-servers/{id}/tool-loading", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			ToolLoading string `json:"toolLoading"`
		}
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.SetMCPServerToolLoading(r.Context(), r.PathValue("id"), in.ToolLoading)
		respond(w, v, err)
	})
	mux.HandleFunc("PATCH /api/mcp-servers/{id}/disabled-tools", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			DisabledTools []string `json:"disabledTools"`
		}
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.SetMCPServerDisabledTools(r.Context(), r.PathValue("id"), in.DisabledTools)
		respond(w, v, err)
	})
	mux.HandleFunc("DELETE /api/mcp-servers/{id}", func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]bool{"deleted": true}, a.DeleteMCPServer(r.Context(), r.PathValue("id")))
	})
	mux.HandleFunc("GET /api/mcp-servers/discover", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.DiscoverExternalMCPServers(r.Context())
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/mcp-servers/import-discovered", func(w http.ResponseWriter, r *http.Request) {
		var in model.ImportDiscoveredMCPInput
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.ImportDiscoveredMCPServer(r.Context(), in)
		respond(w, v, err)
	})
	mux.HandleFunc("PUT /api/automation/browser-cli/token", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Token *string `json:"token"`
		}
		if err := readLimit(w, r, &in, 20<<10); err != nil {
			respond(w, nil, err)
			return
		}
		if in.Token == nil {
			respond(w, nil, &app.Error{Status: http.StatusBadRequest, Message: "token is required"})
			return
		}
		err := a.SetBrowserToken(*in.Token)
		respond(w, map[string]bool{"saved": err == nil && *in.Token != ""}, err)
	})
	mux.HandleFunc("PUT /api/automation/browser-cli", func(w http.ResponseWriter, r *http.Request) {
		var in model.BrowserCLI
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.SetBrowserCLI(r.Context(), in)
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/automation/environment", func(w http.ResponseWriter, r *http.Request) {
		respond(w, a.AutomationEnvironment(r.Context()), nil)
	})
	mux.HandleFunc("POST /api/automation/cua/verify-permissions", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.VerifyCuaPermissions(r.Context())
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/automation/cua/setup", func(w http.ResponseWriter, _ *http.Request) {
		respond(w, a.CuaDriverSetup(), nil)
	})
	mux.HandleFunc("POST /api/automation/cua/setup", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Action string `json:"action"`
		}
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.SetupCuaDriver(r.Context(), in.Action)
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/automation/ego/setup", func(w http.ResponseWriter, _ *http.Request) {
		respond(w, a.EgoLiteSetup(), nil)
	})
	mux.HandleFunc("POST /api/automation/ego/setup", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Action string `json:"action"`
		}
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.SetupEgoLite(r.Context(), in.Action)
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/automation/open-privacy", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Pane string `json:"pane"`
		}
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		respond(w, map[string]bool{"opened": true}, a.OpenMacPrivacySettings(in.Pane))
	})
	mux.HandleFunc("POST /api/automation/open-chrome", func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]bool{"opened": true}, a.OpenChromeBrowser(r.Context()))
	})
	mux.HandleFunc("POST /api/mcp-servers/probe", func(w http.ResponseWriter, r *http.Request) {
		var in model.MCPServerInput
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.ProbeMCPServerInput(r.Context(), in, r.URL.Query().Get("existingId"))
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/mcp-servers/{id}/probe", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.ProbeMCPServer(r.Context(), r.PathValue("id"))
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/mcp-servers/{id}/reconnect", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.ReconnectMCPServer(r.Context(), r.PathValue("id"))
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/mcp-servers/{id}/oauth/start", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			OpenBrowser *bool `json:"openBrowser"`
		}
		if r.ContentLength != 0 {
			if err := read(w, r, &in); err != nil {
				respond(w, nil, err)
				return
			}
		}
		openBrowser := true
		if in.OpenBrowser != nil {
			openBrowser = *in.OpenBrowser
		}
		v, err := a.StartMCPOAuth(r.Context(), r.PathValue("id"), openBrowser)
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/mcp-servers/{id}/oauth/cancel", func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]bool{"cancelled": true}, a.CancelMCPOAuth(r.PathValue("id")))
	})
	mux.HandleFunc("DELETE /api/mcp-servers/{id}/oauth", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.LogoutMCPOAuth(r.Context(), r.PathValue("id"))
		respond(w, v, err)
	})
}
