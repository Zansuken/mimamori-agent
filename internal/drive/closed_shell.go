package drive

import (
	"regexp"
	"strconv"
	"strings"
)

// How a command line is cut, for closed_command.go: into commands, their words, and what stands between them. What a
// shell would put in a word's place (a variable, another command's output) is kept apart, so that it is never read as
// text it is not.

// shell is whose rules a text is read by. What an agent's tool runs is not said, so a text is read by each.
type shell int

const (
	unixShell shell = iota
	powerShell
	cmdShell
)

// gap stands in a word for what can't be told: it may be any text, ".." and slashes too. fromList is a gap that is one of
// the names a tool gives of what it was let go through.
const (
	gap      = '\uE0FF'
	fromList = '\uE0FE'
)

func gapped(text string) bool { return strings.ContainsAny(text, string([]rune{gap, fromList})) }

type fragKind int

const (
	plainText fragKind = iota
	// aVariable is a variable's name; other holds what stands there when it has no value.
	aVariable
	// anOutput is a command whose output stands there.
	anOutput
)

type frag struct {
	kind        fragKind
	text, other string
}

type word struct {
	frags []frag
	// target: the word is a file the command reads from or writes to, by `<` or `>`.
	target bool
	// split: no quote held it, so that a value with spaces makes several words.
	split bool
	// from and to are where it stands in the text, in characters, quotes and all (closed_data.go).
	from, to int
	// here is the quote of PowerShell's here-string, when the word is one.
	here rune
}

// span is a part of a text, in characters. For a here-document's text: raw, its end word was quoted, which no shell
// fills in; mark is where that word is written.
type span struct {
	from, to int
	raw      bool
	mark     [2]int
}

// text is a word's own text, a gap where it isn't known.
func (w word) text() string {
	var all strings.Builder
	for _, one := range w.frags {
		if one.kind == plainText {
			all.WriteString(one.text)
		} else {
			all.WriteRune(gap)
		}
	}
	return all.String()
}

// step is one command, and what stands after it: ";", "&&", "||", "|", "&", "(" or ")".
type step struct {
	words []word
	op    string
	// input are the texts given to it by `<<`, and bodies where each stands in the text.
	input  []string
	bodies []span
}

// script is a text as one shell cuts it.
type script struct {
	steps []step
	// inner are texts a shell runs before the command itself, wherever they stand; notes are its comments.
	inner, notes []string
	// broken: a quote never ends, so that this shell would not run it. docs: it holds a `<<`.
	broken, docs bool
	// blocks: PowerShell's `{`, whose commands may run any number of times.
	blocks bool
}

type cutter struct {
	text   []rune
	at     int
	how    shell
	out    script
	words  []word
	word   word
	lit    strings.Builder
	begun  bool
	quoted bool
	target bool
	wait   []heredoc
	// start is where the word being read began.
	start int
}

type heredoc struct {
	step  int
	until string
	// tabs: `<<-` takes them off.
	tabs bool
	raw  bool
	mark [2]int
}

func cutScript(text string, how shell) script {
	c := &cutter{text: []rune(text), how: how}
	c.run()
	return c.out
}

func (c *cutter) peek(ahead int) rune {
	if at := c.at + ahead; at >= 0 && at < len(c.text) {
		return c.text[at]
	}
	return 0
}

func (c *cutter) starts(what string) bool {
	runes := []rune(what)
	if c.at+len(runes) > len(c.text) {
		return false
	}
	return string(c.text[c.at:c.at+len(runes)]) == what
}

func (c *cutter) write(r rune) {
	c.lit.WriteRune(r)
	c.begun = true
}

func (c *cutter) flush() {
	if c.lit.Len() > 0 {
		c.word.frags = append(c.word.frags, frag{text: c.lit.String()})
		c.lit.Reset()
	}
}

func (c *cutter) add(one frag) {
	c.flush()
	c.word.frags = append(c.word.frags, one)
	c.begun = true
	if one.kind == anOutput {
		c.out.inner = append(c.out.inner, one.text)
	}
}

