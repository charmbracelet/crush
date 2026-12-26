package backend

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// newTestBackend returns a Backend whose teardown path skips any
// real [app.App] shutdown work. Useful for state-machine tests that
// install synthetic workspaces directly via insertTestWorkspace.
func newTestBackend(t *testing.T) (*Backend, *atomic.Int32) {
	t.Helper()
	var shutdownCount atomic.Int32
	b := &Backend{
		workspaces:   csync.NewMap[string, *Workspace](),
		pathIndex:    make(map[string]string),
		ctx:          context.Background(),
		createGrace:  50 * time.Millisecond,
		idleShutdown: true,
		autoClose:    true,
		shutdownFn:   func() { shutdownCount.Add(1) },
	}
	return b, &shutdownCount
}

// insertTestWorkspace installs a synthetic workspace into b at the
// given resolved path. Its shutdownFn is recorded in the returned
// counter so tests can assert it ran exactly once.
func insertTestWorkspace(t *testing.T, b *Backend, key string) (*Workspace, *atomic.Int32) {
	t.Helper()
	var shutdowns atomic.Int32
	ws := &Workspace{
		ID:           uuid.New().String(),
		Path:         key,
		resolvedPath: key,
		clients:      make(map[string]*clientState),
		shutdownFn:   func() { shutdowns.Add(1) },
	}
	b.mu.Lock()
	b.workspaces.Set(ws.ID, ws)
	b.pathIndex[key] = ws.ID
	b.mu.Unlock()
	return ws, &shutdowns
}

func newClientID(t *testing.T) string {
	t.Helper()
	return uuid.New().String()
}

func TestResolveWorkspaceKey_AbsoluteAndSymlink(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	real, err := filepath.EvalSymlinks(tmp)
	require.NoError(t, err)

	got, err := resolveWorkspaceKey(tmp)
	require.NoError(t, err)
	require.Equal(t, real, got)
}

func TestResolveWorkspaceKey_NonExistentFallback(t *testing.T) {
	t.Parallel()

	missing := filepath.Join(t.TempDir(), "does", "not", "exist")
	got, err := resolveWorkspaceKey(missing)
	require.NoError(t, err)
	abs, err := filepath.Abs(missing)
	require.NoError(t, err)
	require.Equal(t, abs, got)
}

func TestValidateClientID(t *testing.T) {
	t.Parallel()

	_, err := validateClientID("")
	require.ErrorIs(t, err, ErrInvalidClientID)
	_, err = validateClientID("not-a-uuid")
	require.ErrorIs(t, err, ErrInvalidClientID)

	id := uuid.New().String()
	got, err := validateClientID(id)
	require.NoError(t, err)
	require.Equal(t, id, got)
}

func TestRegisterClient_Idempotent(t *testing.T) {
	t.Parallel()

	b, _ := newTestBackend(t)
	ws, _ := insertTestWorkspace(t, b, "/tmp/a")

	cid := newClientID(t)
	b.registerClient(ws, cid)
	b.registerClient(ws, cid)

	ws.clientsMu.Lock()
	defer ws.clientsMu.Unlock()
	require.Len(t, ws.clients, 1)
	require.NotNil(t, ws.clients[cid].holdTimer)
	require.Equal(t, 0, ws.clients[cid].streams)
}

func TestAttachClient_ConsumesHold(t *testing.T) {
	t.Parallel()

	b, _ := newTestBackend(t)
	ws, shutdowns := insertTestWorkspace(t, b, "/tmp/a")

	cid := newClientID(t)
	b.registerClient(ws, cid)
	require.NoError(t, b.AttachClient(ws.ID, cid))

	ws.clientsMu.Lock()
	require.Len(t, ws.clients, 1)
	require.Nil(t, ws.clients[cid].holdTimer, "attach must stop the grace timer")
	require.Equal(t, 1, ws.clients[cid].streams)
	ws.clientsMu.Unlock()

	// Wait past the grace window: a stopped timer must not fire.
	time.Sleep(150 * time.Millisecond)
	require.Equal(t, int32(0), shutdowns.Load(), "workspace must not be torn down while attached")
}

func TestAttachClient_WithoutPriorCreate(t *testing.T) {
	t.Parallel()

	b, _ := newTestBackend(t)
	ws, _ := insertTestWorkspace(t, b, "/tmp/a")

	cid := newClientID(t)
	require.NoError(t, b.AttachClient(ws.ID, cid))

	ws.clientsMu.Lock()
	defer ws.clientsMu.Unlock()
	require.Len(t, ws.clients, 1)
	require.Equal(t, 1, ws.clients[cid].streams)
	require.Nil(t, ws.clients[cid].holdTimer)
}

func TestAttachClient_DuplicateStreams(t *testing.T) {
	t.Parallel()

	b, _ := newTestBackend(t)
	ws, shutdowns := insertTestWorkspace(t, b, "/tmp/a")

	cid := newClientID(t)
	require.NoError(t, b.AttachClient(ws.ID, cid))
	require.NoError(t, b.AttachClient(ws.ID, cid))

	ws.clientsMu.Lock()
	require.Equal(t, 2, ws.clients[cid].streams)
	ws.clientsMu.Unlock()

	b.DetachClient(ws.ID, cid)
	ws.clientsMu.Lock()
	require.Equal(t, 1, ws.clients[cid].streams)
	ws.clientsMu.Unlock()
	require.Equal(t, int32(0), shutdowns.Load())

	b.DetachClient(ws.ID, cid)
	require.Equal(t, int32(1), shutdowns.Load(), "second detach tears down the workspace")
}

func TestDetachClient_LastStreamTearsDown(t *testing.T) {
	t.Parallel()

	b, srvShutdowns := newTestBackend(t)
	ws, wsShutdowns := insertTestWorkspace(t, b, "/tmp/a")

	cid := newClientID(t)
	b.registerClient(ws, cid)
	require.NoError(t, b.AttachClient(ws.ID, cid))
	b.DetachClient(ws.ID, cid)

	require.Equal(t, int32(1), wsShutdowns.Load())
	require.Equal(t, int32(1), srvShutdowns.Load(), "last workspace shut down must trigger server shutdown")
	_, err := b.GetWorkspace(ws.ID)
	require.ErrorIs(t, err, ErrWorkspaceNotFound)
}

func TestHoldExpiry_TearsDown(t *testing.T) {
	t.Parallel()

	b, srvShutdowns := newTestBackend(t)
	ws, wsShutdowns := insertTestWorkspace(t, b, "/tmp/a")

	cid := newClientID(t)
	b.registerClient(ws, cid)

	require.Eventually(t, func() bool {
		return wsShutdowns.Load() == 1 && srvShutdowns.Load() == 1
	}, 1*time.Second, 5*time.Millisecond)
}

func TestReleaseHold_NoStreams(t *testing.T) {
	t.Parallel()

	b, _ := newTestBackend(t)
	ws, shutdowns := insertTestWorkspace(t, b, "/tmp/a")

	cid := newClientID(t)
	b.registerClient(ws, cid)
	require.NoError(t, b.releaseHold(ws.ID, cid))

	require.Equal(t, int32(1), shutdowns.Load())
	// Idempotent.
	require.NoError(t, b.releaseHold(ws.ID, cid))
	require.Equal(t, int32(1), shutdowns.Load())
}

func TestReleaseHold_WithActiveStream(t *testing.T) {
	t.Parallel()

	b, _ := newTestBackend(t)
	ws, shutdowns := insertTestWorkspace(t, b, "/tmp/a")

	cid := newClientID(t)
	b.registerClient(ws, cid)
	require.NoError(t, b.AttachClient(ws.ID, cid))
	require.NoError(t, b.releaseHold(ws.ID, cid))

	ws.clientsMu.Lock()
	require.Equal(t, 1, ws.clients[cid].streams)
	require.Nil(t, ws.clients[cid].holdTimer)
	ws.clientsMu.Unlock()
	require.Equal(t, int32(0), shutdowns.Load())

	b.DetachClient(ws.ID, cid)
	require.Equal(t, int32(1), shutdowns.Load())
}

func TestReleaseHoldThenAttach(t *testing.T) {
	t.Parallel()

	b, _ := newTestBackend(t)
	ws, shutdowns := insertTestWorkspace(t, b, "/tmp/a")

	cid := newClientID(t)
	require.NoError(t, b.releaseHold(ws.ID, cid)) // no entry yet — no-op.
	require.NoError(t, b.AttachClient(ws.ID, cid))
	ws.clientsMu.Lock()
	require.Equal(t, 1, ws.clients[cid].streams)
	ws.clientsMu.Unlock()
	require.NoError(t, b.releaseHold(ws.ID, cid)) // hold-only no-op (no hold timer).
	require.Equal(t, int32(0), shutdowns.Load())
	b.DetachClient(ws.ID, cid)
	require.Equal(t, int32(1), shutdowns.Load())
}

func TestRefcountWithSecondClient(t *testing.T) {
	t.Parallel()

	b, _ := newTestBackend(t)
	ws, shutdowns := insertTestWorkspace(t, b, "/tmp/a")

	cidA := newClientID(t)
	cidB := newClientID(t)
	b.registerClient(ws, cidA)
	require.NoError(t, b.AttachClient(ws.ID, cidA))
	b.registerClient(ws, cidB)
	require.NoError(t, b.AttachClient(ws.ID, cidB))

	b.DetachClient(ws.ID, cidA)
	ws.clientsMu.Lock()
	require.Contains(t, ws.clients, cidB)
	require.NotContains(t, ws.clients, cidA)
	ws.clientsMu.Unlock()
	require.Equal(t, int32(0), shutdowns.Load(), "workspace survives while second client attached")

	b.DetachClient(ws.ID, cidB)
	require.Equal(t, int32(1), shutdowns.Load())
}

func TestAttachClient_InvalidID(t *testing.T) {
	t.Parallel()

	b, _ := newTestBackend(t)
	ws, _ := insertTestWorkspace(t, b, "/tmp/a")

	require.ErrorIs(t, b.AttachClient(ws.ID, ""), ErrInvalidClientID)
	require.ErrorIs(t, b.AttachClient(ws.ID, "not-a-uuid"), ErrInvalidClientID)
}

