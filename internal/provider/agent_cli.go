package provider

import (
	"context"
	"crypto/subtle"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"lever/internal/cliops"
	"lever/internal/device"
)

type agentCLIEnvSpec struct {
	dataDir string
	url     string
	token   string
}

type agentCLIEnvKey struct{}

func withAgentCLIEnv(ctx context.Context, spec agentCLIEnvSpec) context.Context {
	if spec.url == "" && spec.dataDir == "" {
		return ctx
	}
	return context.WithValue(ctx, agentCLIEnvKey{}, spec)
}

func agentCLIEnvFromContext(ctx context.Context) (agentCLIEnvSpec, bool) {
	if ctx == nil {
		return agentCLIEnvSpec{}, false
	}
	spec, ok := ctx.Value(agentCLIEnvKey{}).(agentCLIEnvSpec)
	return spec, ok
}

func agentCLIBaseURL(mcpURL string) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimSpace(mcpURL))
	if err != nil || parsed.Scheme != "http" || parsed.Host == "" || parsed.User != nil {
		return nil, http.ErrNotSupported
	}
	base := *parsed
	base.Path = strings.TrimSuffix(strings.TrimRight(base.Path, "/"), "/mcp") + "/agent-cli"
	base.RawPath = ""
	base.RawQuery = ""
	base.Fragment = ""
	return &base, nil
}

func singlePathSegment(rest string) bool {
	return rest != "" && !strings.Contains(rest, "/")
}

func allowedAgentCLIRoute(method, path string) bool {
	if !strings.HasPrefix(path, "/") || strings.Contains(path, "..") || strings.ContainsRune(path, '\x00') {
		return false
	}
	if key, ok := strings.CutPrefix(path, "/ops/"); ok {
		c, exists := cliops.Find(key)
		return exists && method == c.Method()
	}
	switch path {
	case "/topics", "/automations", "/agents", "/projects", "/chats", "/notes", "/watches", "/script/decisions", "/issues", "/task-sources":
		return method == http.MethodGet || method == http.MethodPost
	case "/evidences":
		return method == http.MethodGet || method == http.MethodPut || method == http.MethodDelete
	case "/remote/exposed-ports":
		return method == http.MethodGet || method == http.MethodPut
	case "/context/find", "/context/read", "/context/reference",
		"/resources/query", "/resources/read",
		"/larkx/send",
		"/memory/write", "/memory/review/utterances", "/memory/review/suggest",
		"/issues/propose",
		"/browser/attach", "/task/complete", "/transfer", "/run/ask", "/run/notify", "/run/silence",
		"/messages", "/script/ask", "/script/notify", "/remote", "/remote/transfer":
		return method == http.MethodPost
	case "/resources", "/larkx/status", "/larkx/chats", "/larkx/search", "/memory", "/transfer/nodes", "/providers", "/automation-runs", "/events", "/ports", "/nodes":
		return method == http.MethodGet
	}
	if rest, ok := strings.CutPrefix(path, "/watches/"); ok {
		return singlePathSegment(rest) && (method == http.MethodPatch || method == http.MethodDelete)
	}
	if rest, ok := strings.CutPrefix(path, "/automations/"); ok {
		if singlePathSegment(rest) {
			return method == http.MethodGet || method == http.MethodPut || method == http.MethodPatch || method == http.MethodDelete
		}
		if id, suffix, ok := strings.Cut(rest, "/"); ok && id != "" {
			switch suffix {
			case "run", "events":
				return method == http.MethodPost
			case "history":
				return method == http.MethodGet
			}
		}
		return false
	}
	if rest, ok := strings.CutPrefix(path, "/agents/"); ok {
		if singlePathSegment(rest) {
			return method == http.MethodGet || method == http.MethodPut
		}
		if id, suffix, ok := strings.Cut(rest, "/"); ok && id != "" && suffix == "issues" {
			return method == http.MethodPost
		}
		return false
	}
	if rest, ok := strings.CutPrefix(path, "/projects/"); ok {
		return singlePathSegment(rest) && (method == http.MethodGet || method == http.MethodPut || method == http.MethodDelete)
	}
	if rest, ok := strings.CutPrefix(path, "/task-sources/"); ok {
		switch rest {
		case "types", "lark-preview":
			return method == http.MethodGet
		case "inspect", "preview":
			return method == http.MethodPost
		}
		if singlePathSegment(rest) {
			return method == http.MethodGet || method == http.MethodPut || method == http.MethodDelete
		}
		if id, suffix, ok := strings.Cut(rest, "/"); ok && id != "" && suffix == "sync" {
			return method == http.MethodPost
		}
		return false
	}
	if rest, ok := strings.CutPrefix(path, "/providers/"); ok {
		id, suffix, ok := strings.Cut(rest, "/")
		return ok && id != "" && suffix == "models" && method == http.MethodGet
	}
	if rest, ok := strings.CutPrefix(path, "/issues/"); ok {
		if singlePathSegment(rest) {
			return method == http.MethodGet || method == http.MethodPatch || method == http.MethodDelete
		}
		if id, suffix, ok := strings.Cut(rest, "/"); ok && id != "" && suffix == "dispatch" {
			return method == http.MethodPost
		}
		return false
	}
	if rest, ok := strings.CutPrefix(path, "/notes/"); ok {
		return singlePathSegment(rest) && (method == http.MethodGet || method == http.MethodPatch)
	}
	if rest, ok := strings.CutPrefix(path, "/runs/"); ok {
		if singlePathSegment(rest) {
			return method == http.MethodGet
		}
		if id, suffix, ok := strings.Cut(rest, "/"); ok && id != "" {
			switch suffix {
			case "wait":
				return method == http.MethodGet
			case "stop", "pause", "resume":
				return method == http.MethodPost
			}
		}
		return false
	}
	if rest, ok := strings.CutPrefix(path, "/requests/"); ok {
		id, suffix, ok := strings.Cut(rest, "/")
		return ok && id != "" && suffix == "answer" && method == http.MethodPost
	}
	if rest, ok := strings.CutPrefix(path, "/script/decisions/"); ok {
		if singlePathSegment(rest) {
			return method == http.MethodGet
		}
		id, suffix, ok := strings.Cut(rest, "/")
		return ok && id != "" && suffix == "withdraw" && method == http.MethodPost
	}
	if rest, ok := strings.CutPrefix(path, "/nodes/"); ok {
		if method != http.MethodGet {
			return false
		}
		node, route, ok := strings.Cut(rest, "/")
		if !ok || node == "" {
			return false
		}
		portRest, ok := strings.CutPrefix(route, "ports/")
		if !ok {
			return false
		}
		portStr, ok := strings.CutSuffix(portRest, "/connect")
		if !ok || !singlePathSegment(portStr) {
			return false
		}
		port, err := strconv.Atoi(portStr)
		return err == nil && port >= 1 && port <= 65535 && strconv.Itoa(port) == portStr
	}
	return false
}

