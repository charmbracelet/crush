package env

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

type Env interface {
	Get(key string) string
	Env() []string
}

type osEnv struct{}

// Get implements Env.
func (o *osEnv) Get(key string) string {
	return os.Getenv(key)
}

func (o *osEnv) Env() []string {
	return os.Environ()
}

func New() Env {
	return &osEnv{}
}

type mapEnv struct {
	m map[string]string
}

// Get implements Env.
func (m *mapEnv) Get(key string) string {
	if value, ok := m.m[key]; ok {
		return value
	}
	return ""
}

// Env implements Env.
func (m *mapEnv) Env() []string {
	env := make([]string, 0, len(m.m))
	for k, v := range m.m {
		env = append(env, k+"="+v)
	}
	return env
}

func NewFromMap(m map[string]string) Env {
	if m == nil {
		m = make(map[string]string)
	}
	return &mapEnv{m: m}
}

// Merge returns base with overrides laid over it, replacing any existing
// values for the same keys (case-insensitively on Windows). It never
// modifies base.
func Merge(base []string, overrides map[string]string) []string {
	return merge(base, overrides, foldCase)
}

func merge(base []string, overrides map[string]string, fold bool) []string {
	keys := make(map[string]bool, len(overrides))
	for k := range overrides {
		keys[normKey(k, fold)] = true
	}
	out := make([]string, 0, len(base))
	for _, kv := range base {
		if k, _, _ := strings.Cut(kv, "="); k != "" && keys[normKey(k, fold)] {
			continue
		}
		out = append(out, kv)
	}
	for _, k := range slices.Sorted(maps.Keys(overrides)) {
		out = append(out, k+"="+overrides[k])
	}
	return out
}

// Parse returns the KEY=value entries in kvs as a map; later entries win,
// and on Windows, where keys are case-insensitive, keep their spelling.
func Parse(kvs []string) map[string]string {
	return parse(kvs, foldCase)
}

func parse(kvs []string, fold bool) map[string]string {
	m := make(map[string]string, len(kvs))
	spelling := make(map[string]string, len(kvs))
	for _, kv := range kvs {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			continue
		}
		if prev, seen := spelling[normKey(k, fold)]; seen {
			delete(m, prev)
		}
		spelling[normKey(k, fold)] = k
		m[k] = v
	}
	return m
}

// Lookup returns m's value for key, matching case-insensitively on Windows.
func Lookup(m map[string]string, key string) (string, bool) {
	return lookup(m, key, foldCase)
}

func lookup(m map[string]string, key string, fold bool) (string, bool) {
	if v, ok := m[key]; ok || !fold {
		return v, ok
	}
	for _, k := range slices.Sorted(maps.Keys(m)) {
		if strings.EqualFold(k, key) {
			return m[k], true
		}
	}
	return "", false
}

// LookPath is [exec.LookPath] for a command that runs with environ: it
// searches the PATH there rather than this process's. Like exec, it does not
// find programs through a relative PATH entry.
func LookPath(environ []string, file string) (string, error) {
	if filepath.Base(file) != file {
		return exec.LookPath(file)
	}
	path, _ := Lookup(Parse(environ), "PATH")
	for _, dir := range filepath.SplitList(path) {
		if !filepath.IsAbs(dir) {
			continue
		}
		if found, err := exec.LookPath(filepath.Join(dir, file)); err == nil {
			return found, nil
		}
	}
	return "", &exec.Error{Name: file, Err: exec.ErrNotFound}
}

// foldCase reports whether environment keys are case-insensitive, as on Windows.
const foldCase = runtime.GOOS == "windows"

func normKey(k string, fold bool) string {
	if fold {
		return strings.ToUpper(k)
	}
	return k
}
