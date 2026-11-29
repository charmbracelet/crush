package gitutil

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Worktree describes one entry of `git worktree list`.
type Worktree struct {
	Path     string
	HEAD     string
	Branch   string // empty when detached
	Bare     bool
	Detached bool
	Locked   bool
	Prunable bool
	Main     bool // the repository's primary worktree
}

// Error reports a failed Git worktree operation with the message Git wrote
// to stderr, so callers can show an actionable error to the user.
type Error struct {
	Operation string
	Message   string
}

func (e *Error) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("git worktree %s failed", e.Operation)
	}
	return e.Message
}

// git runs a Git command in dir and returns its stdout.
func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			message = err.Error()
		}
		return "", &Error{Operation: strings.Join(args, " "), Message: message}
	}
	return stdout.String(), nil
}

// gitExit runs Git and reports the exit code along with output. A non-zero
// exit is not an error here, so commands that use the exit code as data can
// distinguish "no" from a failure to run Git at all.
func gitExit(ctx context.Context, dir string, args ...string) (int, string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			return exit.ExitCode(), stdout.String(), nil
		}
		return -1, "", &Error{Operation: strings.Join(args, " "), Message: err.Error()}
	}
	return 0, stdout.String(), nil
}

// RepoRoot returns the absolute root of the Git repository containing dir.
func RepoRoot(ctx context.Context, dir string) (string, error) {
	out, err := git(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("not a git repository: %w", err)
	}
	root := strings.TrimSpace(out)
	if root == "" {
		return "", fmt.Errorf("not a git repository: %s", dir)
	}
	return filepath.Clean(root), nil
}

// ListWorktrees lists the worktrees of the repository containing dir. The
// repository's primary worktree is always the first entry.
func ListWorktrees(ctx context.Context, dir string) ([]Worktree, error) {
	out, err := git(ctx, dir, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var result []Worktree
	var current *Worktree
	flush := func() {
		if current != nil {
			result = append(result, *current)
			current = nil
		}
	}
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			flush()
			continue
		}
		key, value, ok := strings.Cut(line, " ")
		if !ok {
			key, value = line, ""
		}
		if key == "worktree" {
			flush()
			current = &Worktree{Path: value}
			continue
		}
		if current == nil {
			continue
		}
		switch key {
		case "HEAD":
			current.HEAD = value
		case "branch":
			current.Branch = strings.TrimPrefix(value, "refs/heads/")
		case "bare":
			current.Bare = true
		case "detached":
			current.Detached = true
		case "locked":
			current.Locked = true
		case "prunable":
			current.Prunable = true
		}
	}
	flush()
	if len(result) > 0 {
		result[0].Main = true
	}
	return result, nil
}

// AddWorktree creates a worktree at path. When create is true a new branch
// named branch is created; otherwise the existing branch is checked out.
// An empty branch with create false leaves Git to choose a detached HEAD.
func AddWorktree(ctx context.Context, dir, path, branch string, create bool) error {
	args := []string{"worktree", "add"}
	if create {
		if branch == "" {
			return &Error{Operation: "worktree add", Message: "a branch name is required to create a worktree"}
		}
		args = append(args, "-b", branch)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("creating worktree parent directory: %w", err)
	}
	args = append(args, path)
	if !create && branch != "" {
		args = append(args, branch)
	}
	_, err := git(ctx, dir, args...)
	return err
}

// RemoveWorktree removes a worktree. Force is needed for worktrees with
// uncommitted changes or untracked files.
func RemoveWorktree(ctx context.Context, dir, path string, force bool) error {
	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	args = append(args, path)
	_, err := git(ctx, dir, args...)
	return err
}

// BranchExists reports whether a local branch with the given name exists.
func BranchExists(ctx context.Context, dir, branch string) (bool, error) {
	if !ValidBranchName(branch) {
		return false, fmt.Errorf("invalid branch name %q", branch)
	}
	code, _, err := gitExit(ctx, dir, "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	if err != nil {
		return false, err
	}
	switch code {
	case 0:
		return true, nil
	case 1:
		return false, nil
	default:
		return false, &Error{Operation: "show-ref", Message: fmt.Sprintf("git show-ref exited with status %d", code)}
	}
}

// ValidBranchName rejects names that cannot be used as a branch or directory
// name before Git is invoked. Git performs the authoritative check as well.
func ValidBranchName(name string) bool {
	if name == "" || len(name) > 128 || strings.HasPrefix(name, "-") || strings.HasSuffix(name, "/") ||
		strings.HasSuffix(name, ".") || strings.Contains(name, "..") || strings.ContainsAny(name, " ~^:?*[\\") {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	for _, r := range name {
		if r <= ' ' || r == 0x7f {
			return false
		}
	}
	return true
}

// DefaultWorktreeDir returns the directory new worktrees for repoRoot are
// created in: a sibling directory named after the repository.
func DefaultWorktreeDir(repoRoot string) string {
	return filepath.Join(filepath.Dir(repoRoot), filepath.Base(repoRoot)+"-worktrees")
}
