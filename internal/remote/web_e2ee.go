package remote

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"lever/internal/model"
	"lever/internal/relay"
	p "lever/internal/remoteproto"
)

const (
	webE2EEProtocolVersion        = 2
	webE2EEMaxFrameBytes          = 16 << 20 // 16 MiB encrypted frame ceiling
	webE2EEMaxHandshakeBytes      = 64 << 10 // 64 KiB pre-auth handshake frame ceiling
	webE2EEChunkBytes             = 64 << 10 // 64 KiB streaming HTTP body chunks
	webE2EEWriteBatchBytes        = 128 << 10
	webE2EEReuseBufMaxCap         = 256 << 10
	webE2EEGzipMinBytes           = 2 << 10 // Compress eligible JSON/text responses >= 2 KiB
	webE2EEReadDeadlineRefresh    = 5 * time.Second
	webE2EEHandshakeTimeout       = 10 * time.Second
	webE2EEIdleReadTimeout        = 120 * time.Second
	webE2EEWriteTimeout           = 15 * time.Second
	webE2EEMaxInflightReqs     = 16
	webE2EEMaxOpenWS           = 16
	webE2EECtrlQueueMaxFrames  = 256
	webE2EECtrlQueueMaxBytes   = 1 << 20  // 1 MiB control lane cap
	webE2EEDataQueueMaxBytes   = 4 << 20  // 4 MiB data lane cap (aligned with Centrifuge)
	webE2EEMaxReqBodyBytes     = 64 << 20 // 64 MiB max streaming HTTP request upload
	webE2EEMaxReqBufferedBytes = 2 << 20  // 2 MiB unread request body buffer per stream
	webE2EEWSInboundCap        = 128

	webE2EEDomain  = "lever-web-e2ee-v2"
	webE2EEInfoC2S = "lever-web-e2ee-c2s-v2"
	webE2EEInfoS2C = "lever-web-e2ee-s2c-v2"

	webE2EEGoAwayShutdown     = 1001
	webE2EEGoAwayRevoked      = 4401
	webE2EEGoAwayPolicyDenied = 4403
	webE2EEGoAwaySlowClient   = 4408
	webE2EEGoAwayInternal     = 4500

	webE2EEFramePing      byte = 0x01
	webE2EEFramePong      byte = 0x02
	webE2EEFrameGoAway    byte = 0x03
	webE2EEFrameReqHead   byte = 0x10
	webE2EEFrameReqBody   byte = 0x11
	webE2EEFrameResHead   byte = 0x12
	webE2EEFrameResBody   byte = 0x13
	webE2EEFrameStreamRst byte = 0x14
	webE2EEFrameWSOpen    byte = 0x20
	webE2EEFrameWSOpenOK  byte = 0x21
	webE2EEFrameWSFrame   byte = 0x22
	webE2EEFrameWSClose   byte = 0x23

	webE2EEFlagFIN      byte = 0x01
	webE2EEFlagWSText   byte = 0x01
	webE2EEFlagWSBinary byte = 0x02

	webE2EEMuxHeaderBytes = 6
)

type webE2EEClientHello struct {
	Version            int    `json:"v"`
	ClientEphemeralPub string `json:"clientEphemeralPub"` // 65-byte uncompressed P-256 point, base64url
	ClientNonce        string `json:"clientNonce"`        // 32-byte random nonce, base64url
	AuthMode           string `json:"authMode"`           // "grant" | "cloud_ephemeral" | "pair_e2ee"
	Grant              string `json:"grant,omitempty"`
	AccountID          string `json:"accountId,omitempty"`
	DeviceID           string `json:"deviceId,omitempty"`
	Name               string `json:"name,omitempty"`
	PublicKey          string `json:"publicKey,omitempty"` // 32-byte Ed25519 pubkey, base64url
	Code               string `json:"code,omitempty"`
	Timestamp          int64  `json:"timestamp,omitempty"`
	Signature          string `json:"signature,omitempty"` // 64-byte Ed25519 signature over client transcript, base64url
}

// webE2EEClientAuth is sent as the first encrypted c2s AES-256-GCM frame (seq=1)
// during a 2-phase "pair_e2ee" handshake so one-time pairing codes and browser
// identity metadata are never exposed in plaintext to the blind relay.
type webE2EEClientAuth struct {
	DeviceID  string `json:"deviceId"`
	Name      string `json:"name,omitempty"`
	PublicKey string `json:"publicKey"` // 32-byte Ed25519 pubkey, base64url
	Code      string `json:"code"`
	Signature string `json:"signature"` // 64-byte Ed25519 signature over client auth transcript, base64url
}

// webE2EEServerAuth is the encrypted s2c AES-256-GCM response (seq=1) to
// webE2EEClientAuth during a 2-phase "pair_e2ee" handshake.
type webE2EEServerAuth struct {
	OK     bool   `json:"ok"`
	Status int    `json:"status,omitempty"`
	Error  string `json:"error,omitempty"`
}

// webE2EEServerHello carries only cryptographic handshake material in plaintext;
// all host metadata (hostname, LAN hints, NodeDescriptor, grants) stays inside
// the AES-256-GCM encrypted channel so the blind relay learns nothing.
type webE2EEServerHello struct {
	OK               bool   `json:"ok"`
	Status           int    `json:"status,omitempty"`
	Error            string `json:"error,omitempty"`
	HostID           string `json:"hostId,omitempty"`
	SpaceID          string `json:"spaceId,omitempty"`
	HostEphemeralPub string `json:"hostEphemeralPub,omitempty"`
	ServerNonce      string `json:"serverNonce,omitempty"`
	Signature        string `json:"signature,omitempty"` // Ed25519 signature over full transcript
}

type webE2EEMuxFrame struct {
	typ      byte
	flags    byte
	streamID uint32
	payload  []byte
}

type webE2EEReqHead struct {
	Method  string            `json:"method"`
	Path    string            `json:"path"`
	Headers map[string]string `json:"headers,omitempty"`
}

type webE2EEResHead struct {
	Status  int                 `json:"status"`
	Headers map[string][]string `json:"headers,omitempty"`
}

type webE2EEStreamRst struct {
	Status int    `json:"status,omitempty"`
	Error  string `json:"error,omitempty"`
}

type webE2EEGoAway struct {
	Code   int    `json:"code"`
	Reason string `json:"reason,omitempty"`
}

type webE2EEWSOpen struct {
	Path      string   `json:"path"`
	Protocols []string `json:"protocols,omitempty"`
}

type webE2EEWSOpenOK struct {
	Protocol string `json:"protocol,omitempty"`
}

func appendTranscriptField(dst []byte, s string) []byte {
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(s)))
	dst = append(dst, hdr[:]...)
	return append(dst, s...)
}

func buildWebE2EEClientTranscript(hostID string, ch webE2EEClientHello) []byte {
	ts := ""
	if ch.Timestamp != 0 {
		ts = strconv.FormatInt(ch.Timestamp, 10)
	}
	var buf []byte
	buf = appendTranscriptField(buf, webE2EEDomain)
	buf = appendTranscriptField(buf, "client")
	buf = appendTranscriptField(buf, ch.AuthMode)
	buf = appendTranscriptField(buf, hostID)
	buf = appendTranscriptField(buf, ch.ClientEphemeralPub)
	buf = appendTranscriptField(buf, ch.ClientNonce)
	buf = appendTranscriptField(buf, ch.AccountID)
	buf = appendTranscriptField(buf, ch.DeviceID)
	buf = appendTranscriptField(buf, ch.PublicKey)
	buf = appendTranscriptField(buf, ch.Grant)
	buf = appendTranscriptField(buf, ch.Code)
	buf = appendTranscriptField(buf, ts)
	return buf
}

func buildWebE2EEFullTranscript(clientTranscript []byte, spaceID, hostEphPub, serverNonce string) []byte {
	buf := make([]byte, 0, len(clientTranscript)+len(spaceID)+len(hostEphPub)+len(serverNonce)+32)
	buf = append(buf, clientTranscript...)
	buf = appendTranscriptField(buf, "server")
	buf = appendTranscriptField(buf, spaceID)
	buf = appendTranscriptField(buf, hostEphPub)
	buf = appendTranscriptField(buf, serverNonce)
	return buf
}

func buildWebE2EEClientAuthTranscript(fullTranscript []byte, auth webE2EEClientAuth) []byte {
	buf := make([]byte, 0, len(fullTranscript)+len(auth.DeviceID)+len(auth.PublicKey)+len(auth.Code)+32)
	buf = append(buf, fullTranscript...)
	buf = appendTranscriptField(buf, "client_auth")
	buf = appendTranscriptField(buf, auth.DeviceID)
	buf = appendTranscriptField(buf, auth.PublicKey)
	buf = appendTranscriptField(buf, auth.Code)
	return buf
}

func deriveWebE2EEKeys(sharedSecret, fullTranscript []byte) (c2sKey, s2cKey []byte, err error) {
	salt := sha256.Sum256(fullTranscript)
	c2sKey, err = hkdf.Key(sha256.New, sharedSecret, salt[:], webE2EEInfoC2S, 32)
	if err != nil {
		return nil, nil, err
	}
	s2cKey, err = hkdf.Key(sha256.New, sharedSecret, salt[:], webE2EEInfoS2C, 32)
	if err != nil {
		return nil, nil, err
	}
	return c2sKey, s2cKey, nil
}

func makeWebE2EEAEAD(key []byte) (cipher.AEAD, error) {
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(blk)
}

func readWebE2EEFrameInto(r io.Reader, buf []byte) ([]byte, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return buf, err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n == 0 || n > webE2EEMaxFrameBytes {
		return buf, fmt.Errorf("invalid web-e2ee frame length %d", n)
	}
	if cap(buf) < int(n) {
		buf = make([]byte, n)
	} else {
		buf = buf[:n]
	}
	if _, err := io.ReadFull(r, buf); err != nil {
		return buf, err
	}
	return buf, nil
}

