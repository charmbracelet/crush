package plugins

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type pausedArchiveBody struct {
	io.Reader
	ready <-chan struct{}
	ctx   context.Context
}

func (b *pausedArchiveBody) Read(data []byte) (int, error) {
	select {
	case <-b.ready:
		return b.Reader.Read(data)
	case <-b.ctx.Done():
		return 0, b.ctx.Err()
	}
}

func (*pausedArchiveBody) Close() error { return nil }

type pausedArchiveTransport struct {
	archive  []byte
	entered  chan struct{}
	ready    chan struct{}
	tarballs atomic.Int32
}

func (r *pausedArchiveTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	var body io.ReadCloser
	if strings.Contains(req.URL.Path, "/commits/") {
		body = io.NopCloser(strings.NewReader(fmt.Sprintf(`{"sha":%q}`, commitOne)))
	} else if strings.Contains(req.URL.Path, "/tarball/") {
		body = io.NopCloser(bytes.NewReader(r.archive))
		if r.tarballs.Add(1) == 1 {
			body = &pausedArchiveBody{Reader: body, ready: r.ready, ctx: req.Context()}
			close(r.entered)
		}
	} else {
		return nil, fmt.Errorf("unexpected test request: %s", req.URL.Path)
	}
	return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: body, Request: req}, nil
}

type pausedInstall struct {
	root    string
	source  Source
	github  GitHub
	release func()
	done    chan struct{}
	stage   string
	err     error
}

func startPausedInstall(t *testing.T) *pausedInstall {
	t.Helper()
	transport := &pausedArchiveTransport{
		archive: tarGz(t, "repo-abc", map[string]string{"one.sh": oneScript}),
		entered: make(chan struct{}),
		ready:   make(chan struct{}),
	}
	ctx, cancel := context.WithCancel(context.Background())
	var release sync.Once
	installing := &pausedInstall{
		root:   t.TempDir(),
		source: mustSource(t, testRepo),
		github: GitHub{BaseURL: "https://plugins.invalid", Client: &http.Client{Transport: transport}, Token: "test-only"},
		release: func() {
			release.Do(func() { close(transport.ready) })
		},
		done: make(chan struct{}),
	}
	go func() {
		_, installing.err = Install(ctx, Options{Root: installing.root, Source: installing.source, GitHub: installing.github})
		close(installing.done)
	}()
	t.Cleanup(func() {
		cancel()
		installing.release()
		<-installing.done
	})
	select {
	case <-transport.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("First install did not request its archive")
	}
	stages, err := filepath.Glob(filepath.Join(installing.root, "."+installing.source.DirName()+".stage-*"))
	require.NoError(t, err)
	require.Len(t, stages, 1)
	installing.stage = stages[0]
	return installing
}

func (p *pausedInstall) finish(t *testing.T) {
	t.Helper()
	p.release()
	<-p.done
	require.NoError(t, p.err)
}

func TestInstallDoesNotDeleteAnotherActiveInstallStage(t *testing.T) {
	t.Parallel()
	first := startPausedInstall(t)
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()

	_, err := Install(ctx, Options{Root: first.root, Source: first.source, GitHub: first.github})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.DirExists(t, first.stage)
	first.finish(t)
	result, err := Install(context.Background(), Options{Root: first.root, Source: first.source, GitHub: first.github})
	require.NoError(t, err)
	require.True(t, result.UpToDate)
}

func TestPluginInstallLocksAreScopedToTheRootAndSource(t *testing.T) {
	t.Parallel()
	for _, differentRoot := range []bool{false, true} {
		name := "different_source"
		if differentRoot {
			name = "different_root"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			first := startPausedInstall(t)
			root, source := first.root, Source{Author: "other", Repo: "plugins"}
			if differentRoot {
				root, source = t.TempDir(), first.source
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()

			_, err := Install(ctx, Options{Root: root, Source: source, GitHub: first.github})
			require.NoError(t, err)
			require.DirExists(t, first.stage)
			first.finish(t)
		})
	}
}

func TestPluginMutationsWaitForAnActiveInstall(t *testing.T) {
	t.Parallel()
	for _, operation := range []string{"update", "trust", "remove"} {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			first := startPausedInstall(t)
			done := make(chan error, 1)
			go func() {
				var err error
				switch operation {
				case "update":
					_, err = Update(context.Background(), UpdateOptions{Root: first.root, Source: first.source, GitHub: first.github})
				case "trust":
					_, _, err = Trust(first.root, first.source)
				case "remove":
					_, err = Remove(first.root, first.source)
				}
				done <- err
			}()
			var early bool
			var err error
			select {
			case err = <-done:
				early = true
			case <-time.After(100 * time.Millisecond):
			}
			first.finish(t)
			if !early {
				err = <-done
			}
			require.False(t, early, "Mutation must wait for the in-progress installation")
			require.NoError(t, err)
		})
	}
}
