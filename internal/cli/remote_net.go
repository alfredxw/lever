package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/coder/websocket"
	"lever/internal/device"
	"lever/internal/model"
)

func dialRemoteWS(ctx context.Context, dir, path string, subprotocols ...string) (*websocket.Conn, error) {
	token := strings.TrimSpace(os.Getenv(executionTokenEnv))
	if agentBase := strings.TrimSpace(os.Getenv(agentURLEnv)); agentBase != "" {
		if token == "" {
			return nil, errors.New("Lever: LEVER_EXECUTION_TOKEN is required when LEVER_AGENT_URL is set")
		}
		resolved, err := agentEndpointURL(agentBase, path)
		if err != nil {
			return nil, err
		}
		wsURL := "ws" + strings.TrimPrefix(resolved, "http")
		header := http.Header{"Authorization": []string{"Bearer " + token}}
		ws, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
			HTTPHeader:   header,
			Subprotocols: subprotocols,
		})
		return ws, err
	}
	client := ipcClient(dir, 0)
	opts := &websocket.DialOptions{
		HTTPClient:   &client,
		Subprotocols: subprotocols,
	}
	if token != "" {
		opts.HTTPHeader = http.Header{"Authorization": []string{"Bearer " + token}}
	}
	ws, _, err := websocket.Dial(ctx, "ws://lever"+path, opts)
	return ws, err
}

func runRemoteExpose(args []string, dir string, out, errOut io.Writer) error {
	token := strings.TrimSpace(os.Getenv(executionTokenEnv))
	fs := flag.NewFlagSet("remote expose", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.StringVar(&dir, "data-dir", dir, "Host data directory")
	clearAll := fs.Bool("clear", false, "clear all explicitly exposed ports")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if !*clearAll && fs.NArg() == 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var cfg model.ExposedPortsConfig
		if err := requestDecode(ctx, dir, "GET", "/remote/exposed-ports", token, nil, nil, 10*time.Second, &cfg); err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(cfg)
	}
	var ports []int
	if !*clearAll {
		for _, raw := range fs.Args() {
			for _, part := range strings.Split(raw, ",") {
				part = strings.TrimSpace(part)
				if part == "" {
					continue
				}
				p, err := strconv.Atoi(part)
				if err != nil || p < 1 || p > 65535 {
					return fmt.Errorf("invalid port %q", part)
				}
				ports = append(ports, p)
			}
		}
	}
	ctx := context.Background()
	var cancel context.CancelFunc
	if token == "" {
		ctx, cancel = context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
	}
	var saved model.ExposedPortsConfig
	if err := requestDecode(ctx, dir, "PUT", "/remote/exposed-ports", token, nil, model.ExposedPortsConfig{Ports: ports}, 10*time.Second, &saved); err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(saved)
}

func parseNodePortTarget(raw string, defaultPort int) (string, int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", 0, errors.New("node target required")
	}
	if idx := strings.LastIndexByte(raw, ':'); idx > 0 {
		p, err := strconv.Atoi(raw[idx+1:])
		if err != nil || p < 1 || p > 65535 {
			return "", 0, fmt.Errorf("invalid port in %q", raw)
		}
		return raw[:idx], p, nil
	}
	if defaultPort > 0 {
		return raw, defaultPort, nil
	}
	return "", 0, fmt.Errorf("expected NODE:PORT, got %q", raw)
}

func resolveRemoteNodeID(ctx context.Context, dir, query string) (string, error) {
	if query == "local" {
		return "local", nil
	}
	var nodes []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	token := strings.TrimSpace(os.Getenv(executionTokenEnv))
	if err := requestDecode(ctx, dir, "GET", "/nodes", token, nil, nil, 10*time.Second, &nodes); err != nil {
		return query, nil
	}
	for _, n := range nodes {
		if n.ID == query || strings.EqualFold(n.Name, query) {
			return n.ID, nil
		}
	}
	return query, nil
}

func runRemoteForward(args []string, dir string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("remote forward", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.StringVar(&dir, "data-dir", dir, "Host data directory")
	listenAddr := fs.String("listen", "", "local loopback bind address (default 127.0.0.1:<remote-port>)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: lever remote forward NODE:PORT [--listen 127.0.0.1:LOCAL_PORT]")
	}
	nodeQuery, remotePort, err := parseNodePortTarget(fs.Arg(0), 0)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	nodeID, err := resolveRemoteNodeID(ctx, dir, nodeQuery)
	if err != nil {
		return err
	}
	bind := strings.TrimSpace(*listenAddr)
	if bind == "" {
		bind = fmt.Sprintf("127.0.0.1:%d", remotePort)
	}
	host, _, err := net.SplitHostPort(bind)
	if err != nil {
		return fmt.Errorf("invalid --listen address %q: %w", bind, err)
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return errors.New("--listen must bind to a loopback address (127.0.0.1 or ::1)")
	}
	ln, err := net.Listen("tcp", bind)
	if err != nil {
		return err
	}
	defer ln.Close()
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()

	fmt.Fprintf(out, "Forwarding %s -> %s:loopback:%d (Ctrl+C to stop)\n", ln.Addr().String(), nodeID, remotePort)
	wsPath := fmt.Sprintf("/nodes/%s/ports/%d/connect", url.PathEscape(nodeID), remotePort)
	mux := device.NewPortMuxClient(ctx, func(dialCtx context.Context, subprotocols []string) (*websocket.Conn, error) {
		return dialRemoteWS(dialCtx, dir, wsPath, subprotocols...)
	})
	defer mux.Close()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		go func(c net.Conn) {
			defer c.Close()
			stream, err := mux.OpenStream(ctx)
			if err != nil {
				fmt.Fprintf(errOut, "tunnel dial failed: %v\n", err)
				return
			}
			defer stream.Close()
			device.RelayBidirectionalConn(ctx, c, stream)
		}(conn)
	}
}

