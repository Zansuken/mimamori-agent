package ship

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Merging a pull request (MIM-112, decision 0102). `gh pr merge` turns auto-merge on by itself where the branch has a
// merge queue: there the pull request is added to the queue with GitHub's own mutation, which never does.

// Merging is what of a pull request a merge needs.
type Merging struct {
	// State is open, merged or closed.
	State, Into, Head        string
	Draft, Conflict          bool
	Queued, Queue, AutoMerge bool
	// Methods are what the repository allows, the viewer's last used first: merge, squash, rebase.
	Methods []string
	id      string
}

// Order is what was asked: the commit its owner saw, the branch they were told, and the method.
type Order struct{ Head, Into, Method string }

const mergingQuery = `query($owner:String!,$name:String!,$number:Int!){repository(owner:$owner,name:$name){mergeCommitAllowed squashMergeAllowed rebaseMergeAllowed viewerDefaultMergeMethod pullRequest(number:$number){id state isDraft mergeable baseRefName headRefOid isInMergeQueue isMergeQueueEnabled autoMergeRequest{enabledAt}}}}`

const enqueueQuery = `mutation($id:ID!,$head:GitObjectID!){enqueuePullRequest(input:{pullRequestId:$id,expectedHeadOid:$head}){clientMutationId}}`

// address is what a pull request's URL names.
type address struct {
	host, owner, name string
	number            int
}

func (a address) repo() string { return a.host + "/" + a.owner + "/" + a.name }

func readAddress(pull string) (address, bool) {
	u, err := url.Parse(pull)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return address{}, false
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) != 4 || parts[2] != "pull" {
		return address{}, false
	}
	number, err := strconv.Atoi(parts[3])
	if err != nil || number < 1 {
		return address{}, false
	}
	return address{u.Host, parts[0], parts[1], number}, true
}

