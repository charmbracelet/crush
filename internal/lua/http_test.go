package lua_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/version"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// webServer answers with what it was asked, except for a few paths.
func webServer(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/missing":
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error": "no such thing"}`)
		case "/moved":
			http.Redirect(w, r, "/echo", http.StatusTemporaryRedirect)
		case "/slow":
			<-r.Context().Done()
		case "/big":
			block := make([]byte, 1<<20)
			for range 65 {
				if _, err := w.Write(block); err != nil {
					return
				}
			}
		case "/html":
			_, _ = io.WriteString(w, "<html>")
		case "/bytes":
			w.Header().Add("X-Many", "one")
			w.Header().Add("X-Many", "two")
			_, _ = w.Write([]byte{0, 255, '\n'})
		default:
			body, _ := io.ReadAll(r.Body)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"method": r.Method, "body": string(body), "host": r.Host,
				"agent": r.UserAgent(), "query": r.URL.Query().Get("q"), "type": r.Header.Get("Content-Type"), "token": r.Header.Get("X-Token"),
			})
		}
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func TestHTTPRequests(t *testing.T) {
	t.Parallel()
	url := webServer(t)
	host := url[len("http://"):]
	agent := "crush/" + version.Version
	for options, want := range map[string]map[string]any{
		`{}`:                    {"method": "GET", "body": "", "host": host, "agent": agent, "query": "", "type": "", "token": ""},
		`{ body = "plain" }`:    {"method": "POST", "body": "plain", "host": host, "agent": agent, "query": "", "type": "", "token": ""},
		`{ json = { a = {} } }`: {"method": "POST", "body": `{"a":{}}`, "host": host, "agent": agent, "query": "", "type": "application/json", "token": ""},
		`{ json = false }`:      {"method": "POST", "body": `false`, "host": host, "agent": agent, "query": "", "type": "application/json", "token": ""},
		`{ method = "put", json = { 1 }, headers = { ["content-type"] = "x/y", ["X-Token"] = 5, ["User-Agent"] = "me", Host = "other" } }`: {
			"method": "PUT", "body": `[1]`, "host": "other", "agent": "me", "query": "", "type": "x/y", "token": "5",
		},
	} {
		ev := eval(t, t.TempDir(), `
			local res = assert(crush.http("`+url+`/echo", `+options+`))
			ev.ok, ev.status, ev.json = res.ok, res.status, res.json()`)
		require.Equal(t, lua.Event{"ok": true, "status": 200.0, "json": want}, ev, options)
	}
}

func TestHTTPResponses(t *testing.T) {
	t.Parallel()
	ev := eval(t, t.TempDir(), `
		local url = "`+webServer(t)+`"
		local missing = crush.http(url .. "/missing")
		ev.missing = { missing.ok, missing.status, missing.json().error }
		local moved = crush.http(url .. "/moved", { body = "again" })
		ev.moved = { moved.status, moved.json().method, moved.json().body }
		ev.query = crush.http(url .. "/a b?x=1%202&q=São Paulo").json().query
		ev.option = {
			crush.http(url .. "/echo", { query = { q = "Q&A = 1+1?", n = 5 } }).json().query,
			crush.http(url .. "/echo?q=first", { query = { other = "x" } }).json().query,
		}
		local bytes = crush.http(url .. "/bytes")
		ev.bytes = { bytes.body == "\0\255\n", bytes.headers["x-many"], bytes.headers["content-length"] }
		local html = crush.http(url .. "/html")
		ev.html = { html.json() == nil, select(2, html.json()) }`)
	require.Equal(t, lua.Event{
		"missing": []any{false, 404.0, "no such thing"},
		"moved":   []any{200.0, "POST", "again"},
		"query":   "São Paulo",
		"option":  []any{"Q&A = 1+1?", "first"},
		"bytes":   []any{true, "one, two", "3"},
		"html":    []any{true, "invalid character '<' looking for beginning of value"},
	}, ev)
}

