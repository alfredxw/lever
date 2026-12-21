package device

import (
	"bufio"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"lever/internal/model"
)

const (
	LoopbackHostIPv4 = "127.0.0.1"
	LoopbackHostIPv6 = "::1"

	PortOwnershipWorkspace = "workspace"
	PortOwnershipLaunch    = "launch"
	PortOwnershipExposed   = "exposed"
	PortOwnershipExternal  = "external"

	probePositiveCacheTTL = 5 * time.Minute
	probeNegativeCacheTTL = 10 * time.Second
	pidMetadataCacheTTL   = 60 * time.Second
	maxProbeCacheEntries  = 256
)

var (
	htmlTitleRE  = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	noisyDaemons = map[string]bool{
		"mdnsresponder":   true,
		"controlce":       true,
		"controlcenter":   true,
		"rapportd":        true,
		"airplayxpchelpe": true,
		"sharingd":        true,
		"systemd-resolve": true,
		"cupsd":           true,
	}
	// Well-known non-HTTP daemon ports skipped during passive discovery probes
	// so we avoid sending unsolicited HTTP GET requests to databases, SSH, or VNC.
	nonHTTPWellKnownPorts = map[int]bool{
		22:    true, // SSH
		3306:  true, // MySQL
		3389:  true, // RDP
		5432:  true, // PostgreSQL
		5672:  true, // AMQP
		5900:  true, // VNC
		6379:  true, // Redis
		11211: true, // Memcached
		27017: true, // MongoDB
	}
)

// LoopbackHostPort formats a literal loopback host and port (bracketing IPv6).
func LoopbackHostPort(host string, port int) string {
	h := normalizeConnectHost(host)
	return net.JoinHostPort(h, strconv.Itoa(port))
}

// LoopbackURL formats an http:// URL targeting a literal loopback host and port.
func LoopbackURL(host string, port int) string {
	return "http://" + LoopbackHostPort(host, port)
}

// LoopbackCandidates returns literal loopback dial hosts in preference order.
func LoopbackCandidates(preferredHost string) []string {
	if normalizeConnectHost(preferredHost) == LoopbackHostIPv6 {
		return []string{LoopbackHostIPv6, LoopbackHostIPv4}
	}
	return []string{LoopbackHostIPv4, LoopbackHostIPv6}
}

func normalizeConnectHost(raw string) string {
	trimmed := strings.Trim(strings.TrimSpace(raw), "[]")
	if trimmed == LoopbackHostIPv6 {
		return LoopbackHostIPv6
	}
	if ip := net.ParseIP(trimmed); ip != nil && ip.IsLoopback() {
		if v4 := ip.To4(); v4 != nil {
			return v4.String()
		}
		return LoopbackHostIPv6
	}
	return LoopbackHostIPv4
}

func normalizeBindHost(raw string) (bindHost, connectHost string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	switch trimmed {
	case "*":
		return "*", LoopbackHostIPv4, true
	case "0.0.0.0":
		return "0.0.0.0", LoopbackHostIPv4, true
	case "127.0.0.1", "localhost":
		return LoopbackHostIPv4, LoopbackHostIPv4, true
	case "::", "[::]":
		return "::", LoopbackHostIPv4, true
	case "::1", "[::1]":
		return LoopbackHostIPv6, LoopbackHostIPv6, true
	}
	unbracketed := strings.Trim(trimmed, "[]")
	ip := net.ParseIP(unbracketed)
	if ip == nil {
		return "", "", false
	}
	if ip.IsUnspecified() {
		if ip.To4() != nil {
			return "0.0.0.0", LoopbackHostIPv4, true
		}
		return "::", LoopbackHostIPv4, true
	}
	if ip.IsLoopback() {
		if v4 := ip.To4(); v4 != nil {
			return v4.String(), v4.String(), true
		}
		return LoopbackHostIPv6, LoopbackHostIPv6, true
	}
	return "", "", false
}

// IsIgnoredPortProcess reports whether a listening socket belongs to a noisy
// system daemon or an internal AI provider runtime rather than a user dev server.
// Dev servers spawned by an agent run under their own executables (node, python,
// go, etc.) and remain discoverable.
func IsIgnoredPortProcess(process string) bool {
	return isIgnoredPortProcess(process)
}

func isIgnoredPortProcess(process string) bool {
	name := strings.ToLower(strings.TrimSpace(process))
	if name == "" {
		return false
	}
	if noisyDaemons[name] {
		return true
	}
	base := strings.TrimSuffix(name, ".exe")
	switch base {
	case "agy", "antigravity", "claude", "codex", "dsh", "traex":
		return true
	}
	return strings.HasPrefix(base, "agy_acp_server") || strings.HasPrefix(base, "localharness_ex")
}

type rawListeningPort struct {
	model.DiscoveredPort
	cwd         string
	commandLine string
}

type portProbeCacheKey struct {
	port     int
	pid      int
	socketID string
	bindHost string
}

type portProbeCacheEntry struct {
	http        bool
	title       string
	url         string
	connectHost string
	checkedAt   time.Time
}

type pidMetadata struct {
	process     string
	cwd         string
	commandLine string
	socketID    string
	cachedAt    time.Time
}

var (
	portProbeMu    sync.Mutex
	portProbeCache = map[portProbeCacheKey]portProbeCacheEntry{}

	pidMetaMu    sync.Mutex
	pidMetaCache = map[int]pidMetadata{}
)

