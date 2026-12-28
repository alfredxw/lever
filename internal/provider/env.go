package provider

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"golang.org/x/net/http/httpproxy"
	"lever/internal/model"
)

const (
	MaxEnvVars     = 64
	MaxEnvNameLen  = 128
	MaxEnvValueLen = 16384
)

var envVarNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ValidateEnv checks user-configured provider execution environment variables.
func ValidateEnv(config model.Provider) error {
	if len(config.Env) > MaxEnvVars {
		return fmt.Errorf("Too many environment variables (maximum %d)", MaxEnvVars)
	}
	reserved := configVariable(config.Type)
	var seenWindows map[string]string
	if runtime.GOOS == "windows" && len(config.Env) > 1 {
		seenWindows = make(map[string]string, len(config.Env))
	}
	for _, key := range slices.Sorted(maps.Keys(config.Env)) {
		value := config.Env[key]
		if len(key) == 0 || len(key) > MaxEnvNameLen || !envVarNamePattern.MatchString(key) {
			return fmt.Errorf("Invalid environment variable name %q", key)
		}
		if reserved != "" && strings.EqualFold(key, reserved) {
			return fmt.Errorf("Use the configuration directory setting instead of %s", reserved)
		}
		if len(value) > MaxEnvValueLen || strings.ContainsAny(value, "\x00\r\n") {
			return fmt.Errorf("Invalid value for environment variable %s", key)
		}
		if seenWindows != nil {
			upper := strings.ToUpper(key)
			if prev, exists := seenWindows[upper]; exists {
				return fmt.Errorf("Duplicate environment variable %s (conflicts with %s)", key, prev)
			}
			seenWindows[upper] = key
		}
	}
	return nil
}

func sameEnvKey(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// setEnv replaces matching keys in env (case-insensitively on Windows) and appends extra.
func setEnv(env []string, extra ...string) []string {
	if len(extra) == 0 {
		return env
	}
	extraKeys := make([]string, 0, len(extra))
	for _, entry := range extra {
		key, _, _ := strings.Cut(entry, "=")
		extraKeys = append(extraKeys, key)
	}
	out := make([]string, 0, len(env)+len(extra))
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		if slices.ContainsFunc(extraKeys, func(target string) bool { return sameEnvKey(key, target) }) {
			continue
		}
		out = append(out, entry)
	}
	return append(out, extra...)
}

func envValue(env []string, target string) string {
	for i := len(env) - 1; i >= 0; i-- {
		key, value, ok := strings.Cut(env[i], "=")
		if ok && sameEnvKey(key, target) {
			return value
		}
	}
	return ""
}

func isProxyEnvKey(key string) bool {
	switch strings.ToUpper(key) {
	case "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY":
		return true
	}
	return false
}

func applyConfiguredEnv(cmd *exec.Cmd, config model.Provider) {
	if len(config.Env) == 0 {
		return
	}
	var configuredProxy map[string]bool
	extra := make([]string, 0, len(config.Env))
	for _, key := range slices.Sorted(maps.Keys(config.Env)) {
		if isProxyEnvKey(key) {
			if configuredProxy == nil {
				configuredProxy = make(map[string]bool)
			}
			configuredProxy[strings.ToUpper(key)] = true
		}
		extra = append(extra, key+"="+config.Env[key])
	}
	if len(configuredProxy) > 0 {
		// Clear inherited proxy vars of the opposite case (e.g. host https_proxy when
		// provider configures HTTPS_PROXY) so tools preferring lowercase do not bypass it.
		cmd.Env = slices.DeleteFunc(cmd.Env, func(entry string) bool {
			key, _, _ := strings.Cut(entry, "=")
			return configuredProxy[strings.ToUpper(key)]
		})
	}
	cmd.Env = setEnv(cmd.Env, extra...)
}

type workspaceEnvContextKey struct{}

func withWorkspaceEnv(ctx context.Context, env map[string]string) context.Context {
	if len(env) == 0 {
		return ctx
	}
	return context.WithValue(ctx, workspaceEnvContextKey{}, maps.Clone(env))
}

func workspaceEnvFromContext(ctx context.Context) map[string]string {
	if ctx == nil {
		return nil
	}
	env, _ := ctx.Value(workspaceEnvContextKey{}).(map[string]string)
	return env
}

// applyWorkspaceEnv injects non-secret worktree environment variables into a
// runtime subprocess while letting explicit user-configured Provider.Env keys
// take precedence.
func applyWorkspaceEnv(cmd *exec.Cmd, config model.Provider, workspaceEnv map[string]string) {
	if len(workspaceEnv) == 0 {
		return
	}
	extra := make([]string, 0, len(workspaceEnv))
	for _, key := range slices.Sorted(maps.Keys(workspaceEnv)) {
		overridden := false
		for userKey := range config.Env {
			if sameEnvKey(userKey, key) {
				overridden = true
				break
			}
		}
		if overridden {
			continue
		}
		extra = append(extra, key+"="+workspaceEnv[key])
	}
	if len(extra) > 0 {
		cmd.Env = setEnv(cmd.Env, extra...)
	}
}

func configuredProxyEnv(env map[string]string, upper, lower string) (string, bool) {
	if value, ok := env[upper]; ok {
		return value, true
	}
	if value, ok := env[lower]; ok {
		return value, true
	}
	for _, k := range slices.Sorted(maps.Keys(env)) {
		if strings.EqualFold(k, upper) {
			return env[k], true
		}
	}
	return "", false
}

func effectiveProxyEnv(env map[string]string, upper, lower string) string {
	if value, ok := configuredProxyEnv(env, upper, lower); ok {
		return value
	}
	if value := os.Getenv(upper); value != "" {
		return value
	}
	return os.Getenv(lower)
}

func httpClientForEnv(env map[string]string) *http.Client {
	if len(env) == 0 {
		return http.DefaultClient
	}
	_, hasHTTP := configuredProxyEnv(env, "HTTP_PROXY", "http_proxy")
	_, hasHTTPS := configuredProxyEnv(env, "HTTPS_PROXY", "https_proxy")
	_, hasNoProxy := configuredProxyEnv(env, "NO_PROXY", "no_proxy")
	if !hasHTTP && !hasHTTPS && !hasNoProxy {
		return http.DefaultClient
	}
	cfg := httpproxy.Config{
		HTTPProxy:  effectiveProxyEnv(env, "HTTP_PROXY", "http_proxy"),
		HTTPSProxy: effectiveProxyEnv(env, "HTTPS_PROXY", "https_proxy"),
		NoProxy:    effectiveProxyEnv(env, "NO_PROXY", "no_proxy"),
	}
	proxyFunc := cfg.ProxyFunc()
	var transport *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		transport = base.Clone()
	} else {
		transport = &http.Transport{}
	}
	transport.Proxy = func(req *http.Request) (*url.URL, error) {
		return proxyFunc(req.URL)
	}
	return &http.Client{Transport: transport}
}
