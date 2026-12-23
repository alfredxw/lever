package model

import "strings"

func (item Item) StreamsText() bool {
	return item.ID != "" && item.Status == "running" && (item.Kind == "text" || item.Kind == "reasoning" || item.Kind == "tool" || item.Kind == "plan")
}

// TextProgress carries a latest-wins text update for an active streaming item.
// Rev monotonically increases per (runID, itemID) so clients can safely drop
// stale or out-of-order frames. For large items, Offset (UTF-16 code unit count
// of the committed checkpoint base) + Delta carry only the suffix grown since
// the latest checkpoint, keeping wire traffic O(N) while staying stateless and
// self-healing across dropped or coalesced frames.
type TextProgress struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Rev    int64  `json:"rev,omitempty"`
	Text   string `json:"text,omitempty"`
	Offset int    `json:"offset,omitempty"`
	Delta  string `json:"delta,omitempty"`
	Base   string `json:"base,omitempty"`
	Append string `json:"append,omitempty"`
}

// UTF16Len returns the number of UTF-16 code units in s, matching JavaScript
// String.length, Kotlin String.length, and Swift String.utf16.count.
func UTF16Len(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xFFFF {
			n += 2
		} else {
			n++
		}
	}
	return n
}

func (p TextProgress) FullText() string {
	if p.Text != "" {
		return p.Text
	}
	return p.Base + p.Append
}

func (p TextProgress) Extends(item Item) bool {
	if item.Status != "running" || item.ID != p.ID || item.Kind != p.Kind {
		return false
	}
	if p.Text != "" {
		if len(p.Text) <= len(item.Text) {
			return false
		}
		if p.Base == "" {
			return true
		}
	}
	tail, ok := strings.CutPrefix(item.Text, p.Base)
	return ok && len(tail) < len(p.Append) && strings.HasPrefix(p.Append, tail)
}
