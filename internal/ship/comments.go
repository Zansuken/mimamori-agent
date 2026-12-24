package ship

import (
	"context"
	"strconv"
	"strings"
	"time"
)

// The comments others left on a pull request (MIM-137, decision 0110): when each was published, and nothing else. gh's
// --jq keeps the times and the logins, so that no comment's text reaches mima. They are counted, never read by the
// agent, sent, kept or logged.

const (
	commentPage = 100
	// commentPages bounds each list, so that a huge pull request can't hold a look.
	commentPages = 20
	// One line a review: its id, when it was published (empty while pending), who, and whether it says something.
	reviewRows = `.[] | [.id, .submitted_at, .user.login, ((.body // "") | test("\\S"))] | @tsv`
	// One line a comment on the code: when it was written, its review, who.
	commentRows = `.[] | [.created_at, .pull_request_review_id, .user.login] | @tsv`
)

// CommentTimes says when each comment of someone else than gh's user was published, after since: a comment on the code,
// or a review that says something (one without words is only the envelope of its comments). A comment drafted in a
// review is published with it, and an old one edited since is still old.
func (g Gh) CommentTimes(ctx context.Context, dir, pull string, since time.Time) ([]time.Time, *Failure) {
	at, ok := readAddress(pull)
	if !ok {
		return nil, &Failure{Failed, "The pull request's address can't be read."}
	}
	unreadable := &Failure{Failed, "gh's answer can't be read"}
	ask := func(path, jq string) (string, *Failure) {
		out, said, err := g.run(ctx, dir, "", "api", "--hostname", at.host, path, "--jq", jq)
		if err != nil {
			// What gh said may quote a comment: none of it is kept.
			return "", &Failure{Code: ghFailure(ctx, said, err).Code}
		}
		return out, nil
	}
	// list reads a list page by page, giving each line's fields to each.
	list := func(path string, jq string, fields int, each func([]string)) *Failure {
		for page := 1; page <= commentPages; page++ {
			out, failure := ask(path+"per_page="+strconv.Itoa(commentPage)+"&page="+strconv.Itoa(page), jq)
			if failure != nil {
				return failure
			}
			rows := 0
			for line := range strings.Lines(out) {
				row := strings.Split(strings.TrimRight(line, "\r\n"), "\t")
				if len(row) != fields {
					return unreadable
				}
				rows++
				each(row)
			}
			if rows < commentPage {
				break
			}
		}
		return nil
	}

	me, failure := ask("user", ".login")
	if failure != nil {
		return nil, failure
	}
	if me = strings.TrimSpace(me); me == "" {
		return nil, unreadable
	}
	var times []time.Time
	add := func(published time.Time, author string) {
		if published.After(since) && !strings.EqualFold(author, me) {
			times = append(times, published)
		}
	}
	base := "repos/" + at.owner + "/" + at.name + "/pulls/" + strconv.Itoa(at.number)
	sent := map[string]time.Time{}
	failure = list(base+"/reviews?", reviewRows, 4, func(row []string) {
		if published, err := time.Parse(time.RFC3339, row[1]); err == nil {
			sent[row[0]] = published
			if row[3] == "true" {
				add(published, row[2])
			}
		}
	})
	if failure != nil {
		return nil, failure
	}
	// since is GitHub's filter on the last change, which publishing a draft is. The newest first: what a bound leaves out
	// is the oldest.
	path := base + "/comments?sort=created&direction=desc&since=" + since.UTC().Format(time.RFC3339) + "&"
	failure = list(path, commentRows, 3, func(row []string) {
		published, err := time.Parse(time.RFC3339, row[0])
		if err != nil {
			return
		}
		if review := sent[row[1]]; review.After(published) {
			published = review
		}
		add(published, row[2])
	})
	if failure != nil {
		return nil, failure
	}
	return times, nil
}
