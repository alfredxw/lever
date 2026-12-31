package app

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"lever/internal/device"
	"lever/internal/model"
	"lever/internal/secretstore"
)

//go:embed browser_live_playwright.cjs
var browserLivePlaywrightBridge []byte

const (
	browserLiveDefaultSession   = "lever-remote"
	browserLiveIdleGrace        = 15 * time.Second
	browserLiveBinaryVersion    = byte(1)
	browserLiveBinaryHeaderSize = 9 // [1B version][2B width][2B height][4B seq]
	browserLiveFrameAckTimeout  = 2500 * time.Millisecond
	browserLiveAttachTimeout    = 30 * time.Second
)

type playwrightRegistryDescriptor struct {
	PlaywrightVersion string `json:"playwrightVersion"`
	PlaywrightLib     string `json:"playwrightLib"`
	Title             string `json:"title"`
	Endpoint          string `json:"endpoint"`
	PipeName          string `json:"pipeName"`
	WorkspaceDir      string `json:"workspaceDir"`
	Browser           struct {
		GUID        string `json:"guid"`
		BrowserName string `json:"browserName"`
	} `json:"browser"`
	ModTime time.Time `json:"-"`
}

func (d playwrightRegistryDescriptor) targetEndpoint() string {
	if strings.TrimSpace(d.Endpoint) != "" {
		return strings.TrimSpace(d.Endpoint)
	}
	return strings.TrimSpace(d.PipeName)
}

func playwrightRegistryDir() string {
	if env := strings.TrimSpace(os.Getenv("PWTEST_SERVER_REGISTRY")); env != "" {
		return env
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	var base string
	switch runtime.GOOS {
	case "darwin":
		base = filepath.Join(home, "Library", "Caches")
	case "linux":
		if xdg := strings.TrimSpace(os.Getenv("XDG_CACHE_HOME")); xdg != "" {
			base = xdg
		} else {
			base = filepath.Join(home, ".cache")
		}
	case "windows":
		if appData := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); appData != "" {
			base = appData
		} else {
			base = filepath.Join(home, "AppData", "Local")
		}
	default:
		return ""
	}
	return filepath.Join(base, "ms-playwright", "b")
}

