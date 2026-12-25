package nodes

import (
	"cmp"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"

	"charm.land/lipgloss/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/charmbracelet/crush/internal/diff"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
)

const (
	// maxRich limits the formatting and highlighting in a drawing. The UI
	// has to wait for that, and some texts would take minutes. When it is
	// used up, the rest shows as it is. The unit is about 4µs, so this is
	// half a second.
	maxRich = 128_000

	// matchWork is what it takes to find the language of a file, whose name
	// is compared to thousands of patterns.
	matchWork = 400

	// minSplit is the least width for the two sides of a split diff.
	minSplit = 60

	// diffGutter is about what the line numbers and signs of a diff take.
	diffGutter = 14
)

// markdown is a document that looks like the model's.
func (r *renderer) markdown(n *lua.Node, l *look) *sheet {
	source := r.clean(n.Text)
	s := r.text(&lua.Node{Kind: "text", Text: source}, l)
	s.align = n.Str("align")
	plain := s.write
	s.write = func(width, height int) []line {
		if !r.affords(markdownWork(source)) {
			return plain(width, height)
		}
		out := remember(result{r.t.Tokens, "markdown", source, "", width}, func() string {
			renderer := common.MarkdownRenderer(r.t, width)
			mu := common.LockMarkdownRenderer(renderer)
			mu.Lock()
			defer mu.Unlock()
			out, err := renderer.Render(source)
			if err != nil {
				slog.Error("Failed to render a plugin's markdown", "error", err)
				return source
			}
			return out
		})
		// There are blank lines around it that a view has no use for.
		lines := r.read(nil, out, &l.ink, allEscapes)
		for len(lines) > 0 && lines[0].isBlank() {
			lines = lines[1:]
		}
		for len(lines) > 0 && lines[len(lines)-1].isBlank() {
			lines = lines[:len(lines)-1]
		}
		return lines
	}
	return s
}

func (l line) isBlank() bool {
	return !slices.ContainsFunc(l, func(g glyph) bool { return !g.isSpace() })
}

// affords reports whether there is time for something, which it takes off
// what is left.
func (r *renderer) affords(work int) bool {
	r.rich -= work
	return r.rich >= 0
}

// markdownWork estimates what it takes to format a document.
func markdownWork(source string) int {
	work := len(source) / 2
	for line := range strings.Lines(source) {
		// Every line may be a block, which takes the longer the deeper it
		// is in quotes and lists.
		indent := line[:len(line)-len(strings.TrimLeft(line, " >-*+.)0123456789"))]
		depth := strings.Count(indent, ">") + strings.Count(indent, " ")/2
		work += 50 * (1 + depth*depth/4)
	}
	// Code without a language is compared to all of them.
	work += 250 * (strings.Count(source, "```") + strings.Count(source, "~~~"))
	// Each of these may belong to any of the others.
	pairs := 0
	for _, c := range []byte(source) {
		if c == '[' || c == '*' || c == '_' || c == '`' {
			pairs++
		}
	}
	return work + pairs*pairs/500
}

// codeWork estimates what it takes to highlight source code.
func codeWork(source string) int { return len(source) * 3 / 2 }

