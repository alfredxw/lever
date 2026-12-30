package workspace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"golang.org/x/text/unicode/norm"
)

// A claim covers one directory entry and its descendants. Only copies can
// share a source. Paths are absolute so nested workspace roots also contend.
type fileClaim struct {
	path string
	read bool
}

func claimPath(root, path string) string {
	key := filepath.Join(root, filepath.FromSlash(path))
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		// Conservatively coalesce case and Unicode aliases on these volumes.
		key = norm.NFC.String(strings.ToUpper(key))
	}
	return strings.TrimSuffix(key, string(filepath.Separator)) + string(filepath.Separator)
}

type fileMutation struct {
	root       string
	claims     []fileClaim // empty reserves everything for ambiguous aliases
	changed    chan struct{}
	invalidate bool
}

func (m *fileMutation) conflicts(other *fileMutation) bool {
	if len(m.claims) == 0 || len(other.claims) == 0 {
		return true
	}
	for _, a := range m.claims {
		for _, b := range other.claims {
			if !(a.read && b.read) && (strings.HasPrefix(a.path, b.path) || strings.HasPrefix(b.path, a.path)) {
				return true
			}
		}
	}
	return false
}

// The mutex protects only the queue, never filesystem I/O. Claim all paths at
// once and wait for earlier conflicting requests, including queued writers.
var mutations = struct {
	sync.Mutex
	queue []*fileMutation
}{}

func reserveFiles(ctx context.Context, root string, claims ...fileClaim) (*fileMutation, error) {
	m := &fileMutation{root: root, claims: claims}
	mutations.Lock()
	defer mutations.Unlock()
	mutations.queue = append(mutations.queue, m)
	for {
		if err := ctx.Err(); err != nil {
			m.removeLocked()
			return nil, err
		}
		var wait <-chan struct{}
		for _, prior := range mutations.queue {
			if prior == m {
				return m, nil
			}
			if m.conflicts(prior) {
				if prior.changed == nil {
					prior.changed = make(chan struct{})
				}
				wait = prior.changed
				break
			}
		}
		mutations.Unlock()
		select {
		case <-ctx.Done():
		case <-wait:
		}
		mutations.Lock()
	}
}

func (m *fileMutation) release() {
	mutations.Lock()
	m.removeLocked()
	mutations.Unlock()
	InvalidateGitSummaryCache(m.root)
	if m.invalidate {
		InvalidatePathCache(m.root)
	}
}

func (m *fileMutation) removeLocked() {
	i := slices.Index(mutations.queue, m)
	mutations.queue = slices.Delete(mutations.queue, i, i+1)
	m.wakeWaiters()
}

func (m *fileMutation) wakeWaiters() {
	if m.changed != nil {
		close(m.changed)
		m.changed = nil
	}
}

// Only resolve the trusted scope root to build keys. The actual handles and
// access checks belong to the caller, after admission. Peer directory walks
// already reject symlinks and must not be bypassed by speculative lookups.
func beginMutation(ctx context.Context, root, path, op, destination string, peer bool) (*fileMutation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if root == "" || (peer && !filepath.IsAbs(root)) {
		return nil, os.ErrPermission
	}
	paths := []string{path}
	if op == "copy" || op == "move" {
		paths = append(paths, destination)
	}
	for i, name := range paths {
		// Local editors also save existing names returned by Read, including
		// literal backslashes on Unix. Match Write's directory/base split.
		if !peer && op == "write" {
			if !filepath.IsLocal(name) {
				return nil, ErrInvalidFile
			}
			paths[i] = filepath.ToSlash(filepath.Join(filepath.Dir(name), filepath.Base(name)))
			continue
		}
		if err := validateEntryPath(name); err != nil {
			if peer {
				return nil, os.ErrPermission
			}
			return nil, err
		}
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	base, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, err
	}
	claims := make([]fileClaim, len(paths))
	for i, name := range paths {
		if op == "duplicate" {
			// Protect name selection, then narrow before the recursive copy.
			name = filepath.Dir(name)
		}
		claims[i] = fileClaim{path: claimPath(base, name), read: i == 0 && op == "copy"}
	}
	m, err := reserveFiles(ctx, base, claims...)
	if err != nil {
		return nil, err
	}
	if !peer && slices.ContainsFunc(paths, func(name string) bool { return aliasedParent(base, name) }) {
		// A link can depend on intermediate entries outside both lexical
		// paths. Drop all claims before taking the conservative fallback.
		m.release()
		m, err = reserveFiles(ctx, base)
		if err != nil {
			return nil, err
		}
	}
	// The root itself may be nested under a directory that moved while
	// queued. Use this verified canonical name for all subsequent opens.
	current, err := filepath.EvalSymlinks(abs)
	if err != nil || current != base {
		m.release()
		if err != nil {
			return nil, err
		}
		return nil, ErrFileConflict
	}
	entryName := filepath.Base(path)
	m.invalidate = op != "write" || entryName == ".gitignore" || entryName == ".ignore"
	return m, nil
}

func aliasedParent(root, path string) bool {
	if runtime.GOOS == "windows" && shortNameAlias.MatchString(filepath.Base(path)) {
		return true
	}
	for part, rest, more := strings.Cut(path, "/"); more; part, rest, more = strings.Cut(rest, "/") {
		if runtime.GOOS == "windows" && shortNameAlias.MatchString(part) {
			return true
		}
		root = filepath.Join(root, part)
		info, err := os.Lstat(root)
		if err != nil {
			return false // opening the scoped parent will report the error
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return true
		}
	}
	return false
}

func (m *fileMutation) duplicateName(parent *os.Root, path string, directory bool) (string, error) {
	name := filepath.Base(path)
	ext := filepath.Ext(name)
	if directory || name == ext {
		ext = ""
	}
	for n := 1; ; n++ {
		suffix := " copy"
		if n > 1 {
			suffix = fmt.Sprintf(" copy %d", n)
		}
		target := strings.TrimSuffix(name, ext) + suffix + ext
		if _, err := parent.Lstat(target); !os.IsNotExist(err) {
			if err != nil {
				return "", err
			}
			continue
		}
		if len(m.claims) > 0 {
			mutations.Lock()
			base := m.claims[0].path
			m.claims = []fileClaim{{path: claimPath(base, name), read: true}, {path: claimPath(base, target)}}
			m.wakeWaiters()
			mutations.Unlock()
		}
		return filepath.ToSlash(filepath.Join(filepath.Dir(path), target)), nil
	}
}
