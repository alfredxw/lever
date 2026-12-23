package plugin

import (
	"bytes"
	"context"
	"crypto/ed25519"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"lever/internal/device"
	"lever/internal/model"
)

const (
	SourceKindOfficial    = "official"
	SourceKindGit         = "git"
	SourceKindHTTPS       = "https"
	SourceKindGitHubTopic = "github-topic"

	DefaultOfficialSourceID    = "official"
	DefaultGitHubTopicSourceID = "github-topic"
	DefaultOfficialIndexURL    = "https://raw.githubusercontent.com/alfredxw/lever/main/plugins/index.json"
	DefaultGitHubTopic         = "lever-plugin"

	RegistryIndexFile = "lever-registry.json"

	maxIndexBytes       = 4 << 20
	maxGitManifestScan  = 64
	maxGitHubTopicRepos = 30
	mirrorGraceWindow   = 2500 * time.Millisecond
)

//go:embed builtin_market.json
var builtinMarketIndex []byte

var (
	topicPattern      = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]{0,49}$`)
	githubSlugPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*/[A-Za-z0-9][A-Za-z0-9._-]*$`)
)

// ParsedSourceSpec is the normalized representation of a user-entered source address.
type ParsedSourceSpec struct {
	Kind        string
	Spec        string
	Ref         string
	DefaultName string
	AuthMode    string
}

// SourceFetchError carries a categorized failure reason for UI remediation.
type SourceFetchError struct {
	Kind    string // rate_limit | auth | network | invalid
	Message string
	Err     error
}

func (e *SourceFetchError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return "Failed to fetch plugin source"
}

func (e *SourceFetchError) Unwrap() error { return e.Err }

// FetchSourceResult holds parsed items and verification metadata from one source sync.
type FetchSourceResult struct {
	SourceName  string
	Items       []model.PluginCatalogItem
	SignedState string
}

// ParseSourceSpec detects and validates a plugin source address (Git repo, GitHub repo,
// HTTPS/HTTP JSON index, or GitHub topic:name).
func ParseSourceSpec(raw, ref string) (ParsedSourceSpec, error) {
	raw = strings.TrimSpace(raw)
	ref = strings.TrimSpace(ref)
	if raw == "" {
		return ParsedSourceSpec{}, errors.New("Enter a plugin source URL, Git repository, or topic:name")
	}
	if len(raw) > 2048 || strings.IndexFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return ParsedSourceSpec{}, errors.New("Plugin source address contains invalid whitespace or control characters")
	}

	// 1. GitHub topic discovery: topic:<name>
	if strings.HasPrefix(strings.ToLower(raw), "topic:") {
		topic := strings.TrimSpace(raw[len("topic:"):])
		if !topicPattern.MatchString(topic) {
			return ParsedSourceSpec{}, errors.New("Enter a valid GitHub topic such as topic:lever-plugin")
		}
		return ParsedSourceSpec{
			Kind:        SourceKindGitHubTopic,
			Spec:        "topic:" + strings.ToLower(topic),
			DefaultName: "GitHub · " + strings.ToLower(topic),
			AuthMode:    "optional-token",
		}, nil
	}

	// 2. GitHub shorthand: github:owner/repo
	if strings.HasPrefix(strings.ToLower(raw), "github:") {
		slug := strings.TrimSuffix(strings.Trim(strings.TrimSpace(raw[len("github:"):]), "/"), ".git")
		if !githubSlugPattern.MatchString(slug) {
			return ParsedSourceSpec{}, errors.New("Enter github:owner/repo")
		}
		gitURL := "https://github.com/" + slug + ".git"
		if _, err := GitSource(gitURL, ref, ""); err != nil {
			return ParsedSourceSpec{}, err
		}
		return ParsedSourceSpec{
			Kind:        SourceKindGit,
			Spec:        gitURL,
			Ref:         ref,
			DefaultName: slug,
			AuthMode:    "git",
		}, nil
	}

	// 3. Explicit git: prefix or SSH / SCP Git repo
	gitCandidate := raw
	explicitGit := false
	if strings.HasPrefix(strings.ToLower(raw), "git:") && !strings.HasPrefix(strings.ToLower(raw), "git@") {
		gitCandidate = strings.TrimSpace(raw[len("git:"):])
		explicitGit = true
	}
	if explicitGit || scpRemote.MatchString(gitCandidate) || strings.HasPrefix(strings.ToLower(gitCandidate), "ssh://") {
		if _, err := GitSource(gitCandidate, ref, ""); err != nil {
			return ParsedSourceSpec{}, err
		}
		return ParsedSourceSpec{
			Kind:        SourceKindGit,
			Spec:        gitCandidate,
			Ref:         ref,
			DefaultName: gitRepoDisplayName(gitCandidate),
			AuthMode:    "git",
		}, nil
	}

	// 4. HTTP(S) URL: distinguish Git repo vs static JSON index
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || strings.HasPrefix(u.Hostname(), "-") {
		return ParsedSourceSpec{}, errors.New("Enter an HTTPS/HTTP index URL, SSH/HTTPS Git repository, github:owner/repo, or topic:name")
	}
	if _, hasPass := u.User.Password(); hasPass || u.User != nil {
		return ParsedSourceSpec{}, errors.New("Do not embed credentials in the source URL; configure a token or use host Git credentials")
	}
	if u.Fragment != "" {
		return ParsedSourceSpec{}, errors.New("Source URL must not contain a fragment")
	}

	cleanPath := strings.TrimRight(u.Path, "/")
	isGitHubRepo := strings.EqualFold(u.Hostname(), "github.com") &&
		len(strings.Split(strings.TrimPrefix(cleanPath, "/"), "/")) == 2 &&
		!strings.HasSuffix(strings.ToLower(cleanPath), ".json")
	isGitURL := strings.HasSuffix(strings.ToLower(cleanPath), ".git") || isGitHubRepo

	if isGitURL {
		if u.Scheme != "https" {
			return ParsedSourceSpec{}, errors.New("Git repositories over HTTP must use https:// or SSH")
		}
		if isGitHubRepo && !strings.HasSuffix(strings.ToLower(cleanPath), ".git") {
			u.Path = cleanPath + ".git"
		}
		gitURL := u.String()
		if _, err := GitSource(gitURL, ref, ""); err != nil {
			return ParsedSourceSpec{}, err
		}
		return ParsedSourceSpec{
			Kind:        SourceKindGit,
			Spec:        gitURL,
			Ref:         ref,
			DefaultName: gitRepoDisplayName(gitURL),
			AuthMode:    "git",
		}, nil
	}

	if cleanPath == "" {
		return ParsedSourceSpec{}, errors.New("Enter the full path to the plugin index JSON file")
	}
	return ParsedSourceSpec{
		Kind:        SourceKindHTTPS,
		Spec:        u.String(),
		DefaultName: u.Hostname(),
		AuthMode:    "none",
	}, nil
}

