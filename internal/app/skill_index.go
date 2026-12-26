package app

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.yaml.in/yaml/v3"
	"golang.org/x/sync/singleflight"

	"lever/internal/model"
	"lever/internal/provider"
	"lever/internal/store"
	"lever/internal/workspace"
)

const (
	maxSkillDocumentBytes = 64 << 10
	maxSkillWalkDepth     = 4
	maxSkillWalkEntries   = 20000
	skillSuggestCacheTTL  = 2 * time.Minute
)

type parsedSkillDoc struct {
	name                   string
	description            string
	title                  string
	disableModelInvocation bool
	userInvocable          *bool
	diagnostics            []model.SkillDiagnostic
}

type cachedSkillMeta struct {
	size    int64
	modTime int64
	real    string
	doc     parsedSkillDoc
}

type cachedDirHash struct {
	statSig string
	sha256  string
}

type cachedSuggestions struct {
	refs      []model.Reference
	expiresAt time.Time
}

// skillIndex caches parsed SKILL.md metadata, subscription directory hashes,
// and runtime suggestion probes with fast stat validation and explicit invalidation.
type skillIndex struct {
	mu           sync.RWMutex
	meta         map[string]cachedSkillMeta
	hashes       map[string]cachedDirHash
	suggestions  map[string]cachedSuggestions
	suggestGroup singleflight.Group
}

func newSkillIndex() *skillIndex {
	return &skillIndex{
		meta:        map[string]cachedSkillMeta{},
		hashes:      map[string]cachedDirHash{},
		suggestions: map[string]cachedSuggestions{},
	}
}

func (a *App) skillIdx() *skillIndex {
	if a == nil {
		return nil
	}
	a.skillIndexOnce.Do(func() {
		if a.skills == nil {
			a.skills = newSkillIndex()
		}
	})
	return a.skills
}

func (idx *skillIndex) invalidateAll() {
	if idx == nil {
		return
	}
	idx.mu.Lock()
	clear(idx.meta)
	clear(idx.hashes)
	clear(idx.suggestions)
	idx.mu.Unlock()
}

func (idx *skillIndex) invalidateSuggestions() {
	if idx == nil {
		return
	}
	idx.mu.Lock()
	clear(idx.suggestions)
	idx.mu.Unlock()
}

func (idx *skillIndex) invalidatePath(path string) {
	if idx == nil {
		return
	}
	if canonical, err := workspace.Canonical(path); err == nil {
		path = canonical
	}
	idx.mu.Lock()
	delete(idx.meta, path)
	delete(idx.hashes, path)
	clear(idx.suggestions)
	idx.mu.Unlock()
}

func (idx *skillIndex) getSuggestions(key string) ([]model.Reference, bool) {
	if idx == nil {
		return nil, false
	}
	idx.mu.RLock()
	entry, ok := idx.suggestions[key]
	idx.mu.RUnlock()
	if !ok || time.Now().After(entry.expiresAt) {
		return nil, false
	}
	return slices.Clone(entry.refs), true
}

func (idx *skillIndex) setSuggestions(key string, refs []model.Reference) {
	if idx == nil {
		return
	}
	idx.mu.Lock()
	if len(idx.suggestions) > 128 {
		now := time.Now()
		for k, v := range idx.suggestions {
			if now.After(v.expiresAt) {
				delete(idx.suggestions, k)
			}
		}
		if len(idx.suggestions) > 128 {
			clear(idx.suggestions)
		}
	}
	idx.suggestions[key] = cachedSuggestions{
		refs:      slices.Clone(refs),
		expiresAt: time.Now().Add(skillSuggestCacheTTL),
	}
	idx.mu.Unlock()
}

// skillEntryStat resolves SKILL.md inside dir, following symlinks to regular files.
func skillEntryStat(dir string) (string, fs.FileInfo, error) {
	entryPath := filepath.Join(dir, model.SkillEntry)
	info, err := os.Stat(entryPath)
	if err != nil {
		return "", nil, err
	}
	if !info.Mode().IsRegular() {
		return "", nil, fs.ErrInvalid
	}
	realPath := entryPath
	if resolved, err := filepath.EvalSymlinks(entryPath); err == nil {
		realPath = resolved
	}
	return realPath, info, nil
}

