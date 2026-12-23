package llm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"strings"
	"sync"
	"time"

	"git.buetow.org/hexai/internal/llm/policy"
	"git.buetow.org/hexai/internal/logging"
)

// errCircuitOpen is returned when the shared circuit breaker is open and is
// rejecting requests during its cooldown window. It is a sentinel so callers
// and tests can detect breaker-induced failures with errors.Is.
var errCircuitOpen = errors.New("llm: circuit breaker open")

// retryPolicy describes how transient LLM HTTP failures are retried. The
// defaults are intentionally conservative: a handful of attempts with
// exponential backoff plus jitter, so that brief upstream blips (network
// resets, 5xx, 429 rate limits) are smoothed over without hammering the API or
// stalling interactive use for long.
//
// Backoff for attempt n (0-indexed) is baseDelay * 2^n, capped at maxDelay,
// with up to +/- jitterFraction random jitter to avoid thundering-herd retries.
type retryPolicy struct {
	maxAttempts    int           // total tries including the first; <=1 disables retries
	baseDelay      time.Duration // delay before the first retry
	maxDelay       time.Duration // upper bound on any single backoff
	jitterFraction float64       // 0..1 fraction of random jitter applied to each delay

	// sleep and rand are injectable seams for deterministic tests. In
	// production they default to a context-aware sleep and package rng.
	sleep     func(ctx context.Context, d time.Duration) error
	randFloat func() float64
}

// defaultRetryPolicy returns the policy used for all LLM HTTP calls. The
// concrete tuning values (attempts, backoff, jitter) live in the policy package
// so the whole resilience policy has a single source of truth. Three total
// attempts (two retries) with a 200ms base backoff keeps recovery fast for
// transient errors while staying well within typical request timeouts.
func defaultRetryPolicy() retryPolicy {
	return retryPolicy{
		maxAttempts:    policy.RetryMaxAttempts,
		baseDelay:      policy.RetryBaseDelay,
		maxDelay:       policy.RetryMaxDelay,
		jitterFraction: policy.RetryJitterFraction,
		sleep:          sleepWithContext,
		randFloat:      rand.Float64,
	}
}

// breakers holds one circuit breaker per upstream endpoint (keyed by request
// URL, which encodes provider base URL and path). Keeping breakers separate
// means an outage of one provider does not reject requests to the fallback
// provider and defeat failover. Threshold and cooldown come from the policy
// package.
var breakers sync.Map // map[string]*circuitBreaker

// breakerFor returns the circuit breaker guarding the given upstream URL,
// creating it on first use.
func breakerFor(url string) *circuitBreaker {
	if cb, ok := breakers.Load(url); ok {
		return cb.(*circuitBreaker)
	}
	cb, _ := breakers.LoadOrStore(url, newCircuitBreaker(policy.CircuitFailureThreshold, policy.CircuitCooldown))
	return cb.(*circuitBreaker)
}

// sleepWithContext sleeps for d unless ctx is cancelled first, in which case it
// returns ctx.Err(). This keeps backoff waits responsive to cancellation and
// deadlines instead of blocking blindly.
func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// backoffFor computes the (possibly jittered) delay before the given retry
// attempt index (0 = first retry). It applies exponential growth capped at
// maxDelay, then symmetric jitter of +/- jitterFraction.
func (p retryPolicy) backoffFor(attempt int) time.Duration {
	d := p.baseDelay
	for i := 0; i < attempt && d < p.maxDelay; i++ {
		d *= 2
	}
	if d > p.maxDelay {
		d = p.maxDelay
	}
	if p.jitterFraction > 0 && p.randFloat != nil {
		// Map randFloat()'s [0,1) into [-jitterFraction, +jitterFraction).
		delta := (p.randFloat()*2 - 1) * p.jitterFraction
		d += time.Duration(float64(d) * delta)
	}
	if d < 0 {
		d = 0
	}
	return d
}

// shouldRetryStatus reports whether an HTTP status code represents a transient
// server-side condition worth retrying. We retry 429 (rate limited) and 5xx
// (server errors). We deliberately do NOT retry other 4xx codes: those are
// client errors (bad request, auth, not found) that will fail identically on
// retry and must surface immediately.
func shouldRetryStatus(status int) bool {
	return status == http.StatusTooManyRequests || status >= 500
}

