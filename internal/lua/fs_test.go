package lua_test

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/home"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFiles(t *testing.T) {
	t.Parallel()
	dir, outside := t.TempDir(), t.TempDir()
	ev := eval(t, dir, `
		local fs = crush.fs
		local bytes = "a\0\255\r\n"
		ev.write = fs.write("new/dir/data.bin", bytes)
		ev.append = fs.append("new/dir/data.bin", "more")
		ev.same = fs.read("new/dir/data.bin") == bytes .. "more"
		ev.shorter = fs.write("new/dir/data.bin", 12) and fs.read("new/dir/data.bin")
		ev.fresh = fs.append("log/today.txt", "first") and fs.read("log/today.txt")
		ev.outside = fs.write("`+filepath.ToSlash(outside)+`/x.txt", "x") and fs.exists("`+filepath.ToSlash(outside)+`/x.txt")
		ev.home = fs.write("~/lua-fs-test/x.txt", "in home") and fs.read("~/lua-fs-test/x.txt")
		ev.exists = { fs.exists("new"), fs.exists("new/dir/data.bin"), fs.exists("nope"), fs.exists("new/dir/data.bin/x") }
		ev.mkdir = fs.mkdir("a/b/c") and fs.mkdir("a/b/c")
		fs.write("b.txt", "")
		ev.list = fs.list(".")
		ev.empty = #fs.list("a/b/c")
		ev.gone = { fs.remove("log/today.txt"), fs.exists("log/today.txt") }
		ev.tree = { fs.remove("a", { recursive = true }), fs.exists("a") }`)
	require.Equal(t, lua.Event{
		"write": true, "append": true, "same": true, "shorter": "12", "fresh": "first",
		"outside": true, "home": "in home", "mkdir": true, "empty": 0.0,
		"exists": []any{true, true, false, false},
		"list": []any{
			map[string]any{"name": "a", "dir": true},
			map[string]any{"name": "b.txt", "dir": false},
			map[string]any{"name": "log", "dir": true},
			map[string]any{"name": "new", "dir": true},
		},
		"gone": []any{true, false},
		"tree": []any{true, false},
	}, ev)
	require.Equal(t, "in home", read(t, home.Dir(), "lua-fs-test", "x.txt"))
}

// The folder above C:/Users is C:, which must not be one in the project.
func TestDrives(t *testing.T) {
	t.Parallel()
	drive := filepath.VolumeName(t.TempDir())
	if drive == "" {
		t.Skip("only Windows has drives")
	}
	ev := eval(t, t.TempDir(), `ev.found = #assert(crush.fs.list("`+drive+`")) > 0`)
	require.Equal(t, true, ev["found"])
}

func TestFileFailuresAreValues(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, dir+"/full/file.txt", "keep me")
	for call, want := range map[string]string{
		`read("gone.txt")`:              "gone.txt: no such file",
		`read("full")`:                  "full is not a file",
		`write("full", "x")`:            "full is not a file",
		`append("full", "x")`:           "full is not a file",
		`write("full/file.txt/x", "x")`: "not a directory",
		`stat("gone.txt")`:              "gone.txt: no such file",
		`list("gone")`:                  "gone: no such file",
		`list("full/file.txt")`:         "not a directory",
		`mkdir("full/file.txt")`:        "not a directory",
		`remove("gone.txt")`:            "gone.txt: no such file",
		`remove("full")`:                "full is not empty; pass { recursive = true }",
		`glob("a[")`:                    `"a[" is not a valid pattern`,
	} {
		ev := eval(t, dir, `local value, message = crush.fs.`+call+` ev.failed, ev.message = value == nil, message`)
		require.Equal(t, true, ev["failed"], call)
		if runtime.GOOS != "windows" {
			require.Contains(t, ev["message"], want, call)
		}
	}
	require.Equal(t, "keep me", read(t, dir, "full", "file.txt"))
}

