// Package secretstore provides unified, envelope-encrypted local secret storage
// for Lever Host processes.
//
// Design:
//   - All host credentials live under <dataDir>/secrets/<namespace>.vault,
//     encrypted with XChaCha20-Poly1305 using per-file HKDF-SHA256 keys derived
//     from a single 32-byte key-encryption key (KEK).
//   - The KEK is hosted in the OS secret store when available (macOS Keychain,
//     Windows DPAPI, Linux Secret Service) and falls back cleanly in auto mode
//     to an owner-only master.key file on headless/SSH/dev environments.
//   - Existing vaults fail closed if their KEK is locked or mismatched, rather
//     than silently generating a new key and stranding credentials.
package secretstore

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/hkdf"
)

const (
	// ModeAuto prefers OS KEK protection when available and falls back to an
	// owner-only local key file in headless, SSH, or unsigned dev environments.
	ModeAuto = "auto"
	// ModeOS requires the OS KEK provider and fails closed when unavailable.
	ModeOS = "os"
	// ModeFile stores the KEK in an owner-only local key file without touching
	// OS keyrings (useful for portable data directories, CI, and tests).
	ModeFile = "file"

	KEKSourceMacOSKeychain      = "macos_keychain"
	KEKSourceWindowsDPAPI       = "windows_dpapi"
	KEKSourceLinuxSecretService = "linux_secret_service"
	KEKSourceFile               = "file"

	kekSize             = 32
	vaultSaltSize       = 32
	vaultMetaVersion    = 1
	vaultFormatVersion  = 1
	vaultPayloadVersion = 1
	maxSecretKeyBytes   = 256
)

var (
	vaultMagic = [4]byte{'L', 'V', 'L', 'T'}

	namespaceRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

	ErrInvalidNamespace  = errors.New("invalid secret namespace")
	ErrInvalidKey        = errors.New("invalid secret key")
	ErrVaultVersionNewer = errors.New("secret vault format is newer than this binary supports")
	ErrVaultLocked       = errors.New("secret vault key is locked or unavailable")
	ErrVaultKeyMismatch  = errors.New("secret vault key does not match existing vault")
	ErrVaultCorrupt      = errors.New("secret vault file is corrupted")
)

// KEKProvider stores and retrieves the single 32-byte master key (KEK) for a
// Lever data directory.
type KEKProvider interface {
	Source() string
	Available() (bool, string)
	Load(account string) ([]byte, bool, error)
	Save(account string, key []byte) error
	Delete(account string) error
}

// Options customizes Store initialization (primarily for testing and CLI flags).
type Options struct {
	Mode       string
	OSProvider KEKProvider
}

// Status reports the active secret store backend for diagnostics (`lever doctor`).
type Status struct {
	Backend        string `json:"backend"`
	Encrypted      bool   `json:"encrypted"`
	FallbackReason string `json:"fallbackReason,omitempty"`
}

type vaultMeta struct {
	Version        int    `json:"version"`
	KEKSource      string `json:"kekSource"`
	KEKFingerprint string `json:"kekFingerprint"`
}

type vaultPayload struct {
	Version int               `json:"version"`
	Entries map[string][]byte `json:"entries"`
}

type cachedNamespace struct {
	size    int64
	modTime int64
	hash    [32]byte
	entries map[string][]byte
}

// Store manages namespaced, AEAD-encrypted secrets under <dataDir>/secrets.
type Store struct {
	dir            string
	account        string
	kekSource      string
	fallbackReason string

	mu    sync.RWMutex
	kek   []byte
	cache map[string]*cachedNamespace
	nsMu  map[string]*sync.Mutex
	closed bool
}

// Open initializes or opens the secret store under <dataDir>/secrets using
// LEVER_SECRET_STORE (defaulting to auto, or file during `go test`).
func Open(dataDir string) (*Store, error) {
	return OpenWithOptions(dataDir, Options{})
}

