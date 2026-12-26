package app

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"lever/internal/device"
	"lever/internal/model"
)

func TestBrowserLiveStreamEndToEndWithMockPlaywright(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX mock fixture")
	}
	if _, err := device.Executable("node"); err != nil {
		t.Skip("Node.js unavailable")
	}
	ctx := t.Context()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Shutdown() })

	home := t.TempDir()
	t.Setenv("HOME", home)
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "playwright-cli"), []byte("#!/bin/sh\necho --extension\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SetBrowserCLI(ctx, model.BrowserCLI{
		Enabled: true, Mode: "extension", AgentScope: model.AgentScopeAll,
	}); err != nil {
		t.Fatal(err)
	}

	// Create a mock playwright-core module that verifies screencast, input,
	// insertText, navigation, screenshot, and non-destructive disconnect.
	mockLibDir := t.TempDir()
	actionLog := filepath.Join(t.TempDir(), "actions.log")
	mockModule := `
const fs = require("node:fs");
const EventEmitter = require("node:events");
const logPath = ` + mustBrowserTestJSON(actionLog) + `;
function log(entry) { fs.appendFileSync(logPath, JSON.stringify(entry) + "\n"); }

class MockPage extends EventEmitter {
  constructor(url, title) {
    super();
    this._url = url;
    this._title = title;
    this._closed = false;
    this._onFrame = null;
    this.screencast = {
      start: async (opts) => {
        this._onFrame = opts.onFrame;
        log({ op: "screencast.start", quality: opts.quality });
        setTimeout(() => {
          if (this._onFrame) {
            this._onFrame({
              data: Buffer.from([0xff, 0xd8, 0xff, 0xd9]),
              viewportWidth: 1024,
              viewportHeight: 768,
            });
          }
        }, 20);
      },
      stop: async () => {
        this._onFrame = null;
        log({ op: "screencast.stop" });
      },
    };
    this.mouse = {
      click: async (x, y, opts) => log({ op: "click", x, y, opts }),
      dblclick: async (x, y, opts) => log({ op: "dblclick", x, y, opts }),
      move: async (x, y) => log({ op: "move", x, y }),
      down: async (opts) => log({ op: "down", opts }),
      up: async (opts) => log({ op: "up", opts }),
      wheel: async (dx, dy) => log({ op: "wheel", dx, dy }),
    };
    this.keyboard = {
      insertText: async (text) => log({ op: "insertText", text }),
      press: async (key) => log({ op: "press", key }),
      down: async (key) => log({ op: "keydown", key }),
      up: async (key) => log({ op: "keyup", key }),
    };
  }
  isClosed() { return this._closed; }
  url() { return this._url; }
  async title() { return this._title; }
  viewportSize() { return { width: 1024, height: 768 }; }
  mainFrame() { return {}; }
  async bringToFront() {}
  async goto(u) { this._url = u; this._title = "Navigated"; log({ op: "goto", url: u }); }
  async goBack() { log({ op: "back" }); }
  async goForward() { log({ op: "forward" }); }
  async reload() { log({ op: "reload" }); }
  async screenshot() { return Buffer.from([0x89, 0x50, 0x4e, 0x47]); }
  async close() { this._closed = true; this.emit("close"); }
}

module.exports = {
  chromium: {
    connect: async (endpoint) => {
      log({ op: "connect", endpoint });
      const page = new MockPage("https://example.com/login", "Sign In");
      const ctx = new EventEmitter();
      ctx.pages = () => [page];
      ctx.newPage = async () => new MockPage("about:blank", "New Tab");
      const browser = new EventEmitter();
      browser.contexts = () => [ctx];
      browser.close = async () => { log({ op: "browser.close" }); };
      return browser;
    },
  },
};
`
	if err := os.WriteFile(filepath.Join(mockLibDir, "index.js"), []byte(mockModule), 0o600); err != nil {
		t.Fatal(err)
	}

	regDir := t.TempDir()
	t.Setenv("PWTEST_SERVER_REGISTRY", regDir)
	desc := map[string]any{
		"playwrightVersion": "1.66.0",
		"playwrightLib":     mockLibDir,
		"title":             BrowserLiveSessionName("sess-e2e"),
		"endpoint":          "ws://127.0.0.1:9999/mock",
		"browser":           map[string]any{"guid": "browser@mock", "browserName": "chromium"},
	}
	rawDesc, _ := json.Marshal(desc)
	if err := os.WriteFile(filepath.Join(regDir, "browser@mock"), rawDesc, 0o600); err != nil {
		t.Fatal(err)
	}

	// Serve live stream over a test HTTP/WS server.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer ws.CloseNow()
		_ = a.ServeBrowserLiveStream(r.Context(), ws, BrowserStreamOptions{SessionID: "sess-e2e"})
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(dialCtx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial browser stream: %v", err)
	}
	defer ws.CloseNow()

	// Expect ready JSON frame and binary JPEG frame.
	gotReady := false
	gotFrame := false
	for !gotReady || !gotFrame {
		mt, data, err := ws.Read(dialCtx)
		if err != nil {
			t.Fatalf("read ws: %v", err)
		}
		if mt == websocket.MessageText {
			var msg map[string]any
			if err := json.Unmarshal(data, &msg); err != nil {
				t.Fatal(err)
			}
			if msg["type"] == "ready" {
				gotReady = true
				if msg["backend"] != "extension" && msg["backend"] != "playwright" {
					t.Fatalf("unexpected backend: %v", msg["backend"])
				}
			}
		} else if mt == websocket.MessageBinary {
			if len(data) <= browserLiveBinaryHeaderSize || data[0] != browserLiveBinaryVersion {
				t.Fatalf("invalid binary header: %x", data)
			}
			w := binary.BigEndian.Uint16(data[1:3])
			h := binary.BigEndian.Uint16(data[3:5])
			seq := binary.BigEndian.Uint32(data[5:9])
			if w != 1024 || h != 768 || seq == 0 {
				t.Fatalf("unexpected binary frame metadata: w=%d h=%d seq=%d", w, h, seq)
			}
			gotFrame = true
			_ = ws.Write(dialCtx, websocket.MessageText, []byte(`{"type":"ack","seq":1}`))
		}
	}

	// Send click, CJK insertText, and URL navigation commands.
	for _, cmd := range []string{
		`{"type":"mouse","action":"click","x":120,"y":240,"button":"left"}`,
		`{"type":"insertText","text":"中文测试密码"}`,
		`{"type":"nav","action":"goto","url":"https://internal.example.com/dashboard"}`,
	} {
		if err := ws.Write(dialCtx, websocket.MessageText, []byte(cmd)); err != nil {
			t.Fatalf("send cmd %s: %v", cmd, err)
		}
	}

	// Capture PNG screenshot via App API while stream hub is active.
	png, err := a.CaptureBrowserScreenshot(dialCtx, "sess-e2e")
	if err != nil || len(png) < 4 || png[0] != 0x89 || png[1] != 0x50 {
		t.Fatalf("unexpected screenshot: len=%d err=%v", len(png), err)
	}

	// Wait for all viewer commands to reach the bridge before disconnecting,
	// since close intentionally tears down the bridge without draining queued input.
	waitUntil(t, 5*time.Second, func() bool {
		raw, _ := os.ReadFile(actionLog)
		text := string(raw)
		return strings.Contains(text, `"op":"click"`) &&
			strings.Contains(text, `"text":"中文测试密码"`) &&
			strings.Contains(text, `"url":"https://internal.example.com/dashboard"`)
	}, "bridge actions persisted")

	// Close viewer and stop manager; wait for graceful screencast stop and
	// verify mock browser.close() was NEVER invoked.
	_ = ws.Close(websocket.StatusNormalClosure, "done")
	a.browserLive.Close()

	waitUntil(t, 5*time.Second, func() bool {
		raw, _ := os.ReadFile(actionLog)
		return strings.Contains(string(raw), `"op":"screencast.stop"`)
	}, "bridge screencast stopped")

	rawLog, err := os.ReadFile(actionLog)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawLog), `"op":"browser.close"`) {
		t.Fatalf("bridge must never close the user's browser on disconnect: %s", rawLog)
	}
}

func mustBrowserTestJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
