package app

import (
	"bytes"
	"context"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"golang.org/x/net/html"

	"lever/internal/markdownpreview"
	"lever/internal/model"
	"lever/internal/store"
)

const (
	defaultMessageSearchLimit = 40
	maxMessageSearchLimit     = 100
	maxPreviewParagraphBytes  = 4096
)

var searchMarkdown = goldmark.New(goldmark.WithExtensions(markdownpreview.GFM))

// MessageSearchOptions configures full-text message search across conversations.
type MessageSearchOptions struct {
	Query           string
	AgentID         string
	ChatID          string
	Kind            string
	Limit           int
	BeforePosition  int64
	IncludeArchived bool
	// AllowChat, when non-nil, filters visible chats BEFORE limit truncation so
	// unexposed or localOnly chats never crowd out visible matches.
	AllowChat func(chatID string) bool
}

// SearchMessages returns the newest matching turns with one snippet per turn.
// A Chat also covers the comparison replies shown in its timeline. A non-empty
// kind keeps only main, topic, or comparison conversations.
func (a *App) SearchMessages(ctx context.Context, query, agentID, chatID, kind string) ([]model.MessageMatch, error) {
	return a.SearchMessagesWithOptions(ctx, MessageSearchOptions{
		Query:   query,
		AgentID: agentID,
		ChatID:  chatID,
		Kind:    kind,
	})
}

// SearchMessagesWithOptions executes full-text message search with multi-term
// AND matching, optional cursor/limit/archive controls, and pre-truncation
// chat visibility filtering.
func (a *App) SearchMessagesWithOptions(ctx context.Context, opts MessageSearchOptions) ([]model.MessageMatch, error) {
	matches := []model.MessageMatch{}
	query := strings.TrimSpace(opts.Query)
	if query == "" {
		return matches, nil
	}
	if !utf8.ValidString(query) || utf8.RuneCountInString(query) > 256 {
		return nil, invalid("Search query must be valid UTF-8 and at most 256 characters")
	}
	switch opts.Kind {
	case "", "main", "topic", "comparison":
	default:
		return nil, invalid("Message kind must be main, topic, or comparison")
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = defaultMessageSearchLimit
	} else if limit > maxMessageSearchLimit {
		limit = maxMessageSearchLimit
	}

	parsed := store.ParseSearchQuery(query, false)
	if len(parsed.Matchers) == 0 {
		return matches, nil
	}

	// Emit at most one snippet per turn, and show a shared comparison prompt once.
	seenRuns := map[string]bool{}
	prompts := map[string]bool{}
	err := a.Store.WalkSearchableMessages(ctx, store.MessageSearchFilter{
		Query:              query,
		AgentID:            opts.AgentID,
		ChatID:             opts.ChatID,
		IncludeComparisons: true,
		IncludeArchived:    opts.IncludeArchived,
		Kind:               opts.Kind,
		BeforePosition:     opts.BeforePosition,
	}, func(message store.IndexedMessage) (bool, error) {
		if seenRuns[message.RunID] {
			return true, nil
		}
		if opts.AllowChat != nil && !opts.AllowChat(message.ChatID) {
			return true, nil
		}
		ok, spans := parsed.MatchesAll(message.Text)
		if !ok {
			return true, nil
		}
		if message.ComparisonID != "" && message.ItemID == "" {
			if prompts[message.ComparisonID] {
				seenRuns[message.RunID] = true
				return true, nil
			}
			prompts[message.ComparisonID] = true
		}
		seenRuns[message.RunID] = true

		anchor := primaryHitSpan(spans)
		start, end := messageSnippetBounds(message.Text, anchor[:])
		snippet := message.Text[start:end]
		if start > 0 {
			snippet = "…" + snippet
		}
		if end < len(message.Text) {
			snippet += "…"
		}
		result := model.MessageMatch{
			AgentID:   message.AgentID,
			ChatID:    message.ChatID,
			RunID:     message.RunID,
			CreatedAt: message.CreatedAt,
			Text:      snippet,
			Preview:   markdownSearchPreviewQuery(message.Text, parsed),
		}
		if message.SessionKind == "topic" {
			result.TopicID = message.SessionID
		}
		matches = append(matches, result)
		return len(matches) < limit, nil
	})
	if err == nil {
		model.SortMessageMatchesNewestFirst(matches)
	}
	return matches, err
}

