package tools

import (
	"bufio"
	"cmp"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"text/template"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/filepathext"
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/permission"
)

// regexCache provides thread-safe caching of compiled regex patterns
type regexCache struct {
	*csync.Map[string, *regexp.Regexp]
}

// newRegexCache creates a new regex cache
func newRegexCache() *regexCache {
	return &regexCache{
		Map: csync.NewMap[string, *regexp.Regexp](),
	}
}

// get retrieves a compiled regex from cache or compiles and caches it
func (rc *regexCache) get(pattern string) (*regexp.Regexp, error) {
	re, ok := rc.Get(pattern)
	if ok && re != nil {
		return re, nil
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, err
	}
	rc.Set(pattern, re)
	return re, nil
}

// ResetCache clears compiled regex caches to prevent unbounded growth across sessions.
func ResetCache() {
	searchRegexCache.Reset(map[string]*regexp.Regexp{})
	globRegexCache.Reset(map[string]*regexp.Regexp{})
}

// Global regex cache instances
var (
	searchRegexCache = newRegexCache()
	globRegexCache   = newRegexCache()
	// Pre-compiled regex for glob conversion (used frequently)
	globBraceRegex = regexp.MustCompile(`\{([^}]+)\}`)
)

type GrepParams struct {
	Pattern     string `json:"pattern" description:"Regex"`
	Path        string `json:"path,omitempty" description:"Defaults to the project directory"`
	Include     string `json:"include,omitempty" description:"Only files matching this glob, e.g. \"*.{ts,tsx}\""`
	LiteralText bool   `json:"literal_text,omitempty" description:"Match the pattern literally, not as a regex"`
}

type grepMatch struct {
	path     string
	modTime  time.Time
	lineNum  int
	charNum  int
	lineText string
}

type GrepResponseMetadata struct {
	NumberOfMatches int  `json:"number_of_matches"`
	Truncated       bool `json:"truncated"`
}

const (
	GrepToolName        = "grep"
	maxGrepContentWidth = 500
)

//go:embed grep.md.tpl
var grepDescriptionTmpl []byte

var grepDescriptionTpl = template.Must(
	template.New("grepDescription").
		Parse(string(grepDescriptionTmpl)),
)

type grepDescriptionData struct {
	MaxResults int
}

func grepDescription() string {
	return renderTemplate(grepDescriptionTpl, grepDescriptionData{
		MaxResults: 100,
	})
}

// escapeRegexPattern escapes special regex characters so they're treated as literal characters
func escapeRegexPattern(pattern string) string {
	specialChars := []string{"\\", ".", "+", "*", "?", "(", ")", "[", "]", "{", "}", "^", "$", "|"}
	escaped := pattern

	for _, char := range specialChars {
		escaped = strings.ReplaceAll(escaped, char, "\\"+char)
	}

	return escaped
}