func lookupCachedProbe(key portProbeCacheKey, now time.Time) (portProbeCacheEntry, bool) {
	if key.pid <= 0 {
		return portProbeCacheEntry{}, false
	}
	portProbeMu.Lock()
	defer portProbeMu.Unlock()
	entry, ok := portProbeCache[key]
	if !ok {
		return portProbeCacheEntry{}, false
	}
	ttl := probeNegativeCacheTTL
	if entry.http {
		ttl = probePositiveCacheTTL
	}
	if now.Sub(entry.checkedAt) > ttl {
		delete(portProbeCache, key)
		return portProbeCacheEntry{}, false
	}
	return entry, true
}

func storeCachedProbe(key portProbeCacheKey, entry portProbeCacheEntry) {
	if key.pid <= 0 {
		return
	}
	portProbeMu.Lock()
	defer portProbeMu.Unlock()
	if len(portProbeCache) >= maxProbeCacheEntries {
		clear(portProbeCache)
	}
	portProbeCache[key] = entry
}

// ClearPortProbeCache drops cached passive HTTP probe and PID metadata entries
// (primarily for tests).
func ClearPortProbeCache() {
	portProbeMu.Lock()
	clear(portProbeCache)
	portProbeMu.Unlock()
	pidMetaMu.Lock()
	clear(pidMetaCache)
	pidMetaMu.Unlock()
}

func ownershipRank(ownership string) int {
	switch ownership {
	case PortOwnershipWorkspace:
		return 0
	case PortOwnershipLaunch:
		return 1
	case PortOwnershipExposed:
		return 2
	default:
		return 3
	}
}

func canonicalWorkspaceRoots(dirs []string) []string {
	seen := make(map[string]bool, len(dirs)*2)
	out := make([]string, 0, len(dirs)*2)
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	for _, dir := range dirs {
		trimmed := strings.TrimSpace(dir)
		if trimmed == "" {
			continue
		}
		if abs, err := filepath.Abs(trimmed); err == nil {
			add(filepath.Clean(abs))
		}
		add(canonicalDir(trimmed))
	}
	return out
}

func normalizeComparablePath(input string) string {
	cleaned := strings.ReplaceAll(strings.TrimSpace(input), "\\", "/")
	for strings.Contains(cleaned, "//") {
		cleaned = strings.ReplaceAll(cleaned, "//", "/")
	}
	cleaned = strings.TrimSuffix(cleaned, "/")
	if runtime.GOOS == "windows" {
		cleaned = strings.ToLower(cleaned)
	}
	return cleaned
}

func includesPathBoundary(commandLine, normalizedRoot string) bool {
	if commandLine == "" || normalizedRoot == "" {
		return false
	}
	haystack := normalizeComparablePath(commandLine)
	needle := normalizeComparablePath(normalizedRoot)
	if needle == "" {
		return false
	}
	offset := 0
	for {
		idx := strings.Index(haystack[offset:], needle)
		if idx < 0 {
			return false
		}
		pos := offset + idx
		end := pos + len(needle)
		startsBoundary := pos == 0 || strings.ContainsRune(" \t\"'=", rune(haystack[pos-1]))
		endsBoundary := end == len(haystack) || strings.ContainsRune(" \t\"'/:", rune(haystack[end]))
		if startsBoundary && endsBoundary {
			return true
		}
		offset = pos + len(needle)
	}
}

func matchesWorkspaceOwnership(cwd, commandLine string, canonicalRoots []string) bool {
	if len(canonicalRoots) == 0 {
		return false
	}
	if cwd != "" {
		normCwd := canonicalDir(cwd)
		for _, root := range canonicalRoots {
			if isWithinDir(root, normCwd) {
				return true
			}
		}
	}
	if commandLine != "" {
		for _, root := range canonicalRoots {
			if includesPathBoundary(commandLine, root) {
				return true
			}
		}
	}
	return false
}

// InspectPort looks up live listener metadata and workspace/launch ownership
// for a single loopback TCP port without probing unrelated ports.
func InspectPort(ctx context.Context, port int, exposedPorts []int, workspaceDirs []string) (model.DiscoveredPort, bool) {
	if port < 1 || port > 65535 {
		return model.DiscoveredPort{}, false
	}
	exposed := false
	for _, p := range exposedPorts {
		if p == port {
			exposed = true
			break
		}
	}
	roots := canonicalWorkspaceRoots(workspaceDirs)
	var launchTitle string
	inLaunch := false
	for _, item := range readLaunchConfigPorts(workspaceDirs) {
		if item.Port == port {
			inLaunch = true
			if launchTitle == "" && item.Title != "" {
				launchTitle = item.Title
			}
		}
	}
	for _, raw := range listListeningPorts(ctx) {
		if raw.Port != port {
			continue
		}
		ownership := PortOwnershipExternal
		if matchesWorkspaceOwnership(raw.cwd, raw.commandLine, roots) {
			ownership = PortOwnershipWorkspace
		} else if inLaunch {
			ownership = PortOwnershipLaunch
		} else if exposed {
			ownership = PortOwnershipExposed
		}
		item := raw.DiscoveredPort
		item.Ownership = ownership
		item.URL = LoopbackURL(item.ConnectHost, item.Port)
		item.Title = launchTitle
		item.Exposed = exposed
		item.Source = "listening"
		return item, true
	}
	if inLaunch {
		return model.DiscoveredPort{
			Port:        port,
			Process:     "launch.json",
			ConnectHost: LoopbackHostIPv4,
			Ownership:   PortOwnershipLaunch,
			URL:         LoopbackURL(LoopbackHostIPv4, port),
			Title:       launchTitle,
			Exposed:     exposed,
			Source:      "launch",
		}, true
	}
	if exposed {
		return model.DiscoveredPort{
			Port:        port,
			ConnectHost: LoopbackHostIPv4,
			Ownership:   PortOwnershipExposed,
			URL:         LoopbackURL(LoopbackHostIPv4, port),
			Exposed:     true,
			Source:      "exposed",
		}, true
	}
	return model.DiscoveredPort{}, false
}

