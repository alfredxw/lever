package app

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"lever/internal/model"
	"lever/internal/provider"
	"lever/internal/store"
	"lever/internal/workspace"
)

const (
	maxClarificationRunes = 1000
	maxClarificationsCard = 10
	clarifyTurnTimeout    = 90 * time.Second
)

// ClarifyRequest asks a read-only clarifying question about a pending approval
// or question card without approving, denying, cancelling, or mutating the
// paused execution. Any pending auto-proceed deadline on the card is cleared
// so the user can review the explanation safely before deciding.
func (a *App) ClarifyRequest(ctx context.Context, requestID, question string) (model.Request, error) {
	question = strings.TrimSpace(question)
	if question == "" {
		return model.Request{}, invalid("Enter a question to clarify")
	}
	if utf8.RuneCountInString(question) > maxClarificationRunes {
		return model.Request{}, invalid("Clarification question is too long")
	}

	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return model.Request{}, conflict("Backend is shutting down")
	}
	var updated model.Request
	var run model.Run
	var session model.Session
	var agent model.Agent
	var config model.Provider
	clarID := ID()
	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		var err error
		updated, err = store.Get[model.Request](ctx, tx, "SELECT data FROM requests WHERE id=?", requestID)
		if err != nil {
			return err
		}
		if updated.Status != "pending" {
			return conflict("Request is no longer pending")
		}
		if len(updated.Clarifications) >= maxClarificationsCard {
			return invalid("Too many clarifications on this request")
		}
		run, err = store.Get[model.Run](ctx, tx, "SELECT data FROM runs WHERE id=?", updated.RunID)
		if err != nil {
			return err
		}
		session, err = store.Get[model.Session](ctx, tx, "SELECT data FROM sessions WHERE id=?", updated.SessionID)
		if err != nil {
			return err
		}
		agent, err = store.Get[model.Agent](ctx, tx, "SELECT data FROM agents WHERE id=?", run.AgentID)
		if err != nil {
			return err
		}
		config, err = configuredProvider(ctx, tx, run.Selection.Provider)
		if err != nil {
			return err
		}
		updated.ExpiresAt = ""
		updated.Clarifications = append(updated.Clarifications, model.RequestClarification{
			ID:        clarID,
			Question:  question,
			Status:    "pending",
			CreatedAt: now(),
		})
		return store.SaveRequest(tx, updated)
	})
	if err != nil {
		a.mu.Unlock()
		return model.Request{}, err
	}
	a.cancelQuestionTimeoutLocked(requestID)
	// Register goroutine under a.wg while holding a.mu and !a.closed to avoid WaitGroup race on Shutdown.
	a.wg.Go(func() {
		a.runClarification(requestID, clarID, updated, run, session, agent.Profile, config, question)
	})
	a.mu.Unlock()
	return updated, nil
}

func (a *App) runClarification(
	requestID, clarID string,
	req model.Request,
	run model.Run,
	session model.Session,
	profile model.Profile,
	config model.Provider,
	question string,
) {
	ctx, cancel := context.WithTimeout(a.ctx, clarifyTurnTimeout)
	defer cancel()

	prompt := buildClarificationPrompt(req, run, question)
	// Empty Session.ID ensures Claude's resident pool closes rather than parks
	// this one-off ephemeral process, and we use a temporary assets dir so Pi
	// never leaves orphaned session files in the user's session directory.
	ephemeralSession := session
	ephemeralSession.ID = ""
	ephemeralSession.NativeID = ""
	ephemeralSession.Runtime = nil

	selection := run.Selection
	catalog, _ := cachedCatalogForProvider(ctx, a.Store.ReadDB(), config, session.Scope)
	if catalog == nil && provider.NeedsPermissionDiscovery(config) {
		catalog, _, _ = a.runtimeCatalog(ctx, config.ID, workspace.CWD(session.Scope), false)
	}
	if roPerm, ok := provider.PermissionForPolicy(config, catalog, model.AgentPermissionReadOnly, model.DefaultPermissionAuto); ok && roPerm != "" {
		selection.Permission = roPerm
	} else if askPerm, ok := provider.PermissionForPolicy(config, catalog, model.AgentPermissionAsk, model.DefaultPermissionAuto); ok && askPerm != "" {
		// clarifySink.Ask denies all tool approval prompts automatically.
		selection.Permission = askPerm
	} else {
		switch config.Type {
		case "codex":
			selection.Permission = "read_only"
		case "claude":
			selection.Permission = "plan"
		case "pi":
			selection.Permission = "ask"
		default:
			selection.Permission = ""
		}
	}

	tmpAssets, _ := os.MkdirTemp("", "lever-clarify-*")
	if tmpAssets != "" {
		defer os.RemoveAll(tmpAssets)
	}

	sink := &clarifySink{}
	in := provider.Input{
		Provider:     config,
		Session:      ephemeralSession,
		Profile:      profile,
		Selection:    selection,
		RunID:        "clarify-" + clarID,
		Text:         prompt,
		Assets:       tmpAssets,
		LeverDataDir: a.Store.Dir,
	}
	runErr := provider.Run(ctx, in, sink)
	answerText := strings.TrimSpace(sink.text())

	status := "answered"
	errMsg := ""
	if runErr != nil && answerText == "" {
		status = "failed"
		errMsg = runErr.Error()
	} else if answerText == "" {
		status = "failed"
		errMsg = "No explanation was returned"
	}

	if a.ctx.Err() != nil {
		return
	}
	writeCtx, writeCancel := context.WithTimeout(a.ctx, 5*time.Second)
	defer writeCancel()
	if err := a.Store.Write(writeCtx, func(tx *sql.Tx) error {
		latest, err := store.Get[model.Request](writeCtx, tx, "SELECT data FROM requests WHERE id=?", requestID)
		if err != nil {
			return err
		}
		found := false
		for i := range latest.Clarifications {
			if latest.Clarifications[i].ID == clarID {
				latest.Clarifications[i].Status = status
				latest.Clarifications[i].Answer = answerText
				latest.Clarifications[i].Error = errMsg
				latest.Clarifications[i].AnsweredAt = now()
				found = true
				break
			}
		}
		if !found {
			return nil
		}
		return store.SaveRequest(tx, latest)
	}); err != nil {
		slog.Warn("save request clarification", "request", requestID, "clarification", clarID, "error", err)
	}
}