// OpenWithOptions initializes or opens the secret store with explicit options.
func OpenWithOptions(dataDir string, opts Options) (*Store, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, errors.New("secret store data directory is required")
	}
	absDir, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, err
	}
	if resolved, err := filepath.EvalSymlinks(absDir); err == nil {
		absDir = resolved
	}
	secretsDir := filepath.Join(absDir, "secrets")
	if err := ensurePrivateDir(secretsDir); err != nil {
		return nil, fmt.Errorf("prepare secrets directory: %w", err)
	}

	mode := normalizeMode(opts.Mode)
	account := computeAccount(absDir)
	osProv := opts.OSProvider
	if osProv == nil {
		osProv = newPlatformKEKProvider(secretsDir)
	}

	metaPath := filepath.Join(secretsDir, "vault.meta")
	meta, hasMeta, err := readVaultMeta(metaPath)
	if err != nil {
		return nil, err
	}
	if hasMeta && meta.Version > vaultMetaVersion {
		return nil, fmt.Errorf("%w: meta version %d", ErrVaultVersionNewer, meta.Version)
	}

	var (
		kek            []byte
		kekSource      string
		fallbackReason string
	)

	if hasMeta {
		kek, kekSource, fallbackReason, err = openExistingKEK(secretsDir, metaPath, meta, mode, account, osProv)
		if err != nil {
			return nil, err
		}
	} else {
		// Refuse to generate a fresh KEK if vault files exist without metadata.
		if existing, _ := filepath.Glob(filepath.Join(secretsDir, "*.vault")); len(existing) > 0 {
			return nil, fmt.Errorf("%w: found vault files without vault.meta", ErrVaultCorrupt)
		}
		kek, kekSource, fallbackReason, err = initFreshKEK(secretsDir, metaPath, mode, account, osProv)
		if err != nil {
			return nil, err
		}
	}

	return &Store{
		dir:            secretsDir,
		account:        account,
		kekSource:      kekSource,
		fallbackReason: fallbackReason,
		kek:            kek,
		cache:          make(map[string]*cachedNamespace),
		nsMu:           make(map[string]*sync.Mutex),
	}, nil
}

func normalizeMode(explicit string) string {
	raw := strings.ToLower(strings.TrimSpace(explicit))
	if raw == "" {
		raw = strings.ToLower(strings.TrimSpace(os.Getenv("LEVER_SECRET_STORE")))
	}
	switch raw {
	case ModeFile:
		return ModeFile
	case ModeOS, "keyring":
		return ModeOS
	case ModeAuto:
		return ModeAuto
	default:
		// Keep `go test` hermetic without polluting the developer's OS keyring.
		if testing.Testing() {
			return ModeFile
		}
		return ModeAuto
	}
}

func computeAccount(canonicalDataDir string) string {
	sum := sha256.Sum256([]byte("lever-vault-account-v1:" + canonicalDataDir))
	return "vault|" + hex.EncodeToString(sum[:8])
}

func kekFingerprint(kek []byte) string {
	h := sha256.New()
	h.Write([]byte("lever-kek-fp-v1:"))
	h.Write(kek)
	sum := h.Sum(nil)
	return hex.EncodeToString(sum[:8])
}

func generateKEK() ([]byte, error) {
	key := make([]byte, kekSize)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, err
	}
	return key, nil
}

func masterKeyPath(secretsDir string) string {
	return filepath.Join(secretsDir, "master.key")
}

func loadFileKEK(secretsDir string) ([]byte, bool, error) {
	raw, err := os.ReadFile(masterKeyPath(secretsDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	trimmed := strings.TrimSpace(string(raw))
	key, err := base64.StdEncoding.DecodeString(trimmed)
	if err != nil || len(key) != kekSize {
		return nil, false, fmt.Errorf("%w: invalid master.key", ErrVaultCorrupt)
	}
	return key, true, nil
}

func saveFileKEK(secretsDir string, key []byte) error {
	encoded := []byte(base64.StdEncoding.EncodeToString(key) + "\n")
	defer wipeBytes(encoded)
	return WritePrivateFileAtomic(masterKeyPath(secretsDir), encoded)
}

func removeFileKEK(secretsDir string) {
	_ = os.Remove(masterKeyPath(secretsDir))
}

func readVaultMeta(path string) (vaultMeta, bool, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return vaultMeta{}, false, nil
	}
	if err != nil {
		return vaultMeta{}, false, err
	}
	var meta vaultMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return vaultMeta{}, false, fmt.Errorf("%w: invalid vault.meta: %v", ErrVaultCorrupt, err)
	}
	if meta.Version <= 0 || meta.KEKSource == "" || meta.KEKFingerprint == "" {
		return vaultMeta{}, false, fmt.Errorf("%w: incomplete vault.meta", ErrVaultCorrupt)
	}
	return meta, true, nil
}