func TestDeleteWorkspace_RejectsBadClientID(t *testing.T) {
	t.Parallel()

	b, _ := newTestBackend(t)
	ws, _ := insertTestWorkspace(t, b, "/tmp/a")

	require.ErrorIs(t, b.DeleteWorkspace(ws.ID, ""), ErrInvalidClientID)
	require.ErrorIs(t, b.DeleteWorkspace(ws.ID, "not-a-uuid"), ErrInvalidClientID)
}

// TestHoldExpiry_RaceWithAttach checks that, when the grace timer fires
// while a concurrent AttachClient call is in flight, the workspace ends
// up either fully attached or fully torn down — never in a half-state.
func TestHoldExpiry_RaceWithAttach(t *testing.T) {
	t.Parallel()

	for i := range 50 {
		b, _ := newTestBackend(t)
		// Tighten the grace window further to force the race.
		b.createGrace = 1 * time.Millisecond
		ws, shutdowns := insertTestWorkspace(t, b, "/tmp/race")

		cid := newClientID(t)
		b.registerClient(ws, cid)
		// Attach concurrently with the very short grace timer.
		errCh := make(chan error, 1)
		go func() { errCh <- b.AttachClient(ws.ID, cid) }()
		<-errCh

		// Wait for any pending timer to settle.
		time.Sleep(10 * time.Millisecond)

		ws.clientsMu.Lock()
		gotShutdown := shutdowns.Load() == 1
		cs, present := ws.clients[cid]
		var (
			gotStreams   int
			gotHoldTimer *time.Timer
		)
		if present {
			gotStreams = cs.streams
			gotHoldTimer = cs.holdTimer
		}
		ws.clientsMu.Unlock()
		// Either the workspace was torn down OR the client is
		// attached with streams==1 and the hold timer cleared.
		// The state must be consistent: if shutdown, client is
		// gone; if attached, no teardown and streams==1.
		if gotShutdown {
			require.False(t, present, "iter %d: shutdown but client still present", i)
		} else {
			require.True(t, present, "iter %d: not shutdown but client missing", i)
			require.Equal(t, 1, gotStreams, "iter %d: attach winner must leave streams=1", i)
			require.Nil(t, gotHoldTimer, "iter %d: attach winner must clear holdTimer", i)
		}
	}
}

// TestConcurrentAttachDetach exercises the state machine under
// parallel attach/detach pressure with the race detector.
func TestConcurrentAttachDetach(t *testing.T) {
	t.Parallel()

	b, _ := newTestBackend(t)
	ws, _ := insertTestWorkspace(t, b, "/tmp/a")

	cid := newClientID(t)
	b.registerClient(ws, cid)
	require.NoError(t, b.AttachClient(ws.ID, cid)) // ensure refcount stays > 0.

	const n = 50
	var wg sync.WaitGroup
	wg.Add(n)
	for range n {
		go func() {
			defer wg.Done()
			cid2 := newClientID(t)
			_ = b.AttachClient(ws.ID, cid2)
			b.DetachClient(ws.ID, cid2)
		}()
	}
	wg.Wait()

	ws.clientsMu.Lock()
	defer ws.clientsMu.Unlock()
	require.Len(t, ws.clients, 1)
	require.Contains(t, ws.clients, cid)
}

// TestPathDedupe_FullCreate exercises CreateWorkspace end-to-end
// (config init, real app.App). Two CreateWorkspace calls at the same
// path return the same workspace ID and share the clients map.
func TestPathDedupe_FullCreate(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	cwd := t.TempDir()
	dataDir := t.TempDir()

	b := New(context.Background(), nil, "", func() {})
	b.SetCreateGrace(2 * time.Second)
	t.Cleanup(func() { drainBackend(t, b) })

	cidA := uuid.New().String()
	cidB := uuid.New().String()

	wsA, protoA, err := b.CreateWorkspace(protoWS(cwd, dataDir, cidA))
	require.NoError(t, err)
	require.NotEmpty(t, protoA.ID)
	require.Equal(t, protoA.DataDir, wsA.Cfg.Config().Options.DataDirectory)

	wsB, protoB, err := b.CreateWorkspace(protoWS(cwd, dataDir, cidB))
	require.NoError(t, err)
	require.Equal(t, wsA.ID, wsB.ID, "second create at same path must return existing workspace")
	require.Equal(t, protoA.ID, protoB.ID)

	wsA.clientsMu.Lock()
	require.Contains(t, wsA.clients, cidA)
	require.Contains(t, wsA.clients, cidB)
	wsA.clientsMu.Unlock()
}

// TestPathDedupe_DifferentPaths_DifferentWorkspaces confirms that two
// CreateWorkspace calls at distinct paths produce distinct workspaces.
func TestPathDedupe_DifferentPaths_DifferentWorkspaces(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	cwdA := t.TempDir()
	cwdB := t.TempDir()
	dataA := t.TempDir()
	dataB := t.TempDir()

	b := New(context.Background(), nil, "", func() {})
	b.SetCreateGrace(2 * time.Second)
	t.Cleanup(func() { drainBackend(t, b) })

	wsA, _, err := b.CreateWorkspace(protoWS(cwdA, dataA, uuid.New().String()))
	require.NoError(t, err)
	wsB, _, err := b.CreateWorkspace(protoWS(cwdB, dataB, uuid.New().String()))
	require.NoError(t, err)
	require.NotEqual(t, wsA.ID, wsB.ID)
}

// TestPathDedupe_FirstWinsKeepsOriginalEnv verifies that the second
// create at the same path returns the *originating* client's Env in
// its proto and does not mutate the existing workspace's PermissionMode/Debug
// flags.
func TestPathDedupe_FirstWinsKeepsOriginalEnv(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	cwd := t.TempDir()
	dataDir := t.TempDir()

	b := New(context.Background(), nil, "", func() {})
	b.SetCreateGrace(2 * time.Second)
	t.Cleanup(func() { drainBackend(t, b) })

	originalEnv := []string{"FOO=bar"}
	argsA := protoWS(cwd, dataDir, uuid.New().String())
	argsA.PermissionMode = proto.WorkspacePermissionModeYolo
	argsA.Env = originalEnv
	wsA, protoA, err := b.CreateWorkspace(argsA)
	require.NoError(t, err)
	require.Equal(t, proto.WorkspacePermissionModeYolo, protoA.PermissionMode)
	require.Equal(t, originalEnv, wsA.Env)
	require.Empty(t, protoA.Env, "proto responses must not leak workspace Env")

	argsB := protoWS(cwd, dataDir, uuid.New().String())
	argsB.PermissionMode = proto.WorkspacePermissionModeNormal
	argsB.Debug = true
	argsB.Env = []string{"BAZ=qux"}
	wsB, protoB, err := b.CreateWorkspace(argsB)
	require.NoError(t, err)
	require.Equal(t, protoA.ID, protoB.ID)
	require.Equal(t, proto.WorkspacePermissionModeYolo, protoB.PermissionMode, "first wins: PermissionMode must remain yolo")
	require.Equal(t, originalEnv, wsB.Env, "workspace must keep the originating client's Env")
	require.Empty(t, protoB.Env, "proto responses must not leak workspace Env")
	require.Equal(t, permission.PermissionModeYolo, wsA.Cfg.Overrides().PermissionMode)

	for _, listed := range b.ListWorkspaces() {
		require.Empty(t, listed.Env, "ListWorkspaces must not leak workspace Env")
	}
	got, err := b.GetWorkspaceProto(wsA.ID)
	require.NoError(t, err)
	require.Empty(t, got.Env, "GetWorkspaceProto must not leak workspace Env")
}

// TestCreateWorkspace_DefaultMode verifies a client that asks for no
// permission mode gets the one options.default_mode names, while an explicit
// request still wins over it.
func TestCreateWorkspace_DefaultMode(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	b := New(context.Background(), nil, "", func() {})
	b.SetCreateGrace(2 * time.Second)
	t.Cleanup(func() { drainBackend(t, b) })

	for _, tt := range []struct {
		requested, want proto.WorkspacePermissionMode
	}{
		{"", proto.WorkspacePermissionModeSysadmin},
		{proto.WorkspacePermissionModeNormal, proto.WorkspacePermissionModeNormal},
		{proto.WorkspacePermissionModeYolo, proto.WorkspacePermissionModeYolo},
	} {
		cwd := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(cwd, "crush.json"), []byte(`{"options":{"default_mode":"sysadmin"}}`), 0o644))
		args := protoWS(cwd, t.TempDir(), uuid.New().String())
		args.PermissionMode = tt.requested
		_, got, err := b.CreateWorkspace(args)
		require.NoError(t, err)
		require.Equal(t, tt.want, got.PermissionMode, "requested %q", tt.requested)
	}
}

// TestPathDedupe_Symlink confirms two paths that resolve to the same
// target share a workspace.
func TestPathDedupe_Symlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink semantics differ on windows")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	require.NoError(t, os.Symlink(real, link))
	dataDir := t.TempDir()

	b := New(context.Background(), nil, "", func() {})
	b.SetCreateGrace(2 * time.Second)
	t.Cleanup(func() { drainBackend(t, b) })

	wsA, _, err := b.CreateWorkspace(protoWS(real, dataDir, uuid.New().String()))
	require.NoError(t, err)
	wsB, _, err := b.CreateWorkspace(protoWS(link, dataDir, uuid.New().String()))
	require.NoError(t, err)
	require.Equal(t, wsA.ID, wsB.ID)
}

// TestCreateWorkspace_IdempotentSameClient checks that a duplicate
// create from the same client at the same path does not produce a
// second claim.
func TestCreateWorkspace_IdempotentSameClient(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	cwd := t.TempDir()
	dataDir := t.TempDir()
	b := New(context.Background(), nil, "", func() {})
	b.SetCreateGrace(2 * time.Second)
	t.Cleanup(func() { drainBackend(t, b) })

	cid := uuid.New().String()
	ws1, _, err := b.CreateWorkspace(protoWS(cwd, dataDir, cid))
	require.NoError(t, err)
	ws2, _, err := b.CreateWorkspace(protoWS(cwd, dataDir, cid))
	require.NoError(t, err)
	require.Equal(t, ws1.ID, ws2.ID)

	ws1.clientsMu.Lock()
	require.Len(t, ws1.clients, 1, "duplicate create from same client must not double the claim")
	ws1.clientsMu.Unlock()
}

