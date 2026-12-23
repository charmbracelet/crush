package sshaskpass

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestClassifyPrompt(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		prompt  string
		want    Kind
		keyInfo string
	}{
		{
			name:    "host password",
			prompt:  "deploy@example.com's password: ",
			want:    KindPassword,
			keyInfo: "deploy@example.com",
		},
		{
			name:    "host password preserves account casing",
			prompt:  "Deploy@Example.com's password: ",
			want:    KindPassword,
			keyInfo: "Deploy@Example.com",
		},
		{
			name:    "key passphrase",
			prompt:  "Enter passphrase for key '/home/user/.ssh/id_ed25519': ",
			want:    KindPassword,
			keyInfo: "/home/user/.ssh/id_ed25519",
		},
		{
			name:   "fido user presence",
			prompt: "Confirm user presence for key ECDSA-SK SHA256:abcdef",
			want:   KindTouch,
		},
		{
			name:   "touch the device",
			prompt: "Please touch the device. Confirm user presence for key ECDSA-SK SHA256:abcdef",
			want:   KindTouch,
		},
		{
			name:   "host key acceptance",
			prompt: "Are you sure you want to continue connecting (yes/no/[fingerprint])?",
			want:   KindConfirm,
		},
		{
			name:   "ssh-add key use",
			prompt: "Allow use of key /home/user/.ssh/id_ed25519?\nKey fingerprint: SHA256:abcdef",
			want:   KindConfirm,
		},
		{
			name:   "unknown prompt defaults to password",
			prompt: "Verification code: ",
			want:   KindPassword,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			kind, keyInfo := ClassifyPrompt(c.prompt)
			require.Equal(t, c.want, kind)
			require.Equal(t, c.keyInfo, keyInfo)
		})
	}
}

func TestParsePrompt(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		prompt  string
		kind    Kind
		keyInfo string
		title   string
		message string
	}{
		{
			name:    "host password",
			prompt:  "deploy@example.com's password: ",
			kind:    KindPassword,
			keyInfo: "deploy@example.com",
			title:   "SSH Password",
			message: "OpenSSH needs the password for deploy@example.com.",
		},
		{
			name:    "key passphrase",
			prompt:  "Enter passphrase for key '/home/user/.ssh/id_ed25519': ",
			kind:    KindPassword,
			keyInfo: "/home/user/.ssh/id_ed25519",
			title:   "SSH Passphrase",
			message: "Unlock the SSH key at /home/user/.ssh/id_ed25519.",
		},
		{
			name:    "security key pin",
			prompt:  "Enter PIN for key '/home/user/.ssh/id_ed25519_sk': ",
			kind:    KindPassword,
			keyInfo: "/home/user/.ssh/id_ed25519_sk",
			title:   "Security Key PIN",
			message: "Please enter the PIN for your security key:",
		},
		{
			name:    "host key acceptance",
			prompt:  "Are you sure you want to continue connecting (yes/no/[fingerprint])?",
			kind:    KindConfirm,
			title:   "New Host",
			message: "OpenSSH has not seen this host before. Trust its key?",
		},
		{
			name: "host key acceptance with host and fingerprint",
			prompt: "The authenticity of host 'beef (100.64.0.3)' can't be established.\n" +
				"ED25519 key fingerprint is SHA256:Kx3nZ0h1nqk8m3QYV9Z5Qk2b0dF7Yw3sXo4n0eJt6aE.\n" +
				"This key is not known by any other names.\n" +
				"Are you sure you want to continue connecting (yes/no/[fingerprint])? ",
			kind:    KindConfirm,
			keyInfo: "SHA256:Kx3nZ0h1nqk8m3QYV9Z5Qk2b0dF7Yw3sXo4n0eJt6aE",
			title:   "New Host",
			message: "OpenSSH has not seen beef (100.64.0.3) before. Trust its ED25519 key?",
		},
		{
			name: "host key acceptance as worded by OpenSSH 10",
			prompt: "The authenticity of host 'github.com (140.82.114.3)' can't be established.\n" +
				"ED25519 key fingerprint is: SHA256:+DiY3wvvV6TuJJhbpZisF/zLDA0zPMSvHdkr4UvCOqU\n" +
				"This key is not known by any other names.\n" +
				"Are you sure you want to continue connecting (yes/no/[fingerprint])? ",
			kind:    KindConfirm,
			keyInfo: "SHA256:+DiY3wvvV6TuJJhbpZisF/zLDA0zPMSvHdkr4UvCOqU",
			title:   "New Host",
			message: "OpenSSH has not seen github.com (140.82.114.3) before. Trust its ED25519 key?",
		},
		{
			name:    "ssh-add key use",
			prompt:  "Allow use of key /home/user/.ssh/id_ed25519?\nKey fingerprint: SHA256:abcdef",
			kind:    KindConfirm,
			keyInfo: "/home/user/.ssh/id_ed25519",
			title:   "Use SSH Key",
			message: "Something wants to use the SSH key at /home/user/.ssh/id_ed25519.",
		},
		{
			name:    "fido user presence",
			prompt:  "Confirm user presence for key ECDSA-SK SHA256:abcdef",
			kind:    KindTouch,
			title:   "Touch Your Security Key",
			message: "Tap your security key to continue.",
		},
		{
			name:    "unknown prompt falls back to the raw text",
			prompt:  "Verification code: ",
			kind:    KindPassword,
			title:   "SSH Password",
			message: "Verification code.",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			req := ParsePrompt(c.prompt)
			require.Equal(t, c.kind, req.Kind)
			require.Equal(t, c.keyInfo, req.KeyInfo)
			require.Equal(t, c.title, req.Title)
			require.Equal(t, c.message, req.Message)
			require.Equal(t, c.prompt, req.Prompt)
		})
	}
}

