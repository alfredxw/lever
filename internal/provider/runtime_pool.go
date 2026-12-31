package provider

import (
	"context"
	"maps"
	"os"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"lever/internal/device"
	"lever/internal/workspace"
)

const (
	defaultRuntimeMaxIdle     = 8
	defaultClaudeIdleTimeout  = 30 * time.Minute
	defaultRuntimeIdleTimeout = 20 * time.Minute
)

// EvictFilter selects idle resident provider processes to close. At least one
// criterion must be set; an empty filter matches nothing.
type EvictFilter struct {
	All        bool   `json:"all,omitempty"`
	AgentID    string `json:"agentId,omitempty"`
	ProviderID string `json:"providerId,omitempty"`
	SessionID  string `json:"sessionId,omitempty"`
	PathPrefix string `json:"pathPrefix,omitempty"`
}

func (f EvictFilter) empty() bool {
	return !f.All && f.AgentID == "" && f.ProviderID == "" && f.SessionID == "" && f.PathPrefix == ""
}

type runtimePoolKey struct {
	stateDir  string
	sessionID string
}

type resident interface {
	kind() string
	boundNativeID() string
	matchesSpec(spec any) bool
	matches(EvictFilter) bool
	alive() bool
	parkedTime() time.Time
	setParkedTime(time.Time)
	startIdle(onExpire func() func(), timeout time.Duration)
	stopIdle() bool
	close()
}

type idleWatcher struct {
	parkedAt     time.Time
	idleStop     chan struct{}
	idleDone     chan struct{}
	idleStopOnce sync.Once
	idleClean    bool
}

func (w *idleWatcher) parkedTime() time.Time     { return w.parkedAt }
func (w *idleWatcher) setParkedTime(t time.Time) { w.parkedAt = t }

func (w *idleWatcher) start(wait func(stop <-chan struct{}, timer <-chan time.Time) bool, onExpire func(), timeout time.Duration) {
	w.idleStop = make(chan struct{})
	w.idleDone = make(chan struct{})
	w.idleStopOnce = sync.Once{}
	w.idleClean = false
	stop, done := w.idleStop, w.idleDone
	go func() {
		defer close(done)
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		if wait(stop, timer.C) {
			w.idleClean = true
			return
		}
		onExpire()
	}()
}

func (w *idleWatcher) stop(alive func() bool) bool {
	if w.idleDone == nil {
		return alive()
	}
	w.idleStopOnce.Do(func() { close(w.idleStop) })
	<-w.idleDone
	clean := w.idleClean && alive()
	w.idleStop, w.idleDone, w.idleClean = nil, nil, false
	return clean
}

func runtimeKindPolicy(kind string) (maxEnv, timeoutEnv string, defaultTimeout time.Duration) {
	switch kind {
	case "claude":
		return "LEVER_CLAUDE_MAX_IDLE", "LEVER_CLAUDE_IDLE_TIMEOUT", defaultClaudeIdleTimeout
	case "codex":
		return "LEVER_CODEX_MAX_IDLE", "LEVER_CODEX_IDLE_TIMEOUT", defaultRuntimeIdleTimeout
	case "antigravity":
		return "LEVER_ACP_MAX_IDLE", "LEVER_ACP_IDLE_TIMEOUT", defaultRuntimeIdleTimeout
	default:
		return "", "", defaultRuntimeIdleTimeout
	}
}

