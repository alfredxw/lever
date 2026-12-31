package sqlitedb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ErrSchemaTooNew is returned when a database's schema version is higher than
// the current binary supports. Callers must fail closed and never mutate it.
var ErrSchemaTooNew = errors.New("database schema version is newer than this binary")

// ErrCorrupt is returned when SQLite reports structural database corruption.
var ErrCorrupt = errors.New("database file appears corrupted")

// SchemaTooNewError carries concrete database and binary schema versions.
type SchemaTooNewError struct {
	Label           string
	DatabaseVersion int
	BinaryVersion   int
}

func (e *SchemaTooNewError) Error() string {
	label := e.Label
	if label == "" {
		label = "database"
	}
	return fmt.Sprintf("%s schema version %d is newer than this binary (supports up to %d); please upgrade Lever before opening this data directory",
		label, e.DatabaseVersion, e.BinaryVersion)
}

func (e *SchemaTooNewError) Unwrap() error {
	return ErrSchemaTooNew
}

// MigrationProgress reports a pending migration step to callers such as the
// desktop startup watchdog.
type MigrationProgress struct {
	Step    int    `json:"step"`
	Total   int    `json:"total"`
	Version int    `json:"version"`
	Name    string `json:"name"`
}

// Migration defines a single numbered schema or data migration step.
type Migration struct {
	Version int
	Name    string
	// DisableForeignKeys runs PRAGMA foreign_keys=OFF outside the transaction,
	// validates PRAGMA foreign_key_check before committing, and always restores
	// PRAGMA foreign_keys=ON afterward.
	DisableForeignKeys bool
	Up                 func(ctx context.Context, tx *sql.Tx) error
}

// MigrateOptions configures Migrate for a SQLite database.
type MigrateOptions struct {
	Label        string // Human-readable DB label used in error messages (e.g. "Lever" or "Hub")
	DBPath       string // Optional path for pre-migration VACUUM INTO backup snapshots
	FreshVersion int    // Schema version stamped on a brand-new empty database
	FreshName    string // Name recorded in schema_migrations for a fresh database
	InitFresh    func(ctx context.Context, tx *sql.Tx) error
	Migrations   []Migration
	OnProgress   func(MigrationProgress)
}

const schemaMigrationsDDL = `CREATE TABLE IF NOT EXISTS schema_migrations(
	version INTEGER PRIMARY KEY,
	name TEXT NOT NULL,
	applied_at INTEGER NOT NULL
)`

const hasUserTablesSQL = "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' AND name <> 'schema_migrations')"

// Migrate enforces fail-closed version checks, initializes fresh databases, and
// applies pending numbered migrations atomically (one transaction per step)
// while keeping schema_migrations and PRAGMA user_version in lockstep.
func Migrate(ctx context.Context, db *sql.DB, opts MigrateOptions) error {
	latestVersion := opts.FreshVersion
	prevVersion := 0
	for _, m := range opts.Migrations {
		if m.Version <= 0 || m.Version <= prevVersion {
			return fmt.Errorf("migrations must have strictly increasing positive versions (got %d after %d)", m.Version, prevVersion)
		}
		if m.Name == "" || m.Up == nil {
			return fmt.Errorf("migration %d requires non-empty name and Up handler", m.Version)
		}
		prevVersion = m.Version
		if m.Version > latestVersion {
			latestVersion = m.Version
		}
	}
	if latestVersion <= 0 {
		return errors.New("Migrate requires a positive target schema version")
	}

	var currentVersion int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&currentVersion); err != nil {
		if IsCorruptionError(err) {
			return fmt.Errorf("%w: %v", ErrCorrupt, err)
		}
		return err
	}

	var hasMigrationsTable bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='schema_migrations')").Scan(&hasMigrationsTable); err != nil {
		if IsCorruptionError(err) {
			return fmt.Errorf("%w: %v", ErrCorrupt, err)
		}
		return err
	}
	var maxRecorded int
	if hasMigrationsTable {
		if err := db.QueryRowContext(ctx, "SELECT COALESCE(MAX(version), 0) FROM schema_migrations").Scan(&maxRecorded); err != nil {
			return err
		}
	}
	if ahead := max(currentVersion, maxRecorded); ahead > latestVersion {
		return &SchemaTooNewError{
			Label:           opts.Label,
			DatabaseVersion: ahead,
			BinaryVersion:   latestVersion,
		}
	}

	var hasUserTables bool
	if err := db.QueryRowContext(ctx, hasUserTablesSQL).Scan(&hasUserTables); err != nil {
		return err
	}

	// Fast path: database is already at the current schema version.
	if currentVersion == latestVersion && hasUserTables {
		return nil
	}

	// Fresh database initialization: create current schema in a single transaction.
	if !hasUserTables && currentVersion == 0 && opts.InitFresh != nil {
		freshName := opts.FreshName
		if freshName == "" {
			freshName = fmt.Sprintf("init_v%d", latestVersion)
		}
		return runTxMigration(ctx, db, Migration{
			Version: latestVersion,
			Name:    freshName,
			Up:      opts.InitFresh,
		})
	}

	// Collect pending migrations strictly above currentVersion.
	var pending []Migration
	for _, m := range opts.Migrations {
		if m.Version > currentVersion {
			pending = append(pending, m)
		}
	}
	if len(pending) == 0 {
		return stampVersion(ctx, db, latestVersion, fmt.Sprintf("baseline_v%d", latestVersion))
	}

	// Protect existing user data with a pre-migration snapshot before modifying schema.
	var canPrune bool
	if opts.DBPath != "" && hasUserTables {
		var err error
		canPrune, err = backupBeforeMigration(ctx, db, opts.DBPath, latestVersion)
		if err != nil {
			return fmt.Errorf("backup database before migration to v%d: %w", latestVersion, err)
		}
	}

	for idx, m := range pending {
		if opts.OnProgress != nil {
			opts.OnProgress(MigrationProgress{
				Step:    idx + 1,
				Total:   len(pending),
				Version: m.Version,
				Name:    m.Name,
			})
		}
		if err := runTxMigration(ctx, db, m); err != nil {
			return fmt.Errorf("migration v%d (%s): %w", m.Version, m.Name, err)
		}
	}
	if canPrune {
		pruneOldMigrationBackups(ctx, opts.DBPath, latestVersion)
	}
	return nil
}

