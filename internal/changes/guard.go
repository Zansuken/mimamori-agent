package changes

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// What Git runs when nobody clicked for it: a helper's worktree, and the commit of its work (MIM-211, decision 0113).
// Git starts programs named in its settings, and an agent can write the repository's. For these commands a program counts
// only where the member set it: in their global or system config, or in mima's environment. What the repository's config
// names, or a file it includes, is not run, and the member's own setting of the same name stands again. Nothing is
// written: the settings go in the environment of each command, which hands them to the filters it starts.

// Guard is how Git runs in one folder, by the settings found there.
type Guard struct {
	empty string
	run   func(*exec.Cmd) error
	env   []string
	// off are the filters that don't run: the member has none of that name to put back.
	off  []string
	left bool
}

// guardEnv keeps Git from fetching an object that is missing from a partial clone: the repository says from where, and
// with which programs. The first is for Git 2.44 and later, the second for all.
var guardEnv = []string{"GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=none", "GIT_TERMINAL_PROMPT=0"}

var errGuard = errors.New("mima could not turn off the programs this repository's Git config names (it needs Git 2.31 or later)")

// ownPrograms are the settings that name one program, with what Git runs when nobody sets them.
var ownPrograms = map[string]string{
	"core.sshcommand": "ssh", "core.askpass": "",
	"gpg.program": "gpg", "gpg.x509.program": "gpgsm", "gpg.ssh.program": "ssh-keygen", "gpg.ssh.defaultkeycommand": "",
}

var (
	lfs = regexp.MustCompile(`(?i)git[- ]lfs`)
	// lfsPrograms are the settings from which Git LFS starts a program by itself. It reads Git's list line by line, so
	// one can hide in a value of several lines or behind an equals sign in a name.
	lfsPrograms = regexp.MustCompile(`(?im)^(lfs\.(extension|customtransfer)\.|core\.(sshcommand|askpass)=)`)
)

type setting struct{ scope, key, value string }

// members says whether the member set it, not the repository. An included file has the scope of the one that includes it.
func (s setting) members() bool {
	return s.scope == "system" || s.scope == "global" || s.scope == "command"
}

// Unasked reads the settings that count in dir. empty is a folder of mima's own that holds nothing, where Git looks for
// hooks; run runs a command, and ends all that it started when its context ends.
func Unasked(ctx context.Context, dir, empty string, run func(*exec.Cmd) error) (*Guard, error) {
	g := &Guard{empty: empty, run: run, env: guardEnv}
	found, err := g.settings(ctx, dir)
	if err != nil {
		return nil, err
	}
	set, access := g.answers(found)
	// After those mima's own environment may hold.
	first, _ := strconv.Atoi(os.Getenv("GIT_CONFIG_COUNT"))
	env := slices.Clone(guardEnv)
	if access {
		// A file Git LFS can't download that way stays its pointer, rather than end it all.
		env = append(env, "GIT_LFS_SKIP_DOWNLOAD_ERRORS=1")
	}
	env = append(env, fmt.Sprintf("GIT_CONFIG_COUNT=%d", first+len(set)))
	for i, s := range set {
		env = append(env, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", first+i, s.key), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", first+i, s.value))
	}
	g.env = env
	// An older Git ignores them without a word.
	now, err := g.settings(ctx, dir)
	if err != nil {
		return nil, err
	}
	counts, wanted := map[string]setting{}, map[string]string{}
	for _, s := range now {
		counts[s.key] = s
	}
	for _, s := range set {
		wanted[s.key] = s.value
	}
	for key, value := range wanted {
		if s := counts[key]; s.scope != "command" || s.value != value {
			return nil, errGuard
		}
	}
	return g, nil
}

// settings are Git's, in the order it reads them: of two for one key, the last counts.
func (g *Guard) settings(ctx context.Context, dir string) ([]setting, error) {
	out, err := g.git(ctx, dir, "", "config", "--list", "-z", "--show-scope")
	if err != nil {
		return nil, err
	}
	fields := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	if len(fields)%2 != 0 {
		return nil, errGuard
	}
	var found []setting
	for i := 0; i < len(fields); i += 2 {
		key, value, given := strings.Cut(fields[i+1], "\n")
		if !given {
			// A name alone says yes.
			value = "true"
		}
		if key == "gpg.openpgp.program" {
			// Two names for one setting.
			key = "gpg.program"
		}
		found = append(found, setting{fields[i], key, value})
	}
	return found, nil
}