func writeVaultMeta(path string, meta vaultMeta) error {
	raw, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return WritePrivateFileAtomic(path, raw)
}

func initFreshKEK(secretsDir, metaPath, mode, account string, osProv KEKProvider) ([]byte, string, string, error) {
	kek, err := generateKEK()
	if err != nil {
		return nil, "", "", err
	}

	fallbackReason := ""
	switch mode {
	case ModeOS:
		if osProv == nil {
			wipeBytes(kek)
			return nil, "", "", fmt.Errorf("%w: OS secret store is unsupported on %s", ErrVaultLocked, runtime.GOOS)
		}
		if ok, reason := osProv.Available(); !ok {
			wipeBytes(kek)
			return nil, "", "", fmt.Errorf("%w: %s", ErrVaultLocked, reason)
		}
		if err := osProv.Save(account, kek); err != nil {
			wipeBytes(kek)
			return nil, "", "", fmt.Errorf("%w: save KEK to %s: %v", ErrVaultLocked, osProv.Source(), err)
		}
		verify, found, err := osProv.Load(account)
		if err != nil || !found || !bytes.Equal(verify, kek) {
			_ = osProv.Delete(account)
			wipeBytes(verify)
			wipeBytes(kek)
			return nil, "", "", fmt.Errorf("%w: verify KEK in %s failed", ErrVaultLocked, osProv.Source())
		}
		wipeBytes(verify)
		meta := vaultMeta{
			Version:        vaultMetaVersion,
			KEKSource:      osProv.Source(),
			KEKFingerprint: kekFingerprint(kek),
		}
		if err := writeVaultMeta(metaPath, meta); err != nil {
			_ = osProv.Delete(account)
			wipeBytes(kek)
			return nil, "", "", err
		}
		removeFileKEK(secretsDir)
		return kek, osProv.Source(), "", nil

	case ModeAuto:
		if osProv != nil {
			if ok, reason := osProv.Available(); ok {
				if err := osProv.Save(account, kek); err == nil {
					verify, found, vErr := osProv.Load(account)
					if vErr == nil && found && bytes.Equal(verify, kek) {
						wipeBytes(verify)
						meta := vaultMeta{
							Version:        vaultMetaVersion,
							KEKSource:      osProv.Source(),
							KEKFingerprint: kekFingerprint(kek),
						}
						if err := writeVaultMeta(metaPath, meta); err != nil {
							_ = osProv.Delete(account)
							wipeBytes(kek)
							return nil, "", "", err
						}
						removeFileKEK(secretsDir)
						return kek, osProv.Source(), "", nil
					}
					wipeBytes(verify)
					_ = osProv.Delete(account)
					fallbackReason = fmt.Sprintf("%s readback failed", osProv.Source())
				} else {
					fallbackReason = fmt.Sprintf("%s unavailable: %v", osProv.Source(), err)
				}
			} else {
				fallbackReason = reason
			}
		} else {
			fallbackReason = fmt.Sprintf("no OS keyring backend on %s", runtime.GOOS)
		}
		// Fall through to owner-only master.key file.
	}

	if err := saveFileKEK(secretsDir, kek); err != nil {
		wipeBytes(kek)
		return nil, "", "", err
	}
	meta := vaultMeta{
		Version:        vaultMetaVersion,
		KEKSource:      KEKSourceFile,
		KEKFingerprint: kekFingerprint(kek),
	}
	if err := writeVaultMeta(metaPath, meta); err != nil {
		removeFileKEK(secretsDir)
		wipeBytes(kek)
		return nil, "", "", err
	}
	return kek, KEKSourceFile, fallbackReason, nil
}

