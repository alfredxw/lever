package pushclient

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sideshow/apns2"
	p "lever/internal/remoteproto"
)

func TestSendNoticeIOSPayloads(t *testing.T) {
	var posted []byte
	var headers http.Header
	apns := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headers = r.Header.Clone()
		posted, _ = io.ReadAll(r.Body)
	}))
	defer apns.Close()

	prov := &Providers{
		Topic: "app.lever.mobile",
		Apple: &apns2.Client{Host: apns.URL, HTTPClient: apns.Client()},
	}
	tok := strings.Repeat("cd", 32)
	tag := strings.Repeat("ef", 32)

	if _, err := prov.SendNotice(t.Context(), "ios", tok, "", p.PushEnvelope{
		Kind:    "result",
		Tag:     tag,
		Payload: "sealed-result-payload",
	}); err != nil {
		t.Fatalf("result notice: %v", err)
	}
	if headers.Get("apns-push-type") != "alert" || headers.Get("apns-priority") != "10" {
		t.Fatalf("unexpected headers: %v", headers)
	}
	var doc struct {
		Aps struct {
			MutableContent   int `json:"mutable-content"`
			ContentAvailable int `json:"content-available"`
		} `json:"aps"`
		Lever string `json:"lever"`
	}
	if err := json.Unmarshal(posted, &doc); err != nil {
		t.Fatalf("unmarshal result notice: %v", err)
	}
	if doc.Aps.MutableContent != 1 || doc.Aps.ContentAvailable != 1 || doc.Lever != "sealed-result-payload" {
		t.Fatalf("unexpected result notice payload: %+v", doc)
	}

	doc = struct {
		Aps struct {
			MutableContent   int `json:"mutable-content"`
			ContentAvailable int `json:"content-available"`
		} `json:"aps"`
		Lever string `json:"lever"`
	}{}
	if _, err := prov.SendNotice(t.Context(), "ios", tok, "", p.PushEnvelope{
		Kind:    "test",
		Tag:     tag,
		Payload: "sealed-test-payload",
	}); err != nil {
		t.Fatalf("test notice: %v", err)
	}
	if err := json.Unmarshal(posted, &doc); err != nil {
		t.Fatalf("unmarshal test notice: %v", err)
	}
	if doc.Aps.MutableContent != 1 || doc.Aps.ContentAvailable != 0 {
		t.Fatalf("expected test notice to omit content-available, got %+v", doc.Aps)
	}
}

