package markdownpreview

import (
	"bytes"
	"math"
	"strings"
	"testing"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

func parseFirstTable(t *testing.T, rendered string) *html.Node {
	t.Helper()
	body := &html.Node{Type: html.ElementNode, DataAtom: atom.Body, Data: "body"}
	nodes, err := html.ParseFragment(strings.NewReader(rendered), body)
	if err != nil {
		t.Fatalf("parse rendered html: %v", err)
	}
	var find func(*html.Node) *html.Node
	find = func(n *html.Node) *html.Node {
		if n.Type == html.ElementNode && n.Data == "table" {
			return n
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			if found := find(ch); found != nil {
				return found
			}
		}
		return nil
	}
	for _, n := range nodes {
		if found := find(n); found != nil {
			return found
		}
	}
	t.Fatalf("no <table> found in rendered output:\n%s", rendered)
	return nil
}

func renderNodeHTML(t *testing.T, n *html.Node) string {
	t.Helper()
	var buf bytes.Buffer
	if err := html.Render(&buf, n); err != nil {
		t.Fatalf("render node: %v", err)
	}
	return buf.String()
}

func TestRenderAdaptiveTableFourColumnChinesePlanningTable(t *testing.T) {
	src := `
| 能力跃迁 | 传统方式（规则 / 报表 / 人力）为什么很难做到 | Agent 加持后如何实现质变 | 对风控业务的直接增益 |
| --- | --- | --- | --- |
| 1. 复杂误伤的自动定性与根因定位 | 传统告警只能报“申诉成功率升至 18%”，判断是不是真误伤、为什么误伤要人跨 Eagleye 留证、Shark 历史规则/因子、Orca/Dorado SQL、端上内容与处罚标准查 15~30 分钟/例，只能抽查极少数头部 case | Agent 自动拉取申诉/反馈样本 → 融合多源证据与历史因子/SQL 快照 → 区分「真实策略误伤」「无证/证据瑕疵导致的程序性解封」「黑产钻空子被申诉侧误解封」→ 输出精确到规则/特征/人群的归因报告 | 误伤排查从小时/天级压至分钟级；释放策略产研与体服人力；精准定位问题策略，推动申诉成功率稳定达标 |
`
	out := Render(src, Options{DocumentPath: "plan.md", RootPath: "/repo"})
	if !strings.Contains(out, `<div class="md-table-frame"><div class="md-table-wrap"><table data-sized="" style="--table-min-width:`) {
		t.Fatalf("expected sized table inside md-table-frame/md-table-wrap, got:\n%s", out)
	}

	table := parseFirstTable(t, out)

	// Inspect generated <colgroup> weights and --table-min-width directly.
	var colWeights []string
	for ch := table.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type == html.ElementNode && ch.Data == "colgroup" {
			for col := ch.FirstChild; col != nil; col = col.NextSibling {
				if col.Type == html.ElementNode && col.Data == "col" {
					colWeights = append(colWeights, getAttr(col, "style"))
				}
			}
		}
	}
	if len(colWeights) != 4 {
		t.Fatalf("expected 4 <col> elements, got %d (%v)\nhtml:\n%s", len(colWeights), colWeights, renderNodeHTML(t, table))
	}

	// Verify the underlying layout metrics keep col 0 readable (~10-12em) and prose cols 1-3 well-proportioned (14-18em),
	// with total minWidthEm > 50em so narrow mobile screens scroll horizontally instead of squeezing to 1 char/line.
	rawOut := `<table id="raw">` + strings.SplitN(renderNodeHTML(t, table), "</colgroup>", 2)[1]
	cleanTable := parseFirstTable(t, rawOut)
	metrics := analyzeHTMLTable(cleanTable)
	if metrics == nil {
		t.Fatal("expected non-nil layout metrics")
	}
	if metrics.columns[0].minWidthEm < 9.5 || metrics.columns[0].minWidthEm > 13.0 {
		t.Errorf("col 0 minWidthEm out of range: %.2f", metrics.columns[0].minWidthEm)
	}
	if metrics.columns[1].minWidthEm < 15.0 || metrics.columns[1].minWidthEm > 18.0 {
		t.Errorf("col 1 minWidthEm out of range: %.2f", metrics.columns[1].minWidthEm)
	}
	if metrics.columns[2].minWidthEm < 15.0 || metrics.columns[2].minWidthEm > 18.0 {
		t.Errorf("col 2 minWidthEm out of range: %.2f", metrics.columns[2].minWidthEm)
	}
	if metrics.columns[3].minWidthEm < 13.0 || metrics.columns[3].minWidthEm > 17.0 {
		t.Errorf("col 3 minWidthEm out of range: %.2f", metrics.columns[3].minWidthEm)
	}
	if metrics.minWidthEm < 54.0 || metrics.minWidthEm > 68.0 {
		t.Errorf("total minWidthEm out of expected mobile-scroll range: %.2f", metrics.minWidthEm)
	}
}

