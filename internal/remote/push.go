package remote

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"lever/internal/app"
	"lever/internal/model"
	"lever/internal/pushclient"
	p "lever/internal/remoteproto"
	"lever/internal/store"
)

func validLiveActivityMode(mode string) bool {
	return mode == "always" || mode == "attention" || mode == "off"
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func clipPushRunes(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if maxLen <= 0 || s == "" {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	return string(runes[:maxLen-1]) + "…"
}

func normalizePushDeviceName(name string) string {
	name = strings.TrimSpace(name)
	if len(name) > len(".local") && strings.EqualFold(name[len(name)-len(".local"):], ".local") {
		name = strings.TrimSpace(name[:len(name)-len(".local")])
	}
	return clipPushRunes(name, 24)
}

func (h *Host) pushDeviceName() string {
	if cloudName := strings.TrimSpace(h.cloudDeviceName()); cloudName != "" {
		return clipPushRunes(cloudName, 24)
	}
	hostName, _ := os.Hostname()
	return normalizePushDeviceName(hostName)
}

func runUserPromptSubtitle(run model.Run) string {
	for i := len(run.Items) - 1; i >= 0; i-- {
		if item := run.Items[i]; item.Kind == "user" && item.Message != nil {
			if label := strings.TrimSpace(store.TitlePrompt(model.Run{
				Input:       item.Message.Input,
				Attachments: item.Message.Attachments,
				References:  item.Message.References,
				Quote:       item.Message.Quote,
			})); label != "" {
				return label
			}
		}
	}
	return strings.TrimSpace(store.TitlePrompt(run))
}

func delegationReceiptsPushSubtitle(receipts []model.DelegationReceipt, locale string) string {
	if len(receipts) == 0 {
		return ""
	}
	var first string
	for _, rec := range receipts {
		title := strings.TrimSpace(rec.Title)
		if title == "" || strings.EqualFold(title, "New chat") {
			continue
		}
		first = title
		break
	}
	if first == "" {
		return ""
	}
	if len(receipts) == 1 {
		return first
	}
	if pushclient.IsChineseLocale(locale) {
		return fmt.Sprintf("%s 等 %d 项", clipPushRunes(first, 36), len(receipts))
	}
	return fmt.Sprintf("%s +%d more", clipPushRunes(first, 36), len(receipts)-1)
}

func (h *Host) resolveMainRunPushSubtitle(ctx context.Context, sessionID, runID, locale string) string {
	var raw string
	if runID != "" {
		_ = h.App.Store.DB.QueryRowContext(ctx, `SELECT data FROM runs WHERE id=?`, runID).Scan(&raw)
	}
	if raw == "" && sessionID != "" {
		_ = h.App.Store.DB.QueryRowContext(ctx, `SELECT data FROM runs
			WHERE session_id=? AND coalesce(json_extract(data,'$.superseded'),0)=0
			ORDER BY position DESC, rowid DESC LIMIT 1`, sessionID).Scan(&raw)
	}
	if raw != "" {
		var run model.Run
		if json.Unmarshal([]byte(raw), &run) == nil {
			if len(run.DelegationReceipts) > 0 {
				if title := delegationReceiptsPushSubtitle(run.DelegationReceipts, locale); title != "" {
					return clipPushRunes(title, 48)
				}
			} else if label := runUserPromptSubtitle(run); label != "" {
				return clipPushRunes(label, 48)
			}
		}
	}
	if sessionID == "" {
		return ""
	}
	var fallbackRaw string
	_ = h.App.Store.DB.QueryRowContext(ctx, `SELECT data FROM runs
		WHERE session_id=?
		  AND coalesce(json_extract(data,'$.superseded'),0)=0
		  AND json_array_length(COALESCE(json_extract(data,'$.delegationReceipts'),'[]')) = 0
		ORDER BY position DESC, rowid DESC LIMIT 1`, sessionID).Scan(&fallbackRaw)
	if fallbackRaw != "" {
		var run model.Run
		if json.Unmarshal([]byte(fallbackRaw), &run) == nil {
			if label := runUserPromptSubtitle(run); label != "" {
				return clipPushRunes(label, 48)
			}
		}
	}
	return ""
}

func (h *Host) loadInitialPushConfig() {
	path := strings.TrimSpace(os.Getenv("LEVER_PUSH_CONFIG"))
	if path == "" && h.App != nil && h.App.Store != nil && h.App.Store.Dir != "" {
		cand := filepath.Join(h.App.Store.Dir, "push.json")
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			path = cand
		}
	}
	if path == "" {
		return
	}
	if err := h.ConfigurePush(h.ctx, path); err != nil {
		slog.Warn("Direct LAN push configuration failed", "path", path, "error", err)
		return
	}
	slog.Info("Direct LAN push enabled", "path", path)
}

// ConfigurePush loads APNs / FCM / Push Relay credentials for direct LAN controllers.
func (h *Host) ConfigurePush(ctx context.Context, path string) error {
	prov, err := pushclient.Load(ctx, path)
	if err != nil {
		return err
	}
	h.SetPushProviders(prov)
	return nil
}

func (h *Host) SetPushProviders(prov *pushclient.Providers) {
	h.pushMu.Lock()
	h.push = prov
	h.pushMu.Unlock()
	h.wakeDirectPush()
}

func (h *Host) pushProviders() *pushclient.Providers {
	h.pushMu.RLock()
	defer h.pushMu.RUnlock()
	return h.push
}

func (h *Host) wakeDirectPush() {
	if h.pushWake == nil {
		return
	}
	select {
	case h.pushWake <- struct{}{}:
	default:
	}
}

func (h *Host) directScopeID() string {
	return h.App.Store.DeviceID
}

func (h *Host) directActivitySpace() string {
	return "direct:" + h.App.Store.DeviceID
}

func (q *peerRequest) isDirectScope() bool {
	id := q.host.directScopeID()
	return id != "" && q.actor.scope.HubID == id && q.actor.scope.SpaceID == id
}

func decodePeerJSON(r *http.Request, out any) error {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 32<<10))
	if err != nil {
		return &app.Error{Status: 400, Message: "invalid request body"}
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	if err := p.Decode(raw, out); err != nil {
		return &app.Error{Status: 400, Message: "invalid JSON: " + err.Error()}
	}
	return nil
}

func pushBoolPtr(v bool) *bool { return &v }

func (h *Host) readDirectPushSettings(ctx context.Context, controller string, state *p.PushSettings) (bool, error) {
	id := h.directScopeID()
	var silence, req, alert, res, fail int
	foundPush := false
	err := h.App.Store.DB.QueryRowContext(ctx, `SELECT silence_when_desktop_active,notify_requests,notify_alerts,notify_results,notify_failures
		FROM remote_push_devices WHERE hub=? AND space=? AND controller=?`, id, id, controller).Scan(&silence, &req, &alert, &res, &fail)
	if err == nil {
		foundPush = true
		state.Enabled = true
		state.SilenceWhenDesktopActive = silence != 0
		state.NotifyRequests = req != 0
		state.NotifyAlerts = pushBoolPtr(alert != 0)
		state.NotifyResults = res != 0
		state.NotifyFailures = fail != 0
	} else if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	var laMode string
	var laSilence int
	err = h.App.Store.DB.QueryRowContext(ctx, `SELECT mode,silence FROM remote_live_activity_devices
		WHERE hub=? AND space=? AND controller=?`, id, id, controller).Scan(&laMode, &laSilence)
	if err == nil {
		if validLiveActivityMode(laMode) {
			state.LiveActivityMode = laMode
		}
		state.LiveActivitySilence = laSilence != 0
	} else if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	return foundPush, nil
}

func (h *Host) hasCloudPush(ctx context.Context) bool {
	return h.relayCloud != nil && h.relayCloud.canDeliverCloudPush(ctx)
}

func (h *Host) directPushAvailable(ctx context.Context) bool {
	prov := h.pushProviders()
	return prov.Available("ios") || prov.Available("android") || h.hasCloudPush(ctx)
}

func (h *Host) defaultDirectPushSettings(ctx context.Context) p.PushSettings {
	return p.PushSettings{
		Available:                h.directPushAvailable(ctx),
		Enabled:                  false,
		SilenceWhenDesktopActive: true,
		NotifyRequests:           true,
		NotifyAlerts:             pushBoolPtr(true),
		NotifyResults:            true,
		NotifyFailures:           true,
		LiveActivityMode:         "always",
		LiveActivitySilence:      false,
	}
}

func (q *peerRequest) getPush(_ http.ResponseWriter, r *http.Request) (any, error) {
	if !q.isDirectScope() {
		out := q.host.defaultDirectPushSettings(r.Context())
		out.Available = false
		return out, nil
	}
	state := q.host.defaultDirectPushSettings(r.Context())
	if _, err := q.host.readDirectPushSettings(r.Context(), q.actor.device, &state); err != nil {
		return nil, err
	}
	return state, nil
}

func directPushReqLocale(r *http.Request) string {
	if r == nil {
		return ""
	}
	return pushclient.NormalizeLocale(r.Header.Get("Accept-Language"))
}

func directPushTr(locale, zh, en string) string {
	if pushclient.IsChineseLocale(locale) {
		return zh
	}
	return en
}

