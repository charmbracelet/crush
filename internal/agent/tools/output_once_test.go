package tools

import (
	"errors"
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/redact"
	"github.com/stretchr/testify/require"
)

// TestViewFileContent_ReadsViewOutput round-trips file text through the
// writer the view tool uses, so neither side can change format alone.
func TestViewFileContent_ReadsViewOutput(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		content   string
		startLine int
		hasMore   bool
	}{
		{name: "whole file", content: "package main\n\nfunc main() { print(\"a|b\") }", startLine: 1},
		{name: "trailing newline", content: "one\ntwo\n", startLine: 1},
		{name: "more lines", content: "a\n  b\n", startLine: 10, hasMore: true},
		{name: "six digit line numbers", content: "x | y\n|z|", startLine: 99998, hasMore: true},
		{name: "looks numbered", content: "     1|nested\n12|again", startLine: 1},
		{name: "secret", content: "key=[REDACTED:api-key#0a1b2c]\n", startLine: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// What the model and the user get: diagnostics after the file
			// and, with secrets, the redaction note in front.
			ctx := redact.WithEnabled(t.Context(), true)
			output := redact.Note(ctx, viewOutput(tc.content, tc.startLine, tc.hasMore)+
				"<file_diagnostics>\nError: 1|bad\n</file_diagnostics>\n")
			if tc.hasMore {
				require.Contains(t, output, "(File has more lines.")
			}
			if strings.Contains(tc.content, "[REDACTED:") {
				require.True(t, strings.HasPrefix(output, "[Crush hid "), "the note is in front")
			}

			got, ok := ViewFileContent(output, ViewResponseMetadata{})
			require.True(t, ok)
			require.Equal(t, tc.content, got)
		})
	}

	t.Run("empty file", func(t *testing.T) {
		t.Parallel()
		output := viewOutput("", 1, false)
		got, ok := ViewFileContent(output, ViewResponseMetadata{})
		require.False(t, ok)
		require.Equal(t, output, got)
	})

	t.Run("old session", func(t *testing.T) {
		t.Parallel()
		got, ok := ViewFileContent(viewOutput("new", 1, false), ViewResponseMetadata{Content: "old"})
		require.True(t, ok)
		require.Equal(t, "old", got)
	})
}

// TestBashDisplayOutput_ReadsBashOutput round-trips command output through
// the writers the bash tool uses, so neither side can change format alone.
func TestBashDisplayOutput_ReadsBashOutput(t *testing.T) {
	t.Parallel()

	ctx := redact.WithEnabled(t.Context(), true)
	cases := []struct {
		name           string
		stdout, stderr string
		err            error
		hook           string
	}{
		{name: "stdout", stdout: "a.go\nb.go\n"},
		{name: "stderr and exit", stdout: "partial", stderr: "boom\n", err: errors.New("exit status 2")},
		{name: "only stderr", stderr: "warning"},
		{name: "mentions cwd", stdout: "echo '\n\n<cwd>/x</cwd>' done\n"},
		{name: "hook feedback", stdout: "ok\n", hook: "Hook feedback: be careful"},
		{name: "secret", stdout: "token=[REDACTED:api-key#0a1b2c]\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			want := formatOutput(ctx, tc.stdout, tc.stderr, tc.err, t.TempDir())
			content := redact.Note(ctx, bashOutput(want, "/repo"))
			if tc.hook != "" {
				content += "\n" + tc.hook
			}
			require.Contains(t, content, "<cwd>/repo</cwd>")
			if strings.Contains(tc.stdout, "[REDACTED:") {
				require.True(t, strings.HasPrefix(content, "[Crush hid "), "the note is in front")
			}
			require.Equal(t, want, BashDisplayOutput(content, BashResponseMetadata{}))
		})
	}

	t.Run("no output", func(t *testing.T) {
		t.Parallel()
		content := bashOutput(formatOutput(ctx, "", "", nil, t.TempDir()), "/repo")
		require.Empty(t, BashDisplayOutput(content, BashResponseMetadata{}))
	})

	t.Run("old session", func(t *testing.T) {
		t.Parallel()
		content := bashOutput("new", "/repo")
		require.Equal(t, "old", BashDisplayOutput(content, BashResponseMetadata{Output: "old"}))
	})
}
