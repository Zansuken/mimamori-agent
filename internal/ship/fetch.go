package ship

import (
	"context"
	"regexp"
	"slices"

	"github.com/Zansuken/mimamori-agent/internal/changes"
)

// Fetching the branch a thread is continued from (MIM-109, decision 0098), with the member's own git and sign-in.

// Why a fetch brought nothing, besides NoRemote: packages/protocol RunnerThreadFetched.
const (
	BranchGone  = "branch-gone"
	FetchFailed = "fetch-failed"
)

var gone = regexp.MustCompile(`(?i)couldn't find remote ref`)

// Fetch brings branch into ref, from origin or else the first remote that has it, and says why when it could not. Both
// names are a valid branch's and a ref of mima's own. Nothing else of the repository moves: no branch, no checkout, no
// tag. base, when given, is brought to its remote-tracking branch too, best effort: the changes of the worktree made from
// ref are counted from it.
func Fetch(ctx context.Context, dir, branch, base, ref string) string {
	remotes := changes.Remotes(ctx, dir)
	if len(remotes) == 0 {
		return NoRemote
	}
	slices.SortStableFunc(remotes, func(a, b string) int {
		switch {
		case a == b:
			return 0
		case a == "origin":
			return -1
		case b == "origin":
			return 1
		}
		return 0
	})
	// Never the refspecs the repository is configured with, nor FETCH_HEAD: the member's own.
	fetch := []string{"fetch", "--no-tags", "--no-recurse-submodules", "--no-write-fetch-head", "--no-prune", "--refmap="}
	failed := false
	for _, remote := range remotes {
		_, said, err := git(ctx, dir, "", append(slices.Clone(fetch), remote, "+refs/heads/"+branch+":"+ref)...)
		if err == nil {
			if base != "" && base != branch {
				_, _, _ = git(ctx, dir, "", append(slices.Clone(fetch), remote, "+refs/heads/"+base+":refs/remotes/"+remote+"/"+base)...)
			}
			return ""
		}
		if ctx.Err() != nil || !gone.MatchString(said) {
			failed = true
		}
	}
	if failed {
		return FetchFailed
	}
	return BranchGone
}
