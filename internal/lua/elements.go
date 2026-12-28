package lua

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	"charm.land/tone"
	glua "github.com/yuin/gopher-lua"
)

const (
	// kindField marks a table as a node and says which. It is not a name a
	// plugin would use for an option.
	kindField = "__node"

	// maxCells is the largest width, height or distance. Plugins compute
	// sizes, so one that comes out huge or negative is a small screen, not
	// a mistake.
	maxCells = 10_000

	// maxItems is how long a list in a view can be, holes included.
	maxItems = 100_000
)

// element is a function of crush.ui that makes nodes: ui.text, ui.row.
type element struct {
	// content reads what the plugin gave besides options into the node.
	content func(r nodeReader, n *Node, items []glua.LValue) error
	// options are those it takes on top of styleOptions.
	options map[string]option
	// part is what errors call an element that has no function, because it
	// is a table inside another element's.
	part string
}

// option reads the value of an option. Its error completes a sentence that
// starts with the option's name.
type option func(r nodeReader, value glua.LValue) (any, error)

// styleOptions are the options every element takes.
var styleOptions = map[string]option{
	"fg":        colorOption,
	"bg":        colorOption,
	"bold":      flagOption,
	"italic":    flagOption,
	"underline": flagOption,
	"strike":    flagOption,
	"faint":     flagOption,
	"reverse":   flagOption,
	"link":      textOption,
	"width":     sizeOption,
	"height":    sizeOption,
	"align":     enumOption("start", "center", "end", "stretch", "left", "right"),
	"valign":    enumOption("start", "center", "end", "top", "bottom"),
	"pad":       sidesOption,
	"margin":    sidesOption,
	"border":    enumOption("rounded", "normal", "thick", "double", "block", "hidden", "none"),
	"border_fg": colorOption,
	"wrap":      wrapOption,
	"grow":      growOption,
}

var elements map[string]element

// Filled in here because elements hold elements.
func init() {
	justify := enumOption("start", "center", "end", "between")
	position := enumOption("start", "center", "end", "left", "right")
	stack := map[string]option{"gap": cellsOption, "justify": justify}
	elements = map[string]element{
		"text": {content: inlineContent, options: map[string]option{"ansi": flagOption}},
		"row":  {content: nodesContent, options: stack},
		"col":  {content: nodesContent, options: stack},
		"box": {content: nodesContent, options: map[string]option{
			"gap": cellsOption, "justify": justify,
			"title": inlineOption, "title_align": position, "footer": inlineOption,
		}},
		"spacer":   {content: noContent},
		"rule":     {content: propContent("title", inlineOption), options: map[string]option{"title": inlineOption}},
		"markdown": {content: textContent},
		"code":     {content: textContent, options: map[string]option{"lang": textOption, "line": cellsOption}},
		"diff": {content: textContent, options: map[string]option{
			"old": textOption, "new": textOption, "path": textOption, "layout": enumOption("unified", "split"),
		}},
		"table": {content: rowsContent, options: map[string]option{
			"columns": columnsOption, "selected": cellsOption, "gap": cellsOption,
		}},
		"list": {content: nodesContent, options: map[string]option{
			"bullet": textOption, "selected": cellsOption, "gap": cellsOption,
		}},
		"progress": {content: propContent("value", numberOption), options: map[string]option{
			"value": numberOption, "label": inlineOption, "gradient": gradientOption,
		}},
		"sparkline": {content: numbersContent, options: map[string]option{"min": numberOption, "max": numberOption}},
		"spinner":   {content: propContent("label", inlineOption), options: map[string]option{"size": cellsOption}},
		"badge":     {content: textContent},
		"keys":      {content: keysContent},
		"gradient":  {content: textContent, options: map[string]option{"from": colorOption, "to": colorOption}},
		"pixels":    {content: pixelsContent},
		"image":     {content: imageContent},

		"column": {part: "a column of crush.ui.table", content: propContent("title", inlineOption), options: map[string]option{"title": inlineOption}},
		"cells":  {part: "a row of crush.ui.table", content: cellsContent},

		// What a function for crush.ui.rewrite returned, which is no drawing.
		rewrittenKind: {part: "the rewritten text", content: textContent, options: map[string]option{rewrittenVersion: numberOption}},
	}
}