func TestSendActivityPayloads(t *testing.T) {
	var posted []byte
	var headers http.Header
	apns := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headers = r.Header.Clone()
		posted, _ = io.ReadAll(r.Body)
	}))
	defer apns.Close()

	p := &Providers{
		Topic: "app.lever.mobile",
		Apple: &apns2.Client{Host: apns.URL, HTTPClient: apns.Client()},
	}
	tok := strings.Repeat("ab", 32)
	now := time.Now().Unix()

	// 1. Start carries stale-date, attributes.space, and alert.
	_, err := p.SendActivity(t.Context(), tok, ActivityDelivery{
		Event:     EventStart,
		State:     ActivityState{Phase: "running", RunningCount: 1, StartedAt: now - 5},
		Timestamp: now,
		Space:     "direct:host-1",
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if headers.Get("apns-push-type") != "liveactivity" || headers.Get("apns-topic") != "app.lever.mobile.push-type.liveactivity" {
		t.Fatalf("unexpected headers: %v", headers)
	}
	var startDoc struct {
		Aps struct {
			Event          string         `json:"event"`
			Timestamp      int64          `json:"timestamp"`
			StaleDate      int64          `json:"stale-date"`
			AttributesType string         `json:"attributes-type"`
			Attributes     map[string]any `json:"attributes"`
			Alert          map[string]any `json:"alert"`
		} `json:"aps"`
	}
	if err := json.Unmarshal(posted, &startDoc); err != nil {
		t.Fatalf("unmarshal start: %v", err)
	}
	if startDoc.Aps.Event != "start" || startDoc.Aps.StaleDate <= now+3600 {
		t.Fatalf("unexpected start aps: %+v", startDoc.Aps)
	}
	if startDoc.Aps.Attributes["space"] != "direct:host-1" || startDoc.Aps.AttributesType != "LeverActivityAttributes" {
		t.Fatalf("unexpected start attributes: %+v", startDoc.Aps)
	}

	// 2. Two-phase completion update with alert carries stale-date + alert + sound.
	_, err = p.SendActivity(t.Context(), tok, ActivityDelivery{
		Event:     EventUpdate,
		State:     ActivityState{Phase: "completed", CompletedCount: 2},
		Timestamp: now + 1,
		Alert:     true,
	})
	if err != nil {
		t.Fatalf("completion update: %v", err)
	}
	var updDoc struct {
		Aps struct {
			Event     string         `json:"event"`
			Timestamp int64          `json:"timestamp"`
			StaleDate int64          `json:"stale-date"`
			Alert     map[string]any `json:"alert"`
		} `json:"aps"`
	}
	if err := json.Unmarshal(posted, &updDoc); err != nil {
		t.Fatalf("unmarshal update: %v", err)
	}
	if updDoc.Aps.Event != "update" || updDoc.Aps.Timestamp != now+1 || updDoc.Aps.StaleDate <= now+120 {
		t.Fatalf("unexpected update aps: %+v", updDoc.Aps)
	}
	if updDoc.Aps.Alert["body"] != "2 tasks completed" || updDoc.Aps.Alert["sound"] != "default" {
		t.Fatalf("unexpected completion alert: %+v", updDoc.Aps.Alert)
	}
	if got := ActivityAlertBodyLocalized(ActivityState{Phase: "completed", CompletedCount: 2}, "zh-CN"); got != "2 个任务已完成" {
		t.Fatalf("unexpected zh completion alert: %q", got)
	}

	// 3. Silent end carries dismissal-date and no alert.
	_, err = p.SendActivity(t.Context(), tok, ActivityDelivery{
		Event:         EventEnd,
		State:         ActivityState{Phase: "completed", CompletedCount: 2},
		Timestamp:     now + 90,
		DismissalDate: now + 90,
	})
	if err != nil {
		t.Fatalf("end: %v", err)
	}
	var endDoc struct {
		Aps struct {
			Event         string         `json:"event"`
			DismissalDate int64          `json:"dismissal-date"`
			Alert         map[string]any `json:"alert"`
		} `json:"aps"`
	}
	if err := json.Unmarshal(posted, &endDoc); err != nil {
		t.Fatalf("unmarshal end: %v", err)
	}
	if endDoc.Aps.Event != "end" || endDoc.Aps.DismissalDate != now+90 || endDoc.Aps.Alert != nil {
		t.Fatalf("unexpected end aps: %+v", endDoc.Aps)
	}
}

func TestValidActivitySpace(t *testing.T) {
	for _, good := range []string{"", "cloud", "cloud:acc-123_XYZ", "direct:abc-123_XYZ"} {
		if !ValidActivitySpace(good) {
			t.Errorf("expected %q to be valid", good)
		}
	}
	for _, bad := range []string{"hub", "secret chat title", "cloud:", "cloud:bad/slash", "direct:", "direct:bad/slash", "direct:has space", "other:123"} {
		if ValidActivitySpace(bad) {
			t.Errorf("expected %q to be invalid", bad)
		}
	}
}

func TestLoadAPNsEnvironments(t *testing.T) {
	dir := t.TempDir()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, "AuthKey.p8")
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}

	writeCfg := func(env string) string {
		cfgPath := filepath.Join(dir, "push-"+env+".json")
		raw, _ := json.Marshal(map[string]any{
			"apns": map[string]any{
				"keyFile":     "AuthKey.p8",
				"keyId":       "KEYID12345",
				"teamId":      "TEAMID1234",
				"topic":       "app.lever.mobile",
				"environment": env,
			},
		})
		if err := os.WriteFile(cfgPath, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		return cfgPath
	}

	for _, env := range []string{"", "auto"} {
		prov, err := Load(t.Context(), writeCfg(env))
		if err != nil {
			t.Fatalf("load env %q: %v", env, err)
		}
		if prov.Apple == nil || prov.AppleDev == nil || !prov.Available("ios") {
			t.Fatalf("expected both Apple and AppleDev for env %q", env)
		}
		if prov.Apple.Host != apns2.HostProduction || prov.AppleDev.Host != apns2.HostDevelopment {
			t.Fatalf("unexpected hosts: prod=%q dev=%q", prov.Apple.Host, prov.AppleDev.Host)
		}
	}

	prodOnly, err := Load(t.Context(), writeCfg("production"))
	if err != nil || prodOnly.Apple == nil || prodOnly.AppleDev != nil || !prodOnly.Available("ios") {
		t.Fatalf("production load mismatch: prov=%+v err=%v", prodOnly, err)
	}

	devOnly, err := Load(t.Context(), writeCfg("development"))
	if err != nil || devOnly.Apple != nil || devOnly.AppleDev == nil || !devOnly.Available("ios") {
		t.Fatalf("development load mismatch: prov=%+v err=%v", devOnly, err)
	}

	if _, err := Load(t.Context(), writeCfg("staging")); err == nil {
		t.Fatal("expected error for invalid APNs environment")
	}
}

