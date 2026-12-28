package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"lever/internal/model"
	"lever/internal/store"
)

const (
	guardrailSettingsKey      = "guardrail_settings"
	guardrailLoopHistoryCap   = 48
	guardrailLoopPendingCap   = 128
	guardrailLoopErrorMin     = 6
	guardrailLoopRepeatMin    = 8
	guardrailLoopCycleMin      = 4
	guardrailMaxToolLabelRune  = 64
	guardrailIntentionalWaitMin = 5 * time.Second
)

var defaultGuardrailSettings = model.GuardrailSettings{
	Enabled: true,
}

type guardrailConfig struct {
	stallTimeout   time.Duration
	sleepTolerance time.Duration
	tickInterval   time.Duration
	loopMaxGap     time.Duration
}

var (
	guardrailConfigMu sync.RWMutex
	activeGuardrail   = guardrailConfig{
		stallTimeout:   15 * time.Minute,
		sleepTolerance: 10 * time.Second,
		tickInterval:   time.Second,
		loopMaxGap:     30 * time.Second,
	}
)

func currentGuardrailConfig() guardrailConfig {
	guardrailConfigMu.RLock()
	cfg := activeGuardrail
	guardrailConfigMu.RUnlock()
	return cfg
}

func guardrailSettings(ctx context.Context, q store.Queryer) (model.GuardrailSettings, error) {
	var raw string
	err := q.QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", guardrailSettingsKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return defaultGuardrailSettings, nil
	}
	if err != nil {
		return defaultGuardrailSettings, err
	}
	var parsed model.GuardrailSettings
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return defaultGuardrailSettings, nil
	}
	return parsed, nil
}

func (a *App) GuardrailSettings(ctx context.Context) (model.GuardrailSettings, error) {
	return guardrailSettings(ctx, a.Store.DB)
}

