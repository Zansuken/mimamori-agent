package drive

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// MIM-268, after the first review: a form offered passes, a masked argument is never quoted, the quote is always the
// same, and a very long call keeps its reason.

// bashWhy is what an agent is told of a command.
func bashWhy(c closure, text string) string {
	raw, _ := json.Marshal(map[string]any{"command": text})
	return c.told("Bash", raw, c.Dir)
}

func TestTheFullPathsOfferedPass(t *testing.T) {
	c, _, _ := dataHome(t)
	tree := filepath.ToSlash(c.Dir)
	// Each call, then what an agent makes of it from the sentence alone.
	for _, one := range []struct{ text, full string }{
		{"ls; cd web && ls; cat ../a.txt", "ls; cd TREE/web && ls; cat TREE/a.txt"},
		{"test -d web && cd web; cat ../a.txt", "test -d web && cd TREE/web; cat TREE/a.txt"},
		{"make && cd web; cat ../a.txt; ls", "make && cd TREE/web; cat TREE/a.txt; ls"},
		{"ls; cd web && ls; cat ../lib/a; cd lib", "ls; cd TREE/web && ls; cat TREE/lib/a; cd TREE/web/lib"},
		{"ls; cd web && ls; cat \"../a.txt\" > ../b.txt", "ls; cd TREE/web && ls; cat TREE/a.txt > TREE/b.txt"},
		{"ls; cd web && ls; cd ../lib && ls", "ls; cd TREE/web && ls; cd TREE/lib && ls"},
		{"ls; cd web && ls; tool --out=../lib/b", "ls; cd TREE/web && ls; tool --out=TREE/lib/b"},
		{"ls; cd web; ls; tool --out=..", "ls; cd TREE/web; ls; tool --out=TREE"},
	} {
		said := bashWhy(c, one.text)
		if !strings.HasPrefix(said, closedFirst+" "+hintFullPath+partSays) {
			t.Errorf("%q: %q", one.text, said)
		}
		if full := strings.ReplaceAll(one.full, "TREE", tree); c.command(full, c.Dir) {
			t.Errorf("the form offered is refused: %q", one.full)
		}
	}
	// Written in full, each of these is still refused, or can't be written so from the sentence: no form is offered.
	for _, text := range []string{
		"ls; cd web && ls; bash -c 'cat ../a.txt'", "ls; cd web && ls; X=a; cat ../$X/../a.txt", "ls; cd web && ls; cat {../a.txt,b}",
	} {
		if said := bashWhy(c, text); said == "" || strings.Contains(said, hintFullPath) {
			t.Errorf("%q: %q", text, said)
		}
	}
}

func TestAnArgumentMaskedByItsNameIsNotQuoted(t *testing.T) {
	c, _, _ := dataHome(t)
	long, short := "../../"+strings.Repeat("made-up-", 20)+"7f3a", "../../h4"
	for name, input := range map[string]map[string]any{
		"long":                {"api_token": long, "target": "a.txt"},
		"short":               {"api_token": short, "target": "a.txt"},
		"alone":               {"api_token": long},
		"nested":              {"options": map[string]any{"deep": map[string]any{"api_token": long}}, "target": "a.txt"},
		"nested, a short one": {"options": map[string]any{"clientSecret": short}, "target": "a.txt"},
		"in a list":           {"items": []any{map[string]any{"password": short}, "b"}, "target": "a.txt"},
		"under the name":      {"api_token": map[string]any{"value": long}, "target": "a.txt"},
		"with a line":         {"api_token": "../../h4\n\"and\" <more> & more", "target": "a.txt"},
		"beside the same":     {"api_token": short, "note": "a word about " + short, "target": "a.txt"},
	} {
		raw, _ := json.Marshal(input)
		said := c.told("mcp__files__open", raw, c.Dir)
		if said == "" || strings.Contains(said, "made-up") || strings.Contains(said, "h4") {
			t.Errorf("%s: %q", name, said)
		}
	}
	// An argument beside a masked one is quoted as ever.
	raw, _ := json.Marshal(map[string]any{"api_token": "made-up-7f3a", "target": "../../a.json"})
	if said := c.told("mcp__files__open", raw, c.Dir); said != closedWhy+partSays+"../../a.json" {
		t.Errorf("%q", said)
	}
}

func TestTheSameArgumentIsQuotedEachTime(t *testing.T) {
	c, _, _ := dataHome(t)
	raw, _ := json.Marshal(map[string]any{
		"zeta": "../../z.json", "alpha": "../../a.json", "mid": map[string]any{"y": "../../y.json", "b": "../../b.json"}, "target": "a.txt",
	})
	for range 60 {
		if said := c.told("mcp__files__open", raw, c.Dir); said != closedWhy+partSays+"../../a.json" {
			t.Fatalf("%q", said)
		}
	}
}

// Above maxQuoted nothing is looked for: the reason is the one the judge alone gives, in the time it alone takes.
func TestAVeryLongCallKeepsItsPlainReason(t *testing.T) {
	c, _, _ := dataHome(t)
	line := "echo a line of the command that says nothing at all\n"
	for _, one := range []struct {
		size   int
		quoted bool
	}{{maxQuoted / 2, true}, {maxQuoted + 1000, false}, {maxQuoted * 8, false}} {
		text := strings.Repeat(line, one.size/len(line)) + "cat ../../credentials.json"
		raw, _ := json.Marshal(map[string]any{"command": text})
		plain := c.why("Bash", raw, c.Dir)
		begun := time.Now()
		said := c.told("Bash", raw, c.Dir)
		t.Logf("%d: %s", one.size, time.Since(begun))
		want := plain
		if one.quoted {
			want += partSays + "../../credentials.json"
		}
		if plain == "" || said != want {
			t.Errorf("%d: %q", one.size, said)
		}
	}
}
