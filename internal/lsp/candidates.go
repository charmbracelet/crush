package lsp

import (
	"path/filepath"
	"strings"

	powernapconfig "github.com/charmbracelet/x/powernap/pkg/config"
	powernap "github.com/charmbracelet/x/powernap/pkg/lsp"
)

// candidateIndex narrows the set of LSP servers considered for a file to the
// ones whose configured file types could match it. The bundled catalog has
// hundreds of servers, and Manager.Start previously iterated all of them,
// spawning a goroutine each, on every read, edit, and write. Indexing by file
// extension and detected language keeps that work proportional to the handful
// of servers relevant to the file.
type candidateIndex struct {
	// bySuffix maps a lowercased ".ext" suffix to the servers declaring a
	// file type that matches it.
	bySuffix map[string][]string
	// byKind maps a declared file type to the servers using it, for the
	// exact language-kind comparison in handlesFiletype.
	byKind map[string][]string
	// always lists servers with no declared file types, which handle
	// everything.
	always []string
}

// buildCandidateIndex indexes servers by the file types they declare.
func buildCandidateIndex(servers map[string]*powernapconfig.ServerConfig) *candidateIndex {
	idx := &candidateIndex{
		bySuffix: make(map[string][]string),
		byKind:   make(map[string][]string),
	}
	for name, server := range servers {
		if len(server.FileTypes) == 0 {
			idx.always = append(idx.always, name)
			continue
		}
		for _, filetype := range server.FileTypes {
			suffix := strings.ToLower(filetype)
			if !strings.HasPrefix(suffix, ".") {
				suffix = "." + suffix
			}
			idx.bySuffix[suffix] = append(idx.bySuffix[suffix], name)
			// handlesFiletype also matches a server whose declared file
			// type equals the detected language kind verbatim.
			if !strings.HasPrefix(filetype, ".") {
				idx.byKind[filetype] = append(idx.byKind[filetype], name)
			}
		}
	}
	return idx
}

// forFile returns the servers that could possibly handle filePath. It is a
// superset of the servers handles() accepts; startServer re-checks the exact
// file type and root markers, so false positives are harmless while a false
// negative would skip a valid server.
func (idx *candidateIndex) forFile(filePath string) []string {
	if idx == nil {
		return nil
	}
	seen := make(map[string]struct{})
	var names []string
	add := func(candidates []string) {
		for _, name := range candidates {
			if _, ok := seen[name]; ok {
				continue
			}
			seen[name] = struct{}{}
			names = append(names, name)
		}
	}

	add(idx.always)
	add(idx.byKind[string(powernap.DetectLanguage(filePath))])

	// Every dot-delimited suffix of the base name, e.g. "foo.d.ts" yields
	// ".d.ts" and ".ts".
	base := strings.ToLower(filepath.Base(filePath))
	for i := 0; i < len(base); i++ {
		if base[i] == '.' {
			add(idx.bySuffix[base[i:]])
		}
	}
	return names
}
