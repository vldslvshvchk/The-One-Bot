package updater

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/vldslvshvchk/The-One-Bot/internal/bot"
	"github.com/vldslvshvchk/The-One-Bot/internal/netroute"
	"github.com/vldslvshvchk/The-One-Bot/internal/sysutil"
	"github.com/vldslvshvchk/The-One-Bot/internal/telegram"
)

const (
	defaultBaseDir    = "/opt/the-one-bot"
	defaultInitScript = "/opt/etc/init.d/S98theonebot"
	defaultLogPath    = "/opt/var/log/the-one-bot.log"
	maxArchiveBytes   = 32 << 20 // 32 MiB safety cap
)

// Config configures the updater module.
type Config struct {
	Repo          string
	CurrentVer    string
	DataDir       string
	BaseDir       string
	InitScript    string
	LogPath       string
	CheckInterval time.Duration
	DisableIPv6   bool
	ProxyURL      string
	GetRoute      func() netroute.Route
}

type releaseInfo struct {
	TagName string `json:"tag_name"`
	Body    string `json:"body"`
	HTMLURL string `json:"html_url"`
}

type stateFile struct {
	LastNotified   string `json:"last_notified,omitempty"`
	PendingUpdated string `json:"pending_updated,omitempty"`
}

// Module checks GitHub Releases for new versions and performs verified self-updates.
type Module struct {
	cfg       Config
	statePath string

	mu       sync.Mutex
	state    stateFile
	updating bool
}

// New creates an updater module.
func New(cfg Config) (*Module, error) {
	if cfg.Repo == "" {
		cfg.Repo = "vldslvshvchk/The-One-Bot"
	}
	if cfg.BaseDir == "" {
		cfg.BaseDir = defaultBaseDir
	}
	if cfg.InitScript == "" {
		cfg.InitScript = defaultInitScript
	}
	if cfg.LogPath == "" {
		cfg.LogPath = defaultLogPath
	}
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create updater data dir: %w", err)
	}
	m := &Module{
		cfg:       cfg,
		statePath: filepath.Join(cfg.DataDir, "updater.json"),
	}
	m.loadState()
	return m, nil
}

func (m *Module) Name() string  { return "updater" }
func (m *Module) Title() string { return "⬆️ Обновление" }
func (m *Module) Commands() []bot.Command {
	return []bot.Command{
		{Name: "update", Description: "Проверка и установка обновлений"},
	}
}

// IsAsyncCallback marks update downloads/installs to run off the polling goroutine.
func (m *Module) IsAsyncCallback(action string) bool {
	return strings.HasPrefix(action, "apply:")
}

// Start sends post-update confirmation if applicable and runs periodic release checks.
func (m *Module) Start(ctx context.Context, notifier bot.Notifier) {
	go func() {
		// Notify once after restarting into a newly installed version.
		// Only clear PendingUpdated after delivery succeeds so transient blips don't drop it.
		m.mu.Lock()
		pending := m.state.PendingUpdated
		if pending != "" && pending != m.cfg.CurrentVer {
			pending = ""
		}
		m.mu.Unlock()

		if pending != "" && notifier != nil {
			msg := fmt.Sprintf("✅ <b>The One Bot обновлён до <code>%s</code></b>", html.EscapeString(pending))
			if err := notifier.Send(ctx, msg, nil); err != nil {
				log.Printf("updater post-update notify failed: %v", err)
			} else {
				m.mu.Lock()
				if m.state.PendingUpdated == pending {
					m.state.PendingUpdated = ""
					if saveErr := m.saveStateLocked(); saveErr != nil {
						log.Printf("updater save state failed: %v", saveErr)
					}
				}
				m.mu.Unlock()
			}
		}

		if m.cfg.CheckInterval <= 0 {
			return
		}

		// Wait briefly after startup before the first check.
		select {
		case <-time.After(1 * time.Minute):
		case <-ctx.Done():
			return
		}

		m.checkAndNotify(ctx, notifier)

		ticker := time.NewTicker(m.cfg.CheckInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				m.checkAndNotify(ctx, notifier)
			}
		}
	}()
}

