package update

import (
	"archive/tar"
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

	"github.com/stretchr/testify/require"
)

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