func TestFilesKeepTheirMode(t *testing.T) {
	t.Parallel()
	needsUnix(t)
	dir := t.TempDir()
	write(t, dir+"/run.sh", "echo old")
	require.NoError(t, os.Chmod(dir+"/run.sh", 0o750))
	require.NoError(t, os.Symlink("run.sh", dir+"/link.sh"))
	ev := eval(t, dir, `
		crush.fs.write("link.sh", "echo new")
		ev.stat = crush.fs.stat("run.sh")
		ev.fresh = crush.fs.stat("run.sh").modified >= os.time() - 60`)
	info, err := os.Stat(dir + "/run.sh")
	require.NoError(t, err)
	require.Equal(t, map[string]any{"size": 8.0, "modified": float64(info.ModTime().Unix()), "dir": false, "mode": "750"}, ev["stat"])
	require.Equal(t, true, ev["fresh"])
	require.Equal(t, "echo new", read(t, dir, "run.sh"))
	link, err := os.Lstat(dir + "/link.sh")
	require.NoError(t, err)
	require.Equal(t, os.ModeSymlink, link.Mode().Type(), "the link must stay one")
}

func TestBigFilesAreRefused(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(dir+"/big", nil, 0o600))
	require.NoError(t, os.Truncate(dir+"/big", 64<<20+1))
	ev := eval(t, dir, `ev.value, ev.message = crush.fs.read("big")`)
	require.Nil(t, ev["value"])
	require.Contains(t, ev["message"], "big: it is larger than 64 MiB")
}

func TestGlob(t *testing.T) {
	t.Parallel()
	dir, outside := t.TempDir(), t.TempDir()
	for _, file := range []string{
		"main.go", "a/one.go", "a/b/two.go", "a/b/two.txt", "a/b/c/three.go", ".github/ci.yml",
		"node_modules/x/x.go", "secret/key.go", "dist/app.go", "a/local.gen.go", "a/b/keep/k.go",
	} {
		write(t, filepath.Join(dir, file), "")
	}
	write(t, dir+"/.gitignore", "secret/\n*.gen.go\n")
	write(t, dir+"/a/b/.crushignore", "keep\n")
	write(t, outside+"/note.md", "")
	slashed := filepath.ToSlash(outside)
	for pattern, want := range map[string][]any{
		"*.go":             {"main.go"},
		"main.go":          {"main.go"},
		"**/*.go":          {"a/b/c/three.go", "a/b/two.go", "a/one.go", "main.go"},
		"a/*/*":            {"a/b/.crushignore", "a/b/two.go", "a/b/two.txt"},
		"a/**/t*.{go,txt}": {"a/b/c/three.go", "a/b/two.go", "a/b/two.txt"},
		".github/*":        {".github/ci.yml"},
		// Whoever names an ignored directory wants what is in there.
		"node_modules/**/*.go": {"node_modules/x/x.go"},
		"secret/*":             {"secret/key.go"},
		"a":                    {},
		"nope/*":               {},
		"":                     {},
		slashed + "/*.md":      {slashed + "/note.md"},
	} {
		require.Equal(t, want, eval(t, dir, `ev.files = crush.fs.glob("`+pattern+`")`)["files"], pattern)
	}
}

func TestGlobThroughALinkedProject(t *testing.T) {
	t.Parallel()
	needsUnix(t)
	dir := t.TempDir()
	write(t, dir+"/real/a.go", "")
	write(t, dir+"/real/sub/b.go", "")
	require.NoError(t, os.Symlink("sub", dir+"/real/alias.go"))
	require.NoError(t, os.Symlink("a.go", dir+"/real/c.go"))
	require.NoError(t, os.Symlink("real", dir+"/project"))
	require.Equal(t, []any{"a.go", "c.go", "sub/b.go"}, eval(t, dir+"/project", `ev.files = crush.fs.glob("**/*.go")`)["files"])
}

// Commands print where a project is, not the link that it was opened by. On
// macOS that is so for all of /tmp, and the case of a name does not matter.
func TestRemoveKnowsTheProjectByOtherNames(t *testing.T) {
	t.Parallel()
	refused := func(work, path string) {
		t.Helper()
		ev := eval(t, work, `ev.result = { pcall(crush.fs.remove, [[`+path+`]], { recursive = true }) }`)
		require.FileExists(t, filepath.Join(work, "a.go"))
		require.Contains(t, ev["result"].([]any)[1], "the whole project")
	}
	dir := t.TempDir()
	write(t, dir+"/Real/App/a.go", "")
	if _, err := os.Stat(dir + "/REAL"); err == nil {
		refused(dir+"/Real/App", "../../REAL/app")
		refused(dir+"/Real/App", "../../REAL")
	}

	needsUnix(t)
	require.NoError(t, os.Symlink("Real", dir+"/linked"))
	require.NoError(t, os.Symlink("Real/App", dir+"/project"))
	refused(dir+"/project", "../Real/App")
	refused(dir+"/project", "../Real")
	refused(dir+"/Real/App", "../../linked/App")
	refused(dir+"/Real/App", "../../linked/../Real")

	eval(t, dir+"/Real/App", `assert(crush.fs.remove("../../linked", { recursive = true }))`)
	require.NoFileExists(t, dir+"/linked", "a link is not what it leads to")
	require.FileExists(t, dir+"/Real/App/a.go")
}

