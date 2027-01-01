package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy/v2"
	fantasyagent "charm.land/fantasy/v2/agent"
	"charm.land/fantasy/v2/api/chatcompletions"
	"charm.land/fantasy/v2/fantasytest"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	_ "github.com/joho/godotenv/autoload"
)

func TestMain(m *testing.M) {
	slog.SetLogLoggerLevel(slog.LevelError)
	os.Exit(runIsolated(m))
}

var modelPairs = []modelPair{
	{name: "prism-flash"},
}

// toolCallPart scripts a tool call. The Fake fills in a unique call ID.
func toolCallPart(name, input string) fantasy.Part {
	return fantasy.ToolCallPart(fantasy.ToolCall{Name: name, Input: []byte(input)})
}

// toolCallTurn scripts one model turn that calls a single tool.
func toolCallTurn(name, input string) fantasytest.Turn {
	return fantasytest.Turn{Parts: []fantasy.Part{toolCallPart(name, input)}}
}

// textTurn scripts one model turn that answers with text.
func textTurn(text string) fantasytest.Turn {
	return fantasytest.Turn{Parts: []fantasy.Part{fantasy.TextPart(text)}}
}

func setupAgent(t *testing.T, pair modelPair, turns []fantasytest.Turn, client *http.Client) (SessionAgent, fakeEnv) {
	t.Helper()
	large := &fantasytest.Fake{Turns: turns}
	// Titles run on the small model in the background. A scripted model
	// there would race the turn for the Fake's turns, so the title model
	// is a separate in-process fake.
	small := textModel("title")
	env := testEnv(t)

	createSimpleGoProject(t, env.workingDir)
	agent, err := coderAgent(env, large, small, "hyper", pair.name, client)
	require.NoError(t, err)
	return agent, env
}

