package cloudclient

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestConcurrent401RefreshSerialized(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	var refreshCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/refresh":
			var in struct {
				RefreshToken string `json:"refreshToken"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			if in.RefreshToken != "refresh-v1" || refreshCalls.Add(1) > 1 {
				http.Error(w, `{"error":"refresh token already rotated"}`, http.StatusUnauthorized)
				return
			}
			// Simulate network latency so concurrent callers pile up on refreshMu.
			time.Sleep(40 * time.Millisecond)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"account": Account{ID: "acc-1", Email: "alice@example.com"},
				"session": SessionTokens{
					AccessToken:      "access-v2",
					RefreshToken:     "refresh-v2",
					AccessExpiresAt:  time.Now().Add(time.Hour),
					RefreshExpiresAt: time.Now().Add(24 * time.Hour),
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/me":
			if r.Header.Get("Authorization") != "Bearer access-v2" {
				http.Error(w, `{"error":"expired access token"}`, http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"account":      Account{ID: "acc-1", Email: "alice@example.com"},
				"entitlements": Entitlements{AccountID: "acc-1", Plan: "pro"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	var callbackCount atomic.Int32
	cli := &Client{
		BaseURL:      srv.URL,
		DeviceID:     "dev-1",
		DevicePriv:   priv,
		AccessToken:  "access-v1",
		RefreshToken: "refresh-v1",
		OnTokensRefreshed: func(_ Account, toks SessionTokens) {
			if toks.AccessToken == "access-v2" && toks.RefreshToken == "refresh-v2" {
				callbackCount.Add(1)
			}
		},
	}

	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			acc, _, err := cli.Me(context.Background())
			if err != nil {
				errs <- err
				return
			}
			if acc.ID != "acc-1" {
				errs <- &APIError{Status: 500, Message: "unexpected account id"}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Me failed after serialized refresh: %v", err)
	}
	if got := refreshCalls.Load(); got != 1 {
		t.Fatalf("expected exactly 1 /v1/auth/refresh call across %d concurrent 401s, got %d", workers, got)
	}
	if got := callbackCount.Load(); got != 1 {
		t.Fatalf("expected OnTokensRefreshed once, got %d", got)
	}
}

func TestOAuthClientAndPKCE(t *testing.T) {
	verifier, challenge, err := NewPKCE()
	if err != nil || len(verifier) < 32 || len(challenge) < 32 {
		t.Fatalf("NewPKCE failed: v=%q c=%q err=%v", verifier, challenge, err)
	}

	var pollCalls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/auth/providers":
			_ = json.NewEncoder(w).Encode(AuthProvidersResult{
				EmailOTP: true,
				OAuth: []AuthProviderInfo{
					{ID: "google", Name: "Google", WebFlow: true},
					{ID: "github", Name: "GitHub", WebFlow: true},
					{ID: "apple", Name: "Apple", WebFlow: true, NativeIOS: true},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/oauth/google/start":
			var in OAuthStartInput
			_ = json.NewDecoder(r.Body).Decode(&in)
			if in.CodeChallenge != challenge || in.HandoffMode != "poll" {
				http.Error(w, `{"error":"invalid start payload"}`, http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(OAuthStartResult{
				LoginID:     "login-1",
				Provider:    "google",
				AuthURL:     "https://accounts.google.com/o/oauth2/v2/auth?state=s1",
				HandoffMode: "poll",
				PollSecret:  "ps-1",
				ExpiresAt:   time.Now().Add(5 * time.Minute),
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/oauth/poll":
			pollCalls++
			if pollCalls == 1 {
				_ = json.NewEncoder(w).Encode(OAuthCompletionResult{Status: "pending"})
				return
			}
			_ = json.NewEncoder(w).Encode(OAuthCompletionResult{
				Status:   "completed",
				Intent:   "login",
				Provider: "google",
				Account:  &Account{ID: "acc-g", Email: "g@example.com"},
				Session:  &SessionTokens{SessionID: "s1", AccessToken: "at-g", RefreshToken: "rt-g"},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/oauth/apple/native":
			var in map[string]string
			_ = json.NewDecoder(r.Body).Decode(&in)
			switch in["intent"] {
			case "login":
				if r.Header.Get("Authorization") != "" || r.Header.Get("X-Lever-Signature") != "" {
					http.Error(w, `{"error":"login must not send auth or pop"}`, http.StatusBadRequest)
					return
				}
				if in["displayName"] == "" {
					http.Error(w, `{"error":"expected displayName on login"}`, http.StatusBadRequest)
					return
				}
				_ = json.NewEncoder(w).Encode(OAuthCompletionResult{
					Account: &Account{ID: "acc-a", Email: "apple-user@example.com", DisplayName: in["displayName"]},
					Session: &SessionTokens{SessionID: "s2", AccessToken: "at-a", RefreshToken: "rt-a"},
				})
			case "link":
				if r.Header.Get("Authorization") != "Bearer at-a" || r.Header.Get("X-Lever-Device-ID") != "dev-ios-1" || r.Header.Get("X-Lever-Signature") == "" {
					http.Error(w, `{"error":"link requires bearer and pop"}`, http.StatusUnauthorized)
					return
				}
				if in["displayName"] != "" {
					http.Error(w, `{"error":"link must not send displayName"}`, http.StatusBadRequest)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok":       true,
					"intent":   "link",
					"provider": "apple",
					"email":    "apple-linked@example.com",
				})
			case "reauth":
				if r.Header.Get("Authorization") != "Bearer at-a" || r.Header.Get("X-Lever-Signature") != "" {
					http.Error(w, `{"error":"reauth requires bearer without pop"}`, http.StatusUnauthorized)
					return
				}
				if in["displayName"] != "" {
					http.Error(w, `{"error":"reauth must not send displayName"}`, http.StatusBadRequest)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok":               true,
					"intent":           "reauth",
					"provider":         "apple",
					"freshPrimaryAuth": true,
				})
			default:
				http.Error(w, `{"error":"unexpected intent"}`, http.StatusBadRequest)
			}
		case r.Method == http.MethodGet && r.URL.Path == "/v1/auth/identities":
			if r.Header.Get("Authorization") != "Bearer at-a" {
				http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"identities": []AuthIdentity{{Provider: "apple", Email: "apple-user@example.com"}},
			})
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/auth/identities/github":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cli := &Client{BaseURL: srv.URL, DeviceID: "dev-ios-1", DevicePriv: priv}
	provs, err := cli.AuthProviders(context.Background())
	if err != nil || !provs.EmailOTP || len(provs.OAuth) != 3 {
		t.Fatalf("AuthProviders: %+v err=%v", provs, err)
	}
	started, err := cli.OAuthStart(context.Background(), "google", OAuthStartInput{
		ClientType:    "desktop",
		HandoffMode:   "poll",
		CodeChallenge: challenge,
	})
	if err != nil || started.LoginID != "login-1" {
		t.Fatalf("OAuthStart: %+v err=%v", started, err)
	}
	p1, err := cli.OAuthPoll(context.Background(), started.LoginID, started.PollSecret, verifier)
	if err != nil || p1.Status != "pending" {
		t.Fatalf("OAuthPoll(1): %+v err=%v", p1, err)
	}
	p2, err := cli.OAuthPoll(context.Background(), started.LoginID, started.PollSecret, verifier)
	if err != nil || p2.Status != "completed" || p2.Account == nil || p2.Account.ID != "acc-g" {
		t.Fatalf("OAuthPoll(2): %+v err=%v", p2, err)
	}
	// Login methods must never implicitly mutate client tokens in place.
	if at, rt := cli.tokens(); at != "" || rt != "" {
		t.Fatalf("expected OAuthPoll not to mutate client tokens, got at=%q rt=%q", at, rt)
	}

	// Login with DisplayName="link" must keep DisplayName and Intent cleanly separated.
	appleRes, err := cli.OAuthAppleNative(context.Background(), AppleNativeOAuthInput{
		IDToken:           "idtok",
		AuthorizationCode: "code",
		RawNonce:          "nonce",
		DisplayName:       "link",
		Intent:            "login",
	})
	if err != nil || appleRes.Account == nil || appleRes.Account.ID != "acc-a" || appleRes.Account.DisplayName != "link" {
		t.Fatalf("OAuthAppleNative(login): %+v err=%v", appleRes, err)
	}
	if at, rt := cli.tokens(); at != "" || rt != "" {
		t.Fatalf("expected OAuthAppleNative(login) not to mutate client tokens, got at=%q rt=%q", at, rt)
	}
	if _, err := cli.OAuthAppleNative(context.Background(), AppleNativeOAuthInput{IDToken: "idtok", RawNonce: "nonce", Intent: "bogus"}); err == nil {
		t.Fatal("expected invalid Apple OAuth intent to be rejected")
	}

	cli.SetTokens(appleRes.Session.AccessToken, appleRes.Session.RefreshToken)
	linkRes, err := cli.OAuthAppleNative(context.Background(), AppleNativeOAuthInput{
		IDToken:           "idtok",
		AuthorizationCode: "code",
		RawNonce:          "nonce",
		DisplayName:       "ignored-on-link",
		Intent:            "link",
	})
	if err != nil || !linkRes.OK || linkRes.Intent != "link" || linkRes.Email != "apple-linked@example.com" {
		t.Fatalf("OAuthAppleNative(link): %+v err=%v", linkRes, err)
	}
	reauthRes, err := cli.OAuthAppleNative(context.Background(), AppleNativeOAuthInput{
		IDToken:           "idtok",
		AuthorizationCode: "code",
		RawNonce:          "nonce",
		DisplayName:       "ignored-on-reauth",
		Intent:            "reauth",
	})
	if err != nil || !reauthRes.OK || reauthRes.Intent != "reauth" || !reauthRes.FreshPrimaryAuth {
		t.Fatalf("OAuthAppleNative(reauth): %+v err=%v", reauthRes, err)
	}
	if at, _ := cli.tokens(); at != "at-a" {
		t.Fatalf("expected tokens preserved as at-a, got %q", at)
	}
	ids, err := cli.ListIdentities(context.Background())
	if err != nil || len(ids) != 1 || ids[0].Provider != "apple" {
		t.Fatalf("ListIdentities: %+v err=%v", ids, err)
	}
	if err := cli.UnlinkIdentity(context.Background(), "github"); err != nil {
		t.Fatalf("UnlinkIdentity: %v", err)
	}
}

func TestAccountProfileEmailChangeReauthAndSessions(t *testing.T) {
	var seenUA string
	var reauthDone bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenUA = r.Header.Get("User-Agent")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/me":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"account": Account{
					ID:          "acc-1",
					Email:       "alice@example.com",
					DisplayName: "Alice",
					Avatar:      &AccountAvatar{Kind: "emoji", Color: "amber", Value: "⚡"},
				},
				"entitlements": Entitlements{AccountID: "acc-1", Plan: "pro"},
				"session": MeSessionMeta{
					ID:               "sess-1",
					DeviceID:         "dev-1",
					Ephemeral:        false,
					FreshPrimaryAuth: reauthDone,
				},
			})
		case r.Method == http.MethodPatch && r.URL.Path == "/v1/me":
			var raw map[string]any
			_ = json.NewDecoder(r.Body).Decode(&raw)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"account": Account{
					ID:          "acc-1",
					Email:       "alice@example.com",
					DisplayName: "Alice Lin",
					Avatar:      &AccountAvatar{Kind: "monogram", Color: "blue"},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/account/email/start":
			if !reauthDone {
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code":  "reauth_required",
					"error": "recent sign-in verification is required",
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"challengeId": "ch-1", "expiresIn": 600})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/reauth/email/start":
			_ = json.NewEncoder(w).Encode(map[string]any{"challengeId": "rch-1", "email": "alice@example.com", "expiresIn": 600})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/reauth/email/verify":
			reauthDone = true
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "freshPrimaryAuth": true})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/account/email/confirm":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"account": Account{ID: "acc-1", Email: "new@example.com", DisplayName: "Alice Lin"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/auth/sessions":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"sessions": []SessionInfo{
					{ID: "sess-1", Current: true, DeviceName: "MacBook Pro", DevicePlatform: "darwin", DeviceRole: "workstation"},
					{ID: "sess-2", Current: false, DeviceName: "iPhone", DevicePlatform: "ios", DeviceRole: "controller"},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/sessions/revoke-others":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "revoked": 1})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cli := &Client{
		BaseURL:     srv.URL,
		AccessToken: "at-1",
		UserAgent:   "Lever-Desktop/1 (darwin)",
	}
	acc, ent, sess, err := cli.MeFull(context.Background())
	if err != nil {
		t.Fatalf("MeFull: %v", err)
	}
	if seenUA != "Lever-Desktop/1 (darwin)" {
		t.Fatalf("expected custom User-Agent, got %q", seenUA)
	}
	if acc.DisplayName != "Alice" || acc.Avatar == nil || acc.Avatar.Value != "⚡" || ent.Plan != "pro" || sess == nil || sess.FreshPrimaryAuth {
		t.Fatalf("unexpected MeFull result: acc=%+v ent=%+v sess=%+v", acc, ent, sess)
	}

	name := "Alice Lin"
	updated, err := cli.UpdateProfile(context.Background(), &name, true, &AccountAvatar{Kind: "monogram", Color: "blue"})
	if err != nil || updated.DisplayName != "Alice Lin" || updated.Avatar == nil || updated.Avatar.Color != "blue" {
		t.Fatalf("UpdateProfile: %+v err=%v", updated, err)
	}

	// Expect reauth_required before reauth.
	if _, _, err := cli.StartEmailChange(context.Background(), "new@example.com"); !IsReauthRequired(err) {
		t.Fatalf("expected IsReauthRequired, got %v", err)
	}
	if cid, email, exp, err := cli.ReauthEmailStart(context.Background()); err != nil || cid != "rch-1" || email != "alice@example.com" || exp != 600 {
		t.Fatalf("ReauthEmailStart: cid=%q email=%q exp=%d err=%v", cid, email, exp, err)
	}
	if err := cli.ReauthEmailVerify(context.Background(), "123456"); err != nil {
		t.Fatalf("ReauthEmailVerify: %v", err)
	}
	if cid, exp, err := cli.StartEmailChange(context.Background(), "new@example.com"); err != nil || cid != "ch-1" || exp != 600 {
		t.Fatalf("StartEmailChange after reauth: cid=%q exp=%d err=%v", cid, exp, err)
	}
	confirmed, err := cli.ConfirmEmailChange(context.Background(), "new@example.com", "654321")
	if err != nil || confirmed.Email != "new@example.com" {
		t.Fatalf("ConfirmEmailChange: %+v err=%v", confirmed, err)
	}
	sessions, err := cli.ListSessions(context.Background())
	if err != nil || len(sessions) != 2 || sessions[0].DeviceName != "MacBook Pro" {
		t.Fatalf("ListSessions: %+v err=%v", sessions, err)
	}
	revoked, err := cli.RevokeOtherSessions(context.Background())
	if err != nil || revoked != 1 {
		t.Fatalf("RevokeOtherSessions: revoked=%d err=%v", revoked, err)
	}
}

func TestVerifyEndorsementChainEnforcesUniqueRootWhenUnpinned(t *testing.T) {
	now := time.Now().UTC()
	rootPub, rootPriv, _ := ed25519.GenerateKey(rand.Reader)
	rogueRootPub, _, _ := ed25519.GenerateKey(rand.Reader)
	childPub, _, _ := ed25519.GenerateKey(rand.Reader)

	accountID := "acc-unique-root"
	childSig := ed25519.Sign(rootPriv, EndorsementMessage(accountID, "dev-child", childPub, "workstation", 0))

	singleRootDevices := []Device{
		{ID: "dev-root", AccountID: accountID, Role: "workstation", PublicKey: rootPub, IsRoot: true},
		{ID: "dev-child", AccountID: accountID, Role: "workstation", PublicKey: childPub, EndorsedBy: "dev-root", EndorsementSig: childSig},
	}

	// Single active root without pin -> both devices verified.
	got := VerifyEndorsementChain(accountID, singleRootDevices, nil, now)
	if len(got) != 2 {
		t.Fatalf("expected 2 verified devices with unique unpinned root, got %d", len(got))
	}

	// Multi-root injection without pin -> MUST return empty map.
	multiRootDevices := append([]Device(nil), singleRootDevices...)
	multiRootDevices = append(multiRootDevices, Device{
		ID: "dev-rogue-root", AccountID: accountID, Role: "workstation", PublicKey: rogueRootPub, IsRoot: true,
	})
	if gotMulti := VerifyEndorsementChain(accountID, multiRootDevices, nil, now); len(gotMulti) != 0 {
		t.Fatalf("expected 0 verified devices on unpinned multi-root injection, got %d", len(gotMulti))
	}

	// Zero active roots without pin -> MUST return empty map.
	revokedAt := now.Add(-time.Minute)
	noRootDevices := []Device{
		{ID: "dev-root", AccountID: accountID, Role: "workstation", PublicKey: rootPub, IsRoot: true, RevokedAt: &revokedAt},
		{ID: "dev-child", AccountID: accountID, Role: "workstation", PublicKey: childPub, EndorsedBy: "dev-root", EndorsementSig: childSig},
	}
	if gotZero := VerifyEndorsementChain(accountID, noRootDevices, nil, now); len(gotZero) != 0 {
		t.Fatalf("expected 0 verified devices with zero active roots, got %d", len(gotZero))
	}

	// Malformed non-empty pin -> MUST fail closed.
	if gotMalformed := VerifyEndorsementChain(accountID, singleRootDevices, []byte("short-pin"), now); len(gotMalformed) != 0 {
		t.Fatalf("expected 0 verified devices for malformed pin, got %d", len(gotMalformed))
	}

	// With valid pin, only devices anchored to pinnedRootPub verify (rogue root excluded).
	gotPinned := VerifyEndorsementChain(accountID, multiRootDevices, rootPub, now)
	if len(gotPinned) != 2 || gotPinned["dev-rogue-root"].ID != "" {
		t.Fatalf("expected only pinned root subtree verified, got %+v", gotPinned)
	}
}

func TestValidateControlPlaneURLAndSanitizeAPIError(t *testing.T) {
	valid := map[string]string{
		"https://api.lever.wang":         "https://api.lever.wang",
		"https://api.lever.wang/":        "https://api.lever.wang",
		"https://api.lever.wang:8443":    "https://api.lever.wang:8443",
		"http://127.0.0.1:8080":          "http://127.0.0.1:8080",
		"http://localhost:8080/":         "http://localhost:8080",
		"http://[::1]:8080":              "http://[::1]:8080",
	}
	for in, want := range valid {
		got, err := ValidateControlPlaneURL(in)
		if err != nil || got != want {
			t.Fatalf("ValidateControlPlaneURL(%q) = (%q, %v), want (%q, nil)", in, got, err, want)
		}
	}
	invalid := []string{
		"",
		"https://:8443",
		"http://:8080",
		"http://api.lever.wang",
		"http://127.0.0.1.evil.com",
		"https://api.lever.wang/injected/path",
		"https://api.lever.wang?foo=bar",
		"https://api.lever.wang#frag",
		"https://user:pass@api.example.com",
		"javascript:alert(1)",
		"ftp://api.lever.wang",
	}
	for _, in := range invalid {
		if got, err := ValidateControlPlaneURL(in); err == nil {
			t.Fatalf("ValidateControlPlaneURL(%q) unexpectedly succeeded: %q", in, got)
		}
	}

	// Non-JSON huge multiline error body must be truncated <= 256 bytes and single-line sanitized.
	hugeHTML := "<html>\r\n<body>\t" + strings.Repeat("ERROR-DATA-", 80) + "\x00\x1b[31m</body></html>"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(hugeHTML))
	}))
	defer srv.Close()

	cli := &Client{BaseURL: srv.URL}
	_, err := cli.AuthProviders(context.Background())
	apiErr, ok := err.(*APIError)
	if !ok {
		t.Fatalf("expected *APIError, got %T: %v", err, err)
	}
	if len(apiErr.Message) > 256 {
		t.Fatalf("expected sanitized error message <= 256 bytes, got %d: %q", len(apiErr.Message), apiErr.Message)
	}
	if strings.ContainsAny(apiErr.Message, "\r\n\t\x00\x1b") {
		t.Fatalf("sanitized error message still contains control chars: %q", apiErr.Message)
	}
	if !strings.HasSuffix(apiErr.Message, "...") {
		t.Fatalf("expected truncated error message to end with ..., got %q", apiErr.Message)
	}
}
