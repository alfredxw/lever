package app

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"lever/internal/gitforge"
	"lever/internal/model"
	"lever/internal/plugin"
	"lever/internal/store"
	"lever/internal/workspace"
)

const (
	maxSessionEvidences       = 32
	maxEvidenceKeyBytes       = 80
	maxEvidenceLabelRunes     = 80
	maxEvidenceSummaryRunes   = 1000
	maxEvidenceURLBytes       = 2048
	maxEvidenceSourceRunes    = 32
)

func normalizeEvidenceKey(raw string, allowAuto bool) (string, error) {
	key := strings.TrimSpace(raw)
	if key == "" {
		if !allowAuto {
			return "", invalid("Evidence key is required")
		}
		return "pin-" + ID()[:8], nil
	}
	if len(key) > maxEvidenceKeyBytes {
		return "", invalid(fmt.Sprintf("Evidence key must be at most %d bytes", maxEvidenceKeyBytes))
	}
	for _, r := range key {
		if r <= 0x20 || r == 0x7f || unicode.IsSpace(r) {
			return "", invalid("Evidence key must not contain whitespace or control characters")
		}
	}
	return key, nil
}

func normalizeEvidenceURL(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", nil
	}
	if len(v) > maxEvidenceURLBytes || strings.ContainsAny(v, "\r\n\x00") {
		return "", invalid("Invalid evidence URL")
	}
	if strings.HasPrefix(v, "//") {
		return "", invalid("Evidence URL must use http(s) or a relative path")
	}
	colon := strings.IndexByte(v, ':')
	slash := strings.IndexByte(v, '/')
	if colon >= 0 && (slash < 0 || colon < slash) {
		parsed, err := url.Parse(v)
		if err != nil {
			return "", invalid("Invalid evidence URL")
		}
		scheme := strings.ToLower(parsed.Scheme)
		if (scheme != "http" && scheme != "https") || parsed.Host == "" {
			return "", invalid("Evidence URL must use http or https with a valid host")
		}
		return v, nil
	}
	// Relative workspace path (e.g. docs/mockups/foo.html).
	cleaned := strings.ReplaceAll(v, "\\", "/")
	if strings.HasPrefix(cleaned, "/") {
		return "", invalid("Evidence URL must use http(s) or a relative path")
	}
	norm := path.Clean(cleaned)
	if norm == "." || norm == ".." || strings.HasPrefix(norm, "../") {
		return "", invalid("Evidence relative path must stay within the workspace")
	}
	return norm, nil
}

var (
	evidencePRPattern    = regexp.MustCompile(`(?i)/(?:pull|pulls)/(\d+)(?:/|$)`)
	evidenceMRPattern    = regexp.MustCompile(`(?i)/merge_requests/(\d+)(?:/|$)`)
	evidenceIssuePattern = regexp.MustCompile(`(?i)/issues/(\d+)(?:/|$)`)
	evidenceRunPattern   = regexp.MustCompile(`(?i)/actions/runs/(\d+)(?:/|$)`)
)

func deriveEvidenceLabel(rawURL string) string {
	v := strings.TrimSpace(rawURL)
	if v == "" {
		return ""
	}
	lower := strings.ToLower(v)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		parsed, err := url.Parse(v)
		if err != nil {
			return truncateRunes(v, 36)
		}
		if m := evidenceMRPattern.FindStringSubmatch(parsed.Path); len(m) == 2 {
			return "MR !" + m[1]
		}
		if m := evidencePRPattern.FindStringSubmatch(parsed.Path); len(m) == 2 {
			return "PR #" + m[1]
		}
		if m := evidenceIssuePattern.FindStringSubmatch(parsed.Path); len(m) == 2 {
			return "Issue #" + m[1]
		}
		if m := evidenceRunPattern.FindStringSubmatch(parsed.Path); len(m) == 2 {
			id := m[1]
			if len(id) > 4 {
				id = id[len(id)-4:]
			}
			return "CI #" + id
		}
		host := strings.TrimPrefix(strings.ToLower(parsed.Hostname()), "www.")
		if port := parsed.Port(); port != "" && (host == "localhost" || net.ParseIP(host) != nil) {
			host += ":" + port
		}
		var lastSeg string
		for _, seg := range strings.Split(parsed.Path, "/") {
			if seg != "" {
				lastSeg = seg
			}
		}
		if decoded, err := url.PathUnescape(lastSeg); err == nil && !strings.ContainsAny(decoded, "\r\n\x00") {
			lastSeg = decoded
		}
		if lastSeg != "" && utf8.RuneCountInString(lastSeg) <= 20 {
			shortHost := host
			if net.ParseIP(parsed.Hostname()) == nil && !strings.HasPrefix(host, "localhost") {
				if dot := strings.IndexByte(host, '.'); dot > 0 {
					shortHost = host[:dot]
				}
			}
			return truncateRunes(shortHost+" / "+lastSeg, 36)
		}
		if host != "" {
			return truncateRunes(host, 36)
		}
		return truncateRunes(v, 36)
	}
	base := path.Base(v)
	if base == "" || base == "." || base == "/" {
		return truncateRunes(v, 36)
	}
	return truncateRunes(base, 36)
}

