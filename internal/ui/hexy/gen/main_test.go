package main

import (
	"math"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGenerateMatchesCommitted(t *testing.T) {
	t.Parallel()
	svg, err := os.ReadFile("../hexy.svg")
	require.NoError(t, err)
	want, err := os.ReadFile("../payload_gen.go")
	require.NoError(t, err)
	got, err := generate(svg)
	require.NoError(t, err)
	require.Equal(t, string(want), string(got), "payload_gen.go is stale: run go generate ./internal/ui/hexy")
}

func TestParsePath(t *testing.T) {
	t.Parallel()
	on := func(x, y float64) point { return point{x: x, y: y, on: true} }
	cases := map[string]struct {
		d        string
		want     [][]point
		segments int
	}{
		"absolute": {
			d:        "M0 0L10 0L10 10Z",
			want:     [][]point{{on(0, 0), on(10, 0), on(10, 10)}},
			segments: 4,
		},
		"relative and implicit lineto": {
			d:        "m1,1 10 0 0 10h-5v-2z",
			want:     [][]point{{on(1, 1), on(11, 1), on(11, 11), on(6, 11), on(6, 9)}},
			segments: 6,
		},
		"explicit close point is dropped": {
			d:        "M0 0L4 0L4 4L0 0Z",
			want:     [][]point{{on(0, 0), on(4, 0), on(4, 4)}},
			segments: 5,
		},
		"quadratic": {
			d:        "M0 0Q5 10 10 0L5 -5Z",
			want:     [][]point{{on(0, 0), {x: 5, y: 10}, on(10, 0), on(5, -5)}},
			segments: 4,
		},
		"drawing after close starts at the subpath start": {
			d:    "M0 0L4 0L4 4ZL0 4L-4 4Z",
			want: [][]point{{on(0, 0), on(4, 0), on(4, 4)}, {on(0, 0), on(0, 4), on(-4, 4)}},
			// The implied moveto after Z counts.
			segments: 8,
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, segments, err := parsePath(c.d)
			require.NoError(t, err)
			require.Equal(t, c.want, got)
			require.Equal(t, c.segments, segments)
		})
	}
}

func TestParsePathErrors(t *testing.T) {
	t.Parallel()
	for name, d := range map[string]string{
		"no moveto":         "10 10",
		"number after Z":    "M0 0L1 0L1 1Z 5 5",
		"missing numbers":   "M0 0L1",
		"unsupported arc":   "M0 0A5 5 0 0 1 10 0Z",
		"unsupported curve": "M0 0S1 1 2 2Z",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, _, err := parsePath(d)
			require.Error(t, err)
		})
	}
}

func TestCubicToQuads(t *testing.T) {
	t.Parallel()
	p0, c1, c2, p3 := point{x: 0, y: 0, on: true}, point{x: 0, y: 100}, point{x: 100, y: 100}, point{x: 100, y: 0, on: true}
	got := cubicToQuads(p0, c1, c2, p3)
	require.Len(t, got, 4)
	require.Equal(t, []bool{false, true, false, true}, []bool{got[0].on, got[1].on, got[2].on, got[3].on})
	require.Equal(t, p3, got[3])

	// The split point lies on the cubic at t=0.5.
	require.InDelta(t, 50, got[1].x, 1e-9)
	require.InDelta(t, 75, got[1].y, 1e-9)

	// Each quadratic stays close to the cubic at its own midpoint.
	cubic := func(t float64) (float64, float64) {
		u := 1 - t
		x := u*u*u*p0.x + 3*u*u*t*c1.x + 3*u*t*t*c2.x + t*t*t*p3.x
		y := u*u*u*p0.y + 3*u*u*t*c1.y + 3*u*t*t*c2.y + t*t*t*p3.y
		return x, y
	}
	quadMid := func(a, c, b point) (float64, float64) {
		return (a.x + 2*c.x + b.x) / 4, (a.y + 2*c.y + b.y) / 4
	}
	for _, q := range []struct {
		t       float64
		a, c, b point
	}{{0.25, p0, got[0], got[1]}, {0.75, got[1], got[2], got[3]}} {
		cx, cy := cubic(q.t)
		qx, qy := quadMid(q.a, q.c, q.b)
		require.Less(t, math.Hypot(cx-qx, cy-qy), 1.0)
	}
}

func TestGenerateRejectsBadSVG(t *testing.T) {
	t.Parallel()
	for name, svg := range map[string]string{
		"no viewBox": `<svg><path d="M0 0L1 1L1 0Z"/></svg>`,
		"no paths":   `<svg viewBox="0 0 10 10"></svg>`,
		"bad path":   `<svg viewBox="0 0 10 10"><path d="M0 0A1 1 0 0 1 2 2Z"/></svg>`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := generate([]byte(svg))
			require.Error(t, err)
		})
	}
}
