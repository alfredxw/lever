package app

import (
	"context"
	"log/slog"
	"strings"

	"lever/internal/analytics"
	"lever/internal/model"
)

type analyticsSurfaceKey struct{}

// WithAnalyticsSurface tags a request context with the calling client surface
// (e.g. desktop, web, cli, remote_lan, remote_cloud) without altering signatures.
func WithAnalyticsSurface(ctx context.Context, surface analytics.Surface) context.Context {
	if !surface.Valid() {
		return ctx
	}
	return context.WithValue(ctx, analyticsSurfaceKey{}, surface)
}

func analyticsSurfaceFromContext(ctx context.Context) analytics.Surface {
	if ctx == nil {
		return ""
	}
	if s, ok := ctx.Value(analyticsSurfaceKey{}).(analytics.Surface); ok && s.Valid() {
		return s
	}
	return ""
}

type runAnalyticsMeta struct {
	feature  analytics.Feature
	trigger  analytics.Trigger
	surface  analytics.Surface
	mode     analytics.RunMode
	delivery analytics.Delivery
}

// StartAnalytics initializes optional PostHog telemetry for this host backend.
// Non-packaged and development builds stay completely disabled.
func (a *App) StartAnalytics(opts analytics.Options) {
	if opts.DataDir == "" && opts.StatePath == "" {
		opts.DataDir = a.Store.Dir
	}
	if opts.Version == "" {
		opts.Version = a.Version
	}
	if !opts.ExistingInstance {
		var hasRuns bool
		if err := a.Store.DB.QueryRowContext(a.ctx, "SELECT EXISTS(SELECT 1 FROM runs LIMIT 1)").Scan(&hasRuns); err == nil {
			opts.ExistingInstance = hasRuns
		}
	}
	svc, err := analytics.Open(opts)
	if err != nil {
		slog.Warn("disable analytics after load failure", "error", err)
	}
	a.mu.Lock()
	prev := a.analytics
	a.analytics = svc
	a.mu.Unlock()
	if prev != nil {
		prev.Close()
	}
}

// DisableAnalytics stops and clears telemetry if a running backend transitions
// into development mode (for example when a Vite dev origin attaches).
func (a *App) DisableAnalytics() {
	a.mu.Lock()
	prev := a.analytics
	a.analytics = nil
	a.mu.Unlock()
	if prev != nil {
		prev.Close()
	}
}

// Analytics returns the active telemetry service, or nil when disabled.
func (a *App) Analytics() *analytics.Service {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.analytics
}

// AnalyticsPreferences returns host-level telemetry preferences for the UI.
func (a *App) AnalyticsPreferences() model.AnalyticsPreferences {
	prefs := a.Analytics().Preferences()
	return model.AnalyticsPreferences{
		Enabled:    prefs.Enabled,
		NoticeSeen: prefs.NoticeSeen,
		Available:  prefs.Available,
	}
}

// SetAnalyticsEnabled saves the user's consent choice and marks the notice seen.
func (a *App) SetAnalyticsEnabled(enabled bool) (model.AnalyticsPreferences, error) {
	svc := a.Analytics()
	if svc == nil {
		return model.AnalyticsPreferences{NoticeSeen: true}, nil
	}
	prefs, err := svc.SetEnabled(enabled)
	return model.AnalyticsPreferences{
		Enabled:    prefs.Enabled,
		NoticeSeen: prefs.NoticeSeen,
		Available:  prefs.Available,
	}, err
}

// RecordAnalyticsAction records a discrete product milestone if telemetry is enabled.
func (a *App) RecordAnalyticsAction(action analytics.Action) {
	a.Analytics().ActionCompleted(action)
}

