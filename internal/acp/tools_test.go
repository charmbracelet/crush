package acp

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	acp "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/require"

	crushagent "github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/diff"
)

func TestToolInfo(t *testing.T) {
	t.Parallel()

	cwd := filepath.FromSlash("/work/proj")
	p := filepath.FromSlash
	at := func(path string, line int64) []acp.ToolCallLocation {
		loc := acp.ToolCallLocation{Path: p(path)}
		if line > 0 {
			loc.Line = new(line)
		}
		return []acp.ToolCallLocation{loc}
	}

	tests := []struct {
		name      string
		tool      string
		input     string
		kind      acp.ToolKind
		title     string
		locations []acp.ToolCallLocation
	}{
		{"view relative path at offset", tools.ViewToolName, `{"file_path":"internal/acp/tools.go","offset":41,"limit":20}`, acp.ToolKindRead, "Read " + p("internal/acp/tools.go"), at("/work/proj/internal/acp/tools.go", 42)},
		{"view absolute path inside cwd", tools.ViewToolName, `{"file_path":"/work/proj/main.go","offset":0}`, acp.ToolKindRead, "Read main.go", at("/work/proj/main.go", 0)},
		{"view absolute path outside cwd", tools.ViewToolName, `{"file_path":"/etc/hosts"}`, acp.ToolKindRead, "Read " + p("/etc/hosts"), at("/etc/hosts", 0)},
		{"view partial input", tools.ViewToolName, `{"file_path":"main.go","offs`, acp.ToolKindRead, "Read main.go", at("/work/proj/main.go", 0)},
		{"view invalid input", tools.ViewToolName, `not json`, acp.ToolKindRead, "Read file", nil},
		{"view empty input", tools.ViewToolName, ``, acp.ToolKindRead, "Read file", nil},
		{"edit", tools.EditToolName, `{"file_path":"/work/proj/a.go","old_string":"x","new_string":"y"}`, acp.ToolKindEdit, "Edit a.go", at("/work/proj/a.go", 0)},
		{"multiedit", tools.MultiEditToolName, `{"file_path":"b.go","edits":[]}`, acp.ToolKindEdit, "Edit b.go", at("/work/proj/b.go", 0)},
		{"write relative path outside cwd", tools.WriteToolName, `{"file_path":"../other/c.go","content":""}`, acp.ToolKindEdit, "Write " + p("/work/other/c.go"), at("/work/other/c.go", 0)},
		{"ls cwd", tools.LSToolName, `{}`, acp.ToolKindRead, "List .", nil},
		{"ls path", tools.LSToolName, `{"path":"internal","depth":2}`, acp.ToolKindRead, "List internal", at("/work/proj/internal", 0)},
		{"glob", tools.GlobToolName, `{"pattern":"**/*.go"}`, acp.ToolKindSearch, "Find **/*.go", nil},
		{"glob in path", tools.GlobToolName, `{"pattern":"*.go","path":"internal/acp"}`, acp.ToolKindSearch, "Find *.go in " + p("internal/acp"), at("/work/proj/internal/acp", 0)},
		{"grep in path", tools.GrepToolName, `{"pattern":"func \\w+\\(","path":"internal","include":"*.go"}`, acp.ToolKindSearch, `Search for func \w+\( in internal`, at("/work/proj/internal", 0)},
		{"bash", tools.BashToolName, `{"command":"go test ./...\necho done","description":"Run tests"}`, acp.ToolKindExecute, "go test ./...", nil},
		{"bash description", tools.BashToolName, `{"description":"Run tests"}`, acp.ToolKindExecute, "Run tests", nil},
		{"bash empty input", tools.BashToolName, ``, acp.ToolKindExecute, "Run command", nil},
		{"bash long command", tools.BashToolName, `{"command":"echo ` + strings.Repeat("x", 100) + `"}`, acp.ToolKindExecute, "echo " + strings.Repeat("x", 74) + "…", nil},
		{"terminal start", tools.TerminalToolName, `{"action":"start","command":"htop"}`, acp.ToolKindExecute, "htop", nil},
		{"terminal action", tools.TerminalToolName, `{"action":"read","session_id":"t1"}`, acp.ToolKindExecute, "Terminal: read", nil},
		{"fetch", tools.FetchToolName, `{"url":"https://charm.land","format":"markdown"}`, acp.ToolKindFetch, "Fetch https://charm.land", nil},
		{"web fetch", tools.WebFetchToolName, `{"url":"https://go.dev"}`, acp.ToolKindFetch, "Fetch https://go.dev", nil},
		{"download", tools.DownloadToolName, `{"url":"https://go.dev/dl/go.tgz","file_path":"dist/go.tgz"}`, acp.ToolKindFetch, "Download https://go.dev/dl/go.tgz", at("/work/proj/dist/go.tgz", 0)},
		{"agentic fetch url", tools.AgenticFetchToolName, `{"url":"https://go.dev","prompt":"Summarize it"}`, acp.ToolKindFetch, "Fetch https://go.dev", nil},
		{"agentic fetch prompt", tools.AgenticFetchToolName, `{"prompt":"Find the latest Go release\nand summarize it"}`, acp.ToolKindFetch, "Find the latest Go release", nil},
		{"web search", tools.WebSearchToolName, `{"query":"bubble tea v2"}`, acp.ToolKindSearch, "Search the web for bubble tea v2", nil},
		{"sourcegraph", tools.SourcegraphToolName, `{"query":"repo:charmbracelet/crush toolInfo"}`, acp.ToolKindSearch, "Search Sourcegraph for repo:charmbracelet/crush toolInfo", nil},
		{"agent", crushagent.AgentToolName, `{"prompt":"\nReview the diff\nThen report"}`, acp.ToolKindThink, "Review the diff", nil},
		{"agent long prompt", crushagent.AgentToolName, `{"prompt":"` + strings.Repeat("ü", 100) + `"}`, acp.ToolKindThink, strings.Repeat("ü", 79) + "…", nil},
		{"agent dispatch", crushagent.AgentDispatchToolName, `{"prompt":"Write tests","label":"tests"}`, acp.ToolKindThink, "Start subagent tests", nil},
		{"agent dispatch without label", crushagent.AgentDispatchToolName, `{"prompt":"Write tests"}`, acp.ToolKindThink, "Write tests", nil},
		{"agent send", crushagent.AgentSendToolName, `{"label":"tests","message":"Hurry"}`, acp.ToolKindThink, "Message subagent tests", nil},
		{"agent status", crushagent.AgentStatusToolName, `{}`, acp.ToolKindRead, "Check subagents", nil},
		{"agent status label", crushagent.AgentStatusToolName, `{"label":"tests"}`, acp.ToolKindRead, "Check subagent tests", nil},
		{"agent stop", crushagent.AgentStopToolName, `{"label":"tests","reason":"Done"}`, acp.ToolKindOther, "Stop subagent tests", nil},
		{"goal", tools.UpdateGoalToolName, `{"status":"complete"}`, acp.ToolKindThink, "Update goal", nil},
		{"todos", tools.TodosToolName, `{"todos":[{"content":"x","status":"pending"}]}`, acp.ToolKindThink, "Update plan", nil},
		{"question", tools.QuestionToolName, `{"questions":[]}`, acp.ToolKindOther, "Ask a question", nil},
		{"diagnostics", tools.DiagnosticsToolName, `{}`, acp.ToolKindRead, "Project diagnostics", nil},
		{"diagnostics file", tools.DiagnosticsToolName, `{"file_path":"main.go"}`, acp.ToolKindRead, "Diagnostics for main.go", at("/work/proj/main.go", 0)},
		{"references", tools.ReferencesToolName, `{"symbol":"toolInfo","path":"internal"}`, acp.ToolKindRead, "Find references to toolInfo in internal", at("/work/proj/internal", 0)},
		{"definition", tools.DefinitionToolName, `{"symbol":"toolInfo"}`, acp.ToolKindRead, "Find definition of toolInfo", nil},
		{"incoming calls", tools.CallHierarchyToolName, `{"symbol":"toolInfo","direction":"incoming"}`, acp.ToolKindRead, "Find calls to toolInfo", nil},
		{"outgoing calls", tools.CallHierarchyToolName, `{"symbol":"toolInfo","direction":"outgoing"}`, acp.ToolKindRead, "Find calls from toolInfo", nil},
		{"symbols", tools.SymbolsToolName, `{"file_path":"main.go"}`, acp.ToolKindRead, "List symbols in main.go", at("/work/proj/main.go", 0)},
		{"rename", tools.RenameToolName, `{"symbol":"foo","new_name":"bar"}`, acp.ToolKindEdit, "Rename foo to bar", nil},
		{"replace symbol", tools.ReplaceSymbolToolName, `{"symbol":"foo","file_path":"main.go","action":"delete"}`, acp.ToolKindEdit, "Edit foo in main.go", at("/work/proj/main.go", 0)},
		{"lsp restart", tools.LSPRestartToolName, `{}`, acp.ToolKindExecute, "Restart language servers", nil},
		{"lsp restart one", tools.LSPRestartToolName, `{"name":"gopls"}`, acp.ToolKindExecute, "Restart gopls language server", nil},
		{"job output", tools.JobOutputToolName, `{"shell_id":"003","wait":true}`, acp.ToolKindRead, "Read output of job 003", nil},
		{"job kill", tools.JobKillToolName, `{"shell_id":"003"}`, acp.ToolKindExecute, "Kill job 003", nil},
		{"job list", tools.JobListToolName, `{}`, acp.ToolKindRead, "List background jobs", nil},
		{"crush info", tools.CrushInfoToolName, `{}`, acp.ToolKindRead, "Read Crush info", nil},
		{"list mcp resources", tools.ListMCPResourcesToolName, `{"mcp_name":"github"}`, acp.ToolKindRead, "List MCP resources of github", nil},
		{"read mcp resource", tools.ReadMCPResourceToolName, `{"mcp_name":"github","uri":"repo://charmbracelet/crush"}`, acp.ToolKindRead, "Read repo://charmbracelet/crush", nil},
		{"recall", tools.RecallToolName, `{"id":"e-1f2a3b4c"}`, acp.ToolKindRead, "Recall memory e-1f2a3b4c", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			kind, title, locations := toolInfo(cwd, tt.tool, tt.input)
			require.Equal(t, tt.kind, kind)
			require.Equal(t, tt.title, title)
			require.Equal(t, tt.locations, locations)
		})
	}
}

