package app

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"

	"lever/internal/model"
	"lever/internal/provider"
)

// ACP advertises commands by name, without their source paths. Stage selected
// packages under a deterministic session directory so each gets a unique
// command name while keeping AdditionalDirectories stable across follow-up turns.
func (a *App) prepareAntigravitySkillReferences(ctx context.Context, in *provider.Input) error {
	root := filepath.Join(in.Assets, "skill-refs")
	info, statErr := os.Stat(root)
	hasExisting := statErr == nil && info.IsDir()
	if in.Recovery != nil {
		if hasExisting {
			in.Skills.AntigravityRoot = root
		}
		return nil
	}
	skillsParent := filepath.Join(root, ".agents", "skills")
	var createdRoot bool
	var total int64
	commands := map[string]string{}
	defer func() {
		if createdRoot && in.Skills.AntigravityRoot == "" {
			_ = os.RemoveAll(root)
		}
	}()
	for _, ref := range in.References {
		if ref.Kind != "skill" || ref.Path == "" || commands[ref.Path] != "" {
			continue
		}
		// A runtime can also return a standalone manifest outside Lever's known
		// packages. Keep its explicit file reference without copying its siblings.
		skill, err := a.ResolveSkillReference(ctx, SkillReferenceScope{AgentID: in.Session.AgentID, SessionID: in.Session.ID}, ref)
		if errors.Is(err, errSkillUnavailable) {
			continue
		}
		if err != nil {
			return err
		}
		// The native manifest name can differ from its directory or picker label.
		ref.Name = skill.Name
		if err := validateSkillReferences([]model.Reference{ref}, in.Skills.Disabled); err != nil {
			return err
		}
		if err := os.MkdirAll(skillsParent, 0700); err != nil {
			return err
		}
		if !hasExisting {
			createdRoot = true
		}
		name := skill.Name
		if !skillName.MatchString(name) || len(name) > 45 {
			name = "skill"
		}
		name += "-" + hash([2]string{root, skill.Path})[:16]
		stage, err := os.MkdirTemp(skillsParent, ".ref-*")
		if err != nil {
			return err
		}
		size := total
		if err := copySkillPackage(skill.Path, stage, &size); err != nil {
			slog.Warn("failed to stage skill reference; falling back to path reference", "skill", skill.Name, "path", skill.Path, "error", err)
			_ = os.RemoveAll(stage)
			continue
		}
		if !renameAntigravitySkill(stage, name) {
			slog.Warn("failed to rewrite skill frontmatter; falling back to path reference", "skill", skill.Name, "path", skill.Path)
			_ = os.RemoveAll(stage)
			continue
		}
		dir := filepath.Join(skillsParent, name)
		if !dirsContentEqual(stage, dir) {
			if err := os.RemoveAll(dir); err != nil {
				_ = os.RemoveAll(stage)
				return err
			}
			if err := os.Rename(stage, dir); err != nil {
				_ = os.RemoveAll(stage)
				return err
			}
			in.Skills.Changed = true
		} else {
			_ = os.RemoveAll(stage)
		}
		total = size
		commands[ref.Path] = name
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(commands) > 0 || hasExisting {
		// Retain the snapshot root across follow-up turns so native history
		// paths remain valid and the resident ACP directory list stays stable.
		in.Skills.AntigravityRoot = root
	}
	if len(commands) > 0 {
		in.Skills.AntigravitySkills = commands
	}
	return nil
}

func dirsContentEqual(left, right string) bool {
	type fileEntry struct {
		dir  bool
		exec fs.FileMode
		data []byte
	}
	snapshot := func(root string) (map[string]fileEntry, bool) {
		info, err := os.Lstat(root)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return nil, false
		}
		out := map[string]fileEntry{}
		err = fs.WalkDir(os.DirFS(root), ".", func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil || d.Type()&os.ModeSymlink != 0 {
				return errors.New("invalid")
			}
			if d.IsDir() {
				out[path] = fileEntry{dir: true}
				return nil
			}
			fi, err := d.Info()
			if err != nil || !fi.Mode().IsRegular() {
				return errors.New("not regular")
			}
			data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(path)))
			if err != nil {
				return err
			}
			out[path] = fileEntry{exec: fi.Mode() & 0111, data: data}
			return nil
		})
		return out, err == nil
	}
	a, ok := snapshot(left)
	if !ok {
		return false
	}
	b, ok := snapshot(right)
	if !ok || len(a) != len(b) {
		return false
	}
	for path, ea := range a {
		eb, exists := b[path]
		if !exists || ea.dir != eb.dir || ea.exec != eb.exec || !bytes.Equal(ea.data, eb.data) {
			return false
		}
	}
	return true
}

var skillFrontmatter = regexp.MustCompile(`(?ms)\A\x{FEFF}?---[ \t]*\r?\n(.*?)^(?:---|\.\.\.)[ \t]*(?:\r?\n|\z)`)

func renameAntigravitySkill(dir, name string) bool {
	path := filepath.Join(dir, model.SkillEntry)
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	rewritten, ok := rewriteSkillFrontmatterName(data, name)
	if !ok {
		return false
	}
	return os.WriteFile(path, rewritten, 0600) == nil
}
