package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/lock"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	// Keep the update lock and downloads out of the user's cache.
	dir, err := os.MkdirTemp("", "crush-update-test-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	cacheDir = func() string { return dir }
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func TestArchiveName(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ goos, goarch, want string }{
		{"linux", "amd64", "crush_1.2.3_Linux_x86_64.tar.gz"},
		{"linux", "arm", "crush_1.2.3_Linux_armv7.tar.gz"},
		{"darwin", "arm64", "crush_1.2.3_Darwin_arm64.tar.gz"},
		{"freebsd", "386", "crush_1.2.3_Freebsd_i386.tar.gz"},
		{"windows", "amd64", "crush_1.2.3_Windows_x86_64.zip"},
	} {
		require.Equal(t, tc.want, archiveName("1.2.3", tc.goos, tc.goarch))
	}
}

func TestNewer(t *testing.T) {
	t.Parallel()

	require.True(t, Newer("0.106.0", "0.105.0"))
	require.True(t, Newer("v1.0.0", "0.999.9"))
	require.True(t, Newer("0.105.10", "0.105.9"))
	require.False(t, Newer("0.105.0", "0.105.0"))
	require.False(t, Newer("0.104.0", "0.105.0"))
}

func TestLastLine(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "log")
	require.NoError(t, os.WriteFile(path, []byte("first\n\x1b[1mDownloading\x1b[0m 10%\r Downloading 90%\n\n"), 0o600))
	require.Equal(t, "Downloading 90%", lastLine(path))
}

// release serves a release of version whose archive holds a crush that
// prints that version, the way a real build answers --version.
func release(t *testing.T, version string, corrupt bool) {
	t.Helper()
	name := archiveName(version, runtime.GOOS, runtime.GOARCH)
	script := fmt.Sprintf("#!/bin/sh\necho crush version v%s\n", version)

	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gz)
	dir := strings.TrimSuffix(name, ".tar.gz")
	require.NoError(t, tw.WriteHeader(&tar.Header{Name: dir + "/README.md", Mode: 0o644, Size: 2, Typeflag: tar.TypeReg}))
	_, _ = tw.Write([]byte("hi"))
	require.NoError(t, tw.WriteHeader(&tar.Header{Name: dir + "/crush", Mode: 0o755, Size: int64(len(script)), Typeflag: tar.TypeReg}))
	_, _ = tw.Write([]byte(script))
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())

	sum := sha256.Sum256(archive.Bytes())
	if corrupt {
		sum[0]++
	}
	sums := fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum[:]), name)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v" + version + "/checksums.txt":
			_, _ = w.Write([]byte(sums))
		case "/v" + version + "/" + name:
			w.Header().Set("Content-Length", fmt.Sprint(archive.Len()))
			_, _ = w.Write(archive.Bytes())
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	old := downloadURL
	downloadURL = srv.URL
	t.Cleanup(func() { downloadURL = old })
}

// oldCrush writes a crush that reports version 0.0.1 into dir.
func oldCrush(t *testing.T, dir string) string {
	t.Helper()
	exe := filepath.Join(dir, "crush")
	require.NoError(t, os.WriteFile(exe, []byte("#!/bin/sh\necho crush version v0.0.1\n"), 0o755))
	return exe
}

func TestApplyReplacesTheBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake crush is a shell script")
	}
	release(t, "1.2.3", false)
	exe := oldCrush(t, t.TempDir())

	var mu sync.Mutex
	var progress []Progress
	err := Apply(t.Context(), Method{Name: "GitHub", Executable: exe}, "v1.2.3", ApplyOptions{
		Progress: func(p Progress) {
			mu.Lock()
			defer mu.Unlock()
			progress = append(progress, p)
		},
	})
	require.NoError(t, err)

	got, err := InstalledVersion(t.Context(), exe)
	require.NoError(t, err)
	require.Equal(t, "1.2.3", got)

	require.Equal(t, 1.0, progress[len(progress)-2].Fraction, "the download reaches 100%%")
	require.Equal(t, "Installing", progress[len(progress)-1].Status)
	entries, err := os.ReadDir(filepath.Dir(exe))
	require.NoError(t, err)
	require.Len(t, entries, 1, "no temporary files are left behind")
}

