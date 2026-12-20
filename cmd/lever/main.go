package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"lever/internal/cli"
	"lever/internal/desktophelper"
	"lever/internal/host"
	"lever/internal/provider"
	"lever/internal/remoteproto"
	"lever/internal/store"
)

func main() {
	if provider.AntigravityBrowserHelper() {
		return
	}
	if provider.MCPStdioHelper() {
		return
	}
	background := flag.Bool(host.DesktopServerFlag, false, "Run the paired Host without a window")
	inputPipe := flag.Bool("desktop-input", false, "Read desktop input events from a local pipe (Windows)")
	desktopAttach := flag.Bool("desktop-attach", false, "Attach to or launch the desktop backend and hold a lease until stdin closes")
	desktopVersion := flag.String("desktop-version", host.DesktopVersion, "Desktop application version for backend handoff and telemetry")
	packaged := flag.Bool("packaged", host.DesktopPackaged, "Mark this process as a packaged desktop release")
	isDev := flag.Bool("dev", host.DesktopIsDev, "Mark this process as a development build")
	freshBackend := flag.Bool("fresh-backend", false, "Start a fresh backend from this executable when attaching")
	trayMonitor := flag.Bool("tray-monitor", false, "Stream tray status summaries, icons, and notices over stdout while attached")
	trayMode := flag.String("tray-mode", desktophelper.TrayStatusTextIcon, "Initial macOS menu bar status text mode")
	trayDark := flag.Bool("tray-dark", false, "Initial menu bar dark appearance hint for rendered tray icons")
	trayZh := flag.Bool("tray-zh", false, "Use Chinese localization for tray tooltips")
	sshTarget := flag.String("print-ssh-service", "", "Print the active service and data directory for an SSH deployment target")
	printDir := flag.Bool("print-data-dir", false, "Print the effective data directory and exit")
	printRestartBusy := flag.Bool("print-restart-busy", false, "Print whether active runs need the current desktop backend")
	printRestartBlockers := flag.Bool("print-restart-blockers", false, "Print active runs blocking a desktop restart")
	openPreview := flag.String("open-preview-browser", "", "Open a local HTML file in the system default browser preserving --fragment")
	previewFragment := flag.String("fragment", "", "Optional #fragment appended when using --open-preview-browser")
	dir := flag.String("data-dir", host.DefaultDir(), "Local data directory")
	address := flag.String("listen", "127.0.0.1:4778", "Loopback listen address")
	devOrigin := flag.String("dev-origin", "", "Allowed Vite development origin")
	caCert := flag.String("ca-cert", os.Getenv("LEVER_CA_CERT"), "Custom Root CA PEM file for Relay/Cloud TLS")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, cli.UsageText)
		flag.PrintDefaults()
	}
	flag.Parse()
	if *inputPipe {
		if err := desktopInput(os.Stdin); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *desktopVersion != "" {
		host.DesktopVersion = *desktopVersion
	}
	if *packaged {
		host.DesktopPackaged = true
	}
	if *isDev {
		host.DesktopIsDev = true
	}
	if *sshTarget != "" {
		unit, dataDir, err := sshService(*sshTarget, *dir)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println(unit)
		fmt.Println(dataDir)
		return
	}
	if *printDir {
		fmt.Println(filepath.Clean(*dir))
		return
	}
	if *printRestartBusy {
		busy, err := store.DesktopRestartBusy(*dir)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println(busy)
		return
	}
	if *printRestartBlockers {
		blockers, err := store.DesktopRestartBlockers(*dir)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		now := time.Now()
		for _, b := range blockers {
			fmt.Println(desktophelper.FormatRestartBlocker(b, now))
		}
		return
	}
	openPreviewSet := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "open-preview-browser" {
			openPreviewSet = true
		}
	})
	if openPreviewSet {
		if err := desktophelper.OpenPreviewInBrowser(*openPreview, *previewFragment); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *desktopAttach {
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		err := desktophelper.RunAttach(ctx, desktophelper.AttachConfig{
			DataDir:      *dir,
			Listen:       *address,
			DevOrigin:    *devOrigin,
			FreshBackend: *freshBackend,
			TrayMonitor:  *trayMonitor,
			TrayMode:     *trayMode,
			TrayDark:     *trayDark,
			TrayZh:       *trayZh,
		}, os.Stdin, os.Stdout)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *caCert != "" {
		if err := remoteproto.ConfigureRootCA(*caCert); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	if flag.Arg(0) == "version" {
		if err := runVersion(flag.Args()[1:], os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	// Older SSH clients invoke these commands without a data directory.
	if (flag.Arg(0) == "remote" && (flag.Arg(1) == "bootstrap" || flag.Arg(1) == "cloud" || flag.Arg(1) == "relay") && flag.Arg(2) != "--help") || (flag.Arg(0) == "serve" && (flag.Arg(1) == "--stdio" || flag.Arg(1) == "--daemon")) {
		explicit := os.Getenv("LEVER_DATA_DIR") != ""
		flag.Visit(func(f *flag.Flag) {
			if f.Name == "data-dir" {
				explicit = true
			}
		})
		if !explicit {
			exe, err := os.Executable()
			if err == nil {
				_, *dir, err = sshService(exe, *dir)
			}
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
		}
	}
	if flag.Arg(0) == "serve" {
		defaultBind := "127.0.0.1:8091"
		flag.Visit(func(f *flag.Flag) {
			if f.Name == "listen" {
				defaultBind = *address
			}
		})
		if err := serveNode(flag.Args()[1:], *dir, defaultBind); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *background {
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		if err := host.ServeDesktop(ctx, *dir, *address, *devOrigin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if handled, err := cli.Run(flag.Args(), *dir, os.Stdout, os.Stderr); handled {
		if err != nil {
			if msg := err.Error(); msg != "" {
				fmt.Fprintln(os.Stderr, msg)
			}
			os.Exit(cli.ExitCode(err))
		}
		return
	}
	server, err := host.Start(*dir, *address, *devOrigin)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println("Lever:", server.PairURL())
	if *devOrigin != "" {
		fmt.Println("Development:", *devOrigin+"/#token="+server.Token)
	}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	<-signals
	if err = host.Stop(server); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
}

func serveNode(args []string, dir, defaultBind string) error {
	if os.Getenv("LEVER_EXECUTION_TOKEN") != "" {
		return errors.New("starting a Node requires a local operator")
	}
	opts, err := parseServeFlags(args, dir, defaultBind)
	if err != nil {
		return err
	}
	if opts.stdio {
		return serveNodeStdio(opts.dir, opts.bind)
	}
	if opts.daemon {
		return ensureDaemonMode(opts.dir, opts.bind, os.Stdout)
	}
	if opts.caCert != "" {
		if err := remoteproto.ConfigureRootCA(opts.caCert); err != nil {
			return err
		}
	}
	if opts.advertise != "" {
		bindHost, _, bindErr := net.SplitHostPort(opts.bind)
		advHost, _, advErr := net.SplitHostPort(opts.advertise)
		if bindErr == nil && advErr == nil {
			bindIP := net.ParseIP(bindHost)
			advIP := net.ParseIP(advHost)
			if bindIP != nil && bindIP.IsLoopback() && (advIP == nil || !advIP.IsLoopback()) && advHost != "localhost" {
				return fmt.Errorf("cannot advertise %q while --listen %q is bound to loopback; pass --listen 0.0.0.0:<port>", opts.advertise, opts.bind)
			}
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	server, err := host.Start(opts.dir, "127.0.0.1:0", "")
	if err != nil {
		return err
	}
	effectiveBind := opts.bind
	if opts.advertise == "" && (effectiveBind == "127.0.0.1:8091" || !opts.bindExplicit) {
		if saved := server.Remote.SavedPeerListenAddr(ctx); saved != "" {
			effectiveBind = saved
		}
	}
	addr, err := server.Remote.ListenPeer(effectiveBind, opts.advertise)
	if err != nil {
		return errors.Join(err, host.Stop(server))
	}
	if opts.jsonReady {
		err = json.NewEncoder(os.Stdout).Encode(map[string]any{"version": 1, "ready": true, "nodeId": server.App.Store.DeviceID, "listen": effectiveBind, "advertise": addr})
	} else {
		_, err = fmt.Fprintln(os.Stdout, "Lever Node", server.App.Store.DeviceID, addr)
	}
	if err == nil {
		<-ctx.Done()
	}
	return errors.Join(err, host.Stop(server))
}

type serveOptions struct {
	dir                     string
	bind, advertise, caCert string
	jsonReady, stdio        bool
	daemon, bindExplicit    bool
}

func parseServeFlags(args []string, dir, defaultBind string) (*serveOptions, error) {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.StringVar(&dir, "data-dir", dir, "Node data directory")
	bind := fs.String("listen", defaultBind, "peer TLS listener address")
	advertise := fs.String("advertise", "", "peer address advertised in pairing links")
	caCert := fs.String("ca-cert", "", "custom Root CA PEM file for Relay/Cloud TLS")
	jsonReady := fs.Bool("json", false, "emit one versioned JSON readiness record")
	stdio := fs.Bool("stdio", false, "bridge stdin/stdout via SMUX to the resident peer listener (for SSH)")
	daemon := fs.Bool("daemon", false, "ensure resident peer daemon is running, print JSON status, and exit")
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	if fs.NArg() != 0 {
		return nil, errors.New("unexpected serve argument")
	}
	bindExplicit := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "listen" {
			bindExplicit = true
		}
	})
	return &serveOptions{dir, *bind, *advertise, *caCert, *jsonReady, *stdio, *daemon, bindExplicit}, nil
}
