package provider

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"lever/internal/device"
	"lever/internal/model"
	"lever/internal/workspace"
)

func claudeItemPhase(stopReason string) model.ItemPhase {
	switch stopReason {
	case "end_turn", "stop_sequence", "max_tokens":
		return model.ItemPhaseFinal
	case "tool_use":
		return model.ItemPhaseCommentary
	default:
		return ""
	}
}

func isClaudeNoResponseSynthetic(m object) bool {
	if m["model"] != "<synthetic>" {
		return false
	}
	blocks := arr(m["content"])
	if len(blocks) == 0 {
		return true
	}
	for _, raw := range blocks {
		b := obj(raw)
		if str(b["type"]) != "text" {
			return false
		}
		text := strings.TrimSpace(str(b["text"]))
		if text != "" && text != "No response requested." {
			return false
		}
	}
	return true
}

func claudePermission(permission string) string {
	switch permission {
	case "accept_edits":
		return "acceptEdits"
	case "auto", "plan":
		return permission
	case "dont_ask":
		return "dontAsk"
	case "full_access":
		return "bypassPermissions"
	default:
		return "default"
	}
}

func claudePermissionFromNative(mode string) string {
	switch mode {
	case "acceptEdits":
		return "accept_edits"
	case "auto", "plan":
		return mode
	case "dontAsk":
		return "dont_ask"
	case "bypassPermissions":
		return "full_access"
	default:
		return "ask"
	}
}

func claudeDisallowedTools(in Input) []string {
	var tools []string
	if in.ManagedSubagents || in.Session.Subagent {
		tools = append(tools, "Agent", "Task")
	}
	if in.DisableWriteTools {
		tools = append(tools, "Edit", "Write", "MultiEdit", "NotebookEdit", "ExitPlanMode")
	}
	return tools
}

func claudePlanExitOptions(in Input) []model.QuestionOption {
	if in.DisableWriteTools {
		return nil
	}
	var options []model.QuestionOption
	if PermissionWithinCeiling("accept_edits", in.MaxPermissionMode) {
		options = append(options, model.QuestionOption{
			ID:    claudePlanOptAcceptEdits,
			Label: "Approve and auto-accept edits",
		})
	}
	if PermissionWithinCeiling("ask", in.MaxPermissionMode) {
		options = append(options, model.QuestionOption{
			ID:    claudePlanOptDefault,
			Label: "Approve and review each edit",
		})
	}
	return options
}

type claudePermissionChange struct {
	reqID string
	mode  string
	done  chan error
}

func validateClaudeCommandAndSkills(command string, plan SkillPlan, commands []model.Reference) error {
	if (command == "goal" || command == "loop" || command == "compact") && !slices.ContainsFunc(commands, func(c model.Reference) bool { return c.Name == command }) {
		return fmt.Errorf("This Claude runtime does not provide /%s", command)
	}
	return verifySkillPolicy(plan, commands)
}

