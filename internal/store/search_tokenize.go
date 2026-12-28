package store

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxSearchWordRunes  = 48
	maxSearchQueryTerms = 16
	maxDocTokenRepeats  = 4
	maxDocTotalTokens   = 16384
)

// SearchTerm is one parsed unit from a user search query.
type SearchTerm struct {
	Text  string
	Exact bool
}

// ParsedSearchQuery holds normalized query terms and compiled case-insensitive matchers.
type ParsedSearchQuery struct {
	Raw      string
	Terms    []SearchTerm
	Matchers []*regexp.Regexp
}

// isCJKSearchRune reports whether r belongs to a script written without spaces
// between words (Han ideographs, Japanese Hiragana/Katakana, Korean Hangul).
func isCJKSearchRune(r rune) bool {
	if r < 0x1100 {
		return false
	}
	if (r >= 0x4E00 && r <= 0x9FFF) || r == '\u30FC' {
		return true
	}
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
}

func isWordSearchRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.Is(unicode.Mn, r)
}

// TokenizeSearchText turns arbitrary text into space-separated FTS5 index tokens:
//   - Latin/digit runs are lowercased (capped at maxSearchWordRunes) and also
//     split on camelCase / PascalCase / letter-digit transitions so identifier
//     sub-words (e.g. "Messages" inside "SearchMessages") hit FTS5 directly.
//   - CJK runs emit adjacent 2-rune bigrams plus the trailing single rune (or the
//     lone rune for length-1 runs), so 1-char, 2-char, and 3+-char CJK queries
//     all hit the single FTS5 index without full-table scans.
func TokenizeSearchText(text string) string {
	if text == "" {
		return ""
	}
	var out strings.Builder
	out.Grow(min(len(text)*2, 4096))

	counts := make(map[string]int, 64)
	total := 0
	emit := func(tok string) {
		if tok == "" || total >= maxDocTotalTokens {
			return
		}
		if counts[tok] >= maxDocTokenRepeats {
			return
		}
		counts[tok]++
		total++
		if out.Len() > 0 {
			out.WriteByte(' ')
		}
		out.WriteString(tok)
	}

	var wordBuf []rune
	var cjkPrev rune
	cjkLen := 0

	flushWord := func() {
		if len(wordBuf) == 0 {
			return
		}
		full := strings.ToLower(string(wordBuf))
		emit(full)
		if subs := splitIdentifierSubtokens(wordBuf); len(subs) > 1 {
			for _, sub := range subs {
				if sub != full {
					emit(sub)
				}
			}
		}
		wordBuf = wordBuf[:0]
	}

	flushCJK := func() {
		if cjkLen == 0 {
			return
		}
		emit(string(cjkPrev))
		cjkPrev = 0
		cjkLen = 0
	}

	for _, r := range text {
		if total >= maxDocTotalTokens {
			break
		}
		switch {
		case isCJKSearchRune(r):
			flushWord()
			if cjkLen > 0 {
				var pair [2]rune
				pair[0], pair[1] = cjkPrev, r
				emit(string(pair[:]))
			}
			cjkPrev = r
			cjkLen++
		case isWordSearchRune(r):
			flushCJK()
			if len(wordBuf) < maxSearchWordRunes {
				wordBuf = append(wordBuf, r)
			}
		default:
			flushWord()
			flushCJK()
		}
	}
	flushWord()
	flushCJK()
	return out.String()
}

// splitIdentifierSubtokens breaks camelCase / PascalCase / letter-digit runs
// into lowercased sub-words (e.g. "SearchMessages" -> ["search", "messages"],
// "HTTPServer" -> ["http", "server"], "http2Client" -> ["http", "2", "client"]).
func splitIdentifierSubtokens(runes []rune) []string {
	n := len(runes)
	if n < 2 {
		return nil
	}
	var parts []string
	start := 0
	for i := 1; i < n; i++ {
		prev := runes[i-1]
		curr := runes[i]
		if unicode.Is(unicode.Mn, curr) {
			continue
		}
		prevDigit := unicode.IsDigit(prev)
		currDigit := unicode.IsDigit(curr)
		split := false
		switch {
		case prevDigit != currDigit:
			split = true
		case unicode.IsLower(prev) && unicode.IsUpper(curr):
			split = true
		case unicode.IsUpper(prev) && unicode.IsUpper(curr) && i+1 < n && unicode.IsLower(runes[i+1]):
			split = true
		}
		if split {
			parts = append(parts, strings.ToLower(string(runes[start:i])))
			start = i
		}
	}
	if start == 0 {
		return nil
	}
	parts = append(parts, strings.ToLower(string(runes[start:])))
	return parts
}

