package setup

import (
	"context"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/screen"
)

// The terminal side of `mima setup`: the question, with the picture or as plain text, and what comes of the keys.

type answer string

const (
	yes  answer = "yes"
	only answer = "only"
	no   answer = "no"
)

// choices are the three answers, in order, and what each one does.
var choices = []struct {
	answer       answer
	label, means string
}{
	{yes, "Yes, and let Mimamori start agents here", "Give them work from the app or a phone."},
	{only, "Yes, only show my agents", "Your team sees them. We start nothing."},
	{no, "No", "This computer stays as it is."},
}

var (
	keyToken   = regexp.MustCompile(`(?s)^(\x1b\[[0-9;?<]*[ -/]*[@-~]|\x1bO.|[^\x1b])`)
	attributes = regexp.MustCompile(`^\x1b\[\?([0-9;]+)c$`)
	cellSize   = regexp.MustCompile(`^\x1b\[6;(\d+);(\d+)t$`)
)

// keys cuts what the terminal sends into keys and replies, each whole, even when it comes in two parts.
type keys struct{ rest string }

func (k *keys) feed(chunk []byte) []string {
	k.rest += string(chunk)
	var out []string
	for k.rest != "" {
		token := keyToken.FindString(k.rest)
		if token != "" {
			out = append(out, token)
			k.rest = k.rest[len(token):]
			continue
		}
		// An Escape that starts no sequence is dropped; an unfinished sequence waits for its end.
		if len(k.rest) > 64 || (len(k.rest) > 1 && k.rest[1] != '[' && k.rest[1] != 'O') {
			k.rest = k.rest[1:]
			continue
		}
		break
	}
	return out
}

// display is the terminal while the question and its steps are on screen.
type display struct {
	term    Terminal
	input   <-chan []byte
	keys    keys
	render  screen.Renderer
	look    screen.Look
	born    time.Time
	said    time.Time
	restore func()
	closed  bool
}

const (
	enterScreen = "\x1b[?1049h\x1b[?25l"
	leaveScreen = "\x1b[0m\x1b[?25h\x1b[?1049l"
)

// openDisplay takes the whole window. leave must be called on every way out.
func openDisplay(term Terminal, restore func()) *display {
	_, _ = io.WriteString(term, enterScreen)
	return &display{term: term, input: term.Input(), restore: restore}
}

// leave gives the window back, with its cursor and its mode, once.
func (d *display) leave() {
	if d.closed {
		return
	}
	d.closed = true
	_, _ = io.WriteString(d.term, leaveScreen)
	d.restore()
}

// probe asks whether the terminal shows Sixel images, and how big a character is. A reply is never a key: it is read
// whole, and one that comes too late is an unknown sequence, which answers nothing.
func (d *display) probe(ctx context.Context, wait time.Duration) (images bool, width, height int) {
	width, height = 10, 20
	_, _ = io.WriteString(d.term, "\x1b[16t\x1b[c")
	limit := time.After(wait)
	for {
		select {
		case <-ctx.Done():
			return images, width, height
		case <-limit:
			return images, width, height
		case chunk, open := <-d.input:
			if !open {
				return images, width, height
			}
			for _, token := range d.keys.feed(chunk) {
				if size := cellSize.FindStringSubmatch(token); size != nil {
					h, _ := strconv.Atoi(size[1])
					w, _ := strconv.Atoi(size[2])
					if h > 7 && h < 120 && w > 2 && w < 60 {
						width, height = w, h
					}
				}
				if found := attributes.FindStringSubmatch(token); found != nil {
					for _, attribute := range strings.Split(found[1], ";")[1:] {
						images = images || attribute == "4"
					}
					return images, width, height
				}
			}
		}
	}
}

// drop throws away what was typed before now: from the terminal's own buffer, then what was already read, until
// nothing has come for quiet.
func (d *display) drop(quiet time.Duration) {
	d.term.Flush()
	for {
		select {
		case chunk, open := <-d.input:
			if !open {
				return
			}
			d.keys.feed(chunk)
		case <-time.After(quiet):
			return
		}
	}
}

// size is the window's, or 80 by 25 when the terminal does not say.
func (d *display) size() (cols, rows int) {
	cols, rows, err := d.term.Size()
	if err != nil || cols <= 0 || rows <= 0 {
		return 80, 25
	}
	return cols, rows
}

