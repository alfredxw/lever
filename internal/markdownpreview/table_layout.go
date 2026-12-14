package markdownpreview

import (
	"math"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

type tableCellMetric struct {
	maxLineEm      float64
	longestTokenEm float64
}

type tableColumnMetric struct {
	minWidthEm  float64
	prefWidthEm float64
	weight      float64
}

type tableLayoutMetrics struct {
	columns     []tableColumnMetric
	minWidthEm  float64
	prefWidthEm float64
}

const (
	maxSampledBodyRows = 256
	cellPaddingEm      = 1.8
	maxTokenFloorEm    = 10.5
	minColumnEm        = 4.0
	maxMinColumnEm     = 18.0
	maxPrefColumnEm    = 28.0
)

func roundHalfEm(v float64) float64 {
	return math.Ceil(v*2) / 2
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func isFullWidthRune(r rune) bool {
	return (r >= 0x1100 && r <= 0x115f) ||
		r == 0x2329 ||
		r == 0x232a ||
		(r >= 0x2e80 && r <= 0x303e) ||
		(r >= 0x3040 && r <= 0xa4cf) ||
		(r >= 0xac00 && r <= 0xd7a3) ||
		(r >= 0xf900 && r <= 0xfaff) ||
		(r >= 0xfe10 && r <= 0xfe19) ||
		(r >= 0xfe30 && r <= 0xfe6f) ||
		(r >= 0xff01 && r <= 0xff60) ||
		(r >= 0xffe0 && r <= 0xffe6) ||
		(r >= 0x1f300 && r <= 0x1faff) ||
		(r >= 0x20000 && r <= 0x3fffd)
}

func charVisualWidth(r rune, inCode bool) float64 {
	if isFullWidthRune(r) {
		return 1.0
	}
	if r <= 0x7f {
		if inCode {
			if r == ' ' {
				return 0.45
			}
			return 0.62
		}
		switch r {
		case ' ', '.', ',', ';', ':', '\'', '"', '!', '|', 'i', 'l', 'I', 't', 'f', 'j', 'r', '(', ')', '[', ']':
			return 0.38
		case 'W', 'M', 'm', 'w', '@', '%', '&':
			return 0.76
		}
		if r >= 'A' && r <= 'Z' {
			return 0.66
		}
		return 0.56
	}
	return 0.7
}

type cellMeasurer struct {
	maxLineEm      float64
	longestTokenEm float64
	currentLineEm  float64
	currentTokenEm float64
	pendingSpace   bool
}

func (m *cellMeasurer) addText(text string, inCode bool) {
	for _, r := range text {
		if r == '\n' || r == '\r' {
			m.breakLine()
			continue
		}
		if unicode.IsSpace(r) {
			m.flushToken()
			if m.currentLineEm > 0 {
				m.pendingSpace = true
			}
			continue
		}
		if m.pendingSpace {
			m.currentLineEm += 0.38
			m.pendingSpace = false
		}
		w := charVisualWidth(r, inCode)
		m.currentLineEm += w
		if isFullWidthRune(r) {
			m.flushToken()
		} else {
			m.currentTokenEm += w
		}
	}
}

func (m *cellMeasurer) addInlineBox(widthEm float64, unbreakable bool) {
	if m.pendingSpace {
		m.currentLineEm += 0.38
		m.pendingSpace = false
	}
	m.currentLineEm += widthEm
	if unbreakable && widthEm > m.longestTokenEm {
		m.longestTokenEm = widthEm
	}
}

func (m *cellMeasurer) addPadding(widthEm float64) {
	m.currentLineEm += widthEm
	if m.currentTokenEm > 0 {
		m.currentTokenEm += widthEm
	}
}

func (m *cellMeasurer) flushToken() {
	if m.currentTokenEm > m.longestTokenEm {
		m.longestTokenEm = m.currentTokenEm
	}
	m.currentTokenEm = 0
}

func (m *cellMeasurer) breakLine() {
	m.flushToken()
	if m.currentLineEm > m.maxLineEm {
		m.maxLineEm = m.currentLineEm
	}
	m.currentLineEm = 0
	m.pendingSpace = false
}

func (m *cellMeasurer) finish() tableCellMetric {
	m.breakLine()
	return tableCellMetric{
		maxLineEm:      m.maxLineEm,
		longestTokenEm: m.longestTokenEm,
	}
}

var tableCellBlockTags = map[string]bool{
	"p":          true,
	"div":        true,
	"li":         true,
	"ul":         true,
	"ol":         true,
	"pre":        true,
	"blockquote": true,
}

func hasHiddenTableClass(n *html.Node) bool {
	for _, cls := range strings.Fields(getAttr(n, "class")) {
		if cls == "katex-mathml" || cls == "sr-only" {
			return true
		}
	}
	return false
}

func hasExplicitWidth(n *html.Node) bool {
	if strings.TrimSpace(getAttr(n, "width")) != "" {
		return true
	}
	style := getAttr(n, "style")
	if style == "" {
		return false
	}
	for _, decl := range strings.Split(style, ";") {
		colon := strings.IndexByte(decl, ':')
		if colon <= 0 {
			continue
		}
		prop := strings.ToLower(strings.TrimSpace(decl[:colon]))
		if prop == "width" || prop == "min-width" || prop == "max-width" {
			if strings.TrimSpace(decl[colon+1:]) != "" {
				return true
			}
		}
	}
	return false
}

func numericSpanAttr(n *html.Node, key string) int {
	raw := strings.TrimSpace(getAttr(n, key))
	if raw == "" {
		return 1
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v <= 1 {
		return 1
	}
	return v
}

func containsNestedTable(n *html.Node) bool {
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type == html.ElementNode {
			if strings.EqualFold(ch.Data, "table") {
				return true
			}
			if containsNestedTable(ch) {
				return true
			}
		}
	}
	return false
}

func walkHTMLCell(n *html.Node, m *cellMeasurer, inCode bool) {
	if n.Type == html.TextNode {
		m.addText(n.Data, inCode)
		return
	}
	if n.Type != html.ElementNode {
		return
	}
	tag := strings.ToLower(n.Data)
	if hasHiddenTableClass(n) {
		return
	}
	switch tag {
	case "br":
		m.breakLine()
		return
	case "img":
		m.addInlineBox(6.0, true)
		return
	}

	isBlock := tableCellBlockTags[tag]
	if isBlock {
		m.breakLine()
	}

	isInlineCodeLike := (tag == "code" || tag == "kbd") && !inCode
	nextInCode := inCode || tag == "code" || tag == "kbd"
	if isInlineCodeLike {
		m.flushToken()
	}

	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		walkHTMLCell(ch, m, nextInCode)
	}

	if isInlineCodeLike {
		m.addPadding(0.6)
		m.flushToken()
	}
	if isBlock {
		m.breakLine()
	}
}

func measureHTMLCell(cell *html.Node) tableCellMetric {
	var m cellMeasurer
	for ch := cell.FirstChild; ch != nil; ch = ch.NextSibling {
		walkHTMLCell(ch, &m, false)
	}
	return m.finish()
}

func rowCells(row *html.Node) []*html.Node {
	var cells []*html.Node
	for ch := row.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type == html.ElementNode {
			tag := strings.ToLower(ch.Data)
			if tag == "th" || tag == "td" {
				cells = append(cells, ch)
			}
		}
	}
	return cells
}

