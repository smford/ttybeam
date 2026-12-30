package raster

import (
	"image"
	"image/color"
	"image/draw"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

var (
	monoOnce sync.Once
	monoFont *opentype.Font
	monoErr  error
)

func getFont() (*opentype.Font, error) {
	monoOnce.Do(func() {
		monoFont, monoErr = opentype.Parse(gomono.TTF)
	})
	return monoFont, monoErr
}

// Box-drawing weights: [left, right, up, down] (0=none, 1=light, 2=heavy, 3=double).
var boxTable = map[rune][4]uint8{
	0x2500: {1, 1, 0, 0}, 0x2501: {2, 2, 0, 0}, 0x2502: {0, 0, 1, 1}, 0x2503: {0, 0, 2, 2},
	0x250C: {0, 1, 0, 1}, 0x250F: {0, 2, 0, 2}, 0x2510: {1, 0, 0, 1}, 0x2513: {2, 0, 0, 2},
	0x2514: {0, 1, 1, 0}, 0x2517: {0, 2, 2, 0}, 0x2518: {1, 0, 1, 0}, 0x251B: {2, 0, 2, 0},
	0x251C: {0, 1, 1, 1}, 0x2523: {0, 2, 2, 2}, 0x2524: {1, 0, 1, 1}, 0x252B: {2, 0, 2, 2},
	0x252C: {1, 1, 0, 1}, 0x2533: {2, 2, 0, 2}, 0x2534: {1, 1, 1, 0}, 0x253B: {2, 2, 2, 0},
	0x253C: {1, 1, 1, 1}, 0x254B: {2, 2, 2, 2},
	0x2550: {3, 3, 0, 0}, 0x2551: {0, 0, 3, 3},
	0x2554: {0, 3, 0, 3}, 0x2557: {3, 0, 0, 3}, 0x255A: {0, 3, 3, 0}, 0x255D: {3, 0, 3, 0},
	0x2560: {0, 3, 3, 3}, 0x2563: {3, 0, 3, 3}, 0x2566: {3, 3, 0, 3}, 0x2569: {3, 3, 3, 0},
	0x256C: {3, 3, 3, 3},
	0x256D: {0, 1, 0, 1}, 0x256E: {1, 0, 0, 1}, 0x256F: {1, 0, 1, 0}, 0x2570: {0, 1, 1, 0},
	0x2574: {1, 0, 0, 0}, 0x2575: {0, 0, 1, 0}, 0x2576: {0, 1, 0, 0}, 0x2577: {0, 0, 0, 1},
	0x2578: {2, 0, 0, 0}, 0x2579: {0, 0, 2, 0}, 0x257A: {0, 2, 0, 0}, 0x257B: {0, 0, 0, 2},
}

// RenderRGBA rasterizes the Screen into an RGBA image of size width x height.
func (s *Screen) RenderRGBA(width, height int) *image.RGBA {
	if width <= 0 {
		width = 1920
	}
	if height <= 0 {
		height = 1080
	}
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	bgDefault := ansi16[0]
	fgDefault := ansi16[15]
	draw.Draw(img, img.Bounds(), &image.Uniform{bgDefault}, image.Point{}, draw.Src)

	f, err := getFont()
	if err != nil {
		return img
	}

	usableW := width - 16
	usableH := height - 16
	fontSize := 16.0
	for sz := 56.0; sz >= 8.0; sz -= 1.0 {
		cw := int(sz * 0.605)
		lh := int(sz * 1.25)
		if cw*s.Cols <= usableW && lh*s.Rows <= usableH {
			fontSize = sz
			break
		}
	}

	face, err := opentype.NewFace(f, &opentype.FaceOptions{
		Size:    fontSize,
		DPI:     72,
		Hinting: font.HintingFull,
	})
	if err != nil {
		return img
	}
	defer func() { _ = face.Close() }()

	adv, ok := face.GlyphAdvance('0')
	cellW := int(fontSize * 0.6)
	if ok {
		cellW = adv.Ceil()
	}
	metrics := face.Metrics()
	ascent := metrics.Ascent.Ceil()
	cellH := ascent + metrics.Descent.Ceil() + 2
	if cellH < int(fontSize*1.15) {
		cellH = int(fontSize * 1.25)
	}

	offX := max(0, (width-cellW*s.Cols)/2)
	offY := max(0, (height-cellH*s.Rows)/2)

	drawer := font.Drawer{
		Dst:  img,
		Face: face,
	}

	for r := 0; r < s.Rows; r++ {
		y := offY + r*cellH
		for c := 0; c < s.Cols; c++ {
			x := offX + c*cellW
			cl := s.grid[r][c]
			isCur := s.showCursor && r == s.cy && c == s.cx

			fg := fgDefault
			if cl.a.hasFG {
				fg = cl.a.fg
			}
			bg := bgDefault
			if cl.a.hasBG {
				bg = cl.a.bg
			}
			if cl.a.inv != isCur {
				fg, bg = bg, fg
			}

			if bg != bgDefault {
				draw.Draw(img, image.Rect(x, y, x+cellW, y+cellH), &image.Uniform{bg}, image.Point{}, draw.Src)
			}
			if cl.ch == ' ' || cl.ch == 0 {
				continue
			}
			if drawSpecialGlyph(img, x, y, cellW, cellH, cl.ch, fg, bg) {
				continue
			}

			drawer.Src = &image.Uniform{fg}
			drawer.Dot = fixed.P(x, y+ascent)
			drawer.DrawString(string(cl.ch))
		}
	}

	return img
}

func drawSpecialGlyph(img *image.RGBA, x, y, w, h int, ch rune, fg, bg color.RGBA) bool {
	// Powerline triangles & semicircles
	switch ch {
	case '\uE0B0': // right solid triangle
		for py := 0; py < h; py++ {
			dist := min(py, h-1-py)
			maxX := (dist * 2 * w) / max(1, h)
			for px := 0; px <= maxX && px < w; px++ {
				img.SetRGBA(x+px, y+py, fg)
			}
		}
		return true
	case '\uE0B1': // right thin chevron
		t := max(1, w/6)
		for py := 0; py < h; py++ {
			dist := min(py, h-1-py)
			cx := (dist * 2 * w) / max(1, h)
			for px := max(0, cx-t); px <= cx && px < w; px++ {
				img.SetRGBA(x+px, y+py, fg)
			}
		}
		return true
	case '\uE0B2': // left solid triangle
		for py := 0; py < h; py++ {
			dist := min(py, h-1-py)
			span := (dist * 2 * w) / max(1, h)
			for px := max(0, w-1-span); px < w; px++ {
				img.SetRGBA(x+px, y+py, fg)
			}
		}
		return true
	case '\uE0B3': // left thin chevron
		t := max(1, w/6)
		for py := 0; py < h; py++ {
			dist := min(py, h-1-py)
			cx := w - 1 - (dist*2*w)/max(1, h)
			for px := max(0, cx); px <= cx+t && px < w; px++ {
				img.SetRGBA(x+px, y+py, fg)
			}
		}
		return true
	case '\uE0B4': // right semicircle
		cy := float64(h) / 2.0
		for py := 0; py < h; py++ {
			dy := (float64(py) + 0.5 - cy) / cy
			if dy*dy <= 1.0 {
				maxX := int(float64(w) * sqrtApprox(1.0-dy*dy))
				for px := 0; px < maxX && px < w; px++ {
					img.SetRGBA(x+px, y+py, fg)
				}
			}
		}
		return true
	case '\uE0B6': // left semicircle
		cy := float64(h) / 2.0
		for py := 0; py < h; py++ {
			dy := (float64(py) + 0.5 - cy) / cy
			if dy*dy <= 1.0 {
				span := int(float64(w) * sqrtApprox(1.0-dy*dy))
				for px := max(0, w-span); px < w; px++ {
					img.SetRGBA(x+px, y+py, fg)
				}
			}
		}
		return true
	case '\uE0A0': // git branch
		lw := max(1, w/8)
		fillRect(img, x+w/4, y+h/5, x+w/4+lw, y+4*h/5, fg)
		fillRect(img, x+w/4, y+h/2, x+3*w/4, y+h/2+lw, fg)
		fillRect(img, x+3*w/4-lw, y+h/3, x+3*w/4, y+h/2+lw, fg)
		return true
	}

	// Block elements
	if ch >= 0x2580 && ch <= 0x259F {
		switch {
		case ch == 0x2580:
			fillRect(img, x, y, x+w, y+h/2, fg)
		case ch >= 0x2581 && ch <= 0x2588:
			bh := (int(ch-0x2580) * h) / 8
			fillRect(img, x, y+h-bh, x+w, y+h, fg)
		case ch >= 0x2589 && ch <= 0x258F:
			bw := (int(0x2590-ch) * w) / 8
			fillRect(img, x, y, x+bw, y+h, fg)
		case ch == 0x2590:
			fillRect(img, x+w/2, y, x+w, y+h, fg)
		case ch == 0x2591 || ch == 0x2592 || ch == 0x2593:
			alpha := uint8(64 * int(ch-0x2590))
			c := blend(bg, fg, alpha)
			fillRect(img, x, y, x+w, y+h, c)
		case ch == 0x2594:
			fillRect(img, x, y, x+w, y+max(1, h/8), fg)
		case ch == 0x2595:
			fillRect(img, x+w-max(1, w/8), y, x+w, y+h, fg)
		}
		return true
	}

	// Box drawing
	if segs, ok := boxTable[ch]; ok {
		l, r, u, d := segs[0], segs[1], segs[2], segs[3]
		mx, my := x+w/2, y+h/2
		lt := max(1, h/14)
		vt := max(1, w/8)
		drawH := func(x0, x1 int, weight uint8) {
			switch weight {
			case 1:
				fillRect(img, x0, my-lt/2, x1, my+lt/2+1, fg)
			case 2:
				fillRect(img, x0, my-lt, x1, my+lt+1, fg)
			case 3:
				gap := max(2, h/8)
				fillRect(img, x0, my-gap, x1, my-gap+lt, fg)
				fillRect(img, x0, my+gap-lt, x1, my+gap, fg)
			}
		}
		drawV := func(y0, y1 int, weight uint8) {
			switch weight {
			case 1:
				fillRect(img, mx-vt/2, y0, mx+vt/2+1, y1, fg)
			case 2:
				fillRect(img, mx-vt, y0, mx+vt+1, y1, fg)
			case 3:
				gap := max(2, w/6)
				fillRect(img, mx-gap, y0, mx-gap+vt, y1, fg)
				fillRect(img, mx+gap-vt, y0, mx+gap, y1, fg)
			}
		}
		drawH(x, mx+1, l)
		drawH(mx, x+w, r)
		drawV(y, my+1, u)
		drawV(my, y+h, d)
		return true
	}

	// Common prompt & UI symbols
	switch ch {
	case '❯', '›', '▶', '➜':
		t := max(1, w/7)
		for py := h / 4; py <= 3*h/4; py++ {
			dist := abs(py - h/2)
			px := x + 3*w/4 - (dist*w)/(h/2)
			fillRect(img, px-t, y+py, px+1, y+py+1, fg)
		}
		return true
	case '✓', '✔':
		t := max(1, w/7)
		for i := 0; i <= w/2; i++ {
			px := x + w/5 + i
			py := y + 2*h/3 - i/2
			if i < w/5 {
				py = y + h/2 + i
			}
			fillRect(img, px, py, px+t, py+t, fg)
		}
		return true
	case '✗', '✘':
		t := max(1, w/7)
		for i := 0; i < 3*w/5; i++ {
			px := x + w/5 + i
			py1 := y + h/4 + (i*h)/(2*w)
			py2 := y + 3*h/4 - (i*h)/(2*w)
			fillRect(img, px, py1, px+t, py1+t, fg)
			fillRect(img, px, py2, px+t, py2+t, fg)
		}
		return true
	case '●', '•', '·':
		rad := max(1, w/5)
		if ch == '·' {
			rad = max(1, w/9)
		}
		cx, cy := x+w/2, y+h/2
		for dy := -rad; dy <= rad; dy++ {
			for dx := -rad; dx <= rad; dx++ {
				if dx*dx+dy*dy <= rad*rad {
					img.SetRGBA(cx+dx, cy+dy, fg)
				}
			}
		}
		return true
	case '→':
		fillRect(img, x+w/6, y+h/2, x+5*w/6, y+h/2+max(1, h/14), fg)
		fillRect(img, x+2*w/3, y+h/2-h/8, x+5*w/6, y+h/2+h/8, fg)
		return true
	case '←':
		fillRect(img, x+w/6, y+h/2, x+5*w/6, y+h/2+max(1, h/14), fg)
		fillRect(img, x+w/6, y+h/2-h/8, x+w/3, y+h/2+h/8, fg)
		return true
	case '↑':
		fillRect(img, x+w/2, y+h/5, x+w/2+max(1, w/8), y+4*h/5, fg)
		fillRect(img, x+w/3, y+h/5, x+2*w/3, y+h/3, fg)
		return true
	case '↓':
		fillRect(img, x+w/2, y+h/5, x+w/2+max(1, w/8), y+4*h/5, fg)
		fillRect(img, x+w/3, y+2*h/3, x+2*w/3, y+4*h/5, fg)
		return true
	}

	return false
}

func fillRect(img *image.RGBA, x0, y0, x1, y1 int, c color.RGBA) {
	draw.Draw(img, image.Rect(x0, y0, x1, y1), &image.Uniform{c}, image.Point{}, draw.Src)
}

func blend(bg, fg color.RGBA, alpha uint8) color.RGBA {
	a := uint16(alpha)
	inv := 255 - a
	return color.RGBA{
		R: uint8((uint16(fg.R)*a + uint16(bg.R)*inv) / 255),
		G: uint8((uint16(fg.G)*a + uint16(bg.G)*inv) / 255),
		B: uint8((uint16(fg.B)*a + uint16(bg.B)*inv) / 255),
		A: 0xff,
	}
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func sqrtApprox(v float64) float64 {
	if v <= 0 {
		return 0
	}
	x := v
	for i := 0; i < 6; i++ {
		x = 0.5 * (x + v/x)
	}
	return x
}
