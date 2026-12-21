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

var searchMarkdown = goldmark.New(goldmark.WithExtensions(markdownpreview.GFM))

// SearchMessages returns the newest matching turns with one snippet per turn.
// A Chat also covers the comparison replies shown in its timeline. A non-empty
// kind keeps only main, topic, or comparison conversations.
func (a *App) SearchMessages(ctx context.Context, query, agentID, chatID, kind string) ([]model.MessageMatch, error) {
	matches := []model.MessageMatch{}
	query = strings.TrimSpace(query)
	if query == "" {
		return matches, nil
	}
	if !utf8.ValidString(query) || utf8.RuneCountInString(query) > 256 {
		return nil, invalid("Search query must be valid UTF-8 and at most 256 characters")
	}
	switch kind {
	case "", "main", "topic", "comparison":
	default:
		return nil, invalid("Message kind must be main, topic, or comparison")
	}
	match := regexp.MustCompile("(?i)" + regexp.QuoteMeta(query))
	const limit = 40
	// Emit at most one snippet per turn, and show a shared comparison prompt once.
	seenRuns := map[string]bool{}
	prompts := map[string]bool{}
	chatAgents := map[string]string{}
	err := a.Store.WalkSearchableMessages(ctx, store.MessageSearchFilter{
		Query:              query,
		AgentID:            agentID,
		ChatID:             chatID,
		IncludeComparisons: true,
		Kind:               kind,
	}, func(message store.IndexedMessage) (bool, error) {
		if seenRuns[message.RunID] {
			return true, nil
		}
		hit := match.FindStringIndex(message.Text)
		if hit == nil {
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
		start, end := messageSnippetBounds(message.Text, hit)
		snippet := message.Text[start:end]
		if start > 0 {
			snippet = "…" + snippet
		}
		if end < len(message.Text) {
			snippet += "…"
		}
		resolvedAgent := chatAgents[message.ChatID]
		if resolvedAgent == "" {
			_ = a.Store.DB.QueryRowContext(ctx, "SELECT agent_id FROM chats WHERE id=?", message.ChatID).Scan(&resolvedAgent)
			chatAgents[message.ChatID] = resolvedAgent
		}
		result := model.MessageMatch{
			AgentID:   resolvedAgent,
			ChatID:    message.ChatID,
			RunID:     message.RunID,
			CreatedAt: message.CreatedAt,
			Text:      snippet,
			Preview:   markdownSearchPreview(message.Text, match),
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

func messageSnippetBounds(text string, hit []int) (int, int) {
	return contextTextEnd(text, 0, max(0, hit[0]-80)), contextTextEnd(text, hit[1], 140)
}

// Parse the complete message so a clipped preview can start inside an emphasis
// span or link. Keep only inline formatting and text in a search result.
func markdownSearchPreview(source string, match *regexp.Regexp) []model.MessageMatchPart {
	var rendered bytes.Buffer
	if err := searchMarkdown.Convert([]byte(source), &rendered); err != nil {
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
				} else if kind == html.EndTagToken {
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
	hit := match.FindStringIndex(visible)
	if hit == nil {
		// A literal search can also hit markup, such as a link destination.
		return nil
	}
	start, end := messageSnippetBounds(visible, hit)
	var parts []model.MessageMatchPart
	appendPart := func(from, to int, tags []string, highlight bool) {
		if from < to {
			parts = append(parts, model.MessageMatchPart{Text: visible[from:to], Tags: tags, Highlight: highlight})
		}
	}
	if start > 0 {
		parts = append(parts, model.MessageMatchPart{Text: "…"})
	}
	for _, span := range spans {
		from, to := max(start, span.start), min(end, span.end)
		appendPart(from, min(to, hit[0]), span.tags, false)
		appendPart(max(from, hit[0]), min(to, hit[1]), span.tags, true)
		appendPart(max(from, hit[1]), to, span.tags, false)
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