func (a *App) SaveGuardrailSettings(ctx context.Context, input model.GuardrailSettings) (model.GuardrailSettings, error) {
	stored := model.GuardrailSettings{Enabled: input.Enabled}
	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO settings(key,value) VALUES(?,?)
ON CONFLICT(key) DO UPDATE SET value=excluded.value`, guardrailSettingsKey, store.JSON(stored)); err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "guardrail-settings"})
	})
	return stored, err
}

type guardrailToolCall struct {
	id       string
	tool     string
	input    [32]byte
	result   [32]byte
	hasInput bool
	waitTool bool
	failed   bool
	ready    bool
	at       time.Time
	resultAt time.Time
}

// runGuardrail tracks in-memory inactivity and tight repetitive tool loops for
// a single execution. Callers hold execution.mu.
type runGuardrail struct {
	enabled        bool
	cfg            guardrailConfig
	lastProgressAt time.Time
	lastTickAt     time.Time
	idleExempt     bool
	pending        []guardrailToolCall
	history        []guardrailToolCall
	tripped        *model.RunGuardrail
}

func newRunGuardrail(enabled bool, cfg guardrailConfig, startedAt time.Time) runGuardrail {
	return runGuardrail{
		enabled:        enabled,
		cfg:            cfg,
		lastProgressAt: startedAt,
		lastTickAt:     startedAt,
	}
}

func (g *runGuardrail) resetLoop() {
	g.pending = nil
	g.history = nil
}

func (g *runGuardrail) noteActivity(at time.Time) {
	g.lastProgressAt = at
}

func (g *runGuardrail) setIdleExempt(exempt bool, at time.Time) {
	g.idleExempt = exempt
	g.lastProgressAt = at
}

func (g *runGuardrail) observeItem(item model.Item, rawInput string, prevTerminal bool, at time.Time) *model.RunGuardrail {
	g.lastProgressAt = at
	if !g.enabled || g.tripped != nil {
		return nil
	}
	if item.Kind == "user" {
		g.resetLoop()
		return nil
	}
	if item.Kind != "tool" || item.ID == "" || prevTerminal {
		return nil
	}

	idx := -1
	for i := range g.pending {
		if g.pending[i].id == item.ID {
			idx = i
			break
		}
	}
	if idx < 0 {
		if len(g.pending) >= guardrailLoopPendingCap {
			g.resetLoop()
		}
		g.pending = append(g.pending, guardrailToolCall{
			id:   item.ID,
			tool: safeGuardrailToolLabel(item),
			at:   at,
		})
		idx = len(g.pending) - 1
	} else if g.pending[idx].tool == "" {
		g.pending[idx].tool = safeGuardrailToolLabel(item)
	}
	if trimmed := strings.TrimSpace(rawInput); trimmed != "" {
		g.pending[idx].input = guardrailInputHash(item.Title, string(item.ToolAction), trimmed)
		g.pending[idx].hasInput = true
		g.pending[idx].waitTool = isGuardrailWaitTool(item.Title, string(item.ToolAction), trimmed)
	}

	if item.Status != "completed" && item.Status != "failed" {
		return nil
	}
	g.pending[idx].failed = item.Status == "failed" || (item.ExitCode != nil && *item.ExitCode != 0)
	g.pending[idx].result = guardrailResultHash(item.Status, item.ExitCode, item.Text)
	g.pending[idx].resultAt = at
	g.pending[idx].ready = true

	for len(g.pending) > 0 && g.pending[0].ready {
		c := g.pending[0]
		g.pending = g.pending[1:]
		if tripped := g.addCompleted(c, at); tripped != nil {
			g.tripped = tripped
			return tripped
		}
	}
	return nil
}

func (g *runGuardrail) addCompleted(c guardrailToolCall, at time.Time) *model.RunGuardrail {
	if !c.hasInput {
		g.history = nil
		return nil
	}
	if !c.failed && c.waitTool && c.resultAt.Sub(c.at) >= guardrailIntentionalWaitMin {
		g.history = nil
		return nil
	}
	if len(g.history) > 0 && g.cfg.loopMaxGap > 0 {
		last := g.history[len(g.history)-1]
		callGap := c.at.Sub(last.at)
		resultGap := c.resultAt.Sub(last.resultAt)
		if callGap < 0 || callGap >= g.cfg.loopMaxGap || resultGap >= g.cfg.loopMaxGap || resultGap <= -g.cfg.loopMaxGap {
			g.history = nil
		}
	}
	g.history = append(g.history, c)
	if len(g.history) > guardrailLoopHistoryCap {
		copy(g.history, g.history[len(g.history)-guardrailLoopHistoryCap:])
		g.history = g.history[:guardrailLoopHistoryCap]
	}

	n := len(g.history)
	for period := 1; period <= 3; period++ {
		count := 0
		for i := n - 1; i >= 0; i-- {
			ref := g.history[n-1-(n-1-i)%period]
			if !sameGuardrailCall(g.history[i], ref) {
				break
			}
			count++
		}
		if period == 1 {
			if c.failed && count >= guardrailLoopErrorMin {
				return &model.RunGuardrail{
					Kind:        "loop",
					Tool:        c.tool,
					Count:       count,
					Period:      1,
					Failed:      true,
					TriggeredAt: at.UTC().Format(time.RFC3339Nano),
				}
			}
			if !c.failed && count >= guardrailLoopRepeatMin {
				return &model.RunGuardrail{
					Kind:        "loop",
					Tool:        c.tool,
					Count:       count,
					Period:      1,
					TriggeredAt: at.UTC().Format(time.RFC3339Nano),
				}
			}
			continue
		}
		if count >= period*guardrailLoopCycleMin {
			allFailed := true
			for i := n - period; i < n; i++ {
				if !g.history[i].failed {
					allFailed = false
					break
				}
			}
			return &model.RunGuardrail{
				Kind:        "loop",
				Tool:        g.history[n-count].tool,
				Count:       count / period,
				Period:      period,
				Failed:      allFailed,
				TriggeredAt: at.UTC().Format(time.RFC3339Nano),
			}
		}
	}
	return nil
}

func (g *runGuardrail) tick(at time.Time, paused bool) *model.RunGuardrail {
	if !g.enabled || g.tripped != nil || g.cfg.stallTimeout <= 0 {
		return nil
	}
	if g.lastTickAt.IsZero() {
		g.lastTickAt = at
		g.lastProgressAt = at
		return nil
	}
	monoDelta := at.Sub(g.lastTickAt)
	wallDelta := at.Round(0).Sub(g.lastTickAt.Round(0))
	if monoDelta < g.cfg.tickInterval && wallDelta < g.cfg.tickInterval && wallDelta >= -g.cfg.sleepTolerance {
		return nil
	}
	g.lastTickAt = at

	// Host sleep or clock jumps are not agent silence. Timers either fire late on wake
	// or pause monotonically while the wall clock jumps forward.
	maxSlice := g.cfg.tickInterval + g.cfg.sleepTolerance
	if monoDelta > maxSlice || wallDelta > maxSlice || wallDelta < -g.cfg.sleepTolerance {
		g.lastProgressAt = at
		return nil
	}
	if paused || g.idleExempt {
		g.lastProgressAt = at
		return nil
	}
	if at.Sub(g.lastProgressAt) >= g.cfg.stallTimeout {
		g.tripped = &model.RunGuardrail{
			Kind:        "stall",
			TriggeredAt: at.UTC().Format(time.RFC3339Nano),
		}
		return g.tripped
	}
	return nil
}

func sameGuardrailCall(a, b guardrailToolCall) bool {
	return a.failed == b.failed && a.input == b.input && a.result == b.result
}

func isGuardrailWaitTool(title, action, rawInput string) bool {
	lowerTitle := strings.ToLower(strings.TrimSpace(title))
	if action == string(model.ToolActionCommand) || lowerTitle == "bash" || lowerTitle == "shell" || lowerTitle == "run_command" {
		cmd := strings.TrimSpace(rawInput)
		if strings.HasPrefix(cmd, "{") {
			var payload map[string]any
			if json.Unmarshal([]byte(cmd), &payload) == nil {
				for _, k := range []string{"command", "cmd", "CommandLine", "command_line"} {
					if s, ok := payload[k].(string); ok && strings.TrimSpace(s) != "" {
						cmd = strings.TrimSpace(s)
						break
					}
				}
			}
		}
		if fields := strings.Fields(cmd); len(fields) >= 2 && fields[0] == "sleep" {
			return true
		}
	}
	return false
}

func canonicalizeText(raw string) []byte {
	trimmed := strings.TrimSpace(raw)
	if trimmed != "" && (trimmed[0] == '{' || trimmed[0] == '[' || trimmed[0] == '"') {
		var value any
		dec := json.NewDecoder(strings.NewReader(trimmed))
		dec.UseNumber()
		if dec.Decode(&value) == nil && !dec.More() {
			if normalized, err := json.Marshal(value); err == nil {
				return normalized
			}
		}
	}
	return []byte(trimmed)
}

func guardrailInputHash(title, action, rawInput string) [32]byte {
	var buf bytes.Buffer
	buf.WriteString(action)
	buf.WriteByte(0)
	buf.WriteString(strings.TrimSpace(title))
	buf.WriteByte(0)
	buf.Write(canonicalizeText(rawInput))
	return sha256.Sum256(buf.Bytes())
}

func guardrailResultHash(status string, exitCode *int, text string) [32]byte {
	var buf bytes.Buffer
	buf.WriteString(status)
	buf.WriteByte(0)
	if exitCode != nil {
		buf.WriteString(strconv.Itoa(*exitCode))
	}
	buf.WriteByte(0)
	buf.Write(canonicalizeText(text))
	return sha256.Sum256(buf.Bytes())
}

// safeGuardrailToolLabel avoids leaking command arguments, file paths, or secrets
// in Run.Guardrail.Tool when a provider puts raw commands or paths into Item.Title.
func safeGuardrailToolLabel(item model.Item) string {
	if item.ToolAction != "" {
		return string(item.ToolAction)
	}
	title := strings.TrimSpace(item.Title)
	if isSafeToolIdentifier(title) {
		return title
	}
	return "tool"
}

func isSafeToolIdentifier(name string) bool {
	if len(name) == 0 || len(name) > guardrailMaxToolLabelRune {
		return false
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '.' || r == ':') {
			return false
		}
	}
	return !strings.HasPrefix(name, ".") && !strings.Contains(name, "..")
}

func guardrailMessage(g model.RunGuardrail, paused bool) string {
	action := "Stopped automatically"
	if paused {
		action = "Paused automatically"
	}
	switch g.Kind {
	case "stall":
		return action + ": no response from the runtime after 15 minutes."
	case "loop":
		tool := g.Tool
		if tool == "" {
			tool = "tool"
		}
		if g.Period > 1 {
			if g.Failed {
				return fmt.Sprintf("%s: repeated the same %d-step failing tool cycle %d times.", action, g.Period, g.Count)
			}
			return fmt.Sprintf("%s: repeated the same %d-step tool cycle %d times with identical results.", action, g.Period, g.Count)
		}
		if g.Failed {
			return fmt.Sprintf("%s: %s failed with the same error %d times in a row.", action, tool, g.Count)
		}
		return fmt.Sprintf("%s: %s returned the same result %d times in a row.", action, tool, g.Count)
	default:
		return action + "."
	}
}
