package app

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"lever/internal/model"
	"lever/internal/secretstore"
)

const (
	askSecretFileTTL           = 24 * time.Hour
	askSecretSweepInterval     = time.Hour
	askSecretFileNamePrefix    = "ask-"
	askSecretFileNameSuffix    = ".txt"
)

const (
	maxRunAskURLBytes        = 8192
	maxRunAskURLLabelRunes   = 80
	maxRunAskPlaceholderRune = 200
	maxRunAskTimeoutSeconds  = 24 * 60 * 60
	redactedSecretValue      = "[redacted]"
)

// RunAskInput asks the user for interactive input, confirmation, login, or a
// secret inside the caller's active run via the standard waiting_user flow.
type RunAskInput struct {
	Title          string   `json:"title,omitempty"`
	Question       string   `json:"question"`
	Body           string   `json:"body,omitempty"`
	URL            string   `json:"url,omitempty"`
	URLLabel       string   `json:"urlLabel,omitempty"`
	Options        []string `json:"options,omitempty"`
	Confirm        bool     `json:"confirm,omitempty"`
	ConfirmLabel   string   `json:"confirmLabel,omitempty"`
	Multiple       bool     `json:"multiple,omitempty"`
	AllowCustom    *bool    `json:"allowCustom,omitempty"`
	Placeholder    string   `json:"placeholder,omitempty"`
	Secret         bool     `json:"secret,omitempty"`
	WriteFile      bool     `json:"writeFile,omitempty"`
	TimeoutSeconds int      `json:"timeoutSeconds,omitempty"`
}

// RunAskResult reports the outcome of a run-scoped interactive user prompt.
type RunAskResult struct {
	Status   string   `json:"status"`
	Allow    bool     `json:"allow"`
	Value    string   `json:"value,omitempty"`
	Values   []string `json:"values,omitempty"`
	FilePath string   `json:"filePath,omitempty"`
}

func validateQuestionActionURL(raw string) error {
	if len(raw) > maxRunAskURLBytes {
		return invalid("Action URL is too long")
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f || r == ' ' {
			return invalid("Action URL must not contain whitespace or control characters")
		}
	}
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil {
		return invalid("Action URL must be a valid http or https URL without embedded credentials")
	}
	return nil
}

func requestHasSecretQuestion(request model.Request) bool {
	for _, q := range request.Questions {
		if q.Secret {
			return true
		}
	}
	return false
}

func redactSecretAnswer(request model.Request, answer model.Answer) (model.Answer, bool) {
	if !requestHasSecretQuestion(request) {
		return answer, false
	}
	redacted := answer
	if len(answer.Answers) > 0 {
		copied := make(map[string][]string, len(answer.Answers))
		secretIDs := make(map[string]bool, len(request.Questions))
		for _, q := range request.Questions {
			if q.Secret {
				secretIDs[q.ID] = true
			}
		}
		for id, vals := range answer.Answers {
			if !secretIDs[id] {
				copied[id] = append([]string(nil), vals...)
				continue
			}
			masked := make([]string, 0, len(vals))
			for _, v := range vals {
				if strings.TrimSpace(v) != "" {
					masked = append(masked, redactedSecretValue)
				}
			}
			copied[id] = masked
		}
		redacted.Answers = copied
	}
	return redacted, true
}

func (a *App) writeRunAskSecretFile(sessionID, value string) (string, error) {
	dir := filepath.Join(a.Store.Dir, "sessions", sessionID, "secrets")
	path := filepath.Join(dir, askSecretFileNamePrefix+ID()+askSecretFileNameSuffix)
	data := []byte(value)
	defer clear(data)
	if err := secretstore.WritePrivateFileExclusive(path, data); err != nil {
		return "", err
	}
	return path, nil
}

