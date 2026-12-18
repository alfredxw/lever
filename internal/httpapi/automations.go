package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"

	"lever/internal/app"
	"lever/internal/model"
)

const automationHook = "/hooks/automations/"

func (s *Server) receiveAutomationEvent(w http.ResponseWriter, r *http.Request) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || token == "" {
		respond(w, nil, &app.Error{Status: http.StatusUnauthorized, Message: "Send the automation event token as a bearer token"})
		return
	}
	var payload json.RawMessage
	if err := readLimit(w, r, &payload, app.MaxAutomationEventBytes); err != nil {
		respond(w, nil, err)
		return
	}
	err := s.App.AppendAutomationEvent(r.Context(), r.PathValue("id"), token, r.Header.Get("Idempotency-Key"), payload)
	respond(w, map[string]bool{"accepted": true}, err)
}

func (s *Server) automationRoutes(mux *http.ServeMux) {
	a := s.App
	mux.HandleFunc("GET /api/tasks/automations", func(w http.ResponseWriter, r *http.Request) {
		plans, err := a.Automations(r.Context())
		for i := range plans {
			s.setAutomationEventURL(&plans[i])
		}
		respond(w, plans, err)
	})
	mux.HandleFunc("GET /api/tasks/automation-snapshot", func(w http.ResponseWriter, r *http.Request) {
		snapshot, err := a.AutomationSnapshot(r.Context())
		for i := range snapshot.Automations {
			s.setAutomationEventURL(&snapshot.Automations[i])
		}
		respond(w, snapshot, err)
	})
	save := func(w http.ResponseWriter, r *http.Request) {
		var input model.AutomationInput
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		plan, err := a.SaveAutomation(r.Context(), r.PathValue("id"), input)
		s.setAutomationEventURL(&plan)
		respond(w, plan, err)
	}
	mux.HandleFunc("POST /api/tasks/automations", save)
	mux.HandleFunc("PUT /api/tasks/automations/{id}", save)
	mux.HandleFunc("PATCH /api/tasks/automations/{id}", func(w http.ResponseWriter, r *http.Request) {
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
		if input.Enabled != nil {
			if err := a.SetAutomationEnabled(r.Context(), id, *input.Enabled); err != nil {
				respond(w, nil, err)
				return
			}
		}
		if input.MemoryEnabled != nil {
			if err := a.SetAutomationMemoryEnabled(r.Context(), id, *input.MemoryEnabled); err != nil {
				respond(w, nil, err)
				return
			}
		}
		respond(w, nil, nil)
	})
	mux.HandleFunc("GET /api/tasks/automations/{id}/memory", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.AutomationMemory(r.Context(), r.PathValue("id"))
		respond(w, v, err)
	})
	mux.HandleFunc("PUT /api/tasks/automations/{id}/memory", func(w http.ResponseWriter, r *http.Request) {
		var in model.AutomationMemoryUpdate
		if err := readLimit(w, r, &in, 64<<10); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.SaveAutomationMemory(r.Context(), r.PathValue("id"), in.Content)
		respond(w, v, err)
	})
	mux.HandleFunc("DELETE /api/tasks/automations/{id}", func(w http.ResponseWriter, r *http.Request) {
		respond(w, nil, a.ArchiveAutomation(r.Context(), r.PathValue("id")))
	})
	mux.HandleFunc("POST /api/tasks/automations/{id}/run", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			CommandID string `json:"commandId"`
			TargetID  string `json:"targetId"`
		}
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		respond(w, nil, a.RunAutomationNow(r.Context(), r.PathValue("id"), input.CommandID, input.TargetID))
	})
	mux.HandleFunc("GET /api/tasks/automations/{id}/history", func(w http.ResponseWriter, r *http.Request) {
		history, err := a.AutomationRuns(r.Context(), r.PathValue("id"))
		respond(w, history, err)
	})
	mux.HandleFunc("GET /api/tasks/automation-runs", func(w http.ResponseWriter, r *http.Request) {
		runs, err := a.AllAutomationRuns(r.Context(), 120)
		respond(w, runs, err)
	})
	mux.HandleFunc("POST /api/tasks/automation-runs/{id}/read", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			model.ResultReceipt
			Keep bool `json:"keep"`
		}
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		respond(w, nil, a.ReadAutomationReport(r.Context(), r.PathValue("id"), input.RunID, input.Sequence, input.Keep))
	})
	mux.HandleFunc("POST /api/tasks/automation-runs/batch", func(w http.ResponseWriter, r *http.Request) {
		var input model.AutomationRunBatchUpdate
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		result, err := a.BatchUpdateAutomationRuns(r.Context(), input)
		respond(w, result, err)
	})
	mux.HandleFunc("PATCH /api/tasks/automation-runs/{id}", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			ResultSequence  int64  `json:"resultSequence"`
			RestoreRevision string `json:"restoreRevision"`
			Done            *bool  `json:"done"`
			SnoozedUntil    *int64 `json:"snoozedUntil"`
		}
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		if input.RestoreRevision != "" {
			respond(w, nil, a.RestoreFollowUp(r.Context(), r.PathValue("id"), input.RestoreRevision))
			return
		}
		if input.Done == nil && input.SnoozedUntil == nil {
			respond(w, nil, &app.Error{Status: 400, Message: "Provide done or snoozedUntil"})
			return
		}
		respond(w, nil, a.UpdateAutomationResult(r.Context(), r.PathValue("id"), input.Done, input.SnoozedUntil, input.ResultSequence))
	})
}

func (s *Server) setAutomationEventURL(plan *model.Automation) {
	if plan.EventToken != "" {
		plan.EventURL = s.URL + automationHook + plan.ID
	}
}
