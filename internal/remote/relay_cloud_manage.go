package remote

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"errors"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"

	"lever/internal/cloudclient"
	"lever/internal/pushclient"
	"lever/internal/relay"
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
		h.configMu.Lock()
		defer h.configMu.Unlock()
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

	case "relay_enroll":
		h.configMu.Lock()
		defer h.configMu.Unlock()
		if in.Relay == nil || strings.TrimSpace(in.Relay.Endpoint) == "" {
			return nil, errors.New("relay endpoint is required")
		}
		if strings.TrimSpace(cin.TargetDeviceID) == "" || strings.TrimSpace(cin.Code) == "" {
			return nil, errors.New("inviter host ID and enrollment token are required")
		}
		var tc *tls.Config
		if pin := strings.TrimSpace(in.Relay.TLSPin); pin != "" {
			if !p.ValidTLSPin(pin) {
				return nil, errors.New("invalid relay TLS SPKI pin")
			}
			tc = p.PinnedTLSConfig(pin)
		}
		secret, err := relay.RedeemEnrollment(ctx, strings.TrimSpace(in.Relay.Endpoint), strings.TrimSpace(cin.TargetDeviceID), strings.TrimSpace(cin.Code), tc)
		if err != nil {
			return nil, err
		}
		cfg := RelayConfig{
			Enabled:  true,
			Endpoint: strings.TrimSpace(in.Relay.Endpoint),
			QUICPort: in.Relay.QUICPort,
			Secret:   secret,
			TLSPin:   strings.TrimSpace(in.Relay.TLSPin),
		}
		if err := m.saveRelayConfig(ctx, cfg); err != nil {
			return nil, err
		}
		return m.RelayStatus(ctx), nil

	case "relay_disconnect":
		h.configMu.Lock()
		defer h.configMu.Unlock()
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
		includeSecurity := !strings.EqualFold(strings.TrimSpace(cin.Scope), "summary")
		return m.CloudStatusWithOptions(ctx, includeSecurity, cin.CachedOnly), nil

	case "cloud_reconnect":
		m.invalidateHostLease()
		m.ForceReconnect()
		return m.CloudStatusWithOptions(ctx, false, true), nil

	case "cloud_providers":
		return m.AuthProvidersCached(ctx, cin.ControlPlaneURL)

	case "cloud_oauth_start":
		provider := strings.ToLower(strings.TrimSpace(cin.Provider))
		if provider == "" {
			return nil, errors.New("provider is required")
		}
		intent := strings.ToLower(strings.TrimSpace(cin.Intent))
		if intent == "" {
			intent = "login"
		}
		if intent != "login" && intent != "link" && intent != "reauth" {
			return nil, errors.New("invalid OAuth intent")
		}
		cfg := m.loadCloudConfig(ctx)
		var (
			cli *cloudclient.Client
			err error
		)
		if intent == "link" || intent == "reauth" {
			if cfg.AccessToken == "" || cfg.AccountID == "" {
				return nil, errors.New("sign in to Lever Cloud first")
			}
			cli, err = m.cloudClientFor(ctx, cfg)
		} else {
			if strings.TrimSpace(cin.ControlPlaneURL) != "" {
				cfg.ControlPlaneURL = strings.TrimRight(strings.TrimSpace(cin.ControlPlaneURL), "/")
				if err := m.saveCloudConfig(ctx, cfg); err != nil {
					return nil, err
				}
			}
			cli, err = m.unboundCloudClient(ctx, cfg.ControlPlaneURL)
		}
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
			ReferralCode:  strings.TrimSpace(cin.ReferralCode),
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
		cli, err := m.unboundCloudClient(ctx, cfg.ControlPlaneURL)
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
		if polled.Intent == "link" || polled.Intent == "reauth" {
			if polled.Account != nil || polled.Session != nil {
				return nil, errors.New("unexpected OAuth poll response from server")
			}
			return map[string]any{
				"status":           "completed",
				"intent":           polled.Intent,
				"provider":         polled.Provider,
				"email":            polled.Email,
				"freshPrimaryAuth": polled.Intent == "reauth",
				"cloud":            m.CloudStatus(ctx),
			}, nil
		}
		if polled.Account == nil || polled.Session == nil || polled.Session.AccessToken == "" {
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
		cli, err := m.unboundCloudClient(ctx, cfg.ControlPlaneURL)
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
		cli, err := m.unboundCloudClient(ctx, cfg.ControlPlaneURL)
		if err != nil {
			return nil, err
		}
		authRes, err := cli.EmailVerifyWithReferral(ctx, email, code, strings.TrimSpace(cin.ReferralCode))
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
		if _, err := m.patchCloudConfig(ctx, func(cur *CloudConfig) {
			cur.Registered = true
			cur.IsRoot = reg.Device.IsRoot
			cur.Endorsed = reg.Endorsed
			if reg.Device.IsRoot {
				cur.PinnedRootPub = append([]byte(nil), reg.Device.PublicKey...)
			}
		}); err != nil {
			return nil, err
		}
		return reg, nil

	case "cloud_reset_root", "cloud_recover_root":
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
		reg, err := cli.ResetRoot(ctx, cfg.AccountID, name, runtime.GOOS, role, cfg.CustomRelayURL)
		if err != nil {
			return nil, err
		}
		m.purgeAllCloudDevices(ctx, cfg.AccountID)
		if _, err := m.patchCloudConfig(ctx, func(cur *CloudConfig) {
			cur.Registered = true
			cur.IsRoot = true
			cur.Endorsed = true
			cur.PinnedRootPub = append([]byte(nil), reg.Device.PublicKey...)
		}); err != nil {
			return nil, err
		}
		views, _ := m.SyncCloudDevices(ctx)
		return map[string]any{
			"device":   reg.Device,
			"endorsed": true,
			"devices":  views,
			"status":   m.CloudStatus(ctx),
		}, nil

	case "cloud_qr_login_start":
		cfg := m.loadCloudConfig(ctx)
		if strings.TrimSpace(cin.ControlPlaneURL) != "" {
			cfg.ControlPlaneURL = strings.TrimRight(strings.TrimSpace(cin.ControlPlaneURL), "/")
		}
		cli, err := m.unboundCloudClient(ctx, cfg.ControlPlaneURL)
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
		started, err := cli.StartDeviceQRLogin(ctx, name, runtime.GOOS, role)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"challengeId":     started.ChallengeID,
			"pollSecret":      started.PollSecret,
			"expiresAt":       started.ExpiresAt,
			"qrLink":          started.QRLink,
			"controlPlaneUrl": cfg.ControlPlaneURL,
		}, nil

	case "cloud_qr_login_poll":
		challengeID := strings.TrimSpace(cin.ChallengeID)
		pollSecret := strings.TrimSpace(cin.PollSecret)
		if challengeID == "" || pollSecret == "" {
			return nil, errors.New("challengeId and pollSecret are required")
		}
		cfg := m.loadCloudConfig(ctx)
		if strings.TrimSpace(cin.ControlPlaneURL) != "" {
			cfg.ControlPlaneURL = strings.TrimRight(strings.TrimSpace(cin.ControlPlaneURL), "/")
		}
		cli, err := m.unboundCloudClient(ctx, cfg.ControlPlaneURL)
		if err != nil {
			return nil, err
		}
		polled, err := cli.PollDeviceQRLogin(ctx, challengeID, pollSecret)
		if err != nil {
			return nil, err
		}
		if polled.Status != "approved" {
			return map[string]any{"status": polled.Status}, nil
		}
		if polled.Account == nil || polled.Session == nil {
			return nil, errors.New("qr login response missing account or session")
		}
		out, err := m.completeQRCloudSignIn(ctx, cfg, cli, polled, nil)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"status":       "approved",
			"cloud":        out["status"],
			"devices":      out["devices"],
			"entitlements": out["entitlements"],
		}, nil

	case "cloud_invite_start":
		return m.startCloudInvite(ctx, cin.DeviceName)

	case "cloud_invite_poll":
		return m.pollCloudInvite(ctx, cin.InviteID)

	case "cloud_invite_cancel":
		return m.cancelCloudInvite(ctx, cin.InviteID)

	case "cloud_invite_join":
		return m.joinCloudInvite(ctx, cin.QRLink, cin.DeviceName, cin.Role)

	case "cloud_devices", "cloud_sync":
		views, err := m.SyncCloudDevices(ctx)
		if err != nil {
			return nil, err
		}
		m.mu.RLock()
		online := m.cloudOnline
		m.mu.RUnlock()
		if !online {
			m.ForceReconnect()
		}
		return map[string]any{"devices": views, "status": m.CloudStatusWithOptions(ctx, false, false)}, nil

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
		if cloudclient.IsWebPlatform(target.Platform) {
			if cin.Persistent {
				exp = 0
			} else if exp <= time.Now().UTC().Unix() {
				exp = time.Now().UTC().Add(7 * 24 * time.Hour).Unix()
			}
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
		m.purgeRevokedCloudDevice(ctx, targetID)
		views, _ := m.SyncCloudDevices(ctx)
		return map[string]any{"ok": true, "devices": views}, nil

	case "cloud_update_device":
		targetID := strings.TrimSpace(cin.TargetDeviceID)
		if targetID == "" {
			return nil, errors.New("targetDeviceId is required")
		}
		var namePtr *string
		if trimmed := strings.TrimSpace(cin.DeviceName); trimmed != "" {
			namePtr = &trimmed
		}
		if namePtr == nil && cin.Draining == nil {
			return nil, errors.New("deviceName or draining is required")
		}
		cfg := m.loadCloudConfig(ctx)
		if cfg.AccessToken == "" {
			return nil, errors.New("sign in to Lever Cloud first")
		}
		cli, err := m.cloudClientFor(ctx, cfg)
		if err != nil {
			return nil, err
		}
		dev, err := cli.UpdateDevice(ctx, targetID, namePtr, cin.Draining)
		if err != nil {
			return nil, err
		}
		if targetID == cli.DeviceID {
			m.mu.Lock()
			m.cloudDraining = dev.Draining
			m.cloudDeviceName = strings.TrimSpace(dev.Name)
			m.mu.Unlock()
		}
		views, _ := m.SyncCloudDevices(ctx)
		return map[string]any{"ok": true, "device": dev, "devices": views, "status": m.CloudStatus(ctx)}, nil

	case "cloud_update_settings":
		cfg := m.loadCloudConfig(ctx)
		if cfg.AccessToken == "" {
			return nil, errors.New("sign in to Lever Cloud first")
		}
		preferredRegion := strings.TrimSpace(cin.PreferredRegion)
		customRelayURL := strings.TrimRight(strings.TrimSpace(cin.CustomRelayURL), "/")
		relayTLSPin := strings.TrimSpace(cin.RelayTLSPin)
		if relayTLSPin != "" && !p.ValidTLSPin(relayTLSPin) {
			return nil, errors.New("invalid relay TLS SPKI pin")
		}
		if _, err := m.patchCloudConfig(ctx, func(cur *CloudConfig) {
			cur.PreferredRegion = preferredRegion
			cur.CustomRelayURL = customRelayURL
			cur.RelayTLSPin = relayTLSPin
		}); err != nil {
			return nil, err
		}
		m.invalidateHostLease()
		m.ForceReconnect()
		return m.CloudStatusWithOptions(ctx, false, true), nil

	case "cloud_approve_web_qr", "cloud_approve_qr":
		req, ok := cloudclient.ParseWebQRAuthLink(cin.QRLink)
		if !ok {
			return nil, errors.New("无效的扫码登录二维码链接")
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
		if req.IsWebEphemeral() {
			if cin.Persistent {
				exp = 0
			} else if exp <= time.Now().UTC().Unix() {
				exp = time.Now().UTC().Add(7 * 24 * time.Hour).Unix()
			}
		}
		dev, err := cli.ApproveWebQR(ctx, cfg.AccountID, req, exp)
		if err != nil {
			return nil, err
		}
		views, _ := m.SyncCloudDevices(ctx)
		return map[string]any{
			"ok":             true,
			"device":         dev,
			"devices":        views,
			"isWebEphemeral": req.IsWebEphemeral(),
			"persistent":     exp == 0,
		}, nil

	case "cloud_logout":
		cfg := m.loadCloudConfig(ctx)
		oldAccountID := cfg.AccountID
		if cfg.AccessToken != "" {
			if cli, err := m.cloudClientFor(ctx, cfg); err == nil {
				_ = cli.Logout(ctx)
			}
		}
		m.purgeAllCloudDevices(ctx, oldAccountID)
		reset := CloudConfig{ControlPlaneURL: cfg.ControlPlaneURL}
		m.mu.Lock()
		m.cloudDraining = false
		m.cloudDeviceName = ""
		m.mu.Unlock()
		if err := m.saveCloudConfig(ctx, reset); err != nil {
			return nil, err
		}
		return m.CloudStatus(ctx), nil

	case "cloud_delete_account":
		cfg := m.loadCloudConfig(ctx)
		oldAccountID := cfg.AccountID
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
		m.purgeAllCloudDevices(ctx, oldAccountID)
		reset := CloudConfig{ControlPlaneURL: cfg.ControlPlaneURL}
		m.mu.Lock()
		m.cloudDraining = false
		m.cloudDeviceName = ""
		m.mu.Unlock()
		if err := m.saveCloudConfig(ctx, reset); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil

	case "cloud_update_profile":
		cfg := m.loadCloudConfig(ctx)
		if cfg.AccessToken == "" {
			return nil, errors.New("sign in to Lever Cloud first")
		}
		avatarSet := cin.AvatarSet || cin.Avatar != nil
		if cin.DisplayName == nil && !avatarSet {
			return nil, errors.New("displayName or avatar is required")
		}
		cli, err := m.cloudClientFor(ctx, cfg)
		if err != nil {
			return nil, err
		}
		updated, err := cli.UpdateProfile(ctx, cin.DisplayName, avatarSet, cin.Avatar)
		if err != nil {
			return nil, err
		}
		_ = m.updateCloudConfigQuiet(ctx, func(cur *CloudConfig) bool {
			cur.DisplayName = updated.DisplayName
			cur.Avatar = updated.Avatar
			if updated.Email != "" {
				cur.Email = updated.Email
			}
			return true
		})
		return map[string]any{"ok": true, "account": updated, "status": m.CloudStatus(ctx)}, nil

	case "cloud_email_change_start":
		email := strings.TrimSpace(cin.Email)
		if email == "" {
			return nil, errors.New("email is required")
		}
		cfg := m.loadCloudConfig(ctx)
		if cfg.AccessToken == "" {
			return nil, errors.New("sign in to Lever Cloud first")
		}
		cli, err := m.cloudClientFor(ctx, cfg)
		if err != nil {
			return nil, err
		}
		cid, exp, err := cli.StartEmailChange(ctx, email)
		if err != nil {
			return nil, err
		}
		return map[string]any{"challengeId": cid, "expiresIn": exp, "email": email}, nil

	case "cloud_email_change_confirm":
		email := strings.TrimSpace(cin.Email)
		code := strings.TrimSpace(cin.Code)
		if email == "" || code == "" {
			return nil, errors.New("email and verification code are required")
		}
		cfg := m.loadCloudConfig(ctx)
		if cfg.AccessToken == "" {
			return nil, errors.New("sign in to Lever Cloud first")
		}
		cli, err := m.cloudClientFor(ctx, cfg)
		if err != nil {
			return nil, err
		}
		updated, err := cli.ConfirmEmailChange(ctx, email, code)
		if err != nil {
			return nil, err
		}
		_ = m.updateCloudConfigQuiet(ctx, func(cur *CloudConfig) bool {
			if updated.Email != "" {
				cur.Email = updated.Email
			}
			cur.DisplayName = updated.DisplayName
			cur.Avatar = updated.Avatar
			return true
		})
		return map[string]any{"ok": true, "account": updated, "status": m.CloudStatus(ctx)}, nil

	case "cloud_reauth_email_start":
		cfg := m.loadCloudConfig(ctx)
		if cfg.AccessToken == "" {
			return nil, errors.New("sign in to Lever Cloud first")
		}
		cli, err := m.cloudClientFor(ctx, cfg)
		if err != nil {
			return nil, err
		}
		cid, email, exp, err := cli.ReauthEmailStart(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"challengeId": cid, "email": email, "expiresIn": exp}, nil

	case "cloud_reauth_email_verify":
		code := strings.TrimSpace(cin.Code)
		if code == "" {
			return nil, errors.New("verification code is required")
		}
		cfg := m.loadCloudConfig(ctx)
		if cfg.AccessToken == "" {
			return nil, errors.New("sign in to Lever Cloud first")
		}
		cli, err := m.cloudClientFor(ctx, cfg)
		if err != nil {
			return nil, err
		}
		if err := cli.ReauthEmailVerify(ctx, code); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "freshPrimaryAuth": true, "status": m.CloudStatus(ctx)}, nil

	case "cloud_sessions":
		cfg := m.loadCloudConfig(ctx)
		if cfg.AccessToken == "" {
			return nil, errors.New("sign in to Lever Cloud first")
		}
		cli, err := m.cloudClientFor(ctx, cfg)
		if err != nil {
			return nil, err
		}
		sessions, err := cli.ListSessions(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"sessions": sessions}, nil

	case "cloud_revoke_session":
		sid := strings.TrimSpace(cin.SessionID)
		if sid == "" {
			sid = strings.TrimSpace(in.ID)
		}
		if sid == "" {
			return nil, errors.New("sessionId is required")
		}
		cfg := m.loadCloudConfig(ctx)
		if cfg.AccessToken == "" {
			return nil, errors.New("sign in to Lever Cloud first")
		}
		cli, err := m.cloudClientFor(ctx, cfg)
		if err != nil {
			return nil, err
		}
		if err := cli.RevokeSession(ctx, sid); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "status": m.CloudStatus(ctx)}, nil

	case "cloud_revoke_other_sessions":
		cfg := m.loadCloudConfig(ctx)
		if cfg.AccessToken == "" {
			return nil, errors.New("sign in to Lever Cloud first")
		}
		cli, err := m.cloudClientFor(ctx, cfg)
		if err != nil {
			return nil, err
		}
		revoked, err := cli.RevokeOtherSessions(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "revoked": revoked, "status": m.CloudStatus(ctx)}, nil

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

	case "cloud_referrals":
		cfg := m.loadCloudConfig(ctx)
		if cfg.AccessToken == "" {
			return nil, errors.New("sign in to Lever Cloud first")
		}
		cli, err := m.cloudClientFor(ctx, cfg)
		if err != nil {
			return nil, err
		}
		return cli.GetReferrals(ctx)

	case "cloud_referral_claim":
		code := strings.TrimSpace(cin.ReferralCode)
		if code == "" {
			code = strings.TrimSpace(cin.Code)
		}
		if code == "" {
			return nil, errors.New("referral code is required")
		}
		cfg := m.loadCloudConfig(ctx)
		if cfg.AccessToken == "" {
			return nil, errors.New("sign in to Lever Cloud first")
		}
		cli, err := m.cloudClientFor(ctx, cfg)
		if err != nil {
			return nil, err
		}
		res, err := cli.ClaimReferral(ctx, code)
		if err != nil {
			return nil, err
		}
		if res.Entitlements != nil {
			m.mu.Lock()
			entCopy := *res.Entitlements
			m.lastEntitlements = &entCopy
			m.mu.Unlock()
		}
		return map[string]any{
			"ok":           res.OK,
			"rewarded":     res.Rewarded,
			"referral":     res.Referral,
			"entitlements": res.Entitlements,
			"status":       m.CloudStatusWithOptions(ctx, false, false),
		}, nil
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
	prevAccountID := cfg.AccountID
	if prevAccountID != "" && prevAccountID != authRes.Account.ID {
		cfg.Registered = false
		cfg.IsRoot = false
		cfg.Endorsed = false
		cfg.PinnedRootPub = nil
	}
	cfg.Enabled = true
	cfg.Email = authRes.Account.Email
	cfg.DisplayName = authRes.Account.DisplayName
	cfg.Avatar = authRes.Account.Avatar
	cfg.CreatedAt = authRes.Account.CreatedAt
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
		pin := strings.TrimSpace(cin.RelayTLSPin)
		if !p.ValidTLSPin(pin) {
			return nil, errors.New("invalid relay TLS SPKI pin")
		}
		cfg.RelayTLSPin = pin
	}

	regCli, err := m.unboundCloudClient(ctx, cfg.ControlPlaneURL)
	if err != nil {
		return nil, err
	}
	if cli != nil && cli.HTTPClient != nil {
		regCli.HTTPClient = cli.HTTPClient
	}
	regCli.SetTokensWithExpiry(cfg.AccessToken, cfg.RefreshToken, cfg.AccessExpiresAt)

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
	reg, regErr := regCli.RegisterDevice(ctx, cfg.AccountID, name, runtime.GOOS, role, cfg.CustomRelayURL)
	if regErr == nil {
		cfg.Registered = true
		cfg.IsRoot = reg.Device.IsRoot
		cfg.Endorsed = reg.Endorsed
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
	return map[string]any{
		"status":       m.CloudStatus(ctx),
		"entitlements": authRes.Entitlements,
		"devices":      views,
	}, nil
}

