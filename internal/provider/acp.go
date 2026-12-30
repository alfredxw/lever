package provider

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"lever/internal/device"
	"lever/internal/model"
	"lever/internal/workspace"
)

// The SDK owns JSON-RPC framing, ordering and cancellation. Lever offers no
// filesystem or terminal callbacks: the agent retains its own tool execution.
type acpRuntime struct {
	conn          *acp.Connection
	process       *device.Process
	initial       acp.InitializeResponse
	sink          Sink
	ctx           context.Context
	cancel        context.CancelFunc
	mu            sync.Mutex
	provider      model.Provider
	cwd           string
	antigravity        bool
	session            acp.SessionId
	modelQueued            bool
	active             bool
	prompted           bool
	modeTouched        bool
	promptStarted      chan struct{}
	agyCLI             bool
	commands           map[acp.SessionId][]model.NativeCommand
	titles             map[acp.SessionId]string
	publishedTitle     string
	contextUsage       map[acp.SessionId]model.ContextUsage
	publishedContext   *model.ContextUsage
	lastContextUsed    int64
	compacted          bool
	modelContextWindow int64
	skillCommands      map[string]bool
	nativeSkills       []string
	disabledSkills     []string
	commandUpdate         chan struct{}
	background            *antigravityBackground
	orphanedBackground    bool
	promptReplyOpen       bool
	pendingSteerID        string
	pendingSteerWaitUsage bool
	steerAck              chan string
	stopWatch             func()
	cancelOnce            sync.Once
	items            map[string]model.Item
	tools            map[string]*acpToolState
	toolUpdated      chan struct{}
	subagents        map[string]*subagent
	assets           string
	runID            string
	imageBudget      *turnImageBudget
	imageSeq         int
	generatedImages  []string
	firstGeneratedID   string
	lastTextID             string
	turnReplyTextID        string
	turnReplyClosedByUsage bool
	textEndedWithEmbed     bool
	textID             string
	textMessageID    string
	textBuf          strings.Builder
	nextMsg          int
	err              error
	output           *antigravityOutput
	preset           *antigravityPreset
	syncSettings     func()
	cleanup          func()
	sessionDB        *antigravitySessionDB
	dshFlash         bool
	dshPreset        *dshPermissionPreset
	dshAutoApprove   bool
}

// Models is the v1 model-selection shape still emitted by existing ACP agents.
// Newer agents use the standard model/thought_level configuration categories.
type acpState struct {
	SessionID     acp.SessionId             `json:"sessionId"`
	Modes         *acp.SessionModeState     `json:"modes"`
	ConfigOptions []acp.SessionConfigOption `json:"configOptions"`
	Models        *struct {
		CurrentModelID  string `json:"currentModelId"`
		AvailableModels []struct {
			ModelID string         `json:"modelId"`
			Name    string         `json:"name"`
			Meta    map[string]any `json:"_meta,omitempty"`
		} `json:"availableModels"`
	} `json:"models"`
}

func openACP(ctx context.Context, config model.Provider, cwd string, sink Sink, permission string) (*acpRuntime, error) {
	if isDSHACP(config) {
		return openDSH(ctx, config, cwd, sink, permission)
	}
	return openACPWithAuth(ctx, config, cwd, sink, nil, permission)
}

func openACPWithAuth(ctx context.Context, config model.Provider, cwd string, sink Sink, onURL func(string), permission string) (*acpRuntime, error) {
	c, retryWithoutPPS, err := openACPOptions(ctx, config, cwd, sink, onURL, permission, true)
	if err != nil && retryWithoutPPS && ctx.Err() == nil {
		c, _, err = openACPOptions(ctx, config, cwd, sink, onURL, permission, false)
	}
	return c, err
}

func openACPOptions(ctx context.Context, config model.Provider, cwd string, sink Sink, onURL func(string), permission string, processPerSession bool) (*acpRuntime, bool, error) {
	path, err := Executable(ctx, config)
	if err != nil {
		return nil, false, err
	}
	ctx, cancel := context.WithCancel(ctx)
	c := &acpRuntime{
		ctx:           ctx,
		cancel:        cancel,
		sink:          sink,
		provider:      config,
		cwd:           cwd,
		antigravity:   config.Type == "antigravity",
		agyCLI:        IsAntigravityCLI(config, path) && (config.Type == "antigravity" || slices.Contains(config.Args, "acp")),
		items:         map[string]model.Item{},
		tools:         map[string]*acpToolState{},
		subagents:     map[string]*subagent{},
		imageBudget:   newTurnImageBudget(),
		commands:      make(map[acp.SessionId][]model.NativeCommand),
		titles:        make(map[acp.SessionId]string),
		contextUsage:  make(map[acp.SessionId]model.ContextUsage),
		commandUpdate: make(chan struct{}, 1),
	}
	var cmd *exec.Cmd
	if config.Type == "antigravity" {
		nativeCLI := IsAntigravityCLI(config, path)
		c.background = newAntigravityBackground()
		if nativeCLI {
			c.preset = antigravityCLIPreset(permission)
		}
		cmd, c.syncSettings, c.cleanup, err = antigravityCommand(ctx, config, path, cwd, c.preset, processPerSession)
		if err != nil {
			cancel()
			return nil, false, err
		}
		c.output = &antigravityOutput{onURL: onURL, cancel: cancel, nativeCLI: nativeCLI}
		cmd.Stderr = c.output
	} else {
		cmd = device.Command(path, config.Args...)
		cmd.Dir = cwd
		if err := applyProfile(cmd, config); err != nil {
			cancel()
			return nil, false, err
		}
		if isDSH(config) {
			cmd.Env = applyDSHPermissionEnv(cmd.Env, permission)
		}
	}
	if wsEnv := workspaceEnvFromContext(ctx); len(wsEnv) > 0 {
		applyWorkspaceEnv(cmd, config, wsEnv)
	}
	if spec, ok := agentCLIEnvFromContext(ctx); ok {
		applyAgentCLIEnv(cmd, spec)
	}
	c.process, err = device.StartProtocol(cmd, func(w io.Writer, r io.Reader) <-chan struct{} {
		if c.output != nil {
			r = c.output.stdout(r)
		}
		c.conn = acp.NewConnection(c.handle, w, r)
		return c.conn.Done()
	})
	if err != nil {
		cancel()
		if c.cleanup != nil {
			c.cleanup()
		}
		return nil, false, err
	}
	c.stopWatch, _ = watchTurnCancel(ctx, c.process, c.sendCancel)
	timeout := setupTimeout(config)
	if onURL != nil {
		timeout = 5 * time.Minute
	}
	initCtx, stop := context.WithTimeout(ctx, timeout)
	defer stop()
	initRequest := acp.InitializeRequest{
		ProtocolVersion: acp.ProtocolVersionNumber,
		ClientInfo:      &acp.Implementation{Name: "lever", Version: "0.7.0"},
	}
	if sink != nil {
		initRequest.ClientCapabilities = acp.ClientCapabilities{
			Elicitation: &acp.ElicitationCapabilities{
				Form: &acp.ElicitationFormCapabilities{},
			},
		}
	}
	c.initial, err = acp.SendRequest[acp.InitializeResponse](c.conn, initCtx, "initialize", initRequest)
	if err == nil && c.initial.ProtocolVersion != acp.ProtocolVersionNumber {
		err = fmt.Errorf("Unsupported ACP protocol version: %d (Lever supports v1)", c.initial.ProtocolVersion)
	}
	if err == nil && config.Type == "antigravity" && !IsAntigravityCLI(config, path) {
		err = c.conn.SendRequestNoResult(initCtx, "authenticate", object{"methodId": antigravityAuthMethod(config)})
	}
	if err != nil {
		c.close()
		retryWithoutPPS := processPerSession && c.output != nil && c.output.failure(nil) == nil && c.output.processPerSessionUnsupported()
		return nil, retryWithoutPPS, c.setupFailure(ctx, initCtx, timeout, "starting the runtime", err)
	}
	return c, false, nil
}

func (c *acpRuntime) sendCancel() {
	c.cancelOnce.Do(func() {
		c.mu.Lock()
		session := c.session
		conn := c.conn
		c.mu.Unlock()
		if conn == nil || session == "" {
			return
		}
		interrupt, stop := context.WithTimeout(context.Background(), time.Second)
		defer stop()
		_ = conn.SendNotification(interrupt, "session/cancel", acp.CancelNotification{SessionId: session})
	})
}

func (c *acpRuntime) close() {
	defer c.cancel()
	if c.stopWatch != nil {
		c.stopWatch()
	}
	if c.output != nil && c.output.reader != nil {
		_ = c.output.reader.Close()
	}
	c.process.Close()
	if c.cleanup != nil {
		c.cleanup()
	}
}

func (c *acpRuntime) failure(err error) error {
	if c.output != nil {
		return c.output.failure(err)
	}
	return err
}

func isACPDeadlineError(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var request *acp.RequestError
	if errors.As(err, &request) && request.Code == -32603 {
		if data, ok := request.Data.(map[string]any); ok {
			text, _ := data["error"].(string)
			return text == context.DeadlineExceeded.Error()
		}
	}
	return false
}

func (c *acpRuntime) setupFailure(parent, setup context.Context, timeout time.Duration, action string, err error) error {
	err = c.failure(err)
	if err == nil || parent.Err() != nil || !isACPDeadlineError(err) {
		return err
	}
	if errors.Is(setup.Err(), context.DeadlineExceeded) {
		return formatTimeoutError(c.provider, timeout, action)
	}
	return formatTimeoutError(c.provider, 0, action)
}

