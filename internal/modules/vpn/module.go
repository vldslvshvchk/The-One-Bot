package vpn

import (
	"context"
	"fmt"
	"html"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/vldslvshvchk/The-One-Bot/internal/bot"
	"github.com/vldslvshvchk/The-One-Bot/internal/ndmc"
	"github.com/vldslvshvchk/The-One-Bot/internal/sysutil"
	"github.com/vldslvshvchk/The-One-Bot/internal/telegram"
)

// Config configures the VPN interface monitor/control module.
type Config struct {
	DataDir      string
	PollInterval time.Duration
	Debounce     time.Duration
}

// Module implements /vpn status, connect/disconnect/reconnect, and state notifications.
type Module struct {
	ndmc  *ndmc.Client
	store *Store
	cfg   Config

	mu      sync.Mutex
	lastUp  map[string]bool      // interface ID -> last confirmed up state
	pending map[string]pendingSt // interface ID -> pending transition (debounce)
}

type pendingSt struct {
	targetUp bool
	since    time.Time
}

// New initializes the VPN module.
func New(client *ndmc.Client, cfg Config) (*Module, error) {
	if cfg.PollInterval < 10*time.Second {
		cfg.PollInterval = 15 * time.Second
	}
	if cfg.Debounce < 0 {
		cfg.Debounce = 0
	}
	store, err := NewStore(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	return &Module{
		ndmc:    client,
		store:   store,
		cfg:     cfg,
		lastUp:  make(map[string]bool),
		pending: make(map[string]pendingSt),
	}, nil
}

func (m *Module) Name() string  { return "vpn" }
func (m *Module) Title() string { return "🛡 VPN" }
func (m *Module) Commands() []bot.Command {
	return []bot.Command{
		{Name: "vpn", Description: "VPN-интерфейсы: статус, уведомления и управление"},
	}
}

// Start runs the background watcher for selected VPN interfaces.
func (m *Module) Start(ctx context.Context, notifier bot.Notifier) {
	go func() {
		// Seed state silently on startup.
		if err := m.syncOnce(ctx, false, notifier); err != nil {
			log.Printf("vpn initial sync failed: %v", err)
		}

		ticker := time.NewTicker(m.cfg.PollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := m.syncOnce(ctx, true, notifier); err != nil {
					log.Printf("vpn sync failed: %v", err)
				}
			}
		}
	}()
}

func (m *Module) syncOnce(ctx context.Context, notify bool, notifier bot.Notifier) error {
	ifaces, err := m.ndmc.ListVPNInterfaces(ctx)
	if err != nil {
		return err
	}
	watched := m.store.WatchedSnapshot()
	now := time.Now()

	type transition struct {
		iface ndmc.Interface
		up    bool
	}
	var alerts []transition

	m.mu.Lock()
	present := make(map[string]bool, len(ifaces))
	for _, iface := range ifaces {
		present[iface.ID] = true
		curUp := iface.IsUp()
		prevUp, seen := m.lastUp[iface.ID]
		if !seen {
			m.lastUp[iface.ID] = curUp
			delete(m.pending, iface.ID)
			continue
		}
		if curUp == prevUp {
			delete(m.pending, iface.ID)
			continue
		}

		p, waiting := m.pending[iface.ID]
		if !waiting || p.targetUp != curUp {
			m.pending[iface.ID] = pendingSt{targetUp: curUp, since: now}
			if m.cfg.Debounce > 0 {
				continue
			}
		} else if now.Sub(p.since) < m.cfg.Debounce {
			continue
		}

		delete(m.pending, iface.ID)
		m.lastUp[iface.ID] = curUp
		if notify && watched[iface.ID] {
			alerts = append(alerts, transition{iface: iface, up: curUp})
		}
	}
	// Prune dynamic tunnels that disappeared from `show interface`.
	for id := range m.lastUp {
		if !present[id] {
			delete(m.lastUp, id)
			delete(m.pending, id)
		}
	}
	m.mu.Unlock()

	if notifier != nil {
		for _, a := range alerts {
			text := formatAlert(a.iface, a.up, now)
			var row []telegram.InlineButton
			row = append(row, telegram.InlineButton{
				Text:         "🔍 Карточка",
				CallbackData: "vpn:dev:" + a.iface.ID,
			})
			if !a.up {
				row = append(row, telegram.InlineButton{
					Text:         "🔄 Переподключить",
					CallbackData: "vpn:reconn:" + a.iface.ID,
				})
			}
			kb := &telegram.InlineKeyboard{InlineKeyboard: [][]telegram.InlineButton{row}}
			if err := notifier.Send(ctx, text, kb); err != nil {
				log.Printf("vpn notify failed for %s: %v", a.iface.ID, err)
			}
		}
	}
	return nil
}

