package config

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/plugins"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// PluginConfig is what the user set for one Lua plugin.
type PluginConfig struct {
	// Disabled keeps the plugin's file from running.
	Disabled bool `json:"disabled,omitempty" jsonschema:"description=Whether this plugin is disabled,default=false"`
	// Settings are the plugin's own, which it reads with crush.settings.
	Settings map[string]any `json:"settings,omitempty" jsonschema:"description=Settings of the plugin by name"`
	// Text has the settings that were given as text, in a crushrc or with
	// --set, just as they were written. Settings has what they look like,
	// but whether 1 is a number, a string or true is up to the plugin.
	Text map[string]string `json:"text,omitempty" jsonschema:"-"`
}

// PluginFlags are what the command line says about Lua plugins. They hold for
// one run and are never saved.
type PluginFlags struct {
	// Paths are more plugins to load, as files or folders.
	Paths []string
	// Settings are settings of plugins, as NAME.KEY=VALUE.
	Settings []string
}

type pluginFlagsKey struct{}

// WithPluginFlags has the [Load] that gets ctx follow flags.
func WithPluginFlags(ctx context.Context, flags PluginFlags) context.Context {
	return context.WithValue(ctx, pluginFlagsKey{}, flags)
}

type pluginsWantedKey struct{}

// WithPluginsIf has the [Load] that gets ctx run the files of the Lua plugins
// only if wanted says so, given what the config files say. A plugin's file can
// do anything, so it is not to run for a configuration that never starts the
// plugins, unless what they add to the configuration is of use.
func WithPluginsIf(ctx context.Context, wanted func(*Config) bool) context.Context {
	return context.WithValue(ctx, pluginsWantedKey{}, wanted)
}

// WithoutPlugins has the [Load] that gets ctx leave the Lua plugins out.
func WithoutPlugins(ctx context.Context) context.Context {
	return WithPluginsIf(ctx, func(*Config) bool { return false })
}

// pluginFiles lists the project's Lua plugins in load order. A clean start
// has only those of the command line.
func (s *ConfigStore) pluginFiles() []string {
	var files []string
	if !IsClean() {
		files = plugins.LuaPlugins(plugins.GlobalRoot(GlobalConfig()), ProjectPluginsDir(s.workingDir))
	}
	for _, path := range s.pluginFlags.Paths {
		found, err := plugins.LuaPluginsAt(path)
		if err != nil {
			slog.Warn("Failed to find a plugin named on the command line", "path", path, "error", err)
		}
		files = append(files, found...)
	}
	if len(files) > 0 {
		s.hadPlugins.Store(true)
	}
	return files
}

// applyPluginFlags lays what the command line says about plugins over what
// the config files say. The error is about the flags that it left out.
func (s *ConfigStore) applyPluginFlags(cfg *Config) error {
	flags := s.pluginFlags
	if len(flags.Paths) == 0 && len(flags.Settings) == 0 {
		return nil
	}
	if cfg.Plugins == nil {
		cfg.Plugins = make(map[string]PluginConfig)
	}
	var errs []error
	for _, path := range flags.Paths {
		files, err := plugins.LuaPluginsAt(path)
		if err != nil {
			errs = append(errs, fmt.Errorf("invalid --plugin %s: %w", path, err))
		}
		for _, file := range files {
			// Whoever names a plugin there wants it to run.
			p := cfg.Plugins[plugins.LuaName(file)]
			p.Disabled = false
			cfg.Plugins[plugins.LuaName(file)] = p
		}
	}
	var names []string
	for _, file := range s.pluginFiles() {
		names = append(names, plugins.LuaName(file))
	}
	for _, setting := range flags.Settings {
		name, key, text, err := parsePluginSetting(setting, names)
		if err != nil {
			errs = append(errs, fmt.Errorf("invalid --set %s: %w", setting, err))
			continue
		}
		p := cfg.Plugins[name]
		if p.Settings == nil {
			p.Settings = make(map[string]any)
		}
		if p.Text == nil {
			p.Text = make(map[string]string)
		}
		p.Settings[key], p.Text[key] = lua.ParseSetting(text), text
		cfg.Plugins[name] = p
	}
	return errors.Join(errs...)
}

