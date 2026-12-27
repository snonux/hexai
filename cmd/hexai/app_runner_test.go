package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"git.buetow.org/hexai/internal/appconfig"
)

func TestAppRunnerExitOnBrokenStdout(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir()) // Do not update a running tmux server.
	t.Setenv("OLLAMA_API_KEY", "")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"message":{"content":"answer"},"done":false}
{"done":true}
`)
	}))
	defer server.Close()
	reader, stdout := io.Pipe()
	_ = reader.Close()
	defer func() { _ = stdout.Close() }()
	for count := 1; count <= 2; count++ {
		runner := appRunner{loadConfig: func(string) appconfig.App {
			cfg := appconfig.App{}
			cfg.Provider, cfg.OllamaBaseURL = "ollama", server.URL
			cfg.CLIConfigs = []appconfig.SurfaceConfig{{Model: "left"}, {Model: "right"}}[:count]
			return cfg
		}}
		var stderr bytes.Buffer
		code := runner.run([]string{"hello"}, strings.NewReader(""), stdout, &stderr)
		if code != 1 || !strings.Contains(stderr.String(), io.ErrClosedPipe.Error()) {
			t.Errorf("%d jobs: exit = %d, stderr = %q, want exit 1 and broken pipe error", count, code, stderr.String())
		}
	}
}

func TestAppRunnerRun_ConfigFlagPassedToLoader(t *testing.T) {
	var gotConfigPath string
	var gotArgs []string
	runner := appRunner{
		loadConfig: func(path string) appconfig.App {
			gotConfigPath = path
			return appconfig.App{}
		},
		runCLI: func(_ context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
			gotArgs = append([]string(nil), args...)
			return nil
		},
	}

	exitCode := runner.run([]string{"--config", "/tmp/hexai.toml", "hello"}, strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{})
	if exitCode != 0 {
		t.Fatalf("exitCode = %d, want 0", exitCode)
	}
	if gotConfigPath != "/tmp/hexai.toml" {
		t.Fatalf("configPath = %q, want /tmp/hexai.toml", gotConfigPath)
	}
	wantArgs := []string{"hello"}
	if !reflect.DeepEqual(gotArgs, wantArgs) {
		t.Fatalf("cli args = %v, want %v", gotArgs, wantArgs)
	}
}
