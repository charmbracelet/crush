package gitutil

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
)

// RepoIdentity names the repository containing dir in a way that holds
// across machines, clones, git worktrees, and jj workspaces, and returns the
// root of the working copy dir sits in.
//
// The name is the origin remote with its scheme, credentials, and ".git"
// suffix removed (for example "github.com/charmbracelet/crush"), so two
// checkouts of one project agree and two unrelated projects that happen to
// share a directory name do not. A repository without a remote falls back to
// the base name of its main working copy, which still lets every worktree of
// it agree. Both results are empty when dir is not inside a repository.
func RepoIdentity(dir string) (id, root string) {
	root = workingCopyRoot(dir)
	if root == "" {
		return "", ""
	}
	common, main := commonDirs(root)
	if url := remoteURL(filepath.Join(common, "config")); url != "" {
		if id := normalizeRemote(url); id != "" {
			return id, root
		}
	}
	return filepath.Base(main), root
}

// workingCopyRoot walks up from dir to the nearest directory holding a .git
// or .jj entry. A jj workspace that is not colocated has no .git of its own,
// so looking for .git alone would climb past it.
func workingCopyRoot(dir string) string {
	if dir == "" || hasDotDot(dir) {
		return ""
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return ""
	}
	cur := filepath.Clean(abs)
	for {
		for _, marker := range []string{".git", ".jj"} {
			if _, err := os.Stat(filepath.Join(cur, marker)); err == nil {
				return cur
			}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		cur = parent
	}
}

// commonDirs resolves the git directory shared by every working copy of the
// repository at root, and the main working copy that owns it. When there is
// no git directory to find, both fall back to root.
func commonDirs(root string) (common, main string) {
	common = sharedGitDir(root)
	if common == "" {
		return root, root
	}
	main = common
	if filepath.Base(main) == ".git" {
		main = filepath.Dir(main)
	}
	return common, main
}

// sharedGitDir follows worktree and jj workspace pointers back to the one git
// directory that holds the repository's config.
func sharedGitDir(root string) string {
	gitDir := resolveGitPath(root)
	if gitDir == "" {
		gitDir = jjGitDir(root)
	}
	if gitDir == "" {
		return ""
	}
	// A worktree's private git directory names the shared one in
	// commondir; the config with the remotes lives only there.
	if rel, ok := readPointer(filepath.Join(gitDir, "commondir")); ok {
		return resolve(gitDir, rel)
	}
	return gitDir
}

// resolveGitPath returns the git directory named by root/.git, following
// the "gitdir:" pointer a worktree or submodule writes in place of a
// directory.
func resolveGitPath(root string) string {
	gitPath := filepath.Join(root, ".git")
	info, err := os.Stat(gitPath)
	if err != nil {
		return ""
	}
	if info.IsDir() {
		return gitPath
	}
	content, err := os.ReadFile(gitPath)
	if err != nil {
		return ""
	}
	rel, ok := strings.CutPrefix(strings.TrimSpace(string(content)), "gitdir:")
	if !ok {
		return ""
	}
	return resolve(root, strings.TrimSpace(rel))
}

// jjGitDir returns the git directory backing a jj repository. A secondary
// workspace stores the path to the main repository in .jj/repo as a file,
// where the main workspace has a directory.
func jjGitDir(root string) string {
	repo := filepath.Join(root, ".jj", "repo")
	info, err := os.Stat(repo)
	if err != nil {
		return ""
	}
	if !info.IsDir() {
		rel, ok := readPointer(repo)
		if !ok {
			return ""
		}
		repo = resolve(filepath.Join(root, ".jj"), rel)
	}
	store := filepath.Join(repo, "store")
	rel, ok := readPointer(filepath.Join(store, "git_target"))
	if !ok {
		return ""
	}
	return resolve(store, rel)
}

// readPointer reads a file holding a single path.
func readPointer(path string) (string, bool) {
	content, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	p := strings.TrimSpace(string(content))
	return p, p != ""
}

// resolve interprets p relative to base unless it is already absolute.
func resolve(base, p string) string {
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(base, p)
}

// remoteURL reads the origin URL from a git config file, or the first
// remote's URL when there is no origin.
func remoteURL(configPath string) string {
	f, err := os.Open(configPath)
	if err != nil {
		return ""
	}
	defer f.Close()

	var section, origin, first string
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "[") {
			section = line
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(key) != "url" || !strings.HasPrefix(section, `[remote "`) {
			continue
		}
		value = strings.Trim(strings.TrimSpace(value), `"`)
		if section == `[remote "origin"]` {
			origin = value
		} else if first == "" {
			first = value
		}
	}
	// A partly read config could name the wrong remote; falling back
	// to the directory name is safer than a misleading identity.
	if scanner.Err() != nil {
		return ""
	}
	if origin != "" {
		return origin
	}
	return first
}

// normalizeRemote reduces a remote URL to host and path, so the SSH and
// HTTPS forms of one remote agree. Credentials are dropped: the result
// becomes an identifier sent to other services, and a token embedded in
// an HTTPS remote must not travel with it.
func normalizeRemote(url string) string {
	u := strings.TrimSpace(url)
	scp := true
	if _, rest, ok := strings.Cut(u, "://"); ok {
		u = rest
		scp = false
	}
	// Userinfo ends at the last "@" before the path begins.
	hostEnd := strings.IndexByte(u, '/')
	if hostEnd < 0 {
		hostEnd = len(u)
	}
	if at := strings.LastIndexByte(u[:hostEnd], '@'); at >= 0 {
		u = u[at+1:]
	}
	// The scp-like form, host:path, separates host and path with a
	// colon rather than a slash.
	if scp {
		if i := strings.IndexByte(u, ':'); i >= 0 && (strings.IndexByte(u, '/') < 0 || i < strings.IndexByte(u, '/')) {
			u = u[:i] + "/" + u[i+1:]
		}
	}
	u = strings.TrimSuffix(strings.TrimRight(u, "/"), ".git")
	return strings.ToLower(strings.TrimRight(u, "/"))
}
