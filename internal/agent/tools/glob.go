package tools

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/filepathext"
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/permission"
)

const GlobToolName = "glob"

//go:embed glob.md.tpl
var globDescriptionTmpl []byte

var globDescriptionTpl = template.Must(
	template.New("globDescription").
		Parse(string(globDescriptionTmpl)),
)

type globDescriptionData struct {
	MaxResults int
}

func globDescription() string {
	return renderTemplate(globDescriptionTpl, globDescriptionData{
		MaxResults: 100,
	})
}

type GlobParams struct {
	Pattern string `json:"pattern" description:"The glob pattern to match files against"`
	Path    string `json:"path,omitempty" description:"The directory to search in. Defaults to the current working directory."`
}

type GlobResponseMetadata struct {
	NumberOfFiles int  `json:"number_of_files"`
	Truncated     bool `json:"truncated"`
}

func NewGlobTool(permissions permission.Service, workingDir string, cfg config.ToolGlob) fantasy.AgentTool {
	root := fsext.NewRoot(workingDir)
	return fantasy.NewAgentTool(
		GlobToolName,
		globDescription(),
		func(ctx context.Context, params GlobParams, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			if params.Pattern == "" {
				return fantasy.NewTextErrorResponse("pattern is required"), nil
			}

			searchPath := filepathext.SmartJoin(workingDir, cmp.Or(params.Path, workingDir))

			// Check where the walk starts: a pattern like "../../etc/*" leaves searchPath.
			walkRoot, walkPattern := globWalkRoot(params.Pattern, searchPath)
			realRoot, inside := root.Resolve(walkRoot)
			if !inside {
				granted, err := askOutside(ctx, permissions, permission.CreatePermissionRequest{
					Path:        realRoot,
					ToolCallID:  call.ID,
					ToolName:    GlobToolName,
					Action:      "list",
					Description: "Find files in directory outside working directory: " + realRoot,
					Params:      params,
				})
				if err != nil {
					return fantasy.ToolResponse{}, err
				}
				if !granted {
					return NewPermissionDeniedResponse(), nil
				}
			}

			// Bound the search so a huge or symlink-heavy root (e.g. $HOME
			// or a module cache) fails cleanly instead of pinning the CPU
			// and hanging the agent.
			searchCtx, cancel := context.WithTimeout(ctx, cfg.GetTimeout())
			defer cancel()

			files, truncated, err := globFiles(searchCtx, walkPattern, realRoot, 100)
			if err != nil {
				return fantasy.NewTextErrorResponse(fmt.Sprintf("error finding files: %v", err)), nil
			}
			walked := fsext.Root{Lexical: walkRoot, Physical: realRoot}
			for i, file := range files {
				files[i] = walked.Rebase(file)
			}

			var output string
			if len(files) == 0 {
				output = "No files found"
			} else {
				normalizeFilePaths(files)
				output = strings.Join(files, "\n")
				if truncated {
					output += "\n\n(Results are truncated. Consider using a more specific path or pattern.)"
				}
			}

			return fantasy.WithResponseMetadata(
				fantasy.NewTextResponse(output),
				GlobResponseMetadata{
					NumberOfFiles: len(files),
					Truncated:     truncated,
				},
			), nil
		},
	)
}

// globFiles matches walkPattern below walkRoot, as split by globWalkRoot.
func globFiles(ctx context.Context, walkPattern, walkRoot string, limit int) ([]string, bool, error) {
	cmdRg := getRgCmd(ctx, walkPattern)
	if cmdRg != nil {
		cmdRg.Dir = walkRoot
		matches, partial, err := runRipgrep(cmdRg, walkRoot, limit)
		if err == nil {
			return matches, partial || (len(matches) >= limit && limit > 0), nil
		}
		slog.Warn("Ripgrep execution failed, falling back to doublestar", "error", err)
	}

	return fsext.GlobGitignoreAwareCtx(ctx, walkPattern, walkRoot, limit)
}