// draw writes what changed. A terminal that takes long gets fewer frames: writing waits for it.
func (d *display) draw(texts func(column int) []screen.Text) {
	cols, rows := d.size()
	d.look.T = time.Since(d.born).Seconds()
	d.look.Since = 0
	if d.look.State != screen.Asking {
		d.look.Since = time.Since(d.said).Seconds()
	}
	if out := d.render.Frame(cols, rows, d.look, texts(screen.Column(cols))); out != "" {
		_, _ = io.WriteString(d.term, "\x1b[?2026h"+out+"\x1b[?2026l")
	}
}

func questionTexts(team, on, site string, at int) func(int) []screen.Text {
	return func(column int) []screen.Text {
		texts := []screen.Text{
			{Row: 0, Text: "Connect this computer to " + team + "?", Style: screen.Title},
			{Row: 1, Text: on, Style: screen.Dim},
		}
		if site != "" {
			texts = append(texts, screen.Text{Row: 2, Text: site, Style: screen.Title})
		}
		for i, choice := range choices {
			line := screen.Text{Row: 3 + i, Text: "   " + choice.label}
			if i == at {
				line.Style = screen.Selected
				line.Text = " ❯ " + choice.label + strings.Repeat(" ", max(0, column-3-len(choice.label)))
			}
			texts = append(texts, line)
		}
		return append(texts, screen.Text{Row: 7, Text: "   " + choices[at].means, Style: screen.Dim})
	}
}

// ask shows the question and waits for its answer. Ctrl+C, a closed terminal, the context's end and the time limit are
// a no, and cancelled says the no was not chosen on the screen.
func (d *display) ask(ctx context.Context, timing Timing, team, on, site string) (given answer, cancelled bool) {
	at := 0
	d.drop(timing.Quiet)
	d.born = time.Now()
	ticker := time.NewTicker(timing.Frame)
	defer ticker.Stop()
	limit := time.After(timing.Answer)
	d.draw(questionTexts(team, on, site, at))
	for {
		select {
		case <-ctx.Done():
			return no, true
		case <-limit:
			return no, true
		case <-ticker.C:
			d.draw(questionTexts(team, on, site, at))
		case chunk, open := <-d.input:
			if !open {
				return no, true
			}
			for _, key := range d.keys.feed(chunk) {
				if key == "\x03" || key == "\x04" {
					return no, true
				}
				// Only a question on screen is answered: not in a window too small for it, nor in its first instant.
				cols, rows := d.size()
				if !screen.Fits(cols, rows) || time.Since(d.born) < timing.Guard {
					continue
				}
				switch key {
				case "\x1b[A", "\x1bOA":
					at = max(0, at-1)
				case "\x1b[B", "\x1bOB":
					at = min(len(choices)-1, at+1)
				case "1", "2", "3":
					at = int(key[0] - '1')
				case "\r", "\n":
					return choices[at].answer, false
				}
				d.draw(questionTexts(team, on, site, at))
			}
		}
	}
}

// askPlain is the same question as text, answered with a number: for a terminal without colours or arrow keys.
func askPlain(ctx context.Context, term Terminal, timing Timing, team, on, site string) answer {
	// Whatever was typed before now is not an answer.
	term.Flush()
	say(term, "\nConnect this computer to %s?\n%s\n", screen.Clean(team), screen.Clean(on))
	if site != "" {
		say(term, "%s\n", site)
	}
	say(term, "\n")
	for i, choice := range choices {
		say(term, "  %d. %s\n     %s\n", i+1, choice.label, choice.means)
	}
	say(term, "\nType 1, 2 or 3, then press Enter: ")
	input := term.Input()
	limit := time.After(timing.Answer)
	line := ""
	for {
		select {
		case <-ctx.Done():
			return no
		case <-limit:
			return no
		case chunk, open := <-input:
			if !open {
				return no
			}
			line += string(chunk)
			for {
				first, rest, whole := strings.Cut(line, "\n")
				if !whole {
					break
				}
				line = rest
				switch strings.TrimSpace(first) {
				case "1":
					return yes
				case "2":
					return only
				case "3", "":
					return no
				}
				say(term, "Type 1, 2 or 3, then press Enter: ")
			}
		}
	}
}
