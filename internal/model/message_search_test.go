package model

import (
	"slices"
	"testing"
)

func TestSortMessageMatchesNewestFirst(t *testing.T) {
	matches := []MessageMatch{
		{RunID: "no-time-1"},
		{RunID: "old-local", CreatedAt: "2026-12-01T10:00:00Z"},
		{RunID: "same-sec-whole", CreatedAt: "2026-12-21T12:00:00Z"},
		{RunID: "same-sec-frac", CreatedAt: "2026-12-21T12:00:00.25Z"},
		{RunID: "newest-remote", NodeID: "node-a", CreatedAt: "2026-12-21T12:05:00.0000001Z"},
		{RunID: "invalid-time", CreatedAt: "not-a-date"},
		{RunID: "tie-first", CreatedAt: "2026-12-20T08:00:00Z"},
		{RunID: "tie-second", CreatedAt: "2026-12-20T08:00:00Z"},
	}

	SortMessageMatchesNewestFirst(matches)

	got := make([]string, len(matches))
	for i, m := range matches {
		got[i] = m.RunID
	}
	want := []string{
		"newest-remote",
		"same-sec-frac",
		"same-sec-whole",
		"tie-first",
		"tie-second",
		"old-local",
		"no-time-1",
		"invalid-time",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("sorted order = %v, want %v", got, want)
	}
}
