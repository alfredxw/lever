package remote

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"lever/internal/model"
	p "lever/internal/remoteproto"
)

func TestPeerSecretsAccessControlAndEphemeralLifecycle(t *testing.T) {
	wsHost, wsActor, _ := setupPeerTestHost(t, p.AccessWorkspace)
	h, actor, _ := setupPeerTestHost(t, p.AccessAdmin)

	for _, host := range []*Host{wsHost, h} {
		host.App.SetOnePasswordRunnerForTest(func(_ context.Context, args []string, _ map[string]string) ([]byte, error) {
			if len(args) > 0 && args[0] == "--version" {
				return []byte("2.30.0\n"), nil
			}
			if len(args) >= 3 && args[0] == "read" && args[2] == "op://Team/API/key" {
				return []byte("sk-" + "peer-secret-987654321"), nil
			}
			return []byte(`{"email":"admin@example.com"}`), nil
		})
	}

	// Non-admin peers must not read/write host 1Password settings or resolve op:// refs.
	callPeer(t, wsHost, wsActor, http.MethodGet, "/peer/v1/settings/secrets", nil, http.StatusForbidden)
	callPeer(t, wsHost, wsActor, http.MethodPut, "/peer/v1/settings/secrets", model.SecretProvidersConfig{
		OnePassword: &model.OnePasswordProviderConfig{Enabled: true, Mode: "desktop"},
	}, http.StatusForbidden)
	callPeer(t, wsHost, wsActor, http.MethodPost, "/peer/v1/secrets/ephemeral", model.CreateEphemeralSecretInput{
		Source: "1password",
		Value:  "op://Team/API/key",
	}, http.StatusForbidden)

	// Non-admin peer CAN attach its own inline ephemeral secret.
	wsRaw := callPeer(t, wsHost, wsActor, http.MethodPost, "/peer/v1/secrets/ephemeral", model.CreateEphemeralSecretInput{
		Name:  "TEMP_TOKEN",
		Value: "ghp_" + "workspace_inline_secret_1234",
	}, http.StatusOK)
	var wsRef model.Reference
	if err := json.Unmarshal(wsRaw, &wsRef); err != nil {
		t.Fatalf("decode wsRef: %v", err)
	}
	if wsRef.Kind != "secret" || wsRef.Secret == nil || wsRef.Secret.Source != "inline" {
		t.Fatalf("unexpected wsRef: %+v", wsRef)
	}
	callPeer(t, wsHost, wsActor, http.MethodDelete, "/peer/v1/secrets/ephemeral/"+wsRef.ID, nil, http.StatusOK)

	// Admin peer can configure 1Password, test connectivity, and resolve op:// refs.
	savedRaw := callPeer(t, h, actor, http.MethodPut, "/peer/v1/settings/secrets", model.SecretProvidersConfig{
		OnePassword: &model.OnePasswordProviderConfig{Enabled: true, Mode: "desktop"},
	}, http.StatusOK)
	var saved model.SecretProvidersResponse
	if err := json.Unmarshal(savedRaw, &saved); err != nil {
		t.Fatalf("decode saved: %v", err)
	}
	if !saved.OnePassword.Ready || saved.Config.OnePassword == nil || !saved.Config.OnePassword.Enabled {
		t.Fatalf("expected enabled 1Password config: %+v", saved)
	}

	opRaw := callPeer(t, h, actor, http.MethodPost, "/peer/v1/secrets/ephemeral", model.CreateEphemeralSecretInput{
		Source: "1password",
		Value:  "op://Team/API/key",
	}, http.StatusOK)
	var opRef model.Reference
	if err := json.Unmarshal(opRaw, &opRef); err != nil {
		t.Fatalf("decode opRef: %v", err)
	}
	if opRef.Secret == nil || opRef.Secret.Source != "1password" || opRef.Secret.Hint != "op://Team/API/key" {
		t.Fatalf("unexpected opRef: %+v", opRef)
	}
}
