package clientserverrace_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// testBinDir is the single temp bin dir for the whole package run. It
// is set by TestMain before any test runs and removed afterwards.
var testBinDir string

// buildCount counts real "go build" attempts. It is incremented inside
// the real build closure passed to runBuildOnce (never by stub builds
// in tests), so it proves at runtime that the memoized build ran once.
var buildCount atomic.Int32

// TestMain creates the one temp bin dir for the package run and
// removes it after m.Run(). No *testing.T is available here, so on
// failure it prints to os.Stderr and exits 1.
func TestMain(m *testing.M) {
	binDir, err := os.MkdirTemp("", "crush-race-bin-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "mkdtemp bin: %v\n", err)
		os.Exit(1)
	}
	testBinDir = binDir
	code := m.Run()
	_ = os.RemoveAll(binDir)
	os.Exit(code)
}

// repoRoot walks up from the working directory to the go.mod. It takes
// no *testing.T, so the memoized build closure can call it.
func repoRoot() (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("getwd: %w", err)
	}
	dir := cwd
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("could not find go.mod walking up from %s", cwd)
		}
		dir = parent
	}
}

// buildCrushBinary runs the build with CGO_ENABLED=0 and returns an
// error instead of failing a test. It creates no temp dir and
// registers no cleanup: TestMain owns the bin dir and removes it once
// the package run finishes.
func buildCrushBinary(ctx context.Context, repoRoot, binPath string) error {
	// The build is capped at a fixed five minutes, never at a test's
	// deadline. The build runs behind sync.Once, so a deadline taken
	// from the first caller would silently govern every later caller
	// for the whole package run (first-caller-wins); a fixed cap is
	// deterministic and bounded. Callers pass context.Background().
	_ = ctx // The fixed Background deadline below governs, not any caller's.
	buildCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	cmd := exec.CommandContext(buildCtx, "go", "build", "-o", binPath, ".")
	cmd.Dir = repoRoot
	// Match the project's standard build flags. CGO_ENABLED=0 keeps
	// the binary statically linked and avoids surprising the test on
	// hosts without a C toolchain.
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("go build crush: %w\n%s", err, out)
	}
	return nil
}

// runBuildOnce memoizes build: the returned func runs it at most once
// and replays its (path, error) result to every caller. Errors are
// memoized too, so a sandbox whose toolchain cannot build pays for
// the attempt once and every test then skips quickly.
func runBuildOnce(build func() (string, error)) func() (string, error) {
	var once sync.Once
	var path string
	var err error
	return func() (string, error) {
		once.Do(func() { path, err = build() })
		return path, err
	}
}

// cachedCrushBinary builds the crush binary at most once per package
// run, into TestMain's bin dir, and replays the result to every
// caller of crushBinary.
var cachedCrushBinary = runBuildOnce(func() (string, error) {
	if testBinDir == "" {
		return "", errors.New("crush binary unavailable: TestMain did not set the bin dir")
	}
	root, err := repoRoot()
	if err != nil {
		return "", err
	}
	binPath := filepath.Join(testBinDir, "crush")
	buildCount.Add(1)
	if err := buildCrushBinary(context.Background(), root, binPath); err != nil {
		return "", err
	}
	return binPath, nil
})

// TestRunBuildOnceMemoizes proves runBuildOnce invokes its builder
// exactly once across two calls and replays the identical path and
// the identical error value. It uses a counting stub build func and
// never invokes the real go build.
func TestRunBuildOnceMemoizes(t *testing.T) {
	var calls atomic.Int32
	cached := runBuildOnce(func() (string, error) {
		n := calls.Add(1)
		return fmt.Sprintf("/fake/crush-%d", n), fmt.Errorf("stub build failed %d", n)
	})

	path1, err1 := cached()
	path2, err2 := cached()

	require.Equal(t, "/fake/crush-1", path1)
	require.Equal(t, path1, path2)
	require.Error(t, err1)
	require.Error(t, err2)
	require.True(t, err1 == err2,
		"memoized error must be the identical value: %v vs %v", err1, err2)
	require.Equal(t, int32(1), calls.Load(), "stub build must run exactly once")
}
