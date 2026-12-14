package markdownpreview

import (
	"bytes"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"
	"unicode"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	goldmarkhtml "github.com/yuin/goldmark/renderer/html"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Options configures workspace-aware Markdown-to-HTML rendering.
type Options struct {
	DocumentPath   string
	RootPath       string
	AllowHostPaths bool
}

var md = goldmark.New(
	goldmark.WithExtensions(
		GFM,
		extension.Footnote,
	),
	goldmark.WithRendererOptions(
		goldmarkhtml.WithUnsafe(),
	),
)

// Render converts Markdown (including GFM and embedded HTML) into a sanitized
// HTML body fragment with workspace-relative images and links rewritten to
// Lever's custom WKWebView schemes (`lever-ws://` and `lever-ws-link://`).
func Render(source string, opts Options) string {
	normalized := strings.TrimPrefix(source, "\uFEFF")
	normalized = strings.ReplaceAll(normalized, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")

	frontmatter, body := splitFrontmatter(normalized)

	var raw bytes.Buffer
	if err := md.Convert([]byte(body), &raw); err != nil {
		return "<pre><code>" + html.EscapeString(body) + "</code></pre>"
	}

	root := &html.Node{
		Type:     html.ElementNode,
		DataAtom: atom.Body,
		Data:     "body",
	}
	nodes, err := html.ParseFragment(bytes.NewReader(raw.Bytes()), root)
	if err != nil {
		return "<pre><code>" + html.EscapeString(body) + "</code></pre>"
	}
	for _, n := range nodes {
		root.AppendChild(n)
	}

	ctx := &renderContext{
		opts:       opts,
		headingIDs: map[string]int{},
	}
	ctx.sanitizeChildren(root, false)
	ctx.enhanceChildren(root)

	var out bytes.Buffer
	if len(frontmatter) > 0 {
		renderFrontmatterHTML(&out, frontmatter)
	}
	for c := root.FirstChild; c != nil; c = c.NextSibling {
		_ = html.Render(&out, c)
	}
	return out.String()
}

type frontmatterEntry struct {
	key   string
	value string
}

func splitFrontmatter(src string) ([]frontmatterEntry, string) {
	if !strings.HasPrefix(src, "---\n") {
		return nil, src
	}
	rest := src[4:]
	end := -1
	var fmBlock string
	lines := strings.Split(rest, "\n")
	if len(lines) > 120 {
		return nil, src
	}
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "---" || trimmed == "..." {
			end = i
			fmBlock = strings.Join(lines[:i], "\n")
			break
		}
	}
	if end <= 0 || len(fmBlock) > 16*1024 {
		return nil, src
	}
	var entries []frontmatterEntry
	for _, line := range strings.Split(fmBlock, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") || strings.HasPrefix(trimmed, "-") {
			if len(entries) > 0 {
				item := strings.TrimSpace(strings.TrimPrefix(trimmed, "-"))
				if item != "" {
					if entries[len(entries)-1].value == "" {
						entries[len(entries)-1].value = item
					} else {
						entries[len(entries)-1].value += ", " + item
					}
				}
			}
			continue
		}
		colon := strings.IndexByte(line, ':')
		if colon <= 0 {
			return nil, src
		}
		key := strings.TrimSpace(line[:colon])
		if key == "" || strings.ContainsAny(key, " \t") {
			return nil, src
		}
		val := strings.TrimSpace(line[colon+1:])
		val = strings.Trim(val, `"'`)
		entries = append(entries, frontmatterEntry{key: key, value: val})
	}
	if len(entries) == 0 {
		return nil, src
	}
	remaining := strings.Join(lines[end+1:], "\n")
	return entries, remaining
}

func renderFrontmatterHTML(out *bytes.Buffer, entries []frontmatterEntry) {
	out.WriteString(`<div class="md-frontmatter">`)
	for _, entry := range entries {
		if entry.value == "" {
			continue
		}
		out.WriteString(`<div class="md-fm-row"><span class="md-fm-key">`)
		out.WriteString(html.EscapeString(entry.key))
		out.WriteString(`</span><span class="md-fm-val">`)
		out.WriteString(html.EscapeString(entry.value))
		out.WriteString(`</span></div>`)
	}
	out.WriteString(`</div>`)
}

type renderContext struct {
	opts       Options
	headingIDs map[string]int
}

var blockedTags = map[string]bool{
	"script":           true,
	"style":            true,
	"iframe":           true,
	"frame":            true,
	"frameset":         true,
	"object":           true,
	"embed":            true,
	"applet":           true,
	"base":             true,
	"meta":             true,
	"link":             true,
	"head":             true,
	"title":            true,
	"noscript":         true,
	"template":         true,
	"form":             true,
	"textarea":         true,
	"select":           true,
	"option":           true,
	"optgroup":         true,
	"button":           true,
	"foreignobject":    true,
	"animate":          true,
	"animatemotion":    true,
	"animatetransform": true,
	"set":              true,
}