func claude(ctx context.Context, in Input, sink Sink) (outcome error) {
	if in.Selection.EffectiveSpeed() == model.SpeedUltrafast {
		return errors.New("Claude Code does not support Ultrafast mode")
	}
	stateDir, _ := ctx.Value(stateDirKey{}).(string)

	messageID := in.RunID
	if in.Recovery != nil {
		defaultRuntimePool.evict(stateDir, EvictFilter{SessionID: in.Session.ID})
		if err := checkClaudeContinuation(ctx, in); err != nil {
			if in.Recovery.ResumeFailed && errors.Is(err, errClaudeInputNotSaved) {
				// Claude never persisted this run's prompt to its transcript, so an empty
				// continuation frame cannot succeed; resend cleanly with the original input.
				in.Recovery = nil
			} else {
				return err
			}
		} else {
			// An empty stream-json input starts generation from the saved conversation.
			// The receipt UUID identifies this request without resending any user data.
			messageID = uuid.NewString()
		}
	}
	path, err := Executable(ctx, in.Provider)
	if err != nil {
		return err
	}
	in.prepareSlashPrompt()
	command, _ := in.command()
	profile := in.Profile
	filteredProviderArgs, userSettings, extraPrompt := extractClaudeUserArgs(in.Provider.Args)
	profile.Instructions = combineClaudeInstructions(profile.Instructions, extraPrompt)
	in.Profile = profile
	nativePermission := resolveClaudePermissionMode(in.Provider, userSettings, claudePermission(in.Selection.Permission))
	cwd := workspace.CWD(in.Session.Scope)
	entrypoint := claudeProcessEntrypoint(in.Provider)
	allowResumeDialog := in.Recovery == nil && command != "compact" && (in.Provider.IdleCompaction == "onReturn" || in.Provider.IdleCompaction == "beforeCacheExpires")
	var addDirs []string
	if in.Assets != "" {
		addDirs = append(addDirs, in.Assets)
	}
	for _, root := range in.Session.Scope.Roots {
		if root.ID != in.Session.Scope.PrimaryRootID {
			addDirs = append(addDirs, root.Path)
		}
	}
	addDirs = append(addDirs, in.Skills.ClaudeDirectories...)
	for _, file := range in.Attachments {
		if in.Assets == "" || !workspace.Contains(in.Assets, file.Path) {
			addDirs = append(addDirs, filepath.Dir(file.Path))
		}
	}
	spec := newClaudeLaunchSpec(in, path, cwd, entrypoint, addDirs)

	content := []object{}
	if in.Recovery == nil {
		content, err = claudeContent(in)
		if err != nil {
			return err
		}
	}

	fastMode := in.Selection.EffectiveSpeed() == model.SpeedFast
	var r *claudeResident
	var reused bool
	if in.Recovery == nil && in.ForkSourceNativeID == "" && !in.Skills.Changed && runtimePoolEnabled("claude") {
		if raw, ok := defaultRuntimePool.takeMatch(stateDir, in.Session.ID, "claude", in.Session.NativeID, spec); ok {
			prev := raw.(*claudeResident)
			if prev.staleOnDisk(path, in.Provider, in.Session.NativeID) {
				prev.close()
				prev = nil
			}
			if prev != nil {
				if err := validateClaudeCommandAndSkills(command, in.Skills, prev.commands); err != nil {
					defaultRuntimePool.park(stateDir, in.Session.ID, prev)
					return err
				}
			}
			if prev != nil && prev.getPermission() != nativePermission {
				if err := setClaudePermissionMode(ctx, prev, nativePermission); err != nil {
					prev.close()
					if ctx.Err() != nil {
						return ctx.Err()
					}
					prev = nil
				}
			}
			if prev != nil && prev.model != in.Selection.Model {
				// Clearing back to the CLI default has no explicit wire model name; restart cleanly.
				if in.Selection.Model == "" {
					prev.close()
					prev = nil
				} else if err := setClaudeModel(ctx, prev, in.Selection.Model); err != nil {
					prev.close()
					if ctx.Err() != nil {
						return ctx.Err()
					}
					prev = nil
				}
			}
			if prev != nil && (prev.effort != in.Selection.Effort || prev.fast != fastMode) {
				if fastMode && !prev.fast && !prev.fastAvailable {
					// Restart so initialize confirms fast_mode_state / disabled reason authoritatively.
					prev.close()
					prev = nil
				} else {
					patch := object{}
					if prev.effort != in.Selection.Effort {
						if in.Selection.Effort == "" || in.Selection.Effort == "auto" {
							patch["effortLevel"] = nil
						} else {
							patch["effortLevel"] = in.Selection.Effort
						}
					}
					if prev.fast != fastMode {
						patch["fastMode"] = fastMode
					}
					if err := applyClaudeFlagSettings(ctx, prev, patch); err != nil {
						prev.close()
						if ctx.Err() != nil {
							return ctx.Err()
						}
						prev = nil
					} else {
						prev.effort = in.Selection.Effort
						prev.fast = fastMode
					}
				}
			}
			if prev != nil {
				if prev.mcpRelay != nil && prev.mcpRelay.server != nil {
					if err := prev.mcpRelay.set(in.MCPURL, in.MCPToken); err != nil {
						prev.close()
						return err
					}
				} else if in.MCPURL != "" && (!in.StableMCPToken || prev.mcpEndpoint != in.MCPURL+"\x00"+in.MCPToken) {
					prev.close()
					prev = nil
				}
				if prev != nil {
					if prev.cliRelay != nil {
						if err := prev.cliRelay.set(in.MCPURL, in.ContextToken); err != nil {
							prev.close()
							return err
						}
					} else if hasAgentCLIEndpoint(in.MCPURL, in.ContextToken) {
						prev.close()
						prev = nil
					}
				}
			}
			if prev != nil {
				r, reused = prev, true
			}
		}
	} else {
		defaultRuntimePool.evict(stateDir, EvictFilter{SessionID: in.Session.ID})
	}

	prunedEmptySession := false
	if r == nil {
		if in.Recovery == nil && in.Session.NativeID != "" {
			if pruned, hasClean := pruneClaudeTrailingRefusal(in.Provider, in.Session.NativeID); pruned && !hasClean {
				prunedEmptySession = true
			}
		}
		args := []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--include-partial-messages", "--replay-user-messages", "--permission-mode", nativePermission, "--allow-dangerously-skip-permissions", "--permission-prompt-tool", "stdio"}
		if disallowed := claudeDisallowedTools(in); len(disallowed) > 0 {
			args = append(args, "--disallowedTools")
			args = append(args, disallowed...)
		}
		if in.Selection.Model != "" {
			args = append(args, "--model", in.Selection.Model)
		}
		if in.Selection.Effort != "" {
			args = append(args, "--effort", in.Selection.Effort)
		}
		if in.Provider.Chrome && !slices.Contains(in.Provider.Args, "--chrome") {
			args = append(args, "--chrome")
		}
		leverSettings := object{"fastMode": fastMode}
		if userSettings["alwaysThinkingEnabled"] != false {
			if _, explicit := userSettings["showThinkingSummaries"]; !explicit {
				leverSettings["showThinkingSummaries"] = true
			}
		}
		if in.Provider.IdleCompaction == "off" {
			leverSettings["idleCompaction"] = false
		}
		settings := mergeClaudeSettings(userSettings, leverSettings)
		args = append(args, claudeSkillArguments(in.Session.Scope, in.Skills, settings)...)
		if in.Session.NativeID != "" {
			if prunedEmptySession {
				args = append(args, "--session-id", in.Session.NativeID)
			} else {
				args = append(args, "--resume", in.Session.NativeID)
			}
		} else if in.ForkSourceNativeID != "" {
			args = append(args, "--resume", in.ForkSourceNativeID, "--fork-session")
		}
		if in.Assets != "" {
			args = append(args, "--add-dir", in.Assets)
		}
		for _, file := range in.Attachments {
			if in.Assets == "" || !workspace.Contains(in.Assets, file.Path) {
				args = append(args, "--add-dir", filepath.Dir(file.Path))
			}
		}
		var relay *claudeMCPRelay
		var mcpEndpoint string
		if in.MCPURL != "" || len(in.MCPServers) > 0 {
			cfgDir := mcpConfigTempDir(stateDir, in.LeverDataDir)
			if in.StableMCPToken {
				relay, err = newClaudeDirectMCPConfig(cfgDir, in.MCPURL, in.MCPToken, in.MCPServers...)
				mcpEndpoint = in.MCPURL + "\x00" + in.MCPToken
			} else {
				relay, err = newClaudeMCPRelay(cfgDir, in.MCPURL, in.MCPToken, in.MCPServers...)
			}
			if err != nil {
				return err
			}
			args = append(args, "--mcp-config", relay.configPath)
		}
		var cliRelay *agentCLIRelay
		var cliSpec agentCLIEnvSpec
		if hasAgentCLIEndpoint(in.MCPURL, in.ContextToken) {
			cliRelay, err = newAgentCLIRelay(in.MCPURL, in.ContextToken)
			if err != nil {
				if relay != nil {
					relay.close()
				}
				return err
			}
			cliURL, cliToken := cliRelay.endpoint()
			dataDir := in.LeverDataDir
			if dataDir == "" {
				dataDir = stateDir
			}
			cliSpec = agentCLIEnvSpec{dataDir: dataDir, url: cliURL, token: cliToken}
		}
		cmd := device.Command(path, filteredProviderArgs...)
		cmd.Args = append(cmd.Args, args...)
		if err := applyProfile(cmd, in.Provider); err != nil {
			if relay != nil {
				relay.close()
			}
			if cliRelay != nil {
				cliRelay.close()
			}
			return err
		}
		applyWorkspaceEnv(cmd, in.Provider, in.WorkspaceEnv)
		if in.NativeSubagentModel != "" {
			cmd.Env = setEnv(cmd.Env, "CLAUDE_CODE_SUBAGENT_MODEL="+in.NativeSubagentModel, "CLAUDE_CODE_SUBAGENT_MODEL_FORCE=1")
		}
		if in.Session.ID != "" && envValue(cmd.Env, "CLAUDE_CODE_TASK_LIST_ID") == "" {
			cmd.Env = setEnv(cmd.Env, "CLAUDE_CODE_TASK_LIST_ID="+in.Session.ID)
		}
		if in.Recovery != nil && in.Session.NativeID != "" {
			if envValue(cmd.Env, "MCP_CONNECTION_NONBLOCKING") == "" {
				cmd.Env = setEnv(cmd.Env, "MCP_CONNECTION_NONBLOCKING=0")
			}
			if envValue(cmd.Env, "CLAUDE_CODE_RESUME_INTERRUPTED_TURN") == "" {
				cmd.Env = setEnv(cmd.Env, "CLAUDE_CODE_RESUME_INTERRUPTED_TURN=1")
			}
			if envValue(cmd.Env, "CLAUDE_CODE_RESUME_REASON") == "" {
				cmd.Env = setEnv(cmd.Env, "CLAUDE_CODE_RESUME_REASON=user_resume")
			}
		}
		applyClaudeMemoryEnv(cmd, in.Profile.DisableNativeMemory)
		applyAgentCLIEnv(cmd, cliSpec)
		cmd.Dir = cwd
		p, err := device.Start(cmd)
		if err != nil {
			if relay != nil {
				relay.close()
			}
			if cliRelay != nil {
				cliRelay.close()
			}
			return err
		}
		r = &claudeResident{
			p:              p,
			agentID:        in.Session.AgentID,
			providerID:     in.Provider.ID,
			cwd:            cwd,
			addDirs:        slices.Clone(addDirs),
			spec:           spec,
			permission:     nativePermission,
			model:          in.Selection.Model,
			effort:         in.Selection.Effort,
			fast:           fastMode,
			binaryRealPath: resolveBinaryRealPath(path),
			env:            slices.Clone(cmd.Env),
			mcpRelay:       relay,
			mcpEndpoint:    mcpEndpoint,
			cliRelay:       cliRelay,
		}
	}

	var cacheTTL time.Duration
	if r.cacheTTL > 0 {
		cacheTTL = r.cacheTTL
	} else if in.Session.Runtime != nil && in.Session.Runtime.Context != nil && in.Session.Runtime.Context.PromptCacheTTLSeconds > 0 {
		cacheTTL = time.Duration(in.Session.Runtime.Context.PromptCacheTTLSeconds) * time.Second
	}

	p := r.p
	interruptReqID := r.nextRequestID("interrupt")
	stopWatch, watchTriggered := watchTurnCancel(ctx, p, func() {
		_ = p.Send(object{"type": "control_request", "request_id": interruptReqID, "request": object{"subtype": "interrupt"}})
	})
	approvalCtx, stopApprovals := context.WithCancel(ctx)
	var approvals sync.WaitGroup
	var nativeID string
	var canPark bool
	defer func() {
		stopApprovals()
		stopWatch()
		if r.mcpRelay != nil {
			r.mcpRelay.clear()
		}
		if r.cliRelay != nil {
			r.cliRelay.clear()
		}
		if canPark && outcome == nil && ctx.Err() == nil && !watchTriggered.Load() &&
			in.Session.ID != "" && nativeID != "" && r.alive() {
			approvals.Wait()
			r.nativeID = nativeID
			r.cacheTTL = cacheTTL
			r.snapshotTranscript(in.Provider, nativeID)
			defaultRuntimePool.park(stateDir, in.Session.ID, r)
			return
		}
		r.close()
		approvals.Wait()
		if !errors.Is(outcome, ErrPaused) {
			return
		}
		proofCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		tip, err := claudeCheckpoint(proofCtx, in.Provider, nativeID, in.RunID)
		if err != nil || (in.Recovery != nil && in.Recovery.NativeTurnID != nil && tip == *in.Recovery.NativeTurnID) {
			outcome = context.Canceled
			return
		}
		if err := sink.BindTurn(tip); err != nil {
			outcome = errors.Join(ErrUnconfirmed, err)
		}
	}()

	var initReqID string
	if !reused {
		init := object{
			"subtype":              "initialize",
			"hooks":                object{},
			"appendSystemPrompt":   profile.Instructions,
			"supportedDialogKinds": []string{"resume_return"},
		}
		initReqID = r.nextRequestID("init")
		if err = p.Send(object{"type": "control_request", "request_id": initReqID, "request": init}); err != nil {
			return err
		}
	}
	items := map[string]model.Item{}
	itemTextBufs := map[string]*strings.Builder{}
	appendItemText := func(id string, item *model.Item, chunk string) {
		if chunk == "" {
			return
		}
		b := itemTextBufs[id]
		if b == nil {
			b = &strings.Builder{}
			b.WriteString(item.Text)
			itemTextBufs[id] = b
		}
		b.WriteString(chunk)
		item.Text = b.String()
	}
	var itemOrder []string
	toolItems := map[string]string{}
	toolNames := map[string]string{}
	toolInputs := map[string]object{}
	toolTailed := map[string]bool{}
	var generatedImages []string
	var lastTextItemID string
	imageBudget := newTurnImageBudget()
	taskTailer := newClaudeTaskTailer(r.env, cwd)
	defer taskTailer.close()
	var taskChunks <-chan claudeTaskChunk
	if taskTailer != nil {
		taskChunks = taskTailer.out
	}
	subagents := claudeSubagents{pinnedModel: in.NativeSubagentModel, calls: map[string]*subagent{}, tasks: map[string]*subagent{}, tools: map[string]*subagent{}}
	nextAssistantBlock := map[string]int{}
	messageTextIDs := map[string][]string{}
	messageStopReason := map[string]string{}
	seenMessageIDs := map[string]bool{}
	var messageSeq int
	activeMessageKey := ""
	activeMessageRawID := ""
	allocStreamMessageKey := func(rawID string) string {
		key := rawID
		if key == "" || seenMessageIDs[key] {
			messageSeq++
			key = fmt.Sprintf("claude-msg-%d", messageSeq)
		}
		seenMessageIDs[key] = true
		activeMessageKey = key
		activeMessageRawID = rawID
		return key
	}
	resolveAssistantMessageKey := func(rawID string) string {
		if activeMessageKey != "" && rawID == activeMessageRawID {
			return activeMessageKey
		}
		key := rawID
		if key == "" || seenMessageIDs[key] {
			messageSeq++
			key = fmt.Sprintf("claude-msg-%d", messageSeq)
		}
		seenMessageIDs[key] = true
		activeMessageKey = key
		activeMessageRawID = rawID
		return key
	}
	recordMessageTextID := func(msgID, itemID string) {
		if msgID == "" || itemID == "" {
			return
		}
		if !slices.Contains(messageTextIDs[msgID], itemID) {
			messageTextIDs[msgID] = append(messageTextIDs[msgID], itemID)
		}
	}
	currentMessage := ""
	var compactItemID, retryItemID string
	var compactSeq, retrySeq, localCmdSeq int
	var lastAssistantError, lastStopReason string
	var rateLimitRejected bool
	var refusalFallback *claudeRefusalFallback
	sent := false
	accepted, pausable, turnBound := false, in.CanPauseTurn(), false
	bindTurn := func() error {
		if !turnBound && pausable && accepted && sharedUUID.MatchString(nativeID) {
			if err := sink.BindTurn(messageID); err != nil {
				return err
			}
			turnBound = true
		}
		return nil
	}
	var loop claudeLoop
	goalActive := in.Session.Runtime != nil && in.Session.Runtime.Goal != nil && in.Session.Runtime.Goal.Status == "active"
	goalSawModel := false
	goalReplySeen := false
	var lastModelMessage object
	var lastModelRequestedAt time.Time
	var streamModel, streamMessageID string
	var streamUsage object
	var streamRequestedAt time.Time
	var lastContextWindow int64
	if in.Session.Runtime != nil && in.Session.Runtime.Context != nil && in.Session.Runtime.Context.Window > 0 && in.Session.Selection.Model == in.Selection.Model {
		lastContextWindow = in.Session.Runtime.Context.Window
	}
	var lastUsage []model.UsageWindow
	var requestedAt time.Time
	refreshContext := command == "context" || command == "compact"
	allowSessionRebind := command == "clear" || prunedEmptySession
	compacted := false
	waitingSubagents := false
	subagentHoldExpired := false
	hadBackgroundWait := false
	bgOutcomeSet := false
	bgBash := map[string]*claudeBgBash{}
	bgBashByTool := map[string]*claudeBgBash{}
	var publishedBgTasks []model.BackgroundTask
	finishWaitCh := make(chan struct{}, 1)
	var finishWaitEnabled bool
	var subagentHoldTimer, subagentWakeTimer *time.Timer
	var subagentHoldC, subagentWakeC <-chan time.Time
	stopSubagentHold := func() {
		if subagentHoldTimer != nil {
			subagentHoldTimer.Stop()
			subagentHoldTimer = nil
		}
		subagentHoldC = nil
	}
	stopSubagentWake := func() {
		if subagentWakeTimer != nil {
			subagentWakeTimer.Stop()
			subagentWakeTimer = nil
		}
		subagentWakeC = nil
	}
	setFinishWaiting := func(enabled bool) {
		if finishWaitEnabled == enabled {
			return
		}
		finishWaitEnabled = enabled
		if !enabled {
			sink.SetFinishWaiting(nil)
			return
		}
		sink.SetFinishWaiting(func() error {
			select {
			case finishWaitCh <- struct{}{}:
			default:
			}
			return nil
		})
	}
	buildClaudeBackgroundTasks := func(forceTerminal string) []model.BackgroundTask {
		if forceTerminal == "" && !loop.idle && !waitingSubagents {
			return nil
		}
		var out []model.BackgroundTask
		bashIDs := slices.Collect(maps.Keys(bgBash))
		slices.Sort(bashIDs)
		for _, id := range bashIDs {
			b := bgBash[id]
			if b == nil {
				continue
			}
			status := forceTerminal
			if status == "" {
				status = "running"
			}
			out = append(out, model.BackgroundTask{
				ID:             id,
				Kind:           "command",
				Title:          cmp.Or(b.title, b.command, "Background command"),
				Command:        b.command,
				Status:         status,
				StartedAt:      b.startedAt,
				RedirectTarget: extractShellRedirectTarget(b.command),
				OutputPreview:  b.outputPreview,
				AutoCallback:   true,
				DetailID:       toolItems[b.toolUseID],
			})
		}
		seenSub := map[*subagent]bool{}
		var activeSub []*subagent
		for _, a := range subagents.calls {
			if a != nil && !seenSub[a] && (forceTerminal != "" || a.item.Status == "running") {
				seenSub[a] = true
				activeSub = append(activeSub, a)
			}
		}
		for _, a := range subagents.tasks {
			if a != nil && !seenSub[a] && (forceTerminal != "" || a.item.Status == "running") {
				seenSub[a] = true
				activeSub = append(activeSub, a)
			}
		}
		slices.SortFunc(activeSub, func(a, b *subagent) int { return cmp.Compare(a.item.ID, b.item.ID) })
		for _, a := range activeSub {
			status := forceTerminal
			if status == "" {
				status = "running"
			}
			out = append(out, model.BackgroundTask{
				ID:            a.item.ID,
				Kind:          "subagent",
				Title:         cmp.Or(strings.TrimSpace(a.item.Title), "Subagent"),
				Status:        status,
				StartedAt:     a.detail.StartedAt,
				OutputPreview: a.detail.Progress,
				AutoCallback:  true,
				DetailID:      a.item.ID,
			})
		}
		monIDs := slices.Collect(maps.Keys(loop.monitors))
		slices.Sort(monIDs)
		for _, id := range monIDs {
			status := forceTerminal
			if status == "" {
				status = "running"
			}
			out = append(out, model.BackgroundTask{
				ID:           "monitor:" + id,
				Kind:         "monitor",
				Title:        "Background monitor",
				Status:       status,
				AutoCallback: true,
			})
		}
		if loop.wakeup > 0 || len(loop.recurring) > 0 {
			status := forceTerminal
			if status == "" {
				status = "running"
			}
			out = append(out, model.BackgroundTask{
				ID:           "schedule:claude",
				Kind:         "schedule",
				Title:        "Scheduled wakeup",
				Status:       status,
				AutoCallback: true,
			})
		}
		return out
	}
	syncClaudeBackground := func() {
		tasks := buildClaudeBackgroundTasks("")
		if len(tasks) > 0 {
			hadBackgroundWait = true
		}
		if !slices.Equal(publishedBgTasks, tasks) {
			publishedBgTasks = slices.Clone(tasks)
			sink.SetBackgroundTasks(tasks)
		}
		setFinishWaiting(len(tasks) > 0)
	}
	defer func() {
		stopSubagentHold()
		stopSubagentWake()
		setFinishWaiting(false)
	}()
	syncIdleExempt := func() {
		sink.SetIdleExempt(loop.idle || waitingSubagents)
		syncClaudeBackground()
	}
	finalizeTurn := func(allowPark bool) error {
		stopSubagentHold()
		stopSubagentWake()
		waitingSubagents = false
		loop.idle = false
		setFinishWaiting(false)
		sink.SetIdleExempt(false)
		if allowPark && hadBackgroundWait && !bgOutcomeSet {
			bgOutcomeSet = true
			publishedBgTasks = nil
			sink.SetBackgroundTasks(nil)
			sink.SetBackgroundOutcome("completed")
		}
		finishReusable, err := finishClaude(ctx, r, sink, goalActive && goalSawModel, refreshContext, in.Provider.AutoCompactWindow)
		if err != nil {
			return err
		}
		if command == "compact" || compacted {
			_ = sink.UpdateRuntime(func(s *model.SessionRuntime) { s.MemoryInjected = false })
		} else if command == "" && in.Recovery == nil {
			_ = sink.UpdateRuntime(func(s *model.SessionRuntime) { s.MemoryInjected = true })
		}
		canPark = allowPark && finishReusable && !subagents.hasRunning() && len(bgBash) == 0 && !loop.waiting()
		return nil
	}
	pendingSteers := map[string]bool{}
	awaitingInitialReceipt := func(resultText string) bool {
		if !sent || accepted {
			return false
		}
		if command == "" {
			return true
		}
		// Slash commands may occasionally complete locally without echoing
		// isReplay; only ignore an empty pre-replay result (e.g. a startup
		// task-notification firing before the command is processed).
		return !compacted && !goalReplySeen && len(itemOrder) == 0 && strings.TrimSpace(resultText) == ""
	}
	var receiptDeadline <-chan time.Time
	var receiptTimer *time.Timer
	defer func() {
		if receiptTimer != nil {
			receiptTimer.Stop()
		}
	}()
	var steering <-chan struct{}
	changes := make(chan claudePermissionChange)
	permissionChanges := (<-chan claudePermissionChange)(changes)
	var changing *claudePermissionChange
	approvalErr := make(chan error, 1)
	done := ctx.Done()
	var pauseDeadline context.Context
	interruptAcknowledged, interrupted := false, false
	emit := func(item model.Item) error {
		if _, exists := items[item.ID]; !exists {
			itemOrder = append(itemOrder, item.ID)
		}
		items[item.ID] = item
		if item.Kind == "text" {
			lastTextItemID = item.ID
		}
		if item.Kind == "reasoning" && strings.TrimSpace(item.Text) == "" {
			return nil
		}
		return sink.Item(item)
	}
	applyMessagePhase := func(msgID, stopReason string) error {
		if msgID == "" {
			return nil
		}
		phase := claudeItemPhase(stopReason)
		if phase == "" {
			return nil
		}
		messageStopReason[msgID] = stopReason
		for _, id := range messageTextIDs[msgID] {
			item, ok := items[id]
			if !ok || item.Kind != "text" || item.Phase == phase {
				continue
			}
			item.Phase = phase
			if err := emit(item); err != nil {
				return err
			}
		}
		return nil
	}
	applyToolResult := func(block, receipt object) error {
		toolUseID := str(block["tool_use_id"])
		id, ok := toolItems[toolUseID]
		isError := block["is_error"] == true
		rawInput := toolInputs[id]
		bgTaskID := str(receipt["backgroundTaskId"])
		isAsyncBash := ok && !isError && claudeToolAction(toolNames[id]) == model.ToolActionCommand &&
			(rawInput["run_in_background"] == true || bgTaskID != "" || str(receipt["status"]) == "async_launched")
		if isAsyncBash {
			entry := cmp.Or(bgBash[bgTaskID], bgBashByTool[toolUseID])
			tid := cmp.Or(bgTaskID, toolUseID)
			if entry != nil && bgTaskID == "" && entry.taskID != "" {
				tid = entry.taskID
			}
			if entry == nil {
				cmdText := strings.TrimSpace(str(rawInput["command"]))
				title := strings.TrimSpace(cmp.Or(str(rawInput["description"]), claudeToolTitle(toolNames[id], rawInput, cwd)))
				entry = &claudeBgBash{
					taskID:    tid,
					toolUseID: toolUseID,
					title:     title,
					command:   cmdText,
					startedAt: time.Now().UTC().Format(time.RFC3339),
				}
			} else if entry.taskID != "" && entry.taskID != tid {
				delete(bgBash, entry.taskID)
			}
			entry.taskID = tid
			bgBash[tid] = entry
			bgBashByTool[toolUseID] = entry
			if bgTaskID != "" {
				taskTailer.start(nativeID, bgTaskID, toolUseID)
			}
		} else {
			taskTailer.stopTool(toolUseID)
			if entry := bgBashByTool[toolUseID]; entry != nil {
				delete(bgBash, entry.taskID)
				delete(bgBashByTool, toolUseID)
			}
		}
		if !ok {
			return nil
		}
		item := items[id]
		item.Status = "completed"
		if isError {
			item.Status = "failed"
		}
		rawOutput := str(block["content"])
		if rawOutput == "" && block["content"] != nil {
			imgs, sanitized := extractToolOutputImages(in.Assets, in.RunID, id, cwd, block["content"], imageBudget)
			for _, img := range imgs {
				item.ImageFiles = appendUniqueImageFile(item.ImageFiles, img)
				if item.ToolAction == model.ToolActionImage && img.Path != "" && !slices.Contains(generatedImages, img.Path) {
					generatedImages = append(generatedImages, img.Path)
				}
			}
			rawOutput = pretty(sanitized)
		}
		rawName := toolNames[id]
		inputObj := toolInputs[id]
		if img, ok := claudeToolReadImage(rawName, inputObj, cwd); ok && !isError {
			item.ImageFiles = appendUniqueImageFile(item.ImageFiles, img)
		}
		switch item.ToolAction {
		case model.ToolActionEdit:
			if patch := claudeFormatStructuredPatch(receipt, cwd); patch != "" && !isError {
				item.Text = clip(patch)
			} else if rawOutput != "" {
				item.Text = strings.TrimSpace(item.Text + "\n" + clip(rawOutput))
			}
		case model.ToolActionCommand:
			outText, exitCode := claudeCommandResult(receipt, rawOutput, isError)
			item.ExitCode = exitCode
			cmdText := strings.TrimSpace(str(inputObj["command"]))
			if cmdText != "" && outText != "" {
				item.Text = clip("$ " + cmdText + "\n" + outText)
			} else if outText != "" {
				item.Text = clip(outText)
			} else if cmdText != "" {
				item.Text = clip("$ " + cmdText)
			}
			delete(toolTailed, id)
		default:
			if toolTailed[id] {
				delete(toolTailed, id)
				item.Text = clip(rawOutput)
			} else if rawOutput != "" {
				if item.Text != "" {
					item.Text += "\n" + clip(rawOutput)
				} else {
					item.Text = clip(rawOutput)
				}
			}
		}
		return emit(item)
	}
	finishRetryItem := func() error {
		if retryItemID == "" {
			return nil
		}
		id := retryItemID
		retryItemID = ""
		if item, exists := items[id]; exists && item.Status == "running" {
			item.Status = "completed"
			return emit(item)
		}
		return nil
	}
	finishCompactItem := func() error {
		if compactItemID == "" {
			return nil
		}
		id := compactItemID
		compactItemID = ""
		if item, exists := items[id]; exists && item.Status == "running" {
			item.Status = "completed"
			return emit(item)
		}
		return nil
	}
	sendInitialPrompt := func() error {
		requestedAt = time.Now()
		if err = p.Send(object{"type": "user", "uuid": messageID, "message": object{"role": "user", "content": content}}); err != nil {
			return err
		}
		sent = true
		sink.EnablePermissionChanges(func(ctx context.Context, permission string) error {
			change := claudePermissionChange{mode: claudePermission(permission), done: make(chan error, 1)}
			select {
			case changes <- change:
			case <-approvalCtx.Done():
				return approvalCtx.Err()
			case <-ctx.Done():
				return ctx.Err()
			}
			select {
			case err := <-change.done:
				return err
			case <-approvalCtx.Done():
				select {
				case err := <-change.done:
					return err
				default:
					return approvalCtx.Err()
				}
			case <-ctx.Done():
				return errors.Join(ErrUnconfirmed, ctx.Err())
			}
		})
		return nil
	}
	if reused {
		nativeID = r.nativeID
		steering = in.Steers
		_ = sink.SetSteerState(SteerReady)
		if err = sendInitialPrompt(); err != nil {
			return err
		}
	}
	for {
		select {
		case <-receiptDeadline:
			if sent && !accepted {
				return errors.Join(ErrUnconfirmed, errors.New("Claude completed without acknowledging the input"))
			}
			return errors.Join(ErrUnconfirmed, errors.New("Claude completed without acknowledging the follow-up input"))
		case <-subagentWakeC:
			return finalizeTurn(true)
		case <-finishWaitCh:
			bgOutcomeSet = true
			stopped := buildClaudeBackgroundTasks("stopped")
			publishedBgTasks = slices.Clone(stopped)
			sink.SetBackgroundTasks(stopped)
			sink.SetBackgroundOutcome("stopped")
			return finalizeTurn(false)
		case <-subagentHoldC:
			subagentHoldExpired = true
			bgOutcomeSet = true
			timedOut := buildClaudeBackgroundTasks("interrupted")
			publishedBgTasks = slices.Clone(timedOut)
			sink.SetBackgroundTasks(timedOut)
			sink.SetBackgroundOutcome("timed_out")
			return finalizeTurn(false)
		case tc := <-taskChunks:
			if entry := bgBashByTool[tc.toolUseID]; entry != nil {
				combined := entry.outputPreview
				if combined != "" {
					combined += "\n"
				}
				combined += strings.TrimSpace(stripVTControl(tc.chunk))
				if len(combined) > antigravityTaskLogPreviewBytes {
					combined = combined[len(combined)-antigravityTaskLogPreviewBytes:]
				}
				entry.outputPreview = strings.TrimSpace(combined)
				if loop.idle || waitingSubagents {
					syncClaudeBackground()
				}
			}
			if id, ok := toolItems[tc.toolUseID]; ok {
				if item, exists := items[id]; exists && item.Status == "running" {
					if !toolTailed[id] {
						toolTailed[id] = true
						if cmdText := strings.TrimSpace(str(toolInputs[id]["command"])); cmdText != "" {
							item.Text = "$ " + cmdText + "\n" + tc.chunk
						} else {
							item.Text = tc.chunk
						}
					} else {
						item.Text += tc.chunk
					}
					item.Text = clip(item.Text)
					if err := emit(item); err != nil {
						return err
					}
				}
			}
		case change := <-permissionChanges:
			change.reqID = r.nextRequestID("permission")
			changing, permissionChanges = &change, nil
			if err := p.Send(object{"type": "control_request", "request_id": change.reqID, "request": object{"subtype": "set_permission_mode", "mode": change.mode}}); err != nil {
				change.done <- errors.Join(ErrUnconfirmed, err)
				return errors.Join(ErrUnconfirmed, err)
			}
		case err := <-approvalErr:
			if errors.Is(context.Cause(ctx), ErrPauseRequested) && errors.Is(err, context.Canceled) {
				continue
			}
			return err
		case <-steering:
			for {
				message, err := sink.NextSteer()
				if err != nil {
					return err
				}
				if message == nil {
					break
				}
				if claudeSteerNeedsOwnTurn(*message) {
					if saveErr := sink.Steered(message.RunID, errors.Join(ErrSteerRejected, errors.New("Queue slash commands and skill invocations so they run in their own turn"))); saveErr != nil {
						return saveErr
					}
					continue
				}
				content, err := claudeContent(*message)
				if err != nil {
					if saveErr := sink.Steered(message.RunID, errors.Join(ErrSteerRejected, err)); saveErr != nil {
						return saveErr
					}
					continue
				}
				pendingSteers[message.RunID] = true
				loop.idle, loop.possibleWake = false, false
				waitingSubagents = false
				stopSubagentWake()
				stopSubagentHold()
				syncIdleExempt()
				err = p.Send(object{"type": "user", "uuid": message.RunID, "priority": "next", "message": object{"role": "user", "content": content}})
				if err != nil {
					if saveErr := sink.Steered(message.RunID, err); saveErr != nil {
						return saveErr
					}
					return errors.Join(ErrUnconfirmed, err)
				}
			}
		case <-done:
			if !errors.Is(context.Cause(ctx), ErrPauseRequested) {
				return ctx.Err()
			}
			if pauseDeadline != nil {
				return errors.Join(ErrUnconfirmed, errors.New("Claude Code did not confirm the pause"))
			}
			var cancel context.CancelFunc
			pauseDeadline, cancel = context.WithTimeout(context.WithoutCancel(ctx), 4*time.Second)
			defer cancel()
			done, steering, permissionChanges = pauseDeadline.Done(), nil, nil
		case b, ok := <-p.Frames:
			if !ok {
				if sent {
					return errors.Join(ErrUnconfirmed, p.Error())
				}
				return errors.Join(errors.New("Claude exited during initialization"), p.Error())
			}
			f, err := decode(b)
			if err != nil {
				return err
			}
			if str(f["type"]) == "rate_limit_event" {
				if str(obj(f["rate_limit_info"])["status"]) == "rejected" {
					rateLimitRejected = true
				}
			}
			if windows := claudeRateLimitEvent(f); len(windows) > 0 && !slices.Equal(windows, lastUsage) {
				lastUsage = windows
				if err := sink.Usage(windows); err != nil {
					return err
				}
			}
			if err := subagents.frame(f, sink); err != nil {
				return err
			}
			maybeArmSubagentWake := func() {
				if waitingSubagents && !subagents.hasRunning() && len(bgBash) == 0 && subagentWakeTimer == nil {
					subagentWakeTimer = time.NewTimer(claudeSubagentWakeGrace())
					subagentWakeC = subagentWakeTimer.C
				}
			}
			if waitingSubagents {
				maybeArmSubagentWake()
				if str(f["parent_tool_use_id"]) == "" {
					ft := str(f["type"])
					if (ft == "system" && str(f["subtype"]) == "init") || ft == "stream_event" ||
						(ft == "assistant" && obj(f["message"])["model"] != "<synthetic>") {
						waitingSubagents = false
						stopSubagentWake()
						stopSubagentHold()
						syncIdleExempt()
					}
				}
			}
			// Child-agent frames are activity, never the terminal event of the parent.
			if str(f["parent_tool_use_id"]) != "" && str(f["type"]) != "control_request" {
				continue
			}
			wasIdle := loop.idle
			loop.observe(f)
			if loop.idle != wasIdle {
				syncIdleExempt()
			}
			if goal, ok := claudeGoalReply(f); ok {
				goalReplySeen = true
				goalActive, goalSawModel = goal != nil, false
				if err := sink.UpdateRuntime(func(s *model.SessionRuntime) { s.Goal = goal }); err != nil {
					return err
				}
			}
			switch str(f["type"]) {
			case "control_response":
				resp := obj(f["response"])
				if resp["request_id"] == interruptReqID && errors.Is(context.Cause(ctx), ErrPauseRequested) {
					if resp["subtype"] != "success" {
						return errors.Join(ErrUnconfirmed, fail(resp))
					}
					interruptAcknowledged = true
					if interrupted {
						return ErrPaused
					}
					continue
				}
				if changing != nil && str(resp["request_id"]) == changing.reqID {
					var changeErr error
					if str(resp["subtype"]) != "success" {
						changeErr = fail(resp)
					} else {
						r.setPermission(changing.mode)
					}
					changing.done <- changeErr
					changing, permissionChanges = nil, changes
					continue
				}
				if initReqID == "" || str(resp["request_id"]) != initReqID {
					continue
				}
				if str(resp["subtype"]) != "success" {
					return fail(resp)
				}
				state := obj(resp["response"])
				if mode := str(state["current_permission_mode"]); mode != "" && mode != nativePermission {
					if claudeModeFallbackAllowed(nativePermission, mode) {
						slog.Warn("Claude Code fell back to stricter permission mode", "requested", nativePermission, "reported", mode, "provider", in.Provider.ID)
						nativePermission = mode
						r.setPermission(mode)
					} else {
						return fmt.Errorf("Claude Code could not enable permission mode %s (reported %s)", nativePermission, mode)
					}
				}
				commands := claudeSkillReferences(state, in.Provider.ID)
				if err := validateClaudeCommandAndSkills(command, in.Skills, commands); err != nil {
					return err
				}
				r.fastAvailable = str(state["fast_mode_disabled_reason"]) == "" && str(state["fast_mode_state"]) == "on"
				if fastMode {
					if reason := str(state["fast_mode_disabled_reason"]); reason != "" {
						return fmt.Errorf("Claude Fast is unavailable: %s", reason)
					}
					if !r.fastAvailable {
						return errors.New("Claude did not enable Fast mode")
					}
				}
				r.commands = commands
				if !sent {
					if err = sendInitialPrompt(); err != nil {
						return err
					}
				}
			case "conversation_reset":
				lastModelMessage, streamUsage = nil, nil
				compacted = true
				allowSessionRebind = true
				if err := sink.UpdateRuntime(func(s *model.SessionRuntime) {
					s.Context = nil
					s.MemoryInjected = false
				}); err != nil {
					return err
				}
			case "system":
				switch str(f["subtype"]) {
				case "status":
					if mode := str(f["permissionMode"]); mode != "" {
						r.setPermission(mode)
					}
					if str(f["status"]) == "compacting" {
						if compactItemID == "" {
							compactSeq++
							compactItemID = fmt.Sprintf("claude-compact:%d", compactSeq)
						}
						if err := emit(model.Item{ID: compactItemID, Kind: "tool", Title: "Compacting conversation", Status: "running"}); err != nil {
							return err
						}
					} else if err := finishCompactItem(); err != nil {
						return err
					}
				case "api_retry":
					if retryItemID == "" {
						retrySeq++
						retryItemID = fmt.Sprintf("claude-retry:%d", retrySeq)
					}
					attempt, _ := nonNegativeInt(f["attempt"])
					maxRetries, _ := nonNegativeInt(f["max_retries"])
					title := "Retrying API request"
					if attempt > 0 && maxRetries > 0 {
						title = fmt.Sprintf("Retrying API request (%d/%d)", attempt, maxRetries)
					} else if attempt > 0 {
						title = fmt.Sprintf("Retrying API request (attempt %d)", attempt)
					}
					detail := claudeCleanErrorText(cmp.Or(str(f["error"]), str(obj(f["error"])["message"])))
					if status, ok := nonNegativeInt(f["error_status"]); ok && status > 0 && detail == "" {
						detail = fmt.Sprintf("HTTP %d", status)
					}
					if err := emit(model.Item{ID: retryItemID, Kind: "tool", Title: title, Text: clip(detail), Status: "running"}); err != nil {
						return err
					}
				case "local_command_output":
					if out := strings.TrimSpace(stripVTControl(cmp.Or(str(f["content"]), str(f["output"])))); out != "" {
						localCmdSeq++
						if err := emit(model.Item{ID: fmt.Sprintf("local-cmd:%d", localCmdSeq), Kind: "text", Text: clip(out), Status: "completed"}); err != nil {
							return err
						}
					}
				case "session_title_changed":
					if title := strings.TrimSpace(cmp.Or(str(f["title"]), str(f["session_title"]))); title != "" {
						_ = sink.Title(title)
					}
				case "model_refusal_fallback":
					orig := cmp.Or(str(f["originalModel"]), str(f["original_model"]))
					fb := cmp.Or(str(f["fallbackModel"]), str(f["fallback_model"]))
					if fb != "" {
						refusalFallback = &claudeRefusalFallback{original: orig, fallback: fb}
					}
				case "task_started":
					if str(f["task_type"]) == "local_bash" {
						taskID := str(f["task_id"])
						toolUseID := str(f["tool_use_id"])
						taskTailer.start(cmp.Or(nativeID, str(f["session_id"])), taskID, toolUseID)
						if taskID != "" {
							id := toolItems[toolUseID]
							input := toolInputs[id]
							cmdText := strings.TrimSpace(str(input["command"]))
							title := strings.TrimSpace(cmp.Or(str(f["description"]), str(input["description"]), cmdText))
							entry := bgBash[taskID]
							if entry == nil && toolUseID != "" {
								entry = bgBashByTool[toolUseID]
							}
							if entry == nil {
								entry = &claudeBgBash{
									taskID:    taskID,
									toolUseID: toolUseID,
									title:     title,
									command:   cmdText,
									startedAt: time.Now().UTC().Format(time.RFC3339),
								}
							} else {
								if entry.taskID != "" && entry.taskID != taskID {
									delete(bgBash, entry.taskID)
								}
								entry.taskID = taskID
								if entry.toolUseID == "" {
									entry.toolUseID = toolUseID
								}
								if entry.title == "" {
									entry.title = title
								}
								if entry.command == "" {
									entry.command = cmdText
								}
							}
							bgBash[taskID] = entry
							if toolUseID != "" {
								bgBashByTool[toolUseID] = entry
							}
						}
					}
				case "task_notification":
					if taskID := str(f["task_id"]); taskID != "" {
						if entry := bgBash[taskID]; entry != nil {
							taskTailer.stopTool(entry.toolUseID)
							delete(bgBash, taskID)
							delete(bgBashByTool, entry.toolUseID)
						}
					}
					if loop.idle || waitingSubagents {
						syncClaudeBackground()
					}
					maybeArmSubagentWake()
				case "compact_boundary":
					if err := finishCompactItem(); err != nil {
						return err
					}
					lastModelMessage, streamUsage = nil, nil
					compacted = true
					if post, ok := nonNegativeInt(obj(f["compact_metadata"])["post_tokens"]); ok && post > 0 {
						if err := setClaudeContext(sink, in, time.Time{}, post, lastContextWindow, nil, &cacheTTL); err != nil {
							return err
						}
						if err := sink.UpdateRuntime(func(s *model.SessionRuntime) { s.MemoryInjected = false }); err != nil {
							return err
						}
					} else if err := sink.UpdateRuntime(func(s *model.SessionRuntime) {
						s.Context = nil
						s.MemoryInjected = false
					}); err != nil {
						return err
					}
				case "init":
					id := str(f["session_id"])
					if id == "" {
						return errors.New("Claude did not return a session id")
					}
					if in.ForkSourceNativeID != "" && in.Session.NativeID == "" && id == in.ForkSourceNativeID {
						return errors.New("Claude did not create a new session when forking")
					}
					if in.Session.NativeID != "" && id != in.Session.NativeID {
						if !allowSessionRebind {
							return errors.New("Claude resumed a different session")
						}
						lastModelMessage, streamUsage = nil, nil
						compacted = true
						if err := sink.UpdateRuntime(func(s *model.SessionRuntime) {
							s.Context = nil
							s.MemoryInjected = false
						}); err != nil {
							return err
						}
					}
					if !reused || id != in.Session.NativeID {
						if err = sink.Bind(id); err != nil {
							return err
						}
						in.Session.NativeID = id
					}
					allowSessionRebind = false
					nativeID = id
					if err := bindTurn(); err != nil {
						return errors.Join(ErrUnconfirmed, err)
					}
					steering = in.Steers
					_ = sink.SetSteerState(SteerReady)
				}
			case "command_lifecycle":
				id := cmp.Or(str(f["message_uuid"]), str(f["uuid"]))
				if id != "" && pendingSteers[id] {
					switch str(f["state"]) {
					case "cancelled", "discarded", "refused":
						delete(pendingSteers, id)
						if receiptTimer != nil && len(pendingSteers) == 0 && !(sent && !accepted) {
							receiptTimer.Stop()
							receiptDeadline = nil
						}
						if err := sink.Steered(id, errors.Join(ErrSteerRejected, fmt.Errorf("Claude %s the follow-up input", str(f["state"])))); err != nil {
							return err
						}
					}
				}
			case "control_request":
				if ctx.Err() != nil {
					continue
				}
				// Keep reading control responses while a tool waits for the user.
				subagentID := subagents.approvalSource(f)
				autoAcceptElicit := r.getPermission() == "bypassPermissions"
				inCopy := in
				approvals.Go(func() {
					if err := claudeApproval(approvalCtx, p, sink, f, subagentID, allowResumeDialog, autoAcceptElicit, inCopy, userSettings, r); err != nil {
						select {
						case approvalErr <- err:
						case <-approvalCtx.Done():
						}
					}
				})
			case "stream_event":
				e := obj(f["event"])
				index := fmt.Sprint(e["index"])
				switch str(e["type"]) {
				case "message_start":
					if err := finishRetryItem(); err != nil {
						return err
					}
					msg := obj(e["message"])
					currentMessage = allocStreamMessageKey(str(msg["id"]))
					delete(nextAssistantBlock, currentMessage)
					streamModel, streamMessageID = str(msg["model"]), currentMessage
					if streamModel != "<synthetic>" {
						rateLimitRejected = false
					}
					streamRequestedAt = time.Now()
					streamUsage = maps.Clone(obj(msg["usage"]))
					if streamModel != "<synthetic>" {
						if input, used := claudeUsageCounts(streamUsage); input > 0 {
							window := claudeResolveContextWindow(nil, streamModel, r.contextWindows)
							if window == 0 {
								window = lastContextWindow
							}
							if err := setClaudeContext(sink, in, streamRequestedAt, used, window, streamUsage, &cacheTTL); err != nil {
								return err
							}
						}
					}
				case "message_delta":
					if streamModel != "<synthetic>" {
						if sr := str(obj(e["delta"])["stop_reason"]); sr != "" {
							lastStopReason = sr
							if err = applyMessagePhase(currentMessage, sr); err != nil {
								return err
							}
						}
					}
					if streamModel != "<synthetic>" && e["usage"] != nil {
						streamUsage = mergeClaudeStreamUsage(streamUsage, obj(e["usage"]))
						if input, used := claudeUsageCounts(streamUsage); input > 0 {
							window := claudeResolveContextWindow(nil, streamModel, r.contextWindows)
							if window == 0 {
								window = lastContextWindow
							}
							if err := setClaudeContext(sink, in, streamRequestedAt, used, window, streamUsage, &cacheTTL); err != nil {
								return err
							}
						}
					}
				case "content_block_start":
					v := obj(e["content_block"])
					if isClaudeAgentTool(v) {
						continue
					}
					id := currentMessage + ":" + index
					delete(itemTextBufs, id)
					item := model.Item{ID: id, Status: "running"}
					switch str(v["type"]) {
					case "text":
						item.Kind = "text"
						item.Text = str(v["text"])
						if streamModel != "<synthetic>" {
							recordMessageTextID(currentMessage, id)
							if p := claudeItemPhase(messageStopReason[currentMessage]); p != "" {
								item.Phase = p
							}
						}
						if sources := claudeCitations(v["citations"]); len(sources) > 0 {
							item.Citations = appendCitation(nil, utf16StringLen(item.Text), sources)
						}
					case "thinking":
						if isClaudeNarrationSignature(str(v["signature"])) {
							item.Kind = "text"
							item.Phase = model.ItemPhaseCommentary
						} else {
							item.Kind = "reasoning"
						}
						item.Text = str(v["thinking"])
					default:
						if !isClaudeToolUseBlock(str(v["type"])) {
							continue
						}
						name := str(v["name"])
						inputObj := obj(v["input"])
						item.Kind = "tool"
						item.ToolAction = claudeToolAction(name)
						item.Title = claudeToolTitle(name, inputObj, cwd)
						toolItems[str(v["id"])] = id
						toolNames[id] = name
						if len(inputObj) > 0 {
							toolInputs[id] = inputObj
						}
					}
					if err = emit(item); err != nil {
						return err
					}
				case "content_block_delta":
					id := currentMessage + ":" + index
					item, exists := items[id]
					if !exists || item.Status == "completed" {
						continue
					}
					delta := obj(e["delta"])
					switch str(delta["type"]) {
					case "text_delta":
						appendItemText(id, &item, str(delta["text"]))
					case "citations_delta":
						if sources := claudeCitations([]any{delta["citation"]}); len(sources) > 0 {
							item.Citations = appendCitation(item.Citations, utf16StringLen(item.Text), sources)
						}
					case "thinking_delta":
						appendItemText(id, &item, str(delta["thinking"]))
					case "input_json_delta":
						appendItemText(id, &item, str(delta["partial_json"]))
					default:
						continue
					}
					if err = emit(item); err != nil {
						return err
					}
				case "content_block_stop":
					id := currentMessage + ":" + index
					delete(itemTextBufs, id)
					if item, exists := items[id]; exists {
						if item.Kind == "text" || item.Kind == "reasoning" {
							item.Status = "completed"
						} else if item.Kind == "tool" && item.ToolInput == "" && item.Text != "" {
							item.ToolInput = item.Text
							if parsed := parseJSONObject(item.ToolInput); len(parsed) > 0 {
								toolInputs[id] = parsed
								item.Title = claudeToolTitle(toolNames[id], parsed, cwd)
							}
						}
						if err = emit(item); err != nil {
							return err
						}
					}
				}
			case "assistant":
				if err := finishRetryItem(); err != nil {
					return err
				}
				m := obj(f["message"])
				if sent && !accepted && isClaudeNoResponseSynthetic(m) {
					continue
				}
				assistantMsgID := resolveAssistantMessageKey(str(m["id"]))
				if errCode := cmp.Or(str(f["error"]), str(m["error"])); errCode != "" {
					lastAssistantError = errCode
				} else if m["model"] != "<synthetic>" {
					lastAssistantError = ""
				}
				sr := str(m["stop_reason"])
				if sr != "" {
					lastStopReason = sr
					if m["model"] != "<synthetic>" {
						messageStopReason[assistantMsgID] = sr
					}
				}
				if m["model"] != "<synthetic>" {
					if refusalFallback != nil && str(m["model"]) != "" && str(m["model"]) != refusalFallback.original {
						refusalFallback = nil
					}
					if input, used := claudeUsageCounts(obj(m["usage"])); input > 0 {
						lastModelMessage = m
						lastModelRequestedAt = requestedAt
						if assistantMsgID != "" && assistantMsgID == streamMessageID && !streamRequestedAt.IsZero() {
							lastModelRequestedAt = streamRequestedAt
						}
						window := claudeResolveContextWindow(nil, str(m["model"]), r.contextWindows)
						if window == 0 {
							window = lastContextWindow
						}
						if err := setClaudeContext(sink, in, lastModelRequestedAt, used, window, obj(m["usage"]), &cacheTTL); err != nil {
							return err
						}
					}
				}
				if goalActive && str(m["model"]) != "" && m["model"] != "<synthetic>" {
					goalSawModel = true
				}
				content := arr(m["content"])
				// Claude Code can send one final assistant frame per block with the same message ID.
				offset := 0
				if len(content) == 1 {
					offset = nextAssistantBlock[assistantMsgID]
				}
				nextAssistantBlock[assistantMsgID] = offset + len(content)
				for i, v := range content {
					v := obj(v)
					if isClaudeAgentTool(v) {
						continue
					}
					id := fmt.Sprintf("%s:%d", assistantMsgID, offset+i)
					item := items[id]
					item.ID = id
					switch str(v["type"]) {
					case "text":
						item.Kind = "text"
						item.Text = str(v["text"])
						if m["model"] != "<synthetic>" {
							recordMessageTextID(assistantMsgID, id)
							if p := claudeItemPhase(messageStopReason[assistantMsgID]); p != "" {
								item.Phase = p
							}
						}
						if sources := claudeCitations(v["citations"]); len(sources) > 0 {
							item.Citations = appendCitation(nil, utf16StringLen(item.Text), sources)
						}
						item.Status = "completed"
					case "thinking":
						if isClaudeNarrationSignature(str(v["signature"])) {
							item.Kind = "text"
							item.Phase = model.ItemPhaseCommentary
						} else {
							item.Kind = "reasoning"
						}
						item.Status = "completed"
						if text := str(v["thinking"]); strings.TrimSpace(text) != "" {
							item.Text = text
						}
					default:
						blockType := str(v["type"])
						if isClaudeToolResultBlock(blockType) {
							if err = applyToolResult(v, nil); err != nil {
								return err
							}
							continue
						}
						if !isClaudeToolUseBlock(blockType) {
							continue
						}
						name := str(v["name"])
						inputObj := obj(v["input"])
						item.Kind = "tool"
						item.ToolAction = claudeToolAction(name)
						item.Title = claudeToolTitle(name, inputObj, cwd)
						toolItems[str(v["id"])] = id
						toolNames[id] = name
						if len(inputObj) > 0 {
							toolInputs[id] = inputObj
						}
						rawInput := pretty(v["input"])
						item.ToolInput = rawInput
						if item.ToolAction == model.ToolActionCommand {
							if cmdText := strings.TrimSpace(str(inputObj["command"])); cmdText != "" {
								item.Text = clip("$ " + cmdText)
							} else {
								item.Text = clip(rawInput)
							}
						} else {
							item.Text = clip(rawInput)
						}
						item.Status = "running"
						if name == "TodoWrite" {
							if planText := claudeTodoPlanText(inputObj); planText != "" {
								if err = emit(model.Item{ID: "plan", Kind: "plan", Title: "Plan", Text: clip(planText), Status: "running"}); err != nil {
									return err
								}
							}
						}
					}
					if err = emit(item); err != nil {
						return err
					}
				}
				if sr != "" && m["model"] != "<synthetic>" {
					if err = applyMessagePhase(assistantMsgID, sr); err != nil {
						return err
					}
				}
			case "user":
				if f["uuid"] == messageID && f["isReplay"] == true && !accepted {
					accepted = true
					if receiptTimer != nil && len(pendingSteers) == 0 {
						receiptTimer.Stop()
						receiptDeadline = nil
					}
					if err := bindTurn(); err != nil {
						return errors.Join(ErrUnconfirmed, err)
					}
				}
				if id := str(f["uuid"]); pendingSteers[id] {
					delete(pendingSteers, id)
					if receiptTimer != nil && len(pendingSteers) == 0 && !(sent && !accepted) {
						receiptTimer.Stop()
						receiptDeadline = nil
					}
					if err := sink.Steered(id, nil); err != nil {
						return err
					}
				}
				userBlocks := arr(obj(f["message"])["content"])
				var receipt object
				if len(userBlocks) == 1 {
					receipt = obj(f["tool_use_result"])
				}
				sawToolResult := false
				for _, rawBlock := range userBlocks {
					block := obj(rawBlock)
					if isClaudeToolResultBlock(str(block["type"])) {
						sawToolResult = true
						if err = applyToolResult(block, receipt); err != nil {
							return err
						}
					}
				}
				if sawToolResult {
					// End the previous assistant message boundary so subsequent turns
					// with empty or reused upstream message IDs get fresh item IDs.
					activeMessageKey = ""
					activeMessageRawID = ""
					maybeArmSubagentWake()
				}
				if !sawToolResult && f["isReplay"] != true {
					rawText := str(obj(f["message"])["content"])
					if rawText == "" && len(userBlocks) > 0 {
						rawText = contentText(userBlocks)
					}
					if out := extractClaudeLocalCommandStdout(rawText); out != "" {
						localCmdSeq++
						if err = emit(model.Item{ID: fmt.Sprintf("local-cmd:%d", localCmdSeq), Kind: "text", Text: clip(out), Status: "completed"}); err != nil {
							return err
						}
					}
				}
			case "result":
				aborted := f["terminal_reason"] == "aborted_streaming" || f["terminal_reason"] == "aborted_tools"
				if aborted && errors.Is(context.Cause(ctx), ErrPauseRequested) {
					interrupted = true
					if interruptAcknowledged {
						return ErrPaused
					}
					continue
				}
				if aborted {
					return context.Canceled
				}
				// A startup system-notification turn (e.g. a queued task-notification on
				// --resume), a late result from the previous turn on a reused resident, or
				// a result before a follow-up steer can cross input already written to
				// stdin. Wait until the CLI echoes that input before accepting its result.
				if (awaitingInitialReceipt(str(f["result"])) || len(pendingSteers) > 0) &&
					f["is_error"] != true && str(f["subtype"]) == "success" {
					if receiptDeadline == nil {
						receiptTimer = time.NewTimer(30 * time.Second)
						receiptDeadline = receiptTimer.C
					}
					continue
				}
				if nativeID == "" {
					return errors.Join(ErrUnconfirmed, errors.New("Claude returned no bound session"))
				}
				termReason := str(f["terminal_reason"])
				if f["is_error"] == true || str(f["subtype"]) != "success" ||
					lastAssistantError != "" || lastStopReason == "refusal" || isClaudeErrorTerminalReason(termReason) {
					_ = finishRetryItem()
					_ = finishCompactItem()
					return formatClaudeError(f, lastAssistantError, rateLimitRejected, refusalFallback, lastStopReason)
				}
				if err = finishRetryItem(); err != nil {
					return err
				}
				if err = finishCompactItem(); err != nil {
					return err
				}
				hasFinalText := false
				hasTrailingText := false
				hasSubstantive := false
				emittedTexts := make([]string, 0, len(itemOrder))
				for _, id := range itemOrder {
					item := items[id]
					if item.Status == "running" {
						item.Status = "completed"
						if err = emit(item); err != nil {
							return err
						}
					}
					switch item.Kind {
					case "text":
						if text := strings.TrimSpace(item.Text); text != "" {
							hasSubstantive = true
							hasTrailingText = true
							emittedTexts = append(emittedTexts, text)
							if item.Phase == model.ItemPhaseFinal {
								hasFinalText = true
							}
						}
					case "tool":
						if !strings.HasPrefix(item.ID, "claude-retry:") {
							hasSubstantive = true
							hasTrailingText = false
						}
					case "plan":
						if strings.TrimSpace(item.Text) != "" {
							hasSubstantive = true
						}
					}
				}
				if resultText := strings.TrimSpace(str(f["result"])); !hasFinalText && !hasTrailingText && resultText != "" && !slices.Contains(emittedTexts, resultText) {
					if err = emit(model.Item{ID: "result", Kind: "text", Phase: model.ItemPhaseFinal, Text: str(f["result"]), Status: "completed"}); err != nil {
						return err
					}
					hasSubstantive = true
				}
				if len(generatedImages) > 0 {
					saved := generatedImages
					generatedImages = nil
					if lastTextItemID != "" {
						if answer, ok := items[lastTextItemID]; ok && answer.Kind == "text" {
							if updated := appendGeneratedImageEmbeds(answer.Text, saved); updated != answer.Text {
								answer.Text = updated
								if err = emit(answer); err != nil {
									return err
								}
								hasSubstantive = true
							}
						}
					} else if embedText := appendGeneratedImageEmbeds("", saved); embedText != "" {
						if err = emit(model.Item{ID: "generated-image-message", Kind: "text", Text: embedText, Status: "completed"}); err != nil {
							return err
						}
						hasSubstantive = true
					}
				}
				modelUsage := obj(f["modelUsage"])
				if len(modelUsage) > 0 {
					if r.contextWindows == nil {
						r.contextWindows = map[string]int64{}
					}
					claudeRememberContextWindows(modelUsage, r.contextWindows)
				}
				if lastModelMessage != nil {
					usage := obj(lastModelMessage["usage"])
					if input, used := claudeUsageCounts(usage); input > 0 {
						window := claudeResolveContextWindow(modelUsage, str(lastModelMessage["model"]), r.contextWindows)
						if window == 0 {
							window = lastContextWindow
						} else {
							lastContextWindow = window
						}
						if err := setClaudeContext(sink, in, lastModelRequestedAt, used, window, usage, &cacheTTL); err != nil {
							return err
						}
					}
				} else if streamUsage != nil {
					if input, used := claudeUsageCounts(streamUsage); input > 0 {
						window := claudeResolveContextWindow(modelUsage, streamModel, r.contextWindows)
						if window == 0 {
							window = lastContextWindow
						} else {
							lastContextWindow = window
						}
						if err := setClaudeContext(sink, in, streamRequestedAt, used, window, streamUsage, &cacheTTL); err != nil {
							return err
						}
					}
				}
				if loop.waiting() {
					loop.idle = true
					syncIdleExempt()
					continue
				}
				if (subagents.hasRunning() || len(bgBash) > 0) && !subagentHoldExpired {
					waitingSubagents = true
					syncIdleExempt()
					if subagentHoldTimer == nil {
						subagentHoldTimer = time.NewTimer(claudeSubagentHoldTimeout())
						subagentHoldC = subagentHoldTimer.C
					}
					continue
				}
				if !hasSubstantive && command == "" && !compacted && !goalReplySeen &&
					len(subagents.calls) == 0 && len(subagents.tasks) == 0 {
					return errors.New("Claude returned an empty response")
				}
				return finalizeTurn(true)
			}
		}
	}
}

