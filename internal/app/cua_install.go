package app

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"lever/internal/device"
	"lever/internal/model"
	"lever/internal/store"
)

// Official trycua/cua GitHub Release endpoints for cua-driver-rs.
// Queried only when the user explicitly clicks Install or Update; never
// fetched or upgraded automatically in the background.
const (
	cuaGitHubReleasesAPIURL  = "https://api.github.com/repos/trycua/cua/releases"
	cuaGitHubDownloadBaseURL = "https://github.com/trycua/cua/releases/download"
	cuaRepoFullName          = "trycua/cua"
	cuaProductName           = "cua-driver-rs"
	cuaDriverMCPID           = "cua-driver"

	cuaMaxReleasesPages    = 3
	cuaReleasesPerPage     = 50
	cuaMaxAPIResponseBytes = 4 << 20   // 4 MiB
	cuaMaxManifestBytes    = 4 << 20   // 4 MiB
	cuaMaxChecksumsBytes   = 256 << 10 // 256 KiB
	cuaMaxScriptBytes      = 2 << 20   // 2 MiB
	cuaSetupLogLimitBytes  = 8 << 10   // 8 KiB
	cuaSetupErrMaxRune     = 400
	cuaHTTPTimeout         = 45 * time.Second
	cuaInstallTimeout      = 10 * time.Minute
)

var (
	cuaStableTagRE = regexp.MustCompile(`^cua-driver-rs-v(\d+)\.(\d+)\.(\d+)$`)
	cuaSHA256RE    = regexp.MustCompile(`^[a-fA-F0-9]{64}$`)
)

type cuaDriverSetup struct {
	state  model.CuaDriverSetup
	cancel context.CancelFunc
}

type cuaInstallerConfig struct {
	releasesAPIURL    string
	downloadBaseURL   string
	goos              string
	goarch            string
	allowInsecureHTTP bool
	overrideDownload  bool
	skipProbe         bool
	httpClient        *http.Client
	lookExecutable    func(string) (string, error)
	dirWritable       func(string) bool
	baseEnv           func() []string
	probePermissions  func(context.Context, cuaInstallerConfig) *model.CuaPermissionsReadiness
	verifyPermissions func(context.Context, cuaInstallerConfig) error
	stopDaemon        func(context.Context, cuaInstallerConfig) error
}

func defaultCuaInstallerConfig() cuaInstallerConfig {
	return cuaInstallerConfig{
		releasesAPIURL:  cuaGitHubReleasesAPIURL,
		downloadBaseURL: cuaGitHubDownloadBaseURL,
		goos:            runtime.GOOS,
		goarch:          runtime.GOARCH,
		lookExecutable:  device.Executable,
		dirWritable:     isDirWritable,
		baseEnv:         device.Environment,
	}
}

func (a *App) cuaInstallerCfg() cuaInstallerConfig {
	cfg := defaultCuaInstallerConfig()
	if a.cuaInstaller == nil {
		return cfg
	}
	ov := a.cuaInstaller
	if ov.releasesAPIURL != "" {
		cfg.releasesAPIURL = strings.TrimRight(ov.releasesAPIURL, "/")
	}
	if ov.downloadBaseURL != "" {
		cfg.downloadBaseURL = strings.TrimRight(ov.downloadBaseURL, "/")
		cfg.overrideDownload = true
	}
	if ov.goos != "" {
		cfg.goos = ov.goos
	}
	if ov.goarch != "" {
		cfg.goarch = ov.goarch
	}
	cfg.allowInsecureHTTP = ov.allowInsecureHTTP
	cfg.skipProbe = ov.skipProbe
	if ov.httpClient != nil {
		cfg.httpClient = ov.httpClient
	}
	if ov.lookExecutable != nil {
		cfg.lookExecutable = ov.lookExecutable
	}
	if ov.dirWritable != nil {
		cfg.dirWritable = ov.dirWritable
	}
	if ov.baseEnv != nil {
		cfg.baseEnv = ov.baseEnv
	}
	if ov.probePermissions != nil {
		cfg.probePermissions = ov.probePermissions
	}
	if ov.verifyPermissions != nil {
		cfg.verifyPermissions = ov.verifyPermissions
	}
	if ov.stopDaemon != nil {
		cfg.stopDaemon = ov.stopDaemon
	}
	return cfg
}

