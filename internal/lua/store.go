package lua

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/lock"
	glua "github.com/yuin/gopher-lua"
)

const (
	// saveDelay is how long after a plugin's code ran its stores are looked
	// at, which bounds how often they are written.
	saveDelay = 250 * time.Millisecond

	// saveLockTimeout bounds the wait for another Crush that is saving.
	saveLockTimeout = 2 * time.Second

	// saveGateTimeout bounds the wait for code of the plugin that runs. If
	// it goes on for longer, the save after it has to do.
	saveGateTimeout = time.Second
)

// Scopes of a store.
const (
	scopeGlobal  = "global"
	scopeProject = "project"
	scopeSession = "session"
)

// stores are the tables that crush.store gave a plugin. They are plain
// tables, so nothing tells when one changes. Instead they are compared with
// what was saved shortly after any code of the plugin ran, and once more
// when it unloads.
type stores struct {
	open   map[storeKey]*store // guarded by the plugin's lock
	used   atomic.Bool         // open is not empty
	due    atomic.Bool         // a save is on its way
	saving sync.Mutex          // held for a save, so that they don't overlap
}

type storeKey struct {
	scope string
	// session is set for scopeSession, unless there was none yet.
	session string
}

// store is a table that is kept in a file.
type store struct {
	table *glua.LTable // guarded by the plugin's lock
	file  string       // "" for one that lasts as long as the process

	// saved is what the file has of the table, by key. Once the store is
	// open, only saves use it.
	saved map[string]json.RawMessage
	// lost has the keys whose values can't be saved, or not all of them, and
	// were reported. It is guarded by the plugin's lock.
	lost map[string]bool
}

// store implements crush.store(scope).
func (p *Plugin) store(L *glua.LState) int {
	key := storeKey{scope: L.OptString(1, scopeGlobal)}
	switch key.scope {
	case scopeGlobal, scopeProject:
	case scopeSession:
		key.session = p.m.Session()
	default:
		L.ArgError(1, fmt.Sprintf("there is no scope %q; the scopes are global, project and session", key.scope))
	}
	s := p.stores.open[key]
	if s == nil {
		var file string
		var fields map[string]json.RawMessage
		read := func(context.Context) { file, fields = p.loadStore(key) }
		if ctx := L.Context(); ctx != nil && isDrawing(ctx) {
			// A view may well be the first to look at a session's store.
			// The file is small, and only this plugin waits for it.
			read(ctx)
		} else {
			p.release(L, read)
		}
		s = p.openStore(L, key, file, fields)
	}
	L.Push(s.table)
	return 1
}

// storeFile is where a store is kept, or "" if there is no place for it.
func (p *Plugin) storeFile(key storeKey) string {
	dir, name := p.m.opts.DataDir, p.name+".json"
	switch key.scope {
	case scopeGlobal:
		dir = p.m.opts.GlobalDataDir
	case scopeSession:
		if key.session == "" {
			return ""
		}
		name = filepath.Join(p.name, sessionFile(key.session))
	}
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, name)
}

func sessionFile(session string) string { return url.QueryEscape(session) + ".json" }

// loadStore reads what was saved of a store that is about to open, and returns
// where to save it. That is nowhere if there is something that can't be read:
// the plugin starts without it, so saving would replace it.
func (p *Plugin) loadStore(key storeKey) (file string, fields map[string]json.RawMessage) {
	file = p.storeFile(key)
	if file == "" {
		return "", nil
	}
	fields, err := p.readStore(file)
	if err != nil {
		p.report("reading its store", fmt.Errorf("%w; nothing is saved there until the plugin is loaded again", err))
		return "", nil
	}
	return file, fields
}

// readStore returns what a store's file holds by key, or nil if there is no
// file. A broken one is moved out of the way.
func (p *Plugin) readStore(file string) (map[string]json.RawMessage, error) {
	data, err := fsext.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		if json.Valid(data) {
			err = errors.New("it does not hold an object")
		}
		aside := fmt.Sprintf("%s.broken-%d", file, time.Now().Unix())
		if err := fsext.Rename(file, aside); err != nil {
			return nil, err
		}
		p.report("reading its store", fmt.Errorf("the file is broken (%w); it is now at %s, and the store starts empty", err, aside))
		return nil, nil
	}
	return fields, nil
}

