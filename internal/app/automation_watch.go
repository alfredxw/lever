package app

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os/exec"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"lever/internal/device"
	"lever/internal/model"
	"lever/internal/store"
)

const (
	defaultPreRunHookTimeoutSeconds = 30
	maxPreRunHookTimeoutSeconds     = 300
	maxPreRunHookCommandBytes       = 4096
	maxPreRunHookCaptureBytes       = 8 * 1024
	maxPreRunHookPromptBytes        = 4 * 1024

	defaultSessionWatchTTLMinutes = 4 * 60
	maxSessionWatchTTLMinutes     = 7 * 24 * 60
	maxSessionWatchesPerSession   = 8
	maxRunNotifications           = 32
	sessionNotifyDedupeTTL        = 24 * time.Hour
)

const legacyBrowserWatchRemovedMessage = "Pre-run check browser_text_changed is no longer supported; update this automation to use a shell command pre-run check (e.g. curl or agent-browser) or remove the pre-run check"

func normalizeAutomationPreRunHook(raw *model.AutomationPreRunHook) (*model.AutomationPreRunHook, error) {
	if raw == nil {
		return nil, nil
	}
	timeout := raw.TimeoutSeconds
	if timeout == 0 {
		timeout = defaultPreRunHookTimeoutSeconds
	}
	if timeout < 1 || timeout > maxPreRunHookTimeoutSeconds {
		return nil, invalid(fmt.Sprintf("Pre-run check timeout must be between 1 and %d seconds", maxPreRunHookTimeoutSeconds))
	}
	kind := strings.TrimSpace(raw.Kind)
	cmd := strings.TrimSpace(raw.Command)
	if kind == "" {
		if cmd != "" {
			kind = "command"
		} else {
			return nil, invalid("Enter a pre-run check command")
		}
	}
	switch kind {
	case "larkx_digest", "larkx_assistant":
		if cmd != "" {
			return nil, invalid("The built-in Feishu check does not accept a shell command")
		}
		return &model.AutomationPreRunHook{Kind: kind}, nil
	case "command":
		if cmd == "" {
			return nil, invalid("Enter a pre-run check command")
		}
		if len(cmd) > maxPreRunHookCommandBytes || strings.ContainsRune(cmd, 0) {
			return nil, invalid(fmt.Sprintf("Pre-run check command must be at most %d bytes", maxPreRunHookCommandBytes))
		}
		return &model.AutomationPreRunHook{
			Command:        cmd,
			TimeoutSeconds: timeout,
		}, nil
	case "browser_text_changed":
		return nil, invalid(legacyBrowserWatchRemovedMessage)
	default:
		return nil, invalid(fmt.Sprintf("Unsupported pre-run check kind %q", kind))
	}
}

func (a *App) expireAutomationLocked(ctx context.Context, id string) error {
	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "UPDATE automations SET state='paused',next_at=NULL,error='' WHERE id=?", id); err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "automations"})
	})
	if err == nil {
		a.wakeKeepAwake()
	}
	return err
}

func (a *App) recoverAfterFinishAutomations(ctx context.Context, at time.Time) error {
	plans, err := store.List[model.Automation](ctx, a.Store.ReadDB(), automationProjection+automationFrom+
		` AND a.state='active' AND a.next_at IS NULL AND json_extract(a.data,'$.trigger.kind')='schedule'`+
		` AND coalesce(json_extract(a.data,'$.trigger.schedule.afterFinish'),0)=1`+
		` AND NOT EXISTS (`+unfinishedAutomationRun+`)`)
	if err != nil || len(plans) == 0 {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return nil
	}
	nowUnix := at.Unix()
	changed := false
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		for _, plan := range plans {
			s := plan.Trigger.Schedule
			if s == nil || s.IntervalMinutes <= 0 {
				continue
			}
			if s.ExpiresAt > 0 && nowUnix >= s.ExpiresAt {
				if _, err := tx.ExecContext(ctx, "UPDATE automations SET state='paused',next_at=NULL,error='' WHERE id=? AND state='active'", plan.ID); err != nil {
					return err
				}
				changed = true
				continue
			}
			nextAt := nowUnix + int64(s.IntervalMinutes)*60
			if _, err := tx.ExecContext(ctx, "UPDATE automations SET next_at=? WHERE id=? AND state='active' AND next_at IS NULL", nextAt, plan.ID); err != nil {
				return err
			}
			changed = true
		}
		if changed {
			return store.Event(tx, model.Event{Type: "automations"})
		}
		return nil
	})
	if err == nil && changed {
		a.wakeKeepAwake()
	}
	return err
}

func (a *App) onAutomationRunFinishedLocked(run model.Run) {
	if run.AutomationID == "" || model.Active(run.Status) || run.Status == "paused" || run.ResumeAfterShutdown || run.AutoRetryAt != "" {
		return
	}
	plan, err := getAutomation(a.ctx, a.Store.ReadDB(), run.AutomationID)
	if err != nil || !plan.Enabled || plan.Trigger.Kind != "schedule" || plan.Trigger.Schedule == nil {
		return
	}
	s := plan.Trigger.Schedule
	if !s.AfterFinish || s.IntervalMinutes <= 0 {
		return
	}
	busy, err := a.automationBusy(a.ctx, plan.ID)
	if err != nil || busy {
		return
	}
	nowUnix := time.Now().Unix()
	if s.ExpiresAt > 0 && nowUnix >= s.ExpiresAt {
		if err := a.expireAutomationLocked(a.ctx, plan.ID); err != nil && a.ctx.Err() == nil {
			slog.Warn("expire finished watch automation", "automation", plan.ID, "error", err)
		}
		return
	}
	nextAt := nowUnix + int64(s.IntervalMinutes)*60
	if err := a.Store.Write(a.ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(a.ctx, "UPDATE automations SET next_at=? WHERE id=? AND state='active'", nextAt, plan.ID); err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "automations"})
	}); err != nil && a.ctx.Err() == nil {
		slog.Warn("reschedule after-finish automation", "automation", plan.ID, "error", err)
	}
}

