package model

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIsAuthTimeout(t *testing.T) {
	t.Parallel()
	require.True(t, isAuthTimeout(fmt.Errorf("sign in: %w", context.DeadlineExceeded)))
	require.True(t, isAuthTimeout(errors.New("authorization cancelled: context canceled")))
	require.False(t, isAuthTimeout(fmt.Errorf(`MCP server "srv" did not answer tools/list within 10s: %w`, context.DeadlineExceeded)))
}
