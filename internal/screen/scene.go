package screen

import "math"

// The mark, 48 units wide: the person's stroke and the agent's.
var (
	personStroke = curve(9.56, 6.9, 14, 6.9, 18.4, 6.9, 22.86, 6.9, 21.44, 18.3, 20.01, 30.65, 14.31, 36.16, 9.56, 39.67,
		4.53, 36.35, 4.91, 30.18, 5.48, 23.52, 11.46, 20.2, 18.59, 20.2, 27.14, 20.68, 36.63, 24, 43.09, 28.94)
	agentStroke = curve(37.11, 12.6, 37.11, 25.9, 33.31, 34.92, 25.43, 41.1)
)

const (
	markWidth = 6.6
	markGap   = 12.6
)

var (
	night = hex(0x141414)
	ink   = hex(0x171717)
	paper = hex(0xededeb)
	white = hex(0xffffff)
	red   = hex(0xff5a6e)
	dim   = hex(0xababa7)
)

type rect struct{ x, y, w, h int }

// plan is where things stand, in units: one unit is half a character, the "▀" of two colours.
type plan struct {
	w, h   int
	s      float64
	desk   int
	cx     int
	lid    rect
	screen rect
}

func (p plan) q(v float64) int { return max(1, int(round(v*p.s))) }

func layout(w, h int) plan {
	wide := 62.0
	if w < 58 {
		wide = 52
	}
	p := plan{w: w, h: h, s: math.Min(float64(h)/34, float64(w)/wide)}
	// on a whole character, so that no cell mixes the desk with what stands on it
	p.desk = (h - p.q(3)) / 2 * 2
	p.cx = (w + 1) / 2
	lw, lh := p.q(21)*2, p.q(26)
	p.lid = rect{p.cx - lw/2, p.desk - p.q(2) - lh, lw, lh}
	const rim = 1
	p.screen = rect{p.lid.x + rim + 1, p.lid.y + rim + 1, lw - 2*rim - 2, lh - 2*rim - 2}
	return p
}

func pick(on bool, yes, no int) rgb {
	if on {
		return hex(yes)
	}
	return hex(no)
}

// computer is a computer seen from the front, standing on the desk.
func computer(c *canvas, x, y, w, h, base int, s float64, on bool, wall rgb) {
	// drawn with blocks, the edge is one whole unit: half of one would look grey
	rim := 0.5
	if c.solid {
		rim = 1
	}
	fx, fy, fw, fh, fb := float64(x), float64(y), float64(w), float64(h), float64(base)
	foot := math.Max(1, round(fw*0.09))
	bottom := fy + fh
	c.box(fx, fy, fw, fh+1, 1.7*s, pick(on, 0xb9b9b3, 0x3b3b39), 1)
	c.box(fx+rim, fy+rim, fw-2*rim, fh+0.5-rim, 1.3*s, pick(on, 0x0b0b0b, 0x222221), 1)
	c.box(fx+2, fy+2, fw-4, fh-4, 0.5*s, wall, 1)
	c.box(fx-foot, bottom, fw+2*foot, fb, math.Min(1, fb/2), pick(on, 0x8d8d87, 0x323230), 1)
	c.box(fx-foot, bottom, fw+2*foot, fb/2, 0.3, pick(on, 0xe4e4df, 0x4a4a47), 1)
	notch := math.Max(2, round(fw*0.1)) * 2
	c.box(fx+fw/2-notch/2, bottom, notch, fb/4, 0.2, pick(on, 0x8d8d87, 0x323230), 1)
}

// leaf is pointed at both ends: two arcs that meet.
func leaf(c *canvas, x0, y0, x1, y1, fat float64, col rgb) {
	l := math.Hypot(x1-x0, y1-y0)
	r := l*l/(8*fat) + fat/2
	mx, my := (x0+x1)/2, (y0+y1)/2
	nx := -(y1 - y0) / l * (r - fat)
	ny := (x1 - x0) / l * (r - fat)
	c.shape(math.Min(x0, x1)-fat, math.Min(y0, y1)-fat, math.Max(x0, x1)+fat, math.Max(y0, y1)+fat, col, 1,
		func(x, y float64) float64 {
			return math.Max(math.Hypot(x-mx-nx, y-my-ny), math.Hypot(x-mx+nx, y-my+ny)) - r
		})
}

