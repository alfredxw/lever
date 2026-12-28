//go:build linux

package device

import (
	"bytes"
	"os"
	"strconv"
	"strings"
)

func currentBootID() string {
	raw, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func observeProcess(pid int) (observedProcess, bool) {
	if pid <= 0 {
		return observedProcess{}, false
	}
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return observedProcess{}, false
	}
	end := bytes.LastIndexByte(stat, ')')
	if end < 0 {
		return observedProcess{}, false
	}
	// Fields after comm: [0]state [1]ppid [2]pgrp ... [19]starttime (field 22).
	fields := bytes.Fields(stat[end+1:])
	if len(fields) < 20 {
		return observedProcess{}, false
	}
	pgid, err := strconv.Atoi(string(fields[2]))
	if err != nil {
		return observedProcess{}, false
	}
	return observedProcess{
		pid:    pid,
		pgid:   pgid,
		start:  string(fields[19]),
		zombie: len(fields[0]) > 0 && fields[0][0] == 'Z',
	}, true
}
