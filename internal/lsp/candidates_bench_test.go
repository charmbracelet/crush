package lsp

import (
	"fmt"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	powernapconfig "github.com/charmbracelet/x/powernap/pkg/config"
)

// lspBenchSink keeps benchmark results alive so the compiler cannot optimize
// the measured calls away.
var lspBenchSink any

// benchCatalogTypes is a realistic spread of the file types bundled LSP
// servers declare, including plain extensions ("go"), language names
// ("typescript"), and dotted suffixes (".tsx").
var benchCatalogTypes = [][]string{
	{"go"},
	{"typescript", "javascript"},
	{"python"},
	{"rust"},
	{"java"},
	{"c", "cpp"},
	{"lua"},
	{"ruby"},
	{"php"},
	{"d.ts"},
	{".tsx", ".jsx"},
	{"html", "css"},
	{"json"},
	{"yaml"},
	{"toml"},
	{"markdown"},
	{"sh"},
	{"sql"},
	{"kotlin"},
	{"swift"},
	{"dart"},
	{"scala"},
	{"haskell"},
	{"ocaml"},
	{"elixir"},
	{"erlang"},
	{"clojure"},
	{"zig"},
	{"nim"},
	{"r"},
	{"julia"},
	{"perl"},
	{"vue"},
	{"svelte"},
	{"graphql"},
	{"proto"},
	{"terraform"},
	{"dockerfile"},
	{"make"},
	{"cmake"},
	{"nix"},
	{"csharp"},
	{"fsharp"},
	{"solidity"},
	{"tex"},
	{"rst"},
	{"scss"},
	{"sass"},
	{"less"},
	{"elm"},
	{"crystal"},
	{"groovy"},
	{"objective-c"},
	{"coffee"},
	{"handlebars"},
	{"xml"},
	{"protobuf"},
	{"thrift"},
	{"gherkin"},
	{"glsl"},
	{"wgsl"},
	{"cuda"},
	{"matlab"},
	{"fortran"},
	{"pascal"},
	{"ada"},
	{"haxe"},
	{"jsonld"},
	{"geojson"},
}

// syntheticCatalog builds a catalog of n servers resembling the bundled
// powernap catalog: a wide mix of file types, some servers declaring several
// types, and roughly one in seventeen declaring none (the "always" servers).
func syntheticCatalog(n int) map[string]*powernapconfig.ServerConfig {
	servers := make(map[string]*powernapconfig.ServerConfig, n)
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("server-%03d", i)
		if i%17 == 0 {
			servers[name] = &powernapconfig.ServerConfig{Command: name}
			continue
		}
		// Copy the shared type slice so the synthetic servers do not alias
		// each other.
		fileTypes := append([]string(nil), benchCatalogTypes[i%len(benchCatalogTypes)]...)
		if i%5 == 0 {
			fileTypes = append(fileTypes, benchCatalogTypes[(i*7)%len(benchCatalogTypes)]...)
		}
		servers[name] = &powernapconfig.ServerConfig{
			Command:   name,
			FileTypes: fileTypes,
		}
	}
	return servers
}

// benchPaths are representative file paths spanning the common languages plus
// one with no matching server.
var benchPaths = []string{"main.go", "app.ts", "lib.rs", "index.js", "README.md"}

// BenchmarkCandidateIndexForFile measures the indexed lookup Manager.Start uses
// today: one candidateIndex.forFile call over the synthetic catalog.
func BenchmarkCandidateIndexForFile(b *testing.B) {
	idx := buildCandidateIndex(syntheticCatalog(365))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		lspBenchSink = idx.forFile(benchPaths[i%len(benchPaths)])
	}
}

// BenchmarkAllServersScan measures the pre-index baseline: iterating every
// server in the catalog and calling handles for each, which is what
// Manager.Start did before the candidate index.
func BenchmarkAllServersScan(b *testing.B) {
	servers := syntheticCatalog(365)
	const workDir = "/workspace"
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		path := benchPaths[i%len(benchPaths)]
		matched := 0
		for _, server := range servers {
			if handles(server, path, workDir) {
				matched++
			}
		}
		lspBenchSink = matched
	}
}

// BenchmarkCloneLSPDefaults measures cloning the cached catalog, which is what
// NewManager does for every workspace.
func BenchmarkCloneLSPDefaults(b *testing.B) {
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		lspBenchSink = config.CloneLSPDefaults()
	}
}

// BenchmarkLoadDefaults measures building a fresh manager from the embedded
// defaults, the cost CloneLSPDefaults avoids repeating.
func BenchmarkLoadDefaults(b *testing.B) {
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m := powernapconfig.NewManager()
		if err := m.LoadDefaults(); err != nil {
			b.Fatal(err)
		}
		lspBenchSink = m
	}
}