func readWebE2EEFrameLimit(r io.Reader, maxBytes int) ([]byte, error) {
	if maxBytes <= 0 || maxBytes > webE2EEMaxFrameBytes {
		maxBytes = webE2EEMaxFrameBytes
	}
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n == 0 || uint64(n) > uint64(maxBytes) {
		return nil, fmt.Errorf("invalid web-e2ee frame length %d", n)
	}
	buf, err := io.ReadAll(io.LimitReader(r, int64(n)))
	if err != nil {
		return nil, err
	}
	if uint64(len(buf)) != uint64(n) {
		return nil, io.ErrUnexpectedEOF
	}
	return buf, nil
}

func readWebE2EEFrame(r io.Reader) ([]byte, error) {
	return readWebE2EEFrameInto(r, nil)
}

func writeWebE2EEFrame(w io.Writer, payload []byte) error {
	if len(payload) == 0 || len(payload) > webE2EEMaxFrameBytes {
		return fmt.Errorf("invalid outbound web-e2ee frame length %d", len(payload))
	}
	buf := make([]byte, 4+len(payload))
	binary.BigEndian.PutUint32(buf[:4], uint32(len(payload)))
	copy(buf[4:], payload)
	_, err := w.Write(buf)
	return err
}

func sealWebE2EEPayload(aead cipher.AEAD, seq uint64, plaintext []byte) []byte {
	var aad [8]byte
	binary.BigEndian.PutUint64(aad[:], seq)
	var nonce [12]byte
	copy(nonce[4:], aad[:])
	out := make([]byte, 8, 8+len(plaintext)+aead.Overhead())
	copy(out[:8], aad[:])
	return aead.Seal(out, nonce[:], plaintext, aad[:])
}

func openWebE2EEPayload(aead cipher.AEAD, expectedSeq uint64, frame []byte) ([]byte, error) {
	if len(frame) < 8+aead.Overhead() {
		return nil, errors.New("encrypted frame too short")
	}
	seq := binary.BigEndian.Uint64(frame[:8])
	if seq != expectedSeq {
		return nil, fmt.Errorf("unexpected web-e2ee sequence %d (want %d)", seq, expectedSeq)
	}
	var nonce [12]byte
	copy(nonce[4:], frame[:8])
	return aead.Open(nil, nonce[:], frame[8:], frame[:8])
}

// openWebE2EEPayloadInPlace decrypts frame in place into frame[:0] (supported by
// crypto/cipher.AEAD) to avoid per-frame plaintext heap allocations on readLoop.
func openWebE2EEPayloadInPlace(aead cipher.AEAD, expectedSeq uint64, frame []byte) ([]byte, error) {
	if len(frame) < 8+aead.Overhead() {
		return nil, errors.New("encrypted frame too short")
	}
	seq := binary.BigEndian.Uint64(frame[:8])
	if seq != expectedSeq {
		return nil, fmt.Errorf("unexpected web-e2ee sequence %d (want %d)", seq, expectedSeq)
	}
	var aad [8]byte
	copy(aad[:], frame[:8])
	var nonce [12]byte
	copy(nonce[4:], aad[:])
	// Go AEAD.Open supports exact-start in-place decryption (dst == ciphertext[:0]).
	return aead.Open(frame[8:8], nonce[:], frame[8:], aad[:])
}

func encodeWebE2EEMuxFrame(f webE2EEMuxFrame) []byte {
	out := make([]byte, webE2EEMuxHeaderBytes+len(f.payload))
	out[0] = f.typ
	out[1] = f.flags
	binary.BigEndian.PutUint32(out[2:6], f.streamID)
	copy(out[6:], f.payload)
	return out
}

func decodeWebE2EEMuxFrame(plain []byte) (webE2EEMuxFrame, error) {
	if len(plain) < webE2EEMuxHeaderBytes {
		return webE2EEMuxFrame{}, errors.New("mux frame too short")
	}
	return webE2EEMuxFrame{
		typ:      plain[0],
		flags:    plain[1],
		streamID: binary.BigEndian.Uint32(plain[2:6]),
		payload:  plain[6:],
	}, nil
}

func encodeWebE2EEWSClose(code int, reason string) []byte {
	if code <= 0 {
		code = int(websocket.StatusNormalClosure)
	}
	if len(reason) > 123 {
		reason = reason[:123]
	}
	out := make([]byte, 2+len(reason))
	binary.BigEndian.PutUint16(out[:2], uint16(code))
	copy(out[2:], reason)
	return out
}

func decodeWebE2EEWSClose(payload []byte) (websocket.StatusCode, string) {
	if len(payload) < 2 {
		return websocket.StatusNormalClosure, ""
	}
	code := websocket.StatusCode(binary.BigEndian.Uint16(payload[:2]))
	reason := string(payload[2:])
	return code, reason
}

// muxFrameQueue is a compacting FIFO queue that avoids backing-array creep under
// sustained streaming load.
type muxFrameQueue struct {
	items []webE2EEMuxFrame
	head  int
	bytes int
}

func (q *muxFrameQueue) len() int {
	return len(q.items) - q.head
}

func (q *muxFrameQueue) push(f webE2EEMuxFrame, size int) {
	q.items = append(q.items, f)
	q.bytes += size
}

func (q *muxFrameQueue) pop() (webE2EEMuxFrame, bool) {
	if q.head >= len(q.items) {
		return webE2EEMuxFrame{}, false
	}
	f := q.items[q.head]
	q.items[q.head] = webE2EEMuxFrame{}
	q.head++
	q.bytes -= webE2EEMuxHeaderBytes + len(f.payload)
	if q.bytes < 0 {
		q.bytes = 0
	}
	if q.head == len(q.items) {
		if cap(q.items) > 512 {
			q.items = nil
		} else {
			q.items = q.items[:0]
		}
		q.head = 0
	} else if q.head >= 64 && q.head*2 >= len(q.items) {
		n := copy(q.items, q.items[q.head:])
		clear(q.items[n:])
		q.items = q.items[:n]
		q.head = 0
	}
	return f, true
}

func (q *muxFrameQueue) clear() {
	clear(q.items[q.head:])
	q.items = nil
	q.head = 0
	q.bytes = 0
}

type webE2EESession struct {
	host              *Host
	conn              net.Conn
	ctx               context.Context
	cancel            context.CancelFunc
	actor             peerActor
	membership        p.Membership
	issuedGrant       string
	persistController func(context.Context) error
	persistOnce       sync.Once
	persistErr        error

	s2c    cipher.AEAD
	s2cSeq uint64

	qMu       sync.Mutex
	ctrlQueue muxFrameQueue
	dataQueue muxFrameQueue
	draining  bool
	closed    bool
	wakeCh    chan struct{}
	spaceCh   chan struct{}
	done      chan struct{}
	closeOnce sync.Once
	writeDone chan struct{}

	streamsMu  sync.Mutex
	reqStreams map[uint32]*webE2EEReqStream
	wsStreams  map[uint32]*webE2EEWSStream
}

func newWebE2EESession(
	parentCtx context.Context,
	h *Host,
	conn net.Conn,
	actor peerActor,
	membership p.Membership,
	issuedGrant string,
	persistController func(context.Context) error,
	s2c cipher.AEAD,
) *webE2EESession {
	ctx, cancel := context.WithCancel(parentCtx)
	return &webE2EESession{
		host:              h,
		conn:              conn,
		ctx:               ctx,
		cancel:            cancel,
		actor:             actor,
		membership:        membership,
		issuedGrant:       issuedGrant,
		persistController: persistController,
		s2c:               s2c,
		wakeCh:            make(chan struct{}, 1),
		spaceCh:           make(chan struct{}),
		done:              make(chan struct{}),
		writeDone:         make(chan struct{}),
		reqStreams:        make(map[uint32]*webE2EEReqStream),
		wsStreams:         make(map[uint32]*webE2EEWSStream),
	}
}

func (s *webE2EESession) ensurePersisted(ctx context.Context) error {
	if s.persistController == nil {
		return nil
	}
	s.persistOnce.Do(func() {
		s.persistErr = s.persistController(ctx)
	})
	return s.persistErr
}

func (s *webE2EESession) pokeWriter() {
	select {
	case s.wakeCh <- struct{}{}:
	default:
	}
}

func (s *webE2EESession) broadcastSpaceLocked() {
	close(s.spaceCh)
	s.spaceCh = make(chan struct{})
}

// abort immediately tears down the underlying connection without waiting for
// queued writes (fail-closed on protocol/write errors or slow clients).
func (s *webE2EESession) abort() {
	s.closeOnce.Do(func() {
		s.qMu.Lock()
		s.closed = true
		s.ctrlQueue.clear()
		s.dataQueue.clear()
		s.broadcastSpaceLocked()
		s.qMu.Unlock()

		close(s.done)
		s.cancel()
		_ = s.conn.Close()
		s.closeAllStreams()
	})
}

// closeWithGoAway clears pending traffic and enqueues a terminal GOAWAY frame
// on the control lane so the browser observes an explicit revocation/shutdown
// reason immediately before transport EOF.
func (s *webE2EESession) closeWithGoAway(code int, reason string) {
	payload, _ := json.Marshal(webE2EEGoAway{Code: code, Reason: reason})
	s.qMu.Lock()
	if s.closed || s.draining {
		s.qMu.Unlock()
		return
	}
	s.draining = true
	s.dataQueue.clear()
	s.ctrlQueue.clear()
	s.ctrlQueue.push(webE2EEMuxFrame{
		typ:     webE2EEFrameGoAway,
		payload: payload,
	}, webE2EEMuxHeaderBytes+len(payload))
	s.broadcastSpaceLocked()
	s.qMu.Unlock()
	s.pokeWriter()
}

