package system

import (
	"context"
	"fmt"
	"html"
	"log"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/vldslvshvchk/The-One-Bot/internal/bot"
	"github.com/vldslvshvchk/The-One-Bot/internal/logutil"
	"github.com/vldslvshvchk/The-One-Bot/internal/ndmc"
	"github.com/vldslvshvchk/The-One-Bot/internal/telegram"
)

// Module implements the /sys monitoring and reboot module.
type Module struct {
	ndmc       *ndmc.Client
	diskPath   string
	logPath    string
	configPath string
	dataDir    string
	docSender  bot.DocumentSender
	redact     func(string) string
	state       *State
	routeInfo   func() string
	resetAlerts atomic.Bool
}

// SetBackupSources configures paths and upload capability for sending bot backups to Telegram.
func (m *Module) SetBackupSources(configPath, dataDir string, sender bot.DocumentSender) {
	m.configPath = configPath
	m.dataDir = dataDir
	m.docSender = sender
}

// SetLogSource configures the log file path and optional secret-redaction callback for the Logs view.
func (m *Module) SetLogSource(path string, redact func(string) string) {
	m.logPath = path
	m.redact = redact
}

// New creates a System module instance.
func New(client *ndmc.Client, diskPath string) *Module {
	if diskPath == "" {
		diskPath = "/opt"
	}
	return &Module{
		ndmc:     client,
		diskPath: diskPath,
		state:    &State{},
	}
}

// SetState attaches persistent storage used for reboot detection and alert preferences.
func (m *Module) SetState(s *State) {
	if s != nil {
		m.state = s
	}
}

// SetRouteInfo registers a callback returning the active Telegram connection route.
func (m *Module) SetRouteInfo(fn func() string) {
	m.routeInfo = fn
}

func (m *Module) Name() string  { return "system" }
func (m *Module) Title() string { return "🖥 Система" }
func (m *Module) Commands() []bot.Command {
	return []bot.Command{
		{Name: "sys", Description: "Состояние роутера, ресурсы и перезагрузка"},
	}
}

func (m *Module) Start(ctx context.Context, notifier bot.Notifier) {
	go m.checkAndNotifyReboot(ctx, notifier, readBootID())
	go m.runResourceMonitor(ctx, notifier)
}

func (m *Module) runResourceMonitor(ctx context.Context, notifier bot.Notifier) {
	if notifier == nil {
		return
	}
	active := make(map[string]bool)

	ticker := time.NewTicker(2 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if m.resetAlerts.Swap(false) || !m.state.ResourceAlertsEnabled() {
				if len(active) > 0 {
					clear(active)
				}
				if !m.state.ResourceAlertsEnabled() {
					continue
				}
			}
			cfg := m.state.AlertConfig()
			snap := m.collectResourceSnapshot(ctx)
			events := EvalAlerts(snap, cfg, active)
			for _, ev := range events {
				kb := &telegram.InlineKeyboard{
					InlineKeyboard: [][]telegram.InlineButton{
						{{Text: "🖥 Открыть систему", CallbackData: "open:system"}},
					},
				}
				if err := notifier.Send(ctx, ev.Message, kb); err != nil {
					log.Printf("system resource alert %s failed: %v", ev.Key, err)
				}
			}
		}
	}
}

func (m *Module) collectResourceSnapshot(ctx context.Context) ResourceSnapshot {
	snap := ResourceSnapshot{DiskPath: m.diskPath}
	stats := m.ndmc.ReadSystemStats(ctx)
	if stats.MemTotalKB > 0 {
		avail := stats.MemAvailKB
		if avail == 0 {
			avail = stats.MemFreeKB
		}
		snap.RAMFreePct = float64(avail) * 100 / float64(stats.MemTotalKB)
		snap.HasRAM = true
	}
	if total, _, free, ok := diskUsage(m.diskPath); ok && total > 0 {
		snap.DiskFreePct = float64(free) * 100 / float64(total)
		snap.HasDisk = true
	}
	if t := readCPUTemp(); t != "" {
		if v, ok := ParseMaxTempC(t); ok {
			snap.CPUTempC = v
			snap.HasCPUTemp = true
		}
	}
	wt := m.ndmc.ListWiFiTemps(ctx)
	if wt == "" {
		wt = readWiFiTempHwmon()
	}
	if wt != "" {
		if v, ok := ParseMaxTempC(wt); ok {
			snap.WiFiTempC = v
			snap.HasWiFiTemp = true
		}
	}
	return snap
}

