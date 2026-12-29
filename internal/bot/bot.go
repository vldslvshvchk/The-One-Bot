package bot

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/vldslvshvchk/The-One-Bot/internal/sysutil"
	"github.com/vldslvshvchk/The-One-Bot/internal/telegram"
)

// Bot coordinates Telegram polling, authorization, menu rendering, and modules.
type Bot struct {
	tg            *telegram.Client
	chatID        int64
	version       string
	routerLabel   string
	modules       []Module
	modByName     map[string]Module
	modByCmd      map[string]Module
	selectRouteFn func(context.Context) (string, error)

	mu            sync.Mutex
	asyncInFlight map[string]bool
}

// SetRouterLabel configures an optional router name prepended to push notifications
// so alerts from multiple routers can be told apart immediately.
func (b *Bot) SetRouterLabel(label string) {
	b.routerLabel = strings.TrimSpace(label)
}

// SetRouteSelector registers a callback invoked on startup and after repeated
// polling failures to automatically choose a working outbound route.
func (b *Bot) SetRouteSelector(fn func(context.Context) (string, error)) {
	b.selectRouteFn = fn
}

// New constructs a Bot instance.
func New(tg *telegram.Client, chatID int64, version string, modules []Module) *Bot {
	b := &Bot{
		tg:            tg,
		chatID:        chatID,
		version:       version,
		modules:       modules,
		modByName:     make(map[string]Module, len(modules)),
		modByCmd:      make(map[string]Module),
		asyncInFlight: make(map[string]bool),
	}
	for _, m := range modules {
		b.modByName[m.Name()] = m
		for _, c := range m.Commands() {
			b.modByCmd[strings.ToLower(c.Name)] = m
		}
	}
	return b
}

// Send delivers a notification to the authorized chat.
func (b *Bot) Send(ctx context.Context, text string, kb *telegram.InlineKeyboard) error {
	if b.routerLabel != "" {
		text = fmt.Sprintf("🏷 <b>%s</b>\n%s", html.EscapeString(b.routerLabel), text)
	}
	_, err := b.tg.SendMessage(ctx, b.chatID, text, kb)
	return err
}

// SendDocument uploads a file (e.g. backup archive) to the authorized chat.
func (b *Bot) SendDocument(ctx context.Context, filename string, data []byte, caption string) error {
	if b.routerLabel != "" {
		header := fmt.Sprintf("🏷 <b>%s</b>", html.EscapeString(b.routerLabel))
		if caption != "" {
			caption = header + "\n" + caption
		} else {
			caption = header
		}
	}
	return b.tg.SendDocument(ctx, b.chatID, filename, data, caption)
}

// Run starts module background workers and runs the Telegram long-polling loop
// until ctx is cancelled.
func (b *Bot) Run(ctx context.Context) error {
	me, err := b.connectWithRetry(ctx)
	if err != nil {
		return err
	}
	log.Printf("connected as @%s (id=%d), route=%s, version=%s", me.Username, me.ID, b.tg.RouteLabel(), b.version)

	cmds := []telegram.BotCommand{
		{Command: "start", Description: "Главное меню"},
		{Command: "help", Description: "Справка и команды"},
	}
	for _, m := range b.modules {
		for _, c := range m.Commands() {
			cmds = append(cmds, telegram.BotCommand{
				Command:     c.Name,
				Description: c.Description,
			})
		}
	}
	if err := b.tg.SetMyCommands(ctx, cmds); err != nil {
		log.Printf("warning: setMyCommands failed: %v", err)
	}

	for _, m := range b.modules {
		log.Printf("starting module: %s", m.Name())
		m.Start(ctx, b)
	}

	var offset int64
	backoff := 2 * time.Second
	failures := 0

	for {
		if ctx.Err() != nil {
			log.Printf("shutdown requested, stopping polling")
			return nil
		}

		updates, err := b.tg.GetUpdates(ctx, offset, 30)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			var apiErr *telegram.APIError
			if errors.As(err, &apiErr) && apiErr.Code == 401 {
				return fmt.Errorf("telegram unauthorized (check TG_BOT_TOKEN): %w", err)
			}
			if errors.As(err, &apiErr) && apiErr.Code == 409 {
				log.Printf("telegram 409 Conflict: another instance/router is likely polling the same TG_BOT_TOKEN")
			}
			failures++
			log.Printf("getUpdates error (%d): %v (route=%s, retry in %s)", failures, err, b.tg.RouteLabel(), backoff)
			if failures >= 3 && b.selectRouteFn != nil {
				if label, selErr := b.selectRouteFn(ctx); selErr != nil {
					if errors.As(selErr, &apiErr) && apiErr.Code == 401 {
						return fmt.Errorf("telegram unauthorized (check TG_BOT_TOKEN): %w", selErr)
					}
					log.Printf("route re-selection failed: %v", selErr)
				} else {
					log.Printf("switched Telegram route: %s", label)
					failures = 0
					backoff = 2 * time.Second
					continue
				}
			}
			if err := waitCtx(ctx, backoff); err != nil {
				return nil
			}
			backoff = nextBackoff(backoff)
			continue
		}
		failures = 0
		backoff = 2 * time.Second

		for _, u := range updates {
			if u.UpdateID >= offset {
				offset = u.UpdateID + 1
			}
			b.handleUpdate(ctx, u)
		}
	}
}