func primaryHitSpan(spans [][2]int) [2]int {
	if len(spans) == 0 {
		return [2]int{}
	}
	best := spans[0]
	for _, s := range spans[1:] {
		if s[0] < best[0] {
			best = s
		}
	}
	return best
}

func messageSnippetBounds(text string, hit []int) (int, int) {
	return contextTextEnd(text, 0, max(0, hit[0]-80)), contextTextEnd(text, hit[1], 140)
}

// extractPreviewWindow isolates the paragraph(s) around anchor so long messages
// (tens or hundreds of KB) never pay for full-document Markdown rendering.
func extractPreviewWindow(source string, anchor [2]int) string {
	if len(source) <= maxPreviewParagraphBytes {
		return source
	}
	half := maxPreviewParagraphBytes / 2
	start := max(0, anchor[0]-half)
	if start > 0 {
		if para := strings.LastIndex(source[:anchor[0]], "\n\n"); para >= start {
			start = para + 2
		} else if nl := strings.IndexByte(source[start:anchor[0]], '\n'); nl >= 0 {
			start += nl + 1
		} else {
			start = contextTextEnd(source, 0, start)
		}
	}
	end := min(len(source), anchor[1]+half)
	if end < len(source) {
		if para := strings.Index(source[anchor[1]:end], "\n\n"); para >= 0 {
			end = anchor[1] + para
		} else {
			end = contextTextEnd(source, anchor[1], end-anchor[1])
		}
	}
	if start >= end {
		return source
	}
	return source[start:end]
}

// markdownSearchPreview renders a single-pattern preview (preserved for tests).
func markdownSearchPreview(source string, match *regexp.Regexp) []model.MessageMatchPart {
	return markdownSearchPreviewQuery(source, store.ParsedSearchQuery{Matchers: []*regexp.Regexp{match}})
}

