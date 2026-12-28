package lua

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/charlievieth/fastwalk"
	"github.com/charmbracelet/crush/internal/dirid"
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/home"
	glua "github.com/yuin/gopher-lua"
)

// readFile implements crush.fs.read(path).
func (p *Plugin) readFile(L *glua.LState) int {
	path := p.pathArg(L, 1)
	data, err := await(p, L, func(context.Context) ([]byte, error) {
		if err := checkFile(path); err != nil {
			return nil, err
		}
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		data, err := readLimited(f)
		if errors.Is(err, errTooLarge) {
			err = fmt.Errorf("can't read %s: %w", path, err)
		}
		return data, err
	})
	if err != nil {
		return pushFailure(L, err)
	}
	L.Push(glua.LString(data))
	return 1
}

// checkFile refuses what is there but is not a plain file. A pipe keeps its
// reader waiting, some devices never end, and the terminal belongs to the UI.
func checkFile(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a file", path)
	}
	return nil
}

// writeFile implements crush.fs.write(path, text).
func (p *Plugin) writeFile(L *glua.LState) int { return p.putFile(L, os.O_TRUNC) }

// appendFile implements crush.fs.append(path, text).
func (p *Plugin) appendFile(L *glua.LState) int { return p.putFile(L, os.O_APPEND) }

// putFile writes a file, which keeps its mode if it is there already, and
// the directories on the way to it.
func (p *Plugin) putFile(L *glua.LState, how int) int {
	path, text := p.pathArg(L, 1), L.CheckString(2)
	return p.attempt(L, func(context.Context) error {
		if err := checkFile(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|how, 0o644)
		if err != nil {
			return err
		}
		_, err = f.WriteString(text)
		return cmp.Or(err, f.Close())
	})
}

// fileExists implements crush.fs.exists(path).
func (p *Plugin) fileExists(L *glua.LState) int {
	path := p.pathArg(L, 1)
	_, err := await(p, L, func(context.Context) (fs.FileInfo, error) { return os.Stat(path) })
	L.Push(glua.LBool(err == nil))
	return 1
}

// statFile implements crush.fs.stat(path). The mode is the one chmod takes,
// such as "644".
func (p *Plugin) statFile(L *glua.LState) int {
	path := p.pathArg(L, 1)
	info, err := await(p, L, func(context.Context) (fs.FileInfo, error) { return os.Stat(path) })
	if err != nil {
		return pushFailure(L, err)
	}
	L.Push(toLua(L, map[string]any{
		"size":     info.Size(),
		"modified": info.ModTime().Unix(),
		"dir":      info.IsDir(),
		"mode":     fmt.Sprintf("%03o", info.Mode().Perm()),
	}))
	return 1
}

// isDir reports whether an entry of a directory is one itself or a link to
// one.
func isDir(path string, entry fs.DirEntry) bool {
	if entry.Type()&fs.ModeSymlink == 0 {
		return entry.IsDir()
	}
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// listDir implements crush.fs.list(dir), sorted by name.
func (p *Plugin) listDir(L *glua.LState) int {
	path := p.pathArg(L, 1)
	entries, err := await(p, L, func(context.Context) ([]map[string]any, error) {
		found, err := os.ReadDir(path)
		entries := make([]map[string]any, len(found))
		for i, entry := range found {
			entries[i] = map[string]any{
				"name": entry.Name(),
				"dir":  isDir(filepath.Join(path, entry.Name()), entry),
			}
		}
		return entries, err
	})
	if err != nil {
		return pushFailure(L, err)
	}
	L.Push(toLua(L, entries))
	return 1
}

// makeDir implements crush.fs.mkdir(path).
func (p *Plugin) makeDir(L *glua.LState) int {
	path := p.pathArg(L, 1)
	return p.attempt(L, func(context.Context) error { return os.MkdirAll(path, 0o755) })
}

// holds reports whether removing path would remove dir. What a folder is called
// says little about that: it has other names through links, as all of /tmp has
// on macOS, and in another case, where that makes no difference.
func holds(path, dir string) bool {
	if fsext.HasPrefix(dir, path) {
		return true
	}
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return false // Only the link would go.
	}
	id, _ := dirid.Of(path)
	names := []string{dir}
	if real, err := fsext.ResolvePath(dir); err == nil {
		names = append(names, real)
	}
	for _, dir := range names {
		for last := ""; dir != last; dir = filepath.Dir(dir) {
			if other, _ := dirid.Of(dir); other.Same(id) {
				return true
			}
			last = dir
		}
	}
	return false
}