func openExistingKEK(secretsDir, metaPath string, meta vaultMeta, mode, account string, osProv KEKProvider) ([]byte, string, string, error) {
	loadBySource := func(source string) ([]byte, error) {
		if source == KEKSourceFile {
			key, found, err := loadFileKEK(secretsDir)
			if err != nil {
				return nil, err
			}
			if !found {
				return nil, fmt.Errorf("%w: master.key is missing", ErrVaultLocked)
			}
			return key, nil
		}
		if osProv == nil || osProv.Source() != source {
			return nil, fmt.Errorf("%w: vault requires %s backend which is unavailable on %s", ErrVaultLocked, source, runtime.GOOS)
		}
		if ok, reason := osProv.Available(); !ok {
			return nil, fmt.Errorf("%w: %s is unavailable (%s)", ErrVaultLocked, source, reason)
		}
		key, found, err := osProv.Load(account)
		if err != nil {
			return nil, fmt.Errorf("%w: load KEK from %s: %v", ErrVaultLocked, source, err)
		}
		if !found || len(key) != kekSize {
			wipeBytes(key)
			return nil, fmt.Errorf("%w: vault key not found in %s", ErrVaultLocked, source)
		}
		return key, nil
	}

	kek, err := loadBySource(meta.KEKSource)
	if err != nil {
		return nil, "", "", err
	}
	if kekFingerprint(kek) != meta.KEKFingerprint {
		wipeBytes(kek)
		return nil, "", "", fmt.Errorf("%w: KEK fingerprint mismatch for backend %s", ErrVaultKeyMismatch, meta.KEKSource)
	}

	// Explicit backend migration requested via LEVER_SECRET_STORE=os or file.
	if mode == ModeOS && meta.KEKSource == KEKSourceFile {
		if osProv == nil {
			wipeBytes(kek)
			return nil, "", "", fmt.Errorf("%w: OS secret store is unsupported on %s", ErrVaultLocked, runtime.GOOS)
		}
		if ok, reason := osProv.Available(); !ok {
			wipeBytes(kek)
			return nil, "", "", fmt.Errorf("%w: %s", ErrVaultLocked, reason)
		}
		if err := osProv.Save(account, kek); err != nil {
			wipeBytes(kek)
			return nil, "", "", fmt.Errorf("%w: migrate KEK to %s: %v", ErrVaultLocked, osProv.Source(), err)
		}
		verify, found, vErr := osProv.Load(account)
		if vErr != nil || !found || !bytes.Equal(verify, kek) {
			_ = osProv.Delete(account)
			wipeBytes(verify)
			wipeBytes(kek)
			return nil, "", "", fmt.Errorf("%w: verify migrated KEK in %s failed", ErrVaultLocked, osProv.Source())
		}
		wipeBytes(verify)
		nextMeta := vaultMeta{
			Version:        vaultMetaVersion,
			KEKSource:      osProv.Source(),
			KEKFingerprint: meta.KEKFingerprint,
		}
		if err := writeVaultMeta(metaPath, nextMeta); err != nil {
			wipeBytes(kek)
			return nil, "", "", err
		}
		removeFileKEK(secretsDir)
		return kek, osProv.Source(), "", nil
	}

	if mode == ModeFile && meta.KEKSource != KEKSourceFile {
		if err := saveFileKEK(secretsDir, kek); err != nil {
			wipeBytes(kek)
			return nil, "", "", err
		}
		nextMeta := vaultMeta{
			Version:        vaultMetaVersion,
			KEKSource:      KEKSourceFile,
			KEKFingerprint: meta.KEKFingerprint,
		}
		if err := writeVaultMeta(metaPath, nextMeta); err != nil {
			removeFileKEK(secretsDir)
			wipeBytes(kek)
			return nil, "", "", err
		}
		if osProv != nil {
			_ = osProv.Delete(account)
		}
		return kek, KEKSourceFile, "explicit file mode", nil
	}

	fallbackReason := ""
	if meta.KEKSource == KEKSourceFile {
		if mode == ModeFile {
			fallbackReason = "file mode"
		} else if osProv == nil {
			fallbackReason = fmt.Sprintf("no OS keyring backend on %s", runtime.GOOS)
		} else if ok, reason := osProv.Available(); !ok {
			fallbackReason = reason
		} else {
			fallbackReason = "initialized with local owner-only key file"
		}
	}
	return kek, meta.KEKSource, fallbackReason, nil
}