func NewGrepTool(permissions permission.Service, workingDir string, config config.ToolGrep) fantasy.AgentTool {
	root := fsext.NewRoot(workingDir)
	return fantasy.NewAgentTool(
		GrepToolName,
		grepDescription(),
		func(ctx context.Context, params GrepParams, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			if params.Pattern == "" {
				return fantasy.NewTextErrorResponse("pattern is required"), nil
			}

			searchPattern := params.Pattern
			if params.LiteralText {
				searchPattern = escapeRegexPattern(params.Pattern)
			}

			searchPath := filepathext.SmartJoin(workingDir, cmp.Or(params.Path, workingDir))

			// Symlinks are resolved, so a link inside the working directory that points outside still asks.
			realPath, inside := root.Resolve(searchPath)
			if !inside {
				granted, err := askOutside(ctx, permissions, permission.CreatePermissionRequest{
					Path:        realPath,
					ToolCallID:  call.ID,
					ToolName:    GrepToolName,
					Action:      "read",
					Description: "Search directory outside working directory: " + realPath,
					Params:      params,
				})
				if err != nil {
					return fantasy.ToolResponse{}, err
				}
				if !granted {
					return NewPermissionDeniedResponse(), nil
				}
			}

			matches, truncated, err := searchFiles(ctx, config.GetTimeout(), searchPattern, realPath, params.Include, 100)
			if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
				return fantasy.NewTextErrorResponse("the search timed out; narrow path or include, or ask the user to raise tools.grep.timeout"), nil
			}
			if err != nil {
				return fantasy.NewTextErrorResponse(fmt.Sprintf("error searching files: %v", err)), nil
			}
			searched := fsext.Root{Lexical: searchPath, Physical: realPath}
			for i := range matches {
				matches[i].path = searched.Rebase(matches[i].path)
			}
			if h := hostFor(ctx, HostRead); h != nil {
				matches = searchHost(ctx, h, matches, searchPattern, searchPath, params.Include, 100)
			}

			var output strings.Builder
			if len(matches) == 0 {
				output.WriteString("No files found")
			} else {
				fmt.Fprintf(&output, "Found %d matches\n", len(matches))

				currentFile := ""
				for _, match := range matches {
					if currentFile != match.path {
						if currentFile != "" {
							output.WriteString("\n")
						}
						currentFile = match.path
						fmt.Fprintf(&output, "%s:\n", filepath.ToSlash(match.path))
					}
					if match.lineNum > 0 {
						lineText := truncateGrepLine(match.lineText)
						if match.charNum > 0 {
							fmt.Fprintf(&output, "  Line %d, Char %d: %s\n", match.lineNum, match.charNum, lineText)
						} else {
							fmt.Fprintf(&output, "  Line %d: %s\n", match.lineNum, lineText)
						}
					} else {
						fmt.Fprintf(&output, "  %s\n", match.path)
					}
				}

				if truncated {
					output.WriteString("\n(Results are truncated. Consider using a more specific path or pattern.)")
				}
			}

			return fantasy.WithResponseMetadata(
				fantasy.NewTextResponse(output.String()),
				GrepResponseMetadata{
					NumberOfMatches: len(matches),
					Truncated:       truncated,
				},
			), nil
		},
	)
}

// searchHost searches again, through the session's host, the files that
// matched and the files the host read under root, as the user may not have
// saved them: what the host has decides what matches. A file the host
// cannot read keeps the matches found on disk.
func searchHost(ctx context.Context, h Host, matches []grepMatch, pattern, root, include string, limit int) []grepMatch {
	re, err := searchRegexCache.get(pattern)
	if err != nil {
		return matches
	}
	var includePattern *regexp.Regexp
	if include != "" {
		if includePattern, err = globRegexCache.get(globToRegex(include)); err != nil {
			return matches
		}
	}
	var paths []string
	for _, m := range matches {
		if !slices.Contains(paths, m.path) {
			paths = append(paths, m.path)
		}
	}
	for _, p := range readThrough(h) {
		rel, err := filepath.Rel(root, p)
		inside := err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
		if inside && (includePattern == nil || includePattern.MatchString(p)) && !slices.Contains(paths, p) {
			paths = append(paths, p)
		}
	}
	var found []grepMatch
	for _, p := range paths {
		content, err := h.ReadTextFile(ctx, p)
		if err != nil {
			for _, m := range matches {
				if m.path == p {
					found = append(found, m)
				}
			}
			continue
		}
		for i, line := range strings.Split(content, "\n") {
			line = strings.TrimSuffix(line, "\r")
			if loc := re.FindStringIndex(line); loc != nil {
				found = append(found, grepMatch{path: p, lineNum: i + 1, charNum: loc[0] + 1, lineText: line})
			}
		}
	}
	if len(found) > limit {
		found = found[:limit]
	}
	return found
}

// fallbackSearchTimeout is the least time given to the search used without
// ripgrep, which is many times slower.
const fallbackSearchTimeout = 15 * time.Second

