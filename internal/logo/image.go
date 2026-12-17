package logo

import (
	"bytes"
	"encoding/binary"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The same checks as apps/app/src/shared/logo-image.ts, tested against testdata/contract/logo-images.json: an SVG, a PNG
// or an ICO by its content, 1,024 pixels a side at most, close to square.

const maxSide = 1024

// Valid tells whether these bytes are an image a project's icon can show.
func Valid(data []byte) bool {
	if len(data) == 0 || len(data) > MaxBytes {
		return false
	}
	if w, h, ok := pngSize(data); ok {
		return fits(w, h)
	}
	if bytes.HasPrefix(data, []byte{0, 0, 1, 0}) {
		return icoFits(data)
	}
	w, h, ok := svgSize(data)
	return ok && square(w, h)
}

// square: a wide wordmark is unreadable at 20 pixels.
func square(w, h float64) bool {
	return w > 0 && h > 0 && max(w, h) <= 1.25*min(w, h)
}

func fits(w, h uint32) bool {
	return w <= maxSide && h <= maxSide && square(float64(w), float64(h))
}

var pngHead = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")

func pngSize(data []byte) (w, h uint32, ok bool) {
	if len(data) < 24 || !bytes.HasPrefix(data, pngHead) {
		return 0, 0, false
	}
	return binary.BigEndian.Uint32(data[16:]), binary.BigEndian.Uint32(data[20:]), true
}

// icoFits checks every image of the file: each lies inside it, and is close to square. One kept as a PNG has its own size.
func icoFits(data []byte) bool {
	if len(data) < 6 {
		return false
	}
	count := int(binary.LittleEndian.Uint16(data[4:]))
	if count == 0 || len(data) < 6+16*count {
		return false
	}
	for i := range count {
		entry := data[6+16*i:]
		// 0 stands for 256.
		w, h := uint32(entry[0]), uint32(entry[1])
		if w == 0 {
			w = 256
		}
		if h == 0 {
			h = 256
		}
		size, at := uint64(binary.LittleEndian.Uint32(entry[8:])), uint64(binary.LittleEndian.Uint32(entry[12:]))
		if size == 0 || at+size > uint64(len(data)) || !fits(w, h) {
			return false
		}
		if w, h, ok := pngSize(data[at : at+size]); ok && !fits(w, h) {
			return false
		}
	}
	return true
}

var (
	// What may come before the root element: a declaration, comments and a doctype.
	svgLead = regexp.MustCompile(`^(?:\s+|<\?[^>]*\?>|<!--(?s:.*?)-->|<!DOCTYPE[^>\[]*(?:\[[^\]]*\]\s*)?>)`)
	svgRoot = regexp.MustCompile(`^<svg((?:\s+[A-Za-z_:][\w:.-]*\s*=\s*(?:"[^"<]*"|'[^'<]*'))*)\s*/?>`)
	svgAttr = regexp.MustCompile(`\s([A-Za-z_:][\w:.-]*)\s*=\s*(?:"([^"<]*)"|'([^'<]*)')`)
	spaces  = regexp.MustCompile(`[\s,]+`)
	number  = regexp.MustCompile(`^\d+(?:\.\d+)?$`)
)

// svgSize reads the root element's viewBox, else its width and height. An SVG that gives neither has no known shape.
func svgSize(data []byte) (w, h float64, ok bool) {
	if !utf8.Valid(data) {
		return 0, 0, false
	}
	text := strings.TrimPrefix(string(data), "\uFEFF")
	for {
		lead := svgLead.FindString(text)
		if lead == "" {
			break
		}
		text = text[len(lead):]
	}
	root := svgRoot.FindStringSubmatch(text)
	if root == nil {
		return 0, 0, false
	}
	attrs := map[string]string{}
	for _, found := range svgAttr.FindAllStringSubmatch(root[1], -1) {
		attrs[found[1]] = strings.TrimSpace(found[2] + found[3])
	}
	width, height := strings.TrimSuffix(attrs["width"], "px"), strings.TrimSuffix(attrs["height"], "px")
	if box := spaces.Split(attrs["viewBox"], -1); len(box) == 4 {
		width, height = box[2], box[3]
	}
	if !number.MatchString(width) || !number.MatchString(height) {
		return 0, 0, false
	}
	w, _ = strconv.ParseFloat(width, 64)
	h, _ = strconv.ParseFloat(height, 64)
	return w, h, true
}