func normalizeEvidenceInput(in model.SessionEvidenceInput, defaultSource string, allowAutoKey bool) (model.SessionEvidence, error) {
	key, err := normalizeEvidenceKey(in.Key, allowAutoKey)
	if err != nil {
		return model.SessionEvidence{}, err
	}
	rawURL, err := normalizeEvidenceURL(in.URL)
	if err != nil {
		return model.SessionEvidence{}, err
	}
	label := strings.TrimSpace(in.Label)
	if label == "" && rawURL != "" {
		label = deriveEvidenceLabel(rawURL)
	}
	if label == "" {
		return model.SessionEvidence{}, invalid("Enter a label or a URL / relative workspace path")
	}
	if utf8.RuneCountInString(label) > maxEvidenceLabelRunes || strings.ContainsAny(label, "\r\n\x00") {
		return model.SessionEvidence{}, invalid(fmt.Sprintf("Enter a single-line label of up to %d characters", maxEvidenceLabelRunes))
	}
	kind := strings.ToLower(strings.TrimSpace(in.Kind))
	if kind == "" {
		if rawURL != "" {
			if strings.HasPrefix(strings.ToLower(rawURL), "http://") || strings.HasPrefix(strings.ToLower(rawURL), "https://") {
				kind = "link"
			} else {
				kind = "artifact"
			}
		} else {
			kind = "check"
		}
	}
	switch kind {
	case "check", "preview", "link", "artifact":
	default:
		return model.SessionEvidence{}, invalid("Evidence kind must be check, preview, link, or artifact")
	}
	status := strings.ToLower(strings.TrimSpace(in.Status))
	if status == "" {
		status = "info"
	}
	switch status {
	case "pending", "running", "passed", "failed", "info":
	default:
		return model.SessionEvidence{}, invalid("Evidence status must be pending, running, passed, failed, or info")
	}
	summary := strings.TrimSpace(in.Summary)
	if utf8.RuneCountInString(summary) > maxEvidenceSummaryRunes || strings.ContainsRune(summary, 0) {
		return model.SessionEvidence{}, invalid(fmt.Sprintf("Evidence summary must be at most %d characters", maxEvidenceSummaryRunes))
	}
	source := strings.TrimSpace(in.Source)
	if source == "" {
		source = defaultSource
	}
	if utf8.RuneCountInString(source) > maxEvidenceSourceRunes || strings.ContainsAny(source, "\r\n\x00") {
		return model.SessionEvidence{}, invalid(fmt.Sprintf("Evidence source must be at most %d characters", maxEvidenceSourceRunes))
	}
	provider := strings.ToLower(strings.TrimSpace(in.Provider))
	host := strings.ToLower(strings.TrimSpace(in.Host))
	repo := strings.TrimSpace(in.Repo)
	prNumber := in.PRNumber
	headSHA := strings.TrimSpace(in.HeadSHA)
	if rawURL != "" && (provider == "" || repo == "" || prNumber == 0) {
		if p, h, r, num, ok := workspace.ParseChangeRequestURL(rawURL); ok {
			if provider == "" {
				provider = p
			}
			if host == "" {
				host = h
			}
			if repo == "" {
				repo = r
			}
			if prNumber == 0 {
				prNumber = num
			}
		}
	}
	if provider != "" && provider != gitforge.ProviderGitHub && provider != gitforge.ProviderGitLab {
		if _, _, ok := plugin.ParseGitForgeProvider(provider); !ok {
			return model.SessionEvidence{}, invalid("Evidence provider must be github, gitlab, or a git forge plugin ID")
		}
	}
	if host != "" {
		if err := gitforge.ValidateHost(host); err != nil {
			return model.SessionEvidence{}, invalid(err.Error())
		}
	}
	if repo != "" {
		if err := gitforge.ValidateRepo(provider, repo); err != nil {
			return model.SessionEvidence{}, invalid(err.Error())
		}
	}
	if prNumber < 0 {
		return model.SessionEvidence{}, invalid("Evidence PR/MR number must be non-negative")
	}
	if headSHA != "" {
		if len(headSHA) < 4 || len(headSHA) > 64 || !isHexString(headSHA) {
			return model.SessionEvidence{}, invalid("Evidence head SHA must be a valid hex commit hash")
		}
	}
	ts := now()
	return model.SessionEvidence{
		Key:       key,
		Kind:      kind,
		Label:     label,
		Status:    status,
		Summary:   summary,
		URL:       rawURL,
		Source:    source,
		Provider:  provider,
		Host:      host,
		Repo:      repo,
		PRNumber:  prNumber,
		HeadSHA:   headSHA,
		CheckedAt: ts,
		UpdatedAt: ts,
	}, nil
}

