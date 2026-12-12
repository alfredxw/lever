package device

import (
	"context"
	"unsafe"
)

var getSystemPowerStatus = powerKernel.NewProc("GetSystemPowerStatus")

type systemPowerStatus struct {
	ACLineStatus        byte
	BatteryFlag         byte
	BatteryLifePercent  byte
	SystemStatusFlag    byte
	BatteryLifeTime     uint32
	BatteryFullLifeTime uint32
}

// OnACPower reports whether Windows is currently drawing from AC power.
func OnACPower(_ context.Context) (bool, bool) {
	var st systemPowerStatus
	ok, _, _ := getSystemPowerStatus.Call(uintptr(unsafe.Pointer(&st)))
	if ok == 0 {
		return true, false
	}
	switch st.ACLineStatus {
	case 1:
		return true, true
	case 0:
		return false, true
	default:
		return true, false
	}
}
