package provider

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lever/internal/model"
)

func TestForkPiBranchedSession(t *testing.T) {
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "pi-source.jsonl")
	lines := []string{
		`{"type":"session","version":3,"id":"src-session","timestamp":"2026-12-10T00:00:00Z","cwd":"/tmp/work"}`,
		`{"type":"message","id":"u1","parentId":null,"timestamp":"2026-12-10T00:00:01Z","message":{"role":"user","content":"turn 1"}}`,
		`{"type":"message","id":"a1","parentId":"u1","timestamp":"2026-12-10T00:00:02Z","message":{"role":"assistant","content":"reply 1"}}`,
		`{"type":"label","id":"lbl1","parentId":"a1","timestamp":"2026-12-10T00:00:03Z","targetId":"a1","label":"good"}`,
		`{"type":"message","id":"u2","parentId":"lbl1","timestamp":"2026-12-10T00:00:04Z","message":{"role":"user","content":"turn 2"}}`,
		`{"type":"message","id":"a2","parentId":"u2","timestamp":"2026-12-10T00:00:05Z","message":{"role":"assistant","content":"reply 2"}}`,
	}
	if err := os.WriteFile(srcPath, []byte(strings.Join(lines, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := piLastEntryID(srcPath); got != "a2" {
		t.Fatalf("piLastEntryID = %q, want a2", got)
	}

	targetDir := filepath.Join(dir, "forked")
	res, err := Fork(context.Background(), ForkInput{
		Provider:           model.Provider{Type: "pi"},
		Scope:              model.Scope{Roots: []model.Root{{ID: "r1", Path: "/tmp/work"}}, PrimaryRootID: "r1"},
		SourceNativeID:     srcPath,
		SourceNativeTurnID: "a1",
		IsTip:              false,
		TargetAssets:       targetDir,
	})
	if err != nil {
		t.Fatalf("Fork(pi mid-history) failed: %v", err)
	}
	if res.NativeID == "" || res.NativeID == srcPath {
		t.Fatalf("unexpected forked Pi path: %+v", res)
	}
	raw, err := os.ReadFile(res.NativeID)
	if err != nil {
		t.Fatal(err)
	}
	outLines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(outLines) != 3 {
		t.Fatalf("expected header + 2 entries (u1, a1), got %d lines:\n%s", len(outLines), string(raw))
	}
	var header map[string]any
	if err := json.Unmarshal([]byte(outLines[0]), &header); err != nil {
		t.Fatal(err)
	}
	if header["type"] != "session" || header["parentSession"] != srcPath || header["id"] == "src-session" {
		t.Fatalf("unexpected forked Pi header: %+v", header)
	}
	if strings.Contains(string(raw), "turn 2") || strings.Contains(string(raw), "lbl1") {
		t.Fatalf("forked Pi session leaked later turn or label: %s", string(raw))
	}

	// Tip fork should strip label entry and re-chain u2.parentId directly to a1.
	tipRes, err := Fork(context.Background(), ForkInput{
		Provider:       model.Provider{Type: "pi"},
		Scope:          model.Scope{Roots: []model.Root{{ID: "r1", Path: "/tmp/work"}}, PrimaryRootID: "r1"},
		SourceNativeID: srcPath,
		IsTip:          true,
		TargetAssets:   targetDir,
	})
	if err != nil {
		t.Fatalf("Fork(pi tip) failed: %v", err)
	}
	tipRaw, err := os.ReadFile(tipRes.NativeID)
	if err != nil {
		t.Fatal(err)
	}
	tipLines := strings.Split(strings.TrimSpace(string(tipRaw)), "\n")
	if len(tipLines) != 5 {
		t.Fatalf("expected header + 4 entries (label stripped), got %d lines:\n%s", len(tipLines), string(tipRaw))
	}
	var u2 map[string]any
	if err := json.Unmarshal([]byte(tipLines[3]), &u2); err != nil {
		t.Fatal(err)
	}
	if u2["id"] != "u2" || u2["parentId"] != "a1" {
		t.Fatalf("expected u2.parentId re-chained to a1 after stripping label, got %+v", u2)
	}
}

func TestNativeForkModeAcrossProviders(t *testing.T) {
	cases := []struct {
		name     string
		provider string
		isTip    bool
		nativeID string
		turnID   string
		want     ForkMode
	}{
		{name: "empty native id", provider: "antigravity", isTip: true, nativeID: "", want: ForkModeNone},
		{name: "antigravity tip async", provider: "antigravity", isTip: true, nativeID: "s1", want: ForkModeAsync},
		{name: "antigravity historical unsupported", provider: "antigravity", isTip: false, nativeID: "s1", turnID: "t1", want: ForkModeNone},
		{name: "acp tip async", provider: "acp", isTip: true, nativeID: "s1", want: ForkModeAsync},
		{name: "acp historical unsupported", provider: "acp", isTip: false, nativeID: "s1", turnID: "t1", want: ForkModeNone},
		{name: "codex historical turn async", provider: "codex", isTip: false, nativeID: "th1", turnID: "t1", want: ForkModeAsync},
		{name: "codex tip without turn async", provider: "codex", isTip: true, nativeID: "th1", want: ForkModeAsync},
		{name: "codex historical without turn unsupported", provider: "codex", isTip: false, nativeID: "th1", want: ForkModeNone},
		{name: "claude tip inline", provider: "claude", isTip: true, nativeID: "c1", want: ForkModeInline},
		{name: "claude historical unsupported", provider: "claude", isTip: false, nativeID: "c1", turnID: "t1", want: ForkModeNone},
		{name: "pi historical inline", provider: "pi", isTip: false, nativeID: "/tmp/p.jsonl", turnID: "a1", want: ForkModeInline},
	}
	for _, tc := range cases {
		if got := NativeForkMode(tc.provider, tc.isTip, tc.nativeID, tc.turnID); got != tc.want {
			t.Errorf("%s: NativeForkMode(%q, tip=%v, native=%q, turn=%q) = %v, want %v",
				tc.name, tc.provider, tc.isTip, tc.nativeID, tc.turnID, got, tc.want)
		}
	}
}
