package services

import (
	"context"
	"fmt"
	"html"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vldslvshvchk/The-One-Bot/internal/bot"
	"github.com/vldslvshvchk/The-One-Bot/internal/telegram"
)

// Module implements the /services tab for monitoring and restarting external services.
type Module struct {
	defs       []ServiceDef
	defByID    map[string]ServiceDef
	mu         sync.Mutex
	installing map[string]bool
	restarting map[string]bool
}

// New creates an external services module with the provided service definitions.
func New(defs []ServiceDef) *Module {
	if len(defs) == 0 {
		defs = DefaultServices()
	}
	byID := make(map[string]ServiceDef, len(defs))
	for _, d := range defs {
		byID[d.ID] = d
	}
	return &Module{
		defs:       defs,
		defByID:    byID,
		installing: make(map[string]bool),
		restarting: make(map[string]bool),
	}
}

func (m *Module) Name() string  { return "services" }
func (m *Module) Title() string { return "🧩 Внешние сервисы" }
func (m *Module) Commands() []bot.Command {
	return []bot.Command{
		{Name: "services", Description: "Статус и перезапуск внешних сервисов"},
	}
}

func (m *Module) Start(_ context.Context, _ bot.Notifier) {}

func (m *Module) HandleCommand(ctx context.Context, _, _ string) (string, *telegram.InlineKeyboard, error) {
	text, kb := m.renderList(ctx)
	return text, kb, nil
}

// IsAsyncCallback marks slow service restarts and installs to run off the polling goroutine.
func (m *Module) IsAsyncCallback(action string) bool {
	return strings.HasPrefix(action, "restart:") || strings.HasPrefix(action, "install_yes:")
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

	case strings.HasPrefix(action, "show:"):
		id := strings.TrimPrefix(action, "show:")
		def, ok := m.defByID[id]
		if !ok {
			return bot.CallbackResult{}, fmt.Errorf("сервис не найден")
		}
		text, kb := m.renderService(ctx, def)
		return bot.CallbackResult{Text: text, Keyboard: kb}, nil

	case strings.HasPrefix(action, "restart:"):
		id := strings.TrimPrefix(action, "restart:")
		def, ok := m.defByID[id]
		if !ok {
			return bot.CallbackResult{}, fmt.Errorf("сервис не найден")
		}
		m.mu.Lock()
		if m.restarting[id] {
			m.mu.Unlock()
			return bot.CallbackResult{Toast: "Перезапуск уже выполняется", Alert: true}, nil
		}
		m.restarting[id] = true
		m.mu.Unlock()
		defer func() {
			m.mu.Lock()
			delete(m.restarting, id)
			m.mu.Unlock()
		}()

		out, err := Restart(ctx, def)
		if err != nil {
			msg := err.Error()
			if out != "" {
				msg += ": " + out
			}
			return bot.CallbackResult{}, fmt.Errorf("%s", msg)
		}
		sleepCtx(ctx, 1500*time.Millisecond)
		text, kb := m.renderService(ctx, def)
		return bot.CallbackResult{Text: text, Keyboard: kb, Toast: def.Name + " перезапущен"}, nil

	case strings.HasPrefix(action, "install_ask:"):
		id := strings.TrimPrefix(action, "install_ask:")
		def, ok := m.defByID[id]
		if !ok || def.InstallCmd == "" {
			return bot.CallbackResult{}, fmt.Errorf("установка недоступна")
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "📥 <b>Установка %s</b>\n\n", html.EscapeString(def.Name))
		if def.InstallNote != "" {
			sb.WriteString(html.EscapeString(def.InstallNote) + "\n\n")
		}
		fmt.Fprintf(&sb, "Будет выполнена команда:\n<code>%s</code>\n\nПродолжить?", html.EscapeString(def.InstallCmd))
		kb := &telegram.InlineKeyboard{
			InlineKeyboard: [][]telegram.InlineButton{
				{
					{Text: "✅ Да, установить", CallbackData: "services:install_yes:" + def.ID},
					{Text: "✖️ Отмена", CallbackData: "services:show:" + def.ID},
				},
			},
		}
		return bot.CallbackResult{Text: sb.String(), Keyboard: kb}, nil

	case strings.HasPrefix(action, "install_yes:"):
		id := strings.TrimPrefix(action, "install_yes:")
		def, ok := m.defByID[id]
		if !ok || def.InstallCmd == "" {
			return bot.CallbackResult{}, fmt.Errorf("установка недоступна")
		}
		m.mu.Lock()
		if m.installing[id] {
			m.mu.Unlock()
			return bot.CallbackResult{Toast: "Установка уже выполняется", Alert: true}, nil
		}
		m.installing[id] = true
		m.mu.Unlock()
		defer func() {
			m.mu.Lock()
			delete(m.installing, id)
			m.mu.Unlock()
		}()

		out, err := Install(ctx, def)
		if err != nil {
			msg := fmt.Sprintf("❌ <b>Не удалось установить %s</b>\n\n<code>%s</code>",
				html.EscapeString(def.Name), html.EscapeString(err.Error()))
			if out != "" {
				msg += "\n\n<pre>" + html.EscapeString(out) + "</pre>"
			}
			kb := &telegram.InlineKeyboard{
				InlineKeyboard: [][]telegram.InlineButton{
					{{Text: "⬅️ Назад", CallbackData: "services:show:" + def.ID}},
				},
			}
			return bot.CallbackResult{Text: msg, Keyboard: kb, Toast: "Ошибка установки", Alert: true}, nil
		}

		sleepCtx(ctx, 1500*time.Millisecond)
		text, kb := m.renderService(ctx, def)
		return bot.CallbackResult{Text: text, Keyboard: kb, Toast: def.Name + " установлен"}, nil

	default:
		return bot.CallbackResult{Toast: "Неизвестное действие"}, nil
	}
}