func TestKeyInfoLabel(t *testing.T) {
	t.Parallel()

	require.Equal(t, "Account", KeyInfoLabel("deploy@example.com's password: ", KindPassword))
	require.Equal(t, "Key", KeyInfoLabel("Enter passphrase for key '/k': ", KindPassword))
	require.Equal(t, "Key", KeyInfoLabel("Enter PIN for key '/k': ", KindPassword))
	require.Equal(t, "Key", KeyInfoLabel("Allow use of key /k?", KindConfirm))
	require.Equal(t, "Fingerprint", KeyInfoLabel("Are you sure you want to continue connecting (yes/no)?", KindConfirm))
}

func TestDescribeFillsInParsedCopy(t *testing.T) {
	t.Parallel()

	req := Describe(PromptRequest{Prompt: "git@example.com's password: "})
	require.Equal(t, KindPassword, req.Kind)
	require.Equal(t, "git@example.com", req.KeyInfo)
	require.Equal(t, "SSH Password", req.Title)
	require.Equal(t, "OpenSSH needs the password for git@example.com.", req.Message)

	// Pre-parsed copy is preserved untouched.
	filled := PromptRequest{
		Prompt:  "prompt",
		Kind:    KindPassword,
		KeyInfo: "key",
		Title:   "T",
		Message: "M",
	}
	require.Equal(t, filled, Describe(filled))
}

func TestWriteAskpassWrapper(t *testing.T) {
	t.Parallel()

	path, err := WriteAskpassWrapper(t.TempDir(), "/path/to/crush app")
	require.NoError(t, err)

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "#!/bin/sh\nexec '/path/to/crush app' __ssh-askpass \"$@\"\n", string(data))

	// Windows does not honor Unix mode bits on os.WriteFile.
	if runtime.GOOS != "windows" {
		st, err := os.Stat(path)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o755), st.Mode().Perm())
	}
}

func TestAskpassEnv(t *testing.T) {
	t.Parallel()
	defer DisableIntegration()

	ConfigureIntegration(IntegrationConfig{
		AskpassPath: "/tmp/x/ssh-askpass",
		SocketPath:  "/tmp/x/ssh.sock",
	})

	env := AskpassEnv()
	require.Contains(t, env, "SSH_ASKPASS=/tmp/x/ssh-askpass")
	require.Contains(t, env, "SSH_ASKPASS_REQUIRE=force")
	require.Contains(t, env, "CRUSH_SSH_SOCK=/tmp/x/ssh.sock")

	DisableIntegration()
	require.Nil(t, AskpassEnv())
	require.False(t, IntegrationEnabled())
}