// roundTripFunc adapts a function to an http.RoundTripper.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestCoderAgent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("skipping on windows for now")
	}

	for _, pair := range modelPairs {
		t.Run(pair.name, func(t *testing.T) {
			t.Run("simple test", func(t *testing.T) {
				agent, env := setupAgent(t, pair, []fantasytest.Turn{
					textTurn("Hello! How can I help?"),
				}, nil)

				session, err := env.sessions.Create(t.Context(), "New Session")
				require.NoError(t, err)

				res, err := agent.Run(t.Context(), SessionAgentCall{
					Prompt:          "Hello",
					SessionID:       session.ID,
					MaxOutputTokens: 10000,
				})
				require.NoError(t, err)
				assert.NotNil(t, res)

				msgs, err := env.messages.List(t.Context(), session.ID)
				require.NoError(t, err)
				// Should have the agent and user message
				assert.Equal(t, len(msgs), 2)
			})
			t.Run("read a file", func(t *testing.T) {
				agent, env := setupAgent(t, pair, []fantasytest.Turn{
					toolCallTurn(tools.GlobToolName, `{"pattern":"**/go.mod"}`),
					toolCallTurn(tools.ViewToolName, `{"file_path":"go.mod"}`),
					textTurn("go.mod declares module example.com/testproject."),
				}, nil)

				session, err := env.sessions.Create(t.Context(), "New Session")
				require.NoError(t, err)
				res, err := agent.Run(t.Context(), SessionAgentCall{
					Prompt:          "Read the go mod",
					SessionID:       session.ID,
					MaxOutputTokens: 10000,
				})

				require.NoError(t, err)
				assert.NotNil(t, res)

				msgs, err := env.messages.List(t.Context(), session.ID)
				require.NoError(t, err)
				foundFile := false
				var tcID string
			out:
				for _, msg := range msgs {
					if msg.Role == message.Assistant {
						for _, tc := range msg.ToolCalls() {
							if tc.Name == tools.ViewToolName {
								tcID = tc.ID
							}
						}
					}
					if msg.Role == message.Tool {
						for _, tr := range msg.ToolResults() {
							if tr.ToolCallID == tcID {
								if strings.Contains(tr.Content, "module example.com/testproject") {
									foundFile = true
									break out
								}
							}
						}
					}
				}
				require.True(t, foundFile)
			})
			t.Run("update a file", func(t *testing.T) {
				agent, env := setupAgent(t, pair, []fantasytest.Turn{
					toolCallTurn(tools.ViewToolName, `{"file_path":"main.go"}`),
					toolCallTurn(tools.EditToolName, `{"file_path":"main.go","old_string":"\tfmt.Println(\"Hello, World!\")","new_string":"\tfmt.Println(\"hello from crush\")"}`),
					textTurn("Updated main.go to print hello from crush."),
				}, nil)

				session, err := env.sessions.Create(t.Context(), "New Session")
				require.NoError(t, err)

				res, err := agent.Run(t.Context(), SessionAgentCall{
					Prompt:          "update the main.go file by changing the print to say hello from crush",
					SessionID:       session.ID,
					MaxOutputTokens: 10000,
				})
				require.NoError(t, err)
				assert.NotNil(t, res)

				msgs, err := env.messages.List(t.Context(), session.ID)
				require.NoError(t, err)

				foundRead := false
				foundWrite := false
				var readTCID, writeTCID string

				for _, msg := range msgs {
					if msg.Role == message.Assistant {
						for _, tc := range msg.ToolCalls() {
							if tc.Name == tools.ViewToolName {
								readTCID = tc.ID
							}
							if tc.Name == tools.EditToolName || tc.Name == tools.WriteToolName {
								writeTCID = tc.ID
							}
						}
					}
					if msg.Role == message.Tool {
						for _, tr := range msg.ToolResults() {
							if tr.ToolCallID == readTCID {
								foundRead = true
							}
							if tr.ToolCallID == writeTCID {
								foundWrite = true
							}
						}
					}
				}

				require.True(t, foundRead, "Expected to find a read operation")
				require.True(t, foundWrite, "Expected to find a write operation")

				mainGoPath := filepath.Join(env.workingDir, "main.go")
				content, err := os.ReadFile(mainGoPath)
				require.NoError(t, err)
				require.Contains(t, strings.ToLower(string(content)), "hello from crush")
			})
			t.Run("multiedit tool", func(t *testing.T) {
				agent, env := setupAgent(t, pair, []fantasytest.Turn{
					toolCallTurn(tools.ViewToolName, `{"file_path":"main.go"}`),
					toolCallTurn(tools.EditToolName, `{"file_path":"main.go","edits":[{"old_string":"\tfmt.Println(\"Hello, World!\")","new_string":"\tfmt.Println(\"Hello, Crush!\")"},{"old_string":"\tfmt.Println(\"Hello, Crush!\")","new_string":"\t// Greeting\n\tfmt.Println(\"Hello, Crush!\")"}]}`),
					textTurn("Applied both edits to main.go."),
				}, nil)

				session, err := env.sessions.Create(t.Context(), "New Session")
				require.NoError(t, err)

				res, err := agent.Run(t.Context(), SessionAgentCall{
					Prompt:          "use multiedit to change the greeting to Hello, Crush! and add a comment above it",
					SessionID:       session.ID,
					MaxOutputTokens: 10000,
				})
				require.NoError(t, err)
				assert.NotNil(t, res)

				msgs, err := env.messages.List(t.Context(), session.ID)
				require.NoError(t, err)

				foundEdit := false
				var editTCID string
				for _, msg := range msgs {
					if msg.Role == message.Assistant {
						for _, tc := range msg.ToolCalls() {
							if tc.Name == tools.EditToolName {
								editTCID = tc.ID
							}
						}
					}
					if msg.Role == message.Tool {
						for _, tr := range msg.ToolResults() {
							if tr.ToolCallID == editTCID {
								foundEdit = true
								require.False(t, tr.IsError, "Expected multiedit to succeed: %s", tr.Content)
							}
						}
					}
				}
				require.True(t, foundEdit, "Expected to find an edit operation")

				mainGoPath := filepath.Join(env.workingDir, "main.go")
				content, err := os.ReadFile(mainGoPath)
				require.NoError(t, err)
				require.Contains(t, string(content), "// Greeting")
				require.Contains(t, string(content), `fmt.Println("Hello, Crush!")`)
			})
			t.Run("bash tool", func(t *testing.T) {
				agent, env := setupAgent(t, pair, []fantasytest.Turn{
					toolCallTurn(tools.BashToolName, `{"command":"printf 'hello bash' > test.txt","description":"Create test.txt with hello bash"}`),
					textTurn("Created test.txt with hello bash."),
				}, nil)

				session, err := env.sessions.Create(t.Context(), "New Session")
				require.NoError(t, err)

				res, err := agent.Run(t.Context(), SessionAgentCall{
					Prompt:          "use bash to create a file named test.txt with content 'hello bash'. do not print its timestamp",
					SessionID:       session.ID,
					MaxOutputTokens: 10000,
				})
				require.NoError(t, err)
				assert.NotNil(t, res)

				msgs, err := env.messages.List(t.Context(), session.ID)
				require.NoError(t, err)

				foundBash := false
				var bashTCID string

				for _, msg := range msgs {
					if msg.Role == message.Assistant {
						for _, tc := range msg.ToolCalls() {
							if tc.Name == tools.BashToolName {
								bashTCID = tc.ID
							}
						}
					}
					if msg.Role == message.Tool {
						for _, tr := range msg.ToolResults() {
							if tr.ToolCallID == bashTCID {
								foundBash = true
							}
						}
					}
				}

				require.True(t, foundBash, "Expected to find a bash operation")

				testFilePath := filepath.Join(env.workingDir, "test.txt")
				content, err := os.ReadFile(testFilePath)
				require.NoError(t, err)
				require.Contains(t, string(content), "hello bash")
			})
			t.Run("fetch tool", func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "text/html; charset=utf-8")
					_, _ = io.WriteString(w, `<html><body><h1>Example</h1><p>Hello John Doe</p></body></html>`)
				}))
				defer srv.Close()

				agent, env := setupAgent(t, pair, []fantasytest.Turn{
					toolCallTurn(tools.FetchToolName, fmt.Sprintf(`{"url":%q,"format":"text"}`, srv.URL)),
					textTurn("Yes, the page contains John Doe."),
				}, nil)

				session, err := env.sessions.Create(t.Context(), "New Session")
				require.NoError(t, err)

				res, err := agent.Run(t.Context(), SessionAgentCall{
					Prompt:          fmt.Sprintf("fetch the content from %s and tell me if it contains the word 'John Doe'", srv.URL),
					SessionID:       session.ID,
					MaxOutputTokens: 10000,
				})
				require.NoError(t, err)
				assert.NotNil(t, res)

				msgs, err := env.messages.List(t.Context(), session.ID)
				require.NoError(t, err)

				foundFetch := false
				var fetchTCID string

				for _, msg := range msgs {
					if msg.Role == message.Assistant {
						for _, tc := range msg.ToolCalls() {
							if tc.Name == tools.FetchToolName {
								fetchTCID = tc.ID
							}
						}
					}
					if msg.Role == message.Tool {
						for _, tr := range msg.ToolResults() {
							if tr.ToolCallID == fetchTCID {
								foundFetch = true
								require.False(t, tr.IsError, "Expected fetch to succeed: %s", tr.Content)
								require.Contains(t, tr.Content, "John Doe")
							}
						}
					}
				}

				require.True(t, foundFetch, "Expected to find a fetch operation")
			})
			t.Run("glob tool", func(t *testing.T) {
				agent, env := setupAgent(t, pair, []fantasytest.Turn{
					toolCallTurn(tools.GlobToolName, `{"pattern":"**/*.go"}`),
					textTurn("main.go is the only Go file."),
				}, nil)

				session, err := env.sessions.Create(t.Context(), "New Session")
				require.NoError(t, err)

				res, err := agent.Run(t.Context(), SessionAgentCall{
					Prompt:          "use glob to find all .go files in the current directory",
					SessionID:       session.ID,
					MaxOutputTokens: 10000,
				})
				require.NoError(t, err)
				assert.NotNil(t, res)

				msgs, err := env.messages.List(t.Context(), session.ID)
				require.NoError(t, err)

				foundGlob := false
				var globTCID string

				for _, msg := range msgs {
					if msg.Role == message.Assistant {
						for _, tc := range msg.ToolCalls() {
							if tc.Name == tools.GlobToolName {
								globTCID = tc.ID
							}
						}
					}
					if msg.Role == message.Tool {
						for _, tr := range msg.ToolResults() {
							if tr.ToolCallID == globTCID {
								foundGlob = true
								require.Contains(t, tr.Content, "main.go", "Expected glob to find main.go")
							}
						}
					}
				}

				require.True(t, foundGlob, "Expected to find a glob operation")
			})
			t.Run("grep tool", func(t *testing.T) {
				agent, env := setupAgent(t, pair, []fantasytest.Turn{
					toolCallTurn(tools.GrepToolName, `{"pattern":"package","include":"*.go","literal_text":true}`),
					textTurn("main.go declares package main."),
				}, nil)

				session, err := env.sessions.Create(t.Context(), "New Session")
				require.NoError(t, err)

				res, err := agent.Run(t.Context(), SessionAgentCall{
					Prompt:          "use grep to search for the word 'package' in go files",
					SessionID:       session.ID,
					MaxOutputTokens: 10000,
				})
				require.NoError(t, err)
				assert.NotNil(t, res)

				msgs, err := env.messages.List(t.Context(), session.ID)
				require.NoError(t, err)

				foundGrep := false
				var grepTCID string

				for _, msg := range msgs {
					if msg.Role == message.Assistant {
						for _, tc := range msg.ToolCalls() {
							if tc.Name == tools.GrepToolName {
								grepTCID = tc.ID
							}
						}
					}
					if msg.Role == message.Tool {
						for _, tr := range msg.ToolResults() {
							if tr.ToolCallID == grepTCID {
								foundGrep = true
								require.Contains(t, tr.Content, "main.go", "Expected grep to find main.go")
							}
						}
					}
				}

				require.True(t, foundGrep, "Expected to find a grep operation")
			})
			t.Run("ls tool", func(t *testing.T) {
				agent, env := setupAgent(t, pair, []fantasytest.Turn{
					toolCallTurn(tools.LSToolName, `{}`),
					textTurn("The directory contains go.mod and main.go."),
				}, nil)

				session, err := env.sessions.Create(t.Context(), "New Session")
				require.NoError(t, err)

				res, err := agent.Run(t.Context(), SessionAgentCall{
					Prompt:          "use ls to list the files in the current directory",
					SessionID:       session.ID,
					MaxOutputTokens: 10000,
				})
				require.NoError(t, err)
				assert.NotNil(t, res)

				msgs, err := env.messages.List(t.Context(), session.ID)
				require.NoError(t, err)

				foundLS := false
				var lsTCID string

				for _, msg := range msgs {
					if msg.Role == message.Assistant {
						for _, tc := range msg.ToolCalls() {
							if tc.Name == tools.LSToolName {
								lsTCID = tc.ID
							}
						}
					}
					if msg.Role == message.Tool {
						for _, tr := range msg.ToolResults() {
							if tr.ToolCallID == lsTCID {
								foundLS = true
								require.Contains(t, tr.Content, "main.go", "Expected ls to list main.go")
								require.Contains(t, tr.Content, "go.mod", "Expected ls to list go.mod")
							}
						}
					}
				}

				require.True(t, foundLS, "Expected to find an ls operation")
			})
			t.Run("sourcegraph tool", func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, `{"data":{"search":{"results":{"matchCount":1,"resultCount":1,"limitHit":false,"results":[{"__typename":"FileMatch","repository":{"name":"github.com/example/demo"},"file":{"path":"main.go","url":"https://sourcegraph.com/github.com/example/demo/-/blob/main.go","content":"package main\n\nfunc main() {}\n"},"lineMatches":[{"preview":"func main() {}","lineNumber":3,"offsetAndLengths":[[0,9]]}]}]}}}}`)
				}))
				defer srv.Close()
				srvURL, err := url.Parse(srv.URL)
				require.NoError(t, err)
				// The sourcegraph tool targets sourcegraph.com; point its
				// client at the local test server instead of the network.
				client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					clone := r.Clone(r.Context())
					clone.URL.Scheme = srvURL.Scheme
					clone.URL.Host = srvURL.Host
					clone.Host = srvURL.Host
					return http.DefaultTransport.RoundTrip(clone)
				})}

				agent, env := setupAgent(t, pair, []fantasytest.Turn{
					toolCallTurn(tools.SourcegraphToolName, `{"query":"lang:go ^func main","count":10}`),
					textTurn("Found func main in Go repositories."),
				}, client)

				session, err := env.sessions.Create(t.Context(), "New Session")
				require.NoError(t, err)

				res, err := agent.Run(t.Context(), SessionAgentCall{
					Prompt:          "use sourcegraph to search for 'func main' in Go repositories",
					SessionID:       session.ID,
					MaxOutputTokens: 10000,
				})
				require.NoError(t, err)
				assert.NotNil(t, res)

				msgs, err := env.messages.List(t.Context(), session.ID)
				require.NoError(t, err)

				foundSourcegraph := false
				var sourcegraphTCID string

				for _, msg := range msgs {
					if msg.Role == message.Assistant {
						for _, tc := range msg.ToolCalls() {
							if tc.Name == tools.SourcegraphToolName {
								sourcegraphTCID = tc.ID
							}
						}
					}
					if msg.Role == message.Tool {
						for _, tr := range msg.ToolResults() {
							if tr.ToolCallID == sourcegraphTCID {
								foundSourcegraph = true
								require.False(t, tr.IsError, "Expected sourcegraph to succeed: %s", tr.Content)
								require.Contains(t, tr.Content, "func main")
							}
						}
					}
				}

				require.True(t, foundSourcegraph, "Expected to find a sourcegraph operation")
			})
			t.Run("write tool", func(t *testing.T) {
				agent, env := setupAgent(t, pair, []fantasytest.Turn{
					toolCallTurn(tools.WriteToolName, `{"file_path":"config.json","content":"{\"name\": \"test\", \"version\": \"1.0.0\"}"}`),
					textTurn("Created config.json."),
				}, nil)

				session, err := env.sessions.Create(t.Context(), "New Session")
				require.NoError(t, err)

				res, err := agent.Run(t.Context(), SessionAgentCall{
					Prompt:          "use write to create a new file called config.json with content '{\"name\": \"test\", \"version\": \"1.0.0\"}'",
					SessionID:       session.ID,
					MaxOutputTokens: 10000,
				})
				require.NoError(t, err)
				assert.NotNil(t, res)

				msgs, err := env.messages.List(t.Context(), session.ID)
				require.NoError(t, err)

				foundWrite := false
				var writeTCID string

				for _, msg := range msgs {
					if msg.Role == message.Assistant {
						for _, tc := range msg.ToolCalls() {
							if tc.Name == tools.WriteToolName {
								writeTCID = tc.ID
							}
						}
					}
					if msg.Role == message.Tool {
						for _, tr := range msg.ToolResults() {
							if tr.ToolCallID == writeTCID {
								foundWrite = true
							}
						}
					}
				}

				require.True(t, foundWrite, "Expected to find a write operation")

				configPath := filepath.Join(env.workingDir, "config.json")
				content, err := os.ReadFile(configPath)
				require.NoError(t, err)
				require.Contains(t, string(content), "test", "Expected config.json to contain 'test'")
				require.Contains(t, string(content), "1.0.0", "Expected config.json to contain '1.0.0'")
			})
			t.Run("parallel tool calls", func(t *testing.T) {
				agent, env := setupAgent(t, pair, []fantasytest.Turn{
					{Parts: []fantasy.Part{
						toolCallPart(tools.GlobToolName, `{"pattern":"**/*.go"}`),
						toolCallPart(tools.LSToolName, `{}`),
					}},
					textTurn("Here are the Go files and the directory listing."),
				}, nil)

				session, err := env.sessions.Create(t.Context(), "New Session")
				require.NoError(t, err)

				res, err := agent.Run(t.Context(), SessionAgentCall{
					Prompt:          "use glob to find all .go files and use ls to list the current directory, it is very important that you run both tool calls in parallel",
					SessionID:       session.ID,
					MaxOutputTokens: 10000,
				})
				require.NoError(t, err)
				assert.NotNil(t, res)

				msgs, err := env.messages.List(t.Context(), session.ID)
				require.NoError(t, err)

				var assistantMsg *message.Message
				var toolMsgs []message.Message

				for _, msg := range msgs {
					if msg.Role == message.Assistant && len(msg.ToolCalls()) > 0 {
						assistantMsg = &msg
					}
					if msg.Role == message.Tool {
						toolMsgs = append(toolMsgs, msg)
					}
				}

				require.NotNil(t, assistantMsg, "Expected to find an assistant message with tool calls")
				require.NotNil(t, toolMsgs, "Expected to find a tool message")

				toolCalls := assistantMsg.ToolCalls()
				require.GreaterOrEqual(t, len(toolCalls), 2, "Expected at least 2 tool calls in parallel")

				foundGlob := false
				foundLS := false
				var globTCID, lsTCID string

				for _, tc := range toolCalls {
					if tc.Name == tools.GlobToolName {
						foundGlob = true
						globTCID = tc.ID
					}
					if tc.Name == tools.LSToolName {
						foundLS = true
						lsTCID = tc.ID
					}
				}

				require.True(t, foundGlob, "Expected to find a glob tool call")
				require.True(t, foundLS, "Expected to find an ls tool call")

				require.GreaterOrEqual(t, len(toolMsgs), 2, "Expected at least 2 tool results in the same message")

				foundGlobResult := false
				foundLSResult := false

				for _, msg := range toolMsgs {
					for _, tr := range msg.ToolResults() {
						if tr.ToolCallID == globTCID {
							foundGlobResult = true
							require.Contains(t, tr.Content, "main.go", "Expected glob result to contain main.go")
							require.False(t, tr.IsError, "Expected glob result to not be an error")
						}
						if tr.ToolCallID == lsTCID {
							foundLSResult = true
							require.Contains(t, tr.Content, "main.go", "Expected ls result to contain main.go")
							require.False(t, tr.IsError, "Expected ls result to not be an error")
						}
					}
				}

				require.True(t, foundGlobResult, "Expected to find glob tool result")
				require.True(t, foundLSResult, "Expected to find ls tool result")
			})
		})
	}
}