func runTxMigration(ctx context.Context, db *sql.DB, m Migration) error {
	if m.DisableForeignKeys {
		if _, err := db.ExecContext(ctx, "PRAGMA foreign_keys=OFF"); err != nil {
			return err
		}
		defer func() { _, _ = db.Exec("PRAGMA foreign_keys=ON") }()
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, schemaMigrationsDDL); err != nil {
		return err
	}
	if err := m.Up(ctx, tx); err != nil {
		return err
	}
	if m.DisableForeignKeys {
		if err := checkForeignKeys(ctx, tx); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT OR REPLACE INTO schema_migrations(version, name, applied_at) VALUES(?, ?, ?)",
		m.Version, m.Name, time.Now().Unix(),
	); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version=%d", m.Version)); err != nil {
		return err
	}
	return tx.Commit()
}

func stampVersion(ctx context.Context, db *sql.DB, version int, name string) error {
	return runTxMigration(ctx, db, Migration{
		Version: version,
		Name:    name,
		Up:      func(context.Context, *sql.Tx) error { return nil },
	})
}

func checkForeignKeys(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return err
	}
	defer rows.Close()
	if rows.Next() {
		var table, parent string
		var rowid sql.NullInt64
		var fkid int
		if scanErr := rows.Scan(&table, &rowid, &parent, &fkid); scanErr != nil {
			return fmt.Errorf("foreign key integrity violation after migration: %w", scanErr)
		}
		return fmt.Errorf("foreign key integrity violation in table %q (rowid=%v -> %q)", table, rowid.Int64, parent)
	}
	return rows.Err()
}

// Reuse the original snapshot on retry. If the managed path is occupied by
// something else, keep it and make a separate snapshot before touching data.
func backupBeforeMigration(ctx context.Context, db *sql.DB, dbPath string, targetVersion int) (canPrune bool, err error) {
	prefix := fmt.Sprintf("%s.pre-v%d", dbPath, targetVersion)
	for attempt := 0; ; attempt++ {
		path := prefix + ".bak"
		if attempt > 0 {
			path = fmt.Sprintf("%s.recovery-%d.bak", prefix, attempt)
		}
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			return attempt == 0, VacuumBackup(ctx, db, path)
		}
		if err != nil {
			return false, err
		}
		if info.Mode().IsRegular() && isMigrationSnapshot(ctx, path, targetVersion) {
			return attempt == 0, nil
		}
	}
}

func isMigrationSnapshot(ctx context.Context, path string, targetVersion int) bool {
	snapshot, err := OpenExternalReadOnly(path, 0)
	if err != nil {
		return false
	}
	defer snapshot.Close()
	var version int
	if err := snapshot.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version < 0 || version >= targetVersion {
		return false
	}
	var hasTables bool
	return snapshot.QueryRowContext(ctx, hasUserTablesSQL).Scan(&hasTables) == nil && hasTables
}

// Only prune older snapshots with the exact name generated above. Users may
// keep their own backups and snapshots from newer versions in this directory.
func pruneOldMigrationBackups(ctx context.Context, dbPath string, targetVersion int) {
	dir := filepath.Dir(dbPath)
	prefix := filepath.Base(dbPath) + ".pre-v"
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if !e.Type().IsRegular() || !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".bak") {
			continue
		}
		digits := strings.TrimSuffix(strings.TrimPrefix(name, prefix), ".bak")
		version, err := strconv.Atoi(digits)
		if err != nil || version <= 0 || version >= targetVersion || strconv.Itoa(version) != digits {
			continue
		}
		path := filepath.Join(dir, name)
		if isMigrationSnapshot(ctx, path, version) {
			_ = os.Remove(path)
		}
	}
}