// TestToolKindsCoverEveryTool fails when a Crush tool is added without an
// ACP kind and title, or removed without dropping its entry.
func TestToolKindsCoverEveryTool(t *testing.T) {
	t.Parallel()

	re := regexp.MustCompile(`(\w+ToolName)\s*=\s*"([^"]+)"`)
	found := map[string]string{}
	for _, dir := range []string{filepath.Join("..", "agent", "tools"), filepath.Join("..", "agent")} {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		require.NoError(t, err)
		for _, file := range files {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			src, err := os.ReadFile(file)
			require.NoError(t, err)
			for _, m := range re.FindAllStringSubmatch(string(src), -1) {
				found[m[2]] = m[1]
			}
		}
	}
	require.GreaterOrEqual(t, len(found), 30, "too few tool names found; did the tools move?")

	for name, constant := range found {
		require.Contains(t, toolKinds, name, "%s (%q) has no ACP kind; add it to toolKinds", constant, name)
	}
	for name := range toolKinds {
		require.Contains(t, found, name, "toolKinds lists %q, which is no longer a tool", name)
		_, title, _ := toolInfo("", name, "")
		require.NotEqual(t, name, title, "%q has no title; add a case for it to toolInfo", name)
	}
}

func TestToolInfoUnknownTools(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"mcp_github_create_issue", "mcp_filesystem_read_file", "my_custom_tool"} {
		kind, title, locations := toolInfo(filepath.FromSlash("/work/proj"), name, `{"file_path":"main.go","path":"internal"}`)
		require.Equal(t, acp.ToolKindOther, kind)
		require.Equal(t, name, title)
		require.Nil(t, locations)
	}
}