// uiModule adds crush.ui with the functions that make nodes. Each takes its
// content and a table of options, or one table with both:
//
//	ui.text("hi", { bold = true })
//	ui.row { "a", "b", gap = 1 }
func uiModule(p *Plugin, L *glua.LState, crush *glua.LTable) {
	ui := namespace(L, crush, "ui")
	for kind, element := range elements {
		if element.part != "" {
			continue
		}
		ui.RawSetString(kind, L.NewFunction(func(L *glua.LState) int {
			node, err := p.newElement(L, kind)
			if err != nil {
				L.RaiseError("%s", err.Error())
			}
			L.Push(node)
			return 1
		}))
	}
}

// newElement makes the table that stands for a node in Lua. It stays a
// table, so that a plugin can go on adding to it, and is read when a view
// returns it. Checking it here already is for errors to name the line that
// is wrong.
func (p *Plugin) newElement(L *glua.LState, kind string) (*glua.LTable, error) {
	node := L.NewTable()
	switch content := L.Get(1).(type) {
	case *glua.LNilType:
	case *glua.LTable:
		if nodeKind(content) == "" {
			content.ForEach(node.RawSet)
		} else {
			node.RawSetInt(1, content)
		}
	default:
		node.RawSetInt(1, content)
	}
	options, ok := L.Get(2).(*glua.LTable)
	isList := ok && nodeKind(options) == "" && options.Len() > 0
	if L.Get(2) != glua.LNil && (!ok || nodeKind(options) != "" || isList) {
		what := given(L.Get(2))
		if isList {
			what = "a list"
		}
		return nil, fmt.Errorf("crush.ui.%s: what comes after the content must be a table of options, not %s; to show several things, put them in a table: crush.ui.%[1]s { a, b }", kind, what)
	}
	if L.GetTop() > 2 {
		return nil, fmt.Errorf("crush.ui.%s takes its content and a table of options, nothing else; to show several things, put them in a table: crush.ui.%[1]s { a, b }", kind)
	}
	if ok {
		options.ForEach(node.RawSet)
	}
	if path, ok := node.RawGetInt(1).(glua.LString); ok && kind == "image" {
		node.RawSetInt(1, glua.LString(p.abs(string(path))))
	}
	node.RawSetString(kindField, glua.LString(kind))
	_, err := nodeReader{shallow: true}.node(node)
	return node, err
}

// nodeKind returns which element a table is, "" for an ordinary table.
func nodeKind(table *glua.LTable) string {
	kind, _ := table.RawGetString(kindField).(glua.LString)
	return string(kind)
}

// nodeFromLua reads what a view returned: nodes made with crush.ui, plain
// strings and numbers, or a list of those, which stack from top to bottom.
// Nil and false show nothing, so `cond and node` works.
func nodeFromLua(value glua.LValue) (*Node, error) { return nodeReader{}.node(value) }

// nodeReader reads nodes from Lua.
type nodeReader struct {
	depth int
	// shallow skips what is in the nodes inside the first one, which were
	// checked when they were made.
	shallow bool
}

func (r nodeReader) node(value glua.LValue) (*Node, error) {
	switch v := value.(type) {
	case nil, *glua.LNilType:
		return nil, nil
	case glua.LBool:
		if !v {
			return nil, nil
		}
	case glua.LString:
		return textNode(string(v)), nil
	case glua.LNumber:
		return textNode(v.String()), nil
	case *glua.LTable:
		if r.shallow && r.depth > 0 && nodeKind(v) != "" {
			return &Node{Kind: nodeKind(v)}, nil
		}
		return r.table(v, cmp.Or(nodeKind(v), "col"))
	}
	return nil, fmt.Errorf("a view shows strings and what crush.ui returns, not %s", describe(value))
}

