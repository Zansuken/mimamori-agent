package drive

import (
	"bytes"
	"encoding/json"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Zansuken/mimamori-agent/internal/mask"
)

// Which part of a refused call the judge stopped at (MIM-268, decision 0121). It is found from outside: the judge is
// asked again with a piece of the call put out of the way, and nothing here has a say in the verdict. The quote is the
// agent's own text, masked, on one line.

const (
	// partSays comes before the quote, which ends the refusal, and partUnsaid stands for both. apps/app reads them too
	// (ToolRun.tsx).
	partSays   = " The part it stopped at: "
	partUnsaid = " Which part of the call it stopped at can't be told."
	// maxPart is how long a quote is, in characters.
	maxPart = 80
	// partTime bounds the search, which also ends when the judge would (judgeTime).
	partTime = 2 * time.Second
	// maxPieces is how many pieces are each tried alone. More are only searched by halves.
	maxPieces = 64
	// maxQuoted is the size of a call, in bytes, above which no part is looked for: on a busy machine, the search took a
	// second at this size and up to five at eight times as much, of the nine the whole answer has.
	maxQuoted = 32_000
)

// told is what an agent is told of a call that doesn't run, with the part the judge stopped at, or "" for one that the
// folder doesn't concern. Every agent's gate says this.
func (c closure) told(tool string, input json.RawMessage, cwd string) string {
	return c.answer(tool, input, cwd, true)
}

// partOf adds to a refusal the part of the call it is about. said is the refusal without it.
func (c closure) partOf(said, tool string, input json.RawMessage, cwd string) string {
	if cwd == "" || !filepath.IsAbs(cwd) {
		cwd = c.Dir
	}
	s := partSearch{closure: c, tool: tool, cwd: cwd, end: time.Now().Add(partTime)}
	if c.look.end.Before(s.end) {
		s.end = c.look.end
	}
	if json.Unmarshal(input, &s.args) != nil {
		var one any
		if json.Unmarshal(input, &one) != nil {
			return said
		}
		s.args = map[string]any{"command": one}
	}
	part, alone := s.find()
	switch {
	case alone:
		return said
	case part == "":
		return said + partUnsaid
	case c.namesFolder(part):
		// The agent wrote the folder's name: no other form of that is offered.
		said = closedWhy
	}
	if part = s.shown(part); part == "" {
		return said + partUnsaid
	}
	return said + partSays + part
}

// partSearch looks for the part of one call.
type partSearch struct {
	closure
	tool, cwd string
	args      map[string]any
	end       time.Time
	leaves    []leaf
}

// leaf is a text among a call's arguments, under these names, the nearest last. put writes another in its place.
type leaf struct {
	key, text string
	names     []string
	put       func(string)
}

// find is the part of the call, "" when it can't be told. alone: the call holds nothing else it could be.
func (s *partSearch) find() (part string, alone bool) {
	s.gather(nil, s.args, nil)
	judged := slices.DeleteFunc(slices.Clone(s.leaves), func(one leaf) bool { return slices.Contains(wordKeys, keyName(one.key)) })
	at := 0
	switch len(judged) {
	case 0:
		return "", false
	case 1:
	default:
		at = s.pick(len(judged), func(nth int, out bool) {
			if out {
				judged[nth].put("x")
			} else {
				judged[nth].put(judged[nth].text)
			}
		})
		if at < 0 {
			// The one command among them, if there is one.
			commands := 0
			for nth, one := range judged {
				if runsText(one.key) {
					at, commands = nth, commands+1
				}
			}
			if commands != 1 {
				return "", false
			}
		}
	}
	if !runsText(judged[at].key) {
		return judged[at].text, len(judged) == 1
	}
	return s.inCommand(judged[at], len(judged) == 1)
}

func runsText(key string) bool {
	return slices.Contains(commandKeys, keyName(key)) || slices.Contains(codeKeys, keyName(key))
}

