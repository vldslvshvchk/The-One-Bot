package system

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ServiceRow represents a single row in the Services table of /sys.
type ServiceRow struct {
	Name    string
	Running bool
	Version string
	RSSKB   uint64
}

// ExtraInfo holds additional host diagnostics rendered in the /sys card.
type ExtraInfo struct {
	LocalIP        string
	ExternalIP     string
	CPUModel       string
	CPUTemp        string
	WiFiTemp       string
	SwapTotalKB    uint64
	SwapFreeKB     uint64
	ProcessCount   int
	SSHConns       int
	InstalledPkgs  int
	UpgradablePkgs int
	HasUpgradable  bool
	Distro         string
	Services       []ServiceRow
}

var trackedServices = []struct {
	Name        string
	ProcName    string
	PkgNames    []string
	InitScripts []string
}{
	{Name: "hrweb", ProcName: "hrweb", PkgNames: []string{"hrweb"}, InitScripts: []string{"/opt/etc/init.d/S99hrweb"}},
	{Name: "hrneo", ProcName: "hrneo", PkgNames: []string{"hrneo"}, InitScripts: []string{"/opt/etc/init.d/S99hrneo"}},
	{Name: "hrdns", ProcName: "hrdns", PkgNames: []string{"hrdns"}, InitScripts: []string{"/opt/etc/init.d/S09hrdns", "/opt/etc/init.d/S99hrdns"}},
	{Name: "xray", ProcName: "xray", PkgNames: []string{"xray-core", "xray"}, InitScripts: []string{"/opt/etc/init.d/S24xray", "/opt/etc/init.d/S99xkeen"}},
	{Name: "sing-box", ProcName: "sing-box", PkgNames: []string{"sing-box"}, InitScripts: []string{"/opt/etc/init.d/S99sing-box"}},
	{Name: "AdGuardHome", ProcName: "AdGuardHome", PkgNames: []string{"adguardhome-go", "adguardhome"}, InitScripts: []string{"/opt/etc/init.d/S99adguardhome"}},
	{Name: "wg-obfuscator", ProcName: "wg-obfuscator", PkgNames: []string{"wg-obfuscator"}, InitScripts: []string{"/opt/etc/init.d/S99wg-obfuscator"}},
}

// ReadExtraInfo gathers local system, opkg, thermal, network, and service stats.
func ReadExtraInfo(ctx context.Context) ExtraInfo {
	var info ExtraInfo

	info.LocalIP = readInterfaceIPv4("br0")
	info.ExternalIP = readExternalIPv4(ctx)
	info.CPUModel = readCPUModel()
	info.CPUTemp = readCPUTemp()
	info.WiFiTemp = readWiFiTempHwmon()
	info.SwapTotalKB, info.SwapFreeKB = readSwapKB()
	info.SSHConns = readSSHConns()
	info.Distro = readDistro()

	pkgVersions, installed := readOpkgStatus("/opt/lib/opkg/status")
	info.InstalledPkgs = installed

	if upg, ok := readUpgradableCount(ctx); ok {
		info.UpgradablePkgs = upg
		info.HasUpgradable = true
	}

	procCount, svcStats := scanProc("/proc")
	info.ProcessCount = procCount

	info.Services = filterInstalledServices(pkgVersions, svcStats, anyFileExists)

	return info
}

func anyFileExists(paths []string) bool {
	for _, p := range paths {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return true
		}
	}
	return false
}

// filterInstalledServices returns only services that are currently running,
// have an installed opkg package, or have a matching init script present.
func filterInstalledServices(pkgVersions map[string]string, svcStats map[string]uint64, exists func([]string) bool) []ServiceRow {
	rows := make([]ServiceRow, 0, len(trackedServices))
	for _, ts := range trackedServices {
		row := ServiceRow{Name: ts.Name}
		if rss, running := svcStats[ts.ProcName]; running {
			row.Running = true
			row.RSSKB = rss
		}
		hasPkg := false
		for _, pkg := range ts.PkgNames {
			if ver, ok := pkgVersions[pkg]; ok {
				hasPkg = true
				row.Version = ver
				break
			}
		}
		if !row.Running && !hasPkg && !exists(ts.InitScripts) {
			continue
		}
		rows = append(rows, row)
	}
	return rows
}

func readInterfaceIPv4(name string) string {
	iface, err := net.InterfaceByName(name)
	if err != nil {
		return ""
	}
	addrs, err := iface.Addrs()
	if err != nil {
		return ""
	}
	for _, a := range addrs {
		var ip net.IP
		switch v := a.(type) {
		case *net.IPNet:
			ip = v.IP
		case *net.IPAddr:
			ip = v.IP
		}
		if ip4 := ip.To4(); ip4 != nil && !ip4.IsLoopback() {
			return ip4.String()
		}
	}
	return ""
}