// table reads a table as an element of the given kind.
func (r nodeReader) table(table *glua.LTable, kind string) (*Node, error) {
	if r.depth > maxDepth {
		return nil, errTooDeep
	}
	r.depth++
	element, ok := elements[kind]
	if !ok {
		return nil, fmt.Errorf("there is no crush.ui.%s", kind)
	}
	n := &Node{Kind: kind}
	err := r.options(table, element, n)
	if err == nil {
		var items []glua.LValue
		if items, err = listItems(table); err == nil {
			err = element.content(r, n, items)
		}
	}
	var inside *elementError
	switch {
	case err == nil:
		return n, nil
	case errors.Is(err, errTooDeep):
		return nil, errTooDeep
	case errors.As(err, &inside):
		return nil, inside
	}
	return nil, &elementError{cmp.Or(element.part, "crush.ui."+kind), err}
}

// options reads the named fields of a table into the properties of n.
func (r nodeReader) options(table *glua.LTable, element element, n *Node) error {
	// Tables have no order, so of several mistakes this returns the first
	// by name.
	var wrong string
	var problem error
	table.ForEach(func(key, value glua.LValue) {
		name := keyString(key)
		if isIndex(key) || name == kindField {
			return
		}
		read := element.options[name]
		if read == nil {
			read = styleOptions[name]
		}
		var v any
		var err error
		if read == nil {
			known := slices.AppendSeq(slices.Collect(maps.Keys(styleOptions)), maps.Keys(element.options))
			slices.Sort(known)
			err = fmt.Errorf("there is no option %q%s; the options are %s", name, suggest(name, known), joinWords(known))
		} else if v, err = read(r, value); err != nil {
			if value == glua.LFalse {
				return // `title = cond and "x"` may leave the title out.
			}
			err = fmt.Errorf("%s %w", name, err)
		}
		switch {
		case err == nil:
			n.set(name, v)
		case problem == nil || name < wrong:
			wrong, problem = name, err
		}
	})
	return problem
}

// isIndex reports whether a key is a place in a list.
func isIndex(key glua.LValue) bool {
	i, ok := key.(glua.LNumber)
	return ok && i >= 1 && float64(i) == math.Trunc(float64(i))
}

// listItems returns the list in a table. Every item counts, holes included:
// `{ a, cond and b, c }` is a list of three however cond turns out.
func listItems(table *glua.LTable) ([]glua.LValue, error) {
	last := 0.0
	table.ForEach(func(key, _ glua.LValue) {
		if isIndex(key) {
			last = max(last, float64(key.(glua.LNumber)))
		}
	})
	if last > maxItems {
		return nil, fmt.Errorf("a list has room for %d items", maxItems)
	}
	items := make([]glua.LValue, int(last))
	for i := range items {
		items[i] = table.RawGetInt(i + 1)
	}
	return items, nil
}

// elementError is a mistake in the use of an element. Of elements in each
// other, only the one that is wrong is named.
type elementError struct {
	element string
	err     error
}

func (e *elementError) Error() string { return e.element + ": " + e.err.Error() }

func (n *Node) set(name string, value any) {
	if n.Props == nil {
		n.Props = make(map[string]any)
	}
	n.Props[name] = value
}

// absent reports whether an item of a list shows nothing.
func absent(value glua.LValue) bool { return value == glua.LNil || value == glua.LFalse }

func noContent(_ nodeReader, _ *Node, items []glua.LValue) error {
	if i := slices.IndexFunc(items, func(v glua.LValue) bool { return !absent(v) }); i >= 0 {
		return fmt.Errorf("it has no content, so %s has no place in it", given(items[i]))
	}
	return nil
}

// nodesContent reads anything a view can return.
func nodesContent(r nodeReader, n *Node, items []glua.LValue) error {
	for _, item := range items {
		child, err := r.node(item)
		if err != nil {
			return err
		}
		if child != nil {
			n.Children = append(n.Children, child)
		}
	}
	n.collapse()
	return nil
}

