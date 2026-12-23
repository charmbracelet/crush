package pathrank

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTier(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		path     string
		query    string
		wantTier int
	}{
		{
			name:     "exact stem",
			path:     "internal/ui/chat/user.go",
			query:    "user",
			wantTier: tierExactName,
		},
		{
			name:     "basename prefix",
			path:     "internal/ui/model/chat.go",
			query:    "chat.g",
			wantTier: tierPrefixName,
		},
		{
			name:     "path segment exact",
			path:     "internal/ui/chat/mcp.go",
			query:    "chat",
			wantTier: tierPathSegment,
		},
		{
			name:     "fallback",
			path:     "internal/ui/chat/search.go",
			query:    "user",
			wantTier: tierFallback,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := Tier(tt.path, tt.query)
			require.Equal(t, tt.wantTier, got)
		})
	}
}

// TestHasPathSegmentMatchesFields verifies the allocation-free segment scan
// agrees with splitting the path on separators.
func TestHasPathSegmentMatchesFields(t *testing.T) {
	t.Parallel()

	fields := func(pathLower, queryLower string) bool {
		return slices.Contains(strings.FieldsFunc(pathLower, func(r rune) bool {
			return r == '/' || r == '\\'
		}), queryLower)
	}
	paths := []string{
		"", "/", "//", "a", "a/b", "/a/b/", `a\b\c`, "a//b", "internal/ui/chat/mcp.go",
		`mixed\path/chat\x`, "chat", "xchat/chatx", "ui/chat",
	}
	queries := []string{"", "a", "b", "c", "chat", "ui", "mcp.go", "ui/chat", "x", "path"}
	for _, p := range paths {
		for _, q := range queries {
			require.Equalf(t, fields(p, q), hasPathSegment(p, q), "path %q query %q", p, q)
		}
	}
}