// Status returns non-secret diagnostic status for this secret store.
func (s *Store) Status() Status {
	if s == nil {
		return Status{}
	}
	return Status{
		Backend:        s.kekSource,
		Encrypted:      true,
		FallbackReason: s.fallbackReason,
	}
}

// Dir returns the secrets directory path (<dataDir>/secrets).
func (s *Store) Dir() string {
	if s == nil {
		return ""
	}
	return s.dir
}

// Close wipes the in-memory KEK and clears decrypted caches.
func (s *Store) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	wipeBytes(s.kek)
	s.kek = nil
	for _, c := range s.cache {
		for _, v := range c.entries {
			wipeBytes(v)
		}
	}
	clear(s.cache)
}

// ValidateNamespace checks that namespace is a safe filename stem.
func ValidateNamespace(ns string) error {
	if !namespaceRe.MatchString(ns) {
		return fmt.Errorf("%w: %q", ErrInvalidNamespace, ns)
	}
	return nil
}

// ValidateKey checks that key is non-empty and free of path/control characters.
func ValidateKey(key string) error {
	if key == "" || len(key) > maxSecretKeyBytes || key == "." || key == ".." {
		return ErrInvalidKey
	}
	if strings.ContainsAny(key, "/\\\x00\r\n") {
		return ErrInvalidKey
	}
	return nil
}

func (s *Store) lockNamespace(namespace string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.nsMu[namespace]
	if !ok {
		m = &sync.Mutex{}
		s.nsMu[namespace] = m
	}
	return m
}

func (s *Store) vaultPath(namespace string) string {
	return filepath.Join(s.dir, namespace+".vault")
}

// Get retrieves a copy of the secret bytes stored under (namespace, key).
func (s *Store) Get(namespace, key string) ([]byte, bool, error) {
	if err := ValidateNamespace(namespace); err != nil {
		return nil, false, err
	}
	if err := ValidateKey(key); err != nil {
		return nil, false, err
	}
	nsMu := s.lockNamespace(namespace)
	nsMu.Lock()
	defer nsMu.Unlock()

	entries, err := s.loadNamespaceLocked(namespace)
	if err != nil {
		return nil, false, err
	}
	val, ok := entries[key]
	if !ok {
		return nil, false, nil
	}
	return slices.Clone(val), true, nil
}

// GetJSON retrieves and unmarshals a JSON secret into dst.
func (s *Store) GetJSON(namespace, key string, dst any) (bool, error) {
	raw, ok, err := s.Get(namespace, key)
	if err != nil || !ok {
		return false, err
	}
	defer wipeBytes(raw)
	if err := json.Unmarshal(raw, dst); err != nil {
		return false, err
	}
	return true, nil
}

// Set encrypts and atomically persists value under (namespace, key).
func (s *Store) Set(namespace, key string, value []byte) error {
	if err := ValidateNamespace(namespace); err != nil {
		return err
	}
	if err := ValidateKey(key); err != nil {
		return err
	}
	nsMu := s.lockNamespace(namespace)
	nsMu.Lock()
	defer nsMu.Unlock()

	entries, err := s.loadNamespaceLocked(namespace)
	if err != nil {
		return err
	}
	next := cloneEntries(entries)
	next[key] = slices.Clone(value)
	return s.saveNamespaceLocked(namespace, next)
}

// SetJSON marshals value as JSON and persists it under (namespace, key).
func (s *Store) SetJSON(namespace, key string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	defer wipeBytes(raw)
	return s.Set(namespace, key, raw)
}

// Delete removes key from namespace if present.
func (s *Store) Delete(namespace, key string) error {
	if err := ValidateNamespace(namespace); err != nil {
		return err
	}
	if err := ValidateKey(key); err != nil {
		return err
	}
	nsMu := s.lockNamespace(namespace)
	nsMu.Lock()
	defer nsMu.Unlock()

	entries, err := s.loadNamespaceLocked(namespace)
	if err != nil {
		return err
	}
	if _, ok := entries[key]; !ok {
		return nil
	}
	next := cloneEntries(entries)
	delete(next, key)
	if len(next) == 0 {
		path := s.vaultPath(namespace)
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		s.mu.Lock()
		delete(s.cache, namespace)
		s.mu.Unlock()
		return nil
	}
	return s.saveNamespaceLocked(namespace, next)
}

