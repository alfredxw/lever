package cli

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"lever/internal/cloudclient"
	"lever/internal/remote"
)

func manageRemote(dir string, v remote.Management, out io.Writer) error {
	return request(dir, "POST", "/remote", strings.TrimSpace(os.Getenv(executionTokenEnv)), v, out)
}

func runRemoteRelay(args []string, dir string, in io.Reader, out, errOut io.Writer) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" || args[0] == "help" {
		fmt.Fprintln(out, "lever remote relay status|set|enroll|disconnect|pair [flags]")
		return nil
	}
	sub := args[0]
	args = args[1:]
	switch sub {
	case "status":
		fs := flag.NewFlagSet("remote relay status", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		return manageRemote(dir, remote.Management{Action: "relay_status"}, out)

	case "set":
		fs := flag.NewFlagSet("remote relay set", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		endpoint := fs.String("endpoint", "", "standalone lever-relay HTTPS/HTTP endpoint")
		secret := fs.String("secret", "", "standalone relay admission secret")
		secretStdin := fs.Bool("secret-stdin", false, "read relay secret from stdin")
		quicPort := fs.Int("quic-port", 0, "optional UDP QUIC port (e.g. 443 or 8443)")
		tlsPin := fs.String("tls-pin", "", "optional self-signed relay TLS SPKI pin")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		secVal := strings.TrimSpace(*secret)
		if *secretStdin {
			s := bufio.NewScanner(in)
			if s.Scan() {
				secVal = strings.TrimSpace(s.Text())
			}
		}
		return manageRemote(dir, remote.Management{
			Action: "relay_save",
			Relay: &remote.RelayConfig{
				Enabled:  true,
				Endpoint: strings.TrimSpace(*endpoint),
				QUICPort: *quicPort,
				Secret:   secVal,
				TLSPin:   strings.TrimSpace(*tlsPin),
			},
		}, out)

	case "enroll":
		fs := flag.NewFlagSet("remote relay enroll", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		endpoint := fs.String("endpoint", "", "standalone lever-relay HTTPS endpoint")
		hostID := fs.String("host", "", "inviting host device ID")
		token := fs.String("token", "", "one-time relay enrollment token")
		tokenStdin := fs.Bool("token-stdin", false, "read one-time relay enrollment token from stdin")
		quicPort := fs.Int("quic-port", 0, "optional UDP QUIC port (e.g. 443 or 8443)")
		tlsPin := fs.String("tls-pin", "", "optional self-signed relay TLS SPKI pin")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		tokVal := strings.TrimSpace(*token)
		if *tokenStdin {
			s := bufio.NewScanner(in)
			if s.Scan() {
				tokVal = strings.TrimSpace(s.Text())
			}
		}
		if strings.TrimSpace(*endpoint) == "" || strings.TrimSpace(*hostID) == "" || tokVal == "" {
			return errors.New("usage: lever remote relay enroll --endpoint URL --host HOST_ID (--token TOKEN | --token-stdin)")
		}
		return requestWithTimeout(dir, "POST", "/remote", strings.TrimSpace(os.Getenv(executionTokenEnv)), nil, remote.Management{
			Action: "relay_enroll",
			Relay: &remote.RelayConfig{
				Enabled:  true,
				Endpoint: strings.TrimSpace(*endpoint),
				QUICPort: *quicPort,
				TLSPin:   strings.TrimSpace(*tlsPin),
			},
			Cloud: &remote.CloudManageInput{
				TargetDeviceID: strings.TrimSpace(*hostID),
				Code:           tokVal,
			},
		}, 30*time.Second, out)

	case "disconnect":
		fs := flag.NewFlagSet("remote relay disconnect", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		return manageRemote(dir, remote.Management{Action: "relay_disconnect"}, out)

	case "pair":
		fs := flag.NewFlagSet("remote relay pair", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		hostID := fs.String("host-id", "", "target host device ID")
		hostPub := fs.String("host-pub", "", "target host Ed25519 public key (base64url or base64)")
		code := fs.String("code", "", "one-time pairing code issued by target host")
		name := fs.String("name", "", "optional display name for target host")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		pubBytes, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(*hostPub))
		if err != nil {
			pubBytes, err = base64.StdEncoding.DecodeString(strings.TrimSpace(*hostPub))
		}
		if err != nil {
			return errors.New("invalid --host-pub base64 Ed25519 public key")
		}
		return manageRemote(dir, remote.Management{
			Action: "relay_pair",
			Cloud: &remote.CloudManageInput{
				TargetDeviceID: strings.TrimSpace(*hostID),
				TargetHostPub:  pubBytes,
				Code:           strings.TrimSpace(*code),
				DeviceName:     strings.TrimSpace(*name),
			},
		}, out)

	default:
		return fmt.Errorf("unknown remote relay subcommand %q (expected status|set|disconnect|pair)", sub)
	}
}

func runRemoteCloud(args []string, dir string, in io.Reader, out, errOut io.Writer) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" || args[0] == "help" {
		fmt.Fprintln(out, "lever remote cloud status|profile|sessions|providers|login|verify|identities|link|unlink|register|reset-root|devices|rename|drain|endorse|approve-qr|join-invite|config|revoke|sync|logout|delete-account|checkout|portal [flags]")
		return nil
	}
	sub := args[0]
	args = args[1:]
	switch sub {
	case "status":
		fs := flag.NewFlagSet("remote cloud status", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		return manageRemote(dir, remote.Management{Action: "cloud_status"}, out)

	case "profile":
		fs := flag.NewFlagSet("remote cloud profile", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		name := fs.String("name", "", "display name (1-40 characters)")
		clearName := fs.Bool("clear-name", false, "clear custom display name and fall back to email prefix")
		avatarKind := fs.String("avatar-kind", "", "avatar kind: monogram or emoji")
		avatarColor := fs.String("avatar-color", "", "avatar palette color key")
		avatarValue := fs.String("avatar-value", "", "avatar emoji value (when --avatar-kind emoji)")
		clearAvatar := fs.Bool("clear-avatar", false, "reset avatar to default monogram")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		var cin remote.CloudManageInput
		nameSet := false
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "name" {
				nameSet = true
			}
		})
		if *clearName {
			empty := ""
			cin.DisplayName = &empty
		} else if nameSet {
			val := *name
			cin.DisplayName = &val
		}
		if *clearAvatar {
			cin.AvatarSet = true
			cin.Avatar = nil
		} else if strings.TrimSpace(*avatarKind) != "" || strings.TrimSpace(*avatarColor) != "" || strings.TrimSpace(*avatarValue) != "" {
			kind := strings.TrimSpace(*avatarKind)
			if kind == "" {
				if strings.TrimSpace(*avatarValue) != "" {
					kind = "emoji"
				} else {
					kind = "monogram"
				}
			}
			cin.AvatarSet = true
			cin.Avatar = &cloudclient.AccountAvatar{
				Kind:  kind,
				Color: strings.TrimSpace(*avatarColor),
				Value: strings.TrimSpace(*avatarValue),
			}
		}
		if cin.DisplayName == nil && !cin.AvatarSet {
			return manageRemote(dir, remote.Management{Action: "cloud_status"}, out)
		}
		return manageRemote(dir, remote.Management{
			Action: "cloud_update_profile",
			Cloud:  &cin,
		}, out)

	case "sessions":
		subAction := "list"
		if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
			subAction = args[0]
			args = args[1:]
		}
		switch subAction {
		case "list":
			fs := flag.NewFlagSet("remote cloud sessions list", flag.ContinueOnError)
			fs.SetOutput(errOut)
			fs.StringVar(&dir, "data-dir", dir, "Host data directory")
			if err := parseFlags(fs, args); err != nil {
				return err
			}
			return manageRemote(dir, remote.Management{Action: "cloud_sessions"}, out)
		case "revoke":
			fs := flag.NewFlagSet("remote cloud sessions revoke", flag.ContinueOnError)
			fs.SetOutput(errOut)
			fs.StringVar(&dir, "data-dir", dir, "Host data directory")
			if err := parseFlags(fs, args); err != nil {
				return err
			}
			if fs.NArg() != 1 {
				return errors.New("usage: lever remote cloud sessions revoke SESSION_ID")
			}
			return manageRemote(dir, remote.Management{
				Action: "cloud_revoke_session",
				Cloud:  &remote.CloudManageInput{SessionID: strings.TrimSpace(fs.Arg(0))},
			}, out)
		case "revoke-others":
			fs := flag.NewFlagSet("remote cloud sessions revoke-others", flag.ContinueOnError)
			fs.SetOutput(errOut)
			fs.StringVar(&dir, "data-dir", dir, "Host data directory")
			if err := parseFlags(fs, args); err != nil {
				return err
			}
			return manageRemote(dir, remote.Management{Action: "cloud_revoke_other_sessions"}, out)
		default:
			return fmt.Errorf("unknown remote cloud sessions subcommand %q (expected list|revoke|revoke-others)", subAction)
		}

	case "providers":
		fs := flag.NewFlagSet("remote cloud providers", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		controlPlane := fs.String("control-plane", "", "optional Lever Cloud control plane origin")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		return manageRemote(dir, remote.Management{
			Action: "cloud_providers",
			Cloud:  &remote.CloudManageInput{ControlPlaneURL: strings.TrimSpace(*controlPlane)},
		}, out)

	case "login":
		fs := flag.NewFlagSet("remote cloud login", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		email := fs.String("email", "", "email address for OTP sign-in")
		provider := fs.String("provider", "", "OAuth provider: google, github, or apple")
		noOpen := fs.Bool("no-open", false, "do not automatically open the browser URL")
		controlPlane := fs.String("control-plane", "", "optional Lever Cloud control plane origin")
		name := fs.String("name", "", "device display name")
		role := fs.String("role", "workstation", "device role: workstation, executor, or controller")
		region := fs.String("region", "", "preferred relay region")
		customRelay := fs.String("custom-relay", "", "optional BYO relay HTTPS endpoint")
		relayTLSPin := fs.String("relay-tls-pin", "", "optional self-signed relay SPKI pin")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		if p := strings.ToLower(strings.TrimSpace(*provider)); p != "" {
			return runRemoteCloudOAuthFlow(dir, p, "login", *noOpen, remote.CloudManageInput{
				ControlPlaneURL: strings.TrimSpace(*controlPlane),
				DeviceName:      strings.TrimSpace(*name),
				Role:            strings.TrimSpace(*role),
				PreferredRegion: strings.TrimSpace(*region),
				CustomRelayURL:  strings.TrimSpace(*customRelay),
				RelayTLSPin:     strings.TrimSpace(*relayTLSPin),
			}, out, errOut)
		}
		return manageRemote(dir, remote.Management{
			Action: "cloud_email_start",
			Cloud: &remote.CloudManageInput{
				Email:           strings.TrimSpace(*email),
				ControlPlaneURL: strings.TrimSpace(*controlPlane),
			},
		}, out)

	case "identities":
		fs := flag.NewFlagSet("remote cloud identities", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		return manageRemote(dir, remote.Management{Action: "cloud_identities"}, out)

	case "link":
		fs := flag.NewFlagSet("remote cloud link", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		provider := fs.String("provider", "", "OAuth provider to link: google, github, or apple")
		noOpen := fs.Bool("no-open", false, "do not automatically open the browser URL")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		p := strings.ToLower(strings.TrimSpace(*provider))
		if p == "" {
			return errors.New("usage: lever remote cloud link --provider google|github|apple")
		}
		return runRemoteCloudOAuthFlow(dir, p, "link", *noOpen, remote.CloudManageInput{}, out, errOut)

	case "unlink":
		fs := flag.NewFlagSet("remote cloud unlink", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		provider := fs.String("provider", "", "sign-in method to unlink: email, google, github, or apple")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		p := strings.ToLower(strings.TrimSpace(*provider))
		if p == "" {
			return errors.New("usage: lever remote cloud unlink --provider email|google|github|apple")
		}
		return manageRemote(dir, remote.Management{
			Action: "cloud_unlink_identity",
			Cloud:  &remote.CloudManageInput{Provider: p},
		}, out)

	case "verify":
		fs := flag.NewFlagSet("remote cloud verify", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		email := fs.String("email", "", "email address")
		code := fs.String("code", "", "6-digit OTP code")
		controlPlane := fs.String("control-plane", "", "optional Lever Cloud control plane origin")
		name := fs.String("name", "", "device display name")
		role := fs.String("role", "workstation", "device role: workstation, executor, or controller")
		region := fs.String("region", "", "preferred relay region")
		customRelay := fs.String("custom-relay", "", "optional BYO relay HTTPS endpoint")
		relayTLSPin := fs.String("relay-tls-pin", "", "optional self-signed relay SPKI pin")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		return manageRemote(dir, remote.Management{
			Action: "cloud_email_verify",
			Cloud: &remote.CloudManageInput{
				Email:           strings.TrimSpace(*email),
				Code:            strings.TrimSpace(*code),
				ControlPlaneURL: strings.TrimSpace(*controlPlane),
				DeviceName:      strings.TrimSpace(*name),
				Role:            strings.TrimSpace(*role),
				PreferredRegion: strings.TrimSpace(*region),
				CustomRelayURL:  strings.TrimSpace(*customRelay),
				RelayTLSPin:     strings.TrimSpace(*relayTLSPin),
			},
		}, out)

	case "register":
		fs := flag.NewFlagSet("remote cloud register", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		name := fs.String("name", "", "device display name")
		role := fs.String("role", "workstation", "device role: workstation, executor, or controller")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		return manageRemote(dir, remote.Management{
			Action: "cloud_register",
			Cloud:  &remote.CloudManageInput{DeviceName: strings.TrimSpace(*name), Role: strings.TrimSpace(*role)},
		}, out)

	case "reset-root", "recover-root":
		fs := flag.NewFlagSet("remote cloud reset-root", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		confirm := fs.Bool("yes", false, "confirm revoking all previous devices and resetting root trust")
		name := fs.String("name", "", "device display name")
		role := fs.String("role", "workstation", "device role: workstation, executor, or controller")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		if !*confirm {
			return errors.New("pass --yes to confirm revoking all old devices and setting this device as the new root")
		}
		return manageRemote(dir, remote.Management{
			Action: "cloud_reset_root",
			Cloud: &remote.CloudManageInput{
				DeviceName: strings.TrimSpace(*name),
				Role:       strings.TrimSpace(*role),
			},
		}, out)

	case "devices", "sync":
		fs := flag.NewFlagSet("remote cloud "+sub, flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		return manageRemote(dir, remote.Management{Action: "cloud_sync"}, out)

	case "rename":
		fs := flag.NewFlagSet("remote cloud rename", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		if fs.NArg() < 2 {
			return errors.New("usage: lever remote cloud rename DEVICE_ID NEW_NAME")
		}
		return manageRemote(dir, remote.Management{
			Action: "cloud_update_device",
			Cloud: &remote.CloudManageInput{
				TargetDeviceID: strings.TrimSpace(fs.Arg(0)),
				DeviceName:     strings.TrimSpace(strings.Join(fs.Args()[1:], " ")),
			},
		}, out)

	case "drain":
		fs := flag.NewFlagSet("remote cloud drain", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		off := fs.Bool("off", false, "disable maintenance draining mode and resume accepting runs")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return errors.New("usage: lever remote cloud drain [--off] DEVICE_ID")
		}
		draining := !*off
		return manageRemote(dir, remote.Management{
			Action: "cloud_update_device",
			Cloud: &remote.CloudManageInput{
				TargetDeviceID: strings.TrimSpace(fs.Arg(0)),
				Draining:       &draining,
			},
		}, out)

	case "endorse":
		fs := flag.NewFlagSet("remote cloud endorse", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return errors.New("usage: lever remote cloud endorse DEVICE_ID")
		}
		return manageRemote(dir, remote.Management{
			Action: "cloud_endorse",
			Cloud:  &remote.CloudManageInput{TargetDeviceID: strings.TrimSpace(fs.Arg(0))},
		}, out)

	case "approve-qr", "approve-web-qr":
		fs := flag.NewFlagSet("remote cloud approve-qr", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return errors.New("usage: lever remote cloud approve-qr 'leverdevice://web-auth?...'")
		}
		return manageRemote(dir, remote.Management{
			Action: "cloud_approve_web_qr",
			Cloud:  &remote.CloudManageInput{QRLink: strings.TrimSpace(fs.Arg(0))},
		}, out)

	case "join-invite":
		fs := flag.NewFlagSet("remote cloud join-invite", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		name := fs.String("name", "", "device display name")
		role := fs.String("role", "workstation", "device role: workstation, executor, or controller")
		linkStdin := fs.Bool("link-stdin", false, "read one-time cloud invite link from stdin")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		var qrLink string
		if *linkStdin {
			s := bufio.NewScanner(in)
			if s.Scan() {
				qrLink = strings.TrimSpace(s.Text())
			}
		} else if fs.NArg() == 1 {
			qrLink = strings.TrimSpace(fs.Arg(0))
		}
		if qrLink == "" {
			return errors.New("usage: lever remote cloud join-invite ('leverdevice://cloud-invite?...' | --link-stdin)")
		}
		return requestWithTimeout(dir, "POST", "/remote", strings.TrimSpace(os.Getenv(executionTokenEnv)), nil, remote.Management{
			Action: "cloud_invite_join",
			Cloud: &remote.CloudManageInput{
				QRLink:     qrLink,
				DeviceName: strings.TrimSpace(*name),
				Role:       strings.TrimSpace(*role),
			},
		}, 45*time.Second, out)

	case "config":
		fs := flag.NewFlagSet("remote cloud config", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		region := fs.String("region", "", "preferred relay region (empty to clear)")
		customRelay := fs.String("custom-relay", "", "optional BYO relay HTTPS endpoint (empty to use Lever Cloud relays)")
		relayTLSPin := fs.String("relay-tls-pin", "", "optional self-signed relay SPKI pin")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		return manageRemote(dir, remote.Management{
			Action: "cloud_update_settings",
			Cloud: &remote.CloudManageInput{
				PreferredRegion: strings.TrimSpace(*region),
				CustomRelayURL:  strings.TrimSpace(*customRelay),
				RelayTLSPin:     strings.TrimSpace(*relayTLSPin),
			},
		}, out)

	case "revoke":
		fs := flag.NewFlagSet("remote cloud revoke", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return errors.New("usage: lever remote cloud revoke DEVICE_ID")
		}
		return manageRemote(dir, remote.Management{
			Action: "cloud_revoke_device",
			Cloud:  &remote.CloudManageInput{TargetDeviceID: strings.TrimSpace(fs.Arg(0))},
		}, out)

	case "logout":
		fs := flag.NewFlagSet("remote cloud logout", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		return manageRemote(dir, remote.Management{Action: "cloud_logout"}, out)

	case "delete-account":
		fs := flag.NewFlagSet("remote cloud delete-account", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		confirm := fs.Bool("yes", false, "confirm permanent account deletion")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		if !*confirm {
			return errors.New("pass --yes to confirm permanent Lever Cloud account deletion")
		}
		return manageRemote(dir, remote.Management{Action: "cloud_delete_account"}, out)

	case "checkout":
		fs := flag.NewFlagSet("remote cloud checkout", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		plan := fs.String("plan", "pro", "subscription plan: pro or team")
		successURL := fs.String("success-url", "", "optional checkout success URL")
		cancelURL := fs.String("cancel-url", "", "optional checkout cancel URL")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		return manageRemote(dir, remote.Management{
			Action: "cloud_checkout",
			Cloud: &remote.CloudManageInput{
				Plan:       strings.TrimSpace(*plan),
				SuccessURL: strings.TrimSpace(*successURL),
				CancelURL:  strings.TrimSpace(*cancelURL),
			},
		}, out)

	case "portal":
		fs := flag.NewFlagSet("remote cloud portal", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		returnURL := fs.String("return-url", "", "optional billing portal return URL")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		return manageRemote(dir, remote.Management{
			Action: "cloud_portal",
			Cloud:  &remote.CloudManageInput{ReturnURL: strings.TrimSpace(*returnURL)},
		}, out)

	default:
		return fmt.Errorf("unknown remote cloud subcommand %q", sub)
	}
}

func runRemoteCloudOAuthFlow(dir, provider, intent string, noOpen bool, baseInput remote.CloudManageInput, out, errOut io.Writer) error {
	startIn := baseInput
	startIn.Provider = provider
	startIn.ClientType = "cli"
	startIn.Intent = intent

	var startBuf bytes.Buffer
	if err := manageRemote(dir, remote.Management{
		Action: "cloud_oauth_start",
		Cloud:  &startIn,
	}, &startBuf); err != nil {
		return err
	}
	var started struct {
		LoginID         string    `json:"loginId"`
		Provider        string    `json:"provider"`
		AuthURL         string    `json:"authUrl"`
		PollSecret      string    `json:"pollSecret"`
		CodeVerifier    string    `json:"codeVerifier"`
		ExpiresAt       time.Time `json:"expiresAt"`
		ControlPlaneURL string    `json:"controlPlaneUrl"`
	}
	if err := json.Unmarshal(startBuf.Bytes(), &started); err != nil {
		return fmt.Errorf("decode oauth start response: %w", err)
	}
	if started.AuthURL == "" || started.LoginID == "" || started.PollSecret == "" {
		return errors.New("incomplete oauth start response")
	}

	fmt.Fprintf(errOut, "Open this URL in your browser to continue with %s:\n  %s\n", provider, started.AuthURL)
	if !noOpen && os.Getenv("SSH_CONNECTION") == "" && os.Getenv("SSH_TTY") == "" {
		tryOpenBrowserURL(started.AuthURL)
	}
	fmt.Fprintln(errOut, "Waiting for authorization...")

	deadline := started.ExpiresAt
	if deadline.IsZero() || time.Until(deadline) > 10*time.Minute {
		deadline = time.Now().Add(5 * time.Minute)
	}
	pollIn := baseInput
	pollIn.ControlPlaneURL = started.ControlPlaneURL
	pollIn.LoginID = started.LoginID
	pollIn.PollSecret = started.PollSecret
	pollIn.CodeVerifier = started.CodeVerifier

	ticker := time.NewTicker(1500 * time.Millisecond)
	defer ticker.Stop()

	for {
		if time.Now().After(deadline) {
			return errors.New("sign-in timed out")
		}
		var pollBuf bytes.Buffer
		if err := manageRemote(dir, remote.Management{
			Action: "cloud_oauth_poll",
			Cloud:  &pollIn,
		}, &pollBuf); err != nil {
			return err
		}
		var statusCheck struct {
			Status string `json:"status"`
			Error  string `json:"error"`
		}
		if err := json.Unmarshal(pollBuf.Bytes(), &statusCheck); err != nil {
			return fmt.Errorf("decode oauth poll response: %w", err)
		}
		switch statusCheck.Status {
		case "completed":
			_, err := out.Write(pollBuf.Bytes())
			return err
		case "failed":
			if statusCheck.Error != "" {
				return errors.New(statusCheck.Error)
			}
			return errors.New("authorization failed")
		case "expired":
			return errors.New("authorization session expired")
		}
		<-ticker.C
	}
}

func tryOpenBrowserURL(rawURL string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", rawURL)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", rawURL)
	default:
		cmd = exec.Command("xdg-open", rawURL)
	}
	_ = cmd.Start()
}
