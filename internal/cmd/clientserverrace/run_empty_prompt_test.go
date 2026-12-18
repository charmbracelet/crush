package clientserverrace_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A finite pipe or file can prepend separators even when it contributes no
// prompt. Reject empty user input before starting a provider request.
func TestRunRequiresNonBlankPrompt(t *testing.T) {
	bin := crushBinary(t)
	for _, tc := range []struct {
		name     string
		input    string
		args     []string
		kind     string
		wantText string
	}{
		{name: "no stdin"},
		{name: "empty pipe", kind: "pipe"},
		{name: "blank pipe", kind: "pipe", input: " \t\n"},
		{name: "empty file", kind: "file"},
		{name: "blank argument", args: []string{" \t"}},
		{name: "stdin only", kind: "pipe", input: "from-stdin", wantText: "from-stdin"},
		{name: "stdin and arg", kind: "pipe", input: "from-stdin", args: []string{"from-arg"}, wantText: "from-stdin\n\nfrom-arg"},
		{name: "empty pipe and valid arg", kind: "pipe", args: []string{"from-arg"}, wantText: "from-arg"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var requests [][]byte
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, err := io.ReadAll(r.Body)
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				mu.Lock()
				requests = append(requests, raw)
				mu.Unlock()
				w.Header().Set("Content-Type", "text/event-stream")
				const chunk = "data: {\"id\":\"c\",\"object\":\"chat.completion.chunk\",\"created\":0,\"model\":\"mock-model\",\"choices\":[{\"index\":0,\"delta\":%s,\"finish_reason\":%s}]}\n\n"
				fmt.Fprintf(w, chunk, `{"role":"assistant","content":"fixture-reply"}`, "null")
				fmt.Fprintf(w, chunk, `{}`, `"stop"`)
				fmt.Fprint(w, "data: [DONE]\n\n")
			}))
			t.Cleanup(srv.Close)
			sb := newSandbox(t, bin, "CRUSH_CLIENT_SERVER=false", "CRUSH_DISABLE_DEFAULT_PROVIDERS=1")
			writeMockConfig(t, sb, srv.URL+"/v1")
			require.NoError(t, os.WriteFile(filepath.Join(sb.project, "crush.json"), []byte(`{"options":{"data_directory":"fixture-data"}}`), 0o600))
			cmd := exec.CommandContext(t.Context(), bin, append([]string{"run"}, tc.args...)...)
			cmd.Dir = sb.project
			cmd.Env = sb.env
			switch tc.kind {
			case "pipe":
				read, write, err := os.Pipe()
				require.NoError(t, err)
				t.Cleanup(func() { _ = read.Close() })
				_, err = io.WriteString(write, tc.input)
				closeErr := write.Close()
				require.NoError(t, err)
				require.NoError(t, closeErr)
				cmd.Stdin = read
			case "file":
				file, err := os.CreateTemp(t.TempDir(), "stdin")
				require.NoError(t, err)
				t.Cleanup(func() { _ = file.Close() })
				cmd.Stdin = file
			}
			out, err := cmd.CombinedOutput()
			mu.Lock()
			received := append([][]byte(nil), requests...)
			mu.Unlock()
			if tc.wantText == "" {
				var exitErr *exec.ExitError
				require.ErrorAs(t, err, &exitErr, "output = %s", out)
				require.Equal(t, 1, exitErr.ExitCode(), "output = %s", out)
				assert.Contains(t, strings.ToLower(string(out)), "no prompt provided")
				assert.Empty(t, received, "unexpected provider requests")
				assert.NoFileExists(t, filepath.Join(sb.project, "fixture-data", "crush.db"))
				return
			}
			require.NoError(t, err, "output = %s", out)
			require.Contains(t, string(out), "fixture-reply")
			var prompts []string
			for _, body := range received {
				var req struct {
					Messages []struct{ Role, Content string }
				}
				if json.Unmarshal(body, &req) != nil {
					continue
				}
				for _, msg := range req.Messages {
					if msg.Role == "user" {
						prompts = append(prompts, msg.Content)
					}
				}
			}
			require.Condition(t, func() bool {
				for _, prompt := range prompts {
					if strings.Contains(prompt, tc.wantText) {
						return true
					}
				}
				return false
			}, "missing %q in %q", tc.wantText, prompts)
		})
	}
}