var allowedHTMLTags = map[string]bool{
	"a": true, "abbr": true, "article": true, "aside": true, "audio": true,
	"b": true, "bdi": true, "bdo": true, "blockquote": true, "br": true,
	"caption": true, "center": true, "cite": true, "code": true, "col": true, "colgroup": true,
	"dd": true, "del": true, "details": true, "dfn": true, "div": true, "dl": true, "dt": true,
	"em": true, "figcaption": true, "figure": true, "font": true, "footer": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true, "header": true, "hr": true,
	"i": true, "img": true, "input": true, "ins": true,
	"kbd": true, "li": true, "main": true, "mark": true, "nav": true,
	"ol": true, "p": true, "picture": true, "pre": true, "q": true,
	"rp": true, "rt": true, "ruby": true,
	"s": true, "samp": true, "section": true, "small": true, "source": true, "span": true,
	"strong": true, "sub": true, "summary": true, "sup": true,
	"table": true, "tbody": true, "td": true, "tfoot": true, "th": true, "thead": true, "time": true, "tr": true,
	"u": true, "ul": true, "var": true, "video": true, "wbr": true,
}

var allowedSVGTags = map[string]bool{
	"svg": true, "g": true, "path": true, "circle": true, "ellipse": true,
	"rect": true, "line": true, "polyline": true, "polygon": true,
	"text": true, "tspan": true, "defs": true, "lineargradient": true,
	"radialgradient": true, "stop": true, "clippath": true, "mask": true,
	"use": true, "symbol": true,
}

var allowedGlobalAttrs = map[string]bool{
	"id": true, "title": true, "dir": true, "lang": true,
	"align": true, "valign": true, "role": true,
	"aria-label": true, "aria-hidden": true,
}

var allowedTagAttrs = map[string]map[string]bool{
	"a":        {"href": true, "name": true},
	"img":      {"src": true, "alt": true, "width": true, "height": true, "align": true},
	"source":   {"srcset": true, "media": true, "type": true, "sizes": true},
	"video":    {"src": true, "poster": true, "controls": true, "width": true, "height": true, "loop": true, "muted": true, "playsinline": true},
	"audio":    {"src": true, "controls": true, "loop": true, "muted": true},
	"table":    {"width": true, "cellpadding": true, "cellspacing": true, "border": true},
	"thead":    {"align": true, "valign": true},
	"tbody":    {"align": true, "valign": true},
	"tfoot":    {"align": true, "valign": true},
	"tr":       {"align": true, "valign": true},
	"th":       {"colspan": true, "rowspan": true, "align": true, "valign": true, "width": true, "scope": true},
	"td":       {"colspan": true, "rowspan": true, "align": true, "valign": true, "width": true},
	"col":      {"span": true, "width": true},
	"colgroup": {"span": true, "width": true},
	"details":  {"open": true},
	"ol":       {"start": true, "type": true, "reversed": true},
	"li":       {"value": true},
	"font":     {"color": true, "size": true},
	"time":     {"datetime": true},
	"code":     {"class": true},
	"pre":      {"class": true},
}

var allowedSVGAttrs = map[string]bool{
	"xmlns": true, "viewbox": true, "width": true, "height": true,
	"fill": true, "stroke": true, "stroke-width": true, "stroke-linecap": true,
	"stroke-linejoin": true, "stroke-dasharray": true, "stroke-dashoffset": true,
	"stroke-opacity": true, "fill-opacity": true, "fill-rule": true, "clip-rule": true,
	"opacity": true, "d": true, "cx": true, "cy": true, "r": true, "rx": true, "ry": true,
	"x": true, "y": true, "x1": true, "y1": true, "x2": true, "y2": true,
	"dx": true, "dy": true, "points": true, "transform": true,
	"text-anchor": true, "dominant-baseline": true, "font-size": true,
	"font-weight": true, "font-family": true, "offset": true,
	"stop-color": true, "stop-opacity": true, "gradientunits": true,
	"gradienttransform": true, "preserveaspectratio": true, "id": true,
	"clip-path": true, "mask": true, "aria-hidden": true, "aria-label": true, "role": true,
}