func (m *Module) renderList(ctx context.Context) (string, *telegram.InlineKeyboard) {
	var sb strings.Builder
	sb.WriteString("🧩 <b>Внешние сервисы</b>\n\n")

	var rows [][]telegram.InlineButton
	for _, def := range m.defs {
		st := CheckStatus(ctx, def)
		if !st.Installed && def.HideIfMissing {
			continue
		}
		icon, label := statusLabel(st)
		fmt.Fprintf(&sb, "%s <b>%s</b> — %s\n", icon, html.EscapeString(def.Name), label)
		rows = append(rows, []telegram.InlineButton{
			{Text: icon + " " + def.Name, CallbackData: "services:show:" + def.ID},
		})
	}

	rows = append(rows, []telegram.InlineButton{
		{Text: "🔄 Обновить", CallbackData: "services:list"},
		{Text: "⬅️ Главное меню", CallbackData: "menu:home"},
	})
	return sb.String(), &telegram.InlineKeyboard{InlineKeyboard: rows}
}

func (m *Module) renderService(ctx context.Context, def ServiceDef) (string, *telegram.InlineKeyboard) {
	st := CheckStatus(ctx, def)
	icon, label := statusLabel(st)

	var sb strings.Builder
	fmt.Fprintf(&sb, "🧩 <b>%s</b>\n", html.EscapeString(def.Name))
	fmt.Fprintf(&sb, "Статус: %s <b>%s</b>\n", icon, label)

	if st.Installed {
		if st.Version != "" {
			fmt.Fprintf(&sb, "Версия: <code>%s</code>\n", html.EscapeString(st.Version))
		}
		if len(st.PIDs) > 0 {
			fmt.Fprintf(&sb, "PID: <code>%s</code>\n", joinInts(st.PIDs))
		}
		if len(st.Companions) > 0 {
			sb.WriteString("\n<b>Связанные службы:</b>\n")
			for _, c := range st.Companions {
				cIcon := "🔴"
				cText := "остановлена"
				if c.Running {
					cIcon = "🟢"
					cText = "работает"
				}
				fmt.Fprintf(&sb, "  %s %s — %s\n", cIcon, html.EscapeString(c.Name), cText)
			}
		}
	} else {
		fmt.Fprintf(&sb, "\n<i>Не найден (%s / %s)</i>\n",
			html.EscapeString(def.InitScript), html.EscapeString(def.Binary))
	}

	fmt.Fprintf(&sb, "\n<i>Обновлено: %s</i>", time.Now().Format("15:04:05"))

	var rows [][]telegram.InlineButton
	if st.Installed {
		rows = append(rows, []telegram.InlineButton{
			{Text: "🔄 Перезапустить", CallbackData: "services:restart:" + def.ID},
		})
	} else if def.InstallCmd != "" {
		rows = append(rows, []telegram.InlineButton{
			{Text: "📥 Установить " + def.Name, CallbackData: "services:install_ask:" + def.ID},
		})
	}
	rows = append(rows, []telegram.InlineButton{
		{Text: "🔄 Обновить", CallbackData: "services:show:" + def.ID},
		{Text: "⬅️ К списку", CallbackData: "services:list"},
	})
	return sb.String(), &telegram.InlineKeyboard{InlineKeyboard: rows}
}

func statusLabel(st Status) (icon, text string) {
	if !st.Installed {
		return "⚪", "не установлен"
	}
	if st.Running {
		return "🟢", "работает"
	}
	return "🔴", "остановлен"
}

func joinInts(nums []int) string {
	parts := make([]string, len(nums))
	for i, n := range nums {
		parts[i] = strconv.Itoa(n)
	}
	return strings.Join(parts, ", ")
}