func (a *App) hasActiveSessionRun(sessionID string) bool {
	if a == nil || sessionID == "" {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, ex := range a.active {
		if ex == nil {
			continue
		}
		ex.mu.Lock()
		match := ex.session.ID == sessionID && !ex.finished && ex.ctx.Err() == nil
		ex.mu.Unlock()
		if match {
			return true
		}
	}
	return false
}

// SweepExpiredAskSecretFiles removes temporary secret files (`ask-*.txt`,
// `sec-*.txt`, and stale `_staged` entries) older than maxAge whose owning
// session has no active run.
func (a *App) SweepExpiredAskSecretFiles(ctx context.Context, maxAge time.Duration) int {
	if a == nil || a.Store == nil || a.Store.Dir == "" {
		return 0
	}
	if maxAge <= 0 {
		maxAge = askSecretFileTTL
	}
	sessionsDir := filepath.Join(a.Store.Dir, "sessions")
	sessions, err := os.ReadDir(sessionsDir)
	if err != nil {
		return 0
	}
	nowTime := time.Now()
	cutoff := nowTime.Add(-maxAge)
	stagedCutoff := nowTime.Add(-min(maxAge, stagedSecretFileTTL))
	removed := 0
	for _, sess := range sessions {
		if ctx.Err() != nil {
			break
		}
		if !sess.IsDir() {
			continue
		}
		sessionID := sess.Name()
		secretsDir := filepath.Join(sessionsDir, sessionID, "secrets")
		files, err := os.ReadDir(secretsDir)
		if err != nil {
			continue
		}
		isStaged := sessionID == stagedSecretsSessionDir
		if !isStaged && a.hasActiveSessionRun(sessionID) {
			continue
		}
		limit := cutoff
		if isStaged {
			limit = stagedCutoff
		}
		for _, entry := range files {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			isAsk := strings.HasPrefix(name, askSecretFileNamePrefix) && strings.HasSuffix(name, askSecretFileNameSuffix)
			isSec := strings.HasPrefix(name, ephemeralSecretPrefix) && (strings.HasSuffix(name, ephemeralSecretSuffix) || strings.HasSuffix(name, ephemeralSecretMetaSuffix))
			if !isAsk && !isSec {
				continue
			}
			info, err := entry.Info()
			if err != nil || info.ModTime().After(limit) {
				continue
			}
			fullPath := filepath.Join(secretsDir, name)
			if strings.HasSuffix(name, ephemeralSecretSuffix) || isAsk {
				removeSecretFileSecurely(fullPath)
				removed++
			} else if os.Remove(fullPath) == nil {
				removed++
			}
		}
		removeDirIfEmpty(secretsDir)
		if isStaged {
			removeDirIfEmpty(filepath.Join(sessionsDir, sessionID))
		}
	}
	return removed
}

func (a *App) runPeriodicAskSecretSweep() {
	ticker := time.NewTicker(askSecretSweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-ticker.C:
			a.SweepExpiredAskSecretFiles(a.ctx, askSecretFileTTL)
		}
	}
}

