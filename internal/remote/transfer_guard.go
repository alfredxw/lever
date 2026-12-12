package remote

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"lever/internal/workspace"
)

// maxTransferBytes aligns with remoteproto.MaxPeerBody (21 MiB) so single-shot
// Ed25519-signed transfers work uniformly across Hub, Direct LAN, and RouteNode
// without excessive heap allocation.
const maxTransferBytes = 20 << 20

var transferExtraBlockedReadFiles = map[string]bool{
	"shadow":      true,
	"sudoers":     true,
	"credentials": true,
}

func expandHomePath(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("path is required")
	}
	if strings.ContainsRune(raw, '\x00') {
		return "", errors.New("invalid path")
	}
	if raw == "~" || strings.HasPrefix(raw, "~/") || strings.HasPrefix(raw, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return "", errors.New("cannot resolve user home directory")
		}
		if raw == "~" {
			return home, nil
		}
		return filepath.Join(home, raw[2:]), nil
	}
	return filepath.Abs(raw)
}

// resolveDeepestExistingAncestor walks up from p to the deepest existing
// directory or file, evaluates symlinks on it, and rejoins remaining segments
// so intermediate symlinks (e.g. ~/Downloads/link_to_ssh/new/file) cannot escape.
func resolveDeepestExistingAncestor(p string) string {
	cleaned := filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
		return resolved
	}
	var tail []string
	cur := cleaned
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return cleaned
		}
		tail = append([]string{filepath.Base(cur)}, tail...)
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			parts := append([]string{resolved}, tail...)
			return filepath.Join(parts...)
		}
	}
}

func isWithinDir(target, base string) bool {
	if base == "" {
		return false
	}
	cleanBase := resolveDeepestExistingAncestor(base)
	cleanTarget := resolveDeepestExistingAncestor(target)
	rel, err := filepath.Rel(cleanBase, cleanTarget)
	if err != nil {
		return false
	}
	return rel == "." || (!strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != "..")
}

func isSecretFilename(name string) bool {
	return workspace.IsSensitiveCredentialFile(name) ||
		workspace.IsSensitiveEnvFile(name) ||
		transferExtraBlockedReadFiles[strings.ToLower(name)]
}

// ValidateTransferReadPath resolves symlinks and rejects reads of sensitive
// credential directories, key/secret files, or Lever's own data directory.
func ValidateTransferReadPath(rawPath, leverDataDir string) (string, error) {
	abs, err := expandHomePath(rawPath)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	if isWithinDir(resolved, leverDataDir) {
		return "", errors.New("reading Lever internal data directory is forbidden")
	}
	parts := strings.Split(filepath.ToSlash(resolved), "/")
	for _, part := range parts {
		if workspace.IsSensitiveCredentialDir(part) {
			return "", errors.New("reading protected credential directory is forbidden")
		}
	}
	lowerSlash := strings.ToLower(filepath.ToSlash(resolved))
	if strings.HasSuffix(lowerSlash, "/.docker/config.json") ||
		strings.HasPrefix(lowerSlash, "/etc/shadow") ||
		strings.HasPrefix(lowerSlash, "/etc/sudoers") ||
		strings.Contains(lowerSlash, "/library/keychains/") {
		return "", errors.New("reading protected system or credential file is forbidden")
	}
	if isSecretFilename(filepath.Base(resolved)) {
		return "", errors.New("reading secret or private key file is forbidden")
	}
	return resolved, nil
}

// ValidateTransferWritePath resolves destination paths (including deepest
// existing ancestor symlinks) and rejects writes to Lever's dataDir, VCS/IDE
// hook directories (.git, .claude, .cursor, .vscode), shell startup files,
// SSH/cloud credential dirs, and OS persistence locations.
func ValidateTransferWritePath(rawDest, sourceBase, leverDataDir string) (string, error) {
	base := filepath.Base(strings.TrimSpace(sourceBase))
	if base == "" || base == "." || base == "/" || base == ".." {
		base = "transfer"
	}
	var target string
	if strings.TrimSpace(rawDest) == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return "", errors.New("cannot resolve user home directory")
		}
		target = filepath.Join(home, "Downloads", "Lever", base)
	} else {
		var err error
		target, err = expandHomePath(rawDest)
		if err != nil {
			return "", err
		}
		if strings.HasSuffix(rawDest, "/") || strings.HasSuffix(rawDest, `\`) {
			target = filepath.Join(target, base)
		} else if info, statErr := os.Stat(target); statErr == nil && info.IsDir() {
			target = filepath.Join(target, base)
		}
	}

	cleaned := resolveDeepestExistingAncestor(target)
	if isWithinDir(cleaned, leverDataDir) {
		return "", errors.New("writing into Lever internal data directory is forbidden")
	}
	if err := checkForbiddenWriteTarget(cleaned); err != nil {
		return "", err
	}
	return cleaned, nil
}

func checkForbiddenWriteTarget(cleaned string) error {
	lowerSlash := strings.ToLower(filepath.ToSlash(cleaned))
	lowerWithTrailing := lowerSlash + "/"
	for _, blockedSub := range []string{
		"/.ssh/",
		"/.gnupg/",
		"/.aws/",
		"/.kube/",
		"/.azure/",
		"/.gcloud/",
		"/.git/",
		"/.claude/",
		"/.cursor/",
		"/.vscode/",
		"/.lever/",
		"/library/launchagents/",
		"/library/launchdaemons/",
		"/.config/systemd/",
		"/.config/autostart/",
		"/etc/cron",
		"/etc/systemd/",
		"/etc/profile",
		"/etc/sudoers",
	} {
		if strings.Contains(lowerWithTrailing, blockedSub) {
			return errors.New("writing to protected config, VCS, credential, or startup directory is forbidden")
		}
	}
	for _, sysPrefix := range []string{"/system/", "/usr/", "/bin/", "/sbin/", "/etc/"} {
		if strings.HasPrefix(lowerWithTrailing, sysPrefix) {
			return errors.New("writing to system directory is forbidden")
		}
	}
	if workspace.IsSensitiveWriteFile(filepath.Base(cleaned)) {
		return errors.New("writing shell startup or credential config files is forbidden")
	}
	return nil
}
