package relay

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	defaultDropboxTTL      = 7 * 24 * time.Hour
	maxDropboxItemBytes    = 20 << 20  // 20 MiB opaque ciphertext per item
	maxDropboxHostBytes    = 200 << 20 // 200 MiB total queued per host
	maxDropboxHostItems    = 500
	maxDropboxJSONBodySize = maxDropboxItemBytes*4/3 + 64<<10
)

// DropboxItem describes an opaque end-to-end encrypted blob waiting for an offline Host.
type DropboxItem struct {
	ID             string `json:"id"`
	Kind           string `json:"kind"` // "mailbox" | "cursor" | "blob"
	SenderDeviceID string `json:"senderDeviceId"`
	Size           int64  `json:"size"`
	CreatedAt      int64  `json:"createdAt"`
	CreatedAtNs    int64  `json:"createdAtNs,omitempty"`
	ExpiresAt      int64  `json:"expiresAt"`
	ReplaceKey     string `json:"replaceKey,omitempty"`
}

// dropboxStore persists strictly opaque ciphertext blobs on the local filesystem
// with zero SQLite dependency and zero knowledge of item plaintext.
// Per-host mutexes serialize filesystem operations for a single host without
// blocking concurrent Put/Get/List/Prune traffic belonging to other hosts.
type dropboxStore struct {
	root      string
	ttl       time.Duration
	hostLocks sync.Map // map[string]*sync.Mutex keyed by accountID+"\x00"+hostID
}

