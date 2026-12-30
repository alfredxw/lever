//go:build darwin

package workspace

import "golang.org/x/sys/unix"

// isLocalDarwinVolume reports whether dir resides on a local macOS filesystem.
// Git's core.preloadIndex spawns up to 20 threads calling lstat in parallel,
// which contends in the macOS kernel on local APFS/HFS+ volumes while helping
// only on high-latency network mounts.
func isLocalDarwinVolume(dir string) bool {
	if dir == "" {
		return false
	}
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return false
	}
	return st.Flags&unix.MNT_LOCAL != 0
}