func (m *Module) HandleCommand(ctx context.Context, _, _ string) (string, *telegram.InlineKeyboard, error) {
	text, kb := m.renderList(ctx)
	return text, kb, nil
}

// IsAsyncCallback marks VPN toggle/reconnect operations to run off the polling goroutine.
func (m *Module) IsAsyncCallback(action string) bool {
	return strings.HasPrefix(action, "up:") ||
		strings.HasPrefix(action, "down:") ||
		strings.HasPrefix(action, "reconn:")
}

func sleepCtx(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}

func (m *Module) HandleCallback(ctx context.Context, action string) (bot.CallbackResult, error) {
	switch {
	case action == "list":
		text, kb := m.renderList(ctx)
		return bot.CallbackResult{Text: text, Keyboard: kb, Toast: "Обновлено"}, nil

	case strings.HasPrefix(action, "dev:"):
		id := strings.TrimPrefix(action, "dev:")
		if !ndmc.ValidInterfaceID(id) {
			return bot.CallbackResult{}, fmt.Errorf("некорректный интерфейс")
		}
		text, kb := m.renderDevice(ctx, id)
		return bot.CallbackResult{Text: text, Keyboard: kb}, nil

	case strings.HasPrefix(action, "watch:"):
		id := strings.TrimPrefix(action, "watch:")
		if !ndmc.ValidInterfaceID(id) {
			return bot.CallbackResult{}, fmt.Errorf("некорректный интерфейс")
		}
		if err := m.store.SetWatched(id, true); err != nil {
			return bot.CallbackResult{}, err
		}
		text, kb := m.renderDevice(ctx, id)
		return bot.CallbackResult{Text: text, Keyboard: kb, Toast: "Уведомления включены"}, nil

	case strings.HasPrefix(action, "unwatch:"):
		id := strings.TrimPrefix(action, "unwatch:")
		if !ndmc.ValidInterfaceID(id) {
			return bot.CallbackResult{}, fmt.Errorf("некорректный интерфейс")
		}
		if err := m.store.SetWatched(id, false); err != nil {
			return bot.CallbackResult{}, err
		}
		text, kb := m.renderDevice(ctx, id)
		return bot.CallbackResult{Text: text, Keyboard: kb, Toast: "Уведомления выключены"}, nil

	case strings.HasPrefix(action, "up:"):
		id := strings.TrimPrefix(action, "up:")
		if err := m.ndmc.SetInterfaceState(ctx, id, true); err != nil {
			return bot.CallbackResult{}, err
		}
		sleepCtx(ctx, 1*time.Second)
		text, kb := m.renderDevice(ctx, id)
		return bot.CallbackResult{Text: text, Keyboard: kb, Toast: "Команда включения отправлена"}, nil

	case strings.HasPrefix(action, "down:"):
		id := strings.TrimPrefix(action, "down:")
		if err := m.ndmc.SetInterfaceState(ctx, id, false); err != nil {
			return bot.CallbackResult{}, err
		}
		sleepCtx(ctx, 1*time.Second)
		text, kb := m.renderDevice(ctx, id)
		return bot.CallbackResult{Text: text, Keyboard: kb, Toast: "Интерфейс выключен"}, nil

	case strings.HasPrefix(action, "reconn:"):
		id := strings.TrimPrefix(action, "reconn:")
		if err := m.ndmc.ReconnectInterface(id); err != nil {
			return bot.CallbackResult{}, err
		}
		sleepCtx(ctx, 1*time.Second)
		text, kb := m.renderDevice(ctx, id)
		return bot.CallbackResult{Text: text, Keyboard: kb, Toast: "Переподключено"}, nil

	default:
		return bot.CallbackResult{Toast: "Неизвестное действие"}, nil
	}
}