func makeTestTodos(n int) []session.Todo {
	todos := make([]session.Todo, n)
	for i := range n {
		todos[i] = session.Todo{
			Status:  session.TodoStatusPending,
			Content: fmt.Sprintf("Task %d: Implement feature with some description that makes it realistic", i),
		}
	}
	return todos
}

func BenchmarkBuildSummaryPrompt(b *testing.B) {
	cases := []struct {
		name     string
		numTodos int
	}{
		{"0todos", 0},
		{"5todos", 5},
		{"10todos", 10},
		{"50todos", 50},
	}

	for _, tc := range cases {
		todos := makeTestTodos(tc.numTodos)

		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				_ = buildSummaryPrompt(todos, "", "", "", "")
			}
		})
	}
}

func TestPreparePrompt_FiltersImageAttachments(t *testing.T) {
	env := testEnv(t)
	sa := testSessionAgent(env, nil, nil, "test prompt")
	agent := sa.(*sessionAgent)

	ctx := t.Context()
	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)

	// User message with text, a text attachment, and an image attachment.
	_, err = env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role: message.User,
		Parts: []message.ContentPart{
			message.TextContent{Text: "hello world"},
			message.BinaryContent{Path: "notes.txt", MIMEType: "text/plain", Data: []byte("important notes")},
			message.BinaryContent{Path: "image.png", MIMEType: "image/png", Data: []byte("fake-image-data")},
		},
	})
	require.NoError(t, err)

	msgs, err := env.messages.List(ctx, sess.ID)
	require.NoError(t, err)

	// New-turn image attachment (not yet stored in the DB).
	imageAtt := message.Attachment{
		FileName: "screenshot.png",
		MimeType: "image/png",
		Content:  []byte("fake-screenshot"),
	}

	// When supportsImages is false, image attachments should be stripped
	// from history AND from the files list.
	history, files := agent.preparePrompt(msgs, false, false, imageAtt)
	require.Len(t, history, 1)
	require.Len(t, history[0].Parts, 1)
	text := history[0].Parts[0]
	require.Equal(t, fantasy.PartText, text.Kind)
	require.Contains(t, text.Text, "hello world")
	require.Contains(t, text.Text, "important notes")
	require.Empty(t, files, "image files should be excluded when model does not support images")

	// When supportsImages is true, image attachments should remain in
	// history and be included in the files list.
	history, files = agent.preparePrompt(msgs, true, false, imageAtt)
	require.Len(t, history, 1)
	require.Len(t, history[0].Parts, 2)
	text = history[0].Parts[0]
	require.Equal(t, fantasy.PartText, text.Kind)
	require.Contains(t, text.Text, "hello world")
	file := history[0].Parts[1]
	require.Equal(t, fantasy.PartFile, file.Kind)
	require.NotNil(t, file.File)
	require.Equal(t, "image.png", file.File.Name)
	require.Len(t, files, 1, "new-turn image attachment should be included when model supports images")
	require.Equal(t, "screenshot.png", files[0].File.Name)
}

