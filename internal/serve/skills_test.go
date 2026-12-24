package serve

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Zansuken/mimamori-agent/internal/drive"
)

func TestParseSkillsCommands(t *testing.T) {
	for name, want := range map[string]Command{
		"skills-list": {Type: "skills-list", ID: commandUUID, Project: "prj_8c1d2e3f4a5b", Agent: drive.AgentClaude},
		"skills-list-thread": {Type: "skills-list", ID: commandUUID, Project: "prj_8c1d2e3f4a5b", Agent: drive.AgentCodex,
			Thread: "0b8a7c6d-5e4f-4a3b-8c2d-1e0f9a8b7c6d"},
	} {
		raw, err := os.ReadFile(filepath.Join(contract, "runner-commands", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		got, err := ParseCommand(string(raw))
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
}

func TestSkillsAnswersMatchTheContract(t *testing.T) {
	list := []drive.Skill{{Name: "compact", Description: "Free up context by summarizing the conversation so far"},
		{Name: "review-api:check", Description: "Review an endpoint before it ships"}, {Name: "release.notes_v2"}}
	none := []drive.Skill{}
	for name, message := range map[string]any{
		"skills":        SkillsListed{Type: "skills", Command: commandUUID, Skills: &list},
		"skills-none":   SkillsListed{Type: "skills", Command: commandUUID, Skills: &none},
		"skills-failed": SkillsListed{Type: "skills", Command: commandUUID, Failure: drive.SkillsNotInstalled},
	} {
		got, err := json.Marshal(message)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Join(contract, "runner", name+".expected.json"))
		if err != nil {
			t.Fatal(err)
		}
		var a, b any
		if json.Unmarshal(got, &a) != nil || json.Unmarshal(raw, &b) != nil || !reflect.DeepEqual(a, b) {
			t.Errorf("%s: %s", name, got)
		}
	}
}

// Only a linked project's skills, and the member's, leave: by name and one line, never a path or a file's content, and
// none of it is logged (decision 0111).
func TestSkillsAreListedOverTheChannel(t *testing.T) {
	h := newHarness(t, "mimr_one")
	h.stopAfter = 1
	// Only looked for: agy is never started to list skills.
	h.claude = os.Executable
	skill := func(folder, name, description string) {
		path := filepath.Join(h.home, folder, ".agents", "skills", name, "SKILL.md")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		content := "---\nname: " + name + "\ndescription: " + description + "\n---\nPRIVATE-CONTENT\n"
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	skill("code/api", "check", "PRIVATE-DESCRIPTION")
	skill("code/web", "unlinked-skill", "Of a folder that is not linked.")
	skill("", "mine", "Reads "+filepath.ToSlash(h.home)+"/notes first.")
	var logs []string
	h.log = func(line string) { logs = append(logs, line) }
	conn := newFakeConn()
	ask := func(more string) {
		conn.reads <- readResult{text: `{"type":"skills-list","command":"` + commandUUID + `","agent":"antigravity",` + more + `}`}
	}
	listed := `{"type":"skills","command":"` + commandUUID + `","skills":[{"name":"check","description":"PRIVATE-DESCRIPTION"},` +
		`{"name":"mine","description":""}]}`
	refused := `{"type":"skills","command":"` + commandUUID + `","failure":"not-linked"}`
	h.next = func(n int) (Conn, int, error) {
		if n != 1 {
			return nil, 0, errors.New("down")
		}
		go func() {
			conn.reads <- readResult{text: `{"type":"links","links":[{"project":"prj_1","path":"~/code/api"}]}`}
			ask(`"project":"prj_1"`)
			waitFor(t, func() bool { return countPrefix(conn.wrote(), listed) == 1 })
			ask(`"project":"prj_other"`)
			waitFor(t, func() bool { return countPrefix(conn.wrote(), refused) == 1 })
			conn.reads <- readResult{err: errors.New("network gone")}
		}()
		return conn, 0, nil
	}
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
	var answers []string
	for _, message := range conn.wrote() {
		if strings.HasPrefix(message, `{"type":"skills"`) {
			answers = append(answers, message)
		}
	}
	if len(answers) != 2 || countPrefix(conn.wrote(), `{"type":"thread-confirm"`) != 0 {
		t.Errorf("wrote %q", conn.wrote())
	}
	for _, private := range []string{"unlinked-skill", "PRIVATE-CONTENT", "code/api", "SKILL.md", filepath.ToSlash(h.home)} {
		if strings.Contains(strings.Join(answers, "\n"), private) {
			t.Errorf("sent %s: %q", private, answers)
		}
	}
	for _, line := range logs {
		if strings.Contains(line, "PRIVATE") || strings.Contains(line, "check") {
			t.Errorf("logged %q", line)
		}
	}
}
