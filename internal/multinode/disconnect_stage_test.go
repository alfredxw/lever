package multinode

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"testing"

	"lever/internal/cloudclient"
	"lever/internal/relay"
	p "lever/internal/remoteproto"
)

func TestClassifyDisconnectStages(t *testing.T) {
	cases := []struct {
		name string
		err  error
		mode string
		want string
	}{
		{
			name: "explicit transport stage wins",
			err:  &p.TransportError{Stage: DisconnectHostOffline, Message: "target host is offline"},
			mode: AccessModeCloud,
			want: DisconnectHostOffline,
		},
		{
			name: "relay 503 maps to host offline",
			err:  relay.ConnectError{Status: http.StatusServiceUnavailable, Message: "target host is offline"},
			mode: AccessModeCloud,
			want: DisconnectHostOffline,
		},
		{
			name: "cloud 401 maps to cloud auth expired",
			err:  &cloudclient.APIError{Status: http.StatusUnauthorized, Message: "invalid or expired session"},
			mode: AccessModeCloud,
			want: DisconnectCloudAuthExpired,
		},
		{
			name: "cloud 503 maps to cloud unreachable",
			err:  &cloudclient.APIError{Status: http.StatusServiceUnavailable, Message: "service unavailable"},
			mode: AccessModeCloud,
			want: DisconnectCloudUnreachable,
		},
		{
			name: "generic cloud dial error maps to relay unreachable",
			err:  errors.New("dial tcp timeout"),
			mode: AccessModeCloud,
			want: DisconnectRelayUnreachable,
		},
		{
			name: "lan only error maps to lan unreachable",
			err:  errors.New("no route to host"),
			mode: AccessModeLANOnly,
			want: DisconnectLANUnreachable,
		},
		{
			name: "ssh error maps to ssh unreachable",
			err:  errors.New("ssh handshake failed"),
			mode: AccessModeSSH,
			want: DisconnectSSHUnreachable,
		},
		{
			name: "revoked peer error maps to revoked",
			err:  &p.HTTPError{Status: http.StatusUnauthorized, Message: "revoked", Revoked: true},
			mode: AccessModeCloud,
			want: DisconnectRevoked,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, _ := classifyDisconnect(tc.err, tc.mode)
			if got != tc.want {
				t.Fatalf("classifyDisconnect(%v, %q) = %q, want %q", tc.err, tc.mode, got, tc.want)
			}
		})
	}
}

func TestRelayDisconnectDiagnostic(t *testing.T) {
	for _, tc := range []struct {
		cause         error
		stage, reason string
	}{
		{context.DeadlineExceeded, DisconnectRelayTimeout, ""},
		{errors.New("EOF"), DisconnectRelayUnreachable, "EOF"},
		{&p.TransportError{Stage: DisconnectCloudUnreachable, Message: "ticket timeout", Err: context.DeadlineExceeded}, DisconnectCloudUnreachable, "ticket timeout"},
	} {
		err := &url.Error{Op: "Get", URL: "https://relay-peer.invalid/host", Err: tc.cause}
		stage, reason := classifyDisconnect(err, AccessModeCloud)
		if stage != tc.stage || reason != tc.reason {
			t.Errorf("got %q %q, want %q %q", stage, reason, tc.stage, tc.reason)
		}
	}
}
