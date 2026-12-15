package cli

import "testing"

func TestParseNotificationActionSpec(t *testing.T) {
	tests := []struct {
		raw       string
		wantLabel string
		wantReply string
		wantStyle string
		wantErr   bool
	}{
		{
			raw:       "primary:代发回复=按草稿发给李昊",
			wantLabel: "代发回复",
			wantReply: "按草稿发给李昊",
			wantStyle: "primary",
		},
		{
			raw:       "danger:立即回滚",
			wantLabel: "立即回滚",
			wantReply: "",
			wantStyle: "danger",
		},
		{
			raw:       "subtle:暂不回复=跳过不再提醒",
			wantLabel: "暂不回复",
			wantReply: "跳过不再提醒",
			wantStyle: "subtle",
		},
		{
			raw:       "确认:3点可以=下午三点可以灰度",
			wantLabel: "确认:3点可以",
			wantReply: "下午三点可以灰度",
			wantStyle: "",
		},
		{
			raw:     "primary:",
			wantErr: true,
		},
		{
			raw:     "   ",
			wantErr: true,
		},
	}

	for _, tc := range tests {
		got, err := parseNotificationActionSpec(tc.raw)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("parseNotificationActionSpec(%q): expected error, got %+v", tc.raw, got)
			}
			continue
		}
		if err != nil {
			t.Fatalf("parseNotificationActionSpec(%q): unexpected error: %v", tc.raw, err)
		}
		if got.Label != tc.wantLabel || got.Reply != tc.wantReply || got.Style != tc.wantStyle {
			t.Fatalf("parseNotificationActionSpec(%q) = %+v, want label=%q reply=%q style=%q",
				tc.raw, got, tc.wantLabel, tc.wantReply, tc.wantStyle)
		}
	}
}
