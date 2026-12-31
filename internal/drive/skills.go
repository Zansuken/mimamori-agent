package drive

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/mask"
)

// The commands and skills of an agent, for the composer's menu (MIM-139, decision 0111). Read when the member opens it:
// their names and one line of what each does, never a path or a skill's content. Nothing here opens a session, runs a
// hook or calls a model.

// The limits of a list (packages/protocol skills.ts).
const (
	MaxSkills           = 100
	maxSkillName        = 100
	maxSkillDescription = 150
)

// Why a machine has no list.
const (
	SkillsNotInstalled = "not-installed"
	SkillsFailed       = "failed"
)

// The bounds of what is read of a skill's file and of a folder of them.
const (
	maxFrontMatter  = 16 << 10
	maxSkillFiles   = 500
	maxCommandDepth = 6
)

// Skill is an entry of the menu.
type Skill struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// Where an entry comes from, which orders the list.
const (
	fromAgent = iota // compacting
	fromProject
	fromMember
	fromPlugin
	fromElsewhere // synced from the account, or set by an organisation
)

type listed struct {
	name, description string
	from              int
}

const compactDescription = "Summarize the conversation so far to free up context"

var (
	skillName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]*$`)
	// What makes a description quote a path of a machine. It errs on the side of leaving one out: a route such as
	// /api/users reads as a path too.
	machinePaths = []*regexp.Regexp{
		// A drive's, not the "s:/" that ends a URL's scheme.
		regexp.MustCompile(`(?:^|[^A-Za-z0-9])[A-Za-z]:[\\/]`),
		// A file's address.
		regexp.MustCompile(`(?i)\bfile:[\\/]`),
		// A network share's.
		regexp.MustCompile(`\\\\[A-Za-z0-9._$?-]`),
		// A home folder, or a variable that holds a folder.
		regexp.MustCompile(`~[A-Za-z0-9._-]*[\\/]`),
		regexp.MustCompile(`(?i)\$(?:env:[a-z_]+|\{?(?:home|userprofile|appdata|localappdata)\b)|%[a-z_][a-z0-9_()]*%[\\/]`),
		// From the root, two parts or more, or one of the usual first ones.
		regexp.MustCompile("(?:^|[\\s\"'`(\\[{=:,<>|*])/[^\\s/\\\\\"'`]+/[^\\s]"),
		regexp.MustCompile("(?:^|[\\s\"'`(\\[{=:,<>|*])/(?:etc|home|Users|var|tmp|opt|usr|root|mnt|srv|private|Volumes)(?:$|[/\\s\"'`).,;:!?\\]}])"),
		regexp.MustCompile("(?:^|[\\s\"'`(\\[{=:,<>|*])\\\\(?i:users|home|windows|program)"),
	}
)

// Skills are the commands and skills an agent has in a linked folder, path as it was linked and dir where it is. A
// thread of that folder and agent decides where they are read, its worktree, and whether it can compact. A failure is
// a code, with no list.
func (m *Manager) Skills(ctx context.Context, agent, path, dir, thread string) ([]Skill, string) {
	linked, session := dir, false
	m.mu.Lock()
	if t, ok := m.threads[thread]; ok && t.state.Path == path && cmp.Or(t.state.Agent, AgentClaude) == agent {
		if agent == AgentClaude {
			session = t.state.Started
		} else {
			session = t.state.Session != ""
		}
		if t.state.Worktree && t.state.Dir != "" && isDir(t.state.Dir) {
			dir = t.state.Dir
		}
	}
	m.mu.Unlock()
	var found []listed
	var failure string
	switch agent {
	case AgentClaude:
		found, failure = m.claudeSkills(ctx, dir, session)
	case AgentCodex:
		found, failure = m.codexSkills(ctx, dir, session)
	case AgentAntigravity:
		found, failure = m.antigravitySkills(dir, session)
	default:
		return nil, SkillsFailed
	}
	if failure != "" {
		return nil, failure
	}
	return finish(found, []string{m.opts.Home, linked, dir}), ""
}

// finish orders what was found, keeps one entry per name, and cleans what leaves. private are folders no description
// may quote.
func finish(found []listed, private []string) []Skill {
	slices.SortStableFunc(found, func(a, b listed) int {
		return cmp.Or(cmp.Compare(a.from, b.from), cmp.Compare(a.name, b.name))
	})
	skills, seen := []Skill{}, map[string]bool{}
	for _, entry := range found {
		if len(skills) == MaxSkills {
			break
		}
		skill, ok := skillOf(entry.name, entry.description, private)
		if !ok || seen[skill.Name] {
			continue
		}
		seen[skill.Name] = true
		skills = append(skills, skill)
	}
	return skills
}