func (m *relayCloudManager) completeQRCloudSignIn(
	ctx context.Context,
	cfg CloudConfig,
	cli *cloudclient.Client,
	polled cloudclient.WebQRPollResult,
	pinnedRootPub ed25519.PublicKey,
) (map[string]any, error) {
	cfg.Enabled = true
	cfg.Email = polled.Account.Email
	cfg.DisplayName = polled.Account.DisplayName
	cfg.Avatar = polled.Account.Avatar
	cfg.CreatedAt = polled.Account.CreatedAt
	cfg.AccountID = polled.Account.ID
	cfg.AccessToken = polled.Session.AccessToken
	cfg.RefreshToken = polled.Session.RefreshToken
	cfg.AccessExpiresAt = polled.Session.AccessExpiresAt
	cfg.RefreshExpiresAt = polled.Session.RefreshExpiresAt
	cfg.PolicyVersion = polled.Account.PolicyVersion
	cfg.Registered = true
	cfg.IsRoot = polled.Device != nil && polled.Device.IsRoot
	cfg.Endorsed = cfg.IsRoot
	if len(pinnedRootPub) == ed25519.PublicKeySize {
		cfg.PinnedRootPub = append([]byte(nil), pinnedRootPub...)
	} else if polled.Device != nil && polled.Device.IsRoot && len(polled.Device.PublicKey) == ed25519.PublicKeySize {
		cfg.PinnedRootPub = append([]byte(nil), polled.Device.PublicKey...)
	} else {
		cfg.PinnedRootPub = nil
	}
	if err := m.saveCloudConfig(ctx, cfg); err != nil {
		return nil, err
	}
	views, _ := m.SyncCloudDevices(ctx)
	out := map[string]any{
		"status":  m.CloudStatus(ctx),
		"devices": views,
	}
	if polled.Entitlements != nil {
		out["entitlements"] = *polled.Entitlements
	}
	return out, nil
}