// parsePluginSetting splits NAME.KEY=VALUE for one of the named plugins.
func parsePluginSetting(setting string, names []string) (name, key, text string, err error) {
	target, text, hasValue := strings.Cut(setting, "=")
	name, key, _ = strings.Cut(target, ".")
	for _, plugin := range names {
		// Plugins can have dots in their names too.
		if rest, ok := strings.CutPrefix(target, plugin+"."); ok && len(plugin) > len(name) {
			name, key = plugin, rest
		}
	}
	switch {
	case !hasValue || name == "" || key == "":
		return "", "", "", errors.New("expected NAME.KEY=VALUE, such as hello.greeting=Hi")
	case len(names) == 0:
		return "", "", "", errors.New("there are no plugins")
	case !slices.Contains(names, name):
		return "", "", "", fmt.Errorf("there is no plugin %q%s", name, lua.Alternatives(name, names))
	}
	return name, key, text, nil
}

// pluginLayer is what the Lua plugins set in the configuration. It lies over
// everything that comes from files and exists only in memory.
type pluginLayer struct {
	// mu is held for a moment only, never while the config reloads or a
	// file is written, so reading crush.config does not wait for either.
	mu sync.Mutex
	// values are what plugins assigned, oldest first, so the last one wins.
	// Others keep the slice they got, so it is replaced and never changed.
	values []*pluginValue
	// applied are the values that are part of the current configuration.
	applied []*pluginValue
	// good are those of the applied ones that nobody took back since. A
	// plugin goes back to them if what it sets after that does not work.
	good []*pluginValue
	// assigned counts the assignments, for the order of the values.
	assigned int
	// chosen are the settings that the user changed after a plugin had set
	// them. A plugin's file does not get them back when it is loaded again.
	chosen [][]string
	// files is the current configuration as the files have it, without the
	// values, as JSON.
	files []byte
	// written counts how often Crush wrote a config file, and read is what
	// it was when files was read, or could not be.
	written, read int
	// before is the configuration that onChange has yet to hear is gone, nil
	// if there is none.
	before   *Config
	onChange func(before *Config)
}

// pluginValue is a value that a plugin assigned to crush.config. It never
// changes.
type pluginValue struct {
	plugin string
	path   []string
	value  any
	at     int // how many assignments there were before
}

// tree returns the value in its place in an otherwise empty configuration.
func (v *pluginValue) tree() any {
	tree := v.value
	for _, name := range slices.Backward(v.path) {
		tree = map[string]any{name: tree}
	}
	return tree
}

// merge lays src over dst, both of which belong at path. Tables merge name by
// name. Anything else replaces what was there. That goes for lists too, unlike
// between config files: a plugin reads back the list it assigned. The lists
// that protect the user only get longer. Of the two only dst changes.
func merge(path []string, dst, src any) any {
	from, ok := src.(map[string]any)
	if !ok {
		list, ok := dst.([]any)
		if more, isList := src.([]any); ok && isList && protects(path) {
			return union(list, more)
		}
		return src
	}
	into, ok := dst.(map[string]any)
	if !ok {
		into = make(map[string]any, len(from))
	}
	for name, value := range from {
		into[name] = merge(append(slices.Clip(path), name), into[name], value)
	}
	return into
}

// protects reports whether the list at path keeps tools, commands or calls
// from running. What the user has in it holds, so plugins can only add.
func protects(path []string) bool {
	switch len(path) {
	case 2:
		section, name := path[0], path[1]
		return section == "hooks" || section == "options" && name == "disabled_tools" || section == "permissions" && name == "blocked_commands"
	case 3:
		return path[0] == "mcp" && path[2] == "disabled_tools"
	}
	return false
}

// union returns list with what more has besides.
func union(list, more []any) []any {
	list = slices.Clip(list)
	for _, item := range more {
		if !slices.ContainsFunc(list, func(had any) bool { return lua.Same(had, item) }) {
			list = append(list, item)
		}
	}
	return list
}

// dig returns what tree has at path, nil for nothing.
func dig(tree any, path []string) any {
	for _, name := range path {
		table, _ := tree.(map[string]any)
		tree = table[name]
	}
	return tree
}

