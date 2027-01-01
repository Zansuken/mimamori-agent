package changes

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// git is a command in dir that only looks: it takes no lock it can do without.
func git(ctx context.Context, dir string, env []string, args ...string) *exec.Cmd {
	return Git(ctx, dir, append([]string{"GIT_OPTIONAL_LOCKS=0"}, env...), args...)
}

// Git is a git command in dir.
func Git(ctx context.Context, dir string, env []string, args ...string) *exec.Cmd {
	return Command(ctx, "git", dir, env, args...)
}

// Command is git or gh in dir. Nothing it runs may ask anything, or read the folder of a git command this process was
// started from.
func Command(ctx context.Context, program, dir string, env []string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Dir = dir
	quiet(cmd)
	cmd.WaitDelay = 2 * time.Second
	for _, v := range os.Environ() {
		name, _, _ := strings.Cut(v, "=")
		switch name {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_PREFIX", "GIT_COMMON_DIR",
			// They would change how the paths that leave mima's own folder out are read (MIM-209).
			"GIT_LITERAL_PATHSPECS", "GIT_GLOB_PATHSPECS", "GIT_NOGLOB_PATHSPECS", "GIT_ICASE_PATHSPECS":
			continue
		}
		cmd.Env = append(cmd.Env, v)
	}
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0")
	cmd.Env = append(cmd.Env, env...)
	return cmd
}

func output(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	cmd := git(ctx, dir, env, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if line, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n"); line != "" {
			return "", errors.New(line)
		}
		return "", err
	}
	return stdout.String(), nil
}