func normalizeACPDeadline(ctx context.Context, config model.Provider, action string, err error) error {
	if err == nil || !isACPDeadlineError(err) {
		return err
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	var timedOut setupTimeoutErr
	if errors.As(err, &timedOut) {
		return err
	}
	if ctx.Err() == nil {
		return formatTimeoutError(config, 0, action)
	}
	return err
}

func (c *acpRuntime) capabilities() model.ProviderCapabilities {
	a := c.initial.AgentCapabilities
	return model.ProviderCapabilities{Steering: c.steerMethod() != "", Images: a.PromptCapabilities.Image, Audio: a.PromptCapabilities.Audio, Files: true, FileLinksOnly: !a.PromptCapabilities.EmbeddedContext, MultiRoot: a.SessionCapabilities.AdditionalDirectories != nil, MCP: true, Resume: a.LoadSession || a.SessionCapabilities.Resume != nil, Fork: a.SessionCapabilities.Fork != nil}
}

func acpDirectoryContext(caps model.ProviderCapabilities) bool {
	return !caps.MultiRoot && caps.Files
}

func acpSupportsSystemPromptAppend(initial acp.InitializeResponse) bool {
	if initial.AgentCapabilities.Meta == nil {
		return false
	}
	agy := obj(initial.AgentCapabilities.Meta["antigravity"])
	sp := obj(agy["systemPrompt"])
	return sp["append"] == true
}

func (c *acpRuntime) sessionState(ctx context.Context, cwd, native string, directories []string, servers []acp.McpServer, systemPromptAppend ...string) (acpState, error) {
	if servers == nil {
		servers = []acp.McpServer{}
	}
	var agyMeta object
	if c.output != nil && c.initial.AgentInfo != nil {
		switch c.initial.AgentInfo.Version {
		case "1.4.2", "1.4.3", "1.4.4", "1.4.5":
			// These versions otherwise write a system skill into the workspace.
			agyMeta = object{"disabledTools": []string{"run_workflow"}}
		}
	}
	if len(systemPromptAppend) > 0 && systemPromptAppend[0] != "" && acpSupportsSystemPromptAppend(c.initial) {
		if agyMeta == nil {
			agyMeta = object{}
		}
		agyMeta["systemPrompt"] = object{"append": systemPromptAppend[0]}
	}
	var meta map[string]any
	if len(agyMeta) > 0 {
		meta = object{"antigravity": agyMeta}
	}
	if native == "" {
		return acp.SendRequest[acpState](c.conn, ctx, "session/new", acp.NewSessionRequest{Meta: meta, Cwd: cwd, AdditionalDirectories: directories, McpServers: servers})
	}
	c.mu.Lock()
	c.session = acp.SessionId(native)
	c.mu.Unlock()
	if c.initial.AgentCapabilities.SessionCapabilities.Resume != nil {
		return acp.SendRequest[acpState](c.conn, ctx, "session/resume", acp.ResumeSessionRequest{Meta: meta, SessionId: acp.SessionId(native), Cwd: cwd, AdditionalDirectories: directories, McpServers: servers})
	}
	if !c.initial.AgentCapabilities.LoadSession {
		return acpState{}, errors.New("This ACP runtime cannot restore native sessions")
	}
	// Replay from session/load is suppressed until Prompt begins. Lever already
	// owns its visible history and must not append that replay to the new run.
	return acp.SendRequest[acpState](c.conn, ctx, "session/load", acp.LoadSessionRequest{Meta: meta, SessionId: acp.SessionId(native), Cwd: cwd, AdditionalDirectories: directories, McpServers: servers})
}

func acpChoices(option *acp.SessionConfigOptionSelect) []acp.SessionConfigSelectOption {
	if option.Options.Ungrouped != nil {
		return []acp.SessionConfigSelectOption(*option.Options.Ungrouped)
	}
	var out []acp.SessionConfigSelectOption
	if option.Options.Grouped != nil {
		for _, group := range *option.Options.Grouped {
			out = append(out, group.Options...)
		}
	}
	return out
}

func (state acpState) option(category acp.SessionConfigOptionCategory) *acp.SessionConfigOptionSelect {
	for _, option := range state.ConfigOptions {
		if s := option.Select; s != nil && ((s.Category != nil && *s.Category == category) || (s.Category == nil && string(s.Id) == string(category))) {
			return s
		}
	}
	return nil
}

func acpMetaContextWindow(meta map[string]any) int64 {
	for _, key := range []string{"totalContextTokens", "contextWindow", "context_window", "maxContextTokens"} {
		if w, ok := nonNegativeInt(meta[key]); ok && w > 0 {
			return w
		}
	}
	return 0
}

func (state acpState) activeModelContextWindow() int64 {
	if option := state.option(acp.SessionConfigOptionCategoryModel); option != nil {
		for _, value := range acpChoices(option) {
			if value.Value == option.CurrentValue {
				if w := acpMetaContextWindow(value.Meta); w > 0 {
					return w
				}
			}
		}
	}
	if state.Models != nil {
		for _, value := range state.Models.AvailableModels {
			if value.ModelID == state.Models.CurrentModelID {
				if w := acpMetaContextWindow(value.Meta); w > 0 {
					return w
				}
			}
		}
	}
	return 0
}

func (state acpState) hasMode(id string) bool {
	if id == "" {
		return false
	}
	if option := state.option(acp.SessionConfigOptionCategoryMode); option != nil {
		return slices.ContainsFunc(acpChoices(option), func(value acp.SessionConfigSelectOption) bool {
			return string(value.Value) == id
		})
	}
	if state.Modes != nil {
		return slices.ContainsFunc(state.Modes.AvailableModes, func(mode acp.SessionMode) bool {
			return string(mode.Id) == id
		})
	}
	return false
}

func (state acpState) activeModelImages() *bool {
	if option := state.option(acp.SessionConfigOptionCategoryModel); option != nil {
		for _, value := range acpChoices(option) {
			if value.Value == option.CurrentValue {
				if v, ok := value.Meta["images"].(bool); ok {
					return new(v)
				}
			}
		}
	}
	if state.Models != nil {
		for _, value := range state.Models.AvailableModels {
			if value.ModelID == state.Models.CurrentModelID {
				if v, ok := value.Meta["images"].(bool); ok {
					return new(v)
				}
			}
		}
	}
	return nil
}

func acpModelMeta(meta map[string]any, isDefault bool, fallbackEfforts []string, fallbackDefault string) (images *bool, efforts []string, defaultEffort string) {
	if v, ok := meta["images"].(bool); ok {
		images = new(v)
	}
	if rawEfforts, ok := meta["efforts"].([]any); ok {
		efforts = make([]string, 0, len(rawEfforts))
		for _, raw := range rawEfforts {
			if value := str(raw); value != "" {
				efforts = append(efforts, value)
			}
		}
		defaultEffort = str(meta["defaultEffort"])
		if defaultEffort == "" && isDefault && fallbackDefault != "" && slices.Contains(efforts, fallbackDefault) {
			defaultEffort = fallbackDefault
		}
		return images, efforts, defaultEffort
	}
	return images, fallbackEfforts, fallbackDefault
}

func (state acpState) catalog() model.Catalog {
	catalog := model.Catalog{Models: []model.ModelInfo{}, Permissions: []model.PermissionInfo{}}
	efforts, defaultEffort := []string{}, ""
	if option := state.option(acp.SessionConfigOptionCategoryThoughtLevel); option != nil {
		defaultEffort = string(option.CurrentValue)
		for _, value := range acpChoices(option) {
			if v := string(value.Value); v != "" {
				efforts = append(efforts, v)
			}
		}
	}
	if option := state.option(acp.SessionConfigOptionCategoryModel); option != nil {
		for _, value := range acpChoices(option) {
			isDefault := value.Value == option.CurrentValue
			images, modelEfforts, modelDefaultEffort := acpModelMeta(value.Meta, isDefault, efforts, defaultEffort)
			catalog.Models = append(catalog.Models, model.ModelInfo{
				ID:            string(value.Value),
				Name:          value.Name,
				Images:        images,
				Default:       isDefault,
				Efforts:       modelEfforts,
				DefaultEffort: modelDefaultEffort,
			})
		}
	} else if state.Models != nil {
		for _, value := range state.Models.AvailableModels {
			isDefault := value.ModelID == state.Models.CurrentModelID
			images, modelEfforts, modelDefaultEffort := acpModelMeta(value.Meta, isDefault, efforts, defaultEffort)
			catalog.Models = append(catalog.Models, model.ModelInfo{
				ID:            value.ModelID,
				Name:          value.Name,
				Images:        images,
				Default:       isDefault,
				Efforts:       modelEfforts,
				DefaultEffort: modelDefaultEffort,
			})
		}
	}
	if len(catalog.Models) == 0 {
		catalog.Models = append(catalog.Models, model.ModelInfo{Name: "Default", Default: true, Efforts: efforts, DefaultEffort: defaultEffort})
	}
	if option := state.option(acp.SessionConfigOptionCategoryMode); option != nil {
		catalog.DefaultPermission = string(option.CurrentValue)
		for _, value := range acpChoices(option) {
			catalog.Permissions = append(catalog.Permissions, model.PermissionInfo{ID: string(value.Value), Name: value.Name, Description: value.Description})
		}
	} else if state.Modes != nil {
		catalog.DefaultPermission = string(state.Modes.CurrentModeId)
		for _, value := range state.Modes.AvailableModes {
			catalog.Permissions = append(catalog.Permissions, model.PermissionInfo{ID: string(value.Id), Name: value.Name, Description: value.Description})
		}
	}
	return catalog
}

func discoverACP(ctx context.Context, config model.Provider, cwd string) (_ model.Catalog, err error) {
	defer func() { err = normalizeACPDeadline(ctx, config, "loading models", err) }()
	if config.Type == "antigravity" {
		// Catalog access is account-scoped. Do not run project hooks or create
		// native skill placeholders in the user's workspace while probing.
		probe, err := antigravityProbeDir(ctx)
		if err != nil {
			return model.Catalog{}, err
		}
		cwd = probe
		defer os.RemoveAll(probe)
	}
	c, err := openACP(ctx, config, cwd, nil, "")
	if err != nil {
		return model.Catalog{}, err
	}
	var state acpState
	defer func() {
		if state.SessionID != "" && c.initial.AgentCapabilities.SessionCapabilities.Close != nil {
			closeCtx, stop := context.WithTimeout(context.Background(), 2*time.Second)
			_ = c.conn.SendRequestNoResult(closeCtx, "session/close", acp.CloseSessionRequest{SessionId: state.SessionID})
			stop()
		}
		c.close()
		if config.Type == "antigravity" {
			removeAntigravityProbe(ctx, config, string(state.SessionID), cwd)
		}
	}()
	state, err = c.sessionState(ctx, cwd, "", nil, []acp.McpServer{})
	if err != nil {
		return model.Catalog{}, c.failure(err)
	}
	c.mu.Lock()
	c.session = state.SessionID
	c.mu.Unlock()
	catalog := state.catalog()
	if c.dshFlash {
		addDSHFlashAlias(&catalog)
	}
	if config.Type == "antigravity" {
		if len(catalog.Models) == 1 && catalog.Models[0].ID == "" {
			return model.Catalog{}, errors.New("Antigravity returned no available models. Check this Google account's access.")
		}
		// Thinking levels are model-specific. Read each model's actual options
		// instead of advertising the default model's levels for every model.
		var original model.Selection
		for _, entry := range catalog.Models {
			if entry.Default {
				original.Model, original.Effort = entry.ID, entry.DefaultEffort
			}
		}
		for i := range catalog.Models {
			entry := &catalog.Models[i]
			if err := c.applySelection(ctx, &state, model.Selection{Model: entry.ID}); err != nil {
				return model.Catalog{}, c.failure(err)
			}
			current := state.catalog()
			for _, m := range current.Models {
				if m.Default {
					entry.Efforts, entry.DefaultEffort = m.Efforts, m.DefaultEffort
				}
			}
		}
		if original.Model != "" {
			if err := c.applySelection(ctx, &state, original); err != nil {
				return model.Catalog{}, c.failure(err)
			}
		}
	}
	catalog.Capabilities = c.capabilities()
	catalog.Commands = c.initialCommands(ctx, state.SessionID)
	catalog.Path, _ = Executable(ctx, config)
	if c.initial.AgentInfo != nil {
		catalog.Version = c.initial.AgentInfo.Version
	}
	return catalog, nil
}

func (c *acpRuntime) applySelection(ctx context.Context, state *acpState, selection model.Selection) error {
	if c.dshFlash {
		current := state.option(acp.SessionConfigOptionCategoryModel)
		if selection.Model == dshLegacyFlashModel || (selection.Model == "" && current != nil && current.CurrentValue == dshLegacyFlashModel) {
			selection.Model = dshFlashModel
		}
	}
	for _, change := range []struct {
		category acp.SessionConfigOptionCategory
		value    string
	}{
		{acp.SessionConfigOptionCategoryModel, selection.Model}, {acp.SessionConfigOptionCategoryThoughtLevel, selection.Effort}, {acp.SessionConfigOptionCategoryMode, selection.Permission},
	} {
		if change.value == "" {
			continue
		}
		if option := state.option(change.category); option != nil {
			if !slices.ContainsFunc(acpChoices(option), func(value acp.SessionConfigSelectOption) bool { return string(value.Value) == change.value }) {
				// ACP v1 only advertises thought_level for the initial model during discovery.
				// Fall back to the active model's default when it accepts a narrower set.
				if change.category == acp.SessionConfigOptionCategoryThoughtLevel {
					continue
				}
				return fmt.Errorf("Unsupported ACP %s: %s", change.category, change.value)
			}
			if string(option.CurrentValue) == change.value {
				continue
			}
			updated, err := acp.SendRequest[acp.SetSessionConfigOptionResponse](c.conn, ctx, "session/set_config_option", object{"sessionId": c.session, "configId": option.Id, "value": change.value})
			if err != nil {
				return err
			}
			if updated.ConfigOptions != nil {
				state.ConfigOptions = updated.ConfigOptions
			}
			if change.category == acp.SessionConfigOptionCategoryMode {
				if option := state.option(change.category); option == nil || string(option.CurrentValue) != change.value {
					return errors.New("ACP runtime did not apply the selected permission mode")
				}
			}
			continue
		}
		switch change.category {
		case acp.SessionConfigOptionCategoryMode:
			if state.Modes == nil || !slices.ContainsFunc(state.Modes.AvailableModes, func(mode acp.SessionMode) bool { return string(mode.Id) == change.value }) {
				return fmt.Errorf("Unsupported ACP permission mode: %s", change.value)
			}
			if string(state.Modes.CurrentModeId) != change.value {
				if err := c.conn.SendRequestNoResult(ctx, "session/set_mode", acp.SetSessionModeRequest{SessionId: c.session, ModeId: acp.SessionModeId(change.value)}); err != nil {
					return err
				}
				state.Modes.CurrentModeId = acp.SessionModeId(change.value)
			}
		case acp.SessionConfigOptionCategoryModel:
			if state.Models != nil && state.Models.CurrentModelID == change.value {
				continue
			}
			if err := c.conn.SendRequestNoResult(ctx, "session/set_model", object{"sessionId": c.session, "modelId": change.value}); err != nil {
				if c.antigravity && c.agyCLI && state.antigravityModelListUnavailable(change.value, err) {
					return errors.New("The Antigravity model list is temporarily unavailable. No message was sent. Check your network or proxy connection and try again.")
				}
				return err
			}
			if state.Models != nil {
				state.Models.CurrentModelID = change.value
			}
		case acp.SessionConfigOptionCategoryThoughtLevel:
			// The active model does not expose a thought_level option; keep its default.
			continue
		default:
			return errors.New("This ACP runtime does not offer reasoning effort configuration")
		}
	}
	return nil
}

func (c *acpRuntime) resetTurnState(config model.Provider, sink Sink, assets, runID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.provider = config
	c.sink = sink
	c.assets = assets
	c.runID = runID
	c.active = false
	c.signalToolUpdateLocked()
	c.modeTouched = false
	c.orphanedBackground = false
	c.promptStarted = nil
	c.compacted = false
	c.items = map[string]model.Item{}
	c.tools = map[string]*acpToolState{}
	c.subagents = map[string]*subagent{}
	c.imageBudget = newTurnImageBudget()
	c.imageSeq = 0
	c.generatedImages = nil
	c.firstGeneratedID = ""
	c.lastTextID = ""
	c.clearTurnReply()
	c.textEndedWithEmbed = false
	c.textID = ""
	c.textMessageID = ""
	c.textBuf.Reset()
	c.nextMsg = 0
	c.err = nil
	if c.antigravity {
		c.background = newAntigravityBackground()
	}
}

func runACP(ctx context.Context, in Input, sink Sink) (err error) {
	if in.Recovery != nil && in.Recovery.Continue {
		if in.Session.NativeID == "" {
			return errors.New("Cannot continue ACP reply without a native session")
		}
		in.Text, in.History, in.HistoryContext = ContinueInterruptedPrompt, "", ""
		in.Attachments, in.References = nil, nil
	}
	cwd := workspace.CWD(in.Session.Scope)
	if isTraeCLI(in.Provider) {
		// Connections created by the original plugin retain its old manifest arguments.
		if slices.Equal(in.Provider.Args, []string{"acp", "serve"}) {
			in.Provider.Args = []string{"acp", "serve", "-c", "features.headless_queue_status=true"}
		}
		in.Provider.Args = traeSkillArguments(in.Provider.Args, in.Skills)
	}
	stateDir, _ := ctx.Value(stateDirKey{}).(string)
	poolEnabled := in.Provider.Type == "antigravity" && stateDir != "" && in.Session.ID != "" && in.Recovery == nil && runtimePoolEnabled("antigravity")
	setupAction := sessionSetupAction(in.Session.NativeID != "")
	execPath, execErr := Executable(ctx, in.Provider)
	computeDirs := func(caps model.ProviderCapabilities, agyCLI bool) (dirs, contextDirs []string) {
		dirs = additionalDirectories(in.Session.Scope)
		if acpDirectoryContext(caps) {
			contextDirs, dirs = dirs, nil
		}
		if agyCLI && caps.MultiRoot && in.Skills.AntigravityCatalogRoot != "" {
			dirs = append(dirs, in.Skills.AntigravityCatalogRoot)
		}
		if caps.MultiRoot && in.Skills.AntigravityRoot != "" {
			dirs = append(dirs, in.Skills.AntigravityRoot)
		}
		if caps.MultiRoot && in.Assets != "" {
			attachRoot := filepath.Join(in.Assets, "attachments")
			if err := os.MkdirAll(attachRoot, 0700); err == nil {
				dirs = append(dirs, attachRoot)
			}
		}
		return dirs, contextDirs
	}
	var res *acpResident
	reused := false
	if poolEnabled && execErr == nil && !in.Skills.Changed {
		if raw, ok := defaultRuntimePool.takeIf(stateDir, in.Session.ID, "antigravity", in.Session.NativeID, func(raw resident) bool {
			prev := raw.(*acpResident)
			prevCaps := prev.c.capabilities()
			prevDirs, _ := computeDirs(prevCaps, prev.c.agyCLI)
			prevHasSP := prev.c.antigravity && acpSupportsSystemPromptAppend(prev.c.initial)
			return prev.matchesSpec(newACPLaunchSpec(in, execPath, cwd, prevDirs, prevHasSP))
		}); ok {
			prev := raw.(*acpResident)
			if prev.mcpRelay != nil {
				if relayErr := prev.mcpRelay.set(in.MCPURL, in.MCPToken); relayErr != nil {
					prev.close()
					prev = nil
				}
			} else if in.MCPURL != "" && (!in.StableMCPToken || prev.mcpEndpoint != in.MCPURL+"\x00"+in.MCPToken) {
				prev.close()
				prev = nil
			}
			if prev != nil {
				if prev.cliRelay != nil {
					if relayErr := prev.cliRelay.set(in.MCPURL, in.ContextToken); relayErr != nil {
						prev.close()
						prev = nil
					}
				} else if hasAgentCLIEndpoint(in.MCPURL, in.ContextToken) {
					prev.close()
					prev = nil
				}
			}
			if prev != nil {
				res = prev
				reused = true
			}
		}
	} else {
		defaultRuntimePool.evict(stateDir, EvictFilter{SessionID: in.Session.ID})
	}
	var c *acpRuntime
	if reused {
		c = res.c
		c.resetTurnState(in.Provider, sink, in.Assets, in.RunID)
	} else {
		var cliRelay *agentCLIRelay
		var cliSpec *agentCLIEnvSpec
		dataDir := in.LeverDataDir
		if dataDir == "" {
			dataDir = stateDir
		}
		if hasAgentCLIEndpoint(in.MCPURL, in.ContextToken) {
			if poolEnabled {
				var relayErr error
				cliRelay, relayErr = newAgentCLIRelay(in.MCPURL, in.ContextToken)
				if relayErr != nil {
					return relayErr
				}
				cliURL, cliToken := cliRelay.endpoint()
				cliSpec = &agentCLIEnvSpec{dataDir: dataDir, url: cliURL, token: cliToken}
			} else if cliURL, cliToken := directAgentCLIEndpoint(in.MCPURL, in.ContextToken); cliURL != "" {
				cliSpec = &agentCLIEnvSpec{dataDir: dataDir, url: cliURL, token: cliToken}
			}
		}
		openCtx := ctx
		var cancelBase context.CancelFunc
		var detachStartCancel func() bool
		if poolEnabled {
			var startBase context.Context
			startBase, cancelBase = context.WithCancel(context.WithoutCancel(ctx))
			detachStartCancel = context.AfterFunc(ctx, cancelBase)
			openCtx = startBase
		}
		if cliSpec != nil {
			openCtx = withAgentCLIEnv(openCtx, *cliSpec)
		}
		if len(in.WorkspaceEnv) > 0 {
			openCtx = withWorkspaceEnv(openCtx, in.WorkspaceEnv)
		}
		var openErr error
		c, openErr = openACP(openCtx, in.Provider, cwd, sink, in.Selection.Permission)
		if detachStartCancel != nil && !detachStartCancel() {
			if c != nil {
				c.close()
			}
			cancelBase()
			if cliRelay != nil {
				cliRelay.close()
			}
			return ctx.Err()
		}
		if openErr != nil {
			if cancelBase != nil {
				cancelBase()
			}
			if cliRelay != nil {
				cliRelay.close()
			}
			var timedOut setupTimeoutErr
			if ctx.Err() == nil && errors.As(openErr, &timedOut) {
				return formatTimeoutError(in.Provider, timedOut.timeout, setupAction)
			}
			return openErr
		}
		c.assets, c.runID = in.Assets, in.RunID
		res = &acpResident{
			c:          c,
			agentID:    in.Session.AgentID,
			providerID: in.Provider.ID,
			cwd:        cwd,
			cliRelay:   cliRelay,
			cancelBase: cancelBase,
		}
	}
	stopWatch, interrupted := watchTurnCancel(ctx, c.process, func() {
		c.sendCancel()
		c.cancel()
	})
	canPark := false
	defer func() {
		stopWatch()
		c.mu.Lock()
		modeTouched := c.modeTouched
		orphaned := c.orphanedBackground
		session := c.session
		c.mu.Unlock()
		if poolEnabled && canPark && err == nil && ctx.Err() == nil && !interrupted.Load() && !modeTouched && !orphaned && res.nativeID != "" && res.alive() {
			c.mu.Lock()
			c.active = false
			c.signalToolUpdateLocked()
			c.sink = nil
			c.mu.Unlock()
			if res.mcpRelay != nil {
				res.mcpRelay.clear()
			}
			if res.cliRelay != nil {
				res.cliRelay.clear()
			}
			defaultRuntimePool.park(stateDir, in.Session.ID, res)
			return
		}
		if orphaned {
			c.mu.Lock()
			c.active = false
			c.signalToolUpdateLocked()
			c.sink = nil
			c.mu.Unlock()
			if c.conn != nil && session != "" {
				cancelCtx, stopCancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
				_ = c.conn.SendNotification(cancelCtx, "session/cancel", acp.CancelNotification{SessionId: session})
				stopCancel()
				timer := time.NewTimer(200 * time.Millisecond)
				select {
				case <-c.conn.Done():
				case <-c.process.Done:
				case <-timer.C:
				}
				timer.Stop()
			}
		}
		res.close()
	}()
	caps := c.capabilities()
	if in.Steers != nil {
		state := SteerUnavailable
		if caps.Steering {
			state = SteerPending
		}
		if err := sink.SetSteerState(state); err != nil {
			return err
		}
	}
	if len(in.Profile.Skills) > 0 && !acpSkillContext(in.Provider) {
		return errors.New("This ACP runtime does not support Agent skill directories")
	}
	directories, contextDirectories := computeDirs(caps, c.agyCLI)
	c.mu.Lock()
	c.nativeSkills = slices.Clone(in.Skills.NativeSkills)
	c.disabledSkills = slices.Clone(in.Skills.Disabled)
	if caps.MultiRoot && in.Skills.AntigravityRoot != "" {
		c.skillCommands = make(map[string]bool, len(in.Skills.AntigravitySkills))
		for _, name := range in.Skills.AntigravitySkills {
			c.skillCommands[name] = true
		}
	} else {
		c.skillCommands = nil
	}
	c.mu.Unlock()
	timeout := setupTimeout(in.Provider)
	setup, stop := context.WithTimeout(ctx, timeout)
	defer stop()
	var state acpState
	var native string
	var systemPromptAppend string
	if reused {
		state = res.state
		native = res.nativeID
		systemPromptAppend = res.systemPromptAppend
		canPark = true
	} else {
		servers := []acp.McpServer{}
		httpMCP := c.initial.AgentCapabilities.McpCapabilities.Http
		if in.MCPURL != "" {
			if in.StableMCPToken {
				res.mcpEndpoint = in.MCPURL + "\x00" + in.MCPToken
			}
			if httpMCP {
				mcpURL, mcpToken := in.MCPURL, in.MCPToken
				if !in.StableMCPToken && poolEnabled && caps.Resume {
					relay, relayErr := newHTTPMCPRelay(in.MCPURL, in.MCPToken)
					if relayErr != nil {
						return relayErr
					}
					res.mcpRelay = relay
					mcpURL, mcpToken = relay.endpoint()
				}
				servers = append(servers, acp.McpServer{Http: &acp.McpServerHttpInline{Name: "lever", Url: mcpURL, Headers: []acp.HttpHeader{{Name: "Authorization", Value: "Bearer " + mcpToken}}}})
			} else {
				stdio, err := mcpStdioServer("lever", in.MCPURL, in.MCPToken)
				if err != nil {
					return err
				}
				servers = append(servers, stdio)
			}
		} else if in.RequireMCP {
			return errors.New("This ACP runtime does not support the MCP connection required by this message")
		}
		if len(in.MCPServers) > 0 {
			managed, err := acpManagedMCPServers(in.MCPServers, httpMCP, in.MCPToken)
			if err != nil {
				return err
			}
			servers = append(servers, managed...)
		}
		if in.Provider.Type == "antigravity" && in.Profile.Instructions != "" && acpSupportsSystemPromptAppend(c.initial) {
			systemPromptAppend = in.Profile.Instructions
		}
		state, err = c.sessionState(setup, cwd, in.Session.NativeID, directories, servers, systemPromptAppend)
		if err != nil {
			return c.setupFailure(ctx, setup, timeout, setupAction, err)
		}
		native = in.Session.NativeID
		if native == "" {
			native = string(state.SessionID)
		} else if state.SessionID != "" && string(state.SessionID) != native {
			return errors.New("ACP runtime restored a different native session")
		}
		if native == "" {
			return errors.New("ACP runtime returned an empty native session ID")
		}
		c.mu.Lock()
		c.session = acp.SessionId(native)
		c.mu.Unlock()
		res.state = state
		res.dirs = directories
		res.nativeID = native
		res.systemPromptAppend = systemPromptAppend
		if execErr == nil && caps.Resume && (in.MCPURL == "" || httpMCP || in.StableMCPToken) {
			res.spec = newACPLaunchSpec(in, execPath, cwd, directories, c.antigravity && acpSupportsSystemPromptAppend(c.initial))
			canPark = true
		}
	}
	if caps.Resume {
		if err = sink.Bind(native); err != nil {
			return err
		}
	}
	selection := in.Selection
	if c.preset != nil {
		selection.Permission = c.preset.nativeMode
	} else if c.dshPreset != nil && !state.hasMode(selection.Permission) {
		selection.Permission = ""
	}
	if err = c.applySelection(setup, &state, selection); err != nil {
		return c.setupFailure(ctx, setup, timeout, setupAction, err)
	}
	res.state = state
	name, argument := in.command()
	leadName, _ := Command(in.Text, false, false)
	var advertised []model.NativeCommand
	if name != "" || leadName != "" || (caps.MultiRoot && len(in.Skills.AntigravitySkills) > 0) {
		advertised = c.initialCommands(setup, c.session)
		if (name != "" || leadName != "") && advertised == nil && in.Session.Runtime != nil && in.Session.Runtime.Commands != nil {
			advertised = *in.Session.Runtime.Commands
		}
	}
	nativeCommand := hasCommand(advertised, name)
	leadingNative := !nativeCommand && leadName != "" && !isCoreNativeCommand(leadName) && hasCommand(advertised, leadName)
	if !nativeCommand && (name == "goal" || name == "loop" || name == "compact") {
		return fmt.Errorf("This ACP session does not advertise /%s", name)
	}
	if nativeCommand && in.Provider.Type == "antigravity" && name == "goal" && (argument == "" || slices.Contains([]string{"pause", "resume", "clear", "edit", "status", "show"}, strings.ToLower(argument))) {
		return errors.New("Antigravity /goal requires an objective")
	}
	alreadyPrompted := acpAlreadyPrompted(in)
	promptInput := in
	if systemPromptAppend != "" {
		promptInput.Profile.Instructions = ""
	}
	promptCaps := caps
	if img := state.activeModelImages(); img != nil && !*img {
		for _, file := range promptInput.Attachments {
			if file.Image() {
				return errors.New("The selected model does not accept images")
			}
		}
		promptCaps.Images = false
	}
	prompt, err := acpPromptWithLeadingCommand(promptInput, promptCaps, advertised, leadingNative)
	if err != nil {
		return err
	}
	if nativeCommand {
		prompt[0] = acp.TextBlock(strings.TrimSpace(in.Text))
	} else if in.Skills.Context != "" && (!alreadyPrompted || in.Skills.Changed) {
		prompt = append(prompt, acp.TextBlock("\n\n"+in.Skills.Context))
	}
	if !nativeCommand && caps.FileLinksOnly {
		for _, path := range contextDirectories {
			prompt = append(prompt, acp.ResourceLinkBlock(filepath.Base(path), acpFileURI(path)))
		}
	} else if !nativeCommand && len(contextDirectories) > 0 {
		prompt = append(prompt, acp.ResourceBlock(acp.EmbeddedResourceResource{
			TextResourceContents: &acp.TextResourceContents{
				Uri:      "lever://workspace/additional-directories",
				MimeType: new("application/json"),
				Text:     pretty(object{"additionalDirectories": contextDirectories}),
			},
		}))
	}
	c.mu.Lock()
	if in.Session.Runtime != nil && in.Session.Runtime.Context != nil && in.Session.Runtime.Context.Used > 0 {
		c.lastContextUsed = in.Session.Runtime.Context.Used
	}
	c.modelContextWindow = state.activeModelContextWindow()
	c.active = true
	c.prompted = true
	if commands, ok := c.commands[c.session]; ok {
		err = c.publishCommands(commands)
	}
	if err == nil {
		if title := c.titles[c.session]; title != "" {
			err = c.publishTitle(title)
		}
	}
	if err == nil {
		if usage, ok := c.contextUsage[c.session]; ok {
			if usage.Window <= 0 && c.modelContextWindow > 0 {
				usage.Window = c.modelContextWindow
				c.contextUsage[c.session] = usage
			}
			err = c.publishContextUsageLocked(usage)
		}
	}
	c.mu.Unlock()
	if err != nil {
		return err
	}
	if c.preset == nil && c.dshPreset == nil && (state.option(acp.SessionConfigOptionCategoryMode) != nil || state.Modes != nil) {
		sink.EnablePermissionChanges(func(ctx context.Context, permission string) error {
			c.mu.Lock()
			active := c.active
			if active {
				c.modeTouched = true
			}
			c.mu.Unlock()
			if !active {
				return errors.New("The ACP prompt is no longer active")
			}
			if c.output != nil && c.output.nativeCLI && antigravityCLIPreset(permission) != nil {
				return errors.New("Antigravity permission presets take effect on the next turn")
			}
			err := c.applySelection(ctx, &state, model.Selection{Permission: permission})
			if err != nil && ctx.Err() != nil {
				return errors.Join(ErrUnconfirmed, err)
			}
			return err
		})
	}
	var outcome func(acp.StopReason) error
	if in.Provider.Type == "antigravity" {
		sessionDB := openAntigravitySessionDB(c.ctx, in.Provider, native)
		c.mu.Lock()
		c.sessionDB = sessionDB
		c.mu.Unlock()
		outcome = watchAntigravityOutcomeDB(c.ctx, sessionDB)
		if c.background != nil {
			c.mu.Lock()
			c.background.probe = sessionDB.watchBackground()
			c.background.childProbe = sessionDB.watchSubagents(native)
			c.background.commandProbe = sessionDB.watchCommands(native)
			c.mu.Unlock()
		}
	}
	err = c.prompt(ctx, prompt, outcome, in.Steers)
	if c.syncSettings != nil {
		c.syncSettings()
	}
	if err == nil && caps.Resume {
		c.mu.Lock()
		compacted := c.compacted
		c.mu.Unlock()
		if (nativeCommand && name == "compact") || compacted {
			_ = sink.UpdateRuntime(func(s *model.SessionRuntime) {
				if in.ProfileUpdatedAt != "" {
					s.PromptedAt = ""
				}
				s.MemoryInjected = false
			})
		} else if !nativeCommand {
			_ = sink.UpdateRuntime(func(s *model.SessionRuntime) {
				if in.ProfileUpdatedAt != "" {
					s.PromptedAt = in.ProfileUpdatedAt
				}
				if in.Recovery == nil {
					s.MemoryInjected = true
				}
			})
		}
	}
	var checkpoint *antigravityAuthCheckpoint
	if errors.As(err, &checkpoint) && c.agyCLI && caps.Resume && name == "" && c.canContinueAfterAuthFailure() {
		checkpoint.native = native
	}
	return err
}

func (c *acpRuntime) prompt(ctx context.Context, prompt []acp.ContentBlock, outcome func(acp.StopReason) error, steers <-chan struct{}) error {
	result, err := c.runPrompts(prompt, steers)
	c.mu.Lock()
	if c.err == nil && err == nil {
		c.err = c.finishMessage()
	}
	if c.err == nil && err == nil && result.StopReason == acp.StopReasonEndTurn {
		c.err = c.projectGeneratedImages()
	}
	outputErr := c.err
	c.setModelQueue(nil)
	c.active = false
	c.signalToolUpdateLocked()
	c.mu.Unlock()
	if outputErr != nil {
		return outputErr
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		var bgTimeout antigravityBackgroundCommandError
		if errors.Is(err, ErrUnconfirmed) || errors.As(err, &bgTimeout) {
			return err
		}
		select {
		case <-c.conn.Done():
			return errors.Join(ErrUnconfirmed, err)
		default:
			if isACPDeadlineError(err) {
				return formatTimeoutError(c.provider, 0, "waiting for a response")
			}
			return err
		}
	}
	if outcome != nil {
		if err := outcome(result.StopReason); err != nil {
			return err
		}
	}
	switch result.StopReason {
	case acp.StopReasonEndTurn, acp.StopReasonRefusal:
		return nil
	case acp.StopReasonCancelled:
		return context.Canceled
	default:
		return fmt.Errorf("ACP turn stopped before completion: %s", result.StopReason)
	}
}

func acpAlreadyPrompted(in Input) bool {
	return in.Session.NativeID != "" &&
		in.History == "" &&
		in.Session.Runtime != nil &&
		in.Session.Runtime.PromptedAt != "" &&
		in.ProfileUpdatedAt != "" &&
		in.Session.Runtime.PromptedAt == in.ProfileUpdatedAt
}

func acpPrompt(in Input, caps model.ProviderCapabilities, advertised []model.NativeCommand) ([]acp.ContentBlock, error) {
	return acpPromptWithLeadingCommand(in, caps, advertised, false)
}

func acpPromptWithLeadingCommand(in Input, caps model.ProviderCapabilities, advertised []model.NativeCommand, preserveLeadingCommand bool) ([]acp.ContentBlock, error) {
	var skills []string
	if caps.MultiRoot && len(in.Skills.AntigravitySkills) > 0 {
		refs := make([]model.Reference, 0, len(in.References))
		for _, ref := range in.References {
			name := in.Skills.AntigravitySkills[ref.Path]
			if ref.Kind == "skill" && hasCommand(advertised, name) {
				if !slices.Contains(skills, "/"+name) {
					skills = append(skills, "/"+name)
				}
			} else {
				refs = append(refs, ref)
			}
		}
		in.References = refs
	}
	var text string
	if preserveLeadingCommand {
		// Keep leading slash command (e.g. /browser ...) at the very start of
		// the first text block even when attachments, references, history, or
		// Agent instructions are present so the ACP runtime still expands it.
		var trailing []string
		if in.Profile.Instructions != "" && !acpAlreadyPrompted(in) {
			trailing = append(trailing, "Agent instructions:\n"+in.Profile.Instructions)
		}
		if in.MemoryContext != "" {
			trailing = append(trailing, in.MemoryContext)
		}
		if in.HistoryContext != "" {
			trailing = append(trailing, in.HistoryContext)
		}
		if in.ChannelPrompt != "" {
			trailing = append(trailing, "<channel-instructions>\n"+in.ChannelPrompt+"\n</channel-instructions>")
		}
		if in.TaskPrompt != "" {
			trailing = append(trailing, "<turn-task>\n"+in.TaskPrompt+"\n</turn-task>")
		}
		if in.DelegationContext != "" {
			trailing = append(trailing, in.DelegationContext)
		}
		bare := in
		bare.Text = strings.TrimSpace(in.Text)
		bare.MemoryContext, bare.HistoryContext, bare.ChannelPrompt, bare.TaskPrompt, bare.DelegationContext = "", "", "", "", ""
		text = bare.Message()
		if len(trailing) > 0 {
			text += "\n\n" + strings.Join(trailing, "\n\n")
		}
	} else {
		text = in.Message()
		if in.Profile.Instructions != "" && !acpAlreadyPrompted(in) {
			text = "Agent instructions:\n" + in.Profile.Instructions + "\n\nUser message:\n" + text
		}
	}
	// Antigravity expands consecutive skill commands only at the start of
	// the first text block, before Agent instructions and handoff history.
	if len(skills) > 0 {
		text = strings.Join(skills, " ") + " " + text
	}
	prompt := []acp.ContentBlock{acp.TextBlock(text)}
	for _, file := range in.Attachments {
		mediaType := strings.ToLower(strings.TrimSpace(strings.SplitN(file.MediaType, ";", 2)[0]))
		if mediaType == "audio/wave" || mediaType == "audio/x-wav" {
			mediaType = "audio/wav"
		}
		audioFile := strings.HasPrefix(mediaType, "audio/") && mediaType != "audio/*" && mediaType != "audio/"
		videoFile := isACPVideoAttachment(file.Name, mediaType)
		audioSizeOK := file.Size <= model.MaxSingleShotAttachmentBytes
		if audioFile && file.Size == 0 {
			if info, statErr := os.Stat(file.Path); statErr == nil {
				audioSizeOK = info.Size() <= model.MaxSingleShotAttachmentBytes
			}
		}
		audio := audioFile && caps.Audio && audioSizeOK
		if in.Provider.Type == "antigravity" && audio {
			switch mediaType {
			case "audio/aac", "audio/flac", "audio/mp3", "audio/mpeg", "audio/mp4", "audio/m4a", "audio/x-m4a", "audio/ogg", "audio/wav", "audio/webm":
			default:
				audio = false
			}
		}
		// Antigravity keeps video attachments path-only in prompt text so Gemini
		// reads them natively via read_file while non-Gemini models, >20 MiB
		// clips, and Windows paths avoid inline resource_link rejections.
		if in.Provider.Type == "antigravity" && videoFile {
			continue
		}
		if file.Image() || audio {
			if file.Image() && !caps.Images {
				return nil, errors.New("This ACP runtime does not accept images")
			}
			data, err := readBoundedFile(file.Path, maxInlineMediaBytes)
			if err != nil {
				return nil, err
			}
			encoded := base64.StdEncoding.EncodeToString(data)
			if audio {
				prompt = append(prompt, acp.AudioBlock(encoded, mediaType))
			} else {
				prompt = append(prompt, acp.ImageBlock(encoded, file.MediaType))
			}
		} else {
			fileCaps := caps
			fileCaps.FileLinksOnly = caps.FileLinksOnly || audioFile || videoFile || file.Size > maxEmbeddedACPFileBytes
			block, err := acpResource(file.Path, file.Name, file.MediaType, fileCaps)
			if err != nil {
				return nil, err
			}
			prompt = append(prompt, block)
		}
	}
	// The handoff already carries an inline history tail and a local path.
	if in.History != "" && caps.Files {
		block, err := acpResource(in.History, filepath.Base(in.History), "application/x-ndjson", caps)
		if err != nil {
			return nil, err
		}
		prompt = append(prompt, block)
	}
	return prompt, nil
}

func acpFileURI(path string) string {
	return (&url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(path), "/")}).String()
}

