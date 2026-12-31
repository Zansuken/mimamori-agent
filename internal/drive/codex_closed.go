package drive

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/acp"
	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/install"
)

// What keeps a driven Codex out of `mima`'s own folder and has it ask the member, not its own reviewer (MIM-202,
// decision 0121). Everything is given for one thread or one process: nothing is written in the member's settings.

const (
	codexLoose = "Codex didn't confirm the permissions Mimamori asked for, so your message didn't run. Update Codex on this machine, then send it again."
	codexOpen  = "Codex's sandbox on this machine can't keep Mimamori's own files closed, so your message didn't run. Update Codex and Windows, then send it again."
	// It names nothing of what is there, nor how much: the thread's readers see it too.
	codexCrowded = "Codex could not start in time. Too many files and folders sit at the top of this machine's home folder or disk, and Codex's sandbox goes through each of them. Move some into one folder, then send your message again."
	codexNoTry   = "Codex on this machine didn't take the check that keeps agents out of Mimamori's own files, so your message didn't run. Update Codex, then send it again."
)

// codexOpening bounds all that comes before Codex runs a turn, its thread's opening and the turn's own start together
// (MIM-212). Codex goes through a profile's list at both, in a time that grows with the square of its length: with 3,000
// entries on a quiet machine, 25 seconds each.
var codexOpening = 2 * time.Minute

// codexCrowd is how long a list has to be for a wait to be its fault: 500 entries cost under 2 seconds each time.
const codexCrowd = 1000

// codexWay is one way to open a thread: what is asked, and what Codex must say it took.
type codexWay struct {
	params map[string]any
	// policy and profile, or sandbox, are what the answer must hold.
	policy, profile, sandbox string
	// checked: it only holds with the hook. edits: Codex asks for every edit, and mima lets those of the project go.
	checked, edits bool
	// crowded: it lists more than codexCrowd.
	crowded bool
}

// codexMember is what of the member's own settings the thread's must carry on.
type codexMember struct {
	Projects map[string]json.RawMessage `json:"projects"`
	Write    *struct {
		Roots   []string `json:"writable_roots"`
		Network bool     `json:"network_access"`
		NoTemp  bool     `json:"exclude_tmpdir_env_var"`
		NoSlash bool     `json:"exclude_slash_tmp"`
	} `json:"sandbox_workspace_write"`
}

// codexMatcher is the matcher of the turn's own hook: no other hook can have one of the same name.
func codexMatcher(word string) string { return ".*|mimamori-" + word }

// codexHookArg gives this process the gate as a hook, for its command line.
func (c closure) codexHookArg(word string) (string, error) {
	program, err := os.Executable()
	if err != nil {
		return "", err
	}
	command := install.ShellWord(program, runtime.GOOS) + " closed-gate " + c.word()
	text := func(s string) string {
		if !strings.ContainsAny(s, "'\n\r\t") {
			return "'" + s + "'"
		}
		raw, _ := json.Marshal(s)
		return string(raw)
	}
	return "hooks.PreToolUse=[{matcher=" + text(codexMatcher(word)) + ",hooks=[{type='command',timeout=20,command=" + text(command) + "}]}]", nil
}

// trustHook is the thread's settings that trust the turn's own hook, and no other. Nil when Codex doesn't know it.
func (p *codexTurn) trustHook(ctx context.Context) map[string]any {
	var listed struct {
		Data []struct {
			Hooks []struct {
				Key     string `json:"key"`
				Hash    string `json:"currentHash"`
				Matcher string `json:"matcher"`
			} `json:"hooks"`
		} `json:"data"`
	}
	if err := setupCall(ctx, p.client, "hooks/list", map[string]any{"cwds": []string{p.dir}}, &listed); err != nil {
		return nil
	}
	for _, folder := range listed.Data {
		for _, hook := range folder.Hooks {
			if hook.Matcher == codexMatcher(p.word) && hook.Key != "" && hook.Hash != "" {
				return map[string]any{hook.Key: map[string]string{"trusted_hash": hook.Hash}}
			}
		}
	}
	return nil
}

// codexOpened is Codex's answer to thread/start, thread/resume and thread/fork. Its path and the rest are not read.
type codexOpened struct {
	Thread struct {
		ID string `json:"id"`
	} `json:"thread"`
	Model    string `json:"model"`
	Reviewer string `json:"approvalsReviewer"`
	// Policy is a word, or an object for one that is not among mima's.
	Policy  json.RawMessage `json:"approvalPolicy"`
	Profile *struct {
		ID string `json:"id"`
	} `json:"activePermissionProfile"`
	Sandbox struct {
		Type string `json:"type"`
	} `json:"sandbox"`
}