func TestPreparePrompt_FiltersAudioAttachments(t *testing.T) {
	env := testEnv(t)
	sa := testSessionAgent(env, nil, nil, "test prompt")
	agent := sa.(*sessionAgent)

	ctx := t.Context()
	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)

	msgs, err := env.messages.List(ctx, sess.ID)
	require.NoError(t, err)

	audioAtt := message.Attachment{
		FileName: "voice-note.mp3",
		MimeType: "audio/mpeg",
		Content:  []byte("fake-audio"),
	}

	// When supportsAudio is false, audio attachments should be dropped from
	// the files list.
	_, files := agent.preparePrompt(msgs, false, false, audioAtt)
	require.Empty(t, files, "audio files should be excluded when model does not support audio")

	// Vision support alone must not forward audio attachments.
	_, files = agent.preparePrompt(msgs, true, false, audioAtt)
	require.Empty(t, files, "audio files should be excluded when model only supports images")

	// When supportsAudio is true, audio attachments are included.
	_, files = agent.preparePrompt(msgs, false, true, audioAtt)
	require.Len(t, files, 1, "audio attachment should be included when model supports audio")
	require.Equal(t, "voice-note.mp3", files[0].File.Name)
}

func TestCreateUserMessage_RetainsAllAttachments(t *testing.T) {
	env := testEnv(t)
	sa := testSessionAgent(env, nil, nil, "test prompt")
	agent := sa.(*sessionAgent)

	ctx := t.Context()
	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)

	// Mix of text and image attachments — all should be stored.
	call := SessionAgentCall{
		SessionID: sess.ID,
		Prompt:    "look at this image",
		Attachments: []message.Attachment{
			{FileName: "notes.txt", FilePath: "notes.txt", MimeType: "text/plain", Content: []byte("notes")},
			{FileName: "photo.png", FilePath: "photo.png", MimeType: "image/png", Content: []byte("fake-png")},
		},
	}

	msg, err := agent.createUserMessage(ctx, call, "")
	require.NoError(t, err)

	// All attachments should be present as BinaryContent parts.
	binaryParts := msg.BinaryContent()
	require.Len(t, binaryParts, 2, "both text and image attachments should be stored in the user message")
	require.Equal(t, "notes.txt", binaryParts[0].Path)
	require.Equal(t, "text/plain", binaryParts[0].MIMEType)
	require.Equal(t, "photo.png", binaryParts[1].Path)
	require.Equal(t, "image/png", binaryParts[1].MIMEType)

	// Reload from DB to verify persistence.
	reloaded, err := env.messages.Get(ctx, msg.ID)
	require.NoError(t, err)
	binaryParts = reloaded.BinaryContent()
	require.Len(t, binaryParts, 2, "attachments should survive DB round-trip")
	require.Equal(t, "photo.png", binaryParts[1].Path)
}

