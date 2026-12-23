package ui

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"sync"

	"github.com/dk253/pipewrench/internal/tunnel"
)

// Icons are drawn in code (supersampled for anti-aliasing) so there are no
// binary assets to keep in sync. Status glyphs differ by SHAPE, not only
// colour, for colour-blind users.

type canvas struct {
	w, h int
	ss   int
	rgba []color.NRGBA
}

func newCanvas(w, h int) *canvas {
	const ss = 4
	return &canvas{w: w, h: h, ss: ss, rgba: make([]color.NRGBA, w*h*ss*ss)}
}

func (c *canvas) set(x, y int, col color.NRGBA) {
	W := c.w * c.ss
	if x < 0 || y < 0 || x >= W || y >= c.h*c.ss {
		return
	}
	c.rgba[y*W+x] = col
}

// fill paints every supersampled pixel where inside(x,y) is true, with x,y in
// output pixel units.
func (c *canvas) fill(col color.NRGBA, inside func(x, y float64) bool) {
	W, H := c.w*c.ss, c.h*c.ss
	for y := 0; y < H; y++ {
		for x := 0; x < W; x++ {
			fx := (float64(x) + 0.5) / float64(c.ss)
			fy := (float64(y) + 0.5) / float64(c.ss)
			if inside(fx, fy) {
				c.set(x, y, col)
			}
		}
	}
}

