// Package app owns agent configuration, conversation identity and execution
// lifecycle. External runtimes retain their own reasoning and tool loops.
package app

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"lever/internal/analytics"
	"lever/internal/device"
	"lever/internal/footprint"
	"lever/internal/gitforge"
	"lever/internal/localstats"
	"lever/internal/model"
	"lever/internal/plugin"
	"lever/internal/plugin/builtin"
	"lever/internal/provider"
	p "lever/internal/remoteproto"
	"lever/internal/store"
	"lever/internal/terminal"
	"lever/internal/textgen"
	"lever/internal/workspace"
)

type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string { return e.Message }
func invalid(s string) error   { return &Error{400, s} }
func notFound(s string) error  { return &Error{404, s} }
func conflict(s string) error  { return &Error{409, s} }
func ID() string               { return uuid.NewString() }
func now() string              { return time.Now().UTC().Format(time.RFC3339Nano) }
func hash(v any) string        { s := sha256.Sum256([]byte(store.JSON(v))); return hex.EncodeToString(s[:]) }

type App struct {
	Version                  string // Packaged application version. Set at bootstrap.
	Store                    *store.Store
	Terminals                terminal.Manager
	browserLive              *browserLiveManager
	URL                      string
	ctx                      context.Context
	cancel                   context.CancelFunc
	mu                       sync.Mutex
	active                   map[string]*execution
	pendingForks             map[string]*pendingFork
	restarts                 []store.RestartRun
	closed                   bool
	wg                       sync.WaitGroup
	worktreeLocksMu          sync.Mutex
	worktreeLocks            map[string]*sync.Mutex
	removingCheckouts        map[string]struct{}
	trashQueueMu             sync.Mutex
	trashQueue               chan string
	trashClosed              bool
	scopeUsers               map[string]int
	initializing             map[string]bool // Physical checkouts leased for setup.
	skills                   *skillIndex
	skillIndexOnce           sync.Once
	catalogs                 map[catalogKey]*catalogEntry
	catalogWarmCooldown      map[catalogWarmKey]time.Time
	usages                   map[usageKey]*usageEntry
	usageVersions            map[string]string
	localStats               *localstats.Service
	setups                   map[string]*providerSetup
	cliInstalls              map[string]*providerCLIInstall
	cuaSetup                 *cuaDriverSetup
	cuaInstaller             *cuaInstallerConfig
	egoSetup                 *egoLiteSetupState
	egoInstaller             *egoInstallerConfig
	chromePreflight          *chromeDevToolsPreflightConfig
	agyLogin                 terminal.Key
	sharedSending            sync.Map
	notesMu                  sync.Mutex
	notesDir                 string
	memoryLocksMu            sync.Mutex
	memoryLocks              map[string]*sync.Mutex
	noteFiles                map[string]parsedNote
	pendingNoteIssues        map[string]struct{}
	noteSearchSynced         bool
	noteSearchSyncing        bool
	noteMutations            map[string]noteMutationRecord
	noteMutationOrder        []string
	taskAdapters             map[[2]string]plugin.TaskSourceAdapter
	eventAdapters            map[[2]string]plugin.EventSourceAdapter
	resourceAdapters         map[[2]string]plugin.ResourceSourceAdapter
	taskSyncWake             chan struct{}
	taskReminderWake         chan struct{}
	autoClearWake            chan struct{}
	keepAwakeWake            chan struct{}
	preventIdleSleep         func(context.Context) (func(), error)
	checkACPower             func(context.Context) (bool, bool)
	keepAwakeGrace           time.Duration
	keepAwakeRunGrace        time.Duration
	keepAwakeStatusMu        sync.RWMutex
	keepAwakeStatus          keepAwakeRuntimeStatus
	preRunActive             map[string]bool
	sessionNotifyKeys        map[string]map[string]time.Time
	taskSync                 *taskSourceSync
	eventPoll                *activeEventPoll
	automationStarted        bool
	feishu                   feishuChannel
	personal                 map[string]*personalWorker
	botChannels              *botChannelManager
	pluginPreviews           map[string]*packagePreview
	pluginSourceMu           sync.Mutex
	pluginSourceSyncMu       sync.Mutex
	pluginSourceSyncing      map[string]struct{}
	pluginSourceLastAttempt  map[string]time.Time
	viewActionSem            map[string]chan struct{}
	remoteCollab             RemoteCollaborator
	remoteTransfer           RemoteFileTransferer
	remoteDelegationWake     chan struct{}
	remoteDelegationNotify   chan struct{}
	remoteDelegationStarted  bool
	typingUntil              map[string]time.Time
	typingDeferSince         map[string]time.Time
	receiptTimers            map[string]*time.Timer
	questionTimers           map[string]*questionTimer
	autoRetryTimers          map[string]*autoRetryTimer
	scriptWaiters            map[string][]chan model.ScriptDecision
	delegationCoalesceWindow time.Duration
	presenceMu               sync.Mutex
	desktopActive            bool
	desktopSeenAt            time.Time
	screenLockCheckedAt      time.Time
	screenLocked             bool
	desktopOpenSessions      map[string]struct{}
	textGenClient            *textgen.Client
	textGenMu                sync.Mutex
	attachmentUploadMu       sync.Mutex
	attachmentUploads        map[string]*attachmentUploadState
	textGenModelCache        map[string]cachedTextGenModels
	textGenTitleSem          chan struct{}
	analytics                *analytics.Service
	footprints               *footprint.Ledger
	runAnalytics             map[string]runAnalyticsMeta
	cliGrantsMu              sync.Mutex
	cliSessionGrants         map[string]bool
	mcpGateway               *mcpGateway
	mcpOAuthMu               sync.Mutex
	mcpOAuthFlows            map[string]*pendingMCPOAuthFlow
	mcpOAuthRefreshLocks     map[string]*sync.Mutex
	mcpOAuthOpenBrowser      func(string) error
	mcpSessionMu             sync.Mutex
	mcpSessionTokens         map[string]string
	mcpElicitationGrants     map[string]map[string]bool
	visibilityHookMu         sync.RWMutex
	onVisibilityChanged      func()
	prWatchMu                sync.Mutex
	prWatchesStarted         bool
	prWatchWake              chan struct{}
	prPollActive             map[string]struct{}
	forgeClient              gitforge.Client
	comparisonCancels        sync.Map
	opRunner                 opCommandRunner
}

// SetVisibilityChangeHook registers a callback notified when an Agent's remote
// visibility (Archived or LocalOnly) changes so remote realtime streams and Hub
// policy frames can invalidate promptly.
func (a *App) SetVisibilityChangeHook(fn func()) {
	a.visibilityHookMu.Lock()
	a.onVisibilityChanged = fn
	a.visibilityHookMu.Unlock()
}

func (a *App) notifyVisibilityChanged() {
	a.visibilityHookMu.RLock()
	fn := a.onVisibilityChanged
	a.visibilityHookMu.RUnlock()
	if fn != nil {
		fn()
	}
}

// Open opens the application state directory and manages provider executions in-process.
func Open(dir string) (*App, error) {
	return OpenWithOptions(dir, store.OpenOptions{})
}

// OpenWithOptions opens the application state directory with store open options.
func OpenWithOptions(dir string, storeOpts store.OpenOptions) (*App, error) {
	s, err := store.OpenWithOptions(dir, storeOpts)
	if err != nil {
		return nil, err
	}
	_ = os.RemoveAll(filepath.Join(dir, "runtime-hosts"))
	ctx, cancel := context.WithCancel(context.Background())
	ctx = provider.WithStateDir(ctx, dir)
	a := &App{
		Store: s, ctx: ctx, cancel: cancel, active: map[string]*execution{}, pendingForks: map[string]*pendingFork{},
		skills:       newSkillIndex(),
		localStats:   localstats.NewService(s.ReadDB(), dir),
		footprints:   footprint.Open(dir),
		taskAdapters: builtin.TaskSourceAdapters(), taskSyncWake: make(chan struct{}, 1), taskReminderWake: make(chan struct{}, 1), autoClearWake: make(chan struct{}, 1),
		keepAwakeWake: make(chan struct{}, 1), preRunActive: map[string]bool{}, sessionNotifyKeys: map[string]map[string]time.Time{},
		eventAdapters: builtin.EventSourceAdapters(), resourceAdapters: map[[2]string]plugin.ResourceSourceAdapter{}, personal: make(map[string]*personalWorker), botChannels: newBotChannelManager(), pluginPreviews: make(map[string]*packagePreview), pluginSourceSyncing: make(map[string]struct{}), pluginSourceLastAttempt: make(map[string]time.Time), viewActionSem: make(map[string]chan struct{}),
		remoteDelegationWake:     make(chan struct{}, 1),
		typingUntil:              make(map[string]time.Time),
		typingDeferSince:         make(map[string]time.Time),
		receiptTimers:            make(map[string]*time.Timer),
		questionTimers:           make(map[string]*questionTimer),
		autoRetryTimers:          make(map[string]*autoRetryTimer),
		scriptWaiters:            make(map[string][]chan model.ScriptDecision),
		delegationCoalesceWindow: 1500 * time.Millisecond,
		textGenClient:            textgen.NewClient(nil),
		textGenModelCache:        make(map[string]cachedTextGenModels),
		textGenTitleSem:          make(chan struct{}, maxConcurrentTitleGens),
		worktreeLocks:            make(map[string]*sync.Mutex),
		removingCheckouts:        make(map[string]struct{}),
		trashQueue:               make(chan string, 64),
	}
	a.Terminals.SetDataDir(dir)
	if termCfg, err := terminalSettings(ctx, s.ReadDB()); err == nil {
		a.Terminals.SetDefaultShell(termCfg.Shell)
	}
	a.mcpGateway = newMCPGateway(a)
	a.browserLive = newBrowserLiveManager(a)
	a.registerBuiltinChannelAdapters()
	if err = migrateAgentPermissionPolicies(ctx, s); err != nil {
		cancel()
		s.Close()
		return nil, err
	}
	if err = a.migrateWorkingCopies(ctx); err != nil {
		cancel()
		s.Close()
		return nil, err
	}
	if err = a.initNotes(ctx); err != nil {
		cancel()
		s.Close()
		return nil, err
	}
	if err = a.initPlugins(ctx); err != nil {
		cancel()
		s.Close()
		return nil, err
	}
	if err = a.migrateLegacySecrets(ctx); err != nil {
		cancel()
		s.Close()
		return nil, err
	}
	if err = a.recoverPluginPackages(ctx); err != nil {
		cancel()
		s.Close()
		return nil, err
	}
	if dir != "" {
		ledgerDir := filepath.Join(dir, "tmp", "running-procs")
		if reaped := device.ReapOrphanProcesses(ctx, ledgerDir); reaped > 0 {
			slog.Info("stopped orphaned process groups from previous host run", "count", reaped)
		}
		device.ConfigureProcessLedger(ledgerDir)
	}
	if a.restarts, err = s.Recover(ctx); err != nil {
		cancel()
		s.Close()
		return nil, err
	}
	if a.feishu.bots, err = a.loadFeishuBots(ctx); err != nil {
		cancel()
		s.Close()
		return nil, err
	}
	if err = a.migrateNoteIssuesOnce(ctx); err != nil {
		slog.Warn("migrate historical note issues", "error", err)
	}
	if err = a.reconcileCompletedDelegationReceipts(ctx); err != nil {
		slog.Warn("reconcile completed delegation receipts", "error", err)
	}
	a.advanceReadyDependentRuns()
	a.wg.Add(7)
	go a.runTaskSourceSync()
	go a.runTaskReminders()
	go a.runSidebarAutoClear()
	go a.runSubscriptionUpdates()
	go a.runWorktreeTrashWorker()
	go func() {
		defer a.wg.Done()
		a.runPeriodicAskSecretSweep()
	}()
	go func() {
		defer a.wg.Done()
		_ = a.PruneUnusedAvatars(a.ctx, 24*time.Hour)
		a.cleanupTurnCaptureTemp()
		a.cleanupLegacyMCPTempFiles()
		a.SweepExpiredAskSecretFiles(a.ctx, askSecretFileTTL)
		a.sweepWorktreeTrash(a.ctx)
		a.pruneTurnDiffs(a.ctx)
		_ = a.PruneLegacyTurnRefsOnce(a.ctx)
		a.runPeriodicTurnDiffPrune()
	}()
	return a, nil
}

// Context is cancelled before the Host releases its database.
func (a *App) Context() context.Context { return a.ctx }

func (a *App) Close() error {
	a.Shutdown()
	return a.Store.Close()
}

// Shutdown stops managed work while leaving the database available to drain requests.
func (a *App) Shutdown() {
	a.mu.Lock()
	a.closed = true
	a.cancel()
	for _, pf := range a.pendingForks {
		pf.invalidate()
	}
	for id := range a.pluginPreviews {
		a.discardPluginPreviewLocked(id)
	}
	for id, timer := range a.receiptTimers {
		timer.Stop()
		delete(a.receiptTimers, id)
	}
	for id, entry := range a.questionTimers {
		if entry.timer != nil {
			entry.timer.Stop()
		}
		delete(a.questionTimers, id)
	}
	for id, entry := range a.autoRetryTimers {
		if entry.timer != nil {
			entry.timer.Stop()
		}
		delete(a.autoRetryTimers, id)
	}
	a.mu.Unlock()
	a.stopAllBotChannels()
	a.closeMCPOAuthFlows()
	a.mcpGateway.Close()
	a.revokeSessionMCPToken("")
	a.Terminals.Close()
	a.currentBrowserLiveManager().Close()
	a.cancelEgoLiteSetup()
	a.closeWorktreeTrashQueue()
	a.footprints.Close()
	a.wg.Wait()
	a.localStats.Close()
	a.DisableAnalytics()
	provider.CloseRuntimeSessions(a.Store.Dir)
}

func (a *App) cleanupLegacyMCPTempFiles() {
	if a == nil || a.Store == nil || a.Store.Dir == "" {
		return
	}
	_ = os.RemoveAll(filepath.Join(a.Store.Dir, "tmp", "mcp-configs"))
	if matches, err := filepath.Glob(filepath.Join(a.Store.Dir, "tmp", "pi-mcp-*")); err == nil {
		for _, m := range matches {
			_ = os.RemoveAll(m)
		}
	}
	if matches, err := filepath.Glob(filepath.Join(a.Store.Dir, "sessions", "*", "mcp-relay-*.json")); err == nil {
		for _, m := range matches {
			_ = os.Remove(m)
		}
	}
	if matches, err := filepath.Glob(filepath.Join(a.Store.Dir, "sessions", "*", ".pi-mcp-*")); err == nil {
		for _, m := range matches {
			_ = os.RemoveAll(m)
		}
	}
}

func (a *App) evictRuntimeSessions(filter provider.EvictFilter) {
	provider.EvictRuntimeSessions(a.Store.Dir, filter)
}

func (a *App) evictRuntimeSessionsAsync(filter provider.EvictFilter) {
	provider.EvictRuntimeSessionsAsync(a.Store.Dir, filter)
}

