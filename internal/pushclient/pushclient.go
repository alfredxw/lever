// Package pushclient delivers mobile push notifications and iOS Live Activity
// updates directly via APNs/FCM or through an authenticated Push Relay.
package pushclient

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sideshow/apns2"
	"github.com/sideshow/apns2/token"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/jwt"
	p "lever/internal/remoteproto"
)

const (
	EventStart  = "start"
	EventUpdate = "update"
	EventEnd    = "end"

	// ActiveStaleDuration is the long safety-net stale window for push-backed
	// Live Activities. Real disconnects are pushed proactively by Hub/Host.
	ActiveStaleDuration = 4 * time.Hour

	// FinishingStaleDuration keeps a completed/failed Live Activity fresh
	// throughout its post-completion display dwell before the silent end push.
	FinishingStaleDuration = 5 * time.Minute

	// FinishingHoldSeconds is how long a completed/failed Live Activity stays
	// visible on the Dynamic Island before a silent end dismisses it.
	FinishingHoldSeconds int64 = 90

	APNsEnvAuto        = "auto"
	APNsEnvProduction  = "production"
	APNsEnvDevelopment = "development"

	RelayAPNsEnvHeader = "X-Lever-APNs-Environment"
)

var ErrInvalidPushToken = errors.New("push token is no longer registered")

// NormalizeAPNsEnvironment validates an optional per-device APNs environment
// hint ("production" or "development"). An empty value is valid and means
// unspecified/auto.
func NormalizeAPNsEnvironment(env string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(env)) {
	case "":
		return "", true
	case APNsEnvProduction:
		return APNsEnvProduction, true
	case APNsEnvDevelopment:
		return APNsEnvDevelopment, true
	default:
		return "", false
	}
}

// ActivityState holds the only application fields allowed across APNs or a
// delivery relay. Lock screens derive display strings locally; no prompts,
// chat titles, or run IDs cross APNs.
type ActivityState struct {
	Phase          string `json:"phase"`
	RunningCount   int    `json:"runningCount"`
	WaitingCount   int    `json:"waitingCount"`
	CompletedCount int    `json:"completedCount"`
	FailedCount    int    `json:"failedCount"`
	StartedAt      int64  `json:"startedAt,omitempty"`
}

func (s ActivityState) Valid() bool {
	return (s.Phase == "running" || s.Phase == "waitingUser" || s.Phase == "completed" || s.Phase == "failed") &&
		s.RunningCount >= 0 && s.WaitingCount >= 0 && s.CompletedCount >= 0 && s.FailedCount >= 0 && s.StartedAt >= 0
}

func (s ActivityState) Ended() bool {
	return s.Phase == "completed" || s.Phase == "failed"
}

type ActivityDelivery struct {
	Event         string
	State         ActivityState
	Timestamp     int64
	StaleDate     int64
	DismissalDate int64
	Space         string
	Environment   string
	Locale        string
	Alert         bool
}

type RelayConfig struct {
	Origin    string            `json:"origin"`
	TokenFile string            `json:"tokenFile"`
	IOS       bool              `json:"ios"`
	Firebase  *p.FirebaseClient `json:"firebase,omitempty"`
	Key       string            `json:"-"`
}

// DeviceEndorseNotice carries non-sensitive device registration metadata from
// lever-cloud so trusted mobile devices receive a lock-screen alert to verify
// and endorse a newly signed-in device.
type DeviceEndorseNotice struct {
	DeviceID   string `json:"deviceId"`
	DeviceName string `json:"deviceName"`
	Platform   string `json:"platform,omitempty"`
	SafetyCode string `json:"safetyCode,omitempty"`
}

func (n *DeviceEndorseNotice) Valid() bool {
	if n == nil {
		return false
	}
	id := strings.TrimSpace(n.DeviceID)
	name := strings.TrimSpace(n.DeviceName)
	return id != "" && len(id) <= 128 && name != "" && len(name) <= 120 && len(n.SafetyCode) <= 32
}

