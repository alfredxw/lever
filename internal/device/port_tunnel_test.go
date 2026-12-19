package device

import (
	"context"
	"net"
	"testing"
)

func TestProbeVNCPort(t *testing.T) {
	startMock := func(banner string) int {
		t.Helper()
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		go func() {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				_, _ = conn.Write([]byte(banner))
				_ = conn.Close()
			}
		}()
		return ln.Addr().(*net.TCPAddr).Port
	}

	if !ProbeVNCPort(context.Background(), startMock("RFB 003.889\n")) {
		t.Fatal("macOS Screen Sharing was not detected")
	}
	for _, port := range []int{0, startMock("HTTP/1.1 200 OK\r\n"), startMock("RFB")} {
		if ProbeVNCPort(context.Background(), port) {
			t.Errorf("unexpected VNC service on port %d", port)
		}
	}
}
