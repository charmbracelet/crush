package tools

import (
	"context"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"
)

type aliasTestTool struct {
	name string
}

func (t *aliasTestTool) Info() fantasy.ToolInfo {
	return fantasy.ToolInfo{Name: t.name}
}

func (t *aliasTestTool) Run(_ context.Context, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
	return fantasy.ToolResponse{}, nil
}

func (t *aliasTestTool) ProviderOptions() fantasy.ProviderOptions     { return nil }
func (t *aliasTestTool) SetProviderOptions(_ fantasy.ProviderOptions) {}

func aliasTools(names ...string) []fantasy.AgentTool {
	out := make([]fantasy.AgentTool, 0, len(names))
	for _, name := range names {
		out = append(out, &aliasTestTool{name: name})
	}
	return out
}

func TestNewAliasResolverFiltersAliases(t *testing.T) {
	t.Parallel()

	resolver := NewAliasResolver(
		map[string]string{
			"read":   "view",
			"search": "grep",
			"bad":    "missing",
			"view":   "grep",
			"self":   "self",
			"":       "view",
		},
		map[string]string{
			"read": "grep",
			"list": "ls",
		},
		aliasTools("view", "grep", "ls"),
	)

	for alias, expected := range map[string]string{
		"read":   "grep",
		"list":   "ls",
		"search": "grep",
	} {
		got, ok := resolver.Resolve(alias)
		require.True(t, ok, "alias %q should resolve", alias)
		require.Equal(t, expected, got)
	}

	for _, alias := range []string{"bad", "view", "self", "", "missing"} {
		_, ok := resolver.Resolve(alias)
		require.False(t, ok, "alias %q should not resolve", alias)
	}
}

func TestAliasResolverRepairToolCall(t *testing.T) {
	t.Parallel()

	resolver := NewAliasResolver(
		map[string]string{"read": "view"},
		nil,
		aliasTools("view"),
	)
	ctx := context.Background()

	t.Run("alias", func(t *testing.T) {
		original := fantasy.ToolCallContent{
			ToolCallID: "call-1",
			ToolName:   "read",
			Input:      `{"path":"file.go"}`,
		}
		repaired, err := resolver.RepairToolCall(ctx, fantasy.ToolCallRepairOptions{OriginalToolCall: original})
		require.NoError(t, err)
		require.NotNil(t, repaired)
		require.Equal(t, "view", repaired.ToolName)
		require.Equal(t, original.ToolCallID, repaired.ToolCallID)
		require.Equal(t, original.Input, repaired.Input)
		require.Equal(t, "read", original.ToolName)
	})

	t.Run("no alias", func(t *testing.T) {
		repaired, err := resolver.RepairToolCall(ctx, fantasy.ToolCallRepairOptions{
			OriginalToolCall: fantasy.ToolCallContent{ToolName: "unknown"},
		})
		require.NoError(t, err)
		require.Nil(t, repaired)
	})
}
