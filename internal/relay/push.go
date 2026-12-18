package relay

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"

	"lever/internal/pushclient"
	p "lever/internal/remoteproto"
)

type relayPushRequest struct {
	pushclient.RelayDelivery
	// Envelope aliases Notice for lever-cloud's /api/push-relay payload contract.
	Envelope *p.PushEnvelope `json:"envelope,omitempty"`
}

// handlePush forwards strictly zero-knowledge push payloads (Host-sealed
// AES-256-GCM envelopes or pure-count Live Activity updates) to APNs/FCM via
// internal/pushclient. Compatible with lever-cloud's PUSH_RELAY_ORIGIN contract
// as well as standalone self-hosted relay deployments.
func (r *Relay) handlePush(w http.ResponseWriter, req *http.Request) {
	if r.push == nil {
		writeError(w, http.StatusNotFound, "push relay is not configured")
		return
	}
	if !r.authorizePushRequest(req) {
		r.metrics.rejectedAuth.Add(1)
		writeError(w, http.StatusForbidden, "access denied")
		return
	}

	var in relayPushRequest
	if err := decodeJSONLimit(req, &in, 12<<10); err != nil {
		writeError(w, http.StatusBadRequest, "invalid push payload")
		return
	}
	d := in.RelayDelivery
	if in.Envelope != nil && d.Notice.Payload == "" && d.Notice.Kind == "" {
		d.Notice = *in.Envelope
	}
	apnsEnv, ok := pushclient.NormalizeAPNsEnvironment(d.Environment)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid APNs environment")
		return
	}

	if d.DeviceEndorse != nil {
		if !r.push.Available(d.Platform) || len(d.Token) < 16 || len(d.Token) > 4096 || strings.ContainsAny(d.Token, " \t\r\n") || !d.DeviceEndorse.Valid() {
			writeError(w, http.StatusBadRequest, "invalid device endorsement notification")
			return
		}
		if d.Platform == "ios" {
			if _, err := hex.DecodeString(d.Token); err != nil {
				writeError(w, http.StatusBadRequest, "invalid APNs token")
				return
			}
		}
		ctx, cancel := context.WithTimeout(req.Context(), 12*time.Second)
		defer cancel()
		resolvedEnv, err := r.push.SendDeviceEndorseNotice(ctx, d.Platform, d.Token, apnsEnv, d.Locale, *d.DeviceEndorse)
		if errors.Is(err, pushclient.ErrInvalidPushToken) {
			writeError(w, http.StatusGone, "device token expired")
			return
		}
		if err != nil {
			writeError(w, http.StatusBadGateway, "platform delivery failed")
			return
		}
		if resolvedEnv != "" {
			w.Header().Set(pushclient.RelayAPNsEnvHeader, resolvedEnv)
		}
		r.metrics.pushDelivered.Add(1)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}

	if d.Activity != nil {
		token, err := hex.DecodeString(d.Token)
		if err != nil || len(token) < 16 || len(token) > 256 || d.Platform != "ios" || !d.Activity.Valid() || !pushclient.ValidActivitySpace(d.Space) {
			writeError(w, http.StatusBadRequest, "invalid live activity")
			return
		}
		event := d.ActivityEvent
		if event == "" {
			switch {
			case d.ActivityStart:
				event = pushclient.EventStart
			case d.Activity.Ended():
				event = pushclient.EventEnd
			default:
				event = pushclient.EventUpdate
			}
		}
		if event != pushclient.EventStart && event != pushclient.EventUpdate && event != pushclient.EventEnd {
			writeError(w, http.StatusBadRequest, "invalid live activity event")
			return
		}
		if event == pushclient.EventStart && d.Activity.Ended() {
			writeError(w, http.StatusBadRequest, "invalid live activity start")
			return
		}
		ctx, cancel := context.WithTimeout(req.Context(), 12*time.Second)
		defer cancel()
		resolvedEnv, err := r.push.SendActivity(ctx, d.Token, pushclient.ActivityDelivery{
			Event:         event,
			State:         *d.Activity,
			Timestamp:     d.Timestamp,
			StaleDate:     d.StaleDate,
			DismissalDate: d.DismissalDate,
			Space:         d.Space,
			Environment:   apnsEnv,
			Locale:        d.Locale,
			Alert:         d.Alert,
		})
		if errors.Is(err, pushclient.ErrInvalidPushToken) {
			writeError(w, http.StatusGone, "activity expired")
			return
		}
		if err != nil {
			writeError(w, http.StatusBadGateway, "platform delivery failed")
			return
		}
		if resolvedEnv != "" {
			w.Header().Set(pushclient.RelayAPNsEnvHeader, resolvedEnv)
		}
		r.metrics.pushDelivered.Add(1)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}

	if !r.push.Available(d.Platform) || len(d.Token) < 16 || len(d.Token) > 4096 || strings.ContainsAny(d.Token, " \t\r\n") || len(d.Notice.Payload) > 4096 || len(d.Notice.Tag) != 64 {
		writeError(w, http.StatusBadRequest, "invalid notification")
		return
	}
	if d.Platform == "ios" {
		if _, err := hex.DecodeString(d.Token); err != nil {
			writeError(w, http.StatusBadRequest, "invalid APNs token")
			return
		}
	}
	if _, err := hex.DecodeString(d.Notice.Tag); err != nil {
		writeError(w, http.StatusBadRequest, "invalid notification tag")
		return
	}
	raw, err := base64.RawURLEncoding.DecodeString(d.Notice.Payload)
	if err != nil || len(raw) < 28 {
		writeError(w, http.StatusBadRequest, "invalid notification payload")
		return
	}
	switch d.Notice.Kind {
	case "request", "alert", "failure", "result", "test":
	default:
		writeError(w, http.StatusBadRequest, "invalid notification kind")
		return
	}

	ctx, cancel := context.WithTimeout(req.Context(), 12*time.Second)
	defer cancel()
	resolvedEnv, err := r.push.SendNoticeWithLocale(ctx, d.Platform, d.Token, apnsEnv, d.Locale, d.Notice)
	if errors.Is(err, pushclient.ErrInvalidPushToken) {
		writeError(w, http.StatusGone, "device token expired")
		return
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, "platform delivery failed")
		return
	}
	if resolvedEnv != "" {
		w.Header().Set(pushclient.RelayAPNsEnvHeader, resolvedEnv)
	}
	r.metrics.pushDelivered.Add(1)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (r *Relay) handlePushConfig(w http.ResponseWriter, _ *http.Request) {
	if r.push == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"available": false,
			"ios":       false,
			"android":   false,
		})
		return
	}
	ios := r.push.Available("ios")
	android := r.push.Available("android")
	resp := map[string]any{
		"available": ios || android,
		"ios":       ios,
		"android":   android,
	}
	if fb := r.push.Firebase; fb != nil {
		resp["firebase"] = fb
	}
	writeJSON(w, http.StatusOK, resp)
}

func (r *Relay) authorizePushRequest(req *http.Request) bool {
	tok := bearerToken(req)
	if tok == "" {
		return false
	}
	if r.push != nil && constantTimeSecretMatch(tok, r.push.RelayKey) {
		return true
	}
	if constantTimeSecretMatch(tok, r.cfg.InternalToken) {
		return true
	}
	if r.cfg.Mode == ModeStandalone && constantTimeSecretMatch(tok, r.cfg.Secret) {
		return true
	}
	return false
}
