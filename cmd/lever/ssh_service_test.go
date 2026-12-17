package main

import "testing"

func TestServiceDataDir(t *testing.T) {
	const env = "LEVER_DATA_DIR=/env\x00XDG_CONFIG_HOME=/other\x00"
	for _, tc := range []struct{ cmd, env, want string }{
		{"serve\x00--data-dir\x00/data/old node\x00--listen\x000.0.0.0:8091\x00--advertise\x00host:8091\x00--json", env, "/data/old node"},
		{"serve\x00--data-dir=/custom", env, "/custom"},
		{"serve", env, "/env"},
		{"serve", "XDG_CONFIG_HOME=/config", "/config/Lever"},
		{"serve", "", "/default"},
		{"serve\x00--stdio", "", ""},
		{"serve\x00--data-dir=relative", "", ""},
		{"remote\x00bootstrap", "", ""},
	} {
		got, err := serviceDataDir([]byte("lever\x00"+tc.cmd+"\x00"), []byte(tc.env), "/default")
		if got != tc.want || (err != nil) != (tc.want == "") {
			t.Errorf("%q: got %q, %v; want %q", tc.cmd, got, err, tc.want)
		}
	}
}
