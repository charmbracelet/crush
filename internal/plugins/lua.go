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
)

// LuaPlugins lists the entry files of the Lua plugins in the given plugins
// directories, in load order. A plugin is a *.lua file in a root or in a
// folder of one, which is where installs land, or a folder with an init.lua.
// Hidden entries are skipped.
func LuaPlugins(roots ...string) []string {
	var all []string
	for _, root := range roots {
		found := luaFiles(root)
		entries, _ := os.ReadDir(root)
		for _, entry := range entries {
			if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") {
				found = append(found, luaEntries(filepath.Join(root, entry.Name()))...)
			}
		}
		slices.Sort(found)
		all = append(all, found...)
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