// DiscoverPorts enumerates locally listening loopback TCP dev-server ports,
// merges launch.json configurations and explicitly exposed ports, attributes
// workspace ownership, and probes HTTP responsiveness using process-keyed caching.
func DiscoverPorts(ctx context.Context, excludePorts []int, exposedPorts []int, workspaceDirs []string) []model.DiscoveredPort {
	excluded := make(map[int]bool, len(excludePorts))
	for _, p := range excludePorts {
		if p > 0 {
			excluded[p] = true
		}
	}
	for _, p := range InternalPorts() {
		excluded[p] = true
	}
	exposedSet := make(map[int]bool, len(exposedPorts))
	for _, p := range exposedPorts {
		if p >= 1 && p <= 65535 {
			exposedSet[p] = true
		}
	}
	roots := canonicalWorkspaceRoots(workspaceDirs)
	byPort := map[int]model.DiscoveredPort{}

	// 1. Listening loopback/wildcard sockets from OS (macOS / Linux / Windows).
	for _, raw := range listListeningPorts(ctx) {
		if raw.Port < 1 || raw.Port > 65535 || excluded[raw.Port] {
			continue
		}
		if isIgnoredPortProcess(raw.Process) && !exposedSet[raw.Port] {
			continue
		}
		if _, exists := byPort[raw.Port]; !exists {
			ownership := PortOwnershipExternal
			if matchesWorkspaceOwnership(raw.cwd, raw.commandLine, roots) {
				ownership = PortOwnershipWorkspace
			} else if exposedSet[raw.Port] {
				ownership = PortOwnershipExposed
			}
			item := raw.DiscoveredPort
			item.Ownership = ownership
			item.URL = LoopbackURL(item.ConnectHost, item.Port)
			item.Exposed = exposedSet[raw.Port]
			item.Source = "listening"
			byPort[raw.Port] = item
		}
	}

	// 2. Declared ports from .lever/launch.json and .claude/launch.json.
	for _, item := range readLaunchConfigPorts(workspaceDirs) {
		if item.Port < 1 || item.Port > 65535 || excluded[item.Port] {
			continue
		}
		if existing, ok := byPort[item.Port]; ok {
			if existing.Title == "" && item.Title != "" {
				existing.Title = item.Title
			}
			if existing.Ownership != PortOwnershipWorkspace {
				existing.Ownership = PortOwnershipLaunch
			}
			byPort[item.Port] = existing
		} else {
			item.ConnectHost = LoopbackHostIPv4
			item.Ownership = PortOwnershipLaunch
			item.URL = LoopbackURL(LoopbackHostIPv4, item.Port)
			item.Exposed = exposedSet[item.Port]
			item.Source = "launch"
			byPort[item.Port] = item
		}
	}

	// 3. Explicitly exposed ports (always included even if non-HTTP, e.g. SSH/DB/VNC).
	for port := range exposedSet {
		if excluded[port] {
			continue
		}
		if existing, ok := byPort[port]; ok {
			existing.Exposed = true
			if existing.Ownership == PortOwnershipExternal {
				existing.Ownership = PortOwnershipExposed
			}
			byPort[port] = existing
		} else {
			byPort[port] = model.DiscoveredPort{
				Port:        port,
				ConnectHost: LoopbackHostIPv4,
				Ownership:   PortOwnershipExposed,
				URL:         LoopbackURL(LoopbackHostIPv4, port),
				Exposed:     true,
				Source:      "exposed",
			}
		}
	}

	// Probe HTTP status + title concurrently using per-(port,pid,socketId) cache
	// so repeated UI refreshes do not spray HTTP GET / across unchanged daemons.
	ports := make([]int, 0, len(byPort))
	for p := range byPort {
		ports = append(ports, p)
	}
	sort.Ints(ports)

	now := time.Now()
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for _, port := range ports {
		entry := byPort[port]
		// Skip unsolicited HTTP probes against well-known non-HTTP daemon ports
		// unless the port is explicitly exposed or declared in launch.json.
		if nonHTTPWellKnownPorts[port] && !entry.Exposed && entry.Source != "launch" {
			continue
		}
		wg.Add(1)
		go func(p int, snapshot model.DiscoveredPort) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			cacheKey := portProbeCacheKey{
				port:     p,
				pid:      snapshot.PID,
				socketID: snapshot.SocketID,
				bindHost: snapshot.BindHost,
			}
			var probe model.DiscoveredPort
			if cached, ok := lookupCachedProbe(cacheKey, now); ok {
				probe = model.DiscoveredPort{
					Port:        p,
					HTTP:        cached.http,
					Title:       cached.title,
					URL:         cached.url,
					ConnectHost: cached.connectHost,
				}
			} else {
				probe = ProbeHTTPPortHint(ctx, p, snapshot.ConnectHost)
				storeCachedProbe(cacheKey, portProbeCacheEntry{
					http:        probe.HTTP,
					title:       probe.Title,
					url:         probe.URL,
					connectHost: probe.ConnectHost,
					checkedAt:   now,
				})
			}
			mu.Lock()
			cur := byPort[p]
			cur.HTTP = probe.HTTP
			if probe.Title != "" {
				cur.Title = probe.Title
			}
			if probe.ConnectHost != "" {
				cur.ConnectHost = probe.ConnectHost
			}
			if probe.URL != "" {
				cur.URL = probe.URL
			}
			byPort[p] = cur
			mu.Unlock()
		}(port, entry)
	}
	wg.Wait()

	out := make([]model.DiscoveredPort, 0, len(ports))
	for _, p := range ports {
		entry := byPort[p]
		// For auto-discovered listening/launch ports (not explicitly exposed),
		// keep HTTP dev servers so system non-HTTP daemons stay out of the UI.
		if !entry.Exposed && !entry.HTTP && entry.Source != "launch" {
			continue
		}
		out = append(out, entry)
	}
	sort.Slice(out, func(i, j int) bool {
		ri, rj := ownershipRank(out[i].Ownership), ownershipRank(out[j].Ownership)
		if ri != rj {
			return ri < rj
		}
		return out[i].Port < out[j].Port
	})
	return out
}

