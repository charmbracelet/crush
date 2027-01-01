package tools

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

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
			got, gotErr := scanner.fileMatches(t.Context(), path, re)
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
		got, err := searchFilesWithRegex(t.Context(), c.pattern, dir, c.include)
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

// addLineBefore is addLine as it was before it skipped lines that are not
// matches without decoding them.
func (c *ripgrepCollector) addLineBefore(line []byte) {
	if len(line) == 0 {
		return
	}
	var match ripgrepMatch
	if err := json.Unmarshal(line, &match); err != nil {
		return
	}
	if match.Type != "match" || len(match.Data.Submatches) == 0 {
		return
	}
	c.add(grepMatch{
		path:     match.Data.Path.Text,
		lineNum:  match.Data.LineNumber,
		charNum:  match.Data.Submatches[0].Start + 1,
		lineText: truncateGrepLine(strings.TrimSpace(match.Data.Lines.Text)),
	})
}

// rgStream is ripgrep --json output as ripgrep writes it, for files
// files with perFile matches each, and with context lines when asked.
func rgStream(files, perFile int, context bool) []string {
	var lines []string
	for f := range files {
		path := fmt.Sprintf("internal/pkg%d/file%d.go", f%7, f)
		lines = append(lines, fmt.Sprintf(`{"type":"begin","data":{"path":{"text":%q}}}`, path))
		for m := range perFile {
			if context {
				lines = append(lines, fmt.Sprintf(`{"type":"context","data":{"path":{"text":%q},"lines":{"text":"\t// \"type\":\"match\" in a comment\n"},"line_number":%d,"absolute_offset":0,"submatches":[]}}`, path, m*10+1))
			}
			lines = append(lines, fmt.Sprintf(`{"type":"match","data":{"path":{"text":%q},"lines":{"text":"\tif err != nil { return fmt.Errorf(\"x: %%w\", err) } // %d\n"},"line_number":%d,"absolute_offset":%d,"submatches":[{"match":{"text":"err"},"start":4,"end":7}]}}`, path, m, m*10+2, m*300))
		}
		lines = append(lines, fmt.Sprintf(`{"type":"end","data":{"path":{"text":%q},"binary_offset":null,"stats":{"elapsed":{"secs":0,"nanos":30000,"human":"0.000030s"},"searches":1,"searches_with_match":1,"bytes_searched":6362,"bytes_printed":903,"matched_lines":%d,"matches":%d}}}`, path, perFile, perFile))
	}
	lines = append(lines, `{"data":{"elapsed_total":{"human":"0.022326s","nanos":22326459,"secs":0},"stats":{"bytes_printed":903,"bytes_searched":13597308,"elapsed":{"human":"0.040265s","nanos":40264634,"secs":0},"matched_lines":3,"matches":3,"searches":1805,"searches_with_match":1}},"type":"summary"}`)
	// Map-ordered output, as encoding/json writes it, and junk.
	lines = append(lines, `{"data":{"path":{"text":"z.go"},"lines":{"text":"err\n"},"line_number":1,"submatches":[{"start":0}]},"type":"match"}`, `not json "type":"match"`, "")
	return lines
}

func TestRipgrepCollectorAddLineMatchesBefore(t *testing.T) {
	t.Parallel()
	stat := func(string) (os.FileInfo, error) { return fakeFileInfo{modTime: time.Unix(1, 0)}, nil }
	for _, limit := range []int{1, 100, 100_000} {
		before, after := newRipgrepCollector(limit, stat), newRipgrepCollector(limit, stat)
		for _, line := range rgStream(300, 30, true) {
			before.addLineBefore([]byte(line))
			after.addLine([]byte(line))
		}
		wantMatches, wantTrunc := before.results()
		gotMatches, gotTrunc := after.results()
		require.Equal(t, wantTrunc, gotTrunc)
		require.Equal(t, wantMatches, gotMatches)
		require.Equal(t, before.total, after.total)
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
				if _, err := searchFilesWithRegex(b.Context(), c.pattern, "../../..", c.include); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkRipgrepCollector(b *testing.B) {
	stat := func(string) (os.FileInfo, error) { return fakeFileInfo{modTime: time.Unix(1, 0)}, nil }
	for _, c := range []struct {
		name           string
		files, perFile int
	}{
		// The shape of ripgrep's output for "err" and for a rare word
		// across this repository: a begin and an end line per file.
		{"many_matches", 1000, 22},
		{"few_matches", 2000, 1},
	} {
		stream := []byte(strings.Join(rgStream(c.files, c.perFile, false), "\n") + "\n")
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				col := newRipgrepCollector(100, stat)
				if err := col.readFrom(strings.NewReader(string(stream))); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