func (a *App) enqueueWatchChannelDeliveryTx(ctx context.Context, tx *sql.Tx, run model.Run) error {
	if run.AutomationID == "" || run.ResumeAfterShutdown {
		return nil
	}
	switch run.Status {
	case "completed":
		if run.Quiet {
			return nil
		}
	case "failed", "unknown":
		if run.QuietFailure {
			return nil
		}
	default:
		return nil
	}
	// Read automation input directly so watches stopped/archived during their final
	// alerting turn still deliver that final alert to the channel.
	plan, err := store.Get[model.AutomationInput](ctx, tx, "SELECT data FROM automations WHERE id=?", run.AutomationID)
	if err != nil || !plan.DeliverToChannel || plan.Destination.Mode != "session" {
		return nil
	}
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM channel_deliveries WHERE run_id=? AND part='answer')", run.ID).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return nil
	}
	chat, err := store.Get[model.Chat](ctx, tx, "SELECT data FROM chats WHERE id=?", run.ChatID)
	if err != nil {
		return nil
	}
	target := lookupSessionChannelTarget(ctx, tx, chat, run.SessionID, nil, true)
	if target == nil {
		return nil
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO channel_deliveries(run_id,binding_id,message_id,part) VALUES(?,?,?,'answer')",
		run.ID, target.bindingID, target.messageID); err != nil {
		return err
	}
	if target.feishuMeta != nil {
		if _, err := tx.ExecContext(ctx, "INSERT INTO feishu_delivery_meta(run_id,data) VALUES(?,?) ON CONFLICT(run_id) DO UPDATE SET data=excluded.data",
			run.ID, store.JSON(target.feishuMeta)); err != nil {
			return err
		}
	} else if target.botMeta != nil {
		if _, err := tx.ExecContext(ctx, "INSERT INTO bot_channel_delivery_meta(run_id,plugin_id,data) VALUES(?,?,?) ON CONFLICT(run_id) DO UPDATE SET data=excluded.data",
			run.ID, target.botMeta.PluginID, store.JSON(target.botMeta)); err != nil {
			return err
		}
	} else if target.personalTurn != nil {
		if err := target.personalTurn.record(ctx, tx, run.ID); err != nil {
			return err
		}
	}
	return store.Event(tx, model.Event{Type: "channel-delivery", ChatID: run.ChatID, SessionID: run.SessionID})
}

func (a *App) resolveAutomationHookDirLocked(ctx context.Context, fire automationFire) string {
	plan := fire.plan
	if plan.Destination.Mode == "session" && plan.Destination.SessionID != "" {
		if session, err := store.Get[model.Session](ctx, a.Store.ReadDB(), "SELECT data FROM sessions WHERE id=?", plan.Destination.SessionID); err == nil {
			if dir := primaryScopePath(session.Scope); dir != "" {
				return dir
			}
		}
	}
	agentID := a.resolveAutomationAgentID(ctx, plan, fire.target)
	if agentID != "" {
		if agent, err := store.Get[model.Agent](ctx, a.Store.ReadDB(), "SELECT data FROM agents WHERE id=?", agentID); err == nil {
			wcID := fire.target.WorkingCopyID
			if wcID == "" {
				wcID = plan.Destination.WorkingCopyID
			}
			if wcID != "" {
				if wc, err := a.selectGroup(ctx, a.Store.ReadDB(), agent, wcID); err == nil {
					if dir := primaryScopePath(wc.Scope); dir != "" {
						return dir
					}
				}
			}
			if dir := primaryScopePath(agent.Profile.Scope); dir != "" {
				return dir
			}
		}
	}
	return ""
}

func primaryScopePath(scope model.Scope) string {
	for _, r := range scope.Roots {
		if r.ID == scope.PrimaryRootID && r.Path != "" {
			return r.Path
		}
	}
	if len(scope.Roots) > 0 {
		return scope.Roots[0].Path
	}
	return ""
}

func (a *App) launchAutomationPreRunHookLocked(ctx context.Context, fire automationFire) bool {
	if a.preRunActive == nil {
		a.preRunActive = map[string]bool{}
	}
	key := fire.plan.ID + ":" + fire.target.ID
	if a.preRunActive[key] {
		return true
	}
	cwd := a.resolveAutomationHookDirLocked(ctx, fire)
	a.preRunActive[key] = true
	a.wakeKeepAwake()
	a.wg.Go(func() {
		a.executeAutomationPreRunHook(fire, cwd, key)
	})
	return true
}

type limitedBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := len(p)
	if l.buf.Len() < l.limit {
		remain := l.limit - l.buf.Len()
		if len(p) > remain {
			l.buf.Write(p[:remain])
			l.truncated = true
		} else {
			l.buf.Write(p)
		}
	} else if len(p) > 0 {
		l.truncated = true
	}
	return n, nil
}

func (l *limitedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := strings.TrimSpace(l.buf.String())
	if l.truncated && s != "" {
		return s + "…"
	}
	return s
}