func (a *App) RunningCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.active)
}

// BeginIdleShutdown checks for active executions and closes admission together.
func (a *App) BeginIdleShutdown() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.active) != 0 {
		return false
	}
	a.closed = true
	return true
}

// BeginDesktopRestart closes admission only when no executions are active in
// this backend. Ordinary window closes still keep the backend available.
func (a *App) BeginDesktopRestart() bool {
	return a.BeginIdleShutdown()
}

func (a *App) Overview(ctx context.Context) (model.Overview, error) {
	return a.OverviewLazy(ctx, false)
}

func (a *App) OverviewLazy(ctx context.Context, lazyToolOutputs bool) (model.Overview, error) {
	o := model.Overview{DataDir: a.Store.Dir, DeviceID: a.Store.DeviceID, Platform: runtime.GOOS}
	o.HomeDir, _ = os.UserHomeDir()
	o.DeviceName, _ = os.Hostname()
	tx, err := a.Store.ReadDB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return o, err
	}
	defer tx.Rollback()
	o.Agents, err = store.List[model.Agent](ctx, tx, "SELECT data FROM agents ORDER BY json_extract(data,'$.createdAt')")
	if err != nil {
		return o, err
	}
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM providers WHERE COALESCE(json_extract(data,'$.enabled'),1)=1)").Scan(&o.HasProviders); err != nil {
		return o, err
	}
	o.Projects, err = store.List[model.Project](ctx, tx, "SELECT data FROM projects ORDER BY json_extract(data,'$.createdAt')")
	if err != nil {
		return o, err
	}
	o.Chats, err = store.List[model.Chat](ctx, tx, "SELECT "+store.ChatDisplayData+" FROM chats ORDER BY json_extract(data,'$.updatedAt') DESC")
	if err != nil {
		return o, err
	}
	o.Conversations, err = store.List[model.Conversation](ctx, tx, store.ConversationQuery+" WHERE s.activity IS NOT NULL")
	if err != nil {
		return o, err
	}
	if protected, pErr := ProtectedAttentionSessionsTx(ctx, tx); pErr == nil {
		ApplyProtectedAttention(o.Conversations, protected)
	} else {
		return o, pErr
	}
	if err := store.ApplyConversationSyncSeqTx(ctx, tx, o.Conversations); err != nil {
		return o, err
	}
	o.Runs, err = store.List[model.Run](ctx, tx, `SELECT data FROM (
SELECT r.sequence AS seq, `+store.RunWithOverviewFields+` AS data FROM runs r
LEFT JOIN channel_deliveries d ON d.run_id=r.id AND d.part='answer'
WHERE r.status IN ('starting','running','waiting_user','cancelling','unknown','queued')
UNION ALL
SELECT r.sequence AS seq, `+store.RunWithOverviewFields+` AS data FROM runs r
LEFT JOIN channel_deliveries d ON d.run_id=r.id AND d.part='answer'
WHERE r.status='paused' AND NOT EXISTS(
       SELECT 1 FROM sessions s WHERE s.id=r.session_id
         AND NOT (coalesce(json_extract(s.activity,'$.pinnedAt'),0) > 0)
         AND coalesce(json_extract(s.activity,'$.clearedSequence'),0) > 0
         AND coalesce(json_extract(s.activity,'$.clearedSequence'),0) >= coalesce(json_extract(s.activity,'$.unreadSequence'),0)
   )
) ORDER BY seq`)
	if err != nil {
		return o, err
	}
	if !lazyToolOutputs {
		if err := store.HydrateRunsToolOutputs(ctx, tx, o.Runs); err != nil {
			return o, err
		}
	}
	o.Requests, err = store.List[model.Request](ctx, tx, "SELECT data FROM requests WHERE status='pending'")
	if err != nil {
		return o, err
	}
	o.DelegationSettings, err = delegationSettings(ctx, tx)
	if err != nil {
		return o, err
	}
	o.PermissionSettings, err = permissionSettings(ctx, tx)
	if err != nil {
		return o, err
	}
	o.QuestionSettings, err = questionSettings(ctx, tx)
	if err != nil {
		return o, err
	}
	o.AutoRetrySettings, err = autoRetrySettings(ctx, tx)
	if err != nil {
		return o, err
	}
	o.GuardrailSettings, err = guardrailSettings(ctx, tx)
	if err != nil {
		return o, err
	}
	o.KeepAwakeSettings, err = keepAwakeSettings(ctx, tx)
	if err != nil {
		return o, err
	}
	o.KeepAwakeSettings = a.enrichKeepAwakeStatus(o.KeepAwakeSettings)
	o.ChangeActionSettings, err = changeActionSettings(ctx, tx)
	if err != nil {
		return o, err
	}
	o.LastSelection, err = lastRuntimeSelection(ctx, tx)
	if err != nil {
		return o, err
	}
	cursor, err := a.Store.CurrentCursorTx(ctx, tx)
	if err != nil {
		return o, err
	}
	o.Cursor = cursor.Sequence
	o.SyncCursor = &cursor
	return o, tx.Commit()
}

func (a *App) SaveAgent(ctx context.Context, agent model.Agent) (model.Agent, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.saveAgentLocked(ctx, agent, nil)
}

func normalizeModelTarget(ctx context.Context, q store.Queryer, target, previous *model.ModelTarget) (*model.ModelTarget, error) {
	if target == nil {
		return nil, nil
	}
	clean := model.ModelTarget{Provider: strings.TrimSpace(target.Provider), Model: strings.TrimSpace(target.Model)}
	if clean.Provider == "" || clean.Model == "" {
		return nil, invalid("Choose a connection and model")
	}
	if err := validateSelection(&model.Selection{Model: clean.Model}); err != nil {
		return nil, err
	}
	// An offline connection shouldn't block unrelated Profile edits.
	if previous == nil || clean != *previous {
		if _, err := configuredProvider(ctx, q, clean.Provider); err != nil {
			return nil, err
		}
	}
	return &clean, nil
}

func (a *App) saveAgentLocked(ctx context.Context, agent model.Agent, afterSave func(*sql.Tx, model.Agent) error) (model.Agent, error) {
	agent.NodeID = ""
	agent.Name = strings.TrimSpace(agent.Name)
	if agent.Name == "" || len(agent.Name) > 100 {
		return agent, invalid("Agent name is required (up to 100 characters)")
	}
	creating := agent.ID == ""
	if creating {
		agent.ID = ID()
		agent.CreatedAt = now()
		if agent.Avatar == nil {
			agent.Avatar = &model.Avatar{Kind: "emoji", Value: model.DefaultAvatarEmoji}
		}
		if agent.Avatar.Color == "" && avatarUsesColor(agent.Avatar.Kind) {
			agent.Avatar.Color = model.DefaultAvatarColor
		}
	}
	if avatar := agent.Avatar; avatar != nil {
		avatar.Value = strings.TrimSpace(avatar.Value)
		switch avatar.Kind {
		case "monogram":
			if len([]rune(avatar.Value)) > 2 {
				return agent, invalid("Monogram must contain at most two characters")
			}
			avatar.Source = nil
		case "lucide", "emoji":
			if avatar.Value == "" || len(avatar.Value) > 128 {
				return agent, invalid("Select a valid avatar")
			}
			avatar.Source = nil
		case "preset":
			if avatar.Value != model.StarterAvatarPreset {
				return agent, invalid("Select a valid avatar")
			}
			avatar.Color = ""
			avatar.Source = nil
		case "image":
			if !isAvatarImageID(avatar.Value) {
				return agent, invalid("Select a valid avatar")
			}
			avatar.Color = ""
			if err := validateAvatarSource(avatar.Source); err != nil {
				return agent, err
			}
		default:
			return agent, invalid("Select a valid avatar")
		}
		if !isValidAvatarColor(avatar.Color) {
			return agent, invalid("Select a valid avatar color")
		}
	}
	p := &agent.Profile
	if !p.DelegationPolicy.Valid() {
		return agent, invalid("Invalid delegation policy")
	}
	if !p.DelegationWaitMode.Valid() {
		return agent, invalid("Invalid delegation wait mode")
	}
	if p.MaxDelegationDepth < 0 || p.MaxDelegationDepth > model.MaxDelegationHops {
		return agent, invalid("Max delegation depth must be between 1 and 3")
	}
	p.Description = strings.TrimSpace(p.Description)
	if len([]rune(p.Description)) > 240 {
		return agent, invalid("Agent description must be at most 240 characters")
	}
	p.Provider = strings.TrimSpace(p.Provider)
	p.Model = strings.TrimSpace(p.Model)
	p.Effort = strings.TrimSpace(p.Effort)
	p.Speed = strings.TrimSpace(p.Speed)
	if _, ok := model.NormalizeSpeed(p.Speed); !ok {
		return agent, invalid("Unsupported speed mode")
	}
	p.SyncSpeed()
	policy, knownPolicy := model.ParseAgentPermissionPolicy(string(p.Permission))
	if !knownPolicy {
		return agent, invalid("Choose a valid Agent permission policy")
	}
	p.Permission = policy
	if creating && p.Provider == "" {
		defSel, err := defaultRuntimeSelectionForNewAgent(ctx, a.Store.DB)
		if err != nil {
			return agent, err
		}
		p.Provider = defSel.Provider
		if p.Model == "" {
			p.Model = defSel.Model
		}
		if p.Effort == "" {
			p.Effort = defSel.Effort
		}
		if p.EffectiveSpeed() == model.SpeedStandard {
			p.Fast = defSel.Fast
			p.Speed = defSel.Speed
			p.SyncSpeed()
		}
	}
	config, err := store.Get[model.Provider](ctx, a.Store.DB, "SELECT data FROM providers WHERE id=?", p.Provider)
	if err != nil {
		return agent, err
	}
	if _, err := provider.ResolveSelectionWithDefault(model.Selection{Provider: p.Provider, Model: p.Model, Effort: p.Effort, Fast: p.Fast, Speed: p.Speed}, model.Selection{}, config, ""); err != nil {
		return agent, invalid(err.Error())
	}
	_, available, err := runtimeProvider(ctx, a.Store.DB, config)
	if err != nil {
		return agent, err
	}
	if creating && !available {
		return agent, invalid("Runtime is disabled")
	}
	p.DisabledSkills, err = normalizeDisabledSkills(p.DisabledSkills)
	if err != nil {
		return agent, err
	}
	p.MCPServers, err = normalizeProfileMCPServers(p.MCPServers)
	if err != nil {
		return agent, err
	}
	if len(p.Skills) > 0 && !provider.ConfiguredCapabilities(config).Skills {
		return agent, invalid("This runtime does not support Agent skill directories")
	}
	if p.ProjectID != "" {
		project, err := store.Get[model.Project](ctx, a.Store.DB, "SELECT data FROM projects WHERE id=?", p.ProjectID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return agent, invalid("Selected project does not exist")
			}
			return agent, err
		}
		p.Scope = cloneScope(project.Scope)
		p.WorktreeSetup = cloneSetup(project.WorktreeSetup)
		p.WorktreeSyncLocalEnv = cloneBoolPtr(project.WorktreeSyncLocalEnv)
		p.ChangeActions = cloneChangeActions(project.ChangeActions)
	} else {
		var existing []model.Root
		if !creating {
			current, err := store.Get[model.Agent](ctx, a.Store.DB, "SELECT data FROM agents WHERE id=?", agent.ID)
			if err != nil {
				return agent, err
			}
			existing = current.Profile.Roots
		}
		if err := a.normalizeScopeAndSetup(&p.Scope, p.WorktreeSetup, existing); err != nil {
			return agent, err
		}
		normalizedActions, err := normalizeScopedChangeActions(p.ChangeActions)
		if err != nil {
			return agent, err
		}
		p.ChangeActions = normalizedActions
	}
	skills := map[string]bool{}
	for i, path := range p.Skills {
		canonical, err := workspace.Canonical(path)
		if err != nil {
			return agent, invalid(err.Error())
		}
		if _, err = os.Stat(filepath.Join(canonical, "SKILL.md")); err != nil {
			return agent, invalid("Each skill directory must contain SKILL.md")
		}
		name := filepath.Base(canonical)
		if skills[name] {
			return agent, invalid("Skill directory names must be unique")
		}
		skills[name] = true
		p.Skills[i] = canonical
	}
	var profileChanged bool
	var visibilityChanged bool
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		var old model.Agent
		var err error
		checkAvatarImage := agent.Avatar != nil && agent.Avatar.Kind == "image"
		if !creating {
			old, err = store.Get[model.Agent](ctx, tx, "SELECT data FROM agents WHERE id=?", agent.ID)
			if err != nil {
				return err
			}
			if agent.UpdatedAt != old.UpdatedAt {
				return conflict("Profile changed elsewhere. Reload before saving.")
			}
			visibilityChanged = old.Archived != agent.Archived || old.LocalOnly != agent.LocalOnly
			if !available && old.Profile.Provider != p.Provider {
				return invalid("Runtime is disabled")
			}
			if checkAvatarImage && old.Avatar != nil && old.Avatar.Kind == "image" && old.Avatar.Value == agent.Avatar.Value {
				checkAvatarImage = false
				if agent.Avatar.Source == nil && old.Avatar.Source != nil {
					src := *old.Avatar.Source
					agent.Avatar.Source = &src
				}
			}
			agent.CreatedAt = old.CreatedAt
			if agent.Archived {
				var count int
				if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM runs WHERE agent_id=? AND status IN ('starting','running','waiting_user','cancelling','unknown')", agent.ID).Scan(&count); err != nil {
					return err
				}
				if count > 0 {
					return conflict("Stop or resolve active executions before archiving")
				}
			} else if old.Archived {
				// Let the scheduler revalidate only this restored agent's outstanding deliveries.
				if _, err := tx.ExecContext(ctx, "UPDATE automation_event_deliveries SET error='' WHERE agent_id=? AND error<>''", agent.ID); err != nil {
					return err
				}
			}
		}
		p.BackgroundTopicModel, err = normalizeModelTarget(ctx, tx, p.BackgroundTopicModel, old.Profile.BackgroundTopicModel)
		if err != nil {
			return err
		}
		p.SubagentModel, err = normalizeModelTarget(ctx, tx, p.SubagentModel, old.Profile.SubagentModel)
		if err != nil {
			return err
		}
		profileChanged = !creating && (store.JSON(old.Profile) != store.JSON(agent.Profile) || old.Archived != agent.Archived)
		if checkAvatarImage && !a.hasAvatarImage(agent.Avatar.Value) {
			return invalid("Select a valid avatar")
		}
		seen := map[[2]string]bool{}
		for i := range p.Delegations {
			rule := &p.Delegations[i]
			rule.DeviceID = strings.TrimSpace(rule.DeviceID)
			rule.AgentID = strings.TrimSpace(rule.AgentID)
			key := [2]string{rule.DeviceID, rule.AgentID}
			if rule.AgentID == "" || len(rule.AgentID) > 128 || len(rule.DeviceID) > 128 || seen[key] {
				return invalid("Delegation targets must be distinct other agents")
			}
			if rule.DeviceID == "" {
				if rule.AgentID == agent.ID {
					return invalid("Delegation targets must be distinct other agents")
				}
				target, err := store.Get[model.Agent](ctx, tx, "SELECT data FROM agents WHERE id=?", rule.AgentID)
				if err != nil {
					return invalid("Delegation target does not exist")
				}
				if target.Archived {
					return invalid("Delegation target is archived")
				}
			}
			seen[key] = true
		}
		agent.UpdatedAt = now()
		if len(p.Skills) > 0 {
			if _, err := tx.ExecContext(ctx, "DELETE FROM removed_skill_directories WHERE path IN (SELECT value FROM json_each(?))", store.JSON(p.Skills)); err != nil {
				return err
			}
		}
		_, err = tx.Exec("INSERT INTO agents(id,data) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET data=excluded.data", agent.ID, store.JSON(agent))
		if err != nil {
			return err
		}
		if err := store.Event(tx, model.Event{Type: "agents"}); err != nil {
			return err
		}
		if visibilityChanged {
			if err := store.Event(tx, model.Event{Type: "peer-visibility"}); err != nil {
				return err
			}
		}
		if afterSave != nil {
			return afterSave(tx, agent)
		}
		return nil
	})
	if err == nil {
		if profileChanged {
			a.evictRuntimeSessionsAsync(provider.EvictFilter{AgentID: agent.ID})
		}
		if visibilityChanged {
			a.notifyVisibilityChanged()
		}
		if creating {
			a.analytics.ActionCompleted(analytics.ActionAgentCreated)
		}
	}
	return agent, err
}