func isHexString(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// sameCommitSHA compares two commit SHAs case-insensitively and allows
// hex-prefix matching (at least 7 hex chars) so a short SHA is never falsely
// marked stale by the same full 40-char commit.
func sameCommitSHA(a, b string) bool {
	a = strings.ToLower(strings.TrimSpace(a))
	b = strings.ToLower(strings.TrimSpace(b))
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	short, long := a, b
	if len(short) > len(long) {
		short, long = long, short
	}
	if len(short) < 7 || !isHexString(short) || !isHexString(long) {
		return false
	}
	return strings.HasPrefix(long, short)
}

// markPriorSHAEvidencesStale marks any SHA-bound evidence whose HeadSHA differs
// from newHeadSHA as stale ("superseded_by_commit"), while preserving unbound
// manual links untouched. When includePRWatch is false, remote pr_watch
// evidences are preserved so unpushed local commits or branch checkouts do not
// flap remote PR badges stale/fresh.
func markPriorSHAEvidencesStale(evidences []model.SessionEvidence, repo string, prNumber int, newHeadSHA string, includePRWatch bool) ([]model.SessionEvidence, bool) {
	newHeadSHA = strings.TrimSpace(newHeadSHA)
	if newHeadSHA == "" || len(evidences) == 0 {
		return evidences, false
	}
	next := append([]model.SessionEvidence(nil), evidences...)
	changed := false
	for i := range next {
		ev := &next[i]
		if ev.HeadSHA == "" || sameCommitSHA(ev.HeadSHA, newHeadSHA) {
			continue
		}
		if !includePRWatch && ev.Source == "pr_watch" {
			continue
		}
		if repo != "" && ev.Repo != "" && !strings.EqualFold(ev.Repo, repo) {
			continue
		}
		if prNumber > 0 && ev.PRNumber > 0 && ev.PRNumber != prNumber {
			continue
		}
		if !ev.Stale || ev.SupersededBySHA != newHeadSHA || ev.StaleReason != "superseded_by_commit" {
			ev.Stale = true
			ev.StaleReason = "superseded_by_commit"
			ev.SupersededBySHA = newHeadSHA
			changed = true
		}
	}
	return next, changed
}

// MarkSessionRepoEvidencesStale marks local SHA-bound evidences on sessionID as
// stale when the session's Git HEAD advances to a newer commit (leaving remote
// pr_watch evidences anchored to the remote PR head SHA).
func (a *App) MarkSessionRepoEvidencesStale(ctx context.Context, sessionID, repo, newHeadSHA string) error {
	sessionID = strings.TrimSpace(sessionID)
	newHeadSHA = strings.TrimSpace(newHeadSHA)
	if sessionID == "" || newHeadSHA == "" {
		return nil
	}
	return a.Store.Write(ctx, func(tx *sql.Tx) error {
		session, err := store.Get[model.Session](ctx, tx, "SELECT data FROM sessions WHERE id=?", sessionID)
		if err != nil {
			return err
		}
		next, changed := markPriorSHAEvidencesStale(session.Evidences, repo, 0, newHeadSHA, false)
		if !changed {
			return nil
		}
		if _, err := tx.ExecContext(ctx, "UPDATE sessions SET data=json_set(data,'$.evidences',json(?)) WHERE id=?", store.JSON(next), session.ID); err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "session-evidences", ChatID: session.ChatID, SessionID: session.ID})
	})
}

