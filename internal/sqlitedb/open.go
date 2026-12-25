package sqlitedb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"lever/internal/secretstore"
)

const (
	defaultBusyTimeout = 5 * time.Second
	defaultReadMaxOpen = 4
)

// OpenOptions controls SQLite connection pool and PRAGMA setup.
type OpenOptions struct {
	BusyTimeout        time.Duration
	ReadMaxOpen        int
	DisableForeignKeys bool
}

func (o OpenOptions) busyTimeoutMillis() int64 {
	d := o.BusyTimeout
	if d <= 0 {
		d = defaultBusyTimeout
	}
	return max(int64(d/time.Millisecond), 1)
}

func (o OpenOptions) readMaxOpen() int {
	if o.ReadMaxOpen <= 0 {
		return defaultReadMaxOpen
	}
	return o.ReadMaxOpen
}

// FileURI builds a normalized SQLite file: URI for path with rawQuery.
func FileURI(path, rawQuery string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	slash := filepath.ToSlash(abs)
	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}
	u := url.URL{Scheme: "file", Path: slash, RawQuery: rawQuery}
	return u.String(), nil
}

// OpenWriter opens a single-connection WAL writer pool with immediate
// transactions, NORMAL synchronous durability, and MEMORY temp store.
func OpenWriter(path string, opts OpenOptions) (*sql.DB, error) {
	parts := []string{
		"_txlock=immediate",
		fmt.Sprintf("_pragma=busy_timeout(%d)", opts.busyTimeoutMillis()),
		"_pragma=temp_store(MEMORY)",
		"_pragma=synchronous(NORMAL)",
		"_pragma=cache_size(-32000)",
		"_pragma=journal_size_limit(67108864)",
	}
	if !opts.DisableForeignKeys {
		parts = append(parts, "_pragma=foreign_keys(1)")
	}
	uri, err := FileURI(path, strings.Join(parts, "&"))
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if _, err := db.Exec("PRAGMA journal_mode=WAL;"); err != nil {
		_ = db.Close()
		return nil, err
	}
	_ = secretstore.HardenFile(path)
	_ = secretstore.HardenFile(path + "-wal")
	_ = secretstore.HardenFile(path + "-shm")
	return db, nil
}

// OpenReader opens a concurrent read-only WAL connection pool and verifies it
// can connect before returning.
func OpenReader(path string, opts OpenOptions) (*sql.DB, error) {
	query := fmt.Sprintf("mode=ro&_pragma=busy_timeout(%d)&_pragma=query_only(1)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-16000)", opts.busyTimeoutMillis())
	uri, err := FileURI(path, query)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		return nil, err
	}
	readConns := opts.readMaxOpen()
	db.SetMaxOpenConns(readConns)
	db.SetMaxIdleConns(readConns)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

// OpenExternalReadOnly opens an externally managed SQLite file read-only.
// When no -shm file exists and -wal is missing or empty, immutable=1 avoids
// WAL index creation failures on closed databases.
func OpenExternalReadOnly(path string, busyTimeout time.Duration) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if busyTimeout <= 0 {
		busyTimeout = time.Second
	}
	query := url.Values{
		"mode":   {"ro"},
		"_pragma": {fmt.Sprintf("busy_timeout(%d)", max(int64(busyTimeout/time.Millisecond), 1)), "query_only(1)"},
	}
	if _, err := os.Stat(abs + "-shm"); errors.Is(err, os.ErrNotExist) {
		if wal, walErr := os.Stat(abs + "-wal"); errors.Is(walErr, os.ErrNotExist) || (walErr == nil && wal.Size() <= 32) {
			query.Set("immutable", "1")
		}
	}
	uri, err := FileURI(abs, query.Encode())
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	return db, nil
}

// Optimize runs SQLite's lightweight query planner maintenance before close.
func Optimize(db *sql.DB) {
	if db == nil {
		return
	}
	_, _ = db.Exec("PRAGMA optimize;")
}

// CheckIntegrity runs a fast structural check and returns ErrCorrupt if SQLite
// reports any corruption.
func CheckIntegrity(ctx context.Context, db *sql.DB) error {
	var result string
	if err := db.QueryRowContext(ctx, "PRAGMA quick_check(1)").Scan(&result); err != nil {
		if IsCorruptionError(err) {
			return fmt.Errorf("%w: %v", ErrCorrupt, err)
		}
		return err
	}
	if result != "ok" {
		return fmt.Errorf("%w: %s", ErrCorrupt, result)
	}
	return nil
}

// VacuumBackup creates a consistent point-in-time snapshot of db at destPath
// via VACUUM INTO and atomic rename.
func VacuumBackup(ctx context.Context, db *sql.DB, destPath string) error {
	dir := filepath.Dir(destPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(destPath)+".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	// VACUUM INTO requires the destination file not to exist yet.
	_ = os.Remove(tmpPath)
	defer os.Remove(tmpPath)

	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", tmpPath); err != nil {
		return err
	}
	_ = secretstore.HardenFile(tmpPath)
	if err := os.Rename(tmpPath, destPath); err != nil {
		return err
	}
	_ = secretstore.HardenFile(destPath)
	return nil
}
