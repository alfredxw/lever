// Package analytics owns optional, content-free product telemetry for Lever.
// Callers supply closed enums (plus sanitized model identifiers on run events),
// never prompts, replies, file paths, repository names, or raw diagnostics.
package analytics

import (
	"sync"
	"time"
)

type Feature string

const (
	FeatureChat         Feature = "chat"
	FeatureCompare      Feature = "compare"
	FeatureDelegation   Feature = "delegation"
	FeatureWorks        Feature = "works"
	FeatureAutomation   Feature = "automation"
	FeatureReview       Feature = "review"
	FeatureChannel      Feature = "channel"
	FeaturePlugin       Feature = "plugin"
	FeatureRemote       Feature = "remote"
	FeatureSkills       Feature = "skills"
	FeatureNativeResume Feature = "native_resume"
)

const maxFeatureCount = 11

func (f Feature) Valid() bool {
	switch f {
	case FeatureChat, FeatureCompare, FeatureDelegation, FeatureWorks,
		FeatureAutomation, FeatureReview, FeatureChannel, FeaturePlugin,
		FeatureRemote, FeatureSkills, FeatureNativeResume:
		return true
	}
	return false
}

func (f Feature) coreActivation() bool {
	switch f {
	case FeatureChat, FeatureCompare, FeatureWorks:
		return true
	}
	return false
}

type Runtime string

const (
	RuntimeCodex       Runtime = "codex"
	RuntimeClaude      Runtime = "claude"
	RuntimePi          Runtime = "pi"
	RuntimeAntigravity Runtime = "antigravity"
	RuntimeDSH         Runtime = "dsh"
	RuntimeACP         Runtime = "acp"
)

func (r Runtime) Valid() bool {
	switch r {
	case RuntimeCodex, RuntimeClaude, RuntimePi, RuntimeAntigravity, RuntimeDSH, RuntimeACP:
		return true
	}
	return false
}

type Trigger string

const (
	TriggerUser       Trigger = "user"
	TriggerAutomation Trigger = "automation"
	TriggerDelegation Trigger = "delegation"
	TriggerChannel    Trigger = "channel"
	TriggerAutoRetry  Trigger = "auto_retry"
	TriggerCompaction Trigger = "compaction"
)

func (t Trigger) Valid() bool {
	switch t {
	case TriggerUser, TriggerAutomation, TriggerDelegation, TriggerChannel, TriggerAutoRetry, TriggerCompaction:
		return true
	}
	return false
}

type Surface string

const (
	SurfaceDesktop    Surface = "desktop"
	SurfaceWeb        Surface = "web"
	SurfaceCLI        Surface = "cli"
	SurfaceRemoteLAN  Surface = "remote_lan"
	SurfaceRemoteCloud Surface = "remote_cloud"
	SurfaceLarkBot    Surface = "lark_bot"
	SurfaceLarkx      Surface = "larkx"
	SurfaceAutomation Surface = "automation"
	SurfaceDelegation Surface = "delegation"
	SurfaceInternal   Surface = "internal"
)

func (s Surface) Valid() bool {
	switch s {
	case SurfaceDesktop, SurfaceWeb, SurfaceCLI, SurfaceRemoteLAN, SurfaceRemoteCloud,
		SurfaceLarkBot, SurfaceLarkx, SurfaceAutomation, SurfaceDelegation, SurfaceInternal:
		return true
	}
	return false
}

type RunMode string

const (
	ModeMain         RunMode = "main"
	ModeTopic        RunMode = "topic"
	ModeCompare      RunMode = "compare"
	ModeTask         RunMode = "task"
	ModeDelegation   RunMode = "delegation"
	ModeMemoryReview RunMode = "memory_review"
)

func (m RunMode) Valid() bool {
	switch m {
	case "", ModeMain, ModeTopic, ModeCompare, ModeTask, ModeDelegation, ModeMemoryReview:
		return true
	}
	return false
}

type Delivery string

const (
	DeliveryDirect Delivery = "direct"
	DeliverySteer  Delivery = "steer"
	DeliveryQueue  Delivery = "queue"
)

