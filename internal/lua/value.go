package lua

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"

	glua "github.com/yuin/gopher-lua"
)

// maxDepth is how deep a table may nest when it is converted, which also
// catches tables that contain themselves.
const maxDepth = 64

var errTooDeep = errors.New("the table nests too deeply or contains itself")

// arrayMark is the metatable of tables that are arrays even when empty, see
// crush.json.array.
const arrayMark = "crush.array"

// jsonNull is crush.json.null. It stands for a null where Lua's nil would
// leave nothing behind, such as in a list. All plugins share it, so its
// metatable is protected.
var jsonNull = newNull()

func newNull() *glua.LUserData {
	meta := &glua.LTable{Metatable: glua.LNil}
	meta.RawSetString("__metatable", glua.LFalse)
	meta.RawSetString("__tostring", &glua.LFunction{IsG: true, GFunction: func(L *glua.LState) int {
		L.Push(glua.LString("null"))
		return 1
	}})
	return &glua.LUserData{Metatable: meta}
}

// toLua converts a Go value to Lua: maps and slices become tables, and
// anything else that is not a plain value goes through its JSON form.
func toLua(L *glua.LState, value any) glua.LValue {
	switch v := value.(type) {
	case nil:
		return glua.LNil
	case glua.LValue:
		return v
	case bool:
		return glua.LBool(v)
	case string:
		return glua.LString(v)
	case []byte:
		return glua.LString(v)
	case int:
		return glua.LNumber(v)
	case int64:
		return glua.LNumber(v)
	case float64:
		return glua.LNumber(v)
	case json.Number:
		f, _ := v.Float64()
		return glua.LNumber(f)
	case []any:
		return arrayToLua(L, v)
	case []string:
		return arrayToLua(L, v)
	case []map[string]any:
		return arrayToLua(L, v)
	case map[string]any:
		return mapToLua(L, v)
	case Event:
		return mapToLua(L, v)
	case map[string]string:
		return mapToLua(L, v)
	}
	data, err := json.Marshal(value)
	if err != nil {
		return glua.LString(fmt.Sprint(value))
	}
	// A number that no float holds, such as 1e999, must not cost the rest.
	return toLua(L, plain(json.RawMessage(data)))
}

func arrayToLua[T any](L *glua.LState, values []T) *glua.LTable {
	table := L.CreateTable(len(values), 0)
	for _, v := range values {
		table.Append(toLua(L, v))
	}
	if len(values) == 0 {
		markArray(L, table)
	}
	return table
}

func mapToLua[T any](L *glua.LState, values map[string]T) *glua.LTable {
	table := L.CreateTable(0, len(values))
	// pairs goes through a table in the order it was filled.
	for _, k := range slices.Sorted(maps.Keys(values)) {
		table.RawSetString(k, toLua(L, values[k]))
	}
	return table
}

// fromLua converts a Lua value to Go as JSON would have it: tables become a
// map or, when their keys are 1 to n, a slice. An empty table is a map unless
// crush.json.array made it. Functions cannot be converted.
func fromLua(value glua.LValue) (any, error) {
	return fromLuaAt(value, 0)
}

func fromLuaAt(value glua.LValue, depth int) (any, error) {
	if depth > maxDepth {
		return nil, errTooDeep
	}
	switch v := value.(type) {
	case nil, *glua.LNilType:
		return nil, nil
	case glua.LBool:
		return bool(v), nil
	case glua.LString:
		return string(v), nil
	case glua.LNumber:
		return float64(v), nil
	case *glua.LTable:
		return tableToGo(v, depth)
	case *glua.LUserData:
		if v == jsonNull {
			return nil, nil
		}
	}
	return nil, fmt.Errorf("can't use a %s as a value", value.Type())
}

func tableToGo(table *glua.LTable, depth int) (any, error) {
	if isList(table) {
		n := table.Len()
		values := make([]any, 0, n)
		for i := 1; i <= n; i++ {
			v, err := fromLuaAt(table.RawGetInt(i), depth+1)
			if err != nil {
				return nil, at(fmt.Sprintf("item %d", i), err)
			}
			values = append(values, v)
		}
		return values, nil
	}
	values := make(map[string]any)
	var failed error
	table.ForEach(func(key, value glua.LValue) {
		if failed != nil {
			return
		}
		v, err := fromLuaAt(value, depth+1)
		if err != nil {
			failed = at(keyString(key), err)
			return
		}
		values[keyString(key)] = v
	})
	return values, failed
}