func TestPreparePrompt_OrphanedToolUse(t *testing.T) {
	env := testEnv(t)
	sa := testSessionAgent(env, nil, nil, "test prompt")
	agent := sa.(*sessionAgent)

	ctx := t.Context()
	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)

	// Create a user message.
	_, err = env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role: message.User,
		Parts: []message.ContentPart{
			message.TextContent{Text: "hello"},
		},
	})
	require.NoError(t, err)

	// Create an assistant message with a tool call but no tool result —
	// this simulates a cancelled/interrupted agent tool call.
	_, err = env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role: message.Assistant,
		Parts: []message.ContentPart{
			message.TextContent{Text: "let me check"},
			message.ToolCall{
				ID:       "call_orphaned_1",
				Name:     "agent",
				Input:    `{"prompt":"do something"}`,
				Finished: true,
			},
		},
	})
	require.NoError(t, err)

	// Create the next user message (the one that interrupted the tool call).
	_, err = env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role: message.User,
		Parts: []message.ContentPart{
			message.TextContent{Text: "Fix #2"},
		},
	})
	require.NoError(t, err)

	msgs, err := env.messages.List(ctx, sess.ID)
	require.NoError(t, err)

	history, _ := agent.preparePrompt(msgs, true, false)

	// The history must contain a synthetic tool result for the orphaned call.
	found := false
	for _, msg := range history {
		if msg.Role != fantasy.RoleTool {
			continue
		}
		for _, part := range msg.Parts {
			if part.Kind == fantasy.PartToolResult && part.ToolResult != nil {
				tr := part.ToolResult
				if tr.CallID == "call_orphaned_1" {
					found = true
					require.True(t, tr.IsError, "orphaned tool result should be an error")
				}
			}
		}
	}
	require.True(t, found, "expected synthetic tool result for orphaned tool call")
}

func TestPreparePrompt_OrphanedToolUseMixed(t *testing.T) {
	env := testEnv(t)
	sa := testSessionAgent(env, nil, nil, "test prompt")
	agent := sa.(*sessionAgent)

	ctx := t.Context()
	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)

	_, err = env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role: message.User,
		Parts: []message.ContentPart{
			message.TextContent{Text: "hello"},
		},
	})
	require.NoError(t, err)

	// Assistant with 2 tool calls: one has a result, one is orphaned.
	_, err = env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role: message.Assistant,
		Parts: []message.ContentPart{
			message.ToolCall{
				ID:       "call_ok",
				Name:     "view",
				Input:    `{"path":"/foo"}`,
				Finished: true,
			},
			message.ToolCall{
				ID:       "call_orphaned",
				Name:     "agent",
				Input:    `{"prompt":"search"}`,
				Finished: true,
			},
		},
	})
	require.NoError(t, err)

	// Only one tool result — for call_ok.
	_, err = env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role: message.Tool,
		Parts: []message.ContentPart{
			message.ToolResult{
				ToolCallID: "call_ok",
				Name:       "view",
				Content:    "file contents",
			},
		},
	})
	require.NoError(t, err)

	msgs, err := env.messages.List(ctx, sess.ID)
	require.NoError(t, err)

	history, _ := agent.preparePrompt(msgs, true, false)

	// Should have a synthetic result only for the orphaned call.
	var syntheticCount int
	for _, msg := range history {
		if msg.Role != fantasy.RoleTool {
			continue
		}
		for _, part := range msg.Parts {
			if part.Kind == fantasy.PartToolResult && part.ToolResult != nil {
				if part.ToolResult.CallID == "call_orphaned" {
					syntheticCount++
				}
			}
		}
	}
	require.Equal(t, 1, syntheticCount, "expected exactly one synthetic result for the orphaned call")
}

// requireToolCallAdjacency asserts that every assistant message in history
// with tool calls is immediately followed by a tool message that responds to
// each of those calls, with no other message in between. This is what
// strict-adjacency providers (e.g. Kimi, DeepSeek) require.
func requireToolCallAdjacency(t *testing.T, history []fantasy.Message) {
	t.Helper()
	for i, msg := range history {
		if msg.Role != fantasy.RoleAssistant {
			continue
		}
		var callIDs []string
		for _, part := range msg.Parts {
			if part.Kind == fantasy.PartToolCall && part.ToolCall != nil {
				callIDs = append(callIDs, part.ToolCall.ID)
			}
		}
		if len(callIDs) == 0 {
			continue
		}
		require.Less(t, i+1, len(history), "assistant with tool calls must be followed by a tool message")
		next := history[i+1]
		require.Equal(t, fantasy.RoleTool, next.Role,
			"assistant with tool calls %v must be immediately followed by a tool message, got %q", callIDs, next.Role)
		responded := make(map[string]bool, len(callIDs))
		for _, part := range next.Parts {
			if part.Kind == fantasy.PartToolResult && part.ToolResult != nil {
				responded[part.ToolResult.CallID] = true
			}
		}
		for _, id := range callIDs {
			require.True(t, responded[id],
				"tool result for call %q must immediately follow its assistant message", id)
		}
	}
}

func TestPreparePrompt_NonAdjacentToolResults(t *testing.T) {
	// A user message written between an assistant's tool call and its
	// result (e.g. resuming while a tool is still running) must not end up
	// between the two in the built history.
	env := testEnv(t)
	sa := testSessionAgent(env, nil, nil, "test prompt")
	agent := sa.(*sessionAgent)

	ctx := t.Context()
	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)

	_, err = env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role: message.User,
		Parts: []message.ContentPart{
			message.TextContent{Text: "run commands"},
		},
	})
	require.NoError(t, err)

	_, err = env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role: message.Assistant,
		Parts: []message.ContentPart{
			message.ToolCall{
				ID:       "call_A",
				Name:     "bash",
				Input:    `{"command":"date"}`,
				Finished: true,
			},
			message.ToolCall{
				ID:       "call_B",
				Name:     "bash",
				Input:    `{"command":"uptime"}`,
				Finished: true,
			},
		},
	})
	require.NoError(t, err)

	// Interleaved user message written while the tools were still running.
	_, err = env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role: message.User,
		Parts: []message.ContentPart{
			message.TextContent{Text: "are we done?"},
		},
	})
	require.NoError(t, err)

	// Results arrive late, after the interleaved user message.
	_, err = env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role: message.Tool,
		Parts: []message.ContentPart{
			message.ToolResult{
				ToolCallID: "call_A",
				Name:       "bash",
				Content:    "Fri May 2 21:00:00 UTC 2026",
			},
		},
	})
	require.NoError(t, err)

	_, err = env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role: message.Tool,
		Parts: []message.ContentPart{
			message.ToolResult{
				ToolCallID: "call_B",
				Name:       "bash",
				Content:    "21:00  up 3 days",
			},
		},
	})
	require.NoError(t, err)

	msgs, err := env.messages.List(ctx, sess.ID)
	require.NoError(t, err)

	require.Equal(t, message.User, msgs[2].Role, "interleaved user should be between assistant and results in DB order")

	history, _ := agent.preparePrompt(msgs, false, false)

	requireToolCallAdjacency(t, history)

	// The interleaved user message must still be present, after the results.
	var foundInterleaved bool
	for _, msg := range history {
		if msg.Role != fantasy.RoleUser {
			continue
		}
		for _, part := range msg.Parts {
			if part.Kind == fantasy.PartText && part.Text == "are we done?" {
				foundInterleaved = true
			}
		}
	}
	require.True(t, foundInterleaved, "interleaved user message must not be dropped")
}

