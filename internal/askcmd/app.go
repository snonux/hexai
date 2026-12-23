// Package askcmd provides the shared entry point for ask and nask.
package askcmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"git.buetow.org/hexai/internal/askcli"
)

// dispatcher is the minimal interface runMain depends on; it matches
// (*askcli.Dispatcher).Dispatch so a real dispatcher satisfies it directly.
type dispatcher interface {
	Dispatch(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) (int, error)
}

type app struct {
	newDispatcher func() dispatcher
}

func newApp() *app {
	return &app{newDispatcher: func() dispatcher { return askcli.NewDispatcher(nil) }}
}

// Run dispatches a task command and returns its process exit code.
func Run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	return newApp().runMain(args, stdin, stdout, stderr)
}

// runMain dispatches the command and returns the process exit code; errors
// are printed to stderr. The dispatcher's exit code is returned regardless
// of err so callers see Taskwarrior's own exit code on failure paths.
func (a *app) runMain(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	ctx, stop := interruptContext(context.Background())
	defer stop()
	code, err := a.newDispatcher().Dispatch(ctx, args, stdin, stdout, stderr)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
	}
	return code
}

// interruptContext returns a context cancelled by Ctrl-C or SIGTERM, so a
// command waiting on the repo lock or a Taskwarrior subprocess stops cleanly.
// After the first signal the default handling is restored, so a second Ctrl-C
// terminates the process immediately.
func interruptContext(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-ctx.Done()
		stop()
	}()
	return ctx, stop
}