const maxEmbeddedACPFileBytes = 4 << 20

func isACPVideoAttachment(name, mediaType string) bool {
	if strings.HasPrefix(mediaType, "video/") && mediaType != "video/*" && mediaType != "video/" &&
		mediaType != "video/mp2t" && mediaType != "video/vnd.dlna.mpeg-tts" {
		return true
	}
	if mediaType != "" && mediaType != "application/octet-stream" {
		return false
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".avi", ".m4v", ".mkv", ".mov", ".mp4", ".ogv", ".webm":
		return true
	}
	return false
}

func acpResource(path, name, mediaType string, caps model.ProviderCapabilities) (acp.ContentBlock, error) {
	if !caps.Files {
		return acp.ContentBlock{}, errors.New("This ACP runtime does not accept embedded files")
	}
	uri := acpFileURI(path)
	linkOnly := caps.FileLinksOnly
	if !linkOnly {
		if info, err := os.Stat(path); err == nil && info.Size() > maxEmbeddedACPFileBytes {
			linkOnly = true
		}
	}
	if linkOnly {
		block := acp.ResourceLinkBlock(name, uri)
		block.ResourceLink.MimeType = &mediaType
		return block, nil
	}
	data, err := readBoundedFile(path, maxEmbeddedACPFileBytes)
	if errors.Is(err, errFileTooLarge) {
		block := acp.ResourceLinkBlock(name, uri)
		block.ResourceLink.MimeType = &mediaType
		return block, nil
	}
	if err != nil {
		return acp.ContentBlock{}, err
	}
	if strings.HasPrefix(mediaType, "text/") || mediaType == "application/json" || mediaType == "application/x-ndjson" {
		return acp.ContentBlock{Resource: &acp.ContentBlockResource{Resource: acp.EmbeddedResourceResource{TextResourceContents: &acp.TextResourceContents{Uri: uri, MimeType: &mediaType, Text: string(data)}}}}, nil
	}
	return acp.ContentBlock{Resource: &acp.ContentBlockResource{Resource: acp.EmbeddedResourceResource{BlobResourceContents: &acp.BlobResourceContents{Uri: uri, MimeType: &mediaType, Blob: base64.StdEncoding.EncodeToString(data)}}}}, nil
}