func (a *App) recordRunAcceptedLocked(ctx context.Context, run model.Run, session model.Session, origin sendOrigin) {
	meta := classifyAcceptedRun(ctx, run, session, origin)
	if a.runAnalytics == nil {
		a.runAnalytics = make(map[string]runAnalyticsMeta)
	}
	if len(a.runAnalytics) > 4096 {
		clear(a.runAnalytics)
	}
	a.runAnalytics[run.ID] = meta

	if a.analytics == nil {
		return
	}
	if origin.task != nil {
		a.analytics.ActionCompleted(analytics.ActionTaskDispatched)
	}
	if meta.trigger == analytics.TriggerUser && run.Operation == "topic" && run.ComparisonID == "" {
		a.analytics.ActionCompleted(analytics.ActionTopicCreated)
	}
}

func (a *App) startExecutionAnalyticsLocked(e *execution) {
	if a.analytics == nil {
		delete(a.runAnalytics, e.run.ID)
		return
	}
	meta, ok := a.runAnalytics[e.run.ID]
	delete(a.runAnalytics, e.run.ID)
	if !ok {
		meta = deriveRunMeta(e.run, e.session)
	}
	modelID := strings.TrimSpace(e.run.Selection.Model)
	if modelID == "" {
		modelID = strings.TrimSpace(e.session.Selection.Model)
	}
	e.analyticsRun = a.analytics.StartRun(analytics.RunSpec{
		Feature:        meta.feature,
		Runtime:        analytics.ClassifyRuntime(e.provider.Type, e.provider.PluginID),
		Model:          modelID,
		Trigger:        meta.trigger,
		Surface:        meta.surface,
		Mode:           meta.mode,
		Delivery:       meta.delivery,
		Handoff:        e.run.Handoff,
		AutoRetryCount: e.run.AutoRetryCount,
	})
}

func finishExecutionAnalytics(e *execution, runErr error) {
	e.mu.Lock()
	handle := e.analyticsRun
	status := e.run.Status
	errText := e.run.Error
	retryCount := e.run.AutoRetryCount
	e.mu.Unlock()

	var outcome analytics.Outcome
	var code analytics.ErrorCode
	switch status {
	case "completed":
		outcome = analytics.OutcomeCompleted
	case "failed":
		outcome = analytics.OutcomeFailed
		reason, _ := ClassifyRunError(errText)
		code = analytics.ClassifyError(runErr, reason)
	case "interrupted":
		outcome = analytics.OutcomeInterrupted
	case "paused":
		outcome = analytics.OutcomePaused
	default:
		outcome = analytics.OutcomeUnknown
	}
	handle.Finish(outcome, retryCount, code)
}

func classifyAcceptedRun(ctx context.Context, run model.Run, session model.Session, origin sendOrigin) runAnalyticsMeta {
	delivery := classifyDelivery(run.Delivery, run.SteerRunID)
	mode := classifyRunMode(run, session)
	switch {
	case origin.idleCompaction:
		return runAnalyticsMeta{
			feature:  analytics.FeatureChat,
			trigger:  analytics.TriggerCompaction,
			surface:  analytics.SurfaceInternal,
			mode:     mode,
			delivery: delivery,
		}
	case origin.autoRetry:
		return runAnalyticsMeta{
			feature:  featureForMode(mode),
			trigger:  analytics.TriggerAutoRetry,
			surface:  analytics.SurfaceInternal,
			mode:     mode,
			delivery: delivery,
		}
	case origin.automation != nil || origin.taskQueue != nil || origin.triage != nil || run.AutomationID != "" || run.MemoryReview == "auto":
		return runAnalyticsMeta{
			feature:  analytics.FeatureAutomation,
			trigger:  analytics.TriggerAutomation,
			surface:  analytics.SurfaceAutomation,
			mode:     mode,
			delivery: delivery,
		}
	case origin.localDelegation || origin.remoteDelegation != nil || origin.delegationWake != nil || origin.parentRunID != "" || run.LocalDelegation || session.ParentRunID != "" || session.DelegatedFrom != nil:
		return runAnalyticsMeta{
			feature:  analytics.FeatureDelegation,
			trigger:  analytics.TriggerDelegation,
			surface:  analytics.SurfaceDelegation,
			mode:     analytics.ModeDelegation,
			delivery: delivery,
		}
	case origin.channel != nil || origin.feishu != nil || origin.personal != nil || run.Channel != nil || session.Channel != nil:
		surface := analytics.SurfaceLarkBot
		if origin.personal != nil || (session.Channel != nil && strings.Contains(session.Channel.Channel, "larkx")) {
			surface = analytics.SurfaceLarkx
		}
		return runAnalyticsMeta{
			feature:  analytics.FeatureChannel,
			trigger:  analytics.TriggerChannel,
			surface:  surface,
			mode:     mode,
			delivery: delivery,
		}
	case origin.remote != nil:
		surface := analytics.SurfaceRemoteCloud
		if origin.remote.scope.SpaceID == PeerCommandSpace || origin.remote.scope.HubID == "" {
			surface = analytics.SurfaceRemoteLAN
		}
		return runAnalyticsMeta{
			feature:  featureForMode(mode),
			trigger:  analytics.TriggerUser,
			surface:  surface,
			mode:     mode,
			delivery: delivery,
		}
	default:
		surface := analyticsSurfaceFromContext(ctx)
		if surface == "" {
			surface = analytics.SurfaceDesktop
		}
		return runAnalyticsMeta{
			feature:  featureForMode(mode),
			trigger:  analytics.TriggerUser,
			surface:  surface,
			mode:     mode,
			delivery: delivery,
		}
	}
}

