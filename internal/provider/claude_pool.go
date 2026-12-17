package provider

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"lever/internal/device"
	"lever/internal/model"
)

type claudeLaunchSpec struct {
	commonLaunchSpec
	ManagedProfile      bool
	AutoCompactWindow   int
	IdleCompaction      string
	Chrome              bool
	Entrypoint          string
	Instructions        string
	DisableNativeMemory bool
	SkillsAssets        string
	SkillsBundled       []string
	SkillsClaudeDirs    []string
	AddDirs             []string
}

func newClaudeLaunchSpec(in Input, executablePath, cwd, entrypoint string, addDirs []string) claudeLaunchSpec {
	return claudeLaunchSpec{
		commonLaunchSpec:    newCommonLaunchSpec(in, executablePath, cwd),
		ManagedProfile:      in.Provider.ManagedProfile,
		AutoCompactWindow:   in.Provider.AutoCompactWindow,
		IdleCompaction:      in.Provider.IdleCompaction,
		Chrome:              in.Provider.Chrome,
		Entrypoint:          entrypoint,
		Instructions:        in.Profile.Instructions,
		DisableNativeMemory: in.Profile.DisableNativeMemory,
		SkillsAssets:        in.Skills.Assets,
		SkillsBundled:       normStrings(in.Skills.Bundled),
		SkillsClaudeDirs:    normStrings(in.Skills.ClaudeDirectories),
		AddDirs:             normStrings(addDirs),
	}
}

type claudeResident struct {
	idleWatcher
	p                 *device.Process
	agentID           string
	providerID        string
	cwd               string
	addDirs           []string
	nativeID          string
	spec              claudeLaunchSpec
	permission        string
	model             string
	effort            string
	fast              bool
	fastAvailable     bool
	binaryRealPath    string
	transcriptPath    string
	transcriptSize    int64
	env               []string
	cacheTTL          time.Duration
	commands          []model.Reference
	contextWindows    map[string]int64
	mcpRelay          *claudeMCPRelay
	mcpEndpoint       string
	cliRelay          *agentCLIRelay
	reqSeq            atomic.Uint64
	grantsMu          sync.Mutex
	elicitationGrants map[string]bool
	closeOnce         sync.Once
}

func (r *claudeResident) kind() string          { return "claude" }
func (r *claudeResident) boundNativeID() string { return r.nativeID }
func (r *claudeResident) matchesSpec(spec any) bool {
	want, ok := spec.(claudeLaunchSpec)
	return ok && reflect.DeepEqual(r.spec, want)
}

func (r *claudeResident) matches(filter EvictFilter) bool {
	return matchesEvictScope(filter, r.agentID, r.providerID, r.cwd, r.addDirs)
}

func resolveBinaryRealPath(path string) string {
	if path == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return path
}

func (r *claudeResident) snapshotTranscript(config model.Provider, nativeID string) {
	if r == nil || nativeID == "" {
		return
	}
	if r.transcriptPath == "" || filepath.Base(r.transcriptPath) != nativeID+".jsonl" {
		if p, err := findClaudeTranscriptPath(context.Background(), config, nativeID); err == nil {
			r.transcriptPath = p
		}
	}
	if r.transcriptPath != "" {
		if info, err := os.Stat(r.transcriptPath); err == nil && info.Mode().IsRegular() {
			r.transcriptSize = info.Size()
		}
	}
}

func (r *claudeResident) staleOnDisk(executablePath string, config model.Provider, nativeID string) bool {
	if r == nil {
		return true
	}
	if r.binaryRealPath != "" && resolveBinaryRealPath(executablePath) != r.binaryRealPath {
		return true
	}
	path := r.transcriptPath
	if path == "" && nativeID != "" {
		path, _ = findClaudeTranscriptPath(context.Background(), config, nativeID)
	}
	if path != "" && r.transcriptSize > 0 {
		if info, err := os.Stat(path); err != nil || info.Size() != r.transcriptSize {
			return true
		}
	}
	return false
}

func (r *claudeResident) getPermission() string {
	if r == nil {
		return ""
	}
	r.grantsMu.Lock()
	defer r.grantsMu.Unlock()
	return r.permission
}

func (r *claudeResident) setPermission(mode string) {
	if r == nil {
		return
	}
	r.grantsMu.Lock()
	r.permission = mode
	r.grantsMu.Unlock()
}

func (r *claudeResident) hasElicitationGrant(key string) bool {
	if r == nil || key == "" {
		return false
	}
	r.grantsMu.Lock()
	defer r.grantsMu.Unlock()
	return r.elicitationGrants[key]
}

