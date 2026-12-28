package workspace

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"lever/internal/device"
	"lever/internal/model"
)

const (
	defaultSearchLimit          = 200
	maxSearchLimit              = 1000
	defaultMaxMatchesPerFile    = 50
	contentSearchMaxConcurrency = 4
	goScanMaxFiles              = 50_000
	goScanMaxBytes              = 128 << 20
)

// ErrInvalidSearch reports malformed search input (such as invalid UTF-8 or regex syntax).
var ErrInvalidSearch = errors.New("invalid search query")

// SearchOptions controls unified workspace path and content search across local
// and remote peer callers.
type SearchOptions struct {
	Query         string
	Content       bool
	CaseSensitive bool
	WholeWord     bool
	Regex         bool
	Fresh         bool
	Limit         int
	MaxPerFile    int
	DataDir       string
	CancelKey     string
}

// ParseSearchQuery validates and parses the shared /files/search HTTP query
// parameters used by both local and peer endpoints.
func ParseSearchQuery(q url.Values) (SearchOptions, error) {
	query := q.Get("query")
	mode := q.Get("mode")
	if len(query) > 1024 || !utf8.ValidString(query) || (mode != "content" && mode != "path") {
		return SearchOptions{}, fmt.Errorf("%w: expected a query up to 1024 bytes and content or path mode", ErrInvalidSearch)
	}
	parseBool := func(name string) bool {
		v := strings.ToLower(strings.TrimSpace(q.Get(name)))
		return v == "true" || v == "1"
	}
	opts := SearchOptions{
		Query:         query,
		Content:       mode == "content",
		CaseSensitive: parseBool("caseSensitive"),
		WholeWord:     parseBool("wholeWord"),
		Regex:         parseBool("regex"),
		Fresh:         parseBool("fresh"),
	}
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			return SearchOptions{}, fmt.Errorf("%w: invalid limit", ErrInvalidSearch)
		}
		opts.Limit = min(n, maxSearchLimit)
	}
	if raw := strings.TrimSpace(q.Get("maxPerFile")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			return SearchOptions{}, fmt.Errorf("%w: invalid maxPerFile", ErrInvalidSearch)
		}
		opts.MaxPerFile = min(n, maxSearchLimit)
	}
	return opts, nil
}

var (
	contentSearchSem = make(chan struct{}, contentSearchMaxConcurrency)

	rgPathOnce     sync.Once
	cachedRGPath   string
	testSearchHook struct {
		mu             sync.RWMutex
		disableRipgrep bool
		disableGitGrep bool
	}

	searchBufPool = sync.Pool{
		New: func() any {
			b := make([]byte, 0, 32<<10)
			return &b
		},
	}
)

type activeSearch struct {
	id     uint64
	cancel context.CancelFunc
}

type searchPreemptor struct {
	mu     sync.Mutex
	nextID atomic.Uint64
	active map[string]activeSearch
}

var defaultSearchPreemptor = &searchPreemptor{
	active: map[string]activeSearch{},
}

func (p *searchPreemptor) start(parent context.Context, key string) (context.Context, func()) {
	if key == "" {
		return parent, func() {}
	}
	ctx, cancel := context.WithCancel(parent)
	id := p.nextID.Add(1)
	p.mu.Lock()
	prev, hadPrev := p.active[key]
	p.active[key] = activeSearch{id: id, cancel: cancel}
	p.mu.Unlock()
	if hadPrev {
		prev.cancel()
	}
	return ctx, func() {
		cancel()
		p.mu.Lock()
		if cur, ok := p.active[key]; ok && cur.id == id {
			delete(p.active, key)
		}
		p.mu.Unlock()
	}
}

func resolveRipgrepPath() string {
	testSearchHook.mu.RLock()
	disabled := testSearchHook.disableRipgrep
	testSearchHook.mu.RUnlock()
	if disabled {
		return ""
	}
	rgPathOnce.Do(func() {
		if p, err := device.Executable("rg"); err == nil {
			cachedRGPath = p
		}
	})
	return cachedRGPath
}

func gitGrepDisabled() bool {
	testSearchHook.mu.RLock()
	disabled := testSearchHook.disableGitGrep
	testSearchHook.mu.RUnlock()
	return disabled
}

type contentMatcher struct {
	exact      []byte
	asciiLower []byte
	asciiFirst byte
	asciiAlt   byte
	pattern    *regexp.Regexp
	wholeWord  bool
}