func TestAnalyzeTableWideNineColumnPortfolio(t *testing.T) {
	src := `
| 排序 | 标的（代码） | 建议仓位 | 当前股价 (2026-12-02) | 未来3年 PE (26E/27E/28E) | 保守合理估值(回报空间)/绝对低估价(到低估变化) | 决策 | 下次财报时间 | 核心依据与关联趋势信号 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 1 | 腾讯控股 ` + "`00700.HK`" + ` | 18% | ` + "`341.20`" + ` HKD (-2.51%) | ` + "`10.2x`" + ` / ` + "`9.8x`" + ` / ` + "`8.8x`" + ` (26-28E CAGR ~8%) | **543 HKD (+59%) / 300 HKD (-12%)** 另含 ~1.5%/年分红及 5054亿上市投资垫 | **重仓买入** | 2027年3月中下旬 (2026年报) | **【信号 2/4/5】**现价距52周高点跌46%，FCFE DCF基准 449 HKD（未计5054亿上市投资组合！），保守DCF 297 HKD。Q3广告+19%（AI AdBrain驱动），Q3 FCF转负系算力预付款一次性冲击，剔除后为正；10x PE已定价零增长，赔率极佳。 |
`
	out := Render(src, Options{DocumentPath: "portfolio.md", RootPath: "/repo"})
	table := parseFirstTable(t, out)
	rawOut := `<table>` + strings.SplitN(renderNodeHTML(t, table), "</colgroup>", 2)[1]
	layout := analyzeHTMLTable(parseFirstTable(t, rawOut))
	if layout == nil {
		t.Fatal("expected non-nil layout for 9-column table")
	}
	if len(layout.columns) != 9 {
		t.Fatalf("expected 9 columns, got %d", len(layout.columns))
	}
	if layout.columns[0].minWidthEm > 5.5 {
		t.Errorf("col 0 should stay compact (<=5.5em), got %.2f", layout.columns[0].minWidthEm)
	}
	if layout.columns[2].minWidthEm > 7.0 {
		t.Errorf("col 2 should stay compact (<=7.0em), got %.2f", layout.columns[2].minWidthEm)
	}
	if layout.columns[6].minWidthEm > 7.0 {
		t.Errorf("col 6 should stay compact (<=7.0em), got %.2f", layout.columns[6].minWidthEm)
	}
	if layout.columns[8].minWidthEm < 17.0 || layout.columns[8].minWidthEm > 18.0 {
		t.Errorf("col 8 narrative minWidthEm should be 17..18em, got %.2f", layout.columns[8].minWidthEm)
	}
	if layout.minWidthEm < 75 || layout.minWidthEm > 105 {
		t.Errorf("expected total minWidthEm in 75..105em, got %.2f", layout.minWidthEm)
	}
	sum := 0.0
	for _, col := range layout.columns {
		sum += col.weight
	}
	if math.Abs(sum-100) > 0.05 {
		t.Errorf("expected weights to sum to 100, got %.2f", sum)
	}
}

