package app

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"lever/internal/model"
	"lever/internal/provider"
	"lever/internal/store"
	"lever/internal/textgen"
)

const (
	textGenerationSettingsKey = "text_generation_settings"
	maxTextGenerators         = 32
	maxTextGenAPIKeyBytes     = 4096
	maxTextGenModelRunes      = 256
	maxConcurrentTitleGens    = 4
)

var (
	textGeneratorIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	textGenSlugTrimRe = regexp.MustCompile(`[^a-z0-9_-]+`)
	validPresets      = []string{"", "openrouter", "openai", "anthropic", "deepseek", "ollama", "custom"}
)

type textGeneratorSecretFile struct {
	APIKey string `json:"apiKey,omitempty"`
}

type cachedTextGenModels struct {
	fingerprint string
	models      []model.TextGeneratorModel
}

func defaultTextGenerationSettings() model.TextGenerationSettings {
	return model.TextGenerationSettings{
		Default:             model.TextModelRoute{Mode: "auto"},
		NativeTitlePriority: "generator_first",
		FallbackToRuntime:   false,
	}
}

func (a *App) readTextGenSecret(id string) (string, error) {
	if !textGeneratorIDRe.MatchString(id) {
		return "", invalid("Invalid text generator ID")
	}
	var out textGeneratorSecretFile
	if a.Store.Secrets != nil {
		ok, err := a.Store.Secrets.GetJSON(secretNamespaceTextGen, id, &out)
		if err != nil {
			return "", err
		}
		if ok {
			return out.APIKey, nil
		}
	}
	return "", nil
}

func (a *App) writeTextGenSecret(id, apiKey string) error {
	if !textGeneratorIDRe.MatchString(id) {
		return invalid("Invalid text generator ID")
	}
	if apiKey == "" {
		a.removeTextGenSecret(id)
		return nil
	}
	return a.Store.Secrets.SetJSON(secretNamespaceTextGen, id, textGeneratorSecretFile{APIKey: apiKey})
}

func (a *App) removeTextGenSecret(id string) {
	if !textGeneratorIDRe.MatchString(id) {
		return
	}
	if a.Store.Secrets != nil {
		_ = a.Store.Secrets.Delete(secretNamespaceTextGen, id)
	}
}

func (a *App) invalidateTextGenModelCache(id string) {
	a.textGenMu.Lock()
	delete(a.textGenModelCache, id)
	a.textGenMu.Unlock()
}

func normalizeTextGenID(raw string) (string, error) {
	id := strings.ToLower(strings.TrimSpace(raw))
	if !textGeneratorIDRe.MatchString(id) {
		return "", invalid("Text generator ID must start with a lowercase letter or digit and use only a-z, 0-9, -, _ (up to 64 characters)")
	}
	return id, nil
}

func generateTextGenID(ctx context.Context, q store.Queryer, preset, name string) (string, error) {
	seed := strings.ToLower(strings.TrimSpace(preset))
	if seed == "" || seed == "custom" {
		seed = strings.ToLower(strings.TrimSpace(name))
	}
	seed = textGenSlugTrimRe.ReplaceAllString(seed, "-")
	seed = strings.Trim(seed, "-_")
	if seed == "" || !((seed[0] >= 'a' && seed[0] <= 'z') || (seed[0] >= '0' && seed[0] <= '9')) {
		seed = "textgen"
	}
	if len(seed) > 48 {
		seed = seed[:48]
	}
	candidate := seed
	for i := 2; i <= maxTextGenerators+16; i++ {
		var exists bool
		if err := q.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM text_generators WHERE id=?)", candidate).Scan(&exists); err != nil {
			return "", err
		}
		if !exists {
			return candidate, nil
		}
		candidate = fmt.Sprintf("%s-%d", seed, i)
	}
	return "tg-" + strings.ReplaceAll(ID(), "-", "")[:12], nil
}