func claudeApproval(ctx context.Context, p *device.Process, sink Sink, frame object, subagentID string, allowResumeDialog, autoAcceptElicitation bool, in Input, userSettings object, resident *claudeResident) error {
	r := obj(frame["request"])
	if str(r["subtype"]) == "request_user_dialog" {
		response := object{"behavior": "cancelled"}
		if r["dialog_kind"] == "resume_return" {
			if !allowResumeDialog {
				response = object{"behavior": "completed", "result": "continue"}
			} else {
				answer, err := sink.Ask(ctx, model.Request{Kind: "question", Title: "Claude Code", Questions: []model.Question{{
					ID: "resume", Header: "Claude Code", Text: "Compact this idle conversation before continuing?", AllowCustom: boolPtr(false), Options: []model.QuestionOption{
						{ID: "continue", Label: "Continue", Recommended: true}, {ID: "compact", Label: "Compact and continue"},
					},
				}}})
				if err != nil {
					return err
				}
				if answer.Allow {
					result := "continue"
					if slices.Contains(answer.Answers["resume"], "compact") {
						result = "compact"
					}
					response = object{"behavior": "completed", "result": result}
				}
			}
		}
		return p.Send(object{"type": "control_response", "response": object{"subtype": "success", "request_id": frame["request_id"], "response": response}})
	}
	if str(r["subtype"]) == "elicitation" {
		schemaVal := r["requested_schema"]
		if schemaVal == nil {
			schemaVal = r["requestedSchema"]
		}
		meta := obj(r["_meta"])
		if meta == nil {
			meta = obj(r["meta"])
		}
		serverName := str(r["server_name"])
		message := str(r["message"])
		req, state, immediate, ok := buildMCPElicitationRequest(
			str(r["mode"]),
			message,
			serverName,
			str(r["title"]),
			schemaVal,
			meta,
			subagentID,
			autoAcceptElicitation,
		)
		if !ok {
			return p.Send(object{"type": "control_response", "response": object{"subtype": "success", "request_id": frame["request_id"], "response": object{"action": "cancel"}}})
		}
		if immediate != nil {
			return p.Send(object{"type": "control_response", "response": object{"subtype": "success", "request_id": frame["request_id"], "response": immediate}})
		}
		grantKey, cacheable := claudeElicitationGrantKey(serverName, message, meta, state)
		if cacheable && resident.hasElicitationGrant(grantKey) {
			return p.Send(object{"type": "control_response", "response": object{"subtype": "success", "request_id": frame["request_id"], "response": object{"action": "accept", "content": object{}}}})
		}
		if cacheable {
			ensureElicitationSessionOption(&req)
		}
		answer, err := sink.Ask(ctx, req)
		if err != nil {
			return err
		}
		if cacheable && answer.Allow && (answer.OptionID == elicitOptAcceptSession || answer.OptionID == elicitOptAcceptAlways) {
			resident.grantElicitation(grantKey)
		}
		return p.Send(object{"type": "control_response", "response": object{"subtype": "success", "request_id": frame["request_id"], "response": state.response(answer)}})
	}
	if str(r["subtype"]) != "can_use_tool" {
		return p.Send(object{
			"type": "control_response",
			"response": object{
				"subtype":    "error",
				"request_id": frame["request_id"],
				"error":      fmt.Sprintf("unsupported Claude request: %s", str(r["subtype"])),
			},
		})
	}
	name := str(r["tool_name"])
	toolUseID := str(r["tool_use_id"])
	input := obj(r["input"])
	if input == nil {
		input = object{}
	}
	if name == "ExitPlanMode" {
		planText := strings.TrimSpace(str(input["plan"]))
		if planText != "" {
			planID := "plan:" + cmp.Or(toolUseID, str(frame["request_id"]))
			_ = sink.Item(model.Item{ID: planID, Kind: "plan", Title: "Plan", Text: clip(planText), Status: "completed"})
		}
		planOptions := claudePlanExitOptions(in)
		var response object
		if len(planOptions) == 0 {
			response = object{
				"behavior":               "deny",
				"message":                "This run is locked to read-only mode and cannot exit plan mode or edit files. Present your final plan or analysis directly.",
				"decisionClassification": "user_reject",
			}
		} else {
			request := model.Request{
				Kind:       "question",
				Title:      "Review plan",
				Detail:     clip(planText),
				SubagentID: subagentID,
				NoTimeout:  true,
				Questions: []model.Question{{
					ID:          "plan",
					Header:      "Plan",
					Text:        "Approve this plan, or enter feedback to revise it.",
					AllowCustom: boolPtr(true),
					Options:     planOptions,
				}},
			}
			answer, err := sink.Ask(ctx, request)
			if err != nil {
				return err
			}
			selected := ""
			if vals := answer.Answers["plan"]; len(vals) > 0 {
				selected = strings.TrimSpace(strings.Join(vals, "\n"))
			}
			hasPlanOption := func(id string) bool {
				return slices.ContainsFunc(planOptions, func(opt model.QuestionOption) bool { return opt.ID == id })
			}
			var nativeMode, leverPerm string
			switch {
			case !answer.Allow || selected == "":
				response = object{
					"behavior":               "deny",
					"message":                "The user declined the plan. Wait for feedback before making changes.",
					"decisionClassification": "user_reject",
				}
			case selected == claudePlanOptAcceptEdits && hasPlanOption(claudePlanOptAcceptEdits):
				nativeMode, leverPerm = "acceptEdits", "accept_edits"
			case selected == claudePlanOptDefault && hasPlanOption(claudePlanOptDefault):
				nativeMode, leverPerm = "default", "ask"
			case selected == claudePlanOptAcceptEdits || selected == claudePlanOptDefault:
				response = object{
					"behavior":               "deny",
					"message":                "The requested permission mode exceeds this run's permission limit.",
					"decisionClassification": "user_reject",
				}
			default:
				response = object{
					"behavior":               "deny",
					"message":                "The user requested changes to the plan:\n" + selected,
					"decisionClassification": "user_reject",
				}
			}
			if nativeMode != "" {
				if err := sink.SyncPermission(leverPerm); err != nil {
					return err
				}
				resident.setPermission(nativeMode)
				response = object{
					"behavior":               "allow",
					"updatedInput":           input,
					"updatedPermissions":     []object{{"type": "setMode", "mode": nativeMode, "destination": "session"}},
					"decisionClassification": "user_temporary",
				}
			}
		}
		if toolUseID != "" {
			response["toolUseID"] = toolUseID
		}
		return p.Send(object{"type": "control_response", "response": object{"subtype": "success", "request_id": frame["request_id"], "response": response}})
	}
	var detailParts []string
	if reason := strings.TrimSpace(stripVTControl(cmp.Or(str(r["decision_reason"]), str(r["decisionReason"])))); reason != "" {
		detailParts = append(detailParts, reason)
	}
	if blocked := strings.TrimSpace(cmp.Or(str(r["blocked_path"]), str(r["blockedPath"]))); blocked != "" {
		detailParts = append(detailParts, "Path: "+blocked)
	}
	displayInput := any(input)
	hubTitle := ""
	if pres, ok := mcpHubToolDisplay("", name, input); ok {
		hubTitle = pres.Title
		displayInput = pres.DisplayInput
	}
	if formatted := pretty(displayInput); formatted != "" {
		detailParts = append(detailParts, formatted)
	}
	title := strings.TrimSpace(cmp.Or(hubTitle, str(r["display_name"]), str(r["title"]), name))
	request := model.Request{Kind: "approval", Title: title, Detail: clip(strings.Join(detailParts, "\n\n")), Questions: []model.Question{}, SubagentID: subagentID}
	sessionUpdates := []object(nil)
	if name == "AskUserQuestion" {
		request.Kind = "question"
		request.Title = "Agent needs your input"
		rawQuestions := arr(input["questions"])
		for i, q := range rawQuestions {
			q := obj(q)
			text := strings.TrimSpace(str(q["question"]))
			if text == "" {
				continue
			}
			header := strings.TrimSpace(str(q["header"]))
			if header == "" && len(rawQuestions) > 1 {
				header = fmt.Sprintf("Question %d", i+1)
			}
			question := model.Question{
				ID:               str(q["question"]),
				AllowAttachments: true,
				Header:           header,
				Text:             text,
				Options:          []model.QuestionOption{},
			}
			question.Multiple, _ = q["multiSelect"].(bool)
			for _, o := range arr(q["options"]) {
				o := obj(o)
				label := strings.TrimSpace(str(o["label"]))
				if label == "" {
					continue
				}
				question.Options = append(question.Options, model.QuestionOption{
					ID:          str(o["label"]),
					Label:       label,
					Description: strings.TrimSpace(str(o["description"])),
					Preview:     str(o["preview"]),
				})
			}
			request.Questions = append(request.Questions, question)
		}
	} else if r["requires_user_interaction"] != true && r["server_policy_ask_only"] != true {
		if r["suppress_always_allow_rule"] != true && !in.DisableWriteTools && NormalizedPermissionMode(in.MaxPermissionMode) != "read_only" {
			sessionUpdates = claudeSessionPermissionUpdates(r["permission_suggestions"], in.Provider, userSettings, in.MaxPermissionMode)
		}
		if len(sessionUpdates) > 0 {
			request.Options = []model.RequestOption{
				{ID: claudeOptAllowOnce, Name: "Allow once", Allow: true},
				{ID: claudeOptAllowSession, Name: "Allow this session", Allow: true},
				{ID: claudeOptDecline, Name: "Decline", Allow: false},
			}
			request.AllowOnce = &model.Answer{Allow: true, OptionID: claudeOptAllowOnce, Answers: map[string][]string{}}
		} else {
			request.AllowOnce = &model.Answer{Allow: true, Answers: map[string][]string{}}
		}
	}
	answer, err := sink.Ask(ctx, request)
	if err != nil {
		return err
	}
	response := object{"behavior": "deny", "message": "The user declined this action.", "decisionClassification": "user_reject"}
	if answer.Allow && answer.OptionID != claudeOptDecline {
		response = object{"behavior": "allow", "updatedInput": input}
		if request.Kind == "question" {
			answers := object{}
			for key, v := range answer.Answers {
				answers[key] = strings.Join(v, ", ")
			}
			input["answers"] = answers
		} else if answer.OptionID == claudeOptAllowSession && len(sessionUpdates) > 0 {
			for _, u := range sessionUpdates {
				if str(u["type"]) == "setMode" {
					if target := str(u["mode"]); target != "" {
						if err := sink.SyncPermission(claudePermissionFromNative(target)); err != nil {
							return err
						}
						resident.setPermission(target)
					}
				}
			}
			response["updatedPermissions"] = sessionUpdates
			response["decisionClassification"] = "user_permanent"
		} else {
			response["decisionClassification"] = "user_temporary"
		}
	}
	if toolUseID != "" {
		response["toolUseID"] = toolUseID
	}
	return p.Send(object{"type": "control_response", "response": object{"subtype": "success", "request_id": frame["request_id"], "response": response}})
}