func parseNonNegativeEnv(name string) (int, bool) {
	if name == "" {
		return 0, false
	}
	raw := os.Getenv(name)
	if raw == "" {
		return 0, false
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

func effectiveGlobalMaxIdle() int {
	if n, ok := parseNonNegativeEnv("LEVER_RUNTIME_MAX_IDLE"); ok {
		return n
	}
	return defaultRuntimeMaxIdle
}

func effectiveKindIdleTimeout(kind string) time.Duration {
	_, timeoutEnv, def := runtimeKindPolicy(kind)
	if timeoutEnv != "" {
		if raw := os.Getenv(timeoutEnv); raw != "" {
			if d, err := time.ParseDuration(raw); err == nil && d > 0 {
				return d
			}
		}
	}
	if raw := os.Getenv("LEVER_RUNTIME_IDLE_TIMEOUT"); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d > 0 {
			return d
		}
	}
	return def
}

func runtimePoolEnabled(kind string) bool {
	if effectiveGlobalMaxIdle() == 0 {
		return false
	}
	maxEnv, _, _ := runtimeKindPolicy(kind)
	if n, ok := parseNonNegativeEnv(maxEnv); ok {
		return n > 0
	}
	return true
}

// runtimePool holds at most one idle resident process per (stateDir, sessionID)
// across all pooled provider types, preventing stale processes from leaking
// when a session switches runtimes.
type runtimePool struct {
	mu              sync.Mutex
	entries         map[runtimePoolKey]resident
	closing         map[string]map[chan struct{}]struct{}
	closingSessions map[runtimePoolKey]map[chan struct{}]struct{}
}

type detachedVictim struct {
	key    runtimePoolKey
	res    resident
	finish func()
}

var defaultRuntimePool = &runtimePool{entries: map[runtimePoolKey]resident{}}

func (p *runtimePool) trackCloseLocked(key runtimePoolKey) func() {
	done := make(chan struct{})
	if p.closing == nil {
		p.closing = map[string]map[chan struct{}]struct{}{}
	}
	if p.closing[key.stateDir] == nil {
		p.closing[key.stateDir] = map[chan struct{}]struct{}{}
	}
	p.closing[key.stateDir][done] = struct{}{}
	if key.sessionID != "" {
		if p.closingSessions == nil {
			p.closingSessions = map[runtimePoolKey]map[chan struct{}]struct{}{}
		}
		if p.closingSessions[key] == nil {
			p.closingSessions[key] = map[chan struct{}]struct{}{}
		}
		p.closingSessions[key][done] = struct{}{}
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			p.mu.Lock()
			if set := p.closing[key.stateDir]; set != nil {
				delete(set, done)
				if len(set) == 0 {
					delete(p.closing, key.stateDir)
				}
			}
			if key.sessionID != "" {
				if set := p.closingSessions[key]; set != nil {
					delete(set, done)
					if len(set) == 0 {
						delete(p.closingSessions, key)
					}
				}
			}
			p.mu.Unlock()
			close(done)
		})
	}
}

func (p *runtimePool) take(stateDir, sessionID string) (resident, func()) {
	if stateDir == "" || sessionID == "" {
		return nil, nil
	}
	key := runtimePoolKey{stateDir: stateDir, sessionID: sessionID}
	p.mu.Lock()
	r := p.entries[key]
	var finish func()
	if r != nil {
		delete(p.entries, key)
		finish = p.trackCloseLocked(key)
	}
	p.mu.Unlock()
	return r, finish
}

// takeIf pops any parked resident for (stateDir, sessionID). When it matches
// kind, a non-empty bound nativeID, caller predicate match, and stops idle
// cleanly, it is returned for reuse; otherwise it is closed immediately.
// When no parked resident is reused, takeIf waits for any in-flight async or
// idle-expiry close on (stateDir, sessionID) so a newly launched process does
// not race a still-exiting writer for the same session.
func (p *runtimePool) takeIf(stateDir, sessionID, kind, nativeID string, match func(resident) bool) (resident, bool) {
	prev, finish := p.take(stateDir, sessionID)
	if prev == nil {
		p.waitSessionClosing(stateDir, sessionID)
		return nil, false
	}
	if nativeID != "" && prev.kind() == kind && prev.boundNativeID() == nativeID &&
		(match == nil || match(prev)) && prev.stopIdle() {
		finish()
		return prev, true
	}
	prev.close()
	finish()
	p.waitSessionClosing(stateDir, sessionID)
	return nil, false
}

func (p *runtimePool) takeMatch(stateDir, sessionID, kind, nativeID string, spec any) (resident, bool) {
	return p.takeIf(stateDir, sessionID, kind, nativeID, func(r resident) bool {
		return r.matchesSpec(spec)
	})
}

func (p *runtimePool) park(stateDir, sessionID string, r resident) {
	if r == nil {
		return
	}
	kind := r.kind()
	globalMax := effectiveGlobalMaxIdle()
	maxEnv, _, _ := runtimeKindPolicy(kind)
	kindMax, hasKindMax := parseNonNegativeEnv(maxEnv)
	if stateDir == "" || sessionID == "" || !r.alive() || globalMax == 0 || (hasKindMax && kindMax == 0) {
		r.close()
		return
	}
	timeout := effectiveKindIdleTimeout(kind)
	key := runtimePoolKey{stateDir: stateDir, sessionID: sessionID}
	var evicted []detachedVictim
	p.mu.Lock()
	if prev, ok := p.entries[key]; ok && prev != r {
		delete(p.entries, key)
		evicted = append(evicted, detachedVictim{key: key, res: prev, finish: p.trackCloseLocked(key)})
	}
	if hasKindMax {
		evicted = append(evicted, p.evictOldestLocked(stateDir, kind, kindMax)...)
	}
	evicted = append(evicted, p.evictOldestLocked(stateDir, "", globalMax)...)
	r.setParkedTime(time.Now())
	r.startIdle(func() func() {
		return p.expireEntry(key, r)
	}, timeout)
	p.entries[key] = r
	p.mu.Unlock()
	for _, old := range evicted {
		old.res.close()
		if old.finish != nil {
			old.finish()
		}
	}
}