// collapse makes a single plain string the node's own text. An empty one
// stays a child, as it is an empty line.
func (n *Node) collapse() {
	if len(n.Children) != 1 {
		return
	}
	if c := n.Children[0]; c.Kind == "text" && c.Text != "" && c.Props == nil && n.Kind != "list" {
		n.Text, n.Children = c.Text, nil
	}
}

// inlineContent reads strings and texts that flow as one paragraph.
func inlineContent(r nodeReader, n *Node, items []glua.LValue) error {
	for i, item := range items {
		if table, ok := item.(*glua.LTable); ok && nodeKind(table) != "text" {
			return fmt.Errorf("item %d must be a string or a crush.ui.text, not %s; crush.ui.row puts elements next to each other", i+1, given(item))
		}
	}
	return nodesContent(r, n, items)
}

// textContent reads a single string, or none.
func textContent(r nodeReader, n *Node, items []glua.LValue) error {
	return propContent("", func(r nodeReader, value glua.LValue) (any, error) {
		text, err := textOption(r, value)
		if err == nil {
			n.Text = text.(string)
		}
		return nil, err
	})(r, n, items)
}

// propContent reads a single item, or none, as the option called name.
func propContent(name string, read option) func(r nodeReader, n *Node, items []glua.LValue) error {
	return func(r nodeReader, n *Node, items []glua.LValue) error {
		items = slices.DeleteFunc(items, absent)
		if len(items) == 0 {
			return nil
		}
		if len(items) > 1 {
			return fmt.Errorf("it takes one thing to show, not %d", len(items))
		}
		v, err := read(r, items[0])
		if err != nil {
			return fmt.Errorf("its content %w", err)
		}
		if name != "" {
			n.set(name, v)
		}
		return nil
	}
}

func rowsContent(r nodeReader, n *Node, items []glua.LValue) error {
	for i, item := range items {
		if absent(item) {
			continue
		}
		table, ok := item.(*glua.LTable)
		if !ok || nodeKind(table) != "" {
			return fmt.Errorf("row %d must be a table of cells, not %s", i+1, given(item))
		}
		row, err := r.table(table, "cells")
		if err != nil {
			return err
		}
		n.Children = append(n.Children, row)
	}
	return nil
}

// cellsContent reads the cells of a table's row. One that shows nothing
// still has its place.
func cellsContent(r nodeReader, n *Node, items []glua.LValue) error {
	for _, item := range items {
		cell, err := r.node(item)
		if err != nil {
			return err
		}
		n.Children = append(n.Children, cmp.Or(cell, textNode("")))
	}
	return nil
}

// numbersContent reads numbers into the "values" property, a []float64.
func numbersContent(r nodeReader, n *Node, items []glua.LValue) error {
	values := make([]float64, 0, len(items))
	for i, item := range items {
		if absent(item) {
			continue
		}
		v, err := numberOption(r, item)
		if err != nil {
			return fmt.Errorf("item %d %w", i+1, err)
		}
		values = append(values, v.(float64))
	}
	n.set("values", values)
	return nil
}

// keysContent reads { key, what it does } pairs into the "keys" property, a
// [][2]string.
func keysContent(r nodeReader, n *Node, items []glua.LValue) error {
	var keys [][2]string
	for i, item := range items {
		if absent(item) {
			continue
		}
		table, ok := item.(*glua.LTable)
		if !ok {
			return fmt.Errorf(`item %d must be a key and what it does, such as { "enter", "run" }, not %s`, i+1, given(item))
		}
		var pair [2]string
		for j := range pair {
			text, err := textOption(r, table.RawGetInt(j+1))
			if err != nil {
				return fmt.Errorf(`item %d must be two strings, a key and what it does, such as { "enter", "run" }`, i+1)
			}
			pair[j] = text.(string)
		}
		keys = append(keys, pair)
	}
	n.set("keys", keys)
	return nil
}

