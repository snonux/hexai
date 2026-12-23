package lsp

import (
	"context"
	"strings"
	"testing"
)

func TestFoldPromptRemovals_StrictMarkerTouchingEditIsFolded(t *testing.T) {
	m := newInlineMarkerSet(">!", ">", '>', '>')
	line := "x := >!do it> fo"
	p := CompletionParams{Position: Position{Line: 2, Character: len(line)}}
	te, filter, rm := foldPromptRemovals(m, "obar", false, line, p)
	if len(rm) != 0 {
		t.Fatalf("expected no additional edits, got %+v", rm)
	}
	if te.Range.Start.Character != 5 || te.Range.End.Character != len(line) || te.Range.Start.Line != 2 {
		t.Fatalf("unexpected range %+v", te.Range)
	}
	if te.NewText != "foobar" {
		t.Fatalf("unexpected text %q", te.NewText)
	}
	if filter != ">!do it> fo" {
		t.Fatalf("unexpected filter %q", filter)
	}
}

func TestFoldPromptRemovals_DistantMarkerStaysAdditional(t *testing.T) {
	m := newInlineMarkerSet(">!", ">", '>', '>')
	line := "a >!x> b cd"
	p := CompletionParams{Position: Position{Character: len(line)}}
	te, filter, rm := foldPromptRemovals(m, "ef", false, line, p)
	if len(rm) != 1 || rm[0].Range.Start.Character != 2 || rm[0].Range.End.Character != 7 {
		t.Fatalf("expected one non-overlapping removal, got %+v", rm)
	}
	if te.Range.Start.Character != 9 || te.NewText != "cdef" || filter != "cd" {
		t.Fatalf("unexpected main edit %+v filter %q", te, filter)
	}
}

func TestFoldPromptRemovals_NoMarkers(t *testing.T) {
	m := newInlineMarkerSet(">!", ">", '>', '>')
	line := "foo.ba"
	p := CompletionParams{Position: Position{Character: len(line)}}
	te, filter, rm := foldPromptRemovals(m, "r()", false, line, p)
	if rm != nil || te.NewText != "bar()" || filter != "ba" || te.Range.Start.Character != 4 {
		t.Fatalf("unexpected result %+v %q %+v", te, filter, rm)
	}
}

func TestWriteOutside(t *testing.T) {
	var b strings.Builder
	writeOutside(&b, "abcdefgh", 0, 8, []byteSpan{{1, 3}, {5, 6}})
	if got := b.String(); got != "adegh" {
		t.Fatalf("got %q", got)
	}
}

func TestMakeCompletionItems_SkipRemovals(t *testing.T) {
	s := newTestServer()
	line := ">>!do>"
	plan := completionPlan{current: line, params: CompletionParams{Position: Position{Character: len(line)}}, skipRemovals: true}
	items := s.makeCompletionItems(plan, "X", "", "")
	if len(items) != 1 || items[0].AdditionalTextEdits != nil || items[0].TextEdit.NewText != "X" {
		t.Fatalf("unexpected items %+v", items)
	}
	if items[0].TextEdit.Range.Start.Character != len(line) {
		t.Fatalf("expected a plain insertion at the cursor, got %+v", items[0].TextEdit.Range)
	}
	if !promptRemovalsSkipped(withoutPromptRemovals(context.Background())) || promptRemovalsSkipped(context.Background()) {
		t.Fatalf("context marker mismatch")
	}
}