// skillOf is an entry as it may leave. A name the menu could not send as written, or that the masker would change, is
// not listed. A description is one line, masked and cut, and left out whole when it quotes a path.
func skillOf(name, description string, private []string) (Skill, bool) {
	if len(name) > maxSkillName || !skillName.MatchString(name) || mask.Text(name) != name {
		return Skill{}, false
	}
	line := strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case unicode.In(r, unicode.Cc, unicode.Cf, unicode.Co, unicode.Cs, unicode.Noncharacter_Code_Point):
			return -1
		}
		return r
	}, description)
	line = strings.Join(strings.Fields(line), " ")
	if quotesAPath(line, private) {
		line = ""
	}
	return Skill{Name: name, Description: cut(mask.Text(line), maxSkillDescription)}, true
}

func quotesAPath(line string, private []string) bool {
	if slices.ContainsFunc(machinePaths, func(path *regexp.Regexp) bool { return path.MatchString(line) }) {
		return true
	}
	slashed := func(s string) string { return strings.ToLower(strings.ReplaceAll(s, `\`, "/")) }
	text := slashed(line)
	return slices.ContainsFunc(private, func(folder string) bool {
		folder = strings.TrimRight(slashed(folder), "/")
		return len(folder) > 3 && strings.Contains(text, folder)
	})
}

// claudeSkills asks a `claude` with no prompt, from a folder of mima's own and with the project only added: it then
// lists the project's skills and reads none of its settings, so no hook, key helper or server of the project's runs.
func (m *Manager) claudeSkills(ctx context.Context, dir string, compact bool) ([]listed, string) {
	path, err := m.opts.Claude()
	if err != nil {
		return nil, SkillsNotInstalled
	}
	add := []string{"--add-dir", dir}
	// A script is run by the shell, which would read these of a folder's name as its own: the project is then left out.
	if ext := strings.ToLower(filepath.Ext(path)); (ext == ".cmd" || ext == ".bat") && strings.ContainsAny(dir, `&|<>^%!"`) {
		add = nil
	}
	var commands []struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Source      string `json:"source"`
		Builtin     bool   `json:"builtin"`
		Ending      string `json:"descriptionEnding"`
	}
	answered := false
	for line := range strings.SplitSeq(string(askClaude(ctx, m.opts.Home, path, add...)), "\n") {
		var answer struct {
			Type     string `json:"type"`
			Response struct {
				Response struct {
					Commands json.RawMessage `json:"commands"`
				} `json:"response"`
			} `json:"response"`
		}
		if json.Unmarshal([]byte(line), &answer) != nil || answer.Type != "control_response" {
			continue
		}
		if json.Unmarshal(answer.Response.Response.Commands, &commands) == nil {
			answered = true
		}
	}
	if !answered {
		return nil, SkillsFailed
	}
	// Claude Code follows links out of the folder: what the project may list is what is truly in it.
	inside, leadsOut := claudeProject(dir)
	found := []listed{}
	for _, c := range commands {
		entry := listed{name: c.Name, description: strings.TrimSuffix(c.Description, c.Ending), from: fromPlugin}
		switch {
		case c.Builtin:
			// Of its own commands, only compacting: the others clear, change the mode or draw a screen.
			if c.Name != "compact" || !compact {
				continue
			}
			entry.from = fromAgent
		case c.Source == "project":
			if !inside[c.Name] {
				continue
			}
			entry.from = fromProject
			if leadsOut {
				entry.description = ""
			}
		case c.Source == "user":
			entry.from = fromMember
		case c.Source == "synced":
			entry.from = fromElsewhere
		}
		found = append(found, entry)
	}
	return found, ""
}

// claudeProject says which names a project's own `.claude` gives of the files that are in the folder, and whether any
// of them leads out of it.
func claudeProject(dir string) (names map[string]bool, leadsOut bool) {
	names = map[string]bool{}
	read := 0
	// take notes a file's names, of the folder or not.
	take := func(file, name string) {
		if _, err := os.Stat(file); err != nil {
			return
		}
		if read++; read > maxSkillFiles || !inFolder(dir, file) {
			leadsOut = true
			return
		}
		names[name] = true
		if front, _, ok := frontMatter(file); ok && front != "" {
			names[front] = true
		}
	}
	skills := filepath.Join(dir, ".claude", "skills")
	entries, _ := os.ReadDir(skills)
	for _, entry := range entries {
		take(filepath.Join(skills, entry.Name(), "SKILL.md"), entry.Name())
	}
	var walk func(folder, prefix string, depth int)
	walk = func(folder, prefix string, depth int) {
		entries, _ := os.ReadDir(folder)
		for _, entry := range entries {
			path := filepath.Join(folder, entry.Name())
			// Stat follows links, which the walk of the standard library does not.
			info, err := os.Stat(path)
			switch {
			case err != nil:
			case read > maxSkillFiles || depth > maxCommandDepth || !inFolder(dir, path):
				leadsOut = true
			case info.IsDir():
				read++
				walk(path, prefix+entry.Name()+":", depth+1)
			case strings.HasSuffix(entry.Name(), ".md"):
				take(path, prefix+strings.TrimSuffix(entry.Name(), ".md"))
			}
		}
	}
	walk(filepath.Join(dir, ".claude", "commands"), "", 0)
	return names, leadsOut
}

// codexSkills asks Codex's app server for the folder's skills, with no thread: it then starts no server of the
// project's and trusts no folder.
func (m *Manager) codexSkills(ctx context.Context, dir string, compact bool) ([]listed, string) {
	path, err := m.opts.Codex()
	if err != nil {
		return nil, SkillsNotInstalled
	}
	own := filepath.Join(credentials.Dir(m.opts.Home), "agents")
	if os.MkdirAll(own, 0o700) != nil {
		return nil, SkillsFailed
	}
	client, stop, err := codexServer(path, own)
	if err != nil {
		return nil, SkillsFailed
	}
	defer stop()
	var list struct {
		Data []struct {
			Skills []struct {
				Name        string `json:"name"`
				Description string `json:"description"`
				Short       string `json:"shortDescription"`
				Scope       string `json:"scope"`
				Path        string `json:"path"`
				Enabled     bool   `json:"enabled"`
			} `json:"skills"`
		} `json:"data"`
	}
	if openCodex(ctx, client) != nil || setupCall(ctx, client, "skills/list", map[string]any{"cwds": []string{dir}}, &list) != nil {
		return nil, SkillsFailed
	}
	found := []listed{}
	for _, of := range list.Data {
		for _, skill := range of.Skills {
			entry := listed{name: skill.Name, description: cmp.Or(skill.Short, skill.Description), from: fromMember}
			switch {
			case !skill.Enabled || skill.Scope == "system":
				continue
			case skill.Scope == "repo":
				// Codex also reads the repository above a linked subfolder, and follows links out.
				if !inFolder(dir, skill.Path) {
					continue
				}
				entry.from = fromProject
			case skill.Scope != "user":
				entry.from = fromElsewhere
			}
			found = append(found, entry)
		}
	}
	if compact {
		found = append(found, listed{"compact", compactDescription, fromAgent})
	}
	return found, ""
}

// antigravityOwn are agy's own commands: a skill of one of these names would not be what runs.
var antigravityOwn = []string{"goal", "compact", "schedule", "browser", "plan", "learn", "usage", "swarm"}

// antigravitySkills reads agy's skill folders: agy says its list only in a session, which it keeps.
func (m *Manager) antigravitySkills(dir string, compact bool) ([]listed, string) {
	if _, err := m.opts.Antigravity(); err != nil {
		return nil, SkillsNotInstalled
	}
	found, read := []listed{}, 0
	// scan adds the skills of a folder of them whose file is truly in one of within.
	scan := func(folder string, from int, within ...string) {
		entries, _ := os.ReadDir(folder)
		for _, entry := range entries {
			file := filepath.Join(folder, entry.Name(), "SKILL.md")
			if read++; read > maxSkillFiles || !slices.ContainsFunc(within, func(root string) bool { return inFolder(root, file) }) {
				continue
			}
			name, description, ok := frontMatter(file)
			if name = cmp.Or(name, entry.Name()); ok && !slices.Contains(antigravityOwn, name) {
				found = append(found, listed{name, description, from})
			}
		}
	}
	for _, own := range []string{".agents", ".agent", "_agents", "_agent"} {
		scan(filepath.Join(dir, own, "skills"), fromProject, dir)
	}
	shared, gemini := filepath.Join(m.opts.Home, ".agents"), filepath.Join(m.opts.Home, ".gemini")
	scan(filepath.Join(shared, "skills"), fromMember, shared, gemini)
	scan(filepath.Join(gemini, "config", "skills"), fromMember, shared, gemini)
	plugins := filepath.Join(gemini, "config", "plugins")
	installed, _ := os.ReadDir(plugins)
	for _, plugin := range installed {
		scan(filepath.Join(plugins, plugin.Name(), "skills"), fromPlugin, shared, gemini)
	}
	if compact {
		found = append(found, listed{"compact", compactDescription, fromAgent})
	}
	return found, ""
}

// frontMatter reads the name and description at the head of a skill's file, and nothing of what follows. ok is false
// for a file that has no such head, or one longer than what is read.
func frontMatter(file string) (name, description string, ok bool) {
	f, err := os.Open(file)
	if err != nil {
		return "", "", false
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, maxFrontMatter))
	if err != nil {
		return "", "", false
	}
	return headSays(string(raw))
}

