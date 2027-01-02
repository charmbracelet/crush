package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/permission/testutil"
	"github.com/stretchr/testify/require"
)

func TestDiagnoseMismatch(t *testing.T) {
	t.Parallel()

	t.Run("tabs vs spaces", func(t *testing.T) {
		t.Parallel()
		content := "func main() {\n\tfmt.Println(\"hello\")\n}\n"
		old := "func main() {\n    fmt.Println(\"hello\")\n}"
		hint := diagnoseMismatch(content, old)
		require.NotEmpty(t, hint)
		require.Contains(t, hint, "whitespace-normalized match")
		require.Contains(t, hint, "→")
		require.Contains(t, hint, "lines 1-3")
	})

	t.Run("wrong indent depth", func(t *testing.T) {
		t.Parallel()
		content := "func main() {\n\tif x {\n\t\tfmt.Println(\"deep\")\n\t}\n}\n"
		old := "if x {\n\tfmt.Println(\"deep\")\n}"
		hint := diagnoseMismatch(content, old)
		require.NotEmpty(t, hint)
		require.Contains(t, hint, "→")
	})

	t.Run("completely different text", func(t *testing.T) {
		t.Parallel()
		content := "package main\n\nfunc main() {}\n"
		old := "this text does not exist anywhere in the file at all"
		hint := diagnoseMismatch(content, old)
		require.Empty(t, hint)
	})

	t.Run("partial line match", func(t *testing.T) {
		t.Parallel()
		content := "func foo() {\n\tbar()\n\tbaz()\n}\n"
		old := "func foo() {\n\tbar()\n\tqux()\n}"
		hint := diagnoseMismatch(content, old)
		require.NotEmpty(t, hint)
		require.Contains(t, hint, "Closest match")
	})

	t.Run("visualize whitespace", func(t *testing.T) {
		t.Parallel()
		require.Equal(t, "····code", visualizeWS("    code"))
		require.Equal(t, "→code", visualizeWS("\tcode"))
		require.Equal(t, "→→code", visualizeWS("\t\tcode"))
		require.Equal(t, "code  more", visualizeWS("code  more"))
	})

	t.Run("spaces vs tabs multiline", func(t *testing.T) {
		t.Parallel()
		content := "class Foo:\n\tdef bar(self):\n\t\treturn 42\n"
		old := "class Foo:\n    def bar(self):\n        return 42"
		hint := diagnoseMismatch(content, old)
		require.NotEmpty(t, hint)
		require.Contains(t, hint, "whitespace-normalized match")
		require.Contains(t, hint, "→")
	})

	t.Run("extra trailing space", func(t *testing.T) {
		t.Parallel()
		content := "func main() {\n\tfmt.Println(\"hi\")\n}\n"
		old := "func main() {\n\tfmt.Println(\"hi\") \n}"
		hint := diagnoseMismatch(content, old)
		require.NotEmpty(t, hint)
		require.Contains(t, hint, "whitespace-normalized match")
	})

	t.Run("empty old string", func(t *testing.T) {
		t.Parallel()
		hint := diagnoseMismatch("some content", "")
		require.Empty(t, hint)
	})

	t.Run("normalizeWS", func(t *testing.T) {
		t.Parallel()
		require.Equal(t, "a b c", normalizeWS("a  b\t\tc"))
		require.Equal(t, "hello", normalizeWS("  hello  "))
		require.Equal(t, "", normalizeWS("   "))
	})
}

