// Package pathrank orders file paths by how well they match a query. The
// completions popup and the server's file search share it, so it depends on
// neither.
package pathrank

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/sahilm/fuzzy"
)

const (
	tierExactName = iota
	tierPrefixName
	tierPathSegment
	tierFallback
)

type namePriorityRule struct {
	tier  int
	match func(pathLower, baseLower, stemLower, queryLower string) bool
}

var namePriorityRules = []namePriorityRule{
	{
		tier: tierExactName,
		match: func(_ string, baseLower, stemLower, queryLower string) bool {
			return baseLower == queryLower || stemLower == queryLower
		},
	},
	{
		tier: tierPrefixName,
		match: func(_ string, baseLower, _ string, queryLower string) bool {
			return strings.HasPrefix(baseLower, queryLower)
		},
	},
	{
		tier: tierPathSegment,
		match: func(pathLower, _ string, _ string, queryLower string) bool {
			return hasPathSegment(pathLower, queryLower)
		},
	},
}

// Match returns the paths that match query, in the order the completions
// popup lists them. As there, the slash that marks a folder is not matched.
func Match(query string, paths []string) []string {
	matches := Rank(query, pathSource(paths))
	matched := make([]string, len(matches))
	for i, match := range matches {
		matched[i] = paths[match.Index]
	}
	return matched
}

// pathSource implements [fuzzy.Source] for paths.
type pathSource []string

func (p pathSource) String(i int) string { return strings.TrimSuffix(p[i], "/") }
func (p pathSource) Len() int            { return len(p) }

// Rank returns the matches of query in items, best first.
func Rank(query string, items fuzzy.Source) []fuzzy.Match {
	matches := fuzzy.FindFrom(query, items)

	// Rank each match once up front rather than inside the comparator.
	type rankedMatch struct {
		match fuzzy.Match
		tier  int
	}
	queryLower := strings.ToLower(strings.TrimSpace(query))
	ranked := make([]rankedMatch, len(matches))
	for i, match := range matches {
		ranked[i] = rankedMatch{match: match, tier: Tier(match.Str, queryLower)}
	}
	// Stable, so fuzzy score order is kept within a tier.
	slices.SortStableFunc(ranked, func(a, b rankedMatch) int {
		return a.tier - b.tier
	})
	for i, r := range ranked {
		matches[i] = r.match
	}
	return matches
}

// Tier returns how well the name of path matches queryLower; lower is better.
func Tier(path, queryLower string) int {
	if queryLower == "" {
		return tierFallback
	}

	pathLower := strings.ToLower(path)
	baseLower := strings.ToLower(filepath.Base(strings.ReplaceAll(path, `\`, `/`)))
	stemLower := strings.TrimSuffix(baseLower, filepath.Ext(baseLower))
	for _, rule := range namePriorityRules {
		if rule.match(pathLower, baseLower, stemLower, queryLower) {
			return rule.tier
		}
	}
	return tierFallback
}

// hasPathSegment reports whether queryLower is one of the '/' or '\'
// separated segments of pathLower. Empty segments never match.
func hasPathSegment(pathLower, queryLower string) bool {
	if queryLower == "" {
		return false
	}
	for rest := pathLower; ; {
		i := strings.IndexAny(rest, `/\`)
		seg := rest
		if i >= 0 {
			seg = rest[:i]
		}
		if seg == queryLower {
			return true
		}
		if i < 0 {
			return false
		}
		rest = rest[i+1:]
	}
}