func TestPreparePrompt_ResultBeforeAssistant(t *testing.T) {
	// A tool result written before its assistant message (e.g. concurrent
	// writes) must be emitted after the assistant, exactly once, not at its
	// stored position.
	env := testEnv(t)
	sa := testSessionAgent(env, nil, nil, "test prompt")
	agent := sa.(*sessionAgent)

	ctx := t.Context()
	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)

	_, err = env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role: message.Tool,
		Parts: []message.ContentPart{
			message.ToolResult{ToolCallID: "call_X", Name: "bash", Content: "result"},
		},
	})
	require.NoError(t, err)

	_, err = env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role: message.Assistant,
		Parts: []message.ContentPart{
			message.ToolCall{ID: "call_X", Name: "bash", Input: `{}`, Finished: true},
		},
	})
	require.NoError(t, err)

	msgs, err := env.messages.List(ctx, sess.ID)
	require.NoError(t, err)

	history, _ := agent.preparePrompt(msgs, false, false)

	requireToolCallAdjacency(t, history)

	resultCount := 0
	for _, msg := range history {
		if msg.Role != fantasy.RoleTool {
			continue
		}
		for _, part := range msg.Parts {
			if part.Kind == fantasy.PartToolResult && part.ToolResult != nil && part.ToolResult.CallID == "call_X" {
				resultCount++
			}
		}
	}
	require.Equal(t, 1, resultCount, "result must be emitted exactly once")
}

// A transcript can hold two results for one call, and providers accept one.
// The usual cause is an "interrupted" error settled while the call still ran,
// then its real result. Another process sharing the database can store them
// the other way round, so a stored error never shadows a later result.
func TestPreparePrompt_DuplicateResultsKeepTheRealOne(t *testing.T) {
	t.Parallel()
	stale := message.ToolResult{ToolCallID: "call_X", Name: "bash", Content: interruptedToolCallResult, IsError: true}
	output := message.ToolResult{ToolCallID: "call_X", Name: "bash", Content: "real output"}
	failure := message.ToolResult{ToolCallID: "call_X", Name: "bash", Content: "exit status 1", IsError: true}
	for name, tc := range map[string]struct {
		stored  []message.ToolResult
		want    string
		isError bool
	}{
		"stale then output":  {[]message.ToolResult{stale, output}, "real output", false},
		"output then stale":  {[]message.ToolResult{output, stale}, "real output", false},
		"stale then failure": {[]message.ToolResult{stale, failure}, "exit status 1", true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := testEnv(t)
			agent := testSessionAgent(env, nil, nil, "test prompt").(*sessionAgent)
			ctx := t.Context()
			sess, err := env.sessions.Create(ctx, "test")
			require.NoError(t, err)

			_, err = env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
				Role:  message.Assistant,
				Parts: []message.ContentPart{message.ToolCall{ID: "call_X", Name: "bash", Input: `{}`, Finished: true}},
			})
			require.NoError(t, err)
			for _, tr := range tc.stored {
				_, err = env.messages.Create(ctx, sess.ID, message.CreateMessageParams{Role: message.Tool, Parts: []message.ContentPart{tr}})
				require.NoError(t, err)
			}

			msgs, err := env.messages.List(ctx, sess.ID)
			require.NoError(t, err)
			history, _ := agent.preparePrompt(msgs, false, false)
			requireToolCallAdjacency(t, history)

			var sent []fantasy.ToolResult
			for _, msg := range history {
				for _, part := range msg.Parts {
					if part.Kind == fantasy.PartToolResult && part.ToolResult != nil {
						sent = append(sent, *part.ToolResult)
					}
				}
			}
			require.Len(t, sent, 1, "each call must get exactly one result")
			require.Equal(t, tc.want, toolResultText(sent[0]))
			require.Equal(t, tc.isError, sent[0].IsError)
		})
	}
}

func TestPreparePrompt_BundledResultsAcrossAssistants(t *testing.T) {
	// A single tool message can hold results for calls issued by different
	// assistant messages. Each assistant must be followed by its own
	// results, and no result may be emitted twice.
	env := testEnv(t)
	sa := testSessionAgent(env, nil, nil, "test prompt")
	agent := sa.(*sessionAgent)

	ctx := t.Context()
	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)

	_, err = env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role: message.Assistant,
		Parts: []message.ContentPart{
			message.ToolCall{ID: "call_1", Name: "bash", Input: `{}`, Finished: true},
		},
	})
	require.NoError(t, err)

	_, err = env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role: message.User,
		Parts: []message.ContentPart{
			message.TextContent{Text: "and now?"},
		},
	})
	require.NoError(t, err)

	_, err = env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role: message.Assistant,
		Parts: []message.ContentPart{
			message.ToolCall{ID: "call_2", Name: "view", Input: `{"path":"/foo"}`, Finished: true},
		},
	})
	require.NoError(t, err)

	// Both results land in the same tool message, out of order.
	_, err = env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role: message.Tool,
		Parts: []message.ContentPart{
			message.ToolResult{ToolCallID: "call_2", Name: "view", Content: "file contents"},
			message.ToolResult{ToolCallID: "call_1", Name: "bash", Content: "output"},
		},
	})
	require.NoError(t, err)

	msgs, err := env.messages.List(ctx, sess.ID)
	require.NoError(t, err)

	history, _ := agent.preparePrompt(msgs, false, false)

	requireToolCallAdjacency(t, history)

	counts := make(map[string]int)
	for _, msg := range history {
		if msg.Role != fantasy.RoleTool {
			continue
		}
		for _, part := range msg.Parts {
			if part.Kind == fantasy.PartToolResult && part.ToolResult != nil {
				counts[part.ToolResult.CallID]++
			}
		}
	}
	require.Equal(t, map[string]int{"call_1": 1, "call_2": 1}, counts,
		"each result must be emitted exactly once, next to its assistant")
}

