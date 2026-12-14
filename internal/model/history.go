package model

import (
	"strings"
	"unicode/utf8"
)

// ShortNarrationMaxRunes bounds the length of brief, unstructured pre-tool
// narration that may fold into a completed run's work drawer.
const ShortNarrationMaxRunes = 160

const inlineVisualizationMarker = "\uE200visualize\uE202"

// IsCollapsibleCompletedNarration reports whether a non-terminal completed
// assistant text item is brief, unstructured transitional narration that may
// fold into the collapsed work drawer. Any substantive reply (longer prose,
// multi-paragraph text, structured Markdown, embedded media, citations,
// visualizations, or an explicit final-phase reply) is retained outside the
// fold so trailing tool calls and short sign-offs never hide real answers.
func IsCollapsibleCompletedNarration(phase ItemPhase, text string, hasCitations, hasImages bool) bool {
	if phase == ItemPhaseFinal || hasCitations || hasImages {
		return false
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return true
	}
	if utf8.RuneCountInString(trimmed) > ShortNarrationMaxRunes {
		return false
	}
	if strings.Contains(trimmed, inlineVisualizationMarker) {
		return false
	}

	normalized := strings.ReplaceAll(trimmed, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")

	listItems := 0
	sawNonBlank := false
	sawBlankAfterNonBlank := false
	for _, rawLine := range strings.Split(normalized, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			if sawNonBlank {
				sawBlankAfterNonBlank = true
			}
			continue
		}
		if sawBlankAfterNonBlank {
			return false
		}
		sawNonBlank = true

		if hasMarkdownImageSyntax(line) ||
			isMarkdownHeadingLine(line) ||
			isMarkdownCodeFenceLine(line) ||
			isMarkdownTableRowLine(line) ||
			isMarkdownBlockquoteLine(line) {
			return false
		}
		if isMarkdownListItemLine(line) {
			listItems++
			if listItems >= 2 {
				return false
			}
		}
	}
	return true
}

// RetainsInCompletedRun reports whether item should remain visible outside the
// collapsed work drawer of a completed run (independent of terminal position).
func (item Item) RetainsInCompletedRun(continued bool) bool {
	if item.Kind != "text" || strings.TrimSpace(item.Text) == "" {
		return false
	}
	if continued || item.Phase == ItemPhaseFinal {
		return true
	}
	return !IsCollapsibleCompletedNarration(item.Phase, item.Text, len(item.Citations) > 0, len(item.ImageFiles) > 0)
}

func hasMarkdownImageSyntax(line string) bool {
	rest := line
	for {
		start := strings.Index(rest, "![")
		if start < 0 {
			return false
		}
		afterAlt := rest[start+2:]
		mid := strings.Index(afterAlt, "](")
		if mid < 0 {
			return false
		}
		if strings.IndexByte(afterAlt[mid+2:], ')') >= 0 {
			return true
		}
		rest = afterAlt
	}
}

func isMarkdownHeadingLine(line string) bool {
	hashes := 0
	for hashes < len(line) && hashes < 6 && line[hashes] == '#' {
		hashes++
	}
	if hashes == 0 || hashes >= len(line) {
		return false
	}
	if line[hashes] != ' ' && line[hashes] != '\t' {
		return false
	}
	return strings.TrimSpace(line[hashes+1:]) != ""
}

func isMarkdownCodeFenceLine(line string) bool {
	return strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~")
}

func isMarkdownTableRowLine(line string) bool {
	if len(line) < 3 || line[0] != '|' || line[len(line)-1] != '|' {
		return false
	}
	return strings.Count(line, "|") >= 3
}

func isMarkdownBlockquoteLine(line string) bool {
	if len(line) < 2 || line[0] != '>' {
		return false
	}
	if line[1] != ' ' && line[1] != '\t' {
		return false
	}
	return strings.TrimSpace(line[2:]) != ""
}

func isMarkdownListItemLine(line string) bool {
	if len(line) >= 2 && (line[0] == '-' || line[0] == '*' || line[0] == '+') && (line[1] == ' ' || line[1] == '\t') {
		return strings.TrimSpace(line[2:]) != ""
	}
	digits := 0
	for digits < len(line) && line[digits] >= '0' && line[digits] <= '9' {
		digits++
	}
	if digits == 0 || digits+1 >= len(line) {
		return false
	}
	if line[digits] != '.' && line[digits] != ')' {
		return false
	}
	if line[digits+1] != ' ' && line[digits+1] != '\t' {
		return false
	}
	return strings.TrimSpace(line[digits+2:]) != ""
}

func (run *Run) DeferCompletedSteps() {
	if run.Status != "completed" || len(run.Items) < 2 {
		return
	}
	lastOrdinary := -1
	activitySteps := 0
	omitted := 0
	for i := range run.Items {
		item := &run.Items[i]
		if item.Kind == "user" || item.Kind == "question" {
			return
		}
		if item.Kind == "text" && len(item.Citations) == 0 && strings.ContainsRune(item.Text, '\ue200') {
			return
		}
		if item.Kind == "subagent" {
			continue
		}
		if (item.Kind == "reasoning" || item.Kind == "text") && strings.TrimSpace(item.Text) == "" {
			continue
		}
		lastOrdinary = i
		if item.Kind != "text" {
			activitySteps++
		}
	}
	if lastOrdinary < 0 || run.Items[lastOrdinary].Kind != "text" || activitySteps == 0 {
		return
	}
	kept := make([]Item, 0, 2)
	for i := range run.Items {
		item := run.Items[i]
		if item.Kind == "subagent" {
			kept = append(kept, item)
			continue
		}
		if (item.Kind == "reasoning" || item.Kind == "text") && strings.TrimSpace(item.Text) == "" {
			continue
		}
		if i == lastOrdinary || item.RetainsInCompletedRun(run.Continued) {
			kept = append(kept, item)
		} else {
			omitted++
		}
	}
	if omitted == 0 {
		return
	}
	run.Items = kept
	run.StepCount = omitted
}
