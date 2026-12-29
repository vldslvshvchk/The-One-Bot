package netwatch

import (
	"context"
	"fmt"
	"html"
	"log"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vldslvshvchk/The-One-Bot/internal/bot"
	"github.com/vldslvshvchk/The-One-Bot/internal/ndmc"
	"github.com/vldslvshvchk/The-One-Bot/internal/sysutil"
	"github.com/vldslvshvchk/The-One-Bot/internal/telegram"
)

const (
	pageSize         = 8
	pendingRenameTTL = 5 * time.Minute
)

// Config holds runtime parameters for Net Watch.
type Config struct {
	DataDir         string
	PollInterval    time.Duration
	OfflineDebounce time.Duration
	Notify          bool
	HistoryLimit    int
}

// Module implements /net client monitoring, history, and notifications.
type Module struct {
	ndmc            *ndmc.Client
	store           *Store
	cfg             Config
	mu              sync.Mutex
	pendingRename   string
	pendingRenameAt time.Time
}

// New initializes a Net Watch module.
func New(client *ndmc.Client, cfg Config) (*Module, error) {
	if cfg.PollInterval < 10*time.Second {
		cfg.PollInterval = 10 * time.Second
	}
	if cfg.OfflineDebounce < 0 {
		cfg.OfflineDebounce = 0
	}
	store, err := NewStore(cfg.DataDir, cfg.HistoryLimit)
	if err != nil {
		return nil, err
	}
	return &Module{
		ndmc:  client,
		store: store,
		cfg:   cfg,
	}, nil
}

func (m *Module) Name() string  { return "netwatch" }
func (m *Module) Title() string { return "📡 Клиенты сети" }
func (m *Module) Commands() []bot.Command {
	return []bot.Command{
		{Name: "net", Description: "Клиенты сети, история и уведомления"},
	}
}

// Start runs the background polling loop that records transitions and sends notifications.
func (m *Module) Start(ctx context.Context, notifier bot.Notifier) {
	go func() {
		// Seed initial state silently so startup doesn't flood the chat.
		if _, err := m.syncOnce(ctx, false, notifier); err != nil {
			log.Printf("netwatch initial sync failed: %v", err)
		}

		ticker := time.NewTicker(m.cfg.PollInterval)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if _, err := m.syncOnce(ctx, m.cfg.Notify, notifier); err != nil {
					log.Printf("netwatch sync failed: %v", err)
				}
			}
		}
	}()
}

