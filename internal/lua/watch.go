package lua

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"time"

	"github.com/charlievieth/fastwalk"
	"github.com/charmbracelet/crush/internal/fsext"
	glua "github.com/yuin/gopher-lua"
)

const (
	// watchInterval is how often a watch looks for changes.
	watchInterval = 500 * time.Millisecond

	// watchSettle is how long nothing may change before a watch calls its
	// function, so that it sees a finished file, and one change instead of
	// many when a branch is switched. watchRounds bounds the wait for a
	// file that is written to all the time.
	watchSettle = 100 * time.Millisecond
	watchRounds = 10

	// watchRest is how many times longer than a look the pause after it is
	// at least. So a watch never takes more than a twentieth of a core, and
	// for a directory with 40,000 files it looks every few seconds.
	watchRest = 20

	// maxWatched bounds the files of one watch, whose sizes and times are
	// all kept in memory.
	maxWatched = 100_000
)

// watch implements crush.fs.watch(path, fn), which calls fn when the file at
// path, or any file below it, has changed, appeared or gone. fn gets the
// path of what changed, or of the directory they share if several files did.
// It is never called while it still runs.
//
// A watch compares sizes and times, as the config store does to notice a
// changed config. So it works on every file system and for files that are
// not there yet, and it keeps no files open, which would run Crush out of
// them in a big directory on macOS.
func (p *Plugin) watch(L *glua.LState) int {
	path, fn := p.pathArg(L, 1), L.CheckFunction(2)
	w := &watcher{p: p, path: path}
	if _, err := await(p, L, func(ctx context.Context) (any, error) { return nil, w.begin(ctx) }); err != nil {
		return pushFailure(L, err)
	}
	ctx, stop := context.WithCancel(p.ctx)
	remove := p.keep(stop)
	changed := func(path string) {
		// The function may remove the watch and go on, so it runs for as
		// long as the plugin does.
		p.report("the function watching "+p.rel(w.path), p.call(p.ctx, fn, func(*glua.LState) []glua.LValue {
			return []glua.LValue{glua.LString(p.rel(path))}
		}, nil))
	}
	p.whenStarted(func() {
		go func() { p.report("watching "+p.rel(w.path), w.run(ctx, changed)) }()
	})
	L.Push(p.newHandle(L, remove, nil))
	return 1
}

// watcher looks for changes of a file or of those in a directory.
type watcher struct {
	p     *Plugin
	path  string
	files fileTimes // as they were at the last change

	ignored func(path string, isDir bool) bool
	// known has what ignored said about the paths of the last look. Asking
	// it takes several times as long as all the rest.
	known map[string]bool
}

// begin takes the present state as the one to tell changes from.
func (w *watcher) begin(ctx context.Context) error {
	w.ignored, w.known = w.p.ignored(w.path), nil
	files, err := w.look(ctx)
	w.files = files
	return err
}

// run calls changed with the path of every change until ctx ends.
func (w *watcher) run(ctx context.Context, changed func(path string)) error {
	last, rounds, pause := w.files, 0, watchInterval
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pause):
		}
		start := time.Now()
		now, err := w.look(ctx)
		if err != nil {
			return err
		}
		rest := watchRest * time.Since(start)
		if !maps.Equal(now, last) && rounds < watchRounds {
			last, rounds, pause = now, rounds+1, max(watchSettle, rest)
			continue
		}
		last, rounds, pause = now, 0, max(watchInterval, rest)
		if path := now.changedSince(w.files); path != "" {
			w.files = now
			// An ignore file may be among what changed.
			w.ignored, w.known = w.p.ignored(w.path), nil
			changed(path)
		}
	}
}

// look returns the state of the file at the watched path or, for a directory,
// of the files below it. A path that leads nowhere has none.
func (w *watcher) look(ctx context.Context) (fileTimes, error) {
	files := make(fileTimes, len(w.files))
	info, err := os.Stat(w.path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return files, nil
	case err != nil:
		return nil, err
	case !info.IsDir():
		files.add(w.path, info)
		return files, nil
	}
	known := make(map[string]bool, len(w.known))
	ignored := func(path string, isDir bool) bool {
		skip, ok := w.known[path]
		if !ok {
			skip = w.ignored(path, isDir)
		}
		known[path] = skip
		return skip
	}
	// One worker, which calls the functions one after another, is gentler on
	// the machine than being done sooner.
	err = walk(ctx, fastwalk.Config{NumWorkers: 1}, w.path, ignored, func(path string, entry fs.DirEntry) error {
		if len(files) == maxWatched {
			return fmt.Errorf("%s has more than %d files, which is too many to watch; pick a directory in it", w.path, maxWatched)
		}
		if info, err := fastwalk.StatDirEntry(path, entry); err == nil {
			files.add(path, info)
		}
		return nil
	})
	w.known = known
	return files, err
}

// fileTimes is the state of some files, by path.
type fileTimes map[string]fileTime

type fileTime struct{ size, modified int64 }

func (f fileTimes) add(path string, info fs.FileInfo) {
	f[path] = fileTime{size: info.Size(), modified: info.ModTime().UnixNano()}
}

// changedSince returns the path at or below which everything that differs
// from before is, or "" if nothing does.
func (f fileTimes) changedSince(before fileTimes) string {
	var changed string
	include := func(path string) {
		if changed == "" {
			changed = path
		}
		for !fsext.HasPrefix(path, changed) {
			changed = filepath.Dir(changed)
		}
	}
	for path, now := range f {
		if then, ok := before[path]; !ok || then != now {
			include(path)
		}
	}
	for path := range before {
		if _, ok := f[path]; !ok {
			include(path)
		}
	}
	return changed
}