func newContentMatcher(opts SearchOptions) (*contentMatcher, error) {
	if !utf8.ValidString(opts.Query) {
		return nil, fmt.Errorf("%w: query must be valid UTF-8", ErrInvalidSearch)
	}
	if opts.Regex {
		expr := opts.Query
		if !opts.CaseSensitive {
			expr = "(?i)" + expr
		}
		re, err := regexp.Compile(expr)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidSearch, err)
		}
		return &contentMatcher{pattern: re, wholeWord: opts.WholeWord}, nil
	}
	if opts.CaseSensitive || strings.ToLower(opts.Query) == strings.ToUpper(opts.Query) {
		return &contentMatcher{exact: []byte(opts.Query), wholeWord: opts.WholeWord}, nil
	}
	ascii := true
	for i := 0; i < len(opts.Query); i++ {
		if opts.Query[i] >= utf8.RuneSelf {
			ascii = false
			break
		}
	}
	if ascii {
		b := []byte(strings.ToLower(opts.Query))
		alt := b[0]
		if alt >= 'a' && alt <= 'z' {
			alt -= 'a' - 'A'
		}
		return &contentMatcher{
			asciiLower: b,
			asciiFirst: b[0],
			asciiAlt:   alt,
			wholeWord:  opts.WholeWord,
		}, nil
	}
	pattern, err := regexp.Compile("(?i)" + regexp.QuoteMeta(opts.Query))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidSearch, err)
	}
	return &contentMatcher{pattern: pattern, wholeWord: opts.WholeWord}, nil
}