func (r *claudeResident) grantElicitation(key string) {
	if r == nil || key == "" {
		return
	}
	r.grantsMu.Lock()
	if r.elicitationGrants == nil {
		r.elicitationGrants = map[string]bool{}
	}
	r.elicitationGrants[key] = true
	r.grantsMu.Unlock()
}

func (r *claudeResident) nextRequestID(kind string) string {
	return fmt.Sprintf("lever-%s-%d", kind, r.reqSeq.Add(1))
}

func (r *claudeResident) alive() bool {
	if r == nil || r.p == nil {
		return false
	}
	select {
	case <-r.p.Done:
		return false
	default:
		return true
	}
}

func (r *claudeResident) startIdle(onExpire func(), timeout time.Duration) {
	r.idleWatcher.start(func(stop <-chan struct{}, timer <-chan time.Time) bool {
		for {
			select {
			case <-stop:
				return r.alive()
			case <-r.p.Done:
				return false
			case <-timer:
				return false
			case frame, ok := <-r.p.Frames:
				if !ok || !claudeIdleFrameBenign(frame) {
					return false
				}
			}
		}
	}, func() {
		onExpire()
		r.closeProcess()
	}, timeout)
}

func (r *claudeResident) stopIdle() bool {
	if r == nil {
		return false
	}
	return r.idleWatcher.stop(r.alive)
}

func (r *claudeResident) close() {
	if r == nil {
		return
	}
	r.stopIdle()
	r.closeProcess()
}

func (r *claudeResident) closeProcess() {
	r.closeOnce.Do(func() {
		if r.p != nil {
			r.p.Close()
		}
		if r.mcpRelay != nil {
			r.mcpRelay.close()
		}
		if r.cliRelay != nil {
			r.cliRelay.close()
		}
	})
}

func claudeIdleFrameBenign(raw []byte) bool {
	f, err := decode(raw)
	if err != nil {
		return false
	}
	switch str(f["type"]) {
	case "keep_alive", "rate_limit_event":
		return true
	case "system":
		switch str(f["subtype"]) {
		case "informational", "status", "files_persisted", "hook_started", "hook_progress", "hook_response":
			return true
		default:
			return false
		}
	default:
		return false
	}
}

// claudeMCPRelay gives a long-lived resident process a single stable loopback
// MCP endpoint while swapping the per-turn upstream URL and bearer token.
type claudeMCPRelay struct {
	addr           string
	secret         string
	configPath     string
	server         *http.Server
	unregisterPort func()

	mu     sync.RWMutex
	target *url.URL
	token  string
}

func newHTTPMCPRelay(upstreamURL, upstreamToken string) (*claudeMCPRelay, error) {
	parsed, err := url.Parse(upstreamURL)
	if err != nil {
		return nil, err
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	relay := &claudeMCPRelay{
		addr:           l.Addr().String(),
		secret:         uuid.NewString() + uuid.NewString(),
		unregisterPort: device.RegisterInternalAddr(l.Addr()),
		target:         parsed,
		token:          upstreamToken,
	}
	proxy := &httputil.ReverseProxy{
		Transport: &http.Transport{DisableKeepAlives: true},
		Rewrite: func(r *httputil.ProxyRequest) {
			relay.mu.RLock()
			target, token := relay.target, relay.token
			relay.mu.RUnlock()
			if target == nil {
				return
			}
			r.Out.URL.Scheme = target.Scheme
			r.Out.URL.Host = target.Host
			r.Out.URL.Path = target.Path
			r.Out.URL.RawPath = target.RawPath
			r.Out.URL.RawQuery = target.RawQuery
			r.Out.Host = target.Host
			r.Out.Header.Set("Authorization", "Bearer "+token)
		},
	}
	relay.server = &http.Server{
		Addr:              relay.addr,
		ReadHeaderTimeout: 5 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Host != relay.addr || r.URL.Path != "/mcp" || r.Header.Get("Origin") != "" ||
				subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+relay.secret)) != 1 {
				http.Error(w, "Invalid execution capability", http.StatusForbidden)
				return
			}
			relay.mu.RLock()
			active := relay.target != nil
			relay.mu.RUnlock()
			if !active {
				http.Error(w, "No active execution", http.StatusUnauthorized)
				return
			}
			proxy.ServeHTTP(w, r)
		}),
	}
	go func() { _ = relay.server.Serve(l) }()
	return relay, nil
}

func (r *claudeMCPRelay) endpoint() (rawURL, token string) {
	return "http://" + r.addr + "/mcp", r.secret
}

