package hexaiaction

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/hexai/internal/tmux"
)

// tmux-only flow: decision helpers removed.

func TestPersistStdin_WritesFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "in.txt")
	// Point stdin to content
	src := filepath.Join(dir, "src.txt")
	if err := os.WriteFile(src, []byte("hello world"), 0o600); err != nil {
		t.Fatalf("write src: %v", err)
	}
	f, _ := os.Open(src)
	defer func() {
		if err := f.Close(); err != nil {
			t.Errorf("failed to close temp file: %v", err)
		}
	}()
	if err := persistStdin(path, f); err != nil {
		t.Fatalf("persistStdin: %v", err)
	}
	b, _ := os.ReadFile(path)
	if string(b) != "hello world" {
		t.Fatalf("unexpected content %q", string(b))
	}
}

func TestEchoThrough(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "in.txt")
	out := filepath.Join(dir, "out.txt")
	_ = os.WriteFile(in, []byte("hello"), 0o600)
	if err := echoThrough(in, out, os.Stdin, os.Stdout); err != nil {
		t.Fatalf("echoThrough: %v", err)
	}
	b, _ := os.ReadFile(out)
	if string(b) != "hello" {
		t.Fatalf("unexpected: %q", string(b))
	}
}

func TestEchoThrough_StdinStdout(t *testing.T) {
	// set stdin
	rIn, wIn, _ := os.Pipe()
	_, _ = wIn.Write([]byte("PIPE"))
	_ = wIn.Close()
	// capture stdout
	r, w, _ := os.Pipe()
	if err := echoThrough("", "", rIn, w); err != nil {
		t.Fatalf("echoThrough: %v", err)
	}
	_ = w.Close()
	data, _ := io.ReadAll(r)
	if string(data) != "PIPE" {
		t.Fatalf("stdout: %q", string(data))
	}
}

func TestRunInTmuxParent_Stubbed(t *testing.T) {
	dir := t.TempDir()
	// set stdin content
	r, w, _ := os.Pipe()
	_, _ = w.Write([]byte("input"))
	_ = w.Close()
	// capture stdout
	rout, wout, _ := os.Pipe()
	runner := commandRunner{osExecutable: func() (string, error) { return "/bin/hexai-tmux-action", nil }}
	runner.popupRun = func(opts tmux.PopupOpts, argv []string) error {
		for i := 0; i < len(argv)-1; i++ {
			if argv[i] == "-outfile" && i+1 < len(argv) {
				_ = os.WriteFile(argv[i+1], []byte("OUT:"+strings.Join(argv, ",")), 0o600)
				break
			}
		}
		return nil
	}
	if err := runner.runInTmuxParent(context.Background(), r, wout, "", "", ""); err != nil {
		t.Fatalf("runInTmuxParent: %v", err)
	}
	_ = wout.Close()
	got, _ := io.ReadAll(rout)
	if !strings.HasPrefix(string(got), "OUT:") {
		t.Fatalf("unexpected stdout: %q", string(got))
	}
	_ = dir
}

func TestRunInTmuxParent_ExecutableError(t *testing.T) {
	runner := commandRunner{osExecutable: func() (string, error) { return "", fmt.Errorf("no exe") }}
	r, w, _ := os.Pipe()
	_, _ = w.Write([]byte("x"))
	_ = w.Close()
	if err := runner.runInTmuxParent(context.Background(), r, io.Discard, "", "", ""); err == nil {
		t.Fatal("expected error from missing executable")
	}
}

func TestRunInTmuxParent_PopupError(t *testing.T) {
	runner := commandRunner{
		osExecutable: func() (string, error) { return "/bin/hexai-tmux-action", nil },
		popupRun:     func(_ tmux.PopupOpts, _ []string) error { return fmt.Errorf("popup failed") },
	}
	r, w, _ := os.Pipe()
	_, _ = w.Write([]byte("x"))
	_ = w.Close()
	if err := runner.runInTmuxParent(context.Background(), r, io.Discard, "", "", ""); err == nil {
		t.Fatal("expected popup error")
	}
}

func TestRunChild_StdoutAndOutfile(t *testing.T) {
	// Outfile mode
	dir := t.TempDir()
	in := filepath.Join(dir, "in.txt")
	out := filepath.Join(dir, "out.txt")
	_ = os.WriteFile(in, []byte("sel"), 0o600)
	runner := commandRunner{run: func(_ context.Context, _ io.Reader, w io.Writer, _ io.Writer) error {
		_, _ = io.WriteString(w, "RESULT")
		return nil
	}}
	if err := runner.runChild(context.Background(), in, out, io.Discard, io.Discard); err != nil {
		t.Fatalf("runChild: %v", err)
	}
	b, _ := os.ReadFile(out)
	if len(b) == 0 {
		t.Fatalf("expected some output")
	}
	// Stdout mode
	r, w, _ := os.Pipe()
	if err := runner.runChild(context.Background(), in, "", w, io.Discard); err != nil {
		t.Fatalf("runChild: %v", err)
	}
	_ = w.Close()
	buf, _ := io.ReadAll(r)
	if len(buf) == 0 {
		t.Fatalf("expected stdout output")
	}
}

func TestWaitForFile_Timeout(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "nope")
	if err := waitForFile(context.Background(), p, 10*time.Millisecond); err == nil {
		t.Fatal("expected timeout error")
	}
}

func TestOpenIO_InfileOutfile(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "i")
	out := filepath.Join(dir, "o")
	_ = os.WriteFile(in, []byte("X"), 0o600)
	r, w, ci, co, err := openIO(in, out)
	if err != nil {
		t.Fatalf("openIO: %v", err)
	}
	defer ci()
	defer co()
	if _, err := io.Copy(w, r); err != nil {
		t.Fatalf("copy: %v", err)
	}
	b, _ := os.ReadFile(out)
	if string(b) != "X" {
		t.Fatalf("got %q", string(b))
	}
}

func TestRunInTmuxParent_ForwardsConfigPath(t *testing.T) {
	var gotArgv []string
	runner := commandRunner{osExecutable: func() (string, error) { return "/bin/hexai-tmux-action", nil }}
	runner.popupRun = func(_ tmux.PopupOpts, argv []string) error {
		gotArgv = argv
		for i := 0; i < len(argv)-1; i++ {
			if argv[i] == "-outfile" {
				_ = os.WriteFile(argv[i+1], []byte("ok"), 0o600)
			}
		}
		return nil
	}
	ctx := WithConfigPath(context.Background(), "/tmp/custom.toml")
	if err := runner.runInTmuxParent(ctx, strings.NewReader("in"), io.Discard, "", "", ""); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(gotArgv, " ")
	if !strings.Contains(joined, "-config /tmp/custom.toml") {
		t.Fatalf("child argv missing -config: %v", gotArgv)
	}
}