// at says where in a table err is. A table that contains itself would name
// the same place over and over.
func at(place string, err error) error {
	if errors.Is(err, errTooDeep) {
		return err
	}
	return fmt.Errorf("%s: %w", place, err)
}

// isList reports whether the table is a list: its keys are 1 to n, or it is
// empty and crush.json.array made it.
func isList(table *glua.LTable) bool {
	n, size, list := table.Len(), 0, true
	table.ForEach(func(key, _ glua.LValue) {
		size++
		i, ok := key.(glua.LNumber)
		list = list && ok && float64(i) == math.Trunc(float64(i)) && i >= 1 && int(i) <= n
	})
	return list && size == n && (size > 0 || isArray(table))
}

// isArray reports whether crush.json.array made the table.
func isArray(table *glua.LTable) bool {
	meta, ok := table.Metatable.(*glua.LTable)
	return ok && meta.RawGetString(arrayMark) == glua.LTrue
}

// markArray makes the table an array even when it is empty. A metatable it
// already has stays.
func markArray(L *glua.LState, table *glua.LTable) {
	meta, ok := table.Metatable.(*glua.LTable)
	if !ok {
		meta = L.NewTypeMetatable(arrayMark)
		table.Metatable = meta
	}
	meta.RawSetString(arrayMark, glua.LTrue)
}

// keyString is a table key as JSON writes it: 1, not 1.0.
func keyString(key glua.LValue) string {
	if n, ok := key.(glua.LNumber); ok && float64(n) == math.Trunc(float64(n)) {
		return fmt.Sprintf("%d", int64(n))
	}
	return key.String()
}

// mapFromLua converts a table to a map. An empty or missing one is empty.
func mapFromLua(value glua.LValue) (map[string]any, error) {
	return mapFromLuaAt(value, 0)
}

func mapFromLuaAt(value glua.LValue, depth int) (map[string]any, error) {
	v, err := fromLuaAt(value, depth)
	if err != nil {
		return nil, err
	}
	switch v := v.(type) {
	case nil:
		return map[string]any{}, nil
	case map[string]any:
		return v, nil
	case []any:
		if len(v) == 0 {
			return map[string]any{}, nil
		}
	}
	return nil, fmt.Errorf("expected a table with named fields, got %s", describe(value))
}

// stringsFromLua reads a string or a list of strings.
func stringsFromLua(value glua.LValue) ([]string, error) {
	switch v := value.(type) {
	case nil, *glua.LNilType:
		return nil, nil
	case glua.LString:
		return []string{string(v)}, nil
	case *glua.LTable:
		var values []string
		for i := 1; i <= v.Len(); i++ {
			s, ok := v.RawGetInt(i).(glua.LString)
			if !ok {
				return nil, fmt.Errorf("expected a list of strings, but item %d is %s", i, describe(v.RawGetInt(i)))
			}
			values = append(values, string(s))
		}
		return values, nil
	}
	return nil, fmt.Errorf("expected a string or a list of strings, got %s", describe(value))
}

// describe names a value's type for an error message.
func describe(value glua.LValue) string {
	switch value.Type() {
	case glua.LTNil:
		return "nothing"
	case glua.LTTable, glua.LTNumber, glua.LTString, glua.LTFunction, glua.LTBool:
		return "a " + value.Type().String()
	}
	return value.Type().String()
}

// spec reads the options table of a registration, such as crush.command's.
// It collects the first problem so that callers check once, and rejects
// fields nobody asked for, which are typos.
type spec struct {
	table *glua.LTable
	known []string
	err   error
}

func (s *spec) get(name string) glua.LValue {
	s.known = append(s.known, name)
	return s.table.RawGetString(name)
}

func (s *spec) fail(name, want string, got glua.LValue) {
	if s.err == nil {
		s.err = fmt.Errorf("%s must be %s, not %s", name, want, describe(got))
	}
}

// str returns a string field, or fallback when it is missing.
func (s *spec) str(name, fallback string) string {
	switch v := s.get(name).(type) {
	case *glua.LNilType:
		return fallback
	case glua.LString:
		return string(v)
	default:
		s.fail(name, "a string", v)
		return fallback
	}
}

// num returns a number field, or fallback when it is missing.
func (s *spec) num(name string, fallback float64) float64 {
	switch v := s.get(name).(type) {
	case *glua.LNilType:
		return fallback
	case glua.LNumber:
		return float64(v)
	default:
		s.fail(name, "a number", v)
		return fallback
	}
}

