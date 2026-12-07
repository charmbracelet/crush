package lsp

import (
	"slices"
	"testing"

	powernapconfig "github.com/charmbracelet/x/powernap/pkg/config"
	"github.com/stretchr/testify/require"
)

func TestCandidateIndexForFile(t *testing.T) {
	t.Parallel()

	idx := buildCandidateIndex(map[string]*powernapconfig.ServerConfig{
		"gopls":       {FileTypes: []string{"go"}},
		"typescript":  {FileTypes: []string{"typescript"}},
		"tsx":         {FileTypes: []string{".tsx"}},
		"definitions": {FileTypes: []string{"d.ts"}},
		"rust":        {FileTypes: []string{"rust"}},
		"everything":  {},
	})

	tests := []struct {
		file string
		want []string
	}{
		{"main.go", []string{"gopls", "everything"}},
		{"foo.ts", []string{"typescript", "everything"}},
		{"foo.tsx", []string{"tsx", "everything"}},
		{"foo.d.ts", []string{"definitions", "typescript", "everything"}},
		{"lib.rs", []string{"rust", "everything"}},
	}

	for _, tt := range tests {
		t.Run(tt.file, func(t *testing.T) {
			t.Parallel()
			got := idx.forFile(tt.file)
			for _, name := range tt.want {
				require.True(t, slices.Contains(got, name),
					"%s should be a candidate for %s", name, tt.file)
			}
		})
	}
}

func TestCandidateIndexForFileExcludesUnrelated(t *testing.T) {
	t.Parallel()

	idx := buildCandidateIndex(map[string]*powernapconfig.ServerConfig{
		"gopls": {FileTypes: []string{"go"}},
		"rust":  {FileTypes: []string{"rust"}},
	})

	got := idx.forFile("main.go")
	require.Contains(t, got, "gopls")
	require.NotContains(t, got, "rust")
}

func TestCandidateIndexIsSupersetOfHandles(t *testing.T) {
	t.Parallel()

	servers := map[string]*powernapconfig.ServerConfig{
		"gopls":       {Command: "gopls", FileTypes: []string{"go"}},
		"typescript":  {Command: "typescript-language-server", FileTypes: []string{"typescript"}},
		"definitions": {Command: "definitions", FileTypes: []string{"d.ts"}},
		"everything":  {},
	}
	idx := buildCandidateIndex(servers)

	workDir := t.TempDir()
	for _, file := range []string{"main.go", "foo.ts", "foo.d.ts", "README.md"} {
		candidates := idx.forFile(file)
		for name, server := range servers {
			if handles(server, file, workDir) {
				require.True(t, slices.Contains(candidates, name),
					"%s handles %s but was not a candidate", name, file)
			}
		}
	}
}