var allowedCSSProps = map[string]bool{
	"width": true, "max-width": true, "min-width": true,
	"height": true, "max-height": true, "min-height": true,
	"text-align": true, "vertical-align": true,
	"color": true, "background": true, "background-color": true,
	"font-size": true, "font-weight": true, "font-style": true, "text-decoration": true,
	"line-height": true, "letter-spacing": true,
	"border": true, "border-top": true, "border-right": true, "border-bottom": true, "border-left": true,
	"border-radius": true, "padding": true, "padding-top": true, "padding-right": true,
	"padding-bottom": true, "padding-left": true,
	"margin": true, "margin-top": true, "margin-right": true, "margin-bottom": true, "margin-left": true,
	"display": true, "flex-direction": true, "justify-content": true, "align-items": true,
	"gap": true, "flex-wrap": true, "flex": true,
	"opacity": true, "object-fit": true, "aspect-ratio": true, "white-space": true, "float": true,
}

func (c *renderContext) sanitizeChildren(parent *html.Node, inSVG bool) {
	for child := parent.FirstChild; child != nil; {
		next := child.NextSibling
		switch child.Type {
		case html.CommentNode, html.DoctypeNode:
			parent.RemoveChild(child)
		case html.ElementNode:
			tag := strings.ToLower(child.Data)
			if blockedTags[tag] {
				parent.RemoveChild(child)
				child = next
				continue
			}
			if tag == "svg" {
				c.sanitizeElement(child, tag, true)
				c.sanitizeChildren(child, true)
				child = next
				continue
			}
			if inSVG {
				if !allowedSVGTags[tag] {
					parent.RemoveChild(child)
					child = next
					continue
				}
				c.sanitizeElement(child, tag, true)
				c.sanitizeChildren(child, true)
				child = next
				continue
			}
			if tag == "input" {
				if !sanitizeTaskCheckbox(child) {
					parent.RemoveChild(child)
				}
				child = next
				continue
			}
			if !allowedHTMLTags[tag] {
				// Unwrap unknown non-dangerous tags so their inner text/elements remain readable.
				c.sanitizeChildren(child, false)
				for gc := child.FirstChild; gc != nil; {
					gcNext := gc.NextSibling
					child.RemoveChild(gc)
					parent.InsertBefore(gc, child)
					gc = gcNext
				}
				parent.RemoveChild(child)
				child = next
				continue
			}
			c.sanitizeElement(child, tag, false)
			c.sanitizeChildren(child, false)
		}
		child = next
	}
}

func sanitizeTaskCheckbox(n *html.Node) bool {
	isCheckbox := false
	checked := false
	for _, attr := range n.Attr {
		k := strings.ToLower(attr.Key)
		if k == "type" && strings.EqualFold(strings.TrimSpace(attr.Val), "checkbox") {
			isCheckbox = true
		} else if k == "checked" {
			checked = true
		}
	}
	if !isCheckbox {
		return false
	}
	attrs := []html.Attribute{
		{Key: "type", Val: "checkbox"},
		{Key: "disabled", Val: ""},
		{Key: "class", Val: "md-task-checkbox"},
	}
	if checked {
		attrs = append(attrs, html.Attribute{Key: "checked", Val: ""})
	}
	n.Attr = attrs
	return true
}