func TestFindAndReplaceWithDiagnostics(t *testing.T) {
	t.Parallel()

	t.Run("not found includes hint", func(t *testing.T) {
		t.Parallel()
		content := "package main\n\nfunc main() {}\n"
		old := "this does not exist"
		_, _, err := findAndReplace(content, old, "new", false)
		require.Error(t, err)
		require.Contains(t, err.Error(), "old_string not found")
	})

	t.Run("not found replaceAll includes hint", func(t *testing.T) {
		t.Parallel()
		content := "package main\n\nfunc main() {}\n"
		old := "this does not exist"
		_, _, err := findAndReplace(content, old, "new", true)
		require.Error(t, err)
		require.Contains(t, err.Error(), "old_string not found")
	})

	t.Run("exact match still works", func(t *testing.T) {
		t.Parallel()
		content := "func main() {\n\tfmt.Println(\"hello\")\n}\n"
		old := "func main() {\n\tfmt.Println(\"hello\")\n}"
		result, corrected, err := findAndReplace(content, old, "replaced", false)
		require.NoError(t, err)
		require.False(t, corrected)
		require.Equal(t, "replaced\n", result)
	})

	t.Run("fuzzy whitespace match succeeds", func(t *testing.T) {
		t.Parallel()
		content := "func main() {\n\tfmt.Println(\"hello\")\n}\n"
		old := "func main() {\n    fmt.Println(\"hello\")\n}"
		result, corrected, err := findAndReplace(content, old, "func main() {\n    fmt.Println(\"goodbye\")\n}", false)
		require.NoError(t, err)
		require.True(t, corrected)
		require.Equal(t, "func main() {\n\tfmt.Println(\"goodbye\")\n}\n", result)
	})

	t.Run("no hint for totally wrong text", func(t *testing.T) {
		t.Parallel()
		content := "package main\n"
		old := "zzzzz nothing like this"
		_, _, err := findAndReplace(content, old, "x", false)
		require.Error(t, err)
		require.Contains(t, err.Error(), "old_string not found")
		require.NotContains(t, err.Error(), "whitespace-normalized")
		require.NotContains(t, err.Error(), "Closest match")
	})
}

func TestWithWhitespaceNote(t *testing.T) {
	t.Parallel()
	require.Equal(t, "done", withWhitespaceNote("done", false))
	require.Contains(t, withWhitespaceNote("done", true), whitespaceCorrectedNote)
}

func TestApplyEditToContentReportsWhitespaceCorrection(t *testing.T) {
	t.Parallel()

	content := "func main() {\n\tfoo()\n}\n"
	result, corrected, err := applyEditToContent(content, MultiEditOperation{
		OldString: "    foo()",
		NewString: "    bar()",
	})
	require.NoError(t, err)
	require.True(t, corrected)
	require.Equal(t, "func main() {\n\tbar()\n}\n", result)

	result, corrected, err = applyEditToContent(content, MultiEditOperation{
		OldString: "\tfoo()",
		NewString: "\tbar()",
	})
	require.NoError(t, err)
	require.False(t, corrected)
	require.Equal(t, "func main() {\n\tbar()\n}\n", result)
}

func TestLineAtOffset(t *testing.T) {
	t.Parallel()
	lines := []string{"aaa", "bb", "ccccc"}
	require.Equal(t, 0, lineAtOffset(lines, 0))
	require.Equal(t, 0, lineAtOffset(lines, 2))
	require.Equal(t, 1, lineAtOffset(lines, 4))
	require.Equal(t, 2, lineAtOffset(lines, 7))
	require.Equal(t, 2, lineAtOffset(lines, 100))
}

func TestVisualizeWSPreservesInterior(t *testing.T) {
	t.Parallel()
	s := visualizeWS("\t\tif x > 0 {")
	require.True(t, strings.HasPrefix(s, "→→"))
	require.Contains(t, s, "if x > 0 {")
}

