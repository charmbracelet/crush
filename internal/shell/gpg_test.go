package shell

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"

	"github.com/charmbracelet/crush/internal/credprompt"
	"github.com/charmbracelet/crush/internal/pinentry"
	"github.com/stretchr/testify/require"
)

// fakeGPGShim installs the pinentry package's fake gpg as "gpg" on the
// PATH of a shell and returns its path.
func fakeGPGShim(t *testing.T) (path string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake gpg shim only runs on POSIX shells")
	}
	data, err := os.ReadFile(filepath.Join("..", "pinentry", "testdata", "fakegpg.sh"))
	require.NoError(t, err)
	path = filepath.Join(t.TempDir(), "gpg")
	require.NoError(t, os.WriteFile(path, data, 0o755))
	return path
}

// configureIntegration enables the integrated pinentry against the fake
// gpg shim, and registers cleanup.
func configureIntegration(t *testing.T, gpgPath string) {
	t.Helper()
	t.Cleanup(pinentry.DisableIntegration)
	pinentry.ConfigureIntegration(pinentry.IntegrationConfig{GPGPath: gpgPath})
}

// answerPrompts registers a prompt service for a new scope that answers
// every prompt with secret, and returns a context whose commands are
// tagged with the scope and a flag reporting whether anything prompted.
func answerPrompts(t *testing.T, secret string) (context.Context, *atomic.Bool) {
	t.Helper()
	scope := t.Name()
	svc := pinentry.NewPrompts()
	t.Cleanup(pinentry.RegisterScope(scope, svc))
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := svc.Subscribe(ctx)
	var prompted atomic.Bool
	go func() {
		for ev := range ch {
			prompted.Store(true)
			svc.Respond(ev.Payload.ID, secret)
		}
	}()
	return WithEnv(context.Background(), credprompt.ScopeEnv+"="+scope), &prompted
}

func TestGpgHandlerInterceptsCredentialOperations(t *testing.T) {
	gpgPath := fakeGPGShim(t)
	configureIntegration(t, gpgPath)
	ctx, prompted := answerPrompts(t, "secret")

	sh := NewShell(&Options{
		WorkingDir: t.TempDir(),
		Env:        append(os.Environ(), "FAKE_GPG_MODE=locked"),
	})
	// The pipeline gives gpg a closed stdin instead of the test's
	// terminal, and --detach-sign marks a credential-relevant operation.
	stdout, stderr, err := sh.Exec(ctx, "echo data | gpg --detach-sign")
	require.NoError(t, err, "stdout: %s stderr: %s", stdout, stderr)
	require.True(t, prompted.Load(), "the command's scope collected the credential")
}

func TestGpgHandlerPassthroughWhenDisabled(t *testing.T) {
	gpgPath := fakeGPGShim(t)
	// Integration disabled: the command runs the plain fake gpg, with no
	// loopback flags or prompt involved.
	t.Setenv("PATH", filepath.Dir(gpgPath)+string(os.PathListSeparator)+os.Getenv("PATH"))

	sh := NewShell(&Options{
		WorkingDir: t.TempDir(),
		Env:        append(os.Environ(), "FAKE_GPG_MODE=locked"),
	})
	stdout, _, err := sh.Exec(context.Background(), "echo data | gpg --detach-sign")
	require.NoError(t, err)
	require.Equal(t, "plain\ndata\n", stdout)
}

func TestGpgHandlerFallsBackOnUnsupportedLoopback(t *testing.T) {
	gpgPath := fakeGPGShim(t)
	configureIntegration(t, gpgPath)

	sh := NewShell(&Options{
		WorkingDir: t.TempDir(),
		Env:        append(os.Environ(), "FAKE_GPG_MODE=unsupported"),
	})
	// Unsupported loopback: the runner reverts to plain gpg, which still
	// gets the piped input the probe consumed.
	stdout, _, err := sh.Exec(context.Background(), "echo data | gpg --detach-sign")
	require.NoError(t, err)
	require.Equal(t, "plain\ndata\n", stdout)
}

func TestGpgHandlerKeepsOperandsAndBlockList(t *testing.T) {
	gpgPath := fakeGPGShim(t)
	configureIntegration(t, gpgPath)
	ctx, _ := answerPrompts(t, "secret")

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "f.txt"), []byte("data"), 0o644))
	sh := NewShell(&Options{
		WorkingDir: dir,
		Env:        append(os.Environ(), "FAKE_GPG_MODE=locked"),
	})
	// A file operand must not swallow the loopback flags.
	_, stderr, err := sh.Exec(ctx, "gpg --clearsign f.txt")
	require.NoError(t, err, "stderr: %s", stderr)

	// Deny rules still apply to the gpg commands the runner drives.
	blocked := NewShell(&Options{
		WorkingDir: dir,
		Env:        append(os.Environ(), "FAKE_GPG_MODE=locked"),
		BlockFuncs: []BlockFunc{CommandsBlocker([]string{"gpg"})},
	})
	_, _, err = blocked.Exec(ctx, "gpg --clearsign f.txt")
	require.Error(t, err)
}

func TestGpgHandlerLeavesNonCredentialGpgAlone(t *testing.T) {
	gpgPath := fakeGPGShim(t)
	configureIntegration(t, gpgPath)
	ctx, prompted := answerPrompts(t, "secret")

	t.Setenv("PATH", filepath.Dir(gpgPath))
	sh := NewShell(&Options{
		WorkingDir: t.TempDir(),
		Env:        append(os.Environ(), "FAKE_GPG_MODE=cached"),
	})
	// --list-keys is not a credential operation: runs the plain binary.
	_, _, err := sh.Exec(ctx, "gpg --list-keys")
	require.NoError(t, err)
	require.False(t, prompted.Load(), "non-credential gpg must not prompt")
}
