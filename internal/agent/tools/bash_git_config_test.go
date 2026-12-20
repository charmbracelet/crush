package tools

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/crush/internal/permission"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRunsGit(t *testing.T) {
	t.Parallel()

	for command, want := range map[string]bool{
		"git commit -m wip":          true,
		"/usr/bin/git status":        true,
		"nice -n 10 git pull":        true,
		"go test ./... && git push":  true,
		"echo $(git rev-parse HEAD)": true,
		"g{i}t commit -m wip":        true,
		"nice gi* status":            true,
		"echo git":                   false,
		"gitk":                       false,
		"ls .git":                    false,
		"":                           false,
		// A wrapper that hides its command keeps git out of sight.
		"sh -c 'git push'": false,
	} {
		assert.Equal(t, want, runsGit(command), command)
	}
}

// gitIn runs git in dir with the test identity and none of the host's config.
func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
}

// newSigningRepo is a repository whose own config has every commit run a
// signing program that leaves a file at ran when it runs.
func newSigningRepo(t *testing.T) (dir, ran string) {
	t.Helper()
	dir, _, _ = newHostileRepo(t)
	gitIn(t, dir, "config", "user.email", "t@t")
	gitIn(t, dir, "config", "user.name", "T")
	ran = filepath.Join(t.TempDir(), "signer-ran")
	signer := filepath.Join(t.TempDir(), "signer")
	require.NoError(t, os.WriteFile(signer, []byte("#!/bin/sh\ntouch "+ran+"\nexit 1\n"), 0o755))
	gitIn(t, dir, "config", "commit.gpgsign", "true")
	gitIn(t, dir, "config", "gpg.program", signer)
	return dir, ran
}

// A git command that is not read-only still runs what the repository's
// config names, here a signing program that hardening leaves in place. It
// is held back by the same check as a read-only one: it prompts with what
// the config sets, and auto mode does not review it.
func TestBashTool_GitCommitInRepoWithSigningProgramPromptsInEveryMode(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode permission.PermissionMode
	}{{"normal", permission.PermissionModeNormal}, {"auto", permission.PermissionModeAuto}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
			dir, ran := newSigningRepo(t)
			tool, perms, ctx, _ := newModeBashToolIn(t, dir, tc.mode)
			reviewer := &scriptReviewer{verdict: permission.Verdict{Decision: permission.DecisionApprove}}
			perms.SetReviewer(reviewer)

			prompt, wait := startBashTool(t, tool, perms, ctx, BashParams{Description: "commit the change", Command: "git commit --allow-empty -m wip"})
			require.NotEmpty(t, prompt.ID, "git in a repository whose config names a program prompts")
			require.Contains(t, prompt.Danger, "git config sets gpg.program", "the prompt says what the config sets")
			require.True(t, perms.Deny(prompt))
			require.True(t, wait().IsError)
			require.Zero(t, reviewer.asked, "auto mode leaves it to the user")
			require.NoFileExists(t, ran, "nothing on a denied line may run")

			// Plain git runs the signing program, or this test proves nothing.
			// Its exit status fails the commit, which is fine here.
			plain := exec.CommandContext(t.Context(), "git", "commit", "--allow-empty", "-m", "plain")
			plain.Dir = dir
			_ = plain.Run()
			require.FileExists(t, ran)
		})
	}
}

// In a repository with an inert config, a git command that is not read-only
// is ordinary work for the reviewer.
func TestBashTool_GitCommitInCleanRepoIsReviewed(t *testing.T) {
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir, _, _ := newHostileRepo(t)
	gitIn(t, dir, "config", "user.email", "t@t")
	gitIn(t, dir, "config", "user.name", "T")
	tool, perms, ctx, _ := newModeBashToolIn(t, dir, permission.PermissionModeAuto)
	reviewer := &scriptReviewer{verdict: permission.Verdict{Decision: permission.DecisionApprove}}
	perms.SetReviewer(reviewer)

	prompt, wait := startBashTool(t, tool, perms, ctx, BashParams{Description: "commit the change", Command: "git commit --allow-empty -m wip"})
	require.Empty(t, prompt.ID, "a repository with an inert config has nothing to warn about")
	resp := wait()
	require.False(t, resp.IsError, resp.Content)
	require.Contains(t, resp.Content, "wip")
	require.Equal(t, 1, reviewer.asked, "the reviewer is asked once")
}
