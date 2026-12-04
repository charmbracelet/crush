package cmd

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/db"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

func TestSessionSetupFromSubdirectoryUsesProjectDataDir(t *testing.T) {
	t.Setenv("CRUSH_GLOBAL_CONFIG", t.TempDir())
	t.Setenv("CRUSH_GLOBAL_DATA", t.TempDir())
	t.Setenv("CRUSH_DISABLE_PROVIDER_AUTO_UPDATE", "1")

	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	gitInit := exec.CommandContext(t.Context(), "git", "init", "-q")
	gitInit.Dir = root
	require.NoError(t, gitInit.Run())
	require.NoError(t, os.Mkdir(filepath.Join(root, ".crush"), 0o700))
	sub := filepath.Join(root, "sub")
	require.NoError(t, os.Mkdir(sub, 0o755))
	t.Chdir(sub)

	sessionListCmd.SetContext(t.Context())
	_, svc, cleanup, err := sessionSetup(sessionListCmd)
	require.NoError(t, err)
	defer cleanup()

	require.Equal(t, filepath.Join(root, ".crush"), svc.Config().Options.DataDirectory)
	require.NoDirExists(t, filepath.Join(sub, ".crush"))
}

// TestUseClientServer_HostFlag covers --host being ignored unless
// CRUSH_CLIENT_SERVER was set too: naming a server must connect to it.
func TestUseClientServer_HostFlag(t *testing.T) {
	t.Setenv("CRUSH_CLIENT_SERVER", "")

	useServer := func(args ...string) bool {
		var use bool
		root := &cobra.Command{Use: "crush"}
		root.PersistentFlags().String("host", "", "")
		root.AddCommand(&cobra.Command{
			Use: "sub",
			Run: func(cmd *cobra.Command, _ []string) { use = useClientServer(cmd) },
		})
		root.SetArgs(append([]string{"sub"}, args...))
		require.NoError(t, root.Execute())
		return use
	}

	require.False(t, useServer(), "without --host or CRUSH_CLIENT_SERVER Crush must run locally")
	require.True(t, useServer("--host", "tcp://127.0.0.1:1"), "--host must connect to the server it names")
	t.Setenv("CRUSH_CLIENT_SERVER", "1")
	require.True(t, useServer(), "CRUSH_CLIENT_SERVER must connect to the default server")
}

// TestSessionList_ClientServerModeAsksServer covers the session commands
// reading the local database even in client/server mode, which shows the
// wrong sessions when the server runs elsewhere.
func TestSessionList_ClientServerModeAsksServer(t *testing.T) {
	if os.Getenv(childTestEnv) == "1" {
		listSessionsOnServer(t, os.Getenv("CRUSH_TEST_PROJECT"), os.Getenv("CRUSH_TEST_DATA_DIR"))
		return
	}
	t.Parallel()

	runChildTest(t,
		"CRUSH_CLIENT_SERVER=1",
		"CRUSH_CACHE_DIR="+t.TempDir(),
		"CRUSH_GLOBAL_CONFIG="+t.TempDir(),
		"CRUSH_GLOBAL_DATA="+t.TempDir(),
		"CRUSH_DISABLE_PROVIDER_AUTO_UPDATE=1",
		"CRUSH_DISABLE_METRICS=1",
		"CRUSH_TEST_DATA_DIR="+t.TempDir(),
		"CRUSH_TEST_PROJECT="+t.TempDir(),
	)
}

// TestSessionList_ConfigOptionAsksServer covers the session commands
// ignoring options.experimental.client_server, which puts the TUI and
// `crush run` in client/server mode.
func TestSessionList_ConfigOptionAsksServer(t *testing.T) {
	if os.Getenv(childTestEnv) == "1" {
		project := os.Getenv("CRUSH_TEST_PROJECT")
		require.NoError(t, os.WriteFile(filepath.Join(project, "crush.json"),
			[]byte(`{"options": {"experimental": {"client_server": true}}}`), 0o644))
		listSessionsOnServer(t, project, os.Getenv("CRUSH_TEST_DATA_DIR"))
		return
	}
	t.Parallel()

	runChildTest(t,
		"CRUSH_CLIENT_SERVER=",
		"CRUSH_CACHE_DIR="+t.TempDir(),
		"CRUSH_GLOBAL_CONFIG="+t.TempDir(),
		"CRUSH_GLOBAL_DATA="+t.TempDir(),
		"CRUSH_DISABLE_PROVIDER_AUTO_UPDATE=1",
		"CRUSH_DISABLE_METRICS=1",
		"CRUSH_TEST_DATA_DIR="+t.TempDir(),
		"CRUSH_TEST_PROJECT="+t.TempDir(),
	)
}