func searchFiles(ctx context.Context, timeout time.Duration, pattern, rootPath, include string, limit int) ([]grepMatch, bool, error) {
	rgCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	matches, truncated, err := searchWithRipgrep(rgCtx, pattern, rootPath, include, limit)
	if err == nil {
		return matches, truncated, nil
	}

	// A search that was cancelled or timed out must not start a slower one.
	if ctxErr := rgCtx.Err(); ctxErr != nil {
		return nil, false, ctxErr
	}

	ctx, cancel = context.WithTimeout(ctx, max(timeout, fallbackSearchTimeout))
	defer cancel()
	matches, err = searchFilesWithRegex(ctx, pattern, rootPath, include)
	if err != nil {
		return nil, false, err
	}

	// Use a stable sort so that the multiple matches a single file can
	// contribute (all sharing the same modTime) keep their original
	// line order and stay grouped together in the rendered output.
	sort.SliceStable(matches, func(i, j int) bool {
		return matches[i].modTime.After(matches[j].modTime)
	})

	truncated = len(matches) > limit
	if truncated {
		matches = matches[:limit]
	}

	return matches, truncated, nil
}

// searchWithRipgrep runs ripgrep and returns the newest limit matches,
// ordered by file modification time (newest first), and whether more
// matches were found than were returned.
func searchWithRipgrep(ctx context.Context, pattern, path, include string, limit int) ([]grepMatch, bool, error) {
	return searchWithRipgrepBinary(ctx, getRg(), pattern, path, include, limit)
}

// searchWithRipgrepBinary is searchWithRipgrep with the rg binary given
// explicitly, so tests can run a real ripgrep.
func searchWithRipgrepBinary(ctx context.Context, rg, pattern, path, include string, limit int) ([]grepMatch, bool, error) {
	if rg == "" {
		return nil, false, fmt.Errorf("ripgrep not found in $PATH")
	}
	cmd := rgSearchCmd(ctx, rg, pattern, path, include, limit, rgIgnoreFiles(path))

	// Stream ripgrep's output instead of buffering it: a broad pattern
	// over a large tree can produce hundreds of MB of JSON, of which we
	// only keep limit matches.
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}

	collector := newRipgrepCollector(limit, os.Stat)
	readErr := collector.readFrom(stdout)

	// Close our end so ripgrep cannot block on a full pipe if reading
	// stopped early, then reap it.
	_ = stdout.Close()
	if err := cmd.Wait(); err != nil {
		exitErr, ok := err.(*exec.ExitError)
		if ok && exitErr.ExitCode() == 1 {
			return []grepMatch{}, false, nil
		}
		// Status 2 also covers a file it could not read beside ones it could.
		matches, truncated := collector.results()
		if ok && exitErr.ExitCode() == 2 && readErr == nil && len(matches) > 0 {
			return matches, truncated, nil
		}
		return nil, false, err
	}
	if readErr != nil {
		return nil, false, readErr
	}

	matches, truncated := collector.results()
	return matches, truncated, nil
}

type ripgrepMatch struct {
	Type string `json:"type"`
	Data struct {
		Path struct {
			Text string `json:"text"`
		} `json:"path"`
		Lines struct {
			Text string `json:"text"`
		} `json:"lines"`
		LineNumber int `json:"line_number"`
		Submatches []struct {
			Start int `json:"start"`
		} `json:"submatches"`
	} `json:"data"`
}

