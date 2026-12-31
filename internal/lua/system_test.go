package lua_test

import (
	"errors"
	"sync"
	"testing"

	"github.com/charmbracelet/crush/internal/clipboard"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/stretchr/testify/require"
)

// desktop stands in for the clipboard and the browser of whoever runs the
// tests, for all of them.
var desktop struct {
	sync.Mutex
	clipboard string
	remote    bool // there is no clipboard, as over SSH
	opened    []string
}

func init() {
	lua.SetDesktop(func() ([]byte, error) {
		desktop.Lock()
		defer desktop.Unlock()
		if desktop.clipboard == "" {
			return nil, errors.New("the clipboard is empty")
		}
		return []byte(desktop.clipboard), nil
	}, func(text string) error {
		desktop.Lock()
		defer desktop.Unlock()
		if desktop.remote {
			return clipboard.ErrUnsupported
		}
		desktop.clipboard = text
		return nil
	}, func(url string) error {
		desktop.Lock()
		defer desktop.Unlock()
		if url == "https://no.browser/" {
			return errors.New("there is no browser")
		}
		desktop.opened = append(desktop.opened, url)
		return nil
	})
}

func TestClipboard(t *testing.T) {
	desktop.clipboard = ""
	ev := eval(t, t.TempDir(), `
		ev.empty = { select(2, crush.clipboard.read()) }
		ev.write = crush.clipboard.write("copied")
		ev.read = crush.clipboard.read()`)
	require.Equal(t, lua.Event{"empty": []any{"the clipboard is empty"}, "write": true, "read": "copied"}, ev)
}

func TestClipboardOverSSH(t *testing.T) {
	desktop.remote = true
	t.Cleanup(func() { desktop.remote = false })
	source := `crush.on("copy.it", function(ev) ev.result = { crush.clipboard.write("text") } end)`

	fake := &luatest.Fake{}
	ev := luatest.Load(t, source, fake).Emit(t.Context(), "copy.it", "", lua.Event{})
	require.Equal(t, []any{true}, ev["result"])
	require.Equal(t, []any{lua.SetClipboard{Text: "text"}}, fake.Requests())

	ev = luatest.Load(t, source, &luatest.Fake{NoUI: true}).Emit(t.Context(), "copy.it", "", lua.Event{})
	require.Equal(t, map[string]any{"2": clipboard.ErrUnsupported.Error()}, ev["result"])
}

func TestBrowse(t *testing.T) {
	desktop.opened = nil
	ev := eval(t, t.TempDir(), `
		ev.opened = { crush.browse("https://charm.land/crush?a=b"), crush.browse("HTTP://example.com/a b?q=New York") }
		ev.failed = { select(2, crush.browse("https://no.browser/")) }
		ev.refused = 0
		for _, url in ipairs { "file:///etc/passwd", "javascript:alert(1)", "vscode://x", "/bin/ls", "-a", "http://", "https://a\nb", "" } do
			local ok, message = crush.browse(url)
			assert(ok == nil and message:find("is not a web address"), url)
			ev.refused = ev.refused + 1
		end`)
	require.Equal(t, lua.Event{"opened": []any{true, true}, "failed": []any{"there is no browser"}, "refused": 8.0}, ev)
	require.Equal(t, []string{"https://charm.land/crush?a=b", "http://example.com/a%20b?q=New%20York"}, desktop.opened)
}
