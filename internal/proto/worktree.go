package proto

// Worktree describes one entry of a repository's worktree list.
type Worktree struct {
	Path     string `json:"path"`
	HEAD     string `json:"head,omitempty"`
	Branch   string `json:"branch,omitempty"`
	Bare     bool   `json:"bare,omitempty"`
	Detached bool   `json:"detached,omitempty"`
	Locked   bool   `json:"locked,omitempty"`
	Prunable bool   `json:"prunable,omitempty"`
	Main     bool   `json:"main,omitempty"`
}

// WorktreeCreateRequest asks the server to create a worktree for a
// branch name.
type WorktreeCreateRequest struct {
	Name string `json:"name"`
}

// WorktreeCreateResponse carries the directory of a newly created
// worktree.
type WorktreeCreateResponse struct {
	Directory string `json:"directory"`
}