func line(ctx context.Context, dir string, args ...string) string {
	out, err := output(ctx, dir, nil, args...)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// InRepository tells whether dir is in a Git working tree.
func InRepository(ctx context.Context, dir string) bool {
	return line(ctx, dir, "rev-parse", "--is-inside-work-tree") == "true"
}

// Branch is the branch dir is on, "" when on none.
func Branch(ctx context.Context, dir string) string {
	return line(ctx, dir, "symbolic-ref", "--short", "-q", "HEAD")
}

// Head is the commit dir is on, "" before the first one.
func Head(ctx context.Context, dir string) string {
	return line(ctx, dir, "rev-parse", "-q", "--verify", "HEAD^{commit}")
}

// HasBranch tells whether the repository has the local branch.
func HasBranch(ctx context.Context, dir, branch string) bool {
	return branch != "" && line(ctx, dir, "rev-parse", "-q", "--verify", "refs/heads/"+branch) != ""
}

// Start is the commit dir's branch left base at: base as it is here, as origin has it, or as one of remotes does,
// whichever it left last. Without any, fallback.
func Start(ctx context.Context, dir, base, fallback string, remotes ...string) string {
	args := []string{"merge-base", "HEAD"}
	if base != "" {
		refs := []string{"refs/heads/" + base, "refs/remotes/origin/" + base}
		for _, remote := range remotes {
			refs = append(refs, "refs/remotes/"+remote+"/"+base)
		}
		for _, ref := range refs {
			if line(ctx, dir, "rev-parse", "-q", "--verify", ref) != "" {
				args = append(args, ref)
			}
		}
	}
	if len(args) > 2 {
		if start := line(ctx, dir, args...); start != "" {
			return start
		}
	}
	return fallback
}

// originBranches are the branches origin has, as this clone last heard: not `origin/HEAD`, which only names one of them,
// and not where the thread's own branch (own) is pushed or tracked, which holds its work: under its own name, under
// another one, or as git would push it (MIM-244).
func originBranches(ctx context.Context, dir, own string) []string {
	left := map[string]bool{"refs/remotes/origin/HEAD": true}
	if own != "" {
		left["refs/remotes/origin/"+own] = true
		// What it tracks, and where git would push it.
		for _, ref := range strings.Fields(line(ctx, dir, "for-each-ref", "--format=%(upstream) %(push)", "refs/heads/"+own)) {
			left[ref] = true
		}
	}
	var refs []string
	for _, ref := range lines(ctx, dir, "for-each-ref", "--format=%(refname)", "refs/remotes/origin/") {
		if !left[ref] {
			refs = append(refs, ref)
		}
	}
	return refs
}

// maxShared bounds the commits it shares with origin that DetachedStart tells apart: more are a history it doesn't read.
const maxShared = 64

// DetachedStart is where a worktree's changes start when the clone it was made from was on no branch (MIM-244): the most
// recent commit its branch shares with a branch of origin's, the thread's own pushed branch left out. Its branch may have
// moved to the latest `origin/dev` since the thread began: what dev gained is not the thread's. Of the commits it shares,
// it is the one every other leads up to; when none is, it can't be told. It says how many branches of origin's it looked
// at: "" and none, there is nothing to compare with; "" and some, none shares a commit, or no shared commit is the latest.
func DetachedStart(ctx context.Context, dir, own string) (start string, branches int) {
	refs := originBranches(ctx, dir, own)
	head := Head(ctx, dir)
	if len(refs) == 0 || head == "" {
		return "", len(refs)
	}
	// The commits of HEAD that no branch of origin's has, and the commits just before them, which it shares.
	var in bytes.Buffer
	in.WriteString("HEAD\n")
	for _, ref := range refs {
		in.WriteString("^" + ref + "\n")
	}
	cmd := git(ctx, dir, nil, "rev-list", "--boundary", "--stdin")
	var out bytes.Buffer
	cmd.Stdin, cmd.Stdout = &in, &out
	if cmd.Run() != nil {
		return "", len(refs)
	}
	var shared, mine []string
	for _, l := range strings.Fields(out.String()) {
		if strings.HasPrefix(l, "-") {
			shared = append(shared, strings.TrimPrefix(l, "-"))
		} else {
			mine = append(mine, l)
		}
	}
	switch {
	case len(mine) == 0:
		// HEAD is on a branch of origin's.
		return head, len(refs)
	case len(shared) == 0 || len(shared) > maxShared:
		return "", len(refs)
	case len(shared) == 1:
		return shared[0], len(refs)
	}
	// Those that no other leads to: one, or none that every other leads up to.
	last := strings.Fields(line(ctx, dir, append([]string{"merge-base", "--independent"}, shared...)...))
	if len(last) != 1 {
		return "", len(refs)
	}
	return last[0], len(refs)
}

// DetachedInto lists the branches a pull request may go into when the clone was on no branch: dev, when origin has one
// that holds start (a thread put on `origin/dev`), then the repository's default branch. No other branch of origin's is
// ever offered or named: a teammate's is not the thread's to tell.
func DetachedInto(ctx context.Context, dir, start string) []string {
	into := []string{}
	dev := false
	if start != "" && line(ctx, dir, "rev-parse", "-q", "--verify", "refs/remotes/origin/dev") != "" {
		if _, err := output(ctx, dir, nil, "merge-base", "--is-ancestor", start, "refs/remotes/origin/dev"); err == nil {
			into, dev = append(into, "dev"), true
		}
	}
	standard := strings.TrimPrefix(line(ctx, dir, "symbolic-ref", "--short", "-q", "refs/remotes/origin/HEAD"), "origin/")
	if standard != "" && (!dev || standard != "dev") {
		into = append(into, standard)
	}
	return into
}

// Into lists the branches a pull request may go into: base, then the repository's default branch when it is another.
func Into(ctx context.Context, dir, base string) []string {
	into := []string{}
	if base != "" {
		into = append(into, base)
	}
	standard := strings.TrimPrefix(line(ctx, dir, "symbolic-ref", "--short", "-q", "refs/remotes/origin/HEAD"), "origin/")
	if standard != "" && standard != base {
		into = append(into, standard)
	}
	return into
}

// Settled tells whether removing the worktree at dir loses nothing: no change that isn't committed, and no commit that
// is neither on a remote nor on base. Files Git ignores don't count, nor does own, mima's own folder. Any doubt says no.
func Settled(ctx context.Context, dir, own, base string) bool {
	return settled(ctx, dir, base, Clean(ctx, dir, own))
}

// SettledUnasked is Settled when nobody clicked for it: Git runs no program that the repository's settings name.
func SettledUnasked(ctx context.Context, dir, own, base string) bool {
	return settled(ctx, dir, base, CleanUnasked(ctx, dir, own))
}

func settled(ctx context.Context, dir, base string, clean bool) bool {
	if !clean {
		return false
	}
	args := []string{"rev-list", "-n", "1", "HEAD", "--not", "--remotes"}
	if HasBranch(ctx, dir, base) {
		args = append(args, "refs/heads/"+base)
	}
	alone, err := output(ctx, dir, nil, args...)
	return err == nil && strings.TrimSpace(alone) == ""
}

// Clean tells whether dir has no change that isn't committed, but for own, mima's own folder, when the repository holds it
// or a link in it leads there. Any doubt says no.
func Clean(ctx context.Context, dir, own string) bool {
	return clean(ctx, dir, own, func(dir string, args ...string) (string, error) { return output(ctx, dir, nil, args...) })
}

// CleanUnasked is Clean when nobody clicked for it, as before a helper starts in a lead's folder: Git runs no program that
// the repository's settings name (decision 0113). Any doubt says no.
func CleanUnasked(ctx context.Context, dir, own string) bool {
	tmp, err := os.MkdirTemp("", "mimamori-")
	if err != nil {
		return false
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	g, err := Unasked(ctx, dir, filepath.Join(tmp, "no-hooks"), nil)
	return err == nil && g.Clean(ctx, dir, own)
}

// Uncommitted says whether dir has a change that isn't committed, but for own, when nobody clicked for it, as CleanUnasked.
// known is false when it can't tell: a repository in this one that may have some, or a filter that doesn't run here, whose
// files would be taken for changed.
func Uncommitted(ctx context.Context, dir, own string) (some, known bool) {
	tmp, err := os.MkdirTemp("", "mimamori-")
	if err != nil {
		return false, false
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	g, err := Unasked(ctx, dir, filepath.Join(tmp, "no-hooks"), nil)
	if err != nil {
		return false, false
	}
	if g.Clean(ctx, dir, own) {
		return false, true
	}
	if g.Off() {
		return false, false
	}
	run := func(dir string, args ...string) (string, error) { return g.git(ctx, dir, "", args...) }
	status, err := uncommitted(ctx, dir, own, run, "--ignore-submodules=dirty")
	some = err == nil && status != ""
	return some, some
}

// Remote is where branch is pushed: the remote Git would push it to, else origin, else the only one; "" without any.
func Remote(ctx context.Context, dir, branch string) string {
	remotes := strings.Fields(line(ctx, dir, "remote"))
	for _, key := range []string{"branch." + branch + ".pushRemote", "remote.pushDefault", "branch." + branch + ".remote"} {
		if name := line(ctx, dir, "config", "--get", key); slices.Contains(remotes, name) {
			return name
		}
	}
	switch {
	case slices.Contains(remotes, "origin"):
		return "origin"
	case len(remotes) == 1:
		return remotes[0]
	}
	return ""
}

// OnGitHub tells whether the remote is on GitHub, its own or a company's.
func OnGitHub(ctx context.Context, dir, remote string) bool {
	return GitHubRepo(ctx, dir, remote) != ""
}

// GitHubRepo is the repository on GitHub that a push to remote goes to, as host/owner/name; "" elsewhere.
func GitHubRepo(ctx context.Context, dir, remote string) string {
	if pushed := lines(ctx, dir, "config", "--get-all", "remote."+remote+".pushurl"); len(pushed) > 0 {
		return firstGitHubRepo(append(pushed, lines(ctx, dir, "remote", "get-url", "--push", "--all", remote)...))
	}
	return fetchedRepo(ctx, dir, remote)
}

func fetchedRepo(ctx context.Context, dir, remote string) string {
	// As written, and as the member's own settings rewrite it.
	return firstGitHubRepo([]string{line(ctx, dir, "config", "--get", "remote."+remote+".url"), line(ctx, dir, "remote", "get-url", remote)})
}

func firstGitHubRepo(urls []string) string {
	for _, url := range urls {
		if repo := gitHubRepo(url); repo != "" {
			return repo
		}
	}
	return ""
}

func lines(ctx context.Context, dir string, args ...string) []string {
	out, err := output(ctx, dir, nil, args...)
	if err != nil {
		return nil
	}
	return strings.Fields(out)
}

// GitHubRepos is every repository on GitHub dir fetches from or pushes to, each once.
func GitHubRepos(ctx context.Context, dir string) []string {
	var repos []string
	for _, remote := range lines(ctx, dir, "remote") {
		for _, repo := range []string{fetchedRepo(ctx, dir, remote), GitHubRepo(ctx, dir, remote)} {
			if repo != "" && !slices.ContainsFunc(repos, func(other string) bool { return strings.EqualFold(other, repo) }) {
				repos = append(repos, repo)
			}
		}
	}
	return repos
}

var remoteURL = regexp.MustCompile(`^(?:[a-z+]+://)?(?:[^@/]+@)?([^/:]+)[:/](.+)$`)

func gitHubRepo(url string) string {
	found := remoteURL.FindStringSubmatch(url)
	if found == nil {
		return ""
	}
	host := strings.ToLower(found[1])
	switch {
	case host == "github.com", strings.HasPrefix(host, "github.com-"), strings.HasSuffix(host, ".github.com"):
		// `github.com-work` is an SSH alias, `ssh.github.com` its other door.
		host = "github.com"
	case !strings.HasPrefix(host, "github.") && !strings.HasSuffix(host, ".ghe.com"):
		// `github.acme.com` and `acme.ghe.com` are companies'.
		return ""
	}
	path := strings.Split(strings.TrimSuffix(strings.Trim(found[2], "/"), ".git"), "/")
	if len(path) < 2 {
		return ""
	}
	return host + "/" + strings.Join(path[len(path)-2:], "/")
}

// Remotes are the repository's, by name.
func Remotes(ctx context.Context, dir string) []string { return lines(ctx, dir, "remote") }

// RemoteHead is the commit the remote has for the branch, shortened, as far as this repository knows; "" without one.
func RemoteHead(ctx context.Context, dir, remote, branch string) string {
	if remote == "" {
		return ""
	}
	return line(ctx, dir, "rev-parse", "--short", "-q", "--verify", "refs/remotes/"+remote+"/"+branch+"^{commit}")
}

// Pushed tells whether the remote has the branch, as far as this repository knows.
func Pushed(ctx context.Context, dir, remote, branch string) bool {
	return line(ctx, dir, "rev-parse", "-q", "--verify", "refs/remotes/"+remote+"/"+branch) != ""
}

// Unshipped tells whether dir has something its branch on the remote doesn't: a change, as Clean counts them, or a commit
// of its own.
func Unshipped(ctx context.Context, dir, own, remote, branch, base string) bool {
	return unshipped(ctx, dir, remote, branch, base, Clean(ctx, dir, own))
}

// UnshippedUnasked is Unshipped when nobody clicked for it, as after each comparison: Git runs no program that the
// repository's settings name.
func UnshippedUnasked(ctx context.Context, dir, own, remote, branch, base string) bool {
	return unshipped(ctx, dir, remote, branch, base, CleanUnasked(ctx, dir, own))
}

func unshipped(ctx context.Context, dir, remote, branch, base string, clean bool) bool {
	if !clean {
		return true
	}
	if Pushed(ctx, dir, remote, branch) {
		return line(ctx, dir, "rev-list", "-n", "1", "HEAD", "--not", "refs/remotes/"+remote+"/"+branch) != ""
	}
	return !settled(ctx, dir, base, true)
}

// noHooks are the options of a command whose hooks nobody asked for, given a temporary folder of ours: the repository's
// may be a file an agent wrote (decision 0113).
func noHooks(tmp string) []string {
	return []string{"-c", "core.hooksPath=" + filepath.ToSlash(filepath.Join(tmp, "no-hooks"))}
}

// updateRef is `git update-ref`, without the hook it runs.
func updateRef(ctx context.Context, dir string, args ...string) error {
	tmp, err := os.MkdirTemp("", "mimamori-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	_, err = output(ctx, dir, nil, append(append(noHooks(tmp), "update-ref"), args...)...)
	return err
}

// AddWorktree makes a worktree at tree on a branch the repository at folder has.
func AddWorktree(ctx context.Context, folder, tree, branch string) error {
	PruneWorktrees(ctx, folder)
	_, err := output(ctx, folder, nil, "worktree", "add", tree, branch)
	return err
}

// PruneWorktrees makes the repository at folder forget the worktrees whose folder is gone.
func PruneWorktrees(ctx context.Context, folder string) {
	_, _ = output(ctx, folder, nil, "worktree", "prune")
}

// Forget removes the snapshot ref keeps.
func Forget(ctx context.Context, dir, ref string) {
	_ = updateRef(ctx, dir, "-d", ref)
}

// Snapshot is the files of dir's repository as they are now, as a tree: committed, staged, edited or new, without those
// Git ignores, nor anything of own, mima's own folder, when the repository holds it. It works on a copy of the index, so
// the member's is untouched. ref keeps the tree from Git's clean-up. Nobody clicked for it: Git runs no program that the
// repository's settings name, and a file under a filter that is off then is kept as its bytes on disk (decision 0113).
func Snapshot(ctx context.Context, dir, own, ref string) (string, error) {
	tree, done, err := snapshot(ctx, dir, own, true, true)
	if err != nil {
		return "", err
	}
	done()
	if ref != "" {
		if err := updateRef(ctx, dir, ref, tree.id); err != nil {
			return "", err
		}
	}
	return tree.id, nil
}

type tree struct {
	id, root string
	// env reads the tree's objects, when they were not written to the repository.
	env []string
	// own is mima's own folder, which is not in it.
	own Own
	// guard is how Git ran for it.
	guard *Guard
}

// snapshot writes the tree, in the repository when keep, else in a temporary folder that done deletes. asOnDisk keeps the
// files under a filter that is off as they are on disk, also those Git thinks unchanged; without it they are what the
// index has for them unless they changed.
func snapshot(ctx context.Context, dir, folder string, keep, asOnDisk bool) (tree, func(), error) {
	nothing := func() {}
	out, err := output(ctx, dir, nil, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-path", "index", "--git-path", "objects")
	if err != nil {
		return tree{}, nothing, err
	}
	places := strings.Split(strings.TrimRight(out, "\r\n"), "\n")
	if len(places) != 3 {
		return tree{}, nothing, errors.New("git did not say where the repository is")
	}
	root, theirs, objects := strings.TrimSpace(places[0]), strings.TrimSpace(places[1]), strings.TrimSpace(places[2])
	held, err := OwnAt(root, folder)
	if err != nil {
		return tree{}, nothing, err
	}
	tmp, err := os.MkdirTemp("", "mimamori-")
	if err != nil {
		return tree{}, nothing, err
	}
	done := func() { _ = os.RemoveAll(tmp) }
	g, err := Unasked(ctx, root, filepath.Join(tmp, "no-hooks"), nil)
	if err != nil {
		done()
		return tree{}, nothing, err
	}
	own := filepath.Join(tmp, "index")
	if err := copyIndex(theirs, own); err != nil {
		done()
		return tree{}, nothing, err
	}
	env := append(slices.Clone(g.Env()), "GIT_INDEX_FILE="+own)
	t := tree{root: root, guard: g}
	if !keep {
		store := filepath.Join(tmp, "objects")
		if err := os.Mkdir(store, 0o700); err != nil {
			done()
			return tree{}, nothing, err
		}
		// Quoted, as Git reads a path that may hold its separator.
		quoted := `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(objects) + `"`
		objectsEnv := []string{"GIT_OBJECT_DIRECTORY=" + store, "GIT_ALTERNATE_OBJECT_DIRECTORIES=" + quoted}
		t.env = append(slices.Clone(g.Env()), objectsEnv...)
		env = append(env, objectsEnv...)
	}
	options := noHooks(tmp)
	if held, err = held.Linked(func(args ...string) (string, error) { return output(ctx, root, env, args...) }); err != nil {
		done()
		return tree{}, nothing, err
	}
	t.own = held
	x := index{root: root, env: env, options: options, own: held}
	if err := x.without(ctx); err != nil {
		done()
		return tree{}, nothing, err
	}
	except, err := x.offSpecs(ctx, g)
	if err == nil {
		err = held.add(ctx, root, env, append(slices.Clone(options), "-c", "core.safecrlf=false", "-c", "advice.addEmbeddedRepo=false"), except...)
	}
	if err != nil {
		done()
		return tree{}, nothing, err
	}
	if err := x.unfilter(ctx, g, asOnDisk); err != nil {
		done()
		return tree{}, nothing, err
	}
	id, err := output(ctx, root, env, append(options, "write-tree")...)
	if err != nil {
		done()
		return tree{}, nothing, err
	}
	t.id = strings.TrimSpace(id)
	return t, done, nil
}

// copyIndex copies the index with its time: Git compares it with the files' to know which ones to read again.
func copyIndex(from, to string) error {
	source, err := os.Open(from)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = source.Close() }()
	info, err := source.Stat()
	if err != nil {
		return err
	}
	target, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(target, source)
	if closeErr := target.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Chtimes(to, info.ModTime(), info.ModTime())
}