func gitRepoDisplayName(spec string) string {
	trimmed := strings.TrimSuffix(strings.TrimRight(spec, "/"), ".git")
	if m := scpRemote.FindStringSubmatch(trimmed); m != nil {
		parts := strings.Split(strings.Trim(m[2], "/"), "/")
		if len(parts) > 0 {
			return parts[len(parts)-1]
		}
	}
	if u, err := url.Parse(trimmed); err == nil {
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) >= 2 && strings.EqualFold(u.Hostname(), "github.com") {
			return parts[len(parts)-2] + "/" + parts[len(parts)-1]
		}
		if len(parts) > 0 && parts[len(parts)-1] != "" {
			return parts[len(parts)-1]
		}
		if u.Hostname() != "" {
			return u.Hostname()
		}
	}
	return trimmed
}

func gitRepoAuthor(spec string) string {
	trimmed := strings.TrimSuffix(strings.TrimRight(spec, "/"), ".git")
	if m := scpRemote.FindStringSubmatch(trimmed); m != nil {
		parts := strings.Split(strings.Trim(m[2], "/"), "/")
		if len(parts) >= 2 {
			return parts[len(parts)-2]
		}
	}
	if u, err := url.Parse(trimmed); err == nil {
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) >= 2 {
			return parts[len(parts)-2]
		}
		return u.Hostname()
	}
	return ""
}

// ValidatePublicKey parses an optional ed25519:<base64> signing public key.
func ValidatePublicKey(raw string) (ed25519.PublicKey, string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, "", nil
	}
	encoded, ok := strings.CutPrefix(raw, "ed25519:")
	if !ok {
		return nil, "", errors.New("Signing public key must use the format ed25519:<base64>")
	}
	encoded = strings.TrimSpace(encoded)
	decoded, err := decodeBase64(encoded)
	if err != nil || len(decoded) != ed25519.PublicKeySize {
		return nil, "", errors.New("Signing public key must be a valid 32-byte Ed25519 base64 key")
	}
	return ed25519.PublicKey(decoded), "ed25519:" + base64.StdEncoding.EncodeToString(decoded), nil
}

func decodeBase64(s string) ([]byte, error) {
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	if b, err := base64.RawStdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	if b, err := base64.RawURLEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.URLEncoding.DecodeString(s)
}

// FetchSource dispatches syncing to the appropriate source implementation.
func FetchSource(ctx context.Context, src model.PluginSource, token string, settings model.PluginMarketSettings) (FetchSourceResult, error) {
	switch src.Kind {
	case SourceKindOfficial:
		return FetchOfficialIndex(ctx, src, settings)
	case SourceKindGit:
		return ScanGitSource(ctx, src)
	case SourceKindHTTPS:
		return FetchHTTPSIndex(ctx, src, token, settings)
	case SourceKindGitHubTopic:
		return FetchGitHubTopic(ctx, src, token, settings)
	default:
		return FetchSourceResult{}, &SourceFetchError{Kind: "invalid", Message: "Unsupported plugin source kind"}
	}
}

// BuiltinOfficialItems parses the embedded fallback catalog shipped with Lever.
func BuiltinOfficialItems(src model.PluginSource) []model.PluginCatalogItem {
	res, err := parseIndexBytes(builtinMarketIndex, src, "")
	if err != nil {
		return nil
	}
	return res.Items
}

