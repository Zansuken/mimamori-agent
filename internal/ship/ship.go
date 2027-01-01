// Package ship commits a driven thread's work, pushes its branch and opens its pull request (MIM-76, decision 0088),
// with the member's own git and gh, on their order only. Each step may run again: what is already done is skipped.
package ship

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/changes"
)

// Why a step stopped: packages/protocol ShipFailure.
const (
	Identity      = "identity"
	CommitRefused = "commit-refused"
	NoRemote      = "no-remote"
	PushAuth      = "push-auth"
	PushRejected  = "push-rejected"
	GhMissing     = "gh-missing"
	GhSignedOut   = "gh-signed-out"
	BaseMissing   = "base-missing"
	Failed        = "failed"
)

// Failure is why a step stopped, with what git or gh said, not masked.
type Failure struct{ Code, Detail string }

// Pull is a branch's pull request, as gh tells it.
type Pull struct {
	Number     int
	Title, URL string
	// State is open, merged or closed; Checks, none, running, passed or failed.
	State, Checks string
	Into          string
	Conflict      bool
	// Head is the commit it ends at.
	Head string
	// Merging is set on an open pull request once it was read (see Gh.Merging).
	Merging *Merging
	// Running says a check still runs, whatever Checks says of those that ended.
	Running bool
	// settling: GitHub has not worked out yet whether it conflicts.
	settling bool
}

// FindGh is the member's own gh: on the PATH, else where its installers put it.
func FindGh(home string) (string, error) {
	if path, err := exec.LookPath("gh"); err == nil {
		return path, nil
	}
	candidates := []string{"/opt/homebrew/bin/gh", "/usr/local/bin/gh", "/usr/bin/gh", "/snap/bin/gh", filepath.Join(home, ".local", "bin", "gh")}
	if runtime.GOOS == "windows" {
		candidates = []string{filepath.Join(os.Getenv("ProgramFiles"), "GitHub CLI", "gh.exe"),
			filepath.Join(home, "AppData", "Local", "Microsoft", "WinGet", "Links", "gh.exe"), filepath.Join(home, "scoop", "shims", "gh.exe")}
	}
	for _, path := range candidates {
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path, nil
		}
	}
	return "", errors.New("gh not found")
}

// quietEnv keeps git, gh and what they call from asking anything, and their words in English.
var quietEnv = []string{"LC_ALL=C", "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never", "SSH_ASKPASS_REQUIRE=never", "GIT_EDITOR=true",
	"GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "NO_COLOR=1"}

func run(cmd *exec.Cmd, stdin string) (stdout, said string, err error) {
	return runBy((*exec.Cmd).Run, cmd, stdin)
}

func runBy(run func(*exec.Cmd) error, cmd *exec.Cmd, stdin string) (stdout, said string, err error) {
	var out bytes.Buffer
	var all shared
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Stdout = io.MultiWriter(&out, &all)
	cmd.Stderr = &all
	err = run(cmd)
	return out.String(), all.String(), err
}

// shared takes both of a command's outputs, as they come.
type shared struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *shared) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *shared) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func git(ctx context.Context, dir, stdin string, args ...string) (string, string, error) {
	return run(changes.Git(ctx, dir, quietEnv, args...), stdin)
}

func failed(ctx context.Context, said string, err error) *Failure {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		said = strings.TrimSpace(said + "\nIt took too long and was stopped.")
	}
	if strings.TrimSpace(said) == "" && err != nil {
		said = err.Error()
	}
	return &Failure{Failed, said}
}

// Commit commits everything in dir that Git does not ignore, and says the commit it is on, shortened. With nothing to
// commit, that is the one already there. Nothing of own, mima's own folder, is committed when the repository holds it or a
// link in it leads there.
func Commit(ctx context.Context, dir, own, message string) (string, *Failure) {
	return commit(ctx, dir, own, message, nil)
}