func (q *peerRequest) putPush(_ http.ResponseWriter, r *http.Request) (any, error) {
	if !q.isDirectScope() {
		return nil, &app.Error{Status: 403, Message: "push registration is only available for direct LAN peers"}
	}
	reqLoc := directPushReqLocale(r)
	prov := q.host.pushProviders()
	cloudPush := q.host.hasCloudPush(r.Context())
	if !prov.Available("ios") && !prov.Available("android") && !cloudPush {
		return nil, &app.Error{Status: 503, Message: directPushTr(reqLoc, "当前电脑尚未配置 APNs / Push Relay 或 Lever Cloud 推送服务", "Push notifications are not configured on this computer")}
	}
	var in p.PushRegistration
	if err := decodePeerJSON(r, &in); err != nil {
		return nil, err
	}
	if len(in.Key) != 32 || len(in.Token) < 16 || len(in.Token) > 4096 || strings.ContainsAny(in.Token, " \t\n\r") {
		return nil, &app.Error{Status: 400, Message: "invalid device push token"}
	}
	platform := strings.ToLower(strings.TrimSpace(in.Platform))
	_, isHexToken := hex.DecodeString(in.Token)
	if platform == "" {
		if isHexToken == nil {
			platform = "ios"
		} else {
			platform = "android"
		}
	}
	if platform != "ios" && platform != "android" && platform != "web" {
		return nil, &app.Error{Status: 400, Message: "unsupported push platform"}
	}
	if platform == "web" && !cloudPush {
		return nil, &app.Error{Status: 503, Message: directPushTr(reqLoc, "浏览器推送需要宿主机登录并启用 Lever Cloud", "Browser push requires Lever Cloud to be enabled on this computer")}
	}
	if platform == "ios" && isHexToken != nil {
		return nil, &app.Error{Status: 400, Message: "invalid APNs token"}
	}
	if !cloudPush && !prov.Available(platform) {
		return nil, &app.Error{Status: 503, Message: directPushTr(reqLoc, "当前电脑尚未配置该平台的推送服务", "Push notifications are not configured on this computer for this platform")}
	}
	if in.LiveActivityMode != nil && !validLiveActivityMode(*in.LiveActivityMode) {
		return nil, &app.Error{Status: 400, Message: "invalid liveActivityMode"}
	}
	apnsEnv, ok := pushclient.NormalizeAPNsEnvironment(in.Environment)
	if !ok {
		return nil, &app.Error{Status: 400, Message: "invalid APNs environment"}
	}
	devLocale := pushclient.NormalizeLocale(in.Locale)
	if devLocale == "" {
		devLocale = reqLoc
	}
	id := q.host.directScopeID()
	ctrl := q.actor.device
	err := q.host.App.Store.Write(r.Context(), func(tx *sql.Tx) error {
		sil, nReq, nAlert, nRes, nFail := 1, 1, 1, 1, 1
		_ = tx.QueryRow(`SELECT silence_when_desktop_active,notify_requests,notify_alerts,notify_results,notify_failures
			FROM remote_push_devices WHERE hub=? AND space=? AND controller=?`, id, id, ctrl).Scan(&sil, &nReq, &nAlert, &nRes, &nFail)
		if in.SilenceWhenDesktopActive != nil {
			sil = boolToInt(*in.SilenceWhenDesktopActive)
		}
		if in.NotifyRequests != nil {
			nReq = boolToInt(*in.NotifyRequests)
		}
		if in.NotifyAlerts != nil {
			nAlert = boolToInt(*in.NotifyAlerts)
		}
		if in.NotifyResults != nil {
			nRes = boolToInt(*in.NotifyResults)
		}
		if in.NotifyFailures != nil {
			nFail = boolToInt(*in.NotifyFailures)
		}
		if secrets := q.host.App.Store.Secrets; secrets != nil && len(in.Key) > 0 {
			if err := secrets.Set(store.HostSecretNamespace, store.PushSealSecretKey(id, id, ctrl), in.Key); err != nil {
				return err
			}
		}
		res, err := tx.Exec(`INSERT INTO remote_push_devices(hub,space,controller,platform,token,apns_env,locale,seal_key,silence_when_desktop_active,notify_requests,notify_alerts,notify_results,notify_failures)
			SELECT hub,space,controller,?,?,?,?,?,?,?,?,?,? FROM remote_trusted_controllers WHERE hub=? AND space=? AND controller=?
			ON CONFLICT(hub,space,controller) DO UPDATE SET
			platform=excluded.platform,
			token=excluded.token,
			apns_env=CASE WHEN excluded.apns_env<>'' THEN excluded.apns_env WHEN remote_push_devices.token=excluded.token THEN remote_push_devices.apns_env ELSE '' END,
			locale=CASE WHEN excluded.locale<>'' THEN excluded.locale ELSE remote_push_devices.locale END,
			seal_key=excluded.seal_key,
			silence_when_desktop_active=excluded.silence_when_desktop_active,
			notify_requests=excluded.notify_requests,notify_alerts=excluded.notify_alerts,notify_results=excluded.notify_results,notify_failures=excluded.notify_failures`,
			platform, in.Token, apnsEnv, devLocale, []byte{}, sil, nReq, nAlert, nRes, nFail, id, id, ctrl)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return &app.Error{Status: 403, Message: "untrusted direct controller"}
		}
		laMode := "always"
		laSil := 0
		_ = tx.QueryRow(`SELECT mode,silence FROM remote_live_activity_devices WHERE hub=? AND space=? AND controller=?`, id, id, ctrl).Scan(&laMode, &laSil)
		if in.LiveActivityMode != nil {
			laMode = *in.LiveActivityMode
		}
		if in.LiveActivitySilence != nil {
			laSil = boolToInt(*in.LiveActivitySilence)
		}
		_, err = tx.Exec(`INSERT INTO remote_live_activity_devices(hub,space,controller,platform,mode,silence,apns_env,locale)
			VALUES(?,?,?,'ios',?,?,?,?)
			ON CONFLICT(hub,space,controller) DO UPDATE SET mode=excluded.mode,silence=excluded.silence,
			apns_env=CASE WHEN excluded.apns_env<>'' THEN excluded.apns_env ELSE remote_live_activity_devices.apns_env END,
			locale=CASE WHEN excluded.locale<>'' THEN excluded.locale ELSE remote_live_activity_devices.locale END`,
			id, id, ctrl, laMode, laSil, apnsEnv, devLocale)
		return err
	})
	if err != nil {
		return nil, err
	}
	q.host.wakeDirectPush()
	state := q.host.defaultDirectPushSettings(r.Context())
	_, err = q.host.readDirectPushSettings(r.Context(), ctrl, &state)
	return state, err
}

