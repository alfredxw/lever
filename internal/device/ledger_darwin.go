//go:build darwin

package device

import (
	"fmt"

	"golang.org/x/sys/unix"
)

const darwinProcZombie = 5 // SZOMB

func currentBootID() string { return "" }

func observeProcess(pid int) (observedProcess, bool) {
	if pid <= 0 {
		return observedProcess{}, false
	}
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || kp == nil || int(kp.Proc.P_pid) != pid {
		return observedProcess{}, false
	}
	return observedProcess{
		pid:    int(kp.Proc.P_pid),
		pgid:   int(kp.Eproc.Pgid),
		start:  fmt.Sprintf("%d.%06d", kp.Proc.P_starttime.Sec, kp.Proc.P_starttime.Usec),
		zombie: kp.Proc.P_stat == darwinProcZombie,
	}, true
}
