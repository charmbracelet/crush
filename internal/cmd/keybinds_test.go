package cmd

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/charmbracelet/crush/internal/keybinds"
	"github.com/stretchr/testify/require"
)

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
