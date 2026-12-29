package ndmc

import (
	"context"
	"fmt"
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"
)

var posixTZRe = regexp.MustCompile(`^([A-Za-z]+)([+-]?)(\d{1,2})(?::(\d{2}))?(?::(\d{2}))?$`)

// DetectLocation tries to determine the router's local timezone automatically
// without requiring manual configuration:
//  1. If TZ is explicitly set in the environment and already non-UTC, keep time.Local.
//  2. If /etc/localtime already gave a non-UTC offset, keep time.Local.
//  3. Try /opt/etc/localtime (Entware TZif binary file).
//  4. Try `ndmc -c "show clock"` (timezone name, utc-offset, or wall-clock diff vs UTC).
//  5. Try /opt/etc/TZ and /etc/TZ (simple POSIX single-zone format like MSK-3).
func (c *Client) DetectLocation(ctx context.Context) (*time.Location, string) {
	if tz, ok := os.LookupEnv("TZ"); ok && strings.TrimSpace(tz) != "" {
		if name, off := time.Now().Zone(); off != 0 || strings.EqualFold(name, "UTC") {
			return time.Local, fmt.Sprintf("env TZ (%s)", name)
		}
	}

	if name, off := time.Now().Zone(); off != 0 {
		return time.Local, fmt.Sprintf("system (%s)", name)
	}

	// Entware often ships /opt/etc/localtime instead of /etc/localtime.
	for _, p := range []string{"/opt/etc/localtime", "/etc/localtime"} {
		if data, err := os.ReadFile(p); err == nil && len(data) > 0 {
			if loc, err := time.LoadLocationFromTZData("local", data); err == nil {
				_, off := time.Now().In(loc).Zone()
				if off != 0 {
					return loc, p
				}
			}
		}
	}

	// Query KeeneticOS clock directly.
	if out, err := c.Run(ctx, "show clock"); err == nil && out != "" {
		if loc, ok := ParseClockLocation(out, time.Now().UTC()); ok {
			return loc, "ndmc show clock"
		}
	}

	// Fallback: POSIX TZ file (e.g. MSK-3 => UTC+3).
	for _, p := range []string{"/opt/etc/TZ", "/etc/TZ"} {
		if data, err := os.ReadFile(p); err == nil {
			if loc, ok := ParsePOSIXTZ(strings.TrimSpace(string(data))); ok {
				return loc, p
			}
		}
	}

	return time.Local, "UTC (default)"
}

// ParseClockLocation extracts a *time.Location from `ndmc -c "show clock"` output.
// nowUTC is passed explicitly for deterministic testing.
func ParseClockLocation(out string, nowUTC time.Time) (*time.Location, bool) {
	fields := make(map[string]string)
	for _, raw := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(raw, ":")
		if !ok {
			continue
		}
		k = strings.ToLower(strings.TrimSpace(k))
		v = strings.TrimSpace(v)
		if v != "" {
			fields[k] = v
		}
	}

	// 1. Explicit IANA timezone name (e.g. Europe/Moscow).
	for _, key := range []string{"timezone", "time-zone", "tz"} {
		if tz, ok := fields[key]; ok {
			if loc, err := time.LoadLocation(tz); err == nil {
				return loc, true
			}
			if loc, ok := ParsePOSIXTZ(tz); ok {
				return loc, true
			}
		}
	}

	// 2. Explicit UTC offset (seconds like 10800 or ±HH:MM like +03:00).
	for _, key := range []string{"utc-offset", "offset", "gmtoff"} {
		if raw, ok := fields[key]; ok {
			if off, ok := parseUTCOffset(raw); ok {
				return fixedZone(off), true
			}
		}
	}

	// 3. Date field (RFC3339 with offset, or wall-clock compared to UTC).
	if dateStr, ok := fields["date"]; ok {
		if t, err := time.Parse(time.RFC3339, dateStr); err == nil {
			_, off := t.Zone()
			if validOffset(off) {
				return fixedZone(off), true
			}
		}
		if t, err := time.Parse("2006-01-02T15:04:05-07:00", dateStr); err == nil {
			_, off := t.Zone()
			if validOffset(off) {
				return fixedZone(off), true
			}
		}

		// Try common wall-clock layouts without explicit timezone and diff against UTC.
		wallLayouts := []string{
			time.ANSIC,
			"Mon Jan _2 15:04:05 2006",
			"2006-01-02 15:04:05",
			"02.01.2006 15:04:05",
			"02/01/2006 15:04:05",
		}
		for _, layout := range wallLayouts {
			if wall, err := time.Parse(layout, dateStr); err == nil {
				// Round difference to nearest 15 minutes to absorb command latency.
				diffSec := wall.Sub(nowUTC).Seconds()
				rounded := int(math.Round(diffSec/900.0)) * 900
				if validOffset(rounded) {
					return fixedZone(rounded), true
				}
			}
		}
	}

	return nil, false
}

// ParsePOSIXTZ parses simple single-zone POSIX TZ strings like "MSK-3", "UTC+5",
// or "IST-5:30". Note that POSIX inverts the sign relative to ISO-8601/UTC:
// "MSK-3" means UTC+3.
func ParsePOSIXTZ(s string) (*time.Location, bool) {
	s = strings.TrimSpace(s)
	m := posixTZRe.FindStringSubmatch(s)
	if m == nil {
		return nil, false
	}
	name := m[1]
	sign := m[2]
	hours, err := strconv.Atoi(m[3])
	if err != nil {
		return nil, false
	}
	mins := 0
	if m[4] != "" {
		mins, err = strconv.Atoi(m[4])
		if err != nil || mins >= 60 {
			return nil, false
		}
	}
	secs := 0
	if m[5] != "" {
		secs, err = strconv.Atoi(m[5])
		if err != nil || secs >= 60 {
			return nil, false
		}
	}
	total := hours*3600 + mins*60 + secs
	// POSIX sign is inverted: west of UTC is positive, east of UTC is negative.
	if sign == "-" {
		// e.g. MSK-3 -> +10800
	} else {
		// "+" or omitted -> west of UTC (negative offset from UTC)
		total = -total
	}
	if !validOffset(total) {
		return nil, false
	}
	return time.FixedZone(name, total), true
}

func parseUTCOffset(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if sec, err := strconv.Atoi(s); err == nil {
		if validOffset(sec) {
			return sec, true
		}
		return 0, false
	}
	sign := 1
	if strings.HasPrefix(s, "-") {
		sign = -1
		s = s[1:]
	} else if strings.HasPrefix(s, "+") {
		s = s[1:]
	}
	parts := strings.Split(s, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, false
	}
	h, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, false
	}
	m, err := strconv.Atoi(parts[1])
	if err != nil || m < 0 || m >= 60 {
		return 0, false
	}
	off := sign * (h*3600 + m*60)
	if !validOffset(off) {
		return 0, false
	}
	return off, true
}

func validOffset(sec int) bool {
	return sec >= -12*3600 && sec <= 14*3600
}

func fixedZone(offsetSec int) *time.Location {
	if offsetSec == 0 {
		return time.UTC
	}
	sign := "+"
	abs := offsetSec
	if abs < 0 {
		sign = "-"
		abs = -abs
	}
	h := abs / 3600
	m := (abs % 3600) / 60
	var name string
	if m == 0 {
		name = fmt.Sprintf("UTC%s%d", sign, h)
	} else {
		name = fmt.Sprintf("UTC%s%d:%02d", sign, h, m)
	}
	return time.FixedZone(name, offsetSec)
}