func (m *Module) syncOnce(ctx context.Context, notify bool, notifier bot.Notifier) ([]Event, error) {
	hosts, err := m.ndmc.ListHosts(ctx)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	var events []Event
	var notifyEvents []Event

	quietCfg := m.store.GetQuietHours()
	quietActive := quietCfg.Active(now)

	m.store.mu.Lock()
	dirty := false

	// Track active hosts.
	activeMACs := make(map[string]bool)
	for mac, h := range hosts {
		if !h.Active {
			continue
		}
		activeMACs[mac] = true
		delete(m.store.pending, mac)

		rec, exists := m.store.state.Devices[mac]
		if !exists {
			rec = DeviceRecord{
				MAC:       mac,
				Name:      h.DisplayName(),
				IP:        h.IP,
				Vendor:    h.Vendor,
				Interface: h.Interface,
				Online:    true,
				FirstSeen: now,
				LastSeen:  now,
			}
			m.store.state.Devices[mac] = rec
			dirty = true

			ev := Event{
				Time:  now,
				MAC:   mac,
				Name:  rec.EffectiveName(),
				IP:    rec.IP,
				Type:  "connect",
				IsNew: true,
			}
			if notify {
				m.store.addEventLocked(ev)
				events = append(events, ev)
				if !rec.Muted && !quietActive {
					notifyEvents = append(notifyEvents, ev)
				}
			}
			continue
		}

		wasOnline := rec.Online
		name := h.DisplayName()
		changed := !wasOnline || rec.Name != name ||
			(h.IP != "" && rec.IP != h.IP) ||
			(h.Vendor != "" && rec.Vendor != h.Vendor) ||
			(h.Interface != "" && rec.Interface != h.Interface)
		if !changed && now.Sub(rec.LastSeen) < 5*time.Minute {
			continue
		}
		dirty = true
		rec.Name = name
		if h.IP != "" {
			rec.IP = h.IP
		}
		if h.Vendor != "" {
			rec.Vendor = h.Vendor
		}
		if h.Interface != "" {
			rec.Interface = h.Interface
		}
		rec.Online = true
		rec.LastSeen = now
		m.store.state.Devices[mac] = rec

		if !wasOnline && notify {
			ev := Event{
				Time: now,
				MAC:  mac,
				Name: rec.EffectiveName(),
				IP:   rec.IP,
				Type: "connect",
			}
			m.store.addEventLocked(ev)
			events = append(events, ev)
			if !rec.Muted && !quietActive {
				notifyEvents = append(notifyEvents, ev)
			}
		}
	}

	// Detect disconnections with debounce.
	for mac, rec := range m.store.state.Devices {
		if !rec.Online || activeMACs[mac] {
			continue
		}
		absentSince, waiting := m.store.pending[mac]
		if !waiting {
			m.store.pending[mac] = now
			continue
		}
		if now.Sub(absentSince) < m.cfg.OfflineDebounce {
			continue
		}
		delete(m.store.pending, mac)
		rec.Online = false
		m.store.state.Devices[mac] = rec
		dirty = true

		if notify {
			ev := Event{
				Time: now,
				MAC:  mac,
				Name: rec.EffectiveName(),
				IP:   rec.IP,
				Type: "disconnect",
			}
			m.store.addEventLocked(ev)
			events = append(events, ev)
			if !rec.Muted && !quietActive {
				notifyEvents = append(notifyEvents, ev)
			}
		}
	}

	if m.store.pruneOldDevicesLocked(now) {
		dirty = true
	}
	if dirty {
		if err := m.store.saveLocked(); err != nil {
			log.Printf("netwatch save failed: %v", err)
		}
	}
	m.store.mu.Unlock()

	if notify && notifier != nil {
		for _, ev := range notifyEvents {
			text := formatEvent(ev)
			kb := &telegram.InlineKeyboard{
				InlineKeyboard: [][]telegram.InlineButton{
					{
						{Text: "🔍 Карточка", CallbackData: "netwatch:dev:" + ev.MAC},
						{Text: "🔕 Заглушить", CallbackData: "netwatch:mute:" + ev.MAC},
					},
				},
			}
			if err := notifier.Send(ctx, text, kb); err != nil {
				log.Printf("netwatch notify failed for %s: %v", ev.MAC, err)
			}
		}
	}

	return events, nil
}

func (m *Module) HandleCommand(ctx context.Context, _, _ string) (string, *telegram.InlineKeyboard, error) {
	text, kb := m.renderList(ctx, "on", 0)
	return text, kb, nil
}