// FetchOfficialIndex retrieves the official plugin index (racing a CDN mirror when
// ChinaMirror is enabled) and falls back cleanly to the embedded snapshot when unreachable.
func FetchOfficialIndex(ctx context.Context, src model.PluginSource, settings model.PluginMarketSettings) (FetchSourceResult, error) {
	target := strings.TrimSpace(os.Getenv("LEVER_PLUGIN_MARKET_URL"))
	if target == "" {
		target = src.Spec
	}
	if target == "" {
		target = DefaultOfficialIndexURL
	}
	if strings.EqualFold(target, "off") {
		return parseIndexBytes(builtinMarketIndex, src, "")
	}
	raw, err := fetchURLWithMirror(ctx, target, "", settings.ChinaMirror)
	if err == nil {
		res, parseErr := parseIndexBytes(raw, src, "")
		if parseErr == nil {
			return res, nil
		}
	}
	// Degrade cleanly to embedded official snapshot so first-run or offline workspaces stay usable.
	res, fallbackErr := parseIndexBytes(builtinMarketIndex, src, "")
	if fallbackErr != nil {
		return FetchSourceResult{}, err
	}
	return res, nil
}

// FetchHTTPSIndex downloads and validates a static JSON registry index (with optional
// Bearer token and optional Ed25519 signature verification).
func FetchHTTPSIndex(ctx context.Context, src model.PluginSource, token string, settings model.PluginMarketSettings) (FetchSourceResult, error) {
	raw, err := fetchURLWithMirror(ctx, src.Spec, token, settings.ChinaMirror && token == "")
	if err != nil {
		return FetchSourceResult{}, err
	}
	return parseIndexBytes(raw, src, src.PublicKey)
}

type indexDocument struct {
	SchemaVersion int                `json:"schemaVersion"`
	Name          string             `json:"name,omitempty"`
	UpdatedAt     string             `json:"updatedAt,omitempty"`
	Plugins       []indexPluginEntry `json:"plugins"`
}

type signedIndexEnvelope struct {
	Payload   string `json:"payload"`
	Signature string `json:"signature"`
}

type indexPluginEntry struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Version       string   `json:"version"`
	Description   string   `json:"description,omitempty"`
	Author        string   `json:"author,omitempty"`
	Homepage      string   `json:"homepage,omitempty"`
	Tags          []string `json:"tags,omitempty"`
	Capabilities  []string `json:"capabilities,omitempty"`
	PrimaryKind   string   `json:"primaryKind,omitempty"`
	RepoURL       string   `json:"repoUrl"`
	Path          string   `json:"path,omitempty"`
	Ref           string   `json:"ref,omitempty"`
	Commit        string   `json:"commit,omitempty"`
	Tree          string   `json:"tree,omitempty"`
	Stars         *int     `json:"stars,omitempty"`
	UpdatedAt     string   `json:"updatedAt,omitempty"`
	Featured      bool     `json:"featured,omitempty"`
	Permissions   []string `json:"permissions,omitempty"`
	HasLocalExec  bool     `json:"hasLocalExec,omitempty"`
	ReadmeSummary string   `json:"readmeSummary,omitempty"`
}

func parseIndexBytes(raw []byte, src model.PluginSource, publicKeyStr string) (FetchSourceResult, error) {
	pubKey, _, err := ValidatePublicKey(publicKeyStr)
	if err != nil {
		return FetchSourceResult{}, &SourceFetchError{Kind: "invalid", Message: err.Error(), Err: err}
	}

	payloadBytes := raw
	signedState := "unsigned"

	var env signedIndexEnvelope
	if json.Unmarshal(raw, &env) == nil && env.Payload != "" && env.Signature != "" {
		if pubKey != nil {
			sigEncoded, ok := strings.CutPrefix(strings.TrimSpace(env.Signature), "ed25519:")
			if !ok {
				return FetchSourceResult{SignedState: "invalid"}, &SourceFetchError{Kind: "invalid", Message: "Index signature must use ed25519:<base64> format"}
			}
			sigBytes, decErr := decodeBase64(strings.TrimSpace(sigEncoded))
			if decErr != nil || len(sigBytes) != ed25519.SignatureSize || !ed25519.Verify(pubKey, []byte(env.Payload), sigBytes) {
				return FetchSourceResult{SignedState: "invalid"}, &SourceFetchError{Kind: "invalid", Message: "Plugin index Ed25519 signature verification failed"}
			}
			signedState = "verified"
		}
		payloadBytes = []byte(env.Payload)
	} else if pubKey != nil {
		return FetchSourceResult{SignedState: "invalid"}, &SourceFetchError{Kind: "invalid", Message: "Source requires a signed index envelope matching the configured Ed25519 public key"}
	}

	var doc indexDocument
	if err := json.Unmarshal(payloadBytes, &doc); err != nil {
		return FetchSourceResult{}, &SourceFetchError{Kind: "invalid", Message: "Invalid plugin index JSON: " + err.Error(), Err: err}
	}
	if doc.SchemaVersion != 0 && doc.SchemaVersion != 1 {
		return FetchSourceResult{}, &SourceFetchError{Kind: "invalid", Message: fmt.Sprintf("Unsupported plugin index schemaVersion %d", doc.SchemaVersion)}
	}

	trust := sourceTrust(src, signedState)
	items := make([]model.PluginCatalogItem, 0, len(doc.Plugins))
	seen := map[string]bool{}
	for _, entry := range doc.Plugins {
		item, ok := normalizeIndexEntry(entry, src, trust, "")
		if !ok || seen[item.ID] {
			continue
		}
		seen[item.ID] = true
		items = append(items, item)
	}
	return FetchSourceResult{
		SourceName:  strings.TrimSpace(doc.Name),
		Items:       items,
		SignedState: signedState,
	}, nil
}