func (c *cutter) cut() {
	if c.begun {
		c.flush()
		c.word.target, c.word.split = c.target, !c.quoted
		c.word.from, c.word.to = c.start, min(c.at, len(c.text))
		c.words = append(c.words, c.word)
		c.target = false
	}
	c.word, c.begun, c.quoted = word{}, false, false
}

func (c *cutter) end(op string) {
	c.cut()
	c.target = false
	if len(c.words) > 0 || op != "&" {
		c.out.steps = append(c.out.steps, step{words: c.words, op: op})
	}
	c.words = nil
}

// redirect begins the name of a file to read or write: a descriptor's number before it is no word.
func (c *cutter) redirect() {
	if !c.quoted && len(c.word.frags) == 0 && strings.Trim(c.lit.String(), "0123456789*") == "" {
		c.lit.Reset()
		c.begun = false
	}
	c.cut()
	c.target = true
}

var (
	percent     = regexp.MustCompile(`^%(\w+)(:[^%\s]*)?%`)
	bang        = regexp.MustCompile(`^!(\w+)(:[^!\s]*)?!`)
	loopLetter  = regexp.MustCompile(`^%%?~?[a-zA-Z]+(\W|$)`)
	dollarName  = regexp.MustCompile(`^\$(?:(?i:env|global|script|local|using|private|variable):)?([A-Za-z_]\w*)`)
	partOf      = regexp.MustCompile(`^(\.[A-Za-z]\w*|\[[^\]]*\]|\([^()]*\))+`)
	bracedName  = regexp.MustCompile(`^(?:(?i:env|global|script|local|using|private|variable):)?(\w+)$`)
	bracedOther = regexp.MustCompile(`(?s)^(\w+):?[-=](.*)$`)
	ansiCode    = regexp.MustCompile(`^(?:x[0-9a-fA-F]{1,2}|u[0-9a-fA-F]{1,4}|U[0-9a-fA-F]{1,8}|[0-7]{1,3})`)
)

// rest is what is left of the text, enough of it for a name.
func (c *cutter) rest() string { return string(c.text[c.at:min(len(c.text), c.at+256)]) }

// matching is where the bracket opened just before from ends, quotes left out, or the text's end.
func (c *cutter) matching(from int, open, shut rune) int {
	depth, quote := 1, rune(0)
	for at := from; at < len(c.text); at++ {
		r := c.text[at]
		switch {
		case r == '\\' && quote != '\'' && c.how == unixShell, r == '`' && c.how == powerShell:
			at++
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '\'' || r == '"':
			quote = r
		case r == open:
			depth++
		case r == shut:
			if depth--; depth == 0 {
				return at
			}
		}
	}
	c.out.broken = true
	return len(c.text)
}

// dollar reads what starts with a `$`.
func (c *cutter) dollar(quoted bool) {
	next := c.peek(1)
	switch {
	case next == '(':
		end := c.matching(c.at+2, '(', ')')
		c.add(frag{kind: anOutput, text: string(c.text[c.at+2 : end])})
		c.at = end
	case next == '{':
		end := c.matching(c.at+2, '{', '}')
		body := string(c.text[c.at+2 : end])
		c.at = end
		if strings.Contains(body, "$(") || strings.Contains(body, "`") {
			c.out.inner = append(c.out.inner, body)
		}
		if found := bracedName.FindStringSubmatch(body); found != nil {
			c.add(frag{kind: aVariable, text: found[1]})
		} else if found := bracedOther.FindStringSubmatch(body); found != nil {
			c.add(frag{kind: aVariable, text: found[1], other: found[2]})
		} else {
			c.add(frag{text: string(gap)})
		}
	case next == '\'' && !quoted && c.how == unixShell:
		c.at += 2
		c.ansi()
	case next == '"' && !quoted && c.how == unixShell:
		// A translated text: the quote is read next.
	default:
		rest := c.rest()
		if found := dollarName.FindStringSubmatch(rest); found != nil {
			c.at += len([]rune(found[0])) - 1
			if c.how == powerShell && !quoted {
				if more := partOf.FindString(rest[len(found[0]):]); more != "" {
					// A part of what it holds.
					c.at += len([]rune(more))
					c.add(frag{text: string(gap)})
					return
				}
			}
			c.add(frag{kind: aVariable, text: found[1]})
			return
		}
		if next != 0 && strings.ContainsRune("@*#?!$_-0123456789", next) {
			c.at++
			c.add(frag{text: string(gap)})
			return
		}
		c.write('$')
	}
}

