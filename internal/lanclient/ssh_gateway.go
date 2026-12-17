package lanclient

import (
	"context"
	"errors"
	"net"
	"net/http"
	"time"

	"github.com/coder/websocket"
	p "lever/internal/remoteproto"
)

// OpenSSHStream upgrades an authenticated direct peer connection. The caller
// runs a separate pinned TLS connection to the final host inside this stream.
func (c *Client) OpenSSHStream(ctx context.Context, st p.ClientState, path string) (net.Conn, error) {
	if st.Via != nil {
		return nil, errors.New("nested SSH gateways are not supported")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var stream net.Conn
	err := c.withRoute(ctx, st, st.Membership.Hub.ID, false, func(ctx context.Context, r route) error {
		client, req, err := c.signedLANRequest(ctx, st, r, nil, http.MethodGet, "/peer/v1/"+path, nil, 0)
		if err != nil {
			return err
		}
		ws, res, err := websocket.Dial(ctx, req.URL.String(), &websocket.DialOptions{HTTPClient: client, HTTPHeader: req.Header})
		if err != nil {
			if res != nil {
				return &p.HTTPError{Status: res.StatusCode, Message: http.StatusText(res.StatusCode)}
			}
			return err
		}
		stream = websocket.NetConn(context.Background(), ws, websocket.MessageBinary)
		return nil
	})
	return stream, err
}