func (d *dropboxStore) lockHost(accountID, hostID string) func() {
	key := accountID + "\x00" + hostID
	v, ok := d.hostLocks.Load(key)
	if !ok {
		v, _ = d.hostLocks.LoadOrStore(key, &sync.Mutex{})
	}
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

func newDropboxStore(root string, ttl time.Duration) (*dropboxStore, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return nil, nil
	}
	if ttl <= 0 {
		ttl = defaultDropboxTTL
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	return &dropboxStore{root: root, ttl: ttl}, nil
}

func validDropboxID(id string) bool {
	if len(id) != 32 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil && strings.ToLower(id) == id
}

func validDropboxKind(kind string) bool {
	switch kind {
	case "mailbox", "cursor", "blob":
		return true
	default:
		return false
	}
}

func validDropboxReplaceKey(key string) bool {
	if key == "" {
		return true
	}
	if len(key) > 64 || len(key)%2 != 0 {
		return false
	}
	_, err := hex.DecodeString(key)
	return err == nil && strings.ToLower(key) == key
}

func effectiveDropboxCreatedAtNs(item DropboxItem) int64 {
	if item.CreatedAtNs > 0 {
		return item.CreatedAtNs
	}
	return item.CreatedAt * int64(time.Second)
}

func (d *dropboxStore) hostDir(accountID, hostID string) string {
	return filepath.Join(d.root, accountID, hostID)
}

func (d *dropboxStore) metaPath(accountID, hostID, id string) string {
	return filepath.Join(d.hostDir(accountID, hostID), id+".meta.json")
}

func (d *dropboxStore) blobPath(accountID, hostID, id string) string {
	return filepath.Join(d.hostDir(accountID, hostID), id+".bin")
}

func (d *dropboxStore) Put(accountID, hostID, senderDeviceID, kind, replaceKey string, ciphertext []byte) (DropboxItem, int, error) {
	if !validDeviceID(accountID) || !validDeviceID(hostID) || !validDeviceID(senderDeviceID) {
		return DropboxItem{}, 0, errors.New("invalid dropbox target or sender id")
	}
	if kind == "" {
		kind = "blob"
	}
	if !validDropboxKind(kind) {
		return DropboxItem{}, 0, errors.New("unsupported dropbox item kind")
	}
	replaceKey = strings.TrimSpace(replaceKey)
	if !validDropboxReplaceKey(replaceKey) {
		return DropboxItem{}, 0, errors.New("invalid dropbox replace key")
	}
	if len(ciphertext) == 0 || len(ciphertext) > maxDropboxItemBytes {
		return DropboxItem{}, 0, errors.New("ciphertext must be 1 byte to 20 MiB")
	}

	unlock := d.lockHost(accountID, hostID)
	defer unlock()

	now := time.Now().UTC()
	items, totalBytes := d.listHostLocked(accountID, hostID, now.Unix())

	var superseded []DropboxItem
	effectiveCount := len(items)
	effectiveBytes := totalBytes
	var maxCreatedNs int64
	for _, existing := range items {
		if ts := effectiveDropboxCreatedAtNs(existing); ts > maxCreatedNs {
			maxCreatedNs = ts
		}
		if replaceKey != "" && existing.Kind == kind && existing.SenderDeviceID == senderDeviceID && existing.ReplaceKey == replaceKey {
			superseded = append(superseded, existing)
			effectiveCount--
			effectiveBytes -= existing.Size
		}
	}
	if effectiveCount >= maxDropboxHostItems {
		return DropboxItem{}, len(items), errDropboxQuota("dropbox item limit reached for target host")
	}
	if effectiveBytes+int64(len(ciphertext)) > maxDropboxHostBytes {
		return DropboxItem{}, len(items), errDropboxQuota("dropbox storage limit reached for target host")
	}

	var rawID [16]byte
	if _, err := rand.Read(rawID[:]); err != nil {
		return DropboxItem{}, len(items), err
	}
	createdAtNs := now.UnixNano()
	if createdAtNs <= maxCreatedNs {
		createdAtNs = maxCreatedNs + 1
	}
	item := DropboxItem{
		ID:             hex.EncodeToString(rawID[:]),
		Kind:           kind,
		SenderDeviceID: senderDeviceID,
		Size:           int64(len(ciphertext)),
		CreatedAt:      now.Unix(),
		CreatedAtNs:    createdAtNs,
		ExpiresAt:      now.Add(d.ttl).Unix(),
		ReplaceKey:     replaceKey,
	}

	dir := d.hostDir(accountID, hostID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return DropboxItem{}, len(items), err
	}
	if err := writeAtomic(d.blobPath(accountID, hostID, item.ID), ciphertext); err != nil {
		return DropboxItem{}, len(items), err
	}
	metaBytes, err := json.Marshal(item)
	if err != nil {
		_ = os.Remove(d.blobPath(accountID, hostID, item.ID))
		return DropboxItem{}, len(items), err
	}
	if err := writeAtomic(d.metaPath(accountID, hostID, item.ID), metaBytes); err != nil {
		_ = os.Remove(d.blobPath(accountID, hostID, item.ID))
		return DropboxItem{}, len(items), err
	}
	// Remove superseded blobs only after the replacement item is durably committed on disk.
	for _, old := range superseded {
		d.removeItemLocked(accountID, hostID, old.ID)
	}
	return item, effectiveCount + 1, nil
}

func (d *dropboxStore) List(accountID, hostID string) []DropboxItem {
	unlock := d.lockHost(accountID, hostID)
	defer unlock()
	items, _ := d.listHostLocked(accountID, hostID, time.Now().UTC().Unix())
	return items
}

func (d *dropboxStore) PendingCount(accountID, hostID string) int {
	if d == nil {
		return 0
	}
	return len(d.List(accountID, hostID))
}

func (d *dropboxStore) Get(accountID, hostID, itemID string) (DropboxItem, []byte, error) {
	if !validDeviceID(accountID) || !validDeviceID(hostID) || !validDropboxID(itemID) {
		return DropboxItem{}, nil, os.ErrNotExist
	}
	unlock := d.lockHost(accountID, hostID)
	defer unlock()

	metaRaw, err := os.ReadFile(d.metaPath(accountID, hostID, itemID))
	if err != nil {
		return DropboxItem{}, nil, err
	}
	var item DropboxItem
	if err := json.Unmarshal(metaRaw, &item); err != nil {
		return DropboxItem{}, nil, os.ErrNotExist
	}
	if item.ExpiresAt <= time.Now().UTC().Unix() {
		d.removeItemLocked(accountID, hostID, itemID)
		return DropboxItem{}, nil, os.ErrNotExist
	}
	blob, err := os.ReadFile(d.blobPath(accountID, hostID, itemID))
	if err != nil {
		return DropboxItem{}, nil, err
	}
	return item, blob, nil
}

func (d *dropboxStore) Delete(accountID, hostID, itemID string) bool {
	if !validDeviceID(accountID) || !validDeviceID(hostID) || !validDropboxID(itemID) {
		return false
	}
	unlock := d.lockHost(accountID, hostID)
	defer unlock()
	_, err := os.Stat(d.metaPath(accountID, hostID, itemID))
	d.removeItemLocked(accountID, hostID, itemID)
	return err == nil
}

func (d *dropboxStore) PruneAll() {
	if d == nil {
		return
	}
	now := time.Now().UTC().Unix()
	accounts, err := os.ReadDir(d.root)
	if err != nil {
		return
	}
	for _, acc := range accounts {
		if !acc.IsDir() {
			continue
		}
		accPath := filepath.Join(d.root, acc.Name())
		hosts, err := os.ReadDir(accPath)
		if err != nil {
			continue
		}
		for _, h := range hosts {
			if !h.IsDir() {
				continue
			}
			unlock := d.lockHost(acc.Name(), h.Name())
			items, _ := d.listHostLocked(acc.Name(), h.Name(), now)
			if len(items) == 0 {
				_ = os.Remove(filepath.Join(accPath, h.Name()))
			}
			unlock()
		}
		_ = os.Remove(accPath)
	}
}

func (d *dropboxStore) listHostLocked(accountID, hostID string, nowUnix int64) ([]DropboxItem, int64) {
	dir := d.hostDir(accountID, hostID)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []DropboxItem{}, 0
	}
	items := make([]DropboxItem, 0, len(entries)/2)
	var total int64
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".meta.json") {
			continue
		}
		id := strings.TrimSuffix(name, ".meta.json")
		if !validDropboxID(id) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		var item DropboxItem
		if err := json.Unmarshal(raw, &item); err != nil || item.ExpiresAt <= nowUnix {
			d.removeItemLocked(accountID, hostID, id)
			continue
		}
		items = append(items, item)
		total += item.Size
	}
	sort.Slice(items, func(i, j int) bool {
		ti := effectiveDropboxCreatedAtNs(items[i])
		tj := effectiveDropboxCreatedAtNs(items[j])
		if ti == tj {
			return items[i].ID < items[j].ID
		}
		return ti < tj
	})
	return items, total
}

