//go:build !darwin || ios || !cgo

package workspace

func defaultNewOSWatchBackend(initialPaths []string) (osWatchBackend, error) {
	return newFSNotifyBackend(initialPaths)
}
