package screen

import (
	"math"
	"slices"
	"strconv"
	"strings"
)

func toByte(v float64) int { return int(math.Min(255, math.Max(0, math.Floor(v+0.5)))) }

// pack is a colour as one number: easy to compare.
func pack(c rgb) int { return toByte(c[0])<<16 | toByte(c[1])<<8 | toByte(c[2]) }

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func near(a, b int) bool {
	return abs((a>>16)-(b>>16)) < 2 && abs(((a>>8)&255)-((b>>8)&255)) < 2 && abs((a&255)-(b&255)) < 2
}

// cell is one character of the window.
type cell struct {
	r      string
	fg, bg int
	bold   bool
	// skip: nothing is written here (under the image, the last corner, the second half of a wide character).
	skip bool
	// set tells a cell already drawn from one never drawn.
	set bool
}

func same(a, b cell) bool {
	return b.set && a.r == b.r && a.bold == b.bold && a.skip == b.skip && near(a.fg, b.fg) && near(a.bg, b.bg)
}

// cube is the six levels of each part in the 256 colour palette.
var cube = []int{0, 95, 135, 175, 215, 255}

// index256 is the closest of the 256 colours, for a terminal without 24-bit ones.
func index256(c int) int {
	parts := [3]int{c >> 16, (c >> 8) & 255, c & 255}
	in, cubeOff := 16, 0
	for k, v := range parts {
		best := 0
		for i, level := range cube {
			if abs(level-v) < abs(cube[best]-v) {
				best = i
			}
		}
		in += best * []int{36, 6, 1}[k]
		cubeOff += (cube[best] - v) * (cube[best] - v)
	}
	step := min(23, max(0, ((parts[0]+parts[1]+parts[2])/3-3)/10))
	grey, greyOff := 8+10*step, 0
	for _, v := range parts {
		greyOff += (grey - v) * (grey - v)
	}
	if greyOff < cubeOff {
		return 232 + step
	}
	return in
}

func colourCode(kind, c int, indexed bool) string {
	if indexed {
		return strconv.Itoa(kind) + ";5;" + strconv.Itoa(index256(c))
	}
	return strconv.Itoa(kind) + ";2;" + strconv.Itoa(c>>16) + ";" + strconv.Itoa((c>>8)&255) + ";" + strconv.Itoa(c&255)
}

// changes writes the cells that changed since the last frame, and remembers them in was.
func changes(was, now []cell, cols int, indexed bool) string {
	var out strings.Builder
	next := -1
	var style *cell
	for i := range now {
		c := now[i]
		if c.skip || same(c, was[i]) {
			continue
		}
		if i != next || i%cols == 0 {
			out.WriteString("\x1b[" + strconv.Itoa(i/cols+1) + ";" + strconv.Itoa(i%cols+1) + "H")
		}
		if style == nil || style.bold != c.bold {
			bold := ""
			if c.bold {
				bold = ";1"
			}
			out.WriteString("\x1b[0" + bold + ";" + colourCode(38, c.fg, indexed) + ";" + colourCode(48, c.bg, indexed) + "m")
		} else {
			if style.fg != c.fg {
				out.WriteString("\x1b[" + colourCode(38, c.fg, indexed) + "m")
			}
			if style.bg != c.bg {
				out.WriteString("\x1b[" + colourCode(48, c.bg, indexed) + "m")
			}
		}
		style = &now[i]
		out.WriteString(c.r)
		c.set = true
		was[i] = c
		next = i + 1
	}
	return out.String()
}

// block is a block element and the points it covers in 8 by 8.
type block struct {
	r  string
	on [64]bool
}

// blocks are what a cell can hold, all U+2580 to U+259F, which terminals draw edge to edge. The finer ones (octants)
// come from the font, and leave thin lines between the cells.
var blocks = func() []block {
	var out []block
	add := func(r string, covers func(x, y int) bool) {
		b := block{r: r}
		for i := range 64 {
			b.on[i] = covers(i%8, i>>3)
		}
		out = append(out, b)
	}
	for n, r := range []string{"▁", "▂", "▃", "▄", "▅", "▆", "▇"} {
		add(r, func(_, y int) bool { return y >= 7-n })
	}
	for n, r := range []string{"▏", "▎", "▍", "▌", "▋", "▊", "▉"} {
		add(r, func(x, _ int) bool { return x <= n })
	}
	for _, quarter := range []struct {
		r     string
		parts []int
	}{{"▘", []int{0}}, {"▝", []int{1}}, {"▖", []int{2}}, {"▗", []int{3}}, {"▚", []int{0, 3}}, {"▞", []int{1, 2}}} {
		add(quarter.r, func(x, y int) bool {
			part := 0
			if y > 3 {
				part += 2
			}
			if x > 3 {
				part++
			}
			return slices.Contains(quarter.parts, part)
		})
	}
	return out
}()

