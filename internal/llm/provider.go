// Package llm defines LLM provider interfaces, request options, configuration, and factory to build a client from config.
package llm

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sort"
	"strings"
	"sync"
)

// HTTPError preserves the upstream status and provider message for callers
// that need to decide whether another configured target should be attempted.
type HTTPError struct {
	Provider string
	Status   int
	Message  string
}

// Error formats an upstream HTTP failure without exposing credentials.
func (e *HTTPError) Error() string {
	if strings.TrimSpace(e.Message) == "" {
		return fmt.Sprintf("%s http error: status %d", e.Provider, e.Status)
	}
	return fmt.Sprintf("%s error: %s (status %d)", e.Provider, e.Message, e.Status)
}

// StatusCode returns the upstream HTTP status.
func (e *HTTPError) StatusCode() int { return e.Status }

// ShouldFailover reports whether an upstream failure is suitable for a
// configured fallback target. User cancellation and invalid requests are not
// failover conditions.
func ShouldFailover(ctx context.Context, err error) bool {
	if err == nil || isContextCancel(ctx, err) {
		return false
	}
	if errors.Is(err, errCircuitOpen) {
		return true
	}
	var httpErr *HTTPError
	if errors.As(err, &httpErr) {
		return shouldRetryStatus(httpErr.Status) ||
			((httpErr.Status == 402 || httpErr.Status == 403) && containsQuotaLanguage(httpErr.Message))
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "connection refused") ||
		strings.Contains(message, "connection reset") ||
		strings.Contains(message, "i/o timeout")
}

func containsQuotaLanguage(message string) bool {
	message = strings.ToLower(message)
	for _, word := range []string{"credit", "quota", "billing", "rate limit", "rate_limit", "insufficient"} {
		if strings.Contains(message, word) {
			return true
		}
	}
	return false
}

// Message represents a chat-style prompt message.
type Message struct {
	Role    string
	Content string
}

// Client is a minimal LLM provider interface.
// Future providers (Ollama, etc.) should implement this.
type Client interface {
	// Chat sends chat messages and returns the assistant text.
	Chat(ctx context.Context, messages []Message, opts ...RequestOption) (string, error)
	// Name returns the provider's short name (e.g., "openai", "ollama").
	Name() string
	// DefaultModel returns the configured default model name.
	DefaultModel() string
}

// Streamer is an optional interface that providers may implement to support
// token-by-token streaming responses. Callers can type-assert to Streamer and
// fall back to Client.Chat when not implemented.
type Streamer interface {
	// ChatStream sends chat messages and invokes onDelta with incremental text
	// chunks as they are produced by the model. Implementations should call
	// onDelta with empty strings sparingly (prefer only non-empty chunks).
	ChatStream(ctx context.Context, messages []Message, onDelta func(string), opts ...RequestOption) error
}

// CodeCompleter is an optional interface for providers that support a
// prompt/suffix code-completion API (e.g., Copilot Codex endpoint). Clients
// can type-assert to this and prefer it over chat when available.
type CodeCompleter interface {
	// CodeCompletion requests up to n suggestions given a left-hand prompt and
	// right-hand suffix around the cursor. Language is advisory and may be
	// ignored. Temperature applies when provider supports it.
	CodeCompletion(ctx context.Context, prompt string, suffix string, n int, language string, temperature float64) ([]string, error)
}

// Options for a request. Providers may ignore unsupported fields.
type Options struct {
	Model          string
	Temperature    float64
	MaxTokens      int
	Stop           []string
	temperatureSet bool
}

// RequestOption mutates Options.
type RequestOption func(*Options)

// WithModel sets the model name for a request.
func WithModel(model string) RequestOption { return func(o *Options) { o.Model = model } }

// WithTemperature overrides the provider default, including when t is zero.
func WithTemperature(t float64) RequestOption {
	return func(o *Options) {
		o.Temperature = t
		o.temperatureSet = true
	}
}

func (o Options) temperatureOr(fallback *float64) *float64 {
	// Nonzero values also support callers constructing Options directly.
	if o.temperatureSet || o.Temperature != 0 {
		return &o.Temperature
	}
	return fallback
}

// ModelTemperature applies model constraints to a resolved sampling temperature.
// The request body and cache key must agree even if the model ignores an override.
func ModelTemperature(provider, model string, temp *float64) *float64 {
	switch provider {
	case "openai", "openrouter":
		if requiresMaxCompletionTokens(model) && (temp == nil || *temp != 1) {
			forced := 1.0
			return &forced
		}
	case "anthropic":
		if strings.Contains(strings.ToLower(model), "haiku") {
			return nil
		}
	}
	return temp
}

// WithMaxTokens sets the maximum number of tokens to generate.
func WithMaxTokens(n int) RequestOption { return func(o *Options) { o.MaxTokens = n } }

// WithStop sets custom stop sequences for a request.
func WithStop(stop ...string) RequestOption {
	return func(o *Options) { o.Stop = append([]string{}, stop...) }
}

// Config defines provider configuration read from the Hexai config file.
type Config struct {
	Provider       string
	RequestTimeout int // seconds; 0 means use the provider default (see internal/llm/policy)
	// OpenAI options
	OpenAIBaseURL     string
	OpenAIModel       string
	OpenAITemperature *float64
	// OpenRouter options
	OpenRouterBaseURL     string
	OpenRouterModel       string
	OpenRouterTemperature *float64
	// Ollama options
	OllamaBaseURL     string
	OllamaModel       string
	OllamaTemperature *float64
	// Anthropic options
	AnthropicBaseURL     string
	AnthropicModel       string
	AnthropicTemperature *float64
}

