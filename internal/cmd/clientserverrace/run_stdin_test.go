package clientserverrace_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRunPromptStdin(t *testing.T) {
	bin := crushBinary(t)
	const (
		piped = "piped context"
		arg   = "explicit prompt"
	)
	for _, tt := range []struct {
		name     string
		noStdin  bool
		wantText string // JSON-encoded prompt text, without the surrounding quotes.
	}{
		{name: "ignore open pipe", noStdin: true, wantText: arg},
		{name: "prepend by default", wantText: piped + `\n\n` + arg},
	} {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				request := string(body)
				if !strings.Contains(request, "Generate a concise title") &&
					(!strings.Contains(request, tt.wantText) || tt.noStdin && strings.Contains(request, piped)) {
					http.Error(w, "wrong prompt sent to the model", http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, `data: {"id":"c","object":"chat.completion.chunk","model":"mock-model","choices":[{"index":0,"delta":{"role":"assistant","content":"Prompt answered."}}]}

data: {"id":"c","object":"chat.completion.chunk","model":"mock-model","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}

data: [DONE]

`)
			}))
			t.Cleanup(srv.Close)
			sb := newSandbox(t, bin, "CRUSH_CLIENT_SERVER=false", "CRUSH_DISABLE_DEFAULT_PROVIDERS=1")
			writeMockConfig(t, sb, srv.URL+"/v1")

			stdin, writer, err := os.Pipe()
			require.NoError(t, err)
			defer stdin.Close()
			defer writer.Close()
			_, err = writer.WriteString(piped)
			require.NoError(t, err)

			args := []string{"--cwd", sb.project, "run", "--quiet"}
			if tt.noStdin {
				// Keep the writer open: reading stdin would block waiting for EOF.
				args = append(args, "--no-stdin")
			} else {
				require.NoError(t, writer.Close())
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bin, append(args, arg)...)
			cmd.Stdin = stdin
			cmd.Env = sb.env
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", out)
			require.Contains(t, string(out), "Prompt answered.")
		})
	}
}