// connectWithRetry waits for network/VPN/DNS readiness on startup instead of
// exiting immediately if the router is still booting. Only HTTP 401 (bad token)
// or context cancellation aborts startup.
func (b *Bot) connectWithRetry(ctx context.Context) (telegram.User, error) {
	backoff := 5 * time.Second
	attempt := 0
	for {
		if ctx.Err() != nil {
			return telegram.User{}, ctx.Err()
		}
		attempt++
		if b.selectRouteFn != nil {
			if label, selErr := b.selectRouteFn(ctx); selErr != nil {
				var apiErr *telegram.APIError
				if errors.As(selErr, &apiErr) && apiErr.Code == 401 {
					return telegram.User{}, fmt.Errorf("telegram unauthorized (check TG_BOT_TOKEN): %w", selErr)
				}
				log.Printf("startup attempt %d: route selection failed: %v (retry in %s)", attempt, selErr, backoff)
				if err := waitCtx(ctx, backoff); err != nil {
					return telegram.User{}, err
				}
				backoff = nextBackoff(backoff)
				continue
			} else {
				log.Printf("selected Telegram route: %s", label)
			}
		}

		me, err := b.tg.GetMe(ctx)
		if err == nil {
			return me, nil
		}
		var apiErr *telegram.APIError
		if errors.As(err, &apiErr) && apiErr.Code == 401 {
			return telegram.User{}, fmt.Errorf("telegram unauthorized (check TG_BOT_TOKEN): %w", err)
		}
		log.Printf("startup attempt %d: getMe failed: %v (retry in %s)", attempt, err, backoff)
		if err := waitCtx(ctx, backoff); err != nil {
			return telegram.User{}, err
		}
		backoff = nextBackoff(backoff)
	}
}

func waitCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func nextBackoff(cur time.Duration) time.Duration {
	cur *= 2
	if cur > 30*time.Second {
		return 30 * time.Second
	}
	return cur
}

func (b *Bot) handleUpdate(ctx context.Context, u telegram.Update) {
	if u.CallbackQuery != nil {
		b.handleCallback(ctx, u.CallbackQuery)
		return
	}
	if u.Message != nil {
		b.handleMessage(ctx, u.Message)
	}
}