func (p *runtimePool) evictOldestLocked(stateDir, kind string, limit int) []detachedVictim {
	var evicted []detachedVictim
	for {
		count := 0
		var oldestKey runtimePoolKey
		var oldest resident
		for k, candidate := range p.entries {
			if k.stateDir != stateDir || (kind != "" && candidate.kind() != kind) {
				continue
			}
			count++
			if oldest == nil || candidate.parkedTime().Before(oldest.parkedTime()) {
				oldestKey, oldest = k, candidate
			}
		}
		if count < limit || oldest == nil {
			break
		}
		delete(p.entries, oldestKey)
		evicted = append(evicted, detachedVictim{key: oldestKey, res: oldest, finish: p.trackCloseLocked(oldestKey)})
	}
	return evicted
}

// expireEntry atomically removes an idle-expiring resident from entries and
// registers it in the closing maps so shutdown and same-session relaunches
// wait for its closeProcess() to finish.
func (p *runtimePool) expireEntry(key runtimePoolKey, r resident) func() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if cur, ok := p.entries[key]; !ok || cur != r {
		return func() {}
	}
	delete(p.entries, key)
	return p.trackCloseLocked(key)
}

func (p *runtimePool) has(stateDir, sessionID, kind string) bool {
	if stateDir == "" || sessionID == "" {
		return false
	}
	p.mu.Lock()
	r := p.entries[runtimePoolKey{stateDir: stateDir, sessionID: sessionID}]
	p.mu.Unlock()
	if r == nil || !r.alive() {
		return false
	}
	return kind == "" || r.kind() == kind
}

func (p *runtimePool) detach(stateDir string, filter EvictFilter) []detachedVictim {
	if stateDir == "" || filter.empty() {
		return nil
	}
	var victims []detachedVictim
	p.mu.Lock()
	for key, r := range p.entries {
		if key.stateDir != stateDir {
			continue
		}
		if filter.SessionID != "" && key.sessionID != filter.SessionID {
			continue
		}
		if !r.matches(filter) {
			continue
		}
		delete(p.entries, key)
		victims = append(victims, detachedVictim{key: key, res: r, finish: p.trackCloseLocked(key)})
	}
	p.mu.Unlock()
	return victims
}

func closeResidents(victims []detachedVictim) {
	switch len(victims) {
	case 0:
		return
	case 1:
		defer func() {
			if victims[0].finish != nil {
				victims[0].finish()
			}
		}()
		victims[0].res.close()
		return
	}
	var wg sync.WaitGroup
	wg.Add(len(victims))
	for _, v := range victims {
		go func(v detachedVictim) {
			defer wg.Done()
			if v.finish != nil {
				defer v.finish()
			}
			v.res.close()
		}(v)
	}
	wg.Wait()
}

func (p *runtimePool) waitClosing(stateDir string) {
	if stateDir == "" {
		return
	}
	for {
		p.mu.Lock()
		set := p.closing[stateDir]
		if len(set) == 0 {
			p.mu.Unlock()
			return
		}
		pending := make([]chan struct{}, 0, len(set))
		for ch := range set {
			pending = append(pending, ch)
		}
		p.mu.Unlock()
		for _, ch := range pending {
			<-ch
		}
	}
}

func (p *runtimePool) waitSessionClosing(stateDir, sessionID string) {
	if stateDir == "" || sessionID == "" {
		return
	}
	key := runtimePoolKey{stateDir: stateDir, sessionID: sessionID}
	for {
		p.mu.Lock()
		set := p.closingSessions[key]
		if len(set) == 0 {
			p.mu.Unlock()
			return
		}
		pending := make([]chan struct{}, 0, len(set))
		for ch := range set {
			pending = append(pending, ch)
		}
		p.mu.Unlock()
		for _, ch := range pending {
			<-ch
		}
	}
}