func (a *App) CreateChat(ctx context.Context, agentID, title string) (model.Chat, error) {
	title = strings.TrimSpace(title)
	chat := model.Chat{ID: ID(), AgentID: agentID, Title: title, Source: "user", CreatedAt: now(), UpdatedAt: now()}
	if chat.Title == "" {
		chat.Title = "New chat"
	}
	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		agent, err := store.Get[model.Agent](ctx, tx, "SELECT data FROM agents WHERE id=?", agentID)
		if err != nil {
			return err
		}
		if agent.Archived {
			return conflict("Agent is archived")
		}
		// An empty owner reserves an explicit name, including the literal "New chat".
		if _, err = tx.Exec("INSERT INTO chats(id,agent_id,data,title_run_id) VALUES(?,?,?,CASE WHEN ?<>'' THEN '' END)", chat.ID, agentID, store.JSON(chat), title); err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "chats", ChatID: chat.ID})
	})
	chat.TitleIsCustom = title != ""
	return chat, err
}

func (a *App) RenameConversation(ctx context.Context, chatID, topicID, title string) error {
	title = strings.TrimSpace(title)
	if title == "" || utf8.RuneCountInString(title) > 120 || strings.ContainsAny(title, "\r\n\x00") {
		return invalid("Choose a single-line title of up to 120 characters")
	}
	return a.Store.Write(ctx, func(tx *sql.Tx) error {
		// Release the generator's ownership in the same write as the new title.
		// An edit or a delayed naming response can then only change its own placeholders.
		var result sql.Result
		var err error
		eventSessionID := topicID
		if topicID == "" {
			result, err = tx.Exec("UPDATE chats SET data=json_set(data,'$.title',?),title_run_id='' WHERE id=?", title, chatID)
			if err != nil {
				return err
			}
			if n, err := result.RowsAffected(); err != nil {
				return err
			} else if n == 0 {
				return sql.ErrNoRows
			}
			var mainID string
			if err := tx.QueryRow("SELECT id FROM sessions WHERE chat_id=? AND kind='main' LIMIT 1", chatID).Scan(&mainID); err == nil && mainID != "" {
				if _, err := tx.Exec(`UPDATE sessions SET data=json_set(data,'$.title',?),activity=CASE WHEN activity IS NOT NULL THEN json_set(activity,'$.title',?) ELSE NULL END,title_run_id=''
WHERE id=? AND chat_id=?`, title, title, mainID, chatID); err != nil {
					return err
				}
				eventSessionID = mainID
			} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		} else {
			var kind string
			if err := tx.QueryRow("SELECT kind FROM sessions WHERE id=? AND chat_id=?", topicID, chatID).Scan(&kind); err != nil {
				return err
			}
			if kind == "main" {
				result, err = tx.Exec("UPDATE chats SET data=json_set(data,'$.title',?),title_run_id='' WHERE id=?", title, chatID)
				if err != nil {
					return err
				}
				if n, err := result.RowsAffected(); err != nil {
					return err
				} else if n == 0 {
					return sql.ErrNoRows
				}
				if _, err := tx.Exec(`UPDATE sessions SET data=json_set(data,'$.title',?),activity=CASE WHEN activity IS NOT NULL THEN json_set(activity,'$.title',?) ELSE NULL END,title_run_id=''
WHERE id=? AND chat_id=?`, title, title, topicID, chatID); err != nil {
					return err
				}
			} else {
				result, err = tx.Exec(`UPDATE sessions SET data=json_set(data,'$.title',?),activity=CASE WHEN activity IS NOT NULL THEN json_set(activity,'$.title',?) ELSE NULL END,title_run_id=''
WHERE id=? AND chat_id=? AND kind='topic'`, title, title, topicID, chatID)
				if err != nil {
					return err
				}
				if n, err := result.RowsAffected(); err != nil {
					return err
				} else if n == 0 {
					return sql.ErrNoRows
				}
			}
		}
		return store.Event(tx, model.Event{Type: "conversation-title", ChatID: chatID, SessionID: eventSessionID})
	})
}

func (a *App) MarkSessionsRead(ctx context.Context, items []model.ReadMark) error {
	if len(items) == 0 {
		return nil
	}
	if len(items) > 500 {
		return invalid("Too many read cursors in one request")
	}
	return a.Store.Write(ctx, func(tx *sql.Tx) error {
		keep, err := keepReadReportsTx(ctx, tx)
		if err != nil {
			return err
		}
		readAt := time.Now().UnixMilli()
		for _, item := range items {
			if item.Unread {
				if err := markManualUnreadTx(ctx, tx, item.SessionID); err != nil {
					return err
				}
				continue
			}
			if err := markReadTx(ctx, tx, item.SessionID, model.ReadRange{Through: item.Sequence}, keep); err != nil {
				return err
			}
			if err := acknowledgeParentReceiptsForReadSessionTx(ctx, tx, item.SessionID, item.Sequence, readAt); err != nil {
				return err
			}
		}
		return nil
	})
}

const maxClearMarks = 500

// MarkSessionsCleared synchronizes cleared/restored session cursors between
// Desktop and paired mobile controllers. Sequence > 0 clears through at least
// that sequence (floor 1 so idle unreadSequence=0 sessions remain distinguishable)
// and atomically advances readSequence so cleared sessions cannot resurface as
// unread. Sequence <= 0 restores the session back to active.
func (a *App) MarkSessionsCleared(ctx context.Context, items []model.ClearMark) error {
	_, err := a.MarkSessionsClearedDetailed(ctx, items)
	return err
}

// MarkSessionsClearedDetailed executes MarkSessionsCleared and reports which
// sessions were applied vs. rejected (and why).
func (a *App) MarkSessionsClearedDetailed(ctx context.Context, items []model.ClearMark) (model.ClearSessionsResult, error) {
	return a.markSessionsCleared(ctx, items, false)
}

func (a *App) markSessionsCleared(ctx context.Context, items []model.ClearMark, automatic bool) (model.ClearSessionsResult, error) {
	var result model.ClearSessionsResult
	if len(items) == 0 {
		return result, nil
	}
	if len(items) > maxClearMarks {
		return result, invalid("Too many cleared cursors in one request")
	}
	var finishedPaused []model.Run
	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		keepReports, err := keepReadReportsTx(ctx, tx)
		if err != nil {
			return err
		}
		var protected map[string]bool
		if automatic {
			protected, err = autoClearProtectedTx(ctx, tx)
			if err != nil {
				return err
			}
			attentionProtected, err := ProtectedAttentionSessionsTx(ctx, tx)
			if err != nil {
				return err
			}
			for id := range attentionProtected {
				protected[id] = true
			}
			for id := range a.DesktopOpenSessionsSnapshot() {
				protected[id] = true
			}
		}
		batchTime := time.Now().UnixMilli()
		for _, item := range items {
			if item.SessionID == "" || protected[item.SessionID] {
				continue
			}
			applied, reason, err := clearSessionTx(ctx, tx, item, keepReports, batchTime, &finishedPaused)
			if err != nil {
				return err
			}
			if applied {
				result.Applied = append(result.Applied, item.SessionID)
			} else if reason != "" {
				result.Rejected = append(result.Rejected, model.ClearRejection{
					SessionID: item.SessionID,
					Reason:    reason,
				})
			}
		}
		return nil
	})
	if err == nil && len(finishedPaused) > 0 {
		a.mu.Lock()
		for _, pr := range finishedPaused {
			a.onRunTerminatedLocked(pr, runTerminationOptions{})
		}
		a.mu.Unlock()
	}
	return result, err
}

func clearSessionTx(ctx context.Context, tx *sql.Tx, item model.ClearMark, keepReports bool, batchTime int64, finishedPaused *[]model.Run) (applied bool, rejectReason string, err error) {
	if item.SessionID == "" {
		return false, "not_found", nil
	}
	if item.Sequence <= 0 {
		var chatID string
		err := tx.QueryRowContext(ctx, `UPDATE sessions
SET activity=json_remove(activity,'$.clearedSequence','$.clearedAt')
WHERE id=?1 AND activity IS NOT NULL AND json_extract(activity,'$.clearedSequence') IS NOT NULL
RETURNING chat_id`, item.SessionID).Scan(&chatID)
		if errors.Is(err, sql.ErrNoRows) {
			return true, "", nil
		}
		if err != nil {
			return false, "", err
		}
		if err = store.Event(tx, model.Event{
			Type:      "conversation-cleared",
			ChatID:    chatID,
			SessionID: item.SessionID,
		}); err != nil {
			return false, "", err
		}
		if err = emitSessionLinkedWorkEventsTx(ctx, tx, item.SessionID, false); err != nil {
			return false, "", err
		}
		return true, "", nil
	}

	// Verify session exists with activity and inspect current sidebar state.
	var unreadSeq, pinnedAt, manualUnreadSeq int64
	err = tx.QueryRowContext(ctx, `SELECT
  COALESCE(json_extract(activity,'$.unreadSequence'),0),
  COALESCE(json_extract(activity,'$.pinnedAt'),0),
  COALESCE(json_extract(activity,'$.manualUnreadSequence'),0)
FROM sessions WHERE id=?1 AND activity IS NOT NULL`, item.SessionID).Scan(&unreadSeq, &pinnedAt, &manualUnreadSeq)
	if errors.Is(err, sql.ErrNoRows) {
		return false, "not_found", nil
	}
	if err != nil {
		return false, "", err
	}

	// An offline clear only covers the activity visible when it was issued.
	// Reject it before acknowledging a newer reply or stopping a paused run.
	if unreadSeq > item.Sequence {
		return false, "new_activity", nil
	}

	// Check deterministic blocking reasons so clients can explain rejections
	// instead of silently retrying forever.
	var hasActiveRun bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
  SELECT 1 FROM runs r
  WHERE r.session_id=?1
    AND coalesce(json_extract(r.data,'$.superseded'),0)=0
    AND r.status IN ('starting','running','waiting_user','cancelling','unknown','queued')
)`, item.SessionID).Scan(&hasActiveRun); err != nil {
		return false, "", err
	}
	if hasActiveRun {
		return false, "active_run", nil
	}

	var hasPendingReq bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
  SELECT 1 FROM requests q JOIN runs r ON r.id=q.run_id
  WHERE r.session_id=?1 AND q.status='pending'
)`, item.SessionID).Scan(&hasPendingReq); err != nil {
		return false, "", err
	}
	if hasPendingReq {
		return false, "pending_request", nil
	}

	if pinnedAt > 0 {
		return false, "pinned", nil
	}
	if !item.MarkRead && manualUnreadSeq > 0 && manualUnreadSeq >= unreadSeq {
		return false, "manual_unread", nil
	}

	// Atomically advance readSequence (and remove manualUnreadSequence when
	// item.MarkRead is requested) in the same transaction so a cleared session
	// can never be left with readSequence < unreadSequence and resurface.
	if unreadSeq > 0 || (item.MarkRead && manualUnreadSeq > 0) {
		targetRead := max(item.Sequence, unreadSeq, 1)
		if err := markReadWithOptionsTx(ctx, tx, item.SessionID, model.ReadRange{After: 0, Through: targetRead}, keepReports, readMarkOptions{
			readAt:               batchTime,
			preserveManualUnread: !item.MarkRead,
		}); err != nil {
			return false, "", err
		}
		if unreadSeq > 0 {
			if err := acknowledgeParentReceiptsForReadSessionTx(ctx, tx, item.SessionID, targetRead, batchTime); err != nil {
				return false, "", err
			}
		}
	}

	var chatID string
	var clearedSeq, clearedAt int64
	sessionChanged := false
	err = tx.QueryRowContext(ctx, `UPDATE sessions
SET activity=json_set(activity,'$.clearedSequence',max(?1,COALESCE(json_extract(activity,'$.unreadSequence'),0),1),'$.clearedAt',?3)
WHERE id=?2 AND activity IS NOT NULL
  AND COALESCE(json_extract(activity,'$.clearedSequence'),0) < max(?1,COALESCE(json_extract(activity,'$.unreadSequence'),0),1)
RETURNING chat_id, json_extract(activity,'$.clearedSequence'), json_extract(activity,'$.clearedAt')`,
		item.Sequence, item.SessionID, batchTime).Scan(&chatID, &clearedSeq, &clearedAt)
	if err == nil {
		sessionChanged = true
	} else if !errors.Is(err, sql.ErrNoRows) {
		return false, "", err
	}
	// Clearing a paused session stops any paused run so it becomes stopped & cleared
	// rather than remaining paused and uncleared.
	pausedRuns, perr := store.List[model.Run](ctx, tx, "SELECT data FROM runs WHERE session_id=? AND status='paused'", item.SessionID)
	if perr != nil {
		return false, "", perr
	}
	for _, pr := range pausedRuns {
		finished, ferr := finishPausedRunForTermination(tx, pr)
		if ferr != nil {
			return false, "", ferr
		}
		*finishedPaused = append(*finishedPaused, finished)
		sessionChanged = true
	}
	// Clear stale queuePaused flag if no queued runs remain on this cleared session.
	if qres, qerr := tx.ExecContext(ctx, `UPDATE sessions SET data=json_set(data,'$.queuePaused',json('false'))
WHERE id=?1 AND json_extract(data,'$.queuePaused')=1
  AND NOT EXISTS(SELECT 1 FROM runs WHERE session_id=?1 AND status='queued')`, item.SessionID); qerr == nil {
		if n, _ := qres.RowsAffected(); n > 0 {
			sessionChanged = true
		}
	}
	if !sessionChanged {
		return true, "", nil
	}
	if chatID == "" {
		if err := tx.QueryRowContext(ctx, "SELECT chat_id, COALESCE(json_extract(activity,'$.clearedSequence'),0), COALESCE(json_extract(activity,'$.clearedAt'),0) FROM sessions WHERE id=?", item.SessionID).Scan(&chatID, &clearedSeq, &clearedAt); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return true, "", nil
			}
			return false, "", err
		}
	}
	if err = store.Event(tx, model.Event{
		Type:            "conversation-cleared",
		ChatID:          chatID,
		SessionID:       item.SessionID,
		ClearedSequence: clearedSeq,
		ClearedAt:       clearedAt,
	}); err != nil {
		return false, "", err
	}
	if err = emitSessionLinkedWorkEventsTx(ctx, tx, item.SessionID, false); err != nil {
		return false, "", err
	}
	return true, "", nil
}

