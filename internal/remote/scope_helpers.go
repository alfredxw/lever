package remote

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"lever/internal/app"
	"lever/internal/model"
	"lever/internal/provider"
	p "lever/internal/remoteproto"
	"lever/internal/store"
	"lever/internal/workspace"
)

func clipped(s string, max int) (string, bool) {
	if len(s) <= max {
		return s, false
	}
	for max > 0 && !utf8.ValidString(s[:max]) {
		max--
	}
	return s[:max], true
}

const remotelyVisibleChat = "coalesce(json_extract(c.data,'$.localOnly'),0)=0 AND EXISTS(SELECT 1 FROM agents visible_agent WHERE visible_agent.id=c.agent_id AND coalesce(json_extract(visible_agent.data,'$.localOnly'),0)=0)"

func sharedChatCond(hubP, spaceP string) string {
	return remotelyVisibleChat + " AND " + fmt.Sprintf("json_extract(c.data,'$.sharedScope.hubId')=%s AND json_extract(c.data,'$.sharedScope.spaceId')=%s", hubP, spaceP)
}

func personalPeerChatCond(hubP, spaceP string) string {
	return fmt.Sprintf(`EXISTS(SELECT 1 FROM peer_chats v
		JOIN remote_memberships m ON m.hub=v.hub AND m.space=v.space
		LEFT JOIN remote_access x ON x.hub=v.hub AND x.space=v.space
		WHERE v.hub=%[1]s AND v.space=%[2]s AND v.chat_id=c.id
		AND coalesce(x.confirm,0)=0
		AND coalesce(json_extract(m.credential,'$.spaceKind'),'personal')='personal')`, hubP, spaceP)
}

func controllerPeerChatCond(hubP, spaceP, ctrlP string) string {
	return fmt.Sprintf(`EXISTS(SELECT 1 FROM peer_chats v
		JOIN remote_trusted_controllers t ON t.hub=v.hub AND t.space=v.space AND t.controller=%[3]s
		WHERE v.hub=%[1]s AND v.space=%[2]s AND v.chat_id=c.id)`, hubP, spaceP, ctrlP)
}

func (h *Host) markScopeSessionsRead(ctx context.Context, hubID, spaceID, controllerID string, items []p.ReadMark) error {
	allowed := make([]model.ReadMark, 0, len(items))
	for _, item := range items {
		if item.SessionID == "" || (!item.Unread && item.Sequence <= 0) {
			continue
		}
		var visible bool
		query := "SELECT EXISTS(SELECT 1 FROM sessions s JOIN chats c ON c.id=s.chat_id WHERE s.id=?1 AND ((" + sharedChatCond("?2", "?3") + ") OR (" + personalPeerChatCond("?2", "?3") + ")"
		args := []any{item.SessionID, hubID, spaceID}
		if controllerID != "" {
			query += " OR (" + controllerPeerChatCond("?2", "?3", "?4") + ")"
			args = append(args, controllerID)
		}
		query += "))"
		if err := h.App.Store.DB.QueryRowContext(ctx, query, args...).Scan(&visible); err != nil {
			return err
		}
		if visible {
			allowed = append(allowed, model.ReadMark{SessionID: item.SessionID, Sequence: item.Sequence, Unread: item.Unread})
		}
	}
	return h.App.MarkSessionsRead(ctx, allowed)
}

func (h *Host) markScopeSessionsCleared(ctx context.Context, hubID, spaceID, controllerID string, items []p.ClearMark) error {
	allowed := make([]model.ClearMark, 0, len(items))
	for _, item := range items {
		if item.SessionID == "" {
			continue
		}
		var visible bool
		query := "SELECT EXISTS(SELECT 1 FROM sessions s JOIN chats c ON c.id=s.chat_id WHERE s.id=?1 AND ((" + sharedChatCond("?2", "?3") + ") OR (" + personalPeerChatCond("?2", "?3") + ")"
		args := []any{item.SessionID, hubID, spaceID}
		if controllerID != "" {
			query += " OR (" + controllerPeerChatCond("?2", "?3", "?4") + ")"
			args = append(args, controllerID)
		}
		query += "))"
		if err := h.App.Store.DB.QueryRowContext(ctx, query, args...).Scan(&visible); err != nil {
			return err
		}
		if visible {
			allowed = append(allowed, model.ClearMark{SessionID: item.SessionID, Sequence: item.Sequence})
		}
	}
	return h.App.MarkSessionsCleared(ctx, allowed)
}

