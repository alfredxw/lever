//go:build !windows

package secretstore

import "os"

// HardenFile restricts path to owner read/write (0600) on Unix platforms.
func HardenFile(path string) error {
	return os.Chmod(path, 0o600)
}

// HardenDir restricts path to owner read/write/traverse (0700) on Unix platforms.
func HardenDir(path string) error {
	return os.Chmod(path, 0o700)
}
