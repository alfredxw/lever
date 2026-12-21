package plugin

import "lever/internal/device"

// SanitizeEnv strips Lever control-plane and execution-capability variables
// before launching an external plugin subprocess while keeping ordinary user
// toolchains and environment intact.
func SanitizeEnv(env []string) []string {
	return device.StripControlPlaneEnv(env)
}
