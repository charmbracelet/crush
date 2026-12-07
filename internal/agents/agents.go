// Package agents parses user-defined custom agents from Markdown files with
// YAML frontmatter. It is deliberately free of any internal/config import to
// avoid an import cycle; reserved-id and model handling live in config.
package agents

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/charlievieth/fastwalk"
	"gopkg.in/yaml.v3"
)

var idPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]*$`)

// knownKeys lists the frontmatter keys understood by Parse. Any other key is
// reported as a warning and ignored.
var knownKeys = map[string]bool{
	"name":        true,
	"description": true,
	"base":        true,
	"model":       true,
	"mode":        true,
	"tools":       true,
	"disabled":    true,
}

// File is a parsed custom agent definition.
type File struct {
	ID          string
	Name        string
	Description string
	Body        string
	Base        string
	Model       string
	Mode        string
	Tools       []string
	Disabled    bool
	SourcePath  string
}

// frontmatter mirrors the YAML frontmatter schema.
type frontmatter struct {
	Name        string   `yaml:"name"`
	Description string   `yaml:"description"`
	Base        string   `yaml:"base"`
	Model       string   `yaml:"model"`
	Mode        string   `yaml:"mode"`
	Tools       []string `yaml:"tools"`
	Disabled    bool     `yaml:"disabled"`
}

// Parse parses a single custom agent file. The ID is the frontmatter name when
// present, otherwise the filename stem. Reserved IDs are not handled here.
func Parse(path string, data []byte) (File, error) {
	front, body, err := splitFrontmatter(string(data))
	if err != nil {
		return File{}, fmt.Errorf("parsing frontmatter: %w", err)
	}

	var meta frontmatter
	if err := yaml.Unmarshal([]byte(front), &meta); err != nil {
		return File{}, fmt.Errorf("parsing frontmatter: %w", err)
	}

	warnUnknownKeys(front, path)

	name := strings.TrimSpace(meta.Name)
	id := name
	if id == "" {
		id = filenameStem(path)
	}
	if !idPattern.MatchString(id) {
		return File{}, fmt.Errorf("invalid agent id %q", id)
	}

	description := strings.TrimSpace(meta.Description)
	if description == "" {
		return File{}, errors.New("missing required description")
	}

	body = strings.TrimSpace(body)
	if body == "" {
		return File{}, errors.New("missing required instructions body")
	}

	mode := strings.TrimSpace(meta.Mode)
	if mode == "" {
		mode = "subagent"
	}

	displayName := name
	if displayName == "" {
		displayName = id
	}

	return File{
		ID:          id,
		Name:        displayName,
		Description: description,
		Body:        body,
		Base:        strings.TrimSpace(meta.Base),
		Model:       strings.TrimSpace(meta.Model),
		Mode:        mode,
		Tools:       meta.Tools,
		Disabled:    meta.Disabled,
		SourcePath:  path,
	}, nil
}

// warnUnknownKeys logs a warning for every frontmatter key that Parse does not
// understand.
func warnUnknownKeys(front, path string) {
	var raw map[string]yaml.Node
	if err := yaml.Unmarshal([]byte(front), &raw); err != nil {
		return
	}
	for key := range raw {
		if !knownKeys[key] {
			slog.Warn("Unknown custom agent frontmatter key", "path", path, "key", key)
		}
	}
}

// filenameStem returns the basename of path without its extension.
func filenameStem(path string) string {
	base := filepath.Base(path)
	return strings.TrimSuffix(base, filepath.Ext(base))
}

// Discover recursively walks each directory in order and parses every Markdown
// file found. Later directories override earlier ones for duplicate IDs. Per
// file errors are collected and returned rather than aborting discovery.
func Discover(dirs []string) ([]File, []error) {
	var (
		mu    sync.Mutex
		errs  []error
		order []string
		byID  = make(map[string]File)
	)

	appendErr := func(err error) {
		mu.Lock()
		errs = append(errs, err)
		mu.Unlock()
	}

	for _, base := range dirs {
		var (
			walkMu sync.Mutex
			found  []File
		)

		conf := fastwalk.Config{
			Follow:  true,
			ToSlash: fastwalk.DefaultToSlash(),
		}
		err := fastwalk.Walk(&conf, base, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				appendErr(fmt.Errorf("walking %q: %w", path, err))
				return nil
			}
			if d.IsDir() || !strings.EqualFold(filepath.Ext(d.Name()), ".md") {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				appendErr(fmt.Errorf("reading %q: %w", path, err))
				return nil
			}
			file, err := Parse(path, data)
			if err != nil {
				appendErr(fmt.Errorf("parsing %q: %w", path, err))
				return nil
			}
			walkMu.Lock()
			found = append(found, file)
			walkMu.Unlock()
			return nil
		})
		if err != nil && !os.IsNotExist(err) {
			appendErr(fmt.Errorf("walking %q: %w", base, err))
		}

		// Sort within a directory so duplicate-ID resolution is deterministic
		// despite fastwalk's concurrent traversal.
		slices.SortFunc(found, func(a, b File) int {
			return strings.Compare(a.SourcePath, b.SourcePath)
		})

		mu.Lock()
		for _, file := range found {
			if prev, ok := byID[file.ID]; ok {
				slog.Warn("Duplicate custom agent id; later definition wins",
					"id", file.ID,
					"previous", prev.SourcePath,
					"current", file.SourcePath,
				)
			} else {
				order = append(order, file.ID)
			}
			byID[file.ID] = file
		}
		mu.Unlock()
	}

	files := make([]File, 0, len(order))
	for _, id := range order {
		files = append(files, byID[id])
	}
	return files, errs
}

// splitFrontmatter extracts YAML frontmatter and body from markdown content.
func splitFrontmatter(content string) (frontmatter, body string, err error) {
	// Strip UTF-8 BOM for compatibility with editors that include it.
	content = strings.TrimPrefix(content, "\uFEFF")
	// Normalize line endings to \n for consistent parsing.
	content = strings.ReplaceAll(content, "\r\n", "\n")
	content = strings.ReplaceAll(content, "\r", "\n")

	lines := strings.Split(content, "\n")
	start := slices.IndexFunc(lines, func(line string) bool {
		return strings.TrimSpace(line) != ""
	})
	if start == -1 || strings.TrimSpace(lines[start]) != "---" {
		return "", "", errors.New("no YAML frontmatter found")
	}

	endOffset := slices.IndexFunc(lines[start+1:], func(line string) bool {
		return strings.TrimSpace(line) == "---"
	})
	if endOffset == -1 {
		return "", "", errors.New("unclosed frontmatter")
	}
	end := start + 1 + endOffset

	frontmatter = strings.Join(lines[start+1:end], "\n")
	body = strings.Join(lines[end+1:], "\n")
	return frontmatter, body, nil
}
