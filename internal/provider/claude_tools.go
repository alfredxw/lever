package provider

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"lever/internal/model"
)

const (
	claudeOptAllowOnce    = "allow_once"
	claudeOptAllowSession = "allow_session"
	claudeOptDecline      = "decline"

	claudePlanOptAcceptEdits = "accept_edits"
	claudePlanOptDefault     = "default"
)

var (
	ansiEscapeRe          = regexp.MustCompile(`\x1b(?:\[[0-9;?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[@-Z\\-_])`)
	claudeExitCodeRe      = regexp.MustCompile(`(?m)^Exit code (\d+)\b`)
	claudeLocalStdoutRe   = regexp.MustCompile(`(?s)<local-command-stdout>(.*?)</local-command-stdout>`)
	claudeEdeDiagnosticRe = regexp.MustCompile(`(?m)^\[ede_diagnostic\][^\n]*\n?`)
)

func stripVTControl(s string) string {
	return ansiEscapeRe.ReplaceAllString(s, "")
}

func parseJSONObject(raw string) object {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "{") {
		return nil
	}
	var out object
	if json.Unmarshal([]byte(trimmed), &out) != nil {
		return nil
	}
	return out
}

func isClaudeToolUseBlock(blockType string) bool {
	return blockType == "tool_use" || blockType == "server_tool_use" || blockType == "mcp_tool_use"
}

func isClaudeToolResultBlock(blockType string) bool {
	return blockType == "tool_result" || strings.HasSuffix(blockType, "_tool_result")
}

func claudeToolAction(name string) model.ToolAction {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch lower {
	case "bash", "execute_command", "run_command", "shell":
		return model.ToolActionCommand
	case "edit", "multiedit", "notebookedit", "write", "edit_file", "write_file":
		return model.ToolActionEdit
	case "read", "view_image", "read_file":
		return model.ToolActionRead
	case "ls", "list_dir":
		return model.ToolActionList
	case "glob", "grep", "websearch", "web_search", "webfetch", "web_fetch", "toolsearch", "tool_search", "find":
		return model.ToolActionSearch
	case "generate_image", "image_generation", "image_gen", "imagegen", "create_image", "edit_image":
		return model.ToolActionImage
	}
	if strings.Contains(lower, "image_gen") || strings.Contains(lower, "generate_image") {
		return model.ToolActionImage
	}
	if tool, ok := parseMCPHubToolName(lower); ok && tool == "search_tools" {
		return model.ToolActionSearch
	}
	return ""
}

func claudeToolTitle(name string, input object, cwd string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return "Tool call"
	}
	if pres, ok := mcpHubToolDisplay("", trimmed, input); ok {
		return pres.Title
	}
	action := claudeToolAction(trimmed)
	if len(input) > 0 {
		switch action {
		case model.ToolActionCommand:
			if cmd := strings.TrimSpace(cmp.Or(str(input["command"]), str(input["description"]))); cmd != "" {
				if first, _, ok := strings.Cut(cmd, "\n"); ok {
					cmd = strings.TrimSpace(first)
				}
				return cmd
			}
		case model.ToolActionRead, model.ToolActionEdit:
			raw := cmp.Or(str(input["file_path"]), str(input["notebook_path"]), str(input["path"]))
			if target := acpDisplayPath(raw, cwd); target != "" {
				return target
			}
		case model.ToolActionList:
			if target := acpDisplayPath(str(input["path"]), cwd); target != "" {
				return target
			}
		case model.ToolActionSearch:
			if q := strings.TrimSpace(cmp.Or(str(input["query"]), str(input["pattern"]), str(input["url"]))); q != "" {
				return q
			}
			if target := acpDisplayPath(str(input["path"]), cwd); target != "" {
				return target
			}
		}
	}
	if rest, ok := strings.CutPrefix(trimmed, "mcp__"); ok {
		rest = strings.TrimPrefix(rest, "claude_ai_")
		if server, tool, ok := strings.Cut(rest, "__"); ok && server != "" && tool != "" {
			return server + " / " + tool
		}
	}
	return trimmed
}

