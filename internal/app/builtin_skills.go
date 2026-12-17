package app

import (
	"bytes"
	"embed"
	"os"
	"path/filepath"

	"lever/internal/model"
)

//go:embed builtin_skills/lever-cli/SKILL.md builtin_skills/lever-topics/SKILL.md builtin_skills/lever-evidence/SKILL.md builtin_skills/lever-watch/SKILL.md
var builtinSkillFiles embed.FS

type builtinSkillScope int

const (
	builtinSkillsNone builtinSkillScope = iota
	builtinSkillsChannel
	builtinSkillsFull
)

var (
	builtinSkillNames        = []string{"lever-cli", "lever-topics", "lever-evidence", "lever-watch"}
	channelBuiltinSkillNames = []string{"lever-watch"}
)

func (a *App) ensureBuiltinSkillPaths(scope builtinSkillScope) ([]string, error) {
	var names []string
	switch scope {
	case builtinSkillsFull:
		names = builtinSkillNames
	case builtinSkillsChannel:
		names = channelBuiltinSkillNames
	default:
		return nil, nil
	}
	baseDir := filepath.Join(a.Store.Dir, "tools", "builtin-skills")
	paths := make([]string, 0, len(names))
	for _, name := range names {
		data, err := builtinSkillFiles.ReadFile("builtin_skills/" + name + "/" + model.SkillEntry)
		if err != nil {
			return nil, err
		}
		dir := filepath.Join(baseDir, name)
		dir, err = writeBuiltinSkill(dir, data)
		if err != nil {
			return nil, err
		}
		paths = append(paths, dir)
	}
	return paths, nil
}

func writeBuiltinSkill(dir string, data []byte) (string, error) {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	target := filepath.Join(dir, model.SkillEntry)
	if existing, err := os.ReadFile(target); err != nil || !bytes.Equal(existing, data) {
		tmp, err := os.CreateTemp(dir, ".skill-*")
		if err != nil {
			return "", err
		}
		tmpPath := tmp.Name()
		if err := tmp.Chmod(0644); err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
			return "", err
		}
		if _, err := tmp.Write(data); err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
			return "", err
		}
		if err := tmp.Close(); err != nil {
			_ = os.Remove(tmpPath)
			return "", err
		}
		if err := os.Rename(tmpPath, target); err != nil {
			_ = os.Remove(tmpPath)
			return "", err
		}
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	return dir, nil
}