const (
	claudeMaxInlineImageBytes = 5 << 20
	claudeMaxInlinePDFBytes   = 16 << 20
	claudeMaxTurnEncodedBytes = 24 << 20
)

func claudeSteerNeedsOwnTurn(in Input) bool {
	if strings.HasPrefix(strings.TrimSpace(in.Text), "/") {
		return true
	}
	for _, ref := range in.References {
		if ref.Kind == "skill" && ref.Provider == in.Provider.ID {
			return true
		}
	}
	return false
}

func detectClaudeImageMediaType(declared string, data []byte) string {
	sniffed := strings.SplitN(http.DetectContentType(data), ";", 2)[0]
	switch sniffed {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		return sniffed
	}
	return declared
}

func claudeContent(in Input) ([]object, error) {
	if name, arg := in.command(); name == "goal" {
		switch strings.ToLower(arg) {
		case "pause", "resume", "edit":
			return nil, errors.New("Claude /goal supports an objective, status, or clear")
		case "show", "status":
			in.Text = "/goal"
		}
	}
	// Preserve leading /command when attachments or references accompany it by
	// clearing inline prefix wrappers that would hide the slash token.
	if name, _ := in.command(); name == "" && strings.HasPrefix(strings.TrimSpace(in.Text), "/") {
		in.Text = strings.TrimSpace(in.Text)
		in.MemoryContext = ""
		in.DelegationContext = ""
		in.ChannelPrompt = ""
		in.TaskPrompt = ""
	}
	var nativeSkills []model.Reference
	for _, ref := range in.References {
		if ref.Kind == "skill" && ref.Provider == in.Provider.ID && strings.TrimSpace(ref.Name) != "" {
			nativeSkills = append(nativeSkills, ref)
		}
	}
	leadText := in.Message()
	// Per claude-code#87113, Claude expands only one `/name` starting the final text
	// block. Earlier same-provider skills get explicit path/name annotations here.
	if len(nativeSkills) > 1 {
		for _, ref := range nativeSkills[:len(nativeSkills)-1] {
			if p := in.skillPath(ref); p != "" {
				leadText += fmt.Sprintf("\n\n[The user invoked skill /%s. Follow the instructions at: %s]", ref.Name, p)
			} else {
				leadText += fmt.Sprintf("\n\nUse the /%s skill for this request.", ref.Name)
			}
		}
	}
	content := []object{{"type": "text", "text": leadText}}
	budgetUsed := len(leadText)
	for _, file := range in.Attachments {
		if file.Image() {
			info, err := os.Stat(file.Path)
			if err != nil {
				return nil, err
			}
			if info.Size() > claudeMaxInlineImageBytes {
				// Leave oversized images as path references to avoid Anthropic 400 rejections.
				continue
			}
			encodedLen := base64.StdEncoding.EncodedLen(int(info.Size()))
			if budgetUsed+encodedLen > claudeMaxTurnEncodedBytes {
				continue
			}
			data, err := readBoundedFile(file.Path, claudeMaxInlineImageBytes)
			if errors.Is(err, errFileTooLarge) {
				continue
			}
			if err != nil {
				return nil, err
			}
			mediaType := detectClaudeImageMediaType(file.MediaType, data)
			content = append(content, object{"type": "image", "source": object{"type": "base64", "media_type": mediaType, "data": base64.StdEncoding.EncodeToString(data)}})
			budgetUsed += encodedLen
		} else if strings.EqualFold(strings.TrimSpace(strings.SplitN(file.MediaType, ";", 2)[0]), "application/pdf") {
			info, err := os.Stat(file.Path)
			if err != nil || info.Size() <= 0 || info.Size() > claudeMaxInlinePDFBytes {
				continue
			}
			encodedLen := base64.StdEncoding.EncodedLen(int(info.Size()))
			if budgetUsed+encodedLen > claudeMaxTurnEncodedBytes {
				continue
			}
			data, err := readBoundedFile(file.Path, claudeMaxInlinePDFBytes)
			if err != nil {
				continue
			}
			content = append(content, object{"type": "document", "source": object{"type": "base64", "media_type": "application/pdf", "data": base64.StdEncoding.EncodeToString(data)}})
			budgetUsed += encodedLen
		}
	}
	if len(nativeSkills) > 0 {
		last := nativeSkills[len(nativeSkills)-1]
		content = append(content, object{"type": "text", "text": "/" + strings.TrimPrefix(strings.TrimSpace(last.Name), "/")})
	}
	return content, nil
}