// fine is the block, and its two colours, that come closest to a cell of 8 by 8 points.
func fine(pic *canvas, col, row int) cell {
	var px [64]rgb
	var all rgb
	flat := true
	for i := range 64 {
		px[i] = pic.at((row*8+(i>>3))*pic.w + col*8 + (i & 7))
		for k := range 3 {
			all[k] += px[i][k]
			if math.Abs(px[i][k]-px[0][k]) > 2 {
				flat = false
			}
		}
	}
	if flat {
		plain := pack(rgb{all[0] / 64, all[1] / 64, all[2] / 64})
		return cell{r: " ", fg: plain, bg: plain}
	}
	var best *block
	var kept float64
	var front, back rgb
	for n := range blocks {
		b := &blocks[n]
		var sum rgb
		count := 0
		for i := range 64 {
			if b.on[i] {
				count++
				for k := range 3 {
					sum[k] += px[i][k]
				}
			}
		}
		// the further apart the two averages, the less is lost
		score := 0.0
		for k := range 3 {
			rest := all[k] - sum[k]
			score += sum[k]*sum[k]/float64(count) + rest*rest/float64(64-count)
		}
		if best == nil || score > kept {
			best, kept = b, score
			for k := range 3 {
				front[k] = sum[k] / float64(count)
				back[k] = (all[k] - sum[k]) / float64(64-count)
			}
		}
	}
	// a side that is mostly one colour takes it as it is, so that shapes get no halo
	side := func(on bool, mean rgb) int {
		seen := map[int]int{}
		var order []int
		total := 0
		for i := range 64 {
			if best.on[i] != on {
				continue
			}
			total++
			c := pack(px[i])
			if seen[c] == 0 {
				order = append(order, c)
			}
			seen[c]++
		}
		main := order[0]
		for _, c := range order {
			if seen[c] > seen[main] {
				main = c
			}
		}
		if float64(seen[main]) > float64(total)*0.55 {
			return main
		}
		return pack(mean)
	}
	fg, bg := side(true, front), side(false, back)
	r := best.r
	if fg == bg {
		r = " "
	}
	return cell{r: r, fg: fg, bg: bg}
}

// sixel is a picture as terminals read it: colours, then bands of six lines.
func sixel(c *canvas) string {
	total := c.w * c.h
	points := make([]int, total)
	seen := map[int]int{}
	var order []int
	for i := range total {
		points[i] = pack(c.at(i))
		if seen[points[i]] == 0 {
			order = append(order, points[i])
		}
		seen[points[i]]++
	}
	// a terminal keeps 256 colours: the most used are exact, the others take the closest of them
	slices.SortStableFunc(order, func(a, b int) int { return seen[b] - seen[a] })
	best := order[:min(256, len(order))]
	ids := map[int]int{}
	for id, o := range best {
		ids[o] = id
	}
	apart := func(a, b int) int {
		x, y, z := (a>>16)-(b>>16), ((a>>8)&255)-((b>>8)&255), (a&255)-(b&255)
		return x*x + y*y + z*z
	}
	index := make([]int, total)
	for i, o := range points {
		id, known := ids[o]
		if !known {
			for n := 1; n < len(best); n++ {
				if apart(best[n], o) < apart(best[id], o) {
					id = n
				}
			}
			ids[o] = id
		}
		index[i] = id
	}
	pct := func(v int) string { return strconv.Itoa((v*100 + 127) / 255) }
	var out strings.Builder
	out.WriteString("\x1bP0;1;0q\"1;1;" + strconv.Itoa(c.w) + ";" + strconv.Itoa(c.h))
	for id, o := range best {
		out.WriteString("#" + strconv.Itoa(id) + ";2;" + pct(o>>16) + ";" + pct((o>>8)&255) + ";" + pct(o&255))
	}
	for y := 0; y < c.h; y += 6 {
		lines := min(6, c.h-y)
		var used []int
		in := map[int]bool{}
		for _, id := range index[y*c.w : (y+lines)*c.w] {
			if !in[id] {
				in[id] = true
				used = append(used, id)
			}
		}
		for n, id := range used {
			if n > 0 {
				out.WriteByte('$')
			}
			out.WriteString("#" + strconv.Itoa(id))
			var prev byte
			run := 0
			put := func() {
				if run > 3 {
					out.WriteByte('!')
					out.WriteString(strconv.Itoa(run))
					out.WriteByte(prev)
				} else {
					for range run {
						out.WriteByte(prev)
					}
				}
				run = 0
			}
			for x := range c.w {
				bits := 0
				for j := range lines {
					if index[(y+j)*c.w+x] == id {
						bits |= 1 << j
					}
				}
				ch := byte(63 + bits)
				if ch != prev {
					put()
					prev = ch
				}
				run++
			}
			if prev != '?' {
				put()
			}
		}
		out.WriteByte('-')
	}
	out.WriteString("\x1b\\")
	return out.String()
}
