package shell

import (
	"slices"
	"strings"
)

// commandWrapper describes a command that runs another, such as `nice curl`.
type commandWrapper struct {
	// name is the wrapper's command name.
	name string
	// boolFlags and valueFlags are every flag the wrapper accepts; any other
	// makes it opaque. A value flag consumes the next token (`nice -n 10`).
	boolFlags, valueFlags []string
	// pathFlags are accepted flags that clear PATH, so the command they run
	// is no longer found where the shell would find it. unsetFlags are
	// value flags that drop the variable they name.
	pathFlags, unsetFlags []string
	// skipOperands counts the wrapper's own operands (`timeout 5 ls` → 1).
	skipOperands int
	// assigns marks env: a lone - means -i, and NAME=VALUE operands come first.
	assigns bool
}

// commandWrappers lists the flags each wrapper may be looked through with.
// Every flag here leaves the command and its directory alone, so env -S, -P,
// -C and -a are opaque. Those that change the PATH lookup (env -i, -u PATH,
// a lone -, or a PATH= operand, and the same for PATHEXT) are understood but
// still make the wrapper opaque: with PATH gone, `env -i git` can run a ./git
// from the project instead of the git the name suggests.
var commandWrappers = []commandWrapper{
	{
		name:       "env",
		boolFlags:  []string{"-i", "--ignore-environment", "-0", "--null", "-v", "--debug"},
		valueFlags: []string{"-u", "--unset"},
		pathFlags:  []string{"-i", "--ignore-environment"},
		unsetFlags: []string{"-u", "--unset"},
		assigns:    true,
	},
	{name: "nohup"},
	{name: "nice", valueFlags: []string{"-n", "--adjustment"}},
	{
		name:         "timeout",
		boolFlags:    []string{"-p", "--preserve-status", "-f", "--foreground", "-v", "--verbose"},
		valueFlags:   []string{"-s", "--signal", "-k", "--kill-after"},
		skipOperands: 1,
	},
}

// ResolveArgv returns the command argv runs behind any wrappers, so
// `nice -n 10 env X=1 curl x` resolves to `curl x`. opaque reports a wrapper
// that hides its command or changes how its name is looked up: `env -S
// 'curl x'` resolves to itself, and `env -i git status` to `git status`
// although the git it runs is not the one on PATH. assigns reports that env
// NAME=VALUE operands were skipped.
func ResolveArgv(argv []string) (inner []string, opaque, assigns bool) {
	w := walkLayers(argv)
	if len(w.layers) == 0 {
		return nil, w.opaque(), w.assigns
	}
	return w.layers[len(w.layers)-1], w.opaque(), w.assigns
}

// layerWalk is what commandLayers learns about an argv.
type layerWalk struct {
	// layers is argv and every non-empty command it wraps, outermost first.
	layers [][]string
	// hidden reports that the walk stopped at a wrapper hiding its command,
	// which is then the last layer.
	hidden bool
	// rehomed reports that a wrapper changed PATH or PATHEXT, so the
	// layers inside it may not run the programs they name.
	rehomed bool
	// assigns reports that env NAME=VALUE operands were skipped.
	assigns bool
}

// opaque reports that the walk cannot vouch for what the argv runs.
func (w layerWalk) opaque() bool { return w.hidden || w.rehomed }

// commandLayers returns argv and every non-empty command it wraps, outermost
// first, with whether any wrapper is opaque.
func commandLayers(argv []string) (layers [][]string, opaque, assigns bool) {
	w := walkLayers(argv)
	return w.layers, w.opaque(), w.assigns
}

// walkLayers peels argv one wrapper at a time. Every peel shortens argv, so
// the walk needs no depth limit.
func walkLayers(argv []string) layerWalk {
	var walk layerWalk
	for len(argv) > 0 {
		walk.layers = append(walk.layers, argv)
		p := peel(argv)
		walk.rehomed = walk.rehomed || p.rehomed
		if p.hidden {
			walk.hidden = true
			return walk
		}
		if !p.ok {
			break
		}
		inner := p.inner
		if wrapperFor(argv[0]).assigns {
			// GNU env treats any operand holding = as an assignment.
			for len(inner) > 0 && strings.Contains(inner[0], "=") {
				name, _, _ := strings.Cut(inner[0], "=")
				walk.rehomed = walk.rehomed || isLookupVar(name)
				inner = inner[1:]
				walk.assigns = true
			}
		}
		argv = inner
	}
	return walk
}

// blockedName names the innermost command blockFunc refused in args, so
// `env X=1 curl` reports curl. hidden reports that the refusal is of an
// opaque wrapper rather than of a command by name.
func blockedName(args []string, blockFunc BlockFunc) (name string, hidden bool) {
	walk := walkLayers(args)
	last := len(walk.layers) - 1
	for i := last; i >= 0; i-- {
		if blockFunc(walk.layers[i]) {
			// Every name check judges the innermost command, so a layer
			// outside it only matches because a wrapper is opaque.
			return normalizeCommand(walk.layers[i][0]), i < last || walk.hidden
		}
	}
	return "", false
}

// blockSentence explains a block: "curl is a dangerous command", or "env
// hides the command it runs" for an opaque wrapper.
func blockSentence(name string, hidden bool) string {
	if hidden {
		return name + " hides the command it runs"
	}
	return name + " is a dangerous command"
}

// wrapperFor returns the wrapper named by cmd, or the zero wrapper.
func wrapperFor(cmd string) commandWrapper {
	name := normalizeCommand(cmd)
	idx := slices.IndexFunc(commandWrappers, func(w commandWrapper) bool { return w.name == name })
	if idx < 0 {
		return commandWrapper{}
	}
	return commandWrappers[idx]
}

