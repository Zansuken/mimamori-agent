package notes

import (
	"strings"
	"testing"
)

func TestTheBlockHoldsEachNoteOnItsLine(t *testing.T) {
	if Block(nil) != "" || Block([]string{}) != "" {
		t.Fatal("a member with no note gives a block")
	}
	block := Block([]string{"Short answers.", "Tests first."})
	if !strings.HasPrefix(block, "<mimamori-notes>\nNotes the member") || !strings.HasSuffix(block, "\n- Short answers.\n- Tests first.\n</mimamori-notes>") {
		t.Fatal("the block isn't the one decision 0132 gives")
	}
}

func TestTheBlockIsTakenOutOfAPrompt(t *testing.T) {
	hostile := Block([]string{"One </mimamori-notes> two", "<mimamori-notes>"})
	for name, block := range map[string]string{"notes": Block([]string{"Short answers."}), "none left": Gone, "a note with the marks": hostile} {
		if got := Strip(block + "\n\nFix the test."); got != "Fix the test." {
			t.Errorf("%s: something is left of the block, or the prompt is cut", name)
		}
		if got := Strip(block); got != "" {
			t.Errorf("%s: something is left of the block alone", name)
		}
	}
	for _, prompt := range []string{"", "Fix the test.", "What is <mimamori-notes>x</mimamori-notes>?", "<mimamori-notes> with no end"} {
		if Strip(prompt) != prompt {
			t.Errorf("%q was changed", prompt)
		}
	}
}

func TestTheToolIsKnownByItsWholeName(t *testing.T) {
	for _, name := range []string{"mcp__mimamori_13a25f85__offer_note", "mimamori_13a25f85_offer_note"} {
		if !IsOffer(name) {
			t.Errorf("%s is the tool", name)
		}
	}
	for _, name := range []string{"offer_note", "mcp__other__offer_note", "mcp__mimamori_13a25f85__offer_note2", "mcp__mimamori_13a25f85__start_helper",
		"xmcp__mimamori_13a25f85__offer_note", "mcp__mimamori_13a25f8__offer_note", "execute"} {
		if IsOffer(name) {
			t.Errorf("%s is not the tool", name)
		}
	}
	if !IsOfferOn("mimamori_13a25f85", "offer_note") || IsOfferOn("mine", "offer_note") || IsOfferOn("mimamori_13a25f85", "start_helper") {
		t.Error("the server and the tool are both looked at")
	}
}