func (h *Host) markScopeSessionsPinned(ctx context.Context, hubID, spaceID, controllerID string, items []model.PinMark) error {
	allowed := make([]model.PinMark, 0, len(items))
	for _, item := range items {
		if item.SessionID == "" {
			continue
		}
		var visible bool
		query := "SELECT EXISTS(SELECT 1 FROM sessions s JOIN chats c ON c.id=s.chat_id WHERE s.id=?1 AND ((" + sharedChatCond("?2", "?3") + ") OR (" + personalPeerChatCond("?2", "?3") + ")"
		args := []any{item.SessionID, hubID, spaceID}
		if controllerID != "" {
			query += " OR (" + controllerPeerChatCond("?2", "?3", "?4") + ")"
			args = append(args, controllerID)
		}
		query += "))"
		if err := h.App.Store.DB.QueryRowContext(ctx, query, args...).Scan(&visible); err != nil {
			return err
		}
		if visible {
			allowed = append(allowed, model.PinMark{SessionID: item.SessionID, PinnedAt: item.PinnedAt})
		}
	}
	return h.App.MarkSessionsPinned(ctx, allowed)
}

func personalScopePeerChatCond(hubP, spaceP string) string {
	return fmt.Sprintf(`EXISTS(SELECT 1 FROM peer_chats v
		JOIN remote_memberships m ON m.hub=v.hub AND m.space=v.space
		WHERE v.hub=%[1]s AND v.space=%[2]s AND v.chat_id=c.id
		AND coalesce(json_extract(m.credential,'$.spaceKind'),'personal')='personal')`, hubP, spaceP)
}

func (h *Host) scopeSessionClearedMarks(ctx context.Context, hubID, spaceID string, items []p.ClearMark) ([]p.ClearMark, error) {
	seen := make(map[string]bool, len(items))
	out := make([]p.ClearMark, 0, len(items))
	query := "SELECT COALESCE(json_extract(s.activity,'$.clearedSequence'),0) FROM sessions s JOIN chats c ON c.id=s.chat_id WHERE s.id=?1 AND ((" +
		sharedChatCond("?2", "?3") + ") OR (" + personalScopePeerChatCond("?2", "?3") + "))"
	for _, item := range items {
		if item.SessionID == "" || seen[item.SessionID] {
			continue
		}
		seen[item.SessionID] = true
		var seq int64
		err := h.App.Store.ReadDB().QueryRowContext(ctx, query, item.SessionID, hubID, spaceID).Scan(&seq)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, p.ClearMark{SessionID: item.SessionID, Sequence: seq})
	}
	return out, nil
}

func (h *Host) scopeClearedSnapshot(ctx context.Context, hubID, spaceID string) ([]p.ClearMark, int64, error) {
	tx, err := h.App.Store.ReadDB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback()
	var eventSeq int64
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(sequence),0) FROM events").Scan(&eventSeq); err != nil {
		return nil, 0, err
	}
	query := "SELECT s.id, COALESCE(json_extract(s.activity,'$.clearedSequence'),0) FROM sessions s JOIN chats c ON c.id=s.chat_id WHERE s.activity IS NOT NULL AND COALESCE(json_extract(s.activity,'$.clearedSequence'),0) > 0 AND ((" +
		sharedChatCond("?1", "?2") + ") OR (" + personalScopePeerChatCond("?1", "?2") + ")) LIMIT 10000"
	rows, err := tx.QueryContext(ctx, query, hubID, spaceID)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	marks := make([]p.ClearMark, 0)
	for rows.Next() {
		var m p.ClearMark
		if err := rows.Scan(&m.SessionID, &m.Sequence); err != nil {
			return nil, 0, err
		}
		if m.SessionID != "" && m.Sequence > 0 {
			marks = append(marks, m)
		}
	}
	return marks, eventSeq, rows.Err()
}