func (m *Module) renderList(ctx context.Context) (string, *telegram.InlineKeyboard) {
	ifaces, err := m.ndmc.ListVPNInterfaces(ctx)
	if err != nil {
		return fmt.Sprintf("🛡 <b>VPN-интерфейсы</b>\n\n⚠️ Ошибка чтения: <code>%s</code>",
				html.EscapeString(err.Error())),
			&telegram.InlineKeyboard{
				InlineKeyboard: [][]telegram.InlineButton{
					{{Text: "🔄 Повторить", CallbackData: "vpn:list"}},
					{{Text: "⬅️ Главное меню", CallbackData: "menu:home"}},
				},
			}
	}

	watched := m.store.WatchedSnapshot()
	var sb strings.Builder
	sb.WriteString("🛡 <b>VPN-интерфейсы</b>\n\n")

	var rows [][]telegram.InlineButton
	if len(ifaces) == 0 {
		sb.WriteString("<i>VPN-интерфейсы не найдены</i>")
	} else {
		upCount := 0
		for _, iface := range ifaces {
			icon := "🔴"
			if iface.IsUp() {
				icon = "🟢"
				upCount++
			}
			bell := ""
			if watched[iface.ID] {
				bell = " 🔔"
			}
			name := iface.DisplayName()
			if name != iface.ID {
				fmt.Fprintf(&sb, "%s <b>%s</b> (<code>%s</code>)%s\n", icon, html.EscapeString(name), html.EscapeString(iface.ID), bell)
			} else {
				fmt.Fprintf(&sb, "%s <b>%s</b>%s\n", icon, html.EscapeString(iface.ID), bell)
			}
			if iface.Address != "" {
				fmt.Fprintf(&sb, "    IP: <code>%s</code>\n", html.EscapeString(iface.Address))
			}

			btnLabel := icon + " " + truncate(name, 24) + bell
			rows = append(rows, []telegram.InlineButton{
				{Text: btnLabel, CallbackData: "vpn:dev:" + iface.ID},
			})
		}
		fmt.Fprintf(&sb, "\nАктивно: <b>%d / %d</b>", upCount, len(ifaces))
	}

	rows = append(rows, []telegram.InlineButton{
		{Text: "🔄 Обновить", CallbackData: "vpn:list"},
		{Text: "⬅️ Меню", CallbackData: "menu:home"},
	})
	return sb.String(), &telegram.InlineKeyboard{InlineKeyboard: rows}
}

