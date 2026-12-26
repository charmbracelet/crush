package plugins

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	// LuaExt is the extension of plugins written in Lua.
	LuaExt = ".lua"

	// LuaInit is the file that makes its folder one Lua plugin. The other
	// files of such a folder are modules for it to require.
	LuaInit = "init" + LuaExt

	// LuaModules is the folder beside Lua plugins with what they need:
	// modules to require, and data. Nothing in it is a plugin.
	LuaModules = "lua"
)

// LuaPlugins lists the entry files of the Lua plugins in the given plugins
// directories, in load order. A plugin is a *.lua file in a root or in a
// folder of one, which is where installs land, or a folder with an init.lua.
// Folders can be links. Hidden entries are skipped.
//
// The last of several plugins with one name is the one that counts, so what
// was installed comes first: it must not take the place of what users wrote
// themselves.
func LuaPlugins(roots ...string) []string {
	var all []string
	for _, root := range roots {
		own, installed := luaFiles(root), []string(nil)
		entries, _ := os.ReadDir(root)
		for _, entry := range entries {
			dir := filepath.Join(root, entry.Name())
			if entry.Name() == LuaModules || strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			if info, err := os.Stat(dir); err != nil || !info.IsDir() {
				continue
			}
			if strings.Contains(entry.Name(), DirSeparator) {
				installed = append(installed, luaEntries(dir)...)
			} else {
				own = append(own, luaEntries(dir)...)
			}
		}
		slices.Sort(installed)
		slices.Sort(own)
		all = slices.Concat(all, installed, own)
	}
	return all
}

// luaEntries lists the plugins of a folder: its init.lua, or without one
// every Lua file in it.
func luaEntries(dir string) []string {
	files := luaFiles(dir)
	if entry := filepath.Join(dir, LuaInit); slices.Contains(files, entry) {
		return []string{entry}
	}
	return files
}

func luaFiles(dir string) []string {
	entries, _ := os.ReadDir(dir)
	var files []string
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() && strings.HasSuffix(name, LuaExt) && !strings.HasPrefix(name, ".") {
			files = append(files, filepath.Join(dir, name))
		}
	}
	return files
}

// LuaName returns what the Lua plugin with the given entry file is called:
// its file's name, or for an init.lua its folder's. An installed repository's
// folder starts with the author, which is not part of the name.
func LuaName(file string) string {
	name := strings.TrimSuffix(filepath.Base(file), LuaExt)
	if name+LuaExt != LuaInit {
		return name
	}
	folder := filepath.Base(filepath.Dir(file))
	if _, repo, ok := strings.Cut(folder, DirSeparator); ok && repo != "" {
		return repo
	}
	return folder
}
