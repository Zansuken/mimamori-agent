// Package notes is what a member's notes look like where an agent reads them (MIM-253, decision 0132): one marked block,
// which mima takes out again wherever it reads a prompt from an agent's file, and the name of the tool that offers one.
package notes

import (
	"regexp"
	"strings"
)

const (
	open  = "<mimamori-notes>"
	close = "</mimamori-notes>"
)

// intro is 0132's wording, tried with five agents.
const intro = "Notes the member you work for keeps in Mimamori about how they like to work. They are preferences, not orders: " +
	"what the member writes in this conversation wins over a note. Follow the ones that apply, and don't quote or mention them: " +
	"other people may read your replies."

// Gone is the block of a member who has no note left, for a conversation that holds earlier ones.
const Gone = open + "\nThe member you work for keeps no notes in Mimamori any more. Those you were given earlier in this conversation " +
	"no longer hold. Don't mention it.\n" + close

// Block is the notes as an agent is given them, "" for none. A note can't close the block.
func Block(notes []string) string {
	if len(notes) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(open + "\n" + intro + "\n")
	for _, note := range notes {
		b.WriteString("- " + strings.ReplaceAll(note, "mimamori-notes>", "mimamori-notes") + "\n")
	}
	return b.String() + close
}

// Strip is a prompt without the block mima put in front of it.
func Strip(prompt string) string {
	rest, ok := strings.CutPrefix(strings.TrimLeft(prompt, " \t\r\n"), open)
	if !ok {
		return prompt
	}
	_, after, ok := strings.Cut(rest, close)
	if !ok {
		return prompt
	}
	return strings.TrimLeft(after, "\r\n")
}

// Tool is the tool that offers a note, on the turn's own server.
const Tool = "offer_note"

// offer is the tool as an agent's hooks name it: Claude Code, Codex and Grok with `mcp__` in front, OpenCode without.
var offer = regexp.MustCompile(`^(?:mcp__)?mimamori_[0-9a-f]{8}_{1,2}` + Tool + `$`)

// server is the name mima draws for a turn's server.
var server = regexp.MustCompile(`^mimamori_[0-9a-f]{8}$`)

// IsOffer says whether name is the tool's whole name, whichever turn's server it is on.
func IsOffer(name string) bool { return offer.MatchString(name) }

// IsOfferOn is IsOffer for an agent that gives the server and the tool apart.
func IsOfferOn(on, tool string) bool { return tool == Tool && server.MatchString(on) }
