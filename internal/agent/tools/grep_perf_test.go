package tools

import (
	"bufio"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// fileMatchesBefore is fileMatches as it was before it sniffed and
// scanned from one open, kept to prove the new one finds the same lines.
func fileMatchesBefore(filePath string, pattern *regexp.Regexp) ([]lineMatch, error) {
	if pattern == nil {
		return nil, nil
	}
	if !isTextFileBefore(filePath) {
		return nil, nil
	}

	file, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	var matches []lineMatch
	reader := bufio.NewReader(file)
	lineNum := 0
	for {
		line, err := reader.ReadString('\n')
		lineNum++
		line = strings.TrimSuffix(line, "\n")
		line = strings.TrimSuffix(line, "\r")
		if loc := pattern.FindStringIndex(line); loc != nil {
			matches = append(matches, lineMatch{
				lineNum:  lineNum,
				charNum:  loc[0] + 1,
				lineText: line,
			})
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}

	return matches, nil
}

func isTextFileBefore(filePath string) bool {
	file, err := os.Open(filePath)
	if err != nil {
		return false
	}
	defer file.Close()

	buffer := make([]byte, 512)
	n, err := file.Read(buffer)
	if err != nil && err != io.EOF {
		return false
	}
	contentType := http.DetectContentType(buffer[:n])
	return strings.HasPrefix(contentType, "text/") ||
		contentType == "application/json" ||
		contentType == "application/xml" ||
		contentType == "application/javascript" ||
		contentType == "application/x-sh"
}

// grepTree writes files that stress line splitting and text sniffing.
func grepTree(t testing.TB) string {
	dir := t.TempDir()
	files := map[string]string{
		"empty.txt":     "",
		"nl.txt":        "\n",
		"no_nl.go":      "package x\nfunc f() error { return err }",
		"crlf.txt":      "err one\r\nnone\r\n\r\nerr two\r\n",
		"lone_cr.txt":   "err\rerr\r\r\n",
		"utf8.txt":      "héllo err 世界\nerr 👨‍👩‍👧\n",
		"bad_utf8.txt":  "err \xff\xfe here\n",
		"binary.bin":    "\x00\x01\x02err\x00",
		"png.png":       "\x89PNG\r\n\x1a\nerr",
		"long.txt":      strings.Repeat("x", 200_000) + "err" + strings.Repeat("y", 70_000) + "\nshort err\n" + strings.Repeat("z", 65_536) + "\n",
		"exact_buf.txt": strings.Repeat("e", 64<<10-1) + "\n" + strings.Repeat("r", 64<<10) + "\nerr",
		"late_nul.txt":  strings.Repeat("a\n", 300) + "\x00err\n",
		"sub/deep.go":   "// err\nfunc g() {}\n",
	}
	for name, content := range files {
		path := filepath.Join(dir, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	}
	return dir
}

func TestFileMatchesMatchesBefore(t *testing.T) {
	t.Parallel()
	patterns := []string{"err", "^", "$", "^$", "x*", `\r`, "(?i)ERR", `[^\x00-\x7f]`, "y+$"}
	scanner := newGrepScanner()
	files := 0
	require.NoError(t, filepath.WalkDir(grepTree(t), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		files++
		for _, p := range patterns {
			re := regexp.MustCompile(p)
			want, wantErr := fileMatchesBefore(path, re)
			got, gotErr := scanner.fileMatches(path, re)
			require.Equal(t, wantErr == nil, gotErr == nil, "%s %q", path, p)
			require.Equal(t, want, got, "%s %q", path, p)
		}
		return nil
	}))
	require.Greater(t, files, 10)
}

func TestSearchFilesWithRegexMatchesBefore(t *testing.T) {
	t.Parallel()
	dir := grepTree(t)
	for _, c := range []struct{ pattern, include string }{
		{"err", ""}, {"err", "*.txt"}, {"^", ""}, {"func", "*.{go,txt}"},
	} {
		got, err := searchFilesWithRegex(c.pattern, dir, c.include)
		require.NoError(t, err)
		re := regexp.MustCompile(c.pattern)
		var want []grepMatch
		var include *regexp.Regexp
		if c.include != "" {
			include = regexp.MustCompile(globToRegex(c.include))
		}
		require.NoError(t, filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
			if info.IsDir() || include != nil && !include.MatchString(path) {
				return nil
			}
			lms, _ := fileMatchesBefore(path, re)
			for _, lm := range lms {
				want = append(want, grepMatch{path: path, modTime: info.ModTime(), lineNum: lm.lineNum, charNum: lm.charNum, lineText: lm.lineText})
			}
			return nil
		}))
		if len(want) > 200 {
			want = want[:200]
		}
		require.Equal(t, len(want), len(got), "%+v", c)
		require.Equal(t, want, got, "%+v", c)
	}
}

func BenchmarkGrepFallback(b *testing.B) {
	for _, c := range []struct{ name, pattern, include string }{
		{"repo_rare", "maxRipgrepJSONLine", ""},
		{"repo_many_include", "func", "*.go"},
	} {
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := searchFilesWithRegex(c.pattern, "../../..", c.include); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