func (m *Module) HandleCallback(ctx context.Context, action string) (bot.CallbackResult, error) {
	switch {
	case strings.HasPrefix(action, "list:"):
		parts := strings.Split(strings.TrimPrefix(action, "list:"), ":")
		mode := "on"
		page := 0
		if len(parts) >= 1 && (parts[0] == "on" || parts[0] == "off") {
			mode = parts[0]
		}
		if len(parts) >= 2 {
			if p, err := strconv.Atoi(parts[1]); err == nil && p >= 0 {
				page = p
			}
		}
		text, kb := m.renderList(ctx, mode, page)
		return bot.CallbackResult{Text: text, Keyboard: kb}, nil

	case action == "history":
		text, kb := m.renderHistory()
		return bot.CallbackResult{Text: text, Keyboard: kb}, nil

	case action == "muted":
		text, kb := m.renderMuted()
		return bot.CallbackResult{Text: text, Keyboard: kb}, nil

	case action == "quiet":
		text, kb := m.renderQuiet()
		return bot.CallbackResult{Text: text, Keyboard: kb}, nil

	case action == "quiet_toggle":
		q := m.store.GetQuietHours()
		q.Enabled = !q.Enabled
		if _, err := m.store.SetQuietHours(q); err != nil {
			return bot.CallbackResult{}, err
		}
		toast := "Тихие часы выключены"
		if q.Enabled {
			toast = "Тихие часы включены"
		}
		text, kb := m.renderQuiet()
		return bot.CallbackResult{Text: text, Keyboard: kb, Toast: toast}, nil

	case strings.HasPrefix(action, "quiet_s:"):
		delta, err := strconv.Atoi(strings.TrimPrefix(action, "quiet_s:"))
		if err != nil {
			return bot.CallbackResult{}, err
		}
		q := m.store.GetQuietHours()
		q.StartHour += delta
		if _, err := m.store.SetQuietHours(q); err != nil {
			return bot.CallbackResult{}, err
		}
		text, kb := m.renderQuiet()
		return bot.CallbackResult{Text: text, Keyboard: kb}, nil

	case strings.HasPrefix(action, "quiet_e:"):
		delta, err := strconv.Atoi(strings.TrimPrefix(action, "quiet_e:"))
		if err != nil {
			return bot.CallbackResult{}, err
		}
		q := m.store.GetQuietHours()
		q.EndHour += delta
		if _, err := m.store.SetQuietHours(q); err != nil {
			return bot.CallbackResult{}, err
		}
		text, kb := m.renderQuiet()
		return bot.CallbackResult{Text: text, Keyboard: kb}, nil

	case strings.HasPrefix(action, "dev:"):
		mac := strings.ToLower(strings.TrimPrefix(action, "dev:"))
		if !ndmc.ValidMAC(mac) {
			return bot.CallbackResult{}, fmt.Errorf("некорректный MAC")
		}
		text, kb := m.renderDevice(ctx, mac)
		return bot.CallbackResult{Text: text, Keyboard: kb}, nil

	case strings.HasPrefix(action, "block:"):
		mac := strings.ToLower(strings.TrimPrefix(action, "block:"))
		if err := m.ndmc.SetHostAccess(ctx, mac, false); err != nil {
			return bot.CallbackResult{}, err
		}
		text, kb := m.renderDevice(ctx, mac)
		return bot.CallbackResult{Text: text, Keyboard: kb, Toast: "Доступ запрещён"}, nil

	case strings.HasPrefix(action, "permit:"):
		mac := strings.ToLower(strings.TrimPrefix(action, "permit:"))
		if err := m.ndmc.SetHostAccess(ctx, mac, true); err != nil {
			return bot.CallbackResult{}, err
		}
		text, kb := m.renderDevice(ctx, mac)
		return bot.CallbackResult{Text: text, Keyboard: kb, Toast: "Доступ разрешён"}, nil

	case strings.HasPrefix(action, "mute:"):
		mac := strings.ToLower(strings.TrimPrefix(action, "mute:"))
		if !ndmc.ValidMAC(mac) {
			return bot.CallbackResult{}, fmt.Errorf("некорректный MAC")
		}
		if _, err := m.store.SetMuted(mac, true); err != nil {
			return bot.CallbackResult{}, err
		}
		text, kb := m.renderDevice(ctx, mac)
		return bot.CallbackResult{Text: text, Keyboard: kb, Toast: "Уведомления выключены"}, nil

	case strings.HasPrefix(action, "unmute:"):
		mac := strings.ToLower(strings.TrimPrefix(action, "unmute:"))
		if !ndmc.ValidMAC(mac) {
			return bot.CallbackResult{}, fmt.Errorf("некорректный MAC")
		}
		if _, err := m.store.SetMuted(mac, false); err != nil {
			return bot.CallbackResult{}, err
		}
		text, kb := m.renderDevice(ctx, mac)
		return bot.CallbackResult{Text: text, Keyboard: kb, Toast: "Уведомления включены"}, nil

	case strings.HasPrefix(action, "rename:"):
		mac := strings.ToLower(strings.TrimPrefix(action, "rename:"))
		if !ndmc.ValidMAC(mac) {
			return bot.CallbackResult{}, fmt.Errorf("некорректный MAC")
		}
		m.mu.Lock()
		m.pendingRename = mac
		m.pendingRenameAt = time.Now()
		m.mu.Unlock()
		stored, _ := m.store.GetDevice(mac)
		msg := fmt.Sprintf(
			"✏️ <b>Переименование устройства</b>\n\n"+
				"MAC: <code>%s</code>\nТекущее имя: <b>%s</b>\n\n"+
				"Отправь новым сообщением желаемое имя (или <code>-</code>, чтобы сбросить на имя роутера).",
			html.EscapeString(mac), html.EscapeString(stored.EffectiveName()),
		)
		kb := &telegram.InlineKeyboard{
			InlineKeyboard: [][]telegram.InlineButton{
				{{Text: "✖️ Отмена", CallbackData: "netwatch:rename_cancel:" + mac}},
			},
		}
		return bot.CallbackResult{Text: msg, Keyboard: kb}, nil

	case strings.HasPrefix(action, "rename_cancel:"):
		mac := strings.ToLower(strings.TrimPrefix(action, "rename_cancel:"))
		m.CancelInput()
		text, kb := m.renderDevice(ctx, mac)
		return bot.CallbackResult{Text: text, Keyboard: kb, Toast: "Отменено"}, nil

	default:
		return bot.CallbackResult{Toast: "Неизвестное действие"}, nil
	}
}