func (s *webE2EESession) closeAllStreams() {
	s.streamsMu.Lock()
	reqs := make([]*webE2EEReqStream, 0, len(s.reqStreams))
	for id, st := range s.reqStreams {
		reqs = append(reqs, st)
		delete(s.reqStreams, id)
	}
	wss := make([]*webE2EEWSStream, 0, len(s.wsStreams))
	for id, st := range s.wsStreams {
		wss = append(wss, st)
		delete(s.wsStreams, id)
	}
	s.streamsMu.Unlock()

	for _, st := range reqs {
		st.cancel(context.Canceled)
	}
	for _, st := range wss {
		st.closeLocal(websocket.StatusGoingAway, "session closed")
	}
}

func (s *webE2EESession) enqueueCtrl(f webE2EEMuxFrame) error {
	size := webE2EEMuxHeaderBytes + len(f.payload)
	s.qMu.Lock()
	if s.closed || s.draining {
		s.qMu.Unlock()
		return io.ErrClosedPipe
	}
	if s.ctrlQueue.len() >= webE2EECtrlQueueMaxFrames || s.ctrlQueue.bytes+size > webE2EECtrlQueueMaxBytes {
		s.qMu.Unlock()
		s.abort()
		return errors.New("web-e2ee control queue overflow")
	}
	s.ctrlQueue.push(f, size)
	s.qMu.Unlock()
	s.pokeWriter()
	return nil
}

func (s *webE2EESession) enqueueData(ctx context.Context, f webE2EEMuxFrame) error {
	size := webE2EEMuxHeaderBytes + len(f.payload)
	if 8+size+s.s2c.Overhead() > webE2EEMaxFrameBytes {
		return fmt.Errorf("outbound data frame exceeds %d bytes", webE2EEMaxFrameBytes)
	}
	var deadline *time.Timer
	defer func() {
		if deadline != nil {
			deadline.Stop()
		}
	}()

	for {
		s.qMu.Lock()
		if s.closed || s.draining {
			s.qMu.Unlock()
			return io.ErrClosedPipe
		}
		if s.dataQueue.bytes == 0 || s.dataQueue.bytes+size <= webE2EEDataQueueMaxBytes {
			s.dataQueue.push(f, size)
			s.qMu.Unlock()
			s.pokeWriter()
			return nil
		}
		waitCh := s.spaceCh
		s.qMu.Unlock()

		if deadline == nil {
			deadline = time.NewTimer(webE2EEWriteTimeout)
		}
		select {
		case <-waitCh:
		case <-s.done:
			return io.ErrClosedPipe
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			s.abort()
			return errors.New("web-e2ee slow client write timeout")
		}
	}
}

func (s *webE2EESession) popOutboundBatch(dst []webE2EEMuxFrame, maxBytes int) ([]webE2EEMuxFrame, bool) {
	s.qMu.Lock()
	defer s.qMu.Unlock()
	if s.closed {
		return dst[:0], false
	}
	dst = dst[:0]
	total := 0
	poppedData := false
	for {
		if f, ok := s.ctrlQueue.pop(); ok {
			dst = append(dst, f)
			total += webE2EEMuxHeaderBytes + len(f.payload)
			if f.typ == webE2EEFrameGoAway {
				if poppedData {
					s.broadcastSpaceLocked()
				}
				return dst, true
			}
			if total >= maxBytes {
				break
			}
			continue
		}
		if s.draining {
			if poppedData {
				s.broadcastSpaceLocked()
			}
			return dst, true
		}
		if f, ok := s.dataQueue.pop(); ok {
			poppedData = true
			dst = append(dst, f)
			total += webE2EEMuxHeaderBytes + len(f.payload)
			if total >= maxBytes {
				break
			}
			continue
		}
		break
	}
	if poppedData {
		s.broadcastSpaceLocked()
	}
	return dst, false
}

// appendSealedWireFrame encodes f's 6-byte mux header + payload into plainBuf,
// then seals directly into wireBuf as [4B frameLen][8B seq][ciphertext+tag]
// with zero intermediate heap allocations on the steady-state hot path.
func appendSealedWireFrame(aead cipher.AEAD, seq uint64, f webE2EEMuxFrame, plainBuf, wireBuf []byte) ([]byte, []byte, error) {
	plainLen := webE2EEMuxHeaderBytes + len(f.payload)
	encLen := 8 + plainLen + aead.Overhead()
	if plainLen == 0 || encLen > webE2EEMaxFrameBytes {
		return plainBuf, wireBuf, fmt.Errorf("invalid outbound web-e2ee frame length %d", encLen)
	}
	if cap(plainBuf) < plainLen {
		plainBuf = make([]byte, plainLen)
	} else {
		plainBuf = plainBuf[:plainLen]
	}
	plainBuf[0] = f.typ
	plainBuf[1] = f.flags
	binary.BigEndian.PutUint32(plainBuf[2:6], f.streamID)
	copy(plainBuf[6:], f.payload)

	base := len(wireBuf)
	need := base + 4 + encLen
	if cap(wireBuf) < need {
		nextCap := max(need, cap(wireBuf)*2)
		next := make([]byte, base, nextCap)
		copy(next, wireBuf)
		wireBuf = next
	}
	wireBuf = wireBuf[:base+12]
	binary.BigEndian.PutUint32(wireBuf[base:base+4], uint32(encLen))
	binary.BigEndian.PutUint64(wireBuf[base+4:base+12], seq)
	var nonce [12]byte
	copy(nonce[4:], wireBuf[base+4:base+12])
	wireBuf = aead.Seal(wireBuf, nonce[:], plainBuf, wireBuf[base+4:base+12])
	return plainBuf, wireBuf, nil
}

func (s *webE2EESession) writeLoop() {
	defer close(s.writeDone)
	var (
		batch    []webE2EEMuxFrame
		plainBuf []byte
		wireBuf  []byte
	)
	for {
		var terminal bool
		batch, terminal = s.popOutboundBatch(batch, webE2EEWriteBatchBytes)
		if len(batch) == 0 {
			if terminal {
				s.abort()
				return
			}
			select {
			case <-s.done:
				return
			case <-s.wakeCh:
				continue
			}
		}

		wireBuf = wireBuf[:0]
		for i := range batch {
			f := batch[i]
			batch[i] = webE2EEMuxFrame{}
			plainLen := webE2EEMuxHeaderBytes + len(f.payload)
			encLen := 8 + plainLen + s.s2c.Overhead()
			if plainLen == 0 || encLen > webE2EEMaxFrameBytes {
				s.abort()
				return
			}
			// Advance s2cSeq only after length validation; any write error below
			// immediately aborts the session (fail-closed).
			s.s2cSeq++
			var err error
			plainBuf, wireBuf, err = appendSealedWireFrame(s.s2c, s.s2cSeq, f, plainBuf, wireBuf)
			if err != nil {
				s.abort()
				return
			}
		}

		timeout := webE2EEWriteTimeout
		if terminal {
			timeout = time.Second
		}
		_ = s.conn.SetWriteDeadline(time.Now().Add(timeout))
		if _, err := s.conn.Write(wireBuf); err != nil {
			s.abort()
			return
		}
		if terminal {
			s.abort()
			return
		}
		if cap(plainBuf) > webE2EEReuseBufMaxCap {
			plainBuf = nil
		}
		if cap(wireBuf) > webE2EEReuseBufMaxCap {
			wireBuf = nil
		}
	}
}

func (h *Host) registerWebE2EESession(s *webE2EESession) {
	h.webE2EEMu.Lock()
	if h.webE2EESessions == nil {
		h.webE2EESessions = make(map[*webE2EESession]struct{})
	}
	h.webE2EESessions[s] = struct{}{}
	h.webE2EEMu.Unlock()
}

func (h *Host) unregisterWebE2EESession(s *webE2EESession) {
	h.webE2EEMu.Lock()
	delete(h.webE2EESessions, s)
	h.webE2EEMu.Unlock()
}

func (h *Host) closeWebE2EESessions(scope model.SharedScope, controllerID string, code int, reason string) {
	h.webE2EEMu.Lock()
	var victims []*webE2EESession
	for s := range h.webE2EESessions {
		if scope.HubID != "" && s.actor.scope.HubID != scope.HubID {
			continue
		}
		if scope.SpaceID != "" && s.actor.scope.SpaceID != scope.SpaceID {
			continue
		}
		if controllerID != "" && s.actor.device != controllerID {
			continue
		}
		victims = append(victims, s)
	}
	h.webE2EEMu.Unlock()
	for _, s := range victims {
		s.closeWithGoAway(code, reason)
	}
}

