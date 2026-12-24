package ship

import (
	"context"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/ship/fakegh"
)

func TestCommentTimesCountsWhatOthersPublishedSince(t *testing.T) {
	p := newPlace(t)
	since := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	at := func(minutes int) string { return since.Add(time.Duration(minutes) * time.Minute).Format(time.RFC3339) }
	read := func(comments []fakegh.Comment) int {
		t.Helper()
		fakegh.Write(p.fake, fakegh.State{Number: 1, Comments: comments})
		times, failure := p.gh.CommentTimes(context.Background(), p.dir, "https://github.com/acme/api/pull/1", since)
		if failure != nil {
			t.Fatalf("%+v", failure)
		}
		for _, one := range times {
			if !one.After(since) {
				t.Fatalf("%s is not after %s", one, since)
			}
		}
		return len(times)
	}
	many := func(n int, one fakegh.Comment) (all []fakegh.Comment) {
		for range n {
			all = append(all, one)
		}
		return all
	}

	// More threads and reviews than a page holds, all old.
	old := many(150, fakegh.Comment{Author: "reviewer", At: at(-60)})
	for name, one := range map[string]struct {
		more []fakegh.Comment
		want int
	}{
		"nothing new":                 {nil, 0},
		"a reply after old threads":   {many(1, fakegh.Comment{Author: "reviewer", At: at(1)}), 1},
		"more than a page":            {many(130, fakegh.Comment{Author: "reviewer", At: at(1)}), 130},
		"an old one edited":           {many(1, fakegh.Comment{Author: "reviewer", At: at(-60), Edited: at(5)}), 0},
		"drafted before, sent after":  {many(1, fakegh.Comment{Author: "reviewer", At: at(-30), Sent: at(1)}), 1},
		"a review with words":         {many(1, fakegh.Comment{Author: "reviewer", At: at(1), Review: true, Body: "A word."}), 1},
		"a review without words":      {many(1, fakegh.Comment{Author: "reviewer", At: at(1), Review: true, Body: " \n"}), 0},
		"one's own, a pending review": {[]fakegh.Comment{{Author: "me", At: at(1)}, {Author: "Me", Review: true, Body: "soon"}}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			if got := read(append(old[:len(old):len(old)], one.more...)); got != one.want {
				t.Fatalf("%d comments, want %d", got, one.want)
			}
		})
	}
	// A huge pull request is read so far and no further.
	if got := read(many(commentPages*commentPage+50, fakegh.Comment{Author: "reviewer", At: at(1)})); got != commentPages*commentPage {
		t.Fatalf("%d comments, want %d", got, commentPages*commentPage)
	}
}
