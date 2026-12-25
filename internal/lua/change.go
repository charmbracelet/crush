package lua

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	glua "github.com/yuin/gopher-lua"
)

// fieldKind is what a field of an event has to be when a handler sets it, in
// the words of the error message.
type fieldKind string

const (
	wantText   fieldKind = "a string"
	wantNumber fieldKind = "a number"
	wantTable  fieldKind = "a table"
	wantList   fieldKind = "a list"
	wantNames  fieldKind = "a list of strings"
)

// read returns the value a handler left in a field, and false if it is of
// another kind.
func (k fieldKind) read(value any) (any, bool) {
	switch k {
	case wantText:
		text, ok := value.(string)
		return text, ok
	case wantNumber:
		number, ok := value.(float64)
		return number, ok
	case wantList, wantNames:
		list, ok := List(value)
		ok = ok && (k == wantList || !slices.ContainsFunc(list, func(item any) bool {
			_, isText := item.(string)
			return !isText
		}))
		return list, ok
	}
	_, isList := value.([]any)
	_, isMap := value.(map[string]any)
	return value, isList || isMap
}

// List returns a value from Lua as a list, and false if it is not one. It
// closes the holes that `list[i] = nil` leaves, which make a list look like a
// map with numbers for names.
func List(value any) ([]any, bool) {
	fields, ok := value.(map[string]any)
	if !ok {
		list, ok := value.([]any)
		return list, ok
	}
	items := make(map[int]any, len(fields))
	for name, item := range fields {
		i, err := strconv.Atoi(name)
		if err != nil {
			return nil, false
		}
		items[i] = item
	}
	list := make([]any, 0, len(items))
	for _, i := range slices.Sorted(maps.Keys(items)) {
		list = append(list, items[i])
	}
	return list, true
}

// maxEventDepth is how deep an event may nest: as deep as a tool's input can,
// or the model could nest something in there that loses a handler its changes.
const maxEventDepth = 10_001

// readBack returns the event that a handler was given as table, the way the
// handler left it.
func (s eventSpec) readBack(before Event, table *glua.LTable) (Event, error) {
	fields, err := mapFromLuaAt(table, maxDepth-maxEventDepth)
	if err != nil {
		return nil, err
	}
	for name, kind := range s.changes {
		if fields[name] == nil && before[name] == nil {
			continue
		}
		value, ok := kind.read(fields[name])
		if !ok {
			return nil, fmt.Errorf("%s must be %s, not %s", name, kind, describe(table.RawGetString(name)))
		}
		fields[name] = value
	}
	after, err := restore(map[string]any(before), fields)
	if err != nil {
		return nil, err
	}
	return after.(map[string]any), nil
}

// restore returns what a value became in Lua, with every part nobody changed
// as it was before. Lua has one kind of number, can't tell an empty list from
// an empty map and drops nil, so a value that only went through it may look
// different, and JSON would come back in another order. A value given as
// [json.RawMessage] comes back as one.
func restore(before, after any) (any, error) {
	if Same(before, after) {
		return before, nil
	}
	_, isJSON := before.(json.RawMessage)
	before = plain(before)
	var err error
	switch value := after.(type) {
	case string:
		after = strings.ToValidUTF8(value, "\uFFFD")
	case float64:
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return nil, fmt.Errorf("%v is not a usable number", value)
		}
	case []any:
		old, _ := before.([]any)
		for i, item := range value {
			var was any
			if i < len(old) {
				was = old[i]
			}
			if value[i], err = restore(was, item); err != nil {
				return nil, at(fmt.Sprintf("item %d", i+1), err)
			}
		}
	case map[string]any:
		old, _ := before.(map[string]any)
		for name, field := range value {
			if value[name], err = restore(old[name], field); err != nil {
				return nil, at(name, err)
			}
		}
	}
	if !isJSON {
		return after, nil
	}
	data, err := json.Marshal(after)
	return json.RawMessage(data), err
}