func (m *Module) checkAndNotifyReboot(ctx context.Context, notifier bot.Notifier, bootID string) {
	if m.state == nil || bootID == "" {
		return
	}
	shouldNotify, err := m.state.CheckBootID(bootID)
	if err != nil {
		log.Printf("system state save failed: %v", err)
	}
	if !shouldNotify || notifier == nil {
		return
	}

	text := m.renderRebootAlert(ctx)
	kb := &telegram.InlineKeyboard{
		InlineKeyboard: [][]telegram.InlineButton{
			{{Text: "🖥 Открыть систему", CallbackData: "open:system"}},
		},
	}

	// Retry briefly in case the router's uplink/VPN is still settling after boot.
	delays := []time.Duration{0, 5 * time.Second, 10 * time.Second, 20 * time.Second}
	for _, d := range delays {
		if d > 0 {
			select {
			case <-time.After(d):
			case <-ctx.Done():
				return
			}
		}
		if err := notifier.Send(ctx, text, kb); err == nil {
			if saveErr := m.state.MarkBootID(bootID); saveErr != nil {
				log.Printf("system mark boot_id failed: %v", saveErr)
			}
			return
		} else {
			log.Printf("system reboot notify failed: %v", err)
		}
	}
}

func (m *Module) renderRebootAlert(ctx context.Context) string {
	ver := m.ndmc.ReadVersionInfo(ctx)
	stats := m.ndmc.ReadSystemStats(ctx)

	var sb strings.Builder
	sb.WriteString("🔁 <b>Роутер перезагрузился</b>\n\n")
	if ver.Model != "" || ver.HWID != "" {
		var parts []string
		if ver.Model != "" {
			parts = append(parts, fmt.Sprintf("<b>%s</b>", html.EscapeString(ver.Model)))
		}
		if ver.HWID != "" {
			parts = append(parts, fmt.Sprintf("<code>%s</code>", html.EscapeString(ver.HWID)))
		}
		sb.WriteString(strings.Join(parts, " • ") + "\n")
	}
	if ver.Firmware != "" {
		fmt.Fprintf(&sb, "Прошивка: <code>%s</code>\n", html.EscapeString(ver.Firmware))
	}
	if stats.UptimeSec > 0 {
		fmt.Fprintf(&sb, "Аптайм: %s\n", formatDuration(int64(stats.UptimeSec)))
	}
	fmt.Fprintf(&sb, "Время: %s", time.Now().Local().Format("02.01 15:04:05"))
	return sb.String()
}

func (m *Module) HandleCommand(ctx context.Context, _, _ string) (string, *telegram.InlineKeyboard, error) {
	return m.renderCard(ctx), m.mainKeyboard(), nil
}