// code is highlighted source code, with line numbers if it is known where
// they begin.
func (r *renderer) code(n *lua.Node, l *look) *sheet {
	l = l.unwrapped(n)
	clean := func(text string) string { return strings.TrimSuffix(r.clean(text), "\n") }
	all := firstLines(n.Text, r.height)
	seen := l.start(all)
	source, lang := clean(seen), r.language(n.Str("lang"))
	s := r.text(&lua.Node{Kind: "text", Text: source}, l.showing(0))
	s.align = n.Str("align")

	first, last := whole(n.Num("line", 0)), strings.Count(source, "\n")
	if len(seen) < len(all) {
		last = strings.Count(strings.TrimSuffix(all, "\n"), "\n")
	}
	gutter := 0
	if first > 0 {
		gutter = len(strconv.Itoa(first+last)) + 2
	}
	s.least += gutter
	s.most += gutter
	if len(seen) < len(all) {
		s.measure = func() (least, most int) {
			least, most = r.wholeWidths(&lua.Node{Kind: "text", Text: clean(all)}, l)
			return least + gutter, most + gutter
		}
	}
	numbers := &l.styled(lipgloss.NewStyle().Foreground(r.t.Tool.ContentLineNumber.GetForeground())).ink

	s.write = func(width, height int) []line {
		shown := firstLines(source, height)
		out := shown
		if lang != "" && r.affords(codeWork(shown)) {
			out = remember(result{r.t.Tokens, "code", shown, lang, 0}, func() string {
				out, err := common.SyntaxHighlightLexerName(r.t, shown, lang, nil)
				if err != nil {
					return shown
				}
				return out
			})
		}
		gutter := gutter
		if gutter >= width {
			gutter = 0
		}
		all := r.read(nil, out, &l.ink, allEscapes)
		// Some languages add a line break at the end.
		all = all[:min(len(all), strings.Count(shown, "\n")+1)]
		var lines []line
		for i, code := range all {
			parts := []line{code.cut(width-gutter, l.cut)}
			if l.cut == "" {
				parts = code.wrap(width-gutter, 0)
			}
			for j, part := range parts {
				if gutter > 0 {
					number := ""
					if j == 0 {
						number = strconv.Itoa(first + i)
					}
					start := repeat(gutter-2-len(number), " ", numbers)
					start = append(start, r.read(nil, number+"  ", numbers, noEscapes)[0]...)
					part = append(start, part...)
				}
				lines = append(lines, part)
			}
		}
		return lines
	}
	return s
}

// language returns the name that the highlighter has for a language, "" if it
// does not know it. The name of a file will do too.
func (r *renderer) language(name string) string {
	known, ok := r.languages[name]
	if !ok && name != "" && r.affords(2*matchWork) {
		known = remember(result{kind: "language", source: shortName(name)}, func() string {
			if lexer := lexers.Get(shortName(name)); lexer != nil {
				return lexer.Config().Name
			}
			return ""
		})
		r.languages[name] = known
	}
	return known
}

// unwrapped returns the look with long lines cut, for elements that wrap
// only if the plugin says so.
func (l *look) unwrapped(n *lua.Node) *look {
	if n.Props["wrap"] != nil {
		return l
	}
	out := *l
	out.cut = "end"
	return &out
}

// firstLines returns the lines that matter for a height, which is one more
// than fit so that it shows that there are more. A height of 0 is open.
func firstLines(s string, height int) string {
	if height == 0 {
		return s
	}
	end := 0
	for range height + 1 {
		i := strings.IndexByte(s[end:], '\n')
		if i < 0 {
			return s
		}
		end += i + 1
	}
	return s[:end-1]
}

// diff is the change from old to new, or one in the format of diff and git,
// which may be of several files.
func (r *renderer) diff(n *lua.Node, l *look) *sheet {
	path := shortName(strings.ReplaceAll(r.clean(n.Str("path")), "\n", ""))
	source := r.clean(n.Text)
	if source == "" {
		before, after := r.clean(n.Str("old")), r.clean(n.Str("new"))
		source = remember(result{nil, "patch", before + "\x00" + after, path, 0}, func() string {
			patch, _, _ := diff.GenerateDiff(before, after, path)
			return patch
		})
	}
	if source == "" {
		return empty()
	}
	patches, err := splitPatch(source, path)
	if err != nil || len(patches) == 0 {
		return r.code(&lua.Node{Kind: "code", Text: source, Props: map[string]any{"lang": "diff"}}, l)
	}

	s := r.text(&lua.Node{Kind: "text", Text: source}, l.unwrapped(n).showing(0))
	// The lines are full of color, in which an ellipsis would be a hole.
	s.most, s.more = s.most+diffGutter, nil
	plain := s.write
	s.write = func(width, height int) []line {
		files := len(patches)
		if height > 0 {
			files = min(files, height)
		}
		if !r.affords(codeWork(firstLines(source, height)) + files*matchWork) {
			return plain(width, height)
		}
		layout := n.Str("layout")
		if width < minSplit {
			layout = ""
		}
		out := remember(result{r.t.Tokens, "diff", source, layout + strconv.Itoa(height), width}, func() string {
			view := common.DiffFormatter(r.t).Width(max(width, 20)).Height(height)
			if layout == "split" {
				view = view.Split()
			}
			var out []string
			lines := 0
			for _, p := range patches {
				if len(patches) > 1 {
					view = view.FileName(p.path)
				}
				part := view.Patch(p.path, p.text).String()
				out = append(out, part)
				if lines += lipgloss.Height(part); height > 0 && lines >= height {
					break
				}
			}
			return strings.Join(out, "\n")
		})
		return r.read(nil, out, &l.ink, allEscapes)
	}
	return s
}