func (c *renderContext) sanitizeElement(n *html.Node, tag string, isSVG bool) {
	kept := make([]html.Attribute, 0, len(n.Attr)+3)
	tagAllowed := allowedTagAttrs[tag]

	for _, attr := range n.Attr {
		key := strings.ToLower(attr.Key)
		if strings.HasPrefix(key, "on") {
			continue
		}
		if isSVG {
			if (key == "href" || key == "xlink:href") && tag == "use" {
				val := strings.TrimSpace(attr.Val)
				if strings.HasPrefix(val, "#") && !strings.ContainsAny(val, " \t\n\r") {
					kept = append(kept, html.Attribute{Key: "href", Val: val})
				}
				continue
			}
			if key == "style" {
				if clean := sanitizeInlineStyle(attr.Val); clean != "" {
					kept = append(kept, html.Attribute{Key: "style", Val: clean})
				}
				continue
			}
			if allowedSVGAttrs[key] {
				if (key == "clip-path" || key == "mask" || key == "fill" || key == "stroke") && strings.Contains(strings.ToLower(attr.Val), "http") {
					continue
				}
				kept = append(kept, html.Attribute{Namespace: attr.Namespace, Key: attr.Key, Val: attr.Val})
			}
			continue
		}

		switch key {
		case "style":
			if clean := sanitizeInlineStyle(attr.Val); clean != "" {
				kept = append(kept, html.Attribute{Key: "style", Val: clean})
			}
			continue
		case "class":
			if clean := sanitizeClassList(tag, attr.Val); clean != "" {
				kept = append(kept, html.Attribute{Key: "class", Val: clean})
			}
			continue
		case "src":
			if tag == "img" || tag == "video" || tag == "audio" {
				if resolved := c.resolveMediaURL(attr.Val); resolved != "" {
					kept = append(kept, html.Attribute{Key: "src", Val: resolved})
				}
			}
			continue
		case "poster":
			if tag == "video" {
				if resolved := c.resolveMediaURL(attr.Val); resolved != "" {
					kept = append(kept, html.Attribute{Key: "poster", Val: resolved})
				}
			}
			continue
		case "srcset":
			if tag == "source" {
				if resolved := c.resolveSrcSet(attr.Val); resolved != "" {
					kept = append(kept, html.Attribute{Key: "srcset", Val: resolved})
				}
			}
			continue
		case "href":
			if tag == "a" {
				if resolved := c.resolveLinkURL(attr.Val); resolved != "" {
					kept = append(kept, html.Attribute{Key: "href", Val: resolved})
				}
			}
			continue
		}

		if allowedGlobalAttrs[key] || (tagAllowed != nil && tagAllowed[key]) {
			kept = append(kept, html.Attribute{Key: key, Val: attr.Val})
		}
	}

	if tag == "img" {
		kept = append(kept,
			html.Attribute{Key: "loading", Val: "lazy"},
			html.Attribute{Key: "decoding", Val: "async"},
			html.Attribute{Key: "referrerpolicy", Val: "no-referrer"},
		)
	} else if tag == "a" && hasAttr(kept, "href") {
		kept = append(kept, html.Attribute{Key: "rel", Val: "noopener noreferrer"})
	} else if tag == "video" || tag == "audio" {
		if !hasAttr(kept, "controls") {
			kept = append(kept, html.Attribute{Key: "controls", Val: ""})
		}
		if tag == "video" && !hasAttr(kept, "playsinline") {
			kept = append(kept, html.Attribute{Key: "playsinline", Val: ""})
		}
	}

	n.Attr = kept
}

func sanitizeClassList(tag, raw string) string {
	var out []string
	for _, tok := range strings.Fields(raw) {
		lower := strings.ToLower(tok)
		if tag == "code" && strings.HasPrefix(lower, "language-") {
			out = append(out, tok)
			continue
		}
		if strings.HasPrefix(lower, "footnote") || strings.HasPrefix(lower, "md-") {
			out = append(out, tok)
		}
	}
	return strings.Join(out, " ")
}

func sanitizeInlineStyle(raw string) string {
	var safe []string
	for _, decl := range strings.Split(raw, ";") {
		decl = strings.TrimSpace(decl)
		if decl == "" {
			continue
		}
		colon := strings.IndexByte(decl, ':')
		if colon <= 0 {
			continue
		}
		prop := strings.ToLower(strings.TrimSpace(decl[:colon]))
		val := strings.TrimSpace(decl[colon+1:])
		if !allowedCSSProps[prop] || val == "" {
			continue
		}
		lowerVal := strings.ToLower(val)
		if strings.Contains(lowerVal, "url(") ||
			strings.Contains(lowerVal, "expression(") ||
			strings.Contains(lowerVal, "javascript:") ||
			strings.Contains(lowerVal, "@import") ||
			strings.Contains(lowerVal, "behavior:") ||
			strings.Contains(lowerVal, "-moz-binding") {
			continue
		}
		safe = append(safe, prop+": "+val)
	}
	return strings.Join(safe, "; ")
}

// enhanceChildren applies post-sanitization semantic upgrades:
// - GitHub-compatible heading anchor IDs
// - GitHub Alerts (> [!NOTE], > [!TIP], > [!IMPORTANT], > [!WARNING], > [!CAUTION])
// - Fenced code block wrapper with language label & copy trigger
// - Horizontal scroll wrapper around tables
func (c *renderContext) enhanceChildren(parent *html.Node) {
	for child := parent.FirstChild; child != nil; {
		next := child.NextSibling
		if child.Type != html.ElementNode {
			child = next
			continue
		}
		tag := strings.ToLower(child.Data)
		switch tag {
		case "h1", "h2", "h3", "h4", "h5", "h6":
			c.ensureHeadingID(child)
			c.enhanceChildren(child)
		case "blockquote":
			c.enhanceChildren(child)
			c.upgradeGitHubAlert(child)
		case "pre":
			if !c.upgradeCodeBlock(parent, child) {
				c.enhanceChildren(child)
			}
		case "table":
			c.enhanceChildren(child)
			c.enhanceTable(parent, child)
		default:
			c.enhanceChildren(child)
		}
		child = next
	}
}

func (c *renderContext) ensureHeadingID(n *html.Node) {
	if existing := getAttr(n, "id"); existing != "" {
		c.headingIDs[existing]++
		return
	}
	base := slugifyHeading(extractNodeText(n))
	if base == "" {
		return
	}
	count := c.headingIDs[base]
	c.headingIDs[base] = count + 1
	id := base
	if count > 0 {
		id = fmt.Sprintf("%s-%d", base, count)
	}
	n.Attr = append(n.Attr, html.Attribute{Key: "id", Val: id})
}