func validateTextGenAPIKey(raw string) (string, error) {
	key := strings.TrimSpace(raw)
	if len(key) > maxTextGenAPIKeyBytes || strings.ContainsAny(key, "\x00\r\n") {
		return "", invalid("Invalid API key")
	}
	return key, nil
}

func prepareTextGenerator(id string, input model.TextGeneratorInput, prior *model.TextGenerator, priorKey string) (model.TextGenerator, string, error) {
	name := strings.TrimSpace(input.Name)
	if name == "" || utf8.RuneCountInString(name) > 100 || strings.ContainsAny(name, "\x00\r\n") {
		return model.TextGenerator{}, "", invalid("Connection name is required (up to 100 characters)")
	}
	preset := strings.ToLower(strings.TrimSpace(input.Preset))
	if !slices.Contains(validPresets, preset) {
		return model.TextGenerator{}, "", invalid("Unsupported text generator preset")
	}
	protocol := strings.ToLower(strings.TrimSpace(input.Protocol))
	if protocol != textgen.ProtocolOpenAICompatible && protocol != textgen.ProtocolAnthropic {
		return model.TextGenerator{}, "", invalid("Protocol must be openai_compatible or anthropic")
	}
	baseURL, err := textgen.ValidateBaseURL(input.BaseURL)
	if err != nil {
		return model.TextGenerator{}, "", invalid(err.Error())
	}
	incomingKey, err := validateTextGenAPIKey(input.APIKey)
	if err != nil {
		return model.TextGenerator{}, "", err
	}
	defaultModel := strings.TrimSpace(input.DefaultModel)
	if utf8.RuneCountInString(defaultModel) > maxTextGenModelRunes || strings.ContainsAny(defaultModel, "\x00\r\n") {
		return model.TextGenerator{}, "", invalid("Invalid default model ID")
	}

	effectiveKey := ""
	if input.ClearAPIKey {
		effectiveKey = ""
	} else if incomingKey != "" {
		effectiveKey = incomingKey
	} else if prior != nil && prior.BaseURL == baseURL {
		// Never carry a saved API key across a changed BaseURL.
		effectiveKey = priorKey
	}

	ts := now()
	gen := model.TextGenerator{
		ID:           id,
		Name:         name,
		Preset:       preset,
		Protocol:     protocol,
		BaseURL:      baseURL,
		HasAPIKey:    effectiveKey != "",
		DefaultModel: defaultModel,
		Enabled:      input.Enabled,
		CreatedAt:    ts,
		UpdatedAt:    ts,
	}
	if prior != nil {
		gen.CreatedAt = prior.CreatedAt
		connChanged := prior.Protocol != gen.Protocol ||
			prior.BaseURL != gen.BaseURL ||
			priorKey != effectiveKey ||
			prior.DefaultModel != gen.DefaultModel
		if !connChanged {
			gen.Probe = prior.Probe
		}
	}
	return gen, effectiveKey, nil
}

// TextGenerators lists all host-scoped lightweight text generators without secrets.
func (a *App) TextGenerators(ctx context.Context) ([]model.TextGenerator, error) {
	items, err := store.List[model.TextGenerator](ctx, a.Store.ReadDB(), "SELECT data FROM text_generators ORDER BY rowid")
	if err != nil {
		return nil, err
	}
	if items == nil {
		return []model.TextGenerator{}, nil
	}
	return items, nil
}