func extractHTMLTableRows(table *html.Node) (headerRows, bodyRows []*html.Node, hasExplicitCols bool) {
	pushRows := func(parent *html.Node, target *[]*html.Node) {
		for ch := parent.FirstChild; ch != nil; ch = ch.NextSibling {
			if ch.Type == html.ElementNode && strings.EqualFold(ch.Data, "tr") {
				*target = append(*target, ch)
			}
		}
	}

	for ch := table.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type != html.ElementNode {
			continue
		}
		switch strings.ToLower(ch.Data) {
		case "colgroup", "col":
			hasExplicitCols = true
		case "thead":
			pushRows(ch, &headerRows)
		case "tbody", "tfoot":
			pushRows(ch, &bodyRows)
		case "tr":
			cells := rowCells(ch)
			allHeader := len(cells) > 0
			for _, cell := range cells {
				if !strings.EqualFold(cell.Data, "th") {
					allHeader = false
					break
				}
			}
			if len(headerRows) == 0 && len(bodyRows) == 0 && allHeader {
				headerRows = append(headerRows, ch)
			} else {
				bodyRows = append(bodyRows, ch)
			}
		}
	}
	return headerRows, bodyRows, hasExplicitCols
}

func computeTableLayout(headerRows [][]tableCellMetric, bodyRows [][]tableCellMetric) *tableLayoutMetrics {
	columnCount := 0
	for _, row := range headerRows {
		if len(row) > columnCount {
			columnCount = len(row)
		}
	}
	for _, row := range bodyRows {
		if len(row) > columnCount {
			columnCount = len(row)
		}
	}
	if columnCount < 2 {
		return nil
	}

	type rawCol struct {
		minWidthEm  float64
		prefWidthEm float64
	}
	rawColumns := make([]rawCol, 0, columnCount)
	hasAnyContent := false

	for col := 0; col < columnCount; col++ {
		headerEm := 0.0
		headerTokenEm := 0.0
		for _, row := range headerRows {
			if col >= len(row) {
				continue
			}
			if row[col].maxLineEm > headerEm {
				headerEm = row[col].maxLineEm
			}
			if row[col].longestTokenEm > headerTokenEm {
				headerTokenEm = row[col].longestTokenEm
			}
		}

		bodyMaxEm := 0.0
		bodyMaxTokenEm := 0.0
		for _, row := range bodyRows {
			if col >= len(row) {
				continue
			}
			if row[col].maxLineEm > bodyMaxEm {
				bodyMaxEm = row[col].maxLineEm
			}
			if row[col].longestTokenEm > bodyMaxTokenEm {
				bodyMaxTokenEm = row[col].longestTokenEm
			}
		}

		peakEm := math.Max(headerEm, bodyMaxEm)
		if peakEm > 0 {
			hasAnyContent = true
		}

		tokenFloorEm := math.Min(maxTokenFloorEm, math.Max(headerTokenEm, bodyMaxTokenEm))

		if peakEm <= 7 {
			minContentEm := math.Max(peakEm, tokenFloorEm)
			minW := roundHalfEm(clampFloat(minContentEm+cellPaddingEm, minColumnEm, 8.5))
			rawColumns = append(rawColumns, rawCol{minWidthEm: minW, prefWidthEm: minW})
			continue
		}

		var minContentEm float64
		var prefW float64
		if peakEm <= 20 {
			minContentEm = 6.5 + (peakEm-7)*0.28
			if headerEm <= 7.5 {
				minContentEm = math.Max(minContentEm, headerEm)
			}
			minContentEm = math.Max(minContentEm, tokenFloorEm)
			prefW = math.Min(peakEm+2.0, 18.0)
		} else {
			minContentEm = 10.2 + math.Min(6.0, math.Log2(peakEm/20)*2.25)
			minContentEm = math.Max(minContentEm, tokenFloorEm)
			prefW = math.Min(maxPrefColumnEm, 16.0+math.Log2(peakEm/20)*4.0)
		}

		minW := roundHalfEm(clampFloat(minContentEm+cellPaddingEm, minColumnEm, maxMinColumnEm))
		quantizedPref := roundHalfEm(math.Max(prefW, minW))
		rawColumns = append(rawColumns, rawCol{minWidthEm: minW, prefWidthEm: quantizedPref})
	}

	if !hasAnyContent {
		return nil
	}

	totalMin := 0.0
	totalPref := 0.0
	for _, col := range rawColumns {
		totalMin += col.minWidthEm
		totalPref += col.prefWidthEm
	}

	columns := make([]tableColumnMetric, len(rawColumns))
	assignedWeight := 0.0
	for i, col := range rawColumns {
		var weight float64
		if i == len(rawColumns)-1 {
			weight = math.Max(0.1, round2(100-assignedWeight))
		} else {
			weight = round2((col.minWidthEm / totalMin) * 100)
			assignedWeight += weight
		}
		columns[i] = tableColumnMetric{
			minWidthEm:  col.minWidthEm,
			prefWidthEm: col.prefWidthEm,
			weight:      weight,
		}
	}

	return &tableLayoutMetrics{
		columns:     columns,
		minWidthEm:  roundHalfEm(totalMin),
		prefWidthEm: roundHalfEm(totalPref),
	}
}