func isPlaywrightEndpointReachable(endpoint string) bool {
	if endpoint == "" {
		return false
	}
	if runtime.GOOS == "windows" {
		// Named pipe probing is handled by Playwright's client; assume live when present.
		return true
	}
	if strings.HasPrefix(endpoint, "ws://") || strings.HasPrefix(endpoint, "wss://") {
		return true
	}
	conn, err := net.DialTimeout("unix", endpoint, 150*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func listLivePlaywrightDescriptors() []playwrightRegistryDescriptor {
	dir := playwrightRegistryDir()
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var live []playwrightRegistryDescriptor
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var desc playwrightRegistryDescriptor
		if err := json.Unmarshal(raw, &desc); err != nil {
			continue
		}
		ep := desc.targetEndpoint()
		if ep == "" || desc.PlaywrightLib == "" {
			continue
		}
		if !isPlaywrightEndpointReachable(ep) {
			continue
		}
		if info, err := entry.Info(); err == nil {
			desc.ModTime = info.ModTime()
		}
		live = append(live, desc)
	}
	sort.Slice(live, func(i, j int) bool {
		return live[i].ModTime.After(live[j].ModTime)
	})
	return live
}

func findPlaywrightDescriptor(sessionName string) *playwrightRegistryDescriptor {
	live := listLivePlaywrightDescriptors()
	if len(live) == 0 {
		return nil
	}
	if sessionName != "" {
		for i := range live {
			if live[i].Title == sessionName {
				return &live[i]
			}
		}
		return nil
	}
	for i := range live {
		if strings.HasPrefix(live[i].Title, "lever-") {
			return &live[i]
		}
	}
	return &live[0]
}

// BrowserLiveSessionName returns the deterministic Playwright/Ego session name
// for a Lever chat session, or a dedicated owner session when omitted.
func BrowserLiveSessionName(sessionID string) string {
	trimmed := strings.TrimSpace(sessionID)
	if trimmed == "" {
		return browserLiveDefaultSession
	}
	return browserSessionName(trimmed)
}

func (a *App) isSessionExecutionActive(sessionID string) bool {
	return a.hasActiveSessionRun(strings.TrimSpace(sessionID))
}

// BrowserLiveStatus reports whether remote interactive browser streaming is
// ready for the given session without spawning heavyweight subprocesses.
func (a *App) BrowserLiveStatus(ctx context.Context, sessionID string) model.BrowserLiveStatus {
	sessionName := BrowserLiveSessionName(sessionID)
	out := model.BrowserLiveStatus{
		OS:          runtime.GOOS,
		SessionID:   strings.TrimSpace(sessionID),
		SessionName: sessionName,
		HasToken:    a.hasBrowserToken(),
	}
	cfg, err := a.browserCLI(ctx)
	if err != nil || cfg == nil || !cfg.Enabled {
		out.Mode = "off"
		out.ReasonCode = "disabled"
		out.Note = "请在电脑端的「设置 → 浏览器与桌面」开启浏览器控制。"
		out.Recovery = []string{"open_settings", "open_desktop"}
		return out
	}
	out.Enabled = true
	out.Mode = cfg.Mode

	switch cfg.Mode {
	case "extension", "standalone":
		live := listLivePlaywrightDescriptors()
		var matched *playwrightRegistryDescriptor
		for i := range live {
			d := &live[i]
			isMatch := d.Title == sessionName
			if isMatch && matched == nil {
				matched = d
			}
			if strings.HasPrefix(d.Title, "lever-") || isMatch {
				out.Sessions = append(out.Sessions, model.BrowserLiveSession{
					SessionName: d.Title,
					Backend:     cfg.Mode,
					Active:      isMatch,
				})
			}
		}
		if matched != nil {
			out.Ready = true
			out.Connected = true
			return out
		}
		if cfg.Mode == "extension" && !out.HasToken {
			out.Ready = false
			out.ReasonCode = "token_missing"
			out.Note = "未保存 Playwright 扩展 Token，远程无法自动连接 Chrome。请在浏览器设置保存 Token，或切换到远程桌面手动授权。"
			out.Recovery = []string{"open_settings", "open_desktop"}
			return out
		}
		if _, err := device.Executable("node"); err != nil {
			out.Ready = false
			out.ReasonCode = "node_missing"
			out.Note = "宿主机未检测到 Node.js，无法启动浏览器实时画面桥接。"
			out.Recovery = []string{"open_desktop"}
			return out
		}
		out.Ready = true
		out.Connected = false
		out.ReasonCode = "not_attached"
		out.Note = "当前会话尚未连接浏览器，点击即可自动拉起并连接。"
		out.Recovery = []string{"ensure", "open_desktop"}
		return out

	case "ego-lite":
		if _, err := device.Executable("ego-browser"); err != nil {
			out.Ready = false
			out.ReasonCode = "ego_missing"
			out.Note = "未在宿主机检测到 ego-browser，请先完成 Ego Lite 首次设置。"
			out.Recovery = []string{"open_settings", "open_desktop"}
			return out
		}
		out.Ready = true
		if mgr := a.currentBrowserLiveManager(); mgr != nil && mgr.hasActive(sessionName) {
			out.Connected = true
			out.Sessions = []model.BrowserLiveSession{{
				SessionID:   out.SessionID,
				SessionName: sessionName,
				Backend:     "ego-lite",
				Active:      true,
			}}
		} else {
			out.ReasonCode = "not_attached"
			out.Note = "点击连接即可进入 Ego Lite 独立空间。"
			out.Recovery = []string{"ensure", "open_desktop"}
		}
		return out

	default:
		out.Ready = false
		out.ReasonCode = "unsupported_mode"
		out.Note = fmt.Sprintf("当前浏览器模式（%s）暂不支持手机端实时接管，建议切换为 Playwright 扩展或 Ego Lite。", cfg.Mode)
		out.Recovery = []string{"open_settings", "open_desktop"}
		return out
	}
}

// EnsureBrowserSession attaches or launches the configured browser session for
// an owner-initiated local or remote (Admin) view request.
func (a *App) EnsureBrowserSession(ctx context.Context, sessionID string) (model.BrowserLiveStatus, error) {
	cfg, err := a.browserCLI(ctx)
	if err != nil {
		return model.BrowserLiveStatus{}, err
	}
	if cfg == nil || !cfg.Enabled {
		return a.BrowserLiveStatus(ctx, sessionID), conflict("Browser control is disabled in settings")
	}
	sessionName := BrowserLiveSessionName(sessionID)
	lock := a.ensureBrowserLiveManager().attachLock(sessionName)
	lock.Lock()
	defer lock.Unlock()

	switch cfg.Mode {
	case "extension", "standalone":
		if findPlaywrightDescriptor(sessionName) != nil {
			return a.BrowserLiveStatus(ctx, sessionID), nil
		}
		var token string
		if cfg.Mode == "extension" {
			token, err = a.browserToken()
			if err != nil || token == "" {
				return a.BrowserLiveStatus(ctx, sessionID), conflict("Playwright extension token is not configured in Browser settings")
			}
		}
		argv, err := browserCommand(cfg.Mode)
		if err != nil {
			return a.BrowserLiveStatus(ctx, sessionID), err
		}
		exe, err := device.Executable(argv[0])
		if err != nil {
			return a.BrowserLiveStatus(ctx, sessionID), conflict(fmt.Sprintf("%s is unavailable on host", argv[0]))
		}
		dirKey := strings.TrimSpace(sessionID)
		if dirKey == "" {
			dirKey = "_remote"
		}
		dir := filepath.Join(a.Store.Dir, "sessions", dirKey, "browser")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return a.BrowserLiveStatus(ctx, sessionID), err
		}
		var args []string
		if cfg.Mode == "extension" {
			args = append(argv[1:], "-s="+sessionName, "attach", "--extension=chrome")
		} else {
			args = append(argv[1:], "-s="+sessionName, "open", "--headed", "--persistent")
		}
		cmd := device.Command(exe, args...)
		cmd.Dir = dir
		if token != "" {
			cmd.Env = append(cmd.Env, playwrightExtensionTokenEnv+"="+token)
		}
		attachCtx, cancel := context.WithTimeout(ctx, browserLiveAttachTimeout)
		defer cancel()
		if _, err := device.OutputCommandPreserveDescendants(attachCtx, cmd); err != nil {
			if cfg.Mode == "extension" {
				return a.BrowserLiveStatus(ctx, sessionID), conflict("无法自动连接 Chrome：请确认 Mac 上已打开 Chrome 并安装启用 Playwright 扩展，且扩展 Token 正确。")
			}
			return a.BrowserLiveStatus(ctx, sessionID), conflict("无法启动独立 Playwright 浏览器，请在宿主机检查浏览器安装。")
		}
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if findPlaywrightDescriptor(sessionName) != nil {
				return a.BrowserLiveStatus(ctx, sessionID), nil
			}
			select {
			case <-ctx.Done():
				return a.BrowserLiveStatus(ctx, sessionID), ctx.Err()
			case <-time.After(150 * time.Millisecond):
			}
		}
		return a.BrowserLiveStatus(ctx, sessionID), conflict("浏览器已启动但未发现可接管会话，请重试。")

	case "ego-lite":
		if _, err := device.Executable("ego-browser"); err != nil {
			return a.BrowserLiveStatus(ctx, sessionID), conflict("未检测到 ego-browser，请先在 Mac 上安装并完成 Ego Lite 首次设置。")
		}
		return a.BrowserLiveStatus(ctx, sessionID), nil

	default:
		return a.BrowserLiveStatus(ctx, sessionID), invalid("Current browser mode does not support live remote control")
	}
}

