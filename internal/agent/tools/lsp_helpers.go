package tools

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/charmbracelet/crush/internal/filepathext"
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/x/powernap/pkg/lsp/protocol"
)

// resolvedSymbol holds the result of resolving a symbol name to an LSP position.
type resolvedSymbol struct {
	client *lsp.Client
	path   string
	line   int
	char   int
}

// resolveSymbol greps for a symbol name, triggers lazy LSP startup, and
// returns the first match position that a running LSP client confirms
// is a valid identifier. Matches inside comments or strings are skipped
// automatically because the LSP will reject them.
func resolveSymbol(ctx context.Context, lspManager *lsp.Manager, root fsext.Root, symbol, path string) (*resolvedSymbol, error) {
	results, err := resolveSymbolResults(ctx, lspManager, root, symbol, path)
	if err != nil {
		return nil, err
	}

	// Try each candidate until the LSP confirms it's a real identifier.
	// This filters out grep matches in comments, strings, or partial
	// identifiers that slipped past the word-boundary filter.
	for _, r := range results {
		_, err := r.client.Definition(ctx, r.path, r.line, r.char)
		if err == nil || !isNoIdentifierError(err) {
			return r, nil
		}
	}
	// All candidates were rejected by the LSP; return the first one
	// so the caller gets a meaningful error from their own LSP call.
	return results[0], nil
}

// resolveSymbolResults greps for a symbol below path, resolved against the
// working directory root, and returns all viable {client, path, position}
// tuples. Callers that need just one match (definition, rename, call
// hierarchy) use resolveSymbol; callers that want to iterate all matches
// (references) use this directly.
func resolveSymbolResults(ctx context.Context, lspManager *lsp.Manager, root fsext.Root, symbol, path string) ([]*resolvedSymbol, error) {
	searchPath := filepathext.SmartJoin(root.Lexical, cmp.Or(path, root.Lexical))
	// Like grep, resolve symlinks so a link inside the project cannot lead the search outside it.
	realPath, inside := root.Resolve(searchPath)
	if !inside {
		return nil, fmt.Errorf("path %s is outside the working directory", searchPath)
	}
	lspManager.Start(ctx, searchPath)

	// Use word boundaries to avoid matching inside larger identifiers
	// (e.g. "Bar" inside "myBar"). The symbol is already QuoteMeta'd
	// so dots and other regex metacharacters are escaped.
	pattern := `\b` + regexp.QuoteMeta(symbol) + `\b`
	matches, _, err := searchFiles(ctx, pattern, realPath, "", 100)
	if err != nil {
		return nil, fmt.Errorf("failed to search for symbol: %w", err)
	}
	if len(matches) == 0 {
		return nil, fmt.Errorf("symbol '%s' not found in grep results", symbol)
	}

	searched := fsext.Root{Lexical: searchPath, Physical: realPath}
	var results []*resolvedSymbol
	for _, match := range matches {
		absPath := searched.Rebase(match.path)
		client := findLSPClient(lspManager, absPath)
		if client == nil {
			continue
		}

		results = append(results, &resolvedSymbol{
			client: client,
			path:   absPath,
			line:   match.lineNum,
			char:   match.charNum + getSymbolOffset(symbol),
		})
	}

	if len(results) == 0 {
		return nil, fmt.Errorf("no LSP client handles any file matching '%s'", symbol)
	}
	return results, nil
}

// findLSPClient returns the LSP client that best handles the given file path.
//
// Selection is by match score rather than iteration order: a catch-all server
// (one with no configured FileTypes) matches every file, so first-match would
// hand it files that a more specific server should own, and which server won
// depended on map ordering.
func findLSPClient(lspManager *lsp.Manager, filePath string) *lsp.Client {
	if abs, err := filepath.Abs(filePath); err == nil {
		filePath = abs
	}
	return lspManager.BestClientFor(filePath)
}

// isNoIdentifierError checks if an error indicates the grep match was not
// actually an identifier (e.g., matched inside a comment or string).
func isNoIdentifierError(err error) bool {
	return err != nil && strings.Contains(err.Error(), "no identifier found")
}

// getSymbolOffset returns the character offset to the actual symbol name
// in a qualified symbol (e.g., "Bar" in "foo.Bar" or "method" in "Class::method").
func getSymbolOffset(symbol string) int {
	if idx := strings.LastIndex(symbol, "::"); idx != -1 {
		return idx + 2
	}
	if idx := strings.LastIndex(symbol, "."); idx != -1 {
		return idx + 1
	}
	if idx := strings.LastIndex(symbol, "\\"); idx != -1 {
		return idx + 1
	}
	return 0
}

// cleanupLocations deduplicates and sorts a slice of LSP locations.
func cleanupLocations(locations []protocol.Location) []protocol.Location {
	slices.SortFunc(locations, func(a, b protocol.Location) int {
		if a.URI != b.URI {
			return strings.Compare(string(a.URI), string(b.URI))
		}
		if a.Range.Start.Line != b.Range.Start.Line {
			return cmp.Compare(a.Range.Start.Line, b.Range.Start.Line)
		}
		return cmp.Compare(a.Range.Start.Character, b.Range.Start.Character)
	})
	return slices.CompactFunc(locations, func(a, b protocol.Location) bool {
		return a.URI == b.URI &&
			a.Range.Start.Line == b.Range.Start.Line &&
			a.Range.Start.Character == b.Range.Start.Character
	})
}