func TestNormalizedReplace(t *testing.T) {
	t.Parallel()

	t.Run("tabs to spaces conversion", func(t *testing.T) {
		t.Parallel()
		content := "func main() {\n\tfmt.Println(\"hello\")\n}\n"
		old := "func main() {\n    fmt.Println(\"hello\")\n}"
		new := "func main() {\n    fmt.Println(\"goodbye\")\n}"
		result, ok := normalizedReplace(content, old, new, false)
		require.True(t, ok)
		require.Equal(t, "func main() {\n\tfmt.Println(\"goodbye\")\n}\n", result)
	})

	t.Run("spaces to tabs conversion", func(t *testing.T) {
		t.Parallel()
		content := "func main() {\n    fmt.Println(\"hello\")\n}\n"
		old := "func main() {\n\tfmt.Println(\"hello\")\n}"
		new := "func main() {\n\tfmt.Println(\"goodbye\")\n}"
		result, ok := normalizedReplace(content, old, new, false)
		require.True(t, ok)
		require.Equal(t, "func main() {\n    fmt.Println(\"goodbye\")\n}\n", result)
	})

	t.Run("ambiguous match fails", func(t *testing.T) {
		t.Parallel()
		content := "func a() {\n\tfoo()\n}\nfunc b() {\n\tfoo()\n}\n"
		old := "func x() {\n    foo()\n}"
		new := "func x() {\n    bar()\n}"
		_, ok := normalizedReplace(content, old, new, false)
		require.False(t, ok)
	})

	t.Run("replaceAll with multiple matches", func(t *testing.T) {
		t.Parallel()
		content := "func a() {\n\tfoo()\n}\nfunc b() {\n\tfoo()\n}\n"
		old := "    foo()"
		new := "    bar()"
		result, ok := normalizedReplace(content, old, new, true)
		require.True(t, ok)
		require.Equal(t, "func a() {\n\tbar()\n}\nfunc b() {\n\tbar()\n}\n", result)
	})

	t.Run("partial line match rejected", func(t *testing.T) {
		t.Parallel()
		// The pattern starts mid-line, so replacing at line granularity would
		// discard "func a() " and "func b() ".
		content := "func a() {\n\tfoo()\n}\nfunc b() {\n\tfoo()\n}\n"
		old := "{\n    foo()\n}"
		new := "{\n    bar()\n}"
		_, ok := normalizedReplace(content, old, new, true)
		require.False(t, ok)
	})

	t.Run("surrounding text on the line is preserved", func(t *testing.T) {
		t.Parallel()
		content := "before foo = 1 after\n"
		_, ok := normalizedReplace(content, "foo  =  1", "foo  =  2", false)
		require.False(t, ok)
	})

	t.Run("repeated matches on one line rejected", func(t *testing.T) {
		t.Parallel()
		content := "a  b   c   a  b\n"
		_, ok := normalizedReplace(content, "a b", "Z", true)
		require.False(t, ok)
	})

	t.Run("no match returns false", func(t *testing.T) {
		t.Parallel()
		content := "package main\n"
		old := "does not exist"
		new := "replacement"
		_, ok := normalizedReplace(content, old, new, false)
		require.False(t, ok)
	})

	t.Run("same indent unit but wrong depth", func(t *testing.T) {
		t.Parallel()
		content := "func main() {\n\tif ok {\n\t\told()\n\t}\n}\n"
		old := "if ok {\n\told()\n}"
		new := "if ok {\n\tnew()\n}"
		result, ok := normalizedReplace(content, old, new, false)
		require.True(t, ok)
		require.Equal(t, "func main() {\n\tif ok {\n\t\tnew()\n\t}\n}\n", result)
	})

	t.Run("unindented old string in indented context", func(t *testing.T) {
		t.Parallel()
		content := "func f() {\n\tfoo := 1\n\tbar := 2\n}\n"
		result, ok := normalizedReplace(content, "foo :=  1", "foo := 99", false)
		require.True(t, ok)
		require.Equal(t, "func f() {\n\tfoo := 99\n\tbar := 2\n}\n", result)
	})

	t.Run("deep indentation preserved", func(t *testing.T) {
		t.Parallel()
		content := "func main() {\n\tif x {\n\t\tif y {\n\t\t\tfoo()\n\t\t}\n\t}\n}\n"
		old := "if x {\n    if y {\n        foo()\n    }\n}"
		new := "if x {\n    if y {\n        bar()\n    }\n}"
		result, ok := normalizedReplace(content, old, new, false)
		require.True(t, ok)
		require.Contains(t, result, "\t\t\tbar()")
	})
}

