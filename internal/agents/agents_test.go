package agents

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func writeAgent(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	return path
}

func TestParseValid(t *testing.T) {
	t.Parallel()

	data := []byte(`---
name: reviewer
description: Reviews code changes
base: coder
model: anthropic/claude#high
mode: primary
tools: [read, grep]
disabled: true
---
Review the code carefully.
`)
	file, err := Parse("/agents/reviewer.md", data)
	require.NoError(t, err)
	require.Equal(t, "reviewer", file.ID)
	require.Equal(t, "reviewer", file.Name)
	require.Equal(t, "Reviews code changes", file.Description)
	require.Equal(t, "Review the code carefully.", file.Body)
	require.Equal(t, "coder", file.Base)
	require.Equal(t, "anthropic/claude#high", file.Model)
	require.Equal(t, "primary", file.Mode)
	require.Equal(t, []string{"read", "grep"}, file.Tools)
	require.True(t, file.Disabled)
	require.Equal(t, "/agents/reviewer.md", file.SourcePath)
}

func TestParseDefaults(t *testing.T) {
	t.Parallel()

	data := []byte(`---
description: Reviews code changes
---
Review the code carefully.
`)
	file, err := Parse("/agents/helper.md", data)
	require.NoError(t, err)
	require.Equal(t, "helper", file.ID)
	require.Equal(t, "helper", file.Name)
	require.Equal(t, "subagent", file.Mode)
	require.Empty(t, file.Base)
	require.Empty(t, file.Model)
	require.Nil(t, file.Tools)
	require.False(t, file.Disabled)
}

func TestParseNameOverridesFilename(t *testing.T) {
	t.Parallel()

	data := []byte(`---
name: reviewer
description: Reviews code changes
---
Body.
`)
	file, err := Parse("/agents/other-file.md", data)
	require.NoError(t, err)
	require.Equal(t, "reviewer", file.ID)
	require.Equal(t, "reviewer", file.Name)
}

func TestParseIDValidation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		path string
		data string
	}{
		{
			name: "invalid name",
			path: "/agents/ok.md",
			data: "---\nname: bad name\ndescription: d\n---\nbody\n",
		},
		{
			name: "invalid filename stem",
			path: "/agents/bad name.md",
			data: "---\ndescription: d\n---\nbody\n",
		},
		{
			name: "leading dash",
			path: "/agents/ok.md",
			data: "---\nname: -bad\ndescription: d\n---\nbody\n",
		},
		{
			name: "leading dot",
			path: "/agents/.hidden.md",
			data: "---\ndescription: d\n---\nbody\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := Parse(tt.path, []byte(tt.data))
			require.Error(t, err)
		})
	}
}

func TestParseMissingRequired(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		data string
	}{
		{
			name: "missing description",
			data: "---\nname: reviewer\n---\nbody\n",
		},
		{
			name: "missing body",
			data: "---\nname: reviewer\ndescription: d\n---\n   \n",
		},
		{
			name: "no frontmatter",
			data: "just a body\n",
		},
		{
			name: "unclosed frontmatter",
			data: "---\nname: reviewer\ndescription: d\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := Parse("/agents/reviewer.md", []byte(tt.data))
			require.Error(t, err)
		})
	}
}

func TestParseUnknownKeysWarnButOK(t *testing.T) {
	t.Parallel()

	data := []byte(`---
name: reviewer
description: Reviews code changes
color: red
priority: 3
---
Body.
`)
	file, err := Parse("/agents/reviewer.md", data)
	require.NoError(t, err)
	require.Equal(t, "reviewer", file.ID)
	require.Equal(t, "Reviews code changes", file.Description)
}

func TestDiscoverRecursionAndOrder(t *testing.T) {
	t.Parallel()

	dirA := t.TempDir()
	dirB := t.TempDir()

	writeAgent(t, filepath.Join(dirA, "nested", "deep"), "one.md",
		"---\ndescription: from A\n---\nbody A\n")
	writeAgent(t, dirA, "shared.md",
		"---\nname: shared\ndescription: A version\n---\nbody\n")
	writeAgent(t, dirB, "shared.md",
		"---\nname: shared\ndescription: B version\n---\nbody\n")
	writeAgent(t, dirB, "two.md",
		"---\ndescription: from B\n---\nbody B\n")
	writeAgent(t, dirB, "ignored.txt",
		"---\ndescription: not markdown\n---\nbody\n")

	files, errs := Discover([]string{dirA, dirB})
	require.Empty(t, errs)
	require.Len(t, files, 3)

	byID := make(map[string]File, len(files))
	for _, f := range files {
		byID[f.ID] = f
	}
	require.Equal(t, "from A", byID["one"].Description)
	require.Equal(t, "from B", byID["two"].Description)
	require.Equal(t, "B version", byID["shared"].Description)
}

func TestDiscoverLaterDirWins(t *testing.T) {
	t.Parallel()

	dirA := t.TempDir()
	dirB := t.TempDir()
	writeAgent(t, dirA, "x.md", "---\ndescription: A\n---\nbody\n")
	writeAgent(t, dirB, "x.md", "---\ndescription: B\n---\nbody\n")

	files, errs := Discover([]string{dirA, dirB})
	require.Empty(t, errs)
	require.Len(t, files, 1)
	require.Equal(t, "B", files[0].Description)

	files, errs = Discover([]string{dirB, dirA})
	require.Empty(t, errs)
	require.Len(t, files, 1)
	require.Equal(t, "A", files[0].Description)
}

func TestDiscoverCollectsErrors(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeAgent(t, dir, "good.md", "---\ndescription: ok\n---\nbody\n")
	writeAgent(t, dir, "bad.md", "---\nname: bad\n---\nbody\n")

	files, errs := Discover([]string{dir})
	require.Len(t, files, 1)
	require.Equal(t, "good", files[0].ID)
	require.NotEmpty(t, errs)
}
