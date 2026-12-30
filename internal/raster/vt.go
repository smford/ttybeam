package raster

import (
	"image/color"
	"strconv"
	"strings"
	"unicode/utf8"
)

type attr struct {
	fg, bg       color.RGBA
	hasFG, hasBG bool
	bold, inv    bool
}

type cell struct {
	ch rune
	a  attr
}

// Screen is a server-side VT100/ANSI terminal state machine used for rasterizing
// terminal frames into images.
type Screen struct {
	Cols, Rows int
	grid       [][]cell
	mainGrid   [][]cell
	altGrid    [][]cell
	cx, cy     int
	scrollTop  int
	scrollBot  int
	wrapPend   bool
	showCursor bool
	curAttr    attr
	saved      struct{ cx, cy int }
	savedAlt   struct{ cx, cy int }

	state     int // 0: normal, 1: ESC, 2: CSI, 3: string(OSC/DCS), 4: string ESC, 5: charset
	csiBuf    strings.Builder
	escPrefix rune
	charsetG0 rune
	charsetG1 rune
	useG1     bool
	utf8Buf   []byte
}

var ansi16 = [16]color.RGBA{
	{0x0b, 0x0d, 0x10, 0xff}, {0xf8, 0x51, 0x49, 0xff}, {0x3f, 0xb9, 0x50, 0xff}, {0xd2, 0x99, 0x22, 0xff},
	{0x58, 0xa6, 0xff, 0xff}, {0xbc, 0x8c, 0xff, 0xff}, {0x39, 0xc5, 0xcf, 0xff}, {0xb1, 0xba, 0xc4, 0xff},
	{0x6e, 0x76, 0x81, 0xff}, {0xff, 0x7b, 0x72, 0xff}, {0x56, 0xd3, 0x64, 0xff}, {0xe3, 0xb3, 0x41, 0xff},
	{0x79, 0xc0, 0xff, 0xff}, {0xd2, 0xa8, 0xff, 0xff}, {0x56, 0xd4, 0xdd, 0xff}, {0xf0, 0xf6, 0xfc, 0xff},
}

var decSpecial = map[rune]rune{
	'`': '◆', 'a': '▒', 'f': '°', 'g': '±', 'j': '┘', 'k': '┐', 'l': '┌',
	'm': '└', 'n': '┼', 'o': '⎺', 'p': '⎻', 'q': '─', 'r': '⎼', 's': '⎽',
	't': '├', 'u': '┤', 'v': '┴', 'w': '┬', 'x': '│', 'y': '≤', 'z': '≥',
	'{': 'π', '|': '≠', '}': '£', '~': '·',
}

// NewScreen creates a Screen with initial dimensions cols x rows.
func NewScreen(cols, rows int) *Screen {
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}
	s := &Screen{
		Cols:       cols,
		Rows:       rows,
		scrollBot:  rows - 1,
		showCursor: true,
		charsetG0:  'B',
		charsetG1:  'B',
	}
	s.mainGrid = s.makeGrid(cols, rows)
	s.grid = s.mainGrid
	return s
}

func (s *Screen) blankCell() cell {
	if !s.curAttr.hasBG {
		return cell{ch: ' '}
	}
	return cell{ch: ' ', a: attr{bg: s.curAttr.bg, hasBG: true}}
}

func (s *Screen) makeRow(cols int) []cell {
	r := make([]cell, cols)
	b := s.blankCell()
	for i := range r {
		r[i] = b
	}
	return r
}

func (s *Screen) makeGrid(cols, rows int) [][]cell {
	g := make([][]cell, rows)
	for i := range g {
		g[i] = s.makeRow(cols)
	}
	return g
}

// Resize updates the terminal dimensions, preserving existing content.
func (s *Screen) Resize(cols, rows int) {
	if cols <= 0 || rows <= 0 || (cols == s.Cols && rows == s.Rows) {
		return
	}
	resizeGrid := func(old [][]cell) [][]cell {
		ng := s.makeGrid(cols, rows)
		for r := 0; r < len(old) && r < rows; r++ {
			for c := 0; c < len(old[r]) && c < cols; c++ {
				ng[r][c] = old[r][c]
			}
		}
		return ng
	}
	onAlt := len(s.altGrid) > 0 && &s.grid[0] == &s.altGrid[0]
	s.mainGrid = resizeGrid(s.mainGrid)
	if s.altGrid != nil {
		s.altGrid = resizeGrid(s.altGrid)
	}
	if onAlt {
		s.grid = s.altGrid
	} else {
		s.grid = s.mainGrid
	}
	s.Cols = cols
	s.Rows = rows
	if s.cx >= cols {
		s.cx = cols - 1
	}
	if s.cy >= rows {
		s.cy = rows - 1
	}
	s.scrollTop = 0
	s.scrollBot = rows - 1
	s.wrapPend = false
}