func (m *contentMatcher) findNext(b []byte) (int, int) {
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

func (m *contentMatcher) mayMatch(data []byte) bool {
	if m.pattern != nil {
		return m.pattern.FindIndex(data) != nil
	}
	start, _ := m.findNext(data)
	return start >= 0
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

func isWholeWordBounds(line []byte, start, end int) bool {
	if start > 0 {
		r, _ := utf8.DecodeLastRune(line[:start])
		if isWordRune(r) {
			return false
		}
	}
	if end < len(line) {
		r, _ := utf8.DecodeRune(line[end:])
		if isWordRune(r) {
			return false
		}
	}
	return true
}

// findAll returns every non-overlapping match on line, up to maxCount (if > 0).
func (m *contentMatcher) findAll(line []byte, maxCount int) [][2]int {
	var hits [][2]int
	pos := 0
	for pos <= len(line) {
		relStart, relEnd := m.findNext(line[pos:])
		if relStart < 0 {
			break
		}
		start, end := pos+relStart, pos+relEnd
		if !m.wholeWord || isWholeWordBounds(line, start, end) {
			hits = append(hits, [2]int{start, end})
			if maxCount > 0 && len(hits) >= maxCount {
				break
			}
			if end > start {
				pos = end
				continue
			}
		} else if start < len(line) {
			_, size := utf8.DecodeRune(line[start:])
			pos = start + max(size, 1)
			continue
		}
		if pos >= len(line) {
			break
		}
		_, size := utf8.DecodeRune(line[pos:])
		pos += max(size, 1)
	}
	return hits
}

func buildFileMatch(rootID, relPath string, lineNum int, lineBytes []byte, start, end int) model.FileMatch {
	lineBytes = bytes.TrimSuffix(lineBytes, []byte{'\r'})
	if start > len(lineBytes) {
		start = len(lineBytes)
	}
	if end > len(lineBytes) {
		end = len(lineBytes)
	}
	if end < start {
		end = start
	}
	text := string(lineBytes)
	// Monaco and native mobile views use 1-based UTF-16 columns.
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
	return model.FileMatch{
		RootID:    rootID,
		Path:      relPath,
		Line:      lineNum,
		Column:    column,
		EndColumn: endColumn,
		Text:      snippet,
	}
}

func scanContentMatches(ctx context.Context, rootID, path string, data []byte, matcher *contentMatcher, maxMatches int) ([]model.FileMatch, error) {
	if !matcher.mayMatch(data) {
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
		trimmedLine := bytes.TrimSuffix(lineBytes, []byte{'\r'})
		remaining := 0
		if maxMatches > 0 {
			remaining = maxMatches - len(out)
		}
		for _, loc := range matcher.findAll(trimmedLine, remaining) {
			out = append(out, buildFileMatch(rootID, path, line+1, trimmedLine, loc[0], loc[1]))
			if maxMatches > 0 && len(out) >= maxMatches {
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

// SearchFiles searches literal text or file paths in the Agent's current roots.
func SearchFiles(ctx context.Context, profile model.Scope, query string, content bool) (model.FileSearch, error) {
	return SearchFilesWithOptions(ctx, profile, SearchOptions{
		Query:   query,
		Content: content,
	})
}

// PeerSearchFiles searches paths or file contents under peer security boundaries.
func PeerSearchFiles(ctx context.Context, profile model.Scope, query string, content bool, dataDir string) (model.FileSearch, error) {
	return PeerSearchFilesWithOptions(ctx, profile, SearchOptions{
		Query:   query,
		Content: content,
		DataDir: dataDir,
	})
}

// PeerSearchFilesWithOptions enforces peer security checks and executes search.
func PeerSearchFilesWithOptions(ctx context.Context, profile model.Scope, opts SearchOptions) (model.FileSearch, error) {
	if opts.DataDir == "" {
		return model.FileSearch{}, os.ErrPermission
	}
	return SearchFilesWithOptions(ctx, profile, opts)
}

// SearchFilesWithOptions is the unified workspace search entry point for path
// and content queries across Desktop, Hub, and Mobile clients.
func SearchFilesWithOptions(ctx context.Context, profile model.Scope, opts SearchOptions) (model.FileSearch, error) {
	result := model.FileSearch{Matches: []model.FileMatch{}}
	if !utf8.ValidString(opts.Query) {
		return result, fmt.Errorf("%w: query must be valid UTF-8", ErrInvalidSearch)
	}
	if opts.Limit <= 0 {
		opts.Limit = defaultSearchLimit
	} else if opts.Limit > maxSearchLimit {
		opts.Limit = maxSearchLimit
	}
	if opts.MaxPerFile <= 0 {
		opts.MaxPerFile = defaultMaxMatchesPerFile
	} else if opts.MaxPerFile > opts.Limit {
		opts.MaxPerFile = opts.Limit
	}

	if !opts.Content {
		items, truncated, reason, err := searchRankedPaths(ctx, profile, opts.Query, opts.Limit, opts.DataDir, opts.Fresh)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				result.Truncated = true
				result.TruncatedReason = "timeout"
				return result, nil
			}
			return result, err
		}
		result.Matches = make([]model.FileMatch, len(items))
		for i, item := range items {
			result.Matches[i] = model.FileMatch{RootID: item.rootID, Path: item.path}
		}
		result.Truncated = truncated
		result.TruncatedReason = reason
		return result, ctx.Err()
	}

	if opts.Query == "" {
		return result, ctx.Err()
	}
	matcher, err := newContentMatcher(opts)
	if err != nil {
		return result, err
	}

	searchCtx, releasePreempt := defaultSearchPreemptor.start(ctx, opts.CancelKey)
	defer releasePreempt()

	select {
	case contentSearchSem <- struct{}{}:
		defer func() { <-contentSearchSem }()
	case <-searchCtx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			result.Truncated = true
			result.TruncatedReason = "timeout"
			return result, nil
		}
		return result, searchCtx.Err()
	}

	state := &contentSearchState{
		result:     result,
		limit:      opts.Limit,
		maxPerFile: opts.MaxPerFile,
		seenOwner:  map[string]int{},
		perFile:    map[string]int{},
		rootOrder:  make(map[string]int, len(profile.Roots)),
	}
	for i, root := range profile.Roots {
		state.rootOrder[root.ID] = i
	}

	for rootIdx, scope := range profile.Roots {
		if state.hitGlobalLimit {
			break
		}
		if err := searchCtx.Err(); err != nil {
			return finalizeContentResult(ctx, searchCtx, state, err)
		}
		if info, statErr := os.Lstat(scope.Path); statErr == nil && isCloudOnlyInfo(info) {
			return finalizeContentResult(ctx, searchCtx, state, ErrCloudOnly)
		}
		canonical := filepath.Clean(scope.Path)
		if resolved, evalErr := filepath.EvalSymlinks(canonical); evalErr == nil {
			canonical = filepath.Clean(resolved)
		}
		cloudAware := rootMayHaveCloudOnlyFiles(canonical)

		handled := false
		var rootErr error
		if opts.DataDir == "" && !cloudAware {
			if rgPath := resolveRipgrepPath(); rgPath != "" {
				handled, rootErr = searchRootWithRipgrep(searchCtx, rgPath, rootIdx, scope.ID, canonical, opts, state)
			}
			if !handled && rootErr == nil && !opts.Regex && !gitGrepDisabled() && gitDirExists(canonical) {
				handled, rootErr = searchRootWithGitGrep(searchCtx, rootIdx, scope.ID, canonical, opts, matcher, state)
			}
		}
		if !handled && rootErr == nil {
			rootErr = searchRootWithGoScanner(searchCtx, rootIdx, scope.ID, scope.Path, canonical, opts, matcher, state)
		}
		if rootErr != nil {
			return finalizeContentResult(ctx, searchCtx, state, rootErr)
		}
	}

	return finalizeContentResult(ctx, searchCtx, state, searchCtx.Err())
}

type contentSearchState struct {
	result         model.FileSearch
	limit          int
	maxPerFile     int
	hitGlobalLimit bool
	seenOwner      map[string]int
	perFile        map[string]int
	rootOrder      map[string]int
	filesScanned   int
	bytesRead      int64
}

func (s *contentSearchState) claimFile(absPath string, rootIdx int) bool {
	if owner, ok := s.seenOwner[absPath]; ok && owner != rootIdx {
		return false
	}
	s.seenOwner[absPath] = rootIdx
	return true
}

// addMatch records one match, returning false only when the global limit is exceeded.
func (s *contentSearchState) addMatch(m model.FileMatch) bool {
	fileKey := m.RootID + ":" + m.Path
	count := s.perFile[fileKey]
	if count >= s.maxPerFile {
		if s.result.CappedFiles == nil {
			s.result.CappedFiles = map[string]bool{}
		}
		s.result.CappedFiles[fileKey] = true
		s.result.Truncated = true
		return true
	}
	if len(s.result.Matches) >= s.limit {
		s.result.Truncated = true
		s.result.TruncatedReason = "limit"
		s.hitGlobalLimit = true
		return false
	}
	s.perFile[fileKey] = count + 1
	s.result.Matches = append(s.result.Matches, m)
	return true
}

func (s *contentSearchState) markFileCapped(rootID, relPath string) {
	if s.result.CappedFiles == nil {
		s.result.CappedFiles = map[string]bool{}
	}
	s.result.CappedFiles[rootID+":"+relPath] = true
	s.result.Truncated = true
}

func finalizeContentResult(callerCtx, searchCtx context.Context, state *contentSearchState, err error) (model.FileSearch, error) {
	slices.SortFunc(state.result.Matches, func(a, b model.FileMatch) int {
		return cmp.Or(
			cmp.Compare(state.rootOrder[a.RootID], state.rootOrder[b.RootID]),
			strings.Compare(a.Path, b.Path),
			cmp.Compare(a.Line, b.Line),
			cmp.Compare(a.Column, b.Column),
		)
	})
	if len(state.result.CappedFiles) > 0 && state.result.TruncatedReason == "" {
		state.result.TruncatedReason = "file_limit"
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(callerCtx.Err(), context.DeadlineExceeded) {
		state.result.Truncated = true
		state.result.TruncatedReason = "timeout"
		return state.result, nil
	}
	if err != nil {
		return state.result, err
	}
	return state.result, searchCtx.Err()
}

func gitDirExists(dir string) bool {
	cur := filepath.Clean(dir)
	for {
		if _, err := os.Stat(filepath.Join(cur, ".git")); err == nil {
			return true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return false
		}
		cur = parent
	}
}

type rgEvent struct {
	Type string `json:"type"`
	Data struct {
		Path struct {
			Text *string `json:"text"`
		} `json:"path"`
		Lines struct {
			Text *string `json:"text"`
		} `json:"lines"`
		LineNumber int `json:"line_number"`
		Submatches []struct {
			Start int `json:"start"`
			End   int `json:"end"`
		} `json:"submatches"`
	} `json:"data"`
}

func searchRootWithRipgrep(
	ctx context.Context,
	rgPath string,
	rootIdx int,
	rootID string,
	canonical string,
	opts SearchOptions,
	state *contentSearchState,
) (bool, error) {
	osRoot, err := os.OpenRoot(canonical)
	if err != nil {
		return true, err
	}
	defer osRoot.Close()

	args := []string{
		"--json",
		"--no-follow",
		"--no-messages",
		"--hidden",
		"--glob", "!.git",
		"--max-filesize", strconv.Itoa(MaxFileBytes),
		"--max-count", strconv.Itoa(state.maxPerFile + 1),
	}
	if !gitDirExists(canonical) {
		for dir := range defaultNonGitSkipDirs {
			if dir == ".git" {
				continue
			}
			args = append(args, "--glob", "!"+dir+"/**")
		}
	}
	if !opts.CaseSensitive {
		args = append(args, "--ignore-case")
	}
	if opts.WholeWord {
		args = append(args, "--word-regexp")
	}
	if !opts.Regex {
		args = append(args, "--fixed-strings")
	}
	args = append(args, "--", opts.Query, ".")

	outRead, outWrite, err := os.Pipe()
	if err != nil {
		return false, nil
	}
	cmd := device.Command(rgPath, args...)
	cmd.Dir = canonical
	cmd.Stdout = outWrite
	cmd.Stderr = io.Discard
	managed, err := device.StartManaged(cmd)
	_ = outWrite.Close()
	if err != nil {
		_ = outRead.Close()
		return false, nil
	}
	defer func() { _ = outRead.Close() }()
	terminate := func() {
		managed.Kill()
		_ = outRead.Close()
	}
	stopCancel := context.AfterFunc(ctx, terminate)
	defer stopCancel()

	fileValid := map[string]bool{}
	validRegularFile := func(relPath string) bool {
		if ok, cached := fileValid[relPath]; cached {
			return ok
		}
		info, err := osRoot.Lstat(filepath.FromSlash(relPath))
		ok := err == nil && info.Mode().IsRegular() && !isCloudOnlyInfo(info) && info.Size() <= MaxFileBytes
		fileValid[relPath] = ok
		return ok
	}

	reader := bufio.NewReaderSize(outRead, 64<<10)
	stoppedEarly := false
	matchedAny := false
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			var ev rgEvent
			if json.Unmarshal(line, &ev) == nil && ev.Type == "match" && ev.Data.Path.Text != nil && ev.Data.Lines.Text != nil {
				relPath := strings.TrimPrefix(filepath.ToSlash(*ev.Data.Path.Text), "./")
				if relPath != "" && filepath.IsLocal(relPath) {
					absPath := filepath.Join(canonical, filepath.FromSlash(relPath))
					if state.claimFile(absPath, rootIdx) && validRegularFile(relPath) {
						lineBytes := bytes.TrimSuffix([]byte(*ev.Data.Lines.Text), []byte{'\n'})
						if bytes.IndexByte(lineBytes, 0) < 0 && utf8.Valid(lineBytes) {
							for _, sub := range ev.Data.Submatches {
								if sub.Start < 0 || sub.End < sub.Start || sub.End > len(lineBytes) {
									continue
								}
								matchedAny = true
								if !state.addMatch(buildFileMatch(rootID, relPath, ev.Data.LineNumber, lineBytes, sub.Start, sub.End)) {
									stoppedEarly = true
									break
								}
							}
						}
					}
				}
			}
		}
		if stoppedEarly {
			terminate()
			_, _ = io.Copy(io.Discard, reader)
			break
		}
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) && ctx.Err() != nil {
				terminate()
			}
			break
		}
	}

	waitErr := managed.Wait()
	if ctx.Err() != nil && !stoppedEarly {
		return true, ctx.Err()
	}
	if stoppedEarly || waitErr == nil {
		return true, nil
	}
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) && exitErr.ExitCode() == 1 {
		return true, nil
	}
	// If rg exited with error (e.g. code 2 for unsupported pattern edge cases)
	// before yielding any matches, let Tier 2/3 handle this root cleanly.
	if !matchedAny {
		return false, nil
	}
	return true, nil
}

