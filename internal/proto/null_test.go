package proto

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestUnmarshalJSONNull guards against a JSON null crashing the decoders
// that unmarshal into an aux pointer: decoding null through &aux nils the
// pointer, and the field copies that follow dereference it.
func TestUnmarshalJSONNull(t *testing.T) {
	t.Parallel()

	for name, v := range map[string]json.Unmarshaler{
		"AgentEvent":              &AgentEvent{},
		"MCPEvent":                &MCPEvent{},
		"MCPClientInfo":           &MCPClientInfo{},
		"Message":                 &Message{},
		"Attachment":              &Attachment{},
		"PermissionRequest":       &PermissionRequest{},
		"CreatePermissionRequest": &CreatePermissionRequest{},
		"LSPEvent":                &LSPEvent{},
		"LSPClientInfo":           &LSPClientInfo{},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			require.NotPanics(t, func() { _ = v.UnmarshalJSON([]byte("null")) })
		})
	}

	var grant PermissionGrant
	require.NotPanics(t, func() {
		_ = json.Unmarshal([]byte(`{"permission":null}`), &grant)
	})
}
