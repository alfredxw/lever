package terminal

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	persistedHistoryVersion  = 1
	persistedHistoryMaxBytes = 256 << 10
	persistedHistoryMaxAge   = 7 * 24 * time.Hour
)

type persistedHistory struct {
	Version   int    `json:"version"`
	Cwd       string `json:"cwd,omitempty"`
	Cols      int    `json:"cols"`
	Rows      int    `json:"rows"`
	Replay    string `json:"replay"`
	UpdatedAt string `json:"updatedAt"`
}

func historyDir(dataDir string) string {
	if strings.TrimSpace(dataDir) == "" {
		return ""
	}
	return filepath.Join(dataDir, "terminal-history")
}

func historyFilePath(dataDir string, key Key) string {
	dir := historyDir(dataDir)
	if dir == "" || key.Provider != "" || key.Worktree != "" || key.ID == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(key.Agent + "\x00" + key.Conversation + "\x00" + key.ID))
	return filepath.Join(dir, hex.EncodeToString(sum[:16])+".json")
}

func savePersistedHistory(dataDir string, key Key, h persistedHistory) {
	path := historyFilePath(dataDir, key)
	if path == "" || strings.TrimSpace(h.Replay) == "" {
		return
	}
	h.Version = persistedHistoryVersion
	h.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	data, err := json.Marshal(h)
	if err != nil {
		return
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".hist-*.tmp")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
	}
}

func loadPersistedHistory(dataDir string, key Key) (*persistedHistory, bool) {
	path := historyFilePath(dataDir, key)
	if path == "" {
		return nil, false
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 || len(raw) > persistedHistoryMaxBytes*2 {
		return nil, false
	}
	var h persistedHistory
	if err := json.Unmarshal(raw, &h); err != nil || h.Version != persistedHistoryVersion {
		return nil, false
	}
	if strings.TrimSpace(h.Replay) == "" {
		return nil, false
	}
	return &h, true
}

func deletePersistedHistory(dataDir string, key Key) {
	path := historyFilePath(dataDir, key)
	if path == "" {
		return
	}
	_ = os.Remove(path)
}

func prunePersistedHistory(dataDir string) {
	dir := historyDir(dataDir)
	if dir == "" {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-persistedHistoryMaxAge)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, entry.Name()))
		}
	}
}

// resolveRestoredCwd accepts a persisted cwd only when it still exists and lies
// within (or equals) the requested workspace scope root so remote/workspace
// boundaries are never escaped.
func resolveRestoredCwd(scopeCwd, savedCwd string) string {
	savedCwd = strings.TrimSpace(savedCwd)
	if savedCwd == "" || scopeCwd == "" {
		return scopeCwd
	}
	base, err := filepath.EvalSymlinks(scopeCwd)
	if err != nil {
		base = filepath.Clean(scopeCwd)
	}
	target, err := filepath.EvalSymlinks(savedCwd)
	if err != nil {
		return scopeCwd
	}
	info, err := os.Stat(target)
	if err != nil || !info.IsDir() {
		return scopeCwd
	}
	rel, err := filepath.Rel(base, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
		return scopeCwd
	}
	return target
}