func analyzeHTMLTable(table *html.Node) *tableLayoutMetrics {
	if table == nil || table.Type != html.ElementNode || !strings.EqualFold(table.Data, "table") {
		return nil
	}
	if hasExplicitWidth(table) {
		return nil
	}

	headerRows, bodyRows, hasExplicitCols := extractHTMLTableRows(table)
	if hasExplicitCols {
		return nil
	}

	sampledBody := bodyRows
	if len(sampledBody) > maxSampledBodyRows {
		sampledBody = sampledBody[:maxSampledBodyRows]
	}

	// Reject tables with merged cells, author-specified cell widths, or nested tables
	// so explicit HTML layouts fall back cleanly to CSS sizing.
	for _, rows := range [][]*html.Node{headerRows, bodyRows} {
		for _, row := range rows {
			for _, cell := range rowCells(row) {
				if numericSpanAttr(cell, "colspan") > 1 ||
					numericSpanAttr(cell, "rowspan") > 1 ||
					hasExplicitWidth(cell) ||
					containsNestedTable(cell) {
					return nil
				}
			}
		}
	}

	headerMetrics := make([][]tableCellMetric, 0, len(headerRows))
	for _, row := range headerRows {
		cells := rowCells(row)
		rowMetrics := make([]tableCellMetric, len(cells))
		for i, cell := range cells {
			rowMetrics[i] = measureHTMLCell(cell)
		}
		headerMetrics = append(headerMetrics, rowMetrics)
	}

	bodyMetrics := make([][]tableCellMetric, 0, len(sampledBody))
	for _, row := range sampledBody {
		cells := rowCells(row)
		rowMetrics := make([]tableCellMetric, len(cells))
		for i, cell := range cells {
			rowMetrics[i] = measureHTMLCell(cell)
		}
		bodyMetrics = append(bodyMetrics, rowMetrics)
	}

	return computeTableLayout(headerMetrics, bodyMetrics)
}

