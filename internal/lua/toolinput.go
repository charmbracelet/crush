package lua

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	glua "github.com/yuin/gopher-lua"
)

// schemaTypes are the types of JSON Schema. Parameters have any but the last.
var schemaTypes = []string{"string", "number", "integer", "boolean", "array", "object", "null"}

// typeWords are the types as an error message calls them.
var typeWords = map[string]string{
	"string":  "a string",
	"number":  "a number",
	"integer": "an integer",
	"boolean": "true or false",
	"array":   "a list",
	"object":  "an object",
	"null":    "null",
}

// paramName is what providers accept as the name of a parameter.
var paramName = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,64}$`)

// paramsSchema turns the short form of a tool's parameters into a JSON
// Schema. It maps names to a description, or to { type, description, enum =
// {...}, default = ..., items = type }. A parameter whose name ends in "?" is
// optional, and so is one with a default.
func paramsSchema(L *glua.LState, value glua.LValue) (map[string]any, error) {
	table, ok := value.(*glua.LTable)
	if !ok {
		return nil, fmt.Errorf("params must be a table of names and descriptions, not %s", describe(value))
	}
	if table.Len() > 0 {
		return nil, errors.New("params needs names, as in { city = \"The city\" }")
	}
	given := map[string]glua.LValue{}
	table.ForEach(func(key, value glua.LValue) { given[keyString(key)] = value })
	properties := map[string]any{}
	required := []any{}
	// Lua's tables have no order, but a model's prompt cache needs one.
	for _, key := range slices.Sorted(maps.Keys(given)) {
		name, optional := strings.CutSuffix(key, "?")
		if !paramName.MatchString(name) {
			return nil, fmt.Errorf("the name of the parameter %q must be letters, digits, _, . and -, at most 64 of them", name)
		}
		def, err := paramSchema(L, given[key])
		if err != nil {
			return nil, at("params."+name, err)
		}
		properties[name] = def
		if _, hasDefault := def["default"]; !optional && !hasDefault {
			required = append(required, name)
		}
	}
	return map[string]any{"type": "object", "properties": properties, "required": required}, nil
}

func paramSchema(L *glua.LState, value glua.LValue) (map[string]any, error) {
	if description, ok := value.(glua.LString); ok {
		return map[string]any{"type": "string", "description": string(description)}, nil
	}
	table, ok := value.(*glua.LTable)
	if !ok {
		return nil, fmt.Errorf("it must be a description or { type, description }, not %s", describe(value))
	}
	s := spec{table: named(L, table, "type", "description")}
	kind, items := s.str("type", "string"), s.str("items", "")
	def := map[string]any{"type": kind}
	if description := s.str("description", ""); description != "" {
		def["description"] = description
	}
	enum, fallback := s.get("enum"), s.get("default")
	if err := s.done(); err != nil {
		return nil, err
	}
	for _, name := range []string{kind, items} {
		if types := schemaTypes[:len(schemaTypes)-1]; name != "" && !slices.Contains(types, name) {
			return nil, fmt.Errorf("there is no type %q%s; the types are %s", name, suggest(name, types), joinWords(types))
		}
	}
	if items != "" {
		if kind != "array" {
			return nil, fmt.Errorf("items is for the type array, not %s", kind)
		}
		def["items"] = map[string]any{"type": items}
	}
	var f fitter
	if enum != glua.LNil {
		value, err := fromLua(enum)
		if err != nil {
			return nil, at("enum", err)
		}
		values, ok := value.([]any)
		if !ok {
			return nil, errors.New("enum must be a list of the values to choose from")
		}
		for i := range values {
			values[i] = f.value(def, "enum", values[i])
		}
		def["enum"] = values
	}
	if fallback != glua.LNil {
		value, err := fromLua(fallback)
		if err != nil {
			return nil, at("default", err)
		}
		def["default"] = f.value(def, "default", value)
	}
	if len(f.problems) > 0 {
		return nil, errors.New(f.problems[0])
	}
	return def, nil
}

// named returns a copy of a table whose list part has names, so that
// { "integer", "How many" } can be read as { type = "integer", description =
// "How many" }.
func named(L *glua.LState, table *glua.LTable, names ...string) *glua.LTable {
	fields := L.NewTable()
	table.ForEach(func(key, value glua.LValue) {
		if i, ok := key.(glua.LNumber); ok && i >= 1 && int(i) <= len(names) {
			key = glua.LString(names[int(i)-1])
		}
		fields.RawSet(key, value)
	})
	return fields
}

// schemaFromLua reads a JSON Schema that describes a tool's input.
func schemaFromLua(value glua.LValue) (map[string]any, error) {
	schema, err := mapFromLua(value)
	if err != nil {
		return nil, at("schema", err)
	}
	if _, ok := schema["properties"].(map[string]any); !ok {
		return nil, errors.New("schema must describe an object: { type = \"object\", properties = { ... }, required = { ... } }")
	}
	if err := checkSchema(schema); err != nil {
		return nil, at("schema", err)
	}
	properties, required := SchemaFields(schema)
	for name := range properties {
		if !paramName.MatchString(name) {
			return nil, fmt.Errorf("schema: the name of the property %q must be letters, digits, _, . and -, at most 64 of them", name)
		}
	}
	for _, name := range required {
		if _, ok := properties[name]; !ok {
			return nil, fmt.Errorf("schema: %q is required but not one of the properties", name)
		}
	}
	return schema, nil
}

// checkSchema finds the mistakes for which providers turn down a request,
// and with it every one of the session.
func checkSchema(schema map[string]any) error {
	for _, field := range []string{"required", "enum", "anyOf", "oneOf", "allOf"} {
		switch value := schema[field].(type) {
		case nil, []any:
		case map[string]any:
			if len(value) > 0 {
				return fmt.Errorf("%s must be a list", field)
			}
			// Lua has no empty lists, only empty tables.
			delete(schema, field)
		default:
			return fmt.Errorf("%s must be a list", field)
		}
	}
	types := typeNames(schema["type"])
	if schema["type"] != nil && len(types) == 0 {
		return errors.New("type must be the name of a type")
	}
	for _, name := range types {
		if !slices.Contains(schemaTypes, name) {
			return fmt.Errorf("there is no type %q%s; the types are %s", name, suggest(name, schemaTypes), joinWords(schemaTypes))
		}
	}
	for _, field := range []string{"properties", "items"} {
		value, ok := schema[field]
		if !ok {
			continue
		}
		inner, ok := value.(map[string]any)
		if !ok {
			return fmt.Errorf("%s must be a table with named fields", field)
		}
		if field == "items" {
			if err := checkSchema(inner); err != nil {
				return at(field, err)
			}
			continue
		}
		for _, name := range slices.Sorted(maps.Keys(inner)) {
			property, ok := inner[name].(map[string]any)
			if !ok {
				return fmt.Errorf("%s must be a table, such as { type = \"string\", description = \"...\" }", name)
			}
			if err := checkSchema(property); err != nil {
				return at(name, err)
			}
		}
	}
	return nil
}

// SchemaFields returns the properties of a JSON Schema and the names of those
// that are required.
func SchemaFields(schema map[string]any) (properties map[string]any, required []string) {
	properties, _ = schema["properties"].(map[string]any)
	for _, name := range listOf(schema["required"]) {
		if s, ok := name.(string); ok {
			required = append(required, s)
		}
	}
	return properties, required
}

func typeNames(value any) []string {
	if name, ok := value.(string); ok {
		return []string{name}
	}
	var names []string
	for _, name := range listOf(value) {
		if s, ok := name.(string); ok {
			names = append(names, s)
		}
	}
	return names
}

func listOf(value any) []any {
	switch v := value.(type) {
	case []any:
		return v
	case []string:
		values := make([]any, len(v))
		for i, s := range v {
			values[i] = s
		}
		return values
	}
	return nil
}

// ParseInput reads the input of a tool call, which is a JSON object, or
// nothing for a call without parameters.
func ParseInput(text string) (map[string]any, error) {
	var input map[string]any
	if strings.TrimSpace(text) != "" {
		decoder := json.NewDecoder(strings.NewReader(text))
		// A number may turn out to be meant as a string, such as an ID with
		// more digits than a float holds.
		decoder.UseNumber()
		if err := decoder.Decode(&input); err != nil {
			return nil, fmt.Errorf("the input must be a JSON object: %w", err)
		}
	}
	if input == nil {
		input = map[string]any{}
	}
	return input, nil
}

// FitInput checks the input of a tool call against the properties of a JSON
// Schema and which of them are required, and fills in defaults. Models mix up
// types, so a value that can only be meant one way is converted, such as "3"
// for a number. The error names everything that does not fit.
func FitInput(properties map[string]any, required []string, input map[string]any) error {
	var f fitter
	f.object(properties, required, "", input)
	if len(f.problems) == 0 {
		return nil
	}
	return errors.New(strings.Join(f.problems, "; "))
}

type fitter struct {
	problems []string
}

func (f *fitter) failf(format string, args ...any) {
	f.problems = append(f.problems, fmt.Sprintf(format, args...))
}

func (f *fitter) object(properties map[string]any, required []string, path string, input map[string]any) {
	for _, name := range slices.Sorted(maps.Keys(properties)) {
		schema, _ := properties[name].(map[string]any)
		value := input[name]
		// Models write null for what they leave out, or an empty string,
		// even where that would be wrong.
		if value == "" && !slices.Contains(required, name) {
			var test fitter
			if test.value(schema, "", value); len(test.problems) > 0 {
				value = nil
			}
		}
		if value != nil {
			input[name] = f.value(schema, path+name, value)
			continue
		}
		delete(input, name)
		if fallback := schema["default"]; fallback != nil {
			input[name] = fallback
		}
	}
	for _, name := range required {
		if _, ok := input[name]; !ok {
			f.failf("%q is missing", path+name)
		}
	}
}

func (f *fitter) value(schema map[string]any, path string, value any) any {
	if types := typeNames(schema["type"]); len(types) > 0 {
		fitted, ok := fitType(types, value)
		if !ok {
			words := make([]string, len(types))
			for i, name := range types {
				words[i] = typeWords[name]
			}
			f.failf("%q must be %s, not %s", path, strings.Join(words, " or "), short(value))
			return value
		}
		value = fitted
	}
	if n, ok := value.(json.Number); ok {
		value, _ = n.Float64()
	}
	enum := listOf(schema["enum"])
	if len(enum) > 0 && !slices.ContainsFunc(enum, func(v any) bool { return reflect.DeepEqual(v, value) }) {
		words := make([]string, len(enum))
		for i, v := range enum {
			words[i] = short(v)
		}
		f.failf("%q must be one of %s, not %s", path, strings.Join(words, ", "), short(value))
		return value
	}
	switch v := value.(type) {
	case []any:
		if items, ok := schema["items"].(map[string]any); ok {
			for i := range v {
				v[i] = f.value(items, fmt.Sprintf("%s[%d]", path, i), v[i])
			}
		}
	case map[string]any:
		properties, required := SchemaFields(schema)
		f.object(properties, required, path+".", v)
	}
	return value
}

// fitType returns value as one of the types, converted if none is its own.
func fitType(types []string, value any) (any, bool) {
	if slices.ContainsFunc(types, func(t string) bool { return hasType(value, t) }) {
		return value, true
	}
	for _, t := range types {
		if converted, ok := convert(value, t); ok {
			return converted, true
		}
	}
	return nil, false
}

func hasType(value any, name string) bool {
	switch v := value.(type) {
	case nil:
		return name == "null"
	case string:
		return name == "string"
	case bool:
		return name == "boolean"
	case []any:
		return name == "array"
	case map[string]any:
		return name == "object"
	case float64:
		return name == "number" || name == "integer" && v == math.Trunc(v)
	case json.Number:
		f, err := v.Float64()
		return err == nil && hasType(f, name)
	}
	return false
}

func convert(value any, name string) (any, bool) {
	switch v := value.(type) {
	case string:
		// "3", "true" or a list written as a string.
		if name == "boolean" {
			v = strings.ToLower(v)
		}
		var parsed any
		err := json.Unmarshal([]byte(v), &parsed)
		return parsed, err == nil && parsed != nil && hasType(parsed, name)
	case json.Number:
		return v.String(), name == "string"
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64), name == "string"
	case bool:
		return strconv.FormatBool(v), name == "string"
	case map[string]any:
		// An empty table from Lua.
		return []any{}, name == "array" && len(v) == 0
	}
	return nil, false
}

// short is a value as an error message shows it.
func short(value any) string {
	text, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprint(value)
	}
	if runes := []rune(string(text)); len(runes) > 60 {
		return string(runes[:59]) + "…"
	}
	return string(text)
}
