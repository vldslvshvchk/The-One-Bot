package services

import (
	"context"
	"fmt"
	"html"
	"strconv"
	"strings"
	"time"

	"github.com/vldslvshvchk/The-One-Bot/internal/bot"
	"github.com/vldslvshvchk/The-One-Bot/internal/telegram"
)

// Module implements the /services tab for monitoring and restarting external services.
type Module struct {
	defs     []ServiceDef
	defByID  map[string]ServiceDef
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
		defs:    defs,
		defByID: byID,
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
		out, err := Restart(def)
		if err != nil {
			msg := err.Error()
			if out != "" {
				msg += ": " + out
			}
			return bot.CallbackResult{}, fmt.Errorf("%s", msg)
		}
		time.Sleep(1500 * time.Millisecond)
		text, kb := m.renderService(ctx, def)
		return bot.CallbackResult{Text: text, Keyboard: kb, Toast: def.Name + " перезапущен"}, nil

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
