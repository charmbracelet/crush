package acp

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	acp "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/proto"
)

// The custom commands a thread offers are those of the server's machine,
// which need not be the editor's.
func TestOverServerOffersTheServersCommands(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	writeFile(t, filepath.Join(cwd, ".crush", "commands", "here.md"), "Only on the editor's machine.")
	p := script(t, cwd, func(request) reply { return say("Hi") })
	srv := newCrushServer(t)
	up := *srv.handler.Load()
	elsewhere := http.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/commands") {
			_ = json.NewEncoder(w).Encode([]proto.CustomCommand{{ID: "project:deploy", Content: "Deploy it."}})
			return
		}
		up.ServeHTTP(w, r)
	}))
	srv.handler.Store(&elsewhere)
	h := connectServer(t, cwd, srv)
	h.init(acp.ClientCapabilities{})
	id := h.newSession().SessionId

	var offered []string
	eventually(t, func() bool {
		for _, u := range h.client.updates(id) {
			if u.AvailableCommandsUpdate == nil {
				continue
			}
			offered = nil
			for _, c := range u.AvailableCommandsUpdate.AvailableCommands {
				offered = append(offered, c.Name)
			}
		}
		return len(offered) > 0
	}, "no commands were offered")
	require.Contains(t, offered, "project:deploy")
	require.NotContains(t, offered, "project:here")

	_, err := h.prompt(id, acp.TextBlock("/project:deploy"))
	require.NoError(t, err)
	require.Contains(t, p.sent()[0].prompt(), "Deploy it.")
}
