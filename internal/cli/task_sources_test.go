package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestResolveTaskSourcePlugin(t *testing.T) {
	cases := []struct {
		plugin, contrib         string
		wantPlugin, wantContrib string
	}{
		{"github", "", "lever.github", "github"},
		{"lever.github", "", "lever.github", "github"},
		{"", "github", "lever.github", "github"},
		{"lark-todos", "", "lever.lark-todos", "lark-todos"},
		{"lever.lark-todos", "", "lever.lark-todos", "lark-todos"},
		{"", "lark-todos", "lever.lark-todos", "lark-todos"},
		{"custom.plugin/meego", "", "custom.plugin", "meego"},
		{"custom.plugin", "meego", "custom.plugin", "meego"},
	}
	for _, tc := range cases {
		gotPlugin, gotContrib := resolveTaskSourcePlugin(tc.plugin, tc.contrib)
		if gotPlugin != tc.wantPlugin || gotContrib != tc.wantContrib {
			t.Errorf("resolveTaskSourcePlugin(%q, %q) = (%q, %q), want (%q, %q)",
				tc.plugin, tc.contrib, gotPlugin, gotContrib, tc.wantPlugin, tc.wantContrib)
		}
	}
}

func TestTaskSourcesCLIValidation(t *testing.T) {
	cases := []struct {
		args    []string
		wantErr string
	}{
		{[]string{"task-sources", "get"}, "--id is required"},
		{[]string{"task-sources", "create"}, "--plugin and --contribution are required"},
		{[]string{"task-sources", "create", "--json", "{}", "--plugin", "github"}, "cannot be combined"},
		{[]string{"task-sources", "update"}, "--id is required"},
		{[]string{"task-sources", "update", "--id", "s1"}, "specify at least one update flag"},
		{[]string{"task-sources", "update", "--id", "s1", "--json", "{}", "--enabled=false"}, "cannot be combined"},
		{[]string{"task-sources", "enable"}, "--id is required"},
		{[]string{"task-sources", "disable"}, "--id is required"},
		{[]string{"task-sources", "sync"}, "--id is required"},
		{[]string{"task-sources", "delete"}, "--id is required"},
		{[]string{"task-sources", "inspect"}, "specify --id or both --plugin and --contribution"},
		{[]string{"task-sources", "preview"}, "specify --id or both --plugin and --contribution"},
		{[]string{"sources", "unknown"}, "unknown sources command"},
	}
	for _, tc := range cases {
		var out, errOut bytes.Buffer
		handled, err := RunWithInput(tc.args, "", strings.NewReader(""), &out, &errOut)
		if !handled {
			t.Fatalf("expected %v to be handled", tc.args)
		}
		if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("RunWithInput(%v) err = %v, want substring %q", tc.args, err, tc.wantErr)
		}
	}

	var out, errOut bytes.Buffer
	handled, err := RunWithInput([]string{"task-sources", "--help"}, "", strings.NewReader(""), &out, &errOut)
	if !handled || err != nil || !strings.Contains(out.String(), "lever task-sources create") {
		t.Fatalf("unexpected help output: handled=%v err=%v out=%q", handled, err, out.String())
	}
}