// TestPathDedupe_ParallelCreates ensures two simultaneous CreateWorkspace
// calls at the same path produce the same workspace and the clients map
// contains both client IDs.
func TestPathDedupe_ParallelCreates(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	cwd := t.TempDir()
	dataDir := t.TempDir()

	b := New(context.Background(), nil, "", func() {})
	b.SetCreateGrace(2 * time.Second)
	t.Cleanup(func() { drainBackend(t, b) })

	cidA := uuid.New().String()
	cidB := uuid.New().String()

	type result struct {
		ws    *Workspace
		proto proto.Workspace
		err   error
	}
	ch := make(chan result, 2)
	start := make(chan struct{})
	go func() {
		<-start
		ws, p, err := b.CreateWorkspace(protoWS(cwd, dataDir, cidA))
		ch <- result{ws, p, err}
	}()
	go func() {
		<-start
		ws, p, err := b.CreateWorkspace(protoWS(cwd, dataDir, cidB))
		ch <- result{ws, p, err}
	}()
	close(start)
	r1 := <-ch
	r2 := <-ch
	require.NoError(t, r1.err)
	require.NoError(t, r2.err)
	require.Equal(t, r1.ws.ID, r2.ws.ID, "both creates must converge on one workspace ID")

	ws := r1.ws
	ws.clientsMu.Lock()
	defer ws.clientsMu.Unlock()
	require.Contains(t, ws.clients, cidA)
	require.Contains(t, ws.clients, cidB)
}

// TestPathDedupe_CaseVariant guards against one directory opened under
// two spellings that differ only in case becoming two workspaces, the
// second failing on the data-directory lock the first holds.
func TestPathDedupe_CaseVariant(t *testing.T) {
	xdgIsolated(t)
	t.Setenv("CRUSH_DISABLE_PROVIDER_AUTO_UPDATE", "1")
	root := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(root, "Proj"), 0o755))
	if _, err := os.Stat(filepath.Join(root, "proj")); err != nil {
		t.Skip("case-sensitive filesystem")
	}
	b := New(context.Background(), nil, "", func() {})
	b.SetCreateGrace(2 * time.Second)
	t.Cleanup(func() { drainBackend(t, b) })

	wsA, _, err := b.CreateWorkspace(protoWS(filepath.Join(root, "Proj"), "", uuid.NewString()))
	require.NoError(t, err)
	wsB, _, err := b.CreateWorkspace(protoWS(filepath.Join(root, "proj"), "", uuid.NewString()))
	require.NoError(t, err)
	require.Equal(t, wsA.ID, wsB.ID)
}

// TestCreateWorkspace_RejectsBadClientID covers the 400 path from the
// backend side.
func TestCreateWorkspace_RejectsBadClientID(t *testing.T) {
	t.Parallel()

	b := New(context.Background(), nil, "", func() {})

	_, _, err := b.CreateWorkspace(protoWS(t.TempDir(), t.TempDir(), ""))
	require.ErrorIs(t, err, ErrInvalidClientID)
	_, _, err = b.CreateWorkspace(protoWS(t.TempDir(), t.TempDir(), "not-a-uuid"))
	require.ErrorIs(t, err, ErrInvalidClientID)
}

func TestCreateWorkspace_RejectsUnknownPermissionMode(t *testing.T) {
	t.Parallel()

	b := New(context.Background(), nil, "", func() {})
	args := protoWS(t.TempDir(), t.TempDir(), uuid.NewString())
	args.PermissionMode = "bogus"

	_, _, err := b.CreateWorkspace(args)
	require.ErrorIs(t, err, proto.ErrInvalidPermissionMode)
}

// TestCreateWorkspace_RejectsMissingDirectory guards against a mistyped
// path quietly opening, and creating, an empty workspace.
func TestCreateWorkspace_RejectsMissingDirectory(t *testing.T) {
	t.Parallel()

	b := New(context.Background(), nil, "", func() {})
	root := t.TempDir()

	missing := filepath.Join(root, "missing")
	_, _, err := b.CreateWorkspace(protoWS(missing, t.TempDir(), uuid.NewString()))
	require.ErrorIs(t, err, ErrInvalidPath)
	require.NoDirExists(t, missing)

	file := filepath.Join(root, "file")
	require.NoError(t, os.WriteFile(file, nil, 0o644))
	_, _, err = b.CreateWorkspace(protoWS(file, t.TempDir(), uuid.NewString()))
	require.ErrorIs(t, err, ErrInvalidPath)
}

// drainBackend tears the backend down at the end of a test by deleting
// every remaining workspace. Necessary so the test process doesn't
// leak goroutines or DB handles from the embedded [app.App] instances.
func drainBackend(t *testing.T, b *Backend) {
	t.Helper()
	for _, ws := range b.workspaces.Seq2() {
		ws.clientsMu.Lock()
		ids := make([]string, 0, len(ws.clients))
		for id := range ws.clients {
			ids = append(ids, id)
		}
		ws.clientsMu.Unlock()
		for _, cid := range ids {
			_ = b.releaseHold(ws.ID, cid)
		}
	}
}

func protoWS(path, dataDir, clientID string) proto.Workspace {
	return proto.Workspace{Path: path, DataDir: dataDir, ClientID: clientID}
}

// syncBuffer is a thread-safe buffer that can be safely read and written
// from multiple goroutines.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (sb *syncBuffer) Write(p []byte) (n int, err error) {
	sb.mu.Lock()
	defer sb.mu.Unlock()
	return sb.buf.Write(p)
}

func (sb *syncBuffer) String() string {
	sb.mu.Lock()
	defer sb.mu.Unlock()
	return sb.buf.String()
}

// TestCreateWorkspace_FullEnv covers whose environment a workspace and its
// clients run with. Only one that a client vouches for may replace the
// server's: older clients send theirs from any machine.
func TestCreateWorkspace_FullEnv(t *testing.T) {
	xdgIsolated(t)
	b := New(context.Background(), nil, "", func() {})
	b.SetCreateGrace(2 * time.Second)
	b.SetDetachGrace(0)
	t.Cleanup(func() { drainBackend(t, b) })

	cwd, dataDir := t.TempDir(), t.TempDir()
	open := func(env string, full bool) (*Workspace, string) {
		args := protoWS(cwd, dataDir, newClientID(t))
		args.Env, args.FullEnv = []string{env}, full
		ws, out, err := b.CreateWorkspace(args)
		require.NoError(t, err)
		require.Empty(t, out.Env, "responses must not leak a client's environment")
		return ws, args.ClientID
	}
	ws, opener := open("WHO=opener", true)
	_, second := open("WHO=second", true)
	_, older := open("WHO=older", false)

	require.Equal(t, []string{"WHO=opener"}, ws.Cfg.Env())
	require.Equal(t, []string{"WHO=opener"}, ws.environ(opener))
	require.Equal(t, []string{"WHO=second"}, ws.environ(second))
	require.Empty(t, ws.environ(older))
	require.Equal(t, []string{"WHO=second"}, ws.commandEnv(second))
	require.Equal(t, []string{"WHO=opener"}, ws.commandEnv(""), "a terminal of no client in particular")

	// A client whose stream comes back too late takes its claim again
	// without sending its environment again.
	require.NoError(t, b.AttachClient(ws.ID, second))
	b.DetachClient(ws.ID, second)
	require.Equal(t, []string{"WHO=second"}, ws.environ(second))
	_, _, err := b.CreateWorkspace(protoWS(cwd, dataDir, second))
	require.NoError(t, err)
	require.Equal(t, []string{"WHO=second"}, ws.environ(second))
	require.NoError(t, b.RetireClient(second))
	require.Empty(t, ws.environ(second))
}

// captureDebugLogs installs a buffer-backed slog handler at Debug
// level for the duration of the test, returning the buffer. The
// previous default handler is restored via t.Cleanup.
func captureDebugLogs(t *testing.T) *syncBuffer {
	t.Helper()
	var sb syncBuffer
	prev := slog.Default()
	handler := slog.NewTextHandler(&sb, &slog.HandlerOptions{Level: slog.LevelDebug})
	slog.SetDefault(slog.New(handler))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &sb
}

// xdgIsolated points HOME and XDG_* variables at fresh tempdirs so
// CreateWorkspace's config loading does not interfere with the host
// machine's real config.
func xdgIsolated(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
}

// TestFirstWinsMismatch_LogsOnFlagDifferences verifies that the
// debug mismatch line is emitted when any of PermissionMode, Debug, DataDir,
// or Env differs between the first and second CreateWorkspace at
// the same path, and that the existing workspace's Debug flag is
// not overwritten.
func TestFirstWinsMismatch_LogsOnFlagDifferences(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*proto.Workspace)
	}{
		{
			name:   "yolo",
			mutate: func(p *proto.Workspace) { p.PermissionMode = proto.WorkspacePermissionModeYolo },
		},
		{
			name:   "debug",
			mutate: func(p *proto.Workspace) { p.Debug = true },
		},
		{
			name:   "datadir",
			mutate: func(p *proto.Workspace) { p.DataDir = "" },
		},
		{
			name:   "env",
			mutate: func(p *proto.Workspace) { p.Env = []string{"NEW=val"} },
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			xdgIsolated(t)
			cwd := t.TempDir()
			dataDir := t.TempDir()

			buf := captureDebugLogs(t)
			b := New(context.Background(), nil, "", func() {})
			b.SetCreateGrace(2 * time.Second)
			t.Cleanup(func() { drainBackend(t, b) })

			argsA := protoWS(cwd, dataDir, uuid.New().String())
			argsA.Env = []string{"FOO=bar", "SECRET_A=hunter2"}
			wsA, _, err := b.CreateWorkspace(argsA)
			require.NoError(t, err)
			originalDebug := wsA.Cfg.Config().Options.Debug
			originalMode := wsA.Cfg.Overrides().PermissionMode

			argsB := protoWS(cwd, dataDir, uuid.New().String())
			argsB.Env = []string{"FOO=bar", "SECRET_A=hunter2"} // identical by default
			tc.mutate(&argsB)
			_, _, err = b.CreateWorkspace(argsB)
			require.NoError(t, err)

			require.Contains(
				t, buf.String(),
				"Workspace flag mismatch on duplicate create",
				"expected debug log for mismatching %s", tc.name,
			)
			require.NotContains(t, buf.String(), "hunter2", "env values must not be logged")
			require.NotContains(t, buf.String(), "NEW=val", "env values must not be logged")
			// Existing workspace's PermissionMode and Debug must not change.
			require.Equal(t, originalMode, wsA.Cfg.Overrides().PermissionMode, "PermissionMode must be immutable on first-wins")
			require.Equal(t, originalDebug, wsA.Cfg.Config().Options.Debug, "Debug must be immutable on first-wins")
		})
	}
}