// pixelsContent reads rows of colors into the "pixels" property, a
// [][]string in which "" is a pixel that shows what is behind it.
func pixelsContent(r nodeReader, n *Node, items []glua.LValue) error {
	pixels := make([][]string, len(items))
	// Pictures repeat a few colors over and over.
	seen := make(map[glua.LValue]string)
	for y, item := range items {
		if absent(item) {
			continue
		}
		row, ok := item.(*glua.LTable)
		if !ok {
			return fmt.Errorf("row %d must be a table of colors, not %s", y+1, given(item))
		}
		values, err := listItems(row)
		if err != nil {
			return err
		}
		pixels[y] = make([]string, len(values))
		for x, value := range values {
			if absent(value) {
				continue
			}
			name, ok := seen[value]
			if !ok {
				c, err := colorOption(r, value)
				if err != nil {
					return fmt.Errorf("pixel %d of row %d %w", x+1, y+1, err)
				}
				name = c.(string)
				seen[value] = name
			}
			pixels[y][x] = name
		}
	}
	n.set("pixels", pixels)
	return nil
}

// imageContent reads a path. The image itself is the "picture" property, an
// [image.Image]; without one the text says why.
func imageContent(r nodeReader, n *Node, items []glua.LValue) error {
	if err := textContent(r, n, items); err != nil || r.shallow || n.Text == "" {
		return err
	}
	// The file is read here, on the plugin's side, as the UI must not wait
	// for a disk.
	picture, err := loadPicture(n.Text)
	n.Text = ""
	if err != nil {
		n.Text = err.Error()
		return nil
	}
	n.set("picture", picture)
	return nil
}

// flagOption reads a bool.
func flagOption(_ nodeReader, value glua.LValue) (any, error) {
	if b, ok := value.(glua.LBool); ok {
		return bool(b), nil
	}
	return nil, mustBe("true or false", value)
}

// textOption reads a string.
func textOption(_ nodeReader, value glua.LValue) (any, error) {
	switch v := value.(type) {
	case glua.LString:
		return string(v), nil
	case glua.LNumber:
		return v.String(), nil
	}
	return nil, mustBe("a string", value)
}

// numberOption reads a float64 that can be computed with: neither infinite
// nor close to it, and not NaN.
func numberOption(_ nodeReader, value glua.LValue) (any, error) {
	if v, ok := value.(glua.LNumber); ok {
		return min(max(finite(v), -math.MaxFloat32), math.MaxFloat32), nil
	}
	return nil, mustBe("a number", value)
}

// finite returns 0 for NaN, which is the result of 0/0.
func finite(v glua.LNumber) float64 {
	if math.IsNaN(float64(v)) {
		return 0
	}
	return float64(v)
}

// cellsOption reads a whole number from 0 to maxCells, a float64.
func cellsOption(_ nodeReader, value glua.LValue) (any, error) {
	if v, ok := value.(glua.LNumber); ok {
		return min(max(math.Trunc(finite(v)), 0), maxCells), nil
	}
	return nil, mustBe("a number", value)
}

// sizeOption reads a number of cells as cellsOption does, or a percentage as
// a string.
func sizeOption(r nodeReader, value glua.LValue) (any, error) {
	if s, ok := value.(glua.LString); ok {
		number, percent := strings.CutSuffix(string(s), "%")
		if v, err := strconv.ParseFloat(number, 64); percent && err == nil && v >= 0 && v <= 100 {
			return string(s), nil
		}
	}
	if _, ok := value.(glua.LNumber); ok {
		return cellsOption(r, value)
	}
	return nil, mustBe(`a number of cells or a percentage such as "50%"`, value)
}

