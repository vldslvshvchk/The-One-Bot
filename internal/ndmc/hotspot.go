package ndmc

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var macRegexp = regexp.MustCompile(`^([0-9a-fA-F]{2}:){5}[0-9a-fA-F]{2}$`)

// Host represents a single network client from `show ip hotspot`.
type Host struct {
	MAC       string
	IP        string
	IPv6      string
	Name      string
	Hostname  string
	Interface string
	Active    bool
	Access    string // "permit" or "deny"
	Link      string // "up" or "down"
	SSID      string
	RSSI      int
	TxRate    int
	Speed     int
	RxBytes   uint64
	TxBytes   uint64
	Uptime    int64
	Vendor    string
}

// DisplayName returns the best available human-readable name for the host.
func (h Host) DisplayName() string {
	switch {
	case h.Name != "":
		return h.Name
	case h.Hostname != "":
		return h.Hostname
	case h.IP != "":
		return h.IP
	default:
		return h.MAC
	}
}

// ValidMAC verifies a strict colon-separated MAC address.
func ValidMAC(mac string) bool {
	return macRegexp.MatchString(mac)
}

// ParseHotspot parses `ndmc -c "show ip hotspot"` output into hosts keyed by lowercase MAC.
func ParseHotspot(out string) map[string]Host {
	hosts := make(map[string]Host)

	blocks := strings.Split(out, "host:")
	for _, block := range blocks {
		if strings.TrimSpace(block) == "" {
			continue
		}

		var h Host
		inInterface := false
		inSSDP := false
		seenActive := false
		seenAccess := false

		for _, raw := range strings.Split(block, "\n") {
			line := strings.TrimSpace(raw)
			if line == "" {
				continue
			}

			// Nested sections contain keys like `name:` that belong to the
			// network segment (e.g. Home) rather than the device itself.
			if line == "interface:" {
				inInterface = true
				inSSDP = false
				continue
			}
			if line == "ssdp:" {
				inInterface = false
				inSSDP = true
				continue
			}

			k, v, ok := strings.Cut(line, ":")
			if !ok {
				continue
			}
			k = strings.TrimSpace(k)
			v = strings.TrimSpace(v)

			if inInterface {
				if k == "name" && h.Interface == "" {
					h.Interface = v
					continue
				}
				switch k {
				case "expires", "registered", "access", "active", "link", "ssid", "authenticated":
					inInterface = false
				default:
					continue
				}
			}

			if inSSDP {
				if k == "manufacturer" && h.Vendor == "" {
					h.Vendor = v
				}
				continue
			}

			switch k {
			case "mac":
				if h.MAC == "" {
					h.MAC = strings.ToLower(v)
				}
			case "ip":
				if h.IP == "" {
					h.IP = v
				}
			case "ip6":
				if h.IPv6 == "" {
					h.IPv6 = v
				}
			case "name":
				if h.Name == "" {
					h.Name = v
				}
			case "hostname":
				if h.Hostname == "" {
					h.Hostname = v
				}
			case "active":
				if !seenActive {
					h.Active = (v == "yes")
					seenActive = true
				}
			case "access":
				if !seenAccess {
					h.Access = v
					seenAccess = true
				}
			case "link":
				if h.Link == "" {
					h.Link = v
				}
			case "ssid":
				if h.SSID == "" {
					h.SSID = v
				}
			case "rssi":
				if n, err := strconv.Atoi(v); err == nil {
					h.RSSI = n
				}
			case "txrate":
				if n, err := strconv.Atoi(v); err == nil {
					h.TxRate = n
				}
			case "speed":
				if n, err := strconv.Atoi(v); err == nil {
					h.Speed = n
				}
			case "rxbytes":
				if n, err := strconv.ParseUint(v, 10, 64); err == nil {
					h.RxBytes = n
				}
			case "txbytes":
				if n, err := strconv.ParseUint(v, 10, 64); err == nil {
					h.TxBytes = n
				}
			case "uptime":
				if n, err := strconv.ParseInt(v, 10, 64); err == nil {
					h.Uptime = n
				}
			}
		}

		if h.MAC != "" && ValidMAC(h.MAC) {
			if h.Access == "" {
				h.Access = "permit"
			}
			hosts[h.MAC] = h
		}
	}

	return hosts
}

// ListHosts queries `show ip hotspot` and parses active and known hosts.
func (c *Client) ListHosts(ctx context.Context) (map[string]Host, error) {
	out, err := c.Run(ctx, "show ip hotspot")
	if err != nil {
		return nil, err
	}
	return ParseHotspot(out), nil
}

// SetHostAccess permits or denies internet access for the given MAC address.
func (c *Client) SetHostAccess(ctx context.Context, mac string, allow bool) error {
	mac = strings.ToLower(strings.TrimSpace(mac))
	if !ValidMAC(mac) {
		return fmt.Errorf("invalid MAC address: %q", mac)
	}
	action := "deny"
	if allow {
		action = "permit"
	}
	_, err := c.Run(ctx, fmt.Sprintf("ip hotspot host %s %s", mac, action))
	return err
}
