package app

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"lever/internal/device"
	"lever/internal/model"
)

func TestAuthorizePortAccessPolicyMatrix(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := t.Context()

	// Seed an active workspace with a launch.json declaring a dev server port.
	workDir := t.TempDir()
	launchSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound) // 404 dev server must still be allowed.
		_, _ = fmt.Fprint(w, "<html><title>Subpath App</title></html>")
	}))
	defer launchSrv.Close()
	launchURL, _ := url.Parse(launchSrv.URL)
	launchPort, _ := strconv.Atoi(launchURL.Port())

	if err := os.MkdirAll(filepath.Join(workDir, ".lever"), 0o700); err != nil {
		t.Fatal(err)
	}
	launchJSON := fmt.Sprintf(`{"configurations":[{"name":"Web","command":"npm run dev","port":%d}]}`, launchPort)
	if err := os.WriteFile(filepath.Join(workDir, ".lever", "launch.json"), []byte(launchJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	prov, err := a.SaveProvider(ctx, ProviderInput{
		Provider: model.Provider{
			PluginID:       "lever.codex",
			ContributionID: "codex",
			Type:           "codex",
			Name:           "Port Policy Runtime",
			Enabled:        true,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.SaveAgent(ctx, model.Agent{
		Name: "Port Policy Agent",
		Profile: model.Profile{
			Provider: prov.ID,
			Scope:    model.Scope{Roots: []model.Root{{Path: workDir}}},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Unrelated external dev server (not in launch.json and not in workspace).
	extSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized) // 401 auth-gated dev app must stay accessible to admin.
		_, _ = fmt.Fprint(w, "<html><title>Auth App</title></html>")
	}))
	defer extSrv.Close()
	extURL, _ := url.Parse(extSrv.URL)
	extPort, _ := strconv.Atoi(extURL.Port())

	// 1. Registered internal port (e.g. headless Chrome DevTools or pluginViews)
	// must be denied for EVERY access level & purpose, even if placed in exposed ports.
	unregInternal := device.RegisterInternalPort(extPort)
	if _, err := a.SaveExposedPorts(ctx, model.ExposedPortsConfig{Ports: []int{extPort}}); err != nil {
		t.Fatal(err)
	}
	for _, purpose := range []PortAccessPurpose{PortAccessProbe, PortAccessTunnel, PortAccessPreview} {
		for _, admin := range []bool{true, false} {
			if d := a.AuthorizePortAccess(ctx, admin, extPort, purpose); d.Allowed {
				t.Fatalf("internal port %d must be denied (admin=%v purpose=%s), got %+v", extPort, admin, purpose, d)
			}
		}
	}
	unregInternal()
	if _, err := a.SaveExposedPorts(ctx, model.ExposedPortsConfig{Ports: nil}); err != nil {
		t.Fatal(err)
	}

	// 2. Sensitive local daemon ports (Docker 2375, Chrome CDP 9222, Ollama 11434, VNC 5900)
	// must be blocked for probe, tunnel, AND preview unless explicitly exposed.
	for _, sensitive := range []int{2375, 3389, 5900, 9222, 11434} {
		for _, purpose := range []PortAccessPurpose{PortAccessProbe, PortAccessTunnel, PortAccessPreview} {
			if d := a.AuthorizePortAccess(ctx, true, sensitive, purpose); d.Allowed {
				t.Fatalf("sensitive port %d must be denied for %s when unexposed", sensitive, purpose)
			}
		}
	}
	// Once explicitly exposed through port forwarding, it is allowed.
	if _, err := a.SaveExposedPorts(ctx, model.ExposedPortsConfig{Ports: []int{5900}}); err != nil {
		t.Fatal(err)
	}
	if d := a.AuthorizePortAccess(ctx, false, 5900, PortAccessTunnel); !d.Allowed || d.Ownership != device.PortOwnershipExposed {
		t.Fatalf("explicitly exposed port 5900 should be allowed, got %+v", d)
	}

	// 3. AccessAdmin retains zero-friction access to external HTTP dev servers (including 401).
	for _, purpose := range []PortAccessPurpose{PortAccessProbe, PortAccessTunnel, PortAccessPreview} {
		if d := a.AuthorizePortAccess(ctx, true, extPort, purpose); !d.Allowed {
			t.Fatalf("admin should access external HTTP dev server %d for %s, got %+v", extPort, purpose, d)
		}
	}

	// 4. AccessWorkspace (non-admin) is denied unrelated external ports,
	// but allowed workspace launch.json ports (including 404 dev servers).
	for _, purpose := range []PortAccessPurpose{PortAccessProbe, PortAccessTunnel, PortAccessPreview} {
		if d := a.AuthorizePortAccess(ctx, false, extPort, purpose); d.Allowed {
			t.Fatalf("non-admin must not access unexposed external port %d for %s, got %+v", extPort, purpose, d)
		}
		if d := a.AuthorizePortAccess(ctx, false, launchPort, purpose); !d.Allowed {
			t.Fatalf("non-admin should access workspace launch.json port %d for %s, got %+v", launchPort, purpose, d)
		}
	}

	// 5. IPv6-only [::1] server works for AccessAdmin without extra config.
	ln6, err := net.Listen("tcp6", "[::1]:0")
	if err == nil {
		srv6 := &httptest.Server{
			Listener: ln6,
			Config: &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, "<html><title>V6</title></html>")
			})},
		}
		srv6.Start()
		defer srv6.Close()
		port6 := ln6.Addr().(*net.TCPAddr).Port
		d := a.AuthorizePortAccess(ctx, true, port6, PortAccessTunnel)
		if !d.Allowed || d.ConnectHost != device.LoopbackHostIPv6 {
			t.Fatalf("admin IPv6-only tunnel decision = %+v, want Allowed=true ConnectHost=::1", d)
		}
	}
}