func (m *relayCloudManager) startCloudInvite(ctx context.Context, deviceName string) (map[string]any, error) {
	cfg := m.loadCloudConfig(ctx)
	if cfg.AccessToken == "" || cfg.AccountID == "" || !cfg.Endorsed {
		return nil, errors.New("请先在本机登录并背书 Lever Cloud 账号")
	}
	cli, err := m.cloudClientFor(ctx, cfg)
	if err != nil {
		return nil, err
	}
	qrSecret, err := cloudclient.GenerateInviteSecret()
	if err != nil {
		return nil, err
	}
	_, serverSecretHash, macKey := cloudclient.DeriveInviteKeys(qrSecret)
	inviterName := strings.TrimSpace(deviceName)
	if inviterName == "" {
		m.mu.RLock()
		inviterName = m.cloudDeviceName
		m.mu.RUnlock()
	}
	if inviterName == "" {
		inviterName, _ = os.Hostname()
	}
	if inviterName == "" {
		inviterName = "Lever"
	}
	inviteID, expiresAt, err := cli.CreateDeviceInvite(ctx, serverSecretHash, inviterName)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	now := time.Now().UTC()
	for k, v := range m.activeInvites {
		if now.After(v.ExpiresAt) {
			delete(m.activeInvites, k)
		}
	}
	m.activeInvites[inviteID] = activeCloudInvite{
		InviteID:  inviteID,
		MACKey:    macKey,
		ExpiresAt: expiresAt,
	}
	m.mu.Unlock()
	rootPub := cfg.PinnedRootPub
	if len(rootPub) != ed25519.PublicKeySize {
		m.mu.RLock()
		for _, d := range m.verifiedDevices {
			if d.IsRoot && len(d.PublicKey) == ed25519.PublicKeySize {
				rootPub = append([]byte(nil), d.PublicKey...)
				break
			}
		}
		m.mu.RUnlock()
	}
	if len(rootPub) != ed25519.PublicKeySize && cfg.IsRoot {
		if _, _, pub, err := m.hostIdentity(ctx); err == nil && len(pub) == ed25519.PublicKeySize {
			rootPub = append([]byte(nil), pub...)
		}
	}
	qrLink := cloudclient.BuildDeviceInviteLink(cfg.ControlPlaneURL, inviteID, qrSecret, rootPub, inviterName)
	return map[string]any{
		"inviteId":  inviteID,
		"expiresAt": expiresAt,
		"qrLink":    qrLink,
	}, nil
}