func newClaudeDirectMCPConfig(configDir, mcpURL, mcpToken string, servers ...ManagedMCPServer) (*claudeMCPRelay, error) {
	if configDir != "" {
		if err := os.MkdirAll(configDir, 0700); err != nil {
			return nil, err
		}
	}
	var leverEntry object
	if mcpURL != "" {
		leverEntry = object{
			"type": "http",
			"url":  mcpURL,
		}
		if mcpToken != "" {
			leverEntry["headers"] = object{"Authorization": "Bearer " + mcpToken}
		}
	}
	relay := &claudeMCPRelay{}
	config := object{"mcpServers": claudeMCPServersConfig(leverEntry, servers)}
	relay.configPath = filepath.Join(configDir, "mcp-"+uuid.NewString()+".json")
	if err := os.WriteFile(relay.configPath, []byte(pretty(config)), 0600); err != nil {
		relay.close()
		return nil, err
	}
	return relay, nil
}

func newClaudeMCPRelay(assets, upstreamURL, upstreamToken string, servers ...ManagedMCPServer) (*claudeMCPRelay, error) {
	if assets != "" {
		if err := os.MkdirAll(assets, 0700); err != nil {
			return nil, err
		}
	}
	var relay *claudeMCPRelay
	var leverEntry object
	if upstreamURL != "" {
		var err error
		relay, err = newHTTPMCPRelay(upstreamURL, upstreamToken)
		if err != nil {
			return nil, err
		}
		rawURL, secret := relay.endpoint()
		leverEntry = object{
			"type":    "http",
			"url":     rawURL,
			"headers": object{"Authorization": "Bearer " + secret},
		}
	} else {
		relay = &claudeMCPRelay{}
	}
	config := object{"mcpServers": claudeMCPServersConfig(leverEntry, servers)}
	relay.configPath = filepath.Join(assets, "mcp-relay-"+uuid.NewString()+".json")
	if err := os.WriteFile(relay.configPath, []byte(pretty(config)), 0600); err != nil {
		relay.close()
		return nil, err
	}
	return relay, nil
}

func (r *claudeMCPRelay) set(upstreamURL, upstreamToken string) error {
	if r.server == nil {
		return nil
	}
	parsed, err := url.Parse(upstreamURL)
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.target, r.token = parsed, upstreamToken
	r.mu.Unlock()
	return nil
}

func (r *claudeMCPRelay) clear() {
	r.mu.Lock()
	r.target, r.token = nil, ""
	r.mu.Unlock()
}

func (r *claudeMCPRelay) close() {
	r.clear()
	if r.server != nil {
		_ = r.server.Close()
	}
	if r.unregisterPort != nil {
		r.unregisterPort()
	}
	if r.configPath != "" {
		_ = os.Remove(r.configPath)
	}
}

func sendClaudeResidentControl(ctx context.Context, r *claudeResident, kind string, request object) (object, error) {
	reqID := r.nextRequestID(kind)
	if err := r.p.Send(object{"type": "control_request", "request_id": reqID, "request": request}); err != nil {
		return nil, err
	}
	waitCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for {
		select {
		case <-waitCtx.Done():
			return nil, waitCtx.Err()
		case b, ok := <-r.p.Frames:
			if !ok {
				return nil, errors.Join(fmt.Errorf("Claude exited while running %s", kind), r.p.Error())
			}
			f, err := decode(b)
			if err != nil {
				return nil, err
			}
			if str(f["type"]) == "control_response" {
				resp := obj(f["response"])
				if str(resp["request_id"]) == reqID {
					if str(resp["subtype"]) != "success" {
						return nil, fail(resp)
					}
					return obj(resp["response"]), nil
				}
			}
			if !claudeIdleFrameBenign(b) {
				return nil, fmt.Errorf("unexpected Claude frame while running %s", kind)
			}
		}
	}
}

func setClaudePermissionMode(ctx context.Context, r *claudeResident, mode string) error {
	if _, err := sendClaudeResidentControl(ctx, r, "permission", object{"subtype": "set_permission_mode", "mode": mode}); err != nil {
		return err
	}
	r.setPermission(mode)
	return nil
}

func setClaudeModel(ctx context.Context, r *claudeResident, modelID string) error {
	if _, err := sendClaudeResidentControl(ctx, r, "model", object{"subtype": "set_model", "model": modelID}); err != nil {
		return err
	}
	r.model = modelID
	return nil
}

func applyClaudeFlagSettings(ctx context.Context, r *claudeResident, settings object) error {
	if len(settings) == 0 {
		return nil
	}
	_, err := sendClaudeResidentControl(ctx, r, "settings", object{"subtype": "apply_flag_settings", "settings": settings})
	return err
}
