package app

import (
	"context"
	_ "embed"
	"fmt"
	"io"
	"path/filepath"

	"lever/internal/device"
	"lever/internal/secretstore"
)

//go:embed browser_live_ego.cjs
var browserLiveEgoBridge []byte

func (m *browserLiveManager) writeEgoBridgeScript() (string, error) {
	scriptPath := filepath.Join(m.app.Store.Dir, "tools", "browser-live-ego.cjs")
	if err := secretstore.WritePrivateFileAtomic(scriptPath, browserLiveEgoBridge); err != nil {
		return "", err
	}
	return scriptPath, nil
}

func (m *browserLiveManager) startOrReuseEgoHub(ctx context.Context, opts BrowserStreamOptions, sessionName string) (*browserLiveHub, error) {
	egoExe, err := device.Executable("ego-browser")
	if err != nil {
		return nil, conflict("未检测到 ego-browser，请先在 Mac 上安装并完成 Ego Lite 首次设置。")
	}
	scriptPath, err := m.writeEgoBridgeScript()
	if err != nil {
		return nil, err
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
	cmd := device.Command(egoExe, "nodejs", scriptPath)
	cmd.Env = append(cmd.Env,
		"LEVER_EGO_SPACE="+sessionName,
		"LEVER_EGO_TAB_ID="+opts.TabID,
	)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		m.mu.Unlock()
		return nil, fmt.Errorf("start Ego Lite live bridge: %w", err)
	}
	hub := &browserLiveHub{
		manager:     m,
		sessionID:   opts.SessionID,
		sessionName: sessionName,
		backend:     "ego-lite",
		cmd:         cmd,
		stdin:       stdin,
		viewers:     map[*browserLiveViewer]struct{}{},
		readyCh:     make(chan struct{}),
		closedCh:    make(chan struct{}),
		shots:       map[string]chan browserScreenshotResult{},
	}
	m.hubs[sessionName] = hub
	m.mu.Unlock()

	go func() {
		_ = cmd.Wait()
	}()
	go hub.readBridgeLoop(stdout)
	return hub, nil
}