func TestApplyClearsWhatAnUnfinishedUpdateLeft(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake crush is a shell script")
	}
	release(t, "1.2.3", false)
	dir := t.TempDir()
	exe := oldCrush(t, dir)

	// Crush quit halfway through earlier updates: once while it
	// downloaded, and once before it moved the new binary into place.
	downloads := filepath.Join(cacheDir(), "update")
	require.NoError(t, os.MkdirAll(downloads, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(downloads, "crush_1.2.2.tar.gz"), []byte("partial"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".crush-update-123"), []byte("partial"), 0o755))

	require.NoError(t, Apply(t.Context(), Method{Name: "GitHub", Executable: exe}, "1.2.3", ApplyOptions{}))
	got, err := InstalledVersion(t.Context(), exe)
	require.NoError(t, err)
	require.Equal(t, "1.2.3", got)
	require.NoDirExists(t, downloads, "the downloads are cleared")
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1, "only the new crush is left")
	require.Equal(t, "crush", entries[0].Name())
}

func TestApplyRejectsACorruptDownload(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake crush is a shell script")
	}
	release(t, "1.2.3", true)
	exe := oldCrush(t, t.TempDir())

	err := Apply(t.Context(), Method{Name: "GitHub", Executable: exe}, "1.2.3", ApplyOptions{})
	require.ErrorContains(t, err, "checksum does not match")

	got, err := InstalledVersion(t.Context(), exe)
	require.NoError(t, err)
	require.Equal(t, "0.0.1", got, "the old binary is left alone")
}

// TestApplyWithSudo replaces a binary that needs root through a sudo that
// records how it was called and runs the command as the current user.
func TestApplyWithSudo(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("there is no sudo on Windows")
	}
	release(t, "1.2.3", false)
	exe := oldCrush(t, t.TempDir())

	bin := t.TempDir()
	calls := filepath.Join(bin, "calls")
	sudo := fmt.Sprintf("#!/bin/sh\necho \"$*\" >> %q\n[ \"$1\" = -n ] && shift\nexec \"$@\"\n", calls)
	require.NoError(t, os.WriteFile(filepath.Join(bin, "sudo"), []byte(sudo), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	err := Apply(t.Context(), Method{Name: "GitHub", Executable: exe, Root: true}, "1.2.3", ApplyOptions{})
	require.NoError(t, err)

	got, err := InstalledVersion(t.Context(), exe)
	require.NoError(t, err)
	require.Equal(t, "1.2.3", got)

	recorded, err := os.ReadFile(calls)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(string(recorded), "-n sh -c install"), "sudo must not ask for a password outside a terminal: %s", recorded)
	require.True(t, SudoReady(t.Context()))
}

func TestApplyRunsTheSteps(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the steps are shell commands")
	}
	t.Parallel()

	dir := t.TempDir()
	m := Method{Name: "test", Env: []string{"GREETING=hi"}, Steps: [][]string{
		{"sh", "-c", `echo "$GREETING" > "$0/first"`, dir},
		{"sh", "-c", `echo second > "$0/second"`, dir},
	}}
	require.NoError(t, Apply(t.Context(), m, "1.2.3", ApplyOptions{}))
	first, _ := os.ReadFile(filepath.Join(dir, "first"))
	require.Equal(t, "hi\n", string(first), "the method's environment reaches the steps")
	require.FileExists(t, filepath.Join(dir, "second"))

	m = Method{Name: "test", Steps: [][]string{{"sh", "-c", "echo working; echo 'Error: no such formula' >&2; exit 3"}}}
	require.ErrorContains(t, Apply(t.Context(), m, "1.2.3", ApplyOptions{}), "Error: no such formula")
}

func TestApplyRefusesManualMethods(t *testing.T) {
	t.Parallel()

	err := Apply(t.Context(), Method{Manual: "Update it with Nix."}, "1.2.3", ApplyOptions{})
	require.EqualError(t, err, "Update it with Nix.")
}

func TestVerify(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake crush is a shell script")
	}
	t.Parallel()

	exe := oldCrush(t, t.TempDir())
	require.NoError(t, Verify(t.Context(), Method{Name: "GitHub", Executable: exe}, "0.0.1"))
	require.NoError(t, Verify(t.Context(), Method{Name: "GitHub", Executable: exe}, "v0.0.0"), "a newer install is fine")
	require.EqualError(t,
		Verify(t.Context(), Method{Name: "GitHub", Executable: exe}, "1.2.3"),
		"the update finished, but Crush is still v0.0.1",
	)
	require.NoError(t,
		Verify(t.Context(), Method{Name: "GitHub", Executable: filepath.Join(t.TempDir(), "missing")}, "1.2.3"),
		"a Crush that cannot tell its version is not a failure",
	)
}

