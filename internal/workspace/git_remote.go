package workspace

import (
	"context"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// RemoteRepoInfo describes a parsed Git remote repository (GitHub or GitLab,
// including self-hosted GitLab hosts with multi-level subgroup paths).
type RemoteRepoInfo struct {
	Provider string // "github" | "gitlab" | ""
	Host     string // normalized lowercase hostname (preserving non-default http/https port)
	Repo     string // normalized path without leading/trailing slash or .git
	Remote   string // e.g. "origin"
	URL      string // raw remote URL
}

var scpStyleRemote = regexp.MustCompile(`^(?:[^@/\s]+@)?([A-Za-z0-9.-]+):(.+)$`)

func classifyForgeHost(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		return ""
	}
	if stripped, _, err := net.SplitHostPort(h); err == nil && stripped != "" {
		h = stripped
	}
	if h == "github.com" || strings.Contains(h, "github") {
		return "github"
	}
	if h == "gitlab.com" || strings.Contains(h, "gitlab") {
		return "gitlab"
	}
	return ""
}

func normalizeURLHost(u *url.URL) string {
	hostname := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if hostname == "" {
		return ""
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	port := strings.TrimSpace(u.Port())
	if (scheme == "http" || scheme == "https") && port != "" {
		if !((scheme == "https" && port == "443") || (scheme == "http" && port == "80")) {
			if strings.Contains(hostname, ":") {
				return "[" + hostname + "]:" + port
			}
			return hostname + ":" + port
		}
	}
	return hostname
}

func normalizeRepoPath(raw string) string {
	p := strings.TrimSpace(raw)
	p = strings.TrimPrefix(p, "/")
	p = strings.TrimSuffix(p, "/")
	p = strings.TrimSuffix(p, ".git")
	p = strings.TrimSuffix(p, "/")
	if p == "" || strings.Contains(p, "..") || !strings.Contains(p, "/") {
		return ""
	}
	return p
}

// ParseRemoteURL parses an HTTPS, SSH, or SCP-style Git remote URL into
// normalized forge metadata.
func ParseRemoteURL(raw string) RemoteRepoInfo {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return RemoteRepoInfo{}
	}
	info := RemoteRepoInfo{URL: trimmed}
	if strings.Contains(trimmed, "://") {
		u, err := url.Parse(trimmed)
		if err != nil || u.Hostname() == "" {
			return RemoteRepoInfo{}
		}
		info.Host = normalizeURLHost(u)
		info.Repo = normalizeRepoPath(u.Path)
	} else if m := scpStyleRemote.FindStringSubmatch(trimmed); len(m) == 3 {
		host := strings.ToLower(strings.TrimSpace(m[1]))
		if len(host) <= 1 && !strings.Contains(host, ".") {
			return RemoteRepoInfo{}
		}
		info.Host = host
		info.Repo = normalizeRepoPath(m[2])
	} else {
		return RemoteRepoInfo{}
	}
	if info.Host == "" || info.Repo == "" {
		return RemoteRepoInfo{}
	}
	info.Provider = classifyForgeHost(info.Host)
	return info
}

var (
	githubPRURLPattern = regexp.MustCompile(`^/([^/]+/[^/]+)/pull(?:s)?/(\d+)(?:/.*)?$`)
	gitlabMRURLPattern = regexp.MustCompile(`^/(.+?)/(?:-/)?merge_requests/(\d+)(?:/.*)?$`)
)

// ParseChangeRequestURL extracts provider ("github" or "gitlab"), host, repo
// path (supporting GitLab subgroups), and PR/MR number from a web URL.
func ParseChangeRequestURL(raw string) (provider, host, repo string, number int, ok bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", "", "", 0, false
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Hostname() == "" {
		return "", "", "", 0, false
	}
	host = normalizeURLHost(u)
	cleanPath := strings.TrimRight(u.Path, "/")
	if m := gitlabMRURLPattern.FindStringSubmatch(cleanPath); len(m) == 3 {
		n, err := strconv.Atoi(m[2])
		repo = normalizeRepoPath(m[1])
		if err == nil && n > 0 && repo != "" {
			return "gitlab", host, repo, n, true
		}
	}
	if m := githubPRURLPattern.FindStringSubmatch(cleanPath); len(m) == 3 {
		n, err := strconv.Atoi(m[2])
		repo = normalizeRepoPath(m[1])
		if err == nil && n > 0 && repo != "" {
			return "github", host, repo, n, true
		}
	}
	return "", "", "", 0, false
}

// GitRemoteRepo inspects the repository containing dir and returns normalized
// metadata for its origin remote (falling back to the first configured remote).
func GitRemoteRepo(ctx context.Context, dir string) (RemoteRepoInfo, error) {
	repoDir, _, err := repository(ctx, dir)
	if err != nil {
		return RemoteRepoInfo{}, err
	}
	remoteName := "origin"
	out, err := gitReadOnly(ctx, repoDir, "remote", "get-url", "--", "origin")
	if err != nil {
		list, listErr := gitReadOnly(ctx, repoDir, "remote")
		if listErr != nil {
			return RemoteRepoInfo{}, err
		}
		first := ""
		for _, line := range strings.Split(strings.TrimSpace(string(list)), "\n") {
			if name := strings.TrimSpace(line); name != "" {
				first = name
				break
			}
		}
		if first == "" {
			return RemoteRepoInfo{}, err
		}
		remoteName = first
		out, err = gitReadOnly(ctx, repoDir, "remote", "get-url", "--", remoteName)
		if err != nil {
			return RemoteRepoInfo{}, err
		}
	}
	info := ParseRemoteURL(string(out))
	info.Remote = remoteName
	return info, nil
}