// ansi reads a `$'...'`, whose escapes are characters.
func (c *cutter) ansi() {
	c.begun, c.quoted = true, true
	for ; c.at < len(c.text) && c.text[c.at] != '\''; c.at++ {
		r := c.text[c.at]
		if r != '\\' {
			c.write(r)
			continue
		}
		c.at++
		if code := ansiCode.FindString(c.rest()); code != "" {
			digits, base := code, 8
			if code[0] > '7' {
				digits, base = code[1:], 16
			}
			value, _ := strconv.ParseInt(digits, base, 32)
			c.write(rune(value))
			c.at += len(code) - 1
			continue
		}
		switch next := c.peek(0); next {
		case 'n', 't', 'r':
			c.write(' ')
		case 'c':
			// A control character.
			c.at++
		case 'a', 'b', 'e', 'E', 'f', 'v':
			c.write('\a')
		default:
			c.write(next)
		}
	}
	if c.at >= len(c.text) {
		c.out.broken = true
	}
}

// ticks reads a command between backticks.
func (c *cutter) ticks() {
	var inner strings.Builder
	for c.at++; c.at < len(c.text) && c.text[c.at] != '`'; c.at++ {
		if c.text[c.at] == '\\' && strings.ContainsRune("`\\$", c.peek(1)) {
			c.at++
		}
		inner.WriteRune(c.text[c.at])
	}
	if c.at >= len(c.text) {
		c.out.broken = true
	}
	c.add(frag{kind: anOutput, text: inner.String()})
}

// cmdVariable reads a cmd variable at a `%` or a `!`, if there is one.
func (c *cutter) cmdVariable(r rune) bool {
	rest := c.rest()
	found := percent.FindStringSubmatch(rest)
	if r == '!' {
		found = bang.FindStringSubmatch(rest)
	}
	if found != nil {
		c.at += len([]rune(found[0])) - 1
		if found[2] != "" {
			c.add(frag{text: string(gap)})
		} else {
			c.add(frag{kind: aVariable, text: found[1]})
		}
		return true
	}
	if r == '%' && c.how == cmdShell {
		if letter := loopLetter.FindStringSubmatch(rest); letter != nil {
			c.at += len([]rune(letter[0])) - len([]rune(letter[1])) - 1
			c.add(frag{text: string(gap)})
			return true
		}
	}
	return false
}

func (c *cutter) single() {
	c.begun, c.quoted = true, true
	for c.at++; c.at < len(c.text); c.at++ {
		if c.text[c.at] == '\'' {
			if c.how != powerShell || c.peek(1) != '\'' {
				return
			}
			c.at++
		}
		c.write(c.text[c.at])
	}
	c.out.broken = true
}

func (c *cutter) double() {
	c.begun, c.quoted = true, true
	for c.at++; c.at < len(c.text); c.at++ {
		switch r := c.text[c.at]; {
		case r == '"':
			if c.how != powerShell || c.peek(1) != '"' {
				return
			}
			c.at++
			c.write('"')
		case r == '\\' && c.how == unixShell:
			switch next := c.peek(1); next {
			case '\n':
				c.at++
			case '$', '`', '"', '\\':
				c.at++
				c.write(next)
			default:
				c.write(r)
			}
		case r == '`' && c.how == unixShell:
			c.ticks()
		case r == '`' && c.how == powerShell:
			c.escaped()
		case r == '$' && c.how != cmdShell:
			c.dollar(true)
		case r == '%' || r == '!' && c.how == cmdShell:
			if !c.cmdVariable(r) {
				c.write(r)
			}
		default:
			c.write(r)
		}
	}
	c.out.broken = true
}