// answers are the settings to give after the ones found: they turn off what the repository's name. access says that how to
// reach a server is among them.
func (g *Guard) answers(found []setting) (set []setting, access bool) {
	last, mine := map[string]setting{}, map[string]string{}
	var filters []string
	credentials, lfsOff := false, false
	give := func(key, value string) { set = append(set, setting{key: key, value: value}) }
	give("core.hookspath", filepath.ToSlash(g.empty))
	give("core.fsmonitor", "false")
	// The clean-up that may follow a commit runs programs too (gc.recentObjectsHook). The next one of the member's does it.
	give("maintenance.auto", "false")
	give("gc.auto", "0")
	for _, s := range found {
		last[s.key] = s
		if s.members() {
			mine[s.key] = s.value
		} else if lfsPrograms.MatchString(s.key) || lfsPrograms.MatchString(s.value) {
			lfsOff = true
		}
		section, rest, _ := strings.Cut(s.key, ".")
		dot := strings.LastIndex(rest, ".")
		switch {
		case section == "credential" && rest[dot+1:] == "helper":
			credentials = credentials || !s.members()
		case dot < 0:
		case section == "filter" && !slices.Contains(filters, rest[:dot]):
			filters = append(filters, rest[:dot])
		case section == "hook":
			// Git 2.54 and later: a hook that is a setting, which core.hooksPath doesn't turn off.
			give("hook."+rest[:dot]+".enabled", "false")
		}
	}
	theirs := func(key string) bool {
		s, ok := last[key]
		return ok && !s.members()
	}
	for key, standard := range ownPrograms {
		if !theirs(key) {
			continue
		}
		if value, ok := mine[key]; ok {
			standard = value
		}
		access = access || strings.HasPrefix(key, "core.")
		give(key, standard)
	}
	if credentials {
		// They add up: an empty one forgets those before it.
		give("credential.helper", "")
		for _, s := range found {
			if s.members() && strings.HasPrefix(s.key, "credential.") && strings.HasSuffix(s.key, ".helper") {
				give(s.key, s.value)
			}
		}
	}
	for _, name := range filters {
		key := func(part string) string { return "filter." + name + "." + part }
		programs := mine[key("clean")] + "\n" + mine[key("smudge")] + "\n" + mine[key("process")]
		off := lfsOff && lfs.MatchString(programs)
		changed := false
		for _, part := range []string{"clean", "smudge", "process", "required"} {
			changed = changed || theirs(key(part))
		}
		if !changed && !off {
			continue
		}
		// A process, even an empty one, hides the two others: what the member set can't come back from under it.
		if off || programs == "\n\n" || theirs(key("process")) && mine[key("process")] == "" {
			g.off = append(g.off, name)
			for _, part := range []string{"clean", "smudge", "process"} {
				give(key(part), "")
			}
			give(key("required"), "false")
			continue
		}
		for _, part := range []string{"clean", "smudge", "process"} {
			if theirs(key(part)) {
				give(key(part), mine[key(part)])
			}
		}
		if theirs(key("required")) {
			give(key("required"), orFalse(mine[key("required")]))
		}
	}
	return set, access || credentials
}

func orFalse(value string) string {
	if value == "" {
		return "false"
	}
	return value
}

// Off says whether a filter of the repository doesn't run: the files it covers are as they are committed.
func (g *Guard) Off() bool { return len(g.off) > 0 }

// Env is what a Git command in the folder needs.
func (g *Guard) Env() []string { return g.env }

// Run runs a command, and ends all that it started when its context ends.
func (g *Guard) Run(cmd *exec.Cmd) error {
	if g.run == nil {
		return cmd.Run()
	}
	return g.run(cmd)
}

func (g *Guard) git(ctx context.Context, dir, stdin string, args ...string) (string, error) {
	cmd := git(ctx, dir, g.env, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(stdin), &stdout, &stderr
	if err := g.Run(cmd); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", errors.New("git took too long, so it was stopped")
		}
		if line, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n"); line != "" {
			return "", said{line, err}
		}
		return "", err
	}
	return stdout.String(), nil
}

