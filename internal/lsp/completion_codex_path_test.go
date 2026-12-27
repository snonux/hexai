package lsp

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/hexai/internal/appconfig"
	"git.buetow.org/hexai/internal/llm"
)

// fakeCodeLLM implements both llm.Client and llm.CodeCompleter.
type fakeCodeLLM struct {
	codeCalls   int
	chatCalls   int
	result      string
	codeErr     error
	temperature float64
}

func (f *fakeCodeLLM) CodeCompletion(_ context.Context, _ string, _ string, n int, _ string, temperature float64) ([]string, error) {
	f.codeCalls++
	f.temperature = temperature
	if f.codeErr != nil {
		return nil, f.codeErr
	}
	if n <= 0 {
		n = 1
	}
	out := make([]string, n)
	for i := 0; i < n; i++ {
		out[i] = f.result
	}
	return out, nil
}

func (f *fakeCodeLLM) Chat(_ context.Context, _ []llm.Message, _ ...llm.RequestOption) (string, error) {
	f.chatCalls++
	return "chat", nil
}
func (f *fakeCodeLLM) Name() string         { return "fake" }
func (f *fakeCodeLLM) DefaultModel() string { return "m" }

func TestNativeCodeCompletionFailover(t *testing.T) {
	primaryTemp, backupTemp := 0.1, 0.7
	var cfg appconfig.App
	cfg.CodingTemperature = &backupTemp
	spec := requestSpec{entry: appconfig.SurfaceConfig{Temperature: &primaryTemp}}
	for _, tc := range []struct {
		name  string
		err   error
		retry bool
	}{
		{"provider timeout", context.DeadlineExceeded, true},
		{"unavailable", &llm.HTTPError{Status: 503}, true},
		{"canceled", context.Canceled, false},
		{"invalid request", &llm.HTTPError{Status: 400}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			primary := &fakeCodeLLM{codeErr: tc.err}
			backup := &fakeCodeLLM{result: "DoThing()"}
			targets := []llm.Target{
				{Name: "openai", Model: "gpt-4o", Client: primary},
				{Name: "ollama", Model: "local", Client: backup},
			}
			got, target, err := nativeCodeCompletion(context.Background(), cfg, spec, targets, targets[0].Name, "obj.", "")
			if primary.codeCalls != 1 || primary.temperature != primaryTemp {
				t.Fatalf("primary calls=%d temperature=%g", primary.codeCalls, primary.temperature)
			}
			if !tc.retry {
				if !errors.Is(err, tc.err) || backup.codeCalls != 0 {
					t.Fatalf("err=%v backup calls=%d", err, backup.codeCalls)
				}
				return
			}
			if err != nil || target.Client != backup || len(got) != 1 || got[0] != backup.result {
				t.Fatalf("got=%v target=%q err=%v", got, target.Name, err)
			}
			if backup.codeCalls != 1 || backup.temperature != backupTemp {
				t.Fatalf("backup calls=%d temperature=%g", backup.codeCalls, backup.temperature)
			}
		})
	}
}

func TestTryLLMCompletion_PrefersCodeCompleterOverChat(t *testing.T) {
	s := newTestServer()
	s.cfg.MaxTokens = 32
	s.cfg.TriggerCharacters = []string{"."}
	s.completion.compCache = make(map[string]string)
	initServerDefaults(s)
	fake := &fakeCodeLLM{result: "DoThing()"}
	s.llmClient = fake
	line := "obj."
	p := CompletionParams{Position: Position{Line: 0, Character: len(line)}, TextDocument: TextDocumentIdentifier{URI: "file://x.go"}}
	items, ok, _ := s.completion.tryLLMCompletion(p, "", line, "", "", "", false, "")
	if !ok || len(items) == 0 {
		t.Fatalf("expected completion items via CodeCompleter path")
	}
	if fake.codeCalls == 0 {
		t.Fatalf("expected CodeCompletion to be called")
	}
	if fake.chatCalls != 0 {
		t.Fatalf("did not expect Chat fallback when CodeCompletion succeeds")
	}
}

func TestTryLLMCompletion_FallsBackToChatOnCodeCompleterError(t *testing.T) {
	s := newTestServer()
	s.cfg.MaxTokens = 32
	s.cfg.TriggerCharacters = []string{"."}
	s.completion.compCache = make(map[string]string)
	initServerDefaults(s)
	fake := &fakeCodeLLM{result: "DoThing()", codeErr: errors.New("boom")}
	s.llmClient = fake
	line := "obj."
	p := CompletionParams{Position: Position{Line: 0, Character: len(line)}, TextDocument: TextDocumentIdentifier{URI: "file://y.go"}}
	items, ok, _ := s.completion.tryLLMCompletion(p, "", line, "", "", "", false, "")
	if !ok {
		t.Fatalf("expected ok=true even on fallback path")
	}
	if len(items) == 0 {
		t.Fatalf("expected some items from Chat fallback")
	}
	if fake.codeCalls == 0 {
		t.Fatalf("expected CodeCompletion to be attempted first")
	}
	if fake.chatCalls == 0 {
		t.Fatalf("expected Chat fallback to be called when CodeCompletion errors")
	}
}