// gather lists the texts of the arguments, each with how to change it in place.
func (s *partSearch) gather(names []string, value any, put func(any)) {
	switch value := value.(type) {
	case string:
		if strings.TrimSpace(value) != "" {
			key := ""
			if len(names) > 0 {
				key = names[len(names)-1]
			}
			s.leaves = append(s.leaves, leaf{key, value, names, func(text string) { put(text) }})
		}
	case []any:
		for at, item := range value {
			s.gather(names, item, func(changed any) { value[at] = changed })
		}
	case map[string]any:
		// In one order, so that the same call is always told the same.
		for _, inner := range slices.Sorted(maps.Keys(value)) {
			s.gather(append(slices.Clone(names), inner), value[inner], func(changed any) { value[inner] = changed })
		}
	}
}

// piece is some of a text that is written one or several times in it.
type piece struct {
	text string
	at   []span
}

// inCommand is the part of a command: a word or a text it is given, else a step, else any piece of it.
func (s *partSearch) inCommand(one leaf, only bool) (string, bool) {
	runes := []rune(one.text)
	cut := cutScript(one.text, unixShell)
	var words, steps []span
	bodies := 0
	for _, step := range cut.steps {
		for _, w := range step.words {
			words = append(words, span{from: w.from, to: w.to})
		}
		for _, body := range step.bodies {
			words, bodies = append(words, span{from: body.from, to: body.to}), bodies+1
		}
		if n := len(step.words); n > 0 {
			steps = append(steps, span{from: step.words[0].from, to: step.words[n-1].to})
		}
	}
	if !cut.broken {
		found, ok := s.among(one, runes, piecesAt(runes, words, suspect), "x")
		if ok {
			alone := only && len(cut.steps) == 1 && len(words) <= 2 && bodies == 0 && !strings.ContainsFunc(found.text, unicode.IsSpace)
			return s.inside(one, runes, found), alone
		}
		if found, ok := s.among(one, runes, piecesAt(runes, steps, nil), "true"); ok {
			return found.text, false
		}
	}
	found, _ := s.among(one, runes, piecesAt(runes, tokensOf(runes, span{to: len(runes)}), suspect), "x")
	return found.text, false
}

// inside is the piece of a long text that the judge stopped at, or the text itself when that can't be told.
func (s *partSearch) inside(one leaf, runes []rune, found piece) string {
	if len([]rune(found.text)) <= maxPart && !strings.ContainsFunc(found.text, unicode.IsSpace) {
		return found.text
	}
	var tokens []span
	for _, at := range found.at {
		tokens = append(tokens, tokensOf(runes, at)...)
	}
	if smaller, ok := s.among(one, runes, piecesAt(runes, tokens, suspect), "x"); ok {
		return smaller.text
	}
	return found.text
}

// suspect says whether a piece may be read as a path, or as what holds one: no other is tried.
func suspect(text string) bool {
	// A sign of the shell on its own says nothing to whoever reads it.
	return strings.Trim(text, "$`%\\{[") != "" && strings.ContainsAny(text, "/\\~.$%*?[{`") || homely.MatchString(text)
}

// tokensOf cuts a part of a text as the judge cuts one that is no command.
func tokensOf(runes []rune, in span) []span {
	var all []span
	from := -1
	for at := in.from; at <= min(in.to, len(runes)); at++ {
		if at == min(in.to, len(runes)) || strings.ContainsRune(asIs, runes[at]) {
			if from >= 0 {
				all = append(all, span{from: from, to: at})
			}
			from = -1
		} else if from < 0 {
			from = at
		}
	}
	return all
}

// piecesAt are the texts that stand at these places, each once, in the order they first come.
func piecesAt(runes []rune, places []span, keep func(string) bool) []piece {
	var all []piece
	nth := map[string]int{}
	for _, place := range places {
		if place.from < 0 || place.to > len(runes) || place.from >= place.to {
			continue
		}
		text := string(runes[place.from:place.to])
		if keep != nil && !keep(text) {
			continue
		}
		at, ok := nth[text]
		if !ok {
			at = len(all)
			nth[text] = at
			all = append(all, piece{text: text})
		}
		all[at].at = append(all[at].at, place)
	}
	return all
}

// among is the piece of a text the judge stopped at. instead is what stands for a piece that is out.
func (s *partSearch) among(one leaf, runes []rune, pieces []piece, instead string) (piece, bool) {
	defer one.put(one.text)
	gone := make([]bool, len(pieces))
	at := s.pickWith(len(pieces), func(nth int, out bool) { gone[nth] = out }, func() {
		one.put(without(runes, pieces, gone, instead))
	})
	if at < 0 {
		return piece{}, false
	}
	return pieces[at], true
}