// Feed processes raw PTY output bytes into the terminal grid.
func (s *Screen) Feed(data []byte) {
	s.utf8Buf = append(s.utf8Buf, data...)
	for len(s.utf8Buf) > 0 {
		if !utf8.FullRune(s.utf8Buf) && len(s.utf8Buf) < 4 {
			break
		}
		r, size := utf8.DecodeRune(s.utf8Buf)
		s.utf8Buf = s.utf8Buf[size:]
		s.feedRune(r)
	}
}

func (s *Screen) feedRune(r rune) {
	switch s.state {
	case 3:
		if r == 7 {
			s.state = 0
		} else if r == 27 {
			s.state = 4
		}
		return
	case 4:
		if r == '\\' {
			s.state = 0
		} else {
			s.state = 3
		}
		return
	case 5:
		if s.escPrefix == '(' {
			s.charsetG0 = r
		} else if s.escPrefix == ')' {
			s.charsetG1 = r
		}
		s.state = 0
		return
	case 1:
		switch r {
		case '[':
			s.state = 2
			s.csiBuf.Reset()
		case ']', 'P', '_', '^', 'X':
			s.state = 3
		case '(', ')', '*', '+':
			s.escPrefix = r
			s.state = 5
		case 'M':
			s.wrapPend = false
			if s.cy == s.scrollTop {
				s.scrollDown(1, s.scrollTop, s.scrollBot)
			} else if s.cy > 0 {
				s.cy--
			}
			s.state = 0
		case '7':
			s.saved.cx, s.saved.cy = s.cx, s.cy
			s.state = 0
		case '8':
			s.wrapPend = false
			s.cx = clamp(s.saved.cx, 0, s.Cols-1)
			s.cy = clamp(s.saved.cy, 0, s.Rows-1)
			s.state = 0
		case 'c':
			s.reset()
		default:
			s.state = 0
		}
		return
	case 2:
		if r >= 0x40 && r <= 0x7e {
			s.handleCSI(s.csiBuf.String(), r)
			s.state = 0
		} else {
			s.csiBuf.WriteRune(r)
		}
		return
	}

	switch r {
	case 27:
		s.state = 1
	case 14:
		s.useG1 = true
	case 15:
		s.useG1 = false
	case 13:
		s.cx = 0
		s.wrapPend = false
	case 10, 11, 12:
		s.newline()
	case 8:
		s.wrapPend = false
		if s.cx > 0 {
			s.cx--
		}
	case 9:
		s.wrapPend = false
		s.cx = min((s.cx/8+1)*8, s.Cols-1)
	default:
		if r < 32 {
			return
		}
		cs := s.charsetG0
		if s.useG1 {
			cs = s.charsetG1
		}
		if cs == '0' {
			if mapped, ok := decSpecial[r]; ok {
				r = mapped
			}
		}
		s.putRune(r)
	}
}

func (s *Screen) reset() {
	s.state = 0
	s.useG1 = false
	s.charsetG0 = 'B'
	s.charsetG1 = 'B'
	s.wrapPend = false
	s.scrollTop = 0
	s.scrollBot = s.Rows - 1
	s.cx, s.cy = 0, 0
	s.curAttr = attr{}
	s.mainGrid = s.makeGrid(s.Cols, s.Rows)
	s.altGrid = nil
	s.grid = s.mainGrid
}

func (s *Screen) newline() {
	s.wrapPend = false
	if s.cy == s.scrollBot {
		s.scrollUp(1, s.scrollTop, s.scrollBot)
	} else if s.cy+1 < s.Rows {
		s.cy++
	}
}

func (s *Screen) putRune(r rune) {
	if s.wrapPend {
		s.cx = 0
		s.newline()
	}
	s.grid[s.cy][s.cx] = cell{ch: r, a: s.curAttr}
	if s.cx+1 >= s.Cols {
		s.wrapPend = true
	} else {
		s.cx++
	}
}

func (s *Screen) scrollUp(n, top, bot int) {
	if top < 0 {
		top = 0
	}
	if bot >= s.Rows {
		bot = s.Rows - 1
	}
	if top > bot {
		return
	}
	for k := 0; k < n; k++ {
		copy(s.grid[top:bot], s.grid[top+1:bot+1])
		s.grid[bot] = s.makeRow(s.Cols)
	}
}

