package remote

import (
	"net/http"
	"os"
	"strings"

	"lever/internal/model"
	p "lever/internal/remoteproto"
	"lever/internal/store"
)

func (q *peerRequest) secretProviders(w http.ResponseWriter, r *http.Request) (any, error) {
	w.Header().Set("Cache-Control", "no-store")
	return q.host.App.SecretProviders(r.Context())
}

func (q *peerRequest) saveSecretProviders(w http.ResponseWriter, r *http.Request) (any, error) {
	w.Header().Set("Cache-Control", "no-store")
	if q.actor.draining || q.policy.readOnly {
		return nil, os.ErrPermission
	}
	var in model.SecretProvidersConfig
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	return q.host.App.SaveSecretProviders(r.Context(), in)
}

func (q *peerRequest) testOnePasswordProvider(w http.ResponseWriter, r *http.Request) (any, error) {
	w.Header().Set("Cache-Control", "no-store")
	if q.actor.draining || q.policy.readOnly {
		return nil, os.ErrPermission
	}
	return q.host.App.TestOnePasswordProvider(r.Context())
}

func (q *peerRequest) createEphemeralSecret(w http.ResponseWriter, r *http.Request) (any, error) {
	w.Header().Set("Cache-Control", "no-store")
	if q.actor.draining || q.policy.readOnly {
		return nil, os.ErrPermission
	}
	var in model.CreateEphemeralSecretInput
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	ctx := r.Context()
	// Verify peer authorization for any explicitly targeted session or chat.
	if sid := strings.TrimSpace(in.SessionID); sid != "" {
		if _, err := q.target(ctx, "session", sid); err != nil {
			return nil, err
		}
	} else if cid := strings.TrimSpace(in.ChatID); cid != "" {
		if _, err := q.target(ctx, "chat", cid); err != nil {
			return nil, err
		}
	}
	// If targeting a shared team chat, never allow resolving host 1Password items.
	allowOnePassword := q.policy.level.Allows(p.AccessAdmin)
	if allowOnePassword {
		chatID := strings.TrimSpace(in.ChatID)
		if chatID == "" && strings.TrimSpace(in.SessionID) != "" {
			if sess, err := store.Get[model.Session](ctx, q.host.App.Store.ReadDB(), "SELECT data FROM sessions WHERE id=?", strings.TrimSpace(in.SessionID)); err == nil {
				chatID = sess.ChatID
			}
		}
		if chatID != "" && q.host.App.IsTeamSharedChat(ctx, chatID) {
			allowOnePassword = false
		}
	}
	return q.host.App.CreateEphemeralSecret(ctx, in, allowOnePassword)
}

func (q *peerRequest) revokeStagedSecret(w http.ResponseWriter, r *http.Request) (any, error) {
	w.Header().Set("Cache-Control", "no-store")
	if q.actor.draining || q.policy.readOnly {
		return nil, os.ErrPermission
	}
	return map[string]bool{"ok": true}, q.host.App.RevokeStagedSecret(r.PathValue("secretId"))
}

func (q *peerRequest) revokeSessionSecret(w http.ResponseWriter, r *http.Request) (any, error) {
	w.Header().Set("Cache-Control", "no-store")
	if q.actor.draining || q.policy.readOnly {
		return nil, os.ErrPermission
	}
	return map[string]bool{"ok": true}, q.host.App.RevokeSessionSecret(r.Context(), r.PathValue("id"), r.PathValue("secretId"))
}