func skillDirectoryAvailable(path string) bool {
	// A saved directory is canonical. If replaced with a symlink, require
	// the new destination to be selected explicitly.
	current, err := workspace.Canonical(path)
	if err != nil || current != path {
		return false
	}
	_, _, err = skillEntryStat(path)
	return err == nil
}

// parseSkillDocument parses SKILL.md frontmatter with line-oriented scalar
// colon repair and returns structured diagnostics alongside metadata.
func parseSkillDocument(data []byte) parsedSkillDoc {
	var out parsedSkillDoc
	trimmed := bytes.TrimPrefix(data, []byte("\xEF\xBB\xBF"))
	lines := bufio.NewScanner(bytes.NewReader(trimmed))
	lines.Buffer(make([]byte, 0, 4096), maxSkillDocumentBytes)
	if !lines.Scan() {
		return out
	}
	first := strings.TrimRight(lines.Text(), " \t\r")
	if first != "---" {
		out.title = skillDocumentTitle(first, lines)
		return out
	}
	var header strings.Builder
	closed := false
	for lines.Scan() {
		rawLine := strings.TrimRight(lines.Text(), "\r")
		delim := strings.TrimRight(rawLine, " \t")
		if delim == "---" || delim == "..." {
			closed = true
			break
		}
		header.WriteString(rawLine)
		header.WriteByte('\n')
	}
	if !closed {
		out.diagnostics = append(out.diagnostics, model.SkillDiagnostic{
			Code:    "invalid_yaml",
			Message: "Unclosed YAML frontmatter delimiter",
		})
		return out
	}
	out.title = skillDocumentTitle("", lines)

	fm := header.String()
	fields, err := unmarshalSkillFrontmatter(fm)
	if err != nil {
		if repaired, ok := repairFrontmatterScalars(fm); ok {
			if repairedFields, repErr := unmarshalSkillFrontmatter(repaired); repErr == nil {
				fields, err = repairedFields, nil
			}
		}
	}
	if err != nil {
		out.diagnostics = append(out.diagnostics, model.SkillDiagnostic{
			Code:    "invalid_yaml",
			Message: fmt.Sprintf("Invalid YAML frontmatter: %v", err),
		})
		return out
	}
	out.name = strings.TrimSpace(fields.Name)
	out.description = strings.TrimSpace(fields.Description)
	out.disableModelInvocation = parseBoolAny(fields.DisableModelInvocation)
	if fields.UserInvocable != nil {
		v := parseBoolAny(fields.UserInvocable)
		out.userInvocable = &v
	}
	return out
}

type rawSkillFrontmatter struct {
	Name                   string `yaml:"name"`
	Description            string `yaml:"description"`
	DisableModelInvocation any    `yaml:"disable-model-invocation"`
	UserInvocable          any    `yaml:"user-invocable"`
}

func unmarshalSkillFrontmatter(fm string) (rawSkillFrontmatter, error) {
	var fields rawSkillFrontmatter
	err := yaml.Unmarshal([]byte(fm), &fields)
	return fields, err
}

func parseBoolAny(v any) bool {
	switch val := v.(type) {
	case bool:
		return val
	case string:
		return strings.EqualFold(strings.TrimSpace(val), "true")
	default:
		return false
	}
}

