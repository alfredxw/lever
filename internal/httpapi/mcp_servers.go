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
}