func (s *Screen) scrollDown(n, top, bot int) {
	if top < 0 {
		top = 0
	}
	if bot >= s.Rows {
		bot = s.Rows - 1
	}
	if top > bot {
		return
	}
	for k := 0; k < n; k++ {
		copy(s.grid[top+1:bot+1], s.grid[top:bot])
		s.grid[top] = s.makeRow(s.Cols)
	}
}

func (s *Screen) handleCSI(raw string, cmd rune) {
	if strings.HasPrefix(raw, ">") || strings.HasPrefix(raw, "<") || strings.HasPrefix(raw, "=") {
		return
	}
	priv := strings.HasPrefix(raw, "?")
	clean := raw
	if priv {
		clean = raw[1:]
	}
	var params []int
	if clean != "" {
		parts := strings.Split(clean, ";")
		params = make([]int, len(parts))
		for i, p := range parts {
			params[i], _ = strconv.Atoi(p)
		}
	}
	p0, p1 := 0, 0
	if len(params) > 0 {
		p0 = params[0]
	}
	if len(params) > 1 {
		p1 = params[1]
	}

	if priv {
		switch {
		case cmd == 'h' && (p0 == 1049 || p0 == 1047 || p0 == 47):
			if p0 == 1049 {
				s.savedAlt.cx, s.savedAlt.cy = s.cx, s.cy
			}
			s.altGrid = s.makeGrid(s.Cols, s.Rows)
			s.grid = s.altGrid
			s.scrollTop = 0
			s.scrollBot = s.Rows - 1
			s.wrapPend = false
		case cmd == 'l' && (p0 == 1049 || p0 == 1047 || p0 == 47):
			s.grid = s.mainGrid
			if p0 == 1049 {
				s.cx = clamp(s.savedAlt.cx, 0, s.Cols-1)
				s.cy = clamp(s.savedAlt.cy, 0, s.Rows-1)
			}
			s.scrollTop = 0
			s.scrollBot = s.Rows - 1
			s.wrapPend = false
		case cmd == 'h' && p0 == 25:
			s.showCursor = true
		case cmd == 'l' && p0 == 25:
			s.showCursor = false
		}
		return
	}

	switch cmd {
	case 'A':
		s.wrapPend = false
		s.cy = max(0, s.cy-max(1, p0))
	case 'B':
		s.wrapPend = false
		s.cy = min(s.Rows-1, s.cy+max(1, p0))
	case 'C':
		s.wrapPend = false
		s.cx = min(s.Cols-1, s.cx+max(1, p0))
	case 'D':
		s.wrapPend = false
		s.cx = max(0, s.cx-max(1, p0))
	case 'E':
		s.wrapPend = false
		s.cy = min(s.Rows-1, s.cy+max(1, p0))
		s.cx = 0
	case 'F':
		s.wrapPend = false
		s.cy = max(0, s.cy-max(1, p0))
		s.cx = 0
	case 'G':
		s.wrapPend = false
		s.cx = clamp(max(1, p0)-1, 0, s.Cols-1)
	case 'd':
		s.wrapPend = false
		s.cy = clamp(max(1, p0)-1, 0, s.Rows-1)
	case 'H', 'f':
		s.wrapPend = false
		s.cy = clamp(max(1, p0)-1, 0, s.Rows-1)
		s.cx = clamp(max(1, p1)-1, 0, s.Cols-1)
	case 'J':
		switch p0 {
		case 0:
			for c := s.cx; c < s.Cols; c++ {
				s.grid[s.cy][c] = s.blankCell()
			}
			for r := s.cy + 1; r < s.Rows; r++ {
				s.grid[r] = s.makeRow(s.Cols)
			}
		case 1:
			for r := 0; r < s.cy; r++ {
				s.grid[r] = s.makeRow(s.Cols)
			}
			for c := 0; c <= s.cx; c++ {
				s.grid[s.cy][c] = s.blankCell()
			}
		case 2, 3:
			for r := 0; r < s.Rows; r++ {
				s.grid[r] = s.makeRow(s.Cols)
			}
		}
	case 'K':
		switch p0 {
		case 0:
			for c := s.cx; c < s.Cols; c++ {
				s.grid[s.cy][c] = s.blankCell()
			}
		case 1:
			for c := 0; c <= s.cx; c++ {
				s.grid[s.cy][c] = s.blankCell()
			}
		case 2:
			s.grid[s.cy] = s.makeRow(s.Cols)
		}
	case 'X':
		n := min(max(1, p0), s.Cols-s.cx)
		for i := 0; i < n; i++ {
			s.grid[s.cy][s.cx+i] = s.blankCell()
		}
	case '@':
		n := min(max(1, p0), s.Cols-s.cx)
		row := s.grid[s.cy]
		copy(row[s.cx+n:], row[s.cx:s.Cols-n])
		for i := 0; i < n; i++ {
			row[s.cx+i] = s.blankCell()
		}
	case 'P':
		n := min(max(1, p0), s.Cols-s.cx)
		row := s.grid[s.cy]
		copy(row[s.cx:], row[s.cx+n:])
		for i := s.Cols - n; i < s.Cols; i++ {
			row[i] = s.blankCell()
		}
	case 'L':
		if s.cy >= s.scrollTop && s.cy <= s.scrollBot {
			s.scrollDown(max(1, p0), s.cy, s.scrollBot)
		}
	case 'M':
		if s.cy >= s.scrollTop && s.cy <= s.scrollBot {
			s.scrollUp(max(1, p0), s.cy, s.scrollBot)
		}
	case 'r':
		top := max(1, p0) - 1
		bot := p1 - 1
		if p1 == 0 {
			bot = s.Rows - 1
		}
		if top >= 0 && bot < s.Rows && top < bot {
			s.scrollTop = top
			s.scrollBot = bot
		} else {
			s.scrollTop = 0
			s.scrollBot = s.Rows - 1
		}
		s.cx, s.cy = 0, 0
		s.wrapPend = false
	case 'S':
		s.scrollUp(max(1, p0), s.scrollTop, s.scrollBot)
	case 'T':
		s.scrollDown(max(1, p0), s.scrollTop, s.scrollBot)
	case 's':
		s.saved.cx, s.saved.cy = s.cx, s.cy
	case 'u':
		s.wrapPend = false
		s.cx = clamp(s.saved.cx, 0, s.Cols-1)
		s.cy = clamp(s.saved.cy, 0, s.Rows-1)
	case 'm':
		if len(params) == 0 {
			params = []int{0}
		}
		s.handleSGR(params)
	}
}