// TestFirstWinsMismatch_NoLogWhenIdentical confirms identical args
// do not emit the mismatch log line.
func TestFirstWinsMismatch_NoLogWhenIdentical(t *testing.T) {
	xdgIsolated(t)
	cwd := t.TempDir()
	dataDir := t.TempDir()

	buf := captureDebugLogs(t)
	b := New(context.Background(), nil, "", func() {})
	b.SetCreateGrace(2 * time.Second)
	t.Cleanup(func() { drainBackend(t, b) })

	argsA := protoWS(cwd, dataDir, uuid.New().String())
	argsA.Env = []string{"FOO=bar"}
	_, _, err := b.CreateWorkspace(argsA)
	require.NoError(t, err)

	argsB := protoWS(cwd, dataDir, uuid.New().String())
	argsB.Env = []string{"FOO=bar"}
	_, _, err = b.CreateWorkspace(argsB)
	require.NoError(t, err)

	require.False(t,
		strings.Contains(buf.String(), "Workspace flag mismatch on duplicate create"),
		"identical args must not log a mismatch: %s", buf.String())
}

// TestChannelOptInBoundary_DuplicateCreate verifies that channels are
// an explicit opt-in that is never shared across a duplicate create at
// the same path. A second client whose requested channels differ from
// the existing workspace (including a client that did not opt in at
// all) is rejected rather than silently inheriting the existing
// workspace's channels.
func TestChannelOptInBoundary_DuplicateCreate(t *testing.T) {
	tests := []struct {
		name            string
		firstChannels   []string
		secondChannels  []string
		wantMismatchErr bool
	}{
		{
			name:            "second omits opt-in",
			firstChannels:   []string{"server:webhook"},
			secondChannels:  nil,
			wantMismatchErr: true,
		},
		{
			name:            "second opts into extra channel",
			firstChannels:   nil,
			secondChannels:  []string{"server:webhook"},
			wantMismatchErr: true,
		},
		{
			name:            "different channels",
			firstChannels:   []string{"server:webhook"},
			secondChannels:  []string{"server:events"},
			wantMismatchErr: true,
		},
		{
			name:            "identical channels shared",
			firstChannels:   []string{"server:webhook"},
			secondChannels:  []string{"server:webhook"},
			wantMismatchErr: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			xdgIsolated(t)
			cwd := t.TempDir()
			dataDir := t.TempDir()

			b := New(context.Background(), nil, "", func() {})
			b.SetCreateGrace(2 * time.Second)
			t.Cleanup(func() { drainBackend(t, b) })

			argsA := protoWS(cwd, dataDir, uuid.New().String())
			argsA.Channels = tc.firstChannels
			wsA, _, err := b.CreateWorkspace(argsA)
			require.NoError(t, err)

			argsB := protoWS(cwd, dataDir, uuid.New().String())
			argsB.Channels = tc.secondChannels
			wsB, protoB, err := b.CreateWorkspace(argsB)

			if tc.wantMismatchErr {
				require.ErrorIs(t, err, ErrChannelOptInMismatch)
				require.Nil(t, wsB)
				// The existing workspace must not be mutated
				// and must not register the rejected client.
				require.Equal(t, tc.firstChannels, wsA.Cfg.Overrides().EnabledChannels,
					"existing channels must be immutable on rejection")
				wsA.clientsMu.Lock()
				require.Len(t, wsA.clients, 1, "rejected client must not be registered")
				wsA.clientsMu.Unlock()
				return
			}

			require.NoError(t, err)
			require.Equal(t, wsA.ID, protoB.ID)
			require.Equal(t, tc.firstChannels, protoB.Channels)
		})
	}
}

// TestRaceTwoClientsAttachOneDetaches exercises the PLAN-required
// race scenario: two clients attach concurrently, then one detaches.
// The workspace must remain alive with refcount==1 and the clients
// map must reflect the remaining client only.
func TestRaceTwoClientsAttachOneDetaches(t *testing.T) {
	t.Parallel()

	b, _ := newTestBackend(t)
	ws, shutdowns := insertTestWorkspace(t, b, "/tmp/race-two")

	cidA := newClientID(t)
	cidB := newClientID(t)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		require.NoError(t, b.AttachClient(ws.ID, cidA))
	}()
	go func() {
		defer wg.Done()
		require.NoError(t, b.AttachClient(ws.ID, cidB))
	}()
	wg.Wait()

	ws.clientsMu.Lock()
	require.Len(t, ws.clients, 2, "both clients must be attached")
	ws.clientsMu.Unlock()

	b.DetachClient(ws.ID, cidA)

	ws.clientsMu.Lock()
	require.Len(t, ws.clients, 1, "refcount must be 1 after one detach")
	require.Contains(t, ws.clients, cidB, "remaining client must be cidB")
	require.NotContains(t, ws.clients, cidA, "detached client must be removed")
	ws.clientsMu.Unlock()
	require.Equal(t, int32(0), shutdowns.Load(), "workspace must remain alive")

	// Drain.
	b.DetachClient(ws.ID, cidB)
	require.Equal(t, int32(1), shutdowns.Load())
}

// TestExplicitDeleteThenAttach reproduces the PLAN scenario: start
// with a real hold, releaseHold consumes it, AttachClient from the
// same clientID creates a fresh entry with streams==1, and calling
// releaseHold again is a no-op. A second client keeps the workspace
// alive so AttachClient can still resolve the workspace ID after the
// first client's hold is released.
func TestExplicitDeleteThenAttach(t *testing.T) {
	t.Parallel()

	// Large grace window so timers cannot fire during the test
	// — we want to exercise the explicit releaseHold path.
	b, _ := newTestBackend(t)
	b.createGrace = time.Hour
	ws, shutdowns := insertTestWorkspace(t, b, "/tmp/delete-then-attach")

	// Anchor client keeps the workspace registered in
	// b.workspaces across the cid's releaseHold below.
	anchor := newClientID(t)
	require.NoError(t, b.AttachClient(ws.ID, anchor))

	cid := newClientID(t)
	// Real hold via registerClient (mirrors CreateWorkspace).
	b.registerClient(ws, cid)
	ws.clientsMu.Lock()
	require.Contains(t, ws.clients, cid)
	require.NotNil(t, ws.clients[cid].holdTimer, "hold must be live")
	require.Equal(t, 0, ws.clients[cid].streams)
	ws.clientsMu.Unlock()

	// releaseHold: consumes the hold and removes the entry
	// (streams == 0). The anchor client keeps the workspace
	// alive.
	require.NoError(t, b.releaseHold(ws.ID, cid))
	require.Equal(t, int32(0), shutdowns.Load(), "anchor must keep workspace alive")
	ws.clientsMu.Lock()
	require.NotContains(t, ws.clients, cid, "entry must be removed by releaseHold")
	ws.clientsMu.Unlock()

	// AttachClient creates a fresh entry with streams==1 and no
	// hold timer.
	require.NoError(t, b.AttachClient(ws.ID, cid))
	ws.clientsMu.Lock()
	require.Contains(t, ws.clients, cid, "fresh entry must be created")
	require.Equal(t, 1, ws.clients[cid].streams, "fresh attach must start at streams=1")
	require.Nil(t, ws.clients[cid].holdTimer, "fresh attach must have no hold timer")
	ws.clientsMu.Unlock()

	// Calling releaseHold again is a no-op (no hold timer to
	// stop, streams > 0 so the entry stays).
	require.NoError(t, b.releaseHold(ws.ID, cid))
	ws.clientsMu.Lock()
	require.Contains(t, ws.clients, cid, "releaseHold must not touch a stream-only entry")
	require.Equal(t, 1, ws.clients[cid].streams)
	require.Nil(t, ws.clients[cid].holdTimer)
	ws.clientsMu.Unlock()

	// Drain.
	b.DetachClient(ws.ID, cid)
	b.DetachClient(ws.ID, anchor)
	require.Equal(t, int32(1), shutdowns.Load())
}

// TestAttachClient_RacesWithTeardown forces AttachClient to compete
// with the teardown path triggered by DetachClient. Before the fix,
// AttachClient could observe a workspace after teardown had already
// decided to remove it (because AttachClient did not synchronize with
// Backend.mu), leaving a live stream claim attached to a workspace
// that was then removed and shut down. With the fix, the outcome must
// be deterministic: either AttachClient won and the workspace is
// alive with the client registered, or teardown won and AttachClient
// returns ErrWorkspaceNotFound — never a half-state where the
// workspace is gone but ws.clients still contains the new client.
func TestAttachClient_RacesWithTeardown(t *testing.T) {
	t.Parallel()

	for i := range 200 {
		b, _ := newTestBackend(t)
		// Keep the grace window long so it can't fire during the
		// test and confuse the bookkeeping.
		b.createGrace = time.Hour
		ws, shutdowns := insertTestWorkspace(t, b, "/tmp/race-teardown")

		// Seed: cidA holds the workspace open via a stream. The
		// imminent DetachClient(cidA) will be the *only* claim
		// drop, so teardown will run.
		cidA := newClientID(t)
		require.NoError(t, b.AttachClient(ws.ID, cidA))

		// cidB attempts to attach concurrently with the detach
		// that will tear the workspace down.
		cidB := newClientID(t)
		start := make(chan struct{})
		errCh := make(chan error, 1)
		detachDone := make(chan struct{})
		go func() {
			<-start
			errCh <- b.AttachClient(ws.ID, cidB)
		}()
		go func() {
			<-start
			b.DetachClient(ws.ID, cidA)
			close(detachDone)
		}()
		close(start)

		// Wait for both goroutines so teardown (including
		// shutdownFn) has fully run before we read state.
		attachErr := <-errCh
		<-detachDone

		_, wsStillRegistered := b.workspaces.Get(ws.ID)
		ws.clientsMu.Lock()
		_, hasA := ws.clients[cidA]
		_, hasB := ws.clients[cidB]
		clientCount := len(ws.clients)
		ws.clientsMu.Unlock()
		shutdownCount := shutdowns.Load()

		switch {
		case attachErr == nil:
			// AttachClient won. The workspace must be alive
			// (registered) with cidB in its clients map. cidA
			// may or may not still be there depending on who
			// took clientsMu first, but the workspace must
			// not have been torn down.
			require.True(t, wsStillRegistered,
				"iter %d: attach succeeded but workspace was removed", i)
			require.True(t, hasB,
				"iter %d: attach succeeded but cidB missing from clients", i)
			require.Equal(t, int32(0), shutdownCount,
				"iter %d: attach succeeded but workspace was shut down", i)
		case errors.Is(attachErr, ErrWorkspaceNotFound):
			// Teardown won. The workspace must be removed,
			// shut down exactly once, and ws.clients must be
			// empty (no half-state with cidB inserted into a
			// dead workspace's clients map).
			require.False(t, wsStillRegistered,
				"iter %d: ErrWorkspaceNotFound but workspace still registered", i)
			require.Equal(t, int32(1), shutdownCount,
				"iter %d: ErrWorkspaceNotFound but shutdown count = %d", i, shutdownCount)
			require.False(t, hasA,
				"iter %d: teardown won but cidA still in clients", i)
			require.False(t, hasB,
				"iter %d: teardown won but cidB still in clients (would be the leaked attach)", i)
			require.Zero(t, clientCount,
				"iter %d: teardown won but clients map is non-empty", i)
		default:
			t.Fatalf("iter %d: unexpected AttachClient error: %v", i, attachErr)
		}
	}
}

