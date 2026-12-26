package lua

import (
	"time"

	glua "github.com/yuin/gopher-lua"
)

// SetBusyLimit changes how long a plugin's code may run without waiting.
func (m *Manager) SetBusyLimit(d time.Duration) { m.busyLimit = d }

// AddStuck gives the named plugin a global function stuck(), which returns
// once until is closed and can't be interrupted, as some of Lua's own.
func (m *Manager) AddStuck(plugin string, until <-chan struct{}) {
	m.AddFunction(plugin, "stuck", func(*glua.LState) int { <-until; return 0 })
}

// AddFunction gives the named plugin a global function written in Go.
func (m *Manager) AddFunction(plugin, name string, fn glua.LGFunction) {
	for _, p := range m.all() {
		if p.name == plugin {
			p.lock.close()
			p.state.SetGlobal(name, p.state.NewFunction(fn))
			p.lock.open()
		}
	}
}

// Drawers is how many tools' calls plugins draw.
func (m *Manager) Drawers() int { return len(m.drawers.all()) }

// SetDesktop replaces the clipboard and the browser.
func SetDesktop(read func() ([]byte, error), write, open func(string) error) {
	clipboardRead, clipboardWrite, openURL = read, write, open
}
