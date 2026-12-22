package screen

import (
	"regexp"
	"strings"
	"testing"
)

var escapes = regexp.MustCompile(`\x1bP[^\x1b]*\x1b\\|\x1b\[[0-9;?]*[A-Za-z]`)

var texts = []Text{
	{Row: 0, Text: "Connect this computer to Acme?", Style: Title},
	{Row: 1, Text: "maya@acme.dev on maya-mbp", Style: Dim},
}

func look() Look {
	teammate := 0x93cdc6
	return Look{State: Asking, T: 3, Total: 5, Tint: 0xa9c4e4, Flanks: [2]*int{&teammate, nil}}
}

func renderer(mode Mode) *Renderer { return &Renderer{Mode: mode, CellWidth: 10, CellHeight: 20} }

func TestDrawsAtEachWidth(t *testing.T) {
	for _, cols := range []int{120, 80, 60} {
		for _, mode := range []Mode{Image, Fine, Half} {
			out := renderer(mode).Frame(cols, 40, look(), texts)
			if !strings.Contains(out, "Connect this computer to Acme?") {
				t.Errorf("%d columns, mode %d: the question is missing", cols, mode)
			}
			if got := strings.Contains(out, "\x1bP"); got != (mode == Image) {
				t.Errorf("%d columns, mode %d: image = %v", cols, mode, got)
			}
			for _, r := range escapes.ReplaceAllString(out, "") {
				if r > 0x7f && (r < 0x2580 || r > 0x259f) {
					t.Fatalf("%d columns, mode %d: %U is not a block element", cols, mode, r)
				}
			}
		}
	}
}

func TestHalfUsesTheUpperHalfBlockOnly(t *testing.T) {
	out := escapes.ReplaceAllString(renderer(Half).Frame(80, 40, look(), nil), "")
	for _, r := range out {
		if r != ' ' && r != '▀' {
			t.Fatalf("unexpected %q", r)
		}
	}
	if !strings.ContainsRune(out, '▀') {
		t.Error("nothing is drawn")
	}
}

func TestSendsOnlyWhatChanged(t *testing.T) {
	r := renderer(Fine)
	still := look()
	// Declined long ago: nothing moves any more.
	still.State, still.Since = Declined, 9
	first := r.Frame(80, 40, still, texts)
	if again := r.Frame(80, 40, still, texts); again != "" || first == "" {
		t.Errorf("a still picture was sent again: %d bytes", len(again))
	}
}

func TestAsksForABiggerWindow(t *testing.T) {
	if Fits(43, 40) || Fits(80, 19) || !Fits(44, 20) {
		t.Error("the smallest window is 44 by 20")
	}
	out := renderer(Fine).Frame(40, 12, look(), texts)
	if !strings.Contains(out, "Make this window a little bigger") || strings.Contains(out, "Connect this computer") {
		t.Errorf("out: %q", out)
	}
}

func TestANameCannotWriteEscapes(t *testing.T) {
	if got := Clean("Ac\x1b]0;x\x07me\r\n"); got != "Ac]0;xme" {
		t.Errorf("Clean = %q", got)
	}
}

func TestWritesTwoHundredAndFiftySixColours(t *testing.T) {
	r := renderer(Fine)
	r.Indexed = true
	out := r.Frame(80, 40, look(), texts)
	if strings.Contains(out, "38;2;") || !strings.Contains(out, "38;5;") {
		t.Error("24-bit colours were written")
	}
}

func TestTheLastCornerHasTheWindowsColour(t *testing.T) {
	// Nothing is written in the last corner: only clearing the window in its own colour paints it.
	for _, indexed := range []bool{false, true} {
		r := renderer(Image)
		r.Indexed = indexed
		want := "\x1b[0;" + colourCode(48, pack(night), indexed) + "m\x1b[2J"
		if out := r.Frame(80, 40, look(), texts); !strings.HasPrefix(out, want) {
			t.Errorf("indexed %v: the window starts with %q", indexed, out[:40])
		}
	}
	// The message of a small window keeps the terminal's own colours: they stay readable on a light one.
	if out := renderer(Image).Frame(40, 12, look(), texts); !strings.HasPrefix(out, "\x1b[0m\x1b[2J") {
		t.Errorf("small window: %q", out)
	}
}
