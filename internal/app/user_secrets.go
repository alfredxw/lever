package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"lever/internal/device"
	"lever/internal/model"
	"lever/internal/secretstore"
	"lever/internal/store"
)

const (
	secretProvidersSettingKey  = "secret_providers"
	secretNamespaceProviders   = "secret_providers"
	opServiceAccountSecretKey  = "onepassword_service_account_token"
	opConnectTokenSecretKey    = "onepassword_connect_token"
	ephemeralSecretPrefix      = "sec-"
	ephemeralSecretSuffix      = ".txt"
	ephemeralSecretMetaSuffix  = ".meta"
	stagedSecretsSessionDir    = "_staged"
	stagedSecretFileTTL        = time.Hour
	maxEphemeralSecretBytes    = 64 << 10
	maxEphemeralSecretNameRune = 80
	maxOnePasswordRefBytes     = 1024
	maxOnePasswordAccountRunes = 160
	onePasswordReadTimeout     = 15 * time.Second
	onePasswordTestTimeout     = 10 * time.Second
	onePasswordVersionTimeout  = 4 * time.Second
)

var (
	ephemeralSecretIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{8,80}$`)
	onePasswordRefPattern    = regexp.MustCompile(`^op://[^/\r\n\x00]+/[^/\r\n\x00]+(?:/[^/\r\n\x00]+)+$`)
)

// opCommandRunner abstracts invoking the 1Password CLI (`op`) so unit tests
// can exercise desktop, service-account, connect, and locked-vault flows hermetically.
type opCommandRunner func(ctx context.Context, args []string, extraEnv map[string]string) ([]byte, error)

type stagedSecretMeta struct {
	ChatID    string `json:"chatId,omitempty"`
	Source    string `json:"source,omitempty"`
	ExpiresAt string `json:"expiresAt,omitempty"`
}

func (a *App) SetOnePasswordRunnerForTest(fn opCommandRunner) {
	a.mu.Lock()
	a.opRunner = fn
	a.mu.Unlock()
}

func (a *App) runOPCommand(ctx context.Context, args []string, extraEnv map[string]string) ([]byte, error) {
	a.mu.Lock()
	runner := a.opRunner
	a.mu.Unlock()
	if runner != nil {
		return runner(ctx, args, extraEnv)
	}
	bin, err := findOPBinary()
	if err != nil {
		return nil, err
	}
	cmd := device.Command(bin, args...)
	baseEnv := device.StripControlPlaneEnv(device.Environment())
	if len(extraEnv) > 0 {
		baseEnv = mergeEnvSlice(baseEnv, extraEnv)
	}
	cmd.Env = baseEnv
	return device.OutputCommand(ctx, cmd)
}

func findOPBinary() (string, error) {
	if p, err := exec.LookPath("op"); err == nil && p != "" {
		return p, nil
	}
	for _, entry := range device.Environment() {
		k, v, ok := strings.Cut(entry, "=")
		if !ok || !strings.EqualFold(k, "PATH") {
			continue
		}
		for _, dir := range filepath.SplitList(v) {
			if dir == "" {
				continue
			}
			for _, name := range []string{"op", "op.exe"} {
				cand := filepath.Join(dir, name)
				if info, err := os.Stat(cand); err == nil && !info.IsDir() {
					return cand, nil
				}
			}
		}
	}
	return "", exec.ErrNotFound
}

// IsOnePasswordRef reports whether raw looks like a 1Password secret reference URI (`op://...`).
func IsOnePasswordRef(raw string) bool {
	return onePasswordRefPattern.MatchString(strings.TrimSpace(raw))
}

func validateOnePasswordRef(raw string) (string, error) {
	ref := strings.TrimSpace(raw)
	if len(ref) == 0 || len(ref) > maxOnePasswordRefBytes || strings.ContainsAny(ref, "\r\n\x00") {
		return "", invalid("Invalid 1Password reference")
	}
	if !onePasswordRefPattern.MatchString(ref) {
		return "", invalid("1Password reference must use op://vault/item/field format")
	}
	return ref, nil
}

func normalizeOnePasswordMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "service_account":
		return "service_account"
	case "connect":
		return "connect"
	default:
		return "desktop"
	}
}

