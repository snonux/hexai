package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"strings"
	"testing"

	"git.buetow.org/hexai/internal/promptstore"
)

func TestServerIgnoresUnknownNotifications(t *testing.T) {
	out := &bytes.Buffer{}
	server := NewServer(&bytes.Buffer{}, out, log.New(io.Discard, "", 0), &mockPromptStore{prompts: map[string]*promptstore.Prompt{}}, nil)
	server.handle(Request{JSONRPC: "2.0", Method: "notifications/unknown"})
	if out.Len() != 0 {
		t.Fatalf("notification got a response: %q", out.String())
	}
}

func TestServerRunsMutationsInArrivalOrder(t *testing.T) {
	in, out := &bytes.Buffer{}, &bytes.Buffer{}
	store := &mockPromptStore{prompts: map[string]*promptstore.Prompt{}}
	server := NewServer(in, out, log.New(io.Discard, "", 0), store, nil)
	server.initialized = true
	const n = 20
	for i := 0; i < n; i++ {
		params, _ := json.Marshal(CreatePromptRequest{
			Name:     fmt.Sprintf("p%02d", i),
			Title:    "t",
			Messages: []PromptMessage{{Role: "user", Content: MessageContent{Type: "text", Text: "x"}}},
		})
		if err := sendRequest(in, Request{JSONRPC: "2.0", ID: i, Method: "prompts/create", Params: params}); err != nil {
			t.Fatal(err)
		}
	}
	if err := server.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	next := 0
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var resp struct {
			ID *int `json:"id"`
		}
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.ID == nil {
			continue // list_changed notification
		}
		if *resp.ID != next {
			t.Fatalf("response id %d, want %d", *resp.ID, next)
		}
		next++
	}
	if next != n {
		t.Fatalf("got %d responses, want %d", next, n)
	}
}