// repairFrontmatterScalars quotes unquoted single-line YAML scalars that contain
// prose colons (e.g. `description: Use when: user asks for X`) while leaving
// block scalars and already-quoted lines untouched.
func repairFrontmatterScalars(frontmatter string) (string, bool) {
	changed := false
	blockIndent := -1
	rawLines := strings.Split(frontmatter, "\n")
	out := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if blockIndent >= 0 {
			if strings.TrimSpace(line) == "" || indent > blockIndent {
				out = append(out, line)
				continue
			}
			blockIndent = -1
		}
		key, val, ok := strings.Cut(line, ":")
		if !ok || strings.TrimSpace(key) == "" || (val != "" && val[0] != ' ' && val[0] != '\t') {
			out = append(out, line)
			continue
		}
		trimmedStart := strings.TrimLeft(val, " \t")
		leadingWS := val[:len(val)-len(trimmedStart)]
		scalar := strings.TrimRight(trimmedStart, " \t")
		if scalar == "" {
			out = append(out, line)
			continue
		}
		first := scalar[0]
		if first == '|' || first == '>' {
			blockIndent = indent
			out = append(out, line)
			continue
		}
		if first == '\'' || first == '"' {
			out = append(out, line)
			continue
		}
		needsQuote := strings.Contains(scalar, ": ") || strings.HasSuffix(scalar, ":")
		trimmedKey := strings.TrimSpace(key)
		isProseField := trimmedKey == "description" || trimmedKey == "argument-hint" || trimmedKey == "short-description" || trimmedKey == "when_to_use"
		if !needsQuote && isProseField && (first == '[' || first == '{' || first == '@' || first == '`') {
			var probe any
			if yaml.Unmarshal([]byte(scalar), &probe) != nil {
				needsQuote = true
			}
		}
		if !needsQuote {
			out = append(out, line)
			continue
		}
		quoted := "'" + strings.ReplaceAll(scalar, "'", "''") + "'"
		out = append(out, key+":"+leadingWS+quoted)
		changed = true
	}
	if !changed {
		return "", false
	}
	return strings.Join(out, "\n"), true
}

func skillDocumentTitle(line string, lines *bufio.Scanner) string {
	for strings.TrimSpace(line) == "" && lines.Scan() {
		line = strings.TrimRight(lines.Text(), "\r")
	}
	if heading, ok := strings.CutPrefix(line, "# "); ok {
		return strings.TrimSpace(heading)
	}
	return ""
}

// rewriteSkillFrontmatterName replaces the frontmatter `name` field while
// tolerating unquoted prose colons in sibling fields.
func rewriteSkillFrontmatterName(data []byte, newName string) ([]byte, bool) {
	match := skillFrontmatter.FindSubmatchIndex(data)
	if match == nil {
		return nil, false
	}
	rawFM := string(data[match[2]:match[3]])
	var header map[string]yaml.Node
	if err := yaml.Unmarshal([]byte(rawFM), &header); err != nil || header == nil {
		repaired, ok := repairFrontmatterScalars(rawFM)
		if !ok || yaml.Unmarshal([]byte(repaired), &header) != nil || header == nil {
			return nil, false
		}
	}
	header["name"] = yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: newName}
	fields, err := yaml.Marshal(header)
	if err != nil {
		return nil, false
	}
	entry := append([]byte("---\n"), fields...)
	entry = append(entry, "---\n"...)
	return append(entry, data[match[1]:]...), true
}

func readSkillDoc(dir string, idx *skillIndex) parsedSkillDoc {
	realPath, info, err := skillEntryStat(dir)
	if err != nil {
		return parsedSkillDoc{}
	}
	modTime := info.ModTime().UnixNano()
	if idx != nil {
		idx.mu.RLock()
		cached, ok := idx.meta[dir]
		idx.mu.RUnlock()
		if ok && cached.size == info.Size() && cached.modTime == modTime && cached.real == realPath {
			return cached.doc
		}
	}
	file, err := os.Open(realPath)
	if err != nil {
		return parsedSkillDoc{}
	}
	data, readErr := io.ReadAll(io.LimitReader(file, maxSkillDocumentBytes))
	_ = file.Close()
	if readErr != nil {
		return parsedSkillDoc{}
	}
	doc := parseSkillDocument(data)
	if idx != nil {
		idx.mu.Lock()
		idx.meta[dir] = cachedSkillMeta{
			size:    info.Size(),
			modTime: modTime,
			real:    realPath,
			doc:     doc,
		}
		idx.mu.Unlock()
	}
	return doc
}

func skillMetadata(dir string) (name, description, title string) {
	doc := readSkillDoc(dir, nil)
	return doc.name, doc.description, doc.title
}

func applySkillDoc(skill model.Skill, doc parsedSkillDoc) model.Skill {
	if doc.name != "" {
		skill.Name = doc.name
	}
	skill.Description = doc.description
	skill.Title = doc.title
	skill.DisableModelInvocation = doc.disableModelInvocation
	skill.UserInvocable = doc.userInvocable
	if len(doc.diagnostics) > 0 {
		skill.Diagnostics = slices.Clone(doc.diagnostics)
	}
	return skill
}