func deriveRunMeta(run model.Run, session model.Session) runAnalyticsMeta {
	delivery := classifyDelivery(run.Delivery, run.SteerRunID)
	mode := classifyRunMode(run, session)
	switch {
	case run.AutomationID != "" || run.MemoryReview == "auto":
		return runAnalyticsMeta{feature: analytics.FeatureAutomation, trigger: analytics.TriggerAutomation, surface: analytics.SurfaceAutomation, mode: mode, delivery: delivery}
	case run.LocalDelegation || session.ParentRunID != "" || session.DelegatedFrom != nil:
		return runAnalyticsMeta{feature: analytics.FeatureDelegation, trigger: analytics.TriggerDelegation, surface: analytics.SurfaceDelegation, mode: analytics.ModeDelegation, delivery: delivery}
	case run.Channel != nil || session.Channel != nil:
		surface := analytics.SurfaceLarkBot
		if session.Channel != nil && strings.Contains(session.Channel.Channel, "larkx") {
			surface = analytics.SurfaceLarkx
		}
		return runAnalyticsMeta{feature: analytics.FeatureChannel, trigger: analytics.TriggerChannel, surface: surface, mode: mode, delivery: delivery}
	default:
		return runAnalyticsMeta{feature: featureForMode(mode), trigger: analytics.TriggerUser, surface: analytics.SurfaceDesktop, mode: mode, delivery: delivery}
	}
}

func classifyRunMode(run model.Run, session model.Session) analytics.RunMode {
	switch {
	case run.ComparisonID != "" || session.Comparison != nil:
		return analytics.ModeCompare
	case run.MemoryReview != "":
		return analytics.ModeMemoryReview
	case run.Task != nil:
		return analytics.ModeTask
	case run.LocalDelegation || session.ParentRunID != "" || session.DelegatedFrom != nil:
		return analytics.ModeDelegation
	case session.Kind == "topic" || run.Operation == "topic":
		return analytics.ModeTopic
	default:
		return analytics.ModeMain
	}
}

func featureForMode(mode analytics.RunMode) analytics.Feature {
	switch mode {
	case analytics.ModeCompare:
		return analytics.FeatureCompare
	case analytics.ModeTask:
		return analytics.FeatureWorks
	case analytics.ModeDelegation:
		return analytics.FeatureDelegation
	default:
		return analytics.FeatureChat
	}
}

func classifyDelivery(raw, steerRunID string) analytics.Delivery {
	switch {
	case raw == "steer" || steerRunID != "":
		return analytics.DeliverySteer
	case raw == "queue":
		return analytics.DeliveryQueue
	default:
		return analytics.DeliveryDirect
	}
}