// Claude caps the auto-compact window at the model's context and triggers
// compaction 33,000 tokens below the configured window.
const claudeAutoCompactReserveTokens int64 = 33_000

func claudeAutoCompactThreshold(autoCompactWindow int, window int64) int64 {
	limit := int64(autoCompactWindow)
	if limit <= claudeAutoCompactReserveTokens {
		return 0
	}
	if window > 0 && limit >= window {
		return 0
	}
	return limit - claudeAutoCompactReserveTokens
}

func claudeUsageSample(usage object) object {
	if iterations := arr(usage["iterations"]); len(iterations) > 0 {
		for i := len(iterations) - 1; i >= 0; i-- {
			sample := obj(iterations[i])
			if str(sample["type"]) == "message" {
				return sample
			}
		}
	}
	return usage
}

func claudeUsageCounts(usage object) (input, total int64) {
	sample := claudeUsageSample(usage)
	for _, key := range []string{"input_tokens", "cache_read_input_tokens", "cache_creation_input_tokens"} {
		if n, ok := nonNegativeInt(sample[key]); ok {
			input += n
		}
	}
	output, _ := nonNegativeInt(sample["output_tokens"])
	return input, input + output
}

func mergeClaudeStreamUsage(current, delta object) object {
	merged := maps.Clone(current)
	if merged == nil {
		merged = object{}
	}
	for _, key := range []string{"iterations", "input_tokens", "cache_creation_input_tokens", "cache_read_input_tokens", "output_tokens", "cache_creation"} {
		if value, ok := delta[key]; ok && value != nil {
			merged[key] = value
		}
	}
	return merged
}

