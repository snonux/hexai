package appconfig

import (
	"context"
	"path/filepath"
	"testing"
)

func TestLayersKeepUnsetZeroValueFields(t *testing.T) {
	clearHexaiEnv(t)
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	writeFile(t, filepath.Join(dir, "hexai", "config.toml"), `
[logging]
log_preview_limit = 42

[completion]
manual_invoke_min_prefix = 3

[mcp]
slashcommand_sync = true
`)
	// A project config and an env layer that set unrelated keys must not
	// reset the global values to zero.
	writeFile(t, filepath.Join(dir, ".hexaiconfig.toml"), `
[general]
max_tokens = 77
`)
	t.Setenv("HEXAI_MAX_TOKENS", "88")
	cfg := LoadWithOptions(context.Background(), newLogger(), LoadOptions{ProjectRoot: dir})
	if cfg.LogPreviewLimit != 42 || cfg.ManualInvokeMinPrefix != 3 || !cfg.MCPSlashCommandSync {
		t.Fatalf("got LogPreviewLimit=%d ManualInvokeMinPrefix=%d sync=%v", cfg.LogPreviewLimit, cfg.ManualInvokeMinPrefix, cfg.MCPSlashCommandSync)
	}
	if cfg.MaxTokens != 88 {
		t.Fatalf("MaxTokens = %d", cfg.MaxTokens)
	}
}

func TestLaterLayersCanSetZeroAndDisableSync(t *testing.T) {
	clearHexaiEnv(t)
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	writeFile(t, filepath.Join(dir, "hexai", "config.toml"), `
[logging]
log_preview_limit = 42

[completion]
manual_invoke_min_prefix = 3

[mcp]
slashcommand_sync = true
`)
	writeFile(t, filepath.Join(dir, ".hexaiconfig.toml"), `
[completion]
manual_invoke_min_prefix = 0
`)
	t.Setenv("HEXAI_LOG_PREVIEW_LIMIT", "0")
	t.Setenv("HEXAI_MCP_SLASHCOMMAND_SYNC", "false")
	cfg := LoadWithOptions(context.Background(), newLogger(), LoadOptions{ProjectRoot: dir})
	if cfg.LogPreviewLimit != 0 || cfg.ManualInvokeMinPrefix != 0 || cfg.MCPSlashCommandSync {
		t.Fatalf("got LogPreviewLimit=%d ManualInvokeMinPrefix=%d sync=%v", cfg.LogPreviewLimit, cfg.ManualInvokeMinPrefix, cfg.MCPSlashCommandSync)
	}
}
