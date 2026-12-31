package secretstore

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
)

type mockKEKProvider struct {
	mu        sync.Mutex
	source    string
	available bool
	reason    string
	items     map[string][]byte
	loadErr   error
	saveErr   error
}

func newMockKEKProvider(source string, available bool) *mockKEKProvider {
	return &mockKEKProvider{
		source:    source,
		available: available,
		reason:    "mock locked",
		items:     map[string][]byte{},
	}
}

func (m *mockKEKProvider) Source() string { return m.source }

func (m *mockKEKProvider) Available() (bool, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.available {
		return true, ""
	}
	return false, m.reason
}

func (m *mockKEKProvider) Load(account string) ([]byte, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.loadErr != nil {
		return nil, false, m.loadErr
	}
	v, ok := m.items[account]
	if !ok {
		return nil, false, nil
	}
	return slices.Clone(v), true, nil
}

func (m *mockKEKProvider) Save(account string, key []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.saveErr != nil {
		return m.saveErr
	}
	m.items[account] = slices.Clone(key)
	return nil
}

func (m *mockKEKProvider) Delete(account string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.items, account)
	return nil
}

func TestEnvelopeRoundTripAndAADBinding(t *testing.T) {
	dir := t.TempDir()
	st, err := OpenWithOptions(dir, Options{Mode: ModeFile})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	const secretVal = "demo-secret-value-123456"
	if err := st.Set("mcp", "github", []byte(secretVal)); err != nil {
		t.Fatal(err)
	}

	vaultPath := filepath.Join(dir, "secrets", "mcp.vault")
	raw, err := os.ReadFile(vaultPath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(secretVal)) {
		t.Fatal("plaintext secret appeared in encrypted vault file")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(vaultPath)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("vault perm = %o, want 0600", info.Mode().Perm())
		}
	}

	// Re-open cold and verify round-trip.
	st.Close()
	st2, err := OpenWithOptions(dir, Options{Mode: ModeFile})
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()

	got, ok, err := st2.Get("mcp", "github")
	if err != nil || !ok || string(got) != secretVal {
		t.Fatalf("Get = (%q, %v, %v), want %q", got, ok, err, secretVal)
	}

	// Swapping ciphertext across namespaces must fail AAD/key verification.
	if err := os.WriteFile(filepath.Join(dir, "secrets", "textgen.vault"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st2.Get("textgen", "github"); !errors.Is(err, ErrVaultKeyMismatch) {
		t.Fatalf("expected ErrVaultKeyMismatch on cross-namespace swap, got %v", err)
	}

	// Deleting last key removes vault file cleanly.
	if err := st2.Delete("mcp", "github"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(vaultPath); !os.IsNotExist(err) {
		t.Fatalf("expected vault file removed after deleting last key, err=%v", err)
	}
}

func TestValidateNamespaceAndKeyRejectsTraversal(t *testing.T) {
	dir := t.TempDir()
	st, err := OpenWithOptions(dir, Options{Mode: ModeFile})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	for _, badNS := range []string{"", "../etc", "a/b", "UPPER", ".hidden"} {
		if err := st.Set(badNS, "ok", []byte("v")); !errors.Is(err, ErrInvalidNamespace) {
			t.Fatalf("namespace %q: got %v, want ErrInvalidNamespace", badNS, err)
		}
	}
	for _, badKey := range []string{"", ".", "..", "../escape", "a/b", "a\\b", "a\x00b", "a\nb", strings.Repeat("x", 300)} {
		if err := st.Set("mcp", badKey, []byte("v")); !errors.Is(err, ErrInvalidKey) {
			t.Fatalf("key %q: got %v, want ErrInvalidKey", badKey, err)
		}
	}
}

func TestOSKEKLifecycleFallbackAndFailClosed(t *testing.T) {
	dir := t.TempDir()
	mock := newMockKEKProvider(KEKSourceMacOSKeychain, true)

	// 1. Auto mode uses available OS provider and leaves no master.key on disk.
	st, err := OpenWithOptions(dir, Options{Mode: ModeAuto, OSProvider: mock})
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Status(); got.Backend != KEKSourceMacOSKeychain || !got.Encrypted {
		t.Fatalf("unexpected status: %+v", got)
	}
	if err := st.Set("host", "identity", []byte("priv-key-bytes")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "secrets", "master.key")); !os.IsNotExist(err) {
		t.Fatalf("master.key should not exist when OS KEK is active")
	}
	st.Close()

	// 2. If OS keychain becomes locked on an existing OS-backed vault, open MUST
	//    fail closed rather than generating a fresh KEK.
	mock.available = false
	if _, err := OpenWithOptions(dir, Options{Mode: ModeAuto, OSProvider: mock}); !errors.Is(err, ErrVaultLocked) {
		t.Fatalf("expected ErrVaultLocked when OS keychain locked, got %v", err)
	}

	// 3. Wrong KEK in OS provider fails closed on fingerprint check.
	mock.available = true
	for acct := range mock.items {
		mock.items[acct] = bytes.Repeat([]byte{0x42}, kekSize)
	}
	if _, err := OpenWithOptions(dir, Options{Mode: ModeAuto, OSProvider: mock}); !errors.Is(err, ErrVaultKeyMismatch) {
		t.Fatalf("expected ErrVaultKeyMismatch on wrong KEK, got %v", err)
	}

	// 4. Fresh auto init when OS provider is unavailable falls back cleanly to file,
	//    then explicit ModeOS migrates KEK and removes master.key (no stale shadow).
	dir2 := t.TempDir()
	mock2 := newMockKEKProvider(KEKSourceLinuxSecretService, false)
	stFile, err := OpenWithOptions(dir2, Options{Mode: ModeAuto, OSProvider: mock2})
	if err != nil {
		t.Fatal(err)
	}
	if stFile.Status().Backend != KEKSourceFile {
		t.Fatalf("expected file fallback, got %+v", stFile.Status())
	}
	if err := stFile.Set("mcp", "demo", []byte("tok-1")); err != nil {
		t.Fatal(err)
	}
	stFile.Close()

	mock2.available = true
	stOS, err := OpenWithOptions(dir2, Options{Mode: ModeOS, OSProvider: mock2})
	if err != nil {
		t.Fatalf("migrate file->os failed: %v", err)
	}
	defer stOS.Close()
	if stOS.Status().Backend != KEKSourceLinuxSecretService {
		t.Fatalf("expected migrated OS backend, got %+v", stOS.Status())
	}
	if _, err := os.Stat(filepath.Join(dir2, "secrets", "master.key")); !os.IsNotExist(err) {
		t.Fatal("stale master.key was not removed after migrating to OS KEK")
	}
	got, ok, err := stOS.Get("mcp", "demo")
	if err != nil || !ok || string(got) != "tok-1" {
		t.Fatalf("secret unreadable after KEK migration: (%q, %v, %v)", got, ok, err)
	}
}

func TestVaultRejectsNewerFormatVersion(t *testing.T) {
	dir := t.TempDir()
	st, err := OpenWithOptions(dir, Options{Mode: ModeFile})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	future := append([]byte{'L', 'V', 'L', 'T', vaultFormatVersion + 1}, make([]byte, 80)...)
	if err := os.WriteFile(filepath.Join(dir, "secrets", "mcp.vault"), future, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Get("mcp", "k"); !errors.Is(err, ErrVaultVersionNewer) {
		t.Fatalf("expected ErrVaultVersionNewer, got %v", err)
	}
}

func TestStoreGetConcurrentWithClose(t *testing.T) {
	want := []byte("top-secret-token-value")
	for iter := 0; iter < 20; iter++ {
		st, err := OpenWithOptions(t.TempDir(), Options{Mode: ModeFile})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.Set("mcp", "token", want); err != nil {
			t.Fatal(err)
		}
		// Prime cache.
		got, ok, err := st.Get("mcp", "token")
		if err != nil || !ok || !bytes.Equal(got, want) {
			t.Fatalf("prime Get failed: got=%q ok=%v err=%v", got, ok, err)
		}

		start := make(chan struct{})
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				for range 32 {
					v, ok, err := st.Get("mcp", "token")
					if err != nil {
						return
					}
					if ok && !bytes.Equal(v, want) {
						t.Errorf("Get returned corrupted/wiped secret: %q", v)
						return
					}
				}
			}()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			st.Close()
		}()
		close(start)
		wg.Wait()
	}
}