// CommitUnasked is Commit when nobody clicked for it: guard keeps Git from running what the repository names, its hooks and
// its filters among it. guard.Left says whether files were left out for it.
func CommitUnasked(ctx context.Context, dir, own, message string, guard *changes.Guard) (string, *Failure) {
	return commit(ctx, dir, own, message, guard)
}

// What a commit is refused for when the repository holds mima's own folder (MIM-209): no path, no file's name.
const (
	ownUnknown = "mima can't tell this repository from its own folder, ~/.mimamori, so it commits nothing here."
	ownStaged  = "Something in ~/.mimamori is staged in this repository, and mima never commits that folder. Unstage it, then commit again."
	ownLinked  = "A link in this repository can't be followed, and it could lead to mima's own folder, ~/.mimamori, so mima commits nothing here."
)

func commit(ctx context.Context, dir, folder, message string, guard *changes.Guard) (string, *Failure) {
	git := git
	if guard != nil {
		git = func(ctx context.Context, dir, stdin string, args ...string) (string, string, error) {
			if args[0] == "diff" {
				// By no program of the repository, and with no look inside a repository in this one, by that one's settings.
				args = append([]string{"diff", "--no-ext-diff", "--no-textconv", "--ignore-submodules=dirty"}, args[1:]...)
			}
			return runBy(guard.Run, changes.Git(ctx, dir, append(slices.Clone(quietEnv), guard.Env()...), args...), stdin)
		}
	}
	root, said, err := git(ctx, dir, "", "rev-parse", "--path-format=absolute", "--show-toplevel")
	if err != nil {
		return "", failed(ctx, said, err)
	}
	own, err := changes.OwnAt(strings.TrimSpace(root), folder)
	if err != nil {
		return "", &Failure{CommitRefused, ownUnknown}
	}
	own, err = own.Linked(func(args ...string) (string, error) {
		var out string
		out, said, err = git(ctx, strings.TrimSpace(root), "", args...)
		return out, err
	})
	if errors.Is(err, changes.ErrLink) {
		return "", &Failure{CommitRefused, ownLinked}
	}
	if err != nil {
		return "", failed(ctx, said, err)
	}
	var exit *exec.ExitError
	if own.Held() {
		// What the member staged of it themselves would go into the commit: it is theirs to commit, or to unstage.
		_, said, err := git(ctx, dir, "", append([]string{"diff", "--cached", "--quiet"}, own.Only()...)...)
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			return "", &Failure{CommitRefused, ownStaged}
		}
		if err != nil {
			return "", failed(ctx, said, err)
		}
	}
	if files, said, err := git(ctx, dir, "", append([]string{"diff", "--name-only", "--diff-filter=U"}, own.Rest()...)...); err != nil {
		return "", failed(ctx, said, err)
	} else if files = strings.TrimSpace(files); files != "" {
		// `git add` would take the conflict markers for the answer.
		return "", &Failure{CommitRefused, "These files still have conflicts:\n" + files}
	}
	if guard != nil {
		if err := guard.Add(ctx, strings.TrimSpace(root), own); err != nil {
			return "", failed(ctx, "", err)
		}
	} else if _, said, err := git(ctx, dir, "", own.Add()...); own.Added(err) != nil {
		return "", failed(ctx, said, err)
	}
	_, said, err = git(ctx, dir, "", "diff", "--cached", "--quiet")
	if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) {
		return "", failed(ctx, said, err)
	}
	if err != nil {
		staged, said, err := git(ctx, dir, "", "diff", "--cached", "--name-only", "-z")
		if err != nil {
			return "", failed(ctx, said, err)
		}
		if own.Missed(staged) {
			// A link made while Git was adding.
			return "", &Failure{CommitRefused, ownStaged}
		}
	}
	_, _, merging := git(ctx, dir, "", "rev-parse", "-q", "--verify", "MERGE_HEAD")
	if err != nil || merging == nil {
		for _, who := range []string{"GIT_AUTHOR_IDENT", "GIT_COMMITTER_IDENT"} {
			if _, said, err := git(ctx, dir, "", "var", who); err != nil {
				return "", &Failure{Identity, said}
			}
		}
		if _, said, err := git(ctx, dir, message, "commit", "-F", "-"); err != nil {
			if ctx.Err() != nil {
				return "", failed(ctx, said, err)
			}
			return "", &Failure{CommitRefused, said}
		}
	}
	return head(ctx, dir)
}

