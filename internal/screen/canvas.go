// Package screen draws the picture of `mima setup` (MIM-107): a computer on a desk, the team's computers on each side,
// as a real image (Sixel) or with block elements. A port of docs/design/onboarding/mimamori-terminal.mjs.
package screen

import "math"

// rgb is a colour, each part from 0 to 255.
type rgb [3]float64

func hex(v int) rgb { return rgb{float64(v >> 16), float64((v >> 8) & 255), float64(v & 255)} }

func mix(a, b rgb, t float64) rgb {
	return rgb{a[0] + (b[0]-a[0])*t, a[1] + (b[1]-a[1])*t, a[2] + (b[2]-a[2])*t}
}

func clamp(x float64) float64 { return math.Min(1, math.Max(0, x)) }

// soft eases out.
func soft(x float64) float64 { return 1 - math.Pow(1-clamp(x), 3) }

// round rounds halves up, as the reference does.
func round(x float64) float64 { return math.Floor(x + 0.5) }

// canvas is a small picture. Shapes are given in units; a pixel is 1/sx by 1/sy of a unit.
type canvas struct {
	w, h   int
	sx, sy float64
	px     []float32
	// solid: drawn with blocks, so edges are one whole unit.
	solid bool
}

func newCanvas(w, h int, sx, sy float64) *canvas {
	return &canvas{w: w, h: h, sx: sx, sy: sy, px: make([]float32, w*h*3)}
}

// crop copies a part of it, in pixels.
func (c *canvas) crop(x, y, w, h int) *canvas {
	out := newCanvas(w, h, c.sx, c.sy)
	for j := range h {
		from := ((y+j)*c.w + x) * 3
		copy(out.px[j*w*3:(j+1)*w*3], c.px[from:from+w*3])
	}
	return out
}

func (c *canvas) at(i int) rgb {
	return rgb{float64(c.px[i*3]), float64(c.px[i*3+1]), float64(c.px[i*3+2])}
}

func (c *canvas) put(i int, col rgb, a float64) {
	for k := range 3 {
		c.px[i*3+k] += float32((col[k] - float64(c.px[i*3+k])) * a)
	}
}

func (c *canvas) fill(col rgb) {
	for i := range c.w * c.h {
		c.put(i, col, 1)
	}
}

// shape paints what dist says is inside (negative, in units), with soft edges.
func (c *canvas) shape(x0, y0, x1, y1 float64, col rgb, alpha float64, dist func(x, y float64) float64) {
	if alpha <= 0 {
		return
	}
	s := math.Max(c.sx, c.sy)
	for y := max(0, int(math.Floor(y0*c.sy))-1); y < min(c.h, int(math.Floor(y1*c.sy))+2); y++ {
		for x := max(0, int(math.Floor(x0*c.sx))-1); x < min(c.w, int(math.Floor(x1*c.sx))+2); x++ {
			a := clamp(0.5 - dist((float64(x)+0.5)/c.sx, (float64(y)+0.5)/c.sy)*s)
			if a > 0 {
				c.put(y*c.w+x, col, a*alpha)
			}
		}
	}
}

// box is a rectangle with corners of radius r.
func (c *canvas) box(x, y, w, h, r float64, col rgb, alpha float64) {
	c.shape(x, y, x+w, y+h, col, alpha, func(px, py float64) float64 {
		dx := math.Abs(px-x-w/2) - w/2 + r
		dy := math.Abs(py-y-h/2) - h/2 + r
		return math.Hypot(math.Max(dx, 0), math.Max(dy, 0)) + math.Min(math.Max(dx, dy), 0) - r
	})
}

type point struct{ x, y float64 }

// stroke draws the first part of a line, with round ends.
func (c *canvas) stroke(line []point, part, ox, oy, scale, width float64, col rgb, alpha float64) {
	if part <= 0 {
		return
	}
	total := 0.0
	for i := 1; i < len(line); i++ {
		total += math.Hypot(line[i].x-line[i-1].x, line[i].y-line[i-1].y)
	}
	left := part * total
	var pts []point
	for i, p := range line {
		last := false
		if i > 0 {
			q := line[i-1]
			d := math.Hypot(p.x-q.x, p.y-q.y)
			if d > left {
				p = point{q.x + (p.x-q.x)*left/d, q.y + (p.y-q.y)*left/d}
				last = true
			}
			left -= d
		}
		pts = append(pts, point{ox + p.x*scale, oy + p.y*scale})
		if last {
			break
		}
	}
	r := width * scale / 2
	lo, hi := pts[0], pts[0]
	for _, p := range pts {
		lo = point{math.Min(lo.x, p.x), math.Min(lo.y, p.y)}
		hi = point{math.Max(hi.x, p.x), math.Max(hi.y, p.y)}
	}
	c.shape(lo.x-r, lo.y-r, hi.x+r, hi.y+r, col, alpha, func(x, y float64) float64 {
		best := 1e18
		for i := 1; i < len(pts); i++ {
			a := pts[i-1]
			dx, dy := pts[i].x-a.x, pts[i].y-a.y
			l := dx*dx + dy*dy
			t := 0.0
			if l > 0 {
				t = clamp(((x-a.x)*dx + (y-a.y)*dy) / l)
			}
			ex, ey := x-a.x-dx*t, y-a.y-dy*t
			best = math.Min(best, ex*ex+ey*ey)
		}
		return math.Sqrt(best) - r
	})
}

// curve turns a start and cubic Béziers into short segments.
func curve(x, y float64, p ...float64) []point {
	out := []point{{x, y}}
	for i := 0; i+5 < len(p); i += 6 {
		a := out[len(out)-1]
		for k := 1; k <= 14; k++ {
			t := float64(k) / 14
			u := 1 - t
			f0, f1, f2, f3 := u*u*u, 3*u*u*t, 3*u*t*t, t*t*t
			out = append(out, point{
				f0*a.x + f1*p[i] + f2*p[i+2] + f3*p[i+4],
				f0*a.y + f1*p[i+1] + f2*p[i+3] + f3*p[i+5],
			})
		}
	}
	return out
}
