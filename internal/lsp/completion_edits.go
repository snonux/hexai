// Building completion items whose edits also remove the inline prompt
// markers on the completed line, without producing overlapping edits.

package lsp

import (
	"context"
	"strings"
)

// byteSpan is a half-open [start, end) byte range within a single line.
type byteSpan struct{ start, end int }

// skipPromptRemovalsKey marks a context whose completions must not fold
// prompt-marker removals into their edits (see withoutPromptRemovals).
type skipPromptRemovalsKey struct{}

// withoutPromptRemovals returns ctx marked so that completion items built
// under it carry only the plain completion edit. The didChange-driven inline
// prompt runner uses this: it applies the completion text itself and
// replaces the prompt tag on its own.
func withoutPromptRemovals(ctx context.Context) context.Context {
	return context.WithValue(ctx, skipPromptRemovalsKey{}, true)
}

// promptRemovalsSkipped reports whether ctx was marked by withoutPromptRemovals.
func promptRemovalsSkipped(ctx context.Context) bool {
	v, _ := ctx.Value(skipPromptRemovalsKey{}).(bool)
	return v
}

func (s *Server) makeCompletionItems(plan completionPlan, cleaned, detail, sortPrefix string) []CompletionItem {
	var te *TextEdit
	var filter string
	var rm []TextEdit
	if plan.skipRemovals {
		te, filter = computeTextEditAndFilter(cleaned, plan.inParams, plan.current, plan.params)
	} else {
		te, filter, rm = foldPromptRemovals(s.markerSet(), cleaned, plan.inParams, plan.current, plan.params)
	}
	label := labelForCompletion(te.NewText, filter)
	if strings.TrimSpace(detail) == "" {
		detail = "Hexai LLM completion"
	}
	if sortPrefix == "" {
		sortPrefix = "0000"
	}
	return []CompletionItem{{
		Label:               label,
		Kind:                1,
		Detail:              detail,
		InsertTextFormat:    1,
		FilterText:          strings.TrimLeft(filter, " \t"),
		TextEdit:            te,
		AdditionalTextEdits: rm,
		SortText:            sortPrefix,
		Documentation:       plan.docStr,
	}}
}

// foldPromptRemovals builds the completion edit for the current line and the
// edits removing its inline prompt markers. Markers that overlap or touch
// the completion edit are merged into it (LSP forbids additional edits that
// overlap the main edit); the remaining markers become additional edits.
// Markers on other lines are left alone: they belong to other prompts.
func foldPromptRemovals(m inlineMarkerSet, cleaned string, inParams bool, current string, p CompletionParams) (*TextEdit, string, []TextEdit) {
	startByte, cursorByte := completionEditSpan(inParams, current, p)
	typed := current[startByte:cursorByte]
	main := byteSpan{start: startByte, end: cursorByte}
	folded, inside, rest, deletedTyped := partitionMarkers(main, m.removalSpans(current))
	text := joinTyped(typed, cleaned)
	if deletedTyped {
		// The typed word is part of a removed marker (e.g. the whole
		// ">>!prompt>" line); only the completion itself remains.
		text = cleaned
	}
	filter := strings.TrimLeft(typed, " \t")
	if len(inside) > 0 {
		var b strings.Builder
		writeOutside(&b, current, folded.start, main.start, inside)
		b.WriteString(text)
		writeOutside(&b, current, main.end, folded.end, inside)
		text = b.String()
		// Clients filter on the text between the edit start and the cursor.
		filter = current[folded.start:cursorByte]
	}
	line := p.Position.Line
	te := &TextEdit{Range: spanRange(current, line, folded), NewText: text}
	var rm []TextEdit
	for _, sp := range rest {
		rm = append(rm, TextEdit{Range: spanRange(current, line, sp), NewText: ""})
	}
	return te, filter, rm
}

// partitionMarkers splits markers into those overlapping or touching main
// (inside) and the others (rest). It returns main extended over the inside
// markers and whether one of them overlaps the typed text in main.
func partitionMarkers(main byteSpan, markers []byteSpan) (folded byteSpan, inside, rest []byteSpan, deletedTyped bool) {
	folded = main
	for _, mk := range markers {
		if mk.start > main.end || mk.end < main.start {
			rest = append(rest, mk)
			continue
		}
		inside = append(inside, mk)
		folded.start = min(folded.start, mk.start)
		folded.end = max(folded.end, mk.end)
		if mk.start < main.end && mk.end > main.start {
			deletedTyped = true
		}
	}
	return folded, inside, rest, deletedTyped
}

// writeOutside writes current[from:to] to b, leaving out the (sorted,
// non-overlapping) spans in skip.
func writeOutside(b *strings.Builder, current string, from, to int, skip []byteSpan) {
	pos := from
	for _, sp := range skip {
		start, end := max(sp.start, pos), min(sp.end, to)
		if start >= end {
			continue
		}
		b.WriteString(current[pos:start])
		pos = end
	}
	if pos < to {
		b.WriteString(current[pos:to])
	}
}

// spanRange converts a byte span on line into an LSP (UTF-16) range.
func spanRange(current string, line int, sp byteSpan) Range {
	return Range{
		Start: Position{Line: line, Character: byteOffsetToUTF16(current, sp.start)},
		End:   Position{Line: line, Character: byteOffsetToUTF16(current, sp.end)},
	}
}