// ProbeHTTPPort sends a fast dual-stack loopback HTTP GET (trying 127.0.0.1 and
// ::1) to check whether a port serves HTTP and extracts an HTML <title> when
// present. Any valid HTTP response status (including 401/404/500) counts as HTTP
// so auth-gated, subpath, and error-overlay dev servers remain accessible.
func ProbeHTTPPort(ctx context.Context, port int) model.DiscoveredPort {
	return ProbeHTTPPortHint(ctx, port, "")
}

// ProbeHTTPPortHint is like ProbeHTTPPort but tries preferredHost first.
func ProbeHTTPPortHint(ctx context.Context, port int, preferredHost string) model.DiscoveredPort {
	preferred := normalizeConnectHost(preferredHost)
	res := model.DiscoveredPort{
		Port:        port,
		ConnectHost: preferred,
		URL:         LoopbackURL(preferred, port),
		Source:      "probe",
	}
	if port < 1 || port > 65535 {
		return res
	}
	for _, host := range LoopbackCandidates(preferred) {
		if probed, ok := probeSingleLoopbackHTTP(ctx, host, port); ok {
			return probed
		}
	}
	return res
}

func probeSingleLoopbackHTTP(ctx context.Context, host string, port int) (model.DiscoveredPort, bool) {
	targetURL := LoopbackURL(host, port)
	res := model.DiscoveredPort{
		Port:        port,
		ConnectHost: host,
		URL:         targetURL,
		Source:      "probe",
	}
	pCtx, cancel := context.WithTimeout(ctx, 650*time.Millisecond)
	defer cancel()
	client := &http.Client{
		Timeout: 650 * time.Millisecond,
		Transport: &http.Transport{
			DisableKeepAlives: true,
		},
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, err := http.NewRequestWithContext(pCtx, http.MethodGet, targetURL+"/", nil)
	if err != nil {
		return res, false
	}
	req.Header.Set("Accept", "text/html,application/xhtml+xml,*/*;q=0.8")
	resp, err := client.Do(req)
	if err != nil {
		return res, false
	}
	defer resp.Body.Close()
	res.HTTP = true
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if ct == "" || strings.Contains(ct, "html") {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 16*1024))
		if m := htmlTitleRE.FindSubmatch(body); len(m) == 2 {
			title := strings.Join(strings.Fields(string(m[1])), " ")
			if len([]rune(title)) > 80 {
				title = string([]rune(title)[:80]) + "…"
			}
			res.Title = title
		}
	}
	return res, true
}

func listListeningPorts(ctx context.Context) []rawListeningPort {
	switch runtime.GOOS {
	case "darwin":
		return listListeningPortsDarwin(ctx)
	case "linux":
		if ports := listListeningPortsProc(); len(ports) > 0 {
			return ports
		}
		return listListeningPortsLsof(ctx)
	case "windows":
		return listListeningPortsWindows(ctx)
	default:
		return nil
	}
}

func listListeningPortsDarwin(ctx context.Context) []rawListeningPort {
	ports := listListeningPortsLsof(ctx)
	if len(ports) == 0 {
		return ports
	}
	enrichDarwinProcessMetadata(ctx, ports)
	return ports
}

func listListeningPortsLsof(ctx context.Context) []rawListeningPort {
	cCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(cCtx, "lsof", "-nP", "-iTCP", "-sTCP:LISTEN", "-Fpcnd")
	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		return nil
	}
	return parseListeningPortsLsof(out, os.Getpid())
}

func mergeRawListeningPort(results *[]rawListeningPort, byPort map[int]int, entry rawListeningPort) {
	if idx, exists := byPort[entry.Port]; exists {
		cur := (*results)[idx]
		// If both IPv6-only and IPv4 listeners share the port, prefer the IPv4
		// connect host so clients defaulting to 127.0.0.1 connect on the first try.
		if cur.ConnectHost == LoopbackHostIPv6 && entry.ConnectHost == LoopbackHostIPv4 {
			cur.BindHost = entry.BindHost
			cur.ConnectHost = entry.ConnectHost
			cur.Address = entry.Address
			if cur.SocketID == "" {
				cur.SocketID = entry.SocketID
			}
			(*results)[idx] = cur
		}
		return
	}
	byPort[entry.Port] = len(*results)
	*results = append(*results, entry)
}

