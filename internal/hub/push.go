package hub

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"lever/internal/pushclient"
	p "lever/internal/remoteproto"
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

func clipRunes(s string, maxLen int) string {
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

func boolPtr(v bool) *bool { return &v }

func defaultPushSettings(available bool, firebase *p.FirebaseClient) p.PushSettings {
	return p.PushSettings{
		Available:                available,
		Enabled:                  false,
		SilenceWhenDesktopActive: true,
		NotifyRequests:           true,
		NotifyAlerts:             boolPtr(true),
		NotifyResults:            true,
		NotifyFailures:           true,
		LiveActivityMode:         "always",
		LiveActivitySilence:      false,
		Firebase:                 firebase,
	}
}

func (h *Hub) readPushSettings(ctx context.Context, space, device string, state *p.PushSettings) (bool, error) {
	var silence, req, alert, res, fail, laSilence bool
	var laMode string
	foundPush := false
	err := h.db.QueryRowContext(ctx, `SELECT silence_when_desktop_active,notify_requests,notify_alerts,notify_results,notify_failures,live_activity_mode,live_activity_silence
		FROM push_devices WHERE space_id=? AND device_id=?`, space, device).Scan(&silence, &req, &alert, &res, &fail, &laMode, &laSilence)
	if err == nil {
		foundPush = true
		if !validLiveActivityMode(laMode) {
			laMode = "always"
		}
		state.Enabled = true
		state.SilenceWhenDesktopActive = silence
		state.NotifyRequests = req
		state.NotifyAlerts = boolPtr(alert)
		state.NotifyResults = res
		state.NotifyFailures = fail
		state.LiveActivityMode = laMode
		state.LiveActivitySilence = laSilence
	} else if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	var devMode string
	var devSilence bool
	err = h.db.QueryRowContext(ctx, `SELECT mode,silence FROM live_activity_devices WHERE space_id=? AND device_id=?`, space, device).Scan(&devMode, &devSilence)
	if err == nil {
		if validLiveActivityMode(devMode) {
			state.LiveActivityMode = devMode
		}
		state.LiveActivitySilence = devSilence
	} else if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	return foundPush, nil
}

func reqLocale(r *http.Request) string {
	if r == nil {
		return ""
	}
	return pushclient.NormalizeLocale(r.Header.Get("Accept-Language"))
}

func trLocale(locale, zh, en string) string {
	if pushclient.IsChineseLocale(locale) {
		return zh
	}
	return en
}

func (h *Hub) pushDevice(w http.ResponseWriter, r *http.Request, a principal) error {
	if a.device == "" || a.role != p.Controller {
		return denied
	}
	loc := reqLocale(r)
	var platform string
	if err := h.db.QueryRowContext(r.Context(), "SELECT platform FROM devices WHERE space_id=? AND id=? AND token=? AND revoked=0", a.space, a.device, a.token).Scan(&platform); err != nil {
		return err
	}
	var firebase *p.FirebaseClient
	if h.push.Available(platform) && platform == "android" {
		firebase = h.push.Firebase
	}
	state := defaultPushSettings(h.push.Available(platform), firebase)
	switch r.Method {
	case http.MethodPut:
		if !state.Available {
			return problem{503, trLocale(loc, "Hub 尚未配置此平台的系统推送", "Push notifications for this platform are not configured on Hub")}
		}
		var in p.PushRegistration
		if err := read(r, &in); err != nil {
			return err
		}
		if len(in.Key) != 32 || len(in.Token) < 16 || len(in.Token) > 4096 || strings.ContainsAny(in.Token, " \t\n\r") {
			return invalid("invalid device push token")
		}
		if in.LiveActivityMode != nil && !validLiveActivityMode(*in.LiveActivityMode) {
			return invalid("invalid liveActivityMode")
		}
		apnsEnv, ok := pushclient.NormalizeAPNsEnvironment(in.Environment)
		if !ok {
			return invalid("invalid APNs environment")
		}
		if platform == "ios" {
			if _, err := hex.DecodeString(in.Token); err != nil {
				return invalid("invalid APNs token")
			}
			in.Environment = apnsEnv
		} else {
			in.Environment = ""
		}
		in.Locale = pushclient.NormalizeLocale(in.Locale)
		if in.Locale == "" {
			in.Locale = loc
		}
		if err := h.registerPush(r.Context(), a, platform, in); err != nil {
			return err
		}
		if _, err := h.readPushSettings(r.Context(), a.space, a.device, &state); err != nil {
			return err
		}
	case http.MethodPatch:
		var in p.PushPreferences
		if err := read(r, &in); err != nil {
			return err
		}
		if in.LiveActivityMode != nil && !validLiveActivityMode(*in.LiveActivityMode) {
			return invalid("invalid liveActivityMode")
		}
		sets := make([]string, 0, 8)
		args := make([]any, 0, 10)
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
		if in.LiveActivityMode != nil {
			sets = append(sets, "live_activity_mode=?")
			args = append(args, *in.LiveActivityMode)
		}
		if in.LiveActivitySilence != nil {
			sets = append(sets, "live_activity_silence=?")
			args = append(args, boolToInt(*in.LiveActivitySilence))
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
			args = append(args, a.space, a.device)
			if _, err := h.db.ExecContext(r.Context(), "UPDATE push_devices SET "+strings.Join(sets, ",")+" WHERE space_id=? AND device_id=?", args...); err != nil {
				return err
			}
		}
		if platform == "ios" && (in.LiveActivityMode != nil || in.LiveActivitySilence != nil || normLocale != "") {
			if err := write(h.db, func(tx *sql.Tx) error {
				mode := "always"
				sil := 0
				curLoc := ""
				_ = tx.QueryRowContext(r.Context(), `SELECT mode,silence,locale FROM live_activity_devices WHERE space_id=? AND device_id=?`, a.space, a.device).Scan(&mode, &sil, &curLoc)
				if in.LiveActivityMode != nil {
					mode = *in.LiveActivityMode
				}
				if in.LiveActivitySilence != nil {
					sil = boolToInt(*in.LiveActivitySilence)
				}
				if normLocale != "" {
					curLoc = normLocale
				}
				if _, err := tx.ExecContext(r.Context(), `INSERT INTO live_activity_devices(space_id,device_id,platform,mode,silence,locale)
					VALUES(?,?,'ios',?,?,?)
					ON CONFLICT(space_id,device_id) DO UPDATE SET mode=excluded.mode,silence=excluded.silence,
					locale=CASE WHEN excluded.locale<>'' THEN excluded.locale ELSE live_activity_devices.locale END`,
					a.space, a.device, mode, sil, curLoc); err != nil {
					return err
				}
				if mode == "off" {
					_, err := tx.ExecContext(r.Context(), "DELETE FROM live_activities WHERE space=? AND recipient=?", a.space, a.device)
					return err
				}
				return syncUserLiveActivities(tx, a.space, a.user)
			}); err != nil {
				return err
			}
		}
		found, err := h.readPushSettings(r.Context(), a.space, a.device, &state)
		if err != nil {
			return err
		}
		if !found {
			if in.SilenceWhenDesktopActive != nil {
				state.SilenceWhenDesktopActive = *in.SilenceWhenDesktopActive
			}
			if in.NotifyRequests != nil {
				state.NotifyRequests = *in.NotifyRequests
			}
			if in.NotifyAlerts != nil {
				state.NotifyAlerts = boolPtr(*in.NotifyAlerts)
			}
			if in.NotifyResults != nil {
				state.NotifyResults = *in.NotifyResults
			}
			if in.NotifyFailures != nil {
				state.NotifyFailures = *in.NotifyFailures
			}
			if in.LiveActivityMode != nil {
				state.LiveActivityMode = *in.LiveActivityMode
			}
			if in.LiveActivitySilence != nil {
				state.LiveActivitySilence = *in.LiveActivitySilence
			}
		}
	case http.MethodDelete:
		if _, err := h.db.ExecContext(r.Context(), "DELETE FROM push_devices WHERE space_id=? AND device_id=?", a.space, a.device); err != nil {
			return err
		}
		if _, err := h.readPushSettings(r.Context(), a.space, a.device, &state); err != nil {
			return err
		}
	default:
		if _, err := h.readPushSettings(r.Context(), a.space, a.device, &state); err != nil {
			return err
		}
	}
	return send(w, state)
}

func (h *Hub) testPush(w http.ResponseWriter, r *http.Request, a principal) error {
	if a.device == "" || a.role != p.Controller {
		return denied
	}
	reqLoc := reqLocale(r)
	var platform, token, apnsEnv, devLocale string
	var sealKey []byte
	err := h.db.QueryRowContext(r.Context(), `SELECT p.platform,p.token,p.seal_key,p.apns_env,p.locale
		FROM push_devices p JOIN devices d ON (d.space_id,d.id)=(p.space_id,p.device_id)
		WHERE p.space_id=? AND p.device_id=? AND d.token=? AND d.revoked=0`,
		a.space, a.device, a.token).Scan(&platform, &token, &sealKey, &apnsEnv, &devLocale)
	if errors.Is(err, sql.ErrNoRows) {
		return problem{400, trLocale(reqLoc, "请先开启锁屏与后台通知", "Enable push notifications first")}
	}
	if err != nil {
		return err
	}
	loc := devLocale
	if loc == "" {
		loc = reqLoc
	}
	if !h.push.Available(platform) {
		return problem{503, trLocale(loc, "Hub 尚未配置此平台的系统推送", "Push notifications for this platform are not configured on Hub")}
	}
	testSummary := trLocale(loc, "APNs 推送链路工作正常", "APNs push delivery is working")
	if platform == "android" {
		testSummary = trLocale(loc, "FCM 推送链路工作正常", "FCM push delivery is working")
	}
	notice := p.PushNotice{
		HubID:    h.identity.ID,
		SpaceID:  a.space,
		DeviceID: a.device,
		RunID:    p.NewID(),
		Kind:     "test",
		Summary:  testSummary,
	}
	envelope, err := p.SealPush(notice, sealKey)
	if err != nil {
		return err
	}
	timeout, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	resolvedEnv, err := h.push.SendNoticeWithLocale(timeout, platform, token, apnsEnv, loc, envelope)
	if err != nil {
		if errors.Is(err, pushclient.ErrInvalidPushToken) {
			_, _ = h.db.ExecContext(r.Context(), "DELETE FROM push_devices WHERE space_id=? AND device_id=? AND token=?", a.space, a.device, token)
			return problem{410, trLocale(loc, "推送令牌已失效，请重新开启锁屏通知", "Push token expired. Please re-enable push notifications")}
		}
		return problem{502, err.Error()}
	}
	if platform == "ios" && resolvedEnv != "" && resolvedEnv != apnsEnv {
		_, _ = h.db.ExecContext(r.Context(), "UPDATE push_devices SET apns_env=? WHERE space_id=? AND device_id=? AND token=?", resolvedEnv, a.space, a.device, token)
		_, _ = h.db.ExecContext(r.Context(), "UPDATE live_activity_devices SET apns_env=? WHERE space_id=? AND device_id=? AND apns_env=''", resolvedEnv, a.space, a.device)
	}
	return send(w, true)
}

func (h *Hub) registerPush(ctx context.Context, a principal, platform string, in p.PushRegistration) error {
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// A reinstall may preserve the OS token while pairing creates a new device.
	var space, device, owner string
	err = tx.QueryRowContext(ctx, `SELECT p.space_id,p.device_id,d.user_id FROM push_devices p JOIN devices d ON (p.space_id,p.device_id)=(d.space_id,d.id) WHERE p.platform=? AND p.token=?`, platform, in.Token).Scan(&space, &device, &owner)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return err
	case space != a.space || owner != a.user:
		return conflict(trLocale(in.Locale, "此推送设备已绑定其他账号或空间", "This push device is already bound to another account or space"))
	case device != a.device:
		if _, err = tx.ExecContext(ctx, "DELETE FROM push_devices WHERE space_id=? AND device_id=?", space, device); err != nil {
			return err
		}
	}
	silenceVal, reqVal, alertVal, resVal, failVal, laSilenceVal := 1, 1, 1, 1, 1, 0
	laMode := "always"
	var exSilence, exReq, exAlert, exRes, exFail, exLaSilence int
	var exLaMode string
	if tx.QueryRowContext(ctx, `SELECT silence_when_desktop_active,notify_requests,notify_alerts,notify_results,notify_failures,live_activity_mode,live_activity_silence
		FROM push_devices WHERE space_id=? AND device_id=?`, a.space, a.device).Scan(&exSilence, &exReq, &exAlert, &exRes, &exFail, &exLaMode, &exLaSilence) == nil {
		silenceVal, reqVal, alertVal, resVal, failVal, laSilenceVal = exSilence, exReq, exAlert, exRes, exFail, exLaSilence
		if validLiveActivityMode(exLaMode) {
			laMode = exLaMode
		}
	}
	if in.SilenceWhenDesktopActive != nil {
		silenceVal = boolToInt(*in.SilenceWhenDesktopActive)
	}
	if in.NotifyRequests != nil {
		reqVal = boolToInt(*in.NotifyRequests)
	}
	if in.NotifyAlerts != nil {
		alertVal = boolToInt(*in.NotifyAlerts)
	}
	if in.NotifyResults != nil {
		resVal = boolToInt(*in.NotifyResults)
	}
	if in.NotifyFailures != nil {
		failVal = boolToInt(*in.NotifyFailures)
	}
	if in.LiveActivityMode != nil {
		laMode = *in.LiveActivityMode
	}
	if in.LiveActivitySilence != nil {
		laSilenceVal = boolToInt(*in.LiveActivitySilence)
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO push_devices(space_id,device_id,platform,token,seal_key,apns_env,locale,silence_when_desktop_active,notify_requests,notify_alerts,notify_results,notify_failures,live_activity_mode,live_activity_silence)
		SELECT space_id,id,platform,?,?,?,?,?,?,?,?,?,?,? FROM devices WHERE space_id=? AND id=? AND token=? AND revoked=0
		ON CONFLICT(space_id,device_id) DO UPDATE SET token=excluded.token,seal_key=excluded.seal_key,
		apns_env=CASE WHEN excluded.apns_env<>'' THEN excluded.apns_env WHEN push_devices.token=excluded.token THEN push_devices.apns_env ELSE '' END,
		locale=CASE WHEN excluded.locale<>'' THEN excluded.locale ELSE push_devices.locale END,
		silence_when_desktop_active=excluded.silence_when_desktop_active,notify_requests=excluded.notify_requests,
		notify_alerts=excluded.notify_alerts,notify_results=excluded.notify_results,notify_failures=excluded.notify_failures,
		live_activity_mode=excluded.live_activity_mode,live_activity_silence=excluded.live_activity_silence`,
		in.Token, in.Key, in.Environment, in.Locale, silenceVal, reqVal, alertVal, resVal, failVal, laMode, laSilenceVal, a.space, a.device, a.token)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return denied
	}
	if platform == "ios" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO live_activity_devices(space_id,device_id,platform,mode,silence,apns_env,locale)
			VALUES(?,?,'ios',?,?,?,?)
			ON CONFLICT(space_id,device_id) DO UPDATE SET
			mode=CASE WHEN ?=1 THEN excluded.mode ELSE live_activity_devices.mode END,
			silence=CASE WHEN ?=1 THEN excluded.silence ELSE live_activity_devices.silence END,
			apns_env=CASE WHEN excluded.apns_env<>'' THEN excluded.apns_env ELSE live_activity_devices.apns_env END,
			locale=CASE WHEN excluded.locale<>'' THEN excluded.locale ELSE live_activity_devices.locale END`,
			a.space, a.device, laMode, laSilenceVal, in.Environment, in.Locale, boolToInt(in.LiveActivityMode != nil), boolToInt(in.LiveActivitySilence != nil)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (h *Hub) wakePush() {
	if h == nil || h.pushWake == nil {
		return
	}
	select {
	case h.pushWake <- struct{}{}:
	default:
	}
}

func validPushNoticeKind(kind string) bool {
	return kind == "request" || kind == "result" || kind == "failure"
}

func sanitizePushNoticeEvent(ev p.PushNoticeEvent) (p.PushNoticeEvent, bool) {
	ev.EventID = strings.TrimSpace(ev.EventID)
	ev.Kind = strings.TrimSpace(ev.Kind)
	ev.SubKind = strings.TrimSpace(ev.SubKind)
	ev.ChatID = strings.TrimSpace(ev.ChatID)
	if ev.EventID == "" || ev.ChatID == "" || !validPushNoticeKind(ev.Kind) {
		return p.PushNoticeEvent{}, false
	}
	ev.AgentName = clipRunes(ev.AgentName, 32)
	ev.SessionTitle = clipRunes(ev.SessionTitle, 48)
	ev.Title = clipRunes(ev.Title, 240)
	return ev, true
}

func buildPushNotice(ev p.PushNoticeEvent, hubID, spaceID, deviceID, hostName, locale string) p.PushNotice {
	notice := p.PushNotice{
		HubID:        hubID,
		SpaceID:      spaceID,
		DeviceID:     deviceID,
		DeviceName:   clipRunes(hostName, 24),
		ChatID:       ev.ChatID,
		SessionID:    ev.SessionID,
		RunID:        ev.RunID,
		RequestID:    ev.RequestID,
		Kind:         ev.Kind,
		SubKind:      ev.SubKind,
		AgentID:      ev.AgentID,
		AgentName:    clipRunes(ev.AgentName, 32),
		SessionTitle: clipRunes(ev.SessionTitle, 48),
	}
	if ev.SubKind == "script_notice" {
		notice.NoticeID = strings.TrimPrefix(ev.EventID, "notice:")
	}
	switch ev.Kind {
	case "request":
		if ev.SubKind == "question" {
			notice.RequestKind = "question"
			notice.Summary = trLocale(locale, "等待你回答，点击处理", "Waiting for your answer. Tap to respond")
		} else {
			notice.RequestKind = "approval"
			if title := strings.TrimSpace(ev.Title); title != "" {
				notice.Summary = clipRunes(title, 80)
			} else {
				notice.Summary = trLocale(locale, "等待你审批，点击处理", "Waiting for your approval. Tap to review")
			}
			notice.AllowOptionID = ev.AllowOptionID
			notice.DenyOptionID = ev.DenyOptionID
		}
	case "failure":
		switch ev.SubKind {
		case "script_notice":
			if title := strings.TrimSpace(ev.Title); title != "" {
				notice.Summary = clipRunes(title, 240)
			} else {
				notice.Summary = trLocale(locale, "收到会话告警，点击查看", "Session alert received. Tap to view")
			}
		case "guardrail_loop_paused":
			notice.Summary = trLocale(locale, "检测到重复工具调用，已自动暂停，点击查看", "Repeated tool call detected; auto-paused. Tap to view")
		case "guardrail_loop_stopped":
			notice.Summary = trLocale(locale, "检测到重复工具调用，已自动停止，点击查看", "Repeated tool call detected; auto-stopped. Tap to view")
		case "guardrail_stall":
			notice.Summary = trLocale(locale, "长时间无响应，已自动停止，点击查看", "Unresponsive for too long; auto-stopped. Tap to view")
		case "interrupted":
			notice.Summary = trLocale(locale, "执行已中断，点击查看", "Run interrupted. Tap to view")
		default:
			notice.Summary = trLocale(locale, "执行失败，点击查看", "Run failed. Tap to view")
		}
	case "result":
		if ev.SubKind == "script_notice" {
			if title := strings.TrimSpace(ev.Title); title != "" {
				notice.Summary = clipRunes(title, 240)
			} else {
				notice.Summary = trLocale(locale, "收到会话提醒，点击查看", "Session alert received. Tap to view")
			}
		} else {
			notice.Summary = trLocale(locale, "任务已完成，点击查看结果", "Task completed. Tap to view result")
		}
	}
	return notice
}

func (h *Hub) ingestPushNotices(ctx context.Context, a principal, events []p.PushNoticeEvent) error {
	if len(events) == 0 {
		return nil
	}
	enqueued := false
	err := write(h.db, func(tx *sql.Tx) error {
		for _, raw := range events {
			ev, ok := sanitizePushNoticeEvent(raw)
			if !ok {
				continue
			}
			if err := h.queuePushNotice(tx, a, ev); err != nil {
				return err
			}
			enqueued = true
		}
		return nil
	})
	if err == nil && enqueued {
		h.wakePush()
	}
	return err
}

func (h *Hub) queuePushNotice(tx *sql.Tx, a principal, ev p.PushNoticeEvent) error {
	ev, ok := sanitizePushNoticeEvent(ev)
	if !ok {
		return nil
	}
	filterExpr := "p.notify_results=1"
	webPushKind := ev.Kind
	if ev.SubKind == "script_notice" {
		if ev.Kind == "failure" {
			filterExpr = "(p.notify_alerts=1 OR p.notify_failures=1)"
			webPushKind = "alert_failure"
		} else {
			filterExpr = "p.notify_alerts=1"
			webPushKind = "alert"
		}
	} else {
		switch ev.Kind {
		case "request":
			filterExpr = "p.notify_requests=1"
		case "failure":
			filterExpr = "p.notify_failures=1"
		}
	}
	payloadRaw, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	now := time.Now()
	_, err = tx.Exec(`INSERT INTO push_outbox(space_id,recipient,host,event_id,kind,payload,due,expires)
		SELECT p.space_id,p.device_id,?,?,?,?,?,? FROM push_devices p JOIN devices d ON d.space_id=p.space_id AND d.id=p.device_id
		WHERE p.space_id=? AND d.user_id=? AND d.revoked=0 AND d.role='controller' AND `+filterExpr+`
		ON CONFLICT(space_id,recipient,host,event_id) DO NOTHING`,
		a.device, ev.EventID, ev.Kind, string(payloadRaw), now.Unix(), now.Add(24*time.Hour).Unix(), a.space, a.user)
	if err == nil {
		// Suppress browser Web Push while the host desktop is actively in use,
		// and deduplicate per (user, host, kind, event_id, subkind) so reconnect
		// retries never re-fire delivered notifications.
		var desktopActiveUntil int64
		_ = tx.QueryRow("SELECT desktop_active_until FROM devices WHERE space_id=? AND id=?", a.space, a.device).Scan(&desktopActiveUntil)
		if desktopActiveUntil <= now.Unix() {
			_, _ = tx.Exec("DELETE FROM webpush_sent WHERE sent_at < ?", now.Add(-7*24*time.Hour).Unix())
			res, sentErr := tx.Exec(`INSERT OR IGNORE INTO webpush_sent(user_id,host,kind,object,status,sent_at) VALUES(?,?,?,?,?,?)`,
				a.user, a.device, ev.Kind, ev.EventID, ev.SubKind, now.Unix())
			if sentErr == nil {
				if inserted, _ := res.RowsAffected(); inserted > 0 {
					tag := fmt.Sprintf("lever:%s:%s", ev.Kind, ev.EventID)
					h.DispatchWebPushUserLocalized(a.user, webPushKind, func(locale string) WebPushPayload {
						title := "Lever"
						body := trLocale(locale, "任务有新状态", "Task status updated")
						switch ev.Kind {
						case "request":
							title = trLocale(locale, "Lever 待处理", "Lever Action Required")
							if ev.SubKind == "question" {
								body = trLocale(locale, "有 Agent 提问等待你回答", "An Agent has a question waiting for your answer")
							} else {
								body = trLocale(locale, "有 Agent 审批请求等待你确认", "An Agent approval request is waiting for your review")
							}
						case "failure":
							title = trLocale(locale, "Lever 执行异常", "Lever Run Failed")
							switch ev.SubKind {
							case "guardrail_loop_paused":
								body = trLocale(locale, "检测到重复工具调用，已自动暂停", "Repeated tool call detected; auto-paused")
							case "guardrail_loop_stopped":
								body = trLocale(locale, "检测到重复工具调用，已自动停止", "Repeated tool call detected; auto-stopped")
							case "guardrail_stall":
								body = trLocale(locale, "长时间无响应，已自动停止", "Unresponsive for too long; auto-stopped")
							default:
								body = trLocale(locale, "有任务执行失败或中断，点击查看", "A run failed or was interrupted. Tap to view")
							}
						case "result":
							title = trLocale(locale, "Lever 任务完成", "Lever Run Completed")
							body = trLocale(locale, "有任务已完成，点击查看结果", "A run finished. Tap to view results")
						}
						if ev.SubKind == "script_notice" && ev.Title != "" {
							body = clipRunes(ev.Title, 80)
						} else if ev.Title != "" && ev.Kind == "request" && ev.SubKind != "question" {
							body = clipRunes(ev.Title, 80)
						} else if ev.SessionTitle != "" {
							body = clipRunes(ev.SessionTitle, 80)
						}
						return WebPushPayload{
							Kind:  ev.Kind,
							Title: title,
							Body:  body,
							Tag:   tag,
							URL:   "/",
						}
					})
				}
			}
		}
	}
	return err
}

type delivery struct {
	id                                           int64
	attempts                                     int
	platform, token, apnsEnv, locale, recipient string
	notice                                       p.PushNotice
}

func (h *Hub) deliverNext(ctx context.Context) (bool, error) {
	var d delivery
	var kind, payloadRaw, hostName string
	var expires int64
	var active bool
	var silenceWhenDesktopActive, notifyRequests, notifyAlerts, notifyResults, notifyFailures bool
	var desktopActiveUntil int64
	var sealKey []byte
	nowUnix := time.Now().Unix()
	err := h.db.QueryRowContext(ctx, `SELECT q.id,q.attempts,q.expires,q.kind,q.payload,p.platform,p.token,p.apns_env,p.locale,p.seal_key,
		p.silence_when_desktop_active,p.notify_requests,p.notify_alerts,p.notify_results,p.notify_failures,
		host.desktop_active_until,host.name,q.recipient,q.space_id,q.host,(host.revoked=0 AND dest.revoked=0)
		FROM push_outbox q JOIN push_devices p ON p.space_id=q.space_id AND p.device_id=q.recipient
		JOIN devices host ON host.space_id=q.space_id AND host.id=q.host JOIN devices dest ON dest.space_id=q.space_id AND dest.id=q.recipient
		WHERE q.due<=? ORDER BY q.due,q.id LIMIT 1`, nowUnix).Scan(
		&d.id, &d.attempts, &expires, &kind, &payloadRaw, &d.platform, &d.token, &d.apnsEnv, &d.locale, &sealKey,
		&silenceWhenDesktopActive, &notifyRequests, &notifyAlerts, &notifyResults, &notifyFailures,
		&desktopActiveUntil, &hostName, &d.recipient, &d.notice.SpaceID, &d.notice.DeviceID, &active)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var ev p.PushNoticeEvent
	validPayload := json.Unmarshal([]byte(payloadRaw), &ev) == nil && validPushNoticeKind(ev.Kind)
	var allowed bool
	if ev.SubKind == "script_notice" {
		allowed = notifyAlerts || (kind == "failure" && notifyFailures)
	} else {
		allowed = (kind == "request" && notifyRequests) ||
			(kind == "result" && notifyResults) ||
			(kind == "failure" && notifyFailures)
	}
	silenced := silenceWhenDesktopActive && desktopActiveUntil > nowUnix
	if active && validPayload && allowed && !silenced && expires > nowUnix {
		d.notice = buildPushNotice(ev, h.identity.ID, d.notice.SpaceID, d.notice.DeviceID, hostName, d.locale)
		envelope, err := p.SealPush(d.notice, sealKey)
		if err != nil {
			return false, err
		}
		timeout, cancel := context.WithTimeout(ctx, 12*time.Second)
		resolvedEnv, err := h.push.SendNoticeWithLocale(timeout, d.platform, d.token, d.apnsEnv, d.locale, envelope)
		cancel()
		if errors.Is(err, pushclient.ErrInvalidPushToken) {
			_, err = h.db.ExecContext(ctx, "DELETE FROM push_devices WHERE space_id=? AND device_id=? AND token=?", d.notice.SpaceID, d.recipient, d.token)
			// A simultaneous token rotation should retry this job using the new token.
			return true, err
		}
		if err != nil {
			if ctx.Err() != nil {
				return false, ctx.Err()
			}
			slog.Warn("Mobile push deferred", "platform", d.platform, "attempt", d.attempts+1, "error", err)
			delay := min(3600, 5<<min(d.attempts, 10))
			_, err = h.db.ExecContext(ctx, "UPDATE push_outbox SET attempts=attempts+1,due=? WHERE id=?", time.Now().Unix()+int64(delay), d.id)
			return true, err
		}
		if d.platform == "ios" && resolvedEnv != "" && resolvedEnv != d.apnsEnv {
			_, _ = h.db.ExecContext(ctx, "UPDATE push_devices SET apns_env=? WHERE space_id=? AND device_id=? AND token=?", resolvedEnv, d.notice.SpaceID, d.recipient, d.token)
			_, _ = h.db.ExecContext(ctx, "UPDATE live_activity_devices SET apns_env=? WHERE space_id=? AND device_id=? AND apns_env=''", resolvedEnv, d.notice.SpaceID, d.recipient)
		}
	}
	_, err = h.db.ExecContext(ctx, "DELETE FROM push_outbox WHERE id=?", d.id)
	return true, err
}

// RunPush owns delivery for the lifetime of the single Hub process.
func (h *Hub) RunPush(ctx context.Context) {
	if h.push == nil {
		return
	}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		more, err := h.deliverNext(ctx)
		live, liveErr := h.deliverLiveActivity(ctx)
		if liveErr != nil && ctx.Err() == nil {
			slog.Error("Live activity delivery", "error", liveErr)
		}
		more = more || live
		if err != nil && ctx.Err() == nil {
			slog.Error("Mobile push queue", "error", err)
		}
		if more && err == nil && liveErr == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-h.pushWake:
		case <-tick.C:
		}
	}
}