func head(ctx context.Context, dir string) (string, *Failure) {
	hash, said, err := git(ctx, dir, "", "rev-parse", "--short", "HEAD")
	if err != nil {
		return "", failed(ctx, said, err)
	}
	return strings.TrimSpace(hash), nil
}

var (
	authWords = regexp.MustCompile(`(?i)authentication failed|could not read (username|password)|terminal prompts disabled|permission denied|host key verification failed|returned error: 40[13]|repository .*not found|user interaction is not allowed|cannot prompt`)
	behind    = regexp.MustCompile(`(?i)\[rejected\]|non-fast-forward|fetch first`)
)

// Push pushes dir's HEAD to its branch on the remote, never by force, and says the commit pushed.
func Push(ctx context.Context, dir, remote, branch string) (string, *Failure) {
	if _, said, err := git(ctx, dir, "", "push", "-u", remote, "HEAD:refs/heads/"+branch); err != nil {
		switch {
		case ctx.Err() != nil:
		case behind.MatchString(said):
			return "", &Failure{PushRejected, said}
		case authWords.MatchString(said):
			return "", &Failure{PushAuth, said}
		}
		return "", failed(ctx, said, err)
	}
	return head(ctx, dir)
}

// Gh runs the gh found at Path.
type Gh struct {
	Path string
	// repo is where the pull requests go, as host/owner/name, and owner whose fork the branch is on: see At.
	repo, owner string
}

// At is gh for the branches pushed to remote. With one repository on GitHub, gh finds it by itself. With several, its
// own choice may be another than the one pushed to, so it is told: the repository pushed to, or, when that is a fork of
// another of them, that one.
func (g Gh) At(ctx context.Context, dir, remote string) (Gh, *Failure) {
	repos := changes.GitHubRepos(ctx, dir)
	if len(repos) < 2 {
		return g, nil
	}
	g.repo = changes.GitHubRepo(ctx, dir, remote)
	out, said, err := g.look(ctx, dir, "repo", "view", g.repo, "--json", "parent")
	if err != nil {
		return g, ghFailure(ctx, said, err)
	}
	var v struct {
		Parent *struct {
			Name  string
			Owner struct{ Login string }
		}
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		return g, &Failure{Failed, "gh's answer can't be read"}
	}
	if v.Parent == nil {
		return g, nil
	}
	host, rest, _ := strings.Cut(g.repo, "/")
	parent := host + "/" + v.Parent.Owner.Login + "/" + v.Parent.Name
	if slices.ContainsFunc(repos, func(repo string) bool { return strings.EqualFold(repo, parent) }) {
		g.owner, _, _ = strings.Cut(rest, "/")
		g.repo = parent
	}
	return g, nil
}

// label names the branch as gh knows it from the repository it goes to.
func (g Gh) label(branch string) string {
	if g.owner != "" {
		return g.owner + ":" + branch
	}
	return branch
}

// pr runs `gh pr`, in the repository At chose.
func (g Gh) pr(ctx context.Context, dir, stdin string, args ...string) (string, string, error) {
	args = append([]string{"pr"}, args...)
	if g.repo != "" {
		args = append(args, "--repo="+g.repo)
	}
	return g.run(ctx, dir, stdin, args...)
}

func (g Gh) run(ctx context.Context, dir, stdin string, args ...string) (string, string, error) {
	return run(changes.Command(ctx, g.Path, dir, quietEnv, args...), stdin)
}

