package llm

import (
	"encoding/json"
	"testing"
)

func TestAnthropicRequestTemperature(t *testing.T) {
	defaultTemp := 0.2
	tests := []struct {
		model       string
		temperature float64
		defaultTemp *float64
		want        any
	}{
		{"claude-haiku-4-5", 0, &defaultTemp, nil},
		{"claude-haiku-4-5-20251001", 0.7, &defaultTemp, nil},
		{"claude-3-5-haiku-20241022", 0.7, nil, nil},
		{"claude-3-haiku-20240307", 0, &defaultTemp, nil},
		{"Haiku", 0.7, &defaultTemp, nil},
		{"claude-sonnet-4-5", 0, &defaultTemp, 0.0},
		{"claude-sonnet-4-5", 0.7, &defaultTemp, 0.7},
		{"claude-opus-4-1", 0.7, nil, 0.7},
		{"claude-opus-4-1", 0, nil, 0.0},
	}
	for _, tt := range tests {
		for _, stream := range []bool{false, true} {
			t.Run(tt.model, func(t *testing.T) {
				client := newAnthropic("", "claude-sonnet-4-5", "test-key", tt.defaultTemp)
				opts := client.resolveOptions([]RequestOption{WithModel(tt.model), WithTemperature(tt.temperature)})
				req := buildAnthropicChatRequest(opts, nil, client.defaultModel, client.defaultTemperature, stream)
				checkRequestTemperature(t, req, tt.want)
			})
		}
	}
}

func checkRequestTemperature(t *testing.T, req, want any) {
	t.Helper()
	body, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(body, &fields); err != nil {
		t.Fatal(err)
	}
	if opts, ok := fields["options"].(map[string]any); ok {
		fields = opts
	}
	got, present := fields["temperature"]
	if got != want || present != (want != nil) {
		t.Errorf("temperature = %v (present=%t), want %v; body=%s", got, present, want, body)
	}
}

func TestProviderRequestTemperature(t *testing.T) {
	defaultTemp := 0.7
	for _, tt := range []struct {
		name     string
		opt      RequestOption
		fallback *float64
		want     any
	}{
		{"omitted", nil, &defaultTemp, 0.7},
		{"zero", WithTemperature(0), &defaultTemp, 0.0},
		{"nonzero", WithTemperature(0.3), &defaultTemp, 0.3},
		{"no default", nil, nil, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			opts := Options{Model: "model"}
			if tt.opt != nil {
				tt.opt(&opts)
			}
			for _, stream := range []bool{false, true} {
				checkRequestTemperature(t, buildOllamaRequest(opts, nil, tt.fallback, stream), tt.want)
				checkRequestTemperature(t, buildOAChatRequest(opts, nil, tt.fallback, stream, ""), tt.want)
				checkRequestTemperature(t, buildAnthropicChatRequest(opts, nil, "", tt.fallback, stream), tt.want)
				gpt := opts
				gpt.Model = "gpt-5"
				checkRequestTemperature(t, buildOAChatRequest(gpt, nil, tt.fallback, stream, ""), 1.0)
			}
		})
	}
}