// CreateTextGenerator registers a new host-scoped lightweight text generator.
func (a *App) CreateTextGenerator(ctx context.Context, input model.TextGeneratorInput) (model.TextGenerator, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return model.TextGenerator{}, conflict("Backend is shutting down")
	}
	var count int
	if err := a.Store.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM text_generators").Scan(&count); err != nil {
		return model.TextGenerator{}, err
	}
	if count >= maxTextGenerators {
		return model.TextGenerator{}, invalid(fmt.Sprintf("At most %d text generators can be configured", maxTextGenerators))
	}
	var id string
	var err error
	if strings.TrimSpace(input.ID) != "" {
		id, err = normalizeTextGenID(input.ID)
		if err != nil {
			return model.TextGenerator{}, err
		}
		var exists bool
		if err := a.Store.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM text_generators WHERE id=?)", id).Scan(&exists); err != nil {
			return model.TextGenerator{}, err
		}
		if exists {
			return model.TextGenerator{}, conflict(fmt.Sprintf("Text generator %q already exists", id))
		}
	} else {
		id, err = generateTextGenID(ctx, a.Store.DB, input.Preset, input.Name)
		if err != nil {
			return model.TextGenerator{}, err
		}
	}

	gen, secret, err := prepareTextGenerator(id, input, nil, "")
	if err != nil {
		return model.TextGenerator{}, err
	}
	if err := a.writeTextGenSecret(id, secret); err != nil {
		return model.TextGenerator{}, err
	}
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "INSERT INTO text_generators(id,data) VALUES(?,?)", gen.ID, store.JSON(gen)); err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "text-generators"})
	})
	if err != nil {
		a.removeTextGenSecret(id)
		return model.TextGenerator{}, err
	}
	return gen, nil
}

// UpdateTextGenerator replaces a configured text generator while preserving its saved
// API key only when BaseURL is unchanged and ClearAPIKey is false.
func (a *App) UpdateTextGenerator(ctx context.Context, id string, input model.TextGeneratorInput) (model.TextGenerator, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return model.TextGenerator{}, conflict("Backend is shutting down")
	}
	normID, err := normalizeTextGenID(id)
	if err != nil {
		return model.TextGenerator{}, err
	}
	prior, err := store.Get[model.TextGenerator](ctx, a.Store.DB, "SELECT data FROM text_generators WHERE id=?", normID)
	if errors.Is(err, sql.ErrNoRows) {
		return model.TextGenerator{}, notFound("Text generator not found")
	}
	if err != nil {
		return model.TextGenerator{}, err
	}
	priorKey, err := a.readTextGenSecret(normID)
	if err != nil {
		return model.TextGenerator{}, err
	}
	gen, secret, err := prepareTextGenerator(normID, input, &prior, priorKey)
	if err != nil {
		return model.TextGenerator{}, err
	}
	if secret != priorKey {
		if err := a.writeTextGenSecret(normID, secret); err != nil {
			return model.TextGenerator{}, err
		}
	}
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "UPDATE text_generators SET data=? WHERE id=?", store.JSON(gen), normID); err != nil {
			return err
		}
		if err := store.Event(tx, model.Event{Type: "text-generators"}); err != nil {
			return err
		}
		if !gen.Enabled {
			return clearTextGenReferencesTx(ctx, tx, normID)
		}
		return nil
	})
	if err != nil {
		if secret != priorKey {
			_ = a.writeTextGenSecret(normID, priorKey)
		}
		return model.TextGenerator{}, err
	}
	a.invalidateTextGenModelCache(normID)
	return gen, nil
}

// SetTextGeneratorEnabled enables or disables a configured text generator.
// Disabling a referenced generator atomically resets affected routes back to auto/inherit.
func (a *App) SetTextGeneratorEnabled(ctx context.Context, id string, enabled bool) (model.TextGenerator, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return model.TextGenerator{}, conflict("Backend is shutting down")
	}
	normID, err := normalizeTextGenID(id)
	if err != nil {
		return model.TextGenerator{}, err
	}
	var updated model.TextGenerator
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		cur, err := store.Get[model.TextGenerator](ctx, tx, "SELECT data FROM text_generators WHERE id=?", normID)
		if errors.Is(err, sql.ErrNoRows) {
			return notFound("Text generator not found")
		}
		if err != nil {
			return err
		}
		if cur.Enabled == enabled {
			updated = cur
			return nil
		}
		cur.Enabled = enabled
		cur.UpdatedAt = now()
		updated = cur
		if _, err := tx.ExecContext(ctx, "UPDATE text_generators SET data=? WHERE id=?", store.JSON(cur), normID); err != nil {
			return err
		}
		if err := store.Event(tx, model.Event{Type: "text-generators"}); err != nil {
			return err
		}
		if !enabled {
			return clearTextGenReferencesTx(ctx, tx, normID)
		}
		return nil
	})
	return updated, err
}