// Merging reads it from GitHub, for the pull request at this URL.
func (g Gh) Merging(ctx context.Context, dir, pull string) (*Merging, *Failure) {
	at, ok := readAddress(pull)
	if !ok {
		return nil, &Failure{Failed, "The pull request's address can't be read."}
	}
	out, said, err := g.run(ctx, dir, "", "api", "graphql", "--hostname", at.host, "-f", "owner="+at.owner, "-f", "name="+at.name,
		"-F", "number="+strconv.Itoa(at.number), "-f", "query="+mergingQuery)
	if err != nil {
		return nil, ghFailure(ctx, said, err)
	}
	var v struct {
		Data struct {
			Repository struct {
				MergeCommitAllowed, SquashMergeAllowed, RebaseMergeAllowed bool
				ViewerDefaultMergeMethod                                   string
				PullRequest                                                *struct {
					ID, State, Mergeable, BaseRefName, HeadRefOid string
					IsDraft, IsInMergeQueue, IsMergeQueueEnabled  bool
					AutoMergeRequest                              *struct{ EnabledAt string }
				}
			}
		}
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil || v.Data.Repository.PullRequest == nil {
		return nil, &Failure{Failed, "gh's answer can't be read"}
	}
	repo, p := v.Data.Repository, v.Data.Repository.PullRequest
	s := &Merging{State: strings.ToLower(p.State), Into: p.BaseRefName, Head: p.HeadRefOid, Draft: p.IsDraft,
		Conflict: p.Mergeable == "CONFLICTING", Queued: p.IsInMergeQueue, Queue: p.IsMergeQueueEnabled,
		AutoMerge: p.AutoMergeRequest != nil, id: p.ID}
	for _, m := range []struct {
		name    string
		allowed bool
	}{{"merge", repo.MergeCommitAllowed}, {"squash", repo.SquashMergeAllowed}, {"rebase", repo.RebaseMergeAllowed}} {
		if !m.allowed {
			continue
		}
		if strings.EqualFold(m.name, repo.ViewerDefaultMergeMethod) {
			s.Methods = slices.Insert(s.Methods, 0, m.name)
		} else {
			s.Methods = append(s.Methods, m.name)
		}
	}
	return s, nil
}

// refusal is why the pull request as it is now can't be merged as asked; "" when it can, or already is.
func refusal(s *Merging, order Order) string {
	switch {
	case s.State == "closed":
		return "The pull request is closed."
	case s.Head != order.Head:
		return "The pull request has a newer commit than the one you saw, so nothing was merged. Look at it, then merge again."
	case s.State == "merged", s.Queued:
		return ""
	case s.Into != order.Into:
		return "The pull request now goes into " + s.Into + ", not " + order.Into + ": nothing was merged."
	case s.Draft:
		return "The pull request is a draft. Mark it ready for review on GitHub first."
	case s.Conflict:
		return "The pull request conflicts with " + s.Into + "."
	case !s.Queue && !slices.Contains(s.Methods, order.Method):
		return "The repository no longer allows this way of merging."
	}
	return ""
}

// Merge merges the pull request at this URL, or adds it to its branch's queue, at the commit of the order only. It says
// the pull request as GitHub has it after; a nil Failure means it is merged or queued.
func (g Gh) Merge(ctx context.Context, dir, pull string, order Order) (*Pull, *Failure) {
	before, failure := g.Merging(ctx, dir, pull)
	if failure != nil {
		return nil, failure
	}
	at, _ := readAddress(pull)
	if why := refusal(before, order); why != "" {
		return g.after(ctx, dir, at, before), &Failure{Failed, why}
	}
	if before.State == "merged" || before.Queued {
		return g.after(ctx, dir, at, before), nil
	}
	number := strconv.Itoa(at.number)
	var said string
	var err error
	if before.Queue {
		_, said, err = g.run(ctx, dir, "", "api", "graphql", "--hostname", at.host, "-f", "id="+before.id, "-f", "head="+order.Head,
			"-f", "query="+enqueueQuery)
	} else {
		_, said, err = g.run(ctx, dir, "", "pr", "merge", number, "--repo="+at.repo(), "--"+order.Method,
			"--match-head-commit="+order.Head)
	}
	// Whatever gh said, the pull request says what happened.
	now, failure := g.Merging(ctx, dir, pull)
	for tries := 0; tries < 3 && failure == nil && err == nil && now.State == "open" && !now.Queued && !now.AutoMerge; tries++ {
		select {
		case <-ctx.Done():
			tries = 3
		case <-time.After(settleEvery):
			now, failure = g.Merging(ctx, dir, pull)
		}
	}
	switch {
	case failure != nil && err != nil:
		return nil, ghFailure(ctx, said, err)
	case failure != nil:
		return nil, &Failure{Failed, "GitHub didn't say what became of the merge. Check the pull request there."}
	case now.State == "open" && now.AutoMerge && !before.AutoMerge:
		// Never a later merge nobody asked for.
		if _, said, err := g.run(ctx, dir, "", "pr", "merge", number, "--repo="+at.repo(), "--disable-auto"); err != nil {
			return g.after(ctx, dir, at, now), &Failure{Failed, "GitHub turned auto-merge on, and it could not be turned off. Turn it off on GitHub.\n" + said}
		}
		return g.after(ctx, dir, at, now), &Failure{Failed, "GitHub turned auto-merge on instead of merging, so it was turned off. Nothing was merged."}
	case now.State == "merged", now.Queued:
		return g.after(ctx, dir, at, now), nil
	case err != nil:
		return g.after(ctx, dir, at, now), ghFailure(ctx, said, err)
	}
	return g.after(ctx, dir, at, now), &Failure{Failed, "GitHub still shows the pull request open. Check it there."}
}

// after is the pull request once a merge was tried: nil when gh can't say.
func (g Gh) after(ctx context.Context, dir string, at address, s *Merging) *Pull {
	g.repo, g.owner = at.repo(), ""
	p, _ := g.View(ctx, dir, strconv.Itoa(at.number))
	if p != nil {
		p.Merging = s
	}
	return p
}
