// Parsing of inline prompt markers (">!text>", ">>!text>") and computing
// the edits that remove them.

package lsp

import "strings"

func lineHasInlinePrompt(line string, openStr string, open, close byte) bool {
	if openStr == "" {
		openStr = string(open)
	}
	if _, _, _, ok := findStrictInlineTag(line, openStr, open, close); ok {
		return true
	}
	return hasDoubleOpenTrigger(line, openStr, open, close)
}

// doubleOpenSequences returns the (at most two, distinct) double-open marker
// sequences: openStr followed by the close byte and the open byte followed
// by openStr.
func doubleOpenSequences(openStr string, open, close byte) []string {
	if openStr == "" {
		return nil
	}
	seqs := make([]string, 0, 2)
	if close != 0 {
		seqs = append(seqs, openStr+string(close))
	}
	if open != 0 {
		if seq := string(open) + openStr; len(seqs) == 0 || seqs[0] != seq {
			seqs = append(seqs, seq)
		}
	}
	return seqs
}

// findStrictInlineTag finds >!text> (configurable), with no space after the first
// opening marker and no space immediately before the closing marker. Returns the
// text between markers, the start index, the end index just after closing, and ok.
func findStrictInlineTag(line string, openStr string, open, close byte) (string, int, int, bool) {
	openChar, doubleSeqs := prepareInlineTagParsing(openStr, open, close)
	return findStrictInlineTagSeqs(line, openStr, openChar, close, doubleSeqs)
}

// findStrictInlineTagSeqs is findStrictInlineTag with the double-open
// sequences precomputed by the caller.
func findStrictInlineTagSeqs(line string, openStr string, openChar, close byte, doubleSeqs []string) (string, int, int, bool) {
	pos := 0
	for pos < len(line) {
		j := strings.IndexByte(line[pos:], openChar)
		if j < 0 {
			return "", 0, 0, false
		}
		j += pos
		if !strings.HasPrefix(line[j:], openStr) {
			pos = j + 1
			continue
		}

		contentStart := j + len(openStr)
		if contentStart >= len(line) {
			return "", 0, 0, false
		}
		seq := matchingDoubleSeq(line[j:], doubleSeqs)
		doubleHit := seq != ""
		if doubleHit {
			contentStart += len(seq) - len(openStr)
			if contentStart >= len(line) {
				return "", 0, 0, false
			}
		}
		if next := line[contentStart]; next == ' ' || (!doubleHit && next == close) {
			pos = contentStart + 1
			continue
		}

		k := strings.IndexByte(line[contentStart:], close)
		if k < 0 {
			return "", 0, 0, false
		}
		closeIdx := contentStart + k
		if closeIdx > contentStart && line[closeIdx-1] == ' ' {
			pos = closeIdx + 1
			continue
		}

		inner := strings.TrimSpace(line[contentStart:closeIdx])
		if inner == "" {
			pos = closeIdx + 1
			continue
		}

		return inner, j, closeIdx + 1, true
	}
	return "", 0, 0, false
}

// prepareInlineTagParsing initializes parsing state. Returns openChar and doubleSeqs.
func prepareInlineTagParsing(openStr string, open, close byte) (byte, []string) {
	if openStr == "" {
		openStr = string(open)
	}
	if openStr == "" {
		return 0, nil
	}
	openChar := open
	if openChar == 0 {
		openChar = openStr[0]
	}
	return openChar, doubleOpenSequences(openStr, openChar, close)
}

// isBareDoubleOpen reports whether the line contains a standalone
// double-open marker with no inline content (e.g. ">>!" possibly with only
// whitespace after it). It explicitly excludes the valid form ">>!text>".
func isBareDoubleOpen(line string, openStr string, open, close byte) bool {
	if openStr == "" {
		openStr = string(open)
	}
	if openStr == "" {
		return false
	}
	return isBareDoubleOpenSeqs(line, close, doubleOpenSequences(openStr, open, close))
}

// isBareDoubleOpenSeqs is isBareDoubleOpen with precomputed sequences.
func isBareDoubleOpenSeqs(line string, close byte, seqs []string) bool {
	t := strings.TrimSpace(line)
	for _, seq := range seqs {
		if strings.HasPrefix(t, seq) {
			rest := strings.TrimSpace(t[len(seq):])
			if rest == "" || (len(rest) == 1 && rest[0] == close) {
				return true
			}
		}
	}
	return false
}

// collectPromptRemovalEdits returns edits to remove all inline prompt markers.
func (s *Server) collectPromptRemovalEdits(uri string) []TextEdit {
	d := s.getDocument(uri)
	if d == nil || len(d.lines) == 0 {
		return nil
	}
	var edits []TextEdit
	m := s.markerSet()
	for i, line := range d.lines {
		edits = append(edits, m.removalEdits(line, i)...)
	}
	return edits
}

func promptRemovalEditsForLine(line string, lineNum int, openStr string, open, close byte) []TextEdit {
	return promptRemovalEditsForLineSeqs(line, lineNum, newInlineMarkerSet(openStr, "", open, close))
}

