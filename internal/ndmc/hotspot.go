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

	var cur *Host
	inInterface := false
	inSSDP := false
	nestedIndent := -1
	seenActive := false
	seenAccess := false
	seenRSSI := false
	seenTxRate := false
	seenSpeed := false
	seenRxBytes := false
	seenTxBytes := false
	seenUptime := false

	flush := func() {
		if cur != nil && cur.MAC != "" && ValidMAC(cur.MAC) {
			if cur.Access == "" {
				cur.Access = "permit"
			}
			hosts[cur.MAC] = *cur
		}
		cur = nil
		inInterface = false
		inSSDP = false
		nestedIndent = -1
		seenActive = false
		seenAccess = false
		seenRSSI = false
		seenTxRate = false
		seenSpeed = false
		seenRxBytes = false
		seenTxBytes = false
		seenUptime = false
	}

	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		indent := len(raw) - len(strings.TrimLeft(raw, " \t"))

		// Only start a new block on a standalone `host:` line so literal "host:"
		// inside a device name or hostname never splits the record.
		if line == "host:" {
			flush()
			cur = &Host{}
			continue
		}
		if cur == nil {
			continue
		}

		// Exit nested sections when indentation returns to the section header level or shallower.
		if (inInterface || inSSDP) && indent <= nestedIndent {
			inInterface = false
			inSSDP = false
			nestedIndent = -1
		}

		// Nested sections contain keys like `name:` that belong to the
		// network segment (e.g. Home) rather than the device itself.
		if line == "interface:" {
			inInterface = true
			inSSDP = false
			nestedIndent = indent
			continue
		}
		if line == "ssdp:" {
			inInterface = false
			inSSDP = true
			nestedIndent = indent
			continue
		}

		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)

		if inInterface {
			if k == "name" && cur.Interface == "" {
				cur.Interface = v
			}
			continue
		}

		if inSSDP {
			if k == "manufacturer" && cur.Vendor == "" {
				cur.Vendor = v
			}
			continue
		}

		switch k {
		case "mac":
			if cur.MAC == "" {
				cur.MAC = strings.ToLower(v)
			}
		case "ip":
			if cur.IP == "" {
				cur.IP = v
			}
		case "ip6":
			if cur.IPv6 == "" {
				cur.IPv6 = v
			}
		case "name":
			if cur.Name == "" {
				cur.Name = v
			}
		case "hostname":
			if cur.Hostname == "" {
				cur.Hostname = v
			}
		case "active":
			if !seenActive {
				cur.Active = (v == "yes")
				seenActive = true
			}
		case "access":
			if !seenAccess {
				cur.Access = v
				seenAccess = true
			}
		case "link":
			if cur.Link == "" {
				cur.Link = v
			}
		case "ssid":
			if cur.SSID == "" {
				cur.SSID = v
			}
		case "rssi":
			if !seenRSSI {
				if n, err := strconv.Atoi(v); err == nil {
					cur.RSSI = n
					seenRSSI = true
				}
			}
		case "txrate":
			if !seenTxRate {
				if n, err := strconv.Atoi(v); err == nil {
					cur.TxRate = n
					seenTxRate = true
				}
			}
		case "speed":
			if !seenSpeed {
				if n, err := strconv.Atoi(v); err == nil {
					cur.Speed = n
					seenSpeed = true
				}
			}
		case "rxbytes":
			if !seenRxBytes {
				if n, err := strconv.ParseUint(v, 10, 64); err == nil {
					cur.RxBytes = n
					seenRxBytes = true
				}
			}
		case "txbytes":
			if !seenTxBytes {
				if n, err := strconv.ParseUint(v, 10, 64); err == nil {
					cur.TxBytes = n
					seenTxBytes = true
				}
			}
		case "uptime":
			if !seenUptime {
				if n, err := strconv.ParseInt(v, 10, 64); err == nil {
					cur.Uptime = n
					seenUptime = true
				}
			}
		}
	}
	flush()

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