// patch is the part of a diff that is about one file.
type patch struct{ path, text string }

// splitPatch splits a diff by file, leaving out what is not a hunk. path is
// for a diff that does not name its file.
func splitPatch(source, path string) ([]patch, error) {
	var patches []patch
	var hunks []string // the lines of the last patch
	finish := func() error {
		if len(hunks) == 0 {
			return nil
		}
		last := &patches[len(patches)-1]
		last.text, hunks = strings.Join(hunks, "\n")+"\n", nil
		_, err := diff.Parse(last.text)
		return err
	}
	inHunk, name := false, path
	lines := strings.Split(strings.TrimSuffix(source, "\n"), "\n")
	for i, line := range lines {
		header := strings.HasPrefix(line, "--- ") && i+1 < len(lines) && strings.HasPrefix(lines[i+1], "+++ ")
		switch {
		case strings.HasPrefix(line, "@@ "):
			if len(hunks) == 0 {
				patches = append(patches, patch{path: name})
			}
			inHunk = true
		case header || strings.HasPrefix(line, "diff "):
			if err := finish(); err != nil {
				return nil, err
			}
			inHunk, name = false, path
			if header {
				name = cmp.Or(fileName(line[4:]), path)
			}
		case strings.HasPrefix(line, "+++ ") && !inHunk:
			name = cmp.Or(fileName(line[4:]), name)
		case line == "" && inHunk:
			// Editors and chats like to remove the space of an empty line.
			line = " "
		case line == "" || !strings.Contains(" +-\\", line[:1]):
			inHunk = false
		}
		if inHunk {
			hunks = append(hunks, line)
		}
	}
	return patches, finish()
}

// fileName returns the file that the header of a diff names, "" for none.
func fileName(name string) string {
	name, _, _ = strings.Cut(name, "\t")
	if name == "/dev/null" {
		return ""
	}
	if len(name) > 2 && (name[:2] == "a/" || name[:2] == "b/") {
		name = name[2:]
	}
	return shortName(name)
}

// shortName returns the end of a name that is too long for one. Finding the
// language of a file tries hundreds of patterns, each at every place in it.
func shortName(name string) string {
	const longest = 300
	return strings.ToValidUTF8(name[max(len(name)-longest, 0):], "")
}

// result is a rendered text and what it depends on.
type result struct {
	tokens *styles.Tokens
	kind   string
	source string
	option string
	width  int
}

// maxResults is how much memory the results can take, in bytes. Each counts
// for a little more than its texts.
const (
	maxResults  = 16 << 20
	resultBytes = 500
)

func (key result) bytes(out string) int { return len(out) + len(key.source) + resultBytes }

// results are the texts rendered last, oldest first. A view that changes is
// drawn as a whole, many times a second if it moves, and these are the parts
// of it that take long.
var results struct {
	sync.Mutex
	known map[result]string
	order []result
	bytes int
}

// remember returns what render returned for the key before.
func remember(key result, render func() string) string {
	results.Lock()
	out, ok := results.known[key]
	results.Unlock()
	if ok {
		return out
	}
	out = render()

	results.Lock()
	defer results.Unlock()
	if _, ok := results.known[key]; ok {
		return out
	}
	if results.known == nil {
		results.known = make(map[result]string)
	}
	results.known[key] = out
	results.order = append(results.order, key)
	results.bytes += key.bytes(out)
	for results.bytes > maxResults {
		oldest := results.order[0]
		results.bytes -= oldest.bytes(results.known[oldest])
		delete(results.known, oldest)
		results.order[0] = result{}
		results.order = results.order[1:]
	}
	return out
}