// room is everything that never moves: the desk, the plant, the mug and the team's computers.
func room(c *canvas, p plan, flanks [2]*rgb) {
	s := p.s
	desk, cx := float64(p.desk), float64(p.cx)
	q := func(v float64) float64 { return float64(p.q(v)) }
	c.fill(night)
	c.box(0, desk, float64(p.w), float64(p.h-p.desk), 0, hex(0x262624), 1)
	c.box(0, desk, float64(p.w), 1, 0, hex(0x474743), 1)

	px := cx - q(31)
	pot := q(5)
	top := desk - pot
	// in a narrow window the computer stands alone
	if px-q(6) >= 0 {
		for _, l := range []struct {
			dx, dy, fat float64
			col         int
		}{{-5.5, -7, 1.5, 0x4d7a66}, {5, -7.5, 1.5, 0x4d7a66}, {-2.6, -11.5, 1.6, 0x6fa38a}, {2.8, -10.5, 1.6, 0x8abfa4}} {
			leaf(c, px, top+0.5, px+l.dx*s, top+l.dy*s, l.fat*s, hex(l.col))
		}
		c.box(px-q(3), top, q(3)*2, pot, s, hex(0xb9b9b3), 1)
		c.box(px-q(3), top, q(3)*2, math.Max(1, 1.3*s), 0.3*s, hex(0xe4e4df), 1)

		mx := cx + q(28)
		mh := q(6)
		c.shape(mx+q(5), desk-mh, mx+q(5)+3.4*s, desk, hex(0xb9b9b3), 1, func(x, y float64) float64 {
			return math.Abs(math.Hypot(x-mx-q(5), y-desk+mh/2)-2*s) - 0.55*s
		})
		c.box(mx, desk-mh, q(6), mh, 1.1*s, hex(0xe4e4df), 1)
		c.box(mx, desk-mh, q(6), math.Max(1, 0.8*s), 0.3*s, hex(0xb9b9b3), 1)
	}
	for i, wall := range flanks {
		fw := p.q(9) * 2
		fh := p.q(13)
		side := -p.q(48)
		if i == 1 {
			side = p.q(48)
		}
		x := p.cx + side - fw/2
		// a computer cut by the edge of the window looks like a mistake
		if x < 2 || x+fw > p.w-2 {
			continue
		}
		y := p.desk - 1 - fh
		lit, colour := false, hex(0x1b1b1a)
		if wall != nil {
			lit, colour = true, *wall
		}
		computer(c, x, y, fw, fh, 1, s, lit, colour)
		if lit {
			for n, l := range []float64{7, 10, 5} {
				c.box(float64(x)+q(4), float64(y)+q(4)+float64(n)*q(2), q(l), 1, 0.4, ink, 0.75)
			}
		}
	}
	computer(c, p.lid.x, p.lid.y, p.lid.w, p.lid.h, p.q(2), s, true, night)
}

// light is the light of the person's colour after a yes: faint on the wall, and along the desk under the computer.
func light(c *canvas, p plan, look Look) {
	if !look.State.lit() {
		return
	}
	a := soft(look.Since / 1.1)
	tint := hex(look.Tint)
	plain := pack(night)
	for i := range c.w * int(float64(p.desk)*c.sy) {
		// only the wall takes the colour, not what stands before it
		if pack(c.at(i)) == plain {
			c.put(i, tint, 0.13*a)
		}
	}
	reach := float64(p.lid.w) * 0.62
	for _, part := range []float64{1, 0.8, 0.6} {
		c.box(float64(p.cx)-reach*part, float64(p.desk), reach*part*2, 1, 0, tint, 0.3*a)
	}
}

// display is what the person's computer shows.
func display(c *canvas, p plan, look Look) {
	x, y := float64(p.screen.x), float64(p.screen.y)
	w, h := float64(p.screen.w), float64(p.screen.h)
	u := p.s
	q := func(v float64) float64 { return float64(p.q(v)) }
	on, off, open := 0.0, 0.0, 0.0
	if look.State.lit() {
		on = soft(look.Since / 0.55)
		open = soft((look.Since - 0.6) / 0.5)
	}
	if look.State == Declined {
		off = soft(look.Since / 0.7)
	}
	wall := mix(hex(0x161616), hex(look.Tint), on)
	c.box(x, y, w, h, 0.5*u, wall, 1)
	if open < 1 && off < 1 {
		size := h * 0.96
		ox, oy, scale := x+w/2-size/2, y+h/2-size/2+0.2*u, size/48
		a := (1 - open) * (1 - off)
		f := soft((look.T - 1.2) / 0.6)
		breath := 1.0
		if look.State == Asking && look.T > 1.8 {
			breath = 0.93 + 0.07*math.Cos((look.T-1.8)*2.2)
		}
		c.stroke(personStroke, soft(look.T-0.4), ox, oy, scale, markWidth, mix(paper, ink, on), a)
		c.stroke(agentStroke, f, ox, oy, scale, markGap, wall, a)
		c.stroke(agentStroke, f, ox, oy, scale, markWidth, mix(red, ink, on), a*breath)
	}
	if open <= 0 {
		return
	}
	pad := q(2)
	ww := w - 2*q(4)
	wh := h - 2*pad
	wx := x + q(4)
	wy := y + pad + round((1-open)*2*u)
	c.box(wx, wy, ww, wh, 1.2*u, white, open)
	// a small picture shows fewer lines, never lines that touch
	total := max(1, look.Total)
	lines := min(total, max(1, int(math.Floor((wh-1)/2))))
	step := math.Max(2, math.Floor((wh-2)/float64(lines)))
	first := wy + math.Floor((wh-step*float64(lines-1)-1)/2)
	widths := []float64{15, 20, 12, 10, 18}
	for i := range lines {
		col, a := hex(0x75756f), open*0.2
		if i < look.Done*lines/total {
			col, a = ink, open
		}
		bar := math.Max(1, math.Floor(1.6*u))
		top := first + step*float64(i)
		c.box(wx+q(3), top, bar, bar, 0.5*u, col, a)
		c.box(wx+q(6), top, math.Min(q(widths[i%5]), ww-q(6)-2), bar, 0.5*u, col, a)
	}
}
