package lsp

import (
	"slices"
	"testing"
	"testing/synctest"

	"git.buetow.org/hexai/internal/appconfig"
	"git.buetow.org/hexai/internal/llm"
)

func multiProviderServer(t *testing.T, waitAll bool, a, b llm.Client) *Server {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	s := newTestServer()
	s.cfg.CompletionWaitAll = &waitAll
	s.cfg.TriggerCharacters = []string{"."}
	s.cfg.CompletionConfigs = []appconfig.SurfaceConfig{
		{Provider: "openai", Model: "a"},
		{Provider: "anthropic", Model: "b"},
	}
	s.altClients = map[string]llm.Client{"openai:a": a, "anthropic:b": b}
	return s
}

func requestMultiCompletion(s *Server, triggerKind int) CompletionList {
	const line = "fmt."
	p := CompletionParams{
		TextDocument: TextDocumentIdentifier{URI: "file:///main.go"},
		Position:     Position{Character: len(line)},
		Context:      map[string]int{"triggerKind": triggerKind},
	}
	return s.completionSvc().completeWithLLM(p, "", line, "", "", "")
}

func startMultiCompletion(t *testing.T, waitAll bool) (*Server, *gatedLLM, *gatedLLM, <-chan CompletionList) {
	t.Helper()
	a := &gatedLLM{release: make(chan struct{}), resp: "Println()"}
	b := &gatedLLM{release: make(chan struct{}), resp: "Print()"}
	s := multiProviderServer(t, waitAll, a, b)
	s.serverCtx = t.Context()
	reply := make(chan CompletionList, 1)
	go func() { reply <- requestMultiCompletion(s, 1) }()
	synctest.Wait()
	if a.calls.Load() != 1 || b.calls.Load() != 1 {
		t.Fatalf("expected both providers to start, calls = %d, %d", a.calls.Load(), b.calls.Load())
	}
	return s, a, b, reply
}

func checkMultiCompletion(t *testing.T, got CompletionList, incomplete bool, want ...string) {
	t.Helper()
	var edits []string
	for _, item := range got.Items {
		if item.TextEdit == nil {
			t.Fatalf("missing edit in %+v", item)
		}
		edits = append(edits, item.TextEdit.NewText)
	}
	slices.Sort(edits)
	if got.IsIncomplete != incomplete || !slices.Equal(edits, want) {
		t.Fatalf("got edits %q incomplete=%t, want %q incomplete=%t", edits, got.IsIncomplete, want, incomplete)
	}
}

// Check the reply without advancing the synctest clock to the request timeout.
func checkImmediateReply(t *testing.T, reply <-chan CompletionList, want ...string) {
	t.Helper()
	synctest.Wait()
	select {
	case got := <-reply:
		checkMultiCompletion(t, got, true, want...)
	default:
		t.Fatal("completion still blocked")
	}
}

func TestMultiProviderCompletionWaitAll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, a, b, reply := startMultiCompletion(t, true)
		close(b.release)
		synctest.Wait()
		select {
		case got := <-reply:
			t.Fatalf("returned before both providers finished: %+v", got)
		default:
		}
		close(a.release)
		checkMultiCompletion(t, <-reply, false, "Print()", "Println()")
	})
}

func TestMultiProviderCompletionFirstAndFollowUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, a, b, reply := startMultiCompletion(t, false)
		// The second configured provider answers first.
		close(b.release)
		checkImmediateReply(t, reply, "Print()")
		close(a.release)
		s.inflight.Wait()
		checkMultiCompletion(t, requestMultiCompletion(s, 3), false, "Print()", "Println()")
		if a.calls.Load() != 1 || b.calls.Load() != 1 {
			t.Fatal("follow-up called the providers again")
		}
		// The combined list was consumed. Even with both answers cached,
		// the next request must start a fresh first-response cycle.
		next := requestMultiCompletion(s, 3)
		s.inflight.Wait()
		if !next.IsIncomplete || len(next.Items) != 1 {
			t.Fatalf("follow-up replayed the combined list: %+v", next)
		}
	})
}

func TestMultiProviderCompletionOneFailure(t *testing.T) {
	for _, waitAll := range []bool{true, false} {
		b := &gatedLLM{release: make(chan struct{}), resp: "Print()"}
		s := multiProviderServer(t, waitAll, errLLM{}, b)
		close(b.release)
		checkMultiCompletion(t, requestMultiCompletion(s, 1), !waitAll, "Print()")
		s.inflight.Wait()
		if !waitAll {
			checkMultiCompletion(t, requestMultiCompletion(s, 3), false, "Print()")
		}
	}
}

func TestMultiProviderCompletionCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _, _, reply := startMultiCompletion(t, false)
		// Supersede the active request while both providers are blocked.
		_, done := s.completionSvc().beginCompletion("file:///main.go")
		defer done(false)
		checkImmediateReply(t, reply)
	})
}