// CancelInput clears any pending device rename prompt.
func (m *Module) CancelInput() {
	m.mu.Lock()
	m.pendingRename = ""
	m.pendingRenameAt = time.Time{}
	m.mu.Unlock()
}

func (m *Module) HandleText(ctx context.Context, text string) (bool, string, *telegram.InlineKeyboard, error) {
	m.mu.Lock()
	mac := m.pendingRename
	askedAt := m.pendingRenameAt
	m.pendingRename = ""
	m.pendingRenameAt = time.Time{}
	m.mu.Unlock()
	if mac == "" {
		return false, "", nil, nil
	}
	if !askedAt.IsZero() && time.Since(askedAt) > pendingRenameTTL {
		return false, "", nil, nil
	}
	alias := strings.TrimSpace(text)
	if alias == "" {
		return false, "", nil, nil
	}
	if alias == "-" {
		alias = ""
	}
	if len([]rune(alias)) > 48 {
		alias = truncate(alias, 48)
	}
	if _, err := m.store.SetAlias(mac, alias); err != nil {
		return true, "", nil, err
	}
	card, kb := m.renderDevice(ctx, mac)
	return true, card, kb, nil
}

func (m *Module) renderList(ctx context.Context, mode string, page int) (string, *telegram.InlineKeyboard) {
	live, err := m.ndmc.ListHosts(ctx)
	if err != nil {
		return fmt.Sprintf("📡 <b>Клиенты сети</b>\n\n⚠️ Не удалось получить список: <code>%s</code>",
				html.EscapeString(err.Error())),
			&telegram.InlineKeyboard{
				InlineKeyboard: [][]telegram.InlineButton{
					{{Text: "🔄 Повторить", CallbackData: "netwatch:list:" + mode + ":0"}},
					{{Text: "⬅️ Главное меню", CallbackData: "menu:home"}},
				},
			}
	}

	known, _ := m.store.Snapshot()

	var online, offline []DeviceRecord
	seen := make(map[string]bool)

	for mac, h := range live {
		seen[mac] = true
		rec := DeviceRecord{
			MAC:       mac,
			Name:      h.DisplayName(),
			IP:        h.IP,
			Vendor:    h.Vendor,
			Interface: h.Interface,
			Online:    h.Active,
		}
		if prev, ok := known[mac]; ok {
			rec.FirstSeen = prev.FirstSeen
			rec.LastSeen = prev.LastSeen
			rec.Muted = prev.Muted
			rec.Alias = prev.Alias
			rec.Name = prev.EffectiveName()
			if prev.Alias == "" {
				rec.Name = h.DisplayName()
			}
		}
		if h.Active {
			online = append(online, rec)
		} else {
			offline = append(offline, rec)
		}
	}
	for mac, prev := range known {
		if !seen[mac] {
			prev.Online = false
			prev.Name = prev.EffectiveName()
			offline = append(offline, prev)
		}
	}

	sortByName := func(items []DeviceRecord) {
		sort.Slice(items, func(i, j int) bool {
			return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name)
		})
	}
	sortByName(online)
	sortByName(offline)

	list := online
	title := "Онлайн"
	if mode == "off" {
		list = offline
		title = "Офлайн"
	}

	totalPages := (len(list) + pageSize - 1) / pageSize
	if totalPages == 0 {
		totalPages = 1
	}
	if page >= totalPages {
		page = totalPages - 1
	}
	start := page * pageSize
	end := start + pageSize
	if end > len(list) {
		end = len(list)
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "📡 <b>Клиенты сети — %s</b>\n", title)
	fmt.Fprintf(&sb, "🟢 Онлайн: <b>%d</b> • ⚪ Офлайн: <b>%d</b>\n\n", len(online), len(offline))

	var rows [][]telegram.InlineButton
	if start >= end {
		sb.WriteString("<i>Список пуст</i>")
	} else {
		for _, d := range list[start:end] {
			icon := "🟢"
			if !d.Online {
				icon = "⚪"
			}
			muteMark := ""
			if d.Muted {
				muteMark = " 🔕"
			}
			line := fmt.Sprintf("%s <b>%s</b>%s", icon, html.EscapeString(d.Name), muteMark)
			if d.IP != "" {
				line += fmt.Sprintf(" • <code>%s</code>", html.EscapeString(d.IP))
			}
			sb.WriteString(line + "\n")

			label := icon + " " + truncate(d.Name, 24) + muteMark
			rows = append(rows, []telegram.InlineButton{
				{Text: label, CallbackData: "netwatch:dev:" + d.MAC},
			})
		}
	}

	if totalPages > 1 {
		var nav []telegram.InlineButton
		if page > 0 {
			nav = append(nav, telegram.InlineButton{
				Text:         "◀️",
				CallbackData: fmt.Sprintf("netwatch:list:%s:%d", mode, page-1),
			})
		}
		nav = append(nav, telegram.InlineButton{
			Text:         fmt.Sprintf("%d / %d", page+1, totalPages),
			CallbackData: fmt.Sprintf("netwatch:list:%s:%d", mode, page),
		})
		if page+1 < totalPages {
			nav = append(nav, telegram.InlineButton{
				Text:         "▶️",
				CallbackData: fmt.Sprintf("netwatch:list:%s:%d", mode, page+1),
			})
		}
		rows = append(rows, nav)
	}

	switchMode := "off"
	switchLabel := fmt.Sprintf("⚪ Офлайн (%d)", len(offline))
	if mode == "off" {
		switchMode = "on"
		switchLabel = fmt.Sprintf("🟢 Онлайн (%d)", len(online))
	}

	mutedCount := len(m.store.MutedDevices())
	quietLabel := "🌙 Тихие часы"
	if q := m.store.GetQuietHours(); q.Enabled {
		quietLabel = fmt.Sprintf("🌙 %02d–%02d", q.StartHour, q.EndHour)
	}

	rows = append(rows, []telegram.InlineButton{
		{Text: switchLabel, CallbackData: "netwatch:list:" + switchMode + ":0"},
		{Text: "📜 История", CallbackData: "netwatch:history"},
	})
	rows = append(rows, []telegram.InlineButton{
		{Text: fmt.Sprintf("🔕 Заглушенные (%d)", mutedCount), CallbackData: "netwatch:muted"},
		{Text: quietLabel, CallbackData: "netwatch:quiet"},
	})
	rows = append(rows, []telegram.InlineButton{
		{Text: "🔄 Обновить", CallbackData: fmt.Sprintf("netwatch:list:%s:%d", mode, page)},
		{Text: "⬅️ Меню", CallbackData: "menu:home"},
	})

	return sb.String(), &telegram.InlineKeyboard{InlineKeyboard: rows}
}

