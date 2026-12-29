package ndmc

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

var ifaceIDRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_/-]{0,63}$`)

// Interface represents a KeeneticOS network interface from `show interface`.
type Interface struct {
	ID            string
	InterfaceName string
	SystemName    string
	Type          string
	Description   string
	Link          string // "up" | "down"
	Connected     bool
	HasConnected  bool
	State         string // "up" | "down"
	Address       string
	Uptime        int64
	Temperature   int
	HasTemp       bool
}

// DisplayName returns the best human-readable label for the interface.
func (i Interface) DisplayName() string {
	switch {
	case i.Description != "":
		return i.Description
	case i.InterfaceName != "":
		return i.InterfaceName
	default:
		return i.ID
	}
}

// IsUp reports whether the interface is currently connected/operational.
func (i Interface) IsUp() bool {
	if i.HasConnected {
		return i.Connected
	}
	return i.State == "up" && (i.Link == "" || i.Link == "up")
}

// ValidInterfaceID strictly validates an ndmc interface ID.
func ValidInterfaceID(id string) bool {
	return ifaceIDRe.MatchString(id)
}

// IsVPN reports whether the interface looks like a VPN or tunnel interface.
func (i Interface) IsVPN() bool {
	t := strings.ToLower(i.Type)
	for _, kw := range []string{
		"wireguard", "openvpn", "l2tp", "pptp", "sstp",
		"ike", "ipsec", "opkgtun", "opkgtap", "gre", "eoip", "ipip", "vpn",
	} {
		if strings.Contains(t, kw) {
			return true
		}
	}
	id := strings.ToLower(i.ID)
	for _, prefix := range []string{
		"wireguard", "openvpn", "opkgtun", "opkgtap",
		"l2tp", "pptp", "sstp", "ike", "ipsec", "gre", "eoip", "ipip",
	} {
		if strings.HasPrefix(id, prefix) {
			return true
		}
	}
	return false
}

// ParseInterfaces parses `ndmc -c "show interface"` output.
func ParseInterfaces(out string) []Interface {
	var result []Interface
	var cur *Interface
	inNested := false
	nestedColonCol := -1

	flush := func() {
		if cur != nil && cur.ID != "" {
			result = append(result, *cur)
		}
		cur = nil
		inNested = false
		nestedColonCol = -1
	}

	for _, raw := range strings.Split(out, "\n") {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		indent := len(raw) - len(strings.TrimLeft(raw, " \t"))

		// Start of a new interface stanza: `Interface, name = "Wireguard3":`
		if indent == 0 && strings.HasPrefix(trimmed, "Interface,") {
			flush()
			cur = &Interface{}
			continue
		}
		if cur == nil {
			continue
		}

		colonCol := strings.IndexByte(raw, ':')
		if colonCol < 0 {
			continue
		}

		// ndmc right-aligns keys so every top-level field shares the same colon column,
		// while nested subsections (wireguard:, peer:, summary:, etc.) shift the colon right.
		if inNested {
			if colonCol > nestedColonCol {
				continue
			}
			inNested = false
			nestedColonCol = -1
		}

		k := strings.TrimSpace(raw[:colonCol])
		v := strings.TrimSpace(raw[colonCol+1:])
		if v == "" {
			inNested = true
			nestedColonCol = colonCol
			continue
		}

		switch k {
		case "id":
			if cur.ID == "" {
				cur.ID = v
			}
		case "interface-name":
			if cur.InterfaceName == "" {
				cur.InterfaceName = v
			}
		case "system-name":
			if cur.SystemName == "" {
				cur.SystemName = v
			}
		case "type":
			if cur.Type == "" {
				cur.Type = v
			}
		case "description":
			if cur.Description == "" {
				cur.Description = v
			}
		case "link":
			cur.Link = strings.ToLower(v)
		case "connected":
			cur.HasConnected = true
			cur.Connected = strings.EqualFold(v, "yes") || strings.EqualFold(v, "true")
		case "state":
			cur.State = strings.ToLower(v)
		case "address":
			if cur.Address == "" {
				cur.Address = v
			}
		case "uptime":
			if n, err := strconv.ParseInt(v, 10, 64); err == nil {
				cur.Uptime = n
			}
		case "temperature":
			clean := strings.TrimSpace(v)
			clean = strings.TrimSuffix(clean, "°C")
			clean = strings.TrimSuffix(clean, "C")
			clean = strings.TrimSuffix(clean, "°")
			if f, err := strconv.ParseFloat(strings.TrimSpace(clean), 64); err == nil {
				cur.Temperature = int(math.Round(f))
				cur.HasTemp = true
			}
		}
	}
	flush()

	sort.Slice(result, func(i, j int) bool {
		return strings.ToLower(result[i].ID) < strings.ToLower(result[j].ID)
	})
	return result
}

// ListVPNInterfaces queries `show interface` and returns VPN/tunnel interfaces.
func (c *Client) ListVPNInterfaces(ctx context.Context) ([]Interface, error) {
	out, err := c.Run(ctx, "show interface")
	if err != nil {
		return nil, err
	}
	all := ParseInterfaces(out)
	var vpns []Interface
	for _, iface := range all {
		if iface.IsVPN() {
			vpns = append(vpns, iface)
		}
	}
	return vpns, nil
}

// ListWiFiTemps queries `show interface` and formats WifiMaster temperatures.
func (c *Client) ListWiFiTemps(ctx context.Context) string {
	out, err := c.Run(ctx, "show interface")
	if err != nil {
		return ""
	}
	return FormatWiFiTemps(ParseInterfaces(out))
}

// FormatWiFiTemps formats reported WifiMaster temperatures into a concise label.
// If multiple radios report the same temperature (combo chip), it returns a single value.
func FormatWiFiTemps(ifaces []Interface) string {
	type item struct {
		label string
		temp  int
	}
	var items []item
	for _, iface := range ifaces {
		isWiFi := strings.EqualFold(iface.Type, "WifiMaster") || strings.HasPrefix(strings.ToLower(iface.ID), "wifimaster")
		if !isWiFi || !iface.HasTemp || iface.Temperature <= 0 || iface.Temperature > 130 {
			continue
		}
		label := wifiBandLabel(iface.ID, iface.Description)
		items = append(items, item{label: label, temp: iface.Temperature})
	}
	if len(items) == 0 {
		return ""
	}
	if len(items) == 1 {
		return fmt.Sprintf("%d°C", items[0].temp)
	}
	allSame := true
	for _, it := range items[1:] {
		if it.temp != items[0].temp {
			allSame = false
			break
		}
	}
	if allSame {
		return fmt.Sprintf("%d°C", items[0].temp)
	}
	parts := make([]string, len(items))
	for i, it := range items {
		parts[i] = fmt.Sprintf("%s %d°C", it.label, it.temp)
	}
	return strings.Join(parts, " • ")
}

func wifiBandLabel(id, desc string) string {
	lowerID := strings.ToLower(id)
	lowerDesc := strings.ToLower(desc)
	switch {
	case strings.Contains(lowerDesc, "2.4") || lowerID == "wifimaster0":
		return "2.4G"
	case strings.Contains(lowerDesc, "6") || lowerID == "wifimaster2":
		return "6G"
	case strings.Contains(lowerDesc, "5") || lowerID == "wifimaster1":
		return "5G"
	default:
		return id
	}
}

// SetInterfaceState brings an interface up or down via `interface <id> up|down`.
func (c *Client) SetInterfaceState(ctx context.Context, id string, up bool) error {
	if !ValidInterfaceID(id) {
		return fmt.Errorf("invalid interface ID: %q", id)
	}
	action := "down"
	if up {
		action = "up"
	}
	_, err := c.Run(ctx, fmt.Sprintf("interface %s %s", id, action))
	return err
}

// ReconnectInterface brings an interface down, waits briefly, and brings it back up.
// Uses a detached timeout context so `up` still runs even if the caller's request times out.
func (c *Client) ReconnectInterface(id string) error {
	if !ValidInterfaceID(id) {
		return fmt.Errorf("invalid interface ID: %q", id)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	if err := c.SetInterfaceState(ctx, id, false); err != nil {
		return fmt.Errorf("down failed: %w", err)
	}
	timer := time.NewTimer(2 * time.Second)
	<-timer.C
	if err := c.SetInterfaceState(ctx, id, true); err != nil {
		return fmt.Errorf("up failed: %w", err)
	}
	return nil
}
