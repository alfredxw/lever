//go:build darwin && !ios

package secretstore

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

const (
	macOSKeychainService = "Lever Local Vault"
	macOSKeychainTimeout = 3 * time.Second
)

type darwinKeychainProvider struct{}

func newPlatformKEKProvider(_ string) KEKProvider {
	return darwinKeychainProvider{}
}

func (darwinKeychainProvider) Source() string { return KEKSourceMacOSKeychain }

func (darwinKeychainProvider) Available() (bool, string) {
	if os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != "" {
		return false, "SSH session; macOS Keychain skipped to avoid lock prompts"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/security", "show-keychain-info")
	err := cmd.Run()
	if err == nil {
		return true, ""
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 36 {
		return false, "macOS login keychain is locked"
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return false, "macOS keychain probe timed out"
	}
	return false, fmt.Sprintf("macOS keychain unavailable: %v", err)
}

func (darwinKeychainProvider) Load(account string) ([]byte, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), macOSKeychainTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/security", "find-generic-password",
		"-a", account, "-s", macOSKeychainService, "-w")
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 44 {
			return nil, false, nil
		}
		return nil, false, err
	}
	raw := strings.TrimSpace(string(out))
	wipeBytes(out)
	// Hex-encoded KEK written via `-X` is returned as raw bytes if printable
	// or hex string depending on macOS version; handle both cleanly.
	if len(raw) == kekSize*2 {
		if decoded, err := hex.DecodeString(raw); err == nil && len(decoded) == kekSize {
			return decoded, true, nil
		}
	}
	if len(raw) == kekSize {
		return []byte(raw), true, nil
	}
	return nil, false, fmt.Errorf("unexpected KEK length (%d) in macOS keychain", len(raw))
}

func (darwinKeychainProvider) Save(account string, key []byte) error {
	if len(key) != kekSize {
		return fmt.Errorf("expected %d-byte KEK", kekSize)
	}
	// Pass the hex-encoded KEK via `security -i` stdin so it never appears in
	// argv / process listings. Total command length is ~140 bytes (well under 4KB).
	hexVal := hex.EncodeToString(key)
	// Store the hex ASCII representation via `-w` in stdin so `find-generic-password -w`
	// always returns exact 64-byte ASCII hex across macOS releases.
	var stdinBuf bytes.Buffer
	fmt.Fprintf(&stdinBuf, "add-generic-password -U -a %q -s %q -w %q\n", account, macOSKeychainService, hexVal)
	defer wipeBytes(stdinBuf.Bytes())

	ctx, cancel := context.WithTimeout(context.Background(), macOSKeychainTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/security", "-i")
	cmd.Stdin = &stdinBuf
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("security add-generic-password: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (darwinKeychainProvider) Delete(account string) error {
	ctx, cancel := context.WithTimeout(context.Background(), macOSKeychainTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/security", "delete-generic-password",
		"-a", account, "-s", macOSKeychainService)
	err := cmd.Run()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 44 {
		return nil
	}
	return err
}