func (d Delivery) Valid() bool {
	switch d {
	case "", DeliveryDirect, DeliverySteer, DeliveryQueue:
		return true
	}
	return false
}

type Outcome string

const (
	OutcomeCompleted   Outcome = "completed"
	OutcomeFailed      Outcome = "failed"
	OutcomeInterrupted Outcome = "interrupted"
	OutcomePaused      Outcome = "paused"
	OutcomeUnknown     Outcome = "unknown"
)

func (o Outcome) Valid() bool {
	switch o {
	case OutcomeCompleted, OutcomeFailed, OutcomeInterrupted, OutcomePaused, OutcomeUnknown:
		return true
	}
	return false
}

type Action string

const (
	ActionAgentCreated         Action = "agent_created"
	ActionTopicCreated         Action = "topic_created"
	ActionRuntimeConnected     Action = "runtime_connected"
	ActionWorktreeCreated      Action = "worktree_created"
	ActionNativeSessionResumed Action = "native_session_resumed"
	ActionDevicePairedLAN      Action = "device_paired_lan"
	ActionDevicePairedCloud    Action = "device_paired_cloud"
	ActionAutomationCreated    Action = "automation_created"
	ActionTaskDispatched       Action = "task_dispatched"
	ActionPluginInstalled      Action = "plugin_installed"
	ActionComparisonStarted    Action = "comparison_started"
)

func (a Action) feature() (Feature, bool) {
	switch a {
	case ActionAgentCreated, ActionTopicCreated:
		return FeatureChat, true
	case ActionRuntimeConnected:
		return FeaturePlugin, true
	case ActionWorktreeCreated:
		return FeatureReview, true
	case ActionNativeSessionResumed:
		return FeatureNativeResume, true
	case ActionDevicePairedLAN, ActionDevicePairedCloud:
		return FeatureRemote, true
	case ActionAutomationCreated:
		return FeatureAutomation, true
	case ActionTaskDispatched:
		return FeatureWorks, true
	case ActionPluginInstalled:
		return FeaturePlugin, true
	case ActionComparisonStarted:
		return FeatureCompare, true
	default:
		return "", false
	}
}

type ErrorSource string

const (
	ErrorSourceAPI      ErrorSource = "api"
	ErrorSourceFrontend ErrorSource = "frontend"
	ErrorSourcePanic    ErrorSource = "panic"
)

type ErrorCode string

const (
	ErrorTransient          ErrorCode = "transient"
	ErrorUsageLimit         ErrorCode = "usage_limit"
	ErrorAuthRequired       ErrorCode = "auth_required"
	ErrorTimeout            ErrorCode = "timeout"
	ErrorPermissionDenied   ErrorCode = "permission_denied"
	ErrorNotFound           ErrorCode = "not_found"
	ErrorConflict           ErrorCode = "conflict"
	ErrorBadRequest         ErrorCode = "bad_request"
	ErrorProcessStart       ErrorCode = "process_start"
	ErrorProcessExit        ErrorCode = "process_exit"
	ErrorStore              ErrorCode = "store_error"
	ErrorNetwork            ErrorCode = "network"
	ErrorInternal           ErrorCode = "internal"
	ErrorReactBoundary      ErrorCode = "react_boundary"
	ErrorUnhandledRejection ErrorCode = "unhandled_rejection"
	ErrorWindowError        ErrorCode = "window_error"
	ErrorUnknown            ErrorCode = "unknown"
)

func (c ErrorCode) ValidFrontend() bool {
	switch c {
	case ErrorReactBoundary, ErrorUnhandledRejection, ErrorWindowError:
		return true
	}
	return false
}

// RunSpec describes one admitted provider execution using bounded metadata.
type RunSpec struct {
	Feature        Feature
	Runtime        Runtime
	Model          string
	Trigger        Trigger
	Surface        Surface
	Mode           RunMode
	Delivery       Delivery
	Handoff        bool
	AutoRetryCount int
}

// Run tracks one admitted execution. Finish is idempotent and automatically
// invalidated if the user changes telemetry preferences before completion.
type Run struct {
	service        *Service
	generation     uint64
	id             string
	feature        Feature
	runtime        Runtime
	model          string
	trigger        Trigger
	surface        Surface
	mode           RunMode
	delivery       Delivery
	handoff        bool
	autoRetryCount int
	started        time.Time
	once           *sync.Once
}