// DeleteTextGenerator removes a text generator, its 0600 secret file, and any routing references.
func (a *App) DeleteTextGenerator(ctx context.Context, id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return conflict("Backend is shutting down")
	}
	normID, err := normalizeTextGenID(id)
	if err != nil {
		return err
	}
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, "DELETE FROM text_generators WHERE id=?", normID)
		if err != nil {
			return err
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if affected == 0 {
			return notFound("Text generator not found")
		}
		if err := clearTextGenReferencesTx(ctx, tx, normID); err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "text-generators"})
	})
	if err != nil {
		return err
	}
	a.removeTextGenSecret(normID)
	a.invalidateTextGenModelCache(normID)
	return nil
}

func clearTextGenReferencesTx(ctx context.Context, tx *sql.Tx, generatorID string) error {
	settings, err := loadTextGenerationSettings(ctx, tx)
	if err != nil {
		return err
	}
	changed := false
	if settings.Default.Mode == "generator" && settings.Default.GeneratorID == generatorID {
		settings.Default = model.TextModelRoute{Mode: "auto"}
		changed = true
	}
	if settings.Title != nil && settings.Title.Mode == "generator" && settings.Title.GeneratorID == generatorID {
		settings.Title = nil
		changed = true
	}
	if settings.Recap != nil && settings.Recap.Mode == "generator" && settings.Recap.GeneratorID == generatorID {
		settings.Recap = nil
		changed = true
	}
	if !changed {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO settings(key,value) VALUES(?,?)
ON CONFLICT(key) DO UPDATE SET value=excluded.value`, textGenerationSettingsKey, store.JSON(settings)); err != nil {
		return err
	}
	return store.Event(tx, model.Event{Type: "text-generation-settings"})
}

func textGenFingerprint(conn textgen.Connection) string {
	sum := sha256.Sum256([]byte(conn.Protocol + "\x00" + conn.BaseURL + "\x00" + conn.APIKey))
	return hex.EncodeToString(sum[:])
}

type resolvedTextGeneratorConn struct {
	conn           textgen.Connection
	saved          *model.TextGenerator
	savedKey       string
	matchesSaved   bool
	resolvedModel  string
}

func (a *App) resolveTextGeneratorConn(ctx context.Context, id string, config *model.TextGeneratorInput, modelOverride string, keyChangeAction string) (resolvedTextGeneratorConn, error) {
	var saved *model.TextGenerator
	var savedKey string

	if strings.TrimSpace(id) != "" {
		normID, err := normalizeTextGenID(id)
		if err != nil {
			return resolvedTextGeneratorConn{}, err
		}
		loaded, err := store.Get[model.TextGenerator](ctx, a.Store.ReadDB(), "SELECT data FROM text_generators WHERE id=?", normID)
		if errors.Is(err, sql.ErrNoRows) {
			return resolvedTextGeneratorConn{}, notFound("Text generator not found")
		}
		if err != nil {
			return resolvedTextGeneratorConn{}, err
		}
		key, err := a.readTextGenSecret(normID)
		if err != nil {
			return resolvedTextGeneratorConn{}, err
		}
		saved = &loaded
		savedKey = key
	}

	targetModel := strings.TrimSpace(modelOverride)
	if config != nil {
		protocol := strings.ToLower(strings.TrimSpace(config.Protocol))
		if protocol != textgen.ProtocolOpenAICompatible && protocol != textgen.ProtocolAnthropic {
			return resolvedTextGeneratorConn{}, invalid("Protocol must be openai_compatible or anthropic")
		}
		baseURL, err := textgen.ValidateBaseURL(config.BaseURL)
		if err != nil {
			return resolvedTextGeneratorConn{}, invalid(err.Error())
		}
		incomingKey, err := validateTextGenAPIKey(config.APIKey)
		if err != nil {
			return resolvedTextGeneratorConn{}, err
		}
		apiKey := ""
		if config.ClearAPIKey {
			apiKey = ""
		} else if incomingKey != "" {
			apiKey = incomingKey
		} else if saved != nil {
			if saved.BaseURL != baseURL {
				if savedKey != "" {
					return resolvedTextGeneratorConn{}, invalid("Base URL changed; re-enter the API key before " + keyChangeAction)
				}
			} else {
				apiKey = savedKey
			}
		}
		conn := textgen.Connection{
			Protocol: protocol,
			BaseURL:  baseURL,
			APIKey:   apiKey,
			Label:    strings.TrimSpace(config.Name),
		}
		if targetModel == "" {
			targetModel = strings.TrimSpace(config.DefaultModel)
		}
		matchesSaved := saved != nil &&
			saved.Protocol == conn.Protocol &&
			saved.BaseURL == conn.BaseURL &&
			savedKey == conn.APIKey
		return resolvedTextGeneratorConn{
			conn:          conn,
			saved:         saved,
			savedKey:      savedKey,
			matchesSaved:  matchesSaved,
			resolvedModel: targetModel,
		}, nil
	}

	if saved != nil {
		if targetModel == "" {
			targetModel = saved.DefaultModel
		}
		return resolvedTextGeneratorConn{
			conn: textgen.Connection{
				Protocol: saved.Protocol,
				BaseURL:  saved.BaseURL,
				APIKey:   savedKey,
				Label:    saved.Name,
			},
			saved:         saved,
			savedKey:      savedKey,
			matchesSaved:  true,
			resolvedModel: targetModel,
		}, nil
	}

	return resolvedTextGeneratorConn{}, invalid("Provide either a generator ID or draft configuration")
}

// TextGeneratorModels returns the cached or freshly queried /models list for a saved generator.
func (a *App) TextGeneratorModels(ctx context.Context, id string, refresh bool) ([]model.TextGeneratorModel, error) {
	return a.ListTextGeneratorModels(ctx, model.TextGeneratorModelsInput{
		ID:      id,
		Refresh: refresh,
	})
}

// ListTextGeneratorModels queries /models for either a saved generator (with caching)
// or an unsaved draft Config without persisting credentials. Saved keys are strictly
// bound to their saved BaseURL.
func (a *App) ListTextGeneratorModels(ctx context.Context, input model.TextGeneratorModelsInput) ([]model.TextGeneratorModel, error) {
	resolved, err := a.resolveTextGeneratorConn(ctx, input.ID, input.Config, "", "fetching models")
	if err != nil {
		return nil, err
	}
	fp := textGenFingerprint(resolved.conn)
	if resolved.saved != nil && resolved.matchesSaved && !input.Refresh {
		a.textGenMu.Lock()
		cached, ok := a.textGenModelCache[resolved.saved.ID]
		a.textGenMu.Unlock()
		if ok && cached.fingerprint == fp {
			return slices.Clone(cached.models), nil
		}
	}
	reqCtx, cancel := context.WithTimeout(ctx, textgen.DefaultListModelsTimeout)
	defer cancel()
	models, err := a.textGenClient.ListModels(reqCtx, resolved.conn)
	if err != nil {
		return nil, &Error{Status: 502, Message: textgen.ScrubSecrets(err.Error(), resolved.conn.APIKey)}
	}
	if resolved.saved != nil && resolved.matchesSaved {
		a.textGenMu.Lock()
		a.textGenModelCache[resolved.saved.ID] = cachedTextGenModels{fingerprint: fp, models: slices.Clone(models)}
		a.textGenMu.Unlock()
	}
	return models, nil
}

// TestTextGenerator performs a live minimal generation check against either a saved
// generator or an unsaved draft Config. Saved keys are strictly bound to their saved BaseURL.
func (a *App) TestTextGenerator(ctx context.Context, input model.TextGeneratorTestInput) (model.TextGeneratorTestResult, error) {
	resolved, err := a.resolveTextGeneratorConn(ctx, input.ID, input.Config, input.Model, "testing")
	if err != nil {
		return model.TextGeneratorTestResult{}, err
	}
	persistProbe := input.Config == nil && resolved.saved != nil

	testCtx, cancel := context.WithTimeout(ctx, textgen.DefaultTestTimeout)
	defer cancel()
	testedModel, latencyMs, testErr := a.textGenClient.Test(testCtx, resolved.conn, resolved.resolvedModel)
	probe := model.TextGeneratorProbe{
		OK:          testErr == nil,
		ProbedAt:    now(),
		TestedModel: testedModel,
		LatencyMs:   latencyMs,
	}
	if testErr != nil {
		probe.Error = textgen.ScrubSecrets(testErr.Error(), resolved.conn.APIKey)
	}

	result := model.TextGeneratorTestResult{Probe: probe}
	if persistProbe {
		if updated, ok := a.persistTextGenProbe(ctx, resolved.saved.ID, resolved.saved.UpdatedAt, probe); ok {
			result.Generator = &updated
		}
	}
	return result, nil
}

func (a *App) persistTextGenProbe(ctx context.Context, id, expectedUpdatedAt string, probe model.TextGeneratorProbe) (model.TextGenerator, bool) {
	var updated model.TextGenerator
	var wrote bool
	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		cur, err := store.Get[model.TextGenerator](ctx, tx, "SELECT data FROM text_generators WHERE id=?", id)
		if err != nil {
			return err
		}
		if expectedUpdatedAt != "" && cur.UpdatedAt != expectedUpdatedAt {
			updated = cur
			return nil
		}
		cur.Probe = &probe
		updated = cur
		wrote = true
		if _, err := tx.ExecContext(ctx, "UPDATE text_generators SET data=? WHERE id=?", store.JSON(cur), id); err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "text-generators"})
	})
	if err != nil {
		return model.TextGenerator{}, false
	}
	return updated, wrote
}

func loadTextGenerationSettings(ctx context.Context, q store.Queryer) (model.TextGenerationSettings, error) {
	settings := defaultTextGenerationSettings()
	var raw string
	err := q.QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", textGenerationSettingsKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return settings, nil
	}
	if err != nil {
		return settings, err
	}
	var parsed model.TextGenerationSettings
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return settings, nil
	}
	if parsed.Default.Mode != "auto" && parsed.Default.Mode != "generator" && parsed.Default.Mode != "off" {
		parsed.Default = model.TextModelRoute{Mode: "auto"}
	}
	parsed.NativeTitlePriority = parsed.EffectiveNativeTitlePriority()
	return parsed, nil
}

// TextGenerationSettings returns the current host-level routing policy.
func (a *App) TextGenerationSettings(ctx context.Context) (model.TextGenerationSettings, error) {
	return loadTextGenerationSettings(ctx, a.Store.ReadDB())
}

func normalizeTextModelRoute(ctx context.Context, q store.Queryer, route model.TextModelRoute) (model.TextModelRoute, error) {
	mode := strings.ToLower(strings.TrimSpace(route.Mode))
	if mode == "" {
		mode = "auto"
	}
	switch mode {
	case "auto", "off":
		return model.TextModelRoute{Mode: mode}, nil
	case "generator":
		genID, err := normalizeTextGenID(route.GeneratorID)
		if err != nil {
			return model.TextModelRoute{}, invalid("Select an enabled text generator")
		}
		gen, err := store.Get[model.TextGenerator](ctx, q, "SELECT data FROM text_generators WHERE id=?", genID)
		if errors.Is(err, sql.ErrNoRows) {
			return model.TextModelRoute{}, invalid("Selected text generator does not exist")
		}
		if err != nil {
			return model.TextModelRoute{}, err
		}
		if !gen.Enabled {
			return model.TextModelRoute{}, invalid(fmt.Sprintf("Text generator %q is disabled", gen.Name))
		}
		modelID := strings.TrimSpace(route.Model)
		if modelID == "" {
			modelID = strings.TrimSpace(gen.DefaultModel)
		}
		if modelID == "" || utf8.RuneCountInString(modelID) > maxTextGenModelRunes || strings.ContainsAny(modelID, "\x00\r\n") {
			return model.TextModelRoute{}, invalid("Select or enter a valid model ID")
		}
		return model.TextModelRoute{
			Mode:        "generator",
			GeneratorID: genID,
			Model:       modelID,
		}, nil
	default:
		return model.TextModelRoute{}, invalid("Route mode must be 'auto', 'generator', or 'off'")
	}
}

// SaveTextGenerationSettings validates and persists the host-level routing policy.
func (a *App) SaveTextGenerationSettings(ctx context.Context, input model.TextGenerationSettings) (model.TextGenerationSettings, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return model.TextGenerationSettings{}, conflict("Backend is shutting down")
	}
	var saved model.TextGenerationSettings
	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		defRoute, err := normalizeTextModelRoute(ctx, tx, input.Default)
		if err != nil {
			return err
		}
		var titleRoute *model.TextModelRoute
		if input.Title != nil {
			norm, err := normalizeTextModelRoute(ctx, tx, *input.Title)
			if err != nil {
				return err
			}
			titleRoute = &norm
		}
		var recapRoute *model.TextModelRoute
		if input.Recap != nil {
			norm, err := normalizeTextModelRoute(ctx, tx, *input.Recap)
			if err != nil {
				return err
			}
			recapRoute = &norm
		}
		priority := strings.ToLower(strings.TrimSpace(input.NativeTitlePriority))
		if priority == "" {
			priority = "generator_first"
		}
		if priority != "generator_first" && priority != "native_first" {
			return invalid("Native title priority must be 'generator_first' or 'native_first'")
		}
		saved = model.TextGenerationSettings{
			Default:             defRoute,
			Title:               titleRoute,
			Recap:               recapRoute,
			NativeTitlePriority: priority,
			FallbackToRuntime:   input.FallbackToRuntime,
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO settings(key,value) VALUES(?,?)
ON CONFLICT(key) DO UPDATE SET value=excluded.value`, textGenerationSettingsKey, store.JSON(saved)); err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "text-generation-settings"})
	})
	return saved, err
}

