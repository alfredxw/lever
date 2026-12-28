package app

import "lever/internal/footprint"

// Footprints returns the strictly local closed-vocabulary diagnostic ledger.
func (a *App) Footprints() *footprint.Ledger {
	if a == nil {
		return nil
	}
	return a.footprints
}

// DiagnosticFootprints returns sanitized counts, recent entries, and export text.
func (a *App) DiagnosticFootprints(limit int) footprint.Snapshot {
	if a == nil || a.footprints == nil {
		return footprint.Snapshot{Recent: []footprint.PublicEntry{}}
	}
	return a.footprints.Snapshot(limit)
}

// ClearDiagnosticFootprints deletes local diagnostic footprint history.
func (a *App) ClearDiagnosticFootprints() error {
	if a == nil || a.footprints == nil {
		return nil
	}
	return a.footprints.Clear()
}
