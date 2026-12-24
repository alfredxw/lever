//go:build (!darwin && !windows && !linux) || ios || android

package secretstore

func newPlatformKEKProvider(_ string) KEKProvider {
	return nil
}
