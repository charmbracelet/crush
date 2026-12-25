package lua_test

import (
	"testing"

	"github.com/charmbracelet/crush/internal/lua"
	"github.com/stretchr/testify/require"
)

func TestJSONRoundTrips(t *testing.T) {
	t.Parallel()
	for _, text := range []string{
		`null`, `true`, `"text"`, `1`, `-2.5`, `1e+100`, `9007199254740991`,
		`[]`, `{}`, `[[],{}]`, `[1,null,3]`, `[null]`, `{"a":null,"b":[null,null]}`,
		`{"1":"a","2":"b"}`, `{"a":{"b":{"c":["d"]}}}`, `"<a href='x'>&</a>"`, `"ünï\u0000"`,
	} {
		ev := eval(t, t.TempDir(), `ev.again = crush.json.encode(crush.json.decode([==[`+text+`]==]))`)
		require.Equal(t, text, ev["again"], text)
	}
}

func TestJSONValues(t *testing.T) {
	t.Parallel()
	ev := eval(t, t.TempDir(), `
		local json = crush.json
		local list = json.decode("[1, null, 3]")
		ev.length, ev.hole = #list, list[2] == json.null
		ev.null = tostring(json.null)
		ev.field = json.decode('{"a": null}').a == json.null
		ev.sent = json.encode({ a = json.null, b = json.array({}), c = {}, d = json.array({ 1 }) })
		ev.pretty = json.encode({ a = { 1 } }, { pretty = true })
		-- An empty list that is filled later is a list like any other.
		local filled = json.decode("[]")
		table.insert(filled, "x")
		ev.filled = json.encode(filled)
		-- One that turns out to be something else is not cut short.
		local named = json.decode("[]")
		named.x = 1
		ev.named = json.encode(named)
		-- A class keeps its methods.
		local Class = {}
		Class.__index = Class
		function Class:name() return "class" end
		local object = json.array(setmetatable({}, Class))
		ev.class = { object:name(), json.encode(object) }
		ev.order = ""
		for key in pairs(json.decode('{"b": 1, "c": 2, "a": 3}')) do ev.order = ev.order .. key end`)
	require.Equal(t, lua.Event{
		"length": 3.0, "hole": true, "null": "null", "field": true,
		"sent":   `{"a":null,"b":[],"c":{},"d":[1]}`,
		"pretty": "{\n  \"a\": [\n    1\n  ]\n}",
		"filled": `["x"]`, "named": `{"x":1}`,
		"class": []any{"class", "[]"},
		"order": "abc",
	}, ev)
}

func TestBadJSONIsAValue(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"", "{", "nope", "[1,]", "{} {}", "'a'"} {
		ev := eval(t, t.TempDir(), `
			local value, message = crush.json.decode([==[`+text+`]==])
			ev.failed, ev.message = value == nil, message`)
		require.Equal(t, true, ev["failed"], text)
		require.NotEmpty(t, ev["message"], text)
	}
}

// Lists that Crush hands out stay lists when they come back.
func TestEmptyListsOfEventsStayLists(t *testing.T) {
	t.Parallel()
	m, _ := loadIn(t, lua.Options{}, `crush.on("test.run", function(ev)
		ev.sent = crush.json.encode(ev.input)
		-- Where named fields are expected, an empty list has none.
		assert(crush.emit("other.event", ev.input.list))
	end)`)
	ev := m.Emit(t.Context(), "test.run", "", lua.Event{"input": map[string]any{"list": []any{}, "map": map[string]any{}}})
	require.Equal(t, `{"list":[],"map":{}}`, ev["sent"])
}

// A hole in a list next to a named field once made it look like a full list.
func TestTablesWithHolesKeepTheirFields(t *testing.T) {
	t.Parallel()
	ev := eval(t, t.TempDir(), `
		ev.mixed = crush.json.encode({ 1, nil, 3, name = "x" })
		ev.holes = crush.json.encode({ 1, nil, 3 })
		ev.fraction = crush.json.encode({ [1.5] = "a" })
		ev.zero = crush.json.encode({ [0] = "a" })
		ev.list = crush.json.encode({ 1, 2, 3 })`)
	require.Equal(t, lua.Event{
		"mixed":    `{"1":1,"3":3,"name":"x"}`,
		"holes":    `{"1":1,"3":3}`,
		"fraction": `{"1.5":"a"}`,
		"zero":     `{"0":"a"}`,
		"list":     `[1,2,3]`,
	}, ev)
}
