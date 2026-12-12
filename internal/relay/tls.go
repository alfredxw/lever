package relay

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	p "lever/internal/remoteproto"
)

// LoadOrCreateSecret reads a persistent standalone relay secret from path or
// generates a fresh 32-byte URL-safe random secret (0600) if missing.
func LoadOrCreateSecret(path string) (secret string, created bool, err error) {
	if raw, err := os.ReadFile(path); err == nil {
		s := strings.TrimSpace(string(raw))
		if len(s) >= 16 {
			return s, false, nil
		}
	}
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", false, err
	}
	secret = base64.RawURLEncoding.EncodeToString(b[:])
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return "", false, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(secret+"\n"), 0600); err != nil {
		return "", false, err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return "", false, err
	}
	return secret, true, nil
}

// SelfSignedTLS loads or generates a persistent ECDSA P-256 key in keyPath and
// returns an auto-rotating GetCertificate callback along with its stable SPKI
// SHA-256 pin. Unlike Hub's TLS helper, it requires no SQLite database.
func SelfSignedTLS(keyPath string) (func(*tls.ClientHelloInfo) (*tls.Certificate, error), string, error) {
	priv, err := loadOrCreateTLSKey(keyPath)
	if err != nil {
		return nil, "", err
	}
	pin, err := p.PublicKeySPKIPin(&priv.PublicKey)
	if err != nil {
		return nil, "", err
	}
	cert, rotateAt, err := issueRelaySelfSignedCert(priv)
	if err != nil {
		return nil, "", err
	}
	var mu sync.Mutex
	return func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
		mu.Lock()
		defer mu.Unlock()
		if time.Now().After(rotateAt) {
			if fresh, nextRotate, err := issueRelaySelfSignedCert(priv); err == nil {
				cert = fresh
				rotateAt = nextRotate
			}
		}
		return cert, nil
	}, pin, nil
}

func loadOrCreateTLSKey(path string) (*ecdsa.PrivateKey, error) {
	if raw, err := os.ReadFile(path); err == nil {
		block, _ := pem.Decode(raw)
		if block == nil {
			return nil, errors.New("invalid relay TLS key PEM")
		}
		parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, err
		}
		priv, ok := parsed.(*ecdsa.PrivateKey)
		if !ok {
			return nil, errors.New("relay TLS key must be ECDSA")
		}
		return priv, nil
	}
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	data := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return nil, err
	}
	return priv, nil
}

func issueRelaySelfSignedCert(priv *ecdsa.PrivateKey) (*tls.Certificate, time.Time, error) {
	sn, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, time.Time{}, err
	}
	dns, ips := collectRelaySANs()
	now := time.Now()
	leaf := x509.Certificate{
		SerialNumber:          sn,
		Subject:               pkix.Name{CommonName: "Lever Relay"},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.Add(90 * 24 * time.Hour),
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:              dns,
		IPAddresses:           ips,
	}
	der, err := x509.CreateCertificate(rand.Reader, &leaf, &leaf, &priv.PublicKey, priv)
	if err != nil {
		return nil, time.Time{}, err
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}, now.Add(60 * 24 * time.Hour), nil
}

func collectRelaySANs() ([]string, []net.IP) {
	dns := []string{"localhost"}
	if host, err := os.Hostname(); err == nil {
		host = strings.TrimSpace(host)
		if host != "" && host != "localhost" {
			dns = append(dns, host)
		}
	}
	ips := []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")}
	seen := map[string]bool{"127.0.0.1": true, "::1": true}
	ifaces, err := net.Interfaces()
	if err != nil {
		return dns, ips
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ip, _, err := net.ParseCIDR(addr.String())
			if err != nil || ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
				continue
			}
			if v4 := ip.To4(); v4 != nil {
				ip = v4
			}
			key := ip.String()
			if !seen[key] {
				seen[key] = true
				ips = append(ips, ip)
			}
		}
	}
	return dns, ips
}
