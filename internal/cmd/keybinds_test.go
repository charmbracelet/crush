package cmd

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/keybinds"
	"github.com/invopop/jsonschema"
	"github.com/stretchr/testify/require"
)

func TestKeybindsSchemaListsEveryKeybind(t *testing.T) {
	t.Parallel()

	schema := new(jsonschema.Reflector).Reflect(&config.Config{})
	setKeybindsProperties(schema)
	prop, ok := schema.Definitions["Config"].Properties.Get("keybinds")
	require.True(t, ok)
	require.Equal(t, jsonschema.FalseSchema, prop.AdditionalProperties)

	for _, s := range keybinds.All() {
		p, ok := prop.Properties.Get(s.Name)
		require.True(t, ok, s.Name)
		require.Contains(t, p.Description, "Default: ")
		a, ok := prop.Properties.Get(s.Action)
		require.True(t, ok, s.Action)
		require.Contains(t, a.Description, s.Category)
	}
}

func TestKeybindsOutput(t *testing.T) {
	require.NoError(t, keybinds.Load(nil))
	var accept []*keybinds.Spec
	for _, s := range keybinds.All() {
		if s.Name == "models.accept" || s.Name == "quit.press" {
			accept = append(accept, s)
		}
	}
	require.Len(t, accept, 2)

	var table bytes.Buffer
	require.NoError(t, writeKeybindsTable(&table, accept))
	require.Equal(t, "KEYBIND        KEYS               DEFAULT\n"+
		"models.accept  enter, ctrl+y      \n"+
		"quit.press     enter, \" \", space  \n", table.String())

	var out bytes.Buffer
	require.NoError(t, writeKeybindsJSON(&out, accept))
	var got []keybindJSON
	require.NoError(t, json.Unmarshal(out.Bytes(), &got))
	require.Equal(t, keybindJSON{
		Name: "models.accept", Category: "models", Action: "accept",
		Keys: []string{"enter", "ctrl+y"}, Defaults: []string{"enter", "ctrl+y"},
	}, got[0])
}