// removeFile implements crush.fs.remove(path, { recursive = true }).
func (p *Plugin) removeFile(L *glua.LState) int {
	path := p.pathArg(L, 1)
	s := optionsArg(L, 2)
	recursive := s.flag("recursive", false)
	checkOptions(L, 2, s)
	// One empty variable is all it takes to ask for this.
	if tooMuch, _ := await(p, L, func(context.Context) (bool, error) {
		return holds(path, p.m.opts.WorkingDir) || holds(path, home.Dir()), nil
	}); tooMuch {
		L.ArgError(1, fmt.Sprintf("%s holds the whole project or home folder, which a plugin can't remove", path))
	}
	return p.attempt(L, func(context.Context) error {
		if recursive {
			return os.RemoveAll(path)
		}
		err := os.Remove(path)
		if entries, _ := os.ReadDir(path); err != nil && len(entries) > 0 {
			return fmt.Errorf("%s is not empty; pass { recursive = true } to remove everything in it", path)
		}
		return err
	})
}

// glob implements crush.fs.glob(pattern), which finds files the way Crush's
// own tools do: ** goes through directories, and what ignore files name is
// left out unless the pattern starts in there.
func (p *Plugin) glob(L *glua.LState) int {
	pattern := filepath.ToSlash(home.Long(L.CheckString(1)))
	if !doublestar.ValidatePattern(pattern) {
		return pushFailure(L, fmt.Errorf("%q is not a valid pattern", pattern))
	}
	base, pattern := doublestar.SplitPattern(pattern)
	root := p.abs(base)
	var conf fastwalk.Config
	if !strings.Contains(pattern, "**") {
		conf.MaxDepth = strings.Count(pattern, "/") + 1
	}
	files, err := await(p, L, func(ctx context.Context) ([]string, error) {
		var files []string
		err := walk(ctx, conf, root, p.ignored(root), func(path string, _ fs.DirEntry) error {
			rel, err := filepath.Rel(root, path)
			if err == nil && doublestar.MatchUnvalidated(pattern, filepath.ToSlash(rel)) {
				files = append(files, p.rel(path))
			}
			return nil
		})
		if errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
		slices.Sort(files)
		return files, err
	})
	if err != nil {
		return pushFailure(L, err)
	}
	L.Push(toLua(L, files))
	return 1
}

// walk calls visit, one at a time and in no order, for the files below dir
// that are not ignored. It does not follow links to directories.
func walk(ctx context.Context, conf fastwalk.Config, dir string, ignored func(path string, isDir bool) bool, visit func(path string, entry fs.DirEntry) error) error {
	var mu sync.Mutex
	return fastwalk.Walk(&conf, dir, func(path string, entry fs.DirEntry, err error) error {
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case err != nil || path == dir:
			return nil // What can't be read has nothing to show.
		case ignored(path, entry.IsDir()):
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		case isDir(path, entry):
			return nil
		}
		mu.Lock()
		defer mu.Unlock()
		return visit(path, entry)
	})
}

// ignored returns the function that tells what a walk of dir leaves out: what
// the project's ignore files name, as for Crush's own tools. If they name dir
// itself, only those in it count, as whoever asks for it wants to see it.
func (p *Plugin) ignored(dir string) func(path string, isDir bool) bool {
	project := p.m.opts.WorkingDir
	rules := fsext.NewFastGlobWalker(project)
	if !fsext.HasPrefix(dir, project) || rules.ShouldSkipDir(dir) {
		rules = fsext.NewFastGlobWalker(dir)
	}
	return func(path string, isDir bool) bool {
		if isDir {
			return rules.ShouldSkipDir(path)
		}
		return rules.ShouldSkip(path)
	}
}
