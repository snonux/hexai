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
