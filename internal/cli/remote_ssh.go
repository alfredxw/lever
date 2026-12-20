package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"lever/internal/device"
	"lever/internal/remote"
	p "lever/internal/remoteproto"
)

func runRemoteBootstrap(args []string, dir string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("remote bootstrap", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.StringVar(&dir, "data-dir", dir, "Host data directory")
	listen := fs.String("listen", "127.0.0.1:8091", "peer TLS listener address if starting the resident node")
	access := fs.String("access", string(p.AccessAdmin), "chat, workspace or admin")
	exposeAll := fs.Bool("expose-all", true, "expose all non-archived Agents")
	addDefaults := fs.Bool("add-default-roots", true, "add $HOME and common code roots when browse roots are empty")
	ticket := fs.Bool("ticket", true, "issue a one-time direct pairing ticket")
	directLAN := fs.Bool("direct-lan", false, "bind peer TLS listener on intranet/LAN interfaces (0.0.0.0) for direct Lever connections")
	disableDirectLAN := fs.Bool("disable-direct-lan", false, "revert peer TLS listener back to loopback (127.0.0.1)")
	var roots stringList
	fs.Var(&roots, "browse-root", "additional allowed directory root (repeatable)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected positional argument")
	}

	reqBody := remote.Management{
		Action:           "bootstrap",
		AccessLevel:      p.AccessLevel(*access),
		ExposeAll:        exposeAll,
		AddDefaultRoots:  *addDefaults,
		IssueTicket:      *ticket,
		DirectLAN:        *directLAN,
		DisableDirectLAN: *disableDirectLAN,
		BrowseRoots:      roots,
	}
	token := strings.TrimSpace(os.Getenv(executionTokenEnv))
	err := requestWithTimeout(dir, "POST", "/remote", token, nil, reqBody, 25*time.Second, out)
	if err == nil || token != "" || strings.TrimSpace(os.Getenv(agentURLEnv)) != "" || (!errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ECONNREFUSED)) {
		return err
	}

	// Resident node is not running yet; start it detached and wait for local IPC.
	exe, exeErr := os.Executable()
	if exeErr != nil {
		return exeErr
	}
	if mkErr := os.MkdirAll(dir, 0o700); mkErr != nil {
		return mkErr
	}
	logFile, logErr := os.OpenFile(filepath.Join(dir, "node.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if logErr != nil {
		return logErr
	}
	cmd := exec.Command(exe, "serve", "--data-dir", dir, "--listen", *listen, "--json")
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Stdin = nil
	device.Detach(cmd)
	startErr := cmd.Start()
	_ = logFile.Close()
	if startErr != nil {
		return fmt.Errorf("failed to start resident lever node: %w", startErr)
	}
	_ = cmd.Process.Release()

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		err = requestWithTimeout(dir, "POST", "/remote", "", nil, reqBody, 25*time.Second, out)
		if err == nil {
			return nil
		}
		if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ECONNREFUSED) {
			return err
		}
		time.Sleep(150 * time.Millisecond)
	}
	return fmt.Errorf("resident lever node did not become ready: %w", err)
}

