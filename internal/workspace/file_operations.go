package workspace

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"lever/internal/model"
)

// ChangeEntry coordinates with editor saves and confines all operations to the
// selected scope. Destinations must be new entries; copying never merges trees.
func ChangeEntry(root, path, operation, destination string) (model.FileEntry, error) {
	return ChangeEntryContext(context.Background(), root, path, operation, destination)
}

func ChangeEntryContext(ctx context.Context, root, path, operation, destination string) (model.FileEntry, error) {
	m, err := beginMutation(ctx, root, path, operation, destination, false)
	if err != nil {
		return model.FileEntry{}, err
	}
	defer m.release()
	r, err := os.OpenRoot(m.root)
	if err != nil {
		return model.FileEntry{}, err
	}
	defer r.Close()
	info, err := r.Lstat(path)
	if err != nil {
		return model.FileEntry{}, err
	}
	if operation == "delete" {
		return model.FileEntry{}, r.RemoveAll(path)
	}
	if operation == "duplicate" {
		parent, err := r.OpenRoot(filepath.Dir(path))
		if err != nil {
			return model.FileEntry{}, err
		}
		destination, err = m.duplicateName(parent, path, info.IsDir())
		parent.Close()
		if err != nil {
			return model.FileEntry{}, err
		}
	} else if operation != "copy" && operation != "move" {
		return model.FileEntry{}, fmt.Errorf("%w: unknown file operation", ErrInvalidFile)
	}
	if destination == path || (info.IsDir() && strings.HasPrefix(destination, path+"/")) {
		return model.FileEntry{}, fmt.Errorf("%w: destination is inside the source", ErrInvalidFile)
	}
	// Resolve the parent within the root to also catch aliases into the source.
	parent, err := filepath.EvalSymlinks(filepath.Join(m.root, filepath.Dir(destination)))
	if err != nil {
		return model.FileEntry{}, err
	}
	if !Contains(m.root, parent) {
		return model.FileEntry{}, fmt.Errorf("%w: invalid destination directory", ErrInvalidFile)
	}
	if info.IsDir() {
		source, err := filepath.EvalSymlinks(filepath.Join(m.root, path))
		if err != nil {
			return model.FileEntry{}, err
		}
		if strings.HasPrefix(claimPath(parent, "."), claimPath(source, ".")) {
			return model.FileEntry{}, fmt.Errorf("%w: destination is inside the source", ErrInvalidFile)
		}
	}
	if _, err := r.Lstat(destination); !os.IsNotExist(err) {
		if err == nil {
			err = os.ErrExist
		}
		return model.FileEntry{}, err
	}
	if operation == "move" {
		err = renameEntry(r, path, destination)
	} else {
		err = copyEntry(r, path, destination)
	}
	if err != nil {
		return model.FileEntry{}, err
	}
	return model.FileEntry{Name: filepath.Base(destination), Path: destination, Directory: info.IsDir(), Size: info.Size()}, nil
}

// Preserve hidden entries, binary data, permissions and symlinks. Never follow
// symlinks while recursively copying, and remove only our own partial result.
func copyEntry(root *os.Root, source, destination string) (err error) {
	info, err := root.Lstat(source)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := root.Readlink(source)
		if err != nil {
			return err
		}
		return root.Symlink(target, destination)
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		return fmt.Errorf("%w: only files and directories can be copied", ErrInvalidFile)
	}
	src, err := root.Open(source)
	if err != nil {
		return err
	}
	defer src.Close()
	if info.IsDir() {
		if err = root.Mkdir(destination, info.Mode().Perm()|0700); err != nil {
			return err
		}
	} else {
		dst, openErr := root.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
		if openErr != nil {
			return openErr
		}
		_, err = io.Copy(dst, src)
		closeErr := dst.Close()
		if err == nil {
			err = closeErr
		}
		if err != nil {
			_ = root.Remove(destination)
		}
		return err
	}
	defer func() {
		if err != nil {
			_ = root.RemoveAll(destination)
		}
	}()
	entries, err := src.ReadDir(-1)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err = copyEntry(root, filepath.Join(source, entry.Name()), filepath.Join(destination, entry.Name())); err != nil {
			return err
		}
	}
	return root.Chmod(destination, info.Mode().Perm())
}