// openStore returns the store for key with the given fields in it, unless
// another handler has opened it in the meantime. The lock must be held.
func (p *Plugin) openStore(L *glua.LState, key storeKey, file string, fields map[string]json.RawMessage) *store {
	if s := p.stores.open[key]; s != nil {
		return s
	}
	if !p.stores.used.Swap(true) {
		p.stores.open = make(map[storeKey]*store)
	}
	s := &store{table: L.NewTable(), file: file, lost: make(map[string]bool)}
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		var value any
		if err := json.Unmarshal(fields[name], &value); err == nil {
			s.table.RawSet(keyFromStore(L, name), valueFromStore(L, value))
		}
	}
	s.saved, _ = encodeStore(s.table, nil)

	// The table from before there was a session becomes that of the first
	// one. What it was given counts as new, but does not replace what was
	// saved: until now the plugin could not know about that.
	noSession := storeKey{scope: scopeSession}
	if early := p.stores.open[noSession]; early != nil && key.scope == scopeSession {
		delete(p.stores.open, noSession)
		s.table.ForEach(early.table.RawSet)
		s.table = early.table
	}
	p.stores.open[key] = s
	return s
}

// changeSession gets the plugins' stores and views ready for the session that
// the user went to, "" for none.
func (m *Manager) changeSession(session string) {
	for _, p := range m.all() {
		p.post("", func(context.Context) {
			if session != "" {
				p.adoptStore(session)
			}
			p.refresh()
		})
	}
}

// adoptStore has the table that the plugin got for a session before there was
// one, if it did, go on as that of the session that begins now.
func (p *Plugin) adoptStore(session string) {
	if !p.hold() {
		return
	}
	defer p.letGo()
	p.lock.close()
	early := p.stores.open[storeKey{scope: scopeSession}]
	p.lock.open()
	if early == nil {
		return
	}
	key := storeKey{scope: scopeSession, session: session}
	file, fields := p.loadStore(key)
	p.lock.close()
	defer p.lock.open()
	p.openStore(p.state, key, file, fields)
}

// ForgetSession removes what plugins kept for a session that was deleted.
func (m *Manager) ForgetSession(session string) {
	if m == nil || m.opts.DataDir == "" {
		return
	}
	plugins, _ := os.ReadDir(m.opts.DataDir)
	for _, plugin := range plugins {
		if !plugin.IsDir() {
			continue
		}
		file := filepath.Join(m.opts.DataDir, plugin.Name(), sessionFile(session))
		if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("Failed to remove what a plugin kept for a deleted session", "file", file, "error", err)
		}
	}
}

// saveSoon has the stores saved in a moment. It is called whenever code of
// the plugin ran.
func (p *Plugin) saveSoon() {
	if p.stores.used.Load() && p.stores.due.CompareAndSwap(false, true) {
		time.AfterFunc(saveDelay, func() {
			// Once the plugin is over, its stores have been saved.
			if p.hold() {
				defer p.letGo()
				p.saveStores()
			}
		})
	}
}

// saveStores writes the stores that have changed.
func (p *Plugin) saveStores() {
	if !p.stores.used.Load() {
		return
	}
	p.stores.saving.Lock()
	defer p.stores.saving.Unlock()
	// What changes from here on needs another save.
	p.stores.due.Store(false)

	type change struct {
		store  *store
		fields map[string]json.RawMessage
	}
	var changes []change
	ctx, cancel := context.WithTimeout(context.Background(), saveGateTimeout)
	defer cancel()
	if p.lock.closeOr(ctx) != nil {
		return
	}
	for _, s := range p.stores.open {
		if s.file == "" {
			continue
		}
		fields, lost := encodeStore(s.table, s.saved)
		p.reportLost(s, lost)
		same := func(a, b json.RawMessage) bool { return bytes.Equal(a, b) }
		if !maps.EqualFunc(fields, s.saved, same) {
			changes = append(changes, change{s, fields})
		}
	}
	p.lock.open()

	for _, c := range changes {
		if err := p.writeStore(c.store, c.fields); err != nil {
			p.report("saving its store", err)
			continue
		}
		c.store.saved = c.fields
	}
}