type RelayDelivery struct {
	Activity      *ActivityState       `json:"activity,omitempty"`
	ActivityStart bool                 `json:"activityStart,omitempty"`
	ActivityEvent string               `json:"activityEvent,omitempty"`
	DeviceEndorse *DeviceEndorseNotice `json:"deviceEndorse,omitempty"`
	Timestamp     int64                `json:"timestamp,omitempty"`
	StaleDate     int64                `json:"staleDate,omitempty"`
	DismissalDate int64                `json:"dismissalDate,omitempty"`
	Space         string               `json:"space,omitempty"`
	Environment   string               `json:"environment,omitempty"`
	Locale        string               `json:"locale,omitempty"`
	Alert         bool                 `json:"alert,omitempty"`
	Platform      string               `json:"platform"`
	Token         string               `json:"token"`
	Notice        p.PushEnvelope       `json:"notice"`
}

type Providers struct {
	Apple    *apns2.Client
	AppleDev *apns2.Client
	Topic    string
	Android  *http.Client
	FCMURL   string
	Firebase *p.FirebaseClient
	Relay    *RelayConfig
	RelayKey string
}

func ReadRelayKey(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	key := strings.TrimSpace(string(b))
	if len(key) < 32 || len(key) > 256 || strings.ContainsAny(key, " \t\r\n") {
		return "", errors.New("invalid push relay credential")
	}
	return key, nil
}