func TestStartIntegrationAndSocketRoundTrip(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("askpass wrapper uses a POSIX sh script")
	}

	ctx := context.Background()

	cleanup, err := StartIntegration(ctx, os.Args[0])
	require.NoError(t, err)
	defer func() {
		cleanup()
		DisableIntegration()
	}()
	require.True(t, IntegrationEnabled())

	// The socket path is exported to spawned ssh processes.
	var socketPath string
	for _, kv := range AskpassEnv() {
		if v, ok := strings.CutPrefix(kv, "CRUSH_SSH_SOCK="); ok {
			socketPath = v
		}
	}
	require.NotEmpty(t, socketPath, "AskpassEnv exports the socket path")

	// Answer prompts from the scope's service, as the TUI would.
	prompts := NewPrompts()
	defer RegisterScope("ssh-test", prompts)()
	sub := prompts.Subscribe(ctx)
	answered := make(chan struct{})
	go func() {
		ev := <-sub
		require.Equal(t, "deploy@example.com's password: ", ev.Payload.Prompt)
		require.Equal(t, KindPassword, ev.Payload.Kind)
		require.Equal(t, "deploy@example.com", ev.Payload.KeyInfo)
		require.True(t, prompts.Respond(ev.Payload.ID, "socket-secret"))
		close(answered)
	}()

	// The askpass wrapper subcommand fetches the credential over the
	// socket, after classifying the prompt.
	kind, keyInfo := ClassifyPrompt("deploy@example.com's password: ")
	secret, err := AskCredentialOverSocket(ctx, socketPath, "ssh-test", PromptRequest{
		Prompt:  "deploy@example.com's password: ",
		KeyInfo: keyInfo,
		Kind:    kind,
	})
	require.NoError(t, err)
	require.Equal(t, "socket-secret", secret)
	<-answered

	// Cancellation round-trips as ErrCancelled.
	go func() {
		ev := <-sub
		require.True(t, prompts.Cancel(ev.Payload.ID))
	}()
	_, err = AskCredentialOverSocket(ctx, socketPath, "ssh-test", PromptRequest{
		Prompt: "prompt",
	})
	require.ErrorIs(t, err, ErrCancelled)

	cleanup()
	require.False(t, IntegrationEnabled(), "cleanup disables integration")
	require.NoFileExists(t, socketPath, "socket is removed on cleanup")
}

// TestPromptsSurviveTempCleaning guards against ssh prompts that no longer
// reach the user once something has cleaned the temp folder of a running
// Crush.
func TestPromptsSurviveTempCleaning(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("askpass wrapper uses a POSIX sh script")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	// Stands in for the Crush binary: it prints what the wrapper asks of it.
	executable := filepath.Join(t.TempDir(), "crush")
	require.NoError(t, os.WriteFile(executable, []byte("#!/bin/sh\necho \"$@\"\n"), 0o755))
	cleanup, err := StartIntegration(ctx, executable)
	require.NoError(t, err)
	defer cleanup()

	const scope = "temp-cleaning-test"
	prompts := NewPrompts()
	defer RegisterScope(scope, prompts)()
	sub := prompts.Subscribe(ctx)
	go func() {
		for ev := range sub {
			prompts.Respond(ev.Payload.ID, "secret")
		}
	}()
	// connect does what a new ssh command does: it runs the wrapper it is
	// given, which asks for the password over the socket.
	connect := func() (wrapper, socket string) {
		t.Helper()
		for _, kv := range AskpassEnv() {
			if v, ok := strings.CutPrefix(kv, "SSH_ASKPASS="); ok {
				wrapper = v
			}
			if v, ok := strings.CutPrefix(kv, "CRUSH_SSH_SOCK="); ok {
				socket = v
			}
		}
		out, err := exec.CommandContext(ctx, wrapper, "password: ").CombinedOutput()
		require.NoError(t, err)
		require.Equal(t, "__ssh-askpass password: \n", string(out))
		secret, err := AskCredentialOverSocket(ctx, socket, scope, PromptRequest{Prompt: "password: "})
		require.NoError(t, err)
		require.Equal(t, "secret", secret)
		return wrapper, socket
	}

	wrapper, socket := connect()
	require.NoError(t, os.RemoveAll(filepath.Dir(wrapper)))
	require.NoError(t, os.RemoveAll(filepath.Dir(socket)))
	connect()

	// systemd-tmpfiles only takes the script once it is old: it leaves
	// sockets that are in use and files that are locked.
	require.NoError(t, os.Remove(wrapper))
	connect()

	cleanup()
	require.NoDirExists(t, filepath.Dir(wrapper))
	require.NoDirExists(t, filepath.Dir(socket))
}

// fakeAskpassShim installs a fake askpass program that echoes a fixed
// answer, proving the SSH_ASKPASS env injected into shells points at an
// executable the ssh client can run.
func fakeAskpassShim(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake askpass shim only runs on POSIX shells")
	}
	path := filepath.Join(t.TempDir(), "ssh-askpass")
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\necho secret\n"), 0o755))
	return path
}

func TestAskpassEnvFromConfiguredIntegration(t *testing.T) {
	t.Parallel()
	defer DisableIntegration()

	askpass := fakeAskpassShim(t)
	ConfigureIntegration(IntegrationConfig{
		AskpassPath: askpass,
		SocketPath:  "/tmp/x/ssh.sock",
	})
	require.Contains(t, AskpassEnv(), "SSH_ASKPASS="+askpass)
}
