package remoteproto

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDeviceProofAndLANAuthority(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	r := httptest.NewRequest("POST", "https://hub.example/api/spaces/one/tasks", nil)
	now := time.Now()
	body := []byte("one")
	Sign(r, "token", key, body)
	if !Verify(r, pub, body, now) {
		t.Fatal("valid proof rejected")
	}
	if Verify(r, pub, []byte("changed"), now) || Verify(r, pub, body, now.Add(2*time.Minute)) {
		t.Fatal("stale or changed request accepted")
	}
	r.URL.Path = "/api/spaces/two/tasks"
	if Verify(r, pub, body, now) {
		t.Fatal("substituted target accepted")
	}
	workspace := Identity{ID: "hub", PublicKey: pub}
	g := Grant{HubID: "hub", SpaceID: "one", Controller: Identity{ID: "B", PublicKey: pub}, Host: Identity{ID: "A", PublicKey: pub}, Policy: 4, Expires: now.Add(3 * time.Minute).Unix()}
	sign, err := ParseGrant(IssueGrant(g, key))
	if err != nil {
		t.Fatal(err)
	}
	if !sign.Valid(workspace, "A", "one", 4, now) || sign.Valid(workspace, "A", "two", 4, now) || sign.Valid(workspace, "A", "one", 5, now) || sign.Valid(workspace, "A", "one", 4, now.Add(5*time.Minute)) {
		t.Fatal("LAN scope, revocation or expiry check failed")
	}
	sign.Grant.Host.ID = "C"
	if sign.Valid(workspace, "C", "one", 4, now) {
		t.Fatal("tampered grant accepted")
	}
}

func TestCanonicalSignaturesIgnoreUnknownJSONFields(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	id := NewID()
	pi := PairInput{
		Identity: Identity{ID: id, PublicKey: pub},
		Code:     "  abcde-123456 ",
		Name:     "DevBox",
		Platform: "linux",
		Role:     Workstation,
	}
	pi.Sign(key)
	// Simulate a future client sending an unknown extra field in PairInput JSON.
	rawMap := map[string]any{}
	b, _ := json.Marshal(pi)
	_ = json.Unmarshal(b, &rawMap)
	rawMap["futureOptionalField"] = "v2-extra"
	withExtra, _ := json.Marshal(rawMap)
	var decoded PairInput
	if err := json.Unmarshal(withExtra, &decoded); err != nil {
		t.Fatal(err)
	}
	decoded.Code = "ABCDE-123456"
	if !decoded.Valid() {
		t.Fatal("PairInput canonical signature failed after unknown field round-trip")
	}

	// Simulate a future Hub issuing a Grant with an extra field inside Grant.
	g := Grant{HubID: "hub", SpaceID: "s1", UserID: "u1", Controller: Identity{ID: "c1", PublicKey: pub}, Host: Identity{ID: "h1", PublicKey: pub}, Policy: 1, Expires: time.Now().Add(time.Minute).Unix()}
	tok := IssueGrant(g, key)
	rawGrant, _ := base64.RawURLEncoding.DecodeString(tok)
	var sgMap map[string]any
	_ = json.Unmarshal(rawGrant, &sgMap)
	sgMap["grant"].(map[string]any)["futureGrantField"] = true
	mutatedRaw, _ := json.Marshal(sgMap)
	var sg SignedGrant
	if err := json.Unmarshal(mutatedRaw, &sg); err != nil {
		t.Fatal(err)
	}
	if !sg.Authentic(Identity{ID: "hub", PublicKey: pub}, "h1", "s1") {
		t.Fatal("SignedGrant canonical verification failed after unknown field round-trip")
	}
}

func TestLANKeyTagRejectsMITMIdentity(t *testing.T) {
	realPub, _, _ := ed25519.GenerateKey(rand.Reader)
	mitmPub, _, _ := ed25519.GenerateKey(rand.Reader)
	code := FormatLANTicketCode(realPub, "482910")
	tag, canonical, ok := ParseLANTicketCode(code)
	if !ok || canonical != code {
		t.Fatalf("unexpected code parse: ok=%v canonical=%q", ok, canonical)
	}
	if !VerifyLANKeyTag(realPub, tag) {
		t.Fatal("expected real public key to match tag")
	}
	if VerifyLANKeyTag(mitmPub, tag) {
		t.Fatal("MITM public key unexpectedly matched tag")
	}
	if !ValidPeerAddress("macbook.tailnet.ts.net:8091") || !ValidPeerAddress("100.64.1.22:8091") || ValidPeerAddress("0.0.0.0:8091") {
		t.Fatal("ValidPeerAddress hostname/CGNAT/unspecified check failed")
	}
}