func (a *App) loadSecretProvidersConfig(ctx context.Context) (model.SecretProvidersConfig, error) {
	var raw string
	err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", secretProvidersSettingKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return model.SecretProvidersConfig{
			OnePassword: &model.OnePasswordProviderConfig{
				Enabled: false,
				Mode:    "desktop",
			},
		}, nil
	}
	if err != nil {
		return model.SecretProvidersConfig{}, err
	}
	var cfg model.SecretProvidersConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return model.SecretProvidersConfig{
			OnePassword: &model.OnePasswordProviderConfig{
				Enabled: false,
				Mode:    "desktop",
			},
		}, nil
	}
	if cfg.OnePassword == nil {
		cfg.OnePassword = &model.OnePasswordProviderConfig{Mode: "desktop"}
	}
	cfg.OnePassword.Mode = normalizeOnePasswordMode(cfg.OnePassword.Mode)
	cfg.OnePassword.ServiceAccountToken = ""
	cfg.OnePassword.ConnectToken = ""
	cfg.OnePassword.ClearServiceAccountToken = false
	cfg.OnePassword.ClearConnectToken = false
	if a.Store != nil && a.Store.Secrets != nil {
		if tok, ok, err := a.Store.Secrets.Get(secretNamespaceProviders, opServiceAccountSecretKey); err == nil && ok && len(tok) > 0 {
			cfg.OnePassword.HasServiceAccountToken = true
			clear(tok)
		}
		if tok, ok, err := a.Store.Secrets.Get(secretNamespaceProviders, opConnectTokenSecretKey); err == nil && ok && len(tok) > 0 {
			cfg.OnePassword.HasConnectToken = true
			clear(tok)
		}
	}
	return cfg, nil
}

func (a *App) onePasswordVersionStatus(ctx context.Context) (installed bool, version string) {
	vctx, cancel := context.WithTimeout(ctx, onePasswordVersionTimeout)
	defer cancel()
	out, err := a.runOPCommand(vctx, []string{"--version"}, nil)
	if err != nil {
		return false, ""
	}
	return true, strings.TrimSpace(string(out))
}

func (a *App) onePasswordEnvAndArgs(cfg *model.OnePasswordProviderConfig) (extraEnv map[string]string, baseArgs []string, err error) {
	if cfg == nil {
		return nil, nil, invalid("1Password provider is not configured")
	}
	mode := normalizeOnePasswordMode(cfg.Mode)
	switch mode {
	case "service_account":
		if a.Store == nil || a.Store.Secrets == nil {
			return nil, nil, invalid("Secret store is unavailable")
		}
		raw, ok, gerr := a.Store.Secrets.Get(secretNamespaceProviders, opServiceAccountSecretKey)
		if gerr != nil {
			return nil, nil, gerr
		}
		if !ok || len(raw) == 0 {
			return nil, nil, invalid("1Password Service Account token is not configured")
		}
		token := string(raw)
		clear(raw)
		return map[string]string{"OP_SERVICE_ACCOUNT_TOKEN": token}, nil, nil
	case "connect":
		if strings.TrimSpace(cfg.ConnectHost) == "" {
			return nil, nil, invalid("1Password Connect host is required")
		}
		if a.Store == nil || a.Store.Secrets == nil {
			return nil, nil, invalid("Secret store is unavailable")
		}
		raw, ok, gerr := a.Store.Secrets.Get(secretNamespaceProviders, opConnectTokenSecretKey)
		if gerr != nil {
			return nil, nil, gerr
		}
		if !ok || len(raw) == 0 {
			return nil, nil, invalid("1Password Connect token is not configured")
		}
		token := string(raw)
		clear(raw)
		return map[string]string{
			"OP_CONNECT_HOST":  strings.TrimSpace(cfg.ConnectHost),
			"OP_CONNECT_TOKEN": token,
		}, nil, nil
	default:
		if acct := strings.TrimSpace(cfg.Account); acct != "" {
			return nil, []string{"--account", acct}, nil
		}
		return nil, nil, nil
	}
}

func isOnePasswordLockedError(msg string) bool {
	lower := strings.ToLower(msg)
	return strings.Contains(lower, "locked") ||
		strings.Contains(lower, "not currently signed in") ||
		strings.Contains(lower, "please sign in") ||
		strings.Contains(lower, "biometric") ||
		strings.Contains(lower, "app integration") ||
		strings.Contains(lower, "authorization")
}

