package model

import (
	"image"
	"testing"

	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/skills"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"
)

func sidebarTestSkills(names ...string) []*skills.SkillState {
	states := make([]*skills.SkillState, 0, len(names))
	for _, name := range names {
		states = append(states, &skills.SkillState{Name: name, Path: "/skills/" + name + "/SKILL.md"})
	}
	return states
}

func TestSidebarSkillsSection_Memoized(t *testing.T) {
	t.Parallel()

	u := newHostThemeTestUI(t, nil)
	u.skillStates = sidebarTestSkills("alpha-skill")

	first := u.sidebarSkillsSection(40)
	require.Contains(t, stripANSI(first), "alpha-skill")
	require.Equal(t, u.skillsInfo(40, len(u.skillStatusItems()), true), first)
	require.True(t, sameString(first, u.sidebarSkillsSection(40)),
		"unchanged inputs must hit the cache")

	// New skill states are rendered once the list is invalidated, as the
	// skill event handler does.
	u.skillStates = sidebarTestSkills("bravo-skill")
	u.invalidateSkillItems()
	changed := u.sidebarSkillsSection(40)
	require.Contains(t, stripANSI(changed), "bravo-skill")
	require.NotContains(t, stripANSI(changed), "alpha-skill")

	narrow := u.sidebarSkillsSection(30)
	require.Equal(t, u.skillsInfo(30, len(u.skillStatusItems()), true), narrow)
	require.NotEqual(t, changed, narrow)

	gruvbox, err := styles.LoadTheme("gruvbox-dark")
	require.NoError(t, err)
	u.applyTheme(gruvbox)
	themed := u.sidebarSkillsSection(30)
	require.Equal(t, u.skillsInfo(30, len(u.skillStatusItems()), true), themed)
	require.NotEqual(t, narrow, themed, "a theme change must re-render the skills section")
}

// TestSidebar_RedrawsOnEveryInput asserts the sidebar reuses its content
// and clipped output while nothing changed, and that every input change
// draws the same sidebar as one rendered without any cache.
func TestSidebar_RedrawsOnEveryInput(t *testing.T) {
	t.Parallel()

	u := newHostThemeTestUI(t, nil)
	u.session = &session.Session{ID: "s", Title: "Sidebar session"}
	// More skills than fit, so the content scrolls.
	u.skillStates = sidebarTestSkills("one", "two", "three", "four", "five", "six",
		"seven", "eight", "nine", "ten", "eleven", "twelve")
	setWidth := func(w int) {
		u.layout.sidebar = image.Rect(0, 0, w, 40)
		u.cacheSidebarLogo(w)
	}
	setWidth(32)
	frame := func() string {
		u.updateSidebarScrollState()
		scr := uv.NewScreenBuffer(u.layout.sidebar.Dx(), u.layout.sidebar.Dy())
		u.drawSidebar(scr, u.layout.sidebar)
		return scr.Render()
	}
	uncached := func() string {
		u.invalidateSkillItems()
		u.sidebarFiles = sidebarFilesCache{}
		u.sidebarMemo = sidebarMemo{}
		return frame()
	}

	first := frame()
	content, out := u.sidebarContent, u.sidebarMemo.contentOut
	require.Equal(t, first, frame())
	require.True(t, sameString(content, u.sidebarContent), "unchanged sections must not be joined again")
	require.True(t, sameString(out, u.sidebarMemo.contentOut), "unchanged content must not be clipped again")

	steps := []struct {
		name  string
		apply func()
	}{
		{"title", func() { u.session.Title = "Renamed session" }},
		{"scroll", func() { u.sidebarOffset = 2 }},
		{"skills", func() {
			u.skillStates = sidebarTestSkills("thirteen", "fourteen", "fifteen")
			u.invalidateSkillItems()
		}},
		{"files", func() { u.sessionFiles = sidebarTestFiles("a.go") }},
		{"width", func() { setWidth(28) }},
		{"theme", func() {
			gruvbox, err := styles.LoadTheme("gruvbox-dark")
			require.NoError(t, err)
			u.applyTheme(gruvbox)
		}},
	}
	before := first
	for _, step := range steps {
		step.apply()
		got := frame()
		require.NotEqual(t, before, got, step.name)
		require.Equal(t, uncached(), got, step.name)
		before = got
	}
}