func searchRootWithGitGrep(
	ctx context.Context,
	rootIdx int,
	rootID string,
	canonical string,
	opts SearchOptions,
	matcher *contentMatcher,
	state *contentSearchState,
) (bool, error) {
	gitPath, err := device.Executable("git")
	if err != nil {
		return false, nil
	}
	osRoot, err := os.OpenRoot(canonical)
	if err != nil {
		return true, err
	}
	defer osRoot.Close()

	args := []string{
		"-c", "grep.fullName=false",
		"-c", "grep.column=false",
		"-c", "submodule.recurse=false",
		"grep",
		"--untracked",
		"--no-color",
		"-I",
		"-n",
		"-z",
		"-F",
		"-m", strconv.Itoa(state.maxPerFile + 1),
	}
	if !opts.CaseSensitive {
		args = append(args, "-i")
	}
	if opts.WholeWord {
		args = append(args, "-w")
	}
	args = append(args, "-e", opts.Query, "--", ".")

	outRead, outWrite, err := os.Pipe()
	if err != nil {
		return false, nil
	}
	cmd := device.Command(gitPath, gitCommonArgs(canonical, args...)...)
	cmd.Env = sanitizeGitEnv(cmd.Env, []string{"GIT_OPTIONAL_LOCKS=0"})
	cmd.Stdout = outWrite
	cmd.Stderr = io.Discard
	managed, err := device.StartManaged(cmd)
	_ = outWrite.Close()
	if err != nil {
		_ = outRead.Close()
		return false, nil
	}
	defer func() { _ = outRead.Close() }()
	terminate := func() {
		managed.Kill()
		_ = outRead.Close()
	}
	stopCancel := context.AfterFunc(ctx, terminate)
	defer stopCancel()

	fileValid := map[string]bool{}
	validRegularFile := func(relPath string) bool {
		if ok, cached := fileValid[relPath]; cached {
			return ok
		}
		info, err := osRoot.Lstat(filepath.FromSlash(relPath))
		ok := err == nil && info.Mode().IsRegular() && !isCloudOnlyInfo(info) && info.Size() <= MaxFileBytes
		fileValid[relPath] = ok
		return ok
	}

	reader := bufio.NewReaderSize(outRead, 64<<10)
	stoppedEarly := false
	matchedAny := false
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			rec := bytes.TrimSuffix(line, []byte{'\n'})
			firstNull := bytes.IndexByte(rec, 0)
			if firstNull > 0 {
				relPath := filepath.ToSlash(string(rec[:firstNull]))
				rest := rec[firstNull+1:]
				secondNull := bytes.IndexByte(rest, 0)
				if secondNull > 0 && filepath.IsLocal(relPath) {
					lineNum, convErr := strconv.Atoi(string(rest[:secondNull]))
					lineBytes := rest[secondNull+1:]
					if convErr == nil && lineNum > 0 && bytes.IndexByte(lineBytes, 0) < 0 && utf8.Valid(lineBytes) {
						absPath := filepath.Join(canonical, filepath.FromSlash(relPath))
						if state.claimFile(absPath, rootIdx) && validRegularFile(relPath) {
							trimmed := bytes.TrimSuffix(lineBytes, []byte{'\r'})
							hits := matcher.findAll(trimmed, state.maxPerFile+1)
							for _, loc := range hits {
								matchedAny = true
								if !state.addMatch(buildFileMatch(rootID, relPath, lineNum, trimmed, loc[0], loc[1])) {
									stoppedEarly = true
									break
								}
							}
						}
					}
				}
			}
		}
		if stoppedEarly {
			terminate()
			_, _ = io.Copy(io.Discard, reader)
			break
		}
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) && ctx.Err() != nil {
				terminate()
			}
			break
		}
	}

	waitErr := managed.Wait()
	if ctx.Err() != nil && !stoppedEarly {
		return true, ctx.Err()
	}
	if stoppedEarly || waitErr == nil {
		return true, nil
	}
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) && exitErr.ExitCode() == 1 {
		return true, nil
	}
	if !matchedAny {
		return false, nil
	}
	return true, nil
}