func TestClientStateRememberLANAddrLRU(t *testing.T) {
	var st ClientState
	if !st.RememberLANAddr("192.0.2.10:4779") {
		t.Fatal("expected initial address to be stored")
	}
	if st.RememberLANAddr("192.0.2.10:4779") {
		t.Fatal("re-remembering current head must return false")
	}
	if !st.RememberLANAddr("100.64.0.10:4779") {
		t.Fatal("expected second address to be promoted")
	}
	got := st.SavedLANAddrs()
	if len(got) != 2 || got[0] != "100.64.0.10:4779" || got[1] != "192.0.2.10:4779" {
		t.Fatalf("unexpected SavedLANAddrs: %v", got)
	}
	// Returning to home Wi-Fi promotes home address back to front without losing office address.
	if !st.RememberLANAddr("192.0.2.10:4779") {
		t.Fatal("expected home address promotion")
	}
	got = st.SavedLANAddrs()
	if len(got) != 2 || got[0] != "192.0.2.10:4779" || got[1] != "100.64.0.10:4779" {
		t.Fatalf("unexpected reordered SavedLANAddrs: %v", got)
	}
	// Verify LRU cap.
	for i := 1; i <= MaxSavedLANAddrs+3; i++ {
		st.RememberLANAddr("198.51.100." + string(rune('1'+i%9)) + ":" + string(rune('1'+i%9)) + "000")
	}
	if len(st.SavedLANAddrs()) > MaxSavedLANAddrs {
		t.Fatalf("SavedLANAddrs exceeded cap: %d", len(st.SavedLANAddrs()))
	}
}

func TestDirectAddrLinkAndReconnectTargets(t *testing.T) {
	link := DirectAddrLink("100.64.0.10:4779", "node-1", "MacBook Pro")
	params, ok, err := ParseDirectAddrLink(link)
	if !ok || err != nil || params.LANAddr != "100.64.0.10:4779" || params.HostID != "node-1" || params.HostName != "MacBook Pro" {
		t.Fatalf("ParseDirectAddrLink = (%+v, %v, %v)", params, ok, err)
	}
	// Matching node ID succeeds.
	targets, err := ResolveReconnectTargets(link, "node-1")
	if err != nil || len(targets) != 1 || targets[0] != "100.64.0.10:4779" {
		t.Fatalf("ResolveReconnectTargets(link) = (%v, %v)", targets, err)
	}
	// Mismatched node ID is rejected.
	if _, err := ResolveReconnectTargets(link, "node-other"); err == nil {
		t.Fatal("expected mismatch error for different node ID")
	}
	// Bare IP expands with DefaultLANPort and saved fallback port.
	targets, err = ResolveReconnectTargets("100.64.0.10", "node-1", 51663)
	if err != nil || len(targets) != 2 || targets[0] != "100.64.0.10:4779" || targets[1] != "100.64.0.10:51663" {
		t.Fatalf("ResolveReconnectTargets(bare IP) = (%v, %v)", targets, err)
	}
	// Explicit IP:Port stays single target.
	targets, err = ResolveReconnectTargets("https://198.51.100.34:51663/", "node-1")
	if err != nil || len(targets) != 1 || targets[0] != "198.51.100.34:51663" {
		t.Fatalf("ResolveReconnectTargets(https URL) = (%v, %v)", targets, err)
	}
	// Hub link is rejected cleanly.
	if _, err := ResolveReconnectTargets("leverdevice://pair?hub=https://hub.example.com&code=123456", "node-1"); err == nil {
		t.Fatal("expected Hub pair link to be rejected for direct reconnect")
	}
}