// MarkSessionsPinned synchronizes pinned/unpinned session timestamps between
// Desktop and paired mobile controllers. PinnedAt > 0 pins the session with that
// timestamp (descending order matches Desktop most-recently-pinned first);
// PinnedAt <= 0 unpins the session.
func (a *App) MarkSessionsPinned(ctx context.Context, items []model.PinMark) error {
	if len(items) == 0 {
		return nil
	}
	if len(items) > 500 {
		return invalid("Too many pin updates in one request")
	}
	return a.Store.Write(ctx, func(tx *sql.Tx) error {
		for _, item := range items {
			if err := pinSessionTx(ctx, tx, item); err != nil {
				return err
			}
		}
		return nil
	})
}

func pinSessionTx(ctx context.Context, tx *sql.Tx, item model.PinMark) error {
	if item.SessionID == "" {
		return nil
	}
	var chatID string
	var err error
	if item.PinnedAt <= 0 {
		err = tx.QueryRowContext(ctx, `UPDATE sessions
SET activity=json_remove(activity,'$.pinnedAt')
WHERE id=?1 AND activity IS NOT NULL AND json_extract(activity,'$.pinnedAt') IS NOT NULL
RETURNING chat_id`, item.SessionID).Scan(&chatID)
	} else {
		err = tx.QueryRowContext(ctx, `UPDATE sessions
SET activity=json_set(activity,'$.pinnedAt',?1)
WHERE id=?2 AND activity IS NOT NULL
  AND COALESCE(json_extract(activity,'$.pinnedAt'),0) <> ?1
RETURNING chat_id`, item.PinnedAt, item.SessionID).Scan(&chatID)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return store.Event(tx, model.Event{
		Type:      "conversation-pinned",
		ChatID:    chatID,
		SessionID: item.SessionID,
	})
}

func (a *App) Send(ctx context.Context, input model.SendInput) (model.Run, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sendLocked(ctx, input, sendOrigin{})
}

// Uploaded files get a fresh storage ID on each attempt. Bind idempotency to
// the ordered file names and content hashes, keeping ordinary send semantics.
type CLIUpload struct {
	Name   string
	SHA256 [32]byte
}

func (a *App) SendCLI(ctx context.Context, input model.SendInput, uploads []CLIUpload) (model.Run, error) {
	if len(uploads) > len(input.AttachmentIDs) {
		return model.Run{}, invalid("Invalid upload count")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sendLocked(ctx, input, sendOrigin{cliUploads: uploads})
}

type batchTaskBinding struct {
	issueID string
	record  model.TaskRecord
	noteID  string
	version string
}

type batchTaskOrigin struct {
	sessionTitle string
	items        []batchTaskBinding
}

type sendOrigin struct {
	cliUploads             []CLIUpload // Metadata only. Does not change isZero or scheduling.
	remote                 *remoteOrigin
	remoteDelegation       *p.DelegationOrigin
	idleCompaction         bool
	parentRunID            string
	maxPermissionMode      string
	delegationDepth        int
	delegationMaxDepth     int
	delegationChain        []string
	delegationScope        *delegationWorkspace
	delegationSessionTitle string
	delegationQuiet        bool
	delegationQuietFailure bool
	autoWakeReceipt        bool
	localDelegation        bool
	topicWork              *topicWork
	delegationStart        *delegationStartConfig
	delegationRecord       *delegationRecordHook
	subagent               bool
	delegationWake         *delegationReceiptWake
	task                   *model.TaskDispatch
	taskRecord             model.TaskRecord
	batchTasks             *batchTaskOrigin
	retry                  *model.Run
	autoRetry              bool
	autoRetryCount         int
	channel                *channelInput
	feishu                 *feishuTurn
	personal               *personalTurn
	botChannel             *botChannelTurn
	automation             *automationFire
	triage                 *triageOrigin
	notificationAct        *notificationActHook
	disableWriteTools      bool
}

func (o sendOrigin) isZero() bool {
	return o.remote == nil &&
		o.remoteDelegation == nil &&
		!o.idleCompaction &&
		o.parentRunID == "" &&
		o.maxPermissionMode == "" &&
		o.delegationDepth == 0 &&
		o.delegationMaxDepth == 0 &&
		len(o.delegationChain) == 0 &&
		o.delegationScope == nil &&
		o.delegationSessionTitle == "" &&
		!o.delegationQuiet &&
		!o.delegationQuietFailure &&
		!o.autoWakeReceipt &&
		!o.localDelegation && !o.subagent && o.topicWork == nil &&
		o.delegationStart == nil && o.delegationRecord == nil &&
		o.delegationWake == nil &&
		o.task == nil &&
		o.taskRecord == "" &&
		o.batchTasks == nil &&
		o.retry == nil &&
		o.channel == nil &&
		o.feishu == nil &&
		o.personal == nil &&
		o.botChannel == nil &&
		o.automation == nil &&
		o.triage == nil &&
		o.notificationAct == nil &&
		!o.disableWriteTools
}

var errCommandConflict = conflict("commandId already belongs to a different message")

type taskCommand struct {
	TaskID string
	model.ExternalTaskDispatch
}

// sendLocked makes command acceptance, Chat/session creation and ordering atomic.
// Runtime I/O starts only after the durable acceptance transaction commits.
func (a *App) sendLocked(ctx context.Context, input model.SendInput, origin sendOrigin) (model.Run, error) {
	var run model.Run
	var session model.Session
	var launchProfile model.Profile
	var launchProvider model.Provider
	var finishedPaused *model.Run
	previousSessionID := ""
	fresh := false
	if a.closed {
		return run, conflict("Backend is shutting down")
	}
	if input.Delivery != "" && input.Delivery != "queue" && input.Delivery != "steer" {
		return run, invalid("delivery must be queue or steer")
	}
	afterRunIDs, err := normalizeAfterRunIDs(input.AfterRunIDs)
	if err != nil {
		return run, err
	}
	input.AfterRunIDs = afterRunIDs
	if len(afterRunIDs) > 0 && (input.Delivery == "steer" || input.SteerRunID != "") {
		return run, invalid("A message waiting on other tasks cannot steer the current turn")
	}
	if err := validateMessage(input.CommandID, input.Text, input.AttachmentIDs, input.References, input.Quote); err != nil {
		return run, err
	}
	if input.AgentID != "" && (input.ChatID != "" || input.SessionID != "" || input.EditRunID != "" || (input.Operation != "main" && input.Operation != "topic")) {
		return run, invalid("A new Chat must start with a main message or topic")
	}
	if input.ReplaceRunID != "" && (input.AgentID != "" || input.EditRunID != "" || input.WorkingCopyID != "" || input.Delivery != "" || len(afterRunIDs) > 0) {
		return run, invalid("An edited sent message must run in its original conversation")
	}
	if input.HandoffFromSessionID != "" && (input.Operation != "topic" || input.ChatID == "" || input.AgentID != "" || input.EditRunID != "" || input.ReplaceRunID != "") {
		return run, invalid("Context handoff can only start a new Topic in the current Chat")
	}
	if input.ReferenceSource && (input.EditRunID == "" || input.Operation != "topic") {
		return run, invalid("Referencing the source conversation requires moving a queued message into a new Topic")
	}
	if input.Quiet && (input.Operation != "topic" || input.EditRunID != "" || input.ReplaceRunID != "") {
		return run, invalid("Quiet execution is only supported when starting a new Topic")
	}
	if err := validateSelection(input.Selection); err != nil {
		return run, err
	}
	digest := hash(input)
	if len(origin.cliUploads) > 0 {
		stable := input
		stable.AttachmentIDs = stable.AttachmentIDs[:len(stable.AttachmentIDs)-len(origin.cliUploads)]
		digest = hash(struct {
			Input model.SendInput
			Files []CLIUpload
		}{stable, origin.cliUploads})
	} else if origin.topicWork != nil {
		digest = hash(struct {
			Input    model.SendInput
			AutoWake bool
		}{input, origin.topicWork.delegation.AutoWake})
	} else if origin.delegationRecord != nil && origin.delegationRecord.turn > 1 {
		digest = hash(struct {
			Input    model.SendInput
			AutoWake bool
		}{input, origin.delegationRecord.autoWake})
	} else if origin.remote != nil {
		digest = origin.remote.digest
	} else if origin.channel != nil {
		// Redelivery keeps its identity even when the channel's Agent changes.
		digest = hash(*origin.channel)
	} else if origin.retry != nil {
		if input.Selection != nil && input.Selection.Provider != "" && input.Selection.Provider != origin.retry.Selection.Provider {
			digest = hash("retry:" + origin.retry.ID + ":" + input.Selection.Provider)
		} else {
			digest = hash("retry:" + origin.retry.ID)
		}
	} else if origin.task != nil && origin.taskRecord != model.TaskRecordNote {
		// A retry has the same intent even if the source was synced again.
		digest = hash(taskCommand{origin.task.TaskID, model.ExternalTaskDispatch{
			CommandID: input.CommandID, AgentID: input.AgentID, WorkingCopyID: input.WorkingCopyID,
			Selection: origin.task.Selection, Note: origin.task.Note,
		}})
	} else if origin.task != nil {
		digest = hash(origin.task)
	} else if origin.triage != nil {
		digest = hash(origin.triage.commandKey)
	} else if origin.notificationAct != nil {
		digest = origin.notificationAct.digest
	}
	var taskFiles []model.Attachment
	var rememberRollback func()
	var rememberUnlock func()
	rememberCmdName, rememberCmdArg := provider.Command(input.Text, len(input.AttachmentIDs) != 0, len(input.References) != 0)
	isRemember := strings.EqualFold(rememberCmdName, "remember") &&
		input.Quote == nil &&
		input.EditRunID == "" &&
		input.ReplaceRunID == "" &&
		len(afterRunIDs) == 0 &&
		origin.retry == nil &&
		origin.automation == nil &&
		origin.triage == nil &&
		origin.task == nil &&
		origin.delegationWake == nil &&
		!origin.idleCompaction &&
		origin.parentRunID == "" &&
		origin.remoteDelegation == nil
	noteErr := a.validateNoteReferences(ctx, input.References)
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		existing, lookupErr := store.Get[model.Run](ctx, tx, `SELECT `+store.RunWithOverviewFields+` FROM runs r
LEFT JOIN channel_deliveries d ON d.run_id=r.id AND d.part='answer' WHERE r.command_id=?`, input.CommandID)
		if lookupErr == nil {
			var h string
			if err := tx.QueryRowContext(ctx, "SELECT input_hash FROM runs WHERE command_id=?", input.CommandID).Scan(&h); err != nil {
				return err
			}
			if h != digest {
				return errCommandConflict
			}
			run = existing
			return nil
		}
		if !errors.Is(lookupErr, sql.ErrNoRows) {
			return lookupErr
		}
		if noteErr != nil {
			return noteErr
		}
		if origin.retry != nil && origin.retry.Superseded {
			return conflict("This message has already been replaced")
		}
		var chat model.Chat
		var delivery taskDelivery
		var err error
		task := origin.task
		if task != nil {
			delivery, err = a.acceptTask(ctx, tx, origin.taskRecord, *task)
			if err != nil {
				return err
			}
		} else if origin.batchTasks != nil {
			for _, item := range origin.batchTasks.items {
				note, err := a.openTaskSource(ctx, tx, item.record, item.issueID, item.noteID)
				if err != nil {
					return err
				}
				if item.record == model.TaskRecordNote && note.ID != "" {
					if _, err := ensureNoteIssueTx(ctx, tx, note, item.issueID); err != nil {
						return err
					}
					if item.version != "" && note.Version != item.version {
						return conflict("The task note changed before dispatch")
					}
				}
				if err := prepareTaskHandoff(ctx, tx, item.issueID); err != nil {
					return err
				}
				if err := checkTaskNotClosed(ctx, tx, item.issueID); err != nil {
					return err
				}
				if _, err := clearTaskSnooze(ctx, tx, item.issueID); err != nil {
					return err
				}
			}
		}
		var destination taskDestination
		var personalDest personalDestination
		var feishuDest feishuDestination
		var botChannelDest botChannelDestination
		var delegationDest delegationDestination
		newChat := input.AgentID != ""
		remoteNewDelegation := origin.remoteDelegation != nil && newChat
		if origin.personal != nil {
			personalDest, err = origin.personal.resolve(ctx, tx, input.AgentID)
			chat = personalDest.chat
			input.Operation = personalDest.operation
			input.SessionID = personalDest.sessionID
			newChat = chat.ID == ""
		} else if origin.feishu != nil {
			feishuDest, err = origin.feishu.resolve(ctx, tx)
			chat = feishuDest.chat
			input.Operation = feishuDest.operation
			input.SessionID = feishuDest.sessionID
			newChat = chat.ID == ""
		} else if origin.botChannel != nil {
			botChannelDest, err = origin.botChannel.resolve(ctx, tx)
			chat = botChannelDest.chat
			input.Operation = botChannelDest.operation
			input.SessionID = botChannelDest.sessionID
			newChat = chat.ID == ""
		} else if origin.triage != nil {
			chat, err = resolveTriageChat(ctx, tx, input.AgentID)
			input.Operation = "topic"
			newChat = chat.ID == ""
		} else if task != nil {
			settings, settingsErr := taskDispatchSettings(ctx, tx)
			if settingsErr != nil {
				return settingsErr
			}
			destination, err = resolveTaskDestination(ctx, tx, settings.ChatMode, origin.taskRecord, *task, delivery)
			chat = destination.chat
			input.Operation = destination.operation
			newChat = chat.ID == ""
		} else if origin.batchTasks != nil {
			destination, err = resolveBatchTaskDestination(ctx, tx, input.AgentID)
			chat = destination.chat
			input.Operation = destination.operation
			newChat = chat.ID == ""
		} else if remoteNewDelegation {
			settings, settingsErr := delegationSettings(ctx, tx)
			if settingsErr != nil {
				return settingsErr
			}
			sender := &model.DelegationSender{
				DeviceID:   origin.remoteDelegation.DeviceID,
				DeviceName: origin.remoteDelegation.DeviceName,
				AgentID:    origin.remoteDelegation.AgentID,
				AgentName:  origin.remoteDelegation.AgentName,
			}
			delegationDest, err = resolveDelegationDestination(ctx, tx, settings.EffectiveChatMode(), input.AgentID, input.SharedScope, sender, input.Text)
			chat = delegationDest.chat
			input.Operation = delegationDest.operation
			origin.delegationSessionTitle = delegationDest.sessionTitle
			newChat = chat.ID == ""
		} else if origin.delegationStart != nil && newChat {
			delegationDest, err = origin.delegationStart.resolveChat(ctx, tx, input.AgentID, input.Text)
			chat = delegationDest.chat
			input.Operation = delegationDest.operation
			origin.delegationSessionTitle = delegationDest.sessionTitle
			newChat = chat.ID == ""
		} else if newChat && input.SharedScope == nil {
			chat, err = canonicalAgentMainChat(ctx, tx, input.AgentID)
			newChat = chat.ID == ""
		} else if !newChat {
			chat, err = store.Get[model.Chat](ctx, tx, "SELECT data FROM chats WHERE id=?", input.ChatID)
			if err == nil && origin.remoteDelegation != nil && input.SessionID != "" {
				var kind string
				if kindErr := tx.QueryRowContext(ctx, "SELECT kind FROM sessions WHERE id=? AND chat_id=?", input.SessionID, chat.ID).Scan(&kind); kindErr == nil && kind == "topic" {
					input.Operation = "reply"
				}
			}
		}
		if err != nil {
			return err
		}
		if newChat {
			// Every non-shared entry point (channels, automations, tasks, triage,
			// local/personal delegations) organizes as Topics under the Agent's
			// canonical direct user Chat. Only explicit SharedScope delegations keep
			// a dedicated delegation Chat for peer_chats visibility isolation.
			chat = model.Chat{ID: ID(), AgentID: input.AgentID, Title: "New chat", Source: "user", CreatedAt: now(), UpdatedAt: now()}
			if (origin.remoteDelegation != nil || origin.delegationStart != nil) && delegationDest.dedicatedChat {
				chat.Source = "delegation"
				chat.Title = delegationDest.chatTitle
				chat.DelegationGroup = delegationDest.group
				chat.DelegationSender = delegationDest.sender
				if origin.delegationStart != nil {
					chat.SharedScope = origin.delegationStart.sharedScope
				}
				if chat.Title == "" {
					chat.Title = delegationTaskTitle(input.Text)
				}
			}
		}
		if input.SharedScope != nil {
			if !newChat {
				if remoteNewDelegation && chat.SharedScope != nil && *chat.SharedScope == *input.SharedScope {
					// Reusing an existing delegation aggregate Chat in the same shared space.
				} else {
					return invalid("Sharing can only be selected when creating a Chat")
				}
			} else {
				if err := checkExposed(tx, *input.SharedScope, chat.AgentID); err != nil {
					return err
				}
				chat.SharedScope = input.SharedScope
			}
		}
		if origin.remote != nil {
			if err := origin.remote.authorize(tx, chat); err != nil {
				return err
			}
			if newChat && origin.remote.intent.TaskID != "" {
				chat.SharedTaskRef = &model.SharedTaskRef{SharedScope: origin.remote.scope, TaskID: origin.remote.intent.TaskID, DispatchID: origin.remote.intent.ID}
			}
		}
		sessionWatchSend := origin.automation != nil && origin.automation.plan.Destination.Mode == "session"
		if origin.channel == nil && origin.delegationWake == nil && !sessionWatchSend {
			if err := a.checkDesktopChat(ctx, tx, chat); err != nil {
				return err
			}
		}
		agent, err := store.Get[model.Agent](ctx, tx, "SELECT data FROM agents WHERE id=?", chat.AgentID)
		if err != nil {
			return err
		}
		if agent.Archived {
			return conflict("Agent is archived")
		}
		if remoteNewDelegation && !agent.Profile.CanAcceptDelegations() {
			return &Error{Status: 403, Message: "Agent does not accept delegated tasks"}
		}
		if newChat {
			if _, err = tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", chat.ID, agent.ID, store.JSON(chat)); err != nil {
				return err
			}
		}
		var editing model.Run
		if input.EditRunID != "" {
			editing, err = store.Get[model.Run](ctx, tx, "SELECT data FROM runs WHERE id=?", input.EditRunID)
			if err != nil {
				return err
			}
			if editing.ComparisonID != "" {
				return conflict("A comparison's original message cannot be edited in an individual Topic")
			}
			if editing.ChatID != chat.ID || editing.Status != "queued" {
				return conflict("The message has left the queue. Your draft has been kept.")
			}
		}
		var replaced model.Run
		if input.ReplaceRunID != "" {
			replaced, err = store.Get[model.Run](ctx, tx, "SELECT data FROM runs WHERE id=? AND chat_id=?", input.ReplaceRunID, chat.ID)
			if err != nil {
				return err
			}
			if replaced.Superseded {
				return conflict("This message has already been replaced")
			}
			if replaced.ComparisonID != "" {
				return conflict("A comparison's original message cannot be edited in an individual Topic")
			}
			if replaced.Status != "completed" && replaced.Status != "failed" && replaced.Status != "interrupted" && replaced.Status != "paused" {
				return conflict("Only sent messages from finished or paused turns can be edited")
			}
			if input.SessionID != "" && input.SessionID != replaced.SessionID {
				return invalid("An edited sent message must run in its original conversation")
			}
		}
		sourceRun := origin.retry
		if replaced.ID != "" {
			sourceRun = &replaced
		} else if editing.ID != "" {
			sourceRun = &editing
		}
		if sourceRun != nil {
			if err := requireLocalTurn(ctx, tx, sourceRun.ID, "Channel messages cannot be edited or rerun in Lever"); err != nil {
				return err
			}
		}
		var quote *model.MessageQuote
		if origin.notificationAct != nil && origin.notificationAct.quote != nil {
			quote = origin.notificationAct.quote
		} else if origin.retry != nil {
			quote = origin.retry.Quote
		} else if replaced.Quote != nil && input.Quote != nil && replaced.Quote.RunID == input.Quote.RunID && replaced.Quote.Role == input.Quote.Role {
			quote = replaced.Quote
		} else if editing.Quote != nil && input.Quote != nil && editing.Quote.RunID == input.Quote.RunID && editing.Quote.Role == input.Quote.Role {
			quote = editing.Quote
		} else {
			quote, err = resolveQuote(ctx, tx, input.Quote, origin.remote)
		}
		if err != nil {
			return err
		}
		if quote != nil && len(input.Text)+len(quote.Text) > 1<<20 {
			return invalid("Reply and quoted message must total at most 1 MiB")
		}
		create := false
		switch {
		case replaced.ID != "":
			session, err = store.Get[model.Session](ctx, tx, "SELECT data FROM sessions WHERE id=?", replaced.SessionID)
			if err != nil {
				return err
			}
			input.Operation = replaced.Operation
			if input.Operation == "" {
				input.Operation = "main"
				if session.Kind == "topic" {
					input.Operation = "reply"
				}
			}
		case origin.retry != nil:
			session, err = store.Get[model.Session](ctx, tx, "SELECT data FROM sessions WHERE id=?", origin.retry.SessionID)
			if err != nil {
				return err
			}
			later, err := hasLaterExecutedRun(ctx, tx, session.ID, origin.retry.Sequence)
			if err != nil {
				return err
			}
			if later {
				return conflict("Only the latest failed or stopped execution in this conversation can be retried")
			}
			input.Operation = origin.retry.Operation
			if input.Operation == "" {
				input.Operation = "main"
				if session.Kind == "topic" {
					input.Operation = "reply"
				}
			}
		case input.Operation == "main":
			session, err = store.Get[model.Session](ctx, tx, "SELECT data FROM sessions WHERE chat_id=? AND kind='main'", chat.ID)
			if errors.Is(err, sql.ErrNoRows) {
				create = true
			} else if err != nil {
				return err
			}
		case input.Operation == "topic":
			create = true
			if editing.Operation == "topic" {
				if input.ReferenceSource {
					return invalid("This queued message is already starting a Topic")
				}
				session, err = store.Get[model.Session](ctx, tx, "SELECT data FROM sessions WHERE id=?", editing.SessionID)
				if err != nil {
					return err
				}
				create = false
			}
		case input.Operation == "reply":
			session, err = store.Get[model.Session](ctx, tx, "SELECT data FROM sessions WHERE id=?", input.SessionID)
			if errors.Is(err, sql.ErrNoRows) && (origin.feishu != nil || origin.botChannel != nil) {
				err = nil
				input.Operation = "topic"
				input.SessionID = ""
				create = true
			} else if err != nil {
				return err
			} else if session.ChatID != chat.ID || (session.Kind != "topic" && session.Kind != "main") {
				return invalid("Reply must target a session in this Chat")
			} else if session.Kind == "main" {
				input.Operation = "main"
			}
		default:
			return invalid("operation must be main, topic or reply")
		}
		if !create && origin.channel == nil && origin.delegationWake == nil && !sessionWatchSend {
			if err := a.checkDesktopSession(ctx, tx, chat, session); err != nil {
				return err
			}
		}
		if create {
			kind := input.Operation
			session = model.Session{ID: ID(), ChatID: chat.ID, AgentID: agent.ID, Kind: kind, ParentRunID: origin.parentRunID, ProjectID: agent.Profile.ProjectID, Scope: agent.Profile.Scope, Selection: profileRuntimeSelection(agent.Profile), CreatedAt: now()}
			if origin.parentRunID != "" && origin.remoteDelegation == nil {
				session.Subagent = origin.subagent
				session.DelegationDepth = max(origin.delegationDepth, 1)
				session.DelegationMaxDepth = min(origin.delegationMaxDepth, model.MaxDelegationHops)
				session.DelegationChain = slices.Clone(origin.delegationChain)
			}
			if origin.delegationScope != nil {
				session.ProjectID = origin.delegationScope.projectID
				session.Scope = cloneScope(origin.delegationScope.scope)
				session.WorkingCopyID = origin.delegationScope.workingCopyID
				session.WorkingCopyName = origin.delegationScope.workingCopyName
			}
			if rd := origin.remoteDelegation; rd != nil {
				session.ParentRunID = "remote:" + rd.DeviceID + ":" + rd.RunID
				session.DelegationDepth = max(rd.Depth, 1)
				session.DelegationMaxDepth = min(rd.MaxDepth, model.MaxDelegationHops)
				session.DelegationChain = slices.Clone(rd.Chain)
				src := &model.RemoteDelegationSource{
					DeviceID:   rd.DeviceID,
					DeviceName: rd.DeviceName,
					AgentID:    rd.AgentID,
					AgentName:  rd.AgentName,
					ChatID:     rd.ChatID,
					SessionID:  rd.SessionID,
					RunID:      rd.RunID,
				}
				if origin.remote != nil {
					src.HubID = origin.remote.scope.HubID
					src.SpaceID = origin.remote.scope.SpaceID
				}
				session.DelegatedFrom = src
			}
			if kind == "topic" && origin.delegationSessionTitle != "" {
				session.Title = origin.delegationSessionTitle
			}
			if origin.remoteDelegation != nil || origin.delegationStart != nil {
				session.Source = "delegation"
				session.DelegationSender = delegationDest.sender
			}
			if origin.personal != nil {
				session.Source = "channel"
				session.Channel = origin.personal.channelOrigin()
				if kind == "topic" && personalDest.sessionTitle != "" {
					session.Title = personalDest.sessionTitle
				}
			} else if origin.feishu != nil {
				session.Source = "channel"
				session.Channel = origin.feishu.origin
				if kind == "topic" && feishuDest.sessionTitle != "" {
					session.Title = feishuDest.sessionTitle
				}
			} else if origin.botChannel != nil {
				session.Source = "channel"
				session.Channel = origin.botChannel.origin
				if kind == "topic" && botChannelDest.sessionTitle != "" {
					session.Title = botChannelDest.sessionTitle
				}
			} else if task != nil && kind == "topic" {
				if destination.source != "" {
					session.Source = destination.source
				} else {
					session.Source = "task"
				}
				session.Title, session.TaskID = task.Title, task.TaskID
			} else if origin.batchTasks != nil && kind == "topic" {
				session.Source = "works"
				session.Title = origin.batchTasks.sessionTitle
			} else if origin.automation != nil && kind == "topic" {
				session.Source = "automation"
				session.AutomationID = origin.automation.plan.ID
				session.Title = origin.automation.plan.Name
			} else if origin.triage != nil && kind == "topic" {
				session.Source = "triage"
				if origin.triage.sessionTitle != "" {
					session.Title = origin.triage.sessionTitle
				}
			}
			if editing.ID != "" && editing.SessionID != "" {
				sourceSession, err := store.Get[model.Session](ctx, tx, "SELECT data FROM sessions WHERE id=? AND chat_id=?", editing.SessionID, chat.ID)
				if err != nil {
					return err
				}
				session.ProjectID = sourceSession.ProjectID
				session.Scope = cloneScope(sourceSession.Scope)
				session.WorkingCopyID = sourceSession.WorkingCopyID
				session.WorkingCopyName = sourceSession.WorkingCopyName
				if sourceSession.Selection.Provider != "" {
					session.Selection = sourceSession.Selection
				}
			}
			if input.HandoffFromSessionID != "" {
				sourceSession, err := store.Get[model.Session](ctx, tx, "SELECT data FROM sessions WHERE id=? AND chat_id=?", input.HandoffFromSessionID, chat.ID)
				if errors.Is(err, sql.ErrNoRows) {
					return invalid("The source conversation was not found in this Chat")
				}
				if err != nil {
					return err
				}
				var upTo int64
				var upToRunID string
				err = tx.QueryRowContext(ctx, `SELECT id, position FROM runs
WHERE session_id=? AND position IS NOT NULL AND status NOT IN ('queued','steering','steered','cancelled','starting','running','waiting_user','cancelling')
ORDER BY position DESC LIMIT 1`, sourceSession.ID).Scan(&upToRunID, &upTo)
				if errors.Is(err, sql.ErrNoRows) {
					if sourceSession.SourceRunID == "" &&
						sourceSession.HandoffFrom == nil &&
						(sourceSession.Opening == nil || strings.TrimSpace(sourceSession.Opening.Brief) == "") {
						return conflict("This conversation has no history to carry into a new Topic yet")
					}
				} else if err != nil {
					return err
				}
				session.ProjectID = sourceSession.ProjectID
				session.Scope = cloneScope(sourceSession.Scope)
				session.WorkingCopyID = sourceSession.WorkingCopyID
				session.WorkingCopyName = sourceSession.WorkingCopyName
				if sourceSession.Selection.Provider != "" {
					session.Selection = sourceSession.Selection
				}
				turnCount, err := store.CountInheritedTurns(ctx, tx, sourceSession, upTo)
				if err != nil {
					return err
				}
				session.HandoffFrom = &model.SessionHandoff{
					SessionID:    sourceSession.ID,
					Kind:         sourceSession.Kind,
					UpToSequence: upTo,
					UpToRunID:    upToRunID,
					TurnCount:    turnCount,
				}
			}
		}
		if input.WorkingCopyID != "" {
			if !create || (origin.parentRunID != "" && origin.remoteDelegation == nil) || (!newChat && input.Operation != "topic" && input.Operation != "main" && origin.task == nil && origin.batchTasks == nil && origin.automation == nil) {
				return invalid("A directory group can only be selected for a new Chat, Topic or task")
			}
			copy, err := a.selectGroupForTarget(ctx, tx, agent, session.ProjectID, input.WorkingCopyID)
			if err != nil {
				return err
			}
			session.WorkingCopyID = copy.ID
			session.WorkingCopyName = copy.Name
			session.Scope = copy.Scope
		}
		// An explicit retry or replacement can establish a binding after an unbound stop.
		if origin.retry == nil && replaced.ID == "" && !create && session.NativeID == "" && input.EditRunID == "" {
			var status string
			if err := tx.QueryRowContext(ctx, "SELECT status FROM runs WHERE session_id=? AND position IS NOT NULL AND status NOT IN ('queued','cancelled','steering','steered') ORDER BY position DESC LIMIT 1", session.ID).Scan(&status); err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if status == "unknown" || status == "interrupted" {
				return conflict("This session stopped before its native identity was confirmed. Retry the stopped message or start a new Chat or topic.")
			}
		}
		if err := a.checkSessionScope(session); err != nil {
			return err
		}
		if (replaced.ID != "" || origin.retry != nil) && a.hasActiveSessionLocked(session.ID) {
			return conflict("This conversation still owns an execution")
		}
		var current *model.Run
		running, err := store.Get[model.Run](ctx, tx, "SELECT data FROM runs WHERE session_id=? AND status IN ('starting','running','waiting_user','cancelling','unknown')", session.ID)
		if err == nil {
			if input.EditRunID == "" && (input.Delivery == "" || running.Status == "unknown") {
				return conflict("This conversation already has an active or unresolved execution")
			}
			current = &running
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		selection := session.Selection
		if input.Selection != nil {
			selection = *input.Selection
		} else if replaced.ID != "" {
			selection = replaced.Selection
		}
		policy := model.AgentPermissionInherit
		if create || (selection.Provider != "" && selection.Provider != session.Selection.Provider) {
			policy = agent.Profile.Permission
		}
		selection, config, err := resolveSelection(ctx, tx, selection, session.Selection, policy, session.Scope, origin.maxPermissionMode)
		if err != nil {
			return err
		}
		if delivery.origin != nil && a.supportsMCP(session, config) {
			originRef, err := originConversationReference(ctx, tx, delivery.origin)
			if err != nil {
				return err
			}
			if originRef != nil && !slices.ContainsFunc(input.References, func(ref model.Reference) bool {
				return ref.Kind == originRef.Kind && ref.ID == originRef.ID
			}) {
				input.References = append(slices.Clone(input.References), *originRef)
			}
		}
		if input.ReferenceSource {
			sourceRef, err := conversationReference(ctx, tx, editing.SessionID)
			if err != nil {
				return err
			}
			if sourceRef != nil && !slices.ContainsFunc(input.References, func(ref model.Reference) bool {
				return ref.Kind == sourceRef.Kind && ref.ID == sourceRef.ID
			}) {
				if len(input.References) >= 32 {
					return invalid("A message can have up to 32 references")
				}
				input.References = append(slices.Clone(input.References), *sourceRef)
			}
		}
		retryComparison := origin.retry != nil && origin.retry.ComparisonID != ""
		if err := a.validateReferences(ctx, tx, input.References, session, agent, config); err != nil {
			return err
		}
		if hasSecretReferences(input.References) {
			if err := a.bindStagedSecretReferences(session.ID, input.References); err != nil {
				return err
			}
		}
		input.References, err = a.prepareSkillReferences(ctx, tx, input.References, agent.Profile, session.Scope, config, retryComparison)
		if err != nil {
			return err
		}
		disabledSkills := agent.Profile.DisabledSkills
		steering := !isRemember && current != nil && input.Delivery == "steer" && input.EditRunID == ""
		if input.SteerRunID != "" && (!steering || input.SteerRunID != current.ID) {
			return conflict("The target turn has ended. Queue this message or choose another turn.")
		}
		if steering {
			active := a.active[current.ID]
			if err := active.checkSteer(ctx, tx, *current, selection, input.References); err != nil {
				return err
			}
			disabledSkills = active.profile.DisabledSkills
		}
		if err := validateSkillReferences(input.References, disabledSkills); err != nil {
			return err
		}
		attachmentChat := chat.ID
		if retryComparison {
			// Only a retry of an accepted comparison can reuse its source attachments.
			if err := tx.QueryRowContext(ctx, "SELECT chat_id FROM comparisons WHERE id=?", origin.retry.ComparisonID).Scan(&attachmentChat); err != nil {
				return err
			}
		}
		attachmentIDs := input.AttachmentIDs
		if len(delivery.Images) > 0 {
			taskFiles, err = a.addTaskImages(ctx, tx, chat.ID, delivery.Images)
			if err != nil {
				return err
			}
			for _, file := range taskFiles {
				attachmentIDs = append(attachmentIDs, file.ID)
			}
		}
		files, err := a.messageAttachments(ctx, tx, attachmentChat, agent.ID, attachmentIDs)
		if err != nil {
			return err
		}
		startAfterPause := false
		if session.QueuePaused && origin.channel != nil {
			// Headless external IM channels have no desktop "Resume queue" button.
			if _, err := tx.Exec("UPDATE sessions SET data=json_set(data,'$.queuePaused',json('false')) WHERE id=?", session.ID); err != nil {
				return err
			}
			session.QueuePaused = false
		}
		if session.QueuePaused && origin.retry == nil && replaced.ID == "" && current == nil && input.EditRunID == "" {
			var paused, queued bool
			if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM runs WHERE session_id=? AND status='paused'),
EXISTS(SELECT 1 FROM runs WHERE session_id=? AND status='queued')`, session.ID, session.ID).Scan(&paused, &queued); err != nil {
				return err
			}
			// Explicit sends can start a new turn while a stored queue hold
			// still protects existing queued work.
			startAfterPause = queued && paused && input.Delivery == "" && origin.isZero() && len(afterRunIDs) == 0
			if !queued {
				if _, err := tx.Exec("UPDATE sessions SET data=json_set(data,'$.queuePaused',json('false')) WHERE id=?", session.ID); err != nil {
					return err
				}
				session.QueuePaused = false
			}
		}
		if len(afterRunIDs) > 0 {
			if err := validateAfterRuns(ctx, tx, afterRunIDs, editing, session.ID); err != nil {
				return err
			}
		}
		if !create && origin.channel == nil && origin.delegationWake == nil && !sessionWatchSend {
			if err := a.checkDesktopSession(ctx, tx, chat, session); err != nil {
				return err
			}
		}
		if create {
			session.Selection = selection
			if _, err = tx.Exec("INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)", session.ID, chat.ID, session.Kind, store.JSON(session)); err != nil {
				return err
			}
			if task != nil && task.TaskID != "" {
				_, _ = tx.ExecContext(ctx, "UPDATE issues SET session_id=?, status='in_progress', snoozed_until=0, updated_at=? WHERE id=?", session.ID, now(), task.TaskID)
			} else if origin.batchTasks != nil {
				ts := now()
				for _, item := range origin.batchTasks.items {
					_, _ = tx.ExecContext(ctx, `
UPDATE issues SET
  assignee_agent_id = CASE WHEN source_kind='manual' OR assignee_agent_id IS NULL THEN ? ELSE assignee_agent_id END,
  accepted = 1,
  status = 'in_progress',
  session_id = ?,
  snoozed_until = 0,
  updated_at = ?
WHERE id = ?`, input.AgentID, session.ID, ts, item.issueID)
				}
				_ = store.Event(tx, model.Event{Type: "issues"})
			}
		}
		if isRemember {
			if agent.Profile.EffectiveMemoryIsolateExternal() && a.isRememberIsolatedLocked(ctx, tx, chat, session, origin) {
				return invalid(persistentMemoryIsolatedMessage)
			}
			if strings.TrimSpace(rememberCmdArg) == "" {
				return invalid("Usage: /remember <one sentence to remember>")
			}
			autoPlan, hasAuto, autoErr := a.resolveSessionAutomationForMemory(ctx, tx, "", session)
			if autoErr != nil {
				return autoErr
			}
			var reply string
			var memEvent model.Event
			if hasAuto && autoPlan.EffectiveMemoryEnabled() {
				autoMem, rollback, unlock, memErr := a.stageAutomationRememberWrite(autoPlan.ID, rememberCmdArg)
				if memErr != nil {
					return memErr
				}
				rememberRollback = rollback
				rememberUnlock = unlock
				reply = formatAutomationRememberReply(autoPlan, autoMem)
				memEvent = model.Event{Type: "automation-memory", AutomationID: autoPlan.ID}
			} else {
				if !agent.Profile.EffectiveMemoryEnabled() {
					return conflict("Persistent memory is disabled for this Agent")
				}
				mem, rollback, memErr := a.stageRememberWrite(agent.ID, rememberCmdArg)
				if memErr != nil {
					return memErr
				}
				rememberRollback = rollback
				rememberUnlock = func() { a.unlockAgentMemory(agent.ID) }
				reply = formatRememberReply(mem)
				memEvent = model.Event{Type: "agent-memory", AgentID: agent.ID}
			}
			ts := now()
			runID := ID()
			run = model.Run{
				ID: runID, SessionID: session.ID, ChatID: chat.ID, AgentID: agent.ID,
				Input: input.Text, Selection: selection, Attachments: []model.Attachment{}, References: []model.Reference{},
				Status:    "completed",
				Items:     []model.Item{{ID: "remember-" + runID, Kind: "text", Status: "completed", Text: reply}},
				CreatedAt: ts, StartedAt: ts, FinishedAt: ts, Operation: input.Operation,
			}
			if err = store.InsertRun(tx, &run, input.CommandID, digest); err != nil {
				return err
			}
			if origin.remote != nil {
				if err := origin.remote.record(tx, run); err != nil {
					return err
				}
			}
			if origin.channel != nil {
				if origin.personal == nil || origin.personal.deliversToChannel() {
					if _, err = tx.ExecContext(ctx, "INSERT INTO channel_deliveries(run_id,binding_id,message_id,part) VALUES(?,?,?,?)", run.ID, origin.channel.BindingID, origin.channel.MessageID, "answer"); err != nil {
						return err
					}
				}
				if origin.personal != nil {
					err = origin.personal.record(ctx, tx, run.ID)
				} else if origin.feishu != nil {
					err = origin.feishu.record(ctx, tx, run)
				} else if origin.botChannel != nil {
					err = origin.botChannel.record(ctx, tx, run)
				}
				if err != nil {
					return err
				}
			}
			if session.Channel == nil && (session.Source == "" || session.Source == "user") {
				if err := store.SeedChatTitle(tx, &chat, run, model.Run{}); err != nil {
					return err
				}
			}
			chat.UpdatedAt = ts
			if _, err = tx.Exec("UPDATE chats SET data=json_set(data,'$.title',?,'$.updatedAt',?) WHERE id=?", chat.Title, chat.UpdatedAt, chat.ID); err != nil {
				return err
			}
			if err := store.Event(tx, memEvent); err != nil {
				return err
			}
			fresh = true
			return store.Event(tx, model.Event{Type: "chats", ChatID: chat.ID})
		}
		run = model.Run{ID: ID(), SessionID: session.ID, ChatID: chat.ID, AgentID: agent.ID, Input: input.Text, Selection: selection, Attachments: files, References: input.References, Quote: quote, Status: "queued", Items: []model.Item{}, CreatedAt: now(), Delivery: input.Delivery, Operation: input.Operation, AfterRunIDs: afterRunIDs}
		run.Quiet = input.Quiet || origin.idleCompaction || origin.delegationQuiet
		run.QuietFailure = origin.delegationQuietFailure
		run.AutoWakeReceipt = origin.autoWakeReceipt
		run.LocalDelegation = origin.localDelegation
		run.DisableWriteTools = origin.disableWriteTools
		run.MaxPermissionMode = provider.NormalizedPermissionMode(origin.maxPermissionMode)
		if origin.delegationWake != nil {
			run.DelegationReceipts = origin.delegationWake.receipts
			if origin.delegationWake.channel != nil && origin.delegationWake.channel.prompt != "" {
				run.ChannelPrompt = origin.delegationWake.channel.prompt
			}
		}
		if turn := origin.personal; turn != nil {
			run.ChannelPrompt = turn.prompt
		} else if turn := origin.feishu; turn != nil {
			run.ChannelPrompt = turn.prompt
			run.ChannelContext = turn.context
		} else if turn := origin.botChannel; turn != nil {
			run.ChannelPrompt = turn.prompt
			run.ChannelContext = turn.context
		}
		if origin.retry != nil {
			run.ComparisonID = origin.retry.ComparisonID
			if origin.autoRetry {
				run.AutoRetryCount = origin.autoRetryCount
			}
		}
		switch {
		case sourceRun != nil && (editing.ID == "" || editing.SessionID == session.ID):
			run.AutomationID, run.Quiet = sourceRun.AutomationID, sourceRun.Quiet
			run.QuietFailure = sourceRun.QuietFailure
			run.AutoWakeReceipt = sourceRun.AutoWakeReceipt
			run.LocalDelegation = sourceRun.LocalDelegation
			run.DisableWriteTools = run.DisableWriteTools || sourceRun.DisableWriteTools
			if run.MaxPermissionMode == "" {
				run.MaxPermissionMode = sourceRun.MaxPermissionMode
			}
			run.MemoryReview, run.MemoryReviewCeiling = sourceRun.MemoryReview, sourceRun.MemoryReviewCeiling
			run.Task, err = taskForReplay(ctx, tx, sourceRun, chat.TaskID, session.Kind)
			if err != nil {
				return err
			}
		case origin.automation != nil:
			fire := origin.automation
			run.AutomationID = fire.plan.ID
			policy := fire.plan.EffectiveNotifyPolicy()
			run.Quiet = policy == "silent" || policy == "actionable"
			run.MemoryReview, run.MemoryReviewCeiling = fire.plan.MemoryReview, fire.memoryReviewCeiling
			if fire.plan.CreatesWorkItem() {
				run.Task = &model.RunTask{ID: fire.id, Record: model.TaskRecordAutomation}
			}
		case origin.task != nil:
			run.Task = delivery.Task
		case session.TaskID != "":
			run.Task = &model.RunTask{ID: session.TaskID}
		case session.Kind == "main" && chat.TaskID != "":
			// A follow-up in a task Chat resolves the current local source at execution.
			run.Task = &model.RunTask{ID: chat.TaskID}
		}
		if input.EditRunID != "" {
			run.ID, run.CommandID, run.Sequence, run.CreatedAt = editing.ID, editing.CommandID, editing.Sequence, editing.CreatedAt
			if editing.Operation == "topic" && input.Operation == "reply" && editing.SessionID == session.ID {
				run.Operation = "topic"
			}
			if _, err := tx.Exec("UPDATE runs SET session_id=? WHERE id=?", session.ID, run.ID); err != nil {
				return err
			}
			if editing.SessionID != session.ID {
				previousSessionID = editing.SessionID
				if _, err := tx.Exec("DELETE FROM sessions WHERE id=? AND kind='topic' AND NOT EXISTS (SELECT 1 FROM runs WHERE session_id=?)", editing.SessionID, editing.SessionID); err != nil {
					return err
				}
			}
			run.Delivery = "queue"
			if _, err = tx.Exec("DELETE FROM run_attachments WHERE run_id=?", run.ID); err != nil {
				return err
			}
			if err = saveRunDependencies(ctx, tx, run.ID, afterRunIDs); err != nil {
				return err
			}
			if len(afterRunIDs) > 0 || (!create && editing.SessionID != session.ID) {
				if err := validateQueueCycle(ctx, tx, run.ID); err != nil {
					return err
				}
			}
			if err = store.SaveRun(tx, run); err != nil {
				return err
			}
		} else {
			if replaced.ID != "" {
				if err := store.SupersedeRuns(tx, replaced, &session); err != nil {
					return err
				}
				// Resume from the retained Lever history in a fresh native session.
				session.NativeID = ""
				session.Runtime = nil
				run.Sequence = replaced.Sequence
			} else if origin.retry != nil {
				if err := store.SupersedeRuns(tx, *origin.retry, &session); err != nil {
					return err
				}
				run.Sequence = origin.retry.Sequence
				// Start the chosen input while leaving the session's queue paused for
				// manual retries; automatic retries restore queue progression on success.
				session.QueuePaused = !origin.autoRetry
			}
			startImmediately := !a.closed &&
				origin.channel == nil &&
				origin.automation == nil &&
				origin.personal == nil &&
				!agent.Archived &&
				!session.QueuePaused &&
				current == nil &&
				!a.hasActiveSessionLocked(session.ID) &&
				len(afterRunIDs) == 0
			if startImmediately && !create {
				var blocked bool
				if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
SELECT 1 FROM runs WHERE session_id=? AND (
  status IN ('queued','starting','running','waiting_user','cancelling','unknown')
  OR coalesce(json_extract(data,'$.resumeAfterShutdown'),0)=1
))`, session.ID).Scan(&blocked); err != nil {
					return err
				}
				startImmediately = !blocked
			}
			if origin.retry != nil || replaced.ID != "" || startAfterPause || startImmediately {
				finishedPaused, err = reserveRun(tx, &run, &session, config)
				if err != nil {
					return err
				}
				launchProfile, launchProvider = agent.Profile, config
			} else if steering {
				run.SteerRunID = current.ID
				if err := saveSteerSelection(tx, run); err != nil {
					return err
				}
			}
			if err = store.InsertRun(tx, &run, input.CommandID, digest); err != nil {
				return err
			}
			if origin.topicWork != nil {
				if err := origin.topicWork.record(ctx, tx, origin.parentRunID, run, digest); err != nil {
					return err
				}
			}
			if origin.delegationRecord != nil {
				if err := origin.delegationRecord.record(ctx, tx, run); err != nil {
					return err
				}
			}
			if origin.retry != nil {
				if err := replaceRunDependencyTarget(ctx, tx, origin.retry.ID, run.ID); err != nil {
					return err
				}
				if err := replaceDelegationRunID(ctx, tx, origin.retry.ID, run.ID); err != nil {
					return err
				}
			}
			if origin.remote != nil {
				if err := origin.remote.record(tx, run); err != nil {
					return err
				}
			}
			if len(afterRunIDs) > 0 {
				if err = saveRunDependencies(ctx, tx, run.ID, afterRunIDs); err != nil {
					return err
				}
				// New messages can jump ahead of queued delegation receipts.
				if !create {
					if err := validateQueueCycle(ctx, tx, run.ID); err != nil {
						return err
					}
				}
			}
			if origin.automation != nil {
				if err := recordAutomationFire(ctx, tx, *origin.automation, run, "", ""); err != nil {
					return err
				}
			} else if sourceRun != nil && run.AutomationID != "" {
				if _, err := tx.ExecContext(ctx, "UPDATE automation_runs SET run_id=?, done=0 WHERE run_id=?", run.ID, sourceRun.ID); err != nil {
					return err
				}
				_, _ = tx.ExecContext(ctx, "UPDATE issues SET origin_run_id=?, status='in_progress', updated_at=? WHERE origin_run_id=? AND source_kind='automation'", run.ID, now(), sourceRun.ID)
				if err := store.Event(tx, model.Event{Type: "issues"}); err != nil {
					return err
				}
				if err := store.Event(tx, model.Event{Type: "automation-runs"}); err != nil {
					return err
				}
			} else if err := emitLinkedWorkEventsTx(ctx, tx, run); err != nil {
				return err
			}
			if origin.channel != nil {
				if origin.personal == nil || origin.personal.deliversToChannel() {
					parts := []string{"answer", "request"}
					if origin.personal != nil {
						parts = parts[:1]
					}
					for _, part := range parts {
						if _, err = tx.ExecContext(ctx, "INSERT INTO channel_deliveries(run_id,binding_id,message_id,part) VALUES(?,?,?,?)", run.ID, origin.channel.BindingID, origin.channel.MessageID, part); err != nil {
							return err
						}
					}
				}
				if origin.personal != nil {
					err = origin.personal.record(ctx, tx, run.ID)
				} else if origin.feishu != nil {
					err = origin.feishu.record(ctx, tx, run)
				} else if origin.botChannel != nil {
					err = origin.botChannel.record(ctx, tx, run)
				}
				if err != nil {
					return err
				}
			}
			if origin.delegationWake != nil {
				for _, id := range origin.delegationWake.localIDs {
					if _, err = tx.ExecContext(ctx, "UPDATE delegation_runs SET receipt_consumed=1, wake_run_id=? WHERE id=?", run.ID, id); err != nil {
						return err
					}
				}
				for _, id := range origin.delegationWake.remoteIDs {
					if _, err = tx.ExecContext(ctx, "UPDATE remote_delegation_runs SET receipt_consumed=1, wake_run_id=? WHERE id=?", run.ID, id); err != nil {
						return err
					}
				}
				if origin.delegationWake.channel != nil {
					ch := origin.delegationWake.channel
					parts := []string{"answer"}
					if ch.feishuMeta != nil || ch.botMeta != nil {
						parts = append(parts, "request")
					}
					for _, part := range parts {
						if _, err = tx.ExecContext(ctx, "INSERT INTO channel_deliveries(run_id,binding_id,message_id,part) VALUES(?,?,?,?)", run.ID, ch.bindingID, ch.messageID, part); err != nil {
							return err
						}
					}
					if ch.feishuMeta != nil {
						if _, err = tx.ExecContext(ctx, "INSERT INTO feishu_delivery_meta(run_id,data) VALUES(?,?) ON CONFLICT(run_id) DO UPDATE SET data=excluded.data", run.ID, store.JSON(ch.feishuMeta)); err != nil {
							return err
						}
					} else if ch.botMeta != nil {
						if _, err = tx.ExecContext(ctx, "INSERT INTO bot_channel_delivery_meta(run_id,plugin_id,data) VALUES(?,?,?) ON CONFLICT(run_id) DO UPDATE SET data=excluded.data", run.ID, ch.botMeta.PluginID, store.JSON(ch.botMeta)); err != nil {
							return err
						}
					} else if ch.personalTurn != nil {
						if err = ch.personalTurn.record(ctx, tx, run.ID); err != nil {
							return err
						}
					}
				}
			}
		}
		if err := linkRunAttachments(tx, run); err != nil {
			return err
		}
		previous := replaced
		if editing.ID != "" {
			previous = editing
		} else if origin.retry != nil {
			previous = *origin.retry
		}
		if session.Channel == nil && (session.Source == "" || session.Source == "user") {
			if err := store.SeedChatTitle(tx, &chat, run, previous); err != nil {
				return err
			}
		}
		if !run.Quiet || chat.Source == "delegation" || session.Source == "delegation" {
			chat.UpdatedAt = now()
		}
		if _, err = tx.Exec("UPDATE chats SET data=json_set(data,'$.title',?,'$.updatedAt',?) WHERE id=?", chat.Title, chat.UpdatedAt, chat.ID); err != nil {
			return err
		}
		if receipt := input.ReadResult; receipt != nil {
			if err := readReplyResultTx(ctx, tx, run.SessionID, *receipt); err != nil {
				return err
			}
		}
		if origin.notificationAct != nil {
			if err := origin.notificationAct.apply(ctx, tx, run); err != nil {
				return err
			}
		}
		fresh = true
		return store.Event(tx, model.Event{Type: "chats", ChatID: chat.ID})
	})
	if err != nil {
		if rememberRollback != nil {
			rememberRollback()
		}
		for _, file := range taskFiles {
			if cleanupErr := a.removeAttachmentFile(file); cleanupErr != nil {
				slog.Warn("remove rejected task image", "attachmentId", file.ID, "error", cleanupErr)
			}
		}
		return model.Run{}, err
	}
	if rememberUnlock != nil {
		rememberUnlock()
		return run, nil
	}
	if !fresh {
		return run, nil
	}
	if origin.retry != nil {
		a.cancelAutoRetryTimerLocked(origin.retry.ID)
	}
	a.recordRunAcceptedLocked(ctx, run, session, origin)
	if origin.delegationWake == nil && !origin.idleCompaction {
		delete(a.typingUntil, run.SessionID)
		delete(a.typingDeferSince, run.SessionID)
	}
	if origin.personal != nil && origin.personal.needsContext {
		return run, nil
	}
	if origin.channel != nil || origin.automation != nil {
		// Acknowledge a durably accepted background message before launching its runtime.
		a.wg.Add(1)
		go func() {
			defer a.wg.Done()
			a.mu.Lock()
			defer a.mu.Unlock()
			if err := a.advanceQueueLocked(run.SessionID); err != nil {
				if a.ctx.Err() == nil {
					slog.Error("start accepted background message", "run", run.ID, "error", err)
				}
			}
		}()
		return run, nil
	}
	if launchProvider.ID != "" {
		a.launchLocked(run, session, launchProfile, launchProvider, nil)
		if finishedPaused != nil {
			a.onRunTerminatedLocked(*finishedPaused, runTerminationOptions{skipAdvanceQueue: true})
		}
		if len(session.Roots) > 0 {
			paths := make([]string, len(session.Roots))
			for i, root := range session.Roots {
				paths[i] = root.Path
			}
			run.ScopePaths = paths
		}
		return run, nil
	}
	if finishedPaused != nil {
		a.onRunTerminatedLocked(*finishedPaused, runTerminationOptions{skipAdvanceQueue: true})
	}
	if run.SteerRunID != "" {
		if e := a.active[run.SteerRunID]; e != nil {
			e.wakeSteer()
		}
	}
	if err := a.advanceQueueLocked(run.SessionID); err != nil {
		return run, err
	}
	if previousSessionID != "" {
		if err := a.advanceQueueLocked(previousSessionID); err != nil {
			slog.Error("advance source message queue", "session", previousSessionID, "error", err)
		}
	}
	saved, err := store.Get[model.Run](ctx, a.Store.DB, `SELECT `+store.RunWithOverviewFields+` FROM runs r
LEFT JOIN channel_deliveries d ON d.run_id=r.id AND d.part='answer' WHERE r.id=?`, run.ID)
	if err != nil {
		return run, err
	}
	return saved, nil
}