func cuaPlatformSupported(goos, goarch string) bool {
	switch goos + "-" + goarch {
	case "darwin-arm64", "darwin-amd64",
		"linux-amd64", "linux-arm64",
		"windows-amd64", "windows-arm64":
		return true
	default:
		return false
	}
}

func cuaInstallCapabilityFor(
	goos, goarch string,
	lookPath func(string) (string, error),
	dirWritable func(string) bool,
) (bool, string) {
	if !cuaPlatformSupported(goos, goarch) {
		return false, "unsupported_platform"
	}
	if goos == "windows" {
		if _, err := lookPath("pwsh"); err == nil {
			return true, ""
		}
		if _, err := lookPath("powershell"); err == nil {
			return true, ""
		}
		return false, "missing_shell_tools"
	}
	if _, err := lookPath("bash"); err != nil {
		return false, "missing_shell_tools"
	}
	if _, err := lookPath("curl"); err != nil {
		return false, "missing_shell_tools"
	}
	if goos == "darwin" {
		if _, err := lookPath("codesign"); err != nil {
			return false, "missing_shell_tools"
		}
		if !dirWritable("/Applications") {
			return false, "applications_not_writable"
		}
	}
	return true, ""
}

func cuaInstallReasonMessage(reason string) string {
	switch reason {
	case "unsupported_platform":
		return "One-click Cua Driver installation is not supported on this platform."
	case "applications_not_writable":
		return "/Applications is not writable on this Mac. Install Cua Driver manually from a terminal or via Cua Spaces."
	case "missing_shell_tools":
		return "Required host tools for automated installation are missing. Use the manual install command instead."
	default:
		return "One-click Cua Driver installation is unavailable on this host."
	}
}

// CuaDriverSetup returns the current in-memory host Cua Driver installation state.
func (a *App) CuaDriverSetup() model.CuaDriverSetup {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cuaSetup != nil {
		return a.cuaSetup.state
	}
	return model.CuaDriverSetup{Phase: "idle"}
}

