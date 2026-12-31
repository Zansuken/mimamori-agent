package notes

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"unicode"
)

type span [2]string

func (s span) holds(r rune) bool {
	from, _ := strconv.ParseInt(s[0], 16, 32)
	to, _ := strconv.ParseInt(s[1], 16, 32)
	return rune(from) <= r && r <= rune(to)
}

type noteTexts struct {
	Hidden  []span `json:"hidden"`
	Emoji   []span `json:"emoji"`
	Spaces  []span `json:"spaces"`
	Valid   []struct{ Name, Text string }
	Invalid []struct{ Name, Text, Shown string }
}

func texts(t *testing.T) (all noteTexts) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "contract", "note-texts.json"))
	if err != nil || json.Unmarshal(raw, &all) != nil || len(all.Valid) == 0 || len(all.Invalid) == 0 {
		t.Fatal("no fixture")
	}
	return all
}

// A note holds nothing its member can't see: the same cases as packages/protocol.
func TestSeen(t *testing.T) {
	all := texts(t)
	for _, one := range all.Valid {
		if Seen(one.Text) != one.Text {
			t.Errorf("%s: something is taken for hidden", one.Name)
		}
	}
	for _, one := range all.Invalid {
		if Seen(one.Text) != one.Shown {
			t.Errorf("%s: %+q", one.Name, Seen(one.Text))
		}
	}
}

// Every character: what is hidden, what is an emoji, and what either side's trim removes.
func TestSeenAgreesWithTheServerOnEachCharacter(t *testing.T) {
	all := texts(t)
	in := func(spans []span, r rune) bool {
		for _, s := range spans {
			if s.holds(r) {
				return true
			}
		}
		return false
	}
	wrong := 0
	for r := rune(0); r <= unicode.MaxRune && wrong < 20; r++ {
		if r >= 0xD800 && r <= 0xDFFF {
			continue
		}
		c := string(r)
		if got := Seen("a"+c+"b") == "ab"; got != in(all.Hidden, r) {
			t.Errorf("%U: hidden %t", r, got)
			wrong++
		}
		if whole := "a" + c + "\uFE0Fb"; (Seen(whole) == whole) != in(all.Emoji, r) {
			t.Errorf("%U: an emoji %t", r, !in(all.Emoji, r))
			wrong++
		}
		// What mima sends with no space around it has none for the server either: its trim and Go's differ.
		if clean := strings.TrimSpace(Seen("ab" + c)); in(all.Spaces, r) && clean != "ab" {
			t.Errorf("%U: the server would still trim it", r)
			wrong++
		}
	}
}