// ValidActivitySpace permits only opaque non-sensitive routing tags across APNs/Relay.
func ValidActivitySpace(space string) bool {
	if space == "" || space == "cloud" {
		return true
	}
	var id string
	if v, ok := strings.CutPrefix(space, "direct:"); ok {
		id = v
	} else if v, ok := strings.CutPrefix(space, "cloud:"); ok {
		id = v
	} else {
		return false
	}
	if len(id) == 0 || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// NormalizeLocale canonicalizes an optional client locale hint to "zh-CN" or "en-US".
// Empty input returns "".
func NormalizeLocale(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	// Support Accept-Language headers such as "zh-CN,zh;q=0.9,en;q=0.8".
	if idx := strings.IndexAny(trimmed, ",;"); idx >= 0 {
		trimmed = strings.TrimSpace(trimmed[:idx])
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "zh") {
		return "zh-CN"
	}
	return "en-US"
}

// IsChineseLocale reports whether locale resolves to Chinese.
func IsChineseLocale(locale string) bool {
	return NormalizeLocale(locale) == "zh-CN"
}

func ActivityAlertBody(state ActivityState) string {
	return ActivityAlertBodyLocalized(state, "")
}

func ActivityAlertBodyLocalized(state ActivityState, locale string) string {
	if IsChineseLocale(locale) {
		switch state.Phase {
		case "waitingUser":
			return fmt.Sprintf("%d 项等待你处理", max(1, state.WaitingCount))
		case "completed":
			if state.CompletedCount > 1 {
				return fmt.Sprintf("%d 个任务已完成", state.CompletedCount)
			}
			return "任务已完成"
		case "failed":
			if state.FailedCount > 1 {
				return fmt.Sprintf("%d 个任务异常", state.FailedCount)
			}
			return "执行已停止"
		default:
			return fmt.Sprintf("%d 个任务运行中", max(1, state.RunningCount))
		}
	}
	switch state.Phase {
	case "waitingUser":
		n := max(1, state.WaitingCount)
		if n == 1 {
			return "1 item needs your attention"
		}
		return fmt.Sprintf("%d items need your attention", n)
	case "completed":
		if state.CompletedCount > 1 {
			return fmt.Sprintf("%d tasks completed", state.CompletedCount)
		}
		return "Task completed"
	case "failed":
		if state.FailedCount > 1 {
			return fmt.Sprintf("%d tasks failed", state.FailedCount)
		}
		return "Run stopped"
	default:
		n := max(1, state.RunningCount)
		if n == 1 {
			return "1 task running"
		}
		return fmt.Sprintf("%d tasks running", n)
	}
}

func Load(ctx context.Context, path string) (*Providers, error) {
	if path == "" {
		return nil, nil
	}
	var cfg struct {
		Relay          *RelayConfig
		RelayTokenFile string
		APNs           *struct{ KeyFile, KeyID, TeamID, Topic, Environment string }
		FCM            *struct {
			ServiceAccountFile string
			Firebase           p.FirebaseClient
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if err = p.Decode(raw, &cfg); err != nil {
		return nil, fmt.Errorf("invalid push configuration: %w", err)
	}
	validFirebase := func(c p.FirebaseClient) bool {
		return c.ProjectID != "" && c.AppID != "" && c.APIKey != "" && c.SenderID != ""
	}
	resolve := func(file string) string {
		if filepath.IsAbs(file) {
			return file
		}
		return filepath.Join(filepath.Dir(path), file)
	}
	d := &Providers{}
	if cfg.Relay != nil {
		if cfg.APNs != nil || cfg.FCM != nil || cfg.RelayTokenFile != "" {
			return nil, errors.New("select either a delivery relay or platform credentials")
		}
		relay := cfg.Relay
		origin, err := p.Origin(relay.Origin)
		if err != nil {
			return nil, err
		}
		relay.Origin = origin
		relay.Key, err = ReadRelayKey(resolve(relay.TokenFile))
		if err != nil {
			return nil, err
		}
		if !relay.IOS && relay.Firebase == nil {
			return nil, errors.New("enable a platform for the delivery relay")
		}
		if relay.Firebase != nil && !validFirebase(*relay.Firebase) {
			return nil, errors.New("FCM requires the Android app Firebase options")
		}
		d.Relay, d.Firebase = relay, relay.Firebase
		return d, nil
	}
	if cfg.RelayTokenFile != "" {
		d.RelayKey, err = ReadRelayKey(resolve(cfg.RelayTokenFile))
		if err != nil {
			return nil, err
		}
	}
	if a := cfg.APNs; a != nil {
		if a.KeyID == "" || a.TeamID == "" || a.Topic == "" || a.KeyFile == "" {
			return nil, errors.New("APNs requires keyFile, keyId, teamId and topic")
		}
		key, err := token.AuthKeyFromFile(resolve(a.KeyFile))
		if err != nil {
			return nil, err
		}
		tok := &token.Token{AuthKey: key, KeyID: a.KeyID, TeamID: a.TeamID}
		d.Topic = a.Topic
		switch strings.ToLower(strings.TrimSpace(a.Environment)) {
		case "", APNsEnvAuto:
			d.Apple = apns2.NewTokenClient(tok).Production()
			d.AppleDev = apns2.NewTokenClient(tok).Development()
		case APNsEnvProduction:
			d.Apple = apns2.NewTokenClient(tok).Production()
		case APNsEnvDevelopment:
			d.AppleDev = apns2.NewTokenClient(tok).Development()
		default:
			return nil, errors.New("APNs environment must be auto, development, or production")
		}
	}
	if f := cfg.FCM; f != nil {
		client := f.Firebase
		if !validFirebase(client) {
			return nil, errors.New("FCM requires the Android app Firebase options")
		}
		raw, err := os.ReadFile(resolve(f.ServiceAccountFile))
		if err != nil {
			return nil, err
		}
		var key struct {
			Type      string `json:"type"`
			Email     string `json:"client_email"`
			Key       string `json:"private_key"`
			KeyID     string `json:"private_key_id"`
			ProjectID string `json:"project_id"`
		}
		if err = json.Unmarshal(raw, &key); err != nil || key.Type != "service_account" || key.Email == "" || key.Key == "" || key.ProjectID != client.ProjectID {
			return nil, errors.New("invalid FCM service account or project mismatch")
		}
		auth := jwt.Config{Email: key.Email, PrivateKey: []byte(key.Key), PrivateKeyID: key.KeyID, TokenURL: "https://oauth2.googleapis.com/token", Scopes: []string{"https://www.googleapis.com/auth/firebase.messaging"}}
		authCtx := context.WithValue(ctx, oauth2.HTTPClient, &http.Client{Timeout: 10 * time.Second})
		d.Android = auth.Client(authCtx)
		d.Firebase = &client
		d.FCMURL = "https://fcm.googleapis.com/v1/projects/" + url.PathEscape(client.ProjectID) + "/messages:send"
	}
	if d.Apple == nil && d.AppleDev == nil && d.Android == nil {
		return nil, errors.New("push configuration must define APNs or FCM")
	}
	return d, nil
}

func (d *Providers) Available(platform string) bool {
	if d == nil {
		return false
	}
	if d.Relay != nil {
		return platform == "ios" && d.Relay.IOS || platform == "android" && d.Firebase != nil
	}
	return platform == "ios" && (d.Apple != nil || d.AppleDev != nil) || platform == "android" && d.Android != nil
}

func (c *RelayConfig) Forward(ctx context.Context, msg RelayDelivery) (string, error) {
	raw, _ := json.Marshal(msg)
	req, err := http.NewRequestWithContext(ctx, "POST", c.Origin+"/api/push-relay", bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.Key)
	resp, err := p.Client.Do(req)
	if err != nil {
		return "", errors.New("push relay connection failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusGone {
		return "", ErrInvalidPushToken
	}
	if resp.StatusCode/100 != 2 {
		return "", fmt.Errorf("push relay HTTP %d", resp.StatusCode)
	}
	if env, ok := NormalizeAPNsEnvironment(resp.Header.Get(RelayAPNsEnvHeader)); ok && env != "" {
		return env, nil
	}
	env, _ := NormalizeAPNsEnvironment(msg.Environment)
	return env, nil
}

func (d *Providers) SendNotice(ctx context.Context, platform, recipient, env string, n p.PushEnvelope) (string, error) {
	return d.SendNoticeWithLocale(ctx, platform, recipient, env, "", n)
}

func (d *Providers) SendNoticeWithLocale(ctx context.Context, platform, recipient, env, locale string, n p.PushEnvelope) (string, error) {
	if !d.Available(platform) {
		return "", errors.New("push platform is not configured")
	}
	normEnv, _ := NormalizeAPNsEnvironment(env)
	normLocale := NormalizeLocale(locale)
	if d.Relay != nil {
		return d.Relay.Forward(ctx, RelayDelivery{Platform: platform, Token: recipient, Environment: normEnv, Locale: normLocale, Notice: n})
	}
	zh := IsChineseLocale(normLocale)
	body := "New run result"
	if zh {
		body = "有新的执行结果"
	}
	category := "LEVER_RESULT"
	interruption := "active"
	switch n.Kind {
	case "request":
		if zh {
			body = "有请求等待你处理"
		} else {
			body = "Action required"
		}
		category = "LEVER_REQUEST"
		interruption = "time-sensitive"
	case "alert":
		if zh {
			body = "有新的提醒通知"
		} else {
			body = "New alert"
		}
		category = "LEVER_ALERT"
		interruption = "time-sensitive"
	case "failure":
		if zh {
			body = "有执行需要你查看"
		} else {
			body = "A run needs your review"
		}
		category = "LEVER_FAILURE"
		interruption = "time-sensitive"
	case "test":
		if zh {
			body = "Lever 推送通道连接正常"
		} else {
			body = "Lever push notifications are working"
		}
		category = "LEVER_TEST"
		interruption = "active"
	}
	if platform == "ios" {
		aps := map[string]any{
			"alert":              map[string]string{"title": "Lever", "body": body},
			"sound":              "default",
			"mutable-content":    1,
			"category":           category,
			"interruption-level": interruption,
		}
		if n.Kind != "test" {
			aps["content-available"] = 1
		}
		msg := &apns2.Notification{
			DeviceToken: recipient,
			Topic:       d.Topic,
			CollapseID:  n.Tag,
			PushType:    apns2.PushTypeAlert,
			Priority:    apns2.PriorityHigh,
			Expiration:  time.Now().Add(24 * time.Hour),
			Payload:     map[string]any{"aps": aps, "lever": n.Payload},
		}
		return d.sendApple(ctx, normEnv, msg)
	}
	payload, err := json.Marshal(map[string]any{"message": map[string]any{
		"token": recipient, "notification": map[string]string{"title": "Lever", "body": body},
		"data":    map[string]string{"lever": n.Payload},
		"android": map[string]any{"priority": "HIGH", "ttl": "86400s", "notification": map[string]string{"tag": n.Tag}},
	}})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", d.FCMURL, bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := d.Android.Do(req)
	if err != nil {
		return "", errors.New("FCM connection or authentication failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 == 2 {
		_, err = io.Copy(io.Discard, resp.Body)
		return "", err
	}
	var result struct {
		Error struct {
			Details []struct {
				Code string `json:"errorCode"`
			}
		}
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&result)
	for _, v := range result.Error.Details {
		if v.Code == "UNREGISTERED" {
			return "", ErrInvalidPushToken
		}
	}
	return "", fmt.Errorf("FCM HTTP %d", resp.StatusCode)
}

// SendDeviceEndorseNotice delivers an alert prompting a trusted mobile device
// to open Lever and verify a newly registered device awaiting endorsement.
func (d *Providers) SendDeviceEndorseNotice(ctx context.Context, platform, recipient, env, locale string, n DeviceEndorseNotice) (string, error) {
	if !d.Available(platform) {
		return "", errors.New("push platform is not configured")
	}
	if !n.Valid() {
		return "", errors.New("invalid device endorsement notice")
	}
	normEnv, _ := NormalizeAPNsEnvironment(env)
	normLocale := NormalizeLocale(locale)
	if d.Relay != nil {
		cp := n
		return d.Relay.Forward(ctx, RelayDelivery{
			Platform:      platform,
			Token:         recipient,
			Environment:   normEnv,
			Locale:        normLocale,
			DeviceEndorse: &cp,
		})
	}
	zh := IsChineseLocale(normLocale)
	devName := strings.TrimSpace(n.DeviceName)
	code := strings.TrimSpace(n.SafetyCode)
	title := "New device sign-in"
	body := fmt.Sprintf("%s signed in to your Lever account. Open Lever to verify and approve.", devName)
	if code != "" {
		body = fmt.Sprintf("%s signed in · Code %s", devName, code)
	}
	if zh {
		title = "新设备登录确认"
		body = fmt.Sprintf("%s 刚登录你的 Lever 账号，打开 Lever 核对后批准", devName)
		if code != "" {
			body = fmt.Sprintf("%s 刚登录你的 Lever 账号 · 核对码 %s", devName, code)
		}
	}
	collapseID := "device-endorse-" + strings.TrimSpace(n.DeviceID)
	if len(collapseID) > 64 {
		collapseID = collapseID[:64]
	}
	if platform == "ios" {
		aps := map[string]any{
			"alert":              map[string]string{"title": title, "body": body},
			"sound":              "default",
			"category":           "LEVER_DEVICE_ENDORSE",
			"interruption-level": "time-sensitive",
			"content-available":  1,
		}
		payload := map[string]any{
			"aps":                    aps,
			"leverDeviceEndorseId":   strings.TrimSpace(n.DeviceID),
			"leverDeviceEndorseName": devName,
		}
		if code != "" {
			payload["leverDeviceEndorseCode"] = code
		}
		msg := &apns2.Notification{
			DeviceToken: recipient,
			Topic:       d.Topic,
			CollapseID:  collapseID,
			PushType:    apns2.PushTypeAlert,
			Priority:    apns2.PriorityHigh,
			Expiration:  time.Now().Add(24 * time.Hour),
			Payload:     payload,
		}
		return d.sendApple(ctx, normEnv, msg)
	}
	data := map[string]string{
		"type":       "device_endorse",
		"deviceId":   strings.TrimSpace(n.DeviceID),
		"deviceName": devName,
	}
	if code != "" {
		data["safetyCode"] = code
	}
	payload, err := json.Marshal(map[string]any{"message": map[string]any{
		"token":        recipient,
		"notification": map[string]string{"title": title, "body": body},
		"data":         data,
		"android":      map[string]any{"priority": "HIGH", "ttl": "86400s", "notification": map[string]string{"tag": collapseID}},
	}})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", d.FCMURL, bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := d.Android.Do(req)
	if err != nil {
		return "", errors.New("FCM connection or authentication failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 == 2 {
		_, err = io.Copy(io.Discard, resp.Body)
		return "", err
	}
	var result struct {
		Error struct {
			Details []struct {
				Code string `json:"errorCode"`
			}
		}
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&result)
	for _, v := range result.Error.Details {
		if v.Code == "UNREGISTERED" {
			return "", ErrInvalidPushToken
		}
	}
	return "", fmt.Errorf("FCM HTTP %d", resp.StatusCode)
}

func (d *Providers) SendActivity(ctx context.Context, deviceToken string, in ActivityDelivery) (string, error) {
	if !d.Available("ios") || !in.State.Valid() || !ValidActivitySpace(in.Space) {
		return "", errors.New("invalid live activity delivery")
	}
	rawTok, err := hex.DecodeString(deviceToken)
	if err != nil || len(rawTok) < 16 || len(rawTok) > 256 {
		return "", errors.New("invalid live activity token")
	}
	normEnv, _ := NormalizeAPNsEnvironment(in.Environment)
	event := in.Event
	if event == "" {
		if in.State.Ended() {
			event = EventEnd
		} else {
			event = EventUpdate
		}
	}
	switch event {
	case EventStart:
		if in.State.Ended() {
			return "", errors.New("invalid live activity start delivery")
		}
	case EventUpdate, EventEnd:
	default:
		return "", errors.New("invalid live activity event")
	}

	now := time.Now()
	ts := in.Timestamp
	if ts <= 0 {
		ts = now.Unix()
	}
	staleDate := in.StaleDate
	if staleDate <= 0 && event != EventEnd {
		if in.State.Ended() {
			staleDate = now.Add(FinishingStaleDuration).Unix()
		} else {
			staleDate = now.Add(ActiveStaleDuration).Unix()
		}
	}
	dismissalDate := in.DismissalDate
	if dismissalDate <= 0 && event == EventEnd {
		dismissalDate = now.Unix()
	}

	normLocale := NormalizeLocale(in.Locale)
	if d.Relay != nil {
		state := in.State
		return d.Relay.Forward(ctx, RelayDelivery{
			Platform:      "ios",
			Token:         deviceToken,
			Activity:      &state,
			ActivityStart: event == EventStart,
			ActivityEvent: event,
			Timestamp:     ts,
			StaleDate:     staleDate,
			DismissalDate: dismissalDate,
			Space:         in.Space,
			Environment:   normEnv,
			Locale:        normLocale,
			Alert:         in.Alert,
		})
	}

	aps := map[string]any{
		"timestamp":     ts,
		"event":         event,
		"content-state": in.State,
	}
	switch event {
	case EventStart:
		aps["stale-date"] = staleDate
		aps["attributes-type"] = "LeverActivityAttributes"
		aps["attributes"] = map[string]any{"space": in.Space}
		aps["alert"] = map[string]string{
			"title": "Lever",
			"body":  ActivityAlertBodyLocalized(in.State, normLocale),
		}
	case EventUpdate:
		aps["stale-date"] = staleDate
		if in.Alert {
			aps["alert"] = map[string]any{
				"title": "Lever",
				"body":  ActivityAlertBodyLocalized(in.State, normLocale),
				"sound": "default",
			}
		}
	case EventEnd:
		aps["dismissal-date"] = dismissalDate
	}

	return d.sendApple(ctx, normEnv, &apns2.Notification{
		DeviceToken: deviceToken,
		Topic:       d.Topic + ".push-type.liveactivity",
		PushType:    apns2.PushTypeLiveActivity,
		Priority:    apns2.PriorityHigh,
		Expiration:  now.Add(5 * time.Minute),
		Payload:     map[string]any{"aps": aps},
	})
}

func (d *Providers) appleTargets(preferredEnv string) (primary *apns2.Client, primaryEnv string, fallback *apns2.Client, fallbackEnv string) {
	switch {
	case d.Apple != nil && d.AppleDev != nil:
		if preferredEnv == APNsEnvDevelopment {
			return d.AppleDev, APNsEnvDevelopment, d.Apple, APNsEnvProduction
		}
		return d.Apple, APNsEnvProduction, d.AppleDev, APNsEnvDevelopment
	case d.Apple != nil:
		return d.Apple, APNsEnvProduction, nil, ""
	case d.AppleDev != nil:
		return d.AppleDev, APNsEnvDevelopment, nil, ""
	default:
		return nil, "", nil, ""
	}
}

func (d *Providers) sendApple(ctx context.Context, preferredEnv string, msg *apns2.Notification) (string, error) {
	primary, primaryEnv, fallback, fallbackEnv := d.appleTargets(preferredEnv)
	if primary == nil {
		return "", errors.New("push platform is not configured")
	}
	resp, err := primary.PushWithContext(ctx, msg)
	if err != nil {
		return "", errors.New("APNs connection failed")
	}
	if resp.Sent() {
		return primaryEnv, nil
	}
	if resp.Reason == apns2.ReasonBadDeviceToken && fallback != nil {
		fbResp, fbErr := fallback.PushWithContext(ctx, msg)
		if fbErr != nil {
			return "", errors.New("APNs connection failed")
		}
		if fbResp.Sent() {
			return fallbackEnv, nil
		}
		switch fbResp.Reason {
		case apns2.ReasonUnregistered, apns2.ReasonBadDeviceToken:
			return "", ErrInvalidPushToken
		}
		return "", fmt.Errorf("APNs HTTP %d (%s)", fbResp.StatusCode, fbResp.Reason)
	}
	switch resp.Reason {
	case apns2.ReasonUnregistered, apns2.ReasonBadDeviceToken:
		return "", ErrInvalidPushToken
	}
	return "", fmt.Errorf("APNs HTTP %d (%s)", resp.StatusCode, resp.Reason)
}