func readSearchableBytes(root *os.Root, relPath string, peerMode bool, scratch *[]byte) ([]byte, int64, bool) {
	rel := filepath.FromSlash(relPath)
	info, err := root.Lstat(rel)
	if err != nil || !info.Mode().IsRegular() || isCloudOnlyInfo(info) || info.Size() > MaxFileBytes {
		return nil, 0, false
	}
	f, err := root.OpenFile(rel, hostOpenFlags, 0)
	if err != nil {
		return nil, 0, false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > MaxFileBytes {
		return nil, 0, false
	}
	if peerMode && (!os.SameFile(info, st) || !peerSingleLink(f, st)) {
		return nil, 0, false
	}
	buf := (*scratch)[:0]
	want := int(st.Size())
	if cap(buf) < want+1 && want <= MaxFileBytes {
		buf = make([]byte, 0, want+1)
	}
	lr := io.LimitReader(f, MaxFileBytes+1)
	var chunk [32 << 10]byte
	for {
		n, readErr := lr.Read(chunk[:])
		if n > 0 {
			buf = append(buf, chunk[:n]...)
			if len(buf) > MaxFileBytes {
				*scratch = buf[:0]
				return nil, 0, false
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			*scratch = buf[:0]
			return nil, 0, false
		}
	}
	*scratch = buf
	if st.Size() > int64(len(buf)) || bytes.IndexByte(buf, 0) >= 0 || !utf8.Valid(buf) {
		return nil, 0, false
	}
	return buf, int64(len(buf)), true
}

func searchRootWithGoScanner(
	ctx context.Context,
	rootIdx int,
	rootID string,
	scopePath string,
	canonical string,
	opts SearchOptions,
	matcher *contentMatcher,
	state *contentSearchState,
) error {
	peerMode := opts.DataDir != ""
	var rootHandle *os.Root
	var err error
	if peerMode {
		rootHandle, err = peerDirectory(scopePath, ".", opts.DataDir, false)
	} else {
		rootHandle, err = os.OpenRoot(canonical)
	}
	if err != nil {
		return err
	}
	defer rootHandle.Close()

	inv, err := defaultPathCache.get(ctx, scopePath, opts.Fresh)
	if err != nil {
		return err
	}
	if inv.truncated {
		state.result.Truncated = true
		if state.result.TruncatedReason == "" {
			state.result.TruncatedReason = "budget"
		}
	}

	workers := min(max(runtime.GOMAXPROCS(0), 1), 8)
	const batchSize = 32
	batch := make([]string, 0, batchSize)

	flushBatch := func() error {
		if len(batch) == 0 {
			return nil
		}
		type outcome struct {
			path    string
			matches []model.FileMatch
			capped  bool
			bytes   int64
			err     error
		}
		outcomes := make([]outcome, len(batch))
		scanOne := func(i int, scratch *[]byte) {
			if ctx.Err() != nil {
				outcomes[i].err = ctx.Err()
				return
			}
			relPath := batch[i]
			outcomes[i].path = relPath
			b, nbytes, ok := readSearchableBytes(rootHandle, relPath, peerMode, scratch)
			outcomes[i].bytes = nbytes
			if !ok {
				return
			}
			hits, scanErr := scanContentMatches(ctx, rootID, relPath, b, matcher, state.maxPerFile+1)
			outcomes[i].err = scanErr
			if len(hits) > state.maxPerFile {
				outcomes[i].capped = true
				hits = hits[:state.maxPerFile]
			}
			outcomes[i].matches = hits
		}

		if len(batch) == 1 || workers == 1 {
			bufPtr := searchBufPool.Get().(*[]byte)
			for i := range batch {
				scanOne(i, bufPtr)
			}
			if cap(*bufPtr) <= 256<<10 {
				searchBufPool.Put(bufPtr)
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
					bufPtr := searchBufPool.Get().(*[]byte)
					for i := range jobs {
						scanOne(i, bufPtr)
					}
					if cap(*bufPtr) <= 256<<10 {
						searchBufPool.Put(bufPtr)
					}
				}()
			}
			wg.Wait()
		}
		batch = batch[:0]

		for _, out := range outcomes {
			state.bytesRead += out.bytes
			if out.err != nil {
				return out.err
			}
			for _, m := range out.matches {
				if !state.addMatch(m) {
					return nil
				}
			}
			if out.capped {
				state.markFileCapped(rootID, out.path)
			}
		}
		return nil
	}

	for _, relPath := range inv.paths {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		absPath := filepath.Join(inv.canonical, filepath.FromSlash(relPath))
		if !state.claimFile(absPath, rootIdx) {
			continue
		}
		if peerMode && !peerPathAllowed(filepath.Join(rootHandle.Name(), filepath.FromSlash(relPath)), opts.DataDir, false) {
			continue
		}
		state.filesScanned++
		if state.filesScanned > goScanMaxFiles || state.bytesRead >= goScanMaxBytes {
			if err := flushBatch(); err != nil {
				return err
			}
			state.result.Truncated = true
			if state.result.TruncatedReason == "" {
				state.result.TruncatedReason = "budget"
			}
			return nil
		}
		batch = append(batch, relPath)
		if len(batch) >= batchSize {
			if err := flushBatch(); err != nil {
				return err
			}
			if state.hitGlobalLimit {
				return nil
			}
		}
	}
	return flushBatch()
}