// promptRemovalEditsForLineSeqs returns the edits removing the inline prompt
// markers on line, using the precomputed marker set m.
func promptRemovalEditsForLineSeqs(line string, lineNum int, m inlineMarkerSet) []TextEdit {
	spans := promptRemovalSpans(line, m)
	if len(spans) == 0 {
		return nil
	}
	edits := make([]TextEdit, 0, len(spans))
	for _, sp := range spans {
		// The markers were located by byte offset; LSP wants UTF-16 offsets.
		edits = append(edits, TextEdit{Range: spanRange(line, lineNum, sp), NewText: ""})
	}
	return edits
}

// promptRemovalSpans returns the byte spans of the inline prompt markers on
// line: the whole line for a double-open trigger, else every strict marker.
func promptRemovalSpans(line string, m inlineMarkerSet) []byteSpan {
	if hasDoubleOpenTriggerSeqs(line, m.openChar, m.closeChar, m.doubleSeqs) {
		return []byteSpan{{start: 0, end: len(line)}}
	}
	edits := collectInlineMarkersSeqs(line, 0, m.open, m.closeChar, m.doubleSeqs)
	spans := make([]byteSpan, 0, len(edits))
	for _, e := range edits {
		spans = append(spans, byteSpan{start: e.Range.Start.Character, end: e.Range.End.Character})
	}
	return spans
}

// hasDoubleOpenTrigger reports whether line contains a valid double-open trigger.
func hasDoubleOpenTrigger(line string, openStr string, open, close byte) bool {
	return hasDoubleOpenTriggerSeqs(line, open, close, doubleOpenSequences(openStr, open, close))
}

// hasDoubleOpenTriggerSeqs is hasDoubleOpenTrigger with precomputed sequences.
func hasDoubleOpenTriggerSeqs(line string, open, close byte, seqs []string) bool {
	if len(seqs) == 0 {
		return false
	}

	pos := 0
	for pos < len(line) {
		foundAt, seq := findEarliestSequence(line, pos, seqs)
		if foundAt < 0 {
			return false
		}

		contentStart := foundAt + len(seq)
		if contentStart >= len(line) {
			return false
		}

		first := line[contentStart]
		if first == ' ' || first == close || first == open {
			pos = contentStart + 1
			continue
		}

		if contentStart+1 >= len(line) {
			return false
		}

		k := strings.IndexByte(line[contentStart+1:], close)
		if k < 0 {
			return false
		}

		closeIdx := contentStart + 1 + k
		if closeIdx > 0 && line[closeIdx-1] == ' ' {
			pos = closeIdx + 1
			continue
		}

		return true
	}

	return false
}

// findEarliestSequence finds the earliest sequence in line starting at pos.
// Returns (position, sequence) or (-1, "") if none found.
func findEarliestSequence(line string, pos int, seqs []string) (int, string) {
	foundAt := -1
	var foundSeq string

	for _, cand := range seqs {
		if idx := strings.Index(line[pos:], cand); idx >= 0 {
			abs := pos + idx
			if foundAt < 0 || abs < foundAt {
				foundAt = abs
				foundSeq = cand
			}
		}
	}

	if foundAt < 0 {
		return -1, ""
	}
	return foundAt, foundSeq
}

func collectSemicolonMarkers(line string, lineNum int, openStr string, open, close byte) []TextEdit {
	if openStr == "" {
		openStr = string(open)
	}
	if openStr == "" {
		return nil
	}
	return collectInlineMarkersSeqs(line, lineNum, openStr, close, doubleOpenSequences(openStr, open, close))
}

// collectInlineMarkersSeqs returns removal edits (byte offsets) for every
// strict inline marker on line, given precomputed double-open sequences.
func collectInlineMarkersSeqs(line string, lineNum int, openStr string, close byte, doubleSeqs []string) []TextEdit {
	if openStr == "" {
		return nil
	}
	var edits []TextEdit
	start := 0
	for start < len(line) {
		j := strings.Index(line[start:], openStr)
		if j < 0 {
			break
		}
		j += start
		contentStart := j + len(openStr)
		if contentStart >= len(line) {
			break
		}
		next := line[contentStart]
		if next == ' ' {
			start = j + 1
			continue
		}
		if matchingDoubleSeq(line[j:], doubleSeqs) != "" {
			start = j + 1
			continue
		}
		k := strings.IndexByte(line[contentStart:], close)
		if k < 0 {
			break
		}
		closeIdx := contentStart + k
		if closeIdx-1 < contentStart || line[closeIdx-1] == ' ' {
			// Also covers an empty marker (closeIdx == contentStart).
			start = closeIdx + 1
			continue
		}
		endChar := closeIdx + 1
		if endChar < len(line) && line[endChar] == ' ' {
			endChar++
		}
		edits = append(edits, TextEdit{Range: Range{Start: Position{Line: lineNum, Character: j}, End: Position{Line: lineNum, Character: endChar}}, NewText: ""})
		start = endChar
	}
	return edits
}

// matchingDoubleSeq returns the double-open sequence s starts with, or "".
func matchingDoubleSeq(s string, seqs []string) string {
	for _, seq := range seqs {
		if strings.HasPrefix(s, seq) {
			return seq
		}
	}
	return ""
}