func slugifyHeading(text string) string {
	var b strings.Builder
	prevHyphen := false
	for _, r := range strings.TrimSpace(strings.ToLower(text)) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
			prevHyphen = false
		case r == ' ' || r == '-' || r == '_':
			if r == '_' {
				b.WriteRune('_')
				prevHyphen = false
			} else if !prevHyphen && b.Len() > 0 {
				b.WriteRune('-')
				prevHyphen = true
			}
		}
	}
	return strings.TrimRight(b.String(), "-")
}

var alertMarkerRE = regexp.MustCompile(`^\s*\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\]\s*(?:\n|$)`)

var alertLabels = map[string]string{
	"NOTE":      "Note",
	"TIP":       "Tip",
	"IMPORTANT": "Important",
	"WARNING":   "Warning",
	"CAUTION":   "Caution",
}

func (c *renderContext) upgradeGitHubAlert(bq *html.Node) {
	var firstP *html.Node
	for ch := bq.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type == html.ElementNode && strings.EqualFold(ch.Data, "p") {
			firstP = ch
			break
		}
	}
	if firstP == nil || firstP.FirstChild == nil || firstP.FirstChild.Type != html.TextNode {
		return
	}
	text := firstP.FirstChild.Data
	loc := alertMarkerRE.FindStringSubmatchIndex(text)
	if loc == nil {
		return
	}
	kind := strings.ToUpper(text[loc[2]:loc[3]])
	label := alertLabels[kind]
	remaining := text[loc[1]:]
	firstP.FirstChild.Data = remaining

	// Remove empty leading <br> or empty <p> after stripping marker.
	if strings.TrimSpace(firstP.FirstChild.Data) == "" {
		next := firstP.FirstChild.NextSibling
		firstP.RemoveChild(firstP.FirstChild)
		if next != nil && next.Type == html.ElementNode && strings.EqualFold(next.Data, "br") {
			firstP.RemoveChild(next)
		}
		if firstP.FirstChild == nil {
			bq.RemoveChild(firstP)
		}
	}

	bq.Data = "div"
	bq.DataAtom = atom.Div
	bq.Attr = []html.Attribute{
		{Key: "class", Val: "md-alert md-alert-" + strings.ToLower(kind)},
	}

	title := &html.Node{
		Type:     html.ElementNode,
		DataAtom: atom.Div,
		Data:     "div",
		Attr:     []html.Attribute{{Key: "class", Val: "md-alert-title"}},
	}
	title.AppendChild(&html.Node{Type: html.TextNode, Data: label})
	bq.InsertBefore(title, bq.FirstChild)
}