func (p *runtimePool) evict(stateDir string, filter EvictFilter) int {
	victims := p.detach(stateDir, filter)
	closeResidents(victims)
	if filter.All || filter.PathPrefix != "" {
		p.waitClosing(stateDir)
	} else if filter.SessionID != "" {
		p.waitSessionClosing(stateDir, filter.SessionID)
	}
	return len(victims)
}

func (p *runtimePool) evictAsync(stateDir string, filter EvictFilter) int {
	victims := p.detach(stateDir, filter)
	if len(victims) == 0 {
		return 0
	}
	for _, v := range victims {
		go func(v detachedVictim) {
			if v.finish != nil {
				defer v.finish()
			}
			v.res.close()
		}(v)
	}
	return len(victims)
}

func matchesEvictScope(filter EvictFilter, agentID, providerID, cwd string, dirs []string) bool {
	if filter.AgentID != "" && agentID != filter.AgentID {
		return false
	}
	if filter.ProviderID != "" && providerID != filter.ProviderID {
		return false
	}
	if filter.PathPrefix != "" {
		matched := workspace.Contains(filter.PathPrefix, cwd) ||
			slices.ContainsFunc(dirs, func(dir string) bool { return workspace.Contains(filter.PathPrefix, dir) })
		if !matched {
			return false
		}
	}
	return true
}

func normStrings(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	return slices.Clone(items)
}

func sortedStrings(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	out := slices.Clone(items)
	slices.Sort(out)
	return out
}

func normStringMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	return maps.Clone(m)
}

type commonLaunchSpec struct {
	Executable          string
	ProviderID          string
	ProviderArgs        []string
	ProviderEnv         map[string]string
	WorkspaceEnv        map[string]string
	ConfigDir           string
	CWD                 string
	HasMCP              bool
	MCPServers          []ManagedMCPServer
	DelegationEnabled   bool
	ManagedSubagents    bool
	NativeSubagentModel string
	DelegationAllowWait bool
	DisableWriteTools   bool
	SkillDisabled       []string
	SkillFingerprint    string
}

func newCommonLaunchSpec(in Input, executablePath, cwd string) commonLaunchSpec {
	return commonLaunchSpec{
		Executable:          executablePath,
		ProviderID:          in.Provider.ID,
		ProviderArgs:        normStrings(in.Provider.Args),
		ProviderEnv:         normStringMap(in.Provider.Env),
		WorkspaceEnv:        normStringMap(in.WorkspaceEnv),
		ConfigDir:           ConfigurationDirectory(in.Provider),
		CWD:                 cwd,
		HasMCP:              in.MCPURL != "",
		MCPServers:          normalizeManagedMCPServers(in.MCPServers),
		DelegationEnabled:   in.DelegationEnabled,
		ManagedSubagents:    in.ManagedSubagents,
		NativeSubagentModel: in.NativeSubagentModel,
		DelegationAllowWait: in.DelegationAllowWait,
		DisableWriteTools:   in.DisableWriteTools,
		SkillDisabled:       sortedStrings(in.Skills.Disabled),
		SkillFingerprint:    in.Skills.Fingerprint,
	}
}

const turnInterruptFlushGrace = 300 * time.Millisecond

// watchTurnCancel binds a single turn's cancellation context to a potentially
// reused resident process without tying the process's lifetime to ctx.
// When ctx is cancelled, the returned stop callback ensures interrupt() has
// been triggered and given a brief flush window before the caller closes stdin
// or tears down the process.
func watchTurnCancel(ctx context.Context, p *device.Process, interrupt func()) (stop func(), triggered *atomic.Bool) {
	watchStop := make(chan struct{})
	watchDone := make(chan struct{})
	triggered = &atomic.Bool{}
	var (
		stopOnce      sync.Once
		interruptOnce sync.Once
		interruptDone = make(chan struct{})
	)
	fireInterrupt := func() {
		interruptOnce.Do(func() {
			if interrupt == nil {
				close(interruptDone)
				return
			}
			go func() {
				defer close(interruptDone)
				interrupt()
			}()
		})
	}
	go func() {
		defer close(watchDone)
		select {
		case <-watchStop:
			return
		case <-p.Done:
			return
		case <-ctx.Done():
			select {
			case <-watchStop:
				return
			default:
			}
			triggered.Store(true)
			fireInterrupt()
		}
		select {
		case <-watchStop:
		case <-p.Done:
		case <-time.After(4 * time.Second):
			p.Terminate()
		}
	}()
	return func() {
		stopOnce.Do(func() {
			close(watchStop)
			<-watchDone
			if ctx.Err() != nil && interrupt != nil && p.Alive() {
				triggered.Store(true)
				fireInterrupt()
				timer := time.NewTimer(turnInterruptFlushGrace)
				select {
				case <-interruptDone:
					timer.Stop()
				case <-p.Done:
					timer.Stop()
				case <-timer.C:
				}
			}
		})
	}, triggered
}

