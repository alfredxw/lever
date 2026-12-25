package desktophelper

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"

	"lever/internal/host"
	"lever/internal/sqlitedb"
)

// AttachConfig configures the crash-safe desktop lease sidecar process.
type AttachConfig struct {
	DataDir      string
	Listen       string
	DevOrigin    string
	FreshBackend bool
	TrayMonitor  bool
	TrayMode     string
	TrayDark     bool
	TrayZh       bool
}

type attachMessage struct {
	Type         string             `json:"type"`
	URL          string             `json:"url,omitempty"`
	PairURL      string             `json:"pairUrl,omitempty"`
	Version      string             `json:"version,omitempty"`
	DataDir      string             `json:"dataDir,omitempty"`
	Error        string             `json:"error,omitempty"`
	Summary      *TrayStatusSummary `json:"summary,omitempty"`
	IconPNG      string             `json:"iconPng,omitempty"`
	IconLightPNG string             `json:"iconLightPng,omitempty"`
	IconDarkPNG  string             `json:"iconDarkPng,omitempty"`
	IconTemplate bool               `json:"iconTemplate,omitempty"`
	Title        string             `json:"title,omitempty"`
	Tooltip      string             `json:"tooltip,omitempty"`
	Notice       *TrayNotice        `json:"notice,omitempty"`
	Step         int                `json:"step,omitempty"`
	Total        int                `json:"total,omitempty"`
	Name         string             `json:"name,omitempty"`
}

type attachCommand struct {
	Type          string  `json:"type"`
	Mode          *string `json:"mode,omitempty"`
	Dark          *bool   `json:"dark,omitempty"`
	Zh            *bool   `json:"zh,omitempty"`
	KeepAwakeMode *string `json:"keepAwakeMode,omitempty"`
}