// headSays reads them from the text of a file.
func headSays(raw string) (name, description string, ok bool) {
	lines := strings.Split(strings.ReplaceAll(strings.TrimPrefix(raw, "\ufeff"), "\r\n", "\n"), "\n")
	fence := func(line string) bool { return strings.TrimRight(line, " \t") == "---" }
	if !fence(lines[0]) {
		return "", "", false
	}
	end := slices.IndexFunc(lines[1:], fence) + 1
	if end == 0 {
		return "", "", false
	}
	for i := 1; i < end; i++ {
		key, value, found := strings.Cut(lines[i], ":")
		if !found || (key != "name" && key != "description") {
			continue
		}
		value = strings.TrimSpace(value)
		// The lines indented under a key go on with its value.
		following := []string{}
		for j := i + 1; j < end && (lines[j] == "" || strings.HasPrefix(lines[j], " ") || strings.HasPrefix(lines[j], "\t")); j++ {
			following = append(following, strings.TrimSpace(lines[j]))
		}
		switch {
		case strings.HasPrefix(value, "|") || strings.HasPrefix(value, ">"):
			value = strings.Join(following, " ")
		case strings.HasPrefix(value, `"`):
			if said, err := strconv.Unquote(value); err == nil {
				value = said
			} else {
				value = strings.Trim(value, `"`)
			}
		case strings.HasPrefix(value, "'"):
			value = strings.ReplaceAll(strings.TrimSuffix(value[1:], "'"), "''", "'")
		default:
			value = strings.Join(append([]string{value}, following...), " ")
		}
		if value = strings.TrimSpace(value); key == "name" {
			name = value
		} else {
			description = value
		}
	}
	return name, description, true
}

