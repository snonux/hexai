package hexaicli

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"git.buetow.org/hexai/internal/appconfig"
	"git.buetow.org/hexai/internal/llm"
)

func TestCLINamedProfileCacheHits(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	cfg := appconfig.App{CoreConfig: appconfig.CoreConfig{Provider: "cloud"}, ProviderConfig: appconfig.ProviderConfig{
		ProviderProfiles: map[string]appconfig.ProviderProfile{"cloud": {Type: "openai", Model: "m1", BaseURL: "https://cloud.example/v1"}},
	}}
	jobs, err := buildCLIJobs(cfg)
	if err != nil {
		t.Fatal(err)
	}
	msgs := []llm.Message{{Role: "user", Content: "named profile cache"}}
	calls := 0
	factory := func(appconfig.App) (llm.Client, error) {
		calls++
		return &cliFailoverClient{name: "openai", text: "profile answer"}, nil
	}
	for i := 0; i < 2; i++ {
		var out bytes.Buffer
		if err := runCLIJobs(context.Background(), jobs, msgs, "", &out, &bytes.Buffer{}, factory, nil); err != nil {
			t.Fatal(err)
		}
		if out.String() != "profile answer" {
			t.Fatalf("run %d output = %q", i, out.String())
		}
	}
	if calls != 1 {
		t.Fatalf("factory calls = %d, want 1 (second run must hit the cache)", calls)
	}
}

func TestCLICacheKeyEffectiveTemperature(t *testing.T) {
	for _, tt := range []struct {
		provider, model string
		override, want  *float64
	}{
		{"ollama", "m", nil, floatPtr(0.7)},
		{"ollama", "m", floatPtr(0), floatPtr(0)},
		{"openai", "gpt-5", floatPtr(0), floatPtr(1)},
		{"openrouter", "gpt-5", floatPtr(0), floatPtr(1)},
		{"anthropic", "claude-haiku", floatPtr(0), nil},
	} {
		t.Run(tt.provider, func(t *testing.T) {
			cfg := appconfig.App{ProviderConfig: appconfig.ProviderConfig{
				ProviderProfiles: map[string]appconfig.ProviderProfile{"p": {Type: tt.provider, Model: tt.model, Temperature: floatPtr(0.7)}},
			}}
			job := cliJob{cfg: cfg, entry: appconfig.SurfaceConfig{Provider: "p", Temperature: tt.override}}
			key := cliTargetPlans(job)[0].cacheKey(nil)
			if (key.Temperature == nil) != (tt.want == nil) {
				t.Fatalf("temperature present = %t, want %t", key.Temperature != nil, tt.want != nil)
			}
			if tt.want != nil && *key.Temperature != *tt.want {
				t.Fatalf("cache temperature = %g, want %g", *key.Temperature, *tt.want)
			}
		})
	}
}

func TestCLICacheKeyIncludesBaseURL(t *testing.T) {
	mk := func(url string) cliResponseCacheKey {
		cfg := appconfig.App{CoreConfig: appconfig.CoreConfig{Provider: "p"}, ProviderConfig: appconfig.ProviderConfig{
			ProviderProfiles: map[string]appconfig.ProviderProfile{"p": {Type: "ollama", Model: "m", BaseURL: url}},
		}}
		jobs, _ := buildCLIJobs(cfg)
		return cliTargetPlans(jobs[0])[0].cacheKey(nil)
	}
	a, b := mk("http://a:11434"), mk("http://b:11434")
	if a.BaseURL == "" || a.BaseURL == b.BaseURL {
		t.Fatalf("base URLs not distinguished: %q vs %q", a.BaseURL, b.BaseURL)
	}
}

func TestCLIFallbackStreamsAndLabelsAnsweringTarget(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	client := &blockingCLIStreamer{started: make(chan struct{}), release: make(chan struct{})}
	job := cliJob{index: 0, provider: "stream", cfg: appconfig.App{CoreConfig: appconfig.CoreConfig{Provider: "stream"}}, req: requestArgs{model: "model"}, entry: appconfig.SurfaceConfig{Provider: "stream", Model: "model", FallbackProvider: "other"}}
	factory := func(cfg appconfig.App) (llm.Client, error) {
		if cfg.Provider == "other" {
			return nil, errors.New("unused")
		}
		return client, nil
	}
	var out, meta bytes.Buffer
	done := make(chan struct{})
	go func() {
		_, _ = executeCLIJobs(context.Background(), []cliJob{job}, []llm.Message{{Role: "user", Content: "fallback stream"}}, "", &out, &meta, true, factory, nil)
		close(done)
	}()
	<-client.started
	if !strings.Contains(out.String(), "chunk") {
		t.Fatal("output with fallback configured was buffered until completion")
	}
	if !strings.Contains(meta.String(), "stream:model:") {
		t.Fatalf("label missing before output: %q", meta.String())
	}
	close(client.release)
	<-done
}

func TestLoadConfigFromContextReusesPreloadedConfig(t *testing.T) {
	want := appconfig.App{CoreConfig: appconfig.CoreConfig{MaxTokens: 4242}}
	got := loadConfigFromContext(WithCLIConfig(context.Background(), want), nil)
	if got.MaxTokens != 4242 {
		t.Fatalf("MaxTokens = %d", got.MaxTokens)
	}
	if _, ok := loadedConfigFromContext(context.Background()); ok {
		t.Fatal("unexpected preloaded config")
	}
}

type rejectOutput struct {
	calls int
	err   error
}

func (w *rejectOutput) Write([]byte) (int, error) {
	w.calls++
	if w.calls > 1 {
		return 0, errors.New("unexpected additional write")
	}
	return 0, w.err
}

func TestCLIStdoutFailure(t *testing.T) {
	for _, tc := range []struct {
		name  string
		count int
		last  string
	}{
		{"stream", 1, "end"},
		{"comparison write", 2, "end\n"},
		{"comparison flush", 2, "end"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XDG_CACHE_HOME", t.TempDir())
			jobs := []cliJob{
				{entry: appconfig.SurfaceConfig{Provider: "openai", Model: "one"}},
				{index: 1, entry: appconfig.SurfaceConfig{Provider: "ollama", Model: "two"}},
			}
			factory := func(cfg appconfig.App) (llm.Client, error) {
				return &fakeStreamer{fakeClient: fakeClient{name: cfg.Provider}, chunks: []string{"start-", tc.last}}, nil
			}
			stdout := &rejectOutput{err: errors.New("output full")}
			var stderr, retry bytes.Buffer
			msgs := buildMessages("test output")
			err := runCLIJobs(t.Context(), jobs[:tc.count], msgs, "", stdout, &stderr, factory, nil)
			if !errors.Is(err, stdout.err) || stdout.calls != 1 {
				t.Errorf("stdout error = %v after %d writes, want first error and no retry", err, stdout.calls)
			}
			if strings.Contains(stderr.String(), "done provider=") || strings.Contains(stderr.String(), "cache hit") {
				t.Errorf("reported success after failed write: %q", stderr.String())
			}
			stderr.Reset()
			if err := runCLIJobs(t.Context(), jobs[:tc.count], msgs, "", &retry, &stderr, factory, nil); err != nil {
				t.Fatal(err)
			}
			if strings.Count(retry.String(), "start-end") != tc.count || (tc.count == 1 && strings.Contains(stderr.String(), "cache hit")) {
				t.Errorf("unexpected retry output %q, stderr %q", retry.String(), stderr.String())
			}
		})
	}
}