// RunAttach attaches to (or launches) the detached local Lever backend, writes a
// "ready" NDJSON record to stdout, optionally streams tray summary/icon/notice
// updates, and keeps the backend lease open until ctx cancels or stdin closes.
func RunAttach(ctx context.Context, cfg AttachConfig, stdin io.Reader, stdout io.Writer) error {
	var writeMu sync.Mutex
	enc := json.NewEncoder(stdout)
	emit := func(msg attachMessage) {
		writeMu.Lock()
		_ = enc.Encode(msg)
		writeMu.Unlock()
	}

	absDir, err := filepath.Abs(cfg.DataDir)
	if err != nil {
		absDir = cfg.DataDir
	}

	backend, err := host.ConnectDesktopWithProgress(absDir, cfg.Listen, cfg.DevOrigin, cfg.FreshBackend, func(p sqlitedb.MigrationProgress) {
		emit(attachMessage{
			Type:  "migrating",
			Step:  p.Step,
			Total: p.Total,
			Name:  p.Name,
		})
	})
	if err != nil {
		emit(attachMessage{Type: "error", Error: err.Error()})
		return err
	}
	defer backend.Close()

	var (
		stateMu          sync.Mutex
		emitTrayMu       sync.Mutex
		mode             = cfg.TrayMode
		dark             = cfg.TrayDark
		zh               = cfg.TrayZh
		summary          = DefaultTraySummary()
		iconCached       bool
		cachedVisual     TrayIconVisual
		cachedDark       bool
		cachedIconPNG    string
		cachedLightPNG   string
		cachedDarkPNG    string
		cachedIconTmpl   bool
		lastSentIconKey  string
	)
	if mode == "" {
		mode = TrayStatusTextIcon
	}

	renderCachedIcons := func(visual TrayIconVisual, curDark bool) (string, string, string, bool) {
		stateMu.Lock()
		if iconCached && cachedVisual == visual && (visual == TrayIconIdle && runtime.GOOS == "darwin" || cachedDark == curDark) {
			p, l, d, tmpl := cachedIconPNG, cachedLightPNG, cachedDarkPNG, cachedIconTmpl
			stateMu.Unlock()
			return p, l, d, tmpl
		}
		stateMu.Unlock()

		var primaryB64, lightB64, darkB64 string
		var tmpl bool
		if visual != TrayIconIdle && runtime.GOOS == "darwin" {
			var lightBytes, darkBytes []byte
			lightBytes, tmpl = RenderTrayIconPNG(visual, false)
			darkBytes, _ = RenderTrayIconPNG(visual, true)
			lightB64 = base64.StdEncoding.EncodeToString(lightBytes)
			darkB64 = base64.StdEncoding.EncodeToString(darkBytes)
			primaryB64 = lightB64
			if curDark {
				primaryB64 = darkB64
			}
		} else {
			var pngBytes []byte
			pngBytes, tmpl = RenderTrayIconPNG(visual, curDark)
			primaryB64 = base64.StdEncoding.EncodeToString(pngBytes)
		}

		stateMu.Lock()
		iconCached = true
		cachedVisual = visual
		cachedDark = curDark
		cachedIconPNG = primaryB64
		cachedLightPNG = lightB64
		cachedDarkPNG = darkB64
		cachedIconTmpl = tmpl
		stateMu.Unlock()
		return primaryB64, lightB64, darkB64, tmpl
	}

	buildTrayPayload := func(s TrayStatusSummary, curMode string, curDark, curZh bool) (string, string, string, bool, string, string) {
		primaryB64, lightB64, darkB64, tmpl := renderCachedIcons(TrayVisualForSummary(s), curDark)
		return primaryB64, lightB64, darkB64, tmpl, FormatTrayTitle(curMode, s), FormatTrayTooltip(s, curZh)
	}

	iconKey := func(visual TrayIconVisual, curDark bool) string {
		darkKey := "0"
		if curDark {
			darkKey = "1"
		}
		if visual == TrayIconIdle && runtime.GOOS == "darwin" {
			darkKey = "t"
		}
		return strconv.Itoa(int(visual)) + ":" + darkKey
	}

	initialVisual := TrayVisualForSummary(summary)
	iconPNG, iconLightPNG, iconDarkPNG, iconTmpl, title, tooltip := buildTrayPayload(summary, mode, dark, zh)
	lastSentIconKey = iconKey(initialVisual, dark)
	initialSummary := summary
	emit(attachMessage{
		Type:         "ready",
		URL:          backend.URL,
		PairURL:      backend.PairURL,
		Version:      backend.Version,
		DataDir:      absDir,
		Summary:      &initialSummary,
		IconPNG:      iconPNG,
		IconLightPNG: iconLightPNG,
		IconDarkPNG:  iconDarkPNG,
		IconTemplate: iconTmpl,
		Title:        title,
		Tooltip:      tooltip,
	})

	emitTray := func() {
		emitTrayMu.Lock()
		defer emitTrayMu.Unlock()
		stateMu.Lock()
		s, curMode, curDark, curZh := summary, mode, dark, zh
		nextKey := iconKey(TrayVisualForSummary(s), curDark)
		sendIcon := nextKey != lastSentIconKey
		if sendIcon {
			lastSentIconKey = nextKey
		}
		stateMu.Unlock()
		cp := s
		msg := attachMessage{
			Type:    "tray",
			Summary: &cp,
			Title:   FormatTrayTitle(curMode, s),
			Tooltip: FormatTrayTooltip(s, curZh),
		}
		if sendIcon {
			pngB64, lightB64, darkB64, tmpl := renderCachedIcons(TrayVisualForSummary(s), curDark)
			msg.IconPNG = pngB64
			msg.IconLightPNG = lightB64
			msg.IconDarkPNG = darkB64
			msg.IconTemplate = tmpl
		}
		emit(msg)
	}

	var monitor *TrayMonitor
	if cfg.TrayMonitor {
		monitor = NewTrayMonitor(
			backend.URL,
			backend.PairURL,
			mode,
			func(next TrayStatusSummary) {
				stateMu.Lock()
				summary = next
				stateMu.Unlock()
				emitTray()
			},
			func(notice TrayNotice) {
				cp := notice
				emit(attachMessage{Type: "notice", Notice: &cp})
			},
		)
		monitor.Start()
		defer monitor.Stop()
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		scanner := bufio.NewScanner(stdin)
		scanner.Buffer(make([]byte, 4096), 64*1024)
		for scanner.Scan() {
			var cmd attachCommand
			if err := json.Unmarshal(scanner.Bytes(), &cmd); err != nil {
				continue
			}
			switch cmd.Type {
			case "config":
				changed := false
				newMode := ""
				stateMu.Lock()
				if cmd.Mode != nil && *cmd.Mode != mode {
					mode = *cmd.Mode
					newMode = mode
					changed = true
				}
				if cmd.Dark != nil && *cmd.Dark != dark {
					dark = *cmd.Dark
					changed = true
				}
				if cmd.Zh != nil && *cmd.Zh != zh {
					zh = *cmd.Zh
					changed = true
				}
				stateMu.Unlock()
				if newMode != "" && monitor != nil {
					monitor.SetMode(newMode)
				}
				if cmd.KeepAwakeMode != nil && monitor != nil {
					go monitor.SetKeepAwakeMode(*cmd.KeepAwakeMode)
				}
				if changed {
					emitTray()
				}
			case "quit":
				return
			}
		}
	}()

	select {
	case <-ctx.Done():
	case <-done:
	}
	return nil
}