func (q *peerRequest) patchPush(_ http.ResponseWriter, r *http.Request) (any, error) {
	if !q.isDirectScope() {
		return nil, &app.Error{Status: 403, Message: "push preferences are only available for direct LAN peers"}
	}
	var in p.PushPreferences
	if err := decodePeerJSON(r, &in); err != nil {
		return nil, err
	}
	if in.LiveActivityMode != nil && !validLiveActivityMode(*in.LiveActivityMode) {
		return nil, &app.Error{Status: 400, Message: "invalid liveActivityMode"}
	}
	id := q.host.directScopeID()
	ctrl := q.actor.device
	err := q.host.App.Store.Write(r.Context(), func(tx *sql.Tx) error {
		sets := make([]string, 0, 6)
		args := make([]any, 0, 9)
		if in.SilenceWhenDesktopActive != nil {
			sets = append(sets, "silence_when_desktop_active=?")
			args = append(args, boolToInt(*in.SilenceWhenDesktopActive))
		}
		if in.NotifyRequests != nil {
			sets = append(sets, "notify_requests=?")
			args = append(args, boolToInt(*in.NotifyRequests))
		}
		if in.NotifyAlerts != nil {
			sets = append(sets, "notify_alerts=?")
			args = append(args, boolToInt(*in.NotifyAlerts))
		}
		if in.NotifyResults != nil {
			sets = append(sets, "notify_results=?")
			args = append(args, boolToInt(*in.NotifyResults))
		}
		if in.NotifyFailures != nil {
			sets = append(sets, "notify_failures=?")
			args = append(args, boolToInt(*in.NotifyFailures))
		}
		var normLocale string
		if in.Locale != nil {
			normLocale = pushclient.NormalizeLocale(*in.Locale)
			if normLocale != "" {
				sets = append(sets, "locale=?")
				args = append(args, normLocale)
			}
		}
		if len(sets) > 0 {
			args = append(args, id, id, ctrl)
			if _, err := tx.Exec("UPDATE remote_push_devices SET "+strings.Join(sets, ",")+" WHERE hub=? AND space=? AND controller=?", args...); err != nil {
				return err
			}
		}
		if in.LiveActivityMode != nil || in.LiveActivitySilence != nil || normLocale != "" {
			laMode := "always"
			laSil := 0
			curLoc := ""
			_ = tx.QueryRow(`SELECT mode,silence,locale FROM remote_live_activity_devices WHERE hub=? AND space=? AND controller=?`, id, id, ctrl).Scan(&laMode, &laSil, &curLoc)
			if in.LiveActivityMode != nil {
				laMode = *in.LiveActivityMode
			}
			if in.LiveActivitySilence != nil {
				laSil = boolToInt(*in.LiveActivitySilence)
			}
			if normLocale != "" {
				curLoc = normLocale
			}
			if _, err := tx.Exec(`INSERT INTO remote_live_activity_devices(hub,space,controller,platform,mode,silence,locale)
				SELECT hub,space,controller,'ios',?,?,? FROM remote_trusted_controllers WHERE hub=? AND space=? AND controller=?
				ON CONFLICT(hub,space,controller) DO UPDATE SET mode=excluded.mode,silence=excluded.silence,
				locale=CASE WHEN excluded.locale<>'' THEN excluded.locale ELSE remote_live_activity_devices.locale END`,
				laMode, laSil, curLoc, id, id, ctrl); err != nil {
				return err
			}
			if laMode == "off" {
				if _, err := tx.Exec(`DELETE FROM remote_live_activities WHERE hub=? AND space=? AND controller=?`, id, id, ctrl); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	q.host.wakeDirectPush()
	state := q.host.defaultDirectPushSettings(r.Context())
	found, err := q.host.readDirectPushSettings(r.Context(), ctrl, &state)
	if err != nil {
		return nil, err
	}
	if !found {
		if in.SilenceWhenDesktopActive != nil {
			state.SilenceWhenDesktopActive = *in.SilenceWhenDesktopActive
		}
		if in.NotifyRequests != nil {
			state.NotifyRequests = *in.NotifyRequests
		}
		if in.NotifyAlerts != nil {
			state.NotifyAlerts = pushBoolPtr(*in.NotifyAlerts)
		}
		if in.NotifyResults != nil {
			state.NotifyResults = *in.NotifyResults
		}
		if in.NotifyFailures != nil {
			state.NotifyFailures = *in.NotifyFailures
		}
	}
	return state, nil
}

func (h *Host) resolvePushSealKey(hub, space, controller string, fallback []byte) ([]byte, error) {
	if secrets := h.App.Store.Secrets; secrets != nil {
		raw, ok, err := secrets.Get(store.HostSecretNamespace, store.PushSealSecretKey(hub, space, controller))
		if err != nil {
			return nil, fmt.Errorf("read notification key: %w", err)
		}
		if ok && len(raw) > 0 {
			return raw, nil
		}
	}
	return fallback, nil
}

func (q *peerRequest) deletePush(_ http.ResponseWriter, r *http.Request) (any, error) {
	if !q.isDirectScope() {
		return nil, &app.Error{Status: 403, Message: "push is only available for direct LAN peers"}
	}
	id := q.host.directScopeID()
	if err := q.host.App.Store.Write(r.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM remote_push_devices WHERE hub=? AND space=? AND controller=?`, id, id, q.actor.device)
		return err
	}); err != nil {
		return nil, err
	}
	if secrets := q.host.App.Store.Secrets; secrets != nil {
		_ = secrets.Delete(store.HostSecretNamespace, store.PushSealSecretKey(id, id, q.actor.device))
	}
	state := q.host.defaultDirectPushSettings(r.Context())
	_, err := q.host.readDirectPushSettings(r.Context(), q.actor.device, &state)
	return state, err
}

func (q *peerRequest) testPush(_ http.ResponseWriter, r *http.Request) (any, error) {
	if !q.isDirectScope() {
		return nil, &app.Error{Status: 403, Message: "push test is only available for direct LAN peers"}
	}
	reqLoc := directPushReqLocale(r)
	prov := q.host.pushProviders()
	useCloudPush := prov == nil && q.host.hasCloudPush(r.Context())
	if !prov.Available("ios") && !prov.Available("android") && !useCloudPush {
		return nil, &app.Error{Status: 503, Message: directPushTr(reqLoc, "当前电脑尚未配置 APNs / Push Relay 或 Lever Cloud 推送服务", "Push notifications are not configured on this computer")}
	}
	id := q.host.directScopeID()
	var platform, tok, apnsEnv, devLoc string
	var sealKey []byte
	err := q.host.App.Store.DB.QueryRowContext(r.Context(), `SELECT platform,token,apns_env,locale,seal_key FROM remote_push_devices
		WHERE hub=? AND space=? AND controller=?`, id, id, q.actor.device).Scan(&platform, &tok, &apnsEnv, &devLoc, &sealKey)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, &app.Error{Status: 400, Message: directPushTr(reqLoc, "请先开启锁屏与后台通知", "Enable push notifications first")}
	}
	if err != nil {
		return nil, err
	}
	sealKey, err = q.host.resolvePushSealKey(id, id, q.actor.device, sealKey)
	if err != nil {
		return nil, err
	}
	if !useCloudPush && !prov.Available(platform) {
		if q.host.hasCloudPush(r.Context()) {
			useCloudPush = true
		} else {
			return nil, &app.Error{Status: 503, Message: directPushTr(reqLoc, "当前电脑尚未配置该平台的推送服务", "Push notifications are not configured for this platform")}
		}
	}
	loc := devLoc
	if loc == "" {
		loc = reqLoc
	}
	notice := p.PushNotice{
		HubID:      id,
		SpaceID:    id,
		DeviceID:   id,
		DeviceName: q.host.pushDeviceName(),
		RunID:      p.NewID(),
		Kind:       "test",
		Summary:    directPushTr(loc, "端到端加密锁屏推送链路工作正常", "End-to-end encrypted push delivery is working"),
	}
	env, err := p.SealPush(notice, sealKey)
	if err != nil {
		return nil, err
	}
	timeout, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	var resolvedEnv string
	if useCloudPush {
		err = q.host.relayCloud.deliverCloudBlindPush(timeout, q.actor.device, loc, env)
	} else {
		resolvedEnv, err = prov.SendNoticeWithLocale(timeout, platform, tok, apnsEnv, loc, env)
	}
	if err != nil {
		if errors.Is(err, pushclient.ErrInvalidPushToken) {
			_ = q.host.App.Store.Write(r.Context(), func(tx *sql.Tx) error {
				_, e := tx.Exec(`DELETE FROM remote_push_devices WHERE hub=? AND space=? AND controller=? AND token=?`, id, id, q.actor.device, tok)
				return e
			})
			if secrets := q.host.App.Store.Secrets; secrets != nil {
				_ = secrets.Delete(store.HostSecretNamespace, store.PushSealSecretKey(id, id, q.actor.device))
			}
			return nil, &app.Error{Status: 410, Message: directPushTr(loc, "推送令牌已失效，请重新开启锁屏通知", "Push token expired. Please re-enable push notifications")}
		}
		return nil, &app.Error{Status: 502, Message: err.Error()}
	}
	if platform == "ios" && resolvedEnv != "" && resolvedEnv != apnsEnv {
		_ = q.host.App.Store.Write(r.Context(), func(tx *sql.Tx) error {
			_, _ = tx.Exec(`UPDATE remote_push_devices SET apns_env=? WHERE hub=? AND space=? AND controller=? AND token=?`, resolvedEnv, id, id, q.actor.device, tok)
			_, _ = tx.Exec(`UPDATE remote_live_activity_devices SET apns_env=? WHERE hub=? AND space=? AND controller=? AND apns_env=''`, resolvedEnv, id, id, q.actor.device)
			return nil
		})
	}
	return true, nil
}

func (q *peerRequest) putLiveActivity(_ http.ResponseWriter, r *http.Request) (any, error) {
	if !q.isDirectScope() {
		return nil, &app.Error{Status: 403, Message: "live activity is only available for direct LAN peers"}
	}
	prov := q.host.pushProviders()
	if !prov.Available("ios") {
		return nil, &app.Error{Status: 503, Message: directPushTr(directPushReqLocale(r), "当前电脑尚未配置 APNs / Push Relay 推送服务", "APNs / Push Relay is not configured on this computer")}
	}
	var in p.LiveActivityRegistration
	if err := decodePeerJSON(r, &in); err != nil {
		return nil, err
	}
	if in.ActivityID == "" || len(in.ActivityID) > 128 {
		return nil, &app.Error{Status: 400, Message: "invalid activity"}
	}
	rawTok, err := hex.DecodeString(in.Token)
	if err != nil || len(rawTok) < 16 || len(rawTok) > 256 {
		return nil, &app.Error{Status: 400, Message: "invalid live activity token"}
	}
	apnsEnv, ok := pushclient.NormalizeAPNsEnvironment(in.Environment)
	if !ok {
		return nil, &app.Error{Status: 400, Message: "invalid APNs environment"}
	}
	var base pushclient.ActivityState
	if in.State != nil {
		cand := pushclient.ActivityState{
			Phase:          in.State.Phase,
			RunningCount:   in.State.RunningCount,
			WaitingCount:   in.State.WaitingCount,
			CompletedCount: in.State.CompletedCount,
			FailedCount:    in.State.FailedCount,
			StartedAt:      in.State.StartedAt,
		}
		if cand.Valid() {
			base = cand
		}
	}
	id := q.host.directScopeID()
	ctrl := q.actor.device
	now := time.Now().Unix()
	if err := q.host.App.Store.Write(r.Context(), func(tx *sql.Tx) error {
		var trusted bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM remote_trusted_controllers WHERE hub=? AND space=? AND controller=?)`, id, id, ctrl).Scan(&trusted); err != nil {
			return err
		}
		if !trusted {
			return &app.Error{Status: 403, Message: "untrusted direct controller"}
		}
		if _, err := tx.Exec(`INSERT INTO remote_live_activity_devices(hub,space,controller,platform,apns_env) VALUES(?,?,?,'ios',?)
			ON CONFLICT(hub,space,controller) DO UPDATE SET
			apns_env=CASE WHEN excluded.apns_env<>'' THEN excluded.apns_env ELSE remote_live_activity_devices.apns_env END`, id, id, ctrl, apnsEnv); err != nil {
			return err
		}
		effectiveEnv := apnsEnv
		if effectiveEnv == "" {
			_ = tx.QueryRow(`SELECT coalesce(nullif(d.apns_env,''), coalesce(p.apns_env,''))
				FROM remote_live_activity_devices d
				LEFT JOIN remote_push_devices p ON (p.hub,p.space,p.controller)=(d.hub,d.space,d.controller)
				WHERE d.hub=? AND d.space=? AND d.controller=?`, id, id, ctrl).Scan(&effectiveEnv)
		}
		_, err := tx.Exec(`INSERT INTO remote_live_activities(
			hub,space,controller,activity,token,apns_env,lifecycle,phase,running_count,waiting_count,completed_count,failed_count,started_at,created_at,dismiss_at,last_sent,last_apns_ts,alert_pending,due,attempts,revision,expires
		) VALUES(?,?,?,?,?,?,'active',?,?,?,?,?,?,?,0,0,0,0,0,0,1,?)
		ON CONFLICT(hub,space,controller) DO UPDATE SET
			activity=excluded.activity,
			token=excluded.token,
			apns_env=CASE WHEN excluded.apns_env<>'' THEN excluded.apns_env WHEN token=excluded.token THEN apns_env ELSE '' END,
			expires=excluded.expires,
			lifecycle=CASE WHEN activity=excluded.activity THEN lifecycle ELSE 'active' END,
			phase=CASE WHEN activity=excluded.activity THEN phase ELSE excluded.phase END,
			running_count=CASE WHEN activity=excluded.activity THEN running_count ELSE excluded.running_count END,
			waiting_count=CASE WHEN activity=excluded.activity THEN waiting_count ELSE excluded.waiting_count END,
			completed_count=CASE WHEN activity=excluded.activity THEN completed_count ELSE excluded.completed_count END,
			failed_count=CASE WHEN activity=excluded.activity THEN failed_count ELSE excluded.failed_count END,
			started_at=CASE WHEN activity=excluded.activity THEN started_at ELSE excluded.started_at END,
			created_at=CASE WHEN activity=excluded.activity AND created_at>0 THEN created_at ELSE excluded.created_at END,
			dismiss_at=CASE WHEN activity=excluded.activity THEN dismiss_at ELSE 0 END,
			last_apns_ts=CASE WHEN activity=excluded.activity THEN last_apns_ts ELSE 0 END,
			alert_pending=CASE WHEN activity=excluded.activity THEN alert_pending ELSE 0 END,
			revision=revision+1,
			due=CASE WHEN activity=excluded.activity THEN due ELSE 0 END`,
			id, id, ctrl, in.ActivityID, in.Token, effectiveEnv,
			base.Phase, base.RunningCount, base.WaitingCount, base.CompletedCount, base.FailedCount, base.StartedAt, now, now+8*3600)
		return err
	}); err != nil {
		return nil, err
	}
	_ = q.host.reconcileDirectLiveActivities(r.Context())
	q.host.wakeDirectPush()
	return true, nil
}

func (q *peerRequest) deleteLiveActivity(_ http.ResponseWriter, r *http.Request) (any, error) {
	if !q.isDirectScope() {
		return nil, &app.Error{Status: 403, Message: "live activity is only available for direct LAN peers"}
	}
	var in p.LiveActivityRegistration
	if err := decodePeerJSON(r, &in); err != nil {
		return nil, err
	}
	id := q.host.directScopeID()
	if err := q.host.App.Store.Write(r.Context(), func(tx *sql.Tx) error {
		if in.ActivityID != "" {
			_, err := tx.Exec(`DELETE FROM remote_live_activities WHERE hub=? AND space=? AND controller=? AND activity=?`, id, id, q.actor.device, in.ActivityID)
			return err
		}
		_, err := tx.Exec(`DELETE FROM remote_live_activities WHERE hub=? AND space=? AND controller=?`, id, id, q.actor.device)
		return err
	}); err != nil {
		return nil, err
	}
	return true, nil
}

func (q *peerRequest) putLiveActivityStart(_ http.ResponseWriter, r *http.Request) (any, error) {
	if !q.isDirectScope() {
		return nil, &app.Error{Status: 403, Message: "live activity start is only available for direct LAN peers"}
	}
	prov := q.host.pushProviders()
	if !prov.Available("ios") {
		return nil, &app.Error{Status: 503, Message: directPushTr(directPushReqLocale(r), "当前电脑尚未配置 APNs / Push Relay 推送服务", "APNs / Push Relay is not configured on this computer")}
	}
	var in p.LiveActivityStartRegistration
	if err := decodePeerJSON(r, &in); err != nil {
		return nil, err
	}
	rawTok, err := hex.DecodeString(in.Token)
	if err != nil || len(rawTok) < 16 || len(rawTok) > 256 {
		return nil, &app.Error{Status: 400, Message: "invalid live activity start token"}
	}
	apnsEnv, ok := pushclient.NormalizeAPNsEnvironment(in.Environment)
	if !ok {
		return nil, &app.Error{Status: 400, Message: "invalid APNs environment"}
	}
	id := q.host.directScopeID()
	ctrl := q.actor.device
	if err := q.host.App.Store.Write(r.Context(), func(tx *sql.Tx) error {
		effectiveEnv := apnsEnv
		if effectiveEnv == "" {
			_ = tx.QueryRow(`SELECT apns_env FROM remote_push_devices WHERE hub=? AND space=? AND controller=?`, id, id, ctrl).Scan(&effectiveEnv)
		}
		res, err := tx.Exec(`INSERT INTO remote_live_activity_devices(hub,space,controller,platform,start_token,apns_env,last_start_sent,start_retry_after)
			SELECT hub,space,controller,'ios',?,?,0,0 FROM remote_trusted_controllers WHERE hub=? AND space=? AND controller=?
			ON CONFLICT(hub,space,controller) DO UPDATE SET
			start_token=excluded.start_token,
			apns_env=CASE WHEN excluded.apns_env<>'' THEN excluded.apns_env WHEN start_token=excluded.start_token THEN remote_live_activity_devices.apns_env ELSE '' END,
			last_start_sent=CASE WHEN start_token=excluded.start_token THEN last_start_sent ELSE 0 END,
			start_retry_after=0`,
			in.Token, effectiveEnv, id, id, ctrl)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return &app.Error{Status: 403, Message: "untrusted direct controller"}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	q.host.wakeDirectPush()
	return true, nil
}

func (q *peerRequest) deleteLiveActivityStart(_ http.ResponseWriter, r *http.Request) (any, error) {
	if !q.isDirectScope() {
		return nil, &app.Error{Status: 403, Message: "live activity start is only available for direct LAN peers"}
	}
	id := q.host.directScopeID()
	if err := q.host.App.Store.Write(r.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE remote_live_activity_devices SET start_token='',last_start_sent=0,start_retry_after=0
			WHERE hub=? AND space=? AND controller=?`, id, id, q.actor.device)
		return err
	}); err != nil {
		return nil, err
	}
	return true, nil
}

// runDirectPush owns direct-LAN encrypted Alert Push and Live Activity delivery.
func (h *Host) runDirectPush() {
	defer h.wg.Done()
	seenPendingReqs := map[string]bool{}
	seenTerminalRuns := map[string]int64{}
	seeded := false
	seedWatermarks := func() {
		id := h.directScopeID()
		rows, err := h.App.Store.ReadDB().QueryContext(h.ctx, `SELECT q.id FROM requests q JOIN peer_chats v ON v.chat_id=q.chat_id AND v.hub=? AND v.space=? WHERE q.status='pending'`, id, id)
		if err == nil {
			for rows.Next() {
				var rid string
				if rows.Scan(&rid) == nil {
					seenPendingReqs[rid] = true
				}
			}
			rows.Close()
		}
		nowUnix := time.Now().Unix()
		cutoff := time.Now().UTC().Add(-5 * time.Minute).Format(time.RFC3339)
		rows, err = h.App.Store.ReadDB().QueryContext(h.ctx, `SELECT r.id FROM runs r JOIN peer_chats v ON v.chat_id=r.chat_id AND v.hub=? AND v.space=?
			WHERE (r.status IN ('completed','failed','interrupted') AND coalesce(json_extract(r.data,'$.finishedAt'),'') >= ?)
			OR (r.status='paused' AND coalesce(json_extract(r.data,'$.guardrail.triggeredAt'),'') >= ?)`, id, id, cutoff, cutoff)
		if err == nil {
			for rows.Next() {
				var rid string
				if rows.Scan(&rid) == nil {
					seenTerminalRuns[rid] = nowUnix
				}
			}
			rows.Close()
		}
		seeded = true
	}

	storeChanged, unsubStore := h.App.Store.Subscribe()
	defer unsubStore()

	dirty := true
	var tick *time.Ticker
	defer func() {
		if tick != nil {
			tick.Stop()
		}
	}()
	for h.ctx.Err() == nil {
		hasLocalProv := h.pushProviders() != nil
		hasCloud := h.hasCloudPush(h.ctx)
		if !hasLocalProv && !hasCloud {
			if tick != nil {
				tick.Stop()
				tick = nil
			}
			select {
			case <-h.ctx.Done():
				return
			case <-h.pushWake:
				dirty = true
			}
			continue
		}
		if tick == nil {
			tick = time.NewTicker(2 * time.Second)
		}
		if !seeded {
			seedWatermarks()
			if latest, err := h.App.Store.LatestEventSequence(h.ctx); err == nil {
				h.directNoticeSeq.Store(latest)
			}
		}
		if dirty {
			dirty = false
			_ = h.scanDirectPushEvents(h.ctx, seenPendingReqs, seenTerminalRuns)
			if hasLocalProv {
				_ = h.reconcileDirectLiveActivities(h.ctx)
			}
		}
		for h.ctx.Err() == nil {
			sentNotice, err1 := h.deliverDirectPushNext(h.ctx)
			if err1 != nil && h.ctx.Err() == nil {
				slog.Warn("Direct/Cloud push delivery", "error", err1)
			}
			var sentLive bool
			var err2 error
			if hasLocalProv {
				sentLive, err2 = h.deliverDirectLiveActivity(h.ctx)
				if err2 != nil && h.ctx.Err() == nil {
					slog.Warn("Direct LAN live activity delivery", "error", err2)
				}
			}
			if !(sentNotice || sentLive) || err1 != nil || err2 != nil {
				break
			}
		}
		select {
		case <-h.ctx.Done():
			return
		case <-storeChanged:
			dirty = true
		case <-h.pushWake:
			dirty = true
		case <-tick.C:
		}
	}
}

func (h *Host) scanDirectPushEvents(ctx context.Context, seenPendingReqs map[string]bool, seenTerminalRuns map[string]int64) error {
	id := h.directScopeID()
	now := time.Now()
	nowUnix := now.Unix()
	expires := now.Add(24 * time.Hour).Unix()

	type pendingEv struct {
		kind, object, status, filterExpr string
	}
	var queue []pendingEv

	// Pending requests.
	reqRows, err := h.App.Store.ReadDB().QueryContext(ctx, `SELECT q.id FROM requests q JOIN peer_chats v ON v.chat_id=q.chat_id AND v.hub=? AND v.space=? WHERE q.status='pending'`, id, id)
	if err == nil {
		currentPending := map[string]bool{}
		for reqRows.Next() {
			var qid string
			if reqRows.Scan(&qid) == nil {
				currentPending[qid] = true
				if !seenPendingReqs[qid] {
					seenPendingReqs[qid] = true
					queue = append(queue, pendingEv{kind: "request", object: qid, status: "pending", filterExpr: "notify_requests=1"})
				}
			}
		}
		reqRows.Close()
		for old := range seenPendingReqs {
			if !currentPending[old] {
				delete(seenPendingReqs, old)
			}
		}
	}

	// Recently finished runs (within 2 minutes).
	cutoffISO := now.UTC().Add(-2 * time.Minute).Format(time.RFC3339)
	runRows, err := h.App.Store.ReadDB().QueryContext(ctx, `SELECT r.id, r.status,
		CASE WHEN r.status='paused' THEN coalesce(json_extract(r.data,'$.guardrail.triggeredAt'),'') ELSE coalesce(json_extract(r.data,'$.finishedAt'),'') END
		FROM runs r JOIN peer_chats v ON v.chat_id=r.chat_id AND v.hub=? AND v.space=?
		WHERE coalesce(json_extract(r.data,'$.superseded'),0)=0
		AND (
			(r.status IN ('completed','failed','interrupted')
			 AND NOT (r.status='completed' AND (coalesce(json_extract(r.data,'$.quiet'),0)=1 OR coalesce(json_extract(r.data,'$.customNotified'),0)=1))
			 AND NOT (r.status='failed' AND coalesce(json_extract(r.data,'$.quietFailure'),0)=1)
			 AND NOT (r.status='failed' AND coalesce(json_extract(r.data,'$.guardrail.kind'),'')='stall' AND coalesce(json_extract(r.data,'$.autoRetryAt'),'')<>'')
			 AND NOT EXISTS (
				SELECT 1 FROM delegation_runs dr
				JOIN sessions ps ON ps.id=dr.parent_session_id
				JOIN chats pc ON pc.id=ps.chat_id
				JOIN agents pa ON pa.id=pc.agent_id
				WHERE dr.child_run_id=r.id
				  AND dr.auto_wake=1
				  AND (dr.receipt_consumed=0 OR dr.wake_run_id<>'')
				  AND coalesce(json_extract(pa.data,'$.archived'),0)=0
			 )
			 AND NOT (
				r.status='completed'
				AND coalesce(CAST(json_extract(r.data,'$.unreadSequence') AS INTEGER),0) > 0
				AND EXISTS (
					SELECT 1 FROM sessions s
					WHERE s.id=r.session_id
					  AND s.activity IS NOT NULL
					  AND (
						coalesce(CAST(json_extract(s.activity,'$.readSequence') AS INTEGER),0) >= CAST(json_extract(r.data,'$.unreadSequence') AS INTEGER)
						OR EXISTS (
							SELECT 1 FROM json_each(CASE WHEN json_type(s.activity,'$.readAhead')='array' THEN json_extract(s.activity,'$.readAhead') ELSE '[]' END) ra
							WHERE CAST(json_extract(ra.value,'$.after') AS INTEGER) < CAST(json_extract(r.data,'$.unreadSequence') AS INTEGER)
							  AND CAST(json_extract(ra.value,'$.through') AS INTEGER) >= CAST(json_extract(r.data,'$.unreadSequence') AS INTEGER)
						)
					  )
				)
			 )
			 AND coalesce(json_extract(r.data,'$.finishedAt'),'') >= ?)
			OR (r.status='paused' AND coalesce(json_extract(r.data,'$.guardrail.triggeredAt'),'') >= ?)
		)`, id, id, cutoffISO, cutoffISO)
	if err == nil {
		for runRows.Next() {
			var rid, status, fin string
			if runRows.Scan(&rid, &status, &fin) == nil {
				if finUnix := parseISOUnix(fin); finUnix == 0 || nowUnix-finUnix > 120 {
					continue
				}
				if _, ok := seenTerminalRuns[rid]; ok {
					continue
				}
				seenTerminalRuns[rid] = nowUnix
				filterExpr := "notify_results=1"
				if status == "failed" || status == "interrupted" || status == "paused" {
					filterExpr = "notify_failures=1"
				}
				queue = append(queue, pendingEv{kind: "run", object: rid, status: status, filterExpr: filterExpr})
			}
		}
		runRows.Close()
		for rid, seenAt := range seenTerminalRuns {
			if nowUnix-seenAt > 600 {
				delete(seenTerminalRuns, rid)
			}
		}
	}

	// Recent session-scoped watch / mid-run notifications (incremental by sequence).
	sinceNoticeSeq := h.directNoticeSeq.Load()
	noticeRows, err := h.App.Store.ReadDB().QueryContext(ctx, `SELECT
		e.sequence,
		coalesce(json_extract(e.data,'$.scriptNotification.id'),''),
		coalesce(json_extract(e.data,'$.scriptNotification.severity'),'info'),
		coalesce(json_extract(e.data,'$.scriptNotification.createdAt'),'')
		FROM events e
		JOIN peer_chats v ON v.chat_id=coalesce(json_extract(e.data,'$.chatId'),'') AND v.hub=? AND v.space=?
		WHERE e.sequence > ?
		  AND json_extract(e.data,'$.type')='script-notification'
		  AND coalesce(json_extract(e.data,'$.scriptNotification.createdAt'),'') >= ?
		ORDER BY e.sequence ASC LIMIT 32`, id, id, sinceNoticeSeq, cutoffISO)
	if err == nil {
		maxSeq := sinceNoticeSeq
		for noticeRows.Next() {
			var seq int64
			var nid, sev, createdAt string
			if noticeRows.Scan(&seq, &nid, &sev, &createdAt) == nil {
				if seq > maxSeq {
					maxSeq = seq
				}
				if nid == "" {
					continue
				}
				if ts := parseISOUnix(createdAt); ts == 0 || nowUnix-ts > 120 {
					continue
				}
				seenKey := "notice:" + nid
				if _, ok := seenTerminalRuns[seenKey]; ok {
					continue
				}
				seenTerminalRuns[seenKey] = nowUnix
				filterExpr := "notify_alerts=1"
				if sev == "error" {
					filterExpr = "(notify_alerts=1 OR notify_failures=1)"
				}
				queue = append(queue, pendingEv{kind: "notice", object: nid, status: sev, filterExpr: filterExpr})
			}
		}
		noticeRows.Close()
		if maxSeq > sinceNoticeSeq {
			h.directNoticeSeq.Store(maxSeq)
		} else if latest, lerr := h.App.Store.LatestEventSequence(ctx); lerr == nil && latest > sinceNoticeSeq {
			h.directNoticeSeq.Store(latest)
		}
	}

	if len(queue) == 0 {
		return nil
	}
	return h.App.Store.Write(ctx, func(tx *sql.Tx) error {
		for _, ev := range queue {
			if _, err := tx.Exec(`INSERT INTO remote_push_outbox(hub,space,controller,kind,object,status,due,expires)
				SELECT hub,space,controller,?,?,?,?,? FROM remote_push_devices
				WHERE hub=? AND space=? AND `+ev.filterExpr+`
				ON CONFLICT(hub,space,controller,kind,object) DO UPDATE SET status=excluded.status,due=excluded.due,expires=excluded.expires,attempts=0`,
				ev.kind, ev.object, ev.status, nowUnix, expires, id, id); err != nil {
				return err
			}
		}
		return nil
	})
}

func (h *Host) deliverDirectPushNext(ctx context.Context) (bool, error) {
	prov := h.pushProviders()
	hasCloud := h.hasCloudPush(ctx)
	if prov == nil && !hasCloud {
		return false, nil
	}
	id := h.directScopeID()
	nowUnix := time.Now().Unix()

	var rowID, expires int64
	var attempts int
	var controller, kind, object, status, platform, tok, apnsEnv, devLoc string
	var sealKey []byte
	var silenceDesktop, nReq, nAlert, nRes, nFail int
	err := h.App.Store.DB.QueryRowContext(ctx, `SELECT q.id,q.attempts,q.controller,q.kind,q.object,q.status,q.expires,
		p.platform,p.token,p.apns_env,p.locale,p.seal_key,p.silence_when_desktop_active,p.notify_requests,p.notify_alerts,p.notify_results,p.notify_failures
		FROM remote_push_outbox q
		JOIN remote_push_devices p ON (p.hub,p.space,p.controller)=(q.hub,q.space,q.controller)
		WHERE q.hub=? AND q.space=? AND q.due<=? ORDER BY q.due,q.id LIMIT 1`, id, id, nowUnix).Scan(
		&rowID, &attempts, &controller, &kind, &object, &status, &expires,
		&platform, &tok, &apnsEnv, &devLoc, &sealKey, &silenceDesktop, &nReq, &nAlert, &nRes, &nFail)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	retry := func(cause error) (bool, error) {
		delay := min(3600, 5<<min(attempts, 10))
		writeErr := h.App.Store.Write(ctx, func(tx *sql.Tx) error {
			_, e := tx.Exec(`UPDATE remote_push_outbox SET attempts=attempts+1,due=? WHERE id=? AND status=?`, nowUnix+int64(delay), rowID, status)
			return e
		})
		return writeErr == nil, errors.Join(cause, writeErr)
	}

	var notice p.PushNotice
	valid := false
	if expires > nowUnix && !(silenceDesktop != 0 && h.App.DesktopActiveFresh()) {
		notice = p.PushNotice{
			HubID:      id,
			SpaceID:    id,
			DeviceID:   id,
			DeviceName: h.pushDeviceName(),
		}
		var chatID, sessionID, agentID, reqType, curStatus, reqData string
		var noticeTitle, noticeBody string
		if kind == "request" {
			err = h.App.Store.DB.QueryRowContext(ctx, `SELECT q.chat_id,coalesce(json_extract(q.data,'$.sessionId'),''),q.run_id,q.status,coalesce(json_extract(q.data,'$.kind'),''),q.data
				FROM requests q JOIN peer_chats v ON v.chat_id=q.chat_id AND v.hub=? AND v.space=? WHERE q.id=?`, id, id, object).Scan(&chatID, &sessionID, &notice.RunID, &curStatus, &reqType, &reqData)
			if err == nil && curStatus == "pending" && nReq != 0 {
				notice.Kind = "request"
				notice.RequestID = object
				if reqType == "question" {
					notice.RequestKind = "question"
					notice.Summary = directPushTr(devLoc, "等待你回答，点击处理", "Waiting for your answer. Tap to respond")
				} else {
					notice.RequestKind = "approval"
					notice.Summary = directPushTr(devLoc, "等待你审批，点击处理", "Waiting for your approval. Tap to review")
					var req struct {
						AllowOnce *struct {
							OptionID string `json:"optionId"`
						} `json:"allowOnce"`
						Options []struct {
							ID    string `json:"id"`
							Allow *bool  `json:"allow"`
						} `json:"options"`
					}
					if json.Unmarshal([]byte(reqData), &req) == nil {
						if req.AllowOnce != nil && req.AllowOnce.OptionID != "" {
							notice.AllowOptionID = req.AllowOnce.OptionID
						}
						for _, opt := range req.Options {
							if opt.ID == "" || opt.Allow == nil {
								continue
							}
							if *opt.Allow && notice.AllowOptionID == "" {
								notice.AllowOptionID = opt.ID
							} else if !*opt.Allow && notice.DenyOptionID == "" {
								notice.DenyOptionID = opt.ID
							}
						}
					}
				}
				valid = true
			}
		} else if kind == "run" {
			var guardrailKind string
			var customNotified int
			err = h.App.Store.DB.QueryRowContext(ctx, `SELECT r.chat_id,r.session_id,r.agent_id,r.status,coalesce(json_extract(r.data,'$.guardrail.kind'),''),coalesce(json_extract(r.data,'$.customNotified'),0)
				FROM runs r JOIN peer_chats v ON v.chat_id=r.chat_id AND v.hub=? AND v.space=?
				WHERE r.id=? AND coalesce(json_extract(r.data,'$.superseded'),0)=0`, id, id, object).Scan(&chatID, &sessionID, &agentID, &curStatus, &guardrailKind, &customNotified)
			if err == nil && curStatus == status {
				switch curStatus {
				case "completed":
					if nRes != 0 && customNotified == 0 {
						notice.Kind = "result"
						notice.SubKind = "completed"
						notice.RunID = object
						notice.Summary = directPushTr(devLoc, "任务已完成，点击查看结果", "Task completed. Tap to view result")
						valid = true
					}
				case "failed", "interrupted", "paused":
					if nFail != 0 && (curStatus != "paused" || guardrailKind != "") {
						notice.Kind = "failure"
						notice.RunID = object
						switch {
						case guardrailKind == "loop" && curStatus == "paused":
							notice.Summary = directPushTr(devLoc, "检测到重复工具调用，已自动暂停，点击查看", "Repeated tool call detected; auto-paused. Tap to view")
						case guardrailKind == "loop":
							notice.Summary = directPushTr(devLoc, "检测到重复工具调用，已自动停止，点击查看", "Repeated tool call detected; auto-stopped. Tap to view")
						case guardrailKind == "stall":
							notice.Summary = directPushTr(devLoc, "长时间无响应，已自动停止，点击查看", "Unresponsive for too long; auto-stopped. Tap to view")
						case curStatus == "interrupted":
							notice.Summary = directPushTr(devLoc, "执行已中断，点击查看", "Run interrupted. Tap to view")
						default:
							notice.Summary = directPushTr(devLoc, "执行失败，点击查看", "Run failed. Tap to view")
						}
						valid = true
					}
				}
			}
		} else if kind == "notice" {
			var nRunID, nTitle, nBody, nSev string
			err = h.App.Store.DB.QueryRowContext(ctx, `SELECT
				coalesce(json_extract(e.data,'$.chatId'),''),
				coalesce(json_extract(e.data,'$.sessionId'),''),
				coalesce(json_extract(e.data,'$.runId'),''),
				coalesce(json_extract(e.data,'$.scriptNotification.title'),''),
				coalesce(json_extract(e.data,'$.scriptNotification.body'),''),
				coalesce(json_extract(e.data,'$.scriptNotification.severity'),'info')
				FROM events e
				JOIN peer_chats v ON v.chat_id=coalesce(json_extract(e.data,'$.chatId'),'') AND v.hub=? AND v.space=?
				WHERE json_extract(e.data,'$.type')='script-notification'
				  AND json_extract(e.data,'$.scriptNotification.id')=?
				ORDER BY e.sequence DESC LIMIT 1`, id, id, object).Scan(&chatID, &sessionID, &nRunID, &nTitle, &nBody, &nSev)
			if err == nil && chatID != "" {
				if nAlert != 0 || (nSev == "error" && nFail != 0) {
					if nSev == "error" {
						notice.Kind = "failure"
					} else {
						notice.Kind = "result"
					}
					notice.SubKind = "script_notice"
					notice.NoticeID = object
					notice.RunID = nRunID
					noticeTitle = strings.TrimSpace(nTitle)
					noticeBody = strings.TrimSpace(nBody)
					valid = true
				}
			}
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return retry(err)
		}
		if valid {
			notice.ChatID = chatID
			var chatAgentID, sessTitle, sessActivityTitle, sessKind, agentName string
			_ = h.App.Store.DB.QueryRowContext(ctx, `SELECT agent_id FROM chats WHERE id=?`, chatID).Scan(&chatAgentID)
			if chatAgentID != "" {
				agentID = chatAgentID
			}
			if sessionID != "" {
				_ = h.App.Store.DB.QueryRowContext(ctx, `SELECT kind,
					coalesce(json_extract(data,'$.title'),''),
					coalesce(json_extract(activity,'$.title'),'')
					FROM sessions WHERE id=?`, sessionID).Scan(&sessKind, &sessTitle, &sessActivityTitle)
				if sessKind == "topic" {
					notice.SessionID = sessionID
					sessTitle = strings.TrimSpace(sessTitle)
					if sessTitle == "" {
						sessTitle = strings.TrimSpace(sessActivityTitle)
					}
				} else {
					sessTitle = h.resolveMainRunPushSubtitle(ctx, sessionID, notice.RunID, devLoc)
				}
			} else if notice.RunID != "" {
				sessTitle = h.resolveMainRunPushSubtitle(ctx, "", notice.RunID, devLoc)
			}
			if kind == "notice" {
				summary := noticeTitle
				if noticeBody != "" {
					if summary != "" && !(sessTitle != "" && strings.EqualFold(summary, sessTitle)) {
						summary += " · " + noticeBody
					} else {
						summary = noticeBody
					}
				}
				notice.Summary = clipPushRunes(summary, 240)
			}
			if agentID != "" {
				_ = h.App.Store.DB.QueryRowContext(ctx, `SELECT coalesce(json_extract(data,'$.name'),'') FROM agents WHERE id=?`, agentID).Scan(&agentName)
			}
			notice.AgentID = agentID
			notice.AgentName = clipPushRunes(agentName, 32)
			notice.SessionTitle = clipPushRunes(sessTitle, 48)
		}
	}

	useCloudPush := (prov == nil || !prov.Available(platform)) && hasCloud
	if valid && (useCloudPush || (prov != nil && prov.Available(platform))) {
		// Resolve keys only for eligible notices so expired rows drain even
		// when the vault is unavailable.
		sealKey, err = h.resolvePushSealKey(id, id, controller, sealKey)
		if err != nil {
			return retry(err)
		}
		env, err := p.SealPush(notice, sealKey)
		if err != nil {
			if attempts < 4 {
				return retry(err)
			}
			writeErr := h.App.Store.Write(ctx, func(tx *sql.Tx) error {
				_, e := tx.Exec(`DELETE FROM remote_push_outbox WHERE id=? AND status=?`, rowID, status)
				return e
			})
			return writeErr == nil, errors.Join(err, writeErr)
		}
		timeout, cancel := context.WithTimeout(ctx, 12*time.Second)
		var resolvedEnv string
		if useCloudPush {
			err = h.relayCloud.deliverCloudBlindPush(timeout, controller, devLoc, env)
		} else {
			resolvedEnv, err = prov.SendNoticeWithLocale(timeout, platform, tok, apnsEnv, devLoc, env)
		}
		cancel()
		if errors.Is(err, pushclient.ErrInvalidPushToken) {
			_ = h.App.Store.Write(ctx, func(tx *sql.Tx) error {
				_, e := tx.Exec(`DELETE FROM remote_push_devices WHERE hub=? AND space=? AND controller=? AND token=?`, id, id, controller, tok)
				return e
			})
			if secrets := h.App.Store.Secrets; secrets != nil {
				_ = secrets.Delete(store.HostSecretNamespace, store.PushSealSecretKey(id, id, controller))
			}
			return true, nil
		}
		if err != nil {
			return retry(err)
		}
		if platform == "ios" && resolvedEnv != "" && resolvedEnv != apnsEnv {
			_ = h.App.Store.Write(ctx, func(tx *sql.Tx) error {
				_, _ = tx.Exec(`UPDATE remote_push_devices SET apns_env=? WHERE hub=? AND space=? AND controller=? AND token=?`, resolvedEnv, id, id, controller, tok)
				_, _ = tx.Exec(`UPDATE remote_live_activity_devices SET apns_env=? WHERE hub=? AND space=? AND controller=? AND apns_env=''`, resolvedEnv, id, id, controller)
				return nil
			})
		}
	}
	err = h.App.Store.Write(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec(`DELETE FROM remote_push_outbox WHERE id=? AND status=?`, rowID, status)
		return e
	})
	return true, err
}

func aggregateLiveRunItems(items []p.LiveRunItem, minTerminalAt int64) pushclient.ActivityState {
	var st pushclient.ActivityState
	var earliest int64
	for _, it := range items {
		switch it.Phase {
		case "running":
			st.RunningCount++
			if it.StartedAt > 0 && (earliest == 0 || it.StartedAt < earliest) {
				earliest = it.StartedAt
			}
		case "waitingUser":
			st.WaitingCount++
			if it.StartedAt > 0 && (earliest == 0 || it.StartedAt < earliest) {
				earliest = it.StartedAt
			}
		case "completed":
			if it.FinishedAt >= minTerminalAt {
				st.CompletedCount++
			}
		case "failed":
			if it.FinishedAt >= minTerminalAt {
				st.FailedCount++
			}
		}
	}
	st.StartedAt = earliest
	switch {
	case st.WaitingCount > 0:
		st.Phase = "waitingUser"
	case st.RunningCount > 0:
		st.Phase = "running"
	case st.FailedCount > 0:
		st.Phase = "failed"
	case st.CompletedCount > 0:
		st.Phase = "completed"
	}
	return st
}

func (h *Host) reconcileDirectLiveActivities(ctx context.Context) error {
	id := h.directScopeID()
	items, err := liveRunsSnapshot(ctx, h.App.Store.ReadDB(), id, id)
	if err != nil {
		return err
	}
	now := time.Now().Unix()
	globalState := aggregateLiveRunItems(items, now-120)
	desktopActive := h.App.DesktopActive()

	return h.App.Store.Write(ctx, func(tx *sql.Tx) error {
		if globalState.RunningCount == 0 && globalState.WaitingCount == 0 {
			if _, err := tx.Exec(`UPDATE remote_live_activity_devices SET last_start_sent=0,start_retry_after=0 WHERE hub=? AND space=?`, id, id); err != nil {
				return err
			}
		}

		rows, err := tx.Query(`SELECT l.controller,l.lifecycle,l.phase,l.running_count,l.waiting_count,l.completed_count,l.failed_count,l.created_at,
			coalesce(d.mode,'always'),
			CASE WHEN p.controller IS NOT NULL THEN 1 ELSE 0 END,
			coalesce(p.silence_when_desktop_active,1),
			coalesce(p.notify_requests,1),
			coalesce(p.notify_results,1),
			coalesce(p.notify_failures,1)
			FROM remote_live_activities l
			LEFT JOIN remote_live_activity_devices d ON (d.hub,d.space,d.controller)=(l.hub,l.space,l.controller)
			LEFT JOIN remote_push_devices p ON (p.hub,p.space,p.controller)=(l.hub,l.space,l.controller)
			WHERE l.hub=? AND l.space=? AND l.expires>?`, id, id, now)
		if err != nil {
			return err
		}
		type target struct {
			controller, lifecycle, oldPhase, mode    string
			oldRun, oldWait, oldCompleted, oldFailed int
			createdAt                                int64
			hasPush, pushSilence                     bool
			nReq, nRes, nFail                        bool
		}
		var targets []target
		for rows.Next() {
			var t target
			var hp, ps, nr, nres, nf int
			if err = rows.Scan(&t.controller, &t.lifecycle, &t.oldPhase, &t.oldRun, &t.oldWait, &t.oldCompleted, &t.oldFailed, &t.createdAt,
				&t.mode, &hp, &ps, &nr, &nres, &nf); err != nil {
				rows.Close()
				return err
			}
			t.hasPush = hp != 0
			t.pushSilence = ps != 0
			t.nReq, t.nRes, t.nFail = nr != 0, nres != 0, nf != 0
			targets = append(targets, t)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}

		for _, t := range targets {
			regularWillAlert := func(kind string) bool {
				if !t.hasPush || (t.pushSilence && desktopActive) {
					return false
				}
				switch kind {
				case "request":
					return t.nReq
				case "result":
					return t.nRes
				case "failure":
					return t.nFail
				default:
					return false
				}
			}
			if t.mode == "off" {
				if t.lifecycle != "ending" {
					if _, err = tx.Exec(`UPDATE remote_live_activities SET lifecycle='ending',phase='completed',running_count=0,waiting_count=0,completed_count=?,dismiss_at=0,alert_pending=0,revision=revision+1,due=?,attempts=0
						WHERE hub=? AND space=? AND controller=?`, max(1, t.oldCompleted), now, id, id, t.controller); err != nil {
						return err
					}
				}
				continue
			}

			minTerminal := now - 120
			if t.createdAt > 0 && t.createdAt-15 > minTerminal {
				minTerminal = t.createdAt - 15
			}
			next := aggregateLiveRunItems(items, minTerminal)

			if next.Phase == "" {
				if t.lifecycle == "active" {
					if _, err = tx.Exec(`UPDATE remote_live_activities SET lifecycle='ending',phase='completed',running_count=0,waiting_count=0,completed_count=?,failed_count=0,dismiss_at=0,alert_pending=0,revision=revision+1,due=?,attempts=0
						WHERE hub=? AND space=? AND controller=?`, max(1, t.oldCompleted), now, id, id, t.controller); err != nil {
						return err
					}
				}
				continue
			}

			if next.Phase == "running" || next.Phase == "waitingUser" {
				if t.mode == "attention" && next.Phase == "running" {
					if t.oldPhase == "waitingUser" && t.lifecycle != "ending" {
						if _, err = tx.Exec(`UPDATE remote_live_activities SET lifecycle='ending',phase='completed',running_count=0,waiting_count=0,completed_count=?,failed_count=0,dismiss_at=0,alert_pending=0,revision=revision+1,due=?,attempts=0
							WHERE hub=? AND space=? AND controller=?`, max(1, next.CompletedCount), now, id, id, t.controller); err != nil {
							return err
						}
					}
					continue
				}
				if t.lifecycle == "active" && t.oldPhase == next.Phase && t.oldRun == next.RunningCount && t.oldWait == next.WaitingCount &&
					t.oldCompleted == next.CompletedCount && t.oldFailed == next.FailedCount {
					continue
				}
				needAlert := next.Phase == "waitingUser" && (t.oldPhase != "waitingUser" || next.WaitingCount > t.oldWait) && !regularWillAlert("request")
				if _, err = tx.Exec(`UPDATE remote_live_activities SET lifecycle='active',phase=?,running_count=?,waiting_count=?,completed_count=?,failed_count=?,started_at=?,dismiss_at=0,alert_pending=?,revision=revision+1,due=?,attempts=0
					WHERE hub=? AND space=? AND controller=?`,
					next.Phase, next.RunningCount, next.WaitingCount, next.CompletedCount, next.FailedCount, next.StartedAt, boolToInt(needAlert), now, id, id, t.controller); err != nil {
					return err
				}
				continue
			}

			if t.lifecycle == "ending" {
				continue
			}
			kind := "result"
			if next.Phase == "failed" {
				kind = "failure"
			}
			needAlert := !regularWillAlert(kind)
			if t.lifecycle == "finishing" && t.oldPhase == next.Phase && t.oldCompleted == next.CompletedCount && t.oldFailed == next.FailedCount {
				continue
			}
			if _, err = tx.Exec(`UPDATE remote_live_activities SET lifecycle='finishing',phase=?,running_count=0,waiting_count=0,completed_count=?,failed_count=?,started_at=0,dismiss_at=?,alert_pending=?,revision=revision+1,due=?,attempts=0
				WHERE hub=? AND space=? AND controller=?`,
				next.Phase, next.CompletedCount, next.FailedCount, now+pushclient.FinishingHoldSeconds, boolToInt(needAlert), now, id, id, t.controller); err != nil {
				return err
			}
		}
		return nil
	})
}

func (h *Host) deliverDirectLiveActivity(ctx context.Context) (bool, error) {
	prov := h.pushProviders()
	if !prov.Available("ios") {
		return false, nil
	}
	id := h.directScopeID()
	now := time.Now().Unix()
	_ = h.App.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM remote_live_activities WHERE hub=? AND space=? AND expires<=?`, id, id, now); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE remote_live_activities
			SET lifecycle='ending',dismiss_at=0,alert_pending=0,due=?,attempts=0,revision=revision+1
			WHERE hub=? AND space=? AND lifecycle='finishing' AND due=0 AND dismiss_at>0 AND dismiss_at<=?`, now, id, id, now)
		return err
	})
	if sent, err := h.deliverDirectLiveActivityUpdate(ctx, prov, now); sent || err != nil {
		return sent, err
	}
	return h.deliverDirectLiveActivityStart(ctx, prov, now)
}

func (h *Host) deliverDirectLiveActivityUpdate(ctx context.Context, prov *pushclient.Providers, now int64) (bool, error) {
	id := h.directScopeID()
	var controller, tok, apnsEnv, devLoc, lifecycle string
	var revision, attempts int
	var lastAPNsTS int64
	var silence, alertPending bool
	var state pushclient.ActivityState
	err := h.App.Store.DB.QueryRowContext(ctx, `SELECT l.controller,l.token,
		coalesce(nullif(l.apns_env,''), coalesce(nullif(d.apns_env,''), coalesce(p.apns_env,''))),
		coalesce(nullif(d.locale,''), coalesce(p.locale,'')),
		l.lifecycle,l.revision,l.attempts,l.last_apns_ts,l.alert_pending,
		l.phase,l.running_count,l.waiting_count,l.completed_count,l.failed_count,l.started_at,coalesce(d.silence,0)
		FROM remote_live_activities l
		LEFT JOIN remote_live_activity_devices d ON (d.hub,d.space,d.controller)=(l.hub,l.space,l.controller)
		LEFT JOIN remote_push_devices p ON (p.hub,p.space,p.controller)=(l.hub,l.space,l.controller)
		WHERE l.hub=? AND l.space=? AND l.due>0 AND l.due<=? AND l.phase!='' ORDER BY l.due LIMIT 1`, id, id, now).Scan(
		&controller, &tok, &apnsEnv, &devLoc, &lifecycle, &revision, &attempts, &lastAPNsTS, &alertPending,
		&state.Phase, &state.RunningCount, &state.WaitingCount, &state.CompletedCount, &state.FailedCount, &state.StartedAt, &silence)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	due, sentAt, nextAPNsTS := int64(0), int64(0), lastAPNsTS
	resolvedEnv := apnsEnv
	remove := false
	if silence && h.App.DesktopActive() && lifecycle != "ending" {
		due = now + 15
	} else {
		apnsTS := max(now, lastAPNsTS+1)
		delivery := pushclient.ActivityDelivery{
			State:       state,
			Timestamp:   apnsTS,
			Space:       h.directActivitySpace(),
			Environment: apnsEnv,
			Locale:      devLoc,
		}
		switch lifecycle {
		case "ending":
			delivery.Event = pushclient.EventEnd
			delivery.DismissalDate = now
		case "finishing":
			delivery.Event = pushclient.EventUpdate
			delivery.StaleDate = now + int64(pushclient.FinishingStaleDuration.Seconds())
			delivery.Alert = alertPending
		default:
			delivery.Event = pushclient.EventUpdate
			delivery.StaleDate = now + int64(pushclient.ActiveStaleDuration.Seconds())
			delivery.Alert = alertPending
		}
		timeout, cancel := context.WithTimeout(ctx, 12*time.Second)
		gotEnv, sendErr := prov.SendActivity(timeout, tok, delivery)
		cancel()
		err = sendErr
		if errors.Is(err, pushclient.ErrInvalidPushToken) {
			remove = true
		} else if err != nil {
			due = now + int64(min(300, 5<<min(attempts, 6)))
		} else {
			sentAt = now
			nextAPNsTS = apnsTS
			if gotEnv != "" {
				resolvedEnv = gotEnv
			}
			remove = lifecycle == "ending"
		}
	}
	err = h.App.Store.Write(ctx, func(tx *sql.Tx) error {
		if sentAt > 0 && resolvedEnv != "" && resolvedEnv != apnsEnv {
			_, _ = tx.Exec(`UPDATE remote_live_activity_devices SET apns_env=? WHERE hub=? AND space=? AND controller=?`, resolvedEnv, id, id, controller)
		}
		if remove {
			_, e := tx.Exec(`DELETE FROM remote_live_activities WHERE hub=? AND space=? AND controller=? AND token=? AND revision=?`, id, id, controller, tok, revision)
			return e
		}
		keepAlert := 0
		if sentAt == 0 && alertPending {
			keepAlert = 1
		}
		_, e := tx.Exec(`UPDATE remote_live_activities
			SET due=?,last_sent=max(last_sent,?),last_apns_ts=max(last_apns_ts,?),alert_pending=?,
			apns_env=CASE WHEN ?<>'' THEN ? ELSE apns_env END,
			attempts=CASE WHEN ?>0 THEN 0 ELSE attempts+1 END
			WHERE hub=? AND space=? AND controller=? AND token=? AND revision=?`,
			due, sentAt, nextAPNsTS, keepAlert, resolvedEnv, resolvedEnv, sentAt, id, id, controller, tok, revision)
		return e
	})
	return true, err
}

func (h *Host) deliverDirectLiveActivityStart(ctx context.Context, prov *pushclient.Providers, now int64) (bool, error) {
	id := h.directScopeID()
	items, err := liveRunsSnapshot(ctx, h.App.Store.ReadDB(), id, id)
	if err != nil {
		return false, err
	}
	state := aggregateLiveRunItems(items, now-120)
	if state.Ended() || state.Phase == "" {
		return false, nil
	}
	desktopActive := 0
	if h.App.DesktopActive() {
		desktopActive = 1
	}
	var controller, startTok, apnsEnv, devLoc string
	err = h.App.Store.DB.QueryRowContext(ctx, `SELECT d.controller,d.start_token,
		coalesce(nullif(d.apns_env,''), coalesce(p.apns_env,'')),
		coalesce(nullif(d.locale,''), coalesce(p.locale,''))
		FROM remote_live_activity_devices d
		LEFT JOIN remote_push_devices p ON (p.hub,p.space,p.controller)=(d.hub,d.space,d.controller)
		WHERE d.hub=?1 AND d.space=?1 AND d.platform='ios' AND d.start_token!=''
		AND (d.mode='always' OR (d.mode='attention' AND ?4>0))
		AND (?3=0 OR d.silence=0)
		AND d.last_start_sent=0 AND d.start_retry_after<=?2
		AND NOT EXISTS(SELECT 1 FROM remote_live_activities l WHERE l.hub=d.hub AND l.space=d.space AND l.controller=d.controller AND l.expires>?2)
		ORDER BY d.start_retry_after ASC LIMIT 1`, id, now, desktopActive, state.WaitingCount).Scan(&controller, &startTok, &apnsEnv, &devLoc)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	timeout, cancel := context.WithTimeout(ctx, 12*time.Second)
	resolvedEnv, err := prov.SendActivity(timeout, startTok, pushclient.ActivityDelivery{
		Event:       pushclient.EventStart,
		State:       state,
		Timestamp:   now,
		StaleDate:   now + int64(pushclient.ActiveStaleDuration.Seconds()),
		Space:       h.directActivitySpace(),
		Environment: apnsEnv,
		Locale:      devLoc,
		Alert:       true,
	})
	cancel()
	if errors.Is(err, pushclient.ErrInvalidPushToken) {
		err = h.App.Store.Write(ctx, func(tx *sql.Tx) error {
			_, e := tx.Exec(`UPDATE remote_live_activity_devices SET start_token='',last_start_sent=0,start_retry_after=0
				WHERE hub=? AND space=? AND controller=? AND start_token=?`, id, id, controller, startTok)
			return e
		})
		return true, err
	}
	if err != nil {
		_ = h.App.Store.Write(ctx, func(tx *sql.Tx) error {
			_, e := tx.Exec(`UPDATE remote_live_activity_devices SET start_retry_after=? WHERE hub=? AND space=? AND controller=?`, now+15, id, id, controller)
			return e
		})
		return false, err
	}
	err = h.App.Store.Write(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec(`UPDATE remote_live_activity_devices
			SET last_start_sent=?,start_retry_after=0,apns_env=CASE WHEN ?<>'' THEN ? ELSE apns_env END
			WHERE hub=? AND space=? AND controller=?`, now, resolvedEnv, resolvedEnv, id, id, controller)
		return e
	})
	return true, err
}