func (m *Module) HandleCallback(ctx context.Context, action string) (bot.CallbackResult, error) {
	switch {
	case action == "refresh":
		return bot.CallbackResult{
			Text:     m.renderCard(ctx),
			Keyboard: m.mainKeyboard(),
			Toast:    "Обновлено",
		}, nil
	case action == "reboot_ask":
		return bot.CallbackResult{
			Text: "🔁 <b>Перезагрузка роутера</b>\n\nТочно перезагрузить роутер? Связь пропадёт на 1–2 минуты.",
			Keyboard: &telegram.InlineKeyboard{
				InlineKeyboard: [][]telegram.InlineButton{
					{
						{Text: "✅ Да, перезагрузить", CallbackData: "system:reboot_yes"},
						{Text: "✖️ Отмена", CallbackData: "system:refresh"},
					},
				},
			},
		}, nil
	case action == "reboot_notify_off":
		if err := m.state.SetRebootNotify(false); err != nil {
			return bot.CallbackResult{}, err
		}
		return bot.CallbackResult{
			Text:     m.renderCard(ctx),
			Keyboard: m.mainKeyboard(),
			Toast:    "Уведомление о перезагрузке выключено",
		}, nil
	case action == "reboot_notify_on":
		if err := m.state.SetRebootNotify(true); err != nil {
			return bot.CallbackResult{}, err
		}
		return bot.CallbackResult{
			Text:     m.renderCard(ctx),
			Keyboard: m.mainKeyboard(),
			Toast:    "Уведомление о перезагрузке включено",
		}, nil
	case action == "logs":
		return bot.CallbackResult{
			Text:     m.renderLogs(),
			Keyboard: m.subKeyboard("system:logs"),
			Toast:    "Логи обновлены",
		}, nil
	case action == "upgradable":
		return bot.CallbackResult{
			Text:     m.renderUpgradable(ctx),
			Keyboard: m.subKeyboard("system:upgradable"),
			Toast:    "Список обновлён",
		}, nil
	case action == "temp_cfg":
		text, kb := m.renderTempConfig()
		return bot.CallbackResult{Text: text, Keyboard: kb}, nil
	case strings.HasPrefix(action, "tmax:"):
		delta, err := strconv.Atoi(strings.TrimPrefix(action, "tmax:"))
		if err != nil {
			return bot.CallbackResult{}, err
		}
		if _, _, err := m.state.AdjustTempMax(delta); err != nil {
			return bot.CallbackResult{}, err
		}
		text, kb := m.renderTempConfig()
		return bot.CallbackResult{Text: text, Keyboard: kb}, nil
	case strings.HasPrefix(action, "tclr:"):
		delta, err := strconv.Atoi(strings.TrimPrefix(action, "tclr:"))
		if err != nil {
			return bot.CallbackResult{}, err
		}
		if _, _, err := m.state.AdjustTempClear(delta); err != nil {
			return bot.CallbackResult{}, err
		}
		text, kb := m.renderTempConfig()
		return bot.CallbackResult{Text: text, Keyboard: kb}, nil
	case action == "alerts_toggle":
		next := !m.state.ResourceAlertsEnabled()
		if err := m.state.SetResourceAlerts(next); err != nil {
			return bot.CallbackResult{}, err
		}
		m.resetAlerts.Store(true)
		toast := "Алерты ресурсов выключены"
		if next {
			toast = "Алерты ресурсов включены"
		}
		return bot.CallbackResult{
			Text:     m.renderCard(ctx),
			Keyboard: m.mainKeyboard(),
			Toast:    toast,
		}, nil
	case action == "backup_ask":
		return bot.CallbackResult{
			Text: "💾 <b>Резервная копия настроек бота</b>\n\n" +
				"Будет сформирован архив <code>.tar.gz</code> с файлами <code>config.env</code> и <code>data/*.json</code> и отправлен в этот чат.\n\n" +
				"⚠️ <i>Внутри архива будет токен Telegram-бота — не пересылайте файл посторонним.</i>",
			Keyboard: &telegram.InlineKeyboard{
				InlineKeyboard: [][]telegram.InlineButton{
					{
						{Text: "✅ Отправить бэкап", CallbackData: "system:backup_yes"},
						{Text: "✖️ Отмена", CallbackData: "system:refresh"},
					},
				},
			},
		}, nil
	case action == "backup_yes":
		if m.docSender == nil {
			return bot.CallbackResult{}, fmt.Errorf("отправка файлов недоступна")
		}
		data, count, err := BuildBackupArchive(m.configPath, m.dataDir)
		if err != nil {
			return bot.CallbackResult{}, err
		}
		name := fmt.Sprintf("the-one-bot-backup-%s.tar.gz", time.Now().Local().Format("20060102-1504"))
		caption := fmt.Sprintf("💾 Резервная копия The One Bot (%d файл.)\n⚠️ Содержит <code>config.env</code> (секреты) — храните в приватном месте.", count)
		if err := m.docSender.SendDocument(ctx, name, data, caption); err != nil {
			return bot.CallbackResult{}, err
		}
		return bot.CallbackResult{
			Text:     m.renderCard(ctx),
			Keyboard: m.mainKeyboard(),
			Toast:    "Бэкап отправлен",
		}, nil
	case action == "reboot_yes":
		if err := m.ndmc.Reboot(ctx); err != nil {
			return bot.CallbackResult{}, err
		}
		return bot.CallbackResult{
			Text:     "🔁 Команда перезагрузки отправлена роутеру.",
			Keyboard: m.mainKeyboard(),
			Toast:    "Перезагрузка запущена",
		}, nil
	default:
		return bot.CallbackResult{Toast: "Неизвестное действие"}, nil
	}
}

