package mcp

import (
	"encoding/json"
	"testing"
)

// A successful response must keep "result" even when it is nil: JSON-RPC 2.0
// requires the member, and an error response must not carry it.
func TestResponseMarshal_ResultOrError(t *testing.T) {
	cases := []struct {
		resp Response
		want string
	}{
		{Response{JSONRPC: "2.0", ID: 7}, `{"jsonrpc":"2.0","id":7,"result":null}`},
		{Response{JSONRPC: "2.0", ID: 7, Result: map[string]int{"a": 1}}, `{"jsonrpc":"2.0","id":7,"result":{"a":1}}`},
		{Response{JSONRPC: "2.0", Error: &RespError{Code: ErrCodeParseError, Message: "bad"}}, `{"jsonrpc":"2.0","id":null,"error":{"code":-32700,"message":"bad"}}`},
	}
	for _, c := range cases {
		b, err := json.Marshal(c.resp)
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != c.want {
			t.Errorf("got %s, want %s", b, c.want)
		}
	}
}