// said is an error in Git's words.
type said struct {
	line string
	error
}

func (s said) Error() string { return s.line }
func (s said) Unwrap() error { return s.error }

// UnaskedWorktree makes a worktree at tree on branch: a new one from the commit that from names, or one that is there when
// from is empty. If its files can't be written, it leaves neither the worktree nor the branch it made, so that another try
// can work. No commit stands for another (`git replace`).
func UnaskedWorktree(ctx context.Context, folder, tree, branch, from, empty string, run func(*exec.Cmd) error) (*Guard, error) {
	g, err := Unasked(ctx, folder, empty, run)
	if err != nil {
		return nil, err
	}
	ref, made := "refs/heads/"+branch, ""
	if from != "" {
		if HasBranch(ctx, folder, branch) {
			return nil, fmt.Errorf("a branch named '%s' already exists", branch)
		}
		commit, err := g.git(ctx, folder, "", "--no-replace-objects", "rev-parse", "--verify", from+"^{commit}")
		if err != nil {
			return nil, err
		}
		commit = strings.TrimSpace(commit)
		// The empty old value has Git refuse a branch that is there: past this, the branch is this call's.
		if _, err := g.git(ctx, folder, "", "--no-replace-objects", "update-ref", "-m", "branch: Created from "+commit, ref, commit, ""); err != nil {
			return nil, err
		}
		made = commit
	}
	_, err = os.Lstat(tree)
	fresh := errors.Is(err, os.ErrNotExist)
	inside, err := g.fill(ctx, folder, tree, branch)
	if err == nil {
		return inside, nil
	}
	last, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if fresh {
		// Without all its files, it would pass for one that is ready.
		if _, failure := g.git(last, folder, "", "worktree", "remove", "--force", tree); failure != nil {
			_ = os.RemoveAll(tree)
			PruneWorktrees(last, folder)
		}
	}
	if _, left := os.Lstat(tree); made != "" && (!fresh || errors.Is(left, os.ErrNotExist)) {
		// Only while it is on the commit it was made at: nothing committed since is lost.
		_, _ = g.git(last, folder, "", "update-ref", "-d", ref, made)
	}
	return nil, err
}

// fill makes the worktree and writes its files, in two steps.
func (g *Guard) fill(ctx context.Context, folder, tree, branch string) (*Guard, error) {
	if _, err := g.git(ctx, folder, "", "--no-replace-objects", "worktree", "add", "--no-checkout", tree, branch); err != nil {
		return nil, err
	}
	// Read again there: the repository can include a file for this folder or this branch only.
	inside, err := Unasked(ctx, tree, g.empty, g.run)
	if err != nil {
		return nil, err
	}
	// What `git worktree add` runs itself.
	_, err = inside.git(ctx, tree, "", "--no-replace-objects", "reset", "--hard", "--no-recurse-submodules")
	return inside, err
}

// repositoriesIn are the repositories in the one at root that it follows, submodules or not. Git looks into each with
// that one's own settings, and hands it none of ours.
func (g *Guard) repositoriesIn(ctx context.Context, root string) ([]string, error) {
	out, err := g.git(ctx, root, "", "ls-files", "-z", "--stage")
	if err != nil {
		return nil, err
	}
	var inside []string
	for entry := range strings.SplitSeq(out, "\x00") {
		about, name, _ := strings.Cut(entry, "\t")
		if !strings.HasPrefix(about, "160000 ") || slices.Contains(inside, name) {
			continue
		}
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(name), ".git")); err == nil {
			inside = append(inside, name)
		}
	}
	return inside, nil
}

