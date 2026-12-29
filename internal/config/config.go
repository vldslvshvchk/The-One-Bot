package config

import (
	"bufio"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/vldslvshvchk/The-One-Bot/internal/netroute"
)

// Config holds all runtime settings for The One Bot.
type Config struct {
	BotToken           string
	ChatID             int64
	DisableIPv6        bool
	ProxyURL           string
	RouteMode          netroute.Mode
	FWMark             uint32
	Interfaces         []string
	APIURL             string
	NDMCPath           string
	DataDir            string
	DiskPath           string
	LogPath            string
	RouterName         string
	NetPollInterval    int
	NetOfflineDebounce int
	NetNotify           bool
	NetHistoryLimit     int
	VPNEnabled          bool
	VPNPollInterval     int
	VPNDebounce         int
	ServicesEnabled     bool
	UpdateEnabled       bool
	UpdateRepo          string
	UpdateCheckInterval int
	EnabledModules      []string
}

// Load reads KEY=VALUE pairs from path (if provided and exists), applies
// environment variable overrides, and returns a validated Config.
func Load(path string) (Config, error) {
	values := make(map[string]string)

	if path != "" {
		f, err := os.Open(path)
		if err != nil {
			return Config{}, fmt.Errorf("open config %q: %w", path, err)
		}
		defer f.Close()

		scanner := bufio.NewScanner(f)
		lineNo := 0
		for scanner.Scan() {
			lineNo++
			line := strings.TrimSpace(scanner.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			k, v, ok := strings.Cut(line, "=")
			if !ok {
				return Config{}, fmt.Errorf("config line %d: expected KEY=VALUE", lineNo)
			}
			k = strings.TrimSpace(k)
			if k == "" {
				return Config{}, fmt.Errorf("config line %d: empty key", lineNo)
			}
			v = unquote(strings.TrimSpace(v))
			values[k] = v
		}
		if err := scanner.Err(); err != nil {
			return Config{}, fmt.Errorf("read config %q: %w", path, err)
		}
	}

	get := func(key, def string) string {
		if env, ok := os.LookupEnv(key); ok {
			return strings.TrimSpace(env)
		}
		if v, ok := values[key]; ok {
			return v
		}
		return def
	}

	mode, err := netroute.ParseMode(get("TG_ROUTE_MODE", "auto"))
	if err != nil {
		return Config{}, err
	}
	mark, err := netroute.ParseMark(get("TG_FWMARK", ""))
	if err != nil {
		return Config{}, err
	}

	cfg := Config{
		BotToken:           get("TG_BOT_TOKEN", ""),
		DisableIPv6:        parseBool(get("DISABLE_IPV6", "true"), true),
		ProxyURL:           get("TG_PROXY", ""),
		RouteMode:          mode,
		FWMark:             mark,
		Interfaces:         parseList(get("TG_INTERFACES", "")),
		APIURL:             strings.TrimRight(get("TG_API_URL", "https://api.telegram.org"), "/"),
		NDMCPath:           get("NDMC_PATH", "/bin/ndmc"),
		DataDir:            get("DATA_DIR", "/opt/the-one-bot/data"),
		DiskPath:           get("DISK_PATH", "/opt"),
		LogPath:            get("LOG_PATH", "/opt/var/log/the-one-bot.log"),
		RouterName:         get("ROUTER_NAME", ""),
		NetPollInterval:    parseInt(get("NET_POLL_INTERVAL", "20"), 20),
		NetOfflineDebounce: parseInt(get("NET_OFFLINE_DEBOUNCE", "90"), 90),
		NetNotify:           parseBool(get("NET_NOTIFY", "true"), true),
		NetHistoryLimit:     parseInt(get("NET_HISTORY_LIMIT", "100"), 100),
		VPNEnabled:          parseBool(get("VPN_ENABLED", "true"), true),
		VPNPollInterval:     parseInt(get("VPN_POLL_INTERVAL", "15"), 15),
		VPNDebounce:         parseInt(get("VPN_DEBOUNCE", "15"), 15),
		ServicesEnabled:     parseBool(get("SERVICES_ENABLED", "true"), true),
		UpdateEnabled:       parseBool(get("UPDATE_ENABLED", "true"), true),
		UpdateRepo:          get("UPDATE_REPO", "vldslvshvchk/The-One-Bot"),
		UpdateCheckInterval: parseInt(get("UPDATE_CHECK_INTERVAL", "6"), 6),
		EnabledModules:      parseList(get("ENABLED_MODULES", "system,netwatch")),
	}

	chatStr := get("TG_CHAT_ID", "")
	if chatStr != "" {
		id, err := strconv.ParseInt(chatStr, 10, 64)
		if err != nil {
			return Config{}, fmt.Errorf("invalid TG_CHAT_ID %q: %w", chatStr, err)
		}
		cfg.ChatID = id
	}

	if cfg.NetPollInterval < 10 {
		cfg.NetPollInterval = 10
	}
	if cfg.NetOfflineDebounce < 0 {
		cfg.NetOfflineDebounce = 0
	}
	if cfg.NetHistoryLimit < 10 {
		cfg.NetHistoryLimit = 10
	}
	if cfg.VPNPollInterval < 10 {
		cfg.VPNPollInterval = 10
	}
	if cfg.VPNDebounce < 0 {
		cfg.VPNDebounce = 0
	}
	if cfg.UpdateCheckInterval < 0 {
		cfg.UpdateCheckInterval = 0
	}

	return cfg, nil
}

// Validate checks that mandatory Telegram settings and URLs are valid.
func (c Config) Validate() error {
	if c.BotToken == "" {
		return errors.New("TG_BOT_TOKEN is required")
	}
	if c.ChatID == 0 {
		return errors.New("TG_CHAT_ID is required")
	}
	if c.APIURL != "" {
		u, err := url.Parse(c.APIURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("invalid TG_API_URL %q", c.APIURL)
		}
	}
	if c.ProxyURL != "" {
		u, err := url.Parse(c.ProxyURL)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return fmt.Errorf("invalid TG_PROXY %q", c.ProxyURL)
		}
	}
	return nil
}

// HasModule reports whether the named module is enabled.
func (c Config) HasModule(name string) bool {
	target := strings.ToLower(strings.TrimSpace(name))
	for _, m := range c.EnabledModules {
		if strings.ToLower(m) == target {
			return true
		}
	}
	return false
}

func unquote(v string) string {
	if len(v) >= 2 {
		if v[0] == '\'' && v[len(v)-1] == '\'' {
			return v[1 : len(v)-1]
		}
		if v[0] == '"' && v[len(v)-1] == '"' {
			inner := v[1 : len(v)-1]
			var b strings.Builder
			b.Grow(len(inner))
			for i := 0; i < len(inner); i++ {
				if inner[i] == '\\' && i+1 < len(inner) && (inner[i+1] == '"' || inner[i+1] == '\\' || inner[i+1] == '$') {
					i++
				}
				b.WriteByte(inner[i])
			}
			return b.String()
		}
	}
	return v
}

func parseBool(s string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return def
	}
}

func parseInt(s string, def int) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return def
	}
	return n
}

func parseList(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}