// escaped reads what follows PowerShell's backtick.
func (c *cutter) escaped() {
	c.at++
	switch r := c.peek(0); r {
	case 0, '\r', '\n':
	case 'n', 't', 'r':
		c.write(' ')
	default:
		c.write(r)
	}
}

// hereString reads PowerShell's `@'` and `@"`, which end at the start of a line.
func (c *cutter) hereString(quote rune) {
	c.begun, c.quoted = true, true
	c.word.here = quote
	end := strings.Index(string(c.text[c.at+2:]), "\n"+string(quote)+"@")
	if end < 0 {
		c.out.broken = true
		c.at += 1
		return
	}
	body := string(c.text[c.at+2:])[:end]
	c.at += 1 + len([]rune(body)) + 3
	if quote == '"' {
		c.out.inner = append(c.out.inner, outputsIn(body, powerShell)...)
	}
	for _, r := range body {
		c.write(r)
	}
}

// outputsIn are the commands whose output stands in a text that a shell fills in.
func outputsIn(text string, how shell) []string {
	c := &cutter{text: []rune(text), how: how}
	for ; c.at < len(c.text); c.at++ {
		switch r := c.text[c.at]; {
		case r == '\\' && how == unixShell:
			c.at++
		case r == '`' && how == unixShell:
			c.ticks()
		case r == '$':
			c.dollar(true)
		}
	}
	return c.out.inner
}

// heredocs reads the texts that were announced on the line that ends here.
func (c *cutter) heredocs() {
	for _, doc := range c.wait {
		var body []string
		found := false
		begin := min(c.at+1, len(c.text))
		last := begin
		for c.at+1 < len(c.text) {
			start := c.at + 1
			end := start
			for end < len(c.text) && c.text[end] != '\n' {
				end++
			}
			line := string(c.text[start:end])
			c.at = end
			if doc.tabs {
				line = strings.TrimLeft(line, "\t")
			}
			if strings.TrimSuffix(line, "\r") == doc.until {
				found = true
				break
			}
			body = append(body, line)
			last = end
		}
		text := strings.Join(body, "\n")
		if !doc.raw {
			c.out.inner = append(c.out.inner, outputsIn(text, unixShell)...)
		}
		if doc.step < len(c.out.steps) {
			c.out.steps[doc.step].input = append(c.out.steps[doc.step].input, text)
			c.out.steps[doc.step].bodies = append(c.out.steps[doc.step].bodies, span{begin, last, doc.raw, doc.mark})
		} else {
			c.out.notes = append(c.out.notes, text)
		}
		if !found {
			break
		}
	}
	c.wait = nil
}

// announce reads what follows a `<<`: the line that will end the text.
func (c *cutter) announce() {
	doc := heredoc{step: len(c.out.steps)}
	c.at += 2
	if c.peek(0) == '-' {
		doc.tabs = true
		c.at++
	}
	for c.peek(0) == ' ' || c.peek(0) == '\t' {
		c.at++
	}
	quote := rune(0)
	var until strings.Builder
	doc.mark[0] = c.at
	for ; c.at < len(c.text); c.at++ {
		r := c.text[c.at]
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				until.WriteRune(r)
			}
			continue
		}
		if r == '\'' || r == '"' {
			quote, doc.raw = r, true
			continue
		}
		if r == '\\' {
			doc.raw = true
			continue
		}
		if strings.ContainsRune(" \t\r\n;|&<>()", r) {
			break
		}
		until.WriteRune(r)
	}
	doc.mark[1] = c.at
	c.at--
	doc.until = until.String()
	c.wait = append(c.wait, doc)
	c.out.docs = true
}