func TestDualAPNsRoutingAndFallback(t *testing.T) {
	devTok := strings.Repeat("aa", 32)
	prodTok := strings.Repeat("bb", 32)
	deadTok := strings.Repeat("cc", 32)
	unregTok := strings.Repeat("dd", 32)
	flakyTok := strings.Repeat("ee", 32)
	tag := strings.Repeat("ef", 32)

	var prodHits, devHits atomic.Int32
	prodSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		prodHits.Add(1)
		tok := strings.TrimPrefix(r.URL.Path, "/3/device/")
		switch tok {
		case prodTok:
			w.WriteHeader(http.StatusOK)
		case unregTok:
			w.WriteHeader(http.StatusGone)
			_, _ = w.Write([]byte(`{"reason":"Unregistered"}`))
		default:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"reason":"BadDeviceToken"}`))
		}
	}))
	defer prodSrv.Close()

	devSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		devHits.Add(1)
		tok := strings.TrimPrefix(r.URL.Path, "/3/device/")
		switch tok {
		case devTok:
			w.WriteHeader(http.StatusOK)
		case flakyTok:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"reason":"InternalServerError"}`))
		default:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"reason":"BadDeviceToken"}`))
		}
	}))
	defer devSrv.Close()

	prov := &Providers{
		Topic:    "app.lever.mobile",
		Apple:    &apns2.Client{Host: prodSrv.URL, HTTPClient: prodSrv.Client()},
		AppleDev: &apns2.Client{Host: devSrv.URL, HTTPClient: devSrv.Client()},
	}
	env := p.PushEnvelope{Kind: "test", Tag: tag, Payload: "sealed"}

	// 1. Unknown env with a dev token: tries prod (BadDeviceToken) -> falls back to dev -> returns "development".
	resolved, err := prov.SendNotice(t.Context(), "ios", devTok, "", env)
	if err != nil || resolved != APNsEnvDevelopment {
		t.Fatalf("fallback dev notice: resolved=%q err=%v", resolved, err)
	}
	if prodHits.Load() != 1 || devHits.Load() != 1 {
		t.Fatalf("expected 1 prod + 1 dev hit, got prod=%d dev=%d", prodHits.Load(), devHits.Load())
	}

	// 2. Explicit development hint hits dev directly with zero prod hits.
	prodHits.Store(0)
	devHits.Store(0)
	resolved, err = prov.SendNotice(t.Context(), "ios", devTok, APNsEnvDevelopment, env)
	if err != nil || resolved != APNsEnvDevelopment || prodHits.Load() != 0 || devHits.Load() != 1 {
		t.Fatalf("direct dev notice: resolved=%q err=%v prod=%d dev=%d", resolved, err, prodHits.Load(), devHits.Load())
	}

	// 3. Stale development hint on a prod token falls back to prod and returns "production".
	prodHits.Store(0)
	devHits.Store(0)
	resolved, err = prov.SendNotice(t.Context(), "ios", prodTok, APNsEnvDevelopment, env)
	if err != nil || resolved != APNsEnvProduction || prodHits.Load() != 1 || devHits.Load() != 1 {
		t.Fatalf("reverse fallback prod notice: resolved=%q err=%v prod=%d dev=%d", resolved, err, prodHits.Load(), devHits.Load())
	}

	// 4. Token invalid in BOTH environments returns ErrInvalidPushToken.
	prodHits.Store(0)
	devHits.Store(0)
	if _, err := prov.SendNotice(t.Context(), "ios", deadTok, "", env); !errors.Is(err, ErrInvalidPushToken) {
		t.Fatalf("expected ErrInvalidPushToken for dead token, got %v", err)
	}
	if prodHits.Load() != 1 || devHits.Load() != 1 {
		t.Fatalf("expected both envs probed for dead token, got prod=%d dev=%d", prodHits.Load(), devHits.Load())
	}

	// 5. Unregistered on primary returns ErrInvalidPushToken without probing fallback.
	prodHits.Store(0)
	devHits.Store(0)
	if _, err := prov.SendNotice(t.Context(), "ios", unregTok, APNsEnvProduction, env); !errors.Is(err, ErrInvalidPushToken) {
		t.Fatalf("expected ErrInvalidPushToken for unregistered token, got %v", err)
	}
	if prodHits.Load() != 1 || devHits.Load() != 0 {
		t.Fatalf("expected no fallback on Unregistered, got prod=%d dev=%d", prodHits.Load(), devHits.Load())
	}

	// 6. Transient 500 on fallback must NOT be misclassified as ErrInvalidPushToken.
	if _, err := prov.SendNotice(t.Context(), "ios", flakyTok, "", env); err == nil || errors.Is(err, ErrInvalidPushToken) {
		t.Fatalf("expected transient error on fallback 500, got %v", err)
	}

	// 7. Live Activity fallback works identically.
	prodHits.Store(0)
	devHits.Store(0)
	resolved, err = prov.SendActivity(t.Context(), devTok, ActivityDelivery{
		Event:     EventUpdate,
		State:     ActivityState{Phase: "running", RunningCount: 1},
		Timestamp: time.Now().Unix(),
		Space:     "cloud:acc-1",
	})
	if err != nil || resolved != APNsEnvDevelopment || prodHits.Load() != 1 || devHits.Load() != 1 {
		t.Fatalf("live activity fallback: resolved=%q err=%v prod=%d dev=%d", resolved, err, prodHits.Load(), devHits.Load())
	}
}
