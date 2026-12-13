//go:build !darwin && !windows

package app

import "time"

func isHostInactive(time.Duration) bool {
	return false
}