func (h *Host) scopeClearedEventsSince(ctx context.Context, hubID, spaceID string, afterSeq int64) ([]p.ClearMark, int64, error) {
	rows, err := h.App.Store.ReadDB().QueryContext(ctx,
		"SELECT sequence, COALESCE(json_extract(data,'$.sessionId'),'') FROM events WHERE sequence>? AND json_extract(data,'$.type')='conversation-cleared' ORDER BY sequence LIMIT 500",
		afterSeq)
	if err != nil {
		return nil, afterSeq, err
	}
	nextSeq := afterSeq
	var raw []p.ClearMark
	for rows.Next() {
		var seq int64
		var sid string
		if err := rows.Scan(&seq, &sid); err != nil {
			rows.Close()
			return nil, afterSeq, err
		}
		if seq > nextSeq {
			nextSeq = seq
		}
		if sid != "" {
			raw = append(raw, p.ClearMark{SessionID: sid})
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, afterSeq, err
	}
	rows.Close()
	if len(raw) == 0 {
		return nil, nextSeq, nil
	}
	marks, err := h.scopeSessionClearedMarks(ctx, hubID, spaceID, raw)
	return marks, nextSeq, err
}

func (h *Host) loadStarredModels(ctx context.Context) map[string][]string {
	out := map[string][]string{}
	var raw string
	if err := h.App.Store.DB.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='starred_models'").Scan(&raw); err == nil && raw != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	if out == nil {
		out = map[string][]string{}
	}
	return out
}

func (h *Host) saveStarredModels(ctx context.Context, in map[string][]string) (map[string][]string, error) {
	cleaned := map[string][]string{}
	for prov, ids := range in {
		prov = strings.TrimSpace(prov)
		if prov == "" || len(cleaned) >= 64 {
			continue
		}
		seen := map[string]bool{}
		list := make([]string, 0, len(ids))
		for _, id := range ids {
			id = strings.TrimSpace(id)
			if id == "" || seen[id] || len(list) >= 128 {
				continue
			}
			seen[id] = true
			list = append(list, id)
		}
		if len(list) > 0 {
			cleaned[prov] = list
		}
	}
	err := h.App.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO settings(key,value) VALUES('starred_models',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", store.JSON(cleaned)); err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "starred-models"})
	})
	return cleaned, err
}

func peerCatalogRefreshError(prov model.Provider, err error) *app.Error {
	if err == nil {
		return nil
	}
	var ae *app.Error
	if errors.As(err, &ae) {
		return ae
	}
	if errors.Is(err, provider.ErrAntigravityCLIAuthRequired) {
		return &app.Error{Status: http.StatusUnauthorized, Message: err.Error()}
	}
	name := strings.TrimSpace(prov.Name)
	if name == "" {
		name = prov.ID
	}
	if name == "" {
		name = "runtime"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &app.Error{Status: http.StatusGatewayTimeout, Message: fmt.Sprintf("%s timed out while loading models. Check your network or proxy connection and try again.", name)}
	}
	if errors.Is(err, context.Canceled) {
		return &app.Error{Status: http.StatusRequestTimeout, Message: "Model refresh canceled"}
	}
	return &app.Error{Status: http.StatusBadGateway, Message: fmt.Sprintf("Could not refresh models for %s", name)}
}

