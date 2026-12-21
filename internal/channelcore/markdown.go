package channelcore

import (
	"strings"
	"unicode/utf8"
)

// SplitMessage splits markdown/plain text into chunks of at most maxRunes runes,
// preferring paragraph and line boundaries and cleanly closing/reopening fenced
// code blocks (```lang ... ```) when a split falls inside a fence.
func SplitMessage(text string, maxRunes int) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	if maxRunes <= 0 || utf8.RuneCountInString(text) <= maxRunes {
		return []string{text}
	}

	lines := strings.Split(text, "\n")
	var chunks []string
	var cur strings.Builder
	curRunes := 0
	var openFence string // e.g. "```go" when inside an open fenced block

	flush := func() {
		if cur.Len() == 0 {
			return
		}
		if openFence != "" {
			cur.WriteString("\n```")
		}
		if piece := strings.TrimSpace(cur.String()); piece != "" {
			chunks = append(chunks, piece)
		}
		cur.Reset()
		curRunes = 0
		if openFence != "" {
			cur.WriteString(openFence)
			curRunes = utf8.RuneCountInString(openFence)
		}
	}

	reserveClose := func() int {
		if openFence != "" {
			return 4 // "\n```"
		}
		return 0
	}

	appendLine := func(line string) {
		lineRunes := utf8.RuneCountInString(line)
		sep := 0
		if cur.Len() > 0 {
			sep = 1
		}
		if cur.Len() > 0 && curRunes+sep+lineRunes+reserveClose() > maxRunes {
			flush()
			sep = 0
			if cur.Len() > 0 {
				sep = 1
			}
		}

		// If a single line still exceeds maxRunes, slice it on rune boundaries.
		budget := maxRunes - reserveClose()
		if openFence != "" {
			budget -= utf8.RuneCountInString(openFence) + 1
		}
		if budget < 32 {
			budget = max(16, maxRunes/2)
		}
		if lineRunes > budget {
			if cur.Len() > 0 && curRunes > utf8.RuneCountInString(openFence) {
				flush()
			}
			runes := []rune(line)
			for len(runes) > 0 {
				avail := maxRunes - curRunes - reserveClose()
				if cur.Len() > 0 {
					avail--
				}
				if avail < 8 {
					flush()
					avail = maxRunes - curRunes - reserveClose()
					if cur.Len() > 0 {
						avail--
					}
				}
				if avail < 1 {
					avail = 1
				}
				take := min(len(runes), avail)
				if cur.Len() > 0 {
					cur.WriteByte('\n')
					curRunes++
				}
				cur.WriteString(string(runes[:take]))
				curRunes += take
				runes = runes[take:]
				if len(runes) > 0 {
					flush()
				}
			}
			return
		}

		if cur.Len() > 0 {
			cur.WriteByte('\n')
			curRunes++
		}
		cur.WriteString(line)
		curRunes += lineRunes
	}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		isFence := strings.HasPrefix(trimmed, "```")
		if isFence && openFence == "" {
			// Ignore inline triple-backtick spans such as ```code``` on a single line.
			if strings.Contains(trimmed[3:], "`") {
				appendLine(line)
				continue
			}
			// Opening fence: avoid putting the opening ``` alone at the tail of a chunk.
			if cur.Len() > 0 && curRunes+utf8.RuneCountInString(line)+12 > maxRunes {
				flush()
			}
			appendLine(line)
			fenceHeader := trimmed
			maxHeader := max(16, maxRunes/4)
			if utf8.RuneCountInString(fenceHeader) > maxHeader {
				fenceHeader = "```"
			}
			openFence = fenceHeader
			continue
		}
		if isFence && openFence != "" && strings.Trim(trimmed, "`") == "" {
			appendLine(line)
			openFence = ""
			continue
		}
		appendLine(line)
	}

	if cur.Len() > 0 {
		if openFence != "" {
			cur.WriteString("\n```")
		}
		if piece := strings.TrimSpace(cur.String()); piece != "" {
			chunks = append(chunks, piece)
		}
	}
	return chunks
}