func (a *App) resolveEvidenceSessionCLI(ctx context.Context, authHeader, explicitSessionID string, write bool, action CLIAccessAction) (string, string, error) {
	explicitSessionID = strings.TrimSpace(explicitSessionID)
	if authHeader != "" {
		owner := a.activeExecutionByToken(authHeader)
		if owner == nil {
			return "", "", &Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"}
		}
		if explicitSessionID != "" {
			if write {
				if err := a.AuthorizeOperatorCLIWrite(ctx, authHeader, action); err != nil {
					return "", "", err
				}
				return explicitSessionID, "agent", nil
			}
			if !a.hasOperatorCLICrossTargetAccess(ctx, owner) {
				return "", "", invalid("Cannot combine sessionId with an execution capability")
			}
			return explicitSessionID, "agent", nil
		}
		owner.mu.Lock()
		sessionID := owner.session.ID
		owner.mu.Unlock()
		return sessionID, "agent", nil
	}
	if explicitSessionID == "" {
		return "", "", invalid("A session ID is required")
	}
	return explicitSessionID, "script", nil
}

func (a *App) ListSessionEvidences(ctx context.Context, sessionID string) ([]model.SessionEvidence, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, invalid("A session ID is required")
	}
	session, err := store.Get[model.Session](ctx, a.Store.ReadDB(), "SELECT data FROM sessions WHERE id=?", sessionID)
	if err != nil {
		return nil, err
	}
	if session.Evidences == nil {
		return []model.SessionEvidence{}, nil
	}
	return session.Evidences, nil
}

func (a *App) UpsertSessionEvidence(ctx context.Context, sessionID string, input model.SessionEvidenceInput, defaultSource string, allowAutoKey bool) ([]model.SessionEvidence, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, invalid("A session ID is required")
	}
	item, err := normalizeEvidenceInput(input, defaultSource, allowAutoKey)
	if err != nil {
		return nil, err
	}
	if item.Provider != "" {
		if strings.TrimSpace(input.Provider) == "" && item.Host != "" {
			if resolved, ok := a.resolveGitForgeForHost(ctx, item.Host, item.Provider); ok {
				item.Provider = resolved.Provider
				item.ProviderKind = resolved.Kind
				item.ProviderName = resolved.Name
			}
		}
		if item.ProviderKind == "" || item.ProviderName == "" {
			item.ProviderKind, item.ProviderName = a.gitForgeMeta(ctx, item.Provider, item.ProviderKind, item.ProviderName)
		}
	}
	var updated []model.SessionEvidence
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		session, err := store.Get[model.Session](ctx, tx, "SELECT data FROM sessions WHERE id=?", sessionID)
		if err != nil {
			return err
		}
		chat, err := store.Get[model.Chat](ctx, tx, "SELECT data FROM chats WHERE id=?", session.ChatID)
		if err != nil {
			return err
		}
		if err := a.checkDesktopSession(ctx, tx, chat, session); err != nil {
			return err
		}
		agent, err := store.Get[model.Agent](ctx, tx, "SELECT data FROM agents WHERE id=?", chat.AgentID)
		if err != nil {
			return err
		}
		if agent.Archived {
			return conflict("Agent is archived")
		}
		next := append([]model.SessionEvidence(nil), session.Evidences...)
		replaced := false
		for i := range next {
			if next[i].Key == item.Key {
				if strings.TrimSpace(input.Source) == "" && defaultSource == "manual" && next[i].Source != "" {
					item.Source = next[i].Source
				}
				next[i] = item
				replaced = true
				break
			}
		}
		if !replaced {
			if len(next) >= maxSessionEvidences {
				return conflict(fmt.Sprintf("A session can pin at most %d evidence items", maxSessionEvidences))
			}
			next = append(next, item)
		}
		if _, err := tx.ExecContext(ctx, "UPDATE sessions SET data=json_set(data,'$.evidences',json(?)) WHERE id=?", store.JSON(next), session.ID); err != nil {
			return err
		}
		updated = next
		return store.Event(tx, model.Event{Type: "session-evidences", ChatID: session.ChatID, SessionID: session.ID})
	})
	return updated, err
}

