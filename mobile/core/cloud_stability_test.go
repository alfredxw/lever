package main

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

func TestPatchMobileCloudConfigPreservesConcurrentlyRotatedTokens(t *testing.T) {
	c := newCore()
	initial := mobileCloudConfig{
		Enabled:         true,
		ControlPlaneURL: defaultMobileCloudOrigin,
		AccountID:       "acc-1",
		AccessToken:     "access-v1",
		RefreshToken:    "refresh-v1",
		Registered:      true,
		Endorsed:        false,
	}
	if err := c.saveMobileCloudConfig(initial); err != nil {
		t.Fatalf("save initial config: %v", err)
	}

	// Simulate OnTokensRefreshed rotating tokens while a status/sync call is in flight.
	rotated := initial
	rotated.AccessToken = "access-v2"
	rotated.RefreshToken = "refresh-v2"
	rotated.AccessExpiresAt = time.Now().Add(24 * time.Hour)
	if err := c.saveMobileCloudConfig(rotated); err != nil {
		t.Fatalf("save rotated config: %v", err)
	}

	// Now patch only Endorsed/IsRoot (as /native/cloud/status and syncMobileCloudHosts do).
	updated, err := c.patchMobileCloudConfig(func(cur *mobileCloudConfig) bool {
		cur.Endorsed = true
		cur.IsRoot = true
		return true
	})
	if err != nil {
		t.Fatalf("patchMobileCloudConfig: %v", err)
	}
	if updated.AccessToken != "access-v2" || updated.RefreshToken != "refresh-v2" {
		t.Fatalf("rotated tokens were clobbered: got access=%q refresh=%q", updated.AccessToken, updated.RefreshToken)
	}
	if !updated.Endorsed || !updated.IsRoot {
		t.Fatalf("expected Endorsed=true, IsRoot=true; got %+v", updated)
	}
}

func TestMobileCloudStatusCachedReturnsImmediately(t *testing.T) {
	c := newCore()
	cfg := mobileCloudConfig{
		Enabled:         true,
		ControlPlaneURL: "https://127.0.0.1:1", // unreachable on purpose
		AccountID:       "acc-cached",
		Email:           "user@example.com",
		DisplayName:     "Alice",
		AccessToken:     "access-ok",
		RefreshToken:    "refresh-ok",
		Registered:      true,
		Endorsed:        true,
	}
	if err := c.saveMobileCloudConfig(cfg); err != nil {
		t.Fatal(err)
	}
	c.saveMobileCloudStatusCache(mobileCloudStatusCache{
		AccountID: "acc-cached",
		Devices: []mobileCloudDeviceView{
			{VerifiedEndorsed: true, Current: true},
		},
	})

	raw, handled, err := c.handleRelayCloudRequest(1, http.MethodGet, "/native/cloud/status?cached=1&scope=summary", "")
	if !handled || err != nil {
		t.Fatalf("cached status handled=%v err=%v", handled, err)
	}
	var got struct {
		SignedIn    bool                    `json:"signedIn"`
		Cached      bool                    `json:"cached"`
		Email       string                  `json:"email"`
		DisplayName string                  `json:"displayName"`
		Devices     []mobileCloudDeviceView `json:"devices"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if !got.SignedIn || !got.Cached || got.Email != "user@example.com" || len(got.Devices) != 1 {
		t.Fatalf("unexpected cached cloud status: %+v", got)
	}
}