func (m *Module) checkAndNotify(ctx context.Context, notifier bot.Notifier) {
	if notifier == nil {
		return
	}
	rel, err := m.fetchLatest(ctx)
	if err != nil {
		log.Printf("updater check failed: %v", err)
		return
	}
	if !IsNewer(m.cfg.CurrentVer, rel.TagName) {
		return
	}

	m.mu.Lock()
	alreadyNotified := m.state.LastNotified == rel.TagName
	m.mu.Unlock()
	if alreadyNotified {
		return
	}

	text := formatAvailable(m.cfg.CurrentVer, rel)
	kb := m.updateKeyboard(rel.TagName)
	if err := notifier.Send(ctx, text, kb); err != nil {
		log.Printf("updater notify failed: %v", err)
		return
	}

	m.mu.Lock()
	m.state.LastNotified = rel.TagName
	if err := m.saveStateLocked(); err != nil {
		log.Printf("updater save state failed: %v", err)
	}
	m.mu.Unlock()
}

func (m *Module) HandleCommand(ctx context.Context, _, _ string) (string, *telegram.InlineKeyboard, error) {
	return m.renderCheck(ctx)
}

func (m *Module) HandleCallback(ctx context.Context, action string) (bot.CallbackResult, error) {
	switch {
	case action == "check":
		text, kb, err := m.renderCheck(ctx)
		if err != nil {
			return bot.CallbackResult{}, err
		}
		return bot.CallbackResult{Text: text, Keyboard: kb, Toast: "Проверено"}, nil

	case strings.HasPrefix(action, "apply:"):
		tag := strings.TrimPrefix(action, "apply:")
		if !ValidTag(tag) {
			return bot.CallbackResult{}, fmt.Errorf("некорректная версия: %s", tag)
		}
		return m.applyUpdate(ctx, tag)

	default:
		return bot.CallbackResult{Toast: "Неизвестное действие"}, nil
	}
}

func (m *Module) renderCheck(ctx context.Context) (string, *telegram.InlineKeyboard, error) {
	rel, err := m.fetchLatest(ctx)
	if err != nil {
		return "", nil, err
	}
	if IsNewer(m.cfg.CurrentVer, rel.TagName) {
		return formatAvailable(m.cfg.CurrentVer, rel), m.updateKeyboard(rel.TagName), nil
	}
	text := fmt.Sprintf("⬆️ <b>Обновление</b>\n\nУстановлена актуальная версия: <code>%s</code>\nПоследний релиз: <code>%s</code>",
		html.EscapeString(m.cfg.CurrentVer), html.EscapeString(rel.TagName))
	kb := &telegram.InlineKeyboard{
		InlineKeyboard: [][]telegram.InlineButton{
			{
				{Text: "🔄 Проверить снова", CallbackData: "updater:check"},
				{Text: "⬅️ Меню", CallbackData: "menu:home"},
			},
		},
	}
	return text, kb, nil
}

