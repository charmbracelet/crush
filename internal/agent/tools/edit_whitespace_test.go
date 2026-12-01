package tools

import (
	"testing"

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

func TestNormalizedReplaceReportsWhitespaceCorrection(t *testing.T) {
	t.Parallel()

	content := "func main() {\n\tfoo()\n}\n"
	result, corrected := normalizedReplace(content, "    foo()", "    bar()", false)
	require.True(t, corrected)
	require.Equal(t, "func main() {\n\tbar()\n}\n", result)
}
