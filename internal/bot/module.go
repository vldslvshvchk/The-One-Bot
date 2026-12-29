package bot

import (
	"context"

	"github.com/vldslvshvchk/The-One-Bot/internal/telegram"
)

// Command describes a slash command exposed by a module.
type Command struct {
	Name        string // without leading slash, e.g. "sys"
	Description string
}

// Module is the contract implemented by every The One Bot module.
type Module interface {
	// Name is the unique module identifier (also used as callback prefix).
	Name() string
	// Title is the human-readable button title shown in /start.
	Title() string
	// Commands returns slash commands handled by this module.
	Commands() []Command
	// Start launches background tasks (if any). It should return promptly and
	// stop when ctx is cancelled.
	Start(ctx context.Context, notifier Notifier)
	// HandleCommand handles a slash command (without leading slash) and returns
	// the message text and optional inline keyboard.
	HandleCommand(ctx context.Context, cmd, args string) (string, *telegram.InlineKeyboard, error)
	// HandleCallback handles callback data prefixed with "<module>:".
	// Action is the substring after "<module>:".
	// Returning empty text skips editing the message.
	HandleCallback(ctx context.Context, action string) (CallbackResult, error)
}

// CallbackResult is returned by a module's callback handler.
type CallbackResult struct {
	Text     string
	Keyboard *telegram.InlineKeyboard
	Toast    string
	Alert    bool
}

// Notifier lets modules push asynchronous notifications to the authorized chat.
type Notifier interface {
	Send(ctx context.Context, text string, kb *telegram.InlineKeyboard) error
}

// DocumentSender is an optional capability for modules that upload files (e.g. backups).
type DocumentSender interface {
	SendDocument(ctx context.Context, filename string, data []byte, caption string) error
}

// InputHandler is an optional interface for modules that consume plain text replies
// (for example, renaming a client device).
type InputHandler interface {
	HandleText(ctx context.Context, text string) (handled bool, respText string, kb *telegram.InlineKeyboard, err error)
}

// InputCanceller is an optional interface for modules that hold pending text input
// state and should clear it when the user switches to a slash command.
type InputCanceller interface {
	CancelInput()
}

// AsyncCallback is an optional interface for modules with slow callback actions
// (installs, self-updates, service restarts, VPN reconnects) that should run off
// the polling goroutine so other commands remain responsive.
type AsyncCallback interface {
	IsAsyncCallback(action string) bool
}