// TestSetCurrentSession_BasicAttachAndSwitch verifies the happy path:
// an attached client can set its current session, a second attached
// client can target the same session, and one of them can switch to a
// different session without disturbing the other's record.
func TestSetCurrentSession_BasicAttachAndSwitch(t *testing.T) {
	t.Parallel()

	b, _ := newTestBackend(t)
	ws, _ := insertTestWorkspace(t, b, "/tmp/current-session-basic")

	cidA := newClientID(t)
	cidB := newClientID(t)
	require.NoError(t, b.AttachClient(ws.ID, cidA))
	require.NoError(t, b.AttachClient(ws.ID, cidB))

	require.NoError(t, b.SetCurrentSession(context.Background(), ws.ID, cidA, "S1"))
	ws.clientsMu.Lock()
	require.Equal(t, "S1", ws.clients[cidA].currentSessionID)
	ws.clientsMu.Unlock()

	require.NoError(t, b.SetCurrentSession(context.Background(), ws.ID, cidB, "S1"))
	ws.clientsMu.Lock()
	require.Equal(t, "S1", ws.clients[cidA].currentSessionID)
	require.Equal(t, "S1", ws.clients[cidB].currentSessionID)
	ws.clientsMu.Unlock()

	// B switches to S2; counts redistribute.
	require.NoError(t, b.SetCurrentSession(context.Background(), ws.ID, cidB, "S2"))
	ws.clientsMu.Lock()
	require.Equal(t, "S1", ws.clients[cidA].currentSessionID)
	require.Equal(t, "S2", ws.clients[cidB].currentSessionID)
	ws.clientsMu.Unlock()

	// A clears its selection.
	require.NoError(t, b.SetCurrentSession(context.Background(), ws.ID, cidA, ""))
	ws.clientsMu.Lock()
	require.Empty(t, ws.clients[cidA].currentSessionID)
	require.Equal(t, "S2", ws.clients[cidB].currentSessionID)
	ws.clientsMu.Unlock()

	// Drain to release the workspace.
	b.DetachClient(ws.ID, cidA)
	b.DetachClient(ws.ID, cidB)
}

// TestSetCurrentSession_DetachClearsEntry verifies the implicit
// cleanup: once a client's [clientState] entry is removed (last
// stream closed), its currentSessionID is gone with it.
func TestSetCurrentSession_DetachClearsEntry(t *testing.T) {
	t.Parallel()

	b, _ := newTestBackend(t)
	ws, _ := insertTestWorkspace(t, b, "/tmp/current-session-detach")

	// Anchor client so the workspace is not torn down when cid
	// detaches.
	anchor := newClientID(t)
	require.NoError(t, b.AttachClient(ws.ID, anchor))

	cid := newClientID(t)
	require.NoError(t, b.AttachClient(ws.ID, cid))
	require.NoError(t, b.SetCurrentSession(context.Background(), ws.ID, cid, "S2"))

	b.DetachClient(ws.ID, cid)

	ws.clientsMu.Lock()
	_, present := ws.clients[cid]
	ws.clientsMu.Unlock()
	require.False(t, present, "detach must remove the clientState entry along with its currentSessionID")

	// A follow-up SetCurrentSession on the gone client must be
	// rejected with ErrClientNotAttached.
	require.ErrorIs(t, b.SetCurrentSession(context.Background(), ws.ID, cid, "S3"), ErrClientNotAttached)

	b.DetachClient(ws.ID, anchor)
}

// TestSetCurrentSession_RejectsHoldOnly verifies that a registered
// client whose only claim is a creation hold (streams == 0) cannot
// influence presence: SetCurrentSession returns ErrClientNotAttached
// and the entry's currentSessionID stays empty.
func TestSetCurrentSession_RejectsHoldOnly(t *testing.T) {
	t.Parallel()

	b, _ := newTestBackend(t)
	// Keep the grace window large so the hold survives the test.
	b.createGrace = time.Hour
	ws, _ := insertTestWorkspace(t, b, "/tmp/current-session-hold")

	cid := newClientID(t)
	b.registerClient(ws, cid)

	require.ErrorIs(t, b.SetCurrentSession(context.Background(), ws.ID, cid, "S1"), ErrClientNotAttached)

	ws.clientsMu.Lock()
	require.Empty(t, ws.clients[cid].currentSessionID, "hold-only client must not write a session id")
	ws.clientsMu.Unlock()

	// Drain.
	require.NoError(t, b.releaseHold(ws.ID, cid))
}

// TestSetCurrentSession_UnknownClient verifies that a client with no
// entry at all is rejected with ErrClientNotAttached.
func TestSetCurrentSession_UnknownClient(t *testing.T) {
	t.Parallel()

	b, _ := newTestBackend(t)
	ws, _ := insertTestWorkspace(t, b, "/tmp/current-session-unknown")

	require.ErrorIs(t, b.SetCurrentSession(context.Background(), ws.ID, newClientID(t), "S1"), ErrClientNotAttached)
}

// TestSetCurrentSession_RejectsBadInputs covers the validation
// branches: empty/malformed client_id and unknown workspace.
func TestSetCurrentSession_RejectsBadInputs(t *testing.T) {
	t.Parallel()

	b, _ := newTestBackend(t)
	ws, _ := insertTestWorkspace(t, b, "/tmp/current-session-bad")

	require.ErrorIs(t, b.SetCurrentSession(context.Background(), ws.ID, "", "S1"), ErrInvalidClientID)
	require.ErrorIs(t, b.SetCurrentSession(context.Background(), ws.ID, "not-a-uuid", "S1"), ErrInvalidClientID)

	require.ErrorIs(
		t,
		b.SetCurrentSession(context.Background(), "00000000-0000-0000-0000-000000000000", newClientID(t), "S1"),
		ErrWorkspaceNotFound,
	)
}

// TestSetCurrentSession_RaceWithDetach exercises concurrent
// SetCurrentSession updates from one client racing against detach
// on a second client. The final state must be self-consistent: any
// remaining clientState entries reflect a coherent
// (streams, currentSessionID) pair.
func TestSetCurrentSession_RaceWithDetach(t *testing.T) {
	t.Parallel()

	b, _ := newTestBackend(t)
	ws, _ := insertTestWorkspace(t, b, "/tmp/current-session-race")

	cidA := newClientID(t)
	cidB := newClientID(t)
	require.NoError(t, b.AttachClient(ws.ID, cidA))
	require.NoError(t, b.AttachClient(ws.ID, cidB))

	var wg sync.WaitGroup
	const updates = 200
	wg.Add(3)
	go func() {
		defer wg.Done()
		for i := range updates {
			// Errors are tolerated: once cidA detaches,
			// further updates against cidA must return
			// ErrClientNotAttached but never panic.
			_ = b.SetCurrentSession(context.Background(), ws.ID, cidA, "SA")
			_ = i
		}
	}()
	go func() {
		defer wg.Done()
		for i := range updates {
			_ = b.SetCurrentSession(context.Background(), ws.ID, cidB, "SB")
			_ = i
		}
	}()
	go func() {
		defer wg.Done()
		// Single concurrent detach of cidA partway through.
		b.DetachClient(ws.ID, cidA)
	}()
	wg.Wait()

	ws.clientsMu.Lock()
	defer ws.clientsMu.Unlock()
	require.NotContains(t, ws.clients, cidA, "detached client must be gone")
	require.Contains(t, ws.clients, cidB, "remaining client must still be present")
	require.Equal(t, "SB", ws.clients[cidB].currentSessionID, "remaining client must keep its last set session")
}

