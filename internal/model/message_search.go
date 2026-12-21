package model

import (
	"slices"
	"time"
)

func parseMessageMatchTime(raw string) (time.Time, bool) {
	if raw == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// SortMessageMatchesNewestFirst orders message search hits chronologically with
// the newest timestamp first. Valid timestamps always precede missing or
// unparseable ones, and ties preserve the existing order.
func SortMessageMatchesNewestFirst(matches []MessageMatch) {
	if len(matches) < 2 {
		return
	}
	slices.SortStableFunc(matches, func(a, b MessageMatch) int {
		ta, okA := parseMessageMatchTime(a.CreatedAt)
		tb, okB := parseMessageMatchTime(b.CreatedAt)
		switch {
		case okA && !okB:
			return -1
		case !okA && okB:
			return 1
		case !okA && !okB:
			return 0
		case ta.After(tb):
			return -1
		case ta.Before(tb):
			return 1
		default:
			return 0
		}
	})
}