// ListKeys returns the sorted keys stored in namespace (never secret values).
func (s *Store) ListKeys(namespace string) ([]string, error) {
	if err := ValidateNamespace(namespace); err != nil {
		return nil, err
	}
	nsMu := s.lockNamespace(namespace)
	nsMu.Lock()
	defer nsMu.Unlock()

	entries, err := s.loadNamespaceLocked(namespace)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(entries))
	for k := range entries {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys, nil
}

func cloneEntries(in map[string][]byte) map[string][]byte {
	out := make(map[string][]byte, len(in))
	for k, v := range in {
		out[k] = slices.Clone(v)
	}
	return out
}

func (s *Store) loadNamespaceLocked(namespace string) (map[string][]byte, error) {
	path := s.vaultPath(namespace)
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		s.mu.Lock()
		delete(s.cache, namespace)
		s.mu.Unlock()
		return map[string][]byte{}, nil
	}
	if err != nil {
		return nil, err
	}

	s.mu.RLock()
	if s.closed {
		s.mu.RUnlock()
		return nil, errors.New("secret store is closed")
	}
	cached := s.cache[namespace]
	kek := slices.Clone(s.kek)
	s.mu.RUnlock()
	defer wipeBytes(kek)

	if cached != nil && cached.size == info.Size() && cached.modTime == info.ModTime().UnixNano() {
		return cached.entries, nil
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	if cached != nil && cached.hash == sum {
		s.mu.Lock()
		cached.size = info.Size()
		cached.modTime = info.ModTime().UnixNano()
		s.mu.Unlock()
		return cached.entries, nil
	}

	payload, err := unsealVault(kek, namespace, raw)
	if err != nil {
		return nil, err
	}
	if payload.Version > vaultPayloadVersion {
		return nil, fmt.Errorf("%w: payload version %d", ErrVaultVersionNewer, payload.Version)
	}
	if payload.Entries == nil {
		payload.Entries = map[string][]byte{}
	}

	s.mu.Lock()
	if !s.closed {
		s.cache[namespace] = &cachedNamespace{
			size:    info.Size(),
			modTime: info.ModTime().UnixNano(),
			hash:    sum,
			entries: payload.Entries,
		}
	}
	s.mu.Unlock()
	return payload.Entries, nil
}

func (s *Store) saveNamespaceLocked(namespace string, entries map[string][]byte) error {
	s.mu.RLock()
	if s.closed {
		s.mu.RUnlock()
		return errors.New("secret store is closed")
	}
	kek := slices.Clone(s.kek)
	s.mu.RUnlock()
	defer wipeBytes(kek)

	sealed, err := sealVault(kek, namespace, vaultPayload{
		Version: vaultPayloadVersion,
		Entries: entries,
	})
	if err != nil {
		return err
	}
	path := s.vaultPath(namespace)
	if err := WritePrivateFileAtomic(path, sealed); err != nil {
		return err
	}
	info, statErr := os.Stat(path)
	sum := sha256.Sum256(sealed)
	s.mu.Lock()
	if !s.closed {
		if statErr == nil {
			s.cache[namespace] = &cachedNamespace{
				size:    info.Size(),
				modTime: info.ModTime().UnixNano(),
				hash:    sum,
				entries: entries,
			}
		} else {
			delete(s.cache, namespace)
		}
	}
	s.mu.Unlock()
	return nil
}

func deriveDEK(kek, salt []byte, namespace string) ([]byte, error) {
	r := hkdf.New(sha256.New, kek, salt, []byte("lever-vault-v1:"+namespace))
	dek := make([]byte, chacha20poly1305.KeySize)
	if _, err := io.ReadFull(r, dek); err != nil {
		return nil, err
	}
	return dek, nil
}

func buildVaultAAD(version byte, namespace string, salt []byte) []byte {
	aad := make([]byte, 0, len(vaultMagic)+1+len(namespace)+1+len(salt))
	aad = append(aad, vaultMagic[:]...)
	aad = append(aad, version)
	aad = append(aad, namespace...)
	aad = append(aad, 0)
	aad = append(aad, salt...)
	return aad
}

