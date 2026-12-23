package lsp

import "testing"

func TestPendingCompletionsBounded(t *testing.T) {
	var st completionState
	for i := 0; i < maxPendingCompletions+5; i++ {
		st.storePendingCompletion(string(rune('a'+i)), []CompletionItem{{Label: "x"}})
	}
	if len(st.pendingCompletions) != maxPendingCompletions || len(st.pendingOrder) != maxPendingCompletions {
		t.Fatalf("expected %d pending entries, got %d/%d", maxPendingCompletions, len(st.pendingCompletions), len(st.pendingOrder))
	}
	if st.takePendingCompletion("a") != nil {
		t.Fatalf("oldest entry should have been evicted")
	}
	last := string(rune('a' + maxPendingCompletions + 4))
	if st.takePendingCompletion(last) == nil {
		t.Fatalf("newest entry missing")
	}
	if len(st.pendingOrder) != maxPendingCompletions-1 {
		t.Fatalf("take must drop the key from the order, got %d", len(st.pendingOrder))
	}
	st.storePendingCompletion("b2", []CompletionItem{{Label: "y"}})
	st.storePendingCompletion("b2", []CompletionItem{{Label: "z"}})
	if len(st.pendingOrder) != maxPendingCompletions {
		t.Fatalf("re-storing a key must not duplicate it, got %d", len(st.pendingOrder))
	}
}