func (m *Module) renderCard(ctx context.Context) string {
	ver := m.ndmc.ReadVersionInfo(ctx)
	stats := m.ndmc.ReadSystemStats(ctx)
	extra := ReadExtraInfo(ctx)
	now := time.Now().Local()

	var sb strings.Builder
	sb.WriteString("🖥 <b>Состояние роутера</b>\n\n")

	fmt.Fprintf(&sb, "📅 <b>Date:</b> <code>%s</code>\n", html.EscapeString(now.Format("Mon Jan 02 15:04:05 MST 2006")))
	if stats.UptimeSec > 0 {
		fmt.Fprintf(&sb, "⏱ <b>Uptime:</b> <code>%s</code>\n", html.EscapeString(formatDurationLong(int64(stats.UptimeSec))))
	}
	if ver.Model != "" || ver.HWID != "" {
		model := ver.Model
		if ver.HWID != "" {
			if model != "" {
				model += " (" + ver.HWID + ")"
			} else {
				model = ver.HWID
			}
		}
		fmt.Fprintf(&sb, "📡 <b>Router:</b> <code>%s</code>\n", html.EscapeString(model))
	}
	fmt.Fprintf(&sb, "🌐 <b>External IP:</b> <code>%s</code>\n", valueOrNA(extra.ExternalIP))
	fmt.Fprintf(&sb, "🏠 <b>Local IP:</b> <code>%s</code>\n", valueOrNA(extra.LocalIP))

	osLine := "Linux"
	if ver.Arch != "" {
		osLine += " " + ver.Arch
	}
	if ver.Firmware != "" {
		osLine = ver.Firmware + " • " + osLine
	}
	fmt.Fprintf(&sb, "💻 <b>OS:</b> <code>%s</code>\n", html.EscapeString(osLine))

	if extra.CPUModel != "" {
		fmt.Fprintf(&sb, "🧠 <b>CPU:</b> <code>%s</code>\n", html.EscapeString(extra.CPUModel))
	}
	if stats.HasCPULoad {
		fmt.Fprintf(&sb, "⚙️ <b>CPU Load:</b> <code>%d%%</code>\n", stats.CPULoad)
	}
	fmt.Fprintf(&sb, "🔥 <b>CPU Temp:</b> <code>%s</code>\n", valueOrNA(extra.CPUTemp))
	wifiTemp := m.ndmc.ListWiFiTemps(ctx)
	if wifiTemp == "" {
		wifiTemp = extra.WiFiTemp
	}
	fmt.Fprintf(&sb, "📶 <b>Wi-Fi Temp:</b> <code>%s</code>\n", valueOrNA(wifiTemp))
	fmt.Fprintf(&sb, "🔢 <b>Cores:</b> <code>%d</code>\n", stats.CPUCores)

	if total, used, free, ok := diskUsage(m.diskPath); ok && total > 0 {
		pct := int(used * 100 / total)
		fmt.Fprintf(&sb, "💾 <b>Disk (%s):</b> <code>%s / %s / %s (%d%%)</code>\n",
			html.EscapeString(m.diskPath),
			formatBytesShort(total), formatBytesShort(used), formatBytesShort(free), pct)
	}
	if stats.MemTotalKB > 0 {
		usedKB := stats.MemUsedKB()
		freeKB := stats.MemAvailKB
		if freeKB == 0 {
			freeKB = stats.MemFreeKB
		}
		fmt.Fprintf(&sb, "📊 <b>Memory:</b> <code>%s (total) / %s (used) / %s (free)</code>\n",
			formatKBShort(stats.MemTotalKB), formatKBShort(usedKB), formatKBShort(freeKB))
	}
	if extra.SwapTotalKB > 0 {
		usedSwap := uint64(0)
		if extra.SwapFreeKB <= extra.SwapTotalKB {
			usedSwap = extra.SwapTotalKB - extra.SwapFreeKB
		}
		fmt.Fprintf(&sb, "📉 <b>Swap:</b> <code>%s (total) / %s (used) / %s (free)</code>\n",
			formatKBShort(extra.SwapTotalKB), formatKBShort(usedSwap), formatKBShort(extra.SwapFreeKB))
	}
	if stats.LoadAvg1 != "" {
		fmt.Fprintf(&sb, "📈 <b>Load Avg:</b> <code>%s (1m) / %s (5m) / %s (15m)</code>\n",
			html.EscapeString(stats.LoadAvg1),
			html.EscapeString(stats.LoadAvg5),
			html.EscapeString(stats.LoadAvg15))
	}
	if extra.ProcessCount > 0 {
		fmt.Fprintf(&sb, "⚙️ <b>Processes:</b> <code>%d</code>\n", extra.ProcessCount)
	}
	fmt.Fprintf(&sb, "🔒 <b>SSH Conn:</b> <code>%d</code>\n", extra.SSHConns)
	if stats.UptimeSec > 0 {
		lastBoot := now.Add(-time.Duration(stats.UptimeSec) * time.Second)
		fmt.Fprintf(&sb, "🔄 <b>Last Boot:</b> <code>%s</code>\n", lastBoot.Format("2006-01-02 15:04:05"))
	}
	if extra.InstalledPkgs > 0 {
		fmt.Fprintf(&sb, "📦 <b>Installed:</b> <code>%d</code>\n", extra.InstalledPkgs)
	}
	if extra.HasUpgradable {
		fmt.Fprintf(&sb, "⬆️ <b>Upgradable:</b> <code>%d</code>\n", extra.UpgradablePkgs)
	}
	if extra.Distro != "" {
		fmt.Fprintf(&sb, "🗂 <b>Distro:</b> <code>%s</code>\n", html.EscapeString(extra.Distro))
	}
	if m.routeInfo != nil {
		if label := m.routeInfo(); label != "" {
			fmt.Fprintf(&sb, "🛰 <b>Telegram:</b> <code>%s</code>\n", html.EscapeString(label))
		}
	}
	if m.state.RebootNotifyEnabled() {
		sb.WriteString("🔔 <b>Ребут-алерты:</b> Вкл\n")
	} else {
		sb.WriteString("🔕 <b>Ребут-алерты:</b> Выкл\n")
	}
	if m.state.ResourceAlertsEnabled() {
		ac := m.state.AlertConfig()
		fmt.Fprintf(&sb, "🚨 <b>Алерты ресурсов:</b> Вкл (≥%.0f°C / сброс ≤%.0f°C, &lt;%.0f%% RAM / &lt;%.0f%% диск)\n",
			ac.TempMaxC, ac.TempClearC, ac.RAMFreeMinPct, ac.DiskFreeMinPct)
	} else {
		sb.WriteString("🚨 <b>Алерты ресурсов:</b> Выкл\n")
	}

	if len(extra.Services) > 0 {
		sb.WriteString("\n<b>Running services:</b>\n<pre>")
		for _, s := range extra.Services {
			icon := "🔴"
			verStr := "N/A"
			ramStr := "N/A"
			if s.Running {
				icon = "🟢"
				ramStr = formatRSSMB(s.RSSKB)
			}
			if s.Version != "" {
				verStr = s.Version
			}
			line := fmt.Sprintf("%s %-13s %-9s %6s\n", icon, s.Name, verStr, ramStr)
			sb.WriteString(html.EscapeString(line))
		}
		sb.WriteString("</pre>")
	}

	return sb.String()
}

