package system

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// AlertConfig holds thresholds for periodic resource/temperature alerts.
type AlertConfig struct {
	TempMaxC       float64
	TempClearC     float64
	DiskFreeMinPct float64
	DiskClearPct   float64
	RAMFreeMinPct  float64
	RAMClearPct    float64
}

// DefaultAlertConfig returns sensible alert defaults with hysteresis.
func DefaultAlertConfig() AlertConfig {
	return AlertConfig{
		TempMaxC:       75,
		TempClearC:     70,
		DiskFreeMinPct: 10,
		DiskClearPct:   15,
		RAMFreeMinPct:  10,
		RAMClearPct:    15,
	}
}

// ResourceSnapshot captures numeric metrics evaluated by EvalAlerts.
type ResourceSnapshot struct {
	CPUTempC    float64
	HasCPUTemp  bool
	WiFiTempC   float64
	HasWiFiTemp bool
	DiskFreePct float64
	HasDisk     bool
	RAMFreePct  float64
	HasRAM      bool
	DiskPath    string
}

// AlertEvent describes a threshold crossing or recovery.
type AlertEvent struct {
	Key      string
	Recovery bool
	Message  string
}

var tempNumRe = regexp.MustCompile(`(\d+(?:\.\d+)?)\s*°?\s*C`)

// ParseMaxTempC extracts the highest Celsius reading from strings like "54°C" or "2.4G 51°C • 5G 58°C".
func ParseMaxTempC(s string) (float64, bool) {
	matches := tempNumRe.FindAllStringSubmatch(s, -1)
	if len(matches) == 0 {
		return 0, false
	}
	maxVal := 0.0
	found := false
	for _, m := range matches {
		v, err := strconv.ParseFloat(m[1], 64)
		if err != nil {
			continue
		}
		if !found || v > maxVal {
			maxVal = v
			found = true
		}
	}
	return maxVal, found
}

// EvalAlerts evaluates resource thresholds with hysteresis against the active alert set.
// Updates active in place and returns alert/recovery events to send.
func EvalAlerts(snap ResourceSnapshot, cfg AlertConfig, active map[string]bool) []AlertEvent {
	var events []AlertEvent

	checkHigh := func(key, label string, val float64, has bool, hi, clear float64, unit string) {
		if !has {
			return
		}
		if !active[key] && val >= hi {
			active[key] = true
			events = append(events, AlertEvent{
				Key:     key,
				Message: fmt.Sprintf("🔥 <b>Высокая %s:</b> <code>%.0f%s</code> (порог %.0f%s)", label, val, unit, hi, unit),
			})
		} else if active[key] && val <= clear {
			delete(active, key)
			events = append(events, AlertEvent{
				Key:      key,
				Recovery: true,
				Message:  fmt.Sprintf("✅ <b>%s в норме:</b> <code>%.0f%s</code>", label, val, unit),
			})
		}
	}

	checkLow := func(key, label string, val float64, has bool, lo, clear float64) {
		if !has {
			return
		}
		if !active[key] && val < lo {
			active[key] = true
			events = append(events, AlertEvent{
				Key:     key,
				Message: fmt.Sprintf("⚠️ <b>Мало свободной %s:</b> <code>%.0f%%</code> (порог %.0f%%)", label, val, lo),
			})
		} else if active[key] && val >= clear {
			delete(active, key)
			events = append(events, AlertEvent{
				Key:      key,
				Recovery: true,
				Message:  fmt.Sprintf("✅ <b>Свободная %s в норме:</b> <code>%.0f%%</code>", label, val),
			})
		}
	}

	checkHigh("cpu_temp", "температура CPU", snap.CPUTempC, snap.HasCPUTemp, cfg.TempMaxC, cfg.TempClearC, "°C")
	checkHigh("wifi_temp", "температура Wi-Fi", snap.WiFiTempC, snap.HasWiFiTemp, cfg.TempMaxC, cfg.TempClearC, "°C")
	diskLabel := "памяти на диске"
	if snap.DiskPath != "" {
		diskLabel = fmt.Sprintf("памяти на %s", snap.DiskPath)
	}
	checkLow("disk_free", diskLabel, snap.DiskFreePct, snap.HasDisk, cfg.DiskFreeMinPct, cfg.DiskClearPct)
	checkLow("ram_free", "RAM", snap.RAMFreePct, snap.HasRAM, cfg.RAMFreeMinPct, cfg.RAMClearPct)

	return events
}

// BuildBackupArchive creates an in-memory .tar.gz archive containing config.env and data/*.json.
func BuildBackupArchive(configPath, dataDir string) ([]byte, int, error) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	count := 0

	addFile := func(diskPath, arcName string) error {
		raw, err := os.ReadFile(diskPath)
		if err != nil {
			return err
		}
		hdr := &tar.Header{
			Name: arcName,
			Mode: 0o600,
			Size: int64(len(raw)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if _, err := tw.Write(raw); err != nil {
			return err
		}
		count++
		return nil
	}

	if configPath != "" {
		if _, err := os.Stat(configPath); err == nil {
			if err := addFile(configPath, "config.env"); err != nil {
				return nil, 0, err
			}
		}
	}
	if dataDir != "" {
		entries, err := os.ReadDir(dataDir)
		if err != nil && !os.IsNotExist(err) {
			return nil, 0, fmt.Errorf("read data dir: %w", err)
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			if err := addFile(filepath.Join(dataDir, e.Name()), "data/"+e.Name()); err != nil {
				return nil, 0, err
			}
		}
	}

	if err := tw.Close(); err != nil {
		return nil, 0, err
	}
	if err := gz.Close(); err != nil {
		return nil, 0, err
	}
	if count == 0 {
		return nil, 0, fmt.Errorf("нет файлов для резервной копии")
	}
	return buf.Bytes(), count, nil
}