// listSessionsOnServer runs `crush session list --json` from project
// against a fake server that hosts one session. The project comes from the
// parent test: the command changes into it, and Windows cannot remove a
// directory a process is still in.
func listSessionsOnServer(t *testing.T, project, dataDir string) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/health", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("POST /v1/workspaces", func(w http.ResponseWriter, _ *http.Request) {
		require.NoError(t, json.NewEncoder(w).Encode(proto.Workspace{
			ID:     "ws",
			Config: &config.Config{Options: &config.Options{DataDirectory: dataDir}},
		}))
	})
	mux.HandleFunc("GET /v1/workspaces/ws/sessions", func(w http.ResponseWriter, _ *http.Request) {
		require.NoError(t, json.NewEncoder(w).Encode([]proto.Session{
			{ID: "from-server", Title: "Session on the server"},
		}))
	})
	mux.HandleFunc("DELETE /v1/clients/{id}", func(http.ResponseWriter, *http.Request) {})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	clientHost = "tcp://" + u.Host

	cmd := &cobra.Command{}
	cmd.Flags().Bool("debug", false, "")
	cmd.Flags().String("data-dir", "", "")
	cmd.Flags().String("cwd", project, "")
	cmd.SetContext(t.Context())
	var out bytes.Buffer
	cmd.SetOut(&out)
	sessionListJSON = true

	require.NoError(t, runSessionList(cmd, nil))
	require.Contains(t, out.String(), "Session on the server",
		"in client/server mode sessions must come from the server")
}

// Session JSON is consumed by other tools; parts persisted and rendered by
// the TUI must not become unexplained "unknown" entries in the transcript.
func TestSessionShowJSONIncludesPersistedShellAndReports(t *testing.T) {
	ctx := t.Context()
	project, dataDir := t.TempDir(), t.TempDir()
	t.Chdir(project)
	t.Setenv("CRUSH_CLIENT_SERVER", "")
	t.Setenv("CRUSH_GLOBAL_CONFIG", t.TempDir())
	t.Setenv("CRUSH_GLOBAL_DATA", t.TempDir())
	t.Setenv("CRUSH_CACHE_DIR", t.TempDir())
	t.Setenv("CRUSH_DISABLE_PROVIDER_AUTO_UPDATE", "1")
	t.Setenv("CRUSH_DISABLE_METRICS", "1")

	conn, err := db.Connect(ctx, dataDir)
	require.NoError(t, err)
	queries := db.New(conn)
	sess, err := session.NewService(queries, conn).Create(ctx, "JSON transcript")
	require.NoError(t, err)
	messages := message.NewService(queries)
	require.NoError(t, shell.PersistOutput(ctx, messages, sess.ID, "printf demo", "demo\n", 0, dataDir))
	stored, err := messages.List(ctx, sess.ID)
	require.NoError(t, err)
	require.Len(t, stored, 1)
	reports, err := messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role: message.User,
		Parts: []message.ContentPart{
			message.TextContent{Text: "control"},
			message.SubAgentReport{Label: "reader", Output: "finished\n", Model: "example/model"},
			message.SubAgentReport{Label: "build", Output: "failed", Failed: true, Job: "job-1", MidTurn: true},
		},
	})
	require.NoError(t, err)
	require.NoError(t, db.Release(dataDir))

	cmd := &cobra.Command{Use: "show <id>", Args: cobra.ExactArgs(1), RunE: runSessionShow}
	cmd.Flags().String("data-dir", dataDir, "")
	cmd.Flags().String("cwd", project, "")
	prev := sessionShowJSON
	cmd.Flags().BoolVar(&sessionShowJSON, "json", false, "")
	t.Cleanup(func() { sessionShowJSON = prev })
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--json", sess.ID})
	require.NoError(t, cmd.ExecuteContext(ctx))

	var result struct {
		Messages []struct {
			ID    string
			Parts []json.RawMessage
		}
	}
	require.NoError(t, json.Unmarshal(out.Bytes(), &result))
	require.Len(t, result.Messages, 2)
	byID := make(map[string][]json.RawMessage)
	for _, msg := range result.Messages {
		byID[msg.ID] = msg.Parts
	}

	shellParts, reportParts := byID[stored[0].ID], byID[reports.ID]
	require.Len(t, shellParts, 2)
	require.Len(t, reportParts, 4)
	t.Run("shell command", func(t *testing.T) {
		require.JSONEq(t, `{"type":"shell_command","shell_command":{"command":"printf demo","output":"demo\n","exit_code":0}}`, string(shellParts[0]))
	})
	t.Run("existing parts", func(t *testing.T) {
		require.JSONEq(t, `{"type":"text","text":"control"}`, string(reportParts[0]))
		require.JSONEq(t, `{"type":"finish","reason":"stop"}`, string(shellParts[1]))
	})
	t.Run("subagent report", func(t *testing.T) {
		require.JSONEq(t, `{"type":"subagent_report","subagent_report":{"label":"reader","output":"finished\n","model":"example/model"}}`, string(reportParts[1]))
	})
	t.Run("background job report", func(t *testing.T) {
		require.JSONEq(t, `{"type":"subagent_report","subagent_report":{"label":"build","output":"failed","failed":true,"job":"job-1","mid_turn":true}}`, string(reportParts[2]))
	})
}
