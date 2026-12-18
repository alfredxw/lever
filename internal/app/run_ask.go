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
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "ask-"+ID()+".txt")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	if _, err := f.WriteString(value); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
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
