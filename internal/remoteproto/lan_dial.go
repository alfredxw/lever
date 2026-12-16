package remoteproto

import (
	"context"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"net"
	"time"
)

var lanTLSSessionCache = tls.NewLRUClientSessionCache(64)

const defaultRouteHeadStart = 80 * time.Millisecond

func isLocalLANIP(ip net.IP) bool {
	if ip == nil || ip.IsLoopback() || ip.IsUnspecified() {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		if v4.IsPrivate() || v4.IsLinkLocalUnicast() {
			return true
		}
		// RFC 6598 CGNAT (100.64.0.0/10), widely used by corporate Wi-Fi and overlay LANs.
		return v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127
	}
	return ip.IsPrivate() || ip.IsLinkLocalUnicast()
}

func parseLANTargetIP(targetAddr string) net.IP {
	host, _, err := net.SplitHostPort(targetAddr)
	if err != nil {
		return nil
	}
	ip := net.ParseIP(host)
	if !isLocalLANIP(ip) {
		return nil
	}
	return ip
}

// LANDialer returns a TCP dialer optionally scoped to a specific OS network
// interface index (0 uses the default routing table).
func LANDialer(timeout time.Duration, ifaceIndex int) *net.Dialer {
	d := &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
	if ifaceIndex > 0 {
		d.Control = bindInterfaceControl(ifaceIndex)
	}
	return d
}

// LANTLSConfig returns the TLS 1.3 leaf-pinned config for a Lever LAN Host.
// When expectedPub is nil, any valid self-signed Ed25519 leaf is accepted
// (used during /identity probing before Argon2id key-tag verification).
func LANTLSConfig(expectedPub []byte) *tls.Config {
	var pinned []byte
	if len(expectedPub) > 0 {
		pinned = append([]byte(nil), expectedPub...)
	}
	cfg := &tls.Config{
		MinVersion:         tls.VersionTLS13,
		InsecureSkipVerify: true,
		VerifyConnection: func(cs tls.ConnectionState) error {
			_, err := PeerCertificate(cs, pinned)
			return err
		},
	}
	if len(pinned) > 0 {
		// Unique per-host SNI key enables safe TLS 1.3 session resumption across
		// reconnects without colliding tickets between different pinned hosts.
		cfg.ServerName = hex.EncodeToString(pinned) + ".lever.local"
		cfg.ClientSessionCache = lanTLSSessionCache
	}
	return cfg
}

// VerifyLANTLS establishes a TLS 1.3 connection to addr, verifies its Ed25519
// leaf certificate against expectedPub, and returns the winning OS interface
// index (0 for default routing, >0 for a physical LAN interface via IP_BOUND_IF).
//
// The default routing table is attempted first so normal LAN and Tailscale/VPN
// remote peers succeed without extra sockets. If the default path fails early
// (for example, a mobile proxy TUN intercepting 100.64.0.0/10 and closing with
// EOF) or stalls briefly, physical LAN interfaces are raced in parallel.
func VerifyLANTLS(ctx context.Context, addr string, expectedPub []byte, timeout time.Duration) (int, error) {
	ifaces := LANInterfaceIndices(addr)
	dial := func(dialCtx context.Context, target string, ifaceIndex int) error {
		dialer := tls.Dialer{
			NetDialer: LANDialer(timeout, ifaceIndex),
			Config:    LANTLSConfig(expectedPub),
		}
		conn, err := dialer.DialContext(dialCtx, "tcp", target)
		if err != nil {
			return err
		}
		_ = conn.Close()
		return nil
	}
	return verifyLANTLSWith(ctx, addr, ifaces, defaultRouteHeadStart, dial)
}

func verifyLANTLSWith(
	ctx context.Context,
	addr string,
	ifaces []int,
	headStart time.Duration,
	dial func(ctx context.Context, addr string, ifaceIndex int) error,
) (int, error) {
	if len(ifaces) == 0 {
		return 0, dial(ctx, addr, 0)
	}
	probeCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	type attemptResult struct {
		iface int
		err   error
	}
	results := make(chan attemptResult, 1+len(ifaces))
	go func() {
		results <- attemptResult{iface: 0, err: dial(probeCtx, addr, 0)}
	}()

	var (
		firstErr    error
		mismatchErr error
		remaining   = 1
	)
	timer := time.NewTimer(headStart)
	select {
	case res := <-results:
		timer.Stop()
		remaining--
		if res.err == nil {
			cancel()
			return res.iface, nil
		}
		firstErr = res.err
		if errors.Is(res.err, ErrHostIdentityMismatch) {
			mismatchErr = res.err
		}
	case <-timer.C:
	case <-ctx.Done():
		timer.Stop()
		return 0, ctx.Err()
	}

	for _, idx := range ifaces {
		remaining++
		iface := idx
		go func() {
			results <- attemptResult{iface: iface, err: dial(probeCtx, addr, iface)}
		}()
	}

	for remaining > 0 {
		select {
		case res := <-results:
			remaining--
			if res.err == nil {
				cancel()
				return res.iface, nil
			}
			if errors.Is(res.err, ErrHostIdentityMismatch) && mismatchErr == nil {
				mismatchErr = res.err
			}
			if firstErr == nil {
				firstErr = res.err
			}
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	if mismatchErr != nil {
		return 0, mismatchErr
	}
	if firstErr != nil {
		return 0, firstErr
	}
	return 0, errors.New("Host unreachable")
}
