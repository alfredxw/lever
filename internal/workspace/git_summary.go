package workspace

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"lever/internal/model"
)

const (
	gitSummaryFlightTimeout = 30 * time.Second
	gitSummaryCacheTTL      = 10 * time.Second
	gitSummaryCacheMax      = 64
)

type gitSummaryFlight struct {
	done    chan struct{}
	summary model.GitRootSummary
	err     error
}

type gitSummaryCacheEntry struct {
	repo    string
	summary model.GitRootSummary
	at      time.Time
}

var (
	gitSummaryFlightMu sync.Mutex
	gitSummaryFlights  = map[string]*gitSummaryFlight{}
	gitSummaryCacheMu  sync.Mutex
	gitSummaryCache    = map[string]gitSummaryCacheEntry{}
)

// InvalidateGitSummaryCache evicts cached GitSummary results affected by a
// filesystem or Git metadata change under dir.
func InvalidateGitSummaryCache(dir string) {
	if strings.TrimSpace(dir) == "" {
		return
	}
	clean := filepath.Clean(dir)
	targets := []string{clean}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil && resolved != clean {
		targets = append(targets, filepath.Clean(resolved))
	}
	gitSummaryCacheMu.Lock()
	defer gitSummaryCacheMu.Unlock()
	for key, entry := range gitSummaryCache {
		for _, target := range targets {
			if entry.repo == target || Contains(entry.repo, target) || Contains(target, entry.repo) {
				delete(gitSummaryCache, key)
				break
			}
		}
	}
}

const (
	maxSummaryUntrackedFiles      = 200
	maxSummaryUntrackedFileBytes  = 1 << 20
	maxSummaryUntrackedTotalBytes = 8 << 20
	binaryProbeBytes              = 8000
)

// GitSummary reads branch metadata and uncommitted line/file totals for a scope
// root without taking optional Git locks or writing objects to .git.
func GitSummary(ctx context.Context, root model.Root) (model.GitRootSummary, error) {
	repo, rel, err := repository(ctx, root.Path)
	if err != nil {
		return model.GitRootSummary{}, err
	}
	key := repo + "\x00" + rel
	if DefaultWatcher.IsCleanlyWatched(repo) {
		gitSummaryCacheMu.Lock()
		if entry, ok := gitSummaryCache[key]; ok && time.Since(entry.at) < gitSummaryCacheTTL {
			gitSummaryCacheMu.Unlock()
			out := entry.summary
			out.Root = root
			return out, nil
		}
		gitSummaryCacheMu.Unlock()
	}
	gitSummaryFlightMu.Lock()
	if flight, ok := gitSummaryFlights[key]; ok {
		gitSummaryFlightMu.Unlock()
		select {
		case <-flight.done:
			out := flight.summary
			out.Root = root
			return out, flight.err
		case <-ctx.Done():
			return model.GitRootSummary{}, ctx.Err()
		}
	}
	flight := &gitSummaryFlight{done: make(chan struct{})}
	gitSummaryFlights[key] = flight
	gitSummaryFlightMu.Unlock()

	go func() {
		defer func() {
			gitSummaryFlightMu.Lock()
			delete(gitSummaryFlights, key)
			gitSummaryFlightMu.Unlock()
			close(flight.done)
		}()
		flightCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), gitSummaryFlightTimeout)
		defer cancel()
		flight.summary, flight.err = computeGitSummary(flightCtx, repo, rel, root)
		if flight.err == nil && DefaultWatcher.IsCleanlyWatched(repo) {
			gitSummaryCacheMu.Lock()
			if len(gitSummaryCache) >= gitSummaryCacheMax {
				clear(gitSummaryCache)
			}
			gitSummaryCache[key] = gitSummaryCacheEntry{
				repo:    repo,
				summary: flight.summary,
				at:      time.Now(),
			}
			gitSummaryCacheMu.Unlock()
		}
	}()

	select {
	case <-flight.done:
		out := flight.summary
		out.Root = root
		return out, flight.err
	case <-ctx.Done():
		return model.GitRootSummary{}, ctx.Err()
	}
}

