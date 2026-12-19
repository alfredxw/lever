package main

import (
	"context"
	"crypto/ed25519"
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
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/crypto/acme"
	"golang.org/x/crypto/acme/autocert"

	"lever/internal/pushclient"
	"lever/internal/relay"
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

	fs := flag.NewFlagSet("lever-relay "+op, flag.ContinueOnError)
	defaultDir := strings.TrimSpace(os.Getenv("LEVER_RELAY_DATA_DIR"))
	if defaultDir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return err
		}
		defaultDir = filepath.Join(base, "LeverRelay")
	}

	dir := fs.String("data-dir", defaultDir, "Relay data directory (stores standalone secret, self-signed key, ACME cache, and optional dropbox)")
	mode := fs.String("mode", strings.TrimSpace(os.Getenv("LEVER_RELAY_MODE")), "relay mode: standalone or cloud (default: cloud if --control-plane or --signing-key is set, else standalone)")
	listen := fs.String("listen", strings.TrimSpace(os.Getenv("LEVER_RELAY_LISTEN")), "bind address (default 127.0.0.1:8090, :8443 for --tls-self-signed, or :443 for TLS)")

	// TLS modes
	domain := fs.String("tls-domain", strings.TrimSpace(os.Getenv("LEVER_RELAY_ACME_DOMAIN")), "ACME TLS-ALPN-01 domain for automatic HTTPS & QUIC")
	tlsCert := fs.String("tls-cert", strings.TrimSpace(os.Getenv("LEVER_RELAY_TLS_CERT")), "static TLS certificate PEM file (auto-reloads on change)")
	tlsKey := fs.String("tls-key", strings.TrimSpace(os.Getenv("LEVER_RELAY_TLS_KEY")), "static TLS private key PEM file (auto-reloads on change)")
	tlsSelfSigned := fs.Bool("tls-self-signed", parseEnvBool("LEVER_RELAY_TLS_SELF_SIGNED"), "serve HTTPS & QUIC with a persistent self-signed ECDSA cert and SPKI pin")
	turnIP := fs.String("turn-public-ip", strings.TrimSpace(os.Getenv("LEVER_RELAY_TURN_PUBLIC_IP")), "advertised IPv4 address for WebRTC STUN/TURN (empty disables)")
	turnListen := fs.String("turn-listen", strings.TrimSpace(os.Getenv("LEVER_RELAY_TURN_LISTEN")), "STUN/TURN UDP and TCP bind address (default :3478)")
	quicListen := fs.String("quic-listen", strings.TrimSpace(os.Getenv("LEVER_RELAY_QUIC_LISTEN")), "optional separate UDP bind address for QUIC (e.g. :8443 when TCP runs behind a reverse proxy)")
	quicTLSCert := fs.String("quic-tls-cert", strings.TrimSpace(os.Getenv("LEVER_RELAY_QUIC_TLS_CERT")), "TLS certificate PEM file for standalone QUIC listener (auto-reloads on change)")
	quicTLSKey := fs.String("quic-tls-key", strings.TrimSpace(os.Getenv("LEVER_RELAY_QUIC_TLS_KEY")), "TLS private key PEM file for standalone QUIC listener (auto-reloads on change)")

	// Cloud mode settings
	relayID := fs.String("id", strings.TrimSpace(os.Getenv("LEVER_RELAY_ID")), "relay node identifier (e.g. tokyo-1)")
	region := fs.String("region", strings.TrimSpace(os.Getenv("LEVER_RELAY_REGION")), "relay node region (e.g. asia-northeast1)")
	endpoint := fs.String("endpoint", strings.TrimSpace(os.Getenv("LEVER_RELAY_ENDPOINT")), "public HTTPS endpoint advertised to lever-cloud")
	tier := fs.String("tier", envOr("LEVER_RELAY_TIER", "standard"), "relay tier: standard or pro")
	quicPort := fs.Int("quic-port", envInt("LEVER_RELAY_QUIC_PORT", 0), "advertised UDP QUIC port (default bound port or 443)")
	controlPlane := fs.String("control-plane", strings.TrimSpace(os.Getenv("LEVER_RELAY_CONTROL_PLANE")), "lever-cloud control plane origin (e.g. https://api.lever.wang)")
	signingKey := fs.String("signing-key", strings.TrimSpace(os.Getenv("LEVER_RELAY_SIGNING_KEY")), "optional static control-plane Ed25519 public key ([kid:]base64url)")
	internalToken := fs.String("internal-token", strings.TrimSpace(os.Getenv("LEVER_RELAY_INTERNAL_TOKEN")), "shared bearer token for lever-cloud usage reporting and forced disconnect")

	// Standalone mode & shared optional services
	secret := fs.String("secret", strings.TrimSpace(os.Getenv("LEVER_RELAY_SECRET")), "standalone admission secret (auto-generated in data-dir/relay.secret if omitted)")
	dropboxDir := fs.String("dropbox-dir", strings.TrimSpace(os.Getenv("LEVER_RELAY_DROPBOX_DIR")), "directory for encrypted offline dropbox blobs (default <data-dir>/dropbox in standalone; 'none' to disable)")
	corsOrigins := fs.String("cors-origins", strings.TrimSpace(os.Getenv("LEVER_RELAY_CORS_ORIGINS")), "comma-separated allowed browser origins for web-e2ee-v1")
	pushConfig := fs.String("push-config", strings.TrimSpace(os.Getenv("LEVER_RELAY_PUSH_CONFIG")), "optional push.json path for zero-knowledge APNs/FCM push forwarding")
	webDir := fs.String("web-dir", strings.TrimSpace(os.Getenv("LEVER_RELAY_WEB_DIR")), "optional directory containing built zero-knowledge Web workbench static files (e.g. web/dist-cloud)")

	if err := fs.Parse(args); err != nil {
		return err
	}

	switch op {
	case "secret":
		secretVal, created, err := relay.LoadOrCreateSecret(filepath.Join(*dir, "relay.secret"))
		if err != nil {
			return err
		}
		out := map[string]any{
			"secret":  secretVal,
			"created": created,
			"path":    filepath.Join(*dir, "relay.secret"),
		}
		if *tlsSelfSigned {
			if _, pin, err := relay.SelfSignedTLS(filepath.Join(*dir, "relay-tls.key")); err == nil {
				out["tlsPin"] = pin
			}
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetEscapeHTML(false)
		return enc.Encode(out)
	case "serve":
	default:
		return fmt.Errorf("unknown subcommand %q (want serve or secret)", op)
	}

	effectiveMode, err := resolveRelayMode(*mode, *controlPlane, *signingKey)
	if err != nil {
		return err
	}

	if (*tlsCert == "") != (*tlsKey == "") {
		return errors.New("both --tls-cert and --tls-key are required")
	}
	if (*quicTLSCert == "") != (*quicTLSKey == "") {
		return errors.New("both --quic-tls-cert and --quic-tls-key are required")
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

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var pushProv *pushclient.Providers
	if *pushConfig != "" {
		pushProv, err = pushclient.Load(ctx, *pushConfig)
		if err != nil {
			return fmt.Errorf("load push config: %w", err)
		}
	}

	rcfg, _, secretCreated, err := buildRelayConfig(effectiveMode, relayOptions{
		DataDir:       *dir,
		RelayID:       *relayID,
		Region:        *region,
		Endpoint:      *endpoint,
		Tier:          *tier,
		QUICPort:      *quicPort,
		ControlPlane:  *controlPlane,
		SigningKey:    *signingKey,
		InternalToken: *internalToken,
		Secret:        *secret,
		DropboxDir:    *dropboxDir,
		CORSOrigins:   *corsOrigins,
		Push:          pushProv,
	})
	if err != nil {
		return err
	}

	if *turnIP != "" {
		service := &desktopTURN{}
		if err := service.start(*turnIP, *turnListen); err != nil {
			return err
		}
		defer service.server.Close()
		rcfg.IssueTURN = service.issue
	}
	r, err := relay.New(rcfg)
	if err != nil {
		return err
	}
	if err := r.Start(ctx); err != nil {
		return err
	}
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		r.Shutdown(shutCtx)
	}()

	var selfSignedGetCert func(*tls.ClientHelloInfo) (*tls.Certificate, error)
	var selfSignedPin string
	if *tlsSelfSigned {
		selfSignedGetCert, selfSignedPin, err = relay.SelfSignedTLS(filepath.Join(*dir, "relay-tls.key"))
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

	handler := r.Handler()
	if strings.TrimSpace(*webDir) != "" {
		handler = wrapStaticWebWorkbench(handler, strings.TrimSpace(*webDir))
	}

	server := &http.Server{
		Addr:              *listen,
		Handler:           handler,
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       90 * time.Second,
		MaxHeaderBytes:    32 << 10,
	}

	quicAddr := *listen
	if *quicListen != "" {
		quicAddr = *quicListen
	}

	ended := make(chan error, 1)
	go func() {
		startQUIC := func(cfg *tls.Config) {
			go func() {
				if err := r.ServeQUIC(ctx, quicAddr, cfg); err != nil {
					slog.Warn("QUIC relay listener stopped", "addr", quicAddr, "error", err)
				}
			}()
		}
		switch {
		case *domain != "":
			manager := autocert.Manager{
				Prompt:     autocert.AcceptTOS,
				HostPolicy: autocert.HostWhitelist(*domain),
				Cache:      autocert.DirCache(filepath.Join(*dir, "tls")),
			}
			server.TLSConfig = &tls.Config{
				MinVersion:     tls.VersionTLS12,
				GetCertificate: manager.GetCertificate,
				NextProtos:     []string{"h2", "http/1.1", acme.ALPNProto},
			}
			startQUIC(&tls.Config{MinVersion: tls.VersionTLS13, GetCertificate: manager.GetCertificate})
			ended <- server.ListenAndServeTLS("", "")
		case *tlsCert != "":
			reloader := newCertReloader(*tlsCert, *tlsKey)
			server.TLSConfig = &tls.Config{
				MinVersion:     tls.VersionTLS12,
				GetCertificate: reloader.GetCertificate,
				NextProtos:     []string{"h2", "http/1.1"},
			}
			startQUIC(&tls.Config{MinVersion: tls.VersionTLS13, GetCertificate: reloader.GetCertificate})
			ended <- server.ListenAndServeTLS("", "")
		case *tlsSelfSigned:
			server.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: selfSignedGetCert, NextProtos: []string{"h2", "http/1.1"}}
			startQUIC(&tls.Config{MinVersion: tls.VersionTLS13, GetCertificate: selfSignedGetCert})
			ended <- server.ListenAndServeTLS("", "")
		default:
			if *quicTLSCert != "" {
				reloader := newCertReloader(*quicTLSCert, *quicTLSKey)
				startQUIC(&tls.Config{MinVersion: tls.VersionTLS13, GetCertificate: reloader.GetCertificate})
			}
			ended <- server.ListenAndServe()
		}
	}()

	if selfSignedPin != "" {
		fmt.Fprintf(os.Stderr, "Lever Relay (%s) listening on %s (self-signed TLS pin: %s)\n", effectiveMode, *listen, selfSignedPin)
	} else {
		fmt.Fprintf(os.Stderr, "Lever Relay (%s) listening on %s\n", effectiveMode, *listen)
	}
	if effectiveMode == relay.ModeStandalone && secretCreated {
		fmt.Fprintln(os.Stderr, "Generated standalone relay secret. Use the secret subcommand to read it.")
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

func resolveRelayMode(rawMode, controlPlane, signingKey string) (relay.Mode, error) {
	m := strings.ToLower(strings.TrimSpace(rawMode))
	if m == "" {
		if strings.TrimSpace(controlPlane) != "" || strings.TrimSpace(signingKey) != "" {
			return relay.ModeCloud, nil
		}
		return relay.ModeStandalone, nil
	}
	switch relay.Mode(m) {
	case relay.ModeCloud, relay.ModeStandalone:
		return relay.Mode(m), nil
	default:
		return "", fmt.Errorf("unsupported --mode %q (want standalone or cloud)", rawMode)
	}
}

type relayOptions struct {
	DataDir       string
	RelayID       string
	Region        string
	Endpoint      string
	Tier          string
	QUICPort      int
	ControlPlane  string
	SigningKey    string
	InternalToken string
	Secret        string
	DropboxDir    string
	CORSOrigins   string
	Push          *pushclient.Providers
}

func buildRelayConfig(mode relay.Mode, o relayOptions) (relay.Config, string, bool, error) {
	cfg := relay.Config{
		Mode:                 mode,
		RelayID:              o.RelayID,
		Region:               o.Region,
		PublicEndpoint:       o.Endpoint,
		Tier:                 o.Tier,
		AdvertiseQUICPort:    o.QUICPort,
		ControlPlaneOrigin:   o.ControlPlane,
		InternalToken:        o.InternalToken,
		Push:                 o.Push,
		MountLegacyPushAlias: true,
	}
	if o.CORSOrigins != "" {
		for _, part := range strings.Split(o.CORSOrigins, ",") {
			if s := strings.TrimSpace(part); s != "" {
				cfg.CORSOrigins = append(cfg.CORSOrigins, s)
			}
		}
	}
	if o.SigningKey != "" {
		keys, err := parseStaticSigningKeys(o.SigningKey)
		if err != nil {
			return cfg, "", false, fmt.Errorf("--signing-key: %w", err)
		}
		cfg.SigningKeys = keys
	}

	var secretVal string
	var created bool
	switch mode {
	case relay.ModeStandalone:
		if o.Secret != "" {
			cfg.Secret = o.Secret
			secretVal = o.Secret
		} else {
			s, isNew, err := relay.LoadOrCreateSecret(filepath.Join(o.DataDir, "relay.secret"))
			if err != nil {
				return cfg, "", false, fmt.Errorf("load standalone relay secret: %w", err)
			}
			cfg.Secret = s
			secretVal = s
			created = isNew
		}
		switch strings.ToLower(strings.TrimSpace(o.DropboxDir)) {
		case "":
			cfg.DropboxDir = filepath.Join(o.DataDir, "dropbox")
		case "none", "off", "false":
			cfg.DropboxDir = ""
		default:
			cfg.DropboxDir = o.DropboxDir
		}
	case relay.ModeCloud:
		if strings.ToLower(strings.TrimSpace(o.DropboxDir)) != "none" && strings.TrimSpace(o.DropboxDir) != "" {
			cfg.DropboxDir = o.DropboxDir
		}
	}
	return cfg, secretVal, created, nil
}

func parseStaticSigningKeys(raw string) (map[string]ed25519.PublicKey, error) {
	out := map[string]ed25519.PublicKey{}
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		kid := "k1"
		keyStr := entry
		if k, v, ok := strings.Cut(entry, ":"); ok && strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
			kid = strings.TrimSpace(k)
			keyStr = strings.TrimSpace(v)
		}
		pub, err := relay.ParseEd25519PublicKey(keyStr)
		if err != nil {
			return nil, err
		}
		out[kid] = pub
	}
	if len(out) == 0 {
		return nil, errors.New("no valid signing keys provided")
	}
	return out, nil
}

