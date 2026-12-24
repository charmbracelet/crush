package tools

import (
	"path/filepath"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The shell expands braces and globs after the safe list has judged the
// command, so neither may supply a flag the policy never saw.
func TestSafeCommandsIn_Expansion(t *testing.T) {
	t.Parallel()

	for command, want := range map[string]bool{
		"git log {--output=x,-1}":    false,
		"git grep {-Osh,-e} TODO":    false,
		"git log {a..c}":             false,
		"git grep -e TODO *":         false,
		"git grep [-]O* TODO":        false,
		"git grep -[O]sh TODO":       false,
		"git log *.go":               false,
		`git grep ""* TODO`:          false,
		"git config --get *":         false,
		"timeout 5* ls":              false,
		"git grep -e -- -Osh TODO":   false,
		"git grep -e -- * TODO":      false,
		"git log -n 5 -- *.go":       true,
		"git log -- *.go":            true,
		"git grep -Lf x":             false,
		"ls internal/{agent,ui}":     true,
		"echo {1..5}":                true,
		"{ls,rm} x":                  false,
		"timeout 5 ls *.go":          true,
		"timeout {5,rm} ls":          false,
		"git log -5 -- src/{a,b}.go": true,
		"git diff --stat -- main.go": true,
		"git log src/*.go":           true,
		"git grep 'foo*' -- '*.go'":  true,
		"git show stash@{0}":         true,
		"git log @{u}":               true,
		"ls *":                       true,
		"git grep -e '{a,b}' x":      true,
	} {
		_, ok := safeCommandsIn(command, "", nil)
		assert.Equal(t, want, ok, command)
	}
}

// Read-only git must stay inside the project and run no signature program.
func TestSafeCommandsIn_GitReach(t *testing.T) {
	t.Parallel()

	// An absolute path of this system, as /work is not one on Windows.
	work, err := filepath.Abs("/work")
	require.NoError(t, err)
	work = filepath.ToSlash(work)

	for command, want := range map[string]bool{
		"git diff --no-index a b":                  false,
		"git diff /dev/null /etc/passwd":           false,
		"git diff -- ../secret":                    false,
		"git diff ~/secret x":                      false,
		"git diff main..feature -- src/a.go":       true,
		"git diff HEAD~1 HEAD":                     true,
		"git diff " + work + "/proj/a.go":          true,
		"git diff " + work + "/proj/../other/a.go": false,
		"git diff " + work + "/project2/a.go":      false,
		"git diff HEAD:a.go b.go":                  true,
		"git log --grep=signature":                 true,
		"git log -S'signature'":                    true,
		"git blame -L/Start/,+10 a.go":             true,
		"git grep -LOsh x":                         false,
		"git blame --contents=/etc/passwd a":       false,
		"git blame --ignore-revs-file=/x a":        false,
		"git blame -S /x a":                        false,
		"git blame -L 1,5 a.go":                    true,
		"git grep -f /etc/passwd":                  false,
		"git grep --no-index x /etc":               false,
		"git grep -n TODO":                         true,
		"git log --show-signature":                 false,
		"git log --format=%GG":                     false,
		"git log --pretty=format:%h-%+GK":          false,
		"git branch --format=%(signature:key)":     false,
		"git log --format=%h -S needle":            true,
		"date -f /etc/passwd":                      false,
		"printenv":                                 false,
	} {
		_, ok := safeCommandsIn(command, filepath.FromSlash(work+"/proj"), nil)
		assert.Equal(t, want, ok, command)
	}
}

func TestBashGrantKey_Expansion(t *testing.T) {
	t.Parallel()

	for _, command := range []string{"git grep * TODO", "git b* run make", "git {bisect,run} x", "git --git-dir=evil status"} {
		assert.Equal(t, command, bashGrantKey(command, false))
	}
	for command, want := range map[string]string{
		"git commit -m 'fix *'": "git",
		"git add src/*.go":      "git",
		"wc -l *.go":            "wc",
		"grep -n foo {a,b}.go":  "grep",
		"rg foo src/*.go":       "rg",
		"rg foo *.go":           "rg foo *.go",
		"git add *.go":          "git add *.go",
		"w? -l a":               "w? -l a",
		"nice -n* wc a":         "nice -n* wc a",
	} {
		assert.Equal(t, want, bashGrantKey(command, false), command)
	}
}

// A configured command matches the text the user wrote, globs and all.
func TestSafeCommandsIn_ConfiguredGlob(t *testing.T) {
	t.Parallel()

	extra := userSafeCommands(&config.Permissions{SafeCommands: []string{"gofmt -l *.go", "prettier --check {src,test}"}})
	for command, want := range map[string]bool{
		"gofmt -l *.go":               true,
		"prettier --check {src,test}": true,
		"gofmt -l *.go *":             false,
		"gofmt -w *.go":               false,
	} {
		_, ok := safeCommandsIn(command, "", extra)
		assert.Equal(t, want, ok, command)
	}
}
