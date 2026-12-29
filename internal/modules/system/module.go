package system

import (
	"context"
	"fmt"
	"html"
	"log"
	"strings"
	"time"

	"github.com/vldslvshvchk/The-One-Bot/internal/bot"
	"github.com/vldslvshvchk/The-One-Bot/internal/ndmc"
	"github.com/vldslvshvchk/The-One-Bot/internal/telegram"
)

// Module implements the /sys monitoring and reboot module.
type Module struct {
	ndmc      *ndmc.Client
	diskPath  string
	state     *State
	routeInfo func() string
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
	switch action {
	case "refresh":
		return bot.CallbackResult{
			Text:     m.renderCard(ctx),
			Keyboard: m.mainKeyboard(),
			Toast:    "Обновлено",
		}, nil
	case "reboot_ask":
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
	case "reboot_notify_off":
		if err := m.state.SetRebootNotify(false); err != nil {
			return bot.CallbackResult{}, err
		}
		return bot.CallbackResult{
			Text:     m.renderCard(ctx),
			Keyboard: m.mainKeyboard(),
			Toast:    "Уведомление о перезагрузке выключено",
		}, nil
	case "reboot_notify_on":
		if err := m.state.SetRebootNotify(true); err != nil {
			return bot.CallbackResult{}, err
		}
		return bot.CallbackResult{
			Text:     m.renderCard(ctx),
			Keyboard: m.mainKeyboard(),
			Toast:    "Уведомление о перезагрузке включено",
		}, nil
	case "reboot_yes":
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

	var sb strings.Builder
	sb.WriteString("🖥 <b>Система</b>\n\n")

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

	var meta []string
	if ver.Hostname != "" {
		meta = append(meta, html.EscapeString(ver.Hostname))
	}
	if ver.Arch != "" {
		meta = append(meta, html.EscapeString(ver.Arch))
	}
	if len(meta) > 0 {
		sb.WriteString("<i>" + strings.Join(meta, " • ") + "</i>\n")
	}
	if ver.Firmware != "" {
		fmt.Fprintf(&sb, "KeeneticOS: <code>%s</code>\n", html.EscapeString(ver.Firmware))
	}

	sb.WriteString("\n")
	if stats.UptimeSec > 0 {
		fmt.Fprintf(&sb, "⏱ Аптайм: <b>%s</b>\n", formatDuration(int64(stats.UptimeSec)))
	}
	if stats.HasCPULoad {
		fmt.Fprintf(&sb, "⚙️ CPU: <b>%d%%</b> %s\n", stats.CPULoad, bar(stats.CPULoad))
	}
	if stats.LoadAvg1 != "" {
		fmt.Fprintf(&sb, "📈 Load avg: <code>%s %s %s</code> (%d ядер)\n",
			html.EscapeString(stats.LoadAvg1),
			html.EscapeString(stats.LoadAvg5),
			html.EscapeString(stats.LoadAvg15),
			stats.CPUCores)
	}
	if stats.MemTotalKB > 0 {
		usedKB := stats.MemUsedKB()
		pct := int(usedKB * 100 / stats.MemTotalKB)
		fmt.Fprintf(&sb, "🧠 RAM: <b>%.1f / %.1f МБ</b> (%d%%) %s\n",
			float64(usedKB)/1024, float64(stats.MemTotalKB)/1024, pct, bar(pct))
	}
	if used, total, ok := diskUsage(m.diskPath); ok && total > 0 {
		pct := int(used * 100 / total)
		fmt.Fprintf(&sb, "💾 %s: <b>%s / %s</b> (%d%%) %s\n",
			html.EscapeString(m.diskPath), formatBytes(used), formatBytes(total), pct, bar(pct))
	}
	if m.routeInfo != nil {
		if label := m.routeInfo(); label != "" {
			fmt.Fprintf(&sb, "🌐 Telegram: <code>%s</code>\n", html.EscapeString(label))
		}
	}
	if m.state.RebootNotifyEnabled() {
		sb.WriteString("Уведомление о перезагрузке: 🔔 Вкл\n")
	} else {
		sb.WriteString("Уведомление о перезагрузке: 🔕 Выкл\n")
	}

	fmt.Fprintf(&sb, "\n<i>Обновлено: %s</i>", time.Now().Format("15:04:05"))
	return sb.String()
}

func (m *Module) mainKeyboard() *telegram.InlineKeyboard {
	notifyBtn := telegram.InlineButton{Text: "🔕 Выкл уведомление о ребуте", CallbackData: "system:reboot_notify_off"}
	if !m.state.RebootNotifyEnabled() {
		notifyBtn = telegram.InlineButton{Text: "🔔 Вкл уведомление о ребуте", CallbackData: "system:reboot_notify_on"}
	}
	return &telegram.InlineKeyboard{
		InlineKeyboard: [][]telegram.InlineButton{
			{
				{Text: "🔄 Обновить", CallbackData: "system:refresh"},
				{Text: "🔁 Перезагрузить", CallbackData: "system:reboot_ask"},
			},
			{notifyBtn},
			{
				{Text: "⬅️ Главное меню", CallbackData: "menu:home"},
			},
		},
	}
}

func bar(pct int) string {
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	const width = 8
	filled := (pct*width + 50) / 100
	return strings.Repeat("▓", filled) + strings.Repeat("░", width-filled)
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

func formatBytes(b uint64) string {
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
	)
	switch {
	case b >= gb:
		return fmt.Sprintf("%.2f ГБ", float64(b)/float64(gb))
	case b >= mb:
		return fmt.Sprintf("%.1f МБ", float64(b)/float64(mb))
	case b >= kb:
		return fmt.Sprintf("%.0f КБ", float64(b)/float64(kb))
	default:
		return fmt.Sprintf("%d Б", b)
	}
}