// launchLocked is the only place that gives a run ownership of a native process.
func (a *App) launchLocked(run model.Run, session model.Session, profile model.Profile, config model.Provider, recovery *provider.Recovery) {
	var updatedAt string
	_ = a.Store.DB.QueryRowContext(a.ctx, "SELECT COALESCE(json_extract(data,'$.updatedAt'),'') FROM agents WHERE id=?", run.AgentID).Scan(&updatedAt)
	e := a.newExecution(run, session, profile, updatedAt, config, recovery)
	a.startExecutionAnalyticsLocked(e)
	if recovery == nil && session.NativeID == "" {
		launchNow, deferAfterTurn, holdNative := a.planConversationTitle(config)
		e.deferTitleAfterTurn = deferAfterTurn
		if launchNow {
			if holdNative {
				e.titleGenActive = true
			}
			a.wg.Go(func() { a.nameConversation(run, session, config, e) })
		}
	}
	a.trackLocked(e, e.execute)
}

func (a *App) newExecution(run model.Run, session model.Session, profile model.Profile, profileUpdatedAt string, config model.Provider, recovery *provider.Recovery) *execution {
	runCtx, cancel := context.WithCancel(a.ctx)
	runtimeCtx, interrupt := context.WithCancelCause(runCtx)
	if session.Subagent {
		profile.SubagentModel = nil
		profile.DisableNativeMemory = true
	}
	defaults, _ := delegationSettings(a.ctx, a.Store.DB)
	maxDepth := profile.EffectiveMaxDelegationDepth(defaults)
	if session.ParentRunID != "" || session.DelegatedFrom != nil {
		maxDepth = min(session.DelegationMaxDepth, model.MaxDelegationHops)
	}
	guardCfg, _ := guardrailSettings(a.ctx, a.Store.ReadDB())
	unattended := run.AutomationID != "" || session.ParentRunID != "" || run.LocalDelegation || session.DelegatedFrom != nil ||
		(session.Channel != nil && !isPersonalChannelOrigin(a.ctx, a.Store.ReadDB(), session.Channel)) ||
		run.Channel != nil || run.ChannelPrompt != ""
	var inheritedIsolated bool
	if session.ParentRunID != "" {
		if parent := a.active[session.ParentRunID]; parent != nil {
			parent.mu.Lock()
			parentRun, parentSession, parentInherited := parent.run, parent.session, parent.inheritedIsolated
			parent.mu.Unlock()
			inheritedIsolated = parentInherited || a.isRunOperatorIsolatedLocked(a.ctx, parentRun, parentSession)
		}
	}
	execution := &execution{app: a, ctx: runCtx, cancel: cancel, runtimeCtx: runtimeCtx, interrupt: interrupt, run: run, session: session, profile: profile, profileUpdatedAt: profileUpdatedAt, delegationPolicy: profile.EffectiveDelegationPolicy(defaults), delegationMaxDepth: maxDepth, delegationWaitMode: profile.EffectiveDelegationWaitMode(defaults), provider: config, recovery: recovery, requests: map[string]chan model.Answer{}, token: ID() + ID(), contextToken: ID() + ID(), done: make(chan struct{}), persisted: make(chan struct{}), steers: make(chan struct{}, 1), itemWake: make(chan struct{}, 1), unattended: unattended, inheritedIsolated: inheritedIsolated, guardrail: newRunGuardrail(guardCfg.Enabled, currentGuardrailConfig(), time.Now())}
	execution.mainAgent = a.isMainAgentChat(session, run)
	a.configureSubagentsLocked(execution)
	return execution
}

