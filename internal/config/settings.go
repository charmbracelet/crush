package config

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/charmbracelet/crush/internal/hooks"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/tidwall/gjson"
)

// SettingPath returns the key that [ConfigStore.SetConfigField] and
// [ConfigStore.RemoveConfigField] take for the setting that names lead to,
// whatever characters they have.
func SettingPath(names ...string) string {
	keys := make([]string, len(names))
	for i, name := range names {
		keys[i] = gjson.Escape(name)
		// The colon says that 12 is a name rather than a place in a list.
		if strings.HasPrefix(name, ":") || strings.Trim(name, "0123456789") == "" {
			keys[i] = ":" + keys[i]
		}
	}
	return strings.Join(keys, ".")
}

// settingNames is the reverse of [SettingPath].
func settingNames(key string) []string {
	var names []string
	var name []byte
	start := true
	for i := 0; i < len(key); i++ {
		switch c := key[i]; {
		case c == '.':
			names, name, start = append(names, string(name)), nil, true
			continue
		case c == ':' && start:
		case c == '\\' && i+1 < len(key):
			i++
			name = append(name, key[i])
		default:
			name = append(name, c)
		}
		start = false
	}
	return append(names, string(name))
}

// canonical returns path with the event of a hook spelled as [Config] has it.
// Others can be written too, such as pre_tool_use.
func canonical(path []string) []string {
	if len(path) > 1 && path[0] == "hooks" {
		if event, ok := hooks.NormalizeEvent(path[1]); ok {
			return slices.Concat([]string{"hooks", event}, path[2:])
		}
	}
	return path
}

// setting is what the place of a setting in [Config] tells about it.
type setting struct {
	// typ is its type without pointers, any where everything goes.
	typ reflect.Type
	// choices are the values it can have, nil if there is no such list.
	choices []string
}

// newSetting returns the setting that a value of type t is. tag is what the
// JSON schema is made of.
func newSetting(t reflect.Type, tag string) setting {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	// The map in a csync.Map, as the JSON schema has it too.
	if alias, ok := reflect.Zero(t).Interface().(interface{ JSONSchemaAlias() any }); ok {
		t = reflect.TypeOf(alias.JSONSchemaAlias())
	}
	s := setting{typ: t}
	for option := range strings.SplitSeq(tag, ",") {
		if choice, ok := strings.CutPrefix(option, "enum="); ok {
			s.choices = append(s.choices, choice)
		}
	}
	return s
}

// settingAt returns the setting that path leads to.
func settingAt(path []string) (setting, error) {
	s := newSetting(reflect.TypeFor[Config](), "")
	for i, name := range path {
		var err error
		if s, err = s.child(path[:i], name); err != nil {
			return setting{}, err
		}
	}
	return s, nil
}

// isSection reports whether the setting has others below it, by name.
func (s setting) isSection() bool {
	return s.typ.Kind() == reflect.Struct || s.typ.Kind() == reflect.Map
}

// child returns the setting called name in the section at path.
func (s setting) child(path []string, name string) (setting, error) {
	switch s.typ.Kind() {
	case reflect.Interface:
		return s, nil
	case reflect.Map:
		if names := s.names(); names == nil || slices.Contains(names, name) {
			return newSetting(s.typ.Elem(), ""), nil
		}
	case reflect.Struct:
		for f := range s.typ.Fields() {
			if name == "" || jsonName(f) != name {
				continue
			}
			if f.Name == "ReasoningEffort" {
				// Models have others than the ones listed.
				return newSetting(f.Type, ""), nil
			}
			return newSetting(f.Type, f.Tag.Get("jsonschema")), nil
		}
	default:
		return setting{}, fmt.Errorf("%s is a value, it has no %q", settingName(path), name)
	}
	return setting{}, &lua.UnknownNameError{In: path, Name: name, Known: s.names()}
}

// names returns the names that a section can have, nil for any.
func (s setting) names() []string {
	switch {
	case s.typ.Kind() == reflect.Struct:
		var names []string
		for f := range s.typ.Fields() {
			if name := jsonName(f); name != "" && f.Tag.Get("jsonschema") != "-" {
				names = append(names, name)
			}
		}
		return names
	case s.typ.Kind() == reflect.Map && s.typ.Key() == reflect.TypeFor[SelectedModelType]():
		return []string{string(SelectedModelTypeLarge), string(SelectedModelTypeSmall)}
	}
	return nil
}