// isContextCancel reports whether err represents the caller's context being
// cancelled or deadlined. Such errors are client-side conditions, not upstream
// health signals, so they must not count against the shared circuit breaker:
// otherwise a few user aborts (e.g. the editor cancelling an in-flight
// completion/chat) would trip the breaker open and reject all LLM HTTP calls
// (errCircuitOpen) for every feature during the cooldown window.
func isContextCancel(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// doJSONRequestResilient wraps doJSONRequestOnce with retry-with-backoff and a
// shared circuit breaker. It retries transient network errors and retryable
// HTTP statuses (429/5xx) per the supplied policy, while respecting context
// cancellation/deadlines throughout. Non-retryable responses (including 4xx and
// any success) are returned to the caller unread so providers can parse the
// body as before.
func doJSONRequestResilient(ctx context.Context, httpClient *http.Client, url string, body []byte, headers map[string]string, accept string, policy retryPolicy, breaker *circuitBreaker) (*http.Response, error) {
	ok, probe := breaker.allow()
	if !ok {
		logging.Logf("llm/resilience ", "%scircuit open: rejecting request to %s%s", logging.AnsiRed, url, logging.AnsiBase)
		return nil, errCircuitOpen
	}
	if probe {
		// Exit paths that record nothing (context cancellation) must still
		// free the half-open probe slot. Releasing after a recorded outcome
		// is a no-op because the breaker is no longer half-open+probing.
		defer breaker.releaseProbe()
	}

	attempts := policy.maxAttempts
	if attempts < 1 {
		attempts = 1
	}

	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		resp, retryable, err := attemptJSONRequest(ctx, httpClient, url, body, headers, accept)
		if err == nil && !retryable {
			breaker.recordSuccess()
			return resp, nil
		}
		lastErr = err
		// Sleep before the next attempt unless this was the last one.
		if attempt < attempts-1 {
			if werr := waitBeforeRetry(ctx, policy, attempt, url, err); werr != nil {
				// A non-nil wait result means the context was cancelled/deadlined
				// during the backoff wait. That is a client-side condition, not an
				// upstream health signal, so it must not count against the breaker.
				if !isContextCancel(werr) && ctx.Err() == nil {
					breaker.recordFailure()
				}
				return nil, werr
			}
		}
	}
	return nil, finishExhausted(ctx, breaker, lastErr, url, attempts)
}

// finishExhausted handles the terminal case after all retry attempts are spent
// on transient failures. A client-side context cancellation/deadline is not an
// upstream health signal and must not count against the shared breaker;
// otherwise a few user aborts would trip it open and block all LLM features for
// the cooldown window. Genuine upstream failures are recorded.
//
// Trade-off: if the caller cancels right as the final attempt returns a genuine
// upstream error (e.g. a 5xx), ctx.Err() wins and the failure is not counted.
// This is intentional — a client abort is not health data — and the next
// non-cancelled failing call will still trip the breaker.
func finishExhausted(ctx context.Context, breaker *circuitBreaker, lastErr error, url string, attempts int) error {
	if isContextCancel(lastErr) || ctx.Err() != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return lastErr
	}
	breaker.recordFailure()
	if lastErr == nil {
		return fmt.Errorf("llm: request to %s failed after %d attempts", url, attempts)
	}
	return lastErr
}

// attemptJSONRequest performs a single HTTP attempt. It returns retryable=true
// when the caller should retry: either a network/transport error, or a
// retryable status (429/5xx) whose body is drained and closed so the connection
// can be reused. A non-retryable response is returned with its body intact.
func attemptJSONRequest(ctx context.Context, httpClient *http.Client, url string, body []byte, headers map[string]string, accept string) (resp *http.Response, retryable bool, err error) {
	resp, err = doJSONRequestOnce(ctx, httpClient, url, body, headers, accept)
	if err != nil {
		// Context cancellation is not a transient condition: do not retry.
		if ctx.Err() != nil {
			return nil, false, err
		}
		return nil, true, err
	}
	if shouldRetryStatus(resp.StatusCode) {
		// Preserve a bounded upstream message for failover diagnostics, then
		// drain and close so the keep-alive connection can be reused.
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		return nil, true, &HTTPError{Provider: "llm", Status: resp.StatusCode, Message: strings.TrimSpace(string(body))}
	}
	return resp, false, nil
}

// waitBeforeRetry logs the impending retry and sleeps for the policy backoff,
// returning early if the context is cancelled during the wait.
func waitBeforeRetry(ctx context.Context, policy retryPolicy, attempt int, url string, cause error) error {
	delay := policy.backoffFor(attempt)
	logging.Logf("llm/resilience ", "retry %d for %s after %s (cause: %v)", attempt+1, url, delay, cause)
	sleep := policy.sleep
	if sleep == nil {
		sleep = sleepWithContext
	}
	return sleep(ctx, delay)
}
