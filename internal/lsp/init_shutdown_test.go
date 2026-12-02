package lsp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"strings"
	"testing"
	"time"
)

func TestHandleShutdown_Replies(t *testing.T) {
	var out bytes.Buffer
	s := &Server{logger: log.New(io.Discard, "", 0), docs: make(map[string]*document), out: &out}
	initServerDefaults(s)
	req := Request{JSONRPC: "2.0", ID: json.RawMessage("12"), Method: "shutdown"}
	out.Reset()
	s.handleShutdown(req)
	resp := captureResponse(t, &out)
	if string(resp.ID) != "12" || resp.Error != nil {
		t.Fatalf("unexpected shutdown response: %+v", resp)
	}
}

// The shutdown reply must carry "result":null: JSON-RPC 2.0 requires the
// member on success, and Helix drops a server whose reply lacks it.
func TestHandleShutdown_ReplyHasNullResult(t *testing.T) {
	var out bytes.Buffer
	s := &Server{logger: log.New(io.Discard, "", 0), docs: make(map[string]*document), out: &out}
	initServerDefaults(s)
	s.handleShutdown(Request{JSONRPC: "2.0", ID: json.RawMessage("1"), Method: "shutdown"})
	raw := out.String()
	body := raw[strings.Index(raw, "\r\n\r\n")+4:]
	if want := `{"jsonrpc":"2.0","id":1,"result":null}`; body != want {
		t.Fatalf("shutdown reply = %s, want %s", body, want)
	}
}

func TestResponseMarshal_ErrorOmitsResult(t *testing.T) {
	b, err := json.Marshal(Response{JSONRPC: "2.0", Error: &RespError{Code: -32601, Message: "nope"}})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"jsonrpc":"2.0","id":null,"error":{"code":-32601,"message":"nope"}}`; string(b) != want {
		t.Fatalf("error reply = %s, want %s", b, want)
	}
}

func TestHandleShutdown_CancelsServerContext(t *testing.T) {
	var out bytes.Buffer
	s := NewServer(bytes.NewReader(nil), &out, log.New(io.Discard, "", 0), ServerOptions{})
	req := Request{JSONRPC: "2.0", ID: json.RawMessage("12"), Method: "shutdown"}
	s.handleShutdown(req)

	ctx, cancel := s.requestTimeoutContext(2 * time.Second)
	defer cancel()
	select {
	case <-ctx.Done():
		if !errors.Is(ctx.Err(), context.Canceled) {
			t.Fatalf("expected canceled context, got %v", ctx.Err())
		}
	default:
		t.Fatalf("expected canceled context after shutdown")
	}
}

func TestHandleExit_CancelsServerContext(t *testing.T) {
	var out bytes.Buffer
	s := NewServer(bytes.NewReader(nil), &out, log.New(io.Discard, "", 0), ServerOptions{})
	s.handleExit()
	if !s.exited.Load() {
		t.Fatalf("expected exited flag to be set")
	}

	ctx, cancel := s.requestTimeoutContext(2 * time.Second)
	defer cancel()
	select {
	case <-ctx.Done():
		if !errors.Is(ctx.Err(), context.Canceled) {
			t.Fatalf("expected canceled context, got %v", ctx.Err())
		}
	default:
		t.Fatalf("expected canceled context after exit")
	}
}
