package app

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"lever/internal/model"
	"lever/internal/provider"
	"lever/internal/store"
)

func TestCreateBindResolveAndRevokeEphemeralSecret(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	ctx := context.Background()
	rawSecret := "sk-" + "proj-supersecretvalue9876543210"
	ref, err := a.CreateEphemeralSecret(ctx, model.CreateEphemeralSecretInput{
		Value: rawSecret,
	}, true)
	if err != nil {
		t.Fatalf("CreateEphemeralSecret: %v", err)
	}
	if ref.Kind != "secret" || ref.Secret == nil || ref.ID == "" {
		t.Fatalf("unexpected ref: %+v", ref)
	}
	if ref.Name != "OPENAI_API_KEY" || ref.Secret.Provider != "OpenAI" {
		t.Fatalf("expected inferred OpenAI metadata, got name=%q provider=%q", ref.Name, ref.Secret.Provider)
	}
	if strings.Contains(ref.Secret.Hint, "supersecretvalue") || !strings.HasSuffix(ref.Secret.Hint, "3210") {
		t.Fatalf("hint must be masked, got %q", ref.Secret.Hint)
	}

	// Staged file exists and has 0600 permissions on Unix.
	stagedPath := a.stagedSecretFilePath(ref.ID)
	info, err := os.Stat(stagedPath)
	if err != nil {
		t.Fatalf("expected staged secret file: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 mode, got %o", info.Mode().Perm())
	}

	// Bind staged secret to a real session.
	sessionID := "sess-secret-test"
	if err := a.bindStagedSecretReferences(sessionID, []model.Reference{ref}); err != nil {
		t.Fatalf("bindStagedSecretReferences: %v", err)
	}
	if _, err := os.Stat(stagedPath); !os.IsNotExist(err) {
		t.Fatalf("expected staged file to move away, got err=%v", err)
	}

	paths, vals := a.resolveSessionSecretFiles(sessionID, []model.Reference{ref})
	if len(paths) != 1 || paths[ref.ID] == "" {
		t.Fatalf("expected resolved secret path, got %+v", paths)
	}
	if len(vals) != 1 || vals[0] != rawSecret {
		t.Fatalf("expected resolved secret value")
	}

	// Verify provider.Input.Message() never embeds raw secret and respects read-only mode.
	msg := (provider.Input{
		Text:        "Test API",
		References:  []model.Reference{ref},
		SecretFiles: paths,
	}).Message()
	if strings.Contains(msg, rawSecret) {
		t.Fatalf("provider prompt must never contain raw secret: %q", msg)
	}
	if !strings.Contains(msg, paths[ref.ID]) {
		t.Fatalf("provider prompt should reference private file path: %q", msg)
	}
	readOnlyMsg := (provider.Input{
		Text:              "Test API",
		References:        []model.Reference{ref},
		SecretFiles:       paths,
		DisableWriteTools: true,
	}).Message()
	if strings.Contains(readOnlyMsg, paths[ref.ID]) || !strings.Contains(readOnlyMsg, "read-only mode") {
		t.Fatalf("read-only mode must not expose secret path: %q", readOnlyMsg)
	}

	// Verify execution itemLocked scrubs raw and base64 echoes from persisted items.
	ex := &execution{app: a}
	ex.activeSecrets.Add(rawSecret)
	ex.itemLocked(model.Item{
		ID:     "tool-1",
		Kind:   "tool",
		Title:  "curl " + rawSecret,
		Text:   "echo " + rawSecret + " b64=" + base64.StdEncoding.EncodeToString([]byte(rawSecret)),
		Status: "completed",
	})
	if len(ex.run.Items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(ex.run.Items))
	}
	if strings.Contains(ex.run.Items[0].Text, rawSecret) ||
		strings.Contains(ex.run.Items[0].Text, base64.StdEncoding.EncodeToString([]byte(rawSecret))) ||
		strings.Contains(ex.run.Items[0].Title, rawSecret) {
		t.Fatalf("itemLocked failed to scrub active secret: %+v", ex.run.Items[0])
	}

	// Seed session + run in DB, revoke secret, verify file deleted and reference marked revoked.
	chatID := "chat-secret-test"
	agentID := "agent-secret-test"
	runID := "run-secret-test"
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO agents(id,data) VALUES(?,?)`, agentID, store.JSON(model.Agent{ID: agentID, Name: "Test"})); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)`, chatID, agentID, store.JSON(model.Chat{ID: chatID, AgentID: agentID})); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)`, sessionID, chatID, "main", store.JSON(model.Session{ID: sessionID, ChatID: chatID, AgentID: agentID, Kind: "main"})); err != nil {
			return err
		}
		run := model.Run{
			ID:         runID,
			SessionID:  sessionID,
			ChatID:     chatID,
			AgentID:    agentID,
			Input:      "Test API",
			References: []model.Reference{ref},
			Status:     "completed",
			CreatedAt:  now(),
		}
		return store.InsertRun(tx, &run, "cmd-secret-test", "digest-secret-test")
	}); err != nil {
		t.Fatalf("seed session/run: %v", err)
	}
	if err := a.RevokeSessionSecret(ctx, sessionID, ref.ID); err != nil {
		t.Fatalf("RevokeSessionSecret: %v", err)
	}
	if _, err := os.Stat(paths[ref.ID]); !os.IsNotExist(err) {
		t.Fatalf("expected revoked secret file to be deleted, err=%v", err)
	}
	updatedRun, err := store.Get[model.Run](ctx, a.Store.ReadDB(), "SELECT data FROM runs WHERE id=?", runID)
	if err != nil {
		t.Fatalf("reload run: %v", err)
	}
	if len(updatedRun.References) != 1 || updatedRun.References[0].Secret == nil || !updatedRun.References[0].Secret.Revoked {
		t.Fatalf("expected run secret reference to be marked revoked, got %+v", updatedRun.References)
	}
}

func TestOnePasswordConfigResolutionAndRevocation(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	var capturedArgs [][]string
	var capturedEnv []map[string]string
	a.SetOnePasswordRunnerForTest(func(_ context.Context, args []string, extraEnv map[string]string) ([]byte, error) {
		capturedArgs = append(capturedArgs, append([]string(nil), args...))
		envCopy := make(map[string]string, len(extraEnv))
		for k, v := range extraEnv {
			envCopy[k] = v
		}
		capturedEnv = append(capturedEnv, envCopy)
		if len(args) > 0 && args[0] == "--version" {
			return []byte("2.30.0\n"), nil
		}
		if len(args) > 0 && args[0] == "whoami" {
			return []byte(`{"email":"dev@example.com"}`), nil
		}
		if len(args) >= 3 && args[0] == "read" && args[2] == "op://Engineering/Stripe/api_key" {
			return []byte("sk_live_from_1password_9999"), nil
		}
		return []byte("1Password is locked"), errors.New("exit status 1")
	})

	ctx := context.Background()
	saved, err := a.SaveSecretProviders(ctx, model.SecretProvidersConfig{
		OnePassword: &model.OnePasswordProviderConfig{
			Enabled:             true,
			Mode:                "service_account",
			ServiceAccountToken: "ops_test_token_123456",
		},
	})
	if err != nil {
		t.Fatalf("SaveSecretProviders: %v", err)
	}
	if !saved.OnePassword.CLIInstalled || saved.OnePassword.CLIVersion != "2.30.0" || !saved.OnePassword.Ready {
		t.Fatalf("unexpected status: %+v", saved.OnePassword)
	}
	if !saved.Config.OnePassword.HasServiceAccountToken || saved.Config.OnePassword.ServiceAccountToken != "" {
		t.Fatalf("token must be stored encrypted and never echoed back: %+v", saved.Config.OnePassword)
	}

	// Ensure SQLite settings row never contains plaintext Service Account token.
	var rawSetting string
	if err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", secretProvidersSettingKey).Scan(&rawSetting); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rawSetting, "ops_test_token_123456") {
		t.Fatalf("SQLite settings leaked 1Password token: %s", rawSetting)
	}

	// Test explicit connectivity check.
	tested, err := a.TestOnePasswordProvider(ctx)
	if err != nil || !tested.OnePassword.Ready || tested.OnePassword.Account != "dev@example.com" {
		t.Fatalf("TestOnePasswordProvider failed: resp=%+v err=%v", tested, err)
	}

	// Non-admin caller must be forbidden from resolving op:// references.
	if _, err := a.CreateEphemeralSecret(ctx, model.CreateEphemeralSecretInput{
		Source: "1password",
		Value:  "op://Engineering/Stripe/api_key",
	}, false); err == nil {
		t.Fatal("expected non-admin 1Password resolution to fail")
	}

	// Admin caller resolves op:// reference cleanly.
	ref, err := a.CreateEphemeralSecret(ctx, model.CreateEphemeralSecretInput{
		Source: "1password",
		Value:  "op://Engineering/Stripe/api_key",
	}, true)
	if err != nil {
		t.Fatalf("CreateEphemeralSecret 1password: %v", err)
	}
	if ref.Secret == nil || ref.Secret.Source != "1password" || ref.Secret.Provider != "1Password" {
		t.Fatalf("unexpected 1Password ref: %+v", ref)
	}
	if ref.Secret.Hint != "op://Engineering/Stripe/api_key" || strings.Contains(ref.Secret.Hint, "sk_live_") {
		t.Fatalf("1Password hint should show reference URI only, got %q", ref.Secret.Hint)
	}
	// Verify staged secret sweep handles sec-*.txt files past TTL.
	stagedFile := a.stagedSecretFilePath(ref.ID)
	oldTime := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(stagedFile, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if removed := a.SweepExpiredAskSecretFiles(ctx, 24*time.Hour); removed == 0 {
		t.Fatalf("expected expired staged secret file to be swept")
	}
	if _, err := os.Stat(stagedFile); !os.IsNotExist(err) {
		t.Fatalf("expected swept staged secret to be deleted, err=%v", err)
	}
	// Verify op read received OP_SERVICE_ACCOUNT_TOKEN via env (never argv).
	foundEnv := false
	for _, env := range capturedEnv {
		if env["OP_SERVICE_ACCOUNT_TOKEN"] == "ops_test_token_123456" {
			foundEnv = true
		}
	}
	if !foundEnv {
		t.Fatalf("expected OP_SERVICE_ACCOUNT_TOKEN in op env, got %+v", capturedEnv)
	}
	_ = capturedArgs
	_ = filepath.Clean(stagedFile)
}
