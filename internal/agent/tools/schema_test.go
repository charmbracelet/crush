package tools

import (
	"encoding/json"
	"sort"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/codemode"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/permission/testutil"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/shell"
)

// TestMigratedToolSchemas pins the exact parameter schema of every tool renamed
// in the OpenCode migration (see docs/opencode-aliases and the migration plan).
// Adding, removing or re-requiring a field silently drifts the tool from the
// OpenCode contract the models are trained on, so that has to fail the build.
func TestMigratedToolSchemas(t *testing.T) {
	t.Parallel()

	wd := t.TempDir()
	perms := &testutil.MockPermissionService{Broker: pubsub.NewBroker[permission.PermissionRequest]()}

	for _, tc := range []struct {
		name         string
		tool         fantasy.AgentTool
		wantParams   []string
		wantRequired []string
	}{
		{
			name: "shell",
			tool: NewShellTool(&mockShellPermissionService{Broker: pubsub.NewBroker[permission.PermissionRequest]()},
				wd, wd, &config.Attribution{TrailerStyle: config.TrailerStyleNone}, "test-model",
				config.DefaultMaxBackgroundJobs, shell.CoreutilsTurtle, nil, nil, nil),
			wantParams:   []string{"background", "command", "description", "timeout", "workdir"},
			wantRequired: []string{"command", "description"},
		},
		{
			name:         "read",
			tool:         NewReadTool(nil, perms, mockFileTracker{}, nil, wd),
			wantParams:   []string{"limit", "offset", "path"},
			wantRequired: []string{"path"},
		},
		{
			name:         "write",
			tool:         NewWriteTool(nil, perms, &mockHistoryService{}, mockFileTrackerService{}, wd),
			wantParams:   []string{"content", "path"},
			wantRequired: []string{"content", "path"},
		},
		{
			name:         "edit",
			tool:         NewEditTool(nil, perms, &mockHistoryService{}, mockFileTrackerService{}, wd),
			wantParams:   []string{"newString", "oldString", "path", "replaceAll"},
			wantRequired: []string{"newString", "oldString", "path"},
		},
		{
			name:         "glob",
			tool:         NewGlobTool(wd, config.ToolGlob{}),
			wantParams:   []string{"hidden", "limit", "path", "pattern"},
			wantRequired: []string{"pattern"},
		},
		{
			name:         "grep",
			tool:         NewGrepTool(wd, config.ToolGrep{}),
			wantParams:   []string{"caseSensitive", "include", "limit", "literal", "path", "pattern"},
			wantRequired: []string{"pattern"},
		},
		{
			name:         "question",
			tool:         NewQuestionTool(nil),
			wantParams:   []string{"questions"},
			wantRequired: []string{"questions"},
		},
		{
			name:         "skill",
			tool:         NewSkillTool(nil, nil),
			wantParams:   []string{"id"},
			wantRequired: []string{"id"},
		},
		{
			name:         "execute",
			tool:         NewExecuteTool(func() codemode.Catalog { return codemode.Catalog{} }, codemode.Options{}),
			wantParams:   []string{"code"},
			wantRequired: []string{"code"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			info := tc.tool.Info()
			require.Equal(t, tc.name, info.Name)
			require.NotEmpty(t, info.Description, "the model needs a description")

			// fantasy exposes a flat map of parameter name -> schema.
			got := make([]string, 0, len(info.Parameters))
			for name := range info.Parameters {
				got = append(got, name)
			}
			sort.Strings(got)
			require.Equal(t, tc.wantParams, got, "parameter set drifted from the OpenCode contract")

			required := append([]string(nil), info.Required...)
			sort.Strings(required)
			require.Equal(t, tc.wantRequired, required, "required set drifted from the OpenCode contract")
		})
	}
}

// TestQuestionItemSchema pins the question item schema to OpenCode's exact
// shape: question, header, options (label + description), and multiple.
func TestQuestionItemSchema(t *testing.T) {
	t.Parallel()

	var params QuestionParams
	require.NoError(t, json.Unmarshal([]byte(`{"questions":[{"question":"Pick one",
		"header":"Pick","options":[{"label":"A","description":"a"},{"label":"B","description":"b"}],
		"multiple":true}]}`), &params))
	require.Len(t, params.Questions, 1)
	item := params.Questions[0]
	require.Equal(t, "Pick one", item.Question)
	require.Equal(t, "Pick", item.Header)
	require.True(t, item.Multiple)
	require.Len(t, item.Options, 2)
	require.Equal(t, "A", item.Options[0].Label)
	require.Equal(t, "a", item.Options[0].Description)

	info := NewQuestionTool(nil).Info()
	top := make([]string, 0, len(info.Parameters))
	for name := range info.Parameters {
		top = append(top, name)
	}
	sort.Strings(top)
	require.Equal(t, []string{"questions"}, top)

	items, ok := info.Parameters["questions"].(map[string]any)["items"].(map[string]any)
	require.True(t, ok, "questions must be an array of objects")
	props, ok := items["properties"].(map[string]any)
	require.True(t, ok)
	names := make([]string, 0, len(props))
	for name := range props {
		names = append(names, name)
	}
	sort.Strings(names)
	require.Equal(t, []string{"header", "multiple", "options", "question"}, names)

	optionItems, ok := props["options"].(map[string]any)["items"].(map[string]any)
	require.True(t, ok)
	optionProps, ok := optionItems["properties"].(map[string]any)
	require.True(t, ok)
	optionNames := make([]string, 0, len(optionProps))
	for name := range optionProps {
		optionNames = append(optionNames, name)
	}
	sort.Strings(optionNames)
	require.Equal(t, []string{"description", "label"}, optionNames)
}
