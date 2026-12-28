package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

const noteSearchDDL = `
CREATE TABLE IF NOT EXISTS note_search_docs (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  note_id TEXT NOT NULL UNIQUE,
  content_hash TEXT NOT NULL,
  updated_at INTEGER NOT NULL DEFAULT 0
);
CREATE VIRTUAL TABLE IF NOT EXISTS note_search_fts USING fts5(
  terms,
  content='',
  contentless_delete=1,
  tokenize='unicode61 remove_diacritics 2'
);
CREATE TRIGGER IF NOT EXISTS note_search_docs_ad AFTER DELETE ON note_search_docs BEGIN
  DELETE FROM note_search_fts WHERE rowid = old.id;
END;`

const noteSearchTuningSQL = `
INSERT INTO note_search_fts(note_search_fts, rank) SELECT 'hashsize', 1048576 WHERE NOT EXISTS (SELECT 1 FROM note_search_fts_config WHERE k='hashsize' AND v=1048576);
INSERT INTO note_search_fts(note_search_fts, rank) SELECT 'automerge', 8 WHERE NOT EXISTS (SELECT 1 FROM note_search_fts_config WHERE k='automerge' AND v=8);`

// NoteSearchDoc represents a single note's indexed content for incremental sync.
type NoteSearchDoc struct {
	NoteID      string
	ContentHash string
	UpdatedAt   int64
	Title       string
	Project     string
	Markdown    string
}

// SyncNoteSearchDocs updates note_search_docs / note_search_fts incrementally,
// skipping unchanged notes and removing deleted ones.
func (s *Store) SyncNoteSearchDocs(ctx context.Context, docs []NoteSearchDoc, pruneMissing bool) error {
	if s == nil || s.DB == nil {
		return nil
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		existing := make(map[string]struct {
			id   int64
			hash string
		}, len(docs))
		rows, err := tx.QueryContext(ctx, "SELECT id, note_id, content_hash FROM note_search_docs")
		if err != nil {
			return err
		}
		for rows.Next() {
			var id int64
			var noteID, hash string
			if err := rows.Scan(&id, &noteID, &hash); err != nil {
				rows.Close()
				return err
			}
			existing[noteID] = struct {
				id   int64
				hash string
			}{id: id, hash: hash}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}

		seen := make(map[string]struct{}, len(docs))
		for _, doc := range docs {
			if doc.NoteID == "" {
				continue
			}
			seen[doc.NoteID] = struct{}{}
			prev, ok := existing[doc.NoteID]
			if ok && prev.hash == doc.ContentHash {
				continue
			}
			if ok {
				if _, err := tx.ExecContext(ctx, "DELETE FROM note_search_docs WHERE id=?", prev.id); err != nil {
					return err
				}
			}
			res, err := tx.ExecContext(ctx,
				"INSERT INTO note_search_docs(note_id, content_hash, updated_at) VALUES(?,?,?)",
				doc.NoteID, doc.ContentHash, doc.UpdatedAt,
			)
			if err != nil {
				return err
			}
			rowID, err := res.LastInsertId()
			if err != nil {
				return err
			}
			terms := TokenizeSearchText(strings.Join([]string{doc.Title, doc.Project, doc.Markdown}, "\n"))
			if terms != "" {
				if _, err := tx.ExecContext(ctx, "INSERT INTO note_search_fts(rowid, terms) VALUES(?,?)", rowID, terms); err != nil {
					return err
				}
			}
		}

		if pruneMissing {
			for noteID, prev := range existing {
				if _, keep := seen[noteID]; !keep {
					if _, err := tx.ExecContext(ctx, "DELETE FROM note_search_docs WHERE id=?", prev.id); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
}

// SearchNoteIDs queries note_search_fts using the unified dual-track tokenizer.
// Returns matching note IDs ordered by BM25 relevance then recency, and a bool
// indicating whether FTS5 was used (false when query has no indexable tokens).
func (s *Store) SearchNoteIDs(ctx context.Context, query string, limit int) ([]string, bool, error) {
	if s == nil || s.DB == nil {
		return nil, false, nil
	}
	parsed := ParseSearchQuery(query, false)
	ftsQuery := BuildFTSMatch(parsed)
	if ftsQuery == "" {
		return nil, false, nil
	}
	if limit <= 0 || limit > 200 {
		limit = 200
	}
	rows, err := s.ReadDB().QueryContext(ctx, `
SELECT d.note_id
FROM note_search_fts f
JOIN note_search_docs d ON d.id = f.rowid
WHERE f.terms MATCH ?
ORDER BY bm25(note_search_fts), d.updated_at DESC
LIMIT ?`, ftsQuery, limit)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, true, nil
		}
		return nil, true, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, true, err
		}
		ids = append(ids, id)
	}
	return ids, true, rows.Err()
}
