package fsext

import (
	"path/filepath"
	"strings"
)

// matchResult is the outcome of matching a single gitignore pattern.
type matchResult int

const (
	matchNone matchResult = iota
	matchExclude
	matchInclude
)

// ignorePattern is a single parsed gitignore pattern. It mirrors the
// semantics of go-git's gitignore.Pattern so that listing behaviour is
// unchanged after dropping the dependency.
type ignorePattern struct {
	domain    []string
	pattern   []string
	inclusion bool
	dirOnly   bool
	isGlob    bool
}

// parseIgnorePattern parses a gitignore pattern line. domain is the path
// components of the directory the pattern was defined in (nil for global
// patterns).
func parseIgnorePattern(p string, domain []string) ignorePattern {
	// Copy the domain so it cannot be mutated by the caller.
	domain = append([]string(nil), domain...)
	res := ignorePattern{domain: domain}

	if strings.HasPrefix(p, "!") {
		res.inclusion = true
		p = p[1:]
	}

	// Trailing spaces are ignored unless escaped with a backslash.
	if !strings.HasSuffix(p, "\\ ") {
		p = strings.TrimRight(p, " ")
	}

	if strings.HasSuffix(p, "/") {
		res.dirOnly = true
		p = p[:len(p)-1]
	}

	if strings.Contains(p, "/") {
		res.isGlob = true
	}

	res.pattern = strings.Split(p, "/")
	return res
}

// match reports whether the pattern matches the given path components.
func (p ignorePattern) match(path []string, isDir bool) matchResult {
	if len(path) <= len(p.domain) {
		return matchNone
	}
	for i, e := range p.domain {
		if path[i] != e {
			return matchNone
		}
	}

	path = path[len(p.domain):]
	if p.isGlob && !p.globMatch(path, isDir) {
		return matchNone
	} else if !p.isGlob && !p.simpleNameMatch(path, isDir) {
		return matchNone
	}

	if p.inclusion {
		return matchInclude
	}
	return matchExclude
}

// simpleNameMatch matches a pattern without slashes against any path
// component, which is why a bare "build" pattern ignores a/build/b.go.
func (p ignorePattern) simpleNameMatch(path []string, isDir bool) bool {
	for i, name := range path {
		if match, err := filepath.Match(p.pattern[0], name); err != nil {
			return false
		} else if !match {
			continue
		}
		if p.dirOnly && !isDir && i == len(path)-1 {
			return false
		}
		return true
	}
	return false
}

// globMatch matches a pattern containing slashes against the path,
// supporting the "**" zero-or-more-directories wildcard.
func (p ignorePattern) globMatch(path []string, isDir bool) bool {
	matched := false
	canTraverse := false
	for i, pattern := range p.pattern {
		if pattern == "" {
			canTraverse = false
			continue
		}
		if pattern == "**" {
			if i == len(p.pattern)-1 {
				break
			}
			canTraverse = true
			continue
		}
		if strings.Contains(pattern, "**") {
			return false
		}
		if len(path) == 0 {
			return false
		}
		if canTraverse {
			canTraverse = false
			for len(path) > 0 {
				e := path[0]
				path = path[1:]
				if match, err := filepath.Match(pattern, e); err != nil {
					return false
				} else if match {
					matched = true
					break
				} else if len(path) == 0 {
					matched = false
				}
			}
		} else {
			if match, err := filepath.Match(pattern, path[0]); err != nil || !match {
				return false
			}
			matched = true
			path = path[1:]
		}
	}
	if matched && p.dirOnly && !isDir && len(path) == 0 {
		matched = false
	}
	return matched
}

// ignoreMatcher matches a path against a set of patterns ordered by
// increasing priority. The last matching pattern wins.
type ignoreMatcher struct {
	patterns []ignorePattern
}

func newIgnoreMatcher(ps []ignorePattern) *ignoreMatcher {
	return &ignoreMatcher{patterns: ps}
}

// Match reports whether the path should be ignored.
func (m *ignoreMatcher) Match(path []string, isDir bool) bool {
	for i := len(m.patterns) - 1; i >= 0; i-- {
		if match := m.patterns[i].match(path, isDir); match > matchNone {
			return match == matchExclude
		}
	}
	return false
}