func (m *Module) renderDevice(ctx context.Context, mac string) (string, *telegram.InlineKeyboard) {
	live, liveErr := m.ndmc.ListHosts(ctx)
	h, isLive := live[mac]
	stored, hasStored := m.store.GetDevice(mac)

	if liveErr != nil && !hasStored {
		return fmt.Sprintf("⚠️ Не удалось запросить данные устройства <code>%s</code>:\n<code>%s</code>",
				html.EscapeString(mac), html.EscapeString(liveErr.Error())),
			&telegram.InlineKeyboard{
				InlineKeyboard: [][]telegram.InlineButton{
					{{Text: "🔄 Повторить", CallbackData: "netwatch:dev:" + mac}},
					{{Text: "⬅️ К списку", CallbackData: "netwatch:list:on:0"}},
				},
			}
	}
	if !isLive && !hasStored {
		return fmt.Sprintf("Устройство <code>%s</code> не найдено.", html.EscapeString(mac)),
			&telegram.InlineKeyboard{
				InlineKeyboard: [][]telegram.InlineButton{
					{{Text: "⬅️ К списку", CallbackData: "netwatch:list:on:0"}},
				},
			}
	}

	name := stored.EffectiveName()
	if stored.Alias == "" && isLive {
		name = h.DisplayName()
	}
	if name == "" {
		name = mac
	}

	var sb strings.Builder
	status := "⚪ Офлайн"
	if liveErr != nil {
		status = "⚠️ Статус неизвестен (ошибка ndmc)"
	} else if isLive && h.Active {
		status = "🟢 Онлайн"
	}
	fmt.Fprintf(&sb, "<b>%s</b>\n%s\n\n", html.EscapeString(name), status)
	fmt.Fprintf(&sb, "MAC: <code>%s</code>\n", html.EscapeString(mac))

	ip := stored.IP
	if isLive && h.IP != "" {
		ip = h.IP
	}
	if ip != "" {
		fmt.Fprintf(&sb, "IP: <code>%s</code>\n", html.EscapeString(ip))
	}
	if isLive && h.IPv6 != "" {
		fmt.Fprintf(&sb, "IPv6: <code>%s</code>\n", html.EscapeString(h.IPv6))
	}

	iface := stored.Interface
	if isLive && h.Interface != "" {
		iface = h.Interface
	}
	if iface != "" {
		fmt.Fprintf(&sb, "Сегмент: <code>%s</code>\n", html.EscapeString(iface))
	}

	vendor := stored.Vendor
	if isLive && h.Vendor != "" {
		vendor = h.Vendor
	}
	if vendor != "" {
		fmt.Fprintf(&sb, "Производитель: %s\n", html.EscapeString(vendor))
	}

	if isLive && h.Active {
		if h.SSID != "" {
			fmt.Fprintf(&sb, "Wi-Fi: <code>%s</code>", html.EscapeString(h.SSID))
			if h.RSSI != 0 {
				fmt.Fprintf(&sb, " (%d дБм)", h.RSSI)
			}
			if h.TxRate > 0 {
				fmt.Fprintf(&sb, " • %d Мбит/с", h.TxRate)
			}
			sb.WriteString("\n")
		} else if h.Speed > 0 {
			fmt.Fprintf(&sb, "Порт: %d Мбит/с\n", h.Speed)
		}
		if h.Uptime > 0 {
			fmt.Fprintf(&sb, "В сети: %s\n", formatUptime(h.Uptime))
		}
		if h.RxBytes > 0 || h.TxBytes > 0 {
			fmt.Fprintf(&sb, "Трафик: ↓ %s / ↑ %s\n", formatTraffic(h.RxBytes), formatTraffic(h.TxBytes))
		}
	}

	if hasStored && !stored.LastSeen.IsZero() {
		fmt.Fprintf(&sb, "Последняя активность: %s\n", stored.LastSeen.Local().Format("02.01 15:04:05"))
	}

	access := "permit"
	if isLive && h.Access != "" {
		access = h.Access
	}
	accessLabel := "✅ Разрешён"
	toggleBtn := telegram.InlineButton{Text: "🚫 Заблокировать", CallbackData: "netwatch:block:" + mac}
	if access == "deny" {
		accessLabel = "🚫 Заблокирован"
		toggleBtn = telegram.InlineButton{Text: "✅ Разблокировать", CallbackData: "netwatch:permit:" + mac}
	}
	fmt.Fprintf(&sb, "Доступ в интернет: %s\n", accessLabel)

	notifyLabel := "🔔 Вкл"
	notifyBtn := telegram.InlineButton{Text: "🔕 Выкл уведомления", CallbackData: "netwatch:mute:" + mac}
	if stored.Muted {
		notifyLabel = "🔕 Выкл"
		notifyBtn = telegram.InlineButton{Text: "🔔 Вкл уведомления", CallbackData: "netwatch:unmute:" + mac}
	}
	fmt.Fprintf(&sb, "Уведомления: %s", notifyLabel)

	kb := &telegram.InlineKeyboard{
		InlineKeyboard: [][]telegram.InlineButton{
			{notifyBtn, {Text: "✏️ Переименовать", CallbackData: "netwatch:rename:" + mac}},
			{toggleBtn, {Text: "🔄 Обновить", CallbackData: "netwatch:dev:" + mac}},
			{{Text: "⬅️ К списку", CallbackData: "netwatch:list:on:0"}},
		},
	}
	return sb.String(), kb
}