// jsonName returns what JSON calls a field, "" if it leaves the field out.
func jsonName(f reflect.StructField) string {
	name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
	if name == "-" {
		return ""
	}
	return name
}

// settingName is how Lua code spells a setting.
func settingName(path []string) string { return "crush.config." + strings.Join(path, ".") }

// fit returns value, which came from Lua, as the setting at path needs it. The
// error says what is wrong with it.
func (s setting) fit(path []string, value any) (any, error) {
	want := ""
	switch s.typ.Kind() {
	case reflect.Struct, reflect.Map:
		if table, ok := value.(map[string]any); ok {
			fitted := make(map[string]any, len(table))
			for _, name := range slices.Sorted(maps.Keys(table)) {
				child, err := s.child(path, name)
				if err != nil {
					return nil, err
				}
				at := canonical(append(slices.Clone(path), name))
				own, err := child.fit(at, table[name])
				if err != nil {
					return nil, err
				}
				name = at[len(path)]
				fitted[name] = merge(at, fitted[name], own)
			}
			return fitted, nil
		}
		want = "a table with names"
	case reflect.Slice:
		list, ok := value.([]any)
		if table, isTable := value.(map[string]any); isTable && len(table) == 0 {
			// To Lua an empty list is just an empty table.
			list, ok = []any{}, true
		}
		if ok {
			fitted := make([]any, len(list))
			for i, item := range list {
				at := slices.Clone(path)
				at[len(at)-1] += fmt.Sprintf("[%d]", i+1)
				var err error
				if fitted[i], err = newSetting(s.typ.Elem(), "").fit(at, item); err != nil {
					return nil, err
				}
			}
			return fitted, nil
		}
		want = "a list"
	case reflect.String:
		text, ok := value.(string)
		if ok && s.choices != nil && text != "" && !slices.Contains(s.choices, text) {
			return nil, fmt.Errorf("%s can't be %q, only %s", settingName(path), text, strings.Join(s.choices, ", "))
		}
		if !ok {
			want = "a string"
		}
	case reflect.Bool:
		if _, ok := value.(bool); !ok {
			want = "true or false"
		}
	case reflect.Int, reflect.Int64:
		if n, ok := value.(float64); !ok || n != math.Trunc(n) || math.Abs(n) > 1<<53 {
			want = "a whole number"
		}
	case reflect.Float64:
		if _, ok := value.(float64); !ok {
			want = "a number"
		}
	}
	if want != "" {
		return nil, fmt.Errorf("%s must be %s, not %s", settingName(path), want, describeValue(value))
	}
	// This also finds what JSON can't have, such as an infinite number.
	data, err := json.Marshal(value)
	if err == nil {
		err = json.Unmarshal(data, reflect.New(s.typ).Interface())
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", settingName(path), err)
	}
	return value, nil
}

func describeValue(value any) string {
	switch v := value.(type) {
	case nil:
		return "nothing"
	case bool:
		return strconv.FormatBool(v)
	case float64:
		return strconv.FormatFloat(v, 'g', -1, 64)
	case string:
		return "a string"
	case []any:
		return "a list"
	}
	return "a table"
}

// lookup returns what cfg has at path as JSON has it, nil for nothing.
func lookup(cfg *Config, path []string) any {
	v := reflect.ValueOf(cfg)
	if len(path) > 0 && path[0] == "providers" && cfg.Providers != nil {
		v, path = reflect.ValueOf(cfg.Providers.Copy()), path[1:]
	}
	for _, name := range path {
		for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
			v = v.Elem()
		}
		switch v.Kind() {
		case reflect.Struct:
			i := slices.IndexFunc(slices.Collect(v.Type().Fields()), func(f reflect.StructField) bool {
				return name != "" && jsonName(f) == name
			})
			// What is empty was never set. But false is worth telling.
			if i < 0 || v.Field(i).IsZero() && v.Field(i).Kind() != reflect.Bool {
				return nil
			}
			v = v.Field(i)
		case reflect.Map:
			v = v.MapIndex(reflect.ValueOf(name).Convert(v.Type().Key()))
		default:
			return nil
		}
	}
	if !v.IsValid() {
		return nil
	}
	data, err := json.Marshal(v.Interface())
	if err != nil {
		return nil
	}
	return gjson.ParseBytes(data).Value()
}