// SecretProviders returns saved secret provider metadata plus a non-interactive
// CLI installation check (never triggering desktop biometric popups).
func (a *App) SecretProviders(ctx context.Context) (model.SecretProvidersResponse, error) {
	cfg, err := a.loadSecretProvidersConfig(ctx)
	if err != nil {
		return model.SecretProvidersResponse{}, err
	}
	installed, version := a.onePasswordVersionStatus(ctx)
	status := model.OnePasswordProviderStatus{
		CLIInstalled: installed,
		CLIVersion:   version,
	}
	op := cfg.OnePassword
	if op != nil {
		status.Account = op.Account
		if !installed {
			status.Message = "1Password CLI (`op`) was not found on this host."
		} else if op.Enabled {
			switch op.Mode {
			case "service_account":
				status.Ready = op.HasServiceAccountToken
				if !op.HasServiceAccountToken {
					status.Message = "Add a 1Password Service Account token to use op:// references."
				}
			case "connect":
				status.Ready = op.ConnectHost != "" && op.HasConnectToken
				if !status.Ready {
					status.Message = "Configure Connect host and token to use op:// references."
				}
			default:
				status.Ready = true
			}
		}
	}
	return model.SecretProvidersResponse{
		Config:      cfg,
		OnePassword: status,
	}, nil
}

