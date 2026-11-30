// Command render replays a captured ANSI stream into a grid and emits the final
// screen as linear SGR-styled lines, which freeze can turn into an image.
package main

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

type cell struct {
	r    rune
	sgr  string
}

type screen struct {
	w, h   int
	cells  [][]cell
	cx, cy int
	cur    string
	saveX  int
	saveY  int
}

func newScreen(w, h int) *screen {
	s := &screen{w: w, h: h}
	s.cells = make([][]cell, h)
	for y := range s.cells {
		s.cells[y] = make([]cell, w)
		for x := range s.cells[y] {
			s.cells[y][x] = cell{r: ' ', sgr: ""}
		}
	}
	return s
}

func (s *screen) clear(fromX, fromY, toX, toY int) {
	for y := fromY; y <= toY && y < s.h; y++ {
		if y < 0 {
			continue
		}
		for x := fromX; x <= toX && x < s.w; x++ {
			if x < 0 {
				continue
			}
			// Erased cells carry no style; keeping the current SGR here
			// paints underlined/faint blanks across the whole cleared run.
			s.cells[y][x] = cell{r: ' ', sgr: ""}
		}
	}
}

func (s *screen) put(r rune) {
	if unicode.Is(unicode.Mn, r) {
		if s.cx > 0 && s.cx <= s.w {
			s.cells[s.cy][s.cx-1].r = r
		}
		return
	}
	if s.cy >= 0 && s.cy < s.h && s.cx >= 0 && s.cx < s.w {
		s.cells[s.cy][s.cx] = cell{r: r, sgr: s.cur}
	}
	s.cx++
	if s.cx >= s.w {
		s.cx = s.w - 1
	}
}

func (s *screen) emit() string {
	var b strings.Builder
	for _, row := range s.cells {
		prev := "\x00"
		for _, c := range row {
			if c.sgr != prev {
				b.WriteString(c.sgr)
				prev = c.sgr
			}
			b.WriteRune(c.r)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func main() {
	in := flag.String("in", "", "input ANSI file")
	out := flag.String("out", "", "output linear ANSI file")
	w := flag.Int("w", 110, "width")
	h := flag.Int("h", 34, "height")
	flag.Parse()
	if *in == "" || *out == "" {
		fmt.Fprintln(os.Stderr, "usage: render -in FILE -out FILE [-w W] [-h H]")
		os.Exit(2)
	}
	data, err := os.ReadFile(*in)
	if err != nil {
		panic(err)
	}

	s := newScreen(*w, *h)
	p := ansi.NewParser()
	p.SetHandler(ansi.Handler{
		Print: func(r rune) { s.put(r) },
		Execute: func(b byte) {
			switch b {
			case '\r':
				s.cx = 0
			case '\n':
				s.cy++
				if s.cy >= s.h {
					s.cy = s.h - 1
				}
			case '\b':
				if s.cx > 0 {
					s.cx--
				}
			case '\t':
				s.cx = (s.cx / 8 * 8) + 8
				if s.cx >= s.w {
					s.cx = s.w - 1
				}
			}
		},
		HandleCsi: func(cmd ansi.Cmd, params ansi.Params) {
			arg := func(i, def int) int {
				v, _, ok := params.Param(i, def)
				if !ok {
					return def
				}
				return v
			}
			switch byte(cmd) {
			case 'm':
				if len(params) == 0 {
					s.cur = "\x1b[0m"
					return
				}
				var sb strings.Builder
				sb.WriteString("\x1b[")
				for i := 0; i < len(params); i++ {
					if i > 0 {
						sb.WriteByte(';')
					}
					fmt.Fprintf(&sb, "%d", arg(i, 0))
				}
				sb.WriteByte('m')
				s.cur = sb.String()
			case 'H', 'f':
				s.cy = arg(0, 1) - 1
				s.cx = arg(1, 1) - 1
				if s.cy < 0 {
					s.cy = 0
				}
				if s.cx < 0 {
					s.cx = 0
				}
			case 'J':
				switch arg(0, 0) {
				case 0:
					s.clear(s.cx, s.cy, s.w-1, s.h-1)
				case 1:
					s.clear(0, 0, s.cx, s.cy)
				case 2, 3:
					s.clear(0, 0, s.w-1, s.h-1)
					s.cx, s.cy = 0, 0
				}
			case 'K':
				switch arg(0, 0) {
				case 0:
					s.clear(s.cx, s.cy, s.w-1, s.cy)
				case 1:
					s.clear(0, s.cy, s.cx, s.cy)
				case 2:
					s.clear(0, s.cy, s.w-1, s.cy)
				}
			case 'A':
				s.cy -= arg(0, 1)
			case 'B':
				s.cy += arg(0, 1)
			case 'C':
				s.cx += arg(0, 1)
			case 'D':
				s.cx -= arg(0, 1)
			case 'G':
				s.cx = arg(0, 1) - 1
			case 'd':
				s.cy = arg(0, 1) - 1
			case 's':
				s.saveX, s.saveY = s.cx, s.cy
			case 'u':
				s.cx, s.cy = s.saveX, s.saveY
			}
			if s.cx < 0 {
				s.cx = 0
			}
			if s.cx >= s.w {
				s.cx = s.w - 1
			}
			if s.cy < 0 {
				s.cy = 0
			}
			if s.cy >= s.h {
				s.cy = s.h - 1
			}
		},
	})
	p.Parse(data)

	if err := os.WriteFile(*out, []byte(s.emit()), 0o644); err != nil {
		panic(err)
	}
	fmt.Printf("rendered %dx%d -> %s\n", s.w, s.h, *out)
}