func valueOrNA(s string) string {
	if strings.TrimSpace(s) == "" {
		return "N/A"
	}
	return html.EscapeString(s)
}

func formatDurationLong(sec int64) string {
	if sec < 0 {
		sec = 0
	}
	days := sec / 86400
	hours := (sec % 86400) / 3600
	mins := (sec % 3600) / 60
	var parts []string
	if days > 0 {
		parts = append(parts, fmt.Sprintf("%d дн.", days))
	}
	if hours > 0 || days > 0 {
		parts = append(parts, fmt.Sprintf("%d ч.", hours))
	}
	parts = append(parts, fmt.Sprintf("%d мин.", mins))
	return strings.Join(parts, " ")
}

func (m *Module) renderLogs() string {
	path := m.logPath
	if path == "" {
		path = "/opt/var/log/the-one-bot.log"
	}
	tail, err := logutil.TailLines(path, 30, 3400)
	if err != nil {
		return fmt.Sprintf("📄 <b>Логи бота</b>\n\n⚠️ Не удалось прочитать <code>%s</code>:\n<code>%s</code>",
			html.EscapeString(path), html.EscapeString(err.Error()))
	}
	if m.redact != nil {
		tail = m.redact(tail)
	}
	if strings.TrimSpace(tail) == "" {
		return "📄 <b>Логи бота</b>\n\n<i>Файл пуст</i>"
	}
	return fmt.Sprintf("📄 <b>Логи бота</b> (последние 30 строк)\n<pre>%s</pre>", html.EscapeString(tail))
}

func (m *Module) renderUpgradable(ctx context.Context) string {
	list, err := ReadUpgradableList(ctx)
	if err != nil {
		return fmt.Sprintf("⬆️ <b>Обновляемые пакеты opkg</b>\n\n⚠️ Не удалось получить список: <code>%s</code>",
			html.EscapeString(err.Error()))
	}
	if len(list) == 0 {
		return "⬆️ <b>Обновляемые пакеты opkg</b>\n\n✅ Все пакеты актуальны.\n\n<i>Примечание: список сверяется с локальным кэшем opkg.</i>"
	}
	const maxShow = 40
	lines := list
	suffix := ""
	if len(lines) > maxShow {
		suffix = fmt.Sprintf("\n…и ещё %d", len(lines)-maxShow)
		lines = lines[:maxShow]
	}
	return fmt.Sprintf("⬆️ <b>Обновляемые пакеты opkg (%d)</b>\n<pre>%s%s</pre>",
		len(list), html.EscapeString(strings.Join(lines, "\n")), html.EscapeString(suffix))
}

