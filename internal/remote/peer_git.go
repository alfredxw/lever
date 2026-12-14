package remote

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"lever/internal/app"
	"lever/internal/model"
	"lever/internal/store"
	"lever/internal/workspace"
)

func (q *peerRequest) git(_ http.ResponseWriter, r *http.Request) (any, error) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	a, err := store.Get[model.Agent](ctx, q.host.App.Store.ReadDB(), "SELECT data FROM agents WHERE id=?", r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	dataDir, err := workspace.Canonical(q.host.App.Store.Dir)
	if err != nil {
		return nil, err
	}
	route := path.Base(r.URL.Path)
	if route == "git-roots" || route == "git-summary" {
		type rootResult struct {
			ok      bool
			root    model.Root
			summary model.GitRootSummary
			err     error
		}
		results := make([]rootResult, len(a.Profile.Roots))
		sem := make(chan struct{}, 4)
		var wg sync.WaitGroup
		for idx, root := range a.Profile.Roots {
			if !workspace.PeerAllowsRoot(root.Path, dataDir) {
				continue
			}
			wg.Add(1)
			go func(i int, r model.Root) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				if _, err := workspace.CheckoutRoot(ctx, r.Path); errors.Is(err, workspace.ErrNotRepository) {
					return
				} else if err != nil {
					results[i].err = err
					return
				}
				if route == "git-summary" {
					summary, err := workspace.GitSummary(ctx, r)
					if err != nil {
						results[i].err = err
						return
					}
					results[i].summary = summary
				}
				results[i].root = r
				results[i].ok = true
			}(idx, root)
		}
		wg.Wait()
		roots := []model.Root{}
		summaries := []model.GitRootSummary{}
		for _, res := range results {
			if res.err != nil {
				return nil, res.err
			}
			if !res.ok {
				continue
			}
			roots = append(roots, res.root)
			if route == "git-summary" {
				summaries = append(summaries, res.summary)
			}
		}
		if route == "git-roots" {
			return roots, nil
		}
		return summaries, nil
	}
	params := r.URL.Query()
	root, err := workspace.Root(a.Profile.Scope, params.Get("root"))
	if err != nil || !workspace.PeerAllowsRoot(root, dataDir) {
		return nil, &app.Error{Status: 403, Message: "Directory is outside allowed roots"}
	}
	switch route {
	case "branches":
		return workspace.Branches(ctx, root)
	case "commits":
		return workspace.RecentCommits(ctx, root)
	}
	opts := workspace.DiffOptions{
		Path:             params.Get("path"),
		Full:             params.Get("full") == "true",
		IgnoreWhitespace: params.Get("ignoreWhitespace") == "true",
	}
	if mode := params.Get("mode"); mode == "turn" || mode == "snapshot" {
		if opts.Path != "" && (!filepath.IsLocal(opts.Path) || !workspace.PeerAllowsPath(root, opts.Path, dataDir)) {
			return nil, os.ErrPermission
		}
		runID := params.Get("run")
		var allowed string
		err := q.host.App.Store.ReadDB().QueryRowContext(ctx,
			`SELECT r.id FROM runs r JOIN peer_chats c ON c.chat_id=r.chat_id
			WHERE r.agent_id=?1 AND c.hub=?2 AND c.space=?3 AND (?4='' OR r.id=?4) AND (?5='' OR r.session_id=?5)
			AND (?4<>'' OR r.status IN ('completed','failed','interrupted')) ORDER BY r.sequence DESC LIMIT 1`,
			a.ID, q.actor.scope.HubID, q.actor.scope.SpaceID, runID, params.Get("sessionId")).Scan(&allowed)
		if err != nil {
			return nil, err
		}
		review, err := q.host.App.RunReview(ctx, a.ID, params.Get("sessionId"), allowed)
		if err != nil {
			return nil, err
		}
		result, err := q.host.App.ReviewDiff(ctx, review, params.Get("root"), mode == "snapshot", opts)
		if err != nil {
			return nil, err
		}
		result.Files = slices.DeleteFunc(result.Files, func(f model.DiffFile) bool {
			return !filepath.IsLocal(f.Path) || !workspace.PeerAllowsPath(root, f.Path, dataDir)
		})
		result.Untracked = slices.DeleteFunc(result.Untracked, func(p string) bool {
			return !filepath.IsLocal(p) || !workspace.PeerAllowsPath(root, p, dataDir)
		})
		if opts.Path == "" {
			result.Patch = ""
			result.SingleFile = true
		}
		return result, nil
	}
	return workspace.PeerDiff(ctx, root, dataDir, params.Get("mode"), params.Get("base"), params.Get("head"), opts)
}