func (m *Module) renderHistory() (string, *telegram.InlineKeyboard) {
	_, hist := m.store.Snapshot()
	var sb strings.Builder
	sb.WriteString("📜 <b>История подключений</b>\n\n")
	if len(hist) == 0 {
		sb.WriteString("<i>Событий пока нет</i>")
	} else {
		limit := 15
		if len(hist) < limit {
			limit = len(hist)
		}
		for _, ev := range hist[:limit] {
			icon := "🟢"
			label := "подключился"
			if ev.Type == "disconnect" {
				icon = "🔴"
				label = "отключился"
			} else if ev.IsNew {
				icon = "🆕"
				label = "новое устройство"
			}
			fmt.Fprintf(&sb, "%s <code>%s</code> <b>%s</b> — %s\n",
				icon, ev.Time.Local().Format("02.01 15:04"), html.EscapeString(ev.Name), label)
		}
	}

	kb := &telegram.InlineKeyboard{
		InlineKeyboard: [][]telegram.InlineButton{
			{
				{Text: "🔄 Обновить", CallbackData: "netwatch:history"},
				{Text: "⬅️ К списку", CallbackData: "netwatch:list:on:0"},
			},
		},
	}
	return sb.String(), kb
}

func (m *Module) renderMuted() (string, *telegram.InlineKeyboard) {
	muted := m.store.MutedDevices()
	var sb strings.Builder
	sb.WriteString("🔕 <b>Заглушенные клиенты</b>\n\n")

	var rows [][]telegram.InlineButton
	if len(muted) == 0 {
		sb.WriteString("<i>Заглушенных клиентов нет</i>")
	} else {
		for _, d := range muted {
			disp := d.EffectiveName()
			fmt.Fprintf(&sb, "🔕 <b>%s</b> • <code>%s</code>\n", html.EscapeString(disp), html.EscapeString(d.MAC))
			rows = append(rows, []telegram.InlineButton{
				{Text: "🔔 " + truncate(disp, 24), CallbackData: "netwatch:dev:" + d.MAC},
			})
		}
		sb.WriteString("\n<i>Нажми на устройство, чтобы открыть карточку и включить уведомления обратно.</i>")
	}

	rows = append(rows, []telegram.InlineButton{
		{Text: "🔄 Обновить", CallbackData: "netwatch:muted"},
		{Text: "⬅️ К списку", CallbackData: "netwatch:list:on:0"},
	})
	return sb.String(), &telegram.InlineKeyboard{InlineKeyboard: rows}
}

