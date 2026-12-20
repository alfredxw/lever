package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"lever/internal/model"
	"lever/internal/store"
)

const (
	worksOrganizationSettingKey = "works_organization"
	maxWorksOrganizationIDs     = 500
	maxWorksOrganizationIDLen   = 128
)

func normalizeWorksOrganizationIDs(ids []string) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if len(id) > maxWorksOrganizationIDLen || strings.ContainsAny(id, "\x00\r\n") {
			return nil, invalid("Invalid Works organization item ID")
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
		if len(out) > maxWorksOrganizationIDs {
			return nil, invalid("Too many Works organization entries")
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func normalizeWorksOrganization(in model.WorksOrganizationSettings) (model.WorksOrganizationSettings, error) {
	var out model.WorksOrganizationSettings
	var err error
	if out.PinnedProjectIDs, err = normalizeWorksOrganizationIDs(in.PinnedProjectIDs); err != nil {
		return out, err
	}
	if out.ProjectOrder, err = normalizeWorksOrganizationIDs(in.ProjectOrder); err != nil {
		return out, err
	}
	if out.PinnedNoteIDs, err = normalizeWorksOrganizationIDs(in.PinnedNoteIDs); err != nil {
		return out, err
	}
	if out.NoteOrder, err = normalizeWorksOrganizationIDs(in.NoteOrder); err != nil {
		return out, err
	}
	return out, nil
}

func (a *App) WorksOrganization(ctx context.Context) (model.WorksOrganizationSettings, error) {
	var raw string
	err := a.Store.DB.QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", worksOrganizationSettingKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return model.WorksOrganizationSettings{}, nil
	}
	if err != nil {
		return model.WorksOrganizationSettings{}, err
	}
	var parsed model.WorksOrganizationSettings
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return model.WorksOrganizationSettings{}, nil
	}
	clean, err := normalizeWorksOrganization(parsed)
	if err != nil {
		return model.WorksOrganizationSettings{}, nil
	}
	return clean, nil
}

func (a *App) SaveWorksOrganization(ctx context.Context, input model.WorksOrganizationSettings) (model.WorksOrganizationSettings, error) {
	clean, err := normalizeWorksOrganization(input)
	if err != nil {
		return model.WorksOrganizationSettings{}, err
	}
	empty := len(clean.PinnedProjectIDs) == 0 &&
		len(clean.ProjectOrder) == 0 &&
		len(clean.PinnedNoteIDs) == 0 &&
		len(clean.NoteOrder) == 0
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		if empty {
			if _, err := tx.ExecContext(ctx, "DELETE FROM settings WHERE key=?", worksOrganizationSettingKey); err != nil {
				return err
			}
		} else {
			if _, err := tx.ExecContext(ctx, `
INSERT INTO settings(key,value) VALUES(?,?)
ON CONFLICT(key) DO UPDATE SET value=excluded.value`, worksOrganizationSettingKey, store.JSON(clean)); err != nil {
				return err
			}
		}
		return store.Event(tx, model.Event{Type: "works-organization"})
	})
	return clean, err
}