// SetupCuaDriver starts or cancels a host-local Cua Driver installation using
// the official SHA-256-verified GitHub Release installer script.
func (a *App) SetupCuaDriver(_ context.Context, action string) (model.CuaDriverSetup, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return model.CuaDriverSetup{}, conflict("Application is closing")
	}
	action = strings.TrimSpace(action)
	if action == "cancel" {
		if a.cuaSetup != nil && a.cuaSetup.cancel != nil {
			a.cuaSetup.cancel()
			a.cuaSetup.state.Phase = "cancelling"
			return a.cuaSetup.state, nil
		}
		if a.cuaSetup != nil {
			return a.cuaSetup.state, nil
		}
		return model.CuaDriverSetup{Phase: "idle"}, nil
	}
	if action != "install" {
		return model.CuaDriverSetup{}, invalid("Unsupported Cua Driver setup action")
	}
	if a.cuaSetup != nil && a.cuaSetup.cancel != nil {
		return model.CuaDriverSetup{}, conflict("Cua Driver installation is already in progress")
	}

	cfg := a.cuaInstallerCfg()
	if ok, reason := cuaInstallCapabilityFor(cfg.goos, cfg.goarch, cfg.lookExecutable, cfg.dirWritable); !ok {
		return model.CuaDriverSetup{}, invalid(cuaInstallReasonMessage(reason))
	}

	work, cancel := context.WithTimeout(a.ctx, cuaInstallTimeout)
	setup := &cuaDriverSetup{
		state:  model.CuaDriverSetup{Phase: "resolving"},
		cancel: cancel,
	}
	a.cuaSetup = setup
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		defer cancel()

		logBuf := newCuaLogTail(cuaSetupLogLimitBytes, func(text string) {
			a.mu.Lock()
			if a.cuaSetup == setup {
				setup.state.Log = text
			}
			a.mu.Unlock()
		})
		setPhase := func(phase, version string) {
			a.mu.Lock()
			if a.cuaSetup == setup && work.Err() == nil {
				setup.state.Phase = phase
				if version != "" {
					setup.state.Version = version
				}
			}
			a.mu.Unlock()
		}

		version, err := runVerifiedCuaInstall(work, cfg, setPhase, logBuf)
		if err == nil && work.Err() == nil {
			a.finishCuaDriverInstall(work, cfg)
		}

		logText := logBuf.String()
		a.mu.Lock()
		defer a.mu.Unlock()
		setup.cancel = nil
		switch {
		case errors.Is(work.Err(), context.Canceled):
			setup.state = model.CuaDriverSetup{
				Phase:   "cancelled",
				Version: version,
				Log:     logText,
			}
		case errors.Is(work.Err(), context.DeadlineExceeded):
			setup.state = model.CuaDriverSetup{
				Phase:   "failed",
				Version: version,
				Log:     logText,
				Error:   "Cua Driver installation timed out. Try again or use the manual install command.",
			}
		case err != nil:
			setup.state = model.CuaDriverSetup{
				Phase:   "failed",
				Version: version,
				Log:     logText,
				Error:   clipRunes(strings.TrimSpace(err.Error()), cuaSetupErrMaxRune),
			}
		default:
			setup.state = model.CuaDriverSetup{
				Phase:   "installed",
				Version: version,
				Log:     logText,
			}
		}
	}()
	return setup.state, nil
}

func (a *App) finishCuaDriverInstall(ctx context.Context, cfg cuaInstallerConfig) {
	srv, err := store.Get[model.MCPServer](ctx, a.Store.ReadDB(), "SELECT data FROM mcp_servers WHERE id=?", cuaDriverMCPID)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = a.CreateMCPServer(ctx, model.MCPServerInput{
			ID:         cuaDriverMCPID,
			Name:       "Cua Driver",
			Transport:  "stdio",
			Enabled:    true,
			AgentScope: model.AgentScopeAll,
			Command:    "cua-driver",
			Args:       []string{"mcp"},
		})
	} else if err == nil && !srv.Enabled {
		_, err = a.SetMCPServerEnabled(ctx, cuaDriverMCPID, true)
	}
	if err != nil || cfg.skipProbe || ctx.Err() != nil {
		return
	}
	_, _ = a.ProbeMCPServer(ctx, cuaDriverMCPID)
}

type cuaSemver struct {
	major, minor, patch int
}

type cuaRelease struct {
	Tag     string
	Version string
	Semver  cuaSemver
}

type cuaReleaseManifest struct {
	Tag        string `json:"tag"`
	Version    string `json:"version"`
	Product    string `json:"product"`
	Repository string `json:"repository"`
	Assets     []struct {
		Name   string `json:"name"`
		Bytes  int64  `json:"bytes"`
		SHA256 string `json:"sha256"`
	} `json:"assets"`
}

type cuaAssetSpec struct {
	Name   string
	Bytes  int64
	SHA256 string
}

func parseCuaStableTag(tag string) (cuaRelease, bool) {
	m := cuaStableTagRE.FindStringSubmatch(strings.TrimSpace(tag))
	if len(m) != 4 {
		return cuaRelease{}, false
	}
	major, err1 := strconv.Atoi(m[1])
	minor, err2 := strconv.Atoi(m[2])
	patch, err3 := strconv.Atoi(m[3])
	if err1 != nil || err2 != nil || err3 != nil {
		return cuaRelease{}, false
	}
	ver := fmt.Sprintf("%d.%d.%d", major, minor, patch)
	return cuaRelease{
		Tag:     "cua-driver-rs-v" + ver,
		Version: ver,
		Semver:  cuaSemver{major: major, minor: minor, patch: patch},
	}, true
}

