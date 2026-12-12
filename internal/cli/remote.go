package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"time"

	"lever/internal/remote"
	p "lever/internal/remoteproto"
	"lever/internal/store"
)

func runRemote(args []string, dir string, in io.Reader, out, errOut io.Writer) error {
	token := strings.TrimSpace(os.Getenv(executionTokenEnv))
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" || args[0] == "help" {
		fmt.Fprintln(out, "lever remote relay|cloud|pair|ticket|bootstrap|ssh|status|devices|peers|forget-peer|access|agents|browse-roots|trusted|trust|untrust|lan|delegation|inbox|accept|decline|unpair|expose|forward|ssh-proxy|cp [--data-dir DIR] [--space-id ID --hub-id ID]")
		return nil
	}
	op := args[0]
	args = args[1:]
	switch op {
	case "expose":
		return runRemoteExpose(args, dir, out, errOut)
	case "forward":
		return runRemoteForward(args, dir, out, errOut)
	case "ssh-proxy":
		return runRemoteSSHProxy(args, dir, in, out, errOut)
	case "cp":
		return runRemoteCP(args, dir, out, errOut)
	case "bootstrap":
		return runRemoteBootstrap(args, dir, out, errOut)
	case "ssh":
		return runRemoteSSH(args, dir, out, errOut)
	case "relay":
		return runRemoteRelay(args, dir, in, out, errOut)
	case "cloud":
		return runRemoteCloud(args, dir, out, errOut)
	}
	v := remote.Management{Action: op}
	switch op {
	case "ticket":
		v.Action = "lan_ticket"
	case "forget-peer":
		v.Action = "forget_peer"
		if len(args) == 0 || strings.HasPrefix(args[0], "-") {
			return errors.New("usage: lever remote forget-peer NODE_ID")
		}
		v.ID = args[0]
		args = args[1:]
	case "browse-roots":
		if len(args) == 0 || strings.HasPrefix(args[0], "-") {
			v.Action = "browse_roots"
		} else if args[0] == "add" && len(args) >= 2 {
			v.Action = "add_browse_root"
			v.Path = args[1]
			args = args[2:]
		} else if args[0] == "remove" && len(args) >= 2 {
			v.Action = "remove_browse_root"
			v.ID = args[1]
			args = args[2:]
		} else {
			return errors.New("usage: lever remote browse-roots [add PATH | remove ID]")
		}
	case "agents":
		if len(args) == 0 || strings.HasPrefix(args[0], "-") {
			v.Action = "status"
		} else if (args[0] == "expose" || args[0] == "hide") && len(args) >= 2 {
			v.Action = args[0]
			v.AgentID = args[1]
			args = args[2:]
		} else {
			return errors.New("usage: lever remote agents [expose|hide AGENT_ID]")
		}
	case "delegation":
		v.Action = "allow_delegation"
		if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
			var b optionalBool
			if err := b.Set(args[0]); err != nil {
				return errors.New("usage: lever remote delegation [on|off|true|false]")
			}
			v.Enabled = b.value
			args = args[1:]
		}
	case "lan":
		if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
			val := strings.ToLower(strings.TrimSpace(args[0]))
			switch val {
			case "on", "true", "1", "yes":
				v.Enabled = true
			case "off", "false", "0", "no":
				v.Enabled = false
			default:
				return errors.New("usage: lever remote lan [on|off]")
			}
			args = args[1:]
		}
	case "access":
		if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
			v.AccessLevel = p.AccessLevel(args[0])
			args = args[1:]
		}
	case "accept", "decline":
		if len(args) == 0 || strings.HasPrefix(args[0], "-") {
			return errors.New("command ID required")
		}
		v.ID = args[0]
		args = args[1:]
	}
	fs := flag.NewFlagSet("remote "+op, flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.StringVar(&dir, "data-dir", dir, "Host data directory")
	fs.StringVar(&v.Scope.HubID, "hub-id", "", "paired Hub ID")
	fs.StringVar(&v.Scope.SpaceID, "space-id", "", "paired space ID")
	fs.StringVar(&v.Pair.Hub, "hub", "", "Hub origin")
	fs.StringVar(&v.Pair.TLSPin, "tls-pin", "", "pinned Hub TLS SPKI fingerprint for self-signed Hub TLS")
	role := fs.String("role", "workstation", "workstation, executor or controller")
	fs.StringVar(&v.Pair.Name, "name", "", "device name")
	fs.StringVar(&v.ControllerID, "controller", "", "paired personal controller ID")
	fs.StringVar(&v.AgentID, "agent", v.AgentID, "exposed Agent ID")
	fs.StringVar(&v.Operation, "operation", "", "send, answer, stop or dispatch_task")
	fs.BoolVar(&v.Enabled, "enabled", v.Enabled, "enable LAN, delegation or grant this operation")
	stdinCode := fs.Bool("code-stdin", false, "read the one-time code from stdin")
	fs.StringVar(&v.Pair.Code, "code", "", "one-time pairing code")
	fs.StringVar(&v.Pair.Link, "link", "", "Hub or LAN pairing link")
	access := fs.String("access", string(v.AccessLevel), "chat, workspace or admin")
	var expose, readOnly, requireApproval optionalBool
	fs.Var(&expose, "expose-all", "expose all non-archived Agents")
	fs.Var(&readOnly, "read-only", "make exposed Agent workspaces read-only")
	fs.Var(&requireApproval, "require-approval", "require local owner approval for new Hub controllers")
	fs.BoolVar(&v.Pair.NoControl, "no-control", false, "disable controlling other devices")
	caCert := fs.String("ca-cert", os.Getenv("LEVER_CA_CERT"), "custom Root CA PEM file for Hub TLS")
	jsonStatus := fs.Bool("json", false, "include node route diagnostics in status")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected positional argument")
	}
	if *caCert != "" {
		if err := p.ConfigureRootCA(*caCert); err != nil {
			return err
		}
	}
	if op == "status" && *jsonStatus {
		v.Action = "diagnostics"
	}
	if op == "access" {
		v.AccessLevel = p.AccessLevel(*access)
		if readOnly.set {
			v.ReadOnlyFS = &readOnly.value
		}
		if requireApproval.set {
			v.RequireApproval = &requireApproval.value
		}
	}
	if op == "pair" {
		v.Pair.Access = p.AccessLevel(*access)
		if expose.set {
			v.Pair.ExposeAll = &expose.value
		}
		v.Pair.Role = p.Role(*role)
		if !v.Pair.Role.Valid() {
			return errors.New("invalid role")
		}
		if v.Pair.Link != "" && (v.Pair.Code != "" || *stdinCode || v.Pair.Hub != "") || v.Pair.Code != "" && *stdinCode {
			return errors.New("choose one of --link, --code or --code-stdin")
		}
		if v.Pair.Link == "" && strings.TrimSpace(v.Pair.Hub) == "" {
			return errors.New("specify --hub https://hub.example.com or --link leverdevice://pair?...")
		}
		if v.Pair.Link == "" && v.Pair.Code == "" {
			if !*stdinCode {
				fmt.Fprint(errOut, "Pairing code: ")
			}
			code, err := bufio.NewReader(io.LimitReader(in, 256)).ReadString('\n')
			if err != nil && !errors.Is(err, io.EOF) {
				return err
			}
			v.Pair.Code = strings.TrimSpace(code)
			if v.Pair.Code == "" {
				return errors.New("pairing code required")
			}
		}
	}
	err := request(dir, "POST", "/remote", token, v, out)
	if op != "pair" || token != "" || strings.TrimSpace(os.Getenv(agentURLEnv)) != "" || (!errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ECONNREFUSED)) {
		return err
	}
	s, err := store.Open(dir)
	if err != nil {
		return err
	}
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	scope, err := remote.PairStore(ctx, s, v.Pair)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(scope)
}
