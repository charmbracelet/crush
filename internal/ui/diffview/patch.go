package diffview

import (
	"strings"

	"github.com/aymanbagabas/go-udiff"
)

// Patch sets a unified diff of path, as diff.GenerateDiff writes it, to show
// instead of diffing a before and after file. Only the lines the diff
// carries can be shown, so its context lines are fixed and ContextLines has
// no effect.
func (dv *DiffView) Patch(path, patch string) *DiffView {
	dv.before = file{path: path}
	dv.after = file{path: path}
	dv.patch = patch
	dv.clearCaches()
	return dv
}

// oldSide returns the text of the lines u keeps or deletes.
func oldSide(u udiff.UnifiedDiff) string {
	var b strings.Builder
	for _, h := range u.Hunks {
		for _, l := range h.Lines {
			if l.Kind != udiff.Insert {
				b.WriteString(l.Content)
			}
		}
	}
	return b.String()
}