func (c *acpRuntime) setModelQueue(position *int) {
	if position == nil && !c.modelQueued {
		return
	}
	c.modelQueued = position != nil
	c.sink.SetModelQueue(position)
}

// Called under c.mu for the active TRAE session only. Never parse localized messages.
func (c *acpRuntime) traeQueueStatus(meta map[string]any) {
	trae, _ := meta["trae"].(map[string]any)
	status, _ := trae["queueStatus"].(map[string]any)
	switch status["state"] {
	case "queued", "waiting":
		position := 0
		if n, ok := status["position"].(float64); ok && n > 0 && n <= 2147483647 && n == float64(int(n)) {
			position = int(n)
		}
		c.setModelQueue(&position)
	case "ready":
		c.setModelQueue(nil)
	}
}

const acpPermissionToolCacheWait = 200 * time.Millisecond

func (c *acpRuntime) isSameSessionLocked(sessionID acp.SessionId) bool {
	if sessionID == c.session {
		return true
	}
	return c.antigravity && c.sessionDB != nil && sessionID != "" &&
		c.sessionDB.ownsChildSession(string(c.session), string(sessionID))
}

func (c *acpRuntime) signalToolUpdateLocked() {
	if c.toolUpdated != nil {
		close(c.toolUpdated)
		c.toolUpdated = nil
	}
}