func compareCuaSemver(a, b cuaSemver) int {
	if c := cmp.Compare(a.major, b.major); c != 0 {
		return c
	}
	if c := cmp.Compare(a.minor, b.minor); c != 0 {
		return c
	}
	return cmp.Compare(a.patch, b.patch)
}

func isAllowedCuaURL(raw *url.URL, allowInsecureHTTP bool) bool {
	if raw == nil {
		return false
	}
	host := strings.ToLower(raw.Hostname())
	if allowInsecureHTTP {
		return (raw.Scheme == "http" || raw.Scheme == "https") &&
			(host == "127.0.0.1" || host == "localhost" || host == "::1")
	}
	if raw.Scheme != "https" {
		return false
	}
	return host == "api.github.com" ||
		host == "github.com" ||
		strings.HasSuffix(host, ".githubusercontent.com")
}

func newCuaHTTPClient(cfg cuaInstallerConfig) *http.Client {
	if cfg.httpClient != nil {
		return cfg.httpClient
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = http.ProxyFromEnvironment
	return &http.Client{
		Transport: transport,
		Timeout:   cuaHTTPTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("too many redirects while downloading Cua Driver release")
			}
			if !isAllowedCuaURL(req.URL, cfg.allowInsecureHTTP) {
				return fmt.Errorf("blocked redirect to untrusted host %q", req.URL.Hostname())
			}
			return nil
		},
	}
}

