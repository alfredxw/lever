// This executable is a protocol fixture used only by integration/browser tests.
// It is never linked into Lever or exposed as a production provider.
package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type object = map[string]any

func obj(v any) object { m, _ := v.(map[string]any); return m }
func str(v any) string { s, _ := v.(string); return s }

// Plain-text fixture commands may be escaped by the composer's Markdown
// serializer. Normalize only command detection; receipts retain the real input.
func fixtureCommands(text string) string {
	if strings.HasPrefix(text, "Agent instructions:\n") {
		if _, user, ok := strings.Cut(text, "\n\nUser message:\n"); ok {
			text = user
		}
	}
	if at := strings.LastIndex(text, "\n\nCurrent user message:\n"); at >= 0 {
		text = text[at+len("\n\nCurrent user message:\n"):]
	}
	return strings.NewReplacer(`\[`, "[", `\]`, "]").Replace(text)
}

func fixtureTitle(prompt string) string {
	title, ok := strings.CutPrefix(prompt, "Title fixture: ")
	if !ok {
		return ""
	}
	if _, err := os.Stat("hold-title"); err == nil {
		_ = os.WriteFile("title-requested", []byte(title), 0600)
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat("hold-title"); err != nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	return title
}

func fixtureSteerGate(input string) {
	if !strings.Contains(fixtureCommands(input), "[defer-steer]") {
		return
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat("allow-steer"); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	os.Exit(2)
}

var outMu sync.Mutex

func send(v any) { outMu.Lock(); defer outMu.Unlock(); _ = json.NewEncoder(os.Stdout).Encode(v) }

func loginMarker() string {
	if os.Getenv("LEVER_FIXTURE_PROFILE_LOGIN") == "" {
		return ""
	}
	variable := "CODEX_HOME"
	if strings.HasPrefix(filepath.Base(os.Args[0]), "claude") {
		variable = "CLAUDE_CONFIG_DIR"
	}
	return filepath.Join(os.Getenv(variable), "fixture-login")
}

func fixtureSignedIn() bool {
	path := loginMarker()
	if path == "" {
		return true
	}
	_, err := os.Stat(path)
	return err == nil
}

func isFixtureAuthStatus(args []string) bool {
	if len(args) >= 2 && args[0] == "--settings" {
		args = args[2:]
	}
	return slices.Equal(args, []string{"auth", "status"}) || slices.Equal(args, []string{"auth", "status", "--json"})
}

func recordFixtureUsageProbe(kind string) {
	path := os.Getenv("LEVER_FIXTURE_USAGE_COUNT_FILE")
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintln(f, kind)
	_ = f.Close()
}

func main() {
	name := filepath.Base(os.Args[0])
	nativeAGY := strings.TrimSuffix(name, filepath.Ext(name)) == "agy"
	if arg := os.Getenv("LEVER_FIXTURE_LAUNCH_ARGUMENT"); arg != "" && (slices.Contains(os.Args, "app-server") || slices.Contains(os.Args, "-p") || slices.Contains(os.Args, "rpc")) {
		if !slices.Contains(os.Args, arg) {
			fmt.Fprintln(os.Stderr, "missing launch argument")
			os.Exit(2)
		}
		if strings.HasPrefix(name, "claude") && os.Getenv("CLAUDE_CODE_AUTO_COMPACT_WINDOW") != "300000" {
			fmt.Fprintln(os.Stderr, "incorrect compaction window")
			os.Exit(2)
		}
	}
	// Configuration isolation tests exercise every launch path, including probes.
	if expected := os.Getenv("LEVER_FIXTURE_EXPECT_CONFIG_DIR"); expected != "" {
		variable := "CODEX_HOME"
		if strings.HasPrefix(filepath.Base(os.Args[0]), "claude") {
			variable = "CLAUDE_CONFIG_DIR"
		}
		if os.Getenv(variable) != expected {
			fmt.Fprintln(os.Stderr, "unexpected configuration directory")
			os.Exit(2)
		}
	}
	if expected := os.Getenv("LEVER_FIXTURE_EXPECT_ENV"); expected != "" {
		key, want, ok := strings.Cut(expected, "=")
		if !ok || os.Getenv(key) != want {
			fmt.Fprintf(os.Stderr, "unexpected env %s=%q\n", key, os.Getenv(key))
			os.Exit(2)
		}
	}
	if path := os.Getenv("LEVER_FIXTURE_ENV_LOG_FILE"); path != "" {
		if f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600); err == nil {
			_, _ = fmt.Fprintf(f, "%s %s\n", name, os.Getenv("LEVER_TEST_PROXY"))
			_ = f.Close()
		}
	}
	if nativeAGY && slices.Equal(os.Args[1:], []string{"acp", "--login"}) {
		fmt.Println("Paste the fixture agy login code:")
		var code string
		if _, err := fmt.Scanln(&code); err != nil || code != "fixture" {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "acp" {
		acpFixture()
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "--acp" {
		acpFixture()
		return
	}
	agyVersion := os.Getenv("LEVER_FIXTURE_AGY_VERSION")
	if agyVersion == "" {
		agyVersion = "1.5.22"
	}
	if len(os.Args) > 1 && os.Args[1] == "--version" {
		if nativeAGY {
			fmt.Println(agyVersion)
		} else {
			fmt.Println("fixture 1.0.0")
		}
		return
	}
	agyUsageSubcommand := fixtureVersionAtLeast(agyVersion, 1, 5, 22)
	isAgyUsageCall := (agyUsageSubcommand && slices.Equal(os.Args[1:], []string{"usage", "--json"})) ||
		(!agyUsageSubcommand && slices.Equal(os.Args[1:], []string{"--print", "/usage", "--output-format", "json"}))
	if nativeAGY && isAgyUsageCall {
		if os.Getenv("AGY_CLI_DISABLE_AUTO_UPDATE") != "true" {
			os.Exit(2)
		}
		// Match agy's controlling-terminal checks so background usage polling
		// cannot trigger interactive browser OAuth when silent auth fails.
		if info, err := os.Stdin.Stat(); err != nil || info.Mode()&os.ModeCharDevice != 0 {
			os.Exit(3)
		}
		tty := "/dev/tty"
		if runtime.GOOS == "windows" {
			tty = "CONIN$"
		}
		if file, err := os.Open(tty); err == nil {
			_ = file.Close()
			os.Exit(4)
		}
		recordFixtureUsageProbe("agy")
		if os.Getenv("LEVER_FIXTURE_USAGE_ERROR") == "1" {
			fmt.Fprintln(os.Stderr, "fixture agy usage error")
			os.Exit(1)
		}
		if delayMs, _ := strconv.Atoi(os.Getenv("LEVER_FIXTURE_USAGE_DELAY_MS")); delayMs > 0 {
			time.Sleep(time.Duration(delayMs) * time.Millisecond)
		}
		reset := time.Now().UTC().Add(4 * time.Hour).Format(time.RFC3339)
		geminiRemaining := 0.75
		if raw := os.Getenv("LEVER_FIXTURE_USAGE_PERCENT"); raw != "" {
			if used, err := strconv.ParseFloat(raw, 64); err == nil {
				geminiRemaining = max(0, min(1, 1-used/100))
			}
		}
		send(object{"status": "SUCCESS", "command": object{"name": "usage", "data": object{"groups": []object{
			{"name": "Gemini Models", "buckets": []object{
				{"id": "gemini-weekly", "window": "weekly", "remaining_fraction": geminiRemaining},
				{"id": "gemini-5h", "window": "5h", "remaining_fraction": 1, "reset_time": reset},
			}},
			{"name": "Claude and GPT models", "buckets": []object{
				{"id": "3p-weekly", "window": "weekly", "remaining_fraction": 0.5, "reset_time": "1970-01-01T00:00:00Z"},
			}},
		}}}})
		return
	}
	if slices.Equal(os.Args[1:], []string{"login"}) || slices.Equal(os.Args[1:], []string{"auth", "login"}) {
		if marker := loginMarker(); marker != "" {
			if err := os.WriteFile(marker, []byte("signed in"), 0600); err != nil {
				os.Exit(1)
			}
		}
		fmt.Println("fixture native login")
		return
	}
	if isFixtureAuthStatus(os.Args[1:]) {
		signedIn := fixtureSignedIn()
		send(object{"loggedIn": signedIn})
		if !signedIn {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 2 && os.Args[1] == "--mode" && os.Args[2] == "rpc" {
		piFixture()
		return
	}
	if len(os.Args) > 2 && os.Args[1] == "--profile" && os.Args[2] == "acp" {
		acpFixture()
		return
	}
	if strings.HasPrefix(filepath.Base(os.Args[0]), "agy_acp_server") {
		acpFixture()
		return
	}
	if strings.HasPrefix(filepath.Base(os.Args[0]), "claude") {
		claude()
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 65536), 2<<20)
	native, prompt, turn, input := "", "", "", ""
	var clientMessageID, partialReply string
	var titleThread bool
	var writerBusy bool
	var goal object
	config := object{}
	approval, sandbox, reviewer := "", "", ""
	approved := 0
	var extraRoots []any
	catalogModel := os.Getenv("LEVER_FIXTURE_CODEX_CATALOG_MODEL")
	disabledSkillNames, disabledSkillPaths := fixtureCodexDisabled()
	complete := func(text string) {
		send(object{"method": "item/started", "params": object{"threadId": native, "turnId": turn, "item": object{"id": "answer", "type": "agentMessage", "text": ""}}})
		send(object{"method": "item/agentMessage/delta", "params": object{"threadId": native, "turnId": turn, "itemId": "answer", "delta": text}})
		send(object{"method": "item/completed", "params": object{"threadId": native, "turnId": turn, "item": object{"id": "answer", "type": "agentMessage", "text": text}}})
		send(object{"method": "turn/completed", "params": object{"threadId": native, "turn": object{"id": turn, "status": "completed"}}})
	}
	for scanner.Scan() {
		var frame object
		_ = json.Unmarshal(scanner.Bytes(), &frame)
		p := obj(frame["params"])
		method := str(frame["method"])
		if method == "" && frame["result"] != nil {
			if frame["id"] == "subagent-approval" {
				finishCodexSubagent(native, turn)
				if task, ok := strings.CutPrefix(fixtureCommands(input), "[delegate:"); ok {
					target, _, _ := strings.Cut(task, "]")
					if _, err := delegate(config, target); err != nil {
						complete("Delegation error: " + err.Error())
						continue
					}
				}
				complete("Parent reply after subagents.")
				continue
			}
			if frame["id"] == "approval-fail-once" {
				send(object{"method": "turn/completed", "params": object{"threadId": native, "turn": object{"id": turn, "status": "failed", "error": "Fixture failed on the first attempt"}}})
				continue
			}
			if strings.Contains(fixtureCommands(input), "[approval-chain]") {
				if str(obj(frame["result"])["decision"]) == "accept" {
					approved++
				}
				if frame["id"] == "approval-1" {
					send(object{"id": "approval-2", "method": "item/commandExecution/requestApproval", "params": object{"threadId": native, "turnId": turn, "command": "echo second approval"}})
					continue
				}
				complete(fmt.Sprintf("Approvals accepted: %d", approved))
				continue
			}
			if frame["id"] == "question-1" && strings.Contains(fixtureCommands(input), "[question-then-steer]") {
				post := "Post-question update: " + fmt.Sprint(frame["result"])
				send(object{"method": "item/started", "params": object{"threadId": native, "turnId": turn, "item": object{"id": "post-question", "type": "agentMessage", "text": ""}}})
				send(object{"method": "item/agentMessage/delta", "params": object{"threadId": native, "turnId": turn, "itemId": "post-question", "delta": post}})
				send(object{"method": "item/completed", "params": object{"threadId": native, "turnId": turn, "item": object{"id": "post-question", "type": "agentMessage", "text": post}}})
				continue
			}
			complete("Approval received: " + fmt.Sprint(frame["result"]))
			continue
		}
		switch method {
		case "config/read":
			send(object{"id": frame["id"], "result": object{"config": object{"mcp_servers": object{"fixture": object{"enabled": true}}}}})
		case "account/read":
			var account object
			if fixtureSignedIn() {
				kind := os.Getenv("LEVER_FIXTURE_CODEX_ACCOUNT_TYPE")
				if kind == "" {
					kind = "chatgpt"
				}
				if kind != "none" {
					account = object{"type": kind}
				}
			}
			send(object{"id": frame["id"], "result": object{"account": account, "requiresOpenaiAuth": true}})
		case "experimentalFeature/list":
			send(object{"id": frame["id"], "result": object{"data": []object{{"name": "goals", "enabled": true}}}})
		case "thread/goal/get", "thread/goal/set", "thread/goal/clear":
			if native == "" || str(p["threadId"]) != native {
				os.Exit(3)
			}
			path := filepath.Join(os.Getenv("CODEX_HOME"), "fixture-goal-"+native+".json")
			goal = nil
			if data, err := os.ReadFile(path); err == nil {
				_ = json.Unmarshal(data, &goal)
			}
			switch method {
			case "thread/goal/set":
				if goal == nil {
					goal = object{}
				}
				if value, ok := p["objective"]; ok {
					goal["objective"] = value
				}
				goal["status"] = p["status"]
			case "thread/goal/clear":
				goal = nil
			}
			save := func() {
				b, _ := json.Marshal(goal)
				_ = os.MkdirAll(filepath.Dir(path), 0700)
				_ = os.WriteFile(path, b, 0600)
			}
			save()
			continuing := method == "thread/goal/set" && goal["status"] == "active" && !strings.Contains(str(goal["objective"]), "wait")
			if continuing {
				turn += "-continuation"
				send(object{"method": "turn/started", "params": object{"threadId": native, "turn": object{"id": turn}}})
			}
			send(object{"id": frame["id"], "result": object{"goal": goal}})
			if continuing {
				goal["status"] = "complete"
				save()
				send(object{"method": "thread/goal/updated", "params": object{"threadId": native, "goal": goal}})
				send(object{"method": "thread/tokenUsage/updated", "params": object{"threadId": native, "turnId": turn, "tokenUsage": object{"last": object{"totalTokens": 710}, "modelContextWindow": 10000}}})
				complete("Finished the native continuation.")
			}
		case "thread/compact/start":
			turn = "compaction-" + native
			send(object{"method": "turn/started", "params": object{"threadId": native, "turn": object{"id": turn}}})
			send(object{"method": "thread/compacted", "params": object{"threadId": native, "turnId": turn}})
			send(object{"method": "turn/completed", "params": object{"threadId": native, "turn": object{"id": turn, "status": "completed"}}})
			send(object{"id": frame["id"], "result": object{}})
		case "initialize", "skills/extraRoots/set":
			if method == "skills/extraRoots/set" {
				extraRoots, _ = p["extraRoots"].([]any)
			}
			result := object{}
			if method == "initialize" && catalogModel != "" {
				result = object{"codexHome": os.Getenv("CODEX_HOME"), "userAgent": "fixture/1.0.0"}
			}
			send(object{"id": frame["id"], "result": result})
		case "account/rateLimits/read":
			recordFixtureUsageProbe("codex")
			if os.Getenv("LEVER_FIXTURE_USAGE_ERROR") == "1" {
				send(object{"id": frame["id"], "error": object{"code": -32000, "message": "rate limit probe failed"}})
				continue
			}
			if delayMs, _ := strconv.Atoi(os.Getenv("LEVER_FIXTURE_USAGE_DELAY_MS")); delayMs > 0 {
				time.Sleep(time.Duration(delayMs) * time.Millisecond)
			}
			usedPrimary := 0.0
			if raw := os.Getenv("LEVER_FIXTURE_USAGE_PERCENT"); raw != "" {
				if v, err := strconv.ParseFloat(raw, 64); err == nil {
					usedPrimary = v
				}
			}
			limits := object{
				"limitId": "codex",
				"primary": object{"usedPercent": usedPrimary, "windowDurationMins": 300,
					"resetsAt": time.Now().Add(2 * time.Hour).Unix()},
				"secondary": object{"usedPercent": 22, "windowDurationMins": 10080,
					"resetsAt": time.Now().Add(3 * 24 * time.Hour).Unix()},
			}
			send(object{"id": frame["id"], "result": object{
				"rateLimits": limits, "rateLimitsByLimitId": object{"codex": limits},
			}})
		case "skills/list":
			cwds, _ := p["cwds"].([]any)
			skills := fixtureCodexSkills(str(cwds[0]), extraRoots, disabledSkillNames, disabledSkillPaths)
			send(object{"id": frame["id"], "result": object{"data": []object{{"skills": skills}}}})
		case "model/list":
			if os.Getenv("LEVER_FIXTURE_CODEX_CATALOG_ERROR") == "1" {
				send(object{"id": frame["id"], "error": object{"code": -32000, "message": "model catalog request timed out"}})
				continue
			}
			if catalogModel != "" {
				if version := os.Getenv("LEVER_FIXTURE_CODEX_CATALOG_VERSION"); version != "" {
					stamp, _ := json.Marshal(object{"fetched_at": time.Now(), "client_version": version})
					if err := os.WriteFile(filepath.Join(os.Getenv("CODEX_HOME"), "models_cache.json"), stamp, 0600); err != nil {
						os.Exit(4)
					}
				}
				send(object{"id": frame["id"], "result": object{"data": []object{{"model": catalogModel, "isDefault": true}}}})
				continue
			}
			id, name, cursor := "gpt-test", "GPT Test", "page-2"
			tiers := []object{{"id": "priority", "name": "Fast"}}
			if str(p["cursor"]) != "" {
				id, name, cursor = "gpt-review", "GPT Review", ""
				tiers = append(tiers, object{"id": "ultrafast", "name": "Ultrafast"})
			}
			models := []object{{"model": id, "displayName": name, "isDefault": cursor != "", "defaultReasoningEffort": "low", "supportedReasoningEfforts": []object{{"reasoningEffort": "low"}, {"reasoningEffort": "medium"}, {"reasoningEffort": "high"}, {"reasoningEffort": "xhigh"}}, "serviceTiers": tiers}}
			if cursor == "" {
				for i := 0; i < 6; i++ {
					models = append(models, object{"model": fmt.Sprintf("gpt-fixture-%d", i), "displayName": fmt.Sprintf("GPT Fixture %d", i), "defaultReasoningEffort": "low", "supportedReasoningEfforts": []object{{"reasoningEffort": "low"}}})
				}
			}
			send(object{"id": frame["id"], "result": object{"data": models, "nextCursor": cursor}})
		case "thread/start", "thread/resume":
			if method == "thread/resume" && writerBusy {
				writerBusy = false
				send(object{"id": frame["id"], "error": object{"code": -32600, "message": "thread " + str(p["threadId"]) + " already has an active writer"}})
				continue
			}
			titleThread = p["ephemeral"] == true
			if titleThread && (p["sandbox"] != "read-only" || obj(obj(obj(p["config"])["mcp_servers"])["fixture"])["enabled"] != false) {
				os.Exit(3)
			}
			// Give the browser time to stop before the runtime returns a native ID.
			if cwd, _ := os.Getwd(); filepath.Base(cwd) == "slow-native-binding" {
				time.Sleep(time.Second)
			}
			native = str(p["threadId"])
			if strings.HasPrefix(native, "claude-") {
				send(object{"id": frame["id"], "error": object{"message": "foreign native session"}})
				continue
			}
			if native == "" {
				native = fmt.Sprintf("native-%d-%d", time.Now().UnixNano(), os.Getpid())
			}
			prompt = str(p["developerInstructions"])
			config = obj(p["config"])
			approval, sandbox, reviewer = str(p["approvalPolicy"]), str(p["sandbox"]), str(p["approvalsReviewer"])
			send(object{"id": frame["id"], "result": object{"thread": object{"id": native}, "approvalsReviewer": reviewer}})
		case "thread/fork":
			srcID := str(p["threadId"])
			if srcID == "" {
				send(object{"id": frame["id"], "error": object{"code": -32602, "message": "threadId is required"}})
				continue
			}
			lastTurn := str(p["lastTurnId"])
			forked := fmt.Sprintf("native-fork-%d-%d", time.Now().UnixNano(), os.Getpid())
			if lastTurn != "" {
				forked = fmt.Sprintf("native-fork-%s-%d-%d", lastTurn, time.Now().UnixNano(), os.Getpid())
			}
			native = forked
			send(object{"id": frame["id"], "result": object{"thread": object{"id": forked}}})
		case "thread/turns/list":
			var history object
			data, err := os.ReadFile("codex-restart-history.json")
			if os.IsNotExist(err) {
				data, err = os.ReadFile(fixtureCodexTurnFile(str(p["threadId"])))
			}
			if err != nil || json.Unmarshal(data, &history) != nil || history["threadId"] != p["threadId"] {
				send(object{"id": frame["id"], "error": object{"code": -32601, "message": "No saved fixture thread history"}})
				continue
			}
			turns := history["turns"]
			if native == "" {
				writerBusy = history["writerBusy"] == true
			} else if history["turnsAfterResume"] != nil {
				turns = history["turnsAfterResume"]
			}
			send(object{"id": frame["id"], "result": object{"data": turns}})
		case "turn/start":
			clientMessageID = str(p["clientUserMessageId"])
			turn, partialReply = clientMessageID, ""
			messages, _ := p["input"].([]any)
			if len(messages) == 0 {
				if messages == nil || turn != "" || native == "" || p["threadId"] != native {
					os.Exit(3)
				}
				turn = "resumed-" + native
				send(object{"id": frame["id"], "result": object{"turn": object{"id": turn}}})
				complete("Continued from the saved native turn")
				continue
			}
			input = str(obj(messages[0])["text"])
			if titleThread {
				if p["outputSchema"] == nil {
					os.Exit(3)
				}
				title, _ := json.Marshal(object{"title": fixtureTitle(input)})
				complete(string(title))
				send(object{"id": frame["id"], "result": object{"turn": object{"id": turn}}})
				continue
			}
			if context := obj(p["additionalContext"]); len(context) > 0 {
				keys := make([]string, 0, len(context))
				for key := range context {
					keys = append(keys, key)
				}
				sort.Strings(keys)
				var text strings.Builder
				for _, key := range keys {
					entry := obj(context[key])
					value := str(entry["value"])
					if len(value) > 4000 || entry["kind"] != "application" {
						os.Exit(2)
					}
					text.WriteString(value)
				}
				_, prompt, _ = strings.Cut(text.String(), "\n\n")
			}
			commands := fixtureCommands(input)
			if rest, ok := strings.CutPrefix(commands, "[turn-diff:"); ok {
				name, _, _ := strings.Cut(rest, "]")
				turn = "native-turn-" + turn
				patch := fmt.Sprintf("diff --git a/%[1]s b/%[1]s\n--- a/%[1]s\n+++ b/%[1]s\n@@ -1 +1 @@\n-old\n+native edit\n", name)
				diff := func(threadID, turnID, value string) {
					send(object{"method": "turn/diff/updated", "params": object{"threadId": threadID, "turnId": turnID, "diff": value}})
				}
				diff(native, turn, patch)
				diff(native, "previous-turn", "stale")
				send(object{"method": "turn/completed", "params": object{"threadId": native, "turn": object{"id": "previous-turn", "status": "completed"}}})
				send(object{"id": frame["id"], "result": object{"turn": object{"id": turn}}})
				diff("child-thread", turn, "child")
				diff(native, "previous-turn", "stale")
				if strings.Contains(commands, "[clear-diff]") {
					diff(native, turn, "")
				}
				if strings.Contains(commands, "[approval]") {
					send(object{"id": "approval-1", "method": "item/commandExecution/requestApproval", "params": object{"threadId": native, "turnId": turn, "command": "echo fixture"}})
				} else {
					complete("Reviewed " + name)
				}
				continue
			}
			if strings.Contains(commands, "[fail-once]") {
				cwd, _ := os.Getwd()
				marker := filepath.Join(cwd, ".git", native+".failed-once")
				file, err := os.OpenFile(marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
				if err == nil {
					file.Close()
					send(object{"id": frame["id"], "result": object{"turn": object{"id": turn}}})
					send(object{"id": "approval-fail-once", "method": "item/commandExecution/requestApproval", "params": object{"threadId": native, "turnId": turn, "command": "echo fixture"}})
					continue
				}
				if !errors.Is(err, os.ErrExist) {
					os.Exit(2)
				}
			}
			if strings.Contains(commands, "[fail-after-partial]") {
				send(object{"id": frame["id"], "result": object{"turn": object{"id": turn}}})
				partialReply = "Partial reply before failure"
				send(object{"method": "item/completed", "params": object{"threadId": native, "turnId": turn, "item": object{"id": "answer", "type": "agentMessage", "text": partialReply}}})
				ended := object{
					"id": turn, "status": "failed", "completedAt": time.Now().Unix(),
					"error": "Fixture failed after partial output",
					"items": []object{
						{"type": "userMessage", "id": "original-user-message", "clientId": clientMessageID},
						{"type": "agentMessage", "id": "answer", "text": partialReply},
					},
				}
				if home := os.Getenv("CODEX_HOME"); home != "" {
					data, _ := json.Marshal(object{"threadId": native, "turns": []object{ended}})
					_ = os.MkdirAll(home, 0700)
					_ = os.WriteFile(fixtureCodexTurnFile(native), data, 0600)
				}
				send(object{"method": "turn/completed", "params": object{"threadId": native, "turn": ended}})
				continue
			}
			send(object{"id": frame["id"], "result": object{"turn": object{"id": turn}}})
			notify := func(method string, params object) {
				params["threadId"], params["turnId"] = native, turn
				send(object{"method": method, "params": params})
			}
			switch {
			case strings.Contains(commands, "[restart-checkpoint]"):
				receipt := fmt.Sprintf("%d %s %s", os.Getpid(), native, turn)
				suffix := ""
				if strings.Contains(commands, "[mcp]") {
					suffix = "-mcp"
				}
				f, err := os.OpenFile("provider-starts"+suffix, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
				if err != nil {
					os.Exit(2)
				}
				fmt.Fprintln(f, receipt)
				f.Close()
				deadline := time.Now().Add(40 * time.Second)
				for {
					if _, err = os.Stat("continue-provider"); err == nil {
						break
					}
					if time.Now().After(deadline) {
						os.Exit(2)
					}
					time.Sleep(20 * time.Millisecond)
				}
				if err = os.WriteFile("provider-finished"+suffix, []byte(receipt), 0600); err != nil {
					os.Exit(2)
				}
				if suffix != "" {
					receipt, err = chatContextReceipt(fixtureMCP(config), input, `[{"name":"work_item_create","arguments":{"title":"Worker reconnected","requestKey":"restart-test"}}]`)
					if err != nil {
						receipt = err.Error()
					}
				}
				complete(receipt)
			case strings.Contains(commands, "[stream-load"):
				seconds := 30
				if _, rest, ok := strings.Cut(commands, "[stream-load:"); ok {
					value, _, _ := strings.Cut(rest, "]")
					if n, err := strconv.Atoi(value); err == nil {
						seconds = n
					}
				}
				go streamLoad(native, turn, time.Duration(seconds)*time.Second)
			case strings.Contains(commands, "[subagents]"):
				startCodexSubagents(native, turn)
			case strings.Contains(commands, "[command-exits]"):
				for _, item := range []object{
					{"id": "missing", "command": "ls -d node_modules", "exitCode": 1, "aggregatedOutput": "ls: node_modules: No such file or directory"},
					{"id": "no-match", "command": "rg NoMatch", "exitCode": 1},
					{"id": "launch-error", "command": "pwd", "exitCode": -1, "aggregatedOutput": "Failed to start shell"},
				} {
					item["type"], item["status"] = "commandExecution", "failed"
					notify("item/completed", object{"item": item})
				}
				complete("Done.")
			case strings.Contains(commands, "[tool-activity]"):
				notify("item/completed", object{"item": object{
					"id": "review", "type": "reasoning", "summary": []string{"**Review the workspace.** Then verify the edit."},
				}})
				notify("item/completed", object{"item": object{
					"id": "where", "type": "commandExecution", "command": "pwd", "exitCode": 0,
				}})
				notify("item/completed", object{"item": object{
					"id": "edit", "type": "fileChange", "status": "failed", "changes": []object{{"path": "hello.go"}},
				}})
				notify("item/completed", object{"item": object{
					"id": "verify", "type": "reasoning", "summary": []string{"Check the remaining references."},
				}})
				notify("item/started", object{"item": object{
					"id": "version", "type": "commandExecution", "command": "go version",
				}})
				notify("item/started", object{"item": object{
					"id": "search", "type": "commandExecution", "command": "rg Greeting",
					"commandActions": []object{{"type": "search", "query": "Greeting"}},
				}})
			case strings.Contains(commands, "[thinking]"):
				if p["summary"] != "auto" {
					os.Exit(2)
				}
				thought := object{"type": "reasoning", "id": "thought", "summary": []string{}, "content": []string{}}
				notify("item/started", object{"item": thought})
				notify("item/reasoning/textDelta", object{"itemId": "thought", "contentIndex": 0, "delta": "Alternate reasoning."})
				notify("item/reasoning/summaryTextDelta", object{"itemId": "thought", "summaryIndex": 0, "delta": "Review the **"})
				notify("item/reasoning/summaryTextDelta", object{"itemId": "thought", "summaryIndex": 1, "delta": "Compare the results."})
				notify("item/reasoning/summaryTextDelta", object{"itemId": "thought", "summaryIndex": 0, "delta": "input**."})
				if strings.Contains(commands, "[hang]") {
					continue
				}
				notify("item/completed", object{"item": thought})
				notify("item/completed", object{"item": object{"type": "reasoning", "id": "snapshot", "summary": []string{"Confirm the answer."}}})
				complete("Done.")
			case strings.Contains(commands, "[wire]"):
				images := 0
				skills := []object{}
				for _, message := range messages {
					m := obj(message)
					if str(m["type"]) == "skill" {
						data, err := os.ReadFile(str(m["path"]))
						if err != nil {
							os.Exit(2)
						}
						skills = append(skills, object{"name": m["name"], "path": m["path"], "content": string(data)})
					}
					if str(m["type"]) == "localImage" {
						data, err := os.ReadFile(str(m["path"]))
						if err != nil || len(data) == 0 {
							os.Exit(2)
						}
						images++
					}
				}
				cwd, _ := os.Getwd()
				available := fixtureVisibleSkills(fixtureCodexSkills(cwd, extraRoots, disabledSkillNames, disabledSkillPaths))
				b, _ := json.Marshal(object{"native": native, "pid": os.Getpid(), "model": p["model"], "effort": p["effort"], "tier": p["serviceTier"], "images": images, "input": input, "skills": skills, "approval": approval, "sandbox": sandbox, "reviewer": reviewer, "instructions": prompt, "cwd": cwd, "availableSkills": available})
				complete("wire:" + string(b))
			case strings.HasPrefix(commands, "[chat-context]"):
				result, err := chatContextReceipt(fixtureMCP(config), input, strings.TrimSpace(strings.TrimPrefix(commands, "[chat-context]")))
				if err != nil {
					complete("Chat context error: " + err.Error())
				} else if strings.HasSuffix(commands, "[approval]") || strings.HasSuffix(commands, "[approval-fail]") {
					id := "approval-1"
					if strings.HasSuffix(commands, "[approval-fail]") {
						id = "approval-fail-once"
					}
					send(object{"id": id, "method": "item/commandExecution/requestApproval", "params": object{"threadId": native, "turnId": turn, "command": "echo approval-fixture"}})
				} else {
					complete(result)
				}
			case strings.Contains(commands, "[worktree-setup]"):
				value, err := os.ReadFile("setup-marker")
				if err != nil {
					complete(err.Error())
				} else {
					complete("Worktree setup: " + string(value))
				}
			case strings.Contains(commands, "[approval]") || strings.Contains(commands, "[approval-chain]"):
				send(object{"id": "approval-1", "method": "item/commandExecution/requestApproval", "params": object{"threadId": native, "turnId": turn, "command": "echo approval-fixture"}})
			case strings.Contains(commands, "[question-multi]"):
				send(object{
					"id":     "question-multi",
					"method": "item/tool/requestUserInput",
					"params": object{
						"threadId": native,
						"questions": []object{
							{
								"id":       "strategy",
								"header":   "Rollout",
								"question": "How should we roll this out?",
								"options": []object{
									{"label": "Canary", "description": "Start with 5% traffic"},
									{"label": "Direct", "description": "Ship to all users"},
								},
							},
							{
								"id":       "token",
								"header":   "Deploy key",
								"question": "Enter deploy token",
								"isSecret": true,
							},
						},
					},
				})
			case strings.Contains(commands, "[codex-elicitation]"):
				send(object{
					"id":     "codex-elicit-1",
					"method": "mcpServer/elicitation/request",
					"params": object{
						"threadId":   native,
						"turnId":     turn,
						"serverName": "fixture-mcp",
						"mode":       "form",
						"message":    "Configure MCP action",
						"requestedSchema": object{
							"type": "object",
							"properties": object{
								"env": object{
									"type":        "string",
									"title":       "Environment",
									"description": "Pick target environment",
									"enum":        []string{"staging", "prod"},
								},
								"retries": object{
									"type":        "integer",
									"title":       "Retries",
									"description": "Retry count",
								},
							},
							"required": []string{"env"},
						},
					},
				})
			case strings.Contains(commands, "[question-then-steer]"):
				pre := "Pre-question intro."
				notify("item/started", object{"item": object{"id": "pre-question", "type": "agentMessage", "text": ""}})
				notify("item/agentMessage/delta", object{"itemId": "pre-question", "delta": pre})
				notify("item/completed", object{"item": object{"id": "pre-question", "type": "agentMessage", "text": pre}})
				send(object{"id": "question-1", "method": "item/tool/requestUserInput", "params": object{"threadId": native, "questions": []object{{"id": "choice", "header": "Color", "question": "Choose a color", "options": []object{{"label": "Green (Recommended)", "description": "Calm"}, {"label": "Blue", "description": "Cool"}}}}}})
			case strings.Contains(commands, "[question]"):
				send(object{"id": "question-1", "method": "item/tool/requestUserInput", "params": object{"threadId": native, "questions": []object{{"id": "choice", "header": "Color", "question": "Choose a color", "options": []object{{"label": "Green", "description": "Calm"}, {"label": "Blue", "description": "Cool"}}}}}})
			case strings.Contains(commands, "[pausable]"):
				partialReply = "Partial reply before the pause"
				send(object{"method": "item/agentMessage/delta", "params": object{"threadId": native, "turnId": turn, "itemId": "partial-answer", "delta": partialReply}})
			case strings.Contains(commands, "[hang]") || strings.Contains(commands, "[finish-on-steer]") || strings.Contains(commands, "[disconnect-steer]"):
				send(object{"method": "turn/completed", "params": object{"threadId": "different-child-thread", "turn": object{"id": turn, "status": "completed"}}})
			case strings.Contains(commands, "[usage-update]"):
				send(object{"method": "account/rateLimits/updated", "params": object{
					"rateLimits": object{
						"limitId": "codex",
						"primary": object{"usedPercent": 64, "windowDurationMins": 300, "resetsAt": time.Now().Add(3 * time.Hour).Unix()},
					},
				}})
				complete("Usage updated.")
			case strings.Contains(commands, "[disconnect]"):
				os.Exit(1)
			case strings.HasPrefix(commands, "[delegate:"):
				target, _, _ := strings.Cut(strings.TrimPrefix(commands, "[delegate:"), "]")
				result, err := delegate(config, target)
				if err != nil {
					complete("Delegation error: " + err.Error())
				} else {
					complete(result)
				}
			default:
				time.Sleep(60 * time.Millisecond)
				complete("Session: " + native + "\n\nProfile: " + prompt + "\n\n" + input + "\n\n**已完成。**")
			}
		case "turn/steer":
			if str(p["expectedTurnId"]) != turn || str(p["threadId"]) != native {
				os.Exit(3)
			}
			if strings.Contains(fixtureCommands(input), "[disconnect-steer]") {
				os.Exit(1)
			}
			if strings.Contains(fixtureCommands(input), "[finish-on-steer]") {
				complete("Finished before steer")
				send(object{"id": frame["id"], "error": object{"message": "No active turn"}})
				continue
			}
			messages, _ := p["input"].([]any)
			text := str(obj(messages[0])["text"])
			send(object{"id": frame["id"], "result": object{"turnId": turn}})
			if !strings.Contains(fixtureCommands(text), "[hang]") {
				complete("Steered: " + text + "\n\nProfile: " + prompt)
			}
		case "turn/interrupt":
			commands := fixtureCommands(input)
			if strings.Contains(commands, "[unconfirmed-pause]") {
				return
			}
			items := []object{}
			if !strings.Contains(commands, "[missing-pause-input]") {
				items = append(items, object{"type": "userMessage", "id": "original-user-message", "clientId": clientMessageID})
			}
			if partialReply != "" {
				items = append(items, object{"type": "agentMessage", "id": "saved-partial-answer", "text": partialReply})
			}
			ended := object{"id": turn, "status": "interrupted", "completedAt": time.Now().Unix(), "items": items}
			if home := os.Getenv("CODEX_HOME"); home != "" {
				data, _ := json.Marshal(object{"threadId": native, "turns": []object{ended}})
				_ = os.MkdirAll(home, 0700)
				_ = os.WriteFile(fixtureCodexTurnFile(native), data, 0600)
			}
			send(object{"id": frame["id"], "result": object{}})
			send(object{"method": "turn/completed", "params": object{"threadId": native, "turn": ended}})
		}
	}
}

const streamLoadMarkdown = "### Step %d\n\nReviewing the module and its callers. The change keeps the public API stable while the\ninternal state moves into a single owner, so readers never observe a partial update.\n\n" +
	"- Read the configuration and validate defaults.\n- Update the handler and its tests.\n- Re-run the checks and review the output.\n\n" +
	"```go\nfunc (s *Store) Apply(ctx context.Context, change Change) error {\n\ts.mu.Lock()\n\tdefer s.mu.Unlock()\n\tif err := change.Validate(); err != nil {\n\t\treturn fmt.Errorf(\"apply: %%w\", err)\n\t}\n\ts.items[change.ID] = change.Item\n\treturn s.flush(ctx)\n}\n```\n\n" +
	"| Check | Result |\n| --- | --- |\n| Types | Passed |\n| Tests | Passed |\n\n"

// streamLoad simulates a long, busy Codex turn: answer text streams every
// 30ms and a command with 20–60 KB of output completes about once a second.
func streamLoad(thread, turn string, duration time.Duration) {
	notify := func(method string, params object) {
		params["threadId"], params["turnId"] = thread, turn
		send(object{"method": method, "params": params})
	}
	segment, step, offset := 0, 0, 0
	source, text := "", ""
	answer := func() string { return fmt.Sprintf("answer-%d", segment) }
	notify("item/started", object{"item": object{"id": answer(), "type": "agentMessage", "text": ""}})
	deadline, nextTool := time.Now().Add(duration), time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(30 * time.Millisecond)
		if offset >= len(source) {
			step++
			source, offset = fmt.Sprintf(streamLoadMarkdown, step), 0
		}
		end := min(offset+24, len(source))
		delta := source[offset:end]
		offset, text = end, text+delta
		notify("item/agentMessage/delta", object{"itemId": answer(), "delta": delta})
		if time.Now().Before(nextTool) {
			continue
		}
		nextTool = time.Now().Add(time.Second)
		notify("item/completed", object{"item": object{"id": answer(), "type": "agentMessage", "text": text}})
		id, command := fmt.Sprintf("command-%d", segment), fmt.Sprintf("go test ./internal/... -run Step%d", segment)
		notify("item/started", object{"item": object{"id": id, "type": "commandExecution", "command": command}})
		var output strings.Builder
		for line := 0; output.Len() < (20+segment*13%41)<<10; line++ {
			fmt.Fprintf(&output, "=== RUN   TestStep%d/case_%04d\n--- PASS: TestStep%d/case_%04d (0.%02ds)\n", segment, line, segment, line, line%100)
		}
		notify("item/completed", object{"item": object{"id": id, "type": "commandExecution", "command": command, "exitCode": 0, "status": "completed", "aggregatedOutput": output.String()}})
		segment, text = segment+1, ""
		notify("item/started", object{"item": object{"id": answer(), "type": "agentMessage", "text": ""}})
	}
	text += "\n\n**Stream load finished.**"
	notify("item/completed", object{"item": object{"id": answer(), "type": "agentMessage", "text": text}})
	send(object{"method": "turn/completed", "params": object{"threadId": thread, "turn": object{"id": turn, "status": "completed"}}})
}

func fixtureCodexTurnFile(threadID string) string {
	return filepath.Join(os.Getenv("CODEX_HOME"), "fixture-turn-"+filepath.Base(threadID)+".json")
}

type transport struct{ token string }

func (t transport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", t.token)
	return http.DefaultTransport.RoundTrip(r)
}
func fixtureMCP(config object) mcp.Transport {
	c := obj(config["mcp_servers.lever"])
	return fixtureHTTPMCP(str(c["url"]), str(obj(c["http_headers"])["Authorization"]))
}

func fixtureHTTPMCP(endpoint, authorization string) mcp.Transport {
	return &mcp.StreamableClientTransport{Endpoint: endpoint, HTTPClient: &http.Client{Transport: transport{authorization}}}
}

func connectFixtureMCP(ctx context.Context, transport mcp.Transport) (*mcp.ClientSession, error) {
	client := mcp.NewClient(&mcp.Implementation{Name: "fixture", Version: "1"}, nil)
	return client.Connect(ctx, transport, nil)
}

func delegate(config object, target string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	session, err := connectFixtureMCP(ctx, fixtureMCP(config))
	if err != nil {
		return "", err
	}
	defer session.Close()
	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		return "", err
	}
	canWait := slices.ContainsFunc(tools.Tools, func(t *mcp.Tool) bool { return t.Name == "delegate_wait" })
	in := object{"agentId": target, "requestKey": "fixture-task", "task": "Review the implementation"}
	if !canWait {
		in["autoWake"] = false
	}
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "delegate_start", Arguments: in})
	if err != nil {
		return "", err
	}
	if result.IsError {
		return "", errors.New(result.Content[0].(*mcp.TextContent).Text)
	}
	raw, _ := json.Marshal(result.StructuredContent)
	var d object
	_ = json.Unmarshal(raw, &d)
	// A retry must return the same execution, never start another child.
	again, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "delegate_start", Arguments: in})
	if err != nil {
		return "", err
	}
	againRaw, _ := json.Marshal(again.StructuredContent)
	if string(raw) != string(againRaw) {
		return "", fmt.Errorf("delegation was duplicated")
	}
	if !canWait {
		return string(raw), nil
	}
	result, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "delegate_wait", Arguments: object{"id": d["id"]}})
	if err != nil {
		return "", err
	}
	raw, _ = json.Marshal(result.StructuredContent)
	return string(raw), nil
}