// ProviderKeys contains API credentials used by provider factories.
// OllamaAPIKey is optional: it enables auth against Ollama Cloud while a local
// Ollama server still works with an empty key.
type ProviderKeys struct {
	OpenAIAPIKey     string
	OpenRouterAPIKey string
	AnthropicAPIKey  string
	OllamaAPIKey     string
}

// ProviderFactory builds an LLM client for a named provider.
type ProviderFactory func(cfg Config, keys ProviderKeys) (Client, error)

// providerRegistry is a package-level singleton populated via RegisterAllProviders.
// Callers (binaries and tests) must call RegisterAllProviders before creating any
// clients. The RWMutex makes the map safe for concurrent reads once populated.
var (
	providerRegistryMu    sync.RWMutex
	providerRegistry      = map[string]ProviderFactory{}
	registerProvidersOnce sync.Once
	// registerProvidersErr caches the outcome of the one-time built-in
	// registration so repeated RegisterAllProviders calls return it too.
	registerProvidersErr error
)

// RegisterProvider registers a provider factory by normalized name. It returns
// an error on an empty name, a nil factory, or a duplicate registration instead
// of panicking, so callers can decide how to handle misconfiguration. Returning
// an error keeps registration composable and testable without recover().
func RegisterProvider(name string, factory ProviderFactory) error {
	normalized := normalizeProvider(name)
	if normalized == "" {
		return errors.New("llm: provider name cannot be empty")
	}
	if factory == nil {
		return errors.New("llm: provider factory cannot be nil")
	}
	providerRegistryMu.Lock()
	defer providerRegistryMu.Unlock()
	if _, exists := providerRegistry[normalized]; exists {
		return fmt.Errorf("llm: provider already registered: %s", normalized)
	}
	providerRegistry[normalized] = factory
	return nil
}

// RegisterAllProviders registers all built-in LLM providers (anthropic, openai,
// openrouter, ollama). It is safe to call from multiple entry points
// because the actual registration runs only once via sync.Once. The error from
// the one-time registration is cached so every caller observes the same result,
// even though sync.Once only runs the closure once.
func RegisterAllProviders() error {
	registerProvidersOnce.Do(func() {
		builtins := []struct {
			name    string
			factory ProviderFactory
		}{
			{"anthropic", anthropicProviderFactory},
			{"openai", openAIProviderFactory},
			{"openrouter", openRouterProviderFactory},
			{"ollama", ollamaProviderFactory},
		}
		for _, b := range builtins {
			if err := RegisterProvider(b.name, b.factory); err != nil {
				registerProvidersErr = err
				return
			}
		}
	})
	return registerProvidersErr
}

// NewFromConfig creates an LLM client using only the supplied configuration.
// API keys are supplied separately and may be read from the environment by the
// caller. ollamaAPIKey is optional and only used when targeting Ollama Cloud;
// a local Ollama server works with an empty value.
func NewFromConfig(cfg Config, openAIAPIKey, openRouterAPIKey, anthropicAPIKey, ollamaAPIKey string) (Client, error) {
	provider := normalizeProvider(cfg.Provider)
	if provider == "" {
		provider = "ollama"
	}

	factory, ok := lookupProviderFactory(provider)
	if !ok {
		return nil, unknownProviderError(provider)
	}

	return factory(cfg, ProviderKeys{
		OpenAIAPIKey:     openAIAPIKey,
		OpenRouterAPIKey: openRouterAPIKey,
		AnthropicAPIKey:  anthropicAPIKey,
		OllamaAPIKey:     ollamaAPIKey,
	})
}

func normalizeProvider(provider string) string {
	return strings.ToLower(strings.TrimSpace(provider))
}

func lookupProviderFactory(provider string) (ProviderFactory, bool) {
	providerRegistryMu.RLock()
	defer providerRegistryMu.RUnlock()
	factory, ok := providerRegistry[provider]
	return factory, ok
}

// DefaultTemperature supplies the built-in sampling default when unconfigured.
func DefaultTemperature(configured *float64) *float64 {
	if configured != nil {
		return configured
	}
	v := 0.2
	return &v
}

func missingAPIKeyError(provider string, envVars ...string) error {
	name := providerDisplayName(provider)
	if len(envVars) == 0 {
		return fmt.Errorf("missing %s API key", name)
	}
	return fmt.Errorf("missing %s API key for provider %s; set %s", name, normalizeProvider(provider), joinEnvVars(envVars))
}

func unknownProviderError(provider string) error {
	return fmt.Errorf("unknown LLM provider %q; supported providers: %s", provider, strings.Join(supportedProviders(), ", "))
}

func providerDisplayName(provider string) string {
	switch normalizeProvider(provider) {
	case "openai":
		return "OpenAI"
	case "openrouter":
		return "OpenRouter"
	case "anthropic":
		return "Anthropic"
	default:
		return provider
	}
}

func joinEnvVars(envVars []string) string {
	switch len(envVars) {
	case 0:
		return ""
	case 1:
		return envVars[0]
	case 2:
		return envVars[0] + " or " + envVars[1]
	default:
		return strings.Join(envVars[:len(envVars)-1], ", ") + ", or " + envVars[len(envVars)-1]
	}
}

func supportedProviders() []string {
	providerRegistryMu.RLock()
	defer providerRegistryMu.RUnlock()
	names := make([]string, 0, len(providerRegistry))
	for name := range providerRegistry {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
