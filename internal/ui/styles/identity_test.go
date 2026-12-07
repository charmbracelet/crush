package styles

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAgentColorMapsKnownRoles(t *testing.T) {
	t.Parallel()

	sty := CharmtonePantera()

	require.Equal(t, colorToHex(sty.Identity.Parent), colorToHex(sty.AgentColor("")))
	for _, label := range []string{"coder", "parent", "main", "Crush"} {
		require.Equal(t, colorToHex(sty.Identity.Parent), colorToHex(sty.AgentColor(label)), label)
	}

	cases := map[string]string{
		"explore":      colorToHex(sty.Identity.Explore),
		"explore-auth": colorToHex(sty.Identity.Explore),
		"review":       colorToHex(sty.Identity.Review),
		"tests":        colorToHex(sty.Identity.Tests),
		"docs":         colorToHex(sty.Identity.Docs),
		"shell":        colorToHex(sty.Identity.Shell),
	}
	for label, want := range cases {
		require.Equal(t, want, colorToHex(sty.AgentColor(label)), label)
	}

	require.NotEqual(t, colorToHex(sty.AgentColor("explore")), colorToHex(sty.AgentColor("review")))
	require.NotEqual(t, colorToHex(sty.AgentColor("tests")), colorToHex(sty.AgentColor("docs")))
}

func TestAgentColorFallbackIsStable(t *testing.T) {
	t.Parallel()

	sty := CharmtonePantera()
	first := colorToHex(sty.AgentColor("zeta-impl"))
	require.Equal(t, first, colorToHex(sty.AgentColor("zeta-impl")),
		"the same label must keep the same hue")
	fresh := CharmtonePantera()
	require.Equal(t, first, colorToHex(fresh.AgentColor("zeta-impl")),
		"the hue must survive a restart")
}

func TestAllBuiltinThemesHaveIdentityColors(t *testing.T) {
	t.Parallel()

	for _, name := range BuiltinThemeNames() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			sty, err := LoadTheme(name)
			require.NoError(t, err)

			for _, role := range []string{"", "explore", "review", "tests", "docs", "shell"} {
				c := sty.AgentColor(role)
				require.NotNil(t, c, "role %q", role)
				require.NotEmpty(t, colorToHex(c), "role %q", role)
			}
			require.NotNil(t, sty.AgentColor("zeta-impl"), "fallback")
			require.NotEqual(t,
				colorToHex(sty.AgentColor("explore")),
				colorToHex(sty.AgentHoverColor("explore")),
				"hover must brighten the identity hue",
			)
		})
	}
}

func TestAgentHoverColorBrightens(t *testing.T) {
	t.Parallel()

	sty := CharmtonePantera()
	base := sty.AgentColor("explore")
	hover := sty.AgentHoverColor("explore")

	require.NotEqual(t, colorToHex(base), colorToHex(hover))

	br, bg, bb, _ := base.RGBA()
	hr, hg, hb, _ := hover.RGBA()
	baseLum := 0.2126*float64(br) + 0.7152*float64(bg) + 0.0722*float64(bb)
	hoverLum := 0.2126*float64(hr) + 0.7152*float64(hg) + 0.0722*float64(hb)
	require.Greater(t, hoverLum, baseLum, "hover must raise lightness")
}