func parseEnvBool(key string) bool {
	v := strings.TrimSpace(os.Getenv(key))
	return strings.EqualFold(v, "true") || v == "1"
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return fallback
	}
	return n
}

// certReloader dynamically loads and caches a PEM certificate/key pair,
// checking file mtimes periodically so certs managed by an external reverse
// proxy (e.g. Caddy) reload automatically with zero downtime.
type certReloader struct {
	certPath      string
	keyPath       string
	checkInterval time.Duration

	mu          sync.Mutex
	cert        *tls.Certificate
	certModTime time.Time
	keyModTime  time.Time
	lastCheck   time.Time
}

func newCertReloader(certPath, keyPath string) *certReloader {
	r := &certReloader{
		certPath:      certPath,
		keyPath:       keyPath,
		checkInterval: 10 * time.Second,
	}
	// Best-effort eager load; if the external proxy hasn't finished initial ACME
	// issuance yet, GetCertificate will load it cleanly on the first handshake.
	_, _ = r.loadLocked()
	return r
}

func (r *certReloader) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cert != nil && time.Since(r.lastCheck) < r.checkInterval {
		return r.cert, nil
	}
	return r.loadLocked()
}

func (r *certReloader) loadLocked() (*tls.Certificate, error) {
	r.lastCheck = time.Now()
	certInfo, err := os.Stat(r.certPath)
	if err != nil {
		if r.cert != nil {
			return r.cert, nil
		}
		return nil, fmt.Errorf("stat tls cert %s: %w", r.certPath, err)
	}
	keyInfo, err := os.Stat(r.keyPath)
	if err != nil {
		if r.cert != nil {
			return r.cert, nil
		}
		return nil, fmt.Errorf("stat tls key %s: %w", r.keyPath, err)
	}
	if r.cert != nil && certInfo.ModTime().Equal(r.certModTime) && keyInfo.ModTime().Equal(r.keyModTime) {
		return r.cert, nil
	}
	pair, err := tls.LoadX509KeyPair(r.certPath, r.keyPath)
	if err != nil {
		if r.cert != nil {
			slog.Warn("TLS cert reload failed; keeping previous certificate", "cert", r.certPath, "error", err)
			return r.cert, nil
		}
		return nil, fmt.Errorf("load tls keypair: %w", err)
	}
	r.cert = &pair
	r.certModTime = certInfo.ModTime()
	r.keyModTime = keyInfo.ModTime()
	return r.cert, nil
}

func wrapStaticWebWorkbench(relayHandler http.Handler, dir string) http.Handler {
	cleanDir := filepath.Clean(dir)
	entryFile := filepath.Join(cleanDir, "cloud.html")
	if _, err := os.Stat(entryFile); err != nil {
		entryFile = filepath.Join(cleanDir, "index.html")
	}
	fsHandler := http.FileServer(http.Dir(cleanDir))

	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		p := req.URL.Path
		if strings.HasPrefix(p, "/relay/") || p == "/health" || p == "/healthz" || strings.HasPrefix(p, "/api/") {
			relayHandler.ServeHTTP(w, req)
			return
		}
		if req.Method != http.MethodGet && req.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		if p == "/sw.js" {
			w.Header().Set("Service-Worker-Allowed", "/")
			w.Header().Set("Cache-Control", "no-cache")
		}
		if p != "/" {
			rel := strings.TrimPrefix(filepath.Clean("/"+p), "/")
			full := filepath.Join(cleanDir, rel)
			if st, err := os.Stat(full); err == nil && !st.IsDir() {
				fsHandler.ServeHTTP(w, req)
				return
			}
		}
		http.ServeFile(w, req, entryFile)
	})
}