func (h *Host) handleWebE2EEStream(parentCtx context.Context, inc *relay.IncomingStream) {
	if inc == nil || inc.Conn == nil {
		return
	}
	conn := inc.Conn
	defer conn.Close()

	sendHandshakeErr := func(status int, msg string) {
		raw, _ := json.Marshal(webE2EEServerHello{OK: false, Status: status, Error: msg})
		_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
		_ = writeWebE2EEFrame(conn, raw)
	}

	_ = conn.SetDeadline(time.Now().Add(webE2EEHandshakeTimeout))
	br := bufio.NewReaderSize(conn, webE2EEChunkBytes)
	helloBytes, err := readWebE2EEFrameLimit(br, webE2EEMaxHandshakeBytes)
	if err != nil {
		return
	}
	var ch webE2EEClientHello
	if err := json.Unmarshal(helloBytes, &ch); err != nil || ch.Version != webE2EEProtocolVersion {
		sendHandshakeErr(http.StatusBadRequest, "invalid web-e2ee handshake")
		return
	}
	if ch.Code != "" || ch.AuthMode == "pair" {
		sendHandshakeErr(http.StatusForbidden, "plaintext pairing is not supported; upgrade client to encrypted pairing")
		return
	}

	clientEphRaw, err := base64.RawURLEncoding.DecodeString(ch.ClientEphemeralPub)
	if err != nil || len(clientEphRaw) != 65 {
		sendHandshakeErr(http.StatusBadRequest, "invalid client ephemeral public key")
		return
	}
	clientEphPub, err := ecdh.P256().NewPublicKey(clientEphRaw)
	if err != nil {
		sendHandshakeErr(http.StatusBadRequest, "invalid P-256 public key")
		return
	}
	clientNonceRaw, err := base64.RawURLEncoding.DecodeString(ch.ClientNonce)
	if err != nil || len(clientNonceRaw) != 32 {
		sendHandshakeErr(http.StatusBadRequest, "invalid client nonce")
		return
	}

	var hostKeyBytes []byte
	if err := h.App.Store.DB.QueryRowContext(parentCtx, "SELECT key FROM remote_identity WHERE singleton=1").Scan(&hostKeyBytes); err != nil || len(hostKeyBytes) != ed25519.PrivateKeySize {
		sendHandshakeErr(http.StatusInternalServerError, "host identity unavailable")
		return
	}
	hostPriv := ed25519.PrivateKey(hostKeyBytes)
	hostPub := hostPriv.Public().(ed25519.PublicKey)
	hostID := h.App.Store.DeviceID
	clientTranscript := buildWebE2EEClientTranscript(hostID, ch)

	var (
		actor             peerActor
		membership        p.Membership
		issuedGrant       string
		persistController func(context.Context) error
		expiresAtUnix     int64
		spaceID           string
		initialSeq        uint64
	)
	if ch.AuthMode == "pair_e2ee" {
		spaceID = hostID
	} else {
		sigRaw, err := base64.RawURLEncoding.DecodeString(ch.Signature)
		if err != nil || len(sigRaw) != ed25519.SignatureSize {
			sendHandshakeErr(http.StatusUnauthorized, "invalid client signature")
			return
		}
		var status int
		var authErr error
		actor, membership, issuedGrant, persistController, expiresAtUnix, status, authErr = h.authenticateWebE2EE(parentCtx, ch, clientTranscript, sigRaw, hostPriv, hostPub)
		if authErr != nil {
			sendHandshakeErr(status, authErr.Error())
			return
		}
		spaceID = actor.scope.SpaceID
	}

	hostEphPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		sendHandshakeErr(http.StatusInternalServerError, "key generation failed")
		return
	}
	serverNonceRaw := make([]byte, 32)
	if _, err := rand.Read(serverNonceRaw); err != nil {
		sendHandshakeErr(http.StatusInternalServerError, "entropy unavailable")
		return
	}
	hostEphB64 := base64.RawURLEncoding.EncodeToString(hostEphPriv.PublicKey().Bytes())
	serverNonceB64 := base64.RawURLEncoding.EncodeToString(serverNonceRaw)
	fullTranscript := buildWebE2EEFullTranscript(clientTranscript, spaceID, hostEphB64, serverNonceB64)
	srvSig := ed25519.Sign(hostPriv, fullTranscript)

	shared, err := hostEphPriv.ECDH(clientEphPub)
	if err != nil {
		sendHandshakeErr(http.StatusBadRequest, "ECDH key agreement failed")
		return
	}
	c2sKey, s2cKey, err := deriveWebE2EEKeys(shared, fullTranscript)
	if err != nil {
		sendHandshakeErr(http.StatusInternalServerError, "key derivation failed")
		return
	}
	c2sAEAD, err := makeWebE2EEAEAD(c2sKey)
	if err != nil {
		sendHandshakeErr(http.StatusInternalServerError, "cipher init failed")
		return
	}
	s2cAEAD, err := makeWebE2EEAEAD(s2cKey)
	if err != nil {
		sendHandshakeErr(http.StatusInternalServerError, "cipher init failed")
		return
	}

	shRaw, err := json.Marshal(webE2EEServerHello{
		OK:               true,
		HostID:           hostID,
		SpaceID:          spaceID,
		HostEphemeralPub: hostEphB64,
		ServerNonce:      serverNonceB64,
		Signature:        base64.RawURLEncoding.EncodeToString(srvSig),
	})
	if err != nil {
		return
	}
	if err := writeWebE2EEFrame(conn, shRaw); err != nil {
		return
	}

	// Phase 2 of 2-phase encrypted pairing: receive and authenticate the one-time
	// pairing code and controller identity strictly inside AES-256-GCM (seq=1).
	if ch.AuthMode == "pair_e2ee" {
		sendEncryptedAuthErr := func(status int, msg string) {
			raw, _ := json.Marshal(webE2EEServerAuth{OK: false, Status: status, Error: msg})
			_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
			_ = writeWebE2EEFrame(conn, sealWebE2EEPayload(s2cAEAD, 1, raw))
		}
		authFrame, err := readWebE2EEFrameLimit(br, webE2EEMaxHandshakeBytes)
		if err != nil {
			return
		}
		authPlain, err := openWebE2EEPayload(c2sAEAD, 1, authFrame)
		if err != nil {
			return
		}
		var ca webE2EEClientAuth
		if err := json.Unmarshal(authPlain, &ca); err != nil {
			sendEncryptedAuthErr(http.StatusBadRequest, "invalid encrypted pairing auth")
			return
		}
		var status int
		var authErr error
		actor, membership, issuedGrant, status, authErr = h.authenticateWebE2EEPair(parentCtx, ca, fullTranscript, hostPriv, hostPub)
		if authErr != nil {
			sendEncryptedAuthErr(status, authErr.Error())
			return
		}
		okRaw, _ := json.Marshal(webE2EEServerAuth{OK: true})
		if err := writeWebE2EEFrame(conn, sealWebE2EEPayload(s2cAEAD, 1, okRaw)); err != nil {
			return
		}
		initialSeq = 1
	}
	_ = conn.SetDeadline(time.Time{})

	sess := newWebE2EESession(parentCtx, h, conn, actor, membership, issuedGrant, persistController, s2cAEAD)
	sess.s2cSeq = initialSeq
	h.registerWebE2EESession(sess)
	go sess.writeLoop()

	var workers sync.WaitGroup
	defer func() {
		h.unregisterWebE2EESession(sess)
		sess.abort()
		<-sess.writeDone
		workers.Wait()
	}()

	go func() {
		select {
		case <-parentCtx.Done():
			sess.closeWithGoAway(webE2EEGoAwayShutdown, "host shutting down")
		case <-sess.done:
		}
	}()

	// Deterministic expiry enforcement for ephemeral/bounded-TTL controllers so
	// idle or receive-only virtual WebSocket streams terminate promptly with
	// GOAWAY(4401) even if the client never sends another inbound frame.
	if expiresAtUnix > 0 {
		var expTimerMu sync.Mutex
		var expTimer *time.Timer
		var scheduleExpiry func(targetUnix int64)
		scheduleExpiry = func(targetUnix int64) {
			delay := time.Until(time.Unix(targetUnix, 0)) + 25*time.Millisecond
			if delay < 0 {
				delay = 0
			}
			expTimerMu.Lock()
			if sess.ctx.Err() != nil {
				expTimerMu.Unlock()
				return
			}
			expTimer = time.AfterFunc(delay, func() {
				if sess.ctx.Err() != nil {
					return
				}
				if time.Now().Unix() < targetUnix {
					scheduleExpiry(targetUnix)
					return
				}
				if sess.persistController != nil {
					// If an ephemeral controller expired before sending its first
					// frame (not yet persisted), terminate directly.
					var persisted bool
					_ = h.App.Store.ReadDB().QueryRowContext(sess.ctx,
						"SELECT EXISTS(SELECT 1 FROM remote_trusted_controllers WHERE hub=? AND space=? AND controller=?)",
						sess.actor.scope.HubID, sess.actor.scope.SpaceID, sess.actor.device,
					).Scan(&persisted)
					if !persisted {
						sess.closeWithGoAway(webE2EEGoAwayRevoked, "authorization expired")
						return
					}
				}
				if !sess.enforcePolicy(sess.ctx) {
					return
				}
				// Controller expiry may have been renewed; re-arm if a new expiry exists.
				var nextExp int64
				if err := h.App.Store.ReadDB().QueryRowContext(sess.ctx,
					"SELECT COALESCE(expires_at,0) FROM remote_trusted_controllers WHERE hub=? AND space=? AND controller=?",
					sess.actor.scope.HubID, sess.actor.scope.SpaceID, sess.actor.device,
				).Scan(&nextExp); err == nil && nextExp > time.Now().Unix() {
					scheduleExpiry(nextExp)
				}
			})
			expTimerMu.Unlock()
		}
		scheduleExpiry(expiresAtUnix)
		defer func() {
			expTimerMu.Lock()
			if expTimer != nil {
				expTimer.Stop()
			}
			expTimerMu.Unlock()
		}()
	}

	reqSem := make(chan struct{}, webE2EEMaxInflightReqs)
	wsSem := make(chan struct{}, webE2EEMaxOpenWS)
	var (
		c2sSeq           = initialSeq
		readBuf          []byte
		lastReadDeadline time.Time
		lastPolicyCheck  = time.Now()
	)

	for {
		now := time.Now()
		if now.Sub(lastReadDeadline) >= webE2EEReadDeadlineRefresh {
			_ = conn.SetReadDeadline(now.Add(webE2EEIdleReadTimeout))
			lastReadDeadline = now
		}
		var err error
		readBuf, err = readWebE2EEFrameInto(br, readBuf)
		if err != nil {
			return
		}
		c2sSeq++
		plain, err := openWebE2EEPayloadInPlace(c2sAEAD, c2sSeq, readBuf)
		if err != nil {
			return
		}
		// Persist cloud_ephemeral controller trust only after the first valid
		// AEAD-authenticated frame proves live possession of clientEphPriv.
		if err := sess.ensurePersisted(sess.ctx); err != nil {
			sess.closeWithGoAway(webE2EEGoAwayInternal, "failed to persist session trust")
			<-sess.writeDone
			return
		}
		if now := time.Now(); now.Sub(lastPolicyCheck) >= webE2EEReadDeadlineRefresh {
			lastPolicyCheck = now
			if !sess.enforcePolicy(sess.ctx) {
				<-sess.writeDone
				return
			}
		}
		frame, err := decodeWebE2EEMuxFrame(plain)
		if err != nil {
			return
		}
		switch frame.typ {
		case webE2EEFramePing:
			if !sess.enforcePolicy(sess.ctx) {
				<-sess.writeDone
				return
			}
			_ = sess.enqueueCtrl(webE2EEMuxFrame{
				typ:     webE2EEFramePong,
				payload: append([]byte(nil), frame.payload...),
			})

		case webE2EEFramePong:
			// Keepalive ack; read deadline is refreshed periodically above.

		case webE2EEFrameGoAway:
			return

		case webE2EEFrameReqHead:
			sess.handleReqHead(frame, reqSem, &workers)

		case webE2EEFrameReqBody:
			sess.handleReqBody(frame)

		case webE2EEFrameStreamRst:
			sess.handleStreamRst(frame.streamID)

		case webE2EEFrameWSOpen:
			sess.handleWSOpen(frame, wsSem, &workers)

		case webE2EEFrameWSFrame:
			sess.handleWSFrame(frame)

		case webE2EEFrameWSClose:
			sess.handleWSClose(frame)
		}
		if cap(readBuf) > webE2EEReuseBufMaxCap {
			readBuf = nil
		}
	}
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || len(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes])
}