// RunAskCLI creates a pending question request bound to the caller's active run,
// transitioning the run to waiting_user (which triggers cross-device alerts) and
// blocking until the user answers, dismisses, or the timeout elapses.
func (a *App) RunAskCLI(ctx context.Context, authHeader string, in RunAskInput) (RunAskResult, error) {
	owner := a.activeExecutionByToken(authHeader)
	if owner == nil {
		return RunAskResult{}, &Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"}
	}
	question := strings.TrimSpace(in.Question)
	if question == "" {
		return RunAskResult{}, invalid("Question is required")
	}
	if utf8.RuneCountInString(question) > maxScriptBodyRunes {
		return RunAskResult{}, invalid("Question is too long")
	}
	title := strings.TrimSpace(in.Title)
	if utf8.RuneCountInString(title) > maxScriptTitleRunes {
		return RunAskResult{}, invalid("Title is too long")
	}
	body := strings.TrimSpace(in.Body)
	if utf8.RuneCountInString(body) > maxScriptBodyRunes {
		return RunAskResult{}, invalid("Body is too long")
	}
	actionURL := strings.TrimSpace(in.URL)
	if actionURL != "" {
		if err := validateQuestionActionURL(actionURL); err != nil {
			return RunAskResult{}, err
		}
	}
	actionLabel := strings.TrimSpace(in.URLLabel)
	if utf8.RuneCountInString(actionLabel) > maxRunAskURLLabelRunes {
		return RunAskResult{}, invalid("URL label is too long")
	}
	if actionLabel != "" && actionURL == "" {
		return RunAskResult{}, invalid("URL label requires --url")
	}
	placeholder := strings.TrimSpace(in.Placeholder)
	if utf8.RuneCountInString(placeholder) > maxRunAskPlaceholderRune {
		return RunAskResult{}, invalid("Placeholder is too long")
	}
	if in.TimeoutSeconds < 0 || in.TimeoutSeconds > maxRunAskTimeoutSeconds {
		return RunAskResult{}, invalid("Timeout must be between 0 and 86400 seconds")
	}

	var opts []model.QuestionOption
	seen := map[string]bool{}
	for _, raw := range in.Options {
		label := strings.TrimSpace(raw)
		if label == "" || seen[label] {
			continue
		}
		seen[label] = true
		opts = append(opts, model.QuestionOption{ID: label, Label: label})
	}
	if len(opts) > maxScriptOptions {
		return RunAskResult{}, invalid("Too many options")
	}
	if in.Confirm {
		if len(opts) > 0 || in.Secret || in.WriteFile || in.Multiple {
			return RunAskResult{}, invalid("--confirm cannot be combined with --options, --secret, --write-file, or --multiple")
		}
		confirmLabel := cmp.Or(strings.TrimSpace(in.ConfirmLabel), "Done")
		if utf8.RuneCountInString(confirmLabel) > maxRunAskURLLabelRunes {
			return RunAskResult{}, invalid("Confirm label is too long")
		}
		opts = []model.QuestionOption{{ID: confirmLabel, Label: confirmLabel}}
	} else if strings.TrimSpace(in.ConfirmLabel) != "" {
		return RunAskResult{}, invalid("--confirm-label requires --confirm")
	}

	allowCustom := len(opts) == 0 || in.Secret || placeholder != ""
	if in.AllowCustom != nil {
		allowCustom = *in.AllowCustom
	}
	if len(opts) == 0 && !allowCustom {
		return RunAskResult{}, invalid("At least one option is required when custom input is disabled")
	}
	if in.Secret && (in.Multiple || !allowCustom || len(opts) > 0) {
		return RunAskResult{}, invalid("--secret only supports single-value free-text input")
	}
	if in.Multiple && len(opts) == 0 {
		return RunAskResult{}, invalid("--multiple requires --options")
	}
	if opts == nil {
		opts = []model.QuestionOption{}
	}

	qText := question
	if body != "" {
		qText = question + "\n\n" + body
	}
	reqTitle := cmp.Or(title, "Agent needs your input")
	required := true
	allowCustomPtr := allowCustom
	req := model.Request{
		Kind:      "question",
		Title:     reqTitle,
		NoTimeout: true,
		Questions: []model.Question{{
			ID:               "answer",
			Header:           title,
			Text:             qText,
			ActionURL:        actionURL,
			ActionLabel:      actionLabel,
			Options:          opts,
			Multiple:         in.Multiple,
			AllowCustom:      &allowCustomPtr,
			AllowAttachments: allowCustom && !in.Secret,
			Required:         &required,
			Placeholder:      placeholder,
			Secret:           in.Secret,
		}},
	}

	askCtx := ctx
	var cancel context.CancelFunc
	if in.TimeoutSeconds > 0 {
		deadline := time.Now().UTC().Add(time.Duration(in.TimeoutSeconds) * time.Second)
		req.ExpiresAt = deadline.Format(time.RFC3339Nano)
		askCtx, cancel = context.WithDeadline(ctx, deadline)
		defer cancel()
	}

	owner.mu.Lock()
	finished := owner.finished || owner.ctx.Err() != nil
	sessionID := owner.session.ID
	owner.mu.Unlock()
	if finished {
		return RunAskResult{}, conflict("Run is no longer active")
	}

	answer, err := owner.Ask(askCtx, req)
	if err != nil {
		if in.TimeoutSeconds > 0 && errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil && owner.ctx.Err() == nil {
			return RunAskResult{Status: "expired", Allow: false}, nil
		}
		if owner.ctx.Err() != nil {
			return RunAskResult{}, conflict("Run is no longer active")
		}
		return RunAskResult{}, err
	}
	if !answer.Allow {
		return RunAskResult{Status: "dismissed", Allow: false}, nil
	}
	values := append([]string(nil), answer.Answers["answer"]...)
	joined := strings.Join(values, "\n")
	if in.Secret && joined != "" {
		owner.activeSecrets.Add(joined)
	}
	if in.WriteFile {
		filePath, err := a.writeRunAskSecretFile(sessionID, joined)
		if err != nil {
			return RunAskResult{}, err
		}
		return RunAskResult{Status: "answered", Allow: true, FilePath: filePath}, nil
	}
	return RunAskResult{
		Status: "answered",
		Allow:  true,
		Value:  joined,
		Values: values,
	}, nil
}
