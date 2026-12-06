package fsext

import (
	"bufio"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// globalGitConfigPaths returns the global git config locations in the same
// order go-git uses for config.Paths(GlobalScope): $XDG_CONFIG_HOME/git/config
// (only when XDG_CONFIG_HOME is set), ~/.gitconfig, then ~/.config/git/config.
func globalGitConfigPaths() []string {
	home, _ := os.UserHomeDir()
	return globalGitConfigPathsFor(os.Getenv("XDG_CONFIG_HOME"), home)
}

// globalGitConfigPathsFor builds the global git config path list from an
// explicit XDG directory and home directory.
func globalGitConfigPathsFor(xdg, home string) []string {
	var files []string
	if xdg != "" {
		files = append(files, filepath.Join(xdg, "git", "config"))
	}
	if home != "" {
		files = append(files,
			filepath.Join(home, ".gitconfig"),
			filepath.Join(home, ".config", "git", "config"),
		)
	}
	return files
}

// gitGlobalExcludesFile returns the core.excludesFile value from the first
// existing global git config file, mirroring go-git's LoadConfig(GlobalScope)
// which reads only the first file it can open. It does not read
// $GIT_CONFIG_GLOBAL.
func gitGlobalExcludesFile() string {
	return firstExistingExcludes(globalGitConfigPaths())
}

// firstExistingExcludes opens the first readable path and returns its
// core.excludesFile value.
func firstExistingExcludes(paths []string) string {
	for _, file := range paths {
		f, err := os.Open(file)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return ""
		}
		value := readCoreExcludesFile(f)
		f.Close()
		return value
	}
	return ""
}

// readCoreExcludesFile parses a git config stream and returns the last
// core.excludesFile value, matching git's last-one-wins behaviour.
func readCoreExcludesFile(r io.Reader) string {
	scanner := bufio.NewScanner(r)
	section := ""
	var value string
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			end := strings.Index(line, "]")
			if end < 0 {
				continue
			}
			header := strings.TrimSpace(line[1:end])
			if i := strings.IndexAny(header, " \t\""); i >= 0 {
				header = header[:i]
			}
			section = header
			continue
		}
		if !strings.EqualFold(section, "core") {
			continue
		}
		key, val := parseGitConfigOption(line)
		if strings.EqualFold(key, "excludesfile") {
			value = val
		}
	}
	return value
}

// parseGitConfigOption splits an option line into a key and value. A bare
// key without "=" is a boolean true; its value is returned as "true".
func parseGitConfigOption(line string) (key, value string) {
	if i := strings.Index(line, "="); i >= 0 {
		key = strings.TrimSpace(line[:i])
		value = strings.TrimSpace(line[i+1:])
	} else {
		return strings.TrimSpace(line), "true"
	}
	if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
		value = value[1 : len(value)-1]
		value = strings.ReplaceAll(value, `\"`, `"`)
		value = strings.ReplaceAll(value, `\\`, `\`)
	}
	return key, value
}