// look is run for a question whose answer holds what people wrote: said is gh's error output alone, so that none of it
// passes for a reason.
func (g Gh) look(ctx context.Context, dir string, args ...string) (out, said string, err error) {
	var stdout, stderr bytes.Buffer
	cmd := changes.Command(ctx, g.Path, dir, quietEnv, args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	return stdout.String(), stderr.String(), err
}

var signedOut = regexp.MustCompile(`(?i)gh auth login|gh auth refresh|bad credentials|http 401`)

func ghFailure(ctx context.Context, said string, err error) *Failure {
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
	case errors.As(err, &exit) && exit.ExitCode() == 4, signedOut.MatchString(said):
		return &Failure{GhSignedOut, said}
	case strings.Contains(said, "Base ref must be a branch"), strings.Contains(said, "Base sha can't be blank"):
		// Also says that there is no commit between the two: the branch that is not there comes first.
		return &Failure{BaseMissing, said}
	}
	return failed(ctx, said, err)
}

// View is the branch's pull request, the open one if any; nil without one.
func (g Gh) View(ctx context.Context, dir, branch string) (*Pull, *Failure) {
	out, said, err := g.pr(ctx, dir, "", "view", g.label(branch), "--json",
		"number,title,url,state,mergeable,baseRefName,headRefOid,statusCheckRollup")
	if err != nil {
		if strings.Contains(said, "no pull requests found") {
			return nil, nil
		}
		return nil, ghFailure(ctx, said, err)
	}
	var v struct {
		Number            int
		Title, URL, State string
		Mergeable         string
		BaseRefName       string
		HeadRefOid        string
		StatusCheckRollup []struct{ Status, Conclusion, State string }
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil || v.Number < 1 {
		return nil, &Failure{Failed, "gh's answer can't be read"}
	}
	p := &Pull{Number: v.Number, Title: v.Title, URL: v.URL, State: strings.ToLower(v.State), Checks: "none", Into: v.BaseRefName,
		Head: v.HeadRefOid}
	if p.State == "open" {
		p.Conflict, p.settling = v.Mergeable == "CONFLICTING", v.Mergeable == "UNKNOWN"
	}
	running, bad := false, false
	for _, check := range v.StatusCheckRollup {
		// A check run has a status, then a conclusion; a commit status has a state.
		result := check.Conclusion + check.State
		switch {
		case check.State == "" && check.Status != "COMPLETED", check.State == "PENDING", check.State == "EXPECTED":
			running = true
		case result != "SUCCESS" && result != "NEUTRAL" && result != "SKIPPED":
			bad = true
		}
	}
	p.Running = running
	switch {
	case bad:
		p.Checks = "failed"
	case running:
		p.Checks = "running"
	case len(v.StatusCheckRollup) > 0:
		p.Checks = "passed"
	}
	return p, nil
}

// settleEvery is the wait before asking GitHub again whether a new pull request conflicts. Tests shorten it.
var settleEvery = 2 * time.Second

// Open opens the pull request of dir's branch, unless it has an open one already.
func (g Gh) Open(ctx context.Context, dir, branch, title, body, into string) (*Pull, *Failure) {
	p, failure := g.View(ctx, dir, branch)
	if failure != nil {
		return nil, failure
	}
	if p == nil || p.State != "open" {
		_, said, err := g.pr(ctx, dir, body, "create", "--title="+title, "--base="+into, "--head="+g.label(branch), "--body-file=-")
		if err != nil && !strings.Contains(said, "already exists") {
			return nil, ghFailure(ctx, said, err)
		}
		if p, failure = g.View(ctx, dir, branch); failure != nil {
			return nil, failure
		}
		if p == nil {
			return nil, &Failure{Failed, "gh opened the pull request, but can't find it."}
		}
	}
	for tries := 0; p.settling && tries < 3; tries++ {
		select {
		case <-ctx.Done():
			return p, nil
		case <-time.After(settleEvery):
		}
		next, failure := g.View(ctx, dir, branch)
		if failure != nil || next == nil {
			return p, nil
		}
		p = next
	}
	return p, nil
}
