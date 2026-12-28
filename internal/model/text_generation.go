package model

// TextGeneratorProbe records the latest connectivity check or background status
// update for a configured lightweight text generator.
type TextGeneratorProbe struct {
	OK          bool   `json:"ok"`
	ProbedAt    string `json:"probedAt"`
	TestedModel string `json:"testedModel,omitempty"`
	LatencyMs   int64  `json:"latencyMs,omitempty"`
	Error       string `json:"error,omitempty"`
}

// TextGeneratorModel describes one model reported by a text generator's /models endpoint.
type TextGeneratorModel struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// TextGenerator is a host-scoped lightweight HTTP model endpoint dedicated to
// stateless text tasks (such as conversation titles). It cannot run Coding Agents.
// Its API key is stored in a private 0600 file outside SQLite and is never returned.
type TextGenerator struct {
	ID           string              `json:"id"`
	Name         string              `json:"name"`
	Preset       string              `json:"preset,omitempty" tstype:"'' | 'openrouter' | 'openai' | 'anthropic' | 'deepseek' | 'ollama' | 'custom'"`
	Protocol     string              `json:"protocol" tstype:"'openai_compatible' | 'anthropic'"`
	BaseURL      string              `json:"baseUrl"`
	HasAPIKey    bool                `json:"hasApiKey"`
	DefaultModel string              `json:"defaultModel,omitempty"`
	Enabled      bool                `json:"enabled"`
	Probe        *TextGeneratorProbe `json:"probe,omitempty"`
	CreatedAt    string              `json:"createdAt"`
	UpdatedAt    string              `json:"updatedAt"`
}

// TextGeneratorInput creates or updates a lightweight text generator.
// Omitting or passing an empty APIKey preserves the previously saved key only when
// BaseURL is unchanged and ClearAPIKey is false.
type TextGeneratorInput struct {
	ID           string `json:"id,omitempty"`
	Name         string `json:"name"`
	Preset       string `json:"preset,omitempty" tstype:"'' | 'openrouter' | 'openai' | 'anthropic' | 'deepseek' | 'ollama' | 'custom'"`
	Protocol     string `json:"protocol" tstype:"'openai_compatible' | 'anthropic'"`
	BaseURL      string `json:"baseUrl"`
	APIKey       string `json:"apiKey,omitempty"`
	ClearAPIKey  bool   `json:"clearApiKey,omitempty"`
	DefaultModel string `json:"defaultModel,omitempty"`
	Enabled      bool   `json:"enabled"`
}

// TextGeneratorTestInput validates a saved text generator (by ID) or an unsaved draft
// Config without persisting credentials. Saved keys are only reused when BaseURL matches.
type TextGeneratorTestInput struct {
	ID     string              `json:"id,omitempty"`
	Config *TextGeneratorInput `json:"config,omitempty"`
	Model  string              `json:"model,omitempty"`
}

// TextGeneratorModelsInput fetches available models from a saved text generator (by ID)
// or an unsaved draft Config without persisting credentials. Saved keys are only reused
// when BaseURL matches.
type TextGeneratorModelsInput struct {
	ID      string              `json:"id,omitempty"`
	Config  *TextGeneratorInput `json:"config,omitempty"`
	Refresh bool                `json:"refresh,omitempty"`
}

// TextGeneratorTestResult returns the outcome of a live connectivity check.
// Generator is included when testing a saved connection whose probe status was persisted.
type TextGeneratorTestResult struct {
	Probe     TextGeneratorProbe `json:"probe"`
	Generator *TextGenerator     `json:"generator,omitempty"`
}

// TextModelRoute selects how a lightweight text task is fulfilled.
type TextModelRoute struct {
	Mode        string `json:"mode" tstype:"'auto' | 'generator' | 'off'"`
	GeneratorID string `json:"generatorId,omitempty"`
	Model       string `json:"model,omitempty"`
}

// TextGenerationSettings stores host-level routing preferences for lightweight text tasks.
type TextGenerationSettings struct {
	Default             TextModelRoute  `json:"default"`
	Title               *TextModelRoute `json:"title,omitempty"`
	Recap               *TextModelRoute `json:"recap,omitempty"`
	NativeTitlePriority string          `json:"nativeTitlePriority,omitempty" tstype:"'generator_first' | 'native_first'"`
	FallbackToRuntime   bool            `json:"fallbackToRuntime,omitempty"`
}

// EffectiveNativeTitlePriority returns the normalized native-title priority.
func (s TextGenerationSettings) EffectiveNativeTitlePriority() string {
	if s.NativeTitlePriority == "native_first" {
		return "native_first"
	}
	return "generator_first"
}

// EffectiveTitleRoute returns the route applied to conversation and topic titles.
func (s TextGenerationSettings) EffectiveTitleRoute() TextModelRoute {
	if s.Title != nil {
		return *s.Title
	}
	if s.Default.Mode == "" {
		return TextModelRoute{Mode: "auto"}
	}
	return s.Default
}

// EffectiveRecapRoute returns the route applied to idle session return recaps.
// Recaps only run via a configured auxiliary text generator and never fall back
// to primary coding runtimes.
func (s TextGenerationSettings) EffectiveRecapRoute() TextModelRoute {
	if s.Recap != nil {
		if s.Recap.Mode == "generator" {
			return *s.Recap
		}
		return TextModelRoute{Mode: "off"}
	}
	if s.Default.Mode == "generator" {
		return s.Default
	}
	return TextModelRoute{Mode: "off"}
}

// SessionRecap is a non-intrusive two-line return summary attached beside an
// idle session's latest run. It is strictly read-only UI metadata and is never
// injected into subsequent model turns.
type SessionRecap struct {
	SessionID     string `json:"sessionId"`
	AfterRunID    string `json:"afterRunId"`
	AfterSequence int64  `json:"afterSequence"`
	Ask           string `json:"ask,omitempty"`
	Recap         string `json:"recap"`
	CreatedAt     string `json:"createdAt"`
	DismissedAt   string `json:"dismissedAt,omitempty"`
}

// SessionRecapEnsureResult is returned by POST /api/sessions/{id}/recap/ensure.
type SessionRecapEnsureResult struct {
	Recap      *SessionRecap `json:"recap,omitempty"`
	Generating bool          `json:"generating,omitempty"`
}