// writeStore updates a store's file. Another Crush may use the same one, so
// the keys that did not change here are left as they are there.
func (p *Plugin) writeStore(s *store, fields map[string]json.RawMessage) error {
	dir := filepath.Dir(s.file)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), saveLockTimeout)
	defer cancel()
	unlock, err := lock.File(ctx, filepath.Join(dir, ".lock"))
	if err == nil {
		defer unlock()
	} else {
		// Some file systems have no locks. Without one, two processes may
		// miss a change of each other, which beats losing this one.
		slog.Warn("Saving a plugin's store without a lock", "file", s.file, "error", err)
	}
	merged, err := p.readStore(s.file)
	if err != nil {
		return err
	}
	if merged == nil {
		merged = fields
	} else {
		for name, data := range fields {
			if !bytes.Equal(data, s.saved[name]) {
				merged[name] = data
			}
		}
		for name := range s.saved {
			if _, ok := fields[name]; !ok {
				delete(merged, name)
			}
		}
	}
	data, err := marshalJSON(merged, true)
	if err != nil {
		return err
	}
	return fsext.AtomicWriteFile(s.file, append(data, '\n'), 0o600)
}

// reportLost tells the user what can't be saved, once for each key.
func (p *Plugin) reportLost(s *store, lost map[string]string) {
	maps.DeleteFunc(lost, func(key, _ string) bool { return s.lost[key] })
	if len(lost) == 0 {
		return
	}
	keys := slices.Sorted(maps.Keys(lost))
	for _, key := range keys {
		s.lost[key] = true
	}
	message := lost[keys[0]] + ", which can't be kept on disk"
	if len(keys) > 1 {
		message += fmt.Sprintf(" (and %d more like it)", len(keys)-1)
	}
	p.report("saving its store", errors.New(message))
}

// encodeStore returns a store's table as its file has it, by key, and what
// can't be saved of a key. If that is all of it, what was saved before stays.
func encodeStore(table *glua.LTable, saved map[string]json.RawMessage) (fields map[string]json.RawMessage, lost map[string]string) {
	e := storeEncoder{tables: []*glua.LTable{table}, lost: make(map[string]string)}
	fields = make(map[string]json.RawMessage)
	table.ForEach(func(key, item glua.LValue) {
		name, ok := e.name(key)
		if !ok {
			return
		}
		e.endless = false
		value, ok := e.item(key, item)
		if ok && !e.endless {
			// The encoder lets nothing through that has no JSON.
			fields[name], _ = marshalJSON(value, false)
		} else if before, ok := saved[name]; ok {
			fields[name] = before
		}
	})
	return fields, e.lost
}

// storeEncoder converts a store's table so that everything comes back as it
// was. [fromLua] is about what others make of a table instead: it writes 1
// and "1" as the same key, for example.
type storeEncoder struct {
	path   []glua.LValue     // the keys that lead to the current value
	tables []*glua.LTable    // the tables around it
	lost   map[string]string // what can't be saved, by the first key
	// endless is set once a table contains itself. Going on with the rest
	// could take forever, as tables that refer to each other lead from one
	// to the next in countless ways.
	endless bool
}

// lose notes that the current value can't be saved because of what it is.
func (e *storeEncoder) lose(is string) {
	var key string
	place := "store"
	for i, k := range e.path {
		if i == 0 {
			key = keyString(k)
		}
		place += "." + keyString(k)
	}
	if e.lost[key] == "" {
		e.lost[key] = place + " " + is
	}
}

