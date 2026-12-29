package updater

import "testing"

func TestIsNewer(t *testing.T) {
	cases := []struct {
		cur, cand string
		want      bool
	}{
		{"v0.2.0", "v0.3.0", true},
		{"v0.2.0", "v0.2.1", true},
		{"v0.2.0", "v1.0.0", true},
		{"v0.2.0", "v0.2.0", false},
		{"v0.3.0", "v0.2.9", false},
		{"dev", "v0.3.0", false},
		{"v0.2.0", "invalid", false},
		{"v0.3.0-rc1", "v0.3.0", true},
		{"v0.3.0", "v0.3.0-rc1", false},
		{"v1.0.0-alpha.2", "v1.0.0-alpha.10", true},
		{"v1.0.0-alpha.10", "v1.0.0-alpha.2", false},
		{"v1.0.0-1", "v1.0.0-alpha", true},
	}
	for _, tc := range cases {
		if got := IsNewer(tc.cur, tc.cand); got != tc.want {
			t.Errorf("IsNewer(%q, %q) = %v, want %v", tc.cur, tc.cand, got, tc.want)
		}
	}
}

func TestFindChecksum(t *testing.T) {
	sum := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	text := sum + "  the-one-bot-v0.3.0-linux-arm64.tar.gz\n"
	got, ok := FindChecksum(text, "the-one-bot-v0.3.0-linux-arm64.tar.gz")
	if !ok || got != sum {
		t.Fatalf("FindChecksum() = (%q, %v), want (%q, true)", got, ok, sum)
	}
	if _, ok := FindChecksum(text, "other.tar.gz"); ok {
		t.Fatal("expected not found for missing file")
	}
}

func TestBuildRestartScript(t *testing.T) {
	got := buildRestartScript("/opt/etc/init.d/S98theonebot", "/opt/var/log/the-one-bot.log")
	want := "sleep 3; '/opt/etc/init.d/S98theonebot' restart >> '/opt/var/log/the-one-bot.log' 2>&1"
	if got != want {
		t.Fatalf("buildRestartScript() = %q, want %q", got, want)
	}

	escaped := shellQuote("/tmp/it's here")
	if escaped != `'/tmp/it'\''s here'` {
		t.Fatalf("shellQuote() = %q", escaped)
	}
}