func searchFilesWithRegex(ctx context.Context, pattern, rootPath, include string) ([]grepMatch, error) {
	matches := []grepMatch{}

	// Use cached regex compilation
	regex, err := searchRegexCache.get(pattern)
	if err != nil {
		return nil, fmt.Errorf("invalid regex pattern: %w", err)
	}

	var includePattern *regexp.Regexp
	if include != "" {
		regexPattern := globToRegex(include)
		includePattern, err = globRegexCache.get(regexPattern)
		if err != nil {
			return nil, fmt.Errorf("invalid include pattern: %w", err)
		}
	}

	// Create walker with gitignore and crushignore support
	walker := fsext.NewFastGlobWalker(rootPath)
	scanner := newGrepScanner()

	err = filepath.Walk(rootPath, func(path string, info os.FileInfo, err error) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if err != nil {
			return nil // Skip errors
		}

		// Like ripgrep, do not follow symlinks out of the tree; the caller
		// passes a physical root, so the root itself is never a link.
		if info.Mode()&os.ModeSymlink != 0 {
			return nil
		}

		if info.IsDir() {
			// Check if directory should be skipped
			if walker.ShouldSkip(path) {
				return filepath.SkipDir
			}
			return nil // Continue into directory
		}

		// Opening a FIFO blocks until something writes to it.
		if !info.Mode().IsRegular() {
			return nil
		}

		// Use walker's shouldSkip method for files
		if walker.ShouldSkip(path) {
			return nil
		}

		// Skip hidden files (starting with a dot) to match ripgrep's default behavior
		base := filepath.Base(path)
		if base != "." && strings.HasPrefix(base, ".") {
			return nil
		}

		if includePattern != nil && !includePattern.MatchString(path) {
			return nil
		}

		lineMatches, err := scanner.fileMatches(ctx, path, regex)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			return nil // Skip files we can't read
		}

		for _, lm := range lineMatches {
			matches = append(matches, grepMatch{
				path:     path,
				modTime:  info.ModTime(),
				lineNum:  lm.lineNum,
				charNum:  lm.charNum,
				lineText: lm.lineText,
			})
			if len(matches) >= 200 {
				return filepath.SkipAll
			}
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	return matches, nil
}

// lineMatch is a single matching line within a file: its 1-based line
// number, the 1-based column of the first match on that line, and the
// line text (with the trailing newline stripped).
type lineMatch struct {
	lineNum  int
	charNum  int
	lineText string
}

// grepScanner is the reader and line buffer one search reuses from file
// to file.
type grepScanner struct {
	r    *bufio.Reader
	line []byte
}

func newGrepScanner() *grepScanner {
	return &grepScanner{r: bufio.NewReaderSize(nil, 64<<10)}
}

// fileMatches returns every line in filePath that matches pattern. Like
// ripgrep, it reports one entry per matching line (using the first match
// on the line for the column) instead of stopping at the first match in
// the file.
func (s *grepScanner) fileMatches(ctx context.Context, filePath string, pattern *regexp.Regexp) ([]lineMatch, error) {
	if pattern == nil {
		return nil, nil
	}
	file, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	s.r.Reset(file)

	// Only search text files.
	head, err := s.r.Peek(512)
	if err != nil && err != io.EOF {
		return nil, nil
	}
	if !isText(head) {
		return nil, nil
	}

	var matches []lineMatch
	for lineNum := 1; ; lineNum++ {
		if lineNum&63 == 1 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		s.line, err = readLine(s.r, s.line[:0])
		if loc := pattern.FindIndex(s.line); loc != nil {
			matches = append(matches, lineMatch{
				lineNum:  lineNum,
				charNum:  loc[0] + 1,
				lineText: string(s.line),
			})
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}

	return matches, nil
}

// isText reports whether a file is text by the MIME type sniffed from its
// first 512 bytes.
func isText(head []byte) bool {
	contentType := http.DetectContentType(head)
	return strings.HasPrefix(contentType, "text/") ||
		contentType == "application/json" ||
		contentType == "application/xml" ||
		contentType == "application/javascript" ||
		contentType == "application/x-sh"
}

func globToRegex(glob string) string {
	regexPattern := strings.ReplaceAll(glob, ".", "\\.")
	regexPattern = strings.ReplaceAll(regexPattern, "*", ".*")
	regexPattern = strings.ReplaceAll(regexPattern, "?", ".")

	// Use pre-compiled regex instead of compiling each time
	regexPattern = globBraceRegex.ReplaceAllStringFunc(regexPattern, func(match string) string {
		inner := match[1 : len(match)-1]
		return "(" + strings.ReplaceAll(inner, ",", "|") + ")"
	})

	return regexPattern
}