func sourceTrust(src model.PluginSource, signedState string) string {
	switch src.Kind {
	case SourceKindOfficial:
		return "official"
	case SourceKindGitHubTopic:
		return "community"
	default:
		if signedState == "verified" {
			return "verified"
		}
		return "intranet"
	}
}

func normalizeIndexEntry(entry indexPluginEntry, src model.PluginSource, trust, defaultRepoURL string) (model.PluginCatalogItem, bool) {
	id := strings.TrimSpace(entry.ID)
	name := strings.TrimSpace(entry.Name)
	version := strings.TrimSpace(entry.Version)
	repoURL := strings.TrimSpace(entry.RepoURL)
	if repoURL == "" {
		repoURL = defaultRepoURL
	}
	if !identifier.MatchString(id) || strings.HasPrefix(id, "lever.") || name == "" || version == "" || repoURL == "" {
		return model.PluginCatalogItem{}, false
	}
	parsedGit, err := GitSource(repoURL, entry.Ref, entry.Path)
	if err != nil {
		return model.PluginCatalogItem{}, false
	}
	caps := normalizeCapabilities(entry.Capabilities)
	primary := strings.TrimSpace(entry.PrimaryKind)
	if primary == "" {
		if len(caps) > 0 {
			primary = caps[0]
		} else {
			primary = "other"
		}
	}
	return model.PluginCatalogItem{
		SourceID:      src.ID,
		SourceName:    src.Name,
		SourceKind:    src.Kind,
		ID:            id,
		Name:          name,
		Version:       version,
		Description:   strings.TrimSpace(entry.Description),
		Author:        strings.TrimSpace(entry.Author),
		Homepage:      safeHTTPURL(entry.Homepage),
		Tags:          compactStrings(entry.Tags, 8),
		Capabilities:  caps,
		PrimaryKind:   primary,
		RepoURL:       parsedGit.URL,
		Path:          parsedGit.Path,
		Ref:           parsedGit.Ref,
		Commit:        strings.TrimSpace(entry.Commit),
		Tree:          strings.TrimSpace(entry.Tree),
		Stars:         entry.Stars,
		UpdatedAt:     strings.TrimSpace(entry.UpdatedAt),
		Featured:      entry.Featured && src.Kind != SourceKindGitHubTopic,
		Trust:         trust,
		Permissions:   compactStrings(entry.Permissions, 16),
		HasLocalExec:  entry.HasLocalExec,
		ReadmeSummary: strings.TrimSpace(entry.ReadmeSummary),
	}, true
}