func (c *cutter) run() {
	for ; c.at < len(c.text); c.at++ {
		r := c.text[c.at]
		if !c.begun {
			c.start = c.at
		}
		switch {
		case r == '\'' && c.how != cmdShell:
			c.single()
		case r == '"':
			c.double()
		case r == '@' && c.how == powerShell && !c.begun && (c.peek(1) == '\'' || c.peek(1) == '"') && (c.peek(2) == '\n' || c.peek(2) == '\r'):
			c.hereString(c.peek(1))
		case r == '$' && c.how != cmdShell:
			c.dollar(false)
		case r == '`' && c.how == unixShell:
			c.ticks()
		case r == '`' && c.how == powerShell:
			c.escaped()
		case r == '^' && c.how == cmdShell:
			if c.at++; c.at < len(c.text) && c.text[c.at] != '\n' {
				c.write(c.text[c.at])
			}
		case r == '\\' && c.how == unixShell:
			if c.at++; c.at < len(c.text) && c.text[c.at] != '\n' {
				c.write(c.text[c.at])
			}
		case r == '%' || r == '!' && c.how == cmdShell:
			if !c.cmdVariable(r) {
				c.write(r)
			}
		case r == '#' && !c.begun && c.how != cmdShell:
			from := c.at
			for c.at+1 < len(c.text) && c.text[c.at+1] != '\n' {
				c.at++
			}
			c.out.notes = append(c.out.notes, string(c.text[from+1:c.at+1]))
		case r == '\n':
			c.end(";")
			c.heredocs()
		case r == ' ' || r == '\t' || r == '\r':
			c.cut()
		case r == ';':
			c.end(";")
		case r == '&':
			switch {
			case c.peek(1) == '&':
				c.at++
				c.end("&&")
			case c.peek(1) == '>' && c.how != cmdShell:
				c.cut()
			default:
				c.end("&")
			}
		case r == '|':
			switch c.peek(1) {
			case '|':
				c.at++
				c.end("||")
			case '&':
				c.at++
				c.end("|")
			default:
				c.end("|")
			}
		case r == '<':
			switch {
			case c.starts("<<<") && c.how == unixShell:
				c.at += 2
				c.cut()
			case c.starts("<<") && c.how == unixShell:
				c.redirect()
				c.target = false
				c.announce()
			case c.starts("<<"):
				c.out.docs = true
				c.at++
				c.cut()
			case c.starts("<#") && c.how == powerShell:
				from := c.at + 2
				for c.at++; c.at < len(c.text) && !c.starts("#>"); c.at++ {
				}
				c.out.notes = append(c.out.notes, string(c.text[min(from, len(c.text)):min(max(from, c.at), len(c.text))]))
				c.at++
			default:
				c.redirect()
				if c.peek(1) == '&' || c.peek(1) == '>' {
					c.at++
				}
			}
		case r == '>':
			c.redirect()
			if c.peek(1) == '>' {
				c.at++
			}
			if c.peek(1) == '&' || c.peek(1) == '|' {
				c.at++
			}
		case r == '(':
			if last := c.lit.String(); c.how == unixShell && c.begun && last != "" && strings.ContainsAny(last[len(last)-1:], "?*+@!") {
				// One of several texts, any number of times.
				c.lit.Reset()
				c.lit.WriteString(last[:len(last)-1] + "*")
				c.at = c.matching(c.at+1, '(', ')')
				continue
			}
			c.end("(")
		case r == ')':
			c.end(")")
			if next := c.peek(1); next != 0 && !strings.ContainsRune(" \t\r\n;|&<>(),{}", next) {
				// What was in there, and more.
				c.write(gap)
			}
		case (r == '{' || r == '}') && c.how == powerShell:
			c.out.blocks = true
			c.end(";")
		default:
			c.write(r)
		}
	}
	c.end(";")
	c.heredocs()
	if len(c.out.steps) > 0 {
		if last := &c.out.steps[len(c.out.steps)-1]; len(last.words) == 0 && last.op == ";" && len(last.input) == 0 {
			c.out.steps = c.out.steps[:len(c.out.steps)-1]
		}
	}
}