func formatCSSNumber(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func applyTableLayout(table *html.Node, layout *tableLayoutMetrics) {
	if table == nil || layout == nil || len(layout.columns) == 0 {
		return
	}

	table.Attr = append(table.Attr, html.Attribute{Key: "data-sized", Val: ""})

	minWidthDecl := "--table-min-width: " + formatCSSNumber(layout.minWidthEm) + "em"
	updatedStyle := false
	for i := range table.Attr {
		if strings.EqualFold(table.Attr[i].Key, "style") {
			existing := strings.TrimRight(strings.TrimSpace(table.Attr[i].Val), ";")
			if existing != "" {
				table.Attr[i].Val = existing + "; " + minWidthDecl
			} else {
				table.Attr[i].Val = minWidthDecl
			}
			updatedStyle = true
			break
		}
	}
	if !updatedStyle {
		table.Attr = append(table.Attr, html.Attribute{Key: "style", Val: minWidthDecl})
	}

	colgroup := &html.Node{
		Type:     html.ElementNode,
		DataAtom: atom.Colgroup,
		Data:     "colgroup",
	}
	for _, col := range layout.columns {
		colgroup.AppendChild(&html.Node{
			Type:     html.ElementNode,
			DataAtom: atom.Col,
			Data:     "col",
			Attr: []html.Attribute{
				{Key: "style", Val: "width: " + formatCSSNumber(col.weight) + "%"},
			},
		})
	}

	// HTML content model places <colgroup> after any leading <caption>.
	var insertBefore *html.Node = table.FirstChild
	for ch := table.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type == html.ElementNode && strings.EqualFold(ch.Data, "caption") {
			insertBefore = ch.NextSibling
		}
	}
	if insertBefore != nil {
		table.InsertBefore(colgroup, insertBefore)
	} else {
		table.AppendChild(colgroup)
	}
}