func (m *Module) subKeyboard(refreshCallback string) *telegram.InlineKeyboard {
	return &telegram.InlineKeyboard{
		InlineKeyboard: [][]telegram.InlineButton{
			{
				{Text: "🔄 Обновить", CallbackData: refreshCallback},
				{Text: "⬅️ К системе", CallbackData: "system:refresh"},
			},
		},
	}
}

func (m *Module) renderTempConfig() (string, *telegram.InlineKeyboard) {
	ac := m.state.AlertConfig()
	text := fmt.Sprintf(
		"🌡 <b>Пороги температуры</b>\n\n"+
			"Критическая (алерт): <code>≥ %.0f°C</code>\n"+
			"Сброс (норма): <code>≤ %.0f°C</code>\n\n"+
			"<i>Применяется к CPU и Wi-Fi. Изменения вступают в силу сразу, без перезапуска бота.</i>",
		ac.TempMaxC, ac.TempClearC,
	)
	kb := &telegram.InlineKeyboard{
		InlineKeyboard: [][]telegram.InlineButton{
			{
				{Text: "−5°", CallbackData: "system:tmax:-5"},
				{Text: fmt.Sprintf("Алерт: %.0f°C", ac.TempMaxC), CallbackData: "system:temp_cfg"},
				{Text: "+5°", CallbackData: "system:tmax:5"},
			},
			{
				{Text: "−1° алерт", CallbackData: "system:tmax:-1"},
				{Text: "+1° алерт", CallbackData: "system:tmax:1"},
			},
			{
				{Text: "−5°", CallbackData: "system:tclr:-5"},
				{Text: fmt.Sprintf("Сброс: %.0f°C", ac.TempClearC), CallbackData: "system:temp_cfg"},
				{Text: "+5°", CallbackData: "system:tclr:5"},
			},
			{
				{Text: "−1° сброс", CallbackData: "system:tclr:-1"},
				{Text: "+1° сброс", CallbackData: "system:tclr:1"},
			},
			{
				{Text: "⬅️ К системе", CallbackData: "system:refresh"},
			},
		},
	}
	return text, kb
}

func (m *Module) mainKeyboard() *telegram.InlineKeyboard {
	notifyBtn := telegram.InlineButton{Text: "🔕 Ребут-алерты", CallbackData: "system:reboot_notify_off"}
	if !m.state.RebootNotifyEnabled() {
		notifyBtn = telegram.InlineButton{Text: "🔔 Ребут-алерты", CallbackData: "system:reboot_notify_on"}
	}
	alertBtn := telegram.InlineButton{Text: "🔕 Ресурс-алерты", CallbackData: "system:alerts_toggle"}
	if !m.state.ResourceAlertsEnabled() {
		alertBtn = telegram.InlineButton{Text: "🚨 Ресурс-алерты", CallbackData: "system:alerts_toggle"}
	}
	return &telegram.InlineKeyboard{
		InlineKeyboard: [][]telegram.InlineButton{
			{
				{Text: "🔄 Обновить", CallbackData: "system:refresh"},
				{Text: "🔁 Перезагрузить", CallbackData: "system:reboot_ask"},
			},
			{
				{Text: "📄 Логи", CallbackData: "system:logs"},
				{Text: "⬆️ Пакеты opkg", CallbackData: "system:upgradable"},
			},
			{notifyBtn, alertBtn},
			{
				{Text: "🌡 Пороги темп.", CallbackData: "system:temp_cfg"},
				{Text: "💾 Бэкап настроек", CallbackData: "system:backup_ask"},
			},
			{
				{Text: "⬅️ Главное меню", CallbackData: "menu:home"},
			},
		},
	}
}

func formatDuration(sec int64) string {
	if sec < 0 {
		sec = 0
	}
	days := sec / 86400
	hours := (sec % 86400) / 3600
	mins := (sec % 3600) / 60
	if days > 0 {
		return fmt.Sprintf("%dд %dч %dм", days, hours, mins)
	}
	if hours > 0 {
		return fmt.Sprintf("%dч %dм", hours, mins)
	}
	return fmt.Sprintf("%dм", mins)
}