func (c *renderContext) upgradeCodeBlock(parent, pre *html.Node) bool {
	var code *html.Node
	for ch := pre.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type == html.ElementNode && strings.EqualFold(ch.Data, "code") {
			code = ch
			break
		}
	}
	if code == nil {
		return false
	}

	lang := "code"
	for _, cls := range strings.Fields(getAttr(code, "class")) {
		if strings.HasPrefix(strings.ToLower(cls), "language-") {
			if candidate := strings.TrimSpace(cls[len("language-"):]); candidate != "" {
				lang = candidate
			}
			break
		}
	}

	isMermaid := strings.EqualFold(lang, "mermaid")
	wrapperClass := "md-code-block"
	if isMermaid {
		wrapperClass = "md-code-block md-mermaid-block"
	}

	wrapper := &html.Node{
		Type:     html.ElementNode,
		DataAtom: atom.Div,
		Data:     "div",
		Attr:     []html.Attribute{{Key: "class", Val: wrapperClass}},
	}
	header := &html.Node{
		Type:     html.ElementNode,
		DataAtom: atom.Div,
		Data:     "div",
		Attr:     []html.Attribute{{Key: "class", Val: "md-code-header"}},
	}
	langSpan := &html.Node{
		Type:     html.ElementNode,
		DataAtom: atom.Span,
		Data:     "span",
		Attr:     []html.Attribute{{Key: "class", Val: "md-code-lang"}},
	}
	langSpan.AppendChild(&html.Node{Type: html.TextNode, Data: lang})
	header.AppendChild(langSpan)

	actions := &html.Node{
		Type:     html.ElementNode,
		DataAtom: atom.Div,
		Data:     "div",
		Attr:     []html.Attribute{{Key: "class", Val: "md-code-actions"}},
	}
	if isMermaid {
		toggleBtn := &html.Node{
			Type:     html.ElementNode,
			DataAtom: atom.Span,
			Data:     "span",
			Attr: []html.Attribute{
				{Key: "class", Val: "md-code-action md-mermaid-toggle"},
				{Key: "role", Val: "button"},
				{Key: "tabindex", Val: "0"},
			},
		}
		toggleBtn.AppendChild(&html.Node{Type: html.TextNode, Data: "源码"})
		expandBtn := &html.Node{
			Type:     html.ElementNode,
			DataAtom: atom.Span,
			Data:     "span",
			Attr: []html.Attribute{
				{Key: "class", Val: "md-code-action md-mermaid-expand"},
				{Key: "role", Val: "button"},
				{Key: "tabindex", Val: "0"},
			},
		}
		expandBtn.AppendChild(&html.Node{Type: html.TextNode, Data: "放大"})
		actions.AppendChild(toggleBtn)
		actions.AppendChild(expandBtn)
	}
	copyBtn := &html.Node{
		Type:     html.ElementNode,
		DataAtom: atom.Span,
		Data:     "span",
		Attr: []html.Attribute{
			{Key: "class", Val: "md-code-copy"},
			{Key: "role", Val: "button"},
			{Key: "tabindex", Val: "0"},
		},
	}
	copyBtn.AppendChild(&html.Node{Type: html.TextNode, Data: "复制"})
	actions.AppendChild(copyBtn)
	header.AppendChild(actions)

	parent.InsertBefore(wrapper, pre)
	parent.RemoveChild(pre)
	wrapper.AppendChild(header)
	if isMermaid {
		stage := &html.Node{
			Type:     html.ElementNode,
			DataAtom: atom.Div,
			Data:     "div",
			Attr:     []html.Attribute{{Key: "class", Val: "md-mermaid-stage"}},
		}
		stage.AppendChild(&html.Node{Type: html.TextNode, Data: "正在渲染图表…"})
		wrapper.AppendChild(stage)
	}
	wrapper.AppendChild(pre)
	return true
}

func (c *renderContext) enhanceTable(parent, table *html.Node) {
	if layout := analyzeHTMLTable(table); layout != nil {
		applyTableLayout(table, layout)
	}
	frame := &html.Node{
		Type:     html.ElementNode,
		DataAtom: atom.Div,
		Data:     "div",
		Attr:     []html.Attribute{{Key: "class", Val: "md-table-frame"}},
	}
	wrap := &html.Node{
		Type:     html.ElementNode,
		DataAtom: atom.Div,
		Data:     "div",
		Attr:     []html.Attribute{{Key: "class", Val: "md-table-wrap"}},
	}
	parent.InsertBefore(frame, table)
	parent.RemoveChild(table)
	wrap.AppendChild(table)
	frame.AppendChild(wrap)
}

func (c *renderContext) resolveSrcSet(raw string) string {
	var parts []string
	for _, item := range strings.Split(raw, ",") {
		fields := strings.Fields(strings.TrimSpace(item))
		if len(fields) == 0 {
			continue
		}
		resolved := c.resolveMediaURL(fields[0])
		if resolved == "" {
			continue
		}
		if len(fields) > 1 {
			parts = append(parts, resolved+" "+strings.Join(fields[1:], " "))
		} else {
			parts = append(parts, resolved)
		}
	}
	return strings.Join(parts, ", ")
}

var safeDataImageRE = regexp.MustCompile(`(?i)^data:image/(png|jpeg|jpg|gif|webp|avif|bmp|x-icon|svg\+xml)(?:;charset=[^;,]+)?(?:;base64)?,`)

func (c *renderContext) resolveMediaURL(raw string) string {
	val := strings.TrimSpace(raw)
	if val == "" {
		return ""
	}
	if safeDataImageRE.MatchString(val) {
		return val
	}
	if strings.HasPrefix(val, "//") {
		return "https:" + val
	}
	lower := strings.ToLower(val)
	if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") {
		return val
	}
	if rel, frag, ok := resolveWorkspacePath(c.opts.DocumentPath, c.opts.RootPath, val, c.opts.AllowHostPaths); ok {
		return "lever-ws://file?path=" + encodeQueryValue(rel) + frag
	}
	return ""
}

func (c *renderContext) resolveLinkURL(raw string) string {
	val := strings.TrimSpace(raw)
	if val == "" {
		return ""
	}
	if strings.HasPrefix(val, "#") {
		return val
	}
	if strings.HasPrefix(val, "//") {
		return "https:" + val
	}
	lower := strings.ToLower(val)
	if strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "http://") ||
		strings.HasPrefix(lower, "mailto:") ||
		strings.HasPrefix(lower, "tel:") {
		return val
	}
	if rel, frag, ok := resolveWorkspacePath(c.opts.DocumentPath, c.opts.RootPath, val, c.opts.AllowHostPaths); ok {
		out := "lever-ws-link://open?path=" + encodeQueryValue(rel)
		if frag != "" {
			out += "&fragment=" + encodeQueryValue(strings.TrimPrefix(frag, "#"))
		}
		return out
	}
	return ""
}