type runTerminationOptions struct {
	autoRetryScheduled bool
	skipAdvanceQueue   bool
}

func finishPausedRunForTermination(tx *sql.Tx, run model.Run) (model.Run, error) {
	if err := finishPausedRun(tx, run); err != nil {
		return model.Run{}, err
	}
	run.Status = "interrupted"
	run.ResumeAfterShutdown = false
	if run.FinishedAt == "" {
		run.FinishedAt = now()
	}
	return run, nil
}

// onRunTerminatedLocked executes all post-commit lifecycle hooks whenever a run
// reaches a terminal state (or when a deferred auto-retry on a failed run is
// cancelled/cleared). Caller holds a.mu.
func (a *App) onRunTerminatedLocked(run model.Run, opts runTerminationOptions) {
	if run.ID != "" {
		a.Store.LiveText.Forget(run.ID)
	}
	deferred := opts.autoRetryScheduled || run.AutoRetryAt != ""
	if !deferred && run.AutomationID != "" {
		a.onAutomationRunFinishedLocked(run)
	}
	if !opts.skipAdvanceQueue && run.SessionID != "" {
		if err := a.advanceQueueLocked(run.SessionID); err != nil && a.ctx.Err() == nil {
			slog.Error("advance message queue", "session", run.SessionID, "error", err)
		}
	}
	if run.ID != "" {
		a.advanceDependentRunsLocked(run.ID)
	}
	if !deferred && run.Status != "paused" && !run.ResumeAfterShutdown {
		a.onDelegatedChildFinishedLocked(run)
	}
	if run.Status == "completed" && run.SessionID != "" {
		a.scheduleDelegationReceiptsLocked(run.SessionID, false)
	}
}