// markdownSearchPreviewQuery renders the local paragraph window around the match
// so clipped previews preserve inline emphasis, code, and links while keeping
// rendering O(window) instead of O(full document). All matched terms are highlighted.
func markdownSearchPreviewQuery(source string, q store.ParsedSearchQuery) []model.MessageMatchPart {
	if len(q.Matchers) == 0 {
		return nil
	}
	window := source
	if len(source) > maxPreviewParagraphBytes {
		if ok, spans := q.MatchesAll(source); ok {
			window = extractPreviewWindow(source, primaryHitSpan(spans))
		} else if loc := q.Matchers[0].FindStringIndex(source); loc != nil {
			window = extractPreviewWindow(source, [2]int{loc[0], loc[1]})
		}
	}
	var rendered bytes.Buffer
	if err := searchMarkdown.Convert([]byte(window), &rendered); err != nil {
		return nil
	}
	type span struct {
		start, end int
		tags       []string
	}
	var text strings.Builder
	var spans []span
	var tags []string
	var space bool
	appendText := func(value string) {
		start := text.Len()
		for _, char := range value {
			if unicode.IsSpace(char) {
				if text.Len() > 0 && !space {
					text.WriteByte(' ')
					space = true
				}
				continue
			}
			text.WriteRune(char)
			space = false
		}
		if text.Len() > start {
			spans = append(spans, span{start, text.Len(), slices.Clone(tags)})
		}
	}
	tokens := html.NewTokenizer(&rendered)
	for kind := tokens.Next(); kind != html.ErrorToken; kind = tokens.Next() {
		switch kind {
		case html.TextToken:
			appendText(string(tokens.Text()))
		case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken:
			token := tokens.Token()
			switch token.Data {
			case "strong", "em", "del", "code", "a":
				if kind == html.StartTagToken {
					tags = append(tags, token.Data)
				} else if kind == html.EndTagToken && len(tags) > 0 {
					tags = tags[:len(tags)-1]
				}
			case "br", "hr", "td", "th":
				appendText(" ")
			case "img":
				for _, attr := range token.Attr {
					if attr.Key == "alt" {
						appendText(attr.Val)
					}
				}
			}
		}
	}
	visible := strings.TrimSuffix(text.String(), " ")
	var rawHits [][2]int
	for _, re := range q.Matchers {
		loc := re.FindStringIndex(visible)
		if loc == nil {
			// A literal search can also hit markup, such as a link destination.
			return nil
		}
		rawHits = append(rawHits, [2]int{loc[0], loc[1]})
	}
	if len(rawHits) == 0 {
		return nil
	}
	anchor := primaryHitSpan(rawHits)
	start, end := messageSnippetBounds(visible, anchor[:])

	// Collect all occurrences of all matched terms inside [start, end) and merge overlaps.
	var highlights [][2]int
	windowText := visible[start:end]
	for _, re := range q.Matchers {
		for _, loc := range re.FindAllStringIndex(windowText, 8) {
			highlights = append(highlights, [2]int{start + loc[0], start + loc[1]})
		}
	}
	slices.SortFunc(highlights, func(a, b [2]int) int {
		if a[0] != b[0] {
			return a[0] - b[0]
		}
		return a[1] - b[1]
	})
	merged := highlights[:0]
	for _, h := range highlights {
		if len(merged) > 0 && h[0] <= merged[len(merged)-1][1] {
			if h[1] > merged[len(merged)-1][1] {
				merged[len(merged)-1][1] = h[1]
			}
			continue
		}
		merged = append(merged, h)
	}

	var parts []model.MessageMatchPart
	appendPart := func(from, to int, tags []string, highlight bool) {
		if from < to {
			parts = append(parts, model.MessageMatchPart{Text: visible[from:to], Tags: tags, Highlight: highlight})
		}
	}
	if start > 0 || window != source {
		parts = append(parts, model.MessageMatchPart{Text: "…"})
	}
	for _, sp := range spans {
		from, to := max(start, sp.start), min(end, sp.end)
		if from >= to {
			continue
		}
		cursor := from
		for _, h := range merged {
			if h[1] <= cursor {
				continue
			}
			if h[0] >= to {
				break
			}
			if h[0] > cursor {
				appendPart(cursor, h[0], sp.tags, false)
			}
			hiEnd := min(to, h[1])
			appendPart(max(cursor, h[0]), hiEnd, sp.tags, true)
			cursor = hiEnd
		}
		if cursor < to {
			appendPart(cursor, to, sp.tags, false)
		}
	}
	if end < len(visible) {
		parts = append(parts, model.MessageMatchPart{Text: "…"})
	}
	return parts
}

var puaMarkerRe = regexp.MustCompile(`\x{e200}[^\x{e201}]*\x{e201}`)

func stripPUAMarkers(text string) string {
	if !strings.ContainsRune(text, '\uE200') {
		return text
	}
	return puaMarkerRe.ReplaceAllString(text, "")
}

func isMarkdownBlockTag(tag string) bool {
	switch tag {
	case "p", "div", "li", "ul", "ol", "blockquote", "pre",
		"h1", "h2", "h3", "h4", "h5", "h6",
		"tr", "td", "th", "br", "hr",
		"section", "article", "table", "thead", "tbody", "dt", "dd":
		return true
	default:
		return false
	}
}

