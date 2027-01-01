package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"unicode/utf8"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"
)

func TestWebFetchLargePage(t *testing.T) {
	t.Parallel()

	page := strings.Repeat("a", LargeContentThreshold) + strings.Repeat("b", 100)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(page))
	}))
	t.Cleanup(server.Close)

	run := func(t *testing.T, dir string, readers []string) string {
		t.Helper()
		input, err := json.Marshal(WebFetchParams{URL: server.URL})
		require.NoError(t, err)
		response, err := NewWebFetchTool(dir, server.Client(), readers).Run(context.Background(), fantasy.ToolCall{
			ID:    "web-fetch-large",
			Name:  WebFetchToolName,
			Input: string(input),
		})
		require.NoError(t, err)
		require.False(t, response.IsError, response.Content)
		return response.Content
	}

	t.Run("saves to a file when view and grep are available", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		content := run(t, dir, []string{ViewToolName, GrepToolName})
		require.Contains(t, content, "Use the view and grep tools to analyze this file.")
		require.NotContains(t, content, "aaaa")

		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		require.Len(t, entries, 1)
		require.Contains(t, content, "Content saved to: "+dir)
	})

	t.Run("names only view when grep is disabled", func(t *testing.T) {
		t.Parallel()

		content := run(t, t.TempDir(), []string{ViewToolName})
		require.Contains(t, content, "Use the view tool to analyze this file.")
	})

	t.Run("describes the fallback it will use", func(t *testing.T) {
		t.Parallel()

		info := NewWebFetchTool(t.TempDir(), server.Client(), []string{ViewToolName}).Info()
		require.Contains(t, info.Description, "saved to a temp file for view.")
		info = NewWebFetchTool(t.TempDir(), server.Client(), nil).Info()
		require.Contains(t, info.Description, "truncated to their first 50KB.")
		require.NotContains(t, info.Description, "saved")
	})

	t.Run("truncates inline when view is disabled", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		content := run(t, dir, nil)
		require.Contains(t, content, strings.Repeat("a", LargeContentThreshold))
		require.NotContains(t, content, "ab")
		require.NotContains(t, content, "saved to")
		require.Contains(t, content, "truncated to its first 50000 of 50100 bytes")

		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		require.Empty(t, entries)
	})
}

func TestWebFetchTruncatesOnRuneBoundary(t *testing.T) {
	t.Parallel()

	// "é" is two bytes and straddles the cutoff: one byte before it, one after.
	prefix := strings.Repeat("a", LargeContentThreshold-1)
	page := prefix + "é" + strings.Repeat("b", 100)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte(page))
	}))
	t.Cleanup(server.Close)

	input, err := json.Marshal(WebFetchParams{URL: server.URL})
	require.NoError(t, err)
	response, err := NewWebFetchTool(t.TempDir(), server.Client(), nil).Run(context.Background(), fantasy.ToolCall{
		ID:    "web-fetch-rune",
		Name:  WebFetchToolName,
		Input: string(input),
	})
	require.NoError(t, err)
	require.False(t, response.IsError, response.Content)
	require.True(t, utf8.ValidString(response.Content))
	require.Equal(t, fmt.Sprintf("Fetched content from %s:\n\n%s\n\nThe page was truncated to its first %d of %d bytes.", server.URL, prefix, len(prefix), len(page)), response.Content)
}

func TestTruncateUTF8(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		in   string
		max  int
		want string
	}{
		"fits":                 {"héllo", 10, "héllo"},
		"exact length":         {"héllo", 6, "héllo"},
		"ascii cut":            {"hello", 3, "hel"},
		"two-byte rune split":  {"aé", 2, "a"},
		"four-byte rune split": {"a😀b", 3, "a"},
		"cut after rune":       {"a😀b", 5, "a😀"},
		"rune at start":        {"😀", 2, ""},
		"zero":                 {"abc", 0, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := TruncateUTF8(tc.in, tc.max)
			require.Equal(t, tc.want, got)
			require.True(t, utf8.ValidString(got))
			require.LessOrEqual(t, len(got), tc.max)
		})
	}
}
