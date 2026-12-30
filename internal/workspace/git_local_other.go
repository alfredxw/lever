//go:build !darwin

package workspace

func isLocalDarwinVolume(string) bool {
	return false
}