func countVisibleMarkdownMatches(source string, match *regexp.Regexp) int {
	cleaned := strings.TrimSpace(stripPUAMarkers(source))
	if cleaned == "" {
		return 0
	}
	// Fast path: if the raw Markdown doesn't contain a match (and has no HTML
	// entities or backslash escapes that could decode into one), skip Goldmark.
	if match.FindStringIndex(cleaned) == nil && !strings.ContainsAny(cleaned, "&\\") {
		return 0
	}
	var rendered bytes.Buffer
	if err := searchMarkdown.Convert([]byte(cleaned), &rendered); err != nil {
		return len(match.FindAllStringIndex(cleaned, -1))
	}
	total := 0
	var buf strings.Builder
	var space bool
	preDepth := 0
	flush := func() {
		if buf.Len() == 0 {
			return
		}
		segment := buf.String()
		if preDepth == 0 {
			segment = strings.TrimSpace(segment)
		}
		if segment != "" {
			total += len(match.FindAllStringIndex(segment, -1))
		}
		buf.Reset()
		space = false
	}
	appendCollapsed := func(value string) {
		for _, char := range value {
			if unicode.IsSpace(char) {
				if buf.Len() > 0 && !space {
					buf.WriteByte(' ')
					space = true
				}
				continue
			}
			buf.WriteRune(char)
			space = false
		}
	}
	tokens := html.NewTokenizer(&rendered)
	for kind := tokens.Next(); kind != html.ErrorToken; kind = tokens.Next() {
		switch kind {
		case html.TextToken:
			text := string(tokens.Text())
			if preDepth > 0 {
				for i, line := range strings.Split(text, "\n") {
					if i > 0 {
						flush()
					}
					buf.WriteString(line)
				}
			} else {
				appendCollapsed(text)
			}
		case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken:
			token := tokens.Token()
			if token.Data == "pre" {
				flush()
				if kind == html.StartTagToken {
					preDepth++
				} else if kind == html.EndTagToken && preDepth > 0 {
					preDepth--
				}
				continue
			}
			if isMarkdownBlockTag(token.Data) {
				flush()
				continue
			}
			if token.Data == "img" {
				for _, attr := range token.Attr {
					if attr.Key == "alt" && attr.Val != "" {
						appendCollapsed(attr.Val)
					}
				}
			}
		}
	}
	flush()
	return total
}

func countRunVisibleMatches(run model.Run, match *regexp.Regexp, includeUser bool) int {
	run.DeferCompletedSteps()
	total := 0
	if includeUser && len(run.DelegationReceipts) == 0 && strings.TrimSpace(run.Input) != "" {
		total += countVisibleMarkdownMatches(run.Input, match)
	}
	for _, item := range run.Items {
		switch {
		case item.Kind == "user" && item.Message != nil:
			total += countVisibleMarkdownMatches(item.Message.Input, match)
		case item.Kind == "text":
			total += countVisibleMarkdownMatches(item.Text, match)
		}
	}
	return total
}

func countTopicSourceMatches(source *model.TopicSource, match *regexp.Regexp) int {
	if source == nil {
		return 0
	}
	total := 0
	if strings.TrimSpace(source.Message.Input) != "" {
		total += countVisibleMarkdownMatches(source.Message.Input, match)
	}
	for _, item := range source.Items {
		switch {
		case item.Kind == "user" && item.Message != nil:
			total += countVisibleMarkdownMatches(item.Message.Input, match)
		case item.Kind == "text":
			total += countVisibleMarkdownMatches(item.Text, match)
		}
	}
	return total
}

func countTopicCardVisibleMatches(root model.Run, previewRuns []model.Run, replyCount int, match *regexp.Regexp) int {
	total := 0
	if strings.TrimSpace(root.Input) != "" {
		total += countVisibleMarkdownMatches(root.Input, match)
	}
	bySeq := make(map[int64]model.Run, len(previewRuns)+1)
	if !root.Superseded {
		bySeq[root.Sequence] = root
	}
	for _, run := range previewRuns {
		bySeq[run.Sequence] = run
	}
	runs := make([]model.Run, 0, len(bySeq))
	for _, run := range bySeq {
		runs = append(runs, run)
	}
	slices.SortFunc(runs, func(a, b model.Run) int {
		if a.Sequence < b.Sequence {
			return -1
		}
		if a.Sequence > b.Sequence {
			return 1
		}
		return 0
	})
	fetchedReplies := 0
	for _, run := range runs {
		if run.ID != root.ID && run.Status != "queued" && run.Status != "steering" && run.Status != "steered" && run.Status != "cancelled" {
			fetchedReplies++
		}
	}
	skipRoot := replyCount > fetchedReplies
	type previewEntry struct {
		user bool
		text string
	}
	var items []previewEntry
	for _, run := range runs {
		if skipRoot && run.ID == root.ID {
			continue
		}
		run.DeferCompletedSteps()
		if run.ID != root.ID && strings.TrimSpace(run.Input) != "" {
			items = append(items, previewEntry{user: true, text: run.Input})
		}
		for _, item := range run.Items {
			if item.Kind == "user" && item.Message != nil && strings.TrimSpace(item.Message.Input) != "" {
				items = append(items, previewEntry{user: true, text: item.Message.Input})
			} else if item.Kind == "text" && strings.TrimSpace(item.Text) != "" {
				if len(items) > 0 && !items[len(items)-1].user {
					items[len(items)-1].text += "\n" + item.Text
				} else {
					items = append(items, previewEntry{user: false, text: item.Text})
				}
			}
		}
	}
	const maxPreviewItems = 5
	if len(items) > maxPreviewItems {
		items = items[len(items)-maxPreviewItems:]
	}
	for _, item := range items {
		total += countVisibleMarkdownMatches(item.text, match)
	}
	return total
}