func (m *Module) applyUpdate(ctx context.Context, tag string) (bot.CallbackResult, error) {
	m.mu.Lock()
	if m.updating {
		m.mu.Unlock()
		return bot.CallbackResult{Toast: "Обновление уже выполняется", Alert: true}, nil
	}
	m.updating = true
	m.mu.Unlock()

	defer func() {
		m.mu.Lock()
		m.updating = false
		m.mu.Unlock()
	}()

	arch, err := releaseArch()
	if err != nil {
		return bot.CallbackResult{}, err
	}

	dlCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	archiveName := fmt.Sprintf("the-one-bot-%s-linux-%s.tar.gz", tag, arch)
	baseURL := fmt.Sprintf("https://github.com/%s/releases/download/%s", m.cfg.Repo, tag)

	checksumsRaw, err := m.downloadBytes(dlCtx, baseURL+"/checksums.txt", 1<<20)
	if err != nil {
		return bot.CallbackResult{}, fmt.Errorf("не удалось скачать checksums.txt: %w", err)
	}
	expectedHash, ok := FindChecksum(string(checksumsRaw), archiveName)
	if !ok {
		return bot.CallbackResult{}, fmt.Errorf("контрольная сумма для %s не найдена", archiveName)
	}

	archiveTmp, err := os.CreateTemp(m.cfg.BaseDir, ".update-archive-*.tar.gz")
	if err != nil {
		return bot.CallbackResult{}, fmt.Errorf("не удалось создать временный файл: %w", err)
	}
	archivePath := archiveTmp.Name()
	_ = archiveTmp.Close()
	defer os.Remove(archivePath)

	actualHash, err := m.downloadToFile(dlCtx, baseURL+"/"+archiveName, archivePath, maxArchiveBytes)
	if err != nil {
		return bot.CallbackResult{}, fmt.Errorf("не удалось скачать %s: %w", archiveName, err)
	}
	if !strings.EqualFold(expectedHash, actualHash) {
		return bot.CallbackResult{}, errors.New("контрольная сумма архива не совпадает")
	}

	if err := m.installArchiveFile(archivePath); err != nil {
		return bot.CallbackResult{}, fmt.Errorf("ошибка установки: %w", err)
	}

	if err := m.scheduleRestart(); err != nil {
		return bot.CallbackResult{}, fmt.Errorf("не удалось запланировать перезапуск: %w", err)
	}

	m.mu.Lock()
	m.state.PendingUpdated = tag
	m.state.LastNotified = tag
	if saveErr := m.saveStateLocked(); saveErr != nil {
		log.Printf("updater save state failed: %v", saveErr)
	}
	m.mu.Unlock()

	text := fmt.Sprintf(
		"✅ <b>Обновление скачано и проверено</b> (<code>%s</code>)\n\n"+
			"Установка займёт 1–2 минуты. Бот перезапустится автоматически.\n"+
			"Напишите /start через 2 минуты.",
		html.EscapeString(tag),
	)
	return bot.CallbackResult{Text: text, Toast: "Обновление установлено, перезапускаюсь…"}, nil
}

func (m *Module) installArchiveFile(archivePath string) error {
	af, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer af.Close()

	gz, err := gzip.NewReader(af)
	if err != nil {
		return err
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	stageDir := filepath.Join(m.cfg.BaseDir, ".update-stage")
	_ = os.RemoveAll(stageDir)
	if err := os.MkdirAll(stageDir, 0o700); err != nil {
		return err
	}
	defer os.RemoveAll(stageDir)

	allowed := map[string]os.FileMode{
		"the-one-bot":        0o755,
		"S98theonebot":       0o755,
		"uninstall.sh":       0o755,
		"config.example.env": 0o644,
	}

	found := make(map[string]bool)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		name := filepath.Base(filepath.Clean(hdr.Name))
		mode, ok := allowed[name]
		if !ok {
			continue
		}
		dst := filepath.Join(stageDir, name)
		f, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(f, io.LimitReader(tr, maxArchiveBytes))
		closeErr := f.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		found[name] = true
	}

	if !found["the-one-bot"] {
		return errors.New("в архиве отсутствует бинарник the-one-bot")
	}

	// Free the compressed archive before moving extracted binaries into place on small /opt.
	_ = gz.Close()
	_ = af.Close()
	_ = os.Remove(archivePath)

	// Atomically replace files; config.env and data/ are never touched.
	if err := sysutil.MoveOrCopyAtomic(filepath.Join(stageDir, "the-one-bot"), filepath.Join(m.cfg.BaseDir, "the-one-bot"), 0o755); err != nil {
		return err
	}
	if found["uninstall.sh"] {
		if err := sysutil.MoveOrCopyAtomic(filepath.Join(stageDir, "uninstall.sh"), filepath.Join(m.cfg.BaseDir, "uninstall.sh"), 0o755); err != nil {
			log.Printf("updater warning: failed to replace uninstall.sh: %v", err)
		}
	}
	if found["config.example.env"] {
		if err := sysutil.MoveOrCopyAtomic(filepath.Join(stageDir, "config.example.env"), filepath.Join(m.cfg.BaseDir, "config.example.env"), 0o644); err != nil {
			log.Printf("updater warning: failed to replace config.example.env: %v", err)
		}
	}
	if found["S98theonebot"] {
		if err := os.MkdirAll(filepath.Dir(m.cfg.InitScript), 0o755); err != nil {
			log.Printf("updater warning: failed to create init.d dir: %v", err)
		} else if err := sysutil.MoveOrCopyAtomic(filepath.Join(stageDir, "S98theonebot"), m.cfg.InitScript, 0o755); err != nil {
			log.Printf("updater warning: failed to replace %s: %v", m.cfg.InitScript, err)
		}
	}
	return nil
}