func normalizeCapabilities(raw []string) []string {
	valid := []string{"channels", "views", "taskSources", "eventSources", "resourceSources", "gitForges", "providers"}
	out := make([]string, 0, len(raw))
	for _, c := range raw {
		c = strings.TrimSpace(c)
		if slices.Contains(valid, c) && !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out
}

func compactStrings(raw []string, limit int) []string {
	out := make([]string, 0, min(len(raw), limit))
	for _, s := range raw {
		s = strings.TrimSpace(s)
		if s == "" || slices.Contains(out, s) {
			continue
		}
		out = append(out, s)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func safeHTTPURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return ""
	}
	return u.String()
}

// ScanGitSource inspects a Git repository (single plugin, monorepo with subdirectories,
// or repository with root lever-registry.json) using host Git/SSH credentials without
// checking out or executing any hooks or scripts.
func ScanGitSource(ctx context.Context, src model.PluginSource) (FetchSourceResult, error) {
	gitSrc, err := GitSource(src.Spec, src.Ref, "")
	if err != nil {
		return FetchSourceResult{}, &SourceFetchError{Kind: "invalid", Message: err.Error(), Err: err}
	}
	resolved, commit, err := ResolveGit(ctx, gitSrc)
	if err != nil {
		return FetchSourceResult{}, classifyGitError(err)
	}

	scanCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	repoDir, err := os.MkdirTemp("", "lever-source-git-")
	if err != nil {
		return FetchSourceResult{}, &SourceFetchError{Kind: "network", Message: err.Error(), Err: err}
	}
	defer os.RemoveAll(repoDir)

	initArgs := []string{"init", "--quiet", "--bare", "--template="}
	if len(commit) == 64 {
		initArgs = append(initArgs, "--object-format=sha256")
	}
	for _, args := range [][]string{
		initArgs,
		{"remote", "add", "origin", resolved.URL},
		{"fetch", "--quiet", "--no-tags", "--depth=1", "--filter=blob:none", "origin", commit},
	} {
		if _, err := gitOutput(scanCtx, repoDir, args...); err != nil {
			return FetchSourceResult{}, classifyGitError(err)
		}
	}

	treeOut, err := gitOutputRaw(scanCtx, repoDir, "ls-tree", "-r", "-z", "--name-only", commit)
	if err != nil {
		return FetchSourceResult{}, classifyGitError(err)
	}
	var allFiles []string
	for entry := range bytes.SplitSeq(treeOut, []byte{0}) {
		if len(entry) > 0 {
			allFiles = append(allFiles, string(entry))
		}
	}

	commitDate, _ := gitOutput(scanCtx, repoDir, "show", "-s", "--format=%cI", commit)
	defaultAuthor := gitRepoAuthor(resolved.URL)

	// Option A: explicit lever-registry.json at repository root.
	if slices.Contains(allFiles, RegistryIndexFile) {
		raw, err := gitBlob(scanCtx, repoDir, commit+":"+RegistryIndexFile, maxIndexBytes)
		if err == nil {
			var doc indexDocument
			if json.Unmarshal(raw, &doc) == nil {
				items := make([]model.PluginCatalogItem, 0, len(doc.Plugins))
				seen := map[string]bool{}
				for _, entry := range doc.Plugins {
					if entry.Ref == "" {
						entry.Ref = resolved.Ref
					}
					if entry.UpdatedAt == "" {
						entry.UpdatedAt = commitDate
					}
					if entry.Author == "" {
						entry.Author = defaultAuthor
					}
					item, ok := normalizeIndexEntry(entry, src, sourceTrust(src, ""), resolved.URL)
					if !ok || seen[item.ID] {
						continue
					}
					if item.RepoURL == resolved.URL {
						item.Commit = commit
						if treeOID, terr := gitSubtreeOID(scanCtx, repoDir, commit, item.Path); terr == nil {
							item.Tree = treeOID
						}
					}
					seen[item.ID] = true
					items = append(items, item)
				}
				return FetchSourceResult{
					SourceName: strings.TrimSpace(doc.Name),
					Items:      items,
				}, nil
			}
		}
	}

	// Option B: zero-ops discovery of root or subdirectory lever-plugin.json manifests.
	fileSet := make(map[string]struct{}, len(allFiles))
	manifestPaths := make([]string, 0, 8)
	for _, f := range allFiles {
		fileSet[f] = struct{}{}
		if path.Base(f) != ManifestFile {
			continue
		}
		dir := path.Dir(f)
		if dir == "." {
			manifestPaths = append(manifestPaths, f)
			continue
		}
		parts := strings.Split(dir, "/")
		if len(parts) > 2 || shouldSkipScanDir(parts) {
			continue
		}
		manifestPaths = append(manifestPaths, f)
	}
	sort.Strings(manifestPaths)
	if len(manifestPaths) > maxGitManifestScan {
		manifestPaths = manifestPaths[:maxGitManifestScan]
	}

	items := make([]model.PluginCatalogItem, 0, len(manifestPaths))
	seen := map[string]bool{}
	for _, mf := range manifestPaths {
		raw, err := gitBlob(scanCtx, repoDir, commit+":"+mf, 256<<10)
		if err != nil {
			continue
		}
		var manifest model.PluginManifest
		if err := json.Unmarshal(raw, &manifest); err != nil {
			continue
		}
		if err := Validate(manifest); err != nil {
			continue
		}
		if seen[manifest.ID] {
			continue
		}
		seen[manifest.ID] = true

		subdir := path.Dir(mf)
		if subdir == "." {
			subdir = ""
		}
		treeOID, _ := gitSubtreeOID(scanCtx, repoDir, commit, subdir)
		readmeSummary := ""
		for _, candidate := range []string{"README.md", "readme.md"} {
			readmePath := candidate
			if subdir != "" {
				readmePath = subdir + "/" + candidate
			}
			if _, ok := fileSet[readmePath]; ok {
				if rb, rerr := gitBlob(scanCtx, repoDir, commit+":"+readmePath, 16<<10); rerr == nil {
					readmeSummary = extractReadmeSummary(string(rb))
				}
				break
			}
		}
		item := CatalogItemFromManifest(manifest, src, resolved.URL, subdir, resolved.Ref, commit, treeOID, defaultAuthor, "", nil, commitDate, readmeSummary, sourceTrust(src, ""))
		items = append(items, item)
	}

	if len(items) == 0 {
		return FetchSourceResult{}, &SourceFetchError{
			Kind:    "invalid",
			Message: "No valid lever-plugin.json or lever-registry.json found in repository",
		}
	}
	return FetchSourceResult{Items: items}, nil
}

func shouldSkipScanDir(parts []string) bool {
	for _, p := range parts {
		lower := strings.ToLower(p)
		if strings.HasPrefix(p, ".") || lower == "node_modules" || lower == "vendor" || lower == "testdata" || lower == "dist" || lower == "build" {
			return true
		}
	}
	return false
}

type limitedBuffer struct {
	buf   bytes.Buffer
	limit int64
	over  bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if int64(l.buf.Len())+int64(len(p)) > l.limit {
		l.over = true
		return 0, errors.New("output exceeds size limit")
	}
	return l.buf.Write(p)
}

func gitOutputRaw(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd, err := gitCommand(dir, args...)
	if err != nil {
		return nil, err
	}
	return device.OutputCommand(ctx, cmd)
}

func gitBlob(ctx context.Context, repoDir, spec string, maxBytes int64) ([]byte, error) {
	cmd, err := gitCommand(repoDir, "cat-file", "blob", spec)
	if err != nil {
		return nil, err
	}
	lb := &limitedBuffer{limit: maxBytes}
	if err := device.WriteCommandOutput(ctx, cmd, lb); err != nil {
		return nil, err
	}
	return lb.buf.Bytes(), nil
}

func gitSubtreeOID(ctx context.Context, repoDir, commit, subdir string) (string, error) {
	ref := commit + "^{tree}"
	if subdir != "" {
		ref = commit + ":" + subdir
	}
	oid, err := gitOutput(ctx, repoDir, "rev-parse", "--verify", ref)
	if err != nil || !gitObjectID.MatchString(oid) {
		return "", errors.New("subtree not found")
	}
	return oid, nil
}

func classifyGitError(err error) error {
	msg := strings.TrimSpace(err.Error())
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "permission denied") || strings.Contains(lower, "authentication failed") || strings.Contains(lower, "could not read username") {
		return &SourceFetchError{Kind: "auth", Message: "Git authentication failed. Verify your local SSH key or Git credentials: " + msg, Err: err}
	}
	return &SourceFetchError{Kind: "network", Message: "Git fetch failed: " + msg, Err: err}
}