// FindConversationMatches returns chronological in-conversation text matches for
// either a single session (Topic) or a Chat's main timeline.
func (a *App) FindConversationMatches(ctx context.Context, query, chatID, sessionID string) ([]model.ConversationFindMatch, error) {
	matches := []model.ConversationFindMatch{}
	if (chatID == "" && sessionID == "") || (chatID != "" && sessionID != "") {
		return nil, invalid("Provide either chatId or sessionId")
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return matches, nil
	}
	if !utf8.ValidString(query) || utf8.RuneCountInString(query) > 256 {
		return nil, invalid("Search query must be valid UTF-8 and at most 256 characters")
	}
	match := regexp.MustCompile("(?i)" + regexp.QuoteMeta(query))
	const maxEntries = 500

	if sessionID != "" {
		candidates, err := a.Store.SessionFindCandidates(ctx, sessionID, query)
		if err != nil {
			return nil, err
		}
		if count := countTopicSourceMatches(candidates.Source, match); count > 0 {
			matches = append(matches, model.ConversationFindMatch{
				EntryID:  candidates.Source.Message.ID,
				AnchorID: candidates.FirstRunID,
				Count:    count,
			})
		}
		for _, run := range candidates.Runs {
			if len(matches) >= maxEntries {
				break
			}
			if run.Superseded {
				continue
			}
			if count := countRunVisibleMatches(run, match, true); count > 0 {
				matches = append(matches, model.ConversationFindMatch{
					EntryID: run.ID,
					Count:   count,
				})
			}
		}
		return matches, nil
	}

	candidates, err := a.Store.ChatFindCandidates(ctx, chatID, query)
	if err != nil {
		return nil, err
	}
	for _, item := range candidates {
		if len(matches) >= maxEntries {
			break
		}
		switch item.Kind {
		case "main":
			if item.Run == nil {
				continue
			}
			if count := countRunVisibleMatches(*item.Run, match, true); count > 0 {
				matches = append(matches, model.ConversationFindMatch{
					EntryID: item.Run.ID,
					Count:   count,
				})
			}
		case "topic":
			if item.Run == nil {
				continue
			}
			if count := countTopicCardVisibleMatches(*item.Run, item.PreviewRuns, item.ReplyCount, match); count > 0 {
				matches = append(matches, model.ConversationFindMatch{
					EntryID: item.Run.ID,
					Count:   count,
				})
			}
		case "comparison":
			if item.Comparison == nil {
				continue
			}
			promptCount := 0
			if strings.TrimSpace(item.Comparison.Message.Input) != "" {
				promptCount = countVisibleMarkdownMatches(item.Comparison.Message.Input, match)
			}
			total := promptCount
			firstReplySession := ""
			for _, run := range item.CompRuns {
				c := countRunVisibleMatches(run, match, false)
				if c > 0 {
					if firstReplySession == "" {
						firstReplySession = run.SessionID
					}
					total += c
				}
			}
			if total > 0 {
				m := model.ConversationFindMatch{
					EntryID: item.Comparison.ID,
					Count:   total,
				}
				if promptCount == 0 && firstReplySession != "" {
					m.SubSessionID = firstReplySession
				}
				matches = append(matches, m)
			}
		}
	}
	return matches, nil
}
