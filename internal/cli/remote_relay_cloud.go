package cli

import (
	"bufio"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"lever/internal/remote"
)

func manageRemote(dir string, v remote.Management, out io.Writer) error {
	return request(dir, "POST", "/remote", strings.TrimSpace(os.Getenv(executionTokenEnv)), v, out)
}

func runRemoteRelay(args []string, dir string, in io.Reader, out, errOut io.Writer) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" || args[0] == "help" {
		fmt.Fprintln(out, "lever remote relay status|set|disconnect|pair [flags]")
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

func runRemoteCloud(args []string, dir string, out, errOut io.Writer) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" || args[0] == "help" {
		fmt.Fprintln(out, "lever remote cloud status|login|verify|register|recover-root|devices|endorse|revoke|sync|logout|delete-account|checkout|portal [flags]")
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

	case "login":
		fs := flag.NewFlagSet("remote cloud login", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		email := fs.String("email", "", "email address for OTP sign-in")
		controlPlane := fs.String("control-plane", "", "optional Lever Cloud control plane origin")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		return manageRemote(dir, remote.Management{
			Action: "cloud_email_start",
			Cloud: &remote.CloudManageInput{
				Email:           strings.TrimSpace(*email),
				ControlPlaneURL: strings.TrimSpace(*controlPlane),
			},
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

	case "recover-root":
		fs := flag.NewFlagSet("remote cloud recover-root", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		recoveryKey := fs.String("recovery-key", "", "offline account recovery key (lvrec_...)")
		name := fs.String("name", "", "device display name")
		role := fs.String("role", "workstation", "device role: workstation, executor, or controller")
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		return manageRemote(dir, remote.Management{
			Action: "cloud_recover_root",
			Cloud: &remote.CloudManageInput{
				RecoveryKey: strings.TrimSpace(*recoveryKey),
				DeviceName:  strings.TrimSpace(*name),
				Role:        strings.TrimSpace(*role),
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