func computeGitSummary(ctx context.Context, repo, rel string, root model.Root) (model.GitRootSummary, error) {
	summary := model.GitRootSummary{Root: root}
	out, err := gitReadOnly(ctx, repo, "status", "--porcelain=v2", "--branch", "-z", "--untracked-files=all", "--", rel)
	if err != nil {
		return model.GitRootSummary{}, err
	}
	tracked := 0
	checkCloud := repoMayHaveCloudOnlyFiles(repo)
	var trackedEntries []trackedChange
	var untracked []string
	tokens := strings.Split(string(out), "\x00")
	for i := 0; i < len(tokens); i++ {
		entry := tokens[i]
		if entry == "" {
			continue
		}
		switch {
		case strings.HasPrefix(entry, "# "):
			parseStatusHeader(&summary, entry)
		case strings.HasPrefix(entry, "1 "), strings.HasPrefix(entry, "u "):
			tracked++
			if checkCloud {
				if item, ok := parseTrackedChange(entry); ok {
					trackedEntries = append(trackedEntries, item)
				}
			}
		case strings.HasPrefix(entry, "2 "):
			tracked++
			if checkCloud {
				if item, ok := parseTrackedChange(entry); ok {
					trackedEntries = append(trackedEntries, item)
				}
			}
			// Rename/copy records carry an extra NUL-delimited original path.
			if i+1 < len(tokens) {
				i++
			}
		case strings.HasPrefix(entry, "? "):
			path := entry[2:]
			// Untracked directories with trailing "/" represent nested Git repositories.
			if strings.HasSuffix(path, "/") {
				continue
			}
			untracked = append(untracked, path)
		}
	}
	summary.Files = tracked + len(untracked)
	if tracked > 0 {
		if checkCloud && hasCloudOnlyTracked(ctx, repo, trackedEntries) {
			summary.Truncated = true
		} else {
			base := summary.Head
			if base == "" {
				empty, err := readOnlyEmptyTree(ctx, repo)
				if err != nil {
					return model.GitRootSummary{}, err
				}
				base = empty
			}
			added, deleted, err := trackedNumstat(ctx, repo, rel, base)
			if err != nil {
				return model.GitRootSummary{}, err
			}
			summary.Additions += added
			summary.Deletions += deleted
		}
	}
	if len(untracked) > 0 {
		added, truncated := countUntrackedAdditions(ctx, repo, untracked)
		summary.Additions += added
		summary.Truncated = summary.Truncated || truncated
	}
	return summary, nil
}

func parseStatusHeader(summary *model.GitRootSummary, line string) {
	switch {
	case strings.HasPrefix(line, "# branch.oid "):
		oid := strings.TrimPrefix(line, "# branch.oid ")
		if oid != "(initial)" {
			summary.Head = oid
		}
	case strings.HasPrefix(line, "# branch.head "):
		head := strings.TrimPrefix(line, "# branch.head ")
		if head != "(detached)" {
			summary.Branch = head
		}
	case strings.HasPrefix(line, "# branch.upstream "):
		summary.Upstream = strings.TrimPrefix(line, "# branch.upstream ")
	case strings.HasPrefix(line, "# branch.ab "):
		fields := strings.Fields(strings.TrimPrefix(line, "# branch.ab "))
		if len(fields) == 2 {
			summary.Ahead, _ = strconv.Atoi(strings.TrimPrefix(fields[0], "+"))
			summary.Behind, _ = strconv.Atoi(strings.TrimPrefix(fields[1], "-"))
		}
	}
}

type trackedChange struct {
	oid  string
	path string
}

func parseTrackedChange(entry string) (trackedChange, bool) {
	switch {
	case strings.HasPrefix(entry, "1 "):
		parts := strings.SplitN(entry, " ", 9)
		if len(parts) == 9 {
			return trackedChange{oid: parts[6], path: parts[8]}, true
		}
	case strings.HasPrefix(entry, "2 "):
		parts := strings.SplitN(entry, " ", 10)
		if len(parts) == 10 {
			return trackedChange{oid: parts[6], path: parts[9]}, true
		}
	case strings.HasPrefix(entry, "u "):
		parts := strings.SplitN(entry, " ", 11)
		if len(parts) == 11 {
			return trackedChange{oid: parts[8], path: parts[10]}, true
		}
	}
	return trackedChange{}, false
}

