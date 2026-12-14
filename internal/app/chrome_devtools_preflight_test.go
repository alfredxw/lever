package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"lever/internal/model"
	"lever/internal/provider"
)

func TestChromeAutoConnectPortFileDetection(t *testing.T) {
	home := "/tmp/test-home"
	cfgFor := func(goos, localAppData string) chromeDevToolsPreflightConfig {
		return chromeDevToolsPreflightConfig{
			goos:         goos,
			homeDir:      func() (string, error) { return home, nil },
			localAppData: func() string { return localAppData },
		}
	}

	cases := []struct {
		name     string
		goos     string
		localApp string
		srv      provider.ManagedMCPServer
		wantOK   bool
		wantPath string
	}{
		{
			name: "darwin default preset",
			goos: "darwin",
			srv: provider.ManagedMCPServer{
				ID:        "chrome-devtools",
				Transport: "stdio",
				Command:   "npx",
				Args:      []string{"-y", "chrome-devtools-mcp@latest", "--autoConnect"},
			},
			wantOK:   true,
			wantPath: filepath.Join(home, "Library", "Application Support", "Google", "Chrome", "DevToolsActivePort"),
		},
		{
			name: "darwin canary channel kebab flag",
			goos: "darwin",
			srv: provider.ManagedMCPServer{
				Transport: "stdio",
				Command:   "chrome-devtools-mcp",
				Args:      []string{"--auto-connect", "--channel=canary"},
			},
			wantOK:   true,
			wantPath: filepath.Join(home, "Library", "Application Support", "Google", "Chrome Canary", "DevToolsActivePort"),
		},
		{
			name: "linux beta channel",
			goos: "linux",
			srv: provider.ManagedMCPServer{
				Transport: "stdio",
				Command:   "npx",
				Args:      []string{"-y", "chrome-devtools-mcp", "--autoConnect=true", "--channel", "beta"},
			},
			wantOK:   true,
			wantPath: filepath.Join(home, ".config", "google-chrome-beta", "DevToolsActivePort"),
		},
		{
			name:     "windows stable channel",
			goos:     "windows",
			localApp: `C:\Temp\LocalAppData`,
			srv: provider.ManagedMCPServer{
				Transport: "stdio",
				Command:   "npx",
				Args:      []string{"-y", "chrome-devtools-mcp@latest", "--autoConnect"},
			},
			wantOK:   true,
			wantPath: filepath.Join(`C:\Temp\LocalAppData`, "Google", "Chrome", "User Data", "DevToolsActivePort"),
		},
		{
			name: "custom userDataDir with tilde",
			goos: "darwin",
			srv: provider.ManagedMCPServer{
				Transport: "stdio",
				Command:   "npx",
				Args:      []string{"-y", "chrome-devtools-mcp@latest", "--autoConnect", "--userDataDir", "~/my-chrome"},
			},
			wantOK:   true,
			wantPath: filepath.Join(home, "my-chrome", "DevToolsActivePort"),
		},
		{
			name: "autoConnect explicitly false",
			goos: "darwin",
			srv: provider.ManagedMCPServer{
				Transport: "stdio",
				Command:   "npx",
				Args:      []string{"-y", "chrome-devtools-mcp@latest", "--autoConnect=false"},
			},
			wantOK: false,
		},
		{
			name: "isolated skips autoConnect preflight",
			goos: "darwin",
			srv: provider.ManagedMCPServer{
				Transport: "stdio",
				Command:   "npx",
				Args:      []string{"-y", "chrome-devtools-mcp@latest", "--autoConnect", "--isolated"},
			},
			wantOK: false,
		},
		{
			name: "explicit browserUrl skips autoConnect preflight",
			goos: "darwin",
			srv: provider.ManagedMCPServer{
				Transport: "stdio",
				Command:   "npx",
				Args:      []string{"-y", "chrome-devtools-mcp@latest", "--autoConnect", "--browserUrl=http://127.0.0.1:9222"},
			},
			wantOK: false,
		},
		{
			name: "explicit wsEndpoint skips autoConnect preflight",
			goos: "darwin",
			srv: provider.ManagedMCPServer{
				Transport: "stdio",
				Command:   "npx",
				Args:      []string{"-y", "chrome-devtools-mcp@latest", "--autoConnect", "--wsEndpoint", "ws://127.0.0.1:9222/devtools/browser/1"},
			},
			wantOK: false,
		},
		{
			name: "playwright server is not treated as chrome-devtools",
			goos: "darwin",
			srv: provider.ManagedMCPServer{
				Transport: "stdio",
				Command:   "npx",
				Args:      []string{"-y", "@playwright/mcp@latest", "--extension"},
			},
			wantOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotPath, gotOK := chromeAutoConnectPortFile(tc.srv, cfgFor(tc.goos, tc.localApp))
			if gotOK != tc.wantOK {
				t.Fatalf("ok = %v, want %v (path=%q)", gotOK, tc.wantOK, gotPath)
			}
			if tc.wantOK && gotPath != tc.wantPath {
				t.Fatalf("path = %q, want %q", gotPath, tc.wantPath)
			}
		})
	}
}