func (b *Bot) handleMessage(ctx context.Context, msg *telegram.Message) {
	if msg.Chat.ID != b.chatID {
		log.Printf("ignored message from unauthorized chat_id=%d", msg.Chat.ID)
		return
	}

	text := strings.TrimSpace(msg.Text)
	if text == "" {
		return
	}
	if !strings.HasPrefix(text, "/") {
		for _, m := range b.modules {
			ih, ok := m.(InputHandler)
			if !ok {
				continue
			}
			handled, respText, kb, err := ih.HandleText(ctx, text)
			if !handled {
				continue
			}
			if err != nil {
				log.Printf("module %s text handler failed: %v", m.Name(), err)
				b.reply(ctx, fmt.Sprintf("⚠️ Ошибка: <code>%s</code>", html.EscapeString(err.Error())), b.backToMenuKeyboard())
				return
			}
			if respText != "" {
				b.reply(ctx, respText, kb)
			}
			return
		}
		return
	}

	// Any slash command cancels pending free-text prompts (e.g. device rename).
	for _, m := range b.modules {
		if ic, ok := m.(InputCanceller); ok {
			ic.CancelInput()
		}
	}

	parts := strings.Fields(text)
	rawCmd := strings.TrimPrefix(parts[0], "/")
	if idx := strings.IndexByte(rawCmd, '@'); idx >= 0 {
		rawCmd = rawCmd[:idx]
	}
	cmd := strings.ToLower(rawCmd)
	args := ""
	if len(parts) > 1 {
		args = strings.Join(parts[1:], " ")
	}

	switch cmd {
	case "start", "menu":
		menuText, kb := b.mainMenu()
		b.reply(ctx, menuText, kb)
	case "help":
		b.reply(ctx, b.helpText(), b.backToMenuKeyboard())
	default:
		mod, ok := b.modByCmd[cmd]
		if !ok {
			b.reply(ctx, "Неизвестная команда. Отправь /help для списка команд.", b.backToMenuKeyboard())
			return
		}
		respText, kb, err := mod.HandleCommand(ctx, cmd, args)
		if err != nil {
			log.Printf("module %s command /%s failed: %v", mod.Name(), cmd, err)
			b.reply(ctx, fmt.Sprintf("⚠️ Ошибка: <code>%s</code>", html.EscapeString(err.Error())), b.backToMenuKeyboard())
			return
		}
		b.reply(ctx, respText, kb)
	}
}

func (b *Bot) handleCallback(ctx context.Context, q *telegram.CallbackQuery) {
	if q.Message == nil || q.Message.Chat.ID != b.chatID {
		log.Printf("ignored callback from unauthorized user/chat")
		return
	}

	data := q.Data
	if data == "menu:home" {
		_ = b.tg.AnswerCallback(ctx, q.ID, "", false)
		menuText, kb := b.mainMenu()
		if err := b.tg.EditMessageText(ctx, q.Message.Chat.ID, q.Message.MessageID, menuText, kb); err != nil {
			log.Printf("edit main menu failed: %v", err)
		}
		return
	}

	if strings.HasPrefix(data, "open:") {
		modName := strings.TrimPrefix(data, "open:")
		mod, ok := b.modByName[modName]
		if !ok || len(mod.Commands()) == 0 {
			_ = b.tg.AnswerCallback(ctx, q.ID, "Модуль не найден", true)
			return
		}
		_ = b.tg.AnswerCallback(ctx, q.ID, "", false)
		respText, kb, err := mod.HandleCommand(ctx, mod.Commands()[0].Name, "")
		if err != nil {
			respText = fmt.Sprintf("⚠️ Ошибка: <code>%s</code>", html.EscapeString(err.Error()))
			kb = b.backToMenuKeyboard()
		}
		if err := b.tg.EditMessageText(ctx, q.Message.Chat.ID, q.Message.MessageID, respText, kb); err != nil {
			log.Printf("open module %s failed: %v", modName, err)
		}
		return
	}

	modName, action, ok := strings.Cut(data, ":")
	if !ok {
		_ = b.tg.AnswerCallback(ctx, q.ID, "Неизвестное действие", false)
		return
	}
	mod, ok := b.modByName[modName]
	if !ok {
		_ = b.tg.AnswerCallback(ctx, q.ID, "Модуль отключён", true)
		return
	}

	if ac, ok := mod.(AsyncCallback); ok && ac.IsAsyncCallback(action) {
		asyncKey := modName + ":" + action
		b.mu.Lock()
		if b.asyncInFlight == nil {
			b.asyncInFlight = make(map[string]bool)
		}
		if b.asyncInFlight[asyncKey] {
			b.mu.Unlock()
			_ = b.tg.AnswerCallback(ctx, q.ID, "Уже выполняется…", true)
			return
		}
		b.asyncInFlight[asyncKey] = true
		b.mu.Unlock()

		_ = b.tg.AnswerCallback(ctx, q.ID, "Выполняется…", false)
		chatID := q.Message.Chat.ID
		msgID := q.Message.MessageID
		if err := b.tg.EditMessageText(ctx, chatID, msgID, "⏳ <b>Выполняется…</b>\n\nПодождите, результат появится в этом сообщении.", nil); err != nil {
			log.Printf("edit progress message for %s failed: %v", asyncKey, err)
		}
		go func() {
			defer func() {
				b.mu.Lock()
				delete(b.asyncInFlight, asyncKey)
				b.mu.Unlock()
			}()
			res, err := mod.HandleCallback(ctx, action)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				log.Printf("module %s async callback %q failed: %v", modName, action, err)
				errText := fmt.Sprintf("⚠️ Ошибка: <code>%s</code>", html.EscapeString(sysutil.TruncateRunes(err.Error(), 600)))
				if editErr := b.tg.EditMessageText(ctx, chatID, msgID, errText, b.backToMenuKeyboard()); editErr != nil {
					log.Printf("edit error message for %s:%s failed: %v", modName, action, editErr)
				}
				return
			}
			outText := res.Text
			outKB := res.Keyboard
			if outText == "" && res.Toast != "" {
				outText = "ℹ️ " + html.EscapeString(res.Toast)
				if outKB == nil {
					outKB = b.backToMenuKeyboard()
				}
			}
			if outText != "" {
				if err := b.tg.EditMessageText(ctx, chatID, msgID, outText, outKB); err != nil {
					log.Printf("edit message for %s:%s failed: %v", modName, action, err)
				}
			}
		}()
		return
	}

	res, err := mod.HandleCallback(ctx, action)
	if err != nil {
		log.Printf("module %s callback %q failed: %v", modName, action, err)
		_ = b.tg.AnswerCallback(ctx, q.ID, sysutil.TruncateRunes("Ошибка: "+err.Error(), 200), true)
		return
	}

	_ = b.tg.AnswerCallback(ctx, q.ID, sysutil.TruncateRunes(res.Toast, 200), res.Alert)
	if res.Text != "" {
		if err := b.tg.EditMessageText(ctx, q.Message.Chat.ID, q.Message.MessageID, res.Text, res.Keyboard); err != nil {
			log.Printf("edit message for %s:%s failed: %v", modName, action, err)
		}
	}
}

