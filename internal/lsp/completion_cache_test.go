package lsp

import (
	"bytes"
	"log"
	"strings"
	"testing"

	"git.buetow.org/hexai/internal/logging"
)

func TestCompletionCache_IgnoresWhitespaceBeforeCursor(t *testing.T) {
	var buf bytes.Buffer
	logger := log.New(&buf, "", 0)
	s := newTestServer()
	s.logger = logger
	s.out = &buf
	logging.Bind(logger)
	cfg := s.cfg
	cfg.TriggerCharacters = []string{" ", "."}
	s.cfg = cfg
	fake := &countingLLM{}
	s.llmClient = fake

	// First request with trailing spaces before cursor
	line := "foo   "
	p := CompletionParams{Position: Position{Line: 0, Character: len(line)}, TextDocument: TextDocumentIdentifier{URI: "file://x.go"}}
	items, ok, _ := s.completion.tryLLMCompletion(p, "", line, "", "", "", false, "")
	if !ok || len(items) == 0 || fake.calls != 1 {
		t.Fatalf("expected first call to invoke LLM; ok=%v len=%d calls=%d", ok, len(items), fake.calls)
	}

	// Same logical context but with a different amount of trailing whitespace
	line2 := "foo             "
	p2 := CompletionParams{Position: Position{Line: 0, Character: len(line2)}, TextDocument: TextDocumentIdentifier{URI: "file://x.go"}}
	items2, ok2, _ := s.completion.tryLLMCompletion(p2, "", line2, "", "", "", false, "")
	if !ok2 || len(items2) == 0 {
		t.Fatalf("expected cache hit to still return items")
	}
	if fake.calls != 1 {
		t.Fatalf("expected cache hit to avoid LLM call; calls=%d", fake.calls)
	}
	if !strings.Contains(buf.String(), "completion cache hit") {
		t.Fatalf("expected log to contain cache hit message, got: %s", buf.String())
	}
}

func TestCompletionCache_TargetIdentityIncludesFallbackProfile(t *testing.T) {
	base := "context"
	cloud := completionTargetCacheKey(base, "ollama-cloud", "model")
	local := completionTargetCacheKey(base, "ollama-local", "model")
	if cloud == local {
		t.Fatalf("fallback profiles must have distinct cache keys: %q", cloud)
	}
}

func TestCompletionCache_ApplyOptions(t *testing.T) {
	s := newTestServer()
	cfg := s.cfg
	cfg.MaxTokens = 64
	first := &countingLLM{}
	s.ApplyOptions(ServerOptions{Config: &cfg, Client: first})
	p := CompletionParams{Position: Position{Character: 4}, TextDocument: TextDocumentIdentifier{URI: "file://x.go"}}
	complete := func() {
		t.Helper()
		items, ok, _ := s.completion.tryLLMCompletion(p, "", "foo.", "", "", "", false, "")
		if !ok || len(items) == 0 {
			t.Fatal("expected completion items")
		}
	}
	complete()
	if first.calls != 1 {
		t.Fatalf("initial client got %d calls, want 1", first.calls)
	}
	cfg.MaxTokens = 128
	replacement := &countingLLM{}
	s.ApplyOptions(ServerOptions{Config: &cfg, Client: replacement})
	complete()
	complete()
	if replacement.calls != 1 {
		t.Fatalf("replacement client got %d calls, want 1 followed by a cache hit", replacement.calls)
	}
}

func TestCompletionCache_LateResultsAfterApplyOptions(t *testing.T) {
	s := newTestServer()
	cfg := s.cfg
	s.ApplyOptions(ServerOptions{Config: &cfg, Client: &countingLLM{}})
	p := CompletionParams{Position: Position{Character: 4}, TextDocument: TextDocumentIdentifier{URI: "file://x.go"}}
	plan, _, handled := s.completion.prepareCompletionPlan(p, "", "foo.", "", "", "", false, "", false)
	if handled {
		t.Fatal("expected a completion job")
	}
	replacement := &countingLLM{}
	s.ApplyOptions(ServerOptions{Config: &cfg, Client: replacement})
	// Complete both writes from the old plan after the client was replaced.
	s.completionCachePut(completionTargetCacheKey(plan.cacheKey, "fake", "m"), "stale")
	s.storePendingCompletion(plan.cacheKey, []CompletionItem{{Label: "stale"}})
	items, ok, _ := s.completion.tryLLMCompletion(p, "", "foo.", "", "", "", false, "")
	if !ok || len(items) == 0 || replacement.calls != 1 {
		t.Fatalf("expected a fresh completion, got items=%v calls=%d", items, replacement.calls)
	}
}
