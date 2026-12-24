package tools

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// Paths in the directories a session was given read without asking; the
// directories around them do not.
func TestInRoots(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	inner := filepath.Join(root, "inner")
	require.NoError(t, os.Mkdir(inner, 0o755))
	sibling := root + "-sibling"
	ctx := WithRoots(context.Background(), []string{inner})
	real, err := filepath.EvalSymlinks(inner)
	require.NoError(t, err)

	require.True(t, inRoots(ctx, real))
	require.True(t, inRoots(ctx, filepath.Join(real, "a", "b.go")))
	require.False(t, inRoots(ctx, filepath.Dir(real)))
	require.False(t, inRoots(ctx, sibling))
	require.False(t, inRoots(ctx, real+"-other"))
	require.False(t, inRoots(context.Background(), real))
}