func (b *Bot) mainMenu() (string, *telegram.InlineKeyboard) {
	var sb strings.Builder
	fmt.Fprintf(&sb, "👁 <b>The One Bot</b> <code>%s</code>\n\n", html.EscapeString(b.version))
	sb.WriteString("Выбери раздел:")

	rows := make([][]telegram.InlineButton, 0, len(b.modules))
	for _, m := range b.modules {
		rows = append(rows, []telegram.InlineButton{
			{Text: m.Title(), CallbackData: "open:" + m.Name()},
		})
	}
	return sb.String(), &telegram.InlineKeyboard{InlineKeyboard: rows}
}

func (b *Bot) helpText() string {
	var sb strings.Builder
	sb.WriteString("ℹ️ <b>Справка</b>\n\n")
	sb.WriteString("/start — главное меню\n")
	sb.WriteString("/help — список команд\n")
	for _, m := range b.modules {
		for _, c := range m.Commands() {
			fmt.Fprintf(&sb, "/%s — %s\n", html.EscapeString(c.Name), html.EscapeString(c.Description))
		}
	}
	fmt.Fprintf(&sb, "\nВерсия: <code>%s</code>", html.EscapeString(b.version))
	return sb.String()
}

func (b *Bot) backToMenuKeyboard() *telegram.InlineKeyboard {
	return &telegram.InlineKeyboard{
		InlineKeyboard: [][]telegram.InlineButton{
			{{Text: "⬅️ Главное меню", CallbackData: "menu:home"}},
		},
	}
}

func (b *Bot) reply(ctx context.Context, text string, kb *telegram.InlineKeyboard) {
	if _, err := b.tg.SendMessage(ctx, b.chatID, text, kb); err != nil {
		log.Printf("sendMessage failed: %v", err)
	}
}