func (m *Module) scheduleRestart() error {
	// Wait 3s so Telegram receives the confirmation message before SIGTERM arrives.
	// Avoid passing paths as positional args after `sh -c`: KeeneticOS's /bin/sh
	// wrapper drops $1+, so inline safely single-quoted paths and log output.
	script := buildRestartScript(m.cfg.InitScript, m.cfg.LogPath)
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	return detachAndStart(cmd)
}

func buildRestartScript(initScript, logPath string) string {
	if logPath == "" {
		logPath = defaultLogPath
	}
	return fmt.Sprintf("sleep 3; %s restart >> %s 2>&1", shellQuote(initScript), shellQuote(logPath))
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func (m *Module) fetchLatest(ctx context.Context) (releaseInfo, error) {
	endpoint := fmt.Sprintf("https://api.github.com/repos/%s/releases/latest", m.cfg.Repo)
	raw, err := m.downloadBytes(ctx, endpoint, 1<<20)
	if err != nil {
		return releaseInfo{}, err
	}
	var rel releaseInfo
	if err := json.Unmarshal(raw, &rel); err != nil {
		return releaseInfo{}, fmt.Errorf("invalid release JSON: %w", err)
	}
	if !ValidTag(rel.TagName) {
		return releaseInfo{}, fmt.Errorf("invalid release tag %q", rel.TagName)
	}
	return rel, nil
}

func (m *Module) routeCandidates() []netroute.Route {
	// Try direct first, then the active Telegram route (if different), so updates
	// work whether GitHub is reachable directly or via the router's policy/tunnel.
	routes := []netroute.Route{netroute.Direct()}
	if m.cfg.ProxyURL == "" && m.cfg.GetRoute != nil {
		active := m.cfg.GetRoute()
		if active.Key() != routes[0].Key() {
			routes = append(routes, active)
		}
	}
	return routes
}

func (m *Module) downloadBytes(ctx context.Context, rawURL string, limit int64) ([]byte, error) {
	var lastErr error
	for _, r := range m.routeCandidates() {
		client, err := m.newHTTPClient(r)
		if err != nil {
			lastErr = err
			continue
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "The-One-Bot/"+m.cfg.CurrentVer)
		req.Header.Set("Accept", "application/vnd.github+json")

		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		resp.Body.Close()
		if readErr != nil {
			lastErr = readErr
			continue
		}
		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("HTTP %d from %s", resp.StatusCode, rawURL)
			continue
		}
		if int64(len(body)) > limit {
			return nil, fmt.Errorf("response exceeds size limit (%d bytes)", limit)
		}
		return body, nil
	}
	return nil, lastErr
}

func (m *Module) newHTTPClient(route netroute.Route) (*http.Client, error) {
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	transport := &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		TLSHandshakeTimeout: 10 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if m.cfg.DisableIPv6 && network == "tcp" {
				network = "tcp4"
			}
			return netroute.DialContext(ctx, dialer, route, network, addr)
		},
	}
	if m.cfg.ProxyURL != "" {
		u, err := url.Parse(m.cfg.ProxyURL)
		if err != nil {
			return nil, err
		}
		transport.Proxy = http.ProxyURL(u)
	}
	return &http.Client{
		Transport: transport,
		Timeout:   90 * time.Second,
	}, nil
}

