package model

import (
	"strings"
	"testing"
)

func TestDeferCompletedStepsPreservesQuestionTimeline(t *testing.T) {
	run := Run{
		ID:     "run-q",
		Status: "completed",
		Items: []Item{
			{ID: "tool-1", Kind: "tool", Title: "Read file", Text: "content", Status: "completed"},
			{ID: "text-1", Kind: "text", Text: "Before question", Status: "completed"},
			{ID: "req-1", Kind: "question", Status: "completed"},
			{ID: "tool-2", Kind: "tool", Title: "Run test", Text: "ok", Status: "completed"},
			{ID: "text-2", Kind: "text", Text: "After question", Status: "completed"},
		},
	}
	run.DeferCompletedSteps()
	if run.StepCount != 0 || len(run.Items) != 5 {
		t.Fatalf("expected completed run with question anchor to keep full timeline, got len=%d stepCount=%d", len(run.Items), run.StepCount)
	}
	if run.Items[2].Kind != "question" || run.Items[2].ID != "req-1" {
		t.Fatalf("expected question item preserved at index 2, got %+v", run.Items[2])
	}
}

func TestDeferCompletedStepsCollapsesOrdinaryRun(t *testing.T) {
	run := Run{
		ID:     "run-plain",
		Status: "completed",
		Items: []Item{
			{ID: "tool-1", Kind: "tool", Title: "Read file", Text: "content", Status: "completed"},
			{ID: "text-1", Kind: "text", Text: "Final answer", Status: "completed"},
		},
	}
	run.DeferCompletedSteps()
	if run.StepCount != 1 || len(run.Items) != 1 || run.Items[0].ID != "text-1" {
		t.Fatalf("expected plain completed run to defer tool steps, got items=%+v stepCount=%d", run.Items, run.StepCount)
	}
}

func TestDeferCompletedStepsRetainsFinalPhaseReplies(t *testing.T) {
	run := Run{
		ID:     "run-bg-final",
		Status: "completed",
		Items: []Item{
			{ID: "intro", Kind: "text", Phase: ItemPhaseCommentary, Text: "Checking config...", Status: "completed"},
			{ID: "tool-1", Kind: "tool", Title: "Read Info.plist", Text: "ok", Status: "completed"},
			{ID: "checklist", Kind: "text", Phase: ItemPhaseFinal, Text: "Full TestFlight checklist...", Status: "completed"},
			{ID: "tool-2", Kind: "tool", Title: "Background scan", Text: "done", Status: "completed"},
			{ID: "closing", Kind: "text", Phase: ItemPhaseFinal, Text: "Background scan finished; checklist above holds.", Status: "completed"},
		},
	}
	run.DeferCompletedSteps()
	if run.StepCount != 3 || len(run.Items) != 2 || run.Items[0].ID != "checklist" || run.Items[1].ID != "closing" {
		t.Fatalf("expected final-phase replies retained and commentary+tools deferred, got items=%+v stepCount=%d", run.Items, run.StepCount)
	}
}