func claudeToolReadImage(name string, input object, cwd string) (model.ImageFile, bool) {
	if claudeToolAction(name) != model.ToolActionRead {
		return model.ImageFile{}, false
	}
	raw := cmp.Or(str(input["file_path"]), str(input["path"]))
	if raw == "" || !isPreviewImageExt(raw) {
		return model.ImageFile{}, false
	}
	path := normalizeLocalImagePath(raw, cwd)
	if path == "" {
		return model.ImageFile{}, false
	}
	return model.ImageFile{Path: path, Name: filepath.Base(path)}, true
}

func claudeFormatStructuredPatch(receipt object, cwd string) string {
	if receipt == nil {
		return ""
	}
	filePath := strings.TrimSpace(cmp.Or(str(receipt["filePath"]), str(receipt["file_path"])))
	display := acpDisplayPath(filePath, cwd)
	if display == "" {
		display = filePath
	}
	hunks := arr(receipt["structuredPatch"])
	var b strings.Builder
	if len(hunks) > 0 {
		if display != "" {
			fmt.Fprintf(&b, "--- a/%s\n+++ b/%s\n", display, display)
		}
		for _, raw := range hunks {
			h := obj(raw)
			if h == nil {
				continue
			}
			oldStart, _ := nonNegativeInt(h["oldStart"])
			oldLines, _ := nonNegativeInt(h["oldLines"])
			newStart, _ := nonNegativeInt(h["newStart"])
			newLines, _ := nonNegativeInt(h["newLines"])
			fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", oldStart, oldLines, newStart, newLines)
			for _, line := range arr(h["lines"]) {
				b.WriteString(str(line))
				b.WriteByte('\n')
			}
		}
		return strings.TrimRight(b.String(), "\n")
	}
	if str(receipt["type"]) == "create" {
		if content, ok := receipt["content"].(string); ok && content != "" && display != "" {
			lines := strings.Split(strings.TrimSuffix(content, "\n"), "\n")
			fmt.Fprintf(&b, "--- /dev/null\n+++ b/%s\n@@ -0,0 +1,%d @@\n", display, len(lines))
			for _, line := range lines {
				b.WriteByte('+')
				b.WriteString(line)
				b.WriteByte('\n')
			}
			return strings.TrimRight(b.String(), "\n")
		}
	}
	return ""
}

func claudeCommandResult(receipt object, fallback string, isError bool) (text string, exitCode *int) {
	if receipt != nil {
		for _, key := range []string{"exitCode", "exit_code"} {
			if n, ok := receipt[key].(float64); ok && n == float64(int(n)) {
				code := int(n)
				exitCode = &code
				break
			}
		}
		stdout := str(receipt["stdout"])
		stderr := str(receipt["stderr"])
		switch {
		case stdout != "" && stderr != "":
			text = strings.TrimRight(stdout, "\n") + "\n" + stderr
		case stdout != "":
			text = stdout
		case stderr != "":
			text = stderr
		}
	}
	if text == "" {
		text = fallback
	}
	if exitCode == nil && isError && text != "" {
		if match := claudeExitCodeRe.FindStringSubmatch(strings.TrimSpace(text)); match != nil {
			if code, err := strconv.Atoi(match[1]); err == nil && code > 0 {
				exitCode = &code
			}
		}
	}
	return text, exitCode
}

func claudeTodoPlanText(input object) string {
	todos := arr(input["todos"])
	if len(todos) == 0 {
		return ""
	}
	lines := make([]string, 0, len(todos))
	for _, raw := range todos {
		t := obj(raw)
		content := strings.TrimSpace(str(t["content"]))
		if content == "" {
			continue
		}
		marker := "[ ]"
		switch str(t["status"]) {
		case "completed":
			marker = "[x]"
		case "in_progress":
			marker = "[~]"
		}
		lines = append(lines, marker+" "+content)
	}
	return strings.Join(lines, "\n")
}