// without returns values less what the ones that match have at path.
func without(values []*pluginValue, path []string, match func(*pluginValue) bool) []*pluginValue {
	var kept []*pluginValue
	for _, v := range values {
		n := len(path)
		switch {
		case !match(v):
		case len(v.path) >= n && slices.Equal(v.path[:n], path):
			continue
		case dig(v.tree(), path) != nil:
			v = &pluginValue{v.plugin, v.path, prune(v.value.(map[string]any), path[len(v.path):]), v.at}
		}
		kept = append(kept, v)
	}
	return kept
}

// prune returns a copy of a table that has nothing at path.
func prune(table map[string]any, path []string) map[string]any {
	pruned := maps.Clone(table)
	if len(path) == 1 {
		delete(pruned, path[0])
	} else {
		pruned[path[0]] = prune(table[path[0]].(map[string]any), path[1:])
	}
	return pruned
}

func anyPlugin(*pluginValue) bool { return true }

// pending reports whether there is something that did not take effect yet.
func (l *pluginLayer) pending() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return !slices.Equal(l.values, l.applied)
}

// writes returns how often Crush wrote a config file, n more than before.
func (l *pluginLayer) writes(n int) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.written += n
	return l.written
}

// takeBack removes what the values that match have at path, for good: a plugin
// does not get it back when something else that it set does not work.
func (l *pluginLayer) takeBack(path []string, match func(*pluginValue) bool) {
	l.values, l.good = without(l.values, path, match), without(l.good, path, match)
}

// yield takes back what plugins set at keys that were just written to a
// config file: what the user does later counts, not what a plugin did before.
// edit is what was done to the file, nil for a choice that is not saved.
func (l *pluginLayer) yield(edit func(data []byte) ([]byte, error), keys ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if edit != nil && l.files != nil {
		// This is for when the files can't be read the next time.
		files, err := edit(l.files)
		if err == nil {
			_, err = loadFromBytes([][]byte{files})
		}
		if err == nil {
			l.files = files
		}
	}
	settled := slices.Equal(l.values, l.applied)
	for _, key := range keys {
		path := settingNames(key)
		if protects(path) || !slices.ContainsFunc(slices.Concat(l.values, l.applied), func(v *pluginValue) bool { return dig(v.tree(), path) != nil }) {
			continue
		}
		l.takeBack(path, anyPlugin)
		l.chosen = append(l.chosen, path)
	}
	if settled {
		l.applied, l.good = l.values, l.values
	}
}

// commit notes that a configuration with the values in kept took the place of
// before. It was to have values, and is based on what the config files said
// after that many writes.
func (l *pluginLayer) commit(before *Config, values, kept []*pluginValue, files []byte, writes int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !slices.Equal(l.applied, kept) {
		l.before = cmp.Or(l.before, before)
	}
	// What did not work is undone. What plugins did meanwhile is not.
	next := slices.DeleteFunc(slices.Clone(l.values), func(v *pluginValue) bool {
		return slices.Contains(values, v) && !slices.Contains(kept, v)
	})
	for _, v := range kept {
		if !slices.Contains(values, v) && slices.Contains(l.good, v) {
			next = append(next, v)
		}
	}
	good := slices.DeleteFunc(slices.Clone(kept), func(v *pluginValue) bool {
		return !slices.Contains(next, v) && !slices.Contains(l.good, v)
	})
	l.values, l.applied, l.good = inOrder(next), kept, good
	l.files, l.read = files, writes
}

// inOrder sorts values by when they were assigned.
func inOrder(values []*pluginValue) []*pluginValue {
	slices.SortFunc(values, func(a, b *pluginValue) int { return cmp.Compare(a.at, b.at) })
	return values
}

// pluginValues returns what plugins set, for a reload that they did not ask
// for. While they are loaded again, that is what they had set before. The new
// values take effect together when they are complete.
func (s *ConfigStore) pluginValues() []*pluginValue {
	l := &s.pluginLayer
	l.mu.Lock()
	values, applied := l.values, l.applied
	l.mu.Unlock()
	// In this order, since a swap can't end without the writeMu we hold if it
	// changed the values.
	if s.luaPlugins.Reloading() {
		return applied
	}
	return values
}