func isACPNativeTitleRuntime(config model.Provider) bool {
	return (config.Type == "antigravity" || config.Type == "acp") && config.UsesNativeTitles()
}

func (a *App) planConversationTitle(config model.Provider) (launchNow, deferAfterTurn, holdNativeTitle bool) {
	settings, err := loadTextGenerationSettings(a.ctx, a.Store.ReadDB())
	if err != nil {
		return config.Type == "codex" || config.Type == "claude", false, false
	}
	route := settings.EffectiveTitleRoute()
	switch route.Mode {
	case "off":
		return false, false, false
	case "generator":
		if isACPNativeTitleRuntime(config) && settings.EffectiveNativeTitlePriority() == "native_first" {
			return false, true, false
		}
		return true, false, isACPNativeTitleRuntime(config)
	default:
		return config.Type == "codex" || config.Type == "claude", false, false
	}
}

func (a *App) generateTitleWithTextGen(ctx context.Context, route model.TextModelRoute, prompt string) (string, error) {
	gen, err := store.Get[model.TextGenerator](ctx, a.Store.ReadDB(), "SELECT data FROM text_generators WHERE id=?", route.GeneratorID)
	if err != nil {
		return "", err
	}
	if !gen.Enabled {
		return "", fmt.Errorf("text generator %q is disabled", gen.Name)
	}
	apiKey, err := a.readTextGenSecret(gen.ID)
	if err != nil {
		return "", err
	}
	modelID := strings.TrimSpace(route.Model)
	if modelID == "" {
		modelID = strings.TrimSpace(gen.DefaultModel)
	}
	conn := textgen.Connection{
		Protocol: gen.Protocol,
		BaseURL:  gen.BaseURL,
		APIKey:   apiKey,
		Label:    gen.Name,
	}

	reqCtx, cancel := context.WithTimeout(ctx, textgen.DefaultTitleTimeout)
	defer cancel()
	select {
	case a.textGenTitleSem <- struct{}{}:
		defer func() { <-a.textGenTitleSem }()
	case <-reqCtx.Done():
		return "", reqCtx.Err()
	}

	title, latencyMs, genErr := a.textGenClient.GenerateConversationTitle(reqCtx, conn, modelID, prompt)
	if genErr != nil {
		if ctx.Err() == nil {
			a.persistTextGenProbe(ctx, gen.ID, gen.UpdatedAt, model.TextGeneratorProbe{
				OK:          false,
				ProbedAt:    now(),
				TestedModel: modelID,
				Error:       textgen.ScrubSecrets(genErr.Error(), apiKey),
			})
		}
		return "", genErr
	}
	// Only update probe on status transitions to avoid writing SQLite on every title.
	if gen.Probe == nil || !gen.Probe.OK {
		a.persistTextGenProbe(ctx, gen.ID, gen.UpdatedAt, model.TextGeneratorProbe{
			OK:          true,
			ProbedAt:    now(),
			TestedModel: modelID,
			LatencyMs:   latencyMs,
		})
	}
	return title, nil
}