func stripClaudeModelSuffix(model string) string {
	if i := strings.IndexByte(model, '['); i > 0 {
		return model[:i]
	}
	return model
}

func claudeRememberContextWindows(modelUsage object, cache map[string]int64) {
	for name, raw := range modelUsage {
		entry := obj(raw)
		if w, ok := nonNegativeInt(entry["contextWindow"]); ok && w > 0 {
			cache[name] = w
			if canonical := str(entry["canonicalModel"]); canonical != "" {
				cache[canonical] = w
			}
		}
	}
}

func claudeResolveContextWindow(modelUsage object, model string, cache map[string]int64) int64 {
	if w, ok := nonNegativeInt(obj(modelUsage[model])["contextWindow"]); ok && w > 0 {
		return w
	}
	base := stripClaudeModelSuffix(model)
	for name, raw := range modelUsage {
		entry := obj(raw)
		w, ok := nonNegativeInt(entry["contextWindow"])
		if !ok || w <= 0 {
			continue
		}
		if str(entry["canonicalModel"]) == model || (base != "" && (stripClaudeModelSuffix(name) == base || stripClaudeModelSuffix(str(entry["canonicalModel"])) == base)) {
			return w
		}
	}
	if len(modelUsage) == 1 {
		for _, raw := range modelUsage {
			if w, ok := nonNegativeInt(obj(raw)["contextWindow"]); ok && w > 0 {
				return w
			}
		}
	}
	if w := cache[model]; w > 0 {
		return w
	}
	if base != "" {
		if w := cache[base]; w > 0 {
			return w
		}
		for name, w := range cache {
			if w > 0 && stripClaudeModelSuffix(name) == base {
				return w
			}
		}
	}
	return 0
}