// flag returns a boolean field, or fallback when it is missing.
func (s *spec) flag(name string, fallback bool) bool {
	switch v := s.get(name).(type) {
	case *glua.LNilType:
		return fallback
	case glua.LBool:
		return bool(v)
	default:
		s.fail(name, "true or false", v)
		return fallback
	}
}

// fn returns a function field, or nil when it is missing.
func (s *spec) fn(name string) *glua.LFunction {
	switch v := s.get(name).(type) {
	case *glua.LNilType:
		return nil
	case *glua.LFunction:
		return v
	default:
		s.fail(name, "a function", v)
		return nil
	}
}

// done returns the first problem with the table, unknown fields included.
func (s *spec) done() error {
	if s.err != nil {
		return s.err
	}
	var unknown []string
	s.table.ForEach(func(key, _ glua.LValue) {
		if name := keyString(key); !slices.Contains(s.known, name) {
			unknown = append(unknown, name)
		}
	})
	if len(unknown) == 0 {
		return nil
	}
	slices.Sort(unknown)
	known := slices.Clone(s.known)
	slices.Sort(known)
	return fmt.Errorf("unknown field %q; the fields are %s", unknown[0], joinWords(known))
}

// joinWords lists words as a sentence does.
func joinWords(words []string) string {
	switch len(words) {
	case 0:
		return ""
	case 1:
		return words[0]
	}
	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}

// suggest returns ` (did you mean "x"?)` for the known word closest to a
// misspelled one, or "" if none is close.
func suggest(word string, known []string) string {
	best := closest(word, known)
	if best == "" {
		return ""
	}
	return fmt.Sprintf(" (did you mean %q?)", best)
}

// closest returns the known word a misspelled one stands for, or "" if none
// is close.
func closest(word string, known []string) string {
	best, bestDistance := "", max(2, len(word)/3)+1
	for _, candidate := range slices.Sorted(slices.Values(known)) {
		if d := editDistance(word, candidate); d < bestDistance {
			best, bestDistance = candidate, d
		}
	}
	return best
}

// editDistance counts the edits that turn a into b.
func editDistance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := range len(a) {
		diagonal := row[0]
		row[0] = i + 1
		for j := range len(b) {
			cost := 1
			if a[i] == b[j] {
				cost = 0
			}
			diagonal, row[j+1] = row[j+1], min(diagonal+cost, row[j]+1, row[j+1]+1)
		}
	}
	return row[len(b)]
}

// Same reports whether after is what a trip through Lua makes of before, so
// that nobody changed it.
func Same(before, after any) bool {
	switch before := plain(before).(type) {
	case nil:
		return after == nil
	case json.Number:
		f, _ := before.Float64()
		return after == f
	case []any:
		before = slices.DeleteFunc(slices.Clone(before), func(item any) bool { return item == nil })
		if len(before) == 0 {
			return isEmptyTable(after)
		}
		list, ok := after.([]any)
		return ok && slices.EqualFunc(before, list, Same)
	case map[string]any:
		before = maps.Clone(before)
		maps.DeleteFunc(before, func(_ string, field any) bool { return field == nil })
		if len(before) == 0 {
			return isEmptyTable(after)
		}
		fields, ok := after.(map[string]any)
		return ok && maps.EqualFunc(before, fields, Same)
	default:
		return before == after
	}
}

func isEmptyTable(value any) bool {
	switch v := value.(type) {
	case []any:
		return len(v) == 0
	case map[string]any:
		return len(v) == 0
	}
	return false
}

// plain turns a value into what JSON is made of: nil, bool, string, a number,
// []any and map[string]any.
func plain(value any) any {
	switch v := value.(type) {
	case nil, bool, string, float64, json.Number, []any, map[string]any:
		return v
	case int:
		return float64(v)
	case int64:
		return float64(v)
	case Event:
		return map[string]any(v)
	case []string:
		return plainList(v)
	case []map[string]any:
		return plainList(v)
	}
	data, ok := value.(json.RawMessage)
	if !ok {
		data, _ = json.Marshal(value)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var generic any
	if err := decoder.Decode(&generic); err != nil {
		return string(data)
	}
	return generic
}

func plainList[T any](values []T) []any {
	list := make([]any, len(values))
	for i, v := range values {
		list[i] = v
	}
	return list
}