func withSkillMetadata(skill model.Skill) model.Skill {
	return applySkillDoc(skill, readSkillDoc(skill.Path, nil))
}

func (a *App) withSkillMetadataCached(skill model.Skill) model.Skill {
	return applySkillDoc(skill, readSkillDoc(skill.Path, a.skillIdx()))
}

func (a *App) describeSkillCached(skill model.Skill) model.Skill {
	skill.Available = skillDirectoryAvailable(skill.Path)
	if skill.Available {
		skill = a.withSkillMetadataCached(skill)
		skill.FileCount = countSkillFiles(skill.Path)
	}
	return skill
}

// walkSkillPackages discovers skill package directories under root, following
// symlinked skill packages and symlinked collection directories safely with
// cycle detection, depth limits, and deterministic ordering.
func walkSkillPackages(ctx context.Context, root string, removed removedSkillPaths) []string {
	canonRoot, err := workspace.Canonical(root)
	if err != nil {
		return nil
	}
	visitedDirs := map[string]bool{}
	seenPackages := map[string]bool{}
	var found []string
	scannedEntries := 0

	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		if ctx.Err() != nil || depth > maxSkillWalkDepth || scannedEntries >= maxSkillWalkEntries {
			return
		}
		if visitedDirs[dir] {
			return
		}
		visitedDirs[dir] = true

		if _, _, err := skillEntryStat(dir); err == nil {
			if !removed[dir] && !seenPackages[dir] {
				seenPackages[dir] = true
				found = append(found, dir)
			}
			return
		}
		if depth == maxSkillWalkDepth {
			return
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, entry := range entries {
			if ctx.Err() != nil || scannedEntries >= maxSkillWalkEntries {
				return
			}
			scannedEntries++
			name := entry.Name()
			if strings.HasPrefix(name, ".") || name == "node_modules" {
				continue
			}
			if !entry.IsDir() && entry.Type()&os.ModeSymlink == 0 {
				continue
			}
			child := filepath.Join(dir, name)
			target := child
			if entry.Type()&os.ModeSymlink != 0 {
				resolved, err := workspace.Canonical(child)
				if err != nil {
					continue
				}
				info, err := os.Stat(resolved)
				if err != nil || !info.IsDir() {
					continue
				}
				target = resolved
			}
			walk(target, depth+1)
		}
	}

	walk(canonRoot, 0)
	slices.Sort(found)
	return found
}