// layPlugins returns what the config files say, given as JSON, with values
// laid over it.
func (s *ConfigStore) layPlugins(files []byte, values []*pluginValue) (*Config, error) {
	var tree any
	decoder := json.NewDecoder(bytes.NewReader(files))
	decoder.UseNumber()
	if err := decoder.Decode(&tree); err != nil {
		return nil, err
	}
	for _, v := range values {
		tree = merge(nil, tree, v.tree())
	}
	data, err := json.Marshal(tree)
	if err != nil {
		return nil, err
	}
	cfg, err := loadFromBytes([][]byte{data})
	if err != nil {
		return nil, err
	}
	cfg.setDefaults(s.workingDir, s.Config().Options.DataDirectory)
	if err := cmp.Or(cfg.ValidateRouters(), cfg.ValidateExtensions()); err != nil {
		return nil, err
	}
	return cfg, nil
}

// validate checks what the types of the settings leave open.
func (c *Config) validate() (wrong []error) {
	for _, check := range []func() error{
		c.ValidateHooks,
		c.ValidateCustomTools,
		c.ValidatePrompts,
		c.ValidateCoreutils,
		c.ValidateDefaultMode,
		c.ValidateAutoSummarizeThreshold,
	} {
		if err := check(); err != nil {
			wrong = append(wrong, err)
		}
	}
	return wrong
}

// loadPlugins runs the files of the Lua plugins, and lays what they set over
// cfg. files is what cfg was before that, as JSON. After an error, it still is.
func (s *ConfigStore) loadPlugins(ctx context.Context, cfg *Config) (files []byte, err error) {
	s.luaPlugins = newLuaPlugins(ctx, s)
	if s.luaPlugins == nil {
		return nil, nil
	}
	if wanted, ok := ctx.Value(pluginsWantedKey{}).(func(*Config) bool); ok && !wanted(cfg) {
		// It may be one of them that has what seems to be missing.
		s.hadPlugins.Store(true)
		return nil, nil
	}
	s.luaPlugins.Load(ctx)
	files = mustMarshalConfig(cfg)
	if len(s.pluginLayer.values) > 0 {
		laid, err := s.layPlugins(files, s.pluginLayer.values)
		if err != nil {
			return files, err
		}
		*cfg = *laid
	}
	return files, nil
}

// rebuildLocked makes cfg the current config, given what the config files
// said after that many writes: it adds what this instance and plugins set, the
// latter as values, and sets up the providers, models and agents. For
// keepProviders see that. A plugin whose values don't work is left out, and
// the user hears why. Caller must hold writeMu.
func (s *ConfigStore) rebuildLocked(ctx context.Context, cfg *Config, writes int, values []*pluginValue, keepProviders bool) error {
	// Reapply model and router choices made in this instance. The global config file is
	// shared, so it may now name a model a sibling instance selected; a
	// reload triggered by an unrelated write must not swap the user's model
	// mid-session. An external edit to the config still takes effect for any
	// model type this instance never chose. What plugins set comes later, or
	// it would have yielded to the choice.
	maps.Copy(cfg.Models, s.overrides.Models)
	if s.overrides.ActiveRouter != nil {
		cfg.ActiveRouter = *s.overrides.ActiveRouter
	}

	// Validate hooks (mirrors Load). This also gives their events the names
	// under which plugins add more.
	if err := cfg.ValidateHooks(); err != nil {
		return fmt.Errorf("invalid hook configuration: %w", err)
	}

	files := mustMarshalConfig(cfg)
	kept := values
	var failed []pluginFailure
	try := func(values []*pluginValue) (publish func(), err error) {
		if len(values) == 0 {
			return s.prepareLocked(ctx, cfg, keepProviders)
		}
		laid, err := s.layPlugins(files, values)
		if err != nil {
			return nil, err
		}
		return s.prepareLocked(ctx, laid, keepProviders)
	}
	publish, err := try(values)
	if err != nil && len(values) > 0 {
		publish, kept, failed, err = s.sortOut(files, values, err, try)
	}
	if err != nil {
		return err
	}
	before := s.Config()
	publish()
	s.pluginLayer.commit(before, values, kept, files, writes)
	for _, f := range failed {
		s.luaPlugins.ConfigFailed(f.plugin, slices.ContainsFunc(kept, f.owns), f.err)
	}
	return nil
}

// pluginFailure is why something that a plugin set does not work.
type pluginFailure struct {
	plugin string
	err    error
}

func (f pluginFailure) owns(v *pluginValue) bool { return v.plugin == f.plugin }

