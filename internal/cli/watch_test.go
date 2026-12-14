package cli

import "testing"

func TestParseWatchDeliver(t *testing.T) {
	cases := []struct {
		raw     string
		deliver bool
		set     bool
		wantErr bool
	}{
		{raw: "", deliver: false, set: false},
		{raw: "local", deliver: false, set: true},
		{raw: "lever", deliver: false, set: true},
		{raw: "channel", deliver: true, set: true},
		{raw: " CHANNEL ", deliver: true, set: true},
		{raw: "bogus", wantErr: true},
	}
	for _, tc := range cases {
		deliver, set, err := parseWatchDeliver(tc.raw)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("parseWatchDeliver(%q) = (%v, %v, nil), want error", tc.raw, deliver, set)
			}
			continue
		}
		if err != nil || deliver != tc.deliver || set != tc.set {
			t.Fatalf("parseWatchDeliver(%q) = (%v, %v, %v), want (%v, %v, nil)", tc.raw, deliver, set, err, tc.deliver, tc.set)
		}
	}
}