// CloseRuntimeSessions closes all idle resident provider processes owned by stateDir.
func CloseRuntimeSessions(stateDir string) {
	defaultRuntimePool.evict(stateDir, EvictFilter{All: true})
}

// EvictRuntimeSessions closes idle resident provider processes matching filter.
func EvictRuntimeSessions(stateDir string, filter EvictFilter) int {
	return defaultRuntimePool.evict(stateDir, filter)
}

// EvictRuntimeSessionsAsync synchronously detaches matching idle resident
// provider processes from the pool so subsequent runs never reuse them, then
// terminates the detached processes asynchronously off the caller's critical path.
func EvictRuntimeSessionsAsync(stateDir string, filter EvictFilter) int {
	return defaultRuntimePool.evictAsync(stateDir, filter)
}

// HasResidentSession reports whether an idle resident process is parked for
// (stateDir, sessionID). When kind is non-empty, it must match that provider type.
func HasResidentSession(stateDir, sessionID, kind string) bool {
	return defaultRuntimePool.has(stateDir, sessionID, kind)
}

func evictSessionResident(ctx context.Context, sessionID string) {
	if sessionID == "" {
		return
	}
	if stateDir, _ := ctx.Value(stateDirKey{}).(string); stateDir != "" {
		defaultRuntimePool.evict(stateDir, EvictFilter{SessionID: sessionID})
	}
}

// --- Codex resident ---

type codexLaunchSpec struct {
	commonLaunchSpec
	ShadowHome          string
	ManagedProfile      bool
	DisableNativeMemory bool
	Roots               []string
	Permission     string
	SkillArgs      []string
	SkillAssets    string
	SkillRoots     []string
	SkillBundled   []string
}

func newCodexLaunchSpec(in Input, executablePath, cwd string, roots []string) codexLaunchSpec {
	return codexLaunchSpec{
		commonLaunchSpec: newCommonLaunchSpec(in, executablePath, cwd),
		ShadowHome:          in.Provider.ShadowHome,
		ManagedProfile:      in.Provider.ManagedProfile,
		DisableNativeMemory: in.Profile.DisableNativeMemory,
		Roots:               sortedStrings(roots),
		Permission:       in.Selection.Permission,
		SkillArgs:        normStrings(codexSkillArguments(in.Skills)),
		SkillAssets:      in.Skills.Assets,
		SkillRoots:       normStrings(in.Skills.Roots),
		SkillBundled:     normStrings(in.Skills.Bundled),
	}
}

type codexResident struct {
	idleWatcher
	p              *device.Process
	agentID        string
	providerID     string
	cwd            string
	roots          []string
	threadID       string
	spec           codexLaunchSpec
	mcpRelay    *claudeMCPRelay
	mcpEndpoint string
	cliRelay  *agentCLIRelay
	reqSeq    atomic.Int64
	closeOnce sync.Once
}

func (r *codexResident) kind() string          { return "codex" }
func (r *codexResident) boundNativeID() string { return r.threadID }
func (r *codexResident) matchesSpec(spec any) bool {
	want, ok := spec.(codexLaunchSpec)
	return ok && reflect.DeepEqual(r.spec, want)
}

func (r *codexResident) alive() bool {
	return r != nil && r.p.Alive()
}

func (r *codexResident) matches(filter EvictFilter) bool {
	return matchesEvictScope(filter, r.agentID, r.providerID, r.cwd, r.roots)
}

func codexIdleFrameBenign(raw []byte) bool {
	f, err := decode(raw)
	if err != nil {
		return false
	}
	// Any server-initiated request (non-nil id) cannot be answered while idle.
	if f["id"] != nil {
		return false
	}
	switch str(f["method"]) {
	case "account/rateLimits/updated",
		"thread/tokenUsage/updated",
		"thread/status/changed",
		"thread/name/updated",
		"app/list/updated",
		"mcpServer/oauthLogin/completed":
		return true
	default:
		return false
	}
}