func (q *peerRequest) changes(_ http.ResponseWriter, r *http.Request) (any, error) {
	ctx := r.Context()
	s := q.host.App.Store
	scope := q.actor.scope
	agent := r.PathValue("id")
	var runID string
	err := s.DB.QueryRowContext(ctx, `SELECT r.id FROM runs r JOIN peer_chats c ON c.chat_id=r.chat_id
		WHERE r.agent_id=?1 AND c.hub=?2 AND c.space=?3 AND (?4='' OR r.id=?4) AND (?5='' OR r.session_id=?5)
		AND (?4<>'' OR r.status IN ('completed','failed','interrupted')) ORDER BY r.sequence DESC LIMIT 1`, agent, scope.HubID, scope.SpaceID, r.URL.Query().Get("run"), r.URL.Query().Get("sessionId")).Scan(&runID)
	if errors.Is(err, sql.ErrNoRows) && r.URL.Query().Get("run") == "" {
		return model.TurnReview{Changes: []model.RunChanges{}}, nil
	}
	if err != nil {
		return nil, err
	}
	review, err := q.host.App.RunReview(ctx, agent, "", runID)
	if err != nil {
		return nil, err
	}
	a, err := store.Get[model.Agent](ctx, s.DB, "SELECT data FROM agents WHERE id=?", agent)
	if err != nil {
		return nil, err
	}
	data, err := workspace.Canonical(s.Dir)
	if err != nil {
		return nil, err
	}
	out := model.TurnReview{RunID: runID, Changes: []model.RunChanges{}}
	if native := review.TurnDiff; native != nil {
		if slices.ContainsFunc(a.Profile.Roots, func(root model.Root) bool { return root.ID == native.Root.ID && root.Path == native.Root.Path }) && workspace.PeerAllowsRoot(native.Root.Path, data) {
			files := slices.DeleteFunc(slices.Clone(native.Files), func(f model.DiffFile) bool {
				return !filepath.IsLocal(f.Path) || !workspace.PeerAllowsPath(native.Root.Path, f.Path, data)
			})
			out.TurnDiff = &model.TurnPatch{
				Root:     model.Root{ID: native.Root.ID},
				Reported: native.Reported,
				Files:    files,
				Error:    native.Error,
			}
		}
	}
	for _, change := range review.Changes {
		if !slices.ContainsFunc(a.Profile.Roots, func(root model.Root) bool { return root.ID == change.Root.ID && root.Path == change.Root.Path }) || !workspace.PeerAllowsRoot(change.Root.Path, data) {
			continue
		}
		files := slices.DeleteFunc(slices.Clone(change.Files), func(f model.DiffFile) bool {
			return !filepath.IsLocal(f.Path) || !workspace.PeerAllowsPath(change.Root.Path, f.Path, data)
		})
		out.Changes = append(out.Changes, model.RunChanges{
			Root:      model.Root{ID: change.Root.ID},
			Available: change.Available || (change.After != "" && change.Error == ""),
			Truncated: change.Truncated,
			Files:     files,
			Error:     change.Error,
		})
	}
	return out, nil
}
