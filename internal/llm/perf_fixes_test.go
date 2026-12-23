package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A half-open probe that ends with a client cancellation records nothing; it
// must still free the probe slot so the breaker is not stuck rejecting forever.
func TestResilient_CancelledHalfOpenProbeReleasesSlot(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	now := time.Unix(0, 0)
	cb := newCircuitBreaker(1, time.Second)
	cb.now = func() time.Time { return now }
	cb.recordFailure() // open
	now = now.Add(2 * time.Second)

	ctx, cancel := context.WithCancel(context.Background())
	policy := testPolicy(3)
	policy.sleep = func(c context.Context, _ time.Duration) error {
		cancel()
		return c.Err()
	}
	if _, err := doJSONRequestResilient(ctx, srv.Client(), srv.URL, []byte("{}"), nil, "", policy, cb); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if !cb.Allow() {
		t.Fatal("probe slot leaked: breaker rejects after a cancelled half-open probe")
	}
}

func TestCircuitBreaker_ReleaseProbeOnlyAffectsHalfOpen(t *testing.T) {
	cb := newCircuitBreaker(1, time.Hour)
	cb.releaseProbe() // closed: no-op
	cb.recordFailure()
	cb.releaseProbe() // open: must stay open
	if cb.Allow() {
		t.Fatal("releaseProbe must not reopen an open breaker")
	}
	var nilCB *circuitBreaker
	nilCB.releaseProbe()
}

func TestBreakerForIsPerUpstream(t *testing.T) {
	a, b := breakerFor("http://a.test/v1/chat"), breakerFor("http://b.test/v1/chat")
	if a == b {
		t.Fatal("different upstreams must not share a breaker")
	}
	if breakerFor("http://a.test/v1/chat") != a {
		t.Fatal("same upstream must reuse its breaker")
	}
}

type recordingStreamer struct {
	failoverTestClient
	deltas []string
	seen   *[]string
}

func (c *recordingStreamer) ChatStream(_ context.Context, _ []Message, onDelta func(string), _ ...RequestOption) error {
	for _, d := range c.deltas {
		onDelta(d)
		*c.seen = append(*c.seen, "after:"+d)
	}
	return c.err
}

func TestStreamForwardsDeltasImmediately(t *testing.T) {
	var events []string
	client := &recordingStreamer{failoverTestClient: failoverTestClient{name: "p"}, deltas: []string{"\n", "a", "b"}, seen: &events}
	var started []string
	_, err := StreamNotify(context.Background(), []Target{{Name: "p", Client: client}, {Name: "f", Client: &failoverTestClient{name: "f"}}}, nil,
		func(t Target) { started = append(started, t.Name) },
		func(d string) { events = append(events, "emit:"+d) })
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"after:\n", "emit:\na", "after:a", "emit:b", "after:b"}
	if strings.Join(events, "|") != strings.Join(want, "|") {
		t.Fatalf("events = %q, want %q", events, want)
	}
	if len(started) != 1 || started[0] != "p" {
		t.Fatalf("onStart calls = %v", started)
	}
}

func TestStreamDropsWhitespaceOfFailedTarget(t *testing.T) {
	var events []string
	primary := &recordingStreamer{failoverTestClient: failoverTestClient{name: "p", err: &HTTPError{Status: 503}}, deltas: []string{"  "}, seen: &events}
	var out strings.Builder
	target, err := Stream(context.Background(), []Target{{Name: "p", Client: primary}, {Name: "f", Client: &failoverTestClient{name: "f", chat: "ok"}}}, nil, func(d string) { out.WriteString(d) })
	if err != nil || target.Name != "f" || out.String() != "ok" {
		t.Fatalf("target=%q out=%q err=%v", target.Name, out.String(), err)
	}
}

func TestParseOllamaStreamKeepsWhitespaceTokens(t *testing.T) {
	lines := []string{
		`{"message":{"content":"a"}}`,
		`{"message":{"content":" "}}`,
		`{"message":{"content":"\n"}}`,
		`{"message":{"content":"b"},"done":true}`,
	}
	var got strings.Builder
	dec := json.NewDecoder(strings.NewReader(strings.Join(lines, "\n")))
	if err := parseOllamaStream(dec, time.Now(), func(s string) { got.WriteString(s) }); err != nil {
		t.Fatal(err)
	}
	if got.String() != "a \nb" {
		t.Fatalf("got %q", got.String())
	}
}

func sseResponse(body string) *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}
}

func TestSSEParsersAcceptDataWithoutSpace(t *testing.T) {
	var got strings.Builder
	openAI := "data:{\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\ndata: {\"choices\":[{\"delta\":{\"content\":\"y\"}}]}\ndata:[DONE]\n"
	if err := parseOpenAIStream(sseResponse(openAI), time.Now(), func(s string) { got.WriteString(s) }, "t ", "openai"); err != nil || got.String() != "xy" {
		t.Fatalf("openai got %q err=%v", got.String(), err)
	}
	got.Reset()
	anthropic := "event: content_block_delta\ndata:{\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"h\"}}\n" +
		"data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"i\"}}\n" +
		"data:{\"type\":\"message_stop\"}\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"!\"}}\n"
	if err := parseAnthropicStream(sseResponse(anthropic), time.Now(), func(s string) { got.WriteString(s) }); err != nil || got.String() != "hi" {
		t.Fatalf("anthropic got %q err=%v", got.String(), err)
	}
	errStream := "data:{\"type\":\"error\",\"error\":{\"type\":\"overloaded\",\"message\":\"busy\"}}\n"
	if err := parseAnthropicStream(sseResponse(errStream), time.Now(), func(string) {}); err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("expected stream error, got %v", err)
	}
}

func TestNewHTTPClientSharesPooledTransport(t *testing.T) {
	c1, c2 := newHTTPClient(5), newHTTPClient(10)
	if c1.Transport != c2.Transport || c1.Transport != sharedTransport {
		t.Fatal("clients must share the pooled transport")
	}
	if sharedTransport.MaxIdleConnsPerHost < 16 || !sharedTransport.ForceAttemptHTTP2 {
		t.Fatalf("transport not tuned: %+v", sharedTransport)
	}
	if c1.Timeout != 5*time.Second {
		t.Fatalf("timeout = %v", c1.Timeout)
	}
}
