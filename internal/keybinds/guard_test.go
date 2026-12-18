package keybinds_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/keybinds"

	// Every package that declares keybinds, so they all register.
	_ "github.com/charmbracelet/crush/internal/cmd"
)

// TestDefaults loads every keybind in the binary with no config, which
// panics if the declared defaults break a naming rule.
func TestDefaults(t *testing.T) {
	require.NotPanics(t, func() { require.NoError(t, keybinds.Load(nil)) })
	require.NotEmpty(t, keybinds.All())
}

// rawKeysAllowed lists the key.WithKeys literals that are not keybinds,
// as "file:first key". Each is a help-only entry for keys read some other
// way, so rebinding them would do nothing.
var rawKeysAllowed = map[string]bool{
	// Number keys are read by their position on the keyboard.
	"internal/ui/dialog/mode_menu.go:1": true,
	// Quick select is read from the typed digit.
	"internal/ui/dialog/question_single.go:1-9": true,
	// "@" is found in the typed text by completions.
	"internal/ui/model/keys.go:@": true,
}

// TestNoHardcodedKeys keeps keys declared through keybinds.Keybind: it
// fails on a raw key.WithKeys("...") literal under the TUI packages, and
// on a keybinds.Keybind call inside a function, which would register too
// late.
func TestNoHardcodedKeys(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..")
	for _, dir := range []string{"internal/ui", "internal/login", "internal/logout"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			rel, _ := filepath.Rel(root, path)
			checkFile(t, path, filepath.ToSlash(rel))
			return nil
		})
		require.NoError(t, err)
	}
}

func checkFile(t *testing.T, path, rel string) {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, 0)
	require.NoError(t, err)

	alias := map[string]string{}
	for _, imp := range f.Imports {
		p := strings.Trim(imp.Path.Value, `"`)
		name := filepath.Base(p)
		if imp.Name != nil {
			name = imp.Name.Name
		}
		alias[name] = p
	}
	isCall := func(n ast.Node, pkg, fn string) (*ast.CallExpr, bool) {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return nil, false
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != fn {
			return nil, false
		}
		id, ok := sel.X.(*ast.Ident)
		return call, ok && alias[id.Name] == pkg
	}

	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if _, ok := isCall(n, "github.com/charmbracelet/crush/internal/keybinds", "Keybind"); ok {
				t.Errorf("%s: keybinds.Keybind called inside %s; declare it as a package-level var", fset.Position(n.Pos()), fn.Name.Name)
			}
			return true
		})
	}

	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := isCall(n, "charm.land/bubbles/v2/key", "WithKeys")
		if !ok || len(call.Args) == 0 {
			return true
		}
		lit, ok := call.Args[0].(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		if !rawKeysAllowed[rel+":"+strings.Trim(lit.Value, `"`)] {
			t.Errorf("%s: raw key.WithKeys(%s); declare a keybind with keybinds.Keybind instead", fset.Position(call.Pos()), lit.Value)
		}
		return true
	})
}
