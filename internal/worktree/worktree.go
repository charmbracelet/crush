// Package worktree maintains a persisted inventory of Git worktrees for
// a workspace and the Git operations that create and remove them.
//
// The inventory lives in the workspace database so worktrees survive
// restarts and are visible to every client of a workspace, not just the
// process that created them. Git remains the source of truth for the
// live list: List reconciles the stored rows with `git worktree list`
// and falls back to the stored rows when Git cannot be reached.
package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/charmbracelet/crush/internal/db"
	"github.com/charmbracelet/crush/internal/filepathext"
	"github.com/charmbracelet/crush/internal/gitutil"
)

// StrategyGit names the Git worktree strategy. It is stored with each
// managed worktree so a future non-Git strategy can share the inventory.
const StrategyGit = "git"

// Entry is one row of the persisted worktree inventory.
type Entry struct {
	Directory string
	Strategy  string
	CreatedAt int64
	UpdatedAt int64
}

// Service lists, creates, and removes worktrees for a workspace.
type Service interface {
	// List returns the repository's live worktrees, reconciling the
	// persisted inventory with Git. When Git is unavailable it returns
	// the stored inventory.
	List(ctx context.Context) ([]gitutil.Worktree, error)
	// Refresh reconciles the persisted inventory with Git without
	// returning the list.
	Refresh(ctx context.Context) error
	// Create adds a worktree for branch name under the repository's
	// default worktree directory and records it in the inventory.
	Create(ctx context.Context, name string) (string, error)
	// Remove deletes a worktree from Git and from the inventory.
	Remove(ctx context.Context, directory string, force bool) error
}

type service struct {
	q       *db.Queries
	baseDir string
}

// NewService returns a Service backed by q whose repository is discovered
// from baseDir.
func NewService(q *db.Queries, baseDir string) Service {
	return &service{q: q, baseDir: baseDir}
}

// List returns the repository's worktrees, or the stored inventory when
// Git is unavailable.
func (s *service) List(ctx context.Context) ([]gitutil.Worktree, error) {
	entries, err := s.discover(ctx)
	if err == nil {
		return entries, nil
	}
	stored, storedErr := s.q.ListWorktrees(ctx)
	if storedErr != nil || len(stored) == 0 {
		return nil, err
	}
	entries = make([]gitutil.Worktree, 0, len(stored))
	for _, row := range stored {
		entries = append(entries, gitutil.Worktree{
			Path: row.Directory,
			Main: sameDir(row.Directory, s.baseDir),
		})
	}
	return entries, nil
}

// Refresh reconciles the persisted inventory with Git.
func (s *service) Refresh(ctx context.Context) error {
	_, err := s.discover(ctx)
	return err
}

// Create adds a worktree for name and records it in the inventory. An
// existing branch without a worktree is checked out as-is instead of
// being recreated.
func (s *service) Create(ctx context.Context, name string) (string, error) {
	if !gitutil.ValidBranchName(name) {
		return "", errors.New("invalid branch name")
	}
	root, err := gitutil.RepoRoot(ctx, s.baseDir)
	if err != nil {
		return "", err
	}
	entries, err := gitutil.ListWorktrees(ctx, root)
	if err != nil {
		return "", err
	}
	for _, entry := range entries {
		if entry.Branch == name {
			return "", fmt.Errorf("branch %q already has a worktree at %s", name, entry.Path)
		}
	}
	exists, err := gitutil.BranchExists(ctx, root, name)
	if err != nil {
		return "", err
	}
	path := filepath.Join(gitutil.DefaultWorktreeDir(root), name)
	if _, statErr := os.Stat(path); statErr == nil {
		return "", fmt.Errorf("worktree path %q already exists", path)
	}
	if err := gitutil.AddWorktree(ctx, root, path, name, !exists); err != nil {
		return "", err
	}
	dir := filepath.Clean(path)
	if _, err := s.q.UpsertWorktree(ctx, db.UpsertWorktreeParams{Directory: dir, Strategy: StrategyGit}); err != nil {
		return "", err
	}
	return path, nil
}

// Remove deletes a worktree from Git and from the inventory.
func (s *service) Remove(ctx context.Context, directory string, force bool) error {
	root, err := gitutil.RepoRoot(ctx, s.baseDir)
	if err != nil {
		return err
	}
	if err := gitutil.RemoveWorktree(ctx, root, directory, force); err != nil {
		return err
	}
	return s.q.DeleteWorktree(ctx, filepath.Clean(directory))
}

// discover lists the repository's worktrees and reconciles the inventory
// with them.
func (s *service) discover(ctx context.Context) ([]gitutil.Worktree, error) {
	root, err := gitutil.RepoRoot(ctx, s.baseDir)
	if err != nil {
		return nil, err
	}
	entries, err := gitutil.ListWorktrees(ctx, root)
	if err != nil {
		return nil, err
	}
	if err := s.sync(ctx, entries); err != nil {
		return nil, err
	}
	return entries, nil
}

// sync records every live worktree and drops rows for worktrees Git no
// longer knows about.
func (s *service) sync(ctx context.Context, entries []gitutil.Worktree) error {
	seen := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		dir := filepath.Clean(entry.Path)
		seen[dir] = struct{}{}
		if _, err := s.q.UpsertWorktree(ctx, db.UpsertWorktreeParams{Directory: dir, Strategy: StrategyGit}); err != nil {
			return err
		}
	}
	stored, err := s.q.ListWorktrees(ctx)
	if err != nil {
		return err
	}
	for _, row := range stored {
		if _, ok := seen[row.Directory]; ok {
			continue
		}
		if err := s.q.DeleteWorktree(ctx, row.Directory); err != nil {
			return err
		}
	}
	return nil
}

// sameDir reports whether two directory paths refer to the same
// location. Windows paths are compared case-insensitively and with short
// (8.3) aliases resolved, since the same directory can be spelled in more
// than one way there.
func sameDir(a, b string) bool {
	return filepathext.SamePath(a, b)
}