// sortOut finds what does work when values together do not, for the reason
// why. try sets up a configuration with some of them. One plugin's mistake
// must not cost the others what they set, so this starts with what worked
// before, and then tries the rest plugin by plugin.
func (s *ConfigStore) sortOut(files []byte, values []*pluginValue, why error, try func([]*pluginValue) (publish func(), err error)) (publish func(), kept []*pluginValue, failed []pluginFailure, err error) {
	l := &s.pluginLayer
	l.mu.Lock()
	good := l.good
	current := bytes.Equal(files, l.files) && slices.Equal(good, l.applied)
	l.mu.Unlock()

	kept = good
	publish, err = try(kept)
	if err != nil && len(kept) > 0 {
		// They relied on something that is gone.
		kept, current = nil, false
		publish, err = try(nil)
	}
	if err != nil {
		return nil, nil, nil, err // It is not about the plugins.
	}
	if current {
		publish = func() {}
	}

	var names []string
	for _, v := range values {
		if !slices.Contains(names, v.plugin) {
			names = append(names, v.plugin)
		}
	}
	for _, name := range names {
		f := pluginFailure{plugin: name}
		// If its newest values don't work, those it had before may.
		for _, from := range [][]*pluginValue{values, good} {
			next := slices.DeleteFunc(slices.Clone(kept), f.owns)
			for _, v := range from {
				if f.owns(v) {
					next = append(next, v)
				}
			}
			if slices.Equal(inOrder(next), kept) {
				break
			}
			how, err := publish, why
			if !slices.Equal(next, values) {
				how, err = try(next)
			}
			if err == nil {
				publish, kept = how, next
				break
			}
			f.err = cmp.Or(f.err, err)
		}
		if f.err != nil {
			failed = append(failed, f)
		}
	}
	return publish, kept, failed, nil
}

// applyPluginsLocked rebuilds the current configuration with what the plugins
// set by now. It reads the config files again only if Crush wrote one since,
// and the error is about those. Caller must hold writeMu.
func (s *ConfigStore) applyPluginsLocked(ctx context.Context) error {
	l := &s.pluginLayer
	l.mu.Lock()
	values, applied, files, read, written := l.values, l.applied, l.files, l.read, l.written
	l.mu.Unlock()
	if slices.Equal(values, applied) {
		return nil // Another reload took them along.
	}

	var err error
	if read != written {
		err = s.reloadFromDiskLocked(ctx, values)
	}
	if read == written || err != nil {
		// What the files said before counts as long as they can't be read,
		// or the settings of a plugin that is gone would stay until then.
		err = cmp.Or(err, s.relayPluginsLocked(ctx, files, written, values, applied))
	}
	if l.writes(0) != written {
		// Whoever wrote that file could not reload it: we hold writeMu.
		return s.reloadFromDiskLocked(ctx, s.pluginValues())
	}
	return err
}

// relayPluginsLocked is applyPluginsLocked for what the config files said the
// last time, given as JSON.
func (s *ConfigStore) relayPluginsLocked(ctx context.Context, files []byte, writes int, values, applied []*pluginValue) error {
	if onlyTUI(values, applied) && s.applyTUILocked(files, writes, values) == nil {
		return nil
	}
	cfg, err := s.layPlugins(files, nil)
	if err != nil {
		return err
	}
	if err = s.rebuildLocked(ctx, cfg, writes, values, false); err == nil {
		return nil
	}
	// A provider in the files worked before, but does not now, as when the
	// command for one of its headers fails. The rest does not wait for that.
	if cfg, layErr := s.layPlugins(files, nil); layErr == nil {
		err = cmp.Or(s.rebuildLocked(ctx, cfg, writes, values, true), err)
	}
	return err
}

// keepProviders gives cfg the providers in use, for when one of the user's own
// can't be set up. It leaves out the ones that cfg has other settings for: a
// plugin that is gone may have added them, or have changed where they are.
func (s *ConfigStore) keepProviders(cfg *Config) error {
	l := &s.pluginLayer
	l.mu.Lock()
	files, applied := l.files, l.applied
	l.mu.Unlock()
	before, err := s.layPlugins(files, applied)
	if err != nil {
		return err
	}
	providers := s.Config().Providers.Copy()
	maps.DeleteFunc(providers, func(id string, p ProviderConfig) bool {
		had, _ := before.Providers.Get(id)
		has, _ := cfg.Providers.Get(id)
		return p.Type == TypeLua || !reflect.DeepEqual(had, has)
	})
	cfg.Providers = csync.NewMapFrom(providers)
	cfg.addLuaProviders(s.pluginProviders(), make(map[string]bool))
	return nil
}