func runPreRunHookCommand(ctx context.Context, hook model.AutomationPreRunHook, cwd string, stdinJSON []byte) (exitCode int, stdout, stderr string, timedOut bool, err error) {
	timeout := time.Duration(hook.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = time.Duration(defaultPreRunHookTimeoutSeconds) * time.Second
	}
	hCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = device.Command("cmd", "/C", hook.Command)
	} else {
		cmd = device.Command("sh", "-c", hook.Command)
	}
	if cwd != "" {
		cmd.Dir = cwd
	}
	cmd.Stdin = bytes.NewReader(stdinJSON)
	outBuf := &limitedBuffer{limit: maxPreRunHookCaptureBytes}
	errBuf := &limitedBuffer{limit: maxPreRunHookCaptureBytes}
	cmd.Stdout = outBuf
	cmd.Stderr = errBuf

	managed, startErr := device.StartManaged(cmd)
	if startErr != nil {
		return -1, "", "", false, startErr
	}
	select {
	case <-managed.Done():
		waitErr := managed.Wait()
		if waitErr == nil {
			return 0, outBuf.String(), errBuf.String(), false, nil
		}
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			return exitErr.ExitCode(), outBuf.String(), errBuf.String(), false, nil
		}
		return -1, outBuf.String(), errBuf.String(), false, waitErr
	case <-hCtx.Done():
		managed.Stop(1500 * time.Millisecond)
		return -1, outBuf.String(), errBuf.String(), errors.Is(hCtx.Err(), context.DeadlineExceeded), hCtx.Err()
	}
}

func clipBytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.TrimSpace(s[:cut]) + "…"
}

