package tools

import (
	"encoding/json"
	"sort"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"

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
			wantParams:   []string{"auto_background_after", "command", "description", "run_in_background", "working_dir"},
			wantRequired: []string{"command", "description"},
		},
		{
			name:         "read",
			tool:         NewReadTool(nil, perms, mockFileTracker{}, nil, wd),
			wantParams:   []string{"file_path", "limit", "offset"},
			wantRequired: []string{"file_path"},
		},
		{
			name:         "write",
			tool:         NewWriteTool(nil, perms, &mockHistoryService{}, mockFileTrackerService{}, wd),
			wantParams:   []string{"content", "file_path"},
			wantRequired: []string{"content", "file_path"},
		},
		{
			name:         "edit",
			tool:         NewEditTool(nil, perms, &mockHistoryService{}, mockFileTrackerService{}, wd),
			wantParams:   []string{"file_path", "new_string", "old_string", "replace_all"},
			wantRequired: []string{"file_path", "new_string", "old_string"},
		},
		{
			name:         "glob",
			tool:         NewGlobTool(wd, config.ToolGlob{}),
			wantParams:   []string{"path", "pattern"},
			wantRequired: []string{"pattern"},
		},
		{
			name:         "grep",
			tool:         NewGrepTool(wd, config.ToolGrep{}),
			wantParams:   []string{"include", "literal", "path", "pattern"},
			wantRequired: []string{"pattern"},
		},
		{
			name:         "question",
			tool:         NewQuestionTool(nil),
			wantParams:   []string{"confirm_description", "confirm_title", "questions"},
			wantRequired: []string{"questions"},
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

// TestQuestionItemOptionsWireName pins the question item schema: the model
// sends "options", never the deprecated "choices" wire name.
func TestQuestionItemOptionsWireName(t *testing.T) {
	t.Parallel()

	var item QuestionItem
	require.NoError(t, json.Unmarshal([]byte(`{"type":"single_choice","question":"Pick",
		"description":"d","options":[{"id":"a","label":"A"}]}`), &item))

	require.Len(t, item.Options, 1)
	require.Equal(t, "a", item.Options[0].ID)
	require.Empty(t, item.Choices, "\"choices\" must no longer be populated")
	require.Len(t, item.GetChoices(), 1)

	// The deprecated Go field still feeds GetChoices when no options were sent.
	item.Options = nil
	item.Choices = []QuestionChoice{{ID: "b", Label: "B"}}
	require.Equal(t, "b", item.GetChoices()[0].ID)
}
