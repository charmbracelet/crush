package lua

import (
	"context"
	"errors"

	"github.com/charmbracelet/crush/internal/clipboard"
	"github.com/pkg/browser"
	glua "github.com/yuin/gopher-lua"
)

// The desktop, which tests stay away from.
var (
	clipboardRead  = func() ([]byte, error) { return clipboard.Read(clipboard.FormatText) }
	clipboardWrite = clipboard.WriteText
	openURL        = browser.OpenURL
)

// readClipboard implements crush.clipboard.read().
func (p *Plugin) readClipboard(L *glua.LState) int {
	text, err := await(p, L, func(context.Context) ([]byte, error) { return clipboardRead() })
	if err != nil {
		return pushFailure(L, err)
	}
	L.Push(glua.LString(text))
	return 1
}

// SetClipboard asks the UI to put text into the clipboard of its terminal.
type SetClipboard struct {
	Text string
}

// writeClipboard implements crush.clipboard.write(text). As when Crush itself
// copies something, the terminal gets it too. Over SSH that is the only way
// to the user's clipboard.
func (p *Plugin) writeClipboard(L *glua.LState) int {
	text := L.CheckString(1)
	return p.attempt(L, func(ctx context.Context) error {
		err := clipboardWrite(text)
		if p.m.ui.Load() == nil {
			return err
		}
		if _, failed := p.m.do(ctx, SetClipboard{Text: text}); failed == nil && errors.Is(err, clipboard.ErrUnsupported) {
			return nil
		}
		return err
	})
}

// browse implements crush.browse(url), which opens the user's browser. Only
// web addresses are let through: for others the system may start any program.
func (p *Plugin) browse(L *glua.LState) int {
	address, err := webAddress(L.CheckString(1))
	if err != nil {
		return pushFailure(L, err)
	}
	return p.attempt(L, func(context.Context) error { return openURL(address) })
}