// acp-go-sdk dispatches inbound requests concurrently with queued notifications,
// so a preceding tool_call update may still be in flight when an id-only
// session/request_permission arrives.
func (c *acpRuntime) waitForPermissionToolLocked(ctx context.Context, sessionID acp.SessionId, callID string) {
	if callID == "" || c.tools[callID] != nil {
		return
	}
	var runtimeDone <-chan struct{}
	if c.ctx != nil {
		runtimeDone = c.ctx.Done()
	}
	timer := time.NewTimer(acpPermissionToolCacheWait)
	defer timer.Stop()
	for c.active && c.isSameSessionLocked(sessionID) && c.sink != nil && c.tools[callID] == nil {
		if c.toolUpdated == nil {
			c.toolUpdated = make(chan struct{})
		}
		ch := c.toolUpdated
		c.mu.Unlock()
		select {
		case <-ch:
			c.mu.Lock()
		case <-timer.C:
			c.mu.Lock()
			return
		case <-ctx.Done():
			c.mu.Lock()
			return
		case <-runtimeDone:
			c.mu.Lock()
			return
		}
	}
}

func (c *acpRuntime) handle(ctx context.Context, method string, raw json.RawMessage) (any, *acp.RequestError) {
	switch method {
	case "session/request_permission":
		var params acp.RequestPermissionRequest
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, acp.NewInvalidParams(err.Error())
		}
		c.mu.Lock()
		sameSession := c.isSameSessionLocked(params.SessionId)
		active := c.active && sameSession
		sink := c.sink
		autoApprove := c.dshAutoApprove
		interaction := (c.antigravity || c.output != nil) && strings.HasPrefix(string(params.ToolCall.ToolCallId), "interaction_")
		var autoOption acp.PermissionOptionId
		var autoSelected bool
		if active && !interaction && autoApprove && len(params.Options) > 0 {
			autoOption, autoSelected = selectACPAutoApproveOption(params.Options)
		}
		callID := string(params.ToolCall.ToolCallId)
		if active && sink != nil && len(params.Options) > 0 && !autoSelected && !interaction &&
			acpPermissionNeedsToolCache(params.ToolCall) {
			c.waitForPermissionToolLocked(ctx, params.SessionId, callID)
			sameSession = c.isSameSessionLocked(params.SessionId)
			active = c.active && sameSession
			sink = c.sink
		}
		var cachedTool *acpToolState
		var finishErr error
		if active && sink != nil && len(params.Options) > 0 && !autoSelected {
			var knownTool bool
			cachedTool, knownTool = c.tools[callID]
			if cachedTool != nil {
				copied := *cachedTool
				cachedTool = &copied
			}
			if !knownTool && params.SessionId == c.session {
				c.clearTurnReply()
			}
			c.noteAntigravityOutputLocked(knownTool)
			finishErr = c.finishMessage()
			if finishErr == nil && c.background != nil {
				c.background.startRequest()
				defer c.finishAntigravityRequest()
			}
		}
		c.mu.Unlock()
		cancelled := acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{Cancelled: &acp.RequestPermissionOutcomeCancelled{}}}
		if autoSelected {
			return acp.RequestPermissionResponse{
				Outcome: acp.RequestPermissionOutcome{
					Selected: &acp.RequestPermissionOutcomeSelected{OptionId: autoOption},
				},
			}, nil
		}
		if finishErr != nil {
			c.mu.Lock()
			c.err = finishErr
			c.mu.Unlock()
			c.cancel()
			return cancelled, nil
		}
		if !active || sink == nil || len(params.Options) == 0 {
			return cancelled, nil
		}
		request := model.Request{Kind: "approval", Title: "Tool permission", Questions: []model.Question{}}
		if interaction {
			questionText := "Choose an option"
			if params.ToolCall.Title != nil && strings.TrimSpace(*params.ToolCall.Title) != "" {
				questionText = strings.TrimSpace(*params.ToolCall.Title)
			}
			questionOptions := make([]model.QuestionOption, 0, len(params.Options))
			for _, option := range params.Options {
				label := strings.TrimSpace(option.Name)
				if label == "" {
					label = string(option.OptionId)
				}
				questionOptions = append(questionOptions, model.QuestionOption{
					ID:    string(option.OptionId),
					Label: label,
				})
			}
			request = model.Request{
				Kind:  "question",
				Title: "Agent needs your input",
				Questions: []model.Question{{
					ID:          string(params.ToolCall.ToolCallId),
					Header:      "Question",
					Text:        questionText,
					Options:     questionOptions,
					AllowCustom: boolPtr(false),
				}},
			}
		} else {
			request.Title, request.Detail = acpPermissionRequestPresentation(params.ToolCall, cachedTool, c.cwd)
			for _, option := range params.Options {
				request.Options = append(request.Options, model.RequestOption{ID: string(option.OptionId), Name: option.Name, Allow: option.Kind == acp.PermissionOptionKindAllowOnce || option.Kind == acp.PermissionOptionKindAllowAlways})
				if request.AllowOnce == nil && option.Kind == acp.PermissionOptionKindAllowOnce {
					request.AllowOnce = &model.Answer{Allow: true, Answers: map[string][]string{}, OptionID: string(option.OptionId)}
				}
			}
		}
		answer, err := sink.Ask(ctx, request)
		if err != nil {
			if c.ctx.Err() != nil {
				return cancelled, nil
			}
			select {
			case <-c.conn.Done():
				err = fmt.Errorf("%w: runtime disconnected during approval", ErrUnconfirmed)
			default:
				if ctx.Err() != nil {
					return cancelled, nil
				}
			}
			c.mu.Lock()
			c.err = err
			c.mu.Unlock()
			c.cancel()
			return cancelled, nil
		}
		selectedID := answer.OptionID
		if interaction {
			if !answer.Allow {
				return cancelled, nil
			}
			if selectedID == "" {
				if values := answer.Answers[string(params.ToolCall.ToolCallId)]; len(values) > 0 {
					selectedID = values[0]
				}
			}
		}
		if selectedID == "" {
			return cancelled, nil
		}
		for _, option := range params.Options {
			if string(option.OptionId) == selectedID {
				return acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{Selected: &acp.RequestPermissionOutcomeSelected{OptionId: option.OptionId}}}, nil
			}
		}
		if interaction {
			var matched *acp.PermissionOption
			for i := range params.Options {
				label := strings.TrimSpace(params.Options[i].Name)
				if label == "" {
					label = string(params.Options[i].OptionId)
				}
				if label == selectedID {
					if matched != nil {
						matched = nil
						break
					}
					matched = &params.Options[i]
				}
			}
			if matched != nil {
				return acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{Selected: &acp.RequestPermissionOutcomeSelected{OptionId: matched.OptionId}}}, nil
			}
			return cancelled, nil
		}
		return nil, acp.NewInvalidParams("Unknown permission option")
	case acp.ClientMethodElicitationCreate:
		return c.handleElicitation(ctx, raw)
	case acp.ClientMethodElicitationComplete:
		return nil, nil
	case "session/update":
		var update acp.SessionNotification
		if err := json.Unmarshal(raw, &update); err != nil {
			return nil, acp.NewInvalidParams(err.Error())
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if u := update.Update.AvailableCommandsUpdate; u != nil {
			if c.session != "" && update.SessionId != c.session {
				return nil, nil
			}
			commands := make([]model.NativeCommand, 0, len(u.AvailableCommands))
			for _, v := range u.AvailableCommands {
				command := model.NativeCommand{Name: v.Name, Description: v.Description}
				if v.Input != nil && v.Input.Unstructured != nil {
					command.ArgumentHint = v.Input.Unstructured.Hint
				}
				commands = append(commands, command)
			}
			c.commands[update.SessionId] = commands
			select {
			case c.commandUpdate <- struct{}{}:
			default:
			}
			if c.active && c.sink != nil {
				if err := c.publishCommands(commands); err != nil {
					return nil, acp.NewInternalError(err.Error())
				}
			}
			return nil, nil
		}
		if u := update.Update.SessionInfoUpdate; u != nil {
			if c.active && update.SessionId == c.session && isTraeCLI(c.provider) {
				c.traeQueueStatus(u.Meta)
			}
			if !c.provider.UsesNativeTitles() {
				return nil, nil
			}
			if c.session != "" && update.SessionId != c.session {
				return nil, nil
			}
			if u.Title == nil {
				return nil, nil
			}
			title := normalizeConversationTitle(*u.Title)
			if title == "" {
				return nil, nil
			}
			if c.titles == nil {
				c.titles = make(map[acp.SessionId]string)
			}
			c.titles[update.SessionId] = title
			if c.active {
				if err := c.publishTitle(title); err != nil {
					return nil, acp.NewInternalError(err.Error())
				}
			}
			return nil, nil
		}
		if usage, ok := c.extractContextUsageLocked(update); ok && (c.session == "" || update.SessionId == c.session) {
			if c.contextUsage == nil {
				c.contextUsage = make(map[acp.SessionId]model.ContextUsage)
			}
			c.contextUsage[update.SessionId] = usage
			if c.sink != nil && (c.active || (c.prompted && update.SessionId == c.session)) {
				if err := c.publishContextUsageLocked(usage); err != nil {
					return nil, acp.NewInternalError(err.Error())
				}
			}
		}
		if update.Update.UsageUpdate != nil {
			if c.active && c.background != nil && update.SessionId == c.session {
				if err := c.finishMessage(); err != nil {
					c.err = err
					c.cancel()
					return nil, acp.NewInternalError(err.Error())
				}
				if c.turnReplyTextID != "" {
					c.turnReplyClosedByUsage = true
				}
				c.promptReplyOpen = false
				c.pendingSteerWaitUsage = false
				c.background.observe(update.Update, c.tools)
			}
			return nil, nil
		}
		if !c.active || update.SessionId != c.session {
			return nil, nil
		}
		u := &update.Update
		if c.promptStarted != nil && (u.UserMessageChunk != nil || u.AgentMessageChunk != nil || u.AgentThoughtChunk != nil || u.ToolCall != nil || u.Plan != nil) {
			close(c.promptStarted)
			c.promptStarted = nil
		}
		if c.modelQueued && (u.AgentMessageChunk != nil || u.AgentThoughtChunk != nil || u.ToolCall != nil || u.Plan != nil) {
			c.setModelQueue(nil)
		}
		c.observeAntigravitySteerBoundaryLocked(update.Update)
		if err := c.update(update.Update); err != nil {
			c.err = err
			c.cancel()
			return nil, acp.NewInternalError(err.Error())
		}
		if c.background != nil {
			if c.background.observe(update.Update, c.tools) && c.turnReplyClosedByUsage {
				if err := c.markTurnReplyFinal(); err != nil {
					c.err = err
					c.cancel()
					return nil, acp.NewInternalError(err.Error())
				}
			}
		}
		return nil, nil
	default:
		return nil, acp.NewMethodNotFound(method)
	}
}

