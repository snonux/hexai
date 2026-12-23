// Package main is the Hexai LSP entrypoint; parses flags and delegates to internal/hexailsp.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"git.buetow.org/hexai/internal"
	"git.buetow.org/hexai/internal/appconfig"
	"git.buetow.org/hexai/internal/hexailsp"
)

func main() {
	defaultLog := defaultLogPath()
	logPath := flag.String("log", defaultLog, "path to log file (optional)")
	defaultCfg := appconfig.DefaultConfigPath()
	configPath := flag.String("config", "", fmt.Sprintf("path to config file (default: %s)", defaultCfg))
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *showVersion {
		log.Println(internal.Version)
		return
	}

	// Cancel the run when the process receives an interrupt/terminate signal so
	// the LSP serve loop and any in-flight LLM requests are torn down cleanly.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go restoreSignalsOnCancel(ctx, stop)

	path := strings.TrimSpace(*configPath)
	if err := hexailsp.RunWithConfig(ctx, *logPath, path, os.Stdin, os.Stdout, os.Stderr); err != nil {
		log.Fatalf("server error: %v", err)
	}
}

// restoreSignalsOnCancel calls stop once ctx is cancelled by the first
// signal, restoring the default signal behaviour so that a second
// SIGINT/SIGTERM terminates the process even if shutdown hangs.
func restoreSignalsOnCancel(ctx context.Context, stop context.CancelFunc) {
	<-ctx.Done()
	stop()
}

// defaultLogPath returns the default LSP log file path in the state directory.
// Falls back to the system temp directory if the state directory is unavailable.
func defaultLogPath() string {
	stateDir, err := appconfig.StateDir()
	if err != nil {
		return filepath.Join(os.TempDir(), "hexai-lsp-server.log")
	}
	return filepath.Join(stateDir, "hexai-lsp-server.log")
}
