package lsp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParseChatPromptLine_MultiCharSuffixAndPrefix(t *testing.T) {
	m, ok := parseChatPromptLine("why is it slow??>>  ", ">>", []string{"??"})
	if !ok || m.prompt != "why is it slow??" || m.removeCount != 2 {
		t.Fatalf("expected multi-char trigger to match, got %+v ok=%v", m, ok)
	}
	if _, ok := parseChatPromptLine("why >>", ">>", []string{"??"}); ok {
		t.Fatalf("missing prefix must not match")
	}
	if _, ok := parseChatPromptLine("why?>", ">>", []string{"?"}); ok {
		t.Fatalf("partial suffix must not match")
	}
	if !hasTriggerPrefix("a?", []string{"", "?"}) || hasTriggerPrefix("a", []string{""}) {
		t.Fatalf("hasTriggerPrefix mismatch")
	}
}

func TestStripTrailingTrigger_MultiCharSuffix(t *testing.T) {
	s := newTestServer()
	s.cfg.ChatSuffix = ">>"
	if got := s.chatSvc().stripTrailingTrigger("what?>>"); got != "what?" {
		t.Fatalf("got %q", got)
	}
}

func TestScanPromptCandidates_OnlyPromptLinesCounted(t *testing.T) {
	m := newInlineMarkerSet(">!", ">", '>', '>')
	chat := chatTriggerConfig{suffix: ">", prefixes: []string{"?"}}
	lines := []string{"plain", "x >!do> y", "why?>", "why?>", "a > b"}
	cands, counts := scanPromptCandidates("u", lines, m, chat)
	if len(cands) != 3 || !cands[0].inline || cands[1].inline {
		t.Fatalf("unexpected candidates %+v", cands)
	}
	if len(counts) != 2 || counts[promptKey("u", "why?>")] != 2 || counts[inlineKey("u", ">!do>")] != 1 {
		t.Fatalf("unexpected counts %v", counts)
	}
}

func TestDoubleOpenSequences(t *testing.T) {
	if got := doubleOpenSequences(">!", '>', '>'); len(got) != 2 || got[0] != ">!>" || got[1] != ">>!" {
		t.Fatalf("got %v", got)
	}
	if got := doubleOpenSequences(">", '>', '>'); len(got) != 1 || got[0] != ">>" {
		t.Fatalf("duplicates must be dropped, got %v", got)
	}
	if doubleOpenSequences("", '>', '>') != nil {
		t.Fatalf("expected nil for empty marker")
	}
}

func TestInlineMarkerSet_Methods(t *testing.T) {
	m := newInlineMarkerSet(">!", ">", '>', '>')
	if m.hasInlinePrompt("no markers here") || m.hasDoubleOpen("plain") {
		t.Fatalf("plain line must not match")
	}
	if !m.hasInlinePrompt("x >!do> y") || !m.isBareDoubleOpen("  >>!  ") || m.isBareDoubleOpen(">>!x>") {
		t.Fatalf("marker detection mismatch")
	}
	if m.removalEdits("plain", 0) != nil || len(m.removalEdits("a >!b> c", 0)) != 1 {
		t.Fatalf("removal edits mismatch")
	}
}

func TestDocBeforeAfterLimited_CapsAtLineBoundary(t *testing.T) {
	s := newTestServer()
	uri := "file:///big.go"
	s.setDocument(uri, "aaaa\nbbbb\ncccc\ndddd\neeee")
	before, after := s.docBeforeAfterLimited(uri, Position{Line: 2, Character: 2}, 8)
	if before != "bbbb\ncc" {
		t.Fatalf("before = %q", before)
	}
	if after != "cc\ndddd" {
		t.Fatalf("after = %q", after)
	}
	fullB, fullA := s.docBeforeAfter(uri, Position{Line: 2, Character: 2})
	if fullB != "aaaa\nbbbb\ncc" || fullA != "cc\ndddd\neeee" {
		t.Fatalf("unlimited split wrong: %q %q", fullB, fullA)
	}
	// The cursor line alone exceeds the budget: cut on a rune boundary.
	s.setDocument(uri, "ääää|ääää")
	before, after = s.docBeforeAfterLimited(uri, Position{Line: 0, Character: 4}, 3)
	if before != "ä" || !strings.HasPrefix("|ääää", after) || len(after) > 3 {
		t.Fatalf("rune-safe cut failed: %q %q", before, after)
	}
}

func TestRuneSafeCuts(t *testing.T) {
	if headAtRune("äb", 1) != "" || headAtRune("äb", 2) != "ä" || headAtRune("ab", 5) != "ab" || headAtRune("ab", 0) != "" {
		t.Fatalf("headAtRune mismatch")
	}
	if tailAtRune("bä", 1) != "" || tailAtRune("bä", 2) != "ä" || tailAtRune("ab", 0) != "" {
		t.Fatalf("tailAtRune mismatch")
	}
	long := strings.Repeat("ä", 150)
	if got := trimLen(long); !strings.HasSuffix(got, "…") || !utf8Valid(got) {
		t.Fatalf("trimLen cut mid-rune: %q", got)
	}
	if got := truncateToApproxTokens(strings.Repeat("ä", 10), 1); got != "ää" {
		t.Fatalf("truncateToApproxTokens = %q", got)
	}
}