func (h *Host) composerMeta(ctx context.Context, g p.Grant, agentID, chatID, sessionID, runtimeOverride string, refresh bool) (p.ComposerMeta, error) {
	meta := p.ComposerMeta{
		Providers:     []p.ProviderCatalog{},
		StarredModels: h.loadStarredModels(ctx),
		Skills:        []p.Reference{},
	}

	// Resolve Agent visibility & working directory up front so catalog refresh
	// and cached lookup use the agent's workspace context when available.
	resolvedAgent := agentID
	agentVisible := false
	agentCWD := ""
	if resolvedAgent != "" {
		if err := h.App.Store.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM peer_agents WHERE hub=?1 AND space=?2 AND agent_id=?3)`,
			g.HubID, g.SpaceID, resolvedAgent).Scan(&agentVisible); err == nil && agentVisible {
			if ag, err := store.Get[model.Agent](ctx, h.App.Store.ReadDB(), "SELECT data FROM agents WHERE id=?", resolvedAgent); err == nil {
				if rawCWD := workspace.CWD(ag.Profile.Scope); rawCWD != "" {
					if canonical, err := workspace.Canonical(rawCWD); err == nil {
						agentCWD = canonical
					}
				}
			}
		}
	}
	preferredCWD := agentCWD
	if preferredCWD == "" {
		if home, err := os.UserHomeDir(); err == nil {
			if canonical, err := workspace.Canonical(home); err == nil {
				preferredCWD = canonical
			}
		}
	}

	permSettings, _ := h.App.PermissionSettings(ctx)
	providers, err := store.List[model.Provider](ctx, h.App.Store.DB, "SELECT data FROM providers ORDER BY rowid")
	if err != nil {
		return meta, err
	}

	var refreshedCatalogs map[string]*model.Catalog
	if refresh {
		refreshedCatalogs = map[string]*model.Catalog{}
		targetID := strings.TrimSpace(runtimeOverride)
		if targetID != "" {
			var targetProv *model.Provider
			for i := range providers {
				if providers[i].Enabled && providers[i].ID == targetID {
					targetProv = &providers[i]
					break
				}
			}
			if targetProv == nil {
				return meta, &app.Error{Status: http.StatusNotFound, Message: "Runtime not found"}
			}
			cat, refreshErr := h.App.RefreshCatalog(ctx, targetProv.ID, agentCWD)
			if refreshErr != nil {
				return meta, peerCatalogRefreshError(*targetProv, refreshErr)
			}
			refreshedCatalogs[targetProv.ID] = cat
		} else {
			enabled := make([]model.Provider, 0, len(providers))
			for _, prov := range providers {
				if prov.Enabled && prov.ID != "" {
					enabled = append(enabled, prov)
				}
			}
			var mu sync.Mutex
			var wg sync.WaitGroup
			providerErrors := map[string]string{}
			for _, prov := range enabled {
				wg.Add(1)
				go func(prov model.Provider) {
					defer wg.Done()
					cat, refreshErr := h.App.RefreshCatalog(ctx, prov.ID, agentCWD)
					mu.Lock()
					defer mu.Unlock()
					if refreshErr != nil {
						var ae *app.Error
						if !(errors.As(refreshErr, &ae) && ae.Status == http.StatusBadRequest) {
							providerErrors[prov.ID] = peerCatalogRefreshError(prov, refreshErr).Message
						}
						if cat != nil {
							refreshedCatalogs[prov.ID] = cat
						}
						return
					}
					refreshedCatalogs[prov.ID] = cat
				}(prov)
			}
			wg.Wait()
			if len(providerErrors) > 0 {
				meta.ProviderErrors = providerErrors
			}
		}
	}

	mapPermissions := func(items []model.PermissionInfo) []p.PermissionOption {
		if len(items) == 0 {
			return nil
		}
		out := make([]p.PermissionOption, 0, len(items))
		for _, opt := range items {
			if opt.ID == "" {
				continue
			}
			name, _ := clipped(opt.Name, 128)
			var desc string
			if opt.Description != nil {
				desc, _ = clipped(*opt.Description, 240)
			}
			out = append(out, p.PermissionOption{
				ID:           opt.ID,
				Name:         name,
				Description:  desc,
				Mode:         opt.Mode,
				NextTurnOnly: opt.NextTurnOnly,
			})
		}
		return out
	}
	for _, prov := range providers {
		if !prov.Enabled || prov.ID == "" {
			continue
		}
		hidden := map[string]bool{}
		for _, hm := range prov.HiddenModels {
			hidden[hm] = true
		}
		pc := p.ProviderCatalog{
			ID:       prov.ID,
			Name:     prov.Name,
			Type:     prov.Type,
			PluginID: prov.PluginID,
		}
		if pc.Name == "" {
			pc.Name = prov.ID
		}
		var (
			cat    model.Catalog
			catErr error
		)
		if refreshedCat, wasRefreshed := refreshedCatalogs[prov.ID]; wasRefreshed {
			if refreshedCat != nil {
				cat = *refreshedCat
			} else {
				catErr = sql.ErrNoRows
			}
		} else {
			cfgDir := provider.ConfigurationDirectory(prov)
			cat, catErr = store.Get[model.Catalog](
				ctx,
				h.App.Store.DB,
				`SELECT data FROM provider_catalogs
WHERE provider_id=?
ORDER BY
  CASE WHEN config_dir=? THEN 0 ELSE 1 END,
  updated_at DESC,
  CASE WHEN cwd=? THEN 0 ELSE 1 END,
  length(data) DESC
LIMIT 1`,
				prov.ID, cfgDir, preferredCWD,
			)
		}
		if catErr != nil {
			cat = model.Catalog{}
		}
		cat = provider.NormalizeCatalog(prov, cat)
		if catErr == nil || !provider.NeedsPermissionDiscovery(prov) {
			cat = provider.ApplyDefaultPermission(prov, cat, permSettings.DefaultMode)
		}
		pc.DefaultPermission = cat.DefaultPermission
		if len(cat.PolicyPermissions) > 0 {
			pc.PolicyPermissions = cat.PolicyPermissions
		}
		if len(cat.PolicyResolutions) > 0 {
			pc.PolicyResolutions = make(map[string]p.PermissionResolution, len(cat.PolicyResolutions))
			for k, v := range cat.PolicyResolutions {
				pc.PolicyResolutions[k] = p.PermissionResolution{
					Permission: v.Permission,
					Status:     string(v.Status),
				}
			}
		}
		pc.Permissions = mapPermissions(cat.Permissions)
		pc.LegacyPermissions = mapPermissions(cat.LegacyPermissions)
		if catErr == nil || cat.Capabilities != (model.ProviderCapabilities{}) {
			pc.Capabilities = &p.ProviderCapabilities{
				Steering: cat.Capabilities.Steering,
				Images:   cat.Capabilities.Images,
				Files:    cat.Capabilities.Files,
				MCP:      cat.Capabilities.MCP,
				Skills:   cat.Capabilities.Skills,
				Resume:   cat.Capabilities.Resume,
				Fork:     cat.Capabilities.Fork,
				ForkTurn: cat.Capabilities.ForkTurn,
			}
		}
		if catErr == nil {
			for _, mInfo := range cat.Models {
				if mInfo.ID == "" || hidden[mInfo.ID] {
					continue
				}
				name, _ := clipped(mInfo.Name, 128)
				pc.Models = append(pc.Models, p.ModelOption{
					ID:            mInfo.ID,
					Name:          name,
					Images:        mInfo.Images,
					ResolvedModel: mInfo.ResolvedModel,
					Efforts:       mInfo.Efforts,
					DefaultEffort: mInfo.DefaultEffort,
					Fast:          mInfo.Fast,
					Speeds:        mInfo.EffectiveSpeeds(),
				})
			}
			for _, cmd := range cat.Commands {
				if cmd.Name == "" {
					continue
				}
				desc, _ := clipped(cmd.Description, 180)
				hint, _ := clipped(cmd.ArgumentHint, 120)
				pc.Commands = append(pc.Commands, p.SlashCommand{
					Name:         cmd.Name,
					Description:  desc,
					ArgumentHint: hint,
				})
			}
		}
		meta.Providers = append(meta.Providers, pc)
		if !refresh {
			h.App.WarmCatalogIfStale(prov.ID, agentCWD)
		}
	}

	// Resolve Agent skills when a visible agent is supplied
	if resolvedAgent != "" && !agentVisible {
		return meta, nil
	}

	if resolvedAgent != "" {
		runtimeID := runtimeOverride
		if runtimeID == "" {
			_ = h.App.Store.DB.QueryRowContext(ctx, "SELECT coalesce(json_extract(data,'$.profile.provider'),'') FROM agents WHERE id=?", resolvedAgent).Scan(&runtimeID)
		}
		if runtimeID != "" {
			sCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			refs, err := h.App.Suggestions(sCtx, chatID, resolvedAgent, sessionID, "", "slash", runtimeID, "")
			cancel()
			if err != nil {
				// Cold provider CLI probes can exceed 3s; fall back immediately to
				// the Host SkillIndex + cached catalog commands so mobile/Cloud
				// never render an empty Skills list while the probe finishes warming.
				refs, err = h.App.FastSkillSuggestions(ctx, chatID, resolvedAgent, sessionID, "", "slash", runtimeID)
			}
			if err == nil {
				for _, ref := range refs {
					desc, _ := clipped(ref.Description, 180)
					hint, _ := clipped(ref.ArgumentHint, 120)
					meta.Skills = append(meta.Skills, p.Reference{
						Kind:         ref.Kind,
						Name:         ref.Name,
						ID:           ref.ID,
						Path:         ref.Path,
						Provider:     ref.Provider,
						Description:  desc,
						ArgumentHint: hint,
					})
				}
			}
		}
	}

	return meta, nil
}
