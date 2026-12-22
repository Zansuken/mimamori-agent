package screen

import (
	"math"
	"strconv"
	"unicode"
)

// State is where the question stands, as the picture shows it.
type State int

const (
	Asking State = iota
	Declined
	Yes
	Only
)

func (s State) lit() bool { return s == Yes || s == Only }

// Mode is how the picture is drawn.
type Mode int

const (
	// Image is a real one, where the terminal says it shows Sixel.
	Image Mode = iota
	// Fine is every block element, for a terminal that draws them itself.
	Fine
	// Half is the half blocks alone.
	Half
)

// Look is what the picture shows at one instant.
type Look struct {
	State State
	// T and Since are seconds since the screen opened, and since the answer.
	T, Since float64
	// Done of Total steps, after a yes.
	Done, Total int
	// Tint is the person's colour, and Flanks their teammates', 0xrrggbb; a nil flank is a dark computer.
	Tint   int
	Flanks [2]*int
}

// Style is how a text shows.
type Style int

const (
	Plain Style = iota
	Title
	Dim
	// Selected is dark on the person's colour.
	Selected
	// Accent is in the person's colour.
	Accent
)

// Text is a line under the picture: Row and Col from the text column's first line and left edge.
type Text struct {
	Row, Col int
	Text     string
	Style    Style
}

// Renderer draws the whole window, one frame after the other.
type Renderer struct {
	Mode Mode
	// CellWidth and CellHeight are a character's, in pixels, for Image.
	CellWidth, CellHeight int
	// Indexed: 256 colours, for a terminal without 24-bit ones.
	Indexed bool

	cols, rows int
	was        []cell
	still      *canvas
	sent       *canvas
	small      bool
}

// Fits tells whether a window of this size shows the question.
func Fits(cols, rows int) bool { return cols >= 44 && rows >= 20 }

// Column is the width of the text column in a window that wide.
func Column(cols int) int { return min(46, cols-2) }

// Frame draws the window and returns only what changed since the last one.
func (r *Renderer) Frame(cols, rows int, look Look, texts []Text) string {
	out := ""
	if cols != r.cols || rows != r.rows || r.was == nil {
		r.cols, r.rows = cols, rows
		r.was = make([]cell, max(0, cols*rows))
		r.still, r.sent, r.small = nil, nil, false
		out = "\x1b[0m\x1b[2J"
		if Fits(cols, rows) {
			// clearing in the window's own colour also paints the last corner, where nothing is written
			out = "\x1b[0;" + colourCode(48, pack(night), r.Indexed) + "m\x1b[2J"
		}
	}
	if !Fits(cols, rows) {
		if r.small {
			return out
		}
		r.small = true
		return out + "\x1b[HMake this window a little bigger, please."
	}
	if look.State != Asking && look.Since < 0 {
		look.Since = 0
	}
	sceneRows := min(17, rows-13)
	top := max(0, (rows-sceneRows-13)/2)
	sx, sy := 1.0, 1.0
	switch r.Mode {
	case Image:
		sx, sy = float64(r.CellWidth), float64(r.CellHeight)/2
	case Fine:
		sx, sy = 8, 4
	}
	p := layout(cols, sceneRows*2)
	if r.still == nil {
		r.still = newCanvas(int(float64(cols)*sx), int(float64(sceneRows*2)*sy), sx, sy)
		r.still.solid = r.Mode != Image
		var flanks [2]*rgb
		for i, tint := range look.Flanks {
			if tint != nil {
				colour := hex(*tint)
				flanks[i] = &colour
			}
		}
		room(r.still, p, flanks)
	}
	pic := r.still.crop(0, 0, r.still.w, r.still.h)
	light(pic, p, look)
	display(pic, p, look)

	above := pack(night)
	if look.State.lit() {
		above = pack(mix(night, hex(look.Tint), 0.13*soft(look.Since/1.1)))
	}
	now := make([]cell, cols*rows)
	for y := range rows {
		for x := range cols {
			j := y - top
			i := y*cols + x
			switch {
			case j < 0 || j >= sceneRows:
				bg := pack(night)
				if j < 0 {
					bg = above
				}
				now[i] = cell{r: " ", bg: bg}
			case r.Mode == Image:
				now[i] = cell{r: " ", skip: true}
			case r.Mode == Fine:
				now[i] = fine(pic, x, j)
			default:
				fg := pack(pic.at(j*2*cols + x))
				bg := pack(pic.at((j*2+1)*cols + x))
				if near(fg, bg) {
					now[i] = cell{r: " ", fg: bg, bg: bg}
				} else {
					now[i] = cell{r: "▀", fg: fg, bg: bg}
				}
			}
		}
	}
	left := (cols - Column(cols)) / 2
	first := top + sceneRows + 1
	for _, text := range texts {
		write(now, cols, rows, left+text.Col, first+text.Row, text, look.Tint)
	}
	// nothing is written in the last corner: writing there makes some terminals scroll
	now[len(now)-1].skip = true

	out += changes(r.was, now, cols, r.Indexed)
	if r.Mode != Image {
		return out
	}
	if x, y, w, h, ok := moved(r.sent, pic, cols, sceneRows, r.CellWidth, r.CellHeight); ok {
		cw, ch := r.CellWidth, r.CellHeight
		out += "\x1b[" + strconv.Itoa(top+y+1) + ";" + strconv.Itoa(x+1) + "H" + sixel(pic.crop(x*cw, y*ch, w*cw, h*ch))
		r.sent = pic
	}
	return out
}