// watching loads a plugin that shows what a watch of path reports.
func watching(t *testing.T, dir, path string) *luatest.Fake {
	t.Helper()
	_, ui := loadIn(t, lua.Options{WorkingDir: dir}, `assert(crush.fs.watch("`+path+`", crush.notify))`)
	return ui
}

func TestWatchFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, dir+"/notes.txt", "one")
	write(t, dir+"/other.txt", "")
	ui := watching(t, dir, "notes.txt")
	write(t, dir+"/other.txt", "changed")
	write(t, dir+"/notes.txt", "one, two")
	ui.WaitMessages(t, "notes.txt")

	// Editors save by moving a new file over the old one.
	write(t, dir+"/notes.tmp", "one, two, three")
	require.NoError(t, os.Rename(dir+"/notes.tmp", dir+"/notes.txt"))
	ui.WaitMessages(t, "notes.txt", "notes.txt")

	require.NoError(t, os.Remove(dir+"/notes.txt"))
	ui.WaitMessages(t, "notes.txt", "notes.txt", "notes.txt")
}

func TestWatchDirectory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, dir+"/.gitignore", "*.gen\n")
	write(t, dir+"/src/a/one.go", "")
	ui := watching(t, dir, "src")
	write(t, dir+"/src/a/ignored.gen", "")
	write(t, dir+"/src/node_modules/x.js", "")
	write(t, dir+"/outside.txt", "")
	write(t, dir+"/src/a/one.go", "changed")
	ui.WaitMessages(t, "src/a/one.go")
	// Several changes at once are one call, for the directory they share.
	write(t, dir+"/new/c/two.go", "")
	write(t, dir+"/new/d/three.go", "")
	require.NoError(t, os.Rename(dir+"/new", dir+"/src/a/b"))
	ui.WaitMessages(t, "src/a/one.go", "src/a/b")
}

func TestWatchWhatIsNotThereYet(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ui := watching(t, dir, "build")
	write(t, dir+"/build/out.txt", "done")
	ui.WaitMessages(t, "build/out.txt")
}

func TestWatchWaitsUntilWritingStops(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, dir+"/log.txt", "")
	_, ui := loadIn(t, lua.Options{WorkingDir: dir}, `
		crush.fs.watch("log.txt", function(path) crush.notify(crush.fs.read(path)) end)`)
	begin, text := time.Now(), ""
	for range 40 {
		text += "x"
		write(t, dir+"/log.txt", text)
		time.Sleep(10 * time.Millisecond)
	}
	require.EventuallyWithT(t, func(c *collect) {
		messages := ui.Messages()
		if assert.NotEmpty(c, messages) {
			assert.Equal(c, text, messages[len(messages)-1])
		}
	}, 30*time.Second, 5*time.Millisecond)
	calls := len(ui.Messages())
	require.LessOrEqual(t, calls, 2+int(time.Since(begin)/(500*time.Millisecond)), "one call for each change is too many")
}

func TestWatchEnds(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, dir+"/a.txt", "")
	m, ui := loadIn(t, lua.Options{WorkingDir: dir}, `
		local once
		once = crush.fs.watch("a.txt", function()
			once.remove()
			crush.sleep(0.01)
			crush.notify("changed once")
		end)
		crush.on("test.run", function(ev) ev.done = true end)`)
	write(t, dir+"/a.txt", "one")
	ui.WaitMessages(t, "changed once")
	write(t, dir+"/a.txt", "one two")
	time.Sleep(1200 * time.Millisecond)
	ui.WaitMessages(t, "changed once")
	m.Close()
}

func TestWatchFunctionThatFailsIsReported(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	_, ui := loadIn(t, lua.Options{WorkingDir: dir}, `crush.fs.watch("a.txt", function() error("oops") end)`)
	write(t, dir+"/a.txt", "one")
	ui.WaitMessages(t, "test: the function watching a.txt failed: test.lua:1: oops")
}
