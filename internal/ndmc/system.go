package ndmc

import (
	"context"
	"os"
	"runtime"
	"strconv"
	"strings"
)

// VersionInfo contains hardware and firmware details from `show version`.
type VersionInfo struct {
	Hostname string
	Model    string
	HWID     string
	Firmware string
	Arch     string
}

// SystemStats holds metrics gathered from /proc and `show system`.
type SystemStats struct {
	UptimeSec    float64
	LoadAvg1     string
	LoadAvg5     string
	LoadAvg15    string
	CPULoad      int
	HasCPULoad   bool
	CPUCores     int
	MemTotalKB   uint64
	MemAvailKB   uint64
	MemFreeKB    uint64
	MemBuffersKB uint64
	MemCachedKB  uint64
}

// MemUsedKB returns used RAM in kibibytes, preferring MemAvailable when present.
func (s SystemStats) MemUsedKB() uint64 {
	if s.MemTotalKB == 0 {
		return 0
	}
	if s.MemAvailKB > 0 && s.MemAvailKB <= s.MemTotalKB {
		return s.MemTotalKB - s.MemAvailKB
	}
	reclaimable := s.MemFreeKB + s.MemBuffersKB + s.MemCachedKB
	if reclaimable <= s.MemTotalKB {
		return s.MemTotalKB - reclaimable
	}
	return 0
}

// ParseVersion parses the output of `ndmc -c "show version"`.
func ParseVersion(out string) VersionInfo {
	info := VersionInfo{Arch: runtime.GOARCH}
	for _, raw := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(raw, ":")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		switch k {
		case "model":
			info.Model = v
		case "hw_id":
			info.HWID = v
		case "title":
			info.Firmware = v
		case "arch":
			info.Arch = v
		}
	}
	return info
}

// ParseCPULoad extracts `cpuload` from `ndmc -c "show system"`.
func ParseCPULoad(out string) (int, bool) {
	for _, raw := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(raw, ":")
		if !ok {
			continue
		}
		if strings.TrimSpace(k) != "cpuload" {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err == nil {
			return n, true
		}
	}
	return 0, false
}

// ReadVersionInfo gathers hostname and `show version` details.
func (c *Client) ReadVersionInfo(ctx context.Context) VersionInfo {
	var info VersionInfo
	if out, err := c.Run(ctx, "show version"); err == nil {
		info = ParseVersion(out)
	} else {
		info.Arch = runtime.GOARCH
	}
	if h, err := os.Hostname(); err == nil {
		info.Hostname = h
	}
	return info
}

// ReadSystemStats collects /proc metrics and `show system` cpuload.
func (c *Client) ReadSystemStats(ctx context.Context) SystemStats {
	stats := SystemStats{
		CPUCores: runtime.NumCPU(),
	}

	if data, err := os.ReadFile("/proc/uptime"); err == nil {
		fields := strings.Fields(string(data))
		if len(fields) > 0 {
			if sec, err := strconv.ParseFloat(fields[0], 64); err == nil {
				stats.UptimeSec = sec
			}
		}
	}

	if data, err := os.ReadFile("/proc/loadavg"); err == nil {
		fields := strings.Fields(string(data))
		if len(fields) >= 3 {
			stats.LoadAvg1, stats.LoadAvg5, stats.LoadAvg15 = fields[0], fields[1], fields[2]
		}
	}

	if data, err := os.ReadFile("/proc/meminfo"); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			k, v, ok := strings.Cut(line, ":")
			if !ok {
				continue
			}
			fields := strings.Fields(v)
			if len(fields) == 0 {
				continue
			}
			n, err := strconv.ParseUint(fields[0], 10, 64)
			if err != nil {
				continue
			}
			switch strings.TrimSpace(k) {
			case "MemTotal":
				stats.MemTotalKB = n
			case "MemAvailable":
				stats.MemAvailKB = n
			case "MemFree":
				stats.MemFreeKB = n
			case "Buffers":
				stats.MemBuffersKB = n
			case "Cached":
				stats.MemCachedKB = n
			}
		}
	}

	if out, err := c.Run(ctx, "show system"); err == nil {
		stats.CPULoad, stats.HasCPULoad = ParseCPULoad(out)
	}
	return stats
}

// Reboot triggers a router reboot via `system reboot`.
func (c *Client) Reboot(ctx context.Context) error {
	_, err := c.Run(ctx, "system reboot")
	return err
}