func TestHubTransportConfiguresHTTP2Keepalive(t *testing.T) {
	tr := HubTransport()
	if !tr.ForceAttemptHTTP2 {
		t.Fatal("expected HubTransport ForceAttemptHTTP2=true")
	}
	if tr.IdleConnTimeout <= 0 || tr.IdleConnTimeout >= 90*time.Second {
		t.Fatalf("expected HubTransport IdleConnTimeout below server 90s idle timeout, got %v", tr.IdleConnTimeout)
	}
	if tr.HTTP2 == nil || tr.HTTP2.SendPingTimeout <= 0 || tr.HTTP2.PingTimeout <= 0 || tr.HTTP2.WriteByteTimeout <= 0 {
		t.Fatalf("expected HTTP2 keepalive/write timeouts configured, got %+v", tr.HTTP2)
	}
	http1Tr, ok := (ClientState{}).HTTP1StreamingClient().Transport.(*http.Transport)
	if !ok {
		t.Fatal("expected *http.Transport from HTTP1StreamingClient")
	}
	if http1Tr.ForceAttemptHTTP2 || http1Tr.HTTP2 != nil {
		t.Fatalf("expected HTTP1StreamingClient to disable HTTP/2, got ForceAttemptHTTP2=%v HTTP2=%+v", http1Tr.ForceAttemptHTTP2, http1Tr.HTTP2)
	}
}

func TestClientStateDoRetriesIdempotentEOFWithFreshNonce(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	var (
		mu          sync.Mutex
		putNonces   []string
		patchNonces []string
		patchLang   string
		postHits    int
	)
	dropConn := func(w http.ResponseWriter) {
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Fatal("httptest server does not support hijacking")
		}
		conn, _, err := hj.Hijack()
		if err != nil {
			t.Fatalf("hijack failed: %v", err)
		}
		_ = conn.Close()
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodPut && r.URL.Path == "/api/spaces/sp-1/push":
			putNonces = append(putNonces, r.Header.Get("X-Lever-Nonce"))
			if len(putNonces) == 1 {
				dropConn(w)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"available":true,"enabled":true}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/api/spaces/sp-1/push":
			patchNonces = append(patchNonces, r.Header.Get("X-Lever-Nonce"))
			patchLang = r.Header.Get("Accept-Language")
			if len(patchNonces) == 1 {
				dropConn(w)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"available":true,"enabled":true}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/spaces/sp-1/push/test":
			postHits++
			dropConn(w)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	st := ClientState{
		Origin: srv.URL,
		Key:    priv,
		Membership: Membership{
			SpaceID:  "sp-1",
			DeviceID: "dev-1",
			Role:     Controller,
			Token:    strings.Repeat("a", 43),
		},
	}

	var out PushSettings
	if err := st.Do(context.Background(), http.MethodPut, st.SpacePath()+"/push", map[string]string{"token": "tok"}, &out); err != nil {
		t.Fatalf("expected PUT retry on EOF to succeed, got %v", err)
	}
	if !out.Available || !out.Enabled {
		t.Fatalf("unexpected decoded push settings: %+v", out)
	}
	mu.Lock()
	if len(putNonces) != 2 || putNonces[0] == "" || putNonces[1] == "" || putNonces[0] == putNonces[1] {
		mu.Unlock()
		t.Fatalf("expected 2 distinct PUT nonces across retry, got %v", putNonces)
	}
	mu.Unlock()

	out = PushSettings{}
	headers := http.Header{"Accept-Language": {"zh-Hans"}}
	if err := st.DoRawIdempotent(context.Background(), http.MethodPatch, st.SpacePath()+"/push", []byte(`{}`), headers, &out); err != nil {
		t.Fatalf("expected PATCH DoRawIdempotent retry on EOF to succeed, got %v", err)
	}
	mu.Lock()
	if len(patchNonces) != 2 || patchNonces[0] == patchNonces[1] || patchLang != "zh-Hans" {
		mu.Unlock()
		t.Fatalf("unexpected PATCH retry state: nonces=%v lang=%q", patchNonces, patchLang)
	}
	mu.Unlock()

	if err := st.Do(context.Background(), http.MethodPost, st.SpacePath()+"/push/test", nil, nil); err == nil {
		t.Fatal("expected non-idempotent POST EOF to fail without retry")
	}
	mu.Lock()
	if postHits != 1 {
		mu.Unlock()
		t.Fatalf("expected non-idempotent POST to hit server once, got %d", postHits)
	}
	mu.Unlock()
}