// write puts a text into the cells, one character each, two for a wide one.
func write(now []cell, cols, rows, x, y int, text Text, tint int) {
	if y < 0 || y >= rows {
		return
	}
	fg, bg, bold := pack(paper), pack(night), false
	switch text.Style {
	case Title:
		fg, bold = pack(white), true
	case Dim:
		fg = pack(dim)
	case Selected:
		fg, bg, bold = pack(ink), tint, true
	case Accent:
		fg, bold = tint, true
	}
	for _, r := range Clean(text.Text) {
		width := 1
		if wide(r) {
			width = 2
		}
		if x < 0 || x+width > cols {
			return
		}
		now[y*cols+x] = cell{r: string(r), fg: fg, bg: bg, bold: bold}
		if width == 2 {
			now[y*cols+x+1] = cell{skip: true}
		}
		x += width
	}
}

// wide tells the characters a terminal shows on two columns: East Asian ones and emoji.
func wide(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul) ||
		(r >= 0x3000 && r <= 0x303f) || (r >= 0xff00 && r <= 0xff60) || (r >= 0x1f300 && r <= 0x1faff)
}

// Clean drops control characters: a name from the server must never write escape sequences in the terminal.
func Clean(text string) string {
	out := make([]rune, 0, len(text))
	for _, r := range text {
		if !unicode.IsControl(r) {
			out = append(out, r)
		}
	}
	return string(out)
}

// moved is the part of the picture that changed since the last one, in characters.
func moved(was, now *canvas, cols, rows, cw, ch int) (x, y, w, h int, ok bool) {
	if was == nil {
		return 0, 0, cols, rows, true
	}
	x0, y0, x1, y1 := cols, rows, -1, -1
	for py := range now.h {
		for px := range now.w {
			i := (py*now.w + px) * 3
			off := 0.0
			for k := range 3 {
				off += math.Abs(float64(was.px[i+k]) - float64(now.px[i+k]))
			}
			if off < 3 {
				continue
			}
			x0, x1 = min(x0, px/cw), max(x1, px/cw)
			y0, y1 = min(y0, py/ch), max(y1, py/ch)
		}
	}
	if x1 < 0 {
		return 0, 0, 0, 0, false
	}
	return x0, y0, x1 - x0 + 1, y1 - y0 + 1, true
}