func TestIsCollapsibleCompletedNarrationClassification(t *testing.T) {
	cases := []struct {
		name         string
		phase        ItemPhase
		text         string
		hasCitations bool
		hasImages    bool
		wantCollapse bool
	}{
		{
			name:         "short english transitional note collapses",
			phase:        ItemPhaseCommentary,
			text:         "Let me check internal/provider/acp.go and run the test suite.",
			wantCollapse: true,
		},
		{
			name:         "short chinese progress update collapses",
			text:         "已完成行情与宏观数据抓取，接下来计算核心个股的估值分位并生成日报。",
			wantCollapse: true,
		},
		{
			name:         "issue tag and single pipe pair do not trigger false retention",
			text:         "Checking #123 and |x| threshold in v1.2 before writing the report.",
			wantCollapse: true,
		},
		{
			name:         "single line break without blank line stays collapsible",
			text:         "Step 1 done.\nNext I will verify the build output.",
			wantCollapse: true,
		},
		{
			name:         "exact 160 chinese runes stays collapsible",
			text:         strings.Repeat("步", ShortNarrationMaxRunes),
			wantCollapse: true,
		},
		{
			name:         "161 chinese runes is retained by rune count",
			text:         strings.Repeat("步", ShortNarrationMaxRunes+1),
			wantCollapse: false,
		},
		{
			name:         "explicit final phase is always retained",
			phase:        ItemPhaseFinal,
			text:         "Done.",
			wantCollapse: false,
		},
		{
			name:         "multi-paragraph reply is retained",
			text:         "结论：推荐方案 B。\n\n具体细节已经同步到文档。",
			wantCollapse: false,
		},
		{
			name:         "markdown heading is retained",
			text:         "### 2026-12-14 投资趋势日报\n核心结论如下。",
			wantCollapse: false,
		},
		{
			name:         "markdown code fence is retained",
			text:         "```go\nfmt.Println(1)\n```",
			wantCollapse: false,
		},
		{
			name:         "markdown table is retained even when marked commentary",
			phase:        ItemPhaseCommentary,
			text:         "| 标的 | PE |\n| --- | --- |\n| A | 24x |",
			wantCollapse: false,
		},
		{
			name:         "markdown blockquote is retained",
			text:         "> 注意：该指标不包含港股通汇率折算。",
			wantCollapse: false,
		},
		{
			name:         "two numbered list items are retained",
			text:         "1. Set export compliance\n2. Upload build",
			wantCollapse: false,
		},
		{
			name:         "two unordered list items are retained",
			text:         "- 修复后端投影\n- 同步三端折叠判定",
			wantCollapse: false,
		},
		{
			name:         "single list item short status still collapses",
			text:         "- 正在核对最后一个文件",
			wantCollapse: true,
		},
		{
			name:         "markdown image is retained",
			text:         "![chart](file:///tmp/chart.png)",
			wantCollapse: false,
		},
		{
			name:         "attached imageFiles is retained",
			text:         "Generated preview.",
			hasImages:    true,
			wantCollapse: false,
		},
		{
			name:         "attached citations is retained",
			text:         "Confirmed from official docs.",
			hasCitations: true,
			wantCollapse: false,
		},
		{
			name:         "inline visualization marker is retained",
			text:         "\uE200visualize\uE202{\"title\":\"Chart\"}\uE201",
			wantCollapse: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := IsCollapsibleCompletedNarration(tc.phase, tc.text, tc.hasCitations, tc.hasImages)
			if got != tc.wantCollapse {
				t.Fatalf("IsCollapsibleCompletedNarration(%q, %q, citations=%v, images=%v) = %v, want %v",
					tc.phase, tc.text, tc.hasCitations, tc.hasImages, got, tc.wantCollapse)
			}
		})
	}
}

func TestDeferCompletedStepsRetainsSubstantiveReplyBeforeTrailingToolsAndSignoff(t *testing.T) {
	run := Run{
		ID:     "run-report-trailing-tools",
		Status: "completed",
		Items: []Item{
			{ID: "t1", Kind: "tool", Title: "Search market data", Status: "completed"},
			{ID: "n1", Kind: "text", Text: "已完成行情数据拉取，接下来整理日报。", Status: "completed"},
			{ID: "t2", Kind: "tool", Title: "Run valuation script", Status: "completed"},
			{ID: "report", Kind: "text", Text: "### 2026-12-14 投资趋势日报\n\n1. 核心主线维持修复。\n2. 估值分位仍在安全区间。", Status: "completed"},
			{ID: "t3", Kind: "tool", Title: "Write 2026-12-14-investment-trend-daily.md", Status: "completed"},
			{ID: "t4", Kind: "tool", Title: "Update steps", Status: "completed"},
			{ID: "signoff", Kind: "text", Phase: ItemPhaseFinal, Text: "所有步骤已完成，日报已保存。", Status: "completed"},
		},
	}
	run.DeferCompletedSteps()
	if run.StepCount != 5 || len(run.Items) != 2 || run.Items[0].ID != "report" || run.Items[1].ID != "signoff" {
		t.Fatalf("expected substantive report + signoff retained and short narration + tools deferred, got items=%+v stepCount=%d", run.Items, run.StepCount)
	}
}
