package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"

	"lever/internal/multinode"
	p "lever/internal/remoteproto"
)

// Format only at the native boundary. Routing, retry and receipt handling must
// still see the original error chain and HTTP status.
func (c *core) requestError(err error, peer bool) (message string, connectionLost bool) {
	if err == nil {
		return "unknown error", false
	}
	var he *p.HTTPError
	if errors.As(err, &he) {
		if he.Status == http.StatusServiceUnavailable && he.Message == "target device is offline" {
			return c.tr("远程设备已离线", "Remote device is offline"), false
		}
		return he.Error(), false
	}
	var req *url.Error
	var transport *p.TransportError
	if !peer && errors.As(err, &req) {
		if u, parseErr := url.Parse(req.URL); parseErr == nil {
			peer = peer || u.Hostname() == "relay-peer.invalid" || u.Hostname() == "ssh-peer.invalid" || strings.HasPrefix(u.Path, "/peer/v1/")
		}
	}
	if errors.As(err, &transport) {
		switch transport.Stage {
		case multinode.DisconnectHostOffline:
			return c.tr("远程设备已离线", "Remote device is offline"), false
		case multinode.DisconnectCloudAuthExpired:
			return c.tr("云端登录已过期，请重新登录", "Cloud session expired. Please sign in again."), false
		case multinode.DisconnectCloudUnreachable:
			return c.tr("无法连接 Lever 云服务", "Cannot reach Lever Cloud"), false
		case multinode.DisconnectRelayUnreachable, multinode.DisconnectRelayTimeout:
			peer = true
		}
	}
	if !peer {
		return err.Error(), false
	}
	if errors.Is(err, context.Canceled) {
		return c.tr("请求已取消", "Request canceled"), false
	}
	var ne net.Error
	timeout := errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout())
	truncated := errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
	if transport == nil && !timeout && ne == nil && !truncated && !errors.Is(err, net.ErrClosed) {
		return err.Error(), false
	}
	// Keep the cause for diagnostics, excluding request URLs, queries and IDs.
	cause := err
	for errors.Unwrap(cause) != nil {
		cause = errors.Unwrap(cause)
	}
	slog.Debug("peer request failed", "cause", cause)
	if timeout || (transport != nil && transport.Stage == multinode.DisconnectRelayTimeout) {
		return c.tr("连接远程设备超时，请检查网络", "Remote device timed out. Check your connection."), true
	}
	if transport != nil {
		return c.tr("无法连接中继服务，请检查网络", "Cannot reach the relay. Check your connection."), false
	}
	return c.tr("与远程设备的连接中断", "Connection to the remote device was interrupted"), true
}
