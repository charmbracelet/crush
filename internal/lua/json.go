package lua

import (
	"bytes"
	"encoding/json"

	glua "github.com/yuin/gopher-lua"
)

// encodeJSON implements crush.json.encode(value, { pretty = true }).
func encodeJSON(L *glua.LState) int {
	value := L.Get(1)
	s := optionsArg(L, 2)
	pretty := s.flag("pretty", false)
	checkOptions(L, 2, s)
	L.Push(glua.LString(luaToJSON(L, 1, value, pretty)))
	return 1
}

// luaToJSON encodes a value that came with argument n.
func luaToJSON(L *glua.LState, n int, value glua.LValue, pretty bool) []byte {
	v, err := fromLua(value)
	if err != nil {
		L.ArgError(n, err.Error())
	}
	data, err := marshalJSON(v, pretty)
	if err != nil {
		L.ArgError(n, err.Error())
	}
	return data
}

// marshalJSON is [json.Marshal] for text that ends up in files and requests
// rather than in a web page, so it leaves < and & alone.
func marshalJSON(value any, pretty bool) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if pretty {
		enc.SetIndent("", "  ")
	}
	err := enc.Encode(value)
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), err
}

// pushJSON returns what text says to Lua, or nil and what is wrong with it.
func pushJSON(L *glua.LState, text string) int {
	var value any
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		return pushFailure(L, err)
	}
	L.Push(toLua(L, withNulls(value)))
	return 1
}

// withNulls puts [jsonNull] in place of the nulls of a decoded document, so
// that Lua sees them and lists keep their length.
func withNulls(value any) any {
	switch v := value.(type) {
	case nil:
		return jsonNull
	case []any:
		for i := range v {
			v[i] = withNulls(v[i])
		}
	case map[string]any:
		for k := range v {
			v[k] = withNulls(v[k])
		}
	}
	return value
}
