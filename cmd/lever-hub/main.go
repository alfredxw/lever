package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/crypto/acme"
	"golang.org/x/crypto/acme/autocert"
	"golang.org/x/term"
	"lever/internal/hub"
	p "lever/internal/remoteproto"
	"lever/web/hubassets"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run(args []string) error {
	op := "serve"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		op = args[0]
		args = args[1:]
	}
	fs := flag.NewFlagSet("lever-hub "+op, flag.ContinueOnError)
	defaultDir := os.Getenv("LEVER_HUB_DATA_DIR")
	if defaultDir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return err
		}
		defaultDir = filepath.Join(base, "LeverHub")
	}
	defaultDomain := os.Getenv("LEVER_HUB_ACME_DOMAIN")
	if defaultDomain == "" {
		defaultDomain = os.Getenv("LEVER_HUB_DOMAIN")
	}
	defaultSelfSigned := strings.EqualFold(strings.TrimSpace(os.Getenv("LEVER_HUB_TLS_SELF_SIGNED")), "true") || strings.TrimSpace(os.Getenv("LEVER_HUB_TLS_SELF_SIGNED")) == "1"
	dir := fs.String("data-dir", defaultDir, "Hub data directory")
	user := fs.String("user", "admin", "administrator name")
	role := fs.String("role", "workstation", "ticket device role: workstation, controller or executor")
	origin := fs.String("origin", os.Getenv("LEVER_HUB_PUBLIC_ORIGIN"), "Hub HTTPS origin used to format ticket pairing links")
	output := fs.String("o", "", "new backup tar.gz")
	domain := fs.String("tls-domain", defaultDomain, "ACME TLS-ALPN domain")
	tlsCert := fs.String("tls-cert", os.Getenv("LEVER_HUB_TLS_CERT"), "TLS certificate PEM file")
	tlsKey := fs.String("tls-key", os.Getenv("LEVER_HUB_TLS_KEY"), "TLS private key PEM file")
	tlsSelfSigned := fs.Bool("tls-self-signed", defaultSelfSigned, "serve HTTPS with a persistent self-signed ECDSA certificate and SPKI pin")
	trustedProxies := fs.String("trusted-proxies", os.Getenv("LEVER_HUB_TRUSTED_PROXIES"), "comma-separated reverse proxy IPs or CIDRs")
	previewOrigin := fs.String("preview-origin", os.Getenv("LEVER_HUB_PREVIEW_ORIGIN"), "optional dedicated origin for isolated HTML previews (e.g. https://preview.hub.example.com)")
	listen := fs.String("listen", "", "HTTP bind address (default 127.0.0.1:8090, :8443 for --tls-self-signed, or :443 for TLS)")
	stdin := fs.Bool("password-stdin", false, "read administrator password from stdin")
	if err := fs.Parse(args); err != nil {
		return err
	}
	switch op {
	case "backup":
		if *output == "" {
			return errors.New("backup requires -o PATH")
		}
		return hub.Backup(*dir, *output)
	case "restore":
		if fs.NArg() != 1 {
			return errors.New("restore requires one backup path")
		}
		return hub.Restore(*dir, fs.Arg(0))
	case "ticket":
		code, expires, tlsPin, err := hub.IssueTicket(*dir, *user, p.Role(*role))
		if err != nil {
			return err
		}
		out := map[string]any{
			"code":    code,
			"expires": expires,
			"role":    *role,
		}
		if tlsPin != "" {
			out["tlsPin"] = tlsPin
		}
		if strings.TrimSpace(*origin) != "" {
			base, err := p.Origin(*origin)
			if err != nil {
				return err
			}
			pinForLink := tlsPin
			if !strings.HasPrefix(base, "https://") {
				pinForLink = ""
			}
			out["origin"] = base
			out["link"] = p.HubPairLinkURL(base, code, pinForLink)
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetEscapeHTML(false)
		return enc.Encode(out)
	case "setup", "reset-password":
		var pw string
		if !*stdin && term.IsTerminal(int(os.Stdin.Fd())) {
			fmt.Fprint(os.Stderr, "Administrator password: ")
			b, err := term.ReadPassword(int(os.Stdin.Fd()))
			fmt.Fprintln(os.Stderr)
			if err != nil {
				return err
			}
			pw = string(b)
		} else {
			scan := bufio.NewScanner(os.Stdin)
			if !scan.Scan() {
				return errors.New("read password from stdin")
			}
			pw = scan.Text()
		}
		if op == "reset-password" {
			return hub.ResetPassword(*dir, *user, pw)
		}
		h, err := hub.Open(*dir)
		if err != nil {
			return err
		}
		defer h.Close()
		return h.Setup(*user, pw)
	case "serve":
	default:
		return fmt.Errorf("unknown subcommand %q", op)
	}
	if (*tlsCert == "") != (*tlsKey == "") {
		return errors.New("both --tls-cert and --tls-key are required")
	}
	tlsModes := 0
	if *domain != "" {
		tlsModes++
	}
	if *tlsCert != "" {
		tlsModes++
	}
	if *tlsSelfSigned {
		tlsModes++
	}
	if tlsModes > 1 {
		return errors.New("choose only one of --tls-domain, --tls-cert/--tls-key, or --tls-self-signed")
	}
	h, err := hub.Open(*dir)
	if err != nil {
		return err
	}
	defer h.Close()
	h.SetTrustedProxies(*trustedProxies)
	if err := h.SetPreviewOrigin(*previewOrigin); err != nil {
		return err
	}
	var selfSignedGetCert func(*tls.ClientHelloInfo) (*tls.Certificate, error)
	var selfSignedPin string
	if *tlsSelfSigned {
		selfSignedGetCert, selfSignedPin, err = h.SelfSignedTLS()
		if err != nil {
			return err
		}
	}
	if *listen == "" {
		switch {
		case *domain != "" || *tlsCert != "":
			*listen = ":443"
		case *tlsSelfSigned:
			*listen = ":8443"
		default:
			*listen = "127.0.0.1:8090"
		}
	}
	server := &http.Server{Addr: *listen, Handler: h.Handler(hubassets.Assets()), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 32 << 10}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := h.ConfigurePush(ctx, os.Getenv("LEVER_HUB_PUSH_CONFIG")); err != nil {
		return err
	}
	pushDone := make(chan struct{})
	go func() { defer close(pushDone); h.RunPush(ctx) }()
	defer func() { stop(); <-pushDone }()
	ended := make(chan error, 1)
	go func() {
		startQUIC := func(cfg *tls.Config) {
			go func() {
				if err := h.ServeQUIC(ctx, *listen, cfg); err != nil {
					slog.Warn("QUIC tunnel listener stopped", "addr", *listen, "error", err)
				}
			}()
		}
		switch {
		case *domain != "":
			manager := autocert.Manager{Prompt: autocert.AcceptTOS, HostPolicy: autocert.HostWhitelist(*domain), Cache: autocert.DirCache(filepath.Join(*dir, "tls"))}
			server.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: manager.GetCertificate, NextProtos: []string{"h2", "http/1.1", acme.ALPNProto}}
			startQUIC(&tls.Config{MinVersion: tls.VersionTLS13, GetCertificate: manager.GetCertificate})
			ended <- server.ListenAndServeTLS("", "")
		case *tlsCert != "":
			server.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: []string{"h2", "http/1.1"}}
			if cert, err := tls.LoadX509KeyPair(*tlsCert, *tlsKey); err == nil {
				startQUIC(&tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}})
			}
			ended <- server.ListenAndServeTLS(*tlsCert, *tlsKey)
		case *tlsSelfSigned:
			server.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: selfSignedGetCert, NextProtos: []string{"h2", "http/1.1"}}
			startQUIC(&tls.Config{MinVersion: tls.VersionTLS13, GetCertificate: selfSignedGetCert})
			ended <- server.ListenAndServeTLS("", "")
		default:
			ended <- server.ListenAndServe()
		}
	}()
	if selfSignedPin != "" {
		fmt.Fprintln(os.Stderr, "Lever Hub listening on", *listen, "(self-signed TLS pin:", selfSignedPin+")")
	} else {
		fmt.Fprintln(os.Stderr, "Lever Hub listening on", *listen)
	}
	select {
	case err = <-ended:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
		return nil
	}
}
