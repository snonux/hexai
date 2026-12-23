package llm

import (
	"net/http"
	"strings"
	"time"
)

// sharedTransport is the connection pool used by every provider client. It is
// cloned from http.DefaultTransport but keeps more idle connections per host
// (the default of 2 forces new TLS handshakes under concurrent completions)
// and opts into HTTP/2 even with the customised transport.
var sharedTransport = newSharedTransport()

func newSharedTransport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.MaxIdleConns = 64
	t.MaxIdleConnsPerHost = 16
	t.ForceAttemptHTTP2 = true
	return t
}

// newHTTPClient returns an HTTP client with the given timeout in seconds that
// shares the package-level connection pool.
func newHTTPClient(timeoutSec int) *http.Client {
	return &http.Client{Timeout: time.Duration(timeoutSec) * time.Second, Transport: sharedTransport}
}

// sseData extracts the payload of a server-sent-events "data:" line. Per the
// SSE spec the single space after the colon is optional.
func sseData(line string) (string, bool) {
	rest, ok := strings.CutPrefix(line, "data:")
	if !ok {
		return "", false
	}
	return strings.TrimPrefix(rest, " "), true
}