func (m *Module) renderQuiet() (string, *telegram.InlineKeyboard) {
	q := m.store.GetQuietHours()
	status := "⚪ Выключены"
	toggleText := "🔔 Включить"
	if q.Enabled {
		status = "🟢 Включены"
		toggleText = "🔕 Выключить"
	}

	var sb strings.Builder
	sb.WriteString("🌙 <b>Тихие часы (уведомления /net)</b>\n\n")
	fmt.Fprintf(&sb, "Статус: <b>%s</b>\n", status)
	fmt.Fprintf(&sb, "Интервал: <code>%02d:00 — %02d:00</code>\n", q.StartHour, q.EndHour)
	if q.Enabled && q.StartHour == q.EndHour {
		sb.WriteString("\n<i>⚠️ Начало и конец совпадают — тихий режим не действует.</i>\n")
	} else if q.Active(time.Now()) {
		sb.WriteString("\n<i>Сейчас действует тихий режим.</i>\n")
	}
	sb.WriteString("\n<i>Во время тихих часов отключаются только уведомления о входах/выходах клиентов. История продолжает записываться; ребут роутера и падение VPN приходят всегда.</i>")

	kb := &telegram.InlineKeyboard{
		InlineKeyboard: [][]telegram.InlineButton{
			{{Text: toggleText, CallbackData: "netwatch:quiet_toggle"}},
			{
				{Text: "−1ч", CallbackData: "netwatch:quiet_s:-1"},
				{Text: fmt.Sprintf("Начало: %02d:00", q.StartHour), CallbackData: "netwatch:quiet"},
				{Text: "+1ч", CallbackData: "netwatch:quiet_s:1"},
			},
			{
				{Text: "−1ч", CallbackData: "netwatch:quiet_e:-1"},
				{Text: fmt.Sprintf("Конец: %02d:00", q.EndHour), CallbackData: "netwatch:quiet"},
				{Text: "+1ч", CallbackData: "netwatch:quiet_e:1"},
			},
			{{Text: "⬅️ К списку", CallbackData: "netwatch:list:on:0"}},
		},
	}
	return sb.String(), kb
}

func formatEvent(ev Event) string {
	var title string
	switch {
	case ev.Type == "disconnect":
		title = "🔴 <b>Устройство отключилось</b>"
	case ev.IsNew:
		title = "🆕 <b>Новое устройство в сети</b>"
	default:
		title = "🟢 <b>Устройство подключилось</b>"
	}
	var sb strings.Builder
	sb.WriteString(title + "\n\n")
	fmt.Fprintf(&sb, "Имя: <b>%s</b>\n", html.EscapeString(ev.Name))
	if ev.IP != "" {
		fmt.Fprintf(&sb, "IP: <code>%s</code>\n", html.EscapeString(ev.IP))
	}
	fmt.Fprintf(&sb, "MAC: <code>%s</code>\n", html.EscapeString(ev.MAC))
	fmt.Fprintf(&sb, "Время: %s", ev.Time.Local().Format("15:04:05"))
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

func formatTraffic(b uint64) string {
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
