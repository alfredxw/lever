package remote

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"

	"lever/internal/cloudclient"
	"lever/internal/pushclient"
	p "lever/internal/remoteproto"
)

func (m *relayCloudManager) canDeliverCloudPush(ctx context.Context) bool {
	cfg := m.loadCloudConfig(ctx)
	return cfg.Enabled && cfg.AccessToken != "" && cfg.Registered && cfg.Endorsed
}

func (m *relayCloudManager) deliverCloudBlindPush(ctx context.Context, targetDeviceID, locale string, env p.PushEnvelope) error {
	cfg := m.loadCloudConfig(ctx)
	if !cfg.Enabled || cfg.AccessToken == "" || !cfg.Registered {
		return errors.New("lever cloud push is not configured")
	}
	cli, err := m.cloudClientFor(ctx, cfg)
	if err != nil {
		return err
	}
	_, err = cli.DeliverBlindPush(ctx, targetDeviceID, locale, env)
	var apiErr *cloudclient.APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusGone {
		return pushclient.ErrInvalidPushToken
	}
	return err
}

func (h *Host) manageRelayCloud(ctx context.Context, in Management) (any, error) {
	if h.relayCloud == nil {
		return nil, errors.New("relay/cloud manager not initialized")
	}
	m := h.relayCloud
	cin := CloudManageInput{}
	if in.Cloud != nil {
		cin = *in.Cloud
	}

	switch in.Action {
	case "relay_status":
		return m.RelayStatus(ctx), nil

	case "relay_save":
		if in.Relay == nil {
			return nil, errors.New("relay configuration is required")
		}
		cfg := *in.Relay
		if cfg.Secret == "" {
			// Preserve existing secret when updating endpoint/quicPort/tlsPin without re-entering secret.
			existing := m.loadRelayConfig(ctx)
			cfg.Secret = existing.Secret
		}
		if err := m.saveRelayConfig(ctx, cfg); err != nil {
			return nil, err
		}
		return m.RelayStatus(ctx), nil

	case "relay_disconnect":
		cfg := m.loadRelayConfig(ctx)
		cfg.Enabled = false
		if err := m.saveRelayConfig(ctx, cfg); err != nil {
			return nil, err
		}
		return m.RelayStatus(ctx), nil

	case "relay_pair":
		if cin.TargetDeviceID == "" || len(cin.TargetHostPub) != ed25519.PublicKeySize || strings.TrimSpace(cin.Code) == "" {
			return nil, errors.New("targetDeviceId, targetHostPub, and code are required for standalone relay pairing")
		}
		return m.PairViaStandaloneRelay(ctx, cin.TargetDeviceID, ed25519.PublicKey(cin.TargetHostPub), cin.Code, cin.DeviceName)

	case "cloud_status":
		return m.CloudStatus(ctx), nil

	case "cloud_providers":
		cfg := m.loadCloudConfig(ctx)
		if strings.TrimSpace(cin.ControlPlaneURL) != "" {
			cfg.ControlPlaneURL = strings.TrimRight(strings.TrimSpace(cin.ControlPlaneURL), "/")
		}
		cli, err := m.cloudClientFor(ctx, cfg)
		if err != nil {
			return nil, err
		}
		res, err := cli.AuthProviders(ctx)
		if err != nil {
			return nil, err
		}
		return res, nil

	case "cloud_oauth_start":
		provider := strings.ToLower(strings.TrimSpace(cin.Provider))
		if provider == "" {
			return nil, errors.New("provider is required")
		}
		intent := strings.ToLower(strings.TrimSpace(cin.Intent))
		if intent == "" {
			intent = "login"
		}
		cfg := m.loadCloudConfig(ctx)
		if intent == "link" {
			if cfg.AccessToken == "" || cfg.AccountID == "" {
				return nil, errors.New("sign in to Lever Cloud first")
			}
		} else if strings.TrimSpace(cin.ControlPlaneURL) != "" {
			cfg.ControlPlaneURL = strings.TrimRight(strings.TrimSpace(cin.ControlPlaneURL), "/")
			if err := m.saveCloudConfig(ctx, cfg); err != nil {
				return nil, err
			}
		}
		cli, err := m.cloudClientFor(ctx, cfg)
		if err != nil {
			return nil, err
		}
		verifier, challenge, err := cloudclient.NewPKCE()
		if err != nil {
			return nil, err
		}
		clientType := strings.ToLower(strings.TrimSpace(cin.ClientType))
		if clientType == "" {
			clientType = "desktop"
		}
		started, err := cli.OAuthStart(ctx, provider, cloudclient.OAuthStartInput{
			ClientType:    clientType,
			HandoffMode:   "poll",
			CodeChallenge: challenge,
			Intent:        intent,
		})
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"loginId":         started.LoginID,
			"provider":        started.Provider,
			"authUrl":         started.AuthURL,
			"pollSecret":      started.PollSecret,
			"codeVerifier":    verifier,
			"intent":          intent,
			"expiresAt":       started.ExpiresAt,
			"controlPlaneUrl": cfg.ControlPlaneURL,
		}, nil

	case "cloud_oauth_poll":
		loginID := strings.TrimSpace(cin.LoginID)
		pollSecret := strings.TrimSpace(cin.PollSecret)
		if loginID == "" || pollSecret == "" {
			return nil, errors.New("loginId and pollSecret are required")
		}
		cfg := m.loadCloudConfig(ctx)
		if strings.TrimSpace(cin.ControlPlaneURL) != "" {
			cfg.ControlPlaneURL = strings.TrimRight(strings.TrimSpace(cin.ControlPlaneURL), "/")
		}
		cli, err := m.cloudClientFor(ctx, cfg)
		if err != nil {
			return nil, err
		}
		polled, err := cli.OAuthPoll(ctx, loginID, pollSecret, cin.CodeVerifier)
		if err != nil {
			return nil, err
		}
		if polled.Status != "completed" {
			return polled, nil
		}
		if polled.Intent == "link" {
			return map[string]any{
				"status":   "completed",
				"intent":   "link",
				"provider": polled.Provider,
				"email":    polled.Email,
				"cloud":    m.CloudStatus(ctx),
			}, nil
		}
		if polled.Account == nil || polled.Session == nil {
			return nil, errors.New("oauth response missing account or session")
		}
		authRes := cloudclient.AuthResult{
			Account: *polled.Account,
			Session: *polled.Session,
		}
		if polled.Entitlements != nil {
			authRes.Entitlements = *polled.Entitlements
		}
		out, err := m.completeCloudSignIn(ctx, cfg, cli, cin, authRes)
		if err != nil {
			return nil, err
		}
		resp := map[string]any{
			"status":       "completed",
			"intent":       "login",
			"provider":     polled.Provider,
			"cloud":        out["status"],
			"entitlements": out["entitlements"],
			"devices":      out["devices"],
		}
		if rk, ok := out["recoveryKey"]; ok {
			resp["recoveryKey"] = rk
		}
		return resp, nil

	case "cloud_identities":
		cfg := m.loadCloudConfig(ctx)
		if cfg.AccessToken == "" {
			return nil, errors.New("sign in to Lever Cloud first")
		}
		cli, err := m.cloudClientFor(ctx, cfg)
		if err != nil {
			return nil, err
		}
		ids, err := cli.ListIdentities(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"identities": ids}, nil

	case "cloud_unlink_identity":
		provider := strings.ToLower(strings.TrimSpace(cin.Provider))
		if provider == "" {
			return nil, errors.New("provider is required")
		}
		cfg := m.loadCloudConfig(ctx)
		if cfg.AccessToken == "" {
			return nil, errors.New("sign in to Lever Cloud first")
		}
		cli, err := m.cloudClientFor(ctx, cfg)
		if err != nil {
			return nil, err
		}
		if err := cli.UnlinkIdentity(ctx, provider); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "status": m.CloudStatus(ctx)}, nil

	case "cloud_email_start":
		email := strings.TrimSpace(cin.Email)
		if email == "" {
			return nil, errors.New("email is required")
		}
		cfg := m.loadCloudConfig(ctx)
		if strings.TrimSpace(cin.ControlPlaneURL) != "" {
			cfg.ControlPlaneURL = strings.TrimRight(strings.TrimSpace(cin.ControlPlaneURL), "/")
		}
		if err := m.saveCloudConfig(ctx, cfg); err != nil {
			return nil, err
		}
		cli, err := m.cloudClientFor(ctx, cfg)
		if err != nil {
			return nil, err
		}
		cid, exp, err := cli.EmailStart(ctx, email)
		if err != nil {
			return nil, err
		}
		return map[string]any{"challengeId": cid, "expiresIn": exp, "email": email, "controlPlaneUrl": cfg.ControlPlaneURL}, nil

	case "cloud_email_verify":
		email := strings.TrimSpace(cin.Email)
		code := strings.TrimSpace(cin.Code)
		if email == "" || code == "" {
			return nil, errors.New("email and verification code are required")
		}
		cfg := m.loadCloudConfig(ctx)
		if strings.TrimSpace(cin.ControlPlaneURL) != "" {
			cfg.ControlPlaneURL = strings.TrimRight(strings.TrimSpace(cin.ControlPlaneURL), "/")
		}
		cli, err := m.cloudClientFor(ctx, cfg)
		if err != nil {
			return nil, err
		}
		authRes, err := cli.EmailVerify(ctx, email, code)
		if err != nil {
			return nil, err
		}
		return m.completeCloudSignIn(ctx, cfg, cli, cin, authRes)

	case "cloud_register":
		cfg := m.loadCloudConfig(ctx)
		if cfg.AccessToken == "" || cfg.AccountID == "" {
			return nil, errors.New("sign in to Lever Cloud first")
		}
		cli, err := m.cloudClientFor(ctx, cfg)
		if err != nil {
			return nil, err
		}
		name := strings.TrimSpace(cin.DeviceName)
		if name == "" {
			name, _ = os.Hostname()
		}
		if name == "" {
			name = "Lever"
		}
		role := strings.TrimSpace(cin.Role)
		if role == "" {
			role = "workstation"
		}
		reg, err := cli.RegisterDevice(ctx, cfg.AccountID, name, runtime.GOOS, role, cfg.CustomRelayURL)
		if err != nil {
			return nil, err
		}
		cfg.Registered = true
		cfg.IsRoot = reg.Device.IsRoot
		cfg.Endorsed = reg.Endorsed
		if reg.Device.IsRoot {
			cfg.PinnedRootPub = append([]byte(nil), reg.Device.PublicKey...)
		}
		if err := m.saveCloudConfig(ctx, cfg); err != nil {
			return nil, err
		}
		return reg, nil

	case "cloud_recover_root":
		cfg := m.loadCloudConfig(ctx)
		if cfg.AccessToken == "" || cfg.AccountID == "" {
			return nil, errors.New("sign in to Lever Cloud first")
		}
		if strings.TrimSpace(cin.RecoveryKey) == "" {
			return nil, errors.New("recoveryKey is required")
		}
		cli, err := m.cloudClientFor(ctx, cfg)
		if err != nil {
			return nil, err
		}
		name := strings.TrimSpace(cin.DeviceName)
		if name == "" {
			name, _ = os.Hostname()
		}
		if name == "" {
			name = "Lever"
		}
		role := strings.TrimSpace(cin.Role)
		if role == "" {
			role = "workstation"
		}
		reg, err := cli.RecoverRoot(ctx, cfg.AccountID, cin.RecoveryKey, name, runtime.GOOS, role, cfg.CustomRelayURL)
		if err != nil {
			return nil, err
		}
		cfg.Registered = true
		cfg.IsRoot = true
		cfg.Endorsed = true
		cfg.PinnedRootPub = append([]byte(nil), reg.Device.PublicKey...)
		if err := m.saveCloudConfig(ctx, cfg); err != nil {
			return nil, err
		}
		return reg, nil

	case "cloud_devices", "cloud_sync":
		views, err := m.SyncCloudDevices(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"devices": views, "status": m.CloudStatus(ctx)}, nil

	case "cloud_endorse":
		targetID := strings.TrimSpace(cin.TargetDeviceID)
		if targetID == "" {
			targetID = strings.TrimSpace(in.ID)
		}
		if targetID == "" {
			return nil, errors.New("targetDeviceId is required")
		}
		cfg := m.loadCloudConfig(ctx)
		if cfg.AccessToken == "" || cfg.AccountID == "" {
			return nil, errors.New("sign in to Lever Cloud first")
		}
		cli, err := m.cloudClientFor(ctx, cfg)
		if err != nil {
			return nil, err
		}
		listed, err := cli.ListDevices(ctx)
		if err != nil {
			return nil, err
		}
		var target *cloudclient.Device
		for i := range listed.Devices {
			if listed.Devices[i].ID == targetID {
				target = &listed.Devices[i]
				break
			}
		}
		if target == nil {
			return nil, errors.New("target device not found in Lever Cloud account")
		}
		exp := cin.ExpiresAt
		if target.Platform == "web_ephemeral" && exp == 0 {
			exp = time.Now().UTC().Add(7 * 24 * time.Hour).Unix()
		}
		endorsed, err := cli.EndorseDevice(ctx, cfg.AccountID, *target, exp)
		if err != nil {
			return nil, err
		}
		views, _ := m.SyncCloudDevices(ctx)
		return map[string]any{"device": endorsed, "devices": views}, nil

	case "cloud_revoke_device":
		targetID := strings.TrimSpace(cin.TargetDeviceID)
		if targetID == "" {
			targetID = strings.TrimSpace(in.ID)
		}
		if targetID == "" {
			return nil, errors.New("deviceId is required")
		}
		cfg := m.loadCloudConfig(ctx)
		if cfg.AccessToken == "" {
			return nil, errors.New("sign in to Lever Cloud first")
		}
		cli, err := m.cloudClientFor(ctx, cfg)
		if err != nil {
			return nil, err
		}
		if err := cli.RevokeDevice(ctx, targetID); err != nil {
			return nil, err
		}
		_ = h.App.Store.Write(ctx, func(tx *sql.Tx) error {
			_, _ = tx.Exec("DELETE FROM remote_trusted_controllers WHERE controller=?", targetID)
			_, _ = tx.Exec("DELETE FROM remote_peers WHERE node_id=?", targetID)
			return nil
		})
		views, _ := m.SyncCloudDevices(ctx)
		return map[string]any{"ok": true, "devices": views}, nil

	case "cloud_approve_web_qr":
		req, ok := cloudclient.ParseWebQRAuthLink(cin.QRLink)
		if !ok {
			return nil, errors.New("无效的网页临时登录二维码链接")
		}
		cfg := m.loadCloudConfig(ctx)
		if cfg.AccessToken == "" || cfg.AccountID == "" || !cfg.Endorsed {
			return nil, errors.New("请先在本机登录并信任 Lever Cloud 账号")
		}
		if req.ControlPlaneURL != "" && cfg.ControlPlaneURL != "" && !strings.EqualFold(strings.TrimRight(req.ControlPlaneURL, "/"), strings.TrimRight(cfg.ControlPlaneURL, "/")) {
			return nil, errors.New("二维码所属的 Lever Cloud 控制面与当前账号不一致")
		}
		cli, err := m.cloudClientFor(ctx, cfg)
		if err != nil {
			return nil, err
		}
		exp := cin.ExpiresAt
		if exp <= time.Now().UTC().Unix() {
			exp = time.Now().UTC().Add(7 * 24 * time.Hour).Unix()
		}
		dev, err := cli.ApproveWebQR(ctx, cfg.AccountID, req.ChallengeID, req.DeviceID, req.PublicKey, exp)
		if err != nil {
			return nil, err
		}
		views, _ := m.SyncCloudDevices(ctx)
		return map[string]any{"ok": true, "device": dev, "devices": views}, nil

	case "cloud_logout":
		cfg := m.loadCloudConfig(ctx)
		if cfg.AccessToken != "" {
			if cli, err := m.cloudClientFor(ctx, cfg); err == nil {
				_ = cli.Logout(ctx)
			}
		}
		reset := CloudConfig{ControlPlaneURL: cfg.ControlPlaneURL}
		if err := m.saveCloudConfig(ctx, reset); err != nil {
			return nil, err
		}
		return m.CloudStatus(ctx), nil

	case "cloud_delete_account":
		cfg := m.loadCloudConfig(ctx)
		if cfg.AccessToken == "" {
			return nil, errors.New("not signed in to Lever Cloud")
		}
		cli, err := m.cloudClientFor(ctx, cfg)
		if err != nil {
			return nil, err
		}
		if err := cli.DeleteAccount(ctx); err != nil {
			return nil, err
		}
		reset := CloudConfig{ControlPlaneURL: cfg.ControlPlaneURL}
		if err := m.saveCloudConfig(ctx, reset); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil

	case "cloud_checkout":
		cfg := m.loadCloudConfig(ctx)
		cli, err := m.cloudClientFor(ctx, cfg)
		if err != nil {
			return nil, err
		}
		u, err := cli.CreateCheckout(ctx, cin.Plan, cin.SuccessURL, cin.CancelURL)
		if err != nil {
			return nil, err
		}
		return map[string]any{"url": u}, nil

	case "cloud_portal":
		cfg := m.loadCloudConfig(ctx)
		cli, err := m.cloudClientFor(ctx, cfg)
		if err != nil {
			return nil, err
		}
		u, err := cli.CreateBillingPortal(ctx, cin.ReturnURL)
		if err != nil {
			return nil, err
		}
		return map[string]any{"url": u}, nil
	}
	return nil, errors.New("unsupported relay/cloud action")
}

