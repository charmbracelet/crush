package clientserverrace_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// crushBinary builds crush, skipping where the binary tests cannot run.
// The binary is built at most once per package run (see
// cachedCrushBinary in main_test.go); a failed build skips rather than
// fails, since CI already compiles the tree before running tests.
func crushBinary(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping binary test in -short mode")
	}
	if runtime.GOOS == "windows" {
		t.Skip("skipping: needs unix sockets and signals")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("skipping: 'go' not available on PATH")
	}
	bin, err := cachedCrushBinary()
	if err != nil {
		t.Skipf("skipping: crush binary unavailable: %v", err)
	}
	t.Logf("crush binary build count: %d", buildCount.Load())
	return bin
}

// shortTempDir creates a temp directory under /tmp when it is writable so
// unix socket paths stay under darwin's 104-byte sun_path limit, and falls
// back to os.TempDir() where /tmp is unavailable (for example, Termux).
func shortTempDir(t *testing.T, pattern string) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", pattern)
	if err != nil {
		dir, err = os.MkdirTemp("", pattern)
		require.NoError(t, err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// sandbox keeps crush processes away from the user's real state, provider
// credentials and default socket.
type sandbox struct {
	bin, dir, project, socket, host string
	env                             []string
}

func newSandbox(t *testing.T, bin string, env ...string) *sandbox {
	t.Helper()
	// A /tmp path keeps the socket under darwin's 104-byte sun_path limit.
	dir := shortTempDir(t, "crush-test-")

	sb := &sandbox{
		bin:     bin,
		dir:     dir,
		project: filepath.Join(dir, "project"),
		socket:  filepath.Join(dir, "crush.sock"),
	}
	sb.host = "unix://" + sb.socket
	require.NoError(t, os.MkdirAll(sb.project, 0o700))
	sb.env = []string{"CRUSH_DISABLE_METRICS=1", "CRUSH_DISABLE_PROVIDER_AUTO_UPDATE=1"}
	for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME"} {
		d := filepath.Join(dir, strings.ToLower(name))
		require.NoError(t, os.MkdirAll(d, 0o700))
		sb.env = append(sb.env, name+"="+d)
	}
	for _, name := range []string{"PATH", "TMPDIR", "USER"} {
		if v, ok := os.LookupEnv(name); ok {
			sb.env = append(sb.env, name+"="+v)
		}
	}
	sb.env = append(sb.env, env...)
	return sb
}

// proc is a crush process started by [sandbox.start].
type proc struct {
	cmd  *exec.Cmd
	done chan struct{}
	err  error // Set once done is closed.
}

// start runs crush with args, logging to name.log. The test's context kills
// the process when the test ends, and a cleanup reaps it.
func (sb *sandbox) start(t *testing.T, name string, args ...string) *proc {
	t.Helper()
	log, err := os.Create(filepath.Join(sb.dir, name+".log"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = log.Close() })

	cmd := exec.CommandContext(t.Context(), sb.bin, args...)
	cmd.Env = sb.env
	cmd.Stdout = log
	cmd.Stderr = log
	require.NoError(t, cmd.Start())
	p := &proc{cmd: cmd, done: make(chan struct{})}
	go func() {
		p.err = cmd.Wait()
		close(p.done)
	}()
	t.Cleanup(func() { <-p.done })
	return p
}

// output returns what the named process has logged so far.
func (sb *sandbox) output(name string) string {
	out, _ := os.ReadFile(filepath.Join(sb.dir, name+".log"))
	return string(out)
}
