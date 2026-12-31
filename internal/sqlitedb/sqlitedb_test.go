package sqlitedb

import (
	"context"
	"database/sql"
	"errors"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestWellFormedEnvFiltersMalformedEntries(t *testing.T) {
	got := wellFormedEnv([]string{
		"PATH=/usr/bin",
		"BROKEN_ENTRY_WITHOUT_EQUALS",
		"=C:=C:\\work",
		"",
		"EMPTY_VAL=",
	})
	want := []string{"PATH=/usr/bin", "=C:=C:\\work", "EMPTY_VAL="}
	if !slices.Equal(got, want) {
		t.Fatalf("wellFormedEnv = %v, want %v", got, want)
	}
}

func TestMigrateLifecycleAndFailClosedVersionGuard(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "app.db")

	// 1. Fresh DB initializes directly at v2 without running legacy upgrades or creating a backup.
	db, err := OpenWriter(dbPath, OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var v1Ran, v2Ran bool
	opts := MigrateOptions{
		Label:        "TestDB",
		DBPath:       dbPath,
		FreshVersion: 2,
		FreshName:    "init_v2",
		InitFresh: func(ctx context.Context, tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, "CREATE TABLE items(id TEXT PRIMARY KEY, label TEXT NOT NULL DEFAULT '')")
			return err
		},
		Migrations: []Migration{
			{
				Version: 1,
				Name:    "v1",
				Up: func(ctx context.Context, tx *sql.Tx) error {
					v1Ran = true
					_, err := tx.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS items(id TEXT PRIMARY KEY)")
					return err
				},
			},
			{
				Version: 2,
				Name:    "add_label",
				Up: func(ctx context.Context, tx *sql.Tx) error {
					v2Ran = true
					_, err := tx.ExecContext(ctx, "ALTER TABLE items ADD COLUMN label TEXT NOT NULL DEFAULT ''")
					return err
				},
			},
		},
	}
	if err := Migrate(ctx, db, opts); err != nil {
		t.Fatalf("fresh migrate: %v", err)
	}
	if v1Ran || v2Ran {
		t.Fatalf("fresh init should not run incremental migrations: v1=%v v2=%v", v1Ran, v2Ran)
	}
	if _, err := os.Stat(dbPath + ".pre-v2.bak"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("fresh init should not create pre-migration backup: err=%v", err)
	}

	// Verify WAL + NORMAL + reader pool work.
	var journalMode string
	var syncMode int
	if err := db.QueryRow("PRAGMA journal_mode").Scan(&journalMode); err != nil || journalMode != "wal" {
		t.Fatalf("journal_mode = %q (%v), want wal", journalMode, err)
	}
	if err := db.QueryRow("PRAGMA synchronous").Scan(&syncMode); err != nil || syncMode != 1 {
		t.Fatalf("synchronous = %d (%v), want 1 (NORMAL)", syncMode, err)
	}
	rdb, err := OpenReader(dbPath, OpenOptions{ReadMaxOpen: 4})
	if err != nil {
		t.Fatalf("OpenReader: %v", err)
	}
	_ = rdb.Close()

	// 2. Simulate downgrade: bump user_version to 3 and verify fail-closed ErrSchemaTooNew.
	if _, err := db.Exec("PRAGMA user_version=3"); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(ctx, db, opts); !errors.Is(err, ErrSchemaTooNew) {
		t.Fatalf("expected ErrSchemaTooNew, got %v", err)
	}
	_ = db.Close()

	// 3. Upgrade existing v1 DB -> v2: creates pre-v2 backup, reports progress, bumps user_version.
	legacyPath := filepath.Join(t.TempDir(), "legacy.db")
	legacyDB, err := OpenWriter(legacyPath, OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer legacyDB.Close()
	if _, err := legacyDB.Exec("CREATE TABLE items(id TEXT PRIMARY KEY); INSERT INTO items VALUES('a'); PRAGMA user_version=1;"); err != nil {
		t.Fatal(err)
	}
	var progress []MigrationProgress
	upgradeOpts := opts
	upgradeOpts.DBPath = legacyPath
	upgradeOpts.OnProgress = func(p MigrationProgress) { progress = append(progress, p) }
	if err := Migrate(ctx, legacyDB, upgradeOpts); err != nil {
		t.Fatalf("upgrade migrate: %v", err)
	}
	if len(progress) != 1 || progress[0].Step != 1 || progress[0].Total != 1 || progress[0].Version != 2 || progress[0].Name != "add_label" {
		t.Fatalf("unexpected progress: %+v", progress)
	}
	if _, err := os.Stat(legacyPath + ".pre-v2.bak"); err != nil {
		t.Fatalf("expected pre-migration backup: %v", err)
	}
	var ver int
	if err := legacyDB.QueryRow("PRAGMA user_version").Scan(&ver); err != nil || ver != 2 {
		t.Fatalf("user_version = %d (%v), want 2", ver, err)
	}
}

func TestMigratePrunesOnlyOlderManagedBackupsAfterSuccess(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "lever.db")
	db, err := OpenWriter(path, OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE items(label TEXT); INSERT INTO items VALUES ('original')"); err != nil {
		t.Fatal(err)
	}
	older := []string{".pre-v1.bak", ".pre-v9.bak", ".pre-v10.bak"}
	for _, suffix := range older {
		if err := VacuumBackup(ctx, db, path+suffix); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec("PRAGMA user_version=9"); err != nil {
		t.Fatal(err)
	}
	preserved := []string{
		".pre-vacation.bak", ".pre-v9.manual.bak", ".pre-v0.11-upgrade.bak",
		".pre-v0.bak", ".pre-v+2.bak", ".pre-v03.bak", ".pre-v12.bak",
	}
	for _, suffix := range preserved {
		if err := os.WriteFile(path+suffix, []byte("archive"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(path+".pre-v9.manual.bak", path+".pre-v8.bak"); err == nil {
		preserved = append(preserved, ".pre-v8.bak")
	}
	checkPreserved := func(suffixes []string) {
		t.Helper()
		for _, suffix := range suffixes {
			if data, err := os.ReadFile(path + suffix); err != nil || string(data) != "archive" {
				t.Errorf("backup %s changed or disappeared: %q (%v)", suffix, data, err)
			}
		}
	}
	failure := errors.New("interrupted upgrade")
	opts := MigrateOptions{DBPath: path, Migrations: []Migration{
		{Version: 10, Name: "add_item", Up: func(ctx context.Context, tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, "INSERT INTO items VALUES ('intermediate')")
			return err
		}},
		{Version: 11, Name: "finish", Up: func(context.Context, *sql.Tx) error { return failure }},
	}}
	if err := Migrate(ctx, db, opts); !errors.Is(err, failure) {
		t.Fatalf("first migration = %v, want interrupted upgrade", err)
	}
	checkPreserved(preserved)
	for _, suffix := range older {
		if _, err := os.Stat(path + suffix); err != nil {
			t.Fatalf("failed migration lost %s: %v", suffix, err)
		}
	}
	target := path + ".pre-v11.bak"
	before, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}

	// Retry from the committed intermediate version, reusing the original snapshot.
	opts.Migrations[1].Up = func(context.Context, *sql.Tx) error { return nil }
	if err := Migrate(ctx, db, opts); err != nil {
		t.Fatal(err)
	}
	if after, err := os.Stat(target); err != nil || !os.SameFile(before, after) {
		t.Fatalf("retry replaced the pre-upgrade snapshot: %v", err)
	}
	snapshot, err := OpenExternalReadOnly(target, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer snapshot.Close()
	var version int
	if err := snapshot.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 9 {
		t.Fatalf("snapshot user_version = %d (%v), want 9", version, err)
	}
	checkPreserved(preserved)
	for _, suffix := range older {
		if _, err := os.Stat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("old backup %s was not pruned: %v", suffix, err)
		}
	}
}

func TestMigratePreservesOlderBackupIfTargetIsNotASnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lever.db")
	db, err := OpenWriter(path, OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE items(label TEXT); PRAGMA user_version=1"); err != nil {
		t.Fatal(err)
	}
	if err := VacuumBackup(t.Context(), db, path+".pre-v1.bak"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".pre-v2.bak", []byte("manual archive"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO items VALUES ('unsaved since last backup')"); err != nil {
		t.Fatal(err)
	}
	err = Migrate(t.Context(), db, MigrateOptions{DBPath: path, Migrations: []Migration{
		{Version: 2, Name: "upgrade", Up: func(ctx context.Context, tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, "DELETE FROM items")
			return err
		}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".pre-v1.bak"); err != nil {
		t.Fatalf("only usable snapshot lost: %v", err)
	}
	snapshot, err := OpenExternalReadOnly(path+".pre-v2.recovery-1.bak", 0)
	if err != nil {
		t.Errorf("no fallback snapshot: %v", err)
	} else {
		var label string
		if err := snapshot.QueryRow("SELECT label FROM items").Scan(&label); err != nil || label != "unsaved since last backup" {
			t.Errorf("fallback snapshot lost the original row: %q (%v)", label, err)
		}
		snapshot.Close()
	}
	err = Migrate(t.Context(), db, MigrateOptions{DBPath: path, Migrations: []Migration{
		{Version: 3, Name: "next", Up: func(context.Context, *sql.Tx) error { return nil }},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path + ".pre-v2.bak"); err != nil || string(data) != "manual archive" {
		t.Fatalf("unrelated destination was overwritten: %q (%v)", data, err)
	}
}

func TestMigrateRollsBackUserVersionAndEnforcesForeignKeyCheck(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "fk.db")
	db, err := OpenWriter(dbPath, OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if _, err := db.Exec(`
CREATE TABLE parents(id TEXT PRIMARY KEY);
CREATE TABLE children(id TEXT PRIMARY KEY, parent_id TEXT NOT NULL REFERENCES parents(id));
INSERT INTO parents VALUES('p1');
INSERT INTO children VALUES('c1', 'p1');
PRAGMA user_version=1;`); err != nil {
		t.Fatal(err)
	}

	// Migration that disables FK checks and leaves an orphan row must roll back cleanly,
	// preserving user_version=1 and restoring PRAGMA foreign_keys=ON.
	err = Migrate(ctx, db, MigrateOptions{
		Migrations: []Migration{
			{
				Version:            2,
				Name:               "broken_fk_rebuild",
				DisableForeignKeys: true,
				Up: func(ctx context.Context, tx *sql.Tx) error {
					_, err := tx.ExecContext(ctx, "DELETE FROM parents WHERE id='p1'")
					return err
				},
			},
		},
	})
	if err == nil {
		t.Fatal("expected foreign_key_check failure")
	}
	var ver, fk int
	if err := db.QueryRow("PRAGMA user_version").Scan(&ver); err != nil || ver != 1 {
		t.Fatalf("user_version after rollback = %d (%v), want 1", ver, err)
	}
	if err := db.QueryRow("PRAGMA foreign_keys").Scan(&fk); err != nil || fk != 1 {
		t.Fatalf("foreign_keys after rollback = %d (%v), want 1", fk, err)
	}
}

// TestNoDirectModerncSQLiteImports enforces that every package in internal/
// reaches modernc.org/sqlite through internal/sqlitedb so the libc environment
// guard always runs before the first SQLite open.
func TestNoDirectModerncSQLiteImports(t *testing.T) {
	internalRoot := filepath.Clean("..")
	fset := token.NewFileSet()
	err := filepath.WalkDir(internalRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if filepath.Base(path) == "sqlitedb" && filepath.Dir(path) == internalRoot {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		file, parseErr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if parseErr != nil {
			return parseErr
		}
		for _, imp := range file.Imports {
			unquoted, _ := strconv.Unquote(imp.Path.Value)
			if unquoted == "modernc.org/sqlite" || strings.HasPrefix(unquoted, "modernc.org/sqlite/") {
				t.Errorf("%s imports %q directly; use lever/internal/sqlitedb instead", path, unquoted)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk internal/: %v", err)
	}
}
