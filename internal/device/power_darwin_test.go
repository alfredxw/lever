//go:build darwin

package device

import "testing"

func TestParseDarwinPowerSource(t *testing.T) {
	cases := []struct {
		name      string
		raw       string
		wantAC    bool
		wantKnown bool
	}{
		{
			name:      "plugged in",
			raw:       "Now drawing from 'AC Power'\n -InternalBattery-0 (id=1)\t100%; charged; 0:00 remaining\n",
			wantAC:    true,
			wantKnown: true,
		},
		{
			name:      "on battery",
			raw:       "Now drawing from 'Battery Power'\n -InternalBattery-0 (id=1)\t82%; discharging; 5:10 remaining\n",
			wantAC:    false,
			wantKnown: true,
		},
		{
			name:      "unknown output",
			raw:       "",
			wantAC:    true,
			wantKnown: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ac, known := parseDarwinPowerSource(tc.raw)
			if ac != tc.wantAC || known != tc.wantKnown {
				t.Fatalf("parseDarwinPowerSource(%q) = (%v, %v), want (%v, %v)", tc.raw, ac, known, tc.wantAC, tc.wantKnown)
			}
		})
	}
}