func extractClaudeLocalCommandStdout(text string) string {
	matches := claudeLocalStdoutRe.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		return ""
	}
	parts := make([]string, 0, len(matches))
	for _, m := range matches {
		cleaned := strings.TrimSpace(stripVTControl(m[1]))
		if cleaned != "" {
			parts = append(parts, cleaned)
		}
	}
	return strings.Join(parts, "\n\n")
}

// isClaudeNarrationSignature reports whether a Claude thinking block's base64
// protobuf signature marks field path 2 -> 1 -> 8 == "narration" (Claude Desktop).
func isClaudeNarrationSignature(sig string) bool {
	if sig == "" {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(sig)
	if err != nil || len(raw) == 0 {
		return false
	}
	f2, ok := protoBytesField(raw, 2)
	if !ok {
		return false
	}
	f1, ok := protoBytesField(f2, 1)
	if !ok {
		return false
	}
	f8, ok := protoBytesField(f1, 8)
	return ok && string(f8) == "narration"
}

func protoBytesField(buf []byte, wantField uint64) ([]byte, bool) {
	for len(buf) > 0 {
		tag, n := protoVarint(buf)
		if n <= 0 {
			return nil, false
		}
		buf = buf[n:]
		fieldNum := tag >> 3
		wireType := tag & 0x7
		switch wireType {
		case 0:
			_, m := protoVarint(buf)
			if m <= 0 {
				return nil, false
			}
			buf = buf[m:]
		case 1:
			if len(buf) < 8 {
				return nil, false
			}
			buf = buf[8:]
		case 2:
			length, m := protoVarint(buf)
			if m <= 0 || length > uint64(len(buf)-m) {
				return nil, false
			}
			val := buf[m : m+int(length)]
			buf = buf[m+int(length):]
			if fieldNum == wantField {
				return val, true
			}
		case 5:
			if len(buf) < 4 {
				return nil, false
			}
			buf = buf[4:]
		default:
			return nil, false
		}
	}
	return nil, false
}

func protoVarint(buf []byte) (uint64, int) {
	var v uint64
	for i := 0; i < len(buf) && i < 10; i++ {
		b := buf[i]
		v |= uint64(b&0x7f) << (7 * i)
		if b < 0x80 {
			return v, i + 1
		}
	}
	return 0, 0
}

func claudeSessionPermissionUpdates(raw any, config model.Provider, userSettings object, maxPermissionMode string) []object {
	suggestions := arr(raw)
	if len(suggestions) == 0 {
		return nil
	}
	updates := make([]object, 0, len(suggestions))
	for _, entry := range suggestions {
		s := obj(entry)
		if len(s) == 0 {
			continue
		}
		cp := maps.Clone(s)
		if str(cp["type"]) == "setMode" {
			target := str(cp["mode"])
			if target != "" {
				if resolveClaudePermissionMode(config, userSettings, target) != target {
					continue
				}
				if !PermissionWithinCeiling(claudePermissionFromNative(target), maxPermissionMode) {
					continue
				}
			}
		}
		cp["destination"] = "session"
		updates = append(updates, cp)
	}
	return updates
}

type claudeRefusalFallback struct {
	original string
	fallback string
}

func claudeCleanErrorText(raw string) string {
	s := stripVTControl(claudeEdeDiagnosticRe.ReplaceAllString(raw, ""))
	return strings.TrimSpace(s)
}

func claudeResultErrorDetail(frame object) string {
	if errs := arr(frame["errors"]); len(errs) > 0 {
		parts := make([]string, 0, len(errs))
		for _, e := range errs {
			text := str(e)
			if text == "" {
				text = pretty(e)
			}
			if cleaned := claudeCleanErrorText(text); cleaned != "" {
				parts = append(parts, cleaned)
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, "\n")
		}
	}
	if text := claudeCleanErrorText(str(frame["result"])); text != "" {
		return text
	}
	if frame["errors"] != nil {
		return claudeCleanErrorText(pretty(frame["errors"]))
	}
	return claudeCleanErrorText(pretty(frame["result"]))
}

func isClaudeErrorTerminalReason(reason string) bool {
	switch reason {
	case "prompt_too_long",
		"blocking_limit",
		"budget_exhausted",
		"image_error",
		"rapid_refill_breaker",
		"model_error",
		"turn_setup_failed",
		"tool_deferred_unavailable",
		"malformed_tool_use_exhausted",
		"structured_output_retry_exhausted":
		return true
	default:
		return false
	}
}

func formatClaudeError(frame object, assistantErr string, rateRejected bool, fallback *claudeRefusalFallback, stopReason string) error {
	detail := claudeResultErrorDetail(frame)
	termReason := str(frame["terminal_reason"])
	var prefix string
	switch {
	case fallback != nil && (assistantErr == "model_not_found" || strings.Contains(strings.ToLower(detail), "model_not_found") || strings.Contains(detail, "404")):
		prefix = fmt.Sprintf("Claude fallback model %q is unavailable after refusal on %q", fallback.fallback, fallback.original)
	case stopReason == "refusal":
		prefix = "Claude refused to complete this request"
	case assistantErr == "authentication_failed":
		prefix = "Claude authentication failed"
	case assistantErr == "billing_error":
		prefix = "Claude billing error"
	case assistantErr == "rate_limit" && rateRejected:
		prefix = "Claude subscription usage limit reached"
	case assistantErr == "rate_limit":
		prefix = "Claude rate limit exceeded (429)"
	case assistantErr == "model_not_found":
		prefix = "Selected Claude model was not found"
	case assistantErr == "server_error":
		prefix = "Claude service temporarily unavailable"
	case assistantErr == "max_output_tokens":
		prefix = "Claude reached the maximum output token limit"
	case termReason == "prompt_too_long":
		prefix = "Conversation exceeds Claude's context limit"
	case termReason == "blocking_limit":
		prefix = "Claude usage limit reached"
	case termReason == "budget_exhausted" || str(frame["subtype"]) == "error_max_budget_usd":
		prefix = "Claude budget limit reached"
	case str(frame["subtype"]) == "error_max_turns":
		prefix = "Claude reached the maximum number of turns"
	case termReason == "image_error":
		prefix = "Claude could not process the attached image"
	case termReason == "rapid_refill_breaker":
		prefix = "Claude paused after repeated rapid retries"
	case termReason == "model_error":
		prefix = "Claude model error"
	case termReason == "turn_setup_failed":
		prefix = "Claude could not start this turn"
	case termReason == "tool_deferred_unavailable":
		prefix = "Claude deferred tool is unavailable"
	case termReason == "malformed_tool_use_exhausted":
		prefix = "Claude stopped after repeated malformed tool calls"
	case termReason == "structured_output_retry_exhausted" || str(frame["subtype"]) == "error_max_structured_output_retries":
		prefix = "Claude could not produce the required structured output"
	}
	if prefix != "" && detail != "" && !strings.Contains(strings.ToLower(detail), strings.ToLower(prefix)) {
		return errors.New(clip(prefix + ": " + detail))
	}
	if prefix != "" {
		return errors.New(prefix)
	}
	if detail != "" {
		return errors.New(clip(detail))
	}
	return errors.New("Claude execution failed")
}

// claudeTaskChunk delivers appended live stdout bytes read from a foreground
// local_bash task output file back onto the main claude() event loop.
type claudeTaskChunk struct {
	toolUseID string
	chunk     string
}

type claudeTaskTailer struct {
	root   string
	out    chan claudeTaskChunk
	mu     sync.Mutex
	active map[string]chan struct{}
	wg     sync.WaitGroup
}

func newClaudeTaskTailer(env []string, cwd string) *claudeTaskTailer {
	if runtime.GOOS == "windows" {
		return nil
	}
	uid := os.Getuid()
	if uid < 0 {
		return nil
	}
	base := strings.TrimSpace(envValue(env, "CLAUDE_CODE_TMPDIR"))
	if base == "" {
		if runtime.GOOS == "darwin" {
			// Claude Code on macOS uses /tmp regardless of launchd TMPDIR.
			base = "/tmp"
		} else {
			base = cmp.Or(envValue(env, "TMPDIR"), envValue(env, "TMP"), envValue(env, "TEMP"), "/tmp")
		}
	}
	if !filepath.IsAbs(base) && cwd != "" {
		base = filepath.Join(cwd, base)
	}
	return &claudeTaskTailer{
		root:   filepath.Join(base, fmt.Sprintf("claude-%d", uid)),
		out:    make(chan claudeTaskChunk, 32),
		active: map[string]chan struct{}{},
	}
}

func (t *claudeTaskTailer) start(sessionID, taskID, toolUseID string) {
	if t == nil || sessionID == "" || taskID == "" || toolUseID == "" {
		return
	}
	t.mu.Lock()
	if _, exists := t.active[toolUseID]; exists {
		t.mu.Unlock()
		return
	}
	stop := make(chan struct{})
	t.active[toolUseID] = stop
	t.wg.Add(1)
	t.mu.Unlock()

	go func() {
		defer t.wg.Done()
		var path string
		var offset int64
		tick := time.NewTicker(250 * time.Millisecond)
		defer tick.Stop()
		locateAttempts := 0
		const maxLocateAttempts = 40
		const maxReadBytes = 256 << 10

		readMore := func() {
			if path == "" {
				if locateAttempts >= maxLocateAttempts {
					return
				}
				locateAttempts++
				entries, err := os.ReadDir(t.root)
				if err != nil {
					return
				}
				for _, entry := range entries {
					if !entry.IsDir() {
						continue
					}
					candidate := filepath.Join(t.root, entry.Name(), sessionID, "tasks", taskID+".output")
					if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
						path = candidate
						break
					}
				}
				if path == "" {
					return
				}
			}
			f, err := os.Open(path)
			if err != nil {
				return
			}
			defer f.Close()
			info, err := f.Stat()
			if err != nil || info.Size() <= offset {
				return
			}
			size := info.Size()
			start := offset
			if size-start > maxReadBytes {
				start = size - maxReadBytes
			}
			buf := make([]byte, size-start)
			n, err := f.ReadAt(buf, start)
			if err != nil && !errors.Is(err, io.EOF) {
				return
			}
			buf = buf[:n]
			if start > offset {
				for len(buf) > 0 && !utf8.RuneStart(buf[0]) {
					buf = buf[1:]
				}
			}
			offset = start + int64(n)
			if len(buf) == 0 {
				return
			}
			select {
			case t.out <- claudeTaskChunk{toolUseID: toolUseID, chunk: string(buf)}:
			case <-stop:
			}
		}

		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				readMore()
				if path == "" && locateAttempts >= maxLocateAttempts {
					return
				}
			}
		}
	}()
}

func (t *claudeTaskTailer) stopTool(toolUseID string) {
	if t == nil || toolUseID == "" {
		return
	}
	t.mu.Lock()
	if stop, ok := t.active[toolUseID]; ok {
		close(stop)
		delete(t.active, toolUseID)
	}
	t.mu.Unlock()
}

func (t *claudeTaskTailer) close() {
	if t == nil {
		return
	}
	t.mu.Lock()
	for id, stop := range t.active {
		close(stop)
		delete(t.active, id)
	}
	t.mu.Unlock()
	t.wg.Wait()
}
