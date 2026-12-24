package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestEgoLiteInstallFlowAndVerification(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS installer tools fixture")
	}
	ctx := t.Context()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Shutdown() })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("fake-dmg-bytes"))
	}))
	defer srv.Close()

	appsDir := t.TempDir()
	homeDir := t.TempDir()

	var (
		mu       sync.Mutex
		opened   []string
		detached int
		badTeam  bool
	)
	fakeRun := func(_ context.Context, name string, args ...string) ([]byte, error) {
		switch name {
		case "/usr/bin/hdiutil":
			if len(args) > 0 && args[0] == "attach" {
				mnt := ""
				for i := 0; i < len(args)-1; i++ {
					if args[i] == "-mountpoint" {
						mnt = args[i+1]
					}
				}
				plistDir := filepath.Join(mnt, egoLiteAppName, "Contents")
				if err := os.MkdirAll(plistDir, 0o755); err != nil {
					return nil, err
				}
				plist := `<plist><dict><key>CFBundleShortVersionString</key><string>0.9.1</string></dict></plist>`
				if err := os.WriteFile(filepath.Join(plistDir, "Info.plist"), []byte(plist), 0o644); err != nil {
					return nil, err
				}
				return []byte("attached"), nil
			}
			if len(args) > 0 && args[0] == "detach" {
				mu.Lock()
				detached++
				mu.Unlock()
				return []byte("detached"), nil
			}
		case "/usr/bin/codesign":
			if slices.Contains(args, "--verify") {
				return []byte("valid"), nil
			}
			mu.Lock()
			wrong := badTeam
			mu.Unlock()
			if wrong {
				return []byte("TeamIdentifier=WRONGTEAM"), nil
			}
			return []byte("Authority=Developer ID\nTeamIdentifier=" + egoLiteAppleTeamID + "\n"), nil
		case "/usr/sbin/spctl":
			return []byte("accepted\nsource=Notarized Developer ID\n"), nil
		case "/usr/bin/ditto":
			src, dst := args[0], args[1]
			plistDir := filepath.Join(dst, "Contents")
			if err := os.MkdirAll(plistDir, 0o755); err != nil {
				return nil, err
			}
			raw, err := os.ReadFile(filepath.Join(src, "Contents", "Info.plist"))
			if err != nil {
				return nil, err
			}
			return nil, os.WriteFile(filepath.Join(plistDir, "Info.plist"), raw, 0o644)
		case "/usr/bin/open":
			mu.Lock()
			opened = append(opened, args[0])
			mu.Unlock()
			return nil, nil
		}
		return nil, errors.New("unexpected command: " + name)
	}

	a.egoInstaller = &egoInstallerConfig{
		goos:           "darwin",
		goarch:         "arm64",
		homeDir:        func() (string, error) { return homeDir, nil },
		downloadURL:    func(string) string { return srv.URL + "/egolite.dmg" },
		httpClient:     srv.Client(),
		lookExecutable: func(string) (string, error) { return "", errors.New("missing") },
		dirWritable:    func(string) bool { return true },
		runCommand:     fakeRun,
		systemAppsDir:  appsDir,
	}

	// 1. Before install: not installed, installable on darwin arm64.
	st := a.probeEgoLiteStatus()
	if st.Installed || st.CLIAvailable || !st.Installable {
		t.Fatalf("unexpected initial ego status: %+v", st)
	}

	// 2. Reject invalid TeamIdentifier and leave Applications dir empty.
	mu.Lock()
	badTeam = true
	mu.Unlock()
	if _, err := a.SetupEgoLite(ctx, "install"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 3*time.Second, func() bool {
		return a.EgoLiteSetup().Phase == "failed"
	}, "reject untrusted signer")
	if !strings.Contains(a.EgoLiteSetup().Error, "Citro Labs") {
		t.Fatalf("expected TeamIdentifier error, got: %+v", a.EgoLiteSetup())
	}
	if _, err := os.Stat(filepath.Join(appsDir, egoLiteAppName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("untrusted app should not be installed")
	}

	// 3. Valid signature + notarization installs cleanly, verifies, detaches DMG, and opens app.
	mu.Lock()
	badTeam = false
	mu.Unlock()
	if _, err := a.SetupEgoLite(ctx, "install"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 3*time.Second, func() bool {
		return a.EgoLiteSetup().Phase == "installed"
	}, "complete valid install")

	setup := a.EgoLiteSetup()
	dest := filepath.Join(appsDir, egoLiteAppName)
	if setup.Version != "0.9.1" || setup.AppPath != dest {
		t.Fatalf("unexpected setup result: %+v", setup)
	}
	st = a.probeEgoLiteStatus()
	if !st.Installed || st.CLIAvailable || st.Version != "0.9.1" {
		t.Fatalf("expected installed pending onboarding, got %+v", st)
	}
	mu.Lock()
	gotOpened := append([]string(nil), opened...)
	gotDetached := detached
	mu.Unlock()
	if len(gotOpened) != 1 || gotOpened[0] != dest || gotDetached < 2 {
		t.Fatalf("expected open once and DMG detached, opened=%v detached=%d", gotOpened, gotDetached)
	}

	// 4. Registering ~/.local/bin/ego-browser flips cliAvailable to true.
	binDir := filepath.Join(homeDir, ".local", "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "ego-browser"), []byte("#!/bin/sh\necho ok\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	st = a.probeEgoLiteStatus()
	if !st.CLIAvailable {
		t.Fatalf("expected cliAvailable after onboarding, got %+v", st)
	}
}

func TestEgoLiteUnsupportedPlatform(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Shutdown() })
	a.egoInstaller = &egoInstallerConfig{
		goos:           "linux",
		goarch:         "amd64",
		homeDir:        func() (string, error) { return t.TempDir(), nil },
		lookExecutable: func(string) (string, error) { return "", errors.New("missing") },
		dirWritable:    func(string) bool { return false },
	}
	st := a.probeEgoLiteStatus()
	if st.Installable || st.InstallReason != "unsupported_platform" {
		t.Fatalf("expected unsupported_platform on linux, got %+v", st)
	}
	if _, err := a.SetupEgoLite(t.Context(), "install"); err == nil {
		t.Fatal("expected install rejection on linux")
	}
}
