package cloudclient

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
			_ = json.NewEncoder(w).Encode(AuthResult{
				Account: Account{ID: "acc-a", Email: "apple-user@example.com"},
				Session: SessionTokens{SessionID: "s2", AccessToken: "at-a", RefreshToken: "rt-a"},
			})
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

	cli := &Client{BaseURL: srv.URL}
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
	if at, _ := cli.tokens(); at != "at-g" {
		t.Fatalf("expected tokens updated to at-g, got %q", at)
	}
	appleRes, err := cli.OAuthAppleNative(context.Background(), "idtok", "code", "nonce", "login")
	if err != nil || appleRes.Account.ID != "acc-a" {
		t.Fatalf("OAuthAppleNative: %+v err=%v", appleRes, err)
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