func parseListeningPortsLsof(out []byte, selfPID int) []rawListeningPort {
	var results []rawListeningPort
	byPort := map[int]int{}
	var curPID int
	var curProc string
	var curSocketID string
	scanner := bufio.NewScanner(bytes.NewReader(out))
	for scanner.Scan() {
		line := scanner.Text()
		if len(line) < 2 {
			continue
		}
		switch line[0] {
		case 'p':
			curPID, _ = strconv.Atoi(line[1:])
			curProc = ""
			curSocketID = ""
		case 'c':
			curProc = strings.TrimSpace(line[1:])
		case 'f':
			curSocketID = ""
		case 'd':
			curSocketID = strings.TrimSpace(line[1:])
		case 'n':
			addr := strings.TrimSpace(line[1:])
			// Strip optional " (LISTEN)" suffix if present.
			if idx := strings.IndexByte(addr, ' '); idx > 0 {
				addr = addr[:idx]
			}
			colon := strings.LastIndexByte(addr, ':')
			if colon < 0 {
				continue
			}
			host := addr[:colon]
			port, err := strconv.Atoi(addr[colon+1:])
			if err != nil || port < 1 || port > 65535 {
				continue
			}
			bindHost, connectHost, ok := normalizeBindHost(host)
			if !ok {
				continue
			}
			if selfPID > 0 && curPID == selfPID {
				continue
			}
			mergeRawListeningPort(&results, byPort, rawListeningPort{
				DiscoveredPort: model.DiscoveredPort{
					Port:        port,
					PID:         curPID,
					Process:     curProc,
					Address:     addr,
					BindHost:    bindHost,
					ConnectHost: connectHost,
					SocketID:    curSocketID,
				},
			})
		}
	}
	return results
}

func enrichDarwinProcessMetadata(ctx context.Context, ports []rawListeningPort) {
	now := time.Now()
	needPIDs := make([]int, 0, len(ports))
	seenNeed := map[int]bool{}
	pidMetaMu.Lock()
	for i := range ports {
		pid := ports[i].PID
		if pid <= 0 {
			continue
		}
		if cached, ok := pidMetaCache[pid]; ok && now.Sub(cached.cachedAt) <= pidMetadataCacheTTL &&
			(ports[i].SocketID == "" || cached.socketID == ports[i].SocketID) {
			ports[i].cwd = cached.cwd
			ports[i].commandLine = cached.commandLine
			continue
		}
		if !seenNeed[pid] {
			seenNeed[pid] = true
			needPIDs = append(needPIDs, pid)
		}
	}
	pidMetaMu.Unlock()
	if len(needPIDs) == 0 {
		return
	}
	sort.Ints(needPIDs)
	pidParts := make([]string, len(needPIDs))
	for i, pid := range needPIDs {
		pidParts[i] = strconv.Itoa(pid)
	}
	pidList := strings.Join(pidParts, ",")

	cwds := map[int]string{}
	cmds := map[int]string{}

	cCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	if out, err := exec.CommandContext(cCtx, "lsof", "-a", "-p", pidList, "-d", "cwd", "-Fn").Output(); err == nil || len(out) > 0 {
		cwds = parseDarwinLsofCWDs(out)
	}
	if out, err := exec.CommandContext(cCtx, "ps", "-p", pidList, "-o", "pid=", "-o", "command=").Output(); err == nil || len(out) > 0 {
		cmds = parseDarwinPSCommands(out)
	}

	pidMetaMu.Lock()
	if len(pidMetaCache) > 512 {
		clear(pidMetaCache)
	}
	for i := range ports {
		pid := ports[i].PID
		if !seenNeed[pid] {
			continue
		}
		ports[i].cwd = cwds[pid]
		ports[i].commandLine = cmds[pid]
		pidMetaCache[pid] = pidMetadata{
			process:     ports[i].Process,
			cwd:         ports[i].cwd,
			commandLine: ports[i].commandLine,
			socketID:    ports[i].SocketID,
			cachedAt:    now,
		}
	}
	pidMetaMu.Unlock()
}

func parseDarwinLsofCWDs(out []byte) map[int]string {
	cwds := map[int]string{}
	r := bufio.NewReader(bytes.NewReader(out))
	var curPID int
	for {
		raw, err := r.ReadString('\n')
		line := strings.TrimRight(raw, "\r\n")
		if len(line) >= 2 {
			switch line[0] {
			case 'p':
				curPID, _ = strconv.Atoi(line[1:])
			case 'n':
				if curPID > 0 {
					cwds[curPID] = strings.TrimSpace(line[1:])
				}
			}
		}
		if err != nil {
			break
		}
	}
	return cwds
}

func parseDarwinPSCommands(out []byte) map[int]string {
	cmds := map[int]string{}
	r := bufio.NewReader(bytes.NewReader(out))
	for {
		raw, err := r.ReadString('\n')
		line := strings.TrimSpace(raw)
		if line != "" {
			if sp := strings.IndexAny(line, " \t"); sp > 0 {
				if pid, convErr := strconv.Atoi(strings.TrimSpace(line[:sp])); convErr == nil && pid > 0 {
					cmds[pid] = strings.TrimSpace(line[sp+1:])
				}
			}
		}
		if err != nil {
			break
		}
	}
	return cmds
}

func decodeProcHexAddr(hexAddr string) (string, bool) {
	switch len(hexAddr) {
	case 8:
		raw, err := hex.DecodeString(hexAddr)
		if err != nil || len(raw) != 4 {
			return "", false
		}
		ip := net.IPv4(raw[3], raw[2], raw[1], raw[0])
		return ip.String(), true
	case 32:
		raw, err := hex.DecodeString(hexAddr)
		if err != nil || len(raw) != 16 {
			return "", false
		}
		ip := make(net.IP, 16)
		for w := 0; w < 4; w++ {
			base := w * 4
			ip[base] = raw[base+3]
			ip[base+1] = raw[base+2]
			ip[base+2] = raw[base+1]
			ip[base+3] = raw[base]
		}
		return ip.String(), true
	default:
		return "", false
	}
}