func TestApplyUsesTheGivenTerminal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the steps are shell commands")
	}
	t.Parallel()

	var out bytes.Buffer
	m := Method{Name: "test", Steps: [][]string{{"sh", "-c", "read answer; echo \"got $answer\""}}}
	err := Apply(t.Context(), m, "1.2.3", ApplyOptions{
		Terminal: true,
		Stdin:    strings.NewReader("yes\n"),
		Stdout:   &out,
		Stderr:   &out,
	})
	require.NoError(t, err)
	require.Equal(t, "got yes\n", out.String())
}

func TestApplyWaitsForAnotherUpdate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the steps are shell commands")
	}
	// Not parallel: it holds the lock every update takes.
	lockPath := filepath.Join(cacheDir(), "update.lock")

	work := t.TempDir()
	exe := oldCrush(t, work)
	installed := filepath.Join(work, "installed")
	m := Method{Name: "test", Executable: exe, Steps: [][]string{{"sh", "-c", `touch "$0"`, installed}}}

	// apply starts an update while another Crush holds the lock, and
	// returns once it waits for it.
	apply := func() <-chan error {
		t.Helper()
		waiting := make(chan struct{})
		var once sync.Once
		done := make(chan error, 1)
		go func() {
			done <- Apply(t.Context(), m, "1.2.3", ApplyOptions{Progress: func(p Progress) {
				if p.Status == "Waiting for another Crush to finish updating" {
					once.Do(func() { close(waiting) })
				}
			}})
		}()
		select {
		case <-waiting:
		case err := <-done:
			t.Fatalf("the update did not wait for the other one: %v", err)
		case <-time.After(10 * time.Second):
			t.Fatal("the update never said it was waiting")
		}
		return done
	}

	// Another Crush is updating: this one waits, then installs.
	release, err := lock.File(t.Context(), lockPath)
	require.NoError(t, err)
	done := apply()
	require.NoFileExists(t, installed)
	release()
	require.NoError(t, <-done)
	require.FileExists(t, installed)

	// The other Crush installed the version while this one waited, so
	// there is nothing left to do.
	require.NoError(t, os.Remove(installed))
	release, err = lock.File(t.Context(), lockPath)
	require.NoError(t, err)
	done = apply()
	require.NoError(t, os.WriteFile(exe, []byte("#!/bin/sh\necho crush version v1.2.3\n"), 0o755))
	release()
	require.NoError(t, <-done)
	require.NoFileExists(t, installed)
}

func TestApplyStopsWaitingForAStuckLock(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the steps are shell commands")
	}
	// Not parallel: it holds the lock every update takes, and shortens the
	// wait for it.
	old := lockWait
	lockWait = 100 * time.Millisecond
	t.Cleanup(func() { lockWait = old })
	release, err := lock.File(t.Context(), filepath.Join(cacheDir(), "update.lock"))
	require.NoError(t, err)
	defer release()

	dir := t.TempDir()
	installed := filepath.Join(dir, "installed")
	m := Method{Name: "test", Executable: oldCrush(t, dir), Steps: [][]string{{"sh", "-c", `touch "$0"`, installed}}}
	require.NoError(t, Apply(t.Context(), m, "1.2.3", ApplyOptions{}))
	require.FileExists(t, installed, "the update goes ahead without the lock")
}