// agentCLIRelay gives a resident provider subprocess a stable loopback endpoint
// and secret whose upstream per-turn execution token rotates across turns.
type agentCLIRelay struct {
	addr           string
	secret         string
	server         *http.Server
	unregisterPort func()

	mu     sync.RWMutex
	target *url.URL
	token  string
}

func newAgentCLIRelay(mcpURL, contextToken string) (*agentCLIRelay, error) {
	base, err := agentCLIBaseURL(mcpURL)
	if err != nil {
		return nil, err
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	relay := &agentCLIRelay{
		addr:           l.Addr().String(),
		secret:         uuid.NewString() + uuid.NewString(),
		unregisterPort: device.RegisterInternalAddr(l.Addr()),
		target:         base,
		token:          contextToken,
	}
	proxy := &httputil.ReverseProxy{
		Transport:     &http.Transport{DisableKeepAlives: true},
		FlushInterval: -1,
		Rewrite: func(r *httputil.ProxyRequest) {
			relay.mu.RLock()
			target, token := relay.target, relay.token
			relay.mu.RUnlock()
			if target == nil {
				return
			}
			r.Out.URL.Scheme = target.Scheme
			r.Out.URL.Host = target.Host
			r.Out.URL.Path = target.Path + r.In.URL.Path
			r.Out.URL.RawPath = ""
			r.Out.URL.RawQuery = r.In.URL.RawQuery
			r.Out.Host = target.Host
			r.Out.Header.Set("Authorization", "Bearer "+token)
			r.Out.Header.Del("X-Lever-Operator")
		},
	}
	relay.server = &http.Server{
		Addr:              relay.addr,
		ReadHeaderTimeout: 5 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Host != relay.addr || r.Header.Get("Origin") != "" ||
				subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+relay.secret)) != 1 {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"error":"Invalid execution capability"}`))
				return
			}
			if strings.Contains(r.URL.RawPath, "..") || !allowedAgentCLIRoute(r.Method, r.URL.Path) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"error":"This CLI command requires a local operator"}`))
				return
			}
			relay.mu.RLock()
			active := relay.target != nil && relay.token != ""
			relay.mu.RUnlock()
			if !active {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"No active execution"}`))
				return
			}
			proxy.ServeHTTP(w, r)
		}),
	}
	go func() { _ = relay.server.Serve(l) }()
	return relay, nil
}

func (r *agentCLIRelay) endpoint() (rawURL, token string) {
	return "http://" + r.addr, r.secret
}

func hasAgentCLIEndpoint(mcpURL, contextToken string) bool {
	if strings.TrimSpace(contextToken) == "" {
		return false
	}
	_, err := agentCLIBaseURL(mcpURL)
	return err == nil
}

func (r *agentCLIRelay) set(mcpURL, contextToken string) error {
	if !hasAgentCLIEndpoint(mcpURL, contextToken) {
		r.clear()
		return nil
	}
	base, err := agentCLIBaseURL(mcpURL)
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.target, r.token = base, contextToken
	r.mu.Unlock()
	return nil
}

func (r *agentCLIRelay) clear() {
	r.mu.Lock()
	r.target, r.token = nil, ""
	r.mu.Unlock()
}

func (r *agentCLIRelay) close() {
	r.clear()
	if r.server != nil {
		_ = r.server.Close()
	}
	if r.unregisterPort != nil {
		r.unregisterPort()
	}
}

func directAgentCLIEndpoint(mcpURL, contextToken string) (string, string) {
	if mcpURL == "" || contextToken == "" {
		return "", ""
	}
	base, err := agentCLIBaseURL(mcpURL)
	if err != nil {
		return "", ""
	}
	return base.String(), contextToken
}

func ensureLeverCLIShim(leverDataDir string) string {
	if strings.TrimSpace(leverDataDir) == "" {
		return ""
	}
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return ""
	}
	binDir := filepath.Join(leverDataDir, "tools", "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		return ""
	}
	name := "lever"
	var content []byte
	mode := os.FileMode(0755)
	if runtime.GOOS == "windows" {
		name = "lever.cmd"
		content = []byte("@echo off\r\n\"" + strings.ReplaceAll(exe, "\"", "\"\"") + "\" %*\r\n")
		mode = 0644
	} else {
		escaped := strings.ReplaceAll(exe, "'", `'\''`)
		content = []byte("#!/bin/sh\nexec '" + escaped + "' \"$@\"\n")
	}
	target := filepath.Join(binDir, name)
	if existing, err := os.ReadFile(target); err == nil && string(existing) == string(content) {
		return binDir
	}
	tmp, err := os.CreateTemp(binDir, ".lever-shim-*")
	if err != nil {
		return ""
	}
	tmpPath := tmp.Name()
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return ""
	}
	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return ""
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return ""
	}
	if err := os.Rename(tmpPath, target); err != nil {
		_ = os.Remove(tmpPath)
		return ""
	}
	return binDir
}

func prependPathEnv(env []string, dir string) []string {
	if dir == "" {
		return env
	}
	cur := envValue(env, "PATH")
	if cur != "" {
		if slices.Contains(filepath.SplitList(cur), dir) {
			return env
		}
		return setEnv(env, "PATH="+dir+string(os.PathListSeparator)+cur)
	}
	return setEnv(env, "PATH="+dir)
}

func applyAgentCLIEnv(cmd *exec.Cmd, spec agentCLIEnvSpec) {
	env := cmd.Env
	if len(env) == 0 {
		env = os.Environ()
	}
	env = slices.DeleteFunc(env, func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		upper := strings.ToUpper(key)
		return upper == "LEVER_AGENT_URL" || upper == "LEVER_EXECUTION_TOKEN"
	})
	if spec.url == "" || spec.token == "" {
		cmd.Env = env
		return
	}
	env = setEnv(env, "LEVER_AGENT_URL="+spec.url, "LEVER_EXECUTION_TOKEN="+spec.token)
	if binDir := ensureLeverCLIShim(spec.dataDir); binDir != "" {
		env = prependPathEnv(env, binDir)
	}
	cmd.Env = env
}