func (h *Host) authenticateWebE2EE(
	ctx context.Context,
	ch webE2EEClientHello,
	clientTranscript []byte,
	sig []byte,
	hostPriv ed25519.PrivateKey,
	hostPub ed25519.PublicKey,
) (peerActor, p.Membership, string, func(context.Context) error, int64, int, error) {
	hostID := h.App.Store.DeviceID
	now := time.Now()

	switch ch.AuthMode {
	case "grant":
		grant, err := p.ParseGrant(ch.Grant)
		if err != nil {
			return peerActor{}, p.Membership{}, "", nil, 0, http.StatusForbidden, errors.New("invalid grant")
		}
		g := grant.Grant
		var policy int64
		var raw string
		if err := h.App.Store.DB.QueryRowContext(ctx, "SELECT credential,policy FROM remote_memberships WHERE hub=? AND space=? AND lan=1", g.HubID, g.SpaceID).Scan(&raw, &policy); err != nil {
			return peerActor{}, p.Membership{}, "", nil, 0, http.StatusForbidden, errors.New("remote direct scope unavailable")
		}
		var m p.Membership
		if json.Unmarshal([]byte(raw), &m) != nil || !m.Role.Executes() || policy <= 0 || policy != g.Policy || !grant.Authentic(m.Hub, hostID, m.SpaceID) {
			return peerActor{}, p.Membership{}, "", nil, 0, http.StatusForbidden, errors.New("invalid grant authorization")
		}
		if !ed25519.Verify(g.Controller.PublicKey, clientTranscript, sig) {
			return peerActor{}, p.Membership{}, "", nil, 0, http.StatusUnauthorized, errors.New("invalid controller signature")
		}
		var controllerExpiresAt int64
		if g.Expires <= now.Unix() {
			var trusted bool
			if err := h.App.Store.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM remote_trusted_controllers WHERE hub=? AND space=? AND controller=? AND pub=? AND (expires_at=0 OR expires_at>?))", g.HubID, g.SpaceID, g.Controller.ID, g.Controller.PublicKey, now.Unix()).Scan(&trusted); err != nil || !trusted || m.UserID != g.UserID {
				return peerActor{}, p.Membership{}, "", nil, 0, http.StatusForbidden, errors.New("controller trust revoked")
			}
		}
		_ = h.App.Store.ReadDB().QueryRowContext(ctx,
			"SELECT COALESCE(expires_at,0) FROM remote_trusted_controllers WHERE hub=? AND space=? AND controller=?",
			g.HubID, g.SpaceID, g.Controller.ID,
		).Scan(&controllerExpiresAt)
		actor := peerActor{
			scope:    model.SharedScope{HubID: g.HubID, SpaceID: g.SpaceID},
			user:     g.UserID,
			device:   g.Controller.ID,
			draining: g.Draining,
			lan:      &g,
		}
		if pp, err := h.peerPolicy(ctx, actor); err != nil || !pp.level.Allows(p.AccessChat) {
			return peerActor{}, p.Membership{}, "", nil, 0, http.StatusForbidden, errors.New("peer access denied")
		}
		return actor, m, "", nil, controllerExpiresAt, http.StatusOK, nil

	case "cloud_ephemeral":
		if h.relayCloud == nil {
			return peerActor{}, p.Membership{}, "", nil, 0, http.StatusServiceUnavailable, errors.New("cloud relay unavailable")
		}
		pubRaw, err := base64.RawURLEncoding.DecodeString(ch.PublicKey)
		if err != nil || len(pubRaw) != ed25519.PublicKeySize || ch.AccountID == "" || ch.DeviceID == "" {
			return peerActor{}, p.Membership{}, "", nil, 0, http.StatusBadRequest, errors.New("invalid cloud identity")
		}
		if ch.Timestamp < now.Unix()-300 || ch.Timestamp > now.Unix()+300 {
			return peerActor{}, p.Membership{}, "", nil, 0, http.StatusUnauthorized, errors.New("handshake clock skew too large")
		}
		clientPub := ed25519.PublicKey(pubRaw)
		if !ed25519.Verify(clientPub, clientTranscript, sig) {
			return peerActor{}, p.Membership{}, "", nil, 0, http.StatusUnauthorized, errors.New("invalid cloud signature")
		}
		dev, ok := h.relayCloud.isVerifiedCloudDevice(ctx, ch.AccountID, ch.DeviceID, clientPub)
		if !ok {
			return peerActor{}, p.Membership{}, "", nil, 0, http.StatusForbidden, errors.New("browser session is not cryptographically endorsed")
		}
		scope, _, err := h.ensureDirectScope(ctx, true)
		if err != nil {
			return peerActor{}, p.Membership{}, "", nil, 0, http.StatusInternalServerError, errors.New("failed to prepare direct scope")
		}
		name := strings.TrimSpace(ch.Name)
		if name == "" {
			name = dev.Name
		}
		if name == "" {
			name = "Web Browser"
		}
		name = truncateRunes(name, 80)
		var policy int64
		var rawCred string
		if err := h.App.Store.DB.QueryRowContext(ctx, "SELECT credential,policy FROM remote_memberships WHERE hub=? AND space=?", scope.HubID, scope.SpaceID).Scan(&rawCred, &policy); err != nil {
			return peerActor{}, p.Membership{}, "", nil, 0, http.StatusInternalServerError, errors.New("failed to load host membership")
		}
		var m p.Membership
		if err := json.Unmarshal([]byte(rawCred), &m); err != nil {
			return peerActor{}, p.Membership{}, "", nil, 0, http.StatusInternalServerError, errors.New("invalid host membership")
		}
		deviceID := ch.DeviceID
		accountID := ch.AccountID
		expUnix := cloudDeviceExpiresAtUnix(dev)
		pubCopy := append(ed25519.PublicKey(nil), clientPub...)
		persistFn := func(pctx context.Context) error {
			return h.App.Store.Write(pctx, func(tx *sql.Tx) error {
				return saveCloudController(tx, scope, p.Identity{ID: deviceID, PublicKey: pubCopy}, name, accountID, expUnix)
			})
		}
		grantObj := p.Grant{
			HubID:      scope.HubID,
			SpaceID:    scope.SpaceID,
			UserID:     m.UserID,
			Controller: p.Identity{ID: ch.DeviceID, PublicKey: clientPub},
			Host:       p.Identity{ID: hostID, PublicKey: hostPub},
			Policy:     policy,
			Expires:    now.Unix() - 1,
		}
		signedGrant := p.IssueGrant(grantObj, hostPriv)
		actor := peerActor{
			scope:  scope,
			user:   m.UserID,
			device: ch.DeviceID,
			lan:    &grantObj,
		}
		return actor, m, signedGrant, persistFn, expUnix, http.StatusOK, nil

	default:
		return peerActor{}, p.Membership{}, "", nil, 0, http.StatusBadRequest, errors.New("unsupported web-e2ee authMode")
	}
}

func (h *Host) authenticateWebE2EEPair(
	ctx context.Context,
	ca webE2EEClientAuth,
	fullTranscript []byte,
	hostPriv ed25519.PrivateKey,
	hostPub ed25519.PublicKey,
) (peerActor, p.Membership, string, int, error) {
	hostID := h.App.Store.DeviceID
	now := time.Now()
	pubRaw, err := base64.RawURLEncoding.DecodeString(ca.PublicKey)
	if err != nil || len(pubRaw) != ed25519.PublicKeySize || ca.DeviceID == "" || ca.DeviceID == hostID || ca.Code == "" {
		return peerActor{}, p.Membership{}, "", http.StatusBadRequest, errors.New("invalid pairing handshake")
	}
	sigRaw, err := base64.RawURLEncoding.DecodeString(ca.Signature)
	if err != nil || len(sigRaw) != ed25519.SignatureSize {
		return peerActor{}, p.Membership{}, "", http.StatusUnauthorized, errors.New("invalid pairing signature")
	}
	clientPub := ed25519.PublicKey(pubRaw)
	if !ed25519.Verify(clientPub, buildWebE2EEClientAuthTranscript(fullTranscript, ca), sigRaw) {
		return peerActor{}, p.Membership{}, "", http.StatusUnauthorized, errors.New("invalid pairing signature")
	}
	if !h.consumeLANTicket(ca.Code) {
		return peerActor{}, p.Membership{}, "", http.StatusForbidden, errors.New("配对码无效或已过期，请在电脑端重新生成")
	}
	scope, _, err := h.ensureDirectScope(ctx, true)
	if err != nil {
		return peerActor{}, p.Membership{}, "", http.StatusInternalServerError, errors.New("failed to prepare direct scope")
	}
	name := strings.TrimSpace(ca.Name)
	if name == "" {
		name = "Web Browser"
	}
	name = truncateRunes(name, 80)
	var policy int64
	var rawCred string
	if err := h.App.Store.Write(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRow("SELECT credential,policy FROM remote_memberships WHERE hub=? AND space=?", scope.HubID, scope.SpaceID).Scan(&rawCred, &policy); err != nil {
			return err
		}
		return saveLANController(tx, scope, p.Identity{ID: ca.DeviceID, PublicKey: clientPub}, name, false)
	}); err != nil {
		return peerActor{}, p.Membership{}, "", http.StatusInternalServerError, errors.New("failed to save paired controller")
	}
	var m p.Membership
	if err := json.Unmarshal([]byte(rawCred), &m); err != nil {
		return peerActor{}, p.Membership{}, "", http.StatusInternalServerError, errors.New("invalid host membership")
	}
	h.reload()
	grantObj := p.Grant{
		HubID:      scope.HubID,
		SpaceID:    scope.SpaceID,
		UserID:     m.UserID,
		Controller: p.Identity{ID: ca.DeviceID, PublicKey: clientPub},
		Host:       p.Identity{ID: hostID, PublicKey: hostPub},
		Policy:     policy,
		Expires:    now.Unix() - 1,
	}
	signedGrant := p.IssueGrant(grantObj, hostPriv)
	actor := peerActor{
		scope:  scope,
		user:   m.UserID,
		device: ca.DeviceID,
		lan:    &grantObj,
	}
	return actor, m, signedGrant, http.StatusOK, nil
}