func (c *acpRuntime) handleElicitation(ctx context.Context, raw json.RawMessage) (any, *acp.RequestError) {
	var params struct {
		SessionID       acp.SessionId   `json:"sessionId"`
		Mode            string          `json:"mode"`
		Message         string          `json:"message"`
		RequestedSchema json.RawMessage `json:"requestedSchema"`
		Meta            map[string]any  `json:"_meta"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, acp.NewInvalidParams(err.Error())
	}
	cancelled := object{"action": "cancel"}
	declined := object{"action": "decline"}
	c.mu.Lock()
	sameSession := params.SessionID == "" || params.SessionID == c.session
	if !sameSession && c.antigravity && c.sessionDB != nil {
		sameSession = c.sessionDB.ownsChildSession(string(c.session), string(params.SessionID))
	}
	active := c.active && sameSession
	sink := c.sink
	var finishErr error
	if active && sink != nil {
		if params.SessionID == "" || params.SessionID == c.session {
			c.clearTurnReply()
		}
		c.noteAntigravityOutputLocked(false)
		finishErr = c.finishMessage()
		if finishErr == nil && c.background != nil {
			c.background.startRequest()
			defer c.finishAntigravityRequest()
		}
	}
	c.mu.Unlock()
	if finishErr != nil {
		c.mu.Lock()
		c.err = finishErr
		c.mu.Unlock()
		c.cancel()
		return cancelled, nil
	}
	if !active || sink == nil {
		return cancelled, nil
	}
	if !isFormElicitationMode(params.Mode) {
		return cancelled, nil
	}
	trimmedSchema := bytes.TrimSpace(params.RequestedSchema)
	if len(trimmedSchema) == 0 {
		if str(params.Meta["codex_approval_kind"]) == "mcp_tool_call" {
			trimmedSchema = []byte(`{"type":"object","properties":{}}`)
		} else {
			return cancelled, nil
		}
	}
	form, ok := parseElicitationForm(trimmedSchema, params.Message, elicitationOptions{
		allowOther:                 params.Meta["cognition.ai/allowOther"] == true,
		antigravityTitleAsQuestion: c.antigravity,
	})
	if !ok || isUnanswerableBrowserAuth(params.Meta, form) {
		return cancelled, nil
	}
	allowSession, allowAlways := elicitationPersistScopes(params.Meta)
	var request model.Request
	if form.empty {
		title := elicitationDisplayTitle(params.Meta, params.Message, "", form.title, "Confirmation required")
		request = model.Request{
			Kind:      "approval",
			Title:     title,
			Detail:    strings.TrimSpace(params.Message),
			Questions: []model.Question{},
			AllowOnce: &model.Answer{Allow: true, OptionID: elicitOptAccept, Answers: map[string][]string{}},
		}
		if allowSession || allowAlways {
			options := []model.RequestOption{
				{ID: elicitOptAccept, Name: "Allow once", Allow: true},
			}
			if allowSession {
				options = append(options, model.RequestOption{ID: elicitOptAcceptSession, Name: "Allow this session", Allow: true})
			}
			if allowAlways {
				options = append(options, model.RequestOption{ID: elicitOptAcceptAlways, Name: "Always allow", Allow: true})
			}
			options = append(options,
				model.RequestOption{ID: elicitOptDecline, Name: "Decline", Allow: false},
				model.RequestOption{ID: elicitOptCancel, Name: "Cancel", Allow: false},
			)
			request.Options = options
		}
	} else {
		title := form.title
		if title == "" {
			title = "Agent needs your input"
		}
		request = model.Request{
			Kind:      "question",
			Title:     title,
			Detail:    strings.TrimSpace(params.Message),
			Questions: form.questions,
		}
	}
	answer, err := sink.Ask(ctx, request)
	if err != nil {
		if c.ctx.Err() != nil {
			return cancelled, nil
		}
		select {
		case <-c.conn.Done():
			err = fmt.Errorf("%w: runtime disconnected during user input", ErrUnconfirmed)
		default:
			if ctx.Err() != nil {
				return cancelled, nil
			}
		}
		c.mu.Lock()
		c.err = err
		c.mu.Unlock()
		c.cancel()
		return cancelled, nil
	}
	if form.empty {
		switch answer.OptionID {
		case elicitOptCancel:
			return cancelled, nil
		case elicitOptDecline:
			return declined, nil
		case elicitOptAcceptSession:
			return object{"action": "accept", "content": object{}, "_meta": object{"persist": "session"}}, nil
		case elicitOptAcceptAlways:
			return object{"action": "accept", "content": object{}, "_meta": object{"persist": "always"}}, nil
		}
		if answer.Allow {
			return object{"action": "accept", "content": object{}}, nil
		}
		return declined, nil
	}
	if !answer.Allow {
		return cancelled, nil
	}
	content, ok := form.content(answer.Answers)
	if !ok {
		return cancelled, nil
	}
	return object{"action": "accept", "content": content}, nil
}

// Turn-local names carry a file selection across ACP, and known or disabled
// Skills belong in the Skills picker rather than the runtime command list.
// The caller holds c.mu.
func (c *acpRuntime) publishCommands(commands []model.NativeCommand) error {
	if len(c.skillCommands) > 0 {
		commands = slices.DeleteFunc(slices.Clone(commands), func(command model.NativeCommand) bool { return c.skillCommands[command.Name] })
	}
	commands = FilterSkillCommands(commands, c.nativeSkills, c.disabledSkills)
	return c.sink.UpdateRuntime(func(s *model.SessionRuntime) { s.Commands = &commands })
}

// publishTitle forwards a session summary title once per distinct value.
// The caller holds c.mu.
func (c *acpRuntime) publishTitle(title string) error {
	if title == "" || c.sink == nil || c.publishedTitle == title || !c.provider.UsesNativeTitles() {
		return nil
	}
	if err := c.sink.Title(title); err != nil {
		return err
	}
	c.publishedTitle = title
	return nil
}

// ACP announcements may precede or follow session/new. Most agents publish
// immediately. An agent without slash commands must still become usable.
func (c *acpRuntime) initialCommands(ctx context.Context, id acp.SessionId) []model.NativeCommand {
	timer := time.NewTimer(250 * time.Millisecond)
	defer timer.Stop()
	for {
		c.mu.Lock()
		commands, ok := c.commands[id]
		c.mu.Unlock()
		if ok {
			return commands
		}
		select {
		case <-c.commandUpdate:
		case <-timer.C:
			return nil
		case <-ctx.Done():
			return nil
		}
	}
}

func hasACPMessageContent(content acp.ContentBlock) bool {
	if content.Text != nil {
		return strings.TrimSpace(content.Text.Text) != ""
	}
	return content.Image != nil || content.Resource != nil || content.ResourceLink != nil || content.Audio != nil
}

func acpText(content acp.ContentBlock) string {
	text, _ := resolveACPContentBlock(nil, content, "")
	return text
}

func resolveACPContentBlock(c *acpRuntime, content acp.ContentBlock, keyPrefix string) (string, *model.ImageFile) {
	cwd, assets, runID := "", "", ""
	var budget *turnImageBudget
	if c != nil {
		cwd, assets, runID, budget = c.cwd, c.assets, c.runID, c.imageBudget
	}
	nextKey := func() string {
		if c != nil {
			c.imageSeq++
			return fmt.Sprintf("%s-%d", safeAssetSegment(keyPrefix, "acp"), c.imageSeq)
		}
		return safeAssetSegment(keyPrefix, "acp")
	}
	switch {
	case content.Text != nil:
		return content.Text.Text, nil
	case content.Image != nil:
		if content.Image.Data != "" {
			if img, ok := materializeBase64Image(assets, runID, nextKey(), content.Image.Data, budget); ok {
				return "", &img
			}
		}
		if content.Image.Uri != nil && *content.Image.Uri != "" {
			if path := normalizeLocalImagePath(*content.Image.Uri, cwd); path != "" {
				return "", &model.ImageFile{Path: path, Name: filepath.Base(path)}
			}
		}
		mimeType := strings.TrimSpace(content.Image.MimeType)
		if mimeType == "" {
			mimeType = "unknown type"
		}
		if content.Image.Uri != nil && strings.TrimSpace(*content.Image.Uri) != "" {
			return fmt.Sprintf("[ACP image (%s): %s]", mimeType, strings.TrimSpace(*content.Image.Uri)), nil
		}
		return fmt.Sprintf("[ACP image (%s)]", mimeType), nil
	case content.Resource != nil:
		if textRes := content.Resource.Resource.TextResourceContents; textRes != nil {
			return textRes.Text, nil
		}
		if blobRes := content.Resource.Resource.BlobResourceContents; blobRes != nil {
			mimeType := ""
			if blobRes.MimeType != nil {
				mimeType = strings.TrimSpace(*blobRes.MimeType)
			}
			if blobRes.Blob != "" && (mimeType == "" || strings.HasPrefix(strings.ToLower(mimeType), "image/")) {
				if img, ok := materializeBase64Image(assets, runID, nextKey(), blobRes.Blob, budget); ok {
					return "", &img
				}
			}
			if blobRes.Uri != "" {
				if path := normalizeLocalImagePath(blobRes.Uri, cwd); path != "" {
					return "", &model.ImageFile{Path: path, Name: filepath.Base(path)}
				}
			}
			label := "[ACP binary resource"
			if mimeType != "" {
				label += " (" + mimeType + ")"
			}
			if uri := strings.TrimSpace(blobRes.Uri); uri != "" {
				label += ": " + uri
			}
			return label + "]", nil
		}
		return "[ACP resource]", nil
	case content.ResourceLink != nil:
		uri := strings.TrimSpace(content.ResourceLink.Uri)
		if path := normalizeLocalImagePath(uri, cwd); path != "" {
			name := strings.TrimSpace(content.ResourceLink.Name)
			if name == "" {
				name = filepath.Base(path)
			}
			return "", &model.ImageFile{Path: path, Name: name}
		}
		label := strings.TrimSpace(content.ResourceLink.Name)
		if content.ResourceLink.Title != nil && strings.TrimSpace(*content.ResourceLink.Title) != "" {
			label = strings.TrimSpace(*content.ResourceLink.Title)
		}
		if label == "" {
			label = "resource"
		}
		if content.ResourceLink.Description != nil && strings.TrimSpace(*content.ResourceLink.Description) != "" {
			label += ": " + strings.TrimSpace(*content.ResourceLink.Description)
		}
		if uri != "" {
			return label + "\n" + uri, nil
		}
		return label, nil
	case content.Audio != nil:
		mimeType := strings.TrimSpace(content.Audio.MimeType)
		if mimeType == "" {
			mimeType = "unknown type"
		}
		return fmt.Sprintf("[ACP audio (%s)]", mimeType), nil
	default:
		return "[ACP content]", nil
	}
}

func (c *acpRuntime) recordGeneratedImages(sourceID string, images []model.ImageFile) {
	for _, img := range images {
		if strings.TrimSpace(img.Path) == "" {
			continue
		}
		c.generatedImages = append(c.generatedImages, img.Path)
		if c.firstGeneratedID == "" {
			c.firstGeneratedID = sourceID
		}
	}
}

func (c *acpRuntime) projectGeneratedImages() error {
	if len(c.generatedImages) == 0 {
		return nil
	}
	saved := c.generatedImages
	c.generatedImages = nil
	if c.lastTextID != "" {
		if item, ok := c.items[c.lastTextID]; ok && item.Kind == "text" {
			updated := appendGeneratedImageEmbeds(item.Text, saved)
			if updated == item.Text {
				return nil
			}
			item.Text = updated
			return c.emit(item)
		}
	}
	text := appendGeneratedImageEmbeds("", saved)
	if text == "" {
		return nil
	}
	msgID := "generated-image-message:" + safeAssetSegment(c.firstGeneratedID, "acp")
	c.lastTextID = msgID
	return c.emit(model.Item{
		ID:     msgID,
		Kind:   "text",
		Phase:  model.ItemPhaseFinal,
		Text:   text,
		Status: "completed",
	})
}

// publishContextUsageLocked forwards distinct context usage updates.
// The caller holds c.mu.
func (c *acpRuntime) publishContextUsageLocked(usage model.ContextUsage) error {
	if c.sink == nil || (usage.Used == 0 && usage.Window == 0) {
		return nil
	}
	if c.publishedContext != nil && *c.publishedContext == usage {
		return nil
	}
	if c.lastContextUsed > 0 && usage.Used > 0 && usage.Used*2 < c.lastContextUsed {
		c.compacted = true
	}
	if usage.Used > 0 {
		c.lastContextUsed = usage.Used
	}
	if err := setContextUsage(c.sink, usage.Used, usage.Window); err != nil {
		return err
	}
	published := usage
	c.publishedContext = &published
	return nil
}

func (c *acpRuntime) extractContextUsageLocked(update acp.SessionNotification) (model.ContextUsage, bool) {
	if u := update.Update.UsageUpdate; u != nil {
		if u.Used < 0 || u.Size < 0 {
			return model.ContextUsage{}, false
		}
		window := int64(u.Size)
		if window <= 0 {
			window = c.modelContextWindow
		}
		if u.Used == 0 && window == 0 {
			return model.ContextUsage{}, false
		}
		return model.ContextUsage{Used: int64(u.Used), Window: window}, true
	}
	if used, ok := nonNegativeInt(update.Meta["totalTokens"]); ok && used > 0 {
		return model.ContextUsage{Used: used, Window: c.modelContextWindow}, true
	}
	return model.ContextUsage{}, false
}

func (c *acpRuntime) update(update acp.SessionUpdate) error {
	var item model.Item
	switch {
	case update.AgentMessageChunk != nil || update.AgentThoughtChunk != nil:
		kind, content, messageID := "text", acp.ContentBlock{}, ""
		if update.AgentMessageChunk != nil {
			content = update.AgentMessageChunk.Content
			if update.AgentMessageChunk.MessageId != nil {
				messageID = *update.AgentMessageChunk.MessageId
			}
		} else {
			kind = "reasoning"
			content = update.AgentThoughtChunk.Content
			if update.AgentThoughtChunk.MessageId != nil {
				messageID = *update.AgentThoughtChunk.MessageId
			}
		}
		text, img := resolveACPContentBlock(c, content, "acp-msg")
		if kind == "reasoning" && text == "" {
			return nil
		}
		if kind == "text" && text == "" && img == nil {
			return nil
		}
		item = c.items[c.textID]
		messageChanged := messageID != "" && c.textMessageID != "" && messageID != c.textMessageID
		if item.Kind != kind || messageChanged {
			if err := c.finishMessage(); err != nil {
				return err
			}
			hasSignal := kind == "text" || strings.TrimSpace(text) != ""
			if hasSignal && c.turnReplyTextID != "" && (c.turnReplyClosedByUsage || (kind == "text" && c.background != nil && c.background.waiting)) {
				if err := c.markTurnReplyFinal(); err != nil {
					return err
				}
			}
			item = model.Item{ID: fmt.Sprintf("message-%d", c.nextMsg), Kind: kind, Status: "running"}
			c.nextMsg++
			c.textID = item.ID
			c.textMessageID = messageID
			c.textBuf.Reset()
		} else if c.textMessageID == "" && messageID != "" {
			c.textMessageID = messageID
		}
		if kind == "text" {
			c.lastTextID = item.ID
		}
		if text != "" {
			if c.textBuf.Len() == 0 && item.Text != "" {
				c.textBuf.WriteString(item.Text)
			}
			cur := c.textBuf.String()
			if (c.textEndedWithEmbed || content.Text == nil) && cur != "" && !strings.HasSuffix(cur, "\n") && !strings.HasPrefix(text, "\n") && !strings.HasPrefix(text, "\r") {
				c.textBuf.WriteString("\n\n")
			}
			c.textBuf.WriteString(text)
			item.Text = c.textBuf.String()
			c.textEndedWithEmbed = false
		}
		if img != nil && kind == "text" {
			item.ImageFiles = appendUniqueImageFile(item.ImageFiles, *img)
			item.Text = appendGeneratedImageEmbeds(item.Text, []string{img.Path})
			c.textBuf.Reset()
			c.textBuf.WriteString(item.Text)
			c.textEndedWithEmbed = true
		}
		if kind == "text" && strings.TrimSpace(item.Text) != "" {
			c.turnReplyTextID = item.ID
			c.turnReplyClosedByUsage = false
		}
	case update.ToolCall != nil:
		if _, known := c.tools[string(update.ToolCall.ToolCallId)]; !known {
			c.clearTurnReply()
		}
		if err := c.finishMessage(); err != nil {
			return err
		}
		state := c.mergeToolCall(update.ToolCall)
		if c.antigravity && isAntigravitySubagentCall(state) {
			return c.emitAntigravitySubagent(state)
		}
		item = c.normalizeToolItem(state)
	case update.ToolCallUpdate != nil:
		if _, known := c.tools[string(update.ToolCallUpdate.ToolCallId)]; !known {
			c.clearTurnReply()
		}
		if err := c.finishMessage(); err != nil {
			return err
		}
		state := c.mergeToolCallUpdate(update.ToolCallUpdate)
		if c.antigravity && isAntigravitySubagentCall(state) {
			return c.emitAntigravitySubagent(state)
		}
		item = c.normalizeToolItem(state)
	case update.Plan != nil:
		if err := c.finishMessage(); err != nil {
			return err
		}
		item = model.Item{ID: "plan", Kind: "plan", Title: "Plan", Status: "running"}
		for _, entry := range update.Plan.Entries {
			item.Text += fmt.Sprintf("%s: %s\n", entry.Status, entry.Content)
		}
	case update.PlanUpdate != nil:
		if err := c.finishMessage(); err != nil {
			return err
		}
		item = model.Item{ID: "plan", Kind: "plan", Title: "Plan", Status: "running"}
		switch {
		case update.PlanUpdate.Plan.Items != nil:
			for _, entry := range update.PlanUpdate.Plan.Items.Entries {
				item.Text += fmt.Sprintf("%s: %s\n", entry.Status, entry.Content)
			}
		case update.PlanUpdate.Plan.Markdown != nil:
			item.Text = clip(update.PlanUpdate.Plan.Markdown.Content)
		case update.PlanUpdate.Plan.File != nil:
			item.Text = update.PlanUpdate.Plan.File.Uri
		default:
			return nil
		}
	default:
		return nil
	}
	return c.emit(item)
}

func (c *acpRuntime) finishMessage() error {
	if c.textID == "" {
		return nil
	}
	item := c.items[c.textID]
	c.textID = ""
	c.textMessageID = ""
	c.textBuf.Reset()
	c.textEndedWithEmbed = false
	item.Status = "completed"
	return c.emit(item)
}

func (c *acpRuntime) clearTurnReply() {
	c.turnReplyTextID = ""
	c.turnReplyClosedByUsage = false
}

func (c *acpRuntime) markTurnReplyFinal() error {
	id := c.turnReplyTextID
	c.clearTurnReply()
	if id == "" {
		return nil
	}
	item, ok := c.items[id]
	if !ok || item.Kind != "text" || strings.TrimSpace(item.Text) == "" {
		return nil
	}
	if item.Phase == model.ItemPhaseFinal {
		return nil
	}
	item.Phase = model.ItemPhaseFinal
	return c.emit(item)
}

func (c *acpRuntime) emit(item model.Item) error {
	c.items[item.ID] = item
	if item.Kind == "reasoning" && strings.TrimSpace(item.Text) == "" {
		return nil
	}
	return c.sink.Item(item)
}

func acpToolStatus(status acp.ToolCallStatus) string {
	switch status {
	case acp.ToolCallStatusCompleted:
		return "completed"
	case acp.ToolCallStatusFailed:
		return "failed"
	default:
		return "running"
	}
}

func acpToolAction(kind acp.ToolKind) model.ToolAction {
	switch kind {
	case acp.ToolKindExecute:
		return model.ToolActionCommand
	case acp.ToolKindEdit, acp.ToolKindDelete, acp.ToolKindMove:
		return model.ToolActionEdit
	case acp.ToolKindRead:
		return model.ToolActionRead
	case acp.ToolKindSearch, acp.ToolKindFetch:
		return model.ToolActionSearch
	default:
		return ""
	}
}