func TestPreflightChromeDevToolsStatuses(t *testing.T) {
	srv := provider.ManagedMCPServer{
		ID:        "chrome-devtools",
		Transport: "stdio",
		Command:   "npx",
		Args:      []string{"-y", "chrome-devtools-mcp@latest", "--autoConnect"},
	}

	t.Run("macOS EPERM reports chrome_macos_permission", func(t *testing.T) {
		cfg := chromeDevToolsPreflightConfig{
			goos:    "darwin",
			homeDir: func() (string, error) { return "/tmp/test-home", nil },
			readFile: func(string) ([]byte, error) {
				return nil, &os.PathError{Op: "open", Path: "DevToolsActivePort", Err: syscall.EPERM}
			},
		}
		code, msg := preflightChromeDevTools(context.Background(), srv, cfg)
		if code != chromeProbeErrMacPermission {
			t.Fatalf("code = %q, want %q (msg=%q)", code, chromeProbeErrMacPermission, msg)
		}
		if !strings.Contains(msg, "Files & Folders") {
			t.Fatalf("expected macOS privacy hint in %q", msg)
		}
	})

	t.Run("linux permission denied returns plain error without mac code", func(t *testing.T) {
		cfg := chromeDevToolsPreflightConfig{
			goos:    "linux",
			homeDir: func() (string, error) { return "/tmp/test-home", nil },
			readFile: func(string) ([]byte, error) {
				return nil, os.ErrPermission
			},
		}
		code, msg := preflightChromeDevTools(context.Background(), srv, cfg)
		if code != "" || !strings.Contains(msg, "Permission denied") {
			t.Fatalf("got code=%q msg=%q, want empty code and permission message", code, msg)
		}
	})

	t.Run("missing DevToolsActivePort reports chrome_remote_debugging_off", func(t *testing.T) {
		cfg := chromeDevToolsPreflightConfig{
			goos:    "darwin",
			homeDir: func() (string, error) { return "/tmp/test-home", nil },
			readFile: func(string) ([]byte, error) {
				return nil, os.ErrNotExist
			},
		}
		code, msg := preflightChromeDevTools(context.Background(), srv, cfg)
		if code != chromeProbeErrRemoteDebuggingOff {
			t.Fatalf("code = %q, want %q (msg=%q)", code, chromeProbeErrRemoteDebuggingOff, msg)
		}
	})

	t.Run("malformed DevToolsActivePort reports chrome_remote_debugging_off", func(t *testing.T) {
		cfg := chromeDevToolsPreflightConfig{
			goos:    "darwin",
			homeDir: func() (string, error) { return "/tmp/test-home", nil },
			readFile: func(string) ([]byte, error) {
				return []byte("not-a-port\n"), nil
			},
		}
		code, _ := preflightChromeDevTools(context.Background(), srv, cfg)
		if code != chromeProbeErrRemoteDebuggingOff {
			t.Fatalf("code = %q, want %q", code, chromeProbeErrRemoteDebuggingOff)
		}
	})

	t.Run("stale DevToolsActivePort with unreachable port reports chrome_remote_debugging_off", func(t *testing.T) {
		cfg := chromeDevToolsPreflightConfig{
			goos:    "darwin",
			homeDir: func() (string, error) { return "/tmp/test-home", nil },
			readFile: func(string) ([]byte, error) {
				return []byte("9222\n/devtools/browser/abc\n"), nil
			},
			dialPort: func(context.Context, int) error {
				return errors.New("connection refused")
			},
		}
		code, msg := preflightChromeDevTools(context.Background(), srv, cfg)
		if code != chromeProbeErrRemoteDebuggingOff || !strings.Contains(msg, "9222") {
			t.Fatalf("got code=%q msg=%q", code, msg)
		}
	})

	t.Run("readable DevToolsActivePort with live loopback listener passes", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		defer ln.Close()
		go func() {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				_ = conn.Close()
			}
		}()

		port := ln.Addr().(*net.TCPAddr).Port
		cfg := chromeDevToolsPreflightConfig{
			goos:    "darwin",
			homeDir: func() (string, error) { return "/tmp/test-home", nil },
			readFile: func(string) ([]byte, error) {
				return []byte(fmt.Sprintf("%d\n/devtools/browser/live-id\n", port)), nil
			},
			dialPort: dialLoopbackPort,
		}
		code, msg := preflightChromeDevTools(context.Background(), srv, cfg)
		if code != "" || msg != "" {
			t.Fatalf("expected preflight pass, got code=%q msg=%q", code, msg)
		}
	})
}