// CatalogItemFromManifest derives a full catalog item from a validated PluginManifest.
func CatalogItemFromManifest(
	manifest model.PluginManifest,
	src model.PluginSource,
	repoURL, subPath, ref, commit, tree, author, homepage string,
	stars *int,
	updatedAt, readmeSummary, trust string,
) model.PluginCatalogItem {
	caps := ManifestCapabilities(manifest)
	primary := "other"
	if len(caps) > 0 {
		primary = caps[0]
	}
	perms := manifestPermissions(manifest)
	return model.PluginCatalogItem{
		SourceID:      src.ID,
		SourceName:    src.Name,
		SourceKind:    src.Kind,
		ID:            manifest.ID,
		Name:          manifest.Name,
		Version:       manifest.Version,
		Description:   strings.TrimSpace(manifest.Description),
		Author:        author,
		Homepage:      safeHTTPURL(homepage),
		Capabilities:  caps,
		PrimaryKind:   primary,
		RepoURL:       repoURL,
		Path:          subPath,
		Ref:           ref,
		Commit:        commit,
		Tree:          tree,
		Stars:         stars,
		UpdatedAt:     updatedAt,
		Trust:         trust,
		Permissions:   perms,
		HasLocalExec:  ManifestHasLocalExecutable(manifest),
		ReadmeSummary: readmeSummary,
	}
}

// ManifestCapabilities returns ordered capability keys contributed by a manifest.
func ManifestCapabilities(m model.PluginManifest) []string {
	c := m.Contributes
	caps := make([]string, 0, 4)
	if len(c.Channels) > 0 {
		caps = append(caps, "channels")
	}
	if len(c.Views) > 0 {
		caps = append(caps, "views")
	}
	if len(c.TaskSources) > 0 {
		caps = append(caps, "taskSources")
	}
	if len(c.EventSources) > 0 {
		caps = append(caps, "eventSources")
	}
	if len(c.ResourceSources) > 0 {
		caps = append(caps, "resourceSources")
	}
	if len(c.GitForges) > 0 {
		caps = append(caps, "gitForges")
	}
	if len(c.Providers) > 0 {
		caps = append(caps, "providers")
	}
	return caps
}

// ManifestHasLocalExecutable reports whether installing the manifest introduces
// a local executable command or stdio backend.
func ManifestHasLocalExecutable(m model.PluginManifest) bool {
	c := m.Contributes
	if len(c.Channels) > 0 || len(c.EventSources) > 0 || len(c.TaskSources) > 0 || len(c.ResourceSources) > 0 || len(c.GitForges) > 0 {
		return true
	}
	for _, p := range c.Providers {
		if strings.TrimSpace(p.Command) != "" {
			return true
		}
	}
	for _, v := range c.Views {
		if v.Backend != nil && strings.TrimSpace(v.Backend.Command) != "" {
			return true
		}
	}
	return false
}

func manifestPermissions(m model.PluginManifest) []string {
	var perms []string
	for _, v := range m.Contributes.Views {
		for _, p := range v.Permissions {
			if p != "" && !slices.Contains(perms, p) {
				perms = append(perms, p)
			}
		}
	}
	return perms
}

func extractReadmeSummary(md string) string {
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	var out []string
	inCode := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inCode = !inCode
			continue
		}
		if inCode || trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "![") || strings.HasPrefix(trimmed, "<") || strings.HasPrefix(trimmed, "|") {
			if len(out) > 0 && trimmed == "" {
				break
			}
			continue
		}
		out = append(out, trimmed)
		if len(strings.Join(out, " ")) >= 280 {
			break
		}
	}
	summary := strings.Join(out, " ")
	if len(summary) > 360 {
		summary = summary[:357] + "..."
	}
	return summary
}