type procSocketOwner struct {
	pid         int
	process     string
	cwd         string
	commandLine string
}

func listListeningPortsProc() []rawListeningPort {
	return listListeningPortsProcFrom("/proc", os.Getpid())
}

func listListeningPortsProcFrom(procRoot string, selfPID int) []rawListeningPort {
	type rawEntry struct {
		port        int
		bindHost    string
		connectHost string
		inode       string
	}
	var raw []rawEntry
	wantedInodes := map[string]struct{}{}
	for _, name := range []string{"net/tcp", "net/tcp6"} {
		data, err := os.ReadFile(filepath.Join(procRoot, filepath.FromSlash(name)))
		if err != nil {
			continue
		}
		lines := strings.Split(string(data), "\n")
		for i, line := range lines {
			if i == 0 {
				continue
			}
			fields := strings.Fields(line)
			if len(fields) < 4 || fields[3] != "0A" { // 0A == TCP_LISTEN
				continue
			}
			parts := strings.Split(fields[1], ":")
			if len(parts) != 2 {
				continue
			}
			decodedIP, ok := decodeProcHexAddr(parts[0])
			if !ok {
				continue
			}
			bindHost, connectHost, ok := normalizeBindHost(decodedIP)
			if !ok {
				continue
			}
			port64, err := strconv.ParseInt(parts[1], 16, 32)
			if err != nil || port64 < 1 || port64 > 65535 {
				continue
			}
			var inode string
			if len(fields) >= 10 && fields[9] != "" && fields[9] != "0" {
				inode = fields[9]
				wantedInodes[inode] = struct{}{}
			}
			raw = append(raw, rawEntry{
				port:        int(port64),
				bindHost:    bindHost,
				connectHost: connectHost,
				inode:       inode,
			})
		}
	}
	if len(raw) == 0 {
		return nil
	}
	owners := resolveProcSocketOwners(procRoot, wantedInodes)
	var results []rawListeningPort
	byPort := map[int]int{}
	for _, entry := range raw {
		var owner procSocketOwner
		if entry.inode != "" {
			owner = owners[entry.inode]
		}
		if selfPID > 0 && owner.pid == selfPID {
			continue
		}
		mergeRawListeningPort(&results, byPort, rawListeningPort{
			DiscoveredPort: model.DiscoveredPort{
				Port:        entry.port,
				PID:         owner.pid,
				Process:     owner.process,
				Address:     net.JoinHostPort(entry.bindHost, strconv.Itoa(entry.port)),
				BindHost:    entry.bindHost,
				ConnectHost: entry.connectHost,
				SocketID:    entry.inode,
			},
			cwd:         owner.cwd,
			commandLine: owner.commandLine,
		})
	}
	return results
}

func resolveProcSocketOwners(procRoot string, wantedInodes map[string]struct{}) map[string]procSocketOwner {
	owners := make(map[string]procSocketOwner, len(wantedInodes))
	if len(wantedInodes) == 0 {
		return owners
	}
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return owners
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 {
			continue
		}
		fdDir := filepath.Join(procRoot, entry.Name(), "fd")
		fds, err := os.ReadDir(fdDir)
		if err != nil {
			continue
		}
		var meta procSocketOwner
		procLoaded := false
		for _, fd := range fds {
			target, err := os.Readlink(filepath.Join(fdDir, fd.Name()))
			if err != nil {
				continue
			}
			inode, ok := strings.CutPrefix(target, "socket:[")
			if !ok {
				continue
			}
			inode, ok = strings.CutSuffix(inode, "]")
			if !ok {
				continue
			}
			if _, wanted := wantedInodes[inode]; !wanted {
				continue
			}
			if _, exists := owners[inode]; exists {
				continue
			}
			if !procLoaded {
				meta.pid = pid
				if rawComm, err := os.ReadFile(filepath.Join(procRoot, entry.Name(), "comm")); err == nil {
					meta.process = strings.TrimSpace(string(rawComm))
				}
				if cwd, err := os.Readlink(filepath.Join(procRoot, entry.Name(), "cwd")); err == nil {
					meta.cwd = cwd
				}
				if rawCmd, err := os.ReadFile(filepath.Join(procRoot, entry.Name(), "cmdline")); err == nil && len(rawCmd) > 0 {
					meta.commandLine = strings.TrimSpace(strings.ReplaceAll(string(rawCmd), "\x00", " "))
				}
				procLoaded = true
			}
			owners[inode] = meta
			if len(owners) == len(wantedInodes) {
				return owners
			}
		}
	}
	return owners
}

func listListeningPortsWindows(ctx context.Context) []rawListeningPort {
	cCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(cCtx, "netstat", "-ano", "-p", "tcp")
	HideWindow(cmd)
	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		return nil
	}
	ports := parseListeningPortsNetstat(out, os.Getpid())
	if len(ports) == 0 {
		return ports
	}
	enrichWindowsProcessNames(ctx, ports)
	return ports
}

