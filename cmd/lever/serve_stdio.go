package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"syscall"
	"time"

	"lever/internal/device"
	"lever/internal/host"
	"lever/internal/remote"
	"lever/internal/remoteproto"
	"lever/internal/tunnelmux"
)

func runVersion(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("version", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "emit version metadata as JSON")
	short := fs.Bool("short", false, "print only the version string")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ver := strings.TrimSpace(host.DesktopVersion)
	commit := ""
	if info, ok := debug.ReadBuildInfo(); ok {
		if ver == "" && info.Main.Version != "" && info.Main.Version != "(devel)" {
			ver = info.Main.Version
		}
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" && len(s.Value) >= 7 {
				commit = s.Value[:7]
				break
			}
		}
	}
	if ver == "" {
		if commit != "" {
			ver = "dev-" + commit
		} else {
			ver = "dev"
		}
	}
	if *asJSON {
		return json.NewEncoder(out).Encode(map[string]string{
			"version":         ver,
			"sshIngress":      remoteproto.FeatureSSHIngress,
			"nativeBootstrap": remoteproto.FeatureNativeBootstrap,
			"commit":          commit,
			"os":              runtime.GOOS,
			"arch":            runtime.GOARCH,
		})
	}
	if *short {
		_, err := fmt.Fprintln(out, ver)
		return err
	}
	_, err := fmt.Fprintf(out, "lever %s (%s/%s)\n", ver, runtime.GOOS, runtime.GOARCH)
	return err
}

func dialPeerAddrAlive(addr string) bool {
	if strings.TrimSpace(addr) == "" {
		return false
	}
	conn, err := net.DialTimeout("tcp", addr, 500*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// ensureResidentNode guarantees a resident `lever serve` daemon is listening
// for dataDir and returns its PeerAddrRecord. If none is reachable, it spawns
// a detached resident daemon so active Agents survive SSH disconnects.
func ensureResidentNode(ctx context.Context, dir, bind string) (remote.PeerAddrRecord, error) {
	if rec, err := remote.ReadPeerAddr(dir); err == nil && rec.NodeID != "" && dialPeerAddrAlive(rec.LocalAddr) {
		return rec, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return remote.PeerAddrRecord{}, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return remote.PeerAddrRecord{}, err
	}
	logFile, err := os.OpenFile(filepath.Join(dir, "node.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return remote.PeerAddrRecord{}, err
	}
	cmd := exec.Command(exe, "serve", "--data-dir", dir, "--listen", bind, "--json")
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Stdin = nil
	device.Detach(cmd)
	startErr := cmd.Start()
	_ = logFile.Close()
	if startErr != nil {
		return remote.PeerAddrRecord{}, fmt.Errorf("start resident lever node: %w", startErr)
	}
	_ = cmd.Process.Release()

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if rec, err := remote.ReadPeerAddr(dir); err == nil && rec.NodeID != "" && dialPeerAddrAlive(rec.LocalAddr) {
			return rec, nil
		}
		select {
		case <-ctx.Done():
			return remote.PeerAddrRecord{}, ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
	return remote.PeerAddrRecord{}, errors.New("timed out waiting for resident lever node to start; check node.log")
}

// ensureDaemonMode guarantees the resident `lever serve` daemon is running
// for dir, emits one JSON status line (including its current LAN addresses),
// and exits immediately. Used by Wake-on-SSH so SSH never stays open.
func ensureDaemonMode(dir, bind string, out io.Writer) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	rec, err := ensureResidentNode(ctx, dir, bind)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(map[string]any{
		"version":   1,
		"ready":     true,
		"nodeId":    rec.NodeID,
		"localAddr": rec.LocalAddr,
		"advertise": rec.Advertise,
		"lanAddrs":  rec.LANAddrs,
		"pid":       rec.PID,
	})
}

// serveNodeStdio bridges an SSH stdio pipe via SMUX to the co-located resident
// `lever serve` TLS listener. Closing SSH exits only this bridge while the
// resident node and all running Agents continue undisturbed.
func serveNodeStdio(dir, bind string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	rec, err := ensureResidentNode(ctx, dir, bind)
	if err != nil {
		return err
	}
	if err := tunnelmux.WriteStdioHandshake(os.Stdout, tunnelmux.StdioHandshake{
		Version: 1,
		NodeID:  rec.NodeID,
		Addr:    rec.LocalAddr,
	}); err != nil {
		return err
	}
	conn := tunnelmux.NewStdioConn(os.Stdin, os.Stdout, "stdio-server", func() error {
		_ = os.Stdin.Close()
		return nil
	})
	sess, err := tunnelmux.NewSMUXServer(conn)
	if err != nil {
		return err
	}
	defer sess.Close()
	go func() {
		<-ctx.Done()
		_ = sess.Close()
	}()

	var wg sync.WaitGroup
	for {
		stream, err := sess.Accept()
		if err != nil {
			wg.Wait()
			if ctx.Err() != nil || errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return nil
		}
		wg.Add(1)
		go func(s net.Conn) {
			defer wg.Done()
			defer s.Close()
			target := rec.LocalAddr
			if fresh, rerr := remote.ReadPeerAddr(dir); rerr == nil && fresh.LocalAddr != "" {
				target = fresh.LocalAddr
			}
			upstream, derr := net.DialTimeout("tcp", target, 5*time.Second)
			if derr != nil {
				return
			}
			defer upstream.Close()
			done := make(chan struct{}, 2)
			go func() {
				_, _ = io.Copy(upstream, s)
				if tc, ok := upstream.(*net.TCPConn); ok {
					_ = tc.CloseWrite()
				}
				done <- struct{}{}
			}()
			go func() {
				_, _ = io.Copy(s, upstream)
				_ = s.Close()
				done <- struct{}{}
			}()
			<-done
			_ = upstream.Close()
			_ = s.Close()
			<-done
		}(stream)
	}
}
