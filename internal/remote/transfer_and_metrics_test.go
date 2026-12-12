package remote

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"lever/internal/device"
)

func TestTransferSecurityGuards(t *testing.T) {
	dataDir := t.TempDir()
	workDir := t.TempDir()

	// Create normal file + secret files + symlink to Lever dataDir.
	okFile := filepath.Join(workDir, "report.txt")
	if err := os.WriteFile(okFile, []byte("hello-transfer"), 0o644); err != nil {
		t.Fatal(err)
	}
	envExample := filepath.Join(workDir, ".env.example")
	if err := os.WriteFile(envExample, []byte("API_KEY=\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	envFile := filepath.Join(workDir, ".env.production")
	if err := os.WriteFile(envFile, []byte("SECRET=1"), 0o600); err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(workDir, "server.pem")
	if err := os.WriteFile(keyFile, []byte("PRIVATE KEY"), 0o600); err != nil {
		t.Fatal(err)
	}
	leverDB := filepath.Join(dataDir, "lever.db")
	if err := os.WriteFile(leverDB, []byte("sqlite"), 0o600); err != nil {
		t.Fatal(err)
	}
	symlinkToDB := filepath.Join(workDir, "innocent.txt")
	if err := os.Symlink(leverDB, symlinkToDB); err != nil {
		t.Fatal(err)
	}

	// Valid read passes (including non-secret .env templates).
	for _, allowed := range []string{okFile, envExample} {
		if _, err := ValidateTransferReadPath(allowed, dataDir); err != nil {
			t.Fatalf("expected valid read path %q, got err: %v", allowed, err)
		}
	}
	// Secret files & symlink into Lever dataDir are blocked.
	for _, blocked := range []string{envFile, keyFile, leverDB, symlinkToDB} {
		if _, err := ValidateTransferReadPath(blocked, dataDir); err == nil {
			t.Errorf("expected read guard to reject %q", blocked)
		}
	}

	// Write guard blocks shell startup files, VCS/IDE hooks, Lever dataDir,
	// and deepest-ancestor symlink escapes.
	escapeLink := filepath.Join(workDir, "linked-data")
	if err := os.Symlink(dataDir, escapeLink); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		dir, name string
	}{
		{workDir, ".zshrc"},
		{workDir, ".bashrc"},
		{workDir, ".gitconfig"},
		{filepath.Join(workDir, ".git"), "config"},
		{filepath.Join(workDir, ".claude"), "settings.json"},
		{filepath.Join(escapeLink, "sub", "nested"), "evil.txt"},
		{dataDir, "injected.db"},
		{"/etc", "crontab"},
	} {
		if _, err := ValidateTransferWritePath(tc.dir, tc.name, dataDir); err == nil {
			t.Errorf("expected write guard to reject dir=%q name=%q", tc.dir, tc.name)
		}
	}
}

func TestTransferFileAndDirectoryRoundTrip(t *testing.T) {
	dataDir := t.TempDir()
	srcDir := t.TempDir()
	dstDir := t.TempDir()

	// 1. Single file round-trip with SHA-256 verification.
	srcFile := filepath.Join(srcDir, "artifact.bin")
	payload := []byte("cross-node-payload-1234567890")
	if err := os.WriteFile(srcFile, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	if err := serveTransferRead(rec, srcFile, dataDir); err != nil {
		t.Fatalf("serveTransferRead(file): %v", err)
	}
	sum := rec.Header().Get("X-Lever-Sha256")
	wantSumBytes := sha256.Sum256(payload)
	if sum != hex.EncodeToString(wantSumBytes[:]) {
		t.Fatalf("sha256 header = %q, want %x", sum, wantSumBytes)
	}

	// Bad SHA-256 must be rejected.
	if _, err := receiveTransferWrite(bytes.NewReader(rec.Body.Bytes()), dstDir, "artifact.bin", "file", "0000deadbeef", false, dataDir); err == nil {
		t.Fatal("expected SHA-256 mismatch error")
	}

	// Good SHA-256 writes atomically.
	res, err := receiveTransferWrite(bytes.NewReader(rec.Body.Bytes()), dstDir, "artifact.bin", "file", sum, false, dataDir)
	if err != nil {
		t.Fatalf("receiveTransferWrite(file): %v", err)
	}
	gotBytes, err := os.ReadFile(res.DestPath)
	if err != nil || !bytes.Equal(gotBytes, payload) {
		t.Fatalf("transferred file mismatch: err=%v got=%q", err, string(gotBytes))
	}

	// 2. Directory round-trip skips secret .env files automatically.
	pkgDir := filepath.Join(srcDir, "bundle")
	if err := os.MkdirAll(filepath.Join(pkgDir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(pkgDir, "sub", "app.js"), []byte("console.log(1)"), 0o644)
	_ = os.WriteFile(filepath.Join(pkgDir, ".env"), []byte("DO_NOT_COPY"), 0o600)

	dirRec := httptest.NewRecorder()
	if err := serveTransferRead(dirRec, pkgDir, dataDir); err != nil {
		t.Fatalf("serveTransferRead(dir): %v", err)
	}
	if dirRec.Header().Get("X-Lever-Kind") != "dir" {
		t.Fatalf("expected X-Lever-Kind=dir, got %q", dirRec.Header().Get("X-Lever-Kind"))
	}
	dirRes, err := receiveTransferWrite(
		bytes.NewReader(dirRec.Body.Bytes()),
		filepath.Join(dstDir, "out-bundle"),
		"bundle",
		"dir",
		dirRec.Header().Get("X-Lever-Sha256"),
		false,
		dataDir,
	)
	if err != nil {
		t.Fatalf("receiveTransferWrite(dir): %v", err)
	}
	if _, err := os.Stat(filepath.Join(dirRes.DestPath, "sub", "app.js")); err != nil {
		t.Fatalf("expected extracted file sub/app.js: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dirRes.DestPath, ".env")); err == nil {
		t.Fatal("secret .env file should have been skipped during directory transfer")
	}

	// 3. Malicious zip containing .zshrc or .git/hooks/pre-commit is rejected atomically.
	var maliciousZip bytes.Buffer
	zw := zip.NewWriter(&maliciousZip)
	wGood, _ := zw.Create("safe.txt")
	_, _ = wGood.Write([]byte("hello"))
	wBad, _ := zw.Create(".git/hooks/pre-commit")
	_, _ = wBad.Write([]byte("#!/bin/sh\necho pwned"))
	_ = zw.Close()
	badSum := sha256.Sum256(maliciousZip.Bytes())
	targetEvilDir := filepath.Join(dstDir, "atomic-reject")
	if _, err := receiveTransferWrite(
		bytes.NewReader(maliciousZip.Bytes()),
		targetEvilDir,
		"atomic-reject",
		"dir",
		hex.EncodeToString(badSum[:]),
		false,
		dataDir,
	); err == nil {
		t.Fatal("expected malicious zip containing .git/hooks/pre-commit to be rejected")
	}
	if _, err := os.Stat(targetEvilDir); !os.IsNotExist(err) {
		t.Fatalf("expected atomic rejection without leaving %q behind", targetEvilDir)
	}
}

func TestCollectSystemMetrics(t *testing.T) {
	m := device.CollectSystemMetrics("")
	if m.CPUCores < 1 {
		t.Fatalf("CPUCores = %d, want >= 1", m.CPUCores)
	}
	if m.DiskTotalBytes == 0 {
		t.Fatalf("expected non-zero DiskTotalBytes, got %+v", m)
	}
	if m.MemTotalBytes == 0 {
		t.Fatalf("expected non-zero MemTotalBytes, got %+v", m)
	}
	if m.CollectedAt == "" {
		t.Fatal("expected CollectedAt timestamp")
	}
}