func (a *App) completeExecutionLocked(e *execution, completeNote bool) {
	id := e.run.ID
	if a.active[id] != e {
		return
	}
	e.mu.Lock()
	run := e.run
	e.mu.Unlock()
	a.Store.LiveText.Forget(id)
	delete(a.active, id)
	if e.persisted != nil {
		close(e.persisted)
	}
	// Notes live on disk. Only write after the successful terminal state commits,
	// while App.mu still prevents a new turn from taking over this task.
	if completeNote && run.Task != nil {
		if err := a.completeNoteTask(context.Background(), *run.Task); err != nil {
			slog.Warn("leave delivered note task for review", "task", run.Task.ID, "error", err)
		}
	}
	if run.MemoryReview != "" && run.Status == "completed" {
		if err := a.completeMemoryReviewRun(context.Background(), run); err != nil {
			slog.Warn("advance memory review watermark", "agent", run.AgentID, "run", run.ID, "error", err)
		}
	}
	scheduledAutoRetry := false
	if run.Status == "failed" {
		scheduledAutoRetry = a.scheduleAutoRetryIfEligibleLocked(e, run)
	}
	a.onRunTerminatedLocked(run, runTerminationOptions{autoRetryScheduled: scheduledAutoRetry})
	if e.deferTitleAfterTurn && run.Status == "completed" && !a.closed {
		e.deferTitleAfterTurn = false
		a.wg.Go(func() { a.nameConversation(run, e.session, e.provider, nil) })
	}
}

