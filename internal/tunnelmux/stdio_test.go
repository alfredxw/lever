package tunnelmux

import (
	"bytes"
	"context"
	"io"
	"testing"
)

func TestStdioHandshakeAndSMUX(t *testing.T) {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()

	serverErr := make(chan error, 1)
	clientDone := make(chan struct{})
	closedClientDone := false
	finishClient := func() {
		if !closedClientDone {
			closedClientDone = true
			close(clientDone)
		}
	}
	defer finishClient()
	go func() {
		// Simulate stray profile output before the readiness banner.
		_, _ = io.WriteString(s2cW, "Welcome to devbox\n")
		if err := WriteStdioHandshake(s2cW, StdioHandshake{
			Version: 1,
			NodeID:  "node-devbox-1",
			Addr:    "127.0.0.1:8091",
		}); err != nil {
			serverErr <- err
			return
		}
		srvConn := NewStdioConn(c2sR, s2cW, "server", func() error {
			_ = c2sR.Close()
			return s2cW.Close()
		})
		sess, err := NewSMUXServer(srvConn)
		if err != nil {
			serverErr <- err
			return
		}
		defer sess.Close()
		stream, err := sess.Accept()
		if err != nil {
			serverErr <- err
			return
		}
		defer stream.Close()
		buf := make([]byte, 64)
		n, err := stream.Read(buf)
		if err != nil {
			serverErr <- err
			return
		}
		_, err = stream.Write(bytes.ToUpper(buf[:n]))
		if err == nil {
			// Wait for the client to drain the response before deferred
			// sess.Close() tears down the underlying io.Pipe.
			<-clientDone
		}
		serverErr <- err
	}()

	br, hs, err := ReadStdioHandshake(s2cR)
	if err != nil {
		t.Fatalf("ReadStdioHandshake: %v", err)
	}
	if hs.NodeID != "node-devbox-1" || hs.Addr != "127.0.0.1:8091" {
		t.Fatalf("unexpected handshake: %+v", hs)
	}
	cliConn := NewStdioConn(br, c2sW, "client", func() error {
		_ = c2sW.Close()
		return s2cR.Close()
	})
	client, err := NewSMUXClient(cliConn)
	if err != nil {
		t.Fatalf("NewSMUXClient: %v", err)
	}
	defer client.Close()

	stream, err := client.OpenStream(context.Background())
	if err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	defer stream.Close()

	if _, err := io.WriteString(stream, "hello devbox"); err != nil {
		t.Fatalf("write: %v", err)
	}
	got := make([]byte, 32)
	n, err := stream.Read(got)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got[:n]) != "HELLO DEVBOX" {
		t.Fatalf("got %q, want %q", string(got[:n]), "HELLO DEVBOX")
	}
	finishClient()
	if err := <-serverErr; err != nil {
		t.Fatalf("server: %v", err)
	}
}