// FindChecksum locates the SHA-256 hex digest for filename in checksums.txt.
func FindChecksum(checksumsText, filename string) (string, bool) {
	for _, line := range strings.Split(checksumsText, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		if name == filename && len(fields[0]) == 64 {
			return fields[0], true
		}
	}
	return "", false
}

func releaseArch() (string, error) {
	switch runtime.GOARCH {
	case "mipsle", "mips", "arm64", "amd64":
		return runtime.GOARCH, nil
	case "arm":
		return "armv7", nil
	default:
		return "", fmt.Errorf("неподдерживаемая архитектура: %s", runtime.GOARCH)
	}
}

func formatAvailable(current string, rel releaseInfo) string {
	var sb strings.Builder
	sb.WriteString("🆕 <b>Доступно обновление The One Bot</b>\n\n")
	fmt.Fprintf(&sb, "Установлено: <code>%s</code>\n", html.EscapeString(current))
	fmt.Fprintf(&sb, "Новая версия: <code>%s</code>", html.EscapeString(rel.TagName))
	if body := strings.TrimSpace(rel.Body); body != "" {
		r := []rune(body)
		if len(r) > 600 {
			body = string(r[:597]) + "…"
		}
		fmt.Fprintf(&sb, "\n\n%s", html.EscapeString(body))
	}
	return sb.String()
}

func (m *Module) updateKeyboard(tag string) *telegram.InlineKeyboard {
	return &telegram.InlineKeyboard{
		InlineKeyboard: [][]telegram.InlineButton{
			{{Text: "⬇️ Обновить до " + tag, CallbackData: "updater:apply:" + tag}},
			{
				{Text: "🔄 Проверить снова", CallbackData: "updater:check"},
				{Text: "⬅️ Меню", CallbackData: "menu:home"},
			},
		},
	}
}

func (m *Module) loadState() {
	raw, err := os.ReadFile(m.statePath)
	if err != nil {
		return
	}
	var st stateFile
	if json.Unmarshal(raw, &st) == nil {
		m.state = st
	}
}

func (m *Module) downloadToFile(ctx context.Context, rawURL, dstPath string, limit int64) (string, error) {
	var lastErr error
	for _, r := range m.routeCandidates() {
		client, err := m.newHTTPClient(r)
		if err != nil {
			lastErr = err
			continue
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return "", err
		}
		req.Header.Set("User-Agent", "The-One-Bot/"+m.cfg.CurrentVer)
		req.Header.Set("Accept", "application/octet-stream")

		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			lastErr = fmt.Errorf("HTTP %d from %s", resp.StatusCode, rawURL)
			continue
		}
		if resp.ContentLength > limit {
			resp.Body.Close()
			return "", fmt.Errorf("response exceeds size limit (%d bytes)", limit)
		}

		out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			resp.Body.Close()
			return "", err
		}
		hasher := sha256.New()
		n, copyErr := io.Copy(io.MultiWriter(out, hasher), io.LimitReader(resp.Body, limit+1))
		resp.Body.Close()
		closeErr := out.Close()
		if copyErr != nil {
			lastErr = copyErr
			continue
		}
		if closeErr != nil {
			return "", closeErr
		}
		if n > limit {
			return "", fmt.Errorf("response exceeds size limit (%d bytes)", limit)
		}
		return hex.EncodeToString(hasher.Sum(nil)), nil
	}
	return "", lastErr
}

func (m *Module) saveStateLocked() error {
	data, err := json.MarshalIndent(m.state, "", "  ")
	if err != nil {
		return err
	}
	return sysutil.WriteFileAtomic(m.statePath, data, 0o600)
}
