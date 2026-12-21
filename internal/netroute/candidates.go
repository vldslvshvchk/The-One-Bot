package netroute

import (
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Mode controls how The One Bot chooses an outbound path to Telegram.
type Mode string

const (
	ModeAuto      Mode = "auto"
	ModeDirect    Mode = "direct"
	ModeFWMark    Mode = "fwmark"
	ModeInterface Mode = "interface"
)

// ParseMode validates and normalizes TG_ROUTE_MODE.
func ParseMode(s string) (Mode, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "auto":
		return ModeAuto, nil
	case "direct":
		return ModeDirect, nil
	case "fwmark":
		return ModeFWMark, nil
	case "interface", "iface":
		return ModeInterface, nil
	default:
		return "", fmt.Errorf("invalid TG_ROUTE_MODE %q (expected auto, direct, fwmark, or interface)", s)
	}
}

// ParseMark parses a hex (0x...) or decimal firewall mark.
func ParseMark(s string) (uint32, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	v, err := strconv.ParseUint(s, 0, 32)
	if err != nil {
		return 0, fmt.Errorf("invalid TG_FWMARK %q: %w", s, err)
	}
	if v == 0 {
		return 0, fmt.Errorf("invalid TG_FWMARK %q: mark must be non-zero", s)
	}
	return uint32(v), nil
}

// Route describes a single per-socket outbound route for Telegram connections.
type Route struct {
	Kind      string // "direct", "fwmark", "interface"
	Mark      uint32
	Interface string
}

// Direct returns the default unmarked route.
func Direct() Route {
	return Route{Kind: "direct"}
}

// Label returns a human-readable identifier for logging and UI.
func (r Route) Label() string {
	switch r.Kind {
	case "fwmark":
		return fmt.Sprintf("fwmark 0x%x", r.Mark)
	case "interface":
		return "iface " + r.Interface
	default:
		return "direct"
	}
}

// Key returns a unique deduplication key for the route.
func (r Route) Key() string {
	switch r.Kind {
	case "fwmark":
		return fmt.Sprintf("fwmark:%d", r.Mark)
	case "interface":
		return "iface:" + r.Interface
	default:
		return "direct"
	}
}

var (
	fwmarkRuleRe = regexp.MustCompile(`\bfwmark\s+(0x[0-9a-fA-F]+|[0-9]+)(?:/(0x[0-9a-fA-F]+|[0-9]+))?\b`)
	ipLinkNameRe = regexp.MustCompile(`^\d+:\s+([^:@\s]+)[@:\s].*<([^>]*)>`)
)

// ParseFWMarks extracts unique non-zero fwmarks used by lookup rules in
// `ip -4 rule show` output, preserving rule priority order.
func ParseFWMarks(ipRuleOut string) []uint32 {
	seen := make(map[uint32]bool)
	var out []uint32
	for _, line := range strings.Split(ipRuleOut, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.Contains(line, "lookup ") {
			continue
		}
		// Only consider rules matching "from all" (policy routing marks).
		if !strings.Contains(line, "from all ") {
			continue
		}
		m := fwmarkRuleRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		mark, err := strconv.ParseUint(m[1], 0, 32)
		if err != nil || mark == 0 {
			continue
		}
		if m[2] != "" {
			mask, err := strconv.ParseUint(m[2], 0, 32)
			if err != nil || (mark&mask) == 0 {
				continue
			}
		}
		u := uint32(mark)
		if !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	return out
}

func isTunnelInterface(name string) bool {
	prefixes := []string{"nwg", "opkgtun", "opkgtap", "wg", "tun", "tap", "ppp", "zt", "ts"}
	lower := strings.ToLower(name)
	for _, p := range prefixes {
		if strings.HasPrefix(lower, p) {
			return true
		}
	}
	return false
}

// ParseTunnelInterfaces extracts UP tunnel interface names from `ip -o link show`.
func ParseTunnelInterfaces(ipLinkOut string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, line := range strings.Split(ipLinkOut, "\n") {
		line = strings.TrimSpace(line)
		m := ipLinkNameRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		name := m[1]
		flags := m[2]
		if !isTunnelInterface(name) {
			continue
		}
		hasUp := false
		for _, f := range strings.Split(flags, ",") {
			if strings.TrimSpace(f) == "UP" {
				hasUp = true
				break
			}
		}
		if !hasUp || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// BuildCandidates builds a deduplicated ordered list of candidate routes.
func BuildCandidates(mode Mode, explicitMark uint32, explicitIfaces []string, ipRuleOut, ipLinkOut string) []Route {
	var out []Route
	seen := make(map[string]bool)
	add := func(r Route) {
		k := r.Key()
		if !seen[k] {
			seen[k] = true
			out = append(out, r)
		}
	}

	discoveredMarks := ParseFWMarks(ipRuleOut)
	discoveredIfaces := ParseTunnelInterfaces(ipLinkOut)

	switch mode {
	case ModeDirect:
		add(Direct())

	case ModeFWMark:
		if explicitMark != 0 {
			add(Route{Kind: "fwmark", Mark: explicitMark})
		} else {
			for _, m := range discoveredMarks {
				add(Route{Kind: "fwmark", Mark: m})
			}
		}

	case ModeInterface:
		if len(explicitIfaces) > 0 {
			for _, iface := range explicitIfaces {
				add(Route{Kind: "interface", Interface: iface})
			}
		} else {
			for _, iface := range discoveredIfaces {
				add(Route{Kind: "interface", Interface: iface})
			}
		}

	default: // ModeAuto
		// If the user pinned a preferred policy mark or interface while staying in auto mode,
		// try that preferred path first, then direct, then remaining discovered paths.
		if explicitMark != 0 {
			add(Route{Kind: "fwmark", Mark: explicitMark})
		}
		for _, iface := range explicitIfaces {
			add(Route{Kind: "interface", Interface: iface})
		}
		add(Direct())
		for _, m := range discoveredMarks {
			add(Route{Kind: "fwmark", Mark: m})
		}
		for _, iface := range discoveredIfaces {
			add(Route{Kind: "interface", Interface: iface})
		}
	}

	return out
}

// DiscoverCandidates inspects the host's routing rules and links using `ip`
// without modifying any system routing tables.
func DiscoverCandidates(ctx context.Context, mode Mode, explicitMark uint32, explicitIfaces []string) []Route {
	var ruleOut, linkOut string
	if mode == ModeAuto || (mode == ModeFWMark && explicitMark == 0) {
		ruleOut = runIP(ctx, "-4", "rule", "show")
	}
	if mode == ModeAuto || (mode == ModeInterface && len(explicitIfaces) == 0) {
		linkOut = runIP(ctx, "-o", "link", "show")
	}
	return BuildCandidates(mode, explicitMark, explicitIfaces, ruleOut, linkOut)
}

func runIP(ctx context.Context, args ...string) string {
	candidates := []string{"/opt/sbin/ip", "/opt/bin/ip", "/sbin/ip", "ip"}
	runCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	for _, bin := range candidates {
		path, err := exec.LookPath(bin)
		if err != nil {
			continue
		}
		out, err := exec.CommandContext(runCtx, path, args...).Output()
		if err == nil && len(out) > 0 {
			return string(out)
		}
	}
	return ""
}
