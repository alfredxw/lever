package remoteproto

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"strings"
	"testing"
	"time"
)

func testLeafCert(t *testing.T, notBefore, notAfter time.Time) (*x509.Certificate, string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Lever Hub"},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pin, err := PublicKeySPKIPin(&priv.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	if got := CertSPKIPin(cert); got != pin {
		t.Fatalf("CertSPKIPin=%q != PublicKeySPKIPin=%q", got, pin)
	}
	return cert, pin
}

func TestTLSPinValidationAndVerification(t *testing.T) {
	now := time.Now()
	leaf, pin := testLeafCert(t, now.Add(-time.Hour), now.Add(time.Hour))
	_, otherPin := testLeafCert(t, now.Add(-time.Hour), now.Add(time.Hour))

	if !ValidTLSPin(pin) {
		t.Fatalf("expected valid pin: %q", pin)
	}
	for _, bad := range []string{"", "short", pin + "=", strings.Repeat("!", 43)} {
		if ValidTLSPin(bad) {
			t.Fatalf("expected invalid pin: %q", bad)
		}
	}

	if err := VerifyPinnedPeerCert(tls.ConnectionState{PeerCertificates: []*x509.Certificate{leaf}}, pin); err != nil {
		t.Fatalf("expected valid leaf verification, got %v", err)
	}
	if err := VerifyPinnedPeerCert(tls.ConnectionState{PeerCertificates: []*x509.Certificate{leaf}}, otherPin); err == nil {
		t.Fatal("expected mismatch error for different pin")
	}
	if err := VerifyPinnedPeerCert(tls.ConnectionState{}, pin); err == nil {
		t.Fatal("expected error when no peer certificate is presented")
	}

	expired, expiredPin := testLeafCert(t, now.Add(-2*time.Hour), now.Add(-time.Minute))
	if err := VerifyPinnedPeerCert(tls.ConnectionState{PeerCertificates: []*x509.Certificate{expired}}, expiredPin); err == nil {
		t.Fatal("expected error for expired pinned certificate")
	}
}