// TestAttachedClients_BasicLifecycle walks one session's count through
// attach -> set -> second client joins -> switch -> detach. It also
// confirms hold-only and unselected clients do not contribute.
func TestAttachedClients_BasicLifecycle(t *testing.T) {
	t.Parallel()

	b, _ := newTestBackend(t)
	// Keep the grace window long so the hold-only client survives.
	b.createGrace = time.Hour
	ws, _ := insertTestWorkspace(t, b, "/tmp/attached-clients-basic")

	// No clients yet.
	n, err := b.AttachedClients(ws.ID, "S1")
	require.NoError(t, err)
	require.Zero(t, n)

	// Attach A, set to S1. Count for S1 is 1; count for S2 is 0.
	cidA := newClientID(t)
	require.NoError(t, b.AttachClient(ws.ID, cidA))
	require.NoError(t, b.SetCurrentSession(context.Background(), ws.ID, cidA, "S1"))

	n, err = b.AttachedClients(ws.ID, "S1")
	require.NoError(t, err)
	require.Equal(t, 1, n)
	n, err = b.AttachedClients(ws.ID, "S2")
	require.NoError(t, err)
	require.Zero(t, n)

	// Attach B, set to S1. Count for S1 is 2.
	cidB := newClientID(t)
	require.NoError(t, b.AttachClient(ws.ID, cidB))
	require.NoError(t, b.SetCurrentSession(context.Background(), ws.ID, cidB, "S1"))

	n, _ = b.AttachedClients(ws.ID, "S1")
	require.Equal(t, 2, n)

	// B switches to S2; counts redistribute.
	require.NoError(t, b.SetCurrentSession(context.Background(), ws.ID, cidB, "S2"))
	n, _ = b.AttachedClients(ws.ID, "S1")
	require.Equal(t, 1, n)
	n, _ = b.AttachedClients(ws.ID, "S2")
	require.Equal(t, 1, n)

	// A hold-only client must NOT be counted, even if we were able to
	// imagine a currentSessionID on it. registerClient leaves
	// currentSessionID empty by construction, and SetCurrentSession
	// rejects hold-only writers — so the contract holds two ways.
	cidHold := newClientID(t)
	b.registerClient(ws, cidHold)
	t.Cleanup(func() { _ = b.releaseHold(ws.ID, cidHold) })
	n, _ = b.AttachedClients(ws.ID, "S1")
	require.Equal(t, 1, n, "hold-only client must not contribute")
	n, _ = b.AttachedClients(ws.ID, "")
	require.Equal(t, 0, n,
		"empty sessionID must not match the hold-only entry (streams==0)")

	// A client with streams > 0 but currentSessionID == "" is NOT
	// counted toward any non-empty session, and is matched only
	// against the empty session id (which represents the landing
	// screen).
	cidC := newClientID(t)
	require.NoError(t, b.AttachClient(ws.ID, cidC))
	n, _ = b.AttachedClients(ws.ID, "S1")
	require.Equal(t, 1, n, "stream-only client with empty currentSessionID must not be counted toward S1")
	n, _ = b.AttachedClients(ws.ID, "")
	require.Equal(t, 1, n, "stream-only client with empty currentSessionID matches the empty session id")

	// B detaches: count for S2 drops to 0.
	b.DetachClient(ws.ID, cidB)
	n, _ = b.AttachedClients(ws.ID, "S2")
	require.Zero(t, n)
	n, _ = b.AttachedClients(ws.ID, "S1")
	require.Equal(t, 1, n, "A still on S1")

	// Final cleanup.
	b.DetachClient(ws.ID, cidA)
	b.DetachClient(ws.ID, cidC)
}

// TestAttachedClients_UnknownWorkspace verifies the error surface.
func TestAttachedClients_UnknownWorkspace(t *testing.T) {
	t.Parallel()

	b, _ := newTestBackend(t)
	_, err := b.AttachedClients("00000000-0000-0000-0000-000000000000", "S1")
	require.ErrorIs(t, err, ErrWorkspaceNotFound)
}

// TestTeardown_DefersShutdownWhileCreatePending verifies the core of the
// "coder agent offline after more than one session" fix: tearing down the
// last live workspace must NOT shut the server down while another
// CreateWorkspace is mid-flight (it has committed to the slow init path
// but not yet registered its workspace). Without the pending guard, the
// teardown observed an empty workspace map and killed the whole server
// out from under the workspace being born.
func TestTeardown_DefersShutdownWhileCreatePending(t *testing.T) {
	t.Parallel()

	b, serverShutdowns := newTestBackend(t)
	ws, wsShutdowns := insertTestWorkspace(t, b, "/tmp/pending-guard")

	// Simulate a concurrent create that has passed the pending++ point
	// but has not yet registered its workspace.
	b.mu.Lock()
	b.pending = 1
	b.mu.Unlock()

	b.teardown(ws)

	require.Equal(t, int32(1), wsShutdowns.Load(),
		"the torn-down workspace's own resources must still be released")
	require.Equal(t, int32(0), serverShutdowns.Load(),
		"server must not shut down while a create is in flight")
}

// TestTeardown_ShutsDownWhenIdleAndNoPending is the control for the guard
// above: with no create in flight, tearing down the last workspace still
// triggers the server shutdown, preserving the "shut down when empty"
// behavior.
func TestTeardown_ShutsDownWhenIdleAndNoPending(t *testing.T) {
	t.Parallel()

	b, serverShutdowns := newTestBackend(t)
	ws, _ := insertTestWorkspace(t, b, "/tmp/idle-shutdown")

	b.teardown(ws)

	require.Equal(t, int32(1), serverShutdowns.Load(),
		"server must shut down once the last workspace is gone and nothing is pending")
}

// TestCreateWorkspace_PendingBalancedOnSuccess drives the real
// CreateWorkspace path and asserts the in-flight `pending` counter it
// uses to hold off server shutdown is balanced back to zero once the
// workspace is registered. This guards the bookkeeping the unit-level
// teardown tests stub out: a refactor that drops the increment or
// misplaces the deferred decrement would reintroduce the shutdown race.
func TestCreateWorkspace_PendingBalancedOnSuccess(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	b, shutdownCount := newTestBackend(t)
	// Keep the create hold alive so its grace timer can't fire and tear
	// the workspace down mid-assertion.
	b.SetCreateGrace(time.Hour)
	t.Cleanup(func() { drainBackend(t, b) })

	_, _, err := b.CreateWorkspace(protoWS(t.TempDir(), t.TempDir(), uuid.New().String()))
	require.NoError(t, err)

	b.mu.Lock()
	pending := b.pending
	b.mu.Unlock()
	require.Equal(t, 0, pending, "pending must return to zero after a successful create")
	require.Equal(t, int32(0), shutdownCount.Load(), "a live workspace must not trigger shutdown")
}

// TestCreateWorkspace_PendingBalancedAndReapsOnFailure asserts that a
// create which fails during its slow init still decrements `pending`, and
// that the deferred reap shuts an otherwise-idle server down (the safety
// net that keeps a failed create racing the last teardown from leaking an
// empty server the plain teardown declined to close).
func TestCreateWorkspace_PendingBalancedAndReapsOnFailure(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	b, shutdownCount := newTestBackend(t)

	// A data dir whose parent is a regular file makes the workspace's
	// data-directory creation fail deterministically, after the pending
	// counter has been incremented.
	tmp := t.TempDir()
	fileAsParent := filepath.Join(tmp, "notadir")
	require.NoError(t, os.WriteFile(fileAsParent, []byte("x"), 0o600))
	badDataDir := filepath.Join(fileAsParent, "data")

	_, _, err := b.CreateWorkspace(protoWS(tmp, badDataDir, uuid.New().String()))
	require.Error(t, err, "create must fail when the data dir cannot be created")

	b.mu.Lock()
	pending := b.pending
	remaining := b.workspaces.Len()
	b.mu.Unlock()
	require.Equal(t, 0, pending, "pending must return to zero after a failed create")
	require.Zero(t, remaining, "no workspace should be registered after a failed create")
	require.Equal(t, int32(1), shutdownCount.Load(),
		"a failed create that leaves the server idle must reap it")
}

// TestServer_CreateCancelsPendingIdleShutdown is the regression test for
// the coder-agent-offline handoff: when the last client of a session
// leaves, the server must linger (not shut down immediately), and a
// client returning within the linger window — the same directory or a
// different one — must cancel that pending shutdown so it is never handed
// a workspace on a server that is about to die.
func TestServer_CreateCancelsPendingIdleShutdown(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("CRUSH_DISABLE_PROVIDER_AUTO_UPDATE", "1")

	b, shutdownCount := newTestBackend(t)
	b.SetIdleShutdownDelay(10 * time.Second) // long enough not to fire mid-test
	b.SetCreateGrace(time.Hour)
	t.Cleanup(func() { drainBackend(t, b) })

	// Session 1: a workspace that is attached then leaves, arming the
	// idle-shutdown timer.
	wsA, _ := insertTestWorkspace(t, b, "/tmp/linger-A")
	cidA := newClientID(t)
	require.NoError(t, b.AttachClient(wsA.ID, cidA))
	b.DetachClient(wsA.ID, cidA)

	b.mu.Lock()
	armed := b.shutdownTimer != nil
	b.mu.Unlock()
	require.True(t, armed, "idle-shutdown timer must be armed after the last client leaves")
	require.Equal(t, int32(0), shutdownCount.Load(), "server must linger, not shut down immediately")

	// Session 2 arrives within the linger window: creating a workspace
	// must cancel the pending shutdown.
	_, _, err := b.CreateWorkspace(protoWS(t.TempDir(), t.TempDir(), uuid.New().String()))
	require.NoError(t, err)

	b.mu.Lock()
	stillArmed := b.shutdownTimer != nil
	b.mu.Unlock()
	require.False(t, stillArmed, "a create within the linger window must cancel the pending shutdown")
	require.Equal(t, int32(0), shutdownCount.Load(), "server must not shut down after a client returns")
}

// TestServer_ShutsDownAfterLingerWhenIdle confirms the linger still ends
// in a shutdown when no client returns: the server is not leaked.
func TestServer_ShutsDownAfterLingerWhenIdle(t *testing.T) {
	t.Parallel()

	b, shutdownCount := newTestBackend(t)
	b.SetIdleShutdownDelay(100 * time.Millisecond)

	wsA, _ := insertTestWorkspace(t, b, "/tmp/linger-idle")
	cidA := newClientID(t)
	require.NoError(t, b.AttachClient(wsA.ID, cidA))
	b.DetachClient(wsA.ID, cidA)

	// Nobody returns: after the linger elapses the server shuts down.
	require.Eventually(t, func() bool { return shutdownCount.Load() == 1 },
		2*time.Second, 10*time.Millisecond,
		"idle server must shut down after the linger window")
}

// TestServer_DisabledIdleShutdownKeepsServerUp covers a server the user
// started explicitly with `crush server`: neither the idle timer armed at
// startup nor the last client leaving may shut it down. It runs until it
// is stopped.
func TestServer_DisabledIdleShutdownKeepsServerUp(t *testing.T) {
	t.Parallel()

	b, shutdownCount := newTestBackend(t)
	b.SetIdleShutdownDelay(100 * time.Millisecond)
	b.DisableIdleShutdown()

	b.ArmIdleShutdown()
	require.Zero(t, shutdownCount.Load(),
		"the startup idle timer must not shut down a server with idle shutdown disabled")

	wsA, _ := insertTestWorkspace(t, b, "/tmp/no-linger")
	cidA := newClientID(t)
	require.NoError(t, b.AttachClient(wsA.ID, cidA))
	b.DetachClient(wsA.ID, cidA)

	require.Never(t, func() bool { return shutdownCount.Load() > 0 },
		500*time.Millisecond, 10*time.Millisecond,
		"a server with idle shutdown disabled must stay up when idle")
}