// unfiltered are the new and changed files that go through a filter that is off. What is in them now is not what the
// repository would keep: the content of a Git LFS file in place of its pointer, say.
func (g *Guard) unfiltered(ctx context.Context, root string) ([]string, error) {
	if !g.Off() {
		return nil, nil
	}
	changed, err := g.git(ctx, root, "", "ls-files", "-z", "--modified", "--others", "--exclude-standard")
	if err != nil || changed == "" {
		return nil, err
	}
	named, err := g.git(ctx, root, changed, "check-attr", "-z", "--stdin", "filter")
	if err != nil {
		return nil, err
	}
	var names []string
	for fields := strings.Split(named, "\x00"); len(fields) >= 3; fields = fields[3:] {
		// A folder is a repository in this one, which goes through no filter.
		if name := fields[0]; slices.Contains(g.off, fields[2]) && !strings.HasSuffix(name, "/") && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names, nil
}

// unfilter adds again, as they are on disk, the files of this index that a filter that is off covers. Git would keep
// the copy it has of one it thinks unchanged, which went through the filter: a Git LFS pointer, say, where the file holds
// its content. Going back writes what a snapshot holds, unfiltered too: the file must come back the same to the byte.
func (x index) unfilter(ctx context.Context, g *Guard) error {
	if !g.Off() {
		return nil
	}
	staged, err := x.names(ctx, "ls-files", "-z", "--stage")
	if err != nil {
		return err
	}
	var files []string
	for _, entry := range staged {
		about, name, _ := strings.Cut(entry, "\t")
		// A repository in this one goes through no filter.
		if !strings.HasPrefix(about, "160000 ") && !slices.Contains(files, name) {
			files = append(files, name)
		}
	}
	if len(files) == 0 {
		return nil
	}
	named, err := x.git(ctx, files, "check-attr", "-z", "--stdin", "filter")
	if err != nil {
		return err
	}
	var off []string
	for fields := strings.Split(named, "\x00"); len(fields) >= 3; fields = fields[3:] {
		if slices.Contains(g.off, fields[2]) {
			off = append(off, ":(top,literal)"+fields[0])
		}
	}
	if len(off) == 0 {
		return nil
	}
	_, err = x.git(ctx, off, "add", "--renormalize", "--pathspec-from-file=-", "--pathspec-file-nul")
	return err
}

// Left says whether Add left a file out: it changed, and a filter that is off covers it.
func (g *Guard) Left() bool { return g.left }

// Add does what the command of Own.Add does in the repository at root, but for the files a filter that is off covers.
func (g *Guard) Add(ctx context.Context, root string, own Own) error {
	inside, err := g.repositoriesIn(ctx, root)
	if err != nil {
		return err
	}
	files, err := g.unfiltered(ctx, root)
	if err != nil {
		return err
	}
	files = slices.DeleteFunc(files, own.has)
	inside = slices.DeleteFunc(inside, own.has)
	g.left = len(files) > 0
	paths := []string{":/"}
	if own.Held() {
		paths = own.Rest()[1:]
	}
	for _, name := range slices.Concat(inside, files) {
		paths = append(paths, ":(top,exclude,literal)"+name)
	}
	_, err = g.git(ctx, root, strings.Join(paths, "\x00"), "-c", "add.ignoreErrors=false", "-c", "add.ignore-errors=false",
		"add", "-A", "--pathspec-from-file=-", "--pathspec-file-nul")
	if err := own.Added(err); err != nil {
		return err
	}
	if len(inside) > 0 {
		// The commit each is on, without a look inside.
		_, err = g.git(ctx, root, strings.Join(inside, "\x00"), "update-index", "-z", "--stdin")
		return err
	}
	return nil
}

// Clean is the Clean of a folder whose Git runs by this guard. A repository in one that is in it counts as a doubt.
func (g *Guard) Clean(ctx context.Context, dir, own string) bool {
	inside, ok := g.clean(ctx, dir, own)
	for _, name := range inside {
		if !ok {
			return false
		}
		at := filepath.Join(dir, filepath.FromSlash(name))
		its, err := Unasked(ctx, at, g.empty, g.run)
		if err != nil {
			return false
		}
		deeper, clean := its.clean(ctx, at, own)
		ok = clean && len(deeper) == 0
	}
	return ok
}

func (g *Guard) clean(ctx context.Context, dir, own string) ([]string, bool) {
	run := func(dir string, args ...string) (string, error) { return g.git(ctx, dir, "", args...) }
	if !clean(ctx, dir, own, run, "--ignore-submodules=dirty") {
		return nil, false
	}
	inside, err := g.repositoriesIn(ctx, dir)
	return inside, err == nil
}