func TestPreparePrompt_RenamesDuplicateToolCallIDs(t *testing.T) {
	// A provider that reuses a tool call ID, within one assistant message or
	// across turns, must keep every call and answer each exactly once under
	// a unique ID.
	env := testEnv(t)
	sa := testSessionAgent(env, nil, nil, "test prompt")
	agent := sa.(*sessionAgent)

	ctx := t.Context()
	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)

	create := func(role message.MessageRole, parts ...message.ContentPart) {
		t.Helper()
		_, err := env.messages.Create(ctx, sess.ID, message.CreateMessageParams{Role: role, Parts: parts})
		require.NoError(t, err)
	}
	create(message.Assistant,
		message.ToolCall{ID: "call_1", Name: "bash", Input: `{"n":1}`, Finished: true},
		message.ToolCall{ID: "call_1", Name: "bash", Input: `{"n":2}`, Finished: true},
	)
	create(message.Tool,
		message.ToolResult{ToolCallID: "call_1", Name: "bash", Content: "first"},
		message.ToolResult{ToolCallID: "call_1", Name: "bash", Content: "second"},
	)
	create(message.Assistant,
		message.ToolCall{ID: "call_1", Name: "bash", Input: `{"n":3}`, Finished: true},
	)
	create(message.Tool,
		message.ToolResult{ToolCallID: "call_1", Name: "bash", Content: "third"},
	)

	msgs, err := env.messages.List(ctx, sess.ID)
	require.NoError(t, err)

	history, _ := agent.preparePrompt(msgs, false, false)

	requireToolCallAdjacency(t, history)

	var callIDs []string
	inputByID := make(map[string]string)
	resultByID := make(map[string]string)
	resultCount := make(map[string]int)
	for _, msg := range history {
		for _, part := range msg.Parts {
			if part.Kind == fantasy.PartToolCall && part.ToolCall != nil {
				callIDs = append(callIDs, part.ToolCall.ID)
				inputByID[part.ToolCall.ID] = string(part.ToolCall.Input)
			}
			if part.Kind == fantasy.PartToolResult && part.ToolResult != nil {
				resultCount[part.ToolResult.CallID]++
				resultByID[part.ToolResult.CallID] = toolResultText(*part.ToolResult)
			}
		}
	}
	require.Len(t, callIDs, 3, "every tool call must be kept")
	require.Len(t, inputByID, 3, "tool call IDs must be unique")
	require.Equal(t, "call_1", callIDs[0], "the first use keeps its ID")
	for _, id := range callIDs {
		require.Equal(t, 1, resultCount[id], "call %q must have exactly one result", id)
	}
	require.Len(t, resultCount, 3, "no result may point at an unknown call")
	for i, want := range []struct{ input, result string }{
		{`{"n":1}`, "first"},
		{`{"n":2}`, "second"},
		{`{"n":3}`, "third"},
	} {
		require.Equal(t, want.input, inputByID[callIDs[i]])
		require.Equal(t, want.result, resultByID[callIDs[i]],
			"result must be paired with its own call")
	}

	for _, m := range msgs {
		for _, tc := range m.ToolCalls() {
			require.Equal(t, "call_1", tc.ID, "stored messages must not be mutated")
		}
	}
}

func TestPreparePrompt_DropsOrphanedToolResults(t *testing.T) {
	// A tool result whose call is not in the history (e.g. the assistant
	// message was cut off by a session summary) must be dropped instead of
	// producing an unanswerable tool message.
	env := testEnv(t)
	sa := testSessionAgent(env, nil, nil, "test prompt")
	agent := sa.(*sessionAgent)

	ctx := t.Context()
	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)

	_, err = env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role: message.Tool,
		Parts: []message.ContentPart{
			message.ToolResult{ToolCallID: "call_gone", Name: "bash", Content: "output"},
		},
	})
	require.NoError(t, err)

	_, err = env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role: message.User,
		Parts: []message.ContentPart{
			message.TextContent{Text: "hello"},
		},
	})
	require.NoError(t, err)

	msgs, err := env.messages.List(ctx, sess.ID)
	require.NoError(t, err)

	history, _ := agent.preparePrompt(msgs, false, false)

	for _, msg := range history {
		require.NotEqual(t, fantasy.RoleTool, msg.Role, "orphaned tool results must be dropped")
	}
}

func TestLogRetryWarning(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	logRetryWarning(&fantasy.Error{
		Kind:    fantasy.ErrRateLimit,
		Status:  429,
		Message: "too many requests",
	}, 1500*time.Millisecond)

	var fields map[string]any
	for line := range strings.Lines(buf.String()) {
		if !strings.Contains(line, "Provider request failed, retrying") {
			continue
		}
		require.NoError(t, json.Unmarshal([]byte(line), &fields))
	}
	require.Equal(t, "rate_limit", fields["kind"])
	require.Equal(t, float64(429), fields["status_code"])
	require.Equal(t, "too many requests", fields["message"])
	require.Equal(t, "1.5s", fields["retry_delay"])
	require.Contains(t, fields["error"], "too many requests")

	// Network drops put the error in Cause with an empty Message; plain
	// errors (such as requestTimeoutError) are not *fantasy.Error at all.
	// Both must still surface the reason in the log.
	buf.Reset()
	logRetryWarning(&fantasy.Error{
		Kind:  fantasy.ErrTransient,
		API:   "messages",
		Cause: errors.New("remote error: tls: bad record MAC"),
	}, time.Second)
	var causeFields map[string]any
	require.NoError(t, json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &causeFields))
	require.Equal(t, "transient", causeFields["kind"])
	require.Contains(t, causeFields["error"], "tls: bad record MAC")

	buf.Reset()
	logRetryWarning(errors.New("request timed out after 30s"), 2*time.Second)
	var plainFields map[string]any
	require.NoError(t, json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &plainFields))
	require.Equal(t, "request timed out after 30s", plainFields["error"])
	require.Equal(t, "2s", plainFields["retry_delay"])
}

func TestMarkLastToolForCacheLeavesSharedToolsUntouched(t *testing.T) {
	t.Parallel()

	shared := []fantasyagent.Tool{textTool("first", "a"), textTool("second", "b")}

	marked := markLastToolForCache(shared)
	require.Nil(t, marked[0].Cache)
	require.NotNil(t, marked[1].Cache, "the last tool carries the cache breakpoint")
	require.NotNil(t, marked[1].Cache, "the marker lives on the v2 tool")
	require.Nil(t, shared[1].Cache, "the caller's tools are untouched")

	// After the last tool drops out, only the new last tool carries a marker.
	marked = markLastToolForCache(shared[:1])
	require.NotNil(t, marked[0].Cache)
	require.Nil(t, shared[0].Cache)
	require.Nil(t, shared[1].Cache)
}

func TestMCPInstructions_StableSortedOrder(t *testing.T) {
	t.Parallel()

	byServer := map[string]string{
		"delta":   "D",
		"alpha":   "A",
		"charlie": "C",
		"bravo":   "B",
		"empty":   "",
	}
	want := "\n\n<mcp-instructions>\nA\n\nB\n\nC\n\nD\n\n\n</mcp-instructions>"
	require.Equal(t, want, mcpInstructions(byServer))
	require.Empty(t, mcpInstructions(map[string]string{"empty": ""}))
}

// A session that moves from a vision model to a text-only one still holds the
// images its tools returned; sending them would fail every later request.
func TestPreparePrompt_ReplacesToolImagesForTextOnlyModels(t *testing.T) {
	t.Parallel()
	sa := &sessionAgent{}
	image := base64.StdEncoding.EncodeToString([]byte("fake-image-data"))
	msgs := []message.Message{
		{Role: message.Assistant, Parts: []message.ContentPart{message.ToolCall{ID: "c1", Name: "view", Input: "{}", Finished: true}}},
		{Role: message.Tool, Parts: []message.ContentPart{message.ToolResult{ToolCallID: "c1", Name: "view", Data: image, MIMEType: "image/png"}}},
	}

	resultParts := func(supportsImages bool) []fantasy.Part {
		history, _ := sa.preparePrompt(msgs, supportsImages, false)
		require.Len(t, history, 2)
		result, ok := toolResultOf(history[1].Parts[0])
		require.True(t, ok)
		require.Equal(t, "c1", result.CallID)
		require.Len(t, result.Parts, 1)
		return result.Parts
	}
	textOnly := resultParts(false)[0]
	require.Equal(t, fantasy.PartText, textOnly.Kind)
	require.Equal(t, toolFileOmittedNote, textOnly.Text)
	require.Equal(t, fantasy.PartFile, resultParts(true)[0].Kind)
}