func (s *Screen) handleSGR(params []int) {
	for i := 0; i < len(params); i++ {
		p := params[i]
		switch {
		case p == 0:
			s.curAttr = attr{}
		case p == 1:
			s.curAttr.bold = true
		case p == 7:
			s.curAttr.inv = true
		case p == 22:
			s.curAttr.bold = false
		case p == 27:
			s.curAttr.inv = false
		case p >= 30 && p <= 37:
			s.curAttr.fg = ansi16[p-30]
			s.curAttr.hasFG = true
		case p == 39:
			s.curAttr.hasFG = false
		case p >= 40 && p <= 47:
			s.curAttr.bg = ansi16[p-40]
			s.curAttr.hasBG = true
		case p == 49:
			s.curAttr.hasBG = false
		case p >= 90 && p <= 97:
			s.curAttr.fg = ansi16[p-90+8]
			s.curAttr.hasFG = true
		case p >= 100 && p <= 107:
			s.curAttr.bg = ansi16[p-100+8]
			s.curAttr.hasBG = true
		case p == 38 || p == 48:
			isFG := p == 38
			if i+1 >= len(params) {
				continue
			}
			switch params[i+1] {
			case 5:
				if i+2 < len(params) {
					col := color256(params[i+2])
					if isFG {
						s.curAttr.fg, s.curAttr.hasFG = col, true
					} else {
						s.curAttr.bg, s.curAttr.hasBG = col, true
					}
					i += 2
				}
			case 2:
				if i+4 < len(params) {
					col := color.RGBA{uint8(params[i+2]), uint8(params[i+3]), uint8(params[i+4]), 0xff}
					if isFG {
						s.curAttr.fg, s.curAttr.hasFG = col, true
					} else {
						s.curAttr.bg, s.curAttr.hasBG = col, true
					}
					i += 4
				}
			}
		}
	}
}

func color256(n int) color.RGBA {
	if n < 0 {
		n = 0
	}
	if n < 16 {
		return ansi16[n]
	}
	if n >= 232 {
		v := uint8(8 + (n-232)*10)
		return color.RGBA{v, v, v, 0xff}
	}
	idx := n - 16
	levels := [6]uint8{0, 95, 135, 175, 215, 255}
	return color.RGBA{levels[idx/36], levels[(idx/6)%6], levels[idx%6], 0xff}
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