func TestProbeMCPServerChromePreflightPersistsErrorCode(t *testing.T) {
	ctx := context.Background()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { a.Shutdown() })

	a.chromePreflight = &chromeDevToolsPreflightConfig{
		goos:    "darwin",
		homeDir: func() (string, error) { return "/tmp/test-home", nil },
		readFile: func(string) ([]byte, error) {
			return nil, &os.PathError{Op: "open", Path: "DevToolsActivePort", Err: syscall.EPERM}
		},
	}

	input := model.MCPServerInput{
		ID:         "chrome-devtools",
		Name:       "Chrome DevTools",
		Transport:  "stdio",
		Enabled:    true,
		AgentScope: model.AgentScopeAll,
		Command:    "npx",
		Args:       []string{"-y", "chrome-devtools-mcp@latest", "--autoConnect"},
	}

	preview, err := a.ProbeMCPServerInput(ctx, input, "")
	if err != nil {
		t.Fatalf("ProbeMCPServerInput: %v", err)
	}
	if preview.OK || preview.ErrorCode != chromeProbeErrMacPermission {
		t.Fatalf("unexpected preview probe: %+v", preview)
	}

	if _, err := a.CreateMCPServer(ctx, input); err != nil {
		t.Fatalf("CreateMCPServer: %v", err)
	}
	probed, err := a.ProbeMCPServer(ctx, "chrome-devtools")
	if err != nil {
		t.Fatalf("ProbeMCPServer: %v", err)
	}
	if probed.Probe == nil || probed.Probe.OK || probed.Probe.ErrorCode != chromeProbeErrMacPermission {
		t.Fatalf("unexpected persisted probe: %+v", probed.Probe)
	}

	listed, err := a.MCPServers(ctx)
	if err != nil {
		t.Fatalf("MCPServers: %v", err)
	}
	if len(listed) != 1 || listed[0].Probe == nil || listed[0].Probe.ErrorCode != chromeProbeErrMacPermission {
		t.Fatalf("expected errorCode persisted in MCPServers list, got %+v", listed)
	}
}

func TestDetectMacHostAppAndPrivacyURLs(t *testing.T) {
	if got := detectMacHostApp("darwin", "/Applications/Lever.app/Contents/Resources/bin/lever", "iTerm.app"); got != "Lever" {
		t.Fatalf("packaged app = %q, want Lever", got)
	}
	if got := detectMacHostApp("darwin", "/opt/lever/bin/desktop/lever", "iTerm.app"); got != "iTerm" {
		t.Fatalf("iTerm dev = %q, want iTerm", got)
	}
	if got := detectMacHostApp("darwin", "/opt/lever/bin/desktop/lever", "Apple_Terminal"); got != "Terminal" {
		t.Fatalf("Terminal dev = %q, want Terminal", got)
	}
	if got := detectMacHostApp("darwin", "/opt/lever/bin/desktop/lever", "vscode"); got != "Visual Studio Code" {
		t.Fatalf("vscode dev = %q, want Visual Studio Code", got)
	}
	if got := detectMacHostApp("linux", "/Applications/Lever.app/Contents/Resources/bin/lever", "iTerm.app"); got != "" {
		t.Fatalf("non-darwin = %q, want empty", got)
	}

	for pane, wantSuffix := range map[string]string{
		"accessibility":   "Privacy_Accessibility",
		"screenRecording": "Privacy_ScreenCapture",
		"filesAndFolders": "Privacy_FilesAndFolders",
		"fullDiskAccess":  "Privacy_AllFiles",
	} {
		got, err := macPrivacySettingsURL(pane)
		if err != nil || !strings.HasSuffix(got, wantSuffix) {
			t.Fatalf("macPrivacySettingsURL(%q) = %q, %v; want suffix %q", pane, got, err, wantSuffix)
		}
	}
	if _, err := macPrivacySettingsURL("unknown"); err == nil {
		t.Fatal("expected error for unsupported privacy pane")
	}
}

func TestChromeChannelAndLaunchCommand(t *testing.T) {
	if got := chromeChannelFromArgs([]string{"-y", "chrome-devtools-mcp@latest", "--autoConnect"}); got != "stable" {
		t.Fatalf("default channel = %q, want stable", got)
	}
	if got := chromeChannelFromArgs([]string{"--channel=beta"}); got != "beta" {
		t.Fatalf("inline channel = %q, want beta", got)
	}
	if got := chromeChannelFromArgs([]string{"--channel", "Canary"}); got != "canary" {
		t.Fatalf("split channel = %q, want canary", got)
	}

	name, args, ok := chromeLaunchCommand("darwin", "stable", nil)
	if !ok || name != "open" || len(args) != 2 || args[0] != "-a" || args[1] != "Google Chrome" {
		t.Fatalf("darwin stable = (%q, %v, %v)", name, args, ok)
	}
	name, args, ok = chromeLaunchCommand("darwin", "canary", nil)
	if !ok || name != "open" || len(args) != 2 || args[1] != "Google Chrome Canary" {
		t.Fatalf("darwin canary = (%q, %v, %v)", name, args, ok)
	}

	stubLook := func(bin string) (string, error) {
		if bin == "google-chrome-beta" {
			return "/usr/bin/google-chrome-beta", nil
		}
		return "", os.ErrNotExist
	}
	name, args, ok = chromeLaunchCommand("linux", "beta", stubLook)
	if !ok || name != "/usr/bin/google-chrome-beta" || len(args) != 0 {
		t.Fatalf("linux beta = (%q, %v, %v)", name, args, ok)
	}
	if _, _, ok := chromeLaunchCommand("linux", "stable", func(string) (string, error) { return "", os.ErrNotExist }); ok {
		t.Fatal("expected linux missing chrome to return ok=false")
	}
}