// --- Streaming HTTP over web-e2ee v2 ---

type webE2EEBodyReader struct {
	mu       sync.Mutex
	chunks   [][]byte
	buffered int
	total    int64
	eof      bool
	err      error
	notify   chan struct{}
}

func newWebE2EEBodyReader() *webE2EEBodyReader {
	return &webE2EEBodyReader{notify: make(chan struct{}, 1)}
}

func (r *webE2EEBodyReader) signal() {
	select {
	case r.notify <- struct{}{}:
	default:
	}
}

func (r *webE2EEBodyReader) push(chunk []byte, fin bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.eof || r.err != nil {
		return nil
	}
	if len(chunk) > 0 {
		if r.total+int64(len(chunk)) > webE2EEMaxReqBodyBytes || r.buffered+len(chunk) > webE2EEMaxReqBufferedBytes {
			r.err = errors.New("request body too large")
			r.signal()
			return r.err
		}
		copied := append([]byte(nil), chunk...)
		r.chunks = append(r.chunks, copied)
		r.buffered += len(copied)
		r.total += int64(len(copied))
	}
	if fin {
		r.eof = true
	}
	r.signal()
	return nil
}

func (r *webE2EEBodyReader) fail(err error) {
	r.mu.Lock()
	if r.err == nil && !r.eof {
		r.err = err
		r.chunks = nil
		r.buffered = 0
	}
	r.mu.Unlock()
	r.signal()
}

func (r *webE2EEBodyReader) Read(p []byte) (int, error) {
	for {
		r.mu.Lock()
		if len(r.chunks) > 0 {
			n := copy(p, r.chunks[0])
			if n == len(r.chunks[0]) {
				r.chunks[0] = nil
				r.chunks = r.chunks[1:]
			} else {
				r.chunks[0] = r.chunks[0][n:]
			}
			r.buffered -= n
			r.mu.Unlock()
			return n, nil
		}
		if r.err != nil {
			err := r.err
			r.mu.Unlock()
			return 0, err
		}
		if r.eof {
			r.mu.Unlock()
			return 0, io.EOF
		}
		r.mu.Unlock()
		<-r.notify
	}
}

func (r *webE2EEBodyReader) Close() error {
	r.fail(io.ErrClosedPipe)
	return nil
}

type webE2EEReqStream struct {
	id         uint32
	body       *webE2EEBodyReader
	cancelFunc context.CancelCauseFunc
}

func (st *webE2EEReqStream) cancel(cause error) {
	if st.body != nil {
		st.body.fail(cause)
	}
	if st.cancelFunc != nil {
		st.cancelFunc(cause)
	}
}

func (s *webE2EESession) sendStreamReset(streamID uint32, status int, msg string) {
	raw, _ := json.Marshal(webE2EEStreamRst{Status: status, Error: msg})
	_ = s.enqueueCtrl(webE2EEMuxFrame{
		typ:      webE2EEFrameStreamRst,
		streamID: streamID,
		payload:  raw,
	})
}

func (s *webE2EESession) handleReqHead(frame webE2EEMuxFrame, reqSem chan struct{}, workers *sync.WaitGroup) {
	if frame.streamID == 0 {
		return
	}
	var head webE2EEReqHead
	if err := json.Unmarshal(frame.payload, &head); err != nil {
		s.sendStreamReset(frame.streamID, http.StatusBadRequest, "invalid request head")
		return
	}
	// Non-blocking concurrency admission: never stall readLoop when busy.
	select {
	case reqSem <- struct{}{}:
	default:
		s.sendStreamReset(frame.streamID, http.StatusTooManyRequests, "too many concurrent requests")
		return
	}

	reqCtx, cancelCause := context.WithCancelCause(s.ctx)
	var bodyReader *webE2EEBodyReader
	if frame.flags&webE2EEFlagFIN == 0 {
		bodyReader = newWebE2EEBodyReader()
	}
	reqStream := &webE2EEReqStream{
		id:         frame.streamID,
		body:       bodyReader,
		cancelFunc: cancelCause,
	}

	s.streamsMu.Lock()
	if _, dup := s.reqStreams[frame.streamID]; dup {
		s.streamsMu.Unlock()
		<-reqSem
		cancelCause(errors.New("duplicate stream id"))
		s.sendStreamReset(frame.streamID, http.StatusBadRequest, "duplicate stream id")
		return
	}
	if _, dup := s.wsStreams[frame.streamID]; dup {
		s.streamsMu.Unlock()
		<-reqSem
		cancelCause(errors.New("duplicate stream id"))
		s.sendStreamReset(frame.streamID, http.StatusBadRequest, "duplicate stream id")
		return
	}
	s.reqStreams[frame.streamID] = reqStream
	s.streamsMu.Unlock()

	workers.Add(1)
	go func() {
		defer workers.Done()
		defer func() { <-reqSem }()
		defer func() {
			s.streamsMu.Lock()
			delete(s.reqStreams, frame.streamID)
			s.streamsMu.Unlock()
			cancelCause(nil)
			if bodyReader != nil {
				_ = bodyReader.Close()
			}
		}()
		s.serveHTTPStream(reqCtx, frame.streamID, head, bodyReader)
	}()
}

func (s *webE2EESession) handleReqBody(frame webE2EEMuxFrame) {
	s.streamsMu.Lock()
	st := s.reqStreams[frame.streamID]
	s.streamsMu.Unlock()
	if st == nil || st.body == nil {
		return
	}
	if err := st.body.push(frame.payload, frame.flags&webE2EEFlagFIN != 0); err != nil {
		st.cancel(err)
		s.sendStreamReset(frame.streamID, http.StatusRequestEntityTooLarge, err.Error())
	}
}

func (s *webE2EESession) handleStreamRst(streamID uint32) {
	s.streamsMu.Lock()
	st := s.reqStreams[streamID]
	s.streamsMu.Unlock()
	if st != nil {
		st.cancel(context.Canceled)
	}
}

var webE2EEGzipPool = sync.Pool{
	New: func() any {
		gz, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
		return gz
	},
}

func isWebE2EECompressible(contentType string) bool {
	mt, _, _ := strings.Cut(contentType, ";")
	mt = strings.TrimSpace(strings.ToLower(mt))
	if mt == "" || mt == "text/event-stream" {
		return false
	}
	if strings.HasPrefix(mt, "text/") {
		return true
	}
	switch mt {
	case "application/json", "application/javascript", "application/xml", "image/svg+xml":
		return true
	}
	return strings.HasSuffix(mt, "+json") || strings.HasSuffix(mt, "+xml")
}

type webE2EEResponseWriter struct {
	ctx       context.Context
	sess      *webE2EESession
	streamID  uint32
	allowGzip bool
	headers   http.Header
	status    int
	headSent  bool
	finished  bool
	failed    error
	buf       bytes.Buffer
	gz        *gzip.Writer
	gzBuf     bytes.Buffer
}

type webE2EEGzipSink struct {
	w *webE2EEResponseWriter
}

func (s webE2EEGzipSink) Write(p []byte) (int, error) {
	if s.w.failed != nil {
		return 0, s.w.failed
	}
	total := 0
	for len(p) > 0 {
		space := webE2EEChunkBytes - s.w.gzBuf.Len()
		if space <= 0 {
			if err := s.w.flushGzipBuf(false); err != nil {
				return total, err
			}
			space = webE2EEChunkBytes
		}
		n := min(len(p), space)
		s.w.gzBuf.Write(p[:n])
		p = p[n:]
		total += n
		if s.w.gzBuf.Len() >= webE2EEChunkBytes {
			if err := s.w.flushGzipBuf(false); err != nil {
				return total, err
			}
		}
	}
	return total, nil
}

func newWebE2EEResponseWriter(ctx context.Context, sess *webE2EESession, streamID uint32, allowGzip bool) *webE2EEResponseWriter {
	return &webE2EEResponseWriter{
		ctx:       ctx,
		sess:      sess,
		streamID:  streamID,
		allowGzip: allowGzip,
		headers:   make(http.Header),
		status:    http.StatusOK,
	}
}

func (w *webE2EEResponseWriter) Header() http.Header {
	return w.headers
}

func (w *webE2EEResponseWriter) WriteHeader(statusCode int) {
	if w.headSent || w.finished {
		return
	}
	if statusCode > 0 {
		w.status = statusCode
	}
}

func (w *webE2EEResponseWriter) normalizedHeaders() map[string][]string {
	out := make(map[string][]string, len(w.headers))
	for k, vals := range w.headers {
		if len(vals) == 0 {
			continue
		}
		out[strings.ToLower(k)] = append([]string(nil), vals...)
	}
	return out
}