func runRemoteSSHProxy(args []string, dir string, in io.Reader, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("remote ssh-proxy", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.StringVar(&dir, "data-dir", dir, "Host data directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 1 || fs.NArg() > 2 {
		return errors.New("usage: lever remote ssh-proxy NODE [PORT]")
	}
	defaultPort := 22
	if fs.NArg() == 2 {
		p, err := strconv.Atoi(fs.Arg(1))
		if err != nil || p < 1 || p > 65535 {
			return fmt.Errorf("invalid port %q", fs.Arg(1))
		}
		defaultPort = p
	}
	nodeQuery, remotePort, err := parseNodePortTarget(fs.Arg(0), defaultPort)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	nodeID, err := resolveRemoteNodeID(ctx, dir, nodeQuery)
	if err != nil {
		return err
	}
	wsPath := fmt.Sprintf("/nodes/%s/ports/%d/connect", url.PathEscape(nodeID), remotePort)
	ws, err := dialRemoteWS(ctx, dir, wsPath, device.PortTunnelSubprotocolBinary)
	if err != nil {
		return fmt.Errorf("connect to %s:%d: %w", nodeID, remotePort, err)
	}
	defer ws.CloseNow()
	relayRWToWS(ctx, in, out, ws)
	return nil
}

func relayRWToWS(ctx context.Context, r io.Reader, w io.Writer, ws *websocket.Conn) {
	ws.SetReadLimit(16 << 20)
	cCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	wsDone := make(chan struct{})
	inErr := make(chan error, 1)

	go func() {
		buf := make([]byte, 32*1024)
		for {
			n, err := r.Read(buf)
			if n > 0 {
				if wErr := ws.Write(cCtx, websocket.MessageBinary, buf[:n]); wErr != nil {
					inErr <- wErr
					return
				}
			}
			if err != nil {
				if !errors.Is(err, io.EOF) {
					inErr <- err
				}
				return
			}
		}
	}()

	go func() {
		defer close(wsDone)
		for {
			_, data, err := ws.Read(cCtx)
			if err != nil {
				return
			}
			if len(data) > 0 {
				if _, wErr := w.Write(data); wErr != nil {
					return
				}
			}
		}
	}()

	select {
	case <-cCtx.Done():
	case <-wsDone:
	case <-inErr:
	}
}

func splitRemoteSpec(spec string) (node, path string) {
	spec = strings.TrimSpace(spec)
	if idx := strings.IndexByte(spec, ':'); idx > 0 {
		prefix := spec[:idx]
		// Avoid misinterpreting Windows drive letters like C:\foo as node names.
		if len(prefix) > 1 && !strings.ContainsAny(prefix, `/\`) {
			return prefix, spec[idx+1:]
		}
	}
	return "", spec
}

func runRemoteCP(args []string, dir string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("remote cp", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.StringVar(&dir, "data-dir", dir, "Host data directory")
	overwrite := fs.Bool("overwrite", false, "replace existing file or directory at destination")
	if err := fs.Parse(reorderFlagsFirst(args, fs, map[string]bool{"overwrite": true})); err != nil {
		return err
	}
	if fs.NArg() < 1 || fs.NArg() > 2 {
		return errors.New("usage: lever remote cp [NODE:]SRC [NODE:][DST] [--overwrite]")
	}
	srcNode, srcPath := splitRemoteSpec(fs.Arg(0))
	dstNode, dstPath := "", ""
	if fs.NArg() == 2 {
		dstNode, dstPath = splitRemoteSpec(fs.Arg(1))
	}
	token := strings.TrimSpace(os.Getenv(executionTokenEnv))
	ctx := context.Background()
	var cancel context.CancelFunc
	if token == "" {
		ctx, cancel = context.WithTimeout(ctx, 10*time.Minute)
		defer cancel()
	}
	var res model.FileTransferResult
	if err := requestDecode(ctx, dir, "POST", "/remote/transfer", token, nil, model.FileTransferRequest{
		SourceNode: srcNode,
		SourcePath: srcPath,
		DestNode:   dstNode,
		DestPath:   dstPath,
		Overwrite:  *overwrite,
	}, 10*time.Minute, &res); err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(res)
}