func buildClarificationPrompt(req model.Request, run model.Run, question string) string {
	var b strings.Builder
	b.WriteString("You are answering a read-only clarification question about a pending approval/decision card in Lever.\n")
	b.WriteString("CRITICAL RULES:\n")
	b.WriteString("- Do NOT run commands, modify files, or call any side-effecting tools.\n")
	b.WriteString("- Answer concisely and directly in the same language as the user's question.\n")
	b.WriteString("- Explain impact, risks, and rationale clearly so the user can decide whether to Allow or Deny the pending card.\n\n")
	if strings.TrimSpace(run.Input) != "" {
		b.WriteString("Original user request:\n")
		b.WriteString(clipText(run.Input, 1200))
		b.WriteString("\n\n")
	}
	if summary := summarizeRunItemsForClarify(run.Items); summary != "" {
		b.WriteString("Recent progress before the pending request:\n")
		b.WriteString(summary)
		b.WriteString("\n\n")
	}
	fmt.Fprintf(&b, "Pending %s card:\nTitle: %s\n", req.Kind, req.Title)
	if strings.TrimSpace(req.Detail) != "" {
		b.WriteString("Details:\n")
		b.WriteString(clipText(req.Detail, 3000))
		b.WriteString("\n")
	}
	for _, prev := range req.Clarifications {
		if prev.Status == "answered" && prev.Answer != "" {
			fmt.Fprintf(&b, "\nPrevious Q: %s\nPrevious A: %s\n", prev.Question, clipText(prev.Answer, 600))
		}
	}
	b.WriteString("\nUser's clarification question:\n")
	b.WriteString(question)
	return b.String()
}

func summarizeRunItemsForClarify(items []model.Item) string {
	var parts []string
	for i := len(items) - 1; i >= 0 && len(parts) < 4; i-- {
		it := items[i]
		if (it.Kind == "text" || it.Kind == "assistant") && strings.TrimSpace(it.Text) != "" {
			parts = append(parts, clipText(it.Text, 500))
		} else if it.Kind == "tool" && strings.TrimSpace(it.Title) != "" {
			parts = append(parts, "[tool] "+clipText(it.Title, 200))
		}
	}
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}
	return strings.Join(parts, "\n")
}

func clipText(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}

type clarifySink struct {
	mu    sync.Mutex
	order []string
	items map[string]model.Item
}

func (s *clarifySink) Bind(string) error                                          { return nil }
func (s *clarifySink) BindTurn(string) error                                      { return nil }
func (s *clarifySink) UpdateRuntime(func(*model.SessionRuntime)) error            { return nil }
func (s *clarifySink) Usage([]model.UsageWindow) error                            { return nil }
func (s *clarifySink) Title(string) error                                         { return nil }
func (s *clarifySink) TurnDiff(string) error                                      { return nil }
func (s *clarifySink) EnablePermissionChanges(func(context.Context, string) error) {}
func (s *clarifySink) SyncPermission(string) error                                { return nil }
func (s *clarifySink) SetFinishWaiting(func() error)                                 {}
func (s *clarifySink) SetBackgroundTasks([]model.BackgroundTask)                     {}
func (s *clarifySink) SetBackgroundOutcome(string)                                   {}
func (s *clarifySink) SetSteerState(provider.SteerState) error                    { return nil }
func (s *clarifySink) SetModelQueue(*int)                                          {}
func (s *clarifySink) SetIdleExempt(bool)                                         {}
func (s *clarifySink) NextSteer() (*provider.Input, error)                        { return nil, nil }
func (s *clarifySink) Steered(string, error) error                                { return nil }

func (s *clarifySink) Item(item model.Item) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.items == nil {
		s.items = map[string]model.Item{}
	}
	if _, ok := s.items[item.ID]; !ok {
		s.order = append(s.order, item.ID)
	}
	s.items[item.ID] = item
	return nil
}

// Ask refuses any approval or interactive prompt during a read-only clarification.
func (s *clarifySink) Ask(_ context.Context, _ model.Request) (model.Answer, error) {
	return model.Answer{Allow: false}, nil
}

func (s *clarifySink) text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var parts []string
	for _, id := range s.order {
		it := s.items[id]
		if (it.Kind == "text" || it.Kind == "assistant") && strings.TrimSpace(it.Text) != "" {
			parts = append(parts, strings.TrimSpace(it.Text))
		}
	}
	return strings.Join(parts, "\n\n")
}