func claude() {
	native := fmt.Sprintf("claude-%d", time.Now().UnixNano())
	var resumed, forkSession, pausable, toolInFlight bool
	modelName, effort, permission := "", "", ""
	instructions := ""
	mcpConfigPath := ""
	settings := object{}
	cwd, _ := os.Getwd()
	dirs := []string{cwd}
	var plugins []string
	var disallowedTools []string
	for i := 0; i < len(os.Args); i++ {
		arg := os.Args[i]
		if arg == "--resume" && i+1 < len(os.Args) {
			native = os.Args[i+1]
			resumed = true
		}
		if arg == "--fork-session" {
			forkSession = true
		}
		if arg == "--disallowedTools" {
			for j := i + 1; j < len(os.Args) && !strings.HasPrefix(os.Args[j], "-"); j++ {
				disallowedTools = append(disallowedTools, os.Args[j])
				i = j
			}
			continue
		}
		if i+1 < len(os.Args) {
			switch arg {
			case "--model":
				modelName = os.Args[i+1]
			case "--effort":
				effort = os.Args[i+1]
			case "--permission-mode":
				permission = os.Args[i+1]
			case "--settings":
				_ = json.Unmarshal([]byte(os.Args[i+1]), &settings)
			case "--add-dir":
				dirs = append(dirs, os.Args[i+1])
			case "--plugin-dir":
				plugins = append(plugins, os.Args[i+1])
			case "--mcp-config":
				mcpConfigPath = os.Args[i+1]
			}
		}
	}
	if strings.HasPrefix(native, "native-") {
		os.Exit(2)
	}
	if forkSession {
		native = fmt.Sprintf("claude-fork-%d", time.Now().UnixNano())
	}
	commands := fixtureClaudeSkills(dirs, plugins, obj(settings["skillOverrides"]))
	for _, name := range []string{"goal", "loop", "compact", "context"} {
		commands = append(commands, object{"name": name, "builtin": true})
	}
	if os.Getenv("LEVER_FIXTURE_PLUGIN_COMMANDS") == "1" {
		commands = append(commands, object{"name": "fixture-plugin:action"}, object{"name": "fixture-plugin:skill"})
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 65536), 32<<20)
	for scanner.Scan() {
		var f object
		_ = json.Unmarshal(scanner.Bytes(), &f)
		switch str(f["type"]) {
		case "control_request":
			r := obj(f["request"])
			if r["subtype"] == "interrupt" && pausable {
				writeClaudeFixtureMessage(native, "user", uuid.NewString())
				send(object{"type": "result", "subtype": "error_during_execution", "is_error": true, "terminal_reason": "aborted_streaming", "session_id": native})
				send(object{"type": "control_response", "response": object{"subtype": "success", "request_id": f["request_id"]}})
				continue
			}
			if r["subtype"] == "get_skills_dialog" {
				var skills []object
				for _, c := range commands {
					if c["builtin"] != true && c["name"] != "fixture-plugin:action" {
						skills = append(skills, c)
					}
				}
				send(object{"type": "control_response", "response": object{"subtype": "success", "request_id": f["request_id"], "response": object{"skills": skills}}})
			}
			if r["subtype"] == "generate_session_title" {
				send(object{"type": "control_response", "response": object{"subtype": "success", "request_id": f["request_id"], "response": object{"title": fixtureTitle(str(r["description"]))}}})
			}
			if r["subtype"] == "get_context_usage" {
				send(object{"type": "control_response", "response": object{"subtype": "success", "request_id": f["request_id"], "response": object{"totalTokens": 2000, "maxTokens": 10000}}})
			}
			if str(r["subtype"]) == "get_usage" {
				recordFixtureUsageProbe("claude")
				if os.Getenv("LEVER_FIXTURE_USAGE_ERROR") == "1" {
					send(object{"type": "control_response", "response": object{
						"subtype": "error", "request_id": f["request_id"], "error": "usage request failed",
					}})
					continue
				}
				if delayMs, _ := strconv.Atoi(os.Getenv("LEVER_FIXTURE_USAGE_DELAY_MS")); delayMs > 0 {
					time.Sleep(time.Duration(delayMs) * time.Millisecond)
				}
				fiveHourUsed := 68.5
				if raw := os.Getenv("LEVER_FIXTURE_USAGE_PERCENT"); raw != "" {
					if v, err := strconv.ParseFloat(raw, 64); err == nil {
						fiveHourUsed = v
					}
				}
				usage := object{
					"rate_limits_available": true,
					"rate_limits": object{
						"five_hour": object{"utilization": fiveHourUsed,
							"resets_at": time.Now().UTC().Add(4 * time.Hour).Format(time.RFC3339)},
						"seven_day": object{"utilization": 24, "resets_at": nil},
					},
				}
				send(object{"type": "control_response", "response": object{
					"subtype": "success", "request_id": f["request_id"], "response": usage,
				}})
			}
			if str(r["subtype"]) == "initialize" {
				instructions = str(r["appendSystemPrompt"])
				fast := "off"
				if settings["fastMode"] == true {
					fast = "on"
				}
				send(object{"type": "control_response", "response": object{"subtype": "success", "request_id": f["request_id"], "response": object{"commands": commands, "fast_mode_state": fast, "models": []object{{"value": "default", "displayName": "Claude Sonnet", "supportsFastMode": true, "supportedEffortLevels": []string{"low", "medium", "high", "max"}}, {"value": "claude-review", "displayName": "Claude Opus", "supportsFastMode": true, "supportedEffortLevels": []string{"low", "high", "max"}}}}}})
			}
			if str(r["subtype"]) == "set_permission_mode" {
				permission = str(r["mode"])
				send(object{"type": "control_response", "response": object{"subtype": "success", "request_id": f["request_id"], "response": object{}}})
			}
			if str(r["subtype"]) == "set_model" {
				if os.Getenv("LEVER_FIXTURE_REJECT_SET_MODEL") == "1" {
					send(object{"type": "control_response", "response": object{"subtype": "error", "request_id": f["request_id"], "error": "set_model unsupported"}})
					continue
				}
				modelName = str(r["model"])
				send(object{"type": "control_response", "response": object{"subtype": "success", "request_id": f["request_id"], "response": object{}}})
			}
			if str(r["subtype"]) == "apply_flag_settings" {
				patch := obj(r["settings"])
				if val, exists := patch["effortLevel"]; exists {
					if val == nil {
						effort = ""
					} else {
						effort = str(val)
					}
				}
				if val, exists := patch["fastMode"]; exists {
					settings["fastMode"] = val
				}
				send(object{"type": "control_response", "response": object{"subtype": "success", "request_id": f["request_id"], "response": object{}}})
			}
		case "control_response":
			r := obj(f["response"])
			if r["request_id"] == "subagent-approval" {
				finishClaudeSubagent(native)
			}
			if r["request_id"] == "claude-approval" {
				text := "Claude received " + permission + " and " + str(obj(r["response"])["behavior"])
				send(object{"type": "assistant", "message": object{"id": "msg-approval", "content": []object{{"type": "text", "text": text}}}})
				send(object{"type": "result", "subtype": "success", "session_id": native, "result": text})
			}
			if r["request_id"] == "claude-question" || r["request_id"] == "claude-elicitation" || r["request_id"] == "claude-exit-plan" || r["request_id"] == "claude-suggestions" {
				if resp := obj(r["response"]); str(resp["behavior"]) == "allow" {
					if updates, ok := resp["updatedPermissions"].([]any); ok {
						for _, raw := range updates {
							if u := obj(raw); str(u["type"]) == "setMode" && str(u["mode"]) != "" {
								permission = str(u["mode"])
							}
						}
					}
				}
				data, _ := json.Marshal(r["response"])
				text := "Claude question: " + string(data)
				send(object{"type": "assistant", "message": object{"id": "msg-question", "content": []object{{"type": "text", "text": text}}}})
				send(object{"type": "result", "subtype": "success", "session_id": native, "result": text})
			}
			if r["request_id"] == "claude-unknown-control" {
				text := "unknown control subtype=" + str(r["subtype"])
				send(object{"type": "assistant", "message": object{"id": "msg-unknown", "content": []object{{"type": "text", "text": text}}}})
				send(object{"type": "result", "subtype": "success", "session_id": native, "result": text})
			}
		case "user":
			if toolInFlight {
				toolInFlight = false
				if f["priority"] != "next" {
					send(object{"type": "result", "subtype": "error_during_execution", "is_error": true, "terminal_reason": "aborted_tools"})
					continue
				}
				send(object{"type": "user", "message": object{"content": []object{{"type": "tool_result", "tool_use_id": "original-tool", "content": "original tool finished"}}}})
			}
			if str(f["priority"]) == "now" {
				send(object{"type": "result", "terminal_reason": "aborted_streaming", "subtype": "success", "session_id": native})
			}
			send(object{"type": "user", "uuid": f["uuid"], "message": f["message"], "isReplay": true})
			content, _ := obj(f["message"])["content"].([]any)
			text := str(obj(f["message"])["content"])
			if len(content) > 0 {
				var parts []string
				for _, block := range content {
					if b := obj(block); str(b["type"]) == "text" {
						parts = append(parts, str(b["text"]))
					}
				}
				text = strings.Join(parts, "\n")
			}
			if content != nil && len(content) == 0 {
				if !resumed {
					os.Exit(3)
				}
				if _, err := os.Stat(claudeFixtureTranscript(native)); err != nil {
					os.Exit(3)
				}
				text = "Continued from the saved native turn"
			}
			if strings.Contains(fixtureCommands(text), "[fail-after-partial]") {
				if !resumed {
					native = uuid.NewString()
				}
				writeClaudeFixtureMessage(native, "user", str(f["uuid"]))
				if strings.TrimSpace(text) == "/clear" {
				native = uuid.NewString()
				send(object{"type": "conversation_reset"})
				send(object{"type": "system", "subtype": "init", "session_id": native})
				send(object{"type": "assistant", "message": object{"id": "msg-clear", "content": []object{{"type": "text", "text": "Cleared to " + native}}}})
				send(object{"type": "result", "subtype": "success", "session_id": native, "result": "Cleared to " + native})
				continue
			}
			send(object{"type": "system", "subtype": "init", "session_id": native})
				send(object{"type": "assistant", "message": object{"id": "msg-1", "content": []object{{"type": "text", "text": "Partial reply before failure"}}}})
				send(object{"type": "result", "subtype": "error_during_execution", "is_error": true, "errors": []string{"Claude fixture failed after partial output"}, "session_id": native})
				continue
			}
			if strings.Contains(fixtureCommands(text), "[fail-before-output]") {
				if strings.TrimSpace(text) == "/clear" {
				native = uuid.NewString()
				send(object{"type": "conversation_reset"})
				send(object{"type": "system", "subtype": "init", "session_id": native})
				send(object{"type": "assistant", "message": object{"id": "msg-clear", "content": []object{{"type": "text", "text": "Cleared to " + native}}}})
				send(object{"type": "result", "subtype": "success", "session_id": native, "result": "Cleared to " + native})
				continue
			}
			send(object{"type": "system", "subtype": "init", "session_id": native})
				send(object{"type": "result", "subtype": "error_during_execution", "is_error": true, "errors": []string{"Claude fixture failed before output"}, "session_id": native})
				continue
			}
			if strings.Contains(fixtureCommands(text), "[pausable]") {
				if !resumed {
					native = uuid.NewString()
				}
				pausable = true
				writeClaudeFixtureMessage(native, "user", str(f["uuid"]))
				if strings.TrimSpace(text) == "/clear" {
				native = uuid.NewString()
				send(object{"type": "conversation_reset"})
				send(object{"type": "system", "subtype": "init", "session_id": native})
				send(object{"type": "assistant", "message": object{"id": "msg-clear", "content": []object{{"type": "text", "text": "Cleared to " + native}}}})
				send(object{"type": "result", "subtype": "success", "session_id": native, "result": "Cleared to " + native})
				continue
			}
			send(object{"type": "system", "subtype": "init", "session_id": native})
				send(object{"type": "stream_event", "event": object{"type": "message_start", "message": object{"id": "claude-partial"}}})
				send(object{"type": "stream_event", "event": object{"type": "content_block_start", "index": 0, "content_block": object{"type": "text", "text": "Partial reply before the pause"}}})
				continue
			}
			if strings.Contains(fixtureCommands(text), "[wire]") {
				images := 0
				for _, block := range content {
					m := obj(block)
					if str(m["type"]) == "image" {
						source := obj(m["source"])
						data, err := base64.StdEncoding.DecodeString(str(source["data"]))
						if err != nil || len(data) == 0 || str(source["media_type"]) != "image/png" {
							os.Exit(2)
						}
						images++
					}
				}
				b, _ := json.Marshal(object{"native": native, "pid": os.Getpid(), "entrypoint": os.Getenv("CLAUDE_CODE_ENTRYPOINT"), "model": modelName, "effort": effort, "fast": settings["fastMode"], "images": images, "input": text, "instructions": instructions, "permission": permission, "disallowedTools": disallowedTools, "cwd": cwd, "availableSkills": fixtureVisibleSkills(commands)})
				text = "wire:" + string(b)
			}
			if strings.TrimSpace(text) == "/clear" {
				native = uuid.NewString()
				send(object{"type": "conversation_reset"})
				send(object{"type": "system", "subtype": "init", "session_id": native})
				send(object{"type": "assistant", "message": object{"id": "msg-clear", "content": []object{{"type": "text", "text": "Cleared to " + native}}}})
				send(object{"type": "result", "subtype": "success", "session_id": native, "result": "Cleared to " + native})
				continue
			}
			send(object{"type": "system", "subtype": "init", "session_id": native})
			if fixtureClaudeCommand(native, text) {
				continue
			}
			if cmdText := fixtureCommands(text); strings.HasPrefix(cmdText, "[chat-context]") {
				var transport mcp.Transport
				if raw, err := os.ReadFile(mcpConfigPath); err == nil {
					var cfg object
					_ = json.Unmarshal(raw, &cfg)
					lever := obj(obj(cfg["mcpServers"])["lever"])
					if str(lever["url"]) != "" {
						transport = fixtureHTTPMCP(str(lever["url"]), str(obj(lever["headers"])["Authorization"]))
					}
				}
				replyText, err := chatContextReceipt(transport, text, strings.TrimSpace(strings.TrimPrefix(cmdText, "[chat-context]")))
				if err != nil {
					replyText = "Chat context error: " + err.Error()
				}
				send(object{"type": "assistant", "message": object{"id": "msg-mcp", "content": []object{{"type": "text", "text": replyText}}}})
				send(object{"type": "result", "subtype": "success", "session_id": native, "result": replyText})
				continue
			}
			if strings.Contains(fixtureCommands(text), "[claude-async-subagent]") {
				send(object{"type": "assistant", "message": object{"id": "async-call", "content": []object{{
					"type": "tool_use", "id": "async-1", "name": "Agent", "input": object{"description": "Background audit", "prompt": "Audit repo", "run_in_background": true},
				}}}})
				send(object{"type": "system", "subtype": "task_started", "session_id": native, "task_type": "local_agent", "tool_use_id": "async-1", "task_id": "bg-task-1", "description": "Background audit"})
				send(object{"type": "user", "tool_use_result": object{"isAsync": true, "status": "async_launched", "agentId": "bg-task-1"}, "message": object{"content": []object{{
					"type": "tool_result", "tool_use_id": "async-1", "content": "Async agent launched successfully.",
				}}}})
				send(object{"type": "assistant", "message": object{"id": "async-parent", "content": []object{{"type": "text", "text": "Launched background audit."}}}})
				send(object{"type": "result", "subtype": "success", "session_id": native, "result": "Launched background audit."})
				go func(sid string) {
					time.Sleep(40 * time.Millisecond)
					send(object{"type": "user", "isMeta": true, "origin": object{"kind": "peer", "senderTaskId": "bg-task-1", "handback": true, "handbackReportText": "Detailed handback report."}})
					send(object{"type": "system", "subtype": "task_notification", "session_id": sid, "task_id": "bg-task-1", "status": "completed", "summary": "Pointer summary"})
					send(object{"type": "system", "subtype": "init", "session_id": sid})
					send(object{"type": "assistant", "message": object{"id": "async-wake", "content": []object{{"type": "text", "text": "Audit complete from wake turn."}}}})
					send(object{"type": "result", "subtype": "success", "session_id": sid, "result": "Audit complete from wake turn."})
				}(native)
				continue
			}
			if strings.Contains(fixtureCommands(text), "[claude-unknown-control]") {
				send(object{"type": "control_request", "request_id": "claude-unknown-control", "request": object{"subtype": "future_control_method"}})
				continue
			}
			if strings.Contains(fixtureCommands(text), "[claude-suggestions]") {
				send(object{"type": "control_request", "request_id": "claude-suggestions", "request": object{
					"subtype":         "can_use_tool",
					"tool_name":       "Bash",
					"tool_use_id":     "tu-sug-1",
					"decision_reason": "\x1b[33mNeeds confirmation\x1b[0m",
					"blocked_path":    "/etc/hosts",
					"input":           object{"command": "cat /etc/hosts"},
					"permission_suggestions": []object{
						{"type": "addRules", "rules": []object{{"toolName": "Bash"}}, "behavior": "allow", "destination": "localSettings"},
					},
				}})
				continue
			}
			if strings.Contains(fixtureCommands(text), "[claude-exit-plan]") {
				send(object{"type": "control_request", "request_id": "claude-exit-plan", "request": object{
					"subtype":     "can_use_tool",
					"tool_name":   "ExitPlanMode",
					"tool_use_id": "tu-plan-1",
					"input":       object{"plan": "1. Edit main.go\n2. Run tests"},
				}})
				continue
			}
			if strings.Contains(fixtureCommands(text), "[claude-rich-tools]") {
				send(object{"type": "system", "subtype": "status", "status": "compacting"})
				send(object{"type": "system", "subtype": "compact_boundary", "compact_metadata": object{"post_tokens": 1200}})
				send(object{"type": "system", "subtype": "api_retry", "attempt": 1, "max_retries": 3, "error_status": 429})
				send(object{"type": "assistant", "message": object{"id": "rich-1", "content": []object{
					{"type": "tool_use", "id": "t-bash", "name": "Bash", "input": object{"command": "grep foo bar.go"}},
					{"type": "tool_use", "id": "t-edit", "name": "Edit", "input": object{"file_path": filepath.Join(cwd, "bar.go")}},
					{"type": "server_tool_use", "id": "t-web", "name": "web_search", "input": object{"query": "claude code"}},
					{"type": "web_search_tool_result", "tool_use_id": "t-web", "content": "search result ok"},
					{"type": "tool_use", "id": "t-todo", "name": "TodoWrite", "input": object{"todos": []object{{"content": "Step A", "status": "completed"}, {"content": "Step B", "status": "in_progress"}}}},
				}}})
				send(object{"type": "user", "tool_use_result": object{"stdout": "", "stderr": "no match", "exitCode": 1}, "message": object{"content": []object{
					{"type": "tool_result", "tool_use_id": "t-bash", "is_error": true, "content": "Exit code 1\nno match"},
				}}})
				send(object{"type": "user", "tool_use_result": object{"filePath": filepath.Join(cwd, "bar.go"), "structuredPatch": []object{{"oldStart": 1, "oldLines": 1, "newStart": 1, "newLines": 1, "lines": []string{"-old", "+new"}}}}, "message": object{"content": []object{
					{"type": "tool_result", "tool_use_id": "t-edit", "content": "ok"},
				}}})
				send(object{"type": "assistant", "message": object{"id": "rich-2", "content": []object{{"type": "text", "text": "All checked."}}}})
				send(object{"type": "result", "subtype": "success", "session_id": native, "result": "All checked."})
				continue
			}
			if strings.Contains(fixtureCommands(text), "[subagents]") {
				startClaudeSubagents(native)
				continue
			}
			if strings.Contains(fixtureCommands(text), "[claude-approval]") {
				send(object{"type": "control_request", "request_id": "claude-approval", "request": object{"subtype": "can_use_tool", "tool_name": "Bash", "input": object{"command": "echo claude-fixture"}}})
				continue
			}
			if strings.Contains(fixtureCommands(text), "[claude-question]") {
				send(object{
					"type":       "control_request",
					"request_id": "claude-question",
					"request": object{
						"subtype":   "can_use_tool",
						"tool_name": "AskUserQuestion",
						"input": object{
							"questions": []object{
								{
									"header":      "Auth",
									"question":    "Which auth method?",
									"multiSelect": false,
									"options": []object{
										{"label": "OAuth", "description": "Browser login", "preview": "```ts\nuseOAuth()\n```"},
										{"label": "API Key", "description": "Static token"},
									},
								},
								{
									"header":      "Scopes",
									"question":    "Select scopes",
									"multiSelect": true,
									"options": []object{
										{"label": "read", "description": "Read data"},
										{"label": "write", "description": "Modify data"},
									},
								},
							},
						},
					},
				})
				continue
			}
			if strings.Contains(fixtureCommands(text), "[claude-elicitation]") {
				send(object{
					"type":       "control_request",
					"request_id": "claude-elicitation",
					"request": object{
						"subtype": "elicitation",
						"mode":    "form",
						"message": "Pick a region",
						"requested_schema": object{
							"type": "object",
							"properties": object{
								"region": object{"type": "string", "title": "Region", "description": "Choose region", "enum": []string{"us", "eu"}},
							},
							"required": []string{"region"},
						},
					},
				})
				continue
			}
			if strings.Contains(fixtureCommands(text), "[hang]") {
				continue
			}
			if strings.Contains(fixtureCommands(text), "[steer-tool]") {
				toolInFlight = true
				send(object{"type": "assistant", "message": object{"id": "before-steer", "content": []object{{"type": "text", "text": "before steer"}, {"type": "tool_use", "name": "Read", "id": "original-tool"}}}})
				continue
			}
			send(object{"type": "stream_event", "event": object{"type": "message_start", "message": object{"id": "msg-1"}}})
			index := 0
			if strings.Contains(fixtureCommands(text), "[thinking]") {
				thought := object{"type": "thinking", "thinking": ""}
				send(object{"type": "stream_event", "event": object{"type": "content_block_start", "index": index, "content_block": thought}})
				for _, delta := range []string{"Review the **", "input**."} {
					send(object{"type": "stream_event", "event": object{"type": "content_block_delta", "index": index, "delta": object{"type": "thinking_delta", "thinking": delta}}})
				}
				send(object{"type": "assistant", "message": object{"id": "msg-1", "content": []object{thought}}})
				send(object{"type": "stream_event", "event": object{"type": "content_block_stop", "index": index}})
				index++
				text = "Done."
			}
			send(object{"type": "stream_event", "event": object{"type": "content_block_start", "index": index, "content_block": object{"type": "text", "text": ""}}})
			send(object{"type": "stream_event", "event": object{"type": "content_block_delta", "index": index, "delta": object{"type": "text_delta", "text": text}}})
			send(object{"type": "assistant", "message": object{"id": "msg-1", "content": []object{{"type": "text", "text": text}}}})
			if strings.Contains(fixtureCommands(text), "[usage-update]") {
				send(object{"type": "rate_limit_event", "rate_limit_info": object{
					"status":        "allowed",
					"rateLimitType": "five_hour",
					"utilization":   0.42,
					"resetsAt":      time.Now().Add(3 * time.Hour).Unix(),
				}})
			}
			send(object{"type": "result", "parent_tool_use_id": "child-1", "subtype": "success", "result": "child-only"})
			send(object{"type": "result", "subtype": "success", "session_id": native, "result": text})
		}
	}
}

func claudeFixtureTranscript(session string) string {
	return filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "projects", "fixture", filepath.Base(session)+".jsonl")
}

func writeClaudeFixtureMessage(session, kind, id string) {
	path := claudeFixtureTranscript(session)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		panic(err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		panic(err)
	}
	defer file.Close()
	if err := json.NewEncoder(file).Encode(object{"uuid": id, "type": kind}); err != nil {
		panic(err)
	}
}

func fixtureVersionAtLeast(raw string, major, minor, patch int) bool {
	parts := strings.Split(strings.TrimSpace(raw), ".")
	if len(parts) < 3 {
		return false
	}
	got := [3]int{}
	for i := range 3 {
		n, err := strconv.Atoi(parts[i])
		if err != nil {
			return false
		}
		got[i] = n
	}
	want := [3]int{major, minor, patch}
	for i := range 3 {
		if got[i] != want[i] {
			return got[i] > want[i]
		}
	}
	return true
}