func setClaudeContext(sink Sink, in Input, requestedAt time.Time, used, window int64, usageMap object, knownTTL *time.Duration) error {
	if used < 0 || (used == 0 && window <= 0) {
		return nil
	}
	if window < 0 {
		window = 0
	}
	usage := &model.ContextUsage{
		Used:                 used,
		Window:               window,
		AutoCompactThreshold: claudeAutoCompactThreshold(in.Provider.AutoCompactWindow, window),
	}
	if knownTTL != nil && *knownTTL > 0 {
		usage.PromptCacheTTLSeconds = int64(*knownTTL / time.Second)
	}
	if !requestedAt.IsZero() && usageMap != nil {
		// Start at submission, so a slow response cannot extend a cache's lifetime.
		sample := claudeUsageSample(usageMap)
		cache := obj(sample["cache_creation"])
		if len(cache) == 0 {
			cache = obj(usageMap["cache_creation"])
		}
		hour, _ := nonNegativeInt(cache["ephemeral_1h_input_tokens"])
		short, _ := nonNegativeInt(cache["ephemeral_5m_input_tokens"])
		cacheRead, _ := nonNegativeInt(sample["cache_read_input_tokens"])
		var ttl time.Duration
		switch {
		case hour > 0:
			ttl = time.Hour
		case short > 0:
			ttl = 5 * time.Minute
		case cacheRead > 0:
			if knownTTL != nil && *knownTTL > 0 {
				ttl = *knownTTL
			} else {
				ttl = 5 * time.Minute
			}
		}
		if ttl != 0 {
			if knownTTL != nil {
				*knownTTL = ttl
			}
			usage.PromptCacheExpiresAt = requestedAt.Add(ttl).UnixMilli()
			usage.PromptCacheTTLSeconds = int64(ttl / time.Second)
			usage.CacheRunID = in.RunID
		}
	}
	return sink.UpdateRuntime(func(s *model.SessionRuntime) { s.Context = usage })
}
