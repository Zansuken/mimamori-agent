package ship

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/Zansuken/mimamori-agent/internal/ship/fakegh"
)

const mergeURL = "https://github.com/acme/api/pull/1"

const mergeHead = "a41f9c2d3e4f5a6b7c8d9e0f1a2b3c4d5e6f7a8b"

var asked = Order{Head: mergeHead, Into: "dev", Method: "squash"}

func mergePlace(t *testing.T, change func(s *fakegh.State)) place {
	t.Helper()
	p := newPlace(t)
	s := fakegh.State{Number: 1, Title: "Fix it", Base: "dev", Head: mergeHead, State: "OPEN", Mergeable: "MERGEABLE"}
	if change != nil {
		change(&s)
	}
	fakegh.Write(p.fake, s)
	return p
}

// neverForced is what no run of gh may ever hold (decision 0102).
func neverForced(t *testing.T, calls [][]string) {
	t.Helper()
	for _, call := range calls {
		for _, arg := range call {
			name, _, _ := strings.Cut(arg, "=")
			switch name {
			case "--admin", "--auto", "--delete-branch", "-d":
				t.Errorf("gh was given %s: %v", arg, call)
			}
		}
	}
}

func TestMergeArguments(t *testing.T) {
	for _, method := range []string{"merge", "squash", "rebase"} {
		p := mergePlace(t, nil)
		pull, failure := p.gh.Merge(context.Background(), p.dir, mergeURL, Order{Head: mergeHead, Into: "dev", Method: method})
		ok(t, failure)
		if pull == nil || pull.State != "merged" {
			t.Fatalf("%s: %+v", method, pull)
		}
		calls := fakegh.Read(p.fake).Calls
		want := []string{"pr", "merge", "1", "--repo=github.com/acme/api", "--" + method, "--match-head-commit=" + mergeHead}
		if len(calls) != 1 || !slices.Equal(calls[0], want) {
			t.Errorf("%s: calls %v", method, calls)
		}
		neverForced(t, calls)
	}
}

func TestMergeRefusedBeforeGhMerges(t *testing.T) {
	for name, c := range map[string]struct {
		change func(s *fakegh.State)
		said   string
	}{
		"a newer commit": {func(s *fakegh.State) { s.Head = strings.Repeat("b", 40) }, "newer commit"},
		"another base":   {func(s *fakegh.State) { s.Base = "main" }, "now goes into main"},
		"a draft":        {func(s *fakegh.State) { s.Draft = true }, "draft"},
		"a conflict":     {func(s *fakegh.State) { s.Mergeable = "CONFLICTING" }, "conflicts with dev"},
		"closed":         {func(s *fakegh.State) { s.State = "CLOSED" }, "closed"},
		"not allowed":    {func(s *fakegh.State) { s.Allowed = []string{"merge"} }, "no longer allows"},
	} {
		t.Run(name, func(t *testing.T) {
			p := mergePlace(t, c.change)
			_, failure := p.gh.Merge(context.Background(), p.dir, mergeURL, asked)
			is(t, failure, Failed, c.said)
			if calls := fakegh.Read(p.fake).Calls; len(calls) != 0 {
				t.Errorf("gh changed something: %v", calls)
			}
		})
	}
}

func TestMergedAlreadyIsDone(t *testing.T) {
	p := mergePlace(t, func(s *fakegh.State) { s.State = "MERGED" })
	pull, failure := p.gh.Merge(context.Background(), p.dir, mergeURL, asked)
	ok(t, failure)
	if pull.State != "merged" || len(fakegh.Read(p.fake).Calls) != 0 {
		t.Errorf("%+v %v", pull, fakegh.Read(p.fake).Calls)
	}
}

func TestGitHubsReasonIsSaid(t *testing.T) {
	p := mergePlace(t, func(s *fakegh.State) { s.MergeMode = "refused" })
	pull, failure := p.gh.Merge(context.Background(), p.dir, mergeURL, asked)
	is(t, failure, Failed, "base branch policy prohibits")
	if pull == nil || pull.State != "open" {
		t.Errorf("pull %+v", pull)
	}
	neverForced(t, fakegh.Read(p.fake).Calls)
}

func TestAQueueIsJoinedWithoutGhPrMerge(t *testing.T) {
	p := mergePlace(t, func(s *fakegh.State) { s.Queue = true })
	pull, failure := p.gh.Merge(context.Background(), p.dir, mergeURL, asked)
	ok(t, failure)
	if pull == nil || pull.State != "open" || pull.Merging == nil || !pull.Merging.Queued {
		t.Fatalf("pull %+v", pull)
	}
	calls := fakegh.Read(p.fake).Calls
	if len(calls) != 1 || calls[0][0] != "api" || !slices.Contains(calls[0], "head="+mergeHead) ||
		!slices.ContainsFunc(calls[0], func(a string) bool { return strings.Contains(a, "enqueuePullRequest") }) {
		t.Errorf("calls %v", calls)
	}
	neverForced(t, calls)

	// Sent again, it is queued already: nothing runs.
	if _, failure = p.gh.Merge(context.Background(), p.dir, mergeURL, asked); failure != nil || len(fakegh.Read(p.fake).Calls) != 1 {
		t.Errorf("again %+v %v", failure, fakegh.Read(p.fake).Calls)
	}
}

func TestAQueueThatRefusesSaysWhy(t *testing.T) {
	p := mergePlace(t, func(s *fakegh.State) { s.Queue, s.MergeMode = true, "refused" })
	_, failure := p.gh.Merge(context.Background(), p.dir, mergeURL, asked)
	is(t, failure, Failed, "required status checks are expected")
}

func TestAutoMergeTurnedOnByGhIsTurnedOff(t *testing.T) {
	p := mergePlace(t, func(s *fakegh.State) { s.MergeMode = "auto" })
	_, failure := p.gh.Merge(context.Background(), p.dir, mergeURL, asked)
	is(t, failure, Failed, "turned off")
	s := fakegh.Read(p.fake)
	if s.AutoMerge || len(s.Calls) != 2 || !slices.Contains(s.Calls[1], "--disable-auto") {
		t.Errorf("%v %v", s.AutoMerge, s.Calls)
	}
}

func TestStillOpenIsNotCalledMerged(t *testing.T) {
	p := mergePlace(t, func(s *fakegh.State) { s.MergeMode = "silent" })
	_, failure := p.gh.Merge(context.Background(), p.dir, mergeURL, asked)
	is(t, failure, Failed, "still shows")
}

func TestMergingReadsWhatTheRepositoryAllows(t *testing.T) {
	p := mergePlace(t, func(s *fakegh.State) { s.Allowed, s.Last = []string{"merge", "rebase"}, "rebase" })
	got, failure := p.gh.Merging(context.Background(), p.dir, mergeURL)
	ok(t, failure)
	if !slices.Equal(got.Methods, []string{"rebase", "merge"}) || got.Head != mergeHead || got.State != "open" {
		t.Errorf("%+v", got)
	}
}