func sealVault(kek []byte, namespace string, payload vaultPayload) ([]byte, error) {
	plaintext, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	defer wipeBytes(plaintext)

	salt := make([]byte, vaultSaltSize)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return nil, err
	}
	nonce := make([]byte, chacha20poly1305.NonceSizeX)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	dek, err := deriveDEK(kek, salt, namespace)
	if err != nil {
		return nil, err
	}
	defer wipeBytes(dek)

	aead, err := chacha20poly1305.NewX(dek)
	if err != nil {
		return nil, err
	}
	aad := buildVaultAAD(vaultFormatVersion, namespace, salt)
	ciphertext := aead.Seal(nil, nonce, plaintext, aad)

	out := make([]byte, 0, len(vaultMagic)+1+len(salt)+len(nonce)+len(ciphertext))
	out = append(out, vaultMagic[:]...)
	out = append(out, vaultFormatVersion)
	out = append(out, salt...)
	out = append(out, nonce...)
	out = append(out, ciphertext...)
	return out, nil
}

func unsealVault(kek []byte, namespace string, raw []byte) (vaultPayload, error) {
	headerLen := len(vaultMagic) + 1 + vaultSaltSize + chacha20poly1305.NonceSizeX
	if len(raw) < headerLen+chacha20poly1305.Overhead {
		return vaultPayload{}, fmt.Errorf("%w: truncated vault file", ErrVaultCorrupt)
	}
	if !bytes.Equal(raw[:len(vaultMagic)], vaultMagic[:]) {
		return vaultPayload{}, fmt.Errorf("%w: invalid vault header", ErrVaultCorrupt)
	}
	version := raw[len(vaultMagic)]
	if version > vaultFormatVersion {
		return vaultPayload{}, fmt.Errorf("%w: format version %d", ErrVaultVersionNewer, version)
	}
	if version != vaultFormatVersion {
		return vaultPayload{}, fmt.Errorf("%w: unsupported format version %d", ErrVaultCorrupt, version)
	}

	saltStart := len(vaultMagic) + 1
	nonceStart := saltStart + vaultSaltSize
	ctStart := nonceStart + chacha20poly1305.NonceSizeX

	salt := raw[saltStart:nonceStart]
	nonce := raw[nonceStart:ctStart]
	ciphertext := raw[ctStart:]

	dek, err := deriveDEK(kek, salt, namespace)
	if err != nil {
		return vaultPayload{}, err
	}
	defer wipeBytes(dek)

	aead, err := chacha20poly1305.NewX(dek)
	if err != nil {
		return vaultPayload{}, err
	}
	aad := buildVaultAAD(version, namespace, salt)
	plaintext, err := aead.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return vaultPayload{}, fmt.Errorf("%w: decrypt %s vault failed", ErrVaultKeyMismatch, namespace)
	}
	defer wipeBytes(plaintext)

	var payload vaultPayload
	if err := json.Unmarshal(plaintext, &payload); err != nil {
		return vaultPayload{}, fmt.Errorf("%w: decode %s vault failed: %v", ErrVaultCorrupt, namespace, err)
	}
	return payload, nil
}

func wipeBytes(b []byte) {
	clear(b)
}

func ensurePrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return HardenDir(dir)
}

// WritePrivateFileAtomic writes data to path via temp file + chmod/ACL + fsync +
// atomic rename so concurrent readers or crashes never see truncated secrets.
func WritePrivateFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := ensurePrivateDir(dir); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := HardenFile(tmpPath); err != nil {
		return err
	}

	var renameErr error
	attempts := 1
	if runtime.GOOS == "windows" {
		attempts = 4
	}
	for i := range attempts {
		renameErr = os.Rename(tmpPath, path)
		if renameErr == nil {
			break
		}
		if i+1 < attempts {
			time.Sleep(time.Duration(i+1) * 20 * time.Millisecond)
		}
	}
	if renameErr != nil {
		return renameErr
	}
	cleanup = false
	return HardenFile(path)
}

// WritePrivateFileExclusive creates a brand-new owner-only file at path
// (failing if it already exists), syncs it, and applies platform ACLs.
func WritePrivateFileExclusive(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := ensurePrivateDir(dir); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return err
	}
	if err := HardenFile(path); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}
