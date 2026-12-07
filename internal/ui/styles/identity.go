package styles

import (
	"fmt"
	"hash/fnv"
	"image/color"
	"math"
	"strings"

	"charm.land/lipgloss/v2"
)

// AgentColor returns the stable identity hue for an agent label. Known
// roles map to fixed theme colors; anything else hashes into the fallback
// palette so the same label keeps the same hue across restarts.
func (s *Styles) AgentColor(label string) color.Color {
	if s == nil {
		return nil
	}
	switch agentRole(label) {
	case "parent":
		return s.Identity.Parent
	case "explore":
		return s.Identity.Explore
	case "review":
		return s.Identity.Review
	case "tests":
		return s.Identity.Tests
	case "docs":
		return s.Identity.Docs
	case "shell":
		return s.Identity.Shell
	}

	palette := make([]color.Color, 0, len(s.Identity.Fallback))
	for _, c := range s.Identity.Fallback {
		if c != nil {
			palette = append(palette, c)
		}
	}
	if len(palette) == 0 {
		return s.Identity.Parent
	}
	return palette[stableHash(label)%uint32(len(palette))]
}

// AgentHoverColor brightens the label's identity hue for a hovered block.
func (s *Styles) AgentHoverColor(label string) color.Color {
	return brightenColor(s.AgentColor(label), 0.18)
}

// agentRole normalizes a dispatch label to a known role, or "" for an
// unlisted label. Only the first word of the label is considered.
func agentRole(label string) string {
	token := strings.ToLower(strings.TrimSpace(label))
	if token == "" {
		return "parent"
	}
	if i := strings.IndexAny(token, " \t-_/"); i > 0 {
		token = token[:i]
	}
	switch token {
	case "parent", "coder", "crush", "main", "assistant":
		return "parent"
	case "explore", "explorer", "research", "recon":
		return "explore"
	case "review", "reviewer", "audit", "critique":
		return "review"
	case "test", "tests", "tester", "verify", "verification":
		return "tests"
	case "doc", "docs", "documentation", "writer":
		return "docs"
	case "shell", "bash", "sh", "script", "exec":
		return "shell"
	default:
		return ""
	}
}

// stableHash is deterministic across restarts, unlike map iteration or
// runtime seeding, so a label keeps its fallback hue for the session.
func stableHash(label string) uint32 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(strings.ToLower(strings.TrimSpace(label))))
	return h.Sum32()
}

// brightenColor raises the HSL lightness of c by amount (0..1).
func brightenColor(c color.Color, amount float64) color.Color {
	if c == nil {
		return nil
	}
	r0, g0, b0, _ := c.RGBA()
	h, s, l := rgbToHSL(
		float64(r0)/65535,
		float64(g0)/65535,
		float64(b0)/65535,
	)
	l = math.Min(1, l+amount)
	r, g, b := hslToRGB(h, s, l)
	return lipgloss.Color(fmt.Sprintf("#%02x%02x%02x",
		uint8(math.Round(r*255)),
		uint8(math.Round(g*255)),
		uint8(math.Round(b*255)),
	))
}

func rgbToHSL(r, g, b float64) (h, s, l float64) {
	maxC := math.Max(r, math.Max(g, b))
	minC := math.Min(r, math.Min(g, b))
	l = (maxC + minC) / 2
	if maxC == minC {
		return 0, 0, l
	}
	d := maxC - minC
	if l > 0.5 {
		s = d / (2 - maxC - minC)
	} else {
		s = d / (maxC + minC)
	}
	switch maxC {
	case r:
		h = (g - b) / d
		if g < b {
			h += 6
		}
	case g:
		h = (b-r)/d + 2
	default:
		h = (r-g)/d + 4
	}
	h /= 6
	return h, s, l
}

func hslToRGB(h, s, l float64) (r, g, b float64) {
	if s == 0 {
		return l, l, l
	}
	var q float64
	if l < 0.5 {
		q = l * (1 + s)
	} else {
		q = l + s - l*s
	}
	p := 2*l - q
	return hueToRGB(p, q, h+1.0/3),
		hueToRGB(p, q, h),
		hueToRGB(p, q, h-1.0/3)
}

func hueToRGB(p, q, t float64) float64 {
	if t < 0 {
		t++
	}
	if t > 1 {
		t--
	}
	switch {
	case t < 1.0/6:
		return p + (q-p)*6*t
	case t < 1.0/2:
		return q
	case t < 2.0/3:
		return p + (q-p)*(2.0/3-t)*6
	default:
		return p
	}
}