func hasCloudOnlyTracked(ctx context.Context, repo string, entries []trackedChange) bool {
	if len(entries) == 0 {
		return false
	}
	var objectsDir string
	if b, err := gitReadOnly(ctx, repo, "rev-parse", "--path-format=absolute", "--git-path", "objects"); err == nil {
		objectsDir = strings.TrimSpace(string(b))
	}
	for _, entry := range entries {
		if entry.path != "" {
			fullPath := filepath.Join(repo, filepath.FromSlash(entry.path))
			if Contains(repo, fullPath) {
				if info, err := os.Lstat(fullPath); err == nil && isCloudOnlyInfo(info) {
					return true
				}
			}
		}
		if objectsDir != "" && len(entry.oid) >= 4 && strings.Trim(entry.oid, "0") != "" {
			objPath := filepath.Join(objectsDir, entry.oid[:2], entry.oid[2:])
			if info, err := os.Lstat(objPath); err == nil && isCloudOnlyInfo(info) {
				return true
			}
		}
	}
	return false
}

func readOnlyEmptyTree(ctx context.Context, repo string) (string, error) {
	b, err := gitEnvInput(ctx, repo, []string{"GIT_OPTIONAL_LOCKS=0"}, bytes.NewReader(nil), "hash-object", "-t", "tree", "--stdin")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

func trackedNumstat(ctx context.Context, repo, rel, base string) (int, int, error) {
	args := []string{"diff", "--no-ext-diff", "--no-textconv", "--no-color", "--no-renames", "--numstat", "-z", base, "--", rel}
	b, err := gitReadOnly(ctx, repo, args...)
	if err != nil {
		return 0, 0, err
	}
	var added, deleted int
	for _, record := range strings.Split(string(b), "\x00") {
		if record == "" {
			continue
		}
		parts := strings.SplitN(record, "\t", 3)
		if len(parts) != 3 {
			return 0, 0, errors.New("invalid Git diff statistics")
		}
		if parts[0] == "-" || parts[1] == "-" {
			continue
		}
		a, _ := strconv.Atoi(parts[0])
		d, _ := strconv.Atoi(parts[1])
		added += a
		deleted += d
	}
	return added, deleted, nil
}

func countUntrackedAdditions(ctx context.Context, repo string, paths []string) (int, bool) {
	var totalLines int
	var totalBytes int64
	truncated := false
	for idx, relPath := range paths {
		if ctx.Err() != nil {
			return totalLines, true
		}
		if idx >= maxSummaryUntrackedFiles {
			return totalLines, true
		}
		fullPath := filepath.Join(repo, filepath.FromSlash(relPath))
		if !Contains(repo, fullPath) {
			continue
		}
		info, err := os.Lstat(fullPath)
		if err != nil {
			continue
		}
		if isCloudOnlyInfo(info) {
			truncated = true
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 {
			totalLines++
			continue
		}
		if !info.Mode().IsRegular() || info.Size() == 0 {
			continue
		}
		if info.Size() > maxSummaryUntrackedFileBytes || totalBytes+info.Size() > maxSummaryUntrackedTotalBytes {
			truncated = true
			continue
		}
		data, err := readBoundedFile(fullPath, maxSummaryUntrackedFileBytes)
		if err != nil {
			if errors.Is(err, errFileTooLarge) {
				truncated = true
			}
			continue
		}
		totalBytes += int64(len(data))
		if len(data) == 0 {
			continue
		}
		probe := data
		if len(probe) > binaryProbeBytes {
			probe = probe[:binaryProbeBytes]
		}
		if bytes.IndexByte(probe, 0) >= 0 {
			continue
		}
		lines := bytes.Count(data, []byte{'\n'})
		if data[len(data)-1] != '\n' {
			lines++
		}
		totalLines += lines
	}
	return totalLines, truncated
}

var errFileTooLarge = errors.New("file exceeds summary limit")

func readBoundedFile(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errFileTooLarge
	}
	return data, nil
}
