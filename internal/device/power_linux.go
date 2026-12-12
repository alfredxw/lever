package device

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

// OnACPower reports whether Linux is currently drawing from AC/external power.
func OnACPower(_ context.Context) (bool, bool) {
	return detectLinuxPowerSupply("/sys/class/power_supply")
}

func detectLinuxPowerSupply(root string) (bool, bool) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return true, false
	}
	sawBattery := false
	sawMains := false
	for _, entry := range entries {
		dir := filepath.Join(root, entry.Name())
		kindRaw, err := os.ReadFile(filepath.Join(dir, "type"))
		if err != nil {
			continue
		}
		kind := strings.TrimSpace(string(kindRaw))
		switch {
		case kind == "Mains" || strings.HasPrefix(kind, "USB"):
			sawMains = true
			if onlineRaw, err := os.ReadFile(filepath.Join(dir, "online")); err == nil && strings.TrimSpace(string(onlineRaw)) == "1" {
				return true, true
			}
		case kind == "Battery":
			sawBattery = true
		}
	}
	if sawBattery || sawMains {
		return false, true
	}
	// Desktop/server/VM without battery entries is effectively AC-powered.
	return true, true
}
