package env

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOsEnv_Get(t *testing.T) {
	env := &osEnv{}

	// Test getting an existing environment variable
	t.Setenv("TEST_VAR", "test_value")

	value := env.Get("TEST_VAR")
	require.Equal(t, "test_value", value)

	// Test getting a non-existent environment variable
	value = env.Get("NON_EXISTENT_VAR")
	require.Equal(t, "", value)
}

func TestOsEnv_Env(t *testing.T) {
	env := &osEnv{}

	envVars := env.Env()

	// Environment should not be empty in normal circumstances
	require.NotNil(t, envVars)
	require.Greater(t, len(envVars), 0)

	// Each environment variable should be in key=value format
	for _, envVar := range envVars {
		require.Contains(t, envVar, "=")
	}
}

func TestNewFromMap(t *testing.T) {
	testMap := map[string]string{
		"KEY1": "value1",
		"KEY2": "value2",
	}

	env := NewFromMap(testMap)
	require.NotNil(t, env)
	require.IsType(t, &mapEnv{}, env)
}

func TestMapEnv_Get(t *testing.T) {
	testMap := map[string]string{
		"KEY1": "value1",
		"KEY2": "value2",
	}

	env := NewFromMap(testMap)

	// Test getting existing keys
	require.Equal(t, "value1", env.Get("KEY1"))
	require.Equal(t, "value2", env.Get("KEY2"))

	// Test getting non-existent key
	require.Equal(t, "", env.Get("NON_EXISTENT"))
}

func TestMapEnv_Env(t *testing.T) {
	t.Run("with values", func(t *testing.T) {
		testMap := map[string]string{
			"KEY1": "value1",
			"KEY2": "value2",
		}

		env := NewFromMap(testMap)
		envVars := env.Env()

		require.Len(t, envVars, 2)

		// Convert to map for easier testing (order is not guaranteed)
		envMap := make(map[string]string)
		for _, envVar := range envVars {
			parts := strings.SplitN(envVar, "=", 2)
			require.Len(t, parts, 2)
			envMap[parts[0]] = parts[1]
		}

		require.Equal(t, "value1", envMap["KEY1"])
		require.Equal(t, "value2", envMap["KEY2"])
	})

	t.Run("empty map", func(t *testing.T) {
		env := NewFromMap(map[string]string{})
		envVars := env.Env()
		require.NotNil(t, envVars)
		require.Len(t, envVars, 0)
	})

	t.Run("nil map", func(t *testing.T) {
		env := NewFromMap(nil)
		envVars := env.Env()
		require.NotNil(t, envVars)
		require.Len(t, envVars, 0)
	})
}

func TestMapEnv_GetEmptyValue(t *testing.T) {
	testMap := map[string]string{
		"EMPTY_KEY":  "",
		"NORMAL_KEY": "value",
	}

	env := NewFromMap(testMap)

	// Test that empty values are returned correctly
	require.Equal(t, "", env.Get("EMPTY_KEY"))
	require.Equal(t, "value", env.Get("NORMAL_KEY"))
}

func TestMapEnv_EnvFormat(t *testing.T) {
	testMap := map[string]string{
		"KEY_WITH_EQUALS": "value=with=equals",
		"KEY_WITH_SPACES": "value with spaces",
	}

	env := NewFromMap(testMap)
	envVars := env.Env()

	require.Len(t, envVars, 2)

	// Check that the format is correct even with special characters
	found := make(map[string]bool)
	for _, envVar := range envVars {
		if envVar == "KEY_WITH_EQUALS=value=with=equals" {
			found["equals"] = true
		}
		if envVar == "KEY_WITH_SPACES=value with spaces" {
			found["spaces"] = true
		}
	}

	require.True(t, found["equals"], "Should handle values with equals signs")
	require.True(t, found["spaces"], "Should handle values with spaces")
}

func TestMerge(t *testing.T) {
	t.Parallel()

	base := []string{"A=base", "B=base", "=C:=C:\\"}
	require.Equal(t, []string{"B=base", "=C:=C:\\", "A=over", "D=over"}, Merge(base, map[string]string{"D": "over", "A": "over"}))
	require.Equal(t, []string{"A=base", "B=base", "=C:=C:\\"}, base, "Merge must not modify base")
	require.Equal(t, base, Merge(base, nil))
}

func TestParse(t *testing.T) {
	t.Parallel()

	require.Equal(t, map[string]string{"A": "2", "B": "x=y"}, Parse([]string{"A=1", "B=x=y", "A=2", "=C:=C:\\", "junk"}))
}

// TestMergeFoldCase covers Windows, where Path and PATH are one variable.
func TestMergeFoldCase(t *testing.T) {
	t.Parallel()

	base := []string{"Path=stale", "B=base"}
	require.Equal(t, []string{"B=base", "PATH=fresh"}, merge(base, map[string]string{"PATH": "fresh"}, true))
	require.Equal(t, []string{"Path=stale", "B=base", "PATH=fresh"}, merge(base, map[string]string{"PATH": "fresh"}, false))
}

func TestParseFoldCase(t *testing.T) {
	t.Parallel()

	require.Equal(t, map[string]string{"PATH": "fresh", "B": "1"}, parse([]string{"Path=stale", "B=1", "PATH=fresh"}, true))
	require.Equal(t, map[string]string{"Path": "stale", "PATH": "fresh"}, parse([]string{"Path=stale", "PATH=fresh"}, false))
}

func TestLookupFoldCase(t *testing.T) {
	t.Parallel()

	m := map[string]string{"openai_api_key": "k"}
	v, ok := lookup(m, "OPENAI_API_KEY", true)
	require.True(t, ok)
	require.Equal(t, "k", v)
	_, ok = lookup(m, "OPENAI_API_KEY", false)
	require.False(t, ok)
	_, ok = lookup(m, "OTHER", true)
	require.False(t, ok)
}

// TestLookPath covers finding a program with a PATH other than this
// process's, and not through a relative entry, which would let a project
// stand in its own programs.
func TestLookPath(t *testing.T) {
	name := "crush-test-program"
	file := name
	if runtime.GOOS == "windows" {
		file += ".bat"
	}
	bin, project := t.TempDir(), t.TempDir()
	for _, dir := range []string{bin, project} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, file), nil, 0o755))
	}
	t.Chdir(project)
	path := func(dirs ...string) []string {
		return []string{"PATH=" + strings.Join(dirs, string(filepath.ListSeparator))}
	}

	got, err := LookPath(path(t.TempDir(), bin), name)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(bin, file), got)

	_, err = LookPath(path(".", ""), name)
	require.ErrorIs(t, err, exec.ErrNotFound)

	t.Setenv("PATH", bin)
	_, err = LookPath(path(t.TempDir()), name)
	require.ErrorIs(t, err, exec.ErrNotFound, "found the program with this process's PATH")

	got, err = LookPath(nil, filepath.Join(bin, file))
	require.NoError(t, err)
	require.Equal(t, filepath.Join(bin, file), got)
}
