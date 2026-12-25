package agent

import (
	"encoding/json"
	"sort"
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

// toolFootprintBudget bounds the bytes of every built-in tool's description
// and schema in a default interactive session. Each byte is sent on every
// request; raise it only for a tool that measurably earns its cost.
const toolFootprintBudget = 24 * 1024

// TestToolFootprint logs each built-in tool's size (run with -v) and fails
// when the default set outgrows toolFootprintBudget.
func TestToolFootprint(t *testing.T) {
	t.Parallel()
	c, _ := newOverrideTestCoordinator(t)
	c.interactive = true
	built, err := c.buildTools(t.Context(), c.cfg.Config().Agents[config.AgentCoder], false, Model{CatwalkCfg: catwalk.Model{ContextWindow: 200000}})
	require.NoError(t, err)

	type size struct {
		name         string
		desc, schema int
	}
	var sizes []size
	total := 0
	for _, tl := range built {
		info := tl.Info()
		schema, err := json.Marshal(map[string]any{"type": "object", "properties": info.Parameters, "required": info.Required})
		require.NoError(t, err)
		sizes = append(sizes, size{info.Name, len(info.Description), len(schema)})
		total += len(info.Description) + len(schema)
	}
	sort.Slice(sizes, func(i, j int) bool { return sizes[i].desc+sizes[i].schema > sizes[j].desc+sizes[j].schema })
	for _, s := range sizes {
		t.Logf("%-20s %6d bytes (description %d, schema %d)", s.name, s.desc+s.schema, s.desc, s.schema)
	}
	t.Logf("%-20s %6d bytes across %d tools", "total", total, len(sizes))
	require.LessOrEqual(t, total, toolFootprintBudget, "built-in tools outgrew their budget; see .agents/skills/new-tools")
}