func runRemoteSSH(args []string, dir string, out, errOut io.Writer) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" || args[0] == "help" {
		fmt.Fprintln(out, "lever remote ssh list|test|add|deploy|upgrade|wake|reconnect [flags]")
		return nil
	}
	token := strings.TrimSpace(os.Getenv(executionTokenEnv))
	sub := args[0]
	args = args[1:]
	switch sub {
	case "list":
		fs := flag.NewFlagSet("remote ssh list", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		if err := fs.Parse(args); err != nil {
			return err
		}
		return request(dir, "POST", "/remote", token, remote.Management{Action: "ssh_list"}, out)
	case "test":
		fs := flag.NewFlagSet("remote ssh test", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		remoteBin := fs.String("remote-bin", "", "remote lever binary path")
		if err := fs.Parse(reorderFlagsFirst(args, fs, nil)); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return errors.New("usage: lever remote ssh test HOST [--remote-bin PATH]")
		}
		return requestWithTimeout(dir, "POST", "/remote", token, nil, remote.Management{
			Action:    "ssh_test",
			SSHHost:   strings.TrimSpace(fs.Arg(0)),
			RemoteBin: *remoteBin,
		}, 30*time.Second, out)
	case "add":
		fs := flag.NewFlagSet("remote ssh add", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		name := fs.String("name", "", "display name for the remote host")
		remoteBin := fs.String("remote-bin", "", "remote lever binary path")
		access := fs.String("access", string(p.AccessAdmin), "chat, workspace or admin")
		transport := fs.String("transport", "auto", "post-bootstrap transport: auto, cloud, relay, direct, or ssh")
		binaryPath := fs.String("binary", "", "explicit local lever binary to upload")
		rebuild := fs.Bool("rebuild", false, "force rebuilding cross-compiled binary from local source")
		var deploy, systemd optionalBool
		fs.Var(&deploy, "deploy", "deploy or upgrade remote lever binary (default: auto)")
		fs.Var(&systemd, "systemd", "install systemd user service when available")
		var roots stringList
		fs.Var(&roots, "browse-root", "allowed directory root on remote host (repeatable)")
		if err := fs.Parse(reorderFlagsFirst(args, fs, map[string]bool{"rebuild": true})); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return errors.New("usage: lever remote ssh add HOST [--name NAME] [--transport auto|cloud|relay|direct|ssh] [--access admin] [--binary PATH]")
		}
		cfg := remote.SSHAddConfig{
			SSHHost:       strings.TrimSpace(fs.Arg(0)),
			Name:          strings.TrimSpace(*name),
			RemoteBin:     strings.TrimSpace(*remoteBin),
			Access:        p.AccessLevel(*access),
			Transport:     strings.TrimSpace(*transport),
			RebuildBinary: *rebuild,
			BinaryPath:    strings.TrimSpace(*binaryPath),
			BrowseRoots:   roots,
		}
		if deploy.set {
			v := deploy.value
			cfg.Deploy = &v
		}
		if systemd.set {
			v := systemd.value
			cfg.InstallSystemd = &v
		}
		return requestWithTimeout(dir, "POST", "/remote", token, nil, remote.Management{
			Action: "ssh_add",
			SSH:    &cfg,
		}, 6*time.Minute, out)
	case "deploy":
		fs := flag.NewFlagSet("remote ssh deploy", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		binaryPath := fs.String("binary", "", "explicit local lever binary to upload")
		rebuild := fs.Bool("rebuild", false, "force rebuilding cross-compiled binary from local source")
		if err := fs.Parse(reorderFlagsFirst(args, fs, map[string]bool{"rebuild": true})); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return errors.New("usage: lever remote ssh deploy NODE_ID [--binary PATH] [--rebuild]")
		}
		return requestWithTimeout(dir, "POST", "/remote", token, nil, remote.Management{
			Action:     "ssh_deploy",
			ID:         strings.TrimSpace(fs.Arg(0)),
			Rebuild:    *rebuild,
			BinaryPath: strings.TrimSpace(*binaryPath),
		}, 6*time.Minute, out)
	case "upgrade":
		fs := flag.NewFlagSet("remote ssh upgrade", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		transport := fs.String("transport", "auto", "target transport: auto, cloud, relay, direct, or ssh")
		if err := fs.Parse(reorderFlagsFirst(args, fs, nil)); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return errors.New("usage: lever remote ssh upgrade NODE_ID [--transport auto|cloud|relay|direct|ssh]")
		}
		return requestWithTimeout(dir, "POST", "/remote", token, nil, remote.Management{
			Action:    "ssh_upgrade_transport",
			ID:        strings.TrimSpace(fs.Arg(0)),
			Transport: strings.TrimSpace(*transport),
		}, 6*time.Minute, out)
	case "wake":
		fs := flag.NewFlagSet("remote ssh wake", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		if err := fs.Parse(reorderFlagsFirst(args, fs, nil)); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return errors.New("usage: lever remote ssh wake NODE_ID")
		}
		return requestWithTimeout(dir, "POST", "/remote", token, nil, remote.Management{
			Action: "ssh_wake",
			ID:     strings.TrimSpace(fs.Arg(0)),
		}, 45*time.Second, out)
	case "reconnect":
		fs := flag.NewFlagSet("remote ssh reconnect", flag.ContinueOnError)
		fs.SetOutput(errOut)
		fs.StringVar(&dir, "data-dir", dir, "Host data directory")
		if err := fs.Parse(reorderFlagsFirst(args, fs, nil)); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return errors.New("usage: lever remote ssh reconnect NODE_ID")
		}
		return request(dir, "POST", "/remote", token, remote.Management{
			Action: "ssh_reconnect",
			ID:     strings.TrimSpace(fs.Arg(0)),
		}, out)
	default:
		return fmt.Errorf("unknown remote ssh subcommand %q (expected list|test|add|deploy|upgrade|wake|reconnect)", sub)
	}
}
