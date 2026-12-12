// Package sqlitedb is Lever's single entry point for opening, configuring,
// migrating, and maintaining embedded SQLite databases.
//
// Packages that access SQLite should use sqlitedb (or blank-import it) instead
// of importing modernc.org/sqlite directly. modernc's CGo-free libc takes a
// snapshot of os.Environ on the first getenv call and panics if any entry lacks
// "=" (which some launchers and DLP tools inject on macOS/Windows). Sanitizing
// the environment in init before the driver runs prevents startup crashes.
package sqlitedb

import (
	"database/sql/driver"
	"errors"
	"os"
	"strings"

	"modernc.org/libc"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func init() {
	libc.SetEnviron(nil, wellFormedEnv(os.Environ()))
}

// wellFormedEnv drops malformed environment entries lacking "=" while keeping
// Windows drive-letter entries like "=C:=C:\..." intact.
func wellFormedEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if strings.Contains(kv, "=") {
			out = append(out, kv)
		}
	}
	return out
}

// IsTransientError reports whether err is a transient SQLite lock/IO failure
// that callers may safely retry.
func IsTransientError(err error) bool {
	if errors.Is(err, driver.ErrBadConn) {
		return true
	}
	var failure *sqlite.Error
	if !errors.As(err, &failure) {
		return false
	}
	switch failure.Code() & 0xff {
	case sqlite3.SQLITE_BUSY,
		sqlite3.SQLITE_LOCKED,
		sqlite3.SQLITE_IOERR,
		sqlite3.SQLITE_CANTOPEN,
		sqlite3.SQLITE_PROTOCOL,
		sqlite3.SQLITE_FULL,
		sqlite3.SQLITE_READONLY:
		return true
	default:
		return false
	}
}

// IsCorruptionError reports whether err indicates a corrupted or non-SQLite
// database file rather than a transient lock or missing file.
func IsCorruptionError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrCorrupt) {
		return true
	}
	var failure *sqlite.Error
	if errors.As(err, &failure) {
		switch failure.Code() & 0xff {
		case sqlite3.SQLITE_CORRUPT, sqlite3.SQLITE_NOTADB, sqlite3.SQLITE_FORMAT:
			return true
		}
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "database disk image is malformed") ||
		strings.Contains(msg, "file is not a database") ||
		strings.Contains(msg, "file is encrypted or is not a database")
}