// sidesOption reads distances as CSS has them, a [4]int: top, right, bottom
// and left.
func sidesOption(r nodeReader, value glua.LValue) (any, error) {
	values := []glua.LValue{value}
	if table, ok := value.(*glua.LTable); ok {
		values = nil
		for i := 1; i <= min(table.Len(), 5); i++ {
			values = append(values, table.RawGetInt(i))
		}
	}
	const want = "a number of cells, { vertical, horizontal } or { top, right, bottom, left }"
	var n [4]int
	for i, v := range values {
		cells, err := cellsOption(r, v)
		if err != nil || i == len(n) {
			return nil, mustBe(want, value)
		}
		n[i] = int(cells.(float64))
	}
	switch len(values) {
	case 0:
		return nil, mustBe(want, value)
	case 1:
		return [4]int{n[0], n[0], n[0], n[0]}, nil
	case 2:
		return [4]int{n[0], n[1], n[0], n[1]}, nil
	case 3:
		return [4]int{n[0], n[1], n[2], n[1]}, nil
	}
	return n, nil
}

// enumOption reads one of the given strings.
func enumOption(values ...string) option {
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = strconv.Quote(v)
	}
	want := strings.Join(quoted[:len(quoted)-1], ", ") + " or " + quoted[len(quoted)-1]
	return func(_ nodeReader, value glua.LValue) (any, error) {
		if s, ok := value.(glua.LString); ok && slices.Contains(values, string(s)) {
			return string(s), nil
		}
		return nil, mustBe(want, value)
	}
}

// wrapOption reads a bool, or a string that says where a text is cut.
func wrapOption(r nodeReader, value glua.LValue) (any, error) {
	if b, ok := value.(glua.LBool); ok {
		return bool(b), nil
	}
	cut, err := enumOption("start", "middle", "end")(r, value)
	if err != nil {
		return nil, mustBe(`true, false, "start", "middle" or "end"`, value)
	}
	return cut, nil
}

// growOption reads a share of the space that is left, a float64.
func growOption(_ nodeReader, value glua.LValue) (any, error) {
	switch v := value.(type) {
	case glua.LBool:
		if v {
			return 1.0, nil
		}
	case glua.LNumber:
		return min(max(finite(v), 0), maxCells), nil
	}
	return nil, mustBe("a number or true", value)
}

// colorOption reads the name of a color, a string.
func colorOption(_ nodeReader, value glua.LValue) (any, error) {
	name, ok := value.(glua.LString)
	if n, number := value.(glua.LNumber); number {
		name, ok = glua.LString(n.String()), true
	}
	if ok && isColor(string(name)) {
		return string(name), nil
	}
	hint := ""
	if ok {
		hint = suggest(strings.ToLower(string(name)), slices.Concat(ThemeColors, slices.Collect(maps.Keys(charmtones))))
	}
	return nil, fmt.Errorf(`must be a color, not %s%s; colors are "#ff8800", ANSI numbers from 0 to 255, the names of Charmtone such as "charple", and those of the theme: %s`,
		given(value), hint, joinWords(ThemeColors))
}

// gradientOption reads the colors of a gradient, a []string. It is empty for
// true, the theme's own.
func gradientOption(r nodeReader, value glua.LValue) (any, error) {
	if value == glua.LTrue {
		return []string{}, nil
	}
	table, ok := value.(*glua.LTable)
	if !ok || table.Len() < 2 || table.Len() > maxCells {
		return nil, mustBe("true or a table of two or more colors", value)
	}
	colors := make([]string, table.Len())
	for i := range colors {
		c, err := colorOption(r, table.RawGetInt(i+1))
		if err != nil {
			return nil, fmt.Errorf("color %d %w", i+1, err)
		}
		colors[i] = c.(string)
	}
	return colors, nil
}

// inlineOption reads a line of text: a string, a crush.ui.text or a list of
// both. It is a text node.
func inlineOption(r nodeReader, value glua.LValue) (any, error) {
	switch v := value.(type) {
	case glua.LString, glua.LNumber:
		return textNode(v.String()), nil
	case *glua.LTable:
		switch nodeKind(v) {
		case "text":
			return r.table(v, "text")
		case "":
			n := &Node{Kind: "text"}
			if err := r.options(v, elements["text"], n); err != nil {
				return nil, err
			}
			items, err := listItems(v)
			if err != nil {
				return nil, err
			}
			return n, inlineContent(r, n, items)
		}
	}
	return nil, mustBe("a string or a crush.ui.text", value)
}