func (a *App) trackLocked(e *execution, run func() error) {
	id := e.run.ID
	if e.persisted == nil {
		e.persisted = make(chan struct{})
	}
	a.invalidateTipForksLocked(e.session.ID)
	if pf := a.pendingForks[e.session.ID]; pf != nil && pf.providerID != e.provider.ID {
		pf.invalidate()
	}
	a.active[id] = e
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		defer close(e.done)
		defer a.Store.LiveText.Forget(id)
		err := run()
		a.mu.Lock()
		e.finalizeOutcome(err)
		finishExecutionAnalytics(e, err)
		for {
			if a.active[id] != e {
				a.mu.Unlock()
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), finishWriteTimeout)
			completeNote, saveErr := e.persistOutcome(ctx)
			cancel()
			if saveErr == nil {
				a.completeExecutionLocked(e, completeNote)
				a.mu.Unlock()
				return
			}
			slog.Error("persist runtime outcome", "run", id, "error", saveErr)
			if a.ctx.Err() != nil || !isTransientStoreError(saveErr) {
				delete(a.active, id)
				a.mu.Unlock()
				return
			}
			a.mu.Unlock()
			select {
			case <-e.persisted:
				return
			case <-a.ctx.Done():
				a.mu.Lock()
				if a.active[id] == e {
					delete(a.active, id)
				}
				a.mu.Unlock()
				return
			case <-time.After(finishRetryInterval):
				a.mu.Lock()
			}
		}
	}()
}

func (a *App) Stop(ctx context.Context, runID string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stopLocked(ctx, runID, false)
}

func (a *App) Pause(ctx context.Context, runID string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stopLocked(ctx, runID, true)
}

func (a *App) FinishWaiting(ctx context.Context, runID string) error {
	a.mu.Lock()
	e := a.active[runID]
	a.mu.Unlock()
	if e == nil {
		if _, err := store.Get[model.Run](ctx, a.Store.DB, "SELECT data FROM runs WHERE id=?", runID); err != nil {
			return err
		}
		return conflict("This reply is not waiting on background commands")
	}
	e.mu.Lock()
	fn := e.finishWaiting
	active := !e.finished && e.run.Status == "running"
	e.mu.Unlock()
	if !active || fn == nil {
		return conflict("This reply is not waiting on background commands")
	}
	if err := fn(); err != nil {
		if errors.Is(err, provider.ErrNotWaitingBackground) {
			return conflict("This reply is not waiting on background commands")
		}
		return err
	}
	return nil
}

func (a *App) stopLocked(ctx context.Context, runID string, pause bool) error {
	e := a.active[runID]
	if e == nil {
		return a.stopInactiveLocked(ctx, runID, pause)
	}
	if e.isFinished() {
		if pause {
			return conflict("This reply is no longer running")
		}
		completeNote, err := e.persistOutcome(ctx)
		if err != nil {
			return err
		}
		a.completeExecutionLocked(e, completeNote)
		return nil
	}
	if err := e.stop(ctx, pause); err != nil {
		return err
	}
	// Stopping a parent conversation turn must not kill independent background
	// delegated tasks; users can stop individual or all delegations explicitly.
	return nil
}

func (a *App) stopInactiveLocked(ctx context.Context, runID string, pause bool) error {
	run, err := store.Get[model.Run](ctx, a.Store.DB, "SELECT data FROM runs WHERE id=?", runID)
	if err != nil {
		return err
	}
	if run.Status == "unknown" {
		return conflict("Execution status is unknown; confirm the external runtime has stopped first")
	}
	if !pause && run.Status == "paused" {
		var finished model.Run
		err := a.Store.Write(ctx, func(tx *sql.Tx) error {
			if err := pauseQueue(tx, run.SessionID); err != nil {
				return err
			}
			var ferr error
			finished, ferr = finishPausedRunForTermination(tx, run)
			if ferr != nil {
				return ferr
			}
			return emitLinkedWorkEventsTx(ctx, tx, finished)
		})
		if err == nil {
			a.onRunTerminatedLocked(finished, runTerminationOptions{})
		}
		return err
	}
	if pause && run.Status != "paused" {
		return conflict("This reply is no longer running")
	}
	if !pause && run.Status == "failed" && run.AutoRetryAt != "" {
		_, err := a.cancelAutoRetryLocked(ctx, runID)
		return err
	}
	if !pause && model.Active(run.Status) {
		return a.reconcileOrphanedRunLocked(ctx, runID)
	}
	return nil
}

func (a *App) reconcileOrphanedRunLocked(ctx context.Context, runID string) error {
	var run model.Run
	reconciled := false
	err := writeWithRetry(ctx, a.Store, func(tx *sql.Tx) error {
		var err error
		run, err = store.Get[model.Run](ctx, tx, "SELECT data FROM runs WHERE id=?", runID)
		if err != nil {
			return err
		}
		if !model.Active(run.Status) || run.Status == "unknown" {
			return nil
		}
		run.Status = "interrupted"
		run.ResumeAfterShutdown = false
		if run.FinishedAt == "" {
			run.FinishedAt = now()
		}
		if run.Error == "" {
			run.Error = "The execution was no longer running in this backend and was stopped."
		}
		finalizeRunItems(&run)
		if _, err := persistTerminalRun(ctx, tx, &run, true); err != nil {
			return err
		}
		if err := emitLinkedWorkEventsTx(ctx, tx, run); err != nil {
			return err
		}
		reconciled = true
		return nil
	})
	if err != nil || !reconciled {
		return err
	}
	a.onRunTerminatedLocked(run, runTerminationOptions{})
	return nil
}

func (a *App) Resolve(ctx context.Context, runID string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.active[runID] != nil {
		return conflict("Execution is still owned by this backend")
	}
	var resolved model.Run
	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		r, err := store.Get[model.Run](ctx, tx, "SELECT data FROM runs WHERE id=?", runID)
		if err != nil {
			return err
		}
		if r.Status != "unknown" {
			return conflict("Only unknown executions need reconciliation")
		}
		r.Status = "interrupted"
		r.ResumeAfterShutdown = false
		r.FinishedAt = now()
		r.Error = "User confirmed the previous execution has stopped. Its outcome remains unconfirmed."
		finalizeRunItems(&r)
		if _, err := persistTerminalRun(ctx, tx, &r, true); err != nil {
			return err
		}
		if err := emitLinkedWorkEventsTx(ctx, tx, r); err != nil {
			return err
		}
		resolved = r
		return nil
	})
	if err != nil {
		return err
	}
	a.onRunTerminatedLocked(resolved, runTerminationOptions{})
	return nil
}

func (a *App) Answer(ctx context.Context, id string, answer model.Answer) error {
	return a.answer(ctx, id, answer, nil)
}
func (a *App) answer(ctx context.Context, id string, answer model.Answer, origin *remoteOrigin) error {
	// Resolve any 1Password op:// references in secret question answers BEFORE
	// acquiring App.mu so subprocess I/O never stalls backend scheduling.
	if answer.Allow && len(answer.Answers) > 0 {
		if preReq, perr := store.Get[model.Request](ctx, a.Store.ReadDB(), "SELECT data FROM requests WHERE id=?", id); perr == nil && requestHasSecretQuestion(preReq) {
			secretIDs := make(map[string]bool, len(preReq.Questions))
			for _, q := range preReq.Questions {
				if q.Secret {
					secretIDs[q.ID] = true
				}
			}
			needsOP := false
			for qid, vals := range answer.Answers {
				if !secretIDs[qid] {
					continue
				}
				for _, v := range vals {
					if IsOnePasswordRef(v) {
						needsOP = true
						break
					}
				}
			}
			if needsOP {
				if !a.isRemoteOriginAdmin(ctx, origin) {
					return &Error{Status: 403, Message: "1Password references require administrator access on this host"}
				}
				a.mu.Lock()
				activeEx := a.active[preReq.RunID]
				a.mu.Unlock()
				if activeEx != nil && a.isOperatorIsolatedExecution(ctx, activeEx) {
					return &Error{Status: 403, Message: "1Password references are unavailable in external or shared sessions"}
				}
				resolvedAnswers := make(map[string][]string, len(answer.Answers))
				for qid, vals := range answer.Answers {
					if !secretIDs[qid] {
						resolvedAnswers[qid] = append([]string(nil), vals...)
						continue
					}
					nextVals := make([]string, len(vals))
					for i, v := range vals {
						if IsOnePasswordRef(v) {
							resolved, rerr := a.resolveOnePasswordRef(ctx, v)
							if rerr != nil {
								return rerr
							}
							nextVals[i] = resolved
						} else {
							nextVals[i] = v
						}
					}
					resolvedAnswers[qid] = nextVals
				}
				answer.Answers = resolvedAnswers
			}
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	request, err := store.Get[model.Request](ctx, a.Store.DB, "SELECT data FROM requests WHERE id=?", id)
	if err != nil {
		return err
	}
	if request.Status == "answered" {
		if origin != nil {
			if _, err := a.RemoteReceipt(ctx, origin.receipts, origin.intent); !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			return conflict("Request has already been answered")
		}
		if requestHasSecretQuestion(request) {
			return conflict("Request has already been answered")
		}
		if hash(request.Answer) == hash(answer) {
			return nil
		}
		return conflict("This request was answered differently")
	}
	e := a.active[request.RunID]
	if e == nil {
		return conflict("The runtime is no longer waiting for this request")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	ch := e.requests[id]
	if e.run.Status == "cancelling" || ch == nil || request.Status != "pending" {
		return conflict("Request is no longer pending")
	}
	if request.Kind == "question" && answer.Allow {
		for _, q := range request.Questions {
			if q.IsRequired() && len(answer.Answers[q.ID]) == 0 && len(answer.AttachmentIDs[q.ID]) == 0 {
				return invalid("Answer every question")
			}
		}
	}
	if len(request.Options) > 0 {
		if answer.OptionID == "" && answer.Allow {
			return invalid("Choose a native permission option")
		}
		if answer.OptionID != "" {
			index := slices.IndexFunc(request.Options, func(option model.RequestOption) bool { return option.ID == answer.OptionID })
			if index < 0 || request.Options[index].Allow != answer.Allow {
				return invalid("Invalid native permission option")
			}
		}
	}
	request.Status = "answered"
	storedAnswer, _ := redactSecretAnswer(request, answer)
	request.Answer = &storedAnswer
	if origin != nil {
		request.AnsweredByUserID = origin.intent.ActorUserID
	}
	if err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		if len(answer.AttachmentIDs) > 0 {
			var err error
			answer, err = a.questionFileAnswer(ctx, tx, request, answer)
			if err != nil {
				return err
			}
		}
		if err := store.SaveRequest(tx, request); err != nil {
			return err
		}
		if err := readRequestTx(ctx, tx, request); err != nil {
			return err
		}
		if origin != nil {
			return origin.record(tx, model.Run{ID: request.RunID, ChatID: request.ChatID, SessionID: request.SessionID})
		}
		return nil
	}); err != nil {
		return err
	}
	a.cancelQuestionTimeoutLocked(id)
	if answer.Allow && requestHasSecretQuestion(request) {
		for _, q := range request.Questions {
			if !q.Secret {
				continue
			}
			for _, v := range answer.Answers[q.ID] {
				e.activeSecrets.Add(v)
			}
		}
	}
	if ch != nil {
		ch <- answer
		delete(e.requests, id)
	}
	return nil
}
