package app

import (
	"context"
	"fmt"
	"sort"

	"lever/internal/model"
	"lever/internal/store"
)

// WorksSnapshot reads the complete Works state for a remote board in one request.
func (a *App) WorksSnapshot(ctx context.Context) (model.WorksSnapshot, error) {
	var out model.WorksSnapshot
	a.notesMu.Lock()
	catalog, err := a.readNotes(ctx)
	if err == nil && (len(catalog.changedNoteIDs) > 0 || len(catalog.removedNoteIDs) > 0) {
		a.reconcileCatalogNoteIssuesLocked(ctx, catalog)
	}
	a.notesMu.Unlock()
	if err != nil {
		out.NotesError = err.Error()
	} else if catalog.unavailable != nil {
		out.NotesError = catalog.unavailable.Error()
	} else if len(catalog.broken) > 0 {
		paths := make([]string, 0, len(catalog.broken))
		for p := range catalog.broken {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		first := catalog.broken[paths[0]].Error()
		if len(paths) == 1 {
			out.NotesError = first
		} else {
			out.NotesError = fmt.Sprintf("%s（另有 %d 篇笔记读取失败）", first, len(paths)-1)
		}
	}
	if out.Issues, err = a.Issues(ctx); err != nil {
		return out, err
	}
	issuesByID := make(map[string]model.Issue, len(out.Issues))
	for _, iss := range out.Issues {
		issuesByID[iss.ID] = iss
	}
	out.Notes = make([]model.TaskNoteSummary, len(catalog.summaries))
	copy(out.Notes, catalog.summaries)
	for i := range out.Notes {
		note := &out.Notes[i]
		if note.State == model.TaskNoteDeleted || note.Conflict != "" {
			continue
		}
		noteTasks := catalog.noteTasks[note.ID]
		if len(noteTasks) == 0 {
			continue
		}
		var stats model.NoteTaskStats
		for _, task := range noteTasks {
			iss, promoted := issuesByID[task.ID]
			if promoted && iss.Archived {
				continue
			}
			stats.Total++
			if promoted {
				switch iss.BoardStatus {
				case model.IssueBoardStatusDone:
					stats.Done++
				case model.IssueBoardStatusRunning, model.IssueBoardStatusQueued:
					stats.Running++
				case model.IssueBoardStatusAttention:
					stats.Attention++
				case model.IssueBoardStatusReview:
					stats.Review++
				}
			} else if task.Done {
				stats.Done++
			}
		}
		if stats.Total > 0 {
			s := stats
			note.TaskStats = &s
		}
	}
	if out.Views, err = a.TaskViews(ctx); err != nil {
		return out, err
	}
	if out.Sources, err = a.TaskSources(ctx); err != nil {
		return out, err
	}
	if out.ReminderSettings, err = a.TaskReminderSettings(ctx); err != nil {
		return out, err
	}
	if out.DispatchSettings, err = a.TaskDispatchSettings(ctx); err != nil {
		return out, err
	}
	bookmark, err := a.BookmarkNote(ctx)
	if err != nil {
		return out, err
	}
	out.BookmarkNoteID = bookmark.NoteID
	if out.TriageSnapshot, err = a.LatestTaskTriage(ctx); err != nil {
		return out, err
	}
	agents, err := store.List[model.Agent](ctx, a.Store.DB, "SELECT data FROM agents WHERE coalesce(json_extract(data,'$.archived'),0)=0")
	if err != nil {
		return out, err
	}
	out.AgentQueues = make(map[string]model.AgentTaskQueueSettings, len(agents))
	for _, ag := range agents {
		tc, ti, tp := ag.Profile.TaskConcurrency, ag.Profile.TaskStartIntervalMinutes, ag.Profile.TaskQueuePaused
		out.AgentQueues[ag.ID] = model.AgentTaskQueueSettings{
			TaskConcurrency:          &tc,
			TaskStartIntervalMinutes: &ti,
			TaskQueuePaused:          &tp,
		}
	}
	return out, nil
}

// AutomationSnapshot reads plans, recent runs and the event types an editor can choose.
func (a *App) AutomationSnapshot(ctx context.Context) (model.AutomationSnapshot, error) {
	var out model.AutomationSnapshot
	var err error
	if out.Automations, err = a.Automations(ctx); err != nil {
		return out, err
	}
	if out.Runs, err = a.AllAutomationRuns(ctx, 120); err != nil {
		return out, err
	}
	plugins, err := a.Plugins(ctx)
	if err != nil {
		return out, err
	}
	out.EventTypes = []model.AutomationEventType{}
	for _, plugin := range plugins {
		for _, source := range plugin.Manifest.Contributes.EventSources {
			label := source.Name
			if !plugin.Builtin && plugin.Manifest.Name != source.Name {
				label = plugin.Manifest.Name + " · " + source.Name
			}
			out.EventTypes = append(out.EventTypes, model.AutomationEventType{
				PluginID: plugin.ID, Enabled: plugin.Enabled && plugin.Installed, Label: label, Contribution: source,
			})
		}
	}
	return out, nil
}