func TestHTTPBodiesWhileTheyComeIn(t *testing.T) {
	t.Parallel()
	more := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fails" {
			w.WriteHeader(http.StatusTeapot)
			_, _ = w.Write([]byte(`{"error":"no coffee"}`))
			return
		}
		for i := range 3 {
			fmt.Fprintf(w, "data: %d\n", i)
			w.(http.Flusher).Flush()
			select {
			case <-more:
			case <-r.Context().Done():
				return
			}
		}
	}))
	t.Cleanup(server.Close)
	m, ui := load(t, `
		crush.on("get.it", function(ev)
			local res, err = crush.http("`+server.URL+`" .. ev.path, { timeout = ev.timeout, on_body = function(chunk)
				crush.notify((chunk:gsub("\n", "")))
				if ev.fail then error("enough", 0) end
			end })
			if not res then ev.err = err return end
			ev.ok, ev.body = res.ok, res.body
		end)`)
	get := func(ev lua.Event) lua.Event { return m.Emit(t.Context(), "get.it", "", ev) }

	// Each part arrives before the next one is there, and the time for the
	// whole may be longer than the timeout.
	go func() {
		for i := range 3 {
			assert.Eventually(t, func() bool { return len(ui.Messages()) > i }, 30*time.Second, time.Millisecond)
			time.Sleep(800 * time.Millisecond)
			more <- struct{}{}
		}
	}()
	ev := get(lua.Event{"path": "/", "timeout": 2})
	require.Equal(t, lua.Event{"path": "/", "timeout": 2, "ok": true, "body": ""}, ev)
	require.Equal(t, []string{"data: 0", "data: 1", "data: 2"}, ui.Messages())

	require.Contains(t, get(lua.Event{"path": "/", "timeout": 0.1})["err"], "took longer than 100ms to answer")
	ev = get(lua.Event{"path": "/fails"})
	require.Equal(t, []any{false, `{"error":"no coffee"}`}, []any{ev["ok"], ev["body"]}, "what went wrong is not what the function waits for")
	get(lua.Event{"path": "/", "fail": true})
	ui.WaitMessages(t, "data: 0", "data: 1", "data: 2", "data: 0", "data: 0", "test: the get.it handler failed: enough")
}

func TestHTTPFailuresAreValues(t *testing.T) {
	t.Parallel()
	url := webServer(t)
	host := url[len("http://"):]
	for call, want := range map[string]string{
		`crush.http("` + url + `/slow?key=secret", { timeout = 0.05 })`: host + " took longer than 50ms to answer",
		`crush.http("` + url + `/big")`:                                 "the request to " + host + " failed: it is larger than 64 MiB",
		`crush.http("http://127.0.0.1:1/?key=secret")`:                  "the request to 127.0.0.1:1 failed: dial tcp",
		`crush.http("example.com?key=secret")`:                          `"example.com" is not a web address, which starts with http:// or https://`,
		`crush.http("file:///etc/passwd")`:                              "is not a web address",
		`crush.http("http://x", { method = "NO WAY" })`:                 `invalid method "NO WAY"`,
		`crush.http("http://x", { headers = { ["X-A"] = "a\nb" } })`:    "invalid header field value",
	} {
		ev := eval(t, t.TempDir(), `local res, message = `+call+` ev.failed, ev.message = res == nil, message`)
		require.Equal(t, true, ev["failed"], call)
		require.Contains(t, ev["message"], want, call)
		require.NotContains(t, ev["message"], "secret", call)
	}
}

func TestHTTPEndsWithThePlugin(t *testing.T) {
	t.Parallel()
	m, ui := loadIn(t, lua.Options{}, `crush.spawn(function()
		crush.notify("asking")
		crush.http("`+webServer(t)+`/slow", { timeout = 60 })
		crush.notify("answered")
	end)`)
	ui.WaitMessages(t, "asking")
	time.Sleep(20 * time.Millisecond)
	start := time.Now()
	m.Close()
	require.Less(t, time.Since(start), 30*time.Second)
	ui.WaitMessages(t, "asking")
}
