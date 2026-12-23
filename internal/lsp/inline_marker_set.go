// Snapshot of the configured inline prompt markers with the derived
// double-open sequences precomputed, so line scans do not rebuild them per line.

package lsp

import "strings"

// inlineMarkerSet holds the inline prompt open/close markers together with
// their double-open sequences. Build it once per document scan (see
// Server.markerSet) and use its methods on every line.
type inlineMarkerSet struct {
	open       string
	closeStr   string
	openChar   byte
	closeChar  byte
	doubleSeqs []string
}

// newInlineMarkerSet precomputes the double-open sequences for the markers.
func newInlineMarkerSet(open, closeStr string, openChar, closeChar byte) inlineMarkerSet {
	return inlineMarkerSet{
		open:       open,
		closeStr:   closeStr,
		openChar:   openChar,
		closeChar:  closeChar,
		doubleSeqs: doubleOpenSequences(open, openChar, closeChar),
	}
}

// markerSet snapshots the configured inline markers once.
func (s *Server) markerSet() inlineMarkerSet {
	return newInlineMarkerSet(s.inlineMarkers())
}

// mayContainMarker is a cheap pre-check: every inline prompt form starts with
// the open character, so lines without it can be skipped right away.
func (m inlineMarkerSet) mayContainMarker(line string) bool {
	return m.openChar != 0 && strings.IndexByte(line, m.openChar) >= 0
}

// strictTag finds the first strict inline tag (see findStrictInlineTag).
func (m inlineMarkerSet) strictTag(line string) (string, int, int, bool) {
	if !m.mayContainMarker(line) {
		return "", 0, 0, false
	}
	return findStrictInlineTagSeqs(line, m.open, m.openChar, m.closeChar, m.doubleSeqs)
}

// hasDoubleOpen reports whether line holds a valid double-open trigger.
func (m inlineMarkerSet) hasDoubleOpen(line string) bool {
	if !m.mayContainMarker(line) {
		return false
	}
	return hasDoubleOpenTriggerSeqs(line, m.openChar, m.closeChar, m.doubleSeqs)
}

// hasInlinePrompt reports whether line holds any inline prompt form.
func (m inlineMarkerSet) hasInlinePrompt(line string) bool {
	if _, _, _, ok := m.strictTag(line); ok {
		return true
	}
	return m.hasDoubleOpen(line)
}

// findTag returns the first inline prompt tag on line.
func (m inlineMarkerSet) findTag(line string) (inlineTag, bool) {
	if !m.mayContainMarker(line) {
		return inlineTag{}, false
	}
	_, l, r, ok := m.strictTag(line)
	whole := m.hasDoubleOpen(line)
	if !ok {
		if !whole {
			return inlineTag{}, false
		}
		l, r = 0, len(line)
	}
	return inlineTag{text: line[l:r], start: l, end: r, wholeLine: whole}, true
}

// isBareDoubleOpen reports whether line is a bare double-open marker without
// inline content (see isBareDoubleOpen).
func (m inlineMarkerSet) isBareDoubleOpen(line string) bool {
	return isBareDoubleOpenSeqs(line, m.closeChar, m.doubleSeqs)
}

// removalEdits returns the edits removing the inline prompt markers on line.
func (m inlineMarkerSet) removalEdits(line string, lineNum int) []TextEdit {
	if !m.mayContainMarker(line) {
		return nil
	}
	return promptRemovalEditsForLineSeqs(line, lineNum, m)
}

// removalSpans returns the byte spans of the inline prompt markers on line.
func (m inlineMarkerSet) removalSpans(line string) []byteSpan {
	if !m.mayContainMarker(line) {
		return nil
	}
	return promptRemovalSpans(line, m)
}
