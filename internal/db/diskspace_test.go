//go:build (darwin && (amd64 || arm64)) || (freebsd && (amd64 || arm64)) || (linux && (386 || amd64 || arm || arm64 || loong64 || ppc64le || riscv64 || s390x)) || (windows && (386 || amd64 || arm64))

package db

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestConnect_RefusesWorkWhenDiskIsFull(t *testing.T) {
	t.Cleanup(ResetPool)

	dataDir := t.TempDir()
	var free atomic.Uint64
	free.Store(minFreeBytes - 1)

	orig := diskFree
	diskFree = func(dir string) (uint64, bool) {
		if filepath.Clean(dir) == filepath.Clean(dataDir) {
			return free.Load(), true
		}
		return orig(dir)
	}
	t.Cleanup(func() { diskFree = orig })

	ctx := context.Background()

	_, err := Connect(ctx, dataDir)
	require.ErrorIs(t, err, ErrDiskFull, "should not open the database on a full disk")

	free.Store(minFreeBytes)
	conn, err := Connect(ctx, dataDir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = Release(dataDir) })

	_, err = conn.ExecContext(ctx, "CREATE TABLE t (v INTEGER)")
	require.NoError(t, err)

	free.Store(0)
	_, err = conn.ExecContext(ctx, "INSERT INTO t VALUES (1)")
	require.ErrorIs(t, err, ErrDiskFull)
	require.ErrorIs(t, conn.QueryRowContext(ctx, "SELECT v FROM t").Err(), ErrDiskFull)
	_, err = conn.BeginTx(ctx, nil)
	require.ErrorIs(t, err, ErrDiskFull)
	require.ErrorIs(t, conn.PingContext(ctx), ErrDiskFull)

	free.Store(minFreeBytes)
	_, err = conn.ExecContext(ctx, "INSERT INTO t VALUES (1)")
	require.NoError(t, err, "should recover once space is freed")
	var n int
	require.NoError(t, conn.QueryRowContext(ctx, "SELECT count(*) FROM t").Scan(&n))
	require.Equal(t, 1, n)
}