// took says whether Codex opened the thread as it was asked to.
func (w codexWay) took(o codexOpened) bool {
	if o.Reviewer != "user" || string(o.Policy) != `"`+w.policy+`"` {
		return false
	}
	if w.profile != "" {
		return o.Profile != nil && o.Profile.ID == w.profile
	}
	// On a Windows with no sandbox Codex goes down to reading only, and asks for the rest: that is never looser.
	return o.Sandbox.Type == w.sandbox || w.sandbox == codexSandboxes["workspace-write"] && o.Sandbox.Type == codexSandboxes["read-only"]
}

// codexSandboxes are the sandboxes as a request names them and as an answer does.
var codexSandboxes = map[string]string{
	"read-only": "readOnly", "workspace-write": "workspaceWrite", "danger-full-access": "dangerFullAccess",
}

// legacy is a way that names a sandbox of Codex's own.
func legacyWay(policy, sandbox string) codexWay {
	return codexWay{policy: policy, sandbox: codexSandboxes[sandbox], params: map[string]any{
		"approvalPolicy": policy, "approvalsReviewer": "user", "sandbox": sandbox,
	}}
}

// ways are how the turn's thread may open, the best first.
func (p *codexTurn) ways(mode string, member codexMember) []codexWay {
	policy, sandbox := codexPolicy(mode)
	if mode == "accept-all" {
		way := legacyWay(policy, sandbox)
		way.checked = true
		return []codexWay{way}
	}
	profiled := func(name string, profile, config map[string]any) codexWay {
		config["permissions."+name] = profile
		files, _ := profile["filesystem"].(map[string]any)
		return codexWay{policy: policy, profile: name, crowded: len(files) > codexCrowd, params: map[string]any{
			"approvalPolicy": policy, "approvalsReviewer": "user", "permissions": name, "config": config,
		}}
	}
	write := mode == "accept-edits"
	grants := p.closed.codexGrants(write, member)
	name := "mima-" + p.word
	if !windows {
		return []codexWay{
			profiled(name, grants, map[string]any{}),
			profiled(name+"-b", p.closed.codexDenies(write, member), map[string]any{}),
		}
	}
	// Windows' own sandbox, whatever the member set: the older ones can't keep a folder closed. Where there is none, Codex
	// is told to ask for all but plain reads, which the hook checks. An older sandbox may be on without `config/read`
	// saying so (a feature flag turns one on), and would run commands unasked: so that is never left to it. An edit of the
	// project then goes ahead by `mima` where the mode says so.
	last := legacyWay("untrusted", sandbox)
	last.checked, last.edits = true, write
	return []codexWay{profiled(name, grants, map[string]any{"windows.sandbox": "mxc"}), last}
}

// open opens the thread, new or not, the first way Codex takes. It never goes on with one Codex reports otherwise.
func (p *codexTurn) open(ctx context.Context, method string, params map[string]any, mode string) (codexOpened, error) {
	var opened codexOpened
	var read struct {
		Config codexMember `json:"config"`
	}
	if err := setupCall(ctx, p.client, "config/read", map[string]any{"cwd": p.dir, "includeLayers": false}, &read); err != nil {
		return opened, codexTooOld(err)
	}
	trusted := p.trustHook(ctx)
	projects := codexProjects(ctx, p.dir, mode, read.Config)
	var first error
	for _, way := range p.ways(mode, read.Config) {
		if way.checked && trusted == nil {
			first = errors.Join(first, shownError(codexNoTry))
			continue
		}
		asked, config := map[string]any{}, map[string]any{}
		for _, from := range []map[string]any{params, way.params} {
			for key, value := range from {
				if more, ok := value.(map[string]any); ok && key == "config" {
					for name, one := range more {
						config[name] = one
					}
					continue
				}
				asked[key] = value
			}
		}
		if way.checked {
			// Codex asks no hook about what is typed into a command that already runs: there, none can be typed into.
			config["features.unified_exec_tty"] = false
		}
		if trusted != nil {
			config["hooks.state"] = trusted
		}
		if projects != nil {
			config["projects"] = projects
		}
		maps.Copy(config, codexMemoryOff)
		asked["config"] = config
		opened = codexOpened{}
		p.crowded = way.crowded
		// Not a quick step's minute: a long list takes more.
		err := p.client.Call(ctx, method, asked, &opened)
		if err == nil {
			if !way.took(opened) {
				return opened, shownError(codexLoose)
			}
			p.edits = way.edits
			return opened, nil
		}
		var refusal *acp.Error
		if !errors.As(err, &refusal) || !codexSandboxed(refusal) {
			return opened, err
		}
		p.m.opts.Log("thread %s: Codex did not open it one way", p.t.id)
		if first == nil {
			first = shownError(codexOpen)
		}
	}
	var shown shownError
	if errors.As(first, &shown) {
		return opened, shown
	}
	return opened, shownError(codexOpen)
}