func utf8Valid(s string) bool { return strings.ToValidUTF8(s, "\uFFFD") == s }

func TestIsDefiningNewFunction_UTF16Position(t *testing.T) {
	s := newTestServer()
	uri := "file:///u.go"
	// "😀" is 4 bytes but 2 UTF-16 units; the brace sits at byte 14.
	s.setDocument(uri, `func f(s = "😀") {`)
	if !s.isDefiningNewFunction(uri, Position{Line: 0, Character: 12}) {
		t.Fatalf("cursor before the brace must count as signature")
	}
	if s.isDefiningNewFunction(uri, Position{Line: 0, Character: 18}) {
		t.Fatalf("cursor after the brace is in the body")
	}
}

func TestAppendInsertPosition_UTF16(t *testing.T) {
	if l, c := appendInsertPosition([]string{"x", "// ä😀"}); l != 1 || c != 6 {
		t.Fatalf("got %d,%d", l, c)
	}
}

func TestURIPathRoundTrip(t *testing.T) {
	uri := pathToURI("/tmp/my dir/a%b.go")
	if uri != "file:///tmp/my%20dir/a%25b.go" {
		t.Fatalf("pathToURI = %q", uri)
	}
	if uriToPath(uri) != "/tmp/my dir/a%b.go" {
		t.Fatalf("uriToPath = %q", uriToPath(uri))
	}
}

func TestLoadFileText_PercentEncodedURI(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "with space")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "a.go")
	if err := os.WriteFile(path, []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := newTestServer()
	txt, _ := s.loadFileText(pathToURI(path))
	if txt != "package a\n" {
		t.Fatalf("expected file content, got %q", txt)
	}
	if txt, lines := s.loadFileText("untitled:x"); txt != "" || lines != nil {
		t.Fatalf("non-file URIs must not be read")
	}
}

func TestCodeActionData_OmitsSelectionAndResolveReExtracts(t *testing.T) {
	s := newTestServer()
	uri := "file:///x.go"
	s.setDocument(uri, "package x\nvar a = 1 // make it two\n")
	rng := Range{Start: Position{Line: 1}, End: Position{Line: 1, Character: 24}}
	p := CodeActionParams{TextDocument: TextDocumentIdentifier{URI: uri}, Range: rng}
	ca := s.buildRewriteCodeAction(p, extractRangeText(s.getDocument(uri), rng))
	if ca == nil {
		t.Fatalf("expected rewrite action")
	}
	if strings.Contains(string(ca.Data), "selection") {
		t.Fatalf("selection must not be embedded: %s", ca.Data)
	}
	var payload codeActionPayload
	if err := json.Unmarshal(ca.Data, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Instruction != "make it two" {
		t.Fatalf("instruction = %q", payload.Instruction)
	}
	if got := s.payloadSelection(payload); got != "var a = 1" {
		t.Fatalf("re-extracted selection = %q", got)
	}
	payload.Type = "document"
	if got := s.payloadSelection(payload); got != "var a = 1 // make it two" {
		t.Fatalf("document selection = %q", got)
	}
}

func TestWriteMessage_SingleWrite(t *testing.T) {
	w := &countingWriter{}
	s := &Server{out: w}
	s.writeMessage(map[string]int{"a": 1})
	if w.writes != 1 {
		t.Fatalf("expected one write, got %d", w.writes)
	}
	if got := w.buf.String(); got != "Content-Length: 7\r\n\r\n{\"a\":1}" {
		t.Fatalf("unexpected frame %q", got)
	}
}

type countingWriter struct {
	buf    bytes.Buffer
	writes int
}

func (w *countingWriter) Write(p []byte) (int, error) {
	w.writes++
	return w.buf.Write(p)
}

func TestRun_ReturnsOnCancelWhileStdinOpen(t *testing.T) {
	pr, pw := io.Pipe()
	defer func() { _ = pw.Close() }()
	s := NewServer(pr, io.Discard, log.New(io.Discard, "", 0), ServerOptions{})
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- s.Run(ctx) }()
	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("Run returned %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("Run did not return after cancellation while stdin stayed open")
	}
}

func TestServerOptionGetters_NoRace(t *testing.T) {
	s := newTestServer()
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			s.ApplyOptions(ServerOptions{LogContext: i%2 == 0, StatusSink: nopSink{}})
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			_ = s.logContextEnabled()
			_, _ = s.isFileIgnored("file:///a.go")
			s.emitGlobalStatus(GlobalStatus{})
			s.emitLLMStartStatus("p", "m")
			_, _ = s.currentConfigStore()
		}
	}()
	wg.Wait()
}

type nopSink struct{}

func (nopSink) SetLLMStart(string, string) error { return nil }
func (nopSink) SetGlobal(GlobalStatus) error     { return nil }