// inFolder says whether file is truly in root, once the links of both are followed.
func inFolder(root, file string) bool {
	top, err := trueFile(root)
	if err != nil {
		return false
	}
	real, err := trueFile(file)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(top, real)
	return err == nil && filepath.IsLocal(rel)
}

// trueFile is where name really is, its symbolic links and Windows junctions followed: the standard library's
// EvalSymlinks leaves junctions as they are.
func trueFile(name string) (string, error) {
	name, err := filepath.Abs(name)
	if err != nil {
		return "", err
	}
	separator := string(filepath.Separator)
	// split is a whole path's root and the parts under it.
	split := func(path string) (string, []string) {
		volume := filepath.VolumeName(path)
		return volume + separator, strings.FieldsFunc(path[len(volume):], func(r rune) bool { return r < 128 && os.IsPathSeparator(uint8(r)) })
	}
	done, parts := split(name)
	for hops := 0; len(parts) > 0; {
		next := filepath.Join(done, parts[0])
		parts = parts[1:]
		info, err := os.Lstat(next)
		if err != nil {
			return "", err
		}
		if info.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0 {
			done = next
			continue
		}
		target, err := os.Readlink(next)
		if err != nil {
			// A file of another kind of reparse point, such as one a cloud drive keeps: it is where it says.
			if info.Mode()&os.ModeSymlink != 0 {
				return "", err
			}
			done = next
			continue
		}
		if hops++; hops > 40 {
			return "", errors.New("too many links")
		}
		switch {
		case filepath.IsAbs(target):
		case target != "" && os.IsPathSeparator(target[0]):
			target = filepath.VolumeName(done) + target
		default:
			target = filepath.Join(done, target)
		}
		root, under := split(target)
		done, parts = root, append(under, parts...)
	}
	return done, nil
}

// askClaude gives a `claude` an `initialize` and nothing more, from a folder of mima's own, and returns what it says.
// It runs no hook and keeps no session.
func askClaude(ctx context.Context, home, path string, more ...string) []byte {
	dir := filepath.Join(credentials.Dir(home), "agents")
	if os.MkdirAll(dir, 0o700) != nil {
		return nil
	}
	// A file, not an argument: `claude` may be a script that would mangle the quotes of one.
	settings := filepath.Join(dir, "claude-probe.json")
	said := map[string]any{"disableAllHooks": true}
	withoutMemory(said)
	raw, _ := json.Marshal(said)
	if os.WriteFile(settings, raw, 0o600) != nil {
		return nil
	}
	cmd := exec.CommandContext(ctx, path, append([]string{"--print", "--input-format", "stream-json", "--output-format",
		"stream-json", "--verbose", "--no-session-persistence", "--strict-mcp-config", "--settings", settings}, more...)...)
	cmd.Dir, cmd.Env = dir, claudeEnv("")
	cmd.WaitDelay = time.Second
	cmd.Stdin = strings.NewReader(`{"type":"control_request","request_id":"levels","request":{"subtype":"initialize"}}` + "\n")
	asAgent(cmd)
	out, _ := cmd.Output()
	return out
}