func (a *App) nameConversation(run model.Run, session model.Session, config model.Provider, exec *execution) {
	var savedTitle bool
	defer func() {
		if exec == nil {
			return
		}
		exec.mu.Lock()
		exec.titleGenActive = false
		deferred := exec.deferredNativeTitle
		exec.deferredNativeTitle = ""
		exec.mu.Unlock()
		if !savedTitle && deferred != "" && a.ctx.Err() == nil {
			saveCtx, cancel := context.WithTimeout(a.ctx, 2*time.Second)
			defer cancel()
			current := config
			if loaded, err := store.Get[model.Provider](saveCtx, a.Store.ReadDB(), "SELECT data FROM providers WHERE id=?", config.ID); err == nil {
				current = loaded
			}
			if !current.UsesNativeTitles() {
				return
			}
			if curSettings, err := loadTextGenerationSettings(saveCtx, a.Store.ReadDB()); err == nil && curSettings.EffectiveTitleRoute().Mode == "off" {
				return
			}
			if err := a.Store.SaveSessionTitle(saveCtx, run, deferred); err != nil {
				slog.Debug("deferred native title unavailable", "session", session.ID, "provider", config.ID, "error", err)
			}
		}
	}()

	needed, err := a.Store.NeedsConversationTitle(a.ctx, run)
	if err != nil || !needed {
		return
	}
	prompt := store.TitlePrompt(run)
	if prompt == "" {
		return
	}
	settings, err := loadTextGenerationSettings(a.ctx, a.Store.ReadDB())
	if err != nil {
		slog.Debug("load text generation settings", "error", err)
		settings = defaultTextGenerationSettings()
	}
	route := settings.EffectiveTitleRoute()

	var title string
	switch route.Mode {
	case "off":
		return
	case "generator":
		title, err = a.generateTitleWithTextGen(a.ctx, route, prompt)
		if err != nil && settings.FallbackToRuntime && (config.Type == "codex" || config.Type == "claude") {
			slog.Debug("text generator title failed; falling back to runtime", "session", session.ID, "generator", route.GeneratorID, "error", err)
			title, err = provider.GenerateConversationTitle(a.ctx, config, session, prompt)
		}
	default:
		if config.Type == "codex" || config.Type == "claude" {
			title, err = provider.GenerateConversationTitle(a.ctx, config, session, prompt)
		}
	}

	if err == nil && title != "" {
		if saveErr := a.Store.SaveConversationTitle(a.ctx, run, title); saveErr != nil {
			err = saveErr
		} else {
			savedTitle = true
		}
	}
	if err != nil && a.ctx.Err() == nil {
		slog.Debug("conversation title unavailable", "session", session.ID, "provider", config.ID, "error", err)
	}
}
