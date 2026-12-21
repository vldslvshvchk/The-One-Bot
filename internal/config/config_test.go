package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadAndValidate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.env")
	content := `# comment
TG_BOT_TOKEN='123:abc'
TG_CHAT_ID="42"
DISABLE_IPV6=false
NET_POLL_INTERVAL=5
ENABLED_MODULES=system, netwatch
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate failed: %v", err)
	}
	if cfg.BotToken != "123:abc" {
		t.Fatalf("unexpected token: %q", cfg.BotToken)
	}
	if cfg.ChatID != 42 {
		t.Fatalf("unexpected chat id: %d", cfg.ChatID)
	}
	if cfg.DisableIPv6 {
		t.Fatalf("expected DisableIPv6=false")
	}
	if cfg.NetPollInterval != 10 {
		t.Fatalf("expected clamped NetPollInterval=10, got %d", cfg.NetPollInterval)
	}
	if !cfg.HasModule("system") || !cfg.HasModule("netwatch") || cfg.HasModule("unknown") {
		t.Fatalf("unexpected modules: %v", cfg.EnabledModules)
	}
}
