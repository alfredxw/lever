package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lever/internal/relay"
)

func writeSelfSignedPair(t *testing.T, certPath, keyPath, cn string, serial int64) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("gen key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(serial),
		Subject:      pkix.Name{CommonName: cn},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	if err := os.WriteFile(certPath, certPEM, 0o600); err != nil {
		t.Fatalf("write cert: %v", err)
	}
	if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}
}

func TestCertReloaderLazyLoadAndHotReload(t *testing.T) {
	dir := t.TempDir()
	certPath := filepath.Join(dir, "relay.crt")
	keyPath := filepath.Join(dir, "relay.key")

	// Starts safely even if Caddy has not finished writing the cert yet.
	r := newCertReloader(certPath, keyPath)
	r.checkInterval = 0
	if _, err := r.GetCertificate(&tls.ClientHelloInfo{}); err == nil {
		t.Fatal("expected error before cert files exist")
	}

	writeSelfSignedPair(t, certPath, keyPath, "v1.relay.test", 1)
	c1, err := r.GetCertificate(&tls.ClientHelloInfo{})
	if err != nil {
		t.Fatalf("initial GetCertificate: %v", err)
	}
	x1, err := x509.ParseCertificate(c1.Certificate[0])
	if err != nil || x1.Subject.CommonName != "v1.relay.test" {
		t.Fatalf("expected v1 cert, got %v err=%v", x1, err)
	}

	// Replace cert with newer mtime and ensure hot reload picks it up.
	writeSelfSignedPair(t, certPath, keyPath, "v2.relay.test", 2)
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(certPath, future, future)
	_ = os.Chtimes(keyPath, future, future)

	c2, err := r.GetCertificate(&tls.ClientHelloInfo{})
	if err != nil {
		t.Fatalf("reloaded GetCertificate: %v", err)
	}
	x2, err := x509.ParseCertificate(c2.Certificate[0])
	if err != nil || x2.Subject.CommonName != "v2.relay.test" {
		t.Fatalf("expected v2 cert after hot reload, got %v err=%v", x2, err)
	}
}

// TestRelayBinaryHasNoHubOrSQLiteDependencies ensures cmd/lever-relay stays
// completely decoupled from legacy internal/hub and SQLite.
func TestRelayBinaryHasNoHubOrSQLiteDependencies(t *testing.T) {
	out, err := exec.CommandContext(t.Context(), "go", "list", "-deps", "lever/cmd/lever-relay").CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v: %s", err, out)
	}
	for _, pkg := range strings.Fields(string(out)) {
		switch pkg {
		case "lever/internal/hub", "modernc.org/sqlite", "github.com/centrifugal/centrifuge":
			t.Errorf("cmd/lever-relay must not depend on %s", pkg)
		}
	}
}

func TestStandaloneConfigAutoSecretAndDropbox(t *testing.T) {
	dir := t.TempDir()
	mode, err := resolveRelayMode("", "", "")
	if err != nil || mode != relay.ModeStandalone {
		t.Fatalf("default mode = %q, %v; want standalone", mode, err)
	}
	cfg, sec, created, err := buildRelayConfig(mode, relayOptions{DataDir: dir})
	if err != nil || !created || len(sec) < 32 {
		t.Fatalf("buildRelayConfig standalone: secLen=%d created=%v err=%v", len(sec), created, err)
	}
	if cfg.DropboxDir != filepath.Join(dir, "dropbox") {
		t.Fatalf("unexpected default dropbox dir: %q", cfg.DropboxDir)
	}
}