// TestReplaceRunning verifies the way Windows replaces Crush: the running
// executable moves aside, and an update still works while the executable
// an earlier update moved aside runs, which keeps it from being removed.
func TestReplaceRunning(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	exe := filepath.Join(dir, "crush.exe")
	require.NoError(t, os.WriteFile(exe, []byte("v1"), 0o755))
	// aside returns what updates moved aside.
	aside := func() []string {
		t.Helper()
		matches, err := filepath.Glob(filepath.Join(dir, "crush.exe.old-*"))
		require.NoError(t, err)
		return matches
	}
	update := func(version string) {
		t.Helper()
		bin := filepath.Join(dir, ".crush-update-"+version)
		require.NoError(t, os.WriteFile(bin, []byte(version), 0o755))
		require.NoError(t, replaceRunning(bin, exe))
		got, err := os.ReadFile(exe)
		require.NoError(t, err)
		require.Equal(t, version, string(got))
		require.NoFileExists(t, bin)
	}

	update("v2")
	moved := aside()
	require.Len(t, moved, 1)
	got, err := os.ReadFile(moved[0])
	require.NoError(t, err)
	require.Equal(t, "v1", string(got), "the old executable moved aside")

	// The Crush that restarted into v2 still runs v1 from where it moved,
	// so it cannot be removed. A directory that is not empty stands in.
	require.NoError(t, os.Remove(moved[0]))
	require.NoError(t, os.MkdirAll(filepath.Join(moved[0], "running"), 0o755))
	update("v3")
	require.Len(t, aside(), 2, "v1 still runs, and v2 moved aside next to it")

	// Once nothing runs them, the next update clears them.
	require.NoError(t, os.RemoveAll(moved[0]))
	update("v4")
	require.Len(t, aside(), 1, "only v3, which v4 moved aside, is left")
}

// TestExtract verifies that the binary comes out of both kinds of release
// archive, from inside the folder they wrap it in, and that an archive
// without it leaves nothing behind.
func TestExtract(t *testing.T) {
	t.Parallel()

	type file struct{ name, body string }
	zipped := func(t *testing.T, files ...file) string {
		t.Helper()
		var b bytes.Buffer
		zw := zip.NewWriter(&b)
		for _, f := range files {
			w, err := zw.Create(f.name)
			require.NoError(t, err)
			_, err = w.Write([]byte(f.body))
			require.NoError(t, err)
		}
		require.NoError(t, zw.Close())
		path := filepath.Join(t.TempDir(), "release.zip")
		require.NoError(t, os.WriteFile(path, b.Bytes(), 0o644))
		return path
	}
	tarred := func(t *testing.T, files ...file) string {
		t.Helper()
		var b bytes.Buffer
		gz := gzip.NewWriter(&b)
		tw := tar.NewWriter(gz)
		for _, f := range files {
			require.NoError(t, tw.WriteHeader(&tar.Header{Name: f.name, Mode: 0o755, Size: int64(len(f.body)), Typeflag: tar.TypeReg}))
			_, err := tw.Write([]byte(f.body))
			require.NoError(t, err)
		}
		require.NoError(t, tw.Close())
		require.NoError(t, gz.Close())
		path := filepath.Join(t.TempDir(), "release.tar.gz")
		require.NoError(t, os.WriteFile(path, b.Bytes(), 0o644))
		return path
	}

	for _, tc := range []struct {
		name    string
		archive func(t *testing.T) string
		isZip   bool
		want    string
	}{
		{
			name: "a zip, as Windows releases come",
			archive: func(t *testing.T) string {
				return zipped(t, file{"crush_1.2.3_Windows_x86_64/README.md", "hi"}, file{"crush_1.2.3_Windows_x86_64/crush.exe", "new crush"})
			},
			isZip: true,
			want:  "new crush",
		},
		{
			name: "a tarball",
			archive: func(t *testing.T) string {
				return tarred(t, file{"crush_1.2.3_Linux_x86_64/README.md", "hi"}, file{"crush_1.2.3_Linux_x86_64/crush", "new crush"})
			},
			want: "new crush",
		},
		{
			name: "a zip without the binary",
			archive: func(t *testing.T) string {
				return zipped(t, file{"crush_1.2.3_Windows_x86_64/README.md", "hi"}, file{"crush_1.2.3_Windows_x86_64/crush.exe/", ""})
			},
			isZip: true,
		},
		{
			name: "a tarball without the binary",
			archive: func(t *testing.T) string {
				return tarred(t, file{"crush_1.2.3_Linux_x86_64/README.md", "hi"})
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			bin, err := extract(tc.archive(t), tc.isZip, dir)
			if tc.want == "" {
				require.EqualError(t, err, "the release archive has no crush binary")
				entries, err := os.ReadDir(dir)
				require.NoError(t, err)
				require.Empty(t, entries, "nothing is left behind")
				return
			}
			require.NoError(t, err)
			require.Equal(t, dir, filepath.Dir(bin))
			got, err := os.ReadFile(bin)
			require.NoError(t, err)
			require.Equal(t, tc.want, string(got))
			if runtime.GOOS != "windows" {
				info, err := os.Stat(bin)
				require.NoError(t, err)
				require.Equal(t, os.FileMode(0o755), info.Mode().Perm())
			}
		})
	}
}
