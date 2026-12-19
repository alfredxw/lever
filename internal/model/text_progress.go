package model

import "strings"

func (item Item) StreamsText() bool {
	return item.ID != "" && item.Status == "running" && (item.Kind == "text" || item.Kind == "reasoning" || item.Kind == "tool" || item.Kind == "plan")
}

// TextProgress carries a latest-wins text snapshot for an active streaming item.
// Rev monotonically increases per (runID, itemID) so clients can safely drop
// stale or out-of-order frames without fragile prefix stitching.
type TextProgress struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Rev    int64  `json:"rev,omitempty"`
	Text   string `json:"text,omitempty"`
	Base   string `json:"base,omitempty"`
	Append string `json:"append,omitempty"`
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