func (m *relayCloudManager) pollCloudInvite(ctx context.Context, inviteID string) (map[string]any, error) {
	inviteID = strings.TrimSpace(inviteID)
	if inviteID == "" {
		return nil, errors.New("inviteId is required")
	}
	cfg := m.loadCloudConfig(ctx)
	if cfg.AccessToken == "" || cfg.AccountID == "" || !cfg.Endorsed {
		return nil, errors.New("请先在本机登录并背书 Lever Cloud 账号")
	}
	m.mu.RLock()
	active, ok := m.activeInvites[inviteID]
	m.mu.RUnlock()
	if !ok {
		return map[string]any{"status": "expired"}, nil
	}
	cli, err := m.cloudClientFor(ctx, cfg)
	if err != nil {
		return nil, err
	}
	st, err := cli.GetDeviceInvite(ctx, inviteID)
	if err != nil {
		return nil, err
	}
	switch st.Status {
	case "pending":
		return map[string]any{"status": "pending", "expiresAt": st.ExpiresAt}, nil
	case "claimed":
		if st.Joiner == nil {
			return map[string]any{"status": "pending", "expiresAt": st.ExpiresAt}, nil
		}
		if !cloudclient.VerifyDeviceInviteMAC(
			active.MACKey,
			inviteID,
			st.Joiner.DeviceID,
			ed25519.PublicKey(st.Joiner.PublicKey),
			st.Joiner.Platform,
			st.Joiner.Role,
			st.Joiner.ClaimMAC,
		) {
			m.mu.Lock()
			delete(m.activeInvites, inviteID)
			m.mu.Unlock()
			_ = cli.CancelDeviceInvite(ctx, inviteID)
			return nil, errors.New("二维码安全校验失败，请关闭后重新生成")
		}
		dev, err := cli.ApproveDeviceInvite(ctx, cfg.AccountID, inviteID, *st.Joiner)
		if err != nil {
			return nil, err
		}
		m.mu.Lock()
		delete(m.activeInvites, inviteID)
		m.mu.Unlock()
		views, _ := m.SyncCloudDevices(ctx)
		return map[string]any{
			"status":  "approved",
			"device":  dev,
			"devices": views,
		}, nil
	default:
		m.mu.Lock()
		delete(m.activeInvites, inviteID)
		m.mu.Unlock()
		return map[string]any{"status": st.Status}, nil
	}
}