func (c *canvas) png() []byte {
	img := image.NewNRGBA(image.Rect(0, 0, c.w, c.h))
	W := c.w * c.ss
	for y := 0; y < c.h; y++ {
		for x := 0; x < c.w; x++ {
			var r, g, b, a float64
			for sy := 0; sy < c.ss; sy++ {
				for sx := 0; sx < c.ss; sx++ {
					p := c.rgba[(y*c.ss+sy)*W+x*c.ss+sx]
					pa := float64(p.A) / 255
					r += float64(p.R) * pa
					g += float64(p.G) * pa
					b += float64(p.B) * pa
					a += pa
				}
			}
			n := float64(c.ss * c.ss)
			if a > 0 {
				img.SetNRGBA(x, y, color.NRGBA{uint8(r / a), uint8(g / a), uint8(b / a), uint8(a / n * 255)})
			}
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func circle(cx, cy, r float64) func(x, y float64) bool {
	return func(x, y float64) bool { return (x-cx)*(x-cx)+(y-cy)*(y-cy) <= r*r }
}

func ring(cx, cy, r, w float64) func(x, y float64) bool {
	return func(x, y float64) bool {
		d := math.Hypot(x-cx, y-cy)
		return d <= r && d >= r-w
	}
}

func rect(x0, y0, x1, y1 float64) func(x, y float64) bool {
	return func(x, y float64) bool { return x >= x0 && x <= x1 && y >= y0 && y <= y1 }
}

func roundRect(x0, y0, x1, y1, r float64) func(x, y float64) bool {
	return func(x, y float64) bool {
		if x < x0 || x > x1 || y < y0 || y > y1 {
			return false
		}
		cx := math.Min(math.Max(x, x0+r), x1-r)
		cy := math.Min(math.Max(y, y0+r), y1-r)
		return (x-cx)*(x-cx)+(y-cy)*(y-cy) <= r*r
	}
}

func line(x0, y0, x1, y1, w float64) func(x, y float64) bool {
	return func(x, y float64) bool {
		dx, dy := x1-x0, y1-y0
		l2 := dx*dx + dy*dy
		t := ((x-x0)*dx + (y-y0)*dy) / l2
		t = math.Max(0, math.Min(1, t))
		px, py := x0+t*dx, y0+t*dy
		return math.Hypot(x-px, y-py) <= w/2
	}
}

var (
	cGreen = color.NRGBA{0x2f, 0xa8, 0x4f, 0xff}
	cAmber = color.NRGBA{0xe8, 0xa1, 0x17, 0xff}
	cRed   = color.NRGBA{0xd9, 0x3b, 0x30, 0xff}
	cGrey  = color.NRGBA{0x8e, 0x8e, 0x93, 0xff}
	cBlue  = color.NRGBA{0x6e, 0x8f, 0xb8, 0xff}
	cWhite = color.NRGBA{0xff, 0xff, 0xff, 0xff}
	cBlack = color.NRGBA{0x00, 0x00, 0x00, 0xff}
)

var (
	glyphOnce  sync.Once
	glyphCache map[tunnel.State][]byte
)

// StateGlyph returns a 32x32 PNG (16pt @2x) for a state.
//
//	off ○  connecting ◌  connected ●  reconnecting/degraded ◐  needs you !  problem ✕
func StateGlyph(s tunnel.State) []byte {
	glyphOnce.Do(func() {
		glyphCache = map[tunnel.State][]byte{}
		const n = 32
		mk := func(draw func(c *canvas)) []byte {
			c := newCanvas(n, n)
			draw(c)
			return c.png()
		}
		glyphCache[tunnel.StateOff] = mk(func(c *canvas) { c.fill(cGrey, ring(16, 16, 9, 2.4)) })
		glyphCache[tunnel.StateConnecting] = mk(func(c *canvas) {
			c.fill(cBlue, ring(16, 16, 9, 2.4))
			c.fill(cBlue, circle(16, 16, 3))
		})
		glyphCache[tunnel.StateConnected] = mk(func(c *canvas) { c.fill(cGreen, circle(16, 16, 9)) })
		half := mk(func(c *canvas) {
			c.fill(cAmber, ring(16, 16, 9, 2.4))
			in := circle(16, 16, 9)
			c.fill(cAmber, func(x, y float64) bool { return x <= 16 && in(x, y) })
		})
		glyphCache[tunnel.StateReconnecting] = half
		glyphCache[tunnel.StateDegraded] = half
		glyphCache[tunnel.StateNeedsYou] = mk(func(c *canvas) {
			c.fill(cAmber, circle(16, 16, 10))
			c.fill(cWhite, roundRect(14.6, 9, 17.4, 18.5, 1.4))
			c.fill(cWhite, circle(16, 22.2, 1.7))
		})
		glyphCache[tunnel.StateProblem] = mk(func(c *canvas) {
			c.fill(cRed, circle(16, 16, 10))
			c.fill(cWhite, line(12, 12, 20, 20, 2.6))
			c.fill(cWhite, line(20, 12, 12, 20, 2.6))
		})
	})
	if b, ok := glyphCache[s]; ok {
		return b
	}
	return glyphCache[tunnel.StateOff]
}

// Tray icon states.
const (
	TrayIdle      = "idle"
	TrayHealthy   = "healthy"
	TrayAttention = "attention"
)

var (
	trayOnce  sync.Once
	trayCache map[string][2][]byte
)

// TrayIcon returns (template/dark-glyph, light-glyph) 44x44 PNGs for a tray
// state. On macOS the first is used as a template image. On Windows the
// first is for light taskbars and the second for dark ones.
//
// The glyph is a pipe: a tube with a flange at each end. Idle is outlined;
// healthy is solid; attention is solid with a badge dot.
func TrayIcon(state string) (dark, light []byte) {
	trayOnce.Do(func() {
		trayCache = map[string][2][]byte{}
		draw := func(col color.NRGBA, solid, badge bool) []byte {
			c := newCanvas(44, 44)
			// flanges
			left := roundRect(5, 12, 12, 32, 2)
			right := roundRect(32, 12, 39, 32, 2)
			tube := rect(11, 17, 33, 27)
			if solid {
				c.fill(col, left)
				c.fill(col, right)
				c.fill(col, tube)
			} else {
				stroke := 2.6
				c.fill(col, func(x, y float64) bool {
					return (left(x, y) && !roundRect(5+stroke, 12+stroke, 12-stroke, 32-stroke, 1)(x, y)) ||
						(right(x, y) && !roundRect(32+stroke, 12+stroke, 39-stroke, 32-stroke, 1)(x, y)) ||
						(tube(x, y) && !rect(11, 17+stroke, 33, 27-stroke)(x, y) && !left(x, y) && !right(x, y))
				})
			}
			if badge {
				// cut a gap around the badge, then the badge
				gap := circle(36, 9, 8.5)
				for i := range c.rgba {
					W := c.w * c.ss
					x := (float64(i%W) + 0.5) / float64(c.ss)
					y := (float64(i/W) + 0.5) / float64(c.ss)
					if gap(x, y) {
						c.rgba[i] = color.NRGBA{}
					}
				}
				c.fill(col, circle(36, 9, 6))
			}
			return c.png()
		}
		for _, st := range []string{TrayIdle, TrayHealthy, TrayAttention} {
			solid := st != TrayIdle
			badge := st == TrayAttention
			trayCache[st] = [2][]byte{draw(cBlack, solid, badge), draw(cWhite, solid, badge)}
		}
	})
	v := trayCache[state]
	return v[0], v[1]
}