func TestAdaptIndentation(t *testing.T) {
	t.Parallel()

	t.Run("spaces to tabs", func(t *testing.T) {
		t.Parallel()
		actual := "func main() {\n\tfmt.Println(\"hello\")\n}"
		old := "func main() {\n    fmt.Println(\"hello\")\n}"
		new := "func main() {\n    fmt.Println(\"goodbye\")\n}"
		result := adaptIndentation(actual, old, new, "\t")
		require.Equal(t, "func main() {\n\tfmt.Println(\"goodbye\")\n}", result)
	})

	t.Run("tabs to spaces", func(t *testing.T) {
		t.Parallel()
		actual := "func main() {\n    fmt.Println(\"hello\")\n}"
		old := "func main() {\n\tfmt.Println(\"hello\")\n}"
		new := "func main() {\n\tfmt.Println(\"goodbye\")\n}"
		result := adaptIndentation(actual, old, new, "    ")
		require.Equal(t, "func main() {\n    fmt.Println(\"goodbye\")\n}", result)
	})

	t.Run("same style unchanged", func(t *testing.T) {
		t.Parallel()
		actual := "func main() {\n\tfmt.Println(\"hello\")\n}"
		old := "func main() {\n\tfmt.Println(\"hello\")\n}"
		new := "func main() {\n\tfmt.Println(\"goodbye\")\n}"
		result := adaptIndentation(actual, old, new, "\t")
		require.Equal(t, new, result)
	})

	t.Run("same style shifted deeper", func(t *testing.T) {
		t.Parallel()
		actual := "\tif ok {\n\t\told()\n\t}"
		old := "if ok {\n\told()\n}"
		new := "if ok {\n\tnew()\n}"
		result := adaptIndentation(actual, old, new, "\t")
		require.Equal(t, "\tif ok {\n\t\tnew()\n\t}", result)
	})

	t.Run("same style shifted shallower", func(t *testing.T) {
		t.Parallel()
		actual := "\tif ok {\n\t\told()\n\t}"
		old := "\t\tif ok {\n\t\t\told()\n\t\t}"
		new := "\t\tif ok {\n\t\t\tnew()\n\t\t}"
		result := adaptIndentation(actual, old, new, "\t")
		require.Equal(t, "\tif ok {\n\t\tnew()\n\t}", result)
	})

	t.Run("unindented old string uses new string style", func(t *testing.T) {
		t.Parallel()
		actual := "\tif ok {\n\t\told()\n\t}"
		old := "if ok { old() }"
		new := "if ok {\n    new()\n}"
		result := adaptIndentation(actual, old, new, "\t")
		require.Equal(t, "\tif ok {\n\t\tnew()\n\t}", result)
	})

	t.Run("2-space to 4-space", func(t *testing.T) {
		t.Parallel()
		actual := "func main() {\n    fmt.Println(\"hello\")\n}"
		old := "func main() {\n  fmt.Println(\"hello\")\n}"
		new := "func main() {\n  fmt.Println(\"goodbye\")\n}"
		result := adaptIndentation(actual, old, new, "    ")
		require.Equal(t, "func main() {\n    fmt.Println(\"goodbye\")\n}", result)
	})
}

func TestDetectIndentUnit(t *testing.T) {
	t.Parallel()

	t.Run("tabs", func(t *testing.T) {
		t.Parallel()
		lines := []string{"func main() {", "\tfmt.Println()", "}"}
		require.Equal(t, "\t", detectIndentUnit(lines))
	})

	t.Run("4 spaces", func(t *testing.T) {
		t.Parallel()
		lines := []string{"func main() {", "    fmt.Println()", "}"}
		require.Equal(t, "    ", detectIndentUnit(lines))
	})

	t.Run("2 spaces", func(t *testing.T) {
		t.Parallel()
		lines := []string{"func main() {", "  fmt.Println()", "}"}
		require.Equal(t, "  ", detectIndentUnit(lines))
	})

	t.Run("mixed uses minimum", func(t *testing.T) {
		t.Parallel()
		lines := []string{"func main() {", "  x()", "    y()", "}"}
		require.Equal(t, "  ", detectIndentUnit(lines))
	})

	t.Run("no indentation", func(t *testing.T) {
		t.Parallel()
		lines := []string{"package main", "func main() {}"}
		require.Equal(t, "", detectIndentUnit(lines))
	})
}