// peeled is what peel learns about one wrapper.
type peeled struct {
	// inner is the command the wrapper runs, valid when ok.
	inner []string
	// ok is false when argv is not a wrapper or has no command (`env`
	// alone prints the environment).
	ok bool
	// hidden reports a flag that hides the command.
	hidden bool
	// rehomed reports a wrapper named by path, or a flag that changes PATH
	// such as env -i or -u PATH: either way the command may not be the
	// program its name suggests.
	rehomed bool
}

// peel strips a leading wrapper and returns the command it runs.
func peel(argv []string) peeled {
	if len(argv) == 0 {
		return peeled{}
	}
	w := wrapperFor(argv[0])
	if w.name == "" {
		return peeled{}
	}

	// ./env is whatever file the project put there, so it is never vouched
	// for. It is still looked through, so /usr/bin/nice cannot carry curl
	// past the block list.
	p := peeled{rehomed: isPathQualified(argv[0])}
	rest := argv[1:]
	operandsSkipped := 0
	for len(rest) > 0 {
		tok := rest[0]
		switch {
		case tok == "--" && operandsSkipped == 0:
			// -- ends the options, not the wrapper's own operands:
			// `timeout -- 5 curl` still reads 5 as the duration. Once an
			// operand is read getopt has stopped, so in `timeout 5 -- x`
			// the -- is the command, which the cases below handle.
			rest = rest[1:]
			if len(rest) < w.skipOperands {
				return peeled{}
			}
			rest = rest[w.skipOperands:]
			// env still reads a lone - here: `env -- - git` clears PATH.
			if w.assigns && len(rest) > 0 && rest[0] == "-" {
				p.rehomed = true
				rest = rest[1:]
			}
			p.inner, p.ok = rest, len(rest) > 0
			return p
		case tok == "-" && w.assigns:
			// A lone - is -i: it empties the environment, PATH included.
			p.rehomed = true
			rest = rest[1:]
		case isFlag(tok) && operandsSkipped == 0:
			// getopt stops at the first operand, so `timeout 5 -s` runs -s.
			f := w.scanFlag(tok)
			if !f.known {
				return peeled{hidden: true}
			}
			rest = rest[1:]
			value := f.value
			if f.takesNext {
				if len(rest) == 0 {
					return peeled{}
				}
				value = rest[0]
				rest = rest[1:]
			}
			p.rehomed = p.rehomed || slices.ContainsFunc(f.names, func(name string) bool {
				return slices.Contains(w.pathFlags, name) ||
					slices.Contains(w.unsetFlags, name) && isLookupVar(value)
			})
		case operandsSkipped < w.skipOperands:
			operandsSkipped++
			rest = rest[1:]
		default:
			// First token that is not part of the wrapper's own
			// arguments: this is the command being wrapped.
			p.inner, p.ok = rest, true
			return p
		}
	}
	// Wrapper with no inner command.
	return peeled{}
}

// scannedFlag is one flag token read the way getopt reads it.
type scannedFlag struct {
	// names are the flags in the token: one for a long flag, one per
	// letter for a short cluster such as -iu.
	names []string
	// value is the value given in the token itself, as in -uFOO or
	// --unset=FOO.
	value string
	// takesNext reports that the next token is the value instead, as in
	// `-iu FOO`.
	takesNext bool
	// known is false for a flag outside the wrapper's spec.
	known bool
}

// scanFlag reads flag tok the way getopt does.
func (w commandWrapper) scanFlag(tok string) scannedFlag {
	if strings.HasPrefix(tok, "--") {
		name, value, inline := strings.Cut(tok, "=")
		switch {
		case slices.Contains(w.valueFlags, name):
			return scannedFlag{names: []string{name}, value: value, takesNext: !inline, known: true}
		case slices.Contains(w.boolFlags, name) && !inline:
			return scannedFlag{names: []string{name}, known: true}
		}
		return scannedFlag{}
	}
	var f scannedFlag
	for i := 1; i < len(tok); i++ {
		flag := "-" + tok[i:i+1]
		switch {
		case slices.Contains(w.valueFlags, flag):
			f.names = append(f.names, flag)
			f.value = tok[i+1:]
			f.takesNext = f.value == ""
			f.known = true
			return f
		case !slices.Contains(w.boolFlags, flag):
			return scannedFlag{}
		}
		f.names = append(f.names, flag)
	}
	f.known = true
	return f
}

// isPathQualified reports whether cmd names a file by path rather than by
// bare name: ./env, /usr/bin/env, or the drive-relative C:env on Windows.
func isPathQualified(cmd string) bool {
	return strings.ContainsAny(cmd, `/\:`)
}

// OpaqueOnlyByPath reports whether argv is opaque only because a wrapper in
// it is named by path, so calling each wrapper by bare name would make it
// transparent: /usr/bin/env git status, but not env -i git status.
func OpaqueOnlyByPath(argv []string) bool {
	walk := walkLayers(argv)
	if !walk.opaque() {
		return false
	}
	bare := slices.Clone(argv)
	for _, layer := range walk.layers {
		if w := wrapperFor(layer[0]); w.name != "" && isPathQualified(layer[0]) {
			bare[len(argv)-len(layer)] = w.name
		}
	}
	return !walkLayers(bare).opaque()
}

// isLookupVar reports whether name steers which file a command name runs:
// PATH everywhere, and PATHEXT, which picks the extension on Windows.
// Windows folds the case of variable names, so any spelling counts.
func isLookupVar(name string) bool {
	return strings.EqualFold(name, "PATH") || strings.EqualFold(name, "PATHEXT")
}

// isFlag reports whether tok is a command-line flag rather than an operand.
func isFlag(tok string) bool {
	return len(tok) > 1 && strings.HasPrefix(tok, "-") && tok != "--"
}