// ---- Live stream hub & viewer fan-out ----

type BrowserStreamOptions struct {
	SessionID string
	TabID     string
	Ensure    bool
}

type browserLiveFrame struct {
	Seq    uint32
	Width  uint16
	Height uint16
	JPEG   []byte
}

func (f browserLiveFrame) encodeBinary() []byte {
	buf := make([]byte, browserLiveBinaryHeaderSize+len(f.JPEG))
	buf[0] = browserLiveBinaryVersion
	binary.BigEndian.PutUint16(buf[1:3], f.Width)
	binary.BigEndian.PutUint16(buf[3:5], f.Height)
	binary.BigEndian.PutUint32(buf[5:9], f.Seq)
	copy(buf[9:], f.JPEG)
	return buf
}

type browserBridgeMsg struct {
	Type        string                 `json:"type"`
	Backend     string                 `json:"backend,omitempty"`
	SessionName string                 `json:"sessionName,omitempty"`
	Tabs        []model.BrowserTabInfo `json:"tabs,omitempty"`
	ActiveTabID string                 `json:"activeTabId,omitempty"`
	Viewport    *struct {
		Width  int `json:"width"`
		Height int `json:"height"`
	} `json:"viewport,omitempty"`
	Seq     uint32 `json:"seq,omitempty"`
	Width   int    `json:"width,omitempty"`
	Height  int    `json:"height,omitempty"`
	Data    string `json:"data,omitempty"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
	Reason  string `json:"reason,omitempty"`
	ID      string `json:"id,omitempty"`
	URL     string `json:"url,omitempty"`
	Title   string `json:"title,omitempty"`
	Error   string `json:"error,omitempty"`
}

type browserClientCmd struct {
	Type        string   `json:"type"`
	Seq         uint32   `json:"seq,omitempty"`
	Action      string   `json:"action,omitempty"`
	X           float64  `json:"x,omitempty"`
	Y           float64  `json:"y,omitempty"`
	DeltaX      float64  `json:"deltaX,omitempty"`
	DeltaY      float64  `json:"deltaY,omitempty"`
	Button      string   `json:"button,omitempty"`
	ClickCount  int      `json:"clickCount,omitempty"`
	Text        string   `json:"text,omitempty"`
	Key         string   `json:"key,omitempty"`
	Modifiers   []string `json:"modifiers,omitempty"`
	URL         string   `json:"url,omitempty"`
	TabID       string   `json:"tabId,omitempty"`
	MaxWidth    int      `json:"maxWidth,omitempty"`
	MaxHeight   int      `json:"maxHeight,omitempty"`
	JPEGQuality int      `json:"jpegQuality,omitempty"`
	Mode        string   `json:"mode,omitempty"`
}

type browserLiveViewer struct {
	ws         *websocket.Conn
	mode       string // "control" | "observe"
	ctrlCh     chan []byte
	frameWake  chan struct{}
	mu         sync.Mutex
	latest     *browserLiveFrame
	waitingAck bool
	lastSentAt time.Time
	closed     bool
}

func (v *browserLiveViewer) pushCtrl(payload []byte) {
	v.mu.Lock()
	closed := v.closed
	v.mu.Unlock()
	if closed {
		return
	}
	select {
	case v.ctrlCh <- payload:
	default:
	}
}

func (v *browserLiveViewer) pushFrame(frame browserLiveFrame) {
	v.mu.Lock()
	if v.closed {
		v.mu.Unlock()
		return
	}
	v.latest = &frame
	v.mu.Unlock()
	select {
	case v.frameWake <- struct{}{}:
	default:
	}
}

func (v *browserLiveViewer) ack() {
	v.mu.Lock()
	v.waitingAck = false
	hasPending := v.latest != nil
	v.mu.Unlock()
	if hasPending {
		select {
		case v.frameWake <- struct{}{}:
		default:
		}
	}
}

func (v *browserLiveViewer) markClosed() {
	v.mu.Lock()
	v.closed = true
	v.mu.Unlock()
}

type browserLiveHub struct {
	manager     *browserLiveManager
	sessionID   string
	sessionName string
	backend     string

	mu          sync.Mutex
	cmd         *exec.Cmd
	stdin       io.WriteCloser
	writeMu     sync.Mutex
	viewers     map[*browserLiveViewer]struct{}
	idleTimer   *time.Timer
	tabs        []model.BrowserTabInfo
	activeTabID string
	viewportW   int
	viewportH   int
	lastFrame   *browserLiveFrame
	ready       bool
	readyCh     chan struct{}
	closed      bool
	closedCh    chan struct{}
	closeErr    string
	shotsMu     sync.Mutex
	shotsClosed bool
	shots       map[string]chan browserScreenshotResult
	shotCounter atomic.Uint64
}

type browserScreenshotResult struct {
	PNG   []byte
	URL   string
	Title string
	Err   error
}

type browserLiveManager struct {
	app         *App
	mu          sync.Mutex
	hubs        map[string]*browserLiveHub
	attachLocks map[string]*sync.Mutex
	closed      bool
}

func newBrowserLiveManager(a *App) *browserLiveManager {
	return &browserLiveManager{
		app:         a,
		hubs:        map[string]*browserLiveHub{},
		attachLocks: map[string]*sync.Mutex{},
	}
}

func (a *App) currentBrowserLiveManager() *browserLiveManager {
	a.mu.Lock()
	mgr := a.browserLive
	a.mu.Unlock()
	return mgr
}

func (a *App) ensureBrowserLiveManager() *browserLiveManager {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.browserLive == nil {
		a.browserLive = newBrowserLiveManager(a)
	}
	return a.browserLive
}

func (m *browserLiveManager) attachLock(sessionName string) *sync.Mutex {
	m.mu.Lock()
	defer m.mu.Unlock()
	lk, ok := m.attachLocks[sessionName]
	if !ok {
		lk = &sync.Mutex{}
		m.attachLocks[sessionName] = lk
	}
	return lk
}

func (m *browserLiveManager) hasActive(sessionName string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	h, ok := m.hubs[sessionName]
	return ok && h != nil && !h.isClosed()
}

func (m *browserLiveManager) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.closed = true
	hubs := make([]*browserLiveHub, 0, len(m.hubs))
	for _, h := range m.hubs {
		hubs = append(hubs, h)
	}
	m.hubs = map[string]*browserLiveHub{}
	m.mu.Unlock()
	for _, h := range hubs {
		h.stop("shutdown")
	}
}

func (h *browserLiveHub) isClosed() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.closed
}

func (h *browserLiveHub) sendBridge(v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	h.writeMu.Lock()
	defer h.writeMu.Unlock()
	if h.stdin == nil {
		return errors.New("browser bridge is closed")
	}
	_, err = h.stdin.Write(raw)
	return err
}

func (h *browserLiveHub) stop(reason string) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	if reason != "" && h.closeErr == "" {
		h.closeErr = reason
	}
	if h.idleTimer != nil {
		h.idleTimer.Stop()
		h.idleTimer = nil
	}
	cmd := h.cmd
	viewers := make([]*browserLiveViewer, 0, len(h.viewers))
	for v := range h.viewers {
		viewers = append(viewers, v)
	}
	h.viewers = map[*browserLiveViewer]struct{}{}
	close(h.closedCh)
	h.mu.Unlock()

	h.shotsMu.Lock()
	h.shotsClosed = true
	for id, ch := range h.shots {
		ch <- browserScreenshotResult{Err: errors.New("browser stream closed")}
		delete(h.shots, id)
	}
	h.shotsMu.Unlock()

	// Both bridges shut down on EOF. Close the immutable pipe directly so a
	// blocked command writer cannot prevent shutdown or the kill fallback.
	if cmd != nil && cmd.Process != nil {
		time.AfterFunc(1500*time.Millisecond, func() { _ = cmd.Process.Kill() })
	}
	if h.stdin != nil {
		_ = h.stdin.Close()
	}
	for _, v := range viewers {
		v.markClosed()
		_ = v.ws.Close(websocket.StatusGoingAway, reason)
	}

	h.manager.mu.Lock()
	if h.manager.hubs[h.sessionName] == h {
		delete(h.manager.hubs, h.sessionName)
	}
	h.manager.mu.Unlock()
}

func (h *browserLiveHub) addViewer(v *browserLiveViewer) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.idleTimer != nil {
		h.idleTimer.Stop()
		h.idleTimer = nil
	}
	h.viewers[v] = struct{}{}
	return len(h.viewers)
}

func (h *browserLiveHub) removeViewer(v *browserLiveViewer) int {
	v.markClosed()
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.viewers, v)
	count := len(h.viewers)
	if count == 0 && !h.closed {
		if h.idleTimer != nil {
			h.idleTimer.Stop()
		}
		h.idleTimer = time.AfterFunc(browserLiveIdleGrace, func() {
			h.mu.Lock()
			empty := len(h.viewers) == 0 && !h.closed
			h.mu.Unlock()
			if empty {
				h.stop("idle_timeout")
			}
		})
	}
	return count
}

func (h *browserLiveHub) broadcastCtrl(v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		return
	}
	h.mu.Lock()
	viewers := make([]*browserLiveViewer, 0, len(h.viewers))
	for viewer := range h.viewers {
		viewers = append(viewers, viewer)
	}
	h.mu.Unlock()
	for _, viewer := range viewers {
		viewer.pushCtrl(raw)
	}
}

func (h *browserLiveHub) broadcastFrame(frame browserLiveFrame) {
	h.mu.Lock()
	h.lastFrame = &frame
	h.viewportW = int(frame.Width)
	h.viewportH = int(frame.Height)
	viewers := make([]*browserLiveViewer, 0, len(h.viewers))
	for viewer := range h.viewers {
		viewers = append(viewers, viewer)
	}
	h.mu.Unlock()
	for _, viewer := range viewers {
		viewer.pushFrame(frame)
	}
}

func (h *browserLiveHub) readBridgeLoop(stdout io.Reader) {
	defer h.stop("bridge_exited")
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var msg browserBridgeMsg
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			continue
		}
		switch msg.Type {
		case "ready":
			h.mu.Lock()
			if msg.Backend != "" {
				h.backend = msg.Backend
			}
			h.tabs = msg.Tabs
			h.activeTabID = msg.ActiveTabID
			if msg.Viewport != nil {
				h.viewportW = msg.Viewport.Width
				h.viewportH = msg.Viewport.Height
			}
			if !h.ready {
				h.ready = true
				close(h.readyCh)
			}
			h.mu.Unlock()
			h.broadcastCtrl(map[string]any{
				"type":        "ready",
				"backend":     h.backend,
				"sessionName": h.sessionName,
				"tabs":        msg.Tabs,
				"activeTabId": msg.ActiveTabID,
				"viewport":    map[string]int{"width": h.viewportW, "height": h.viewportH},
			})
		case "tabs":
			h.mu.Lock()
			h.tabs = msg.Tabs
			h.activeTabID = msg.ActiveTabID
			h.mu.Unlock()
			h.broadcastCtrl(map[string]any{
				"type":        "tabs",
				"tabs":        msg.Tabs,
				"activeTabId": msg.ActiveTabID,
			})
		case "frame":
			jpegBytes, err := base64.StdEncoding.DecodeString(msg.Data)
			if err != nil || len(jpegBytes) == 0 {
				_ = h.sendBridge(map[string]any{"type": "ack", "seq": msg.Seq})
				continue
			}
			w := msg.Width
			if w <= 0 {
				w = 1280
			}
			if w > 65535 {
				w = 65535
			}
			ht := msg.Height
			if ht <= 0 {
				ht = 800
			}
			if ht > 65535 {
				ht = 65535
			}
			h.broadcastFrame(browserLiveFrame{
				Seq:    msg.Seq,
				Width:  uint16(w),
				Height: uint16(ht),
				JPEG:   jpegBytes,
			})
			// Ack immediately to bridge so bridge always tracks latest frame;
			// per-viewer backpressure is enforced cleanly in each viewer's writer loop.
			_ = h.sendBridge(map[string]any{"type": "ack", "seq": msg.Seq})
		case "screenshot":
			h.shotsMu.Lock()
			ch := h.shots[msg.ID]
			delete(h.shots, msg.ID)
			h.shotsMu.Unlock()
			if ch != nil {
				if msg.Error != "" {
					ch <- browserScreenshotResult{Err: errors.New(msg.Error)}
				} else if pngBytes, err := base64.StdEncoding.DecodeString(msg.Data); err != nil {
					ch <- browserScreenshotResult{Err: err}
				} else {
					ch <- browserScreenshotResult{PNG: pngBytes, URL: msg.URL, Title: msg.Title}
				}
			}
		case "error":
			h.broadcastCtrl(map[string]any{
				"type":    "error",
				"code":    msg.Code,
				"message": msg.Message,
			})
		case "closed":
			h.stop(msg.Reason)
			return
		}
	}
}

func (m *browserLiveManager) writePlaywrightBridgeScript() (string, error) {
	scriptPath := filepath.Join(m.app.Store.Dir, "tools", "browser-live-playwright.cjs")
	if err := secretstore.WritePrivateFileAtomic(scriptPath, browserLivePlaywrightBridge); err != nil {
		return "", err
	}
	return scriptPath, nil
}

func (m *browserLiveManager) startPlaywrightHub(sessionID, sessionName, mode, tabID string, desc playwrightRegistryDescriptor) (*browserLiveHub, error) {
	nodeExe, err := device.Executable("node")
	if err != nil {
		return nil, conflict("Node.js is required on host for live browser streaming")
	}
	scriptPath, err := m.writePlaywrightBridgeScript()
	if err != nil {
		return nil, err
	}
	browserName := desc.Browser.BrowserName
	if browserName == "" {
		browserName = "chromium"
	}
	cmd := device.Command(nodeExe, scriptPath)
	cmd.Env = append(cmd.Env,
		"LEVER_PW_LIB="+desc.PlaywrightLib,
		"LEVER_PW_BROWSER="+browserName,
		"LEVER_PW_ENDPOINT="+desc.targetEndpoint(),
		"LEVER_PW_SESSION="+sessionName,
		"LEVER_PW_TAB_ID="+tabID,
	)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start Playwright live bridge: %w", err)
	}
	hub := &browserLiveHub{
		manager:     m,
		sessionID:   sessionID,
		sessionName: sessionName,
		backend:     mode,
		cmd:         cmd,
		stdin:       stdin,
		viewers:     map[*browserLiveViewer]struct{}{},
		readyCh:     make(chan struct{}),
		closedCh:    make(chan struct{}),
		shots:       map[string]chan browserScreenshotResult{},
	}
	go func() {
		_ = cmd.Wait()
	}()
	go hub.readBridgeLoop(stdout)
	return hub, nil
}

func (m *browserLiveManager) getOrStartHub(ctx context.Context, opts BrowserStreamOptions) (*browserLiveHub, error) {
	sessionName := BrowserLiveSessionName(opts.SessionID)
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, conflict("Host is shutting down")
	}
	if existing := m.hubs[sessionName]; existing != nil && !existing.isClosed() {
		m.mu.Unlock()
		return existing, nil
	}
	m.mu.Unlock()

	cfg, err := m.app.browserCLI(ctx)
	if err != nil {
		return nil, err
	}
	if cfg == nil || !cfg.Enabled {
		return nil, conflict("Browser control is disabled in settings")
	}

	switch cfg.Mode {
	case "extension", "standalone":
		desc := findPlaywrightDescriptor(sessionName)
		if desc == nil && opts.Ensure {
			if _, err := m.app.EnsureBrowserSession(ctx, opts.SessionID); err != nil {
				return nil, err
			}
			desc = findPlaywrightDescriptor(sessionName)
		}
		if desc == nil {
			return nil, conflict("Browser session is not connected yet")
		}
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return nil, conflict("Host is shutting down")
		}
		if existing := m.hubs[sessionName]; existing != nil && !existing.isClosed() {
			m.mu.Unlock()
			return existing, nil
		}
		hub, err := m.startPlaywrightHub(opts.SessionID, sessionName, cfg.Mode, opts.TabID, *desc)
		if err != nil {
			m.mu.Unlock()
			return nil, err
		}
		m.hubs[sessionName] = hub
		m.mu.Unlock()
		return hub, nil

	case "ego-lite":
		return m.startOrReuseEgoHub(ctx, opts, sessionName)

	default:
		return nil, invalid("Current browser mode does not support live remote control")
	}
}

func (h *browserLiveHub) captureScreenshot(ctx context.Context) (browserScreenshotResult, error) {
	id := fmt.Sprintf("shot-%d", h.shotCounter.Add(1))
	ch := make(chan browserScreenshotResult, 1)
	h.shotsMu.Lock()
	if h.shotsClosed {
		h.shotsMu.Unlock()
		return browserScreenshotResult{}, conflict("Browser stream closed")
	}
	h.shots[id] = ch
	h.shotsMu.Unlock()

	if err := h.sendBridge(map[string]any{"type": "screenshot", "id": id}); err != nil {
		h.shotsMu.Lock()
		delete(h.shots, id)
		h.shotsMu.Unlock()
		return browserScreenshotResult{}, err
	}
	select {
	case res := <-ch:
		return res, res.Err
	case <-ctx.Done():
		h.shotsMu.Lock()
		delete(h.shots, id)
		h.shotsMu.Unlock()
		return browserScreenshotResult{}, ctx.Err()
	case <-time.After(12 * time.Second):
		h.shotsMu.Lock()
		delete(h.shots, id)
		h.shotsMu.Unlock()
		return browserScreenshotResult{}, conflict("Screenshot timed out")
	}
}

// CaptureBrowserScreenshot captures a PNG screenshot of the active tab in the
// given browser session for attaching into chat.
func (a *App) CaptureBrowserScreenshot(ctx context.Context, sessionID string) ([]byte, error) {
	mgr := a.ensureBrowserLiveManager()
	hub, err := mgr.getOrStartHub(ctx, BrowserStreamOptions{SessionID: sessionID, Ensure: false})
	if err != nil {
		return nil, err
	}
	// Always arm idle teardown on exit if no viewers are watching so cold-start
	// timeouts or screenshot errors never leak the bridge subprocess.
	defer func() {
		hub.mu.Lock()
		if len(hub.viewers) == 0 && hub.idleTimer == nil && !hub.closed {
			hub.idleTimer = time.AfterFunc(browserLiveIdleGrace, func() {
				hub.mu.Lock()
				empty := len(hub.viewers) == 0 && !hub.closed
				hub.mu.Unlock()
				if empty {
					hub.stop("idle_timeout")
				}
			})
		}
		hub.mu.Unlock()
	}()
	// Hold a temporary idle guard while capturing if no viewers exist.
	select {
	case <-hub.readyCh:
	case <-hub.closedCh:
		return nil, conflict("Browser bridge closed before ready")
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(12 * time.Second):
		return nil, conflict("Timed out waiting for browser bridge")
	}
	res, err := hub.captureScreenshot(ctx)
	if err != nil {
		return nil, err
	}
	return res.PNG, nil
}

// ServeBrowserLiveStream upgrades a WebSocket into a live interactive browser
// session with Binary JPEG frames, ack backpressure, and remote input events.
func (a *App) ServeBrowserLiveStream(ctx context.Context, ws *websocket.Conn, opts BrowserStreamOptions) error {
	ws.SetReadLimit(256 << 10)
	sendErr := func(code, message string, recovery []string) {
		raw, _ := json.Marshal(map[string]any{
			"type":     "error",
			"code":     code,
			"message":  message,
			"recovery": recovery,
		})
		writeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = ws.Write(writeCtx, websocket.MessageText, raw)
	}

	mgr := a.ensureBrowserLiveManager()
	hub, err := mgr.getOrStartHub(ctx, opts)
	if err != nil {
		status := a.BrowserLiveStatus(ctx, opts.SessionID)
		code := status.ReasonCode
		if code == "" {
			code = "connect_failed"
		}
		sendErr(code, err.Error(), status.Recovery)
		return err
	}

	viewer := &browserLiveViewer{
		ws:        ws,
		mode:      "control",
		ctrlCh:    make(chan []byte, 32),
		frameWake: make(chan struct{}, 1),
	}
	viewerCount := hub.addViewer(viewer)
	defer func() {
		remaining := hub.removeViewer(viewer)
		hub.broadcastCtrl(map[string]any{
			"type":        "state",
			"viewerCount": remaining,
			"agentBusy":   a.isSessionExecutionActive(opts.SessionID),
		})
	}()

	select {
	case <-hub.readyCh:
	case <-hub.closedCh:
		sendErr("bridge_closed", "浏览器实时连接已断开，请重试。", []string{"retry", "open_desktop"})
		return errors.New("browser bridge closed")
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(15 * time.Second):
		sendErr("timeout", "等待浏览器画面超时，请确认浏览器已打开并重试。", []string{"retry", "open_desktop"})
		return errors.New("browser bridge ready timeout")
	}

	hub.mu.Lock()
	initialReady, _ := json.Marshal(map[string]any{
		"type":        "ready",
		"backend":     hub.backend,
		"sessionName": hub.sessionName,
		"tabs":        hub.tabs,
		"activeTabId": hub.activeTabID,
		"viewport":    map[string]int{"width": hub.viewportW, "height": hub.viewportH},
		"viewerCount": viewerCount,
		"agentBusy":   a.isSessionExecutionActive(opts.SessionID),
	})
	lastFrame := hub.lastFrame
	hub.mu.Unlock()
	viewer.pushCtrl(initialReady)
	if lastFrame != nil {
		viewer.pushFrame(*lastFrame)
	}

	streamCtx, cancelStream := context.WithCancel(ctx)
	defer cancelStream()

	// Periodically report whether the conversation's Agent is actively executing.
	go func() {
		lastBusy := a.isSessionExecutionActive(opts.SessionID)
		ticker := time.NewTicker(1200 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-streamCtx.Done():
				return
			case <-hub.closedCh:
				cancelStream()
				return
			case <-ticker.C:
				busy := a.isSessionExecutionActive(opts.SessionID)
				if busy != lastBusy {
					lastBusy = busy
					hub.mu.Lock()
					vc := len(hub.viewers)
					hub.mu.Unlock()
					raw, _ := json.Marshal(map[string]any{
						"type":        "state",
						"viewerCount": vc,
						"agentBusy":   busy,
					})
					viewer.pushCtrl(raw)
				}
			}
		}
	}()

	// Dedicated writer loop handles both JSON control frames and ack-paced Binary JPEG frames.
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		ackWatchdog := time.NewTicker(500 * time.Millisecond)
		defer ackWatchdog.Stop()

		flushFrame := func() bool {
			viewer.mu.Lock()
			if viewer.closed || viewer.latest == nil {
				viewer.mu.Unlock()
				return true
			}
			if viewer.waitingAck && time.Since(viewer.lastSentAt) < browserLiveFrameAckTimeout {
				viewer.mu.Unlock()
				return true
			}
			frame := *viewer.latest
			viewer.latest = nil
			viewer.waitingAck = true
			viewer.lastSentAt = time.Now()
			viewer.mu.Unlock()

			wctx, wcancel := context.WithTimeout(streamCtx, 5*time.Second)
			err := ws.Write(wctx, websocket.MessageBinary, frame.encodeBinary())
			wcancel()
			if err != nil {
				cancelStream()
				return false
			}
			return true
		}

		for {
			select {
			case <-streamCtx.Done():
				return
			case <-hub.closedCh:
				return
			case payload := <-viewer.ctrlCh:
				wctx, wcancel := context.WithTimeout(streamCtx, 5*time.Second)
				err := ws.Write(wctx, websocket.MessageText, payload)
				wcancel()
				if err != nil {
					cancelStream()
					return
				}
			case <-viewer.frameWake:
				if !flushFrame() {
					return
				}
			case <-ackWatchdog.C:
				if !flushFrame() {
					return
				}
			}
		}
	}()

	// Reader loop dispatches client acks and remote control commands to the bridge.
	for {
		msgType, data, err := ws.Read(streamCtx)
		if err != nil {
			cancelStream()
			<-writerDone
			return nil
		}
		if msgType != websocket.MessageText {
			continue
		}
		var cmd browserClientCmd
		if err := json.Unmarshal(data, &cmd); err != nil {
			continue
		}
		switch cmd.Type {
		case "ack":
			viewer.ack()
		case "mode":
			if cmd.Mode == "observe" || cmd.Mode == "control" {
				viewer.mu.Lock()
				viewer.mode = cmd.Mode
				viewer.mu.Unlock()
			}
		case "quality":
			_ = hub.sendBridge(map[string]any{
				"type":        "quality",
				"maxWidth":    cmd.MaxWidth,
				"maxHeight":   cmd.MaxHeight,
				"jpegQuality": cmd.JPEGQuality,
			})
		case "mouse", "wheel", "insertText", "key", "nav", "tab":
			viewer.mu.Lock()
			observeOnly := viewer.mode == "observe"
			viewer.mu.Unlock()
			if observeOnly {
				continue
			}
			_ = hub.sendBridge(cmd)
		}
	}
}