func (w *webE2EEResponseWriter) sendHead(fin bool) error {
	if w.headSent {
		return nil
	}
	w.headSent = true
	raw, err := json.Marshal(webE2EEResHead{
		Status:  w.status,
		Headers: w.normalizedHeaders(),
	})
	if err != nil {
		return err
	}
	var flags byte
	if fin {
		flags = webE2EEFlagFIN
	}
	return w.sess.enqueueCtrl(webE2EEMuxFrame{
		typ:      webE2EEFrameResHead,
		flags:    flags,
		streamID: w.streamID,
		payload:  raw,
	})
}

func (w *webE2EEResponseWriter) flushGzipBuf(fin bool) error {
	if w.failed != nil {
		return w.failed
	}
	for w.gzBuf.Len() > 0 {
		n := min(w.gzBuf.Len(), webE2EEChunkBytes)
		chunk := make([]byte, n)
		_, _ = w.gzBuf.Read(chunk)
		var flags byte
		if fin && w.gzBuf.Len() == 0 {
			flags = webE2EEFlagFIN
		}
		if err := w.sess.enqueueData(w.ctx, webE2EEMuxFrame{
			typ:      webE2EEFrameResBody,
			flags:    flags,
			streamID: w.streamID,
			payload:  chunk,
		}); err != nil {
			w.failed = err
			return err
		}
		if flags&webE2EEFlagFIN != 0 {
			return nil
		}
	}
	if fin {
		if err := w.sess.enqueueData(w.ctx, webE2EEMuxFrame{
			typ:      webE2EEFrameResBody,
			flags:    webE2EEFlagFIN,
			streamID: w.streamID,
		}); err != nil {
			w.failed = err
			return err
		}
	}
	return nil
}

func (w *webE2EEResponseWriter) flushBuf(fin bool) error {
	if w.failed != nil {
		return w.failed
	}
	if !w.headSent {
		if fin && w.buf.Len() == 0 {
			w.failed = w.sendHead(true)
			return w.failed
		}
		useGzip := w.allowGzip &&
			w.status == http.StatusOK &&
			w.headers.Get("Content-Encoding") == "" &&
			isWebE2EECompressible(w.headers.Get("Content-Type")) &&
			(!fin || w.buf.Len() >= webE2EEGzipMinBytes)
		if useGzip {
			w.headers.Set("Content-Encoding", "gzip")
			w.headers.Del("Content-Length")
		}
		if err := w.sendHead(false); err != nil {
			w.failed = err
			return err
		}
		if useGzip {
			gz := webE2EEGzipPool.Get().(*gzip.Writer)
			gz.Reset(webE2EEGzipSink{w: w})
			w.gz = gz
			if w.buf.Len() > 0 {
				if _, err := w.gz.Write(w.buf.Bytes()); err != nil {
					w.failed = err
					return err
				}
				w.buf.Reset()
			}
		}
	}
	if w.gz != nil {
		if fin {
			if err := w.gz.Close(); err != nil {
				w.failed = err
				return err
			}
			return w.flushGzipBuf(true)
		}
		if err := w.gz.Flush(); err != nil {
			w.failed = err
			return err
		}
		return w.flushGzipBuf(false)
	}
	for w.buf.Len() > 0 {
		n := min(w.buf.Len(), webE2EEChunkBytes)
		chunk := make([]byte, n)
		_, _ = w.buf.Read(chunk)
		var flags byte
		if fin && w.buf.Len() == 0 {
			flags = webE2EEFlagFIN
		}
		if err := w.sess.enqueueData(w.ctx, webE2EEMuxFrame{
			typ:      webE2EEFrameResBody,
			flags:    flags,
			streamID: w.streamID,
			payload:  chunk,
		}); err != nil {
			w.failed = err
			return err
		}
		if flags&webE2EEFlagFIN != 0 {
			return nil
		}
	}
	if fin {
		if err := w.sess.enqueueData(w.ctx, webE2EEMuxFrame{
			typ:      webE2EEFrameResBody,
			flags:    webE2EEFlagFIN,
			streamID: w.streamID,
		}); err != nil {
			w.failed = err
			return err
		}
	}
	return nil
}

func (w *webE2EEResponseWriter) Write(p []byte) (int, error) {
	if w.finished {
		return 0, http.ErrHandlerTimeout
	}
	if w.failed != nil {
		return 0, w.failed
	}
	if len(p) == 0 {
		return 0, nil
	}
	if w.headers.Get("Content-Type") == "" && !w.headSent && w.buf.Len() == 0 {
		w.headers.Set("Content-Type", http.DetectContentType(p))
	}
	if w.gz != nil {
		n, err := w.gz.Write(p)
		if err != nil {
			w.failed = err
		}
		return n, err
	}
	// Bypass intermediate bytes.Buffer when streaming raw binary payloads >= 64 KiB.
	if w.headSent && w.buf.Len() == 0 && len(p) >= webE2EEChunkBytes {
		total := 0
		for len(p) >= webE2EEChunkBytes {
			chunk := make([]byte, webE2EEChunkBytes)
			copy(chunk, p[:webE2EEChunkBytes])
			if err := w.sess.enqueueData(w.ctx, webE2EEMuxFrame{
				typ:      webE2EEFrameResBody,
				streamID: w.streamID,
				payload:  chunk,
			}); err != nil {
				w.failed = err
				return total, err
			}
			p = p[webE2EEChunkBytes:]
			total += webE2EEChunkBytes
		}
		if len(p) > 0 {
			w.buf.Write(p)
			total += len(p)
		}
		return total, nil
	}
	total := 0
	for len(p) > 0 {
		space := webE2EEChunkBytes - w.buf.Len()
		if space <= 0 {
			if err := w.flushBuf(false); err != nil {
				return total, err
			}
			if w.gz != nil {
				n, err := w.gz.Write(p)
				total += n
				if err != nil {
					w.failed = err
				}
				return total, err
			}
			space = webE2EEChunkBytes
		}
		n := min(len(p), space)
		w.buf.Write(p[:n])
		p = p[n:]
		total += n
		if w.buf.Len() >= webE2EEChunkBytes {
			if err := w.flushBuf(false); err != nil {
				return total, err
			}
		}
	}
	return total, nil
}

func (w *webE2EEResponseWriter) Flush() {
	if w.finished || w.failed != nil {
		return
	}
	_ = w.flushBuf(false)
}

func (w *webE2EEResponseWriter) finish() {
	if w.finished {
		return
	}
	w.finished = true
	defer func() {
		if w.gz != nil {
			w.gz.Reset(io.Discard)
			webE2EEGzipPool.Put(w.gz)
			w.gz = nil
		}
	}()
	if w.ctx.Err() != nil || w.failed != nil {
		return
	}
	_ = w.flushBuf(true)
}

func (s *webE2EESession) enforcePolicy(ctx context.Context) bool {
	pp, err := s.host.peerPolicy(ctx, s.actor)
	if err != nil {
		s.closeWithGoAway(webE2EEGoAwayRevoked, "authorization revoked or expired")
		return false
	}
	if !pp.level.Allows(p.AccessChat) {
		s.closeWithGoAway(webE2EEGoAwayPolicyDenied, "peer access denied")
		return false
	}
	return true
}

func (s *webE2EESession) serveHTTPStream(ctx context.Context, streamID uint32, head webE2EEReqHead, bodyReader *webE2EEBodyReader) {
	if !s.enforcePolicy(ctx) {
		return
	}
	reqPath := strings.TrimSpace(head.Path)
	allowGzip := false
	if strings.HasPrefix(reqPath, "/peer/v1/") {
		for k, v := range head.Headers {
			if strings.EqualFold(strings.TrimSpace(k), "accept-encoding") &&
				strings.Contains(strings.ToLower(v), "gzip") {
				allowGzip = true
				break
			}
		}
	}
	rw := newWebE2EEResponseWriter(ctx, s, streamID, allowGzip)
	defer rw.finish()

	method := strings.ToUpper(strings.TrimSpace(head.Method))
	if method == "" {
		method = http.MethodGet
	}
	if !strings.HasPrefix(reqPath, "/") {
		http.Error(rw, "invalid path", http.StatusBadRequest)
		return
	}

	var body io.Reader = http.NoBody
	if bodyReader != nil {
		body = bodyReader
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://web-e2ee.invalid"+reqPath, body)
	if err != nil {
		http.Error(rw, "invalid request", http.StatusBadRequest)
		return
	}
	for k, v := range head.Headers {
		lk := strings.ToLower(strings.TrimSpace(k))
		if lk == "authorization" || lk == "host" || lk == "accept-encoding" {
			continue
		}
		req.Header.Set(k, v)
	}

	switch {
	case method == http.MethodGet && req.URL.Path == "/host":
		if _, err := s.host.peerPolicy(ctx, s.actor); err != nil {
			http.Error(rw, "authorization revoked", http.StatusForbidden)
			return
		}
		node, err := s.host.descriptor(ctx, s.membership)
		if err != nil {
			http.Error(rw, "device unavailable", http.StatusInternalServerError)
			return
		}
		hostName, _ := os.Hostname()
		if hostName == "" {
			hostName = "Lever"
		}
		rw.Header().Set("Content-Type", "application/json")
		if s.issuedGrant != "" {
			rw.Header().Set("X-Lever-Grant", s.issuedGrant)
		}
		var hostIdent p.Identity
		if s.actor.lan != nil {
			hostIdent = s.actor.lan.Host
		}
		_ = json.NewEncoder(rw).Encode(p.Device{
			Node:          &node,
			Identity:      hostIdent,
			SpaceID:       s.actor.scope.SpaceID,
			Name:          hostName,
			Role:          s.membership.Role,
			Platform:      runtime.GOOS,
			Online:        true,
			DesktopActive: s.host.App.DesktopActive(),
		})

	case method == http.MethodPost && req.URL.Path == "/unpair":
		if _, err := s.host.peerPolicy(ctx, s.actor); err != nil {
			http.Error(rw, "authorization revoked", http.StatusForbidden)
			return
		}
		_ = s.host.App.Store.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.Exec("DELETE FROM remote_trusted_controllers WHERE hub=? AND space=? AND controller=?", s.actor.scope.HubID, s.actor.scope.SpaceID, s.actor.device)
			return err
		})
		s.host.reload()
		rw.Header().Set("Content-Type", "application/json")
		_, _ = rw.Write([]byte("true"))

	case strings.HasPrefix(req.URL.Path, "/peer/v1/"):
		s.host.servePeer(rw, req, s.actor)

	default:
		http.NotFound(rw, req)
	}
}