// codexMemoryOff keeps a thread out of the memory a member may have turned on in Codex: it reads none, and is no source for
// a later one (decision 0133). In the call's own config, where a key Codex doesn't know changes nothing; with -c it
// wouldn't start.
var codexMemoryOff = map[string]any{"features.memories": false, "memories.use_memories": false, "memories.generate_memories": false}

// codexTooOld is what to say of a Codex that doesn't know a call: its own error otherwise.
func codexTooOld(err error) error {
	var refusal *acp.Error
	if errors.As(err, &refusal) {
		return shownError(codexLoose)
	}
	return err
}

// codexSandboxed says whether Codex refused a thread for its permissions: another way may open it.
func codexSandboxed(refusal *acp.Error) bool {
	words := strings.ToLower(refusal.Error())
	return slices.ContainsFunc([]string{"sandbox", "permission", "configuration", "profile", "mxc", "approval"}, func(word string) bool {
		return strings.Contains(words, word)
	})
}

// codexProjects says how far to trust the project, where the member has not said: Codex would else write its own answer
// in their settings. As it takes one it knows nothing of; in "Accept everything", as it does by itself.
func codexProjects(ctx context.Context, dir, mode string, member codexMember) map[string]any {
	level := "untrusted"
	if mode == "accept-all" {
		level = "trusted"
	}
	roots := []string{dir}
	if real, ok := lands(dir); ok {
		roots = append(roots, real)
	}
	roots = append(roots, gitRoots(ctx, dir)...)
	projects := map[string]any{}
	for _, root := range roots {
		for known := range member.Projects {
			if sameName(filepath.Clean(known), filepath.Clean(root)) {
				return nil
			}
		}
		projects[filepath.Clean(root)] = map[string]string{"trust_level": level}
	}
	return projects
}

// slashTemp is what Codex's `:slash_tmp` stands for.
var slashTemp = "/tmp"

// codexKept is what Codex keeps from being written at the top of a project.
var codexKept = []string{".git", ".codex", ".agents"}

// give adds a grant, unless what it opens holds `mima`'s folder or is in it: with no deny beside it, the folder would
// come with it. Every path a profile grants goes through here.
func (c closure) give(files map[string]any, path, access string) {
	if c.whole(path) == elsewhere {
		files[path] = access
	}
}

// temps are the folders Codex's `:tmpdir` may stand for: it reads the environment by itself.
func temps() []string {
	all := []string{os.TempDir()}
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		if dir := os.Getenv(name); dir != "" {
			all = append(all, dir)
		}
	}
	return all
}

// codexWrites adds to a profile what the mode, and the member's own settings of it, let a command write. beside is what
// is next to the way to `mima`'s folder.
func (c closure) codexWrites(files map[string]any, beside []string, write bool, member codexMember) map[string]any {
	profile := map[string]any{"filesystem": files}
	// A project that holds the folder, as a home folder kept in Git does, is given piece by piece: given whole, the
	// folder would come with it.
	holds := c.search(c.Dir, c.Dir)
	if !write {
		if !holds {
			c.give(files, c.Dir, "read")
		}
		return profile
	}
	if holds {
		top := c.Dir
		if real, ok := lands(top); ok {
			top = real
		}
		for _, path := range beside {
			if slices.ContainsFunc(lineage(path)[1:], func(at string) bool { return sameName(at, top) }) &&
				!slices.ContainsFunc(codexKept, func(name string) bool { return strings.EqualFold(name, filepath.Base(path)) }) {
				c.give(files, path, "write")
			}
		}
	} else {
		// The project but its `.git` and what else Codex protects there.
		files[":workspace_roots"] = map[string]string{".": "write"}
	}
	theirs := member.Write
	reaches := func(dir string) bool { return c.search(dir, c.Dir) }
	if (theirs == nil || !theirs.NoTemp) && !slices.ContainsFunc(temps(), reaches) {
		files[":tmpdir"] = "write"
	}
	if (theirs == nil || !theirs.NoSlash) && !reaches(slashTemp) {
		files[":slash_tmp"] = "write"
	}
	if theirs != nil {
		for _, root := range theirs.Roots {
			if !reaches(root) {
				c.give(files, root, "write")
			}
		}
		if theirs.Network {
			profile["network"] = map[string]any{"enabled": true}
		}
	}
	return profile
}