func (a *App) RemoveSessionEvidence(ctx context.Context, sessionID, rawKey string) ([]model.SessionEvidence, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, invalid("A session ID is required")
	}
	key, err := normalizeEvidenceKey(rawKey, false)
	if err != nil {
		return nil, err
	}
	var updated []model.SessionEvidence
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		session, err := store.Get[model.Session](ctx, tx, "SELECT data FROM sessions WHERE id=?", sessionID)
		if err != nil {
			return err
		}
		chat, err := store.Get[model.Chat](ctx, tx, "SELECT data FROM chats WHERE id=?", session.ChatID)
		if err != nil {
			return err
		}
		if err := a.checkDesktopSession(ctx, tx, chat, session); err != nil {
			return err
		}
		agent, err := store.Get[model.Agent](ctx, tx, "SELECT data FROM agents WHERE id=?", chat.AgentID)
		if err != nil {
			return err
		}
		if agent.Archived {
			return conflict("Agent is archived")
		}
		next := make([]model.SessionEvidence, 0, len(session.Evidences))
		removed := false
		for _, ev := range session.Evidences {
			if ev.Key == key {
				removed = true
				continue
			}
			next = append(next, ev)
		}
		if !removed {
			updated = next
			return nil
		}
		if len(next) == 0 {
			if _, err := tx.ExecContext(ctx, "UPDATE sessions SET data=json_remove(data,'$.evidences') WHERE id=?", session.ID); err != nil {
				return err
			}
		} else {
			if _, err := tx.ExecContext(ctx, "UPDATE sessions SET data=json_set(data,'$.evidences',json(?)) WHERE id=?", store.JSON(next), session.ID); err != nil {
				return err
			}
		}
		updated = next
		return store.Event(tx, model.Event{Type: "session-evidences", ChatID: session.ChatID, SessionID: session.ID})
	})
	return updated, err
}

func (a *App) ListSessionEvidencesCLI(ctx context.Context, authHeader, sessionID string) ([]model.SessionEvidence, error) {
	resolvedID, _, err := a.resolveEvidenceSessionCLI(ctx, authHeader, sessionID, false, CLIAccessAction{})
	if err != nil {
		return nil, err
	}
	return a.ListSessionEvidences(ctx, resolvedID)
}

func (a *App) UpsertSessionEvidenceCLI(ctx context.Context, authHeader string, input model.SessionEvidenceInput) ([]model.SessionEvidence, error) {
	resolvedID, defaultSource, err := a.resolveEvidenceSessionCLI(ctx, authHeader, input.SessionID, true, CLIAccessAction{
		Title:  "Update session evidence",
		Detail: fmt.Sprintf("Update evidence %q on session %s", strings.TrimSpace(input.Key), strings.TrimSpace(input.SessionID)),
	})
	if err != nil {
		return nil, err
	}
	return a.UpsertSessionEvidence(ctx, resolvedID, input, defaultSource, false)
}

func (a *App) RemoveSessionEvidenceCLI(ctx context.Context, authHeader, sessionID, key string) ([]model.SessionEvidence, error) {
	resolvedID, _, err := a.resolveEvidenceSessionCLI(ctx, authHeader, sessionID, true, CLIAccessAction{
		Title:  "Remove session evidence",
		Detail: fmt.Sprintf("Remove evidence %q on session %s", strings.TrimSpace(key), strings.TrimSpace(sessionID)),
	})
	if err != nil {
		return nil, err
	}
	return a.RemoveSessionEvidence(ctx, resolvedID, key)
}