// TestDisableWorkspaceAutoClose_KeepsHeadlessWork covers a server started
// explicitly with `crush server`: neither an expired creation hold, a
// detached stream, nor a retired client may close the workspace. Departed
// clients must still be forgotten, so they do not linger as viewers or keep
// another client's explicit delete from closing the workspace.
func TestDisableWorkspaceAutoClose_KeepsHeadlessWork(t *testing.T) {
	t.Parallel()

	b, serverShutdowns := newTestBackend(t)
	b.DisableIdleShutdown()
	b.DisableWorkspaceAutoClose()
	b.createGrace = time.Millisecond
	b.SetDetachGrace(time.Millisecond)

	ws, wsShutdowns := insertTestWorkspace(t, b, "/tmp/headless-work")

	neverAttached := newClientID(t)
	b.registerClient(ws, neverAttached)

	disconnected := newClientID(t)
	b.registerClient(ws, disconnected)
	require.NoError(t, b.AttachClient(ws.ID, disconnected))
	b.DetachClient(ws.ID, disconnected)

	retired := newClientID(t)
	b.registerClient(ws, retired)
	require.NoError(t, b.AttachClient(ws.ID, retired))
	require.NoError(t, b.RetireClient(retired))

	require.Eventually(t, func() bool {
		ws.clientsMu.Lock()
		defer ws.clientsMu.Unlock()
		return len(ws.clients) == 0
	}, time.Second, 10*time.Millisecond, "departed clients must be forgotten")
	_, err := b.GetWorkspace(ws.ID)
	require.NoError(t, err, "the workspace must remain open for headless work")
	require.Zero(t, wsShutdowns.Load(), "the workspace must not be torn down")
	require.Zero(t, serverShutdowns.Load(), "the server must remain open")

	require.NoError(t, b.DeleteWorkspace(ws.ID, newClientID(t)))
	require.Eventually(t, func() bool {
		_, err := b.GetWorkspace(ws.ID)
		return errors.Is(err, ErrWorkspaceNotFound)
	}, time.Second, 10*time.Millisecond,
		"an explicit delete must still close a workspace no client holds")
	require.Equal(t, int32(1), wsShutdowns.Load())
	require.Zero(t, serverShutdowns.Load(),
		"deleting the last workspace must not shut down an explicitly started server")
}

// TestDisableWorkspaceAutoClose_DeleteWithOpenStream covers a client that
// deletes its workspace before the server has noticed its event stream
// closing. The stream still holds the workspace then, so the delete must
// take effect once the client's claim ends, even on a server that keeps
// workspaces open for headless work.
func TestDisableWorkspaceAutoClose_DeleteWithOpenStream(t *testing.T) {
	t.Parallel()

	departures := map[string]func(b *Backend, clientID string, held ...*Workspace){
		"stream ends": func(b *Backend, clientID string, held ...*Workspace) {
			for _, ws := range held {
				b.DetachClient(ws.ID, clientID)
			}
		},
		"client retires": func(b *Backend, clientID string, _ ...*Workspace) {
			_ = b.RetireClient(clientID)
		},
	}
	for name, depart := range departures {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b, _ := newTestBackend(t)
			b.DisableIdleShutdown()
			b.DisableWorkspaceAutoClose()
			b.SetDetachGrace(time.Hour)
			alone, aloneShutdowns := insertTestWorkspace(t, b, "/tmp/delete-alone")
			shared, sharedShutdowns := insertTestWorkspace(t, b, "/tmp/delete-shared")

			cid, other := newClientID(t), newClientID(t)
			require.NoError(t, b.AttachClient(shared.ID, other))
			for _, ws := range []*Workspace{alone, shared} {
				require.NoError(t, b.AttachClient(ws.ID, cid))
				require.NoError(t, b.DeleteWorkspace(ws.ID, cid))
			}
			require.Zero(t, aloneShutdowns.Load(), "the open stream still holds the workspace")

			depart(b, cid, alone, shared)
			require.Equal(t, int32(1), aloneShutdowns.Load(),
				"a deleted workspace must close with its last claim")
			_, err := b.GetWorkspace(alone.ID)
			require.ErrorIs(t, err, ErrWorkspaceNotFound)

			// The other client leaves without deleting the workspace they
			// shared, so that one stays open for headless work.
			require.NoError(t, b.RetireClient(other))
			require.Zero(t, sharedShutdowns.Load(),
				"a workspace its last client did not delete must stay open")
		})
	}
}

// -- Detach grace --
//
// The SSE stream is a client's refcount claim, so a stream that drops
// without an explicit release must not destroy the workspace before the
// client's reconnect loop can come back. These cover both outcomes of
// that window plus the fast path a clean exit still gets.

// TestDetachStream_GraceSurvivesReattach is the core regression: a
// momentary stream drop followed by a reconnect must leave the workspace
// exactly where it was. Before the grace, the reconnect came back to a
// workspace ID the server no longer knew, and every later request 404'd
// forever because a sibling session kept the server itself alive.
func TestDetachStream_GraceSurvivesReattach(t *testing.T) {
	t.Parallel()

	b, srvShutdowns := newTestBackend(t)
	b.SetDetachGrace(time.Hour)
	ws, wsShutdowns := insertTestWorkspace(t, b, "/tmp/blip")

	cid := newClientID(t)
	b.registerClient(ws, cid)
	require.NoError(t, b.AttachClient(ws.ID, cid))

	b.DetachClient(ws.ID, cid)
	require.Equal(t, int32(0), wsShutdowns.Load(),
		"a dropped stream must not tear the workspace down within the grace")
	live, err := b.GetWorkspace(ws.ID)
	require.NoError(t, err, "the workspace must still be addressable by its original ID")
	require.Same(t, ws, live)

	// The reconnect lands and converts the grace back into a stream claim.
	require.NoError(t, b.AttachClient(ws.ID, cid))
	ws.clientsMu.Lock()
	cs := ws.clients[cid]
	require.Equal(t, 1, cs.streams)
	require.Nil(t, cs.holdTimer, "re-attaching must cancel the grace timer")
	ws.clientsMu.Unlock()
	require.Equal(t, int32(0), srvShutdowns.Load())
}

// TestDetachStream_GraceExpiryTearsDown checks the grace is bounded: a
// client that never comes back must not pin the workspace (and with it
// the server) indefinitely.
func TestDetachStream_GraceExpiryTearsDown(t *testing.T) {
	t.Parallel()

	b, srvShutdowns := newTestBackend(t)
	b.SetDetachGrace(50 * time.Millisecond)
	ws, wsShutdowns := insertTestWorkspace(t, b, "/tmp/gone-for-good")

	cid := newClientID(t)
	b.registerClient(ws, cid)
	require.NoError(t, b.AttachClient(ws.ID, cid))
	b.DetachClient(ws.ID, cid)

	require.Eventually(t, func() bool { return srvShutdowns.Load() == 1 },
		2*time.Second, 10*time.Millisecond,
		"an unclaimed grace must expire and tear the workspace down")
	require.Equal(t, int32(1), wsShutdowns.Load())
	_, err := b.GetWorkspace(ws.ID)
	require.ErrorIs(t, err, ErrWorkspaceNotFound)
}

// TestDetachStream_ExplicitReleaseSkipsGrace keeps clean exits fast: a
// client that says goodbye before its stream closes is not coming back,
// so the grace must not delay the teardown.
func TestDetachStream_ExplicitReleaseSkipsGrace(t *testing.T) {
	t.Parallel()

	b, _ := newTestBackend(t)
	b.SetDetachGrace(time.Hour)
	ws, wsShutdowns := insertTestWorkspace(t, b, "/tmp/clean-exit")

	cid := newClientID(t)
	b.registerClient(ws, cid)
	require.NoError(t, b.AttachClient(ws.ID, cid))

	// The order a quitting client produces: release, then the stream ends.
	require.NoError(t, b.releaseHold(ws.ID, cid))
	require.Equal(t, int32(0), wsShutdowns.Load(), "the live stream still holds it")
	b.DetachClient(ws.ID, cid)

	require.Equal(t, int32(1), wsShutdowns.Load(),
		"an explicitly released client must tear down without waiting out the grace")
}

// TestRegisterClient_RearmsGraceAndCancelsRelease covers a client that
// recovers by re-creating the workspace rather than re-attaching: the
// duplicate create must buy it a fresh attach window and undo an earlier
// release, and the superseded timer must not be able to kill the new claim.
func TestRegisterClient_RearmsGraceAndCancelsRelease(t *testing.T) {
	t.Parallel()

	b, _ := newTestBackend(t)
	b.SetDetachGrace(50 * time.Millisecond)
	b.createGrace = time.Hour
	ws, wsShutdowns := insertTestWorkspace(t, b, "/tmp/rearm")

	cid := newClientID(t)
	b.registerClient(ws, cid)
	require.NoError(t, b.AttachClient(ws.ID, cid))
	require.NoError(t, b.releaseHold(ws.ID, cid))
	b.DetachClient(ws.ID, cid)
	require.Equal(t, int32(1), wsShutdowns.Load())

	// A second workspace, this time reclaimed by a duplicate create while
	// its short detach grace is running.
	ws2, ws2Shutdowns := insertTestWorkspace(t, b, "/tmp/rearm-2")
	b.registerClient(ws2, cid)
	require.NoError(t, b.AttachClient(ws2.ID, cid))
	b.DetachClient(ws2.ID, cid)
	b.registerClient(ws2, cid)

	ws2.clientsMu.Lock()
	require.False(t, ws2.clients[cid].released)
	ws2.clientsMu.Unlock()

	//nolint:forbidigo // The superseded 50ms timer has to be given its chance to fire.
	time.Sleep(200 * time.Millisecond)
	require.Equal(t, int32(0), ws2Shutdowns.Load(),
		"the re-armed claim must outlive the timer it replaced")
}

// -- Client retirement --