// Finish records the terminal outcome of an execution once.
func (r Run) Finish(outcome Outcome, autoRetryCount int, code ErrorCode) {
	if r.service == nil || !outcome.Valid() {
		return
	}
	if autoRetryCount < r.autoRetryCount {
		autoRetryCount = r.autoRetryCount
	}
	r.once.Do(func() {
		r.service.recordRun(r, outcome, autoRetryCount, code)
	})
}

// event matches PostHog's public capture endpoint payload (/i/v0/e).
type event struct {
	APIKey     string    `json:"api_key"`
	Event      string    `json:"event"`
	DistinctID string    `json:"distinct_id"`
	UUID       string    `json:"uuid"`
	Timestamp  time.Time `json:"timestamp"`
	Properties eventData `json:"properties"`
}

// Only explicitly typed allowlisted properties cross the network.
type eventData struct {
	Product              string      `json:"product"`
	Source               string      `json:"source"`
	SchemaVersion        int         `json:"schema_version"`
	Lib                  string      `json:"$lib"`
	LibVersion           string      `json:"$lib_version"`
	ProcessPersonProfile bool        `json:"$process_person_profile"`
	AppVersion           string      `json:"app_version"`
	OS                   string      `json:"os"`
	Arch                 string      `json:"arch"`
	CohortDate           string      `json:"cohort_date,omitempty"`
	FirstSeenDate        string      `json:"first_seen_date,omitempty"`
	CohortOrigin         string      `json:"cohort_origin,omitempty"`
	FirstAppVersion      string      `json:"first_app_version,omitempty"`
	Feature              Feature     `json:"feature_name,omitempty"`
	Operation            string      `json:"operation,omitempty"`
	Runtime              Runtime     `json:"runtime,omitempty"`
	Model                string      `json:"model,omitempty"`
	Trigger              Trigger     `json:"trigger,omitempty"`
	Surface              Surface     `json:"surface,omitempty"`
	Mode                 RunMode     `json:"mode,omitempty"`
	Delivery             Delivery    `json:"delivery,omitempty"`
	Handoff              *bool       `json:"handoff,omitempty"`
	Outcome              Outcome     `json:"outcome,omitempty"`
	DurationMS           *int64      `json:"duration_ms,omitempty"`
	AutoRetryCount       *int        `json:"auto_retry_count,omitempty"`
	RunID                string      `json:"run_id,omitempty"`
	Action               Action      `json:"action,omitempty"`
	ErrorCode            ErrorCode   `json:"error_code,omitempty"`
	ErrorSource          ErrorSource `json:"error_source,omitempty"`
	StatusCode           int         `json:"status_code,omitempty"`
	SettingName          string      `json:"setting_name,omitempty"`
	SettingValue         string      `json:"value,omitempty"`
}

var allowedFrontendOperations = map[Feature]map[string]bool{
	FeatureReview: {
		"files":           true,
		"diff":            true,
		"inline_feedback": true,
		"terminal":        true,
		"browser":         true,
	},
	FeatureWorks: {
		"board": true,
		"notes": true,
	},
	FeatureSkills: {
		"browse": true,
	},
	FeaturePlugin: {
		"browse": true,
	},
	FeatureAutomation: {
		"browse": true,
	},
}

// ValidFrontendUse checks whether a frontend feature-use signal is allowlisted.
func ValidFrontendUse(feature Feature, operation string) bool {
	ops := allowedFrontendOperations[feature]
	return ops != nil && ops[operation]
}

// ValidSetting checks whether a preference name and value are safe closed enums.
func ValidSetting(name, value string) bool {
	switch name {
	case "theme":
		return value == "system" || value == "light" || value == "dark"
	case "language":
		return value == "system" || value == "zh-CN" || value == "en-US"
	case "permission_preset":
		return value == "auto" || value == "yolo"
	case "follow_up_behavior":
		return value == "steer" || value == "queue"
	default:
		return false
	}
}