func (m *Module) renderDevice(ctx context.Context, id string) (string, *telegram.InlineKeyboard) {
	ifaces, err := m.ndmc.ListVPNInterfaces(ctx)
	if err != nil {
		return fmt.Sprintf("🛡 <b>%s</b>\n\n⚠️ Ошибка: <code>%s</code>",
				html.EscapeString(id), html.EscapeString(err.Error())),
			&telegram.InlineKeyboard{
				InlineKeyboard: [][]telegram.InlineButton{
					{{Text: "🔄 Повторить", CallbackData: "vpn:dev:" + id}},
					{{Text: "⬅️ К списку", CallbackData: "vpn:list"}},
				},
			}
	}

	var found *ndmc.Interface
	for i := range ifaces {
		if ifaces[i].ID == id {
			found = &ifaces[i]
			break
		}
	}
	if found == nil {
		return fmt.Sprintf("Интерфейс <code>%s</code> не найден.", html.EscapeString(id)),
			&telegram.InlineKeyboard{
				InlineKeyboard: [][]telegram.InlineButton{
					{{Text: "⬅️ К списку", CallbackData: "vpn:list"}},
				},
			}
	}

	status := "🔴 Отключён"
	if found.IsUp() {
		status = "🟢 Подключён"
	}
	watched := m.store.IsWatched(id)

	var sb strings.Builder
	fmt.Fprintf(&sb, "🛡 <b>%s</b>\n%s\n\n", html.EscapeString(found.DisplayName()), status)
	fmt.Fprintf(&sb, "ID: <code>%s</code>\n", html.EscapeString(found.ID))
	if found.Type != "" {
		fmt.Fprintf(&sb, "Тип: <code>%s</code>\n", html.EscapeString(found.Type))
	}
	if found.SystemName != "" {
		fmt.Fprintf(&sb, "Системное имя: <code>%s</code>\n", html.EscapeString(found.SystemName))
	}
	if found.Address != "" {
		fmt.Fprintf(&sb, "IP: <code>%s</code>\n", html.EscapeString(found.Address))
	}
	if found.State != "" {
		fmt.Fprintf(&sb, "Состояние: <code>%s</code>\n", html.EscapeString(found.State))
	}
	if found.Link != "" {
		fmt.Fprintf(&sb, "Линк: <code>%s</code>\n", html.EscapeString(found.Link))
	}
	if found.Uptime > 0 {
		fmt.Fprintf(&sb, "Аптайм: %s\n", formatUptime(found.Uptime))
	}
	if watched {
		sb.WriteString("Уведомления: 🔔 Вкл")
	} else {
		sb.WriteString("Уведомления: 🔕 Выкл")
	}

	var toggleRow []telegram.InlineButton
	if found.State == "down" {
		toggleRow = append(toggleRow, telegram.InlineButton{Text: "🟢 Включить", CallbackData: "vpn:up:" + id})
	} else {
		toggleRow = append(toggleRow, telegram.InlineButton{Text: "🔴 Выключить", CallbackData: "vpn:down:" + id})
	}
	toggleRow = append(toggleRow, telegram.InlineButton{Text: "🔄 Переподключить", CallbackData: "vpn:reconn:" + id})

	notifyBtn := telegram.InlineButton{Text: "🔔 Вкл уведомления", CallbackData: "vpn:watch:" + id}
	if watched {
		notifyBtn = telegram.InlineButton{Text: "🔕 Выкл уведомления", CallbackData: "vpn:unwatch:" + id}
	}

	kb := &telegram.InlineKeyboard{
		InlineKeyboard: [][]telegram.InlineButton{
			toggleRow,
			{notifyBtn},
			{
				{Text: "🔄 Обновить", CallbackData: "vpn:dev:" + id},
				{Text: "⬅️ К списку", CallbackData: "vpn:list"},
			},
		},
	}
	return sb.String(), kb
}

func formatAlert(iface ndmc.Interface, up bool, ts time.Time) string {
	title := "🔴 <b>VPN отключился</b>"
	if up {
		title = "🟢 <b>VPN подключился</b>"
	}
	var sb strings.Builder
	sb.WriteString(title + "\n\n")
	fmt.Fprintf(&sb, "Интерфейс: <b>%s</b> (<code>%s</code>)\n",
		html.EscapeString(iface.DisplayName()), html.EscapeString(iface.ID))
	if up && iface.Address != "" {
		fmt.Fprintf(&sb, "IP: <code>%s</code>\n", html.EscapeString(iface.Address))
	}
	fmt.Fprintf(&sb, "Время: %s", ts.Local().Format("15:04:05"))
	return sb.String()
}

func truncate(s string, maxRunes int) string {
	return sysutil.TruncateRunes(s, maxRunes)
}

func formatUptime(sec int64) string {
	d := sec / 86400
	h := (sec % 86400) / 3600
	m := (sec % 3600) / 60
	if d > 0 {
		return fmt.Sprintf("%dд %dч %dм", d, h, m)
	}
	if h > 0 {
		return fmt.Sprintf("%dч %dм", h, m)
	}
	return fmt.Sprintf("%dм", m)
}
