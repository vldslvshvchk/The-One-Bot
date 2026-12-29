package services

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// CompanionDef describes an optional companion daemon shown on a service card.
type CompanionDef struct {
	Name       string
	ProcName   string
	InitScript string
}

// ServiceDef declaratively describes an external Entware service.
type ServiceDef struct {
	ID            string
	Name          string
	Binary        string
	ProcName      string
	InitScript    string
	AltCLI        string
	VersionArg    string
	InstallCmd    string
	InstallNote   string
	HideIfMissing bool
	Companions    []CompanionDef
}

// CompanionStatus holds runtime state of a companion daemon.
type CompanionStatus struct {
	Name      string
	Installed bool
	Running   bool
	PIDs      []int
}

// Status holds the inspected state of an external service.
type Status struct {
	Def        ServiceDef
	Installed  bool
	Running    bool
	PIDs       []int
	Version    string
	Companions []CompanionStatus
}

// DefaultServices returns the built-in registry of external services.
// Add new services here to expose them in the /services tab.
func DefaultServices() []ServiceDef {
	return []ServiceDef{
		{
			ID:         "hydraroute",
			Name:       "HydraRoute Neo",
			Binary:     "/opt/bin/hrneo",
			ProcName:   "hrneo",
			InitScript:  "/opt/etc/init.d/S99hrneo",
			AltCLI:      "/opt/bin/neo",
			VersionArg:  "--version",
			InstallCmd:  `opkg update && opkg install curl ca-certificates && curl -fsSL "https://git.zerrolabs.org/Ground-Zerro/release/pages/keenetic/install-neo.sh" | sh`,
			InstallNote: "Для работы HydraRoute Neo требуется системный компонент роутера «Xtables-addons для Netfilter». Вместе с сервисом будет установлен веб-интерфейс HRweb (порт 2000).",
			Companions: []CompanionDef{
				{
					Name:       "HRweb",
					ProcName:   "hrweb",
					InitScript: "/opt/etc/init.d/S99hrweb",
				},
				{
					Name:       "HRdns",
					ProcName:   "hrdns",
					InitScript: "/opt/etc/init.d/S09hrdns",
				},
			},
		},
		{
			ID:            "hrweb",
			Name:          "HRweb",
			Binary:        "/opt/bin/hrweb",
			ProcName:      "hrweb",
			InitScript:    "/opt/etc/init.d/S99hrweb",
			HideIfMissing: true,
		},
		{
			ID:            "hrdns",
			Name:          "HRdns",
			Binary:        "/opt/bin/hrdns",
			ProcName:      "hrdns",
			InitScript:    "/opt/etc/init.d/S09hrdns",
			HideIfMissing: true,
		},
		{
			ID:            "xray",
			Name:          "Xray",
			Binary:        "/opt/sbin/xray",
			ProcName:      "xray",
			InitScript:    "/opt/etc/init.d/S24xray",
			VersionArg:    "version",
			HideIfMissing: true,
		},
	}
}

func fileExists(path string) bool {
	if path == "" {
		return false
	}
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

// IsInstalled reports whether the service binary or init script is present.
func IsInstalled(def ServiceDef) bool {
	return fileExists(def.InitScript) || fileExists(def.Binary) || fileExists(def.AltCLI)
}

// FindPIDs scans /proc for processes whose comm matches procName exactly.
func FindPIDs(procName string) []int {
	return findPIDsInDir("/proc", procName)
}

func findPIDsInDir(procDir, procName string) []int {
	if procName == "" {
		return nil
	}
	entries, err := os.ReadDir(procDir)
	if err != nil {
		return nil
	}
	var pids []int
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		comm, err := os.ReadFile(filepath.Join(procDir, e.Name(), "comm"))
		if err != nil {
			continue
		}
		if strings.TrimSpace(string(comm)) == procName {
			pids = append(pids, pid)
		}
	}
	sort.Ints(pids)
	return pids
}

// CheckStatus gathers installation state, PIDs, version, and companion statuses.
func CheckStatus(ctx context.Context, def ServiceDef) Status {
	st := Status{
		Def:       def,
		Installed: IsInstalled(def),
	}
	if !st.Installed {
		return st
	}
	st.PIDs = FindPIDs(def.ProcName)
	st.Running = len(st.PIDs) > 0

	if def.VersionArg != "" && fileExists(def.Binary) {
		st.Version = readVersion(ctx, def.Binary, def.VersionArg)
	}

	for _, c := range def.Companions {
		pids := FindPIDs(c.ProcName)
		installed := fileExists(c.InitScript) || len(pids) > 0
		if !installed {
			continue
		}
		st.Companions = append(st.Companions, CompanionStatus{
			Name:      c.Name,
			Installed: installed,
			Running:   len(pids) > 0,
			PIDs:      pids,
		})
	}
	return st
}

// Restart restarts the given external service using its init script (or AltCLI fallback).
// Uses a detached timeout context so the command completes even during brief network blips.
func Restart(def ServiceDef) (string, error) {
	if !IsInstalled(def) {
		return "", fmt.Errorf("сервис %s не установлен", def.Name)
	}

	var cmd *exec.Cmd
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	switch {
	case fileExists(def.InitScript):
		cmd = exec.CommandContext(ctx, "/bin/sh", def.InitScript, "restart")
	case fileExists(def.AltCLI):
		cmd = exec.CommandContext(ctx, def.AltCLI, "restart")
	default:
		return "", fmt.Errorf("не найден init-скрипт для %s", def.Name)
	}
	cmd.Env = envWithoutLDLibraryPath()

	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out

	err := cmd.Run()
	return strings.TrimSpace(out.String()), err
}

// Install runs the service's configured InstallCmd inside a detached 3-minute timeout.
func Install(def ServiceDef) (string, error) {
	if def.InstallCmd == "" {
		return "", fmt.Errorf("автоустановка для %s не настроена", def.Name)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", def.InstallCmd)
	cmd.Env = envWithoutLDLibraryPath()

	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out

	err := cmd.Run()
	return tailOutput(out.String(), 400), err
}

func tailOutput(raw string, maxRunes int) string {
	s := strings.TrimSpace(raw)
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return "…" + string(r[len(r)-maxRunes+1:])
}

func readVersion(ctx context.Context, bin, arg string) string {
	runCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	cmd := exec.CommandContext(runCtx, bin, arg)
	cmd.Env = envWithoutLDLibraryPath()
	out, err := cmd.CombinedOutput()
	if err != nil && len(out) == 0 {
		return ""
	}
	return parseVersionOutput(string(out))
}

func parseVersionOutput(raw string) string {
	line := strings.TrimSpace(raw)
	if idx := strings.IndexByte(line, '\n'); idx >= 0 {
		line = strings.TrimSpace(line[:idx])
	}
	if len(line) > 48 {
		line = line[:48]
	}
	return line
}

func envWithoutLDLibraryPath() []string {
	env := os.Environ()
	out := make([]string, 0, len(env))
	for _, entry := range env {
		if strings.HasPrefix(entry, "LD_LIBRARY_PATH=") {
			continue
		}
		out = append(out, entry)
	}
	return out
}