func TestAnalyzeTableCompactAndLongURLAndFallbacks(t *testing.T) {
	// Compact 2-column table stays well below iPhone width (~26em) so it fills 100% without horizontal scroll.
	compactSrc := "| 参数 | 默认值 |\n| --- | --- |\n| timeout | `5000ms` |\n| retries | `3` |\n"
	compactOut := Render(compactSrc, Options{DocumentPath: "cfg.md", RootPath: "/repo"})
	if !strings.Contains(compactOut, `data-sized=""`) {
		t.Fatalf("expected compact table to be sized, got:\n%s", compactOut)
	}
	compactTable := parseFirstTable(t, compactOut)
	rawCompact := `<table>` + strings.SplitN(renderNodeHTML(t, compactTable), "</colgroup>", 2)[1]
	compactLayout := analyzeHTMLTable(parseFirstTable(t, rawCompact))
	if compactLayout == nil || compactLayout.minWidthEm >= 20 {
		t.Fatalf("expected compact 2-col table minWidthEm < 20, got %+v", compactLayout)
	}

	// Very long unbroken URL is capped so it never blows up column minWidth.
	urlSrc := "| 名称 | 链接 |\n| --- | --- |\n| 文档 | https://example.com/very/long/path/that/has/no/spaces/at/all/and/would/otherwise/stretch/forever/index.html |\n"
	urlOut := Render(urlSrc, Options{DocumentPath: "links.md", RootPath: "/repo"})
	urlTable := parseFirstTable(t, urlOut)
	rawURL := `<table>` + strings.SplitN(renderNodeHTML(t, urlTable), "</colgroup>", 2)[1]
	urlLayout := analyzeHTMLTable(parseFirstTable(t, rawURL))
	if urlLayout == nil || urlLayout.columns[1].minWidthEm > 18.0 {
		t.Fatalf("expected long URL column minWidthEm <= 18em, got %+v", urlLayout)
	}

	// Merged cells (colspan/rowspan), explicit HTML <colgroup>, explicit width, and single-column tables skip synthetic sizing.
	fallbackCases := []struct {
		name string
		src  string
	}{
		{
			name: "colspan",
			src:  `<table><tr><th colspan="2">Group</th></tr><tr><td>A</td><td>B</td></tr></table>`,
		},
		{
			name: "rowspan",
			src:  `<table><tr><td rowspan="2">Span</td><td>A</td></tr><tr><td>B</td></tr></table>`,
		},
		{
			name: "explicit-width",
			src:  `<table><tr><td width="50%">Left</td><td width="50%">Right</td></tr></table>`,
		},
		{
			name: "explicit-colgroup",
			src:  `<table><colgroup><col width="120"><col></colgroup><tr><td>A</td><td>B</td></tr></table>`,
		},
		{
			name: "single-column",
			src:  "| Only |\n| --- |\n| Value |\n",
		},
		{
			name: "nested-table",
			src:  `<table><tr><td>Outer</td><td><table><tr><td>A</td><td>B</td></tr></table></td></tr></table>`,
		},
	}
	for _, tc := range fallbackCases {
		t.Run(tc.name, func(t *testing.T) {
			out := Render(tc.src, Options{DocumentPath: "fallback.md", RootPath: "/repo"})
			if !strings.Contains(out, `<div class="md-table-frame"><div class="md-table-wrap">`) {
				t.Fatalf("expected table frame/wrap for %s, got:\n%s", tc.name, out)
			}
			outer := parseFirstTable(t, out)
			if hasAttr(outer.Attr, "data-sized") {
				t.Fatalf("expected %s outer table to skip synthetic data-sized layout, got:\n%s", tc.name, out)
			}
		})
	}
}

func TestRenderTableLineBreaksAndAlignmentPreserved(t *testing.T) {
	src := "| 项目 | 数值 | 说明 |\n| :--- | ---: | :---: |\n| 第一项 | 128 | 第一行<br>第二行 |\n"
	out := Render(src, Options{DocumentPath: "align.md", RootPath: "/repo"})
	if !strings.Contains(out, `data-sized=""`) {
		t.Fatalf("expected aligned table to be sized, got:\n%s", out)
	}
	if !strings.Contains(out, `text-align:right`) && !strings.Contains(out, `text-align: right`) {
		t.Fatalf("expected right alignment preserved, got:\n%s", out)
	}
	table := parseFirstTable(t, out)
	raw := `<table>` + strings.SplitN(renderNodeHTML(t, table), "</colgroup>", 2)[1]
	layout := analyzeHTMLTable(parseFirstTable(t, raw))
	if layout == nil {
		t.Fatal("expected non-nil layout")
	}
	// <br> splits the cell into two short lines (3 CJK chars each) rather than one 6-char line.
	if layout.columns[2].minWidthEm > 6.5 {
		t.Errorf("expected multiline <br> column to stay compact (<=6.5em), got %.2f", layout.columns[2].minWidthEm)
	}
}

func TestRenderTableWithCaptionPlacesColgroupAfterCaption(t *testing.T) {
	src := "<table>\n  <caption>Quarterly Metrics</caption>\n  <thead><tr><th>Quarter</th><th>Revenue</th></tr></thead>\n  <tbody><tr><td>Q1</td><td>$1.2M</td></tr></tbody>\n</table>\n"
	out := Render(src, Options{DocumentPath: "metrics.md", RootPath: "/repo"})
	capIdx := strings.Index(out, "<caption>Quarterly Metrics</caption>")
	cgIdx := strings.Index(out, "<colgroup>")
	if capIdx < 0 || cgIdx < 0 || cgIdx < capIdx {
		t.Fatalf("expected <colgroup> after <caption>, got:\n%s", out)
	}
}