func readExternalIPv4(_ context.Context) string {
	data, err := os.ReadFile("/proc/net/route")
	if err != nil {
		return ""
	}
	ifName := ParseDefaultRouteIface(string(data))
	if ifName == "" {
		return ""
	}
	ip := readInterfaceIPv4(ifName)
	return ip
}

// ParseDefaultRouteIface extracts the interface name of the IPv4 default route from /proc/net/route.
func ParseDefaultRouteIface(routeTable string) string {
	for i, line := range strings.Split(routeTable, "\n") {
		if i == 0 {
			continue // header
		}
		fields := strings.Fields(line)
		if len(fields) < 8 {
			continue
		}
		if fields[1] == "00000000" && fields[7] == "00000000" {
			return fields[0]
		}
	}
	return ""
}

func readCPUModel() string {
	if data, err := os.ReadFile("/proc/cpuinfo"); err == nil {
		if model := ParseCPUModel(string(data)); model != "" {
			return model
		}
	}
	if data, err := os.ReadFile("/proc/device-tree/model"); err == nil {
		s := strings.TrimSpace(strings.TrimRight(string(data), "\x00"))
		if s != "" {
			return s
		}
	}
	return ""
}

// ParseCPUModel extracts the best CPU/SoC name from /proc/cpuinfo.
func ParseCPUModel(cpuinfo string) string {
	keys := []string{"system type", "model name", "Hardware", "machine", "cpu model"}
	found := make(map[string]string)
	for _, line := range strings.Split(cpuinfo, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if _, exists := found[k]; !exists {
			found[k] = v
		}
	}
	for _, k := range keys {
		if v, ok := found[k]; ok {
			return v
		}
	}
	return ""
}

func readCPUTemp() string {
	matches, err := filepath.Glob("/sys/class/thermal/thermal_zone*/temp")
	if err != nil {
		return ""
	}
	maxVal := 0.0
	found := false
	for _, path := range matches {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		val, err := strconv.ParseFloat(strings.TrimSpace(string(raw)), 64)
		if err != nil || val <= 0 {
			continue
		}
		if val > 1000 {
			val /= 1000.0
		}
		if val >= 10 && val <= 130 && (!found || val > maxVal) {
			maxVal = val
			found = true
		}
	}
	if !found {
		return ""
	}
	return fmt.Sprintf("%.1f°C", maxVal)
}

func readWiFiTempHwmon() string {
	matches, err := filepath.Glob("/sys/class/hwmon/hwmon*")
	if err != nil {
		return ""
	}
	maxVal := 0.0
	found := false
	for _, dir := range matches {
		nameRaw, err := os.ReadFile(filepath.Join(dir, "name"))
		if err != nil {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(string(nameRaw)))
		if !strings.HasPrefix(name, "mt7") && !strings.HasPrefix(name, "phy") {
			continue
		}
		for i := 1; i <= 8; i++ {
			raw, err := os.ReadFile(filepath.Join(dir, fmt.Sprintf("temp%d_input", i)))
			if err != nil {
				continue
			}
			val, err := strconv.ParseFloat(strings.TrimSpace(string(raw)), 64)
			if err != nil || val <= 0 {
				continue
			}
			if val > 1000 {
				val /= 1000.0
			}
			if val >= 10 && val <= 130 && (!found || val > maxVal) {
				maxVal = val
				found = true
			}
		}
	}
	if !found {
		return ""
	}
	return fmt.Sprintf("%.0f°C", maxVal)
}

func readSwapKB() (totalKB, freeKB uint64) {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0
	}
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
		case "SwapTotal":
			totalKB = n
		case "SwapFree":
			freeKB = n
		}
	}
	return totalKB, freeKB
}

func readSSHConns() int {
	total := 0
	for _, path := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		total += CountSSHConns(string(data))
	}
	return total
}

// CountSSHConns counts ESTABLISHED (state 01) connections on ports 22 or 222.
func CountSSHConns(procNetTCP string) int {
	count := 0
	for i, line := range strings.Split(procNetTCP, "\n") {
		if i == 0 {
			continue // header
		}
		fields := strings.Fields(line)
		if len(fields) < 4 || fields[3] != "01" {
			continue
		}
		_, portHex, ok := strings.Cut(fields[1], ":")
		if !ok {
			continue
		}
		switch strings.ToUpper(portHex) {
		case "0016", "00DE": // 22, 222
			count++
		}
	}
	return count
}