// The penalties of a call reach its request, not just the options builder.
func TestRunSendsPenalties(t *testing.T) {
	t.Parallel()
	env := testEnv(t)
	model := textModel("done")
	sa := testSessionAgent(env, model, textModel("title"), "system")
	sess, err := env.sessions.Create(t.Context(), "s")
	require.NoError(t, err)
	_, err = sa.Run(t.Context(), SessionAgentCall{
		SessionID:        sess.ID,
		Prompt:           "hi",
		ProviderOptions:  ProviderOptions{API: chatcompletions.API},
		FrequencyPenalty: ptr(0.5),
		PresencePenalty:  ptr(0.25),
	})
	require.NoError(t, err)
	got, ok := fantasy.OptionFor[*chatcompletions.Options](&model.Requests()[0])
	require.True(t, ok)
	require.Equal(t, "0.5", string(got.Extra["frequency_penalty"]))
	require.Equal(t, "0.25", string(got.Extra["presence_penalty"]))
}

// A turn retried after output keeps only the last attempt's reply.
func TestRunRetryDropsPartialReply(t *testing.T) {
	t.Parallel()
	env := testEnv(t)
	model := &fantasytest.Fake{Turns: []fantasytest.Turn{
		partialTurn(&fantasy.Error{Kind: fantasy.ErrOverloaded, RetryAfter: time.Millisecond}),
		textTurn("answer"),
	}}
	sa := testSessionAgent(env, model, textModel("title"), "system")
	sess, err := env.sessions.Create(t.Context(), "s")
	require.NoError(t, err)
	_, err = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "hi"})
	require.NoError(t, err)
	msgs, err := env.messages.List(t.Context(), sess.ID)
	require.NoError(t, err)
	require.Len(t, msgs, 2)
	require.Equal(t, "answer", msgs[1].Content().Text)
}

// Thinking ends when the answer starts, not when the whole response is done.
func TestRunFinishesThinkingAtFirstText(t *testing.T) {
	t.Parallel()
	env := testEnv(t)
	sess, err := env.sessions.Create(t.Context(), "s")
	require.NoError(t, err)
	reasoning := func() message.ReasoningContent {
		require.NoError(t, env.messages.FlushAll(t.Context()))
		msg, err := env.messages.GetLastAssistantMessage(t.Context(), sess.ID)
		require.NoError(t, err)
		return msg.ReasoningContent()
	}
	model := fantasy.ModelFunc(func(ctx context.Context, req *fantasy.Request) iter.Seq2[fantasy.Event, error] {
		turn := fantasytest.Turn{Parts: []fantasy.Part{
			{Kind: fantasy.PartReasoning, Reasoning: &fantasy.Reasoning{Text: "hmm"}},
			fantasy.TextPart("answer"),
		}}
		return func(yield func(fantasy.Event, error) bool) {
			for ev, err := range turnStream(ctx, req, turn) {
				if !yield(ev, err) {
					return
				}
				switch ev.Kind {
				case fantasy.EventReasoningDelta:
					require.Zero(t, reasoning().FinishedAt)
				case fantasy.EventTextDelta:
					require.NotZero(t, reasoning().FinishedAt)
				}
			}
		}
	})
	sa := testSessionAgent(env, model, textModel("title"), "system")
	_, err = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "hi"})
	require.NoError(t, err)
	require.Equal(t, "hmm", reasoning().Thinking)
}

// OpenRouter's :exacto suffix goes on the wire only: a session is resumed on
// the model its last reply names, which the catalog lists without it.
func TestExactoSessionResumesOnItsModel(t *testing.T) {
	t.Parallel()
	const modelID = "openai/gpt-oss-120b"
	env := testEnv(t)
	model := textModel("done")
	sa := testSessionAgent(env, model, textModel("title"), "system").(*sessionAgent)
	large := sa.Model()
	large.ModelCfg = config.SelectedModel{Provider: "openrouter", Model: modelID}
	large.RequestModelID = modelID + ":exacto"
	c := &coordinator{messages: env.messages, cfg: config.NewTestStore(&config.Config{
		Options: &config.Options{},
		Models:  map[config.SelectedModelType]config.SelectedModel{config.SelectedModelTypeLarge: {Provider: "other", Model: "default"}},
		Providers: csync.NewMapFrom(map[string]config.ProviderConfig{
			"openrouter": {ID: "openrouter", Models: []catwalk.Model{{ID: modelID}}},
		}),
	})}
	requireResumes := func(sessionID string) {
		t.Helper()
		sel, sticky, err := c.sessionSelection(t.Context(), sessionID)
		require.NoError(t, err)
		require.True(t, sticky)
		require.Equal(t, large.ModelCfg, sel)
	}

	sess, err := env.sessions.Create(t.Context(), "s")
	require.NoError(t, err)
	call := SessionAgentCall{SessionID: sess.ID, Prompt: "hi", Model: large}
	_, err = sa.Run(t.Context(), call)
	require.NoError(t, err)
	require.Equal(t, modelID+":exacto", model.Requests()[0].Model)
	requireResumes(sess.ID)

	canceled, err := env.sessions.Create(t.Context(), "canceled")
	require.NoError(t, err)
	call.SessionID = canceled.ID
	require.NoError(t, sa.persistCanceledTurn(t.Context(), call, false))
	requireResumes(canceled.ID)
}

// Reasoning metadata arrives after all text has streamed, so the redacted
// block must not take over the thinking that followed it.
func TestStoreReasoningMetadata_RedactedBeforeSigned(t *testing.T) {
	t.Parallel()
	msg := &message.Message{Role: message.Assistant}
	msg.AppendReasoningContent("visible")
	for _, reasoning := range []fantasy.Reasoning{
		{Encrypted: []byte("opaque"), Producer: "messages:claude"},
		{Text: "visible", Signature: []byte("sig"), Producer: "messages:claude"},
	} {
		storeReasoningMetadata(msg, reasoning)
	}
	parts := msg.ToAIMessage()[0].Parts
	require.Len(t, parts, 2)
	require.Equal(t, "opaque", string(parts[0].Reasoning.Encrypted))
	require.Empty(t, parts[0].Reasoning.Text)
	require.Equal(t, "visible", parts[1].Reasoning.Text)
	require.Equal(t, "sig", string(parts[1].Reasoning.Signature))
}

// A gateway's encrypted reasoning comes with its text and stays one block.
func TestStoreReasoningMetadata_EncryptedWithText(t *testing.T) {
	t.Parallel()
	msg := &message.Message{Role: message.Assistant}
	msg.AppendReasoningContent("summary")
	storeReasoningMetadata(msg, fantasy.Reasoning{Text: "summary", Encrypted: []byte("opaque"), Producer: "openrouter/openai-responses-v1:gpt"})
	parts := msg.ToAIMessage()[0].Parts
	require.Len(t, parts, 1)
	require.Equal(t, "summary", parts[0].Reasoning.Text)
	require.Equal(t, "opaque", string(parts[0].Reasoning.Encrypted))
}