func (m *relayCloudManager) completeCloudSignIn(
	ctx context.Context,
	cfg CloudConfig,
	cli *cloudclient.Client,
	cin CloudManageInput,
	authRes cloudclient.AuthResult,
) (map[string]any, error) {
	cfg.Enabled = true
	cfg.Email = authRes.Account.Email
	cfg.AccountID = authRes.Account.ID
	cfg.AccessToken = authRes.Session.AccessToken
	cfg.RefreshToken = authRes.Session.RefreshToken
	cfg.AccessExpiresAt = authRes.Session.AccessExpiresAt
	cfg.RefreshExpiresAt = authRes.Session.RefreshExpiresAt
	cfg.PolicyVersion = authRes.Account.PolicyVersion
	if strings.TrimSpace(cin.PreferredRegion) != "" {
		cfg.PreferredRegion = strings.TrimSpace(cin.PreferredRegion)
	}
	if strings.TrimSpace(cin.CustomRelayURL) != "" {
		cfg.CustomRelayURL = strings.TrimRight(strings.TrimSpace(cin.CustomRelayURL), "/")
	}
	if strings.TrimSpace(cin.RelayTLSPin) != "" {
		cfg.RelayTLSPin = strings.TrimSpace(cin.RelayTLSPin)
	}

	cli.SetTokens(cfg.AccessToken, cfg.RefreshToken)

	// Automatically register this device if not already registered on the account.
	name := strings.TrimSpace(cin.DeviceName)
	if name == "" {
		name, _ = os.Hostname()
	}
	if name == "" {
		name = "Lever"
	}
	role := strings.TrimSpace(cin.Role)
	if role == "" {
		role = "workstation"
	}
	var recoveryKey string
	reg, regErr := cli.RegisterDevice(ctx, cfg.AccountID, name, runtime.GOOS, role, cfg.CustomRelayURL)
	if regErr == nil {
		cfg.Registered = true
		cfg.IsRoot = reg.Device.IsRoot
		cfg.Endorsed = reg.Endorsed
		recoveryKey = reg.RecoveryKey
		if reg.Device.IsRoot {
			cfg.PinnedRootPub = append([]byte(nil), reg.Device.PublicKey...)
		}
	} else {
		// If device UUID already registered (409 Conflict), check device list.
		var apiErr *cloudclient.APIError
		if errors.As(regErr, &apiErr) && apiErr.Status == http.StatusConflict {
			cfg.Registered = true
		}
	}
	if err := m.saveCloudConfig(ctx, cfg); err != nil {
		return nil, err
	}
	views, _ := m.SyncCloudDevices(ctx)
	out := map[string]any{
		"status":       m.CloudStatus(ctx),
		"entitlements": authRes.Entitlements,
		"devices":      views,
	}
	if recoveryKey != "" {
		out["recoveryKey"] = recoveryKey
	}
	return out, nil
}
