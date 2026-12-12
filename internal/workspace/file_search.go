package workspace

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"unicode/utf16"
	"unicode/utf8"

	"lever/internal/model"
)

type fileMatcher struct {
	exact      []byte
	asciiLower []byte
	asciiFirst byte
	asciiAlt   byte
	pattern    *regexp.Regexp
}

func newFileMatcher(query string) (*fileMatcher, error) {
	if !utf8.ValidString(query) {
		return nil, errors.New("search query must be valid UTF-8")
	}
	ascii := true
	for i := 0; i < len(query); i++ {
		if query[i] >= utf8.RuneSelf {
			ascii = false
			break
		}
	}
	lower := strings.ToLower(query)
	if lower == strings.ToUpper(query) {
		return &fileMatcher{exact: []byte(query)}, nil
	}
	if ascii {
		b := []byte(lower)
		alt := b[0]
		if alt >= 'a' && alt <= 'z' {
			alt -= 'a' - 'A'
		}
		return &fileMatcher{
			asciiLower: b,
			asciiFirst: b[0],
			asciiAlt:   alt,
		}, nil
	}
	pattern, err := regexp.Compile("(?i)" + regexp.QuoteMeta(query))
	if err != nil {
		return nil, err
	}
	return &fileMatcher{pattern: pattern}, nil
}

func (m *fileMatcher) findBytes(b []byte) (int, int) {
	if m.exact != nil {
		i := bytes.Index(b, m.exact)
		if i < 0 {
			return -1, -1
		}
		return i, i + len(m.exact)
	}
	if m.asciiLower != nil {
		n := len(m.asciiLower)
		limit := len(b) - n
		for i := 0; i <= limit; {
			if m.asciiFirst == m.asciiAlt {
				idx := bytes.IndexByte(b[i:limit+1], m.asciiFirst)
				if idx < 0 {
					return -1, -1
				}
				i += idx
			} else {
				c := b[i]
				if c != m.asciiFirst && c != m.asciiAlt {
					i++
					continue
				}
			}
			matched := true
			for j := 1; j < n; j++ {
				c := b[i+j]
				if c >= 'A' && c <= 'Z' {
					c += 'a' - 'A'
				}
				if c != m.asciiLower[j] {
					matched = false
					break
				}
			}
			if matched {
				return i, i + n
			}
			i++
		}
		return -1, -1
	}
	loc := m.pattern.FindIndex(b)
	if loc == nil {
		return -1, -1
	}
	return loc[0], loc[1]
}

func (m *fileMatcher) matchString(s string) bool {
	start, _ := m.findBytes([]byte(s))
	return start >= 0
}

func readSearchableBytes(root *os.Root, path string) ([]byte, bool) {
	rel := filepath.FromSlash(path)
	if info, err := root.Lstat(rel); err != nil || !info.Mode().IsRegular() || isCloudOnlyInfo(info) || info.Size() > MaxFileBytes {
		return nil, false
	}
	f, err := root.Open(rel)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > MaxFileBytes {
		return nil, false
	}
	b, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if err != nil || len(b) > MaxFileBytes || st.Size() > int64(len(b)) {
		return nil, false
	}
	if bytes.IndexByte(b, 0) >= 0 || !utf8.Valid(b) {
		return nil, false
	}
	return b, true
}

func scanContentMatches(ctx context.Context, rootID, path string, data []byte, matcher *fileMatcher, maxMatches int) ([]model.FileMatch, error) {
	if start, _ := matcher.findBytes(data); start < 0 {
		return nil, nil
	}
	var out []model.FileMatch
	line := 0
	rest := data
	for {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		nl := bytes.IndexByte(rest, '\n')
		var lineBytes []byte
		if nl >= 0 {
			lineBytes = rest[:nl]
		} else {
			lineBytes = rest
		}
		start, end := matcher.findBytes(lineBytes)
		if start >= 0 {
			text := string(lineBytes)
			// Monaco uses one-based UTF-16 columns, not UTF-8 byte offsets.
			column := len(utf16.Encode([]rune(text[:start]))) + 1
			endColumn := column + len(utf16.Encode([]rune(text[start:end])))
			before, after := []rune(text[:start]), []rune(text[end:])
			prefix, suffix := "", ""
			if len(before) > 80 {
				before, prefix = before[len(before)-80:], "…"
			}
			if len(after) > 120 {
				after, suffix = after[:120], "…"
			}
			snippet := prefix + string(before) + text[start:end] + string(after) + suffix
			out = append(out, model.FileMatch{
				RootID: rootID, Path: path, Line: line + 1, Column: column, EndColumn: endColumn,
				Text: strings.TrimSuffix(snippet, "\r"),
			})
			if len(out) >= maxMatches {
				return out, nil
			}
		}
		if nl < 0 {
			break
		}
		rest = rest[nl+1:]
		line++
	}
	return out, nil
}

// SearchFiles searches literal text, ignoring case, in the Agent's current
// roots. Bounds keep a broad query from reading or returning an entire repo.
func SearchFiles(ctx context.Context, profile model.Scope, query string, content bool) (model.FileSearch, error) {
	return searchFiles(ctx, profile, query, content, "")
}