func (m *relayCloudManager) cancelCloudInvite(ctx context.Context, inviteID string) (map[string]any, error) {
	inviteID = strings.TrimSpace(inviteID)
	if inviteID == "" {
		return map[string]any{"ok": true}, nil
	}
	m.mu.Lock()
	delete(m.activeInvites, inviteID)
	m.mu.Unlock()
	cfg := m.loadCloudConfig(ctx)
	if cfg.AccessToken != "" {
		if cli, err := m.cloudClientFor(ctx, cfg); err == nil {
			_ = cli.CancelDeviceInvite(ctx, inviteID)
		}
	}
	return map[string]any{"ok": true}, nil
}

func (m *relayCloudManager) joinCloudInvite(ctx context.Context, qrLink, deviceName, role string) (map[string]any, error) {
	inv, ok := cloudclient.ParseDeviceInviteLink(qrLink)
	if !ok {
		return nil, errors.New("无效的设备邀请二维码链接")
	}
	cfg := m.loadCloudConfig(ctx)
	if inv.ControlPlaneURL != "" {
		cfg.ControlPlaneURL = inv.ControlPlaneURL
	}
	cli, err := m.unboundCloudClient(ctx, cfg.ControlPlaneURL)
	if err != nil {
		return nil, err
	}
	_, _, pub, err := m.hostIdentity(ctx)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(deviceName)
	if name == "" {
		name, _ = os.Hostname()
	}
	if name == "" {
		name = "Lever"
	}
	role = strings.TrimSpace(role)
	if role == "" {
		role = "workstation"
	}
	serverSecret, _, macKey := cloudclient.DeriveInviteKeys(inv.QRSecret)
	claimMAC := cloudclient.ComputeDeviceInviteMAC(macKey, inv.InviteID, cli.DeviceID, pub, runtime.GOOS, role)
	pollSecret, _, err := cli.ClaimDeviceInvite(ctx, inv.InviteID, serverSecret, name, runtime.GOOS, role, claimMAC)
	if err != nil {
		return nil, err
	}

	pollCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	ticker := time.NewTicker(600 * time.Millisecond)
	defer ticker.Stop()

	for {
		polled, err := cli.PollDeviceInvite(pollCtx, inv.InviteID, pollSecret)
		if err != nil {
			return nil, err
		}
		if polled.Status == "approved" {
			if polled.Account == nil || polled.Session == nil {
				return nil, errors.New("invite approval missing account or session")
			}
			return m.completeQRCloudSignIn(ctx, cfg, cli, polled, inv.RootPub)
		}
		if polled.Status == "expired" {
			return nil, errors.New("邀请二维码已过期或已取消，请在原设备重新生成")
		}
		select {
		case <-pollCtx.Done():
			return nil, errors.New("等待原设备签发背书超时，请保持原设备的二维码弹窗打开后重试")
		case <-ticker.C:
		}
	}
}