// globWalkRoot returns the directory to walk, searchPath joined with the
// pattern's literal directory prefix, and the rest of the pattern to match
// below it; "internal/agent/*.go" walks "internal/agent" for "*.go".
func globWalkRoot(pattern, searchPath string) (string, string) {
	prefix, rest := filepathext.SplitGlobPrefix(pattern)
	if prefix == "" {
		return searchPath, pattern
	}
	return filepath.Join(searchPath, prefix), rest
}

// runRipgrep returns the paths it read and whether the listing is incomplete. A
// partial listing is not an error: #2816 made glob failure non-fatal, and the caller
// reports an incomplete list through the existing `truncated` flag instead.
func runRipgrep(cmd *exec.Cmd, searchRoot string, limit int) ([]string, bool, error) {
	// Stream ripgrep's stdout instead of buffering the whole file list.
	// Over a huge root (e.g. $HOME) the full --files listing can be
	// hundreds of MB; reading it all at once and then sorting allocated
	// gigabytes. We read incrementally and stop once we have a bounded
	// pool of candidates.
	//
	// We collect more than `limit` so the shortest-path preference below
	// still has something to choose from, but the pool is capped so memory
	// stays small (a few thousand paths) no matter how large the tree is.
	candidatePool := max(limit*20, 1000)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, fmt.Errorf("ripgrep: %w", err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		return nil, false, fmt.Errorf("ripgrep: %w", err)
	}

	var matches []string
	reader := bufio.NewReader(stdout)
	for {
		path, err := reader.ReadString(0)
		if len(path) > 0 {
			path = strings.TrimRight(path, "\x00")
			if path != "" {
				absPath := filepathext.SmartJoin(searchRoot, path)
				if !fsext.SkipHidden(absPath) {
					matches = append(matches, absPath)
				}
			}
		}
		if err != nil {
			break // EOF or read error; drain handled by Wait below.
		}
		if len(matches) >= candidatePool {
			// Enough candidates; stop reading and let the process be
			// killed by the command context / Wait. Draining the rest
			// would just buffer paths we are going to discard.
			break
		}
	}

	// Close our end so ripgrep gets SIGPIPE and stops, then reap it.
	_ = stdout.Close()
	waitErr := cmd.Wait()
	// Breaking out of the read loop once `candidatePool` is full closes the pipe
	// early on purpose, so that SIGPIPE kill is expected and not an error. Any
	// other failure (exit code 2, a context timeout, an unreadable directory) means
	// the listing we read is short, so it must not be reported as complete.
	complete := true
	if waitErr != nil {
		switch {
		case len(matches) == 0:
			// Nothing came back, so there is no partial answer to salvage: exit code 1
			// is ripgrep's "no matches", anything else is a real failure.
			if ee, ok := waitErr.(*exec.ExitError); ok && ee.ExitCode() == 1 {
				return nil, false, nil // No matches, and that is the complete answer.
			}
			return nil, false, fmt.Errorf("ripgrep: %w\n%s", waitErr, stderr.String())
		case len(matches) >= candidatePool || errors.Is(waitErr, syscall.EPIPE):
			// The pool filled up and we closed the pipe on purpose; the extra SIGPIPE
			// kill is the bounded-search path working as intended, not a short listing.
		default:
			// ripgrep failed after we had already read paths (exit code 2, a context
			// timeout, an unreadable directory). Those paths are still useful, but the
			// listing is short, so it must not be presented as complete.
			complete = false
		}
	}

	sort.SliceStable(matches, func(i, j int) bool {
		return len(matches[i]) < len(matches[j])
	})

	if limit > 0 && len(matches) > limit {
		matches = matches[:limit]
	}
	return matches, !complete, nil
}

func normalizeFilePaths(paths []string) {
	for i, p := range paths {
		paths[i] = filepath.ToSlash(p)
	}
}