// codexGrants is a profile that closes nothing by name: it lists what may be read, each entry beside the way to `mima`'s
// folder and the thread's own. A profile that denies the folder would break Node in the thread's own worktree, and keep
// in the sandbox each command the member accepts. `:minimal` is the system's own folders, by Codex's list.
func (c closure) codexGrants(write bool, member codexMember) map[string]any {
	c.look = newLook(time.Hour)
	files, beside := map[string]any{":minimal": "read"}, c.beside()
	for _, path := range beside {
		c.give(files, path, "read")
	}
	for _, dir := range c.Own {
		if !sameName(dir, c.Dir) {
			c.give(files, dir, "read")
		}
	}
	return c.codexWrites(files, beside, write, member)
}

// codexDenies is the profile for a system where the other doesn't open: all is read but the folder, the thread's own
// apart.
func (c closure) codexDenies(write bool, member codexMember) map[string]any {
	c.look = newLook(time.Hour)
	files := map[string]any{":root": "read", credentials.Dir(c.Home): "deny"}
	// The helpers' socket's folder, when it is apart (MIM-218), by each name the system gives it.
	for _, name := range c.sockNames() {
		files[name] = "deny"
	}
	for _, dir := range c.Own {
		c.give(files, dir, "read")
	}
	if write && slices.ContainsFunc(c.Own, func(dir string) bool { return sameName(dir, c.Dir) }) {
		c.give(files, c.Dir, "write")
	}
	return c.codexWrites(files, c.beside(), write, member)
}

// levels are the folders on the way to `mima`'s, from it up. The tests stop below the folder of temporary files.
var levels = lineage

// beside lists what is next to the way to `mima`'s folder, level by level from its disk's root, then the other disks.
// What leads back to the folder is left out, and so is a file that can't be opened: Windows refuses a whole sandbox for
// one another program holds.
func (c closure) beside() []string {
	if c.look == nil {
		c.look = newLook(time.Hour)
	}
	folder := c.knows()
	var all []string
	add := func(path string) {
		// Never the helpers' socket's folder, nor what is in it (MIM-218).
		if c.Sock != "" && slices.ContainsFunc(lineage(path), func(at string) bool { return sameName(at, c.Sock) }) {
			return
		}
		if !strings.ContainsAny(path, "*?[]") {
			all = append(all, path)
		}
	}
	root, ok := lands(credentials.Dir(c.Home))
	if !ok {
		return nil
	}
	line := levels(root)
	var way []fs.FileInfo
	for _, at := range line {
		if info, err := os.Stat(at); err == nil {
			way = append(way, info)
		}
	}
	// back: another name of the way itself, as a mounted folder is.
	back := func(info fs.FileInfo) bool {
		return slices.ContainsFunc(way, func(one fs.FileInfo) bool { return os.SameFile(one, info) })
	}
	for at := len(line) - 1; at > 0; at-- {
		entries, _ := os.ReadDir(line[at])
		for _, entry := range entries {
			path := filepath.Join(line[at], entry.Name())
			if sameName(path, line[at-1]) || !windows && slices.Contains([]string{"/dev", "/proc", "/sys"}, path) {
				continue
			}
			switch kind := entry.Type(); {
			case kind&(os.ModeSymlink|os.ModeIrregular) != 0:
				target, ok := lands(path)
				if !ok || c.wholeIn(target, folder) != elsewhere {
					continue
				}
				if info, err := os.Stat(target); err != nil || back(info) {
					continue
				}
				if !windows && !sameName(target, path) {
					add(path)
				}
				add(target)
				continue
			case kind.IsRegular():
				if !readable(path, folder) {
					continue
				}
			case kind.IsDir() && !windows:
				// There a mounted folder looks like any other.
				if info, err := entry.Info(); err != nil || back(info) {
					continue
				}
			}
			add(path)
		}
	}
	for _, disk := range otherDisks(root) {
		if c.wholeIn(disk, folder) == elsewhere {
			add(disk)
		}
	}
	return all
}

// readable says whether a file can be read, and is not one of the folder's by another name.
func readable(path string, folder known) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	return err == nil && !folder.linked(info)
}

// reaches says whether what Codex asks the member for touches the closed part: it is refused without them. Called
// without the lock: a long command, or a slow disk, would hold every thread.
func (p *codexTurn) reaches(command, cwd string, files []string) bool {
	if cwd == "" {
		cwd = p.dir
	}
	return inTime(judgeLimit, func() string {
		c := p.closed.looking()
		if command != "" && c.command(command, cwd) || slices.ContainsFunc(files, func(file string) bool { return c.path(file, p.dir) }) {
			return closedWhy
		}
		return ""
	}) != ""
}
