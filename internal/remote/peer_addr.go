package remote

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const peerAddrFileName = "peer.addr"

// PeerAddrRecord records the locally dialable peer TLS endpoint of a running
// resident `lever serve` process so `lever serve --stdio` can bridge SSH
// connections to it without tearing down active Agents on disconnect.
type PeerAddrRecord struct {
	PID       int      `json:"pid"`
	NodeID    string   `json:"nodeId"`
	LocalAddr string   `json:"localAddr"`
	Advertise string   `json:"advertise,omitempty"`
	LANAddrs  []string `json:"lanAddrs,omitempty"`
	UpdatedAt int64    `json:"updatedAt"`
}

// PeerAddrPath returns the metadata file path inside a Lever data directory.
func PeerAddrPath(dataDir string) string {
	return filepath.Join(dataDir, peerAddrFileName)
}

// WritePeerAddr atomically writes the active peer listener info for dataDir.
func WritePeerAddr(dataDir string, rec PeerAddrRecord) error {
	if strings.TrimSpace(dataDir) == "" || strings.TrimSpace(rec.LocalAddr) == "" {
		return nil
	}
	if rec.PID == 0 {
		rec.PID = os.Getpid()
	}
	if rec.UpdatedAt == 0 {
		rec.UpdatedAt = time.Now().Unix()
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	path := PeerAddrPath(dataDir)
	tmp := path + ".tmp." + strconv.Itoa(os.Getpid())
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// ReadPeerAddr reads the saved resident peer listener record for dataDir.
func ReadPeerAddr(dataDir string) (PeerAddrRecord, error) {
	var rec PeerAddrRecord
	raw, err := os.ReadFile(PeerAddrPath(dataDir))
	if err != nil {
		return rec, err
	}
	err = json.Unmarshal(raw, &rec)
	return rec, err
}

// ClearPeerAddr removes peer.addr if it still belongs to the current process.
func ClearPeerAddr(dataDir string) {
	if strings.TrimSpace(dataDir) == "" {
		return
	}
	rec, err := ReadPeerAddr(dataDir)
	if err != nil || rec.PID != os.Getpid() {
		return
	}
	_ = os.Remove(PeerAddrPath(dataDir))
}

// localDialAddr converts a bound TCP listener address into a loopback address
// reachable from a co-located `lever serve --stdio` bridge process.
func localDialAddr(ln net.Listener) string {
	if ln == nil {
		return ""
	}
	tcp, ok := ln.Addr().(*net.TCPAddr)
	if !ok || tcp.Port <= 0 {
		return ""
	}
	if tcp.IP != nil && tcp.IP.IsLoopback() {
		return net.JoinHostPort(tcp.IP.String(), strconv.Itoa(tcp.Port))
	}
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(tcp.Port))
}