// FetchGitHubTopic discovers public repositories tagged with a GitHub topic
// (e.g. topic:lever-plugin) and reads their root lever-plugin.json or lever-registry.json.
func FetchGitHubTopic(ctx context.Context, src model.PluginSource, token string, settings model.PluginMarketSettings) (FetchSourceResult, error) {
	topic := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(src.Spec)), "topic:")
	if !topicPattern.MatchString(topic) {
		return FetchSourceResult{}, &SourceFetchError{Kind: "invalid", Message: "Invalid GitHub topic"}
	}
	apiBase := strings.TrimRight(strings.TrimSpace(os.Getenv("LEVER_GITHUB_API_URL")), "/")
	if apiBase == "" {
		apiBase = "https://api.github.com"
	}
	rawBase := strings.TrimRight(strings.TrimSpace(os.Getenv("LEVER_GITHUB_RAW_URL")), "/")
	if rawBase == "" {
		rawBase = "https://raw.githubusercontent.com"
	}
	effectiveToken := strings.TrimSpace(token)
	if effectiveToken == "" {
		for _, k := range []string{"GITHUB_TOKEN", "GH_TOKEN"} {
			if v := strings.TrimSpace(os.Getenv(k)); v != "" {
				effectiveToken = v
				break
			}
		}
	}

	q := url.Values{
		"q":        {"topic:" + topic + " archived:false fork:false"},
		"sort":     {"stars"},
		"order":    {"desc"},
		"per_page": {fmt.Sprintf("%d", maxGitHubTopicRepos)},
	}
	searchURL := apiBase + "/search/repositories?" + q.Encode()
	body, err := httpGetLimited(ctx, searchURL, effectiveToken, "application/vnd.github+json", maxIndexBytes)
	if err != nil {
		return FetchSourceResult{}, err
	}

	var searchResp struct {
		Items []struct {
			FullName      string `json:"full_name"`
			HTMLURL       string `json:"html_url"`
			Description   string `json:"description"`
			Homepage      string `json:"homepage"`
			Stars         int    `json:"stargazers_count"`
			DefaultBranch string `json:"default_branch"`
			PushedAt      string `json:"pushed_at"`
			Owner         struct {
				Login string `json:"login"`
			} `json:"owner"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &searchResp); err != nil {
		return FetchSourceResult{}, &SourceFetchError{Kind: "invalid", Message: "Invalid GitHub search response", Err: err}
	}

	type repoResult struct {
		items []model.PluginCatalogItem
	}
	results := make([]repoResult, len(searchResp.Items))
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup

	for i, repo := range searchResp.Items {
		branch := strings.TrimSpace(repo.DefaultBranch)
		if branch == "" {
			branch = "main"
		}
		wg.Add(1)
		go func(idx int, fullName, htmlURL, desc, homepage, owner, defaultBranch, pushedAt string, stars int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			rctx, cancel := context.WithTimeout(ctx, 12*time.Second)
			defer cancel()

			repoGitURL := "https://github.com/" + fullName + ".git"
			if htmlURL != "" && strings.HasPrefix(htmlURL, "https://") {
				repoGitURL = strings.TrimRight(htmlURL, "/") + ".git"
			}
			useMirror := settings.ChinaMirror && rawBase == "https://raw.githubusercontent.com"

			// 1. Try root lever-plugin.json
			mfURL := fmt.Sprintf("%s/%s/%s/%s", rawBase, fullName, url.PathEscape(defaultBranch), ManifestFile)
			if raw, rerr := fetchURLWithMirror(rctx, mfURL, "", useMirror); rerr == nil {
				var manifest model.PluginManifest
				if json.Unmarshal(raw, &manifest) == nil && Validate(manifest) == nil {
					if manifest.Description == "" {
						manifest.Description = desc
					}
					st := stars
					results[idx].items = []model.PluginCatalogItem{
						CatalogItemFromManifest(manifest, src, repoGitURL, "", defaultBranch, "", "", owner, homepage, &st, pushedAt, "", "community"),
					}
					return
				}
			}

			// 2. Fallback: root lever-registry.json for multi-plugin repositories
			regURL := fmt.Sprintf("%s/%s/%s/%s", rawBase, fullName, url.PathEscape(defaultBranch), RegistryIndexFile)
			if raw, rerr := fetchURLWithMirror(rctx, regURL, "", useMirror); rerr == nil {
				var doc indexDocument
				if json.Unmarshal(raw, &doc) == nil {
					st := stars
					out := make([]model.PluginCatalogItem, 0, len(doc.Plugins))
					for _, entry := range doc.Plugins {
						if entry.Ref == "" {
							entry.Ref = defaultBranch
						}
						if entry.Author == "" {
							entry.Author = owner
						}
						if entry.UpdatedAt == "" {
							entry.UpdatedAt = pushedAt
						}
						if entry.Stars == nil {
							entry.Stars = &st
						}
						if item, ok := normalizeIndexEntry(entry, src, "community", repoGitURL); ok {
							out = append(out, item)
						}
					}
					results[idx].items = out
				}
			}
		}(i, repo.FullName, repo.HTMLURL, repo.Description, repo.Homepage, repo.Owner.Login, branch, repo.PushedAt, repo.Stars)
	}
	wg.Wait()

	items := make([]model.PluginCatalogItem, 0, len(searchResp.Items))
	seen := map[string]bool{}
	for _, r := range results {
		for _, it := range r.items {
			if seen[it.ID] {
				continue
			}
			seen[it.ID] = true
			items = append(items, it)
		}
	}
	return FetchSourceResult{Items: items}, nil
}

// --- HTTP helpers with redirect credential stripping & optional CDN mirror race ---

func newSourceHTTPClient(origHost string) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	return &http.Client{
		Transport: transport,
		Timeout:   20 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("stopped after 5 redirects")
			}
			if !strings.EqualFold(req.URL.Host, origHost) {
				req.Header.Del("Authorization")
			}
			return nil
		},
	}
}

func httpGetLimited(ctx context.Context, address, token, accept string, limit int64) ([]byte, error) {
	u, err := url.Parse(address)
	if err != nil {
		return nil, &SourceFetchError{Kind: "invalid", Message: "Invalid URL", Err: err}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, &SourceFetchError{Kind: "invalid", Message: err.Error(), Err: err}
	}
	req.Header.Set("User-Agent", "Lever")
	if accept != "" {
		req.Header.Set("Accept", accept)
	} else {
		req.Header.Set("Accept", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := newSourceHTTPClient(u.Host)
	resp, err := client.Do(req)
	if err != nil {
		return nil, &SourceFetchError{Kind: "network", Message: err.Error(), Err: err}
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		return nil, &SourceFetchError{Kind: "auth", Message: "Authentication rejected (HTTP 401). Check the configured read-only token."}
	}
	if resp.StatusCode == http.StatusTooManyRequests ||
		(resp.StatusCode == http.StatusForbidden && (resp.Header.Get("X-RateLimit-Remaining") == "0" || resp.Header.Get("Retry-After") != "")) {
		return nil, &SourceFetchError{Kind: "rate_limit", Message: "API rate limit reached. Configure a read-only token to raise the hourly quota."}
	}
	if resp.StatusCode == http.StatusForbidden {
		bodySnippet, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if strings.Contains(strings.ToLower(string(bodySnippet)), "rate limit") {
			return nil, &SourceFetchError{Kind: "rate_limit", Message: "API rate limit reached. Configure a read-only token to raise the hourly quota."}
		}
		return nil, &SourceFetchError{Kind: "auth", Message: "Access denied (HTTP 403). Check permissions or token."}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &SourceFetchError{Kind: "network", Message: fmt.Sprintf("Source returned HTTP %d", resp.StatusCode)}
	}
	if resp.ContentLength > limit {
		return nil, &SourceFetchError{Kind: "invalid", Message: "Plugin index exceeds maximum allowed size"}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, &SourceFetchError{Kind: "network", Message: err.Error(), Err: err}
	}
	if int64(len(data)) > limit {
		return nil, &SourceFetchError{Kind: "invalid", Message: "Plugin index exceeds maximum allowed size"}
	}
	return data, nil
}

func jsDelivrMirrorURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || !strings.EqualFold(u.Hostname(), "raw.githubusercontent.com") {
		return ""
	}
	parts := strings.Split(strings.TrimPrefix(u.Path, "/"), "/")
	if len(parts) < 4 {
		return ""
	}
	owner, repo, ref := parts[0], parts[1], parts[2]
	rest := strings.Join(parts[3:], "/")
	return fmt.Sprintf("https://cdn.jsdelivr.net/gh/%s/%s@%s/%s", owner, repo, ref, rest)
}

func fetchURLWithMirror(ctx context.Context, rawURL, token string, useMirror bool) ([]byte, error) {
	mirror := ""
	if useMirror && token == "" {
		mirror = jsDelivrMirrorURL(rawURL)
	}
	if mirror == "" {
		return httpGetLimited(ctx, rawURL, token, "application/json", maxIndexBytes)
	}

	type outcome struct {
		data []byte
		err  error
	}
	raceCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	primaryCh := make(chan outcome, 1)
	mirrorCh := make(chan outcome, 1)
	go func() {
		b, err := httpGetLimited(raceCtx, rawURL, "", "application/json", maxIndexBytes)
		primaryCh <- outcome{b, err}
	}()
	go func() {
		b, err := httpGetLimited(raceCtx, mirror, "", "application/json", maxIndexBytes)
		mirrorCh <- outcome{b, err}
	}()

	var mirrorRes *outcome
	for i := 0; i < 2; i++ {
		select {
		case p := <-primaryCh:
			if p.err == nil {
				return p.data, nil
			}
			if mirrorRes != nil {
				if mirrorRes.err == nil {
					return mirrorRes.data, nil
				}
				return nil, p.err
			}
			// Wait for mirror as fallback.
			m := <-mirrorCh
			if m.err == nil {
				return m.data, nil
			}
			return nil, p.err
		case m := <-mirrorCh:
			mirrorRes = &m
			if m.err != nil {
				p := <-primaryCh
				return p.data, p.err
			}
			// Mirror answered first; give official URL a short grace window for freshest data.
			timer := time.NewTimer(mirrorGraceWindow)
			select {
			case p := <-primaryCh:
				timer.Stop()
				if p.err == nil {
					return p.data, nil
				}
				return m.data, nil
			case <-timer.C:
				return m.data, nil
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			}
		}
	}
	return nil, errors.New("plugin source fetch failed")
}