// skillDirStatSignature computes a fast metadata fingerprint over regular files
// inside a skill directory without reading file contents.
func skillDirStatSignature(dir string) (string, error) {
	var parts []string
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path != dir && strings.HasPrefix(entry.Name(), ".") {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.Type().IsRegular() {
			info, err := entry.Info()
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(dir, path)
			if err != nil {
				return err
			}
			parts = append(parts, filepath.ToSlash(rel)+"|"+strconv.FormatInt(info.Size(), 10)+"|"+strconv.FormatInt(info.ModTime().UnixNano(), 10))
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Strings(parts)
	sum := sha256.Sum256([]byte(strings.Join(parts, "\n")))
	return hex.EncodeToString(sum[:]), nil
}

func (a *App) cachedSkillDirHash(dir string) (string, error) {
	idx := a.skillIdx()
	sig, sigErr := skillDirStatSignature(dir)
	if idx != nil && sigErr == nil {
		idx.mu.RLock()
		cached, ok := idx.hashes[dir]
		idx.mu.RUnlock()
		if ok && cached.statSig == sig {
			return cached.sha256, nil
		}
	}
	sum, err := skillDirHash(dir)
	if err != nil {
		return "", err
	}
	if idx != nil && sigErr == nil {
		idx.mu.Lock()
		idx.hashes[dir] = cachedDirHash{statSig: sig, sha256: sum}
		idx.mu.Unlock()
	}
	return sum, nil
}

// skillFingerprint computes a deterministic content/stat fingerprint over
// all discovered skill packages, bundled sources, and disabled rules so
// pooled resident runtimes detect external SKILL.md edits automatically.
func skillSnapshotFingerprint(packagePaths []string, bundled []string, disabled []string) string {
	h := sha256.New()
	write := func(tag, val string) {
		_, _ = io.WriteString(h, tag)
		_, _ = h.Write([]byte{0})
		_, _ = io.WriteString(h, val)
		_, _ = h.Write([]byte{0})
	}
	allPaths := make([]string, 0, len(packagePaths)+len(bundled))
	allPaths = append(allPaths, packagePaths...)
	allPaths = append(allPaths, bundled...)
	slices.Sort(allPaths)
	allPaths = slices.Compact(allPaths)
	for _, dir := range allPaths {
		realPath, info, err := skillEntryStat(dir)
		if err != nil {
			write("missing", dir)
			continue
		}
		write("pkg", dir+"|"+realPath+"|"+strconv.FormatInt(info.Size(), 10)+"|"+strconv.FormatInt(info.ModTime().UnixNano(), 10))
	}
	sortedDisabled := slices.Clone(disabled)
	slices.Sort(sortedDisabled)
	for _, d := range sortedDisabled {
		write("disabled", d)
	}
	return hex.EncodeToString(h.Sum(nil))[:24]
}

// OnSkillFilesChanged invalidates cached skill metadata, emits a skills event,
// and evicts warm runtime sessions after a user edits a skill's files via HTTP.
func (a *App) OnSkillFilesChanged(ctx context.Context, rootPath string) {
	if a == nil {
		return
	}
	a.skillIdx().invalidatePath(rootPath)
	_ = a.Store.Write(ctx, func(tx *sql.Tx) error {
		return store.Event(tx, model.Event{Type: "skills"})
	})
	a.evictRuntimeSessionsAsync(provider.EvictFilter{All: true})
}

// checkSkillNameCollisions annotates skills that share the same case-insensitive
// name across different directories with a non-fatal name_collision diagnostic.
func annotateSkillNameCollisions(skills []model.Skill) {
	byName := map[string][]int{}
	for i := range skills {
		if !skills[i].Available || skills[i].Name == "" {
			continue
		}
		key := strings.ToLower(skills[i].Name)
		byName[key] = append(byName[key], i)
	}
	for _, indices := range byName {
		if len(indices) < 2 {
			continue
		}
		for _, idx := range indices {
			if slices.ContainsFunc(skills[idx].Diagnostics, func(d model.SkillDiagnostic) bool {
				return d.Code == "name_collision"
			}) {
				continue
			}
			skills[idx].Diagnostics = append(skills[idx].Diagnostics, model.SkillDiagnostic{
				Code:    "name_collision",
				Message: fmt.Sprintf("Multiple skill directories share the name %q", skills[idx].Name),
			})
		}
	}
}

// resolveSafeBundleEntry validates an entry inside a skill package directory
// for bundling. Regular files and intra-bundle or top-level SKILL.md symlinks
// to regular files are accepted; broken/directory/escaping symlinks are rejected
// or skipped safely.
func resolveSafeBundleEntry(sourceCanon string, root *os.Root, relPath string, d fs.DirEntry) (openPath string, info fs.FileInfo, skip bool, err error) {
	if d.Type()&os.ModeSymlink == 0 {
		if d.IsDir() {
			return "", nil, false, nil
		}
		info, err = d.Info()
		if err != nil {
			return "", nil, false, err
		}
		if !info.Mode().IsRegular() {
			return "", nil, true, nil
		}
		return relPath, info, false, nil
	}
	fullPath := filepath.Join(sourceCanon, filepath.FromSlash(relPath))
	resolved, err := filepath.EvalSymlinks(fullPath)
	if err != nil {
		// Broken symlink: skip non-essential companion links; fail if SKILL.md itself is broken.
		if relPath == model.SkillEntry {
			return "", nil, false, errors.New("SKILL.md symlink target is unavailable")
		}
		return "", nil, true, nil
	}
	info, err = os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() {
		// Directory or special-file symlink inside a skill bundle: skip safely to prevent cycles.
		if relPath == model.SkillEntry {
			return "", nil, false, errors.New("SKILL.md must resolve to a regular file")
		}
		return "", nil, true, nil
	}
	// Allow intra-bundle symlinks or top-level SKILL.md (common with Stow/Nix).
	// Skip escaping non-SKILL.md symlinks so a bundle cannot exfiltrate host files.
	if relPath != model.SkillEntry && !workspace.Contains(sourceCanon, resolved) {
		return "", nil, true, nil
	}
	return resolved, info, false, nil
}