// without is a text with some of its pieces replaced.
func without(runes []rune, pieces []piece, gone []bool, instead string) string {
	var out []span
	for nth, one := range pieces {
		if gone[nth] {
			out = append(out, one.at...)
		}
	}
	slices.SortFunc(out, func(a, b span) int { return a.from - b.from })
	var text strings.Builder
	at := 0
	for _, one := range out {
		if one.from < at {
			continue
		}
		text.WriteString(string(runes[at:one.from]))
		text.WriteString(instead)
		at = one.to
	}
	text.WriteString(string(runes[at:]))
	return text.String()
}

func (s *partSearch) pick(count int, set func(nth int, out bool)) int {
	return s.pickWith(count, set, func() {})
}

// pickWith says which of several pieces the judge stopped at, or -1. set puts one out of the call or back, and ready is
// called before the judge is asked. All are back at the end.
func (s *partSearch) pickWith(count int, set func(nth int, out bool), ready func()) int {
	if count == 0 {
		return -1
	}
	passes := func() bool {
		ready()
		return s.passes()
	}
	all := func(out bool) {
		for nth := range count {
			set(nth, out)
		}
	}
	defer all(false)
	found := -1
	all(true)
	if passes() {
		// With the first low pieces back the call passes, and with the first high ones it doesn't.
		low, high := 0, count
		for high-low > 1 && !s.over() {
			middle := (low + high) / 2
			for nth := range count {
				set(nth, nth >= middle)
			}
			if passes() {
				low = middle
			} else {
				high = middle
			}
		}
		found = high - 1
	} else if count <= maxPieces {
		// Some piece is needed for the call to pass at all: the last of those it passes without, alone.
		all(false)
		for nth := count - 1; nth >= 0 && found < 0 && !s.over(); nth-- {
			set(nth, true)
			if passes() {
				found = nth
			}
			set(nth, false)
		}
	}
	if s.over() {
		return -1
	}
	return found
}

func (s *partSearch) over() bool { return !time.Now().Before(s.end) }

// passes asks the judge about the call as it is now.
func (s *partSearch) passes() bool {
	left := time.Until(s.end)
	if left <= 0 {
		return false
	}
	fresh := s.closure
	fresh.look = newLook(left)
	return !fresh.call(s.tool, s.args, s.cwd) && !fresh.look.late.Load()
}

// unseen is a character that a quote doesn't hold: one that shows nothing, ends a line or turns the text around.
func unseen(r rune) bool {
	return r == utf8.RuneError || !unicode.IsPrint(r) || unicode.Is(unicode.Variation_Selector, r)
}

// jsonOf is a value as compact JSON, its signs as they are.
func jsonOf(value any) string {
	var out bytes.Buffer
	to := json.NewEncoder(&out)
	to.SetEscapeHTML(false)
	_ = to.Encode(value)
	return strings.TrimSpace(out.String())
}

// shown is a part as the refusal quotes it: masked as the whole call is, on one line, cut. "" when a secret may be left.
func (s *partSearch) shown(part string) string {
	// As the thread shows the call: a value may be a secret by its argument's name alone.
	var masker mask.Masker
	call := jsonOf(s.args)
	seen := masker.Text(call)
	for _, one := range s.leaves {
		if !strings.Contains(one.text, part) && !strings.Contains(part, one.text) {
			continue
		}
		text := jsonOf(one.text)
		alone := mask.Text(text)
		if strings.Count(seen, alone) < strings.Count(call, text) {
			return ""
		}
		// The masker doesn't look at a name inside another argument's value.
		for _, name := range one.names {
			if name = jsonOf(name) + ":"; mask.Text(name+text) != name+alone {
				return ""
			}
		}
	}
	safe := false
	for _, one := range s.leaves {
		// What the call says around a secret is how it is known for one, and the masker then knows it alone.
		safe = strings.Contains(masker.Text(one.text), part) || safe
	}
	masked := masker.Text(part)
	if masked == part && !safe {
		return ""
	}
	masked = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unseen(r) {
			return ' '
		}
		return r
	}, masked)), " ")
	if runes := []rune(masked); len(runes) > maxPart {
		masked = string(runes[:maxPart-1]) + "…"
	}
	return masked
}