var schemePrefixRE = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*:`)
var lineSuffixRE = regexp.MustCompile(`:(\d+)(?::(\d+))?(?:-\d+(?::\d+)?)?$`)

// resolveWorkspacePath resolves a Markdown/HTML path relative to docPath within
// rootPath, rejecting traversal outside the workspace root and unsafe schemes.
// When allowHost is true, explicit host paths (file://, sandbox:, ~/, Windows
// drive paths) and paths inside host documents (absolute/home docPath) resolve
// to normalized host paths for read-only peer host preview.
func resolveWorkspacePath(docPath, rootPath, raw string, allowHost bool) (string, string, bool) {
	val := strings.TrimSpace(raw)
	if val == "" || strings.HasPrefix(val, "#") || strings.HasPrefix(val, "//") {
		return "", "", false
	}

	frag := ""
	if idx := strings.IndexByte(val, '#'); idx >= 0 {
		frag = val[idx:]
		val = val[:idx]
	}
	if idx := strings.IndexByte(val, '?'); idx >= 0 {
		val = val[:idx]
	}
	if val == "" {
		return "", "", false
	}

	if m := lineSuffixRE.FindStringSubmatchIndex(val); m != nil {
		lineNum := val[m[2]:m[3]]
		trimmed := val[:m[0]]
		lowerTrimmed := strings.ToLower(trimmed)
		if trimmed != "" &&
			(strings.ContainsAny(trimmed, "/\\.") || strings.HasPrefix(lowerTrimmed, "file:") || strings.HasPrefix(lowerTrimmed, "sandbox:")) &&
			!strings.HasPrefix(lowerTrimmed, "javascript:") &&
			!strings.HasPrefix(lowerTrimmed, "data:") &&
			!strings.HasPrefix(lowerTrimmed, "vbscript:") {
			val = trimmed
			if frag == "" {
				frag = "#L" + lineNum
			}
		}
	}

	explicitLocal := false
	lower := strings.ToLower(val)
	switch {
	case strings.HasPrefix(lower, "file://"):
		explicitLocal = true
		u, err := url.Parse(val)
		if err != nil || (u.Host != "" && !strings.EqualFold(u.Host, "localhost")) {
			return "", "", false
		}
		val = u.Path
		if len(val) >= 4 && val[0] == '/' && isWinDrivePath(val[1:]) {
			val = val[1:]
		}
	case strings.HasPrefix(lower, "sandbox:"):
		explicitLocal = true
		val = strings.TrimPrefix(val[len("sandbox:"):], "//")
	case schemePrefixRE.MatchString(val):
		// Allow Windows drive paths (e.g. C:/foo/bar.png).
		if isWinDrivePath(val) {
			explicitLocal = true
		} else {
			return "", "", false
		}
	}

	if unescaped, err := url.PathUnescape(val); err == nil {
		val = unescaped
	}
	val = strings.ReplaceAll(val, "\\", "/")
	if strings.HasPrefix(val, "//") || hasControlRune(val) {
		return "", "", false
	}

	cleanDocHost := strings.ReplaceAll(strings.TrimSpace(docPath), "\\", "/")
	if allowHost && isHostMarkdownPath(cleanDocHost) {
		if isHostMarkdownPath(val) {
			norm, ok := normalizeHostMarkdownPath(val)
			return norm, frag, ok
		}
		joined, ok := joinHostDocumentRelative(cleanDocHost, val)
		return joined, frag, ok
	}

	// Check if path points inside the host workspace rootPath.
	if cleanRoot := normalizeHostRoot(rootPath); cleanRoot != "" {
		if rel, matched := trimHostRootPrefix(val, cleanRoot); matched {
			cleanRel, ok := normalizeRelativeSegments("", rel)
			return cleanRel, frag, ok
		}
	}
	if explicitLocal || val == "~" || strings.HasPrefix(val, "~/") {
		if allowHost {
			norm, ok := normalizeHostMarkdownPath(val)
			return norm, frag, ok
		}
		return "", "", false
	}

	baseDir := ""
	if !strings.HasPrefix(val, "/") {
		cleanDoc := strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(docPath, "\\", "/")), "/")
		if dir := path.Dir(cleanDoc); dir != "." && dir != "/" {
			baseDir = dir
		}
	}
	cleanRel, ok := normalizeRelativeSegments(baseDir, val)
	return cleanRel, frag, ok
}

func isWinDrivePath(s string) bool {
	return len(s) >= 3 &&
		((s[0] >= 'a' && s[0] <= 'z') || (s[0] >= 'A' && s[0] <= 'Z')) &&
		s[1] == ':' && (s[2] == '/' || s[2] == '\\')
}

func isHostMarkdownPath(s string) bool {
	return strings.HasPrefix(s, "/") || s == "~" || strings.HasPrefix(s, "~/") || isWinDrivePath(s)
}

func hasControlRune(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func normalizeHostMarkdownPath(target string) (string, bool) {
	if target == "" || strings.HasPrefix(target, "//") || hasControlRune(target) {
		return "", false
	}
	if target == "~" {
		return "~", true
	}
	if strings.HasPrefix(target, "~/") {
		var parts []string
		for _, seg := range strings.Split(target[2:], "/") {
			if seg == "" || seg == "." {
				continue
			}
			if seg == ".." {
				if len(parts) == 0 {
					return "", false
				}
				parts = parts[:len(parts)-1]
				continue
			}
			parts = append(parts, seg)
		}
		if len(parts) == 0 {
			return "~", true
		}
		return "~/" + strings.Join(parts, "/"), true
	}
	if isWinDrivePath(target) {
		drive := target[:2]
		var parts []string
		for _, seg := range strings.Split(target[2:], "/") {
			if seg == "" || seg == "." {
				continue
			}
			if seg == ".." {
				if len(parts) == 0 {
					return "", false
				}
				parts = parts[:len(parts)-1]
				continue
			}
			parts = append(parts, seg)
		}
		if len(parts) == 0 {
			return drive + "/", true
		}
		return drive + "/" + strings.Join(parts, "/"), true
	}
	if strings.HasPrefix(target, "/") {
		return path.Clean(target), true
	}
	return "", false
}

func joinHostDocumentRelative(docPath, rel string) (string, bool) {
	normDoc, ok := normalizeHostMarkdownPath(docPath)
	if !ok {
		return "", false
	}
	var base string
	if normDoc == "~" || normDoc == "/" || (len(normDoc) == 3 && isWinDrivePath(normDoc)) {
		base = normDoc
	} else if slash := strings.LastIndexByte(normDoc, '/'); slash == 0 {
		base = "/"
	} else if slash > 0 {
		prefix := normDoc[:slash]
		if len(prefix) == 2 && prefix[1] == ':' {
			base = prefix + "/"
		} else {
			base = prefix
		}
	} else {
		return "", false
	}
	if strings.HasSuffix(base, "/") {
		return normalizeHostMarkdownPath(base + rel)
	}
	return normalizeHostMarkdownPath(base + "/" + rel)
}

func normalizeHostRoot(rootPath string) string {
	r := strings.TrimSpace(strings.ReplaceAll(rootPath, "\\", "/"))
	if r == "" {
		return ""
	}
	return strings.TrimRight(r, "/")
}

func trimHostRootPrefix(candidate, cleanRoot string) (string, bool) {
	if !strings.HasPrefix(candidate, "/") && !(len(candidate) >= 3 && candidate[1] == ':' && candidate[2] == '/') {
		return "", false
	}
	normCand := path.Clean(candidate)
	if len(cleanRoot) >= 2 && cleanRoot[1] == ':' {
		prefix := strings.ToLower(cleanRoot) + "/"
		if strings.HasPrefix(strings.ToLower(normCand), prefix) {
			return normCand[len(prefix):], true
		}
		return "", false
	}
	prefix := cleanRoot + "/"
	if strings.HasPrefix(normCand, prefix) {
		return normCand[len(prefix):], true
	}
	return "", false
}

func normalizeRelativeSegments(baseDir, target string) (string, bool) {
	var parts []string
	if baseDir != "" {
		for _, seg := range strings.Split(baseDir, "/") {
			if seg != "" && seg != "." {
				parts = append(parts, seg)
			}
		}
	}
	for _, seg := range strings.Split(target, "/") {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			if len(parts) == 0 {
				return "", false
			}
			parts = parts[:len(parts)-1]
			continue
		}
		parts = append(parts, seg)
	}
	if len(parts) == 0 {
		return "", false
	}
	return strings.Join(parts, "/"), true
}

func encodeQueryValue(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}

func hasAttr(attrs []html.Attribute, key string) bool {
	for _, a := range attrs {
		if strings.EqualFold(a.Key, key) {
			return true
		}
	}
	return false
}

func getAttr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

func extractNodeText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(cur *html.Node) {
		if cur.Type == html.TextNode {
			b.WriteString(cur.Data)
		}
		for ch := cur.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(n)
	return b.String()
}