func (a *App) executeAutomationPreRunHook(fire automationFire, cwd, key string) {
	hook := *fire.plan.PreRunHook
	var (
		wake       bool
		skip       bool
		skipReason string
		wakeOutput string
		failReason string
	)
	isLarkx := hook.Kind == "larkx_digest" || hook.Kind == "larkx_assistant"
	if isLarkx {
		var err error
		wakeOutput, err = a.larkxPreRunCheck(a.ctx, fire)
		if err != nil {
			failReason = err.Error()
		} else if wakeOutput == "" {
			skip = true
			skipReason = larkxEmptyBatch
		} else {
			wake = true
		}
	} else if hook.EffectiveKind() == "browser_text_changed" {
		failReason = legacyBrowserWatchRemovedMessage
	} else {
		payload, _ := json.Marshal(map[string]any{
			"automationId": fire.plan.ID,
			"name":         fire.plan.Name,
			"sessionId":    fire.plan.Destination.SessionID,
			"chatId":       fire.plan.Destination.ChatID,
			"firedAt":      time.Now().UTC().Format(time.RFC3339),
			"workingDir":   cwd,
		})
		exitCode, stdout, stderr, timedOut, runErr := runPreRunHookCommand(a.ctx, hook, cwd, payload)
		switch {
		case runErr == nil && exitCode == 0:
			wake = true
			if stdout != "" {
				wakeOutput = clipBytes(stdout, maxPreRunHookPromptBytes)
			}
		case runErr == nil && exitCode == 2:
			skip = true
			skipReason = "Pre-run check skipped (no change)"
		default:
			failReason = fmt.Sprintf("Pre-run check failed (exit %d)", exitCode)
			if timedOut {
				failReason = fmt.Sprintf("Pre-run check timed out after %ds", hook.TimeoutSeconds)
			} else if runErr != nil {
				failReason = "Pre-run check failed: " + runErr.Error()
			}
			if detail := firstNonEmpty(stderr, stdout); detail != "" {
				failReason += ": " + clipBytes(detail, 320)
			}
		}
	}

	a.mu.Lock()
	defer func() {
		a.wakeKeepAwake()
	}()
	delete(a.preRunActive, key)
	if a.closed || a.ctx.Err() != nil {
		a.mu.Unlock()
		return
	}
	plan, loadErr := getAutomation(a.ctx, a.Store.DB, fire.plan.ID)
	if loadErr != nil || !plan.Enabled {
		a.mu.Unlock()
		return
	}
	if isLarkx && (plan.NextAt != fire.plan.NextAt || !reflect.DeepEqual(plan.AutomationInput, fire.plan.AutomationInput)) {
		a.mu.Unlock()
		return
	}
	fire.plan = plan
	afterFinish := plan.Trigger.Schedule != nil && plan.Trigger.Schedule.AfterFinish && plan.Trigger.Schedule.IntervalMinutes > 0
	nextOnDone := fire.nextAt
	if afterFinish {
		nextOnDone = time.Now().Unix() + int64(plan.Trigger.Schedule.IntervalMinutes)*60
	}

	var failureNotice string
	switch {
	case wake:
		if wakeOutput != "" {
			fire.preRunOutput = clipBytes(wakeOutput, maxPreRunHookPromptBytes)
		}
		if afterFinish {
			fire.nextAt = 0
		}
		if err := a.sendAutomationLocked(a.ctx, fire); err != nil {
			reason := err.Error()
			if errors.Is(err, sql.ErrNoRows) {
				reason = "The selected Chat, Agent, Session, or directory is unavailable"
			}
			var refusal *Error
			pause := (errors.As(err, &refusal) || errors.Is(err, sql.ErrNoRows)) && len(plan.EffectiveTargets()) == 1
			fire.nextAt = nextOnDone
			_ = a.recordAutomationOutcome(a.ctx, fire, "failed", reason, pause)
			failureNotice = reason
		}
	case skip:
		// Zero-token skip: mark already read (done=1), no unread dot, no notification.
		fire.markDone = true
		fire.nextAt = nextOnDone
		if err := a.recordAutomationOutcome(a.ctx, fire, "skipped", skipReason, false); err != nil {
			slog.Warn("record skipped pre-run hook", "automation", plan.ID, "error", err)
		} else {
			_ = a.Store.Write(a.ctx, func(tx *sql.Tx) error {
				return store.Event(tx, model.Event{Type: "automations"})
			})
		}
	default:
		fire.nextAt = nextOnDone
		if err := a.recordAutomationOutcome(a.ctx, fire, "failed", failReason, false); err != nil {
			slog.Warn("record failed pre-run hook", "automation", plan.ID, "error", err)
		} else {
			_ = a.Store.Write(a.ctx, func(tx *sql.Tx) error {
				return store.Event(tx, model.Event{Type: "automations"})
			})
		}
		failureNotice = failReason
	}
	a.mu.Unlock()

	if failureNotice != "" {
		_, _ = a.sendSessionNotification(a.ctx, plan.Destination.ChatID, plan.Destination.SessionID, "", plan.Name, failureNotice, "error")
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// --- Scoped Agent Run Notification & Silence CLI ---

const (
	maxNotificationBadgeRunes        = 48
	maxNotificationMetaItems         = 6
	maxNotificationMetaItemRunes     = 64
	maxNotificationActions           = 6
	maxNotificationActionIDRunes     = 64
	maxNotificationActionLabelRunes  = 48
	maxNotificationActionReplyRunes  = 2000
	maxNotificationPayloadLabelRunes = 80
	maxNotificationPayloadTextRunes  = 8000
)

type RunNotifyInput struct {
	Follow   string                     `json:"follow,omitempty"`
	Revision string                     `json:"revision,omitempty"`
	Evidence string                     `json:"evidence,omitempty"`
	Resource string                     `json:"resource,omitempty"`
	CheckAt  int64                      `json:"checkAt,omitempty"`
	Title    string                     `json:"title,omitempty"`
	Body     string                     `json:"body,omitempty"`
	Key      string                     `json:"key,omitempty"`
	Error    bool                       `json:"error,omitempty"`
	Inline   bool                       `json:"inline,omitempty"`
	Badge    string                     `json:"badge,omitempty"`
	Meta     []string                   `json:"meta,omitempty"`
	Payload  *model.NotificationPayload `json:"payload,omitempty"`
	Actions  []model.NotificationAction `json:"actions,omitempty"`
}

func normalizeNotificationMeta(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		if utf8.RuneCountInString(trimmed) > maxNotificationMetaItemRunes {
			return nil, invalid("Notification metadata item is too long")
		}
		out = append(out, trimmed)
		if len(out) > maxNotificationMetaItems {
			return nil, invalid("Too many notification metadata items (max 6)")
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func normalizeNotificationPayload(in *model.NotificationPayload) (*model.NotificationPayload, error) {
	if in == nil {
		return nil, nil
	}
	text := strings.TrimSpace(in.Text)
	label := strings.TrimSpace(in.Label)
	if text == "" {
		if label != "" {
			return nil, invalid("Notification payload text is required when payload label is set")
		}
		return nil, nil
	}
	if utf8.RuneCountInString(label) > maxNotificationPayloadLabelRunes {
		return nil, invalid("Notification payload label is too long")
	}
	if utf8.RuneCountInString(text) > maxNotificationPayloadTextRunes {
		return nil, invalid("Notification payload text is too long")
	}
	out := &model.NotificationPayload{
		Label: label,
		Text:  text,
	}
	if in.Editable != nil {
		v := *in.Editable
		out.Editable = &v
	}
	return out, nil
}

func normalizeNotificationActions(raw []model.NotificationAction) ([]model.NotificationAction, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if len(raw) > maxNotificationActions {
		return nil, invalid("Too many notification actions (max 6)")
	}
	out := make([]model.NotificationAction, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for idx, a := range raw {
		label := strings.TrimSpace(a.Label)
		id := strings.TrimSpace(a.ID)
		reply := strings.TrimSpace(a.Reply)
		if label == "" && id == "" {
			continue
		}
		if label == "" {
			label = id
		}
		if id == "" {
			id = fmt.Sprintf("action-%d", idx+1)
		}
		if utf8.RuneCountInString(id) > maxNotificationActionIDRunes || strings.ContainsAny(id, "\r\n\x00") {
			return nil, invalid("Invalid notification action ID")
		}
		if utf8.RuneCountInString(label) > maxNotificationActionLabelRunes {
			return nil, invalid("Notification action label is too long")
		}
		if utf8.RuneCountInString(reply) > maxNotificationActionReplyRunes {
			return nil, invalid("Notification action reply is too long")
		}
		if seen[id] {
			return nil, invalid("Duplicate notification action ID")
		}
		seen[id] = true
		style := strings.ToLower(strings.TrimSpace(a.Style))
		switch style {
		case "", "primary", "default", "danger", "subtle":
		default:
			return nil, invalid("Notification action style must be primary, default, danger, or subtle")
		}
		out = append(out, model.NotificationAction{
			ID:    id,
			Label: label,
			Reply: reply,
			Style: style,
		})
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

type RunNotifyResult struct {
	FollowUps    []model.AutomationFollowUp `json:"followUps,omitempty"`
	Notified     bool                       `json:"notified"`
	Promoted     bool                       `json:"promoted,omitempty"`
	Deduplicated bool                       `json:"deduplicated,omitempty"`
	Suppressed   bool                       `json:"suppressed,omitempty"`
	Reason       string                     `json:"reason,omitempty"`
}

const silentNotifySuppressedReason = "Automation notifyPolicy is silent (errors only)"

type RunSilenceResult struct {
	Silenced bool `json:"silenced"`
}

func (a *App) isSilentAutomation(ctx context.Context, automationID string) bool {
	if automationID == "" || a.Store == nil {
		return false
	}
	plan, err := store.Get[model.AutomationInput](ctx, a.Store.ReadDB(), "SELECT data FROM automations WHERE id=?", automationID)
	if err != nil {
		return false
	}
	return plan.EffectiveNotifyPolicy() == "silent"
}

func (a *App) promoteActionableRunLocked(ctx context.Context, owner *execution) bool {
	if owner == nil || owner.run.AutomationID == "" || !owner.run.Quiet {
		return false
	}
	if a.isSilentAutomation(ctx, owner.run.AutomationID) {
		return false
	}
	owner.notifyCalled = true
	owner.silenceRequested = false
	owner.run.Quiet = false
	owner.dirty = true
	return true
}

func (a *App) RunNotifyCLI(ctx context.Context, authHeader string, input RunNotifyInput) (RunNotifyResult, error) {
	owner := a.activeExecutionByToken(authHeader)
	if owner == nil {
		return RunNotifyResult{}, &Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"}
	}
	title := strings.TrimSpace(input.Title)
	body := strings.TrimSpace(input.Body)
	key := strings.TrimSpace(input.Key)
	badge := strings.TrimSpace(input.Badge)
	if utf8.RuneCountInString(title) > maxScriptTitleRunes {
		return RunNotifyResult{}, invalid("Notification title is too long")
	}
	if utf8.RuneCountInString(body) > maxScriptBodyRunes {
		return RunNotifyResult{}, invalid("Notification body is too long")
	}
	if utf8.RuneCountInString(badge) > maxNotificationBadgeRunes {
		return RunNotifyResult{}, invalid("Notification badge is too long")
	}
	if len(key) > 160 || strings.ContainsAny(key, "\r\n\x00") {
		return RunNotifyResult{}, invalid("Invalid deduplication key")
	}
	meta, err := normalizeNotificationMeta(input.Meta)
	if err != nil {
		return RunNotifyResult{}, err
	}
	payload, err := normalizeNotificationPayload(input.Payload)
	if err != nil {
		return RunNotifyResult{}, err
	}
	actions, err := normalizeNotificationActions(input.Actions)
	if err != nil {
		return RunNotifyResult{}, err
	}

	owner.mu.Lock()
	if owner.finished || owner.ctx.Err() != nil {
		owner.mu.Unlock()
		return RunNotifyResult{}, conflict("Run is no longer active")
	}
	if input.Follow != "" {
		defer owner.mu.Unlock()
		if input.Follow == "open" && !input.Error && a.isSilentAutomation(ctx, owner.run.AutomationID) {
			return RunNotifyResult{Notified: false, Suppressed: true, Reason: silentNotifySuppressedReason}, nil
		}
		input.Key = key
		input.Title = title
		input.Body = body
		return a.followNotification(ctx, owner, input, model.ScriptNotification{ID: ID(), Title: title, Body: body, Badge: badge, Meta: meta, Payload: payload, Actions: actions, Inline: input.Inline, Severity: "info", CreatedAt: now()})
	}
	if !input.Error && a.isSilentAutomation(ctx, owner.run.AutomationID) {
		owner.mu.Unlock()
		return RunNotifyResult{Notified: false, Suppressed: true, Reason: silentNotifySuppressedReason}, nil
	}
	owner.notifyCalled = true
	owner.silenceRequested = false
	promoted := false
	if owner.run.Quiet {
		owner.run.Quiet = false
		owner.dirty = true
		promoted = true
	}
	sessionID := owner.session.ID
	sessionTitle := strings.TrimSpace(owner.session.Title)
	if title == "" && body == "" && payload == nil && len(actions) == 0 {
		owner.run.NotifyPromoted = true
		owner.dirty = true
		owner.mu.Unlock()
		return RunNotifyResult{Notified: true, Promoted: promoted}, nil
	}
	owner.mu.Unlock()

	var dedupeAt time.Time
	if key != "" {
		dedupeAt = time.Now()
		a.mu.Lock()
		if a.sessionNotifyKeys == nil {
			a.sessionNotifyKeys = map[string]map[string]time.Time{}
		}
		seen := a.sessionNotifyKeys[sessionID]
		for k, ts := range seen {
			if dedupeAt.Sub(ts) > sessionNotifyDedupeTTL {
				delete(seen, k)
			}
		}
		if _, exists := seen[key]; exists {
			a.mu.Unlock()
			return RunNotifyResult{Notified: false, Promoted: promoted, Deduplicated: true}, nil
		}
		if seen == nil {
			seen = map[string]time.Time{}
			a.sessionNotifyKeys[sessionID] = seen
		}
		seen[key] = dedupeAt
		a.mu.Unlock()
	}
	rollbackDedupe := func() {
		if key == "" {
			return
		}
		a.mu.Lock()
		if seen := a.sessionNotifyKeys[sessionID]; seen != nil && seen[key].Equal(dedupeAt) {
			delete(seen, key)
		}
		a.mu.Unlock()
	}
	if title == "" {
		if sessionTitle != "" {
			title = sessionTitle
		} else {
			title = "Watch alert"
		}
	}
	severity := "info"
	if input.Error {
		severity = "error"
	}
	notice := model.ScriptNotification{
		ID:        ID(),
		Title:     title,
		Body:      body,
		Inline:    input.Inline,
		Severity:  severity,
		CreatedAt: now(),
		Badge:     badge,
		Meta:      meta,
		Payload:   payload,
		Actions:   actions,
	}

	owner.mu.Lock()
	if owner.finished || owner.ctx.Err() != nil {
		owner.mu.Unlock()
		rollbackDedupe()
		return RunNotifyResult{}, conflict("Run is no longer active")
	}
	next := owner.run
	next.CustomNotified = true
	next.Notifications = append(append([]model.ScriptNotification(nil), owner.run.Notifications...), notice)
	if len(next.Notifications) > maxRunNotifications {
		var tracked bool
		err = a.Store.ReadDB().QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM automation_followups WHERE run_id=? AND data->>'$.noticeId'=?)", next.ID, next.Notifications[0].ID).Scan(&tracked)
		if err != nil || tracked {
			owner.mu.Unlock()
			rollbackDedupe()
			return RunNotifyResult{}, conflict("Notification limit reached")
		}
		next.Notifications = next.Notifications[len(next.Notifications)-maxRunNotifications:]
	}
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		if err := owner.saveRunSnapshotTx(tx, &next); err != nil {
			return err
		}
		if len(actions) > 0 || input.Error {
			if err := resurfaceSnoozedForRunTx(ctx, tx, next); err != nil {
				return err
			}
		}
		return store.Event(tx, model.Event{
			Type:               "script-notification",
			ChatID:             owner.session.ChatID,
			SessionID:          owner.session.ID,
			RunID:              owner.run.ID,
			ScriptNotification: &notice,
		})
	})
	if err != nil {
		owner.dirty = true
		owner.mu.Unlock()
		rollbackDedupe()
		return RunNotifyResult{}, err
	}
	owner.run.CustomNotified = true
	owner.run.Notifications = next.Notifications
	owner.run.Items = next.Items
	owner.syncCheckpointsLocked(time.Now())
	owner.mu.Unlock()
	return RunNotifyResult{Notified: true, Promoted: promoted}, nil
}

func (a *App) RunSilenceCLI(_ context.Context, authHeader string) (RunSilenceResult, error) {
	owner := a.activeExecutionByToken(authHeader)
	if owner == nil {
		return RunSilenceResult{}, &Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"}
	}
	owner.mu.Lock()
	defer owner.mu.Unlock()
	if owner.finished || owner.ctx.Err() != nil {
		return RunSilenceResult{}, conflict("Run is no longer active")
	}
	if owner.notifyCalled {
		return RunSilenceResult{}, conflict("Cannot silence a run after notify was already called")
	}
	owner.silenceRequested = true
	return RunSilenceResult{Silenced: true}, nil
}

// --- Scoped Session Watch CLI (backed by Automations with SessionBound=true) ---

type WatchCreateInput struct {
	Name                 string `json:"name"`
	Prompt               string `json:"prompt"`
	IntervalMinutes      int    `json:"intervalMinutes"`
	AfterFinish          *bool  `json:"afterFinish,omitempty"`
	TTLMinutes           int    `json:"ttlMinutes,omitempty"`
	ExpiresAt            int64  `json:"expiresAt,omitempty"`
	PreRunCommand        string `json:"preRunCommand,omitempty"`
	PreRunTimeoutSeconds int    `json:"preRunTimeoutSeconds,omitempty"`
	NotifyPolicy         string `json:"notifyPolicy,omitempty"`
	DeliverToChannel     bool   `json:"deliverToChannel,omitempty"`
}

type WatchUpdateInput struct {
	Name                 *string `json:"name,omitempty"`
	Prompt               *string `json:"prompt,omitempty"`
	IntervalMinutes      *int    `json:"intervalMinutes,omitempty"`
	AfterFinish          *bool   `json:"afterFinish,omitempty"`
	TTLMinutes           *int    `json:"ttlMinutes,omitempty"`
	ExpiresAt            *int64  `json:"expiresAt,omitempty"`
	PreRunCommand        *string `json:"preRunCommand,omitempty"`
	PreRunTimeoutSeconds *int    `json:"preRunTimeoutSeconds,omitempty"`
	ClearPreRun          bool    `json:"clearPreRun,omitempty"`
	NotifyPolicy         *string `json:"notifyPolicy,omitempty"`
	DeliverToChannel     *bool   `json:"deliverToChannel,omitempty"`
	Enabled              *bool   `json:"enabled,omitempty"`
}

func (a *App) requireChannelWatchPermission(ctx context.Context, _ string, runID string) error {
	if runID == "" {
		return nil
	}
	if meta, err := store.Get[feishuDeliveryMeta](ctx, a.Store.ReadDB(), "SELECT data FROM feishu_delivery_meta WHERE run_id=?", runID); err == nil {
		a.mu.Lock()
		_, cfg := a.findFeishuBotLocked(meta.BotID)
		allowed := cfg != nil && meta.RemoteUserID != "" && isFeishuAdmin(*cfg, cfg.Settings, meta.RemoteUserID)
		a.mu.Unlock()
		if !allowed {
			return &Error{Status: http.StatusForbidden, Message: "Only bot admins can manage session watches in Feishu chats"}
		}
		return nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}

	meta, err := store.Get[botDeliveryMeta](ctx, a.Store.ReadDB(), "SELECT data FROM bot_channel_delivery_meta WHERE run_id=?", runID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	bots, err := a.loadBotChannelBots(ctx, a.Store.ReadDB(), meta.PluginID)
	if err != nil {
		return err
	}
	var allowed bool
	for _, cfg := range bots {
		if cfg.ID == meta.BotID {
			allowed = meta.RemoteUserID != "" && isBotAdmin(cfg, cfg.Settings, meta.RemoteUserID)
			break
		}
	}
	if !allowed {
		return &Error{Status: http.StatusForbidden, Message: "Only bot admins can manage session watches in messaging channel chats"}
	}
	return nil
}

func (a *App) requireWritableWatchExecution(ctx context.Context, authHeader string) (*execution, error) {
	owner := a.activeExecutionByToken(authHeader)
	if owner == nil {
		return nil, &Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"}
	}
	if a.isOperatorIsolatedExecution(ctx, owner) {
		return nil, &Error{Status: http.StatusForbidden, Message: "Session watches are unavailable in external or shared sessions"}
	}
	owner.mu.Lock()
	ro := a.isReadOnlyExecutionLocked(ctx, owner)
	chatID := owner.session.ChatID
	runID := owner.run.ID
	owner.mu.Unlock()
	if ro {
		return nil, &Error{Status: http.StatusForbidden, Message: "Session watches cannot be modified in read-only mode"}
	}
	if err := a.requireChannelWatchPermission(ctx, chatID, runID); err != nil {
		return nil, err
	}
	return owner, nil
}

func isSessionWatchOwnedBy(plan model.Automation, sessionID string) bool {
	return plan.SessionBound && plan.Destination.Mode == "session" && plan.Destination.SessionID == sessionID
}

func (a *App) ListSessionWatchesCLI(ctx context.Context, authHeader string) ([]model.Automation, error) {
	owner := a.activeExecutionByToken(authHeader)
	if owner == nil {
		return nil, &Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"}
	}
	all, err := store.List[model.Automation](ctx, a.Store.ReadDB(), automationProjection+automationRecentRuns+automationFrom+
		` AND coalesce(json_extract(a.data,'$.sessionBound'),0)=1`+
		` AND json_extract(a.data,'$.destination.mode')='session'`+
		` AND json_extract(a.data,'$.destination.sessionId')=? ORDER BY a.rowid DESC`, owner.session.ID)
	if err != nil {
		return nil, err
	}
	if all == nil {
		all = []model.Automation{}
	}
	return all, nil
}

func (a *App) requestWatchPreRunApproval(ctx context.Context, owner *execution, name, command string) error {
	owner.mu.Lock()
	run, prov, scope := owner.run, owner.provider, owner.session.Scope
	owner.mu.Unlock()
	if a.isFullAccessRun(ctx, prov, scope, run) {
		return nil
	}
	detail := fmt.Sprintf("Allow watch %q to execute this pre-run check command on each cycle?\n\n%s", name, command)
	ans, err := owner.Ask(ctx, model.Request{
		ID:        ID(),
		RunID:     owner.run.ID,
		ChatID:    owner.session.ChatID,
		SessionID: owner.session.ID,
		Kind:      "approval",
		Title:     "Approve watch pre-run check",
		Detail:    detail,
		AllowOnce: &model.Answer{Allow: true},
		NoTimeout: true,
		Status:    "pending",
	})
	if err != nil {
		return err
	}
	if !ans.Allow {
		return &Error{Status: http.StatusForbidden, Message: "User declined the watch pre-run check command"}
	}
	return nil
}

func resolveWatchExpiry(nowTime time.Time, ttlMinutes int, expiresAt int64) (int64, error) {
	if ttlMinutes != 0 && expiresAt != 0 {
		return 0, invalid("Specify either ttlMinutes or expiresAt, not both")
	}
	if expiresAt < 0 || ttlMinutes < 0 {
		return 0, invalid("Watch expiration must be positive")
	}
	if expiresAt > 0 {
		maxAt := nowTime.Add(time.Duration(maxSessionWatchTTLMinutes) * time.Minute).Unix()
		if expiresAt <= nowTime.Unix() {
			return 0, invalid("Watch expiration must be in the future")
		}
		if expiresAt > maxAt {
			return 0, invalid("Session watch expiration can be at most 7 days ahead")
		}
		return expiresAt, nil
	}
	if ttlMinutes == 0 {
		ttlMinutes = defaultSessionWatchTTLMinutes
	}
	if ttlMinutes > maxSessionWatchTTLMinutes {
		return 0, invalid(fmt.Sprintf("Session watch TTL can be at most %d minutes (7 days)", maxSessionWatchTTLMinutes))
	}
	return nowTime.Add(time.Duration(ttlMinutes) * time.Minute).Unix(), nil
}

func (a *App) CreateSessionWatchCLI(ctx context.Context, authHeader string, input WatchCreateInput) (model.Automation, error) {
	owner, err := a.requireWritableWatchExecution(ctx, authHeader)
	if err != nil {
		return model.Automation{}, err
	}
	existing, err := a.ListSessionWatchesCLI(ctx, authHeader)
	if err != nil {
		return model.Automation{}, err
	}
	activeCount := 0
	for _, w := range existing {
		if w.Enabled {
			activeCount++
		}
	}
	if activeCount >= maxSessionWatchesPerSession {
		return model.Automation{}, conflict(fmt.Sprintf("This session already has %d active watches; stop or pause one first", maxSessionWatchesPerSession))
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		name = strings.TrimSpace(owner.session.Title)
	}
	if name == "" {
		name = "Session watch"
	}
	if utf8.RuneCountInString(name) > 80 {
		name = string([]rune(name)[:80])
	}
	interval := input.IntervalMinutes
	if interval == 0 {
		interval = 3
	}
	afterFinish := true
	if input.AfterFinish != nil {
		afterFinish = *input.AfterFinish
	}
	expiresAt, err := resolveWatchExpiry(time.Now(), input.TTLMinutes, input.ExpiresAt)
	if err != nil {
		return model.Automation{}, err
	}
	notifyPolicy := strings.TrimSpace(input.NotifyPolicy)
	if notifyPolicy == "" {
		notifyPolicy = "actionable"
	}
	var hook *model.AutomationPreRunHook
	cmd := strings.TrimSpace(input.PreRunCommand)
	if cmd != "" {
		hook, err = normalizeAutomationPreRunHook(&model.AutomationPreRunHook{
			Command:        cmd,
			TimeoutSeconds: input.PreRunTimeoutSeconds,
		})
		if err != nil {
			return model.Automation{}, err
		}
		if err := a.requestWatchPreRunApproval(ctx, owner, name, hook.Command); err != nil {
			return model.Automation{}, err
		}
	}
	noWorkItem := false
	return a.SaveAutomation(ctx, "", model.AutomationInput{
		Name:   name,
		Prompt: input.Prompt,
		Trigger: model.AutomationTrigger{
			Kind: "schedule",
			Schedule: &model.AutomationSchedule{
				IntervalMinutes: interval,
				AfterFinish:     afterFinish,
				ExpiresAt:       expiresAt,
			},
		},
		Destination: model.AutomationDestination{
			Mode:      "session",
			SessionID: owner.session.ID,
			ChatID:    owner.session.ChatID,
			AgentID:   owner.session.AgentID,
		},
		PreRunHook:       hook,
		SessionBound:     true,
		DeliverToChannel: input.DeliverToChannel,
		NotifyPolicy:     notifyPolicy,
		WorkItem:         &noWorkItem,
	})
}

func (a *App) UpdateSessionWatchCLI(ctx context.Context, authHeader, id string, input WatchUpdateInput) (model.Automation, error) {
	owner, err := a.requireWritableWatchExecution(ctx, authHeader)
	if err != nil {
		return model.Automation{}, err
	}
	id = strings.TrimSpace(id)
	plan, err := a.Automation(ctx, id)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !isSessionWatchOwnedBy(plan, owner.session.ID)) {
		return model.Automation{}, notFound("Session watch not found")
	}
	if err != nil {
		return model.Automation{}, err
	}
	next := plan.AutomationInput
	if next.Trigger.Schedule == nil {
		next.Trigger.Schedule = &model.AutomationSchedule{IntervalMinutes: 3, AfterFinish: true}
	} else {
		cp := *next.Trigger.Schedule
		next.Trigger.Schedule = &cp
	}
	if input.Name != nil {
		next.Name = strings.TrimSpace(*input.Name)
	}
	if input.Prompt != nil {
		next.Prompt = strings.TrimSpace(*input.Prompt)
	}
	if input.IntervalMinutes != nil {
		next.Trigger.Schedule.IntervalMinutes = *input.IntervalMinutes
	}
	if input.AfterFinish != nil {
		next.Trigger.Schedule.AfterFinish = *input.AfterFinish
	}
	if input.TTLMinutes != nil || input.ExpiresAt != nil {
		ttl := 0
		if input.TTLMinutes != nil {
			ttl = *input.TTLMinutes
		}
		exp := int64(0)
		if input.ExpiresAt != nil {
			exp = *input.ExpiresAt
		}
		resolved, err := resolveWatchExpiry(time.Now(), ttl, exp)
		if err != nil {
			return model.Automation{}, err
		}
		next.Trigger.Schedule.ExpiresAt = resolved
	}
	if input.NotifyPolicy != nil {
		next.NotifyPolicy = strings.TrimSpace(*input.NotifyPolicy)
	}
	if input.DeliverToChannel != nil {
		next.DeliverToChannel = *input.DeliverToChannel
	}
	wantCmd := input.PreRunCommand != nil && strings.TrimSpace(*input.PreRunCommand) != ""
	if input.ClearPreRun && wantCmd {
		return model.Automation{}, invalid("Cannot combine clearPreRun with a pre-run command")
	}
	switch {
	case input.ClearPreRun:
		next.PreRunHook = nil
	case input.PreRunCommand != nil:
		cmd := strings.TrimSpace(*input.PreRunCommand)
		if cmd == "" {
			next.PreRunHook = nil
		} else {
			timeout := 0
			if input.PreRunTimeoutSeconds != nil {
				timeout = *input.PreRunTimeoutSeconds
			} else if next.PreRunHook != nil {
				timeout = next.PreRunHook.TimeoutSeconds
			}
			hook, err := normalizeAutomationPreRunHook(&model.AutomationPreRunHook{Command: cmd, TimeoutSeconds: timeout})
			if err != nil {
				return model.Automation{}, err
			}
			prevCmd := ""
			if plan.PreRunHook != nil && plan.PreRunHook.EffectiveKind() == "command" {
				prevCmd = plan.PreRunHook.Command
			}
			if hook.Command != prevCmd {
				if err := a.requestWatchPreRunApproval(ctx, owner, next.Name, hook.Command); err != nil {
					return model.Automation{}, err
				}
			}
			next.PreRunHook = hook
		}
	case input.PreRunTimeoutSeconds != nil && next.PreRunHook != nil:
		cp := *next.PreRunHook
		cp.TimeoutSeconds = *input.PreRunTimeoutSeconds
		hook, err := normalizeAutomationPreRunHook(&cp)
		if err != nil {
			return model.Automation{}, err
		}
		next.PreRunHook = hook
	}
	saved, err := a.SaveAutomation(ctx, id, next)
	if err != nil {
		return model.Automation{}, err
	}
	if input.Enabled != nil && saved.Enabled != *input.Enabled {
		if err := a.SetAutomationEnabled(ctx, id, *input.Enabled); err != nil {
			return model.Automation{}, err
		}
		saved, err = a.Automation(ctx, id)
	}
	return saved, err
}

func (a *App) ArchiveSessionWatchCLI(ctx context.Context, authHeader, id string) error {
	owner, err := a.requireWritableWatchExecution(ctx, authHeader)
	if err != nil {
		return err
	}
	id = strings.TrimSpace(id)
	plan, err := a.Automation(ctx, id)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !isSessionWatchOwnedBy(plan, owner.session.ID)) {
		return notFound("Session watch not found")
	}
	if err != nil {
		return err
	}
	return a.ArchiveAutomation(ctx, id)
}