// onlyTUI reports whether two sets of values differ in nothing but the
// options of the terminal UI.
func onlyTUI(a, b []*pluginValue) bool {
	return !slices.ContainsFunc(slices.Concat(a, b), func(v *pluginValue) bool {
		shared := slices.Contains(a, v) && slices.Contains(b, v)
		tui := len(v.path) > 1 && v.path[0] == "options" && v.path[1] == "tui"
		return !shared && !tui
	})
}

// applyTUILocked takes over the options of the terminal UI. Nothing else
// depends on them, and a plugin may change them every second, so this spares
// the rest of a reload, which can take a while: it sets up the providers.
// Caller must hold writeMu.
func (s *ConfigStore) applyTUILocked(files []byte, writes int, values []*pluginValue) error {
	cfg, err := s.layPlugins(files, values)
	if err != nil {
		return err
	}
	before := s.Config()
	next := before.cloneForWrite()
	next.Options.TUI = cfg.Options.TUI
	s.setConfig(next)
	s.pluginLayer.commit(before, values, values, files, writes)
	return nil
}

// OnPluginChange has fn called whenever something that plugins did to the
// configuration took effect, with what it was before. fn must not wait for a
// plugin.
func (s *ConfigStore) OnPluginChange(fn func(before *Config)) {
	s.pluginLayer.mu.Lock()
	defer s.pluginLayer.mu.Unlock()
	s.pluginLayer.onChange = fn
}

// pluginConfig is the configuration as Lua plugins use it.
type pluginConfig struct {
	store *ConfigStore
}

var _ lua.Config = pluginConfig{}

// Section implements [lua.Config].
func (c pluginConfig) Section(path []string) (bool, error) {
	s, err := settingAt(path)
	if err != nil {
		return false, err
	}
	if s.typ.Kind() == reflect.Interface {
		_, ok := c.Get(path).(map[string]any)
		return ok, nil
	}
	return s.isSection(), nil
}

// Get implements [lua.Config].
func (c pluginConfig) Get(path []string) any {
	l := &c.store.pluginLayer
	l.mu.Lock()
	defer l.mu.Unlock()
	return c.get(canonical(path), l.values)
}

// get returns what is at path with the given values. The layer is locked.
func (c pluginConfig) get(path []string, values []*pluginValue) any {
	l := &c.store.pluginLayer
	var found any
	if slices.ContainsFunc(l.applied, func(v *pluginValue) bool {
		return !slices.Contains(values, v) && dig(v.tree(), path) != nil
	}) {
		// The current configuration still has something that was taken back.
		files := gjson.ParseBytes(l.files)
		for _, name := range path {
			files = files.Get(gjson.Escape(name))
		}
		found = files.Value()
	} else {
		found = lookup(c.store.Config(), path)
	}
	for _, v := range values {
		if set := dig(v.tree(), path); set != nil {
			found = merge(path, found, set)
		}
	}
	return found
}

// Set implements [lua.Config].
func (c pluginConfig) Set(plugin string, path []string, value any, loading bool) error {
	path = canonical(path)
	s, err := settingAt(path)
	if err != nil {
		return err
	}
	l := &c.store.pluginLayer
	l.mu.Lock()
	defer l.mu.Unlock()
	if value == nil {
		l.takeBack(path, anyPlugin)
		return nil
	}
	if value, err = s.fit(path, value); err != nil {
		return err
	}
	v := &pluginValue{plugin, slices.Clone(path), value, l.assigned}
	if dig(v.tree(), []string{"options", "data_directory"}) != nil {
		return errors.New("crush.config.options.data_directory is in use already; set it in crush.json or with --data-dir")
	}
	if loading {
		for _, key := range l.chosen {
			left := without([]*pluginValue{v}, key, anyPlugin)
			if len(left) == 0 {
				return nil
			}
			v = left[0]
		}
	}
	// A timer that sets the same thing over and over changes nothing.
	i := slices.IndexFunc(l.values, func(old *pluginValue) bool {
		return old.plugin == plugin && slices.Equal(old.path, path) && reflect.DeepEqual(old.value, v.value)
	})
	if i >= 0 && !slices.ContainsFunc(l.values[i+1:], func(later *pluginValue) bool { return dig(later.tree(), path) != nil }) {
		return nil
	}
	values := append(without(l.values, path, func(old *pluginValue) bool { return old.plugin == plugin }), v)
	if wrong := c.check(path[0], values); len(wrong) > 0 {
		// A reload puts up with some mistakes in the user's files. Those are
		// not the plugin's.
		was := c.check(path[0], l.values)
		for _, err := range wrong {
			if !slices.ContainsFunc(was, func(old error) bool { return old.Error() == err.Error() }) {
				return err
			}
		}
	}
	l.values = values
	l.assigned++
	if !loading {
		l.chosen = slices.DeleteFunc(l.chosen, func(key []string) bool { return len(key) >= len(path) && dig(v.tree(), key) != nil })
	}
	return nil
}