// SaveSecretProviders validates and persists secret provider settings, storing
// tokens encrypted inside internal/secretstore instead of SQLite.
func (a *App) SaveSecretProviders(ctx context.Context, input model.SecretProvidersConfig) (model.SecretProvidersResponse, error) {
	existing, err := a.loadSecretProvidersConfig(ctx)
	if err != nil {
		return model.SecretProvidersResponse{}, err
	}
	opIn := input.OnePassword
	if opIn == nil {
		opIn = &model.OnePasswordProviderConfig{Enabled: false, Mode: "desktop"}
	}
	mode := normalizeOnePasswordMode(opIn.Mode)
	account := strings.TrimSpace(opIn.Account)
	if utf8.RuneCountInString(account) > maxOnePasswordAccountRunes || strings.ContainsAny(account, "\r\n\x00") || strings.HasPrefix(account, "-") {
		return model.SecretProvidersResponse{}, invalid("Invalid 1Password account identifier")
	}
	connectHost := strings.TrimSpace(opIn.ConnectHost)
	if connectHost != "" {
		parsed, perr := url.Parse(connectHost)
		if perr != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil {
			return model.SecretProvidersResponse{}, invalid("1Password Connect host must be a valid http or https URL")
		}
		connectHost = strings.TrimRight(connectHost, "/")
	}

	if a.Store != nil && a.Store.Secrets != nil {
		if opIn.ClearServiceAccountToken {
			if err := a.Store.Secrets.Delete(secretNamespaceProviders, opServiceAccountSecretKey); err != nil {
				return model.SecretProvidersResponse{}, err
			}
		} else if tok := strings.TrimSpace(opIn.ServiceAccountToken); tok != "" {
			if len(tok) > maxEphemeralSecretBytes || strings.ContainsAny(tok, "\r\n\x00") {
				return model.SecretProvidersResponse{}, invalid("Invalid Service Account token")
			}
			raw := []byte(tok)
			err := a.Store.Secrets.Set(secretNamespaceProviders, opServiceAccountSecretKey, raw)
			clear(raw)
			if err != nil {
				return model.SecretProvidersResponse{}, err
			}
		}
		if opIn.ClearConnectToken {
			if err := a.Store.Secrets.Delete(secretNamespaceProviders, opConnectTokenSecretKey); err != nil {
				return model.SecretProvidersResponse{}, err
			}
		} else if tok := strings.TrimSpace(opIn.ConnectToken); tok != "" {
			if len(tok) > maxEphemeralSecretBytes || strings.ContainsAny(tok, "\r\n\x00") {
				return model.SecretProvidersResponse{}, invalid("Invalid Connect token")
			}
			raw := []byte(tok)
			err := a.Store.Secrets.Set(secretNamespaceProviders, opConnectTokenSecretKey, raw)
			clear(raw)
			if err != nil {
				return model.SecretProvidersResponse{}, err
			}
		}
	}

	_ = existing
	stored := model.SecretProvidersConfig{
		OnePassword: &model.OnePasswordProviderConfig{
			Enabled:     opIn.Enabled,
			Mode:        mode,
			Account:     account,
			ConnectHost: connectHost,
		},
	}
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO settings(key,value) VALUES(?,?)
ON CONFLICT(key) DO UPDATE SET value=excluded.value`, secretProvidersSettingKey, store.JSON(stored)); err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "secret-providers-settings"})
	}); err != nil {
		return model.SecretProvidersResponse{}, err
	}
	return a.SecretProviders(ctx)
}

// TestOnePasswordProvider explicitly verifies 1Password CLI connectivity/unlock
// state on user request (never invoked automatically in background polling).
func (a *App) TestOnePasswordProvider(ctx context.Context) (model.SecretProvidersResponse, error) {
	resp, err := a.SecretProviders(ctx)
	if err != nil {
		return model.SecretProvidersResponse{}, err
	}
	if !resp.OnePassword.CLIInstalled {
		return resp, nil
	}
	op := resp.Config.OnePassword
	extraEnv, baseArgs, err := a.onePasswordEnvAndArgs(op)
	if err != nil {
		resp.OnePassword.Ready = false
		resp.OnePassword.Message = err.Error()
		return resp, nil
	}
	tctx, cancel := context.WithTimeout(ctx, onePasswordTestTimeout)
	defer cancel()

	// `op whoami` verifies desktop/service-account auth; Connect uses `op vault list`.
	var args []string
	if op != nil && op.Mode == "connect" {
		args = append(baseArgs, "vault", "list", "--format=json")
	} else {
		args = append(baseArgs, "whoami", "--format=json")
	}
	out, runErr := a.runOPCommand(tctx, args, extraEnv)
	if runErr != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = runErr.Error()
		}
		resp.OnePassword.Ready = false
		resp.OnePassword.Locked = isOnePasswordLockedError(msg)
		if resp.OnePassword.Locked {
			resp.OnePassword.Message = "1Password is locked or not signed in on this host. Unlock it and click Refresh."
		} else {
			resp.OnePassword.Message = truncateRunes(msg, 240)
		}
		return resp, nil
	}
	resp.OnePassword.Ready = true
	resp.OnePassword.Locked = false
	if op != nil && op.Mode != "connect" {
		var who struct {
			Email   string `json:"email"`
			URL     string `json:"url"`
			UserID  string `json:"user_uuid"`
			Account string `json:"account_uuid"`
		}
		if json.Unmarshal(out, &who) == nil {
			if who.Email != "" {
				resp.OnePassword.Account = who.Email
			} else if who.URL != "" {
				resp.OnePassword.Account = who.URL
			}
		}
	}
	resp.OnePassword.Message = "Connected to 1Password."
	return resp, nil
}

func (a *App) resolveOnePasswordRef(ctx context.Context, rawRef string) (string, error) {
	ref, err := validateOnePasswordRef(rawRef)
	if err != nil {
		return "", err
	}
	cfg, err := a.loadSecretProvidersConfig(ctx)
	if err != nil {
		return "", err
	}
	if cfg.OnePassword == nil || !cfg.OnePassword.Enabled {
		return "", invalid("Enable 1Password in Settings → Secrets before using op:// references")
	}
	extraEnv, baseArgs, err := a.onePasswordEnvAndArgs(cfg.OnePassword)
	if err != nil {
		return "", err
	}
	rctx, cancel := context.WithTimeout(ctx, onePasswordReadTimeout)
	defer cancel()
	args := append(baseArgs, "read", "--no-newline", ref)
	out, runErr := a.runOPCommand(rctx, args, extraEnv)
	if runErr != nil {
		msg := strings.TrimSpace(string(out))
		if errors.Is(runErr, exec.ErrNotFound) {
			return "", invalid("1Password CLI (`op`) is not installed on this host")
		}
		if isOnePasswordLockedError(msg) {
			return "", conflict("1Password is locked on this host. Unlock 1Password and try again.")
		}
		if msg != "" {
			return "", invalid("1Password could not read reference: " + truncateRunes(msg, 200))
		}
		return "", invalid("1Password could not read reference")
	}
	if len(out) > maxEphemeralSecretBytes {
		clear(out)
		return "", invalid("Resolved secret exceeds the 64 KiB limit")
	}
	val := string(out)
	clear(out)
	if strings.TrimSpace(val) == "" {
		return "", invalid("1Password reference resolved to an empty value")
	}
	return val, nil
}

type inferredSecretMeta struct {
	Name     string
	Provider string
}

func inferSecretMeta(value string) inferredSecretMeta {
	trimmed := strings.TrimSpace(value)
	switch {
	case strings.HasPrefix(trimmed, "-----BEGIN ") && strings.Contains(trimmed, "PRIVATE KEY-----"):
		return inferredSecretMeta{Name: "PRIVATE_KEY", Provider: "Private Key"}
	case strings.HasPrefix(trimmed, "sk-ant-"):
		return inferredSecretMeta{Name: "ANTHROPIC_API_KEY", Provider: "Anthropic"}
	case strings.HasPrefix(trimmed, "sk-or-v1-"):
		return inferredSecretMeta{Name: "OPENROUTER_API_KEY", Provider: "OpenRouter"}
	case strings.HasPrefix(trimmed, "sk-proj-") || strings.HasPrefix(trimmed, "sk-"):
		return inferredSecretMeta{Name: "OPENAI_API_KEY", Provider: "OpenAI"}
	case strings.HasPrefix(trimmed, "ghp_") || strings.HasPrefix(trimmed, "gho_") || strings.HasPrefix(trimmed, "ghu_") || strings.HasPrefix(trimmed, "ghs_") || strings.HasPrefix(trimmed, "ghr_") || strings.HasPrefix(trimmed, "github_pat_"):
		return inferredSecretMeta{Name: "GITHUB_TOKEN", Provider: "GitHub"}
	case strings.HasPrefix(trimmed, "glpat-"):
		return inferredSecretMeta{Name: "GITLAB_TOKEN", Provider: "GitLab"}
	case strings.HasPrefix(trimmed, "xoxb-") || strings.HasPrefix(trimmed, "xoxp-") || strings.HasPrefix(trimmed, "xoxa-") || strings.HasPrefix(trimmed, "xoxr-") || strings.HasPrefix(trimmed, "xoxs-"):
		return inferredSecretMeta{Name: "SLACK_TOKEN", Provider: "Slack"}
	case strings.HasPrefix(trimmed, "AKIA") && len(trimmed) == 20:
		return inferredSecretMeta{Name: "AWS_ACCESS_KEY_ID", Provider: "AWS"}
	case strings.HasPrefix(trimmed, "AIza"):
		return inferredSecretMeta{Name: "GOOGLE_API_KEY", Provider: "Google"}
	case strings.HasPrefix(trimmed, "sk_live_") || strings.HasPrefix(trimmed, "sk_test_") || strings.HasPrefix(trimmed, "rk_live_") || strings.HasPrefix(trimmed, "rk_test_"):
		return inferredSecretMeta{Name: "STRIPE_API_KEY", Provider: "Stripe"}
	default:
		return inferredSecretMeta{Name: "SECRET", Provider: ""}
	}
}

func maskSecretHint(value string) string {
	trimmed := strings.TrimSpace(value)
	if strings.HasPrefix(trimmed, "-----BEGIN ") {
		return "PEM ••••"
	}
	if len(trimmed) < 12 {
		return "••••"
	}
	tail := trimmed[len(trimmed)-4:]
	// Show only known non-sensitive prefixes (e.g. sk-, ghp_, glpat-) + tail 4 chars.
	for _, prefix := range []string{"sk-ant-", "sk-proj-", "sk-or-v1-", "sk_", "rk_", "sk-", "github_pat_", "ghp_", "gho_", "ghu_", "ghs_", "ghr_", "glpat-", "xoxb-", "xoxp-", "AKIA", "AIza"} {
		if strings.HasPrefix(trimmed, prefix) && len(trimmed) > len(prefix)+6 {
			return prefix + "…" + tail
		}
	}
	return "••••" + tail
}

func deriveNameFromOnePasswordRef(ref string) string {
	parts := strings.Split(strings.TrimPrefix(ref, "op://"), "/")
	if len(parts) == 0 {
		return "1PASSWORD_SECRET"
	}
	label := parts[len(parts)-1]
	if len(parts) >= 2 && (strings.EqualFold(label, "credential") || strings.EqualFold(label, "password") || strings.EqualFold(label, "token") || strings.EqualFold(label, "secret")) {
		label = parts[len(parts)-2] + "_" + label
	}
	var b strings.Builder
	for _, r := range strings.ToUpper(label) {
		switch {
		case (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
		default:
			if b.Len() > 0 && b.String()[b.Len()-1] != '_' {
				b.WriteByte('_')
			}
		}
		if b.Len() >= 48 {
			break
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return "1PASSWORD_SECRET"
	}
	return out
}

func sanitizeSecretName(raw, fallback string) string {
	name := strings.TrimSpace(raw)
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == '\r' || r == '\n' {
			return -1
		}
		return r
	}, name)
	if name == "" {
		name = fallback
	}
	if name == "" {
		name = "SECRET"
	}
	return truncateRunes(name, maxEphemeralSecretNameRune)
}

func (a *App) sessionSecretFilePath(sessionID, secretID string) string {
	return filepath.Join(a.Store.Dir, "sessions", sessionID, "secrets", ephemeralSecretPrefix+secretID+ephemeralSecretSuffix)
}

func (a *App) stagedSecretFilePath(secretID string) string {
	return filepath.Join(a.Store.Dir, "sessions", stagedSecretsSessionDir, "secrets", ephemeralSecretPrefix+secretID+ephemeralSecretSuffix)
}

func (a *App) stagedSecretMetaPath(secretID string) string {
	return filepath.Join(a.Store.Dir, "sessions", stagedSecretsSessionDir, "secrets", ephemeralSecretPrefix+secretID+ephemeralSecretMetaSuffix)
}

// CreateEphemeralSecret writes an inline secret or freshly resolved 1Password
// reference into an owner-only 0600 file (24h TTL) and returns a non-secret
// Reference suitable for attaching to a message.
// allowOnePassword must be true only for local operators and AccessAdmin peers.
func (a *App) CreateEphemeralSecret(ctx context.Context, input model.CreateEphemeralSecretInput, allowOnePassword bool) (model.Reference, error) {
	if a == nil || a.Store == nil || a.Store.Dir == "" {
		return model.Reference{}, conflict("Backend is unavailable")
	}
	rawValue := input.Value
	if strings.TrimSpace(rawValue) == "" {
		return model.Reference{}, invalid("Secret value is required")
	}
	if len(rawValue) > maxEphemeralSecretBytes || strings.ContainsRune(rawValue, 0) {
		return model.Reference{}, invalid("Secret value must be valid text up to 64 KiB")
	}

	sessionID := strings.TrimSpace(input.SessionID)
	chatID := strings.TrimSpace(input.ChatID)
	if sessionID != "" {
		session, err := store.Get[model.Session](ctx, a.Store.ReadDB(), "SELECT data FROM sessions WHERE id=?", sessionID)
		if err != nil {
			return model.Reference{}, err
		}
		if chatID != "" && session.ChatID != chatID {
			return model.Reference{}, invalid("Session does not belong to this Chat")
		}
		chatID = session.ChatID
	} else if chatID != "" {
		if _, err := store.Get[model.Chat](ctx, a.Store.ReadDB(), "SELECT data FROM chats WHERE id=?", chatID); err != nil {
			return model.Reference{}, err
		}
	}

	source := strings.ToLower(strings.TrimSpace(input.Source))
	if source == "" {
		if IsOnePasswordRef(rawValue) {
			source = "1password"
		} else {
			source = "inline"
		}
	}
	if source != "inline" && source != "1password" {
		return model.Reference{}, invalid("Secret source must be inline or 1password")
	}

	var (
		resolvedValue string
		hint          string
		providerLabel string
		defaultName   string
	)
	if source == "1password" {
		if !allowOnePassword {
			return model.Reference{}, &Error{Status: http.StatusForbidden, Message: "1Password references require administrator access on this host"}
		}
		refURI, err := validateOnePasswordRef(rawValue)
		if err != nil {
			return model.Reference{}, err
		}
		val, err := a.resolveOnePasswordRef(ctx, refURI)
		if err != nil {
			return model.Reference{}, err
		}
		resolvedValue = val
		hint = truncateRunes(refURI, 120)
		providerLabel = "1Password"
		defaultName = deriveNameFromOnePasswordRef(refURI)
	} else {
		resolvedValue = rawValue
		inferred := inferSecretMeta(rawValue)
		hint = maskSecretHint(rawValue)
		providerLabel = inferred.Provider
		defaultName = inferred.Name
	}

	secretID := ID()
	expiresAt := time.Now().UTC().Add(askSecretFileTTL).Format(time.RFC3339)
	name := sanitizeSecretName(input.Name, defaultName)

	data := []byte(resolvedValue)
	defer clear(data)

	if sessionID != "" {
		if err := secretstore.WritePrivateFileExclusive(a.sessionSecretFilePath(sessionID, secretID), data); err != nil {
			return model.Reference{}, err
		}
	} else {
		if err := secretstore.WritePrivateFileExclusive(a.stagedSecretFilePath(secretID), data); err != nil {
			return model.Reference{}, err
		}
		metaBytes, err := json.Marshal(stagedSecretMeta{
			ChatID:    chatID,
			Source:    source,
			ExpiresAt: expiresAt,
		})
		if err == nil {
			_ = secretstore.WritePrivateFileExclusive(a.stagedSecretMetaPath(secretID), metaBytes)
		}
	}

	return model.Reference{
		Kind: "secret",
		ID:   secretID,
		Name: name,
		Secret: &model.SecretReference{
			ID:        secretID,
			Source:    source,
			Hint:      hint,
			Provider:  providerLabel,
			ExpiresAt: expiresAt,
		},
	}, nil
}

func (a *App) validateSecretReference(ref model.Reference, session model.Session, allowMissing bool) error {
	if ref.Secret == nil || !ephemeralSecretIDPattern.MatchString(ref.ID) || ref.Secret.ID != ref.ID {
		return invalid("Invalid secret reference")
	}
	if ref.Secret.Source != "" && ref.Secret.Source != "inline" && ref.Secret.Source != "1password" {
		return invalid("Invalid secret source")
	}
	if len(ref.Secret.Hint) > 256 || len(ref.Secret.Provider) > 64 || strings.ContainsAny(ref.Secret.Hint, "\r\n\x00") {
		return invalid("Invalid secret metadata")
	}
	if ref.Secret.Revoked {
		if allowMissing {
			return nil
		}
		return invalid("Referenced secret has been revoked")
	}
	if info, err := os.Stat(a.sessionSecretFilePath(session.ID, ref.ID)); err == nil && info.Mode().IsRegular() {
		return nil
	}
	if info, err := os.Stat(a.stagedSecretFilePath(ref.ID)); err == nil && info.Mode().IsRegular() {
		raw, err := os.ReadFile(a.stagedSecretMetaPath(ref.ID))
		if err == nil {
			var meta stagedSecretMeta
			if json.Unmarshal(raw, &meta) == nil && meta.ChatID != "" && session.ChatID != "" && meta.ChatID != session.ChatID {
				return invalid("Secret belongs to another Chat")
			}
		}
		return nil
	}
	if allowMissing {
		return nil
	}
	return invalid("Referenced secret has expired or is unavailable. Re-attach it to send.")
}

func (a *App) bindStagedSecretReferences(sessionID string, references []model.Reference) error {
	if sessionID == "" || len(references) == 0 {
		return nil
	}
	for _, ref := range references {
		if ref.Kind != "secret" || !ephemeralSecretIDPattern.MatchString(ref.ID) {
			continue
		}
		dst := a.sessionSecretFilePath(sessionID, ref.ID)
		if info, err := os.Stat(dst); err == nil && info.Mode().IsRegular() {
			continue
		}
		src := a.stagedSecretFilePath(ref.ID)
		if _, err := os.Stat(src); err != nil {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return err
		}
		_ = secretstore.HardenDir(filepath.Dir(dst))
		if err := os.Rename(src, dst); err != nil {
			return err
		}
		_ = os.Remove(a.stagedSecretMetaPath(ref.ID))
		removeDirIfEmpty(filepath.Dir(src))
	}
	return nil
}

func (a *App) resolveSessionSecretFiles(sessionID string, references []model.Reference) (paths map[string]string, values []string) {
	if a == nil || a.Store == nil || sessionID == "" || len(references) == 0 {
		return nil, nil
	}
	for _, ref := range references {
		if ref.Kind != "secret" || ref.Secret == nil || ref.Secret.Revoked || !ephemeralSecretIDPattern.MatchString(ref.ID) {
			continue
		}
		p := a.sessionSecretFilePath(sessionID, ref.ID)
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if paths == nil {
			paths = make(map[string]string)
		}
		paths[ref.ID] = p
		if len(data) > 0 {
			values = append(values, string(data))
			clear(data)
		}
	}
	return paths, values
}

// RevokeSessionSecret deletes the temporary 0600 secret file and marks matching
// secret references in the session's runs as revoked.
func (a *App) RevokeSessionSecret(ctx context.Context, sessionID, secretID string) error {
	sessionID = strings.TrimSpace(sessionID)
	secretID = strings.TrimSpace(secretID)
	if sessionID == "" || !ephemeralSecretIDPattern.MatchString(secretID) {
		return invalid("Invalid secret identifier")
	}
	session, err := store.Get[model.Session](ctx, a.Store.ReadDB(), "SELECT data FROM sessions WHERE id=?", sessionID)
	if err != nil {
		return err
	}
	removeSecretFileSecurely(a.sessionSecretFilePath(session.ID, secretID))
	removeDirIfEmpty(filepath.Dir(a.sessionSecretFilePath(session.ID, secretID)))

	// Update in-memory active runs first so subsequent flushes preserve
	// Revoked=true, then re-read and update SQLite runs inside Store.Write
	// without holding a.mu/ex.mu across the transaction (preserving ex.mu -> Store.Write).
	a.mu.Lock()
	for _, ex := range a.active {
		if ex == nil {
			continue
		}
		ex.mu.Lock()
		if ex.session.ID == session.ID {
			for i := range ex.run.References {
				if ex.run.References[i].Kind == "secret" && ex.run.References[i].ID == secretID && ex.run.References[i].Secret != nil {
					ex.run.References[i].Secret.Revoked = true
				}
			}
		}
		ex.mu.Unlock()
	}
	a.mu.Unlock()

	return a.Store.Write(ctx, func(tx *sql.Tx) error {
		runs, err := store.List[model.Run](ctx, tx, "SELECT data FROM runs WHERE session_id=?", session.ID)
		if err != nil {
			return err
		}
		for _, r := range runs {
			changed := false
			for i := range r.References {
				if r.References[i].Kind == "secret" && r.References[i].ID == secretID && r.References[i].Secret != nil && !r.References[i].Secret.Revoked {
					r.References[i].Secret.Revoked = true
					changed = true
				}
			}
			if !changed {
				continue
			}
			if err := store.SaveRun(tx, r); err != nil {
				return err
			}
		}
		return nil
	})
}

// RevokeStagedSecret removes an unsent staged secret file if a client aborts send.
func (a *App) RevokeStagedSecret(secretID string) error {
	secretID = strings.TrimSpace(secretID)
	if !ephemeralSecretIDPattern.MatchString(secretID) {
		return invalid("Invalid secret identifier")
	}
	removeSecretFileSecurely(a.stagedSecretFilePath(secretID))
	_ = os.Remove(a.stagedSecretMetaPath(secretID))
	removeDirIfEmpty(filepath.Dir(a.stagedSecretFilePath(secretID)))
	return nil
}

func removeSecretFileSecurely(path string) {
	if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Size() > 0 && info.Size() <= maxEphemeralSecretBytes {
		if f, err := os.OpenFile(path, os.O_WRONLY, 0o600); err == nil {
			zeros := make([]byte, info.Size())
			_, _ = f.WriteAt(zeros, 0)
			_ = f.Close()
		}
	}
	_ = os.Remove(path)
}

// isRemoteOriginAdmin checks whether a remote peer origin holds AccessAdmin.
func (a *App) isRemoteOriginAdmin(ctx context.Context, origin *remoteOrigin) bool {
	if origin == nil {
		return true
	}
	if a == nil || a.Store == nil {
		return false
	}
	var level string
	err := a.Store.ReadDB().QueryRowContext(
		ctx,
		"SELECT COALESCE(level,'') FROM remote_access WHERE hub=? AND space=?",
		origin.scope.HubID, origin.scope.SpaceID,
	).Scan(&level)
	if err != nil {
		return false
	}
	return level == "admin"
}

func hasSecretReferences(refs []model.Reference) bool {
	return slices.ContainsFunc(refs, func(r model.Reference) bool { return r.Kind == "secret" })
}