func cuaHTTPGetBytes(ctx context.Context, client *http.Client, allowInsecure bool, rawURL, accept string, maxBytes int64) ([]byte, int, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil || !isAllowedCuaURL(parsed, allowInsecure) {
		return nil, 0, fmt.Errorf("untrusted Cua Driver URL: %s", rawURL)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", "Lever")
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if int64(len(data)) > maxBytes {
		return nil, resp.StatusCode, fmt.Errorf("response exceeds %d bytes", maxBytes)
	}
	return data, resp.StatusCode, nil
}

func resolveLatestCuaRelease(ctx context.Context, client *http.Client, cfg cuaInstallerConfig) (cuaRelease, error) {
	var best cuaRelease
	found := false
	for page := 1; page <= cuaMaxReleasesPages; page++ {
		endpoint := fmt.Sprintf("%s?per_page=%d&page=%d", cfg.releasesAPIURL, cuaReleasesPerPage, page)
		data, status, err := cuaHTTPGetBytes(ctx, client, cfg.allowInsecureHTTP, endpoint, "application/vnd.github+json", cuaMaxAPIResponseBytes)
		if err != nil {
			if status == http.StatusForbidden || status == http.StatusTooManyRequests {
				return cuaRelease{}, errors.New("GitHub API rate limit reached while checking Cua Driver releases. Retry later or use the manual install command.")
			}
			return cuaRelease{}, fmt.Errorf("Check Cua Driver releases: %w", err)
		}
		var items []struct {
			TagName string `json:"tag_name"`
			Draft   bool   `json:"draft"`
		}
		if err := json.Unmarshal(data, &items); err != nil {
			return cuaRelease{}, fmt.Errorf("Parse Cua Driver releases: %w", err)
		}
		for _, item := range items {
			if item.Draft {
				continue
			}
			rel, ok := parseCuaStableTag(item.TagName)
			if !ok {
				continue
			}
			if !found || compareCuaSemver(rel.Semver, best.Semver) > 0 {
				best = rel
				found = true
			}
		}
		if found || len(items) < cuaReleasesPerPage {
			break
		}
	}
	if !found {
		return cuaRelease{}, errors.New("No stable cua-driver-rs release was found on GitHub.")
	}
	return best, nil
}

func parseSHA256Sums(data []byte) map[string]string {
	sums := map[string]string{}
	for _, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		hash := strings.ToLower(strings.TrimSpace(fields[0]))
		name := strings.TrimPrefix(strings.TrimSpace(fields[1]), "*")
		if cuaSHA256RE.MatchString(hash) && name != "" && !strings.ContainsAny(name, `/\`) {
			sums[name] = hash
		}
	}
	return sums
}

func selectVerifiedCuaScripts(rel cuaRelease, manifestBytes, sumsBytes []byte, goos string) ([]cuaAssetSpec, error) {
	var manifest cuaReleaseManifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		return nil, fmt.Errorf("Parse Cua Driver release manifest: %w", err)
	}
	if manifest.Tag != rel.Tag || manifest.Version != rel.Version ||
		manifest.Product != cuaProductName || manifest.Repository != cuaRepoFullName {
		return nil, errors.New("Cua Driver release manifest metadata did not match expected release")
	}
	sums := parseSHA256Sums(sumsBytes)
	byName := make(map[string]cuaAssetSpec, len(manifest.Assets))
	for _, a := range manifest.Assets {
		name := strings.TrimSpace(a.Name)
		hash := strings.ToLower(strings.TrimSpace(a.SHA256))
		if name == "" || strings.ContainsAny(name, `/\`) || !cuaSHA256RE.MatchString(hash) {
			continue
		}
		byName[name] = cuaAssetSpec{Name: name, Bytes: a.Bytes, SHA256: hash}
	}

	var required, optional []string
	if goos == "windows" {
		required = []string{"install.ps1"}
	} else {
		required = []string{"install.sh", "_install-rust.sh"}
		optional = []string{"_install-common.sh"}
	}

	lookup := func(name string, isRequired bool) (cuaAssetSpec, bool, error) {
		spec, ok := byName[name]
		if !ok {
			if isRequired {
				return cuaAssetSpec{}, false, fmt.Errorf("Cua Driver release manifest is missing %s", name)
			}
			return cuaAssetSpec{}, false, nil
		}
		if spec.Bytes <= 0 || spec.Bytes > cuaMaxScriptBytes {
			return cuaAssetSpec{}, false, fmt.Errorf("Cua Driver installer script %s has unexpected size (%d bytes)", name, spec.Bytes)
		}
		sumHash, ok := sums[name]
		if !ok {
			if isRequired {
				return cuaAssetSpec{}, false, fmt.Errorf("Cua Driver SHA256SUMS is missing %s", name)
			}
			return cuaAssetSpec{}, false, nil
		}
		if !strings.EqualFold(spec.SHA256, sumHash) {
			return cuaAssetSpec{}, false, fmt.Errorf("Cua Driver SHA-256 mismatch between release-manifest.json and SHA256SUMS for %s", name)
		}
		return spec, true, nil
	}

	out := make([]cuaAssetSpec, 0, len(required)+len(optional))
	for _, name := range required {
		spec, _, err := lookup(name, true)
		if err != nil {
			return nil, err
		}
		out = append(out, spec)
	}
	for _, name := range optional {
		spec, ok, err := lookup(name, false)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, spec)
		}
	}
	return out, nil
}

func downloadVerifiedCuaScript(ctx context.Context, client *http.Client, cfg cuaInstallerConfig, rel cuaRelease, stageDir string, spec cuaAssetSpec) error {
	rawURL := fmt.Sprintf("%s/%s/%s", cfg.downloadBaseURL, url.PathEscape(rel.Tag), url.PathEscape(spec.Name))
	parsed, err := url.Parse(rawURL)
	if err != nil || !isAllowedCuaURL(parsed, cfg.allowInsecureHTTP) {
		return fmt.Errorf("untrusted Cua Driver asset URL: %s", rawURL)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Lever")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("Download %s: %w", spec.Name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Download %s: HTTP %d", spec.Name, resp.StatusCode)
	}

	mode := os.FileMode(0700)
	if cfg.goos == "windows" {
		mode = 0600
	}
	dst := filepath.Join(stageDir, spec.Name)
	file, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	digest := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(file, digest), io.LimitReader(resp.Body, spec.Bytes+1))
	if err := errors.Join(copyErr, file.Close()); err != nil {
		return err
	}
	if written != spec.Bytes || hex.EncodeToString(digest.Sum(nil)) != spec.SHA256 {
		return fmt.Errorf("Cua Driver script %s failed size or SHA-256 verification", spec.Name)
	}
	return nil
}

func runVerifiedCuaInstall(
	ctx context.Context,
	cfg cuaInstallerConfig,
	setPhase func(phase, version string),
	logWriter *cuaLogTail,
) (string, error) {
	client := newCuaHTTPClient(cfg)
	rel, err := resolveLatestCuaRelease(ctx, client, cfg)
	if err != nil {
		return "", err
	}
	setPhase("installing", rel.Version)

	manifestURL := fmt.Sprintf("%s/%s/release-manifest.json", cfg.downloadBaseURL, url.PathEscape(rel.Tag))
	manifestBytes, _, err := cuaHTTPGetBytes(ctx, client, cfg.allowInsecureHTTP, manifestURL, "application/json", cuaMaxManifestBytes)
	if err != nil {
		return rel.Version, fmt.Errorf("Fetch Cua Driver release manifest: %w", err)
	}
	sumsURL := fmt.Sprintf("%s/%s/SHA256SUMS", cfg.downloadBaseURL, url.PathEscape(rel.Tag))
	sumsBytes, _, err := cuaHTTPGetBytes(ctx, client, cfg.allowInsecureHTTP, sumsURL, "text/plain", cuaMaxChecksumsBytes)
	if err != nil {
		return rel.Version, fmt.Errorf("Fetch Cua Driver SHA256SUMS: %w", err)
	}
	scripts, err := selectVerifiedCuaScripts(rel, manifestBytes, sumsBytes, cfg.goos)
	if err != nil {
		return rel.Version, err
	}

	stageDir, err := os.MkdirTemp("", "lever-cua-install-*")
	if err != nil {
		return rel.Version, err
	}
	defer os.RemoveAll(stageDir)
	_ = os.Chmod(stageDir, 0700)

	for _, spec := range scripts {
		if err := downloadVerifiedCuaScript(ctx, client, cfg, rel, stageDir, spec); err != nil {
			return rel.Version, err
		}
	}

	var execPath string
	var args []string
	if cfg.goos == "windows" {
		if p, err := cfg.lookExecutable("pwsh"); err == nil {
			execPath = p
		} else if p, err := cfg.lookExecutable("powershell"); err == nil {
			execPath = p
		} else {
			return rel.Version, errors.New("PowerShell was not found on this host.")
		}
		args = []string{
			"-NoProfile",
			"-NonInteractive",
			"-ExecutionPolicy", "Bypass",
			"-File", filepath.Join(stageDir, "install.ps1"),
			"-Release", rel.Version,
			"-NoConnect",
			"-NoTest",
			"-NoPathUpdate",
		}
	} else {
		p, err := cfg.lookExecutable("bash")
		if err != nil {
			return rel.Version, errors.New("bash was not found on this host.")
		}
		execPath = p
		args = []string{
			filepath.Join(stageDir, "install.sh"),
			"--no-connect",
			"--no-test",
			"--no-modify-path",
		}
	}

	envOverrides := map[string]string{
		"CUA_DRIVER_RS_VERSION":           rel.Version,
		"CUA_DRIVER_NO_CONNECT":           "1",
		"CUA_DRIVER_NO_TEST":              "1",
		"CUA_DRIVER_NO_MODIFY_PATH":       "1",
		"CUA_DRIVER_RS_NO_MODIFY_PATH":    "1",
		"CUA_DRIVER_TELEMETRY_ENABLED":    "0",
		"CUA_DRIVER_RS_TELEMETRY_ENABLED": "0",
		"CUA_TELEMETRY_ENABLED":           "0",
		"CI":                              "1",
	}
	if cfg.overrideDownload {
		envOverrides["CUA_DRIVER_RS_DOWNLOAD_BASE_URL"] = cfg.downloadBaseURL
	}

	if err := ctx.Err(); err != nil {
		return rel.Version, err
	}
	cmd := device.Command(execPath, args...)
	cmd.Dir = stageDir
	cmd.Stdin = nil
	cmd.Stdout = logWriter
	cmd.Stderr = logWriter
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = mergeProcessEnv(cfg.baseEnv(), envOverrides)

	if err := cmd.Start(); err != nil {
		return rel.Version, fmt.Errorf("Start Cua Driver installer: %w", err)
	}
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			device.TerminateCommand(cmd)
			_ = cmd.Process.Kill()
		case <-done:
		}
	}()
	waitErr := cmd.Wait()
	close(done)
	if waitErr != nil {
		if ctx.Err() != nil {
			return rel.Version, ctx.Err()
		}
		if last := lastNonEmptyLine(logWriter.String()); last != "" {
			return rel.Version, fmt.Errorf("Installer failed (%v): %s", waitErr, last)
		}
		return rel.Version, fmt.Errorf("Installer failed: %w", waitErr)
	}

	if _, err := cfg.lookExecutable("cua-driver"); err != nil {
		return rel.Version, errors.New("Installer completed, but cua-driver was still not found in PATH.")
	}
	return rel.Version, nil
}

type cuaLogTail struct {
	mu       sync.Mutex
	maxBytes int
	raw      []byte
	onUpdate func(string)
}

func newCuaLogTail(maxBytes int, onUpdate func(string)) *cuaLogTail {
	return &cuaLogTail{maxBytes: maxBytes, onUpdate: onUpdate}
}

func (l *cuaLogTail) Write(p []byte) (int, error) {
	l.mu.Lock()
	l.raw = append(l.raw, p...)
	// Keep 2x room in raw bytes so stripping ANSI codes preserves up to maxBytes of visible text.
	rawCap := l.maxBytes * 2
	if len(l.raw) > rawCap {
		l.raw = append([]byte(nil), l.raw[len(l.raw)-rawCap:]...)
	}
	snapshot := formatCuaLog(string(l.raw), l.maxBytes)
	cb := l.onUpdate
	l.mu.Unlock()
	if cb != nil {
		cb(snapshot)
	}
	return len(p), nil
}

func (l *cuaLogTail) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return formatCuaLog(string(l.raw), l.maxBytes)
}

func formatCuaLog(raw string, maxBytes int) string {
	cleaned := ansi.Strip(raw)
	cleaned = strings.ReplaceAll(cleaned, "\r\n", "\n")
	lines := strings.Split(cleaned, "\n")
	for i, line := range lines {
		if strings.ContainsRune(line, '\r') {
			parts := strings.Split(line, "\r")
			last := ""
			for _, part := range parts {
				if strings.TrimSpace(part) != "" {
					last = part
				}
			}
			lines[i] = last
		}
	}
	text := strings.TrimSpace(strings.Join(lines, "\n"))
	if len(text) > maxBytes {
		text = text[len(text)-maxBytes:]
		for len(text) > 0 && !utf8.RuneStart(text[0]) {
			text = text[1:]
		}
		if nl := strings.IndexByte(text, '\n'); nl >= 0 && nl+1 < len(text) {
			text = text[nl+1:]
		}
	}
	return text
}

func lastNonEmptyLine(text string) string {
	lines := strings.Split(text, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if s := strings.TrimSpace(lines[i]); s != "" {
			return s
		}
	}
	return ""
}
