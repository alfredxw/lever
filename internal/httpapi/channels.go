package httpapi

import (
	"net/http"

	"lever/internal/model"
)

func (s *Server) channelRoutes(mux *http.ServeMux) {
	a := s.App
	mux.HandleFunc("GET /api/plugins/{id}/channel", func(w http.ResponseWriter, r *http.Request) {
		view, err := a.PersonalChannel(r.Context(), r.PathValue("id"))
		respond(w, view, err)
	})
	mux.HandleFunc("PUT /api/plugins/{id}/channel", func(w http.ResponseWriter, r *http.Request) {
		var settings model.PersonalChannelSettings
		err := read(w, r, &settings)
		if err == nil {
			err = a.ConfigurePersonal(r.Context(), r.PathValue("id"), settings)
		}
		respond(w, map[string]bool{"saved": err == nil}, err)
	})
	mux.HandleFunc("POST /api/plugins/{id}/channel/{action}", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Region string `json:"region"`
		}
		err := read(w, r, &input)
		if err == nil {
			err = a.PersonalAction(r.Context(), r.PathValue("id"), r.PathValue("action"), input.Region)
		}
		respond(w, map[string]bool{"updated": err == nil}, err)
	})
	mux.HandleFunc("DELETE /api/plugins/{id}/channel/archive", func(w http.ResponseWriter, r *http.Request) {
		err := a.ClearPersonalArchive(r.Context(), r.PathValue("id"))
		respond(w, map[string]bool{"cleared": err == nil}, err)
	})
	mux.HandleFunc("GET /api/channels/feishu", func(w http.ResponseWriter, r *http.Request) {
		respond(w, a.FeishuChannel(), nil)
	})
	mux.HandleFunc("POST /api/channels/feishu/bots", func(w http.ResponseWriter, r *http.Request) {
		var in model.FeishuBotCreateInput
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.CreateFeishuBot(r.Context(), in)
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/channels/feishu/bots/registration", func(w http.ResponseWriter, r *http.Request) {
		var in model.FeishuRegistrationInput
		if r.ContentLength != 0 {
			if err := read(w, r, &in); err != nil {
				respond(w, nil, err)
				return
			}
		}
		v, err := a.RegisterFeishuBot(r.Context(), in)
		respond(w, v, err)
	})
	mux.HandleFunc("PUT /api/channels/feishu/bots/registration", func(w http.ResponseWriter, r *http.Request) {
		var in model.FeishuRegistrationInput
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.UpdateFeishuRegistrationDraft(r.Context(), in)
		respond(w, v, err)
	})
	mux.HandleFunc("DELETE /api/channels/feishu/bots/registration", func(w http.ResponseWriter, r *http.Request) {
		respond(w, a.CancelFeishuRegistration(), nil)
	})
	mux.HandleFunc("PUT /api/channels/feishu/bots/{id}/settings", func(w http.ResponseWriter, r *http.Request) {
		var in model.FeishuBotSettings
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.UpdateFeishuBotSettings(r.Context(), r.PathValue("id"), in)
		respond(w, v, err)
	})
	mux.HandleFunc("PUT /api/channels/feishu/bots/{id}/credentials", func(w http.ResponseWriter, r *http.Request) {
		var in model.FeishuBotCredentialsInput
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.UpdateFeishuBotCredentials(r.Context(), r.PathValue("id"), in)
		respond(w, v, err)
	})
	mux.HandleFunc("PUT /api/channels/feishu/bots/{id}/enabled", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Enabled bool `json:"enabled"`
		}
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.SetFeishuBotEnabled(r.Context(), r.PathValue("id"), in.Enabled)
		respond(w, v, err)
	})
	mux.HandleFunc("DELETE /api/channels/feishu/bots/{id}", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.DeleteFeishuBot(r.Context(), r.PathValue("id"))
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/channels/feishu/bots/{id}/reconnect", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.ReconnectFeishuBot(r.PathValue("id"))
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/channels/feishu/bots/{id}/test", func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]bool{"sent": true}, a.TestFeishuBot(r.Context(), r.PathValue("id")))
	})
	mux.HandleFunc("POST /api/channels/feishu/bots/{id}/pair", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.PairFeishuBot(r.PathValue("id"))
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/channels/feishu/bots/{id}/binding", func(w http.ResponseWriter, r *http.Request) {
		var in model.ChannelPairInput
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.ConfirmFeishuBotPair(r.Context(), r.PathValue("id"), in)
		respond(w, v, err)
	})
	mux.HandleFunc("DELETE /api/channels/feishu/bots/{id}/binding", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.UnbindFeishuBotDM(r.Context(), r.PathValue("id"))
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/channels/feishu/bots/{id}/chats", func(w http.ResponseWriter, r *http.Request) {
		chats, err := a.ListFeishuBotChats(r.Context(), r.PathValue("id"))
		respond(w, chats, err)
	})
	mux.HandleFunc("GET /api/channels/feishu/bots/{id}/targets", func(w http.ResponseWriter, r *http.Request) {
		targets, err := a.ListFeishuBotTargets(r.Context(), r.PathValue("id"), r.URL.Query().Get("agentId"))
		respond(w, targets, err)
	})
	mux.HandleFunc("GET /api/channels/feishu/bots/{id}/contacts", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("q")
		refresh := r.URL.Query().Get("refresh") == "1" || r.URL.Query().Get("refresh") == "true"
		res, err := a.SearchFeishuBotContacts(r.Context(), r.PathValue("id"), q, refresh)
		respond(w, res, err)
	})
	mux.HandleFunc("POST /api/channels/feishu/bots/{id}/access-requests", func(w http.ResponseWriter, r *http.Request) {
		var in model.FeishuAccessRequestInput
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.ResolveFeishuAccessRequest(r.Context(), r.PathValue("id"), in)
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/channels/feishu/bots/{id}/check-scopes", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.CheckFeishuBotScopes(r.Context(), r.PathValue("id"))
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/channels/summary", func(w http.ResponseWriter, r *http.Request) {
		respond(w, a.ChannelSummaries(r.Context()), nil)
	})
	mux.HandleFunc("POST /api/channels/{bindingId}/reconnect", func(w http.ResponseWriter, r *http.Request) {
		err := a.ReconnectChannelBinding(r.Context(), r.PathValue("bindingId"))
		respond(w, map[string]bool{"reconnecting": err == nil}, err)
	})
	mux.HandleFunc("GET /api/plugins/{id}/channel-icon", func(w http.ResponseWriter, r *http.Request) {
		svg, err := a.ChannelPluginIconSVG(r.Context(), r.PathValue("id"))
		if err != nil {
			respond(w, nil, err)
			return
		}
		w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
		w.Header().Set("Cache-Control", "public, max-age=300")
		_, _ = w.Write([]byte(svg))
	})
	mux.HandleFunc("GET /api/plugins/{id}/bot-channel", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.BotChannelView(r.Context(), r.PathValue("id"))
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/plugins/{id}/bot-channel/bots", func(w http.ResponseWriter, r *http.Request) {
		var in model.BotCreateInput
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.CreateBotChannelBot(r.Context(), r.PathValue("id"), in)
		respond(w, v, err)
	})
	mux.HandleFunc("PUT /api/plugins/{id}/bot-channel/bots/{botId}/credentials", func(w http.ResponseWriter, r *http.Request) {
		var in model.BotCredentialsInput
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.UpdateBotChannelCredentials(r.Context(), r.PathValue("id"), r.PathValue("botId"), in)
		respond(w, v, err)
	})
	mux.HandleFunc("PUT /api/plugins/{id}/bot-channel/bots/{botId}/settings", func(w http.ResponseWriter, r *http.Request) {
		var in model.BotInstanceSettings
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.UpdateBotChannelSettings(r.Context(), r.PathValue("id"), r.PathValue("botId"), in)
		respond(w, v, err)
	})
	mux.HandleFunc("PUT /api/plugins/{id}/bot-channel/bots/{botId}/enabled", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Enabled bool `json:"enabled"`
		}
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.SetBotChannelBotEnabled(r.Context(), r.PathValue("id"), r.PathValue("botId"), in.Enabled)
		respond(w, v, err)
	})
	mux.HandleFunc("DELETE /api/plugins/{id}/bot-channel/bots/{botId}", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.DeleteBotChannelBot(r.Context(), r.PathValue("id"), r.PathValue("botId"))
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/plugins/{id}/bot-channel/bots/{botId}/reconnect", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.ReconnectBotChannelBot(r.Context(), r.PathValue("id"), r.PathValue("botId"))
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/plugins/{id}/bot-channel/bots/{botId}/test", func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]bool{"sent": true}, a.TestBotChannelBot(r.Context(), r.PathValue("id"), r.PathValue("botId")))
	})
	mux.HandleFunc("POST /api/plugins/{id}/bot-channel/bots/{botId}/pair", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.PairBotChannelBot(r.Context(), r.PathValue("id"), r.PathValue("botId"))
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/plugins/{id}/bot-channel/bots/{botId}/binding", func(w http.ResponseWriter, r *http.Request) {
		var in model.ChannelPairInput
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.ConfirmBotChannelPair(r.Context(), r.PathValue("id"), r.PathValue("botId"), in)
		respond(w, v, err)
	})
	mux.HandleFunc("DELETE /api/plugins/{id}/bot-channel/bots/{botId}/binding", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.UnbindBotChannelDM(r.Context(), r.PathValue("id"), r.PathValue("botId"))
		respond(w, v, err)
	})
	mux.HandleFunc("POST /api/plugins/{id}/bot-channel/bots/{botId}/access-requests", func(w http.ResponseWriter, r *http.Request) {
		var in model.BotAccessRequestInput
		if err := read(w, r, &in); err != nil {
			respond(w, nil, err)
			return
		}
		v, err := a.ResolveBotAccessRequest(r.Context(), r.PathValue("id"), r.PathValue("botId"), in)
		respond(w, v, err)
	})
	mux.HandleFunc("GET /api/plugins/{id}/bot-channel/bots/{botId}/chats", func(w http.ResponseWriter, r *http.Request) {
		chats, err := a.ListBotChannelChats(r.Context(), r.PathValue("id"), r.PathValue("botId"))
		respond(w, chats, err)
	})
	mux.HandleFunc("GET /api/plugins/{id}/bot-channel/bots/{botId}/targets", func(w http.ResponseWriter, r *http.Request) {
		targets, err := a.ListBotChannelTargets(r.Context(), r.PathValue("id"), r.PathValue("botId"), r.URL.Query().Get("agentId"))
		respond(w, targets, err)
	})
	mux.HandleFunc("POST /api/runs/{id}/channel-reply/retry", func(w http.ResponseWriter, r *http.Request) {
		var in model.ChannelRetryInput
		if err := readOptionalLimit(w, r, &in, 1<<16); err != nil {
			respond(w, nil, err)
			return
		}
		respond(w, map[string]bool{"queued": true}, a.RetryChannelReply(r.Context(), r.PathValue("id"), in.ConfirmUnknown))
	})
}
