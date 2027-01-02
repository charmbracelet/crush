//go:build go1.27

package sdk

import (
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
	"testing"
)

// Each workspace in the list carries its whole config, and a client may
// poll it: reading the list must not cost as much again as the list.
func TestDecodeWorkspacesKeepsNoConfig(t *testing.T) {
	models := make([]map[string]any, 400)
	for i := range models {
		models[i] = map[string]any{"id": fmt.Sprintf("model-%d", i), "name": strings.Repeat("n", 100), "context_window": 200000}
	}
	config, _ := json.Marshal(map[string]any{"providers": map[string]any{"p": map[string]any{"models": models}}})
	var b strings.Builder
	b.WriteString("[")
	for i := range 20 {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"id":"ws%d","path":"/p%d","permission_mode":"yolo","config":%s}`, i, i, config)
	}
	b.WriteString("]")
	list := b.String()

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	got, err := decodeWorkspaces(strings.NewReader(list))
	runtime.ReadMemStats(&after)
	if err != nil || len(got) != 20 || got[19] != (WorkspaceInfo{ID: "ws19", Path: "/p19", PermissionMode: PermissionModeYolo}) {
		t.Fatalf("decodeWorkspaces = %d entries, %v", len(got), err)
	}
	if n := after.TotalAlloc - before.TotalAlloc; n > uint64(len(list))/32 {
		t.Errorf("reading a %d byte list allocated %d bytes", len(list), n)
	}
}