// columnsOption reads the columns of a table, each a title or a table with
// the title and options, as []*Node.
func columnsOption(r nodeReader, value glua.LValue) (any, error) {
	table, ok := value.(*glua.LTable)
	if !ok || nodeKind(table) != "" {
		return nil, mustBe(`a table such as { "Name", { "Size", align = "end" } }`, value)
	}
	items, err := listItems(table)
	if err != nil {
		return nil, err
	}
	columns := make([]*Node, len(items))
	for i, item := range items {
		if absent(item) {
			columns[i] = &Node{Kind: "column"}
			continue
		}
		if column, ok := item.(*glua.LTable); ok && nodeKind(column) == "" {
			if columns[i], err = r.table(column, "column"); err != nil {
				return nil, err
			}
			continue
		}
		title, err := inlineOption(r, item)
		if err != nil {
			return nil, fmt.Errorf("must be titles or tables, but column %d is %s", i+1, given(item))
		}
		columns[i] = &Node{Kind: "column", Props: map[string]any{"title": title}}
	}
	return columns, nil
}

// mustBe says that a value is not what it has to be.
func mustBe(want string, value glua.LValue) error {
	return fmt.Errorf("must be %s, not %s", want, given(value))
}

// given names a value in an error the way the plugin wrote it.
func given(value glua.LValue) string {
	switch v := value.(type) {
	case glua.LString:
		if len(v) > 40 {
			return "a long string"
		}
		return strconv.Quote(string(v))
	case glua.LNumber:
		return v.String()
	case *glua.LTable:
		if kind := nodeKind(v); kind != "" {
			return "a crush.ui." + kind
		}
	}
	return describe(value)
}

// ThemeColors are the names a view can use for the colors of the theme.
//
// They are those of styles.PaletteFields, which this package can't import. A
// test in internal/ui/nodes keeps the two the same.
var ThemeColors = []string{
	"primary", "secondary", "accent", "keyword",
	"fg_base", "fg_subtle", "fg_more_subtle", "fg_most_subtle",
	"bg_base", "bg_most_visible", "bg_less_visible", "bg_least_visible",
	"on_primary", "separator",
	"destructive", "destructive_subtle", "error", "warning", "warning_subtle",
	"attention", "busy", "info", "info_more_subtle", "info_most_subtle",
	"success", "success_more_subtle", "success_most_subtle",
	"diff_insert_fg", "diff_insert_code_bg", "diff_insert_gutter_bg",
	"diff_delete_fg", "diff_delete_code_bg", "diff_delete_gutter_bg",
	"yolo", "plan", "plan_more_subtle",
	"button", "button_subtle", "button_inactive", "button_hovered",
	"ansi_black", "ansi_red", "ansi_green", "ansi_yellow",
	"ansi_blue", "ansi_magenta", "ansi_cyan", "ansi_white",
	"ansi_bright_black", "ansi_bright_red", "ansi_bright_green", "ansi_bright_yellow",
	"ansi_bright_blue", "ansi_bright_magenta", "ansi_bright_cyan", "ansi_bright_white",
}

// charmtones are the lowercase names of the Charmtone colors.
var charmtones = func() map[string]bool {
	// The first two are what the theme files call colors that Charmtone
	// has since renamed.
	names := map[string]bool{"ash": true, "charcoal": true}
	for _, key := range tone.Keys() {
		names[strings.ToLower(key.String())] = true
	}
	return names
}()

// isColor reports whether a view can use a color. It agrees with
// styles.Tokens.Color.
func isColor(name string) bool {
	if hex, ok := strings.CutPrefix(name, "#"); ok {
		_, err := strconv.ParseUint(hex, 16, 32)
		return err == nil && (len(hex) == 3 || len(hex) == 6)
	}
	if n, err := strconv.ParseUint(name, 10, 8); err == nil {
		return strconv.FormatUint(n, 10) == name
	}
	return slices.Contains(ThemeColors, name) || charmtones[strings.ToLower(name)]
}
