//go:build windows

package secretstore

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

type windowsDPAPIProvider struct {
	secretsDir string
}

func newPlatformKEKProvider(secretsDir string) KEKProvider {
	return windowsDPAPIProvider{secretsDir: secretsDir}
}

func (windowsDPAPIProvider) Source() string { return KEKSourceWindowsDPAPI }

func (windowsDPAPIProvider) Available() (bool, string) { return true, "" }

func (p windowsDPAPIProvider) blobPath() string {
	return filepath.Join(p.secretsDir, "master.dpapi")
}

func dpapiEntropy(account string) []byte {
	return []byte("lever-vault-dpapi-v1:" + account)
}

func bytesToBlob(b []byte) *windows.DataBlob {
	if len(b) == 0 {
		return &windows.DataBlob{}
	}
	return &windows.DataBlob{
		Size: uint32(len(b)),
		Data: &b[0],
	}
}

func (p windowsDPAPIProvider) Load(account string) ([]byte, bool, error) {
	cipher, err := os.ReadFile(p.blobPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	entropy := dpapiEntropy(account)
	var out windows.DataBlob
	if err := windows.CryptUnprotectData(
		bytesToBlob(cipher),
		nil,
		bytesToBlob(entropy),
		0,
		nil,
		windows.CRYPTPROTECT_UI_FORBIDDEN,
		&out,
	); err != nil {
		return nil, false, fmt.Errorf("CryptUnprotectData: %w", err)
	}
	defer func() {
		if out.Data != nil {
			raw := unsafe.Slice(out.Data, out.Size)
			wipeBytes(raw)
			_, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
		}
	}()
	if out.Size != kekSize || out.Data == nil {
		return nil, false, fmt.Errorf("unexpected KEK size %d from DPAPI", out.Size)
	}
	key := make([]byte, kekSize)
	copy(key, unsafe.Slice(out.Data, out.Size))
	return key, true, nil
}

func (p windowsDPAPIProvider) Save(account string, key []byte) error {
	if len(key) != kekSize {
		return fmt.Errorf("expected %d-byte KEK", kekSize)
	}
	entropy := dpapiEntropy(account)
	desc, err := windows.UTF16PtrFromString("Lever Local Vault")
	if err != nil {
		return err
	}
	var out windows.DataBlob
	if err := windows.CryptProtectData(
		bytesToBlob(key),
		desc,
		bytesToBlob(entropy),
		0,
		nil,
		windows.CRYPTPROTECT_UI_FORBIDDEN,
		&out,
	); err != nil {
		return fmt.Errorf("CryptProtectData: %w", err)
	}
	defer func() {
		if out.Data != nil {
			_, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
		}
	}()
	cipher := make([]byte, out.Size)
	copy(cipher, unsafe.Slice(out.Data, out.Size))
	return WritePrivateFileAtomic(p.blobPath(), cipher)
}

func (p windowsDPAPIProvider) Delete(_ string) error {
	err := os.Remove(p.blobPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