// --- Virtual WebSocket Streams (Centrifuge / Terminal / Preview / System Login) ---

type webE2EEWSInMsg struct {
	msgType websocket.MessageType
	data    []byte
}

type webE2EEWSStream struct {
	id        uint32
	wsMu      sync.Mutex
	ws        *websocket.Conn
	closed    bool
	ctx       context.Context
	cancel    context.CancelFunc
	inCh      chan webE2EEWSInMsg
	closeOnce sync.Once
}

func (st *webE2EEWSStream) setWS(ws *websocket.Conn) bool {
	st.wsMu.Lock()
	if st.closed {
		st.wsMu.Unlock()
		_ = ws.CloseNow()
		return false
	}
	st.ws = ws
	st.wsMu.Unlock()
	return true
}

func (st *webE2EEWSStream) closeLocal(code websocket.StatusCode, reason string) {
	st.closeOnce.Do(func() {
		st.wsMu.Lock()
		st.closed = true
		ws := st.ws
		st.wsMu.Unlock()
		if ws != nil {
			if code < 1000 || code == 1005 || code == 1006 || code == 1015 {
				_ = ws.CloseNow()
			} else {
				_ = ws.Close(code, reason)
			}
		}
		st.cancel()
	})
}

type singleConnListener struct {
	conn   net.Conn
	addr   net.Addr
	mu     sync.Mutex
	served bool
	closed bool
	done   chan struct{}
}

func newSingleConnListener(conn net.Conn) *singleConnListener {
	return &singleConnListener{
		conn: conn,
		addr: conn.LocalAddr(),
		done: make(chan struct{}),
	}
}

func (l *singleConnListener) Accept() (net.Conn, error) {
	l.mu.Lock()
	if !l.served && !l.closed {
		l.served = true
		c := l.conn
		l.mu.Unlock()
		return c, nil
	}
	l.mu.Unlock()
	<-l.done
	return nil, net.ErrClosed
}

func (l *singleConnListener) Close() error {
	l.mu.Lock()
	if !l.closed {
		l.closed = true
		close(l.done)
	}
	l.mu.Unlock()
	return nil
}

func (l *singleConnListener) Addr() net.Addr {
	return l.addr
}

func (s *webE2EESession) sendWSClose(streamID uint32, code int, reason string) {
	_ = s.enqueueData(s.ctx, webE2EEMuxFrame{
		typ:      webE2EEFrameWSClose,
		streamID: streamID,
		payload:  encodeWebE2EEWSClose(code, reason),
	})
}

func (s *webE2EESession) handleWSOpen(frame webE2EEMuxFrame, wsSem chan struct{}, workers *sync.WaitGroup) {
	if frame.streamID == 0 {
		return
	}
	var openReq webE2EEWSOpen
	if err := json.Unmarshal(frame.payload, &openReq); err != nil {
		go s.sendWSClose(frame.streamID, 1002, "invalid ws_open")
		return
	}
	wsPath := strings.TrimSpace(openReq.Path)
	if !strings.HasPrefix(wsPath, "/peer/v1/") {
		go s.sendWSClose(frame.streamID, 4404, "invalid websocket path")
		return
	}
	select {
	case wsSem <- struct{}{}:
	default:
		go s.sendWSClose(frame.streamID, 1013, "too many websocket streams")
		return
	}

	wsCtx, wsCancel := context.WithCancel(s.ctx)
	st := &webE2EEWSStream{
		id:     frame.streamID,
		ctx:    wsCtx,
		cancel: wsCancel,
		inCh:   make(chan webE2EEWSInMsg, webE2EEWSInboundCap),
	}

	s.streamsMu.Lock()
	if _, dup := s.wsStreams[frame.streamID]; dup {
		s.streamsMu.Unlock()
		<-wsSem
		wsCancel()
		go s.sendWSClose(frame.streamID, 1002, "duplicate stream id")
		return
	}
	if _, dup := s.reqStreams[frame.streamID]; dup {
		s.streamsMu.Unlock()
		<-wsSem
		wsCancel()
		go s.sendWSClose(frame.streamID, 1002, "duplicate stream id")
		return
	}
	s.wsStreams[frame.streamID] = st
	s.streamsMu.Unlock()

	workers.Add(1)
	go func() {
		defer workers.Done()
		defer func() { <-wsSem }()
		defer func() {
			s.streamsMu.Lock()
			delete(s.wsStreams, frame.streamID)
			s.streamsMu.Unlock()
			wsCancel()
		}()
		s.serveWSStream(st, wsPath, openReq.Protocols)
	}()
}

func (s *webE2EESession) serveWSStream(st *webE2EEWSStream, wsPath string, protocols []string) {
	if !s.enforcePolicy(st.ctx) {
		return
	}
	clientConn, serverConn := net.Pipe()
	ln := newSingleConnListener(serverConn)

	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.host.servePeer(w, r, s.actor)
		}),
	}
	srvDone := make(chan struct{})
	go func() {
		defer close(srvDone)
		_ = srv.Serve(ln)
	}()

	var dialOnce sync.Once
	httpClient := &http.Client{
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(context.Context, string, string) (net.Conn, error) {
				var c net.Conn
				dialOnce.Do(func() { c = clientConn })
				if c == nil {
					return nil, net.ErrClosed
				}
				return c, nil
			},
		},
	}

	dialCtx, dialCancel := context.WithTimeout(st.ctx, 10*time.Second)
	ws, resp, err := websocket.Dial(dialCtx, "ws://web-e2ee.invalid"+wsPath, &websocket.DialOptions{
		HTTPClient:   httpClient,
		Subprotocols: protocols,
	})
	dialCancel()
	_ = ln.Close()

	if err != nil {
		_ = clientConn.Close()
		_ = serverConn.Close()
		<-srvDone
		code := 1011
		reason := err.Error()
		if resp != nil {
			switch resp.StatusCode {
			case http.StatusUnauthorized, http.StatusForbidden:
				code = webE2EEGoAwayPolicyDenied
				reason = "websocket unauthorized"
			case http.StatusNotFound:
				code = 4404
				reason = "websocket endpoint not found"
			}
		}
		s.sendWSClose(st.id, code, reason)
		return
	}

	ws.SetReadLimit(webE2EEMaxFrameBytes - webE2EEMuxHeaderBytes - 64)
	if !st.setWS(ws) {
		<-srvDone
		return
	}

	okRaw, _ := json.Marshal(webE2EEWSOpenOK{Protocol: ws.Subprotocol()})
	if err := s.enqueueCtrl(webE2EEMuxFrame{
		typ:      webE2EEFrameWSOpenOK,
		streamID: st.id,
		payload:  okRaw,
	}); err != nil {
		st.closeLocal(websocket.StatusGoingAway, "session closed")
		<-srvDone
		return
	}

	// Pump browser -> Host virtual WS frames.
	inDone := make(chan struct{})
	go func() {
		defer close(inDone)
		for {
			select {
			case <-st.ctx.Done():
				return
			case msg := <-st.inCh:
				wctx, wcancel := context.WithTimeout(st.ctx, webE2EEWriteTimeout)
				err := ws.Write(wctx, msg.msgType, msg.data)
				wcancel()
				if err != nil {
					st.cancel()
					return
				}
			}
		}
	}()

	// Pump Host virtual WS -> browser frames.
	closeCode := int(websocket.StatusNormalClosure)
	closeReason := ""
	for {
		msgType, data, err := ws.Read(st.ctx)
		if err != nil {
			var ce websocket.CloseError
			if errors.As(err, &ce) && ce.Code >= 1000 {
				closeCode = int(ce.Code)
				closeReason = ce.Reason
			} else if status := websocket.CloseStatus(err); status >= 1000 {
				closeCode = int(status)
			} else if st.ctx.Err() == nil {
				closeCode = 1006
			}
			break
		}
		flags := webE2EEFlagWSBinary
		if msgType == websocket.MessageText {
			flags = webE2EEFlagWSText
		}
		if err := s.enqueueData(st.ctx, webE2EEMuxFrame{
			typ:      webE2EEFrameWSFrame,
			flags:    flags,
			streamID: st.id,
			payload:  data,
		}); err != nil {
			closeCode = int(websocket.StatusGoingAway)
			break
		}
	}

	st.closeLocal(websocket.StatusCode(closeCode), closeReason)
	<-inDone
	<-srvDone
	if s.ctx.Err() == nil {
		s.sendWSClose(st.id, closeCode, closeReason)
	}
}

func (s *webE2EESession) handleWSFrame(frame webE2EEMuxFrame) {
	s.streamsMu.Lock()
	st := s.wsStreams[frame.streamID]
	s.streamsMu.Unlock()
	if st == nil {
		return
	}
	msgType := websocket.MessageBinary
	if frame.flags&webE2EEFlagWSText != 0 {
		msgType = websocket.MessageText
	}
	msg := webE2EEWSInMsg{
		msgType: msgType,
		data:    append([]byte(nil), frame.payload...),
	}
	select {
	case st.inCh <- msg:
	default:
		// Slow local handler / flooded inbound stream: close just this stream,
		// never block the session's main read loop.
		st.closeLocal(websocket.StatusPolicyViolation, "inbound ws buffer overflow")
		go s.sendWSClose(frame.streamID, int(websocket.StatusPolicyViolation), "inbound ws buffer overflow")
	}
}

func (s *webE2EESession) handleWSClose(frame webE2EEMuxFrame) {
	s.streamsMu.Lock()
	st := s.wsStreams[frame.streamID]
	s.streamsMu.Unlock()
	if st == nil {
		return
	}
	code, reason := decodeWebE2EEWSClose(frame.payload)
	st.closeLocal(code, reason)
}