// TestRetireClient_ReleasesEveryClaim checks the primitive a quitting
// client relies on: one call drops its claims everywhere, whether they
// are held by a stream, a create hold, or a detach grace.
func TestRetireClient_ReleasesEveryClaim(t *testing.T) {
	t.Parallel()

	b, _ := newTestBackend(t)
	b.SetDetachGrace(time.Hour)
	b.createGrace = time.Hour

	streamed, streamedShutdowns := insertTestWorkspace(t, b, "/tmp/retire-stream")
	held, heldShutdowns := insertTestWorkspace(t, b, "/tmp/retire-hold")
	shared, sharedShutdowns := insertTestWorkspace(t, b, "/tmp/retire-shared")

	cid, other := newClientID(t), newClientID(t)
	b.registerClient(streamed, cid)
	require.NoError(t, b.AttachClient(streamed.ID, cid))
	b.registerClient(held, cid)
	b.registerClient(shared, cid)
	b.registerClient(shared, other)

	require.NoError(t, b.RetireClient(cid))

	require.Equal(t, int32(1), streamedShutdowns.Load())
	require.Equal(t, int32(1), heldShutdowns.Load())
	require.Equal(t, int32(0), sharedShutdowns.Load(),
		"a workspace another client is still using must be left alone")
	shared.clientsMu.Lock()
	require.NotContains(t, shared.clients, cid)
	require.Contains(t, shared.clients, other)
	shared.clientsMu.Unlock()

	// Idempotent: retiring twice is not an error and changes nothing.
	require.NoError(t, b.RetireClient(cid))
	require.Equal(t, int32(1), streamedShutdowns.Load())
}

// TestRetireClient_RefusesLaterCreates is what makes teardown exact
// without timing guesses. A recovery create whose response the client
// never saw can still land on the server afterwards; refusing it is the
// only way to guarantee it cannot leave a workspace nobody can name.
func TestRetireClient_RefusesLaterCreates(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	b := New(context.Background(), nil, "", func() {})
	t.Cleanup(func() { drainBackend(t, b) })

	cid := newClientID(t)
	require.NoError(t, b.RetireClient(cid))

	_, _, err := b.CreateWorkspace(protoWS(t.TempDir(), t.TempDir(), cid))
	require.ErrorIs(t, err, ErrClientRetired)
	require.Zero(t, b.workspaces.Len(), "a refused create must register nothing")
}

// TestRetireClient_DuringPendingCreate drives the actual ordering the
// design has to survive: retirement lands while a create is already
// inside its slow initialization, holding b.mu released. The create must
// notice at its commit point and discard the workspace it built rather
// than registering a claim for a client that has already gone.
func TestRetireClient_DuringPendingCreate(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	b := New(context.Background(), nil, "", func() {})
	t.Cleanup(func() { drainBackend(t, b) })

	cid := newClientID(t)
	cwd, dataDir := t.TempDir(), t.TempDir()

	createErr := make(chan error, 1)
	go func() {
		_, _, err := b.CreateWorkspace(protoWS(cwd, dataDir, cid))
		createErr <- err
	}()

	// pending is bumped under b.mu before the create releases the lock for
	// its slow init (config, db, app), and dropped only after the workspace
	// is registered. Observing pending == 1 therefore means the create is
	// genuinely mid-flight with b.mu free — the exact window retirement has
	// to cover. Nothing here fakes the race; the create really is running.
	require.Eventually(t, func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return b.pending == 1
	}, 30*time.Second, time.Millisecond, "create must reach its slow path")

	require.NoError(t, b.RetireClient(cid))

	require.ErrorIs(t, <-createErr, ErrClientRetired,
		"a create that commits after retirement must be refused")
	require.Zero(t, b.workspaces.Len(), "no workspace may be left behind")
}

// -- Shutdown as an atomic decision --

// TestShutdownIfIdle_RefusesWhileWorkspaceLive is the guard that keeps a
// second session alive: an upgrading client asks a mismatched server to
// stand down, and only the server can answer without racing a session
// that arrives between the question and the answer.
func TestShutdownIfIdle_RefusesWhileWorkspaceLive(t *testing.T) {
	t.Parallel()

	b, shutdowns := newTestBackend(t)
	ws, _ := insertTestWorkspace(t, b, "/tmp/in-use")
	cid := newClientID(t)
	b.registerClient(ws, cid)

	require.False(t, b.ShutdownIfIdle(), "a server hosting a workspace must refuse")
	require.Equal(t, int32(0), shutdowns.Load())

	// Refusing must not latch anything: the server keeps serving.
	b.mu.Lock()
	require.False(t, b.closing)
	b.mu.Unlock()
}

// TestShutdownIfIdle_RefusesWhileCreatePending closes the subtler half of
// the same window: a workspace still working through its slow startup is
// not yet in the workspace map, so a count-based check would call the
// server idle and kill a session that is being born.
func TestShutdownIfIdle_RefusesWhileCreatePending(t *testing.T) {
	t.Parallel()

	b, shutdowns := newTestBackend(t)
	b.mu.Lock()
	b.pending = 1
	b.mu.Unlock()

	require.False(t, b.ShutdownIfIdle())
	require.Equal(t, int32(0), shutdowns.Load())
}

// TestShutdownIfIdle_GrantedAndFinal preserves upgrades: an idle server
// does stand down, and the decision is final so a create arriving
// afterwards is refused instead of being initialized on a dying process.
func TestShutdownIfIdle_GrantedAndFinal(t *testing.T) {
	t.Parallel()

	b, shutdowns := newTestBackend(t)
	require.True(t, b.ShutdownIfIdle())
	require.Equal(t, int32(1), shutdowns.Load())

	_, _, err := b.CreateWorkspace(protoWS(t.TempDir(), t.TempDir(), newClientID(t)))
	require.ErrorIs(t, err, ErrServerShuttingDown)
}

// TestShutdownIfIdle_RefusedByExplicitServer keeps a client of another
// build from replacing a server the user started with `crush server`: the
// replacement it spawns would shut itself down once idle.
func TestShutdownIfIdle_RefusedByExplicitServer(t *testing.T) {
	t.Parallel()

	b, shutdowns := newTestBackend(t)
	b.DisableIdleShutdown()

	require.False(t, b.ShutdownIfIdle(), "an explicitly started server must refuse")
	require.Equal(t, int32(0), shutdowns.Load())
	require.False(t, b.Closing())
}

// TestIdleShutdown_RefusesLaterCreates covers the same finality for the
// unprompted path: a server that decided to exit because it went idle
// must not accept the create of a client that arrives a moment later.
func TestIdleShutdown_RefusesLaterCreates(t *testing.T) {
	t.Parallel()

	b, shutdowns := newTestBackend(t)
	b.SetIdleShutdownDelay(10 * time.Millisecond)
	ws, _ := insertTestWorkspace(t, b, "/tmp/going-idle")
	cid := newClientID(t)
	require.NoError(t, b.AttachClient(ws.ID, cid))
	b.DetachClient(ws.ID, cid)

	require.Eventually(t, func() bool { return shutdowns.Load() == 1 },
		2*time.Second, 10*time.Millisecond)

	_, _, err := b.CreateWorkspace(protoWS(t.TempDir(), t.TempDir(), cid))
	require.ErrorIs(t, err, ErrServerShuttingDown,
		"the client must be told to retry against a replacement server")
}

// TestShutdownWorkspaces_TearsDownEachOnceInParallel covers a server told
// to stop while hosting live workspaces: each is torn down exactly once,
// concurrently, and the backend refuses creates and server re-shutdowns.
func TestShutdownWorkspaces_TearsDownEachOnceInParallel(t *testing.T) {
	t.Parallel()

	b, serverShutdowns := newTestBackend(t)
	const n = 3
	var started sync.WaitGroup
	started.Add(n)
	release := make(chan struct{})
	counts := make([]*atomic.Int32, n)
	workspaces := make([]*Workspace, n)
	for i := range n {
		ws, count := insertTestWorkspace(t, b, fmt.Sprintf("/tmp/live-%d", i))
		ws.shutdownFn = func() {
			count.Add(1)
			started.Done()
			<-release
		}
		counts[i], workspaces[i] = count, ws
	}

	done := make(chan error, 1)
	go func() { done <- b.ShutdownWorkspaces(t.Context()) }()
	// Every teardown must be in flight at once; serial teardown would
	// block here on the first workspace forever.
	started.Wait()
	close(release)
	require.NoError(t, <-done)

	for _, count := range counts {
		require.Equal(t, int32(1), count.Load())
	}
	require.Zero(t, b.workspaces.Len())
	require.Empty(t, b.pathIndex)

	// A detach racing the shutdown must not tear a workspace down again,
	// nor trigger the idle server shutdown.
	b.teardown(workspaces[0])
	require.Equal(t, int32(1), counts[0].Load())
	require.Zero(t, serverShutdowns.Load())

	_, _, err := b.CreateWorkspace(protoWS(t.TempDir(), t.TempDir(), newClientID(t)))
	require.ErrorIs(t, err, ErrServerShuttingDown)
}

// TestShutdownWorkspaces_GivesUpAtDeadline covers a workspace whose
// teardown hangs: the caller's deadline wins, not the slowest workspace.
func TestShutdownWorkspaces_GivesUpAtDeadline(t *testing.T) {
	t.Parallel()

	b, _ := newTestBackend(t)
	ws, _ := insertTestWorkspace(t, b, "/tmp/stuck")
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	ws.shutdownFn = func() { <-release }

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, b.ShutdownWorkspaces(ctx), context.DeadlineExceeded)
	require.Zero(t, b.workspaces.Len())
}

// TestShutdownWorkspaces_WaitsForTeardownInFlight guards against a stop
// returning while a workspace that already left the index is still being
// torn down by its expired detach grace.
func TestShutdownWorkspaces_WaitsForTeardownInFlight(t *testing.T) {
	t.Parallel()
	b, _ := newTestBackend(t)
	b.SetDetachGrace(10 * time.Millisecond)
	b.SetIdleShutdownDelay(time.Hour)
	ws, _ := insertTestWorkspace(t, b, "/tmp/tearing-down")
	started, release := make(chan struct{}), make(chan struct{})
	open := sync.OnceFunc(func() { close(release) })
	t.Cleanup(open)
	var finished atomic.Bool
	ws.shutdownFn = func() {
		close(started)
		<-release
		finished.Store(true)
	}

	cid := newClientID(t)
	b.registerClient(ws, cid)
	require.NoError(t, b.AttachClient(ws.ID, cid))
	b.DetachClient(ws.ID, cid)
	<-started

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, b.ShutdownWorkspaces(ctx), context.DeadlineExceeded)
	open()
	require.NoError(t, b.ShutdownWorkspaces(t.Context()))
	require.True(t, finished.Load(), "the stop returned before the teardown finished")
}