func readDistro() string {
	for _, p := range []string{"/opt/etc/os-release", "/opt/etc/entware_release"} {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if d := ParseDistro(string(data)); d != "" {
			return d
		}
	}
	if _, err := os.Stat("/opt/etc/opkg.conf"); err == nil {
		return "Entware"
	}
	return ""
}

// ParseDistro extracts PRETTY_NAME or RELEASE/VERSION from os-release/entware_release.
func ParseDistro(content string) string {
	vals := make(map[string]string)
	for _, line := range strings.Split(content, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		if v != "" {
			vals[k] = v
		}
	}
	if s := vals["PRETTY_NAME"]; s != "" {
		return s
	}
	if s := vals["release"]; s != "" {
		return "Entware " + s
	}
	if s := vals["VERSION"]; s != "" {
		return "Entware " + s
	}
	return ""
}

func readOpkgStatus(path string) (versions map[string]string, count int) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, 0
	}
	return ParseOpkgStatus(string(data))
}

// ParseOpkgStatus extracts installed package versions and total count from opkg's status file.
func ParseOpkgStatus(content string) (versions map[string]string, count int) {
	versions = make(map[string]string)
	var curPkg, curVer, curStatus string
	flush := func() {
		if curPkg != "" && strings.Contains(curStatus, "installed") {
			versions[curPkg] = curVer
			count++
		}
		curPkg, curVer, curStatus = "", "", ""
	}
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			flush()
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		switch k {
		case "Package":
			curPkg = v
		case "Version":
			curVer = v
		case "Status":
			curStatus = v
		}
	}
	flush()
	return versions, count
}

func readUpgradableCount(ctx context.Context) (int, bool) {
	list, err := ReadUpgradableList(ctx)
	if err != nil {
		return 0, false
	}
	return len(list), true
}

// ReadUpgradableList returns lines from `opkg list-upgradable` (local cache, no network).
func ReadUpgradableList(ctx context.Context) ([]string, error) {
	opkg := "/opt/bin/opkg"
	if _, err := os.Stat(opkg); err != nil {
		var lookErr error
		opkg, lookErr = exec.LookPath("opkg")
		if lookErr != nil {
			return nil, lookErr
		}
	}
	runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(runCtx, opkg, "list-upgradable")
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	var list []string
	for _, line := range strings.Split(out.String(), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			list = append(list, line)
		}
	}
	return list, nil
}

func scanProc(procDir string) (total int, svcRSS map[string]uint64) {
	svcRSS = make(map[string]uint64)
	tracked := make(map[string]bool, len(trackedServices))
	for _, ts := range trackedServices {
		tracked[ts.ProcName] = true
	}

	entries, err := os.ReadDir(procDir)
	if err != nil {
		return 0, svcRSS
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		total++
		pidDir := filepath.Join(procDir, e.Name())
		commRaw, err := os.ReadFile(filepath.Join(pidDir, "comm"))
		if err != nil {
			continue
		}
		comm := strings.TrimSpace(string(commRaw))
		if !tracked[comm] {
			continue
		}
		rss := readVmRSSKB(filepath.Join(pidDir, "status"))
		svcRSS[comm] += rss
	}
	return total, svcRSS
}

func readVmRSSKB(statusPath string) uint64 {
	data, err := os.ReadFile(statusPath)
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.HasPrefix(line, "VmRSS:") {
			continue
		}
		fields := strings.Fields(strings.TrimPrefix(line, "VmRSS:"))
		if len(fields) == 0 {
			return 0
		}
		n, err := strconv.ParseUint(fields[0], 10, 64)
		if err == nil {
			return n
		}
	}
	return 0
}

func formatKBShort(kb uint64) string {
	const mb = 1024
	const gb = 1024 * mb
	switch {
	case kb == 0:
		return "0B"
	case kb >= gb:
		return fmt.Sprintf("%.1fG", float64(kb)/float64(gb))
	case kb >= mb:
		return fmt.Sprintf("%.0fM", float64(kb)/float64(mb))
	default:
		return fmt.Sprintf("%dK", kb)
	}
}

func formatRSSMB(kb uint64) string {
	return fmt.Sprintf("%.1fM", float64(kb)/1024.0)
}

func formatBytesShort(b uint64) string {
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
	)
	switch {
	case b == 0:
		return "0B"
	case b >= gb:
		return fmt.Sprintf("%.1fG", float64(b)/float64(gb))
	case b >= mb:
		return fmt.Sprintf("%.0fM", float64(b)/float64(mb))
	case b >= kb:
		return fmt.Sprintf("%.0fK", float64(b)/float64(kb))
	default:
		return fmt.Sprintf("%dB", b)
	}
}