// A match found only after normalizing whitespace is written back with the
// nesting new has, whatever style or base indentation the caller used.
func TestNormalizedReplaceKeepsNestedIndentation(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct{ name, content, old, new, want string }{
		{
			"same indentation, unit wider than the base",
			"def f(p):\n    for x in p:\n        a() \n        b()\n",
			"        a()\n        b()",
			"        a()\n        if x:\n            b()",
			"def f(p):\n    for x in p:\n        a()\n        if x:\n            b()\n",
		},
		{
			"spaces for a tab file, two levels deep",
			"class A:\n\tdef f(self):\n\t\ta()\n\t\tb()\n",
			"        a()\n        b()",
			"        a()\n        if x:\n            b()",
			"class A:\n\tdef f(self):\n\t\ta()\n\t\tif x:\n\t\t\tb()\n",
		},
		{
			"one level too deep",
			"a:\n  b: 1\n  c: 1\n",
			"    b: 1\n    c: 1",
			"    b: 2\n    c:\n      d: 1",
			"a:\n  b: 2\n  c:\n    d: 1\n",
		},
		{
			"one level too shallow",
			"a:\n  b:\n    c: 1\n    d: 1\n",
			"  c: 1\n  d: 1",
			"  c: 1\n  d:\n    e: 1",
			"a:\n  b:\n    c: 1\n    d:\n      e: 1\n",
		},
		{
			"dedent past the base",
			"class A:\n    def f(self):\n        a()\n        b()\n",
			"            a()\n            b()",
			"            a()\n        def g(self):\n            b()",
			"class A:\n    def f(self):\n        a()\n    def g(self):\n        b()\n",
		},
		{
			"dedent past the start of the line",
			"a()\nif x:\n\tb()\n", "    a()", "a()\n    c()", "a()\nc()\nif x:\n\tb()\n",
		},
		{
			"no indentation in old",
			"var x =  1\nfunc f() {\n\ta()\n}\n",
			"var x = 1",
			"func g() {\n    b()\n}",
			"func g() {\n\tb()\n}\nfunc f() {\n\ta()\n}\n",
		},
		{
			"comment block in a tab file",
			"function f() {\n\treturn 1\n}\n",
			"function f() {\n    return 1\n}",
			"/**\n * Doc\n */\nfunction f() {\n    return 2\n}",
			"/**\n * Doc\n */\nfunction f() {\n\treturn 2\n}\n",
		},
		{
			"comment block in the file",
			"/**\n * Top\n */\nfunction f() {\n    return  1\n}\n",
			"function f() {\n  return 1\n}",
			"function f() {\n  if (a) {\n    return 2\n  }\n}",
			"/**\n * Top\n */\nfunction f() {\n    if (a) {\n        return 2\n    }\n}\n",
		},
		{
			"aligned continuation",
			"func f() {\n\tx := g(a,  b)\n}\n",
			"    x := g(a, b)",
			"    x := g(a,\n           b)\n    if y {\n        z()\n    }",
			"func f() {\n\tx := g(a,\n\t\t   b)\n\tif y {\n\t\tz()\n\t}\n}\n",
		},
		{
			"aligned continuation, right as it is",
			"def f():\n    x =  1\n",
			"    x = 1",
			"    x = (1 +\n         2)\n    y = 3",
			"def f():\n    x = (1 +\n         2)\n    y = 3\n",
		},
		{
			"narrow continuation, right as it is",
			"def f():\n    x =  1\n",
			"    x = 1",
			"    x = a + \\\n      b",
			"def f():\n    x = a + \\\n      b\n",
		},
		{
			"alignment ahead of the first nested line",
			"x =  1\nif a:\n\ty()\n",
			"x = 1",
			"x = g(a,\n      b)\nif c:\n    z()",
			"x = g(a,\n\t  b)\nif c:\n\tz()\nif a:\n\ty()\n",
		},
		{
			"two levels at once",
			"def f():\n\tx =  1\n",
			"    x = 1",
			"    x = g(\n            a)",
			"def f():\n\tx = g(\n\t\t\ta)\n",
		},
		{
			"comment block past a dedent",
			"class A {\n\tf() {\n\t\ta()\n\t\tb()\n",
			"        a()\n        b()",
			"        a()\n    }\n    /**\n     * Doc\n     */\n    g() {\n        b()",
			"class A {\n\tf() {\n\t\ta()\n\t}\n\t/**\n\t * Doc\n\t */\n\tg() {\n\t\tb()\n",
		},
		{
			"dedent of two levels in old",
			"class A:\n\tdef f(self):\n\t\tif x:\n\t\t\treturn 1\n\tdef g(self):\n\t\tpass\n",
			"            return 1\n    def g(self):",
			"            return 2\n    def g(self):",
			"class A:\n\tdef f(self):\n\t\tif x:\n\t\t\treturn 2\n\tdef g(self):\n\t\tpass\n",
		},
		{
			"dedent of two levels in new",
			"def f():\n\tif x:\n\t\tif y:\n\t\t\treturn 1\n",
			"            return 1",
			"            return 1\n    y = 2",
			"def f():\n\tif x:\n\t\tif y:\n\t\t\treturn 1\n\ty = 2\n",
		},
		{
			"old starts on an aligned line",
			"{\n  g();\n     return status;\n}\n",
			"       return status;\n  }",
			"       return 0;\n  }",
			"{\n  g();\n     return 0;\n}\n",
		},
		{
			"only a comment block in the file",
			"/**\n * Top\n */\nx =  1\n",
			"x = 1",
			"if (a) {\n    x = 1\n}",
			"/**\n * Top\n */\nif (a) {\n    x = 1\n}\n",
		},
		{
			"wide alignment after tabs",
			"void f() {\n  a(1,  2);\n}\n",
			"\ta(1, 2);",
			"\ta(1,\n\t      2);",
			"void f() {\n  a(1,\n        2);\n}\n",
		},
		{
			"alignment after the first nested line",
			"x =  1\nif a:\n\ty()\n",
			"x = 1",
			"if c:\n    z()\nx = g(a,\n      b)",
			"if c:\n\tz()\nx = g(a,\n\t  b)\nif a:\n\ty()\n",
		},
		{
			"alignment ahead of two columns",
			"x =  1\nif a:\n\ty()\n",
			"x = 1",
			"x = (a,\n     b)\nif c:\n  z()",
			"x = (a,\n\t\t b)\nif c:\n\tz()\nif a:\n\ty()\n",
		},
		{
			"alignment ahead of eight columns",
			"x =  1\nif a:\n\ty()\n",
			"x = 1",
			"x = g(a,\n      b)\nif c:\n        z()",
			"x = g(a,\n      b)\nif c:\n\tz()\nif a:\n\ty()\n",
		},
		{
			"blank line with spaces in the file",
			"def f():\n    x =  1\n    \n    y = 2\n",
			"    x = 1\n\n    y = 2",
			"    x = a + \\\n      b\n\n    y = 2",
			"def f():\n    x = a + \\\n      b\n\n    y = 2\n",
		},
		{
			"one indentation in old for two in the file",
			"if a {\n\tb()\n\t\tc()\n}\n",
			"  b()\n  c()",
			"  b()\n  d()",
			"if a {\n\tb()\n\td()\n}\n",
		},
		{
			"code after the end of a comment block",
			"/**\n * Adds. \n */\nfunction f() {\n  return 1\n}\n",
			" * Adds.\n */",
			" * Adds two.\n */\nfunction g() {}",
			"/**\n * Adds two.\n */\nfunction g() {}\nfunction f() {\n  return 1\n}\n",
		},
		{
			"code after an aligned line, with tabs",
			"void f() {\n  a(1,\n    2);\n}\n",
			"\t  2);",
			"\t  2);\n\tb();",
			"void f() {\n  a(1,\n    2);\n  b();\n}\n",
		},
		{
			"old nests what the file has level",
			"def f():\n    a()\n    b()\n",
			"  a()\n    b()",
			"  if x:\n    a()\n    b()",
			"def f():\n    if x:\n        a()\n        b()\n",
		},
		{
			"old starts after the indentation",
			"func f() {\n\ta()\n\tb()\n}\n",
			"a()\n    b()",
			"a()\n    c()",
			"func f() {\n\ta()\n\tc()\n}\n",
		},
		{
			"only indentation is a dereference",
			"{\n    *p = 1;\n}\nx =  1\n",
			"x = 1",
			"if (a) {\n  x = 1\n}",
			"{\n    *p = 1;\n}\nif (a) {\n    x = 1\n}\n",
		},
		{
			"aligned line that the file indents",
			"void f() {\n\ta(1,\n\t\t2);\n}\n",
			"\t  2);",
			"\t  2);\n\tb();",
			"void f() {\n\ta(1,\n\t\t2);\n\t\tb();\n}\n",
		},
		{
			"three columns, with one alignment to four",
			"x =  1\nif a:\n\ty()\n",
			"x = 1",
			"if c:\n   a()\n   b()\n   d()\nx = (e,\n    f)",
			"if c:\n\ta()\n\tb()\n\td()\nx = (e,\n\t f)\nif a:\n\ty()\n",
		},
		{
			"old has a line one column off",
			"def f():\n    a()\n    b()\n",
			"  a()\n   b()",
			"  a()\n   b()\n  if x:\n    c()",
			"def f():\n    a()\n    b()\n    if x:\n        c()\n",
		},
		{
			"alignment after tabs",
			"void f() {\n  a(1,  2);\n}\n", "\ta(1, 2);", "\ta(1,\n\t  2);\n\t\tb();", "void f() {\n  a(1,\n    2);\n    b();\n}\n",
		},
		{
			"one tab line among spaces",
			"func f() {\n\ta()\n\tb()\n}\n",
			"    a()\n    b()",
			"    a()\n\tif x {\n        b()\n\t}",
			"func f() {\n\ta()\n\tif x {\n\t\tb()\n\t}\n}\n",
		},
		{
			"blank lines",
			"func f() {\n\ta()\n}\n", "    a() ", "    a()\n\n    if x {\n\n        b()\n    }", "func f() {\n\ta()\n\n\tif x {\n\n\t\tb()\n\t}\n}\n",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, ok := normalizedReplace(tt.content, tt.old, tt.new, false)
			require.True(t, ok)
			require.Equal(t, tt.want, got)
		})
	}

	t.Run("every match at its own depth", func(t *testing.T) {
		t.Parallel()

		got, ok := normalizedReplace("x(1,  2)\nfunc f() {\n\tx(1,  2)\n}\n", "x(1, 2)", "if y {\n    x(1, 2)\n}", true)
		require.True(t, ok)
		require.Equal(t, "if y {\n\tx(1, 2)\n}\nfunc f() {\n\tif y {\n\t\tx(1, 2)\n\t}\n}\n", got)
	})
}