// bytesField is the only field of the object that stands for a string that
// is not text, which JSON can't hold. No key of a table is written like it.
const bytesField = "[]"

func (e *storeEncoder) value(value glua.LValue) (any, bool) {
	switch v := value.(type) {
	case nil:
		// The interpreter loses variables when the stack of a coroutine
		// overflows.
		return nil, false
	case glua.LBool:
		return bool(v), true
	case glua.LNumber:
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			e.lose("is " + v.String())
			return nil, false
		}
		return float64(v), true
	case glua.LString:
		if !utf8.ValidString(string(v)) {
			return map[string]any{bytesField: []byte(v)}, true
		}
		return string(v), true
	case *glua.LTable:
		if len(e.tables) > maxDepth || slices.Contains(e.tables, v) {
			e.lose("contains itself or nests too deeply")
			e.endless = true
			return nil, false
		}
		e.tables = append(e.tables, v)
		defer func() { e.tables = e.tables[:len(e.tables)-1] }()
		if isList(v) {
			return e.list(v), true
		}
		return e.fields(v), true
	case *glua.LUserData:
		if v == jsonNull {
			return nil, true
		}
	}
	e.lose("is a " + value.Type().String())
	return nil, false
}

// item converts what a table has under key.
func (e *storeEncoder) item(key, item glua.LValue) (any, bool) {
	if e.endless {
		return nil, false
	}
	e.path = append(e.path, key)
	defer func() { e.path = e.path[:len(e.path)-1] }()
	return e.value(item)
}

func (e *storeEncoder) list(table *glua.LTable) []any {
	list := make([]any, table.Len())
	for i := range list {
		// What can't be saved leaves a null, so the rest keep their places.
		list[i], _ = e.item(glua.LNumber(i+1), table.RawGetInt(i+1))
	}
	return list
}

func (e *storeEncoder) fields(table *glua.LTable) map[string]any {
	fields := make(map[string]any)
	table.ForEach(func(key, item glua.LValue) {
		name, ok := e.name(key)
		if !ok {
			return
		}
		if value, ok := e.item(key, item); ok {
			fields[name] = value
		}
	})
	return fields
}

// name writes a key as the name of a field. Lua tells 1 from "1", so a key
// that is not plain text is written as a list of it, such as "[1]".
func (e *storeEncoder) name(key glua.LValue) (string, bool) {
	switch k := key.(type) {
	case nil: // As for a value.
		return "", false
	case glua.LString:
		if utf8.ValidString(string(k)) && !strings.HasPrefix(string(k), "[") {
			return string(k), true
		}
	case glua.LNumber, glua.LBool:
	default:
		e.lose("has a " + key.Type().String() + " as a key")
		return "", false
	}
	value, ok := e.value(key)
	data, _ := marshalJSON([]any{value}, false)
	return string(data), ok
}

// keyFromStore is the reverse of [storeEncoder.name].
func keyFromStore(L *glua.LState, name string) glua.LValue {
	var list []any
	if strings.HasPrefix(name, "[") && json.Unmarshal([]byte(name), &list) == nil && len(list) == 1 {
		return valueFromStore(L, list[0])
	}
	return glua.LString(name)
}

// valueFromStore is the reverse of [storeEncoder.value].
func valueFromStore(L *glua.LState, value any) glua.LValue {
	switch v := value.(type) {
	case nil:
		return jsonNull
	case []any:
		table := L.CreateTable(len(v), 0)
		for _, item := range v {
			table.Append(valueFromStore(L, item))
		}
		if len(v) == 0 {
			markArray(L, table)
		}
		return table
	case map[string]any:
		if text, ok := v[bytesField].(string); ok {
			if data, err := base64.StdEncoding.DecodeString(text); err == nil {
				return glua.LString(data)
			}
		}
		table := L.CreateTable(0, len(v))
		for _, name := range slices.Sorted(maps.Keys(v)) {
			table.RawSet(keyFromStore(L, name), valueFromStore(L, v[name]))
		}
		return table
	}
	return toLua(L, value)
}
