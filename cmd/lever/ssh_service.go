package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Match the running executable by inode. Home directories may be symlinked,
// and parsing systemd's formatted ExecStart would lose argument boundaries.
func sshService(bin, defaultDir string) (string, string, error) {
	if runtime.GOOS != "linux" {
		return "", defaultDir, nil
	}
	if _, err := exec.LookPath("systemctl"); err != nil {
		return "", defaultDir, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	unit, dir := "", defaultDir
	for _, name := range []string{"lever-node.service", "lever-node-user.service"} {
		out, err := exec.CommandContext(ctx, "systemctl", "--user", "show", "-p", "MainPID", "--value", name).Output()
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		if err != nil {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
		if err != nil {
			return "", "", fmt.Errorf("读取 %s 进程失败: %w", name, err)
		}
		if pid <= 0 {
			continue
		}
		proc := filepath.Join("/proc", strconv.Itoa(pid))
		exe, err := os.Stat(filepath.Join(proc, "exe"))
		if err != nil {
			return "", "", err
		}
		target, err := os.Stat(bin)
		if err != nil || !os.SameFile(exe, target) || unit != "" {
			return "", "", fmt.Errorf("检测到其他 Lever 节点服务 %s，无法安全选择目标", name)
		}
		raw, err := os.ReadFile(filepath.Join(proc, "cmdline"))
		if err != nil {
			return "", "", err
		}
		env, err := os.ReadFile(filepath.Join(proc, "environ"))
		if err != nil {
			return "", "", err
		}
		dir, err = serviceDataDir(raw, env, defaultDir)
		if err != nil {
			return "", "", err
		}
		unit = name
	}
	return unit, dir, nil
}

func serviceDataDir(cmd, env []byte, fallback string) (string, error) {
	args := strings.Split(string(bytes.TrimSuffix(cmd, []byte{0})), "\x00")
	if len(args) < 2 || args[1] != "serve" {
		return "", errors.New("无法识别已有 Lever 服务的启动参数")
	}
	dir := fallback
	for _, entry := range strings.Split(string(env), "\x00") {
		if val, ok := strings.CutPrefix(entry, "XDG_CONFIG_HOME="); ok && val != "" {
			dir = filepath.Join(val, "Lever")
		}
		if val, ok := strings.CutPrefix(entry, "LEVER_DATA_DIR="); ok && val != "" {
			dir = val
			break
		}
	}
	opts, err := parseServeFlags(args[2:], dir, "")
	if err != nil {
		return "", err
	}
	if opts.stdio {
		return "", errors.New("不能将 SSH 桥接进程作为节点服务")
	}
	dir = opts.dir
	if !filepath.IsAbs(dir) || strings.ContainsAny(dir, "\r\n") {
		return "", errors.New("无法确认已有 Lever 服务的数据目录")
	}
	return dir, nil
}