func parseListeningPortsNetstat(out []byte, selfPID int) []rawListeningPort {
	var results []rawListeningPort
	byPort := map[int]int{}
	scanner := bufio.NewScanner(bytes.NewReader(out))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 5 || !strings.EqualFold(fields[0], "TCP") {
			continue
		}
		stateIdx := -1
		for i := 2; i < len(fields)-1; i++ {
			if strings.EqualFold(fields[i], "LISTENING") {
				stateIdx = i
				break
			}
		}
		if stateIdx < 2 || stateIdx+1 >= len(fields) {
			continue
		}
		localAddr := fields[1]
		colon := strings.LastIndexByte(localAddr, ':')
		if colon < 0 {
			continue
		}
		host := localAddr[:colon]
		port, err := strconv.Atoi(localAddr[colon+1:])
		if err != nil || port < 1 || port > 65535 {
			continue
		}
		bindHost, connectHost, ok := normalizeBindHost(host)
		if !ok {
			continue
		}
		pid, err := strconv.Atoi(fields[stateIdx+1])
		if err != nil || pid < 0 {
			pid = 0
		}
		if selfPID > 0 && pid == selfPID {
			continue
		}
		mergeRawListeningPort(&results, byPort, rawListeningPort{
			DiscoveredPort: model.DiscoveredPort{
				Port:        port,
				PID:         pid,
				Address:     localAddr,
				BindHost:    bindHost,
				ConnectHost: connectHost,
			},
		})
	}
	return results
}

func enrichWindowsProcessNames(ctx context.Context, ports []rawListeningPort) {
	now := time.Now()
	need := false
	pidMetaMu.Lock()
	for i := range ports {
		pid := ports[i].PID
		if pid <= 0 {
			continue
		}
		if cached, ok := pidMetaCache[pid]; ok && now.Sub(cached.cachedAt) <= pidMetadataCacheTTL && cached.process != "" {
			ports[i].Process = cached.process
		} else {
			need = true
		}
	}
	pidMetaMu.Unlock()
	if !need {
		return
	}
	cCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(cCtx, "tasklist", "/FO", "CSV", "/NH")
	HideWindow(cmd)
	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		return
	}
	names := parseTasklistCSV(out)
	if len(names) == 0 {
		return
	}
	pidMetaMu.Lock()
	if len(pidMetaCache) > 512 {
		clear(pidMetaCache)
	}
	for i := range ports {
		pid := ports[i].PID
		if name := names[pid]; name != "" {
			ports[i].Process = name
			meta := pidMetaCache[pid]
			meta.process = name
			meta.cachedAt = now
			pidMetaCache[pid] = meta
		}
	}
	pidMetaMu.Unlock()
}

func parseTasklistCSV(out []byte) map[int]string {
	names := map[int]string{}
	r := csv.NewReader(bytes.NewReader(out))
	r.FieldsPerRecord = -1
	for {
		rec, err := r.Read()
		if err != nil {
			break
		}
		if len(rec) < 2 {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimSpace(rec[1]))
		if err != nil || pid <= 0 {
			continue
		}
		name := strings.TrimSpace(rec[0])
		if name != "" {
			names[pid] = name
		}
	}
	return names
}

const (
	maxLaunchFileBytes    = 256 << 10
	maxLaunchConfigs      = 32
	maxLaunchNameRunes    = 80
	maxLaunchCommandBytes = 4096
)

var (
	launchEnvKeyRE    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	posixSafeTokenRE  = regexp.MustCompile(`^[A-Za-z0-9_./:@=+-]+$`)
	launchConfigPaths = []string{".lever/launch.json", ".claude/launch.json"}
)

type rawLaunchEntry struct {
	Name              string            `json:"name"`
	RuntimeExecutable string            `json:"runtimeExecutable"`
	RuntimeArgs       []string          `json:"runtimeArgs"`
	Command           string            `json:"command"`
	Cwd               string            `json:"cwd"`
	Port              int               `json:"port"`
	Env               map[string]string `json:"env"`
}

func parseLaunchFile(full string) []rawLaunchEntry {
	f, err := os.Open(full)
	if err != nil {
		return nil
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxLaunchFileBytes+1))
	if err != nil || len(raw) > maxLaunchFileBytes {
		return nil
	}
	var cfg struct {
		Configurations []rawLaunchEntry `json:"configurations"`
	}
	if json.Unmarshal(raw, &cfg) != nil {
		return nil
	}
	return cfg.Configurations
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func canonicalDir(dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return ""
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return filepath.Clean(dir)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	return abs
}

