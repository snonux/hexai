package llm

import (
	"context"
	"fmt"
	"strings"
)

// Target identifies one configured provider profile and its client.
type Target struct {
	// ID is an optional caller-defined identifier returned unchanged with
	// the target that answered, so callers can map results back to their
	// own configuration without comparing clients.
	ID      string
	Name    string
	Model   string
	Client  Client
	Options []RequestOption
}

// Result records which target produced a successful response.
type Result struct {
	Target Target
	Text   string
}

// Chat tries targets in order, moving to the next target only for an outage
// error. The request options are applied unchanged to every target.
func Chat(ctx context.Context, targets []Target, messages []Message, opts ...RequestOption) (Result, error) {
	var failures []string
	for _, target := range targets {
		if target.Client == nil {
			continue
		}
		targetOpts := opts
		if target.Options != nil {
			targetOpts = target.Options
		}
		text, err := target.Client.Chat(ctx, messages, targetOpts...)
		if err == nil {
			return Result{Target: target, Text: text}, nil
		}
		if !ShouldFailover(ctx, err) {
			return Result{}, err
		}
		failures = append(failures, targetFailure(target, err))
	}
	return Result{}, combineFailures(failures)
}

// Stream tries targets in order. A target that emits any non-whitespace chunk
// owns the request: from that point deltas are forwarded to onDelta as they
// arrive, and a later error is returned without trying another target. Only
// leading whitespace is held back, so a target that fails before producing
// real output can still fail over without leaving stray text behind.
func Stream(ctx context.Context, targets []Target, messages []Message, onDelta func(string), opts ...RequestOption) (Target, error) {
	return StreamNotify(ctx, targets, messages, nil, onDelta, opts...)
}

// StreamNotify is Stream with an onStart callback that is invoked once with
// the owning target right before its first output is forwarded. Callers use
// it to label streamed output with the target that actually answered.
func StreamNotify(ctx context.Context, targets []Target, messages []Message, onStart func(Target), onDelta func(string), opts ...RequestOption) (Target, error) {
	var failures []string
	for _, target := range targets {
		if target.Client == nil {
			continue
		}
		fw := &streamForwarder{onDelta: onDelta}
		if onStart != nil {
			fw.onStart = func() { onStart(target) }
		}
		err := streamTarget(ctx, target, messages, fw.write, opts)
		if err == nil {
			fw.flush()
			return target, nil
		}
		if fw.emitted || !ShouldFailover(ctx, err) {
			fw.flush()
			return target, err
		}
		failures = append(failures, targetFailure(target, err))
	}
	return Target{}, combineFailures(failures)
}

// streamTarget runs one target, streaming natively when supported and falling
// back to a single delta from Chat otherwise.
func streamTarget(ctx context.Context, target Target, messages []Message, onDelta func(string), opts []RequestOption) error {
	if target.Options != nil {
		opts = target.Options
	}
	if streamer, ok := target.Client.(Streamer); ok {
		return streamer.ChatStream(ctx, messages, onDelta, opts...)
	}
	text, err := target.Client.Chat(ctx, messages, opts...)
	if err == nil {
		onDelta(text)
	}
	return err
}

// streamForwarder buffers leading whitespace-only deltas and forwards
// everything immediately once the first non-whitespace delta arrives.
type streamForwarder struct {
	onStart func()
	onDelta func(string)
	pending strings.Builder
	emitted bool
}

func (f *streamForwarder) write(delta string) {
	if f.emitted {
		f.onDelta(delta)
		return
	}
	f.pending.WriteString(delta)
	if strings.TrimSpace(delta) != "" {
		f.emitted = true
		f.flush()
	}
}

// flush forwards any buffered output. It is a no-op when nothing is pending.
func (f *streamForwarder) flush() {
	if f.pending.Len() == 0 {
		return
	}
	if f.onStart != nil {
		f.onStart()
		f.onStart = nil
	}
	f.onDelta(f.pending.String())
	f.pending.Reset()
}

// CodeCompletion tries provider-native completion implementations in order.
// Targets without native support are skipped so callers can choose a generic
// chat completion route explicitly.
func CodeCompletion(ctx context.Context, targets []Target, prompt, suffix string, n int, language string, temperature float64) ([]string, Target, error) {
	var failures []string
	for _, target := range targets {
		completer, ok := target.Client.(CodeCompleter)
		if !ok {
			continue
		}
		suggestions, err := completer.CodeCompletion(ctx, prompt, suffix, n, language, temperature)
		if err == nil {
			return suggestions, target, nil
		}
		// A caller trying one target at a time needs the original error
		// to decide whether to retry with another target's temperature.
		if len(targets) == 1 || !ShouldFailover(ctx, err) {
			return nil, target, err
		}
		failures = append(failures, targetFailure(target, err))
	}
	return nil, Target{}, combineFailures(failures)
}

func targetFailure(target Target, err error) string {
	name := strings.TrimSpace(target.Name)
	if name == "" {
		name = target.Client.Name()
	}
	return fmt.Sprintf("%s:%s: %v", name, strings.TrimSpace(target.Model), err)
}

func combineFailures(failures []string) error {
	if len(failures) == 0 {
		return fmt.Errorf("llm: no configured provider target available")
	}
	return fmt.Errorf("llm: all provider targets failed: %s", strings.Join(failures, "; "))
}
