//go:build !darwin && !linux && !windows

package device

import "context"

func OnACPower(_ context.Context) (bool, bool) {
	return true, false
}