func isWithinDir(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func resolveLaunchCwd(rootDir, rawCwd string) (string, bool) {
	base := canonicalDir(rootDir)
	if base == "" {
		return "", false
	}
	cwd := strings.TrimSpace(rawCwd)
	if hasControlChar(cwd) {
		return "", false
	}
	cwd = strings.TrimPrefix(cwd, "${workspaceFolder}")
	cwd = strings.TrimLeft(cwd, `/\`)
	if cwd == "" || cwd == "." {
		return base, true
	}
	if filepath.IsAbs(cwd) {
		return "", false
	}
	joined := filepath.Clean(filepath.Join(base, cwd))
	if !isWithinDir(base, joined) {
		return "", false
	}
	resolved, err := filepath.EvalSymlinks(joined)
	if err != nil {
		return "", false
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() || !isWithinDir(base, resolved) {
		return "", false
	}
	return resolved, true
}

func quotePOSIX(s string) string {
	if s != "" && posixSafeTokenRE.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func quotePowerShell(s string) string {
	if s != "" && posixSafeTokenRE.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func formatLaunchCommand(goos string, entry rawLaunchEntry, targetDir, primaryDir string) (string, bool) {
	exe := strings.TrimSpace(entry.RuntimeExecutable)
	rawCmd := strings.TrimSpace(entry.Command)
	if (exe == "" && rawCmd == "") || hasControlChar(exe) || hasControlChar(rawCmd) {
		return "", false
	}
	for _, arg := range entry.RuntimeArgs {
		if hasControlChar(arg) {
			return "", false
		}
	}
	envKeys := make([]string, 0, len(entry.Env))
	for k, v := range entry.Env {
		if !launchEnvKeyRE.MatchString(k) || hasControlChar(v) {
			return "", false
		}
		envKeys = append(envKeys, k)
	}
	sort.Strings(envKeys)

	var body string
	if goos == "windows" {
		if exe != "" {
			parts := make([]string, 0, len(entry.RuntimeArgs)+1)
			quotedExe := quotePowerShell(exe)
			if strings.HasPrefix(quotedExe, "'") {
				parts = append(parts, "&", quotedExe)
			} else {
				parts = append(parts, quotedExe)
			}
			for _, arg := range entry.RuntimeArgs {
				parts = append(parts, quotePowerShell(arg))
			}
			body = strings.Join(parts, " ")
		} else {
			body = rawCmd
		}
		var stmts []string
		if targetDir != "" && targetDir != primaryDir {
			cdTarget := targetDir
			if primaryDir != "" && isWithinDir(primaryDir, targetDir) {
				if rel, err := filepath.Rel(primaryDir, targetDir); err == nil && rel != "." {
					cdTarget = rel
				}
			}
			stmts = append(stmts, "Set-Location "+quotePowerShell(cdTarget))
		}
		for _, k := range envKeys {
			stmts = append(stmts, fmt.Sprintf("$env:%s=%s", k, quotePowerShell(entry.Env[k])))
		}
		stmts = append(stmts, body)
		out := strings.Join(stmts, "; ")
		if len(out) > maxLaunchCommandBytes {
			return "", false
		}
		return out, true
	}

	if exe != "" {
		parts := make([]string, 0, len(entry.RuntimeArgs)+len(envKeys)+2)
		if len(envKeys) > 0 {
			parts = append(parts, "env")
			for _, k := range envKeys {
				parts = append(parts, k+"="+quotePOSIX(entry.Env[k]))
			}
		}
		parts = append(parts, quotePOSIX(exe))
		for _, arg := range entry.RuntimeArgs {
			parts = append(parts, quotePOSIX(arg))
		}
		body = strings.Join(parts, " ")
	} else if len(envKeys) > 0 {
		parts := make([]string, 0, len(envKeys)+4)
		parts = append(parts, "env")
		for _, k := range envKeys {
			parts = append(parts, k+"="+quotePOSIX(entry.Env[k]))
		}
		parts = append(parts, "sh", "-c", quotePOSIX(rawCmd))
		body = strings.Join(parts, " ")
	} else {
		body = rawCmd
	}
	if targetDir != "" && targetDir != primaryDir {
		cdTarget := targetDir
		if primaryDir != "" && isWithinDir(primaryDir, targetDir) {
			if rel, err := filepath.Rel(primaryDir, targetDir); err == nil && rel != "." {
				cdTarget = rel
			}
		}
		body = "cd " + quotePOSIX(cdTarget) + " && " + body
	}
	if len(body) > maxLaunchCommandBytes {
		return "", false
	}
	return body, true
}

// ReadLaunchConfigs discovers runnable single-line commands declared in
// .lever/launch.json (preferred) and .claude/launch.json under dirs.
func ReadLaunchConfigs(dirs []string, primaryDir string) []model.LaunchConfig {
	return readLaunchConfigsForOS(dirs, primaryDir, runtime.GOOS)
}

func readLaunchConfigsForOS(dirs []string, primaryDir, goos string) []model.LaunchConfig {
	out := []model.LaunchConfig{}
	primary := canonicalDir(primaryDir)
	seenDirs := map[string]bool{}
	for _, rawDir := range dirs {
		dir := canonicalDir(rawDir)
		if dir == "" || seenDirs[dir] {
			continue
		}
		seenDirs[dir] = true
		seenNames := map[string]bool{}
		for _, rel := range launchConfigPaths {
			entries := parseLaunchFile(filepath.Join(dir, rel))
			for _, entry := range entries {
				name := strings.TrimSpace(entry.Name)
				if name == "" || hasControlChar(name) || utf8.RuneCountInString(name) > maxLaunchNameRunes || seenNames[name] {
					continue
				}
				targetDir, ok := resolveLaunchCwd(dir, entry.Cwd)
				if !ok {
					continue
				}
				cmd, ok := formatLaunchCommand(goos, entry, targetDir, primary)
				if !ok {
					continue
				}
				port := 0
				if entry.Port >= 1 && entry.Port <= 65535 {
					port = entry.Port
				}
				cwdRel := ""
				if targetDir != dir {
					if r, err := filepath.Rel(dir, targetDir); err == nil && r != "." {
						cwdRel = filepath.ToSlash(r)
					}
				}
				seenNames[name] = true
				out = append(out, model.LaunchConfig{
					Name:    name,
					Command: cmd,
					Cwd:     cwdRel,
					Port:    port,
					Source:  rel,
				})
				if len(out) >= maxLaunchConfigs {
					return out
				}
			}
		}
	}
	return out
}

func readLaunchConfigPorts(dirs []string) []model.DiscoveredPort {
	var out []model.DiscoveredPort
	seen := map[string]bool{}
	for _, dir := range dirs {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			continue
		}
		for _, rel := range launchConfigPaths {
			full := filepath.Join(dir, rel)
			if seen[full] {
				continue
			}
			seen[full] = true
			for _, c := range parseLaunchFile(full) {
				if c.Port >= 1 && c.Port <= 65535 {
					out = append(out, model.DiscoveredPort{
						Port:    c.Port,
						Title:   strings.TrimSpace(c.Name),
						Process: "launch.json",
					})
				}
			}
		}
	}
	return out
}