// The same through the edit tool, with a batch and Windows line endings.
func TestEditKeepsNestedIndentation(t *testing.T) {
	t.Parallel()

	for _, newline := range []string{"\n", "\r\n"} {
		dir := t.TempDir()
		path := filepath.Join(dir, "a.py")
		lines := func(s string) string { return strings.ReplaceAll(s, "\n", newline) }
		require.NoError(t, os.WriteFile(path, []byte(lines("def f():\n\tif a:\n\t\tb()\n\t\tc()\n")), 0o644))
		tool := NewEditTool(nil, &testutil.MockPermissionService{}, &mockHistoryService{}, mockFileTrackerService{}, dir)
		input, err := json.Marshal(EditParams{FilePath: path, Edits: []MultiEditOperation{
			{OldString: "        b()\n        c()", NewString: "        b()\n        if x:\n            c()"},
			{OldString: "    if a:", NewString: "    while a:"},
		}})
		require.NoError(t, err)
		ctx := context.WithValue(t.Context(), SessionIDContextKey, "session")
		resp, err := tool.Run(ctx, fantasy.ToolCall{ID: "call", Name: EditToolName, Input: string(input)})
		require.NoError(t, err)
		require.False(t, resp.IsError, resp.Content)
		got, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, lines("def f():\n\twhile a:\n\t\tb()\n\t\tif x:\n\t\t\tc()\n"), string(got))
	}
}

func TestNormalizedReplaceTrailingNewlineAmbiguity(t *testing.T) {
	t.Parallel()

	content := "def outer():\n    val = 10\n    return val\n    if True:\n        val = 10\n        return val\n"

	got, ok := normalizedReplace(
		content,
		"      val = 10\n      return val\n",
		"      val = 99\n      return val\n",
		false,
	)
	require.False(t, ok, "expected ambiguous match to be rejected, got:\n%s", got)

	got, ok = normalizedReplace(
		"a\n  b\n  c\nd\n",
		" b\n c\n",
		" x\n y\n",
		false,
	)
	require.True(t, ok)
	require.Equal(t, "a\n  x\n  y\nd\n", got)
}