func PeerSearchFiles(ctx context.Context, profile model.Scope, query string, content bool, dataDir string) (model.FileSearch, error) {
	if dataDir == "" {
		return model.FileSearch{}, os.ErrPermission
	}
	return searchFiles(ctx, profile, query, content, dataDir)
}

func searchFiles(ctx context.Context, profile model.Scope, query string, content bool, dataDir string) (model.FileSearch, error) {
	result := model.FileSearch{Matches: []model.FileMatch{}}
	if query == "" {
		return result, ctx.Err()
	}
	matcher, err := newFileMatcher(query)
	if err != nil {
		return result, err
	}
	const maxMatches = 200
	seen := map[string]bool{}
	files, bytesRead := 0, int64(0)
	add := func(match model.FileMatch) bool {
		if len(result.Matches) == maxMatches {
			result.Truncated = true
			return false
		}
		result.Matches = append(result.Matches, match)
		return true
	}
	workers := min(max(runtime.GOMAXPROCS(0), 1), 8)
	for _, scope := range profile.Roots {
		var filter func(string) bool
		if dataDir != "" && !content {
			filter = func(path string) bool {
				return matcher.matchString(path) && peerPathAllowed(filepath.Join(scope.Path, path), dataDir, false)
			}
		} else if dataDir != "" {
			filter = func(path string) bool { return peerPathAllowed(filepath.Join(scope.Path, path), dataDir, false) }
		} else if !content {
			filter = func(path string) bool { return matcher.matchString(path) }
		}

		var contentRoot *os.Root
		if content && dataDir == "" {
			var openErr error
			contentRoot, openErr = os.OpenRoot(scope.Path)
			if openErr != nil {
				return result, openErr
			}
		}
		const batchSize = 32
		batch := make([]string, 0, batchSize)
		flushBatch := func() error {
			if len(batch) == 0 {
				return nil
			}
			remaining := maxMatches - len(result.Matches) + 1
			type batchOutcome struct {
				matches []model.FileMatch
				err     error
			}
			outcomes := make([]batchOutcome, len(batch))
			if len(batch) == 1 || workers == 1 {
				for i, path := range batch {
					if ctx.Err() != nil {
						outcomes[i].err = ctx.Err()
						break
					}
					if b, ok := readSearchableBytes(contentRoot, path); ok {
						outcomes[i].matches, outcomes[i].err = scanContentMatches(ctx, scope.ID, path, b, matcher, remaining)
					}
				}
			} else {
				var wg sync.WaitGroup
				jobs := make(chan int, len(batch))
				for i := range batch {
					jobs <- i
				}
				close(jobs)
				n := min(workers, len(batch))
				wg.Add(n)
				for range n {
					go func() {
						defer wg.Done()
						for i := range jobs {
							if ctx.Err() != nil {
								outcomes[i].err = ctx.Err()
								return
							}
							path := batch[i]
							if b, ok := readSearchableBytes(contentRoot, path); ok {
								outcomes[i].matches, outcomes[i].err = scanContentMatches(ctx, scope.ID, path, b, matcher, remaining)
							}
						}
					}()
				}
				wg.Wait()
			}
			batch = batch[:0]
			for _, outcome := range outcomes {
				if outcome.err != nil {
					return outcome.err
				}
				for _, m := range outcome.matches {
					if !add(m) {
						return fs.SkipAll
					}
				}
			}
			return nil
		}

		err := visitFiles(ctx, scope.Path, filter, func(_ *os.Root, path string, info fs.FileInfo) error {
			absolute := filepath.Join(scope.Path, filepath.FromSlash(path))
			if seen[absolute] {
				return nil
			}
			seen[absolute] = true
			files++
			if files > 20000 || bytesRead >= 64<<20 {
				if err := flushBatch(); err != nil {
					return err
				}
				result.Truncated = true
				return fs.SkipAll
			}
			if !content {
				if (dataDir == "" || PeerAllowsPath(scope.Path, path, dataDir)) && !add(model.FileMatch{RootID: scope.ID, Path: path}) {
					return fs.SkipAll
				}
				return nil
			}
			if info.Size() > MaxFileBytes || isCloudOnlyInfo(info) {
				return nil
			}
			bytesRead += info.Size()
			if dataDir != "" {
				data, err := PeerFile(scope.Path, path, dataDir, nil)
				if err != nil || data.Truncated {
					return nil // Binary, non-UTF-8, or oversized text.
				}
				matches, err := scanContentMatches(ctx, scope.ID, path, []byte(data.Content), matcher, maxMatches-len(result.Matches)+1)
				if err != nil {
					return err
				}
				for _, m := range matches {
					if !add(m) {
						return fs.SkipAll
					}
				}
				return nil
			}
			batch = append(batch, path)
			if len(batch) >= batchSize {
				return flushBatch()
			}
			return nil
		})
		if err == nil && len(batch) > 0 {
			if flushErr := flushBatch(); flushErr != nil && !errors.Is(flushErr, fs.SkipAll) {
				err = flushErr
			}
		}
		if contentRoot != nil {
			_ = contentRoot.Close()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			result.Truncated = true
			return result, nil
		}
		if err != nil {
			return result, err
		}
		if result.Truncated {
			break
		}
	}
	return result, ctx.Err()
}
