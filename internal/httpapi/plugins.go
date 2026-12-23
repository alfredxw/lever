package httpapi

import (
	"net/http"

	"lever/internal/model"
)

func (s *Server) pluginRoutes(mux *http.ServeMux) {
	a := s.App
	mux.HandleFunc("GET /api/plugins", func(w http.ResponseWriter, r *http.Request) { v, err := a.Plugins(r.Context()); respond(w, v, err) })
	mux.HandleFunc("GET /api/plugin-market", func(w http.ResponseWriter, r *http.Request) {
		refresh := r.URL.Query().Get("refresh") == "1" || r.URL.Query().Get("refresh") == "true"
		v, err := a.PluginMarket(r.Context(), refresh)
		respond(w, v, err)
	})
	mux.HandleFunc("PUT /api/plugin-market-settings", func(w http.ResponseWriter, r *http.Request) {
		var input model.PluginMarketSettings
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.SavePluginMarketSettings(r.Context(), input)
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/plugin-sources", func(w http.ResponseWriter, r *http.Request) {
		var input model.PluginSourceInput
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.AddPluginSource(r.Context(), input)
		respond(w, v, err)
	})
	mux.HandleFunc("PUT /api/plugin-sources/{id}", func(w http.ResponseWriter, r *http.Request) {
		var input model.PluginSourceUpdateInput
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.UpdatePluginSource(r.Context(), r.PathValue("id"), input)
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/plugin-sources/{id}/refresh", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.RefreshPluginSource(r.Context(), r.PathValue("id"))
		respond(w, v, err)
	})
	mux.HandleFunc("DELETE /api/plugin-sources/{id}", func(w http.ResponseWriter, r *http.Request) {
		err := a.DeletePluginSource(r.Context(), r.PathValue("id"))
		respond(w, map[string]bool{"deleted": true}, err)
	})
	mux.HandleFunc("GET /api/plugin-update-settings", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.PluginUpdateSettings(r.Context())
		respond(w, v, err)
	})
	mux.HandleFunc("PUT /api/plugin-update-settings", func(w http.ResponseWriter, r *http.Request) {
		var input model.UpdateSettings
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.SavePluginUpdateSettings(r.Context(), input)
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/plugins", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Manifest  model.PluginManifest `json:"manifest"`
			Directory string               `json:"directory"`
		}
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.InstallPlugin(r.Context(), input.Manifest, input.Directory)
		respond(w, v, err)
	})
	mux.HandleFunc("PUT /api/plugins/{id}", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Enabled      *bool   `json:"enabled"`
			UpdatePolicy *string `json:"updatePolicy"`
		}
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		id := r.PathValue("id")
		if input.Enabled != nil {
			if err := a.UpdatePlugin(r.Context(), id, *input.Enabled, false); err != nil {
				respond(w, nil, err)
				return
			}
			if !*input.Enabled {
				s.revokePluginViews(id)
			}
		}
		if input.UpdatePolicy != nil {
			if _, err := a.SetPluginUpdatePolicy(r.Context(), id, *input.UpdatePolicy); err != nil {
				respond(w, nil, err)
				return
			}
		}
		respond(w, map[string]bool{"updated": true}, nil)
	})
	mux.HandleFunc("POST /api/plugins/{id}/auto-update", func(w http.ResponseWriter, r *http.Request) {
		p, applied, err := a.AutoUpdatePlugin(r.Context(), r.PathValue("id"))
		if err != nil {
			respond(w, nil, err)
			return
		}
		if applied {
			s.revokePluginViews(p.ID)
		}
		respond(w, map[string]any{"plugin": p, "applied": applied}, nil)
	})
	mux.HandleFunc("DELETE /api/plugins/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		err := a.UpdatePlugin(r.Context(), id, false, true)
		if err == nil {
			s.closePluginViewOrigin(id)
		}
		respond(w, map[string]bool{"uninstalled": true}, err)
	})

	preview := func(w http.ResponseWriter, r *http.Request) {
		var input model.PluginPreviewInput
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.PreviewPlugin(r.Context(), r.PathValue("id"), input)
		respond(w, v, err)
	}
	mux.HandleFunc("POST /api/plugins/preview", preview)
	mux.HandleFunc("POST /api/plugins/{id}/preview", preview)
	mux.HandleFunc("GET /api/plugins/{id}/update", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.CheckPluginUpdate(r.Context(), r.PathValue("id"))
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/plugin-previews/{preview}/apply", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.ApplyPluginPreview(r.Context(), r.PathValue("preview"))
		if err == nil {
			s.revokePluginViews(v.ID)
		}
		respond(w, v, err)
	})
	mux.HandleFunc("DELETE /api/plugin-previews/{preview}", func(w http.ResponseWriter, r *http.Request) {
		a.DiscardPluginPreview(r.PathValue("preview"))
		respond(w, nil, nil)
	})
	mux.HandleFunc("POST /api/plugins/{id}/rollback", func(w http.ResponseWriter, r *http.Request) {
		var input struct{ Revision int64 }
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		id := r.PathValue("id")
		v, err := a.RollbackPlugin(r.Context(), id, input.Revision)
		if err == nil {
			s.revokePluginViews(id)
		}
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/plugins/{id}/reload", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		v, err := a.ReloadPlugin(r.Context(), id)
		if err == nil {
			s.revokePluginViews(id)
		}
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/plugins/{id}/views/{viewId}/session", s.createPluginViewSession)
	mux.HandleFunc("GET /api/plugins/{id}/views/{viewId}/icon", func(w http.ResponseWriter, r *http.Request) {
		svg, err := a.PluginViewIconSVG(r.Context(), r.PathValue("id"), r.PathValue("viewId"))
		if err != nil {
			respond(w, nil, err)
			return
		}
		respond(w, map[string]string{"svg": svg}, nil)
	})
	mux.HandleFunc("POST /api/plugins/{id}/views/{viewId}/actions/{action}", func(w http.ResponseWriter, r *http.Request) {
		var input model.PluginViewActionRequest
		if r.ContentLength != 0 {
			if err := read(w, r, &input); err != nil {
				respond(w, nil, err)
				return
			}
		}
		v, err := a.InvokePluginViewAction(r.Context(), r.PathValue("id"), r.PathValue("viewId"), r.PathValue("action"), input)
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/plugins/{id}/storage", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if key := r.URL.Query().Get("key"); key != "" {
			entry, err := a.PluginStorageGet(r.Context(), id, key)
			if err != nil {
				respond(w, nil, err)
				return
			}
			respond(w, map[string]any{"entry": entry}, nil)
			return
		}
		entries, err := a.PluginStorageList(r.Context(), id, r.URL.Query().Get("prefix"))
		if err != nil {
			respond(w, nil, err)
			return
		}
		respond(w, map[string]any{"entries": entries}, nil)
	})
	mux.HandleFunc("PUT /api/plugins/{id}/storage", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		}
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		entry, err := a.PluginStorageSet(r.Context(), r.PathValue("id"), input.Key, input.Value)
		respond(w, entry, err)
	})
	mux.HandleFunc("DELETE /api/plugins/{id}/storage", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if r.URL.Query().Get("all") == "true" {
			respond(w, map[string]bool{"cleared": true}, a.ClearPluginStorage(r.Context(), id))
			return
		}
		respond(w, map[string]bool{"deleted": true}, a.PluginStorageDelete(r.Context(), id, r.URL.Query().Get("key")))
	})
}