// ParseSearchQuery splits a user query into whitespace-separated AND terms while
// preserving balanced double-quoted phrases as exact contiguous terms.
// When literal is true (in-conversation find), the entire trimmed query stays a
// single contiguous term so highlights match browser DOM behavior.
func ParseSearchQuery(raw string, literal bool) ParsedSearchQuery {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ParsedSearchQuery{}
	}
	var terms []SearchTerm
	if literal {
		terms = []SearchTerm{{Text: trimmed, Exact: true}}
	} else {
		terms = parseMultiTermQuery(trimmed)
	}
	matchers := make([]*regexp.Regexp, len(terms))
	for i, term := range terms {
		matchers[i] = regexp.MustCompile("(?i)" + regexp.QuoteMeta(term.Text))
	}
	return ParsedSearchQuery{
		Raw:      trimmed,
		Terms:    terms,
		Matchers: matchers,
	}
}

func parseMultiTermQuery(s string) []SearchTerm {
	var terms []SearchTerm
	var buf strings.Builder
	i := 0
	flush := func(exact bool) {
		val := strings.TrimSpace(buf.String())
		buf.Reset()
		if val == "" || len(terms) >= maxSearchQueryTerms {
			return
		}
		terms = append(terms, SearchTerm{Text: val, Exact: exact})
	}
	for i < len(s) && len(terms) < maxSearchQueryTerms {
		r, size := utf8.DecodeRuneInString(s[i:])
		if unicode.IsSpace(r) {
			flush(false)
			i += size
			continue
		}
		if r == '"' && buf.Len() == 0 {
			if closeIdx := strings.IndexByte(s[i+1:], '"'); closeIdx >= 0 {
				phrase := strings.TrimSpace(s[i+1 : i+1+closeIdx])
				if phrase != "" {
					terms = append(terms, SearchTerm{Text: phrase, Exact: true})
				}
				i += closeIdx + 2
				continue
			}
		}
		buf.WriteRune(r)
		i += size
	}
	flush(false)
	if len(terms) == 0 && s != "" {
		terms = []SearchTerm{{Text: s, Exact: true}}
	}
	return terms
}

// BuildFTSMatch converts parsed search terms into an FTS5 MATCH expression
// aligned with TokenizeSearchText. Every token is double-quoted so FTS5 syntax
// operators (OR, NOT, NEAR, :, -, *) are always neutralized.
// Returns "" when the query has no indexable letter/digit/CJK tokens (e.g. "->").
func BuildFTSMatch(q ParsedSearchQuery) string {
	var clauses []string
	addClause := func(c string) {
		if c == "" || slices.Contains(clauses, c) {
			return
		}
		clauses = append(clauses, c)
	}
	quote := func(tok string, prefix bool) string {
		q := `"` + strings.ReplaceAll(tok, `"`, `""`) + `"`
		if prefix {
			q += "*"
		}
		return q
	}

	for _, term := range q.Terms {
		var wordBuf []rune
		var cjkRun []rune

		flushWord := func() {
			if len(wordBuf) == 0 {
				return
			}
			addClause(quote(strings.ToLower(string(wordBuf)), true))
			wordBuf = wordBuf[:0]
		}
		flushCJK := func() {
			if len(cjkRun) == 0 {
				return
			}
			if len(cjkRun) == 1 {
				addClause(quote(string(cjkRun[0]), true))
			} else {
				for j := 0; j+1 < len(cjkRun); j++ {
					addClause(quote(string(cjkRun[j:j+2]), false))
				}
			}
			cjkRun = cjkRun[:0]
		}

		for _, r := range term.Text {
			switch {
			case isCJKSearchRune(r):
				flushWord()
				cjkRun = append(cjkRun, r)
			case isWordSearchRune(r):
				flushCJK()
				if len(wordBuf) < maxSearchWordRunes {
					wordBuf = append(wordBuf, r)
				}
			default:
				flushWord()
				flushCJK()
			}
		}
		flushWord()
		flushCJK()
	}
	return strings.Join(clauses, " AND ")
}

// MatchesAll reports whether text matches every term in q and returns the first
// match span (byte offsets) for each term.
func (q ParsedSearchQuery) MatchesAll(text string) (bool, [][2]int) {
	if len(q.Matchers) == 0 {
		return false, nil
	}
	spans := make([][2]int, 0, len(q.Matchers))
	for _, re := range q.Matchers {
		loc := re.FindStringIndex(text)
		if loc == nil {
			return false, nil
		}
		spans = append(spans, [2]int{loc[0], loc[1]})
	}
	return true, spans
}
