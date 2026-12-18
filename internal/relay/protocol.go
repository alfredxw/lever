// Package relay implements Lever's zero-knowledge blind stream relay,
// supporting both Lever Cloud (stateless EdDSA ticket verification + usage
// reporting) and standalone self-hosted deployments (static admission secret
// + optional encrypted offline dropbox and blind push forwarding).
//
// Zero-knowledge invariants:
//   - Relay never terminates end-to-end TLS/WebCrypto encryption or inspects
//     business payloads (chat messages, code, files, terminal streams).
//   - Relay has no SQLite database, no user passwords, and no push seal_keys.
package relay

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"time"
)

const (
	// QUICALPN identifies Lever's zero-knowledge blind relay protocol over QUIC.
	QUICALPN = "lever-relay/1"

	// ProtocolMTLS carries native end-to-end TLS 1.3 (mTLS / pinned TLS) streams.
	ProtocolMTLS = "mtls-v1"
	// ProtocolWebE2EE carries browser WebCrypto end-to-end encrypted streams.
	ProtocolWebE2EE = "web-e2ee-v1"

	// SubprotocolTicketPrefix allows browser WebSocket clients to present a
	// short-lived ticket via Sec-WebSocket-Protocol instead of URL query strings.
	SubprotocolTicketPrefix = "lever-ticket."

	// ActionHost registers a Host reverse tunnel with the relay.
	ActionHost = "host"
	// ActionConnect opens a blind stream bridged to an online target Host.
	ActionConnect = "connect"

	// StandaloneAccountID is the fixed single-tenant namespace used in standalone mode.
	StandaloneAccountID = "standalone"

	maxPreambleBytes = 4 << 10
)

// ControlFrame is exchanged over Stream #1 of a Host tunnel strictly for
// transport lifecycle signaling (never business content).
type ControlFrame struct {
	Type           string `json:"type"` // "hello" | "ping" | "pong" | "dropbox_notify" | "devices_changed" | "revoke"
	RelayID        string `json:"relayId,omitempty"`
	HostID         string `json:"hostId,omitempty"`
	MaxBytes       int64  `json:"maxBytes,omitempty"`
	DropboxEnabled bool   `json:"dropboxEnabled,omitempty"`
	PushEnabled    bool   `json:"pushEnabled,omitempty"`
	PendingDropbox int    `json:"pendingDropbox,omitempty"`
	Reason         string `json:"reason,omitempty"`
	Timestamp      int64  `json:"ts,omitempty"`
}

// QUICHandshake is sent on Stream #1 of a QUIC connection negotiated with QUICALPN.
type QUICHandshake struct {
	Action       string `json:"action"`                 // "host" | "connect"
	Ticket       string `json:"ticket"`                 // EdDSA JWT (cloud) or shared secret (standalone)
	DeviceID     string `json:"deviceId,omitempty"`     // Standalone mode caller device ID
	TargetHostID string `json:"targetHostId,omitempty"` // Standalone mode connect target host ID
	Protocol     string `json:"protocol,omitempty"`     // "mtls-v1" | "web-e2ee-v1"
}

// QUICReply is the Relay's response to QUICHandshake on Stream #1.
type QUICReply struct {
	OK      bool   `json:"ok"`
	Status  int    `json:"status,omitempty"`
	Error   string `json:"error,omitempty"`
	RelayID string `json:"relayId,omitempty"`
}

// StreamPreamble is a single tiny length-prefixed JSON header written by the
// Relay onto each newly opened Host stream before blind byte-stream bridging
// begins. Hosts use it strictly for protocol dispatch; authorization always
// happens cryptographically inside the end-to-end encrypted handshake.
type StreamPreamble struct {
	Version        int    `json:"v"`
	AccountID      string `json:"accountId"`
	ClientDeviceID string `json:"clientDeviceId"`
	Protocol       string `json:"protocol"`
}

// WritePreamble writes a length-prefixed StreamPreamble to w.
func WritePreamble(w io.Writer, p StreamPreamble) error {
	if p.Version == 0 {
		p.Version = 1
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if len(raw) > maxPreambleBytes {
		return fmt.Errorf("stream preamble exceeds %d bytes", maxPreambleBytes)
	}
	frame := make([]byte, 2+len(raw))
	binary.BigEndian.PutUint16(frame[:2], uint16(len(raw)))
	copy(frame[2:], raw)
	_, err = w.Write(frame)
	return err
}

// ReadPreamble reads a length-prefixed StreamPreamble from r.
func ReadPreamble(r io.Reader) (StreamPreamble, error) {
	var p StreamPreamble
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return p, err
	}
	n := int(binary.BigEndian.Uint16(hdr[:]))
	if n == 0 || n > maxPreambleBytes {
		return p, errors.New("invalid stream preamble length")
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return p, err
	}
	if err := json.Unmarshal(buf, &p); err != nil {
		return p, err
	}
	if p.Version != 1 {
		return p, fmt.Errorf("unsupported stream preamble version %d", p.Version)
	}
	return p, nil
}

func setConnDeadline(c net.Conn, d time.Duration) {
	if d > 0 {
		_ = c.SetDeadline(time.Now().Add(d))
	} else {
		_ = c.SetDeadline(time.Time{})
	}
}
