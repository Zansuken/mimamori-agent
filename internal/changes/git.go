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
// is neither on a remote nor on base. Files Git ignores don't count. Any doubt says no.
func Settled(ctx context.Context, dir, base string) bool {
	if !Clean(ctx, dir) {
		return false
	}
	args := []string{"rev-list", "-n", "1", "HEAD", "--not", "--remotes"}
	if HasBranch(ctx, dir, base) {
		args = append(args, "refs/heads/"+base)
	}
	own, err := output(ctx, dir, nil, args...)
	return err == nil && strings.TrimSpace(own) == ""
}

// Clean tells whether dir has no change that isn't committed. Any doubt says no.
func Clean(ctx context.Context, dir string) bool {
	status, err := output(ctx, dir, nil, "status", "--porcelain", "--untracked-files=normal")
	return err == nil && status == ""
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

// Unshipped tells whether dir has something its branch on the remote doesn't: a change, or a commit of its own.
func Unshipped(ctx context.Context, dir, remote, branch, base string) bool {
	if !Clean(ctx, dir) {
		return true
	}
	if Pushed(ctx, dir, remote, branch) {
		return line(ctx, dir, "rev-list", "-n", "1", "HEAD", "--not", "refs/remotes/"+remote+"/"+branch) != ""
	}
	return !Settled(ctx, dir, base)
}

// RemoveWorktree removes the worktree at dir, never by force; its branch stays.
func RemoveWorktree(ctx context.Context, dir string) error {
	common, err := output(ctx, dir, nil, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return err
	}
	// From the repository: a folder that is some process's own can't be removed on Windows.
	_, err = output(ctx, strings.TrimSpace(common), nil, "worktree", "remove", dir)
	return err
}

// HooksIn are the options that make Git look for the repository's hooks in dir.
func HooksIn(dir string) []string {
	return []string{"-c", "core.hooksPath=" + filepath.ToSlash(dir)}
}

// noHooks are the options of a command whose hooks nobody asked for, given a temporary folder of ours: the repository's
// may be a file an agent wrote (decision 0113).
func noHooks(tmp string) []string { return HooksIn(filepath.Join(tmp, "no-hooks")) }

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

// AddWorktree makes a worktree at tree on a branch the repository at folder has. options go before Git's command.
func AddWorktree(ctx context.Context, folder, tree, branch string, options ...string) error {
	_, _ = output(ctx, folder, nil, "worktree", "prune")
	_, err := output(ctx, folder, nil, append(slices.Clone(options), "worktree", "add", tree, branch)...)
	return err
}

// Forget removes the snapshot ref keeps.
func Forget(ctx context.Context, dir, ref string) {
	_ = updateRef(ctx, dir, "-d", ref)
}

// Snapshot is the files of dir's repository as they are now, as a tree: committed, staged, edited or new, without those
// Git ignores, nor anything of own, mima's own folder, when the repository holds it. It works on a copy of the index, so
// the member's is untouched. ref keeps the tree from Git's clean-up.
func Snapshot(ctx context.Context, dir, own, ref string) (string, error) {
	tree, done, err := snapshot(ctx, dir, own, true)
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
	// rest ends a command that compares it: everything but mima's own folder, when the repository holds it.
	rest []string
}

// snapshot writes the tree, in the repository when keep, else in a temporary folder that done deletes.
func snapshot(ctx context.Context, dir, folder string, keep bool) (tree, func(), error) {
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
	own := filepath.Join(tmp, "index")
	if err := copyIndex(theirs, own); err != nil {
		done()
		return tree{}, nothing, err
	}
	env := []string{"GIT_INDEX_FILE=" + own}
	t := tree{root: root, rest: held.Rest()}
	if !keep {
		store := filepath.Join(tmp, "objects")
		if err := os.Mkdir(store, 0o700); err != nil {
			done()
			return tree{}, nothing, err
		}
		// Quoted, as Git reads a path that may hold its separator.
		quoted := `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(objects) + `"`
		t.env = []string{"GIT_OBJECT_DIRECTORY=" + store, "GIT_ALTERNATE_OBJECT_DIRECTORIES=" + quoted}
		env = append(env, t.env...)
	}
	options := noHooks(tmp)
	if err := (index{root: root, env: env, options: options, own: held}).without(ctx); err != nil {
		done()
		return tree{}, nothing, err
	}
	if err := held.add(ctx, root, env, append(slices.Clone(options), "-c", "core.safecrlf=false", "-c", "advice.addEmbeddedRepo=false")); err != nil {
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
