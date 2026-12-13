package app

import (
	"testing"
	"time"

	"lever/internal/model"
)

func TestSameItemExceptText(t *testing.T) {
	exit0 := 0
	exit1 := 1
	base := model.Item{
		ID:         "item-1",
		Kind:       "message",
		Phase:      model.ItemPhaseFinal,
		Title:      "Assistant",
		Text:       "hello",
		Status:     "running",
		ToolAction: model.ToolActionRead,
		ExitCode:   &exit0,
		Subagent:   &model.SubagentActivity{Prompt: "p", StartedAt: "2026-01-01T00:00:00Z"},
		ImageFiles: []model.ImageFile{{Path: "/a.png", Name: "a.png"}},
		DetailIDs:  []string{"d1"},
		Citations:  []model.Citation{{Offset: 1, Sources: []model.CitationSource{{URL: "https://example.com"}}}},
		Message:    &model.Message{ID: "m1", Input: "hi"},
		ToolInput:  `{"path":"a"}`,
	}

	grew := base
	grew.Text = "hello world, streaming more text"
	if !sameItemExceptText(base, grew) {
		t.Fatal("expected sameItemExceptText=true when only Text changes")
	}

	// Copy pointers/slices so identical values with distinct pointers still match.
	exit0Copy := 0
	subCopy := *base.Subagent
	msgCopy := *base.Message
	cloned := grew
	cloned.ExitCode = &exit0Copy
	cloned.Subagent = &subCopy
	cloned.Message = &msgCopy
	cloned.ImageFiles = append([]model.ImageFile(nil), base.ImageFiles...)
	cloned.DetailIDs = append([]string(nil), base.DetailIDs...)
	cloned.Citations = append([]model.Citation(nil), base.Citations...)
	if !sameItemExceptText(base, cloned) {
		t.Fatal("expected sameItemExceptText=true for equal deep copies")
	}

	cases := []struct {
		name   string
		mutate func(*model.Item)
	}{
		{"status", func(it *model.Item) { it.Status = "completed" }},
		{"title", func(it *model.Item) { it.Title = "Other" }},
		{"phase", func(it *model.Item) { it.Phase = model.ItemPhaseCommentary }},
		{"exitCode", func(it *model.Item) { it.ExitCode = &exit1 }},
		{"subagent", func(it *model.Item) { it.Subagent = &model.SubagentActivity{Prompt: "q"} }},
		{"imageFiles", func(it *model.Item) { it.ImageFiles = nil }},
		{"detailIDs", func(it *model.Item) { it.DetailIDs = []string{"d2"} }},
		{"citations", func(it *model.Item) { it.Citations = nil }},
		{"message", func(it *model.Item) { it.Message = &model.Message{ID: "m2"} }},
		{"toolInput", func(it *model.Item) { it.ToolInput = `{}` }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			changed := base
			tc.mutate(&changed)
			if sameItemExceptText(base, changed) {
				t.Fatalf("expected sameItemExceptText=false when %s changes", tc.name)
			}
		})
	}
}

func TestFeishuStreamManagerHasTrackedRun(t *testing.T) {
	m := newFeishuStreamManager()
	if m.hasTrackedRun("") || m.hasTrackedRun("run-1") {
		t.Fatal("empty manager should not report tracked runs")
	}
	m.getOrAttach("run-1", "msg-1", feishuDeliveryMeta{ReplyStyle: "card"})
	if !m.hasTrackedRun("run-1") {
		t.Fatal("expected run-1 to be tracked")
	}
	if m.hasTrackedRun("run-other") {
		t.Fatal("unexpected tracked status for unrelated run")
	}
	if _, ok := m.takeForFinal("run-1"); !ok {
		t.Fatal("expected takeForFinal to find run-1")
	}
	if m.hasTrackedRun("run-1") {
		t.Fatal("expected run-1 to be untracked after takeForFinal")
	}
}

func TestCompactDueSessionsFastPathDoesNotAcquireAppMu(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer a.Close()

	// Hold App.mu while invoking compactDueSessions; with no opted-in Claude
	// provider it must return promptly without blocking on App.mu.
	a.mu.Lock()
	done := make(chan error, 1)
	go func() {
		done <- a.compactDueSessions(t.Context(), time.Now())
	}()
	select {
	case err := <-done:
		a.mu.Unlock()
		if err != nil {
			t.Fatalf("compactDueSessions returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		a.mu.Unlock()
		t.Fatal("compactDueSessions blocked on App.mu even though no provider enables idleCompaction")
	}
}