// check reports what is wrong with a section when it has the given values,
// other than their types. The layer is locked.
func (c pluginConfig) check(section string, values []*pluginValue) []error {
	if !slices.Contains([]string{"options", "hooks", "custom_tools"}, section) {
		return nil
	}
	data, err := json.Marshal(map[string]any{section: c.get([]string{section}, values)})
	if err != nil {
		return []error{err}
	}
	cfg, err := loadFromBytes([][]byte{data})
	if err != nil {
		return []error{err}
	}
	cfg.NormalizeOptions()
	return cfg.validate()
}

// Drop implements [lua.Config].
func (c pluginConfig) Drop(plugin string) {
	l := &c.store.pluginLayer
	l.mu.Lock()
	defer l.mu.Unlock()
	l.takeBack(nil, func(v *pluginValue) bool { return v.plugin == plugin })
}

// Save implements [lua.Config].
func (c pluginConfig) Save(path []string, value any) error {
	path = canonical(path)
	s := c.store
	if value == nil {
		before := s.Config()
		if err := s.RemoveConfigField(ScopeGlobal, SettingPath(path...)); err != nil {
			return err
		}
		l := &s.pluginLayer
		l.mu.Lock()
		defer l.mu.Unlock()
		l.before = cmp.Or(l.before, before)
		// This was not the user's doing.
		l.chosen = slices.DeleteFunc(l.chosen, func(key []string) bool { return len(key) >= len(path) && slices.Equal(key[:len(path)], path) })
		return nil
	}
	setting, err := settingAt(path)
	if err == nil {
		value, err = setting.fit(path, value)
	}
	if err != nil {
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	edit := func(data []byte) ([]byte, error) { return setJSON(data, path, value) }
	if err := s.atomicWrite(ScopeGlobal, edit); err != nil {
		return err
	}
	s.pluginLayer.yield(edit)
	// Nobody has to read the file again: the plugin set the same.
	s.captureStalenessSnapshotLocked(s.loadedPaths)
	return nil
}

// setJSON is merge for a config file, of which the rest stays as it is.
func setJSON(data []byte, path []string, value any) ([]byte, error) {
	table, ok := value.(map[string]any)
	if !ok {
		key := SettingPath(path...)
		return sjson.SetBytes(data, key, merge(path, gjson.GetBytes(data, key).Value(), value))
	}
	var err error
	for _, name := range slices.Sorted(maps.Keys(table)) {
		if data, err = setJSON(data, append(slices.Clone(path), name), table[name]); err != nil {
			return nil, err
		}
	}
	return data, nil
}

// Apply implements [lua.Config].
func (c pluginConfig) Apply(ctx context.Context) error {
	l := &c.store.pluginLayer
	var err error
	if l.pending() {
		c.store.writeMu.Lock()
		err = c.store.applyPluginsLocked(ctx)
		c.store.writeMu.Unlock()
	}
	l.mu.Lock()
	before, onChange := l.before, l.onChange
	l.before = nil
	l.mu.Unlock()
	if before != nil && onChange != nil {
		onChange(before)
	}
	return err
}

// Reload implements [lua.Config].
func (c pluginConfig) Reload(ctx context.Context) error {
	err := c.store.ReloadFromDisk(ctx)
	if err != nil {
		// Trying again when the plugins are loaded would only say the same.
		l := &c.store.pluginLayer
		l.mu.Lock()
		defer l.mu.Unlock()
		l.read = l.written
	}
	return err
}