// A write keeps the unified diff of what it changed. The client gets each
// change with the unchanged lines around it, and a new file whole.
func TestHunks(t *testing.T) {
	t.Parallel()
	const path = "/work/notes.txt"
	old := "a\nb\nc\nd\ne\nf\ng\nh\ni\nj\nk\nl\n"
	changed := strings.NewReplacer("b\n", "B\n", "k\n", "K\n").Replace(old)
	unified, _, _ := diff.GenerateDiff(old, changed, "notes.txt")
	require.Equal(t, []acp.ToolCallContent{
		acp.ToolDiffContent(path, "a\nB\nc\nd\ne\n", "a\nb\nc\nd\ne\n"),
		acp.ToolDiffContent(path, "h\ni\nj\nK\nl\n", "h\ni\nj\nk\nl\n"),
	}, hunks(path, unified))

	created, _, _ := diff.GenerateDiff("", "new\nfile\n", "notes.txt")
	require.Equal(t, []acp.ToolCallContent{acp.ToolDiffContent(path, "new\nfile\n")}, hunks(path, created))

	unchanged, _, _ := diff.GenerateDiff(old, old, "notes.txt")
	require.Empty(t, hunks(path, unchanged))
}

// File URIs name local paths. One naming another host names a network
// share, which only Windows reaches by path.
func TestLocalPath(t *testing.T) {
	t.Parallel()
	share, drive := "", filepath.FromSlash("/C:/work/a.txt")
	if runtime.GOOS == "windows" {
		share, drive = `\\server\share\a.txt`, `C:\work\a.txt`
	}
	for _, tc := range []struct{ uri, path string }{
		{"file:///home/me/a.txt", filepath.FromSlash("/home/me/a.txt")},
		{"file://localhost/home/me/a.txt", filepath.FromSlash("/home/me/a.txt")},
		{"file://server/share/a.txt", share},
		{"file:///C:/work/a.txt", drive},
		{"https://example.com/a.txt", ""},
		{"file:", ""},
	} {
		path, ok := localPath(tc.uri)
		require.Equal(t, tc.path != "", ok, tc.uri)
		require.Equal(t, tc.path, path, tc.uri)
	}
}