func (d *dropboxStore) removeItemLocked(accountID, hostID, id string) {
	_ = os.Remove(d.metaPath(accountID, hostID, id))
	_ = os.Remove(d.blobPath(accountID, hostID, id))
}

func writeAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

type errDropboxQuota string

func (e errDropboxQuota) Error() string { return string(e) }

// --- HTTP handlers ---

func (r *Relay) handleDropboxPut(w http.ResponseWriter, req *http.Request) {
	if r.dropbox == nil {
		writeError(w, http.StatusNotFound, "encrypted dropbox is disabled on this relay")
		return
	}
	targetHostID := strings.TrimSpace(req.PathValue("hostId"))
	token, _ := extractRequestTicket(req)
	deviceID := strings.TrimSpace(req.Header.Get("X-Lever-Device-ID"))
	proto := strings.TrimSpace(req.Header.Get("X-Lever-Protocol"))
	if proto == "" {
		proto = ProtocolMTLS
	}

	p, status, err := r.authenticate(req.Context(), ActionConnect, token, deviceID, targetHostID, proto, false)
	if err != nil {
		writeError(w, status, err.Error())
		return
	}
	if p.TargetHostID != targetHostID {
		writeError(w, http.StatusForbidden, "ticket target host mismatch")
		return
	}

	ct := strings.ToLower(strings.TrimSpace(req.Header.Get("Content-Type")))
	var kind string
	var replaceKey string
	var ciphertext []byte
	if strings.HasPrefix(ct, "application/octet-stream") {
		kind = strings.TrimSpace(req.Header.Get("X-Lever-Dropbox-Kind"))
		replaceKey = strings.TrimSpace(req.Header.Get("X-Lever-Dropbox-Replace-Key"))
		req.Body = http.MaxBytesReader(w, req.Body, maxDropboxItemBytes+1)
		raw, err := io.ReadAll(req.Body)
		if err != nil {
			writeError(w, http.StatusRequestEntityTooLarge, "ciphertext payload too large")
			return
		}
		ciphertext = raw
	} else {
		var in struct {
			Kind       string `json:"kind"`
			ReplaceKey string `json:"replaceKey"`
			Ciphertext string `json:"ciphertext"`
		}
		if err := decodeJSONLimit(req, &in, maxDropboxJSONBodySize); err != nil {
			writeError(w, http.StatusBadRequest, "invalid dropbox payload")
			return
		}
		kind = strings.TrimSpace(in.Kind)
		replaceKey = strings.TrimSpace(in.ReplaceKey)
		if replaceKey == "" {
			replaceKey = strings.TrimSpace(req.Header.Get("X-Lever-Dropbox-Replace-Key"))
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(in.Ciphertext))
		if err != nil {
			raw, err = base64.RawURLEncoding.DecodeString(strings.TrimSpace(in.Ciphertext))
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, "ciphertext must be valid base64")
			return
		}
		ciphertext = raw
	}

	item, pending, err := r.dropbox.Put(p.AccountID, targetHostID, p.DeviceID, kind, replaceKey, ciphertext)
	if err != nil {
		var qe errDropboxQuota
		if errors.As(err, &qe) {
			writeError(w, http.StatusInsufficientStorage, qe.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	r.metrics.dropboxStored.Add(1)
	r.recordAccountBytes(p.AccountID, int64(len(ciphertext)), 0)
	r.notifyHostDropbox(p.AccountID, targetHostID, pending)
	writeJSON(w, http.StatusCreated, map[string]any{
		"item":    item,
		"pending": pending,
	})
}

func (r *Relay) handleDropboxList(w http.ResponseWriter, req *http.Request) {
	if r.dropbox == nil {
		writeError(w, http.StatusNotFound, "encrypted dropbox is disabled on this relay")
		return
	}
	token, _ := extractRequestTicket(req)
	deviceID := strings.TrimSpace(req.Header.Get("X-Lever-Device-ID"))
	p, status, err := r.authenticate(req.Context(), ActionHost, token, deviceID, "", "", false)
	if err != nil {
		writeError(w, status, err.Error())
		return
	}
	items := r.dropbox.List(p.AccountID, p.DeviceID)
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (r *Relay) handleDropboxGet(w http.ResponseWriter, req *http.Request) {
	if r.dropbox == nil {
		writeError(w, http.StatusNotFound, "encrypted dropbox is disabled on this relay")
		return
	}
	token, _ := extractRequestTicket(req)
	deviceID := strings.TrimSpace(req.Header.Get("X-Lever-Device-ID"))
	p, status, err := r.authenticate(req.Context(), ActionHost, token, deviceID, "", "", false)
	if err != nil {
		writeError(w, status, err.Error())
		return
	}
	itemID := strings.TrimSpace(req.PathValue("itemId"))
	item, blob, err := r.dropbox.Get(p.AccountID, p.DeviceID, itemID)
	if err != nil {
		writeError(w, http.StatusNotFound, "dropbox item not found")
		return
	}
	r.recordAccountBytes(p.AccountID, 0, int64(len(blob)))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Lever-Dropbox-Kind", item.Kind)
	w.Header().Set("X-Lever-Sender-Device-ID", item.SenderDeviceID)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(blob)
}

func (r *Relay) handleDropboxDelete(w http.ResponseWriter, req *http.Request) {
	if r.dropbox == nil {
		writeError(w, http.StatusNotFound, "encrypted dropbox is disabled on this relay")
		return
	}
	token, _ := extractRequestTicket(req)
	deviceID := strings.TrimSpace(req.Header.Get("X-Lever-Device-ID"))
	p, status, err := r.authenticate(req.Context(), ActionHost, token, deviceID, "", "", false)
	if err != nil {
		writeError(w, status, err.Error())
		return
	}
	itemID := strings.TrimSpace(req.PathValue("itemId"))
	if !r.dropbox.Delete(p.AccountID, p.DeviceID, itemID) {
		writeError(w, http.StatusNotFound, "dropbox item not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