func (r *codexResident) startIdle(onExpire func() func(), timeout time.Duration) {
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
				if !ok || !codexIdleFrameBenign(frame) {
					return false
				}
			}
		}
	}, func() {
		finish := onExpire()
		defer finish()
		r.closeProcess()
	}, timeout)
}

func (r *codexResident) stopIdle() bool {
	if r == nil {
		return false
	}
	return r.idleWatcher.stop(r.alive)
}

func (r *codexResident) close() {
	if r == nil {
		return
	}
	r.stopIdle()
	r.closeProcess()
}

func (r *codexResident) closeProcess() {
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

// --- ACP / Antigravity resident ---

type acpLaunchSpec struct {
	commonLaunchSpec
	ProviderType           string
	Command                string
	AuthMethod             string
	GCPProject             string
	GCPLocation            string
	Directories            []string
	Permission             string
	Instructions           string
	NativeSkills           []string
	SkillBundled           []string
	AntigravityCatalogRoot string
	AntigravityRoot        string
}

func newACPLaunchSpec(in Input, executablePath, cwd string, directories []string, hasSystemPromptAppend bool) acpLaunchSpec {
	instructions := ""
	if hasSystemPromptAppend {
		instructions = in.Profile.Instructions
	}
	return acpLaunchSpec{
		commonLaunchSpec:       newCommonLaunchSpec(in, executablePath, cwd),
		ProviderType:           in.Provider.Type,
		Command:                in.Provider.Command,
		AuthMethod:             in.Provider.AuthMethod,
		GCPProject:             in.Provider.GCPProject,
		GCPLocation:            in.Provider.GCPLocation,
		Directories:            normStrings(directories),
		Permission:             in.Selection.Permission,
		Instructions:           instructions,
		NativeSkills:           sortedStrings(in.Skills.NativeSkills),
		SkillBundled:           normStrings(in.Skills.Bundled),
		AntigravityCatalogRoot: in.Skills.AntigravityCatalogRoot,
		AntigravityRoot:        in.Skills.AntigravityRoot,
	}
}

type acpResident struct {
	idleWatcher
	c                  *acpRuntime
	state              acpState
	agentID            string
	providerID         string
	cwd                string
	dirs               []string
	nativeID           string
	systemPromptAppend string
	spec               acpLaunchSpec
	mcpRelay           *claudeMCPRelay
	mcpEndpoint        string
	cliRelay           *agentCLIRelay
	cancelBase         context.CancelFunc
	closeOnce          sync.Once
}

func (r *acpResident) kind() string          { return "antigravity" }
func (r *acpResident) boundNativeID() string { return r.nativeID }
func (r *acpResident) matchesSpec(spec any) bool {
	want, ok := spec.(acpLaunchSpec)
	return ok && reflect.DeepEqual(r.spec, want)
}

func (r *acpResident) alive() bool {
	if r == nil || r.c == nil || r.c.process == nil || r.c.conn == nil {
		return false
	}
	select {
	case <-r.c.process.Done:
		return false
	case <-r.c.conn.Done():
		return false
	case <-r.c.ctx.Done():
		return false
	default:
		return true
	}
}

func (r *acpResident) matches(filter EvictFilter) bool {
	return matchesEvictScope(filter, r.agentID, r.providerID, r.cwd, r.dirs)
}

func (r *acpResident) startIdle(onExpire func() func(), timeout time.Duration) {
	r.idleWatcher.start(func(stop <-chan struct{}, timer <-chan time.Time) bool {
		select {
		case <-stop:
			return r.alive()
		case <-r.c.process.Done:
		case <-r.c.conn.Done():
		case <-r.c.ctx.Done():
		case <-timer:
		}
		return false
	}, func() {
		finish := onExpire()
		defer finish()
		r.closeProcess()
	}, timeout)
}

func (r *acpResident) stopIdle() bool {
	if r == nil {
		return false
	}
	return r.idleWatcher.stop(r.alive)
}

func (r *acpResident) close() {
	if r == nil {
		return
	}
	r.stopIdle()
	r.closeProcess()
}

func (r *acpResident) closeProcess() {
	r.closeOnce.Do(func() {
		if r.c != nil {
			r.c.close()
		}
		if r.cancelBase != nil {
			r.cancelBase()
		}
		if r.mcpRelay != nil {
			r.mcpRelay.close()
		}
		if r.cliRelay != nil {
			r.cliRelay.close()
		}
	})
}
